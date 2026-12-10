package kugou

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// 云歌单端点的分页与翻页上限。我的歌单页一次拉一页 self-built/collected；
// 歌曲页沿用上游默认 300。上限只是防御异常响应，正常歌单远达不到。
const (
	playlistPageSize     = 100
	playlistSongPageSize = 300
	playlistMaxPages     = 20
)

// Playlists 读取「我的歌单」：先按 /v7/get_all_list 分页拉完全部，再映射成 Playlist。
// 只保留歌单，过滤掉同列表里混入的收藏专辑（v1 不接专辑）。
func (c *Client) Playlists(ctx context.Context) ([]Playlist, error) {
	token, userID, err := c.playlistSession()
	if err != nil {
		return nil, err
	}

	out := make([]Playlist, 0)
	for page := 1; page <= playlistMaxPages; page++ {
		items, hasMore, err := c.playlistPage(ctx, token, userID, page)
		if err != nil {
			return nil, err
		}
		out = append(out, items...)
		if !hasMore || len(items) == 0 {
			break
		}
	}
	return out, nil
}

// playlistPage 拉取一页我的歌单。hasMore 优先用响应 total，否则按整页判定。
func (c *Client) playlistPage(ctx context.Context, token, userID string, page int) ([]Playlist, bool, error) {
	body, err := marshalJSONValue(Object{
		{Key: "userid", Value: numericOrString(userID)},
		{Key: "token", Value: token},
		{Key: "total_ver", Value: 979},
		{Key: "type", Value: 2},
		{Key: "page", Value: page},
		{Key: "pagesize", Value: playlistPageSize},
	})
	if err != nil {
		return nil, false, fmt.Errorf("构造我的歌单请求: %w", err)
	}

	resp, err := c.Do(ctx, &Request{
		Method: http.MethodPost,
		URL:    "/v7/get_all_list",
		Params: Params{
			{Key: "plat", Value: 1},
			{Key: "userid", Value: numericOrString(userID)},
			{Key: "token", Value: token},
		},
		Body:     body,
		Sign:     SignAndroid,
		Headers:  map[string]string{"x-router": "cloudlist.service.kugou.com"},
		ReadOnly: true,
	})
	if err != nil {
		c.clearSessionOnInvalid(resp)
		return nil, false, fmt.Errorf("读取我的歌单: %w", err)
	}

	payload, rawItems, err := cloudItems(resp, "我的歌单")
	if err != nil {
		return nil, false, err
	}

	out := make([]Playlist, 0, len(rawItems))
	for _, raw := range rawItems {
		var item playlistItem
		if err := json.Unmarshal(raw, &item); err != nil {
			continue // 单条坏数据不拖垮整页
		}
		pl, ok := item.playlist(userID)
		if !ok {
			continue
		}
		out = append(out, pl)
	}

	hasMore := cloudHasMore(payload, page, playlistPageSize, len(rawItems))
	return out, hasMore, nil
}

// otherPlaylistSongs 用公开接口读取他人/收藏歌单曲目。
// 实网：必须用 list_create_gid（原始作者的 global_collection_id）+ 公开接口；
// 用自己的 global_collection_id 或云歌单接口都会得到 0 条。
func (c *Client) otherPlaylistSongs(ctx context.Context, globalID string, page int) ([]Song, bool, error) {
	const pageSize = 30
	globalID = strings.TrimSpace(globalID)
	if globalID == "" {
		return nil, false, fmt.Errorf("收藏歌单缺少原始 global_collection_id，无法读取歌曲")
	}
	resp, err := c.Do(ctx, &Request{
		Method: http.MethodGet,
		URL:    "/v2/get_other_list_file_nofilt",
		Params: Params{
			{Key: "global_collection_id", Value: globalID},
			{Key: "page", Value: page},
			{Key: "pagesize", Value: pageSize},
			{Key: "begin_idx", Value: (page - 1) * pageSize},
			{Key: "plat", Value: 1},
			{Key: "type", Value: 1},
			{Key: "mode", Value: 1},
			{Key: "extend_fields", Value: "fav_count,audio_group"},
		},
		Sign:     SignAndroid,
		ReadOnly: true,
		Headers:  map[string]string{"x-router": "pubsongs.kugou.com"},
	})
	if err != nil {
		return nil, false, fmt.Errorf("读取收藏歌单歌曲: %w", err)
	}

	items := rawList(resp.Envelope.Data, "songs")
	out := make([]Song, 0, len(items))
	for _, raw := range items {
		var item playlistSongItem
		if err := json.Unmarshal(raw, &item); err != nil {
			continue
		}
		if song, ok := item.song(); ok {
			out = append(out, song)
		}
	}
	total := rawField(resp.Envelope.Data, "count")
	return out, listHasMore(total, page, pageSize, len(items)), nil
}

