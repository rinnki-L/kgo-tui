package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/config"
	"github.com/rinnki-L/kgo-tui/internal/kugou"
)

// smsCountdownSeconds 是发送验证码后的冷却秒数；期间禁止重复发送。
const smsCountdownSeconds = 60

// AccountStore 是账号页需要的多账号存储子集。账号列表与删除都在 tea.Cmd
// 里执行，绝不在 Update 里读写磁盘；持久化与权限由 config.AccountStore 保证。
type AccountStore interface {
	List() (config.Accounts, error)
	Remove(userID string) error
}

// AccountSwitcher 由宿主实现：切换激活账号并把该账号的会话加载进数据层。
// TUI 只负责在成功后重置自己的会话状态；切换失败必须保留原账号。
type AccountSwitcher interface {
	Switch(userID string) error
}

// SMSLoginAPI 是短信登录的最小能力集合。SMSCode 只提交一次，倒计时与
// 重复发送拦截由 TUI 维护；LoginSMS 成功后会由宿主写入账号存储。
type SMSLoginAPI interface {
	SMSCode(ctx context.Context, phone string) error
	LoginSMS(ctx context.Context, phone, code string) (kugou.LoginState, error)
}

// WithAccounts 注入多账号存储；nil 时账号页保持 v1 单账号布局。
func WithAccounts(store AccountStore) Option {
	return func(m *Model) {
		m.accountsStore = store
	}
}

// WithAccountSwitcher 注入切换账号实现（通常由 cmd 组合 AccountStore.Switch
// 与重新加载账号会话）。
func WithAccountSwitcher(sw AccountSwitcher) Option {
	return func(m *Model) {
		m.accountSwitcher = sw
	}
}

// WithSMS 注入短信登录能力；nil 时 F6 只提示未接入。
func WithSMS(api SMSLoginAPI) Option {
	return func(m *Model) {
		m.smsAPI = api
	}
}

type accountsState struct {
	items   []config.SavedAccount
	active  string
	sel     int
	note    string // 列表刷新完成后要保留的状态栏文案
	loading bool
	loaded  bool
	err     error
}

type smsState struct {
	active bool
	// step 0 = 输入手机号，1 = 输入验证码。
	step     int
	phone    string
	code     string
	sending  bool
	logging  bool
	codeSent bool
	remain   int
	errText  string
}

// ---- 多账号 ----

type accountsMsg struct {
	gen      uint64
	accounts config.Accounts
	err      error
}

type accountSwitchMsg struct {
	gen    uint64
	userID string
	err    error
}

type accountRemoveMsg struct {
	gen       uint64
	userID    string
	wasActive bool
	err       error
}

func accountsCmd(store AccountStore, gen uint64) tea.Cmd {
	return func() tea.Msg {
		list, err := store.List()
		return accountsMsg{gen: gen, accounts: list, err: err}
	}
}

// reloadAccounts 刷新账号列表；store 未注入时无动作。
func (m *Model) reloadAccounts() tea.Cmd {
	if m.accountsStore == nil {
		return nil
	}
	m.accountGen++
	m.accounts.loading = true
	m.accounts.err = nil
	return accountsCmd(m.accountsStore, m.accountGen)
}

