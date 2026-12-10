package tui

import (
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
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

// lyricRowGroup 渲染一条歌词在沉浸页中的主行与副行。
func (m Model) lyricRowGroup(line kugou.LyricLine, pos time.Duration, current bool) []string {
	layers := lyricModeLayers(line, m.lyric.mode)
	rows := []string{m.renderLyricMainLine(line, pos, current)}
	for _, sub := range layers.subs {
		text := sub
		if !current {
			text = truncateText(sub, max(1, m.width-4))
			rows = append(rows, m.ui.Faint(text))
			continue
		}
		rows = append(rows, m.ui.Muted(text))
	}
	return rows
}

// lyricWindow 选出一段以当前行为中心、总行数不超过 n 的歌词窗口。
func (m Model) lyricWindow(n, idx int, pos time.Duration) []string {
	groups := make([][]string, len(m.lyric.lines))
	for i := range m.lyric.lines {
		groups[i] = m.lyricRowGroup(m.lyric.lines[i], pos, i == idx)
	}
	start, end := idx, idx
	rows := len(groups[idx])
	// 上下交替扩展，优先向上，保证当前行尽量居中。
	for {
		added := false
		if start > 0 && rows+len(groups[start-1]) <= n {
			start--
			rows += len(groups[start])
			added = true
		}
		if end+1 < len(groups) && rows+len(groups[end+1]) <= n {
			end++
			rows += len(groups[end])
			added = true
		}
		if !added {
			break
		}
	}
	out := make([]string, 0, n)
	for i := start; i <= end; i++ {
		out = append(out, groups[i]...)
	}
	if len(out) > n {
		out = out[:n]
	}
	for len(out) < n {
		out = append(out, "")
	}
	return out
}
