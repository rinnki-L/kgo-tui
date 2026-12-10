package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/config"
	"github.com/rinnki-L/kgo-tui/internal/kugou"
	"github.com/rinnki-L/kgo-tui/internal/kugou/fake"
)

// loadPlaylists 进入我的歌单页并执行首次加载。
func loadPlaylists(t *testing.T, w, h int, api *waveAPI) Model {
	t.Helper()
	m := newSizedAPI(t, w, h, api)
	next, cmd := press(t, m, keyPress('5', "5"))
	m = next
	return execCmd(t, m, cmd)
}

// loadPlaylistsWithAPI 用任意数据层进入我的歌单页并执行首次加载。
func loadPlaylistsWithAPI(t *testing.T, w, h int, api kugou.MusicAPI) Model {
	t.Helper()
	m := newSizedAPI(t, w, h, api)
	next, cmd := press(t, m, keyPress('5', "5"))
	m = next
	return execCmd(t, m, cmd)
}

// openTestPlaylist 打开列表第 idx 个歌单并执行第一页请求。
func openTestPlaylist(t *testing.T, m Model, idx int) Model {
	t.Helper()
	for i := 0; i < idx; i++ {
		m, _ = press(t, m, keyPress(tea.KeyDown, ""))
	}
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = next
	return execCmd(t, m, cmd)
}

func TestPlaylistsPageStates(t *testing.T) {
	t.Run("未接入", func(t *testing.T) {
		m := newSized(t, 120, 40)
		m, _ = press(t, m, keyPress('5', "5"))
		frame := plainContent(m.View())
		if !strings.Contains(frame, "数据服务未接入") || !strings.Contains(frame, "不做假数据") {
			t.Fatalf("未接入态缺失\n%s", frame)
		}
	})

	t.Run("未登录", func(t *testing.T) {
		api := newWaveAPI(1, 1)
		api.setLogin(false)
		m := loadPlaylists(t, 120, 40, api)
		frame := plainContent(m.View())
		for _, want := range []string{"需要登录后才能查看我的歌单", "F5 扫码", "8 账号页"} {
			if !strings.Contains(frame, want) {
				t.Errorf("未登录态缺少 %q\n%s", want, frame)
			}
		}
	})

	t.Run("加载中", func(t *testing.T) {
		api := newWaveAPI(1, 1)
		m := newSizedAPI(t, 120, 40, api)
		m, cmd := press(t, m, keyPress('5', "5"))
		if cmd == nil {
			t.Fatal("进入歌单页应发起加载")
		}
		if !strings.Contains(plainContent(m.View()), "正在加载我的歌单") {
			t.Fatalf("加载中态缺失\n%s", plainContent(m.View()))
		}
	})

	t.Run("空列表", func(t *testing.T) {
		m := loadPlaylists(t, 120, 40, newWaveAPI(0, 0))
		frame := plainContent(m.View())
		for _, want := range []string{"暂无歌单", "/ 搜索"} {
			if !strings.Contains(frame, want) {
				t.Errorf("空态缺少 %q\n%s", want, frame)
			}
		}
	})

	t.Run("错误可重试", func(t *testing.T) {
		api := newWaveAPI(1, 1)
		api.setListErr(kugou.ErrNetwork)
		m := loadPlaylists(t, 120, 40, api)
		frame := plainContent(m.View())
		for _, want := range []string{"加载失败：网络失败", "按 r 重试"} {
			if !strings.Contains(frame, want) {
				t.Errorf("错误态缺少 %q\n%s", want, frame)
			}
		}

		api.setListErr(nil)
		next, cmd := press(t, m, keyPress('r', "r"))
		m = execCmd(t, next, cmd)
		if !strings.Contains(plainContent(m.View()), "测试歌单 01") {
			t.Fatal("r 重试后应显示歌单")
		}
	})
}

func TestPlaylistsListShowsCountAndSelection(t *testing.T) {
	m := loadPlaylists(t, 120, 40, newWaveAPI(3, 4))
	frame := plainContent(m.View())
	for _, want := range []string{"我的歌单 · 共 3 个", "测试歌单 01", "4 首", "▸"} {
		if !strings.Contains(frame, want) {
			t.Errorf("列表缺少 %q\n%s", want, frame)
		}
	}
	// 无 API 的骨架页不再有「占位条目」。
	if strings.Contains(frame, "占位") {
		t.Fatal("我的歌单页仍有占位条目")
	}
}