// PlaylistSongs 读取我的歌单曲目（分页）。page 从 1 开始；hasMore 优先用
// 响应 total/count，否则按整页判定。playlist.ListID 为空时直接报错，
// 不拿 global_collection_id 冒充 listid（两者语义不同）。
func (c *Client) PlaylistSongs(ctx context.Context, playlist Playlist, page int) (songs []Song, hasMore bool, err error) {
	token, userID, err := c.playlistSession()
	if err != nil {
		return nil, false, err
	}
	listID := strings.TrimSpace(playlist.ListID)
	if listID == "" {
		return nil, false, fmt.Errorf("歌单缺少 listid，无法读取歌曲，请刷新我的歌单后重试")
	}
	if page < 1 {
		page = 1
	}
	// 上游云歌单：type 0=自建/默认（含「我喜欢」），1=收藏。
	listType := 0
	if !playlist.Own {
		listType = 1
	}

	// 收藏歌单（他人歌单）在 /v4/get_list_all_file_v3 下恒返回空列表（实网 count=0），
	// 即使 listid/type/userid 都正确。只能走公开接口，并且要用原始作者的
	// global_collection_id（list_create_gid），用自己的 id 同样为空。
	if !playlist.Own && strings.TrimSpace(playlist.CreatorGID) != "" {
		return c.otherPlaylistSongs(ctx, playlist.CreatorGID, page)
	}

	body, err := marshalJSONValue(Object{
		{Key: "listid", Value: numericOrString(listID)},
		{Key: "userid", Value: numericOrString(userID)},
		{Key: "type", Value: listType},
		{Key: "page", Value: page},
		{Key: "pagesize", Value: playlistSongPageSize},
		{Key: "area_code", Value: 1},
		{Key: "allplatform", Value: 1},
		{Key: "show_cover", Value: 1},
		{Key: "token", Value: token},
	})
	if err != nil {
		return nil, false, fmt.Errorf("构造歌单歌曲请求: %w", err)
	}

	resp, err := c.Do(ctx, &Request{
		Method:   http.MethodPost,
		URL:      "/v4/get_list_all_file_v3",
		Body:     body,
		Sign:     SignAndroid,
		Headers:  map[string]string{"x-router": "cloudlist.service.kugou.com"},
		ReadOnly: true,
	})
	if err != nil {
		c.clearSessionOnInvalid(resp)
		return nil, false, fmt.Errorf("读取歌单歌曲: %w", err)
	}

	payload, rawItems, err := cloudItems(resp, "歌单歌曲")
	if err != nil {
		return nil, false, err
	}
	items := make([]Song, 0, len(rawItems))
	for _, raw := range rawItems {
		var item playlistSongItem
		if err := json.Unmarshal(raw, &item); err != nil {
			continue
		}
		if song, ok := item.song(); ok {
			items = append(items, song)
		}
	}

	hasMore = cloudHasMore(payload, page, playlistSongPageSize, len(rawItems))
	return items, hasMore, nil
}

