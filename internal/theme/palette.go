package theme

import (
	"image/color"

	"charm.land/lipgloss/v2"
)

// hex 是配色表里的颜色简写。
func hex(s string) color.Color { return lipgloss.Color(s) }

// DefaultPalette 是缺省配色预设；旧配置缺少 theme_palette 字段时回落到它。
const DefaultPalette = "classic"

// Palette 是一套配色预设，包含同一性格下的深色与浅色两版。
// 明暗模式（自动/深/浅）与配色预设彼此独立：设置页的主题行切换 Mode，
// 配色行切换 Palette，两者组合后由 PaletteFor 取色。
type Palette struct {
	ID    string // 持久化取值，与 config.ThemePaletteValues 一致
	Label string // 设置页展示的中文名
	Dark  Theme
	Light Theme
}

// Palettes 是全部配色预设，顺序即设置页 ←/→ 循环顺序。
//
// 对比度依据（WCAG 2.x，正文/强调色 vs 终端背景估计，深色按 #000、浅色按 #FFF）：
//
//	经典 classic
//	  深色 Text 17.11 / Muted 6.53 / Accent 7.94 / Playing 12.05 / Warning 12.58 / Error 7.59
//	  浅色 Text 15.80 / Muted 6.89 / Accent 5.19 / Playing 6.36 / Warning 6.36 / Error 5.36
//	冷蓝 ocean
//	  深色 Text 17.71 / Muted 8.19 / Accent 9.09 / Playing 11.81 / Warning 12.70 / Error 8.37
//	  浅色 Text 16.49 / Muted 7.32 / Accent 7.59 / Playing 6.13 / Warning 6.51 / Error 5.59
//	暖橙 amber
//	  深色 Text 17.57 / Muted 7.83 / Accent 11.65 / Playing 12.06 / Warning 14.56 / Error 8.65
//	  浅色 Text 16.87 / Muted 7.56 / Accent 6.06 / Playing 5.08 / Warning 6.85 / Error 5.85
//	森林绿 forest
//	  深色 Text 17.87 / Muted 8.06 / Accent 11.52 / Playing 13.51 / Warning 12.63 / Error 9.20
//	  浅色 Text 16.29 / Muted 6.85 / Accent 6.30 / Playing 6.65 / Warning 6.85 / Error 5.70
//	高对比 contrast
//	  深色 Text 21.00 / Muted 13.10 / Accent 11.65 / Playing 16.24 / Warning 15.27 / Error 7.57
//	  浅色 Text 21.00 / Muted 11.34 / Accent 8.23 / Playing 8.20 / Warning 8.65 / Error 8.17
//
// 以上均 ≥4.5:1。选中行继续以 Text 叠在 Selection 背景上，全部预设的
// Text/Selection 对比度均 ≥8.6:1；低色深终端仍保留行首 ▸，不单靠底色区分选中。
var Palettes = []Palette{
	{ID: "classic", Label: "经典", Dark: Dark(), Light: Light()},
	{
		ID:    "ocean",
		Label: "冷蓝",
		Dark: Theme{
			Mode:         ModeDark,
			Accent:       hex("#5AB0FF"),
			Text:         hex("#E8ECF2"),
			Muted:        hex("#96A3B4"),
			Faint:        hex("#55606E"),
			Border:       hex("#37414F"),
			Playing:      hex("#5AD6C0"),
			Warning:      hex("#F5C24C"),
			Error:        hex("#FF7A85"),
			Selection:    hex("#173A55"),
			SelectionDim: hex("#202A36"),
			Panel:        hex("#121A22"),
			Input:        hex("#1B2733"),
			InputFocus:   hex("#223749"),
		},
		Light: Theme{
			Mode:         ModeLight,
			Accent:       hex("#0550AE"),
			Text:         hex("#15202B"),
			Muted:        hex("#46586B"),
			Faint:        hex("#7C8A99"),
			Border:       hex("#A8B6C4"),
			Playing:      hex("#0F6E62"),
			Warning:      hex("#8A5000"),
			Error:        hex("#C42B3A"),
			Selection:    hex("#C3DFFF"),
			SelectionDim: hex("#DDE8F2"),
			Panel:        hex("#F3F7FB"),
			Input:        hex("#E5EEF7"),
			InputFocus:   hex("#D3E4F7"),
		},
	},
	{
		ID:    "amber",
		Label: "暖橙",
		Dark: Theme{
			Mode:         ModeDark,
			Accent:       hex("#FFB066"),
			Text:         hex("#F0EAE2"),
			Muted:        hex("#A99C8E"),
			Faint:        hex("#66594C"),
			Border:       hex("#4A4038"),
			Playing:      hex("#7BD88F"),
			Warning:      hex("#FFD166"),
			Error:        hex("#FF8080"),
			Selection:    hex("#4A3320"),
			SelectionDim: hex("#33291F"),
			Panel:        hex("#1B1713"),
			Input:        hex("#28211A"),
			InputFocus:   hex("#3A2E22"),
		},
		Light: Theme{
			Mode:         ModeLight,
			Accent:       hex("#9A4E00"),
			Text:         hex("#221C15"),
			Muted:        hex("#5F5245"),
			Faint:        hex("#8A7B6C"),
			Border:       hex("#C0B0A0"),
			Playing:      hex("#1A7F37"),
			Warning:      hex("#7A5300"),
			Error:        hex("#C02929"),
			Selection:    hex("#FFE0B8"),
			SelectionDim: hex("#F3E7D9"),
			Panel:        hex("#FAF6F0"),
			Input:        hex("#F2E9DD"),
			InputFocus:   hex("#F7DFBF"),
		},
	},
	{
		ID:    "forest",
		Label: "森林绿",
		Dark: Theme{
			Mode:         ModeDark,
			Accent:       hex("#63D68B"),
			Text:         hex("#E6EFE7"),
			Muted:        hex("#8FA695"),
			Faint:        hex("#4F6254"),
			Border:       hex("#35463A"),
			Playing:      hex("#8FE388"),
			Warning:      hex("#E7C65B"),
			Error:        hex("#FF8A80"),
			Selection:    hex("#1B3D2A"),
			SelectionDim: hex("#233029"),
			Panel:        hex("#111A14"),
			Input:        hex("#1C2A20"),
			InputFocus:   hex("#273B2D"),
		},
		Light: Theme{
			Mode:         ModeLight,
			Accent:       hex("#1A6E3A"),
			Text:         hex("#16231A"),
			Muted:        hex("#486050"),
			Faint:        hex("#76907C"),
			Border:       hex("#A5B8AB"),
			Playing:      hex("#0F6B2C"),
			Warning:      hex("#7A5300"),
			Error:        hex("#BF2F3A"),
			Selection:    hex("#CDEBD6"),
			SelectionDim: hex("#E1EFE4"),
			Panel:        hex("#F3F8F4"),
			Input:        hex("#E5F0E8"),
			InputFocus:   hex("#D2E9DA"),
		},
	},
	{
		ID:    "contrast",
		Label: "高对比",
		Dark: Theme{
			Mode:         ModeDark,
			Accent:       hex("#66CCFF"),
			Text:         hex("#FFFFFF"),
			Muted:        hex("#C6CDD6"),
			Faint:        hex("#8A939E"),
			Border:       hex("#6E7781"),
			Playing:      hex("#5DFF9A"),
			Warning:      hex("#FFD866"),
			Error:        hex("#FF6B6B"),
			Selection:    hex("#1F4E79"),
			SelectionDim: hex("#2B3642"),
			Panel:        hex("#0B0E12"),
			Input:        hex("#1A212A"),
			InputFocus:   hex("#26384C"),
		},
		Light: Theme{
			Mode:         ModeLight,
			Accent:       hex("#0047B3"),
			Text:         hex("#000000"),
			Muted:        hex("#333B45"),
			Faint:        hex("#5C6672"),
			Border:       hex("#767F8B"),
			Playing:      hex("#005C28"),
			Warning:      hex("#6B4300"),
			Error:        hex("#A30016"),
			Selection:    hex("#BBD9FF"),
			SelectionDim: hex("#DFE6EE"),
			Panel:        hex("#F4F6F8"),
			Input:        hex("#E4EAF1"),
			InputFocus:   hex("#CCE0FA"),
		},
	},
}

// ValidPalette 报告 id 是否为受支持的配色预设。
func ValidPalette(id string) bool {
	for _, p := range Palettes {
		if p.ID == id {
			return true
		}
	}
	return false
}

// PaletteLabel 返回配色预设的中文名；未知值按默认经典处理。
func PaletteLabel(id string) string {
	for _, p := range Palettes {
		if p.ID == id {
			return p.Label
		}
	}
	return Palettes[0].Label
}

// PaletteFor 按配色预设与明暗模式取主题；未知预设回落到经典。
func PaletteFor(id string, mode Mode) Theme {
	for _, p := range Palettes {
		if p.ID == id {
			if mode == ModeLight {
				return p.Light
			}
			return p.Dark
		}
	}
	if mode == ModeLight {
		return Light()
	}
	return Dark()
}
