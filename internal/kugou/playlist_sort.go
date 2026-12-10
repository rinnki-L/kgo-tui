package kugou

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
)

// 本文件实现 phase 2 的歌单内曲目排序（自定义排序），端点 /v1/modify_song_sort。
// 与「我的歌单」列表排序（/v1/modify_list_sort）不是同一件事，后者不在这里实现。
//
// 协议来源（上游 commit 795b67b）：
//   - module/playlist_tracks_sort.js:15-26 —— body {listid, list_ver, type, data:[{fileid,sort}]}，
//     走 util/request.js:286 createCloudRequest（云歌单加密，x-router cloudlist）。
//   - docs/README.md:1300-1317 —— /playlist/tracks/sort，data 为 fileid|sort，type 0 自建 / 1 收藏。
//   - module/playlist_update.js:15-18 —— 同族 modify_list 的 total_ver 语义，确认 type 0=自建/我喜欢。
// 文档依据：docs/kugou-api.md §3.4 云歌单加密协议。
//
// 实网只读探针（2026-12-11，未改动任何歌单）确认：
//   - /v4/get_list_all_file_v3 的 data.list_ver 是排序需要的版本号（两首自建歌单分别为
//     1748 / 6，与曲目数无关）。
//   - 歌单内 sort 是 0 起连续、互不重复的整数（215 首 = 0..214，174 首 = 0..173）。
//     因此排序提交必须给出整张歌单的完整顺序；只提交部分曲目会打乱未提交项
//     （上游另一实现 myMusic/docs/playlist-write.html 的实网结论）。
//
// 实网端到端探针（2026-12-11，临时歌单，验证后已删除）：写入后回读顺序与提交一致，
// 响应 data 带 pre_list_ver/list_ver/count/info[].code=1，且 list_ver 每次递增。
// 传过期 list_ver 时服务端**不拒绝**、仍返回 status=1 并把版本推进——所以版本号不能
// 用来防止覆盖别人的并发修改，调用方要在提交前重新读一次状态。
//
// 写操作不重试：超时后重试可能把旧顺序再推一次并覆盖别的设备刚做的修改。
// 无法判定结果时返回 ErrPlaylistWriteUnconfirmed。

// SongOrder 是歌单内一首歌的排序项。FileID 来自歌单歌曲列表（Song.FileID），
// Sort 是目标位置，整张歌单从 0 连续递增。
type SongOrder struct {
	FileID string
	Sort   int
}

// PlaylistSortState 是排序前需要读到的服务端状态。
type PlaylistSortState struct {
	ListVer int64       // 歌单版本号，排序请求原样回传
	Order   []SongOrder // 按服务端 sort 升序的完整顺序
}

// PlaylistSortResult 是一次排序写操作的结果。只有服务端显式返回 status 成功
// 才会得到它；ListVer 为 0 表示响应没带新版本号，调用方应重新读一次状态。
type PlaylistSortResult struct {
	ListVer    int64       // 写入后的新版本号；0 表示响应未带
	PreListVer int64       // 写入前的版本号（响应 data.pre_list_ver）
	Count      int         // 服务端返回的曲目数（响应 data.count）
	Accepted   int         // data.info 中 code=1 的条数
	Order      []SongOrder // 本次提交并生效的顺序
}

// ErrPlaylistSortRejected 表示服务端整体 status 成功，但逐条结果里有曲目被拒绝
// （data.info[].code != 1）。这是明确的失败，不是“无法确认”。
var ErrPlaylistSortRejected = errors.New("kugou: 歌单排序被服务端拒绝")

