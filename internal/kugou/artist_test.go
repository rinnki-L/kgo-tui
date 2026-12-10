package kugou

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestArtistDetail(t *testing.T) {
	var got *http.Request
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		_, _ = w.Write(fixture(t, "artist_detail.json"))
	}))
	defer server.Close()

	artist, err := testClient(t, server.URL).ArtistDetail(context.Background(), "6539")
	if err != nil {
		t.Fatal(err)
	}
	if got.URL.Path != "/kmr/v3/author" || got.Header.Get("kg-tid") != "36" || got.Header.Get("x-router") != "openapi.kugou.com" {
		t.Errorf("请求 = %s tid %q router %q", got.URL.Path, got.Header.Get("kg-tid"), got.Header.Get("x-router"))
	}
	if body["author_id"] != float64(6539) {
		t.Errorf("author_id = %v，期望数字 6539", body["author_id"])
	}
	if artist.ID != "6539" || artist.Name != "示例歌手" || artist.SongCount != 100 || artist.AlbumCount != 5 || artist.FansCount != 12345 {
		t.Errorf("歌手 = %+v", artist)
	}
}

func TestArtistSongsPagination(t *testing.T) {
	var got *http.Request
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		_, _ = w.Write(fixture(t, "artist_songs.json"))
	}))
	defer server.Close()

	songs, hasMore, err := testClient(t, server.URL).ArtistSongs(context.Background(), "6539", 1, ArtistSortHot)
	if err != nil {
		t.Fatal(err)
	}
	q := got.URL.Query()
	if got.URL.Path != "/openapi/kmr/v2/audio_group/author" {
		t.Errorf("路径 = %q", got.URL.Path)
	}
	if q.Get("author_id") != "6539" || q.Get("sort") != "1" || q.Get("pagesize") != "30" || q.Get("area_code") != "all" {
		t.Errorf("参数 = %v", q)
	}
	if got.Header.Get("kg-tid") != "36" {
		t.Errorf("kg-tid = %q", got.Header.Get("kg-tid"))
	}
	if len(songs) != 2 || !hasMore {
		t.Fatalf("歌曲数/hasMore = %d/%v", len(songs), hasMore)
	}
	first := songs[0]
	if first.Hash != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" || first.Title != "歌手第一首" {
		t.Errorf("歌曲 hash/title = %q/%q", first.Hash, first.Title)
	}
	if first.Album != "专辑甲" || first.AlbumID != "6001" || first.AudioID != "5001" || first.MixID != "5001" {
		t.Errorf("歌曲映射 = %+v", first)
	}
	if first.Duration != 201000000000 {
		t.Errorf("时长 = %v", first.Duration)
	}
	if first.MaxQuality != QualityFLAC {
		t.Errorf("最高音质 = %d，期望 FLAC", first.MaxQuality)
	}
	if len(first.Artists) != 1 || first.Artists[0] != "示例歌手" {
		t.Errorf("歌手 = %v", first.Artists)
	}
	if first.CoverURL != "https://imge.kugou.com/album/240/6001.jpg" {
		t.Errorf("封面 = %q", first.CoverURL)
	}
	if songs[1].MaxQuality != Quality128 {
		t.Errorf("第二首音质 = %d，期望 128", songs[1].MaxQuality)
	}
}

func TestArtistAlbumsPagination(t *testing.T) {
	var got *http.Request
	var body struct {
		Sort     int `json:"sort"`
		Page     int `json:"page"`
		Category int `json:"category"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		_, _ = w.Write(fixture(t, "artist_albums.json"))
	}))
	defer server.Close()

	albums, hasMore, err := testClient(t, server.URL).ArtistAlbums(context.Background(), "6539", 1, ArtistSortHot)
	if err != nil {
		t.Fatal(err)
	}
	if got.URL.Path != "/kmr/v1/author/albums" || got.Header.Get("kg-tid") != "36" {
		t.Errorf("请求 = %s tid %q", got.URL.Path, got.Header.Get("kg-tid"))
	}
	if body.Sort != 3 || body.Page != 1 || body.Category != 1 {
		t.Errorf("请求体 = %+v，期望 sort=3 热门", body)
	}
	if len(albums) != 2 || !hasMore {
		t.Fatalf("专辑数/hasMore = %d/%v", len(albums), hasMore)
	}
	if albums[0].ID != "6001" || albums[0].Name != "专辑甲" || len(albums[0].Artists) != 1 || albums[0].Artists[0] != "示例歌手" {
		t.Errorf("首个专辑 = %+v", albums[0])
	}
	if albums[1].ID != "6002" || albums[1].Name != "专辑乙" || len(albums[1].Artists) != 2 {
		t.Errorf("第二个专辑 = %+v", albums[1])
	}
}

func TestArtistEmpty(t *testing.T) {
	server := serveFixture(t, "empty_list.json", nil)
	defer server.Close()

	songs, hasMore, err := testClient(t, server.URL).ArtistSongs(context.Background(), "6539", 1, ArtistSortNew)
	if err != nil {
		t.Fatal(err)
	}
	if songs == nil || len(songs) != 0 || hasMore {
		t.Fatalf("空单曲应返回空切片/无更多，得到 %#v/%v", songs, hasMore)
	}
}
