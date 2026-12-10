package kugou

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// Response 是一次 HTTP 请求的结果。Body 是服务端原始字节；
// Envelope 是尽力解析出的统一外壳，歌词等顶层结构使用 TopLevel。
type Response struct {
	StatusCode  int
	Header      http.Header
	Cookies     []string // Set-Cookie 的干净 name=value，不含属性
	Body        []byte
	Envelope    Envelope
	EnvelopeErr error  // body 不是 JSON 对象时为解析错误（不影响 StatusCode）
	SSA         string // 响应头 ssa-code，表示需要人机验证
}

// Raw 返回原始响应体。
func (r *Response) Raw() []byte { return r.Body }

// TopLevel 直接解码顶层 JSON，用于没有 data 包裹的歌词响应。
func (r *Response) TopLevel(v any) error {
	if err := json.Unmarshal(r.Body, v); err != nil {
		return fmt.Errorf("解析响应 JSON: %w", err)
	}
	return nil
}

// DecodeData 解码统一外壳里的 data。
func (r *Response) DecodeData(v any) error { return r.Envelope.DecodeData(v) }

// Envelope 是酷狗统一响应外壳 {status, error_code, data, ...}。
// 歌词等少数服务没有 data 包裹，字段直接在顶层，解析时 HasData=false，
// 调用方应使用 Response.TopLevel 解码。
type Envelope struct {
	Status    int             `json:"status"`
	ErrorCode int             `json:"error_code"`
	Errcode   int             `json:"errcode"`
	Msg       string          `json:"msg"`
	Error     string          `json:"error"`
	Data      json.RawMessage `json:"data"`

	HasStatus  bool
	HasData    bool
	HasErrcode bool
}

// OK 判断业务成功：与上游 request.js 一致，status 非 0 且 error_code 为 0
// 即成功（普通接口 status=1，歌词服务 status=200）。没有 status 字段时
// 由调用方按自己的规则判断，这里返回 true 不做拦截。
func (e Envelope) OK() bool {
	if !e.HasStatus {
		return true
	}
	return e.Status != 0 && e.ErrorCode == 0
}

