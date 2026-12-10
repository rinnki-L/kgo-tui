package kugou

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// 探索发现端点的概念版固定身份。数值来自 docs/kugou-api.md §2 与上游
// util/discovery_cards.js：部分概念版端点对低 clientver 静默返回空数据。
const (
	conceptAppID         = "3116"
	conceptClientVersion = "11621"
	conceptPlatform      = "android"
	conceptAreaCode      = "1"
	conceptCardUserAgent = "Android16-1070-11621-130-0-DiscoveryCard-wifi"

	discoveryCardSize = 3
	playlistTagSize   = 30
)

// discoveryCardModules 是卡片 ID → 子请求 module 名（上游 CARD_MODULES）。
var discoveryCardModules = map[int]string{
	3001: "y_song_module_1",
	3004: "y_song_module_4",
	3005: "y_song_module_5",
	3006: "y_song_module_6",
	3007: "y_song_module_7",
	3014: "y_song_module_14",
	3032: "y_song_module_32",
	3101: "y_hot",
	3102: "y_tag",
	3103: "y_style",
	3104: "y_channel",
	3105: "y_longaudio",
	3106: "y_lab",
	3107: "y_aisong",
}

var discoveryModuleCards = func() map[string]int {
	out := make(map[string]int, len(discoveryCardModules))
	for id, module := range discoveryCardModules {
		out[module] = id
	}
	return out
}()

// discoveryCardTitles 是服务端未下发 card_title 时的中文兜底标题。
var discoveryCardTitles = map[int]string{
	3001: "私人专属好歌",
	3004: "小众宝藏佳作",
	3005: "潮流尝鲜",
	3006: "VIP专属推荐",
	3007: "喜欢这首歌的TA也喜欢",
	3014: "喜欢这首歌的TA也喜欢",
	3032: "喜欢这首歌的TA也喜欢",
	3101: "概念er新推",
	3102: "喜欢「xx」的TA也喜欢",
	3103: "曲风盲盒·随机心动",
	3104: "频道推荐",
	3105: "长音频推荐",
	3106: "概念实验室",
	3107: "AI免费听",
}

// discoveryDefaultCards 是客户端发现页的默认卡片顺序；3007 需要最近播放歌曲，
// 没有 source_mixsong 时按客户端行为剔除。
var discoveryDefaultCards = []int{3032, 3014, 3104, 3101, 3001, 3006, 3102, 3004, 3005, 3103, 3105, 3106, 3107}

// DiscoveryCard 是发现页的一张推荐卡片。Songs 与 Tags 二者至少有一个非空；
// 3103 曲风盲盒返回 Tags，每项自带一组歌，其余歌曲类卡片返回 Songs。
type DiscoveryCard struct {
	ID           int
	Module       string
	Title        string
	Desc         string
	DisplayStyle int
	CoverURL     string
	Songs        []Song
	Tags         []DiscoveryTag
}

// DiscoveryTag 是曲风盲盒卡片里的一个标签桶。
type DiscoveryTag struct {
	ID          int
	Name        string
	Desc        string
	CoverURL    string
	TopCoverURL string
	Songs       []Song
}

// PlaylistTag 是歌单广场的分类标签，ID 可直接作为 CategoryPlaylists 的 categoryID。
type PlaylistTag struct {
	ID       int
	Name     string
	Intro    string
	CoverURL string
	Count    int
}