func TestPlaylistDetailPaginationByScrolling(t *testing.T) {
	api := newWaveAPI(1, 5)
	m := loadPlaylists(t, 120, 40, api)
	m = openTestPlaylist(t, m, 0)
	if !m.detail {
		t.Fatal("Enter 应进入详情")
	}
	if len(m.detailState.songs) != 2 || !m.detailState.hasMore {
		t.Fatalf("第 1 页 = %d 首 hasMore=%v, want 2/true",
			len(m.detailState.songs), m.detailState.hasMore)
	}

	// 滚到底触发下一页。
	next, cmd := press(t, m, keyPress(tea.KeyDown, ""))
	m = execCmd(t, next, cmd)
	if len(m.detailState.songs) != 4 {
		t.Fatalf("第 2 页后 = %d 首, want 4", len(m.detailState.songs))
	}
	if !m.detailState.hasMore {
		t.Fatal("第 2 页后仍有下一页")
	}
	// 再滚到当前最后一项，加载第 3 页。
	for m.contentState().sel < len(m.detailState.songs)-1 {
		next, cmd = press(t, m, keyPress(tea.KeyDown, ""))
		m = execCmd(t, next, cmd)
	}
	if len(m.detailState.songs) != 5 || m.detailState.hasMore {
		t.Fatalf("第 3 页后 = %d 首 hasMore=%v, want 5/false",
			len(m.detailState.songs), m.detailState.hasMore)
	}
}

func TestPlaylistPlayWholeUsesOriginalOrder(t *testing.T) {
	api := newWaveAPI(1, 2)
	m := loadPlaylists(t, 120, 40, api)
	m = openTestPlaylist(t, m, 0)
	m, _ = press(t, m, keyPress(tea.KeyDown, "")) // 选中第 2 首
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = execCmd(t, next, cmd)

	songs := m.queue.List()
	if m.queue.Len() != 2 || m.queue.Index() != 1 {
		t.Fatalf("队列 = %d 首 idx %d, want 2/1", m.queue.Len(), m.queue.Index())
	}
	if songs[0].Hash != "g0-h0" || songs[1].Hash != "g0-h1" {
		t.Fatalf("队列顺序 = %+v", songs)
	}
	if !strings.Contains(m.queueSource, "测试歌单 01") {
		t.Fatalf("队列来源 = %q", m.queueSource)
	}
	if m.nowPlaying != "g0-h1" {
		t.Fatalf("nowPlaying = %q", m.nowPlaying)
	}
}

func TestPlaylistDeleteConfirmOnlySelectedDuplicate(t *testing.T) {
	api := newWaveAPI(1, 2)
	// 制造同名的两条不同曲目。
	api.songs["g0"] = []kugou.Song{
		{Hash: "dup-a", FileID: "501", Title: "同名曲", Artists: []string{"歌手"}, Duration: 60},
		{Hash: "dup-b", FileID: "502", Title: "同名曲", Artists: []string{"歌手"}, Duration: 60},
	}
	m := loadPlaylists(t, 120, 40, api)
	m = openTestPlaylist(t, m, 0)
	m, _ = press(t, m, keyPress(tea.KeyDown, "")) // 选中第二条

	next, cmd := press(t, m, keyPress('x', "x"))
	m = next
	if cmd != nil {
		t.Fatal("x 只应打开确认，不应直接删除")
	}
	if len(m.modals) != 1 || m.modals[0].Kind != ModalDeleteSong {
		t.Fatalf("x 应打开删除确认，modals=%d", len(m.modals))
	}
	if len(m.detailState.songs) != 2 {
		t.Fatal("确认前不应删除")
	}
	// 默认焦点在取消：Enter 取消。
	m, _ = press(t, m, keyPress(tea.KeyEnter, ""))
	if len(m.detailState.songs) != 2 || len(m.modals) != 0 {
		t.Fatalf("取消后 songs=%d modals=%d", len(m.detailState.songs), len(m.modals))
	}

	// 再次 x，Tab 到删除后 Enter。
	m, _ = press(t, m, keyPress('x', "x"))
	m, _ = press(t, m, keyPress(tea.KeyTab, ""))
	next, cmd = press(t, m, keyPress(tea.KeyEnter, ""))
	m = execCmd(t, next, cmd)

	if len(m.detailState.songs) != 1 || m.detailState.songs[0].Hash != "dup-a" {
		t.Fatalf("删除后列表 = %+v, want 只保留 dup-a", m.detailState.songs)
	}
	if api.lastRemove() != "dup-b" {
		t.Fatalf("删除请求 Hash = %q, want dup-b", api.lastRemove())
	}
	if m.detailState.playlist.Count != 1 {
		t.Fatalf("歌单曲目数 = %d, want 1", m.detailState.playlist.Count)
	}
	if !strings.Contains(m.status, "已从歌单删除：同名曲") {
		t.Fatalf("状态 = %q", m.status)
	}
}

