package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
	"github.com/rinnki-L/kgo-tui/internal/player"
)

// authState 记录登录态可信度。nil API 视为数据服务不可用。
type authState int

const (
	authUnknown authState = iota
	authLoggedIn
	authLoggedOut
	authUnavailable
)

// dailyState 是每日推荐页的数据与加载态。
type dailyState struct {
	songs   []kugou.Song
	loading bool
	err     error
}

// searchKind 是搜索页当前展示的结果类型。
type searchKind int

const (
	searchKindSongs searchKind = iota
	searchKindPlaylists
	searchKindAlbums
	searchKindArtists
)

// searchState 是搜索页四类结果的数据与加载态。歌曲/歌单沿用 v1 两类的
// 第一页行为；专辑/歌手支持滚动到底分页，分页只追加不重排。
type searchState struct {
	kind searchKind

	songs     []kugou.Song
	playlists []kugou.Playlist
	albums    []kugou.AlbumHit
	artists   []kugou.ArtistHit

	// songsTotal 是上游命中的歌曲总数；0 表示上游未返回可用总数。
	songsTotal int

	songsLoading, playlistsLoading bool
	songsDone, playlistsDone       bool
	songsErr, playlistsErr         error

	albumsSupported, artistsSupported     bool
	albumsLoading, artistsLoading         bool
	albumsDone, artistsDone               bool
	albumsErr, artistsErr                 error
	albumsPage, artistsPage               int
	albumsMore, artistsMore               bool
	albumsLoadingMore, artistsLoadingMore bool

	// kindPinned 表示用户手动按过 v，此后不再自动切到其他结果类型。
	kindPinned bool
}

// ---- 异步消息：全部带代次，Update 里比对后丢弃过期结果 ----

type dailyMsg struct {
	gen   uint64
	songs []kugou.Song
	err   error
}

type searchSongsMsg struct {
	gen     uint64
	keyword string
	songs   []kugou.Song
	total   int
	hasMore bool
	err     error
}

type searchPlaylistsMsg struct {
	gen       uint64
	keyword   string
	playlists []kugou.Playlist
	hasMore   bool
	err       error
}

type playResultMsg struct {
	gen  uint64
	song kugou.Song
	err  error
}

// trackEndMsg 是一次自然播完推进队列的结果。
type trackEndMsg struct {
	gen      uint64
	song     kugou.Song
	advanced bool
	err      error
}

type favoriteMsg struct {
	hash  string
	liked bool
	err   error
}

// ---- 请求命令 ----

func dailyCmd(api kugou.MusicAPI, gen uint64) tea.Cmd {
	return func() tea.Msg {
		songs, err := api.DailySongs(context.Background())
		return dailyMsg{gen: gen, songs: songs, err: err}
	}
}

// songSearchWithTotal 是 kugou.Client 额外导出的带总数搜索。MusicAPI 保持
// 既有签名，TUI 用窄接口可选调用；未实现的假实现回退到 Search。
type songSearchWithTotal interface {
	SearchWithTotal(ctx context.Context, keyword string, page int) (songs []kugou.Song, total int, hasMore bool, err error)
}

func searchSongsCmd(api kugou.MusicAPI, keyword string, gen uint64) tea.Cmd {
	return func() tea.Msg {
		if searchAPI, ok := api.(songSearchWithTotal); ok {
			songs, total, hasMore, err := searchAPI.SearchWithTotal(context.Background(), keyword, 1)
			return searchSongsMsg{gen: gen, keyword: keyword, songs: songs, total: total, hasMore: hasMore, err: err}
		}
		songs, hasMore, err := api.Search(context.Background(), keyword, 1)
		return searchSongsMsg{gen: gen, keyword: keyword, songs: songs, hasMore: hasMore, err: err}
	}
}

func searchPlaylistsCmd(api kugou.MusicAPI, keyword string, gen uint64) tea.Cmd {
	return func() tea.Msg {
		playlists, hasMore, err := api.SearchPlaylists(context.Background(), keyword, 1)
		return searchPlaylistsMsg{gen: gen, keyword: keyword, playlists: playlists, hasMore: hasMore, err: err}
	}
}

func favoriteCmd(api kugou.MusicAPI, song kugou.Song, liked bool) tea.Cmd {
	return func() tea.Msg {
		err := api.Favorite(context.Background(), song, liked)
		return favoriteMsg{hash: song.Hash, liked: liked, err: err}
	}
}

// ---- 列表数据访问 ----

// listCount 返回当前页真实可选条目数；0 表示不是列表页，渲染状态页。
func (m Model) listCount() int {
	switch m.page {
	case PageDaily:
		return len(m.daily.songs)
	case PageSearch:
		switch m.search.kind {
		case searchKindSongs:
			return len(m.search.songs)
		case searchKindPlaylists:
			return len(m.search.playlists)
		case searchKindAlbums:
			return len(m.search.albums)
		case searchKindArtists:
			return len(m.search.artists)
		}
		return 0
	case PageAccount:
		if m.historyOpen {
			return len(m.history.songs)
		}
	case PagePlaylists:
		if m.detail {
			return len(m.detailState.songs)
		}
		return len(m.playlists)
	case PageExplore:
		if m.sub != subNone {
			return m.secondaryCount()
		}
		return m.exploreSectionCount()
	case PageQueue:
		if m.queue != nil {
			return m.queue.Len()
		}
	}
	return 0
}