// DiscoveryCards 拉取发现页全部默认推荐卡片。
//
// 批量代理端点每轮最多返回 3 张卡片：首轮用 youth_recommend 携带完整卡片列表，
// 之后用 listen 每轮补 3 张待取卡片，直到卡片取完或服务端不再返回新卡片。
// 首轮失败返回错误；后续补拉失败时保留已取到的卡片并正常返回，让页面按分区降级。
func (c *Client) DiscoveryCards(ctx context.Context) ([]DiscoveryCard, error) {
	remaining := append([]int{}, discoveryDefaultCards...)
	cards := make([]DiscoveryCard, 0, len(discoveryDefaultCards))
	seenModules := make(map[string]struct{}, len(discoveryDefaultCards))

	for round := 0; round < len(discoveryDefaultCards)+3 && len(remaining) > 0; round++ {
		endpoint := "youth_recommend"
		batch := remaining
		if round > 0 {
			endpoint = "listen"
			if len(batch) > discoveryCardSize {
				batch = batch[:discoveryCardSize]
			}
		}

		responses, err := c.fetchDiscoveryCards(ctx, endpoint, batch)
		if err != nil {
			if round == 0 {
				return nil, err
			}
			break
		}
		if len(responses) == 0 {
			break
		}

		returned := make(map[int]struct{}, len(responses))
		for _, item := range responses {
			if _, ok := seenModules[item.Module]; ok {
				continue
			}
			seenModules[item.Module] = struct{}{}
			id := discoveryModuleCards[item.Module]
			if id == 0 {
				continue
			}
			returned[id] = struct{}{}
			card, ok := parseDiscoveryCard([]byte(item.Body), id, item.Module)
			if ok {
				cards = append(cards, card)
			}
		}

		next := remaining[:0]
		for _, id := range remaining {
			if _, ok := returned[id]; !ok {
				next = append(next, id)
			}
		}
		if len(next) == len(remaining) {
			break
		}
		remaining = next
	}
	return cards, nil
}

// DiscoveryCard 直连单张卡片对应的子接口。3103 会返回 Tags，其余歌曲卡片返回 Songs。
func (c *Client) DiscoveryCard(ctx context.Context, cardID int) (DiscoveryCard, error) {
	sub, err := c.buildCardSubRequest(cardID, c.cfg.Now().Unix(), "")
	if err != nil {
		return DiscoveryCard{}, err
	}
	resp, err := c.Do(ctx, &Request{
		Method:             sub.method,
		URL:                sub.url,
		Params:             sub.params,
		Body:               sub.body,
		Sign:               SignNone,
		ClearDefaultParams: true,
		ReadOnly:           true,
		Headers: map[string]string{
			"User-Agent":   conceptCardUserAgent,
			"Content-Type": "application/json; charset=utf-8",
		},
	})
	if err != nil {
		return DiscoveryCard{}, fmt.Errorf("读取发现卡片 %d: %w", cardID, err)
	}
	card, ok := parseDiscoveryCard(resp.Envelope.Data, cardID, discoveryCardModules[cardID])
	if !ok {
		return DiscoveryCard{}, fmt.Errorf("解析发现卡片 %d: data 为空或不是对象", cardID)
	}
	return card, nil
}

// PlaylistTags 读取歌单广场的分类标签。
func (c *Client) PlaylistTags(ctx context.Context) ([]PlaylistTag, error) {
	body, err := marshalJSONValue(Object{
		{Key: "tag_type", Value: "collection"},
		{Key: "tag_id", Value: 0},
		{Key: "source", Value: 3},
	})
	if err != nil {
		return nil, fmt.Errorf("构造歌单分类请求: %w", err)
	}

	resp, err := c.Do(ctx, &Request{
		Method:   http.MethodPost,
		URL:      "/pubsongs/v1/get_tags_by_type",
		Body:     body,
		Sign:     SignAndroid,
		ReadOnly: true,
	})
	if err != nil {
		return nil, fmt.Errorf("读取歌单分类: %w", err)
	}

	items := rawList(resp.Envelope.Data, "list", "lists", "info", "data", "tag_list")
	tags := make([]PlaylistTag, 0, len(items))
	for _, raw := range items {
		var w playlistTagWire
		if err := json.Unmarshal(raw, &w); err != nil {
			continue
		}
		// 实网 /pubsongs/v1/get_tags_by_type 返回「父分类 + son[] 叶子」两层：
		// 只有叶子 tag_id 能作为 CategoryPlaylists 的 categoryid（父 id 返回空列表），
		// 所以这里把 son 展平，父分类名放进 Intro 保留分组语境。
		if len(w.Son) > 0 {
			parent := w.tag()
			for _, childRaw := range w.Son {
				var child playlistTagWire
				if err := json.Unmarshal(childRaw, &child); err != nil {
					continue
				}
				tag := child.tag()
				if tag.Name == "" {
					continue
				}
				if tag.Intro == "" {
					tag.Intro = parent.Name
				}
				tags = append(tags, tag)
			}
			continue
		}
		tag := w.tag()
		if tag.Name == "" {
			continue
		}
		tags = append(tags, tag)
	}
	return tags, nil
}

