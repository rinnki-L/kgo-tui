package tui

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
	"github.com/rinnki-L/kgo-tui/internal/kugou/fake"
	"github.com/rinnki-L/kgo-tui/internal/player"
)

// enhancedFake 在基础假实现上补齐搜索增强窄接口；不访问网络。
type enhancedFake struct {
	*fake.API

	albumPages  [][]kugou.AlbumHit
	artistPages [][]kugou.ArtistHit

	suggestCalls []string
	hints        []string
	hotGroups    []kugou.HotSearchGroup

	complexResult kugou.ComplexSearchResult
	complexErr    error
}

func newEnhancedFake() *enhancedFake {
	return &enhancedFake{
		API: fake.New(),
		albumPages: [][]kugou.AlbumHit{
			{
				{ID: "al1", Name: "示例专辑一", Artists: []string{"示例歌手"}, SongCount: 12},
				{ID: "al2", Name: "示例专辑二", Artists: []string{"合作歌手"}, SongCount: 8},
			},
			{
				{ID: "al3", Name: "示例专辑三", Artists: []string{"示例歌手"}, SongCount: 5},
			},
		},
		artistPages: [][]kugou.ArtistHit{
			{
				{ID: "ar1", Name: "示例歌手", FansCount: 100},
				{ID: "ar2", Name: "合作歌手", FansCount: 20},
			},
			{
				{ID: "ar3", Name: "新晋歌手", FansCount: 5},
			},
		},
		hints: []string{"示例建议一", "示例建议二"},
		hotGroups: []kugou.HotSearchGroup{{
			Name: "热搜榜",
			Words: []kugou.HotSearchWord{
				{Rank: 1, Keyword: "热词一"},
				{Rank: 2, Keyword: "热词二"},
			},
		}},
	}
}

func (a *enhancedFake) SearchAlbums(_ context.Context, _ string, page int, _ kugou.AlbumSearchSort) ([]kugou.AlbumHit, bool, error) {
	if page < 1 || page > len(a.albumPages) {
		return []kugou.AlbumHit{}, false, nil
	}
	return a.albumPages[page-1], page < len(a.albumPages), nil
}

func (a *enhancedFake) SearchArtists(_ context.Context, _ string, page int) ([]kugou.ArtistHit, bool, error) {
	if page < 1 || page > len(a.artistPages) {
		return []kugou.ArtistHit{}, false, nil
	}
	return a.artistPages[page-1], page < len(a.artistPages), nil
}

func (a *enhancedFake) SearchSuggest(_ context.Context, keyword string, _ int) ([]string, error) {
	a.suggestCalls = append(a.suggestCalls, keyword)
	return a.hints, nil
}

func (a *enhancedFake) HotSearches(_ context.Context) ([]kugou.HotSearchGroup, error) {
	return a.hotGroups, nil
}

func (a *enhancedFake) ComplexSearch(_ context.Context, _ string, _ int) (kugou.ComplexSearchResult, error) {
	if a.complexErr != nil {
		return kugou.ComplexSearchResult{Sections: []kugou.ComplexSection{}}, a.complexErr
	}
	return a.complexResult, nil
}

func (a *enhancedFake) AlbumDetail(_ context.Context, albumID string) (kugou.Album, error) {
	return kugou.Album{ID: albumID, Name: "示例专辑一", Artists: []string{"示例歌手"}}, nil
}

func (a *enhancedFake) AlbumSongs(_ context.Context, _ string, _ int) ([]kugou.Song, bool, error) {
	return a.Songs, false, nil
}

func (a *enhancedFake) ArtistDetail(_ context.Context, artistID string) (kugou.Artist, error) {
	return kugou.Artist{ID: artistID, Name: "示例歌手", FansCount: 100}, nil
}

func (a *enhancedFake) ArtistSongs(_ context.Context, _ string, _ int, _ kugou.ArtistSort) ([]kugou.Song, bool, error) {
	return a.Songs, false, nil
}

func (a *enhancedFake) ArtistAlbums(_ context.Context, _ string, _ int, _ kugou.ArtistSort) ([]kugou.Album, bool, error) {
	return []kugou.Album{{ID: "al1", Name: "示例专辑一"}}, false, nil
}

