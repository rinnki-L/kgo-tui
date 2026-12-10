package tui

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/rinnki-L/kgo-tui/internal/player"
)

var updateGolden = flag.Bool("update", false, "重新生成 testdata/golden 快照")

func newSized(t *testing.T, w, h int) Model {
	t.Helper()
	m := New(player.NewFake())
	next, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	sized, ok := next.(Model)
	if !ok {
		t.Fatalf("Update 返回了非 Model 类型 %T", next)
	}
	return sized
}

func keyPress(code rune, text string) tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: code, Text: text}
}

func press(t *testing.T, m Model, msg tea.KeyPressMsg) (Model, tea.Cmd) {
	t.Helper()
	next, cmd := m.Update(msg)
	out, ok := next.(Model)
	if !ok {
		t.Fatalf("Update 返回了非 Model 类型 %T", next)
	}
	return out, cmd
}

func TestGoldenFrames(t *testing.T) {
	cases := []struct {
		name string
		w, h int
	}{
		{"120x40", 120, 40},
		{"80x24", 80, 24},
		{"60x24", 60, 24},
		{"40x15", 40, 15},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := newSized(t, c.w, c.h)
			got := plainContent(m.View())

			path := filepath.Join("testdata", "golden", c.name+".txt")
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
		})
	}
}

func TestViewFitsWindow(t *testing.T) {
	sizes := [][2]int{{120, 40}, {112, 30}, {88, 25}, {80, 24}, {60, 24}, {44, 20}, {40, 15}}
	for _, size := range sizes {
		w, h := size[0], size[1]
		m := newSized(t, w, h)
		content := plainContent(m.View())
		lines := strings.Split(content, "\n")
		if len(lines) != h {
			t.Errorf("%dx%d: 行数 = %d, want %d", w, h, len(lines), h)
		}
		for i, line := range lines {
			if got := lipgloss.Width(line); got != w {
				t.Errorf("%dx%d: 第 %d 行列宽 = %d, want %d\n%q", w, h, i, got, w, line)
			}
		}
	}
}

func TestLayoutBreakpoints(t *testing.T) {
	cases := []struct {
		w                int
		nav, right, cont int
	}{
		{87, 0, 0, 87},
		{88, 22, 0, 66},
		{111, 22, 0, 89},
		{112, 22, 31, 59},
		{150, 22, 42, 86},
		{200, 22, 42, 136},
	}
	for _, c := range cases {
		l := ComputeLayout(c.w, 40)
		if l.NavWidth != c.nav || l.RightWidth != c.right || l.ContentWidth != c.cont {
			t.Errorf("W=%d: nav=%d right=%d content=%d, want %d/%d/%d",
				c.w, l.NavWidth, l.RightWidth, l.ContentWidth, c.nav, c.right, c.cont)
		}
		if l.TopHeight+l.BottomHeight != 40 {
			t.Errorf("W=%d: 高度合计 = %d", c.w, l.TopHeight+l.BottomHeight)
		}
	}
}

func TestTabTogglesFocus(t *testing.T) {
	m := newSized(t, 120, 40)
	if m.Focus() != FocusContent {
		t.Fatalf("初始焦点 = %v, want Content", m.Focus())
	}
	m, _ = press(t, m, keyPress(tea.KeyTab, ""))
	if m.Focus() != FocusNavigation {
		t.Fatalf("Tab 后焦点 = %v, want Navigation", m.Focus())
	}
	m, _ = press(t, m, keyPress(tea.KeyTab, ""))
	if m.Focus() != FocusContent {
		t.Fatalf("再 Tab 后焦点 = %v, want Content", m.Focus())
	}
}

func TestTabWithHiddenNav(t *testing.T) {
	m := newSized(t, 60, 24)
	m, _ = press(t, m, keyPress(tea.KeyTab, ""))
	if m.Focus() != FocusContent {
		t.Fatalf("窄屏焦点 = %v, want Content", m.Focus())
	}
	if !strings.Contains(m.status, "导航已收起") {
		t.Fatalf("窄屏 Tab 应提示导航收起，status=%q", m.status)
	}
}

func TestNumberSwitchesPage(t *testing.T) {
	m := newSized(t, 120, 40)
	m, _ = press(t, m, keyPress('5', "5"))
	if m.Page() != PagePlaylists {
		t.Fatalf("page = %v, want 我的歌单", m.Page())
	}
	if m.Focus() != FocusContent {
		t.Fatalf("数字切页后焦点 = %v, want Content", m.Focus())
	}
}

