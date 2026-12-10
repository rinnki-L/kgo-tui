package tui

import (
	"fmt"
	"strings"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
)

const (
	exploreMinCardW = 18
	exploreCardH    = 6
	exploreCardGap  = 1
)

// exploreGridCols 按内容区宽度决定网格列数与卡片宽度；每列至少 18 列。
func (m Model) exploreGridCols(innerW int) (cols, cardW int) {
	if innerW < 1 {
		return 1, 1
	}
	cols = 1
	for {
		next := cols + 1
		w := (innerW - (next - 1)) / next
		if w < exploreMinCardW {
			break
		}
		cols = next
	}
	cardW = (innerW - (cols - 1)) / cols
	if cardW < 1 {
		cardW = 1
	}
	return cols, cardW
}

// exploreGridRows 返回网格一次可显示的行数（至少 1 行）。
func (m Model) exploreGridRows(innerH int) int {
	header := len(m.exploreHeaderLines(m.contentWidthInner()))
	rows := (innerH - header) / (exploreCardH + exploreCardGap)
	if rows < 1 {
		rows = 1
	}
	return rows
}

func (m Model) exploreGridVisible(innerH int) int {
	cols, _ := m.exploreGridCols(m.contentWidthInner())
	return cols * m.exploreGridRows(innerH)
}

func (m Model) clampExploreSelection(innerH int) {
	st := m.contentState()
	count := m.exploreSectionCount()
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
	cols, _ := m.exploreGridCols(m.contentWidthInner())
	if cols < 1 {
		cols = 1
	}
	rows := m.exploreGridRows(innerH)
	selRow := st.sel / cols
	scrollRow := st.scroll / cols
	if selRow < scrollRow {
		scrollRow = selRow
	}
	if selRow >= scrollRow+rows {
		scrollRow = selRow - rows + 1
	}
	if scrollRow < 0 {
		scrollRow = 0
	}
	st.scroll = scrollRow * cols
	if st.scroll < 0 {
		st.scroll = 0
	}
	m.setContentState(st)
}

// exploreHeaderLines 是网格上方的固定行：栏目 Pill、未登录提示、栏目状态/错误。
func (m Model) exploreHeaderLines(innerW int) []string {
	lines := []string{m.explorePills(innerW)}
	if m.auth == authLoggedOut {
		lines = append(lines, m.styles.Warning.Render(fit("未登录 · 可浏览公开内容 · F5 扫码登录 · 8 账号页", innerW)))
	}
	if m.api == nil {
		return append(lines, m.styles.Warning.Render(fit("数据服务未接入 · 当前没有可用的在线数据，不做假数据", innerW)))
	}
	if _, ok := m.api.(exploreDataAPI); !ok {
		return append(lines, m.styles.Warning.Render(fit("当前数据源未接入探索发现 · 1–8 切页", innerW)))
	}
	s := m.explore
	switch s.section {
	case exploreCards:
		switch {
		case s.cardsLoading && len(s.cards) == 0:
			lines = append(lines, m.styles.Muted.Render(fit("正在加载推荐卡片…", innerW)))
		case s.cardsErr != nil:
			lines = append(lines, m.styles.Error.Render(fit("推荐卡片加载失败："+errReason(s.cardsErr)+" · 按 r 重试", innerW)))
		case len(s.cards) == 0:
			lines = append(lines, m.styles.Muted.Render(fit("暂无推荐卡片 · 按 r 刷新 · Tab 看歌单广场", innerW)))
		}
	case explorePlaylists:
		lines = append(lines, m.exploreTagBar(innerW))
		switch {
		case s.playlistsLoading && len(s.playlists) == 0:
			lines = append(lines, m.styles.Muted.Render(fit("正在加载歌单…", innerW)))
		case s.playlistsErr != nil:
			lines = append(lines, m.styles.Error.Render(fit("歌单加载失败："+errReason(s.playlistsErr)+" · 按 r 重试", innerW)))
		case len(s.playlists) == 0:
			lines = append(lines, m.styles.Muted.Render(fit("该分类暂无歌单 · ←/→ 换分类 · r 刷新", innerW)))
		}
	case exploreCharts:
		switch {
		case s.chartsLoading && len(s.charts) == 0:
			lines = append(lines, m.styles.Muted.Render(fit("正在加载榜单…", innerW)))
		case s.chartsErr != nil:
			lines = append(lines, m.styles.Error.Render(fit("榜单加载失败："+errReason(s.chartsErr)+" · 按 r 重试", innerW)))
		case len(s.charts) == 0:
			lines = append(lines, m.styles.Muted.Render(fit("暂无榜单 · 按 r 刷新 · Tab 回综合", innerW)))
		}
	}
	return lines
}

