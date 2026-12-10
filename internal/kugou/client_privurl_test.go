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

// privURLServer 返回固定 fixture，并把请求体解析成 map 供断言。
func privURLServer(t *testing.T, fixtureName string, gotBody *map[string]any, gotReq **http.Request) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if gotReq != nil {
			*gotReq = r.Clone(context.Background())
		}
		if gotBody != nil {
			raw, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatalf("读取请求体: %v", err)
			}
			var out map[string]any
			if err := json.Unmarshal(raw, &out); err != nil {
				t.Fatalf("解析请求体 %s: %v", raw, err)
			}
			*gotBody = out
		}
		_, _ = w.Write(fixture(t, fixtureName))
	}))
}

func TestPrivURLRequestFields(t *testing.T) {
	var bodies []map[string]any
	var req *http.Request
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req = r.Clone(context.Background())
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("读取请求体: %v", err)
		}
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("解析请求体 %s: %v", raw, err)
		}
		bodies = append(bodies, out)
		_, _ = w.Write(fixture(t, "priv_url_plain.json"))
	}))
	defer server.Close()

	c := contentClient(t, server.URL)
	c.SetSession("TOKEN-X", "42")
	song := Song{Hash: "ABCDEF0123456789ABCDEF0123456789", AudioID: "282252819"}
	entries, err := c.PrivURL(context.Background(), song, Quality320, QualityFLAC)
	if err != nil {
		t.Fatal(err)
	}

	if req.Method != http.MethodPost {
		t.Errorf("方法 = %s，期望 POST", req.Method)
	}
	if req.URL.Path != "/v6/priv_url" {
		t.Errorf("路径 = %q", req.URL.Path)
	}
	if got := req.Header.Get("x-router"); got != "tracker.kugou.com" {
		t.Errorf("x-router = %q", got)
	}
	if req.URL.Query().Get("signature") == "" {
		t.Error("多音质取链缺少 signature")
	}

	// 每档一次请求：qualities[] 数组只回第一条且 high 会漂移，所以按单值 quality 发。
	if len(bodies) != 2 {
		t.Fatalf("请求次数 = %d，期望 2（每档一次）", len(bodies))
	}
	if bodies[0]["quality"] != "320" || bodies[1]["quality"] != "flac" {
		t.Errorf("逐次 quality = %v/%v，期望 320/flac", bodies[0]["quality"], bodies[1]["quality"])
	}
	if _, ok := bodies[0]["qualities"]; ok {
		t.Error("不应再发送 qualities[] 数组（只回第一条，high 会漂移成 flac）")
	}

	body := bodies[0]
	if body["area_code"] != "1" || body["behavior"] != "play" {
		t.Errorf("基础字段 = %v/%v", body["area_code"], body["behavior"])
	}
	if body["token"] != "TOKEN-X" || body["userid"] != "42" || body["vip"].(float64) != 0 {
		t.Errorf("会话字段 = token=%v userid=%v vip=%v", body["token"], body["userid"], body["vip"])
	}

	resource, _ := body["resource"].(map[string]any)
	if resource["hash"] != "abcdef0123456789abcdef0123456789" {
		t.Errorf("resource.hash = %v（应小写）", resource["hash"])
	}
	if resource["album_audio_id"] != "282252819" {
		t.Errorf("resource.album_audio_id = %v（实网要求字符串，数字会被判 20010）", resource["album_audio_id"])
	}
	if resource["type"] != "audio" || resource["page_id"].(float64) != 1 {
		t.Errorf("resource = %v", resource)
	}
	if resource["collect_time"].(float64) <= 0 {
		t.Errorf("resource.collect_time 应为毫秒时间戳，得到 %v", resource["collect_time"])
	}

	tracker, _ := body["tracker_param"].(map[string]any)
	if tracker["pid"] != "411" || tracker["pidversion"] != "3001" || tracker["priv_vip_type"] != "6" {
		t.Errorf("tracker_param 身份字段 = %v", tracker)
	}
	// key 与 /v5/url 的 encryptKey 同算法：MD5(hash+salt+appid+mid+userid)。
	wantKey := SignKey("abcdef0123456789abcdef0123456789", c.cfg.SignKeySalt, c.cfg.AppID, testDevice().Mid(), "42")
	if tracker["key"] != wantKey {
		t.Errorf("tracker_param.key = %v，期望 %s", tracker["key"], wantKey)
	}

	// 两次响应都是同一份 fixture，按 quality 去重后应回到 5 条。
	if len(entries) != 5 {
		t.Fatalf("条目数 = %d，期望 5（按 quality 去重）", len(entries))
	}
	first := entries[0]
	if first.Quality != "128" || !first.Playable() || first.Format != "mp3" || first.BitRate != 128000 {
		t.Errorf("128 条目 = %+v", first)
	}
	high := entries[3]
	if high.Quality != "high" || high.Format != "flac" || high.BitRate != 988000 {
		t.Errorf("high 条目 = %+v（bitrate 应从 kbps 折算）", high)
	}
	if last := entries[4]; last.Playable() || last.Status != 0 || last.Privilege != 10 || !last.Paid {
		t.Errorf("viper_atmos 条目应不可用且被判付费 = %+v", last)
	}
}

