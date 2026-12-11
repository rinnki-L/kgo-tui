package config

import (
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestEqualizerDefaultFlat(t *testing.T) {
	if got := DefaultSettings().Equalizer; len(got) != 0 {
		t.Fatalf("默认均衡器应为空切片（全平），got %v", got)
	}

	// 文件不存在时也应是全平。
	path := filepath.Join(t.TempDir(), "missing.json")
	s, err := LoadSettings(path)
	if err != nil {
		t.Fatalf("LoadSettings: %v", err)
	}
	if len(s.Equalizer) != 0 {
		t.Fatalf("缺省均衡器应为空切片，got %v", s.Equalizer)
	}

	// 空切片带 omitempty，不应写进 JSON。
	if err := SaveSettings(path, s); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "equalizer") {
		t.Fatalf("全平时不应写入 equalizer 字段: %s", data)
	}
}

func TestEqualizerRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config", "config.json")
	want := []float64{-12, -7.5, -3, 0, 1.25, 4, 8, 11.5, -0.5, 6}
	s := DefaultSettings()
	s.Equalizer = want
	s.Quality = "flac"
	s.Shuffle = true
	if err := SaveSettings(path, s); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"equalizer"`) {
		t.Fatalf("JSON 应包含 equalizer 字段: %s", data)
	}

	loaded, err := LoadSettings(path)
	if err != nil {
		t.Fatalf("LoadSettings: %v", err)
	}
	if !reflect.DeepEqual(loaded.Equalizer, want) {
		t.Fatalf("均衡器往返 = %v, want %v", loaded.Equalizer, want)
	}
	if loaded.Quality != "flac" || !loaded.Shuffle {
		t.Fatalf("其它字段往返失败: %+v", loaded)
	}
}

func TestEqualizerNormalize(t *testing.T) {
	nan := math.NaN()
	posInf := math.Inf(1)
	negInf := math.Inf(-1)

	cases := []struct {
		name string
		in   []float64
		want []float64
	}{
		{"nil", nil, []float64{}},
		{"empty", []float64{}, []float64{}},
		{"短于 10", []float64{1, 2, 3}, []float64{}},
		{"长于 10", make([]float64, 11), []float64{}},
		{"恰好 10 段原样保留", []float64{-12, -1, 0, 1, 2, 3, 4, 5, 6, 12}, []float64{-12, -1, 0, 1, 2, 3, 4, 5, 6, 12}},
		{"越界夹紧", []float64{-99, 99, -12.1, 12.1, 0, 0, 0, 0, 0, 0}, []float64{-12, 12, -12, 12, 0, 0, 0, 0, 0, 0}},
		{"NaN 与 Inf 归零", []float64{nan, posInf, negInf, 5, 0, 0, 0, 0, 0, 0}, []float64{0, 0, 0, 5, 0, 0, 0, 0, 0, 0}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := normalizeEqualizer(c.in)
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("normalizeEqualizer(%v) = %v, want %v", c.in, got, c.want)
			}
		})
	}
}

func TestEqualizerLoadCleans(t *testing.T) {
	// JSON 里写 10 段但含越界值，加载时应夹紧。
	path := filepath.Join(t.TempDir(), "config.json")
	raw := `{"quality":"320","equalizer":[-99,99,0,0,0,0,0,0,0,1.5]}`
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := LoadSettings(path)
	if err != nil {
		t.Fatalf("LoadSettings: %v", err)
	}
	want := []float64{-12, 12, 0, 0, 0, 0, 0, 0, 0, 1.5}
	if !reflect.DeepEqual(s.Equalizer, want) {
		t.Fatalf("加载清洗 = %v, want %v", s.Equalizer, want)
	}
}

func TestEqualizerSaveCleans(t *testing.T) {
	// 程序化写入 NaN/Inf/越界值，保存时应写回清洗后的值。
	path := filepath.Join(t.TempDir(), "config.json")
	s := DefaultSettings()
	s.Equalizer = []float64{math.NaN(), math.Inf(1), 99, -99, 0, 0, 0, 0, 0, 3}
	if err := SaveSettings(path, s); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "NaN") || strings.Contains(string(data), "Inf") {
		t.Fatalf("保存文件里不应出现 NaN/Inf: %s", data)
	}

	loaded, err := LoadSettings(path)
	if err != nil {
		t.Fatalf("LoadSettings: %v", err)
	}
	want := []float64{0, 0, 12, -12, 0, 0, 0, 0, 0, 3}
	if !reflect.DeepEqual(loaded.Equalizer, want) {
		t.Fatalf("保存清洗后往返 = %v, want %v", loaded.Equalizer, want)
	}
}

func TestEqualizerOldConfigCompatible(t *testing.T) {
	// 旧配置缺少 equalizer 字段时应正常读取，回落全平。
	path := filepath.Join(t.TempDir(), "config.json")
	raw := `{"quality":"flac","shuffle":true,"lyrics_mode":"translation","theme":"dark","image_protocol":"kitty","http_concurrency":8}`
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := LoadSettings(path)
	if err != nil {
		t.Fatalf("旧配置应能正常读取: %v", err)
	}
	if len(s.Equalizer) != 0 {
		t.Fatalf("旧配置均衡器应为空切片，got %v", s.Equalizer)
	}
	if s.Quality != "flac" || !s.Shuffle || s.Theme != "dark" || s.HTTPConcurrency != 8 {
		t.Fatalf("旧配置其它字段读取错误: %+v", s)
	}
	if !s.Gapless {
		t.Fatal("旧配置缺少 gapless 时应默认开启")
	}
}

func TestSettingsGaplessDefaultAndRoundTrip(t *testing.T) {
	if !DefaultSettings().Gapless {
		t.Fatal("默认 gapless 应为开启")
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"quality":"320"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadSettings(path)
	if err != nil {
		t.Fatalf("LoadSettings: %v", err)
	}
	if !loaded.Gapless {
		t.Fatal("缺省 gapless 字段应视为开启")
	}

	// 显式关闭要能往返，并且写进 JSON。
	loaded.Gapless = false
	if err := SaveSettings(path, loaded); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"gapless": false`) {
		t.Fatalf("JSON 应包含显式 gapless=false: %s", data)
	}
	again, err := LoadSettings(path)
	if err != nil {
		t.Fatalf("LoadSettings: %v", err)
	}
	if again.Gapless {
		t.Fatal("显式关闭的 gapless 往返后不应被改成开启")
	}
}

