// Package audio 封装系统音频输出。播放层只依赖这里的 Sink，不直接碰 oto。
//
// 设计约束：
//   - Sink 只暴露格式、写帧、音量与关闭，不知道解码格式与网络；
//   - 写帧是阻塞的，缓冲满了就等待设备消费，播放器据此得到自然的节奏；
//   - 测试可以换成内存 Sink，不需要真实声卡。
package audio

import (
	"errors"
	"fmt"
)

// Format 是输出设备接受的 PCM 格式。样本是交错的 float32，范围 [-1, 1]。
type Format struct {
	SampleRate int // 每秒帧数
	Channels   int // 1 或 2
}

// Validate 检查格式是否被输出层支持。
func (f Format) Validate() error {
	if f.SampleRate <= 0 {
		return fmt.Errorf("%w: 采样率 %d", ErrBadFormat, f.SampleRate)
	}
	if f.Channels != 1 && f.Channels != 2 {
		return fmt.Errorf("%w: 声道数 %d", ErrBadFormat, f.Channels)
	}
	return nil
}

// BytesPerFrame 返回一帧（所有声道）在 float32 表示下的字节数。
func (f Format) BytesPerFrame() int { return f.Channels * 4 }

// Sink 是音频输出端点。实现必须可被单个写 goroutine 与设备读 goroutine 并发使用。
type Sink interface {
	// Format 返回设备实际格式；播放层据此重采样。
	Format() Format
	// WriteFrames 写入交错 float32 帧，长度为声道的整数倍；缓冲满时阻塞。
	// Close 之后返回 ErrClosed。
	WriteFrames(frames []float32) error
	// SetVolume 设置输出音量，夹到 [0, 1]。
	SetVolume(v float64)
	// Flush 丢弃尚未送到设备的帧，用于 Seek 后消除旧音频。
	Flush() error
	// Close 幂等关闭；关闭后 WriteFrames 返回 ErrClosed，设备读取得到 EOF。
	Close() error
}

// Flusher 是可选能力：设备支持丢弃缓冲时，Sink 应实现它。
type Flusher interface {
	Flush() error
}

// 输出层错误。调用方可用 errors.Is 区分。
var (
	ErrClosed        = errors.New("audio: 输出已关闭")
	ErrBadFormat     = errors.New("audio: 不支持的格式")
	ErrDeviceTimeout = errors.New("audio: 设备初始化超时")
)
