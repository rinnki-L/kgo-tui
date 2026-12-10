package kugou

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestReportPlayUploadsConceptHistory(t *testing.T) {
	var got *http.Request
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		body = playlistJSONMap(t, r)
		_, _ = w.Write(fixture(t, "history_upload_ok.json"))
	}))
	defer server.Close()

	c := playlistLoginClient(t, server.URL)
	song := Song{Hash: "aabbccdd", Title: "测试歌曲", MixID: "7001", AudioID: "7001"}
	if err := c.ReportPlay(context.Background(), song, true); err != nil {
		t.Fatal(err)
	}

	if got.URL.Path != "/playhistory/youth/v1/upload_songs" {
		t.Errorf("路径 = %q", got.URL.Path)
	}
	q := got.URL.Query()
	if q.Get("appid") != "3116" || q.Get("clientver") != "11621" {
		t.Errorf("概念版身份 = appid=%q clientver=%q", q.Get("appid"), q.Get("clientver"))
	}
	if q.Get("uuid") != "-" || q.Get("dfid") != "test-dfid" || q.Get("mid") != testMid {
		t.Errorf("设备参数 = %v", q)
	}
	if q.Get("clienttime") != "1700000000" {
		t.Errorf("clienttime = %q", q.Get("clienttime"))
	}
	if q.Get("signature") == "" {
		t.Error("历史上报缺少 signature")
	}
	if q.Get("plat") != "" {
		t.Errorf("概念版上报不应带 plat，得到 %q", q.Get("plat"))
	}
	if q.Get("token") != "" || q.Get("userid") != "" {
		t.Errorf("clearDefaultParams 后 query 不应带 token/userid: %v", q)
	}

	if body["userid"].(float64) != 42 || body["token"] != "TOKEN-X" || body["type"].(float64) != 1 {
		t.Errorf("登录态/类型字段 = %v/%v/%v", body["userid"], body["token"], body["type"])
	}
	songs, _ := body["songs"].([]any)
	if len(songs) != 1 {
		t.Fatalf("songs = %v", body["songs"])
	}
	item, _ := songs[0].(map[string]any)
	if item["mxid"].(float64) != 7001 || item["ot"].(float64) != 1700000000 ||
		item["pc"].(float64) != 1 || item["op"].(float64) != 1 {
		t.Errorf("上报记录 = %v", item)
	}
}

func TestReportPlayMapsDeleteOp(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body = playlistJSONMap(t, r)
		_, _ = w.Write(fixture(t, "history_upload_ok.json"))
	}))
	defer server.Close()

	c := playlistLoginClient(t, server.URL)
	if err := c.ReportPlay(context.Background(), Song{Title: "测试歌曲", AudioID: "7001"}, false); err != nil {
		t.Fatal(err)
	}
	songs := body["songs"].([]any)
	item := songs[0].(map[string]any)
	if item["op"].(float64) != 0 || item["mxid"].(float64) != 7001 {
		t.Errorf("删除上报 = %v", item)
	}
}

func TestReportPlayDoesNotRetry(t *testing.T) {
	tr := &flakyTransport{failures: 2}
	c := playlistLoginClient(t, "https://gateway.invalid")
	c.http = &http.Client{Transport: tr}

	err := c.ReportPlay(context.Background(), Song{MixID: "7001"}, true)
	if !errors.Is(err, ErrNetwork) {
		t.Fatalf("错误 = %v，期望包装 ErrNetwork", err)
	}
	if got := atomic.LoadInt32(&tr.attempts); got != 1 {
		t.Fatalf("上报请求次数 = %d，期望 1（写操作不重试）", got)
	}
}

func TestReportPlayRequiresLogin(t *testing.T) {
	var calls int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		_, _ = io.WriteString(w, `{"status":1}`)
	}))
	defer server.Close()

	c := testClient(t, server.URL)
	err := c.ReportPlay(context.Background(), Song{MixID: "7001"}, true)
	if !errors.Is(err, ErrNotLoggedIn) {
		t.Fatalf("错误 = %v，期望 ErrNotLoggedIn", err)
	}
	if atomic.LoadInt32(&calls) != 0 {
		t.Fatal("未登录不应发出上报请求")
	}
}

func TestReportPlayRejectsMissingMixID(t *testing.T) {
	var calls int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		_, _ = io.WriteString(w, `{"status":1}`)
	}))
	defer server.Close()

	c := playlistLoginClient(t, server.URL)
	err := c.ReportPlay(context.Background(), Song{Title: "没有 id 的歌"}, true)
	if err == nil || !strings.Contains(err.Error(), "mixsongid") {
		t.Fatalf("错误 = %v", err)
	}
	if atomic.LoadInt32(&calls) != 0 {
		t.Fatal("缺少 mxid 不应发出请求")
	}
}

func TestReportPlaySessionInvalidClearsSession(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, `{"status":0,"error_code":20017,"msg":"token失效"}`)
	}))
	defer server.Close()

	c := playlistLoginClient(t, server.URL)
	err := c.ReportPlay(context.Background(), Song{MixID: "7001"}, true)
	if !errors.Is(err, ErrNotLoggedIn) {
		t.Fatalf("错误 = %v，期望 ErrNotLoggedIn", err)
	}
	if c.Cookie().Token != "" {
		t.Fatal("20017 后应清空内存会话")
	}
}
