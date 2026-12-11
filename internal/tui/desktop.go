package tui

import (
	"math"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/player"
)

// DesktopState 是 TUI 发布给桌面集成的只读快照；不含 URL、token、手机号。
// 字段与 docs/desktop-integration.md §8.2 的草案一致。
type DesktopState struct {
	HasTrack bool
	TrackID  string // 由 Song.Hash 派生，不含鉴权信息
	Title    string
	Artists  []string
	Album    string
	Duration time.Duration
	Status   player.Status
	Position time.Duration // 发布时刻的位置，仅用于 Seeked 判定
	Volume   float64
	Shuffle  bool
	CanNext  bool
	CanPrev  bool
	CanSeek  bool
	SeekSeq  uint64 // 每次显式 seek 递增；desktop 据此发 Seeked
}

// DesktopPort 由 cmd 适配 desktop.Service；实现必须非阻塞，只做内存写。
type DesktopPort interface {
	Publish(DesktopState)
}

// WithDesktopPort 注入桌面集成端口；nil 时所有发布都是 no-op。
func WithDesktopPort(p DesktopPort) Option {
	return func(m *Model) {
		m.desktop = p
	}
}

// DesktopActionKind 是桌面端发来的动作类型。
type DesktopActionKind int

const (
	DesktopPlay DesktopActionKind = iota
	DesktopPause
	DesktopPlayPause
	DesktopStop
	DesktopNext
	DesktopPrev
	DesktopSeek
	DesktopSetPosition
	DesktopSetVolume
	DesktopSetShuffle
	DesktopQuit
)

// DesktopActionMsg 由 cmd 桥接 program.Send 注入，复用现有播放/队列路径。
// Offset 是相对 seek，Position 是绝对定位，TrackID 用于丢弃过期的 SetPosition。
type DesktopActionMsg struct {
	Kind     DesktopActionKind
	TrackID  string
	Offset   time.Duration
	Position time.Duration
	Volume   float64
	Shuffle  bool
}

// Publish 生成桌面快照并交给注入的 DesktopPort。nowPlaying 是当前正在播放的
// 曲目 Hash；空串表示尚未真正起播。发布只做内存写，不阻塞 UI。
func (m *Model) Publish(nowPlaying string) {
	if m.desktop == nil {
		return
	}
	m.desktop.Publish(m.desktopState(nowPlaying))
}

// publishDesktop 用当前 nowPlaying 发布一次；供 Update 内的状态变化点调用。
func (m *Model) publishDesktop() {
	m.Publish(m.nowPlaying)
}

func (m Model) desktopState(nowPlaying string) DesktopState {
	trackID := nowPlaying
	if trackID == "" {
		trackID = m.nowSong.Hash
	}
	hasTrack := trackID != "" || m.nowSong.Title != ""
	state := DesktopState{
		HasTrack: hasTrack,
		TrackID:  trackID,
		Title:    m.nowSong.Title,
		Artists:  append([]string(nil), m.nowSong.Artists...),
		Album:    m.nowSong.Album,
		Duration: m.nowSong.Duration,
		Volume:   float64(m.volume) / 100,
		Shuffle:  m.settings.Shuffle,
		SeekSeq:  m.desktopSeekSeq,
	}
	if m.playback != nil {
		st := m.playback.State()
		state.Status = st.Status
		state.Position = st.Position
		if state.Duration <= 0 && st.Duration > 0 {
			state.Duration = st.Duration
		}
		state.CanSeek = st.Duration > 0
	}
	if m.queue != nil {
		_, state.CanNext = m.queue.PeekNext()
		state.CanPrev = m.queue.Len() > 0
	}
	return state
}

// markDesktopSeek 记录一次显式 seek 后的位置与序号；desktop 据此发 Seeked。
func (m *Model) markDesktopSeek(pos time.Duration) {
	m.desktopSeekSeq++
	m.publishDesktop()
}

// onDesktopAction 把桌面动作路由到现有播放/队列路径；返回的命令仍由 tea 执行。
func (m *Model) onDesktopAction(msg DesktopActionMsg) tea.Cmd {
	if m.playback == nil {
		m.status = "未装配播放器 · 桌面动作已忽略"
		return nil
	}
	switch msg.Kind {
	case DesktopPlay:
		if m.playback.State().Status != player.StatusPlaying {
			_ = m.playback.Play()
			m.status = "桌面：继续播放"
			m.publishDesktop()
			return m.ensureTick()
		}
	case DesktopPause:
		m.captureSpectrumFrame()
		_ = m.playback.Pause()
		m.status = "桌面：已暂停"
		m.publishDesktop()
		return m.ensureTick()
	case DesktopPlayPause:
		return m.togglePlay()
	case DesktopStop:
		// 播放层没有 Stop：按文档语义用「暂停 + 回曲首」近似。
		m.clearSpectrumFrame()
		_ = m.playback.Pause()
		_ = m.playback.Seek(0)
		m.markDesktopSeek(0)
		m.status = "桌面：已停止（回曲首）"
		return m.ensureTick()
	case DesktopNext:
		return m.skipTrack(1)
	case DesktopPrev:
		return m.skipTrack(-1)
	case DesktopSeek:
		m.seek(msg.Offset)
		return nil
	case DesktopSetPosition:
		if msg.TrackID != "" && msg.TrackID != m.nowPlaying && msg.TrackID != m.nowSong.Hash {
			m.status = "桌面：定位请求已过期，忽略"
			return nil
		}
		m.seekTo(msg.Position)
		return nil
	case DesktopSetVolume:
		return m.setVolumePercent(int(math.Round(msg.Volume * 100)))
	case DesktopSetShuffle:
		m.settings.Shuffle = msg.Shuffle
		m.syncQueueShuffle()
		m.status = "桌面：随机播放 " + onOff(m.settings.Shuffle)
		m.publishDesktop()
		return m.persistSettings()
	case DesktopQuit:
		m.pushModal(newQuitModal())
		return nil
	}
	return nil
}
