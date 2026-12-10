package theme

import (
	"image"
	"image/color"
	"math"
	"strconv"
	"strings"
)

// DetectMode 探测终端背景明暗：优先 COLORFGBG（形如 "15;0"），失败默认深色。
// 主题自动探测的更高优先来源（终端背景色查询）由 Bubble Tea 运行时提供，
// 本函数只做启动前的环境回退。
func DetectMode(getenv func(string) string) Mode {
	v := getenv("COLORFGBG")
	if v == "" {
		return ModeDark
	}
	parts := strings.Split(v, ";")
	bg, err := strconv.Atoi(strings.TrimSpace(parts[len(parts)-1]))
	if err != nil {
		return ModeDark
	}
	// 0–6 与 8 是深色；7 与 9–15 是浅色。
	if bg == 7 || (bg >= 9 && bg <= 15) {
		return ModeLight
	}
	return ModeDark
}

// ParseMode 解析设置里的主题值；"auto" 或未知值返回 ok=false。
func ParseMode(s string) (Mode, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "dark":
		return ModeDark, true
	case "light":
		return ModeLight, true
	default:
		return ModeDark, false
	}
}

// Background 返回主题对应的终端背景估计色，用于对比度计算。
func (t Theme) Background() color.Color {
	if t.Mode == ModeLight {
		return color.RGBA{R: 255, G: 255, B: 255, A: 255}
	}
	return color.RGBA{R: 0, G: 0, B: 0, A: 255}
}

// ContrastRatio 计算两色的 WCAG 对比度（1..21）。
func ContrastRatio(a, b color.Color) float64 {
	la, lb := luminance(a), luminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// luminance 返回相对亮度（0..1，已做 sRGB 线性化）。
func luminance(c color.Color) float64 {
	r, g, b := rgb8(c)
	return 0.2126*linearize(r) + 0.7152*linearize(g) + 0.0722*linearize(b)
}

func linearize(v uint8) float64 {
	s := float64(v) / 255
	if s <= 0.04045 {
		return s / 12.92
	}
	return math.Pow((s+0.055)/1.055, 2.4)
}

func rgb8(c color.Color) (uint8, uint8, uint8) {
	if c == nil {
		return 0, 0, 0
	}
	r, g, b, _ := c.RGBA()
	return uint8(r >> 8), uint8(g >> 8), uint8(b >> 8)
}

// AdaptAccent 把封面主色转成适合主题的强调色：
// 深色主题提亮到 L≈0.72，浅色主题压暗到 L≈0.38，饱和度封顶 0.85。
func AdaptAccent(c color.Color, mode Mode) color.Color {
	r, g, b := rgb8(c)
	h, s, _ := rgbToHSL(r, g, b)
	targetL := 0.72
	if mode == ModeLight {
		targetL = 0.38
	}
	if s > 0.85 {
		s = 0.85
	}
	rr, gg, bb := hslToRGB(h, s, targetL)
	return color.RGBA{R: rr, G: gg, B: bb, A: 255}
}

// AccentFromImage 从封面取主色并适配主题；对比度不足 4.5:1 时回退 fallback。
func AccentFromImage(img image.Image, mode Mode, fallback color.Color) color.Color {
	dom, ok := Dominant(img)
	if !ok {
		return fallback
	}
	accent := AdaptAccent(dom, mode)
	th := ForMode(mode)
	if ContrastRatio(accent, th.Background()) < 4.5 {
		return fallback
	}
	return accent
}

func rgbToHSL(r, g, b uint8) (h, s, l float64) {
	rf, gf, bf := float64(r)/255, float64(g)/255, float64(b)/255
	max := math.Max(rf, math.Max(gf, bf))
	min := math.Min(rf, math.Min(gf, bf))
	l = (max + min) / 2
	if max == min {
		return 0, 0, l
	}
	d := max - min
	if l > 0.5 {
		s = d / (2 - max - min)
	} else {
		s = d / (max + min)
	}
	switch max {
	case rf:
		h = (gf - bf) / d
		if gf < bf {
			h += 6
		}
	case gf:
		h = (bf-rf)/d + 2
	default:
		h = (rf-gf)/d + 4
	}
	h /= 6
	return h, s, l
}

func hslToRGB(h, s, l float64) (uint8, uint8, uint8) {
	var r, g, b float64
	if s == 0 {
		r, g, b = l, l, l
	} else {
		var q float64
		if l < 0.5 {
			q = l * (1 + s)
		} else {
			q = l + s - l*s
		}
		p := 2*l - q
		r = hueToRGB(p, q, h+1.0/3.0)
		g = hueToRGB(p, q, h)
		b = hueToRGB(p, q, h-1.0/3.0)
	}
	return uint8(math.Round(r * 255)), uint8(math.Round(g * 255)), uint8(math.Round(b * 255))
}

func hueToRGB(p, q, t float64) float64 {
	if t < 0 {
		t++
	}
	if t > 1 {
		t--
	}
	switch {
	case t < 1.0/6.0:
		return p + (q-p)*6*t
	case t < 1.0/2.0:
		return q
	case t < 2.0/3.0:
		return p + (q-p)*(2.0/3.0-t)*6
	default:
		return p
	}
}
