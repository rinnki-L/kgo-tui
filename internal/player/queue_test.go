package player

import (
	"context"
	"errors"
	"math/rand"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
)

func testSongs(hashes ...string) []kugou.Song {
	out := make([]kugou.Song, len(hashes))
	for i, h := range hashes {
		out[i] = kugou.Song{Hash: h, Title: "song-" + h}
	}
	return out
}

func hashesOf(songs []kugou.Song) []string {
	out := make([]string, len(songs))
	for i, s := range songs {
		out[i] = s.Hash
	}
	return out
}

func currentHash(t *testing.T, q *Queue) string {
	t.Helper()
	s, ok := q.Current()
	if !ok {
		return ""
	}
	return s.Hash
}

// collectNext 从当前项开始沿 Next 收集全部曲目。
func collectNext(q *Queue) []string {
	var out []string
	if s, ok := q.Current(); ok {
		out = append(out, s.Hash)
	}
	for {
		s, ok := q.Next()
		if !ok {
			return out
		}
		out = append(out, s.Hash)
	}
}

// collectPrev 从当前项开始沿 Prev 收集全部曲目（不包含当前项重复前的部分）。
func collectPrev(q *Queue) []string {
	var out []string
	if s, ok := q.Current(); ok {
		out = append(out, s.Hash)
	}
	for {
		s, ok := q.Prev()
		if !ok {
			return out
		}
		out = append(out, s.Hash)
	}
}

func TestQueueOrderAndNavigation(t *testing.T) {
	q := NewQueue(WithSource(func(context.Context, kugou.Song) (kugou.AudioSource, error) {
		return kugou.AudioSource{URL: "u"}, nil
	}))
	if q.Len() != 0 {
		t.Fatalf("空队列 Len = %d", q.Len())
	}
	if _, ok := q.Current(); ok {
		t.Fatal("空队列不应有当前项")
	}
	if q.Index() != -1 {
		t.Fatalf("空队列 Index = %d, want -1", q.Index())
	}

	q.Replace(testSongs("a", "b", "c"))
	if got := hashesOf(q.List()); !reflect.DeepEqual(got, []string{"a", "b", "c"}) {
		t.Fatalf("Replace 后 List = %v", got)
	}
	if got := currentHash(t, q); got != "a" {
		t.Fatalf("当前项 = %s, want a", got)
	}
	if s, ok := q.PeekNext(); !ok || s.Hash != "b" {
		t.Fatalf("PeekNext = %+v, %v, want b", s, ok)
	}

	if s, ok := q.Next(); !ok || s.Hash != "b" || q.Index() != 1 {
		t.Fatalf("Next = %+v, %v, idx %d", s, ok, q.Index())
	}
	if s, ok := q.Next(); !ok || s.Hash != "c" || q.Index() != 2 {
		t.Fatalf("Next = %+v, %v, idx %d", s, ok, q.Index())
	}
	if _, ok := q.Next(); ok {
		t.Fatal("末尾 Next 不应成功")
	}
	if got := currentHash(t, q); got != "c" {
		t.Fatalf("末尾 Next 后当前项被改变: %s", got)
	}

	if s, ok := q.Prev(); !ok || s.Hash != "b" {
		t.Fatalf("Prev = %+v, %v", s, ok)
	}
	if s, ok := q.Prev(); !ok || s.Hash != "a" {
		t.Fatalf("Prev = %+v, %v", s, ok)
	}
	if _, ok := q.Prev(); ok {
		t.Fatal("开头 Prev 不应成功")
	}

	q.Add(kugou.Song{Hash: "d"})
	if got := hashesOf(q.List()); !reflect.DeepEqual(got, []string{"a", "b", "c", "d"}) {
		t.Fatalf("Add 后 List = %v", got)
	}

	// Replace 会回到第一首。
	q.Replace(testSongs("x", "y"))
	if got := currentHash(t, q); got != "x" {
		t.Fatalf("Replace 后当前项 = %s, want x", got)
	}
}

