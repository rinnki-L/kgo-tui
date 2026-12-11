package tui

import (
	"fmt"
	"image"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/rinnki-L/kgo-tui/internal/config"
	"github.com/rinnki-L/kgo-tui/internal/imagecache"
	"github.com/rinnki-L/kgo-tui/internal/kugou"
	"github.com/rinnki-L/kgo-tui/internal/player"
	"github.com/rinnki-L/kgo-tui/internal/theme"
)

// Version 是设置页展示的版本号，默认值保持不变。
// 发布构建通过 -ldflags "-X github.com/rinnki-L/kgo-tui/internal/tui.Version=<tag>" 注入，
// 因此这里必须是变量而不是常量，否则 -X 无法覆盖。
var Version = "0.1.0-dev"

// 帧节奏，对应 docs/ui-ux.md §13 与 architecture.md §10。
const (
	frameImmersive = 60 * time.Millisecond
	framePlaying   = 250 * time.Millisecond
	frameIdle      = 900 * time.Millisecond
)

// startupNoticeTTL 是启动提示在状态栏停留的时长；用户按键会立即清除。
const startupNoticeTTL = 10 * time.Second

// Focus 是焦点区：只有导航和内容区两个。
type Focus int

const (
	FocusNavigation Focus = iota
	FocusContent
)

// Page 是八个数字页。
type Page int

const (
	PageDaily Page = iota + 1
	PageFM
	PageExplore
	PageSearch
	PagePlaylists
	PageQueue
	PageSettings
	PageAccount
)

// Title 返回导航与面板标题。
func (p Page) Title() string {
	switch p {
	case PageDaily:
		return "每日推荐"
	case PageFM:
		return "私人 FM"
	case PageExplore:
		return "探索发现"
	case PageSearch:
		return "搜索"
	case PagePlaylists:
		return "我的歌单"
	case PageQueue:
		return "播放队列"
	case PageSettings:
		return "设置"
	case PageAccount:
		return "账号与登录"
	default:
		return "未知页面"
	}
}

// Phase2 表示该页在 v1 不验收、入口显示未开放。
// 私人 FM 与探索发现已在 phase 2 接线，这里不再返回任何页面。
func (p Page) Phase2() bool {
	return false
}

// ModalKind 是模态类型。壳层实现退出确认、帮助、搜索窗、登录引导与歌单写操作。
type ModalKind int

const (
	ModalQuit ModalKind = iota
	ModalHelp
	ModalSearch
	ModalLogin
	ModalLogout
	ModalDeleteSong
	ModalPlaylistPick
	ModalClearHistory
	ModalDeleteAccount
	ModalSMS
	ModalPlaylistName
	ModalDeletePlaylist
)

// Modal 是模态栈中的一项。搜索窗在壳层内维护输入缓冲与焦点。
type Modal struct {
	Kind   ModalKind
	Title  string
	Text   string     // 搜索关键词缓冲 / 操作对象说明
	Cursor int        // 光标在 []rune(Text) 中的位置
	Focus  int        // 0/1 按钮焦点；退出确认 0 取消 1 退出
	Index  int        // 歌单目标曲目下标
	Hash   string     // 歌单目标曲目 Hash，用于确认时定位
	Picker int        // 歌单选择弹窗的当前项
	Song   kugou.Song // 队列页加入歌单时的来源曲目（Index 不适用）

	// 歌单管理弹窗：保存目标歌单与当前输入错误；NameAction 区分新建/重命名。
	Playlist   kugou.Playlist
	NameAction playlistNameAction
	Err        string

	// 多账号：删除账号确认的目标 userid 与是否当前激活。
	UserID     string
	AccountAct bool

	// 搜索窗增强：防抖代次、建议与热搜选中项；-1 表示未手动选中。
	HintGen uint64
	Hints   []string
	HintSel int
	HotSel  int
}

// contentState 是一页内容区的选中与滚动位置，切页/返回时按页保留。
type contentState struct {
	sel    int
	scroll int
}

// lyricState 是当前曲目的歌词数据与加载态，只由 Update 写。
type lyricState struct {
	key     string // hash + album_audio_id，用于丢弃过期回包
	lines   []kugou.LyricLine
	loading bool
	err     error
	mode    lyricMode
}

