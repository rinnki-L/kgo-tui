package tui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/rinnki-L/kgo-tui/internal/player"
)

// View 返回 tea.View；AltScreen、MouseMode、WindowTitle 都作为 View 字段，
// 每帧在这里设置。
func (m Model) View() tea.View {
	var content string
	switch {
	case m.width <= 0 || m.height <= 0:
		content = "kgo-tui 正在获取终端尺寸…"
	case m.immersive:
		content = m.renderImmersive()
	default:
		content = m.renderLayout()
	}

	v := tea.NewView(content)
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	v.WindowTitle = "kgo-tui"
	return v
}

func (m Model) renderLayout() string {
	l := m.layout
	if l.ContentWidth <= 0 {
		return ""
	}
	if l.TopHeight <= 0 {
		return m.renderBottom()
	}

	panels := make([]string, 0, 3)
	if l.NavVisible {
		panels = append(panels, m.renderNav(l.TopHeight))
	}
	panels = append(panels, m.renderContent(l.TopHeight))
	if l.RightVisible {
		panels = append(panels, m.renderRight(l.TopHeight))
	}
	top := lipgloss.JoinHorizontal(lipgloss.Top, panels...)
	return lipgloss.JoinVertical(lipgloss.Top, top, m.renderBottom())
}

func (m Model) renderNav(h int) string {
	innerW := NavWidth - 2
	innerH := max(0, h-2)
	rows := make([]string, 0, innerH)

	for i := 0; i < 8 && len(rows) < innerH; i++ {
		p := Page(i + 1)
		marker := " "
		if i == m.navIdx {
			marker = "▸"
		}
		row := fmt.Sprintf("%s %d %s", marker, i+1, p.Title())
		row = padRight(row, innerW)
		if i == m.navIdx {
			row = m.styles.Selection.Render(row)
		} else {
			row = m.styles.Muted.Render(row)
		}
		rows = append(rows, row)
	}

	// 登录状态固定在导航底部。
	login := m.styles.Warning.Render("○ 未登录")
	for len(rows) < innerH-1 {
		rows = append(rows, strings.Repeat(" ", innerW))
	}
	if len(rows) < innerH {
		rows = append(rows, padRight(login, innerW))
	}
	return m.panel(NavWidth, h, "导航", m.focus == FocusNavigation, strings.Join(rows, "\n"))
}

func (m Model) renderContent(h int) string {
	w := m.layout.ContentWidth
	innerW := max(0, w-2)
	innerH := max(0, h-2)

	var body string
	if mod, ok := m.topModal(); ok {
		boxW := clampInt(w-6, 24, 68)
		box := m.renderModal(mod, boxW)
		body = fitLines(strings.Split(box, "\n"), innerW, innerH)
	} else {
		body = fitLines(m.pageLines(), innerW, innerH)
	}
	return m.panel(w, h, m.page.Title(), m.focus == FocusContent, body)
}

func (m Model) pageLines() []string {
	switch {
	case m.page.Phase2():
		return []string{
			m.page.Title() + " 未开放",
			"这是 phase 2 目标页，v1 不提供半成品交互",
			"按 1–8 切页 · ? 帮助",
		}
	case m.page == PageAccount:
		return []string{
			"未登录",
			"F5 扫码登录（协议接入前为骨架）",
			"按 1–8 切页 · ? 帮助",
		}
	default:
		return []string{
			"「" + m.page.Title() + "」骨架",
			"页面业务尚未实现",
			"按 1–8 切页 · ? 帮助",
		}
	}
}

func (m Model) renderRight(h int) string {
	w := m.layout.RightWidth
	innerW := max(0, w-2)
	innerH := max(0, h-2)

	st := player.PlayerState{}
	if m.playback != nil {
		st = m.playback.State()
	}

	state := "未在播放"
	hint := "按 Space 开始假播放"
	if st.Status == player.StatusPlaying {
		state = "正在播放（假数据）"
		hint = "按 Space 暂停"
	}

	lines := []string{
		"",
		"   ┌────────┐",
		"   │ 封面占位 │",
		"   └────────┘",
		"",
		m.styles.Bold.Render(state),
		m.styles.Muted.Render(hint),
		"",
		m.styles.Faint.Render(strings.Repeat("─", max(0, innerW-2))),
		"",
		m.styles.Muted.Render("歌词"),
		m.styles.Faint.Render("暂无歌词"),
	}
	return m.panel(w, h, "正在播放", false, fitLines(lines, innerW, innerH))
}

