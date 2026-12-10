package kugou

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// 新版多音质取链：POST /v6/priv_url（x-router: tracker.kugou.com）。
//
// 协议来源：上游 module/song_url_new.js 与 kugou_sdk 的 playback_multi。
// 与 /v5/url 的差别：
//   - 一次请求带 qualities[]，服务端按音质逐项返回；
//   - 结果在 data[]，每项有自己的 status/privilege/fail_process；
//   - 地址分两种形态：明文 tracker_url 与加密 en_tracker_url（配套 en_ekey）。
//
// 结论（详见 PrivURLEntry 注释）：加密形态当前不能用纯 Go 解，因此这里只做
// 请求与分类，不承诺解密；明文条目可以正常交给播放层。
const privURLPath = "/v6/priv_url"

// 概念版多音质请求的固定身份，来自上游 song_url_new.js。
const (
	privURLPID          = "411"
	privURLPIDVersion   = "3001"
	privURLPrivVipType  = "6"
	privURLCollectList  = "3"
	privURLTrackerRoute = "tracker.kugou.com"
)

// ErrEncryptedAudio 表示服务端只给了加密音频（en_tracker_url + en_ekey），
// 当前没有可用的纯 Go 解密路径。
//
// 依据（本仓库实网样本与上游说明）：
//   - 加密条目只有 .mgg（128/320）或 .mflac（flac）地址，路径里带 en_<hash>；
//   - 配套字段 en_ekey 是 720 字节高熵二进制（base64 后 960 字符），不是
//     可用的对称密钥，也不是 KGM v3 那种“密钥就在文件头”的自解密格式；
//   - 解 en_ekey 需要官方客户端内置的私钥，上游 KuGouMusicApi 在文档里明确写
//     “该接口存在音频加密（目前无法解码）”，kugou_sdk 也把 playback_multi 的
//     加密响应列为未落地项。
//
// 所以这里返回明确错误，让上层决定是否回落到 /v5/url 的明文档位。
var ErrEncryptedAudio = errors.New("kugou: 音频已加密，暂无法纯 Go 解密")

// PrivURLEntry 是 /v6/priv_url 返回的单个音质条目。
type PrivURLEntry struct {
	Quality   string // 服务端 quality：128 / 320 / flac / high / viper_* 等
	Format    string // 明文音频扩展名（info.extname），可能为空
	BitRate   int64  // bps（info.bitrate 是 kbps，已折算）
	Size      int64  // 明文字节数；仅加密条目时为 0
	URL       string // 明文地址（tracker_url 首选）
	BackupURL []string
	Status    int
	Privilege int
	// Paid 表示该条目被付费/权限拦截：fail_process 非 0 或 pay_type>0。
	// 注意 privilege 不是付费标志：实网可播条目 privilege 常为 8/10。
	Paid bool
	// Encrypted 表示该条目只返回了 en_tracker_url，需要 en_ekey 解密。
	Encrypted     bool
	EncryptedURL  string // en_tracker_url 首选，仅 Encrypted 时有值
	EncryptedKey  string // en_ekey，base64，仅 Encrypted 时有值
	EncryptedFmt  string // en_extname，通常是 mgg / mflac
	EncryptedSize int64  // en_filesize
}

// Playable 表示条目带明文地址，可以直接交给播放层。
func (e PrivURLEntry) Playable() bool { return strings.TrimSpace(e.URL) != "" }