// lyricMode 是歌词显示模式，v1 只保证原文。
type lyricMode int

const (
	lyricOriginal lyricMode = iota
	lyricTranslation
	lyricRoman
	lyricCombined
)

// coverState 是右侧栏/沉浸页共用的封面图与目标像素尺寸。
type coverState struct {
	key     string
	url     string
	img     image.Image
	w, h    int
	loading bool
	err     error
}

// avatarState 是账号页头像图与目标像素尺寸；key 含 URL 与像素尺寸。
type avatarState struct {
	key     string
	url     string
	img     image.Image
	w, h    int
	loading bool
	err     error
}

// backEntry 是返回栈的一帧，记录来源页与内容区位置（docs/ui-ux.md §9）。
// sub/detail 记录二级页面上下文，保证从专辑返回歌手、从歌单返回探索原卡片。
type backEntry struct {
	page   Page
	navIdx int
	focus  Focus
	sel    int
	scroll int
	sub    subPage
	detail bool
}

// Option 配置 Model。
type Option func(*Model)

// WithTheme 注入主题（深浅由调用方决定）。
func WithTheme(t theme.Theme) Option {
	return func(m *Model) {
		m.theme = t
		m.styles = t.Styles()
	}
}

// WithAPI 注入在线数据层。未注入时页面显示未登录/不可用，不做假数据。
func WithAPI(api kugou.MusicAPI) Option {
	return func(m *Model) {
		m.api = api
		if api != nil {
			m.daily.loading = true
		}
	}
}

// WithComplexSearch 启用综合搜索实验路径（返回分类不明确或失败时自动回退
// 到分类搜索）。/v6/search/complex 已记录在 docs/kugou-api.md；当前由产品
// 决定默认关闭，待确认分页口径后再由宿主装配层显式开启。
func WithComplexSearch(enabled bool) Option {
	return func(m *Model) {
		m.complex = enabled
	}
}

// WithAuthState 显式注入启动登录态。登录态只能来自会话/资料/扫码等显式来源，
// 不能由每日推荐、搜索、歌单等数据请求成功推断。未注入时为 authUnknown。
func WithAuthState(loggedIn bool) Option {
	return func(m *Model) {
		if loggedIn {
			m.auth = authLoggedIn
		} else {
			m.auth = authLoggedOut
		}
	}
}

// WithQRExportDir 注入扫码二维码 PNG 的导出目录（通常是 XDG cache）。
// 为空时账号页的导出键会提示未配置目录，不影响终端内二维码。
func WithQRExportDir(dir string) Option {
	return func(m *Model) {
		m.qrExportDir = strings.TrimSpace(dir)
	}
}

// WithErrorLogger 注入脱敏错误日志（通常由宿主接到运行日志）。设置读写失败
// 时原始错误只走这里，界面仅显示固定中文原因。
func WithErrorLogger(logf func(format string, args ...any)) Option {
	return func(m *Model) {
		m.logError = logf
	}
}

// SettingsStore 是设置页读写偏好的窄接口，由 config 的读写函数实现。
// TUI 只依赖这两个方法，测试可注入内存或失败实现。
type SettingsStore interface {
	Load() (config.Settings, error)
	Save(config.Settings) error
}

// fileSettingsStore 用 config 的原子读写实现 SettingsStore。
type fileSettingsStore struct{ path string }

func (s fileSettingsStore) Load() (config.Settings, error) { return config.LoadSettings(s.path) }
func (s fileSettingsStore) Save(v config.Settings) error   { return config.SaveSettings(s.path, v) }

// WithSettings 注入基于文件路径的设置存储；构造时同步读一次，之后逐项异步保存。
func WithSettings(path string) Option {
	return WithSettingsStore(fileSettingsStore{path: path})
}

// WithSettingsStore 注入自定义设置存储，供测试使用。
func WithSettingsStore(store SettingsStore) Option {
	return func(m *Model) {
		m.settingsStore = store
		if store == nil {
			return
		}
		loaded, err := store.Load()
		m.settingsLoadErr = err
		if err != nil {
			m.logErrorf("设置读取失败: %v", err)
		}
		m.settings = loaded.Normalize()
		m.applySettings()
	}
}

