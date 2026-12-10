package tui

import (
	"context"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
	"github.com/rinnki-L/kgo-tui/internal/kugou/fake"
)

// playlistSortCall 记录一次整表排序提交，供测试检查 list_ver 与完整顺序。
type playlistSortCall struct {
	playlistID string
	listID     string
	listVer    int64
	order      []kugou.SongOrder
}

func (a *waveAPI) setPageSize(n int) {
	a.mu.Lock()
	a.pageSize = n
	a.mu.Unlock()
}

func (a *waveAPI) setSortErr(err error) {
	a.mu.Lock()
	a.sortErr = err
	a.mu.Unlock()
}

func (a *waveAPI) setSortSubmitErr(err error) {
	a.mu.Lock()
	a.sortSubmitErr = err
	a.mu.Unlock()
}

func (a *waveAPI) sortStateCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sortStateCalls
}

func (a *waveAPI) lastSortCall() (playlistSortCall, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.sortCalls) == 0 {
		return playlistSortCall{}, false
	}
	call := a.sortCalls[len(a.sortCalls)-1]
	call.order = append([]kugou.SongOrder(nil), call.order...)
	return call, true
}

func (a *waveAPI) currentSortVer() int64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sortVer
}

func (a *waveAPI) PlaylistSortState(_ context.Context, pl kugou.Playlist) (kugou.PlaylistSortState, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.loggedIn {
		return kugou.PlaylistSortState{}, kugou.ErrNotLoggedIn
	}
	if a.sortErr != nil {
		return kugou.PlaylistSortState{}, a.sortErr
	}
	if !pl.Own {
		return kugou.PlaylistSortState{}, fmt.Errorf("只有自建歌单可以调整曲目顺序")
	}
	a.sortStateCalls++
	songs := a.songs[pl.ID]
	order := make([]kugou.SongOrder, 0, len(songs))
	for i, song := range songs {
		order = append(order, kugou.SongOrder{FileID: song.FileID, Sort: i})
	}
	return kugou.PlaylistSortState{ListVer: a.sortVer, Order: order}, nil
}

func (a *waveAPI) SortPlaylistSongs(_ context.Context, pl kugou.Playlist, listVer int64, order []kugou.SongOrder) (kugou.PlaylistSortResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.loggedIn {
		return kugou.PlaylistSortResult{}, kugou.ErrNotLoggedIn
	}
	call := playlistSortCall{
		playlistID: pl.ID,
		listID:     pl.ListID,
		listVer:    listVer,
		order:      append([]kugou.SongOrder(nil), order...),
	}
	a.sortCalls = append(a.sortCalls, call)
	if a.sortSubmitErr != nil {
		return kugou.PlaylistSortResult{}, a.sortSubmitErr
	}
	songs := a.songs[pl.ID]
	if len(order) != len(songs) {
		return kugou.PlaylistSortResult{}, fmt.Errorf("排序数据不是整张歌单：%d/%d", len(order), len(songs))
	}
	byFileID := make(map[string]kugou.Song, len(songs))
	for _, song := range songs {
		byFileID[song.FileID] = song
	}
	reordered := make([]kugou.Song, 0, len(order))
	for _, item := range order {
		song, ok := byFileID[item.FileID]
		if !ok {
			return kugou.PlaylistSortResult{}, fmt.Errorf("排序数据包含未知 fileid %s", item.FileID)
		}
		reordered = append(reordered, song)
	}
	preVer := a.sortVer
	a.sortVer++
	a.songs[pl.ID] = reordered
	return kugou.PlaylistSortResult{
		ListVer: a.sortVer, PreListVer: preVer,
		Count: len(reordered), Accepted: len(reordered),
		Order: append([]kugou.SongOrder(nil), order...),
	}, nil
}

func sortedDetail(t *testing.T, w, h int, api *waveAPI, nSongs int) Model {
	t.Helper()
	api.setPageSize(100)
	m := loadPlaylists(t, w, h, api)
	return openTestPlaylist(t, m, 0)
}

func detailFileIDs(m Model) []string {
	out := make([]string, 0, len(m.detailState.songs))
	for _, song := range m.detailState.songs {
		out = append(out, song.FileID)
	}
	return out
}

