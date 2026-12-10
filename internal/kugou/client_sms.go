package kugou

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// 短信登录的两个服务地址。分离成变量便于 httptest 在包内替换，
// 生产路径同样不经过网关。
var (
	smsSendBaseURL   = "https://login.user.kugou.com"
	smsVerifyBaseURL = "https://loginserviceretry.kugou.com"
)

// smsGitVersion 是概念版 login_cellphone.js 里 lite 分支固定上报的 gitversion。
// 服务端会校验该字段存在；上游值随客户端版本变化，这里沿用当前 lite 身份（待验证）。
const smsGitVersion = "5f0b7c4"

// 短信登录的哨兵错误。上层用 errors.Is 区分文案与是否允许重试，
// 不要把错误码或手机号原样上屏。
var (
	ErrInvalidPhone      = errors.New("kugou: 手机号格式不正确")
	ErrSMSCodeExpired    = errors.New("kugou: 短信验证码已过期")
	ErrSMSCodeInvalid    = errors.New("kugou: 短信验证码错误或已失效")
	ErrSMSRateLimited    = errors.New("kugou: 短信请求过于频繁")
	ErrPhoneMultiAccount = errors.New("kugou: 手机号关联多个账号")
)

// NormalizePhone 把用户输入收敛成服务端需要的 11 位手机号。
// 支持常见写法 +86 138...、带空格或短横线；其他长度或非数字直接拒绝。
func NormalizePhone(phone string) (string, error) {
	s := strings.TrimSpace(phone)
	s = strings.NewReplacer(" ", "", "-", "").Replace(s)
	s = strings.TrimPrefix(s, "+86")
	if len(s) != 11 {
		return "", fmt.Errorf("手机号应为 11 位数字: %w", ErrInvalidPhone)
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return "", fmt.Errorf("手机号只能包含数字: %w", ErrInvalidPhone)
		}
	}
	return s, nil
}

// MaskPhone 按概念版客户端规则脱敏：保留前 2 位与最后 1 位，中间 5 个星号。
// 这是 login_cellphone.js 的 mobile 字段格式，日志与请求体都只使用该形式。
// 非 11 位输入按首尾各留 1 位、其余打码处理，避免异常输入完整泄漏。
func MaskPhone(phone string) string {
	s := strings.TrimSpace(phone)
	if s == "" {
		return ""
	}
	if normalized, err := NormalizePhone(s); err == nil {
		s = normalized
	}
	runes := []rune(s)
	if len(runes) == 11 {
		return string(runes[:2]) + "*****" + string(runes[len(runes)-1:])
	}
	if len(runes) <= 2 {
		return strings.Repeat("*", len(runes))
	}
	return string(runes[:1]) + strings.Repeat("*", len(runes)-2) + string(runes[len(runes)-1:])
}

// SMSCode 发送一次短信验证码。倒计时、重复点击拦截和按钮状态由调用方维护；
// 协议层只负责单次提交，并把频控错误归类为 ErrSMSRateLimited。
func (c *Client) SMSCode(ctx context.Context, phone string) error {
	normalized, err := NormalizePhone(phone)
	if err != nil {
		return err
	}
	body, err := marshalJSONValue(Object{
		{Key: "businessid", Value: 5},
		{Key: "mobile", Value: normalized},
		{Key: "plat", Value: 3},
	})
	if err != nil {
		return err
	}
	resp, err := c.Do(ctx, &Request{
		Method:        http.MethodPost,
		URL:           smsSendBaseURL + "/v7/send_mobile_code",
		Body:          body,
		Sign:          SignAndroid,
		Headers:       map[string]string{"Content-Type": "application/json"},
		AllowBizError: true,
	})
	if err != nil {
		return err
	}
	return classifySMSResponse(resp)
}

