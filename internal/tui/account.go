package tui

import (
	"context"
	"errors"
	"fmt"
	"image"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/imagecache"
	"github.com/rinnki-L/kgo-tui/internal/kugou"
)

// qrPollInterval 是扫码状态轮询节奏（1.5–2s，docs/features.md §5.8）。
const qrPollInterval = 1800 * time.Millisecond

// 账号页头像的目标字符格：内区 8×4 格（约 64×64 像素），外面再套一圈边框。
const (
	accountAvatarCellsW = 8
	accountAvatarCellsH = 4
	accountAvatarBoxW   = accountAvatarCellsW + 2
	accountAvatarBoxH   = accountAvatarCellsH + 2
)

// profileState 是账号页顶部的用户资料。
type profileState struct {
	user    kugou.User
	loading bool
	loaded  bool
	err     error
}

// qrState 是扫码登录状态机。matrix/art 在 tea.Cmd 里生成，View 只读取。
type qrState struct {
	active    bool
	gen       uint64
	loading   bool
	challenge kugou.QRChallenge
	matrix    [][]bool
	art       []string
	status    kugou.LoginStatus
	lastErr   error
}

// logoutAPI 是客户端账号上下文额外提供的退出登录方法；MusicAPI 没有它。
type logoutAPI interface {
	Logout() error
}

// ---- 异步消息 ----

type profileMsg struct {
	gen  uint64
	user kugou.User
	err  error
}

// avatarMsg 是账号页头像异步加载结果；gen/key 不符的回包丢弃。
type avatarMsg struct {
	gen uint64
	key string
	img image.Image
	err error
}

type qrStartMsg struct {
	gen       uint64
	challenge kugou.QRChallenge
	matrix    [][]bool
	art       []string
	err       error
}

type qrPollTickMsg struct{ gen uint64 }

type qrPollMsg struct {
	gen   uint64
	state kugou.LoginState
	err   error
}

type qrExportMsg struct {
	gen  uint64
	path string
	err  error
}

type logoutMsg struct {
	persisted bool
	err       error
}

// ---- 请求命令 ----

func profileCmd(api kugou.MusicAPI, gen uint64) tea.Cmd {
	return func() tea.Msg {
		user, err := api.Profile(context.Background())
		return profileMsg{gen: gen, user: user, err: err}
	}
}

// avatarCmd 在 Cmd 内用共享 imagecache 下载并缩放头像，不在 Update/View 里做网络。
func avatarCmd(cache *imagecache.Cache, url string, w, h int, key string, gen uint64) tea.Cmd {
	return func() tea.Msg {
		img, err := cache.Get(context.Background(), url, w, h)
		return avatarMsg{gen: gen, key: key, img: img, err: err}
	}
}

// refreshAvatar 在头像 URL 或目标像素变化时异步加载；失败保留占位。
// 关闭图片协议或没有缓存时不发请求，账号页只画占位框。
func (m *Model) refreshAvatar(url string) tea.Cmd {
	url = strings.TrimSpace(url)
	if m.imageCache == nil || url == "" || m.settings.ImageProtocol == "off" {
		m.avatarGen++
		m.avatar = avatarState{}
		return nil
	}
	pw, ph := coverPixelSize(accountAvatarCellsW, accountAvatarCellsH)
	if pw <= 0 || ph <= 0 {
		return nil
	}
	key := fmt.Sprintf("%s|%d|%d", url, pw, ph)
	if m.avatar.key == key && (m.avatar.loading || m.avatar.img != nil || m.avatar.err != nil) {
		return nil
	}
	m.avatarGen++
	m.avatar = avatarState{key: key, url: url, w: pw, h: ph, loading: true}
	return avatarCmd(m.imageCache, url, pw, ph, key, m.avatarGen)
}

func (m *Model) onAvatarMsg(msg avatarMsg) {
	if msg.gen != m.avatarGen || msg.key != m.avatar.key {
		return
	}
	m.avatar.loading = false
	m.avatar.err = msg.err
	m.avatar.img = msg.img
}

// clearAvatar 在退出登录或切换账号时丢弃旧头像，避免短暂显示上一个账号。
func (m *Model) clearAvatar() {
	m.avatarGen++
	m.avatar = avatarState{}
}

