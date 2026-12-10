package player

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gopxl/beep/v2"
	"github.com/gopxl/beep/v2/flac"
	"github.com/gopxl/beep/v2/mp3"
	"github.com/gopxl/beep/v2/vorbis"
	"github.com/gopxl/beep/v2/wav"

	"github.com/rinnki-L/kgo-tui/internal/audio"
	"github.com/rinnki-L/kgo-tui/internal/kugou"
)

// Engine 是纯 Go 的在线播放实现：HTTP Range 流 → MP3/FLAC/OGG-Vorbis/WAV 解码 →
// 重采样 → audio.Sink，并在解码侧抽样驱动频谱。
//
// 并发与快照设计：
//   - mu 保护状态机字段（status/err/duration/session/playing）；UI 线程只做
//     短临界区读写，不持有任何 I/O。
//   - Position/Buffered 用 atomic.Int64 存纳秒，帧循环可以无锁高频读取。
//   - Spectrum 由独立 goroutine 每 34ms 从 spectrumTap 取一窗计算，结果放在
//     RWMutex 保护的定长数组里；View 只拷贝，不做 FFT。无播放且 tap 无新数据
//     时 ticker 挂起，由 Load/Play 唤醒，避免空闲每秒 30 次唤醒。
//   - 每个曲目一个 session goroutine，负责解码/写设备；控制（播放/暂停/Seek）
//     通过容量 4 的 ctrl 通道传入，Seek 等待 ack 以保证返回后 Position 已更新。
//   - Close 取消上下文、关闭输出设备、等待 session 与频谱 goroutine 全部退出。
type Engine struct {
	sink     audio.Sink
	cfg      engineConfig
	ctx      context.Context
	cancel   context.CancelFunc
	volume   atomic.Uint64 // math.Float64bits
	posNs    atomic.Int64
	bufferNs atomic.Int64

	// eq 是当前均衡器快照；播放 goroutine 每块加载一次，SetEqualizer 只换指针。
	eq atomic.Pointer[eqSettings]

	mu       sync.Mutex
	status   Status
	err      error
	duration time.Duration
	session  *playSession
	closed   bool

	tap           *spectrumTap
	analyzer      *analyzer
	spectrum      spectrumState
	spectrumWake  chan struct{}
	spectrumTicks atomic.Uint64 // 已执行的频谱 tick 数，用于空闲挂起观测

	quit chan struct{}
	wg   sync.WaitGroup
}

var _ Playback = (*Engine)(nil)

// engineConfig 由 NewEngine 的选项填充。
type engineConfig struct {
	client      *http.Client
	windowBytes int64
	stallAfter  time.Duration
	retryDelay  time.Duration
}

// Option 调整 Engine 的流式参数，主要给测试缩短超时。
type Option func(*engineConfig)

// WithHTTPClient 注入 HTTP 客户端（测试用 httptest）。
func WithHTTPClient(c *http.Client) Option { return func(cfg *engineConfig) { cfg.client = c } }

// WithWindowBytes 覆盖内存窗口上限。
func WithWindowBytes(n int64) Option { return func(cfg *engineConfig) { cfg.windowBytes = n } }

// WithStallTimeout 覆盖“多久没数据算缓冲不足”的阈值。
func WithStallTimeout(d time.Duration) Option {
	return func(cfg *engineConfig) { cfg.stallAfter = d }
}

// WithRetryDelay 覆盖断流重试前的等待。
func WithRetryDelay(d time.Duration) Option {
	return func(cfg *engineConfig) { cfg.retryDelay = d }
}

