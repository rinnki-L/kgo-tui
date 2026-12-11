package player

import (
	"math"
	"sync"
	"time"
)

// 频谱参数：固定 64 柱，1024 点 FFT，刷新上限 30fps。View 只读快照，不做变换。
// 34ms 保证理论帧率 29.41fps，留出调度抖动余量，不会越过 30.00fps。
const (
	SpectrumBars = 64
	fftSize      = 1024
	fftBits      = 10
	fftInterval  = 34 * time.Millisecond
	spectrumMin  = 40.0
	spectrumMax  = 16000.0
	barFall      = 0.82 // 每帧保留比例：慢回落
	// spectrumFloorDB 是可见度的对数下限：低于约 -60dB 视为静音。
	// 直接线性映射会让正常音乐的弱高频（约 0.001–0.05）长期停在最低档，
	// 看起来像没有频谱；换算到 dB 后再映射到 0..1，弱信号也能看出起伏。
	spectrumFloorDB = -60.0
)

// spectrumTap 是解码侧到 FFT 的非阻塞采样环。写满后覆盖最旧样本，
// 生产者永远不等待，因此解码节奏不受 FFT 抖动影响。
type spectrumTap struct {
	mu    sync.Mutex
	buf   []float32
	w     int
	n     int
	fresh int // 上次 snapshot 之后写入的样本数
}

func newSpectrumTap(size int) *spectrumTap {
	return &spectrumTap{buf: make([]float32, size)}
}

// push 写入单声道样本，满了丢最旧的。
func (t *spectrumTap) push(mono []float32) {
	if len(mono) == 0 {
		return
	}
	t.mu.Lock()
	for _, v := range mono {
		t.buf[t.w] = v
		t.w = (t.w + 1) % len(t.buf)
		if t.n < len(t.buf) {
			t.n++
		}
		if t.fresh < len(t.buf) {
			t.fresh++
		}
	}
	t.mu.Unlock()
}

// snapshot 把最近 n 个未消费样本按时间顺序写入 dst，返回写入数量。
// 返回 0 表示自上次调用以来没有新音频，调用方应让柱值自然衰减。
func (t *spectrumTap) snapshot(dst []float32) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := t.fresh
	if n > t.n {
		n = t.n
	}
	if n > len(dst) {
		n = len(dst)
	}
	t.fresh = 0
	if n == 0 {
		return 0
	}
	start := (t.w - n + len(t.buf)) % len(t.buf)
	for i := 0; i < n; i++ {
		dst[i] = t.buf[(start+i)%len(t.buf)]
	}
	return n
}

// spectrumState 保存 UI 可读的柱状快照，读写都用这一把锁。
type spectrumState struct {
	mu   sync.RWMutex
	bars []float32
}

func (s *spectrumState) set(bars []float32) {
	s.mu.Lock()
	copy(s.bars, bars)
	s.mu.Unlock()
}

func (s *spectrumState) snapshot(dst []float32) {
	s.mu.RLock()
	copy(dst, s.bars)
	s.mu.RUnlock()
}

// analyzer 把一窗 PCM 变成对数分布的柱状能量，并对上升/回落做不同处理。
type analyzer struct {
	window  []float64
	re      []float64
	im      []float64
	bitrev  []int
	lo      []int
	hi      []int
	decay   []float32
	sampleK float64
}

