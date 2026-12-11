package tui

import (
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
	"github.com/rinnki-L/kgo-tui/internal/player"
)

// 歌词模式的持久化取值与展示文案，顺序即 l 循环顺序：
// 原文 → 翻译 → 罗马音 → 组合。
var (
	lyricModeKeys   = [4]string{"text", "translation", "roman", "combined"}
	lyricModeLabels = [4]string{"原文", "翻译", "罗马音", "组合"}
)

// lyricModeFromSetting 把磁盘上的取值收敛到四种模式；未知值回落到原文。
func lyricModeFromSetting(v string) lyricMode {
	for i, key := range lyricModeKeys {
		if v == key {
			return lyricMode(i)
		}
	}
	return lyricOriginal
}

// lyricModeKey 返回模式对应的持久化取值。
func lyricModeKey(mode lyricMode) string {
	if mode < lyricOriginal || mode > lyricCombined {
		return lyricModeKeys[lyricOriginal]
	}
	return lyricModeKeys[mode]
}

// lyricModeLabel 返回模式的中文展示文案。
func lyricModeLabel(mode lyricMode) string {
	if mode < lyricOriginal || mode > lyricCombined {
		mode = lyricOriginal
	}
	return lyricModeLabels[mode]
}

// nextLyricMode 在四种模式间循环；delta 只接受 ±1。
func nextLyricMode(mode lyricMode, delta int) lyricMode {
	n := len(lyricModeKeys)
	i := (int(mode) + delta + n) % n
	return lyricMode(i)
}

// lyricLayers 是一次歌词展示的层级：主行固定为原文，翻译/罗马音作为副行。
// 当前模式需要的内容缺失时 degraded 为 true，调用方据此退化为主行并提示一次。
type lyricLayers struct {
	main     string
	subs     []string
	degraded bool
}

func lyricModeLayers(line kugou.LyricLine, mode lyricMode) lyricLayers {
	out := lyricLayers{main: line.Text}
	switch mode {
	case lyricTranslation:
		if line.Translation != "" {
			out.subs = append(out.subs, line.Translation)
		} else {
			out.degraded = true
		}
	case lyricRoman:
		if line.Roman != "" {
			out.subs = append(out.subs, line.Roman)
		} else {
			out.degraded = true
		}
	case lyricCombined:
		if line.Translation != "" {
			out.subs = append(out.subs, line.Translation)
		}
		if line.Roman != "" {
			out.subs = append(out.subs, line.Roman)
		}
		if len(out.subs) == 0 {
			out.degraded = true
		}
	}
	return out
}

// lyricFallbackHint 描述当前行在所选模式下缺什么内容；没有缺失返回空串。
// 只在切换模式或新歌词到达时调用，避免每帧重复提示。
func (m Model) lyricFallbackHint() string {
	if m.lyric.mode == lyricOriginal || len(m.lyric.lines) == 0 {
		return ""
	}
	idx := currentLyricIndex(m.lyric.lines, playerState(m.playback).Position)
	if idx < 0 || idx >= len(m.lyric.lines) {
		return ""
	}
	if !lyricModeLayers(m.lyric.lines[idx], m.lyric.mode).degraded {
		return ""
	}
	switch m.lyric.mode {
	case lyricTranslation:
		return "当前行缺翻译，已显示原文"
	case lyricRoman:
		return "当前行缺罗马音，已显示原文"
	default:
		return "当前行缺翻译与罗马音，已显示原文"
	}
}

// setLyricMode 立即切换运行中的歌词模式，并写入设置持久化。
func (m *Model) setLyricMode(mode lyricMode) tea.Cmd {
	m.lyric.mode = mode
	m.settings.LyricsMode = lyricModeKey(mode)
	m.status = "歌词模式：" + lyricModeLabel(mode) + "（已立即生效）"
	if hint := m.lyricFallbackHint(); hint != "" {
		m.status += " · " + hint
	}
	if m.settingsSaving {
		m.settingsDirty = true
		return nil
	}
	return m.persistSettings()
}

// lyricPanelText 返回右栏单行展示的文本：只显示与当前模式匹配的那一行。
func lyricPanelText(line kugou.LyricLine, mode lyricMode) string {
	switch mode {
	case lyricTranslation:
		if line.Translation != "" {
			return line.Translation
		}
	case lyricRoman:
		if line.Roman != "" {
			return line.Roman
		}
	}
	return line.Text
}

