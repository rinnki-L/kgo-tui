package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/config"
	"github.com/rinnki-L/kgo-tui/internal/kugou"
	"github.com/rinnki-L/kgo-tui/internal/player"
	"github.com/rinnki-L/kgo-tui/internal/theme"
)

// settingsRows 是设置页的固定行数（版本行为只读信息）。
const (
	settingsRows         = 11
	settingsPaletteRow   = 4
	settingsImageRow     = 5
	settingsVolumeRow    = 6
	settingsVersionRow   = 7
	settingsEqualizerRow = 8
	settingsGaplessRow   = 9
	settingsCrossfeedRow = 10
)

// crossfeedKeys 是交叉馈送档位的持久化取值，顺序与 player.CrossfeedPreset 一致。
// crossfeedLabels 是对应的中文展示文案。
var (
	crossfeedKeys   = [4]string{"off", "light", "medium", "strong"}
	crossfeedLabels = [4]string{"关闭", "轻", "中", "强"}
)

// imageProtocolLabels 是图片协议的中文展示文案，键与 config.ImageProtocolValues 一致。
var imageProtocolLabels = map[string]string{
	"auto":   "自动",
	"kitty":  "Kitty",
	"iterm2": "iTerm2",
	"sixel":  "Sixel",
	"half":   "半块",
	"off":    "关闭",
}

// imageProtocolLabel 把持久化取值映射为中文标签；未知值按自动处理。
func imageProtocolLabel(v string) string {
	if label, ok := imageProtocolLabels[v]; ok {
		return label
	}
	return imageProtocolLabels["auto"]
}

// nextImageProtocol 在 6 个协议间循环，delta 为 ±1；未知起点按自动。
func nextImageProtocol(v string, delta int) string {
	n := len(config.ImageProtocolValues)
	idx := 0
	for i, key := range config.ImageProtocolValues {
		if key == v {
			idx = i
			break
		}
	}
	idx = (idx + delta%n + n) % n
	return config.ImageProtocolValues[idx]
}

// imageProtocolHint 返回某协议的补充说明，用于提示终端支持边界。
// 只有具体协议依赖终端能力；半块是彩色终端的最低保证；关闭则完全不显示。
func imageProtocolHint(v string) string {
	switch v {
	case "kitty", "iterm2", "sixel":
		return "（需终端支持，不支持则不显示图片，可改回自动）"
	case "half":
		return "（半块字符，彩色终端始终可用）"
	case "off":
		return "（不显示任何图片）"
	default:
		return ""
	}
}

// paletteLabel 把持久化取值映射为中文标签；未知值按经典处理。
func paletteLabel(v string) string {
	return theme.PaletteLabel(v)
}

// nextPalette 在配色预设间循环，delta 为 ±1；未知起点按经典。
func nextPalette(v string, delta int) string {
	n := len(config.ThemePaletteValues)
	idx := 0
	for i, key := range config.ThemePaletteValues {
		if key == v {
			idx = i
			break
		}
	}
	idx = (idx + delta%n + n) % n
	return config.ThemePaletteValues[idx]
}

// equalizerFreqLabels 是 10 段 EQ 的频率标签，与 player.EqualizerBands 对齐。
var equalizerFreqLabels = [player.EqualizerBands]string{
	"31", "62", "125", "250", "500", "1k", "2k", "4k", "8k", "16k",
}

// equalizerBarGlyphs 把 -12..+12 dB 映射成 5 档小条形；0 dB 用中点表示。
var equalizerBarGlyphs = [5]string{"▁", "▂", "▄", "▆", "█"}

// equalizerSetter 是播放器的可选窄接口；没有实现的播放器跳过应用并提示。
type equalizerSetter interface {
	SetEqualizer([]float64)
}

// equalizerBands 返回 10 段增益副本；空或长度不符时按全平处理。
func equalizerBands(s config.Settings) []float64 {
	out := make([]float64, player.EqualizerBands)
	if len(s.Equalizer) != player.EqualizerBands {
		return out
	}
	for i := range out {
		g := s.Equalizer[i]
		if g < player.EqualizerMinGain {
			g = player.EqualizerMinGain
		}
		if g > player.EqualizerMaxGain {
			g = player.EqualizerMaxGain
		}
		out[i] = g
	}
	return out
}

// equalizerBar 返回单段增益的小条形；0 dB 显示中点。
func equalizerBar(g float64) string {
	if g == 0 {
		return "·"
	}
	level := int((mathAbs(g)/player.EqualizerMaxGain)*4 + 0.5)
	if level < 1 {
		level = 1
	}
	if level > 4 {
		level = 4
	}
	return equalizerBarGlyphs[level]
}

