package kugou

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func playlistJSONMap(t *testing.T, r *http.Request) map[string]any {
	t.Helper()
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatalf("读取请求体: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("解析请求体 %s: %v", raw, err)
	}
	return out
}

func playlistLoginClient(t *testing.T, baseURL string) *Client {
	t.Helper()
	c := testClient(t, baseURL)
	c.SetSession("TOKEN-X", "42")
	return c
}

func TestPlaylistsMapsAndPaginates(t *testing.T) {
	var bodies []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v7/get_all_list" {
			t.Errorf("路径 = %q", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if got := r.Header.Get("x-router"); got != "cloudlist.service.kugou.com" {
			t.Errorf("x-router = %q", got)
		}
		q := r.URL.Query()
		if q.Get("plat") != "1" || q.Get("userid") != "42" || q.Get("token") != "TOKEN-X" {
			t.Errorf("query = %v", q)
		}
		body := playlistJSONMap(t, r)
		bodies = append(bodies, body)

		var items []string
		switch body["page"].(float64) {
		case 1:
			items = append(items, `{"listid":9001,"name":"某专辑","source":2,"musiclib_id":5}`)
			for i := 0; i < 98; i++ {
				items = append(items, fmt.Sprintf(
					`{"listid":%d,"global_collection_id":"collection_3_42_%d_1","name":"自建%d","count":%d,"list_create_userid":42,"type":0,"pic":"http://img.example/{size}.jpg"}`,
					1000+i, 1000+i, i, i+1))
			}
			items = append(items, `{"listid":2002,"name":"收藏歌单","count":7,"list_create_userid":7,"type":1}`)
		case 2:
			items = append(items, `{"listid":3003,"name":"第二页","count":2,"list_create_userid":42,"type":0}`)
		default:
			t.Errorf("意外页码: %v", body["page"])
		}
		_, _ = fmt.Fprintf(w, `{"status":1,"error_code":0,"data":{"info":[%s]}}`, strings.Join(items, ","))
	}))
	defer server.Close()

	c := playlistLoginClient(t, server.URL)
	lists, err := c.Playlists(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(lists) != 100 {
		t.Fatalf("歌单数 = %d，期望 100（过滤专辑后两页合计）", len(lists))
	}
	if len(bodies) != 2 {
		t.Fatalf("请求页数 = %d，期望 2", len(bodies))
	}
	if bodies[0]["total_ver"].(float64) != 979 || bodies[0]["type"].(float64) != 2 ||
		bodies[0]["pagesize"].(float64) != playlistPageSize || bodies[0]["userid"].(float64) != 42 ||
		bodies[0]["token"] != "TOKEN-X" {
		t.Errorf("第一页请求体 = %v", bodies[0])
	}

	byName := make(map[string]Playlist, len(lists))
	for _, pl := range lists {
		byName[pl.Name] = pl
	}
	if _, ok := byName["某专辑"]; ok {
		t.Error("收藏专辑不应出现在我的歌单里")
	}
	own := byName["自建0"]
	if own.ID != "collection_3_42_1000_1" || own.ListID != "1000" || own.Count != 1 || !own.Own ||
		own.CoverURL != "http://img.example/240.jpg" || own.Owner != "" {
		t.Errorf("自建歌单映射 = %+v", own)
	}
	collected := byName["收藏歌单"]
	if collected.ListID != "2002" || collected.ID != "2002" || collected.Count != 7 || collected.Own {
		t.Errorf("收藏歌单映射 = %+v", collected)
	}
}

