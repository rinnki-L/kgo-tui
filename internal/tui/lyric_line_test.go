package tui

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
)

// lyricLineTestModel 构造一首歌词充足、当前行位于中段的沉浸页模型。
func lyricLineTestModel(t *testing.T, w, h, count int) Model {
	t.Helper()
	m := newSized(t, w, h)
	m.nowSong = kugou.Song{
		Hash: "lyric-line", Title: "沉浸歌词示例", Artists: []string{"示例歌手"},
		Album: "示例专辑", Duration: 5 * time.Minute,
	}
	lines := make([]kugou.LyricLine, count)
	for i := range lines {
		lines[i] = kugou.LyricLine{
			Start: time.Duration(i) * 3 * time.Second,
			End:   time.Duration(i+1) * 3 * time.Second,
			Text:  "第 " + string(rune('0'+i%10)) + " 行歌词",
		}
	}
	m.lyric = lyricState{key: "lyric-line", lines: lines, mode: lyricOriginal}
	m.immersive = true
	return m
}

func lyricTestPos(lines []kugou.LyricLine, idx int) time.Duration {
	return lines[idx].Start + time.Second
}

func stripANSI(s string) string { return ansiSGR.ReplaceAllString(s, "") }

func sgrPrefix(s string) string {
	loc := ansiSGR.FindStringIndex(s)
	if loc == nil || loc[0] != 0 {
		return ""
	}
	return s[:loc[1]]
}

func TestImmersiveLyricCentersCurrentLine(t *testing.T) {
	for _, tc := range []struct{ w, h, n int }{
		{120, 40, 7},
		{60, 24, 5},
	} {
		m := lyricLineTestModel(t, tc.w, tc.h, 9)
		idx := 4
		pos := lyricTestPos(m.lyric.lines, idx)
		_ = m.playback.Seek(pos)
		_ = m.playback.Pause()

		rows := m.immersiveLyricRows(tc.n, pos)
		if len(rows) != tc.n {
			t.Fatalf("%dx%d 歌词窗口行数 = %d, want %d", tc.w, tc.h, len(rows), tc.n)
		}
		center := (tc.n - 1) / 2
		if !strings.Contains(stripANSI(rows[center].text), lyricCurrentMarker) ||
			!strings.Contains(stripANSI(rows[center].text), m.lyric.lines[idx].Text) {
			t.Fatalf("%dx%d 当前行未垂直居中：\n%s", tc.w, tc.h, lyricWindowPlain(rows))
		}
		// 标记只出现在当前行，且中心上方/下方各有一行相邻歌词。
		for i, row := range rows {
			has := strings.Contains(stripANSI(row.text), lyricCurrentMarker)
			if has != (i == center) {
				t.Fatalf("%dx%d 第 %d 行标记 = %v，中心应为 %d\n%s", tc.w, tc.h, i, has, center, lyricWindowPlain(rows))
			}
		}
		if !strings.Contains(stripANSI(rows[center-1].text), m.lyric.lines[idx-1].Text) ||
			!strings.Contains(stripANSI(rows[center+1].text), m.lyric.lines[idx+1].Text) {
			t.Fatalf("%dx%d 当前行前后行未紧邻：\n%s", tc.w, tc.h, lyricWindowPlain(rows))
		}
	}
}

func lyricWindowPlain(rows []lyricRow) string {
	parts := make([]string, len(rows))
	for i, row := range rows {
		parts[i] = stripANSI(row.text)
	}
	return strings.Join(parts, "\n")
}