func TestPlaylistAddToOtherPlaylist(t *testing.T) {
	api := newWaveAPI(2, 1)
	m := loadPlaylists(t, 120, 40, api)
	m = openTestPlaylist(t, m, 0)
	next, cmd := press(t, m, keyPress('f', "f"))
	m = next
	if len(m.modals) != 1 || m.modals[0].Kind != ModalPlaylistPick {
		t.Fatalf("f 应打开歌单选择，modals=%d", len(m.modals))
	}
	if cmd != nil {
		t.Fatal("打开选择弹窗不应发写请求")
	}
	frame := plainContent(m.View())
	if !strings.Contains(frame, "目标歌单") || !strings.Contains(frame, "测试歌单 02") {
		t.Fatalf("选择弹窗未显示目标歌单\n%s", frame)
	}
	next, cmd = press(t, m, keyPress(tea.KeyEnter, ""))
	m = execCmd(t, next, cmd)

	if api.lastAdd() != "l1" {
		t.Fatalf("加歌目标 ListID = %q, want l1", api.lastAdd())
	}
	if got := m.playlists[1].Count; got != 2 {
		t.Fatalf("目标歌单曲目数 = %d, want 2", got)
	}
	if !strings.Contains(m.status, "已加入歌单「测试歌单 02」") {
		t.Fatalf("状态 = %q", m.status)
	}
}

func TestPlaylistFavoriteRollsBackInDetail(t *testing.T) {
	api := newWaveAPI(1, 1)
	m := loadPlaylists(t, 120, 40, api)
	m = openTestPlaylist(t, m, 0)
	api.setFavErr(kugou.ErrNetwork)
	next, cmd := press(t, m, keyPress('c', "c"))
	m = next
	if !m.detailState.songs[0].Liked {
		t.Fatal("收藏应先乐观更新")
	}
	m = execCmd(t, m, cmd)
	if m.detailState.songs[0].Liked {
		t.Fatal("收藏失败应回滚详情列表")
	}
	if !strings.Contains(m.status, "收藏失败") {
		t.Fatalf("状态 = %q", m.status)
	}
}

func TestPlaylistDetailModalBlocksPageKeys(t *testing.T) {
	m := loadPlaylists(t, 120, 40, newWaveAPI(2, 2))
	m = openTestPlaylist(t, m, 0)
	m, _ = press(t, m, keyPress('x', "x"))
	beforePage := m.Page()
	beforeSel := m.contentState().sel
	for _, r := range []rune{'5', 'r', 'f', 'j'} {
		m, _ = press(t, m, keyPress(r, string(r)))
	}
	if m.Page() != beforePage || m.contentState().sel != beforeSel {
		t.Fatalf("模态打开时页面键失效，page=%v sel=%d", m.Page(), m.contentState().sel)
	}
	if len(m.modals) != 1 {
		t.Fatalf("页面键不应关闭删除确认，modals=%d", len(m.modals))
	}
}