func TestPlaylistSongsMapsAndHasMore(t *testing.T) {
	var bodies []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v4/get_list_all_file_v3" {
			t.Errorf("路径 = %q", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if got := r.Header.Get("x-router"); got != "cloudlist.service.kugou.com" {
			t.Errorf("x-router = %q", got)
		}
		body := playlistJSONMap(t, r)
		bodies = append(bodies, body)

		if body["page"].(float64) == 1 {
			_, _ = io.WriteString(w, `{"status":1,"error_code":0,"data":{"total":301,"list_ver":5,"info":[
				{"fileid":667788,"hash":"HASH1","name":"晴天","singerinfo":[{"name":"周杰伦"}],
				 "album_id":12,"mixsongid":34,"timelen":215000,
				 "albuminfo":{"name":"叶惠美","sizable_cover":"http://img.example/cover.jpg"}},
				{"file_id":111,"FileHash":"HASH2","filename":"Song.mp3","timelength":"180","album_name":"专辑二"}
			]}}`)
			return
		}
		_, _ = io.WriteString(w, `{"status":1,"error_code":0,"data":{"total":301,"info":[
			{"fileid":222,"hash":"HASH3","name":"第二页歌曲"}]}}`)
	}))
	defer server.Close()

	c := playlistLoginClient(t, server.URL)
	playlist := Playlist{ID: "collection_3_42_2002_1", ListID: "2002", Name: "我喜欢", Own: true}

	songs, hasMore, err := c.PlaylistSongs(context.Background(), playlist, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !hasMore {
		t.Error("第 1 页应还有下一页（total=301）")
	}
	if len(songs) != 2 {
		t.Fatalf("歌曲数 = %d", len(songs))
	}
	first := songs[0]
	if first.FileID != "667788" || first.Hash != "HASH1" || first.Title != "晴天" ||
		len(first.Artists) != 1 || first.Artists[0] != "周杰伦" || first.Album != "叶惠美" ||
		first.AlbumID != "12" || first.MixID != "34" || first.AudioID != "34" ||
		first.Duration != 215*time.Second || first.CoverURL != "http://img.example/cover.jpg" {
		t.Errorf("第一首映射 = %+v", first)
	}
	second := songs[1]
	if second.FileID != "111" || second.Hash != "HASH2" || second.Title != "Song" ||
		second.Album != "专辑二" || second.Duration != 180*time.Second {
		t.Errorf("第二首映射 = %+v", second)
	}

	if bodies[0]["listid"].(float64) != 2002 || bodies[0]["type"].(float64) != 0 ||
		bodies[0]["page"].(float64) != 1 || bodies[0]["pagesize"].(float64) != 300 ||
		bodies[0]["area_code"].(float64) != 1 || bodies[0]["allplatform"].(float64) != 1 ||
		bodies[0]["show_cover"].(float64) != 1 || bodies[0]["userid"].(float64) != 42 ||
		bodies[0]["token"] != "TOKEN-X" {
		t.Errorf("歌曲页请求体 = %v", bodies[0])
	}

	_, hasMore, err = c.PlaylistSongs(context.Background(), playlist, 2)
	if err != nil {
		t.Fatal(err)
	}
	if hasMore {
		t.Error("第 2 页不应再有下一页（600 >= 301）")
	}

	collected := playlist
	collected.Own = false
	if _, _, err := c.PlaylistSongs(context.Background(), collected, 1); err != nil {
		t.Fatal(err)
	}
	if last := bodies[len(bodies)-1]; last["type"].(float64) != 1 {
		t.Errorf("收藏歌单 type = %v，期望 1", last["type"])
	}
}

