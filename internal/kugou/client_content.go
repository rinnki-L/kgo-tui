package kugou

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// 内容类端点（每日推荐、搜索、取链、歌词）的常量。
// 数值来自 docs/kugou-api.md 与上游 module/{everyday_recommend,search,song_url,search_lyric,lyric}.js。
const (
	searchPageSize = 30
	// songURLTokenTTL 是 lite 播放地址的推断有效期：URL 的 ct 是签名时间戳，
	// 具体小时数服务端没有公开契约，播放层遇到 401/403 应重新取链（待实测）。
	songURLTokenTTL = time.Hour
	// liteSongURLPageID/PID/PPAGEID 是概念版播放票据的一部分，不能用标准版值替代。
	liteSongURLPageID = "967177915"
	liteSongURLPID    = 411
	liteSongURLPPages = "356753938,823673182,967485191"
)

// lyricsBaseURL 是歌词服务地址，与网关不同。变量形式便于 httptest 在包内替换。
var lyricsBaseURL = "https://lyrics.kugou.com"

// DailySongs 拉取每日推荐。接口是只读 POST，网络错误允许按客户端配置重试。
func (c *Client) DailySongs(ctx context.Context) ([]Song, error) {
	resp, err := c.Do(ctx, &Request{
		Method:   http.MethodPost,
		URL:      "/everyday_song_recommend",
		Params:   Params{{Key: "platform", Value: "ios"}},
		Sign:     SignAndroid,
		Headers:  map[string]string{"x-router": "everydayrec.service.kugou.com"},
		ReadOnly: true,
	})
	if err != nil {
		return nil, err
	}

	var data struct {
		SongList json.RawMessage `json:"song_list"`
	}
	if err := resp.DecodeData(&data); err != nil {
		return nil, fmt.Errorf("解析每日推荐: %w", err)
	}
	wire, err := decodeJSONArray[dailySong](data.SongList)
	if err != nil {
		return nil, fmt.Errorf("解析每日推荐 song_list: %w", err)
	}

	songs := make([]Song, 0, len(wire))
	for _, item := range wire {
		songs = append(songs, item.song())
	}
	return songs, nil
}

// Search 搜索单曲。page 从 1 开始；空结果返回空切片而非 nil。
// 命中总数只有 SearchWithTotal 会返回，这里保持 MusicAPI 的既有签名。
func (c *Client) Search(ctx context.Context, keyword string, page int) (songs []Song, hasMore bool, err error) {
	songs, _, hasMore, err = c.SearchWithTotal(ctx, keyword, page)
	return songs, hasMore, err
}

// SearchWithTotal 搜索单曲并额外返回上游命中总数，供 TUI 显示「共 N 首」。
// total 为 0 表示上游未给出可用总数（空关键词或响应缺少 total）。
func (c *Client) SearchWithTotal(ctx context.Context, keyword string, page int) (songs []Song, total int, hasMore bool, err error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return []Song{}, 0, false, nil
	}
	if page < 1 {
		page = 1
	}

	resp, err := c.Do(ctx, &Request{
		Method: http.MethodGet,
		URL:    "/v2/search/song",
		Params: Params{
			{Key: "keyword", Value: keyword},
			{Key: "page", Value: page},
			{Key: "pagesize", Value: searchPageSize},
			{Key: "platform", Value: "AndroidFilter"},
			{Key: "iscorrection", Value: 1},
			{Key: "privilegefilter", Value: 0},
			{Key: "area_code", Value: 1},
			{Key: "dopicfull", Value: 1},
			{Key: "clientver", Value: 201},
		},
		Sign:    SignAndroid,
		Headers: map[string]string{"x-router": "complexsearch.kugou.com"},
	})
	if err != nil {
		return nil, 0, false, err
	}

	wpage, err := decodeSearchPage[searchSong](resp, "搜索单曲")
	if err != nil {
		return nil, 0, false, err
	}
	items := make([]Song, 0, len(wpage.Lists))
	for _, item := range wpage.Lists {
		items = append(items, item.song())
	}
	total = int(rawInt64(wpage.Total))
	if total < 0 {
		total = 0
	}
	return items, total, pageHasMore(wpage, page, searchPageSize), nil
}

