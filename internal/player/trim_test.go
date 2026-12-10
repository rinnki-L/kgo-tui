package player

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gopxl/beep/v2"
)

// openProbedFixture 通过 Range 服务器建立流、探测并打开解码器。
// 清理函数负责关闭流并等待后台下载 goroutine 退出。
func openProbedFixture(t *testing.T, path string) (*byteStream, mediaInfo, beep.StreamSeekCloser, beep.Format) {
	t.Helper()
	_, srv := newRangeServer(t, path)
	st, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	stream := newByteStream(context.Background(), srv.URL, st.Size(), streamConfig{client: srv.Client()})
	t.Cleanup(func() {
		_ = stream.Close()
		stream.wait()
	})
	info, err := probe(stream, "")
	if err != nil {
		t.Fatalf("probe: %v", err)
	}
	decoder, format, err := openDecoder(stream, info)
	if err != nil {
		t.Fatalf("openDecoder: %v", err)
	}
	t.Cleanup(func() { _ = decoder.Close() })
	return stream, info, decoder, format
}

// drainSource 以源采样率解码并统计输出样本数。
func drainSource(t *testing.T, decoder beep.Streamer) int {
	t.Helper()
	buf := make([][2]float64, 1024)
	total := 0
	for {
		n, ok := decoder.Stream(buf)
		total += n
		if !ok {
			return total
		}
	}
}

// TestMP3TrimMatchesFFprobe 断言 sample.mp3 在裁剪后正好 88200 样本（2.000s
// @44.1kHz），与 ffprobe 的 duration=2.000000 一致；未裁剪时是 79×1152=91008。
func TestMP3TrimMatchesFFprobe(t *testing.T) {
	const path = "testdata/sample.mp3"

	// 未裁剪的原始解码长度，作为“裁剪前”对照（直接 openDecoder，不 applyTrim）。
	_, _, rawDecoder, rawFormat := openProbedFixture(t, path)
	raw := drainSource(t, rawDecoder)
	if raw != 79*1152 {
		t.Fatalf("原始解码 = %d 样本, want %d", raw, 79*1152)
	}
	if rawFormat.SampleRate != 44100 {
		t.Fatalf("源采样率 = %d, want 44100", rawFormat.SampleRate)
	}

	// 裁剪后：88200 = 78×1152 − 576 − 1080。
	_, info, decoder, format := openProbedFixture(t, path)
	if info.mp3Trim == nil {
		t.Fatal("probe 未解析出 LAME delay/padding")
	}
	if info.mp3Trim.skip != 1152+576 || info.mp3Trim.length != 88200 {
		t.Fatalf("trim = %+v, want skip 1728 length 88200", *info.mp3Trim)
	}
	if info.duration != 2*time.Second {
		t.Fatalf("探测时长 = %v, want 2.000s", info.duration)
	}
	if format.SampleRate != 44100 {
		t.Fatalf("源采样率 = %d, want 44100", format.SampleRate)
	}
	got := drainSource(t, applyTrim(info, decoder))
	if got != 88200 {
		t.Fatalf("裁剪后解码 = %d 样本, want 88200", got)
	}

	// 裁剪后的第一块不应再是全零的 Xing/Info 静音帧。
	_, _, fresh, _ := openProbedFixture(t, path)
	trimmed := applyTrim(info, fresh)
	var first [1024][2]float64
	n, _ := trimmed.Stream(first[:])
	allZero := true
	for i := 0; i < n; i++ {
		if first[i][0] != 0 || first[i][1] != 0 {
			allZero = false
			break
		}
	}
	if n == 0 || allZero {
		t.Fatalf("裁剪后首块仍全零（n=%d）", n)
	}
	t.Logf("裁剪前 %d 样本(%.6fs) → 裁剪后 %d 样本(%.6fs)",
		raw, float64(raw)/44100, got, float64(got)/44100)
}

// TestMP3WithoutLAMETagKeepsLegacyBehavior 断言没有 Xing/Info 标签时不裁剪，
// 仍按旧路径输出全部解码样本，避免把普通 MP3 的音频误裁掉。
func TestMP3WithoutLAMETagKeepsLegacyBehavior(t *testing.T) {
	const src = "testdata/sample.mp3"
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatalf("读取样本: %v", err)
	}
	copy(data[81:85], []byte("Nope")) // 破坏 Info 标签，保留 Xing 帧音频数据
	dir := t.TempDir()
	path := filepath.Join(dir, "notag.mp3")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("写临时样本: %v", err)
	}

	_, info, decoder, _ := openProbedFixture(t, path)
	if info.mp3Trim != nil {
		t.Fatalf("无标签时不应裁剪: %+v", info.mp3Trim)
	}
	if got := drainSource(t, decoder); got != 79*1152 {
		t.Fatalf("无标签解码 = %d 样本, want %d（保持旧行为）", got, 79*1152)
	}
}

// zeroStream 是不做任何裁剪的确定性样本源，用于比较包装层开销。
type zeroStream struct{ left int }

func (z *zeroStream) Stream(s [][2]float64) (int, bool) {
	if z.left <= 0 {
		return 0, false
	}
	n := len(s)
	if n > z.left {
		n = z.left
	}
	for i := 0; i < n; i++ {
		s[i] = [2]float64{0.1, -0.1}
	}
	z.left -= n
	return n, z.left > 0
}
func (z *zeroStream) Err() error    { return nil }
func (z *zeroStream) Len() int      { return 88200 }
func (z *zeroStream) Position() int { return 0 }
func (z *zeroStream) Seek(p int) error {
	z.left = 88200 - p
	return nil
}
func (z *zeroStream) Close() error { return nil }

func BenchmarkTrimStream(b *testing.B) {
	buf := make([][2]float64, chunkFrames)
	src := &zeroStream{left: 88200}
	tr := &trimmedStream{
		inner:      src,
		skip:       1728,
		initSkip:   1728,
		remaining:  88200,
		length:     88200,
		haveLength: true,
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		src.left = 88200
		tr.skip = 1728
		tr.remaining = 88200
		for {
			n, ok := tr.Stream(buf)
			if !ok || n == 0 {
				break
			}
		}
	}
}

func BenchmarkRawStream(b *testing.B) {
	buf := make([][2]float64, chunkFrames)
	src := &zeroStream{left: 88200}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		src.left = 88200
		for {
			n, ok := src.Stream(buf)
			if !ok || n == 0 {
				break
			}
		}
	}
}