func TestQueueShufflePreservesOriginalAndRestores(t *testing.T) {
	songs := testSongs("a", "b", "c", "d", "e", "f")
	q := NewQueue(
		WithRand(rand.New(rand.NewSource(7))),
		WithSource(func(context.Context, kugou.Song) (kugou.AudioSource, error) {
			return kugou.AudioSource{URL: "u"}, nil
		}),
	)
	q.Replace(songs)

	// 先走到中间再开启随机，确保当前项不被重置。
	q.Next()
	q.Next()
	cur := currentHash(t, q)
	curIdx := q.Index()

	q.SetShuffle(true)
	if !q.Shuffle() {
		t.Fatal("Shuffle 应为 true")
	}
	if got := currentHash(t, q); got != cur {
		t.Fatalf("开启随机改变当前项: %s -> %s", cur, got)
	}
	if got := hashesOf(q.List()); !reflect.DeepEqual(got, hashesOf(songs)) {
		t.Fatalf("随机开启破坏原序: %v", got)
	}

	// 先退到随机序列开头，再正向收集，才能覆盖整个排列。
	for {
		if _, ok := q.Prev(); !ok {
			break
		}
	}
	forward := collectNext(q)
	if len(forward) != len(songs) {
		t.Fatalf("随机遍历长度 = %d, want %d (%v)", len(forward), len(songs), forward)
	}
	seen := map[string]bool{}
	for _, h := range forward {
		if seen[h] {
			t.Fatalf("随机遍历重复 %s: %v", h, forward)
		}
		seen[h] = true
	}
	if !seen[cur] {
		t.Fatalf("随机遍历不包含当前项 %s: %v", cur, forward)
	}

	backward := collectPrev(q)
	if len(backward) != len(songs) {
		t.Fatalf("随机反向遍历长度 = %d, want %d (%v)", len(backward), len(songs), backward)
	}
	if !reflect.DeepEqual(backward, reverse(forward)) {
		t.Fatalf("反向遍历 = %v, want %v", backward, reverse(forward))
	}

	// 关闭随机：恢复原序，并把当前曲目重定位到正确索引。
	q.SetShuffle(false)
	if q.Shuffle() {
		t.Fatal("Shuffle 应为 false")
	}
	last := currentHash(t, q)
	wantIdx := indexOfHash(hashesOf(songs), last)
	if got := q.Index(); got != wantIdx {
		t.Fatalf("关闭随机后 Index = %d, want %d (当前 %s)", got, wantIdx, last)
	}
	if got := hashesOf(q.List()); !reflect.DeepEqual(got, hashesOf(songs)) {
		t.Fatalf("关闭随机后原序 = %v", got)
	}

	if wantIdx+1 < len(songs) {
		if s, ok := q.Next(); !ok || s.Hash != songs[wantIdx+1].Hash {
			t.Fatalf("关闭随机后 Next = %+v, %v, want %s", s, ok, songs[wantIdx+1].Hash)
		}
	}

	// 从中间开启/关闭随机同样保持当前项与索引。
	q.Next()
	before := currentHash(t, q)
	q.SetShuffle(true)
	if got := currentHash(t, q); got != before {
		t.Fatalf("开启随机改变当前项: %s -> %s", before, got)
	}
	q.SetShuffle(false)
	if got := currentHash(t, q); got != before {
		t.Fatalf("关闭随机改变当前项: %s -> %s", before, got)
	}
	_ = curIdx
}

