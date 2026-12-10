package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/config"
	"github.com/rinnki-L/kgo-tui/internal/player"
)

// eqFake 是带可选 SetEqualizer 的假播放器，记录最后一次应用的增益。
type eqFake struct {
	*player.Fake
	bands []float64
	calls int
}

func (f *eqFake) SetEqualizer(bands []float64) {
	f.bands = append([]float64(nil), bands...)
	f.calls++
}

func openEqualizer(t *testing.T, w, h int, store SettingsStore, pb player.Playback) Model {
	t.Helper()
	m := New(pb, WithAPI(newWaveAPI(1, 1)), WithSettingsStore(store))
	next, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	m = next.(Model)
	next, _ = press(t, m, keyPress('7', "7"))
	return next.(Model)
}

func TestEqualizerAdjustPersistsAndApplies(t *testing.T) {
	store := &staticStore{load: config.DefaultSettings()}
	pb := &eqFake{Fake: player.NewFake()}
	m := openEqualizer(t, 120, 40, store, pb)
	if m.settingsCursor != 0 {
		t.Fatalf("初始设置光标 = %d", m.settingsCursor)
	}
	m = settingsCursorTo(t, m, settingsEqualizerRow)

	// ←/→ 选段：从 0 移到第 3 段（250Hz）。
	next, cmd := press(t, m, keyPress(tea.KeyRight, ""))
	m = next
	if cmd != nil {
		t.Fatal("选段不应触发保存")
	}
	m, _ = press(t, m, keyPress(tea.KeyRight, ""))
	m, _ = press(t, m, keyPress(tea.KeyRight, ""))
	if m.eqBand != 3 {
		t.Fatalf("选中段 = %d, want 3", m.eqBand)
	}

	// +/- 各 1 dB。
	next, cmd = press(t, m, keyPress('+', "+"))
	m = execCmd(t, next, cmd)
	if got := equalizerBands(m.settings)[3]; got != 1 {
		t.Fatalf("+ 后增益 = %v, want 1", got)
	}
	next, cmd = press(t, m, keyPress('-', "-"))
	m = execCmd(t, next, cmd)
	if got := equalizerBands(m.settings)[3]; got != 0 {
		t.Fatalf("- 后增益 = %v, want 0", got)
	}
	// 再 +4 dB，检查落盘与播放器应用。
	for i := 0; i < 4; i++ {
		next, cmd = press(t, m, keyPress('+', "+"))
		m = execCmd(t, next, cmd)
	}
	if got := equalizerBands(m.settings)[3]; got != 4 {
		t.Fatalf("增益 = %v, want 4", got)
	}
	if pb.calls == 0 || len(pb.bands) != player.EqualizerBands || pb.bands[3] != 4 {
		t.Fatalf("播放器未收到均衡器：calls=%d bands=%v", pb.calls, pb.bands)
	}
	if store.saved == nil || len(store.saved.Equalizer) != player.EqualizerBands || store.saved.Equalizer[3] != 4 {
		t.Fatalf("设置未即时保存：%+v", store.saved)
	}
	frame := plainContent(m.View())
	if !strings.Contains(frame, "均衡器") || !strings.Contains(frame, "[▂]") {
		t.Fatalf("设置页未显示当前段条形\n%s", frame)
	}
}

func TestEqualizerClampResetAndFlatten(t *testing.T) {
	store := &staticStore{load: config.DefaultSettings()}
	pb := &eqFake{Fake: player.NewFake()}
	m := openEqualizer(t, 120, 40, store, pb)
	m = settingsCursorTo(t, m, settingsEqualizerRow)

	for i := 0; i < 20; i++ {
		next, cmd := press(t, m, keyPress('+', "+"))
		m = execCmd(t, next, cmd)
	}
	if got := equalizerBands(m.settings)[0]; got != player.EqualizerMaxGain {
		t.Fatalf("上限 = %v, want %v", got, player.EqualizerMaxGain)
	}
	for i := 0; i < 30; i++ {
		next, cmd := press(t, m, keyPress('-', "-"))
		m = execCmd(t, next, cmd)
	}
	if got := equalizerBands(m.settings)[0]; got != player.EqualizerMinGain {
		t.Fatalf("下限 = %v, want %v", got, player.EqualizerMinGain)
	}

	// 0 与 m 都只复位当前段。
	next, cmd := press(t, m, keyPress('0', "0"))
	m = execCmd(t, next, cmd)
	if got := equalizerBands(m.settings)[0]; got != 0 {
		t.Fatalf("0 复位后 = %v, want 0", got)
	}
	m, _ = press(t, m, keyPress(tea.KeyRight, ""))
	next, cmd = press(t, m, keyPress('+', "+"))
	m = execCmd(t, next, cmd)
	next, cmd = press(t, m, keyPress('m', "m"))
	m = execCmd(t, next, cmd)
	if got := equalizerBands(m.settings)[1]; got != 0 {
		t.Fatalf("m 复位后 = %v, want 0", got)
	}

	// x 全平，且应用全 0。
	for _, idx := range []int{0, 2, 5} {
		m.eqBand = idx
		next, cmd = press(t, m, keyPress('+', "+"))
		m = execCmd(t, next, cmd)
	}
	next, cmd = press(t, m, keyPress('x', "x"))
	m = execCmd(t, next, cmd)
	for i, g := range equalizerBands(m.settings) {
		if g != 0 {
			t.Fatalf("x 全平后第 %d 段 = %v", i, g)
		}
	}
	for i, g := range pb.bands {
		if g != 0 {
			t.Fatalf("播放器第 %d 段未全平 = %v", i, g)
		}
	}
}

func TestEqualizerUnsupportedPlayerWarns(t *testing.T) {
	store := &staticStore{load: config.DefaultSettings()}
	m := openEqualizer(t, 120, 40, store, player.NewFake())
	m = settingsCursorTo(t, m, settingsEqualizerRow)
	next, cmd := press(t, m, keyPress('+', "+"))
	m = execCmd(t, next, cmd)
	if !strings.Contains(m.status, "不支持均衡器") {
		t.Fatalf("无 SetEqualizer 的播放器应提示：%q", m.status)
	}
}

func TestEqualizerSnapshots(t *testing.T) {
	settings := config.DefaultSettings()
	settings.Equalizer = []float64{6, 3, 0, -6, -12, 0, 4, 8, 0, 12}
	store := &staticStore{load: settings}
	m := openEqualizer(t, 120, 40, store, &eqFake{Fake: player.NewFake()})
	m = settingsCursorTo(t, m, settingsEqualizerRow)
	assertFullFrame(t, m, 120, 40)
	goldenView(t, "equalizer-120x40", m)

	compact := openEqualizer(t, 60, 24, store, &eqFake{Fake: player.NewFake()})
	compact = settingsCursorTo(t, compact, settingsEqualizerRow)
	assertFullFrame(t, compact, 60, 24)
	goldenView(t, "equalizer-60x24", compact)
}
