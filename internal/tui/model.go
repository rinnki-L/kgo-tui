package tui

import (
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/player"
	"github.com/rinnki-L/kgo-tui/internal/theme"
)

// 帧节奏，对应 docs/ui-ux.md §13 与 architecture.md §10。
const (
	frameImmersive = 60 * time.Millisecond
	framePlaying   = 250 * time.Millisecond
	frameIdle      = 900 * time.Millisecond
)

// Focus 是焦点区：只有导航和内容区两个。
type Focus int

const (
	FocusNavigation Focus = iota
	FocusContent
)

// Page 是八个数字页。
type Page int

const (
	PageDaily Page = iota + 1
	PageFM
	PageExplore
	PageSearch
	PagePlaylists
	PageQueue
	PageSettings
	PageAccount
)

// Title 返回导航与面板标题。
func (p Page) Title() string {
	switch p {
	case PageDaily:
		return "每日推荐"
	case PageFM:
		return "私人 FM"
	case PageExplore:
		return "探索发现"
	case PageSearch:
		return "搜索"
	case PagePlaylists:
		return "我的歌单"
	case PageQueue:
		return "播放队列"
	case PageSettings:
		return "设置"
	case PageAccount:
		return "账号与登录"
	default:
		return "未知页面"
	}
}

// Phase2 表示该页在 v1 不验收，入口显示未开放。
func (p Page) Phase2() bool {
	return p == PageFM || p == PageExplore
}

// ModalKind 是模态类型。骨架只实现退出确认与帮助。
type ModalKind int

const (
	ModalQuit ModalKind = iota
	ModalHelp
)

// Modal 是模态栈中的一项。
type Modal struct {
	Kind  ModalKind
	Title string
}

// Option 配置 Model。
type Option func(*Model)

// WithTheme 注入主题（深浅由调用方决定）。
func WithTheme(t theme.Theme) Option {
	return func(m *Model) {
		m.theme = t
		m.styles = t.Styles()
	}
}

// Model 是 Bubble Tea 的唯一 UI 状态持有者。
type Model struct {
	width, height int
	layout        Layout

	focus  Focus
	page   Page
	navIdx int

	immersive bool
	modals    []Modal

	theme  theme.Theme
	styles theme.Styles

	playback player.Playback
	status   string

	tickSeq int
	ticking bool
}

// New 构造 UI 骨架。playback 必须是可用的实现（测试与无声卡环境用 player.Fake）。
func New(pb player.Playback, opts ...Option) Model {
	m := Model{
		page:     PageDaily,
		navIdx:   int(PageDaily) - 1,
		focus:    FocusContent,
		theme:    theme.Dark(),
		playback: pb,
		status:   "骨架就绪 · 按 1–8 切页 · ? 帮助 · q 退出",
	}
	m.styles = m.theme.Styles()
	for _, opt := range opts {
		opt(&m)
	}
	return m
}

// Init 不发起网络与磁盘 IO；骨架启动时也没有需要 tick 的播放。
func (m Model) Init() tea.Cmd { return nil }

// Page 返回当前页，供测试与外部观察。
func (m Model) Page() Page { return m.page }

// Focus 返回当前焦点区。
func (m Model) Focus() Focus { return m.focus }

// tickMsg 是帧 tick；seq 用于丢弃旧链。
type tickMsg struct{ seq int }

// frameInterval 返回当前应使用的帧间隔与是否继续 tick。
// 无播放、无加载、无倒计时时不 tick（architecture §10）。
func (m Model) frameInterval() (time.Duration, bool) {
	if m.playback == nil {
		return 0, false
	}
	st := m.playback.State()
	switch st.Status {
	case player.StatusPlaying:
		if m.immersive {
			return frameImmersive, true
		}
		return framePlaying, true
	case player.StatusLoading, player.StatusStalled:
		return framePlaying, true
	case player.StatusPaused:
		if st.Position > 0 {
			return frameIdle, true
		}
	}
	return 0, false
}

// ensureTick 在需要时启动唯一一条 tick 链，避免重复 tick。
func (m *Model) ensureTick() tea.Cmd {
	if m.ticking {
		return nil
	}
	interval, ok := m.frameInterval()
	if !ok {
		return nil
	}
	m.tickSeq++
	m.ticking = true
	seq := m.tickSeq
	return tea.Tick(interval, func(time.Time) tea.Msg {
		return tickMsg{seq: seq}
	})
}
