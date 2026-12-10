package kugou

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAlbumDetail(t *testing.T) {
	var got *http.Request
	var body struct {
		Data []struct {
			AlbumID json.RawMessage `json:"album_id"`
		} `json:"data"`
		Fields string `json:"fields"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		_, _ = w.Write(fixture(t, "album_detail.json"))
	}))
	defer server.Close()

	album, err := testClient(t, server.URL).AlbumDetail(context.Background(), "6001")
	if err != nil {
		t.Fatal(err)
	}
	if got.URL.Path != "/kmr/v2/albums" || got.Header.Get("kg-tid") != "255" || got.Header.Get("x-router") != "openapi.kugou.com" {
		t.Errorf("请求 = %s tid %q router %q", got.URL.Path, got.Header.Get("kg-tid"), got.Header.Get("x-router"))
	}
	if len(body.Data) != 1 || contentString(body.Data[0].AlbumID) != "6001" {
		t.Errorf("data = %+v，期望 [{album_id:6001}]", body.Data)
	}
	if body.Fields == "" {
		t.Error("fields 为空")
	}
	if album.ID != "6001" || album.Name != "专辑甲" || album.PublishDate != "2024-01-02" || album.Language != "国语" || album.Heat != 99 {
		t.Errorf("专辑 = %+v", album)
	}
	if len(album.Artists) != 1 || album.Artists[0] != "示例歌手" {
		t.Errorf("专辑歌手 = %v", album.Artists)
	}
	if album.CoverURL != "https://imge.kugou.com/album/240/6001.jpg" || album.Intro != "专辑介绍" {
		t.Errorf("封面/介绍 = %q/%q", album.CoverURL, album.Intro)
	}
}

func TestAlbumSongsPagination(t *testing.T) {
	var got *http.Request
	var body struct {
		AlbumID  json.RawMessage `json:"album_id"`
		Page     int             `json:"page"`
		Pagesize int             `json:"pagesize"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		_, _ = w.Write(fixture(t, "album_songs.json"))
	}))
	defer server.Close()

	songs, hasMore, err := testClient(t, server.URL).AlbumSongs(context.Background(), "6001", 1)
	if err != nil {
		t.Fatal(err)
	}
	if got.URL.Path != "/v1/album_audio/lite" || got.Header.Get("kg-tid") != "255" {
		t.Errorf("请求 = %s tid %q", got.URL.Path, got.Header.Get("kg-tid"))
	}
	if contentString(body.AlbumID) != "6001" || body.Page != 1 || body.Pagesize != 30 {
		t.Errorf("请求体 = %+v", body)
	}
	if len(songs) != 2 || hasMore {
		t.Fatalf("歌曲数/hasMore = %d/%v，期望 2/false", len(songs), hasMore)
	}
	if songs[0].Title != "歌手第一首" || songs[0].Hash != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" || songs[0].MaxQuality != Quality320 {
		t.Errorf("首曲 = %+v", songs[0])
	}
	if songs[0].CoverURL != "https://imge.kugou.com/album/240/6001.jpg" {
		t.Errorf("封面 = %q", songs[0].CoverURL)
	}
}

func TestAlbumEmpty(t *testing.T) {
	server := serveFixture(t, "empty_list.json", nil)
	defer server.Close()

	songs, hasMore, err := testClient(t, server.URL).AlbumSongs(context.Background(), "6001", 1)
	if err != nil {
		t.Fatal(err)
	}
	if songs == nil || len(songs) != 0 || hasMore {
		t.Fatalf("空专辑曲目应返回空切片/无更多，得到 %#v/%v", songs, hasMore)
	}
}