// CategoryPlaylists 读取某个分类下的歌单（分页）。categoryID 来自 PlaylistTags.ID，
// 0 表示推荐分类。该端点不在 docs/kugou-api.md 的清单里，协议取自上游
// module/top_playlist.js（/v2/special_recommend），返回 total 缺失时按整页推断 hasMore。
func (c *Client) CategoryPlaylists(ctx context.Context, categoryID, page int) ([]Playlist, bool, error) {
	if page < 1 {
		page = 1
	}
	uid := strings.TrimSpace(c.Cookie().UserID)
	if uid == "" {
		uid = "0"
	}
	now := c.cfg.Now().Unix()
	body, err := marshalJSONValue(Object{
		{Key: "appid", Value: c.cfg.AppID},
		{Key: "mid", Value: c.Cookie().Mid},
		{Key: "clientver", Value: c.cfg.ClientVersion},
		{Key: "platform", Value: "android"},
		{Key: "clienttime", Value: now},
		{Key: "userid", Value: numericOrString(uid)},
		{Key: "module_id", Value: 1},
		{Key: "page", Value: page},
		{Key: "pagesize", Value: playlistTagSize},
		{Key: "special_recommend", Value: Object{
			{Key: "withtag", Value: 1},
			{Key: "withsong", Value: 1},
			{Key: "sort", Value: 1},
			{Key: "ugc", Value: 1},
			{Key: "is_selected", Value: 0},
			{Key: "withrecommend", Value: 1},
			{Key: "area_code", Value: 1},
			{Key: "categoryid", Value: categoryID},
		}},
		{Key: "req_multi", Value: 1},
		{Key: "retrun_min", Value: 5},
		{Key: "return_special_falg", Value: 1},
	})
	if err != nil {
		return nil, false, fmt.Errorf("构造分类歌单请求: %w", err)
	}

	resp, err := c.Do(ctx, &Request{
		Method:   http.MethodPost,
		URL:      "/v2/special_recommend",
		Body:     body,
		Sign:     SignAndroid,
		Headers:  map[string]string{"x-router": "specialrec.service.kugou.com"},
		ReadOnly: true,
	})
	if err != nil {
		return nil, false, fmt.Errorf("读取分类歌单: %w", err)
	}

	data := resp.Envelope.Data
	items := rawList(data, "special_list", "list", "lists", "info", "data")
	playlists := make([]Playlist, 0, len(items))
	for _, raw := range items {
		var w categoryPlaylistWire
		if err := json.Unmarshal(raw, &w); err != nil {
			continue
		}
		playlists = append(playlists, w.playlist())
	}
	return playlists, listHasMore(rawField(data, "total"), page, playlistTagSize, len(items)), nil
}

// --- 发现卡片子请求 ---

type cardSubRequest struct {
	url    string
	params Params
	body   []byte
	method string
	module string
}

