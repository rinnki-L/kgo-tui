package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rinnki-L/kgo-tui/internal/config"
	"github.com/rinnki-L/kgo-tui/internal/kugou"
)

func lyricModeTestLines() []kugou.LyricLine {
	return []kugou.LyricLine{
		{Start: 0, End: 3 * time.Second, Text: "前一行", Translation: "previous line", Roman: "mae no gyou"},
		{Start: 3 * time.Second, End: 7 * time.Second, Text: "当前歌词行", Translation: "当前翻译", Roman: "touzen"},
		{Start: 7 * time.Second, End: 10 * time.Second, Text: "后一行", Translation: "next line", Roman: "ato no gyou"},
	}
}

func lyricModeTestModel(t *testing.T, w, h int, mode lyricMode) Model {
	t.Helper()
	m := newSized(t, w, h)
	m.nowSong = kugou.Song{
		Hash: "lyric-mode", Title: "歌词模式示例", Artists: []string{"示例歌手"},
		Album: "示例专辑", Duration: 3*time.Minute + 45*time.Second,
	}
	m.lyric = lyricState{key: "lyric-mode", lines: lyricModeTestLines(), mode: mode}
	_ = m.playback.Seek(4 * time.Second)
	_ = m.playback.Pause()
	return m
}

func plainLyricWindow(m Model, n int, pos time.Duration) string {
	return ansiSGR.ReplaceAllString(strings.Join(m.immersiveLyricLines(n, pos), "\n"), "")
}

func TestLyricModeFourModesRender(t *testing.T) {
	pos := 4 * time.Second
	cases := []struct {
		mode       lyricMode
		want       []string
		notWant    []string
		persistKey string
	}{
		{lyricOriginal, []string{"当前歌词行"}, []string{"当前翻译", "touzen"}, "text"},
		{lyricTranslation, []string{"当前歌词行", "当前翻译"}, []string{"touzen"}, "translation"},
		{lyricRoman, []string{"当前歌词行", "touzen"}, []string{"当前翻译"}, "roman"},
		{lyricCombined, []string{"当前歌词行", "当前翻译", "touzen"}, nil, "combined"},
	}
	for _, tc := range cases {
		m := lyricModeTestModel(t, 120, 40, tc.mode)
		got := plainLyricWindow(m, 5, pos)
		for _, want := range tc.want {
			if !strings.Contains(got, want) {
				t.Fatalf("%s 模式缺少 %q\n%s", lyricModeLabel(tc.mode), want, got)
			}
		}
		for _, notWant := range tc.notWant {
			if strings.Contains(got, notWant) {
				t.Fatalf("%s 模式不应出现 %q\n%s", lyricModeLabel(tc.mode), notWant, got)
			}
		}
		if key := lyricModeKey(tc.mode); key != tc.persistKey {
			t.Fatalf("%s 持久化键 = %q, want %q", lyricModeLabel(tc.mode), key, tc.persistKey)
		}
	}
}

func TestLyricModeRightPanelSingleMatchingLine(t *testing.T) {
	line := lyricModeTestLines()[1]
	cases := []struct {
		mode lyricMode
		want string
	}{
		{lyricOriginal, "当前歌词行"},
		{lyricTranslation, "当前翻译"},
		{lyricRoman, "touzen"},
		{lyricCombined, "当前歌词行"},
	}
	for _, tc := range cases {
		if got := lyricPanelText(line, tc.mode); got != tc.want {
			t.Fatalf("%s 右栏单行 = %q, want %q", lyricModeLabel(tc.mode), got, tc.want)
		}
	}
	// 右栏不拼接翻译/罗马音，保证始终只有一行。
	m := lyricModeTestModel(t, 120, 40, lyricCombined)
	if got := lyricPanelText(m.lyric.lines[1], m.lyric.mode); strings.Contains(got, "/") {
		t.Fatalf("组合模式右栏不应拼接副行：%q", got)
	}
}

func TestLyricModeMissingContentFallsBackToOriginal(t *testing.T) {
	line := kugou.LyricLine{Start: 0, Text: "只有原文"}
	cases := []struct {
		mode  lyricMode
		hint  string
		other string
	}{
		{lyricTranslation, "缺翻译", "当前行缺罗马音"},
		{lyricRoman, "缺罗马音", "当前行缺翻译"},
		{lyricCombined, "缺翻译与罗马音", ""},
	}
	for _, tc := range cases {
		layers := lyricModeLayers(line, tc.mode)
		if !layers.degraded || layers.main != "只有原文" || len(layers.subs) != 0 {
			t.Fatalf("%s 缺失时应退化原文：%+v", lyricModeLabel(tc.mode), layers)
		}
		if got := lyricPanelText(line, tc.mode); got != "只有原文" {
			t.Fatalf("%s 右栏退化 = %q", lyricModeLabel(tc.mode), got)
		}
		m := lyricModeTestModel(t, 120, 40, tc.mode)
		m.lyric.lines = []kugou.LyricLine{line}
		_ = m.setLyricMode(tc.mode)
		if !strings.Contains(m.status, tc.hint) {
			t.Fatalf("%s 状态应提示 %q：%q", lyricModeLabel(tc.mode), tc.hint, m.status)
		}
		if tc.other != "" && strings.Contains(m.status, tc.other) {
			t.Fatalf("%s 不应提示其他缺失内容：%q", lyricModeLabel(tc.mode), m.status)
		}
		window := plainLyricWindow(m, 3, 0)
		if !strings.Contains(window, "只有原文") || strings.Contains(window, "翻译") {
			t.Fatalf("%s 沉浸页未退化原文：\n%s", lyricModeLabel(tc.mode), window)
		}
	}
}

