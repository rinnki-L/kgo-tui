package imagecache

import (
	"container/list"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"image/color"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/rinnki-L/kgo-tui/internal/theme"
)

const (
	// DefaultMaxBytes 是缓存默认上限 48MiB。
	DefaultMaxBytes int64 = 48 << 20
	// MinMaxBytes 与 MaxMaxBytes 是文档约定的可配置范围（32–64MiB）。
	MinMaxBytes int64 = 32 << 20
	MaxMaxBytes int64 = 64 << 20

	// DefaultConcurrency 是同时下载的封面数量上限，与架构文档的 HTTP 并发上限一致。
	DefaultConcurrency = 4
	// DefaultMaxDownloadBytes 是单张封面的下载字节上限。
	DefaultMaxDownloadBytes int64 = 16 << 20

	// 每个条目除像素外的近似开销：key 字符串与 list 节点。
	entryOverhead int64 = 128

	maxDimension = 8192
)

// Options 配置缓存。
type Options struct {
	// Client 为 nil 时使用带 15s 超时的默认客户端。
	Client *http.Client
	// MaxBytes 是缓存总字节上限。<=0 用 DefaultMaxBytes，否则收敛到 [MinMaxBytes, MaxMaxBytes]。
	MaxBytes int64
	// Concurrency 是同时下载数，<=0 用 DefaultConcurrency，最大 16。
	Concurrency int
	// UserAgent 为空时使用 "kgo-tui"。
	UserAgent string
	// MaxDownloadBytes 是单张封面的下载上限，<=0 用 DefaultMaxDownloadBytes。
	MaxDownloadBytes int64
}

// Stats 是缓存快照，供状态栏与基准测试使用。
type Stats struct {
	Entries   int   // 当前缓存条目数
	Bytes     int64 // 当前近似内存占用
	MaxBytes  int64 // 配置的上限
	Hits      uint64
	Misses    uint64
	Evictions uint64
	Flights   int // 进行中的下载（含正在等待的）
}

// Cache 是并发安全的封面缓存。缓存的是按目标尺寸缩放后的 image.Image，
// 调用方只读，不要原地修改返回的图片。
type Cache struct {
	mu   sync.Mutex
	lru  *list.List // 元素为 *entry，Front 为最近使用
	item map[key]*list.Element
	// flight 按 URL 合并并发下载：同一 URL 同时只发一次请求。
	flight map[[32]byte]*flight

	bytes     int64
	maxBytes  int64
	hits      uint64
	misses    uint64
	evictions uint64

	client    *http.Client
	userAgent string
	maxDown   int64
	sem       chan struct{}
}

// key 由 URL 哈希与目标尺寸组成，避免缓存里保留带鉴权参数的完整 URL。
type key struct {
	url [32]byte
	w   int
	h   int
}

type entry struct {
	key   key
	img   image.Image
	bytes int64
}

type flight struct {
	key  [32]byte
	url  string
	ctx  context.Context
	stop context.CancelFunc
	done chan struct{}

	waiters int // 由 Cache.mu 保护
	img     image.Image
	err     error
}

// New 创建缓存。
func New(opts Options) *Cache {
	client := opts.Client
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	maxBytes := opts.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	if maxBytes < MinMaxBytes {
		maxBytes = MinMaxBytes
	}
	if maxBytes > MaxMaxBytes {
		maxBytes = MaxMaxBytes
	}
	conc := opts.Concurrency
	if conc <= 0 {
		conc = DefaultConcurrency
	}
	if conc > 16 {
		conc = 16
	}
	ua := opts.UserAgent
	if ua == "" {
		ua = "kgo-tui"
	}
	maxDown := opts.MaxDownloadBytes
	if maxDown <= 0 {
		maxDown = DefaultMaxDownloadBytes
	}
	return &Cache{
		lru:       list.New(),
		item:      make(map[key]*list.Element),
		flight:    make(map[[32]byte]*flight),
		maxBytes:  maxBytes,
		client:    client,
		userAgent: ua,
		maxDown:   maxDown,
		sem:       make(chan struct{}, conc),
	}
}