func TestPlaylistDetailStates(t *testing.T) {
	t.Run("加载中", func(t *testing.T) {
		m := loadPlaylists(t, 120, 40, newWaveAPI(1, 2))
		m, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
		if cmd == nil {
			t.Fatal("进入详情应发起曲目请求")
		}
		if !strings.Contains(plainContent(m.View()), "正在加载歌单曲目") {
			t.Fatalf("详情加载态缺失\n%s", plainContent(m.View()))
		}
	})

	t.Run("空歌单", func(t *testing.T) {
		m := loadPlaylists(t, 120, 40, newWaveAPI(1, 0))
		m = openTestPlaylist(t, m, 0)
		frame := plainContent(m.View())
		for _, want := range []string{"歌单暂无曲目", "按 r 刷新", "Esc 返回"} {
			if !strings.Contains(frame, want) {
				t.Errorf("空详情缺少 %q\n%s", want, frame)
			}
		}
	})

	t.Run("错误可重试", func(t *testing.T) {
		api := newWaveAPI(1, 2)
		api.setSongsErr(kugou.ErrNetwork)
		m := loadPlaylists(t, 120, 40, api)
		m = openTestPlaylist(t, m, 0)
		frame := plainContent(m.View())
		for _, want := range []string{"加载歌单曲目失败：网络失败", "按 r 重试"} {
			if !strings.Contains(frame, want) {
				t.Errorf("错误详情缺少 %q\n%s", want, frame)
			}
		}
		api.setSongsErr(nil)
		next, cmd := press(t, m, keyPress('r', "r"))
		m = execCmd(t, next, cmd)
		if len(m.detailState.songs) != 2 {
			t.Fatalf("r 重试后 = %d 首, want 2", len(m.detailState.songs))
		}
	})
}

func TestWave3PagesFitAllWidths(t *testing.T) {
	for _, size := range [][2]int{{120, 40}, {60, 24}, {44, 20}, {40, 15}} {
		w, h := size[0], size[1]
		list := loadPlaylists(t, w, h, newWaveAPI(2, 3))
		assertFullFrame(t, list, w, h)
		detail := openTestPlaylist(t, list, 0)
		assertFullFrame(t, detail, w, h)

		settings := openSettings(t, newSizedWithStore(t, w, h,
			WithSettingsStore(&staticStore{load: config.DefaultSettings()})))
		assertFullFrame(t, settings, w, h)

		api := newWaveAPI(1, 1)
		api.setLogin(false)
		account := accountPage(t, w, h, api)
		assertFullFrame(t, account, w, h)
		qr := startQR(t, account)
		assertFullFrame(t, qr, w, h)
	}
}

func TestPlaylistSnapshots(t *testing.T) {
	for _, size := range [][2]int{{120, 40}, {60, 24}} {
		w, h := size[0], size[1]
		api := newWaveAPI(3, 4)
		m := loadPlaylists(t, w, h, api)
		assertFullFrame(t, m, w, h)
		goldenView(t, fmt.Sprintf("playlists-%dx%d", w, h), m)

		m = openTestPlaylist(t, m, 1)
		assertFullFrame(t, m, w, h)
		goldenView(t, fmt.Sprintf("playlist-detail-%dx%d", w, h), m)
	}
}

// ---- phase 2 歌单管理 ----

func TestPlaylistCreateValidationThenSuccess(t *testing.T) {
	api := newWaveAPI(1, 1)
	m := loadPlaylists(t, 120, 40, api)
	next, cmd := press(t, m, keyPress('n', "n"))
	m = next
	if cmd != nil {
		t.Fatal("n 只应打开输入模态，不应直接创建")
	}
	if len(m.modals) != 1 || m.modals[0].Kind != ModalPlaylistName || m.modals[0].NameAction != playlistNameCreate {
		t.Fatalf("n 应打开新建输入模态，modals=%+v", m.modals)
	}

	// 空名称：留在模态并提示。
	next, cmd = press(t, m, keyPress(tea.KeyEnter, ""))
	m = next
	if cmd != nil || len(m.modals) != 1 || m.modals[0].Err != "名称不能为空" {
		t.Fatalf("空名称应拦下，modals=%+v cmd=%v", m.modals, cmd)
	}

	// 重复名称：拦下且不改列表。
	m = typed(t, m, "测试歌单 01")
	next, cmd = press(t, m, keyPress(tea.KeyEnter, ""))
	m = next
	if cmd != nil || len(m.modals) != 1 || !strings.Contains(m.modals[0].Err, "已有同名歌单") {
		t.Fatalf("重复名称应拦下，modals=%+v", m.modals)
	}

	// 清空后创建成功：列表立即出现新歌单。
	m, _ = press(t, m, keyPress(0x15, ""))
	m = typed(t, m, "新歌单")
	next, cmd = press(t, m, keyPress(tea.KeyEnter, ""))
	m = execCmd(t, next, cmd)
	if len(m.playlists) != 2 || m.playlists[1].Name != "新歌单" || !m.playlists[1].Own {
		t.Fatalf("新建后列表 = %+v", m.playlists)
	}
	if api.lastCreate() != "新歌单" {
		t.Fatalf("新建请求名称 = %q", api.lastCreate())
	}
	if !strings.Contains(m.status, "已新建歌单「新歌单」") {
		t.Fatalf("状态 = %q", m.status)
	}
}