func mathAbs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

// applyEqualizer 把当前设置应用到播放器；notify 为 true 时把不支持提示写进状态。
func (m *Model) applyEqualizer(notify bool) bool {
	setter, ok := m.playback.(equalizerSetter)
	if !ok || m.playback == nil {
		if notify {
			m.equalizerNote = "当前播放器不支持均衡器，偏好已保存但未生效"
			m.status += " · " + m.equalizerNote
		}
		return false
	}
	m.equalizerNote = ""
	setter.SetEqualizer(equalizerBands(m.settings))
	return true
}

// crossfeedSetter 是播放器的可选窄接口；没有实现的播放器跳过应用并提示。
// 方法签名与 player.Engine.SetCrossfeed 一致，但这里不依赖具体引擎。
type crossfeedSetter interface {
	SetCrossfeed(player.CrossfeedPreset)
}

// crossfeedIndex 把持久化档位映射到 0..3；空值与越界值按关闭处理。
func crossfeedIndex(v string) int {
	for i, key := range crossfeedKeys {
		if v == key {
			return i
		}
	}
	return 0
}

// applyCrossfeed 把当前档位应用到播放器；notify 为 true 时把不支持提示写进状态。
func (m *Model) applyCrossfeed(notify bool) bool {
	setter, ok := m.playback.(crossfeedSetter)
	if !ok || m.playback == nil {
		if notify {
			m.crossfeedNote = "当前播放器不支持交叉馈送，偏好已保存但未生效"
			m.status += " · " + m.crossfeedNote
		}
		return false
	}
	m.crossfeedNote = ""
	setter.SetCrossfeed(player.CrossfeedPreset(crossfeedIndex(m.settings.Crossfeed)))
	return true
}

// adjustEqualizerBand 调当前段 1 dB；delta 只接受 ±1，越界夹到 -12..+12。
func (m *Model) adjustEqualizerBand(delta int) tea.Cmd {
	bands := equalizerBands(m.settings)
	idx := m.eqBand
	if idx < 0 || idx >= len(bands) {
		idx = 0
	}
	next := bands[idx] + float64(delta)
	if next < player.EqualizerMinGain {
		next = player.EqualizerMinGain
	}
	if next > player.EqualizerMaxGain {
		next = player.EqualizerMaxGain
	}
	bands[idx] = next
	return m.setEqualizerBands(bands, fmt.Sprintf("均衡器 %s：%+.0f dB · 即时保存", equalizerFreqLabels[idx], next))
}

// resetEqualizerBand 把当前段复位到 0 dB。
func (m *Model) resetEqualizerBand() tea.Cmd {
	bands := equalizerBands(m.settings)
	idx := m.eqBand
	if idx < 0 || idx >= len(bands) {
		idx = 0
	}
	bands[idx] = 0
	return m.setEqualizerBands(bands, "均衡器 "+equalizerFreqLabels[idx]+"：已复位 0 dB")
}

// flattenEqualizer 一次把所有段归零（全平旁路）。
func (m *Model) flattenEqualizer() tea.Cmd {
	return m.setEqualizerBands(make([]float64, player.EqualizerBands), "均衡器：已全平（旁路）")
}

func (m *Model) setEqualizerBands(bands []float64, status string) tea.Cmd {
	m.settings.Equalizer = append([]float64(nil), bands...)
	m.applyEqualizer(true)
	m.status = status
	if m.settingsSaving {
		m.settingsDirty = true
		return nil
	}
	return m.persistSettings()
}

// moveEqualizerBand 在 10 段之间左右移动光标；到头后循环。
func (m *Model) moveEqualizerBand(delta int) {
	n := player.EqualizerBands
	m.eqBand = (m.eqBand + delta + n) % n
	m.status = fmt.Sprintf("均衡器：%s Hz · %+.0f dB · 0/m 复位 · x 全平",
		equalizerFreqLabels[m.eqBand], equalizerBands(m.settings)[m.eqBand])
}

// 音质取值与标签，索引与 config.Settings.Quality 字符串一一对应。
// "high" 是概念版 Hi-Res（取链 quality=high），与标准版概念不通用。
var (
	qualityKeys   = [4]string{"128", "320", "flac", "high"}
	qualityLabels = [4]string{"128K", "320K", "FLAC", "Hi-Res"}
)