// WithQueue 注入播放队列，供测试观察真实队列推进；默认由 New 创建空队列。
func WithQueue(q *player.Queue) Option {
	return func(m *Model) {
		if q != nil {
			m.queue = q
		}
	}
}

// WithQueueSource 注入取链函数。未注入时队列用 API + 当前音质取链。
func WithQueueSource(fn player.SourceFunc) Option {
	return func(m *Model) {
		m.queueSourceFn = fn
	}
}

// WithImageCache 注入封面缓存；传 nil 关闭封面加载，测试与无图片环境可用。
func WithImageCache(cache *imagecache.Cache) Option {
	return func(m *Model) {
		m.imageCache = cache
	}
}

// WithStartupNotice 注入一条一次性启动提示，显示在状态栏而不是页面状态里，
// 10 秒或用户首次按键后消失。空字符串等价于不注入。
func WithStartupNotice(text string) Option {
	return func(m *Model) {
		m.startupNotice = strings.TrimSpace(text)
		if m.startupNotice != "" {
			m.noticeSeq++
		}
	}
}

// NoticeMsg 由宿主进程在运行中注入一次性状态栏提示（如会话刷新返回未登录）。
// 与 WithStartupNotice 共用同一显示与过期规则。
type NoticeMsg struct {
	Text string
}

