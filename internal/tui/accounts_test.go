package tui

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/config"
	"github.com/rinnki-L/kgo-tui/internal/kugou"
	"github.com/rinnki-L/kgo-tui/internal/player"
)

// fakeAccountStore 是内存版多账号存储，不读写磁盘。
type fakeAccountStore struct {
	mu      sync.Mutex
	items   []config.SavedAccount
	active  string
	removed []string
	listErr error
	calls   int
}

func (s *fakeAccountStore) List() (config.Accounts, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.listErr != nil {
		return config.Accounts{}, s.listErr
	}
	return config.Accounts{
		Items:        append([]config.SavedAccount(nil), s.items...),
		ActiveUserID: s.active,
	}, nil
}

func (s *fakeAccountStore) Remove(userID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removed = append(s.removed, userID)
	for i := range s.items {
		if s.items[i].UserID == userID {
			s.items = append(s.items[:i], s.items[i+1:]...)
			break
		}
	}
	if s.active == userID {
		s.active = ""
	}
	return nil
}

func (s *fakeAccountStore) removedIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.removed...)
}

func (s *fakeAccountStore) setActive(userID string) {
	s.mu.Lock()
	s.active = userID
	s.mu.Unlock()
}

// fakeSwitcher 模拟宿主切换：更新存储激活指针并记录调用。
type fakeSwitcher struct {
	mu        sync.Mutex
	store     *fakeAccountStore
	calls     []string
	switchErr error
}

func (s *fakeSwitcher) Switch(userID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, userID)
	if s.switchErr != nil {
		return s.switchErr
	}
	if s.store != nil {
		s.store.setActive(userID)
	}
	return nil
}

func (s *fakeSwitcher) switched() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.calls...)
}

// accountFakeAPI 复用 waveAPI 的数据能力，并编排短信登录的发送/登录结果。
type accountFakeAPI struct {
	*waveAPI

	mu          sync.Mutex
	sendErr     error
	loginErr    error
	sendCalls   int
	loginCalls  int
	sendPhones  []string
	loginPhones []string
	loginCodes  []string
}

func newAccountFakeAPI() *accountFakeAPI {
	return &accountFakeAPI{waveAPI: newWaveAPI(1, 1)}
}

func (a *accountFakeAPI) setSendErr(err error) {
	a.mu.Lock()
	a.sendErr = err
	a.mu.Unlock()
}

func (a *accountFakeAPI) setLoginErr(err error) {
	a.mu.Lock()
	a.loginErr = err
	a.mu.Unlock()
}

func (a *accountFakeAPI) sendCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sendCalls
}

func (a *accountFakeAPI) loginCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.loginCalls
}

func (a *accountFakeAPI) lastSendPhone() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.sendPhones) == 0 {
		return ""
	}
	return a.sendPhones[len(a.sendPhones)-1]
}

func (a *accountFakeAPI) SMSCode(_ context.Context, phone string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sendCalls++
	a.sendPhones = append(a.sendPhones, phone)
	return a.sendErr
}

func (a *accountFakeAPI) LoginSMS(_ context.Context, phone, code string) (kugou.LoginState, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.loginCalls++
	a.loginPhones = append(a.loginPhones, phone)
	a.loginCodes = append(a.loginCodes, code)
	if a.loginErr != nil {
		return kugou.LoginState{}, a.loginErr
	}
	a.waveAPI.setLogin(true)
	return kugou.LoginState{Status: kugou.LoginOK, UserID: "90001", Nickname: "测试用户"}, nil
}

func savedAccount(id, nick, mask string, active bool) config.SavedAccount {
	return config.SavedAccount{
		UserID:      id,
		Nickname:    nick,
		PhoneMasked: mask,
		VIPType:     "概念版 VIP",
		LastLoginAt: time.Date(2026, 12, 10, 8, 30, 0, 0, time.Local),
	}
}

func newHubStore(active string, items ...config.SavedAccount) *fakeAccountStore {
	return &fakeAccountStore{items: items, active: active}
}

