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
	"time"
)

func TestPersonalFMLoginMapping(t *testing.T) {
	var got *http.Request
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		body = playlistJSONMap(t, r)
		_, _ = w.Write(fixture(t, "fm_songs.json"))
	}))
	defer server.Close()

	c := testClient(t, server.URL)
	res, err := c.PersonalFM(context.Background(), FMModeNormal, FMCursor{})
	if err != nil {
		t.Fatal(err)
	}

	if got.URL.Path != "/v2/personal_recommend" {
		t.Errorf("路径 = %q", got.URL.Path)
	}
	if got.Header.Get("x-router") != "persnfm.service.kugou.com" {
		t.Errorf("x-router = %q", got.Header.Get("x-router"))
	}
	q := got.URL.Query()
	if q.Get("clienttime") != "1700000000" {
		t.Errorf("query clienttime = %q", q.Get("clienttime"))
	}
	if q.Get("signature") == "" {
		t.Error("FM 请求缺少 signature")
	}

	if body["action"] != "login" || body["mode"] != "normal" {
		t.Errorf("action/mode = %v/%v", body["action"], body["mode"])
	}
	if body["platform"] != "ios" || body["m_type"].(float64) != 1 || body["area_code"].(float64) != 1 {
		t.Errorf("平台字段 = platform=%v m_type=%v area_code=%v", body["platform"], body["m_type"], body["area_code"])
	}
	if body["appid"] != "3116" || body["clientver"] != "11440" {
		t.Errorf("身份字段 = appid=%v clientver=%v", body["appid"], body["clientver"])
	}
	if body["clienttime"].(float64) != 1700000000 {
		t.Errorf("body clienttime = %v，必须与 query 同一个时间戳", body["clienttime"])
	}
	wantKey := SignParamsKey("3116", "testsalt", "11440", "1700000000")
	if body["key"] != wantKey {
		t.Errorf("key = %v，期望 signParamsKey 派生值 %s", body["key"], wantKey)
	}
	if _, ok := body["hash"]; ok {
		t.Errorf("action=login 不应带上一首 hash: %v", body["hash"])
	}

	if len(res.Songs) != 2 {
		t.Fatalf("歌曲数 = %d", len(res.Songs))
	}
	if !res.HasMore || res.MarkList != "mark-abc" || res.CurMark != "cur-1" ||
		res.SyncPoint != 123456789 || res.SongPoolID != 2 {
		t.Errorf("会话字段 = %+v", res)
	}

	first := res.Songs[0]
	if first.Hash != "aabbccddeeff00112233445566778899" || first.Title != "FM 示例一" {
		t.Errorf("第一首 = %+v", first)
	}
	if len(first.Artists) != 2 || first.Artists[0] != "示例歌手" || first.Artists[1] != "合作歌手" {
		t.Errorf("歌手 = %v", first.Artists)
	}
	if first.AlbumID != "9001" || first.AudioID != "7001" || first.MixID != "7001" {
		t.Errorf("id 映射 = album=%q audio=%q mix=%q", first.AlbumID, first.AudioID, first.MixID)
	}
	if first.Duration != 213*time.Second {
		t.Errorf("时长 = %v", first.Duration)
	}
	if first.CoverURL != "https://img.example.invalid/cover/240.jpg" {
		t.Errorf("封面 = %q", first.CoverURL)
	}
	if first.MaxQuality != Quality320 {
		t.Errorf("音质 = %v，期望 320", first.MaxQuality)
	}

	second := res.Songs[1]
	if second.Title != "FM 示例二" || second.Album != "" || second.AudioID != "7002" || second.MixID != "7002" {
		t.Errorf("第二首 = %+v", second)
	}
	if len(second.Artists) != 2 || second.Artists[0] != "自由歌手" || second.Artists[1] != "另一位" {
		t.Errorf("歌手回落 = %v", second.Artists)
	}
	if second.Duration != 198*time.Second || second.MaxQuality != QualityFLAC {
		t.Errorf("时长/音质 = %v/%v", second.Duration, second.MaxQuality)
	}
}