func (c *Client) fetchDiscoveryCards(ctx context.Context, endpoint string, cardIDs []int) ([]cardResponseWire, error) {
	clienttime := c.cfg.Now().Unix()
	requests := make([]Object, 0, len(cardIDs))
	for _, id := range cardIDs {
		sub, err := c.buildCardSubRequest(id, clienttime, "")
		if err != nil {
			return nil, err
		}
		requests = append(requests, Object{
			{Key: "url", Value: sub.url},
			{Key: "body", Value: string(sub.body)},
			{Key: "method", Value: sub.method},
			{Key: "headers", Value: ""},
			{Key: "module", Value: sub.module},
		})
	}
	body, err := marshalJSONValue(Object{{Key: "requests", Value: requests}})
	if err != nil {
		return nil, fmt.Errorf("构造发现卡片批量请求: %w", err)
	}

	params := discoveryTopParams(c, clienttime)
	if endpoint == "youth_recommend" {
		params = append(params,
			Param{Key: "card_size", Value: discoveryCardSize},
			Param{Key: "card_rank", Value: intsCSV(cardIDs)},
		)
	}

	resp, err := c.Do(ctx, &Request{
		Method:             http.MethodPost,
		URL:                "/card/v1/pxy/" + endpoint,
		Params:             params,
		Body:               body,
		Sign:               SignAndroid,
		ClearDefaultParams: true,
		ReadOnly:           true,
		Headers: map[string]string{
			"User-Agent":   conceptCardUserAgent,
			"Content-Type": "application/json; charset=utf-8",
		},
	})
	if err != nil {
		return nil, fmt.Errorf("读取发现卡片: %w", err)
	}

	var out []cardResponseWire
	for _, raw := range rawList(resp.Envelope.Data, "responses") {
		var item cardResponseWire
		if err := json.Unmarshal(raw, &item); err != nil {
			continue
		}
		if item.Module == "" {
			continue
		}
		out = append(out, item)
	}
	return out, nil
}

type cardResponseWire struct {
	Module string          `json:"module"`
	Status json.RawMessage `json:"status"`
	Body   string          `json:"body"`
}

func discoveryTopParams(c *Client, clienttime int64) Params {
	cookie := c.Cookie()
	userID := strings.TrimSpace(cookie.UserID)
	if userID == "" {
		userID = "0"
	}
	return Params{
		{Key: "dfid", Value: defaultString(cookie.DFID, "-")},
		{Key: "mid", Value: cookie.Mid},
		{Key: "uuid", Value: "-"},
		{Key: "appid", Value: conceptAppID},
		{Key: "clientver", Value: conceptClientVersion},
		{Key: "clienttime", Value: clienttime},
		{Key: "token", Value: cookie.Token},
		{Key: "userid", Value: userID},
	}
}