// NewEngine 绑定输出设备并启动频谱 goroutine。sink 为空时返回 ErrNoSink，
// 由 cmd 决定回退假实现还是禁用播放。
func NewEngine(sink audio.Sink, opts ...Option) (*Engine, error) {
	if sink == nil {
		return nil, ErrNoSink
	}
	cfg := engineConfig{
		windowBytes: defaultWindowBytes,
		stallAfter:  defaultStallAfter,
		retryDelay:  defaultRetryDelay,
	}
	for _, o := range opts {
		o(&cfg)
	}
	e := &Engine{
		sink:         sink,
		cfg:          cfg,
		status:       StatusIdle,
		quit:         make(chan struct{}),
		tap:          newSpectrumTap(fftSize * 4),
		spectrumWake: make(chan struct{}, 1),
	}
	e.ctx, e.cancel = context.WithCancel(context.Background())
	e.volume.Store(math.Float64bits(0.6))
	flat := normalizeEQ(nil)
	e.eq.Store(&flat)
	e.spectrum.bars = make([]float32, SpectrumBars)
	e.analyzer = newAnalyzer(sink.Format().SampleRate)
	e.wg.Add(1)
	go e.spectrumLoop()
	return e, nil
}

// playSession 是一首曲目的解码会话，只有它的 goroutine 操作 decoder/resampler。
type playSession struct {
	ctx      context.Context
	cancel   context.CancelFunc
	stream   *byteStream
	decoder  beep.StreamSeekCloser
	resample *beep.Resampler
	format   beep.Format
	info     mediaInfo
	ctrl     chan controlMsg
	done     chan struct{}

	// 以下字段由 Engine.mu 保护。
	playing bool
	eof     bool
	failed  bool

	// 仅 session goroutine 使用。
	baseNs    int64
	played    int64
	seekStart time.Duration // MP3 重连后帧起点的估算时刻
	eq        eqProcessor   // 本会话的均衡器状态与系数
	eqLast    *eqSettings   // 上一次加载的均衡器快照
}

type controlMsg struct {
	seek *time.Duration
	ack  chan error
}

// Load 建立流并探测格式，成功返回后处于 Paused。网络与解码发生在调用方
// goroutine（UI 侧应放在 tea.Cmd 里），不会在 Update 同步路径执行。
func (e *Engine) Load(ctx context.Context, src kugou.AudioSource) error {
	if src.URL == "" {
		return ErrNoSource
	}
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil
	}
	old := e.session
	e.session = nil
	e.status = StatusLoading
	e.err = nil
	e.duration = 0
	e.mu.Unlock()

	e.stopSession(old)
	e.posNs.Store(0)
	e.bufferNs.Store(0)

	sctx, cancel := context.WithCancel(e.ctx)
	s := &playSession{
		ctx:    sctx,
		cancel: cancel,
		ctrl:   make(chan controlMsg, 4),
		done:   make(chan struct{}),
	}
	streamCfg := streamConfig{
		client:      e.cfg.client,
		windowBytes: e.cfg.windowBytes,
		stallAfter:  e.cfg.stallAfter,
		retryDelay:  e.cfg.retryDelay,
	}
	streamCfg.onStall = func(w bool) { e.stall(s, w) }
	s.stream = newByteStream(sctx, src.URL, src.Size, streamCfg)

	info, err := probe(s.stream, src.Format)
	if err != nil {
		e.abortLoad(s, err)
		return err
	}
	s.info = info

	// 大文件先攒 128KiB 再交解码器；小文件本身不足一档，直接读到 EOF 即可。
	if _, total := s.stream.downloaded(); total < 0 || total >= initialBufferBytes {
		if err := s.stream.waitBytes(sctx, initialBufferBytes); err != nil {
			e.abortLoad(s, err)
			return err
		}
	}

	decoder, format, err := openDecoder(s.stream, info)
	if err != nil {
		e.abortLoad(s, err)
		return err
	}
	s.decoder = decoder
	s.format = format
	// ogg/wav 的时长由解码后的样本数精确得出：探测阶段只读取容器头，
	// 不必为取流尾 granule position 而等待整首下载。
	if info.kind == "ogg" || info.kind == "wav" {
		if format.SampleRate > 0 && decoder.Len() > 0 {
			info.duration = time.Duration(decoder.Len()) * time.Second / time.Duration(format.SampleRate)
			s.info = info
		}
	}
	s.resample = beep.Resample(3, format.SampleRate, beep.SampleRate(e.sink.Format().SampleRate), decoder)
	s.eqLast = e.eq.Load()
	s.eq.init(float64(e.sink.Format().SampleRate), s.eqLast)

	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		e.abortLoad(s, nil)
		return nil
	}
	e.session = s
	e.duration = info.duration
	e.status = StatusPaused
	e.mu.Unlock()
	e.updateBuffered(s)

	e.wg.Add(1)
	go e.runSession(s)
	e.notifySpectrum()
	return nil
}

