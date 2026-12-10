//go:build !race

package player

import (
	"testing"
	"time"
)

// TestEqualizerCPUBudget 断言一块 1024 帧、10 段全开的处理耗时低于 1ms。
func TestEqualizerCPUBudget(t *testing.T) {
	bands := make([]float64, EqualizerBands)
	for i := range bands {
		bands[i] = 6
	}
	st := normalizeEQ(bands)
	var p eqProcessor
	p.init(testSampleRate, &st)
	frames := makeNoise(1024, 0.2)
	for i := 0; i < 20; i++ { // 预热
		p.process(frames)
	}
	const runs = 200
	start := time.Now()
	for i := 0; i < runs; i++ {
		p.process(frames)
	}
	avg := time.Since(start) / runs
	t.Logf("1024 帧 × 10 段平均耗时 %v", avg)
	if avg >= time.Millisecond {
		t.Fatalf("单块处理平均 %v，超过 1ms 预算", avg)
	}
}
