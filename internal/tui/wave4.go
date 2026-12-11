package tui

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"math"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/rinnki-L/kgo-tui/internal/imagecache"
	"github.com/rinnki-L/kgo-tui/internal/kugou"
	"github.com/rinnki-L/kgo-tui/internal/player"
)

// ---- 歌词 ----

type lyricMsg struct {
	gen   uint64
	key   string
	lines []kugou.LyricLine
	err   error
}

func lyricKey(song kugou.Song) string {
	return song.Hash + "\x00" + song.AudioID
}

func lyricCmd(api kugou.MusicAPI, song kugou.Song, key string, gen uint64) tea.Cmd {
	return func() tea.Msg {
		if api == nil {
			return lyricMsg{gen: gen, key: key}
		}
		lines, err := api.Lyric(context.Background(), kugou.LyricRef{
			Hash:         song.Hash,
			AlbumAudioID: song.AudioID,
			Duration:     song.Duration,
		})
		return lyricMsg{gen: gen, key: key, lines: lines, err: err}
	}
}

// startLyric 为当前曲目取词；命中内存缓存时直接切换，不重复请求。
func (m *Model) startLyric(song kugou.Song) tea.Cmd {
	key := lyricKey(song)
	if m.lyric.key == key && m.lyric.loading {
		return nil
	}
	if m.lyric.key != key {
		m.resetLyricScroll()
	}
	if lines, ok := m.lyrics[key]; ok {
		m.lyric = lyricState{key: key, lines: lines, mode: m.lyric.mode}
		return nil
	}
	m.lyricGen++
	m.lyric = lyricState{key: key, loading: true, mode: m.lyric.mode}
	return lyricCmd(m.api, song, key, m.lyricGen)
}

// reloadLyricCmd 丢弃缓存并重新取词，供 r 重试。
func (m *Model) reloadLyricCmd() tea.Cmd {
	song := m.nowSong
	if song.Hash == "" && song.AudioID == "" {
		m.status = "尚未播放曲目 · 无法加载歌词"
		return nil
	}
	key := lyricKey(song)
	delete(m.lyrics, key)
	m.lyricGen++
	m.lyric = lyricState{key: key, loading: true, mode: m.lyric.mode}
	return lyricCmd(m.api, song, key, m.lyricGen)
}

func (m *Model) onLyricMsg(msg lyricMsg) {
	if msg.gen != m.lyricGen || msg.key != m.lyric.key {
		return
	}
	m.lyric.loading = false
	m.lyric.err = msg.err
	m.lyric.lines = msg.lines
	if msg.err == nil {
		m.lyrics[msg.key] = msg.lines
		if len(msg.lines) == 0 {
			m.status = "暂无歌词 · r 重试"
		} else if hint := m.lyricFallbackHint(); hint != "" {
			m.status = hint
		}
	}
}

// currentLyricIndex 用二分查找当前行；pos 在第一行之前返回 -1。
func currentLyricIndex(lines []kugou.LyricLine, pos time.Duration) int {
	if len(lines) == 0 {
		return -1
	}
	i := sort.Search(len(lines), func(i int) bool { return lines[i].Start > pos }) - 1
	if i < 0 {
		return -1
	}
	return i
}

func (m Model) lyricModeName() string {
	return lyricModeLabel(m.lyric.mode)
}

func (m *Model) cycleLyricMode() tea.Cmd {
	return m.setLyricMode(nextLyricMode(m.lyric.mode, 1))
}

// lyricDisplayText 返回右栏/FM 单行展示的歌词文本；缺失时退化到原文。
func lyricDisplayText(line kugou.LyricLine, mode lyricMode, pos time.Duration) string {
	return lyricPanelText(line, mode)
}

