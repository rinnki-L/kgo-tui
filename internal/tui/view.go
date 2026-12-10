package tui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
	"github.com/rinnki-L/kgo-tui/internal/player"
)

// View 返回 tea.View；AltScreen、MouseMode、WindowTitle 都作为 View 字段，
// 每帧在这里设置。命中区基于本帧布局生成，鼠标到达时由 OnMouse 查表。
func (m Model) View() tea.View {
	var content string
	switch {
	case m.width <= 0 || m.height <= 0:
		content = "kgo-tui 正在获取终端尺寸…"
	case m.immersive:
		content = m.renderImmersiveScene()
	default:
		content = m.renderLayout()
	}

	v := tea.NewView(content)
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	v.WindowTitle = "kgo-tui"
	v.Images = m.viewImages()

	if mod, ok := m.topModal(); ok {
		if m.width > 0 && m.height > 0 {
			v.SetContent(m.overlayModal(content, mod))
		}
	}

	// 背景命中表每帧重建；右键即使没有命中区也要交给 Update 做分层返回。
	if m.width > 0 && m.height > 0 {
		v.OnMouse = m.onMouse(m.hitRegions())
	}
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
	body := lipgloss.JoinVertical(lipgloss.Top, top, m.renderBottom())
	return fitScreen(body, l.Width, l.Height)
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
	loginLabel, loginStyle := "○ 未登录", m.styles.Warning
	if m.auth == authLoggedIn {
		loginLabel, loginStyle = "● 已登录", m.styles.Playing
	}
	login := loginStyle.Render(loginLabel)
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

	title := m.page.Title()
	switch m.page {
	case PageDaily:
		if n := len(m.daily.songs); n > 0 {
			title += fmt.Sprintf(" · 共 %d 首", n)
		}
	case PageSearch:
		switch m.search.kind {
		case searchKindSongs:
			title += " · 歌曲"
			if n := len(m.search.songs); n > 0 || m.search.songsTotal > 0 {
				title += " · " + m.searchSongCountLabel()
			}
		case searchKindPlaylists:
			title += " · 歌单"
			if n := len(m.search.playlists); n > 0 {
				title += " · " + m.searchPlaylistCountLabel()
			}
		case searchKindAlbums:
			title += " · 专辑"
			if n := len(m.search.albums); n > 0 {
				title += " · " + m.searchAlbumCountLabel()
			}
		case searchKindArtists:
			title += " · 歌手"
			if n := len(m.search.artists); n > 0 {
				title += " · " + m.searchArtistCountLabel()
			}
		}
	case PageAccount:
		if m.historyOpen {
			title = "账号与登录 · 播放历史"
			if n := len(m.history.songs); n > 0 {
				title += fmt.Sprintf(" · 最近 %d 首", n)
			}
			if m.historyErr != nil {
				title += " · 文件不可用"
			}
		}
	case PagePlaylists:
		if m.detail {
			title = m.detailState.playlist.Name
			if n := m.detailCount(); n > 0 || !m.detailState.loading {
				title += fmt.Sprintf(" · 共 %d 首", n)
			}
		} else if n := len(m.playlists); n > 0 {
			title += fmt.Sprintf(" · 共 %d 个", n)
		}
	case PageQueue:
		if n := m.listCount(); n > 0 {
			title += fmt.Sprintf(" · 共 %d 首", n)
		}
	case PageExplore:
		switch m.sub {
		case subNone:
			title += " · " + m.explore.section.title()
			if m.explore.section == explorePlaylists && len(m.explore.tags) > 0 && m.explore.tagSel < len(m.explore.tags) {
				title += " · " + m.explore.tags[m.explore.tagSel].Name
			}
		case subPlaylist:
			title = m.detailState.playlist.Name
			if n := m.detailCount(); n > 0 || !m.detailState.loading {
				title += fmt.Sprintf(" · 共 %d 首", n)
			}
		case subChart:
			title = fallback(m.chartDetail.chart.Name, "榜单")
			n := len(m.chartDetail.songs)
			if m.chartDetail.chart.SongCount > n {
				n = m.chartDetail.chart.SongCount
			}
			if n > 0 || !m.chartDetail.loading {
				title += fmt.Sprintf(" · 共 %d 首", n)
			}
		case subArtist:
			title = fallback(m.artistPage.artist.Name, "歌手")
			if m.artistPage.tab == 1 {
				title += fmt.Sprintf(" · 专辑 %d", len(m.artistPage.albums))
			} else {
				title += fmt.Sprintf(" · 单曲 %d", len(m.artistPage.songs))
			}
		case subAlbum:
			title = fallback(m.albumPage.album.Name, "专辑")
			if n := len(m.albumPage.songs); n > 0 || !m.albumPage.loading {
				title += fmt.Sprintf(" · 共 %d 首", n)
			}
		}
	case PageFM:
		title += " · 频道 " + fmModeLabel(m.fm.mode)
	}

	lines := m.contentLines(innerW, innerH)
	center := !m.listPage() && m.page != PageSettings
	body := placeLines(lines, innerW, innerH, center)
	return m.panel(w, h, title, m.focus == FocusContent, body)
}