// PrivURL 调用 /v6/priv_url 一次取多个音质的地址。
//
// qualities 为空时按上游默认批量请求（128/320/flac/high/…）；传了不支持的值
// 会在本地报错，不会把未知字符串发给服务端。响应里每个音质一项，条目自身
// 的 status/privilege 决定是否可用；整体 status 失败时按 /v5/url 的规则分类。
//
// 注意：该端点对登录态与 dfid 比 /v5/url 更敏感，VIP 音质需要概念版会员。
// 未登录时常见 error_code=20010/20018，会映射到 ErrNotLoggedIn。
func (c *Client) PrivURL(ctx context.Context, song Song, qualities ...Quality) ([]PrivURLEntry, error) {
	hash := strings.ToLower(strings.TrimSpace(song.Hash))
	if hash == "" {
		return nil, fmt.Errorf("歌曲缺少 hash，无法获取播放地址: %w", ErrNoCopyright)
	}

	// 实网结论：`qualities[]` 数组只回第一条，且 high 会漂移成 flac（同一首歌
	// 请求 [high,flac,320,128] 返回 flac）。单值 `quality` 字段才能稳定拿到目标档，
	// 所以按请求的每一档各发一次，再按 quality 去重合并。
	requested, err := privURLQualities(qualities)
	if err != nil {
		return nil, err
	}

	out := make([]PrivURLEntry, 0, len(requested))
	seen := make(map[string]struct{}, len(requested))
	for _, qual := range requested {
		items, err := c.privURLOne(ctx, song, qual)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			entry := item.entry()
			key := strings.ToLower(strings.TrimSpace(entry.Quality))
			if key == "" {
				key = qual
			}
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, entry)
		}
	}
	return out, nil
}

// privURLOne 用单值 quality 取一档地址。响应里仍可能只有别的档（服务端降级），
// 由调用方按 quality 过滤，这里不做判断。
func (c *Client) privURLOne(ctx context.Context, song Song, quality string) ([]privURLItem, error) {
	hash := strings.ToLower(strings.TrimSpace(song.Hash))
	if hash == "" {
		return nil, fmt.Errorf("歌曲缺少 hash，无法获取播放地址: %w", ErrNoCopyright)
	}

	token, userID := c.session()
	device := c.Device()
	userid := "0"
	if strings.TrimSpace(userID) != "" {
		userid = strings.TrimSpace(userID)
	}
	now := c.cfg.Now()

	// tracker_param.key 与 /v5/url 的 encryptKey 是同一套算法：
	// MD5(hash + SignKeySalt + appid + mid + userid)。
	key := SignKey(hash, c.cfg.SignKeySalt, c.cfg.AppID, device.Mid(), userid)

	body, err := marshalJSONValue(Object{
		{Key: "area_code", Value: "1"},
		{Key: "behavior", Value: "play"},
		{Key: "quality", Value: quality},
		{Key: "resource", Value: Object{
			// 概念版要求字符串形态；发送数字会被判参数错误（实网 error_code=20010）。
			{Key: "album_audio_id", Value: strings.TrimSpace(song.AudioID)},
			{Key: "collect_list_id", Value: privURLCollectList},
			{Key: "collect_time", Value: now.UnixMilli()},
			{Key: "hash", Value: hash},
			{Key: "id", Value: 0},
			{Key: "page_id", Value: 1},
			{Key: "type", Value: "audio"},
		}},
		{Key: "token", Value: token},
		{Key: "tracker_param", Value: Object{
			{Key: "all_m", Value: 1},
			{Key: "auth", Value: ""},
			{Key: "is_free_part", Value: 0},
			{Key: "key", Value: key},
			{Key: "module_id", Value: 0},
			{Key: "need_climax", Value: 1},
			{Key: "need_xcdn", Value: 1},
			{Key: "open_time", Value: ""},
			{Key: "pid", Value: privURLPID},
			{Key: "pidversion", Value: privURLPIDVersion},
			{Key: "priv_vip_type", Value: privURLPrivVipType},
			// vip_token / vip_type 目前没有随会话持久化，先按未开通发送；
			// 服务端仍会按 token 判定权限（见 docs 的待验证项）。
			{Key: "viptoken", Value: ""},
		}},
		{Key: "userid", Value: userid},
		{Key: "vip", Value: 0},
	})
	if err != nil {
		return nil, fmt.Errorf("构造多音质取链请求: %w", err)
	}

	resp, err := c.Do(ctx, &Request{
		Method: http.MethodPost,
		URL:    privURLPath,
		Body:   body,
		Sign:   SignAndroid,
		// 与 /v5/url 一样：失败原因在业务字段里，交给本层分类。
		AllowBizError: true,
		ReadOnly:      true,
		Headers:       map[string]string{"x-router": privURLTrackerRoute},
	})
	if err != nil {
		return nil, err
	}

	var payload privURLPayload
	if err := resp.TopLevel(&payload); err != nil {
		return nil, fmt.Errorf("解析多音质取链响应: %w", err)
	}

	status := int(rawInt64(payload.Status))
	errcode := int(rawInt64(payload.ErrorCode))
	if errcode != 0 {
		// 顶层 error_code 是接口级失败（未登录、参数错误、风控）。
		return nil, fmt.Errorf("多音质取链失败（error_code=%d）: %w", errcode, ErrorFromCode(errcode, payload.Message))
	}
	items, err := decodeJSONArray[privURLItem](payload.Data)
	if err != nil {
		return nil, fmt.Errorf("解析多音质取链列表: %w", err)
	}
	if len(items) == 0 {
		// 没有条目时 status 才有意义：0 是失败，5 是服务异常，其余按无版权。
		if status == 5 {
			return nil, fmt.Errorf("多音质取链时服务异常（status=5）: %w", ErrNetwork)
		}
		return nil, fmt.Errorf("多音质取链未返回任何音质（status=%d）: %w", status, ErrNoCopyright)
	}
	return items, nil
}

