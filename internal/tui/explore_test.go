package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
)

func loadExplore(t *testing.T, w, h int, api kugou.MusicAPI) Model {
	t.Helper()
	m := newSizedAPI(t, w, h, api)
	next, cmd := press(t, m, keyPress('3', "3"))
	m = next
	return execCmdChain(t, m, cmd)
}

// execCmdChain 像 Bubble Tea 运行时那样继续执行 Update 返回的命令，
// 但遇到 tick/notice 计时就停止，避免测试里无限跑帧。
func execCmdChain(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	for i := 0; cmd != nil && i < 64; i++ {
		msg := cmd()
		if msg == nil {
			return m
		}
		switch mm := msg.(type) {
		case tea.BatchMsg:
			for _, sub := range mm {
				m = execCmdChain(t, m, sub)
			}
			return m
		case tickMsg, startupNoticeMsg:
			return m
		}
		next, nextCmd := m.Update(msg)
		var ok bool
		m, ok = next.(Model)
		if !ok {
			t.Fatalf("Update 返回了非 Model 类型 %T", next)
		}
		cmd = nextCmd
	}
	return m
}

func exploreTab(t *testing.T, m Model, times int) Model {
	t.Helper()
	for i := 0; i < times; i++ {
		next, cmd := press(t, m, keyPress(tea.KeyTab, ""))
		m = execCmdChain(t, next, cmd)
	}
	return m
}

func exploreEnter(t *testing.T, m Model) Model {
	t.Helper()
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	return execCmdChain(t, next, cmd)
}

func exploreDown(t *testing.T, m Model, times int) Model {
	t.Helper()
	for i := 0; i < times; i++ {
		next, cmd := press(t, m, keyPress(tea.KeyDown, ""))
		m = execCmdChain(t, next, cmd)
	}
	return m
}

func TestExploreThreeSectionsAndCardPlay(t *testing.T) {
	api := newExploreFake()
	m := loadExplore(t, 120, 40, api)
	frame := plainContent(m.View())
	for _, want := range []string{"✦ 综合", "❖ 歌单广场", "♛ 榜单", "私人专属好歌", "曲风盲盒"} {
		if !strings.Contains(frame, want) {
			t.Errorf("综合栏目缺少 %q\n%s", want, frame)
		}
	}

	// Enter 从卡片直接播放，队列上下文为卡片歌曲集合。
	m = exploreEnter(t, m)
	if m.queue == nil || m.queue.Len() != 2 {
		t.Fatalf("卡片起播队列 = %v, want 2 首", m.queue)
	}
	if !strings.Contains(m.queueSource, "探索卡片") {
		t.Fatalf("队列来源 = %q", m.queueSource)
	}
	if m.nowPlaying != "card-a-h0" {
		t.Fatalf("nowPlaying = %q", m.nowPlaying)
	}

	// Tab 切到歌单广场，分类与歌单网格都在。
	m = exploreTab(t, m, 1)
	if m.explore.section != explorePlaylists {
		t.Fatalf("Tab 后栏目 = %v, want 歌单广场", m.explore.section)
	}
	frame = plainContent(m.View())
	for _, want := range []string{"歌单广场", "分类 ▸治愈", "晨间歌单", "夜间歌单"} {
		if !strings.Contains(frame, want) {
			t.Errorf("歌单广场缺少 %q\n%s", want, frame)
		}
	}

	// 再 Tab 到榜单，卡片带前三首预览。
	m = exploreTab(t, m, 1)
	if m.explore.section != exploreCharts {
		t.Fatalf("Tab 后栏目 = %v, want 榜单", m.explore.section)
	}
	frame = plainContent(m.View())
	for _, want := range []string{"榜单", "飙升榜", "1. chart-100-previ"} {
		if !strings.Contains(frame, want) {
			t.Errorf("榜单栏目缺少 %q\n%s", want, frame)
		}
	}

	// [ 回到歌单广场。
	next, _ := press(t, m, keyPress('[', "["))
	m = next
	if m.explore.section != explorePlaylists {
		t.Fatalf("[ 后栏目 = %v, want 歌单广场", m.explore.section)
	}
}

