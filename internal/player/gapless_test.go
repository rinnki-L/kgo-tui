package player

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/rinnki-L/kgo-tui/internal/audio"
	"github.com/rinnki-L/kgo-tui/internal/kugou"
)

// copyFrames 返回已写出交错的 PCM 副本（不持锁返回内部切片）。
func (f *fakeSink) copyFrames() []float32 {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]float32, len(f.frames))
	copy(out, f.frames)
	return out
}

func (f *fakeSink) flushCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.flushes
}

// maxZeroRun 返回 [from,to) 帧范围内两声道同时为 0 的最长连续帧数。
func maxZeroRun(frames []float32, from, to int) int {
	longest, run := 0, 0
	for i := from; i < to && i*2+1 < len(frames); i++ {
		if frames[i*2] == 0 && frames[i*2+1] == 0 {
			run++
			if run > longest {
				longest = run
			}
		} else {
			run = 0
		}
	}
	return longest
}

// TestEngineGaplessJoinsTwoTracks 验证两首 2 秒 MP3 在同一 Sink 上连续输出
// 4 秒（48kHz 下 192000 帧），边界没有全零静音间隙、不 Flush、TrackSeq+1。
func TestEngineGaplessJoinsTwoTracks(t *testing.T) {
	const path = "testdata/sample.mp3"
	_, srv1 := newRangeServer(t, path)
	_, srv2 := newRangeServer(t, path)
	st, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	sink := newFakeSink(audio.Format{SampleRate: 48000, Channels: 2}, false)
	e := newTestEngine(t, sink)

	loadFixture(t, e, srv1, path)
	if err := e.SetNext(context.Background(), kugou.AudioSource{URL: srv2.URL, Size: st.Size()}); err != nil {
		t.Fatalf("SetNext: %v", err)
	}
	if !e.NextReady() {
		t.Fatal("SetNext 后 NextReady 应为 true")
	}
	if got := e.TrackSeq(); got != 0 {
		t.Fatalf("起播前 TrackSeq = %d, want 0", got)
	}
	if err := e.Play(); err != nil {
		t.Fatalf("Play: %v", err)
	}

	waitFor(t, "两首连续播完", 10*time.Second, func() bool {
		s := e.State()
		return s.Status == StatusPaused && e.TrackSeq() == 1 && s.Position >= s.Duration
	})
	if got := e.TrackSeq(); got != 1 {
		t.Fatalf("TrackSeq = %d, want 1", got)
	}
	if d := e.State().Duration; d < 1995*time.Millisecond || d > 2005*time.Millisecond {
		t.Fatalf("切换后 Duration = %v, want 下一首的 2s", d)
	}
	if got := e.State().Position; got < 1995*time.Millisecond {
		t.Fatalf("第二首结束位置 = %v, want ~2s（切边界后应归零再计）", got)
	}
	if reason := e.NextReason(); reason != "" {
		t.Fatalf("成功 gapless 后不应有回退原因: %q", reason)
	}
	if got := sink.flushCount(); got != 0 {
		t.Fatalf("边界不应 Flush 设备缓冲，实际 %d 次", got)
	}

	frames := sink.copyFrames()
	gotFrames := len(frames) / 2
	const wantFrames = 2 * 96000 // 两首各 2.000s @48kHz
	if gotFrames != wantFrames {
		t.Fatalf("连续输出 = %d 帧, want %d", gotFrames, wantFrames)
	}
	// 边界前后各 4096 帧内不应出现长段全零（未裁剪时这里会有 ~1880 帧静音）。
	boundary := 96000
	run := maxZeroRun(frames, boundary-4096, boundary+4096)
	if run > 64 {
		t.Fatalf("边界出现 %d 帧全零间隙", run)
	}
	t.Logf("连续输出 %d 帧（%.3fs），边界最长全零 %d 帧，Flush=%d", gotFrames,
		float64(gotFrames)/48000, run, sink.flushCount())
}