// SearchPlaylists 搜索歌单。返回的 Playlist.ID 取 gid（global_collection_id 的来源）。
func (c *Client) SearchPlaylists(ctx context.Context, keyword string, page int) (items []Playlist, hasMore bool, err error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return []Playlist{}, false, nil
	}
	if page < 1 {
		page = 1
	}

	resp, err := c.Do(ctx, &Request{
		Method: http.MethodGet,
		URL:    "/v1/search/special",
		Params: Params{
			{Key: "albumhide", Value: 0},
			{Key: "iscorrection", Value: 1},
			{Key: "keyword", Value: keyword},
			{Key: "nocollect", Value: 0},
			{Key: "page", Value: page},
			{Key: "pagesize", Value: searchPageSize},
			{Key: "platform", Value: "AndroidFilter"},
		},
		Sign:    SignAndroid,
		Headers: map[string]string{"x-router": "complexsearch.kugou.com"},
	})
	if err != nil {
		return nil, false, err
	}

	wpage, err := decodeSearchPage[searchPlaylist](resp, "搜索歌单")
	if err != nil {
		return nil, false, err
	}
	out := make([]Playlist, 0, len(wpage.Lists))
	for _, item := range wpage.Lists {
		out = append(out, item.playlist())
	}
	return out, pageHasMore(wpage, page, searchPageSize), nil
}

// SongURL 取播放地址。URL 不缓存；ExpiresAt 由地址里的签名时间戳推断。
func (c *Client) SongURL(ctx context.Context, song Song, q Quality) (AudioSource, error) {
	hash := strings.ToLower(strings.TrimSpace(song.Hash))
	if hash == "" {
		return AudioSource{}, fmt.Errorf("歌曲缺少 hash，无法获取播放地址: %w", ErrNoCopyright)
	}

	quality, ok := qualityParam(q)
	if !ok {
		return AudioSource{}, fmt.Errorf("不支持的音质档位 %d", q)
	}

	req := &Request{
		Method: http.MethodGet,
		URL:    "/v5/url",
		Params: Params{
			{Key: "album_id", Value: numericParam(song.AlbumID)},
			{Key: "area_code", Value: 1},
			{Key: "hash", Value: hash},
			{Key: "ssa_flag", Value: "is_fromtrack"},
			{Key: "version", Value: 11430},
			{Key: "page_id", Value: liteSongURLPageID},
			{Key: "quality", Value: quality},
			{Key: "album_audio_id", Value: numericParam(song.AudioID)},
			{Key: "behavior", Value: "play"},
			{Key: "pid", Value: liteSongURLPID},
			{Key: "cmd", Value: 26},
			{Key: "pidversion", Value: 3001},
			{Key: "IsFreePart", Value: 0},
			{Key: "ppage_id", Value: liteSongURLPPages},
			{Key: "cdnBackup", Value: 1},
			{Key: "module", Value: ""},
			{Key: "clientver", Value: 11430},
		},
		Sign:       SignAndroid,
		EncryptKey: true,
		// 上游 module/song_url.js 传的是 notSign，字段名不匹配，实际仍会签名。
		NotSign:  true,
		ReadOnly: true,
		Headers:  map[string]string{"x-router": "trackercdn.kugou.com"},
		// /v5/url 用顶层 status/fail_process 表达失败，不能让统一 envelope 提前拦截。
		AllowBizError: true,
	}
	resp, err := c.Do(ctx, req)
	if err != nil {
		return AudioSource{}, err
	}

	var payload songURLPayload
	if err := resp.TopLevel(&payload); err != nil {
		return AudioSource{}, fmt.Errorf("解析播放地址: %w", err)
	}

	status := int(rawInt64(payload.Status))
	errcode := int(rawInt64(payload.ErrorCode))
	if errcode == 0 {
		errcode = int(rawInt64(payload.Errcode))
	}
	failProcess := rawStringList(payload.FailProcess)
	if err := ClassifySongURL(status, errcode, failProcess); err != nil {
		if msg := strings.TrimSpace(payload.Error); msg != "" {
			return AudioSource{}, fmt.Errorf("%w（%s）", err, msg)
		}
		return AudioSource{}, err
	}

	candidates := append([]string{}, payload.URL...)
	candidates = append(candidates, payload.BackupURL...)
	candidates = append(candidates, payload.BackupURLSnake...)
	var chosen string
	for _, u := range candidates {
		if strings.HasPrefix(strings.TrimSpace(u), "http://") || strings.HasPrefix(strings.TrimSpace(u), "https://") {
			chosen = strings.TrimSpace(u)
			break
		}
	}
	if chosen == "" {
		return AudioSource{}, fmt.Errorf("播放地址接口未返回可用 URL（可能需要 VIP 或受版权限制）: %w", ErrNoCopyright)
	}

	size := rawInt64(payload.FileSize)
	// 试听片段：hash_offset.end_byte 指向片段末尾，不能用整首 fileSize。
	if end := rawInt64(payload.HashOffset.EndByte); end > 0 && (size == 0 || end < size) {
		size = end
	}
	format := strings.ToLower(strings.TrimSpace(firstText(payload.ExtName, payload.Extname)))
	// 服务端在没有目标音质或账号无权限时仍可能 status=1 返回低档文件；
	// 这里拒绝静默降级，把“要不要换档”的决定留给上层。
	if err := verifySongURLQuality(q, format, rawInt64(payload.BitRate)); err != nil {
		return AudioSource{}, err
	}
	return AudioSource{
		URL:       chosen,
		Format:    format,
		ExpiresAt: inferURLExpiry(chosen),
		Size:      size,
	}, nil
}