// currentSongs 返回当前页可播放的歌曲列表（歌单结果没有歌曲）。
func (m Model) currentSongs() []kugou.Song {
	switch m.page {
	case PageDaily:
		return m.daily.songs
	case PageSearch:
		if m.search.kind == searchKindSongs {
			return m.search.songs
		}
	case PageAccount:
		if m.historyOpen {
			return m.history.songs
		}
	case PagePlaylists:
		if m.detail {
			return m.detailState.songs
		}
	case PageExplore:
		return m.secondarySongs()
	case PageQueue:
		if m.queue != nil {
			return m.queue.List()
		}
	}
	return nil
}

func (m Model) selectedSong() (kugou.Song, bool) {
	songs := m.currentSongs()
	st := m.contentState()
	if st.sel < 0 || st.sel >= len(songs) {
		return kugou.Song{}, false
	}
	return songs[st.sel], true
}

func songLabel(s kugou.Song) string {
	artist := artistLine(s)
	if artist == "" {
		return s.Title
	}
	return s.Title + " — " + artist
}

func artistLine(s kugou.Song) string {
	return strings.Join(s.Artists, " / ")
}

// errReason 把哨兵错误翻译成用户能看懂的原因。顺序固定：限流 → 登录态 →
// 版权/会员 → 地址过期 → 网络 → 兜底。兜底绝不回显 err.Error()，技术细节
// 只进日志（见 cmd/kgo-tui 的脱敏日志）。
func errReason(err error) string {
	switch {
	case err == nil:
		return ""
	case isRateLimited(err):
		return "操作过于频繁，请稍后再试"
	case errors.Is(err, kugou.ErrNotLoggedIn):
		return "未登录"
	case errors.Is(err, kugou.ErrNoCopyright):
		return "无版权"
	case errors.Is(err, kugou.ErrVIPOnly):
		return "需要 VIP"
	case errors.Is(err, kugou.ErrURLExpired):
		return "播放地址已过期"
	case errors.Is(err, kugou.ErrQualityUnavailable):
		return "该曲不支持所选音质"
	case errors.Is(err, kugou.ErrNetwork):
		return "网络失败"
	default:
		return "请求失败"
	}
}

// isRateLimited 识别上游限流。kugou 把 HTTP 429 包装成 ErrNetwork 且没有
// 独立哨兵（边界内不改 errors.go），因此按上游稳定文案判断。
func isRateLimited(err error) bool {
	text := strings.ToLower(err.Error())
	if strings.Contains(text, "http 429") || strings.Contains(text, "too many requests") {
		return true
	}
	return strings.Contains(err.Error(), "频繁")
}

// ---- 每日推荐 ----

// reloadDaily 发起一次新的每日推荐请求；旧代次回包会被丢弃。
func (m *Model) reloadDaily() tea.Cmd {
	if m.api == nil {
		m.status = "数据服务未接入 · 无法加载每日推荐"
		return nil
	}
	m.dailyGen++
	m.daily.loading = true
	m.daily.err = nil
	return dailyCmd(m.api, m.dailyGen)
}

func (m *Model) onDailyMsg(msg dailyMsg) tea.Cmd {
	if msg.gen != m.dailyGen {
		return nil // 过期回包，丢弃
	}
	m.daily.loading = false

	if msg.err != nil {
		if errors.Is(msg.err, kugou.ErrNotLoggedIn) {
			m.auth = authLoggedOut
			m.daily.songs = nil
			m.daily.err = nil
			if m.page == PageDaily {
				m.status = "需要登录后才能加载每日推荐 · F5 扫码 · 8 账号页"
			}
			return nil
		}
		m.daily.err = msg.err
		if m.page == PageDaily {
			if len(m.daily.songs) == 0 {
				m.status = "加载每日推荐失败：" + errReason(msg.err) + " · 按 r 重试"
			} else {
				m.status = "加载失败，已保留上一份推荐 · 按 r 重试"
			}
		}
		return nil
	}

	// 数据成功只代表接口可用，不代表已登录：登录态由显式注入或
	// 登录成功/资料成功/退出登录维护，这里不再改 m.auth。
	m.daily.err = nil
	m.daily.songs = msg.songs
	m.seedLiked(msg.songs)
	if m.page == PageDaily {
		switch {
		case len(m.daily.songs) == 0:
			m.status = "暂无推荐歌曲 · 按 r 重新加载 · / 搜索"
		case m.auth == authLoggedOut:
			m.status = "未登录 · 可浏览公开推荐 · F5 扫码登录"
		case m.searchQuery == "":
			m.status = fmt.Sprintf("每日推荐 · 共 %d 首 · Enter 播放 · c 收藏 · a 下一首", len(m.daily.songs))
		}
	}
	m.clampContent(m.contentInnerHeight())
	return nil
}

// ---- 搜索 ----

