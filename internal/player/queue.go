package player

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"sync"
	"time"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
)

// 队列层错误。上层用 errors.Is 判断并展示中文文案。
var (
	ErrQueueEmpty   = errors.New("player: 队列为空")
	ErrNoSourceFunc = errors.New("player: 未配置取链函数")
)

// SourceFunc 为队列提供一首歌的播放地址。队列不依赖具体的 *kugou.Client，
// 由注入方决定取链实现（真实客户端、httptest 或测试假函数）。
type SourceFunc func(ctx context.Context, song kugou.Song) (kugou.AudioSource, error)

// PlayFunc 用已取到的地址开始播放一首歌；返回错误表示播放失败。
type PlayFunc func(ctx context.Context, song kugou.Song, src kugou.AudioSource) error

// StopFunc 停止当前播放（移除当前项时调用），不负责推进队列。
type StopFunc func()

// QueueOption 调整 Queue 的依赖，主要给测试注入确定性的随机数与时钟。
type QueueOption func(*Queue)

// WithSource 注入取链函数。
func WithSource(fn SourceFunc) QueueOption { return func(q *Queue) { q.source = fn } }

// WithPlay 注入播放函数。
func WithPlay(fn PlayFunc) QueueOption { return func(q *Queue) { q.play = fn } }

// WithStop 注入停止函数。
func WithStop(fn StopFunc) QueueOption { return func(q *Queue) { q.stop = fn } }

// WithRand 注入随机源，测试可复现随机顺序。
func WithRand(r *rand.Rand) QueueOption { return func(q *Queue) { q.rng = r } }

// WithClock 注入时钟，测试过期判断。
func WithClock(now func() time.Time) QueueOption {
	return func(q *Queue) { q.now = now }
}

// Queue 是保序的播放队列：songs 始终保存原始顺序，idx 指向当前曲目；
// 随机播放只在 shuffled 中维护一条遍历顺序，关闭随机时原序不受影响。
//
// 并发：所有可变状态由 mu 保护；play/stop 回调在锁外调用，避免回调反查
// 队列时死锁。预取结果通过 done 通道发布，读取发生在收到关闭信号之后。
type Queue struct {
	mu sync.Mutex

	songs []kugou.Song
	idx   int // songs 中的当前索引；len 表示“停在末尾之后”

	shuffleOn bool
	shuffled  []int // 原始索引的排列
	pos       int   // 当前在 shuffled 中的位置；len(shuffled) 表示末尾之后

	source SourceFunc
	play   PlayFunc
	stop   StopFunc
	rng    *rand.Rand
	now    func() time.Time

	prefetch *prefetchEntry
}

// prefetchEntry 是一首“下一首”的预取状态。src/err 在 done 关闭前写入，
// 读取方只会在 <-done 之后读取，形成 happens-before。consumed 由 Queue.mu 保护。
type prefetchEntry struct {
	key      string
	done     chan struct{}
	src      kugou.AudioSource
	err      error
	consumed bool
}

// NewQueue 构造一个空队列。
func NewQueue(opts ...QueueOption) *Queue {
	q := &Queue{
		rng: rand.New(rand.NewSource(time.Now().UnixNano())),
		now: time.Now,
	}
	for _, o := range opts {
		o(q)
	}
	return q
}

// SetSource 替换取链函数。
func (q *Queue) SetSource(fn SourceFunc) {
	q.mu.Lock()
	q.source = fn
	q.mu.Unlock()
}

// SetPlay 替换播放函数。
func (q *Queue) SetPlay(fn PlayFunc) {
	q.mu.Lock()
	q.play = fn
	q.mu.Unlock()
}

// SetStop 替换停止函数。
func (q *Queue) SetStop(fn StopFunc) {
	q.mu.Lock()
	q.stop = fn
	q.mu.Unlock()
}