// renderLyricMainLine 画主行（原文）：KRC 有逐字时按进度高亮，否则整行高亮。
func (m Model) renderLyricMainLine(line kugou.LyricLine, pos time.Duration, current bool) string {
	text := line.Text
	if !current {
		return m.ui.Faint(text)
	}
	if len(line.Words) == 0 {
		return m.ui.AccentBold(text)
	}
	sung := m.styles.AccentBold
	currentWord := m.styles.AccentBold
	rest := m.styles.Faint
	var b strings.Builder
	for _, w := range line.Words {
		switch {
		case pos >= w.Start+w.Dur:
			b.WriteString(sung.Render(w.Text))
		case pos >= w.Start:
			b.WriteString(currentWord.Render(w.Text))
		default:
			b.WriteString(rest.Render(w.Text))
		}
	}
	if b.Len() == 0 {
		return m.ui.AccentBold(text)
	}
	return b.String()
}

// renderLyricLine 画右栏/FM 的单行歌词；沉浸页的主副行由 lyricRowGroup 负责。
func (m Model) renderLyricLine(line kugou.LyricLine, pos time.Duration, current bool) string {
	text := lyricDisplayText(line, m.lyric.mode, pos)
	if !current {
		return m.ui.Faint(text)
	}
	if len(line.Words) == 0 || lyricDisplayText(line, m.lyric.mode, pos) != line.Text {
		return m.ui.AccentBold(text)
	}
	return m.renderLyricMainLine(line, pos, true)
}

func (m Model) lyricLoadingLines(width int, n int) []string {
	if n < 1 {
		return nil
	}
	var lines []string
	switch {
	case m.lyric.loading:
		lines = []string{m.ui.Muted("歌词加载中…")}
	case m.lyric.err != nil:
		lines = []string{
			m.ui.Error("歌词加载失败：" + errReason(m.lyric.err)),
			m.ui.Faint("按 r 重试 · 无歌词时仍可播放"),
		}
	case len(m.lyric.lines) == 0:
		lines = []string{
			m.ui.Muted("暂无歌词"),
			m.ui.Faint("可按 r 重试 · 纯音乐也正常"),
		}
	}
	if len(lines) == 0 {
		return nil
	}
	for len(lines) < n {
		lines = append(lines, "")
	}
	if len(lines) > n {
		lines = lines[:n]
	}
	return lines
}

// currentLyricLine 返回右侧栏展示的当前行。
func (m Model) currentLyricLine(pos time.Duration) (kugou.LyricLine, int, bool) {
	idx := currentLyricIndex(m.lyric.lines, pos)
	if idx < 0 || idx >= len(m.lyric.lines) {
		return kugou.LyricLine{}, idx, false
	}
	return m.lyric.lines[idx], idx, true
}

// immersiveLyricLines 生成以当前行居中的歌词窗口（实现见 lyric_mode.go）。

// ---- 封面 ----

type coverResultMsg struct {
	gen uint64
	key string
	img image.Image
	err error
}

func coverCmd(cache *imagecache.Cache, url string, w, h int, key string, gen uint64) tea.Cmd {
	return func() tea.Msg {
		img, err := cache.Get(context.Background(), url, w, h)
		return coverResultMsg{gen: gen, key: key, img: img, err: err}
	}
}

// coverCells 返回当前上下文里封面的目标字符格尺寸。
func (m Model) coverCells() (int, int) {
	if m.immersive {
		s := m.immersiveScene()
		return s.coverW, s.coverH
	}
	if m.page == PageFM {
		s := m.fmScene(max(0, m.layout.ContentWidth-2), m.contentInnerHeight())
		return s.coverW, s.coverH
	}
	if m.layout.RightVisible {
		return rightCoverW, rightCoverH
	}
	return 0, 0
}

// refreshCover 在目标尺寸变化或曲目变化时异步加载封面。失败只记录错误，不阻塞。
func (m *Model) refreshCover(song kugou.Song) tea.Cmd {
	if m.imageCache == nil || song.CoverURL == "" {
		if song.CoverURL == "" {
			m.cover = coverState{}
		}
		return nil
	}
	cellsW, cellsH := m.coverCells()
	if cellsW <= 0 || cellsH <= 0 {
		return nil
	}
	pw, ph := coverPixelSize(cellsW, cellsH)
	if pw <= 0 || ph <= 0 {
		return nil
	}
	key := fmt.Sprintf("%s|%d|%d", song.CoverURL, pw, ph)
	if m.cover.key == key && (m.cover.loading || m.cover.img != nil || m.cover.err != nil) {
		return nil
	}
	m.coverGen++
	m.cover = coverState{key: key, url: song.CoverURL, w: pw, h: ph, loading: true}
	return coverCmd(m.imageCache, song.CoverURL, pw, ph, key, m.coverGen)
}