func TestPlaylistSortMoveSubmitsFullOrderAndUpdatesListVer(t *testing.T) {
	api := newWaveAPI(1, 3)
	m := sortedDetail(t, 120, 40, api, 3)
	if !m.detailState.sortReady || m.detailState.sortVer != 100 {
		t.Fatalf("排序状态 = ready:%v ver:%d, want true/100", m.detailState.sortReady, m.detailState.sortVer)
	}
	if api.sortStateCount() != 1 {
		t.Fatalf("排序状态读取 = %d 次, want 1", api.sortStateCount())
	}

	m, _ = press(t, m, keyPress(tea.KeyDown, "")) // 选中第 2 首
	next, cmd := press(t, m, keyPress('K', "K"))
	m = next
	if cmd == nil {
		t.Fatal("K 应立即调整本地顺序并提交整表")
	}
	if got := detailFileIDs(m); strings.Join(got, ",") != "102,101,103" {
		t.Fatalf("上移后本地顺序 = %v, want [102 101 103]", got)
	}
	if m.contentState().sel != 0 {
		t.Fatalf("上移后选中 = %d, want 0", m.contentState().sel)
	}

	m = execCmd(t, m, cmd)
	call, ok := api.lastSortCall()
	if !ok {
		t.Fatal("没有提交排序请求")
	}
	if call.listVer != 100 {
		t.Fatalf("提交 list_ver = %d, want 100", call.listVer)
	}
	if len(call.order) != 3 {
		t.Fatalf("提交顺序长度 = %d, want 3（整表）", len(call.order))
	}
	wantOrder := []kugou.SongOrder{{FileID: "102", Sort: 0}, {FileID: "101", Sort: 1}, {FileID: "103", Sort: 2}}
	for i, want := range wantOrder {
		if call.order[i] != want {
			t.Fatalf("提交 order[%d] = %+v, want %+v（全部 %+v）", i, call.order[i], want, call.order)
		}
	}
	if m.detailState.sortVer != 101 || api.currentSortVer() != 101 {
		t.Fatalf("成功后 list_ver = %d/%d, want 101/101", m.detailState.sortVer, api.currentSortVer())
	}
	if !strings.Contains(m.status, "已保存新顺序") || !strings.Contains(m.status, "101") {
		t.Fatalf("成功状态 = %q", m.status)
	}

	// 再下移一格：版本号应使用上次返回的新 list_ver。
	next, cmd = press(t, m, keyPress('J', "J"))
	m = next
	if got := detailFileIDs(m); strings.Join(got, ",") != "101,102,103" {
		t.Fatalf("下移后本地顺序 = %v, want [101 102 103]", got)
	}
	m = execCmd(t, m, cmd)
	call, _ = api.lastSortCall()
	if call.listVer != 101 {
		t.Fatalf("第二次提交 list_ver = %d, want 101", call.listVer)
	}
	if got := []string{call.order[0].FileID, call.order[1].FileID, call.order[2].FileID}; strings.Join(got, ",") != "101,102,103" {
		t.Fatalf("第二次提交顺序 = %v", got)
	}
	if m.detailState.sortVer != 102 {
		t.Fatalf("第二次成功后 list_ver = %d, want 102", m.detailState.sortVer)
	}
}

func TestPlaylistSortFailureRollsBackLocalOrder(t *testing.T) {
	api := newWaveAPI(1, 3)
	m := sortedDetail(t, 120, 40, api, 3)
	m, _ = press(t, m, keyPress(tea.KeyDown, ""))
	api.setSortSubmitErr(kugou.ErrNetwork)

	next, cmd := press(t, m, keyPress('K', "K"))
	m = next
	if got := detailFileIDs(m); strings.Join(got, ",") != "102,101,103" {
		t.Fatalf("提交前应先乐观上移，实际 %v", got)
	}
	m = execCmd(t, m, cmd)

	if got := detailFileIDs(m); strings.Join(got, ",") != "101,102,103" {
		t.Fatalf("失败后未回滚本地顺序：%v", got)
	}
	if m.contentState().sel != 1 {
		t.Fatalf("失败后选中 = %d, want 1", m.contentState().sel)
	}
	if m.detailState.sortVer != 100 {
		t.Fatalf("失败后 list_ver = %d, want 100", m.detailState.sortVer)
	}
	if m.detailState.sortSubmitting {
		t.Fatal("失败后仍显示提交中")
	}
	for _, want := range []string{"排序失败：网络失败", "已恢复原顺序"} {
		if !strings.Contains(m.status, want) {
			t.Errorf("状态缺少 %q：%q", want, m.status)
		}
	}
	if _, ok := api.lastSortCall(); !ok {
		t.Fatal("失败场景仍应记录提交请求")
	}
}

