package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
)

// 搜索增强（phase 2）：建议、热搜、专辑/歌手搜索分页与综合搜索回退。
// 全部通过窄接口可选调用，kugou.MusicAPI 的既有签名保持不变。

type albumSearchAPI interface {
	SearchAlbums(ctx context.Context, keyword string, page int, sort kugou.AlbumSearchSort) ([]kugou.AlbumHit, bool, error)
}

type artistSearchAPI interface {
	SearchArtists(ctx context.Context, keyword string, page int) ([]kugou.ArtistHit, bool, error)
}

type searchSuggestAPI interface {
	SearchSuggest(ctx context.Context, keyword string, limit int) ([]string, error)
}

type hotSearchAPI interface {
	HotSearches(ctx context.Context) ([]kugou.HotSearchGroup, error)
}

type complexSearchAPI interface {
	ComplexSearch(ctx context.Context, keyword string, page int) (kugou.ComplexSearchResult, error)
}

var (
	_ albumSearchAPI   = (*kugou.Client)(nil)
	_ artistSearchAPI  = (*kugou.Client)(nil)
	_ searchSuggestAPI = (*kugou.Client)(nil)
	_ hotSearchAPI     = (*kugou.Client)(nil)
	_ complexSearchAPI = (*kugou.Client)(nil)
)

type hotSearchState struct {
	groups  []kugou.HotSearchGroup
	loading bool
	loaded  bool
	err     error
}

// ---- 异步消息 ----

type searchAlbumsMsg struct {
	gen     uint64
	keyword string
	page    int
	albums  []kugou.AlbumHit
	hasMore bool
	err     error
}

type searchArtistsMsg struct {
	gen     uint64
	keyword string
	page    int
	artists []kugou.ArtistHit
	hasMore bool
	err     error
}

type searchSuggestDebounceMsg struct {
	gen     uint64
	keyword string
}

type searchSuggestMsg struct {
	gen     uint64
	keyword string
	hints   []string
	err     error
}

type hotSearchMsg struct {
	gen    uint64
	groups []kugou.HotSearchGroup
	err    error
}

type complexSearchMsg struct {
	gen    uint64
	result kugou.ComplexSearchResult
	err    error
}

// ---- 请求命令 ----

func searchAlbumsCmd(api kugou.MusicAPI, keyword string, page int, gen uint64) tea.Cmd {
	search, ok := api.(albumSearchAPI)
	if !ok {
		return nil
	}
	return func() tea.Msg {
		albums, hasMore, err := search.SearchAlbums(context.Background(), keyword, page, kugou.AlbumSearchSortAll)
		return searchAlbumsMsg{gen: gen, keyword: keyword, page: page, albums: albums, hasMore: hasMore, err: err}
	}
}

func searchArtistsCmd(api kugou.MusicAPI, keyword string, page int, gen uint64) tea.Cmd {
	search, ok := api.(artistSearchAPI)
	if !ok {
		return nil
	}
	return func() tea.Msg {
		artists, hasMore, err := search.SearchArtists(context.Background(), keyword, page)
		return searchArtistsMsg{gen: gen, keyword: keyword, page: page, artists: artists, hasMore: hasMore, err: err}
	}
}

func searchSuggestCmd(api kugou.MusicAPI, keyword string, gen uint64) tea.Cmd {
	search, ok := api.(searchSuggestAPI)
	if !ok {
		return nil
	}
	return func() tea.Msg {
		hints, err := search.SearchSuggest(context.Background(), keyword, 8)
		return searchSuggestMsg{gen: gen, keyword: keyword, hints: hints, err: err}
	}
}

func hotSearchCmd(api kugou.MusicAPI, gen uint64) tea.Cmd {
	search, ok := api.(hotSearchAPI)
	if !ok {
		return nil
	}
	return func() tea.Msg {
		groups, err := search.HotSearches(context.Background())
		return hotSearchMsg{gen: gen, groups: groups, err: err}
	}
}

func complexSearchCmd(api kugou.MusicAPI, keyword string, page int, gen uint64) tea.Cmd {
	search, ok := api.(complexSearchAPI)
	if !ok {
		return nil
	}
	return func() tea.Msg {
		result, err := search.ComplexSearch(context.Background(), keyword, page)
		return complexSearchMsg{gen: gen, result: result, err: err}
	}
}

