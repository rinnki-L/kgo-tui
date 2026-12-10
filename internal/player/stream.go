package player

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 流式缓冲参数。数值是 128KiB 起步、64MiB 内存上限的来源，测试可覆盖。
const (
	initialBufferBytes = 128 << 10 // 128KiB：首块到齐即可开始探针/解码
	fetchChunkBytes    = 32 << 10  // 每次读取 HTTP body 的块
	defaultWindowBytes = 64 << 20  // 单个音频流保留在内存的字节上限
	// preparedWindowBytes 是预备下一首的流窗口上限：切换前不占用第二条
	// 64MiB 缓冲，切换成功后再用 setWindowBytes 放宽到正常上限。
	preparedWindowBytes = 8 << 20
	defaultStallAfter   = 2 * time.Second
	defaultRetryDelay   = 300 * time.Millisecond
)

// ErrBufferLimit 表示音频流超过内存窗口上限，无法继续缓冲。
var ErrBufferLimit = errors.New("player: 音频超过内存缓冲上限")

// streamConfig 是 byteStream 的注入参数，便于测试缩短超时。
type streamConfig struct {
	client      *http.Client
	windowBytes int64
	stallAfter  time.Duration
	retryDelay  time.Duration
	onStall     func(bool) // 数据断供/恢复回调，不能在持锁时调用
}

func (c streamConfig) withDefaults() streamConfig {
	if c.client == nil {
		c.client = &http.Client{Transport: http.DefaultTransport}
	}
	if c.windowBytes <= 0 {
		c.windowBytes = defaultWindowBytes
	}
	if c.stallAfter <= 0 {
		c.stallAfter = defaultStallAfter
	}
	if c.retryDelay <= 0 {
		c.retryDelay = defaultRetryDelay
	}
	return c
}

// byteStream 是 HTTP Range 音频流的内存窗口缓冲。
//
// 并发设计：
//   - mu 保护 data/end/pos/eof/err；data 从字节 0 开始保留到 memLimit，
//     不做前缀淘汰，因此内存占用上限 = windowBytes + 一次读取的临时块。
//   - 只有一个后台 fetch goroutine 追加数据；解码侧单 goroutine 读取。
//   - notify（容量 1）用于唤醒等待数据的读者，丢失的唤醒由循环重查状态补偿。
//   - 位置推进（pos）与下载进度（end）都在 mu 下更新，State 快照不会撕裂。
type byteStream struct {
	url    string
	size   int64 // -1 表示未知
	cfg    streamConfig
	ctx    context.Context
	cancel func()
	notify chan struct{}
	wg     sync.WaitGroup

	mu     sync.Mutex
	data   []byte
	end    int64
	pos    int64
	eof    bool
	closed bool
	err    error
}

// newByteStream 启动后台下载。ctx 取消会中止 HTTP 请求。
func newByteStream(ctx context.Context, url string, size int64, cfg streamConfig) *byteStream {
	if size <= 0 {
		size = -1
	}
	sctx, cancel := context.WithCancel(ctx)
	s := &byteStream{
		url:    url,
		size:   size,
		cfg:    cfg.withDefaults(),
		ctx:    sctx,
		cancel: cancel,
		notify: make(chan struct{}, 1),
	}
	s.wg.Add(1)
	go s.fetchLoop()
	return s
}

// Read 实现 io.Reader：没有可用字节时等待下载，断供超过 stallAfter 触发回调。
func (s *byteStream) Read(p []byte) (int, error) {
	waiting := false
	for {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return 0, ErrClosed
		}
		if s.pos < int64(len(s.data)) {
			n := copy(p, s.data[s.pos:])
			s.pos += int64(n)
			s.mu.Unlock()
			if waiting {
				s.cfg.onStall(false)
			}
			return n, nil
		}
		if s.err != nil {
			err := s.err
			s.mu.Unlock()
			return 0, err
		}
		if s.eof {
			s.mu.Unlock()
			return 0, io.EOF
		}
		s.mu.Unlock()

		select {
		case <-s.notify:
		case <-s.ctx.Done():
			return 0, s.ctx.Err()
		case <-time.After(s.cfg.stallAfter):
			if !waiting {
				waiting = true
				s.reportStall(true)
			}
		}
	}
}

