package tui

import (
	"context"
	"errors"
	"fmt"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
)

// playlistDetail 是「我的歌单」详情的分页状态。歌单列表本身用 Model.playlists。
type playlistDetail struct {
	playlist    kugou.Playlist
	songs       []kugou.Song
	page        int
	hasMore     bool
	loading     bool
	loadingMore bool
	err         error
	gen         uint64

	// 曲目排序：list_ver 与完整顺序在打开详情时单独读取；提交整表时带最新版本。
	sortVer         int64
	sortOrder       []kugou.SongOrder
	sortReady       bool
	sortLoading     bool
	sortSubmitting  bool
	sortErr         error
	sortGen         uint64
	sortBackup      []kugou.Song
	sortBackupOrder []kugou.SongOrder
	sortBackupVer   int64
	sortBackupSel   int
}

// playlistDetailsAPI 是客户端额外导出的歌单详情刷新方法。MusicAPI 没有它，
// 因此用窄接口按需断言；未实现的假实现跳过刷新，不影响曲目列表。
type playlistDetailsAPI interface {
	PlaylistDetails(ctx context.Context, ids []string) ([]kugou.Playlist, error)
}

// ---- 异步消息 ----

type playlistsMsg struct {
	gen   uint64
	items []kugou.Playlist
	err   error
}

type playlistSongsMsg struct {
	gen     uint64
	page    int
	songs   []kugou.Song
	hasMore bool
	err     error
}

type playlistMetaMsg struct {
	gen      uint64
	playlist kugou.Playlist
	err      error
}

type addSongMsg struct {
	playlistID   string
	playlistName string
	song         kugou.Song
	err          error
}

type removeSongMsg struct {
	index int
	hash  string
	file  string
	err   error
}

// ---- 请求命令 ----

func playlistsCmd(api kugou.MusicAPI, gen uint64) tea.Cmd {
	return func() tea.Msg {
		items, err := api.Playlists(context.Background())
		return playlistsMsg{gen: gen, items: items, err: err}
	}
}

func playlistSongsCmd(api kugou.MusicAPI, pl kugou.Playlist, page int, gen uint64) tea.Cmd {
	return func() tea.Msg {
		songs, hasMore, err := api.PlaylistSongs(context.Background(), pl, page)
		return playlistSongsMsg{gen: gen, page: page, songs: songs, hasMore: hasMore, err: err}
	}
}

func playlistMetaCmd(api kugou.MusicAPI, pl kugou.Playlist, gen uint64) tea.Cmd {
	detailAPI, ok := api.(playlistDetailsAPI)
	if !ok {
		return nil
	}
	return func() tea.Msg {
		items, err := detailAPI.PlaylistDetails(context.Background(), []string{pl.ID})
		if err != nil {
			return playlistMetaMsg{gen: gen, err: err}
		}
		for _, item := range items {
			if item.ID == pl.ID || (pl.ID == "" && item.Name == pl.Name) {
				return playlistMetaMsg{gen: gen, playlist: item}
			}
		}
		return playlistMetaMsg{gen: gen}
	}
}

func addSongCmd(api kugou.MusicAPI, target kugou.Playlist, song kugou.Song) tea.Cmd {
	return func() tea.Msg {
		err := api.AddSongs(context.Background(), target.ListID, []kugou.Song{song})
		return addSongMsg{playlistID: target.ID, playlistName: target.Name, song: song, err: err}
	}
}

func removeSongCmd(api kugou.MusicAPI, pl kugou.Playlist, song kugou.Song, index int) tea.Cmd {
	return func() tea.Msg {
		err := api.RemoveSongs(context.Background(), pl.ListID, []kugou.Song{song})
		return removeSongMsg{index: index, hash: song.Hash, file: song.FileID, err: err}
	}
}