type settingsSavedMsg struct {
	settings config.Settings
	err      error
}

func settingsSaveCmd(store SettingsStore, s config.Settings) tea.Cmd {
	return func() tea.Msg {
		if store == nil {
			return settingsSavedMsg{settings: s}
		}
		return settingsSavedMsg{settings: s, err: store.Save(s)}
	}
}

// applySettings 把加载到的偏好收敛到 UI 可用值；不可用值回落并记录提示。
func (m *Model) applySettings() {
	var notes []string
	rawProtocol := m.settings.ImageProtocol
	rawPalette := m.settings.ThemePalette
	paletteFallback := m.settings.ThemePaletteRaw
	s := m.settings.Normalize()

	switch s.Quality {
	case "128", "320", "flac", "high":
		// 合法
	default:
		s.Quality = "320"
		notes = append(notes, fmt.Sprintf("音质 %q 不可用，已回落到 320K", m.settings.Quality))
	}
	switch s.LyricsMode {
	case "text", "translation", "roman", "combined":
		// 四种歌词模式均可用。
		m.lyric.mode = lyricModeFromSetting(s.LyricsMode)
	default:
		if s.LyricsMode != "" {
			notes = append(notes, "歌词模式 "+s.LyricsMode+" 不可用，已回落到原文")
		}
		s.LyricsMode = "text"
		m.lyric.mode = lyricOriginal
	}
	mode := m.theme.Mode
	switch s.Theme {
	case "dark":
		mode = theme.ModeDark
	case "light":
		mode = theme.ModeLight
	case "auto", "":
		s.Theme = themeModeSetting(m.theme.Mode)
	default:
		s.Theme = themeModeSetting(m.theme.Mode)
		notes = append(notes, "主题值不可用，已回落到当前主题")
	}
	// 明暗模式与配色预设组合生效；切换配色不改变明暗模式。
	m.applyTheme(mode, s.ThemePalette)
	// Normalize 已把非法值与空值收敛到 auto；这里再补一条针对非法值的回落提示。
	if rawProtocol != "" && !config.ValidImageProtocol(rawProtocol) {
		notes = append(notes, "图片协议 "+rawProtocol+" 不可用，已按自动处理")
	}
	// 旧配置缺少 theme_palette（空值）静默采用经典；只有显式非法值才提示。
	// 直接从 store 读到的原始非法值、以及 config.Normalize 留在 ThemePaletteRaw
	// 的诊断值都算数；提示一次后清掉内存诊断，避免每次重载重复刷屏。
	if rawPalette != "" && !config.ValidThemePalette(rawPalette) {
		notes = append(notes, "配色 "+rawPalette+" 不可用，已回落到经典")
	} else if paletteFallback != "" {
		notes = append(notes, "配色 "+paletteFallback+" 不可用，已回落到经典")
	}
	s.ThemePaletteRaw = ""
	m.imageProtocol = imageProtocolLabel(s.ImageProtocol)
	m.settings = s
	m.quality = qualityForSetting(s.Quality)
	m.syncQueueShuffle()
	if len(notes) > 0 {
		m.settingsNote = strings.Join(notes, "；")
	}
}

func qualityForSetting(v string) kugou.Quality {
	switch v {
	case "128":
		return kugou.Quality128
	case "flac":
		return kugou.QualityFLAC
	case "high":
		return kugou.QualityHiRes
	default:
		return kugou.Quality320
	}
}

func settingForQuality(q kugou.Quality) string {
	switch q {
	case kugou.Quality128:
		return "128"
	case kugou.QualityFLAC:
		return "flac"
	case kugou.QualityHiRes:
		return "high"
	default:
		return "320"
	}
}

func qualityLabel(q kugou.Quality) string {
	switch q {
	case kugou.Quality128:
		return "128K"
	case kugou.QualityFLAC:
		return "FLAC"
	case kugou.QualityHiRes:
		return "Hi-Res"
	default:
		return "320K"
	}
}

func themeModeFromSetting(v string) theme.Mode {
	if v == "light" {
		return theme.ModeLight
	}
	return theme.ModeDark
}

func themeModeSetting(mode theme.Mode) string {
	if mode == theme.ModeLight {
		return "light"
	}
	return "dark"
}

// applyTheme 立即把「明暗模式 + 配色预设」反映到当前界面。
func (m *Model) applyTheme(mode theme.Mode, palette string) {
	m.theme = theme.PaletteFor(palette, mode)
	m.styles = m.theme.Styles()
	m.ui = newRenderKit(m.theme, m.styles)
}

