package tui

import (
	"context"
	"fmt"
	"image"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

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
	switch m.lyric.mode {
	case lyricTranslation:
		return "翻译"
	case lyricRoman:
		return "罗马音"
	case lyricCombined:
		return "组合"
	default:
		return "原文"
	}
}

func (m *Model) cycleLyricMode() {
	m.lyric.mode = (m.lyric.mode + 1) % 4
	m.status = "歌词模式：" + m.lyricModeName() + "（v1 仅保证原文）"
}

// lyricDisplayText 按当前模式选择歌词文本；缺失时退化到原文。
func lyricDisplayText(line kugou.LyricLine, mode lyricMode, pos time.Duration) string {
	switch mode {
	case lyricTranslation:
		if line.Translation != "" {
			return line.Translation
		}
	case lyricRoman:
		if line.Roman != "" {
			return line.Roman
		}
	case lyricCombined:
		out := line.Text
		if line.Translation != "" {
			out += " / " + line.Translation
		}
		return out
	}
	if len(line.Words) > 0 {
		return line.Text
	}
	return line.Text
}

// renderLyricLine 画一行歌词：KRC 有逐字时按进度高亮，否则整行高亮。
func (m Model) renderLyricLine(line kugou.LyricLine, pos time.Duration, current bool) string {
	text := lyricDisplayText(line, m.lyric.mode, pos)
	if !current {
		return m.styles.Faint.Render(text)
	}
	if len(line.Words) == 0 {
		return m.styles.AccentBold.Render(text)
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
		return m.styles.AccentBold.Render(text)
	}
	return b.String()
}

func (m Model) lyricLoadingLines(width int, n int) []string {
	if n < 1 {
		return nil
	}
	var lines []string
	switch {
	case m.lyric.loading:
		lines = []string{m.styles.Muted.Render("歌词加载中…")}
	case m.lyric.err != nil:
		lines = []string{
			m.styles.Error.Render("歌词加载失败：" + errReason(m.lyric.err)),
			m.styles.Faint.Render("按 r 重试 · 无歌词时仍可播放"),
		}
	case len(m.lyric.lines) == 0:
		lines = []string{
			m.styles.Muted.Render("暂无歌词"),
			m.styles.Faint.Render("可按 r 重试 · 纯音乐也正常"),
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

// immersiveLyricLines 生成以当前行居中的歌词窗口。
func (m Model) immersiveLyricLines(n int, pos time.Duration) []string {
	if n < 1 {
		return nil
	}
	if placeholder := m.lyricLoadingLines(0, n); placeholder != nil {
		return placeholder
	}
	idx := currentLyricIndex(m.lyric.lines, pos)
	radius := (n - 1) / 2
	start := idx - radius
	if idx < 0 {
		start = 0
	}
	if start < 0 {
		start = 0
	}
	if start+n > len(m.lyric.lines) {
		start = len(m.lyric.lines) - n
	}
	if start < 0 {
		start = 0
	}
	out := make([]string, 0, n)
	for i := start; i < start+n && i < len(m.lyric.lines); i++ {
		line := m.lyric.lines[i]
		if i == idx {
			out = append(out, m.renderLyricLine(line, pos, true))
		} else {
			out = append(out, m.styles.Faint.Render(truncateText(lyricDisplayText(line, m.lyric.mode, pos), max(1, m.width-4))))
		}
	}
	for len(out) < n {
		out = append(out, "")
	}
	return out
}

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
	m.coverGen++
	m.cover = coverState{}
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
		src := i
		if len(values) > n {
			src = i * len(values) / n
		}
		v := float32(0)
		if src < len(values) {
			v = values[src]
		}
		if v < 0 {
			v = 0
		}
		if v > 1 {
			v = 1
		}
		idx := int(v * float32(len(spectrumRamp)-1))
		r := spectrumRamp[idx]
		b.WriteRune(r)
		b.WriteRune(r)
	}
	return b.String()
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

	sc.lines = []string{
		m.styles.AccentBold.Render(fit(title, max(1, w-4))),
		m.styles.Muted.Render(fit(artist, max(1, w-4))),
		"",
	}

	coverW := clampInt(w/5, 10, 28)
	coverH := coverW / 2
	if coverH > h/3 {
		coverH = max(3, h/3)
		coverW = coverH * 2
	}
	if coverW < 8 {
		coverW = 8
		coverH = 4
	}
	sc.coverW, sc.coverH = coverW, coverH
	sc.lines = append(sc.lines, m.coverPlaceholder(coverW, coverH)...)
	sc.lines = append(sc.lines, "")

	lyricH := 7
	switch {
	case h < 22:
		lyricH = 3
	case h < 30:
		lyricH = 5
	}
	sc.lines = append(sc.lines, m.immersiveLyricLines(lyricH, pos)...)
	sc.lines = append(sc.lines, "")

	values := spectrumValues(m.playback)
	if bar := drawSpectrum(w-4, values); bar != "" {
		sc.lines = append(sc.lines, m.styles.Accent.Render(bar))
		sc.lines = append(sc.lines, "")
	}

	barW := clampInt(w/3, 12, 48)
	prefix := fmtTime(pos) + " "
	suffix := " " + fmtTime(st.Duration) + " · 剩余 " + fmtTime(st.Duration-pos)
	bar := progressBar(barW, pos, st.Duration)
	progressLine := prefix + bar + suffix
	sc.hasBar = true
	sc.barW = barW
	progressIdx := len(sc.lines)
	sc.lines = append(sc.lines, progressLine)

	icon := "⏹"
	switch st.Status {
	case player.StatusPlaying:
		icon = "⏸"
	case player.StatusPaused:
		icon = "▶"
	}
	playPrefix := "⏮ b    "
	controls := playPrefix + icon + " Space    n ⏭    ←/→ 快进 · +/- 音量 · l 歌词 · i/Esc/q 退出"
	controlsIdx := len(sc.lines)
	sc.lines = append(sc.lines, m.styles.Muted.Render(controls))

	top := (h - len(sc.lines)) / 2
	if top < 0 {
		top = 0
	}
	sc.coverX = max(0, (w-coverW)/2)
	sc.coverY = top
	// 封面占位从第 4 行开始（标题、歌手、空行）。
	sc.coverY += 3

	plW := lipgloss.Width(progressLine)
	plX := max(0, (w-plW)/2)
	sc.barX = plX + lipgloss.Width(prefix)
	sc.barY = top + progressIdx

	ctlW := lipgloss.Width(controls)
	ctlX := max(0, (w-ctlW)/2)
	sc.playX = ctlX + lipgloss.Width(playPrefix)
	sc.playY = top + controlsIdx
	sc.playW = lipgloss.Width(icon)
	return sc
}

func (m Model) renderImmersiveScene() string {
	sc := m.immersiveScene()
	if len(sc.lines) == 0 {
		return ""
	}
	body := placeLines(sc.lines, m.width, m.height, true)
	return fitScreen(body, m.width, m.height)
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
