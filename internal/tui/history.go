package tui

import (
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/history"
	"github.com/rinnki-L/kgo-tui/internal/kugou"
)

// 播放历史页：概念版只有历史上报端点、没有读取端点，因此这里只记录
// 真正起播过的曲目。记录优先持久化到按账号隔离的本地文件；文件损坏或
// 不可写时回退为本次会话内存记录，并在页面上提示。

const historyLimit = 30

// HistoryStore 是播放历史持久化的窄接口。userID 为空表示未登录，
// 对应 anonymous 文件；实现必须按账号隔离存储。
type HistoryStore interface {
	Load(userID string) ([]history.Entry, error)
	Add(userID string, entry history.Entry) error
	Clear(userID string) error
}

// WithHistoryStore 注入播放历史存储；nil 时保持仅内存记录（测试与离线可用）。
func WithHistoryStore(store HistoryStore) Option {
	return func(m *Model) {
		m.historyStore = store
	}
}

type historyState struct {
	songs []kugou.Song
}

type historyLoadedMsg struct {
	gen     uint64
	userID  string
	entries []history.Entry
	err     error
}

type historyPersistMsg struct {
	gen    uint64
	userID string
	action string // add / clear
	err    error
}

// recordHistory 把刚起播的曲目移到本地历史最前；同一曲目只保留一条，并异步
// 写入当前账号的历史文件。内存更新始终生效，持久化失败只影响文件。
func (m *Model) recordHistory(song kugou.Song) tea.Cmd {
	if strings.TrimSpace(song.Title) == "" && song.Hash == "" {
		return nil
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
	return m.persistHistoryAdd(song)
}

// persistHistoryAdd 把一次起播写入当前账号的历史文件；未注入存储时无动作。
func (m *Model) persistHistoryAdd(song kugou.Song) tea.Cmd {
	if m.historyStore == nil {
		return nil
	}
	gen := m.historyGen
	userID := m.historyUser
	store := m.historyStore
	entry := historyEntry(song)
	return func() tea.Msg {
		return historyPersistMsg{gen: gen, userID: userID, action: "add", err: store.Add(userID, entry)}
	}
}

// historyEntry 把在线曲目转换成可持久化的历史条目。
func historyEntry(song kugou.Song) history.Entry {
	return history.Entry{
		Hash:     song.Hash,
		Title:    song.Title,
		Artists:  append([]string(nil), song.Artists...),
		Album:    song.Album,
		Duration: song.Duration,
		CoverURL: song.CoverURL,
		PlayedAt: time.Now(),
	}
}

// historySong 把持久化条目还原成列表项；历史回放只依赖 hash 与展示字段。
func historySong(entry history.Entry) kugou.Song {
	return kugou.Song{
		Hash:     entry.Hash,
		Title:    entry.Title,
		Artists:  append([]string(nil), entry.Artists...),
		Album:    entry.Album,
		Duration: entry.Duration,
		CoverURL: entry.CoverURL,
	}
}

// loadHistory 启动一次新的历史读取：推进代次后异步读取当前账号历史。
func (m *Model) loadHistory() tea.Cmd {
	if m.historyStore == nil {
		return nil
	}
	m.historyGen++
	return m.historyLoadCmd()
}

// historyLoadCmd 用当前代次生成读取命令；不推进代次，供 Model 值接收者的
// Init 使用（Init 对代次的修改不会传回调用方）。
func (m Model) historyLoadCmd() tea.Cmd {
	if m.historyStore == nil {
		return nil
	}
	gen := m.historyGen
	userID := m.historyUser
	store := m.historyStore
	return func() tea.Msg {
		entries, err := store.Load(userID)
		return historyLoadedMsg{gen: gen, userID: userID, entries: entries, err: err}
	}
}

// switchHistoryUser 切换到指定账号的历史文件：先清空内存，再异步加载。
// 账号未变化且已加载时保持现状，避免每次资料刷新都清空列表。
func (m *Model) switchHistoryUser(userID string) tea.Cmd {
	if m.historyStore == nil {
		m.historyUser = userID
		return nil
	}
	if m.historyUser == userID && m.historyLoaded {
		return nil
	}
	m.historyUser = userID
	m.history = historyState{}
	m.historyLoaded = false
	m.historyErr = nil
	m.historyGen++
	return m.historyLoadCmd()
}

// historyStoreReset 在切换/退出登录的会话重置里清空内存与已加载标记，
// 但保留存储引用，等新账号确定后再由 switchHistoryUser 载入对应文件。
func (m *Model) historyStoreReset() {
	m.history = historyState{}
	m.historyUser = ""
	m.historyLoaded = false
	m.historyErr = nil
	m.historyGen++
}

// onHistoryLoadedMsg 应用读取结果；损坏或不可读时保留错误提示，内存记录继续可用。
func (m *Model) onHistoryLoadedMsg(msg historyLoadedMsg) {
	if msg.gen != m.historyGen || msg.userID != m.historyUser {
		return
	}
	m.historyLoaded = true
	if msg.err != nil {
		m.historyErr = msg.err
		if m.historyOpen {
			m.status = "播放历史读取失败，仅保留本次会话记录 · x 清空后可重建"
		}
		return
	}
	m.historyErr = nil
	songs := make([]kugou.Song, 0, min(historyLimit, len(msg.entries)))
	for _, entry := range msg.entries {
		if len(songs) >= historyLimit {
			break
		}
		if strings.TrimSpace(entry.Title) == "" && entry.Hash == "" {
			continue
		}
		songs = append(songs, historySong(entry))
	}
	m.history.songs = songs
	if m.historyOpen {
		m.historyStatus()
	}
}

// onHistoryPersistMsg 处理写入/清空结果；失败时保留内存数据并提示页面。
func (m *Model) onHistoryPersistMsg(msg historyPersistMsg) {
	if msg.gen != m.historyGen || msg.userID != m.historyUser {
		return
	}
	if msg.err != nil {
		m.historyErr = msg.err
		if m.historyOpen {
			m.status = "播放历史保存失败，本次记录仅在内存中 · x 清空后可重建"
		}
		return
	}
	m.historyErr = nil
	if msg.action == "clear" {
		m.historyErr = nil
	}
}

// openHistory 从账号页进入本地播放历史；不压返回栈，Esc/h 直接回到账号页。
func (m *Model) openHistory() tea.Cmd {
	m.historyOpen = true
	m.focus = FocusContent
	m.setContentState(contentState{})
	m.clampContent(m.contentInnerHeight())
	if m.historyStore != nil && !m.historyLoaded {
		return m.loadHistory()
	}
	m.historyStatus()
	return nil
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
		return m.loadHistory(), true
	case "c":
		return m.toggleFavorite(), true
	case "a":
		m.insertNext()
		return nil, true
	}
	return nil, false
}

