package tui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/player"
)

// Update 只做状态变换并返回 tea.Cmd；不做网络、磁盘、解码或等待。
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.recomputeLayout()
		m.clampNav()
		m.clampContent(m.contentInnerHeight())
		return m, nil

	case tickMsg:
		if msg.seq != m.tickSeq {
			return m, nil // 旧 tick 链，丢弃
		}
		m.ticking = false
		return m, m.ensureTick()

	case tea.KeyPressMsg:
		return m.handleKey(msg)

	case dailyMsg:
		return m, m.onDailyMsg(msg)

	case searchSongsMsg:
		m.onSearchSongsMsg(msg)
		return m, nil

	case searchPlaylistsMsg:
		m.onSearchPlaylistsMsg(msg)
		return m, nil

	case playResultMsg:
		return m, m.onPlayResult(msg)

	case favoriteMsg:
		m.onFavoriteMsg(msg)
		return m, nil

	case mouseActionMsg:
		return m.handleMouse(msg)
	}
	return m, nil
}

// 输入路由顺序：模态栈顶 > 输入框（含在模态内）> 沉浸页 > 全局键 > 数字切页 > 页面键。
func (m Model) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	k := msg.String()
	if k == "ctrl+c" {
		return m, tea.Quit
	}

	// 1) 模态栈只处理栈顶；页面键与数字切页全部失效。
	if len(m.modals) > 0 {
		return m.handleModalKey(msg)
	}

	// 2) 沉浸播放页优先于全局键与数字切页。
	if m.immersive {
		return m.handleImmersiveKey(msg)
	}

	// 3) 返回栈：Esc / Backspace / q 调用同一套返回逻辑。
	if (k == "esc" || k == "backspace" || k == "q") && m.backDepth > 0 {
		m.popBack()
		m.status = "已返回" + m.page.Title()
		return m, nil
	}

	switch k {
	case "q":
		m.pushModal(newQuitModal())
		return m, nil

	case "?":
		m.pushModal(newHelpModal())
		return m, nil

	case "/":
		m.pushModal(newSearchModal())
		m.status = "搜索窗壳：Enter 提交 · Esc 关闭 · Tab 切换按钮"
		return m, nil

	case "esc":
		if m.focus == FocusNavigation && m.layout.NavVisible {
			m.focus = FocusContent
			return m, nil
		}
		m.pushModal(newQuitModal())
		return m, nil

	case "tab":
		if m.layout.NavVisible {
			if m.focus == FocusNavigation {
				m.focus = FocusContent
			} else {
				m.focus = FocusNavigation
			}
		} else {
			m.focus = FocusContent
			m.status = "导航已收起，按 1–8 切页"
		}
		return m, nil

	case "i":
		m.immersive = true
		m.status = "沉浸播放页（壳层）· i / Esc / q 退出"
		return m, m.ensureTick()

	case "up", "k":
		if m.focus == FocusNavigation {
			m.navIdx--
			m.clampNav()
		} else {
			m.moveContent(-1)
		}
		return m, nil
	case "down", "j":
		if m.focus == FocusNavigation {
			m.navIdx++
			m.clampNav()
		} else {
			m.moveContent(1)
		}
		return m, nil

	case "pgup":
		m.moveContent(-12)
		return m, nil
	case "pgdown":
		m.moveContent(12)
		return m, nil
	case "home":
		m.moveContent(-1 << 20)
		return m, nil
	case "end":
		m.moveContent(1 << 20)
		return m, nil

	case "enter":
		if m.focus == FocusNavigation {
			m.switchPage(Page(m.navIdx + 1))
			m.focus = FocusContent
			m.setPageStatus()
			return m, nil
		}
		switch m.page {
		case PageDaily, PageSearch:
			return m, m.playSelected()
		}
		m.openDetail()
		return m, nil

	case "left", "h":
		m.seek(-10 * time.Second)
		return m, nil
	case "right", "l":
		m.seek(10 * time.Second)
		return m, nil

	case "space":
		return m, m.togglePlay()
	case "+", "=":
		m.adjustVolume(0.05)
		return m, nil
	case "-", "_":
		m.adjustVolume(-0.05)
		return m, nil

	case "r":
		switch m.page {
		case PageDaily:
			return m, m.reloadDaily()
		case PageSearch:
			return m, m.rerunSearch()
		}
		m.status = "已刷新（页面数据待后续代理接入）"
		return m, nil
	case "c":
		if m.page == PageDaily || m.page == PageSearch {
			return m, m.toggleFavorite()
		}
		m.status = "当前页没有可收藏的歌曲"
		return m, nil
	case "a":
		if m.page == PageDaily || m.page == PageSearch {
			m.insertNext()
			return m, nil
		}
		m.status = "当前页没有可插入队列的歌曲"
		return m, nil
	case "g":
		if m.page == PageDaily || m.page == PageSearch {
			m.status = "歌手页未开放（phase 2）· 可用 / 搜索歌手名"
			return m, nil
		}
		m.status = "歌手页未开放（phase 2）"
		return m, nil
	case "v":
		if m.page == PageSearch {
			m.toggleSearchKind()
			return m, nil
		}
		m.status = "v 仅在搜索页切换歌曲/歌单"
		return m, nil
	case "n", "b":
		m.status = "队列尚未接入（波 3）"
		return m, nil
	case "p":
		m.cycleImageProtocol()
		return m, nil
	case "f5":
		m.switchPage(PageAccount)
		m.focus = FocusContent
		m.status = "扫码登录尚未接入（壳层）"
		return m, nil
	case "f6":
		m.status = "短信登录暂未开放（phase 2）"
		return m, nil
	case "f9":
		m.status = "未登录，无需退出（壳层）"
		return m, nil
	}

	// 数字切页：1–8。
	if len(k) == 1 && k >= "1" && k <= "8" {
		m.switchPage(Page(int(k[0] - '0')))
		m.focus = FocusContent
		m.setPageStatus()
	}
	return m, nil
}

