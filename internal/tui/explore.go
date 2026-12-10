package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
)

// subPage 是探索发现下的二级页类型。探索根栏目本身用 subNone。
type subPage int

const (
	subNone subPage = iota
	subPlaylist
	subChart
	subArtist
	subAlbum
)

// exploreSection 是探索发现顶部三个栏目。
type exploreSection int

const (
	exploreCards exploreSection = iota
	explorePlaylists
	exploreCharts
)

func (s exploreSection) title() string {
	switch s {
	case exploreCards:
		return "综合"
	case explorePlaylists:
		return "歌单广场"
	case exploreCharts:
		return "榜单"
	default:
		return "综合"
	}
}

// ---- 窄消费者接口：kugou.Client 全部实现；测试用假实现，不改 MusicAPI ----

type exploreDataAPI interface {
	DiscoveryCards(ctx context.Context) ([]kugou.DiscoveryCard, error)
	PlaylistTags(ctx context.Context) ([]kugou.PlaylistTag, error)
	CategoryPlaylists(ctx context.Context, categoryID, page int) ([]kugou.Playlist, bool, error)
	Charts(ctx context.Context) ([]kugou.Chart, error)
}

type chartDataAPI interface {
	ChartDetail(ctx context.Context, rankID string) (kugou.Chart, error)
	ChartSongs(ctx context.Context, chart kugou.Chart, page int) (songs []kugou.Song, hasMore bool, err error)
}

type artistDataAPI interface {
	ArtistDetail(ctx context.Context, artistID string) (kugou.Artist, error)
	ArtistSongs(ctx context.Context, artistID string, page int, sort kugou.ArtistSort) ([]kugou.Song, bool, error)
	ArtistAlbums(ctx context.Context, artistID string, page int, sort kugou.ArtistSort) ([]kugou.Album, bool, error)
}

type albumDataAPI interface {
	AlbumDetail(ctx context.Context, albumID string) (kugou.Album, error)
	AlbumSongs(ctx context.Context, albumID string, page int) ([]kugou.Song, bool, error)
}

// artistNameLookup 用于从歌曲的歌手名解析歌手 ID（Song 模型不携带作者 ID）。
type artistNameLookup interface {
	SearchArtists(ctx context.Context, keyword string, page int) ([]kugou.ArtistHit, bool, error)
}

// 真实数据层实现全部窄接口；TUI 不因此修改 kugou.MusicAPI。
var (
	_ exploreDataAPI   = (*kugou.Client)(nil)
	_ chartDataAPI     = (*kugou.Client)(nil)
	_ artistDataAPI    = (*kugou.Client)(nil)
	_ albumDataAPI     = (*kugou.Client)(nil)
	_ artistNameLookup = (*kugou.Client)(nil)
)

// ---- 状态 ----

type exploreState struct {
	section exploreSection

	cards        []kugou.DiscoveryCard
	cardsLoaded  bool
	cardsLoading bool
	cardsErr     error

	tags        []kugou.PlaylistTag
	tagsLoaded  bool
	tagsLoading bool
	tagsErr     error
	tagSel      int
	tagFocus    bool

	playlists            []kugou.Playlist
	playlistsTagID       int
	playlistsPage        int
	playlistsMore        bool
	playlistsLoading     bool
	playlistsLoadingMore bool
	playlistsErr         error

	charts        []kugou.Chart
	chartsLoaded  bool
	chartsLoading bool
	chartsErr     error

	// 各栏目独立选中位置；切换栏目时与 contentState 互换。
	sel [3]contentState

	genCards     uint64
	genTags      uint64
	genPlaylists uint64
	genCharts    uint64
}

type chartDetailState struct {
	chart       kugou.Chart
	songs       []kugou.Song
	page        int
	hasMore     bool
	loading     bool
	loadingMore bool
	err         error
	gen         uint64
}

type artistPageState struct {
	artist kugou.Artist
	tab    int // 0 单曲，1 专辑
	sort   kugou.ArtistSort

	songs            []kugou.Song
	songsPage        int
	songsMore        bool
	songsLoading     bool
	songsLoadingMore bool
	songsErr         error

	albums            []kugou.Album
	albumsPage        int
	albumsMore        bool
	albumsLoading     bool
	albumsLoadingMore bool
	albumsErr         error

	loading   bool
	err       error
	gen       uint64
	songsGen  uint64
	albumsGen uint64
}

type albumPageState struct {
	album       kugou.Album
	songs       []kugou.Song
	page        int
	hasMore     bool
	loading     bool
	loadingMore bool
	err         error
	gen         uint64
}

// ---- 异步消息 ----

type exploreCardsMsg struct {
	gen   uint64
	cards []kugou.DiscoveryCard
	err   error
}

type exploreTagsMsg struct {
	gen  uint64
	tags []kugou.PlaylistTag
	err  error
}

type explorePlaylistsMsg struct {
	gen     uint64
	tagID   int
	page    int
	items   []kugou.Playlist
	hasMore bool
	err     error
}

type exploreChartsMsg struct {
	gen    uint64
	charts []kugou.Chart
	err    error
}

type chartDetailMsg struct {
	gen   uint64
	chart kugou.Chart
	err   error
}

type chartSongsMsg struct {
	gen     uint64
	page    int
	songs   []kugou.Song
	hasMore bool
	err     error
}

type artistDetailMsg struct {
	gen    uint64
	artist kugou.Artist
	err    error
}

type artistSongsMsg struct {
	gen     uint64
	page    int
	sort    kugou.ArtistSort
	songs   []kugou.Song
	hasMore bool
	err     error
}

type artistAlbumsMsg struct {
	gen     uint64
	page    int
	sort    kugou.ArtistSort
	albums  []kugou.Album
	hasMore bool
	err     error
}

type albumDetailMsg struct {
	gen   uint64
	album kugou.Album
	err   error
}

type albumSongsMsg struct {
	gen     uint64
	page    int
	songs   []kugou.Song
	hasMore bool
	err     error
}

type artistResolveMsg struct {
	gen  uint64
	name string
	hits []kugou.ArtistHit
	err  error
}

// ---- 请求命令 ----

func exploreCardsCmd(api kugou.MusicAPI, gen uint64) tea.Cmd {
	data, ok := api.(exploreDataAPI)
	if !ok {
		return nil
	}
	return func() tea.Msg {
		cards, err := data.DiscoveryCards(context.Background())
		return exploreCardsMsg{gen: gen, cards: cards, err: err}
	}
}

