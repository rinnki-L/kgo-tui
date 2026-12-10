package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
	"github.com/rinnki-L/kgo-tui/internal/kugou/fake"
)

// manyPlaylists 构造带多个歌单与曲目的假 API，供歌单页导航测试。
func manyPlaylists(n int) *fake.API {
	api := fake.New()
	api.PlaylistsData = make([]kugou.Playlist, 0, n)
	for i := 0; i < n; i++ {
		api.PlaylistsData = append(api.PlaylistsData, kugou.Playlist{
			ID: fmt.Sprintf("g%d", i), ListID: fmt.Sprintf("l%d", i),
			Name: fmt.Sprintf("歌单 %02d", i+1), Owner: "我", Count: 2, Own: true,
		})
	}
	return api
}

// openPlaylistsPage 切到我的歌单并执行首次加载命令。
func openPlaylistsPage(t *testing.T, w, h int, n int) Model {
	t.Helper()
	m := newSizedAPI(t, w, h, manyPlaylists(n))
	next, cmd := press(t, m, keyPress('5', "5"))
	m = next
	return execCmd(t, m, cmd)
}

func TestFMHidesRightPane(t *testing.T) {
	m := newSized(t, 120, 40)
	if !m.layout.RightVisible {
		t.Fatal("120 列应显示右侧栏")
	}
	m, _ = press(t, m, keyPress('2', "2"))
	if m.Page() != PageFM {
		t.Fatalf("page = %v, want 私人 FM", m.Page())
	}
	if m.layout.RightVisible || m.layout.RightWidth != 0 {
		t.Fatalf("私人 FM 应隐藏右侧栏，layout = %+v", m.layout)
	}
	if want := 120 - NavWidth; m.layout.ContentWidth != want {
		t.Fatalf("FM 内容宽 = %d, want %d", m.layout.ContentWidth, want)
	}
	if strings.Contains(plainContent(m.View()), "正在播放 ─") {
		t.Fatal("FM 页不应画右侧栏标题")
	}
	m, _ = press(t, m, keyPress('1', "1"))
	if !m.layout.RightVisible {
		t.Fatal("离开 FM 后右侧栏应恢复")
	}
}

func TestCompactModeBelowMinContent(t *testing.T) {
	m := newSized(t, 40, 15)
	if !m.layout.Compact() {
		t.Fatal("40 列内容区应进入紧凑模式")
	}
	if m.rowHeight() != 2 {
		t.Fatalf("紧凑模式行高 = %d, want 2", m.rowHeight())
	}
	m = newSized(t, 60, 24)
	if m.layout.Compact() {
		t.Fatal("60 列不应进入紧凑模式")
	}
}

func TestBackStackRestoresSelectionAndScroll(t *testing.T) {
	m := openPlaylistsPage(t, 80, 15, 30)
	for i := 0; i < 25; i++ {
		m, _ = press(t, m, keyPress(tea.KeyDown, ""))
	}
	before := m.contentState()
	if before.sel != 25 {
		t.Fatalf("选中项 = %d, want 25", before.sel)
	}
	if before.scroll == 0 {
		t.Fatal("25 项应把滚动窗口推离顶部")
	}

	m, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	if !m.detail || m.backDepth != 1 {
		t.Fatalf("Enter 应打开详情并压栈，detail=%v depth=%d", m.detail, m.backDepth)
	}
	m = execCmd(t, m, cmd)

	m, _ = press(t, m, keyPress(tea.KeyEsc, ""))
	if m.detail || m.backDepth != 0 {
		t.Fatalf("Esc 应弹栈，detail=%v depth=%d", m.detail, m.backDepth)
	}
	if m.Page() != PagePlaylists || m.Focus() != FocusContent {
		t.Fatalf("返回后 page=%v focus=%v", m.Page(), m.Focus())
	}
	after := m.contentState()
	if after != before {
		t.Fatalf("返回后选中/滚动 = %+v, want %+v", after, before)
	}
}

func TestDetailBackWithQAndBackspace(t *testing.T) {
	for _, key := range []tea.KeyPressMsg{
		keyPress('q', "q"),
		keyPress(tea.KeyBackspace, ""),
	} {
		m := openPlaylistsPage(t, 120, 40, 5)
		m, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
		m = execCmd(t, m, cmd)
		if !m.detail {
			t.Fatal("enter 应打开详情")
		}
		m, _ = press(t, m, key)
		if m.detail || m.backDepth != 0 {
			t.Fatalf("%s 应弹返回栈", key.String())
		}
		if len(m.modals) != 0 {
			t.Fatalf("%s 不应在返回栈存在时打开退出确认", key.String())
		}
	}
}