// submitSearch 提交当前 searchQuery；空关键词不发请求。
func (m *Model) submitSearch() tea.Cmd {
	q := strings.TrimSpace(m.searchQuery)
	if q == "" {
		m.status = "请输入搜索关键词"
		return nil
	}
	m.searchQuery = q
	// 新查询丢弃旧的二级页返回栈，避免 Esc 弹回搜索页自身。
	m.backDepth = 0

	m.searchGen++
	gen := m.searchGen
	m.search = searchState{
		kind:             searchKindSongs,
		songsLoading:     true,
		playlistsLoading: true,
	}
	m.setContentState(contentState{})

	if m.api == nil {
		m.search.songsLoading = false
		m.search.playlistsLoading = false
		m.search.songsDone = true
		m.search.playlistsDone = true
		m.status = "搜索不可用：数据服务未接入 · F5 登录"
		return nil
	}

	m.status = "正在搜索「" + q + "」…"
	if cmd := m.startComplexOrCategorySearch(q, gen); cmd != nil {
		return cmd
	}
	return m.startCategorySearch(q, gen)
}

// rerunSearch 由 r 触发：重新执行上次查询，不切换页面。
func (m *Model) rerunSearch() tea.Cmd {
	if m.searchQuery == "" {
		m.status = "请按 / 输入搜索关键词"
		return nil
	}
	return m.submitSearch()
}

func (m *Model) onSearchSongsMsg(msg searchSongsMsg) {
	if msg.gen != m.searchGen {
		return
	}
	m.search.songsLoading = false
	m.search.songsDone = true
	m.search.songsErr = msg.err
	m.search.songs = msg.songs
	m.search.songsTotal = msg.total
	m.seedLiked(msg.songs)
	m.afterSearchResult()
}

func (m *Model) onSearchPlaylistsMsg(msg searchPlaylistsMsg) {
	if msg.gen != m.searchGen {
		return
	}
	m.search.playlistsLoading = false
	m.search.playlistsDone = true
	m.search.playlistsErr = msg.err
	m.search.playlists = msg.playlists
	m.afterSearchResult()
}

func (m *Model) afterSearchResult() {
	allDone := m.search.songsDone && m.search.playlistsDone &&
		(!m.search.albumsSupported || m.search.albumsDone) &&
		(!m.search.artistsSupported || m.search.artistsDone)
	// 只有一类结果时自动切到该类型；用户按过 v 后尊重用户选择。
	if !m.search.kindPinned && allDone && m.search.songsErr == nil {
		var only searchKind = -1
		count := 0
		nonEmpty := func(kind searchKind, n int) {
			if n > 0 {
				count++
				only = kind
			}
		}
		nonEmpty(searchKindSongs, len(m.search.songs))
		nonEmpty(searchKindPlaylists, len(m.search.playlists))
		if m.search.albumsSupported {
			nonEmpty(searchKindAlbums, len(m.search.albums))
		}
		if m.search.artistsSupported {
			nonEmpty(searchKindArtists, len(m.search.artists))
		}
		if count == 1 && only != m.search.kind {
			m.search.kind = only
			m.setContentState(contentState{})
		}
	}
	m.clampContent(m.contentInnerHeight())
	if m.page == PageSearch {
		m.status = m.searchStatus()
	}
}

func (m *Model) searchStatus() string {
	s := &m.search
	if s.kind == searchKindPlaylists {
		return m.searchPlaylistStatus()
	}
	if s.kind == searchKindAlbums || s.kind == searchKindArtists {
		return m.searchEnhancedStatus(s.kind)
	}
	switch {
	case s.songsLoading || s.playlistsLoading || s.albumsLoading || s.artistsLoading:
		return "正在搜索「" + m.searchQuery + "」…"
	case s.songsErr != nil && s.playlistsErr != nil &&
		(!s.albumsSupported || s.albumsErr != nil) &&
		(!s.artistsSupported || s.artistsErr != nil):
		return "搜索失败：" + errReason(s.songsErr) + " · 按 r 重试"
	case s.songsErr != nil:
		return fmt.Sprintf("歌曲搜索失败 · 歌单 %s · 按 r 重试", m.searchPlaylistCountLabel())
	case s.playlistsErr != nil:
		return fmt.Sprintf("找到歌曲 %s · 歌单搜索失败 · 按 r 重试", m.searchSongCountLabel())
	case len(s.songs) == 0 && len(s.playlists) == 0 &&
		(!s.albumsSupported || len(s.albums) == 0) &&
		(!s.artistsSupported || len(s.artists) == 0):
		return "没有找到「" + m.searchQuery + "」· 按 / 重新搜索"
	default:
		base := fmt.Sprintf("找到歌曲 %s · 歌单 %s", m.searchSongCountLabel(), m.searchPlaylistCountLabel())
		if s.albumsSupported {
			base += " · 专辑 " + m.searchAlbumCountLabel()
		}
		if s.artistsSupported {
			base += " · 歌手 " + m.searchArtistCountLabel()
		}
		switch {
		case s.albumsSupported || s.artistsSupported:
			return base + "（v 切换类型）"
		default:
			return base + "（按 v 切换）"
		}
	}
}

// searchPlaylistStatus 是歌单结果类型的状态文案；收藏入口只在数据源支持时出现。
func (m *Model) searchPlaylistStatus() string {
	s := &m.search
	switch {
	case s.playlistsLoading:
		return "正在搜索歌单「" + m.searchQuery + "」…"
	case s.playlistsErr != nil && len(s.playlists) == 0:
		return "歌单搜索失败：" + errReason(s.playlistsErr) + " · 按 r 重试"
	case len(s.playlists) == 0:
		return "没有找到匹配的歌单「" + m.searchQuery + "」· / 重新搜索"
	}
	hint := "v 切回歌曲"
	if m.playlistCollectSupported() {
		hint = "c 收藏/取消收藏 · " + hint
	}
	return fmt.Sprintf("歌单 %s · %s · / 重新搜索", m.searchPlaylistCountLabel(), hint)
}