// lyricCurrentMarker 是当前行的可见标记：16 色终端也能与相邻行区分，
// 不只依赖 Accent 颜色。
const lyricCurrentMarker = "▸ "

// lyricRow 是沉浸歌词窗口中的一行及其来源歌词索引；index 为 -1 表示占位空行。
type lyricRow struct {
	text  string
	index int
}

// lyricFadeText 按与当前行的距离选择渐隐档位：1 行近、2 行中、更远最淡。
func (m Model) lyricFadeText(dist int, text string) string {
	switch {
	case dist <= 1:
		return m.ui.LyricNear(text)
	case dist == 2:
		return m.ui.LyricMid(text)
	default:
		return m.ui.LyricFar(text)
	}
}

// lyricHeights 返回每条歌词在沉浸页占用的行数（主行 1 行 + 副行）。
func (m Model) lyricHeights() []int {
	heights := make([]int, len(m.lyric.lines))
	for i, line := range m.lyric.lines {
		heights[i] = 1 + len(lyricModeLayers(line, m.lyric.mode).subs)
	}
	return heights
}

// lyricRowGroup 渲染一条歌词在沉浸页中的主行与副行。dist 是与当前行的距离，
// 0 表示当前行（Accent+加粗+▸），其余按距离渐隐；width 是可用的纯文本宽度。
func (m Model) lyricRowGroup(line kugou.LyricLine, pos time.Duration, dist, width int) []string {
	layers := lyricModeLayers(line, m.lyric.mode)
	current := dist == 0
	var main string
	if current && width > 0 && displayWidth(line.Text)+displayWidth(lyricCurrentMarker) > width {
		// 当前行过长时放弃逐字高亮，先截断，避免整屏换行错位。
		main = m.ui.AccentBold(lyricCurrentMarker + truncateText(line.Text, max(1, width-displayWidth(lyricCurrentMarker))))
	} else if current {
		main = m.ui.AccentBold(lyricCurrentMarker) + m.renderLyricMainLine(line, pos, true)
	} else {
		main = m.lyricFadeText(dist, truncateText(line.Text, max(1, width)))
	}
	rows := []string{main}
	for _, sub := range layers.subs {
		if current {
			rows = append(rows, m.ui.Muted(truncateText(sub, max(1, width))))
			continue
		}
		rows = append(rows, m.lyricFadeText(dist+1, truncateText(sub, max(1, width))))
	}
	return rows
}

// lyricTargetTop 返回“当前行垂直居中”时窗口的虚拟起始行：取当前行之前的
// 全部行数，再减去上下留白的一半。起始行可以为负，负值/越界部分渲染为
// 空行，这样首行与末行也能真正居中，而不是被顶到窗口边缘。
func lyricTargetTop(heights []int, n, idx, offset int) int {
	if len(heights) == 0 || n < 1 {
		return 0
	}
	if idx < 0 {
		idx = 0
	}
	if idx >= len(heights) {
		idx = len(heights) - 1
	}
	prefix := 0
	for i := 0; i < idx; i++ {
		prefix += heights[i]
	}
	// 主行（当前组的第一行）对齐窗口中心；副行自然排在它下面。
	return prefix - (n-1)/2 + offset
}

// lyricTopFor 返回本帧应显示的窗口起始行。暂停/空闲直接对齐目标，不保留
// 动画中间态，避免低频 tick 下缓慢爬行；播放中才使用缓动位置。
func (m Model) lyricTopFor(n, idx int, heights []int) int {
	target := lyricTargetTop(heights, n, idx, m.lyricScrollOffset)
	if !m.lyricScrollInit || playerState(m.playback).Status != player.StatusPlaying {
		return target
	}
	total := 0
	for _, h := range heights {
		total += h
	}
	return clampInt(m.lyricScroll, -n, total)
}

