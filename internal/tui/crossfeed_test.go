package tui

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/config"
	"github.com/rinnki-L/kgo-tui/internal/player"
)

// crossfeedFake 在 player.Fake 之上记录 SetCrossfeed 收到的档位。
type crossfeedFake struct {
	*player.Fake
	mu      sync.Mutex
	presets []player.CrossfeedPreset
}

func (f *crossfeedFake) SetCrossfeed(p player.CrossfeedPreset) {
	f.mu.Lock()
	f.presets = append(f.presets, p)
	f.mu.Unlock()
}

func (f *crossfeedFake) lastPreset() (player.CrossfeedPreset, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.presets) == 0 {
		return 0, false
	}
	return f.presets[len(f.presets)-1], true
}

func openCrossfeed(t *testing.T, w, h int, pb player.Playback, opts ...Option) Model {
	t.Helper()
	all := append([]Option{WithAPI(newWaveAPI(1, 1))}, opts...)
	m := New(pb, all...)
	next, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	m = next.(Model)
	next, _ = press(t, m, keyPress('7', "7"))
	return next.(Model)
}

func TestCrossfeedCycleWrapAndApply(t *testing.T) {
	store := &staticStore{load: config.DefaultSettings()}
	pb := &crossfeedFake{Fake: player.NewFake()}
	m := openCrossfeed(t, 120, 40, pb, WithSettingsStore(store))

	// 构造期按默认档位应用一次：关闭。
	if p, ok := pb.lastPreset(); !ok || p != player.CrossfeedOff {
		t.Fatalf("构造期档位 = %v ok=%v, want Off", p, ok)
	}
	m = settingsCursorTo(t, m, settingsCrossfeedRow)
	frame := plainContent(m.View())
	if !strings.Contains(frame, "交叉馈送") || !strings.Contains(frame, "‹ 关闭 ›") {
		t.Fatalf("设置页未显示交叉馈送关闭档\n%s", frame)
	}

	// Enter 顺序循环：关闭→轻→中→强→关闭，并即时保存/应用。
	for _, idx := range []int{1, 2, 3, 0} {
		next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
		if !strings.Contains(next.status, "交叉馈送："+crossfeedLabels[idx]) || !strings.Contains(next.status, "已立即生效") {
			t.Fatalf("状态 = %q", next.status)
		}
		m = execCmd(t, next, cmd)
		wantPreset := player.CrossfeedPreset(idx) // 档位键顺序与预设常量一一对应
		if p, ok := pb.lastPreset(); !ok || p != wantPreset {
			t.Fatalf("Enter 后播放器档位 = %v ok=%v, want %v", p, ok, wantPreset)
		}
		if store.saved == nil || store.saved.Crossfeed != crossfeedKeys[idx] {
			t.Fatalf("档位未即时保存：%+v", store.saved)
		}
		if got := plainContent(m.View()); !strings.Contains(got, "‹ "+crossfeedLabels[idx]+" ›") {
			t.Fatalf("设置页档位显示错误，want %s\n%s", crossfeedLabels[idx], got)
		}
	}

	// 反向循环：关闭时按 ← 回绕到强。
	next, cmd := press(t, m, keyPress(tea.KeyLeft, ""))
	m = execCmd(t, next, cmd)
	if p, ok := pb.lastPreset(); !ok || p != player.CrossfeedStrong {
		t.Fatalf("← 回绕后档位 = %v ok=%v, want Strong", p, ok)
	}
	if m.settings.Crossfeed != "strong" {
		t.Fatalf("← 回绕后偏好 = %q, want strong", m.settings.Crossfeed)
	}
}

func TestCrossfeedPersistAndReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	pb1 := &crossfeedFake{Fake: player.NewFake()}
	m := openCrossfeed(t, 120, 40, pb1, WithSettings(path))
	m = settingsCursorTo(t, m, settingsCrossfeedRow)

	// → 三次：关闭→轻→中→强。
	for i := 0; i < 3; i++ {
		next, cmd := press(t, m, keyPress(tea.KeyRight, ""))
		m = execCmd(t, next, cmd)
	}
	loaded, err := config.LoadSettings(path)
	if err != nil {
		t.Fatalf("重读设置失败：%v", err)
	}
	if loaded.Crossfeed != "strong" {
		t.Fatalf("落盘档位 = %q, want strong", loaded.Crossfeed)
	}

	// 重开模型应恢复档位并在构造期应用到播放器。
	pb2 := &crossfeedFake{Fake: player.NewFake()}
	restarted := openCrossfeed(t, 120, 40, pb2, WithSettings(path))
	if p, ok := pb2.lastPreset(); !ok || p != player.CrossfeedStrong {
		t.Fatalf("重启后播放器档位 = %v ok=%v, want Strong", p, ok)
	}
	if got := plainContent(restarted.View()); !strings.Contains(got, "‹ 强 ›") {
		t.Fatalf("重启后设置页未显示强档\n%s", got)
	}
}

func TestCrossfeedUnsupportedHint(t *testing.T) {
	// 旧 Fake 没有 SetCrossfeed：无存储时状态与提示都要保留。
	m := openCrossfeed(t, 120, 40, player.NewFake())
	m = settingsCursorTo(t, m, settingsCrossfeedRow)
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = execCmd(t, next, cmd)
	for _, want := range []string{"交叉馈送：轻", "不支持", "偏好已保存但未生效"} {
		if !strings.Contains(m.status, want) {
			t.Fatalf("状态缺少 %q：%q", want, m.status)
		}
	}
	if got := plainContent(m.View()); !strings.Contains(got, "当前播放器不支持交叉馈送，偏好已保存但未生效") {
		t.Fatalf("提示未显示在设置页\n%s", got)
	}
	if m.settings.Crossfeed != "light" {
		t.Fatalf("不支持时偏好仍应记录：%q", m.settings.Crossfeed)
	}

	// 有存储时保存完成仍保留持续提示，并确实写入偏好。
	store := &staticStore{load: config.DefaultSettings()}
	m2 := openCrossfeed(t, 120, 40, player.NewFake(), WithSettingsStore(store))
	m2 = settingsCursorTo(t, m2, settingsCrossfeedRow)
	next, cmd = press(t, m2, keyPress(tea.KeyEnter, ""))
	m2 = execCmd(t, next, cmd)
	if !strings.Contains(m2.status, "不支持") {
		t.Fatalf("保存后状态 = %q", m2.status)
	}
	if store.saved == nil || store.saved.Crossfeed != "light" {
		t.Fatalf("不支持时偏好未持久化：%+v", store.saved)
	}
	if got := plainContent(m2.View()); !strings.Contains(got, "当前播放器不支持交叉馈送") {
		t.Fatalf("保存后提示未留在设置页\n%s", got)
	}
}

func TestCrossfeedOutOfRangeValue(t *testing.T) {
	for _, bad := range []string{"", "weird", "3", "Strong"} {
		if i := crossfeedIndex(bad); i != 0 {
			t.Errorf("crossfeedIndex(%q) = %d, want 0", bad, i)
		}
	}
	store := &staticStore{load: config.Settings{Quality: "320", Crossfeed: "weird"}}
	pb := &crossfeedFake{Fake: player.NewFake()}
	m := openCrossfeed(t, 120, 40, pb, WithSettingsStore(store))
	if m.settings.Crossfeed != "off" {
		t.Fatalf("越界偏好未回落：%q", m.settings.Crossfeed)
	}
	if p, ok := pb.lastPreset(); !ok || p != player.CrossfeedOff {
		t.Fatalf("越界值应用档位 = %v ok=%v, want Off", p, ok)
	}
	m = settingsCursorTo(t, m, settingsCrossfeedRow)
	if got := plainContent(m.View()); !strings.Contains(got, "‹ 关闭 ›") {
		t.Fatalf("越界值未显示关闭档\n%s", got)
	}
}

func TestCrossfeedRowSnapshot(t *testing.T) {
	store := &staticStore{load: config.DefaultSettings()}
	m := openCrossfeed(t, 120, 40, &crossfeedFake{Fake: player.NewFake()}, WithSettingsStore(store))
	m = settingsCursorTo(t, m, settingsCrossfeedRow)
	goldenView(t, "settings-crossfeed-120x40", m)
}