// abortLoad 释放未接管的会话资源。
func (e *Engine) abortLoad(s *playSession, cause error) {
	s.cancel()
	s.stream.Close()
	if s.decoder != nil {
		_ = s.decoder.Close()
	}
	s.stream.wait()
	e.mu.Lock()
	if e.session != s && !e.closed {
		e.status = StatusError
		e.err = cause
	}
	e.mu.Unlock()
}

// Play 开始或继续播放。没有会话时是安全的空操作。
func (e *Engine) Play() error {
	e.mu.Lock()
	s := e.session
	if e.closed || s == nil {
		e.mu.Unlock()
		return nil
	}
	if s.failed {
		err := e.err
		e.mu.Unlock()
		if err == nil {
			err = ErrClosed
		}
		return err
	}
	s.playing = true
	e.status = StatusPlaying
	e.mu.Unlock()
	e.wake(s)
	e.notifySpectrum()
	return nil
}

// Pause 暂停；位置停在最后一次写入的帧。
func (e *Engine) Pause() error {
	e.mu.Lock()
	s := e.session
	if e.closed || s == nil || !s.playing {
		e.mu.Unlock()
		return nil
	}
	s.playing = false
	e.status = StatusPaused
	e.mu.Unlock()
	e.wake(s)
	return nil
}

// Seek 跳到指定位置并等待会话 goroutine 完成（可能重连 HTTP 或本地重定位）。
func (e *Engine) Seek(d time.Duration) error {
	e.mu.Lock()
	s := e.session
	closed := e.closed
	dur := e.duration
	e.mu.Unlock()
	if closed || s == nil {
		return nil
	}
	if d < 0 {
		d = 0
	}
	if dur > 0 && d > dur {
		d = dur
	}
	ack := make(chan error, 1)
	msg := controlMsg{seek: &d, ack: ack}
	select {
	case s.ctrl <- msg:
	case <-s.done:
		return nil
	case <-e.quit:
		return nil
	}
	select {
	case err := <-ack:
		return err
	case <-s.done:
		return nil
	case <-e.quit:
		return nil
	}
}

// SetVolume 设置音量，夹到 [0, 1]；立即影响后续写入的帧。
func (e *Engine) SetVolume(v float64) {
	if math.IsNaN(v) || v < 0 {
		v = 0
	}
	if v > 1 {
		v = 1
	}
	e.volume.Store(math.Float64bits(v))
}

// Position 返回当前位置，只读一个 atomic，适合帧循环高频调用。
func (e *Engine) Position() time.Duration { return time.Duration(e.posNs.Load()) }

// State 返回完整快照。字段来自锁内状态与两个 atomic。
func (e *Engine) State() PlayerState {
	e.mu.Lock()
	st := PlayerState{
		Status:   e.status,
		Duration: e.duration,
		Volume:   math.Float64frombits(e.volume.Load()),
		Err:      e.err,
	}
	e.mu.Unlock()
	st.Position = time.Duration(e.posNs.Load())
	st.Buffered = time.Duration(e.bufferNs.Load())
	return st
}

// Spectrum 返回定长柱状快照；无音频时全零。
func (e *Engine) Spectrum() []float32 {
	out := make([]float32, SpectrumBars)
	e.spectrum.snapshot(out)
	return out
}