// advanceLyricScroll 把滚动窗口向目标缓动一到三行；只在播放中调用，
// 复用现有 tick，不新开定时器。暂停/空闲时直接对齐，避免抖动。
func (m *Model) advanceLyricScroll() {
	if !m.immersive || m.playback == nil {
		return
	}
	n := immersiveLyricHeight(m.height)
	if n < 1 {
		return
	}
	st := m.playback.State()
	if len(m.lyric.lines) == 0 {
		m.lyricScroll, m.lyricScrollInit = 0, true
		return
	}
	idx := currentLyricIndex(m.lyric.lines, st.Position)
	if idx < 0 {
		idx = 0
	}
	heights := m.lyricHeights()
	target := lyricTargetTop(heights, n, idx, m.lyricScrollOffset)
	if !m.lyricScrollInit || st.Status != player.StatusPlaying {
		m.lyricScroll, m.lyricScrollInit = target, true
		return
	}
	diff := target - m.lyricScroll
	if diff == 0 {
		return
	}
	step := diff / 3
	switch {
	case step == 0 && diff > 0:
		step = 1
	case step == 0 && diff < 0:
		step = -1
	case step > 3:
		step = 3
	case step < -3:
		step = -3
	}
	m.lyricScroll += step
	if (diff > 0 && m.lyricScroll > target) || (diff < 0 && m.lyricScroll < target) {
		m.lyricScroll = target
	}
}

// adjustLyricScroll 供 j/k 与 Ctrl+↑/↓ 微调视图偏移；正值向下看后续歌词。
func (m *Model) adjustLyricScroll(delta int) {
	n := immersiveLyricHeight(m.height)
	if n < 1 {
		return
	}
	m.lyricScrollOffset = clampInt(m.lyricScrollOffset+delta, -n, n)
	if delta < 0 {
		m.status = "歌词视图上移 1 行 · j/k 微调"
	} else {
		m.status = "歌词视图下移 1 行 · j/k 微调"
	}
}

// resetLyricScroll 在切歌时清掉滚动与手动偏移，避免旧曲位置带到新曲。
func (m *Model) resetLyricScroll() {
	m.lyricScroll = 0
	m.lyricScrollInit = false
	m.lyricScrollOffset = 0
}

// immersiveLyricHeight 按终端高度决定歌词窗口行数（3/5/7）。
func immersiveLyricHeight(h int) int {
	switch {
	case h < 22:
		return 3
	case h < 30:
		return 5
	}
	return 7
}

// immersiveLyricRows 生成以当前行居中的歌词窗口，并保留每一行来源索引，
// 供渲染与鼠标命中测试共用同一份布局。宽度按整屏扣边计算，供旧调用点与测试；
// 沉浸页左右分栏时用 immersiveLyricRowsWidth 传入右栏宽度。
func (m Model) immersiveLyricRows(n int, pos time.Duration) []lyricRow {
	return m.immersiveLyricRowsWidth(n, pos, m.width-2)
}

func (m Model) immersiveLyricRowsWidth(n int, pos time.Duration, width int) []lyricRow {
	if n < 1 {
		return nil
	}
	width = max(1, width)
	if placeholder := m.lyricLoadingLines(0, n); placeholder != nil {
		rows := make([]lyricRow, 0, n)
		for _, text := range placeholder {
			rows = append(rows, lyricRow{text: text, index: -1})
		}
		return rows
	}
	idx := currentLyricIndex(m.lyric.lines, pos)
	if idx < 0 {
		idx = 0
	}
	heights := m.lyricHeights()
	start := m.lyricTopFor(n, idx, heights)
	end := start + n

	rows := make([]lyricRow, n)
	for i := range rows {
		rows[i].index = -1
	}
	prefix := 0
	for i, h := range heights {
		if prefix+h <= start {
			prefix += h
			continue
		}
		if prefix >= end {
			break
		}
		dist := i - idx
		if dist < 0 {
			dist = -dist
		}
		group := m.lyricRowGroup(m.lyric.lines[i], pos, dist, width)
		for j, text := range group {
			rel := prefix + j - start
			if rel >= 0 && rel < n {
				rows[rel] = lyricRow{text: text, index: i}
			}
		}
		prefix += h
	}
	return rows
}

// immersiveLyricLines 是 immersiveLyricRows 的纯文本视图。
func (m Model) immersiveLyricLines(n int, pos time.Duration) []string {
	rows := m.immersiveLyricRows(n, pos)
	if len(rows) == 0 {
		return nil
	}
	out := make([]string, len(rows))
	for i, row := range rows {
		out[i] = row.text
	}
	return out
}