func TestPlaylistCreateFailureDoesNotChangeList(t *testing.T) {
	api := newWaveAPI(1, 1)
	api.setCreateErr(kugou.ErrNetwork)
	m := loadPlaylists(t, 120, 40, api)
	m, _ = press(t, m, keyPress('n', "n"))
	m = typed(t, m, "失败歌单")
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = execCmd(t, next, cmd)
	if len(m.playlists) != 1 || m.playlists[0].Name != "测试歌单 01" {
		t.Fatalf("失败后列表被改动：%+v", m.playlists)
	}
	for _, want := range []string{"新建歌单失败：网络失败", "原列表未改动"} {
		if !strings.Contains(m.status, want) {
			t.Errorf("状态缺少 %q：%q", want, m.status)
		}
	}
}

func TestPlaylistRenameValidationAndFailureKeepName(t *testing.T) {
	api := newWaveAPI(1, 1)
	m := loadPlaylists(t, 120, 40, api)
	next, cmd := press(t, m, keyPress('r', "r"))
	m = next
	if cmd != nil || len(m.modals) != 1 || m.modals[0].Kind != ModalPlaylistName || m.modals[0].Text != "测试歌单 01" {
		t.Fatalf("r 应打开预填名称的重命名模态，modals=%+v", m.modals)
	}
	m, _ = press(t, m, keyPress(0x15, ""))
	m = typed(t, m, "改好的名字")
	next, cmd = press(t, m, keyPress(tea.KeyEnter, ""))
	m = execCmd(t, next, cmd)
	if m.playlists[0].Name != "改好的名字" || api.lastRename() != "改好的名字" {
		t.Fatalf("重命名后 = %q / %q", m.playlists[0].Name, api.lastRename())
	}
	if !strings.Contains(m.status, "已重命名歌单") {
		t.Fatalf("状态 = %q", m.status)
	}

	api.setRenameErr(kugou.ErrNetwork)
	m, _ = press(t, m, keyPress('r', "r"))
	m, _ = press(t, m, keyPress(0x15, ""))
	m = typed(t, m, "不会生效")
	next, cmd = press(t, m, keyPress(tea.KeyEnter, ""))
	m = execCmd(t, next, cmd)
	if m.playlists[0].Name != "改好的名字" {
		t.Fatalf("失败后名称被改动：%q", m.playlists[0].Name)
	}
	for _, want := range []string{"重命名歌单失败：网络失败", "名称未改动"} {
		if !strings.Contains(m.status, want) {
			t.Errorf("状态缺少 %q：%q", want, m.status)
		}
	}
}

