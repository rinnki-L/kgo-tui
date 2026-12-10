package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
	"github.com/rinnki-L/kgo-tui/internal/player"
)

// fmState 是私人 FM 页的会话状态。FM 不走 player.Queue：每个推荐批次的
// 下一首由 PersonalFM 的游标（mark_list/sync_point/song_pool_id）驱动，
// 自然播完与手动切歌都回传上一首，交给服务端继续推荐。
type fmState struct {
	mode kugou.FMMode

	// active 表示 FM 已经接管当前播放；离开 FM 页不会停止它。
	active bool

	loading    bool // 调频中或拉取下一首中
	empty      bool // 服务端没有返回推荐
	playFailed bool // 推荐已拿到但起播失败
	err        error
	notice     string // 上报失败等需要持续显示的提示

	current    kugou.Song
	hasCurrent bool
	next       kugou.Song
	hasNext    bool
	liked      bool

	cursor kugou.FMCursor

	// endHandled 防止同一首自然播完后的失败被 tick 反复重试。
	endHandled bool

	gen     uint64
	playGen uint64
	feedGen uint64
}

func fmMode(mode kugou.FMMode) kugou.FMMode {
	if mode == "" {
		return kugou.FMModeNormal
	}
	return mode
}

func fmModeLabel(mode kugou.FMMode) string {
	switch fmMode(mode) {
	case kugou.FMModeSmall:
		return "小众"
	case kugou.FMModePeak:
		return "30 秒高潮"
	case kugou.FMModeRadio:
		return "电台"
	default:
		return "发现"
	}
}

func fmModeDesc(mode kugou.FMMode) string {
	switch fmMode(mode) {
	case kugou.FMModeSmall:
		return "挖掘小众作品，减少重复推荐"
	case kugou.FMModePeak:
		return "只推副歌高潮片段，快速试听"
	case kugou.FMModeRadio:
		return "电台连播，弱化单曲选择"
	default:
		return "结合红心与收听偏好持续推荐"
	}
}

// nextFMMode 按枚举循环切换频道；四个频道都是真实 mode，不做假入口。
func nextFMMode(mode kugou.FMMode) kugou.FMMode {
	switch fmMode(mode) {
	case kugou.FMModeNormal:
		return kugou.FMModeSmall
	case kugou.FMModeSmall:
		return kugou.FMModePeak
	case kugou.FMModePeak:
		return kugou.FMModeRadio
	default:
		return kugou.FMModeNormal
	}
}

// ---- 异步消息 ----

type fmTuneMsg struct {
	gen     uint64
	songs   []kugou.Song
	mark    string
	curMark string
	sync    int64
	pool    int64
	err     error
}

type fmNextMsg struct {
	gen       uint64
	completed bool
	songs     []kugou.Song
	mark      string
	curMark   string
	sync      int64
	pool      int64
	reportErr error
	err       error
}

type fmPlayMsg struct {
	gen  uint64
	song kugou.Song
	err  error
}

type fmFeedbackMsg struct {
	gen    uint64
	song   kugou.Song
	action kugou.FMAction
	err    error
}

type fmReportMsg struct {
	gen    uint64
	song   kugou.Song
	played bool
	err    error
}

// ---- 请求命令 ----

func fmTuneCmd(api kugou.MusicAPI, mode kugou.FMMode, gen uint64) tea.Cmd {
	return func() tea.Msg {
		res, err := api.PersonalFM(context.Background(), mode, kugou.FMCursor{Action: kugou.FMActionLogin})
		return fmTuneMsg{
			gen: gen, songs: res.Songs, mark: res.MarkList, curMark: res.CurMark,
			sync: res.SyncPoint, pool: res.SongPoolID, err: err,
		}
	}
}

