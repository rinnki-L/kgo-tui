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

func TestSearchSuggest(t *testing.T) {
	var got *http.Request
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		_, _ = w.Write(fixture(t, "search_tip.json"))
	}))
	defer server.Close()

	hints, err := testClient(t, server.URL).SearchSuggest(context.Background(), " 示例 ", 0)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil {
		t.Fatal("未捕获请求")
	}
	if got.URL.Path != "/v2/getSearchTip" {
		t.Errorf("路径 = %q", got.URL.Path)
	}
	if got.Header.Get("x-router") != "searchtip.kugou.com" {
		t.Errorf("x-router = %q", got.Header.Get("x-router"))
	}
	q := got.URL.Query()
	if q.Get("keyword") != "示例" || q.Get("MusicTipCount") != "10" ||
		q.Get("AlbumTipCount") != "10" || q.Get("CorrectTipCount") != "10" ||
		q.Get("MVTipCount") != "10" || q.Get("radiotip") != "1" {
		t.Errorf("参数 = %v", q)
	}
	want := []string{"示例关键词一", "示例关键词二", "示例关键词三"}
	if len(hints) != len(want) {
		t.Fatalf("建议 = %v，期望 %v", hints, want)
	}
	for i := range want {
		if hints[i] != want[i] {
			t.Fatalf("建议 = %v，期望 %v", hints, want)
		}
	}
}

func TestSearchSuggestEmptyKeywordSkipsRequest(t *testing.T) {
	var attempts int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&attempts, 1)
		_, _ = io.WriteString(w, `{"status":1,"data":[]}`)
	}))
	defer server.Close()

	hints, err := testClient(t, server.URL).SearchSuggest(context.Background(), "   ", 0)
	if err != nil {
		t.Fatal(err)
	}
	if hints == nil || len(hints) != 0 {
		t.Fatalf("空关键词应返回非 nil 空切片，得到 %#v", hints)
	}
	if atomic.LoadInt32(&attempts) != 0 {
		t.Fatalf("空关键词不应发请求，实际 %d 次", attempts)
	}
}

func TestHotSearches(t *testing.T) {
	var got *http.Request
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		_, _ = w.Write(fixture(t, "search_hot.json"))
	}))
	defer server.Close()

	groups, err := testClient(t, server.URL).HotSearches(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.URL.Path != "/api/v3/search/hot_tab" {
		t.Errorf("路径 = %q", got.URL.Path)
	}
	if got.Header.Get("x-router") != "msearch.kugou.com" {
		t.Errorf("x-router = %q", got.Header.Get("x-router"))
	}
	q := got.URL.Query()
	if q.Get("navid") != "1" || q.Get("plat") != "2" {
		t.Errorf("参数 = %v", q)
	}
	if len(groups) != 2 || groups[0].Name != "热搜榜" || groups[1].Name != "话题榜" {
		t.Fatalf("分组 = %+v", groups)
	}
	if len(groups[0].Words) != 3 || groups[0].Words[0].Rank != 1 ||
		groups[0].Words[0].Keyword != "示例热搜一" || groups[0].Words[2].Rank != 3 ||
		groups[0].Words[2].Keyword != "示例热搜三" {
		t.Errorf("热搜词 = %+v", groups[0].Words)
	}
}

func TestDecodeHotKeywordsPlainStrings(t *testing.T) {
	words, err := decodeHotKeywords([]byte(`["甲","乙"]`))
	if err != nil {
		t.Fatal(err)
	}
	if len(words) != 2 || words[0].Rank != 1 || words[1].Keyword != "乙" {
		t.Fatalf("关键词 = %+v", words)
	}
}

func TestSearchAlbums(t *testing.T) {
	var got *http.Request
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		_, _ = w.Write(fixture(t, "search_album.json"))
	}))
	defer server.Close()

	albums, hasMore, err := testClient(t, server.URL).SearchAlbums(context.Background(), "示例", 1, AlbumSearchSortNew)
	if err != nil {
		t.Fatal(err)
	}
	if got.URL.Path != "/v1/search/album" || got.Header.Get("x-router") != "complexsearch.kugou.com" {
		t.Errorf("请求 = %s router %q", got.URL.Path, got.Header.Get("x-router"))
	}
	q := got.URL.Query()
	if q.Get("keyword") != "示例" || q.Get("page") != "1" || q.Get("pagesize") != "20" ||
		q.Get("category") != "1" || q.Get("sorttype") != "1" || q.Get("clientver") != "201" {
		t.Errorf("参数 = %v（clientver 应覆盖为 201）", q)
	}
	if len(albums) != 2 || !hasMore {
		t.Fatalf("专辑数/hasMore = %d/%v", len(albums), hasMore)
	}
	first := albums[0]
	if first.ID != "7001" || first.Name != "示例专辑甲" || first.SongCount != 12 {
		t.Errorf("首个专辑 = %+v", first)
	}
	if len(first.Artists) != 2 || first.Artists[0] != "示例歌手一" || first.Artists[1] != "示例歌手二" {
		t.Errorf("歌手 = %v", first.Artists)
	}
	if len(first.ArtistIDs) != 2 || first.ArtistIDs[0] != "8001" || first.ArtistIDs[1] != "8002" {
		t.Errorf("歌手 ID = %v", first.ArtistIDs)
	}
}