// Message 返回服务端给出的可读信息，可能为空。
func (e Envelope) Message() string {
	for _, s := range []string{e.Msg, e.Error} {
		if strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

// Err 把业务失败映射到内部哨兵错误；成功返回 nil。
func (e Envelope) Err() error {
	if e.OK() {
		return nil
	}
	code := e.ErrorCode
	if code == 0 && e.HasErrcode && e.Errcode != 0 {
		code = e.Errcode
	}
	return ErrorFromCode(code, e.Message())
}

// ErrorFromCode 把酷狗错误码映射为哨兵错误与中文信息。
// 未收录的码保留原始错误码，保证调用方仍能读到原因。
func ErrorFromCode(code int, serverMsg string) error {
	if code == 0 {
		if serverMsg != "" {
			return fmt.Errorf("酷狗接口返回失败: %s", serverMsg)
		}
		return errors.New("酷狗接口返回失败")
	}
	if msg, sentinel := errorCodeInfo(code); sentinel != nil {
		return fmt.Errorf("酷狗接口错误 %d（%s）: %w", code, msg, sentinel)
	} else if msg != "" {
		return fmt.Errorf("酷狗接口错误 %d（%s）", code, msg)
	}
	if serverMsg != "" {
		return fmt.Errorf("酷狗接口错误 %d: %s", code, serverMsg)
	}
	return fmt.Errorf("酷狗接口错误 %d", code)
}

func errorCodeInfo(code int) (string, error) {
	switch code {
	case 20006:
		return "签名或接口校验失败", nil
	case 20002:
		return "参数不合法", nil
	case 20010:
		return "参数错误或未登录", ErrNotLoggedIn
	case 20017, 20018:
		return "登录状态已失效，请重新扫码登录", ErrNotLoggedIn
	case 20020, 20021:
		return "验证码无效或已过期", nil
	case 20028:
		return "需要人机验证，请稍后重试或更换网络", nil
	case 34182:
		return "验证码无效或已过期", nil
	case 34175:
		return "该手机号关联多个账号", nil
	default:
		return "", nil
	}
}

// ParseEnvelope 解析统一外壳；body 不是 JSON 对象时返回错误。
func ParseEnvelope(body []byte) (Envelope, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return Envelope{}, fmt.Errorf("解析响应 JSON: %w", err)
	}
	env := Envelope{}
	if v, ok := raw["status"]; ok {
		env.HasStatus = true
		_ = json.Unmarshal(v, &env.Status)
	}
	if v, ok := raw["error_code"]; ok {
		_ = json.Unmarshal(v, &env.ErrorCode)
	}
	if v, ok := raw["errcode"]; ok {
		env.HasErrcode = true
		_ = json.Unmarshal(v, &env.Errcode)
	}
	if v, ok := raw["msg"]; ok {
		_ = json.Unmarshal(v, &env.Msg)
	}
	if v, ok := raw["error"]; ok {
		_ = json.Unmarshal(v, &env.Error)
	}
	if v, ok := raw["data"]; ok && string(v) != "null" {
		env.Data = v
		env.HasData = true
	}
	return env, nil
}

// DecodeData 把 data 字段解码到 v；没有 data 时返回 ErrNoData。
func (e Envelope) DecodeData(v any) error {
	if !e.HasData {
		return ErrNoData
	}
	if err := json.Unmarshal(e.Data, v); err != nil {
		return fmt.Errorf("解析响应 data: %w", err)
	}
	return nil
}

// ErrNoData 表示响应没有 data 字段（如歌词顶层结构）。
var ErrNoData = errors.New("kugou: 响应没有 data 字段")

// HTTPStatusError 把 HTTP 状态码分类。502 是上游对业务失败的包装：
// 能解析出业务错误时优先返回业务错误，否则归为网络失败。
func HTTPStatusError(resp *Response) error {
	if resp == nil {
		return fmt.Errorf("HTTP 请求失败: %w", ErrNetwork)
	}
	if resp.Envelope.HasStatus && !resp.Envelope.OK() {
		return resp.Envelope.Err()
	}
	switch {
	case resp.StatusCode == http.StatusBadGateway:
		return fmt.Errorf("酷狗网关返回 HTTP 502: %w", ErrNetwork)
	case resp.StatusCode == http.StatusTooManyRequests:
		return fmt.Errorf("请求过于频繁（HTTP 429），请稍后再试: %w", ErrNetwork)
	case resp.StatusCode >= 500:
		if resp.EnvelopeErr != nil {
			return fmt.Errorf("酷狗服务异常（HTTP %d，响应无法解析）: %w", resp.StatusCode, ErrNetwork)
		}
		return fmt.Errorf("酷狗服务异常（HTTP %d）: %w", resp.StatusCode, ErrNetwork)
	case resp.StatusCode >= 400:
		return fmt.Errorf("请求被拒绝（HTTP %d）", resp.StatusCode)
	default:
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
}

// ClassifySongURL 按 /v5/url 的 status/fail_process 区分失败原因。
// 成功返回 nil；这类响应不是普通 envelope，端点层应单独调用。
func ClassifySongURL(status, errcode int, failProcess []string) error {
	if status == 1 && (errcode == 0) {
		return nil
	}
	if errcode == 20028 {
		return fmt.Errorf("取播放地址需要人机验证，请稍后重试或更换网络")
	}
	switch status {
	case 2:
		for _, p := range failProcess {
			switch strings.ToLower(strings.TrimSpace(p)) {
			case "buy", "pkg", "vip":
				return fmt.Errorf("该歌曲需要概念版 VIP 或购买后才能播放: %w", ErrVIPOnly)
			}
		}
		return fmt.Errorf("该歌曲当前无法播放（status=2）: %w", ErrNoCopyright)
	case 3:
		return fmt.Errorf("该歌曲禁止访问: %w", ErrNoCopyright)
	case 5:
		return fmt.Errorf("取播放地址时服务异常（status=5）: %w", ErrNetwork)
	case 0:
		return fmt.Errorf("取播放地址失败（status=0）: %w", ErrNoCopyright)
	default:
		return fmt.Errorf("取播放地址失败（status=%d）: %w", status, ErrNoCopyright)
	}
}
