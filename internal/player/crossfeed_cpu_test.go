//go:build !race

package player

import (
	"testing"
	"time"
)

// TestCrossfeedCPUBudget 实测一块 1024 帧、强档（两级低通 × 2 声道 + 延时线）
// 的处理耗时，并要求远低于实时预算的 1ms。
func TestCrossfeedCPUBudget(t *testing.T) {
	var p crossfeedProcessor
	p.init(testSampleRate, specFor(CrossfeedStrong))
	frames := makeNoise(1024, 0.2)
	for i := 0; i < 20; i++ { // 预热
		p.process(frames)
	}
	const runs = 500
	start := time.Now()
	for i := 0; i < runs; i++ {
		p.process(frames)
	}
	avg := time.Since(start) / runs
	t.Logf("1024 帧强档平均耗时 %v", avg)
	if avg >= time.Millisecond {
		t.Fatalf("单块处理平均 %v，超过 1ms 预算", avg)
	}
}

// BenchmarkCrossfeedStrong1024 测量强档处理一块 1024 帧的吞吐。
func BenchmarkCrossfeedStrong1024(b *testing.B) {
	var p crossfeedProcessor
	p.init(testSampleRate, specFor(CrossfeedStrong))
	frames := makeNoise(1024, 0.2)
	b.ReportAllocs()
	b.SetBytes(int64(len(frames) * 2 * 8))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p.process(frames)
	}
}