// PlaylistDetails 用 /v3/get_list_info 按 global_collection_id 批量刷新歌单元信息。
// MusicAPI 当前没有详情方法，列表页用 Playlists 的字段已够；此方法留给详情页
// 刷新封面/曲目数，行为与 docs/kugou-api.md 的歌单详情一致（免登录可读）。
func (c *Client) PlaylistDetails(ctx context.Context, ids []string) ([]Playlist, error) {
	cookie := c.Cookie()
	token := strings.TrimSpace(cookie.Token)
	userID := strings.TrimSpace(cookie.UserID)

	data := make([]Object, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		data = append(data, Object{{Key: "global_collection_id", Value: id}})
	}
	if len(data) == 0 {
		return []Playlist{}, nil
	}

	uid := userID
	if uid == "" {
		uid = "0"
	}
	body, err := marshalJSONValue(Object{
		{Key: "data", Value: data},
		{Key: "userid", Value: numericOrString(uid)},
		{Key: "token", Value: token},
	})
	if err != nil {
		return nil, fmt.Errorf("构造歌单详情请求: %w", err)
	}

	resp, err := c.Do(ctx, &Request{
		Method:   http.MethodPost,
		URL:      "/v3/get_list_info",
		Body:     body,
		Sign:     SignAndroid,
		Headers:  map[string]string{"x-router": "pubsongs.kugou.com"},
		ReadOnly: true,
	})
	if err != nil {
		c.clearSessionOnInvalid(resp)
		return nil, fmt.Errorf("读取歌单详情: %w", err)
	}

	_, rawItems, err := cloudItems(resp, "歌单详情")
	if err != nil {
		return nil, err
	}
	out := make([]Playlist, 0, len(rawItems))
	for _, raw := range rawItems {
		var item playlistItem
		if err := json.Unmarshal(raw, &item); err != nil {
			continue
		}
		if pl, ok := item.playlist(userID); ok {
			out = append(out, pl)
		}
	}
	return out, nil
}

// AddSongs 向歌单加歌（v6/add_song）。写操作不重试：超时可能已成功，
// 重试会重复加歌；失败后由 UI 提示用户手动重试。
func (c *Client) AddSongs(ctx context.Context, playlistID string, songs []Song) error {
	token, userID, err := c.playlistSession()
	if err != nil {
		return err
	}
	listID := strings.TrimSpace(playlistID)
	if listID == "" {
		return fmt.Errorf("歌单缺少 listid，无法加歌")
	}
	if len(songs) == 0 {
		return nil
	}

	data := make([]Object, 0, len(songs))
	for _, song := range songs {
		hash := strings.ToLower(strings.TrimSpace(song.Hash))
		if hash == "" {
			return fmt.Errorf("歌曲 %q 缺少 hash，无法加入歌单", song.Title)
		}
		name := strings.TrimSpace(song.Title)
		if name == "" {
			name = hash
		}
		data = append(data, Object{
			{Key: "number", Value: 1},
			{Key: "name", Value: name},
			{Key: "hash", Value: hash},
			{Key: "size", Value: 0},
			{Key: "sort", Value: 0},
			{Key: "timelen", Value: 0},
			{Key: "bitrate", Value: 0},
			{Key: "album_id", Value: cloudNumber(song.AlbumID)},
			{Key: "mixsongid", Value: cloudNumber(song.MixID)},
		})
	}

	now := c.cfg.Now().Unix()
	body, err := marshalJSONValue(Object{
		{Key: "userid", Value: numericOrString(userID)},
		{Key: "token", Value: token},
		{Key: "listid", Value: numericOrString(listID)},
		{Key: "list_ver", Value: 0},
		{Key: "type", Value: 0},
		{Key: "slow_upload", Value: 1},
		{Key: "scene", Value: "false;null"},
		{Key: "data", Value: data},
	})
	if err != nil {
		return fmt.Errorf("构造加歌请求: %w", err)
	}

	resp, err := c.Do(ctx, &Request{
		Method: http.MethodPost,
		URL:    "/cloudlist.service/v6/add_song",
		Params: Params{
			{Key: "last_time", Value: now},
			{Key: "last_area", Value: "gztx"},
			{Key: "userid", Value: userID},
			{Key: "token", Value: token},
		},
		Body: body,
		Sign: SignAndroid,
	})
	if err != nil {
		c.clearSessionOnInvalid(resp)
		return fmt.Errorf("加入歌单失败: %w", err)
	}
	return cloudWriteConfirmed(resp, "加入歌单")
}