func (m Model) contentLines(innerW, innerH int) []string {
	switch {
	case m.page == PageExplore && m.sub == subPlaylist && !m.listPage():
		return m.playlistDetailStateLines()
	case m.page == PageExplore && m.sub != subNone && !m.listPage():
		return m.secondaryStateLines()
	case m.page == PageExplore && m.sub != subNone:
		return m.pageTableLines(innerW, innerH)
	case m.page == PageExplore:
		return m.exploreLines(innerW, innerH)
	case m.page == PagePlaylists && m.detail && !m.listPage():
		return m.playlistDetailStateLines()
	case m.page == PageAccount && m.historyOpen && !m.listPage():
		return m.historyStateLines()
	case m.listPage():
		return m.pageTableLines(innerW, innerH)
	case m.page == PageDaily:
		return m.dailyStateLines()
	case m.page == PageSearch:
		return m.searchStateLines()
	case m.page == PagePlaylists:
		return m.playlistsStateLines()
	case m.page == PageQueue:
		return m.queueStateLines()
	case m.page == PageSettings:
		return m.settingsLines(innerW, innerH)
	case m.page == PageAccount:
		return m.accountLines(innerW, innerH)
	case m.page == PageFM:
		return m.fmContentLines(innerW, innerH)
	case m.page.Phase2():
		return []string{
			m.page.Title() + " 未开放",
			"这是 phase 2 目标页，v1 不提供半成品交互",
			"按 1–8 切页 · ? 帮助",
		}
	}
	return nil
}

