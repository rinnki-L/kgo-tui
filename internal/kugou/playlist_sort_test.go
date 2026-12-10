package kugou

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

// --- 歌单内曲目排序（/v1/modify_song_sort，云歌单加密）---

func TestSortPlaylistSongsCloudEncryption(t *testing.T) {
	key, publicPEM := playlistRSAKey(t)
	var gotBody map[string]any
	var gotQuery map[string][]string
	var gotRouter string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/modify_song_sort" {
			t.Errorf("路径 = %q", r.URL.Path)
		}
		gotQuery = r.URL.Query()
		gotRouter = r.Header.Get("x-router")
		if q := r.URL.Query(); q.Get("signature") != "" {
			t.Errorf("云歌单请求不应带普通 signature: %q", q.Get("signature"))
		}
		aesKey := playlistAESFromPortrait(t, key, r.URL.Query().Get("p"))
		raw, _ := io.ReadAll(r.Body)
		plain, err := cloudAESDecrypt(raw, aesKey)
		if err != nil {
			t.Fatalf("解密请求体: %v", err)
		}
		if err := json.Unmarshal(plain, &gotBody); err != nil {
			t.Fatalf("解析请求体 %s: %v", plain, err)
		}
		_, _ = w.Write(playlistEncryptResponse(t, playlistFixture(t, "playlist_sort_ok.json"), aesKey, false))
	}))
	defer server.Close()

	c := playlistManageClient(t, server.URL, publicPEM)
	order := []SongOrder{{FileID: "9002", Sort: 0}, {FileID: "9001", Sort: 1}, {FileID: "9003", Sort: 2}}
	result, err := c.SortPlaylistSongs(context.Background(), Playlist{ListID: "3003", Own: true}, 12, order)
	if err != nil {
		t.Fatal(err)
	}

	// 请求：云歌单 key 公式 + 概念版身份，不带普通签名。
	wantKey := MD5String("3116" + "testsalt" + "11440" + "1700000000")
	if gotQuery["key"][0] != wantKey {
		t.Errorf("云歌单 key = %q，期望 %q", gotQuery["key"][0], wantKey)
	}
	if gotQuery["appid"][0] != "3116" || gotQuery["clientver"][0] != "11440" || gotQuery["clienttime"][0] != "1700000000" {
		t.Errorf("query = %v", gotQuery)
	}
	if gotRouter != "cloudlist.service.kugou.com" {
		t.Errorf("x-router = %q", gotRouter)
	}

	// 明文载荷：listid / list_ver / type / data[{fileid,sort}]，顺序与入参一致。
	if gotBody["listid"].(float64) != 3003 || gotBody["list_ver"].(float64) != 12 || gotBody["type"].(float64) != 0 {
		t.Errorf("载荷头 = %v", gotBody)
	}
	items, ok := gotBody["data"].([]any)
	if !ok || len(items) != 3 {
		t.Fatalf("data = %#v", gotBody["data"])
	}
	for i, want := range []struct {
		fileID float64
		sort   float64
	}{{9002, 0}, {9001, 1}, {9003, 2}} {
		item := items[i].(map[string]any)
		if item["fileid"].(float64) != want.fileID || item["sort"].(float64) != want.sort {
			t.Errorf("data[%d] = %v，期望 fileid=%v sort=%v", i, item, want.fileID, want.sort)
		}
	}

	// 结果：读取新版本号与逐条结果。
	if result.ListVer != 13 || result.PreListVer != 12 || result.Count != 3 || result.Accepted != 3 {
		t.Errorf("排序结果 = %+v", result)
	}
	if len(result.Order) != 3 || result.Order[0].FileID != "9002" || result.Order[2].FileID != "9003" {
		t.Errorf("生效顺序 = %+v", result.Order)
	}
}

