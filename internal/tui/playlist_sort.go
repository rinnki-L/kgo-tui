package tui

import (
	"context"
	"strconv"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
)

// playlistSorter 是歌单排序需要的窄接口。MusicAPI 不包含它，歌单详情按需断言：
// 未实现的假数据层不显示排序入口，也不伪造成功。
type playlistSorter interface {
	PlaylistSortState(ctx context.Context, playlist kugou.Playlist) (kugou.PlaylistSortState, error)
	SortPlaylistSongs(ctx context.Context, playlist kugou.Playlist, listVer int64, order []kugou.SongOrder) (kugou.PlaylistSortResult, error)
}

type playlistSortStateMsg struct {
	gen   uint64
	state kugou.PlaylistSortState
	err   error
}

type playlistSortMsg struct {
	gen      uint64
	playlist kugou.Playlist
	order    []kugou.SongOrder
	result   kugou.PlaylistSortResult
	err      error
}

func playlistSortStateCmd(sorter playlistSorter, pl kugou.Playlist, gen uint64) tea.Cmd {
	return func() tea.Msg {
		state, err := sorter.PlaylistSortState(context.Background(), pl)
		return playlistSortStateMsg{gen: gen, state: state, err: err}
	}
}

func playlistSortCmd(sorter playlistSorter, pl kugou.Playlist, listVer int64, order []kugou.SongOrder, gen uint64) tea.Cmd {
	return func() tea.Msg {
		result, err := sorter.SortPlaylistSongs(context.Background(), pl, listVer, order)
		return playlistSortMsg{gen: gen, playlist: pl, order: order, result: result, err: err}
	}
}

func (m Model) playlistSortSupported() bool {
	if m.api == nil {
		return false
	}
	_, ok := m.api.(playlistSorter)
	return ok
}

// playlistSortHint 是详情头里的排序说明：不可排序时明确说出原因，不显示假快捷键。
func (m Model) playlistSortHint() string {
	if !m.inPlaylistDetail() {
		return ""
	}
	d := m.detailState
	if !d.playlist.Own || !m.playlistSortSupported() {
		// 收藏歌单与不支持排序的数据层不显示 K/J，避免像假按钮；
		// 打开详情与按 K/J 时由状态栏明确说明不可排序。
		return ""
	}
	switch {
	case d.sortSubmitting:
		return "排序提交中…"
	case d.hasMore:
		return "加载全部曲目后可排序"
	case d.sortLoading:
		return "正在读取排序状态…"
	case !d.sortReady:
		return "排序状态未就绪 · r 刷新"
	default:
		return "K 上移 · J 下移"
	}
}

// playlistSortOpenNotice 是打开详情时状态栏里的排序说明；不可排序时明确说出原因。
func (m Model) playlistSortOpenNotice() string {
	if !m.inPlaylistDetail() {
		return ""
	}
	d := m.detailState
	switch {
	case !d.playlist.Own:
		return "收藏歌单不可排序"
	case !m.playlistSortSupported():
		return "当前数据层不支持排序"
	default:
		return ""
	}
}

// beginSortState 重新读取 list_ver 与完整顺序；只有自建歌单且数据层支持时才发请求。
func (m *Model) beginSortState() tea.Cmd {
	d := &m.detailState
	d.sortGen++
	d.sortLoading = false
	d.sortReady = false
	d.sortErr = nil
	d.sortVer = 0
	d.sortOrder = nil
	if !m.playlistSortSupported() || !d.playlist.Own {
		return nil
	}
	sorter := m.api.(playlistSorter)
	d.sortLoading = true
	return playlistSortStateCmd(sorter, d.playlist, d.sortGen)
}

func (m *Model) onPlaylistSortStateMsg(msg playlistSortStateMsg) {
	d := &m.detailState
	if !m.inPlaylistDetail() || msg.gen != d.sortGen {
		return
	}
	d.sortLoading = false
	if msg.err != nil {
		d.sortReady = false
		d.sortErr = msg.err
		d.sortOrder = nil
		// 自动读取失败不打断刚打开的详情；用户按 K/J 时再说明原因。
		return
	}
	d.sortErr = nil
	d.sortReady = true
	d.sortVer = msg.state.ListVer
	d.sortOrder = append([]kugou.SongOrder(nil), msg.state.Order...)
}