func (m Model) explorePills(innerW int) string {
	labels := []string{"✦ 综合", "❖ 歌单广场", "♛ 榜单"}
	var parts []string
	for i, label := range labels {
		text := " " + label + " "
		if exploreSection(i) == m.explore.section {
			parts = append(parts, m.styles.AccentBold.Render(text))
		} else {
			parts = append(parts, m.styles.Muted.Render(text))
		}
	}
	return fit(strings.Join(parts, "│"), innerW)
}

func (m Model) exploreTagBar(innerW int) string {
	if len(m.explore.tags) == 0 {
		if m.explore.tagsLoading {
			return m.styles.Faint.Render(fit("分类加载中…", innerW))
		}
		if m.explore.tagsErr != nil {
			return m.styles.Error.Render(fit("分类加载失败："+errReason(m.explore.tagsErr)+" · 显示推荐歌单 · r 重试", innerW))
		}
		return m.styles.Faint.Render(fit("暂无分类 · 显示推荐歌单 · r 重试", innerW))
	}
	var parts []string
	for i, tag := range m.explore.tags {
		label := tag.Name
		if i == m.explore.tagSel {
			mark := "▸"
			if m.explore.tagFocus {
				mark = "▸"
			}
			parts = append(parts, m.styles.AccentBold.Render(mark+label))
		} else {
			parts = append(parts, m.styles.Muted.Render(" "+label))
		}
	}
	line := "分类 " + strings.Join(parts, " · ")
	if m.explore.tagFocus {
		line += "   ←/→ 选择 · Enter 回到歌单"
	}
	return fit(line, innerW)
}

// exploreLines 渲染探索根栏目：Pill + 栏目状态 + 卡片网格。
func (m Model) exploreLines(innerW, innerH int) []string {
	lines := m.exploreHeaderLines(innerW)
	items := m.exploreSectionCount()
	if items == 0 {
		return lines
	}
	cols, cardW := m.exploreGridCols(innerW)
	st := m.contentState()
	rows := m.exploreGridRows(innerH)
	for row := 0; row < rows; row++ {
		start := st.scroll + row*cols
		if start >= items {
			break
		}
		cellLines := make([][]string, 0, cols)
		for col := 0; col < cols; col++ {
			idx := start + col
			if idx >= items {
				cellLines = append(cellLines, blankCard(cardW))
				continue
			}
			selected := idx == st.sel
			cellLines = append(cellLines, m.exploreCardLines(idx, cardW, selected))
		}
		for line := 0; line < exploreCardH; line++ {
			parts := make([]string, 0, cols)
			for _, cell := range cellLines {
				parts = append(parts, cell[line])
			}
			lines = append(lines, strings.Join(parts, strings.Repeat(" ", exploreCardGap)))
		}
		if row < rows-1 {
			lines = append(lines, "")
		}
	}
	return lines
}

func blankCard(w int) []string {
	out := make([]string, exploreCardH)
	for i := range out {
		out[i] = strings.Repeat(" ", w)
	}
	return out
}