func TestPlaylistDeleteNeedsConfirmationAndUpdatesList(t *testing.T) {
	api := newWaveAPI(2, 1)
	m := loadPlaylists(t, 120, 40, api)
	next, cmd := press(t, m, keyPress('d', "d"))
	m = next
	if cmd != nil || len(m.modals) != 1 || m.modals[0].Kind != ModalDeletePlaylist {
		t.Fatalf("d 应打开删除确认，modals=%+v", m.modals)
	}
	frame := plainContent(m.View())
	for _, want := range []string{"确定删除歌单", "不可撤销", "不会从曲库消失"} {
		if !strings.Contains(frame, want) {
			t.Errorf("确认弹窗缺少后果说明 %q\n%s", want, frame)
		}
	}
	// 默认取消：Esc 不改列表。
	m, _ = press(t, m, keyPress(tea.KeyEsc, ""))
	if len(m.playlists) != 2 || len(m.modals) != 0 {
		t.Fatalf("取消后列表 = %d modals=%d", len(m.playlists), len(m.modals))
	}

	m, _ = press(t, m, keyPress('d', "d"))
	m, _ = press(t, m, keyPress(tea.KeyTab, ""))
	next, cmd = press(t, m, keyPress(tea.KeyEnter, ""))
	m = execCmd(t, next, cmd)
	if len(m.playlists) != 1 || m.playlists[0].Name != "测试歌单 02" {
		t.Fatalf("删除后列表 = %+v", m.playlists)
	}
	if api.deleteCount() != 1 || !strings.Contains(m.status, "已删除歌单「测试歌单 01」") {
		t.Fatalf("删除状态 = %q calls=%d", m.status, api.deleteCount())
	}
}

func TestPlaylistDeleteFailureKeepsList(t *testing.T) {
	api := newWaveAPI(1, 1)
	api.setDeleteErr(kugou.ErrNetwork)
	m := loadPlaylists(t, 120, 40, api)
	m, _ = press(t, m, keyPress('d', "d"))
	m, _ = press(t, m, keyPress(tea.KeyTab, ""))
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = execCmd(t, next, cmd)
	if len(m.playlists) != 1 {
		t.Fatalf("失败后列表 = %+v", m.playlists)
	}
	for _, want := range []string{"删除歌单失败：网络失败", "原列表未改动"} {
		if !strings.Contains(m.status, want) {
			t.Errorf("状态缺少 %q：%q", want, m.status)
		}
	}
}

func TestPlaylistDeleteRefusesCollectedPlaylist(t *testing.T) {
	api := newWaveAPI(0, 0)
	api.addPlaylist(kugou.Playlist{ID: "collection_1_42_9_0", ListID: "9", Name: "他人歌单", Own: false}, nil)
	m := loadPlaylists(t, 120, 40, api)
	next, cmd := press(t, m, keyPress('d', "d"))
	m = next
	if cmd != nil || len(m.modals) != 0 {
		t.Fatal("收藏歌单不应打开自建删除确认")
	}
	if !strings.Contains(m.status, "请按 c 取消收藏") {
		t.Fatalf("状态 = %q", m.status)
	}
}

func TestPlaylistCollectToggleFromSearch(t *testing.T) {
	api := newWaveAPI(0, 0)
	api.addPlaylist(kugou.Playlist{ID: "collection_1_42_9_0", ListID: "9", Name: "他人歌单", Owner: "别人", Own: false}, nil)
	m := searched(t, 120, 40, api, "他人")
	if m.search.kind != searchKindPlaylists {
		m, _ = press(t, m, keyPress('v', "v"))
	}
	if m.search.kind != searchKindPlaylists {
		t.Fatalf("v 后 kind = %v", m.search.kind)
	}

	next, cmd := press(t, m, keyPress('c', "c"))
	msg := cmd()
	updated, reload := next.Update(msg)
	m = execCmd(t, updated.(Model), reload)
	if api.collectCount() != 1 {
		t.Fatalf("收藏调用 = %d, want 1", api.collectCount())
	}
	if !strings.Contains(m.status, "已收藏歌单「他人歌单」") {
		t.Fatalf("收藏状态 = %q", m.status)
	}
	if len(m.playlists) != 1 || m.playlists[0].Name != "他人歌单" || m.playlists[0].Own {
		t.Fatalf("重新拉取后我的歌单 = %+v", m.playlists)
	}

	// 已收藏后再按 c：取消收藏并从我的歌单移除。
	next, cmd = press(t, m, keyPress('c', "c"))
	m = execCmd(t, next, cmd)
	if len(m.playlists) != 0 {
		t.Fatalf("取消收藏后 = %+v status=%q modals=%+v", m.playlists, m.status, m.modals)
	}
	if !strings.Contains(m.status, "已取消收藏歌单「他人歌单」") {
		t.Fatalf("取消收藏状态 = %q", m.status)
	}
}

