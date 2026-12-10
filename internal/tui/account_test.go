package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
)

func accountPage(t *testing.T, w, h int, api *waveAPI) Model {
	t.Helper()
	m := newSizedAPI(t, w, h, api)
	if cmd := m.Init(); cmd != nil {
		m = execCmd(t, m, cmd)
	}
	next, cmd := press(t, m, keyPress('8', "8"))
	m = next
	return execCmd(t, m, cmd)
}

func startQR(t *testing.T, m Model) Model {
	t.Helper()
	next, cmd := press(t, m, keyPress(tea.KeyF5, ""))
	m = next
	if cmd == nil {
		t.Fatal("F5 应发起扫码")
	}
	return execCmd(t, m, cmd)
}

// pollOnce 手动推进一次扫码轮询，返回模型与轮询结果之后要执行的命令
// （成功时为刷新批，等待/已扫码时为下一 tick）。测试按需决定是否执行它。
func pollOnce(t *testing.T, m Model) (Model, tea.Cmd) {
	t.Helper()
	if m.qrGen == 0 {
		t.Fatal("未开始扫码")
	}
	next, tickCmd := m.Update(qrPollTickMsg{gen: m.qrGen})
	m = next.(Model)
	if tickCmd == nil {
		return m, nil
	}
	next, follow := m.Update(tickCmd())
	return next.(Model), follow
}

func TestAccountLoggedOutShowsQRGuide(t *testing.T) {
	api := newWaveAPI(1, 1)
	api.setLogin(false)
	m := accountPage(t, 120, 40, api)
	frame := plainContent(m.View())
	for _, want := range []string{"○ 未登录", "F5 扫码登录", "F6 短信登录", "登录后可加载每日推荐"} {
		if !strings.Contains(frame, want) {
			t.Errorf("未登录账号页缺少 %q\n%s", want, frame)
		}
	}
}

func TestQRStateMachine(t *testing.T) {
	api := newWaveAPI(1, 1)
	api.setLogin(false)
	api.setQRStates(
		kugou.LoginState{Status: kugou.LoginWaiting},
		kugou.LoginState{Status: kugou.LoginScanned},
		kugou.LoginState{Status: kugou.LoginOK, Nickname: "测试用户", UserID: "90001"},
	)
	m := accountPage(t, 120, 40, api)
	m = startQR(t, m)

	if !m.qr.active || m.qr.loading {
		t.Fatalf("扫码应激活且二维码已生成，active=%v loading=%v", m.qr.active, m.qr.loading)
	}
	frame := plainContent(m.View())
	for _, want := range []string{"等待扫码", "备用码：fake-qr-key", "█"} {
		if !strings.Contains(frame, want) {
			t.Errorf("二维码区缺少 %q\n%s", want, frame)
		}
	}

	m, _ = pollOnce(t, m)
	if m.qr.status != kugou.LoginWaiting {
		t.Fatalf("首次轮询状态 = %q, want waiting", m.qr.status)
	}
	m, _ = pollOnce(t, m)
	if m.qr.status != kugou.LoginScanned {
		t.Fatalf("轮询后状态 = %q, want scanned", m.qr.status)
	}
	if !strings.Contains(plainContent(m.View()), "已扫码，等待手机确认") {
		t.Fatalf("已扫码文案缺失\n%s", plainContent(m.View()))
	}

	m, follow := pollOnce(t, m)
	m = execCmd(t, m, follow) // 登录成功后的资料/推荐/歌单刷新批
	if m.auth != authLoggedIn {
		t.Fatalf("登录成功后 auth = %v, want loggedIn", m.auth)
	}
	if m.qr.active {
		t.Fatal("登录成功后应停止扫码轮询")
	}
	frame = plainContent(m.View())
	for _, want := range []string{"● 已登录", "测试用户", "90001", "概念版 VIP"} {
		if !strings.Contains(frame, want) {
			t.Errorf("登录后账号页缺少 %q\n%s", want, frame)
		}
	}
}

func TestQRExpiredCanRefreshInPlace(t *testing.T) {
	api := newWaveAPI(1, 1)
	api.setLogin(false)
	api.setQRStates(kugou.LoginState{Status: kugou.LoginExpired})
	m := accountPage(t, 120, 40, api)
	m = startQR(t, m)
	oldKey := m.qr.challenge.Key
	m, _ = pollOnce(t, m)
	if m.qr.status != kugou.LoginExpired {
		t.Fatalf("状态 = %q, want expired", m.qr.status)
	}
	if !strings.Contains(plainContent(m.View()), "二维码已过期") {
		t.Fatalf("过期文案缺失\n%s", plainContent(m.View()))
	}
	if !strings.Contains(plainContent(m.View()), "按 r 刷新") {
		t.Fatalf("过期缺少刷新提示\n%s", plainContent(m.View()))
	}

	next, cmd := press(t, m, keyPress('r', "r"))
	m = next
	if cmd == nil {
		t.Fatal("r 应原地刷新二维码")
	}
	m = execCmd(t, m, cmd)
	if !m.qr.active || m.qr.challenge.Key == oldKey {
		t.Fatalf("刷新后应换新二维码，active=%v key=%q", m.qr.active, m.qr.challenge.Key)
	}
	if m.Page() != PageAccount {
		t.Fatalf("刷新不应离开账号页，page=%v", m.Page())
	}
}

func TestQRCancelledOnPageSwitchAndNoRepeatPoll(t *testing.T) {
	api := newWaveAPI(1, 1)
	api.setLogin(false)
	m := accountPage(t, 120, 40, api)
	m = startQR(t, m)
	gen := m.qrGen

	m, cmd := press(t, m, keyPress('1', "1"))
	if cmd != nil {
		t.Fatalf("切页不应顺带发起扫码轮询")
	}
	if m.qr.active {
		t.Fatal("切页后应停止扫码")
	}
	next, pollCmd := m.Update(qrPollTickMsg{gen: gen})
	m = next.(Model)
	if pollCmd != nil {
		t.Fatal("旧代次的轮询 tick 应被丢弃")
	}
}