// searchEnhancedStatus 生成专辑/歌手结果类型的状态文案。三类只在对应
// 窄接口可用时出现；失败不掩盖其他类型已取得的结果。
func (m *Model) searchEnhancedStatus(kind searchKind) string {
	s := &m.search
	if kind == searchKindAlbums {
		switch {
		case s.albumsLoading:
			return "正在搜索专辑「" + m.searchQuery + "」…"
		case s.albumsErr != nil && len(s.albums) == 0:
			return "搜索专辑失败：" + errReason(s.albumsErr) + " · 按 r 重试"
		case len(s.albums) == 0:
			return "没有找到匹配的专辑「" + m.searchQuery + "」· v 切换类型 · / 重新搜索"
		default:
			return "找到专辑 " + m.searchAlbumCountLabel() + " · Enter 打开 · v 切换类型"
		}
	}
	switch {
	case s.artistsLoading:
		return "正在搜索歌手「" + m.searchQuery + "」…"
	case s.artistsErr != nil && len(s.artists) == 0:
		return "搜索歌手失败：" + errReason(s.artistsErr) + " · 按 r 重试"
	case len(s.artists) == 0:
		return "没有找到匹配的歌手「" + m.searchQuery + "」· v 切换类型 · / 重新搜索"
	default:
		return "找到歌手 " + m.searchArtistCountLabel() + " · Enter 打开 · v 切换类型"
	}
}

// searchSongCountLabel 优先用上游总数；没有总数时明确标注只统计本页。
func (m Model) searchSongCountLabel() string {
	if m.search.songsTotal > 0 {
		return fmt.Sprintf("共 %d 首", m.search.songsTotal)
	}
	return fmt.Sprintf("本页 %d 首", len(m.search.songs))
}

// searchPlaylistCountLabel 歌单接口未提供总数，始终标注本页。
func (m Model) searchPlaylistCountLabel() string {
	return fmt.Sprintf("本页 %d 个", len(m.search.playlists))
}

func (m Model) searchAlbumCountLabel() string {
	if m.search.albumsPage > 1 {
		return fmt.Sprintf("已加载 %d 张", len(m.search.albums))
	}
	return fmt.Sprintf("本页 %d 张", len(m.search.albums))
}

func (m Model) searchArtistCountLabel() string {
	if m.search.artistsPage > 1 {
		return fmt.Sprintf("已加载 %d 位", len(m.search.artists))
	}
	return fmt.Sprintf("本页 %d 位", len(m.search.artists))
}

// toggleSearchKind 在歌曲/歌单/专辑/歌手间循环，并重置该视图的选中位置。
// 未接入专辑/歌手窄接口的数据源只循环歌曲/歌单，保持 v1 行为。
func (m *Model) toggleSearchKind() {
	m.cycleSearchKind(1)
}

// cycleSearchKind 按 delta 前进/后退结果类型；] 与 v 前进，[ 后退。
func (m *Model) cycleSearchKind(delta int) {
	if m.searchQuery == "" {
		m.status = "请按 / 输入搜索关键词"
		return
	}
	kinds := []searchKind{searchKindSongs, searchKindPlaylists}
	if m.search.albumsSupported {
		kinds = append(kinds, searchKindAlbums)
	}
	if m.search.artistsSupported {
		kinds = append(kinds, searchKindArtists)
	}
	next := searchKindSongs
	for i, kind := range kinds {
		if kind == m.search.kind {
			next = kinds[(i+delta+len(kinds))%len(kinds)]
			break
		}
	}
	m.search.kind = next
	m.search.kindPinned = true
	m.setContentState(contentState{})
	m.clampContent(m.contentInnerHeight())
	m.status = m.searchStatus()
}

// ---- 播放与队列上下文 ----

// prepareQueue 把当前 API、音质与播放器接到队列回调上。回调在 tea.Cmd
// goroutine 里执行，Update 不参与网络或解码。
func (m *Model) prepareQueue() {
	if m.queue == nil {
		m.queue = player.NewQueue()
	}
	q := m.queue
	pb := m.playback
	api := m.api
	quality := m.quality
	sourceFn := m.queueSourceFn
	q.SetSource(func(ctx context.Context, song kugou.Song) (kugou.AudioSource, error) {
		if sourceFn != nil {
			return sourceFn(ctx, song)
		}
		if api == nil {
			return kugou.AudioSource{}, errors.New("数据服务未接入")
		}
		return fetchPlaybackSource(ctx, api, song, quality, m.qualityFallback)
	})
	q.SetPlay(func(ctx context.Context, song kugou.Song, src kugou.AudioSource) error {
		if pb == nil {
			return nil
		}
		if err := pb.Load(ctx, src); err != nil {
			return err
		}
		return pb.Play()
	})
	q.SetStop(func() {
		if pb != nil {
			_ = pb.Pause()
		}
	})
}

