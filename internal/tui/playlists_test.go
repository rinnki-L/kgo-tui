package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/config"
	"github.com/rinnki-L/kgo-tui/internal/kugou"
)

// loadPlaylists 进入我的歌单页并执行首次加载。
func loadPlaylists(t *testing.T, w, h int, api *waveAPI) Model {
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
