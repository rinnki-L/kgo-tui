package kugou

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testGUID = "550e8400-e29b-41d4-a716-446655440000"
const testMid = "150330140572226157714874292511398898608"

func testDevice() Device {
	return Device{GUID: testGUID, DEV: "ABCDEFGHIJ", MAC: "02:00:00:00:00:00", WEBGL: "42", DFID: "test-dfid"}
}

func testClient(t *testing.T, baseURL string) *Client {
	t.Helper()
	cfg := DefaultConfig()
	cfg.BaseURL = baseURL
	cfg.SignSalt = "testsalt"
	cfg.WebSalt = "websalt"
	cfg.Device = testDevice()
	cfg.Now = func() time.Time { return time.Unix(1700000000, 0) }
	cfg.RetryBackoff = time.Millisecond
	c, err := NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestRequestSnapshot(t *testing.T) {
	var got *http.Request
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		w.Header().Set("Set-Cookie", "token=abc; Path=/; HttpOnly")
		_, _ = io.WriteString(w, `{"status":1,"data":{"ok":true}}`)
	}))
	defer server.Close()

	c := testClient(t, server.URL)
	resp, err := c.Do(context.Background(), &Request{
		Method: http.MethodGet,
		URL:    "/v2/search/song",
		Params: Params{
			{Key: "keyword", Value: "晴天"},
			{Key: "page", Value: 1},
		},
		Sign: SignAndroid,
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 || !resp.Envelope.OK() {
		t.Fatalf("响应状态 = %d, envelope = %+v", resp.StatusCode, resp.Envelope)
	}
	if len(resp.Cookies) != 1 || resp.Cookies[0] != "token=abc" {
		t.Fatalf("Set-Cookie 清洗结果 = %v", resp.Cookies)
	}

	want := url.Values{
		"appid":      {"3116"},
		"clienttime": {"1700000000"},
		"clientver":  {"11440"},
		"dfid":       {"test-dfid"},
		"keyword":    {"晴天"},
		"mid":        {testMid},
		"page":       {"1"},
		"uuid":       {"-"},
		"signature":  {"386132e2b5ab6eb28cc2916e3f4d542b"},
	}
	t.Logf("请求快照 query = %s", got.URL.RawQuery)
	if got.URL.RawQuery != want.Encode() {
		t.Fatalf("查询串快照:\n got %s\nwant %s", got.URL.RawQuery, want.Encode())
	}
	if got.URL.Path != "/v2/search/song" {
		t.Fatalf("路径 = %q", got.URL.Path)
	}

	headers := map[string]string{
		"User-Agent": DefaultUserAgent,
		"dfid":       "test-dfid",
		"mid":        testMid,
		"clienttime": "1700000000",
		"kg-rc":      "1",
		"kg-thash":   "5d816a0",
	}
	for k, v := range headers {
		if got.Header.Get(k) != v {
			t.Errorf("请求头 %s = %q，期望 %q", k, got.Header.Get(k), v)
		}
	}
}

func TestNotSignStillSignsButNotSignatureSkips(t *testing.T) {
	var signatures []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		signatures = append(signatures, r.URL.Query().Get("signature"))
		_, _ = io.WriteString(w, `{"status":1,"data":{}}`)
	}))
	defer server.Close()
	c := testClient(t, server.URL)

	body := []byte(`{"a":1}`)
	// 上游 song_url/search_lyric 传的是 notSign，字段名不匹配，实际仍会签名。
	if _, err := c.Do(context.Background(), &Request{
		Method: http.MethodPost, URL: "/v5/url", Body: body, Sign: SignAndroid, NotSign: true,
	}); err != nil {
		t.Fatal(err)
	}
	if len(signatures[0]) != 32 {
		t.Fatalf("NotSign 不应跳过签名，signature = %q", signatures[0])
	}

	if _, err := c.Do(context.Background(), &Request{
		Method: http.MethodPost, URL: "/v5/url", Body: body, Sign: SignAndroid, NotSignature: true,
	}); err != nil {
		t.Fatal(err)
	}
	if signatures[1] != "" {
		t.Fatalf("NotSignature 应跳过签名，得到 %q", signatures[1])
	}
}

type flakyTransport struct {
	failures int32
	attempts int32
	body     string
	status   int
}