func TestSortPlaylistSongsCollectedUsesType1(t *testing.T) {
	key, publicPEM := playlistRSAKey(t)
	var gotBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		aesKey := playlistAESFromPortrait(t, key, r.URL.Query().Get("p"))
		raw, _ := io.ReadAll(r.Body)
		plain, err := cloudAESDecrypt(raw, aesKey)
		if err != nil {
			t.Fatalf("解密请求体: %v", err)
		}
		if err := json.Unmarshal(plain, &gotBody); err != nil {
			t.Fatalf("解析请求体: %v", err)
		}
		_, _ = w.Write(playlistEncryptResponse(t, playlistFixture(t, "playlist_sort_ok.json"), aesKey, false))
	}))
	defer server.Close()

	c := playlistManageClient(t, server.URL, publicPEM)
	_, err := c.SortPlaylistSongs(context.Background(), Playlist{ListID: "3003", Own: false}, 0,
		[]SongOrder{{FileID: "9001", Sort: 0}})
	if err != nil {
		t.Fatal(err)
	}
	if gotBody["type"].(float64) != 1 {
		t.Errorf("收藏歌单 type = %v，期望 1", gotBody["type"])
	}
}

func TestSortPlaylistSongsPartialRejectIsDefinitiveFailure(t *testing.T) {
	key, publicPEM := playlistRSAKey(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		aesKey := playlistAESFromPortrait(t, key, r.URL.Query().Get("p"))
		_, _ = w.Write(playlistEncryptResponse(t, playlistFixture(t, "playlist_sort_partial_reject.json"), aesKey, false))
	}))
	defer server.Close()

	c := playlistManageClient(t, server.URL, publicPEM)
	_, err := c.SortPlaylistSongs(context.Background(), Playlist{ListID: "3003", Own: true}, 12,
		[]SongOrder{{FileID: "9001", Sort: 0}, {FileID: "9002", Sort: 1}, {FileID: "9003", Sort: 2}})
	if !errors.Is(err, ErrPlaylistSortRejected) {
		t.Fatalf("错误 = %v，期望 ErrPlaylistSortRejected", err)
	}
	if errors.Is(err, ErrPlaylistWriteUnconfirmed) {
		t.Errorf("逐条拒绝是明确失败，不应归为无法确认: %v", err)
	}
	if !strings.Contains(err.Error(), "9002") {
		t.Errorf("错误应指出被拒绝的 fileid: %v", err)
	}
}

func TestSortPlaylistSongsCloudBizError(t *testing.T) {
	key, publicPEM := playlistRSAKey(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		aesKey := playlistAESFromPortrait(t, key, r.URL.Query().Get("p"))
		_, _ = w.Write(playlistEncryptResponse(t, playlistFixture(t, "playlist_cloud_biz_error.json"), aesKey, false))
	}))
	defer server.Close()

	c := playlistManageClient(t, server.URL, publicPEM)
	_, err := c.SortPlaylistSongs(context.Background(), Playlist{ListID: "3003", Own: true}, 12,
		[]SongOrder{{FileID: "9001", Sort: 0}})
	if err == nil || !strings.Contains(err.Error(), "签名或接口校验失败") {
		t.Fatalf("错误 = %v，期望业务错误分类", err)
	}
	if errors.Is(err, ErrPlaylistWriteUnconfirmed) {
		t.Errorf("业务失败不应归为无法确认: %v", err)
	}
}

func TestSortPlaylistSongsUnparseableResponseIsUnconfirmed(t *testing.T) {
	key, publicPEM := playlistRSAKey(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		aesKey := playlistAESFromPortrait(t, key, r.URL.Query().Get("p"))
		_, _ = w.Write(playlistEncryptResponse(t, []byte(`not-json`), aesKey, false))
	}))
	defer server.Close()

	c := playlistManageClient(t, server.URL, publicPEM)
	_, err := c.SortPlaylistSongs(context.Background(), Playlist{ListID: "3003", Own: true}, 12,
		[]SongOrder{{FileID: "9001", Sort: 0}})
	if !errors.Is(err, ErrPlaylistWriteUnconfirmed) {
		t.Fatalf("错误 = %v，期望 ErrPlaylistWriteUnconfirmed", err)
	}
}

