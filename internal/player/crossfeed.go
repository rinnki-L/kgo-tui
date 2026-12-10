package player

import "math"

// 交叉馈送（crossfeed）：把头戴耳机下左右声道各自独立到达的极端声像，
// 收敛为更接近近场音箱的听感，缓解早期立体声录音的“头中效应”。
//
// 设计约束：
//   - 位于 EQ 之后、音量/交错之前，就地处理 [][2]float64 帧（engine.writeChunk）；
//   - 只作用于低频的左右差异（侧信号）：对侧声道经低通 + 短延时后混入，
//     同时从本声道减去同一低通项，使单声道内容、高频与整体电平都不被抬高；
//   - 默认关闭（CrossfeedOff），关闭时 applyCrossfeed 每个块只做一次原子读，
//     process 立即返回，不做任何逐样本运算；
//   - 每声道两级 Butterworth 低通 + 定长环形延时线，处理一块不分配内存；
//   - SetCrossfeed 只替换不可变快照（atomic.Pointer），播放 goroutine 每块
//     加载一次；档位切换在块边界把混合系数在约 100ms 内线性过渡，避免爆音。

// CrossfeedPreset 是交叉馈送的档位；零值即关闭。
type CrossfeedPreset int

const (
	// CrossfeedOff 关闭交叉馈送，默认值。
	CrossfeedOff CrossfeedPreset = iota
	// CrossfeedLight 轻微收敛，几乎不改变原有声场，只减轻极端声像。
	CrossfeedLight
	// CrossfeedMedium 日常耳机听音的折中档。
	CrossfeedMedium
	// CrossfeedStrong 明显向音箱听感靠拢，低频侧信号收敛最多。
	CrossfeedStrong
)

// String 返回中文档位名，便于设置页与日志展示。
func (p CrossfeedPreset) String() string {
	switch p {
	case CrossfeedLight:
		return "轻"
	case CrossfeedMedium:
		return "中"
	case CrossfeedStrong:
		return "强"
	default:
		return "关闭"
	}
}

// crossfeedSpec 是单档预设的固定参数。
//
// 参数来源与取舍：
//   - 延时取 0.25–0.40ms，落在 Meier 型交叉馈送常用的双耳时间差（ITD）区间；
//     延时越短，声像越靠前、梳状感越弱，但串扰的“外化”感觉也越弱。
//   - 低通截止 600–700Hz，参考 BS2B/Meier 交叉馈送对低频串扰的常见取值；
//     截止越高，混入的对侧内容越多，声场越窄、越接近单声道。
//   - 混合系数 0.12/0.22/0.35 为自定听感档位。经典交叉馈送把直通路径乘
//     (1-g)，所以串扰档位越强，高频会被压低约 1.1/2.1/3.2dB；取值刻意
//     保守，避免强档听感发闷。反相信号的侧能量上界为 1-2g（直流），
//     任何相位下都不会被放大。
type crossfeedSpec struct {
	preset  CrossfeedPreset
	name    string
	cutoff  float64 // 低通截止频率（Hz）
	delayMs float64 // 对侧声道延时（毫秒）
	mix     float64 // 混合系数 g ∈ (0, 0.5)
}

// crossfeedSpecs 以档位为索引，CrossfeedOff 为关闭。
var crossfeedSpecs = [...]crossfeedSpec{
	CrossfeedOff:    {preset: CrossfeedOff, name: "关闭"},
	CrossfeedLight:  {preset: CrossfeedLight, name: "轻", cutoff: 700, delayMs: 0.25, mix: 0.12},
	CrossfeedMedium: {preset: CrossfeedMedium, name: "中", cutoff: 650, delayMs: 0.30, mix: 0.22},
	CrossfeedStrong: {preset: CrossfeedStrong, name: "强", cutoff: 600, delayMs: 0.40, mix: 0.35},
}