func (m Model) renderRight(h int) string {
	w := m.layout.RightWidth
	innerW := max(0, w-2)
	innerH := max(0, h-2)

	st := playerState(m.playback)
	song := m.nowSong

	state := "未在播放"
	hint := "在列表按 Enter 播放"
	switch st.Status {
	case player.StatusPlaying:
		state = "正在播放"
		hint = "Space 暂停 · i 沉浸页"
	case player.StatusPaused:
		state = "已暂停"
		hint = "Space 继续 · i 沉浸页"
	case player.StatusLoading:
		state = "正在加载"
		hint = "取地址/缓冲中…"
	case player.StatusStalled:
		state = "缓冲中"
		hint = "网络不足，等待恢复"
	case player.StatusError:
		state = "播放失败"
		hint = "Enter 重试 · n 下一首"
	}

	title := "未在播放"
	if song.Title != "" {
		title = song.Title
	}
	artist := "—"
	if len(song.Artists) > 0 {
		artist = artistLine(song)
	}
	album := ""
	if song.Album != "" {
		album = song.Album
	}

	cache := ""
	if st.Status != player.StatusIdle && st.Duration > 0 {
		cache = fmt.Sprintf("缓冲 %d%%", int(float64(st.Buffered)/float64(st.Duration)*100))
	}
	if cache == "" && st.Status == player.StatusIdle {
		cache = "选择歌曲后显示歌手/专辑与歌词"
	}

	lines := []string{
		"",
	}
	lines = append(lines, m.coverPlaceholder(rightCoverW, rightCoverH)...)
	if m.cover.err != nil {
		lines = append(lines, m.styles.Error.Render(fit("封面加载失败 · i 后按 r 重试", innerW)))
	} else if m.cover.loading {
		lines = append(lines, m.styles.Faint.Render(fit("封面加载中…", innerW)))
	}
	lines = append(lines,
		"",
		m.styles.Bold.Render(fit(title, max(1, innerW-2))),
		m.styles.Muted.Render(fit(artist, max(1, innerW-2))),
		m.styles.Faint.Render(fit(album, max(1, innerW-2))),
		"",
	)
	if song.Title != "" {
		if m.likedFor(song) {
			lines = append(lines, m.styles.Warning.Render(fit("♥ 已收藏", innerW)))
		} else {
			lines = append(lines, m.styles.Faint.Render(fit("♡ 未收藏", innerW)))
		}
		lines = append(lines, "")
	}
	lines = append(lines,
		m.styles.Playing.Render(fit(state, innerW)),
		m.styles.Muted.Render(fit(hint, innerW)),
		m.styles.Faint.Render(fit(cache, innerW)),
		"",
		m.styles.Faint.Render(strings.Repeat("─", max(0, innerW-2))),
		"",
		m.styles.Muted.Render("歌词 · "+m.lyricModeName()),
	)

	if lyricLines := m.lyricLoadingLines(innerW, 2); lyricLines != nil {
		lines = append(lines, lyricLines...)
	} else if line, _, ok := m.currentLyricLine(st.Position); ok {
		lines = append(lines, fit(m.renderLyricLine(line, st.Position, true), innerW))
		if line.Translation != "" && m.lyric.mode == lyricCombined {
			lines = append(lines, m.styles.Faint.Render(fit(line.Translation, innerW)))
		}
	} else {
		lines = append(lines, m.styles.Faint.Render(fit("暂无歌词", innerW)))
	}

	if bar := drawSpectrum(innerW, spectrumValues(m.playback)); bar != "" {
		lines = append(lines, "", m.styles.Accent.Render(fit(bar, innerW)))
	}
	lines = append(lines, "", m.styles.Faint.Render("双击右侧栏 / i 进入沉浸页"))
	return m.panel(w, h, "正在播放", false, placeLines(lines, innerW, innerH, false))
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
	st := playerState(m.playback)
	line1, _ := m.bottomLine1(innerW, st)

	right := "图片: " + m.imageDisplay() + " (p)  ? 帮助"
	left2 := st.Status.String() + " · " + m.status
	if st.Status == player.StatusIdle {
		left2 = "未在播放 · 列表按 Enter 播放 · " + m.status
	} else if st.Buffered > 0 && st.Duration > 0 && st.Buffered < st.Duration {
		left2 = st.Status.String() + fmt.Sprintf(" · 缓冲 %d%%", int(float64(st.Buffered)/float64(st.Duration)*100)) +
			" · " + m.status
	}
	// 一次性启动提示放在状态栏最前，页面状态保留在后；窄屏由下方统一截断。
	if m.startupNotice != "" {
		left2 = "⚠ " + m.startupNotice + " · " + left2
	}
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

// bottomGeom 是播放栏第 1 行的可点击几何，渲染与命中共用。
type bottomGeom struct {
	barX, barW int
	hasBar     bool
	volX, volW int
	hasVol     bool
}

func (m Model) bottomGeom(innerW int, st player.PlayerState) bottomGeom {
	_, g := m.bottomLine1(innerW, st)
	return g
}

func (m Model) bottomLine1(innerW int, st player.PlayerState) (string, bottomGeom) {
	var g bottomGeom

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
	if m.nowSong.Title != "" {
		name = m.nowSong.Title
		if a := artistLine(m.nowSong); a != "" {
			name += " — " + a
		}
		name += " " + m.likeMark(m.nowSong)
	}
	left := " " + icon + " " + name
	pos := fmtTime(st.Position)
	dur := fmtTime(st.Duration)

	volLabel := fmt.Sprintf("音量 %d%%", m.volume)
	volInfo := "    " + volLabel + "   " + qualityLabel(m.quality)
	showVolInfo := innerW >= 70
	volReserve := 0
	if showVolInfo {
		volReserve = lipgloss.Width(volInfo)
	}

	line := left
	maxLeft := innerW
	if showVolInfo {
		maxLeft = innerW - volReserve
	}
	// 歌名优先，空间不足时截歌名与歌手。
	if lipgloss.Width(line) > maxLeft-1 {
		line = truncateText(line, max(1, maxLeft-1))
	}
	if innerW >= 50 {
		barW := innerW - lipgloss.Width(line) - lipgloss.Width(pos) - lipgloss.Width(dur) - 4 - volReserve
		if barW >= 12 {
			bar := progressBar(barW, st.Position, st.Duration)
			g.hasBar = true
			g.barX = lipgloss.Width(line) + 1 + lipgloss.Width(pos) + 1
			g.barW = barW
			line += " " + pos + " " + bar + " " + dur
		} else {
			line += " " + pos + " / " + dur
		}
	} else {
		line += " " + pos + " / " + dur
	}
	if showVolInfo && lipgloss.Width(line)+volReserve <= innerW {
		g.hasVol = true
		g.volX = lipgloss.Width(line) + 4
		g.volW = lipgloss.Width(volLabel)
		line += volInfo
	}
	return padRight(line, innerW), g
}

func (m Model) imageDisplay() string {
	if m.imageProtocol == "" {
		return "自动"
	}
	return m.imageProtocol
}

// modalButtonLabels 返回弹窗左右按钮文案与是否存在按钮行。
func modalButtonLabels(mod Modal) ([2]string, bool) {
	switch mod.Kind {
	case ModalQuit:
		return [2]string{"取消", "退出"}, true
	case ModalSearch:
		return [2]string{"搜索", "取消"}, true
	case ModalLogin:
		return [2]string{"去登录", "取消"}, true
	case ModalLogout:
		return [2]string{"取消", "退出登录"}, true
	case ModalDeleteSong:
		return [2]string{"取消", "删除"}, true
	case ModalClearHistory:
		return [2]string{"取消", "清空"}, true
	case ModalPlaylistPick:
		return [2]string{"加入", "取消"}, true
	case ModalDeleteAccount:
		return [2]string{"取消", "删除"}, true
	}
	return [2]string{}, false
}

// modalButtonRow 是按钮行在弹窗内部的行号（从顶边框下一行起）。
func (m Model) modalButtonRow(mod Modal) int {
	if mod.Kind == ModalSearch {
		return 3 + m.searchModalAuxCount(mod)
	}
	switch mod.Kind {
	case ModalQuit, ModalLogin, ModalClearHistory:
		return 2
	case ModalLogout, ModalDeleteSong, ModalPlaylistPick:
		return 3
	case ModalDeleteAccount:
		return 3
	}
	return 2
}

// modalLineCount 与 renderModalBox 的行数一致，供居中与按钮命中共享。
func (m Model) modalLineCount(mod Modal) int {
	if mod.Kind == ModalSearch {
		return 5 + m.searchModalAuxCount(mod)
	}
	switch mod.Kind {
	case ModalQuit:
		return 3
	case ModalLogin:
		return 4
	case ModalClearHistory:
		return 3
	case ModalSMS:
		return 8
	case ModalDeleteAccount:
		return 5
	}
	return 5
}

// searchModalAuxCount 是搜索窗中热搜/建议占用的行数。高度不足时截断，
// 保证弹窗不超出终端（基础 5 行 + 上下边框）。
func (m Model) searchModalAuxCount(mod Modal) int {
	maxAux := m.height - 7
	if maxAux < 0 {
		maxAux = 0
	}
	if strings.TrimSpace(mod.Text) == "" {
		if m.hot.loading {
			return min(1, maxAux)
		}
		if words := m.hotWords(); len(words) > 0 {
			return min(1+min(6, len(words)), maxAux)
		}
		return 0
	}
	if len(mod.Hints) > 0 {
		return min(min(6, len(mod.Hints)), maxAux)
	}
	return 0
}

// modalRect 与 overlayModal 使用同一套居中几何，供鼠标命中查表。
func (m Model) modalRect(mod Modal) (x, y, w, h int) {
	w = min(72, m.width-8)
	if w < 24 {
		w = min(24, m.width-2)
	}
	if w < 8 {
		w = max(4, m.width-2)
	}
	lines := m.modalLineCount(mod)
	h = lines + 2
	x = max(0, (m.width-w)/2)
	y = max(0, (m.height-h)/2)
	return x, y, w, h
}

// overlayModal 把弹窗壳居中覆盖在底图上；底图已含边框与样式。
func (m Model) overlayModal(base string, mod Modal) string {
	x, y, _, _ := m.modalRect(mod)
	boxW := min(72, m.width-8)
	if boxW < 24 {
		boxW = min(24, m.width-2)
	}
	if boxW < 8 {
		boxW = max(4, m.width-2)
	}
	box := m.renderModalBox(mod, boxW)
	boxW = lipgloss.Width(box)
	boxH := lipgloss.Height(box)
	if boxW <= 0 || boxH <= 0 {
		return base
	}
	x = max(0, (m.width-boxW)/2)
	y = max(0, (m.height-boxH)/2)

	comp := lipgloss.NewCompositor(
		lipgloss.NewLayer(base),
		lipgloss.NewLayer(box).X(x).Y(y).Z(1),
	)
	return comp.Render()
}

func (m Model) renderModalBox(mod Modal, w int) string {
	innerW := max(1, w-2)
	bg := lipgloss.NewStyle().Background(m.theme.Panel)
	textBG := bg.Foreground(m.theme.Text)
	accentBG := bg.Foreground(m.theme.Accent).Bold(true)
	borderBG := bg.Foreground(m.theme.Border)
	selBG := lipgloss.NewStyle().Background(m.theme.Selection).Foreground(m.theme.Text).Bold(true)

	pad := func(s string, style lipgloss.Style) string {
		return style.Render(padRight(s, innerW))
	}
	button := func(label string, focused bool) string {
		if focused {
			return selBG.Render("▸ " + label)
		}
		return bg.Render("  " + label)
	}
	buttonRow := func(left, right string, focusLeft bool) string {
		l := button(left, focusLeft)
		r := button(right, !focusLeft)
		return pad(l+"   "+r, bg)
	}

	var title string
	var lines []string
	switch mod.Kind {
	case ModalQuit:
		title = "退出确认"
		lines = []string{
			pad("确定退出 kgo-tui？", textBG),
			pad("", bg),
			buttonRow("取消", "退出", mod.Focus == 0),
		}
	case ModalSearch:
		title = "搜索"
		lines = []string{
			pad("搜索关键词", accentBG),
			m.searchInputLine(mod, innerW),
		}
		lines = append(lines, m.searchModalAuxLines(mod, innerW, bg, textBG, accentBG, selBG)...)
		lines = append(lines,
			pad("", bg),
			buttonRow("搜索", "取消", mod.Focus == 1),
			pad("Enter 提交 · Esc 关闭 · Tab 切换 · ↑/↓ 选热搜/建议", m.stylesForBG(bg)),
		)
	case ModalLogin:
		title = "需要登录"
		lines = []string{
			pad(mod.Text, textBG),
			pad("", bg),
			buttonRow("去登录", "取消", mod.Focus == 0),
			pad("F5 扫码 · Esc 取消并留在当前页", m.stylesForBG(bg)),
		}
	case ModalLogout:
		title = "退出登录"
		lines = []string{
			pad("退出登录将清空："+mod.Text, textBG),
			pad("", bg),
			pad("", bg),
			buttonRow("取消", "退出登录", mod.Focus == 0),
			pad("Esc 取消 · 正在播放的在线曲目不受影响", m.stylesForBG(bg)),
		}
	case ModalDeleteSong:
		title = "删除曲目"
		lines = []string{
			pad("确定从歌单删除这首曲目？", textBG),
			pad(mod.Text, m.stylesForBG(bg)),
			pad("", bg),
			buttonRow("取消", "删除", mod.Focus == 0),
			pad("只删除所选条目 · 重名曲目不会一起删除", m.stylesForBG(bg)),
		}
	case ModalClearHistory:
		title = "清空播放历史"
		lines = []string{
			pad("确定清空本地播放历史？", textBG),
			pad("只影响当前运行记录，不会改动酷狗云端历史", m.stylesForBG(bg)),
			buttonRow("取消", "清空", mod.Focus == 0),
		}
	case ModalDeleteAccount:
		title = "删除账号"
		consequence := "该账号的本地会话文件会一并删除，其他账号不受影响"
		if mod.AccountAct {
			consequence = "这是当前激活账号：删除后将退出登录并清空仅登录可见数据"
		}
		lines = []string{
			pad("确定删除账号 "+truncateText(mod.Text, max(1, innerW-10))+"？", textBG),
			pad(truncateText(consequence, max(1, innerW-2)), m.stylesForBG(bg)),
			pad("", bg),
			buttonRow("取消", "删除", mod.Focus == 0),
			pad("Esc 取消 · 删除后需重新扫码或短信登录", m.stylesForBG(bg)),
		}
	case ModalSMS:
		title = "短信登录"
		lines = m.smsModalLines(innerW, bg, textBG, accentBG, selBG)
	case ModalPlaylistPick:
		title = "加入歌单"
		targets := m.pickerTargets()
		targetName := "—"
		if len(targets) > 0 {
			idx := mod.Picker
			if idx < 0 || idx >= len(targets) {
				idx = 0
			}
			targetName = targets[idx].Name
		}
		lines = []string{
			pad("曲目："+truncateText(mod.Text, max(1, innerW-4)), textBG),
			pad("目标歌单：‹ "+truncateText(targetName, max(1, innerW-14))+" ›（↑/↓ 切换）", accentBG),
			pad("", bg),
			buttonRow("加入", "取消", mod.Focus == 0),
			pad("Enter 加入 · Esc 取消", m.stylesForBG(bg)),
		}
	default:
		title = "快捷键"
		switch m.page {
		case PageDaily:
			lines = []string{
				pad("Enter 播放整单    c 收藏    a 下一首", textBG),
				pad("g 歌手（未开放）  r 刷新    / 搜索", textBG),
				pad("↑/↓ j/k 选择    PgUp/PgDn 翻页", textBG),
				pad("1–8 切页    Tab 切换焦点    i 沉浸页", textBG),
				pad("任意键关闭", m.stylesForBG(bg)),
			}
		case PageSearch:
			lines = []string{
				pad("Enter 播放/打开    v 歌曲/歌单/专辑/歌手", textBG),
				pad("c 收藏    a 下一首    / 重新搜索", textBG),
				pad("r 重试上次搜索    ↑/↓ j/k 选择", textBG),
				pad("1–8 切页    Tab 切换焦点    ? 帮助", textBG),
				pad("任意键关闭", m.stylesForBG(bg)),
			}
		case PageAccount:
			lines = []string{
				pad("Enter 切换账号    d 删除    n 新增    F5 扫码", textBG),
				pad("播放历史：Enter 回放    x 清空    Esc 返回", textBG),
				pad("F9/L 退出登录    F6 短信登录    n 新增账号", textBG),
				pad("1–8 切页    ? 帮助", textBG),
				pad("任意键关闭", m.stylesForBG(bg)),
			}
		case PageFM:
			lines = []string{
				pad("Space 播放/暂停    n 下一首    b/r 换一批", textBG),
				pad("f 喜欢    d 不喜欢    m 切换频道    +/− 音量", textBG),
				pad("Enter 重试    i 沉浸页    Esc/q 返回", textBG),
				pad("1–8 切页    ? 帮助", textBG),
				pad("任意键关闭", m.stylesForBG(bg)),
			}
		case PageExplore:
			lines = []string{
				pad("Tab / [ ] 切栏目    ←/→↑/↓ 移动    Enter 进入/播放", textBG),
				pad("歌单广场：↑ 进分类    ←/→ 换分类    Enter 打开歌单", textBG),
				pad("榜单/歌手/专辑：Tab 切页    s 排序    n/b 切歌", textBG),
				pad("Esc/Backspace 返回上一层    g 歌手    / 搜索", textBG),
				pad("任意键关闭", m.stylesForBG(bg)),
			}
		default:
			lines = []string{
				pad("1–8 切页    Tab 切换焦点", textBG),
				pad("↑/↓ j/k 导航    i 沉浸页", textBG),
				pad("Space 播放/暂停    q 退出确认", textBG),
				pad("/ 搜索    图片协议 p", textBG),
				pad("任意键关闭", m.stylesForBG(bg)),
			}
		}
	}

	h := len(lines) + 2
	out := make([]string, 0, h)
	out = append(out, m.modalTopBorder(borderBG, accentBG, innerW, title))
	for _, line := range lines {
		out = append(out, borderBG.Render("│")+line+borderBG.Render("│"))
	}
	out = append(out, borderBG.Render("╰")+borderBG.Render(strings.Repeat("─", innerW))+borderBG.Render("╯"))
	return strings.Join(out, "\n")
}

func (m Model) stylesForBG(bg lipgloss.Style) lipgloss.Style {
	return bg.Foreground(m.theme.Muted)
}

// searchModalAuxLines 渲染搜索窗的热搜或输入建议；空词用热搜，非空用建议。
func (m Model) searchModalAuxLines(mod Modal, innerW int, bg, textBG, accentBG, selBG lipgloss.Style) []string {
	pad := func(s string, style lipgloss.Style) string {
		return style.Render(padRight(s, innerW))
	}
	lines := make([]string, 0, 7)
	if strings.TrimSpace(mod.Text) == "" {
		if m.hot.loading {
			return []string{pad("正在加载热搜…", m.stylesForBG(bg))}
		}
		words := m.hotWords()
		if len(words) == 0 {
			return nil
		}
		lines = append(lines, pad("热搜", accentBG))
		for i, word := range words {
			if i >= 6 || len(lines) > m.searchModalAuxCount(mod)-1 {
				break
			}
			marker := "  "
			style := textBG
			if i == mod.HotSel {
				marker = "▸ "
				style = selBG
			}
			lines = append(lines, pad("  "+marker+word, style))
		}
		return lines
	}
	for i, hint := range mod.Hints {
		if i >= 6 || i >= m.searchModalAuxCount(mod) {
			break
		}
		marker := "  "
		style := textBG
		if i == mod.HintSel {
			marker = "▸ "
			style = selBG
		}
		lines = append(lines, pad("  "+marker+hint, style))
	}
	return lines
}

// smsModalLines 渲染短信登录面板：手机号/验证码输入、脱敏预览、倒计时与错误。
// 固定 8 行，与 modalLineCount(ModalSMS) 保持一致，避免覆盖层高度跳动。
func (m Model) smsModalLines(innerW int, bg, textBG, accentBG, selBG lipgloss.Style) []string {
	pad := func(s string, style lipgloss.Style) string {
		return style.Render(padRight(s, innerW))
	}
	inputLine := func(value string) string {
		s := "  " + value + "▏"
		return selBG.Render(padRight(s, innerW))
	}
	lines := make([]string, 0, 8)
	if m.sms.step == 0 {
		lines = append(lines,
			pad("手机号（11 位数字）", accentBG),
			inputLine(m.sms.phone),
		)
		note := "输入 11 位数字 · +86/空格/短横线会自动清理"
		if phone, err := kugou.NormalizePhone(m.sms.phone); err == nil {
			note = "脱敏预览 " + kugou.MaskPhone(phone) + " · 发送后界面只显示掩码"
		}
		lines = append(lines, pad(note, m.stylesForBG(bg)))
		if m.sms.remain > 0 {
			lines = append(lines, pad(fmt.Sprintf("请等待 %d 秒后再重新发送", m.sms.remain), m.stylesForBG(bg)))
		} else {
			lines = append(lines, pad("验证码发送后 60 秒内不可重复获取", m.stylesForBG(bg)))
		}
	} else {
		lines = append(lines,
			pad("验证码（6 位数字）", accentBG),
			inputLine(m.sms.code),
			pad("已发送至 "+kugou.MaskPhone(m.sms.phone), m.stylesForBG(bg)),
		)
		if m.sms.remain > 0 {
			lines = append(lines, pad(fmt.Sprintf("%d 秒后可重新获取验证码", m.sms.remain), m.stylesForBG(bg)))
		} else {
			lines = append(lines, pad("可重新获取验证码 · 按 s 重发", m.stylesForBG(bg)))
		}
	}
	if m.sms.sending {
		lines = append(lines, pad("正在发送验证码…", m.stylesForBG(bg)))
	} else if m.sms.logging {
		lines = append(lines, pad("正在登录…", m.stylesForBG(bg)))
	} else if m.sms.errText != "" {
		lines = append(lines, pad(m.sms.errText, bg.Foreground(m.theme.Error)))
	} else {
		lines = append(lines, pad("", bg))
	}
	lines = append(lines, pad("", bg))
	if m.sms.step == 0 {
		lines = append(lines, pad("Enter 发送验证码 · Esc 取消", m.stylesForBG(bg)))
		lines = append(lines, pad("F6 打开 · 成功后自动刷新资料与页面数据", m.stylesForBG(bg)))
	} else {
		lines = append(lines, pad("Enter 登录 · s 重发 · Esc 取消", m.stylesForBG(bg)))
		lines = append(lines, pad("验证码错误或过期时可重新获取", m.stylesForBG(bg)))
	}
	return lines
}

func (m Model) searchInputLine(mod Modal, innerW int) string {
	fieldW := max(1, innerW-4)
	bg := lipgloss.NewStyle().Background(m.theme.Input)
	if mod.Focus == 0 {
		bg = lipgloss.NewStyle().Background(m.theme.InputFocus)
	}
	runes := []rune(mod.Text)
	cur := mod.Cursor
	if cur < 0 {
		cur = 0
	}
	if cur > len(runes) {
		cur = len(runes)
	}
	before := string(runes[:cur])
	after := string(runes[cur:])
	content := before + "▌" + after
	content = truncateLeftText(content, fieldW)
	return bg.Render(" ") + bg.Foreground(m.theme.Text).Render(padRight(content, fieldW)) + bg.Render(" ")
}

func (m Model) modalTopBorder(border, titleStyle lipgloss.Style, innerW int, title string) string {
	tw := lipgloss.Width(title)
	if title == "" || innerW < tw+3 {
		return border.Render("╭") + border.Render(strings.Repeat("─", innerW)) + border.Render("╮")
	}
	fill := innerW - 3 - tw
	return border.Render("╭") + border.Render("─") + " " + titleStyle.Render(title) + " " +
		border.Render(strings.Repeat("─", fill)) + border.Render("╮")
}

func (m Model) renderImmersive() string {
	return m.renderImmersiveScene()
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

// placeLines 把若干行放进固定宽高区域，返回恰好 h 行、每行 w 列的文本。
func placeLines(lines []string, w, h int, center bool) string {
	if w <= 0 || h <= 0 {
		return ""
	}
	out := make([]string, 0, h)
	top := 0
	if center {
		top = (h - len(lines)) / 2
		if top < 0 {
			top = 0
		}
	}
	for i := 0; i < top; i++ {
		out = append(out, strings.Repeat(" ", w))
	}
	for _, line := range lines {
		if len(out) >= h {
			break
		}
		if center {
			out = append(out, centerText(line, w))
		} else {
			out = append(out, padRight(line, w))
		}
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

func truncateLeftText(s string, width int) string {
	if width <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= width {
		return s
	}
	return ansi.TruncateLeft(s, lipgloss.Width(s)-width, "…")
}

// fitScreen 保证整屏恰好 width×height，供布局快照与命中坐标使用。
func fitScreen(s string, w, h int) string {
	if w <= 0 || h <= 0 {
		return ""
	}
	lines := strings.Split(s, "\n")
	out := make([]string, 0, h)
	for i := 0; i < h; i++ {
		if i < len(lines) {
			out = append(out, padRight(lines[i], w))
		} else {
			out = append(out, strings.Repeat(" ", w))
		}
	}
	return strings.Join(out, "\n")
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

func width(s string) int { return lipgloss.Width(s) }