// buildCardSubRequest 复现客户端为每张卡片构造的子请求：query 与 body 都按
// 概念版固定身份生成，signature 为子请求独立签名。
func (c *Client) buildCardSubRequest(cardID int, clienttime int64, sourceMix string) (cardSubRequest, error) {
	module := discoveryCardModules[cardID]
	if module == "" {
		return cardSubRequest{}, fmt.Errorf("未知的发现卡片 ID: %d", cardID)
	}

	cookie := c.Cookie()
	userID := strings.TrimSpace(cookie.UserID)
	if userID == "" {
		userID = "0"
	}
	common := Params{
		{Key: "area_code", Value: conceptAreaCode},
		{Key: "mid", Value: cookie.Mid},
		{Key: "userid", Value: userID},
		{Key: "uuid", Value: "-"},
		{Key: "platform", Value: conceptPlatform},
		{Key: "token", Value: cookie.Token},
		{Key: "dfid", Value: defaultString(cookie.DFID, "-")},
		{Key: "appid", Value: conceptAppID},
		{Key: "clientver", Value: conceptClientVersion},
		{Key: "clienttime", Value: clienttime},
	}

	path := "/youth/v1/song/single_card_recommend"
	method := http.MethodPost
	params := common.Clone()
	var body []byte
	var err error

	switch cardID {
	case 3103:
		params = append(params,
			Param{Key: "ver", Value: "v2"},
			Param{Key: "module_id", Value: "1"},
		)
		body, err = marshalJSONValue(Object{
			{Key: "source_mixsong", Value: sourceMix},
			{Key: "tagid", Value: ""},
			{Key: "u_info", Value: ""},
		})
		path = "/youth/v1/song/tag_card_recommend"
	case 3104:
		params = append(params,
			Param{Key: "bi_index", Value: "0"},
			Param{Key: "label", Value: ""},
		)
		body, err = marshalJSONValue(Object{
			{Key: "uuid", Value: "-"},
			{Key: "platform", Value: conceptPlatform},
			{Key: "clientver", Value: 11621},
			{Key: "dfid", Value: defaultString(cookie.DFID, "-")},
			{Key: "clienttime", Value: clienttime},
			{Key: "vip_flags", Value: 3},
			{Key: "action", Value: "login"},
			{Key: "userid", Value: numericOrString(userID)},
			{Key: "vip_type", Value: 6},
			{Key: "playlist_ver", Value: 2},
			{Key: "area_code", Value: conceptAreaCode},
			{Key: "u_info", Value: ""},
			{Key: "appid", Value: conceptAppID},
			{Key: "mid", Value: cookie.Mid},
			{Key: "m_type", Value: 1},
		})
		path = "/youth/api/channel/v3/get_featured_channel"
	case 3105:
		params = append(params,
			Param{Key: "module_id", Value: "1"},
			Param{Key: "card_id", Value: "3105"},
		)
		body, err = marshalJSONValue(Object{{Key: "album_playlist", Value: []Object{}}})
		path = "/youth/v1/song/longaudio_recommend"
	case 3106:
		params = append(params,
			Param{Key: "module_id", Value: "1"},
			Param{Key: "card_id", Value: "3105"},
		)
		method = http.MethodGet
		path = "/youth/v1/song/lab_feature_list"
	case 3107:
		body, err = marshalJSONValue(Object{
			{Key: "page", Value: 1},
			{Key: "pagesize", Value: 6},
			{Key: "source", Value: 1},
		})
		path = "/concepts/v1/ai/recommend_song"
	default:
		pageSize := 30
		if cardID == 3004 || cardID == 3006 {
			pageSize = 10
		}
		params = append(params,
			Param{Key: "ver", Value: "v2"},
			Param{Key: "module_id", Value: "1"},
			Param{Key: "card_id", Value: fmt.Sprint(cardID)},
			Param{Key: "pagesize", Value: fmt.Sprint(pageSize)},
		)
		body, err = marshalJSONValue(Object{
			{Key: "source_mixsong", Value: sourceMix},
			{Key: "tagid", Value: ""},
			{Key: "u_info", Value: ""},
		})
	}
	if err != nil {
		return cardSubRequest{}, fmt.Errorf("构造发现卡片 %d 请求体: %w", cardID, err)
	}

	signature := SignatureAndroid(params, body, c.cfg.SignSalt)
	params = params.Set("signature", signature)
	baseURL := strings.TrimSuffix(c.cfg.BaseURL, "/")
	rawURL := baseURL + path + "?" + params.QueryValues().Encode()

	return cardSubRequest{
		url:    rawURL,
		params: params,
		body:   body,
		method: method,
		module: module,
	}, nil
}

