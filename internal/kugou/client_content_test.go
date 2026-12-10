package kugou

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("读取 fixture %s: %v", name, err)
	}
	return data
}

func contentClient(t *testing.T, baseURL string) *Client {
	t.Helper()
	c := testClient(t, baseURL)
	c.cfg.SignKeySalt = "testkeysalt"
	return c
}

func serveFixture(t *testing.T, fixtureName string, got *http.Request) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got != nil {
			*got = *r.Clone(context.Background())
		}
		_, _ = w.Write(fixture(t, fixtureName))
	}))
}

func TestDailySongsMapping(t *testing.T) {
	var got http.Request
	server := serveFixture(t, "daily_songs.json", &got)
	defer server.Close()

	c := testClient(t, server.URL)
	songs, err := c.DailySongs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.Method != http.MethodPost {
		t.Errorf("方法 = %s，期望 POST", got.Method)
	}
	if got.URL.Path != "/everyday_song_recommend" {
		t.Errorf("路径 = %q", got.URL.Path)
	}
	if got.URL.Query().Get("platform") != "ios" {
		t.Errorf("platform = %q，期望 ios", got.URL.Query().Get("platform"))
	}
	if got.URL.Query().Get("signature") == "" {
		t.Error("每日推荐请求缺少 signature")
	}
	if len(songs) != 3 {
		t.Fatalf("歌曲数 = %d，期望 3", len(songs))
	}

	first := songs[0]
	if first.Hash != "0123456789abcdef0123456789abcdef" {
		t.Errorf("Hash = %q", first.Hash)
	}
	if first.Title != "夜色落在窗台" || first.Album != "示例专辑" {
		t.Errorf("标题/专辑 = %q / %q", first.Title, first.Album)
	}
	if first.AlbumID != "3001" || first.AudioID != "2001" || first.MixID != "2001" {
		t.Errorf("id 映射 = album=%q audio=%q mix=%q", first.AlbumID, first.AudioID, first.MixID)
	}
	if first.Duration != 215*time.Second {
		t.Errorf("时长 = %v，期望 215s（毫秒字段应折算）", first.Duration)
	}
	if len(first.Artists) != 1 || first.Artists[0] != "示例歌手" {
		t.Errorf("歌手 = %v", first.Artists)
	}
	if first.CoverURL != "https://imge.kugou.com/stdmusic/240/示例封面一.jpg" {
		t.Errorf("封面 = %q（{size} 应替换）", first.CoverURL)
	}
	if first.MaxQuality != QualityFLAC {
		t.Errorf("MaxQuality = %d，期望 FLAC", first.MaxQuality)
	}

	second := songs[1]
	if second.Duration != 182*time.Second {
		t.Errorf("字符串时长 = %v，期望 182s", second.Duration)
	}
	if second.MaxQuality != Quality128 {
		t.Errorf("无高音质时应为 128，得到 %d", second.MaxQuality)
	}
	if third := songs[2]; third.MaxQuality != QualityHiRes || third.CoverURL != "https://imge.kugou.com/stdmusic/240/示例封面三.jpg" {
		t.Errorf("第三首映射 = quality %d cover %q", third.MaxQuality, third.CoverURL)
	}
}

func TestDailySongsEmptyObject(t *testing.T) {
	server := serveFixture(t, "daily_songs_empty.json", nil)
	defer server.Close()

	songs, err := testClient(t, server.URL).DailySongs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if songs == nil || len(songs) != 0 {
		t.Fatalf("空 song_list 应返回空切片，得到 %#v", songs)
	}
}