// Lyric 是两步取词：先搜索候选，再下载 KRC/LRC 并解析成有序行。
// 无候选或内容为空时返回 nil, nil，由 UI 显示「暂无歌词」。
func (c *Client) Lyric(ctx context.Context, ref LyricRef) ([]LyricLine, error) {
	hash := strings.TrimSpace(ref.Hash)
	audioID := strings.TrimSpace(ref.AlbumAudioID)
	if hash == "" && (audioID == "" || audioID == "0") {
		return nil, fmt.Errorf("歌词引用缺少 hash 和 album_audio_id")
	}

	searchParams := Params{
		{Key: "appid", Value: c.cfg.AppID},
		{Key: "clientver", Value: c.cfg.ClientVersion},
		{Key: "lrctxt", Value: 1},
		{Key: "man", Value: "no"},
	}
	if audioID != "" && audioID != "0" {
		searchParams = append(searchParams, Param{Key: "album_audio_id", Value: numericParam(audioID)})
	}
	if hash != "" {
		searchParams = append(searchParams, Param{Key: "hash", Value: hash})
	}
	if ref.Duration > 0 {
		searchParams = append(searchParams, Param{Key: "duration", Value: int64(ref.Duration / time.Second)})
	}

	searchResp, err := c.Do(ctx, &Request{
		Method:             http.MethodGet,
		URL:                lyricsBaseURL + "/v1/search",
		Params:             searchParams,
		Sign:               SignAndroid,
		NotSign:            true, // 上游 search_lyric.js 的 notSign 同样不会跳过签名
		ClearDefaultParams: true,
	})
	if err != nil {
		return nil, err
	}

	var found struct {
		Candidates []struct {
			ID          json.RawMessage `json:"id"`
			AccessKey   string          `json:"accesskey"`
			KrcType     json.RawMessage `json:"krctype"`
			ContentType json.RawMessage `json:"contenttype"`
		} `json:"candidates"`
	}
	if err := searchResp.TopLevel(&found); err != nil {
		return nil, fmt.Errorf("解析歌词候选: %w", err)
	}
	if len(found.Candidates) == 0 {
		return nil, nil
	}
	candidate := found.Candidates[0]
	id := contentString(candidate.ID)
	accessKey := strings.TrimSpace(candidate.AccessKey)
	if id == "" || accessKey == "" {
		return nil, fmt.Errorf("歌词候选缺少 id 或 accesskey")
	}
	fmtName := "lrc"
	if rawInt64(candidate.KrcType) == 1 && rawInt64(candidate.ContentType) != 1 {
		fmtName = "krc"
	}

	downloadResp, err := c.Do(ctx, &Request{
		Method: http.MethodGet,
		URL:    lyricsBaseURL + "/download",
		Params: Params{
			{Key: "ver", Value: 1},
			{Key: "client", Value: "android"},
			{Key: "id", Value: id},
			{Key: "accesskey", Value: accessKey},
			{Key: "fmt", Value: fmtName},
			{Key: "charset", Value: "utf8"},
		},
		Sign: SignAndroid,
	})
	if err != nil {
		return nil, err
	}

	var payload struct {
		Fmt         string          `json:"fmt"`
		Content     string          `json:"content"`
		ContentType json.RawMessage `json:"contenttype"`
	}
	if err := downloadResp.TopLevel(&payload); err != nil {
		return nil, fmt.Errorf("解析歌词下载响应: %w", err)
	}
	if strings.TrimSpace(payload.Content) == "" {
		return nil, nil
	}

	switch strings.ToLower(strings.TrimSpace(payload.Fmt)) {
	case "krc":
		text, err := DecodeKRC(payload.Content)
		if err != nil {
			return nil, err
		}
		return ParseKRC(text), nil
	case "lrc":
		text, err := decodeBase64Text(payload.Content)
		if err != nil {
			return nil, err
		}
		return ParseLRC(text), nil
	default:
		// 响应未声明 fmt 时按 contenttype 判断：0 为 KRC，其余为 LRC。
		if rawInt64(payload.ContentType) == 0 {
			text, err := DecodeKRC(payload.Content)
			if err != nil {
				return nil, err
			}
			return ParseKRC(text), nil
		}
		text, err := decodeBase64Text(payload.Content)
		if err != nil {
			return nil, err
		}
		return ParseLRC(text), nil
	}
}