func (m Model) exploreCardLines(idx, w int, selected bool) []string {
	var lines []string
	switch m.explore.section {
	case exploreCards:
		lines = m.discoveryCardLines(m.explore.cards[idx], w, selected)
	case explorePlaylists:
		lines = m.playlistCardLines(m.explore.playlists[idx], w, selected)
	case exploreCharts:
		lines = m.chartCardLines(m.explore.charts[idx], w, selected)
	}
	if len(lines) > exploreCardH {
		lines = lines[:exploreCardH]
	}
	for len(lines) < exploreCardH {
		lines = append(lines, strings.Repeat(" ", w))
	}
	for i, line := range lines {
		lines[i] = fit(line, w)
		if selected {
			lines[i] = m.styles.Selection.Render(lines[i])
		}
	}
	return lines
}

func (m Model) cardCoverLines(w int) []string {
	tw := max(1, w-2)
	return []string{
		fit("╭"+strings.Repeat("─", tw)+"╮", w),
		fit("│"+centerText("♪ 封面", tw)+"│", w),
	}
}

func (m Model) discoveryCardLines(card kugou.DiscoveryCard, w int, selected bool) []string {
	lines := m.cardCoverLines(w)
	mark := " "
	if selected {
		mark = "▸"
	}
	lines = append(lines, truncateText(mark+card.Title, w))
	desc := card.Desc
	if desc == "" && len(card.Tags) > 0 {
		desc = fmt.Sprintf("%d 个曲风标签", len(card.Tags))
	}
	if desc == "" {
		desc = "推荐卡片"
	}
	lines = append(lines, truncateText(" "+desc, w))
	preview := cardPreview(card)
	lines = append(lines, truncateText(" "+preview[0], w))
	lines = append(lines, truncateText(" "+preview[1], w))
	return lines
}

func cardPreview(card kugou.DiscoveryCard) [2]string {
	var out [2]string
	songs := card.Songs
	if len(songs) == 0 {
		for _, tag := range card.Tags {
			songs = append(songs, tag.Songs...)
		}
	}
	for i := 0; i < 2 && i < len(songs); i++ {
		out[i] = songLabel(songs[i])
	}
	if out[0] == "" {
		if len(card.Tags) > 0 {
			out[0] = "标签：" + card.Tags[0].Name
		} else {
			out[0] = "Enter 浏览"
		}
	}
	if out[1] == "" {
		if len(card.Tags) > 1 {
			out[1] = "标签：" + card.Tags[1].Name
		}
	}
	return out
}

func (m Model) playlistCardLines(pl kugou.Playlist, w int, selected bool) []string {
	lines := m.cardCoverLines(w)
	mark := " "
	if selected {
		mark = "▸"
	}
	lines = append(lines, truncateText(mark+pl.Name, w))
	owner := pl.Owner
	if owner == "" {
		owner = "歌单"
	}
	lines = append(lines, truncateText(" "+owner+" · "+fmt.Sprintf("%d 首", pl.Count), w))
	lines = append(lines, truncateText(" Enter 打开歌单", w))
	lines = append(lines, "")
	return lines
}

func (m Model) chartCardLines(ch kugou.Chart, w int, selected bool) []string {
	mark := " "
	if selected {
		mark = "▸"
	}
	group := ch.Group
	if group == "" {
		group = "榜单"
	}
	update := ch.UpdateFrequency
	if update == "" {
		update = "实时更新"
	}
	lines := []string{
		truncateText(mark+ch.Name, w),
		truncateText(" "+group+" · "+update, w),
		truncateText(fmt.Sprintf(" %d 首 · 前三首", ch.SongCount), w),
	}
	for i := 0; i < 3; i++ {
		if i < len(ch.PreviewSongs) {
			lines = append(lines, truncateText(fmt.Sprintf(" %d. %s", i+1, songLabel(ch.PreviewSongs[i])), w))
		} else {
			lines = append(lines, truncateText(" —", w))
		}
	}
	return lines
}

// ---- 二级页渲染 ----

