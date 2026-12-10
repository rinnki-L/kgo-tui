package kugou

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestProfileMapsUserAndRequest(t *testing.T) {
	var (
		gotQuery map[string]string
		gotBody  map[string]any
		gotRoute string
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRoute = r.Header.Get("x-router")
		gotQuery = map[string]string{"plat": r.URL.Query().Get("plat")}
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &gotBody); err != nil {
			t.Errorf("解析请求体: %v", err)
		}
		_, _ = io.WriteString(w, `{"status":1,"data":{"nickname":"酷狗用户","pic":"https://img/avatar.jpg","userid":42,"vip_type":6}}`)
	}))
	defer server.Close()

	c := testClient(t, server.URL)
	c.SetSession("TOKEN-X", "42")
	user, err := c.Profile(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if user.Nickname != "酷狗用户" || user.AvatarURL != "https://img/avatar.jpg" || user.UserID != "42" || user.VIPType != "超级 VIP" {
		t.Fatalf("用户 = %+v", user)
	}
	if gotRoute != "usercenter.kugou.com" {
		t.Errorf("x-router = %q", gotRoute)
	}
	if gotQuery["plat"] != "1" {
		t.Errorf("plat = %q", gotQuery["plat"])
	}
	if gotBody["userid"].(float64) != 42 || gotBody["visit_time"].(float64) != 1700000000 || gotBody["usertype"].(float64) != 1 {
		t.Errorf("请求体 = %v", gotBody)
	}
	p, _ := gotBody["p"].(string)
	if p != strings.ToUpper(p) || len(p) != 256 {
		t.Errorf("p 应为 256 位大写 hex，得到 %q", p)
	}
	plain, _ := marshalJSONValue(Object{
		{Key: "token", Value: "TOKEN-X"},
		{Key: "clienttime", Value: int64(1700000000)},
	})
	wantP, err := rsaRawEncryptHex(plain, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if p != strings.ToUpper(wantP) {
		t.Error("p 与 RSA({token,clienttime}) 不一致")
	}
}

// TestRSAEncryptHexPadsRight 锁定 p 的补零方向：上游 cryptoRSAEncrypt 从下标 0
// 写入明文、零补在尾部，密文与官方客户端同随机输入下逐字节一致。
func TestRSAEncryptHexPadsRight(t *testing.T) {
	plain, err := marshalJSONValue(Object{
		{Key: "token", Value: "TOKEN-X"},
		{Key: "clienttime", Value: int64(1700000000)},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := rsaRawEncryptHex(plain, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	const want = "8870e6773074572a1c5c85efe3210cd1b3bd88e057e0f95977a6b8183a6c5e74bde9f3e6fa4db45bd0701513fb488320d4278a692acf16ef77a61f8a686c7175de3c9fec518e599f8fa5ba60d013c90d5ca2eb5e4ed84160afc1fe212d4b8ab91c63a9af0d33759230aadf1dab55bb8d815fe3684a4539affb136c6947a33b8a"
	if got != want {
		t.Fatalf("RSA 密文 = %s\nwant %s", got, want)
	}
}

func TestProfileRequiresLogin(t *testing.T) {
	c := testClient(t, "https://gateway.invalid")
	if _, err := c.Profile(context.Background()); !errors.Is(err, ErrNotLoggedIn) {
		t.Fatalf("未登录错误 = %v", err)
	}
}

func TestProfileInvalidLoginClearsSession(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, `{"status":0,"error_code":20018,"msg":"登录失效"}`)
	}))
	defer server.Close()

	c := testClient(t, server.URL)
	c.SetSession("TOKEN-X", "42")
	_, err := c.Profile(context.Background())
	if !errors.Is(err, ErrNotLoggedIn) {
		t.Fatalf("错误 = %v，期望 ErrNotLoggedIn", err)
	}
	if c.Cookie().Token != "" || c.Cookie().UserID != "" {
		t.Fatalf("20018 后内存会话 = %+v", c.Cookie())
	}
}

func TestProfileStringUserIDAndAvatarFallback(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"status":1,"data":{"nickname":"N","user_pic":"https://img/u.jpg","userid":"42","vip_type":"0"}}`)
	}))
	defer server.Close()

	c := testClient(t, server.URL)
	c.SetSession("TOKEN-X", "42")
	user, err := c.Profile(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if user.UserID != "42" || user.AvatarURL != "https://img/u.jpg" || user.VIPType != "未开通" {
		t.Fatalf("用户 = %+v", user)
	}
}

// TestProfileRealShapeFallsBackToSessionUserID 用真实抓包的字段形状（data 不含
// userid，会员编码全 0）覆盖解析：ID 必须回落到会话 userid，VIP 显示“未开通”。
func TestProfileRealShapeFallsBackToSessionUserID(t *testing.T) {
	raw, err := os.ReadFile("testdata/user_profile_real.json")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(raw)
	}))
	defer server.Close()

	c := testClient(t, server.URL)
	c.SetSession("TOKEN-X", "479969254")
	user, err := c.Profile(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if user.UserID != "479969254" {
		t.Fatalf("userid 未回落到会话：%+v", user)
	}
	if user.Nickname != "示例昵称" || user.AvatarURL != "https://img.example/avatar.jpg?x=1" {
		t.Fatalf("昵称/头像解析错误：%+v", user)
	}
	if user.VIPType != "未开通" {
		t.Fatalf("VIP = %q，want 未开通", user.VIPType)
	}
}

func TestProfileEmptyDataIsError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"status":1,"error_code":0,"data":null}`)
	}))
	defer server.Close()

	c := testClient(t, server.URL)
	c.SetSession("TOKEN-X", "42")
	if _, err := c.Profile(context.Background()); !errors.Is(err, ErrProfileEmpty) {
		t.Fatalf("空资料错误 = %v，期望 ErrProfileEmpty", err)
	}
}

func TestVIPLabel(t *testing.T) {
	cases := []struct {
		vip, user, m, y, want string
	}{
		{"0", "0", "0", "0", "未开通"},
		{"", "", "", "", "未开通"},
		{"6", "0", "0", "0", "超级 VIP"},
		{"0", "13", "0", "0", "VIP"},
		{"0", "21", "0", "0", "超级 VIP"},
		{"0", "149", "0", "0", "双卡超级 VIP"},
		{"1", "0", "0", "0", "VIP"},
		{"0", "0", "1", "0", "VIP"},
		{"0", "0", "0", "1", "VIP"},
	}
	for _, c := range cases {
		if got := vipLabel(c.vip, c.user, c.m, c.y); got != c.want {
			t.Errorf("vipLabel(%q,%q,%q,%q) = %q, want %q", c.vip, c.user, c.m, c.y, got, c.want)
		}
	}
}
