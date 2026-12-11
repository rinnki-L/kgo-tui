package tui

import (
	"context"
	"image"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
	"github.com/rinnki-L/kgo-tui/internal/kugou/fake"
	"github.com/rinnki-L/kgo-tui/internal/player"
)

// spectrumPlayback 在假播放器上注入定长频谱，测试不依赖声卡或网络。
type spectrumPlayback struct {
	*player.Fake
	values []float32
}

func (p *spectrumPlayback) Spectrum() []float32 {
	out := make([]float32, len(p.values))
	copy(out, p.values)
	return out
}

func demoSpectrum() []float32 {
	values := make([]float32, player.SpectrumBars)
	for i := range values {
		v := 0.18 + 0.78*math.Abs(math.Sin(float64(i)*0.37))
		if i%7 == 0 {
			v *= 0.35
		}
		values[i] = float32(v)
	}
	return values
}

func newSpectrumSized(t *testing.T, w, h int, values []float32) Model {
	t.Helper()
	pb := &spectrumPlayback{Fake: player.NewFake(), values: values}
	m := New(pb)
	next, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	out, ok := next.(Model)
	if !ok {
		t.Fatalf("Update 返回非 Model %T", next)
	}
	return out
}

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

	imm := newSpectrumSized(t, 120, 40, demoSpectrum())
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
	_ = imm.playback.Play()
	_ = imm.playback.Seek(4 * time.Second)
	imm.nowPlaying = "demo"
	imm.captureSpectrumFrame()
	_ = imm.playback.Pause()
	imu := imm
	queueSnapshot(t, "immersive-120x40", imu)

	imm2 := newSpectrumSized(t, 60, 24, demoSpectrum())
	imm2.nowSong = imm.nowSong
	imm2.immersive = true
	imm2.lyric = imm.lyric
	_ = imm2.playback.Play()
	_ = imm2.playback.Seek(4 * time.Second)
	imm2.nowPlaying = "demo"
	imm2.captureSpectrumFrame()
	_ = imm2.playback.Pause()
	queueSnapshot(t, "immersive-60x24", imm2)
}

func TestImmersiveNarrowDegradedSnapshot(t *testing.T) {
	m := newSpectrumSized(t, 40, 15, demoSpectrum())
	m.nowSong = kugou.Song{
		Hash: "demo", Title: "窄屏示例", Artists: []string{"示例歌手"},
		Duration: 3 * time.Minute,
	}
	m.immersive = true
	m.lyric = lyricState{
		key: "demo",
		lines: []kugou.LyricLine{
			{Start: 0, End: 3 * time.Second, Text: "窄屏前面"},
			{Start: 3 * time.Second, End: 7 * time.Second, Text: "窄屏当前行"},
			{Start: 7 * time.Second, End: 10 * time.Second, Text: "窄屏后面"},
		},
	}
	_ = m.playback.Play()
	_ = m.playback.Seek(4 * time.Second)
	m.nowPlaying = "demo"
	m.captureSpectrumFrame()
	_ = m.playback.Pause()
	sc := m.immersiveScene()
	if sc.coverW != 0 || sc.coverH != 0 {
		t.Fatalf("40 列应隐藏封面：%dx%d", sc.coverW, sc.coverH)
	}
	if sc.lyricW < 30 {
		t.Fatalf("降级后歌词宽度 = %d，右栏应占满", sc.lyricW)
	}
	queueSnapshot(t, "immersive-degraded-40x15", m)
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
	m.lyric = lyricState{key: "k", lines: []kugou.LyricLine{
		{Start: 0, Text: "第一行"},
		{Start: 3 * time.Second, Text: "第二行"},
	}}
	var kinds = map[hitKind]bool{}
	for _, r := range m.hitRegions() {
		kinds[r.kind] = true
	}
	for _, want := range []hitKind{hitProgress, hitPlayPause, hitRightPane, hitLyricLine} {
		if !kinds[want] {
			t.Fatalf("沉浸页缺少命中区 %v：%+v", want, m.hitRegions())
		}
	}
}

