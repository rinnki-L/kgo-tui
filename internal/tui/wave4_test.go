package tui

import (
	"context"
	"image"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
	"github.com/rinnki-L/kgo-tui/internal/kugou/fake"
	"github.com/rinnki-L/kgo-tui/internal/player"
)

// runCmds 执行命令并递归处理 Update 返回的后续命令；跳过 tick，
// 避免测试里启动永不停止的帧链。
func runCmds(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	if cmd == nil {
		return m
	}
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, sub := range batch {
			m = runCmds(t, m, sub)
		}
		return m
	}
	if _, ok := msg.(tickMsg); ok {
		return m
	}
	next, follow := m.Update(msg)
	out, ok := next.(Model)
	if !ok {
		t.Fatalf("Update 返回非 Model：%T", next)
	}
	return runCmds(t, out, follow)
}

func playFromDaily(t *testing.T, m Model) Model {
	t.Helper()
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	return runCmds(t, next, cmd)
}

func queuePage(t *testing.T, m Model) Model {
	t.Helper()
	next, _ := press(t, m, keyPress('6', "6"))
	return next
}

// armFailAPI 让指定 Hash 的取链失败，用于验证失败不自动跳歌。
type armFailAPI struct {
	*fake.API
	mu       sync.Mutex
	failHash string
}

func (a *armFailAPI) arm(hash string) {
	a.mu.Lock()
	a.failHash = hash
	a.mu.Unlock()
}

func (a *armFailAPI) SongURL(ctx context.Context, song kugou.Song, q kugou.Quality) (kugou.AudioSource, error) {
	a.mu.Lock()
	fail := a.failHash != "" && song.Hash == a.failHash
	a.mu.Unlock()
	if fail {
		return kugou.AudioSource{}, kugou.ErrNoCopyright
	}
	return a.API.SongURL(ctx, song, q)
}

func TestQueuePageMirrorsPlayerQueue(t *testing.T) {
	m := loadedDaily(t, 120, 40, fake.New())
	m = playFromDaily(t, m)
	m = queuePage(t, m)

	if m.Page() != PageQueue {
		t.Fatalf("page = %v, want 播放队列", m.Page())
	}
	if m.listCount() != 2 || m.queue.Len() != 2 {
		t.Fatalf("队列页数量 = %d, queue.Len = %d, want 2", m.listCount(), m.queue.Len())
	}
	if m.queue.Index() != 0 || m.nowPlaying != "fake-hash-1" {
		t.Fatalf("当前项 index=%d nowPlaying=%q", m.queue.Index(), m.nowPlaying)
	}
	frame := plainContent(m.View())
	if !strings.Contains(frame, "共 2 首") {
		t.Fatalf("队列页缺少总数\n%s", frame)
	}
	if !strings.Contains(frame, "♪") {
		t.Fatalf("队列页缺少当前项标记\n%s", frame)
	}
	if !strings.Contains(m.status, "当前第 1 首") {
		t.Fatalf("队列状态 = %q", m.status)
	}
}

func TestQueueInsertNextMovesExisting(t *testing.T) {
	api := fake.New()
	api.Songs = append(api.Songs, kugou.Song{
		Hash: "fake-hash-3", Title: "示例歌曲三", Artists: []string{"示例歌手"},
		Duration: 3 * time.Minute,
	})
	m := loadedDaily(t, 120, 40, api)
	m = playFromDaily(t, m)
	m = queuePage(t, m)
	m, _ = press(t, m, keyPress(tea.KeyDown, ""))
	m, _ = press(t, m, keyPress(tea.KeyDown, ""))
	m, _ = press(t, m, keyPress('a', "a"))

	got := m.queue.List()
	if len(got) != 3 {
		t.Fatalf("插队后队列长度 = %d, want 3（不能重复）", len(got))
	}
	want := []string{"fake-hash-1", "fake-hash-3", "fake-hash-2"}
	for i, h := range want {
		if got[i].Hash != h {
			t.Fatalf("插队后顺序 = %v, want %v", hashes(got), want)
		}
	}
	if m.queue.Index() != 0 {
		t.Fatalf("插队不应移动当前项，index = %d", m.queue.Index())
	}
}

func hashes(songs []kugou.Song) []string {
	out := make([]string, len(songs))
	for i, s := range songs {
		out[i] = s.Hash
	}
	return out
}