func accountHubModel(t *testing.T, w, h int, api *accountFakeAPI, store *fakeAccountStore, sw *fakeSwitcher) Model {
	t.Helper()
	m := New(player.NewFake(),
		WithAPI(api),
		WithAuthState(true),
		WithAccounts(store),
		WithAccountSwitcher(sw),
		WithSMS(api),
	)
	next, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	m = next.(Model)
	if cmd := m.Init(); cmd != nil {
		m = execCmd(t, m, cmd)
	}
	nextPage, cmd := press(t, m, keyPress('8', "8"))
	return execCmd(t, nextPage, cmd)
}

// runCmdWithFollow 执行一条命令并继续执行 Update 返回的后续命令。
// execCmd 只处理一轮，账号切换/短信登录成功后返回的刷新批需要这里接住。
func runCmdWithFollow(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	if cmd == nil {
		return m
	}
	next, follow := m.Update(cmd())
	m = next.(Model)
	return execCmd(t, m, follow)
}

func TestAccountListShowsSavedAccounts(t *testing.T) {
	store := newHubStore("1002",
		savedAccount("1001", "甲用户", "", false),
		savedAccount("1002", "乙用户", "138*****90", true),
	)
	api := newAccountFakeAPI()
	m := accountHubModel(t, 120, 40, api, store, &fakeSwitcher{store: store})
	frame := plainContent(m.View())
	for _, want := range []string{"已保存账号", "甲用户", "1001", "扫码登录", "乙用户", "138*****90", "●当前"} {
		if !strings.Contains(frame, want) {
			t.Errorf("多账号列表缺少 %q\n%s", want, frame)
		}
	}
	if m.accountSelection() != 1 {
		t.Fatalf("选中项应停在激活账号，sel=%d", m.accountSelection())
	}
	assertFullFrame(t, m, 120, 40)
	goldenView(t, "account-accounts-120x40", m)

	compact := accountHubModel(t, 60, 24, newAccountFakeAPI(), newHubStore("1002",
		savedAccount("1001", "甲用户", "", false),
		savedAccount("1002", "乙用户", "138*****90", true),
	), &fakeSwitcher{})
	assertFullFrame(t, compact, 60, 24)
	goldenView(t, "account-accounts-60x24", compact)
}

func TestAccountListEmptyAndLoggedOutStates(t *testing.T) {
	empty := accountHubModel(t, 120, 40, newAccountFakeAPI(), newHubStore(""), &fakeSwitcher{})
	frame := plainContent(empty.View())
	for _, want := range []string{"暂无已保存账号", "n 扫码新增", "F6 短信登录"} {
		if !strings.Contains(frame, want) {
			t.Errorf("空列表缺少 %q\n%s", want, frame)
		}
	}

	api := newAccountFakeAPI()
	api.setLogin(false)
	out := New(player.NewFake(), WithAPI(api), WithAuthState(false),
		WithAccounts(newHubStore("1001", savedAccount("1001", "甲用户", "", true))),
		WithSMS(api))
	upd, _ := out.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	out = upd.(Model)
	out = execCmd(t, out, out.Init())
	next, cmd := press(t, out, keyPress('8', "8"))
	out = execCmd(t, next, cmd)
	frame = plainContent(out.View())
	for _, want := range []string{"○ 未登录", "已保存账号", "甲用户", "Enter 切换"} {
		if !strings.Contains(frame, want) {
			t.Errorf("未登录账号页缺少 %q\n%s", want, frame)
		}
	}
}

