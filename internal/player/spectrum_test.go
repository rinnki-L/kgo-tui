package player

import (
	"math"
	"testing"
)

// TestSpectrumLevelDBCompression 锁定对数可见度映射：正常音乐的弱信号
// （约 0.01）不再停在最低档，而静音仍严格为 0。
func TestSpectrumLevelDBCompression(t *testing.T) {
	cases := []struct {
		in   float32
		want float32
	}{
		{0, 0},
		{0.001, 0},
		{0.01, 0.333},
		{0.1, 0.667},
		{1, 1},
	}
	for _, tc := range cases {
		got := spectrumLevel(tc.in)
		if math.Abs(float64(got-tc.want)) > 0.01 {
			t.Fatalf("spectrumLevel(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

// TestAnalyzerWeakToneStaysVisible 保证 1% 幅度的正弦也能明显抬柱，
// 不会因为频段平均或线性映射而“像没有频谱”。
func TestAnalyzerWeakToneStaysVisible(t *testing.T) {
	const rate = 48000
	a := newAnalyzer(rate)
	samples := make([]float32, fftSize)
	for i := range samples {
		samples[i] = float32(0.01 * math.Sin(2*math.Pi*880*float64(i)/rate))
	}
	a.update(samples)
	var max float32
	for _, v := range a.bars() {
		if v > max {
			max = v
		}
	}
	if max < 0.25 {
		t.Fatalf("1%% 幅度正弦的最大柱 = %v，期望 >= 0.25", max)
	}
}

func TestAnalyzerBarsRangeAndDecay(t *testing.T) {
	const rate = 48000
	a := newAnalyzer(rate)
	samples := make([]float32, fftSize)
	for i := range samples {
		samples[i] = float32(0.5 * math.Sin(2*math.Pi*440*float64(i)/rate))
	}
	for i := 0; i < 4; i++ {
		a.update(samples)
	}
	bars := a.bars()
	if len(bars) != SpectrumBars {
		t.Fatalf("柱数 = %d, want %d", len(bars), SpectrumBars)
	}
	var max float32
	maxIdx := -1
	for i, v := range bars {
		if v < 0 || v > 1 || math.IsNaN(float64(v)) {
			t.Fatalf("bar[%d] = %v 超出 [0,1]", i, v)
		}
		if v > max {
			max, maxIdx = v, i
		}
	}
	if max < 0.1 {
		t.Fatalf("最大柱值 = %v, 期望 440Hz 有明显能量", max)
	}
	// 440Hz 在对数频段里大约落在第 25 根柱。
	if maxIdx < 20 || maxIdx > 31 {
		t.Fatalf("能量峰在 bar %d，期望 20..31（440Hz）", maxIdx)
	}

	for i := 0; i < 200; i++ {
		a.update(nil)
	}
	for i, v := range a.bars() {
		if v != 0 {
			t.Fatalf("静音 200 帧后 bar[%d] = %v, want 0", i, v)
		}
	}
}

func TestTapKeepsNewestSamples(t *testing.T) {
	tap := newSpectrumTap(8)
	in := make([]float32, 10)
	for i := range in {
		in[i] = float32(i + 1)
	}
	tap.push(in)
	out := make([]float32, 8)
	n := tap.snapshot(out)
	if n != 8 {
		t.Fatalf("snapshot n = %d, want 8", n)
	}
	for i, v := range out {
		if want := float32(i + 3); v != want {
			t.Fatalf("out[%d] = %v, want %v（应保留最新样本）", i, v, want)
		}
	}
	if n := tap.snapshot(out); n != 0 {
		t.Fatalf("无新样本时 snapshot = %d, want 0", n)
	}
}

func TestAnalyzerFastAttackSlowRelease(t *testing.T) {
	a := newAnalyzer(48000)
	loud := make([]float32, fftSize)
	for i := range loud {
		loud[i] = float32(0.8 * math.Sin(2*math.Pi*1000*float64(i)/48000))
	}
	a.update(loud)
	peak, peakIdx := float32(0), -1
	for i, v := range a.bars() {
		if v > peak {
			peak, peakIdx = v, i
		}
	}
	if peakIdx < 0 || peak <= 0 {
		t.Fatal("首帧上升失败")
	}
	a.update(nil)
	if got := a.bars()[peakIdx]; got <= 0 || got >= peak {
		t.Fatalf("回落不符合预期: peak=%v next=%v", peak, got)
	}
	if got := a.bars()[peakIdx]; got < peak*0.7 {
		t.Fatalf("回落过快: peak=%v next=%v", peak, got)
	}
}

func BenchmarkAnalyzerUpdate(b *testing.B) {
	a := newAnalyzer(48000)
	samples := make([]float32, fftSize)
	for i := range samples {
		samples[i] = float32(0.5 * math.Sin(2*math.Pi*440*float64(i)/48000))
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		a.update(samples)
	}
}
