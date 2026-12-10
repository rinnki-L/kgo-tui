package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
	"github.com/rinnki-L/kgo-tui/internal/kugou/fake"
	"github.com/rinnki-L/kgo-tui/internal/player"
)

// newSizedAPI 构造带在线数据层的 UI，并接收窗口尺寸。
// 默认注入「有有效会话」，与旧测试场景一致；匿名场景显式用 WithAuthState(false)。
func newSizedAPI(t *testing.T, w, h int, api kugou.MusicAPI) Model {
	t.Helper()
	m := New(player.NewFake(), WithAPI(api), WithAuthState(true))
	next, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	return next.(Model)
}

// execCmd 执行一条命令并按 BatchMsg 展开；不递归执行 tick 等后续命令。
func execCmd(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	if cmd == nil {
		return m
	}
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, c := range batch {
			m = execCmd(t, m, c)
		}
		return m
	}
	next, _ := m.Update(msg)
	return next.(Model)
}

// loadedDaily 接收窗口尺寸后执行 Init 的每日推荐请求。
func loadedDaily(t *testing.T, w, h int, api kugou.MusicAPI) Model {
	t.Helper()
	m := newSizedAPI(t, w, h, api)
	return execCmd(t, m, m.Init())
}

func typed(t *testing.T, m Model, text string) Model {
	t.Helper()
	for _, r := range text {
		m, _ = press(t, m, keyPress(r, string(r)))
	}
	return m
}

// searched 通过 / 弹窗提交关键词并接收歌曲/歌单两类结果。
func searched(t *testing.T, w, h int, api kugou.MusicAPI, keyword string) Model {
	t.Helper()
	m := newSizedAPI(t, w, h, api)
	m, _ = press(t, m, keyPress('/', "/"))
	m = typed(t, m, keyword)
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = next
	return execCmd(t, m, cmd)
}

func goldenView(t *testing.T, name string, m Model) {
	t.Helper()
	got := plainContent(m.View())
	path := filepath.Join("testdata", "golden", name+".txt")
	if *updateGolden {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		if err := os.WriteFile(path, []byte(got+"\n"), 0o644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
	}
	wantBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取快照失败（用 go test ./internal/tui -update 生成）: %v", err)
	}
	want := strings.TrimSuffix(string(wantBytes), "\n")
	if got != want {
		t.Fatalf("快照不一致\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

func assertFullFrame(t *testing.T, m Model, w, h int) {
	t.Helper()
	lines := strings.Split(plainContent(m.View()), "\n")
	if len(lines) != h {
		t.Fatalf("行数 = %d, want %d", len(lines), h)
	}
	for i, line := range lines {
		if got := width(line); got != w {
			t.Fatalf("第 %d 行列宽 = %d, want %d\n%q", i, got, w, line)
		}
	}
}

func TestDailyViewSnapshot(t *testing.T) {
	cases := []struct {
		name string
		w, h int
	}{
		{"daily-120x40", 120, 40},
		{"daily-40x15", 40, 15},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := loadedDaily(t, c.w, c.h, fake.New())
			assertFullFrame(t, m, c.w, c.h)
			frame := plainContent(m.View())
			for _, want := range []string{"每日推荐 · 共 2 首", "示例歌曲一", "示例歌手", "03:45", "▸"} {
				if !strings.Contains(frame, want) {
					t.Errorf("帧中缺少 %q\n%s", want, frame)
				}
			}
			goldenView(t, c.name, m)
		})
	}
}

func TestSearchViewSnapshot(t *testing.T) {
	cases := []struct {
		name string
		w, h int
	}{
		{"search-120x40", 120, 40},
		{"search-40x15", 40, 15},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := searched(t, c.w, c.h, fake.New(), "示例")
			assertFullFrame(t, m, c.w, c.h)
			frame := plainContent(m.View())
			for _, want := range []string{"搜索 · 歌曲", "示例歌曲一"} {
				if !strings.Contains(frame, want) {
					t.Errorf("帧中缺少 %q\n%s", want, frame)
				}
			}
			if c.w >= 120 {
				for _, want := range []string{"找到歌曲 本页 2 首", "歌单 本页 1 个"} {
					if !strings.Contains(frame, want) {
						t.Errorf("帧中缺少 %q\n%s", want, frame)
					}
				}
			}
			goldenView(t, c.name, m)
		})
	}

	t.Run("search-120x40-playlists", func(t *testing.T) {
		m := searched(t, 120, 40, fake.New(), "示例")
		m, _ = press(t, m, keyPress('v', "v"))
		if m.search.kind != searchKindPlaylists {
			t.Fatalf("v 后 kind = %v, want 歌单", m.search.kind)
		}
		frame := plainContent(m.View())
		for _, want := range []string{"搜索 · 歌单", "示例歌单", "2 首"} {
			if !strings.Contains(frame, want) {
				t.Errorf("歌单帧中缺少 %q\n%s", want, frame)
			}
		}
		assertFullFrame(t, m, 120, 40)
		goldenView(t, "search-120x40-playlists", m)
	})
}

