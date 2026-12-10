package kugou

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// Profile 读取当前登录用户资料（昵称/头像/userid/会员类型）。
// p 为 RSA({token, clienttime}) 的大写 hex；响应 20017/20018 时清空内存会话。
func (c *Client) Profile(ctx context.Context) (User, error) {
	cookie := c.Cookie()
	token := strings.TrimSpace(cookie.Token)
	userID := strings.TrimSpace(cookie.UserID)
	if token == "" || userID == "" || userID == "0" {
		return User{}, fmt.Errorf("读取用户资料需要登录: %w", ErrNotLoggedIn)
	}

	now := c.cfg.Now().Unix()
	pPlain, err := marshalJSONValue(Object{
		{Key: "token", Value: token},
		{Key: "clienttime", Value: now},
	})
	if err != nil {
		return User{}, err
	}
	p, err := rsaRawEncryptHex(pPlain, c.cfg.RegisterPublicKey, c.cfg.Rand)
	if err != nil {
		return User{}, err
	}
	p = strings.ToUpper(p)

	body, err := marshalJSONValue(Object{
		{Key: "visit_time", Value: now},
		{Key: "usertype", Value: 1},
		{Key: "p", Value: p},
		{Key: "userid", Value: numericOrString(userID)},
	})
	if err != nil {
		return User{}, err
	}

	resp, err := c.Do(ctx, &Request{
		Method:   http.MethodPost,
		URL:      "/v3/get_my_info",
		Params:   Params{{Key: "plat", Value: 1}},
		Body:     body,
		Sign:     SignAndroid,
		Headers:  map[string]string{"x-router": "usercenter.kugou.com"},
		ReadOnly: true,
	})
	if err != nil {
		c.clearSessionOnInvalid(resp)
		return User{}, err
	}

	var data struct {
		Nickname string          `json:"nickname"`
		Pic      string          `json:"pic"`
		UserPic  string          `json:"user_pic"`
		Avatar   string          `json:"avatar"`
		UserID   json.RawMessage `json:"userid"`
		VIPType  json.RawMessage `json:"vip_type"`
	}
	if err := resp.DecodeData(&data); err != nil {
		return User{}, fmt.Errorf("解析用户资料: %w", err)
	}
	avatar := firstNonEmpty(data.Pic, data.UserPic, data.Avatar)
	return User{
		Nickname:  strings.TrimSpace(data.Nickname),
		AvatarURL: avatar,
		UserID:    rawString(data.UserID),
		VIPType:   rawString(data.VIPType),
	}, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