// PrivURLSource 从 /v6/priv_url 的结果里取指定音质。
//
// 只有服务端返回明文地址时才成功；加密条目返回 ErrEncryptedAudio，缺失或
// 无权限返回 ErrQualityUnavailable / ErrVIPOnly。调用方可以据此回落到
// /v5/url，而不是把加密字节当音频播放。
func (c *Client) PrivURLSource(ctx context.Context, song Song, q Quality) (AudioSource, error) {
	want, ok := qualityParam(q)
	if !ok {
		return AudioSource{}, fmt.Errorf("不支持的音质档位 %d", q)
	}
	entries, err := c.PrivURL(ctx, song, q)
	if err != nil {
		return AudioSource{}, err
	}
	for _, entry := range entries {
		if !strings.EqualFold(strings.TrimSpace(entry.Quality), want) {
			continue
		}
		if entry.Playable() {
			return AudioSource{
				URL:       entry.URL,
				Format:    strings.ToLower(strings.TrimSpace(entry.Format)),
				ExpiresAt: inferURLExpiry(entry.URL),
				Size:      entry.Size,
			}, nil
		}
		// 没有明文地址：先区分“加密”“付费”“确实没有该资源”。
		if entry.Encrypted {
			return AudioSource{}, fmt.Errorf("音质 %s 只返回加密音频（%s，ekey %d 字节）: %w",
				want, firstText(entry.EncryptedFmt, "mgg"), len(entry.EncryptedKey), ErrEncryptedAudio)
		}
		if entry.Paid || entry.Status != 1 {
			if entry.Paid {
				return AudioSource{}, fmt.Errorf("该音质需要概念版 VIP（quality=%s）: %w", want, ErrVIPOnly)
			}
			return AudioSource{}, fmt.Errorf("该音质当前不可用（quality=%s，status=%d）: %w", want, entry.Status, ErrQualityUnavailable)
		}
		return AudioSource{}, fmt.Errorf("音质 %s 未返回可用地址: %w", want, ErrQualityUnavailable)
	}
	return AudioSource{}, fmt.Errorf("响应中没有音质 %s: %w", want, ErrQualityUnavailable)
}