// replaceQueueAt 用列表原序整体替换队列，并把当前项定位到 idx。
// 随机开关只在内部遍历顺序上生效，不改变这里传入的原始顺序。
func (m *Model) replaceQueueAt(songs []kugou.Song, idx int) {
	if m.queue == nil {
		return
	}
	q := m.queue
	shuffle := q.Shuffle()
	if shuffle {
		q.SetShuffle(false)
	}
	q.Replace(songs)
	for i := 0; i < idx; i++ {
		if _, ok := q.Next(); !ok {
			break
		}
	}
	if shuffle {
		q.SetShuffle(true)
	}
}

// queuePlayCmd 让真实队列取链并起播当前项；失败不移动队列。
func queuePlayCmd(q *player.Queue, song kugou.Song, gen uint64) tea.Cmd {
	return func() tea.Msg {
		err := q.PlayCurrent(context.Background())
		return playResultMsg{gen: gen, song: song, err: err}
	}
}

// playSelected 从当前列表起播；整单作为队列上下文。
func (m *Model) playSelected() tea.Cmd {
	if m.api == nil {
		m.auth = authUnavailable
		m.pushModal(newLoginModal("播放在线歌曲需要登录，当前数据服务未接入。"))
		m.status = "数据服务未接入 · 无法播放在线曲目"
		return nil
	}
	if m.auth == authLoggedOut {
		m.pushModal(newLoginModal("播放在线歌曲需要登录。"))
		m.status = "需要登录后才能播放 · F5 扫码 · 8 账号页"
		return nil
	}

	songs := m.currentSongs()
	if len(songs) == 0 {
		if m.page == PageSearch && m.search.kind == searchKindPlaylists {
			m.status = "当前是歌单结果 · 按 v 切回歌曲后播放"
			return nil
		}
		m.status = "当前没有可播放的歌曲 · 按 r 刷新 · / 搜索"
		return nil
	}

	idx := m.contentState().sel
	if idx < 0 || idx >= len(songs) {
		idx = 0
	}
	song := songs[idx]

	m.prepareQueue()
	m.replaceQueueAt(songs, idx)
	m.queueSource = m.page.Title()
	m.queueSourcePage = m.page
	m.queueSourceID = ""
	if m.page == PageAccount && m.historyOpen {
		m.queueSource = "播放历史"
		m.queueSourcePage = PageAccount
	}
	if m.page == PagePlaylists && m.detail {
		m.queueSource = "歌单 · " + m.detailState.playlist.Name
		m.queueSourceID = m.detailState.playlist.ID
	}
	if m.page == PageExplore {
		switch m.sub {
		case subPlaylist:
			m.queueSource = "歌单 · " + m.detailState.playlist.Name
			m.queueSourceID = m.detailState.playlist.ID
		case subChart:
			m.queueSource = "榜单 · " + m.chartDetail.chart.Name
		case subArtist:
			m.queueSource = "歌手 · " + m.artistPage.artist.Name
		case subAlbum:
			m.queueSource = "专辑 · " + m.albumPage.album.Name
		}
	}
	m.playGen++
	m.advancing = false
	m.gaplessAhead = false
	m.nextNote = ""
	m.detachFM()
	m.clearMediaForSwitch()
	m.nowSong = song
	m.nowPlaying = ""
	m.status = "正在加载：" + songLabel(song) + "…"
	return queuePlayCmd(m.queue, song, m.playGen)
}

// playQueueSelected 播放队列页选中的曲目；不覆盖队列来源与原始顺序。
func (m *Model) playQueueSelected() tea.Cmd {
	if m.queue == nil || m.queue.Len() == 0 {
		m.status = "队列为空 · 先去每日推荐按 Enter 播放"
		return nil
	}
	songs := m.queue.List()
	idx := m.contentState().sel
	if idx < 0 || idx >= len(songs) {
		idx = 0
	}
	song := songs[idx]
	m.prepareQueue()
	m.replaceQueueAt(songs, idx)
	return m.startQueueCurrent(song)
}

// playQueueCurrent 从队列当前指针起播（移除当前项后的待播项、Space 续播）。
func (m *Model) playQueueCurrent() tea.Cmd {
	if m.queue == nil {
		return nil
	}
	song, ok := m.queue.Current()
	if !ok {
		m.status = "队列没有当前曲目 · 去每日推荐按 Enter 播放"
		return nil
	}
	m.prepareQueue()
	return m.startQueueCurrent(song)
}

// startQueueCurrent 生成一次带代次的起播命令。
func (m *Model) startQueueCurrent(song kugou.Song) tea.Cmd {
	m.playGen++
	m.advancing = false
	m.gaplessAhead = false
	m.nextNote = ""
	m.detachFM()
	m.clearMediaForSwitch()
	m.nowSong = song
	m.nowPlaying = ""
	m.status = "正在加载：" + songLabel(song) + "…"
	return queuePlayCmd(m.queue, song, m.playGen)
}