// Replace 用新列表整体替换队列，当前项回到第一首。随机开启时重新生成顺序。
func (q *Queue) Replace(songs []kugou.Song) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.songs = append([]kugou.Song(nil), songs...)
	q.idx = 0
	if q.shuffleOn {
		q.buildShuffleLocked()
	} else {
		q.shuffled = nil
		q.pos = 0
	}
}

// Add 追加一首歌到队列末尾；随机开启时也追加到随机序列末尾。
func (q *Queue) Add(song kugou.Song) {
	q.mu.Lock()
	defer q.mu.Unlock()
	at := len(q.songs)
	q.insertAtLocked(at, song)
	if q.shuffleOn {
		q.shuffled = append(q.shuffled, at)
	}
}

// InsertNext 把 song 放到当前项之后；若队列里已有同一首歌则移动而不是重复追加。
// 目标就是当前项时不做任何事。
func (q *Queue) InsertNext(song kugou.Song) {
	q.mu.Lock()
	defer q.mu.Unlock()

	key := songKey(song)
	if j, ok := q.findKeyLocked(key); ok {
		if j == q.idx {
			return
		}
		q.removeAtLocked(j)
	}

	at := q.idx + 1
	if at > len(q.songs) {
		at = len(q.songs)
	}
	q.insertAtLocked(at, song)
	if q.shuffleOn {
		curPos := q.pos
		if q.idx < len(q.songs) {
			if p := indexOf(q.shuffled, q.idx); p >= 0 {
				curPos = p
			} else {
				curPos = len(q.shuffled)
			}
		} else {
			curPos = len(q.shuffled)
		}
		q.shuffled = insertIndex(q.shuffled, curPos+1, at)
		q.pos = curPos
	}
}

// Move 在原始顺序中把 from 位置的歌移到 to 位置；随机顺序同步重映射。
// 索引越界或 from==to 时，前者返回 false，后者是空操作。
func (q *Queue) Move(from, to int) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	n := len(q.songs)
	if from < 0 || from >= n || to < 0 || to >= n {
		return false
	}
	if from == to {
		return true
	}

	remap := func(v int) int {
		if v == from {
			return to
		}
		if from < to {
			if v > from && v <= to {
				return v - 1
			}
		} else {
			if v >= to && v < from {
				return v + 1
			}
		}
		return v
	}

	song := q.songs[from]
	q.songs = append(q.songs[:from], q.songs[from+1:]...)
	q.songs = append(q.songs, kugou.Song{})
	copy(q.songs[to+1:], q.songs[to:])
	q.songs[to] = song

	q.idx = remap(q.idx)
	if q.shuffleOn {
		for i, v := range q.shuffled {
			q.shuffled[i] = remap(v)
		}
		q.pos = indexOf(q.shuffled, q.idx)
		if q.pos < 0 {
			q.pos = len(q.shuffled)
		}
	}
	return true
}

// Remove 移除第 i 首。移除当前项时：停止播放（调用 stop 回调），队列指针停在
// 同一槽位，让原“下一首”成为待播项，但不自动起播；移除末尾的当前项后队列
// 没有当前项。移除其他项不影响当前曲目。
//
// 该策略对应 docs/features.md §4.6 中标为“待确认”的移除当前项行为。
func (q *Queue) Remove(i int) (kugou.Song, bool) {
	q.mu.Lock()
	if i < 0 || i >= len(q.songs) {
		q.mu.Unlock()
		return kugou.Song{}, false
	}
	removed := q.songs[i]
	currentRemoved := i == q.idx

	// 先记下原“下一首”的原始索引：随机开启时它是随机序列中的下一项，
	// 而不是原始顺序里的 i+1。移除后把它顶成当前位置（待播，不自动起播）。
	nextIdx := -1
	if currentRemoved {
		if q.shuffleOn {
			if q.pos+1 < len(q.shuffled) {
				nextIdx = q.shuffled[q.pos+1]
			}
		} else if i+1 < len(q.songs) {
			nextIdx = i + 1
		}
	}

	q.removeAtLocked(i)
	if currentRemoved {
		if nextIdx > i {
			nextIdx--
		}
		if nextIdx >= 0 {
			q.idx = nextIdx
		} else {
			q.idx = len(q.songs)
		}
		if q.shuffleOn {
			q.pos = indexOf(q.shuffled, q.idx)
			if q.pos < 0 {
				q.pos = len(q.shuffled)
			}
		}
	}
	stop := currentRemoved
	fn := q.stop
	q.mu.Unlock()

	if stop && fn != nil {
		fn()
	}
	return removed, true
}