func TestSpectrumUnitHeightMapsAmplitudeToRows(t *testing.T) {
	for _, tc := range []struct {
		v    float32
		rows int
		want int
	}{
		{0, 4, 0},
		{0.01, 4, 1},
		{0.25, 4, 8},
		{0.5, 4, 16},
		{1, 4, 32},
		{0.5, 6, 24},
	} {
		if got := spectrumUnitHeight(tc.v, tc.rows); got != tc.want {
			t.Fatalf("spectrumUnitHeight(%v,%d) = %d, want %d", tc.v, tc.rows, got, tc.want)
		}
	}
	units, n := spectrumUnitBars(8, 4, []float32{0, 0.25, 0.5, 1})
	if n != 4 {
		t.Fatalf("柱数 = %d, want 4", n)
	}
	want := []int{0, 8, 16, 32}
	for i := range want {
		if units[i] != want[i] {
			t.Fatalf("units[%d] = %d, want %d", i, units[i], want[i])
		}
	}
	grid := spectrumGrid(8, 4, []float32{0, 0.25, 0.5, 1})
	if len(grid) != 4 || len(grid[0]) != 8 {
		t.Fatalf("网格尺寸 = %dx%d, want 4x8", len(grid), len(grid[0]))
	}
	if grid[3][0] != ' ' || grid[3][1] != ' ' {
		t.Fatalf("零值柱不应画块：%q", string(grid[3]))
	}
	if grid[3][7] != '█' {
		t.Fatalf("满幅柱底行应为整块：%q", string(grid[3]))
	}
	if !strings.Contains(string(grid[2]), "█") || !strings.Contains(string(grid[1]), "█") {
		t.Fatalf("满幅柱应贯穿多行：\n%s\n%s", string(grid[1]), string(grid[2]))
	}
}

// spectrumTick 只处理一帧 tick，不启动后续帧链，测试可反复驱动频谱采集。
func spectrumTick(t *testing.T, m Model) Model {
	t.Helper()
	next, cmd := m.Update(tickMsg{seq: m.tickSeq})
	out, ok := next.(Model)
	if !ok {
		t.Fatalf("tick Update 返回非 Model：%T", next)
	}
	_ = cmd // 丢弃新 tick 链，避免测试里启动永不停止的定时器
	return out
}

func spectrumFrameLines(m Model) string {
	sc := m.immersiveScene()
	if sc.spectrumH <= 0 {
		return ""
	}
	return strings.Join(sc.lines[sc.spectrumY:sc.spectrumY+sc.spectrumH], "\n")
}

func altSpectrum() []float32 {
	values := make([]float32, player.SpectrumBars)
	for i := range values {
		values[i] = float32(0.16 + 0.7*math.Abs(math.Cos(float64(i)*0.51)))
	}
	return values
}

func TestImmersiveSpectrumFreezesOnPause(t *testing.T) {
	m := newSpectrumSized(t, 120, 40, demoSpectrum())
	m.nowSong = kugou.Song{Hash: "demo", Title: "暂停频谱", Duration: 3 * time.Minute}
	m.nowPlaying = "demo"
	m.immersive = true
	pb := m.playback.(*spectrumPlayback)
	if err := pb.Play(); err != nil {
		t.Fatalf("Play: %v", err)
	}

	m = spectrumTick(t, m)
	if len(m.spectrumFrame) == 0 {
		t.Fatal("播放中应采集到非空频谱帧")
	}
	frozen := spectrumFrameLines(m)
	if frozen == "" {
		t.Fatal("播放中应绘制频谱")
	}

	// 暂停后模拟播放器衰减到全零；连续多帧必须沿用暂停前最后一帧。
	if err := pb.Pause(); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	pb.values = make([]float32, player.SpectrumBars)
	for i := 0; i < 5; i++ {
		// 交替模拟全零与残留衰减帧：暂停后都不得覆盖冻结的最后一帧。
		if i%2 == 1 {
			decay := demoSpectrum()
			for j := range decay {
				decay[j] *= 0.05
			}
			pb.values = decay
		} else {
			pb.values = make([]float32, player.SpectrumBars)
		}
		m = spectrumTick(t, m)
		if got := spectrumFrameLines(m); got != frozen {
			t.Fatalf("暂停第 %d 帧频谱应冻结\n--- got ---\n%q\n--- want ---\n%q", i+1, got, frozen)
		}
		if !spectrumHasData(m.displaySpectrumValues()) {
			t.Fatalf("暂停第 %d 帧频谱不应清空", i+1)
		}
	}

	// 恢复播放后应接受新数据，而不是继续显示旧帧。
	pb.values = altSpectrum()
	if err := pb.Play(); err != nil {
		t.Fatalf("Play: %v", err)
	}
	m = spectrumTick(t, m)
	resumed := spectrumFrameLines(m)
	if resumed == "" {
		t.Fatal("恢复播放后应继续绘制频谱")
	}
	if resumed == frozen {
		t.Fatal("恢复播放后频谱应随新数据变化")
	}
}