// PlaylistSortState 读取排序所需的 list_ver 与完整顺序（只读）。
// 收藏歌单在 /v4/get_list_all_file_v3 下恒为空（见 client_playlist.go），
// 没有可信的 fileid/list_ver，这里直接报错而不是拿公开接口的数据去写。
func (c *Client) PlaylistSortState(ctx context.Context, playlist Playlist) (PlaylistSortState, error) {
	token, userID, err := c.playlistSession()
	if err != nil {
		return PlaylistSortState{}, err
	}
	if !playlist.Own {
		return PlaylistSortState{}, errors.New("只有自建歌单可以调整曲目顺序：收藏歌单的曲目 fileid 与版本号无法从云歌单接口读取")
	}
	listID := strings.TrimSpace(playlist.ListID)
	if listID == "" {
		return PlaylistSortState{}, errors.New("歌单缺少 listid，无法读取排序状态，请先刷新我的歌单")
	}

	state := PlaylistSortState{}
	seen := make(map[string]struct{})
	missingFileID := 0
	truncated := true
	for page := 1; page <= playlistMaxPages; page++ {
		items, payload, err := c.playlistSortPage(ctx, listID, token, userID, page)
		if err != nil {
			return PlaylistSortState{}, err
		}
		if page == 1 {
			state.ListVer = cloudInt64(payload.ListVer)
		}
		for _, raw := range items {
			var item struct {
				FileID json.RawMessage `json:"fileid"`
				Sort   json.RawMessage `json:"sort"`
			}
			if err := json.Unmarshal(raw, &item); err != nil {
				missingFileID++
				continue
			}
			fileID := strings.TrimSpace(cloudString(item.FileID))
			if fileID == "" || fileID == "0" {
				// 缺 fileid 的行无法参与排序；跳过后提交的顺序就不完整，
				// 服务端会把未提交曲目打乱，因此下面按错误处理，不猜、不按 hash 反查。
				missingFileID++
				continue
			}
			if _, ok := seen[fileID]; ok {
				continue
			}
			seen[fileID] = struct{}{}
			state.Order = append(state.Order, SongOrder{FileID: fileID, Sort: int(cloudInt64(item.Sort))})
		}
		if !cloudHasMore(payload, page, playlistSongPageSize, len(items)) || len(items) == 0 {
			truncated = false
			break
		}
	}
	if truncated {
		return PlaylistSortState{}, fmt.Errorf("歌单超过 %d 页（%d 首）上限，未取全顺序，拒绝提交以免打乱未读取的曲目",
			playlistMaxPages, playlistMaxPages*playlistSongPageSize)
	}
	if len(state.Order) == 0 {
		return PlaylistSortState{}, errors.New("歌单没有可排序的曲目（未返回 fileid）")
	}
	if missingFileID > 0 {
		return PlaylistSortState{}, fmt.Errorf("有 %d 首曲目缺少 fileid，无法组成完整顺序；请刷新歌单后重试，或到客户端调整顺序", missingFileID)
	}
	sort.SliceStable(state.Order, func(i, j int) bool { return state.Order[i].Sort < state.Order[j].Sort })
	// 服务端 sort 是 0 起连续值；归一化成 0..n-1 再提交，避免历史脏数据把顺序推歪。
	for i := range state.Order {
		state.Order[i].Sort = i
	}
	return state, nil
}

// playlistSortPage 读一页自建歌单曲目，返回原始行与 data 容器（含 list_ver）。
func (c *Client) playlistSortPage(ctx context.Context, listID, token, userID string, page int) ([]json.RawMessage, cloudListPayload, error) {
	body, err := marshalJSONValue(Object{
		{Key: "listid", Value: numericOrString(listID)},
		{Key: "userid", Value: numericOrString(userID)},
		{Key: "type", Value: 0},
		{Key: "page", Value: page},
		{Key: "pagesize", Value: playlistSongPageSize},
		{Key: "area_code", Value: 1},
		{Key: "allplatform", Value: 1},
		{Key: "show_cover", Value: 1},
		{Key: "token", Value: token},
	})
	if err != nil {
		return nil, cloudListPayload{}, fmt.Errorf("构造歌单排序状态请求: %w", err)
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
		return nil, cloudListPayload{}, fmt.Errorf("读取歌单排序状态: %w", err)
	}
	payload, rawItems, err := cloudItems(resp, "歌单排序状态")
	if err != nil {
		return nil, cloudListPayload{}, err
	}
	return rawItems, payload, nil
}

