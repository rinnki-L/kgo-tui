package player

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rinnki-L/kgo-tui/internal/audio"
	"github.com/rinnki-L/kgo-tui/internal/kugou"
)

// TestEngineOGGLoadPlaySeekClose 覆盖 ogg/vorbis 的 Load/帧级 Seek/Play/Close，
// 并断言时长与采样率来自 Vorbis 标识头与解码后的样本数。
func TestEngineOGGLoadPlaySeekClose(t *testing.T) {
	const path = "testdata/sample.ogg"
	_, srv := newRangeServer(t, path)
	sink := newFakeSink(audio.Format{SampleRate: 48000, Channels: 2}, true)
	e := newTestEngine(t, sink)

	loadFixture(t, e, srv, path)
	st := e.State()
	if st.Status != StatusPaused {
		t.Fatalf("OGG Load 后状态 = %v, want Paused", st.Status)
	}
	if st.Duration < 1950*time.Millisecond || st.Duration > 2050*time.Millisecond {
		t.Fatalf("OGG Duration = %v, want ~2s", st.Duration)
	}
	s := e.session
	if s == nil {
		t.Fatal("OGG session 未建立")
	}
	if s.info.kind != "ogg" {
		t.Fatalf("OGG kind = %q, want ogg", s.info.kind)
	}
	if s.format.SampleRate != 44100 || s.format.NumChannels != 2 {
		t.Fatalf("OGG 源格式 = %d/%d, want 44100/2", s.format.SampleRate, s.format.NumChannels)
	}
	if s.resample == nil {
		t.Fatal("OGG resampler 未建立")
	}

	if err := e.Seek(time.Second); err != nil {
		t.Fatalf("OGG Seek: %v", err)
	}
	if got := e.Position(); got != time.Second {
		t.Fatalf("OGG Seek 后 Position = %v, want 1s", got)
	}
	const wantSample = 44100
	if got := s.decoder.Position(); got < wantSample-2048 || got > wantSample+2048 {
		t.Fatalf("OGG 帧级定位 = %d, want ~%d", got, wantSample)
	}

	if err := e.Play(); err != nil {
		t.Fatalf("OGG Play: %v", err)
	}
	sink.release(2)
	waitFor(t, "OGG Seek 后继续写入", 2*time.Second, func() bool { return sink.writeCount() >= 2 })
	if got := e.Position(); got <= time.Second {
		t.Fatalf("OGG Seek 后播放位置未前进: %v", got)
	}

	if err := e.Close(); err != nil {
		t.Fatalf("OGG Close: %v", err)
	}
	if got := e.State().Status; got != StatusIdle {
		t.Fatalf("OGG Close 后状态 = %v, want Idle", got)
	}
}

func TestEngineWAVLoadPlaySeekClose(t *testing.T) {
	const path = "testdata/sample.wav"
	_, srv := newRangeServer(t, path)
	sink := newFakeSink(audio.Format{SampleRate: 48000, Channels: 2}, true)
	e := newTestEngine(t, sink)

	loadFixture(t, e, srv, path)
	st := e.State()
	if st.Status != StatusPaused {
		t.Fatalf("WAV Load 后状态 = %v, want Paused", st.Status)
	}
	if st.Duration < 1950*time.Millisecond || st.Duration > 2050*time.Millisecond {
		t.Fatalf("WAV Duration = %v, want ~2s", st.Duration)
	}
	s := e.session
	if s == nil {
		t.Fatal("WAV session 未建立")
	}
	if s.info.kind != "wav" {
		t.Fatalf("WAV kind = %q, want wav", s.info.kind)
	}
	if s.format.SampleRate != 22050 || s.format.NumChannels != 1 {
		t.Fatalf("WAV 源格式 = %d/%d, want 22050/1", s.format.SampleRate, s.format.NumChannels)
	}
	if s.resample == nil {
		t.Fatal("WAV resampler 未建立")
	}

	if err := e.Seek(time.Second); err != nil {
		t.Fatalf("WAV Seek: %v", err)
	}
	if got := e.Position(); got != time.Second {
		t.Fatalf("WAV Seek 后 Position = %v, want 1s", got)
	}
	const wantSample = 22050
	if got := s.decoder.Position(); got != wantSample {
		t.Fatalf("WAV 帧级定位 = %d, want %d", got, wantSample)
	}

	if err := e.Play(); err != nil {
		t.Fatalf("WAV Play: %v", err)
	}
	sink.release(2)
	waitFor(t, "WAV Seek 后继续写入", 2*time.Second, func() bool { return sink.writeCount() >= 2 })
	if got := e.Position(); got <= time.Second {
		t.Fatalf("WAV Seek 后播放位置未前进: %v", got)
	}

	if err := e.Close(); err != nil {
		t.Fatalf("WAV Close: %v", err)
	}
	if got := e.State().Status; got != StatusIdle {
		t.Fatalf("WAV Close 后状态 = %v, want Idle", got)
	}
}

// TestEngineOGGWAVHintReadableError 验证扩展名/Content-Type 兜底探测在坏数据上
// 返回可判定的中文错误，而不是 panic 或静默成功。
func TestEngineOGGWAVHintReadableError(t *testing.T) {
	for _, tc := range []struct{ name, hint string }{
		{"ogg-extension", "ogg"},
		{"wav-content-type", "audio/wav"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte("this is not audio"))
			}))
			defer srv.Close()
			sink := newFakeSink(audio.Format{SampleRate: 48000, Channels: 2}, false)
			e := newTestEngine(t, sink)
			err := e.Load(context.Background(), kugou.AudioSource{URL: srv.URL, Format: tc.hint})
			if !errors.Is(err, ErrUnsupportedFormat) {
				t.Fatalf("Load err = %v, want ErrUnsupportedFormat", err)
			}
			if st := e.State(); st.Status != StatusError {
				t.Fatalf("状态 = %v, want Error", st.Status)
			}
		})
	}
}

// TestEngineOGGWAVPlayToEnd 让解码器一直跑到 EOF，确认位置推进到时长且无错误。
func TestEngineOGGWAVPlayToEnd(t *testing.T) {
	for _, path := range []string{"testdata/sample.ogg", "testdata/sample.wav"} {
		t.Run(path, func(t *testing.T) {
			_, srv := newRangeServer(t, path)
			sink := newFakeSink(audio.Format{SampleRate: 48000, Channels: 2}, false)
			e := newTestEngine(t, sink)
			loadFixture(t, e, srv, path)
			if err := e.Play(); err != nil {
				t.Fatalf("Play: %v", err)
			}
			waitFor(t, "播放到结尾", 5*time.Second, func() bool {
				st := e.State()
				return st.Status == StatusPaused && st.Position >= st.Duration && st.Err == nil
			})
			if sink.frameCount() == 0 {
				t.Fatal("没有写出音频帧")
			}
		})
	}
}
