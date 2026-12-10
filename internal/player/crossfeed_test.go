package player

import (
	"math"
	"sync"
	"testing"
	"time"

	"github.com/rinnki-L/kgo-tui/internal/audio"
)

// makeLeftOnly 生成只有左声道有信号的正弦，用于观察对侧串扰。
func makeLeftOnly(n int, freq, amp float64) [][2]float64 {
	out := make([][2]float64, n)
	for i := range out {
		v := amp * math.Sin(2*math.Pi*freq*float64(i)/testSampleRate)
		out[i] = [2]float64{v, 0}
	}
	return out
}

// makeAntiPhase 生成左右反相的宽立体声正弦，侧信号为满幅。
func makeAntiPhase(n int, freq, amp float64) [][2]float64 {
	out := make([][2]float64, n)
	for i := range out {
		v := amp * math.Sin(2*math.Pi*freq*float64(i)/testSampleRate)
		out[i] = [2]float64{v, -v}
	}
	return out
}

func channelRMS(frames [][2]float64, ch int) float64 {
	if len(frames) == 0 {
		return 0
	}
	var sum float64
	for _, f := range frames {
		sum += f[ch] * f[ch]
	}
	return math.Sqrt(sum / float64(len(frames)))
}

func sideRMS(frames [][2]float64) float64 {
	if len(frames) == 0 {
		return 0
	}
	var sum float64
	for _, f := range frames {
		s := (f[0] - f[1]) * 0.5
		sum += s * s
	}
	return math.Sqrt(sum / float64(len(frames)))
}

func processCrossfeedChunks(p *crossfeedProcessor, frames [][2]float64) {
	const chunk = 1024
	for start := 0; start < len(frames); start += chunk {
		end := start + chunk
		if end > len(frames) {
			end = len(frames)
		}
		p.process(frames[start:end])
	}
}

func specFor(preset CrossfeedPreset) *crossfeedSettings {
	st := normalizeCrossfeed(preset)
	return &st
}

// TestCrossfeedOffIdentity 断言关闭时输出与输入逐位一致且不做逐样本运算。
func TestCrossfeedOffIdentity(t *testing.T) {
	in := makeNoise(4096, 0.5)
	want := cloneFrames(in)
	var p crossfeedProcessor
	p.init(testSampleRate, specFor(CrossfeedOff))
	processCrossfeedChunks(&p, in)
	for i := range in {
		if in[i] != want[i] {
			t.Fatalf("关闭时第 %d 帧改变: got %v want %v", i, in[i], want[i])
		}
	}
	if p.active {
		t.Fatal("关闭的处理器不应处于活动状态")
	}
}

// TestCrossfeedMonoLowFrequencyPreserved 断言单声道低频内容在强档下电平
// 基本不变（经典交叉馈送在直流处直通与串扰之和为 1）。
func TestCrossfeedMonoLowFrequencyPreserved(t *testing.T) {
	const n = 48000
	in := makeSine(n, 50, 0.5)
	before := channelRMS(in[n/2:], 0)
	var p crossfeedProcessor
	p.init(testSampleRate, specFor(CrossfeedStrong))
	processCrossfeedChunks(&p, in)
	after := channelRMS(in[n/2:], 0)
	t.Logf("单声道 50Hz RMS: %.4f → %.4f", before, after)
	if math.Abs(after-before) > before*0.02 {
		t.Fatalf("单声道低频电平变化过大: %.4f → %.4f", before, after)
	}
}

// TestCrossfeedOppositeChannelEnergy 断言低频只出现在左声道时，右声道获得
// 低通后的能量；高频则几乎不串到右声道。
func TestCrossfeedOppositeChannelEnergy(t *testing.T) {
	const n = 48000
	low := makeLeftOnly(n, 200, 0.5)
	wantLow := channelRMS(low[n/2:], 1)
	if wantLow != 0 {
		t.Fatal("构造失误：左声道测试信号右声道本应为零")
	}
	var p crossfeedProcessor
	p.init(testSampleRate, specFor(CrossfeedMedium))
	processCrossfeedChunks(&p, low)
	gotLow := channelRMS(low[n/2:], 1)
	if gotLow < 0.02 {
		t.Fatalf("200Hz 左声道输入后右声道 RMS %.5f 过低，未出现低频串扰", gotLow)
	}

	high := makeLeftOnly(n, 8000, 0.5)
	var ph crossfeedProcessor
	ph.init(testSampleRate, specFor(CrossfeedMedium))
	processCrossfeedChunks(&ph, high)
	gotHigh := channelRMS(high[n/2:], 1)
	t.Logf("对侧能量: 200Hz RMS %.5f, 8kHz RMS %.5f", gotLow, gotHigh)
	if gotHigh >= gotLow*0.1 {
		t.Fatalf("8kHz 串扰 RMS %.5f 应远低于低频串扰 %.5f", gotHigh, gotLow)
	}
}