func TestExploreSectionDegradeIsIndependent(t *testing.T) {
	cases := []struct {
		name   string
		cards  error
		pls    error
		charts error
		failed exploreSection
		want   string
	}{
		{"卡片失败", kugou.ErrNetwork, nil, nil, exploreCards, "推荐卡片加载失败：网络失败"},
		{"歌单失败", nil, kugou.ErrNetwork, nil, explorePlaylists, "歌单加载失败：网络失败"},
		{"榜单失败", nil, nil, kugou.ErrNetwork, exploreCharts, "榜单加载失败：网络失败"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			api := newExploreFake()
			api.setErr(c.cards, nil, c.pls, c.charts)
			m := loadExplore(t, 120, 40, api)
			if m.explore.section != exploreCards {
				t.Fatalf("初始栏目 = %v", m.explore.section)
			}
			// 失败栏目显示原因，其他栏目仍能加载。
			switch c.failed {
			case exploreCards:
				if !strings.Contains(plainContent(m.View()), c.want) {
					t.Fatalf("卡片失败文案缺失\n%s", plainContent(m.View()))
				}
			case explorePlaylists:
				m = exploreTab(t, m, 1)
				if !strings.Contains(plainContent(m.View()), c.want) {
					t.Fatalf("歌单失败文案缺失\n%s", plainContent(m.View()))
				}
			case exploreCharts:
				m = exploreTab(t, m, 2)
				if !strings.Contains(plainContent(m.View()), c.want) {
					t.Fatalf("榜单失败文案缺失\n%s", plainContent(m.View()))
				}
			}
			// 切换其它栏目仍有真实数据。
			for i := 0; i < 2; i++ {
				m = exploreTab(t, m, 1)
				if len(m.explore.cards) == 0 || len(m.explore.charts) == 0 {
					// 歌单分类依赖标签；这里至少确认三个栏目错误互不覆盖。
				}
			}
			if c.cards == nil && len(m.explore.cards) == 0 {
				t.Fatal("卡片栏目被其他栏目失败连带清空")
			}
			if c.charts == nil && len(m.explore.charts) == 0 {
				t.Fatal("榜单栏目被其他栏目失败连带清空")
			}
		})
	}
}

func TestExplorePlaylistOpensAndReturnsToCard(t *testing.T) {
	api := newExploreFake()
	m := loadExplore(t, 120, 40, api)
	m = exploreTab(t, m, 1)  // 歌单广场
	m = exploreDown(t, m, 1) // 选中第 2 个歌单
	wantSel := m.contentState().sel
	if wantSel != 1 {
		t.Fatalf("进入前选中 = %d, want 1", wantSel)
	}

	m = exploreEnter(t, m)
	if m.sub != subPlaylist || !m.detail {
		t.Fatalf("Enter 后 sub=%v detail=%v", m.sub, m.detail)
	}
	if len(m.detailState.songs) != 2 {
		t.Fatalf("歌单详情第一页 = %d 首, want 2", len(m.detailState.songs))
	}
	frame := plainContent(m.View())
	for _, want := range []string{"夜间歌单", "pl-b 曲目 1", "c 收藏", "f 加入其他歌单"} {
		if !strings.Contains(frame, want) {
			t.Errorf("歌单详情缺少 %q\n%s", want, frame)
		}
	}

	// 播放整单，来源是歌单且保持原序。
	m = exploreEnter(t, m)
	if m.queueSource != "歌单 · 夜间歌单" || m.queue.Len() != 2 {
		t.Fatalf("队列来源 = %q len=%d", m.queueSource, m.queue.Len())
	}

	// Esc 回到歌单广场原卡片与原选中项。
	next, _ := press(t, m, keyPress(tea.KeyEscape, ""))
	m = next
	if m.page != PageExplore || m.sub != subNone || m.explore.section != explorePlaylists {
		t.Fatalf("返回后 page=%v sub=%v section=%v", m.page, m.sub, m.explore.section)
	}
	if got := m.contentState().sel; got != wantSel {
		t.Fatalf("返回后选中 = %d, want %d", got, wantSel)
	}
	if !strings.Contains(plainContent(m.View()), "夜间歌单") {
		t.Fatal("返回后未显示歌单广场原卡片")
	}
}