func TestDailyStaleResultDiscarded(t *testing.T) {
	api := fake.New()
	m := newSizedAPI(t, 120, 40, api)
	_ = m.Init() // gen 0 的初始请求（不执行）

	next, refresh := press(t, m, keyPress('r', "r"))
	m = next
	if refresh == nil {
		t.Fatal("r 应发起每日推荐重载")
	}
	if m.dailyGen != 1 {
		t.Fatalf("重载后 dailyGen = %d, want 1", m.dailyGen)
	}

	// 旧代次（gen 0）的迟到回包不得覆盖。
	stale, _ := m.Update(dailyMsg{gen: 0, songs: []kugou.Song{{Hash: "old", Title: "旧数据"}}})
	m = stale.(Model)
	if len(m.daily.songs) != 0 {
		t.Fatalf("旧代次回包被写入：%+v", m.daily.songs)
	}

	// 新代次（gen 1）应被接受。
	fresh, _ := m.Update(dailyMsg{gen: 1, songs: api.Songs})
	m = fresh.(Model)
	if len(m.daily.songs) != 2 || m.daily.songs[0].Title != "示例歌曲一" {
		t.Fatalf("新代次回包未写入：%+v", m.daily.songs)
	}
}

func TestSearchStaleResultDiscarded(t *testing.T) {
	m := searched(t, 120, 40, fake.New(), "示例")
	oldGen := m.searchGen
	if oldGen == 0 {
		t.Fatal("提交后应递增 searchGen")
	}

	// 手动再搜一次，代次前进。
	next, cmd := press(t, m, keyPress('r', "r"))
	m = next
	if m.searchGen != oldGen+1 {
		t.Fatalf("重新搜索后 gen = %d, want %d", m.searchGen, oldGen+1)
	}
	_ = cmd

	stale, _ := m.Update(searchSongsMsg{gen: oldGen, keyword: "示例", songs: []kugou.Song{{Hash: "stale", Title: "旧结果"}}})
	m = stale.(Model)
	if len(m.search.songs) != 0 {
		t.Fatalf("旧代次搜索结果被写入：%+v", m.search.songs)
	}

	fresh := []kugou.Song{{Hash: "fresh", Title: "新结果", Artists: []string{"新歌手"}}}
	accepted, _ := m.Update(searchSongsMsg{gen: oldGen + 1, keyword: "示例", songs: fresh})
	m = accepted.(Model)
	if len(m.search.songs) != 1 || m.search.songs[0].Title != "新结果" {
		t.Fatalf("新代次搜索结果未写入：%+v", m.search.songs)
	}
}

// orderPlayback 记录 Load/Play 的调用顺序，验证起播链路。
type orderPlayback struct {
	*player.Fake
	mu     sync.Mutex
	events []string
}