// pageEntryCmd 在切入歌单/账号页时按需发起首次加载。
func (m *Model) pageEntryCmd() tea.Cmd {
	switch m.page {
	case PageFM:
		// 进入即拉取并自动起播；已在播放/调频中则保留当前会话。
		if m.api == nil || m.auth == authLoggedOut || m.fm.loading {
			return nil
		}
		if m.fm.active && m.fm.hasCurrent {
			// 从其他页返回时按 FM 卡片尺寸重新取封面。
			return m.refreshCover(m.nowSong)
		}
		return m.tuneFM()
	case PagePlaylists:
		if m.api == nil || m.playlistsLoaded || m.playlistsLoading || m.auth == authLoggedOut {
			return nil
		}
		return m.reloadPlaylists()
	case PageExplore:
		return m.exploreEntryCmd()
	case PageAccount:
		var cmds []tea.Cmd
		if m.accountsStore != nil && !m.accounts.loaded && !m.accounts.loading {
			cmds = append(cmds, m.reloadAccounts())
		}
		if m.api != nil && !m.profile.loaded && !m.profile.loading && m.auth != authLoggedOut {
			cmds = append(cmds, m.reloadProfile())
		}
		if m.auth == authLoggedIn && m.vipSupported() && !m.vip.loaded && !m.vip.loading {
			cmds = append(cmds, m.reloadVIP())
		}
		return tea.Batch(cmds...)
	}
	return nil
}

// openSelectedPlaylist 打开列表中的选中歌单。
func (m *Model) openSelectedPlaylist() tea.Cmd {
	st := m.contentState()
	if st.sel < 0 || st.sel >= len(m.playlists) {
		m.status = "当前没有可打开的歌单 · r 刷新"
		return nil
	}
	return m.openPlaylist(m.playlists[st.sel])
}

// ---- 我的歌单列表 ----

// reloadPlaylists 重新拉取我的歌单；旧代次回包会被丢弃。
func (m *Model) reloadPlaylists() tea.Cmd {
	if m.api == nil {
		m.status = "数据服务未接入 · 无法加载我的歌单"
		return nil
	}
	m.playlistsGen++
	m.playlistsLoading = true
	m.playlistsLoaded = false
	m.playlistsErr = nil
	return playlistsCmd(m.api, m.playlistsGen)
}

func (m *Model) onPlaylistsMsg(msg playlistsMsg) {
	if msg.gen != m.playlistsGen {
		return
	}
	m.playlistsLoading = false
	m.playlistsLoaded = true
	if msg.err != nil {
		if errors.Is(msg.err, kugou.ErrNotLoggedIn) {
			m.auth = authLoggedOut
			m.playlists = nil
			m.playlistsErr = nil
			if m.page == PagePlaylists {
				m.status = "需要登录后才能查看我的歌单 · F5 扫码 · 8 账号页"
			}
			return
		}
		m.playlistsErr = msg.err
		if m.page == PagePlaylists {
			m.status = "加载我的歌单失败：" + errReason(msg.err) + " · 按 r 重试"
		}
		return
	}
	m.playlistsErr = nil
	m.playlists = msg.items
	if m.page == PagePlaylists && !m.detail {
		switch {
		case len(m.playlists) == 0:
			if m.playlistCreateSupported() {
				m.status = "暂无歌单 · n 新建歌单 · 去搜索收藏一个 · / 搜索"
			} else {
				m.status = "暂无歌单 · 去搜索收藏一个 · / 搜索"
			}
		default:
			m.status = fmt.Sprintf("我的歌单 · 共 %d 个 · %s", len(m.playlists), m.playlistManageHint())
		}
	}
	m.clampContent(m.contentInnerHeight())
}

// ---- 歌单详情 ----

// openPlaylist 打开歌单详情：记录来源页位置，清空详情选中，发出第一页请求。
func (m *Model) openPlaylist(pl kugou.Playlist) tea.Cmd {
	if m.detail {
		return nil
	}
	m.pushBack()
	m.detail = true
	if m.page == PageExplore {
		m.sub = subPlaylist
	}
	m.focus = FocusContent
	m.setContentState(contentState{})

	m.detailState.gen++
	gen := m.detailState.gen
	m.detailState = playlistDetail{
		playlist: pl,
		loading:  true,
		gen:      gen,
	}
	m.status = "正在打开歌单「" + pl.Name + "」…"
	sortCmd := m.beginSortState()
	return tea.Batch(
		playlistSongsCmd(m.api, pl, 1, gen),
		playlistMetaCmd(m.api, pl, gen),
		sortCmd,
	)
}

