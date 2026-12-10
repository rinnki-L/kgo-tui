package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/config"
	"github.com/rinnki-L/kgo-tui/internal/kugou"
	"github.com/rinnki-L/kgo-tui/internal/theme"
)

// settingsRows 是设置页的固定行数（版本行为只读信息）。
const (
	settingsRows       = 7
	settingsVolumeRow  = 5
	settingsVersionRow = 6
)

// 音质取值与标签，索引与 config.Settings.Quality 字符串一一对应。
var (
	qualityKeys   = [3]string{"128", "320", "flac"}
	qualityLabels = [3]string{"128K", "320K", "FLAC"}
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
	s := m.settings.Normalize()

	switch s.Quality {
	case "128", "320", "flac":
		// 合法
	default:
		s.Quality = "320"
		notes = append(notes, fmt.Sprintf("音质 %q 不可用，已回落到 320K", m.settings.Quality))
	}
	switch s.LyricsMode {
	case "", "text":
		s.LyricsMode = "text"
	default:
		s.LyricsMode = "text"
		notes = append(notes, "歌词模式 "+s.LyricsMode+" 属于 phase 2，已回落到原文")
	}
	switch s.Theme {
	case "dark", "light":
		m.applyThemeMode(themeModeFromSetting(s.Theme))
	case "auto", "":
		s.Theme = themeModeSetting(m.theme.Mode)
	default:
		s.Theme = themeModeSetting(m.theme.Mode)
		notes = append(notes, "主题值不可用，已回落到当前主题")
	}
	switch s.ImageProtocol {
	case "off":
		m.imageProtocol = "关闭"
	case "auto", "":
		s.ImageProtocol = "auto"
		m.imageProtocol = "自动"
	default:
		// 本页只保留自动/关闭；其余历史值按自动处理并告知。
		s.ImageProtocol = "auto"
		m.imageProtocol = "自动"
		notes = append(notes, "图片协议 "+s.ImageProtocol+" 不在本页可选项，已按自动处理")
	}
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

// applyThemeMode 立即把主题反映到当前界面。
func (m *Model) applyThemeMode(mode theme.Mode) {
	m.theme = theme.ForMode(mode)
	m.styles = m.theme.Styles()
}

// settingsQualityIndex 返回当前音质在 128/320/FLAC 中的下标。
func (m Model) settingsQualityIndex() int {
	switch m.settings.Quality {
	case "128":
		return 0
	case "flac":
		return 2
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
		idx := (m.settingsQualityIndex() + delta + 3) % 3
		m.settings.Quality = qualityKeys[idx]
		m.quality = qualityForSetting(m.settings.Quality)
		m.status = "音质：" + qualityLabels[idx] + "（下一次取地址生效）"
	case 1:
		// 翻译/罗马音 phase 2，v1 仅原文；不假装可循环。
		m.settings.LyricsMode = "text"
		m.status = "歌词模式：原文 · 翻译/罗马音属于 phase 2，v1 不提供"
		return nil
	case 2:
		m.settings.Shuffle = !m.settings.Shuffle
		m.syncQueueShuffle()
		m.status = "随机播放：" + onOff(m.settings.Shuffle)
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
	case 4:
		if m.settings.ImageProtocol == "off" {
			m.settings.ImageProtocol = "auto"
			m.imageProtocol = "自动"
		} else {
			m.settings.ImageProtocol = "off"
			m.imageProtocol = "关闭"
		}
		m.status = "图片协议：" + m.imageProtocol + "（下次启动生效）"
	case settingsVolumeRow:
		return m.setVolumePercent(m.volume + delta*volumeStep)
	case settingsVersionRow:
		m.status = "kgo-tui " + Version + " · 检查更新属于 phase 2"
		return nil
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
	return m.persistSettings()
}

// syncQueueShuffle 把设置里的随机开关同步到真实队列；关闭时恢复原序。
func (m *Model) syncQueueShuffle() {
	if m.queue == nil {
		return
	}
	m.queue.SetShuffle(m.settings.Shuffle)
}

// cycleImageProtocolSetting 让全局 p 只写自动/关闭两种偏好并持久化。
func (m *Model) cycleImageProtocolSetting() tea.Cmd {
	if m.settingsSaving {
		return nil
	}
	if m.settings.ImageProtocol == "off" {
		m.settings.ImageProtocol = "auto"
		m.imageProtocol = "自动"
	} else {
		m.settings.ImageProtocol = "off"
		m.imageProtocol = "关闭"
	}
	m.status = "图片协议偏好：" + m.imageProtocol + "（下次启动生效）"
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
		m.settingsNote = "保存失败：" + msg.err.Error()
		m.status = "设置保存失败：" + msg.err.Error() + " · 请检查配置目录权限"
		return nil
	}
	m.settingsNote = ""
	if m.page == PageSettings {
		m.status = "已保存设置 · 图片协议下次启动生效"
	}
	return nil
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
		m.status = "设置读取失败，已用默认值：" + m.settingsLoadErr.Error() + " · ↑/↓ 选项"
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
	lyrics := "原文"
	rows[1] = [3]string{"歌词模式", lyrics, "‹ " + lyrics + " ›（翻译/罗马音 phase 2）"}
	rows[2] = [3]string{"随机播放", onOff(m.settings.Shuffle), "‹ " + onOff(m.settings.Shuffle) + " ›"}
	themeValue := themeLabel(m.settings.Theme)
	rows[3] = [3]string{"主题", themeValue, "‹ " + themeValue + " ›"}
	imageValue := m.imageProtocol
	if imageValue == "" {
		imageValue = "自动"
	}
	rows[4] = [3]string{"图片协议", imageValue, "‹ " + imageValue + " ›（下次启动）"}
	volume := fmt.Sprintf("%d%%", m.volume)
	rows[settingsVolumeRow] = [3]string{"音量", volume, "‹ " + volume + " ›（即时保存）"}
	rows[settingsVersionRow] = [3]string{"版本", Version, "kgo-tui " + Version}
	return rows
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
			lines = append(lines, m.styles.Selection.Render(line))
		} else if i == settingsVersionRow {
			lines = append(lines, m.styles.Muted.Render(line))
		} else {
			lines = append(lines, m.styles.Text.Render(line))
		}
	}
	if innerH > settingsRows+1 {
		lines = append(lines, m.styles.Faint.Render(fit("", innerW)))
	}
	for _, note := range settingsNotes(m) {
		if len(lines) >= innerH {
			break
		}
		lines = append(lines, m.styles.Muted.Render(fit(note, innerW)))
	}
	return lines
}

func settingsNotes(m Model) []string {
	notes := []string{
		"主题、音量与播放偏好即时保存；图片协议下次启动生效",
	}
	if m.settingsNote != "" {
		notes = append(notes, m.settingsNote)
	}
	if m.settingsSaving {
		notes = append(notes, "正在保存…")
	}
	return notes
}