func TestSearchArtists(t *testing.T) {
	var got *http.Request
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		_, _ = w.Write(fixture(t, "search_author.json"))
	}))
	defer server.Close()

	artists, hasMore, err := testClient(t, server.URL).SearchArtists(context.Background(), "示例", 1)
	if err != nil {
		t.Fatal(err)
	}
	if got.URL.Path != "/v1/search/author" || got.Header.Get("x-router") != "complexsearch.kugou.com" {
		t.Errorf("请求 = %s router %q", got.URL.Path, got.Header.Get("x-router"))
	}
	q := got.URL.Query()
	if q.Get("keyword") != "示例" || q.Get("page") != "1" || q.Get("pagesize") != "30" ||
		q.Get("albumhide") != "0" || q.Get("nocollect") != "0" || q.Get("platform") != "AndroidFilter" {
		t.Errorf("参数 = %v", q)
	}
	if q.Get("clientver") == "201" {
		t.Errorf("歌手搜索不强制 clientver=201，实际 %q", q.Get("clientver"))
	}
	if len(artists) != 2 || hasMore {
		t.Fatalf("歌手数/hasMore = %d/%v", len(artists), hasMore)
	}
	if artists[0].ID != "9001" || artists[0].Name != "示例歌手甲" ||
		artists[0].AvatarURL != "https://imge.kugou.com/avatar/9001.jpg" || artists[0].FansCount != 12345 {
		t.Errorf("首个歌手 = %+v", artists[0])
	}
}

func TestComplexSearch(t *testing.T) {
	var got *http.Request
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		_, _ = w.Write(fixture(t, "search_complex.json"))
	}))
	defer server.Close()

	result, err := testClient(t, server.URL).ComplexSearch(context.Background(), "示例", 1)
	if err != nil {
		t.Fatal(err)
	}
	if got.URL.Path != "/v6/search/complex" || got.Header.Get("x-router") != "complexsearch.kugou.com" {
		t.Errorf("请求 = %s router %q", got.URL.Path, got.Header.Get("x-router"))
	}
	q := got.URL.Query()
	if q.Get("keyword") != "示例" || q.Get("page") != "1" || q.Get("pagesize") != "30" ||
		q.Get("platform") != "AndroidFilter" || q.Get("cursor") != "0" {
		t.Errorf("参数 = %v", q)
	}
	if len(result.Sections) != 6 {
		t.Fatalf("分区数 = %d", len(result.Sections))
	}

	songs, ok := result.Section("song")
	if !ok || songs.Total != 1 || len(songs.Songs) != 1 {
		t.Fatalf("歌曲分区 = %+v ok=%v", songs, ok)
	}
	if songs.Songs[0].Title != "示例综合歌曲" || songs.Songs[0].MixID != "9101" ||
		songs.Songs[0].MaxQuality != QualityFLAC {
		t.Errorf("综合歌曲 = %+v", songs.Songs[0])
	}

	albums, ok := result.Section("album")
	if !ok || len(albums.Albums) != 1 || albums.Albums[0].ID != "7001" {
		t.Fatalf("专辑分区 = %+v ok=%v", albums, ok)
	}

	artists, ok := result.Section("author")
	if !ok || len(artists.Artists) != 1 || artists.Artists[0].Name != "示例歌手一" {
		t.Fatalf("歌手分区 = %+v ok=%v", artists, ok)
	}

	playlists, ok := result.Section("collect")
	if !ok || len(playlists.Playlists) != 1 || playlists.Playlists[0].ID != "g-501" ||
		playlists.Playlists[0].Count != 321 {
		t.Fatalf("歌单分区 = %+v ok=%v", playlists, ok)
	}

	mv, ok := result.Section("mv")
	if !ok || len(mv.Raw) != 1 || len(mv.Songs) != 0 {
		t.Fatalf("未建模分区应保留原始行，得到 %+v ok=%v", mv, ok)
	}
}