// privURLQualities 把 Quality 转成上游 qualities[]。
func privURLQualities(qualities []Quality) ([]string, error) {
	if len(qualities) == 0 {
		// 上游默认批量：常用的 128/320/flac/high，避免一次要满 9 档。
		return []string{"128", "320", "flac", "high"}, nil
	}
	out := make([]string, 0, len(qualities))
	seen := make(map[string]bool, len(qualities))
	for _, q := range qualities {
		param, ok := qualityParam(q)
		if !ok {
			return nil, fmt.Errorf("不支持的音质档位 %d", q)
		}
		if seen[param] {
			continue
		}
		seen[param] = true
		out = append(out, param)
	}
	return out, nil
}

// session 返回当前 token 与 userid 快照。
func (c *Client) session() (token, userID string) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.token, c.userID
}

// --- 线格式 ---

type privURLPayload struct {
	Status    json.RawMessage `json:"status"`
	ErrorCode json.RawMessage `json:"error_code"`
	Message   string          `json:"message"`
	Data      json.RawMessage `json:"data"`
}

type privURLItem struct {
	Quality     string          `json:"quality"`
	Status      json.RawMessage `json:"status"`
	Privilege   json.RawMessage `json:"privilege"`
	FailProcess json.RawMessage `json:"fail_process"` // 数字位掩码，语义待验证，暂不参与判定
	PayType     json.RawMessage `json:"pay_type"`
	Info        privURLInfo     `json:"info"`
}

type privURLInfo struct {
	TrackerURL    stringList      `json:"tracker_url"`
	EnTrackerURL  stringList      `json:"en_tracker_url"`
	ExtName       string          `json:"extname"`
	EnExtName     string          `json:"en_extname"`
	BitRate       json.RawMessage `json:"bitrate"`
	FileSize      json.RawMessage `json:"filesize"`
	EnFileSize    json.RawMessage `json:"en_filesize"`
	EnKey         string          `json:"en_ekey"`
	Duration      json.RawMessage `json:"duration"`
	TrackerStatus json.RawMessage `json:"tracker_status"`
}

func (i privURLItem) entry() PrivURLEntry {
	plain := firstHTTPURL(i.Info.TrackerURL)
	encrypted := firstHTTPURL(i.Info.EnTrackerURL)
	privilege := int(rawInt64(i.Privilege))
	payType := int(rawInt64(i.PayType))
	failProcess := int(rawInt64(i.FailProcess))
	entry := PrivURLEntry{
		Quality:   strings.TrimSpace(i.Quality),
		BitRate:   normalizeBitRate(rawInt64(i.Info.BitRate)),
		Size:      rawInt64(i.Info.FileSize),
		URL:       plain,
		BackupURL: nonEmptyURLs(i.Info.TrackerURL),
		Status:    int(rawInt64(i.Status)),
		Privilege: privilege,
		// 实网结论：可播条目 privilege 常是 8/10，同时 _msg 写 "Allow: the audio is
		// free(copyright)"、fail_process=0、pay_type=0。所以 privilege>0 并不表示付费，
		// 只能说明“有权限标记”。付费/拦截看 fail_process 位掩码与 pay_type。
		Paid:          failProcess != 0 || payType > 0,
		EncryptedFmt:  strings.ToLower(strings.TrimSpace(i.Info.EnExtName)),
		EncryptedSize: rawInt64(i.Info.EnFileSize),
	}
	// extname 描述的是明文资源；只有加密地址时它并不成立（例如 extname=mp3
	// 但实际只有 mgg），所以只在有明文地址时填 Format。
	if plain != "" {
		entry.Format = strings.ToLower(strings.TrimSpace(i.Info.ExtName))
	}
	if plain == "" && encrypted != "" {
		entry.Encrypted = true
		entry.EncryptedURL = encrypted
		entry.EncryptedKey = strings.TrimSpace(i.Info.EnKey)
	}
	return entry
}

func firstHTTPURL(list stringList) string {
	for _, u := range list {
		u = strings.TrimSpace(u)
		if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
			return u
		}
	}
	return ""
}

func nonEmptyURLs(list stringList) []string {
	out := make([]string, 0, len(list))
	for _, u := range list {
		if u = strings.TrimSpace(u); u != "" {
			out = append(out, u)
		}
	}
	return out
}
