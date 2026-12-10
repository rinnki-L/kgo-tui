package kugou

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

const chartPageSize = 30

// Chart 是一个榜单/榜单项。Group 是榜单分组名（如「特色榜」）；PreviewSongs
// 是榜单列表带出的前三首预览。Cid 用于翻往期榜单，为空表示最新一期。
type Chart struct {
	ID              string
	Cid             string
	Name            string
	Group           string
	Intro           string
	CoverURL        string
	BannerURL       string
	UpdateFrequency string
	SongCount       int
	RankType        int
	Classify        int
	PreviewSongs    []Song
}

// Charts 读取榜单列表（withsong=1 带前三首预览）。有 children 的分组会被
// 展平成实际榜单，父级名称放进 Chart.Group。
func (c *Client) Charts(ctx context.Context) ([]Chart, error) {
	resp, err := c.Do(ctx, &Request{
		Method: http.MethodGet,
		URL:    "/ocean/v6/rank/list",
		Params: Params{
			{Key: "plat", Value: 2},
			{Key: "withsong", Value: 1},
			{Key: "parentid", Value: 0},
		},
		Sign:     SignAndroid,
		ReadOnly: true,
	})
	if err != nil {
		return nil, fmt.Errorf("读取榜单列表: %w", err)
	}

	data := resp.Envelope.Data
	groups := rawList(data, "info", "list", "rank_list", "data")
	charts := make([]Chart, 0, len(groups))
	for _, raw := range groups {
		var w chartWire
		if err := json.Unmarshal(raw, &w); err != nil {
			continue
		}
		charts = append(charts, w.flatten("")...)
	}
	return charts, nil
}

// ChartDetail 读取单个榜单的元信息。
func (c *Client) ChartDetail(ctx context.Context, rankID string) (Chart, error) {
	rankID = strings.TrimSpace(rankID)
	if rankID == "" {
		return Chart{}, fmt.Errorf("榜单 ID 为空")
	}
	resp, err := c.Do(ctx, &Request{
		Method: http.MethodGet,
		URL:    "/ocean/v6/rank/info",
		Params: Params{
			{Key: "rank_cid", Value: 0},
			{Key: "rankid", Value: numericOrString(rankID)},
			{Key: "with_album_img", Value: 1},
			{Key: "zone", Value: ""},
		},
		Sign:     SignAndroid,
		ReadOnly: true,
	})
	if err != nil {
		return Chart{}, fmt.Errorf("读取榜单详情: %w", err)
	}

	data := resp.Envelope.Data
	if v := rawField(data, "info"); len(bytes.TrimSpace(v)) > 0 {
		items := rawList(v)
		if len(items) > 0 {
			data = items[0]
		} else {
			data = v
		}
	}
	var w chartWire
	if err := json.Unmarshal(data, &w); err != nil {
		return Chart{}, fmt.Errorf("解析榜单详情: %w", err)
	}
	chart := w.chart("")
	if chart.Name == "" && chart.ID == "" {
		return Chart{}, fmt.Errorf("解析榜单详情: data 为空或缺少榜单字段")
	}
	return chart, nil
}

// ChartSongs 读取榜单歌曲（分页）。chart.ID 为榜单 ID，chart.Cid 为可选往期 cid。
func (c *Client) ChartSongs(ctx context.Context, chart Chart, page int) ([]Song, bool, error) {
	rankID := strings.TrimSpace(chart.ID)
	if rankID == "" {
		return nil, false, fmt.Errorf("榜单缺少 ID，无法读取歌曲")
	}
	if page < 1 {
		page = 1
	}
	body, err := marshalJSONValue(Object{
		{Key: "show_portrait_mv", Value: 1},
		{Key: "show_type_total", Value: 1},
		{Key: "filter_original_remarks", Value: 1},
		{Key: "area_code", Value: 1},
		{Key: "pagesize", Value: chartPageSize},
		{Key: "rank_cid", Value: numericOrString(chart.Cid)},
		{Key: "type", Value: 1},
		{Key: "page", Value: page},
		{Key: "rank_id", Value: numericOrString(rankID)},
	})
	if err != nil {
		return nil, false, fmt.Errorf("构造榜单歌曲请求: %w", err)
	}

	resp, err := c.Do(ctx, &Request{
		Method:   http.MethodPost,
		URL:      "/openapi/kmr/v2/rank/audio",
		Body:     body,
		Sign:     SignAndroid,
		ReadOnly: true,
		Headers:  map[string]string{"kg-tid": "369"},
	})
	if err != nil {
		return nil, false, fmt.Errorf("读取榜单歌曲: %w", err)
	}

	songs, total, count := parseSongPage(resp.Envelope.Data)
	return songs, listHasMore(total, page, chartPageSize, count), nil
}