// startCategorySearch 发起四类分类搜索。专辑/歌手只在数据源实现对应窄接口
// 时请求；未实现时标记完成，不阻塞歌曲/歌单结果，也不报内部错误。
func (m *Model) startCategorySearch(keyword string, gen uint64) tea.Cmd {
	s := &m.search
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return nil
	}
	cmds := make([]tea.Cmd, 0, 4)
	cmds = append(cmds, searchSongsCmd(m.api, keyword, gen), searchPlaylistsCmd(m.api, keyword, gen))

	if _, ok := m.api.(albumSearchAPI); ok {
		s.albumsSupported = true
		s.albumsLoading = true
		s.albumsDone = false
		cmds = append(cmds, searchAlbumsCmd(m.api, keyword, 1, gen))
	} else {
		s.albumsSupported = false
		s.albumsLoading = false
		s.albumsDone = true
	}
	if _, ok := m.api.(artistSearchAPI); ok {
		s.artistsSupported = true
		s.artistsLoading = true
		s.artistsDone = false
		cmds = append(cmds, searchArtistsCmd(m.api, keyword, 1, gen))
	} else {
		s.artistsSupported = false
		s.artistsLoading = false
		s.artistsDone = true
	}
	return tea.Batch(cmds...)
}

// startComplexOrCategorySearch 在显式启用综合搜索且数据源支持时先走一次
// 综合请求；否则返回 nil，由调用方走分类搜索。
func (m *Model) startComplexOrCategorySearch(keyword string, gen uint64) tea.Cmd {
	if !m.complex || m.api == nil {
		return nil
	}
	if _, ok := m.api.(complexSearchAPI); !ok {
		return nil
	}
	s := &m.search
	s.albumsSupported = true
	s.albumsLoading = true
	s.albumsDone = false
	s.artistsSupported = true
	s.artistsLoading = true
	s.artistsDone = false
	return complexSearchCmd(m.api, keyword, 1, gen)
}

func (m *Model) onSearchAlbumsMsg(msg searchAlbumsMsg) {
	if msg.gen != m.searchGen {
		return
	}
	s := &m.search
	s.albumsSupported = true
	if msg.page <= 1 {
		s.albumsLoading = false
		s.albumsDone = true
		s.albumsErr = msg.err
		if msg.err == nil {
			s.albums = msg.albums
			s.albumsPage = 1
			s.albumsMore = msg.hasMore
		}
	} else {
		s.albumsLoadingMore = false
		if msg.err != nil {
			s.albumsErr = msg.err
			m.status = "加载更多专辑失败：" + errReason(msg.err) + " · 可继续滚动重试"
			return
		}
		s.albumsErr = nil
		s.albums = append(s.albums, msg.albums...)
		s.albumsPage = msg.page
		s.albumsMore = msg.hasMore
	}
	m.afterSearchResult()
}

func (m *Model) onSearchArtistsMsg(msg searchArtistsMsg) {
	if msg.gen != m.searchGen {
		return
	}
	s := &m.search
	s.artistsSupported = true
	if msg.page <= 1 {
		s.artistsLoading = false
		s.artistsDone = true
		s.artistsErr = msg.err
		if msg.err == nil {
			s.artists = msg.artists
			s.artistsPage = 1
			s.artistsMore = msg.hasMore
		}
	} else {
		s.artistsLoadingMore = false
		if msg.err != nil {
			s.artistsErr = msg.err
			m.status = "加载更多歌手失败：" + errReason(msg.err) + " · 可继续滚动重试"
			return
		}
		s.artistsErr = nil
		s.artists = append(s.artists, msg.artists...)
		s.artistsPage = msg.page
		s.artistsMore = msg.hasMore
	}
	m.afterSearchResult()
}

// onComplexSearchMsg 只在分类明确时采用综合结果；空结果、错误或只含未知
// 分区时回退到分类搜索，且不把内部错误拼进用户文案。
func (m *Model) onComplexSearchMsg(msg complexSearchMsg) tea.Cmd {
	if msg.gen != m.searchGen {
		return nil
	}
	if msg.err != nil || !complexHasKnownSection(msg.result) {
		return m.startCategorySearch(m.searchQuery, m.searchGen)
	}
	s := &m.search
	if section, ok := msg.result.Section("song"); ok {
		s.songs = section.Songs
		s.songsTotal = section.Total
		m.seedLiked(section.Songs)
	}
	if section, ok := msg.result.Section("collect"); ok {
		s.playlists = section.Playlists
	} else if section, ok := msg.result.Section("special"); ok {
		s.playlists = section.Playlists
	}
	if section, ok := msg.result.Section("album"); ok {
		s.albumsSupported = true
		s.albums = section.Albums
		s.albumsPage = 1
		s.albumsMore = section.Total > len(section.Albums)
	} else {
		s.albumsSupported = false
	}
	if section, ok := msg.result.Section("author"); ok {
		s.artistsSupported = true
		s.artists = section.Artists
		s.artistsPage = 1
		s.artistsMore = section.Total > len(section.Artists)
	} else {
		s.artistsSupported = false
	}
	s.songsLoading, s.playlistsLoading = false, false
	s.albumsLoading, s.artistsLoading = false, false
	s.songsDone, s.playlistsDone = true, true
	s.albumsDone, s.artistsDone = true, true
	s.songsErr, s.playlistsErr = nil, nil
	s.albumsErr, s.artistsErr = nil, nil
	m.afterSearchResult()
	return nil
}