func TestSearchSongsAndPagination(t *testing.T) {
	var got http.Request
	server := serveFixture(t, "search_song_page1.json", &got)
	defer server.Close()

	c := testClient(t, server.URL)
	songs, hasMore, err := c.Search(context.Background(), "示例", 1)
	if err != nil {
		t.Fatal(err)
	}
	q := got.URL.Query()
	if q.Get("keyword") != "示例" || q.Get("page") != "1" || q.Get("pagesize") != "30" {
		t.Errorf("搜索参数 = %v", q)
	}
	if q.Get("clientver") != "201" {
		t.Errorf("clientver = %q，期望搜索专用 201", q.Get("clientver"))
	}
	if got.Header.Get("x-router") != "complexsearch.kugou.com" {
		t.Errorf("x-router = %q，期望 complexsearch.kugou.com", got.Header.Get("x-router"))
	}
	if len(songs) != 2 || !hasMore {
		t.Fatalf("歌曲数/hasMore = %d/%v，期望 2/true", len(songs), hasMore)
	}

	first := songs[0]
	if first.AudioID != "2001" {
		t.Errorf("AudioID = %q，期望 MixSongID 2001", first.AudioID)
	}
	if first.MixID != "2001" || first.AlbumID != "3001" {
		t.Errorf("MixID/AlbumID = %q / %q", first.MixID, first.AlbumID)
	}
	if first.Duration != 215*time.Second {
		t.Errorf("时长 = %v", first.Duration)
	}
	if len(first.Artists) != 2 || first.Artists[1] != "合作歌手" {
		t.Errorf("歌手 = %v", first.Artists)
	}
	if first.MaxQuality != QualityFLAC {
		t.Errorf("MaxQuality = %d，期望 FLAC", first.MaxQuality)
	}
	if first.CoverURL != "https://imge.kugou.com/stdmusic/240/示例封面一.jpg" {
		t.Errorf("封面 = %q", first.CoverURL)
	}
	if second := songs[1]; second.MaxQuality != Quality128 {
		t.Errorf("第二首 MaxQuality = %d，期望 128", second.MaxQuality)
	}

	page2Server := serveFixture(t, "search_song_page2.json", nil)
	defer page2Server.Close()
	_, hasMore, err = testClient(t, page2Server.URL).Search(context.Background(), "示例", 2)
	if err != nil {
		t.Fatal(err)
	}
	if hasMore {
		t.Error("第 2 页（page*30 >= total）不应有更多")
	}
}

func TestSearchEmptyIsEmptySlice(t *testing.T) {
	server := serveFixture(t, "search_song_empty.json", nil)
	defer server.Close()

	songs, hasMore, err := testClient(t, server.URL).Search(context.Background(), "不存在的歌", 3)
	if err != nil {
		t.Fatal(err)
	}
	if songs == nil {
		t.Fatal("空结果应返回空切片而非 nil")
	}
	if len(songs) != 0 || hasMore {
		t.Fatalf("空结果 = %d 首, hasMore=%v", len(songs), hasMore)
	}

	// 空关键词不发请求。
	songs, hasMore, err = testClient(t, server.URL).Search(context.Background(), "  ", 1)
	if err != nil || len(songs) != 0 || hasMore {
		t.Fatalf("空关键词 = %v/%d/%v", err, len(songs), hasMore)
	}
}

