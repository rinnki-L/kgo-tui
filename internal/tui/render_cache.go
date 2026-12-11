package tui

import (
	"fmt"
	"image/color"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/rinnki-L/kgo-tui/internal/theme"
)

// cachedStyle 缓存“对任意单行文本都只是前后包一层 ANSI 序列”的样式。
// theme.Styles 里的样式只设置前景/背景/粗体，正是这种形态；直接使用缓存
// 的前后缀可以省掉每帧 lipgloss 内部的 Builder、颜色串与 Styled 分配。
type cachedStyle struct {
	style lipgloss.Style
	open  string
	close string
	fixed bool // open/close 对任意单行文本成立
}

// newCachedStyle 探测样式是否只是前后包装；不是则保留原样式走慢路径。
func newCachedStyle(s lipgloss.Style) cachedStyle {
	const probe = "kgo-probe"
	out := s.Render(probe)
	i := strings.Index(out, probe)
	if i < 0 {
		return cachedStyle{style: s}
	}
	open, close := out[:i], out[i+len(probe):]
	if s.Render("kgo-probe-longer") != open+"kgo-probe-longer"+close {
		return cachedStyle{style: s}
	}
	return cachedStyle{style: s, open: open, close: close, fixed: true}
}

// Render 与 style.Render 逐字节一致；多行文本回退到 lipgloss。
func (c cachedStyle) Render(s string) string {
	if !c.fixed || strings.IndexByte(s, '\n') >= 0 {
		return c.style.Render(s)
	}
	return c.open + s + c.close
}

// frameKey 唯一确定一组面板边框片段。
type frameKey struct {
	innerW  int
	focused bool
}

// frameSkins 是某个宽度下可复用的边框片段。
type frameSkins struct {
	top    string // 无标题顶边
	left   string // 左边框
	bottom string
}

// topKey 唯一确定一条带标题的顶边。
type topKey struct {
	innerW  int
	focused bool
	title   string
}

// renderKit 是每帧渲染共用的样式与边框缓存；随主题重建，由 Model 以指针共享。
// 只在主循环（View/渲染）里使用，不做并发保护。
type renderKit struct {
	theme  theme.Theme
	styles theme.Styles

	border      cachedStyle
	focusBorder cachedStyle
	text        cachedStyle
	bold        cachedStyle
	muted       cachedStyle
	faint       cachedStyle
	lyricNear   cachedStyle
	lyricMid    cachedStyle
	lyricFar    cachedStyle
	accent      cachedStyle
	accentBold  cachedStyle
	playing     cachedStyle
	playingBold cachedStyle
	warning     cachedStyle
	errStyle    cachedStyle
	selection   cachedStyle
	panelStyle  cachedStyle

	frames map[frameKey]frameSkins
	tops   map[topKey]string
}

func newRenderKit(t theme.Theme, s theme.Styles) *renderKit {
	k := &renderKit{theme: t, styles: s}
	k.border = newCachedStyle(s.Border)
	k.focusBorder = newCachedStyle(s.FocusBorder)
	k.text = newCachedStyle(s.Text)
	k.bold = newCachedStyle(s.Bold)
	k.muted = newCachedStyle(s.Muted)
	k.faint = newCachedStyle(s.Faint)
	// 沉浸歌词按与当前行的距离渐隐：near 用 Muted，far 用 Faint，
	// 中间一档在两者之间插值，避免只有“亮/暗”两级跳变。
	k.lyricNear = newCachedStyle(s.Muted)
	k.lyricMid = newCachedStyle(lipgloss.NewStyle().Foreground(blendColor(t.Muted, t.Faint, 0.55)))
	k.lyricFar = newCachedStyle(s.Faint)
	k.accent = newCachedStyle(s.Accent)
	k.accentBold = newCachedStyle(s.AccentBold)
	k.playing = newCachedStyle(s.Playing)
	k.playingBold = newCachedStyle(s.Playing.Bold(true))
	k.warning = newCachedStyle(s.Warning)
	k.errStyle = newCachedStyle(s.Error)
	k.selection = newCachedStyle(s.Selection)
	k.panelStyle = newCachedStyle(s.Panel)
	k.frames = make(map[frameKey]frameSkins, 8)
	k.tops = make(map[topKey]string, 16)
	return k
}