func TestSearchExtEmptyResults(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/search/album", "/v1/search/author":
			_, _ = io.WriteString(w, `{"status":1,"error_code":0,"data":{"total":0,"lists":[]}}`)
		case "/v6/search/complex":
			_, _ = io.WriteString(w, `{"status":1,"error_code":0,"data":{"total":0,"lists":[]}}`)
		case "/api/v3/search/hot_tab":
			_, _ = io.WriteString(w, `{"status":1,"error_code":0,"data":{"list":[]}}`)
		default:
			_, _ = io.WriteString(w, `{"status":1,"error_code":0,"data":[]}`)
		}
	}))
	defer server.Close()
	c := testClient(t, server.URL)

	albums, more, err := c.SearchAlbums(context.Background(), "无结果", 1, AlbumSearchSortAll)
	if err != nil || albums == nil || len(albums) != 0 || more {
		t.Fatalf("空专辑 = %#v/%v/%v", albums, more, err)
	}
	artists, more, err := c.SearchArtists(context.Background(), "无结果", 1)
	if err != nil || artists == nil || len(artists) != 0 || more {
		t.Fatalf("空歌手 = %#v/%v/%v", artists, more, err)
	}
	result, err := c.ComplexSearch(context.Background(), "无结果", 1)
	if err != nil || result.Sections == nil || len(result.Sections) != 0 {
		t.Fatalf("空综合 = %#v/%v", result, err)
	}
	hints, err := c.SearchSuggest(context.Background(), "无结果", 0)
	if err != nil || hints == nil || len(hints) != 0 {
		t.Fatalf("空建议 = %#v/%v", hints, err)
	}
	groups, err := c.HotSearches(context.Background())
	if err != nil || groups == nil || len(groups) != 0 {
		t.Fatalf("空热搜 = %#v/%v", groups, err)
	}
}

func TestSearchExtEmptyKeywordSkipsRequest(t *testing.T) {
	var attempts int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&attempts, 1)
		_, _ = io.WriteString(w, `{"status":1,"data":{}}`)
	}))
	defer server.Close()
	c := testClient(t, server.URL)

	if _, _, err := c.SearchAlbums(context.Background(), "  ", 1, AlbumSearchSortAll); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.SearchArtists(context.Background(), "", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ComplexSearch(context.Background(), "", 1); err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt32(&attempts); got != 0 {
		t.Fatalf("空关键词不应发请求，实际 %d 次", got)
	}
}

func TestSearchExtErrors(t *testing.T) {
	t.Run("业务错误分类", func(t *testing.T) {
		server := serveFixture(t, "error_not_logged_in.json", nil)
		defer server.Close()

		_, _, err := testClient(t, server.URL).SearchAlbums(context.Background(), "示例", 1, AlbumSearchSortAll)
		if !errors.Is(err, ErrNotLoggedIn) {
			t.Fatalf("错误 = %v，期望包装 ErrNotLoggedIn", err)
		}
	})

	t.Run("429 保持可读", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, "rate limited")
		}))
		defer server.Close()

		_, _, err := testClient(t, server.URL).SearchArtists(context.Background(), "示例", 1)
		if !errors.Is(err, ErrNetwork) {
			t.Fatalf("错误 = %v，期望包装 ErrNetwork", err)
		}
		if !strings.Contains(err.Error(), "429") || !strings.Contains(err.Error(), "请求过于频繁") {
			t.Fatalf("429 错误应可读，得到 %v", err)
		}
	})
}

func TestSearchAlbumsRetriesOnNetworkError(t *testing.T) {
	tr := &flakyTransport{failures: 2, body: string(fixture(t, "search_album.json"))}
	c := testClient(t, "https://gateway.invalid")
	c.http = &http.Client{Transport: tr}

	albums, _, err := c.SearchAlbums(context.Background(), "示例", 1, AlbumSearchSortAll)
	if err != nil {
		t.Fatalf("两次网络错误后应重试成功: %v", err)
	}
	if len(albums) != 2 {
		t.Fatalf("专辑数 = %d", len(albums))
	}
	if got := atomic.LoadInt32(&tr.attempts); got != 3 {
		t.Fatalf("请求次数 = %d，期望 3（1 次 + 2 次重试）", got)
	}
}