// execCmdDeep 执行命令，并继续执行 Update 返回的后续命令（用于综合搜索
// 回退这类“消息处理里再发命令”的链路）；不等待 tick。
func execCmdDeep(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	if cmd == nil {
		return m
	}
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, c := range batch {
			m = execCmdDeep(t, m, c)
		}
		return m
	}
	if _, ok := msg.(tickMsg); ok {
		return m
	}
	next, nextCmd := m.Update(msg)
	return execCmdDeep(t, next.(Model), nextCmd)
}

func enhancedSearched(t *testing.T, api *enhancedFake, keyword string) Model {
	t.Helper()
	m := newSizedAPI(t, 120, 40, api)
	m, _ = press(t, m, keyPress('/', "/"))
	m = typed(t, m, keyword)
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	return execCmd(t, next, cmd)
}

func TestSearchFourKindsAndOpenAlbum(t *testing.T) {
	api := newEnhancedFake()
	m := enhancedSearched(t, api, "示例")
	if m.search.kind != searchKindSongs {
		t.Fatalf("默认结果类型 = %v, want 歌曲", m.search.kind)
	}
	for _, kind := range []searchKind{searchKindPlaylists, searchKindAlbums, searchKindArtists, searchKindSongs} {
		m, _ = press(t, m, keyPress('v', "v"))
		if m.search.kind != kind {
			t.Fatalf("v 后类型 = %v, want %v", m.search.kind, kind)
		}
	}

	// 回到专辑类型，选中第二张后 Enter 进入专辑页；Esc 回到搜索并保位。
	m, _ = press(t, m, keyPress('v', "v"))
	m, _ = press(t, m, keyPress('v', "v"))
	if m.search.kind != searchKindAlbums {
		t.Fatalf("类型 = %v, want 专辑", m.search.kind)
	}
	m, _ = press(t, m, keyPress(tea.KeyDown, ""))
	if sel := m.contentState().sel; sel != 1 {
		t.Fatalf("专辑选中 = %d, want 1", sel)
	}
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = execCmd(t, next, cmd)
	if m.Page() != PageExplore || m.sub != subAlbum {
		t.Fatalf("进入专辑后 page/sub = %v/%v, want 探索/专辑", m.Page(), m.sub)
	}
	if frame := plainContent(m.View()); !strings.Contains(frame, "示例专辑一") {
		t.Fatalf("专辑页缺少名称：\n%s", frame)
	}
	m, _ = press(t, m, keyPress(tea.KeyEsc, ""))
	if m.Page() != PageSearch || m.search.kind != searchKindAlbums {
		t.Fatalf("返回后 page/kind = %v/%v, want 搜索/专辑", m.Page(), m.search.kind)
	}
	if sel := m.contentState().sel; sel != 1 {
		t.Fatalf("返回后专辑选中 = %d, want 1", sel)
	}
}

func TestSearchAlbumArtistPagination(t *testing.T) {
	api := newEnhancedFake()
	m := enhancedSearched(t, api, "示例")
	m, _ = press(t, m, keyPress('v', "v"))
	m, _ = press(t, m, keyPress('v', "v")) // 专辑
	if len(m.search.albums) != 2 || !m.search.albumsMore {
		t.Fatalf("专辑第一页 = %d more=%v", len(m.search.albums), m.search.albumsMore)
	}
	next, cmd := press(t, m, keyPress(tea.KeyEnd, ""))
	m = execCmd(t, next, cmd)
	if len(m.search.albums) != 3 || m.search.albumsMore || m.search.albumsPage != 2 {
		t.Fatalf("专辑分页后 len=%d more=%v page=%d", len(m.search.albums), m.search.albumsMore, m.search.albumsPage)
	}

	m, _ = press(t, m, keyPress('v', "v")) // 歌手
	if len(m.search.artists) != 2 || !m.search.artistsMore {
		t.Fatalf("歌手第一页 = %d more=%v", len(m.search.artists), m.search.artistsMore)
	}
	next, cmd = press(t, m, keyPress(tea.KeyEnd, ""))
	m = execCmd(t, next, cmd)
	if len(m.search.artists) != 3 || m.search.artistsMore || m.search.artistsPage != 2 {
		t.Fatalf("歌手分页后 len=%d more=%v page=%d", len(m.search.artists), m.search.artistsMore, m.search.artistsPage)
	}
}

