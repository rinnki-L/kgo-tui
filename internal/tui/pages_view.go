package tui

import (
	"fmt"
	"strings"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
)

// 表格固定列宽（字符列）：标记 3、序号 3、时长 5、收藏 1，列间各 1 空格。
const (
	colMarker = 3
	colNum    = 3
	colDur    = 5
	colLike   = 1
	colGap    = 1
)

// pageTableLines 按页渲染一个有数据的列表。
func (m Model) pageTableLines(innerW, innerH int) []string {
	switch {
	case m.page == PageSearch && m.search.kind == searchKindPlaylists:
		return m.playlistTableLines(innerW, innerH)
	case m.page == PageDaily || m.page == PageSearch:
		return m.songTableLines(innerW, innerH, m.currentSongs())
	default:
		return m.listLines(innerW, innerH)
	}
}

// songCols 把剩余宽度按约 6:4 分给歌名与歌手。
func songCols(innerW int) (titleW, artistW int) {
	rest := innerW - (colMarker + colNum + colDur + colLike + 3*colGap)
	if rest < 8 {
		rest = 8
	}
	titleW = rest * 6 / 10
	if titleW < 4 {
		titleW = 4
	}
	artistW = rest - titleW
	if artistW < 4 {
		artistW = 4
		titleW = rest - artistW
		if titleW < 1 {
			titleW = 1
		}
	}
	return titleW, artistW
}

func (m Model) playingMark(song kugou.Song, selected bool) string {
	playing := m.nowPlaying != "" && song.Hash == m.nowPlaying
	switch {
	case selected && playing:
		return "▸♪ "
	case selected:
		return "▸  "
	case playing:
		return "♪  "
	default:
		return "   "
	}
}

// songTableLines 渲染歌曲表格：选中 = 背景 + ▸，正在播放 = ♪ + 绿色。
// 内容区 < 44 列时改为两行条目（第一行歌名，第二行 歌手 · 时长）。
func (m Model) songTableLines(innerW, innerH int, songs []kugou.Song) []string {
	compact := m.layout.Compact()
	titleW, artistW := songCols(innerW)
	st := m.contentState()

	lines := make([]string, 0, innerH)
	avail := innerH

	if m.page == PageDaily && m.daily.err != nil && len(songs) > 0 && avail > 0 {
		lines = append(lines, m.styles.Error.Render(fit("⚠ 加载失败："+errReason(m.daily.err)+" · 按 r 重试", innerW)))
		avail--
	}

	if !compact && avail > 0 {
		header := "   " + " # " +
			fit("歌曲", titleW) + " " + fit("歌手", artistW) + " " +
			fit("时长", colDur) + " " + "♥"
		lines = append(lines, m.styles.Muted.Render(fit(header, innerW)))
		avail--
	}

	rowH := 1
	if compact {
		rowH = 2
	}
	vis := avail / rowH
	if vis < 0 {
		vis = 0
	}

	for i := 0; i < vis; i++ {
		idx := st.scroll + i
		if idx >= len(songs) {
			break
		}
		song := songs[idx]
		selected := idx == st.sel
		playing := m.nowPlaying != "" && song.Hash == m.nowPlaying
		like := "♡"
		if song.Liked {
			like = "♥"
		}
		if compact {
			lines = append(lines, m.compactSongLines(song, idx, selected, playing, like, innerW, titleW, artistW)...)
			continue
		}
		lines = append(lines, m.songRow(song, idx, selected, playing, like, innerW, titleW, artistW))
	}
	return lines
}