func (m *Model) onAccountsMsg(msg accountsMsg) tea.Cmd {
	if msg.gen != m.accountGen {
		return nil
	}
	m.accounts.loading = false
	m.accounts.loaded = true
	if msg.err != nil {
		m.accounts.err = msg.err
		if m.page == PageAccount {
			m.status = "读取账号列表失败：" + errReason(msg.err) + " · 按 r 重试"
		}
		return nil
	}
	m.accounts.err = nil
	m.accounts.items = msg.accounts.Items
	m.accounts.active = msg.accounts.ActiveUserID
	m.syncAccountSelection()
	// 登录态已确认时，账号列表的激活 ID 是启动后最早可用的账号身份；
	// 据此切换到该账号的历史文件（资料回包到达后仍会再校验一次）。
	var cmd tea.Cmd
	if m.auth == authLoggedIn && m.accounts.active != "" {
		cmd = m.switchHistoryUser(m.accounts.active)
	}
	if m.accounts.note != "" {
		m.status = m.accounts.note
		m.accounts.note = ""
		return cmd
	}
	if m.page == PageAccount && m.accountsStore != nil {
		switch {
		case len(m.accounts.items) == 0:
			m.status = "暂无已保存账号 · n 扫码新增 · F6 短信登录"
		default:
			m.status = fmt.Sprintf("已保存 %d 个账号 · Enter 切换 · d 删除 · n 新增", len(m.accounts.items))
		}
	}
	return cmd
}

// syncAccountSelection 把选中项停在激活账号；没有激活账号时停在第一项。
func (m *Model) syncAccountSelection() {
	sel := 0
	if m.accounts.active != "" {
		for i, item := range m.accounts.items {
			if item.UserID == m.accounts.active {
				sel = i
				break
			}
		}
	}
	m.setAccountSelection(sel)
}

func (m *Model) setAccountSelection(sel int) {
	n := len(m.accounts.items)
	if n == 0 {
		m.accounts.sel = 0
		return
	}
	if sel < 0 {
		sel = 0
	}
	if sel >= n {
		sel = n - 1
	}
	m.accounts.sel = sel
}

func (m Model) accountSelection() int {
	return m.accounts.sel
}

func (m Model) selectedAccount() (config.SavedAccount, bool) {
	idx := m.accountSelection()
	if idx < 0 || idx >= len(m.accounts.items) {
		return config.SavedAccount{}, false
	}
	return m.accounts.items[idx], true
}

// accountSectionVisible 报告账号页是否展示多账号列表。
func (m Model) accountSectionVisible() bool {
	return m.page == PageAccount && m.accountsStore != nil && !m.qr.active && !m.historyOpen
}

// moveAccountSelection 在账号列表内上下移动；列表为空时给出新增提示。
func (m *Model) moveAccountSelection(delta int) {
	if len(m.accounts.items) == 0 {
		m.status = "暂无已保存账号 · n 扫码新增 · F6 短信登录"
		return
	}
	m.setAccountSelection(m.accountSelection() + delta)
	item, _ := m.selectedAccount()
	mark := ""
	if item.UserID == m.accounts.active {
		mark = " · 当前账号"
	}
	m.status = "选中 " + displayAccountName(item) + "（ID " + item.UserID + "）" + mark
}

// activateSelectedAccount 切换选中账号；选中当前账号时只刷新资料。
func (m *Model) activateSelectedAccount() tea.Cmd {
	item, ok := m.selectedAccount()
	if !ok {
		m.status = "没有可切换的账号 · n 扫码新增 · F6 短信登录"
		return nil
	}
	if item.UserID == m.accounts.active {
		if m.accountSwitcher == nil {
			m.status = "已是当前账号 · r 刷新资料"
			return nil
		}
		m.status = "已是当前账号 · 正在刷新资料…"
		return m.reloadProfile()
	}
	return m.switchAccount(item.UserID)
}

func (m *Model) switchAccount(userID string) tea.Cmd {
	if m.accountSwitcher == nil {
		m.status = "切换账号未接入 · 可 F5 扫码重新登录"
		return nil
	}
	if userID == m.accounts.active {
		m.status = "已是当前账号"
		return nil
	}
	m.accountGen++
	gen := m.accountGen
	m.status = "正在切换账号…"
	sw := m.accountSwitcher
	return func() tea.Msg {
		return accountSwitchMsg{gen: gen, userID: userID, err: sw.Switch(userID)}
	}
}