// Get 返回按 w×h 像素缩放后的封面。命中缓存时直接返回，不发起请求；
// 未命中时下载并解码一次，同一 URL 的并发调用共享这一次下载。
//
// ctx 取消只终止当前调用；若没有其他等待者，也会取消共享下载。
func (c *Cache) Get(ctx context.Context, rawURL string, w, h int) (image.Image, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := validateRequest(rawURL, w, h); err != nil {
		return nil, err
	}
	key := cacheKey(rawURL, w, h)

	for {
		c.mu.Lock()
		if el, ok := c.item[key]; ok {
			c.lru.MoveToFront(el)
			c.hits++
			img := el.Value.(*entry).img
			c.mu.Unlock()
			return img, nil
		}
		c.misses++

		fkey := urlKey(rawURL)
		f := c.flight[fkey]
		if f == nil {
			fctx, stop := context.WithCancel(context.Background())
			f = &flight{
				key:  fkey,
				url:  rawURL,
				ctx:  fctx,
				stop: stop,
				done: make(chan struct{}),
			}
			c.flight[fkey] = f
			go c.run(f)
		}
		f.waiters++
		c.mu.Unlock()

		select {
		case <-f.done:
			if errors.Is(f.err, context.Canceled) && ctx.Err() == nil {
				c.release(f)
				// 这次下载因其他等待者全部取消而被放弃，当前调用仍有效，重试。
				continue
			}
			if f.err != nil {
				c.release(f)
				return nil, f.err
			}
			img := scaleTo(f.img, w, h)
			c.put(key, img)
			// 先写入缓存再释放，晚到的调用会直接命中，不会重复下载。
			c.release(f)
			return img, nil
		case <-ctx.Done():
			c.release(f)
			return nil, ctx.Err()
		}
	}
}

// Dominant 返回封面主色，复用 internal/theme 的提取实现。
func (c *Cache) Dominant(ctx context.Context, rawURL string, w, h int) (color.RGBA, bool, error) {
	img, err := c.Get(ctx, rawURL, w, h)
	if err != nil {
		return color.RGBA{}, false, err
	}
	dom, ok := theme.Dominant(img)
	return dom, ok, nil
}

// Accent 返回适配主题的强调色；对比度不足或取色失败时返回 fallback。
func (c *Cache) Accent(ctx context.Context, rawURL string, w, h int, mode theme.Mode, fallback color.Color) (color.Color, error) {
	img, err := c.Get(ctx, rawURL, w, h)
	if err != nil {
		return fallback, err
	}
	return theme.AccentFromImage(img, mode, fallback), nil
}

// Stats 返回当前快照。
func (c *Cache) Stats() Stats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return Stats{
		Entries:   c.lru.Len(),
		Bytes:     c.bytes,
		MaxBytes:  c.maxBytes,
		Hits:      c.hits,
		Misses:    c.misses,
		Evictions: c.evictions,
		Flights:   len(c.flight),
	}
}

// Bytes 返回近似内存占用，便于基准测试断言上限。
func (c *Cache) Bytes() int64 { return c.Stats().Bytes }

func (c *Cache) run(f *flight) {
	select {
	case c.sem <- struct{}{}:
	case <-f.ctx.Done():
		c.finish(f, nil, f.ctx.Err())
		return
	}
	img, err := c.fetch(f.ctx, f.url)
	<-c.sem
	c.finish(f, img, err)
}

func (c *Cache) finish(f *flight, img image.Image, err error) {
	c.mu.Lock()
	f.img, f.err = img, err
	c.mu.Unlock()
	close(f.done)
}

// release 让一个等待者离开。最后一个等待者离开时移出 flight 表；
// 若下载尚未完成（等待者全部取消），同时取消共享请求。
func (c *Cache) release(f *flight) {
	c.mu.Lock()
	f.waiters--
	last := f.waiters <= 0
	if last {
		if cur := c.flight[f.key]; cur == f {
			delete(c.flight, f.key)
		}
	}
	c.mu.Unlock()
	if last {
		f.stop()
	}
}

func (c *Cache) put(key key, img image.Image) {
	size := entryBytes(key, img)
	if size > c.maxBytes {
		return // 单张就超上限，缓存没有意义，仍把图片返回给调用方。
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.item[key]; ok {
		old := el.Value.(*entry)
		c.bytes -= old.bytes
		old.img = img
		old.bytes = size
		c.bytes += size
		c.lru.MoveToFront(el)
	} else {
		el := c.lru.PushFront(&entry{key: key, img: img, bytes: size})
		c.item[key] = el
		c.bytes += size
	}
	for c.bytes > c.maxBytes && c.lru.Len() > 0 {
		back := c.lru.Back()
		e := back.Value.(*entry)
		c.lru.Remove(back)
		delete(c.item, e.key)
		c.bytes -= e.bytes
		c.evictions++
	}
}

func validateRequest(rawURL string, w, h int) error {
	if rawURL == "" {
		return fmt.Errorf("%w：URL 为空", ErrInvalidRequest)
	}
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("%w：%s", ErrInvalidRequest, rawURL)
	}
	if w <= 0 || h <= 0 || w > maxDimension || h > maxDimension {
		return fmt.Errorf("%w：尺寸 %dx%d", ErrInvalidRequest, w, h)
	}
	return nil
}

func cacheKey(rawURL string, w, h int) key {
	return key{url: sha256.Sum256([]byte(rawURL)), w: w, h: h}
}

func urlKey(rawURL string) [32]byte {
	return sha256.Sum256([]byte(rawURL))
}

func entryBytes(k key, img image.Image) int64 {
	b := img.Bounds()
	return int64(b.Dx())*int64(b.Dy())*4 + 40 + entryOverhead
}
