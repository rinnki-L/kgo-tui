package kugou

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// 本文件只实现 phase 2 的歌单管理写操作：新建、收藏/取消收藏、删除、重命名。
// 读接口（Playlists/PlaylistSongs/PlaylistDetails）与加删歌仍在 client_playlist.go。
//
// 协议来源：MakcRe/KuGouMusicApi（MIT）module/playlist_add.js、playlist_del.js、
// playlist_update.js 与 util/request.js 的 createCloudRequest。
// 文档依据：docs/kugou-api.md §3.4、§5 歌单·新建/收藏、歌单·删除/取消收藏。
//
// 写操作都不重试；无法判定结果时返回 ErrPlaylistWriteUnconfirmed，
// 调用方不得自动重试（超时重试可能重复新建/重复收藏）。

// PlaylistTarget 是收藏他人歌单所需的源歌单标识。字段必须来自歌单详情或搜索
// 结果，不能从名称猜测：CreateUserID 缺失时 CollectPlaylist 直接报错。
type PlaylistTarget struct {
	GlobalID     string // global_collection_id，对应 list_create_gid
	ListID       string // 源歌单 listid，对应 list_create_listid
	Name         string // 源歌单名称，收藏后作为歌单名
	CreateUserID string // 歌单创建者 userid，对应 list_create_userid
	Source       int    // 来源标记；0 时按上游默认 1（他人歌单）
}

// ErrPlaylistWriteUnconfirmed 表示写请求已发出，但服务端没有返回可判定的
// status/结果。操作可能已经成功；不要自动重试，提示用户手动刷新确认。
var ErrPlaylistWriteUnconfirmed = errors.New("kugou: 歌单写操作结果无法确认")

// CreatePlaylist 新建自建歌单（/cloudlist.service/v5/add_list，type=0）。
// 该端点使用普通 android 签名，不走云歌单加密。
//
// 实测（2026-12，概念版 lite）响应外层 status=1/error_code=0，新歌单 id 不在
// data.listid，而在 data.info.listid（数字）；data.info 同时带
// global_collection_id/list_create_gid/name 等歌单字段，data 顶层只有
// list_count/total_ver 等列表级字段。addListID 按 data.info → data 兜底读取。
func (c *Client) CreatePlaylist(ctx context.Context, name string) (Playlist, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Playlist{}, errors.New("歌单名称不能为空")
	}
	token, userID, err := c.playlistSession()
	if err != nil {
		return Playlist{}, err
	}

	now := c.cfg.Now().Unix()
	body, err := marshalJSONValue(Object{
		{Key: "userid", Value: numericOrString(userID)},
		{Key: "token", Value: token},
		{Key: "total_ver", Value: 0},
		{Key: "name", Value: name},
		{Key: "type", Value: 0},
		// 新建歌单的 source 取值文档未固化（待验证），沿用上游 add_list 的默认路径。
		{Key: "source", Value: 0},
		{Key: "is_pri", Value: 0},
	})
	if err != nil {
		return Playlist{}, fmt.Errorf("构造新建歌单请求: %w", err)
	}

	resp, err := c.Do(ctx, &Request{
		Method: http.MethodPost,
		URL:    "/cloudlist.service/v5/add_list",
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
		return Playlist{}, fmt.Errorf("新建歌单失败: %w", err)
	}
	if err := playlistWriteConfirmed(resp, "新建歌单"); err != nil {
		return Playlist{}, err
	}

	listID, err := addListID(resp)
	if err != nil {
		return Playlist{}, err
	}
	return Playlist{ID: listID, ListID: listID, Name: name, Own: true}, nil
}