func TestSearchHotWordsAndSuggestDebounce(t *testing.T) {
	api := newEnhancedFake()
	m := newSizedAPI(t, 120, 40, api)
	m, hotCmd := press(t, m, keyPress('/', "/"))
	m = execCmd(t, m, hotCmd)
	if frame := plainContent(m.View()); !strings.Contains(frame, "热搜") || !strings.Contains(frame, "热词一") {
		t.Fatalf("空搜索窗未显示热搜：\n%s", frame)
	}
	m, _ = press(t, m, keyPress(tea.KeyDown, ""))
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = execCmd(t, next, cmd)
	if m.searchQuery != "热词一" || m.Page() != PageSearch {
		t.Fatalf("热搜直接搜索失败：query=%q page=%v", m.searchQuery, m.Page())
	}

	// 输入建议：未到防抖时间不发请求，代次旧的计时与回包都被丢弃。
	api2 := newEnhancedFake()
	m2 := newSizedAPI(t, 120, 40, api2)
	m2, _ = press(t, m2, keyPress('/', "/"))
	next, debounce := press(t, m2, keyPress('a', "a"))
	m2 = next
	if len(api2.suggestCalls) != 0 {
		t.Fatalf("输入后立即请求建议：%v", api2.suggestCalls)
	}
	top := m2.modals[len(m2.modals)-1]
	oldGen := top.HintGen
	if debounce == nil || oldGen == 0 {
		t.Fatalf("应启动防抖：cmd=%v gen=%d", debounce, oldGen)
	}
	// 再输入一个字符，旧防抖代次失效。
	next, _ = press(t, m2, keyPress('b', "b"))
	m2 = next
	if top := m2.modals[len(m2.modals)-1]; top.HintGen == oldGen {
		t.Fatal("再次输入后建议代次应递增")
	}
	// 旧代次即使被触发也不得发请求。
	next2, staleCmd := m2.Update(searchSuggestDebounceMsg{gen: oldGen, keyword: "a"})
	if staleCmd != nil {
		t.Fatal("过期防抖不应发请求")
	}
	m2 = next2.(Model)
	// 当前代次触发后请求并显示建议。
	top = m2.modals[len(m2.modals)-1]
	next2, suggestCmd := m2.Update(searchSuggestDebounceMsg{gen: top.HintGen, keyword: strings.TrimSpace(top.Text)})
	m2 = execCmd(t, next2.(Model), suggestCmd)
	if len(api2.suggestCalls) != 1 {
		t.Fatalf("建议请求次数 = %d, want 1", len(api2.suggestCalls))
	}
	top = m2.modals[len(m2.modals)-1]
	if len(top.Hints) != 2 {
		t.Fatalf("建议未写入：%+v (gen=%d text=%q calls=%v)", top.Hints, top.HintGen, top.Text, api2.suggestCalls)
	}
	// 过期建议回包不得覆盖；把弹窗代次推进后丢弃旧回包。
	oldMsg := searchSuggestMsg{gen: top.HintGen, keyword: strings.TrimSpace(top.Text), hints: []string{"过期"}}
	m2, _ = press(t, m2, keyPress('c', "c"))
	nextModel, _ := m2.Update(oldMsg)
	stale := nextModel.(Model)
	if top := stale.modals[len(stale.modals)-1]; len(top.Hints) != 0 {
		t.Fatalf("过期建议被写入：%+v", top.Hints)
	}
	// 清空输入后不再请求。
	m2, clearCmd := press(t, m2, keyPress(tea.KeyBackspace, ""))
	m2 = clearCmdModel(m2, clearCmd)
	m2, clearCmd = press(t, m2, tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	_ = clearCmdModel(m2, clearCmd)
	if clearCmd != nil {
		t.Fatal("空关键词不应启动建议请求")
	}
}

// clearCmdModel 仅丢弃防抖命令，保留输入变化后的模型；测试不等待 250ms。
func clearCmdModel(m Model, _ tea.Cmd) Model { return m }

func TestSearchModalEscLayersHints(t *testing.T) {
	api := newEnhancedFake()
	m := newSizedAPI(t, 120, 40, api)
	m, _ = press(t, m, keyPress('/', "/"))
	m = typed(t, m, "示")
	top := m.modals[len(m.modals)-1]
	nextModel, cmd := m.Update(searchSuggestDebounceMsg{gen: top.HintGen, keyword: "示"})
	m = execCmd(t, nextModel.(Model), cmd)
	if top := m.modals[len(m.modals)-1]; len(top.Hints) == 0 {
		t.Fatal("建议未加载，无法验证 Esc 分层")
	}
	m, _ = press(t, m, keyPress(tea.KeyEsc, ""))
	if len(m.modals) != 1 {
		t.Fatal("第一次 Esc 应只收起建议，不关闭搜索窗")
	}
	if top := m.modals[0]; len(top.Hints) != 0 {
		t.Fatalf("建议未收起：%+v", top.Hints)
	}
	m, _ = press(t, m, keyPress(tea.KeyEsc, ""))
	if len(m.modals) != 0 {
		t.Fatal("第二次 Esc 应关闭搜索窗")
	}
	if m.Page() != PageDaily {
		t.Fatalf("关闭搜索窗后回到 %v, want 每日推荐", m.Page())
	}
}

func TestSearchModalFitsSmallTerminal(t *testing.T) {
	for _, size := range []struct{ w, h int }{{120, 40}, {60, 24}, {40, 15}} {
		api := newEnhancedFake()
		m := newSizedAPI(t, size.w, size.h, api)
		next, cmd := press(t, m, keyPress('/', "/"))
		m = execCmd(t, next, cmd)
		// 输入建议会撑高弹窗，同样必须落在终端内。
		m = typed(t, m, "示")
		top := m.modals[len(m.modals)-1]
		nextModel, cmd := m.Update(searchSuggestDebounceMsg{gen: top.HintGen, keyword: "示"})
		m = execCmd(t, nextModel.(Model), cmd)

		assertFullFrame(t, m, size.w, size.h)
		mod := m.modals[len(m.modals)-1]
		x, y, w, h := m.modalRect(mod)
		if x < 0 || y < 0 || x+w > size.w || y+h > size.h {
			t.Fatalf("%dx%d 弹窗越界：x=%d y=%d w=%d h=%d", size.w, size.h, x, y, w, h)
		}
		gotLines := len(strings.Split(m.renderModalBox(mod, w), "\n"))
		if gotLines != m.modalLineCount(mod)+2 {
			t.Fatalf("%dx%d 弹窗行数 = %d, want %d", size.w, size.h, gotLines, m.modalLineCount(mod)+2)
		}
	}
}

func TestComplexSearchFallback(t *testing.T) {
	cases := []struct {
		name string
		api  *enhancedFake
	}{
		{
			name: "请求失败",
			api: func() *enhancedFake {
				api := newEnhancedFake()
				api.complexErr = errors.New("complex search exploded")
				return api
			}(),
		},
		{
			name: "分类不明确",
			api: func() *enhancedFake {
				api := newEnhancedFake()
				api.complexResult = kugou.ComplexSearchResult{Sections: []kugou.ComplexSection{
					{Type: "unknown-kind", Raw: nil},
				}}
				return api
			}(),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := New(player.NewFake(), WithAPI(tc.api), WithAuthState(true), WithComplexSearch(true))
			next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
			m = next.(Model)
			m, _ = press(t, m, keyPress('/', "/"))
			m = typed(t, m, "示例")
			next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
			m = execCmdDeep(t, next.(Model), cmd)
			if len(m.search.songs) == 0 || len(m.search.albums) == 0 {
				t.Fatalf("未回退到分类搜索：songs=%d albums=%d", len(m.search.songs), len(m.search.albums))
			}
			if strings.Contains(m.status, "complex search exploded") {
				t.Fatalf("内部错误泄漏到状态栏：%q", m.status)
			}
		})
	}
}