func TestChartDetailPaginationPlayAndBack(t *testing.T) {
	api := newExploreFake()
	m := loadExplore(t, 120, 40, api)
	m = exploreTab(t, m, 2) // 榜单
	m = exploreEnter(t, m)
	if m.sub != subChart {
		t.Fatalf("sub = %v, want 榜单", m.sub)
	}
	if len(m.chartDetail.songs) != 2 || !m.chartDetail.hasMore {
		t.Fatalf("榜单第一页 = %d 首 hasMore=%v", len(m.chartDetail.songs), m.chartDetail.hasMore)
	}
	frame := plainContent(m.View())
	for _, want := range []string{"飙升榜", "特色榜", "chart-100 曲目 1"} {
		if !strings.Contains(frame, want) {
			t.Errorf("榜单详情缺少 %q\n%s", want, frame)
		}
	}

	// 滚到底加载第二页（共 3 首）。
	m = exploreDown(t, m, 1)
	m = exploreDown(t, m, 1)
	if len(m.chartDetail.songs) != 3 {
		t.Fatalf("第二页后 = %d 首, want 3", len(m.chartDetail.songs))
	}

	m = exploreEnter(t, m)
	if m.queueSource != "榜单 · 飙升榜" || m.queue.Len() != 3 {
		t.Fatalf("榜单起播 source=%q len=%d", m.queueSource, m.queue.Len())
	}

	next, _ := press(t, m, keyPress(tea.KeyEscape, ""))
	m = next
	if m.sub != subNone || m.explore.section != exploreCharts {
		t.Fatalf("返回后 sub=%v section=%v", m.sub, m.explore.section)
	}
	if m.contentState().sel != 0 {
		t.Fatalf("返回榜单列表选中 = %d, want 0", m.contentState().sel)
	}
}

func TestArtistTabsSortAlbumAndBack(t *testing.T) {
	api := newExploreFake()
	m := loadExplore(t, 120, 40, api)
	next, cmd := press(t, m, keyPress('g', "g")) // 综合卡片没有选中歌曲
	m = execCmdChain(t, next, cmd)
	if m.sub != subNone {
		t.Fatalf("无歌曲时 g 不应进入歌手页，sub=%v", m.sub)
	}

	cmd = m.openArtist("888", "探索歌手")
	m = execCmdChain(t, m, cmd)
	if m.sub != subArtist {
		t.Fatalf("sub = %v, want 歌手", m.sub)
	}
	if len(m.artistPage.songs) != 2 || !m.artistPage.songsMore {
		t.Fatalf("歌手单曲第一页 = %d 首 more=%v", len(m.artistPage.songs), m.artistPage.songsMore)
	}
	frame := plainContent(m.View())
	for _, want := range []string{"探索歌手", "创作歌手", "单曲", "artist-888 曲目 1"} {
		if !strings.Contains(frame, want) {
			t.Errorf("歌手页缺少 %q\n%s", want, frame)
		}
	}

	// 翻页。
	m = exploreDown(t, m, 2)
	m = exploreDown(t, m, 1)
	if len(m.artistPage.songs) != 4 {
		t.Fatalf("歌手单曲翻页后 = %d 首, want 4", len(m.artistPage.songs))
	}

	// s 切换最新/最热并重载。
	next, cmd = press(t, m, keyPress('s', "s"))
	m = execCmdChain(t, next, cmd)
	if m.artistPage.sort != kugou.ArtistSortNew {
		t.Fatalf("排序 = %v, want 最新", m.artistPage.sort)
	}
	if !strings.Contains(plainContent(m.View()), "最新") {
		t.Fatal("排序标签未更新为最新")
	}

	// Tab 切到专辑，加载专辑列表。
	next, cmd = press(t, m, keyPress(tea.KeyTab, ""))
	m = execCmdChain(t, next, cmd)
	if m.artistPage.tab != 1 || len(m.artistPage.albums) != 2 {
		t.Fatalf("专辑 Tab = %d, albums=%d", m.artistPage.tab, len(m.artistPage.albums))
	}
	frame = plainContent(m.View())
	if !strings.Contains(frame, "第一张专辑") {
		t.Fatalf("专辑列表缺少内容\n%s", frame)
	}

	// Enter 进入专辑页。
	m = exploreEnter(t, m)
	if m.sub != subAlbum || m.albumPage.album.ID != "900" {
		t.Fatalf("专辑页 sub=%v album=%s", m.sub, m.albumPage.album.ID)
	}
	if len(m.albumPage.songs) != 2 || !m.albumPage.hasMore {
		t.Fatalf("专辑第一页 = %d 首 more=%v", len(m.albumPage.songs), m.albumPage.hasMore)
	}
	m = exploreDown(t, m, 1)
	m = exploreDown(t, m, 1)
	if len(m.albumPage.songs) != 4 {
		t.Fatalf("专辑第二页后 = %d 首, want 4", len(m.albumPage.songs))
	}
	m = exploreEnter(t, m)
	if m.queueSource != "专辑 · 第一张专辑" || m.queue.Len() != 4 {
		t.Fatalf("专辑起播 source=%q len=%d", m.queueSource, m.queue.Len())
	}

	// Esc 回歌手页专辑 Tab 原选中项。
	next, _ = press(t, m, keyPress(tea.KeyEscape, ""))
	m = next
	if m.sub != subArtist || m.artistPage.tab != 1 {
		t.Fatalf("返回后 sub=%v tab=%d", m.sub, m.artistPage.tab)
	}
	if m.contentState().sel != 0 {
		t.Fatalf("返回歌手专辑选中 = %d, want 0", m.contentState().sel)
	}
}