func TestPersonalFMPlayReportsPreviousSong(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body = playlistJSONMap(t, r)
		_, _ = w.Write(fixture(t, "fm_songs.json"))
	}))
	defer server.Close()

	c := testClient(t, server.URL)
	cursor := FMCursor{
		Previous:   Song{Hash: "AABBCCDDEEFF00112233445566778899"},
		Playtime:   42 * time.Second,
		Remain:     3,
		Overplay:   true,
		MarkList:   "mark-abc",
		CurMark:    "cur-1",
		SyncPoint:  123456789,
		SongPoolID: 2,
	}
	if _, err := c.PersonalFM(context.Background(), FMModeSmall, cursor); err != nil {
		t.Fatal(err)
	}

	if body["action"] != "play" || body["mode"] != "small" {
		t.Errorf("action/mode = %v/%v", body["action"], body["mode"])
	}
	if body["hash"] != "aabbccddeeff00112233445566778899" {
		t.Errorf("hash = %v，应小写透传", body["hash"])
	}
	if body["playtime"].(float64) != 42 || body["remain_songcnt"].(float64) != 3 || body["is_overplay"].(float64) != 1 {
		t.Errorf("播放上报字段 = playtime=%v remain=%v overplay=%v",
			body["playtime"], body["remain_songcnt"], body["is_overplay"])
	}
	if body["mark_list"] != "mark-abc" || body["cur_mark"] != "cur-1" || body["song_pool_id"].(float64) != 2 {
		t.Errorf("会话字段 = mark=%v cur=%v pool=%v", body["mark_list"], body["cur_mark"], body["song_pool_id"])
	}
	if _, ok := body["new_sync_point"]; ok {
		t.Errorf("action=play 不应上报 new_sync_point: %v", body["new_sync_point"])
	}
}

func TestPersonalFMEmptyResult(t *testing.T) {
	server := serveFixture(t, "fm_empty.json", nil)
	defer server.Close()

	c := testClient(t, server.URL)
	res, err := c.PersonalFM(context.Background(), "", FMCursor{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Songs) != 0 || res.HasMore {
		t.Fatalf("空结果 = %+v", res)
	}
	if res.MarkList != "mark-empty" || res.SyncPoint != 987654321 {
		t.Errorf("空结果也应回传会话字段: %+v", res)
	}
}

func TestPersonalFMRetriesNetworkError(t *testing.T) {
	tr := &flakyTransport{failures: 2, body: string(fixture(t, "fm_songs.json"))}
	c := testClient(t, "https://gateway.invalid")
	c.cfg.Transport = tr
	c.http = &http.Client{Transport: tr}

	res, err := c.PersonalFM(context.Background(), FMModeNormal, FMCursor{})
	if err != nil {
		t.Fatalf("两次网络错误后应重试成功: %v", err)
	}
	if len(res.Songs) != 2 {
		t.Fatalf("歌曲数 = %d", len(res.Songs))
	}
	if got := atomic.LoadInt32(&tr.attempts); got != 3 {
		t.Fatalf("请求次数 = %d，期望 3（1 次 + 2 次重试）", got)
	}
}

func TestFMFeedbackLikeAndDislike(t *testing.T) {
	var actions []string
	var hashes []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := playlistJSONMap(t, r)
		actions = append(actions, body["action"].(string))
		hashes = append(hashes, body["hash"].(string))
		_, _ = io.WriteString(w, `{"status":1,"error_code":0,"data":{}}`)
	}))
	defer server.Close()

	c := playlistLoginClient(t, server.URL)
	song := Song{Hash: "AABBCCDD", Title: "测试歌曲"}
	if err := c.FMFeedback(context.Background(), song, FMActionLike); err != nil {
		t.Fatal(err)
	}
	if err := c.FMFeedback(context.Background(), song, FMActionDislike); err != nil {
		t.Fatal(err)
	}
	if len(actions) != 2 || actions[0] != "click_red" || actions[1] != "garbage" {
		t.Errorf("反馈动作 = %v", actions)
	}
	if hashes[0] != "aabbccdd" || hashes[1] != "aabbccdd" {
		t.Errorf("反馈 hash = %v", hashes)
	}
}

func TestFMFeedbackRequiresLogin(t *testing.T) {
	var calls int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		_, _ = io.WriteString(w, `{"status":1}`)
	}))
	defer server.Close()

	c := testClient(t, server.URL)
	err := c.FMFeedback(context.Background(), Song{Hash: "aabbccdd"}, FMActionLike)
	if !errors.Is(err, ErrNotLoggedIn) {
		t.Fatalf("错误 = %v，期望 ErrNotLoggedIn", err)
	}
	if atomic.LoadInt32(&calls) != 0 {
		t.Fatal("未登录不应发出反馈请求")
	}
}

func TestFMFeedbackDoesNotRetry(t *testing.T) {
	tr := &flakyTransport{failures: 2}
	c := playlistLoginClient(t, "https://gateway.invalid")
	c.http = &http.Client{Transport: tr}

	err := c.FMFeedback(context.Background(), Song{Hash: "aabbccdd"}, FMActionLike)
	if !errors.Is(err, ErrNetwork) {
		t.Fatalf("错误 = %v，期望包装 ErrNetwork", err)
	}
	if got := atomic.LoadInt32(&tr.attempts); got != 1 {
		t.Fatalf("反馈请求次数 = %d，期望 1（写操作不重试）", got)
	}
}

func TestFMFeedbackRejectsUnknownAction(t *testing.T) {
	c := testClient(t, "https://gateway.invalid")
	err := c.FMFeedback(context.Background(), Song{Hash: "aabbccdd"}, FMActionPlay)
	if err == nil || !strings.Contains(err.Error(), "不支持") {
		t.Fatalf("错误 = %v", err)
	}
}