// applyThemeMode 在当前配色预设下切换明暗模式。
func (m *Model) applyThemeMode(mode theme.Mode) {
	m.applyTheme(mode, m.settings.ThemePalette)
}

// settingsQualityIndex 返回当前音质在 128/320/FLAC/Hi-Res 中的下标。
func (m Model) settingsQualityIndex() int {
	switch m.settings.Quality {
	case "128":
		return 0
	case "flac":
		return 2
	case "high":
		return 3
	default:
		return 1
	}
}

// adjustSettings 调整当前行的值。delta 为 -1/+1；布尔项一律切换。
func (m *Model) adjustSettings(delta int) tea.Cmd {
	if m.settingsSaving {
		return nil
	}
	switch m.settingsCursor {
	case 0:
		idx := (m.settingsQualityIndex() + delta + len(qualityKeys)) % len(qualityKeys)
		m.settings.Quality = qualityKeys[idx]
		m.quality = qualityForSetting(m.settings.Quality)
		// 队列的取链函数捕获的是旧音质；重新接线后下一首取链用新档。
		m.prepareQueue()
		m.status = "音质：" + qualityLabels[idx] + "（下一次取地址生效）"
	case 1:
		mode := nextLyricMode(m.lyric.mode, delta)
		return m.setLyricMode(mode)
	case 2:
		m.settings.Shuffle = !m.settings.Shuffle
		m.syncQueueShuffle()
		m.status = "随机播放：" + onOff(m.settings.Shuffle)
		m.publishDesktop()
	case 3:
		mode := theme.ModeDark
		if themeModeFromSetting(m.settings.Theme) == theme.ModeDark {
			mode = theme.ModeLight
		}
		m.settings.Theme = themeModeSetting(mode)
		m.applyThemeMode(mode)
		m.status = "主题：" + themeLabel(m.settings.Theme) + "（已立即生效）"
		// 换色后清屏，避免旧配色残留在终端。
		if save := m.persistSettings(); save != nil {
			return tea.Batch(save, tea.ClearScreen)
		}
		return tea.ClearScreen
	case settingsPaletteRow:
		// 只换配色预设，沿用当前明暗模式；不重置设置里的主题行。
		m.settings.ThemePalette = nextPalette(m.settings.ThemePalette, delta)
		m.applyTheme(m.theme.Mode, m.settings.ThemePalette)
		m.status = "配色：" + paletteLabel(m.settings.ThemePalette) + "（已立即生效）"
		// 换色后清屏，避免旧配色残留在终端。
		if save := m.persistSettings(); save != nil {
			return tea.Batch(save, tea.ClearScreen)
		}
		return tea.ClearScreen
	case settingsImageRow:
		m.settings.ImageProtocol = nextImageProtocol(m.settings.ImageProtocol, delta)
		m.imageProtocol = imageProtocolLabel(m.settings.ImageProtocol)
		m.status = "图片协议：" + m.imageProtocol + imageProtocolHint(m.settings.ImageProtocol) + "（下次启动生效）"
	case settingsVolumeRow:
		return m.setVolumePercent(m.volume + delta*volumeStep)
	case settingsVersionRow:
		m.status = "kgo-tui " + Version + " · 检查更新属于 phase 2"
		return nil
	case settingsEqualizerRow:
		m.status = "均衡器 · ←/→ 选段 · +/- 调 1 dB · 0/m 复位当前段 · x 全平"
		return nil
	case settingsGaplessRow:
		m.settings.Gapless = !m.settings.Gapless
		if m.applyGapless() {
			m.status = "无缝衔接：" + onOff(m.settings.Gapless) + "（已立即生效）"
			if !m.settings.Gapless {
				m.status += " · 下一首起按常规切歌"
			}
		} else {
			m.status = "无缝衔接：" + onOff(m.settings.Gapless) + " · 当前播放器不支持，偏好已保存但未生效"
		}
	case settingsCrossfeedRow:
		idx := (crossfeedIndex(m.settings.Crossfeed) + delta + len(crossfeedKeys)) % len(crossfeedKeys)
		m.settings.Crossfeed = crossfeedKeys[idx]
		m.status = "交叉馈送：" + crossfeedLabels[idx]
		if m.applyCrossfeed(true) {
			m.status += "（已立即生效）"
		}
	default:
		return nil
	}
	return m.persistSettings()
}