func newAnalyzer(sampleRate int) *analyzer {
	a := &analyzer{
		window: make([]float64, fftSize),
		re:     make([]float64, fftSize),
		im:     make([]float64, fftSize),
		bitrev: make([]int, fftSize),
		lo:     make([]int, SpectrumBars),
		hi:     make([]int, SpectrumBars),
		decay:  make([]float32, SpectrumBars),
	}
	for i := 0; i < fftSize; i++ {
		a.window[i] = 0.5 * (1 - math.Cos(2*math.Pi*float64(i)/float64(fftSize-1)))
		a.bitrev[i] = reverseBits(i, fftBits)
	}
	nyquist := float64(sampleRate) / 2
	high := math.Min(spectrumMax, nyquist)
	binHz := float64(sampleRate) / float64(fftSize)
	ratio := math.Pow(high/spectrumMin, 1/float64(SpectrumBars))
	f := spectrumMin
	for b := 0; b < SpectrumBars; b++ {
		next := f * ratio
		lo := int(f / binHz)
		hi := int(next/binHz) + 1
		if lo < 1 {
			lo = 1
		}
		if hi <= lo {
			hi = lo + 1
		}
		if hi > fftSize/2 {
			hi = fftSize / 2
		}
		if lo >= hi {
			lo = hi - 1
		}
		a.lo[b], a.hi[b] = lo, hi
		f = next
	}
	return a
}

func reverseBits(x, bits int) int {
	var r int
	for i := 0; i < bits; i++ {
		r = (r << 1) | (x & 1)
		x >>= 1
	}
	return r
}

// update 用一窗样本（不足补零）刷新柱值；无数据时自然衰减到 0。
func (a *analyzer) update(samples []float32) {
	for i := 0; i < fftSize; i++ {
		var v float64
		if i < len(samples) {
			v = float64(samples[i]) * a.window[i]
		}
		a.re[i] = v
		a.im[i] = 0
	}
	// 位反转置换后再做迭代 FFT。
	for i, j := range a.bitrev {
		if i < j {
			a.re[i], a.re[j] = a.re[j], a.re[i]
			a.im[i], a.im[j] = a.im[j], a.im[i]
		}
	}
	for size := 2; size <= fftSize; size <<= 1 {
		half := size / 2
		step := -2 * math.Pi / float64(size)
		for start := 0; start < fftSize; start += size {
			for k := 0; k < half; k++ {
				wr := math.Cos(step * float64(k))
				wi := math.Sin(step * float64(k))
				i := start + k
				j := i + half
				tr := wr*a.re[j] - wi*a.im[j]
				ti := wr*a.im[j] + wi*a.re[j]
				a.re[j] = a.re[i] - tr
				a.im[j] = a.im[i] - ti
				a.re[i] += tr
				a.im[i] += ti
			}
		}
	}
	hasData := len(samples) > 0
	for b := 0; b < SpectrumBars; b++ {
		var v float32
		if hasData {
			// 取频段内最强的那个 bin，而不是把整段能量按 bin 数平均。
			// 后者在宽频段（高频）会把窄带/稀疏成分摊薄到几乎为零，
			// 这是旧实现“频谱和没有一样”的主要原因。
			var peak float64
			for k := a.lo[b]; k < a.hi[b]; k++ {
				p := a.re[k]*a.re[k] + a.im[k]*a.im[k]
				if p > peak {
					peak = p
				}
			}
			mag := math.Sqrt(peak) / (fftSize / 2)
			// Hann 窗相干增益为 0.5；乘 2 让满幅正弦归一化到 1。
			v = float32(mag * 2)
			v = spectrumLevel(v)
		}
		prev := a.decay[b]
		if v >= prev {
			a.decay[b] = v // 快上升
		} else {
			next := prev*barFall + v*(1-barFall) // 慢回落
			if next < 1e-4 {
				next = 0
			}
			a.decay[b] = next
		}
	}
}

// spectrumLevel 把线性幅度映射到 0..1 的可见度：以 -60dB 为静音底，
// 0dB（满幅）为顶。这样正常音乐里弱的频段也能离开最低档。
func spectrumLevel(v float32) float32 {
	if v <= 0 {
		return 0
	}
	db := 20 * math.Log10(float64(v))
	lvl := (db - spectrumFloorDB) / (0 - spectrumFloorDB)
	if lvl <= 0 {
		return 0
	}
	if lvl >= 1 {
		return 1
	}
	return float32(lvl)
}

func (a *analyzer) bars() []float32 { return a.decay }
