package main

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/config"
	"github.com/rinnki-L/kgo-tui/internal/kugou"
	"github.com/rinnki-L/kgo-tui/internal/tui"
)

// TestAccountSwitcherLoadsTargetSession 验证切换账号真的会读目标账号会话：
// 存储激活指针、数据层内存会话与旧 session.json 镜像都指向新账号。
func TestAccountSwitcherLoadsTargetSession(t *testing.T) {
	paths := testPaths(t)
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	store := paths.AccountStore()
	first := config.Session{Token: "tok-1", UserID: "1001", Nickname: "甲用户"}
	second := config.Session{Token: "tok-2", UserID: "1002", Nickname: "乙用户"}
	if err := store.Save(first); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(second); err != nil {
		t.Fatal(err)
	}

	app := assemble(paths, config.DefaultSettings(), testDeps(&testLogger{}))
	defer app.Close()
	if app.AccountSwitcher == nil {
		t.Fatal("装配未创建账号切换器")
	}
	api, ok := app.API.(*accountAPI)
	if !ok {
		t.Fatalf("API 类型 = %T", app.API)
	}
	if sess, ok := api.account().Session(); !ok || sess.UserID != "1002" {
		t.Fatalf("启动应加载激活账号 1002: %+v ok=%v", sess, ok)
	}

	if err := app.AccountSwitcher.Switch("1001"); err != nil {
		t.Fatalf("切换账号失败: %v", err)
	}
	if sess, ok := api.account().Session(); !ok || sess.UserID != "1001" || sess.Token != "tok-1" {
		t.Fatalf("切换后数据层会话 = %+v ok=%v", sess, ok)
	}
	active, ok, err := store.Active()
	if err != nil || !ok || active.UserID != "1001" {
		t.Fatalf("存储激活账号 = %+v ok=%v err=%v", active, ok, err)
	}
	legacy, ok, err := config.LoadSession(paths.SessionFile)
	if err != nil || !ok || legacy.UserID != "1001" {
		t.Fatalf("旧会话镜像 = %+v ok=%v err=%v", legacy, ok, err)
	}

	// 切换到不存在的账号失败，且不得改动当前数据层。
	if err := app.AccountSwitcher.Switch("9999"); err == nil {
		t.Fatal("切换不存在的账号应失败")
	}
	if sess, ok := api.account().Session(); !ok || sess.UserID != "1001" {
		t.Fatalf("失败后数据层会话被改动: %+v ok=%v", sess, ok)
	}
}

// TestTUIOptionsInjectsSMSAndAccounts 验证 tuiOptions 把账号存储与短信能力
// 注入了运行中的 TUI：F6 能打开真实短信面板，而不是“暂未开放”。
func TestTUIOptionsInjectsSMSAndAccounts(t *testing.T) {
	paths := testPaths(t)
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	store := paths.AccountStore()
	if err := store.Save(config.Session{Token: "tok", UserID: "1001", Nickname: "甲用户"}); err != nil {
		t.Fatal(err)
	}
	app := assemble(paths, config.DefaultSettings(), testDeps(&testLogger{}))
	defer app.Close()

	m := tui.New(app.Playback, tuiOptions(app)...)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	next, cmd := next.(tui.Model).Update(tea.KeyPressMsg{Code: tea.KeyF6})
	frame := next.(tui.Model).View().Content
	if cmd == nil {
		t.Fatal("F6 之后应触发账号列表加载命令")
	}
	if !strings.Contains(frame, "短信登录") || !strings.Contains(frame, "手机号（11 位数字）") {
		t.Fatalf("F6 未打开短信面板\n%s", frame)
	}
}

// TestAccountPersistRebindsToNewUserSession 覆盖扫码/短信登录到不同账号后，
// Account 不能继续把新 token 写进上一个账号的会话文件。
func TestAccountPersistRebindsToNewUserSession(t *testing.T) {
	paths := testPaths(t)
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	store := paths.AccountStore()
	first := config.Session{Token: "tok-1", UserID: "1001", Nickname: "甲用户"}
	if err := store.Save(first); err != nil {
		t.Fatal(err)
	}
	acct, err := kugou.NewAccount(kugou.DefaultConfig(), paths.SessionFile)
	if err != nil {
		t.Fatal(err)
	}
	api := newAccountAPI(acct, store, paths.AccountsDir)

	// 模拟扫码/短信登录拿到另一个账号的 token。
	acct.Client().SetSession("tok-2", "1002")
	api.persistAccount()

	active, ok, err := store.Active()
	if err != nil || !ok || active.UserID != "1002" {
		t.Fatalf("账号列表激活 = %+v ok=%v err=%v", active, ok, err)
	}
	if _, ok, err := store.LoadAccountSession("1002"); err != nil || !ok {
		t.Fatalf("新账号会话未落盘: ok=%v err=%v", ok, err)
	}
	if sess, ok := api.account().Session(); !ok || sess.UserID != "1002" {
		t.Fatalf("数据层未重绑到新账号: %+v ok=%v", sess, ok)
	}
	sw := newAccountSwitcher(api, store, paths.AccountsDir, acct.Client().Config())
	if err := sw.Switch("1002"); err != nil {
		t.Fatalf("重绑后切换新账号失败: %v", err)
	}
}
