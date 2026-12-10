package tui

import (
	"regexp"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// ansiSGR 只匹配 SGR（颜色/属性）序列；快照断言的是去掉样式后的纯文本帧。
var ansiSGR = regexp.MustCompile("\x1b\\[[0-9;]*m")

func plainContent(v tea.View) string {
	return ansiSGR.ReplaceAllString(v.Content, "")
}

func TestViewSetsFrameFlags(t *testing.T) {
	m := newSized(t, 120, 40)
	v := m.View()
	if !v.AltScreen {
		t.Error("View.AltScreen 应为 true")
	}
	if v.MouseMode != tea.MouseModeCellMotion {
		t.Errorf("View.MouseMode = %v, want CellMotion", v.MouseMode)
	}
	if v.WindowTitle != "kgo-tui" {
		t.Errorf("View.WindowTitle = %q", v.WindowTitle)
	}
}

func TestViewBeforeWindowSize(t *testing.T) {
	m := New(nil)
	v := m.View()
	if v.Content == "" {
		t.Fatal("未收到 WindowSizeMsg 时也应给出一行提示")
	}
}