func TestSettingsCrossfeedDefaultAndRoundTrip(t *testing.T) {
	if got := DefaultSettings().Crossfeed; got != "off" {
		t.Fatalf("默认交叉馈送 = %q, want off", got)
	}

	// 旧配置缺少 crossfeed 字段时应关闭。
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"quality":"320"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadSettings(path)
	if err != nil {
		t.Fatalf("LoadSettings: %v", err)
	}
	if loaded.Crossfeed != "off" {
		t.Fatalf("缺省 crossfeed = %q, want off", loaded.Crossfeed)
	}

	// 显式档位要能往返，并写进 JSON。
	loaded.Crossfeed = "strong"
	if err := SaveSettings(path, loaded); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"crossfeed": "strong"`) {
		t.Fatalf("JSON 应包含显式 crossfeed=strong: %s", data)
	}
	again, err := LoadSettings(path)
	if err != nil {
		t.Fatalf("LoadSettings: %v", err)
	}
	if again.Crossfeed != "strong" {
		t.Fatalf("crossfeed 往返 = %q, want strong", again.Crossfeed)
	}
}

func TestSettingsCrossfeedNormalize(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"空值", "", "off"},
		{"关闭", "off", "off"},
		{"轻", "light", "light"},
		{"中", "medium", "medium"},
		{"强", "strong", "strong"},
		{"越界", "weird", "off"},
		{"大小写不符", "Strong", "off"},
		{"数字字符串", "3", "off"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := normalizeCrossfeed(c.in)
			if got != c.want {
				t.Fatalf("normalizeCrossfeed(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestSettingsCrossfeedOldConfigCompatible(t *testing.T) {
	// 完全没有 crossfeed 字段的旧配置：保持其它字段不变，交叉馈送关闭。
	path := filepath.Join(t.TempDir(), "config.json")
	raw := `{"quality":"flac","shuffle":true,"lyrics_mode":"text","theme":"dark","image_protocol":"kitty","http_concurrency":8,"equalizer":[-12,0,0,0,0,0,0,0,0,12],"gapless":false}`
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := LoadSettings(path)
	if err != nil {
		t.Fatalf("旧配置应能正常读取: %v", err)
	}
	if s.Crossfeed != "off" {
		t.Fatalf("旧配置交叉馈送 = %q, want off", s.Crossfeed)
	}
	if s.Quality != "flac" || !s.Shuffle || s.Theme != "dark" || s.HTTPConcurrency != 8 || s.Gapless {
		t.Fatalf("旧配置其它字段读取错误: %+v", s)
	}
}

// TestSettingsImageProtocolValuesLegality 验证六种合法取值都能往返，非法值回落 auto。
func TestSettingsImageProtocolValuesLegality(t *testing.T) {
	for _, v := range []string{"auto", "kitty", "iterm2", "sixel", "half", "off"} {
		if !ValidImageProtocol(v) {
			t.Fatalf("ValidImageProtocol(%q) = false, want true", v)
		}
		s := Settings{ImageProtocol: v}.Normalize()
		if s.ImageProtocol != v {
			t.Fatalf("Normalize(%q) = %q, want 保留", v, s.ImageProtocol)
		}
	}
	for _, v := range []string{"bogus", "KITTY", "off ", "half-block"} {
		if ValidImageProtocol(v) {
			t.Fatalf("ValidImageProtocol(%q) = true, want false", v)
		}
		if got := (Settings{ImageProtocol: v}).Normalize().ImageProtocol; got != "auto" {
			t.Fatalf("非法图片协议 %q 回落 = %q, want auto", v, got)
		}
	}
}

// TestSettingsImageProtocolOldConfigDefaultAuto 旧配置缺省 image_protocol 时应为 auto。
func TestSettingsImageProtocolOldConfigDefaultAuto(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"quality":"320"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := LoadSettings(path)
	if err != nil {
		t.Fatalf("LoadSettings: %v", err)
	}
	if s.ImageProtocol != "auto" {
		t.Fatalf("缺省图片协议 = %q, want auto", s.ImageProtocol)
	}
}

// TestSettingsImageProtocolPersistence 验证非法值落盘时也被规范化，读回为 auto。
func TestSettingsImageProtocolPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := SaveSettings(path, Settings{ImageProtocol: "bogus"}); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"image_protocol": "auto"`) {
		t.Fatalf("落盘应规范化为 auto: %s", data)
	}
	loaded, err := LoadSettings(path)
	if err != nil {
		t.Fatalf("LoadSettings: %v", err)
	}
	if loaded.ImageProtocol != "auto" {
		t.Fatalf("读回图片协议 = %q, want auto", loaded.ImageProtocol)
	}
}

