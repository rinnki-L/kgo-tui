package player

import (
	"math"
	"sync"
	"testing"
	"time"

	"github.com/rinnki-L/kgo-tui/internal/audio"
)

const testSampleRate = 48000.0

func makeSine(n int, freq, amp float64) [][2]float64 {
	out := make([][2]float64, n)
	for i := range out {
		v := amp * math.Sin(2*math.Pi*freq*float64(i)/testSampleRate)
		out[i] = [2]float64{v, v}
	}
	return out
}

// makeNoise 生成确定性的双边白噪声，便于重复断言。
func makeNoise(n int, amp float64) [][2]float64 {
	out := make([][2]float64, n)
	x := uint32(0x12345678)
	for i := range out {
		x = x*1664525 + 1013904223
		l := (float64(x)/float64(math.MaxUint32) - 0.5) * 2 * amp
		x = x*1664525 + 1013904223
		r := (float64(x)/float64(math.MaxUint32) - 0.5) * 2 * amp
		out[i] = [2]float64{l, r}
	}
	return out
}

func cloneFrames(frames [][2]float64) [][2]float64 {
	out := make([][2]float64, len(frames))
	copy(out, frames)
	return out
}

func rmsFrames(frames [][2]float64) float64 {
	if len(frames) == 0 {
		return 0
	}
	var sum float64
	for _, f := range frames {
		sum += f[0]*f[0] + f[1]*f[1]
	}
	return math.Sqrt(sum / float64(len(frames)*2))
}

func processChunks(p *eqProcessor, frames [][2]float64) {
	const chunk = 1024
	for start := 0; start < len(frames); start += chunk {
		end := start + chunk
		if end > len(frames) {
			end = len(frames)
		}
		p.process(frames[start:end])
	}
}

func settingsWith(band int, gain float64) *eqSettings {
	bands := make([]float64, EqualizerBands)
	bands[band] = gain
	st := normalizeEQ(bands)
	return &st
}

// TestEqualizerFlatIdentity 断言全平（默认）旁路，输出与输入逐位一致。
func TestEqualizerFlatIdentity(t *testing.T) {
	in := makeNoise(4096, 0.5)
	want := cloneFrames(in)
	var p eqProcessor
	p.init(testSampleRate, &eqSettings{flat: true})
	processChunks(&p, in)
	for i := range in {
		if in[i] != want[i] {
			t.Fatalf("全平输出在帧 %d 改变: got %v want %v", i, in[i], want[i])
		}
	}
	if p.any {
		t.Fatal("全平处理器不应启用任何滤波器")
	}
}

// TestEqualizerBandGain 逐段用中心频率正弦验证增益方向与幅度。
func TestEqualizerBandGain(t *testing.T) {
	const n = 48000 // 1s，末 0.5s 用于测量，足够低频段稳定
	const half = n / 2
	for band := 0; band < EqualizerBands; band++ {
		for _, gain := range []float64{6, -9} {
			freq := equalizerCenters[band]
			in := makeSine(n, freq, 0.4)
			base := rmsFrames(in[half:])
			work := cloneFrames(in)
			var p eqProcessor
			p.init(testSampleRate, settingsWith(band, gain))
			if !p.any {
				t.Fatalf("第 %d 段增益 %+.0fdB 未启用滤波器", band, gain)
			}
			processChunks(&p, work)
			got := rmsFrames(work[half:])
			want := base * math.Pow(10, gain/20)
			rel := math.Abs(got-want) / want
			t.Logf("band=%2.0fHz gain=%+.0fdB rms %.4f → %.4f (期望 %.4f, 偏差 %.2f%%)",
				freq, gain, base, got, want, rel*100)
			if rel > 0.06 {
				t.Errorf("第 %d 段 %+.0fdB: 中心频率幅度 %.4f, 期望 %.4f, 偏差 %.1f%%",
					band, gain, got, want, rel*100)
			}
		}
	}
}

// TestEqualizerWhiteNoiseBoost 断言整体提升时能量方向正确。
func TestEqualizerWhiteNoiseBoost(t *testing.T) {
	in := makeNoise(48000, 0.2)
	base := rmsFrames(in)
	work := cloneFrames(in)
	bands := make([]float64, EqualizerBands)
	for i := range bands {
		bands[i] = 12
	}
	st := normalizeEQ(bands)
	var p eqProcessor
	p.init(testSampleRate, &st)
	processChunks(&p, work)
	got := rmsFrames(work)
	t.Logf("白噪声全段 +12dB: RMS %.4f → %.4f (×%.2f)", base, got, got/base)
	if got <= base*1.5 {
		t.Fatalf("全段 +12dB 后 RMS %.4f 未明显高于输入 %.4f", got, base)
	}
}

// TestEqualizerProcessNoAlloc 断言处理一块 1024 帧不分配内存。
func TestEqualizerProcessNoAlloc(t *testing.T) {
	bands := make([]float64, EqualizerBands)
	for i := range bands {
		bands[i] = 6
	}
	st := normalizeEQ(bands)
	var p eqProcessor
	p.init(testSampleRate, &st)
	frames := makeNoise(1024, 0.2)
	allocs := testing.AllocsPerRun(100, func() {
		p.process(frames)
	})
	if allocs > 0 {
		t.Fatalf("每块 1024 帧分配 %.2f 次，期望 0", allocs)
	}
}

// TestEngineEqualizerSnapshot 覆盖 Engine 的快照、限幅与默认全平。
func TestEngineEqualizerSnapshot(t *testing.T) {
	sink := newFakeSink(audio.Format{SampleRate: 48000, Channels: 2}, false)
	e := newTestEngine(t, sink)
	for i, g := range e.Equalizer() {
		if g != 0 {
			t.Fatalf("默认第 %d 段 = %v, want 0", i, g)
		}
	}
	e.SetEqualizer([]float64{99, -99, math.NaN(), math.Inf(1), 3})
	got := e.Equalizer()
	want := []float64{12, -12, 0, 0, 3, 0, 0, 0, 0, 0}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("第 %d 段 = %v, want %v", i, got[i], want[i])
		}
	}
	e.SetEqualizer(nil)
	for i, g := range e.Equalizer() {
		if g != 0 {
			t.Fatalf("清空后第 %d 段 = %v, want 0", i, g)
		}
	}
}

// TestEngineEqualizerConcurrentWithPlayback 在真实播放路径上并发调整均衡器，
// 配合 -race 检查快照发布与播放读取之间没有数据竞争。
func TestEngineEqualizerConcurrentWithPlayback(t *testing.T) {
	const path = "testdata/sample.wav"
	_, srv := newRangeServer(t, path)
	sink := newFakeSink(audio.Format{SampleRate: 48000, Channels: 2}, true)
	e := newTestEngine(t, sink)
	loadFixture(t, e, srv, path)
	if err := e.Play(); err != nil {
		t.Fatalf("Play: %v", err)
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		bands := make([]float64, EqualizerBands)
		for i := 0; i < 2000; i++ {
			for j := range bands {
				bands[j] = 0
			}
			bands[i%EqualizerBands] = float64(i%25) - 12
			e.SetEqualizer(bands)
			_ = e.Equalizer()
		}
	}()

	sink.release(400)
	waitFor(t, "均衡器并发期间持续写入", 2*time.Second, func() bool {
		return sink.writeCount() >= 5
	})
	wg.Wait()
	if err := e.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}
