package tui

import (
	"image"
	"image/color"
	"os"
	"path/filepath"
	"testing"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
)

const qrTestURL = "https://h5.kugou.com/apps/loginQRCode/html/index.html?appid=3116&qrcode=0123456789abcdef0123456789abcdef1001"

func decodeQR(t *testing.T, img image.Image) string {
	t.Helper()
	bmp, err := gozxing.NewBinaryBitmapFromImage(img)
	if err != nil {
		t.Fatalf("构造位图: %v", err)
	}
	res, err := qrcode.NewQRCodeReader().Decode(bmp, nil)
	if err != nil {
		t.Fatalf("解码二维码: %v", err)
	}
	return res.GetText()
}

// TestRenderQRArtDecodesBack 把实际用于终端的半块字符画按「格宽 1 : 格高 2」
// 还原成图像，断言解码结果与登录 URL 完全一致。
func TestRenderQRArtDecodesBack(t *testing.T) {
	matrix, art, err := renderQRArt(qrTestURL)
	if err != nil {
		t.Fatal(err)
	}
	img := qrArtImage(art, 4)
	if got := decodeQR(t, img); got != qrTestURL {
		t.Fatalf("解码结果 = %q，期望 %q", got, qrTestURL)
	}
	if w, h := qrArtModuleGeometry(matrix, art); w == 0 || h == 0 {
		t.Fatalf("字符画几何无效: matrix=%dx%d art=%d 行", len(matrix), len(matrix[0]), len(art))
	}
}

// TestQRGeometryQuietZoneAndAspect 断言矩阵为正方形、四周静区至少 4 模块，
// 且半块字符画把模块还原为正方形（字符格高是格宽的 2 倍）。
func TestQRGeometryQuietZoneAndAspect(t *testing.T) {
	matrix, art, err := renderQRArt(qrTestURL)
	if err != nil {
		t.Fatal(err)
	}
	n := len(matrix)
	for i, row := range matrix {
		if len(row) != n {
			t.Fatalf("第 %d 行宽 %d，期望正方形 %d", i, len(row), n)
		}
	}
	if quiet := qrQuietZone(matrix); quiet < 4 {
		t.Fatalf("静区 = %d 模块，至少需要 4", quiet)
	}
	if len(art) != (n+1)/2 {
		t.Fatalf("字符画 %d 行，期望 %d 行（两行模块压一行）", len(art), (n+1)/2)
	}
	w, h := qrArtModuleGeometry(matrix, art)
	if w != n {
		t.Fatalf("还原模块宽 = %d，期望 %d", w, n)
	}
	// 模块数为奇数时，最后一行字符的“下半格”是补白，视觉高度最多多 1 模块。
	if h != n && h != n+1 {
		t.Fatalf("还原模块高 = %d，期望 %d（奇数矩阵最多补 1 行静区）", h, n)
	}
}

// TestExportQRPNG 断言导出文件可被解码、内容一致、权限与文件名不含 key。
func TestExportQRPNG(t *testing.T) {
	dir := t.TempDir()
	path, err := exportQRPNG(dir, qrTestURL)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(path) != qrExportName {
		t.Fatalf("文件名 = %q，不应包含 key", filepath.Base(path))
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o644 {
		t.Fatalf("PNG 权限 = %o，期望 644", perm)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		t.Fatalf("解码 PNG: %v", err)
	}
	if got := decodeQR(t, img); got != qrTestURL {
		t.Fatalf("导出 PNG 内容 = %q，期望 %q", got, qrTestURL)
	}
}

// qrArtImage 把字符画按真实终端格宽:格高 = 1:2 还原为像素图。
func qrArtImage(art []string, scale int) image.Image {
	lines := make([]string, len(art))
	for i, l := range art {
		lines[i] = ansiSGR.ReplaceAllString(l, "")
	}
	w := 0
	for _, l := range lines {
		if n := lipglossWidth(l); n > w {
			w = n
		}
	}
	cw, ch := scale, scale*2
	img := image.NewRGBA(image.Rect(0, 0, w*cw, len(lines)*ch))
	white := color.RGBA{255, 255, 255, 255}
	black := color.RGBA{0, 0, 0, 255}
	for y := 0; y < len(lines)*ch; y++ {
		for x := 0; x < w*cw; x++ {
			img.Set(x, y, white)
		}
	}
	for row, l := range lines {
		x := 0
		for _, r := range l {
			top, bottom := false, false
			switch r {
			case '█':
				top, bottom = true, true
			case '▀':
				top = true
			case '▄':
				bottom = true
			}
			for dy := 0; dy < ch; dy++ {
				on := bottom
				if dy < ch/2 {
					on = top
				}
				if !on {
					continue
				}
				for dx := 0; dx < cw; dx++ {
					img.Set(x*cw+dx, row*ch+dy, black)
				}
			}
			x++
		}
	}
	return img
}
