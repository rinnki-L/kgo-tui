package kugou

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// 概念版听歌历史上传的固定身份。该端点族对 clientver 有下限要求，
// 不能用网关默认的 11440；appid 固定 3116，query 不传 plat。
const (
	historyUploadPath    = "/playhistory/youth/v1/upload_songs"
	historyAppID         = "3116"
	historyClientVersion = "11621"
)

// ReportPlay 上报一次播放（或删除）到概念版听歌历史。
// played=true 表示新增一条播放记录（op=1、pc=1）；false 表示删除记录（op=0）。
// 写操作不重试；需要登录，token/userid 同时写入 query 与 body，签名用概念版盐。
func (c *Client) ReportPlay(ctx context.Context, song Song, played bool) error {
	token, userID, err := c.historySession()
	if err != nil {
		return err
	}

	mxid := strings.TrimSpace(firstText(song.MixID, song.AudioID))
	n, err := strconv.ParseInt(mxid, 10, 64)
	if err != nil || n <= 0 {
		return fmt.Errorf("歌曲 %q 缺少有效的 mixsongid，无法上报播放历史", song.Title)
	}

	now := c.cfg.Now().Unix()
	op := 0
	if played {
		op = 1
	}
	body, err := marshalJSONValue(Object{
		{Key: "songs", Value: []Object{{
			{Key: "mxid", Value: n},
			{Key: "ot", Value: now},
			{Key: "pc", Value: 1},
			{Key: "op", Value: op},
		}}},
		{Key: "userid", Value: numericOrString(userID)},
		{Key: "token", Value: token},
		{Key: "type", Value: 1},
	})
	if err != nil {
		return fmt.Errorf("构造播放历史请求: %w", err)
	}

	device := c.Device()
	resp, err := c.Do(ctx, &Request{
		Method: http.MethodPost,
		URL:    historyUploadPath,
		// 概念版 youth 端点固定身份，并清掉网关默认的 appid/clientver/token 参数。
		Params: Params{
			{Key: "dfid", Value: defaultString(device.DFID, "-")},
			{Key: "appid", Value: historyAppID},
			{Key: "mid", Value: device.Mid()},
			{Key: "clientver", Value: historyClientVersion},
			{Key: "clienttime", Value: now},
			{Key: "uuid", Value: "-"},
		},
		Body:               body,
		Sign:               SignAndroid,
		ClearDefaultParams: true,
		Headers:            map[string]string{"Content-Type": "application/json; charset=utf-8"},
	})
	if err != nil {
		c.clearSessionOnInvalid(resp)
		return fmt.Errorf("上报播放历史: %w", err)
	}
	return historyWriteConfirmed(resp)
}

// historyWriteConfirmed 要求写请求显式返回 status：缺字段不能当成功，
// 否则 UI 会误报播放已同步。
func historyWriteConfirmed(resp *Response) error {
	if resp == nil || !resp.Envelope.HasStatus {
		return fmt.Errorf("上报播放历史失败：酷狗未返回 status，无法确认结果")
	}
	if !resp.Envelope.OK() {
		return fmt.Errorf("上报播放历史失败: %w", resp.Envelope.Err())
	}
	return nil
}

// historySession 返回历史上报所需的登录态。
func (c *Client) historySession() (token, userID string, err error) {
	cookie := c.Cookie()
	token = strings.TrimSpace(cookie.Token)
	userID = strings.TrimSpace(cookie.UserID)
	if token == "" || userID == "" || userID == "0" {
		return "", "", fmt.Errorf("上报播放历史需要登录: %w", ErrNotLoggedIn)
	}
	return token, userID, nil
}