func (m Model) renderBottom() string {
	l := m.layout
	w := l.Width
	h := l.BottomHeight
	if w <= 0 || h <= 0 {
		return ""
	}
	innerW := max(0, w-2)
	body := m.bottomLines(innerW)
	return m.panel(w, h, "", false, strings.Join(body, "\n"))
}

func (m Model) bottomLines(innerW int) []string {
	st := player.PlayerState{Duration: 3*time.Minute + 45*time.Second, Volume: 0.6}
	if m.playback != nil {
		st = m.playback.State()
	}
	icon := "⏹"
	switch st.Status {
	case player.StatusPlaying:
		icon = "▶"
	case player.StatusPaused:
		icon = "⏸"
	case player.StatusLoading, player.StatusStalled:
		icon = "◌"
	}
	name := "未在播放"
	if st.Status != player.StatusIdle {
		name = "当前曲目（假数据）"
	}
	left := " " + icon + " " + name
	pos := fmtTime(st.Position)
	dur := fmtTime(st.Duration)

	line1 := left
	if innerW >= 50 {
		barW := innerW - lipgloss.Width(line1) - lipgloss.Width(pos) - lipgloss.Width(dur) - 4
		if barW >= 12 {
			line1 += " " + pos + " " + progressBar(barW, st.Position, st.Duration) + " " + dur
		} else {
			line1 += " " + pos + " / " + dur
		}
	} else {
		line1 += " " + pos + " / " + dur
	}
	if innerW >= 70 {
		info := fmt.Sprintf("   音量 %.0f%%   %s", st.Volume*100, "320K")
		if lipgloss.Width(line1)+lipgloss.Width(info) <= innerW {
			line1 += info
		}
	}
	line1 = padRight(line1, innerW)

	right := "图片: 自动  ? 帮助"
	left2 := st.Status.String() + " · " + m.status
	gap := innerW - lipgloss.Width(left2) - lipgloss.Width(right) - 2
	if gap < 1 {
		avail := innerW - lipgloss.Width(right) - 3
		if avail < 1 {
			avail = 1
		}
		left2 = truncateText(left2, avail)
		gap = innerW - lipgloss.Width(left2) - lipgloss.Width(right) - 2
		if gap < 0 {
			gap = 0
		}
	}
	line2 := " " + left2 + strings.Repeat(" ", gap) + right + " "
	line2 = padRight(line2, innerW)
	line2 = m.styles.Muted.Render(line2)

	return []string{line1, line2}
}

func (m Model) renderModal(mod Modal, w int) string {
	var title string
	var lines []string
	switch mod.Kind {
	case ModalQuit:
		title = "退出确认"
		lines = []string{
			"确定退出 kgo-tui？",
			"y / Enter 退出    n / Esc 取消",
		}
	default:
		title = "快捷键"
		lines = []string{
			"1–8 切页    Tab 切换焦点",
			"↑/↓ j/k 导航    i 沉浸页",
			"Space 播放/暂停    q 退出",
		}
	}
	body := fitLines(lines, max(0, w-2), 3)
	return m.panel(w, 5, title, true, body)
}

func (m Model) renderImmersive() string {
	w, h := m.width, m.height
	if w <= 0 || h <= 0 {
		return ""
	}
	st := player.PlayerState{}
	if m.playback != nil {
		st = m.playback.State()
	}
	barW := clampInt(w/2, 12, 40)
	lines := []string{
		m.styles.AccentBold.Render("沉浸播放页"),
		m.styles.Bold.Render("当前曲目（假数据）"),
		m.styles.Muted.Render("示例歌手 · 示例专辑"),
		"",
		"",
		"♪ 暂无歌词（骨架）",
		"",
		"",
		fmtTime(st.Position) + " " + progressBar(barW, st.Position, st.Duration) + " " + fmtTime(st.Duration),
		m.styles.Faint.Render("频谱：假实现全零，无声卡可跑通"),
		"",
		m.styles.Muted.Render("i / Esc / q 退出    Space 播放/暂停    ? 帮助"),
	}
	return fitLines(lines, w, h)
}