func TestSearchWithTotal(t *testing.T) {
	server := serveFixture(t, "search_song_page1.json", nil)
	defer server.Close()

	songs, total, hasMore, err := testClient(t, server.URL).SearchWithTotal(context.Background(), "示例", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(songs) != 2 || total != 45 || !hasMore {
		t.Fatalf("歌曲/总数/hasMore = %d/%d/%v，期望 2/45/true", len(songs), total, hasMore)
	}

	// Search 保持既有签名，结果与 SearchWithTotal 一致。
	legacy, legacyMore, err := testClient(t, server.URL).Search(context.Background(), "示例", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(legacy) != len(songs) || legacyMore != hasMore {
		t.Fatalf("Search 与 SearchWithTotal 不一致：%d/%v", len(legacy), legacyMore)
	}

	// 空关键词不发请求，total 为 0。
	empty, total, hasMore, err := testClient(t, server.URL).SearchWithTotal(context.Background(), "  ", 1)
	if err != nil || len(empty) != 0 || total != 0 || hasMore {
		t.Fatalf("空关键词 = %v/%d/%d/%v", err, len(empty), total, hasMore)
	}
}

func TestSearchPlaylists(t *testing.T) {
	server := serveFixture(t, "search_special_page1.json", nil)
	defer server.Close()

	items, hasMore, err := testClient(t, server.URL).SearchPlaylists(context.Background(), "华语", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || !hasMore {
		t.Fatalf("歌单数/hasMore = %d/%v，期望 2/true", len(items), hasMore)
	}
	first := items[0]
	if first.ID != "gcid_3z_example_5001" || first.ListID != "5001" {
		t.Errorf("ID/ListID = %q / %q", first.ID, first.ListID)
	}
	if first.Name != "深夜华语" || first.Owner != "示例用户" || first.Count != 28 {
		t.Errorf("歌单字段 = %+v", first)
	}
	if first.CoverURL != "https://imge.kugou.com/soft/collection/240/示例歌单.jpg" {
		t.Errorf("封面 = %q", first.CoverURL)
	}

	emptyServer := serveFixture(t, "search_special_empty.json", nil)
	defer emptyServer.Close()
	items, hasMore, err = testClient(t, emptyServer.URL).SearchPlaylists(context.Background(), "无结果", 1)
	if err != nil {
		t.Fatal(err)
	}
	if items == nil || len(items) != 0 || hasMore {
		t.Fatalf("空歌单结果 = %#v, hasMore=%v", items, hasMore)
	}
}

func TestSongURLSuccess(t *testing.T) {
	var got http.Request
	server := serveFixture(t, "song_url_ok.json", &got)
	defer server.Close()

	c := contentClient(t, server.URL)
	song := Song{Hash: "0123456789ABCDEF0123456789ABCDEF", AlbumID: "3001", AudioID: "2001"}
	src, err := c.SongURL(context.Background(), song, Quality320)
	if err != nil {
		t.Fatal(err)
	}

	q := got.URL.Query()
	checks := map[string]string{
		"hash":           "0123456789abcdef0123456789abcdef",
		"page_id":        "967177915",
		"pid":            "411",
		"ppage_id":       "356753938,823673182,967485191",
		"quality":        "320",
		"album_id":       "3001",
		"album_audio_id": "2001",
		"IsFreePart":     "0",
		"clientver":      "11430",
		"version":        "11430",
	}
	for key, want := range checks {
		if got := q.Get(key); got != want {
			t.Errorf("参数 %s = %q，期望 %q", key, got, want)
		}
	}
	if q.Get("signature") == "" || q.Get("key") == "" {
		t.Error("取链请求缺少 signature 或 encryptKey")
	}

	if src.URL != "https://trackercdn.kugou.com/20261210/example.mp3?ct=1700003600&token=redacted" {
		t.Errorf("URL = %q", src.URL)
	}
	if src.Format != "mp3" || src.Size != 8600000 {
		t.Errorf("Format/Size = %q/%d", src.Format, src.Size)
	}
	wantExpiry := time.Unix(1700003600, 0).Add(songURLTokenTTL)
	if !src.ExpiresAt.Equal(wantExpiry) {
		t.Errorf("ExpiresAt = %v，期望 %v（ct + 推断有效期）", src.ExpiresAt, wantExpiry)
	}
}

func TestSongURLTrialSize(t *testing.T) {
	body := `{"status":1,"url":"https://fixture.invalid/trial.mp3?ct=1700000000",
		"fileSize":8600000,"extName":"mp3","hash_offset":{"end_byte":1200000}}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, body)
	}))
	defer server.Close()

	src, err := contentClient(t, server.URL).SongURL(context.Background(), Song{Hash: "abc"}, Quality128)
	if err != nil {
		t.Fatal(err)
	}
	if src.Size != 1200000 {
		t.Errorf("试听 Size = %d，期望 hash_offset.end_byte 1200000", src.Size)
	}
}

func TestSongURLVIPAndCopyright(t *testing.T) {
	vipServer := serveFixture(t, "song_url_vip.json", nil)
	defer vipServer.Close()

	_, err := contentClient(t, vipServer.URL).SongURL(context.Background(), Song{Hash: "abc"}, QualityFLAC)
	if !errors.Is(err, ErrVIPOnly) {
		t.Fatalf("VIP 响应应映射 ErrVIPOnly，得到 %v", err)
	}

	noURL := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"status":1,"url":[],"fileSize":0}`)
	}))
	defer noURL.Close()
	_, err = contentClient(t, noURL.URL).SongURL(context.Background(), Song{Hash: "abc"}, Quality128)
	if !errors.Is(err, ErrNoCopyright) {
		t.Fatalf("空 URL 应映射 ErrNoCopyright，得到 %v", err)
	}

	var calls int
	counting := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		_, _ = io.WriteString(w, `{"status":1,"url":[]}`)
	}))
	defer counting.Close()
	_, err = contentClient(t, counting.URL).SongURL(context.Background(), Song{}, Quality128)
	if !errors.Is(err, ErrNoCopyright) || calls != 0 {
		t.Fatalf("空 hash 应在本地失败，err=%v calls=%d", err, calls)
	}
}