// listLeading 是列表上方头部占用的行数（歌单详情 + 探索二级页）。
func (m Model) listLeading(innerH int) int {
	if m.page != PageExplore || m.sub == subNone {
		return m.detailLeading(innerH)
	}
	if m.sub == subPlaylist {
		return m.detailLeading(innerH)
	}
	if m.layout.Compact() || innerH < 12 {
		return 0
	}
	return len(m.secondaryHeader(m.contentWidthInner()))
}

// secondaryHeader 画榜单/歌手/专辑信息行；专辑 Tab 的列表头也在这里。
func (m Model) secondaryHeader(innerW int) []string {
	switch m.sub {
	case subChart:
		ch := m.chartDetail.chart
		group := ch.Group
		if group == "" {
			group = "榜单"
		}
		update := ch.UpdateFrequency
		if update == "" {
			update = "实时更新"
		}
		return []string{
			m.styles.AccentBold.Render(fit("  ♛ "+ch.Name+" · "+group, innerW)),
			m.styles.Muted.Render(fit(fmt.Sprintf("  %d 首 · %s · Enter 播放 · Esc 返回榜单列表", ch.SongCount, update), innerW)),
		}
	case subArtist:
		a := m.artistPage.artist
		name := a.Name
		if name == "" {
			name = "歌手"
		}
		identity := a.Identity
		if identity == "" {
			identity = "歌手"
		}
		tab := "单曲"
		if m.artistPage.tab == 1 {
			tab = "专辑"
		}
		return []string{
			m.styles.AccentBold.Render(fit(fmt.Sprintf("  ♪ %s · %s · 粉丝 %d", name, identity, a.FansCount), innerW)),
			m.styles.Muted.Render(fit(fmt.Sprintf("  [%s] %s · Tab 切换 · s 排序 · Enter 播放/打开", tab, artistSortLabel(m.artistPage.sort)), innerW)),
		}
	case subAlbum:
		al := m.albumPage.album
		artists := strings.Join(al.Artists, " / ")
		meta := strings.TrimSpace(strings.Join([]string{al.PublishDate, al.Language}, " · "))
		if meta == "" {
			meta = "专辑"
		}
		return []string{
			m.styles.AccentBold.Render(fit("  ♪ "+al.Name+" — "+artists, innerW)),
			m.styles.Muted.Render(fit("  "+meta+" · Enter 播放 · Esc 返回", innerW)),
		}
	}
	return nil
}

// chartTableLines / albumTableLines 用歌曲表格；artist 专辑 Tab 用专辑行。
func (m Model) secondaryTableLines(innerW, innerH int) []string {
	leading := m.listLeading(innerH)
	lines := make([]string, 0, innerH)
	if leading > 0 {
		lines = append(lines, m.secondaryHeader(innerW)...)
	}
	avail := innerH - leading
	if avail < 0 {
		avail = 0
	}
	switch {
	case m.sub == subArtist && m.artistPage.tab == 1:
		lines = append(lines, m.artistAlbumRows(innerW, avail)...)
	case m.sub == subPlaylist:
		lines = append(lines, m.songTableLines(innerW, avail, m.detailState.songs)...)
	case m.sub == subChart:
		lines = append(lines, m.songTableLines(innerW, avail, m.chartDetail.songs)...)
	case m.sub == subArtist:
		lines = append(lines, m.songTableLines(innerW, avail, m.artistPage.songs)...)
	case m.sub == subAlbum:
		lines = append(lines, m.songTableLines(innerW, avail, m.albumPage.songs)...)
	}
	return lines
}

