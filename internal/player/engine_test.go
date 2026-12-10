package player

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rinnki-L/kgo-tui/internal/audio"
	"github.com/rinnki-L/kgo-tui/internal/kugou"
)

// fakeSink 是内存输出：可选闸门让测试逐个放行写入，从而确定性地断言位置。
type fakeSink struct {
	format audio.Format
	gate   bool

	step      chan struct{}
	stop      chan struct{}
	closeOnce sync.Once

	mu      sync.Mutex
	frames  []float32
	writes  int
	vol     float64
	flushes int
	closed  bool
}

func newFakeSink(format audio.Format, gate bool) *fakeSink {
	return &fakeSink{
		format: format,
		gate:   gate,
		step:   make(chan struct{}, 8192),
		stop:   make(chan struct{}),
		vol:    1,
	}
}

func (f *fakeSink) Format() audio.Format { return f.format }

func (f *fakeSink) WriteFrames(fr []float32) error {
	if f.gate {
		select {
		case <-f.step:
		case <-f.stop:
			return audio.ErrClosed
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return audio.ErrClosed
	}
	f.frames = append(f.frames, fr...)
	f.writes++
	return nil
}

func (f *fakeSink) SetVolume(v float64) { f.mu.Lock(); f.vol = v; f.mu.Unlock() }

func (f *fakeSink) Flush() error {
	f.mu.Lock()
	f.flushes++
	f.frames = f.frames[:0]
	f.mu.Unlock()
	return nil
}

func (f *fakeSink) Close() error {
	f.closeOnce.Do(func() {
		f.mu.Lock()
		f.closed = true
		f.mu.Unlock()
		close(f.stop)
	})
	return nil
}

func (f *fakeSink) release(n int) {
	for i := 0; i < n; i++ {
		f.step <- struct{}{}
	}
}

func (f *fakeSink) writeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.writes
}

func (f *fakeSink) frameCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.frames)
}

// rangeServer 是支持 HTTP Range、可制造断流与延迟的音频服务器。
type rangeServer struct {
	data       []byte
	dropFirst  int
	stallAfter int
	stall      time.Duration

	mu       sync.Mutex
	requests []string
	dropped  bool
	stalled  bool
}

func newRangeServer(t *testing.T, path string) (*rangeServer, *httptest.Server) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取测试音频 %s: %v", path, err)
	}
	rs := &rangeServer{data: data}
	srv := httptest.NewServer(http.HandlerFunc(rs.handle))
	t.Cleanup(srv.Close)
	return rs, srv
}

func (rs *rangeServer) handle(w http.ResponseWriter, r *http.Request) {
	rs.mu.Lock()
	rs.requests = append(rs.requests, r.Header.Get("Range"))
	drop := rs.dropFirst > 0 && !rs.dropped
	stall := rs.stallAfter > 0 && !rs.stalled
	rs.mu.Unlock()

	start := int64(0)
	if rh := r.Header.Get("Range"); strings.HasPrefix(rh, "bytes=") {
		part := strings.TrimSuffix(strings.TrimPrefix(rh, "bytes="), "-")
		if v, err := strconv.ParseInt(part, 10, 64); err == nil {
			start = v
		}
	} else {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(rs.data)-1, len(rs.data)))
	}
	if start > int64(len(rs.data)) {
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return
	}
	if start >= int64(len(rs.data)) {
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return
	}
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(rs.data)-1, len(rs.data)))
	w.Header().Set("Content-Length", strconv.Itoa(len(rs.data)-int(start)))
	w.WriteHeader(http.StatusPartialContent)

	if drop {
		rs.mu.Lock()
		rs.dropped = true
		rs.mu.Unlock()
		n := rs.dropFirst
		if n > len(rs.data) {
			n = len(rs.data)
		}
		_, _ = w.Write(rs.data[:n])
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		panic(http.ErrAbortHandler) // 客户端观察到底层连接断开
	}
	if stall {
		rs.mu.Lock()
		rs.stalled = true
		rs.mu.Unlock()
		_, _ = w.Write(rs.data[start : start+int64(rs.stallAfter)])
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		time.Sleep(rs.stall)
		start += int64(rs.stallAfter)
	}
	_, _ = w.Write(rs.data[start:])
}

func (rs *rangeServer) requestCount() int {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return len(rs.requests)
}

func (rs *rangeServer) firstRange() string {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if len(rs.requests) == 0 {
		return ""
	}
	return rs.requests[0]
}

func waitFor(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("等待超时: %s", what)
}

func newTestEngine(t *testing.T, sink audio.Sink, opts ...Option) *Engine {
	t.Helper()
	e, err := NewEngine(sink, opts...)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	t.Cleanup(func() { _ = e.Close() })
	return e
}

func loadFixture(t *testing.T, e *Engine, srv *httptest.Server, path string) {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	err = e.Load(context.Background(), kugou.AudioSource{URL: srv.URL, Size: st.Size()})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
}

