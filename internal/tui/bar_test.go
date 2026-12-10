package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestPlaybackBarShowsRealSong(t *testing.T) {
	api := newWaveAPI(1, 2)
	m := loadedDaily(t, 120, 40, api)
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = execCmd(t, next, cmd)

	frame := plainContent(m.View())
	for _, want := range []string{
		"▶", "曲目 01", "测试歌手", "测试专辑", "正在播放",
	} {
		if !strings.Contains(frame, want) {
			t.Errorf("播放栏/右侧栏缺少 %q\n%s", want, frame)
		}
	}
	if strings.Contains(frame, "假数据") {
		t.Fatalf("界面仍有假数据文案\n%s", frame)
	}
	if !strings.Contains(frame, "♪") {
		t.Fatalf("列表/右侧栏缺少正在播放标记 ♪\n%s", frame)
	}

	// 暂停后状态与提示切换，tick 降到空闲节奏。
	next, cmd = press(t, m, keyPress(tea.KeySpace, ""))
	m = execCmd(t, next, cmd)
	frame = plainContent(m.View())
	if !strings.Contains(frame, "已暂停") || !strings.Contains(frame, "Space 继续") {
		t.Fatalf("暂停后播放栏未更新\n%s", frame)
	}
	if d, ok := m.frameInterval(); !ok || d != frameIdle {
		t.Fatalf("暂停后帧间隔 = %v,%v, want idle", d, ok)
	}
}

func TestIdleBarGivesNextStep(t *testing.T) {
	m := newSized(t, 120, 40)
	frame := plainContent(m.View())
	for _, want := range []string{"未在播放", "列表按 Enter 播放", "暂无歌词"} {
		if !strings.Contains(frame, want) {
			t.Errorf("空闲播放栏缺少 %q\n%s", want, frame)
		}
	}
}