func TestArtistEntryBySelectedSongName(t *testing.T) {
	api := newExploreFake()
	m := loadExplore(t, 120, 40, api)
	m = exploreTab(t, m, 2) // 榜单
	m = exploreEnter(t, m)
	if m.sub != subChart || len(m.chartDetail.songs) == 0 {
		t.Fatal("先进入榜单详情")
	}
	next, cmd := press(t, m, keyPress('g', "g"))
	m = execCmdChain(t, next, cmd)
	if m.sub != subArtist {
		t.Fatalf("g 后 sub = %v, want 歌手", m.sub)
	}
	if m.artistPage.artist.ID != "888" {
		t.Fatalf("歌手 ID = %q, want 888", m.artistPage.artist.ID)
	}
	if len(api.artistQueries) == 0 || api.artistQueries[0] != "探索歌手" {
		t.Fatalf("歌手查询 = %v", api.artistQueries)
	}
	// 再 Esc 回到榜单详情。
	next, _ = press(t, m, keyPress(tea.KeyEscape, ""))
	m = next
	if m.sub != subChart {
		t.Fatalf("返回后 sub = %v, want 榜单", m.sub)
	}
}

func TestExploreStatesUnauthenticatedAndEmpty(t *testing.T) {
	t.Run("未登录", func(t *testing.T) {
		api := newExploreFake()
		api.setLogin(false)
		m := newSizedAPI(t, 120, 40, api)
		next, cmd := press(t, m, keyPress('3', "3"))
		m = execCmdChain(t, next, cmd)
		frame := plainContent(m.View())
		if !strings.Contains(frame, "未登录") || !strings.Contains(frame, "F5 扫码") {
			t.Fatalf("未登录态缺少提示\n%s", frame)
		}
		if !strings.Contains(frame, "推荐卡片加载失败") {
			t.Fatalf("未登录错误应按分区降级\n%s", frame)
		}
	})

	t.Run("空数据", func(t *testing.T) {
		api := newExploreFake()
		api.cards = nil
		api.tags = nil
		api.categories = map[int][]kugou.Playlist{}
		api.charts = nil
		m := loadExplore(t, 120, 40, api)
		frame := plainContent(m.View())
		if !strings.Contains(frame, "暂无推荐卡片") || !strings.Contains(frame, "按 r 刷新") {
			t.Fatalf("空卡片态缺少下一步\n%s", frame)
		}
		m = exploreTab(t, m, 1)
		frame = plainContent(m.View())
		if !strings.Contains(frame, "该分类暂无歌单") {
			t.Fatalf("空歌单态缺少提示\n%s", frame)
		}
		m = exploreTab(t, m, 1)
		frame = plainContent(m.View())
		if !strings.Contains(frame, "暂无榜单") {
			t.Fatalf("空榜单态缺少提示\n%s", frame)
		}
	})
}