func TestQueueMoveAndInsertNext(t *testing.T) {
	t.Run("Move 保持当前曲目跟随", func(t *testing.T) {
		q := NewQueue()
		q.Replace(testSongs("a", "b", "c", "d"))
		if !q.Move(0, 2) {
			t.Fatal("Move(0,2) 应成功")
		}
		if got := hashesOf(q.List()); !reflect.DeepEqual(got, []string{"b", "c", "a", "d"}) {
			t.Fatalf("Move 后 List = %v", got)
		}
		if got := currentHash(t, q); got != "a" || q.Index() != 2 {
			t.Fatalf("Move 后当前 = %s idx %d, want a idx 2", got, q.Index())
		}
		if !q.Move(3, 0) {
			t.Fatal("Move(3,0) 应成功")
		}
		if got := hashesOf(q.List()); !reflect.DeepEqual(got, []string{"d", "b", "c", "a"}) {
			t.Fatalf("Move 后 List = %v", got)
		}
		if got := currentHash(t, q); got != "a" || q.Index() != 3 {
			t.Fatalf("Move 后当前 = %s idx %d, want a idx 3", got, q.Index())
		}
		if q.Move(-1, 0) || q.Move(0, 9) {
			t.Fatal("越界 Move 应失败")
		}
	})

	t.Run("InsertNext 新歌插入当前之后", func(t *testing.T) {
		q := NewQueue()
		q.Replace(testSongs("a", "b", "c"))
		q.Next() // b
		q.InsertNext(kugou.Song{Hash: "x"})
		if got := hashesOf(q.List()); !reflect.DeepEqual(got, []string{"a", "b", "x", "c"}) {
			t.Fatalf("List = %v", got)
		}
		if got := currentHash(t, q); got != "b" || q.Index() != 1 {
			t.Fatalf("当前 = %s idx %d", got, q.Index())
		}
		if s, ok := q.PeekNext(); !ok || s.Hash != "x" {
			t.Fatalf("PeekNext = %+v, %v", s, ok)
		}
	})

	t.Run("InsertNext 已有歌移动而非重复", func(t *testing.T) {
		q := NewQueue()
		q.Replace(testSongs("a", "b", "c", "d"))
		q.Next() // b at idx 1
		q.InsertNext(kugou.Song{Hash: "d"})
		if got := hashesOf(q.List()); !reflect.DeepEqual(got, []string{"a", "b", "d", "c"}) {
			t.Fatalf("List = %v", got)
		}
		if q.Len() != 4 {
			t.Fatalf("Len = %d, want 4", q.Len())
		}
		q.InsertNext(kugou.Song{Hash: "a"}) // 从前面移动到当前之后
		if got := hashesOf(q.List()); !reflect.DeepEqual(got, []string{"b", "a", "d", "c"}) {
			t.Fatalf("List = %v", got)
		}
		if q.Len() != 4 || currentHash(t, q) != "b" {
			t.Fatalf("Len = %d, current = %s", q.Len(), currentHash(t, q))
		}
		if s, ok := q.PeekNext(); !ok || s.Hash != "a" {
			t.Fatalf("PeekNext = %+v, %v, want a", s, ok)
		}
		q.InsertNext(kugou.Song{Hash: "b"}) // 当前项本身：空操作
		if got := hashesOf(q.List()); !reflect.DeepEqual(got, []string{"b", "a", "d", "c"}) {
			t.Fatalf("插入当前项后 List = %v", got)
		}
	})

	t.Run("InsertNext 在随机模式下成为下一首", func(t *testing.T) {
		q := NewQueue(WithRand(rand.New(rand.NewSource(3))))
		q.Replace(testSongs("a", "b", "c", "d", "e"))
		q.SetShuffle(true)
		cur := currentHash(t, q)
		q.InsertNext(kugou.Song{Hash: "x"})
		s, ok := q.PeekNext()
		if !ok || s.Hash != "x" {
			t.Fatalf("随机模式 PeekNext = %+v, %v, want x", s, ok)
		}
		if got := currentHash(t, q); got != cur {
			t.Fatalf("InsertNext 改变当前项: %s -> %s", cur, got)
		}
		if q.Len() != 6 {
			t.Fatalf("Len = %d, want 6", q.Len())
		}
	})
}

