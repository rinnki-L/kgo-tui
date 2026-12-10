package theme

import (
	"image"
	"image/color"
)

// Dominant 从图片中提取主色：按 4 位/通道量化做直方图，取像素最多的桶的平均色。
// 透明像素（A<128）忽略；采样步长自适应，保证大图也不会过慢。
// 没有可用像素时返回 ok=false。
func Dominant(img image.Image) (color.RGBA, bool) {
	if img == nil {
		return color.RGBA{}, false
	}
	b := img.Bounds()
	if b.Empty() {
		return color.RGBA{}, false
	}
	step := 1
	if n := maxInt(b.Dx(), b.Dy()); n > 128 {
		step = n / 128
	}

	type bucket struct {
		count    int
		r, g, bl int
	}
	buckets := make(map[uint16]*bucket, 64)
	for y := b.Min.Y; y < b.Max.Y; y += step {
		for x := b.Min.X; x < b.Max.X; x += step {
			r, g, bl, a := img.At(x, y).RGBA()
			if a < 0x8000 {
				continue
			}
			r8, g8, b8 := uint8(r>>8), uint8(g>>8), uint8(bl>>8)
			key := uint16(r8>>4)<<8 | uint16(g8>>4)<<4 | uint16(b8>>4)
			bk := buckets[key]
			if bk == nil {
				bk = &bucket{}
				buckets[key] = bk
			}
			bk.count++
			bk.r += int(r8)
			bk.g += int(g8)
			bk.bl += int(b8)
		}
	}

	var best *bucket
	bestKey := uint16(0)
	for key, bk := range buckets {
		if best == nil || bk.count > best.count || (bk.count == best.count && key < bestKey) {
			best, bestKey = bk, key
		}
	}
	if best == nil || best.count == 0 {
		return color.RGBA{}, false
	}
	return color.RGBA{
		R: uint8(best.r / best.count),
		G: uint8(best.g / best.count),
		B: uint8(best.bl / best.count),
		A: 255,
	}, true
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