type chartWire struct {
	RankID       json.RawMessage   `json:"rankid"`
	RankIDAlt    json.RawMessage   `json:"rank_id"`
	RankIDAlt2   json.RawMessage   `json:"id"`
	RankCid      json.RawMessage   `json:"rank_cid"`
	RankName     string            `json:"rankname"`
	RankNameAlt  string            `json:"rank_name"`
	RankNameAlt2 string            `json:"name"`
	Intro        string            `json:"intro"`
	ImgURL       string            `json:"imgurl"`
	ImgURLAlt    string            `json:"img_url"`
	BannerURL    string            `json:"bannerurl"`
	BannerAlt    string            `json:"banner_url"`
	BannerAlt2   string            `json:"banner7url"`
	UpdateFreq   string            `json:"update_frequency"`
	SongTotal    json.RawMessage   `json:"song_total"`
	PlayTimes    json.RawMessage   `json:"play_times"`
	RankType     json.RawMessage   `json:"ranktype"`
	RankTypeAlt  json.RawMessage   `json:"rank_type"`
	Type         json.RawMessage   `json:"type"`
	Classify     json.RawMessage   `json:"classify"`
	SongInfo     []json.RawMessage `json:"songinfo"`
	Songs        []json.RawMessage `json:"songs"`
	Children     []json.RawMessage `json:"children"`
	// Extra.resp.all_total 是榜单实际曲目数（实网 rank/list 与 rank/info 都只给这里，
	// song_total 常缺失）。play_times 是播放次数，不能当曲目数。
	Extra struct {
		Resp struct {
			AllTotal json.RawMessage `json:"all_total"`
		} `json:"resp"`
	} `json:"extra"`
}

func (w chartWire) flatten(group string) []Chart {
	children := w.Children
	if len(children) == 0 {
		chart := w.chart(group)
		if chart.ID == "" && chart.Name == "" {
			return nil
		}
		return []Chart{chart}
	}

	out := make([]Chart, 0, len(children))
	groupName := firstText(w.RankName, w.RankNameAlt, w.RankNameAlt2, group)
	for _, raw := range children {
		var child chartWire
		if err := json.Unmarshal(raw, &child); err != nil {
			continue
		}
		out = append(out, child.flatten(groupName)...)
	}
	return out
}

func (w chartWire) chart(group string) Chart {
	previewRows := w.SongInfo
	if len(previewRows) == 0 {
		previewRows = w.Songs
	}
	if len(previewRows) > 3 {
		previewRows = previewRows[:3]
	}
	songTotal := rawInt64(w.SongTotal)
	if songTotal == 0 {
		// 实网 song_total 缺失，曲目数在 extra.resp.all_total；
		// play_times 是播放次数，不能回退到它（会把 10708320 当成曲目数）。
		songTotal = rawInt64(w.Extra.Resp.AllTotal)
	}
	rankType := rawInt64(firstRaw(w.RankType, w.RankTypeAlt, w.Type))
	return Chart{
		ID:              contentString(firstRaw(w.RankID, w.RankIDAlt, w.RankIDAlt2)),
		Cid:             contentString(w.RankCid),
		Name:            firstText(w.RankName, w.RankNameAlt, w.RankNameAlt2),
		Group:           group,
		Intro:           strings.TrimSpace(w.Intro),
		CoverURL:        normalizeCover(firstText(w.ImgURL, w.ImgURLAlt)),
		BannerURL:       normalizeCover(firstText(w.BannerURL, w.BannerAlt, w.BannerAlt2)),
		UpdateFrequency: strings.TrimSpace(w.UpdateFreq),
		SongCount:       int(songTotal),
		RankType:        int(rankType),
		Classify:        int(rawInt64(w.Classify)),
		PreviewSongs:    parseSongRows(previewRows),
	}
}