func TestPlaylistCollectFailureDoesNotAdd(t *testing.T) {
	api := newWaveAPI(0, 0)
	api.addPlaylist(kugou.Playlist{ID: "collection_1_42_9_0", ListID: "9", Name: "他人歌单", Own: false}, nil)
	api.setCollectErr(kugou.ErrNetwork)
	m := searched(t, 120, 40, api, "他人")
	if m.search.kind != searchKindPlaylists {
		m, _ = press(t, m, keyPress('v', "v"))
	}
	next, cmd := press(t, m, keyPress('c', "c"))
	m = execCmd(t, next, cmd)
	if len(m.playlists) != 0 {
		t.Fatalf("失败后加入了我的歌单：%+v", m.playlists)
	}
	for _, want := range []string{"收藏歌单「他人歌单」失败：网络失败", "歌单未加入"} {
		if !strings.Contains(m.status, want) {
			t.Errorf("状态缺少 %q：%q", want, m.status)
		}
	}
}

func TestPlaylistManageEntriesHiddenWithoutAPI(t *testing.T) {
	// fake.New 只实现 MusicAPI 读写子集，不含管理接口：入口必须隐藏。
	m := loadPlaylistsWithAPI(t, 120, 40, fake.New())
	m.status = m.playlistManageHint()
	frame := plainContent(m.View())
	for _, hidden := range []string{"n 新建", "r 重命名", "d 删除", "c 取消收藏"} {
		if strings.Contains(frame, hidden) {
			t.Errorf("未实现管理接口仍显示入口 %q\n%s", hidden, frame)
		}
	}
	if !strings.Contains(frame, "R 刷新") {
		t.Errorf("未接入管理时应保留刷新入口\n%s", frame)
	}
}

func TestPlaylistManageModalSnapshots(t *testing.T) {
	for _, size := range [][2]int{{120, 40}, {60, 24}} {
		w, h := size[0], size[1]
		api := newWaveAPI(2, 2)
		m := loadPlaylists(t, w, h, api)
		create, _ := press(t, m, keyPress('n', "n"))
		create = typed(t, create, "季度新歌单")
		assertFullFrame(t, create, w, h)
		goldenView(t, fmt.Sprintf("playlist-create-modal-%dx%d", w, h), create)

		del, _ := press(t, m, keyPress('d', "d"))
		assertFullFrame(t, del, w, h)
		goldenView(t, fmt.Sprintf("playlist-delete-modal-%dx%d", w, h), del)
	}
}

func TestPlaylistManageHiddenWhenLoggedOut(t *testing.T) {
	api := newWaveAPI(1, 1)
	api.setLogin(false)
	m := loadPlaylists(t, 120, 40, api)
	frame := plainContent(m.View())
	for _, hidden := range []string{"n 新建", "r 重命名", "d 删除", "c 取消收藏", "R 刷新"} {
		if strings.Contains(frame, hidden) {
			t.Errorf("未登录态仍显示管理入口 %q\n%s", hidden, frame)
		}
	}
	for _, want := range []string{"需要登录后才能查看我的歌单", "F5 扫码"} {
		if !strings.Contains(frame, want) {
			t.Errorf("未登录态缺少 %q\n%s", want, frame)
		}
	}
}

func TestPlaylistCollectWithoutCreatorInfoDoesNotCallAPI(t *testing.T) {
	api := newWaveAPI(0, 0)
	api.addPlaylist(kugou.Playlist{ID: "gid-11", ListID: "11", Name: "无创建者歌单", Own: false}, nil)
	m := searched(t, 120, 40, api, "无创建者")
	if m.search.kind != searchKindPlaylists {
		m, _ = press(t, m, keyPress('v', "v"))
	}
	next, cmd := press(t, m, keyPress('c', "c"))
	m = next
	if cmd != nil {
		t.Fatal("缺少创建者信息不应发收藏请求")
	}
	if api.collectCount() != 0 {
		t.Fatalf("收藏调用 = %d, want 0", api.collectCount())
	}
	if !strings.Contains(m.status, "缺少创建者信息") {
		t.Fatalf("状态 = %q", m.status)
	}
}
