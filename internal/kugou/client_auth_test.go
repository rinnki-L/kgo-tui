package kugou

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rinnki-L/kgo-tui/internal/config"
)

func redirectLogin(t *testing.T, serverURL string) {
	t.Helper()
	oldUser, oldRefresh := loginUserBaseURL, loginRefreshBaseURL
	loginUserBaseURL = serverURL
	loginRefreshBaseURL = serverURL
	t.Cleanup(func() {
		loginUserBaseURL = oldUser
		loginRefreshBaseURL = oldRefresh
	})
}

func TestLoginQrKey(t *testing.T) {
	var got *http.Request
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		_, _ = io.WriteString(w, `{"status":1,"data":{"qrcode":"QR-KEY-1"}}`)
	}))
	defer server.Close()
	redirectLogin(t, server.URL)

	c := testClient(t, server.URL)
	ch, err := c.LoginQR(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if ch.Key != "QR-KEY-1" || !strings.Contains(ch.URL, "?appid=3116&qrcode=QR-KEY-1") {
		t.Fatalf("二维码 = %+v", ch)
	}
	if ch.ExpiresAt.IsZero() {
		t.Fatal("ExpiresAt 不应为零值")
	}
	q := got.URL.Query()
	want := map[string]string{
		"appid":      "1001",
		"type":       "1",
		"plat":       "4",
		"srcappid":   "2919",
		"qrcode_txt": qrLoginPage + "?appid=3116&",
	}
	for k, v := range want {
		if q.Get(k) != v {
			t.Errorf("参数 %s = %q，期望 %q", k, q.Get(k), v)
		}
	}
	if got.URL.Path != "/v2/qrcode" {
		t.Errorf("路径 = %q", got.URL.Path)
	}
	if q.Get("signature") == "" {
		t.Error("二维码 key 请求应带 web 签名")
	}
}

func TestLoginQrPollStatus(t *testing.T) {
	cases := []struct {
		code   int
		token  string
		userid string
		want   LoginStatus
	}{
		{0, "", "", LoginExpired},
		{1, "", "", LoginWaiting},
		{2, "", "", LoginScanned},
		{4, "TOKEN-1", "42", LoginOK},
	}
	for _, tc := range cases {
		t.Run(string(tc.want), func(t *testing.T) {
			var got *http.Request
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = r.Clone(context.Background())
				data := map[string]any{"status": tc.code}
				if tc.token != "" {
					data["token"] = tc.token
				}
				if tc.userid != "" {
					data["userid"] = tc.userid
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"status": 1, "data": data})
			}))
			defer server.Close()
			redirectLogin(t, server.URL)

			c := testClient(t, server.URL)
			state, err := c.LoginQRPoll(context.Background(), "QR-KEY-1")
			if err != nil {
				t.Fatal(err)
			}
			if state.Status != tc.want {
				t.Fatalf("状态 = %q，期望 %q", state.Status, tc.want)
			}

			q := got.URL.Query()
			if got.URL.Path != "/v2/get_userinfo_qrcode" {
				t.Errorf("路径 = %q", got.URL.Path)
			}
			for k, want := range map[string]string{
				"plat": "4", "appid": "3116", "srcappid": "2919",
				"qrcode": "QR-KEY-1", "dev": testDevice().DEV,
			} {
				if q.Get(k) != want {
					t.Errorf("参数 %s = %q，期望 %q", k, q.Get(k), want)
				}
			}
			if tc.want == LoginOK {
				cookie := c.Cookie()
				if cookie.Token != tc.token || cookie.UserID != tc.userid {
					t.Fatalf("登录成功后内存会话 = %+v", cookie)
				}
			}
		})
	}
}

func TestLoginQrPollUnknownStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"status":1,"data":{"status":3}}`)
	}))
	defer server.Close()
	redirectLogin(t, server.URL)
	c := testClient(t, server.URL)
	if _, err := c.LoginQRPoll(context.Background(), "k"); err == nil {
		t.Fatal("未知状态应返回错误")
	}
}

func TestLoginByToken(t *testing.T) {
	var gotBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v5/login_by_token" {
			t.Errorf("路径 = %q", r.URL.Path)
		}
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &gotBody); err != nil {
			t.Errorf("解析请求体: %v", err)
		}
		_, _ = io.WriteString(w, `{"status":1,"data":{"token":"NEW-TOKEN","userid":99,"vip_type":6,"vip_token":"vip-x","t1":"T1-NEW"}}`)
	}))
	defer server.Close()
	redirectLogin(t, server.URL)

	cfg := DefaultConfig()
	cfg.BaseURL = server.URL
	cfg.SignSalt = "testsalt"
	cfg.WebSalt = "websalt"
	cfg.Device = testDevice()
	cfg.Token = "OLD-TOKEN"
	cfg.UserID = "42"
	cfg.Now = func() time.Time { return time.Unix(1700000000, 0) }
	cfg.RetryBackoff = time.Millisecond
	c, err := NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}

	info, err := c.RefreshSession(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if info.Token != "NEW-TOKEN" || info.UserID != "99" || info.VIPType != "6" || info.T1 != "T1-NEW" {
		t.Fatalf("刷新结果 = %+v", info)
	}
	if cookie := c.Cookie(); cookie.Token != "NEW-TOKEN" || cookie.UserID != "99" {
		t.Fatalf("内存会话 = %+v", cookie)
	}

	// p3 必须能用概念版 lite key/iv 解出 {"clienttime":...,"token":"OLD-TOKEN"}。
	p3, _ := gotBody["p3"].(string)
	plain, err := aesDecryptHex(p3, liteLoginKey, liteLoginIV)
	if err != nil {
		t.Fatalf("解密 p3: %v", err)
	}
	if !strings.Contains(string(plain), `"token":"OLD-TOKEN"`) || !strings.Contains(string(plain), `"clienttime":1700000000`) {
		t.Fatalf("p3 明文 = %s", plain)
	}
	for _, key := range []string{"pk", "t1", "t2", "t3", "params", "dfid", "dev"} {
		if s, _ := gotBody[key].(string); s == "" {
			t.Errorf("请求体缺少 %s", key)
		}
	}
	if ms, _ := gotBody["clienttime_ms"].(float64); ms != 1700000000000 {
		t.Errorf("clienttime_ms = %v", gotBody["clienttime_ms"])
	}
	pk, _ := gotBody["pk"].(string)
	if len(pk) != 256 {
		t.Errorf("pk 长度 = %d，期望 256", len(pk))
	}
	if gotBody["plat"].(float64) != 1 {
		t.Errorf("plat = %v", gotBody["plat"])
	}
	if gotBody["dfid"] != testDevice().DFID || gotBody["dev"] != testDevice().DEV {
		t.Errorf("设备字段 = dfid %v dev %v", gotBody["dfid"], gotBody["dev"])
	}
}

func TestRefreshSessionInvalidLoginClearsMemory(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, `{"status":0,"error_code":20017,"msg":"token失效"}`)
	}))
	defer server.Close()
	redirectLogin(t, server.URL)

	c := testClient(t, server.URL)
	c.SetSession("OLD", "42")
	_, err := c.RefreshSession(context.Background())
	if !errors.Is(err, ErrNotLoggedIn) {
		t.Fatalf("错误 = %v，期望 ErrNotLoggedIn", err)
	}
	if c.Cookie().Token != "" {
		t.Fatal("20017 后应清空内存 token")
	}
}

func TestAccountQrLoginPersistsSession(t *testing.T) {
	var refreshCalls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/get_userinfo_qrcode":
			_, _ = io.WriteString(w, `{"status":1,"data":{"status":4,"token":"TOK-9","userid":777,"nickname":"小明"}}`)
		case "/v5/login_by_token":
			refreshCalls++
			_, _ = io.WriteString(w, `{"status":1,"data":{"token":"TOK-9","userid":777,"t1":"T1-9"}}`)
		case "/v3/get_my_info":
			_, _ = io.WriteString(w, `{"status":1,"data":{"nickname":"小明","pic":"https://img/x.jpg","vip_type":"6"}}`)
		default:
			t.Errorf("意外路径 %q", r.URL.Path)
			_, _ = io.WriteString(w, `{"status":1,"data":{}}`)
		}
	}))
	defer server.Close()
	redirectLogin(t, server.URL)

	dir := t.TempDir()
	sessionPath := filepath.Join(dir, "session.json")
	cfg := DefaultConfig()
	cfg.BaseURL = server.URL
	cfg.SignSalt = "testsalt"
	cfg.WebSalt = "websalt"
	cfg.Device = testDevice()
	cfg.Now = func() time.Time { return time.Unix(1700000000, 0) }
	cfg.RetryBackoff = time.Millisecond
	a, err := NewAccount(cfg, sessionPath)
	if err != nil {
		t.Fatal(err)
	}

	state, err := a.LoginQRPoll(context.Background(), "k")
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != LoginOK || state.Nickname != "小明" || state.UserID != "777" {
		t.Fatalf("登录状态 = %+v", state)
	}
	if refreshCalls != 1 {
		t.Fatalf("扫码成功应刷新一次会话，实际 %d 次", refreshCalls)
	}
	if a.t1 != "T1-9" {
		t.Fatalf("刷新后的 t1 = %q，want T1-9", a.t1)
	}

	sess, ok, err := config.LoadSession(sessionPath)
	if err != nil || !ok {
		t.Fatalf("读取会话: ok=%v err=%v", ok, err)
	}
	if sess.Token != "TOK-9" || sess.UserID != "777" || sess.Nickname != "小明" {
		t.Fatalf("会话内容 = %+v", sess)
	}
	info, err := os.Stat(sessionPath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("会话权限 = %o，期望 600", perm)
	}
}

// TestAccountQrLoginRefreshFailureStillLogsIn 保证 login_by_token 失败时
// 扫码 token 仍会落盘，不把可用的登录态丢掉。
func TestAccountQrLoginRefreshFailureStillLogsIn(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/get_userinfo_qrcode":
			_, _ = io.WriteString(w, `{"status":1,"data":{"status":4,"token":"TOK-9","userid":777,"nickname":"小明"}}`)
		case "/v5/login_by_token":
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `{"status":0,"error_code":20017}`)
		default:
			t.Errorf("意外路径 %q", r.URL.Path)
		}
	}))
	defer server.Close()
	redirectLogin(t, server.URL)

	sessionPath := filepath.Join(t.TempDir(), "session.json")
	cfg := DefaultConfig()
	cfg.BaseURL = server.URL
	cfg.SignSalt = "testsalt"
	cfg.WebSalt = "websalt"
	cfg.Device = testDevice()
	cfg.Now = func() time.Time { return time.Unix(1700000000, 0) }
	cfg.RetryBackoff = time.Millisecond
	a, err := NewAccount(cfg, sessionPath)
	if err != nil {
		t.Fatal(err)
	}
	state, err := a.LoginQRPoll(context.Background(), "k")
	if err != nil {
		t.Fatalf("刷新失败不应阻断扫码登录: %v", err)
	}
	if state.Status != LoginOK || state.Nickname != "小明" {
		t.Fatalf("登录状态 = %+v", state)
	}
	sess, ok, _ := config.LoadSession(sessionPath)
	if !ok || sess.Token != "TOK-9" {
		t.Fatalf("扫码 token 未落盘：%+v ok=%v", sess, ok)
	}
	if a.Client().Cookie().Token != "TOK-9" {
		t.Fatal("登录成功后内存会话应保留扫码 token")
	}
}

func TestAccountLogoutCancelsInFlightAndClearsSession(t *testing.T) {
	entered := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-entered:
		default:
			close(entered)
		}
		<-r.Context().Done()
	}))
	defer server.Close()
	redirectLogin(t, server.URL)

	dir := t.TempDir()
	sessionPath := filepath.Join(dir, "session.json")
	if err := config.SaveSession(sessionPath, config.Session{Token: "OLD", UserID: "1"}); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultConfig()
	cfg.BaseURL = server.URL
	cfg.WebSalt = "websalt"
	cfg.Device = testDevice()
	cfg.RetryBackoff = time.Millisecond
	a, err := NewAccount(cfg, sessionPath)
	if err != nil {
		t.Fatal(err)
	}
	if a.Client().Cookie().Token != "OLD" {
		t.Fatal("构造时应恢复会话 token")
	}

	errCh := make(chan error, 1)
	go func() {
		_, err := a.LoginQRPoll(context.Background(), "k")
		errCh <- err
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("请求未到达测试服务器")
	}
	if err := a.Logout(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("在途轮询错误 = %v，期望 context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Logout 未取消在途请求")
	}
	if _, ok, _ := config.LoadSession(sessionPath); ok {
		t.Fatal("退出后会话文件仍存在")
	}
	if a.Client().Cookie().Token != "" {
		t.Fatal("退出后内存 token 未清空")
	}
}

func TestAccountWithoutTokenIsLoggedOut(t *testing.T) {
	cfg := DefaultConfig()
	cfg.BaseURL = "https://gateway.invalid"
	cfg.Device = testDevice()
	a, err := NewAccount(cfg, filepath.Join(t.TempDir(), "missing.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := a.Session(); ok {
		t.Fatal("无 token 时不应有会话")
	}
	if _, err := a.Profile(context.Background()); !errors.Is(err, ErrNotLoggedIn) {
		t.Fatalf("未登录错误 = %v", err)
	}
}

func TestAccountProfileRefreshesWhenDataEmpty(t *testing.T) {
	var (
		mu        sync.Mutex
		profiles  int
		refreshed bool
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v3/get_my_info":
			mu.Lock()
			profiles++
			n := profiles
			mu.Unlock()
			if n == 1 {
				_, _ = io.WriteString(w, `{"status":1,"error_code":0,"data":null}`)
				return
			}
			_, _ = io.WriteString(w, `{"status":1,"data":{"nickname":"新昵称","pic":"p","user_type":13}}`)
		case "/v5/login_by_token":
			mu.Lock()
			refreshed = true
			mu.Unlock()
			_, _ = io.WriteString(w, `{"status":1,"data":{"token":"NEW","userid":42,"t1":"T1"}}`)
		default:
			t.Errorf("意外路径 %q", r.URL.Path)
		}
	}))
	defer server.Close()
	redirectLogin(t, server.URL)

	sessionPath := filepath.Join(t.TempDir(), "session.json")
	if err := config.SaveSession(sessionPath, config.Session{Token: "OLD", UserID: "42"}); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultConfig()
	cfg.BaseURL = server.URL
	cfg.SignSalt = "testsalt"
	cfg.Device = testDevice()
	cfg.Now = func() time.Time { return time.Unix(1700000000, 0) }
	cfg.RetryBackoff = time.Millisecond
	a, err := NewAccount(cfg, sessionPath)
	if err != nil {
		t.Fatal(err)
	}

	user, err := a.Profile(context.Background())
	if err != nil {
		t.Fatalf("空资料应刷新后重试: %v", err)
	}
	if !refreshed {
		t.Fatal("空资料未触发 login_by_token 刷新")
	}
	if user.Nickname != "新昵称" || user.UserID != "42" || user.VIPType != "VIP" {
		t.Fatalf("资料 = %+v", user)
	}
}

func TestAccountProfileRefreshesThenRetries(t *testing.T) {
	var (
		mu        sync.Mutex
		profiles  int
		refreshed bool
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v3/get_my_info":
			mu.Lock()
			profiles++
			n := profiles
			mu.Unlock()
			if n == 1 {
				w.WriteHeader(http.StatusBadGateway)
				_, _ = io.WriteString(w, `{"status":0,"error_code":20017,"msg":"token失效"}`)
				return
			}
			_, _ = io.WriteString(w, `{"status":1,"data":{"nickname":"新昵称","pic":"p","userid":42}}`)
		case "/v5/login_by_token":
			mu.Lock()
			refreshed = true
			mu.Unlock()
			_, _ = io.WriteString(w, `{"status":1,"data":{"token":"NEW","userid":42}}`)
		default:
			t.Errorf("意外路径 %q", r.URL.Path)
		}
	}))
	defer server.Close()
	redirectLogin(t, server.URL)

	dir := t.TempDir()
	sessionPath := filepath.Join(dir, "session.json")
	if err := config.SaveSession(sessionPath, config.Session{Token: "OLD", UserID: "42"}); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultConfig()
	cfg.BaseURL = server.URL
	cfg.SignSalt = "testsalt"
	cfg.Device = testDevice()
	cfg.Now = func() time.Time { return time.Unix(1700000000, 0) }
	cfg.RetryBackoff = time.Millisecond
	a, err := NewAccount(cfg, sessionPath)
	if err != nil {
		t.Fatal(err)
	}

	user, err := a.Profile(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !refreshed {
		t.Fatal("未触发 login_by_token 刷新")
	}
	if user.Nickname != "新昵称" {
		t.Fatalf("资料 = %+v", user)
	}
	sess, ok, _ := config.LoadSession(sessionPath)
	if !ok || sess.Token != "NEW" {
		t.Fatalf("刷新后会话 = %+v ok=%v", sess, ok)
	}
}