// parseDiscoveryCard 解析子接口的 data。歌曲卡片优先读 song_list；3103 读 tag_list。
func parseDiscoveryCard(raw json.RawMessage, fallbackID int, module string) (DiscoveryCard, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) || raw[0] != '{' {
		return DiscoveryCard{}, false
	}
	// 批量代理里的 body 是子接口原始响应（含 status/data 外壳）；
	// 直连子接口时传入的已经是 data。两种形态都收敛到 data 对象。
	if len(bytes.TrimSpace(rawField(raw, "card_info", "song_list", "tag_list"))) == 0 {
		if data := rawField(raw, "data"); len(bytes.TrimSpace(data)) > 0 && data[0] == '{' {
			raw = bytes.TrimSpace(data)
		}
	}
	var w discoveryCardWire
	if err := json.Unmarshal(raw, &w); err != nil {
		return DiscoveryCard{}, false
	}
	card := DiscoveryCard{
		ID:           fallbackID,
		Module:       module,
		Title:        firstText(w.CardInfo.CardTitle, w.CardTitle, discoveryCardTitles[fallbackID]),
		Desc:         firstText(w.CardInfo.CardDesc, w.CardDesc),
		DisplayStyle: int(w.CardInfo.DisplayStyle),
		CoverURL:     normalizeCover(firstText(w.CardInfo.CoverPic, w.CoverPic)),
		Songs:        parseSongRows(w.SongList),
	}
	if len(card.Songs) == 0 {
		// 3107（AI 免费听）等卡片把歌曲放在 list，项结构与 song_list 相同。
		card.Songs = parseSongRows(w.List)
	}
	if card.ID == 0 {
		card.ID = int(w.CardInfo.CardID)
	}
	tags := make([]DiscoveryTag, 0, len(w.TagList))
	for _, tw := range w.TagList {
		tag := DiscoveryTag{
			ID:          int(rawInt64(tw.LabelID)),
			Name:        tw.LabelName,
			Desc:        tw.LabelDesc,
			CoverURL:    normalizeCover(tw.CoverPic),
			TopCoverURL: normalizeCover(tw.TopCoverPic),
			Songs:       parseSongRows(tw.SongList),
		}
		if tag.Name == "" && len(tag.Songs) == 0 {
			continue
		}
		tags = append(tags, tag)
	}
	card.Tags = tags
	return card, true
}

type discoveryCardWire struct {
	CardInfo struct {
		CardID       int    `json:"card_id"`
		CardTitle    string `json:"card_title"`
		CardDesc     string `json:"card_desc"`
		DisplayStyle int    `json:"display_style"`
		CoverPic     string `json:"cover_pic"`
	} `json:"card_info"`
	CardID       int               `json:"card_id"`
	CardTitle    string            `json:"card_title"`
	CardDesc     string            `json:"card_desc"`
	DisplayStyle int               `json:"display_style"`
	CoverPic     string            `json:"cover_pic"`
	SongList     []json.RawMessage `json:"song_list"`
	// 部分卡片（如 3107 AI 免费听）把歌曲放在 data.list，而不是 song_list。
	// 频道/实验室卡片的 list 项没有歌曲身份字段，decodeSong 会跳过，不会误判。
	List    []json.RawMessage `json:"list"`
	TagList []struct {
		LabelID     json.RawMessage   `json:"label_id"`
		LabelName   string            `json:"label_name"`
		LabelDesc   string            `json:"label_desc"`
		CoverPic    string            `json:"cover_pic"`
		TopCoverPic string            `json:"top_cover_pic"`
		SongList    []json.RawMessage `json:"song_list"`
	} `json:"tag_list"`
}

type playlistTagWire struct {
	ID        json.RawMessage `json:"tag_id"`
	IDAlt     json.RawMessage `json:"tagid"`
	IDAlt2    json.RawMessage `json:"id"`
	Name      string          `json:"tag_name"`
	NameAlt   string          `json:"tagname"`
	NameAlt2  string          `json:"name"`
	Intro     string          `json:"intro"`
	Cover     string          `json:"img"`
	CoverAlt  string          `json:"imgurl"`
	Count     json.RawMessage `json:"count"`
	SongCount json.RawMessage `json:"song_count"`
	Special   json.RawMessage `json:"special_count"`
	// 实网响应是两层结构：父分类带 son[]，叶子只有 tag_id/tag_name/parent_id/sort。
	Son []json.RawMessage `json:"son"`
}

func (t playlistTagWire) tag() PlaylistTag {
	count := rawInt64(t.Count)
	if count == 0 {
		count = rawInt64(t.SongCount)
	}
	if count == 0 {
		count = rawInt64(t.Special)
	}
	return PlaylistTag{
		ID:       int(rawInt64(firstRaw(t.ID, t.IDAlt, t.IDAlt2))),
		Name:     firstText(t.Name, t.NameAlt, t.NameAlt2),
		Intro:    strings.TrimSpace(t.Intro),
		CoverURL: normalizeCover(firstText(t.Cover, t.CoverAlt)),
		Count:    int(count),
	}
}