// TestCrossfeedNarrowsWideStereo 断言反相低频宽立体声的侧信号被收窄，
// 且中置（单声道）分量基本不变。
func TestCrossfeedNarrowsWideStereo(t *testing.T) {
	const n = 48000
	in := makeAntiPhase(n, 300, 0.4)
	beforeSide := sideRMS(in[n/2:])

	var p crossfeedProcessor
	p.init(testSampleRate, specFor(CrossfeedStrong))
	processCrossfeedChunks(&p, in)

	afterSide := sideRMS(in[n/2:])
	t.Logf("强档侧信号 RMS: %.4f → %.4f (收窄 %.0f%%)", beforeSide, afterSide, (1-afterSide/beforeSide)*100)
	if afterSide >= beforeSide*0.8 {
		t.Fatalf("强档侧信号 RMS %.4f 未明显低于输入 %.4f", afterSide, beforeSide)
	}
}

// TestCrossfeedPresetMonotonic 断言档位越强，对侧低频能量越大，说明混合
// 系数可测且单调。
func TestCrossfeedPresetMonotonic(t *testing.T) {
	const n = 24000
	var prev float64
	for _, preset := range []CrossfeedPreset{CrossfeedLight, CrossfeedMedium, CrossfeedStrong} {
		in := makeLeftOnly(n, 200, 0.5)
		var p crossfeedProcessor
		p.init(testSampleRate, specFor(preset))
		processCrossfeedChunks(&p, in)
		got := channelRMS(in[n/2:], 1)
		t.Logf("%s档对侧 RMS %.5f (mix=%.2f)", preset, got, crossfeedSpecs[preset].mix)
		if got <= prev {
			t.Fatalf("%s档对侧能量 %.5f 未高于上一档 %.5f", preset, got, prev)
		}
		prev = got
	}
}

// crossfeedMagnitude 用一阶低通系数计算数字频率响应幅度，作为截止频率的可测依据。
func crossfeedMagnitude(f *crossfeedLowpass, freq, sr float64) float64 {
	w := 2 * math.Pi * freq / sr
	// 分母 1 - (1-a)·e^{-jw}
	dr := 1 - (1-f.a)*math.Cos(w)
	di := (1 - f.a) * math.Sin(w)
	return f.a / math.Hypot(dr, di)
}

// TestCrossfeedLowpassCutoff 断言低通在直流为 1，在截止频率约 -3dB，高频显著衰减。
func TestCrossfeedLowpassCutoff(t *testing.T) {
	for _, preset := range []CrossfeedPreset{CrossfeedLight, CrossfeedMedium, CrossfeedStrong} {
		fc := crossfeedSpecs[preset].cutoff
		var f crossfeedLowpass
		f.setLowpass(fc, testSampleRate)
		dc := crossfeedMagnitude(&f, 1, testSampleRate)
		atCut := crossfeedMagnitude(&f, fc, testSampleRate)
		high := crossfeedMagnitude(&f, 8000, testSampleRate)
		t.Logf("%s档 fc=%.0fHz: |H(1Hz)|=%.3f |H(fc)|=%.3f |H(8kHz)|=%.4f", preset, fc, dc, atCut, high)
		if math.Abs(dc-1) > 0.01 {
			t.Errorf("%s档直流增益 %.4f, 期望约 1", preset, dc)
		}
		if math.Abs(atCut-math.Sqrt2/2) > 0.02 {
			t.Errorf("%s档截止频率增益 %.4f, 期望约 -3dB(0.707)", preset, atCut)
		}
		if high > 0.1 {
			t.Errorf("%s档 8kHz 衰减不足: %.4f", preset, high)
		}
	}
}