func (m Model) handleImmersiveKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	k := msg.String()
	switch k {
	case "i", "esc", "q", "backspace":
		m.immersive = false
		m.status = "已退出沉浸播放页"
		return m, m.ensureTick()
	case "space":
		return m, m.togglePlay()
	case "?":
		m.pushModal(newHelpModal())
		return m, nil
	case "+", "=":
		m.adjustVolume(0.05)
		return m, nil
	case "-", "_":
		m.adjustVolume(-0.05)
		return m, nil
	}
	// 沉浸页里数字键退出沉浸并切页（docs/ui-ux.md §9）。
	if len(k) == 1 && k >= "1" && k <= "8" {
		m.immersive = false
		m.switchPage(Page(int(k[0] - '0')))
		m.focus = FocusContent
		m.setPageStatus()
	}
	return m, m.ensureTick()
}

func (m Model) handleModalKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	top := &m.modals[len(m.modals)-1]
	k := msg.String()

	switch top.Kind {
	case ModalHelp:
		// 帮助弹窗任意键关闭，但不把这次按键继续派发。
		m.modals = m.modals[:len(m.modals)-1]

	case ModalQuit:
		switch k {
		case "y", "Y":
			return m, tea.Quit
		case "n", "N", "esc", "q":
			m.modals = m.modals[:len(m.modals)-1]
		case "tab", "left", "right", "shift+tab":
			top.Focus ^= 1
		case "enter":
			if top.Focus == 1 {
				return m, tea.Quit
			}
			m.modals = m.modals[:len(m.modals)-1]
		}

	case ModalSearch:
		return m, m.handleSearchKey(top, msg)

	case ModalLogin:
		switch k {
		case "esc", "q", "n", "N":
			m.modals = m.modals[:len(m.modals)-1]
			m.status = "已取消 · 停留在" + m.page.Title()
		case "tab", "left", "right", "shift+tab":
			top.Focus ^= 1
		case "enter", "y", "Y":
			if top.Focus == 1 {
				m.modals = m.modals[:len(m.modals)-1]
				m.status = "已取消 · 停留在" + m.page.Title()
				break
			}
			m.modals = m.modals[:len(m.modals)-1]
			m.switchPage(PageAccount)
			m.focus = FocusContent
			m.status = "扫码登录未接入（账号页归后续代理）· F5 扫码"
		}
	}
	return m, nil
}