// RemoveSongs 按 fileid 从歌单删歌（v4/delete_songs）。写操作不重试。
// 缺失 fileid 时不猜、不按 hash 反查；调用方应从歌单歌曲列表带 FileID，
// 「我喜欢」的取消收藏由 Favorite 负责先定位 fileid。
func (c *Client) RemoveSongs(ctx context.Context, playlistID string, songs []Song) error {
	token, userID, err := c.playlistSession()
	if err != nil {
		return err
	}
	listID := strings.TrimSpace(playlistID)
	if listID == "" {
		return fmt.Errorf("歌单缺少 listid，无法删歌")
	}
	if len(songs) == 0 {
		return nil
	}

	data := make([]Object, 0, len(songs))
	for _, song := range songs {
		fileID := strings.TrimSpace(song.FileID)
		if fileID == "" {
			return fmt.Errorf("歌曲 %q 缺少 fileid，无法从歌单删除", song.Title)
		}
		if _, err := strconv.ParseInt(fileID, 10, 64); err != nil {
			return fmt.Errorf("歌曲 %q 的 fileid %q 不是数字，无法删除", song.Title, fileID)
		}
		data = append(data, Object{{Key: "fileid", Value: numericOrString(fileID)}})
	}

	body, err := marshalJSONValue(Object{
		{Key: "listid", Value: numericOrString(listID)},
		{Key: "userid", Value: numericOrString(userID)},
		{Key: "data", Value: data},
		{Key: "type", Value: 0},
		{Key: "token", Value: token},
		{Key: "list_ver", Value: 0},
	})
	if err != nil {
		return fmt.Errorf("构造删歌请求: %w", err)
	}

	resp, err := c.Do(ctx, &Request{
		Method:  http.MethodPost,
		URL:     "/v4/delete_songs",
		Body:    body,
		Sign:    SignAndroid,
		Headers: map[string]string{"x-router": "cloudlist.service.kugou.com"},
	})
	if err != nil {
		c.clearSessionOnInvalid(resp)
		return fmt.Errorf("从歌单删除歌曲失败: %w", err)
	}
	return cloudWriteConfirmed(resp, "从歌单删除歌曲")
}

// cloudWriteConfirmed 要求写请求显式返回 status：Do 只在有 status 时判定业务失败，
// 缺字段不能当成成功（否则 UI 会误报已收藏/已删除）。
func cloudWriteConfirmed(resp *Response, action string) error {
	if resp == nil || !resp.Envelope.HasStatus {
		return fmt.Errorf("%s失败：酷狗未返回 status，无法确认操作结果，请手动刷新后重试", action)
	}
	if !resp.Envelope.OK() {
		return fmt.Errorf("%s失败: %w", action, resp.Envelope.Err())
	}
	return nil
}

// playlistSession 返回登录态。我的歌单/加删歌都要求 token+userid。
func (c *Client) playlistSession() (token, userID string, err error) {
	cookie := c.Cookie()
	token = strings.TrimSpace(cookie.Token)
	userID = strings.TrimSpace(cookie.UserID)
	if token == "" || userID == "" || userID == "0" {
		return "", "", fmt.Errorf("该操作需要登录: %w", ErrNotLoggedIn)
	}
	return token, userID, nil
}

// --- 线格式与映射 ---

// cloudListPayload 是云歌单响应 data 的宽松容器：上游不同版本把列表放在
// info/lists/list/songs 之一，这里按顺序取第一个存在的字段。
type cloudListPayload struct {
	Info    json.RawMessage `json:"info"`
	Lists   json.RawMessage `json:"lists"`
	List    json.RawMessage `json:"list"`
	Songs   json.RawMessage `json:"songs"`
	Total   json.RawMessage `json:"total"`
	Count   json.RawMessage `json:"count"`
	ListVer json.RawMessage `json:"list_ver"`
}