func TestRemoveCurrentLeavesNextPending(t *testing.T) {
	m := loadedDaily(t, 120, 40, fake.New())
	m = playFromDaily(t, m)
	m = queuePage(t, m)
	before := m.playback.State()
	if before.Status != player.StatusPlaying {
		t.Fatalf("前置状态 = %v, want playing", before.Status)
	}

	next, cmd := press(t, m, keyPress('x', "x"))
	m = runCmds(t, next, cmd)
	if m.queue.Len() != 1 {
		t.Fatalf("移除后队列 = %d 首", m.queue.Len())
	}
	cur, ok := m.queue.Current()
	if !ok || cur.Hash != "fake-hash-2" {
		t.Fatalf("移除当前项后待播 = %+v, ok=%v, want fake-hash-2", cur, ok)
	}
	if m.nowPlaying != "" {
		t.Fatalf("移除当前项后不应显示正在播放：%q", m.nowPlaying)
	}
	if st := m.playback.State(); st.Status == player.StatusPlaying {
		t.Fatalf("移除当前项后播放器不应仍在播放：%v", st.Status)
	}
	if !strings.Contains(m.status, "已移除当前曲目") || !strings.Contains(m.status, "下一首待播") {
		t.Fatalf("移除状态 = %q", m.status)
	}
	if strings.Contains(plainContent(m.View()), "正在播放 ·") {
		t.Fatalf("移除当前项后 UI 出现“正在播放”状态\n%s", plainContent(m.View()))
	}

	// Enter 从待播项继续。
	next, cmd = press(t, m, keyPress(tea.KeyEnter, ""))
	m = runCmds(t, next, cmd)
	if m.nowPlaying != "fake-hash-2" {
		t.Fatalf("继续播放后 nowPlaying = %q", m.nowPlaying)
	}
}

func TestNaturalTrackEndAdvancesOnce(t *testing.T) {
	m := loadedDaily(t, 120, 40, fake.New())
	m = playFromDaily(t, m)
	m.lastPlayer = m.playback.State()
	_ = m.playback.Seek(m.playback.State().Duration)

	next, cmd := m.Update(tickMsg{seq: m.tickSeq})
	m = next.(Model)
	m = runCmds(t, m, cmd)

	if m.nowPlaying != "fake-hash-2" {
		t.Fatalf("自然播完后 nowPlaying = %q, want fake-hash-2", m.nowPlaying)
	}
	if m.queue.Index() != 1 {
		t.Fatalf("自然播完后队列索引 = %d, want 1", m.queue.Index())
	}
	if !strings.Contains(m.status, "正在播放：示例歌曲二") {
		t.Fatalf("状态 = %q", m.status)
	}
}

func TestTrackEndFailureDoesNotSkipAgain(t *testing.T) {
	api := &armFailAPI{API: fake.New()}
	api.arm("fake-hash-2")
	m := loadedDaily(t, 120, 40, api)
	m = playFromDaily(t, m)
	m.lastPlayer = m.playback.State()
	_ = m.playback.Seek(m.playback.State().Duration)

	next, cmd := m.Update(tickMsg{seq: m.tickSeq})
	m = next.(Model)
	m = runCmds(t, m, cmd)

	if m.queue.Index() != 1 {
		t.Fatalf("失败后队列索引 = %d, want 1（只推进一首）", m.queue.Index())
	}
	if m.nowPlaying != "" {
		t.Fatalf("失败不应标记正在播放：%q", m.nowPlaying)
	}
	if !strings.Contains(m.status, "下一首播放失败") || !strings.Contains(m.status, "无版权") {
		t.Fatalf("失败状态 = %q", m.status)
	}
	if strings.Contains(m.status, "正在播放") {
		t.Fatalf("失败后状态仍显示正在播放：%q", m.status)
	}
}

func TestImmersiveLyricCurrentAndWordHighlight(t *testing.T) {
	m := newSized(t, 120, 40)
	m.immersive = true
	m.lyric = lyricState{
		key: "k",
		lines: []kugou.LyricLine{
			{Start: 0, End: 4 * time.Second, Text: "第一行"},
			{Start: 4 * time.Second, End: 8 * time.Second, Text: "夜色",
				Words: []kugou.LyricWord{
					{Start: 4 * time.Second, Dur: time.Second, Text: "夜"},
					{Start: 5 * time.Second, Dur: time.Second, Text: "色"},
				}},
			{Start: 8 * time.Second, End: 12 * time.Second, Text: "第三行"},
		},
	}
	m.lyricGen = 1

	if idx := currentLyricIndex(m.lyric.lines, 1500*time.Millisecond); idx != 0 {
		t.Fatalf("1.5s 当前行 = %d, want 0", idx)
	}
	if idx := currentLyricIndex(m.lyric.lines, 5500*time.Millisecond); idx != 1 {
		t.Fatalf("5.5s 当前行 = %d, want 1", idx)
	}
	if idx := currentLyricIndex(m.lyric.lines, 10*time.Second); idx != 2 {
		t.Fatalf("10s 当前行 = %d, want 2", idx)
	}

	line := m.renderLyricLine(m.lyric.lines[1], 4500*time.Millisecond, true)
	if strings.Contains(line, "第一行") || !strings.Contains(line, "夜") || !strings.Contains(line, "色") {
		t.Fatalf("逐字行 = %q", line)
	}
	if !strings.Contains(line, "\x1b[") {
		t.Fatalf("逐字高亮应带样式：%q", line)
	}

	window := ansiSGR.ReplaceAllString(strings.Join(m.immersiveLyricLines(5, 5500*time.Millisecond), "\n"), "")
	if !strings.Contains(window, "夜色") {
		t.Fatalf("沉浸歌词窗口缺少当前行\n%s", window)
	}
}