func TestComplexSearchSuccessShowsFourKinds(t *testing.T) {
	api := newEnhancedFake()
	api.complexResult = kugou.ComplexSearchResult{Sections: []kugou.ComplexSection{
		{Type: "song", Total: 2, Songs: api.Songs},
		{Type: "collect", Playlists: api.PlaylistsData},
		{Type: "album", Total: 1, Albums: api.albumPages[0][:1]},
		{Type: "author", Total: 1, Artists: api.artistPages[0][:1]},
	}}
	m := New(player.NewFake(), WithAPI(api), WithAuthState(true), WithComplexSearch(true))
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m = next.(Model)
	m, _ = press(t, m, keyPress('/', "/"))
	m = typed(t, m, "示例")
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = execCmdDeep(t, next.(Model), cmd)
	if len(m.search.songs) != 2 || len(m.search.playlists) != 1 || len(m.search.albums) != 1 || len(m.search.artists) != 1 {
		t.Fatalf("综合结果未写入：%+v", m.search)
	}
}

func TestPlaybackHistoryPage(t *testing.T) {
	m := loadedDaily(t, 120, 40, fake.New())
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = execCmd(t, next, cmd)
	if len(m.history.songs) != 1 {
		t.Fatalf("起播后本地历史 = %d, want 1", len(m.history.songs))
	}
	m, _ = press(t, m, keyPress('8', "8"))
	m, _ = press(t, m, keyPress('h', "h"))
	if !m.historyOpen || m.Page() != PageAccount {
		t.Fatalf("h 未打开播放历史：open=%v page=%v", m.historyOpen, m.Page())
	}
	frame := plainContent(m.View())
	for _, want := range []string{"播放历史", "示例歌曲一", "Enter 回放", "x 清空"} {
		if !strings.Contains(frame, want) {
			t.Errorf("历史页缺少 %q\n%s", want, frame)
		}
	}
	// Esc 回到账号资料页。
	m, _ = press(t, m, keyPress(tea.KeyEsc, ""))
	if m.historyOpen {
		t.Fatal("Esc 未关闭历史页")
	}
	// 重新进入后 x 清空需确认。
	m, _ = press(t, m, keyPress('h', "h"))
	m, _ = press(t, m, keyPress('x', "x"))
	if len(m.modals) == 0 || m.modals[len(m.modals)-1].Kind != ModalClearHistory {
		t.Fatalf("x 未弹出清空确认：%+v", m.modals)
	}
	m, _ = press(t, m, keyPress('y', "y"))
	if len(m.history.songs) != 0 || len(m.modals) != 0 {
		t.Fatalf("清空后 songs=%d modals=%d", len(m.history.songs), len(m.modals))
	}
	if !strings.Contains(m.status, "已清空本地播放历史") {
		t.Fatalf("清空后状态 = %q", m.status)
	}
	if frame := plainContent(m.View()); !strings.Contains(frame, "暂无播放历史") {
		t.Fatalf("空历史状态缺失：\n%s", frame)
	}
}