func TestAccountSwitchReloadsAndClearsSessionState(t *testing.T) {
	store := newHubStore("1001",
		savedAccount("1001", "甲用户", "", true),
		savedAccount("1002", "乙用户", "", false),
	)
	sw := &fakeSwitcher{store: store}
	api := newAccountFakeAPI()
	m := accountHubModel(t, 120, 40, api, store, sw)

	// 植入属于旧账号的数据，切换成功后必须清空。
	m.history.songs = []kugou.Song{{Hash: "old", Title: "旧歌"}}
	m.liked["old"] = true
	m.search.songs = []kugou.Song{{Hash: "old", Title: "旧歌"}}
	oldDailyGen := m.dailyGen
	oldProfileGen := m.profileGen

	next, cmd := press(t, m, keyPress('j', "j"))
	m = next
	if m.accountSelection() != 1 {
		t.Fatalf("方向键应移到第二个账号，sel=%d", m.accountSelection())
	}
	next, cmd = press(t, m, keyPress(tea.KeyEnter, ""))
	m = runCmdWithFollow(t, next, cmd)

	if calls := sw.switched(); len(calls) != 1 || calls[0] != "1002" {
		t.Fatalf("切换调用 = %v, want [1002]", calls)
	}
	if len(m.history.songs) != 0 || m.liked["old"] || len(m.search.songs) != 0 {
		t.Fatalf("切换后旧账号数据未清空: history=%d likedOld=%v search=%d",
			len(m.history.songs), m.liked["old"], len(m.search.songs))
	}
	if m.auth != authLoggedIn {
		t.Fatalf("切换成功后 auth=%v", m.auth)
	}
	if len(m.daily.songs) == 0 || len(m.playlists) == 0 {
		t.Fatalf("切换后未刷新列表: daily=%d playlists=%d status=%q dailyErr=%v plErr=%v", len(m.daily.songs), len(m.playlists), m.status, m.daily.err, m.playlistsErr)
	}

	// 旧代次的每日推荐/资料回包必须被丢弃。
	upd, _ := m.Update(dailyMsg{gen: oldDailyGen, songs: []kugou.Song{{Hash: "stale", Title: "旧回包"}}})
	m = upd.(Model)
	upd, _ = m.Update(profileMsg{gen: oldProfileGen, user: kugou.User{Nickname: "旧账号"}})
	m = upd.(Model)
	for _, song := range m.daily.songs {
		if song.Hash == "stale" {
			t.Fatal("旧账号的迟到每日推荐回包未被丢弃")
		}
	}
	if m.profile.user.Nickname == "旧账号" {
		t.Fatal("旧账号的迟到资料回包未被丢弃")
	}
}

func TestAccountSwitchFailureKeepsOriginalState(t *testing.T) {
	store := newHubStore("1001",
		savedAccount("1001", "甲用户", "", true),
		savedAccount("1002", "乙用户", "", false),
	)
	sw := &fakeSwitcher{store: store, switchErr: errors.New("会话文件缺失")}
	api := newAccountFakeAPI()
	m := accountHubModel(t, 120, 40, api, store, sw)
	beforeDaily := len(m.daily.songs)
	beforeNick := m.profile.user.Nickname

	next, cmd := press(t, m, keyPress('j', "j"))
	m = next
	next, cmd = press(t, m, keyPress(tea.KeyEnter, ""))
	m = runCmdWithFollow(t, next, cmd)

	if !strings.Contains(m.status, "切换账号失败") || !strings.Contains(m.status, "已保留原账号") {
		t.Fatalf("失败提示 = %q", m.status)
	}
	if m.accounts.active != "1001" || m.profile.user.Nickname != beforeNick || len(m.daily.songs) != beforeDaily {
		t.Fatalf("切换失败不应改动原状态: active=%s nick=%q daily=%d",
			m.accounts.active, m.profile.user.Nickname, len(m.daily.songs))
	}
}

