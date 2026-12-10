package kugou

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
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
	if user.Nickname != "酷狗用户" || user.AvatarURL != "https://img/avatar.jpg" || user.UserID != "42" || user.VIPType != "6" {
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
	if user.UserID != "42" || user.AvatarURL != "https://img/u.jpg" || user.VIPType != "0" {
		t.Fatalf("用户 = %+v", user)
	}
}