// fmNextCmd 手动切下一首：回传当前曲目与播放进度，action=play。
func fmNextCmd(api kugou.MusicAPI, mode kugou.FMMode, cursor kugou.FMCursor, gen uint64) tea.Cmd {
	return func() tea.Msg {
		res, err := api.PersonalFM(context.Background(), mode, cursor)
		return fmNextMsg{
			gen: gen, songs: res.Songs, mark: res.MarkList, curMark: res.CurMark,
			sync: res.SyncPoint, pool: res.SongPoolID, err: err,
		}
	}
}

// fmEndAdvanceCmd 在自然播完时先上报完成，再按同一游标推进 FM。
// 上报失败不阻塞推进；拉取失败由调用方展示，不自动再跳。
func fmEndAdvanceCmd(api kugou.MusicAPI, mode kugou.FMMode, cursor kugou.FMCursor, song kugou.Song, gen uint64) tea.Cmd {
	return func() tea.Msg {
		reportErr := api.ReportPlay(context.Background(), song, true)
		res, err := api.PersonalFM(context.Background(), mode, cursor)
		return fmNextMsg{
			gen: gen, completed: true, songs: res.Songs, mark: res.MarkList,
			curMark: res.CurMark, sync: res.SyncPoint, pool: res.SongPoolID,
			reportErr: reportErr, err: err,
		}
	}
}

func fmPlayCmd(api kugou.MusicAPI, pb player.Playback, song kugou.Song, q kugou.Quality, gen uint64) tea.Cmd {
	return func() tea.Msg {
		if pb == nil {
			return fmPlayMsg{gen: gen, song: song, err: errors.New("未装配播放器")}
		}
		if api == nil {
			return fmPlayMsg{gen: gen, song: song, err: errors.New("数据服务未接入")}
		}
		src, err := api.SongURL(context.Background(), song, q)
		if err == nil {
			err = pb.Load(context.Background(), src)
		}
		if err == nil {
			err = pb.Play()
		}
		return fmPlayMsg{gen: gen, song: song, err: err}
	}
}

func fmFeedbackCmd(api kugou.MusicAPI, song kugou.Song, action kugou.FMAction, gen uint64) tea.Cmd {
	return func() tea.Msg {
		err := api.FMFeedback(context.Background(), song, action)
		return fmFeedbackMsg{gen: gen, song: song, action: action, err: err}
	}
}

func fmReportCmd(api kugou.MusicAPI, song kugou.Song, played bool, gen uint64) tea.Cmd {
	return func() tea.Msg {
		err := api.ReportPlay(context.Background(), song, played)
		return fmReportMsg{gen: gen, song: song, played: played, err: err}
	}
}

// ---- 状态与动作 ----

func (m Model) fmStatusText() string {
	switch {
	case m.api == nil:
		return "数据服务未接入 · 无法加载私人 FM · 按 ? 查看键位"
	case m.auth == authLoggedOut:
		return "需要登录后才能使用私人 FM · F5 扫码 · 8 账号页"
	case m.fm.loading && !m.fm.hasCurrent:
		return "私人 FM · 正在调频…"
	case m.fm.playFailed:
		return "私人 FM · 播放失败：" + errReason(m.fm.err) + " · Enter 重试 · n 下一首"
	case !m.fm.hasCurrent && m.fm.empty:
		return "私人 FM · 暂无推荐 · b 换一批 · m 切换频道 · r 重试"
	case !m.fm.hasCurrent && m.fm.err != nil:
		return "私人 FM · 加载推荐失败：" + errReason(m.fm.err) + " · b/r 重新调频"
	case !m.fm.hasCurrent:
		return "私人 FM · 进入后自动调频 · b 换一批 · m 切换频道"
	default:
		return fmt.Sprintf("私人 FM · %s · n 下一首 · f 喜欢 · d 不喜欢 · m 频道",
			fmModeLabel(m.fm.mode))
	}
}

func (m *Model) setFMStatus() {
	if m.page == PageFM {
		m.status = m.fmStatusText()
	}
}