func TestAccountDeleteNeedsConfirmation(t *testing.T) {
	store := newHubStore("1001",
		savedAccount("1001", "甲用户", "", true),
		savedAccount("1002", "乙用户", "138*****90", false),
	)
	m := accountHubModel(t, 120, 40, newAccountFakeAPI(), store, &fakeSwitcher{store: store})

	// 选中非激活账号删除：默认焦点在取消，Enter 不删除。
	next, _ := press(t, m, keyPress('j', "j"))
	m = next
	next, _ = press(t, m, keyPress('d', "d"))
	m = next
	if len(m.modals) != 1 || m.modals[0].Kind != ModalDeleteAccount {
		t.Fatalf("d 应打开删除确认，modals=%d", len(m.modals))
	}
	if m.modals[0].AccountAct {
		t.Fatal("非激活账号不应标记为删除当前账号")
	}
	frame := plainContent(m.View())
	for _, want := range []string{"确定删除账号", "其他账号不受影响", "取消", "删除"} {
		if !strings.Contains(frame, want) {
			t.Errorf("删除确认缺少 %q\n%s", want, frame)
		}
	}
	m, _ = press(t, m, keyPress(tea.KeyEnter, ""))
	if len(m.modals) != 0 || len(store.removedIDs()) != 0 {
		t.Fatalf("默认焦点取消：modals=%d removed=%v", len(m.modals), store.removedIDs())
	}

	// 再次删除并确认。
	next, _ = press(t, m, keyPress('d', "d"))
	m = next
	next, _ = press(t, m, keyPress(tea.KeyTab, ""))
	next, cmd := press(t, next, keyPress(tea.KeyEnter, ""))
	m = runCmdWithFollow(t, next, cmd)
	if got := store.removedIDs(); len(got) != 1 || got[0] != "1002" {
		t.Fatalf("删除调用 = %v, want [1002]", got)
	}
	if m.auth != authLoggedIn {
		t.Fatalf("删除非激活账号不应退出登录，auth=%v", m.auth)
	}
}

func TestDeleteCurrentAccountExplainsAndLogsOut(t *testing.T) {
	store := newHubStore("1001", savedAccount("1001", "甲用户", "", true))
	m := accountHubModel(t, 120, 40, newAccountFakeAPI(), store, &fakeSwitcher{store: store})

	next, _ := press(t, m, keyPress('d', "d"))
	m = next
	if len(m.modals) != 1 || !m.modals[0].AccountAct {
		t.Fatalf("删除当前账号应标记 AccountAct，modals=%+v", m.modals)
	}
	frame := plainContent(m.View())
	if !strings.Contains(frame, "当前激活账号") || !strings.Contains(frame, "退出登录") {
		t.Fatalf("删除当前账号未说明后果\n%s", frame)
	}

	next, _ = press(t, m, keyPress(tea.KeyTab, ""))
	next, cmd := press(t, next, keyPress(tea.KeyEnter, ""))
	m = runCmdWithFollow(t, next, cmd)
	if m.auth != authLoggedOut {
		t.Fatalf("删除当前账号后 auth=%v, want loggedOut", m.auth)
	}
	if !strings.Contains(m.status, "已删除当前账号") {
		t.Fatalf("删除当前账号提示 = %q", m.status)
	}
}

// typeSMS 按字符把手机号/验证码输入短信面板。
func typeSMS(t *testing.T, m Model, text string) Model {
	t.Helper()
	for _, r := range text {
		next, _ := press(t, m, keyPress(r, string(r)))
		m = next
	}
	return m
}

func openSMS(t *testing.T, m Model) Model {
	t.Helper()
	next, cmd := press(t, m, keyPress(tea.KeyF6, ""))
	m = next
	if len(m.modals) != 1 || m.modals[0].Kind != ModalSMS {
		t.Fatalf("F6 应打开短信登录面板，modals=%+v", m.modals)
	}
	return execCmd(t, m, cmd)
}