func (m *Model) onAccountSwitchMsg(msg accountSwitchMsg) tea.Cmd {
	if msg.gen != m.accountGen {
		return nil
	}
	if msg.err != nil {
		// 失败保留原账号与原数据，只提示并允许重试。
		m.accounts.note = "切换账号失败：" + errReason(msg.err) + " · 已保留原账号"
		return m.reloadAccounts()
	}
	status := "已切换到 " + m.accountName(msg.userID) + " · 正在刷新资料…"
	cmds := m.resetForNewLogin(status)
	if cmd := m.switchHistoryUser(msg.userID); cmd != nil {
		cmds = append(cmds, cmd)
	}
	m.accounts.note = status
	return tea.Batch(append(cmds, m.reloadAccounts())...)
}

func (m Model) accountName(userID string) string {
	for _, item := range m.accounts.items {
		if item.UserID == userID {
			return displayAccountName(item)
		}
	}
	return "账号 " + userID
}

func displayAccountName(item config.SavedAccount) string {
	if strings.TrimSpace(item.Nickname) != "" {
		return item.Nickname
	}
	if strings.TrimSpace(item.UserID) != "" {
		return "用户 " + item.UserID
	}
	return "未知账号"
}

// resetForNewLogin 在切换账号或重新登录后清空上一个账号的会话数据，并作废
// 所有在途请求的代次，保证旧账号的迟到回包不会覆盖新账号。
func (m *Model) resetForNewLogin(status string) []tea.Cmd {
	// 作废在途回包。
	m.profileGen++
	m.dailyGen++
	m.playlistsGen++
	m.searchGen++
	m.coverGen++
	m.lyricGen++
	m.avatarGen++
	m.qrGen++
	m.accountGen++
	m.smsGen++

	m.qr = qrState{}
	m.profile = profileState{loaded: false}
	m.clearAvatar()
	m.daily = dailyState{}
	m.playlists = nil
	m.playlistsLoading = false
	m.playlistsLoaded = false
	m.playlistsErr = nil
	m.detail = false
	m.detailState = playlistDetail{}
	m.search = searchState{}
	m.liked = map[string]bool{}
	m.history = historyState{}
	m.historyOpen = false
	m.historyStoreReset()
	m.clearFM()
	m.cover = coverState{}
	m.lyric = lyricState{}
	m.lyrics = map[string][]kugou.LyricLine{}
	m.backDepth = 0
	m.resetSecondary()
	m.auth = authLoggedIn
	m.status = status
	return []tea.Cmd{m.reloadProfile(), m.reloadDaily(), m.reloadPlaylists()}
}

// requestRemoveAccount 打开删除确认；删除当前账号会额外说明后果。
func (m *Model) requestRemoveAccount() {
	item, ok := m.selectedAccount()
	if !ok {
		m.status = "没有可删除的账号 · n 扫码新增 · F6 短信登录"
		return
	}
	active := item.UserID == m.accounts.active
	title := "删除账号"
	m.pushModal(Modal{
		Kind:       ModalDeleteAccount,
		Title:      title,
		Text:       displayAccountName(item) + "（ID " + item.UserID + "）",
		UserID:     item.UserID,
		AccountAct: active,
		Focus:      0,
	})
}

func (m *Model) confirmRemoveAccount(top Modal) tea.Cmd {
	m.modals = m.modals[:len(m.modals)-1]
	userID := top.UserID
	wasActive := top.AccountAct
	if m.accountsStore == nil || userID == "" {
		m.status = "账号存储未接入 · 无法删除"
		return nil
	}
	m.accountGen++
	gen := m.accountGen
	store := m.accountsStore
	m.status = "正在删除账号…"
	return func() tea.Msg {
		return accountRemoveMsg{gen: gen, userID: userID, wasActive: wasActive, err: store.Remove(userID)}
	}
}