// fmRequireLogin 拦截未接入/未登录的 FM 请求，并给出下一步。
func (m *Model) fmRequireLogin() bool {
	if m.api == nil {
		m.status = "数据服务未接入 · 无法使用私人 FM · 按 ? 查看键位"
		return false
	}
	if m.auth == authLoggedOut {
		m.status = "需要登录后才能使用私人 FM · F5 扫码 · 8 账号页"
		return false
	}
	return true
}

// tuneFM 重新调频：清空游标，action=login，取一批新推荐后自动起播。
func (m *Model) tuneFM() tea.Cmd {
	if !m.fmRequireLogin() {
		return nil
	}
	m.fm.gen++
	m.fm.loading = true
	m.fm.err = nil
	m.fm.empty = false
	m.fm.playFailed = false
	m.fm.notice = ""
	m.fm.cursor = kugou.FMCursor{}
	m.fm.active = true
	m.fm.endHandled = false
	m.advancing = false
	m.status = "正在调频…"
	return fmTuneCmd(m.api, fmMode(m.fm.mode), m.fm.gen)
}

// fmNext 手动切下一首。失败停在当前首，不自动继续跳。
func (m *Model) fmNext() tea.Cmd {
	return m.fmAdvance(false)
}

// fmSkip 承接 FM 模式下的全局上一首/下一首入口（沉浸页、MPRIS、全局 n/b）。
// 下一首复用 FM 游标并沿用“起播后上报”的语义；FM 没有上一首历史，
// 明确提示而不要操作旧队列。
func (m *Model) fmSkip(delta int) tea.Cmd {
	if delta >= 0 {
		if !m.fm.hasCurrent {
			if m.fm.loading {
				m.status = "私人 FM · 正在调频… · 完成后按 n 下一首"
			} else {
				m.status = "私人 FM 暂无推荐 · 回 FM 页 b 换一批 · m 切换频道"
			}
			return nil
		}
		return m.fmNext()
	}
	if m.fm.loading {
		m.status = "私人 FM 暂无上一首 · 正在拉取下一首… · n 下一首"
		return nil
	}
	m.status = "私人 FM 没有上一首 · n 下一首 · 回 FM 页 b 换一批"
	return nil
}

// fmAutoNext 在自然播完后推进一次；同一首的结束只处理一次。
func (m *Model) fmAutoNext() tea.Cmd {
	return m.fmAdvance(true)
}

func (m *Model) fmAdvance(completed bool) tea.Cmd {
	if !m.fmRequireLogin() {
		return nil
	}
	if !m.fm.hasCurrent {
		m.setFMStatus()
		return nil
	}
	if m.fm.loading {
		m.status = "正在拉取下一首… · Esc/q 返回"
		return nil
	}

	cursor := m.fm.cursor
	cursor.Action = kugou.FMActionPlay
	cursor.Previous = m.fm.current
	st := playerState(m.playback)
	cursor.Playtime = st.Position
	cursor.Overplay = completed

	m.fm.gen++
	m.fm.loading = true
	m.fm.err = nil
	m.fm.playFailed = false
	m.fm.endHandled = completed
	m.status = "正在拉取下一首…"

	if completed {
		m.advancing = true
		m.nowPlaying = ""
		m.status = "正在续播下一首…"
		return fmEndAdvanceCmd(m.api, fmMode(m.fm.mode), cursor, m.fm.current, m.fm.gen)
	}
	return fmNextCmd(m.api, fmMode(m.fm.mode), cursor, m.fm.gen)
}