func TestEngineMP3LoadPlayPause(t *testing.T) {
	const path = "testdata/sample.mp3"
	_, srv := newRangeServer(t, path)
	sink := newFakeSink(audio.Format{SampleRate: 48000, Channels: 2}, true)
	e := newTestEngine(t, sink)

	loadFixture(t, e, srv, path)
	st := e.State()
	if st.Status != StatusPaused {
		t.Fatalf("Load 后状态 = %v, want Paused", st.Status)
	}
	if st.Duration < 1900*time.Millisecond || st.Duration > 2100*time.Millisecond {
		t.Fatalf("Duration = %v, want ~2s", st.Duration)
	}
	s := e.session
	if s == nil {
		t.Fatal("session 未建立")
	}
	if s.format.SampleRate != 44100 || s.format.NumChannels != 2 {
		t.Fatalf("源格式 = %d/%d, want 44100/2", s.format.SampleRate, s.format.NumChannels)
	}
	if got := s.resample; got == nil {
		t.Fatal("resampler 未建立")
	}

	if err := e.Play(); err != nil {
		t.Fatalf("Play: %v", err)
	}
	sink.release(3)
	waitFor(t, "3 次写入", time.Second, func() bool { return sink.writeCount() >= 3 })
	want := time.Duration(3*chunkFrames) * time.Second / 48000
	if got := e.Position(); got != want {
		t.Fatalf("播放位置 = %v, want %v", got, want)
	}
	st = e.State()
	if st.Status != StatusPlaying {
		t.Fatalf("状态 = %v, want Playing", st.Status)
	}

	if err := e.Pause(); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	// 放行暂停时已在途的一块，然后确认不再产生新写入。
	sink.release(1)
	time.Sleep(50 * time.Millisecond)
	before := sink.writeCount()
	sink.release(5)
	time.Sleep(50 * time.Millisecond)
	if after := sink.writeCount(); after != before {
		t.Fatalf("暂停后仍写入 %d 块", after-before)
	}
	if got := e.State().Status; got != StatusPaused {
		t.Fatalf("暂停后状态 = %v", got)
	}
}

func TestEngineFLACDurationAndSeek(t *testing.T) {
	const path = "testdata/sample.flac"
	_, srv := newRangeServer(t, path)
	sink := newFakeSink(audio.Format{SampleRate: 48000, Channels: 2}, true)
	e := newTestEngine(t, sink)

	loadFixture(t, e, srv, path)
	st := e.State()
	if st.Duration < 1995*time.Millisecond || st.Duration > 2005*time.Millisecond {
		t.Fatalf("FLAC Duration = %v, want 2s", st.Duration)
	}
	s := e.session
	if s.format.SampleRate != 44100 || s.format.NumChannels != 2 {
		t.Fatalf("源格式 = %d/%d, want 44100/2", s.format.SampleRate, s.format.NumChannels)
	}

	if err := e.Seek(time.Second); err != nil {
		t.Fatalf("Seek: %v", err)
	}
	if got := e.Position(); got != time.Second {
		t.Fatalf("Seek 后 Position = %v, want 1s", got)
	}
	wantSample := 44100
	if got := s.decoder.Position(); got != wantSample {
		t.Fatalf("FLAC 帧级定位 = %d, want %d（误差 ≤1 帧）", got, wantSample)
	}

	if err := e.Play(); err != nil {
		t.Fatalf("Play: %v", err)
	}
	sink.release(2)
	waitFor(t, "Seek 后继续写入", time.Second, func() bool { return sink.writeCount() >= 2 })
	if got := e.Position(); got <= time.Second {
		t.Fatalf("Seek 后播放位置未前进: %v", got)
	}
}

func TestEngineMP3SeekEstimateWithinTolerance(t *testing.T) {
	const path = "testdata/sample.mp3"
	_, srv := newRangeServer(t, path)
	sink := newFakeSink(audio.Format{SampleRate: 48000, Channels: 2}, false)
	e := newTestEngine(t, sink)
	loadFixture(t, e, srv, path)
	s := e.session

	if err := e.doSeek(s, time.Second); err != nil {
		t.Fatalf("doSeek: %v", err)
	}
	if got := e.Position(); got != time.Second {
		t.Fatalf("Position = %v, want 1s", got)
	}
	// 目标时刻由“帧起点估算 + 解码丢弃”共同决定，误差应小于一帧（约 26ms）。
	abs := s.seekStart + time.Duration(s.decoder.Position())*time.Second/time.Duration(s.format.SampleRate)
	if d := abs - time.Second; d > 50*time.Millisecond || d < -50*time.Millisecond {
		t.Fatalf("MP3 定位误差 %v 超过 50ms（起点估算 %v，解码 %d 帧）", d, s.seekStart, s.decoder.Position())
	}
}