func (m Model) songRow(song kugou.Song, idx int, selected, playing bool, like string, innerW, titleW, artistW int) string {
	marker := m.playingMark(song, selected)
	num := fmt.Sprintf("%2d ", idx+1)
	title := fit(song.Title, titleW)
	artist := fit(artistLine(song), artistW)
	dur := fit(fmtTime(song.Duration), colDur)

	plain := marker + num + title + " " + artist + " " + dur + " " + like
	plain = fit(plain, innerW)
	if selected {
		return m.styles.Selection.Render(plain)
	}

	markerStyle := m.styles.Faint
	titleStyle := m.styles.Text
	if playing {
		markerStyle = m.styles.Playing
		titleStyle = m.styles.Playing.Bold(true)
	}
	likeStyle := m.styles.Faint
	if song.Liked {
		likeStyle = m.styles.Warning
	}
	return markerStyle.Render(marker) +
		m.styles.Muted.Render(num) +
		titleStyle.Render(title) +
		m.styles.Muted.Render(" "+artist+" "+dur+" ") +
		likeStyle.Render(like)
}

func (m Model) compactSongLines(song kugou.Song, idx int, selected, playing bool, like string, innerW, titleW, artistW int) []string {
	marker := m.playingMark(song, selected)
	num := fmt.Sprintf("%2d ", idx+1)
	lead := marker + num
	title := fit(song.Title, max(1, innerW-lipglossWidth(lead)))
	sub := fit(artistLine(song)+" · "+fmtTime(song.Duration)+"  "+like, max(1, innerW-lipglossWidth(lead)))

	if selected {
		return []string{
			m.styles.Selection.Render(fit(lead+title, innerW)),
			m.styles.Selection.Render(fit(strings.Repeat(" ", lipglossWidth(lead))+sub, innerW)),
		}
	}
	markerStyle := m.styles.Faint
	titleStyle := m.styles.Text
	if playing {
		markerStyle = m.styles.Playing
		titleStyle = m.styles.Playing.Bold(true)
	}
	return []string{
		markerStyle.Render(marker) + m.styles.Muted.Render(num) + titleStyle.Render(title),
		m.styles.Muted.Render(strings.Repeat(" ", lipglossWidth(lead)) + sub),
	}
}

// playlistTableLines 只展示歌单结果，进入歌单属下一代理。
func (m Model) playlistTableLines(innerW, innerH int) []string {
	compact := m.layout.Compact()
	st := m.contentState()
	items := m.search.playlists

	lines := make([]string, 0, innerH)
	avail := innerH
	nameW, ownerW := songCols(innerW)
	if compact {
		nameW, ownerW = innerW, innerW
	}
	if !compact && avail > 0 {
		header := "   " + " # " + fit("歌单名", nameW) + " " + fit("创建者", ownerW) + " " + "曲目"
		lines = append(lines, m.styles.Muted.Render(fit(header, innerW)))
		avail--
	}
	rowH := 1
	if compact {
		rowH = 2
	}
	vis := avail / rowH
	if vis < 0 {
		vis = 0
	}
	for i := 0; i < vis; i++ {
		idx := st.scroll + i
		if idx >= len(items) {
			break
		}
		pl := items[idx]
		selected := idx == st.sel
		marker := "   "
		if selected {
			marker = "▸  "
		}
		num := fmt.Sprintf("%2d ", idx+1)
		if compact {
			lead := marker + num
			line1 := fit(lead+fit(pl.Name, max(1, innerW-lipglossWidth(lead))), innerW)
			line2 := fit(strings.Repeat(" ", lipglossWidth(lead))+fit(fmt.Sprintf("%s · %d 首", pl.Owner, pl.Count), max(1, innerW-lipglossWidth(lead))), innerW)
			if selected {
				lines = append(lines, m.styles.Selection.Render(line1), m.styles.Selection.Render(line2))
			} else {
				lines = append(lines, m.styles.Text.Render(line1), m.styles.Muted.Render(line2))
			}
			continue
		}
		count := fmt.Sprintf("%3d首", pl.Count)
		plain := marker + num + fit(pl.Name, nameW) + " " + fit(pl.Owner, ownerW) + " " + count
		plain = fit(plain, innerW)
		if selected {
			lines = append(lines, m.styles.Selection.Render(plain))
		} else {
			lines = append(lines, m.styles.Text.Render(marker+num+fit(pl.Name, nameW))+
				m.styles.Muted.Render(" "+fit(pl.Owner, ownerW)+" "+count))
		}
	}
	return lines
}

