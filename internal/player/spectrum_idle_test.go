package player

import (
	"math"
	"runtime"
	"testing"
	"time"

	"github.com/rinnki-L/kgo-tui/internal/audio"
)

// TestSpectrumIntervalWithinBudget 断言刷新周期至少 33.4ms，使理论上限不超过
// 30.00fps（34ms → 29.41fps）。
func TestSpectrumIntervalWithinBudget(t *testing.T) {
	const minInterval = 33400 * time.Microsecond
	if fftInterval < minInterval {
		t.Fatalf("fftInterval = %v, want >= %v（≤30.00fps）", fftInterval, minInterval)
	}
	if fps := float64(time.Second) / float64(fftInterval); fps > 30 {
		t.Fatalf("频谱刷新率 = %.2ffps, want <= 30.00", fps)
	}
}

// TestSpectrumFrameZeroAlloc 断言一次频谱刷新（snapshot + FFT + 写快照）不分配。
func TestSpectrumFrameZeroAlloc(t *testing.T) {
	tap := newSpectrumTap(fftSize * 4)
	a := newAnalyzer(48000)
	st := &spectrumState{bars: make([]float32, SpectrumBars)}
	samples := make([]float32, fftSize)
	for i := range samples {
		samples[i] = float32(0.5 * math.Sin(2*math.Pi*440*float64(i)/48000))
	}
	tap.push(samples)

	allocs := testing.AllocsPerRun(200, func() {
		n := tap.snapshot(samples)
		a.update(samples[:n])
		st.set(a.bars())
	})
	if allocs != 0 {
		t.Fatalf("频谱刷新分配 = %v allocs/op, want 0", allocs)
	}
}

// TestSpectrumIdleSuspendsAndResumes 覆盖：空闲时 ticker 停止、挂起期间不消费
// tap 数据、goroutine 不增长；唤醒后恢复计算，随后再次挂起并清空柱值。
func TestSpectrumIdleSuspendsAndResumes(t *testing.T) {
	e := newTestEngine(t, newFakeSink(audio.Format{SampleRate: 48000, Channels: 2}, false))

	// 至少完成一次 tick 后，空闲循环应挂起。
	waitFor(t, "首个频谱 tick", time.Second, func() bool { return e.spectrumTicks.Load() >= 1 })
	idleBase := e.spectrumTicks.Load()
	time.Sleep(5 * fftInterval)
	if got := e.spectrumTicks.Load(); got != idleBase {
		t.Fatalf("空闲时仍在 tick：base=%d got=%d", idleBase, got)
	}

	// 挂起期间写入响亮的 tap 数据，若有 tick 会立即出现能量；应保持全零。
	loud := make([]float32, fftSize)
	for i := range loud {
		loud[i] = float32(0.8 * math.Sin(2*math.Pi*1000*float64(i)/48000))
	}
	g0 := runtime.NumGoroutine()
	e.tap.push(loud)
	time.Sleep(5 * fftInterval)
	if got := e.spectrumTicks.Load(); got != idleBase {
		t.Fatalf("挂起期间被唤醒：base=%d got=%d", idleBase, got)
	}
	for i, v := range e.Spectrum() {
		if v != 0 {
			t.Fatalf("挂起期间 bar[%d] = %v, want 0", i, v)
		}
	}
	if g1 := runtime.NumGoroutine(); g1 > g0+1 {
		t.Fatalf("空闲挂起后 goroutine 增长：%d -> %d", g0, g1)
	}

	// Load/Play 使用的唤醒路径应恢复 tick 并处理积压样本。
	e.notifySpectrum()
	waitFor(t, "唤醒后频谱能量", time.Second, func() bool {
		for _, v := range e.Spectrum() {
			if v > 0.01 {
				return true
			}
		}
		return false
	})
	if got := e.spectrumTicks.Load(); got <= idleBase {
		t.Fatalf("唤醒后 tick 数未增长：base=%d got=%d", idleBase, got)
	}

	// 样本消费完后仍无播放，应再次挂起并把柱值清零。
	waitFor(t, "再次挂起并清空", time.Second, func() bool {
		for _, v := range e.Spectrum() {
			if v != 0 {
				return false
			}
		}
		return true
	})
	resumed := e.spectrumTicks.Load()
	time.Sleep(5 * fftInterval)
	if got := e.spectrumTicks.Load(); got != resumed {
		t.Fatalf("再次挂起失败：resumed=%d got=%d", resumed, got)
	}
}