func TestEngineRetriesOnceAfterStreamDrop(t *testing.T) {
	const path = "testdata/sample.mp3"
	rs, srv := newRangeServer(t, path)
	rs.dropFirst = 16 << 10
	sink := newFakeSink(audio.Format{SampleRate: 48000, Channels: 2}, false)
	e := newTestEngine(t, sink, WithRetryDelay(10*time.Millisecond))

	loadFixture(t, e, srv, path)
	if err := e.Play(); err != nil {
		t.Fatalf("Play: %v", err)
	}
	waitFor(t, "断流重试后播放结束", 5*time.Second, func() bool {
		st := e.State()
		return st.Status == StatusPaused && st.Position >= st.Duration && st.Err == nil
	})
	if rs.requestCount() < 2 {
		t.Fatalf("只发生 %d 次请求，重试未生效", rs.requestCount())
	}
	if sink.frameCount() == 0 {
		t.Fatal("没有写出音频帧")
	}
}

func TestEngineStallStatus(t *testing.T) {
	const path = "testdata/sample.mp3"
	rs, srv := newRangeServer(t, path)
	rs.stallAfter = 8 << 10
	rs.stall = 600 * time.Millisecond
	sink := newFakeSink(audio.Format{SampleRate: 48000, Channels: 2}, false)
	e := newTestEngine(t, sink, WithStallTimeout(50*time.Millisecond))

	loadFixture(t, e, srv, path)
	if err := e.Play(); err != nil {
		t.Fatalf("Play: %v", err)
	}
	sawStall := false
	seen := map[Status]bool{}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st := e.State()
		seen[st.Status] = true
		if st.Status == StatusStalled {
			sawStall = true
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	if !sawStall {
		t.Fatalf("未观察到 Stalled，状态集合: %v", seen)
	}
	waitFor(t, "恢复播放", 3*time.Second, func() bool {
		switch e.State().Status {
		case StatusPlaying, StatusPaused:
			return true
		}
		return false
	})
}

func TestEngineCloseIdempotentStopsGoroutines(t *testing.T) {
	const path = "testdata/sample.mp3"
	_, srv := newRangeServer(t, path)
	sink := newFakeSink(audio.Format{SampleRate: 48000, Channels: 2}, true)
	e := newTestEngine(t, sink)
	loadFixture(t, e, srv, path)
	if err := e.Play(); err != nil {
		t.Fatalf("Play: %v", err)
	}
	sink.release(1)
	waitFor(t, "首块写入", time.Second, func() bool { return sink.writeCount() >= 1 })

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
	if err := e.Close(); err != nil {
		t.Fatalf("第二次 Close: %v", err)
	}
	_ = e.Position()
	_ = e.State()
	_ = e.Spectrum()
}

func TestEngineUnsupportedFormat(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("this is not audio"))
	}))
	defer srv.Close()
	sink := newFakeSink(audio.Format{SampleRate: 48000, Channels: 2}, false)
	e := newTestEngine(t, sink)
	err := e.Load(context.Background(), kugou.AudioSource{URL: srv.URL})
	if !errors.Is(err, ErrUnsupportedFormat) {
		t.Fatalf("Load err = %v, want ErrUnsupportedFormat", err)
	}
	if e.State().Status != StatusError {
		t.Fatalf("状态 = %v, want Error", e.State().Status)
	}
}

func TestEngineSpectrumFollowsAudio(t *testing.T) {
	const path = "testdata/sample.mp3"
	_, srv := newRangeServer(t, path)
	sink := newFakeSink(audio.Format{SampleRate: 48000, Channels: 2}, true)
	e := newTestEngine(t, sink)
	loadFixture(t, e, srv, path)

	spec := e.Spectrum()
	if len(spec) != SpectrumBars {
		t.Fatalf("频谱长度 = %d, want %d", len(spec), SpectrumBars)
	}
	for _, v := range spec {
		if v != 0 {
			t.Fatal("未播放时频谱应为全零")
		}
	}

	if err := e.Play(); err != nil {
		t.Fatalf("Play: %v", err)
	}
	sink.release(8)
	waitFor(t, "频谱出现能量", 2*time.Second, func() bool {
		for _, v := range e.Spectrum() {
			if v > 0.01 {
				return true
			}
		}
		return false
	})
}

func TestEngineNoSource(t *testing.T) {
	e := newTestEngine(t, newFakeSink(audio.Format{SampleRate: 48000, Channels: 2}, false))
	if err := e.Load(context.Background(), kugou.AudioSource{}); !errors.Is(err, ErrNoSource) {
		t.Fatalf("err = %v, want ErrNoSource", err)
	}
}

func TestEngineInitialRangeAndBuffer(t *testing.T) {
	const path = "testdata/sample.mp3"
	rs, srv := newRangeServer(t, path)
	sink := newFakeSink(audio.Format{SampleRate: 48000, Channels: 2}, false)
	e := newTestEngine(t, sink)
	loadFixture(t, e, srv, path)
	if got := rs.firstRange(); got != "bytes=0-" {
		t.Fatalf("首个 Range = %q, want bytes=0-", got)
	}
	if st := e.State(); st.Buffered <= 0 {
		t.Fatalf("Buffered = %v, want >0", st.Buffered)
	}
}