func TestPageSelectionStatePersistsAcrossSwitch(t *testing.T) {
	m := openPlaylistsPage(t, 80, 24, 20)
	for i := 0; i < 5; i++ {
		m, _ = press(t, m, keyPress(tea.KeyDown, ""))
	}
	m, _ = press(t, m, keyPress('1', "1"))
	m, _ = press(t, m, keyPress('5', "5"))
	if got := m.contentState().sel; got != 5 {
		t.Fatalf("切页返回后选中项 = %d, want 5", got)
	}
}

func TestEscLayers(t *testing.T) {
	m := newSized(t, 120, 40)

	// 1) 搜索模态：Esc 关闭模态，不切页、不弹退出确认。
	m, _ = press(t, m, keyPress('/', "/"))
	m, _ = press(t, m, keyPress(tea.KeyEsc, ""))
	if len(m.modals) != 0 || m.Page() != PageDaily {
		t.Fatalf("Esc 关闭搜索后 modals=%d page=%v", len(m.modals), m.Page())
	}

	// 2) 沉浸页：Esc 退出沉浸，不弹退出确认。
	m, _ = press(t, m, keyPress('i', "i"))
	m, _ = press(t, m, keyPress(tea.KeyEsc, ""))
	if m.immersive || len(m.modals) != 0 {
		t.Fatalf("Esc 退出沉浸后 immersive=%v modals=%d", m.immersive, len(m.modals))
	}

	// 3) 返回栈：Esc 弹栈。
	m = openPlaylistsPage(t, 120, 40, 3)
	m, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = execCmd(t, m, cmd)
	m, _ = press(t, m, keyPress(tea.KeyEsc, ""))
	if m.detail || len(m.modals) != 0 {
		t.Fatalf("Esc 弹栈后 detail=%v modals=%d", m.detail, len(m.modals))
	}
}

func TestSearchModalConsumesPageKeys(t *testing.T) {
	m := newSized(t, 120, 40)
	m, _ = press(t, m, keyPress('/', "/"))
	for _, r := range []rune{'1', 'q', '?'} {
		m, _ = press(t, m, keyPress(r, string(r)))
	}
	if m.Page() != PageDaily {
		t.Fatalf("搜索窗打开时数字键不应切页，page=%v", m.Page())
	}
	if len(m.modals) != 1 {
		t.Fatalf("q / ? 不应关闭搜索窗，modals=%d", len(m.modals))
	}
	top := m.modals[len(m.modals)-1]
	if top.Text != "1q?" {
		t.Fatalf("输入缓冲 = %q, want 1q?", top.Text)
	}

	m, _ = press(t, m, keyPress(tea.KeyEnter, ""))
	if len(m.modals) != 0 {
		t.Fatalf("Enter 应提交并关闭搜索窗，modals=%d", len(m.modals))
	}
	if m.Page() != PageSearch || m.searchQuery != "1q?" {
		t.Fatalf("提交后 page=%v query=%q", m.Page(), m.searchQuery)
	}
}

func TestSearchModalTabFocusAndCancel(t *testing.T) {
	m := newSized(t, 120, 40)
	m, _ = press(t, m, keyPress('/', "/"))
	m, _ = press(t, m, keyPress(tea.KeyTab, ""))
	m, _ = press(t, m, keyPress(tea.KeyTab, ""))
	if got := m.modals[len(m.modals)-1].Focus; got != 2 {
		t.Fatalf("Tab 两次后焦点 = %d, want 取消按钮", got)
	}
	m, _ = press(t, m, keyPress(tea.KeyEnter, ""))
	if len(m.modals) != 0 || m.Page() != PageDaily {
		t.Fatalf("取消后 modals=%d page=%v", len(m.modals), m.Page())
	}
}

func TestSearchModalEmptySubmitStaysOpen(t *testing.T) {
	m := newSized(t, 120, 40)
	m, _ = press(t, m, keyPress('/', "/"))
	m, _ = press(t, m, keyPress(tea.KeyEnter, ""))
	if len(m.modals) != 1 {
		t.Fatalf("空关键词不应关闭搜索窗，modals=%d", len(m.modals))
	}
}
