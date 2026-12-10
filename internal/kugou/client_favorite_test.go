package kugou

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type favoriteCapture struct {
	mu       sync.Mutex
	addBody  map[string]any
	delBody  map[string]any
	track    map[string]any
	addCalls int
	delCalls int
	trkCalls int
}

func TestFavoriteAddsAndRemovesThroughLikePlaylist(t *testing.T) {
	var got favoriteCapture
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v7/get_all_list":
			if got := r.Header.Get("x-router"); got != "cloudlist.service.kugou.com" {
				t.Errorf("get_all_list x-router = %q", got)
			}
			_, _ = io.WriteString(w, `{"status":1,"error_code":0,"data":{"info":[
				{"listid":1001,"name":"自建歌单","count":2,"list_create_userid":42,"type":0},
				{"listid":2002,"name":"我喜欢","count":1,"is_def":1,"list_create_userid":42,"type":0}
			]}}`)
		case "/cloudlist.service/v6/add_song":
			got.mu.Lock()
			got.addCalls++
			got.addBody = playlistJSONMap(t, r)
			got.mu.Unlock()
			_, _ = io.WriteString(w, `{"status":1,"error_code":0,"data":[{"fileid":778899}]}`)
		case "/v4/get_list_all_file_v3":
			got.mu.Lock()
			got.trkCalls++
			got.track = playlistJSONMap(t, r)
			got.mu.Unlock()
			_, _ = io.WriteString(w, `{"status":1,"error_code":0,"data":{"info":[
				{"hash":"AABBCCDD","fileid":665544}
			]}}`)
		case "/v4/delete_songs":
			got.mu.Lock()
			got.delCalls++
			got.delBody = playlistJSONMap(t, r)
			got.mu.Unlock()
			_, _ = io.WriteString(w, `{"status":1,"error_code":0}`)
		default:
			t.Errorf("未知路径 %q", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	c := playlistLoginClient(t, server.URL)
	ctx := context.Background()

	// 收藏：走 add_song 加到「我喜欢」，AudioID 作为 MixID 的回落。
	song := Song{Hash: "AABBCCDD", Title: "测试歌曲", AlbumID: "54321", AudioID: "123456"}
	if err := c.Favorite(ctx, song, true); err != nil {
		t.Fatal(err)
	}
	if got.addCalls != 1 {
		t.Fatalf("add 次数 = %d", got.addCalls)
	}
	if got.addBody["listid"].(float64) != 2002 || got.addBody["type"].(float64) != 0 {
		t.Errorf("加歌请求体 = %v", got.addBody)
	}
	data, _ := got.addBody["data"].([]any)
	item, _ := data[0].(map[string]any)
	if item["hash"] != "aabbccdd" || item["name"] != "测试歌曲" ||
		item["album_id"].(float64) != 54321 || item["mixsongid"].(float64) != 123456 {
		t.Errorf("加歌 data[0] = %v", item)
	}

	// 取消收藏：已有 fileid 时直接 delete_songs，不再拉歌曲列表。
	if err := c.Favorite(ctx, Song{Hash: "AABBCCDD", FileID: "778899", Title: "测试歌曲"}, false); err != nil {
		t.Fatal(err)
	}
	if got.delCalls != 1 {
		t.Fatalf("delete 次数 = %d", got.delCalls)
	}
	if got.trkCalls != 0 {
		t.Errorf("已有 fileid 时不应拉歌曲列表，trkCalls = %d", got.trkCalls)
	}
	delData, _ := got.delBody["data"].([]any)
	if got.delBody["listid"].(float64) != 2002 || delData[0].(map[string]any)["fileid"].(float64) != 778899 {
		t.Errorf("删歌请求体 = %v", got.delBody)
	}

	// 取消收藏：缺少 fileid 时从「我喜欢」按 hash 定位。
	if err := c.Favorite(ctx, Song{Hash: "aabbccdd"}, false); err != nil {
		t.Fatal(err)
	}
	if got.trkCalls != 1 {
		t.Fatalf("trkCalls = %d，期望 1", got.trkCalls)
	}
	if got.track["listid"].(float64) != 2002 || got.track["type"].(float64) != 0 {
		t.Errorf("定位歌曲请求体 = %v", got.track)
	}
	delData, _ = got.delBody["data"].([]any)
	if got.delCalls != 2 || delData[0].(map[string]any)["fileid"].(float64) != 665544 {
		t.Errorf("按 hash 定位后删歌 = %v", got.delBody)
	}

	// 不在「我喜欢」里：目标状态已成立，按成功处理且不发删除。
	if err := c.Favorite(ctx, Song{Hash: "not-found"}, false); err != nil {
		t.Fatal(err)
	}
	if got.delCalls != 2 {
		t.Errorf("未命中时不应发删除，delCalls = %d", got.delCalls)
	}
}

func TestFavoriteWithoutLikePlaylistReturnsReadableError(t *testing.T) {
	addCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v7/get_all_list" {
			_, _ = io.WriteString(w, `{"status":1,"error_code":0,"data":{"info":[
				{"listid":1001,"name":"自建歌单","count":2,"list_create_userid":42,"type":0}
			]}}`)
			return
		}
		addCalls++
		http.NotFound(w, r)
	}))
	defer server.Close()

	c := playlistLoginClient(t, server.URL)
	err := c.Favorite(context.Background(), Song{Hash: "abc"}, true)
	if err == nil || !strings.Contains(err.Error(), "我喜欢") {
		t.Fatalf("错误 = %v，应提示找不到「我喜欢」", err)
	}
	if addCalls != 0 {
		t.Errorf("未定位歌单时不应发加歌请求，calls = %d", addCalls)
	}
}

func TestFavoriteRequiresLogin(t *testing.T) {
	c := testClient(t, "https://gateway.invalid")
	if err := c.Favorite(context.Background(), Song{Hash: "abc"}, true); !errors.Is(err, ErrNotLoggedIn) {
		t.Fatalf("错误 = %v", err)
	}
}

func TestFavoriteNameScore(t *testing.T) {
	cases := []struct {
		name string
		want int
	}{
		{"我喜欢", 1000},
		{"我喜欢的音乐", 800},
		{"默认收藏", 500},
		{"我的默认收藏", 300},
		{"红心", 200},
		{"自建歌单", -1},
	}
	for _, tc := range cases {
		if got := favoriteNameScore(tc.name); got != tc.want {
			t.Errorf("favoriteNameScore(%q) = %d，期望 %d", tc.name, got, tc.want)
		}
	}
}