// moveSelectedSong 在本地立即上移/下移一格，并把整张歌单的新顺序异步提交。
// 失败由 onPlaylistSortMsg 回滚，不自动重试。
func (m *Model) moveSelectedSong(delta int) tea.Cmd {
	d := &m.detailState
	if !m.inPlaylistDetail() || (delta != -1 && delta != 1) {
		return nil
	}
	switch {
	case !d.playlist.Own:
		m.status = "收藏歌单不支持调整曲目顺序 · 只能在自己创建的歌单里排序"
		return nil
	case !m.playlistSortSupported():
		m.status = "当前数据层不支持歌单排序 · 曲目顺序未改动"
		return nil
	case d.sortSubmitting:
		m.status = "正在提交排序… 请稍候"
		return nil
	case d.sortLoading:
		m.status = "正在读取排序状态… 稍后再按 K/J"
		return nil
	case !d.sortReady:
		if d.sortErr != nil {
			m.status = "排序状态读取失败：" + errReason(d.sortErr) + " · 按 r 重试"
		} else {
			m.status = "排序状态未就绪 · 按 r 刷新歌单"
		}
		return nil
	case d.hasMore:
		m.status = "需加载全部曲目才能排序 · 滚到底加载全部后再按 K/J"
		return nil
	case len(d.sortOrder) != len(d.songs):
		m.status = "排序状态与曲目列表不一致 · 按 r 刷新歌单"
		return nil
	}

	idx := m.contentState().sel
	if idx < 0 || idx >= len(d.songs) {
		m.status = "当前没有可排序的曲目"
		return nil
	}
	target := idx + delta
	if target < 0 {
		m.status = "已是第一首 · 不能上移"
		return nil
	}
	if target >= len(d.songs) {
		m.status = "已是最后一首 · 不能下移"
		return nil
	}
	for _, song := range d.songs {
		if song.FileID == "" {
			m.status = "有曲目缺少 fileid，无法组成完整顺序 · 按 r 刷新歌单"
			return nil
		}
	}

	// 先把现场留作回滚快照，再改本地显示与选中项。
	d.sortBackup = append([]kugou.Song(nil), d.songs...)
	d.sortBackupOrder = append([]kugou.SongOrder(nil), d.sortOrder...)
	d.sortBackupVer = d.sortVer
	d.sortBackupSel = idx

	d.songs[idx], d.songs[target] = d.songs[target], d.songs[idx]
	st := m.contentState()
	st.sel = target
	m.setContentState(st)
	m.clampContent(m.contentInnerHeight())

	order := make([]kugou.SongOrder, len(d.songs))
	for i, song := range d.songs {
		order[i] = kugou.SongOrder{FileID: song.FileID, Sort: i}
	}

	d.sortSubmitting = true
	d.sortGen++
	gen := d.sortGen
	sorter := m.api.(playlistSorter)
	m.status = "正在提交排序：" + songLabel(d.songs[target]) + "…"
	return playlistSortCmd(sorter, d.playlist, d.sortVer, order, gen)
}

func (m *Model) onPlaylistSortMsg(msg playlistSortMsg) {
	d := &m.detailState
	if !m.inPlaylistDetail() || msg.gen != d.sortGen || !samePlaylist(d.playlist, msg.playlist) {
		return
	}
	d.sortSubmitting = false

	if msg.err != nil {
		d.songs = append([]kugou.Song(nil), d.sortBackup...)
		d.sortOrder = append([]kugou.SongOrder(nil), d.sortBackupOrder...)
		d.sortVer = d.sortBackupVer
		st := m.contentState()
		st.sel = d.sortBackupSel
		m.setContentState(st)
		m.clampContent(m.contentInnerHeight())
		m.status = "排序失败：" + errReason(msg.err) + " · 已恢复原顺序，可再按 K/J 重试"
		return
	}

	d.sortOrder = append([]kugou.SongOrder(nil), msg.order...)
	if msg.result.ListVer > 0 {
		d.sortVer = msg.result.ListVer
		d.sortReady = true
		d.sortErr = nil
		m.status = "已保存新顺序 · list_ver " + strconv.FormatInt(d.sortVer, 10)
	} else {
		// 响应没带新版本号：顺序可能已生效，之后要重新读一次状态才能继续排序。
		d.sortReady = false
		d.sortErr = nil
		m.status = "排序已提交，但服务端未返回新版本号 · 按 r 刷新后继续排序"
	}
	d.sortBackup = nil
	d.sortBackupOrder = nil
}