func TestImmersiveExitKeysDoNotQuit(t *testing.T) {
	for _, key := range []tea.KeyPressMsg{
		keyPress('q', "q"),
		keyPress(tea.KeyEsc, ""),
		keyPress('i', "i"),
	} {
		m := newSized(t, 120, 40)
		m.immersive = true
		next, cmd := press(t, m, key)
		m = next
		if m.immersive {
			t.Fatalf("%q 应退出沉浸页", key.String())
		}
		if cmd != nil && func() bool { _, ok := cmd().(tea.QuitMsg); return ok }() {
			t.Fatalf("%q 不应直接退出程序", key.String())
		}
		if len(m.modals) != 0 {
			t.Fatalf("%q 不应弹退出确认，modals=%d", key.String(), len(m.modals))
		}
	}
}

func TestCoverMsgGeneration(t *testing.T) {
	m := newSized(t, 120, 40)
	key := "url|64|64"
	m.cover = coverState{key: key, loading: true}
	m.coverGen = 7
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))

	m.onCoverMsg(coverResultMsg{gen: 6, key: key, img: img})
	if !m.cover.loading || m.cover.img != nil {
		t.Fatal("过期封面结果应丢弃")
	}
	m.onCoverMsg(coverResultMsg{gen: 7, key: key, img: img})
	if m.cover.loading || m.cover.img == nil || m.cover.err != nil {
		t.Fatalf("当前代次封面未落地：%+v", m.cover)
	}

	m.cover = coverState{key: key, img: img}
	m.immersive = true
	v := m.View()
	if len(v.Images) != 1 || v.Images[0].Image != img {
		t.Fatalf("View.Images = %+v, want 1 张已缓存封面", v.Images)
	}

	staleImg := image.NewRGBA(image.Rect(0, 0, 8, 8))
	m.cover = coverState{key: "other|1|1", img: staleImg}
	if imgs := m.viewImages(); len(imgs) != 1 || imgs[0].Key != "other|1|1" {
		t.Fatalf("viewImages = %+v", imgs)
	}
}

func TestSpectrumFixedLengthAndWidthBudget(t *testing.T) {
	values := spectrumValues(player.NewFake())
	if len(values) != player.SpectrumBars {
		t.Fatalf("频谱长度 = %d, want %d", len(values), player.SpectrumBars)
	}
	if got := spectrumBarCount(1000); got != 64 {
		t.Fatalf("宽屏柱数 = %d, want 64", got)
	}
	if got := spectrumBarCount(30); got < 1 || got > 15 {
		t.Fatalf("30 列柱数 = %d", got)
	}
	if got := spectrumBarCount(200); got*2 > 200 {
		t.Fatalf("柱数 %d 超出可用宽度", got)
	}
	if drawSpectrum(40, make([]float32, 64)) != "" {
		t.Fatal("无数据时不应画频谱")
	}
}

func TestQueueAndImmersiveSnapshots(t *testing.T) {
	queue := loadedDaily(t, 120, 40, fake.New())
	queue = playFromDaily(t, queue)
	queue = queuePage(t, queue)
	queueSnapshot(t, "queue-120x40", queue)

	small := loadedDaily(t, 60, 24, fake.New())
	small = playFromDaily(t, small)
	small = queuePage(t, small)
	queueSnapshot(t, "queue-60x24", small)

	imm := newSized(t, 120, 40)
	imm.nowSong = kugou.Song{
		Hash: "demo", Title: "沉浸示例曲目", Artists: []string{"示例歌手"},
		Album: "示例专辑", Duration: 3*time.Minute + 45*time.Second,
	}
	imm.immersive = true
	imm.lyric = lyricState{
		key: "demo",
		lines: []kugou.LyricLine{
			{Start: 0, End: 3 * time.Second, Text: "前面一行"},
			{Start: 3 * time.Second, End: 7 * time.Second, Text: "当前歌词行"},
			{Start: 7 * time.Second, End: 10 * time.Second, Text: "后面一行"},
		},
	}
	_ = imm.playback.Seek(4 * time.Second)
	_ = imm.playback.Pause()
	imu := imm
	queueSnapshot(t, "immersive-120x40", imu)

	imm2 := newSized(t, 60, 24)
	imm2.nowSong = imm.nowSong
	imm2.immersive = true
	imm2.lyric = imm.lyric
	_ = imm2.playback.Seek(4 * time.Second)
	_ = imm2.playback.Pause()
	queueSnapshot(t, "immersive-60x24", imm2)
}

