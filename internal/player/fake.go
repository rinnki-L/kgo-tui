package player

import (
	"context"
	"sync"
	"time"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
)

// spectrumLen 是假实现的频谱柱数，固定不变。
const spectrumLen = 64

// defaultDuration 是假实现的默认曲目时长（未提供更精确信息时）。
const defaultDuration = 3*time.Minute + 45*time.Second

// Fake 是按固定速率推进 Position 的 Playback 假实现。
//
// 它不打开声卡、不读网络，UI 在无声卡环境可以完整跑通；Spectrum 恒为定长全零。
// 所有状态由互斥锁保护，可被 UI goroutine 高频轮询。
type Fake struct {
	mu       sync.Mutex
	now      func() time.Time
	closed   bool
	status   Status
	duration time.Duration
	basePos  time.Duration // 最近一次 Play/Pause/Seek 时的位置
	started  time.Time     // 本段播放的起点；Paused 时无意义
	volume   float64
	err      error
	spectrum []float32
}

var _ Playback = (*Fake)(nil)

// NewFake 构造一个空闲的假播放器。
func NewFake() *Fake {
	return &Fake{
		now:      time.Now,
		status:   StatusIdle,
		duration: defaultDuration,
		volume:   0.6,
		spectrum: make([]float32, spectrumLen),
	}
}

// Load 重置当前曲目。假实现不区分格式，只记录时长占位。
func (f *Fake) Load(_ context.Context, src kugou.AudioSource) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return nil
	}
	f.status = StatusPaused
	f.basePos = 0
	f.started = time.Time{}
	f.err = nil
	// 保持默认时长；将来可由 AudioSource 元数据覆盖。
	_ = src
	return nil
}

// Play 开始或继续播放。
func (f *Fake) Play() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return nil
	}
	if f.status != StatusPlaying {
		f.started = f.now()
		f.status = StatusPlaying
	}
	return nil
}

// Pause 暂停并固化当前位置。
func (f *Fake) Pause() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed || f.status != StatusPlaying {
		return nil
	}
	f.basePos = f.positionLocked()
	f.started = time.Time{}
	f.status = StatusPaused
	return nil
}

// Seek 跳到指定位置，越界自动夹到 [0, Duration]。
func (f *Fake) Seek(d time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return nil
	}
	if d < 0 {
		d = 0
	}
	if d > f.duration {
		d = f.duration
	}
	f.basePos = d
	if f.status == StatusPlaying {
		f.started = f.now()
	}
	return nil
}

// SetVolume 设置音量，夹到 [0, 1]。
func (f *Fake) SetVolume(v float64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if v < 0 {
		v = 0
	}
	if v > 1 {
		v = 1
	}
	f.volume = v
}

// Position 返回当前位置，是高频查询的轻量路径。
func (f *Fake) Position() time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.positionLocked()
}

// State 返回完整快照。
func (f *Fake) State() PlayerState {
	f.mu.Lock()
	defer f.mu.Unlock()
	return PlayerState{
		Status:   f.status,
		Position: f.positionLocked(),
		Duration: f.duration,
		Buffered: f.duration,
		Volume:   f.volume,
		Err:      f.err,
	}
}

// Spectrum 返回定长全零频谱，长度固定不随状态变化。
func (f *Fake) Spectrum() []float32 {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]float32, len(f.spectrum))
	copy(out, f.spectrum)
	return out
}

// Close 幂等关闭。关闭后所有查询保持稳定，不 panic。
func (f *Fake) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return nil
	}
	f.basePos = f.positionLocked()
	f.started = time.Time{}
	f.status = StatusIdle
	f.closed = true
	return nil
}

// positionLocked 需在持锁状态下调用。
func (f *Fake) positionLocked() time.Duration {
	if f.closed {
		return f.basePos
	}
	pos := f.basePos
	if f.status == StatusPlaying {
		pos += f.now().Sub(f.started)
	}
	if pos < 0 {
		pos = 0
	}
	if pos >= f.duration {
		pos = f.duration
		if f.status == StatusPlaying {
			// 到结尾即停，避免 UI 一直以为还在播放。
			f.status = StatusPaused
			f.basePos = f.duration
			f.started = time.Time{}
		}
	}
	return pos
}