// LoginSMS 用手机号与验证码登录，成功后写入内存会话。
// 返回的 LoginState 只带状态与 userid；昵称由 Account 层在资料请求成功后补齐。
func (c *Client) LoginSMS(ctx context.Context, phone, code string) (LoginState, error) {
	return c.LoginSMSWithUser(ctx, phone, code, "")
}

// LoginSMSWithUser 在服务端返回 34175（一个手机号绑多个账号）后，
// 由用户选定账号再用 userid 重试。userid 为空等价于 LoginSMS。
func (c *Client) LoginSMSWithUser(ctx context.Context, phone, code, userID string) (LoginState, error) {
	info, err := c.loginByVerifyCode(ctx, phone, code, userID)
	if err != nil {
		return LoginState{}, err
	}
	return LoginState{Status: LoginOK, UserID: info.UserID}, nil
}

// loginByVerifyCode 是 /v7/login_by_verifycode 的实现，按概念版 lite
// login_cellphone.js 生成 AES 参数、RSA pk、t1/t2，并解析 secu_params。
func (c *Client) loginByVerifyCode(ctx context.Context, phone, code, userID string) (SessionInfo, error) {
	normalized, err := NormalizePhone(phone)
	if err != nil {
		return SessionInfo{}, err
	}
	code = strings.TrimSpace(code)
	if code == "" {
		return SessionInfo{}, fmt.Errorf("验证码为空: %w", ErrSMSCodeInvalid)
	}

	device := c.Device()
	now := c.cfg.Now()
	ms := now.UnixMilli()

	tempKey, err := RandomString(c.cfg.Rand, 16)
	if err != nil {
		return SessionInfo{}, err
	}
	tempKey = strings.ToLower(tempKey)
	paramsPlain, err := marshalJSONValue(Object{
		{Key: "mobile", Value: normalized},
		{Key: "code", Value: code},
	})
	if err != nil {
		return SessionInfo{}, err
	}
	paramsHex, err := aesEncryptHex(paramsPlain, aesLoginKey(tempKey), loginKeyIV(tempKey))
	if err != nil {
		return SessionInfo{}, err
	}

	pkPlain, err := marshalJSONValue(Object{
		{Key: "clienttime_ms", Value: ms},
		{Key: "key", Value: tempKey},
	})
	if err != nil {
		return SessionInfo{}, err
	}
	pk, err := rsaRawEncryptHex(pkPlain, c.cfg.RegisterPublicKey, c.cfg.Rand)
	if err != nil {
		return SessionInfo{}, err
	}
	pk = strings.ToUpper(pk)

	t1, err := aesEncryptHex([]byte("|"+fmt.Sprintf("%d", ms)), liteT1Key, liteT1IV)
	if err != nil {
		return SessionInfo{}, err
	}
	t2Plain := strings.Join([]string{
		device.GUID, "0f607264fc6318a92b9e13c65db7cd3c", device.MAC, device.DEV, fmt.Sprintf("%d", ms),
	}, "|")
	t2, err := aesEncryptHex([]byte(t2Plain), liteT2Key, liteT2IV)
	if err != nil {
		return SessionInfo{}, err
	}

	fields := Object{
		{Key: "plat", Value: 1},
		{Key: "support_multi", Value: 1},
		{Key: "t1", Value: t1},
		{Key: "t2", Value: t2},
		{Key: "clienttime_ms", Value: ms},
		{Key: "mobile", Value: MaskPhone(normalized)},
		{Key: "key", Value: SignParamsKey(c.cfg.AppID, c.cfg.SignSalt, c.cfg.ClientVersion, fmt.Sprintf("%d", ms))},
		{Key: "pk", Value: pk},
		{Key: "params", Value: paramsHex},
		{Key: "dfid", Value: defaultString(device.DFID, "-")},
		{Key: "dev", Value: device.DEV},
		{Key: "gitversion", Value: smsGitVersion},
	}
	if strings.TrimSpace(userID) != "" {
		fields = append(fields, Param{Key: "userid", Value: strings.TrimSpace(userID)})
	}
	body, err := marshalJSONValue(fields)
	if err != nil {
		return SessionInfo{}, err
	}

	resp, err := c.Do(ctx, &Request{
		Method: http.MethodPost,
		URL:    smsVerifyBaseURL + "/v7/login_by_verifycode",
		Body:   body,
		Sign:   SignAndroid,
		Headers: map[string]string{
			"Content-Type": "application/json",
			"support-calm": "1",
			"User-Agent":   "Android16-1070-11440-130-0-LOGIN-wifi",
		},
		AllowBizError: true,
	})
	if err != nil {
		return SessionInfo{}, err
	}
	if err := classifySMSResponse(resp); err != nil {
		return SessionInfo{}, err
	}

	var data struct {
		SecuParams string          `json:"secu_params"`
		Token      string          `json:"token"`
		UserID     json.RawMessage `json:"userid"`
		VIPType    json.RawMessage `json:"vip_type"`
		VIPToken   string          `json:"vip_token"`
		T1         string          `json:"t1"`
	}
	if err := resp.DecodeData(&data); err != nil {
		return SessionInfo{}, fmt.Errorf("解析短信登录响应: %w", err)
	}

	if data.SecuParams != "" {
		plain, derr := aesDecryptHex(data.SecuParams, aesLoginKey(tempKey), loginKeyIV(tempKey))
		if derr != nil {
			return SessionInfo{}, fmt.Errorf("解密短信登录响应: %w", derr)
		}
		var merged struct {
			Token    string          `json:"token"`
			UserID   json.RawMessage `json:"userid"`
			VIPType  json.RawMessage `json:"vip_type"`
			VIPToken string          `json:"vip_token"`
			T1       string          `json:"t1"`
		}
		if json.Unmarshal(plain, &merged) == nil && merged.Token != "" {
			data.Token = merged.Token
			if len(merged.UserID) > 0 {
				data.UserID = merged.UserID
			}
			if len(merged.VIPType) > 0 {
				data.VIPType = merged.VIPType
			}
			if merged.VIPToken != "" {
				data.VIPToken = merged.VIPToken
			}
			if merged.T1 != "" {
				data.T1 = merged.T1
			}
		} else {
			data.Token = strings.Trim(strings.TrimSpace(string(plain)), `"`)
		}
	}

	info := SessionInfo{
		Token:    strings.TrimSpace(data.Token),
		UserID:   rawString(data.UserID),
		VIPType:  rawString(data.VIPType),
		VIPToken: data.VIPToken,
		T1:       data.T1,
	}
	if info.Token == "" {
		return SessionInfo{}, errors.New("短信登录响应缺少 token")
	}
	if info.UserID == "" {
		return SessionInfo{}, errors.New("短信登录响应缺少 userid")
	}
	c.SetSession(info.Token, info.UserID)
	return info, nil
}