// Model 是 Bubble Tea 的唯一 UI 状态持有者。
type Model struct {
	width, height int
	layout        Layout

	focus  Focus
	page   Page
	navIdx int

	immersive bool
	detail    bool
	modals    []Modal

	// 内容区位置按页保留；back 是返回栈，固定容量避免切片别名。
	contentStates [8]contentState
	back          [8]backEntry
	backDepth     int

	searchQuery   string
	imageProtocol string

	api     kugou.MusicAPI
	auth    authState
	quality kugou.Quality

	daily    dailyState
	dailyGen uint64

	search    searchState
	searchGen uint64

	// 搜索弹窗增强：热搜缓存与建议由弹窗内的代次防抖控制。
	hot         hotSearchState
	hotGen      uint64
	complex     bool
	history     historyState
	historyOpen bool

	// 播放历史持久化：按账号隔离文件，userID 为空表示未登录（anonymous）。
	historyStore  HistoryStore
	historyUser   string
	historyGen    uint64
	historyLoaded bool
	historyErr    error

	// 我的歌单列表与详情（分页）。
	playlists        []kugou.Playlist
	playlistsLoading bool
	playlistsLoaded  bool
	playlistsErr     error
	playlistsGen     uint64

	detailState playlistDetail

	// 账号页：资料、会员详情、扫码状态机与退出登录。
	profile     profileState
	profileGen  uint64
	vip         vipState
	vipGen      uint64
	qr          qrState
	qrGen       uint64
	qrExportDir string

	// 多账号与短信登录。accountsStore 为 nil 时账号页保持 v1 单账号布局。
	accountsStore   AccountStore
	accountSwitcher AccountSwitcher
	smsAPI          SMSLoginAPI
	accounts        accountsState
	accountGen      uint64
	sms             smsState
	smsGen          uint64

	// 设置页：偏好值、存储与行光标。
	settings        config.Settings
	settingsStore   SettingsStore
	settingsLoadErr error
	settingsNote    string
	logError        func(format string, args ...any)
	settingsCursor  int
	settingsSaving  bool
	settingsDirty   bool   // 保存期间又有改动；完成后再补一次保存
	eqBand          int    // 均衡器当前段（0..9）
	equalizerNote   string // 播放器不支持均衡器时的持续提示
	crossfeedNote   string // 播放器不支持交叉馈送时的持续提示
	volume          int    // 0..100；播放栏、沉浸页、设置页共用

	// 播放队列上下文：来源与真实 player.Queue；nowPlaying 用于列表 ♪ 标记。
	queue           *player.Queue
	queueSource     string
	queueSourcePage Page
	queueSourceID   string // 歌单详情来源的 playlist ID
	queueSourceFn   player.SourceFunc
	playGen         uint64
	nowPlaying      string     // 正在播放曲目的 Hash；空表示尚未真正起播
	nowSong         kugou.Song // 正在播放曲目，供播放栏与右侧栏展示

	// 取链降级提示：Hi-Res 不可用时由取链 goroutine 投递，Update 起播后读取。
	qualityFallback chan qualityFallbackNotice

	// liked 按 Hash 维护收藏态，跨页面与播放栏共享；缺失时回退到 Song.Liked。
	liked map[string]bool

	// 私人 FM 会话；离开页面后仍继续播放并自动续播。
	fm           fmState
	fmReturnPage Page

	// 探索发现三段式数据与二级页（榜单/歌手/专辑）。
	explore     exploreState
	sub         subPage
	chartDetail chartDetailState
	artistPage  artistPageState
	albumPage   albumPageState
	artistGen   uint64

	// 播放器上一帧快照，用于识别自然播完；advancing 防止同一次结束重复推进。
	lastPlayer player.PlayerState
	advancing  bool

	// 无缝衔接：记录引擎跨曲目计数，识别它已自行接管下一首的边界。
	lastTrackSeq uint64
	gaplessAhead bool   // 队列已因 NextReady 提前推进，等待 TrackSeq 确认
	nextNote     string // 最近一次无法无缝衔接的可读原因

	// 歌词与封面：异步加载、按代次丢弃过期结果。
	lyric    lyricState
	lyrics   map[string][]kugou.LyricLine
	lyricGen uint64
	// 沉浸歌词滚动：lyricScroll 是当前渲染窗口的起始行（随 tick 缓动到
	// lyricScrollTarget），lyricScrollOffset 是 j/k 手动微调的行数。
	lyricScroll       int
	lyricScrollInit   bool
	lyricScrollOffset int
	cover             coverState
	coverGen          uint64

	// 频谱暂停冻结：记录播放中最后一帧非空数据及所属曲目；暂停时沿用，
	// 切歌/停止/加载新曲时清空，避免衰减成空或串到下一首。
	spectrumFrame    []float32
	spectrumFrameKey string

	avatar    avatarState
	avatarGen uint64

	imageCache *imagecache.Cache

	// 一次性状态栏提示：与页面状态并存，10 秒或首次按键后清除。
	startupNotice string
	noticeSeq     int

	// 双击判定：同一坐标、间隔 ≤420ms（docs/ui-ux.md §11）。
	lastClickX, lastClickY int
	lastClickAt            time.Time

	theme  theme.Theme
	styles theme.Styles
	// colorProfile 由 Bubble Tea 在启动时探测后投递；Unknown 视为 truecolor
	// 以便测试与尚未收到消息的首帧仍使用渐变，收到低色深消息后降级单色。
	colorProfile colorprofile.Profile
	// ui 是样式与边框的逐帧渲染缓存；随主题重建，Model 副本共享同一指针。
	ui *renderKit

	playback player.Playback
	status   string

	// 桌面集成：发布快照与显式 seek 序号；Implementation 由 cmd 注入。
	desktop        DesktopPort
	desktopSeekSeq uint64

	tickSeq int
	ticking bool
}

// New 构造 UI 骨架。playback 必须是可用的实现（测试与无声卡环境用 player.Fake）。
func New(pb player.Playback, opts ...Option) Model {
	m := Model{
		page:     PageDaily,
		navIdx:   int(PageDaily) - 1,
		focus:    FocusContent,
		theme:    theme.Dark(),
		playback: pb,
		quality:  kugou.Quality320,
		volume:   defaultVolume,
		status:   "骨架就绪 · 按 1–8 切页 · ? 帮助 · q 退出",
		queue:    player.NewQueue(),
		settings: config.Settings{Gapless: true, ThemePalette: theme.DefaultPalette},
		lyrics:   map[string][]kugou.LyricLine{},
		liked:    map[string]bool{},
		fm:       fmState{mode: kugou.FMModeNormal},

		qualityFallback: make(chan qualityFallbackNotice, 4),
	}
	m.imageCache = imagecache.New(imagecache.Options{})
	m.styles = m.theme.Styles()
	for _, opt := range opts {
		opt(&m)
	}
	m.ui = newRenderKit(m.theme, m.styles)
	// 启动音量在构造期一次性应用；之后所有调整都走 setVolumePercent。
	if m.playback != nil {
		m.playback.SetVolume(float64(m.volume) / 100)
	}
	// 设置里的均衡器在构造期应用一次；播放器不支持时静默跳过。
	m.applyEqualizer(false)
	// 无缝衔接默认开启；有设置存储时 WithSettingsStore 已按盘上值应用过。
	m.applyGapless()
	// 交叉馈送档位同样在构造期应用一次；播放器不支持时静默跳过。
	m.applyCrossfeed(false)
	// 记录当前边界计数，避免把构造前已发生的切歌误判为本次 tick 的新边界。
	if reader, ok := m.playback.(trackSeqReader); ok {
		m.lastTrackSeq = reader.TrackSeq()
	}
	m.publishDesktop()
	return m
}

