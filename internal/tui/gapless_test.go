package tui

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/config"
	"github.com/rinnki-L/kgo-tui/internal/kugou"
	"github.com/rinnki-L/kgo-tui/internal/player"
)

// gaplessFake 在 player.Fake 之上模拟引擎的跨曲目边界与可选窄接口。
type gaplessFake struct {
	*player.Fake
	mu sync.Mutex

	seq        uint64
	ready      bool
	reason     string
	state      player.PlayerState
	setNextErr error

	setNextCalls    int
	lastNextSrc     kugou.AudioSource
	setGaplessCalls []bool
	loads           int
}

func newGaplessFake() *gaplessFake {
	return &gaplessFake{Fake: player.NewFake()}
}

func (f *gaplessFake) Load(ctx context.Context, src kugou.AudioSource) error {
	f.mu.Lock()
	f.loads++
	f.mu.Unlock()
	return f.Fake.Load(ctx, src)
}

func (f *gaplessFake) State() player.PlayerState {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state
}

func (f *gaplessFake) SetGapless(on bool) {
	f.mu.Lock()
	f.setGaplessCalls = append(f.setGaplessCalls, on)
	f.mu.Unlock()
}

func (f *gaplessFake) SetNext(_ context.Context, src kugou.AudioSource) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.setNextCalls++
	f.lastNextSrc = src
	if f.setNextErr != nil {
		f.reason = "预备下一首失败：" + f.setNextErr.Error()
		return f.setNextErr
	}
	f.ready = true
	return nil
}

func (f *gaplessFake) NextReady() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ready
}

func (f *gaplessFake) NextReason() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reason
}

func (f *gaplessFake) TrackSeq() uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.seq
}

func (f *gaplessFake) advance() {
	f.mu.Lock()
	f.seq++
	f.mu.Unlock()
}

func (f *gaplessFake) loadCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.loads
}

func (f *gaplessFake) lastGapless() (bool, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.setGaplessCalls) == 0 {
		return false, false
	}
	return f.setGaplessCalls[len(f.setGaplessCalls)-1], true
}

func gaplessSongs() []kugou.Song {
	return []kugou.Song{
		{Hash: "a", Title: "A", Artists: []string{"歌手"}},
		{Hash: "b", Title: "B", Artists: []string{"歌手"}},
		{Hash: "c", Title: "C", Artists: []string{"歌手"}},
	}
}

func gaplessModel(t *testing.T, pb player.Playback, q *player.Queue, source player.SourceFunc) Model {
	t.Helper()
	opts := []Option{
		WithAPI(newWaveAPI(1, 1)),
		WithAuthState(true),
		WithImageCache(nil),
		WithQueue(q),
	}
	if source != nil {
		opts = append(opts, WithQueueSource(source))
	}
	m := New(pb, opts...)
	if source != nil {
		m.prepareQueue()
	}
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	return next.(Model)
}

func TestGaplessPrefetchAfterPlayCallsSetNext(t *testing.T) {
	pb := newGaplessFake()
	q := player.NewQueue()
	songs := gaplessSongs()
	q.Replace(songs)

	var fetched []string
	source := func(_ context.Context, song kugou.Song) (kugou.AudioSource, error) {
		fetched = append(fetched, song.Hash)
		return kugou.AudioSource{URL: "https://example.test/" + song.Hash + ".mp3", Format: "mp3"}, nil
	}
	m := gaplessModel(t, pb, q, source)
	m.nowSong = songs[0]
	m.nowPlaying = songs[0].Hash

	cmd := m.onPlayResult(playResultMsg{gen: m.playGen, song: songs[0]})
	m = execCmd(t, m, cmd)

	if pb.setNextCalls != 1 {
		t.Fatalf("SetNext 调用 = %d, want 1", pb.setNextCalls)
	}
	if !strings.Contains(pb.lastNextSrc.URL, "/b.mp3") {
		t.Fatalf("预载地址 = %q, want 下一首 b", pb.lastNextSrc.URL)
	}
	if len(fetched) != 1 || fetched[0] != "b" {
		t.Fatalf("取链顺序 = %v, want [b]", fetched)
	}
	if q.Index() != 0 {
		t.Fatalf("预载不应推进队列，idx = %d", q.Index())
	}
}