func TestSMSLoginValidationAndCountdown(t *testing.T) {
	api := newAccountFakeAPI()
	store := newHubStore("1001", savedAccount("1001", "甲用户", "", true))
	m := accountHubModel(t, 120, 40, api, store, &fakeSwitcher{store: store})
	m = openSMS(t, m)
	frame := plainContent(m.View())
	for _, want := range []string{"短信登录", "手机号（11 位数字）", "Enter 发送验证码"} {
		if !strings.Contains(frame, want) {
			t.Errorf("短信面板缺少 %q\n%s", want, frame)
		}
	}

	// 11 位校验：短号码不发请求。
	m = typeSMS(t, m, "138001")
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = next
	if cmd != nil || api.sendCount() != 0 {
		t.Fatalf("非法手机号不应发送验证码，cmd=%v calls=%d", cmd != nil, api.sendCount())
	}
	if !strings.Contains(m.sms.errText, "11 位") {
		t.Fatalf("非法手机号提示 = %q", m.sms.errText)
	}

	// 补足 11 位后发送成功，进入 60 秒倒计时。
	m = typeSMS(t, m, "13800")
	next, cmd = press(t, m, keyPress(tea.KeyEnter, ""))
	m = execCmd(t, next, cmd)
	if api.sendCount() != 1 || api.lastSendPhone() != "13800113800" {
		t.Fatalf("发送调用 = %d phone=%q", api.sendCount(), api.lastSendPhone())
	}
	if m.sms.step != 1 || m.sms.remain != 60 {
		t.Fatalf("发送后应进入验证码步骤并倒计时 60s，step=%d remain=%d", m.sms.step, m.sms.remain)
	}
	mask := kugou.MaskPhone("13800113800")
	if !strings.Contains(plainContent(m.View()), mask) {
		t.Fatalf("验证码步骤应显示脱敏手机号 %q\n%s", mask, plainContent(m.View()))
	}

	// 倒计时期间禁用重发，按 s 不发请求。
	next, cmd = press(t, m, keyPress('s', "s"))
	m = next
	if cmd != nil || api.sendCount() != 1 {
		t.Fatalf("倒计时期间不应重发，cmd=%v calls=%d", cmd != nil, api.sendCount())
	}
	for i := 0; i < 60; i++ {
		upd, _ := m.Update(smsTickMsg{gen: m.smsGen})
		m = upd.(Model)
	}
	if m.sms.remain != 0 {
		t.Fatalf("倒计时结束 remain=%d, want 0", m.sms.remain)
	}

	// 倒计时结束后可重发。
	next, cmd = press(t, m, keyPress('s', "s"))
	m = execCmd(t, next, cmd)
	if api.sendCount() != 2 {
		t.Fatalf("倒计时结束后 s 应重发，calls=%d", api.sendCount())
	}
}

func TestSMSLoginValidationAndSuccess(t *testing.T) {
	api := newAccountFakeAPI()
	store := newHubStore("1001", savedAccount("1001", "甲用户", "", true))
	m := accountHubModel(t, 120, 40, api, store, &fakeSwitcher{store: store})
	m = openSMS(t, m)
	m = typeSMS(t, m, "13800138000")
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = execCmd(t, next, cmd)
	if m.sms.step != 1 {
		t.Fatalf("step=%d, want 1", m.sms.step)
	}

	// 验证码不足 6 位不提交。
	m = typeSMS(t, m, "123")
	next, cmd = press(t, m, keyPress(tea.KeyEnter, ""))
	m = next
	if cmd != nil || api.loginCount() != 0 {
		t.Fatal("不足 6 位验证码不应提交")
	}
	if !strings.Contains(m.sms.errText, "6 位") {
		t.Fatalf("验证码长度提示 = %q", m.sms.errText)
	}

	m = typeSMS(t, m, "456")
	next, cmd = press(t, m, keyPress(tea.KeyEnter, ""))
	m = runCmdWithFollow(t, next, cmd)
	if api.loginCount() != 1 {
		t.Fatalf("登录调用 = %d", api.loginCount())
	}
	if m.sms.active || len(m.modals) != 0 {
		t.Fatalf("登录成功后应关闭面板: active=%v modals=%d", m.sms.active, len(m.modals))
	}
	if m.auth != authLoggedIn || m.profile.user.UserID != "90001" {
		t.Fatalf("登录成功后未刷新资料: auth=%v user=%+v", m.auth, m.profile.user)
	}
	if len(m.daily.songs) == 0 || len(m.playlists) == 0 {
		t.Fatalf("登录成功后页面数据未刷新: daily=%d playlists=%d", len(m.daily.songs), len(m.playlists))
	}
}