// frame 返回给定内容宽度的边框片段，按需构建并缓存。
func (k *renderKit) frame(innerW int, focused bool) frameSkins {
	key := frameKey{innerW: innerW, focused: focused}
	if v, ok := k.frames[key]; ok {
		return v
	}
	border := k.border
	if focused {
		border = k.focusBorder
	}
	horiz := strings.Repeat("─", innerW)
	left := border.Render("│")
	v := frameSkins{
		top:    border.Render("╭") + border.Render(horiz) + border.Render("╮"),
		left:   left,
		bottom: border.Render("╰") + border.Render(horiz) + border.Render("╯"),
	}
	if len(k.frames) >= 32 {
		clear(k.frames)
	}
	k.frames[key] = v
	return v
}

// top 返回带标题的顶边；标题变化不多，按 (宽度, 聚焦, 标题) 缓存。
func (k *renderKit) top(innerW int, focused bool, title string) string {
	key := topKey{innerW: innerW, focused: focused, title: title}
	if v, ok := k.tops[key]; ok {
		return v
	}
	border := k.border
	titleStyle := k.text
	if focused {
		border = k.focusBorder
		titleStyle = k.accentBold
	}
	var v string
	tw := lipgloss.Width(title)
	if title == "" || innerW < tw+3 || innerW < 4 {
		v = border.Render("╭") + border.Render(strings.Repeat("─", innerW)) + border.Render("╮")
	} else {
		if tw > innerW-3 {
			title = truncateText(title, innerW-3)
			tw = lipgloss.Width(title)
		}
		fill := innerW - 3 - tw
		if fill < 0 {
			fill = 0
		}
		v = border.Render("╭") + border.Render("─") + " " + titleStyle.Render(title) + " " +
			border.Render(strings.Repeat("─", fill)) + border.Render("╮")
	}
	if len(k.tops) >= 128 {
		clear(k.tops)
	}
	k.tops[key] = v
	return v
}

// 以下是渲染入口：与 theme.Styles 对应，逐字节等价但省去每帧样式重建。

func (k *renderKit) Border(s string) string      { return k.border.Render(s) }
func (k *renderKit) FocusBorder(s string) string { return k.focusBorder.Render(s) }
func (k *renderKit) Text(s string) string        { return k.text.Render(s) }
func (k *renderKit) Bold(s string) string        { return k.bold.Render(s) }
func (k *renderKit) Muted(s string) string       { return k.muted.Render(s) }
func (k *renderKit) Faint(s string) string       { return k.faint.Render(s) }
func (k *renderKit) LyricNear(s string) string   { return k.lyricNear.Render(s) }
func (k *renderKit) LyricMid(s string) string    { return k.lyricMid.Render(s) }
func (k *renderKit) LyricFar(s string) string    { return k.lyricFar.Render(s) }
func (k *renderKit) Accent(s string) string      { return k.accent.Render(s) }
func (k *renderKit) AccentBold(s string) string  { return k.accentBold.Render(s) }
func (k *renderKit) Playing(s string) string     { return k.playing.Render(s) }
func (k *renderKit) PlayingBold(s string) string { return k.playingBold.Render(s) }
func (k *renderKit) Warning(s string) string     { return k.warning.Render(s) }
func (k *renderKit) Error(s string) string       { return k.errStyle.Render(s) }
func (k *renderKit) Selection(s string) string   { return k.selection.Render(s) }
func (k *renderKit) Panel(s string) string       { return k.panelStyle.Render(s) }

// blendColor 在 a、b 之间线性插值，返回可直接给 lipgloss 的十六进制颜色。
// theme 的颜色可能是任意 color.Color（含 ANSI 降级色），统一通过 RGBA 取值。
func blendColor(a, b color.Color, t float64) color.Color {
	if t <= 0 {
		return a
	}
	if t >= 1 {
		return b
	}
	ar, ag, ab, _ := a.RGBA()
	br, bg, bb, _ := b.RGBA()
	mix := func(x, y uint32) uint8 {
		return uint8((float64(x)*(1-t) + float64(y)*t) / 257)
	}
	return lipgloss.Color(fmt.Sprintf("#%02X%02X%02X", mix(ar, br), mix(ag, bg), mix(ab, bb)))
}