func (m *Model) reloadCoverCmd() tea.Cmd {
	song := m.nowSong
	if song.CoverURL == "" {
		m.status = "当前曲目没有封面"
		return nil
	}
	m.cover = coverState{}
	return m.refreshCover(song)
}

func (m *Model) onCoverMsg(msg coverResultMsg) {
	if msg.gen != m.coverGen || msg.key != m.cover.key {
		return
	}
	m.cover.loading = false
	m.cover.err = msg.err
	m.cover.img = msg.img
}

// clearMediaForSwitch 在曲目切换时立即清掉旧歌词/旧封面，避免旧内容短暂覆盖新歌。
func (m *Model) clearMediaForSwitch() {
	m.lyricGen++
	m.lyric = lyricState{mode: m.lyric.mode}
	m.resetLyricScroll()
	m.coverGen++
	m.cover = coverState{}
	m.clearSpectrumFrame()
}

// coverPlaceholder 生成与目标格同尺寸的占位框；图片加载后只保留空白。
func (m Model) coverPlaceholder(w, h int) []string {
	if w < 4 || h < 3 {
		return []string{"♪"}
	}
	if m.cover.img != nil {
		return blankLines(w, h)
	}
	inner := w - 2
	label := "♪ 封面"
	hint := ""
	switch {
	case m.cover.loading:
		label = "封面加载中…"
	case m.cover.err != nil:
		label = "封面加载失败"
		hint = "r 重试"
	case m.nowSong.CoverURL == "":
		label = "无封面"
	}
	lines := make([]string, 0, h)
	lines = append(lines, "╭"+strings.Repeat("─", inner)+"╮")
	body := h - 2
	for i := 0; i < body; i++ {
		text := ""
		if i == body/2 && body > 0 {
			text = label
		}
		if hint != "" && i == body/2+1 {
			text = hint
		}
		lines = append(lines, "│"+centerText(text, inner)+"│")
	}
	lines = append(lines, "╰"+strings.Repeat("─", inner)+"╯")
	return lines
}

func blankLines(w, h int) []string {
	out := make([]string, h)
	for i := range out {
		out[i] = strings.Repeat(" ", max(0, w))
	}
	return out
}

// ---- 频谱 ----

// spectrumValues 返回固定 64 柱快照；实现长度不足补零、过长截断。
func spectrumValues(pb player.Playback) []float32 {
	out := make([]float32, player.SpectrumBars)
	if pb == nil {
		return out
	}
	raw := pb.Spectrum()
	copy(out, raw)
	return out
}

func spectrumHasData(values []float32) bool {
	for _, v := range values {
		if v > 0.001 {
			return true
		}
	}
	return false
}

// captureSpectrumFrame 在播放中保存最后一帧非空频谱，供暂停后冻结显示。
// 只在有曲目且确实有能量时更新；空闲/无曲目保持原样或为空。
func (m *Model) captureSpectrumFrame() {
	if m.playback == nil || m.nowPlaying == "" {
		return
	}
	// 只在真正播放中采集；暂停/加载/空闲时不得覆盖已经冻结的最后一帧。
	if st := m.playback.State(); st.Status != player.StatusPlaying {
		return
	}
	values := spectrumValues(m.playback)
	if !spectrumHasData(values) {
		return
	}
	m.spectrumFrame = values
	m.spectrumFrameKey = m.nowPlaying
}