// SortPlaylistSongs 提交整张歌单的新顺序（/v1/modify_song_sort，云歌单加密）。
// order 必须覆盖歌单全部曲目：fileid 非空且唯一，Sort 从 0 连续递增。
// 写操作不重试。listVer 应来自 PlaylistSortState：实网确认服务端不校验版本，
// 传过期版本仍返回 status=1 并推进版本，因此它只作记录、不能防止覆盖并发修改。
func (c *Client) SortPlaylistSongs(ctx context.Context, playlist Playlist, listVer int64, order []SongOrder) (PlaylistSortResult, error) {
	token, userID, err := c.playlistSession()
	if err != nil {
		return PlaylistSortResult{}, err
	}
	listID := strings.TrimSpace(playlist.ListID)
	if listID == "" {
		return PlaylistSortResult{}, errors.New("歌单缺少 listid，无法调整曲目顺序，请先刷新我的歌单")
	}
	if listVer < 0 {
		return PlaylistSortResult{}, errors.New("歌单版本号不能为负数")
	}
	clean, err := normalizeSongOrder(order)
	if err != nil {
		return PlaylistSortResult{}, err
	}

	listType := 0
	if !playlist.Own {
		listType = 1
	}

	data := make([]Object, 0, len(clean))
	for _, item := range clean {
		data = append(data, Object{
			{Key: "fileid", Value: numericOrString(item.FileID)},
			{Key: "sort", Value: item.Sort},
		})
	}
	body, err := marshalJSONValue(Object{
		{Key: "listid", Value: numericOrString(listID)},
		{Key: "list_ver", Value: listVer},
		{Key: "type", Value: listType},
		{Key: "data", Value: data},
	})
	if err != nil {
		return PlaylistSortResult{}, fmt.Errorf("构造歌单排序请求: %w", err)
	}

	resp, err := c.cloudCall(ctx, "/v1/modify_song_sort", body, userID, token, "调整歌单曲目顺序")
	if err != nil {
		return PlaylistSortResult{}, err
	}
	result, err := parsePlaylistSortResult(resp)
	if err != nil {
		return PlaylistSortResult{}, err
	}
	result.Order = clean
	return result, nil
}

// MovePlaylistSong 把 order 中第 from 个条目移动到第 to 个位置，并提交整张歌单。
// order 是 PlaylistSortState.Order（完整顺序）；返回的新顺序在 result.Order。
// 单次移动也整表提交：只提交被移动的曲目会打乱其余项。
func (c *Client) MovePlaylistSong(ctx context.Context, playlist Playlist, listVer int64, order []SongOrder, from, to int) (PlaylistSortResult, error) {
	if len(order) == 0 {
		return PlaylistSortResult{}, errors.New("歌单顺序为空，无法移动曲目")
	}
	if from < 0 || from >= len(order) {
		return PlaylistSortResult{}, fmt.Errorf("起始位置 %d 超出歌单范围 0..%d", from, len(order)-1)
	}
	if to < 0 || to >= len(order) {
		return PlaylistSortResult{}, fmt.Errorf("目标位置 %d 超出歌单范围 0..%d", to, len(order)-1)
	}
	if from == to {
		return PlaylistSortResult{Order: append([]SongOrder(nil), order...)}, nil
	}

	moved := make([]SongOrder, 0, len(order))
	moved = append(moved, order...)
	item := moved[from]
	moved = append(moved[:from], moved[from+1:]...)
	moved = append(moved, SongOrder{})
	copy(moved[to+1:], moved[to:])
	moved[to] = item
	for i := range moved {
		moved[i].Sort = i
	}
	return c.SortPlaylistSongs(ctx, playlist, listVer, moved)
}