// CollectPlaylist 收藏他人歌单（/cloudlist.service/v5/add_list，type=1）。
// 只接受显式的源歌单标识，不按歌单名猜测 userid/listid。
func (c *Client) CollectPlaylist(ctx context.Context, target PlaylistTarget) error {
	token, userID, err := c.playlistSession()
	if err != nil {
		return err
	}
	name := strings.TrimSpace(target.Name)
	if name == "" {
		return errors.New("收藏歌单缺少名称")
	}
	listID := strings.TrimSpace(target.ListID)
	if listID == "" {
		return errors.New("收藏歌单缺少源歌单 listid")
	}
	createUserID := strings.TrimSpace(target.CreateUserID)
	if createUserID == "" {
		return errors.New("收藏歌单缺少创建者 userid（list_create_userid），请先刷新歌单详情")
	}
	source := target.Source
	if source == 0 {
		source = 1
	}

	body, err := marshalJSONValue(Object{
		{Key: "userid", Value: numericOrString(userID)},
		{Key: "token", Value: token},
		{Key: "total_ver", Value: 0},
		{Key: "name", Value: name},
		{Key: "type", Value: 1},
		{Key: "source", Value: source},
		{Key: "is_pri", Value: 0},
		{Key: "list_create_userid", Value: numericOrString(createUserID)},
		{Key: "list_create_listid", Value: numericOrString(listID)},
		// list_create_gid 在文档里没有单列，上游 add_list 会带；值待验证。
		{Key: "list_create_gid", Value: strings.TrimSpace(target.GlobalID)},
		{Key: "from_shupinmv", Value: 0},
	})
	if err != nil {
		return fmt.Errorf("构造收藏歌单请求: %w", err)
	}

	resp, err := c.Do(ctx, &Request{
		Method: http.MethodPost,
		URL:    "/cloudlist.service/v5/add_list",
		Body:   body,
		Sign:   SignAndroid,
	})
	if err != nil {
		c.clearSessionOnInvalid(resp)
		return fmt.Errorf("收藏歌单失败: %w", err)
	}
	return playlistWriteConfirmed(resp, "收藏歌单")
}

// DeletePlaylist 删除自建歌单（/v2/delete_list，type=0）。
// 文档只给出 type:1 的取消收藏载荷，自建歌单的 type 取值标“待验证”；
// 失败时不要换 type 重试，以免误删收藏歌单。
func (c *Client) DeletePlaylist(ctx context.Context, playlist Playlist) error {
	return c.deleteList(ctx, playlist, 0, "删除歌单")
}

// UncollectPlaylist 取消收藏他人歌单（/v2/delete_list，type=1，文档明示）。
func (c *Client) UncollectPlaylist(ctx context.Context, playlist Playlist) error {
	return c.deleteList(ctx, playlist, 1, "取消收藏歌单")
}

// deleteList 走 playlistAesEncrypt 路径：随机 6 字符 AES key，body 为 base64 密文，
// query 带 RSA 加密的会话串 p 与 signParamsKey；响应按同一 AES key 解密。
func (c *Client) deleteList(ctx context.Context, playlist Playlist, listType int, action string) error {
	token, userID, err := c.playlistSession()
	if err != nil {
		return err
	}
	listID := strings.TrimSpace(playlist.ListID)
	if listID == "" {
		return fmt.Errorf("%s缺少 listid，请先刷新我的歌单", action)
	}

	aesKey, err := RandomString(c.cfg.Rand, 6)
	if err != nil {
		return err
	}
	aesKey = strings.ToLower(aesKey)
	ciphertext, err := playlistAESEncrypt(Object{
		{Key: "listid", Value: numericOrString(listID)},
		{Key: "total_ver", Value: 0},
		{Key: "type", Value: listType},
	}, aesKey)
	if err != nil {
		return fmt.Errorf("构造%s请求: %w", action, err)
	}
	portrait, err := cloudPortrait(aesKey, userID, token, c.cfg.RegisterPublicKey, c.cfg.Rand)
	if err != nil {
		return fmt.Errorf("%s会话加密: %w", action, err)
	}

	now := c.cfg.Now().Unix()
	clienttime := strconv.FormatInt(now, 10)
	resp, err := c.Do(ctx, &Request{
		Method: http.MethodPost,
		URL:    "/v2/delete_list",
		Params: Params{
			{Key: "clienttime", Value: now},
			{Key: "key", Value: SignParamsKey(c.cfg.AppID, c.cfg.SignSalt, c.cfg.ClientVersion, clienttime)},
			{Key: "last_area", Value: "gztx"},
			{Key: "last_time", Value: now},
			{Key: "p", Value: portrait},
		},
		Body:          ciphertext,
		Sign:          SignAndroid,
		Headers:       map[string]string{"x-router": "cloudlist.service.kugou.com"},
		AllowBizError: true, // 失败响应也是密文，不能交给 HTTPStatusError 先分类
	})
	if err != nil {
		c.clearSessionOnInvalid(resp)
		return fmt.Errorf("%s失败: %w", action, err)
	}
	return decryptPlaylistAESResponse(resp, aesKey, action)
}