func newOrderPlayback() *orderPlayback {
	return &orderPlayback{Fake: player.NewFake()}
}

func (p *orderPlayback) Load(ctx context.Context, src kugou.AudioSource) error {
	p.mu.Lock()
	p.events = append(p.events, "load:"+src.URL)
	p.mu.Unlock()
	return p.Fake.Load(ctx, src)
}

func (p *orderPlayback) Play() error {
	p.mu.Lock()
	p.events = append(p.events, "play")
	p.mu.Unlock()
	return p.Fake.Play()
}

func (p *orderPlayback) recorded() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.events...)
}

func TestEnterPlaysWithQueueContext(t *testing.T) {
	pb := newOrderPlayback()
	m := New(pb, WithAPI(fake.New()))
	nm, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m = nm.(Model)
	m = execCmd(t, m, m.Init())

	// 选中第二首。
	m, _ = press(t, m, keyPress(tea.KeyDown, ""))
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = next
	if cmd == nil {
		t.Fatal("Enter 应返回取链/播放命令")
	}
	m = execCmd(t, m, cmd)

	want := []string{"load:https://example.invalid/fake-hash-2.mp3", "play"}
	if got := pb.recorded(); len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("起播顺序 = %v, want %v", got, want)
	}
	if m.queue.Len() != 2 || m.queue.Index() != 1 {
		t.Fatalf("队列上下文 = %d 首 / 索引 %d, want 2 / 1", m.queue.Len(), m.queue.Index())
	}
	if m.queueSource != "每日推荐" {
		t.Fatalf("队列来源 = %q, want 每日推荐", m.queueSource)
	}
	if m.nowPlaying != "fake-hash-2" {
		t.Fatalf("nowPlaying = %q, want fake-hash-2", m.nowPlaying)
	}
	if !strings.Contains(m.status, "正在播放：示例歌曲二") {
		t.Fatalf("状态 = %q", m.status)
	}
	// 正在播放行有 ♪ 标记。
	if frame := plainContent(m.View()); !strings.Contains(frame, "♪") {
		t.Fatalf("列表缺少 ♪ 标记\n%s", frame)
	}
}

func TestPlayFailureKeepsSongAndOffersRetry(t *testing.T) {
	api := &failingAPI{API: fake.New(), urlErr: kugou.ErrNoCopyright}
	m := loadedDaily(t, 120, 40, api)
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = next
	m = execCmd(t, m, cmd)

	if m.nowPlaying != "" {
		t.Fatalf("取链失败不应标记正在播放：%q", m.nowPlaying)
	}
	if !strings.Contains(m.status, "无版权") || !strings.Contains(m.status, "Enter 重试") {
		t.Fatalf("失败状态 = %q", m.status)
	}
	// 不自动跳歌：选中项仍是当前曲目。
	if got := m.contentState().sel; got != 0 {
		t.Fatalf("失败后选中项 = %d, want 0", got)
	}
}

func TestPlayNotLoggedInShowsLoginGuide(t *testing.T) {
	api := fake.New()
	api.LoggedIn = false
	m := loadedDaily(t, 120, 40, api)
	if m.auth != authLoggedOut {
		t.Fatalf("每日推荐未登录回包后 auth = %v, want loggedOut", m.auth)
	}
	// 先选中第二首，登录引导取消后要保留。
	m, _ = press(t, m, keyPress(tea.KeyDown, ""))
	before := m.contentState().sel
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = next
	if cmd != nil {
		t.Fatal("未登录点播不应发起取链命令")
	}
	if len(m.modals) != 1 || m.modals[0].Kind != ModalLogin {
		t.Fatalf("未登录点播应弹登录引导，modals=%d", len(m.modals))
	}
	frame := plainContent(m.View())
	if !strings.Contains(frame, "去登录") || !strings.Contains(frame, "取消") {
		t.Fatalf("登录引导缺少按钮\n%s", frame)
	}

	m, _ = press(t, m, keyPress(tea.KeyEsc, ""))
	if len(m.modals) != 0 {
		t.Fatalf("Esc 应取消登录引导，modals=%d", len(m.modals))
	}
	if got := m.contentState().sel; got != before {
		t.Fatalf("取消后选中项 = %d, want %d", got, before)
	}
	if m.Page() != PageDaily {
		t.Fatalf("取消后页面 = %v, want 每日推荐", m.Page())
	}
}

