package theme

import (
	"fmt"
	"image"
	"image/color"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
)

func TestThemeTokens(t *testing.T) {
	d := Dark()
	l := Light()
	rgba := func(c color.Color) color.RGBA {
		r, g, b, a := c.RGBA()
		return color.RGBA{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8), uint8(a >> 8)}
	}
	wantDarkAccent := rgba(lipgloss.Color("#3BA4FF"))
	if got := rgba(d.Accent); got != wantDarkAccent {
		t.Errorf("Dark.Accent = %v, want %v", got, wantDarkAccent)
	}
	wantLightAccent := rgba(lipgloss.Color("#0969DA"))
	if got := rgba(l.Accent); got != wantLightAccent {
		t.Errorf("Light.Accent = %v, want %v", got, wantLightAccent)
	}
	if d.Mode != ModeDark || l.Mode != ModeLight {
		t.Errorf("mode fields = %v/%v", d.Mode, l.Mode)
	}

	// 每个 token 都必须非空，避免样式里出现 nil 颜色。
	fields := []struct {
		name string
		c    color.Color
	}{
		{"Accent", d.Accent}, {"Text", d.Text}, {"Muted", d.Muted}, {"Faint", d.Faint},
		{"Border", d.Border}, {"Playing", d.Playing}, {"Warning", d.Warning}, {"Error", d.Error},
		{"Selection", d.Selection}, {"SelectionDim", d.SelectionDim}, {"Panel", d.Panel},
		{"Input", d.Input}, {"InputFocus", d.InputFocus},
	}
	for _, f := range fields {
		if f.c == nil {
			t.Errorf("Dark.%s is nil", f.name)
		}
	}
}

func TestForProfile16ColorFallback(t *testing.T) {
	ansi := Dark().ForProfile(colorprofile.ANSI)
	tokens := []color.Color{
		ansi.Accent, ansi.Text, ansi.Muted, ansi.Faint, ansi.Border, ansi.Playing,
		ansi.Warning, ansi.Error, ansi.Selection, ansi.SelectionDim, ansi.Panel,
		ansi.Input, ansi.InputFocus,
	}
	for i, c := range tokens {
		if c == nil {
			t.Fatalf("token[%d] 在 16 色降级后为 nil", i)
		}
		if got := fmt.Sprintf("%T", c); got != "ansi.BasicColor" {
			t.Errorf("token[%d] 类型 = %s, want ansi.BasicColor", i, got)
		}
	}
	// 真彩保持不变。
	tc := Dark().ForProfile(colorprofile.TrueColor)
	if fmt.Sprintf("%T", tc.Accent) == "ansi.BasicColor" {
		t.Fatal("TrueColor 不应降级到 16 色")
	}
}

func TestDetectMode(t *testing.T) {
	cases := map[string]Mode{
		"":        ModeDark,
		"15;0":    ModeDark,
		"0;15":    ModeLight,
		"0;7":     ModeLight,
		"15;8":    ModeDark,
		"bad":     ModeDark,
		"0;8;9":   ModeLight,
		"default": ModeDark,
	}
	for in, want := range cases {
		if got := DetectMode(func(string) string { return in }); got != want {
			t.Errorf("DetectMode(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestParseMode(t *testing.T) {
	if m, ok := ParseMode("light"); !ok || m != ModeLight {
		t.Errorf("ParseMode(light) = %v,%v", m, ok)
	}
	if m, ok := ParseMode("auto"); ok || m != ModeDark {
		t.Errorf("ParseMode(auto) = %v,%v, want fallback dark and !ok", m, ok)
	}
}

func TestDominantSolidImage(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	solid := color.RGBA{R: 0x33, G: 0x66, B: 0xCC, A: 255}
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			img.SetRGBA(x, y, solid)
		}
	}
	got, ok := Dominant(img)
	if !ok {
		t.Fatal("Dominant returned !ok for solid image")
	}
	if got != solid {
		t.Fatalf("Dominant = %v, want %v", got, solid)
	}
}

func TestDominantIgnoresFullyTransparent(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	if _, ok := Dominant(img); ok {
		t.Fatal("全透明图片不应有主色")
	}
	if _, ok := Dominant(nil); ok {
		t.Fatal("nil 图片不应有主色")
	}
}

func TestAdaptAccentContrast(t *testing.T) {
	src := color.RGBA{R: 0xCC, G: 0x22, B: 0x22, A: 255}
	for _, mode := range []Mode{ModeDark, ModeLight} {
		accent := AdaptAccent(src, mode)
		ratio := ContrastRatio(accent, ForMode(mode).Background())
		if ratio < 4.5 {
			t.Errorf("mode %v: 对比度 %.2f < 4.5", mode, ratio)
		}
	}
}

func TestAccentFromImageFallback(t *testing.T) {
	fallback := Dark().Accent
	if got := AccentFromImage(nil, ModeDark, fallback); got != fallback {
		t.Fatalf("nil 图片应回退 Accent")
	}
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	if got := AccentFromImage(img, ModeDark, fallback); got != fallback {
		t.Fatalf("空图片应回退 Accent")
	}

	// 合成纯色小图，取色成功且对比度达标。
	solid := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			solid.SetRGBA(x, y, color.RGBA{R: 0x22, G: 0x88, B: 0x44, A: 255})
		}
	}
	got := AccentFromImage(solid, ModeDark, fallback)
	if got == fallback {
		t.Fatal("纯色封面不应回退")
	}
	if ContrastRatio(got, Dark().Background()) < 4.5 {
		t.Fatal("提取的主色对比度不足")
	}
}

func TestContrastRatioLimits(t *testing.T) {
	white := color.RGBA{R: 255, G: 255, B: 255, A: 255}
	black := color.RGBA{A: 255}
	if got := ContrastRatio(white, black); got < 20.9 || got > 21.1 {
		t.Fatalf("黑白对比度 = %v, want ~21", got)
	}
	if got := ContrastRatio(white, white); got != 1 {
		t.Fatalf("同色对比度 = %v, want 1", got)
	}
}