func exploreTagsCmd(api kugou.MusicAPI, gen uint64) tea.Cmd {
	data, ok := api.(exploreDataAPI)
	if !ok {
		return nil
	}
	return func() tea.Msg {
		tags, err := data.PlaylistTags(context.Background())
		return exploreTagsMsg{gen: gen, tags: tags, err: err}
	}
}

func explorePlaylistsCmd(api kugou.MusicAPI, categoryID, page int, gen uint64) tea.Cmd {
	data, ok := api.(exploreDataAPI)
	if !ok {
		return nil
	}
	return func() tea.Msg {
		items, hasMore, err := data.CategoryPlaylists(context.Background(), categoryID, page)
		return explorePlaylistsMsg{gen: gen, tagID: categoryID, page: page, items: items, hasMore: hasMore, err: err}
	}
}

func exploreChartsCmd(api kugou.MusicAPI, gen uint64) tea.Cmd {
	data, ok := api.(exploreDataAPI)
	if !ok {
		return nil
	}
	return func() tea.Msg {
		charts, err := data.Charts(context.Background())
		return exploreChartsMsg{gen: gen, charts: charts, err: err}
	}
}

func chartDetailCmd(api kugou.MusicAPI, rankID string, gen uint64) tea.Cmd {
	data, ok := api.(chartDataAPI)
	if !ok {
		return nil
	}
	return func() tea.Msg {
		chart, err := data.ChartDetail(context.Background(), rankID)
		return chartDetailMsg{gen: gen, chart: chart, err: err}
	}
}

func chartSongsCmd(api kugou.MusicAPI, chart kugou.Chart, page int, gen uint64) tea.Cmd {
	data, ok := api.(chartDataAPI)
	if !ok {
		return nil
	}
	return func() tea.Msg {
		songs, hasMore, err := data.ChartSongs(context.Background(), chart, page)
		return chartSongsMsg{gen: gen, page: page, songs: songs, hasMore: hasMore, err: err}
	}
}

func artistDetailCmd(api kugou.MusicAPI, artistID string, gen uint64) tea.Cmd {
	data, ok := api.(artistDataAPI)
	if !ok {
		return nil
	}
	return func() tea.Msg {
		artist, err := data.ArtistDetail(context.Background(), artistID)
		return artistDetailMsg{gen: gen, artist: artist, err: err}
	}
}

func artistSongsCmd(api kugou.MusicAPI, artistID string, page int, sort kugou.ArtistSort, gen uint64) tea.Cmd {
	data, ok := api.(artistDataAPI)
	if !ok {
		return nil
	}
	return func() tea.Msg {
		songs, hasMore, err := data.ArtistSongs(context.Background(), artistID, page, sort)
		return artistSongsMsg{gen: gen, page: page, sort: sort, songs: songs, hasMore: hasMore, err: err}
	}
}

func artistAlbumsCmd(api kugou.MusicAPI, artistID string, page int, sort kugou.ArtistSort, gen uint64) tea.Cmd {
	data, ok := api.(artistDataAPI)
	if !ok {
		return nil
	}
	return func() tea.Msg {
		albums, hasMore, err := data.ArtistAlbums(context.Background(), artistID, page, sort)
		return artistAlbumsMsg{gen: gen, page: page, sort: sort, albums: albums, hasMore: hasMore, err: err}
	}
}

func albumDetailCmd(api kugou.MusicAPI, albumID string, gen uint64) tea.Cmd {
	data, ok := api.(albumDataAPI)
	if !ok {
		return nil
	}
	return func() tea.Msg {
		album, err := data.AlbumDetail(context.Background(), albumID)
		return albumDetailMsg{gen: gen, album: album, err: err}
	}
}

func albumSongsCmd(api kugou.MusicAPI, albumID string, page int, gen uint64) tea.Cmd {
	data, ok := api.(albumDataAPI)
	if !ok {
		return nil
	}
	return func() tea.Msg {
		songs, hasMore, err := data.AlbumSongs(context.Background(), albumID, page)
		return albumSongsMsg{gen: gen, page: page, songs: songs, hasMore: hasMore, err: err}
	}
}

func artistResolveCmd(api kugou.MusicAPI, name string, gen uint64) tea.Cmd {
	lookup, ok := api.(artistNameLookup)
	if !ok {
		return nil
	}
	return func() tea.Msg {
		hits, _, err := lookup.SearchArtists(context.Background(), name, 1)
		return artistResolveMsg{gen: gen, name: name, hits: hits, err: err}
	}
}

// ---- 页面状态与入口 ----

func (m Model) exploreRoot() bool { return m.page == PageExplore && m.sub == subNone }

func (m Model) inPlaylistDetail() bool {
	return m.detail && (m.page == PagePlaylists || (m.page == PageExplore && m.sub == subPlaylist))
}

// exploreHasSongList 表示当前探索二级页有可收藏/插入队列的歌曲。
func (m Model) exploreHasSongList() bool {
	if m.page != PageExplore {
		return false
	}
	switch m.sub {
	case subPlaylist:
		return m.detail && len(m.detailState.songs) > 0
	case subChart:
		return len(m.chartDetail.songs) > 0
	case subAlbum:
		return len(m.albumPage.songs) > 0
	case subArtist:
		return m.artistPage.tab == 0 && len(m.artistPage.songs) > 0
	}
	return false
}

// resetSecondary 丢弃探索的二级页，但保留根栏目缓存与选中位置。
func (m *Model) resetSecondary() {
	m.sub = subNone
	m.detail = false
	m.detailState = playlistDetail{}
	m.chartDetail = chartDetailState{}
	m.artistPage = artistPageState{}
	m.albumPage = albumPageState{}
	m.explore.tagFocus = false
}