// --- 内部线格式 ---

type searchPageWire[T any] struct {
	Total    json.RawMessage `json:"total"`
	Page     json.RawMessage `json:"page"`
	PageSize json.RawMessage `json:"pagesize"`
	Lists    []T
}

func decodeSearchPage[T any](resp *Response, what string) (searchPageWire[T], error) {
	var data struct {
		Total    json.RawMessage `json:"total"`
		Page     json.RawMessage `json:"page"`
		PageSize json.RawMessage `json:"pagesize"`
		Lists    json.RawMessage `json:"lists"`
	}
	if err := resp.DecodeData(&data); err != nil {
		return searchPageWire[T]{}, fmt.Errorf("解析%s: %w", what, err)
	}
	lists, err := decodeJSONArray[T](data.Lists)
	if err != nil {
		return searchPageWire[T]{}, fmt.Errorf("解析%s列表: %w", what, err)
	}
	return searchPageWire[T]{Total: data.Total, Page: data.Page, PageSize: data.PageSize, Lists: lists}, nil
}

func pageHasMore[T any](page searchPageWire[T], wanted, pageSize int) bool {
	if total := rawInt64(page.Total); total > 0 {
		return int64(wanted*pageSize) < total
	}
	if len(page.Total) > 0 && rawInt64(page.Total) == 0 {
		return false
	}
	return len(page.Lists) >= pageSize
}