func (m *Model) onAccountRemoveMsg(msg accountRemoveMsg) tea.Cmd {
	if msg.gen != m.accountGen {
		return nil
	}
	if msg.err != nil {
		m.accounts.note = "删除账号失败：" + errReason(msg.err) + " · 账号与登录态未改变"
		return m.reloadAccounts()
	}
	var cmd tea.Cmd
	if msg.wasActive {
		cmd = m.applyLoggedOut(true, nil)
		m.accounts.note = "已删除当前账号 · 已退出登录并清空仅登录可见数据"
	} else {
		m.accounts.note = "已删除账号 · 其他账号不受影响"
	}
	m.status = m.accounts.note
	if reload := m.reloadAccounts(); reload != nil {
		cmd = tea.Batch(cmd, reload)
	}
	return cmd
}

// ---- 短信登录 ----

type smsSendMsg struct {
	gen   uint64
	phone string
	err   error
}

type smsLoginMsg struct {
	gen   uint64
	phone string
	code  string
	state kugou.LoginState
	err   error
}

type smsTickMsg struct{ gen uint64 }

func smsSendCmd(api SMSLoginAPI, phone string, gen uint64) tea.Cmd {
	return func() tea.Msg {
		return smsSendMsg{gen: gen, phone: phone, err: api.SMSCode(context.Background(), phone)}
	}
}

func smsLoginCmd(api SMSLoginAPI, phone, code string, gen uint64) tea.Cmd {
	return func() tea.Msg {
		state, err := api.LoginSMS(context.Background(), phone, code)
		return smsLoginMsg{gen: gen, phone: phone, code: code, state: state, err: err}
	}
}

// openSMSLogin 打开短信登录面板（F6）；已登录时同样可用来切换/新增账号。
func (m *Model) openSMSLogin() {
	if m.smsAPI == nil {
		m.status = "短信登录未接入 · 可 F5 扫码登录"
		return
	}
	m.smsGen++
	m.sms = smsState{active: true}
	m.pushModal(Modal{Kind: ModalSMS, Title: "短信登录"})
	m.status = "短信登录 · 输入 11 位手机号 · Enter 发送验证码 · Esc 取消"
}

func (m *Model) closeSMSLogin(status string) {
	if len(m.modals) > 0 && m.modals[len(m.modals)-1].Kind == ModalSMS {
		m.modals = m.modals[:len(m.modals)-1]
	}
	m.smsGen++
	m.sms = smsState{}
	if status != "" {
		m.status = status
	}
}

func (m *Model) handleSMSKey(msg tea.KeyPressMsg) tea.Cmd {
	k := msg.String()
	switch k {
	case "esc":
		m.closeSMSLogin("已取消短信登录")
		return nil
	case "backspace":
		if m.sms.step == 0 {
			m.sms.phone = dropLastRune(m.sms.phone)
		} else {
			m.sms.code = dropLastRune(m.sms.code)
		}
		m.sms.errText = ""
		return nil
	}

	if k == "enter" {
		return m.submitSMS()
	}
	if k == "s" && m.sms.step == 1 && m.sms.remain == 0 {
		return m.sendSMSCode()
	}

	ch := smsDigit(msg)
	if ch == "" {
		return nil
	}
	if m.sms.step == 0 {
		if len(m.sms.phone) >= 11 {
			return nil
		}
		m.sms.phone += ch
	} else {
		if len(m.sms.code) >= 6 {
			return nil
		}
		m.sms.code += ch
	}
	m.sms.errText = ""
	return nil
}

func (m *Model) submitSMS() tea.Cmd {
	if m.sms.sending || m.sms.logging {
		return nil
	}
	if m.sms.step == 0 {
		phone, err := kugou.NormalizePhone(m.sms.phone)
		if err != nil {
			m.sms.errText = "手机号应为 11 位数字"
			return nil
		}
		if m.sms.remain > 0 {
			m.sms.errText = fmt.Sprintf("请等待 %d 秒后再重新发送", m.sms.remain)
			return nil
		}
		m.sms.phone = phone
		return m.sendSMSCode()
	}
	if len(m.sms.code) != 6 {
		m.sms.errText = "验证码为 6 位数字"
		return nil
	}
	if m.smsAPI == nil {
		m.sms.errText = "短信登录未接入"
		return nil
	}
	m.sms.logging = true
	m.sms.errText = ""
	m.status = "正在登录…"
	return smsLoginCmd(m.smsAPI, m.sms.phone, m.sms.code, m.smsGen)
}

