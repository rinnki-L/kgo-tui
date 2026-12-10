package kugou

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// ArtistSort 是歌手单曲/专辑的排序方式。零值按「最新」处理，与上游默认一致。
type ArtistSort string

const (
	ArtistSortNew ArtistSort = "new"
	ArtistSortHot ArtistSort = "hot"
)

const artistPageSize = 30

// Artist 是歌手/作者资料。
type Artist struct {
	ID         string
	Name       string
	AvatarURL  string
	Intro      string
	AlbumCount int
	SongCount  int
	FansCount  int
	Identity   string
}

// ArtistDetail 读取歌手详情（免登录）。
func (c *Client) ArtistDetail(ctx context.Context, artistID string) (Artist, error) {
	artistID = strings.TrimSpace(artistID)
	if artistID == "" {
		return Artist{}, fmt.Errorf("歌手 ID 为空")
	}
	body, err := marshalJSONValue(Object{{Key: "author_id", Value: numericOrString(artistID)}})
	if err != nil {
		return Artist{}, fmt.Errorf("构造歌手详情请求: %w", err)
	}

	resp, err := c.Do(ctx, &Request{
		Method:   http.MethodPost,
		URL:      "/kmr/v3/author",
		Body:     body,
		Sign:     SignAndroid,
		ReadOnly: true,
		Headers: map[string]string{
			"x-router": "openapi.kugou.com",
			"kg-tid":   "36",
		},
	})
	if err != nil {
		return Artist{}, fmt.Errorf("读取歌手详情: %w", err)
	}

	raw := resp.Envelope.Data
	// 有的版本把资料包在 info/author 里；逐层找第一个资料对象。
	if v := rawField(raw, "info", "author", "data"); len(v) > 0 {
		raw = v
	}
	var w artistWire
	if err := json.Unmarshal(raw, &w); err != nil {
		return Artist{}, fmt.Errorf("解析歌手详情: %w", err)
	}
	artist := w.artist()
	if artist.Name == "" && artist.ID == "" {
		return Artist{}, fmt.Errorf("解析歌手详情: data 为空或缺少歌手字段")
	}
	return artist, nil
}

// ArtistSongs 读取歌手单曲（分页，新版 audio_group 接口，翻页上限 100）。
func (c *Client) ArtistSongs(ctx context.Context, artistID string, page int, sort ArtistSort) ([]Song, bool, error) {
	artistID = strings.TrimSpace(artistID)
	if artistID == "" {
		return nil, false, fmt.Errorf("歌手 ID 为空")
	}
	if page < 1 {
		page = 1
	}

	resp, err := c.Do(ctx, &Request{
		Method: http.MethodGet,
		URL:    "/openapi/kmr/v2/audio_group/author",
		Params: Params{
			{Key: "author_id", Value: artistID},
			{Key: "area_code", Value: "all"},
			{Key: "sort", Value: artistSortParam(sort)},
			{Key: "page", Value: page},
			{Key: "pagesize", Value: artistPageSize},
			{Key: "replace_api_version", Value: 1},
			{Key: "mvdata_need", Value: 1},
			{Key: "show_audio_honor", Value: 1},
			{Key: "show_audio_tag", Value: 1},
			{Key: "replace_need", Value: 1},
		},
		Sign:     SignAndroid,
		ReadOnly: true,
		Headers:  map[string]string{"kg-tid": "36"},
	})
	if err != nil {
		return nil, false, fmt.Errorf("读取歌手单曲: %w", err)
	}

	songs, total, count := parseSongPage(resp.Envelope.Data)
	return songs, listHasMore(total, page, artistPageSize, count), nil
}

// ArtistAlbums 读取歌手专辑（分页）。
func (c *Client) ArtistAlbums(ctx context.Context, artistID string, page int, sort ArtistSort) ([]Album, bool, error) {
	artistID = strings.TrimSpace(artistID)
	if artistID == "" {
		return nil, false, fmt.Errorf("歌手 ID 为空")
	}
	if page < 1 {
		page = 1
	}
	body, err := marshalJSONValue(Object{
		{Key: "author_id", Value: numericOrString(artistID)},
		{Key: "pagesize", Value: artistPageSize},
		{Key: "page", Value: page},
		{Key: "sort", Value: artistAlbumSortParam(sort)},
		{Key: "category", Value: 1},
		{Key: "area_code", Value: "all"},
	})
	if err != nil {
		return nil, false, fmt.Errorf("构造歌手专辑请求: %w", err)
	}

	resp, err := c.Do(ctx, &Request{
		Method:   http.MethodPost,
		URL:      "/kmr/v1/author/albums",
		Body:     body,
		Sign:     SignAndroid,
		ReadOnly: true,
		Headers: map[string]string{
			"x-router": "openapi.kugou.com",
			"kg-tid":   "36",
		},
	})
	if err != nil {
		return nil, false, fmt.Errorf("读取歌手专辑: %w", err)
	}

	data := resp.Envelope.Data
	items := rawList(data, "albums", "info", "list", "lists", "data")
	albums := make([]Album, 0, len(items))
	for _, raw := range items {
		var w albumWire
		if err := json.Unmarshal(raw, &w); err != nil {
			continue
		}
		albums = append(albums, w.album())
	}
	return albums, listHasMore(rawField(data, "total", "count"), page, artistPageSize, len(items)), nil
}

func artistSortParam(sort ArtistSort) int {
	if sort == ArtistSortHot {
		return 1
	}
	return 2
}

// 歌手专辑的 sort 语义与单曲相反：3=最热，1=最新（上游 artist_albums.js）。
func artistAlbumSortParam(sort ArtistSort) int {
	if sort == ArtistSortHot {
		return 3
	}
	return 1
}

type artistWire struct {
	ID         json.RawMessage `json:"author_id"`
	IDAlt      json.RawMessage `json:"authorId"`
	IDAlt2     json.RawMessage `json:"id"`
	Name       string          `json:"author_name"`
	NameAlt    string          `json:"AuthorName"`
	Avatar     string          `json:"avatar"`
	AvatarAlt  string          `json:"sizable_avatar"`
	AvatarAlt2 string          `json:"img"`
	Intro      string          `json:"intro"`
	AlbumCount json.RawMessage `json:"album_count"`
	AudioCount json.RawMessage `json:"audio_count"`
	SongCount  json.RawMessage `json:"song_count"`
	Fans       json.RawMessage `json:"fansnums"`
	FansAlt    json.RawMessage `json:"fans_num"`
	Identity   string          `json:"identity"`
}

func (a artistWire) artist() Artist {
	songCount := rawInt64(a.AudioCount)
	if songCount == 0 {
		songCount = rawInt64(a.SongCount)
	}
	fans := rawInt64(a.Fans)
	if fans == 0 {
		fans = rawInt64(a.FansAlt)
	}
	return Artist{
		ID:         contentString(firstRaw(a.ID, a.IDAlt, a.IDAlt2)),
		Name:       firstText(a.Name, a.NameAlt),
		AvatarURL:  firstText(a.Avatar, a.AvatarAlt, a.AvatarAlt2),
		Intro:      strings.TrimSpace(a.Intro),
		AlbumCount: int(rawInt64(a.AlbumCount)),
		SongCount:  int(songCount),
		FansCount:  int(fans),
		Identity:   firstText(a.Identity),
	}
}