func decodeJSONArray[T any](raw json.RawMessage) ([]T, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || bytes.Equal(trimmed, []byte("{}")) {
		return []T{}, nil
	}
	if trimmed[0] != '[' {
		return []T{}, nil
	}
	var out []T
	if err := json.Unmarshal(trimmed, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []T{}
	}
	return out, nil
}

type searchSong struct {
	AudioID     json.RawMessage `json:"Audioid"`
	AlbumAudio  json.RawMessage `json:"AlbumAudioId"`
	MixSongID   json.RawMessage `json:"MixSongID"`
	Hash        string          `json:"FileHash"`
	Title       string          `json:"SongName"`
	OriTitle    string          `json:"OriSongName"`
	Suffix      string          `json:"Suffix"`
	SingerName  string          `json:"SingerName"`
	Singers     []wireSinger    `json:"Singers"`
	AlbumID     json.RawMessage `json:"AlbumID"`
	AlbumName   string          `json:"AlbumName"`
	Duration    json.RawMessage `json:"Duration"`
	Image       string          `json:"Image"`
	Privilege   json.RawMessage `json:"Privilege"`
	PayType     json.RawMessage `json:"PayType"`
	FileSize    json.RawMessage `json:"FileSize"`
	HQFileHash  string          `json:"HQFileHash"`
	HQFileSize  json.RawMessage `json:"HQFileSize"`
	SQFileHash  string          `json:"SQFileHash"`
	SQFileSize  json.RawMessage `json:"SQFileSize"`
	ResFileHash string          `json:"ResFileHash"`
	ResFileSize json.RawMessage `json:"ResFileSize"`
	Grp         []searchSong    `json:"Grp"`
}

type wireSinger struct {
	ID   json.RawMessage `json:"id"`
	Name string          `json:"name"`
}

func (s searchSong) song() Song {
	artists := singerNames(s.Singers)
	if len(artists) == 0 {
		artists = splitArtists(s.SingerName)
	}
	title := strings.TrimSpace(s.Title)
	if title == "" {
		title = strings.TrimSpace(s.OriTitle)
	}
	// 搜索结果里 MixSongID 就是取链用的 album_audio_id（部分版本另给 AlbumAudioId）。
	audioID := contentString(s.MixSongID)
	if audioID == "" || audioID == "0" {
		audioID = contentString(s.AlbumAudio)
	}
	return Song{
		Hash:       strings.TrimSpace(s.Hash),
		Title:      title,
		Artists:    artists,
		Album:      strings.TrimSpace(s.AlbumName),
		AlbumID:    contentString(s.AlbumID),
		AudioID:    audioID,
		MixID:      contentString(s.MixSongID),
		Duration:   secondsDuration(s.Duration),
		CoverURL:   normalizeCover(s.Image),
		MaxQuality: searchMaxQuality(s),
	}
}

func searchMaxQuality(s searchSong) Quality {
	switch {
	case hasFile(s.ResFileHash, s.ResFileSize):
		return QualityHiRes
	case hasFile(s.SQFileHash, s.SQFileSize):
		return QualityFLAC
	case hasFile(s.HQFileHash, s.HQFileSize):
		return Quality320
	default:
		return Quality128
	}
}

type searchPlaylist struct {
	SpecialID json.RawMessage `json:"specialid"`
	GID       json.RawMessage `json:"gid"`
	Name      string          `json:"specialname"`
	Nickname  string          `json:"nickname"`
	Image     string          `json:"img"`
	SongCount json.RawMessage `json:"song_count"`
	Collect   json.RawMessage `json:"collect_count"`
}

func (p searchPlaylist) playlist() Playlist {
	count := rawInt64(p.SongCount)
	if count <= 0 {
		count = rawInt64(p.Collect)
	}
	return Playlist{
		ID:       contentString(p.GID),
		ListID:   contentString(p.SpecialID),
		Name:     strings.TrimSpace(p.Name),
		CoverURL: normalizeCover(p.Image),
		Owner:    strings.TrimSpace(p.Nickname),
		Count:    int(count),
	}
}

