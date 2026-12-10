package kugou

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rinnki-L/kgo-tui/internal/config"
)

func redirectSMS(t *testing.T, serverURL string) {
	t.Helper()
	oldSend, oldVerify := smsSendBaseURL, smsVerifyBaseURL
	smsSendBaseURL, smsVerifyBaseURL = serverURL, serverURL
	t.Cleanup(func() {
		smsSendBaseURL, smsVerifyBaseURL = oldSend, oldVerify
	})
}

// smsTestClient 使用固定的 16 字节随机源，使 AES 临时 key 可预测，
// 便于测试端解密请求参数并重新加密响应。
func smsTestClient(t *testing.T, baseURL string) *Client {
	t.Helper()
	cfg := DefaultConfig()
	cfg.BaseURL = baseURL
	cfg.SignSalt = "testsalt"
	cfg.WebSalt = "websalt"
	cfg.Device = testDevice()
	cfg.Now = func() time.Time { return time.Unix(1700000000, 0) }
	cfg.RetryBackoff = time.Millisecond
	cfg.Rand = bytes.NewReader(make([]byte, 16))
	c, err := NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func smsTempKey() string { return strings.Repeat("0", 16) }

func TestMaskPhone(t *testing.T) {
	cases := map[string]string{
		"13812345678":     "13*****8",
		"+86 13812345678": "13*****8",
		"138-1234-5678":   "13*****8",
		"":                "",
		"123":             "1*3",
	}
	for in, want := range cases {
		if got := MaskPhone(in); got != want {
			t.Errorf("MaskPhone(%q) = %q，期望 %q", in, got, want)
		}
	}
}

func TestNormalizePhone(t *testing.T) {
	for in, want := range map[string]string{
		"13812345678":       "13812345678",
		"+8613812345678":    "13812345678",
		"+86 138-1234-5678": "13812345678",
	} {
		got, err := NormalizePhone(in)
		if err != nil || got != want {
			t.Errorf("NormalizePhone(%q) = %q, %v；期望 %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "1381234", "1381234567a", "8613812345678"} {
		if _, err := NormalizePhone(in); !errors.Is(err, ErrInvalidPhone) {
			t.Errorf("NormalizePhone(%q) 错误 = %v，期望 ErrInvalidPhone", in, err)
		}
	}
}

func TestSendSMSCodeRequest(t *testing.T) {
	var gotBody map[string]any
	var gotQuery string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		if r.URL.Path != "/v7/send_mobile_code" {
			t.Errorf("路径 = %q", r.URL.Path)
		}
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &gotBody); err != nil {
			t.Errorf("解析请求体: %v", err)
		}
		_, _ = io.WriteString(w, `{"status":1,"data":{}}`)
	}))
	defer server.Close()
	redirectSMS(t, server.URL)

	c := testClient(t, server.URL)
	if err := c.SMSCode(context.Background(), "+86 138-1234-5678"); err != nil {
		t.Fatal(err)
	}
	if gotBody["businessid"] != float64(5) || gotBody["mobile"] != "13812345678" || gotBody["plat"] != float64(3) {
		t.Fatalf("请求体 = %+v", gotBody)
	}
	if !strings.Contains(gotQuery, "signature=") {
		t.Error("发送验证码应带 android 签名")
	}
	if strings.Contains(gotQuery, "token=") {
		t.Error("未登录的发送验证码请求不应带 token")
	}
}

func TestSendSMSCodeClassifiesErrors(t *testing.T) {
	cases := []struct {
		name   string
		status int
		code   int
		want   error
	}{
		{"发送次数过多", 200, 20015, ErrSMSRateLimited},
		{"手机号当天上限", 200, 30799, ErrSMSRateLimited},
		{"网络环境登录过多", 200, 20014, ErrSMSRateLimited},
		{"风控", 200, 20028, ErrSMSRateLimited},
		{"HTTP429", 429, 0, ErrSMSRateLimited},
		{"验证码过期", 200, 20020, ErrSMSCodeExpired},
		{"验证码错误", 200, 20021, ErrSMSCodeInvalid},
		{"验证码失效", 200, 34182, ErrSMSCodeInvalid},
		{"手机号多账号", 200, 34175, ErrPhoneMultiAccount},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				if tc.code == 0 {
					_, _ = io.WriteString(w, `{"status":0,"msg":"too many"}`)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"status": 0, "error_code": tc.code, "msg": "服务端错误",
				})
			}))
			defer server.Close()
			redirectSMS(t, server.URL)

			c := testClient(t, server.URL)
			err := c.SMSCode(context.Background(), "13812345678")
			if !errors.Is(err, tc.want) {
				t.Fatalf("错误 = %v，期望 %v", err, tc.want)
			}
			if strings.Contains(err.Error(), "13812345678") {
				t.Fatalf("错误信息泄漏完整手机号: %v", err)
			}
		})
	}
}

