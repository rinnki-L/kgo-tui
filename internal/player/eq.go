package player

import "math"

// 10 段均衡器：中心频率按常见八度间隔排列，增益范围 -12..+12 dB，默认全平。
//
// 设计约束：
//   - 滤波器在解码输出的 [][2]float64 帧上就地处理，位于重采样之后、写 Sink 之前；
//   - 全平（所有段增益为 0）时直接旁路，不做任何运算，输出与输入逐位一致；
//   - 每个声道每段一个二阶峰值（peaking）滤波器，状态与系数放在固定数组里，
//     处理一帧不分配内存；
//   - SetEqualizer 只替换不可变快照（atomic.Pointer），播放 goroutine 每个块加载一次；
//     系数在块边界渐进过渡约 100ms，避免突变爆音；块内不复算系数。

// EqualizerBands 是固定段数，UI 与配置都按这个长度交互。
const EqualizerBands = 10

// 增益边界，单位 dB。
const (
	EqualizerMinGain = -12.0
	EqualizerMaxGain = 12.0
)

// eqRampChunks 是增益切换的过渡块数。一块约 21ms（1024 帧 @48kHz），
// 5 块约 105ms；块内系数固定，块间线性插值到目标增益。
const eqRampChunks = 5

// eqQ 是峰值滤波器的品质因数。八度间隔的 10 段常用 Q≈1.41，
// 相邻段在中心频率处相互影响很小。
const eqQ = 1.41

// equalizerCenters 是各段中心频率（Hz）。
var equalizerCenters = [EqualizerBands]float64{
	31, 62, 125, 250, 500, 1000, 2000, 4000, 8000, 16000,
}

// EqualizerCenterFrequencies 返回各段中心频率的副本，供 UI 标注。
func EqualizerCenterFrequencies() []float64 {
	out := make([]float64, EqualizerBands)
	copy(out, equalizerCenters[:])
	return out
}

// eqSettings 是不可变的均衡器快照，由 Engine 用 atomic.Pointer 发布。
type eqSettings struct {
	bands [EqualizerBands]float64
	flat  bool
}

// normalizeEQ 把外部输入规整为定长、限幅、无 NaN 的段增益。
func normalizeEQ(bands []float64) eqSettings {
	var st eqSettings
	for i := 0; i < EqualizerBands; i++ {
		var g float64
		if i < len(bands) {
			g = bands[i]
		}
		if math.IsNaN(g) || math.IsInf(g, 0) {
			g = 0
		}
		if g < EqualizerMinGain {
			g = EqualizerMinGain
		}
		if g > EqualizerMaxGain {
			g = EqualizerMaxGain
		}
		st.bands[i] = g
	}
	st.flat = true
	for _, g := range st.bands {
		if g != 0 {
			st.flat = false
			break
		}
	}
	return st
}

// eqBiquad 是转置直接 II 型二阶节，状态由两个延时单元保持。
type eqBiquad struct {
	b0, b1, b2 float64
	a1, a2     float64
	z1, z2     float64
}

func (b *eqBiquad) reset() { *b = eqBiquad{b0: 1} }

// eqProcessor 属于单个播放会话，只由解码 goroutine 使用，不需要锁。
type eqProcessor struct {
	sr float64

	bands     [EqualizerBands]float64 // 当前生效增益
	target    [EqualizerBands]float64 // 过渡目标
	rampStart [EqualizerBands]float64 // 过渡起点
	rampLeft  int
	rampTotal int

	filters [EqualizerBands][2]eqBiquad
	active  [EqualizerBands]bool
	any     bool
}

// init 用给定采样率与快照建立处理器；首帧直接使用目标增益，不做过渡。
func (p *eqProcessor) init(sr float64, st *eqSettings) {
	*p = eqProcessor{sr: sr}
	if st == nil {
		for i := range p.filters {
			p.filters[i][0].reset()
			p.filters[i][1].reset()
		}
		return
	}
	p.bands = st.bands
	p.target = st.bands
	p.recompute()
}

// setTarget 记录新的目标增益，从当前生效值过渡。
func (p *eqProcessor) setTarget(bands [EqualizerBands]float64) {
	if bands == p.target {
		return
	}
	p.rampStart = p.bands
	p.target = bands
	p.rampTotal = eqRampChunks
	p.rampLeft = eqRampChunks
}