func (m *Model) onPlayResult(msg playResultMsg) tea.Cmd {
	if msg.gen != m.playGen {
		return nil // 过期起播结果，丢弃
	}
	m.advancing = false
	if msg.err != nil {
		m.nowPlaying = ""
		m.nowSong = msg.song
		m.publishDesktop()
		if errors.Is(msg.err, kugou.ErrNotLoggedIn) {
			m.auth = authLoggedOut
			m.pushModal(newLoginModal("播放在线歌曲需要登录。"))
			m.status = "需要登录后才能播放 · F5 扫码 · 8 账号页"
			return nil
		}
		if errors.Is(msg.err, kugou.ErrQualityUnavailable) {
			if m.quality == kugou.QualityHiRes {
				m.status = "该曲不支持 Hi-Res，FLAC/320K/128K 回退也未取到地址 · 设置页可改音质后重试 · n 手动下一首"
			} else {
				m.status = fmt.Sprintf("该曲不支持 %s 且无更低可用音质 · 设置页可改音质后重试 · n 手动下一首",
					qualityLabel(m.quality))
			}
			return nil
		}
		m.status = "播放失败：" + errReason(msg.err) + " · Enter 重试 · n 手动下一首"
		return nil
	}
	m.nowPlaying = msg.song.Hash
	m.nowSong = msg.song
	m.status = "正在播放：" + songLabel(msg.song)
	if fb, ok := m.takeQualityFallback(msg.song.Hash); ok {
		// 显式降级：说明本次实际档位，并给出下一步，不静默改变体验。
		m.status = fmt.Sprintf("该曲不支持 %s，已按 %s 播放 · 下次起播仍用 %s · 设置页可改音质",
			qualityLabel(fb.from), qualityLabel(fb.to), qualityLabel(fb.from))
	}
	// 曲目真正起播后再发布桌面快照：cmd 侧据此发切歌通知并更新 MPRIS 元数据。
	m.publishDesktop()
	cmds := []tea.Cmd{m.afterTrackStarted(msg.song)}
	if cmd := m.prefetchNextCmd(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	return tea.Batch(cmds...)
}

// afterTrackStarted 在曲目真正起播后记录本地历史、对齐歌词/封面并维持 tick。
func (m *Model) afterTrackStarted(song kugou.Song) tea.Cmd {
	cmds := make([]tea.Cmd, 0, 4)
	if cmd := m.recordHistory(song); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if cmd := m.ensureTick(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if cmd := m.startLyric(song); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if cmd := m.refreshCover(song); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if len(cmds) == 0 {
		return nil
	}
	return tea.Batch(cmds...)
}

// skipTrack 手动上一首/下一首；失败停在目标曲目，不继续跳。
// 私人 FM 接管播放时，全局 n/b、沉浸页与桌面 MPRIS 都必须走 FM 游标，
// 不能落到旧队列（FM 不写 player.Queue，旧队列可能为空或已过期）。
func (m *Model) skipTrack(delta int) tea.Cmd {
	if m.fm.active {
		return m.fmSkip(delta)
	}
	if m.queue == nil || m.queue.Len() == 0 {
		m.status = "队列为空 · 先去每日推荐按 Enter 播放"
		return nil
	}
	var song kugou.Song
	var ok bool
	if delta >= 0 {
		song, ok = m.queue.Next()
		if !ok {
			m.status = "已经是队列最后一首 · b 上一首 · 6 查看队列"
			return nil
		}
	} else {
		song, ok = m.queue.Prev()
		if !ok {
			m.status = "已经是队列第一首 · n 下一首 · 6 查看队列"
			return nil
		}
	}
	m.prepareQueue()
	return m.startQueueCurrent(song)
}

// pollTrackEnd 在帧 tick 里识别自然播完：引擎无缝接管下一首时 TrackSeq +1，
// 直接推进队列而不重新 Load；退回常规路径时上一帧在播、现在暂停且到达结尾。
func (m *Model) pollTrackEnd() tea.Cmd {
	if m.playback == nil {
		return nil
	}
	if cmd, changed := m.pollGaplessBoundary(); changed {
		return cmd
	}
	if m.nowPlaying == "" || m.advancing {
		return nil
	}
	cur := m.playback.State()
	prev := m.lastPlayer
	m.lastPlayer = cur
	if prev.Status != player.StatusPlaying ||
		cur.Status != player.StatusPaused ||
		cur.Duration <= 0 || cur.Position < cur.Duration {
		return nil
	}
	// 私人 FM 有独立游标：自然播完推进 FM，而不是推进旧队列。
	if m.fm.active && m.fm.hasCurrent && m.fm.current.Hash == m.nowPlaying {
		if m.fm.endHandled || m.fm.loading {
			return nil
		}
		return m.fmAutoNext()
	}
	if m.queue == nil {
		return nil
	}
	// 引擎已预热下一首但尚未接管（例如停在采样边界前的末尾）：
	// 只推进队列指针与显示，绝不重新 Load 设备。
	if m.nextReady() {
		m.fallbackReason()
		return m.advanceQueueForGapless(true, "正在无缝衔接下一首…")
	}
	m.fallbackReason()
	return m.autoNext()
}

// autoNext 推进队列并续播下一首；队列结束停在结束态，不循环。
func (m *Model) autoNext() tea.Cmd {
	next, ok := m.queue.PeekNext()
	if !ok {
		m.nowPlaying = ""
		m.status = "队列已播完 · 按 6 查看队列 · 在列表 Enter 重新起播"
		return nil
	}
	m.prepareQueue()
	m.playGen++
	m.advancing = true
	m.clearMediaForSwitch()
	m.nowSong = next
	m.nowPlaying = ""
	m.status = "正在加载下一首：" + songLabel(next) + "…"
	if m.nextNote != "" {
		m.status = m.nextNote + " · " + m.status
	}
	return trackEndCmd(m.queue, next, m.playGen)
}

func trackEndCmd(q *player.Queue, song kugou.Song, gen uint64) tea.Cmd {
	return func() tea.Msg {
		advanced, err := q.OnTrackEnd(context.Background())
		return trackEndMsg{gen: gen, song: song, advanced: advanced, err: err}
	}
}

func (m *Model) onTrackEndMsg(msg trackEndMsg) tea.Cmd {
	if msg.gen != m.playGen {
		return nil
	}
	m.advancing = false
	if !msg.advanced {
		m.nowPlaying = ""
		m.status = "队列已播完 · 按 6 查看队列 · 在列表 Enter 重新起播"
		return nil
	}
	if msg.err != nil {
		m.nowPlaying = ""
		m.nowSong = msg.song
		m.publishDesktop()
		if errors.Is(msg.err, kugou.ErrNotLoggedIn) {
			m.auth = authLoggedOut
			m.pushModal(newLoginModal("播放在线歌曲需要登录。"))
			m.status = "需要登录后才能继续播放 · F5 扫码"
			return nil
		}
		m.status = "下一首播放失败：" + errReason(msg.err) + " · Enter 重试 · n 手动下一首"
		return nil
	}
	m.nowPlaying = msg.song.Hash
	m.nowSong = msg.song
	m.status = "正在播放：" + songLabel(msg.song)
	// 曲目真正起播后再发布桌面快照：cmd 侧据此发切歌通知并更新 MPRIS 元数据。
	m.publishDesktop()
	cmds := []tea.Cmd{m.afterTrackStarted(msg.song)}
	if cmd := m.prefetchNextCmd(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	return tea.Batch(cmds...)
}

// insertNext 把选中歌曲插到当前播放项之后；已在队列中则移动而非重复。
func (m *Model) insertNext() {
	song, ok := m.selectedSong()
	if !ok {
		m.status = "当前没有可插入的歌曲"
		return
	}
	if m.queue == nil || m.queue.Len() == 0 {
		m.status = "队列为空 · 先在列表按 Enter 起播"
		return
	}
	cur, hasCur := m.queue.Current()
	if hasCur && sameSong(cur, song) {
		m.status = "该曲目正在播放 · 无需插入下一首"
		return
	}
	m.queue.InsertNext(song)
	m.status = "已插入下一首：" + songLabel(song)
}

// sameSong 判断队列去重口径（hash > album_audio_id > 歌名+歌手）。
func sameSong(a, b kugou.Song) bool {
	if a.Hash != "" || b.Hash != "" {
		return a.Hash != "" && a.Hash == b.Hash
	}
	if a.AudioID != "" || b.AudioID != "" {
		return a.AudioID != "" && a.AudioID == b.AudioID
	}
	return a.Title == b.Title && artistLine(a) == artistLine(b)
}

// removeQueueSelected 移除队列页选中项，按 player.Queue 的既有策略处理当前项：
// 停止播放并保留原下一首为待播项，UI 不能显示“无声但正在播放”。
func (m *Model) removeQueueSelected() tea.Cmd {
	if m.queue == nil || m.queue.Len() == 0 {
		m.status = "队列为空 · 没有可移除的曲目"
		return nil
	}
	st := m.contentState()
	idx := st.sel
	if idx < 0 || idx >= m.queue.Len() {
		m.status = "没有选中的队列曲目"
		return nil
	}
	curIdx := m.queue.Index()
	songs := m.queue.List()
	removed, ok := m.queue.Remove(idx)
	if !ok {
		m.status = "移除失败：曲目已变化 · 按 6 查看最新队列"
		return nil
	}
	if idx == curIdx {
		m.nowPlaying = ""
		m.advancing = false
		m.lastPlayer = player.PlayerState{}
		m.clearMediaForSwitch()
		if next, ok := m.queue.Current(); ok {
			m.nowSong = next
			m.status = "已移除当前曲目：" + songLabel(removed) + " · 下一首待播 · Enter/Space 播放"
		} else {
			m.nowSong = kugou.Song{}
			m.status = "已移除当前曲目，队列已空 · 去每日推荐按 Enter 播放"
		}
	} else {
		m.status = "已从队列移除：" + songLabel(removed)
	}
	_ = songs
	m.clampContent(m.contentInnerHeight())
	return m.ensureTick()
}

// jumpQueueSource 从队列页回到起播来源；没有来源时只给提示。
func (m *Model) jumpQueueSource() tea.Cmd {
	if m.queueSourcePage < PageDaily || m.queueSourcePage > PageAccount || m.queueSourcePage == PageQueue {
		if m.queueSource == "" {
			m.status = "队列还没有来源 · 从列表 Enter 起播后会记录"
		} else {
			m.status = "队列来源：" + m.queueSource
		}
		return nil
	}
	src := m.queueSourcePage
	m.switchPage(src)
	m.focus = FocusContent
	m.setPageStatus()
	m.status = "回到队列来源：" + m.queueSource
	if src == PageAccount && m.queueSource == "播放历史" {
		m.openHistory()
		return nil
	}
	if src == PagePlaylists && m.queueSourceID != "" {
		for _, pl := range m.playlists {
			if pl.ID == m.queueSourceID {
				return m.openPlaylist(pl)
			}
		}
	}
	return m.pageEntryCmd()
}

// openQueuePlaylistPicker 从队列页把选中曲目加入其他歌单。
func (m *Model) openQueuePlaylistPicker() tea.Cmd {
	song, ok := m.selectedSong()
	if !ok {
		m.status = "当前没有可加入歌单的曲目"
		return nil
	}
	if m.api == nil {
		m.status = "加入歌单需要登录 · F5 扫码"
		return nil
	}
	if m.auth == authLoggedOut {
		m.pushModal(newLoginModal("加入歌单需要登录。"))
		m.status = "需要登录后才能加入歌单 · F5 扫码"
		return nil
	}
	targets := m.pickerTargets()
	if len(targets) == 0 {
		m.status = "没有其他可加入的歌单 · 先在搜索页收藏歌单"
		return nil
	}
	m.pushModal(Modal{
		Kind:   ModalPlaylistPick,
		Title:  "加入歌单",
		Text:   songLabel(song),
		Hash:   song.Hash,
		Picker: 0,
		Focus:  0,
		Song:   song,
	})
	return nil
}

// queueStatus 生成播放队列页的状态文案。
func (m *Model) queueStatus() {
	n := 0
	if m.queue != nil {
		n = m.queue.Len()
	}
	if n == 0 {
		m.status = "播放队列为空 · 去每日推荐按 Enter 播放 · / 搜索"
		return
	}
	idx := -1
	if m.queue != nil {
		idx = m.queue.Index()
	}
	cur := "已播完"
	if idx >= 0 && idx < n {
		cur = fmt.Sprintf("第 %d 首", idx+1)
	}
	m.status = fmt.Sprintf("播放队列 · 共 %d 首 · 当前%s · Enter 播放 · x 移除 · a 下一首 · f 加入歌单 · g 来源", n, cur)
}

// toggleFavorite 乐观更新选中歌曲的收藏态，失败回滚并提示。
func (m *Model) toggleFavorite() tea.Cmd {
	song, ok := m.selectedSong()
	if !ok {
		m.status = "当前没有可收藏的歌曲"
		return nil
	}
	if m.api == nil {
		m.status = "收藏需要登录 · F5 扫码"
		return nil
	}
	if m.auth == authLoggedOut {
		m.pushModal(newLoginModal("收藏歌曲需要登录。"))
		m.status = "需要登录后才能收藏 · F5 扫码"
		return nil
	}

	liked := !song.Liked
	m.setLiked(song.Hash, liked)
	song.Liked = liked
	if liked {
		m.status = "已收藏：" + songLabel(song)
	} else {
		m.status = "已取消收藏：" + songLabel(song)
	}
	return favoriteCmd(m.api, song, liked)
}

func (m *Model) onFavoriteMsg(msg favoriteMsg) {
	if msg.err == nil {
		return
	}
	// 回滚：只在当前值仍等于乐观值时撤销，避免覆盖用户后续操作。
	revert := msg.liked
	m.setLikedIf(msg.hash, &revert, !msg.liked)
	if errors.Is(msg.err, kugou.ErrNotLoggedIn) {
		m.auth = authLoggedOut
		m.pushModal(newLoginModal("收藏歌曲需要登录。"))
		m.status = "收藏失败：需要登录 · F5 扫码"
		return
	}
	m.status = "收藏失败：" + errReason(msg.err) + " · 可再按 c 重试"
}

// setLiked 把同一 Hash 的收藏态改成 liked（列表、歌单详情、播放栏共享）。
func (m *Model) setLiked(hash string, liked bool) {
	m.setLikedIf(hash, nil, liked)
}

func (m Model) likedFor(song kugou.Song) bool {
	if song.Hash != "" {
		if liked, ok := m.liked[song.Hash]; ok {
			return liked
		}
	}
	return song.Liked
}

// likeMark 返回收藏标记，播放栏与右侧栏共用。
func (m Model) likeMark(song kugou.Song) string {
	if m.likedFor(song) {
		return "♥"
	}
	return "♡"
}

// seedLiked 用新到列表填充尚未记录的 Hash，让跨页面的收藏态共享有初始值。
func (m *Model) seedLiked(songs []kugou.Song) {
	for _, song := range songs {
		if song.Hash == "" {
			continue
		}
		if _, ok := m.liked[song.Hash]; !ok {
			m.liked[song.Hash] = song.Liked
		}
	}
}

// setLikedIf 仅在当前值匹配 from 时改写（from 为 nil 表示无条件）。
func (m *Model) setLikedIf(hash string, from *bool, to bool) {
	if from != nil {
		// 回滚只撤销仍停留在乐观值上的记录，避免覆盖用户后续操作。
		if current, ok := m.liked[hash]; ok && current != *from {
			return
		}
	}
	if hash != "" {
		m.liked[hash] = to
	}
	apply := func(songs []kugou.Song) {
		for i := range songs {
			if songs[i].Hash != hash {
				continue
			}
			if from != nil && songs[i].Liked != *from {
				continue
			}
			songs[i].Liked = to
		}
	}
	apply(m.daily.songs)
	apply(m.search.songs)
	apply(m.detailState.songs)
	if hash != "" && m.nowSong.Hash == hash {
		m.nowSong.Liked = to
	}
}