// Close 幂等关闭：取消会话、关闭设备、等待所有 goroutine 退出。
func (e *Engine) Close() error {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil
	}
	e.closed = true
	s := e.session
	e.session = nil
	e.status = StatusIdle
	e.mu.Unlock()

	e.cancel()
	close(e.quit)
	if s != nil {
		s.cancel()
		s.stream.Close()
	}
	err := e.sink.Close()
	e.wg.Wait()
	return err
}

func (e *Engine) wake(s *playSession) {
	select {
	case s.ctrl <- controlMsg{}:
	default:
	}
}

func (e *Engine) stopSession(s *playSession) {
	if s == nil {
		return
	}
	s.cancel()
	s.stream.Close()
	<-s.done
}

func (e *Engine) fail(s *playSession, err error) {
	e.mu.Lock()
	if e.session == s && !e.closed {
		e.status = StatusError
		e.err = err
		s.failed = true
	}
	e.mu.Unlock()
}

// stall 由 byteStream 在等待数据超时/恢复时调用。
func (e *Engine) stall(s *playSession, waiting bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.session != s || e.closed || !s.playing {
		return
	}
	if waiting {
		if e.status == StatusPlaying {
			e.status = StatusStalled
		}
	} else if e.status == StatusStalled {
		e.status = StatusPlaying
	}
}

// spectrumLoop 是唯一的频谱计算者，刷新上限 30fps。
//
// 空闲挂起：没有播放且 tap 没有新样本时，停止 ticker 并清空柱值，goroutine
// 只阻塞在 quit/wake 上；Load/Play 通过 spectrumWake 唤醒并重置 ticker。
// 这避免了无音频时每秒 30 次定时唤醒与一次无效 FFT。
func (e *Engine) spectrumLoop() {
	defer e.wg.Done()
	ticker := time.NewTicker(fftInterval)
	defer ticker.Stop()
	samples := make([]float32, fftSize)
	zero := make([]float32, SpectrumBars)
	tick := ticker.C
	active := true
	for {
		select {
		case <-e.quit:
			return
		case <-e.spectrumWake:
			if !active {
				active = true
				ticker.Reset(fftInterval)
				tick = ticker.C
			}
			continue
		case <-tick:
		}
		e.spectrumTicks.Add(1)
		n := e.tap.snapshot(samples)
		e.analyzer.update(samples[:n])
		e.spectrum.set(e.analyzer.bars())
		if n == 0 && !e.playing() {
			active = false
			ticker.Stop()
			tick = nil
			e.spectrum.set(zero)
		}
	}
}

// notifySpectrum 唤醒可能已挂起的频谱循环（不阻塞、可重复调用）。
func (e *Engine) notifySpectrum() {
	select {
	case e.spectrumWake <- struct{}{}:
	default:
	}
}

// playing 报告当前是否有活动会话在播放。
func (e *Engine) playing() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.session != nil && e.session.playing && !e.closed
}

const chunkFrames = 1024 // 约 21ms @48kHz，暂停/Seek 延迟上限