// toggleShuffleShortcut 让全局 s 与设置页保持同一份偏好。
func (m *Model) toggleShuffleShortcut() tea.Cmd {
	if m.settingsSaving {
		return nil
	}
	m.settings.Shuffle = !m.settings.Shuffle
	m.syncQueueShuffle()
	m.status = "随机播放：" + onOff(m.settings.Shuffle)
	m.publishDesktop()
	return m.persistSettings()
}

// syncQueueShuffle 把设置里的随机开关同步到真实队列；关闭时恢复原序。
func (m *Model) syncQueueShuffle() {
	if m.queue == nil {
		return
	}
	m.queue.SetShuffle(m.settings.Shuffle)
}

// cycleImageProtocolSetting 让全局 p 在六种图片协议间循环（自动/Kitty/iTerm2/Sixel/半块/关闭）并持久化。
func (m *Model) cycleImageProtocolSetting() tea.Cmd {
	if m.settingsSaving {
		return nil
	}
	m.settings.ImageProtocol = nextImageProtocol(m.settings.ImageProtocol, 1)
	m.imageProtocol = imageProtocolLabel(m.settings.ImageProtocol)
	m.status = "图片协议偏好：" + m.imageProtocol + imageProtocolHint(m.settings.ImageProtocol) + "（下次启动生效）"
	return m.persistSettings()
}

func (m *Model) persistSettings() tea.Cmd {
	if m.settingsStore == nil {
		m.status += " · 配置存储未接入，本次修改仅在运行时生效"
		return nil
	}
	s := m.settings.Normalize()
	m.settingsSaving = true
	return settingsSaveCmd(m.settingsStore, s)
}

func (m *Model) onSettingsSavedMsg(msg settingsSavedMsg) tea.Cmd {
	m.settingsSaving = false
	if msg.err != nil {
		m.settingsDirty = false
		// 原始错误可能含路径/系统文案，只进脱敏日志，不上屏。
		m.logErrorf("设置保存失败: %v", msg.err)
		m.settingsNote = "设置保存失败 · 请检查配置目录权限后重试"
		m.status = m.settingsNote
		return nil
	}
	m.settingsNote = ""
	// 保存期间又调了均衡器：用最新值补一次，避免最后一次改动丢盘。
	if m.settingsDirty {
		m.settingsDirty = false
		return m.persistSettings()
	}
	if m.page == PageSettings {
		switch {
		case m.equalizerNote != "":
			m.status = m.equalizerNote
		case m.crossfeedNote != "":
			m.status = m.crossfeedNote
		default:
			m.status = "已保存设置 · 图片协议下次启动生效"
		}
	}
	return nil
}

func (m *Model) logErrorf(format string, args ...any) {
	if m.logError == nil {
		return
	}
	m.logError(format, args...)
}

func onOff(v bool) string {
	if v {
		return "开"
	}
	return "关"
}

func themeLabel(v string) string {
	if v == "light" {
		return "浅色"
	}
	return "深色"
}

// settingsEnterStatus 是进入设置页时的状态文案。
func (m *Model) settingsEnterStatus() {
	if m.settingsLoadErr != nil {
		// 原始错误可能含路径/系统文案，只进脱敏日志，不上屏。
		m.status = "设置读取失败，已用默认值 · 请检查配置目录权限后重试 · ↑/↓ 选项"
		return
	}
	if m.settingsNote != "" {
		m.status = m.settingsNote + " · ↑/↓ 选项 · ←/→ 调整"
		return
	}
	m.status = "设置 · ↑/↓ 选项 · ←/→ 调整 · Enter 切换 · 即时保存"
}

// settingsRowValues 返回每行展示的 (标签, 值, 是否可调)。
func (m Model) settingsRowValues() [settingsRows][3]string {
	var rows [settingsRows][3]string
	rows[0] = [3]string{"音质", qualityLabel(m.quality), "‹ " + qualityLabel(m.quality) + " ›"}
	lyrics := lyricModeLabel(m.lyric.mode)
	rows[1] = [3]string{"歌词模式", lyrics, "‹ " + lyrics + " ›"}
	rows[2] = [3]string{"随机播放", onOff(m.settings.Shuffle), "‹ " + onOff(m.settings.Shuffle) + " ›"}
	themeValue := themeLabel(m.settings.Theme)
	rows[3] = [3]string{"主题", themeValue, "‹ " + themeValue + " ›"}
	paletteValue := paletteLabel(m.settings.ThemePalette)
	rows[settingsPaletteRow] = [3]string{"配色", paletteValue, "‹ " + paletteValue + " ›"}
	imageValue := imageProtocolLabel(m.settings.ImageProtocol)
	rows[settingsImageRow] = [3]string{"图片协议", imageValue, "‹ " + imageValue + " ›（下次启动）"}
	volume := fmt.Sprintf("%d%%", m.volume)
	rows[settingsVolumeRow] = [3]string{"音量", volume, "‹ " + volume + " ›（即时保存）"}
	rows[settingsVersionRow] = [3]string{"版本", Version, "kgo-tui " + Version}
	eq := m.equalizerRowDisplay()
	rows[settingsEqualizerRow] = [3]string{"均衡器", eq, eq}
	gapless := onOff(m.settings.Gapless)
	rows[settingsGaplessRow] = [3]string{"无缝衔接", gapless, "‹ " + gapless + " ›"}
	crossfeed := crossfeedLabels[crossfeedIndex(m.settings.Crossfeed)]
	rows[settingsCrossfeedRow] = [3]string{"交叉馈送", crossfeed, "‹ " + crossfeed + " ›"}
	return rows
}