func TestLyricKRC(t *testing.T) {
	oldBase := lyricsBaseURL
	defer func() { lyricsBaseURL = oldBase }()

	var searchQuery, downloadQuery string
	var downloadFmt string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/search":
			searchQuery = r.URL.RawQuery
			_, _ = w.Write(fixture(t, "lyric_search.json"))
		case "/download":
			downloadQuery = r.URL.RawQuery
			downloadFmt = r.URL.Query().Get("fmt")
			_, _ = w.Write(fixture(t, "lyric_download_krc.json"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	lyricsBaseURL = server.URL

	c := testClient(t, server.URL)
	lines, err := c.Lyric(context.Background(), LyricRef{
		Hash:         "0123456789abcdef0123456789abcdef",
		AlbumAudioID: "2001",
		Duration:     215 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(searchQuery, "hash=") || !strings.Contains(searchQuery, "duration=215") ||
		!strings.Contains(searchQuery, "signature=") {
		t.Errorf("歌词搜索参数 = %q", searchQuery)
	}
	if downloadFmt != "krc" || !strings.Contains(downloadQuery, "id=9001") ||
		!strings.Contains(downloadQuery, "accesskey=fixture-accesskey") {
		t.Errorf("歌词下载参数 fmt=%q query=%q", downloadFmt, downloadQuery)
	}

	if len(lines) != 3 {
		t.Fatalf("歌词行数 = %d，期望 3", len(lines))
	}
	first := lines[0]
	if first.Start != time.Second || first.End != 4*time.Second {
		t.Errorf("首行时间 = %v-%v，期望 1s-4s", first.Start, first.End)
	}
	if first.Text != "夜色落在窗台" {
		t.Errorf("首行文本 = %q", first.Text)
	}
	if len(first.Words) != 6 {
		t.Fatalf("首行逐字数 = %d，期望 6", len(first.Words))
	}
	if first.Words[0].Start != time.Second || first.Words[0].Dur != 500*time.Millisecond || first.Words[0].Text != "夜" {
		t.Errorf("首字 = %+v", first.Words[0])
	}
	if first.Words[5].Start != 3500*time.Millisecond || first.Words[5].Text != "台" {
		t.Errorf("末字 = %+v（偏移应为行内相对时间）", first.Words[5])
	}
	if first.Translation != "夜色" || first.Roman != "yese" {
		t.Errorf("翻译/罗马音 = %q / %q", first.Translation, first.Roman)
	}
	if lines[1].Start != 4*time.Second || lines[1].Text != "风轻轻吹" {
		t.Errorf("第二行 = %+v", lines[1])
	}
}

func TestLyricLRC(t *testing.T) {
	oldBase := lyricsBaseURL
	defer func() { lyricsBaseURL = oldBase }()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/search":
			body := `{"status":200,"errcode":200,"candidates":[{"id":"9002","accesskey":"fixture-accesskey","krctype":0,"contenttype":1}]}`
			_, _ = io.WriteString(w, body)
		case "/download":
			_, _ = w.Write(fixture(t, "lyric_download_lrc.json"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	lyricsBaseURL = server.URL

	lines, err := testClient(t, server.URL).Lyric(context.Background(), LyricRef{Hash: "abc"})
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 4 {
		t.Fatalf("LRC 行数 = %d，期望 4（含一行多时间标签）", len(lines))
	}
	if lines[0].Start != time.Second || lines[0].End != 4*time.Second || lines[0].Text != "夜色落在窗台" {
		t.Errorf("首行 = %+v", lines[0])
	}
	if lines[1].Start != 4*time.Second || lines[1].End != 6*time.Second || lines[1].Text != "风轻轻吹" {
		t.Errorf("第二行 = %+v", lines[1])
	}
	if lines[2].Start != 6*time.Second || lines[2].Text != "风轻轻吹" {
		t.Errorf("第三个时间标签行 = %+v", lines[2])
	}
	if lines[3].Start != 7500*time.Millisecond || lines[3].End != lines[3].Start {
		t.Errorf("末行 = %+v", lines[3])
	}
	for i, line := range lines {
		if len(line.Words) != 0 {
			t.Errorf("第 %d 行 LRC 不应有逐字时间轴: %v", i, line.Words)
		}
	}
}

func TestLyricNoCandidateAndMalformed(t *testing.T) {
	oldBase := lyricsBaseURL
	defer func() { lyricsBaseURL = oldBase }()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/search":
			_, _ = io.WriteString(w, `{"status":200,"errcode":200,"candidates":[]}`)
		case "/download":
			_, _ = io.WriteString(w, `{"status":200,"fmt":"krc","content":"!!!!","contenttype":0}`)
		}
	}))
	defer server.Close()
	lyricsBaseURL = server.URL

	lines, err := testClient(t, server.URL).Lyric(context.Background(), LyricRef{Hash: "abc"})
	if err != nil || lines != nil {
		t.Fatalf("无候选应返回 nil,nil，得到 %v / %v", lines, err)
	}

	if _, err := testClient(t, server.URL).Lyric(context.Background(), LyricRef{}); err == nil {
		t.Fatal("缺少 hash/album_audio_id 时应返回可读错误")
	}
}
