package tui

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/config"
	"github.com/rinnki-L/kgo-tui/internal/kugou"
	"github.com/rinnki-L/kgo-tui/internal/player"
	"github.com/rinnki-L/kgo-tui/internal/theme"
)

type staticStore struct {
	load    config.Settings
	loadErr error
	saveErr error
	saved   *config.Settings
}

func (s *staticStore) Load() (config.Settings, error) { return s.load, s.loadErr }
func (s *staticStore) Save(v config.Settings) error {
	if s.saveErr != nil {
		return s.saveErr
	}
	cp := v
	s.saved = &cp
	return nil
}

func openSettings(t *testing.T, m Model) Model {
	t.Helper()
	next, _ := press(t, m, keyPress('7', "7"))
	return next
}

func settingsCursorTo(t *testing.T, m Model, row int) Model {
	t.Helper()
	for i := 0; i < row; i++ {
		m, _ = press(t, m, keyPress(tea.KeyDown, ""))
	}
	if m.settingsCursor != row {
		t.Fatalf("设置光标 = %d, want %d", m.settingsCursor, row)
	}
	return m
}

func TestSettingsPersistAndReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	m := openSettings(t, newSizedWithStore(t, 120, 40, WithSettings(path)))
	m = settingsCursorTo(t, m, 0)

	next, cmd := press(t, m, keyPress(tea.KeyLeft, ""))
	m = next
	if cmd == nil {
		t.Fatal("调整音质应立即保存")
	}
	m = execCmd(t, m, cmd)
	if m.settings.Quality != "128" || m.quality != kugou.Quality128 {
		t.Fatalf("音质 = %q/%v, want 128/Quality128", m.settings.Quality, m.quality)
	}

	loaded, err := config.LoadSettings(path)
	if err != nil {
		t.Fatalf("重读设置失败：%v", err)
	}
	if loaded.Quality != "128" {
		t.Fatalf("落盘音质 = %q, want 128", loaded.Quality)
	}

	// 重启后的模型应与磁盘一致。
	restarted := openSettings(t, newSizedWithStore(t, 120, 40, WithSettings(path)))
	if restarted.settings.Quality != "128" || restarted.quality != kugou.Quality128 {
		t.Fatalf("重启后音质 = %q/%v", restarted.settings.Quality, restarted.quality)
	}
	if !strings.Contains(plainContent(restarted.View()), "128K") {
		t.Fatalf("设置页未显示重启后的音质\n%s", plainContent(restarted.View()))
	}
}

func newSizedWithStore(t *testing.T, w, h int, opts ...Option) Model {
	t.Helper()
	all := append([]Option{WithAPI(newWaveAPI(1, 1))}, opts...)
	m := New(player.NewFake(), all...)
	next, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	return next.(Model)
}

func TestSettingsThemeAppliesImmediately(t *testing.T) {
	store := &staticStore{load: config.DefaultSettings()}
	m := openSettings(t, newSizedWithStore(t, 120, 40, WithSettingsStore(store)))
	m = settingsCursorTo(t, m, 3)
	if m.theme.Mode != theme.ModeDark {
		t.Fatalf("初始主题 = %v, want dark", m.theme.Mode)
	}

	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = next
	if m.theme.Mode != theme.ModeLight {
		t.Fatalf("Enter 后主题 = %v, want light", m.theme.Mode)
	}
	if !strings.Contains(m.status, "已立即生效") {
		t.Fatalf("状态 = %q", m.status)
	}
	m = execCmd(t, m, cmd)
	if store.saved == nil || store.saved.Theme != "light" {
		t.Fatalf("主题未立即写入：%+v", store.saved)
	}
	if !strings.Contains(plainContent(m.View()), "‹ 浅色 ›") {
		t.Fatalf("设置页未显示浅色\n%s", plainContent(m.View()))
	}
}

func TestSettingsImageProtocolCycleAndPersistence(t *testing.T) {
	store := &staticStore{load: config.DefaultSettings()}
	m := openSettings(t, newSizedWithStore(t, 120, 40, WithSettingsStore(store)))
	m = settingsCursorTo(t, m, 4)

	// 从默认 auto 开始向右循环：kitty → iterm2 → sixel → half → off → auto。
	want := []struct {
		key   string
		label string
	}{
		{"kitty", "Kitty"},
		{"iterm2", "iTerm2"},
		{"sixel", "Sixel"},
		{"half", "半块"},
		{"off", "关闭"},
		{"auto", "自动"},
	}
	for _, w := range want {
		next, cmd := press(t, m, keyPress(tea.KeyRight, ""))
		m = execCmd(t, next, cmd)
		if m.settings.ImageProtocol != w.key || m.imageProtocol != w.label {
			t.Fatalf("图片协议 = %q/%q, want %q/%q", m.settings.ImageProtocol, m.imageProtocol, w.key, w.label)
		}
		if !strings.Contains(m.status, "下次启动生效") {
			t.Fatalf("状态 = %q", m.status)
		}
		if store.saved == nil || store.saved.ImageProtocol != w.key {
			t.Fatalf("图片协议未持久化：%+v, want %q", store.saved, w.key)
		}
	}

	// 向左回绕：auto → off。
	next, cmd := press(t, m, keyPress(tea.KeyLeft, ""))
	m = execCmd(t, next, cmd)
	if m.settings.ImageProtocol != "off" {
		t.Fatalf("左移回绕后图片协议 = %q, want off", m.settings.ImageProtocol)
	}

	// 全局 p 也走同一六值循环：off → auto。
	m, _ = press(t, m, keyPress('p', "p"))
	if m.settings.ImageProtocol != "auto" {
		t.Fatalf("p 后图片协议 = %q, want auto", m.settings.ImageProtocol)
	}
	if !strings.Contains(plainContent(m.View()), "自动") {
		t.Fatalf("设置页未显示自动\n%s", plainContent(m.View()))
	}
}

