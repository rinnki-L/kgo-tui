package kugou

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

const albumPageSize = 30

// Album 是专辑元数据。
type Album struct {
	ID          string
	Name        string
	Artists     []string
	CoverURL    string
	Intro       string
	PublishDate string
	Language    string
	Heat        int
}

// AlbumDetail 读取专辑详情（免登录）。响应 data 是数组，取第一项。
func (c *Client) AlbumDetail(ctx context.Context, albumID string) (Album, error) {
	albumID = strings.TrimSpace(albumID)
	if albumID == "" {
		return Album{}, fmt.Errorf("专辑 ID 为空")
	}
	body, err := marshalJSONValue(Object{
		{Key: "data", Value: []Object{{{Key: "album_id", Value: numericOrString(albumID)}}}},
		{Key: "is_buy", Value: 0},
		{Key: "fields", Value: "album_id,album_name,publish_date,sizable_cover,intro,language,is_publish,heat,type,quality,authors,exclusive,author_name,trans_param"},
	})
	if err != nil {
		return Album{}, fmt.Errorf("构造专辑详情请求: %w", err)
	}

	resp, err := c.Do(ctx, &Request{
		Method:   http.MethodPost,
		URL:      "/kmr/v2/albums",
		Body:     body,
		Sign:     SignAndroid,
		ReadOnly: true,
		Headers: map[string]string{
			"x-router": "openapi.kugou.com",
			"kg-tid":   "255",
		},
	})
	if err != nil {
		return Album{}, fmt.Errorf("读取专辑详情: %w", err)
	}

	items := rawList(resp.Envelope.Data, "albums", "info", "list", "data")
	if len(items) == 0 && len(bytes.TrimSpace(resp.Envelope.Data)) > 0 {
		items = []json.RawMessage{resp.Envelope.Data}
	}
	for _, raw := range items {
		var w albumWire
		if err := json.Unmarshal(raw, &w); err != nil {
			continue
		}
		album := w.album()
		if album.Name != "" || album.ID != "" {
			return album, nil
		}
	}
	return Album{}, fmt.Errorf("解析专辑详情: data 为空或缺少专辑字段")
}

// AlbumSongs 读取专辑曲目（分页，概念版专用 lite 端点）。
func (c *Client) AlbumSongs(ctx context.Context, albumID string, page int) ([]Song, bool, error) {
	albumID = strings.TrimSpace(albumID)
	if albumID == "" {
		return nil, false, fmt.Errorf("专辑 ID 为空")
	}
	if page < 1 {
		page = 1
	}
	body, err := marshalJSONValue(Object{
		{Key: "album_id", Value: numericOrString(albumID)},
		{Key: "is_buy", Value: ""},
		{Key: "page", Value: page},
		{Key: "pagesize", Value: albumPageSize},
	})
	if err != nil {
		return nil, false, fmt.Errorf("构造专辑曲目请求: %w", err)
	}

	resp, err := c.Do(ctx, &Request{
		Method:   http.MethodPost,
		URL:      "/v1/album_audio/lite",
		Body:     body,
		Sign:     SignAndroid,
		ReadOnly: true,
		Headers: map[string]string{
			"x-router": "openapi.kugou.com",
			"kg-tid":   "255",
		},
	})
	if err != nil {
		return nil, false, fmt.Errorf("读取专辑曲目: %w", err)
	}

	songs, total, count := parseSongPage(resp.Envelope.Data)
	return songs, listHasMore(total, page, albumPageSize, count), nil
}

type albumWire struct {
	ID          json.RawMessage `json:"album_id"`
	IDAlt       json.RawMessage `json:"albumid"`
	IDCap       json.RawMessage `json:"AlbumID"`
	Name        string          `json:"album_name"`
	NameAlt     string          `json:"albumname"`
	NameCap     string          `json:"AlbumName"`
	NameAlt2    string          `json:"name"`
	Cover       string          `json:"sizable_cover"`
	CoverAlt    string          `json:"cover"`
	CoverAlt2   string          `json:"img"`
	Intro       string          `json:"intro"`
	AuthorName  string          `json:"author_name"`
	SingerName  string          `json:"singer"`
	SingerCap   string          `json:"SingerName"`
	PublishDate string          `json:"publish_date"`
	PublishAlt  string          `json:"publish_time"`
	Language    string          `json:"language"`
	Heat        json.RawMessage `json:"heat"`
	Authors     []authorWire    `json:"authors"`
}

func (a albumWire) album() Album {
	artists := authorNames(a.Authors)
	if len(artists) == 0 {
		artists = splitArtists(firstText(a.AuthorName, a.SingerName, a.SingerCap))
	}
	return Album{
		ID:          contentString(firstRaw(a.ID, a.IDAlt, a.IDCap)),
		Name:        firstText(a.Name, a.NameAlt, a.NameCap, a.NameAlt2),
		Artists:     artists,
		CoverURL:    normalizeCover(firstText(a.Cover, a.CoverAlt, a.CoverAlt2)),
		Intro:       strings.TrimSpace(a.Intro),
		PublishDate: firstText(a.PublishDate, a.PublishAlt),
		Language:    strings.TrimSpace(a.Language),
		Heat:        int(rawInt64(a.Heat)),
	}
}