func (m Model) artistAlbumRows(innerW, innerH int) []string {
	compact := m.layout.Compact()
	st := m.contentState()
	items := m.artistPage.albums
	lines := make([]string, 0, innerH)
	avail := innerH
	nameW := max(8, innerW-18)
	if !compact && avail > 0 {
		header := "   " + " # " + fit("专辑", nameW) + " 发行日期"
		lines = append(lines, m.styles.Muted.Render(fit(header, innerW)))
		avail--
	}
	rowH := 1
	if compact {
		rowH = 2
	}
	vis := avail / rowH
	for i := 0; i < vis; i++ {
		idx := st.scroll + i
		if idx >= len(items) {
			break
		}
		al := items[idx]
		selected := idx == st.sel
		marker := "   "
		if selected {
			marker = "▸  "
		}
		if compact {
			lead := marker + fmt.Sprintf("%2d ", idx+1)
			line1 := fit(lead+fit(al.Name, max(1, innerW-lipglossWidth(lead))), innerW)
			line2 := fit(strings.Repeat(" ", lipglossWidth(lead))+fit(strings.Join(al.Artists, " / ")+" · "+fallback(al.PublishDate, "日期未知"), max(1, innerW-lipglossWidth(lead))), innerW)
			if selected {
				lines = append(lines, m.styles.Selection.Render(line1), m.styles.Selection.Render(line2))
			} else {
				lines = append(lines, m.styles.Text.Render(line1), m.styles.Muted.Render(line2))
			}
			continue
		}
		plain := fit(marker+fmt.Sprintf("%2d ", idx+1)+fit(al.Name, nameW)+" "+fit(fallback(al.PublishDate, "—"), 10), innerW)
		if selected {
			lines = append(lines, m.styles.Selection.Render(plain))
		} else {
			lines = append(lines, m.styles.Text.Render(marker+fmt.Sprintf("%2d ", idx+1)+fit(al.Name, nameW))+
				m.styles.Muted.Render(" "+fit(fallback(al.PublishDate, "—"), 10)))
		}
	}
	return lines
}

// secondaryStateLines 覆盖探索二级页的加载中 / 失败 / 空态。
func (m Model) secondaryStateLines() []string {
	switch m.sub {
	case subPlaylist:
		return m.playlistDetailStateLines()
	case subChart:
		d := m.chartDetail
		switch {
		case d.loading:
			return []string{"正在加载榜单…", "曲目分页加载，不需要等待全部", "Esc 返回榜单列表 · ? 帮助"}
		case d.err != nil:
			return []string{"加载榜单失败：" + errReason(d.err), "按 r 重试 · Esc 返回", "1–8 切页 · ? 帮助"}
		default:
			return []string{"榜单暂无曲目", "按 r 刷新 · Esc 返回", "Tab 回探索根栏目"}
		}
	case subArtist:
		a := m.artistPage
		if a.loading && len(a.songs) == 0 && len(a.albums) == 0 {
			return []string{"正在加载歌手…", "资料与单曲同时获取", "Esc 返回 · ? 帮助"}
		}
		if a.err != nil {
			return []string{"加载歌手失败：" + errReason(a.err), "按 r 重试 · Esc 返回", "1–8 切页 · ? 帮助"}
		}
		if a.tab == 1 {
			if a.albumsErr != nil {
				return []string{"加载专辑失败：" + errReason(a.albumsErr), "按 r 重试 · Tab 看单曲", "Esc 返回 · ? 帮助"}
			}
			return []string{"歌手暂无专辑", "Tab 回单曲 · s 切排序", "Esc 返回 · ? 帮助"}
		}
		if a.songsErr != nil {
			return []string{"加载单曲失败：" + errReason(a.songsErr), "按 r 重试 · Tab 看专辑", "Esc 返回 · ? 帮助"}
		}
		return []string{"歌手暂无单曲", "Tab 看专辑 · s 切排序", "Esc 返回 · ? 帮助"}
	case subAlbum:
		d := m.albumPage
		switch {
		case d.loading:
			return []string{"正在加载专辑…", "曲目分页加载", "Esc 返回 · ? 帮助"}
		case d.err != nil:
			return []string{"加载专辑失败：" + errReason(d.err), "按 r 重试 · Esc 返回", "1–8 切页 · ? 帮助"}
		default:
			return []string{"专辑暂无曲目", "按 r 刷新 · Esc 返回", "Tab 回探索根栏目"}
		}
	}
	return nil
}