func TestSettingsThemePaletteDefaultAndCompatibility(t *testing.T) {
	if got := DefaultSettings().ThemePalette; got != "classic" {
		t.Fatalf("默认配色 = %q, want classic", got)
	}

	// 旧配置缺少 theme_palette 字段时应静默回落到 classic。
	path := filepath.Join(t.TempDir(), "config.json")
	raw := `{"quality":"320","theme":"dark"}`
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadSettings(path)
	if err != nil {
		t.Fatalf("旧配置应能正常读取: %v", err)
	}
	if loaded.ThemePalette != "classic" {
		t.Fatalf("旧配置缺省配色 = %q, want classic", loaded.ThemePalette)
	}
}

func TestSettingsThemePaletteNormalize(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"空值", "", "classic"},
		{"经典", "classic", "classic"},
		{"冷蓝", "ocean", "ocean"},
		{"暖橙", "amber", "amber"},
		{"森林绿", "forest", "forest"},
		{"高对比", "contrast", "contrast"},
		{"非法值", "neon", "classic"},
		{"大小写不符", "Ocean", "classic"},
		{"数字字符串", "3", "classic"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Settings{ThemePalette: c.in}.Normalize().ThemePalette
			if got != c.want {
				t.Fatalf("Normalize(%q).ThemePalette = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestSettingsThemePaletteRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	s := DefaultSettings()
	s.Theme = "light"
	s.ThemePalette = "forest"
	if err := SaveSettings(path, s); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"theme_palette": "forest"`) {
		t.Fatalf("JSON 应包含 theme_palette=forest: %s", data)
	}
	loaded, err := LoadSettings(path)
	if err != nil {
		t.Fatalf("LoadSettings: %v", err)
	}
	if loaded.ThemePalette != "forest" || loaded.Theme != "light" {
		t.Fatalf("配色/主题往返 = %q/%q", loaded.ThemePalette, loaded.Theme)
	}
}
