package tui

import (
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/player"
)

// click 通过 View.OnMouse 走完整命中链路，返回 Update 后的 Model。
func click(t *testing.T, m Model, x, y int, button tea.MouseButton) Model {
	t.Helper()
	v := m.View()
	if v.OnMouse == nil {
		t.Fatal("非沉浸页应装配 OnMouse")
	}
	cmd := v.OnMouse(tea.MouseClickMsg{X: x, Y: y, Button: button})
	if cmd == nil {
		t.Fatalf("(%d,%d) 不应是空白命中区", x, y)
	}
	next, _ := m.Update(cmd())
	out, ok := next.(Model)
	if !ok {
		t.Fatalf("Update 返回非 Model %T", next)
	}
	return out
}

func TestMouseNavClickSwitchesPageAndFocus(t *testing.T) {
	m := newSized(t, 120, 40)
	// 导航面板第 1 行起，y=2 是第 2 项「私人 FM」。
	m = click(t, m, 5, 2, tea.MouseLeft)
	if m.Page() != PageFM {
		t.Fatalf("点击导航后 page = %v, want 私人 FM", m.Page())
	}
	if m.Focus() != FocusNavigation {
		t.Fatalf("点击导航后焦点 = %v, want Navigation", m.Focus())
	}
	if m.layout.RightVisible {
		t.Fatal("点击到 FM 后右侧栏应收起")
	}
}

func TestMouseContentClickSelectsRow(t *testing.T) {
	m := newSized(t, 80, 24)
	m, _ = press(t, m, keyPress('5', "5"))
	// 内容区 y=1 是表头，y=2 起是第 1 项。
	m = click(t, m, 10, 6, tea.MouseLeft) // 第 5 项
	if got := m.contentState().sel; got != 4 {
		t.Fatalf("点击内容行后选中 = %d, want 4", got)
	}
	if m.Focus() != FocusContent {
		t.Fatalf("点击内容区后焦点 = %v, want Content", m.Focus())
	}
	if m.detail {
		t.Fatal("单击只选中，不打开详情")
	}
}

func TestMouseDoubleClickContentOpensDetail(t *testing.T) {
	m := newSized(t, 80, 24)
	m, _ = press(t, m, keyPress('5', "5"))
	m = click(t, m, 10, 6, tea.MouseLeft)
	m = click(t, m, 10, 6, tea.MouseLeft)
	if !m.detail || m.backDepth != 1 {
		t.Fatalf("双击应打开详情壳，detail=%v depth=%d", m.detail, m.backDepth)
	}
	// 右键返回。
	v := m.View()
	cmd := v.OnMouse(tea.MouseClickMsg{X: 10, Y: 6, Button: tea.MouseRight})
	if cmd == nil {
		t.Fatal("右键也应进入命中链路")
	}
	next, _ := m.Update(cmd())
	m = next.(Model)
	if m.detail || m.backDepth != 0 {
		t.Fatalf("右键返回后 detail=%v depth=%d", m.detail, m.backDepth)
	}
}

func TestMouseProgressClickSeeks(t *testing.T) {
	m := newSized(t, 120, 40)
	var region hitRegion
	found := false
	for _, r := range m.hitRegions() {
		if r.kind == hitProgress {
			region, found = r, true
			break
		}
	}
	if !found {
		t.Fatal("播放栏应生成进度条命中区")
	}
	x := region.x0 + region.w*3/4
	m = click(t, m, x, region.y0, tea.MouseLeft)
	st := playerState(m.playback)
	want := time.Duration(float64(st.Duration) * 3 / 4)
	if st.Position < want-time.Second || st.Position > want+time.Second {
		t.Fatalf("进度条点击后位置 = %v, want ≈%v", st.Position, want)
	}
}

func TestMouseVolumeClickSetsVolume(t *testing.T) {
	m := newSized(t, 120, 40)
	var region hitRegion
	for _, r := range m.hitRegions() {
		if r.kind == hitVolume {
			region = r
			break
		}
	}
	if region.w == 0 {
		t.Fatal("播放栏应生成音量命中区")
	}
	m = click(t, m, region.x0, region.y0, tea.MouseLeft)
	if got := m.playback.State().Volume; got > 0.15 {
		t.Fatalf("点击音量区左端后音量 = %.2f, want 接近 0", got)
	}
}

func TestMousePlayPauseButton(t *testing.T) {
	m := newSized(t, 120, 40)
	m = click(t, m, 2, m.layout.TopHeight+1, tea.MouseLeft)
	if m.playback.State().Status != player.StatusPlaying {
		t.Fatalf("点击播放按钮后状态 = %v, want Playing", m.playback.State().Status)
	}
}

func TestMouseWheelOnNavChangesPageWithoutFocus(t *testing.T) {
	m := newSized(t, 120, 40)
	m.focus = FocusContent
	v := m.View()
	cmd := v.OnMouse(tea.MouseWheelMsg{X: 5, Y: 2, Button: tea.MouseWheelDown})
	if cmd == nil {
		t.Fatal("导航区滚轮应有命中")
	}
	next, _ := m.Update(cmd())
	m = next.(Model)
	if m.navIdx != 1 {
		t.Fatalf("滚轮后 navIdx = %d, want 1", m.navIdx)
	}
	if m.Focus() != FocusContent {
		t.Fatalf("滚轮不应改变焦点，focus=%v", m.Focus())
	}
}

func TestModalBlocksBackgroundMouse(t *testing.T) {
	m := newSized(t, 120, 40)
	m, _ = press(t, m, keyPress('q', "q"))
	m = click(t, m, 5, 2, tea.MouseLeft) // 背景导航项
	if m.Page() != PageDaily {
		t.Fatalf("模态打开时背景点击不应切页，page=%v", m.Page())
	}
	if len(m.modals) != 1 {
		t.Fatalf("背景左键不应关闭模态，modals=%d", len(m.modals))
	}
}

func TestMouseHitCoordinatesStartAtZero(t *testing.T) {
	m := newSized(t, 120, 40)
	// (0,0) 是导航面板左上角边框，不在任何条目命中区。
	if v := m.View(); v.OnMouse == nil {
		t.Fatal("OnMouse 未装配")
	}
	if _, ok := m.hitRegions().at(0, 0); ok {
		t.Fatal("(0,0) 是边框，不应命中")
	}
}