// reloadDetail 重新拉取详情第一页（r 重试），同时重新读取排序状态与 list_ver。
func (m *Model) reloadDetail() tea.Cmd {
	if !m.inPlaylistDetail() {
		return nil
	}
	m.detailState.gen++
	gen := m.detailState.gen
	m.detailState.loading = true
	m.detailState.loadingMore = false
	m.detailState.err = nil
	sortCmd := m.beginSortState()
	return tea.Batch(playlistSongsCmd(m.api, m.detailState.playlist, 1, gen), sortCmd)
}

// maybeLoadMore 在选中项到达底部且还有下一页时发请求；探索根栏目与二级页
// 各自维护分页状态。
func (m *Model) maybeLoadMore() tea.Cmd {
	if m.page == PageSearch {
		return m.maybeLoadSearchMore()
	}
	if m.page == PageExplore {
		if m.sub == subNone {
			if m.explore.section == explorePlaylists {
				return m.maybeLoadExplorePlaylists()
			}
			return nil
		}
		switch m.sub {
		case subChart:
			return m.maybeLoadChartMore()
		case subArtist:
			if m.artistPage.tab == 1 {
				return m.maybeLoadArtistAlbumsMore()
			}
			return m.maybeLoadArtistSongsMore()
		case subAlbum:
			return m.maybeLoadAlbumMore()
		}
		return nil
	}
	if !m.inPlaylistDetail() {
		return nil
	}
	d := &m.detailState
	if !d.hasMore || d.loading || d.loadingMore {
		return nil
	}
	st := m.contentState()
	if st.sel < len(d.songs)-1 {
		return nil
	}
	d.gen++
	d.loadingMore = true
	d.err = nil
	m.status = fmt.Sprintf("正在加载第 %d 页…", d.page+1)
	return playlistSongsCmd(m.api, d.playlist, d.page+1, d.gen)
}

func (m *Model) onPlaylistSongsMsg(msg playlistSongsMsg) tea.Cmd {
	if msg.gen != m.detailState.gen || !m.inPlaylistDetail() {
		return nil
	}
	d := &m.detailState
	if msg.page <= 1 {
		d.loading = false
		d.err = msg.err
		if msg.err != nil {
			if errors.Is(msg.err, kugou.ErrNotLoggedIn) {
				m.auth = authLoggedOut
			}
			m.status = "加载歌单歌曲失败：" + errReason(msg.err) + " · 按 r 重试"
			return nil
		}
		d.songs = msg.songs
		d.page = 1
		d.hasMore = msg.hasMore
		m.seedLiked(msg.songs)
		m.setContentState(contentState{})
		status := fmt.Sprintf("「%s」· 共 %d 首", d.playlist.Name, len(d.songs))
		if notice := m.playlistSortOpenNotice(); notice != "" {
			status += " · " + notice
		}
		m.status = status + " · Enter 播放 · x 删除 · c 收藏 · f 加入其他歌单"
		m.clampContent(m.contentInnerHeight())
		return nil
	}

	d.loadingMore = false
	if msg.err != nil {
		d.err = msg.err
		m.status = "加载更多失败：" + errReason(msg.err) + " · 滚到底或 PgDn 重试"
		return nil
	}
	d.err = nil
	d.songs = append(d.songs, msg.songs...)
	m.seedLiked(msg.songs)
	d.page = msg.page
	d.hasMore = msg.hasMore
	m.clampContent(m.contentInnerHeight())
	if d.hasMore {
		m.status = fmt.Sprintf("已加载 %d 首 · 继续下滚加载下一页", len(d.songs))
	} else {
		m.status = fmt.Sprintf("已加载全部 %d 首", len(d.songs))
	}
	return nil
}