func TestLoginSMSRequestAndSession(t *testing.T) {
	var gotBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v7/login_by_verifycode" {
			t.Errorf("路径 = %q", r.URL.Path)
		}
		if r.Header.Get("support-calm") != "1" {
			t.Errorf("support-calm = %q", r.Header.Get("support-calm"))
		}
		if !strings.Contains(r.Header.Get("User-Agent"), "LOGIN") {
			t.Errorf("User-Agent = %q", r.Header.Get("User-Agent"))
		}
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &gotBody); err != nil {
			t.Errorf("解析请求体: %v", err)
		}

		secu, err := aesEncryptHex([]byte(`{"token":"SMS-TOKEN","userid":777,"vip_type":6,"vip_token":"VIP-TOKEN","t1":"T1-SMS"}`),
			aesLoginKey(smsTempKey()), loginKeyIV(smsTempKey()))
		if err != nil {
			t.Errorf("加密 secu_params: %v", err)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": 1,
			"data":   map[string]any{"secu_params": secu},
		})
	}))
	defer server.Close()
	redirectSMS(t, server.URL)

	var logs bytes.Buffer
	oldLog := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(oldLog) })

	c := smsTestClient(t, server.URL)
	state, err := c.LoginSMS(context.Background(), "+86 138-1234-5678", "123456")
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != LoginOK || state.UserID != "777" {
		t.Fatalf("登录状态 = %+v", state)
	}
	cookie := c.Cookie()
	if cookie.Token != "SMS-TOKEN" || cookie.UserID != "777" {
		t.Fatalf("内存会话 = %+v", cookie)
	}

	ms := int64(1700000000000)
	if gotBody["mobile"] != "13*****8" {
		t.Errorf("mobile 掩码 = %v，期望 13*****8", gotBody["mobile"])
	}
	if gotBody["plat"] != float64(1) || gotBody["support_multi"] != float64(1) {
		t.Errorf("plat/support_multi = %v/%v", gotBody["plat"], gotBody["support_multi"])
	}
	if gotBody["dfid"] != testDevice().DFID || gotBody["dev"] != testDevice().DEV {
		t.Errorf("设备字段 = dfid %v dev %v", gotBody["dfid"], gotBody["dev"])
	}
	if gotBody["gitversion"] != smsGitVersion {
		t.Errorf("gitversion = %v", gotBody["gitversion"])
	}
	if _, ok := gotBody["t3"]; ok {
		t.Error("lite 短信登录不应带 t3")
	}
	if _, ok := gotBody["userid"]; ok {
		t.Error("不指定账号时不应带 userid")
	}
	if gotBody["clienttime_ms"] != float64(ms) {
		t.Errorf("clienttime_ms = %v", gotBody["clienttime_ms"])
	}
	if gotBody["key"] != SignParamsKey("3116", "testsalt", "11440", "1700000000000") {
		t.Errorf("key = %v", gotBody["key"])
	}
	pk, _ := gotBody["pk"].(string)
	if len(pk) != 256 || pk != strings.ToUpper(pk) {
		t.Errorf("pk 长度/大小写 = %d/%v", len(pk), pk)
	}

	params, _ := gotBody["params"].(string)
	plain, err := aesDecryptHex(params, aesLoginKey(smsTempKey()), loginKeyIV(smsTempKey()))
	if err != nil {
		t.Fatalf("解密 params: %v", err)
	}
	var decrypted map[string]string
	if err := json.Unmarshal(plain, &decrypted); err != nil {
		t.Fatalf("解析 params 明文: %v", err)
	}
	if decrypted["mobile"] != "13812345678" || decrypted["code"] != "123456" {
		t.Fatalf("params 明文 = %+v", decrypted)
	}

	t1, _ := gotBody["t1"].(string)
	t1Plain, err := aesDecryptHex(t1, liteT1Key, liteT1IV)
	if err != nil || string(t1Plain) != "|1700000000000" {
		t.Fatalf("t1 明文 = %q, err=%v", t1Plain, err)
	}
	t2, _ := gotBody["t2"].(string)
	t2Plain, err := aesDecryptHex(t2, liteT2Key, liteT2IV)
	if err != nil {
		t.Fatalf("解密 t2: %v", err)
	}
	wantT2 := strings.Join([]string{
		testDevice().GUID, "0f607264fc6318a92b9e13c65db7cd3c", testDevice().MAC, testDevice().DEV, "1700000000000",
	}, "|")
	if string(t2Plain) != wantT2 {
		t.Fatalf("t2 明文 = %q，期望 %q", t2Plain, wantT2)
	}

	if strings.Contains(logs.String(), "SMS-TOKEN") || strings.Contains(logs.String(), "VIP-TOKEN") {
		t.Fatalf("日志泄漏 token: %s", logs.String())
	}
}

func TestLoginSMSWithUserID(t *testing.T) {
	var gotBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		_, _ = io.WriteString(w, `{"status":1,"data":{"token":"T","userid":777,"t1":"T1"}}`)
	}))
	defer server.Close()
	redirectSMS(t, server.URL)

	c := smsTestClient(t, server.URL)
	if _, err := c.LoginSMSWithUser(context.Background(), "13812345678", "123456", "777"); err != nil {
		t.Fatal(err)
	}
	if gotBody["userid"] != "777" {
		t.Fatalf("userid = %v，期望 777", gotBody["userid"])
	}
}