func (m *Model) handleSearchKey(top *Modal, msg tea.KeyPressMsg) tea.Cmd {
	k := msg.String()
	switch k {
	case "esc":
		m.modals = m.modals[:len(m.modals)-1]
		return nil
	case "tab":
		top.Focus = (top.Focus + 1) % 3
		return nil
	case "shift+tab":
		top.Focus = (top.Focus + 2) % 3
		return nil
	case "left":
		if top.Focus == 0 && top.Cursor > 0 {
			top.Cursor--
		}
		return nil
	case "right":
		if top.Focus == 0 && top.Cursor < len([]rune(top.Text)) {
			top.Cursor++
		}
		return nil
	case "home":
		top.Cursor = 0
		return nil
	case "end":
		top.Cursor = len([]rune(top.Text))
		return nil
	case "backspace":
		if top.Focus == 0 {
			runes := []rune(top.Text)
			if top.Cursor > 0 {
				runes = append(runes[:top.Cursor-1], runes[top.Cursor:]...)
				top.Text = string(runes)
				top.Cursor--
			}
		}
		return nil
	case "ctrl+u":
		top.Text, top.Cursor = "", 0
		return nil
	case "enter":
		if top.Focus == 2 {
			m.modals = m.modals[:len(m.modals)-1]
			return nil
		}
		return m.submitSearchModal()
	}

	// 输入框聚焦时，可打印字符（含数字、q、?）都属于输入，不触发全局键。
	if top.Focus != 0 {
		return nil
	}
	key := msg.Key()
	if key.Text == "" || key.Mod&(tea.ModCtrl|tea.ModAlt|tea.ModSuper) != 0 {
		return nil
	}
	runes := []rune(top.Text)
	ins := []rune(key.Text)
	next := make([]rune, 0, len(runes)+len(ins))
	next = append(next, runes[:top.Cursor]...)
	next = append(next, ins...)
	next = append(next, runes[top.Cursor:]...)
	top.Text = string(next)
	top.Cursor += len(ins)
	return nil
}