func TestQueueRemoveCurrentPolicy(t *testing.T) {
	var stops, plays int
	q := NewQueue(
		WithStop(func() { stops++ }),
		WithPlay(func(context.Context, kugou.Song, kugou.AudioSource) error {
			plays++
			return nil
		}),
		WithSource(func(context.Context, kugou.Song) (kugou.AudioSource, error) {
			return kugou.AudioSource{URL: "u"}, nil
		}),
	)
	q.Replace(testSongs("a", "b", "c", "d"))
	q.Next() // b 当前

	removed, ok := q.Remove(1)
	if !ok || removed.Hash != "b" {
		t.Fatalf("Remove = %+v, %v", removed, ok)
	}
	if stops != 1 {
		t.Fatalf("移除当前项后 stop 调用 = %d, want 1", stops)
	}
	if plays != 0 {
		t.Fatalf("移除当前项不应自动起播，play 调用 = %d", plays)
	}
	if got := currentHash(t, q); got != "c" || q.Index() != 1 {
		t.Fatalf("移除当前项后当前 = %s idx %d, want c idx 1", got, q.Index())
	}
	if got := hashesOf(q.List()); !reflect.DeepEqual(got, []string{"a", "c", "d"}) {
		t.Fatalf("List = %v", got)
	}

	// 移除其他项不影响当前项，也不 stop。
	q.Remove(0)
	if stops != 1 {
		t.Fatalf("移除其他项触发 stop: %d", stops)
	}
	if got := currentHash(t, q); got != "c" || q.Index() != 0 {
		t.Fatalf("移除其他项后当前 = %s idx %d, want c idx 0", got, q.Index())
	}
	q.Remove(1) // 移除 d
	if got := hashesOf(q.List()); !reflect.DeepEqual(got, []string{"c"}) {
		t.Fatalf("List = %v", got)
	}

	// 移除末尾的当前项：没有当前项，Prev 回到最后一首。
	q.Remove(0)
	if stops != 2 {
		t.Fatalf("移除末尾当前项 stop = %d, want 2", stops)
	}
	if _, ok := q.Current(); ok {
		t.Fatal("移除末尾当前项后不应有当前项")
	}
	if q.Index() != -1 {
		t.Fatalf("Index = %d, want -1", q.Index())
	}

	if _, ok := q.Remove(5); ok {
		t.Fatal("越界 Remove 应失败")
	}
}

func TestQueueRemoveCurrentInShuffleKeepsShuffleNext(t *testing.T) {
	q := NewQueue(WithRand(rand.New(rand.NewSource(11))))
	q.Replace(testSongs("a", "b", "c", "d", "e", "f"))
	q.SetShuffle(true)

	// 走到随机序列中间，记录“下一首”，再移除当前项。
	for {
		if _, ok := q.Prev(); !ok {
			break
		}
	}
	q.Next()
	want, ok := q.PeekNext()
	if !ok {
		t.Fatal("随机序列应有下一首")
	}
	cur := currentHash(t, q)
	idx := q.Index()
	if _, ok := q.Remove(idx); !ok {
		t.Fatal("移除当前项失败")
	}
	if got := currentHash(t, q); got != want.Hash {
		t.Fatalf("随机模式移除当前 %s 后当前 = %s, want 随机下一首 %s", cur, got, want.Hash)
	}
	if got := q.Len(); got != 5 {
		t.Fatalf("Len = %d, want 5", got)
	}
	// 剩下的随机序列仍覆盖所有剩余曲目且不重复。
	for {
		if _, ok := q.Prev(); !ok {
			break
		}
	}
	all := collectNext(q)
	if len(all) != 5 {
		t.Fatalf("剩余遍历长度 = %d, want 5 (%v)", len(all), all)
	}
	seen := map[string]bool{}
	for _, h := range all {
		if seen[h] {
			t.Fatalf("剩余遍历重复 %s: %v", h, all)
		}
		seen[h] = true
	}
	if seen[cur] {
		t.Fatalf("已移除的当前项仍在遍历中: %v", all)
	}
}