func TestImmersiveSpectrumClearsOnTrackSwitch(t *testing.T) {
	m := newSpectrumSized(t, 120, 40, demoSpectrum())
	m.nowSong = kugou.Song{Hash: "old", Title: "旧曲", Duration: 3 * time.Minute}
	m.nowPlaying = "old"
	m.immersive = true
	pb := m.playback.(*spectrumPlayback)
	_ = pb.Play()
	m = spectrumTick(t, m)
	if spectrumFrameLines(m) == "" {
		t.Fatal("前置：旧曲应有频谱")
	}

	pb.values = make([]float32, player.SpectrumBars)
	_ = pb.Pause()
	m.clearMediaForSwitch()
	m.nowSong = kugou.Song{Hash: "new", Title: "新曲", Duration: 3 * time.Minute}
	m.nowPlaying = "new"
	m = spectrumTick(t, m)
	if got := spectrumFrameLines(m); got != "" {
		t.Fatalf("切歌后不应沿用旧曲频谱：\n%s", got)
	}
	if len(m.spectrumFrame) != 0 || m.spectrumFrameKey != "" {
		t.Fatalf("切歌后冻结帧应清空：len=%d key=%q", len(m.spectrumFrame), m.spectrumFrameKey)
	}
}

func TestImmersiveSpectrumEmptyWithoutTrack(t *testing.T) {
	m := newSpectrumSized(t, 120, 40, make([]float32, player.SpectrumBars))
	m.immersive = true
	m.nowPlaying = ""
	if got := spectrumFrameLines(m); got != "" {
		t.Fatalf("无曲目时频谱应为空：\n%s", got)
	}
}

func TestImmersiveSpectrumRowsScaleWithHeight(t *testing.T) {
	for _, tc := range []struct {
		h, want int
	}{
		{15, 4}, {24, 7}, {40, 12}, {60, 14}, {80, 14}, {12, 4},
	} {
		if got := immersiveSpectrumRows(tc.h); got != tc.want {
			t.Fatalf("immersiveSpectrumRows(%d) = %d, want %d", tc.h, got, tc.want)
		}
	}

	for _, tc := range []struct {
		w, h, floors int // floors：期望频谱至少达到的行数
	}{
		{120, 40, 10},
		{60, 24, 7},
		{40, 15, 4},
	} {
		m := newSpectrumSized(t, tc.w, tc.h, demoSpectrum())
		m.nowSong = kugou.Song{Hash: "demo", Title: "高度示例", Duration: 3 * time.Minute}
		m.nowPlaying = "demo"
		m.immersive = true
		sc := m.immersiveScene()
		if sc.spectrumH < tc.floors {
			t.Fatalf("%dx%d 频谱行数 = %d, want >= %d", tc.w, tc.h, sc.spectrumH, tc.floors)
		}
		if sc.lyricH < 3 {
			t.Fatalf("%dx%d 歌词窗口 = %d 行, want >= 3", tc.w, tc.h, sc.lyricH)
		}
		if sc.barY != tc.h-2 || sc.playY != tc.h-1 {
			t.Fatalf("%dx%d 底部进度/控制被挤掉：barY=%d playY=%d", tc.w, tc.h, sc.barY, sc.playY)
		}
		if !strings.Contains(sc.lines[tc.h-2], "剩余") || !strings.Contains(sc.lines[tc.h-1], "退出") {
			t.Fatalf("%dx%d 底部进度/控制不可见\n%s\n%s", tc.w, tc.h, sc.lines[tc.h-2], sc.lines[tc.h-1])
		}
	}
}

func TestSpectrumRowsNoDataDrawsNothing(t *testing.T) {
	if rows := drawSpectrumRows(40, 5, make([]float32, player.SpectrumBars), nil, true); rows != nil {
		t.Fatalf("无数据不应生成频谱行：%v", rows)
	}
	if grid := spectrumGrid(40, 5, nil); grid != nil {
		t.Fatalf("无数据不应生成网格：%v", grid)
	}
}