func TestLyricModeSwitchImmediateAndPersisted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	m := openSettings(t, newSizedWithStore(t, 120, 40, WithSettings(path)))
	m = settingsCursorTo(t, m, 1)
	next, cmd := press(t, m, keyPress('l', "l"))
	m = execCmd(t, next, cmd)
	if m.lyric.mode != lyricTranslation || m.settings.LyricsMode != "translation" {
		t.Fatalf("第一次 l 后模式 = %v/%q", m.lyric.mode, m.settings.LyricsMode)
	}
	next, cmd = press(t, m, keyPress('l', "l"))
	m = execCmd(t, next, cmd)
	if m.lyric.mode != lyricRoman || m.settings.LyricsMode != "roman" {
		t.Fatalf("第二次 l 后模式 = %v/%q", m.lyric.mode, m.settings.LyricsMode)
	}
	loaded, err := config.LoadSettings(path)
	if err != nil {
		t.Fatalf("重读设置失败：%v", err)
	}
	if loaded.LyricsMode != "roman" {
		t.Fatalf("落盘歌词模式 = %q, want roman", loaded.LyricsMode)
	}
	restarted := openSettings(t, newSizedWithStore(t, 120, 40, WithSettings(path)))
	if restarted.lyric.mode != lyricRoman {
		t.Fatalf("重启后歌词模式 = %v, want 罗马音", restarted.lyric.mode)
	}
	if !strings.Contains(plainContent(restarted.View()), "罗马音") {
		t.Fatalf("设置页未显示罗马音\n%s", plainContent(restarted.View()))
	}
}

func TestLyricModeImmersiveKeyPersists(t *testing.T) {
	store := &staticStore{load: config.DefaultSettings()}
	m := lyricModeTestModel(t, 120, 40, lyricOriginal)
	m.settingsStore = store
	m.immersive = true
	next, cmd := press(t, m, keyPress('l', "l"))
	m = execCmd(t, next, cmd)
	if m.lyric.mode != lyricTranslation || m.settings.LyricsMode != "translation" {
		t.Fatalf("沉浸页 l 后模式 = %v/%q", m.lyric.mode, m.settings.LyricsMode)
	}
	if store.saved == nil || store.saved.LyricsMode != "translation" {
		t.Fatalf("沉浸页切换未持久化：%+v", store.saved)
	}
	window := plainLyricWindow(m, 5, 4*time.Second)
	if !strings.Contains(window, "当前翻译") {
		t.Fatalf("切换应立即可见翻译副行\n%s", window)
	}
}

func TestLyricModeSnapshots(t *testing.T) {
	type shot struct {
		name      string
		mode      lyricMode
		immersive bool
		w, h      int
	}
	shots := []shot{
		{"lyric-translation-immersive-120x40", lyricTranslation, true, 120, 40},
		{"lyric-translation-immersive-60x24", lyricTranslation, true, 60, 24},
		{"lyric-combined-immersive-120x40", lyricCombined, true, 120, 40},
		{"lyric-combined-immersive-60x24", lyricCombined, true, 60, 24},
		{"lyric-translation-right-120x40", lyricTranslation, false, 120, 40},
		{"lyric-translation-right-60x24", lyricTranslation, false, 60, 24},
		{"lyric-combined-right-120x40", lyricCombined, false, 120, 40},
		{"lyric-combined-right-60x24", lyricCombined, false, 60, 24},
	}
	for _, s := range shots {
		m := lyricModeTestModel(t, s.w, s.h, s.mode)
		m.immersive = s.immersive
		if !s.immersive && s.w < rightBreakpoint {
			lyricRightPanelSnapshot(t, s.name, m)
			continue
		}
		queueSnapshot(t, s.name, m)
	}
}

// lyricRightPanelSnapshot 在窄屏（右栏按布局收起）直接快照右栏面板，
// 保证 60x24 下仍能验证歌词单行与模式匹配。
func lyricRightPanelSnapshot(t *testing.T, name string, m Model) {
	t.Helper()
	m.layout.RightVisible = true
	m.layout.RightWidth = rightMinWidth
	got := ansiSGR.ReplaceAllString(strings.Join(m.renderRightLines(24), "\n"), "")
	path := filepath.Join("testdata", "golden", name+".txt")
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
		t.Fatalf("读取快照失败（用 -update 生成）: %v", err)
	}
	want := strings.TrimSuffix(string(wantBytes), "\n")
	if got != want {
		t.Fatalf("快照不一致\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}