// classifySMSResponse 在 AllowBizError 下把业务失败重新分类。
// 顺序上先看 HTTP 频控，再看服务端错误码；未收录的码沿用统一错误映射。
func classifySMSResponse(resp *Response) error {
	if resp == nil {
		return fmt.Errorf("短信接口未返回响应: %w", ErrNetwork)
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return fmt.Errorf("短信接口 HTTP 429: %w", ErrSMSRateLimited)
	}
	if !resp.Envelope.HasStatus {
		return HTTPStatusError(resp)
	}
	if resp.Envelope.OK() {
		return nil
	}

	code := resp.Envelope.ErrorCode
	if code == 0 && resp.Envelope.HasErrcode {
		code = resp.Envelope.Errcode
	}
	switch code {
	case 20014, 20015, 20028, 30706, 30799, 34139:
		return fmt.Errorf("短信接口错误 %d: %w", code, ErrSMSRateLimited)
	case 20020:
		return fmt.Errorf("短信接口错误 %d: %w", code, ErrSMSCodeExpired)
	case 20021, 34182:
		return fmt.Errorf("短信接口错误 %d: %w", code, ErrSMSCodeInvalid)
	case 34175:
		return fmt.Errorf("短信接口错误 %d: %w", code, ErrPhoneMultiAccount)
	default:
		// 不拼接服务端 msg：错误信息会进日志，服务端原文可能回显手机号。
		return ErrorFromCode(code, "")
	}
}

