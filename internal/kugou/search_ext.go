package kugou

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// 搜索增强端点（phase 2 / 搜索框增强）：建议、热搜、专辑搜索、歌手搜索、综合搜索。
// 全部只读，沿用既有签名、并发限流与错误分类；GET 请求由 Client.Do 按配置重试。
// 端点与参数见 docs/kugou-api.md 搜索段。

const (
	searchTipPageSize    = 10
	searchAlbumPageSize  = 20
	searchArtistPageSize = 30
	complexPageSize      = 30

	searchTipBaseRouter    = "searchtip.kugou.com"
	searchHotBaseRouter    = "msearch.kugou.com"
	searchComplexBaseRoute = "complexsearch.kugou.com"
)

// AlbumSearchSort 是专辑搜索的排序方式。零值对应上游 sorttype=0（全部），
// 1 为「最新」。
type AlbumSearchSort int

const (
	AlbumSearchSortAll AlbumSearchSort = iota // 综合/全部
	AlbumSearchSortNew                        // 最新
)

// AlbumHit 是专辑搜索/综合搜索结果中的一张专辑。
// 字段取自上游 data.lists[] 的 albumid/albumname/singer/singerid/songcount。
type AlbumHit struct {
	ID        string
	Name      string
	Artists   []string
	ArtistIDs []string
	SongCount int
}

// ArtistHit 是歌手搜索/综合搜索结果中的一个歌手。
// 字段取自上游 data.lists[] 的 AuthorId/AuthorName/Avatar/FansNum。
type ArtistHit struct {
	ID        string
	Name      string
	AvatarURL string
	FansCount int
}

// HotSearchWord 是热搜榜中的一条关键词，Rank 从 1 开始，按上游返回顺序排列。
type HotSearchWord struct {
	Rank    int
	Keyword string
}

// HotSearchGroup 是热搜页的一个分组（如「热搜榜」），组内关键词保持上游顺序。
type HotSearchGroup struct {
	Name  string
	Words []HotSearchWord
}

// ComplexSection 是综合搜索里的一个类型分区。Type 为上游的 type 字段
// （song/mv/collect/album/ksong/program/author/talent 等）。
// 已知类型分别映射到 Songs/Albums/Artists/Playlists；未建模的类型
// 原样保留在 Raw 中，避免猜字段。
type ComplexSection struct {
	Type      string
	Total     int
	Songs     []Song
	Albums    []AlbumHit
	Artists   []ArtistHit
	Playlists []Playlist
	Raw       []json.RawMessage
}

// ComplexSearchResult 是一次综合搜索的全部类型分区，顺序与上游一致。
type ComplexSearchResult struct {
	Sections []ComplexSection
}

// Section 按类型取第一个分区。
func (r ComplexSearchResult) Section(kind string) (ComplexSection, bool) {
	kind = strings.TrimSpace(strings.ToLower(kind))
	for _, section := range r.Sections {
		if strings.ToLower(section.Type) == kind {
			return section, true
		}
	}
	return ComplexSection{}, false
}

// SearchSuggest 读取搜索建议（输入中防抖调用）。limit<=0 时按文档默认 10 条，
// 同时作为 MusicTipCount/AlbumTipCount/CorrectTipCount/MVTipCount 的取值。
// 空关键词直接返回空切片，不发请求。
func (c *Client) SearchSuggest(ctx context.Context, keyword string, limit int) ([]string, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return []string{}, nil
	}
	if limit <= 0 {
		limit = searchTipPageSize
	}

	resp, err := c.Do(ctx, &Request{
		Method: http.MethodGet,
		URL:    "/v2/getSearchTip",
		Params: Params{
			// 文档表格写作 keywords，上游 module/search_suggest.js 用 keyword；此处按上游发送。
			{Key: "keyword", Value: keyword},
			{Key: "MusicTipCount", Value: limit},
			{Key: "AlbumTipCount", Value: limit},
			{Key: "CorrectTipCount", Value: limit},
			{Key: "MVTipCount", Value: limit},
			{Key: "radiotip", Value: 1},
		},
		Sign:     SignAndroid,
		ReadOnly: true,
		Headers:  map[string]string{"x-router": searchTipBaseRouter},
	})
	if err != nil {
		return nil, fmt.Errorf("读取搜索建议: %w", err)
	}

	var groups []struct {
		RecordDatas []struct {
			HintInfo string `json:"HintInfo"`
		} `json:"RecordDatas"`
	}
	if err := resp.DecodeData(&groups); err != nil {
		return nil, fmt.Errorf("解析搜索建议: %w", err)
	}

	out := make([]string, 0, len(groups))
	seen := make(map[string]struct{}, len(groups))
	for _, group := range groups {
		for _, item := range group.RecordDatas {
			hint := strings.TrimSpace(item.HintInfo)
			if hint == "" {
				continue
			}
			if _, ok := seen[hint]; ok {
				continue
			}
			seen[hint] = struct{}{}
			out = append(out, hint)
		}
	}
	return out, nil
}

