package audio

import (
	"encoding/binary"
	"io"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ebitengine/oto/v3"
)

// DefaultFormat 是启动时优先请求的输出格式。oto 只会创建一个设备上下文，
// 因此进程内所有 Sink 共享同一个采样率与声道数。
func DefaultFormat() Format { return Format{SampleRate: 48000, Channels: 2} }

// queueLimit 是设备缓冲的目标上限：约 250ms。写帧超过它就阻塞，
// 播放位置与设备实际发声的偏差维持在这个量级。
const queueLimit = 250 * time.Millisecond

// otoSink 把阻塞写队列接到 oto.Player 的拉取式读取上。
type otoSink struct {
	format Format
	player *oto.Player

	volume atomic.Uint64 // math.Float64bits

	mu     sync.Mutex
	cond   *sync.Cond
	buf    []byte
	limit  int
	closed bool
}

var _ Sink = (*otoSink)(nil)

var (
	ctxMu     sync.Mutex
	ctx       *oto.Context
	ctxFormat Format
	ctxErr    error
)

// deviceContext 懒创建进程内唯一的 oto 上下文。格式不一致时返回错误。
// 无声卡或缺少 ALSA/Pulse 时这里失败，调用方应回退到假播放器或禁用播放。
func deviceContext(format Format) (*oto.Context, error) {
	ctxMu.Lock()
	defer ctxMu.Unlock()
	if ctx != nil || ctxErr != nil {
		if ctxErr != nil {
			return nil, ctxErr
		}
		if ctxFormat != format {
			return nil, ErrBadFormat
		}
		return ctx, nil
	}
	c, ready, err := oto.NewContext(&oto.NewContextOptions{
		SampleRate:      format.SampleRate,
		ChannelCount:    format.Channels,
		Format:          oto.FormatFloat32LE,
		ApplicationName: "kgo-tui",
	})
	if err != nil {
		ctxErr = err
		return nil, err
	}
	select {
	case <-ready:
		if err := c.Err(); err != nil {
			ctxErr = err
			return nil, err
		}
	case <-time.After(5 * time.Second):
		ctxErr = ErrDeviceTimeout
		return nil, ctxErr
	}
	ctx = c
	ctxFormat = format
	return ctx, nil
}

// Open 打开系统输出设备。设备不可用时返回错误，调用方可据此回退假实现。
func Open(format Format) (Sink, error) {
	if err := format.Validate(); err != nil {
		return nil, err
	}
	device, err := deviceContext(format)
	if err != nil {
		return nil, err
	}
	s := &otoSink{
		format: format,
		limit:  int(int64(format.SampleRate) * int64(format.Channels) * 4 * int64(queueLimit) / int64(time.Second)),
	}
	s.cond = sync.NewCond(&s.mu)
	s.volume.Store(math.Float64bits(1))
	s.player = device.NewPlayer(s)
	s.player.Play()
	return s, nil
}

// Format 实现 Sink。
func (s *otoSink) Format() Format { return s.format }

// WriteFrames 实现 Sink：按当前音量缩放并转成设备要求的 float32 字节序。
func (s *otoSink) WriteFrames(frames []float32) error {
	if len(frames)%s.format.Channels != 0 {
		return ErrBadFormat
	}
	vol := math.Float64frombits(s.volume.Load())
	out := make([]byte, len(frames)*4)
	for i, f := range frames {
		binary.LittleEndian.PutUint32(out[i*4:], math.Float32bits(float32(float64(f)*vol)))
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for !s.closed && len(s.buf) >= s.limit {
		s.cond.Wait()
	}
	if s.closed {
		return ErrClosed
	}
	s.buf = append(s.buf, out...)
	s.cond.Broadcast()
	return nil
}

// SetVolume 实现 Sink，v 夹到 [0, 1]。
func (s *otoSink) SetVolume(v float64) {
	if v < 0 || math.IsNaN(v) {
		v = 0
	}
	if v > 1 {
		v = 1
	}
	s.volume.Store(math.Float64bits(v))
}

// Flush 实现 Sink：丢弃排队未播放的帧。
func (s *otoSink) Flush() error {
	s.mu.Lock()
	s.buf = s.buf[:0]
	s.cond.Broadcast()
	s.mu.Unlock()
	return nil
}

// Close 实现 Sink，可重复调用。
func (s *otoSink) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.buf = nil
	s.cond.Broadcast()
	s.mu.Unlock()

	// 停止设备继续拉取，避免阻塞中的写者等不到消费。
	if s.player != nil {
		s.player.PauseAndStopReading()
	}
	return nil
}

// Read 是 oto 的拉取端。缓冲为空时阻塞；关闭且排空后返回 EOF。
func (s *otoSink) Read(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for len(s.buf) == 0 && !s.closed {
		s.cond.Wait()
	}
	if len(s.buf) == 0 {
		return 0, io.EOF
	}
	n := copy(p, s.buf)
	s.buf = s.buf[n:]
	if len(s.buf) == 0 {
		s.buf = nil
	}
	s.cond.Broadcast() // 唤醒被缓冲上限挡住的写者
	return n, nil
}