func (m *Model) historyStatus() {
	if m.historyErr != nil {
		m.status = "播放历史文件不可用，仅保留本次会话记录 · x 清空后可重建"
		return
	}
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
	if len(m.history.songs) == 0 && m.historyErr == nil {
		m.status = "播放历史已经是空的 · Enter 回放已记录曲目"
		return
	}
	m.pushModal(Modal{Kind: ModalClearHistory, Title: "清空播放历史", Focus: 0})
}

// confirmClearHistory 清空内存并异步删除当前账号的历史文件。
// 同时推进历史代次，让清空过程中到达的旧加载结果失效。
func (m *Model) confirmClearHistory() tea.Cmd {
	m.modals = m.modals[:len(m.modals)-1]
	m.history.songs = nil
	m.historyErr = nil
	m.setContentState(contentState{})
	m.historyStatus()
	m.status = "已清空本地播放历史 · 播放歌曲后会重新记录"
	if m.historyStore == nil {
		return nil
	}
	m.historyGen++
	gen := m.historyGen
	userID := m.historyUser
	store := m.historyStore
	return func() tea.Msg {
		return historyPersistMsg{gen: gen, userID: userID, action: "clear", err: store.Clear(userID)}
	}
}

// historyStateLines 是空历史/未登录状态页；有记录时走歌曲表格。
func (m Model) historyStateLines() []string {
	if m.historyErr != nil {
		return []string{
			"播放历史文件不可用",
			"本次运行仍会记录，但重启后丢失",
			"x 清空并重建 · r 重试读取 · / 搜索",
		}
	}
	if m.auth == authLoggedOut {
		return []string{
			"暂无本地播放历史",
			"本地历史只记录真正起播过的歌曲",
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