func TestSearchWithoutEnhancedAPIsKeepsTwoKinds(t *testing.T) {
	m := searched(t, 120, 40, fake.New(), "示例")
	if m.search.albumsSupported || m.search.artistsSupported {
		t.Fatalf("基础假实现不应标记专辑/歌手支持：%+v", m.search)
	}
	for i := 0; i < 3; i++ {
		m, _ = press(t, m, keyPress('v', "v"))
		if m.search.kind != searchKindSongs && m.search.kind != searchKindPlaylists {
			t.Fatalf("未接入增强接口时 v 切到了 %v", m.search.kind)
		}
	}
	if frame := plainContent(m.View()); strings.Contains(frame, "搜索 · 专辑") {
		t.Fatalf("未接入专辑搜索却渲染了专辑视图：\n%s", frame)
	}
}

func TestSearchArtistEnterAndBack(t *testing.T) {
	api := newEnhancedFake()
	m := enhancedSearched(t, api, "示例")
	m, _ = press(t, m, keyPress('v', "v"))
	m, _ = press(t, m, keyPress('v', "v"))
	m, _ = press(t, m, keyPress('v', "v")) // 歌手
	if m.search.kind != searchKindArtists {
		t.Fatalf("类型 = %v, want 歌手", m.search.kind)
	}
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = execCmd(t, next, cmd)
	if m.Page() != PageExplore || m.sub != subArtist {
		t.Fatalf("进入歌手页失败：page=%v sub=%v", m.Page(), m.sub)
	}
	m, _ = press(t, m, keyPress(tea.KeyEsc, ""))
	if m.Page() != PageSearch || m.search.kind != searchKindArtists || m.searchQuery != "示例" {
		t.Fatalf("返回搜索页失败：page=%v kind=%v query=%q", m.Page(), m.search.kind, m.searchQuery)
	}
}