func TestQueuePrefetchSuccessAndUseOnce(t *testing.T) {
	var mu sync.Mutex
	calls := map[string]int{}
	src := func(_ context.Context, s kugou.Song) (kugou.AudioSource, error) {
		mu.Lock()
		calls[s.Hash]++
		mu.Unlock()
		return kugou.AudioSource{URL: "u:" + s.Hash, ExpiresAt: time.Now().Add(time.Hour)}, nil
	}
	var played []string
	var playedURL []string
	q := NewQueue(
		WithSource(src),
		WithPlay(func(_ context.Context, s kugou.Song, a kugou.AudioSource) error {
			mu.Lock()
			played = append(played, s.Hash)
			playedURL = append(playedURL, a.URL)
			mu.Unlock()
			return nil
		}),
	)
	q.Replace(testSongs("a", "b", "c"))
	q.Next() // 当前 b
	q.Prev() // 回到 a，保证下一首是 b

	if _, err := q.PrefetchNext(context.Background()); err != nil {
		t.Fatalf("PrefetchNext: %v", err)
	}
	if calls["b"] != 1 {
		t.Fatalf("预取 b 调用 = %d, want 1", calls["b"])
	}
	// 再次预取同一首应单飞/复用，不重复取链。
	if _, err := q.PrefetchNext(context.Background()); err != nil {
		t.Fatalf("第二次 PrefetchNext: %v", err)
	}
	if calls["b"] != 1 {
		t.Fatalf("重复预取 b 调用 = %d, want 1", calls["b"])
	}
	if got := currentHash(t, q); got != "a" {
		t.Fatalf("预取改变当前项: %s", got)
	}
	if played != nil {
		t.Fatalf("预取不应起播: %v", played)
	}

	advanced, err := q.OnTrackEnd(context.Background())
	if err != nil || !advanced {
		t.Fatalf("OnTrackEnd = %v, %v", advanced, err)
	}
	if calls["b"] != 1 {
		t.Fatalf("消费预取后 b 调用 = %d, want 1（应复用预取结果）", calls["b"])
	}
	if got := currentHash(t, q); got != "b" {
		t.Fatalf("当前项 = %s, want b", got)
	}
	if !reflect.DeepEqual(played, []string{"b"}) || !reflect.DeepEqual(playedURL, []string{"u:b"}) {
		t.Fatalf("播放记录 = %v %v", played, playedURL)
	}
	// 起播后应顺带预取 c。
	if calls["c"] != 1 {
		t.Fatalf("自动预取 c 调用 = %d, want 1", calls["c"])
	}

	if advanced, err := q.OnTrackEnd(context.Background()); err != nil || !advanced {
		t.Fatalf("第二首 OnTrackEnd = %v, %v", advanced, err)
	}
	if !reflect.DeepEqual(played, []string{"b", "c"}) {
		t.Fatalf("播放记录 = %v", played)
	}
	// 队列结束：不循环，返回 false。
	if advanced, err := q.OnTrackEnd(context.Background()); err != nil || advanced {
		t.Fatalf("队列结束 OnTrackEnd = %v, %v", advanced, err)
	}
	if got := currentHash(t, q); got != "c" {
		t.Fatalf("队列结束后当前项 = %s", got)
	}
}

func TestQueuePrefetchFailureDoesNotAffectCurrent(t *testing.T) {
	var mu sync.Mutex
	failB := true
	calls := map[string]int{}
	q := NewQueue(
		WithSource(func(_ context.Context, s kugou.Song) (kugou.AudioSource, error) {
			mu.Lock()
			calls[s.Hash]++
			fail := s.Hash == "b" && failB
			mu.Unlock()
			if fail {
				return kugou.AudioSource{}, kugou.ErrNetwork
			}
			return kugou.AudioSource{URL: "u:" + s.Hash, ExpiresAt: time.Now().Add(time.Hour)}, nil
		}),
		WithPlay(func(context.Context, kugou.Song, kugou.AudioSource) error { return nil }),
	)
	q.Replace(testSongs("a", "b", "c"))

	if _, err := q.PrefetchNext(context.Background()); !errors.Is(err, kugou.ErrNetwork) {
		t.Fatalf("预取失败 err = %v, want ErrNetwork", err)
	}
	if got := currentHash(t, q); got != "a" {
		t.Fatalf("预取失败影响当前项: %s", got)
	}
	if q.Index() != 0 {
		t.Fatalf("预取失败移动索引: %d", q.Index())
	}

	// 预取失败被消费时应重新同步取链，而不是把失败当成跳过。
	mu.Lock()
	failB = false
	mu.Unlock()
	advanced, err := q.OnTrackEnd(context.Background())
	if err != nil || !advanced {
		t.Fatalf("OnTrackEnd = %v, %v", advanced, err)
	}
	if got := currentHash(t, q); got != "b" {
		t.Fatalf("当前项 = %s, want b（不能跳过）", got)
	}
	if calls["b"] != 2 {
		t.Fatalf("b 取链次数 = %d, want 2（预取失败 + 消费时重取）", calls["b"])
	}
}