func complexHasKnownSection(result kugou.ComplexSearchResult) bool {
	for _, section := range result.Sections {
		switch strings.ToLower(strings.TrimSpace(section.Type)) {
		case "song", "collect", "special", "album", "author":
			return true
		}
	}
	return false
}

// maybeLoadSearchMore 在专辑/歌手结果滚到底时加载下一页；歌曲/歌单保持
// v1 的第一页行为。
func (m *Model) maybeLoadSearchMore() tea.Cmd {
	if m.page != PageSearch || m.api == nil {
		return nil
	}
	s := &m.search
	switch s.kind {
	case searchKindAlbums:
		if !s.albumsMore || s.albumsLoading || s.albumsLoadingMore {
			return nil
		}
		if st := m.contentState(); st.sel < len(s.albums)-1 {
			return nil
		}
		s.albumsLoadingMore = true
		s.albumsErr = nil
		m.status = fmt.Sprintf("正在加载第 %d 页专辑…", s.albumsPage+1)
		return searchAlbumsCmd(m.api, m.searchQuery, s.albumsPage+1, m.searchGen)
	case searchKindArtists:
		if !s.artistsMore || s.artistsLoading || s.artistsLoadingMore {
			return nil
		}
		if st := m.contentState(); st.sel < len(s.artists)-1 {
			return nil
		}
		s.artistsLoadingMore = true
		s.artistsErr = nil
		m.status = fmt.Sprintf("正在加载第 %d 页歌手…", s.artistsPage+1)
		return searchArtistsCmd(m.api, m.searchQuery, s.artistsPage+1, m.searchGen)
	}
	return nil
}

// activateSearchSelected 处理搜索页 Enter/双击：歌曲直接起播，专辑/歌手
// 进入复用探索二级页的详情页。
func (m *Model) activateSearchSelected() tea.Cmd {
	idx := m.contentState().sel
	switch m.search.kind {
	case searchKindAlbums:
		if idx < 0 || idx >= len(m.search.albums) {
			m.status = "当前没有可打开的专辑 · r 重试 · / 重新搜索"
			return nil
		}
		return m.enterSearchAlbum(m.search.albums[idx])
	case searchKindArtists:
		if idx < 0 || idx >= len(m.search.artists) {
			m.status = "当前没有可打开的歌手 · r 重试 · / 重新搜索"
			return nil
		}
		return m.enterSearchArtist(m.search.artists[idx])
	}
	return m.playSelected()
}

// enterSearchAlbum 记录搜索页位置后切到探索壳的专辑二级页；Esc 返回搜索页
// 时由返回栈恢复查询与选中位置。
func (m *Model) enterSearchAlbum(hit kugou.AlbumHit) tea.Cmd {
	if m.api == nil {
		m.pushModal(newLoginModal("浏览专辑需要在线数据服务。"))
		return nil
	}
	if _, ok := m.api.(albumDataAPI); !ok {
		m.status = "当前数据源未接入专辑页 · Enter 播放歌曲 · / 重新搜索"
		return nil
	}
	if strings.TrimSpace(hit.ID) == "" {
		m.status = "专辑缺少 ID · v 切换类型 · / 重新搜索"
		return nil
	}
	m.pushBack()
	m.page = PageExplore
	m.navIdx = int(PageExplore) - 1
	m.sub = subAlbum
	m.detail = false
	m.focus = FocusContent
	m.setContentState(contentState{})
	m.recomputeLayout()

	album := kugou.Album{ID: hit.ID, Name: hit.Name, Artists: hit.Artists}
	m.albumPage.gen++
	m.albumPage = albumPageState{album: album, loading: true, gen: m.albumPage.gen}
	m.status = "正在打开专辑「" + album.Name + "」…"
	return tea.Batch(
		albumDetailCmd(m.api, album.ID, m.albumPage.gen),
		albumSongsCmd(m.api, album.ID, 1, m.albumPage.gen),
	)
}