// Next 前进到下一首并返回；已在末尾时返回 false 且不改变当前项。
// 随机开启时沿随机序列前进。
func (q *Queue) Next() (kugou.Song, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.shuffleOn {
		if q.pos+1 >= len(q.shuffled) {
			return kugou.Song{}, false
		}
		q.pos++
		q.idx = q.shuffled[q.pos]
		return q.songs[q.idx], true
	}
	if q.idx+1 >= len(q.songs) {
		return kugou.Song{}, false
	}
	q.idx++
	return q.songs[q.idx], true
}

// Prev 回到上一首并返回；已在开头时返回 false 且不改变当前项。
func (q *Queue) Prev() (kugou.Song, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.shuffleOn {
		if len(q.shuffled) == 0 || q.pos <= 0 {
			return kugou.Song{}, false
		}
		q.pos--
		if q.pos >= len(q.shuffled) {
			q.pos = len(q.shuffled) - 1
		}
		q.idx = q.shuffled[q.pos]
		return q.songs[q.idx], true
	}
	if len(q.songs) == 0 || q.idx <= 0 {
		return kugou.Song{}, false
	}
	if q.idx > len(q.songs) {
		q.idx = len(q.songs) - 1
		return q.songs[q.idx], true
	}
	q.idx--
	return q.songs[q.idx], true
}

// PeekNext 只读地返回下一首，不移动当前项。
func (q *Queue) PeekNext() (kugou.Song, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.shuffleOn {
		if q.pos+1 >= len(q.shuffled) {
			return kugou.Song{}, false
		}
		return q.songs[q.shuffled[q.pos+1]], true
	}
	if q.idx+1 >= len(q.songs) {
		return kugou.Song{}, false
	}
	return q.songs[q.idx+1], true
}

// Current 返回当前曲目。
func (q *Queue) Current() (kugou.Song, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.idx < 0 || q.idx >= len(q.songs) {
		return kugou.Song{}, false
	}
	return q.songs[q.idx], true
}

// Index 返回当前曲目在原始顺序中的索引；没有当前项时返回 -1。
func (q *Queue) Index() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.idx < 0 || q.idx >= len(q.songs) {
		return -1
	}
	return q.idx
}

// Len 返回队列长度（原始顺序）。
func (q *Queue) Len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.songs)
}

// List 返回原始顺序的副本。随机播放不改变这个顺序。
func (q *Queue) List() []kugou.Song {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]kugou.Song, len(q.songs))
	copy(out, q.songs)
	return out
}

// Shuffle 报告随机播放是否开启。
func (q *Queue) Shuffle() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.shuffleOn
}

// SetShuffle 开关随机播放。开启时生成原始顺序的一个排列，并把当前位置定位到
// 当前曲目在该排列中的位置；关闭时恢复原始顺序，当前曲目仍指向同一首歌
// （原始索引一直保持同步，无需额外重定位）。
func (q *Queue) SetShuffle(on bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.shuffleOn == on {
		return
	}
	q.shuffleOn = on
	if on {
		q.buildShuffleLocked()
		return
	}
	q.shuffled = nil
	q.pos = 0
}

