// Package theme 提供深浅主题 token、Lip Gloss 样式、封面主色提取与明暗适配。
package theme

import (
	"image/color"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
)

// Mode 是主题明暗模式。
type Mode int

const (
	ModeDark Mode = iota
	ModeLight
)

// Theme 是一套主题 token。字段与 docs/ui-ux.md §4 的表格一一对应。
type Theme struct {
	Mode Mode

	Accent       color.Color // 聚焦边框、动态主色回退、关键数字
	Text         color.Color // 正文、歌名、标题
	Muted        color.Color // 副标题、歌手、次要说明
	Faint        color.Color // 非当前歌词、占位、分隔文字
	Border       color.Color // 非聚焦边框、分隔线
	Playing      color.Color // 正在播放的 ♪、播放状态
	Warning      color.Color // 未登录、降级、待确认提示
	Error        color.Color // 错误、失败状态
	Selection    color.Color // 选中行背景
	SelectionDim color.Color // 卡片选中、次要高亮
	Panel        color.Color // 弹窗、输入框、侧栏面板底色
	Input        color.Color // 输入框底色
	InputFocus   color.Color // 输入框聚焦底色
}

// Dark 返回深色主题。
func Dark() Theme {
	return Theme{
		Mode:         ModeDark,
		Accent:       lipgloss.Color("#3BA4FF"),
		Text:         lipgloss.Color("#E6E8EB"),
		Muted:        lipgloss.Color("#8A9099"),
		Faint:        lipgloss.Color("#4A505A"),
		Border:       lipgloss.Color("#3A404A"),
		Playing:      lipgloss.Color("#4ADE80"),
		Warning:      lipgloss.Color("#FBBF24"),
		Error:        lipgloss.Color("#F87171"),
		Selection:    lipgloss.Color("#1E3A5F"),
		SelectionDim: lipgloss.Color("#252A33"),
		Panel:        lipgloss.Color("#16191F"),
		Input:        lipgloss.Color("#22262E"),
		InputFocus:   lipgloss.Color("#2B3240"),
	}
}

// Light 返回浅色主题。
func Light() Theme {
	return Theme{
		Mode:         ModeLight,
		Accent:       lipgloss.Color("#0969DA"),
		Text:         lipgloss.Color("#1F2328"),
		Muted:        lipgloss.Color("#525B66"),
		Faint:        lipgloss.Color("#7A838E"),
		Border:       lipgloss.Color("#AEB7C2"),
		Playing:      lipgloss.Color("#116E33"),
		Warning:      lipgloss.Color("#9A4807"),
		Error:        lipgloss.Color("#CF222E"),
		Selection:    lipgloss.Color("#CCE2FF"),
		SelectionDim: lipgloss.Color("#E6ECF2"),
		Panel:        lipgloss.Color("#F6F8FA"),
		Input:        lipgloss.Color("#EAEFF5"),
		InputFocus:   lipgloss.Color("#DCE8F8"),
	}
}

// ForMode 按明暗模式返回主题。
func ForMode(m Mode) Theme {
	if m == ModeLight {
		return Light()
	}
	return Dark()
}

// ForProfile 把全部 token 降级到给定终端色深（ANSI=16 色、ANSI256=256 色）。
// Bubble Tea 渲染时也会自动降采样；这里显式提供一份，便于测试与独立输出。
func (t Theme) ForProfile(p colorprofile.Profile) Theme {
	conv := func(c color.Color) color.Color { return p.Convert(c) }
	return Theme{
		Mode:         t.Mode,
		Accent:       conv(t.Accent),
		Text:         conv(t.Text),
		Muted:        conv(t.Muted),
		Faint:        conv(t.Faint),
		Border:       conv(t.Border),
		Playing:      conv(t.Playing),
		Warning:      conv(t.Warning),
		Error:        conv(t.Error),
		Selection:    conv(t.Selection),
		SelectionDim: conv(t.SelectionDim),
		Panel:        conv(t.Panel),
		Input:        conv(t.Input),
		InputFocus:   conv(t.InputFocus),
	}
}

// Styles 是一组预构建的 Lip Gloss 样式，避免每帧重新构造。
type Styles struct {
	Border      lipgloss.Style // 非聚焦边框
	FocusBorder lipgloss.Style // 聚焦边框
	Text        lipgloss.Style
	Bold        lipgloss.Style
	Muted       lipgloss.Style
	Faint       lipgloss.Style
	Accent      lipgloss.Style
	AccentBold  lipgloss.Style
	Playing     lipgloss.Style
	Warning     lipgloss.Style
	Error       lipgloss.Style
	Selection   lipgloss.Style // 选中行背景
	Panel       lipgloss.Style // 面板底色
}

// Styles 由主题构建样式集合。
func (t Theme) Styles() Styles {
	base := lipgloss.NewStyle()
	return Styles{
		Border:      base.Foreground(t.Border),
		FocusBorder: base.Foreground(t.Accent),
		Text:        base.Foreground(t.Text),
		Bold:        base.Foreground(t.Text).Bold(true),
		Muted:       base.Foreground(t.Muted),
		Faint:       base.Foreground(t.Faint),
		Accent:      base.Foreground(t.Accent),
		AccentBold:  base.Foreground(t.Accent).Bold(true),
		Playing:     base.Foreground(t.Playing),
		Warning:     base.Foreground(t.Warning),
		Error:       base.Foreground(t.Error),
		Selection:   base.Background(t.Selection).Foreground(t.Text),
		Panel:       base.Background(t.Panel),
	}
}