// normalizeSongOrder 校验并复制顺序：fileid 必须是非零数字且唯一，Sort 必须从 0
// 连续递增。这里拒绝部分顺序，因为服务端会接受但打乱未提交的曲目。
func normalizeSongOrder(order []SongOrder) ([]SongOrder, error) {
	if len(order) == 0 {
		return nil, errors.New("排序数据为空，需要提交整张歌单的顺序")
	}
	out := make([]SongOrder, 0, len(order))
	seenID := make(map[string]struct{}, len(order))
	seenSort := make(map[int]struct{}, len(order))
	for _, item := range order {
		fileID := strings.TrimSpace(item.FileID)
		if fileID == "" || fileID == "0" {
			return nil, errors.New("排序数据缺少 fileid，请刷新歌单曲目后重试")
		}
		if _, err := strconv.ParseInt(fileID, 10, 64); err != nil {
			return nil, fmt.Errorf("fileid %q 不是数字，无法排序", fileID)
		}
		if _, ok := seenID[fileID]; ok {
			return nil, fmt.Errorf("排序数据里 fileid %s 重复", fileID)
		}
		seenID[fileID] = struct{}{}
		if item.Sort < 0 || item.Sort >= len(order) {
			return nil, fmt.Errorf("排序位置 %d 超出 0..%d", item.Sort, len(order)-1)
		}
		if _, ok := seenSort[item.Sort]; ok {
			return nil, fmt.Errorf("排序位置 %d 重复", item.Sort)
		}
		seenSort[item.Sort] = struct{}{}
		out = append(out, SongOrder{FileID: fileID, Sort: item.Sort})
	}
	return out, nil
}

// parsePlaylistSortResult 解析 modify_song_sort 的 data：
// {pre_list_ver, list_ver, count, info:[{fileid, sort, code}]}。
// 缺 status 归为无法确认；逐条 code != 1 归为明确失败。
func parsePlaylistSortResult(resp *Response) (PlaylistSortResult, error) {
	const action = "调整歌单曲目顺序"
	if resp == nil || !resp.Envelope.HasStatus {
		return PlaylistSortResult{}, fmt.Errorf("%s失败：酷狗未返回 status，无法确认操作结果，请手动刷新歌单后重试: %w", action, ErrPlaylistWriteUnconfirmed)
	}
	if !resp.Envelope.OK() {
		return PlaylistSortResult{}, fmt.Errorf("%s失败: %w", action, resp.Envelope.Err())
	}

	result := PlaylistSortResult{}
	if !resp.Envelope.HasData {
		// status 成功但没有 data：顺序可能已生效，只是没有新版本号可回传。
		return result, nil
	}
	raw := bytes.TrimSpace(resp.Envelope.Data)
	if len(raw) == 0 || raw[0] != '{' {
		return result, nil
	}
	var data struct {
		PreListVer json.RawMessage `json:"pre_list_ver"`
		ListVer    json.RawMessage `json:"list_ver"`
		Count      json.RawMessage `json:"count"`
		Info       []struct {
			FileID json.RawMessage `json:"fileid"`
			Sort   json.RawMessage `json:"sort"`
			Code   json.RawMessage `json:"code"`
		} `json:"info"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return PlaylistSortResult{}, fmt.Errorf("%s失败：响应 data 无法解析，操作结果未知: %w: %w", action, ErrPlaylistWriteUnconfirmed, err)
	}
	result.PreListVer = cloudInt64(data.PreListVer)
	result.ListVer = cloudInt64(data.ListVer)
	result.Count = int(cloudInt64(data.Count))

	rejected := make([]string, 0)
	for _, item := range data.Info {
		codeRaw := strings.TrimSpace(cloudString(item.Code))
		if codeRaw == "" {
			continue // 服务端没给逐条结果，不据此判失败
		}
		code, err := strconv.ParseInt(codeRaw, 10, 64)
		if err != nil {
			continue
		}
		if code == 1 {
			result.Accepted++
			continue
		}
		fileID := strings.TrimSpace(cloudString(item.FileID))
		rejected = append(rejected, fmt.Sprintf("%s(code=%d)", fileID, code))
	}
	if len(rejected) > 0 {
		shown := rejected
		if len(shown) > 5 {
			shown = shown[:5]
		}
		return result, fmt.Errorf("%s失败：%d 首未被服务端接受 %v: %w", action, len(rejected), shown, ErrPlaylistSortRejected)
	}
	return result, nil
}