// Account 的短信登录入口：发送验证码与 Client 相同；登录成功后刷新资料、
// 写入 t1 并把 token/userid 落到当前单账号会话文件。
func (a *Account) SMSCode(ctx context.Context, phone string) error {
	ctx, cancel := a.callContext(ctx)
	defer cancel()
	return a.client.SMSCode(ctx, phone)
}

// LoginSMS 登录当前手机号对应账号。一个手机号绑定多个账号时返回
// ErrPhoneMultiAccount，调用方应让用户选择账号后走 LoginSMSWithUser。
func (a *Account) LoginSMS(ctx context.Context, phone, code string) (LoginState, error) {
	return a.LoginSMSWithUser(ctx, phone, code, "")
}

// LoginSMSWithUser 用指定 userid 完成多账号场景下的短信登录。
func (a *Account) LoginSMSWithUser(ctx context.Context, phone, code, userID string) (LoginState, error) {
	ctx, cancel := a.callContext(ctx)
	defer cancel()

	// 登录另一个账号前清掉旧昵称，避免资料请求失败时把上一个账号的昵称写进会话。
	a.nickname = ""
	info, err := a.client.loginByVerifyCode(ctx, phone, code, userID)
	if err != nil {
		return LoginState{}, err
	}
	state := LoginState{Status: LoginOK, UserID: info.UserID}
	if err := a.applySession(info); err != nil {
		return state, err
	}

	// 昵称是展示信息，失败不阻断登录；token/t1 已在 applySession 中落盘。
	if user, perr := a.client.Profile(ctx); perr == nil && user.Nickname != "" {
		state.Nickname = user.Nickname
		a.nickname = user.Nickname
		if sess, ok := a.Session(); ok {
			_ = a.saveSession(sess)
		}
	}
	return state, nil
}

// SavedAccount 是一个已保存账号的展示用元数据。会话凭证仍由 config 的
// session 存储层单独保存；这里不携带 token，避免账号列表被日志或界面误打印。
type SavedAccount struct {
	UserID      string    `json:"user_id"`
	Nickname    string    `json:"nickname,omitempty"`
	PhoneMasked string    `json:"phone_masked,omitempty"`
	VIPType     string    `json:"vip_type,omitempty"`
	LastLoginAt time.Time `json:"last_login_at,omitempty"`
}

// Accounts 是账号列表与当前激活账号的快照，供账号页列出与切换。
// 持久化（config 多账号文件）不在本里程碑，调用方先自行拼接。
type Accounts struct {
	Items        []SavedAccount `json:"items"`
	ActiveUserID string         `json:"active_user_id,omitempty"`
}

// Active 返回当前激活账号；列表为空或 ActiveUserID 不在列表时 ok=false。
func (a Accounts) Active() (SavedAccount, bool) {
	if a.ActiveUserID == "" {
		return SavedAccount{}, false
	}
	return a.Find(a.ActiveUserID)
}

// Find 按 userid 查找账号。
func (a Accounts) Find(userID string) (SavedAccount, bool) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return SavedAccount{}, false
	}
	for _, item := range a.Items {
		if item.UserID == userID {
			return item, true
		}
	}
	return SavedAccount{}, false
}

// WithActive 返回切换后的账号快照；userid 不存在时返回原值并标记 false。
// 调用方拿到新快照后再让存储层替换激活会话。
func (a Accounts) WithActive(userID string) (Accounts, bool) {
	if _, ok := a.Find(userID); !ok {
		return a, false
	}
	a.ActiveUserID = userID
	return a, true
}