// Seek 实现 io.Seeker。位置可以在已下载之外，后续 Read 会等待下载追上来。
func (s *byteStream) Seek(offset int64, whence int) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var n int64
	switch whence {
	case io.SeekStart:
		n = offset
	case io.SeekCurrent:
		n = s.pos + offset
	case io.SeekEnd:
		if s.size < 0 {
			return 0, errors.New("player: 未知总长度，无法从末尾定位")
		}
		n = s.size + offset
	default:
		return 0, errors.New("player: 非法 whence")
	}
	if n < 0 {
		return 0, errors.New("player: 负偏移")
	}
	s.pos = n
	s.wake()
	return n, nil
}

// Close 停止下载；fetch goroutine 在 HTTP 请求返回后退出，wait 可等待。
func (s *byteStream) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.cancel()
	s.wake()
	s.mu.Unlock()
	return nil
}

// wait 等待后台下载 goroutine 退出。
func (s *byteStream) wait() { s.wg.Wait() }

// setWindowBytes 在运行中提高内存窗口上限，用于预备的下一首切换后放宽缓冲
// （预备阶段只保留较小的窗口，避免两条 64MiB 流同时常驻）。
func (s *byteStream) setWindowBytes(n int64) {
	if n <= 0 {
		return
	}
	s.mu.Lock()
	if n > s.cfg.windowBytes {
		s.cfg.windowBytes = n
	}
	s.mu.Unlock()
}

// errState 返回流当前错误（没有错误时为 nil）。预备会话在切换前用它判断
// 是否已经不可用，避免把坏流接管到播放路径。
func (s *byteStream) errState() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// setOnStall 设置断供回调。只在流的读者 goroutine 中使用，因此不加锁；
// 当前 session 接管预备流后用它恢复正常缓冲状态提示。
func (s *byteStream) setOnStall(fn func(bool)) { s.cfg.onStall = fn }