func TestQueuePlayFailureDoesNotSkipFurther(t *testing.T) {
	var played []string
	q := NewQueue(
		WithSource(func(_ context.Context, s kugou.Song) (kugou.AudioSource, error) {
			return kugou.AudioSource{URL: "u:" + s.Hash, ExpiresAt: time.Now().Add(time.Hour)}, nil
		}),
		WithPlay(func(_ context.Context, s kugou.Song, _ kugou.AudioSource) error {
			played = append(played, s.Hash)
			if s.Hash == "b" {
				return errors.New("解码失败")
			}
			return nil
		}),
	)
	q.Replace(testSongs("a", "b", "c"))

	advanced, err := q.OnTrackEnd(context.Background())
	if err == nil || !advanced {
		t.Fatalf("OnTrackEnd = %v, %v, want advanced 且报错", advanced, err)
	}
	if got := currentHash(t, q); got != "b" || q.Index() != 1 {
		t.Fatalf("播放失败后当前 = %s idx %d, want b idx 1（停在失败曲目）", got, q.Index())
	}
	if !reflect.DeepEqual(played, []string{"b"}) {
		t.Fatalf("播放失败后继续跳歌: %v", played)
	}
}

func TestQueueURLRefreshOnce(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	past := now.Add(-time.Hour)
	future := now.Add(time.Hour)

	cases := []struct {
		name     string
		results  []kugou.AudioSource
		errs     []error
		wantCall int
		wantErr  error
	}{
		{
			name:     "ErrURLExpired 后成功重取一次",
			results:  []kugou.AudioSource{{}, {URL: "u2"}},
			errs:     []error{kugou.ErrURLExpired, nil},
			wantCall: 2,
		},
		{
			name:     "返回地址时间已过则重取一次",
			results:  []kugou.AudioSource{{URL: "u1", ExpiresAt: past}, {URL: "u2", ExpiresAt: future}},
			wantCall: 2,
		},
		{
			name:     "重取后仍过期则报错",
			results:  []kugou.AudioSource{{URL: "u1", ExpiresAt: past}, {URL: "u2", ExpiresAt: past}},
			wantCall: 2,
			wantErr:  kugou.ErrURLExpired,
		},
		{
			name:     "网络错误不重试",
			results:  []kugou.AudioSource{{}},
			errs:     []error{kugou.ErrNetwork},
			wantCall: 1,
			wantErr:  kugou.ErrNetwork,
		},
		{
			name:     "有效地址只取一次",
			results:  []kugou.AudioSource{{URL: "u1", ExpiresAt: future}},
			wantCall: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			calls := 0
			q := NewQueue(
				WithClock(func() time.Time { return now }),
				WithSource(func(context.Context, kugou.Song) (kugou.AudioSource, error) {
					mu.Lock()
					i := calls
					calls++
					mu.Unlock()
					var err error
					if i < len(tc.errs) {
						err = tc.errs[i]
					}
					src := kugou.AudioSource{}
					if i < len(tc.results) {
						src = tc.results[i]
					}
					return src, err
				}),
				WithPlay(func(context.Context, kugou.Song, kugou.AudioSource) error { return nil }),
			)
			q.Replace(testSongs("a"))
			err := q.PlayCurrent(context.Background())
			if tc.wantErr == nil && err != nil {
				t.Fatalf("err = %v", err)
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			mu.Lock()
			got := calls
			mu.Unlock()
			if got != tc.wantCall {
				t.Fatalf("取链次数 = %d, want %d", got, tc.wantCall)
			}
		})
	}
}