func TestImmersiveLyricFadesByDistance(t *testing.T) {
	m := lyricLineTestModel(t, 120, 40, 9)
	idx := 4
	pos := lyricTestPos(m.lyric.lines, idx)
	_ = m.playback.Seek(pos)
	_ = m.playback.Pause()

	near := m.lyricFadeText(1, "同一句歌词")
	mid := m.lyricFadeText(2, "同一句歌词")
	far := m.lyricFadeText(3, "同一句歌词")
	if near == mid || mid == far || near == far {
		t.Fatalf("渐隐三档样式应互不相同：near=%q mid=%q far=%q", near, mid, far)
	}

	current := m.lyricRowGroup(m.lyric.lines[idx], pos, 0, 100)[0]
	if !strings.Contains(stripANSI(current), lyricCurrentMarker) {
		t.Fatalf("当前行缺少 ▸ 标记：%q", current)
	}
	if !strings.Contains(sgrPrefix(current), "\x1b[1") {
		t.Fatalf("当前行应加粗（16 色下也能区分）：%q", current)
	}

	rows := m.immersiveLyricRows(7, pos)
	// 窗口从 idx-3 开始：rel0 最远、rel2 近、rel3 当前、rel4 近、rel5 中、rel6 最远。
	if sgrPrefix(rows[2].text) != sgrPrefix(rows[4].text) {
		t.Fatalf("距离 1 的上下两行应使用同一档渐隐")
	}
	if sgrPrefix(rows[2].text) == sgrPrefix(rows[5].text) ||
		sgrPrefix(rows[5].text) == sgrPrefix(rows[6].text) {
		t.Fatalf("距离 1/2/3 的亮度应递减：\n%s", lyricWindowPlain(rows))
	}
}

// lyricHitRegions 返回当前布局中每个歌词行索引对应的命中区。
func lyricHitRegions(m Model) map[int]hitRegion {
	out := map[int]hitRegion{}
	for _, r := range m.hitRegions() {
		if r.kind == hitLyricLine {
			out[r.index] = r
		}
	}
	return out
}

func clickHit(m Model, r hitRegion) Model {
	next, _ := m.handleMouse(mouseActionMsg{
		kind: r.kind, index: r.index, x: r.x0 + 1, y: r.y0,
		x0: r.x0, w: r.w, button: tea.MouseLeft, now: time.Now(),
	})
	return next.(Model)
}

func TestImmersiveLyricClickSeeksLine(t *testing.T) {
	base := lyricLineTestModel(t, 120, 40, 9)
	idx := 4
	_ = base.playback.Seek(lyricTestPos(base.lyric.lines, idx))
	_ = base.playback.Pause()
	hits := lyricHitRegions(base)

	for _, line := range []int{1, 7} { // 窗口边界上的首/末可见行
		r, ok := hits[line]
		if !ok {
			t.Fatalf("第 %d 行缺少歌词命中区：%+v", line, hits)
		}
		m := clickHit(base, r)
		if got, want := m.playback.State().Position, base.lyric.lines[line].Start; got != want {
			t.Fatalf("点击第 %d 行后位置 = %v, want %v", line, got, want)
		}
		if !strings.Contains(m.status, "已跳到歌词") {
			t.Fatalf("点击第 %d 行状态 = %q", line, m.status)
		}
	}
	if _, ok := hits[0]; ok {
		t.Fatalf("窗口外的第 0 行不应生成命中区：%+v", hits)
	}
	if _, ok := hits[8]; ok {
		t.Fatalf("窗口外的第 8 行不应生成命中区：%+v", hits)
	}
}

func TestImmersiveLyricClickCurrentLineDoesNotSeek(t *testing.T) {
	m := lyricLineTestModel(t, 120, 40, 9)
	idx := 4
	pos := lyricTestPos(m.lyric.lines, idx)
	_ = m.playback.Seek(pos)
	_ = m.playback.Pause()
	before := m.playback.State()
	r, ok := lyricHitRegions(m)[idx]
	if !ok {
		t.Fatalf("当前行缺少命中区")
	}
	next := clickHit(m, r)
	after := next.playback.State()
	if after.Position != before.Position || after.Status != before.Status {
		t.Fatalf("点击当前行不应 seek：before=%+v after=%+v", before, after)
	}
	if !strings.Contains(next.status, "已在此行") {
		t.Fatalf("点击当前行状态 = %q", next.status)
	}
}