// waitBytes 等待缓冲达到 n 字节、到达 EOF 或失败。用于 128KiB 起步缓冲。
// 调用方应保证 ctx 可被取消（Load 的 session ctx 在 Close 时取消）。
func (s *byteStream) waitBytes(ctx context.Context, n int64) error {
	for {
		s.mu.Lock()
		have := int64(len(s.data))
		eof, closed, err, size := s.eof, s.closed, s.err, s.size
		s.mu.Unlock()
		if closed {
			return ErrClosed
		}
		if err != nil {
			return err
		}
		if have >= n || eof || (size >= 0 && have >= size) {
			return nil
		}
		select {
		case <-s.notify:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// downloaded 返回已缓冲字节数与已知总长度（未知为 -1）。
func (s *byteStream) downloaded() (int64, int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return int64(len(s.data)), s.size
}

func (s *byteStream) wake() {
	select {
	case s.notify <- struct{}{}:
	default:
	}
}

func (s *byteStream) reportStall(w bool) {
	if s.cfg.onStall != nil {
		s.cfg.onStall(w)
	}
}

// appendData 在锁内追加字节并唤醒读者。
func (s *byteStream) appendData(b []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	room := s.cfg.windowBytes - int64(len(s.data))
	if room <= 0 {
		s.err = ErrBufferLimit
		return ErrBufferLimit
	}
	if int64(len(b)) > room {
		s.data = append(s.data, b[:room]...)
		s.end = int64(len(s.data))
		s.err = ErrBufferLimit
		s.wake()
		return ErrBufferLimit
	}
	s.data = append(s.data, b...)
	s.end = int64(len(s.data))
	s.wake()
	return nil
}

func (s *byteStream) markEOF() {
	s.mu.Lock()
	s.eof = true
	s.wake()
	s.mu.Unlock()
}

func (s *byteStream) fail(err error) {
	s.mu.Lock()
	if s.err == nil {
		s.err = err
	}
	s.wake()
	s.mu.Unlock()
}

// fetchLoop 顺序下载整段音频。请求从 end 开始，服务器支持 Range 时只传新增部分。
// 中途断流最多重试一次；重试前 reset 失败计数在拿到新数据后完成。
func (s *byteStream) fetchLoop() {
	defer s.wg.Done()
	failures := 0
	for {
		s.mu.Lock()
		closed, eof, err := s.closed, s.eof, s.err
		offset := s.end
		size := s.size
		s.mu.Unlock()
		if closed || eof || err != nil {
			return
		}
		if size >= 0 && offset >= size {
			s.markEOF()
			return
		}

		progressed, err := s.fetchFrom(offset)
		if err == nil {
			if progressed {
				failures = 0
			}
			continue
		}
		if s.ctx.Err() != nil || errors.Is(err, ErrClosed) {
			return
		}
		failures++
		if failures > 1 {
			s.fail(fmt.Errorf("player: 音频流中断: %w", err))
			return
		}
		select {
		case <-time.After(s.cfg.retryDelay):
		case <-s.ctx.Done():
			return
		}
	}
}

// fetchFrom 发起一次 Range 请求并读到 EOF/断流。返回是否有新数据。
func (s *byteStream) fetchFrom(offset int64) (progressed bool, err error) {
	req, err := http.NewRequestWithContext(s.ctx, http.MethodGet, s.url, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	resp, err := s.cfg.client.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusPartialContent:
		start, total, err := parseContentRange(resp.Header.Get("Content-Range"))
		if err != nil {
			return false, err
		}
		if start != offset {
			return false, fmt.Errorf("player: Range 起点不符: 期望 %d 得到 %d", offset, start)
		}
		s.learnSize(total)
	case resp.StatusCode == http.StatusOK:
		// 服务器忽略 Range：跳过已缓冲前缀，保证数据仍按绝对偏移落入窗口。
		if offset > 0 {
			if _, err := io.CopyN(io.Discard, resp.Body, offset); err != nil {
				return false, err
			}
			progressed = true
		}
		if resp.ContentLength > 0 {
			s.learnSize(offset + resp.ContentLength)
		}
	case resp.StatusCode == http.StatusRequestedRangeNotSatisfiable:
		s.markEOF()
		return false, nil
	default:
		return false, fmt.Errorf("player: 音频请求状态 %s", resp.Status)
	}

	buf := make([]byte, fetchChunkBytes)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if err := s.appendData(buf[:n]); err != nil {
				return progressed, err
			}
			progressed = true
		}
		if rerr == io.EOF {
			s.markEOF()
			return progressed, nil
		}
		if rerr != nil {
			return progressed, rerr
		}
	}
}

func (s *byteStream) learnSize(total int64) {
	s.mu.Lock()
	if total >= 0 {
		s.size = total
	}
	s.mu.Unlock()
}

// parseContentRange 解析 "bytes 0-1023/4096"；总长度为 * 时返回 -1。
func parseContentRange(v string) (start, total int64, err error) {
	v = strings.TrimSpace(v)
	if !strings.HasPrefix(v, "bytes ") {
		return 0, 0, fmt.Errorf("player: 非法 Content-Range %q", v)
	}
	parts := strings.SplitN(strings.TrimPrefix(v, "bytes "), "/", 2)
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("player: 非法 Content-Range %q", v)
	}
	rng := strings.SplitN(parts[0], "-", 2)
	if len(rng) != 2 {
		return 0, 0, fmt.Errorf("player: 非法 Content-Range %q", v)
	}
	start, err = strconv.ParseInt(rng[0], 10, 64)
	if err != nil {
		return 0, 0, err
	}
	if parts[1] == "*" {
		return start, -1, nil
	}
	total, err = strconv.ParseInt(parts[1], 10, 64)
	return start, total, err
}