func TestQueuePrefetchCancelAndSingleflight(t *testing.T) {
	t.Run("ctx 取消立即返回", func(t *testing.T) {
		q := NewQueue(WithSource(func(ctx context.Context, _ kugou.Song) (kugou.AudioSource, error) {
			<-ctx.Done()
			return kugou.AudioSource{}, ctx.Err()
		}))
		q.Replace(testSongs("a", "b"))
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := q.PrefetchNext(ctx)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	})

	t.Run("并发预取同一首只取链一次", func(t *testing.T) {
		gate := make(chan struct{})
		var mu sync.Mutex
		calls := 0
		q := NewQueue(WithSource(func(ctx context.Context, _ kugou.Song) (kugou.AudioSource, error) {
			mu.Lock()
			calls++
			mu.Unlock()
			select {
			case <-gate:
				return kugou.AudioSource{URL: "u", ExpiresAt: time.Now().Add(time.Hour)}, nil
			case <-ctx.Done():
				return kugou.AudioSource{}, ctx.Err()
			}
		}))
		q.Replace(testSongs("a", "b"))

		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i := 0; i < 2; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				_, errs[i] = q.PrefetchNext(context.Background())
			}(i)
		}

		// 等第一个调用进入取链后，第二个应当只等待；取消第二个的等待不影响第一个。
		deadline := time.Now().Add(time.Second)
		for {
			mu.Lock()
			n := calls
			mu.Unlock()
			if n >= 1 || time.Now().After(deadline) {
				break
			}
			time.Sleep(time.Millisecond)
		}
		close(gate)
		wg.Wait()

		mu.Lock()
		got := calls
		mu.Unlock()
		if got != 1 {
			t.Fatalf("并发预取取链次数 = %d, want 1", got)
		}
		for i, err := range errs {
			if err != nil {
				t.Fatalf("调用 %d err = %v", i, err)
			}
		}
	})
}

func TestQueueConcurrentAccess(t *testing.T) {
	src := func(_ context.Context, s kugou.Song) (kugou.AudioSource, error) {
		return kugou.AudioSource{URL: "u:" + s.Hash, ExpiresAt: time.Now().Add(time.Hour)}, nil
	}
	q := NewQueue(
		WithSource(src),
		WithPlay(func(context.Context, kugou.Song, kugou.AudioSource) error { return nil }),
		WithStop(func() {}),
	)
	q.Replace(testSongs("a", "b", "c", "d", "e"))

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				switch (g + i) % 10 {
				case 0:
					_ = q.List()
				case 1:
					_ = q.Len()
				case 2:
					_, _ = q.Current()
					_, _ = q.PeekNext()
				case 3:
					q.Next()
				case 4:
					q.Prev()
				case 5:
					q.SetShuffle(i%2 == 0)
				case 6:
					q.Add(kugou.Song{Hash: "add-" + string(rune('a'+g))})
				case 7:
					q.InsertNext(kugou.Song{Hash: "ins-" + string(rune('a'+g))})
				case 8:
					if q.Len() > 0 {
						q.Remove(i % q.Len())
					}
				case 9:
					_, _ = q.PrefetchNext(context.Background())
				}
			}
		}(g)
	}
	wg.Wait()

	if got := len(q.List()); got != q.Len() {
		t.Fatalf("List 长度 = %d, Len = %d", got, q.Len())
	}
}

func reverse(xs []string) []string {
	out := make([]string, len(xs))
	for i := range xs {
		out[i] = xs[len(xs)-1-i]
	}
	return out
}

func indexOfHash(xs []string, h string) int {
	for i, x := range xs {
		if x == h {
			return i
		}
	}
	return -1
}