// HotSearches 读取热搜分组。上游 data.list[] 的 name 是分组名，keywords 是
// 有顺序的词条列表；这里把顺序固化成 Rank，从 1 开始。
func (c *Client) HotSearches(ctx context.Context) ([]HotSearchGroup, error) {
	resp, err := c.Do(ctx, &Request{
		Method: http.MethodGet,
		URL:    "/api/v3/search/hot_tab",
		Params: Params{
			{Key: "navid", Value: 1},
			{Key: "plat", Value: 2},
		},
		Sign:     SignAndroid,
		ReadOnly: true,
		Headers:  map[string]string{"x-router": searchHotBaseRouter},
	})
	if err != nil {
		return nil, fmt.Errorf("读取热搜: %w", err)
	}

	if raw := bytes.TrimSpace(resp.Envelope.Data); len(raw) == 0 || raw[0] != '{' {
		return []HotSearchGroup{}, nil
	}
	var data struct {
		List []struct {
			Name     string          `json:"name"`
			Keywords json.RawMessage `json:"keywords"`
		} `json:"list"`
	}
	if err := resp.DecodeData(&data); err != nil {
		return nil, fmt.Errorf("解析热搜: %w", err)
	}

	groups := make([]HotSearchGroup, 0, len(data.List))
	for _, group := range data.List {
		words, err := decodeHotKeywords(group.Keywords)
		if err != nil {
			return nil, fmt.Errorf("解析热搜关键词: %w", err)
		}
		groups = append(groups, HotSearchGroup{
			Name:  strings.TrimSpace(group.Name),
			Words: words,
		})
	}
	return groups, nil
}

// decodeHotKeywords 兼容 keywords 为对象数组或字符串数组两种形态。
func decodeHotKeywords(raw json.RawMessage) ([]HotSearchWord, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return []HotSearchWord{}, nil
	}
	words := make([]HotSearchWord, 0)
	if raw[0] == '[' {
		var objects []struct {
			Keyword string `json:"keyword"`
			Name    string `json:"name"`
		}
		if err := json.Unmarshal(raw, &objects); err == nil {
			for _, item := range objects {
				keyword := firstText(item.Keyword, item.Name)
				if keyword = strings.TrimSpace(keyword); keyword != "" {
					words = append(words, HotSearchWord{Rank: len(words) + 1, Keyword: keyword})
				}
			}
			return words, nil
		}
		var plain []string
		if err := json.Unmarshal(raw, &plain); err != nil {
			return nil, err
		}
		for _, keyword := range plain {
			if keyword = strings.TrimSpace(keyword); keyword != "" {
				words = append(words, HotSearchWord{Rank: len(words) + 1, Keyword: keyword})
			}
		}
	}
	return words, nil
}

// SearchAlbums 搜索专辑（分页，pagesize=20）。sort 为 0 全部 / 1 最新。
// 空关键词或空结果返回非 nil 空切片。
func (c *Client) SearchAlbums(ctx context.Context, keyword string, page int, sort AlbumSearchSort) ([]AlbumHit, bool, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return []AlbumHit{}, false, nil
	}
	if page < 1 {
		page = 1
	}

	resp, err := c.Do(ctx, &Request{
		Method: http.MethodGet,
		URL:    "/v1/search/album",
		Params: Params{
			{Key: "keyword", Value: keyword},
			{Key: "page", Value: page},
			{Key: "pagesize", Value: searchAlbumPageSize},
			{Key: "category", Value: 1},
			{Key: "sorttype", Value: albumSearchSortParam(sort)},
			{Key: "clientver", Value: 201},
		},
		Sign:     SignAndroid,
		ReadOnly: true,
		Headers:  map[string]string{"x-router": searchComplexBaseRoute},
	})
	if err != nil {
		return nil, false, fmt.Errorf("搜索专辑: %w", err)
	}

	wpage, err := decodeSearchPage[searchAlbum](resp, "搜索专辑")
	if err != nil {
		return nil, false, err
	}
	out := make([]AlbumHit, 0, len(wpage.Lists))
	for _, item := range wpage.Lists {
		out = append(out, item.albumHit())
	}
	return out, pageHasMore(wpage, page, searchAlbumPageSize), nil
}