func queueSnapshot(t *testing.T, name string, m Model) {
	t.Helper()
	got := plainContent(m.View())
	path := filepath.Join("testdata", "golden", name+".txt")
	if *updateGolden {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		if err := os.WriteFile(path, []byte(got+"\n"), 0o644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
	}
	wantBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取快照失败（用 -update 生成）: %v", err)
	}
	want := strings.TrimSuffix(string(wantBytes), "\n")
	if got != want {
		t.Fatalf("快照不一致\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

func TestQueueShufflePreservesOriginalOrder(t *testing.T) {
	api := fake.New()
	api.Songs = append(api.Songs, kugou.Song{Hash: "fake-hash-3", Title: "示例歌曲三", Duration: 3 * time.Minute})
	m := loadedDaily(t, 120, 40, api)
	m = playFromDaily(t, m)
	before := hashes(m.queue.List())

	m, _ = press(t, m, keyPress('s', "s"))
	if !m.queue.Shuffle() {
		t.Fatal("随机开关应同步到真实队列")
	}
	if got := hashes(m.queue.List()); strings.Join(got, ",") != strings.Join(before, ",") {
		t.Fatalf("随机开启不应改变原序：%v, want %v", got, before)
	}
	cur, _ := m.queue.Current()

	m, _ = press(t, m, keyPress('s', "s"))
	if m.queue.Shuffle() {
		t.Fatal("再次按 s 应关闭随机")
	}
	if got := hashes(m.queue.List()); strings.Join(got, ",") != strings.Join(before, ",") {
		t.Fatalf("关闭随机后原序 = %v, want %v", got, before)
	}
	if after, ok := m.queue.Current(); !ok || after.Hash != cur.Hash {
		t.Fatalf("关闭随机后当前曲 = %+v, want %s", after, cur.Hash)
	}
}

func TestQueueJumpSourceReturnsToDaily(t *testing.T) {
	m := loadedDaily(t, 120, 40, fake.New())
	m = playFromDaily(t, m)
	m = queuePage(t, m)
	m, _ = press(t, m, keyPress('g', "g"))
	if m.Page() != PageDaily {
		t.Fatalf("g 后 page = %v, want 每日推荐", m.Page())
	}
	if !strings.Contains(m.status, "队列来源") {
		t.Fatalf("来源状态 = %q", m.status)
	}
}

func TestImmersiveHitRegionsCoverProgressAndPlay(t *testing.T) {
	m := newSized(t, 120, 40)
	m.immersive = true
	var kinds = map[hitKind]bool{}
	for _, r := range m.hitRegions() {
		kinds[r.kind] = true
	}
	for _, want := range []hitKind{hitProgress, hitPlayPause, hitRightPane} {
		if !kinds[want] {
			t.Fatalf("沉浸页缺少命中区 %v：%+v", want, m.hitRegions())
		}
	}
}

func TestQueueEmptyStateGuidesNextStep(t *testing.T) {
	m := newSized(t, 120, 40)
	m = queuePage(t, m)
	frame := plainContent(m.View())
	if !strings.Contains(frame, "播放队列为空") || !strings.Contains(frame, "去每日推荐按 Enter 播放") {
		t.Fatalf("队列空态缺少下一步\n%s", frame)
	}
	if !strings.Contains(m.status, "队列为空") {
		t.Fatalf("队列空态状态 = %q", m.status)
	}
}

func TestLyricMsgGenerationDropsStale(t *testing.T) {
	m := newSized(t, 120, 40)
	m.lyricGen = 3
	m.lyric = lyricState{key: "new", loading: true}
	m.onLyricMsg(lyricMsg{gen: 2, key: "old", lines: []kugou.LyricLine{{Text: "旧"}}})
	if len(m.lyric.lines) != 0 || !m.lyric.loading {
		t.Fatal("过期歌词应丢弃")
	}
	m.onLyricMsg(lyricMsg{gen: 3, key: "new", lines: []kugou.LyricLine{{Text: "新"}}})
	if m.lyric.loading || len(m.lyric.lines) != 1 || m.lyric.lines[0].Text != "新" {
		t.Fatalf("当前代次歌词未落地：%+v", m.lyric)
	}
	if _, ok := m.lyrics["new"]; !ok {
		t.Fatal("成功的歌词应写入内存缓存")
	}
}
