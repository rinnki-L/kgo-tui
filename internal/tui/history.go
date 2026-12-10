package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
)

// 播放历史页：概念版只有历史上报端点、没有读取端点，因此这里只记录本次
// 运行真正起播过的曲目（本地内存，最多 historyLimit 首），不伪造服务端数据。

const historyLimit = 30

type historyState struct {
	songs []kugou.Song
}

// recordHistory 把刚起播的曲目移到本地历史最前；同一曲目只保留一条。
func (m *Model) recordHistory(song kugou.Song) {
	if strings.TrimSpace(song.Title) == "" && song.Hash == "" {
		return
	}
	next := make([]kugou.Song, 0, min(historyLimit, len(m.history.songs)+1))
	next = append(next, song)
	for _, old := range m.history.songs {
		if sameSong(old, song) {
			continue
		}
		if len(next) >= historyLimit {
			break
		}
		next = append(next, old)
	}
	m.history.songs = next
}

// openHistory 从账号页进入本地播放历史；不压返回栈，Esc/h 直接回到账号页。
func (m *Model) openHistory() {
	m.historyOpen = true
	m.focus = FocusContent
	m.setContentState(contentState{})
	m.clampContent(m.contentInnerHeight())
	m.historyStatus()
}

func (m *Model) closeHistory() {
	m.historyOpen = false
	m.setContentState(contentState{})
	m.setPageStatus()
}

// handleHistoryKey 处理播放历史页的页面键；其余按键继续交给全局层。
func (m *Model) handleHistoryKey(k string) (tea.Cmd, bool) {
	switch k {
	case "esc", "backspace", "q", "h":
		m.closeHistory()
		return nil, true
	case "enter":
		return m.playSelected(), true
	case "x", "delete":
		m.requestClearHistory()
		return nil, true
	case "r":
		m.historyStatus()
		return nil, true
	case "c":
		return m.toggleFavorite(), true
	case "a":
		m.insertNext()
		return nil, true
	}
	return nil, false
}

func (m *Model) historyStatus() {
	if len(m.history.songs) == 0 {
		m.status = "播放历史为空 · 播放歌曲后自动记录 · / 搜索"
		return
	}
	if m.auth == authLoggedOut {
		m.status = "本地播放历史 · 最近 " + itoa(len(m.history.songs)) + " 首 · 未登录不可回放 · F5 扫码"
		return
	}
	m.status = "播放历史 · 本地最近 " + itoa(len(m.history.songs)) + " 首 · Enter 回放 · x 清空"
}

func (m *Model) requestClearHistory() {
	if len(m.history.songs) == 0 {
		m.status = "播放历史已经是空的 · Enter 回放已记录曲目"
		return
	}
	m.pushModal(Modal{Kind: ModalClearHistory, Title: "清空播放历史", Focus: 0})
}

func (m *Model) confirmClearHistory() {
	m.modals = m.modals[:len(m.modals)-1]
	m.history.songs = nil
	m.setContentState(contentState{})
	m.historyStatus()
	m.status = "已清空本地播放历史 · 播放歌曲后会重新记录"
}

// historyStateLines 是空历史/未登录状态页；有记录时走歌曲表格。
func (m Model) historyStateLines() []string {
	if m.auth == authLoggedOut {
		return []string{
			"暂无本地播放历史",
			"本地历史只记录本次运行真正起播的歌曲",
			"F5 扫码后可回放 · / 搜索",
		}
	}
	return []string{
		"暂无播放历史",
		"播放任意歌曲后会自动记录最近 " + itoa(historyLimit) + " 首",
		"去每日推荐按 Enter 播放 · / 搜索",
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