// clearSpectrumFrame 在切歌、停止或加载新曲时丢弃冻结帧，避免串曲。
func (m *Model) clearSpectrumFrame() {
	m.spectrumFrame = nil
	m.spectrumFrameKey = ""
}

// displaySpectrumValues 返回当前应绘制的频谱：暂停时只认暂停前最后一帧，
// 没有冻结帧（空闲、停止、刚加载新曲）一律为空；播放中实时值优先，
// 恢复瞬间实时值尚未产生时先沿用冻结帧避免闪烁。切歌后 key 不匹配即丢弃。
func (m Model) displaySpectrumValues() []float32 {
	live := spectrumValues(m.playback)
	hasFrame := m.nowPlaying != "" && m.spectrumFrameKey == m.nowPlaying && len(m.spectrumFrame) > 0
	st := playerState(m.playback)
	if st.Status == player.StatusPaused {
		if hasFrame {
			return m.spectrumFrame
		}
		return nil
	}
	if hasFrame && !spectrumHasData(live) {
		return m.spectrumFrame
	}
	return live
}

// spectrumBarCount 是按可用宽度取舍后的柱数，固定上限 64，宽度允许时至少 16。
func spectrumBarCount(width int) int {
	if width <= 0 {
		return 0
	}
	n := width / 2
	if n > player.SpectrumBars {
		n = player.SpectrumBars
	}
	if n < 16 && width >= 32 {
		n = 16
	}
	if n < 1 {
		n = 1
	}
	return n
}

var spectrumRamp = []rune("▁▂▃▄▅▆▇█")

// spectrumBlocks 是柱状瀑布的最小绘制单位：0 为空白，1..8 为底部的
// 1/8..整格方块。多行叠加后，同一根柱可以在 4–8 行里表达连续高度，
// 不依赖终端字体缩放。
var spectrumBlocks = [9]rune{' ', '▁', '▂', '▃', '▄', '▅', '▆', '▇', '█'}

// drawSpectrum 把柱值画成两列一柱的单行频谱；无数据时返回空串。
func drawSpectrum(width int, values []float32) string {
	if !spectrumHasData(values) {
		return ""
	}
	n := spectrumBarCount(width)
	if n <= 0 {
		return ""
	}
	var b strings.Builder
	for i := 0; i < n; i++ {
		src := spectrumSourceIndex(i, n, len(values))
		v := spectrumValue(values, src)
		idx := int(v * float32(len(spectrumRamp)-1))
		r := spectrumRamp[idx]
		b.WriteRune(r)
		b.WriteRune(r)
	}
	return b.String()
}

// spectrumSourceIndex 把显示柱映射回定长频谱的源索引：源柱多于显示柱时
// 等距抽样，避免只画最左边的低频。
func spectrumSourceIndex(bar, bars, srcLen int) int {
	if srcLen > bars {
		return bar * srcLen / bars
	}
	return bar
}