func (m Model) handleMouse(msg mouseActionMsg) (tea.Model, tea.Cmd) {
	// 模态打开时背景命中失效，只处理栈顶弹窗按钮与右键关闭。
	if len(m.modals) > 0 {
		if msg.button == tea.MouseLeft && msg.kind == hitModalButton {
			return m, m.activateTopModal(msg.index)
		}
		if msg.button == tea.MouseRight {
			m.modals = m.modals[:len(m.modals)-1]
		}
		return m, nil
	}

	// 沉浸页覆盖四区布局，只有右键退出走鼠标（§11）。
	if m.immersive {
		if msg.button == tea.MouseRight {
			m.immersive = false
			m.status = "已退出沉浸播放页"
			return m, m.ensureTick()
		}
		return m, nil
	}

	switch msg.button {
	case tea.MouseRight:
		if m.popBack() {
			m.status = "已返回" + m.page.Title()
			return m, nil
		}
		return m, nil

	case tea.MouseWheelUp, tea.MouseWheelDown:
		dir := 1
		if msg.button == tea.MouseWheelUp {
			dir = -1
		}
		switch msg.kind {
		case hitNavItem:
			m.navIdx += dir
			m.clampNav()
		case hitContentItem:
			m.moveContent(dir * 3)
		case hitPlayPause, hitProgress, hitVolume, hitHelp:
			m.adjustVolume(float64(dir) * 0.05)
		case hitRightPane:
			m.adjustVolume(float64(dir) * 0.05)
		}
		return m, nil
	}

	if msg.button != tea.MouseLeft {
		return m, nil
	}

	switch msg.kind {
	case hitNavItem:
		m.switchPage(Page(msg.index + 1))
		m.focus = FocusNavigation
		m.setPageStatus()
	case hitContentItem:
		m.focus = FocusContent
		if m.listPage() {
			st := m.contentState()
			st.sel = msg.index
			m.setContentState(st)
			m.clampContent(m.contentInnerHeight())
			if m.isDoubleClick(msg.x, msg.y, msg.now) {
				switch m.page {
				case PageDaily:
					return m, m.playSelected()
				case PageSearch:
					if m.search.kind == searchKindSongs {
						return m, m.playSelected()
					}
					m.status = "歌单详情归下一代理 · 本波只展示歌单结果"
					return m, nil
				}
				m.openDetail()
			}
		}
	case hitRightPane:
		if m.isDoubleClick(msg.x, msg.y, msg.now) {
			m.immersive = true
			m.status = "沉浸播放页（壳层）· i / Esc / q 退出"
			return m, m.ensureTick()
		}
	case hitPlayPause:
		return m, m.togglePlay()
	case hitProgress:
		if msg.w > 1 {
			frac := float64(msg.x-msg.x0) / float64(msg.w-1)
			if frac < 0 {
				frac = 0
			}
			if frac > 1 {
				frac = 1
			}
			st := playerState(m.playback)
			m.seekTo(time.Duration(frac * float64(st.Duration)))
		}
	case hitVolume:
		if msg.w > 0 {
			frac := float64(msg.x-msg.x0) / float64(msg.w)
			if frac < 0 {
				frac = 0
			}
			if frac > 1 {
				frac = 1
			}
			m.setVolume(frac)
		}
	case hitHelp:
		m.pushModal(newHelpModal())
	}
	return m, nil
}

// isDoubleClick 报告本次点击是否与上一次同坐标且间隔 ≤420ms。
func (m *Model) isDoubleClick(x, y int, now time.Time) bool {
	double := x == m.lastClickX && y == m.lastClickY &&
		!m.lastClickAt.IsZero() && now.Sub(m.lastClickAt) <= 420*time.Millisecond
	m.lastClickX, m.lastClickY, m.lastClickAt = x, y, now
	return double
}

func (m *Model) moveContent(delta int) {
	if !m.listPage() {
		return
	}
	st := m.contentState()
	st.sel += delta
	m.setContentState(st)
	m.clampContent(m.contentInnerHeight())
}

func (m *Model) openDetail() {
	if m.detail {
		return
	}
	if !m.listPage() {
		m.status = "当前页没有可打开的列表项 · 按 ? 查看键位"
		return
	}
	m.pushBack()
	st := m.contentState()
	m.detail = true
	m.focus = FocusContent
	m.status = fmt.Sprintf("已打开「%s」第 %d 项详情壳 · Backspace / Esc / q 返回", m.page.Title(), st.sel+1)
}

func (m *Model) togglePlay() tea.Cmd {
	if m.playback == nil {
		m.status = "未装配播放器 · 按 1–8 切页"
		return nil
	}
	if m.playback.State().Status == player.StatusPlaying {
		_ = m.playback.Pause()
		m.status = "已暂停 · Space 继续"
	} else {
		_ = m.playback.Play()
		m.status = "开始播放（假数据）· Space 暂停"
	}
	return m.ensureTick()
}

func (m *Model) seek(d time.Duration) {
	if m.playback == nil {
		return
	}
	st := m.playback.State()
	pos := st.Position + d
	m.playback.Seek(pos)
	m.status = "跳转到 " + fmtTime(pos)
}