func TestDailyEmptyAndErrorStates(t *testing.T) {
	t.Run("空列表", func(t *testing.T) {
		api := fake.New()
		api.Songs = nil
		m := loadedDaily(t, 120, 40, api)
		frame := plainContent(m.View())
		for _, want := range []string{"暂无推荐歌曲", "按 r 重新加载", "/ 搜索"} {
			if !strings.Contains(frame, want) {
				t.Errorf("空态缺少 %q\n%s", want, frame)
			}
		}
	})

	t.Run("错误保留旧数据", func(t *testing.T) {
		api := &failingAPI{API: fake.New()}
		m := loadedDaily(t, 120, 40, api)
		if len(m.daily.songs) != 2 {
			t.Fatalf("首次加载失败前应有数据：%+v", m.daily.songs)
		}
		api.setErr(kugou.ErrNetwork)
		next, cmd := press(t, m, keyPress('r', "r"))
		m = next
		m = execCmd(t, m, cmd)

		if len(m.daily.songs) != 2 {
			t.Fatalf("错误后应保留旧数据：%+v", m.daily.songs)
		}
		frame := plainContent(m.View())
		for _, want := range []string{"示例歌曲一", "加载失败：网络失败", "按 r 重试"} {
			if !strings.Contains(frame, want) {
				t.Errorf("错误态缺少 %q\n%s", want, frame)
			}
		}
	})

	t.Run("无 API 未登录态", func(t *testing.T) {
		m := newSized(t, 120, 40)
		frame := plainContent(m.View())
		for _, want := range []string{"数据服务未接入", "不做假数据", "1–8 切页"} {
			if !strings.Contains(frame, want) {
				t.Errorf("未接入态缺少 %q\n%s", want, frame)
			}
		}
	})
}

func TestSearchAutoSwitchesToPlaylists(t *testing.T) {
	api := fake.New()
	api.Songs = nil // 只有歌单结果
	m := searched(t, 120, 40, api, "示例")
	if m.search.kind != searchKindPlaylists {
		t.Fatalf("只有歌单结果时应自动切歌单视图，kind=%v", m.search.kind)
	}
	if !strings.Contains(m.status, "歌单 本页 1 个") {
		t.Fatalf("状态 = %q", m.status)
	}
	if !strings.Contains(plainContent(m.View()), "示例歌单") {
		t.Fatal("歌单视图未展示歌单")
	}
}

func TestSearchEmptyKeywordNoRequest(t *testing.T) {
	m := newSizedAPI(t, 120, 40, fake.New())
	m, _ = press(t, m, keyPress('/', "/"))
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = next
	if cmd != nil {
		t.Fatal("空关键词不应发起请求")
	}
	if len(m.modals) != 1 {
		t.Fatalf("空关键词应保留搜索弹窗，modals=%d", len(m.modals))
	}
	if m.searchGen != 0 {
		t.Fatalf("空关键词不应递增 searchGen = %d", m.searchGen)
	}
}