func TestSortPlaylistSongsMissingStatusIsUnconfirmed(t *testing.T) {
	key, publicPEM := playlistRSAKey(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		aesKey := playlistAESFromPortrait(t, key, r.URL.Query().Get("p"))
		_, _ = w.Write(playlistEncryptResponse(t, []byte(`{"data":{"list_ver":13}}`), aesKey, false))
	}))
	defer server.Close()

	c := playlistManageClient(t, server.URL, publicPEM)
	_, err := c.SortPlaylistSongs(context.Background(), Playlist{ListID: "3003", Own: true}, 12,
		[]SongOrder{{FileID: "9001", Sort: 0}})
	if !errors.Is(err, ErrPlaylistWriteUnconfirmed) {
		t.Fatalf("错误 = %v，期望 ErrPlaylistWriteUnconfirmed", err)
	}
}

func TestSortPlaylistSongsRejectsIncompleteOrderWithoutNetwork(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("非法顺序不应发请求")
	}))
	defer server.Close()

	c := playlistManageClient(t, server.URL, "")
	cases := map[string][]SongOrder{
		"空顺序":        nil,
		"缺 fileid":   {{FileID: "", Sort: 0}},
		"fileid 重复":  {{FileID: "9001", Sort: 0}, {FileID: "9001", Sort: 1}},
		"位置重复":       {{FileID: "9001", Sort: 0}, {FileID: "9002", Sort: 0}},
		"位置越界":       {{FileID: "9001", Sort: 0}, {FileID: "9002", Sort: 5}},
		"非数字 fileid": {{FileID: "abc", Sort: 0}},
	}
	for name, order := range cases {
		if _, err := c.SortPlaylistSongs(context.Background(), Playlist{ListID: "3003", Own: true}, 1, order); err == nil {
			t.Errorf("%s: 期望错误", name)
		}
	}
}