// cloudItems 解码 data；data 本身是数组（如 /v3/get_list_info）时直接使用。
func cloudItems(resp *Response, what string) (cloudListPayload, []json.RawMessage, error) {
	if resp == nil || !resp.Envelope.HasData {
		return cloudListPayload{}, nil, fmt.Errorf("解析%s: %w", what, ErrNoData)
	}
	raw := bytes.TrimSpace(resp.Envelope.Data)
	if len(raw) > 0 && raw[0] == '[' {
		items, err := cloudRawArray(raw)
		if err != nil {
			return cloudListPayload{}, nil, fmt.Errorf("解析%s列表: %w", what, err)
		}
		return cloudListPayload{}, items, nil
	}

	var payload cloudListPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return cloudListPayload{}, nil, fmt.Errorf("解析%s: %w", what, err)
	}
	for _, field := range []json.RawMessage{payload.Info, payload.Lists, payload.Songs, payload.List} {
		items, ok, err := cloudRawArrayOK(field)
		if err != nil {
			return cloudListPayload{}, nil, fmt.Errorf("解析%s列表: %w", what, err)
		}
		if ok {
			return payload, items, nil
		}
	}
	return payload, []json.RawMessage{}, nil
}

func cloudRawArray(raw json.RawMessage) ([]json.RawMessage, error) {
	items, _, err := cloudRawArrayOK(raw)
	return items, err
}