// pageEntryCmd（探索部分）在进入页面时并发拉取三个栏目；每个栏目独立降级。
func (m *Model) exploreEntryCmd() tea.Cmd {
	if m.api == nil {
		return nil
	}
	if _, ok := m.api.(exploreDataAPI); !ok {
		m.status = "当前数据源未接入探索发现 · 1–8 切页"
		return nil
	}
	var cmds []tea.Cmd
	if !m.explore.cardsLoaded && !m.explore.cardsLoading {
		m.explore.genCards++
		m.explore.cardsLoading = true
		if cmd := exploreCardsCmd(m.api, m.explore.genCards); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	if !m.explore.tagsLoaded && !m.explore.tagsLoading {
		m.explore.genTags++
		m.explore.tagsLoading = true
		if cmd := exploreTagsCmd(m.api, m.explore.genTags); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	if !m.explore.chartsLoaded && !m.explore.chartsLoading {
		m.explore.genCharts++
		m.explore.chartsLoading = true
		if cmd := exploreChartsCmd(m.api, m.explore.genCharts); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	return tea.Batch(cmds...)
}

func (s *exploreState) tagID() int {
	if s.tagSel >= 0 && s.tagSel < len(s.tags) {
		return s.tags[s.tagSel].ID
	}
	return 0
}

func (m *Model) onExploreCardsMsg(msg exploreCardsMsg) {
	if msg.gen != m.explore.genCards {
		return
	}
	m.explore.cardsLoading = false
	m.explore.cardsLoaded = true
	m.explore.cardsErr = msg.err
	if msg.err != nil {
		if errors.Is(msg.err, kugou.ErrNotLoggedIn) {
			m.auth = authLoggedOut
		}
	} else {
		m.explore.cards = msg.cards
		for _, card := range msg.cards {
			m.seedLiked(card.Songs)
			for _, tag := range card.Tags {
				m.seedLiked(tag.Songs)
			}
		}
	}
	if m.exploreRoot() {
		m.clampContent(m.contentInnerHeight())
		m.status = m.exploreStatus()
	}
}

func (m *Model) onExploreTagsMsg(msg exploreTagsMsg) tea.Cmd {
	if msg.gen != m.explore.genTags {
		return nil
	}
	m.explore.tagsLoading = false
	m.explore.tagsLoaded = true
	m.explore.tagsErr = msg.err
	if msg.err == nil {
		m.explore.tags = msg.tags
		if m.explore.tagSel >= len(msg.tags) {
			m.explore.tagSel = 0
		}
	}
	if m.exploreRoot() {
		m.status = m.exploreStatus()
	}
	// 分类决定歌单广场的首屏内容；标签失败时用推荐分类 0 兜底。
	if m.explore.playlistsPage == 0 && !m.explore.playlistsLoading && m.api != nil {
		m.explore.genPlaylists++
		m.explore.playlistsLoading = true
		return explorePlaylistsCmd(m.api, m.explore.tagID(), 1, m.explore.genPlaylists)
	}
	return nil
}

func (m *Model) onExplorePlaylistsMsg(msg explorePlaylistsMsg) tea.Cmd {
	if msg.gen != m.explore.genPlaylists {
		return nil
	}
	if msg.page <= 1 {
		m.explore.playlistsLoading = false
		m.explore.playlistsErr = msg.err
		if msg.err != nil {
			if errors.Is(msg.err, kugou.ErrNotLoggedIn) {
				m.auth = authLoggedOut
			}
			// 换分类失败时清掉旧分类的歌单；同分类刷新失败保留上一份。
			if msg.tagID != m.explore.playlistsTagID {
				m.explore.playlists = nil
			}
			if m.exploreRoot() {
				m.status = "加载歌单失败：" + errReason(msg.err) + " · 按 r 重试"
			}
			return nil
		}
		m.explore.playlists = msg.items
		m.explore.playlistsTagID = msg.tagID
		m.explore.playlistsPage = 1
		m.explore.playlistsMore = msg.hasMore
		m.setContentState(contentState{})
		m.clampContent(m.contentInnerHeight())
		if m.exploreRoot() {
			m.status = m.exploreStatus()
		}
		return nil
	}
	m.explore.playlistsLoadingMore = false
	if msg.err != nil {
		m.explore.playlistsErr = msg.err
		if m.exploreRoot() {
			m.status = "加载更多歌单失败：" + errReason(msg.err) + " · 滚到底重试"
		}
		return nil
	}
	m.explore.playlistsErr = nil
	m.explore.playlists = append(m.explore.playlists, msg.items...)
	m.explore.playlistsPage = msg.page
	m.explore.playlistsMore = msg.hasMore
	m.clampContent(m.contentInnerHeight())
	if m.exploreRoot() {
		if m.explore.playlistsMore {
			m.status = fmt.Sprintf("已加载 %d 个歌单 · 继续下滚加载下一页", len(m.explore.playlists))
		} else {
			m.status = fmt.Sprintf("已加载全部 %d 个歌单", len(m.explore.playlists))
		}
	}
	return nil
}

func (m *Model) onExploreChartsMsg(msg exploreChartsMsg) {
	if msg.gen != m.explore.genCharts {
		return
	}
	m.explore.chartsLoading = false
	m.explore.chartsLoaded = true
	m.explore.chartsErr = msg.err
	if msg.err != nil {
		if errors.Is(msg.err, kugou.ErrNotLoggedIn) {
			m.auth = authLoggedOut
		}
	} else {
		m.explore.charts = msg.charts
		for _, ch := range msg.charts {
			m.seedLiked(ch.PreviewSongs)
		}
	}
	if m.exploreRoot() {
		m.clampContent(m.contentInnerHeight())
		m.status = m.exploreStatus()
	}
}

// reloadExplore 重试当前根栏目；歌单广场连分类一起刷新。
func (m *Model) reloadExplore() tea.Cmd {
	if m.api == nil {
		m.status = "数据服务未接入 · 无法加载探索发现"
		return nil
	}
	switch m.explore.section {
	case exploreCards:
		m.explore.genCards++
		m.explore.cardsLoading = true
		m.explore.cardsErr = nil
		return exploreCardsCmd(m.api, m.explore.genCards)
	case explorePlaylists:
		m.explore.genTags++
		m.explore.tagsLoading = true
		m.explore.tagsErr = nil
		m.explore.genPlaylists++
		m.explore.playlistsLoading = true
		m.explore.playlistsErr = nil
		m.explore.playlistsPage = 0
		return tea.Batch(
			exploreTagsCmd(m.api, m.explore.genTags),
			explorePlaylistsCmd(m.api, m.explore.tagID(), 1, m.explore.genPlaylists),
		)
	case exploreCharts:
		m.explore.genCharts++
		m.explore.chartsLoading = true
		m.explore.chartsErr = nil
		return exploreChartsCmd(m.api, m.explore.genCharts)
	}
	return nil
}

// ---- 栏目切换与二维移动 ----

func (m *Model) exploreSetSection(next exploreSection) {
	if next < exploreCards || next > exploreCharts || next == m.explore.section {
		return
	}
	m.explore.sel[m.explore.section] = m.contentState()
	m.explore.section = next
	m.explore.tagFocus = false
	m.setContentState(m.explore.sel[next])
	m.clampContent(m.contentInnerHeight())
	m.status = m.exploreStatus()
}

func (m *Model) exploreCycleSection(delta int) {
	n := int(m.explore.section) + delta
	n = (n + 3) % 3
	m.exploreSetSection(exploreSection(n))
}

func (m *Model) moveExplore(dx, dy int) {
	if !m.exploreRoot() {
		return
	}
	cols, _ := m.exploreGridCols(m.contentWidthInner())
	count := m.exploreSectionCount()
	if count <= 0 {
		return
	}
	st := m.contentState()
	idx := st.sel
	if dx != 0 {
		idx += dx
		// 不跨行：横移限制在同一个网格行。
		rowStart := (st.sel / cols) * cols
		rowEnd := rowStart + cols - 1
		if idx > rowEnd {
			idx = rowEnd
		}
		if idx < rowStart {
			idx = rowStart
		}
	}
	if dy != 0 {
		idx += dy * cols
	}
	if idx < 0 {
		idx = 0
	}
	if idx > count-1 {
		idx = count - 1
	}
	st.sel = idx
	m.setContentState(st)
	m.clampContent(m.contentInnerHeight())
}

// contentWidthInner 是内容面板内部宽度，供移动时计算列数。
func (m Model) contentWidthInner() int { return max(0, m.layout.ContentWidth-2) }

// exploreActivate 是探索根栏目的 Enter/双击：卡片直接播放、歌单/榜单进入二级页。
func (m *Model) exploreActivate() tea.Cmd {
	if m.explore.tagFocus {
		m.explore.tagFocus = false
		return nil
	}
	idx := m.contentState().sel
	switch m.explore.section {
	case exploreCards:
		if idx < 0 || idx >= len(m.explore.cards) {
			m.status = "当前没有可播放的推荐卡片 · r 刷新"
			return nil
		}
		card := m.explore.cards[idx]
		if len(card.Songs) > 0 {
			return m.playExploreSongs(card.Songs, "探索卡片 · "+card.Title)
		}
		if len(card.Tags) > 0 {
			m.exploreSetSection(explorePlaylists)
			m.status = "已切到歌单广场 · 选择分类后进入歌单"
			return nil
		}
		m.status = "这张卡片暂无歌曲 · 切到歌单广场浏览"
		return nil
	case explorePlaylists:
		if idx < 0 || idx >= len(m.explore.playlists) {
			m.status = "当前没有可打开的歌单 · r 刷新"
			return nil
		}
		return m.openPlaylist(m.explore.playlists[idx])
	case exploreCharts:
		if idx < 0 || idx >= len(m.explore.charts) {
			m.status = "当前没有可打开的榜单 · r 刷新"
			return nil
		}
		return m.openChart(m.explore.charts[idx])
	}
	return nil
}

// playExploreSongs 从卡片等临时歌曲集合直接起播，队列上下文为该集合。
func (m *Model) playExploreSongs(songs []kugou.Song, source string) tea.Cmd {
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
	if len(songs) == 0 {
		m.status = "没有可播放的歌曲 · 换一张卡片"
		return nil
	}
	idx := 0
	m.prepareQueue()
	m.replaceQueueAt(songs, idx)
	m.queueSource = source
	m.queueSourcePage = PageExplore
	m.queueSourceID = ""
	m.playGen++
	m.advancing = false
	m.detachFM()
	m.clearMediaForSwitch()
	m.nowSong = songs[idx]
	m.nowPlaying = ""
	m.status = "正在加载：" + songLabel(songs[idx]) + "…"
	return queuePlayCmd(m.queue, songs[idx], m.playGen)
}

// ---- 探索发现键盘 ----

func (m *Model) handleExploreKey(k string) (tea.Cmd, bool) {
	// 导航聚焦时方向键/Enter 仍属于导航，页面键让给全局层。
	if m.focus == FocusNavigation {
		return nil, false
	}
	// 二级页的 Tab 语义：歌手页切单曲/专辑，其余交给全局焦点切换。
	if m.sub != subNone {
		switch {
		case k == "tab" && m.sub == subArtist:
			return m.toggleArtistTab(), true
		case k == "r":
			switch m.sub {
			case subPlaylist:
				if m.detail {
					return m.reloadDetail(), true
				}
			case subChart:
				return m.reloadChart(), true
			case subArtist:
				return m.reloadArtist(), true
			case subAlbum:
				return m.reloadAlbum(), true
			}
		case k == "s" && m.sub == subArtist:
			return m.toggleArtistSort(), true
		case k == "enter":
			if m.sub == subArtist && m.artistPage.tab == 1 {
				return m.openSelectedAlbum(), true
			}
			return m.playSelected(), true
		}
		return nil, false
	}

	switch k {
	case "tab", "]":
		m.exploreCycleSection(1)
		return nil, true
	case "[":
		m.exploreCycleSection(-1)
		return nil, true
	case "up", "k":
		if m.explore.section == explorePlaylists && !m.explore.tagFocus && m.contentState().sel < m.exploreGridColsOrOne() {
			if len(m.explore.tags) > 0 {
				m.explore.tagFocus = true
				m.status = "分类标签：←/→ 选择 · Enter/↓ 回到歌单"
				return nil, true
			}
		}
		if m.explore.tagFocus {
			m.explore.tagFocus = false
			return nil, true
		}
		m.moveExplore(0, -1)
		return m.maybeLoadMore(), true
	case "down", "j":
		if m.explore.tagFocus {
			m.explore.tagFocus = false
			return nil, true
		}
		m.moveExplore(0, 1)
		return m.maybeLoadMore(), true
	case "left", "h":
		if m.explore.tagFocus {
			return m.selectExploreTag(-1), true
		}
		m.moveExplore(-1, 0)
		return nil, true
	case "right", "l":
		if m.explore.tagFocus {
			return m.selectExploreTag(1), true
		}
		m.moveExplore(1, 0)
		return nil, true
	case "enter":
		return m.exploreActivate(), true
	case "r":
		return m.reloadExplore(), true
	case "g":
		return m.openArtistFromSelected(), true
	}
	return nil, false
}

func (m Model) exploreGridColsOrOne() int {
	cols, _ := m.exploreGridCols(m.contentWidthInner())
	if cols < 1 {
		return 1
	}
	return cols
}

// selectExploreTag 切换歌单分类并重新拉取第一页。
func (m *Model) selectExploreTag(delta int) tea.Cmd {
	if len(m.explore.tags) == 0 {
		m.status = "暂无歌单分类 · r 刷新"
		return nil
	}
	m.explore.tagSel = (m.explore.tagSel + delta + len(m.explore.tags)) % len(m.explore.tags)
	m.explore.genPlaylists++
	m.explore.playlistsLoading = true
	m.explore.playlistsLoadingMore = false
	m.explore.playlistsErr = nil
	m.explore.playlistsPage = 0
	m.setContentState(contentState{})
	if m.api == nil {
		return nil
	}
	tag := m.explore.tags[m.explore.tagSel]
	m.explore.playlists = nil
	m.explore.playlistsTagID = tag.ID
	m.status = "正在加载分类「" + tag.Name + "」的歌单…"
	return explorePlaylistsCmd(m.api, tag.ID, 1, m.explore.genPlaylists)
}

// ---- 二级页：打开 / 重载 ----

func (m *Model) openChart(ch kugou.Chart) tea.Cmd {
	if m.api == nil {
		m.pushModal(newLoginModal("浏览榜单需要在线数据服务。"))
		return nil
	}
	if _, ok := m.api.(chartDataAPI); !ok {
		m.status = "当前数据源未接入榜单详情"
		return nil
	}
	m.pushBack()
	m.sub = subChart
	m.detail = false
	m.focus = FocusContent
	m.setContentState(contentState{})
	m.chartDetail.gen++
	m.chartDetail = chartDetailState{chart: ch, loading: true, gen: m.chartDetail.gen}
	m.status = "正在打开榜单「" + ch.Name + "」…"
	return tea.Batch(
		chartDetailCmd(m.api, ch.ID, m.chartDetail.gen),
		chartSongsCmd(m.api, ch, 1, m.chartDetail.gen),
	)
}

func (m *Model) openArtist(artistID, name string) tea.Cmd {
	if m.api == nil {
		m.pushModal(newLoginModal("浏览歌手需要在线数据服务。"))
		return nil
	}
	if _, ok := m.api.(artistDataAPI); !ok {
		m.status = "当前数据源未接入歌手页"
		return nil
	}
	if strings.TrimSpace(artistID) == "" {
		m.status = "歌手缺少 ID · 可用 / 搜索歌手名"
		return nil
	}
	m.pushBack()
	m.sub = subArtist
	m.detail = false
	m.focus = FocusContent
	m.setContentState(contentState{})
	m.artistPage.gen++
	m.artistPage.songsGen++
	m.artistPage.albumsGen++
	m.artistPage = artistPageState{
		artist:    kugou.Artist{ID: artistID, Name: name},
		loading:   true,
		sort:      kugou.ArtistSortHot,
		gen:       m.artistPage.gen,
		songsGen:  m.artistPage.songsGen,
		albumsGen: m.artistPage.albumsGen,
	}
	m.status = "正在打开歌手「" + name + "」…"
	return tea.Batch(
		artistDetailCmd(m.api, artistID, m.artistPage.gen),
		artistSongsCmd(m.api, artistID, 1, m.artistPage.sort, m.artistPage.songsGen),
	)
}

func (m *Model) openAlbum(a kugou.Album) tea.Cmd {
	if m.api == nil {
		m.pushModal(newLoginModal("浏览专辑需要在线数据服务。"))
		return nil
	}
	if _, ok := m.api.(albumDataAPI); !ok {
		m.status = "当前数据源未接入专辑页"
		return nil
	}
	if strings.TrimSpace(a.ID) == "" {
		m.status = "专辑缺少 ID"
		return nil
	}
	m.pushBack()
	m.sub = subAlbum
	m.detail = false
	m.focus = FocusContent
	m.setContentState(contentState{})
	m.albumPage.gen++
	m.albumPage = albumPageState{album: a, loading: true, gen: m.albumPage.gen}
	m.status = "正在打开专辑「" + a.Name + "」…"
	return tea.Batch(
		albumDetailCmd(m.api, a.ID, m.albumPage.gen),
		albumSongsCmd(m.api, a.ID, 1, m.albumPage.gen),
	)
}

func (m *Model) openSelectedAlbum() tea.Cmd {
	idx := m.contentState().sel
	if idx < 0 || idx >= len(m.artistPage.albums) {
		m.status = "当前没有可打开的专辑"
		return nil
	}
	return m.openAlbum(m.artistPage.albums[idx])
}

func (m *Model) openArtistFromSelected() tea.Cmd {
	song, ok := m.selectedSong()
	if !ok {
		m.status = "当前没有可进入的歌手 · 先选中一首歌"
		return nil
	}
	name := ""
	if len(song.Artists) > 0 {
		name = strings.TrimSpace(song.Artists[0])
	}
	if name == "" {
		m.status = "这首歌没有歌手信息"
		return nil
	}
	if _, ok := m.api.(artistNameLookup); !ok {
		m.status = "当前数据源不支持按歌手名进入歌手页 · 可用 / 搜索"
		return nil
	}
	m.artistGen++
	m.status = "正在查找歌手「" + name + "」…"
	return artistResolveCmd(m.api, name, m.artistGen)
}

func (m *Model) reloadChart() tea.Cmd {
	if m.api == nil {
		return nil
	}
	if _, ok := m.api.(chartDataAPI); !ok {
		return nil
	}
	m.chartDetail.gen++
	m.chartDetail.loading = true
	m.chartDetail.loadingMore = false
	m.chartDetail.err = nil
	return tea.Batch(
		chartDetailCmd(m.api, m.chartDetail.chart.ID, m.chartDetail.gen),
		chartSongsCmd(m.api, m.chartDetail.chart, 1, m.chartDetail.gen),
	)
}

func (m *Model) reloadArtist() tea.Cmd {
	if m.api == nil {
		return nil
	}
	if _, ok := m.api.(artistDataAPI); !ok {
		return nil
	}
	id := m.artistPage.artist.ID
	m.artistPage.gen++
	m.artistPage.songsGen++
	m.artistPage.albumsGen++
	m.artistPage.loading = true
	m.artistPage.err = nil
	m.artistPage.songsLoading = true
	m.artistPage.songsErr = nil
	m.artistPage.albumsLoading = true
	m.artistPage.albumsErr = nil
	return tea.Batch(
		artistDetailCmd(m.api, id, m.artistPage.gen),
		artistSongsCmd(m.api, id, 1, m.artistPage.sort, m.artistPage.songsGen),
		artistAlbumsCmd(m.api, id, 1, m.artistPage.sort, m.artistPage.albumsGen),
	)
}

func (m *Model) reloadAlbum() tea.Cmd {
	if m.api == nil {
		return nil
	}
	if _, ok := m.api.(albumDataAPI); !ok {
		return nil
	}
	m.albumPage.gen++
	m.albumPage.loading = true
	m.albumPage.loadingMore = false
	m.albumPage.err = nil
	return tea.Batch(
		albumDetailCmd(m.api, m.albumPage.album.ID, m.albumPage.gen),
		albumSongsCmd(m.api, m.albumPage.album.ID, 1, m.albumPage.gen),
	)
}

// ---- 二级页：响应处理 ----

func (m *Model) onChartDetailMsg(msg chartDetailMsg) tea.Cmd {
	if msg.gen != m.chartDetail.gen || m.sub != subChart {
		return nil
	}
	if msg.err != nil {
		if errors.Is(msg.err, kugou.ErrNotLoggedIn) {
			m.auth = authLoggedOut
		}
		if m.chartDetail.err == nil {
			m.chartDetail.err = msg.err
		}
		if m.status != "" {
			m.status = "加载榜单信息失败：" + errReason(msg.err) + " · 按 r 重试"
		}
		return nil
	}
	if msg.chart.Name != "" {
		if msg.chart.SongCount == 0 {
			msg.chart.SongCount = m.chartDetail.chart.SongCount
		}
		m.chartDetail.chart = msg.chart
	}
	return nil
}

func (m *Model) onChartSongsMsg(msg chartSongsMsg) tea.Cmd {
	if msg.gen != m.chartDetail.gen || m.sub != subChart {
		return nil
	}
	d := &m.chartDetail
	if msg.page <= 1 {
		d.loading = false
		d.err = msg.err
		if msg.err != nil {
			if errors.Is(msg.err, kugou.ErrNotLoggedIn) {
				m.auth = authLoggedOut
			}
			m.status = "加载榜单歌曲失败：" + errReason(msg.err) + " · 按 r 重试"
			return nil
		}
		d.songs = msg.songs
		d.page = 1
		d.hasMore = msg.hasMore
		m.seedLiked(msg.songs)
		m.setContentState(contentState{})
		m.clampContent(m.contentInnerHeight())
		m.status = fmt.Sprintf("榜单「%s」· %d 首 · Enter 播放 · n/b 切歌", d.chart.Name, len(d.songs))
		return nil
	}
	d.loadingMore = false
	if msg.err != nil {
		d.err = msg.err
		m.status = "加载更多失败：" + errReason(msg.err) + " · 滚到底重试"
		return nil
	}
	d.err = nil
	d.songs = append(d.songs, msg.songs...)
	m.seedLiked(msg.songs)
	d.page = msg.page
	d.hasMore = msg.hasMore
	m.clampContent(m.contentInnerHeight())
	return nil
}

func (m *Model) onArtistDetailMsg(msg artistDetailMsg) tea.Cmd {
	if msg.gen != m.artistPage.gen || m.sub != subArtist {
		return nil
	}
	m.artistPage.loading = false
	if msg.err != nil {
		if errors.Is(msg.err, kugou.ErrNotLoggedIn) {
			m.auth = authLoggedOut
		}
		m.artistPage.err = msg.err
		return nil
	}
	m.artistPage.err = nil
	if msg.artist.Name != "" || msg.artist.ID != "" {
		id := m.artistPage.artist.ID
		name := m.artistPage.artist.Name
		m.artistPage.artist = msg.artist
		if m.artistPage.artist.ID == "" {
			m.artistPage.artist.ID = id
		}
		if m.artistPage.artist.Name == "" {
			m.artistPage.artist.Name = name
		}
		m.status = m.artistStatus()
	}
	return nil
}

func (m *Model) onArtistSongsMsg(msg artistSongsMsg) tea.Cmd {
	if msg.gen != m.artistPage.songsGen || m.sub != subArtist || msg.sort != m.artistPage.sort {
		return nil
	}
	if msg.page <= 1 {
		m.artistPage.songsLoading = false
		m.artistPage.songsErr = msg.err
		if msg.err != nil {
			return nil
		}
		m.artistPage.songs = msg.songs
		m.artistPage.songsPage = 1
		m.artistPage.songsMore = msg.hasMore
		m.seedLiked(msg.songs)
		m.setContentState(contentState{})
		m.clampContent(m.contentInnerHeight())
		m.status = m.artistStatus()
		return nil
	}
	m.artistPage.songsLoadingMore = false
	if msg.err != nil {
		m.artistPage.songsErr = msg.err
		return nil
	}
	m.artistPage.songs = append(m.artistPage.songs, msg.songs...)
	m.artistPage.songsPage = msg.page
	m.artistPage.songsMore = msg.hasMore
	m.seedLiked(msg.songs)
	m.clampContent(m.contentInnerHeight())
	return nil
}

func (m *Model) onArtistAlbumsMsg(msg artistAlbumsMsg) tea.Cmd {
	if msg.gen != m.artistPage.albumsGen || m.sub != subArtist || msg.sort != m.artistPage.sort {
		return nil
	}
	if msg.page <= 1 {
		m.artistPage.albumsLoading = false
		m.artistPage.albumsErr = msg.err
		if msg.err != nil {
			return nil
		}
		m.artistPage.albums = msg.albums
		m.artistPage.albumsPage = 1
		m.artistPage.albumsMore = msg.hasMore
		if m.artistPage.tab == 1 {
			m.setContentState(contentState{})
			m.clampContent(m.contentInnerHeight())
			m.status = m.artistStatus()
		}
		return nil
	}
	m.artistPage.albumsLoadingMore = false
	if msg.err != nil {
		m.artistPage.albumsErr = msg.err
		return nil
	}
	m.artistPage.albums = append(m.artistPage.albums, msg.albums...)
	m.artistPage.albumsPage = msg.page
	m.artistPage.albumsMore = msg.hasMore
	if m.artistPage.tab == 1 {
		m.clampContent(m.contentInnerHeight())
	}
	return nil
}

func (m *Model) onAlbumDetailMsg(msg albumDetailMsg) tea.Cmd {
	if msg.gen != m.albumPage.gen || m.sub != subAlbum {
		return nil
	}
	m.albumPage.loading = false
	if msg.err != nil {
		if errors.Is(msg.err, kugou.ErrNotLoggedIn) {
			m.auth = authLoggedOut
		}
		m.albumPage.err = msg.err
		return nil
	}
	m.albumPage.err = nil
	if msg.album.Name != "" || msg.album.ID != "" {
		old := m.albumPage.album
		m.albumPage.album = msg.album
		if m.albumPage.album.ID == "" {
			m.albumPage.album.ID = old.ID
		}
		if m.albumPage.album.Name == "" {
			m.albumPage.album.Name = old.Name
		}
		m.status = m.albumStatus()
	}
	return nil
}

func (m *Model) onAlbumSongsMsg(msg albumSongsMsg) tea.Cmd {
	if msg.gen != m.albumPage.gen || m.sub != subAlbum {
		return nil
	}
	d := &m.albumPage
	if msg.page <= 1 {
		d.loading = false
		d.err = msg.err
		if msg.err != nil {
			if errors.Is(msg.err, kugou.ErrNotLoggedIn) {
				m.auth = authLoggedOut
			}
			return nil
		}
		d.songs = msg.songs
		d.page = 1
		d.hasMore = msg.hasMore
		m.seedLiked(msg.songs)
		m.setContentState(contentState{})
		m.clampContent(m.contentInnerHeight())
		m.status = m.albumStatus()
		return nil
	}
	d.loadingMore = false
	if msg.err != nil {
		d.err = msg.err
		return nil
	}
	d.songs = append(d.songs, msg.songs...)
	m.seedLiked(msg.songs)
	d.page = msg.page
	d.hasMore = msg.hasMore
	m.clampContent(m.contentInnerHeight())
	return nil
}

func (m *Model) onArtistResolveMsg(msg artistResolveMsg) tea.Cmd {
	if msg.gen != m.artistGen {
		return nil
	}
	if msg.err != nil {
		m.status = "查找歌手失败：" + errReason(msg.err) + " · 可用 / 搜索"
		return nil
	}
	if len(msg.hits) == 0 {
		m.status = "没有找到歌手「" + msg.name + "」· 可用 / 搜索"
		return nil
	}
	hit := msg.hits[0]
	m.status = "找到歌手「" + hit.Name + "」· 正在打开…"
	return m.openArtist(hit.ID, hit.Name)
}

// ---- 歌手页 Tab/排序 ----

func (m *Model) toggleArtistTab() tea.Cmd {
	m.artistPage.tab = (m.artistPage.tab + 1) % 2
	m.setContentState(contentState{})
	m.clampContent(m.contentInnerHeight())
	m.status = m.artistStatus()
	if m.artistPage.tab == 1 && !m.artistPage.albumsLoading && m.artistPage.albumsPage == 0 {
		return m.loadArtistAlbums()
	}
	return nil
}

func (m *Model) loadArtistAlbums() tea.Cmd {
	if m.api == nil {
		return nil
	}
	if _, ok := m.api.(artistDataAPI); !ok {
		return nil
	}
	m.artistPage.albumsGen++
	m.artistPage.albumsLoading = true
	m.artistPage.albumsErr = nil
	return artistAlbumsCmd(m.api, m.artistPage.artist.ID, 1, m.artistPage.sort, m.artistPage.albumsGen)
}

func (m *Model) toggleArtistSort() tea.Cmd {
	if m.artistPage.sort == kugou.ArtistSortHot {
		m.artistPage.sort = kugou.ArtistSortNew
	} else {
		m.artistPage.sort = kugou.ArtistSortHot
	}
	m.artistPage.songsGen++
	m.artistPage.albumsGen++
	m.artistPage.songsLoading = true
	m.artistPage.songsErr = nil
	m.artistPage.albumsLoading = true
	m.artistPage.albumsErr = nil
	m.artistPage.songsPage = 0
	m.artistPage.albumsPage = 0
	m.setContentState(contentState{})
	status := m.artistStatus()
	m.status = status + " · 正在重新加载…"
	return tea.Batch(
		artistSongsCmd(m.api, m.artistPage.artist.ID, 1, m.artistPage.sort, m.artistPage.songsGen),
		artistAlbumsCmd(m.api, m.artistPage.artist.ID, 1, m.artistPage.sort, m.artistPage.albumsGen),
	)
}

func artistSortLabel(s kugou.ArtistSort) string {
	if s == kugou.ArtistSortNew {
		return "最新"
	}
	return "最热"
}

func (m Model) artistStatus() string {
	a := m.artistPage
	name := a.artist.Name
	if name == "" {
		name = "歌手"
	}
	tab := "单曲"
	count := len(a.songs)
	if a.tab == 1 {
		tab = "专辑"
		count = len(a.albums)
	}
	return fmt.Sprintf("歌手 %s · %s %d 项 · %s · Tab 切换 · s 排序 · Enter 播放/打开",
		name, tab, count, artistSortLabel(a.sort))
}

func (m Model) albumStatus() string {
	return fmt.Sprintf("专辑 %s · %d 首 · Enter 播放 · n/b 切歌 · Esc 返回歌手",
		m.albumPage.album.Name, len(m.albumPage.songs))
}

// ---- 探索发现状态文案 ----

func (m Model) exploreStatus() string {
	if m.sub != subNone {
		switch m.sub {
		case subPlaylist:
			if m.detail {
				return fmt.Sprintf("歌单「%s」· %d 首 · Enter 播放 · c 收藏 · f 加入其他歌单 · Esc 返回探索",
					m.detailState.playlist.Name, len(m.detailState.songs))
			}
		case subChart:
			return fmt.Sprintf("榜单「%s」· %d 首 · Enter 播放 · Esc 返回榜单列表",
				m.chartDetail.chart.Name, len(m.chartDetail.songs))
		case subArtist:
			return m.artistStatus()
		case subAlbum:
			return m.albumStatus()
		}
	}
	if m.api == nil {
		return "数据服务未接入 · 无法加载探索发现 · 1–8 切页"
	}
	if _, ok := m.api.(exploreDataAPI); !ok {
		return "当前数据源未接入探索发现 · 1–8 切页"
	}
	prefix := ""
	if m.auth == authLoggedOut {
		prefix = "未登录 · 可浏览公开内容 · F5 扫码登录 · "
	}
	s := m.explore
	switch s.section {
	case exploreCards:
		switch {
		case s.cardsLoading && len(s.cards) == 0:
			return prefix + "正在加载推荐卡片…"
		case s.cardsErr != nil && len(s.cards) == 0:
			return prefix + "推荐卡片加载失败：" + errReason(s.cardsErr) + " · r 重试"
		case len(s.cards) == 0:
			return prefix + "暂无推荐卡片 · r 刷新 · Tab 看歌单广场"
		default:
			return fmt.Sprintf("%s推荐卡片 · %d 张 · Tab 切栏目 · ←/→↑/↓ 移动 · Enter 播放/进入", prefix, len(s.cards))
		}
	case explorePlaylists:
		tag := "推荐"
		if len(s.tags) > 0 && s.tagSel < len(s.tags) {
			tag = s.tags[s.tagSel].Name
		}
		switch {
		case s.playlistsLoading && len(s.playlists) == 0:
			return prefix + "正在加载分类「" + tag + "」的歌单…"
		case s.playlistsErr != nil && len(s.playlists) == 0:
			return prefix + "歌单加载失败：" + errReason(s.playlistsErr) + " · r 重试"
		case len(s.playlists) == 0:
			return prefix + "分类「" + tag + "」暂无歌单 · r 刷新 · ←/→ 换分类"
		default:
			hint := "↑ 进分类 · Enter 打开歌单"
			if m.playlistCollectSupported() {
				hint = "c 收藏/取消收藏 · " + hint
			}
			return fmt.Sprintf("%s歌单广场 · 分类「%s」· %d 个 · %s", prefix, tag, len(s.playlists), hint)
		}
	case exploreCharts:
		switch {
		case s.chartsLoading && len(s.charts) == 0:
			return prefix + "正在加载榜单…"
		case s.chartsErr != nil && len(s.charts) == 0:
			return prefix + "榜单加载失败：" + errReason(s.chartsErr) + " · r 重试"
		case len(s.charts) == 0:
			return prefix + "暂无榜单 · r 刷新 · Tab 回综合"
		default:
			return fmt.Sprintf("%s榜单 · %d 个 · Enter 查看完整榜单", prefix, len(s.charts))
		}
	}
	return prefix + "探索发现"
}

// ---- 列表数据 ----

func (m Model) exploreSectionCount() int {
	switch m.explore.section {
	case exploreCards:
		return len(m.explore.cards)
	case explorePlaylists:
		return len(m.explore.playlists)
	case exploreCharts:
		return len(m.explore.charts)
	}
	return 0
}

// secondaryCount 返回探索二级页的真实条目数。
func (m Model) secondaryCount() int {
	if m.page != PageExplore {
		return 0
	}
	switch m.sub {
	case subPlaylist:
		return len(m.detailState.songs)
	case subChart:
		return len(m.chartDetail.songs)
	case subArtist:
		if m.artistPage.tab == 1 {
			return len(m.artistPage.albums)
		}
		return len(m.artistPage.songs)
	case subAlbum:
		return len(m.albumPage.songs)
	}
	return 0
}

func (m Model) secondarySongs() []kugou.Song {
	if m.page != PageExplore {
		return nil
	}
	switch m.sub {
	case subPlaylist:
		return m.detailState.songs
	case subChart:
		return m.chartDetail.songs
	case subArtist:
		if m.artistPage.tab == 0 {
			return m.artistPage.songs
		}
	case subAlbum:
		return m.albumPage.songs
	}
	return nil
}

// ---- 探索分页加载 ----

func (m *Model) maybeLoadExplorePlaylists() tea.Cmd {
	s := &m.explore
	if m.api == nil || !s.playlistsMore || s.playlistsLoading || s.playlistsLoadingMore {
		return nil
	}
	st := m.contentState()
	if st.sel < len(s.playlists)-1 {
		return nil
	}
	s.genPlaylists++
	s.playlistsLoadingMore = true
	s.playlistsErr = nil
	m.status = fmt.Sprintf("正在加载第 %d 页歌单…", s.playlistsPage+1)
	return explorePlaylistsCmd(m.api, s.tagID(), s.playlistsPage+1, s.genPlaylists)
}

func (m *Model) maybeLoadChartMore() tea.Cmd {
	d := &m.chartDetail
	if m.api == nil || !d.hasMore || d.loading || d.loadingMore {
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
	return chartSongsCmd(m.api, d.chart, d.page+1, d.gen)
}

func (m *Model) maybeLoadArtistSongsMore() tea.Cmd {
	a := &m.artistPage
	if m.api == nil || !a.songsMore || a.songsLoading || a.songsLoadingMore {
		return nil
	}
	st := m.contentState()
	if st.sel < len(a.songs)-1 {
		return nil
	}
	a.songsGen++
	a.songsLoadingMore = true
	a.songsErr = nil
	m.status = fmt.Sprintf("正在加载第 %d 页单曲…", a.songsPage+1)
	return artistSongsCmd(m.api, a.artist.ID, a.songsPage+1, a.sort, a.songsGen)
}

func (m *Model) maybeLoadArtistAlbumsMore() tea.Cmd {
	a := &m.artistPage
	if m.api == nil || !a.albumsMore || a.albumsLoading || a.albumsLoadingMore {
		return nil
	}
	st := m.contentState()
	if st.sel < len(a.albums)-1 {
		return nil
	}
	a.albumsGen++
	a.albumsLoadingMore = true
	a.albumsErr = nil
	m.status = fmt.Sprintf("正在加载第 %d 页专辑…", a.albumsPage+1)
	return artistAlbumsCmd(m.api, a.artist.ID, a.albumsPage+1, a.sort, a.albumsGen)
}

func (m *Model) maybeLoadAlbumMore() tea.Cmd {
	d := &m.albumPage
	if m.api == nil || !d.hasMore || d.loading || d.loadingMore {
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
	return albumSongsCmd(m.api, d.album.ID, d.page+1, d.gen)
}