func (m *Model) onFMTuneMsg(msg fmTuneMsg) tea.Cmd {
	if msg.gen != m.fm.gen {
		return nil
	}
	m.fm.loading = false
	if msg.err != nil {
		if errors.Is(msg.err, kugou.ErrNotLoggedIn) {
			m.auth = authLoggedOut
			m.clearFM()
			m.status = "需要登录后才能使用私人 FM · F5 扫码 · 8 账号页"
			return nil
		}
		m.fm.err = msg.err
		if !m.fm.hasCurrent {
			m.fm.playFailed = false
			m.status = "加载推荐失败：" + errReason(msg.err) + " · b/r 重新调频 · m 切换频道"
		} else {
			m.status = "调频失败，继续播放当前曲目 · " + errReason(msg.err) + " · b 重试"
		}
		return nil
	}
	if len(msg.songs) == 0 {
		m.fm.cursor = kugou.FMCursor{MarkList: msg.mark, CurMark: msg.curMark, SyncPoint: msg.sync, SongPoolID: msg.pool}
		if !m.fm.hasCurrent {
			m.fm.empty = true
			m.status = "暂无推荐 · b 换一批 · m 切换频道 · r 重试"
		} else {
			m.status = "暂无更多推荐，继续播放当前曲目 · n 重试 · m 切换频道"
		}
		return nil
	}
	m.applyFMCursor(msg.mark, msg.curMark, msg.sync, msg.pool)
	song := msg.songs[0]
	m.fm.hasNext = len(msg.songs) > 1
	if m.fm.hasNext {
		m.fm.next = msg.songs[1]
	}
	return m.fmStartPlay(song)
}

func (m *Model) onFMNextMsg(msg fmNextMsg) tea.Cmd {
	if msg.gen != m.fm.gen {
		return nil
	}
	m.fm.loading = false
	m.advancing = false
	// 完成上报失败不影响续播（写操作不重试）；只作为内部提示。
	_ = msg.reportErr

	if msg.err != nil {
		if errors.Is(msg.err, kugou.ErrNotLoggedIn) {
			m.auth = authLoggedOut
			m.clearFM()
			m.status = "需要登录后才能继续使用私人 FM · F5 扫码 · 8 账号页"
			return nil
		}
		m.fm.err = msg.err
		if msg.completed || !m.fm.hasCurrent {
			m.fm.playFailed = true
			m.nowPlaying = ""
			m.status = "推进私人 FM 失败：" + errReason(msg.err) + " · Enter 重试 · n 下一首 · b 换一批"
		} else {
			m.status = "拉取下一首失败：" + errReason(msg.err) + " · 继续播放当前曲目 · n 重试"
		}
		return nil
	}
	m.applyFMCursor(msg.mark, msg.curMark, msg.sync, msg.pool)
	if len(msg.songs) == 0 {
		m.fm.hasNext = false
		if msg.completed {
			m.fm.hasCurrent = false
			m.fm.current = kugou.Song{}
			m.fm.empty = true
			m.fm.playFailed = false
			m.nowPlaying = ""
			m.nowSong = kugou.Song{}
			m.clearMediaForSwitch()
			m.status = "暂无更多推荐 · b 换一批 · m 切换频道 · r 重试"
			return nil
		}
		m.status = "暂无更多推荐 · 继续播放当前曲目 · b 换一批 · m 切换频道"
		return nil
	}
	song := msg.songs[0]
	m.fm.hasNext = len(msg.songs) > 1
	if m.fm.hasNext {
		m.fm.next = msg.songs[1]
	}
	return m.fmStartPlay(song)
}

func (m *Model) applyFMCursor(mark, curMark string, sync, pool int64) {
	m.fm.cursor.MarkList = mark
	m.fm.cursor.CurMark = curMark
	m.fm.cursor.SyncPoint = sync
	m.fm.cursor.SongPoolID = pool
}

// fmStartPlay 把当前曲目交给播放层；旧封面/歌词立即清空。
func (m *Model) fmStartPlay(song kugou.Song) tea.Cmd {
	m.fm.playGen++
	m.fm.endHandled = false
	m.fm.liked = false
	m.advancing = false
	m.clearMediaForSwitch()
	m.fm.current = song
	m.fm.hasCurrent = true
	m.fm.playFailed = false
	m.fm.empty = false
	m.nowSong = song
	m.nowPlaying = ""
	m.queueSource = "私人 FM"
	m.queueSourcePage = PageFM
	m.queueSourceID = ""
	m.status = "正在加载：" + songLabel(song) + "…"
	return fmPlayCmd(m.api, m.playback, song, m.quality, m.fm.playGen)
}