// process 就地处理一帧块；全平且无过渡时立即返回。
func (p *eqProcessor) process(frames [][2]float64) {
	if p.rampLeft > 0 {
		p.advanceRamp()
	}
	if !p.any || len(frames) == 0 {
		return
	}
	for i := range p.filters {
		if !p.active[i] {
			continue
		}
		fl := &p.filters[i][0]
		fr := &p.filters[i][1]
		for k := range frames {
			xl := frames[k][0]
			yl := fl.b0*xl + fl.z1
			fl.z1 = fl.b1*xl - fl.a1*yl + fl.z2
			fl.z2 = fl.b2*xl - fl.a2*yl
			frames[k][0] = yl

			xr := frames[k][1]
			yr := fr.b0*xr + fr.z1
			fr.z1 = fr.b1*xr - fr.a1*yr + fr.z2
			fr.z2 = fr.b2*xr - fr.a2*yr
			frames[k][1] = yr
		}
	}
}

func (p *eqProcessor) advanceRamp() {
	p.rampLeft--
	frac := 1 - float64(p.rampLeft)/float64(p.rampTotal)
	for i := range p.bands {
		p.bands[i] = p.rampStart[i] + (p.target[i]-p.rampStart[i])*frac
	}
	p.recompute()
}

// recompute 按当前生效增益更新系数。过渡期间只改系数，保留滤波器状态，
// 让声音连续；某段从旁路重新启用时状态归零，避免旧能量被放大。
func (p *eqProcessor) recompute() {
	p.any = false
	for i, g := range p.bands {
		f0 := equalizerCenters[i]
		want := math.Abs(g) > 1e-3 && f0 < p.sr*0.45
		if !want {
			if p.active[i] {
				p.active[i] = false
				p.filters[i][0].reset()
				p.filters[i][1].reset()
			}
			continue
		}
		if !p.active[i] {
			p.active[i] = true
			p.filters[i][0].reset()
			p.filters[i][1].reset()
		}
		b0, b1, b2, a1, a2 := peakingCoefficients(f0, g, p.sr)
		p.filters[i][0].b0, p.filters[i][0].b1, p.filters[i][0].b2 = b0, b1, b2
		p.filters[i][0].a1, p.filters[i][0].a2 = a1, a2
		p.filters[i][1].b0, p.filters[i][1].b1, p.filters[i][1].b2 = b0, b1, b2
		p.filters[i][1].a1, p.filters[i][1].a2 = a1, a2
		p.any = true
	}
}

// peakingCoefficients 用 RBJ cookbook 的峰值滤波公式，返回已按 a0 归一的系数。
// 中心频率处的幅度增益为 10^(gainDB/20)。
func peakingCoefficients(f0, gainDB, sr float64) (b0, b1, b2, a1, a2 float64) {
	A := math.Pow(10, gainDB/40)
	w0 := 2 * math.Pi * f0 / sr
	cosw := math.Cos(w0)
	sinw := math.Sin(w0)
	alpha := sinw / (2 * eqQ)
	a0 := 1 + alpha/A
	inv := 1 / a0
	b0 = (1 + alpha*A) * inv
	b1 = -2 * cosw * inv
	b2 = (1 - alpha*A) * inv
	a1 = -2 * cosw * inv
	a2 = (1 - alpha/A) * inv
	return
}

// SetEqualizer 设置 10 段增益（dB）。长度不足补 0，多余忽略；越界夹到
// [-12, +12]，NaN/Inf 视为 0。切换在播放块边界渐进生效，不阻塞播放。
// 该方法与 Playback 接口无关，Engine 通过类型断言暴露给设置层。
func (e *Engine) SetEqualizer(bands []float64) {
	st := normalizeEQ(bands)
	e.eq.Store(&st)
}

// Equalizer 返回当前段增益的独立副本（dB）。全平返回 10 个 0。
func (e *Engine) Equalizer() []float64 {
	out := make([]float64, EqualizerBands)
	if st := e.eq.Load(); st != nil {
		copy(out, st.bands[:])
	}
	return out
}

// applyEqualizer 在播放块边界加载最新快照并就地处理解码帧。
// 只有快照指针变化时才通知处理器开始过渡，稳态下每块只做一次原子读。
func (e *Engine) applyEqualizer(s *playSession, frames [][2]float64) {
	st := e.eq.Load()
	if st == nil {
		return
	}
	if st != s.eqLast {
		s.eqLast = st
		s.eq.setTarget(st.bands)
	}
	s.eq.process(frames)
}
