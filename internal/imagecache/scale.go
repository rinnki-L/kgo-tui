package imagecache

import (
	"image"

	"golang.org/x/image/draw"
)

// scaleTo 把源图缩放到 w×h 的 RGBA。每张图每次请求只做一次缩放，结果进缓存。
// 使用 Catmull-Rom 重采样，小尺寸封面也能保留边缘；调用方在后台 goroutine 中执行。
func scaleTo(src image.Image, w, h int) image.Image {
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
	return dst
}