// RenamePlaylist 重命名歌单（/v1/modify_list，云歌单 createCloudRequest 加密）。
// totalVer 是 /v7/get_all_list 对应歌单的版本号；文档给出 total_ver 但没有固定
// 取值，缺失时按 0 发送（待验证）。只发送名称相关字段，不动排序/标签/简介。
func (c *Client) RenamePlaylist(ctx context.Context, playlist Playlist, name string, totalVer int64) error {
	token, userID, err := c.playlistSession()
	if err != nil {
		return err
	}
	listID := strings.TrimSpace(playlist.ListID)
	if listID == "" {
		return errors.New("重命名歌单缺少 listid，请先刷新我的歌单")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("歌单名称不能为空")
	}
	listType := 0
	if !playlist.Own {
		listType = 1
	}

	body, err := marshalJSONValue(Object{
		{Key: "total_ver", Value: totalVer},
		{Key: "listid", Value: numericOrString(listID)},
		{Key: "type", Value: listType},
		{Key: "name", Value: name},
	})
	if err != nil {
		return fmt.Errorf("构造重命名歌单请求: %w", err)
	}
	if err := c.cloudRequest(ctx, "/v1/modify_list", body, userID, token, "重命名歌单"); err != nil {
		return fmt.Errorf("重命名歌单失败: %w", err)
	}
	return nil
}

// cloudRequest 是 cloudCall 的只判成败版本：写操作只关心 status。
func (c *Client) cloudRequest(ctx context.Context, path string, plain []byte, userID, token, action string) error {
	_, err := c.cloudCall(ctx, path, plain, userID, token, action)
	return err
}

// cloudCall 实现 upstream createCloudRequest 的请求/响应加解密：
// key=MD5(appid+appkey+clientver+clienttime)，p=大写 hex RSA({aes,uid,token})，
// body=AES-CBC(MD5(aes)[0:16] 作 key、[16:32] 作 IV)，响应同 key 解密。
// 不走普通 android 签名，因此 ClearDefaultParams + SignNone。
// 成功时返回已解密的响应，供需要读 data 的端点（如歌单排序的新版本号）使用。
func (c *Client) cloudCall(ctx context.Context, path string, plain []byte, userID, token, action string) (*Response, error) {
	aesKey, err := RandomString(c.cfg.Rand, 6)
	if err != nil {
		return nil, err
	}
	aesKey = strings.ToLower(aesKey)
	ciphertext, err := cloudAESEncrypt(plain, aesKey)
	if err != nil {
		return nil, fmt.Errorf("加密云歌单请求体: %w", err)
	}
	portrait, err := cloudPortrait(aesKey, userID, token, c.cfg.RegisterPublicKey, c.cfg.Rand)
	if err != nil {
		return nil, fmt.Errorf("加密云歌单会话串: %w", err)
	}

	now := c.cfg.Now().Unix()
	// lite 的 cloudlist appkey 与 android 签名盐同值（上游 CLOUDLIST_CONF.lite）。
	key := MD5String(fmt.Sprintf("%s%s%s%d", c.cfg.AppID, c.cfg.SignSalt, c.cfg.ClientVersion, now))

	resp, err := c.Do(ctx, &Request{
		Method: http.MethodPost,
		URL:    path,
		Params: Params{
			{Key: "appid", Value: c.cfg.AppID},
			{Key: "clientver", Value: c.cfg.ClientVersion},
			{Key: "mid", Value: c.Cookie().Mid},
			{Key: "clienttime", Value: now},
			{Key: "key", Value: key},
			{Key: "dfid", Value: defaultString(c.Cookie().DFID, "-")},
			{Key: "p", Value: portrait},
		},
		Body:               ciphertext,
		Sign:               SignNone,
		ClearDefaultParams: true,
		Headers:            map[string]string{"x-router": "cloudlist.service.kugou.com", "Content-Type": "application/json;charset=utf-8"},
		AllowBizError:      true,
	})
	if err != nil {
		return nil, err
	}
	plainResp, err := cloudAESDecrypt(resp.Body, aesKey)
	if err != nil {
		// 服务端未加密时按原文解析，与上游 createCloudRequest 的回退一致。
		plainResp = bytes.TrimSpace(resp.Body)
	}
	env, err := ParseEnvelope(plainResp)
	if err != nil {
		return nil, fmt.Errorf("%s失败：云歌单响应无法解析，操作结果未知: %w: %w", action, ErrPlaylistWriteUnconfirmed, err)
	}
	out := &Response{StatusCode: resp.StatusCode, Body: plainResp, Envelope: env}
	if err := playlistWriteConfirmed(out, action); err != nil {
		return nil, err
	}
	return out, nil
}

