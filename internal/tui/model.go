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

// ModalKind 是模态类型。壳层实现退出确认、帮助与搜索窗。
type ModalKind int

const (
	ModalQuit ModalKind = iota
	ModalHelp
	ModalSearch
)

// Modal 是模态栈中的一项。搜索窗在壳层内维护输入缓冲与焦点。
type Modal struct {
	Kind   ModalKind
	Title  string
	Text   string // 搜索关键词缓冲
	Cursor int    // 光标在 []rune(Text) 中的位置
	Focus  int    // 0 输入框 / 1 主按钮 / 2 次按钮；退出确认 0 取消 1 退出
}

// contentState 是一页内容区的选中与滚动位置，切页/返回时按页保留。
type contentState struct {
	sel    int
	scroll int
}

// backEntry 是返回栈的一帧，记录来源页与内容区位置（docs/ui-ux.md §9）。
type backEntry struct {
	page   Page
	navIdx int
	focus  Focus
	sel    int
	scroll int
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
	detail    bool
	modals    []Modal

	// 内容区位置按页保留；back 是返回栈，固定容量避免切片别名。
	contentStates [8]contentState
	back          [8]backEntry
	backDepth     int

	searchQuery   string
	imageProtocol string

	// 双击判定：同一坐标、间隔 ≤420ms（docs/ui-ux.md §11）。
	lastClickX, lastClickY int
	lastClickAt            time.Time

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

// recomputeLayout 在尺寸或页面（私人 FM 收起右栏）变化后重算四区几何。
func (m *Model) recomputeLayout() {
	m.layout = ComputeLayout(m.width, m.height)
	if m.page == PageFM {
		m.layout = m.layout.WithoutRight()
	}
}

func (m *Model) pageIdx() int { return int(m.page) - 1 }

func (m Model) contentState() contentState {
	i := m.pageIdx()
	if i < 0 || i >= len(m.contentStates) {
		return contentState{}
	}
	return m.contentStates[i]
}

func (m *Model) setContentState(s contentState) {
	i := m.pageIdx()
	if i < 0 || i >= len(m.contentStates) {
		return
	}
	m.contentStates[i] = s
}

// listCount 是壳层占位列表的条目数；0 表示该页不是列表页。
// 波 3 接入真实页面数据后由页面模块替换。
func (p Page) listCount() int {
	switch p {
	case PageDaily:
		return 30
	case PagePlaylists:
		return 12
	case PageQueue:
		return 8
	default:
		return 0
	}
}

// listPage 报告当前是否应把内容区画成可选列表。
func (m Model) listPage() bool {
	return !m.detail && m.page.listCount() > 0
}

// rowHeight 是紧凑模式（内容区 < 44 列）下的行高。
func (m Model) rowHeight() int {
	if m.layout.Compact() {
		return 2
	}
	return 1
}

// visibleItems 返回内容区一次能容纳的列表条目数。
func (m Model) visibleItems(innerH int) int {
	if !m.listPage() {
		return 0
	}
	h := innerH
	if !m.layout.Compact() {
		h-- // 表头
	}
	if h <= 0 {
		return 0
	}
	n := h / m.rowHeight()
	if n < 1 {
		n = 1
	}
	return n
}

// clampContent 让选中项落在合法范围，并把滚动窗口拉回可视区。
func (m *Model) clampContent(innerH int) {
	st := m.contentState()
	count := m.page.listCount()
	if count <= 0 {
		st.sel, st.scroll = 0, 0
		m.setContentState(st)
		return
	}
	if st.sel < 0 {
		st.sel = 0
	}
	if st.sel > count-1 {
		st.sel = count - 1
	}
	vis := m.visibleItems(innerH)
	if vis < 1 {
		vis = 1
	}
	if st.sel < st.scroll {
		st.scroll = st.sel
	}
	if st.sel >= st.scroll+vis {
		st.scroll = st.sel - vis + 1
	}
	if st.scroll < 0 {
		st.scroll = 0
	}
	if st.scroll > count-vis {
		st.scroll = count - vis
	}
	if st.scroll < 0 {
		st.scroll = 0
	}
	m.setContentState(st)
}

// contentInnerHeight 是内容面板内部可用行数。
func (m Model) contentInnerHeight() int {
	return max(0, m.layout.TopHeight-2)
}

// pushBack 在打开详情壳前压入来源页位置。
func (m *Model) pushBack() {
	if m.backDepth >= len(m.back) {
		return
	}
	st := m.contentState()
	m.back[m.backDepth] = backEntry{
		page: m.page, navIdx: m.navIdx, focus: m.focus, sel: st.sel, scroll: st.scroll,
	}
	m.backDepth++
}

// popBack 恢复来源页的选中与滚动位置；没有层级时返回 false。
func (m *Model) popBack() bool {
	if m.backDepth == 0 {
		return false
	}
	m.backDepth--
	e := m.back[m.backDepth]
	m.page = e.page
	m.navIdx = e.navIdx
	m.focus = e.focus
	m.detail = false
	m.setContentState(contentState{sel: e.sel, scroll: e.scroll})
	m.recomputeLayout()
	return true
}

// switchPage 切换数字页并重置内容焦点语义（数字键/导航 Enter）。
func (m *Model) switchPage(p Page) {
	if p < PageDaily || p > PageAccount {
		return
	}
	m.page = p
	m.navIdx = int(p) - 1
	m.detail = false
	m.recomputeLayout()
	m.clampContent(m.contentInnerHeight())
}

// setPageStatus 生成切换后的页面状态文案。
func (m *Model) setPageStatus() {
	if m.page.Phase2() {
		m.status = m.page.Title() + " 未开放（phase 2）· 按 1–8 切页"
		return
	}
	m.status = "已切换到" + m.page.Title() + " · 页面业务待实现"
}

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