func (e *Engine) runSession(s *playSession) {
	defer e.wg.Done()
	defer close(s.done)
	defer s.stream.Close()
	defer func() {
		if s.decoder != nil {
			_ = s.decoder.Close()
		}
		s.stream.wait()
	}()

	raw := make([][2]float64, chunkFrames)
	inter := make([]float32, chunkFrames*2)
	mono := make([]float32, chunkFrames)
	sinkRate := beep.SampleRate(e.sink.Format().SampleRate)

	for {
		if s.ctx.Err() != nil {
			return
		}
		e.drainCtrl(s)
		if s.ctx.Err() != nil {
			return
		}

		e.mu.Lock()
		playing, eof, closed := s.playing, s.eof, e.closed
		e.mu.Unlock()
		if closed {
			return
		}
		if !playing {
			select {
			case <-s.ctx.Done():
				return
			case m := <-s.ctrl:
				e.applyCtrl(s, m)
			}
			continue
		}
		if eof {
			// 播完后再次 Play：从头开始。
			if err := e.doSeek(s, 0); err != nil {
				e.fail(s, err)
				return
			}
			continue
		}

		n, ok := s.resample.Stream(raw)
		if err := s.resample.Err(); err != nil {
			e.fail(s, err)
			return
		}
		if n == 0 {
			if !ok {
				e.finish(s)
				continue
			}
			continue
		}
		if err := e.writeChunk(s, raw[:n], inter, mono, sinkRate); err != nil {
			if errors.Is(err, audio.ErrClosed) || errors.Is(err, ErrClosed) {
				return
			}
			e.fail(s, err)
			return
		}
		// 每个块后检查控制消息，暂停/Seek 的响应不超过一个块。
		select {
		case m := <-s.ctrl:
			e.applyCtrl(s, m)
		default:
		}
	}
}

func (e *Engine) drainCtrl(s *playSession) {
	for {
		select {
		case m := <-s.ctrl:
			e.applyCtrl(s, m)
		default:
			return
		}
	}
}

func (e *Engine) applyCtrl(s *playSession, m controlMsg) {
	if m.seek == nil {
		return
	}
	err := e.doSeek(s, *m.seek)
	if m.ack != nil {
		m.ack <- err
	}
}

// writeChunk 应用音量、推频谱采样、写设备并推进位置。
func (e *Engine) writeChunk(s *playSession, raw [][2]float64, inter, mono []float32, sinkRate beep.SampleRate) error {
	e.applyEqualizer(s, raw)
	channels := e.sink.Format().Channels
	vol := math.Float64frombits(e.volume.Load())
	for i, fr := range raw {
		l := float32(fr[0] * vol)
		r := float32(fr[1] * vol)
		mono[i] = (l + r) * 0.5
		if channels == 1 {
			inter[i] = mono[i]
		} else {
			inter[i*2] = l
			inter[i*2+1] = r
		}
	}
	e.tap.push(mono[:len(raw)])
	frames := inter[:len(raw)*channels]
	if err := e.sink.WriteFrames(frames); err != nil {
		return err
	}
	s.played += int64(len(raw))
	e.posNs.Store(s.baseNs + s.played*int64(time.Second)/int64(sinkRate))
	e.updateBuffered(s)
	return nil
}

// updateBuffered 以已下载字节占比换算可播时长（Duration 已知时）。
func (e *Engine) updateBuffered(s *playSession) {
	down, total := s.stream.downloaded()
	if total <= 0 {
		if down > 0 && s.eof {
			e.bufferNs.Store(int64(s.info.duration))
		}
		return
	}
	frac := float64(down) / float64(total)
	if frac > 1 {
		frac = 1
	}
	e.bufferNs.Store(int64(float64(s.info.duration) * frac))
}

// finish 到结尾：停在 Paused，位置给到 Duration。
func (e *Engine) finish(s *playSession) {
	s.eof = true
	e.mu.Lock()
	if e.session == s && !e.closed {
		s.playing = false
		e.status = StatusPaused
	}
	dur := e.duration
	e.mu.Unlock()
	if dur > 0 {
		e.posNs.Store(int64(dur))
	}
	e.bufferNs.Store(int64(dur))
}

// doSeek 按格式选择本地重定位（FLAC/OGG/WAV 帧级）或重连 + 对齐（MP3）。
func (e *Engine) doSeek(s *playSession, target time.Duration) error {
	if target < 0 {
		target = 0
	}
	e.mu.Lock()
	dur := e.duration
	e.mu.Unlock()
	if dur > 0 && target > dur {
		target = dur
	}

	var err error
	switch s.info.kind {
	case "flac", "ogg", "wav":
		// 这三种解码器都支持按样本帧精确定位，无需重连。
		sample := int(target.Seconds() * float64(s.format.SampleRate))
		err = s.decoder.Seek(sample)
		if err == nil {
			s.resample = beep.Resample(3, s.format.SampleRate, beep.SampleRate(e.sink.Format().SampleRate), s.decoder)
		}
	case "mp3":
		err = e.seekMP3(s, target)
	default:
		err = ErrUnsupportedFormat
	}
	if err != nil {
		return err
	}

	s.played = 0
	s.baseNs = int64(target)
	e.posNs.Store(int64(target))
	e.mu.Lock()
	s.eof = false
	e.mu.Unlock()
	if f, ok := e.sink.(audio.Flusher); ok {
		_ = f.Flush()
	}
	return nil
}