// decryptPlaylistAESResponse 解密 playlistAesEncrypt 路径（/v2/delete_list）的响应。
//
// 实测（2026-12，概念版 lite）：成功和失败响应都是 HTTP 200、
// Content-Type: application/octet-stream 的**原始 AES-CBC 密文**（不是 base64，
// 也不是 JSON；首字节通常不是 '{'，长度是 16 的整数倍），用请求里的同一 6 字符
// aes key 解密后才是普通外壳。成功时 status=1/error_code=0，data.info 是
// 被删歌单对象数组（含 listid），外带 list_count/total_ver；业务失败则是
// status/error_code/msg 外壳。
// 判定顺序不能只看首字节：原始 AES-CBC 密文首字节是随机的，约 2/256 概率
// 恰好落在 '{'(0x7b) 或 '['(0x5b) 上；若据此认为“已是明文”就会把密文直接
// ParseEnvelope 解析失败，把成功/业务失败误报成“无法确认”。因此改为以
// “能否解析出信封”为准：先试 ParseEnvelope(原文)；失败再依次尝试
// base64 解码后 AES 解密、原始 AES 解密，任一解出可解析信封即采用；
// 全部失败才归为“无法确认”。解密后的 envelope 仍按 status/error_code 分类。
func decryptPlaylistAESResponse(resp *Response, aesKey, action string) error {
	// 注意：绝不可对原始密文先 TrimSpace 再解密。原始 AES-CBC 密文首/尾字节是
	// 随机的，约 6/256 的概率落在空白字节（\t\n\v\f\r 空格）上；TrimSpace 会把
	// 它们删掉，使密文不再是块大小整数倍，解密必失败（且与首字节 '{'/'[' 一样
	// 会把成功/业务失败误报成“无法确认”）。因此解密一律用未裁剪的原始字节。
	body := resp.Body
	trimmed := bytes.TrimSpace(body)

	// 1. 已是明文 JSON（服务端未加密回退、网关错误页等）：直接用。
	parseErr := error(nil)
	if env, err := ParseEnvelope(trimmed); err == nil {
		return playlistWriteConfirmed(&Response{StatusCode: resp.StatusCode, Body: trimmed, Envelope: env}, action)
	} else {
		parseErr = err
	}

	// decryptEnvelope 尝试对一段字节做 AES 解密并解析信封；两者都成功才算命中。
	decryptEnvelope := func(data []byte) (*Response, bool) {
		dec, err := playlistAESDecrypt(data, aesKey)
		if err != nil {
			return nil, false
		}
		env, err := ParseEnvelope(dec)
		if err != nil {
			return nil, false
		}
		return &Response{StatusCode: resp.StatusCode, Body: dec, Envelope: env}, true
	}

	// 2. 原始密文：先按 base64（兼容上游部分路径），再按原始字节解密；
	//    任一 decrypt 成功且结果能解析成信封即采用。
	if raw, derr := base64.StdEncoding.DecodeString(string(trimmed)); derr == nil {
		if out, ok := decryptEnvelope(raw); ok {
			return playlistWriteConfirmed(out, action)
		}
	}
	if out, ok := decryptEnvelope(body); ok {
		return playlistWriteConfirmed(out, action)
	}
	if len(trimmed) != len(body) {
		if out, ok := decryptEnvelope(trimmed); ok {
			return playlistWriteConfirmed(out, action)
		}
	}

	// 3. 所有路径都解不出可解析信封：确实无法确认，保持哨兵语义。
	return fmt.Errorf("%s失败：响应无法解析，操作结果未知: %w: %w", action, ErrPlaylistWriteUnconfirmed, parseErr)
}

