package tui

import (
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/imagecache"
	"github.com/rinnki-L/kgo-tui/internal/kugou"
	"github.com/rinnki-L/kgo-tui/internal/player"
)

func TestCoverPixelSize(t *testing.T) {
	cases := []struct {
		cw, ch int
		w, h   int
	}{
		{0, 4, 0, 0},
		{8, 4, 8 * 8, 4 * 16},
		{24, 12, 192, 192},
	}
	for _, c := range cases {
		w, h := coverPixelSize(c.cw, c.ch)
		if w != c.w || h != c.h {
			t.Errorf("coverPixelSize(%d,%d) = (%d,%d), want (%d,%d)", c.cw, c.ch, w, h, c.w, c.h)
		}
	}
	if coverCellPixelW != 8 || coverCellPixelH != 16 {
		t.Fatalf("单元格像素常数 = %d×%d, want 8×16", coverCellPixelW, coverCellPixelH)
	}
}

func newPNGServer(t *testing.T) *httptest.Server {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			img.Set(x, y, color.RGBA{R: 90, G: 140, B: 200, A: 255})
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		if err := png.Encode(w, img); err != nil {
			t.Errorf("编码测试 PNG: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestViewImagesRespectsImageProtocol 验证渲染层只按设置过滤图片：关闭时不放任何
// View.Images，其余协议（自动/Kitty/iTerm2/Sixel/半块）都照常放入，由 Bubble Tea
// 按（强制的）协议绘制。协议是否被终端支持由启动层决定，UI 层不做臆测。
func TestViewImagesRespectsImageProtocol(t *testing.T) {
	srv := newPNGServer(t)
	cache := imagecache.New(imagecache.Options{Client: srv.Client(), Concurrency: 2})
	base := New(player.NewFake(), WithImageCache(cache))
	next, _ := base.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m := next.(Model)
	m.nowSong = kugou.Song{Title: "测试曲目", CoverURL: srv.URL + "/cover.png"}
	cmd := m.refreshCover(m.nowSong)
	if cmd == nil {
		t.Fatal("应发起封面加载")
	}
	next, _ = m.Update(cmd())
	m = next.(Model)
	if m.cover.img == nil {
		t.Fatalf("封面未加载：%+v", m.cover)
	}

	m.settings.ImageProtocol = "off"
	if imgs := m.viewImages(); len(imgs) != 0 {
		t.Fatalf("关闭时 viewImages = %+v, want 空", imgs)
	}
	for _, p := range []string{"auto", "kitty", "iterm2", "sixel", "half"} {
		m.settings.ImageProtocol = p
		if imgs := m.viewImages(); len(imgs) == 0 {
			t.Fatalf("协议 %q 时 viewImages 应为非空", p)
		}
	}
}

func TestWithImageCacheFeedsViewImages(t *testing.T) {
	srv := newPNGServer(t)
	cache := imagecache.New(imagecache.Options{Client: srv.Client(), Concurrency: 2})
	m := New(player.NewFake(), WithImageCache(cache))
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m = next.(Model)
	m.nowSong = kugou.Song{Title: "测试曲目", CoverURL: srv.URL + "/cover.png"}

	cmd := m.refreshCover(m.nowSong)
	if cmd == nil {
		t.Fatal("注入缓存后应发起封面加载")
	}
	next, _ = m.Update(cmd())
	m = next.(Model)
	if m.cover.img == nil || m.cover.err != nil {
		t.Fatalf("右栏封面未加载：%+v", m.cover)
	}
	wantW, wantH := coverPixelSize(rightCoverW, rightCoverH)
	if m.cover.w != wantW || m.cover.h != wantH {
		t.Fatalf("右栏封面像素 = %d×%d, want %d×%d", m.cover.w, m.cover.h, wantW, wantH)
	}
	v := m.View()
	if len(v.Images) != 1 || v.Images[0].Image == nil {
		t.Fatalf("View.Images = %+v, want 1 张封面", v.Images)
	}
	if v.Images[0].Width != rightCoverW || v.Images[0].Height != rightCoverH {
		t.Fatalf("右栏显示格 = %d×%d, want %d×%d", v.Images[0].Width, v.Images[0].Height, rightCoverW, rightCoverH)
	}

	// 进入沉浸页后按更大的格尺寸重新取图，像素换算随之变化。
	m.immersive = true
	sc := m.immersiveScene()
	if sc.coverW <= rightCoverW || sc.coverH <= rightCoverH {
		t.Fatalf("沉浸页封面格 %d×%d 应大于右栏", sc.coverW, sc.coverH)
	}
	cmd = m.refreshCover(m.nowSong)
	if cmd == nil {
		t.Fatal("沉浸页应重新加载更大尺寸封面")
	}
	next, _ = m.Update(cmd())
	m = next.(Model)
	wantW, wantH = coverPixelSize(sc.coverW, sc.coverH)
	if m.cover.w != wantW || m.cover.h != wantH {
		t.Fatalf("沉浸页封面像素 = %d×%d, want %d×%d", m.cover.w, m.cover.h, wantW, wantH)
	}
	v = m.View()
	if len(v.Images) != 1 || v.Images[0].Width != sc.coverW || v.Images[0].Height != sc.coverH {
		t.Fatalf("沉浸页 View.Images = %+v, want %d×%d", v.Images, sc.coverW, sc.coverH)
	}
}