// dailyStateLines 覆盖未接入 / 未登录 / 加载中 / 空 / 错误四态。
func (m Model) dailyStateLines() []string {
	switch {
	case m.api == nil:
		return []string{
			"数据服务未接入",
			"当前没有可用的在线数据，不做假数据",
			"按 ? 查看键位 · 1–8 切页",
		}
	case m.auth == authLoggedOut:
		return []string{
			"需要登录后才能使用",
			"F5 扫码 · 8 账号页",
			"登录后自动加载每日推荐",
		}
	case m.daily.loading:
		return []string{
			"正在加载每日推荐…",
			"数据到达后自动显示",
			"/ 搜索 · ? 帮助",
		}
	case m.daily.err != nil:
		return []string{
			"加载失败：" + errReason(m.daily.err),
			"按 r 重试 · / 搜索",
			"网络恢复后可继续播放已取到的曲目",
		}
	default:
		return []string{
			"暂无推荐歌曲",
			"按 r 重新加载 · / 搜索",
			"1–8 切页 · ? 帮助",
		}
	}
}

// searchStateLines 覆盖未搜索 / 未接入 / 搜索中 / 无结果 / 失败。
func (m Model) searchStateLines() []string {
	if m.searchQuery == "" {
		return []string{
			"搜索页",
			"按 / 打开搜索窗 · v 切换歌曲/歌单",
			"输入关键词后按 Enter 提交",
		}
	}
	if m.api == nil {
		return []string{
			"搜索不可用：数据服务未接入",
			"F5 登录后可用",
			"按 / 可重新输入 · 1–8 切页",
		}
	}
	s := m.search
	switch {
	case s.songsLoading || s.playlistsLoading:
		return []string{
			"正在搜索「" + m.searchQuery + "」…",
			"歌曲与歌单同时检索",
			"? 帮助 · 1–8 切页",
		}
	case s.songsErr != nil && s.playlistsErr != nil:
		return []string{
			"搜索失败：" + errReason(s.songsErr),
			"按 r 重试 · / 重新搜索",
			"1–8 切页 · ? 帮助",
		}
	}

	empty := false
	switch s.kind {
	case searchKindSongs:
		empty = len(s.songs) == 0
	case searchKindPlaylists:
		empty = len(s.playlists) == 0
	}
	if !empty {
		return nil
	}

	switch {
	case s.songsErr != nil && s.kind == searchKindSongs:
		return []string{
			"歌曲搜索失败：" + errReason(s.songsErr),
			"按 r 重试 · v 查看歌单",
			"1–8 切页 · ? 帮助",
		}
	case s.playlistsErr != nil && s.kind == searchKindPlaylists:
		return []string{
			"歌单搜索失败：" + errReason(s.playlistsErr),
			"按 r 重试 · v 切回歌曲",
			"1–8 切页 · ? 帮助",
		}
	case s.kind == searchKindSongs && len(s.playlists) > 0:
		return []string{
			"歌曲没有结果",
			"按 v 查看歌单 · / 重新搜索",
			"1–8 切页 · ? 帮助",
		}
	case s.kind == searchKindPlaylists && len(s.songs) > 0:
		return []string{
			"歌单没有结果",
			"按 v 切回歌曲 · / 重新搜索",
			"1–8 切页 · ? 帮助",
		}
	default:
		return []string{
			"没有找到「" + m.searchQuery + "」",
			"按 / 重新搜索 · v 切换类型",
			"1–8 切页 · ? 帮助",
		}
	}
}

// fit 把文本截断并补空格到指定显示宽度。
func fit(s string, w int) string {
	if w <= 0 {
		return ""
	}
	return padRight(truncateText(s, w), w)
}

// lipglossWidth 是显示宽度查询的小包装，避免在本文件重复 import lipgloss。
func lipglossWidth(s string) int { return width(s) }