func (m *Model) onPlaylistMetaMsg(msg playlistMetaMsg) {
	if msg.gen != m.detailState.gen || msg.err != nil || !m.inPlaylistDetail() {
		return
	}
	if msg.playlist.Name == "" {
		return
	}
	// 只刷新元信息，保留列表来源与曲目数；曲目数以实际加载为准。
	pl := msg.playlist
	if pl.Count <= 0 {
		pl.Count = m.detailState.playlist.Count
	}
	m.detailState.playlist.Name = pl.Name
	m.detailState.playlist.CoverURL = pl.CoverURL
	m.detailState.playlist.Count = pl.Count
	m.replacePlaylistMeta(pl)
}

func (m *Model) replacePlaylistMeta(pl kugou.Playlist) {
	for i := range m.playlists {
		if m.playlists[i].ID != pl.ID || pl.ID == "" {
			continue
		}
		if pl.Name != "" {
			m.playlists[i].Name = pl.Name
		}
		if pl.Count > 0 {
			m.playlists[i].Count = pl.Count
		}
		if pl.CoverURL != "" {
			m.playlists[i].CoverURL = pl.CoverURL
		}
	}
}

// detailCount 返回歌单标称曲目数；未返回时退化为已加载条数。
func (m Model) detailCount() int {
	if m.detailState.playlist.Count > 0 {
		return m.detailState.playlist.Count
	}
	return len(m.detailState.songs)
}

// detailSelectedSong 返回详情内选中歌曲在 songs 中的下标与歌曲。
func (m Model) detailSelected() (kugou.Song, int, bool) {
	if !m.inPlaylistDetail() {
		return kugou.Song{}, 0, false
	}
	idx := m.contentState().sel
	if idx < 0 || idx >= len(m.detailState.songs) {
		return kugou.Song{}, 0, false
	}
	return m.detailState.songs[idx], idx, true
}

// ---- 删除曲目 ----

// requestRemoveSong 打开二次确认弹窗，确认后才发写请求。
func (m *Model) requestRemoveSong() {
	song, idx, ok := m.detailSelected()
	if !ok {
		m.status = "当前没有可删除的曲目"
		return
	}
	if m.api == nil {
		m.status = "删除曲目需要登录 · F5 扫码"
		return
	}
	if m.auth == authLoggedOut {
		m.pushModal(newLoginModal("删除歌单曲目需要登录。"))
		m.status = "需要登录后才能删除曲目 · F5 扫码"
		return
	}
	m.pushModal(Modal{
		Kind:  ModalDeleteSong,
		Title: "删除曲目",
		Text:  songLabel(song),
		Index: idx,
		Hash:  song.Hash,
		Focus: 0,
	})
}

func (m *Model) confirmRemoveSong() tea.Cmd {
	top := m.modals[len(m.modals)-1]
	m.modals = m.modals[:len(m.modals)-1]
	// 只删除确认时选中的那一条：用下标定位，并要求 Hash 仍一致，
	// 这样重名曲目不会被按 hash 全部误删。
	idx := top.Index
	if idx < 0 || idx >= len(m.detailState.songs) || m.detailState.songs[idx].Hash != top.Hash {
		m.status = "曲目已变化，删除已取消 · 请重新选择"
		return nil
	}
	song := m.detailState.songs[idx]
	m.status = "正在从歌单删除：" + songLabel(song) + "…"
	return removeSongCmd(m.api, m.detailState.playlist, song, idx)
}