// Init 只返回首个数据请求命令；不发起同步 IO，未注入 API 时无动作。
func (m Model) Init() tea.Cmd {
	cmds := make([]tea.Cmd, 0, 3)
	if m.api != nil {
		cmds = append(cmds, dailyCmd(m.api, m.dailyGen))
	}
	if m.accountsStore != nil {
		cmds = append(cmds, accountsCmd(m.accountsStore, m.accountGen))
	}
	// 启动时先加载当前历史文件；登录账号确定后由资料/账号列表回包切换。
	// Init 是值接收者，用不推进代次的版本，避免回包被当前 Model 误判为过期。
	if cmd := m.historyLoadCmd(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if cmd := m.noticeTickCmd(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	switch len(cmds) {
	case 0:
		return nil
	case 1:
		return cmds[0]
	default:
		return tea.Batch(cmds...)
	}
}

// noticeTickCmd 为当前提示启动一条过期计时；seq 用于丢弃已被替换的计时。
func (m Model) noticeTickCmd() tea.Cmd {
	if m.startupNotice == "" {
		return nil
	}
	seq := m.noticeSeq
	return tea.Tick(startupNoticeTTL, func(time.Time) tea.Msg {
		return startupNoticeMsg{seq: seq}
	})
}

// setStartupNotice 替换状态栏提示并重启 10 秒计时。空文本等价于清除。
func (m *Model) setStartupNotice(text string) tea.Cmd {
	text = strings.TrimSpace(text)
	if text == m.startupNotice {
		return nil
	}
	m.noticeSeq++
	m.startupNotice = text
	if text == "" {
		return nil
	}
	return m.noticeTickCmd()
}

// clearStartupNotice 清除提示并使旧计时失效；页面状态 m.status 不受影响。
func (m *Model) clearStartupNotice() {
	if m.startupNotice == "" {
		return
	}
	m.noticeSeq++
	m.startupNotice = ""
}

// Page 返回当前页，供测试与外部观察。
func (m Model) Page() Page { return m.page }

// Focus 返回当前焦点区。
func (m Model) Focus() Focus { return m.focus }

// recomputeLayout 在尺寸或页面（私人 FM 收起右栏）变化后重算四区几何。
func (m *Model) recomputeLayout() {
	m.layout = ComputeLayout(m.width, m.height)
	if m.page == PageFM {
		m.layout = m.layout.WithoutRight()
	}
}

func (m *Model) pageIdx() int { return int(m.page) - 1 }

func (m Model) contentState() contentState {
	i := m.pageIdx()
	if i < 0 || i >= len(m.contentStates) {
		return contentState{}
	}
	return m.contentStates[i]
}

func (m *Model) setContentState(s contentState) {
	i := m.pageIdx()
	if i < 0 || i >= len(m.contentStates) {
		return
	}
	m.contentStates[i] = s
}

// listPage 报告当前是否应把内容区画成可选列表（有真实条目时）。
func (m Model) listPage() bool {
	return m.listCount() > 0
}

// rowHeight 是紧凑模式（内容区 < 44 列）下的行高。
func (m Model) rowHeight() int {
	if m.layout.Compact() {
		return 2
	}
	return 1
}

// visibleItems 返回内容区一次能容纳的列表条目数。
func (m Model) visibleItems(innerH int) int {
	if !m.listPage() {
		return 0
	}
	if m.exploreRoot() {
		return m.exploreGridVisible(innerH)
	}
	h := innerH - m.listLeading(innerH)
	if !m.layout.Compact() {
		h-- // 表头
	}
	if h <= 0 {
		return 0
	}
	n := h / m.rowHeight()
	if n < 1 {
		n = 1
	}
	return n
}

// clampContent 让选中项落在合法范围，并把滚动窗口拉回可视区。
func (m *Model) clampContent(innerH int) {
	if m.exploreRoot() {
		m.clampExploreSelection(innerH)
		return
	}
	st := m.contentState()
	count := m.listCount()
	if count <= 0 {
		st.sel, st.scroll = 0, 0
		m.setContentState(st)
		return
	}
	if st.sel < 0 {
		st.sel = 0
	}
	if st.sel > count-1 {
		st.sel = count - 1
	}
	vis := m.visibleItems(innerH)
	if vis < 1 {
		vis = 1
	}
	if st.sel < st.scroll {
		st.scroll = st.sel
	}
	if st.sel >= st.scroll+vis {
		st.scroll = st.sel - vis + 1
	}
	if st.scroll < 0 {
		st.scroll = 0
	}
	if st.scroll > count-vis {
		st.scroll = count - vis
	}
	if st.scroll < 0 {
		st.scroll = 0
	}
	m.setContentState(st)
}

// contentInnerHeight 是内容面板内部可用行数。
func (m Model) contentInnerHeight() int {
	return max(0, m.layout.TopHeight-2)
}

// pushBack 在打开详情壳前压入来源页位置。
func (m *Model) pushBack() {
	if m.backDepth >= len(m.back) {
		return
	}
	st := m.contentState()
	m.back[m.backDepth] = backEntry{
		page: m.page, navIdx: m.navIdx, focus: m.focus, sel: st.sel, scroll: st.scroll,
		sub: m.sub, detail: m.detail,
	}
	m.backDepth++
}

// popBack 恢复来源页的选中与滚动位置；没有层级时返回 false。
func (m *Model) popBack() bool {
	if m.backDepth == 0 {
		return false
	}
	m.backDepth--
	e := m.back[m.backDepth]
	m.page = e.page
	m.navIdx = e.navIdx
	m.focus = e.focus
	m.sub = e.sub
	m.detail = e.detail
	if !m.detail {
		m.detailState = playlistDetail{}
	}
	m.setContentState(contentState{sel: e.sel, scroll: e.scroll})
	m.recomputeLayout()
	return true
}

// switchPage 切换数字页并重置内容焦点语义（数字键/导航 Enter）。
func (m *Model) switchPage(p Page) {
	if p < PageDaily || p > PageAccount {
		return
	}
	// 进入 FM 前记下来源页，Esc/q 返回时用；FM 播放不因此中断。
	if p == PageFM && m.page != PageFM {
		m.fmReturnPage = m.page
	}
	// 切页即停扫码轮询，避免后台继续请求；回账号页需重新 F5。
	if p != PageAccount && m.qr.active {
		m.qrGen++
		m.qr = qrState{}
	}
	// 从歌单详情直接切到别的页时丢弃详情与它的返回栈，避免 Esc 弹回旧详情。
	if m.detail && p != m.page {
		m.backDepth = 0
	}
	// 切到探索发现或离开它时回到根栏目，避免带出旧二级页。
	if m.sub != subNone || p == PageExplore {
		m.resetSecondary()
	}
	// 离开账号页或重新进入账号页时收起本地播放历史；历史页不是导航页，
	// 不参与切页栈。
	m.historyOpen = false
	m.page = p
	m.navIdx = int(p) - 1
	m.detail = false
	m.recomputeLayout()
	m.clampContent(m.contentInnerHeight())
}

// setPageStatus 生成切换后的页面状态文案。
func (m *Model) setPageStatus() {
	switch {
	case m.page == PageDaily:
		if m.daily.loading && len(m.daily.songs) == 0 {
			m.status = "正在加载每日推荐…"
		} else if m.auth == authUnavailable {
			m.status = "数据服务未接入 · 无法加载每日推荐 · 按 ? 查看键位"
		} else if m.auth == authLoggedOut {
			m.status = "需要登录后才能加载每日推荐 · F5 扫码 · 8 账号页"
		} else if len(m.daily.songs) == 0 {
			m.status = "暂无推荐歌曲 · 按 r 重新加载 · / 搜索"
		} else {
			m.status = fmt.Sprintf("每日推荐 · 共 %d 首 · Enter 播放 · c 收藏 · a 下一首", len(m.daily.songs))
		}
		return
	case m.page == PageSearch:
		if m.searchQuery == "" {
			m.status = "搜索页 · 按 / 打开搜索窗 · v 切换结果类型"
		} else {
			m.status = m.searchStatus()
		}
		return
	case m.page == PagePlaylists:
		switch {
		case m.detail:
			m.status = fmt.Sprintf("「%s」· %d 首 · Enter 播放 · x 删除 · c 收藏 · f 加入其他歌单",
				m.detailState.playlist.Name, len(m.detailState.songs))
		case m.api == nil:
			m.status = "数据服务未接入 · 无法加载我的歌单 · 按 ? 查看键位"
		case m.auth == authLoggedOut:
			m.status = "需要登录后才能查看我的歌单 · F5 扫码 · 8 账号页"
		case m.playlistsLoading:
			m.status = "正在加载我的歌单…"
		case m.playlistsErr != nil:
			m.status = "加载我的歌单失败：" + errReason(m.playlistsErr) + " · 按 r 重试"
		case len(m.playlists) == 0:
			m.status = "暂无歌单 · 去搜索收藏一个 · / 搜索"
		default:
			m.status = fmt.Sprintf("我的歌单 · 共 %d 个 · Enter 打开 · r 刷新", len(m.playlists))
		}
		return
	case m.page == PageQueue:
		m.queueStatus()
		return
	case m.page == PageFM:
		m.status = m.fmStatusText()
		return
	case m.page == PageSettings:
		m.settingsEnterStatus()
		return
	case m.page == PageAccount:
		if m.historyOpen {
			m.historyStatus()
			return
		}
		switch {
		case m.api == nil:
			m.status = "数据服务未接入 · 无法登录 · 按 1–8 切页"
		case m.auth == authLoggedIn:
			m.status = "已登录：" + displayNickname(m.profile.user) + " · h 播放历史 · F9/L 退出登录"
		case m.qr.active:
			m.status = scanStatusText(m.qr.status, m.qr.lastErr)
		default:
			m.status = "未登录 · F5 扫码登录 · h 播放历史（本地）"
		}
		return
	case m.page == PageExplore:
		m.status = m.exploreStatus()
		return
	case m.page.Phase2():
		m.status = m.page.Title() + " 未开放（phase 2）· 按 1–8 切页"
		return
	}
	m.status = "已切换到" + m.page.Title() + " · 页面业务待实现"
}

// tickMsg 是帧 tick；seq 用于丢弃旧链。
type tickMsg struct{ seq int }

// startupNoticeMsg 是启动提示的过期事件；seq 用于丢弃已被替换的计时。
type startupNoticeMsg struct{ seq int }

// frameInterval 返回当前应使用的帧间隔与是否继续 tick。
// 无播放、无加载、无倒计时时不 tick（architecture §10）。
func (m Model) frameInterval() (time.Duration, bool) {
	if m.playback == nil {
		return 0, false
	}
	st := m.playback.State()
	switch st.Status {
	case player.StatusPlaying:
		if m.immersive {
			return frameImmersive, true
		}
		return framePlaying, true
	case player.StatusLoading, player.StatusStalled:
		return framePlaying, true
	case player.StatusPaused:
		if st.Position > 0 {
			return frameIdle, true
		}
	}
	return 0, false
}

// ensureTick 在需要时启动唯一一条 tick 链，避免重复 tick。
func (m *Model) ensureTick() tea.Cmd {
	if m.ticking {
		return nil
	}
	interval, ok := m.frameInterval()
	if !ok {
		return nil
	}
	m.tickSeq++
	m.ticking = true
	seq := m.tickSeq
	return tea.Tick(interval, func(time.Time) tea.Msg {
		return tickMsg{seq: seq}
	})
}