func TestQRTooSmallTerminalGuardsInsteadOfClipping(t *testing.T) {
	api := newWaveAPI(1, 1)
	api.setLogin(false)
	m := accountPage(t, 80, 24, api)
	m = startQR(t, m)
	frame := plainContent(m.View())
	if !strings.Contains(frame, "二维码需") || !strings.Contains(frame, "当前内容区") {
		t.Fatalf("80×24 应提示二维码行数不足而不是截断显示\n%s", frame)
	}
	if !strings.Contains(frame, "按 e 导出 PNG") {
		t.Fatalf("高度不足时应给出导出 PNG 出路\n%s", frame)
	}
	if strings.Contains(frame, "█▀▀▀▀▀█") {
		t.Fatalf("高度不足时不应显示被裁切的二维码\n%s", frame)
	}
}

func TestQRExportAndLinkKeys(t *testing.T) {
	api := newWaveAPI(1, 1)
	api.setLogin(false)
	m := accountPage(t, 120, 40, api)
	m = startQR(t, m)
	m.qrExportDir = t.TempDir()

	next, cmd := press(t, m, keyPress('u', "u"))
	m = next
	if cmd != nil {
		t.Fatal("u 显示链接不应返回命令")
	}
	if !strings.Contains(m.status, "登录链接") || !strings.Contains(m.status, m.qr.challenge.URL) {
		t.Fatalf("u 状态 = %q，应包含完整登录链接", m.status)
	}

	next, cmd = press(t, m, keyPress('e', "e"))
	m = next
	if cmd == nil {
		t.Fatal("e 应导出二维码 PNG")
	}
	m = execCmd(t, m, cmd)
	if !strings.Contains(m.status, "已导出二维码") || !strings.Contains(m.status, m.qrExportDir) {
		t.Fatalf("导出后状态 = %q", m.status)
	}
	if _, err := os.Stat(filepath.Join(m.qrExportDir, qrExportName)); err != nil {
		t.Fatalf("导出文件不存在: %v", err)
	}
	if strings.Contains(m.status, m.qr.challenge.Key) {
		t.Fatalf("状态栏不应显示 key: %q", m.status)
	}
}

func TestQRCancelWithEsc(t *testing.T) {
	api := newWaveAPI(1, 1)
	api.setLogin(false)
	m := accountPage(t, 120, 40, api)
	m = startQR(t, m)
	next, cmd := press(t, m, keyPress(tea.KeyEsc, ""))
	m = next
	if cmd != nil {
		t.Fatal("Esc 取消扫码不应返回命令")
	}
	if m.qr.active {
		t.Fatal("Esc 后扫码应停止")
	}
	if len(m.modals) != 0 {
		t.Fatal("Esc 在扫码中应取消轮询，而不是弹退出确认")
	}
}

func TestLogoutConfirmClearsLoggedInData(t *testing.T) {
	api := newWaveAPI(2, 2)
	m := accountPage(t, 120, 40, api)
	if m.auth != authLoggedIn {
		t.Fatalf("初始 auth = %v, want loggedIn", m.auth)
	}
	next, _ := press(t, m, keyPress(tea.KeyF9, ""))
	m = next
	if len(m.modals) != 1 || m.modals[0].Kind != ModalLogout {
		t.Fatalf("F9 应打开退出确认，modals=%d", len(m.modals))
	}
	frame := plainContent(m.View())
	for _, want := range []string{"退出登录将清空", "清空登录态", "取消", "退出登录"} {
		if !strings.Contains(frame, want) {
			t.Errorf("退出确认缺少 %q\n%s", want, frame)
		}
	}

	// 默认焦点在取消，Enter 不退出。
	m, _ = press(t, m, keyPress(tea.KeyEnter, ""))
	if len(m.modals) != 0 || api.logoutCount() != 0 {
		t.Fatalf("默认焦点取消：modals=%d logout=%d", len(m.modals), api.logoutCount())
	}

	m, _ = press(t, m, keyPress(tea.KeyF9, ""))
	m, _ = press(t, m, keyPress(tea.KeyTab, ""))
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = execCmd(t, next, cmd)

	if api.logoutCount() != 1 {
		t.Fatalf("退出登录调用 = %d, want 1", api.logoutCount())
	}
	if m.auth != authLoggedOut {
		t.Fatalf("退出后 auth = %v, want loggedOut", m.auth)
	}
	if len(m.daily.songs) != 0 || len(m.playlists) != 0 {
		t.Fatalf("退出后仅登录可见数据未清空：daily=%d playlists=%d",
			len(m.daily.songs), len(m.playlists))
	}
	if m.profile.user.UserID != "" {
		t.Fatalf("退出后资料未清空：%+v", m.profile.user)
	}
	frame = plainContent(m.View())
	if !strings.Contains(frame, "○ 未登录") || !strings.Contains(frame, "F5 扫码登录") {
		t.Fatalf("退出后应回未登录态\n%s", frame)
	}
}

func TestAccountSnapshots(t *testing.T) {
	api := newWaveAPI(2, 2)
	api.setLogin(false)
	qr := accountPage(t, 120, 40, api)
	qr = startQR(t, qr)
	assertFullFrame(t, qr, 120, 40)
	goldenView(t, "account-qr-120x40", qr)

	api2 := newWaveAPI(2, 2)
	logged := accountPage(t, 60, 24, api2)
	assertFullFrame(t, logged, 60, 24)
	goldenView(t, "account-loggedin-60x24", logged)
}