// cloudRawArrayOK 区分「字段不存在」与「空数组」：ok=false 表示不存在/null/{}。
func cloudRawArrayOK(raw json.RawMessage) ([]json.RawMessage, bool, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || bytes.Equal(trimmed, []byte("{}")) {
		return nil, false, nil
	}
	if trimmed[0] != '[' {
		return nil, false, nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(trimmed, &items); err != nil {
		return nil, true, err
	}
	if items == nil {
		items = []json.RawMessage{}
	}
	return items, true, nil
}

// cloudHasMore 优先用响应 total/count，否则用整页判定。
func cloudHasMore(payload cloudListPayload, page, pageSize, rawLen int) bool {
	total := cloudInt64(payload.Total)
	if total <= 0 {
		total = cloudInt64(payload.Count)
	}
	if total > 0 {
		return int64(page*pageSize) < total
	}
	return rawLen >= pageSize
}

// playlistItem 是 /v7/get_all_list 与 /v3/get_list_info 的共用行格式。
type playlistItem struct {
	ListID       json.RawMessage `json:"listid"`
	ListIDAlt    json.RawMessage `json:"list_id"`
	GlobalID     json.RawMessage `json:"global_collection_id"`
	GID          json.RawMessage `json:"gid"`
	SpecialID    json.RawMessage `json:"specialid"`
	Name         string          `json:"name"`
	SpecialName  string          `json:"specialname"`
	Count        json.RawMessage `json:"count"`
	SongCount    json.RawMessage `json:"song_count"`
	SongCountAlt json.RawMessage `json:"songcount"`
	SongNum      json.RawMessage `json:"song_num"`
	Total        json.RawMessage `json:"total"`
	Pic          string          `json:"pic"`
	ImgURL       string          `json:"imgurl"`
	Cover        string          `json:"cover"`
	Nickname     string          `json:"nickname"`
	CreateUser   string          `json:"list_create_username"`
	CreateUserID json.RawMessage `json:"list_create_userid"`
	Type         json.RawMessage `json:"type"`
	Source       json.RawMessage `json:"source"`
	MusicLibID   json.RawMessage `json:"musiclib_id"`
	CreatorGID   json.RawMessage `json:"list_create_gid"`
	IsDefault    json.RawMessage `json:"is_def"`
	IsDefaultAlt json.RawMessage `json:"is_default"`
	IsFavorite   json.RawMessage `json:"is_favorite"`
}

func (i playlistItem) playlist(userID string) (Playlist, bool) {
	globalID := cloudFirst(cloudString(i.GlobalID), cloudString(i.GID))
	listID := cloudFirst(cloudString(i.ListID), cloudString(i.ListIDAlt))
	if listID == "" {
		listID = listIDFromGlobal(globalID)
	}
	// 收藏专辑（source=2 / musiclib_id）混在同一列表里，v1 不接专辑。
	// 实网普通歌单的 musiclib_id 是数字 0（不是缺失），必须按 0 视为无。
	source := cloudInt64(i.Source)
	if source == 2 || cloudInt64(i.MusicLibID) != 0 {
		return Playlist{}, false
	}
	if listID == "" && globalID == "" {
		return Playlist{}, false
	}

	id := globalID
	if id == "" {
		id = listID
	}
	if id == "" {
		id = cloudString(i.SpecialID)
	}
	name := strings.TrimSpace(cloudFirst(i.Name, i.SpecialName))
	if name == "" {
		name = "未命名歌单"
	}

	count := cloudInt64(i.Count)
	for _, raw := range []json.RawMessage{i.SongCount, i.SongCountAlt, i.SongNum, i.Total} {
		if count > 0 {
			break
		}
		if v := cloudInt64(raw); v > 0 {
			count = v
		}
	}

	owner := cloudString(i.CreateUserID)
	isDefault := cloudInt64(i.IsDefault) == 1 || cloudInt64(i.IsDefaultAlt) == 1 || cloudInt64(i.IsFavorite) == 1
	own := false
	switch {
	case owner != "":
		own = owner == userID
	case isDefault:
		own = true
	case source != 0:
		own = false
	default:
		// type 0=自建/默认，1=收藏；缺字段时按 0 处理（我的歌单里的历史行）。
		own = cloudInt64(i.Type) == 0
	}

	return Playlist{
		ID:         id,
		ListID:     listID,
		Name:       name,
		CoverURL:   cloudCover(cloudFirst(i.Pic, i.ImgURL, i.Cover)),
		Owner:      strings.TrimSpace(cloudFirst(i.Nickname, i.CreateUser)),
		Count:      int(count),
		Own:        own,
		CreatorGID: cloudString(i.CreatorGID),
	}, true
}

// listIDFromGlobal 从 collection_{type}_{userid}_{listid}_{x} 解出 listid。
func listIDFromGlobal(globalID string) string {
	parts := strings.Split(strings.TrimSpace(globalID), "_")
	if len(parts) != 5 || !strings.EqualFold(parts[0], "collection") || parts[3] == "" {
		return ""
	}
	if _, err := strconv.ParseInt(parts[3], 10, 64); err != nil {
		return ""
	}
	return parts[3]
}

// playlistSongItem 是 /v4/get_list_all_file_v3 的歌曲行；云歌单字段大小写混杂，
// 这里同时接 hash/FileHash、fileid/file_id 等已知形态。
type playlistSongItem struct {
	FileID     json.RawMessage  `json:"fileid"`
	FileIDAlt  json.RawMessage  `json:"file_id"`
	ID         json.RawMessage  `json:"id"`
	Hash       string           `json:"hash"`
	FileHash   string           `json:"FileHash"`
	Name       string           `json:"name"`
	FileName   string           `json:"filename"`
	SongName   string           `json:"songname"`
	Singers    []playlistSinger `json:"singerinfo"`
	SingersAlt []playlistSinger `json:"singers"`
	SingerName string           `json:"singername"`
	AlbumID    json.RawMessage  `json:"album_id"`
	MixSongID  json.RawMessage  `json:"mixsongid"`
	AlbumAudio json.RawMessage  `json:"album_audio_id"`
	Timelen    json.RawMessage  `json:"timelen"`
	TimeLength json.RawMessage  `json:"timelength"`
	Duration   json.RawMessage  `json:"duration"`
	Cover      string           `json:"cover"`
	AlbumName  string           `json:"album_name"`
	AlbumInfo  struct {
		Name   string `json:"name"`
		Cover  string `json:"cover"`
		Cover2 string `json:"sizable_cover"`
	} `json:"albuminfo"`
}

type playlistSinger struct {
	Name string `json:"name"`
}

func (s playlistSongItem) song() (Song, bool) {
	hash := strings.TrimSpace(cloudFirst(s.Hash, s.FileHash))
	title := strings.TrimSpace(cloudFirst(s.Name, s.SongName, s.FileName))
	if hash == "" && title == "" {
		return Song{}, false
	}

	artists := make([]string, 0, len(s.Singers)+len(s.SingersAlt))
	for _, group := range [][]playlistSinger{s.Singers, s.SingersAlt} {
		for _, singer := range group {
			if name := strings.TrimSpace(singer.Name); name != "" {
				artists = append(artists, name)
			}
		}
		if len(artists) > 0 {
			break
		}
	}
	if len(artists) == 0 {
		artists = splitSingerNames(s.SingerName)
	}

	audioID := cloudFirst(cloudString(s.MixSongID), cloudString(s.AlbumAudio))
	album := strings.TrimSpace(cloudFirst(s.AlbumInfo.Name, s.AlbumName))
	cover := cloudFirst(s.AlbumInfo.Cover, s.AlbumInfo.Cover2, s.Cover)

	return Song{
		Hash:     hash,
		Title:    stripAudioExt(title),
		Artists:  artists,
		Album:    album,
		AlbumID:  cloudString(s.AlbumID),
		AudioID:  audioID,
		MixID:    audioID,
		FileID:   cloudFirst(cloudString(s.FileID), cloudString(s.FileIDAlt), cloudString(s.ID)),
		Duration: playlistDuration(s.Timelen, cloudFirst(cloudString(s.TimeLength), cloudString(s.Duration))),
		CoverURL: cloudCover(cover),
	}, true
}

func splitSingerNames(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	replacer := strings.NewReplacer("、", "\x00", "&", "\x00", "/", "\x00", "；", "\x00", ";", "\x00")
	out := make([]string, 0, 4)
	for _, part := range strings.Split(replacer.Replace(raw), "\x00") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// playlistDuration 优先读 ms 字段 timelen；回落字段按秒/毫秒启发式判断。
func playlistDuration(msRaw json.RawMessage, secRaw string) time.Duration {
	if ms := cloudInt64(msRaw); ms > 0 {
		return time.Duration(ms) * time.Millisecond
	}
	return parseLooseDuration(secRaw)
}

func parseLooseDuration(raw string) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v <= 0 {
		return 0
	}
	if v > 10000 { // 毫秒形态
		return time.Duration(v) * time.Millisecond
	}
	return time.Duration(v) * time.Second
}

func stripAudioExt(name string) string {
	lower := strings.ToLower(name)
	for _, ext := range []string{".mp3", ".flac", ".m4a", ".aac", ".ogg", ".wav"} {
		if strings.HasSuffix(lower, ext) {
			return strings.TrimSpace(name[:len(name)-len(ext)])
		}
	}
	return name
}

// cloudString 兼容数字与字符串标量，缺失/null 返回空串。
func cloudString(raw json.RawMessage) string { return rawString(raw) }

func cloudInt64(raw json.RawMessage) int64 {
	s := strings.TrimSpace(cloudString(raw))
	if s == "" {
		return 0
	}
	if v, err := strconv.ParseInt(s, 10, 64); err == nil {
		return v
	}
	if v, err := strconv.ParseFloat(s, 64); err == nil {
		return int64(v)
	}
	return 0
}

// cloudNumber 把数字字符串转成 JSON 数字；空值回落 0（add_song 要求数字）。
func cloudNumber(raw string) any {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if v, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return v
	}
	return 0
}

func cloudFirst(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func cloudCover(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	return strings.ReplaceAll(raw, "{size}", "240")
}