// accountAvatarImage 返回账号页头像在整屏中的格子矩形。
// 只有账号页、图片加载成功且图片协议未关闭时才叠加；其余情况保留字符占位框。
func (m Model) accountAvatarImage() (tea.Image, bool) {
	if m.page != PageAccount || m.immersive || m.avatar.img == nil || m.avatar.key == "" {
		return tea.Image{}, false
	}
	if m.settings.ImageProtocol == "off" {
		return tea.Image{}, false
	}
	l := m.layout
	if l.ContentWidth <= 2 || l.TopHeight <= 2 {
		return tea.Image{}, false
	}
	innerW, innerH := l.ContentWidth-2, l.TopHeight-2
	sc := m.accountScene(innerW, innerH)
	if sc.avatarRow < 0 || sc.avatarW <= 0 || sc.avatarH <= 0 {
		return tea.Image{}, false
	}
	top := (innerH - len(sc.lines)) / 2
	if top < 0 {
		top = 0
	}
	// 头像框被裁出可视区时不叠加，避免图片压到其他区块。
	if top+sc.avatarRow+accountAvatarBoxH > innerH {
		return tea.Image{}, false
	}
	x0 := 0
	if l.NavVisible {
		x0 = l.NavWidth
	}
	return tea.Image{
		Image:  m.avatar.img,
		Key:    m.avatar.key,
		X:      x0 + 1 + sc.avatarX,
		Y:      1 + top + sc.avatarRow + 1,
		Width:  sc.avatarW,
		Height: sc.avatarH,
		Fit:    tea.FitContain,
	}, true
}

// qrStartCmd 在同一条 Cmd 里取二维码并在 Cmd 内生成模块矩阵与半块字符画，
// 避免在 Update / View 里做网络与矩阵计算。
func qrStartCmd(api kugou.MusicAPI, gen uint64) tea.Cmd {
	return func() tea.Msg {
		challenge, err := api.LoginQR(context.Background())
		if err != nil {
			return qrStartMsg{gen: gen, err: err}
		}
		matrix, art, err := renderQRArt(challenge.URL)
		if err != nil {
			return qrStartMsg{gen: gen, challenge: challenge, err: err}
		}
		return qrStartMsg{gen: gen, challenge: challenge, matrix: matrix, art: art}
	}
}

func qrPollCmd(api kugou.MusicAPI, key string, gen uint64) tea.Cmd {
	return func() tea.Msg {
		state, err := api.LoginQRPoll(context.Background(), key)
		return qrPollMsg{gen: gen, state: state, err: err}
	}
}

// qrExportCmd 把当前二维码 URL 导出成缓存目录里的 PNG（tea.Cmd 内完成磁盘写）。
func qrExportCmd(dir, content string, gen uint64) tea.Cmd {
	if content == "" {
		return nil
	}
	return func() tea.Msg {
		path, err := exportQRPNG(dir, content)
		return qrExportMsg{gen: gen, path: path, err: err}
	}
}

func logoutCmd(api kugou.MusicAPI) tea.Cmd {
	return func() tea.Msg {
		logout, ok := api.(logoutAPI)
		if !ok {
			return logoutMsg{persisted: false}
		}
		err := logout.Logout()
		return logoutMsg{persisted: true, err: err}
	}
}

// ---- 资料 ----

// reloadProfile 拉取账号资料；旧代次回包丢弃。
func (m *Model) reloadProfile() tea.Cmd {
	if m.api == nil {
		return nil
	}
	m.profileGen++
	m.profile.loading = true
	m.profile.err = nil
	return profileCmd(m.api, m.profileGen)
}

