// Package player 定义播放能力面。实现可替换，UI 只依赖这里的接口。
package player

import (
	"context"
	"time"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
)

// Status 是播放状态。
type Status int

const (
	StatusIdle Status = iota
	StatusLoading
	StatusPlaying
	StatusPaused
	StatusStalled // 缓冲不足
	StatusError
)

// String 返回状态的中文文案，供状态栏直接使用。
func (s Status) String() string {
	switch s {
	case StatusLoading:
		return "正在加载"
	case StatusPlaying:
		return "正在播放"
	case StatusPaused:
		return "已暂停"
	case StatusStalled:
		return "缓冲中"
	case StatusError:
		return "播放失败"
	default:
		return "未在播放"
	}
}

// PlayerState 是播放器的一帧快照，UI 轮询使用。
type PlayerState struct {
	Status   Status
	Position time.Duration
	Duration time.Duration
	Buffered time.Duration // 已解码可播量
	Volume   float64       // 0..1
	Err      error
}

// Playback 是 TUI 持有的播放接口。
type Playback interface {
	Load(ctx context.Context, src kugou.AudioSource) error
	Play() error
	Pause() error
	Seek(d time.Duration) error
	SetVolume(v float64)
	Position() time.Duration // 轻量高频查询，帧循环用
	State() PlayerState      // 完整快照
	Spectrum() []float32     // 长度固定、0..1；无数据时全零
	Close() error
}