func (m *Model) sendSMSCode() tea.Cmd {
	if m.smsAPI == nil || m.sms.sending || m.sms.remain > 0 {
		return nil
	}
	m.sms.sending = true
	m.sms.errText = ""
	m.status = "正在发送验证码…"
	return smsSendCmd(m.smsAPI, m.sms.phone, m.smsGen)
}

func (m *Model) onSMSSendMsg(msg smsSendMsg) tea.Cmd {
	if !m.sms.active || msg.gen != m.smsGen {
		return nil
	}
	m.sms.sending = false
	if msg.err != nil {
		m.sms.errText = smsErrorText(msg.err)
		m.status = "验证码发送失败 · " + m.sms.errText
		return nil
	}
	m.sms.step = 1
	m.sms.codeSent = true
	m.sms.remain = smsCountdownSeconds
	m.sms.code = ""
	m.sms.errText = ""
	m.status = fmt.Sprintf("验证码已发送至 %s · %d 秒后可重发", kugou.MaskPhone(m.sms.phone), m.sms.remain)
	return smsTickCmd(m.smsGen)
}

func smsTickCmd(gen uint64) tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg {
		return smsTickMsg{gen: gen}
	})
}

func (m *Model) onSMSTickMsg(msg smsTickMsg) tea.Cmd {
	if !m.sms.active || msg.gen != m.smsGen || m.sms.step != 1 {
		return nil
	}
	if m.sms.remain > 0 {
		m.sms.remain--
	}
	if m.sms.remain <= 0 {
		m.sms.remain = 0
		return nil
	}
	return smsTickCmd(msg.gen)
}

func (m *Model) onSMSLoginMsg(msg smsLoginMsg) tea.Cmd {
	if !m.sms.active || msg.gen != m.smsGen {
		return nil
	}
	m.sms.logging = false
	if msg.err != nil {
		m.sms.errText = smsErrorText(msg.err)
		m.status = "短信登录失败 · " + m.sms.errText
		return nil
	}
	if msg.state.Status != kugou.LoginOK {
		m.sms.errText = "登录未完成，请重试或改用扫码登录"
		return nil
	}
	m.closeSMSLogin("")
	cmds := m.resetForNewLogin("短信登录成功 · 正在刷新资料与每日推荐…")
	return tea.Batch(append(cmds, m.reloadAccounts())...)
}

// smsErrorText 把协议哨兵错误翻成用户可执行的下一步，不把服务端原文上屏。
func smsErrorText(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, kugou.ErrSMSRateLimited):
		return "发送过于频繁，请稍后再试"
	case errors.Is(err, kugou.ErrSMSCodeExpired):
		return "验证码已过期，请重新获取"
	case errors.Is(err, kugou.ErrSMSCodeInvalid):
		return "验证码错误或已失效，请重新输入"
	case errors.Is(err, kugou.ErrInvalidPhone):
		return "手机号应为 11 位数字"
	case errors.Is(err, kugou.ErrPhoneMultiAccount):
		return "该手机号关联多个账号 · 请选择已有账号登录，或用 LoginSMSWithUser 指定账号"
	default:
		return "短信登录失败：" + errReason(err) + " · 可重试"
	}
}

// smsDigit 只接受数字键；输入框聚焦时 q 等字母仍是字符，不触发全局键。
func smsDigit(msg tea.KeyPressMsg) string {
	text := msg.Text
	if text == "" {
		text = msg.String()
	}
	if len(text) == 1 && text[0] >= '0' && text[0] <= '9' {
		return text
	}
	return ""
}

func dropLastRune(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return s
	}
	return string(r[:len(r)-1])
}