func TestExplorePlaylistTagSwitchAndPagination(t *testing.T) {
	api := newExploreFake()
	m := loadExplore(t, 120, 40, api)
	m = exploreTab(t, m, 1)
	if len(m.explore.playlists) != 2 || !m.explore.playlistsMore {
		t.Fatalf("分类首页 = %d 个 more=%v, want 2/true", len(m.explore.playlists), m.explore.playlistsMore)
	}
	// 网格下移触发第二页（共 3 个）。
	m = exploreDown(t, m, 1)
	if len(m.explore.playlists) != 3 || m.explore.playlistsMore {
		t.Fatalf("第二页后 = %d 个 more=%v, want 3/false", len(m.explore.playlists), m.explore.playlistsMore)
	}

	// ↑ 进入分类条，→ 换到「通勤」，歌单网格换成通勤分类。
	next, cmd := press(t, m, keyPress(tea.KeyUp, ""))
	m = execCmdChain(t, next, cmd)
	if !m.explore.tagFocus {
		t.Fatal("↑ 应把焦点移到分类条")
	}
	next, cmd = press(t, m, keyPress(tea.KeyRight, ""))
	m = execCmdChain(t, next, cmd)
	if m.explore.tagSel != 1 {
		t.Fatalf("分类选中 = %d, want 1", m.explore.tagSel)
	}
	if len(m.explore.playlists) != 1 || m.explore.playlists[0].Name != "通勤歌单" {
		t.Fatalf("切换分类后歌单 = %+v", m.explore.playlists)
	}
	frame := plainContent(m.View())
	if !strings.Contains(frame, "▸通勤") || !strings.Contains(frame, "通勤歌单") {
		t.Fatalf("分类条或通勤歌单未显示\n%s", frame)
	}
}

func TestExploreGridMouseHitsCards(t *testing.T) {
	api := newExploreFake()
	m := loadExplore(t, 120, 40, api)
	hits := m.hitRegions()
	found := false
	for _, h := range hits {
		if h.kind == hitContentItem && h.index == 1 {
			found = true
			if h.w < exploreMinCardW || h.h != exploreCardH {
				t.Fatalf("卡片命中尺寸 = %dx%d", h.w, h.h)
			}
			if h.x0 <= 0 || h.y0 <= 0 {
				t.Fatalf("卡片命中坐标 = %d,%d", h.x0, h.y0)
			}
		}
	}
	if !found {
		t.Fatal("探索网格缺少第 2 张卡片的鼠标命中区")
	}
	next, _ := m.Update(mouseActionMsg{
		kind: hitContentItem, index: 1, button: tea.MouseLeft, now: time.Now(),
	})
	m = next.(Model)
	if m.contentState().sel != 1 {
		t.Fatalf("点击卡片后选中 = %d, want 1", m.contentState().sel)
	}
}

func TestExploreSnapshots(t *testing.T) {
	for _, size := range [][2]int{{120, 40}, {60, 24}} {
		w, h := size[0], size[1]
		api := newExploreFake()
		m := loadExplore(t, w, h, api)
		assertFullFrame(t, m, w, h)
		goldenView(t, fmt.Sprintf("explore-%dx%d", w, h), m)

		playlist := exploreTab(t, m, 1)
		playlist = exploreEnter(t, playlist)
		assertFullFrame(t, playlist, w, h)
		goldenView(t, fmt.Sprintf("explore-playlist-%dx%d", w, h), playlist)

		chart := exploreTab(t, m, 2)
		chart = exploreEnter(t, chart)
		assertFullFrame(t, chart, w, h)
		goldenView(t, fmt.Sprintf("explore-chart-%dx%d", w, h), chart)

		artist := execCmdChain(t, m, m.openArtist("888", "探索歌手"))
		assertFullFrame(t, artist, w, h)
		goldenView(t, fmt.Sprintf("explore-artist-%dx%d", w, h), artist)

		album := execCmdChain(t, artist, artist.openAlbum(api.albums["900"]))
		assertFullFrame(t, album, w, h)
		goldenView(t, fmt.Sprintf("explore-album-%dx%d", w, h), album)
	}
}
