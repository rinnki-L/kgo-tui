package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
)

// Settings 是用户可持久化的偏好。字段变化时保持向后兼容：未知字段忽略，
// 缺失字段取默认值。
type Settings struct {
	Quality         string    `json:"quality"`             // "128" / "320" / "flac"
	Shuffle         bool      `json:"shuffle"`             // 随机播放
	LyricsMode      string    `json:"lyrics_mode"`         // "text" / "translation" / ...
	Theme           string    `json:"theme"`               // "auto" / "dark" / "light"
	ThemePalette    string    `json:"theme_palette"`       // 配色预设，见 ThemePaletteValues；缺省与非法值回落 classic
	ThemePaletteRaw string    `json:"-"`                   // 仅内存诊断：非法配色的原始值，供启动回落提示；不写盘
	ImageProtocol   string    `json:"image_protocol"`      // "auto" / "kitty" / "iterm2" / "sixel" / "half" / "off"
	HTTPConcurrency int       `json:"http_concurrency"`    // HTTP 并发上限
	Equalizer       []float64 `json:"equalizer,omitempty"` // 10 段均衡器增益（dB），空切片=全平
	Gapless         bool      `json:"gapless"`             // 无缝衔接；旧配置缺省时视为开启
	Crossfeed       string    `json:"crossfeed"`           // 交叉馈送 "off"/"light"/"medium"/"strong"；旧配置缺省关闭
}

// ImageProtocolValues 是图片协议的合法持久化取值，顺序与设置页循环顺序一致：
// 自动 → Kitty → iTerm2 → Sixel → 半块 → 关闭。
// 空值与非法值在 Normalize 中一律回落 "auto"。
var ImageProtocolValues = []string{"auto", "kitty", "iterm2", "sixel", "half", "off"}

// ThemePaletteValues 是配色预设的合法持久化取值，顺序与设置页 ←/→ 循环顺序一致：
// 经典 → 冷蓝 → 暖橙 → 森林绿 → 高对比。
// 空值（旧配置）与非法值在 Normalize 中一律回落 "classic"。
// 取值必须与 internal/theme.Palettes 的 ID 一致，由 tui 的测试交叉校验。
var ThemePaletteValues = []string{"classic", "ocean", "amber", "forest", "contrast"}

// ValidThemePalette 报告 v 是否为受支持的配色预设。
func ValidThemePalette(v string) bool {
	for _, p := range ThemePaletteValues {
		if p == v {
			return true
		}
	}
	return false
}

// ValidImageProtocol 报告 v 是否为受支持的图片协议取值。
func ValidImageProtocol(v string) bool {
	for _, p := range ImageProtocolValues {
		if p == v {
			return true
		}
	}
	return false
}

// DefaultSettings 返回所有默认值。
func DefaultSettings() Settings {
	return Settings{
		Quality:         "320",
		Shuffle:         false,
		LyricsMode:      "text",
		Theme:           "auto",
		ThemePalette:    "classic",
		ImageProtocol:   "auto",
		HTTPConcurrency: 4,
		Equalizer:       []float64{}, // 空切片=全平
		Gapless:         true,
		Crossfeed:       "off",
	}
}

// UnmarshalJSON 让旧配置缺少 gapless 字段时默认开启、缺少 crossfeed 时默认关闭，
// 同时保留显式的 gapless=false 与 crossfeed 档位。
func (s *Settings) UnmarshalJSON(data []byte) error {
	type plain Settings
	tmp := plain(*s)
	tmp.Gapless = true
	tmp.Crossfeed = "off"
	if err := json.Unmarshal(data, &tmp); err != nil {
		return err
	}
	*s = Settings(tmp)
	return nil
}

// Normalize 把空值或非法值收敛到默认值，避免调用方各自兜底。
func (s Settings) Normalize() Settings {
	d := DefaultSettings()
	if s.Quality == "" {
		s.Quality = d.Quality
	}
	if s.Theme == "" {
		s.Theme = d.Theme
	}
	// 配色预设：空值（旧配置缺省）与非法值一律回落默认经典。
	// 非法值的原始值留在 ThemePaletteRaw（json:"-"），供 UI 提示一次；
	// 合法值与空值不产生诊断信息。
	if !ValidThemePalette(s.ThemePalette) {
		if s.ThemePalette != "" {
			s.ThemePaletteRaw = s.ThemePalette
		}
		s.ThemePalette = d.ThemePalette
	}
	if s.LyricsMode == "" {
		s.LyricsMode = d.LyricsMode
	}
	// 图片协议：空值（旧配置缺省）与非法值一律回落默认自动。
	if !ValidImageProtocol(s.ImageProtocol) {
		s.ImageProtocol = d.ImageProtocol
	}
	if s.HTTPConcurrency <= 0 {
		s.HTTPConcurrency = d.HTTPConcurrency
	}
	s.Equalizer = normalizeEqualizer(s.Equalizer)
	s.Crossfeed = normalizeCrossfeed(s.Crossfeed)
	return s
}

// normalizeCrossfeed 把交叉馈送档位收敛到四个合法值之一；空值与越界值一律关闭。
func normalizeCrossfeed(v string) string {
	switch v {
	case "off", "light", "medium", "strong":
		return v
	default:
		return "off"
	}
}

// normalizeEqualizer 清洗 10 段均衡器增益：
// 长度不是 10 一律回落全平（空切片）；NaN/Inf 归零；其余夹到 -12..+12 dB。
// 返回值始终是一个新切片，避免与调用方共享底层数组。
func normalizeEqualizer(in []float64) []float64 {
	if len(in) != 10 {
		return []float64{}
	}
	out := make([]float64, 10)
	for i, v := range in {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			continue // out[i] 保持 0
		}
		out[i] = math.Max(-12, math.Min(12, v))
	}
	return out
}

// LoadSettings 读取设置。文件不存在返回默认值；解析失败返回默认值与错误，
// 但不会改动磁盘上的文件。
func LoadSettings(path string) (Settings, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return DefaultSettings(), nil
		}
		return DefaultSettings(), err
	}
	var s Settings
	if err := json.Unmarshal(data, &s); err != nil {
		return DefaultSettings(), fmt.Errorf("解析设置 %s: %w", path, err)
	}
	return s.Normalize(), nil
}

// SaveSettings 原子写入设置，权限 0644。
func SaveSettings(path string, s Settings) error {
	data, err := json.MarshalIndent(s.Normalize(), "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return atomicWrite(path, data, 0o644)
}

// atomicWrite 用「临时文件 + rename」原子替换目标文件。
// 临时文件先 chmod 到目标权限，再 fsync 文件与目录。
func atomicWrite(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		// rename 成功后 Remove 会失败，忽略即可。
		_ = os.Remove(tmpName)
	}()

	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}