func (m *Model) onFMPlayMsg(msg fmPlayMsg) tea.Cmd {
	if msg.gen != m.fm.playGen {
		return nil
	}
	m.advancing = false
	if msg.err != nil {
		if errors.Is(msg.err, kugou.ErrNotLoggedIn) {
			m.auth = authLoggedOut
			m.clearFM()
			m.pushModal(newLoginModal("播放私人 FM 需要登录。"))
			m.status = "需要登录后才能播放私人 FM · F5 扫码 · 8 账号页"
			return nil
		}
		m.fm.playFailed = true
		m.fm.err = msg.err
		m.nowPlaying = ""
		m.nowSong = msg.song
		m.status = "播放失败：" + errReason(msg.err) + " · Enter 重试 · n 下一首 · b 换一批"
		return nil
	}
	m.fm.playFailed = false
	m.fm.err = nil
	m.fm.current = msg.song
	m.fm.hasCurrent = true
	m.nowSong = msg.song
	m.nowPlaying = msg.song.Hash
	state := "正在播放：" + songLabel(msg.song)
	if m.fm.notice != "" {
		state += " · " + m.fm.notice
	}
	m.status = state

	cmds := make([]tea.Cmd, 0, 5)
	if cmd := m.recordHistory(msg.song); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if cmd := m.ensureTick(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if cmd := m.startLyric(msg.song); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if cmd := m.refreshCover(msg.song); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if m.api != nil {
		cmds = append(cmds, fmReportCmd(m.api, msg.song, false, m.fm.gen))
	}
	if len(cmds) == 0 {
		return nil
	}
	return tea.Batch(cmds...)
}

// fmFeedback 上报喜欢/不喜欢；成功或失败都在处理完后切下一首。
func (m *Model) fmFeedback(action kugou.FMAction) tea.Cmd {
	if !m.fmRequireLogin() {
		return nil
	}
	if !m.fm.hasCurrent {
		m.status = "还没有推荐曲目 · b 换一批 · m 切换频道"
		return nil
	}
	if m.fm.loading {
		m.status = "正在拉取下一首… · 稍后再上报"
		return nil
	}
	m.fm.feedGen++
	label := "喜欢"
	if action == kugou.FMActionDislike {
		label = "不喜欢"
	}
	m.status = "正在上报" + label + "…"
	return fmFeedbackCmd(m.api, m.fm.current, action, m.fm.feedGen)
}

func (m *Model) onFMFeedbackMsg(msg fmFeedbackMsg) tea.Cmd {
	if msg.gen != m.fm.feedGen {
		return nil
	}
	label := "喜欢"
	if msg.action == kugou.FMActionDislike {
		label = "不喜欢"
	}
	switch {
	case msg.err == nil:
		m.fm.notice = ""
		if msg.action == kugou.FMActionLike {
			m.fm.liked = true
			m.setLiked(msg.song.Hash, true)
			m.status = "已喜欢：" + songLabel(msg.song) + " · 正在切下一首"
		} else {
			m.fm.liked = false
			m.setLiked(msg.song.Hash, false)
			m.status = "已标记不喜欢：" + songLabel(msg.song) + " · 正在切下一首"
		}
	case errors.Is(msg.err, kugou.ErrNotLoggedIn):
		m.auth = authLoggedOut
		m.clearFM()
		m.pushModal(newLoginModal("私人 FM 反馈需要登录。"))
		m.status = "需要登录后才能上报 FM 反馈 · F5 扫码"
		return nil
	default:
		// 写操作失败不重试，但用户意图明确：仍继续切歌并给出提示。
		m.fm.notice = label + "上报失败：" + errReason(msg.err) + " · 已继续切歌"
		m.status = m.fm.notice
	}
	return m.fmNext()
}

// fmCycleChannel 切换频道并重新调频。
func (m *Model) fmCycleChannel() tea.Cmd {
	if !m.fmRequireLogin() {
		return nil
	}
	m.fm.mode = nextFMMode(m.fm.mode)
	m.fm.cursor = kugou.FMCursor{}
	m.fm.hasNext = false
	m.fm.notice = ""
	m.status = "已切换频道：" + fmModeLabel(m.fm.mode)
	return m.tuneFM()
}

// fmRetry 由 Enter 触发：起播失败时重试当前曲目，否则重新调频。
func (m *Model) fmRetry() tea.Cmd {
	if m.fm.playFailed && m.fm.hasCurrent {
		return m.fmStartPlay(m.fm.current)
	}
	return m.tuneFM()
}

// leaveFM 从 FM 返回进入前的页面；FM 继续在后台播放。
func (m *Model) leaveFM() {
	p := m.fmReturnPage
	if p < PageDaily || p > PageAccount || p == PageFM {
		p = PageDaily
	}
	m.switchPage(p)
	m.focus = FocusContent
	m.setPageStatus()
	m.status = "已返回" + p.Title() + " · 私人 FM 继续播放"
	_ = m.refreshCover(m.nowSong)
}

// clearFM 清空推荐与游标，保留频道选择。退出登录时调用。
func (m *Model) clearFM() {
	mode := fmMode(m.fm.mode)
	m.fm = fmState{mode: mode}
}

// detachFM 在普通队列接管播放时解除 FM 自动续播，避免两套游标同时推进。
func (m *Model) detachFM() {
	if !m.fm.active {
		return
	}
	m.fm.active = false
	m.fm.loading = false
	m.fm.endHandled = false
	m.fm.hasNext = false
}

// ---- 渲染 ----

type fmScene struct {
	lines []string

	coverX, coverY, coverW, coverH int
	barX, barY, barW               int
	hasBar                         bool
	playX, playY, playW            int
}

func (m Model) fmContentLines(innerW, innerH int) []string {
	switch {
	case m.api == nil:
		return []string{
			"数据服务未接入",
			"当前没有可用的在线数据，不做假数据",
			"按 ? 查看键位 · 1–8 切页",
		}
	case m.auth == authLoggedOut:
		return []string{
			"○ 未登录",
			"登录后才能使用私人 FM",
			"F5 扫码 · 8 账号页",
		}
	case m.fm.loading && !m.fm.hasCurrent:
		return []string{
			"正在调频…",
			"正在获取推荐并准备起播",
			"Esc/q 返回 · ? 帮助",
		}
	case m.fm.playFailed:
		return []string{
			"播放失败：" + errReason(m.fm.err),
			"Enter 重试 · n 下一首 · b 换一批",
			"m 切换频道 · Esc/q 返回",
		}
	case !m.fm.hasCurrent && m.fm.empty:
		return []string{
			"暂无推荐",
			"换个频道或稍后重试",
			"b 换一批 · m 切换频道 · r 重试",
		}
	case !m.fm.hasCurrent && m.fm.err != nil:
		return []string{
			"加载推荐失败：" + errReason(m.fm.err),
			"按 b/r 重新调频 · m 切换频道",
			"Esc/q 返回 · ? 帮助",
		}
	case !m.fm.hasCurrent:
		return []string{
			"私人 FM",
			"按 b 开始调频 · m 切换频道",
			"Esc/q 返回 · ? 帮助",
		}
	}
	return m.fmScene(innerW, innerH).lines
}

func (m Model) fmScene(w, h int) fmScene {
	var sc fmScene
	if w <= 0 || h <= 0 || !m.fm.hasCurrent {
		return sc
	}
	st := playerState(m.playback)
	pos := st.Position
	dur := st.Duration
	if dur <= 0 {
		dur = m.fm.current.Duration
	}

	title := m.fm.current.Title
	if title == "" {
		title = m.nowSong.Title
	}
	if title == "" {
		title = "私人 FM"
	}
	artist := artistLine(m.fm.current)
	if artist == "" {
		artist = artistLine(m.nowSong)
	}
	album := m.fm.current.Album
	if album == "" {
		album = m.nowSong.Album
	}
	subtitle := artist
	if album != "" {
		if subtitle != "" {
			subtitle += " · "
		}
		subtitle += album
	}

	heart := "♡"
	heartStyle := m.styles.Faint
	if m.fm.liked || m.likedFor(m.fm.current) {
		heart = "♥"
		heartStyle = m.styles.Warning
	}

	header := fmt.Sprintf("♪ 私人 FM  频道 ‹ %s ›   音量 %d%%   m 切换频道", fmModeLabel(m.fm.mode), m.volume)
	headerLine := m.ui.AccentBold(truncateText(header, max(1, w-2)))

	coverW := clampInt(w/4, 12, 24)
	coverH := max(4, coverW/2)
	if coverH > h-8 {
		coverH = max(3, h-8)
		coverW = coverH * 2
	}

	icon := "▶"
	switch st.Status {
	case player.StatusPlaying:
		icon = "⏸"
	case player.StatusLoading, player.StatusStalled:
		icon = "◌"
	}
	controls := fmt.Sprintf("⏮ b    ✕ d    %s Space    ⏭ n    ♥ f    ↻ r", icon)
	if w < 64 {
		controls = fmt.Sprintf("b⏮  d✕  %s  n⏭  f♥  r↻", icon)
	}

	nextLine := "下一首预告：暂无 · n 拉取下一首"
	if m.fm.hasNext {
		nextLine = "下一首：" + songLabel(m.fm.next)
	}
	if m.fm.loading {
		nextLine = "正在拉取下一首…"
	}

	// 高度足够时垂直排布；不足时左右分栏（docs/ui-ux.md §14.2）。
	if h >= 19 {
		lines := make([]string, 0, h)
		lines = append(lines, headerLine)
		lines = append(lines, m.ui.Muted(truncateText(fmModeDesc(m.fm.mode), w)))
		lines = append(lines, "")

		coverRow := len(lines)
		coverLines := m.coverPlaceholder(coverW, coverH)
		for _, ln := range coverLines {
			lines = append(lines, ln)
		}
		lines = append(lines, m.ui.AccentBold(truncateText(title, max(1, w-4)))+" "+heartStyle.Render(heart))
		lines = append(lines, m.ui.Muted(truncateText(subtitle, max(1, w-4))))
		lines = append(lines, "")

		lyrics := m.fmLyricLines(2, pos)
		lines = append(lines, lyrics...)
		lines = append(lines, "")

		barW := clampInt(w-16, 12, 40)
		prefix := fmtTime(pos) + " "
		suffix := " " + fmtTime(dur)
		bar := progressBar(barW, pos, dur)
		barIdx := len(lines)
		lines = append(lines, prefix+bar+suffix)
		sc.hasBar = true
		sc.barW = barW
		sc.barY = barIdx
		sc.barX = lipglossWidth(prefix)

		ctlIdx := len(lines)
		lines = append(lines, m.ui.Muted(controls))
		if idx := strings.Index(controls, icon); idx >= 0 {
			sc.playW = width(icon)
			sc.playX = lipglossWidth(controls[:idx])
			sc.playY = ctlIdx
		}

		lines = append(lines, m.ui.Faint(truncateText(nextLine, max(1, w-2))))
		if m.fm.notice != "" {
			lines = append(lines, m.ui.Warning(truncateText("⚠ "+m.fm.notice, max(1, w-2))))
		}
		lines = append(lines, m.ui.Faint("i 沉浸 · Esc/q 返回 · ? 帮助"))

		sc.lines = lines
		sc.coverW, sc.coverH = coverW, coverH
		sc.coverY = coverRow
		sc.coverX = 0
		sc.fillGeometry(w, h)
		return sc
	}

	// 左右分栏：左侧封面，右侧曲目与控制。
	leftW := clampInt(w/3, 10, 18)
	rightW := w - leftW - 2
	if rightW < 12 {
		rightW = max(6, w-leftW-2)
	}
	coverH = min(coverH, max(3, h-6))
	leftLines := m.coverPlaceholder(coverW, coverH)

	right := []string{
		m.ui.AccentBold(truncateText(title, max(1, rightW-2))) + " " + heartStyle.Render(heart),
		m.ui.Muted(truncateText(subtitle, max(1, rightW-2))),
		"",
	}
	right = append(right, m.fmLyricLines(1, pos)...)
	right = append(right, "")
	barW := clampInt(rightW-12, 10, 30)
	prefix := fmtTime(pos) + " "
	suffix := " " + fmtTime(dur)
	bar := progressBar(barW, pos, dur)
	barIdx := len(right)
	right = append(right, prefix+bar+suffix)
	sc.hasBar = true
	sc.barW = barW
	sc.barY = barIdx + 1 // +1 是顶部频道行
	sc.barX = leftW + 2 + lipglossWidth(prefix)

	ctlIdx := len(right)
	right = append(right, m.ui.Muted(truncateText(controls, max(1, rightW-2))))
	if idx := strings.Index(controls, icon); idx >= 0 {
		sc.playW = width(icon)
		sc.playX = leftW + 2 + lipglossWidth(controls[:idx])
		sc.playY = ctlIdx + 1
	}
	right = append(right, m.ui.Faint(truncateText(nextLine, max(1, rightW-2))))
	if m.fm.notice != "" {
		right = append(right, m.ui.Warning(truncateText("⚠ "+m.fm.notice, max(1, rightW-2))))
	}

	lines := []string{headerLine}
	bodyRows := max(len(leftLines), len(right))
	coverRow := len(lines)
	for i := 0; i < bodyRows; i++ {
		var l, r string
		if i < len(leftLines) {
			l = leftLines[i]
		}
		if i < len(right) {
			r = right[i]
		}
		lines = append(lines, centerText(l, leftW)+"  "+padRight(r, rightW))
	}
	lines = append(lines, m.ui.Faint("i 沉浸 · Esc/q 返回 · ? 帮助"))

	sc.lines = lines
	sc.coverW, sc.coverH = coverW, coverH
	sc.coverY = coverRow
	sc.coverX = max(0, (leftW-coverW)/2)
	sc.fillGeometry(w, h)
	return sc
}

// fillGeometry 把行内坐标换算成居中后的屏幕内坐标。
func (sc *fmScene) fillGeometry(w, h int) {
	if len(sc.lines) == 0 {
		return
	}
	top := (h - len(sc.lines)) / 2
	if top < 0 {
		top = 0
	}
	left := max(0, (w-lipglossWidth(sc.lines[0]))/2)
	if sc.hasBar {
		line := sc.lines[sc.barY]
		left = max(0, (w-lipglossWidth(line))/2)
		sc.barX += left
		sc.barY += top
	}
	if sc.playW > 0 {
		line := sc.lines[sc.playY]
		left = max(0, (w-lipglossWidth(line))/2)
		sc.playX += left
		sc.playY += top
	}
	sc.coverX += max(0, (w-lipglossWidth(sc.lines[sc.coverY]))/2)
	sc.coverY += top
}

// fmLyricLines 取当前歌词与下一行；无歌词/加载中给明确文案。
func (m Model) fmLyricLines(n int, pos time.Duration) []string {
	if n <= 0 {
		return nil
	}
	if len(m.lyric.lines) == 0 {
		if m.lyric.loading {
			return []string{m.ui.Faint("歌词加载中…")}
		}
		return []string{m.ui.Faint("暂无歌词")}
	}
	idx := currentLyricIndex(m.lyric.lines, pos)
	if idx < 0 {
		idx = 0
	}
	out := make([]string, 0, n)
	for i := idx; i < len(m.lyric.lines) && len(out) < n; i++ {
		if i == idx {
			out = append(out, m.renderLyricLine(m.lyric.lines[i], pos, true))
			continue
		}
		out = append(out, m.ui.Faint(lyricDisplayText(m.lyric.lines[i], m.lyric.mode, pos)))
	}
	for len(out) < n {
		out = append(out, "")
	}
	return out
}