// 实网收藏歌单：/v4/get_list_all_file_v3 恒返回空列表，只能按原始作者的
// list_create_gid 走公开接口 /v2/get_other_list_file_nofilt。
func TestPlaylistSongsCollectedUsesCreatorGID(t *testing.T) {
	var got *http.Request
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		if r.URL.Path != "/v2/get_other_list_file_nofilt" {
			t.Errorf("路径 = %q", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, `{"status":1,"error_code":0,"data":{"count":566,"begin_idx":0,"songs":[
			{"fileid":1392,"hash":"HASH-C","name":"收藏曲","singerinfo":[{"name":"歌手丙","id":1}],
			 "album_id":"40112380","mixsongid":279810757,"timelen":212715,
			 "albuminfo":{"name":"灰色のサーガ","id":40112380}}
		]}}`)
	}))
	defer server.Close()

	c := playlistLoginClient(t, server.URL)
	collected := Playlist{
		ID:         "collection_3_42_11_0",
		ListID:     "11",
		Name:       "收藏的歌单",
		Own:        false,
		CreatorGID: "collection_3_25230245_24_0",
	}
	songs, hasMore, err := c.PlaylistSongs(context.Background(), collected, 1)
	if err != nil {
		t.Fatal(err)
	}
	if got.URL.Query().Get("global_collection_id") != "collection_3_25230245_24_0" {
		t.Errorf("global_collection_id = %q，应使用 CreatorGID", got.URL.Query().Get("global_collection_id"))
	}
	if got.Header.Get("x-router") != "pubsongs.kugou.com" {
		t.Errorf("x-router = %q", got.Header.Get("x-router"))
	}
	if got.URL.Query().Get("begin_idx") != "0" || got.URL.Query().Get("type") != "1" {
		t.Errorf("query = %v", got.URL.Query())
	}
	if len(songs) != 1 || songs[0].Title != "收藏曲" || songs[0].Hash != "HASH-C" {
		t.Fatalf("歌曲 = %+v", songs)
	}
	if songs[0].AudioID != "279810757" || songs[0].FileID != "1392" || songs[0].Album != "灰色のサーガ" {
		t.Errorf("歌曲映射 = %+v", songs[0])
	}
	if !hasMore {
		t.Error("count=566 时第 1 页应还有下一页")
	}

	// 第 2 页的 begin_idx 必须是 30（服务端按 begin_idx 偏移，page 只是回显）。
	if _, _, err := c.PlaylistSongs(context.Background(), collected, 2); err != nil {
		t.Fatal(err)
	}
	if got.URL.Query().Get("begin_idx") != "30" {
		t.Errorf("第 2 页 begin_idx = %q，期望 30", got.URL.Query().Get("begin_idx"))
	}
}

func TestPlaylistSongsRequiresListID(t *testing.T) {
	c := playlistLoginClient(t, "https://gateway.invalid")
	_, _, err := c.PlaylistSongs(context.Background(), Playlist{ID: "collection_3_42_1_1"}, 1)
	if err == nil || !strings.Contains(err.Error(), "listid") {
		t.Fatalf("错误 = %v", err)
	}
}

func TestPlaylistsRequiresLogin(t *testing.T) {
	c := testClient(t, "https://gateway.invalid")
	if _, err := c.Playlists(context.Background()); !errors.Is(err, ErrNotLoggedIn) {
		t.Fatalf("错误 = %v", err)
	}
}

func TestAddSongsRequestAndNoRetry(t *testing.T) {
	var body map[string]any
	var query map[string]string
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/cloudlist.service/v6/add_song" {
			t.Errorf("路径 = %q", r.URL.Path)
		}
		query = map[string]string{
			"last_time": r.URL.Query().Get("last_time"),
			"last_area": r.URL.Query().Get("last_area"),
			"userid":    r.URL.Query().Get("userid"),
			"token":     r.URL.Query().Get("token"),
		}
		body = playlistJSONMap(t, r)
		_, _ = io.WriteString(w, `{"status":1,"error_code":0,"data":[{"fileid":778899}]}`)
	}))
	defer server.Close()

	c := playlistLoginClient(t, server.URL)
	err := c.AddSongs(context.Background(), "2002", []Song{{
		Hash: "AbC", Title: "歌名", AlbumID: "54321", MixID: "123456",
	}})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("写请求次数 = %d，期望 1", calls)
	}
	wantQuery := map[string]string{
		"last_time": "1700000000",
		"last_area": "gztx",
		"userid":    "42",
		"token":     "TOKEN-X",
	}
	if fmt.Sprint(query) != fmt.Sprint(wantQuery) {
		t.Errorf("query = %v，期望 %v", query, wantQuery)
	}
	if body["userid"].(float64) != 42 || body["token"] != "TOKEN-X" ||
		body["listid"].(float64) != 2002 || body["list_ver"].(float64) != 0 ||
		body["type"].(float64) != 0 || body["slow_upload"].(float64) != 1 ||
		body["scene"] != "false;null" {
		t.Errorf("加歌请求体 = %v", body)
	}
	data, _ := body["data"].([]any)
	if len(data) != 1 {
		t.Fatalf("data = %v", body["data"])
	}
	item, _ := data[0].(map[string]any)
	if item["number"].(float64) != 1 || item["name"] != "歌名" || item["hash"] != "abc" ||
		item["size"].(float64) != 0 || item["sort"].(float64) != 0 || item["timelen"].(float64) != 0 ||
		item["bitrate"].(float64) != 0 || item["album_id"].(float64) != 54321 ||
		item["mixsongid"].(float64) != 123456 {
		t.Errorf("加歌 data[0] = %v", item)
	}

	c.SetSession("TOKEN-X", "42")
	if err := c.AddSongs(context.Background(), "2002", []Song{{Title: "无 hash"}}); err == nil {
		t.Error("缺少 hash 应报错")
	}
}