func TestSortPlaylistSongsDoesNotRetryWrite(t *testing.T) {
	_, publicPEM := playlistRSAKey(t)
	var attempts int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&attempts, 1)
		// 写请求只发一次：服务端返回 500 也不重试。
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"status":0,"error_code":20006}`))
	}))
	defer server.Close()

	c := playlistManageClient(t, server.URL, publicPEM)
	_, err := c.SortPlaylistSongs(context.Background(), Playlist{ListID: "3003", Own: true}, 12,
		[]SongOrder{{FileID: "9001", Sort: 0}})
	if err == nil {
		t.Fatal("期望错误")
	}
	if got := atomic.LoadInt32(&attempts); got != 1 {
		t.Errorf("请求次数 = %d，写操作不应重试", got)
	}
}

func TestSortPlaylistSongsRequiresListIDAndLogin(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("缺少前置条件时不应发请求")
	}))
	defer server.Close()

	c := playlistManageClient(t, server.URL, "")
	if _, err := c.SortPlaylistSongs(context.Background(), Playlist{Own: true}, 0, []SongOrder{{FileID: "1", Sort: 0}}); err == nil || !strings.Contains(err.Error(), "listid") {
		t.Errorf("缺少 listid 错误 = %v", err)
	}

	loggedOut := testClient(t, server.URL)
	if _, err := loggedOut.SortPlaylistSongs(context.Background(), Playlist{ListID: "1", Own: true}, 0, []SongOrder{{FileID: "1", Sort: 0}}); !errors.Is(err, ErrNotLoggedIn) {
		t.Errorf("未登录错误 = %v", err)
	}
	if _, err := loggedOut.PlaylistSortState(context.Background(), Playlist{ListID: "1", Own: true}); !errors.Is(err, ErrNotLoggedIn) {
		t.Errorf("读取排序状态未登录错误 = %v", err)
	}
}

// --- 读取排序状态（只读，/v4/get_list_all_file_v3）---

func TestPlaylistSortStateReadsListVerAndOrdersBySort(t *testing.T) {
	var gotBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v4/get_list_all_file_v3" {
			t.Errorf("路径 = %q", r.URL.Path)
		}
		if r.Method != http.MethodPost {
			t.Errorf("方法 = %q", r.Method)
		}
		if r.Header.Get("x-router") != "cloudlist.service.kugou.com" {
			t.Errorf("x-router = %q", r.Header.Get("x-router"))
		}
		gotBody = playlistJSONMap(t, r)
		_, _ = w.Write(playlistFixture(t, "playlist_sort_state.json"))
	}))
	defer server.Close()

	c := playlistLoginClient(t, server.URL)
	state, err := c.PlaylistSortState(context.Background(), Playlist{ListID: "3003", Own: true})
	if err != nil {
		t.Fatal(err)
	}
	if gotBody["listid"].(float64) != 3003 || gotBody["type"].(float64) != 0 || gotBody["token"] != "TOKEN-X" {
		t.Errorf("请求体 = %v", gotBody)
	}
	if state.ListVer != 7 {
		t.Errorf("ListVer = %d，期望 7", state.ListVer)
	}
	// fixture 故意乱序（2,0,1），应按 sort 升序归一化成 0..n-1。
	want := []SongOrder{{FileID: "9001", Sort: 0}, {FileID: "9002", Sort: 1}, {FileID: "9003", Sort: 2}}
	if len(state.Order) != len(want) {
		t.Fatalf("顺序 = %+v", state.Order)
	}
	for i := range want {
		if state.Order[i] != want[i] {
			t.Errorf("Order[%d] = %+v，期望 %+v", i, state.Order[i], want[i])
		}
	}
}

func TestPlaylistSortStateRejectsCollectedPlaylist(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("收藏歌单不应发请求")
	}))
	defer server.Close()

	c := playlistLoginClient(t, server.URL)
	_, err := c.PlaylistSortState(context.Background(), Playlist{ListID: "3003", Own: false})
	if err == nil || !strings.Contains(err.Error(), "自建歌单") {
		t.Fatalf("错误 = %v，期望拒绝收藏歌单", err)
	}
}

func TestPlaylistSortStateRejectsMissingFileID(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(playlistFixture(t, "playlist_sort_state_missing_fileid.json"))
	}))
	defer server.Close()

	c := playlistLoginClient(t, server.URL)
	_, err := c.PlaylistSortState(context.Background(), Playlist{ListID: "3003", Own: true})
	if err == nil || !strings.Contains(err.Error(), "缺少 fileid") {
		t.Fatalf("错误 = %v，期望拒绝不完整顺序", err)
	}
}

func TestPlaylistSortStateRejectsTruncatedPagination(t *testing.T) {
	// 每页都满 300 首且 total 很大，达到分页上限仍未取全：必须拒绝。
	page := make([]string, 0, playlistSongPageSize)
	for i := 0; i < playlistSongPageSize; i++ {
		page = append(page, `{"fileid":`+strconv.Itoa(100000+i)+`,"sort":`+strconv.Itoa(i)+`}`)
	}
	body := `{"status":1,"error_code":0,"data":{"count":9999,"list_ver":1,"info":[` + strings.Join(page, ",") + `]}}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()

	c := playlistLoginClient(t, server.URL)
	_, err := c.PlaylistSortState(context.Background(), Playlist{ListID: "3003", Own: true})
	if err == nil || !strings.Contains(err.Error(), "上限") {
		t.Fatalf("错误 = %v，期望拒绝被截断的分页", err)
	}
}