func (f *flakyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	n := atomic.AddInt32(&f.attempts, 1)
	if n <= f.failures {
		return nil, errors.New("模拟网络中断")
	}
	status := f.status
	if status == 0 {
		status = 200
	}
	return &http.Response{
		StatusCode: status,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(f.body)),
		Request:    req,
	}, nil
}

func TestReadRetriesOnNetworkError(t *testing.T) {
	tr := &flakyTransport{failures: 2, body: `{"status":1,"data":{}}`}
	c := testClient(t, "https://gateway.invalid")
	c.cfg.Transport = tr
	c.http = &http.Client{Transport: tr}

	_, err := c.Do(context.Background(), &Request{Method: http.MethodGet, URL: "/x", Sign: SignNone})
	if err != nil {
		t.Fatalf("两次网络错误后应重试成功: %v", err)
	}
	if got := atomic.LoadInt32(&tr.attempts); got != 3 {
		t.Fatalf("请求次数 = %d，期望 3（1 次 + 2 次重试）", got)
	}
}

func TestWriteDoesNotRetry(t *testing.T) {
	tr := &flakyTransport{failures: 2}
	c := testClient(t, "https://gateway.invalid")
	c.http = &http.Client{Transport: tr}

	_, err := c.Do(context.Background(), &Request{Method: http.MethodPost, URL: "/write", Body: []byte(`{}`), Sign: SignNone})
	if !errors.Is(err, ErrNetwork) {
		t.Fatalf("错误 = %v，期望包装 ErrNetwork", err)
	}
	if got := atomic.LoadInt32(&tr.attempts); got != 1 {
		t.Fatalf("写请求次数 = %d，期望 1（不重试）", got)
	}
}

func TestHTTP4xxNoRetry(t *testing.T) {
	tr := &flakyTransport{body: `{"status":1,"data":{}}`, status: 400}
	c := testClient(t, "https://gateway.invalid")
	c.http = &http.Client{Transport: tr}

	_, err := c.Do(context.Background(), &Request{Method: http.MethodGet, URL: "/x", Sign: SignNone})
	if err == nil {
		t.Fatal("HTTP 400 应返回错误")
	}
	if got := atomic.LoadInt32(&tr.attempts); got != 1 {
		t.Fatalf("4xx 请求次数 = %d，期望 1", got)
	}
}

func TestBusinessErrorMapping(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, `{"status":0,"error_code":20017,"msg":"token失效"}`)
	}))
	defer server.Close()
	c := testClient(t, server.URL)

	_, err := c.Do(context.Background(), &Request{Method: http.MethodGet, URL: "/x", Sign: SignNone})
	if !errors.Is(err, ErrNotLoggedIn) {
		t.Fatalf("502 + 20017 应映射 ErrNotLoggedIn，实际 %v", err)
	}

	plain502 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, `<html>bad gateway</html>`)
	}))
	defer plain502.Close()
	c2 := testClient(t, plain502.URL)
	_, err = c2.Do(context.Background(), &Request{Method: http.MethodGet, URL: "/x", Sign: SignNone})
	if !errors.Is(err, ErrNetwork) {
		t.Fatalf("裸 502 应映射 ErrNetwork，实际 %v", err)
	}
}

func TestConcurrencyLimit(t *testing.T) {
	var active, maxActive int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&active, 1)
		for {
			old := atomic.LoadInt32(&maxActive)
			if n <= old || atomic.CompareAndSwapInt32(&maxActive, old, n) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		atomic.AddInt32(&active, -1)
		_, _ = io.WriteString(w, `{"status":1,"data":{}}`)
	}))
	defer server.Close()

	cfg := DefaultConfig()
	cfg.BaseURL = server.URL
	cfg.Concurrency = 2
	cfg.Device = testDevice()
	cfg.Now = func() time.Time { return time.Unix(1700000000, 0) }
	c, err := NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{}, 6)
	for i := 0; i < 6; i++ {
		go func() {
			_, _ = c.Do(context.Background(), &Request{Method: http.MethodGet, URL: "/x", Sign: SignNone})
			done <- struct{}{}
		}()
	}
	for i := 0; i < 6; i++ {
		<-done
	}
	if got := atomic.LoadInt32(&maxActive); got > 2 {
		t.Fatalf("最大并发 = %d，超过配置上限 2", got)
	}
}