func TestImmersiveLyricScrollSmoothAndArrives(t *testing.T) {
	m := lyricLineTestModel(t, 120, 40, 12)
	m.lyricScrollOffset = 0
	_ = m.playback.Seek(lyricTestPos(m.lyric.lines, 0))
	_ = m.playback.Play()
	m.advanceLyricScroll()
	startTop := m.lyricScroll

	_ = m.playback.Seek(lyricTestPos(m.lyric.lines, 10))
	target := lyricTargetTop(m.lyricHeights(), immersiveLyricHeight(40), 10, 0)
	if target == startTop {
		t.Fatalf("测试前置：目标位置不应等于起点 %d", target)
	}
	m.advanceLyricScroll()
	if m.lyricScroll == startTop || m.lyricScroll == target {
		t.Fatalf("首帧应处于缓动中间态：start=%d now=%d target=%d", startTop, m.lyricScroll, target)
	}
	mid := m.immersiveLyricLines(7, lyricTestPos(m.lyric.lines, 10))
	if lyricWindowPlain2(mid) == "" {
		t.Fatal("滚动中间帧不应为空")
	}
	for i := 0; i < 20 && m.lyricScroll != target; i++ {
		m.advanceLyricScroll()
	}
	if m.lyricScroll != target {
		t.Fatalf("缓动未到达目标：now=%d target=%d", m.lyricScroll, target)
	}
	rows := m.immersiveLyricRows(7, lyricTestPos(m.lyric.lines, 10))
	center := rows[(7-1)/2]
	if !strings.Contains(stripANSI(center.text), lyricCurrentMarker) ||
		!strings.Contains(stripANSI(center.text), m.lyric.lines[10].Text) {
		t.Fatalf("滚动结束后当前行未居中：\n%s", lyricWindowPlain(rows))
	}
}

func lyricWindowPlain2(lines []string) string {
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = strings.TrimSpace(stripANSI(line))
	}
	return strings.Join(out, "\n")
}

func TestImmersiveLyricPausedFramesDoNotJitter(t *testing.T) {
	m := lyricLineTestModel(t, 120, 40, 9)
	idx := 4
	_ = m.playback.Seek(lyricTestPos(m.lyric.lines, idx))
	_ = m.playback.Play()
	_ = m.playback.Pause()
	m.advanceLyricScroll()
	want := m.lyricScroll
	first := lyricWindowPlain2(m.immersiveLyricLines(7, lyricTestPos(m.lyric.lines, idx)))
	for i := 0; i < 5; i++ {
		m.advanceLyricScroll()
		if m.lyricScroll != want {
			t.Fatalf("暂停第 %d 帧滚动位置变化：%d, want %d", i, m.lyricScroll, want)
		}
		if got := lyricWindowPlain2(m.immersiveLyricLines(7, lyricTestPos(m.lyric.lines, idx))); got != first {
			t.Fatalf("暂停第 %d 帧画面抖动：\n%s\n--- want ---\n%s", i, got, first)
		}
	}
	if d, ok := m.frameInterval(); !ok || d != frameIdle {
		t.Fatalf("暂停帧间隔 = %v,%v, want 空闲档 %v", d, ok, frameIdle)
	}
}

func TestImmersiveLyricModesKeepMarkerAndSubLines(t *testing.T) {
	lines := lyricModeTestLines()
	for _, mode := range []lyricMode{lyricOriginal, lyricTranslation, lyricRoman, lyricCombined} {
		m := lyricModeTestModel(t, 120, 40, mode)
		rows := m.immersiveLyricRows(5, 4*time.Second)
		joined := lyricWindowPlain(rows)
		if strings.Count(joined, lyricCurrentMarker) != 1 {
			t.Fatalf("%s 模式 ▸ 标记数量 = %d\n%s", lyricModeLabel(mode), strings.Count(joined, lyricCurrentMarker), joined)
		}
		layers := lyricModeLayers(lines[1], mode)
		if !strings.Contains(joined, layers.main) {
			t.Fatalf("%s 模式缺少主行 %q\n%s", lyricModeLabel(mode), layers.main, joined)
		}
		for _, sub := range layers.subs {
			if !strings.Contains(joined, sub) {
				t.Fatalf("%s 模式缺少副行 %q\n%s", lyricModeLabel(mode), sub, joined)
			}
		}
	}
}