func spectrumValue(values []float32, i int) float32 {
	if i < 0 || i >= len(values) {
		return 0
	}
	v := values[i]
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// spectrumUnitHeight 把 0..1 的柱值映射成 0..rows*8 个 1/8 格高度。
// 只要 v>0 至少占 1/8 格，避免有声音却完全看不见；无数据严格为 0。
func spectrumUnitHeight(v float32, rows int) int {
	if v <= 0 || rows <= 0 {
		return 0
	}
	if v > 1 {
		v = 1
	}
	units := int(math.Ceil(float64(v) * float64(rows*8)))
	if units < 1 {
		units = 1
	}
	if units > rows*8 {
		units = rows * 8
	}
	return units
}

// spectrumUnitBars 返回每根显示柱的高度（1/8 格单位）与柱数。
func spectrumUnitBars(width, rows int, values []float32) ([]int, int) {
	if !spectrumHasData(values) || rows <= 0 {
		return nil, 0
	}
	n := spectrumBarCount(width)
	if n <= 0 {
		return nil, 0
	}
	units := make([]int, n)
	for i := 0; i < n; i++ {
		units[i] = spectrumUnitHeight(spectrumValue(values, spectrumSourceIndex(i, n, len(values))), rows)
	}
	return units, n
}

// spectrumGrid 生成自上而下的多行柱状网格，每根柱占 2 列。没有数据时返回 nil，
// 调用方不会画出任何空块。
func spectrumGrid(width, rows int, values []float32) [][]rune {
	units, n := spectrumUnitBars(width, rows, values)
	if n == 0 {
		return nil
	}
	grid := make([][]rune, rows)
	for r := range grid {
		grid[r] = make([]rune, n*2)
		for c := range grid[r] {
			grid[r][c] = ' '
		}
	}
	for i, u := range units {
		for level := 0; level < rows; level++ {
			fill := u - level*8
			if fill <= 0 {
				break
			}
			if fill > 8 {
				fill = 8
			}
			row := rows - 1 - level
			grid[row][i*2] = spectrumBlocks[fill]
			grid[row][i*2+1] = spectrumBlocks[fill]
		}
	}
	return grid
}

// drawSpectrumRows 把多行柱状网格着色。truecolor 下从左到右由主题主色渐变到
// 暖粉色；16 色/256 色降级为单一主色，避免相近色在低色深里糊成一团。
func drawSpectrumRows(width, rows int, values []float32, accent color.Color, gradient bool) []string {
	grid := spectrumGrid(width, rows, values)
	if len(grid) == 0 {
		return nil
	}
	n := len(grid[0]) / 2
	out := make([]string, len(grid))
	if !gradient || accent == nil {
		style := lipgloss.NewStyle().Foreground(accent)
		for i, row := range grid {
			line := string(row)
			if strings.TrimSpace(line) == "" {
				continue
			}
			out[i] = style.Render(line)
		}
		return out
	}
	palette := spectrumPalette(accent, n)
	for i, row := range grid {
		var b strings.Builder
		for bar := 0; bar < n; bar++ {
			r := row[bar*2]
			if r == ' ' {
				b.WriteString("  ")
				continue
			}
			b.WriteString(sgrRGB(palette[bar]))
			b.WriteRune(r)
			b.WriteRune(r)
		}
		if b.Len() == 0 {
			continue
		}
		b.WriteString("\x1b[m")
		out[i] = b.String()
	}
	return out
}

// spectrumPalette 生成主色到暖粉的等距渐变，t 随柱位置增大。
func spectrumPalette(accent color.Color, n int) []color.Color {
	if n <= 0 {
		return nil
	}
	warm := lipgloss.Color("#FF6FA8")
	pal := make([]color.Color, n)
	for i := 0; i < n; i++ {
		t := 0.0
		if n > 1 {
			t = float64(i) / float64(n-1)
		}
		pal[i] = blendColor(accent, warm, t*0.9)
	}
	return pal
}

// sgrRGB 直接生成 truecolor 前景序列；柱子逐根着色时比构造大量样式更轻。
func sgrRGB(c color.Color) string {
	if c == nil {
		return "\x1b[39m"
	}
	r, g, b, _ := c.RGBA()
	return fmt.Sprintf("\x1b[38;2;%d;%d;%dm", uint8(r>>8), uint8(g>>8), uint8(b>>8))
}

// ---- 沉浸页几何 ----

const (
	rightCoverW = 8
	rightCoverH = 4

	// 封面按字符格换算像素：终端单元格约 8×16 像素。缓冲尺寸与显示尺寸
	// 用同一换算，确保右栏与沉浸页取到各自需要的像素图。
	coverCellPixelW = 8
	coverCellPixelH = 16
)

// coverPixelSize 把封面目标字符格尺寸换算成缓存请求的像素尺寸。
func coverPixelSize(cellsW, cellsH int) (int, int) {
	if cellsW <= 0 || cellsH <= 0 {
		return 0, 0
	}
	return cellsW * coverCellPixelW, cellsH * coverCellPixelH
}

type immersiveScene struct {
	lines []string

	coverX, coverY, coverW, coverH int
	barX, barY, barW               int
	hasBar                         bool
	playX, playY, playW            int

	// 歌词区域几何与逐行来源索引，供鼠标点击行 seek。
	lyricX       int
	lyricY       int
	lyricW       int
	lyricH       int
	lyricRowLine []int

	// 频谱区域几何；spectrumH 为实际绘制出的行数，无数据时为 0。
	spectrumX int
	spectrumY int
	spectrumW int
	spectrumH int
}

// immersiveControls 按终端宽度选择控制提示，窄屏也保留退出与播放键，
// 避免整行被截断后丢掉最右边的 Esc/q 提示。
func immersiveControls(width int, icon string) string {
	if width >= 78 {
		return "⏮ b    " + icon + " Space    n ⏭    ←/→ 快进 · +/- 音量 · l 歌词 · i/Esc/q 退出"
	}
	if width >= 52 {
		return "⏮ b    " + icon + " Space    n ⏭    +/- 音量 · l 歌词 · i/Esc/q 退出"
	}
	return "⏮b " + icon + " Space n⏭ +/- l歌词 i/Esc/q退出"
}

// immersiveSpectrumRows 按终端高度决定频谱瀑布行数：约占可用高度的三分之一，
// 保底 4 行、封顶 14 行；空间不够时由沉浸页再压缩，优先保证歌词与底栏。
func immersiveSpectrumRows(h int) int {
	if h <= 0 {
		return 0
	}
	rows := (h - 3) / 3
	if rows < 4 {
		rows = 4
	}
	if rows > 14 {
		rows = 14
	}
	// 标题 2 行 + 歌词至少 3 行 + 底部进度/控制 2 行之外的余量才给频谱；
	// 能保住 4 行时按余量压缩，保不住则维持保底值，由布局裁剪。
	if maxRows := h - 9; rows > maxRows && maxRows >= 4 {
		rows = maxRows
	}
	return rows
}

// spectrumGradient 只在 truecolor 下启用彩色渐变；16/256 色与未知配置
// 走单一主色，保证低色深终端也能分清柱子的高低。
func (m Model) spectrumGradient() bool {
	return m.colorProfile == colorprofile.TrueColor || m.colorProfile == colorprofile.Unknown
}

func (m Model) spectrumAccent() color.Color {
	if m.spectrumGradient() {
		return m.theme.Accent
	}
	p := m.colorProfile
	if p == colorprofile.Unknown {
		p = colorprofile.ANSI
	}
	if p > colorprofile.ANSI256 {
		p = colorprofile.ANSI256
	}
	if c := p.Convert(m.theme.Accent); c != nil {
		return c
	}
	return m.theme.Accent
}

func (m Model) immersiveScene() immersiveScene {
	w, h := m.width, m.height
	var sc immersiveScene
	if w <= 0 || h <= 0 {
		return sc
	}
	st := playerState(m.playback)
	pos := st.Position

	title := "未在播放"
	if m.nowSong.Title != "" {
		title = m.nowSong.Title
	}
	artist := "在列表按 Enter 播放"
	if a := artistLine(m.nowSong); a != "" {
		artist = a
	}
	if m.nowSong.Album != "" {
		artist += " · " + m.nowSong.Album
	}
	if m.queueSource != "" {
		artist += " · " + m.queueSource
	}

	// ---- 左右分栏：左侧封面、右侧标题/歌词/频谱 ----
	bodyLast := h - 4 // h-3 是底栏上方留白，h-2 进度，h-1 控制提示
	if bodyLast < 0 {
		bodyLast = -1
	}
	bodyH := bodyLast + 1
	showCover := w >= 50 && h >= 16 && bodyH >= 6
	coverW, coverH := 0, 0
	if showCover {
		coverW = clampInt(w/4, 10, 28)
		coverH = coverW / 2
		if coverH < 3 {
			coverH = 3
		}
		if maxH := max(3, bodyH/2); coverH > maxH {
			coverH = maxH
		}
		coverW = coverH * 2
		if coverW > w/3 {
			coverW = max(6, w/3)
			coverH = coverW / 2
		}
	}
	leftW := 0
	if showCover {
		leftW = coverW + 2
	}
	gap := 0
	if showCover {
		gap = 2
	}
	rightX := leftW + gap
	rightW := w - rightX
	if rightW < 12 {
		// 太窄时明确降级：隐藏封面，右栏占满整屏，歌词不缩成破行。
		showCover = false
		coverW, coverH = 0, 0
		leftW, gap = 0, 0
		rightX = 0
		rightW = w
	}
	if rightW <= 0 {
		return sc
	}

	leftRows := make([]string, max(0, bodyH))
	rightRows := make([]string, max(0, bodyH))
	blankRight := strings.Repeat(" ", rightW)
	blankLeft := strings.Repeat(" ", leftW)
	for i := 0; i < bodyH; i++ {
		leftRows[i] = blankLeft
		rightRows[i] = blankRight
	}
	setRight := func(y int, line string) {
		if y >= 0 && y < bodyH {
			rightRows[y] = centerText(line, rightW)
		}
	}
	setRight(0, m.ui.AccentBold(fit(title, rightW)))
	setRight(1, m.ui.Muted(fit(artist, rightW)))

	values := m.displaySpectrumValues()
	specRows := immersiveSpectrumRows(h)
	specTop := bodyLast - specRows + 1
	// 至少保留标题 2 行与从第 3 行开始的歌词 3 行；空间不足时压缩频谱而不是挤掉歌词。
	if minSpecTop := 3 + 3; specTop < minSpecTop {
		specRows = max(0, bodyLast-minSpecTop+1)
		specTop = bodyLast - specRows + 1
	}
	if specRows < 0 {
		specRows = 0
	}
	specLines := drawSpectrumRows(rightW, specRows, values, m.spectrumAccent(), m.spectrumGradient())
	if len(specLines) > 0 {
		for i, line := range specLines {
			if line == "" {
				continue
			}
			y := specTop + i
			if y >= 0 && y < bodyH {
				rightRows[y] = padRight(line, rightW)
			}
		}
		sc.spectrumY = specTop
		sc.spectrumH = len(specLines)
		sc.spectrumX = rightX
		sc.spectrumW = rightW
	}

	// 歌词占用频谱上方的区域，并按该区域垂直居中；窗口本身仍以当前行为中心。
	upperBottom := specTop
	if len(specLines) == 0 {
		upperBottom = bodyH
	}
	upperH := upperBottom - 3
	if upperH < 0 {
		upperH = 0
	}
	lyricH := immersiveLyricHeight(h)
	if lyricH > upperH {
		lyricH = upperH
	}
	lyricY := 3
	if upperH > lyricH {
		lyricY += (upperH - lyricH) / 2
	}
	lyricRows := m.immersiveLyricRowsWidth(lyricH, pos, max(1, rightW-2))
	for i, row := range lyricRows {
		setRight(lyricY+i, row.text)
	}

	sc.coverX, sc.coverY, sc.coverW, sc.coverH = 0, 0, coverW, coverH
	if showCover && coverW > 0 && coverH > 0 {
		coverY := (bodyH - coverH) / 2
		coverY = clampInt(coverY, 0, max(0, bodyH-coverH))
		coverX := max(0, (leftW-coverW)/2)
		sc.coverX, sc.coverY = coverX, coverY
		for i, line := range m.coverPlaceholder(coverW, coverH) {
			y := coverY + i
			if y < 0 || y >= bodyH {
				continue
			}
			leftRows[y] = padRight(strings.Repeat(" ", coverX)+line, leftW)
		}
	}

	// ---- 拼行：左栏 + 间隔 + 右栏 ----
	rows := make([]string, h)
	blankRow := strings.Repeat(" ", w)
	for i := range rows {
		rows[i] = blankRow
	}
	for y := 0; y < bodyH; y++ {
		left := leftRows[y]
		if leftW <= 0 {
			left = ""
		}
		right := rightRows[y]
		if rightW <= 0 {
			right = ""
		}
		rows[y] = padRight(left, leftW) + strings.Repeat(" ", gap) + padRight(right, rightW)
	}

	// ---- 底栏：进度、控制提示保持整屏居中 ----
	barW := clampInt(w/3, 12, 48)
	prefix := fmtTime(pos) + " "
	suffix := " " + fmtTime(st.Duration) + " · 剩余 " + fmtTime(st.Duration-pos)
	bar := progressBar(barW, pos, st.Duration)
	progressLine := prefix + bar + suffix
	sc.hasBar = true
	sc.barW = barW
	if h >= 2 {
		rows[h-2] = centerText(progressLine, w)
	}
	icon := "⏹"
	switch st.Status {
	case player.StatusPlaying:
		icon = "⏸"
	case player.StatusPaused:
		icon = "▶"
	}
	controls := immersiveControls(w, icon)
	if h >= 1 {
		rows[h-1] = centerText(m.ui.Muted(controls), w)
	}

	sc.lines = rows
	sc.lyricX, sc.lyricW, sc.lyricY, sc.lyricH = rightX, rightW, lyricY, lyricH
	sc.lyricRowLine = make([]int, len(lyricRows))
	for i, row := range lyricRows {
		sc.lyricRowLine[i] = row.index
	}

	if h >= 2 {
		plW := lipgloss.Width(progressLine)
		plX := max(0, (w-plW)/2)
		sc.barX = plX + lipgloss.Width(prefix)
		sc.barY = h - 2
	}
	if h >= 1 {
		ctlW := lipgloss.Width(controls)
		ctlX := max(0, (w-ctlW)/2)
		iconIdx := strings.Index(controls, icon)
		if iconIdx < 0 {
			iconIdx = 0
		}
		sc.playX = ctlX + lipgloss.Width(controls[:iconIdx])
		sc.playY = h - 1
		sc.playW = lipgloss.Width(icon)
	}
	return sc
}

func (m Model) renderImmersiveScene() string {
	sc := m.immersiveScene()
	if len(sc.lines) == 0 {
		return ""
	}
	return fitScreen(strings.Join(sc.lines, "\n"), m.width, m.height)
}

// viewImages 只引用已缓存图片，不在 View 里下载或解码。
// 图片协议关闭时不放任何图片；账号头像额外要求账号页且加载成功。
func (m Model) viewImages() []tea.Image {
	if m.settings.ImageProtocol == "off" {
		return nil
	}
	imgs := make([]tea.Image, 0, 2)
	if m.cover.img != nil && m.cover.key != "" {
		if m.immersive {
			sc := m.immersiveScene()
			if sc.coverW > 0 && sc.coverH > 0 {
				imgs = append(imgs, tea.Image{
					Image:  m.cover.img,
					Key:    m.cover.key,
					X:      sc.coverX,
					Y:      sc.coverY,
					Width:  sc.coverW,
					Height: sc.coverH,
					Fit:    tea.FitContain,
				})
			}
		} else if m.page == PageFM {
			sc := m.fmScene(max(0, m.layout.ContentWidth-2), m.contentInnerHeight())
			if sc.coverW > 0 && sc.coverH > 0 {
				imgs = append(imgs, tea.Image{
					Image:  m.cover.img,
					Key:    m.cover.key,
					X:      m.layout.NavWidth + 1 + sc.coverX,
					Y:      1 + sc.coverY,
					Width:  sc.coverW,
					Height: sc.coverH,
					Fit:    tea.FitContain,
				})
			}
		} else if l := m.layout; l.RightVisible {
			imgs = append(imgs, tea.Image{
				Image:  m.cover.img,
				Key:    m.cover.key,
				X:      l.Width - l.RightWidth + 1,
				Y:      2,
				Width:  rightCoverW,
				Height: rightCoverH,
				Fit:    tea.FitContain,
			})
		}
	}
	if avatar, ok := m.accountAvatarImage(); ok {
		imgs = append(imgs, avatar)
	}
	if len(imgs) == 0 {
		return nil
	}
	return imgs
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