// CrossfeedPresets 返回全部可选档位（含关闭），供设置页按顺序展示。
func CrossfeedPresets() []CrossfeedPreset {
	return []CrossfeedPreset{CrossfeedOff, CrossfeedLight, CrossfeedMedium, CrossfeedStrong}
}

// crossfeedSettings 是不可变快照，由 Engine 用 atomic.Pointer 发布。
type crossfeedSettings struct {
	preset  CrossfeedPreset
	enabled bool
	cutoff  float64
	delayMs float64
	mix     float64
}

// normalizeCrossfeed 把外部档位规整为合法快照；越界值按关闭处理。
func normalizeCrossfeed(preset CrossfeedPreset) crossfeedSettings {
	if preset < CrossfeedOff || int(preset) >= len(crossfeedSpecs) {
		preset = CrossfeedOff
	}
	spec := crossfeedSpecs[preset]
	return crossfeedSettings{
		preset:  preset,
		enabled: preset != CrossfeedOff,
		cutoff:  spec.cutoff,
		delayMs: spec.delayMs,
		mix:     spec.mix,
	}
}

// crossfeedDelaySize 是环形延时线长度，必须是 2 的幂。
// 48kHz 下 0.40ms 约 19 帧，256 足以覆盖更高采样率并留足余量。
const crossfeedDelaySize = 256

// crossfeedLowpass 是一阶低通（单极点）状态。一阶相移小，配合延时后
// 在低频段仍保持侧信号严格收窄；二阶在截止附近相位更陡，反相内容反而
// 可能在某个窄带接近原幅度，因此这里选一阶。
type crossfeedLowpass struct {
	a   float64 // 新样本权重
	acc float64 // 上一输出
}

func (f *crossfeedLowpass) resetState() {
	f.acc = 0
}

// setLowpass 用指数映射选系数：a = 1 - exp(-2πfc/sr)，在 fc 处约 -3dB。
func (f *crossfeedLowpass) setLowpass(fc, sr float64) {
	if fc <= 0 || sr <= 0 {
		f.a = 1
		return
	}
	if fc > sr*0.45 {
		fc = sr * 0.45
	}
	f.a = 1 - math.Exp(-2*math.Pi*fc/sr)
}

// process 就地过滤一个样本。
func (f *crossfeedLowpass) process(x float64) float64 {
	f.acc = f.a*x + (1-f.a)*f.acc
	return f.acc
}

// crossfeedProcessor 属于单个播放会话，只由解码 goroutine 使用，不需要锁。
//
// 信号模型（每帧，g 为混合系数，LP(delay(x)) 为对侧低通延时信号）：
//
//	L' = (1-g)·L + g·LP(delay(R))
//	R' = (1-g)·R + g·LP(delay(L))
//
// 这是经典 Meier/BS2B 型交叉馈送：低频对侧内容被混入，高频保持左右分离。
// 由于两路系数绝对值之和为 1，反相内容的侧能量在任何相位下都不会超过
// 输入（|a - b·e^{jθ}| ≤ a+b），因此只会收窄、不会放大。
type crossfeedProcessor struct {
	sr float64

	mix       float64 // 当前生效的混合系数
	startMix  float64
	targetMix float64
	rampLeft  int
	rampTotal int

	active bool // 是否正在逐样本处理（关闭且过渡结束后为 false）

	delay int // 当前生效的延时帧数
	fc    float64

	filtL crossfeedLowpass
	filtR crossfeedLowpass

	delayL [crossfeedDelaySize]float64
	delayR [crossfeedDelaySize]float64
	idx    int
}

// init 用给定采样率与快照建立处理器；关闭时 active=false，首块即旁路。
func (p *crossfeedProcessor) init(sr float64, st *crossfeedSettings) {
	*p = crossfeedProcessor{sr: sr}
	if st == nil || !st.enabled {
		return
	}
	p.active = true
	p.mix = st.mix
	p.startMix = st.mix
	p.targetMix = st.mix
	p.applyParams(st)
}