func TestImmersiveLyricEmptyAndFailureStatesReadable(t *testing.T) {
	cases := []struct {
		name  string
		state lyricState
		want  string
	}{
		{"loading", lyricState{key: "x", loading: true}, "歌词加载中"},
		{"empty", lyricState{key: "x"}, "暂无歌词"},
		{"error", lyricState{key: "x", err: errors.New("boom")}, "歌词加载失败"},
	}
	for _, tc := range cases {
		m := lyricLineTestModel(t, 120, 40, 9)
		m.lyric = tc.state
		m.resetLyricScroll()
		rows := m.immersiveLyricRows(7, 0)
		if len(rows) != 7 {
			t.Fatalf("%s 占位行数 = %d", tc.name, len(rows))
		}
		if !strings.Contains(lyricWindowPlain(rows), tc.want) {
			t.Fatalf("%s 缺少可读文案 %q：\n%s", tc.name, tc.want, lyricWindowPlain(rows))
		}
		for _, row := range rows {
			if row.index != -1 {
				t.Fatalf("%s 占位行不应产生歌词命中索引：%+v", tc.name, row)
			}
		}
		if hits := lyricHitRegions(m); len(hits) != 0 {
			t.Fatalf("%s 不应有歌词命中区：%+v", tc.name, hits)
		}
	}
}

func TestImmersiveLyricCentersMainLineWithSubLines(t *testing.T) {
	m := lyricLineTestModel(t, 120, 40, 9)
	m.lyric.mode = lyricCombined
	for i := range m.lyric.lines {
		m.lyric.lines[i].Translation = "translation " + string(rune('0'+i%10))
		m.lyric.lines[i].Roman = "roman " + string(rune('0'+i%10))
	}
	idx := 4
	pos := lyricTestPos(m.lyric.lines, idx)
	_ = m.playback.Seek(pos)
	_ = m.playback.Pause()
	rows := m.immersiveLyricRows(7, pos)
	center := (7 - 1) / 2
	if !strings.Contains(stripANSI(rows[center].text), lyricCurrentMarker) {
		t.Fatalf("组合模式主行未居中：\n%s", lyricWindowPlain(rows))
	}
	if !strings.Contains(stripANSI(rows[center+1].text), "translation 4") ||
		!strings.Contains(stripANSI(rows[center+2].text), "roman 4") {
		t.Fatalf("组合模式副行应紧跟主行：\n%s", lyricWindowPlain(rows))
	}
}

func TestImmersiveLyricNudgeKeysOnlyScroll(t *testing.T) {
	m := lyricLineTestModel(t, 120, 40, 9)
	idx := 4
	pos := lyricTestPos(m.lyric.lines, idx)
	_ = m.playback.Seek(pos)
	_ = m.playback.Play()
	_ = m.playback.Pause()
	before := m.playback.State().Position
	if !m.immersive {
		t.Fatal("测试前置：应在沉浸页")
	}
	for _, key := range []tea.KeyPressMsg{keyPress('j', "j"), keyPress('k', "k")} {
		next, _ := press(t, m, key)
		m = next
	}
	if m.playback.State().Position != before {
		t.Fatalf("j/k 只应微调歌词偏移，不应 seek：%v -> %v", before, m.playback.State().Position)
	}
	if m.lyricScrollOffset != 0 {
		t.Fatalf("j 再 k 后偏移应回到 0，got %d", m.lyricScrollOffset)
	}
	next, _ := press(t, m, keyPress('j', "j"))
	m = next
	if m.lyricScrollOffset != 1 {
		t.Fatalf("j 后偏移 = %d, want 1", m.lyricScrollOffset)
	}
	if !strings.Contains(m.status, "歌词视图") {
		t.Fatalf("j 后状态 = %q", m.status)
	}
}

func TestImmersiveLyricCenteredSnapshots(t *testing.T) {
	for _, tc := range []struct {
		name string
		w, h int
	}{
		{"lyric-centered-120x40", 120, 40},
		{"lyric-centered-60x24", 60, 24},
	} {
		m := lyricLineTestModel(t, tc.w, tc.h, 9)
		m.lyric.mode = lyricTranslation
		for i := range m.lyric.lines {
			m.lyric.lines[i].Translation = "translation " + string(rune('0'+i%10))
		}
		idx := 4
		_ = m.playback.Seek(lyricTestPos(m.lyric.lines, idx))
		_ = m.playback.Pause()
		queueSnapshot(t, tc.name, m)
	}
}