func TestAddSongsFailureClearsInvalidSession(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"status":0,"error_code":20017,"msg":"登录失效"}`)
	}))
	defer server.Close()

	c := playlistLoginClient(t, server.URL)
	err := c.AddSongs(context.Background(), "2002", []Song{{Hash: "abc", Title: "歌名"}})
	if !errors.Is(err, ErrNotLoggedIn) {
		t.Fatalf("错误 = %v，期望 ErrNotLoggedIn", err)
	}
	if c.Cookie().Token != "" || c.Cookie().UserID != "" {
		t.Fatalf("20017 后会话 = %+v", c.Cookie())
	}
}

func TestAddSongsWithoutStatusIsNotSuccess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"data":[{"fileid":1}]}`)
	}))
	defer server.Close()

	c := playlistLoginClient(t, server.URL)
	err := c.AddSongs(context.Background(), "2002", []Song{{Hash: "abc", Title: "歌名"}})
	if err == nil || !strings.Contains(err.Error(), "status") {
		t.Fatalf("错误 = %v，缺 status 应可辨为失败", err)
	}
}

func TestRemoveSongsRequestAndValidation(t *testing.T) {
	var body map[string]any
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/v4/delete_songs" {
			t.Errorf("路径 = %q", r.URL.Path)
		}
		if got := r.Header.Get("x-router"); got != "cloudlist.service.kugou.com" {
			t.Errorf("x-router = %q", got)
		}
		body = playlistJSONMap(t, r)
		_, _ = io.WriteString(w, `{"status":1,"error_code":0}`)
	}))
	defer server.Close()

	c := playlistLoginClient(t, server.URL)
	if err := c.RemoveSongs(context.Background(), "2002", []Song{{FileID: "778899", Title: "歌名"}}); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("写请求次数 = %d", calls)
	}
	if body["listid"].(float64) != 2002 || body["userid"].(float64) != 42 ||
		body["type"].(float64) != 0 || body["token"] != "TOKEN-X" || body["list_ver"].(float64) != 0 {
		t.Errorf("删歌请求体 = %v", body)
	}
	data, _ := body["data"].([]any)
	item, _ := data[0].(map[string]any)
	if item["fileid"].(float64) != 778899 {
		t.Errorf("删歌 data[0] = %v", item)
	}

	before := calls
	if err := c.RemoveSongs(context.Background(), "2002", []Song{{Title: "缺 fileid"}}); err == nil {
		t.Error("缺少 fileid 应报错")
	}
	if err := c.RemoveSongs(context.Background(), "2002", []Song{{FileID: "abc"}}); err == nil {
		t.Error("非数字 fileid 应报错")
	}
	if calls != before {
		t.Errorf("校验失败时不应发请求，calls %d -> %d", before, calls)
	}
}

