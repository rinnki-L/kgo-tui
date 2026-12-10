package kugou

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// 私人 FM 端点常量。FM 与网关同 host，用 x-router 指向 persnfm；
// fakem 是协议固定串，不参与鉴权，只是客户端身份标记。
const (
	fmPath   = "/v2/personal_recommend"
	fmRouter = "persnfm.service.kugou.com"
	fmFakeM  = "ca981cfc583a4c37f28d2d49000013c16a0a"
)

// PersonalFM 取私人 FM 推荐。首次进入用 action=login；之后每次切歌用
// action=play，带上上一首的 hash/playtime 与本地剩余数。取歌是只读请求，
// 网络错误允许按客户端配置重试 2 次；匿名也能取到通用推荐，登录后才是
// 个性化结果。mode 对应频道，空值按 normal。
func (c *Client) PersonalFM(ctx context.Context, mode FMMode, cursor FMCursor) (FMResult, error) {
	action := cursor.Action
	if action == "" {
		if strings.TrimSpace(cursor.Previous.Hash) != "" {
			action = FMActionPlay
		} else {
			action = FMActionLogin
		}
	}
	if action != FMActionLogin && action != FMActionPlay {
		return FMResult{}, fmt.Errorf("私人 FM 取歌不支持动作 %q", action)
	}
	if action == FMActionPlay && strings.TrimSpace(cursor.Previous.Hash) == "" {
		return FMResult{}, fmt.Errorf("私人 FM 切歌需要上一首的 hash")
	}
	if mode == "" {
		mode = FMModeNormal
	}

	clienttime := c.cfg.Now().Unix()
	body, err := marshalJSONValue(c.fmBody(action, mode, cursor.Previous, cursor, clienttime))
	if err != nil {
		return FMResult{}, fmt.Errorf("构造私人 FM 请求: %w", err)
	}

	resp, err := c.Do(ctx, &Request{
		Method: http.MethodPost,
		URL:    fmPath,
		Params: Params{{Key: "clienttime", Value: clienttime}},
		Body:   body,
		Sign:   SignAndroid,
		// 回报上一首播放状态的 POST 只是会话推进，不改服务端状态，可安全重试。
		ReadOnly: true,
		Headers:  map[string]string{"x-router": fmRouter},
	})
	if err != nil {
		return FMResult{}, fmt.Errorf("私人 FM 取歌: %w", err)
	}

	var data struct {
		SongList   json.RawMessage `json:"song_list"`
		MarkList   json.RawMessage `json:"mark_list"`
		CurMark    json.RawMessage `json:"cur_mark"`
		SyncPoint  json.RawMessage `json:"sync_point"`
		SongPoolID json.RawMessage `json:"song_pool_id"`
	}
	if err := resp.DecodeData(&data); err != nil {
		return FMResult{}, fmt.Errorf("解析私人 FM 响应: %w", err)
	}
	wire, err := decodeJSONArray[fmSong](data.SongList)
	if err != nil {
		return FMResult{}, fmt.Errorf("解析私人 FM song_list: %w", err)
	}

	songs := make([]Song, 0, len(wire))
	for _, item := range wire {
		songs = append(songs, item.song())
	}
	return FMResult{
		Songs:      songs,
		HasMore:    len(songs) > 0,
		MarkList:   rawString(data.MarkList),
		CurMark:    rawString(data.CurMark),
		SyncPoint:  rawInt64(data.SyncPoint),
		SongPoolID: rawInt64(data.SongPoolID),
	}, nil
}

