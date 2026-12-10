package imagecache

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rinnki-L/kgo-tui/internal/theme"
)

// encodePNG 生成一张纯色或渐变 PNG，测试不依赖真实网络与外部文件。
func encodePNG(t testing.TB, w, h int, solid color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := solid
			if solid.A == 0 {
				c = color.RGBA{
					R: uint8(x * 255 / maxInt(w-1, 1)),
					G: uint8(y * 255 / maxInt(h-1, 1)),
					B: 128,
					A: 255,
				}
			}
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func TestGetScalesAndCachesHit(t *testing.T) {
	data := encodePNG(t, 100, 50, color.RGBA{0, 0, 0, 0})
	var requests int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requests, 1)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(data)
	}))
	defer srv.Close()

	c := New(Options{Client: srv.Client()})
	ctx := context.Background()

	img, err := c.Get(ctx, srv.URL+"/cover.png", 40, 20)
	if err != nil {
		t.Fatalf("首次 Get: %v", err)
	}
	if got := img.Bounds(); got.Dx() != 40 || got.Dy() != 20 {
		t.Fatalf("缩放尺寸 = %v, want 40x20", got)
	}
	again, err := c.Get(ctx, srv.URL+"/cover.png", 40, 20)
	if err != nil {
		t.Fatalf("再次 Get: %v", err)
	}
	if again != img {
		t.Error("命中缓存应返回同一图片引用")
	}
	if n := atomic.LoadInt32(&requests); n != 1 {
		t.Errorf("请求次数 = %d, want 1（第二次应命中缓存）", n)
	}
	st := c.Stats()
	if st.Hits != 1 || st.Misses != 1 || st.Entries != 1 {
		t.Errorf("Stats = %+v, want hits=1 misses=1 entries=1", st)
	}
}

func TestLRUEvictionOrder(t *testing.T) {
	data := encodePNG(t, 8, 8, color.RGBA{10, 20, 30, 255})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(data)
	}))
	defer srv.Close()

	c := New(Options{Client: srv.Client()})
	// 只容纳两条，便于验证「淘汰最久未用」。
	keyA := cacheKey(srv.URL+"/a.png", 8, 8)
	size := entryBytes(keyA, image.NewRGBA(image.Rect(0, 0, 8, 8)))
	c.maxBytes = 2*size + 1

	ctx := context.Background()
	get := func(path string) {
		t.Helper()
		if _, err := c.Get(ctx, srv.URL+path, 8, 8); err != nil {
			t.Fatalf("Get %s: %v", path, err)
		}
	}
	get("/a.png")
	get("/b.png")
	get("/a.png") // 触摸 a，b 变成最久未用
	get("/c.png") // 插入 c，应淘汰 b
	if st := c.Stats(); st.Entries != 2 || st.Evictions != 1 {
		t.Fatalf("淘汰后 Stats = %+v, want entries=2 evictions=1", st)
	}
	if st := c.Stats(); st.Bytes != 2*size {
		t.Errorf("Bytes = %d, want %d", st.Bytes, 2*size)
	}

	// c 插入时淘汰的是 b；a 最近使用过，应仍命中。
	get("/a.png")
	if got := c.Stats().Hits; got != 2 {
		t.Errorf("Hits = %d, want 2", got)
	}
	missesBefore := c.Stats().Misses
	get("/b.png") // b 已被淘汰，必须重新下载
	if got := c.Stats().Misses; got != missesBefore+1 {
		t.Errorf("取回 b 后 Misses = %d, want %d", got, missesBefore+1)
	}
}

func TestSingleFlight(t *testing.T) {
	data := encodePNG(t, 64, 64, color.RGBA{200, 100, 50, 255})
	var requests int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requests, 1)
		time.Sleep(30 * time.Millisecond) // 给并发调用重叠的窗口
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(data)
	}))
	defer srv.Close()

	c := New(Options{Client: srv.Client()})
	const n = 8
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		// 一半请求 32×32、一半 16×16：同一 URL 只下载/解码一次，各自缩放。
		size := 32
		if i%2 == 1 {
			size = 16
		}
		go func(size int) {
			defer wg.Done()
			img, err := c.Get(context.Background(), srv.URL+"/same.png", size, size)
			if err == nil && (img.Bounds().Dx() != size || img.Bounds().Dy() != size) {
				err = fmt.Errorf("尺寸 = %v, want %dx%d", img.Bounds(), size, size)
			}
			errs <- err
		}(size)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("并发 Get: %v", err)
		}
	}
	if got := atomic.LoadInt32(&requests); got != 1 {
		t.Errorf("请求次数 = %d, want 1（single-flight 未生效）", got)
	}
	if got := c.Stats().Entries; got != 2 {
		t.Errorf("Entries = %d, want 2（两种目标尺寸各缓存一份）", got)
	}
}