func TestModalBlocksPageKeys(t *testing.T) {
	m := newSized(t, 120, 40)
	m, _ = press(t, m, keyPress('q', "q"))
	if len(m.modals) != 1 || m.modals[0].Kind != ModalQuit {
		t.Fatalf("q 应打开退出确认，模态数 = %d", len(m.modals))
	}
	m, _ = press(t, m, keyPress('3', "3"))
	if m.Page() != PageDaily {
		t.Fatalf("模态打开时页面键不应生效，page = %v", m.Page())
	}
	if len(m.modals) != 1 {
		t.Fatalf("页面键不应关闭退出确认，模态数 = %d", len(m.modals))
	}
	m, _ = press(t, m, keyPress('n', "n"))
	if len(m.modals) != 0 {
		t.Fatalf("n 后模态数 = %d", len(m.modals))
	}
	m, _ = press(t, m, keyPress('3', "3"))
	if m.Page() != PageExplore {
		t.Fatalf("关闭模态后 page = %v, want 探索发现", m.Page())
	}
}

func TestHelpClosesOnAnyKey(t *testing.T) {
	m := newSized(t, 120, 40)
	m, _ = press(t, m, keyPress('?', "?"))
	if len(m.modals) != 1 {
		t.Fatalf("? 应打开帮助，模态数 = %d", len(m.modals))
	}
	m, _ = press(t, m, keyPress('3', "3"))
	if len(m.modals) != 0 {
		t.Fatalf("帮助应任意键关闭，模态数 = %d", len(m.modals))
	}
	if m.Page() != PageDaily {
		t.Fatalf("关闭帮助的那次按键不应同时切页，page = %v", m.Page())
	}
}

func TestQuitConfirm(t *testing.T) {
	m := newSized(t, 120, 40)
	m, _ = press(t, m, keyPress('q', "q"))
	if len(m.modals) != 1 || m.modals[0].Kind != ModalQuit {
		t.Fatalf("q 应打开退出确认")
	}
	m, _ = press(t, m, keyPress('n', "n"))
	if len(m.modals) != 0 {
		t.Fatalf("n 应取消退出确认")
	}
	m, _ = press(t, m, keyPress('q', "q"))
	// 破坏性操作默认焦点在「取消」：Enter 先取消，Tab 到「退出」后才退出。
	m, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	if cmd != nil {
		t.Fatal("退出确认默认焦点在取消，Enter 不应直接退出")
	}
	m, _ = press(t, m, keyPress('q', "q"))
	m, _ = press(t, m, keyPress(tea.KeyTab, ""))
	_, cmd = press(t, m, keyPress(tea.KeyEnter, ""))
	if cmd == nil {
		t.Fatal("Tab 聚焦到「退出」后 Enter 应返回 tea.Quit")
	}
}

func TestEscOpensQuitConfirmFromContent(t *testing.T) {
	m := newSized(t, 120, 40)
	m, _ = press(t, m, keyPress(tea.KeyEsc, ""))
	if len(m.modals) != 1 || m.modals[0].Kind != ModalQuit {
		t.Fatalf("Esc 在内容区应打开退出确认（分层退出的最外层）")
	}
}

func TestImmersiveToggle(t *testing.T) {
	m := newSized(t, 120, 40)
	m, _ = press(t, m, keyPress('i', "i"))
	if !m.immersive {
		t.Fatal("i 应进入沉浸页")
	}
	m, _ = press(t, m, keyPress(tea.KeyEsc, ""))
	if m.immersive {
		t.Fatal("Esc 应退出沉浸页")
	}
}

func TestFrameInterval(t *testing.T) {
	m := newSized(t, 120, 40)
	if _, ok := m.frameInterval(); ok {
		t.Fatal("空闲时不应 tick")
	}

	m, _ = press(t, m, keyPress(tea.KeySpace, ""))
	if d, ok := m.frameInterval(); !ok || d != framePlaying {
		t.Fatalf("播放中帧间隔 = %v,%v, want %v", d, ok, framePlaying)
	}

	m, _ = press(t, m, keyPress('i', "i"))
	if d, ok := m.frameInterval(); !ok || d != frameImmersive {
		t.Fatalf("沉浸播放帧间隔 = %v,%v, want %v", d, ok, frameImmersive)
	}

	m, _ = press(t, m, keyPress('i', "i"))
	m, _ = press(t, m, keyPress(tea.KeySpace, ""))
	_ = m.playback.Seek(30 * time.Second)
	if d, ok := m.frameInterval(); !ok || d != frameIdle {
		t.Fatalf("暂停且已有位置帧间隔 = %v,%v, want %v", d, ok, frameIdle)
	}
}

func TestTickChain(t *testing.T) {
	m := newSized(t, 120, 40)
	m, cmd := press(t, m, keyPress(tea.KeySpace, ""))
	if cmd == nil {
		t.Fatal("开始播放应启动 tick 链")
	}
	msg := cmd()
	tm, ok := msg.(tickMsg)
	if !ok {
		t.Fatalf("tick 返回 %T", msg)
	}
	next, cmd := m.Update(tm)
	m = next.(Model)
	if cmd == nil {
		t.Fatal("播放中 tick 后应继续调度")
	}
}

func BenchmarkModelView(b *testing.B) {
	m := New(player.NewFake())
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m = next.(Model)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = m.View()
	}
}