// FMFeedback 上报红心/不喜欢。写操作不重试，且必须登录（匿名下服务端不会
// 记录偏好）。action 只接受 FMActionLike/FMActionUnlike/FMActionDislike/
// FMActionUndislike。
func (c *Client) FMFeedback(ctx context.Context, song Song, action FMAction) error {
	switch action {
	case FMActionLike, FMActionUnlike, FMActionDislike, FMActionUndislike:
	default:
		return fmt.Errorf("私人 FM 反馈不支持动作 %q", action)
	}
	if _, _, err := c.fmSession(); err != nil {
		return err
	}
	hash := strings.ToLower(strings.TrimSpace(song.Hash))
	if hash == "" {
		return fmt.Errorf("歌曲 %q 缺少 hash，无法上报 FM 反馈", song.Title)
	}

	clienttime := c.cfg.Now().Unix()
	body, err := marshalJSONValue(c.fmBody(action, FMModeNormal, Song{Hash: hash, Title: song.Title}, FMCursor{}, clienttime))
	if err != nil {
		return fmt.Errorf("构造私人 FM 反馈请求: %w", err)
	}

	resp, err := c.Do(ctx, &Request{
		Method:  http.MethodPost,
		URL:     fmPath,
		Params:  Params{{Key: "clienttime", Value: clienttime}},
		Body:    body,
		Sign:    SignAndroid,
		Headers: map[string]string{"x-router": fmRouter},
	})
	if err != nil {
		c.clearSessionOnInvalid(resp)
		return fmt.Errorf("上报私人 FM 反馈: %w", err)
	}
	return fmWriteConfirmed(resp, "私人 FM 反馈")
}

// fmBody 构造 personal_recommend 的 JSON 请求体。所有身份字段与 query 使用
// 同一个 clienttime；key 由 signParamsKey 用 clienttime 派生，不能复用别的请求。
func (c *Client) fmBody(action FMAction, mode FMMode, song Song, cursor FMCursor, clienttime int64) Object {
	cookie := c.Cookie()
	body := Object{
		{Key: "appid", Value: c.cfg.AppID},
		{Key: "clienttime", Value: clienttime},
		{Key: "mid", Value: cookie.Mid},
		{Key: "action", Value: string(action)},
		{Key: "recommend_source_locked", Value: 0},
		{Key: "song_pool_id", Value: cursor.SongPoolID},
		{Key: "callerid", Value: 0},
		{Key: "m_type", Value: 1},
		{Key: "platform", Value: "ios"},
		{Key: "area_code", Value: 1},
		{Key: "remain_songcnt", Value: nonNegative(cursor.Remain)},
		{Key: "clientver", Value: c.cfg.ClientVersion},
		{Key: "is_overplay", Value: boolInt(cursor.Overplay)},
		{Key: "mode", Value: string(mode)},
		{Key: "fakem", Value: fmFakeM},
		{Key: "key", Value: SignParamsKey(c.cfg.AppID, c.cfg.SignSalt, c.cfg.ClientVersion, strconv.FormatInt(clienttime, 10))},
	}
	if token := strings.TrimSpace(cookie.Token); token != "" {
		body = append(body,
			Param{Key: "userid", Value: numericOrString(cookie.UserID)},
			Param{Key: "kguid", Value: numericOrString(cookie.UserID)},
			Param{Key: "token", Value: token},
		)
	}
	if hash := strings.ToLower(strings.TrimSpace(song.Hash)); hash != "" {
		body = append(body, Param{Key: "hash", Value: hash})
	}
	if cursor.Playtime > 0 {
		body = append(body, Param{Key: "playtime", Value: int64(cursor.Playtime / time.Second)})
	}
	// 首次拉取回传空 mark_list 与文档一致；只有拿到上一响应时才追加。
	if cursor.MarkList != "" {
		body = append(body, Param{Key: "mark_list", Value: cursor.MarkList})
	}
	if action == FMActionLogin && cursor.SyncPoint > 0 {
		body = append(body, Param{Key: "new_sync_point", Value: cursor.SyncPoint})
	}
	if cursor.CurMark != "" {
		body = append(body, Param{Key: "cur_mark", Value: cursor.CurMark})
	}
	return body
}

// fmWriteConfirmed 与云歌单写确认同义：反馈是写操作，缺 status 不能当成功。
func fmWriteConfirmed(resp *Response, action string) error {
	if resp == nil || !resp.Envelope.HasStatus {
		return fmt.Errorf("%s失败：酷狗未返回 status，无法确认操作结果，请稍后重试", action)
	}
	if !resp.Envelope.OK() {
		return fmt.Errorf("%s失败: %w", action, resp.Envelope.Err())
	}
	return nil
}

// fmSession 返回 FM 反馈所需的登录态。
func (c *Client) fmSession() (token, userID string, err error) {
	cookie := c.Cookie()
	token = strings.TrimSpace(cookie.Token)
	userID = strings.TrimSpace(cookie.UserID)
	if token == "" || userID == "" || userID == "0" {
		return "", "", fmt.Errorf("该操作需要登录: %w", ErrNotLoggedIn)
	}
	return token, userID, nil
}

