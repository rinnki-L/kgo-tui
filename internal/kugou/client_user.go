package kugou

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// ErrProfileEmpty 表示资料接口成功返回，但 data 里没有昵称与头像。
// 真实账号刚扫码登录后的短暂窗口可能返回 data:null；这不能当成“已登录但无资料”静默渲染。
var ErrProfileEmpty = errors.New("kugou: 用户资料为空")

// Profile 读取当前登录用户资料（昵称/头像/userid/会员类型）。
// p 为 RSA({token, clienttime}) 的大写 hex；响应 20017/20018 时清空内存会话。
// get_my_info 的 data 通常不含 userid（真实抓包确认），缺失时回落到会话里的 userid。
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
		UserType json.RawMessage `json:"user_type"`
		MType    json.RawMessage `json:"m_type"`
		YType    json.RawMessage `json:"y_type"`
	}
	if err := resp.DecodeData(&data); err != nil {
		if errors.Is(err, ErrNoData) {
			return User{}, fmt.Errorf("资料响应 data 为空: %w", ErrProfileEmpty)
		}
		return User{}, fmt.Errorf("解析用户资料: %w", err)
	}

	avatar := firstNonEmpty(data.Pic, data.UserPic, data.Avatar)
	nickname := strings.TrimSpace(data.Nickname)
	if nickname == "" && avatar == "" {
		// data:null / 空对象会在解码时不报错，直接返回零值 User；
		// 交给上层刷新会话后重试，而不是把空资料当成成功。
		return User{}, fmt.Errorf("资料响应缺少昵称与头像: %w", ErrProfileEmpty)
	}
	resolvedID := rawString(data.UserID)
	if resolvedID == "" {
		resolvedID = userID
	}
	return User{
		Nickname:  nickname,
		AvatarURL: avatar,
		UserID:    resolvedID,
		VIPType:   vipLabel(rawString(data.VIPType), rawString(data.UserType), rawString(data.MType), rawString(data.YType)),
	}, nil
}

// vipLabel 把 get_my_info 的会员编码转成资料卡展示文案。
// 编码含义按上游 README：user_type 0=非会员、13=豪华 VIP、21=超级 VIP、
// 149=双卡超级；vip_type=6 表示超级 VIP；m_type/y_type 为月/年有效标记。
func vipLabel(vipType, userType, mType, yType string) string {
	switch userType {
	case "149":
		return "双卡超级 VIP"
	case "21":
		return "超级 VIP"
	case "13":
		return "VIP"
	}
	if vipType == "6" {
		return "超级 VIP"
	}
	for _, v := range []string{vipType, userType, mType, yType} {
		if v != "" && v != "0" {
			return "VIP"
		}
	}
	return "未开通"
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