func TestLoginSMSMultiAccount(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"status":0,"error_code":34175,"msg":"手机号关联多个账号"}`)
	}))
	defer server.Close()
	redirectSMS(t, server.URL)

	c := smsTestClient(t, server.URL)
	_, err := c.LoginSMS(context.Background(), "13812345678", "123456")
	if !errors.Is(err, ErrPhoneMultiAccount) {
		t.Fatalf("错误 = %v，期望 ErrPhoneMultiAccount", err)
	}
	if c.Cookie().Token != "" {
		t.Fatal("登录失败不应写入内存会话")
	}
}

// TestAccountSMSLoginPersistsSession 使用脱敏 fixture 走一遍 Account 落盘：
// token/userid 写入 0600 文件，t1 只保留在内存，昵称由资料接口补齐。
func TestAccountSMSLoginPersistsSession(t *testing.T) {
	fixture, err := os.ReadFile(filepath.Join("testdata", "sms_login_response.json"))
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v7/login_by_verifycode":
			_, _ = w.Write(fixture)
		case "/v3/get_my_info":
			_, _ = io.WriteString(w, `{"status":1,"data":{"nickname":"短信用户","pic":"https://img/x.jpg","vip_type":"6"}}`)
		default:
			t.Errorf("意外路径 %q", r.URL.Path)
			_, _ = io.WriteString(w, `{"status":1,"data":{}}`)
		}
	}))
	defer server.Close()
	redirectSMS(t, server.URL)

	sessionPath := filepath.Join(t.TempDir(), "session.json")
	cfg := DefaultConfig()
	cfg.BaseURL = server.URL
	cfg.SignSalt = "testsalt"
	cfg.WebSalt = "websalt"
	cfg.Device = testDevice()
	cfg.Now = func() time.Time { return time.Unix(1700000000, 0) }
	cfg.RetryBackoff = time.Millisecond
	cfg.Rand = bytes.NewReader(make([]byte, 16))
	a, err := NewAccount(cfg, sessionPath)
	if err != nil {
		t.Fatal(err)
	}

	var logs bytes.Buffer
	oldLog := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(oldLog) })

	state, err := a.LoginSMS(context.Background(), "+86 138-1234-5678", "123456")
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != LoginOK || state.UserID != "777" || state.Nickname != "短信用户" {
		t.Fatalf("登录状态 = %+v", state)
	}
	if a.t1 != "FIXTURE-T1" {
		t.Fatalf("t1 = %q，期望 FIXTURE-T1", a.t1)
	}

	sess, ok, err := config.LoadSession(sessionPath)
	if err != nil || !ok {
		t.Fatalf("读取会话: ok=%v err=%v", ok, err)
	}
	if sess.Token != "FIXTURE-TOKEN" || sess.UserID != "777" || sess.Nickname != "短信用户" {
		t.Fatalf("会话内容 = %+v", sess)
	}
	info, err := os.Stat(sessionPath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("会话权限 = %o，期望 600", perm)
	}
	if strings.Contains(logs.String(), "FIXTURE-TOKEN") {
		t.Fatalf("日志泄漏 token: %s", logs.String())
	}
}

func TestAccountSMSLoginErrorDoesNotPersist(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"status":0,"error_code":20021,"msg":"验证码错误"}`)
	}))
	defer server.Close()
	redirectSMS(t, server.URL)

	sessionPath := filepath.Join(t.TempDir(), "session.json")
	cfg := DefaultConfig()
	cfg.BaseURL = server.URL
	cfg.SignSalt = "testsalt"
	cfg.WebSalt = "websalt"
	cfg.Device = testDevice()
	cfg.Now = func() time.Time { return time.Unix(1700000000, 0) }
	cfg.RetryBackoff = time.Millisecond
	cfg.Rand = bytes.NewReader(make([]byte, 16))
	a, err := NewAccount(cfg, sessionPath)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := a.LoginSMS(context.Background(), "13812345678", "000000"); !errors.Is(err, ErrSMSCodeInvalid) {
		t.Fatalf("错误 = %v，期望 ErrSMSCodeInvalid", err)
	}
	if a.Client().Cookie().Token != "" {
		t.Fatal("登录失败不应写入内存 token")
	}
	if _, err := os.Stat(sessionPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("登录失败不应创建会话文件: %v", err)
	}
}

func TestAccountsListAndSwitch(t *testing.T) {
	list := Accounts{
		Items: []SavedAccount{
			{UserID: "1", Nickname: "甲", PhoneMasked: "13*****8"},
			{UserID: "2", Nickname: "乙"},
		},
		ActiveUserID: "1",
	}
	active, ok := list.Active()
	if !ok || active.UserID != "1" {
		t.Fatalf("Active = %+v, %v", active, ok)
	}
	switched, ok := list.WithActive("2")
	if !ok || switched.ActiveUserID != "2" || list.ActiveUserID != "1" {
		t.Fatalf("WithActive = %+v, %v；原列表不应被修改", switched, ok)
	}
	if _, ok := list.WithActive("404"); ok {
		t.Fatal("不存在的账号不应切换成功")
	}
}