func (m *Model) seekTo(pos time.Duration) {
	if m.playback == nil {
		return
	}
	_ = m.playback.Seek(pos)
	m.status = "跳转到 " + fmtTime(pos)
}

func (m *Model) setVolume(v float64) {
	if m.playback == nil {
		return
	}
	if v < 0 {
		v = 0
	}
	if v > 1 {
		v = 1
	}
	m.playback.SetVolume(v)
	m.status = fmt.Sprintf("音量 %.0f%%", v*100)
}

func (m *Model) adjustVolume(delta float64) {
	if m.playback == nil {
		return
	}
	m.setVolume(m.playback.State().Volume + delta)
}

var imageProtocols = []string{"自动", "Kitty", "iTerm2", "Sixel", "半块", "关闭"}

func (m *Model) cycleImageProtocol() {
	if m.imageProtocol == "" {
		m.imageProtocol = "自动"
	}
	idx := 0
	for i, p := range imageProtocols {
		if p == m.imageProtocol {
			idx = i
			break
		}
	}
	m.imageProtocol = imageProtocols[(idx+1)%len(imageProtocols)]
	m.status = "图片协议偏好：" + m.imageProtocol + "（下次启动生效）"
}

// submitSearchModal 从栈顶搜索弹窗提交；空关键词留在弹窗内。
func (m *Model) submitSearchModal() tea.Cmd {
	if len(m.modals) == 0 {
		return nil
	}
	top := m.modals[len(m.modals)-1]
	q := strings.TrimSpace(top.Text)
	if q == "" {
		m.status = "请输入搜索关键词"
		return nil
	}
	m.searchQuery = q
	m.modals = m.modals[:len(m.modals)-1]
	m.switchPage(PageSearch)
	m.focus = FocusContent
	return m.submitSearch()
}

// activateTopModal 处理弹窗按钮（键盘 Enter 与鼠标左键共用同一套结果）。
// button：0 左按钮，1 右按钮。
func (m *Model) activateTopModal(button int) tea.Cmd {
	if len(m.modals) == 0 {
		return nil
	}
	mod := m.modals[len(m.modals)-1]
	switch mod.Kind {
	case ModalQuit:
		m.modals = m.modals[:len(m.modals)-1]
		if button == 1 {
			return tea.Quit
		}
		m.status = "已取消退出"
	case ModalSearch:
		if button == 1 {
			m.modals = m.modals[:len(m.modals)-1]
			return nil
		}
		return m.submitSearchModal()
	case ModalLogin:
		m.modals = m.modals[:len(m.modals)-1]
		if button == 0 {
			m.switchPage(PageAccount)
			m.focus = FocusContent
			m.status = "扫码登录未接入（账号页归后续代理）· F5 扫码"
		} else {
			m.status = "已取消 · 停留在" + m.page.Title()
		}
	}
	return nil
}

func newQuitModal() Modal {
	// 破坏性操作默认焦点在「取消」（docs/ui-ux.md §7.6）。
	return Modal{Kind: ModalQuit, Title: "退出 kgo-tui", Focus: 0}
}

func newHelpModal() Modal {
	return Modal{Kind: ModalHelp, Title: "快捷键"}
}

func newSearchModal() Modal {
	return Modal{Kind: ModalSearch, Title: "搜索"}
}

// newLoginModal 是未登录点播/收藏时的引导；取消后停在原页面并保留选中项。
func newLoginModal(text string) Modal {
	return Modal{Kind: ModalLogin, Title: "需要登录", Text: text, Focus: 0}
}

func (m *Model) pushModal(mod Modal) {
	m.modals = append(m.modals, mod)
}

func (m *Model) clampNav() {
	if m.navIdx < 0 {
		m.navIdx = 0
	}
	if m.navIdx > 7 {
		m.navIdx = 7
	}
	if !m.layout.NavVisible {
		m.focus = FocusContent
	}
}