// OnTrackEnd 在曲目自然结束时推进队列并自动续播下一首。返回是否发生了推进
// 以及起播错误。没有下一首时调用 stop 回调并返回 false, nil。
//
// 播放失败只会停在推进到的那首歌上，绝不会继续跳到再下一首；调用方应展示
// 错误并让用户选择“重试 / 下一首”。
func (q *Queue) OnTrackEnd(ctx context.Context) (bool, error) {
	next, ok := q.Next()
	if !ok {
		if fn := q.stopFunc(); fn != nil {
			fn()
		}
		return false, nil
	}
	return true, q.playSong(ctx, next)
}

// PlayCurrent 取当前曲目的地址并起播，用于初始起播或手动重试。失败不移动队列。
func (q *Queue) PlayCurrent(ctx context.Context) error {
	cur, ok := q.Current()
	if !ok {
		return ErrQueueEmpty
	}
	return q.playSong(ctx, cur)
}

// PrefetchNext 阻塞地为下一首取链，并把成功结果留给下一次消费。同一首歌的
// 并发调用会共享同一次取链（单飞）；ctx 取消时等待方立即返回。
// 下一首的预取失败只返回错误，不影响当前曲目；消费失败结果时会重新取链。
func (q *Queue) PrefetchNext(ctx context.Context) (kugou.AudioSource, error) {
	next, ok := q.PeekNext()
	if !ok {
		return kugou.AudioSource{}, ErrQueueEmpty
	}
	key := songKey(next)

	q.mu.Lock()
	e := q.prefetch
	if e != nil && e.key == key && !e.consumed {
		q.mu.Unlock()
		return q.waitPrefetch(ctx, e)
	}
	e = &prefetchEntry{key: key, done: make(chan struct{})}
	q.prefetch = e
	q.mu.Unlock()

	src, err := q.fetchSource(ctx, next)
	e.src = src
	e.err = err
	close(e.done)
	return src, err
}

func (q *Queue) waitPrefetch(ctx context.Context, e *prefetchEntry) (kugou.AudioSource, error) {
	select {
	case <-e.done:
		if e.err != nil {
			return e.src, e.err
		}
		return e.src, nil
	case <-ctx.Done():
		return kugou.AudioSource{}, ctx.Err()
	}
}

// playSong 解析地址并起播，成功后顺带预取再下一首。
func (q *Queue) playSong(ctx context.Context, song kugou.Song) error {
	src, err := q.resolveSource(ctx, song)
	if err != nil {
		return err
	}
	if fn := q.playFunc(); fn != nil {
		if err := fn(ctx, song, src); err != nil {
			return err
		}
	}
	if _, ok := q.PeekNext(); ok {
		// 预取只是优化，失败留给下一首真正起播时再处理。
		_, _ = q.PrefetchNext(ctx)
	}
	return nil
}

// resolveSource 优先消费为这首歌预取的结果；预取失败或地址已过期时重新取链。
func (q *Queue) resolveSource(ctx context.Context, song kugou.Song) (kugou.AudioSource, error) {
	key := songKey(song)

	q.mu.Lock()
	e := q.prefetch
	if e != nil && e.key == key && !e.consumed {
		e.consumed = true
		q.mu.Unlock()
		select {
		case <-e.done:
			if err := ctx.Err(); err != nil {
				return kugou.AudioSource{}, err
			}
			if e.err == nil && !q.expired(e.src) {
				return e.src, nil
			}
			// 预取失败或地址已过期：继续走下面的同步取链。
		case <-ctx.Done():
			return kugou.AudioSource{}, ctx.Err()
		}
	} else {
		q.mu.Unlock()
	}
	return q.fetchSource(ctx, song)
}

// fetchSource 调用一次取链函数；遇到 ErrURLExpired 或返回地址已过期时最多重取一次。
func (q *Queue) fetchSource(ctx context.Context, song kugou.Song) (kugou.AudioSource, error) {
	fn := q.sourceFunc()
	if fn == nil {
		return kugou.AudioSource{}, ErrNoSourceFunc
	}
	src, err := fn(ctx, song)
	if !q.shouldRefetch(ctx, src, err) {
		return src, err
	}
	src, err = fn(ctx, song)
	if err != nil {
		return src, err
	}
	if q.expired(src) {
		return src, fmt.Errorf("重取后播放地址仍已过期: %w", kugou.ErrURLExpired)
	}
	return src, nil
}