func TestGaplessNaturalEndAdvancesQueueWithoutLoad(t *testing.T) {
	pb := newGaplessFake()
	q := player.NewQueue()
	songs := gaplessSongs()
	q.Replace(songs)
	m := gaplessModel(t, pb, q, nil)
	m.nowPlaying = songs[0].Hash
	m.nowSong = songs[0]

	// 引擎在采样边界自行接管下一首：TrackSeq +1，状态仍是播放。
	pb.advance()
	pb.mu.Lock()
	pb.state = player.PlayerState{Status: player.StatusPlaying, Duration: 3 * time.Minute}
	pb.mu.Unlock()
	lyricGen, coverGen := m.lyricGen, m.coverGen

	cmd := m.pollTrackEnd()
	if cmd == nil {
		t.Fatal("TrackSeq 变化应产生刷新命令")
	}
	if q.Index() != 1 {
		t.Fatalf("队列应推进到下一首，idx = %d", q.Index())
	}
	if m.nowSong.Hash != songs[1].Hash || m.nowPlaying != songs[1].Hash {
		t.Fatalf("显示未刷新：nowSong=%q nowPlaying=%q", m.nowSong.Hash, m.nowPlaying)
	}
	if m.lyricGen == lyricGen || m.coverGen == coverGen {
		t.Fatal("切歌应刷新歌词与封面代次")
	}
	if pb.loadCount() != 0 {
		t.Fatalf("无缝推进不应重新 Load，Load 次数 = %d", pb.loadCount())
	}

	// 同一代次再轮询不得重复推进。
	m.pollTrackEnd()
	if q.Index() != 1 {
		t.Fatalf("重复轮询推进了队列，idx = %d", q.Index())
	}
}

func TestGaplessNextReadyAdvanceOnlyOnce(t *testing.T) {
	pb := newGaplessFake()
	q := player.NewQueue()
	songs := gaplessSongs()
	q.Replace(songs)
	m := gaplessModel(t, pb, q, nil)
	m.nowPlaying = songs[0].Hash
	m.nowSong = songs[0]
	m.lastPlayer = player.PlayerState{Status: player.StatusPlaying}
	pb.mu.Lock()
	pb.ready = true
	pb.state = player.PlayerState{Status: player.StatusPaused, Duration: 3 * time.Minute, Position: 3 * time.Minute}
	pb.mu.Unlock()

	m.pollTrackEnd()
	if q.Index() != 1 {
		t.Fatalf("NextReady 为真时应推进队列，idx = %d", q.Index())
	}
	if pb.loadCount() != 0 {
		t.Fatalf("NextReady 推进不应重新 Load，Load 次数 = %d", pb.loadCount())
	}

	// 引擎随后确认接管，TrackSeq 变化只确认，不再次推进。
	pb.advance()
	pb.mu.Lock()
	pb.ready = false
	pb.state = player.PlayerState{Status: player.StatusPlaying, Duration: 3 * time.Minute}
	pb.mu.Unlock()
	m.pollTrackEnd()
	if q.Index() != 1 {
		t.Fatalf("TrackSeq 确认时重复推进了队列，idx = %d", q.Index())
	}
}

func TestGaplessPrefetchFailureFallsBackReadably(t *testing.T) {
	pb := newGaplessFake()
	pb.setNextErr = errors.New("格式不兼容")
	q := player.NewQueue()
	songs := gaplessSongs()
	q.Replace(songs)
	source := func(_ context.Context, song kugou.Song) (kugou.AudioSource, error) {
		return kugou.AudioSource{URL: "https://example.test/" + song.Hash + ".mp3", Format: "mp3"}, nil
	}
	m := gaplessModel(t, pb, q, source)
	m.nowSong = songs[0]
	m.nowPlaying = songs[0].Hash

	cmd := m.prefetchNextCmd()
	m = execCmd(t, m, cmd)
	if !strings.Contains(m.status, "无法无缝衔接") || !strings.Contains(m.status, "格式不兼容") {
		t.Fatalf("预载失败缺少可读原因：%q", m.status)
	}
	if !strings.Contains(m.status, "当前播放不受影响") {
		t.Fatalf("预载失败应说明当前播放不受影响：%q", m.status)
	}
	if m.nowPlaying != songs[0].Hash || q.Index() != 0 {
		t.Fatalf("预载失败不应改变当前播放/队列：now=%q idx=%d", m.nowPlaying, q.Index())
	}
	if pb.loadCount() != 0 {
		t.Fatalf("预载失败不应重新 Load，Load 次数 = %d", pb.loadCount())
	}
}