type categoryPlaylistWire struct {
	SpecialID  json.RawMessage `json:"specialid"`
	GID        json.RawMessage `json:"gid"`
	GlobalID   json.RawMessage `json:"global_collection_id"`
	Name       string          `json:"specialname"`
	NameAlt    string          `json:"name"`
	Cover      string          `json:"img"`
	CoverAlt   string          `json:"imgurl"`
	Nickname   string          `json:"nickname"`
	SongCount  json.RawMessage `json:"song_count"`
	SongCount2 json.RawMessage `json:"songcount"`
	Collect    json.RawMessage `json:"collect_count"`
	ListID     json.RawMessage `json:"listid"`
}

func (p categoryPlaylistWire) playlist() Playlist {
	count := rawInt64(p.SongCount)
	if count == 0 {
		count = rawInt64(p.SongCount2)
	}
	if count == 0 {
		count = rawInt64(p.Collect)
	}
	id := contentString(firstRaw(p.GlobalID, p.GID))
	if id == "" {
		id = contentString(p.SpecialID)
	}
	return Playlist{
		ID:       id,
		ListID:   contentString(p.SpecialID),
		Name:     firstText(p.Name, p.NameAlt),
		CoverURL: normalizeCover(firstText(p.Cover, p.CoverAlt)),
		Owner:    strings.TrimSpace(p.Nickname),
		Count:    int(count),
	}
}

// --- 通用解析工具（explore/artist/album/chart 共用，均只读） ---

func rawField(raw json.RawMessage, keys ...string) json.RawMessage {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil
	}
	for _, key := range keys {
		if v, ok := obj[key]; ok {
			return v
		}
	}
	return nil
}

// rawList 从 data 里按候选键取数组，兼容 data 本身是数组的端点。
func rawList(raw json.RawMessage, keys ...string) []json.RawMessage {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return []json.RawMessage{}
	}
	if raw[0] == '[' {
		var arr []json.RawMessage
		if err := json.Unmarshal(raw, &arr); err != nil {
			return []json.RawMessage{}
		}
		if arr == nil {
			return []json.RawMessage{}
		}
		return arr
	}
	if raw[0] != '{' {
		return []json.RawMessage{}
	}
	for _, key := range keys {
		v := rawField(raw, key)
		if len(bytes.TrimSpace(v)) == 0 {
			continue
		}
		out := rawList(v, keys...)
		if len(out) > 0 {
			return out
		}
	}
	return []json.RawMessage{}
}

func firstRaw(values ...json.RawMessage) json.RawMessage {
	for _, v := range values {
		if len(bytes.TrimSpace(v)) > 0 && !bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			return v
		}
	}
	return nil
}

func listHasMore(totalRaw json.RawMessage, page, pageSize, count int) bool {
	if len(bytes.TrimSpace(totalRaw)) > 0 {
		total := rawInt64(totalRaw)
		return total > 0 && int64(page*pageSize) < total
	}
	return count >= pageSize
}

func intsCSV(ids []int) string {
	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		parts = append(parts, fmt.Sprint(id))
	}
	return strings.Join(parts, ",")
}

func parseSongRows(rows []json.RawMessage) []Song {
	out := make([]Song, 0, len(rows))
	for _, raw := range rows {
		if song, ok := decodeSong(raw); ok {
			out = append(out, song)
		}
	}
	return out
}

func parseSongPage(data json.RawMessage) ([]Song, json.RawMessage, int) {
	items := rawList(data, "songlist", "songs", "info", "list", "lists", "audios", "audio_groups", "song_list")
	return parseSongRows(items), firstRaw(rawField(data, "total", "count", "song_count")), len(items)
}