// SearchArtists 搜索歌手（分页，pagesize=30）。该分支不强制 clientver=201，
// 沿用客户端默认 clientver。空关键词或空结果返回非 nil 空切片。
func (c *Client) SearchArtists(ctx context.Context, keyword string, page int) ([]ArtistHit, bool, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return []ArtistHit{}, false, nil
	}
	if page < 1 {
		page = 1
	}

	resp, err := c.Do(ctx, &Request{
		Method: http.MethodGet,
		URL:    "/v1/search/author",
		Params: Params{
			{Key: "albumhide", Value: 0},
			{Key: "nocollect", Value: 0},
			{Key: "keyword", Value: keyword},
			{Key: "page", Value: page},
			{Key: "pagesize", Value: searchArtistPageSize},
			{Key: "platform", Value: "AndroidFilter"},
		},
		Sign:     SignAndroid,
		ReadOnly: true,
		Headers:  map[string]string{"x-router": searchComplexBaseRoute},
	})
	if err != nil {
		return nil, false, fmt.Errorf("搜索歌手: %w", err)
	}

	wpage, err := decodeSearchPage[searchArtist](resp, "搜索歌手")
	if err != nil {
		return nil, false, err
	}
	out := make([]ArtistHit, 0, len(wpage.Lists))
	for _, item := range wpage.Lists {
		out = append(out, item.artistHit())
	}
	return out, pageHasMore(wpage, page, searchArtistPageSize), nil
}

// ComplexSearch 综合搜索：一次请求返回多类型分区（data.lists[].type）。
// 已知类型映射到领域类型，未知类型保留原始 JSON。空关键词返回空结果。
// 该端点未列入 docs 的端点表，签名/参数按上游 module/search_complex.js，
// 返回结构经只读探测确认，细节字段待实测。
func (c *Client) ComplexSearch(ctx context.Context, keyword string, page int) (ComplexSearchResult, error) {
	empty := ComplexSearchResult{Sections: []ComplexSection{}}
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return empty, nil
	}
	if page < 1 {
		page = 1
	}

	resp, err := c.Do(ctx, &Request{
		Method: http.MethodGet,
		URL:    "/v6/search/complex",
		Params: Params{
			{Key: "platform", Value: "AndroidFilter"},
			{Key: "keyword", Value: keyword},
			{Key: "page", Value: page},
			{Key: "pagesize", Value: complexPageSize},
			{Key: "cursor", Value: 0},
		},
		Sign:     SignAndroid,
		ReadOnly: true,
		Headers:  map[string]string{"x-router": searchComplexBaseRoute},
	})
	if err != nil {
		return empty, fmt.Errorf("综合搜索: %w", err)
	}

	if raw := bytes.TrimSpace(resp.Envelope.Data); len(raw) == 0 || raw[0] != '{' {
		return empty, nil
	}
	var data struct {
		Lists []struct {
			Type  json.RawMessage `json:"type"`
			Total json.RawMessage `json:"total"`
			Lists json.RawMessage `json:"lists"`
		} `json:"lists"`
	}
	if err := resp.DecodeData(&data); err != nil {
		return empty, fmt.Errorf("解析综合搜索: %w", err)
	}

	result := ComplexSearchResult{Sections: make([]ComplexSection, 0, len(data.Lists))}
	for _, wire := range data.Lists {
		rows, err := decodeJSONArray[json.RawMessage](wire.Lists)
		if err != nil {
			return empty, fmt.Errorf("解析综合搜索分区列表: %w", err)
		}
		result.Sections = append(result.Sections, complexSection(contentString(wire.Type), int(rawInt64(wire.Total)), rows))
	}
	return result, nil
}