// TestCrossfeedSpecsBounded 约束参数范围：混合系数小于 0.5，截止与延时为正。
func TestCrossfeedSpecsBounded(t *testing.T) {
	for _, preset := range []CrossfeedPreset{CrossfeedLight, CrossfeedMedium, CrossfeedStrong} {
		s := crossfeedSpecs[preset]
		if s.mix <= 0 || s.mix >= 0.5 {
			t.Errorf("%s档 mix=%.3f 超出 (0, 0.5)", preset, s.mix)
		}
		if s.cutoff <= 0 || s.delayMs <= 0 {
			t.Errorf("%s档参数非法: cutoff=%.1f delayMs=%.2f", preset, s.cutoff, s.delayMs)
		}
	}
}

// TestCrossfeedProcessNoAlloc 断言处理一块 1024 帧不分配内存。
func TestCrossfeedProcessNoAlloc(t *testing.T) {
	var p crossfeedProcessor
	p.init(testSampleRate, specFor(CrossfeedStrong))
	frames := makeNoise(1024, 0.2)
	allocs := testing.AllocsPerRun(100, func() {
		p.process(frames)
	})
	if allocs > 0 {
		t.Fatalf("每块 1024 帧分配 %.2f 次，期望 0", allocs)
	}
}

// TestCrossfeedTransitionRamp 断言从关闭切到强档时混合系数在多个块内渐进，
// 首个处理块的串扰低于稳态，避免切换爆音。
func TestCrossfeedTransitionRamp(t *testing.T) {
	in := makeLeftOnly(1024*6, 200, 0.5)
	var p crossfeedProcessor
	p.init(testSampleRate, specFor(CrossfeedOff))

	// 先按关闭状态处理一块，确认旁路。
	first := cloneFrames(in[:1024])
	p.process(first)

	p.setTarget(specFor(CrossfeedStrong))
	blockRMS := make([]float64, 0, 6)
	for i := 0; i < 6; i++ {
		blk := in[i*1024 : (i+1)*1024]
		p.process(blk)
		blockRMS = append(blockRMS, channelRMS(blk, 1))
	}
	t.Logf("切换后逐块对侧 RMS: %v", blockRMS)
	if blockRMS[0] >= blockRMS[len(blockRMS)-1] {
		t.Fatalf("首块对侧能量 %.5f 未低于稳态 %.5f，过渡未生效", blockRMS[0], blockRMS[len(blockRMS)-1])
	}
	if !p.active || p.mix != crossfeedSpecs[CrossfeedStrong].mix {
		t.Fatalf("过渡结束后状态异常: active=%v mix=%.3f", p.active, p.mix)
	}
}

// TestEngineCrossfeedSnapshot 覆盖默认关闭、设置与非法值回落。
func TestEngineCrossfeedSnapshot(t *testing.T) {
	sink := newFakeSink(audio.Format{SampleRate: 48000, Channels: 2}, false)
	e := newTestEngine(t, sink)
	if got := e.Crossfeed(); got != CrossfeedOff {
		t.Fatalf("默认档位 = %v, want %v", got, CrossfeedOff)
	}
	e.SetCrossfeed(CrossfeedStrong)
	if got := e.Crossfeed(); got != CrossfeedStrong {
		t.Fatalf("设置后档位 = %v, want %v", got, CrossfeedStrong)
	}
	e.SetCrossfeed(CrossfeedPreset(99))
	if got := e.Crossfeed(); got != CrossfeedOff {
		t.Fatalf("非法档位应回落到关闭，得到 %v", got)
	}
}

// TestEngineCrossfeedConcurrentWithPlayback 在真实播放路径上并发切换档位，
// 配合 -race 检查快照发布与播放读取之间没有数据竞争。
func TestEngineCrossfeedConcurrentWithPlayback(t *testing.T) {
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
		presets := CrossfeedPresets()
		for i := 0; i < 2000; i++ {
			e.SetCrossfeed(presets[i%len(presets)])
			_ = e.Crossfeed()
		}
	}()

	sink.release(400)
	waitFor(t, "交叉馈送并发期间持续写入", 2*time.Second, func() bool {
		return sink.writeCount() >= 5
	})
	wg.Wait()
	if err := e.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}