func TestGaplessFormatFallbackShowsReasonAndReloads(t *testing.T) {
	pb := newGaplessFake()
	q := player.NewQueue()
	songs := gaplessSongs()
	q.Replace(songs)
	source := func(_ context.Context, song kugou.Song) (kugou.AudioSource, error) {
		return kugou.AudioSource{URL: "https://example.test/" + song.Hash + ".mp3", Format: "mp3"}, nil
	}
	m := gaplessModel(t, pb, q, source)
	m.nowPlaying = songs[0].Hash
	m.nowSong = songs[0]
	m.lastPlayer = player.PlayerState{Status: player.StatusPlaying}
	pb.mu.Lock()
	pb.reason = "下一首 44100Hz/2 声道与当前 48000Hz/2 声道不同，已回退为常规切歌"
	pb.state = player.PlayerState{Status: player.StatusPaused, Duration: 3 * time.Minute, Position: 3 * time.Minute}
	pb.mu.Unlock()

	cmd := m.pollTrackEnd()
	if cmd == nil {
		t.Fatal("格式不兼容时应回退到常规切歌命令")
	}
	if !strings.Contains(m.status, "44100Hz") || !strings.Contains(m.status, "常规切歌") {
		t.Fatalf("回退状态缺少原因：%q", m.status)
	}
	if m.nowSong.Hash != songs[1].Hash {
		t.Fatalf("回退也应显示下一首，nowSong=%q", m.nowSong.Hash)
	}
	if pb.loadCount() != 0 {
		t.Fatalf("命令执行前不应 Load，Load 次数 = %d", pb.loadCount())
	}

	m = execCmd(t, m, cmd)
	if pb.loadCount() != 1 {
		t.Fatalf("常规回退应重新 Load 一次，Load 次数 = %d", pb.loadCount())
	}
	if m.nowPlaying != songs[1].Hash {
		t.Fatalf("回退起播后 nowPlaying = %q, want b", m.nowPlaying)
	}
}

func TestGaplessSettingDefaultsAndToggle(t *testing.T) {
	store := &staticStore{load: config.DefaultSettings()}
	pb := newGaplessFake()
	m := openEqualizer(t, 120, 40, store, pb)
	if m.settings.Gapless != true {
		t.Fatalf("旧配置默认无缝衔接 = %v, want true", m.settings.Gapless)
	}
	if on, ok := pb.lastGapless(); !ok || !on {
		t.Fatalf("构造时应应用 gapless=true：%v ok=%v", on, ok)
	}

	m = settingsCursorTo(t, m, settingsGaplessRow)
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = next
	if m.settings.Gapless {
		t.Fatal("Enter 后无缝衔接应关闭")
	}
	if on, ok := pb.lastGapless(); !ok || on {
		t.Fatalf("切换后应立即 SetGapless(false)：%v ok=%v", on, ok)
	}
	if !strings.Contains(m.status, "无缝衔接：关") {
		t.Fatalf("状态未说明开关：%q", m.status)
	}
	m = execCmd(t, m, cmd)
	if store.saved == nil || store.saved.Gapless {
		t.Fatalf("gapless=false 未持久化：%+v", store.saved)
	}
	if !strings.Contains(plainContent(m.View()), "‹ 关 ›") {
		t.Fatalf("设置页未显示 gapless 关闭\n%s", plainContent(m.View()))
	}
}

func TestGaplessOldFakePathNoPanic(t *testing.T) {
	q := player.NewQueue()
	q.Replace(gaplessSongs())
	m := gaplessModel(t, player.NewFake(), q, nil)
	m.nowSong = gaplessSongs()[0]
	m.nowPlaying = gaplessSongs()[0].Hash

	if m.prefetchNextCmd() != nil {
		t.Fatal("没有 SetNext 的旧 Fake 不应产生预载命令")
	}
	if m.applyGapless() {
		t.Fatal("没有 SetGapless 的旧 Fake 不应报告支持")
	}
	m.pollTrackEnd()
	m.fallbackReason()

	m, _ = press(t, m, keyPress('7', "7"))
	m = settingsCursorTo(t, m, settingsGaplessRow)
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = execCmd(t, next, cmd)
	if !strings.Contains(m.status, "不支持") {
		t.Fatalf("旧 Fake 切换开关应提示不支持：%q", m.status)
	}
}