func TestPlaylistSortRefusesCollectedPlaylist(t *testing.T) {
	api := newWaveAPI(0, 0)
	api.addPlaylist(kugou.Playlist{ID: "fav", ListID: "9", Name: "他人歌单", Own: false}, []kugou.Song{
		{Hash: "f1", FileID: "901", Title: "收藏曲目一", Artists: []string{"歌手"}},
		{Hash: "f2", FileID: "902", Title: "收藏曲目二", Artists: []string{"歌手"}},
	})
	m := loadPlaylists(t, 120, 40, api)
	m = openTestPlaylist(t, m, 0)
	if !strings.Contains(m.status, "收藏歌单不可排序") {
		t.Fatalf("打开收藏歌单时缺少不可排序提示：%q", m.status)
	}
	if frame := plainContent(m.View()); strings.Contains(frame, "K 上移") {
		t.Fatalf("收藏歌单不应显示排序快捷键\n%s", frame)
	}
	if api.sortStateCount() != 0 {
		t.Fatalf("收藏歌单不应读取排序状态，实际 %d 次", api.sortStateCount())
	}
	m, _ = press(t, m, keyPress(tea.KeyDown, ""))
	next, cmd := press(t, m, keyPress('K', "K"))
	if cmd != nil {
		t.Fatal("收藏歌单不应发排序请求")
	}
	if got := detailFileIDs(next); strings.Join(got, ",") != "901,902" {
		t.Fatalf("收藏歌单顺序被改动：%v", got)
	}
	if !strings.Contains(next.status, "收藏歌单不支持调整曲目顺序") {
		t.Fatalf("状态 = %q", next.status)
	}
	if _, ok := api.lastSortCall(); ok {
		t.Fatal("收藏歌单不应调用排序写接口")
	}
}

func TestPlaylistSortRefusesIncompletePagination(t *testing.T) {
	api := newWaveAPI(1, 5)
	m := loadPlaylists(t, 120, 40, api)
	m = openTestPlaylist(t, m, 0) // pageSize=2，仍有下一页
	if !m.detailState.hasMore {
		t.Fatal("测试前置：应只加载了第一页")
	}
	m, _ = press(t, m, keyPress(tea.KeyDown, ""))
	next, cmd := press(t, m, keyPress('K', "K"))
	if cmd != nil {
		t.Fatal("未加载全部曲目时不应提交部分表")
	}
	if !strings.Contains(next.status, "需加载全部曲目才能排序") {
		t.Fatalf("状态 = %q", next.status)
	}
	if got := len(next.detailState.songs); got != 2 {
		t.Fatalf("本地曲目数 = %d, want 2", got)
	}
	if _, ok := api.lastSortCall(); ok {
		t.Fatal("未加载全部曲目时不应调用排序写接口")
	}
}

func TestPlaylistSortKeysDisabledWhileModalOpen(t *testing.T) {
	api := newWaveAPI(1, 3)
	m := sortedDetail(t, 120, 40, api, 3)
	m, _ = press(t, m, keyPress(tea.KeyDown, ""))
	m, _ = press(t, m, keyPress('x', "x"))
	if len(m.modals) != 1 {
		t.Fatalf("x 应打开删除确认，modals=%d", len(m.modals))
	}
	before := strings.Join(detailFileIDs(m), ",")
	for _, r := range []rune{'K', 'J'} {
		next, cmd := press(t, m, keyPress(r, string(r)))
		if cmd != nil {
			t.Fatalf("模态打开时 %c 不应发排序请求", r)
		}
		m = next
	}
	if got := strings.Join(detailFileIDs(m), ","); got != before {
		t.Fatalf("模态打开时曲目被移动：%s -> %s", before, got)
	}
	if _, ok := api.lastSortCall(); ok {
		t.Fatal("模态打开时不应提交排序")
	}
	if len(m.modals) != 1 {
		t.Fatalf("快捷键不应关闭模态，modals=%d", len(m.modals))
	}
}

func TestPlaylistSortUnsupportedDataLayer(t *testing.T) {
	m := loadPlaylistsWithAPI(t, 120, 40, fake.New())
	m = openTestPlaylist(t, m, 0)
	if !strings.Contains(m.status, "当前数据层不支持排序") {
		t.Fatalf("打开详情时缺少不支持排序提示：%q", m.status)
	}
	if frame := plainContent(m.View()); strings.Contains(frame, "K 上移") {
		t.Fatalf("不支持排序的数据层不应显示排序快捷键\n%s", frame)
	}
	next, cmd := press(t, m, keyPress('K', "K"))
	if cmd != nil {
		t.Fatal("不支持排序的数据层不应发请求")
	}
	if !strings.Contains(next.status, "当前数据层不支持歌单排序") {
		t.Fatalf("状态 = %q", next.status)
	}
}

func TestPlaylistSortSnapshots(t *testing.T) {
	for _, size := range [][2]int{{120, 40}, {60, 24}} {
		w, h := size[0], size[1]
		api := newWaveAPI(3, 4)
		api.setPageSize(100)
		m := loadPlaylists(t, w, h, api)
		m = openTestPlaylist(t, m, 1)
		m, _ = press(t, m, keyPress(tea.KeyDown, ""))
		assertFullFrame(t, m, w, h)
		goldenView(t, fmt.Sprintf("playlist-sort-%dx%d", w, h), m)
	}
}