// equalizerRowDisplay 用 10 段小条形展示增益；当前段用方括号标出。
// 宽屏附带频率，窄屏只画条形，详细频率放在状态栏与提示里。
func (m Model) equalizerRowDisplay() string {
	bands := equalizerBands(m.settings)
	idx := m.eqBand
	if idx < 0 || idx >= len(bands) {
		idx = 0
	}
	wide := m.layout.ContentWidth >= 70
	parts := make([]string, len(bands))
	for i, g := range bands {
		token := equalizerBar(g)
		if wide {
			token = equalizerFreqLabels[i] + token
		}
		if i == idx {
			token = "[" + token + "]"
		}
		parts[i] = token
	}
	return strings.Join(parts, " ")
}

// ---- 渲染 ----

func (m Model) settingsLines(innerW, innerH int) []string {
	rows := m.settingsRowValues()
	lines := make([]string, 0, innerH)
	for i := 0; i < settingsRows && len(lines) < innerH; i++ {
		marker := "  "
		if i == m.settingsCursor {
			marker = "▸ "
		}
		label := fit(rows[i][0], 10)
		valueW := max(1, innerW-13)
		line := marker + label + " " + fit(rows[i][2], valueW)
		line = fit(line, innerW)
		if i == m.settingsCursor {
			lines = append(lines, m.ui.Selection(line))
		} else if i == settingsVersionRow {
			lines = append(lines, m.ui.Muted(line))
		} else {
			lines = append(lines, m.ui.Text(line))
		}
	}
	if innerH > settingsRows+1 {
		lines = append(lines, m.ui.Faint(fit("", innerW)))
	}
	for _, note := range settingsNotes(m) {
		if len(lines) >= innerH {
			break
		}
		lines = append(lines, m.ui.Muted(fit(note, innerW)))
	}
	return lines
}

func settingsNotes(m Model) []string {
	notes := []string{
		"主题、音量与播放偏好即时保存；图片协议下次启动生效",
	}
	if m.settingsCursor == 1 {
		notes = append(notes, "歌词模式：原文/翻译/罗马音/组合循环，即时生效")
	}
	if m.settingsCursor == settingsPaletteRow {
		notes = append(notes, "配色：←/→ 在 经典/冷蓝/暖橙/森林绿/高对比 间循环，与明暗模式组合即时生效")
	}
	if m.settingsCursor == settingsImageRow {
		notes = append(notes, "图片协议：自动/Kitty/iTerm2/Sixel/半块/关闭循环；具体协议需终端支持，半块彩色终端始终可用")
	}
	if m.settingsCursor == settingsEqualizerRow {
		notes = append(notes, "均衡器：←/→ 选段 · +/- 1 dB（-12..+12）· 0/m 复位 · x 全平")
	}
	if m.settingsCursor == settingsGaplessRow {
		notes = append(notes, "无缝衔接：开场自动预载下一首；关闭后曲目边界按常规切歌")
	}
	if m.settingsCursor == settingsCrossfeedRow {
		notes = append(notes, "交叉馈送：←/→ 在 关闭/轻/中/强 间循环，收敛低频声像")
	}
	if m.equalizerNote != "" {
		notes = append(notes, m.equalizerNote)
	}
	if m.crossfeedNote != "" {
		notes = append(notes, m.crossfeedNote)
	}
	if m.settingsNote != "" {
		notes = append(notes, m.settingsNote)
	}
	if m.settingsSaving {
		notes = append(notes, "正在保存…")
	}
	return notes
}