// 实网可播条目 privilege 常是 8/10，同时 fail_process=0、pay_type=0、_msg 写
// "Allow: the audio is free"。privilege>0 不能当付费标志，否则所有歌都被判 VIP。
func TestPrivURLPrivilegeIsNotPaid(t *testing.T) {
	body := `{"status":1,"error_code":0,"data":[
		{"quality":"128","status":1,"privilege":10,"fail_process":0,"pay_type":0,
		 "info":{"tracker_url":["https://fs.example/plain.mp3"],"extname":"mp3","bitrate":128}},
		{"quality":"320","status":1,"privilege":8,"fail_process":0,"pay_type":3,
		 "info":{"tracker_url":["https://fs.example/paid.mp3"],"extname":"mp3","bitrate":320}}
	]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, body)
	}))
	defer server.Close()

	entries, err := contentClient(t, server.URL).PrivURL(context.Background(), Song{Hash: "abc"}, Quality128, Quality320)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("条目数 = %d", len(entries))
	}
	if entries[0].Paid {
		t.Errorf("privilege=10 + fail_process=0 + pay_type=0 不应判付费: %+v", entries[0])
	}
	if !entries[1].Paid {
		t.Errorf("pay_type=3 应判付费: %+v", entries[1])
	}
}

func TestPrivURLDefaultQualities(t *testing.T) {
	var bodies []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("读取请求体: %v", err)
		}
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("解析请求体 %s: %v", raw, err)
		}
		bodies = append(bodies, out)
		_, _ = w.Write(fixture(t, "priv_url_plain.json"))
	}))
	defer server.Close()

	if _, err := contentClient(t, server.URL).PrivURL(context.Background(), Song{Hash: "abc"}); err != nil {
		t.Fatal(err)
	}
	want := []string{"128", "320", "flac", "high"}
	if len(bodies) != len(want) {
		t.Fatalf("默认请求次数 = %d，期望 %d（每档一次）", len(bodies), len(want))
	}
	for i, q := range want {
		if bodies[i]["quality"] != q {
			t.Errorf("默认第 %d 次 quality = %v，期望 %s", i, bodies[i]["quality"], q)
		}
	}
	// 未登录时 userid 回落为 "0"。
	if bodies[0]["userid"] != "0" || bodies[0]["token"] != "" {
		t.Errorf("未登录会话 = userid=%v token=%v", bodies[0]["userid"], bodies[0]["token"])
	}
}

func TestPrivURLSourcePlainAndEncrypted(t *testing.T) {
	plain := privURLServer(t, "priv_url_plain.json", nil, nil)
	defer plain.Close()

	src, err := contentClient(t, plain.URL).PrivURLSource(context.Background(), Song{Hash: "abc"}, Quality320)
	if err != nil {
		t.Fatal(err)
	}
	if src.Format != "mp3" || src.Size != 7286319 {
		t.Errorf("明文 320 源 = %+v", src)
	}
	if !strings.Contains(src.URL, "qu320.mp3") {
		t.Errorf("URL = %q", src.URL)
	}
	if src.ExpiresAt.IsZero() {
		t.Error("带 ct 的地址应推断出 ExpiresAt")
	}

	enc := privURLServer(t, "priv_url_encrypted.json", nil, nil)
	defer enc.Close()
	_, err = contentClient(t, enc.URL).PrivURLSource(context.Background(), Song{Hash: "abc"}, Quality128)
	if !errors.Is(err, ErrEncryptedAudio) {
		t.Fatalf("只返回 en_tracker_url 时应为 ErrEncryptedAudio，得到 %v", err)
	}
	if !strings.Contains(err.Error(), "mgg") {
		t.Errorf("错误应说明加密格式，得到 %v", err)
	}

	// 请求 VIP 音质但响应里只有 128/high：不能静默换成别的档。
	_, err = contentClient(t, enc.URL).PrivURLSource(context.Background(), Song{Hash: "abc"}, QualityFLAC)
	if !errors.Is(err, ErrQualityUnavailable) {
		t.Fatalf("缺失音质应为 ErrQualityUnavailable，得到 %v", err)
	}
}

func TestPrivURLClassifiesEntryStatus(t *testing.T) {
	body := `{"status":1,"error_code":0,"data":[
		{"quality":"320","status":0,"privilege":10,"fail_process":32,"info":{"tracker_url":[]}},
		{"quality":"128","status":1,"privilege":0,"info":{"tracker_url":[]}}
	]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, body)
	}))
	defer server.Close()

	c := contentClient(t, server.URL)
	_, err := c.PrivURLSource(context.Background(), Song{Hash: "abc"}, Quality320)
	if !errors.Is(err, ErrVIPOnly) {
		t.Fatalf("status=0 + privilege=10 应为 ErrVIPOnly，得到 %v", err)
	}
	_, err = c.PrivURLSource(context.Background(), Song{Hash: "abc"}, Quality128)
	if !errors.Is(err, ErrQualityUnavailable) {
		t.Fatalf("status=1 但无地址应为 ErrQualityUnavailable，得到 %v", err)
	}
}