func TestPlaylistSortStateEmptyPlaylistIsError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(playlistFixture(t, "playlist_sort_state_empty.json"))
	}))
	defer server.Close()

	c := playlistLoginClient(t, server.URL)
	_, err := c.PlaylistSortState(context.Background(), Playlist{ListID: "3003", Own: true})
	if err == nil || !strings.Contains(err.Error(), "fileid") {
		t.Fatalf("错误 = %v，期望空歌单错误", err)
	}
}

// --- 单次移动 = 本地整表重排后提交 ---

func TestMovePlaylistSongReordersWholeList(t *testing.T) {
	key, publicPEM := playlistRSAKey(t)
	var gotBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		aesKey := playlistAESFromPortrait(t, key, r.URL.Query().Get("p"))
		raw, _ := io.ReadAll(r.Body)
		plain, err := cloudAESDecrypt(raw, aesKey)
		if err != nil {
			t.Fatalf("解密请求体: %v", err)
		}
		if err := json.Unmarshal(plain, &gotBody); err != nil {
			t.Fatalf("解析请求体: %v", err)
		}
		_, _ = w.Write(playlistEncryptResponse(t, playlistFixture(t, "playlist_sort_ok.json"), aesKey, false))
	}))
	defer server.Close()

	c := playlistManageClient(t, server.URL, publicPEM)
	order := []SongOrder{{FileID: "9001", Sort: 0}, {FileID: "9002", Sort: 1}, {FileID: "9003", Sort: 2}}
	// 把第 0 首移到末尾：9002,9003,9001。
	result, err := c.MovePlaylistSong(context.Background(), Playlist{ListID: "3003", Own: true}, 12, order, 0, 2)
	if err != nil {
		t.Fatal(err)
	}
	items := gotBody["data"].([]any)
	wantIDs := []float64{9002, 9003, 9001}
	if len(items) != 3 {
		t.Fatalf("data = %v", items)
	}
	for i, want := range wantIDs {
		item := items[i].(map[string]any)
		if item["fileid"].(float64) != want || item["sort"].(float64) != float64(i) {
			t.Errorf("data[%d] = %v，期望 fileid=%v sort=%d", i, item, want, i)
		}
	}
	if gotBody["list_ver"].(float64) != 12 {
		t.Errorf("list_ver = %v", gotBody["list_ver"])
	}
	if len(result.Order) != 3 || result.Order[0].FileID != "9002" || result.Order[2].FileID != "9001" {
		t.Errorf("返回顺序 = %+v", result.Order)
	}
	// 入参切片不能被就地修改。
	if order[0].FileID != "9001" || order[0].Sort != 0 {
		t.Errorf("入参顺序被修改: %+v", order)
	}
}

func TestMovePlaylistSongSamePositionNoRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("位置未变化时不应发请求")
	}))
	defer server.Close()

	c := playlistManageClient(t, server.URL, "")
	order := []SongOrder{{FileID: "9001", Sort: 0}, {FileID: "9002", Sort: 1}}
	result, err := c.MovePlaylistSong(context.Background(), Playlist{ListID: "3003", Own: true}, 0, order, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Order) != 2 || result.Order[1].FileID != "9002" {
		t.Errorf("顺序 = %+v", result.Order)
	}
}

func TestMovePlaylistSongRejectsOutOfRange(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("越界位置不应发请求")
	}))
	defer server.Close()

	c := playlistManageClient(t, server.URL, "")
	order := []SongOrder{{FileID: "9001", Sort: 0}, {FileID: "9002", Sort: 1}}
	if _, err := c.MovePlaylistSong(context.Background(), Playlist{ListID: "3003", Own: true}, 0, order, -1, 0); err == nil {
		t.Error("负起点期望错误")
	}
	if _, err := c.MovePlaylistSong(context.Background(), Playlist{ListID: "3003", Own: true}, 0, order, 0, 5); err == nil {
		t.Error("越界终点期望错误")
	}
	if _, err := c.MovePlaylistSong(context.Background(), Playlist{ListID: "3003", Own: true}, 0, nil, 0, 0); err == nil {
		t.Error("空顺序期望错误")
	}
}