func TestSearchEmptyResultRetry(t *testing.T) {
	api := &failingAPI{API: fake.New()}
	api.setErr(kugou.ErrNetwork)
	m := searched(t, 120, 40, api, "不存在")
	frame := plainContent(m.View())
	for _, want := range []string{"搜索失败：网络失败", "按 r 重试", "/ 重新搜索"} {
		if !strings.Contains(frame, want) {
			t.Errorf("搜索失败态缺少 %q\n%s", want, frame)
		}
	}

	api.setErr(nil)
	next, cmd := press(t, m, keyPress('r', "r"))
	m = next
	m = execCmd(t, m, cmd)
	if !strings.Contains(plainContent(m.View()), "示例歌曲一") {
		t.Fatal("r 重试后应显示结果")
	}
}

func TestDailyKeysBlockedByModal(t *testing.T) {
	m := loadedDaily(t, 120, 40, fake.New())
	m, _ = press(t, m, keyPress('/', "/"))
	before := m.contentState().sel
	for _, r := range []rune{'c', 'a', 'g', 'v', '3'} {
		m, _ = press(t, m, keyPress(r, string(r)))
	}
	if len(m.modals) != 1 {
		t.Fatalf("页面快捷键不应关闭搜索弹窗，modals=%d", len(m.modals))
	}
	if m.Page() != PageDaily {
		t.Fatalf("弹窗打开时数字键不应切页，page=%v", m.Page())
	}
	if got := m.contentState().sel; got != before {
		t.Fatalf("弹窗打开时选中项不应变化：%d", got)
	}
	if top := m.modals[0]; top.Text != "cagv3" {
		t.Fatalf("页面快捷键应被当作输入，缓冲=%q", top.Text)
	}
}

func TestFavoriteFailureRollsBack(t *testing.T) {
	api := &failingAPI{API: fake.New()}
	m := loadedDaily(t, 120, 40, api)
	api.setFavErr(kugou.ErrNetwork)
	next, cmd := press(t, m, keyPress('c', "c"))
	m = next
	if !m.daily.songs[0].Liked {
		t.Fatal("收藏应先乐观更新")
	}
	m = execCmd(t, m, cmd)
	if m.daily.songs[0].Liked {
		t.Fatal("收藏失败应回滚")
	}
	if !strings.Contains(m.status, "收藏失败") || !strings.Contains(m.status, "网络失败") {
		t.Fatalf("收藏失败状态 = %q", m.status)
	}
}

func TestInsertNextMovesExisting(t *testing.T) {
	m := loadedDaily(t, 120, 40, fake.New())
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = execCmd(t, next, cmd) // 播放第一首，队列 = 两首
	m, _ = press(t, m, keyPress(tea.KeyDown, ""))
	m, _ = press(t, m, keyPress('a', "a"))
	songs := m.queue.List()
	if len(songs) != 2 || songs[1].Hash != "fake-hash-2" {
		t.Fatalf("插入下一首后队列 = %+v", songs)
	}
	if !strings.Contains(m.status, "已插入下一首") {
		t.Fatalf("状态 = %q", m.status)
	}
}

func TestSearchPlaylistViewHasNoPlayback(t *testing.T) {
	m := searched(t, 120, 40, fake.New(), "示例")
	m, _ = press(t, m, keyPress('v', "v"))
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = next
	if cmd != nil {
		t.Fatal("歌单结果不应起播")
	}
	if !strings.Contains(m.status, "歌单结果") {
		t.Fatalf("状态 = %q", m.status)
	}
}

func TestDailyAndSearchFrameFitsAllWidths(t *testing.T) {
	sizes := [][2]int{{120, 40}, {112, 30}, {88, 25}, {60, 24}, {45, 20}, {44, 20}, {40, 15}}
	for _, size := range sizes {
		w, h := size[0], size[1]
		daily := loadedDaily(t, w, h, fake.New())
		assertFullFrame(t, daily, w, h)
		search := searched(t, w, h, fake.New(), "示例")
		assertFullFrame(t, search, w, h)
		search, _ = press(t, search, keyPress('v', "v"))
		assertFullFrame(t, search, w, h)
	}
}