func TestSettingsLyricsModeCyclesFour(t *testing.T) {
	store := &staticStore{load: config.DefaultSettings()}
	m := openSettings(t, newSizedWithStore(t, 120, 40, WithSettingsStore(store)))
	m = settingsCursorTo(t, m, 1)
	want := []struct {
		mode  lyricMode
		key   string
		label string
	}{
		{lyricTranslation, "translation", "翻译"},
		{lyricRoman, "roman", "罗马音"},
		{lyricCombined, "combined", "组合"},
		{lyricOriginal, "text", "原文"},
	}
	for _, w := range want {
		next, cmd := press(t, m, keyPress('l', "l"))
		m = next
		if cmd == nil {
			t.Fatal("歌词模式切换应立即保存")
		}
		if !strings.Contains(m.status, w.label) || !strings.Contains(m.status, "立即生效") {
			t.Fatalf("状态 = %q", m.status)
		}
		m = execCmd(t, m, cmd)
		if m.lyric.mode != w.mode || m.settings.LyricsMode != w.key {
			t.Fatalf("歌词模式 = %v/%q, want %v/%q", m.lyric.mode, m.settings.LyricsMode, w.mode, w.key)
		}
		if store.saved == nil || store.saved.LyricsMode != w.key {
			t.Fatalf("落盘歌词模式 = %+v, want %q", store.saved, w.key)
		}
	}
}

func TestSettingsSaveFailureVisible(t *testing.T) {
	store := &staticStore{load: config.DefaultSettings(), saveErr: errors.New("disk full")}
	var logged []string
	logger := WithErrorLogger(func(format string, args ...any) {
		logged = append(logged, fmt.Sprintf(format, args...))
	})
	m := openSettings(t, newSizedWithStore(t, 120, 40, logger, WithSettingsStore(store)))
	m = settingsCursorTo(t, m, 2)
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = execCmd(t, next, cmd)
	if !strings.Contains(m.status, "设置保存失败") || !strings.Contains(m.status, "请检查配置目录权限后重试") {
		t.Fatalf("保存失败未明确提示：%q", m.status)
	}
	if strings.Contains(m.status, "disk full") {
		t.Fatalf("保存失败不应回显原始错误：%q", m.status)
	}
	if m.settingsNote == "" {
		t.Fatal("保存失败应留在设置页提示中")
	}
	if len(logged) == 0 || !strings.Contains(strings.Join(logged, "\n"), "disk full") {
		t.Fatalf("原始错误应进入脱敏日志：%v", logged)
	}
}

func TestSettingsLoadFailureFixedMessage(t *testing.T) {
	store := &staticStore{load: config.DefaultSettings(), loadErr: errors.New("permission denied: /home/u/.config")}
	var logged []string
	logger := WithErrorLogger(func(format string, args ...any) {
		logged = append(logged, fmt.Sprintf(format, args...))
	})
	m := openSettings(t, newSizedWithStore(t, 120, 40, logger, WithSettingsStore(store)))
	if !strings.Contains(m.status, "设置读取失败") || !strings.Contains(m.status, "请检查配置目录权限后重试") {
		t.Fatalf("读取失败未给出下一步：%q", m.status)
	}
	if strings.Contains(m.status, "permission denied") || strings.Contains(m.status, ".config") {
		t.Fatalf("读取失败不应回显原始错误或路径：%q", m.status)
	}
	if len(logged) == 0 || !strings.Contains(strings.Join(logged, "\n"), "permission denied") {
		t.Fatalf("原始读取错误应进入脱敏日志：%v", logged)
	}
}

func TestSettingsFallbackUnavailableValues(t *testing.T) {
	store := &staticStore{load: config.Settings{
		Quality:       "hires",
		LyricsMode:    "karaoke",
		Theme:         "weird",
		ImageProtocol: "bogus",
	}}
	m := openSettings(t, newSizedWithStore(t, 120, 40, WithSettingsStore(store)))
	if m.settings.Quality != "320" || m.quality != kugou.Quality320 {
		t.Fatalf("不可用音质未回落：%q/%v", m.settings.Quality, m.quality)
	}
	if m.settings.LyricsMode != "text" {
		t.Fatalf("不可用歌词模式未回落：%q", m.settings.LyricsMode)
	}
	if m.settings.ImageProtocol != "auto" {
		t.Fatalf("不可用图片协议未回落：%q", m.settings.ImageProtocol)
	}
	if m.settingsNote == "" {
		t.Fatal("回落应告知用户")
	}
	frame := plainContent(m.View())
	for _, want := range []string{"已回落到 320K", "歌词模式 karaoke 不可用", "自动"} {
		if !strings.Contains(frame, want) {
			t.Errorf("回落提示缺少 %q\n%s", want, frame)
		}
	}
}

func TestSettingsWithoutStoreNotSilent(t *testing.T) {
	m := openSettings(t, newSized(t, 120, 40))
	m = settingsCursorTo(t, m, 2)
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = next
	if cmd != nil {
		t.Fatal("无存储时不应返回保存命令")
	}
	if !strings.Contains(m.status, "配置存储未接入") {
		t.Fatalf("无存储时状态 = %q", m.status)
	}
}

func TestSettingsSnapshots(t *testing.T) {
	for _, size := range [][2]int{{120, 40}, {60, 24}} {
		w, h := size[0], size[1]
		m := openSettings(t, newSizedWithStore(t, w, h, WithSettingsStore(&staticStore{load: config.DefaultSettings()})))
		assertFullFrame(t, m, w, h)
		goldenView(t, fmt.Sprintf("settings-%dx%d", w, h), m)
	}
}