type dailySong struct {
	Hash       string          `json:"hash"`
	AlbumID    json.RawMessage `json:"album_id"`
	AlbumAudio json.RawMessage `json:"album_audio_id"`
	MixSongID  json.RawMessage `json:"mixsongid"`
	SongID     json.RawMessage `json:"songid"`
	SongName   string          `json:"songname"`
	OriName    string          `json:"ori_audio_name"`
	FileName   string          `json:"filename"`
	AuthorName string          `json:"author_name"`
	Singers    []wireSinger    `json:"singerinfo"`
	AlbumName  string          `json:"album_name"`
	TimeLength json.RawMessage `json:"time_length"`
	Cover      string          `json:"sizable_cover"`
	AlbumCover string          `json:"album_sizable_cover"`
	Hash320    string          `json:"hash_320"`
	HashFLAC   string          `json:"hash_flac"`
	Hash192    string          `json:"hash_192"`
	Size320    json.RawMessage `json:"filesize_320"`
	SizeFLAC   json.RawMessage `json:"filesize_flac"`
	Privilege  json.RawMessage `json:"privilege"`
	IsFreePart json.RawMessage `json:"is_free_part"`
}

func (s dailySong) song() Song {
	artists := singerNames(s.Singers)
	if len(artists) == 0 {
		artists = splitArtists(s.AuthorName)
	}
	title := firstText(s.SongName, s.OriName, s.FileName)
	audioID := contentString(s.AlbumAudio)
	if audioID == "" || audioID == "0" {
		audioID = contentString(s.SongID)
	}
	quality := Quality128
	switch {
	case strings.TrimSpace(s.Hash192) != "":
		quality = QualityHiRes
	case strings.TrimSpace(s.HashFLAC) != "":
		quality = QualityFLAC
	case strings.TrimSpace(s.Hash320) != "":
		quality = Quality320
	}
	return Song{
		Hash:       strings.TrimSpace(s.Hash),
		Title:      strings.TrimSpace(title),
		Artists:    artists,
		Album:      strings.TrimSpace(s.AlbumName),
		AlbumID:    contentString(s.AlbumID),
		AudioID:    audioID,
		MixID:      contentString(s.MixSongID),
		Duration:   flexibleDuration(s.TimeLength),
		CoverURL:   normalizeCover(firstText(s.Cover, s.AlbumCover)),
		MaxQuality: quality,
	}
}

type songURLPayload struct {
	Status         json.RawMessage `json:"status"`
	ErrorCode      json.RawMessage `json:"error_code"`
	Errcode        json.RawMessage `json:"errcode"`
	Error          string          `json:"error"`
	FailProcess    json.RawMessage `json:"fail_process"`
	URL            stringList      `json:"url"`
	BackupURL      stringList      `json:"backupUrl"`
	BackupURLSnake stringList      `json:"backup_url"`
	FileSize       json.RawMessage `json:"fileSize"`
	ExtName        string          `json:"extName"`
	Extname        string          `json:"extname"`
	TimeLength     json.RawMessage `json:"timeLength"`
	BitRate        json.RawMessage `json:"bitRate"`
	PrivStatus     json.RawMessage `json:"priv_status"`
	HashOffset     struct {
		EndByte json.RawMessage `json:"end_byte"`
		EndMS   json.RawMessage `json:"end_ms"`
	} `json:"hash_offset"`
}

// stringList 兼容服务端把 URL 返回成字符串或数组两种形态。
type stringList []string

func (s *stringList) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		*s = nil
		return nil
	}
	if b[0] == '[' {
		var arr []string
		if err := json.Unmarshal(b, &arr); err != nil {
			return err
		}
		*s = arr
		return nil
	}
	var one string
	if err := json.Unmarshal(b, &one); err != nil {
		return err
	}
	if one == "" {
		*s = nil
	} else {
		*s = []string{one}
	}
	return nil
}