func TestPrivURLErrors(t *testing.T) {
	notLoggedIn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"status":0,"error_code":20010,"data":[]}`)
	}))
	defer notLoggedIn.Close()

	_, err := contentClient(t, notLoggedIn.URL).PrivURL(context.Background(), Song{Hash: "abc"})
	if !errors.Is(err, ErrNotLoggedIn) {
		t.Fatalf("error_code=20010 应映射 ErrNotLoggedIn，得到 %v", err)
	}

	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"status":1,"error_code":0,"data":[]}`)
	}))
	defer empty.Close()
	_, err = contentClient(t, empty.URL).PrivURL(context.Background(), Song{Hash: "abc"})
	if !errors.Is(err, ErrNoCopyright) {
		t.Fatalf("空 data 应映射 ErrNoCopyright，得到 %v", err)
	}

	var calls int
	counting := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		_, _ = io.WriteString(w, `{"status":1,"error_code":0,"data":[]}`)
	}))
	defer counting.Close()
	_, err = contentClient(t, counting.URL).PrivURL(context.Background(), Song{})
	if !errors.Is(err, ErrNoCopyright) || calls != 0 {
		t.Fatalf("空 hash 应在本地失败，err=%v calls=%d", err, calls)
	}
}

func TestPrivURLRejectsUnknownQuality(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		_, _ = io.WriteString(w, `{"status":1,"error_code":0,"data":[]}`)
	}))
	defer server.Close()

	_, err := contentClient(t, server.URL).PrivURL(context.Background(), Song{Hash: "abc"}, Quality(99))
	if err == nil || calls != 0 {
		t.Fatalf("未知音质应本地失败，err=%v calls=%d", err, calls)
	}
}