func TestImmersiveSpectrumGradientAndLowColorDegrade(t *testing.T) {
	const w, h = 120, 40
	m := newSpectrumSized(t, w, h, demoSpectrum())
	m.nowSong = kugou.Song{Title: "频谱示例", Artists: []string{"示例歌手"}, Duration: 3 * time.Minute}
	m.immersive = true

	sc := m.immersiveScene()
	if sc.spectrumH == 0 || sc.spectrumW <= 0 {
		t.Fatalf("有数据时应绘制频谱：%+v", sc)
	}
	gradientRows := strings.Join(sc.lines[sc.spectrumY:sc.spectrumY+sc.spectrumH], "\n")
	if !strings.Contains(gradientRows, "\x1b[38;2;") {
		t.Fatalf("truecolor 频谱应带 RGB SGR：%q", gradientRows)
	}
	colors := map[string]bool{}
	for _, seq := range strings.Split(gradientRows, "\x1b[") {
		if strings.HasPrefix(seq, "38;2;") {
			if end := strings.IndexByte(seq, 'm'); end > 0 {
				colors[seq[:end]] = true
			}
		}
	}
	if len(colors) < 3 {
		t.Fatalf("频谱渐变应包含多种颜色，实际 %d 种", len(colors))
	}

	m.colorProfile = colorprofile.ANSI
	sc = m.immersiveScene()
	if sc.spectrumH == 0 {
		t.Fatal("16 色降级后仍应绘制频谱")
	}
	monoRows := strings.Join(sc.lines[sc.spectrumY:sc.spectrumY+sc.spectrumH], "\n")
	if strings.Contains(monoRows, "38;2;") {
		t.Fatalf("16 色不应使用 truecolor 渐变：%q", monoRows)
	}
	if !strings.Contains(monoRows, "\x1b[94m") {
		t.Fatalf("16 色应使用单一主色：%q", monoRows)
	}
}

func TestImmersiveNarrowLyricClickSeeksInRightPane(t *testing.T) {
	m := lyricLineTestModel(t, 60, 24, 9)
	idx := 4
	_ = m.playback.Seek(lyricTestPos(m.lyric.lines, idx))
	_ = m.playback.Pause()
	sc := m.immersiveScene()
	if sc.lyricX < 12 || sc.lyricW > 60 {
		t.Fatalf("60 列右栏几何异常：x=%d w=%d", sc.lyricX, sc.lyricW)
	}
	r, ok := lyricHitRegions(m)[3]
	if !ok {
		t.Fatal("缺少歌词行命中区")
	}
	if r.x0 != sc.lyricX || r.w != sc.lyricW {
		t.Fatalf("歌词命中区未跟随新布局：%+v, scene=%+v", r, sc)
	}
	next := clickHit(m, r)
	if got, want := next.playback.State().Position, m.lyric.lines[3].Start; got != want {
		t.Fatalf("窄屏点击歌词行后位置 = %v, want %v", got, want)
	}
}

func TestImmersiveProgressHitAfterRelayout(t *testing.T) {
	m := lyricLineTestModel(t, 120, 40, 9)
	_ = m.playback.Pause()
	var region hitRegion
	found := false
	for _, r := range m.hitRegions() {
		if r.kind == hitProgress {
			region, found = r, true
			break
		}
	}
	if !found {
		t.Fatal("沉浸页缺少进度条命中区")
	}
	if region.y0 != 38 {
		t.Fatalf("进度条应在倒数第二行，y=%d", region.y0)
	}
	m = click(t, m, region.x0+(region.w-1)*3/4, region.y0, tea.MouseLeft)
	want := time.Duration(float64(playerState(m.playback).Duration) * 3 / 4)
	if got := playerState(m.playback).Position; got < want-2*time.Second || got > want+2*time.Second {
		t.Fatalf("点击进度条后位置 = %v, want ≈%v", got, want)
	}
}

func TestImmersiveCoverDoubleClickExitsWithoutPlaybackChange(t *testing.T) {
	m := lyricLineTestModel(t, 120, 40, 9)
	_ = m.playback.Pause()
	before := m.playback.State()
	sc := m.immersiveScene()
	if sc.coverW <= 0 || sc.coverH <= 0 {
		t.Fatal("120x40 应显示封面")
	}
	x := sc.coverX + sc.coverW/2
	y := sc.coverY + sc.coverH/2
	m = click(t, m, x, y, tea.MouseLeft)
	m = click(t, m, x, y, tea.MouseLeft)
	if m.immersive {
		t.Fatal("双击新布局封面应退出沉浸页")
	}
	after := m.playback.State()
	if after.Position != before.Position || after.Status != before.Status {
		t.Fatalf("双击封面不应改变播放状态：before=%+v after=%+v", before, after)
	}
	if !strings.Contains(m.status, "已退出沉浸") {
		t.Fatalf("退出状态 = %q", m.status)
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