func complexSection(kind string, total int, rows []json.RawMessage) ComplexSection {
	section := ComplexSection{Type: strings.TrimSpace(kind), Total: total}
	switch strings.ToLower(section.Type) {
	case "song":
		section.Songs = make([]Song, 0, len(rows))
		for _, raw := range rows {
			var wire searchSong
			if err := json.Unmarshal(raw, &wire); err != nil {
				section.Raw = append(section.Raw, raw)
				continue
			}
			section.Songs = append(section.Songs, wire.song())
		}
	case "album":
		section.Albums = make([]AlbumHit, 0, len(rows))
		for _, raw := range rows {
			var wire searchAlbum
			if err := json.Unmarshal(raw, &wire); err != nil {
				section.Raw = append(section.Raw, raw)
				continue
			}
			section.Albums = append(section.Albums, wire.albumHit())
		}
	case "author":
		section.Artists = make([]ArtistHit, 0, len(rows))
		for _, raw := range rows {
			var wire searchArtist
			if err := json.Unmarshal(raw, &wire); err != nil {
				section.Raw = append(section.Raw, raw)
				continue
			}
			section.Artists = append(section.Artists, wire.artistHit())
		}
	case "collect", "special":
		section.Playlists = make([]Playlist, 0, len(rows))
		for _, raw := range rows {
			var wire searchPlaylist
			if err := json.Unmarshal(raw, &wire); err != nil {
				section.Raw = append(section.Raw, raw)
				continue
			}
			section.Playlists = append(section.Playlists, wire.playlist())
		}
	default:
		section.Raw = make([]json.RawMessage, 0, len(rows))
		for _, raw := range rows {
			section.Raw = append(section.Raw, raw)
		}
	}
	return section
}

func albumSearchSortParam(sort AlbumSearchSort) int {
	if sort == AlbumSearchSortNew {
		return 1
	}
	return 0
}

// --- 搜索增强线格式 ---

type searchAlbum struct {
	ID           json.RawMessage `json:"albumid"`
	IDAlt        json.RawMessage `json:"album_id"`
	IDCap        json.RawMessage `json:"AlbumID"`
	Name         string          `json:"albumname"`
	NameAlt      string          `json:"album_name"`
	NameCap      string          `json:"AlbumName"`
	Singer       string          `json:"singer"`
	SingerCap    string          `json:"SingerName"`
	SingerID     json.RawMessage `json:"singerid"`
	SingerIDAlt  json.RawMessage `json:"singer_id"`
	SongCount    json.RawMessage `json:"songcount"`
	SongCountAlt json.RawMessage `json:"song_count"`
}

func (a searchAlbum) albumHit() AlbumHit {
	artists := splitArtists(firstText(a.Singer, a.SingerCap))
	artistIDs := splitCSV(contentString(firstRaw(a.SingerID, a.SingerIDAlt)))
	count := rawInt64(a.SongCount)
	if count == 0 {
		count = rawInt64(a.SongCountAlt)
	}
	return AlbumHit{
		ID:        contentString(firstRaw(a.ID, a.IDAlt, a.IDCap)),
		Name:      strings.TrimSpace(firstText(a.Name, a.NameAlt, a.NameCap)),
		Artists:   artists,
		ArtistIDs: artistIDs,
		SongCount: int(count),
	}
}

type searchArtist struct {
	ID        json.RawMessage `json:"AuthorId"`
	IDAlt     json.RawMessage `json:"author_id"`
	IDAlt2    json.RawMessage `json:"authorid"`
	Name      string          `json:"AuthorName"`
	NameAlt   string          `json:"author_name"`
	Avatar    string          `json:"Avatar"`
	AvatarAlt string          `json:"avatar"`
	Fans      json.RawMessage `json:"FansNum"`
	FansAlt   json.RawMessage `json:"fans_num"`
}

func (a searchArtist) artistHit() ArtistHit {
	fans := rawInt64(a.Fans)
	if fans == 0 {
		fans = rawInt64(a.FansAlt)
	}
	return ArtistHit{
		ID:        contentString(firstRaw(a.ID, a.IDAlt, a.IDAlt2)),
		Name:      strings.TrimSpace(firstText(a.Name, a.NameAlt)),
		AvatarURL: strings.TrimSpace(firstText(a.Avatar, a.AvatarAlt)),
		FansCount: int(fans),
	}
}

func splitCSV(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}