func TestPlaybackHistoryReplay(t *testing.T) {
	m := loadedDaily(t, 120, 40, fake.New())
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = execCmd(t, next, cmd)
	m, _ = press(t, m, keyPress('8', "8"))
	m, _ = press(t, m, keyPress('h', "h"))
	next, cmd = press(t, m, keyPress(tea.KeyEnter, ""))
	m = execCmd(t, next, cmd)
	if m.nowSong.Title != "示例歌曲一" || m.nowPlaying == "" {
		t.Fatalf("历史回放未起播：song=%q playing=%q", m.nowSong.Title, m.nowPlaying)
	}
	if m.queueSource != "播放历史" {
		t.Fatalf("历史回放队列来源 = %q, want 播放历史", m.queueSource)
	}
	if m.Page() != PageAccount || !m.historyOpen {
		t.Fatalf("回放后应留在历史页：page=%v open=%v", m.Page(), m.historyOpen)
	}
	// 队列页 g 回来源应重新打开历史页。
	m, _ = press(t, m, keyPress('6', "6"))
	next, cmd = press(t, m, keyPress('g', "g"))
	m = execCmd(t, next, cmd)
	if m.Page() != PageAccount || !m.historyOpen {
		t.Fatalf("g 未回到播放历史：page=%v open=%v", m.Page(), m.historyOpen)
	}
}

func TestPlaybackHistoryDedupAndLimit(t *testing.T) {
	m := newSized(t, 120, 40)
	for i := 0; i < historyLimit+5; i++ {
		m.recordHistory(kugou.Song{Hash: "h" + itoa(i), Title: "曲目" + itoa(i)})
	}
	if len(m.history.songs) != historyLimit {
		t.Fatalf("历史上限 = %d, want %d", len(m.history.songs), historyLimit)
	}
	if m.history.songs[0].Title != "曲目"+itoa(historyLimit+4) {
		t.Fatalf("最新曲目不在首位：%q", m.history.songs[0].Title)
	}
	m.recordHistory(kugou.Song{Hash: "h3", Title: "曲目3"})
	if len(m.history.songs) != historyLimit {
		t.Fatalf("重复曲目应移动而非新增：len=%d", len(m.history.songs))
	}
	if m.history.songs[0].Hash != "h3" {
		t.Fatalf("重复曲目未移到首位：%q", m.history.songs[0].Hash)
	}
	seen := map[string]bool{}
	for _, song := range m.history.songs {
		if seen[song.Hash] {
			t.Fatalf("历史重复曲目 %q", song.Hash)
		}
		seen[song.Hash] = true
	}
}

func TestPlaybackHistoryLoggedOutEmptyState(t *testing.T) {
	m := newSizedAPI(t, 120, 40, fake.New())
	m.auth = authLoggedOut
	m, _ = press(t, m, keyPress('8', "8"))
	m, _ = press(t, m, keyPress('h', "h"))
	frame := plainContent(m.View())
	for _, want := range []string{"暂无本地播放历史", "F5 扫码"} {
		if !strings.Contains(frame, want) {
			t.Errorf("未登录历史空态缺少 %q\n%s", want, frame)
		}
	}
}

func TestSearchHistorySnapshots(t *testing.T) {
	cases := []struct {
		name string
		w, h int
	}{
		{"search-ext-120x40", 120, 40},
		{"search-ext-60x24", 60, 24},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			api := newEnhancedFake()
			m := newSizedAPI(t, c.w, c.h, api)
			m, _ = press(t, m, keyPress('/', "/"))
			m = typed(t, m, "示例")
			next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
			m = execCmd(t, next, cmd)
			m, _ = press(t, m, keyPress('v', "v"))
			m, _ = press(t, m, keyPress('v', "v")) // 专辑
			assertFullFrame(t, m, c.w, c.h)
			frame := plainContent(m.View())
			for _, want := range []string{"搜索 · 专辑", "示例专辑一"} {
				if !strings.Contains(frame, want) {
					t.Errorf("帧中缺少 %q\n%s", want, frame)
				}
			}
			goldenView(t, c.name, m)
		})
	}

	t.Run("history-120x40", func(t *testing.T) {
		m := loadedDaily(t, 120, 40, fake.New())
		next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
		m = execCmd(t, next, cmd)
		m, _ = press(t, m, keyPress('8', "8"))
		m, _ = press(t, m, keyPress('h', "h"))
		assertFullFrame(t, m, 120, 40)
		goldenView(t, "history-120x40", m)
	})
	t.Run("history-60x24", func(t *testing.T) {
		m := loadedDaily(t, 60, 24, fake.New())
		next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
		m = execCmd(t, next, cmd)
		m, _ = press(t, m, keyPress('8', "8"))
		m, _ = press(t, m, keyPress('h', "h"))
		assertFullFrame(t, m, 60, 24)
		goldenView(t, "history-60x24", m)
	})
}