func TestCancelAbortsSharedDownload(t *testing.T) {
	started := make(chan struct{})
	cancelled := make(chan struct{})
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(started) })
		<-r.Context().Done()
		close(cancelled)
	}))
	defer srv.Close()

	c := New(Options{Client: srv.Client()})
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := c.Get(ctx, srv.URL+"/slow.png", 16, 16)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("请求没有到达服务端")
	}
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("调用取消后服务端请求没有被取消")
	}
	if st := c.Stats(); st.Flights != 0 {
		// 取消是异步传播的：等待下载 goroutine 收尾。
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) && c.Stats().Flights != 0 {
			time.Sleep(10 * time.Millisecond)
		}
		if st := c.Stats(); st.Flights != 0 {
			t.Errorf("Flights = %d, want 0", st.Flights)
		}
	}
}

func TestErrorClassification(t *testing.T) {
	data := encodePNG(t, 4, 4, color.RGBA{1, 2, 3, 255})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/status":
			http.Error(w, "boom", http.StatusInternalServerError)
		case "/text":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("hello"))
		case "/corrupt":
			w.Header().Set("Content-Type", "image/png")
			// 有 PNG 魔数但数据截断：应归类为解码失败，而不是「不是图片」。
			_, _ = w.Write(append([]byte("\x89PNG\r\n\x1a\n"), 0, 1, 2, 3))
		case "/big":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(bytes.Repeat([]byte{0}, 200))
		default:
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(data)
		}
	}))
	defer srv.Close()

	c := New(Options{Client: srv.Client(), MaxDownloadBytes: 64})
	ctx := context.Background()
	cases := []struct {
		url  string
		want error
	}{
		{srv.URL + "/status", ErrHTTPStatus},
		{srv.URL + "/text", ErrNotImage},
		{srv.URL + "/corrupt", ErrDecode},
		{srv.URL + "/big", ErrTooLarge},
		{"ftp://example.com/x.png", ErrInvalidRequest},
		{srv.URL + "/ok.png", ErrInvalidRequest}, // 尺寸非法
	}
	for i, tc := range cases {
		w, h := 8, 8
		if i == 5 {
			w = 0
		}
		_, err := c.Get(ctx, tc.url, w, h)
		if !errors.Is(err, tc.want) {
			t.Errorf("Get(%s) err = %v, want errors.Is %v", tc.url, err, tc.want)
		}
	}
	// 错误响应不应污染缓存。
	if st := c.Stats(); st.Entries != 0 {
		t.Errorf("错误后 Entries = %d, want 0", st)
	}
}

func TestDominantStable(t *testing.T) {
	want := color.RGBA{R: 0x33, G: 0x66, B: 0xCC, A: 255}
	data := encodePNG(t, 64, 64, want)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(data)
	}))
	defer srv.Close()

	c := New(Options{Client: srv.Client()})
	ctx := context.Background()
	first, ok, err := c.Dominant(ctx, srv.URL+"/solid.png", 32, 32)
	if err != nil || !ok {
		t.Fatalf("Dominant: ok=%v err=%v", ok, err)
	}
	second, ok, err := c.Dominant(ctx, srv.URL+"/solid.png", 32, 32)
	if err != nil || !ok {
		t.Fatalf("Dominant 第二次: ok=%v err=%v", ok, err)
	}
	if first != second {
		t.Errorf("主色不稳定：%v != %v", first, second)
	}
	tolerance := func(a, b uint8) bool {
		d := int(a) - int(b)
		return d >= -4 && d <= 4
	}
	if !tolerance(first.R, want.R) || !tolerance(first.G, want.G) || !tolerance(first.B, want.B) || first.A != 255 {
		t.Errorf("主色 = %v, want ≈ %v", first, want)
	}

	accent, err := c.Accent(ctx, srv.URL+"/solid.png", 32, 32, theme.ModeDark, theme.Dark().Accent)
	if err != nil || accent == nil {
		t.Errorf("Accent: %v, %v", accent, err)
	}
}

func BenchmarkCacheHit(b *testing.B) {
	data := encodePNG(b, 240, 240, color.RGBA{120, 80, 40, 255})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(data)
	}))
	defer srv.Close()

	c := New(Options{Client: srv.Client()})
	ctx := context.Background()
	if _, err := c.Get(ctx, srv.URL+"/cover.png", 48, 48); err != nil {
		b.Fatalf("预热失败: %v", err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := c.Get(ctx, srv.URL+"/cover.png", 48, 48); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkLRUEviction(b *testing.B) {
	c := New(Options{})
	c.maxBytes = 4 * entryBytes(cacheKey("k0", 16, 16), image.NewRGBA(image.Rect(0, 0, 16, 16)))
	imgs := make([]image.Image, 4)
	for i := range imgs {
		im := image.NewRGBA(image.Rect(0, 0, 16, 16))
		im.SetRGBA(0, 0, color.RGBA{uint8(i * 40), 0, 0, 255})
		imgs[i] = im
	}
	keys := make([]key, 64)
	for i := range keys {
		keys[i] = cacheKey(fmt.Sprintf("k%d", i), 16, 16)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c.put(keys[i%len(keys)], imgs[i%len(imgs)])
	}
	b.StopTimer()
	if got := c.Bytes(); got > c.Stats().MaxBytes {
		b.Fatalf("缓存占用 %d 超过上限 %d", got, c.Stats().MaxBytes)
	}
	b.ReportMetric(float64(c.Bytes()), "cached-bytes")
}