// enterSearchArtist 与 enterSearchAlbum 同构，返回时回到搜索页原选中项。
func (m *Model) enterSearchArtist(hit kugou.ArtistHit) tea.Cmd {
	if m.api == nil {
		m.pushModal(newLoginModal("浏览歌手需要在线数据服务。"))
		return nil
	}
	if _, ok := m.api.(artistDataAPI); !ok {
		m.status = "当前数据源未接入歌手页 · Enter 播放歌曲 · / 重新搜索"
		return nil
	}
	if strings.TrimSpace(hit.ID) == "" {
		m.status = "歌手缺少 ID · v 切换类型 · / 重新搜索"
		return nil
	}
	m.pushBack()
	m.page = PageExplore
	m.navIdx = int(PageExplore) - 1
	m.sub = subArtist
	m.detail = false
	m.focus = FocusContent
	m.setContentState(contentState{})
	m.recomputeLayout()

	m.artistPage.gen++
	m.artistPage.songsGen++
	m.artistPage.albumsGen++
	m.artistPage = artistPageState{
		artist:    kugou.Artist{ID: hit.ID, Name: hit.Name, FansCount: hit.FansCount},
		loading:   true,
		sort:      kugou.ArtistSortHot,
		gen:       m.artistPage.gen,
		songsGen:  m.artistPage.songsGen,
		albumsGen: m.artistPage.albumsGen,
	}
	m.status = "正在打开歌手「" + hit.Name + "」…"
	return tea.Batch(
		artistDetailCmd(m.api, hit.ID, m.artistPage.gen),
		artistSongsCmd(m.api, hit.ID, 1, m.artistPage.sort, m.artistPage.songsGen),
	)
}

// ---- 搜索弹窗：热搜与输入建议 ----

// startHotSearches 在空搜索弹窗首次打开时加载热搜；失败静默，不阻塞输入。
func (m *Model) startHotSearches() tea.Cmd {
	if m.api == nil {
		return nil
	}
	if _, ok := m.api.(hotSearchAPI); !ok {
		return nil
	}
	if m.hot.loading {
		return nil
	}
	// 上次失败时下次打开搜索窗再试一次；成功结果跨弹窗复用。
	if m.hot.loaded && m.hot.err == nil {
		return nil
	}
	m.hotGen++
	m.hot.loading = true
	return hotSearchCmd(m.api, m.hotGen)
}

func (m *Model) onHotSearchMsg(msg hotSearchMsg) {
	if msg.gen != m.hotGen {
		return
	}
	m.hot.loading = false
	m.hot.loaded = true
	m.hot.err = msg.err
	if msg.err == nil {
		m.hot.groups = msg.groups
	}
}

// scheduleSearchSuggest 在输入变化后启动 250ms 防抖；空词与不支持建议的
// 数据源都不发请求。每次输入递增弹窗内代次，旧计时与旧回包自动失效。
func (m *Model) scheduleSearchSuggest(top *Modal) tea.Cmd {
	top.HintGen++
	top.Hints = nil
	top.HintSel = -1
	if m.api == nil {
		return nil
	}
	if _, ok := m.api.(searchSuggestAPI); !ok {
		return nil
	}
	keyword := strings.TrimSpace(top.Text)
	if keyword == "" {
		return nil
	}
	gen := top.HintGen
	return tea.Tick(250*time.Millisecond, func(time.Time) tea.Msg {
		return searchSuggestDebounceMsg{gen: gen, keyword: keyword}
	})
}

func (m *Model) onSearchSuggestDebounce(msg searchSuggestDebounceMsg) tea.Cmd {
	top := m.searchModalPtr()
	if top == nil || top.HintGen != msg.gen {
		return nil
	}
	if strings.TrimSpace(top.Text) != msg.keyword {
		return nil
	}
	return searchSuggestCmd(m.api, msg.keyword, msg.gen)
}

func (m *Model) onSearchSuggestMsg(msg searchSuggestMsg) {
	top := m.searchModalPtr()
	if top == nil {
		return
	}
	if top.HintGen != msg.gen || strings.TrimSpace(top.Text) != msg.keyword {
		return
	}
	top.HintSel = -1
	if msg.err != nil {
		top.Hints = nil
		return
	}
	top.Hints = msg.hints
}

// searchModalPtr 返回栈顶搜索窗的可写指针；栈顶不是搜索窗时返回 nil。
func (m *Model) searchModalPtr() *Modal {
	if len(m.modals) == 0 {
		return nil
	}
	top := &m.modals[len(m.modals)-1]
	if top.Kind != ModalSearch {
		return nil
	}
	return top
}

// hotWords 汇总热搜词用于空态展示，保持上游分组顺序，最多 8 条。
func (m Model) hotWords() []string {
	words := make([]string, 0, 8)
	seen := map[string]struct{}{}
	for _, group := range m.hot.groups {
		for _, word := range group.Words {
			keyword := strings.TrimSpace(word.Keyword)
			if keyword == "" {
				continue
			}
			if _, ok := seen[keyword]; ok {
				continue
			}
			seen[keyword] = struct{}{}
			words = append(words, keyword)
			if len(words) >= 8 {
				return words
			}
		}
	}
	return words
}