func (m *Model) onRemoveSongMsg(msg removeSongMsg) tea.Cmd {
	d := &m.detailState
	idx := -1
	for i := range d.songs {
		if d.songs[i].Hash != msg.hash {
			continue
		}
		if msg.file != "" && d.songs[i].FileID != msg.file {
			continue
		}
		if i == msg.index {
			idx = i
			break
		}
		if idx < 0 {
			idx = i
		}
	}
	if msg.err != nil {
		if errors.Is(msg.err, kugou.ErrNotLoggedIn) {
			m.auth = authLoggedOut
			m.pushModal(newLoginModal("删除歌单曲目需要登录。"))
		}
		m.status = "删除失败：" + errReason(msg.err) + " · 曲目未改动，可再按 x 重试"
		return nil
	}
	if idx < 0 {
		m.status = "删除请求已成功，但本地列表已更新 · 按 r 刷新歌单"
		return nil
	}
	song := d.songs[idx]
	d.songs = append(d.songs[:idx], d.songs[idx+1:]...)
	if d.playlist.Count > 0 {
		d.playlist.Count--
	}
	for i := range m.playlists {
		if m.playlists[i].ID == d.playlist.ID && m.playlists[i].Count > 0 {
			m.playlists[i].Count--
			break
		}
	}
	m.clampContent(m.contentInnerHeight())
	m.status = "已从歌单删除：" + songLabel(song)
	if d.hasMore && len(d.songs) > 0 {
		return m.maybeLoadMore()
	}
	return nil
}

// ---- 加入其他歌单 ----

// pickerTargets 返回可加入的歌单（排除当前歌单与缺少 listid 的项）。
func (m Model) pickerTargets() []kugou.Playlist {
	out := make([]kugou.Playlist, 0, len(m.playlists))
	for _, pl := range m.playlists {
		if pl.ListID == "" {
			continue
		}
		if m.detail && pl.ID == m.detailState.playlist.ID {
			continue
		}
		out = append(out, pl)
	}
	return out
}

func (m *Model) openPlaylistPicker() {
	song, idx, ok := m.detailSelected()
	if !ok {
		m.status = "当前没有可加入歌单的曲目"
		return
	}
	if m.api == nil {
		m.status = "加入歌单需要登录 · F5 扫码"
		return
	}
	if m.auth == authLoggedOut {
		m.pushModal(newLoginModal("加入歌单需要登录。"))
		m.status = "需要登录后才能加入歌单 · F5 扫码"
		return
	}
	targets := m.pickerTargets()
	if len(targets) == 0 {
		m.status = "没有其他可加入的歌单 · 先在搜索页收藏歌单"
		return
	}
	m.pushModal(Modal{
		Kind:   ModalPlaylistPick,
		Title:  "加入歌单",
		Text:   songLabel(song),
		Index:  idx,
		Hash:   song.Hash,
		Picker: 0,
		Focus:  0,
	})
}

func (m *Model) confirmPlaylistPick() tea.Cmd {
	top := m.modals[len(m.modals)-1]
	m.modals = m.modals[:len(m.modals)-1]
	var song kugou.Song
	if top.Index >= 0 && top.Index < len(m.detailState.songs) && m.detailState.songs[top.Index].Hash == top.Hash {
		song = m.detailState.songs[top.Index]
	} else if top.Song.Hash != "" && top.Song.Hash == top.Hash {
		// 从播放队列发起：曲目不在详情列表里，直接使用弹窗保存的曲目。
		song = top.Song
	} else {
		m.status = "曲目已变化，加入歌单已取消"
		return nil
	}
	targets := m.pickerTargets()
	if len(targets) == 0 {
		m.status = "没有其他可加入的歌单"
		return nil
	}
	sel := top.Picker
	if sel < 0 || sel >= len(targets) {
		sel = 0
	}
	target := targets[sel]
	if m.detail && target.ID == m.detailState.playlist.ID {
		m.status = "不能把曲目加入当前歌单"
		return nil
	}
	m.status = "正在加入歌单「" + target.Name + "」…"
	return addSongCmd(m.api, target, song)
}

func (m *Model) onAddSongMsg(msg addSongMsg) {
	if msg.err != nil {
		if errors.Is(msg.err, kugou.ErrNotLoggedIn) {
			m.auth = authLoggedOut
			m.pushModal(newLoginModal("加入歌单需要登录。"))
		}
		m.status = "加入歌单「" + msg.playlistName + "」失败：" + errReason(msg.err) + " · 可再按 f 重试"
		return
	}
	for i := range m.playlists {
		if m.playlists[i].ID == msg.playlistID {
			m.playlists[i].Count++
			break
		}
	}
	m.status = "已加入歌单「" + msg.playlistName + "」：" + songLabel(msg.song)
}