func TestSMSErrorMessagesAndStateKept(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"限流", kugou.ErrSMSRateLimited, "稍后再试"},
		{"过期", kugou.ErrSMSCodeExpired, "过期"},
		{"验证码错误", kugou.ErrSMSCodeInvalid, "验证码错误"},
		{"手机号非法", kugou.ErrInvalidPhone, "11 位"},
		{"多账号", kugou.ErrPhoneMultiAccount, "LoginSMSWithUser"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := smsErrorText(c.err); !strings.Contains(got, c.want) {
				t.Fatalf("smsErrorText(%v) = %q, want contains %q", c.err, got, c.want)
			}
		})
	}

	api := newAccountFakeAPI()
	api.setLoginErr(kugou.ErrSMSCodeInvalid)
	store := newHubStore("1001", savedAccount("1001", "甲用户", "", true))
	m := accountHubModel(t, 120, 40, api, store, &fakeSwitcher{store: store})
	m = openSMS(t, m)
	m = typeSMS(t, m, "13800138000")
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = execCmd(t, next, cmd)
	m = typeSMS(t, m, "123456")
	next, cmd = press(t, m, keyPress(tea.KeyEnter, ""))
	m = execCmd(t, next, cmd)
	if !m.sms.active || len(m.modals) != 1 {
		t.Fatal("登录失败应保留面板")
	}
	if !strings.Contains(m.sms.errText, "验证码错误") {
		t.Fatalf("登录失败文案 = %q", m.sms.errText)
	}
	if m.auth != authLoggedIn || m.profile.user.Nickname == "" {
		t.Fatal("登录失败不应清掉原账号状态")
	}

	// 发送失败同样保留输入与面板。
	api2 := newAccountFakeAPI()
	api2.setSendErr(kugou.ErrSMSRateLimited)
	store2 := newHubStore("1001", savedAccount("1001", "甲用户", "", true))
	m2 := accountHubModel(t, 120, 40, api2, store2, &fakeSwitcher{store: store2})
	m2 = openSMS(t, m2)
	m2 = typeSMS(t, m2, "13800138000")
	next, cmd = press(t, m2, keyPress(tea.KeyEnter, ""))
	m2 = execCmd(t, next, cmd)
	if !m2.sms.active || m2.sms.step != 0 || !strings.Contains(m2.sms.errText, "稍后再试") {
		t.Fatalf("发送失败后状态 = active=%v step=%d err=%q", m2.sms.active, m2.sms.step, m2.sms.errText)
	}
}

func TestSMSModalKeysAreInputNotGlobal(t *testing.T) {
	api := newAccountFakeAPI()
	store := newHubStore("1001", savedAccount("1001", "甲用户", "", true))
	m := accountHubModel(t, 120, 40, api, store, &fakeSwitcher{store: store})
	m = openSMS(t, m)
	// q 在输入框里是字符而不是退出；这里非数字应被忽略且不弹退出确认。
	next, _ := press(t, m, keyPress('q', "q"))
	m = next
	if len(m.modals) != 1 || m.modals[0].Kind != ModalSMS {
		t.Fatalf("输入框中的 q 不应触发退出，modals=%+v", m.modals)
	}
	next, _ = press(t, m, keyPress(tea.KeyEsc, ""))
	m = next
	if len(m.modals) != 0 || m.sms.active {
		t.Fatal("Esc 应关闭短信面板")
	}
}

func TestAccountHubHistoryAndF6KeepWorking(t *testing.T) {
	store := newHubStore("1001", savedAccount("1001", "甲用户", "", true))
	m := accountHubModel(t, 120, 40, newAccountFakeAPI(), store, &fakeSwitcher{store: store})

	next, _ := press(t, m, keyPress('h', "h"))
	m = next
	if !m.historyOpen {
		t.Fatal("多账号列表下 h 仍应打开本地播放历史")
	}
	next, _ = press(t, m, keyPress(tea.KeyEsc, ""))
	m = next
	if m.historyOpen {
		t.Fatal("Esc 应从播放历史返回账号页")
	}

	// F6 打开短信面板时应停掉正在进行的扫码轮询，避免双登录通道。
	next, cmd := press(t, m, keyPress(tea.KeyF5, ""))
	m = execCmd(t, next, cmd)
	if !m.qr.active {
		t.Fatal("F5 应开始扫码")
	}
	next, cmd = press(t, m, keyPress(tea.KeyF6, ""))
	m = execCmd(t, next, cmd)
	if m.qr.active {
		t.Fatal("打开短信登录后不应继续扫码轮询")
	}
	if len(m.modals) != 1 || m.modals[0].Kind != ModalSMS {
		t.Fatalf("F6 应打开短信面板，modals=%+v", m.modals)
	}
}