// onProfileMsg 应用资料回包；成功时顺带按新头像 URL 异步加载头像。
func (m *Model) onProfileMsg(msg profileMsg) tea.Cmd {
	if msg.gen != m.profileGen {
		return nil
	}
	m.profile.loading = false
	m.profile.loaded = true
	if msg.err != nil {
		if errors.Is(msg.err, kugou.ErrNotLoggedIn) {
			m.auth = authLoggedOut
			m.profile.user = kugou.User{}
			m.profile.err = nil
			m.clearAvatar()
			if m.page == PageAccount {
				m.status = "未登录 · F5 扫码登录 · 8 账号页"
			}
			return m.switchHistoryUser("")
		}
		m.profile.err = msg.err
		if m.page == PageAccount {
			m.status = "加载账号资料失败：" + errReason(msg.err) + " · 按 r 重试"
		}
		return nil
	}
	m.auth = authLoggedIn
	m.profile.user = msg.user
	m.profile.err = nil
	if m.page == PageAccount {
		m.status = "已登录：" + displayNickname(msg.user) + " · F9/L 退出登录 · r 刷新"
	}
	cmds := []tea.Cmd{m.refreshAvatar(msg.user.AvatarURL)}
	if cmd := m.switchHistoryUser(msg.user.UserID); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if cmd := m.reloadVIP(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	return tea.Batch(cmds...)
}

func displayNickname(u kugou.User) string {
	if u.Nickname != "" {
		return u.Nickname
	}
	if u.UserID != "" {
		return "用户 " + u.UserID
	}
	return "已登录用户"
}

// ---- 扫码登录 ----

// startQR 发起一次扫码；会作废旧轮询链，禁止重复发起。
// 已登录时也允许发起，用新账号替换当前会话（切换账号）。
func (m *Model) startQR() tea.Cmd {
	if m.api == nil {
		m.status = "数据服务未接入 · 无法发起扫码登录"
		return nil
	}
	if m.qr.active && m.qr.loading {
		return nil // 正在取二维码，不重复发起
	}
	m.qrGen++
	gen := m.qrGen
	m.qr = qrState{active: true, gen: gen, loading: true, status: kugou.LoginWaiting}
	if m.auth == authLoggedIn {
		m.status = "正在获取切换账号二维码… · Esc 取消并保留当前登录"
	} else {
		m.status = "正在获取登录二维码…"
	}
	return qrStartCmd(m.api, gen)
}

// cancelQR 停掉轮询并回到未登录提示；切页与 Esc 共用。
func (m *Model) cancelQR() {
	if !m.qr.active {
		return
	}
	m.qrGen++
	m.qr = qrState{}
	m.status = "已取消扫码 · F5 重新发起"
}

func (m *Model) onQRStartMsg(msg qrStartMsg) tea.Cmd {
	if msg.gen != m.qrGen || !m.qr.active {
		return nil
	}
	if msg.err != nil {
		m.qr.loading = false
		m.qr.lastErr = msg.err
		m.status = "获取二维码失败：" + errReason(msg.err) + " · 按 r 重试"
		return nil
	}
	m.qr.loading = false
	m.qr.challenge = msg.challenge
	m.qr.matrix = msg.matrix
	m.qr.art = msg.art
	m.qr.status = kugou.LoginWaiting
	m.qr.lastErr = nil
	m.status = "等待扫码 · 手机扫码后确认登录 · Esc 取消"
	return tea.Tick(qrPollInterval, func(time.Time) tea.Msg {
		return qrPollTickMsg{gen: msg.gen}
	})
}

func (m *Model) onQRPollTickMsg(msg qrPollTickMsg) tea.Cmd {
	if msg.gen != m.qrGen || !m.qr.active || m.qr.status == kugou.LoginExpired {
		return nil
	}
	return qrPollCmd(m.api, m.qr.challenge.Key, msg.gen)
}

// exportQR 把当前二维码导出为 PNG，供手机相册直接选图或失败时留给用户排查。
// 只在二维码已就绪时有效；导出目录未配置时只提示，不回退到临时目录。
func (m *Model) exportQR() tea.Cmd {
	if !m.qr.active || m.qr.loading || m.qr.challenge.URL == "" {
		m.status = "二维码尚未就绪 · 稍后再按 e"
		return nil
	}
	if m.qrExportDir == "" {
		m.status = "未配置二维码导出目录 · 仍可使用终端内二维码"
		return nil
	}
	m.status = "正在导出二维码 PNG…"
	return qrExportCmd(m.qrExportDir, m.qr.challenge.URL, m.qrGen)
}

func (m *Model) onQRExportMsg(msg qrExportMsg) {
	if msg.gen != m.qrGen || !m.qr.active {
		return
	}
	if msg.err != nil {
		m.status = "导出二维码失败：" + errReason(msg.err) + " · 可继续使用终端内二维码"
		return
	}
	m.status = "已导出二维码：" + msg.path + " · 用手机相册选择此图"
}

// showQRURL 把完整登录链接放进状态栏，便于鼠标选中或终端复制；
// 链接里只有一次性 key，不含 token。
func (m *Model) showQRURL() {
	if !m.qr.active || m.qr.loading || m.qr.challenge.URL == "" {
		m.status = "二维码尚未就绪 · 稍后再按 u"
		return
	}
	m.status = "登录链接（可复制）：" + m.qr.challenge.URL
}

// onQRPollMsg 处理一次轮询回包；已扫码/等待继续下一 tick，过期停止。
func (m *Model) onQRPollMsg(msg qrPollMsg) tea.Cmd {
	if msg.gen != m.qrGen || !m.qr.active {
		return nil
	}
	if msg.err != nil {
		m.qr.lastErr = msg.err
		m.qr.status = ""
		m.status = "扫码状态查询失败：" + errReason(msg.err) + " · 按 r 刷新二维码"
		return nil
	}
	m.qr.lastErr = nil
	m.qr.status = msg.state.Status
	switch msg.state.Status {
	case kugou.LoginOK:
		m.qrGen++ // 作废可能已排队的轮询
		m.qr = qrState{}
		cmds := m.resetForNewLogin("登录成功 · 正在刷新资料与每日推荐…")
		if m.accountsStore != nil {
			cmds = append(cmds, m.reloadAccounts())
		}
		return tea.Batch(cmds...)
	case kugou.LoginExpired:
		m.status = "二维码已过期 · 按 r 刷新 · F5 重新扫码"
		return nil
	default:
		if msg.state.Status == kugou.LoginScanned {
			m.status = "已扫码，等待手机确认… · Esc 取消"
		} else {
			m.status = "等待扫码 · 手机扫码后确认登录 · Esc 取消"
		}
		return tea.Tick(qrPollInterval, func(time.Time) tea.Msg {
			return qrPollTickMsg{gen: msg.gen}
		})
	}
}

// scanStatusText 是账号页扫码区的状态文案。
func scanStatusText(status kugou.LoginStatus, err error) string {
	switch {
	case err != nil:
		return "状态查询失败 · 按 r 刷新二维码"
	case status == kugou.LoginScanned:
		return "已扫码，等待手机确认…"
	case status == kugou.LoginExpired:
		return "二维码已过期 · 按 r 刷新"
	case status == kugou.LoginOK:
		return "登录成功，正在刷新资料…"
	default:
		return "等待扫码 · 用酷狗概念版 App 扫描"
	}
}

// ---- 退出登录 ----

func (m *Model) requestLogout() {
	if m.auth != authLoggedIn && m.profile.user.UserID == "" {
		m.status = "未登录，无需退出登录"
		return
	}
	m.pushModal(Modal{
		Kind:  ModalLogout,
		Title: "退出登录",
		Text:  "将清空登录态、FM 状态与仅登录可见的列表",
		Focus: 0,
	})
}

func (m *Model) confirmLogout() tea.Cmd {
	m.modals = m.modals[:len(m.modals)-1]
	// 先停后台扫码轮询，再清空登录态。
	m.qrGen++
	m.qr = qrState{}
	m.status = "正在退出登录…"
	if m.api == nil {
		return m.applyLoggedOut(false, nil)
	}
	return logoutCmd(m.api)
}

func (m *Model) onLogoutMsg(msg logoutMsg) tea.Cmd {
	if msg.err != nil {
		m.status = "退出登录失败：" + errReason(msg.err) + " · 可再按 F9/L 重试"
		return nil
	}
	return m.applyLoggedOut(msg.persisted, msg.err)
}

// applyLoggedOut 清空仅登录可见的数据并回到未登录态，同时切回 anonymous 历史。
func (m *Model) applyLoggedOut(persisted bool, _ error) tea.Cmd {
	m.auth = authLoggedOut
	m.profile = profileState{loaded: true}
	m.vipGen++
	m.vip = vipState{}
	m.clearAvatar()
	m.daily = dailyState{}
	m.playlists = nil
	m.playlistsLoaded = true
	m.playlistsErr = nil
	m.detail = false
	m.detailState = playlistDetail{}
	m.search = searchState{}
	m.historyOpen = false
	m.historyStoreReset()
	m.clearFM()
	m.nowPlaying = ""
	m.nowSong = kugou.Song{}
	if persisted {
		m.status = "已退出登录 · 已清空登录态与仅登录可见数据"
	} else {
		m.status = "已退出（数据层未提供会话清理）· 重启后可能恢复登录"
	}
	return m.switchHistoryUser("")
}

// formatBackupCode 返回完整二维码 key，供用户复制到登录链接使用；
// key 是一次性扫码凭据，不是 token。
func formatBackupCode(key string) string {
	if key == "" {
		return "—"
	}
	return strings.TrimSpace(key)
}