// TestEngineGaplessFallsBackOnPreloadFailure 验证下一首预备失败时当前曲目正常
// 播完、停在 Paused、不跳歌，并留下可读原因。
func TestEngineGaplessFallsBackOnPreloadFailure(t *testing.T) {
	const path = "testdata/sample.mp3"
	_, srv := newRangeServer(t, path)
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("not audio"))
	}))
	defer bad.Close()

	sink := newFakeSink(audio.Format{SampleRate: 48000, Channels: 2}, false)
	e := newTestEngine(t, sink)
	loadFixture(t, e, srv, path)

	if err := e.SetNext(context.Background(), kugou.AudioSource{URL: bad.URL}); err == nil {
		t.Fatal("SetNext 对无效源应返回错误")
	}
	if e.NextReady() {
		t.Fatal("预备失败后 NextReady 应为 false")
	}
	if err := e.Play(); err != nil {
		t.Fatalf("Play: %v", err)
	}
	waitFor(t, "当前曲目播完", 5*time.Second, func() bool {
		s := e.State()
		return s.Status == StatusPaused && s.Position >= s.Duration
	})
	if got := e.TrackSeq(); got != 0 {
		t.Fatalf("预备失败不应切歌，TrackSeq = %d", got)
	}
	if reason := e.NextReason(); reason == "" {
		t.Fatal("预备失败后应留下可读原因")
	}
	if got := sink.frameCount(); got == 0 {
		t.Fatal("当前曲目应正常写出音频")
	}
}

// TestEngineGaplessFallsBackOnFormatMismatch 验证下一首采样率/声道不同时，
// 边界回退为常规切歌（停在 Paused）并给出可读原因。
func TestEngineGaplessFallsBackOnFormatMismatch(t *testing.T) {
	const path = "testdata/sample.mp3"
	_, srv := newRangeServer(t, path)
	_, srvWav := newRangeServer(t, "testdata/sample.wav")
	wavInfo, err := os.Stat("testdata/sample.wav")
	if err != nil {
		t.Fatalf("stat wav: %v", err)
	}

	sink := newFakeSink(audio.Format{SampleRate: 48000, Channels: 2}, false)
	e := newTestEngine(t, sink)
	loadFixture(t, e, srv, path)
	if err := e.SetNext(context.Background(), kugou.AudioSource{URL: srvWav.URL, Size: wavInfo.Size()}); err != nil {
		t.Fatalf("SetNext: %v", err)
	}
	if err := e.Play(); err != nil {
		t.Fatalf("Play: %v", err)
	}
	waitFor(t, "当前曲目播完并回退", 5*time.Second, func() bool {
		s := e.State()
		return s.Status == StatusPaused && s.Position >= s.Duration
	})
	if got := e.TrackSeq(); got != 0 {
		t.Fatalf("格式不同不应接管，TrackSeq = %d", got)
	}
	reason := e.NextReason()
	if !strings.Contains(reason, "回退") {
		t.Fatalf("回退原因不明确: %q", reason)
	}
}

// TestEngineCloseWithPreparedNext 验证 Close 会取消并等待已预备的下一首，
// 不残留下载/解码 goroutine。
func TestEngineCloseWithPreparedNext(t *testing.T) {
	const path = "testdata/sample.mp3"
	_, srv1 := newRangeServer(t, path)
	_, srv2 := newRangeServer(t, path)
	st, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	sink := newFakeSink(audio.Format{SampleRate: 48000, Channels: 2}, false)
	e := newTestEngine(t, sink)
	loadFixture(t, e, srv1, path)
	if err := e.SetNext(context.Background(), kugou.AudioSource{URL: srv2.URL, Size: st.Size()}); err != nil {
		t.Fatalf("SetNext: %v", err)
	}
	if err := e.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	done := make(chan struct{})
	go func() { e.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Close 后仍有 goroutine 未退出")
	}
}

// TestEngineSetGaplessOffDisablesPreparedNext 验证关闭无缝后不再预备下一首，
// 曲目结束仍走旧的 Paused 路径。
func TestEngineSetGaplessOffDisablesPreparedNext(t *testing.T) {
	const path = "testdata/sample.mp3"
	_, srv1 := newRangeServer(t, path)
	_, srv2 := newRangeServer(t, path)
	st, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	sink := newFakeSink(audio.Format{SampleRate: 48000, Channels: 2}, false)
	e := newTestEngine(t, sink)
	loadFixture(t, e, srv1, path)
	e.SetGapless(false)
	if e.Gapless() {
		t.Fatal("SetGapless(false) 未生效")
	}
	if err := e.SetNext(context.Background(), kugou.AudioSource{URL: srv2.URL, Size: st.Size()}); err != nil {
		t.Fatalf("SetNext: %v", err)
	}
	if e.NextReady() {
		t.Fatal("关闭 gapless 后不应预备下一首")
	}
	if err := e.Play(); err != nil {
		t.Fatalf("Play: %v", err)
	}
	waitFor(t, "当前曲目播完", 5*time.Second, func() bool {
		s := e.State()
		return s.Status == StatusPaused && s.Position >= s.Duration
	})
	if got := e.TrackSeq(); got != 0 {
		t.Fatalf("关闭 gapless 后不应自动接管，TrackSeq = %d", got)
	}
}