func nonNegative(v int) int {
	if v < 0 {
		return 0
	}
	return v
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// --- FM 线格式与映射 ---

// fmSong 是 personal_recommend song_list[] 的歌曲行。FM 返回与每日推荐相近的
// 扁平结构，部分版本会套 audio_info/album_info，这里同时接两种形态。
type fmSong struct {
	Hash       string          `json:"hash"`
	FileHash   string          `json:"file_hash"`
	SongName   string          `json:"songname"`
	Name       string          `json:"name"`
	OriName    string          `json:"ori_audio_name"`
	FileName   string          `json:"filename"`
	AuthorName string          `json:"author_name"`
	Singers    []wireSinger    `json:"singerinfo"`
	SingersAlt []wireSinger    `json:"singers"`
	AlbumID    json.RawMessage `json:"album_id"`
	AlbumName  string          `json:"album_name"`
	AlbumAudio json.RawMessage `json:"album_audio_id"`
	MixSongID  json.RawMessage `json:"mixsongid"`
	SongID     json.RawMessage `json:"songid"`
	TimeLength json.RawMessage `json:"time_length"`
	Timelen    json.RawMessage `json:"timelen"`
	Duration   json.RawMessage `json:"duration"`
	Cover      string          `json:"sizable_cover"`
	AlbumCover string          `json:"album_sizable_cover"`
	CoverAlt   string          `json:"cover"`
	TransParam struct {
		UnionCover string `json:"union_cover"`
	} `json:"trans_param"`
	Hash320   string `json:"hash_320"`
	HashFLAC  string `json:"hash_flac"`
	Hash192   string `json:"hash_192"`
	AudioInfo struct {
		Hash    string `json:"hash"`
		Hash128 string `json:"hash_128"`
		Hash320 string `json:"hash_320"`
		HashSQ  string `json:"hash_sq"`
		HashFL  string `json:"hash_flac"`
		HashHR  string `json:"hash_192"`
	} `json:"audio_info"`
	AlbumInfo struct {
		Name    string `json:"name"`
		Cover   string `json:"cover"`
		Sizeble string `json:"sizable_cover"`
	} `json:"album_info"`
}

func (s fmSong) song() Song {
	hash := strings.TrimSpace(firstText(s.Hash, s.FileHash, s.AudioInfo.Hash128, s.AudioInfo.Hash))
	title := stripAudioExt(strings.TrimSpace(firstText(s.SongName, s.Name, s.OriName, s.FileName)))

	artists := singerNames(s.Singers)
	if len(artists) == 0 {
		artists = singerNames(s.SingersAlt)
	}
	if len(artists) == 0 {
		artists = splitArtists(s.AuthorName)
	}

	audioID := contentString(s.AlbumAudio)
	if audioID == "" || audioID == "0" {
		audioID = contentString(s.SongID)
	}
	mixID := contentString(s.MixSongID)
	if mixID == "" {
		mixID = audioID
	}
	album := strings.TrimSpace(firstText(s.AlbumName, s.AlbumInfo.Name))
	cover := firstText(s.Cover, s.AlbumCover, s.CoverAlt, s.AlbumInfo.Sizeble, s.AlbumInfo.Cover, s.TransParam.UnionCover)
	duration := flexibleDuration(s.TimeLength)
	if duration == 0 {
		duration = flexibleDuration(s.Timelen)
	}
	if duration == 0 {
		duration = flexibleDuration(s.Duration)
	}

	return Song{
		Hash:       hash,
		Title:      title,
		Artists:    artists,
		Album:      album,
		AlbumID:    contentString(s.AlbumID),
		AudioID:    audioID,
		MixID:      mixID,
		Duration:   duration,
		CoverURL:   normalizeCover(cover),
		MaxQuality: fmMaxQuality(s),
	}
}

func fmMaxQuality(s fmSong) Quality {
	switch {
	case strings.TrimSpace(firstText(s.Hash192, s.AudioInfo.HashHR)) != "":
		return QualityHiRes
	case strings.TrimSpace(firstText(s.HashFLAC, s.AudioInfo.HashFL, s.AudioInfo.HashSQ)) != "":
		return QualityFLAC
	case strings.TrimSpace(firstText(s.Hash320, s.AudioInfo.Hash320)) != "":
		return Quality320
	default:
		return Quality128
	}
}