func TestLoginModalMouseCancel(t *testing.T) {
	api := fake.New()
	m := loadedDaily(t, 120, 40, api)
	m.auth = authLoggedOut // 模拟会话中途失效，列表数据仍在
	m, _ = press(t, m, keyPress(tea.KeyDown, ""))
	next, _ := press(t, m, keyPress(tea.KeyEnter, ""))
	m = next
	if len(m.modals) != 1 || m.modals[0].Kind != ModalLogin {
		t.Fatalf("应打开登录引导，modals=%d", len(m.modals))
	}
	var region hitRegion
	found := false
	for _, r := range m.hitRegions() {
		if r.kind == hitModalButton && r.index == 1 {
			region, found = r, true
			break
		}
	}
	if !found {
		t.Fatal("登录引导未生成「取消」按钮命中区")
	}
	m = click(t, m, region.x0+1, region.y0, tea.MouseLeft)
	if len(m.modals) != 0 {
		t.Fatalf("点击取消后 modals=%d", len(m.modals))
	}
	if m.Page() != PageDaily || m.contentState().sel != 1 {
		t.Fatalf("取消后 page=%v sel=%d", m.Page(), m.contentState().sel)
	}
}

func TestSearchModalMouseSearchButton(t *testing.T) {
	m := newSizedAPI(t, 120, 40, fake.New())
	m, _ = press(t, m, keyPress('/', "/"))
	m = typed(t, m, "示例")
	var region hitRegion
	found := false
	for _, r := range m.hitRegions() {
		if r.kind == hitModalButton && r.index == 0 {
			region, found = r, true
			break
		}
	}
	if !found {
		t.Fatal("搜索弹窗未生成「搜索」按钮命中区")
	}
	m = click(t, m, region.x0+1, region.y0, tea.MouseLeft)
	if len(m.modals) != 0 || m.Page() != PageSearch || m.searchQuery != "示例" {
		t.Fatalf("点击搜索后 modals=%d page=%v query=%q", len(m.modals), m.Page(), m.searchQuery)
	}
}

// failingAPI 是可切换失败的 MusicAPI 包装。
type failingAPI struct {
	*fake.API
	mu     sync.Mutex
	err    error
	favErr error
	urlErr error
}

func (a *failingAPI) setErr(err error) {
	a.mu.Lock()
	a.err = err
	a.mu.Unlock()
}

func (a *failingAPI) setFavErr(err error) {
	a.mu.Lock()
	a.favErr = err
	a.mu.Unlock()
}

func (a *failingAPI) DailySongs(_ context.Context) ([]kugou.Song, error) {
	a.mu.Lock()
	err := a.err
	a.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return a.API.DailySongs(context.Background())
}

func (a *failingAPI) Search(ctx context.Context, keyword string, page int) ([]kugou.Song, bool, error) {
	a.mu.Lock()
	err := a.err
	a.mu.Unlock()
	if err != nil {
		return nil, false, err
	}
	return a.API.Search(ctx, keyword, page)
}

func (a *failingAPI) SearchPlaylists(ctx context.Context, keyword string, page int) ([]kugou.Playlist, bool, error) {
	a.mu.Lock()
	err := a.err
	a.mu.Unlock()
	if err != nil {
		return nil, false, err
	}
	return a.API.SearchPlaylists(ctx, keyword, page)
}

func (a *failingAPI) SongURL(ctx context.Context, song kugou.Song, q kugou.Quality) (kugou.AudioSource, error) {
	a.mu.Lock()
	err := a.urlErr
	a.mu.Unlock()
	if err != nil {
		return kugou.AudioSource{}, err
	}
	return a.API.SongURL(ctx, song, q)
}

func (a *failingAPI) Favorite(ctx context.Context, song kugou.Song, liked bool) error {
	a.mu.Lock()
	err := a.favErr
	a.mu.Unlock()
	if err != nil {
		return err
	}
	return a.API.Favorite(ctx, song, liked)
}

var _ kugou.MusicAPI = (*failingAPI)(nil)