// ---- 渲染工具 ----

func (m Model) topModal() (Modal, bool) {
	if len(m.modals) == 0 {
		return Modal{}, false
	}
	return m.modals[len(m.modals)-1], true
}

// panel 画出固定宽高的圆角面板，标题嵌在顶边框。
func (m Model) panel(w, h int, title string, focused bool, body string) string {
	if w <= 0 || h <= 0 {
		return ""
	}
	border := m.styles.Border
	titleStyle := m.styles.Text
	if focused {
		border = m.styles.FocusBorder
		titleStyle = m.styles.AccentBold
	}
	if w < 2 || h < 2 {
		return padRight(body, w)
	}
	innerW := w - 2
	innerH := h - 2

	lines := make([]string, 0, h)
	lines = append(lines, m.topBorder(border, titleStyle, innerW, title))
	bodyLines := strings.Split(body, "\n")
	for i := 0; i < innerH; i++ {
		var line string
		if i < len(bodyLines) {
			line = padRight(bodyLines[i], innerW)
		} else {
			line = strings.Repeat(" ", innerW)
		}
		lines = append(lines, border.Render("│")+line+border.Render("│"))
	}
	lines = append(lines, border.Render("╰")+border.Render(strings.Repeat("─", innerW))+border.Render("╯"))
	return strings.Join(lines, "\n")
}

func (m Model) topBorder(border, titleStyle lipgloss.Style, innerW int, title string) string {
	tw := lipgloss.Width(title)
	if title == "" || innerW < tw+3 || innerW < 4 {
		return border.Render("╭") + border.Render(strings.Repeat("─", innerW)) + border.Render("╮")
	}
	if tw > innerW-3 {
		title = ansi.Truncate(title, innerW-3, "…")
		tw = lipgloss.Width(title)
	}
	fill := innerW - 3 - tw
	if fill < 0 {
		fill = 0
	}
	return border.Render("╭") + border.Render("─") + " " + titleStyle.Render(title) + " " +
		border.Render(strings.Repeat("─", fill)) + border.Render("╮")
}

func progressBar(width int, pos, dur time.Duration) string {
	if width <= 0 {
		return ""
	}
	if width < 3 {
		return strings.Repeat("─", width)
	}
	frac := 0.0
	if dur > 0 {
		frac = float64(pos) / float64(dur)
	}
	if frac < 0 {
		frac = 0
	}
	if frac > 1 {
		frac = 1
	}
	head := int(frac * float64(width-1))
	filled := head
	rest := width - head - 1
	return strings.Repeat("━", filled) + "●" + strings.Repeat("─", rest)
}

func fmtTime(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	total := int(d / time.Second)
	return fmt.Sprintf("%02d:%02d", total/60, total%60)
}

func padRight(s string, width int) string {
	if width <= 0 {
		return ""
	}
	sw := lipgloss.Width(s)
	if sw > width {
		return ansi.Truncate(s, width, "…")
	}
	return s + strings.Repeat(" ", width-sw)
}

func truncateText(s string, width int) string {
	if width <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= width {
		return s
	}
	return ansi.Truncate(s, width, "…")
}

// fitLines 把若干行放进固定宽高区域：水平、垂直居中，返回恰好 h 行、每行 w 列的文本。
func fitLines(lines []string, w, h int) string {
	if w <= 0 || h <= 0 {
		return ""
	}
	out := make([]string, 0, h)
	top := (h - len(lines)) / 2
	if top < 0 {
		top = 0
	}
	for i := 0; i < top; i++ {
		out = append(out, strings.Repeat(" ", w))
	}
	for _, line := range lines {
		if len(out) >= h {
			break
		}
		out = append(out, centerText(line, w))
	}
	for len(out) < h {
		out = append(out, strings.Repeat(" ", w))
	}
	return strings.Join(out, "\n")
}

func centerText(s string, w int) string {
	sw := lipgloss.Width(s)
	if sw >= w {
		return truncateText(s, w)
	}
	left := (w - sw) / 2
	return strings.Repeat(" ", left) + s + strings.Repeat(" ", w-sw-left)
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