// addListID 从 add_list 响应读取新歌单 id。实测 id 在 data.info.listid；
// 旧样例/其他路径可能在 data.listid，按 info → 顶层顺序兜底。返回缺失时按
// “无法确认”处理：歌单可能已创建，但 UI 没有 id 可用，不能假装成功。
func addListID(resp *Response) (string, error) {
	if resp == nil || !resp.Envelope.HasData {
		return "", fmt.Errorf("新建歌单失败：未返回 listid，无法确认新歌单: %w", ErrPlaylistWriteUnconfirmed)
	}
	raw := bytes.TrimSpace(resp.Envelope.Data)
	if len(raw) > 0 && raw[0] == '[' {
		var items []json.RawMessage
		if err := json.Unmarshal(raw, &items); err == nil && len(items) > 0 {
			raw = items[0]
		}
	}
	var data struct {
		ListID    json.RawMessage `json:"listid"`
		ListIDAlt json.RawMessage `json:"list_id"`
		Info      json.RawMessage `json:"info"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return "", fmt.Errorf("解析新建歌单返回的 listid，无法确认新歌单: %w: %w", ErrPlaylistWriteUnconfirmed, err)
	}
	listID := strings.TrimSpace(cloudFirst(
		playlistIDField(data.ListID),
		playlistIDField(data.ListIDAlt),
		playlistIDFromObject(data.Info),
	))
	if listID == "" {
		return "", fmt.Errorf("新建歌单失败：响应没有 listid，无法确认新歌单: %w", ErrPlaylistWriteUnconfirmed)
	}
	return listID, nil
}

// playlistIDFromObject 从 data.info 这类对象里读 listid/list_id；空对象返回空串。
func playlistIDFromObject(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return ""
	}
	var obj struct {
		ListID    json.RawMessage `json:"listid"`
		ListIDAlt json.RawMessage `json:"list_id"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return ""
	}
	return strings.TrimSpace(cloudFirst(playlistIDField(obj.ListID), playlistIDField(obj.ListIDAlt)))
}

func playlistIDField(raw json.RawMessage) string {
	if len(bytes.TrimSpace(raw)) == 0 {
		return ""
	}
	return cloudString(raw)
}

// playlistWriteConfirmed 与 client_playlist.go 的 cloudWriteConfirmed 语义一致，
// 额外把“缺 status”分类成 ErrPlaylistWriteUnconfirmed，方便调用方识别。
func playlistWriteConfirmed(resp *Response, action string) error {
	if resp == nil || !resp.Envelope.HasStatus {
		return fmt.Errorf("%s失败：酷狗未返回 status，无法确认操作结果，请手动刷新后重试: %w", action, ErrPlaylistWriteUnconfirmed)
	}
	if !resp.Envelope.OK() {
		return fmt.Errorf("%s失败: %w", action, resp.Envelope.Err())
	}
	return nil
}

// cloudPortrait 生成 p 字段：RSA_PKCS1v15({"aes","uid","token"}) 的大写 hex。
func cloudPortrait(aesKey, uid, token, publicKeyPEM string, r io.Reader) (string, error) {
	hexStr, err := rsaPortrait(aesKey, uid, token, publicKeyPEM, r)
	if err != nil {
		return "", err
	}
	return strings.ToUpper(hexStr), nil
}

// cloudAESEncrypt 按 createCloudRequest 的形态输出原始 CBC 密文字节（不是 base64）。
func cloudAESEncrypt(plain []byte, aesKey string) ([]byte, error) {
	block, err := aes.NewCipher(aesKeyBytes(aesKey)[:16])
	if err != nil {
		return nil, err
	}
	iv := aesKeyBytes(aesKey)[16:32]
	padded := pkcs7Pad(plain, aes.BlockSize)
	out := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(out, padded)
	return out, nil
}

// cloudAESDecrypt 解密 createCloudRequest 的原始 CBC 响应字节。
func cloudAESDecrypt(data []byte, aesKey string) ([]byte, error) {
	if len(data) == 0 || len(data)%aes.BlockSize != 0 {
		return nil, errors.New("云歌单响应长度不是 AES 块大小的整数倍")
	}
	block, err := aes.NewCipher(aesKeyBytes(aesKey)[:16])
	if err != nil {
		return nil, err
	}
	iv := aesKeyBytes(aesKey)[16:32]
	out := make([]byte, len(data))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(out, data)
	return pkcs7Unpad(out, aes.BlockSize)
}