// --- 通用小工具 ---

func qualityParam(q Quality) (string, bool) {
	switch q {
	case Quality128:
		return "128", true
	case Quality320:
		return "320", true
	case QualityFLAC:
		return "flac", true
	case QualityHiRes:
		// 概念版 `high` 就是 Hi-Res 档（24bit 无损），不是“普通无损”；
		// 普通无损是 `flac`。kugou_sdk 的 AudioQuality::HiRes.as_param() 同为 "high"。
		return "high", true
	default:
		return "", false
	}
}

func numericParam(v string) any {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if n, err := strconv.ParseInt(v, 10, 64); err == nil {
		return n
	}
	return 0
}

func rawInt64(raw json.RawMessage) int64 {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return 0
	}
	var n json.Number
	if err := json.Unmarshal(raw, &n); err == nil {
		if v, err := n.Int64(); err == nil {
			return v
		}
		if f, err := n.Float64(); err == nil {
			return int64(f)
		}
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		if v, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); err == nil {
			return v
		}
		if f, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil {
			return int64(f)
		}
	}
	return 0
}

// rawStringList 兼容 ["pkg","buy"] 与 [{"process":"buy"}] 两种 fail_process。
func rawStringList(raw json.RawMessage) []string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil
	}
	var stringsOnly []string
	if err := json.Unmarshal(raw, &stringsOnly); err == nil {
		return stringsOnly
	}
	var objects []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &objects); err != nil {
		return nil
	}
	out := make([]string, 0, len(objects))
	for _, obj := range objects {
		for _, key := range []string{"process", "process_name", "type", "name"} {
			if v := contentString(obj[key]); v != "" {
				out = append(out, v)
				break
			}
		}
	}
	return out
}

func secondsDuration(raw json.RawMessage) time.Duration {
	v := rawInt64(raw)
	if v <= 0 {
		return 0
	}
	if v > 10000 { // 毫秒形态
		return time.Duration(v) * time.Millisecond
	}
	return time.Duration(v) * time.Second
}

func flexibleDuration(raw json.RawMessage) time.Duration {
	return secondsDuration(raw)
}

func hasFile(hash string, size json.RawMessage) bool {
	return strings.TrimSpace(hash) != "" || rawInt64(size) > 0
}

func singerNames(singers []wireSinger) []string {
	out := make([]string, 0, len(singers))
	for _, s := range singers {
		name := strings.TrimSpace(s.Name)
		if name != "" {
			out = append(out, name)
		}
	}
	return out
}

func splitArtists(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	replacer := strings.NewReplacer("、", "\x00", "&", "\x00", "/", "\x00", "；", "\x00", ";", "\x00")
	parts := strings.Split(replacer.Replace(s), "\x00")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// normalizeCover 把封面模板缩写到列表用尺寸，避免 TUI 每帧处理超大图。
func normalizeCover(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	return strings.ReplaceAll(raw, "{size}", "240")
}

// contentString 兼容数字与字符串两种 JSON 标量，缺失/null 返回空串。
func contentString(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return strings.Trim(string(raw), `"`)
}

func firstText(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func inferURLExpiry(rawURL string) time.Time {
	u, err := url.Parse(rawURL)
	if err != nil {
		return time.Time{}
	}
	q := u.Query()
	for key, values := range q {
		if len(values) == 0 {
			continue
		}
		lower := strings.ToLower(key)
		if lower != "ct" && lower != "expires" && lower != "expire" && lower != "expired" {
			continue
		}
		v, err := strconv.ParseInt(strings.TrimSpace(values[0]), 10, 64)
		if err != nil || v <= 0 {
			continue
		}
		if v > 1_000_000_000_000 { // 毫秒
			v /= 1000
		}
		t := time.Unix(v, 0)
		if lower == "ct" {
			return t.Add(songURLTokenTTL)
		}
		return t
	}
	return time.Time{}
}