func TestClearDefaultParamsAndHeaders(t *testing.T) {
	var got *http.Request
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		_, _ = io.WriteString(w, `{"status":200,"errcode":200,"candidates":[]}`)
	}))
	defer server.Close()
	c := testClient(t, server.URL)

	resp, err := c.Do(context.Background(), &Request{
		Method: http.MethodGet, URL: "/v1/search",
		Params:              Params{{Key: "hash", Value: "H"}},
		Sign:                SignNone,
		ClearDefaultParams:  true,
		ClearDefaultHeaders: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.URL.RawQuery != "hash=H" {
		t.Fatalf("clearDefaultParams 后查询串 = %q", got.URL.RawQuery)
	}
	if got.Header.Get("kg-rc") != "" || got.Header.Get("User-Agent") != "" {
		t.Fatalf("clearDefaultHeaders 后仍有默认头: %v", got.Header)
	}
	var out struct {
		Candidates []string `json:"candidates"`
	}
	if err := resp.TopLevel(&out); err != nil {
		t.Fatalf("歌词顶层结构解码失败: %v", err)
	}
}

func TestEncryptKeyUsesConfiguredOrDefaultSalt(t *testing.T) {
	var key string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key = r.URL.Query().Get("key")
		_, _ = io.WriteString(w, `{"status":1,"data":{}}`)
	}))
	defer server.Close()

	cfg := DefaultConfig()
	cfg.BaseURL = server.URL
	cfg.SignSalt = "testsalt"
	cfg.SignKeySalt = "keysalt"
	cfg.Device = testDevice()
	cfg.UserID = "42"
	cfg.Now = func() time.Time { return time.Unix(1700000000, 0) }
	c, err := NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Do(context.Background(), &Request{
		Method: http.MethodGet, URL: "/v5/url",
		Params: Params{{Key: "hash", Value: "ABC"}},
		Sign:   SignAndroid, EncryptKey: true,
	}); err != nil {
		t.Fatal(err)
	}
	wantKey := SignKey("ABC", "keysalt", "3116", testMid, "42")
	t.Logf("encryptKey = %s", key)
	if key != wantKey {
		t.Fatalf("encryptKey = %q，期望 %q", key, wantKey)
	}

	// 未显式设置 SignKeySalt 时回落到内嵌默认盐，而不是报缺盐。
	c2 := testClient(t, server.URL)
	if _, err := c2.Do(context.Background(), &Request{
		Method: http.MethodGet, URL: "/v5/url",
		Params: Params{{Key: "hash", Value: "ABC"}}, Sign: SignAndroid, EncryptKey: true,
	}); err != nil {
		t.Fatalf("未设置 SignKeySalt 应回落到默认盐: %v", err)
	}
	if want := SignKey("ABC", DefaultSignKeySalt, "3116", testMid, "0"); key != want {
		t.Fatalf("默认 encryptKey = %q，期望 %q", key, want)
	}
}

func TestNewClientSaltDefaults(t *testing.T) {
	// 零值配置：三类盐都回落到内嵌默认值。
	c, err := NewClient(Config{})
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Config(); got.SignSalt != DefaultSignSalt || got.WebSalt != DefaultWebSalt || got.SignKeySalt != DefaultSignKeySalt {
		t.Fatalf("零值配置未回落默认盐: %+v", got)
	}

	// 空字符串等同“未设置”，仍回落默认值。
	c, err = NewClient(Config{SignSalt: "", WebSalt: "", SignKeySalt: ""})
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Config(); got.SignSalt != DefaultSignSalt || got.WebSalt != DefaultWebSalt || got.SignKeySalt != DefaultSignKeySalt {
		t.Fatalf("空盐未回落默认值: %+v", got)
	}

	// 显式配置优先于默认值。
	c, err = NewClient(Config{SignSalt: "s1", WebSalt: "w1", SignKeySalt: "k1"})
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Config(); got.SignSalt != "s1" || got.WebSalt != "w1" || got.SignKeySalt != "k1" {
		t.Fatalf("显式盐被覆盖: %+v", got)
	}
}

func TestProxyValidation(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Proxy = "socks5://127.0.0.1:1080"
	if _, err := NewClient(cfg); err == nil {
		t.Fatal("仅支持 http/https 代理，socks5 应被拒绝")
	}
	cfg.Proxy = "http://127.0.0.1:8080"
	if _, err := NewClient(cfg); err != nil {
		t.Fatalf("合法 http 代理被拒绝: %v", err)
	}
}