// seekMP3 关闭旧解码器，跳到估算字节位置并对齐到帧头，再解码丢弃到目标时刻。
// CBR 下误差小于一帧；VBR 以 Xing 时长与字节比例估算，接受更大误差。
func (e *Engine) seekMP3(s *playSession, target time.Duration) error {
	size, _ := s.stream.downloaded()
	if size <= 0 || s.info.duration <= 0 {
		return errors.New("player: MP3 缺少长度信息，无法定位")
	}
	ratio := float64(target) / float64(s.info.duration)
	if ratio > 1 {
		ratio = 1
	}
	offset := s.info.dataStart + int64(float64(size-s.info.dataStart)*ratio)
	if offset < s.info.dataStart {
		offset = s.info.dataStart
	}
	if offset >= size {
		offset = size - 1
	}
	if _, err := s.stream.Seek(offset, io.SeekStart); err != nil {
		return err
	}
	frameOff, _, err := scanMP3(s.stream)
	if err != nil {
		return err
	}
	if s.decoder != nil {
		_ = s.decoder.Close()
	}
	decoder, format, err := openDecoder(s.stream, s.info)
	if err != nil {
		return err
	}
	s.decoder = decoder
	s.format = format
	s.resample = beep.Resample(3, format.SampleRate, beep.SampleRate(e.sink.Format().SampleRate), decoder)

	audioFrac := 0.0
	if total := size - s.info.dataStart; total > 0 {
		audioFrac = float64(frameOff-s.info.dataStart) / float64(total)
	}
	start := time.Duration(float64(s.info.duration) * audioFrac)
	s.seekStart = start
	skip := target - start
	if skip > 0 {
		e.skipFrames(s.resample, int64(skip.Seconds()*float64(e.sink.Format().SampleRate)))
	}
	return nil
}

func (e *Engine) skipFrames(r *beep.Resampler, frames int64) {
	if frames <= 0 {
		return
	}
	buf := make([][2]float64, chunkFrames)
	for skipped := int64(0); skipped < frames; {
		n, ok := r.Stream(buf)
		if n == 0 && !ok {
			return
		}
		skipped += int64(n)
	}
}

// readOnly 把 byteStream 收窄成只读 Reader，避免 go-mp3 在建立解码器时
// 扫描整首文件建立帧表；MP3 的定位由 seekMP3 自己重连处理。
type readOnly struct{ r io.Reader }

func (r readOnly) Read(p []byte) (int, error) { return r.r.Read(p) }
func (readOnly) Close() error                 { return nil }

func openDecoder(s *byteStream, info mediaInfo) (beep.StreamSeekCloser, beep.Format, error) {
	switch info.kind {
	case "flac":
		return flac.Decode(s)
	case "mp3":
		return mp3.Decode(readOnly{r: s})
	case "ogg":
		d, f, err := vorbis.Decode(s)
		if err != nil {
			return nil, beep.Format{}, fmt.Errorf("player: OGG/Vorbis 解码失败: %w", err)
		}
		return d, f, nil
	case "wav":
		d, f, err := wav.Decode(s)
		if err != nil {
			return nil, beep.Format{}, fmt.Errorf("player: WAV 解码失败: %w", err)
		}
		return d, f, nil
	default:
		return nil, beep.Format{}, ErrUnsupportedFormat
	}
}