func TestPlaylistDetailsMapsBatch(t *testing.T) {
	var body map[string]any
	var router string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v3/get_list_info" {
			t.Errorf("路径 = %q", r.URL.Path)
		}
		router = r.Header.Get("x-router")
		body = playlistJSONMap(t, r)
		_, _ = io.WriteString(w, `{"status":1,"error_code":0,"data":[
			{"listid":2002,"global_collection_id":"collection_3_42_2002_1","name":"我喜欢",
			 "count":10,"list_create_userid":42,"type":0,"pic":"http://img.example/p.jpg"}
		]}`)
	}))
	defer server.Close()

	c := playlistLoginClient(t, server.URL)
	lists, err := c.PlaylistDetails(context.Background(), []string{"collection_3_42_2002_1", "collection_3_42_2002_1"})
	if err != nil {
		t.Fatal(err)
	}
	if router != "pubsongs.kugou.com" {
		t.Errorf("x-router = %q", router)
	}
	if len(lists) != 1 {
		t.Fatalf("详情数 = %d", len(lists))
	}
	got := lists[0]
	if got.ID != "collection_3_42_2002_1" || got.ListID != "2002" || got.Name != "我喜欢" ||
		got.Count != 10 || !got.Own {
		t.Errorf("详情映射 = %+v", got)
	}
	data, _ := body["data"].([]any)
	if len(data) != 1 {
		t.Fatalf("data = %v（应按 id 去重）", body["data"])
	}
	item, _ := data[0].(map[string]any)
	if item["global_collection_id"] != "collection_3_42_2002_1" {
		t.Errorf("data[0] = %v", item)
	}
	if body["userid"].(float64) != 42 || body["token"] != "TOKEN-X" {
		t.Errorf("详情请求体 = %v", body)
	}
}

// 实网 /v3/get_list_info 与 /v7/get_all_list 的普通歌单带 musiclib_id=0（数字零），
// 不是缺失字段；按「非空即专辑」判断会把所有歌单都过滤掉（曾导致详情恒为 0 条）。
func TestPlaylistDetailsKeepsMusicLibIDZero(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"status":1,"error_code":0,"data":[
			{"listid":2,"global_collection_id":"collection_3_42_2_1","name":"我喜欢的音乐",
			 "count":215,"musiclib_id":0,"source":1,"type":0,"is_def":2,"list_create_userid":42},
			{"listid":9001,"global_collection_id":"collection_3_42_9001_1","name":"某专辑",
			 "count":9,"musiclib_id":5,"source":2,"type":1,"list_create_userid":42}
		]}`)
	}))
	defer server.Close()

	c := playlistLoginClient(t, server.URL)
	lists, err := c.PlaylistDetails(context.Background(), []string{"collection_3_42_2_1", "collection_3_42_9001_1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(lists) != 1 {
		t.Fatalf("详情数 = %d，期望 1（musiclib_id=0 的歌单保留，musiclib_id=5 的专辑过滤）", len(lists))
	}
	if lists[0].Name != "我喜欢的音乐" || lists[0].Count != 215 || lists[0].ListID != "2" {
		t.Errorf("详情映射 = %+v", lists[0])
	}
}

type playlistRetryTransport struct {
	calls int
}

func (t *playlistRetryTransport) RoundTrip(*http.Request) (*http.Response, error) {
	t.calls++
	return nil, errors.New("boom")
}

func TestPlaylistReadRetriesButWriteDoesNot(t *testing.T) {
	transport := &playlistRetryTransport{}
	cfg := DefaultConfig()
	cfg.BaseURL = "https://gateway.invalid"
	cfg.SignSalt = "testsalt"
	cfg.Device = testDevice()
	cfg.Now = func() time.Time { return time.Unix(1700000000, 0) }
	cfg.RetryBackoff = time.Millisecond
	cfg.Token = "TOKEN-X"
	cfg.UserID = "42"
	cfg.Transport = transport
	c, err := NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := c.Playlists(context.Background()); !errors.Is(err, ErrNetwork) {
		t.Fatalf("错误 = %v，期望 ErrNetwork", err)
	}
	if transport.calls != 3 {
		t.Fatalf("读请求网络错误尝试 %d 次，期望 1+2", transport.calls)
	}

	before := transport.calls
	if err := c.AddSongs(context.Background(), "2002", []Song{{Hash: "abc"}}); !errors.Is(err, ErrNetwork) {
		t.Fatalf("写错误 = %v，期望 ErrNetwork", err)
	}
	if transport.calls-before != 1 {
		t.Fatalf("写请求尝试 %d 次，期望 1（不重试）", transport.calls-before)
	}
}