func (q *Queue) shouldRefetch(ctx context.Context, src kugou.AudioSource, err error) bool {
	if ctx.Err() != nil {
		return false
	}
	if err != nil {
		return errors.Is(err, kugou.ErrURLExpired)
	}
	return q.expired(src)
}

func (q *Queue) expired(src kugou.AudioSource) bool {
	if src.ExpiresAt.IsZero() {
		return false
	}
	return !src.ExpiresAt.After(q.now())
}

func (q *Queue) sourceFunc() SourceFunc {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.source
}

func (q *Queue) playFunc() PlayFunc {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.play
}

func (q *Queue) stopFunc() StopFunc {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.stop
}

// buildShuffleLocked 生成当前原始索引的随机排列，并定位当前项。调用方持锁。
func (q *Queue) buildShuffleLocked() {
	n := len(q.songs)
	q.shuffled = make([]int, n)
	for i := range q.shuffled {
		q.shuffled[i] = i
	}
	if n > 1 {
		q.rng.Shuffle(n, func(i, j int) {
			q.shuffled[i], q.shuffled[j] = q.shuffled[j], q.shuffled[i]
		})
	}
	q.pos = indexOf(q.shuffled, q.idx)
	if q.pos < 0 {
		q.pos = len(q.shuffled)
	}
}

// insertAtLocked 在原始顺序 at 处插入，并同步平移随机序列里的索引。调用方持锁。
func (q *Queue) insertAtLocked(at int, song kugou.Song) {
	q.songs = append(q.songs, kugou.Song{})
	copy(q.songs[at+1:], q.songs[at:])
	q.songs[at] = song
	if q.shuffleOn {
		for i, v := range q.shuffled {
			if v >= at {
				q.shuffled[i] = v + 1
			}
		}
	}
}

// removeAtLocked 移除原始顺序第 i 项，维护 idx 与随机位置。调用方持锁。
func (q *Queue) removeAtLocked(i int) {
	q.songs = append(q.songs[:i], q.songs[i+1:]...)

	switch {
	case i < q.idx:
		q.idx--
	case i == q.idx:
		// 保持 idx：原“下一首”顶到当前位置，作为待播项。
	}
	if q.idx > len(q.songs) {
		q.idx = len(q.songs)
	}
	if len(q.songs) == 0 {
		q.idx = 0
	}

	if q.shuffleOn {
		out := q.shuffled[:0]
		for _, v := range q.shuffled {
			if v == i {
				continue
			}
			if v > i {
				v--
			}
			out = append(out, v)
		}
		q.shuffled = out
		q.pos = indexOf(q.shuffled, q.idx)
		if q.pos < 0 {
			q.pos = len(q.shuffled)
		}
	}
}

func (q *Queue) findKeyLocked(key string) (int, bool) {
	for i, s := range q.songs {
		if songKey(s) == key {
			return i, true
		}
	}
	return 0, false
}

// songKey 是队列去重的稳定标识：优先 hash，其次 album_audio_id，最后歌名+歌手。
func songKey(s kugou.Song) string {
	if s.Hash != "" {
		return "h:" + s.Hash
	}
	if s.AudioID != "" {
		return "a:" + s.AudioID
	}
	return "t:" + s.Title + "\x00" + strings.Join(s.Artists, "\x00")
}

func indexOf(xs []int, v int) int {
	for i, x := range xs {
		if x == v {
			return i
		}
	}
	return -1
}

func insertIndex(xs []int, at, v int) []int {
	if at < 0 {
		at = 0
	}
	if at > len(xs) {
		at = len(xs)
	}
	xs = append(xs, 0)
	copy(xs[at+1:], xs[at:])
	xs[at] = v
	return xs
}