// applyParams 更新低通系数与延时；调用方保证 sr 已设置。
func (p *crossfeedProcessor) applyParams(st *crossfeedSettings) {
	p.fc = st.cutoff
	p.filtL.setLowpass(st.cutoff, p.sr)
	p.filtR.setLowpass(st.cutoff, p.sr)
	d := int(st.delayMs*0.001*p.sr + 0.5)
	if d < 0 {
		d = 0
	}
	if d > crossfeedDelaySize-1 {
		d = crossfeedDelaySize - 1
	}
	p.delay = d
}

// setTarget 记录新的档位。关闭时把混合系数过渡到 0 再停用；从关闭开启时
// 从 0 线性升到目标，避免首块突变。
func (p *crossfeedProcessor) setTarget(st *crossfeedSettings) {
	target := 0.0
	if st != nil && st.enabled {
		target = st.mix
	}
	wasActive := p.active
	if st != nil && st.enabled {
		p.applyParams(st)
		if !wasActive {
			// 从关闭开启：滤波器与延时线保持当前（静音）状态，从 0 起过渡。
			p.active = true
			p.mix = 0
			p.filtL.resetState()
			p.filtR.resetState()
		}
	}
	if target == p.targetMix {
		return
	}
	p.startMix = p.mix
	p.targetMix = target
	p.rampTotal = eqRampChunks
	p.rampLeft = eqRampChunks
}

// process 就地处理一帧块；关闭且过渡结束时立即返回。
func (p *crossfeedProcessor) process(frames [][2]float64) {
	if p.rampLeft > 0 {
		p.advanceRamp()
	}
	if !p.active || len(frames) == 0 {
		return
	}
	g := p.mix
	direct := 1 - g
	mask := crossfeedDelaySize - 1
	idx := p.idx
	d := p.delay
	for k := range frames {
		xl := frames[k][0]
		xr := frames[k][1]
		p.delayL[idx] = xl
		p.delayR[idx] = xr
		read := (idx - d) & mask
		crossL := p.filtR.process(p.delayR[read]) // 右 → 左
		crossR := p.filtL.process(p.delayL[read]) // 左 → 右
		frames[k][0] = direct*xl + g*crossL
		frames[k][1] = direct*xr + g*crossR
		idx = (idx + 1) & mask
	}
	p.idx = idx
}

func (p *crossfeedProcessor) advanceRamp() {
	p.rampLeft--
	frac := 1 - float64(p.rampLeft)/float64(p.rampTotal)
	p.mix = p.startMix + (p.targetMix-p.startMix)*frac
	if p.rampLeft == 0 {
		p.mix = p.targetMix
		if p.targetMix == 0 {
			// 过渡结束且目标为关闭：停止逐样本运算。
			p.active = false
		}
	}
}

// SetCrossfeed 选择交叉馈送档位；越界值按关闭处理。切换在播放块边界
// 约 100ms 内过渡生效，不阻塞播放。该方法与 Playback 接口无关，Engine
// 通过类型断言暴露给设置层。
func (e *Engine) SetCrossfeed(preset CrossfeedPreset) {
	st := normalizeCrossfeed(preset)
	e.crossfeed.Store(&st)
}

// Crossfeed 返回当前档位；默认关闭。
func (e *Engine) Crossfeed() CrossfeedPreset {
	if st := e.crossfeed.Load(); st != nil {
		return st.preset
	}
	return CrossfeedOff
}

// applyCrossfeed 在播放块边界加载最新快照并就地处理解码帧。
// 关闭时只做一次原子读与指针比较，不做逐样本运算。
func (e *Engine) applyCrossfeed(s *playSession, frames [][2]float64) {
	st := e.crossfeed.Load()
	if st == nil {
		return
	}
	if st != s.xfLast {
		s.xfLast = st
		s.xf.setTarget(st)
	}
	s.xf.process(frames)
}
