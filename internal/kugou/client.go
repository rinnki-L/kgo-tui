package kugou

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// 概念版 lite 固定身份。clientver 会随客户端升级上调，端点层可按需覆盖。
const (
	DefaultBaseURL       = "https://gateway.kugou.com"
	DefaultAppID         = "3116"
	DefaultClientVersion = "11440"
	DefaultUserAgent     = "Android15-1070-11083-46-0-DiscoveryDRADProtocol-wifi"
	// DefaultRegisterBaseURL 是设备注册服务地址，与网关不同。
	DefaultRegisterBaseURL = "https://userservice.kugou.com"
)

// 上游 request.js 固定注入的内部请求头，值不是凭证，但会参与风控判定。
var DefaultHeaders = map[string]string{
	"kg-rc":    "1",
	"kg-thash": "5d816a0",
	"kg-rec":   "1",
	"kg-rf":    "B9EDA08A64250DEFFBCADDEE00F8F25F",
}

// Config 是 Client 的依赖配置。零值字段在 NewClient 里收敛为默认值；
// 盐值为空时回落到 constants.go 的内嵌 lite 默认盐，非空显式值优先。
type Config struct {
	BaseURL       string
	AppID         string
	ClientVersion string
	UserAgent     string

	// SignSalt/WebSalt/RegisterSalt/SignKeySalt 对应 android/web/register/encryptKey 的盐。
	SignSalt     string
	WebSalt      string
	RegisterSalt string
	SignKeySalt  string

	// Headers 是额外默认请求头（如某个端点族要求的 kg-tid），与 DefaultHeaders 合并。
	Headers map[string]string

	Proxy        string // 为空时读 KUGOU_API_PROXY；仅支持 http/https
	Timeout      time.Duration
	Concurrency  int
	Retries      int
	RetryBackoff time.Duration

	Now  func() time.Time
	Rand io.Reader

	Transport  http.RoundTripper // 测试注入；与 Proxy 互斥
	HTTPClient *http.Client      // 非空时完全接管 Transport/Proxy

	Device      Device
	Token       string
	UserID      string
	DeviceStore *DeviceStore

	// RegisterPublicKey 是 register_dev 的 RSA 公钥（PEM）；为空时用概念版内置公钥。
	RegisterPublicKey string
	// RegisterBaseURL 是设备注册服务地址；为空时用 DefaultRegisterBaseURL。
	RegisterBaseURL string
}

// DefaultConfig 返回可直接使用的默认配置，包含内嵌的 lite 签名盐。
func DefaultConfig() Config {
	return Config{
		BaseURL:         DefaultBaseURL,
		AppID:           DefaultAppID,
		ClientVersion:   DefaultClientVersion,
		UserAgent:       DefaultUserAgent,
		SignSalt:        DefaultSignSalt,
		WebSalt:         DefaultWebSalt,
		SignKeySalt:     DefaultSignKeySalt,
		Timeout:         10 * time.Second,
		Concurrency:     4,
		Retries:         2,
		RetryBackoff:    300 * time.Millisecond,
		Now:             time.Now,
		Rand:            rand.Reader,
		RegisterBaseURL: DefaultRegisterBaseURL,
	}
}

// Cookie 是设备与会话标识的快照，对应上游在模块间传递的 cookie 对象。
type Cookie struct {
	DFID   string
	Mid    string
	GUID   string
	DEV    string
	MAC    string
	WEBGL  string
	Token  string
	UserID string
}

// Values 返回非空 cookie 键值对，便于写日志之外的回传或调试。
func (c Cookie) Values() map[string]string {
	out := make(map[string]string)
	add := func(k, v string) {
		if v != "" {
			out[k] = v
		}
	}
	add("dfid", c.DFID)
	add("KUGOU_API_MID", c.Mid)
	add("KUGOU_API_GUID", c.GUID)
	add("KUGOU_API_DEV", c.DEV)
	add("KUGOU_API_MAC", c.MAC)
	add("KUGOU_API_WEBGL", c.WEBGL)
	add("token", c.Token)
	add("userid", c.UserID)
	return out
}

// Request 描述一次协议请求。端点层负责填 Path/Params/Body 与 Sign。
type Request struct {
	Method string
	// URL 为绝对地址时直接使用；否则与 BaseURL（或 Client 的 BaseURL）拼接。
	URL     string
	BaseURL string
	Params  Params
	Body    []byte
	Headers map[string]string

	Sign         SignType
	EncryptKey   bool
	NotSignature bool // 真正跳过签名（上游字段名）
	NotSign      bool // 上游部分模块误用的字段名：按文档保留“仍然签名”的行为

	ClearDefaultParams  bool
	ClearDefaultHeaders bool

	// ReadOnly 标记“不改服务端状态”的 POST 读请求，使网络错误可重试。
	ReadOnly bool
	// AllowBizError 让业务失败不在这里返回错误，交给端点层按 status/fail_process 分类。
	AllowBizError bool
}

// NotSignIgnored 说明 NotSign 在上游不会跳过签名，仅用于让调用方自查。
func (r *Request) NotSignIgnored() bool { return r.NotSign && !r.NotSignature }

// Client 是协议核心：注入默认参数/请求头、签名、并发限流、重试与响应解析。
// 端点层只调用 Do，不直接碰 http.Client。
type Client struct {
	cfg  Config
	http *http.Client
	sem  chan struct{}
	base *url.URL

	mu     sync.RWMutex
	device Device
	token  string
	userID string
}

// NewClient 校验并规范化配置，构造可并发的客户端。
func NewClient(cfg Config) (*Client, error) {
	def := DefaultConfig()
	if cfg.BaseURL == "" {
		cfg.BaseURL = def.BaseURL
	}
	if cfg.AppID == "" {
		cfg.AppID = def.AppID
	}
	if cfg.ClientVersion == "" {
		cfg.ClientVersion = def.ClientVersion
	}
	if cfg.UserAgent == "" {
		cfg.UserAgent = def.UserAgent
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = def.Timeout
	}
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = def.Concurrency
	}
	if cfg.Concurrency > 6 {
		cfg.Concurrency = 6
	}
	if cfg.Retries < 0 {
		cfg.Retries = 0
	}
	if cfg.Retries > 2 {
		cfg.Retries = 2
	}
	if cfg.RetryBackoff <= 0 {
		cfg.RetryBackoff = def.RetryBackoff
	}
	if cfg.RegisterSalt == "" {
		cfg.RegisterSalt = "1014"
	}
	// 空值视为未设置，回落到内嵌 lite 默认盐；非空显式配置优先。
	if cfg.SignSalt == "" {
		cfg.SignSalt = def.SignSalt
	}
	if cfg.WebSalt == "" {
		cfg.WebSalt = def.WebSalt
	}
	if cfg.SignKeySalt == "" {
		cfg.SignKeySalt = def.SignKeySalt
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Rand == nil {
		cfg.Rand = rand.Reader
	}

	base, err := url.Parse(cfg.BaseURL)
	if err != nil || base.Scheme == "" || base.Host == "" {
		return nil, fmt.Errorf("kugou: BaseURL 无效: %q", cfg.BaseURL)
	}

	httpClient := cfg.HTTPClient
	if httpClient == nil {
		transport := cfg.Transport
		if transport == nil {
			proxy, perr := resolveProxy(cfg.Proxy)
			if perr != nil {
				return nil, perr
			}
			transport = &http.Transport{
				Proxy:                 proxy,
				MaxIdleConns:          32,
				MaxIdleConnsPerHost:   cfg.Concurrency,
				IdleConnTimeout:       90 * time.Second,
				TLSHandshakeTimeout:   10 * time.Second,
				ResponseHeaderTimeout: cfg.Timeout,
			}
		}
		httpClient = &http.Client{Transport: transport}
	}

	c := &Client{
		cfg:    cfg,
		http:   httpClient,
		sem:    make(chan struct{}, cfg.Concurrency),
		base:   base,
		device: cfg.Device,
		token:  cfg.Token,
		userID: cfg.UserID,
	}
	return c, nil
}

func resolveProxy(raw string) (func(*http.Request) (*url.URL, error), error) {
	if raw == "" {
		raw = os.Getenv("KUGOU_API_PROXY")
	}
	if raw == "" {
		return nil, nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("kugou: 代理地址无效: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("kugou: 代理仅支持 http/https，当前为 %q", u.Scheme)
	}
	return http.ProxyURL(u), nil
}

// Config 返回规范化后的配置副本（盐值不用于日志）。
func (c *Client) Config() Config { return c.cfg }

// Cookie 返回当前设备与会话快照。
func (c *Client) Cookie() Cookie {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.cookieLocked()
}

func (c *Client) cookieLocked() Cookie {
	return Cookie{
		DFID:   c.device.DFID,
		Mid:    c.device.Mid(),
		GUID:   c.device.FingerprintGUID(),
		DEV:    c.device.DEV,
		MAC:    c.device.MAC,
		WEBGL:  c.device.WEBGL,
		Token:  c.token,
		UserID: c.userID,
	}
}

// SetSession 在扫码登录成功后更新内存会话。
func (c *Client) SetSession(token, userID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.token = token
	c.userID = userID
}

// SetDevice 更新内存里的设备身份（注册成功或重新生成时）。
func (c *Client) SetDevice(d Device) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.device = d
}

// Device 返回当前设备身份。
func (c *Client) Device() Device {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.device
}

// Do 发送请求并完成统一错误分类。并发上限之外的调用会等待上下文。
func (c *Client) Do(ctx context.Context, req *Request) (*Response, error) {
	if req == nil {
		return nil, errors.New("kugou: 空请求")
	}
	prepared, err := c.prepareLocked(req)
	if err != nil {
		return nil, err
	}

	select {
	case c.sem <- struct{}{}:
		defer func() { <-c.sem }()
	case <-ctx.Done():
		return nil, fmt.Errorf("等待请求并发额度: %w", ctx.Err())
	}

	ctx, cancel := c.withTimeout(ctx)
	defer cancel()

	return c.execute(ctx, req, prepared)
}

type preparedRequest struct {
	method      string
	url         *url.URL
	body        []byte
	headers     map[string]string
	contentType string
}

func (c *Client) prepareLocked(req *Request) (*preparedRequest, error) {
	c.mu.RLock()
	device := c.device
	token := c.token
	userID := c.userID
	c.mu.RUnlock()

	method := strings.ToUpper(strings.TrimSpace(req.Method))
	if method == "" {
		method = http.MethodGet
		req.Method = method
	}

	now := c.cfg.Now()
	clienttime := now.Unix()

	defaultParams := Params{
		{Key: "dfid", Value: defaultString(device.DFID, "-")},
		{Key: "mid", Value: device.Mid()},
		{Key: "uuid", Value: "-"},
		{Key: "appid", Value: c.cfg.AppID},
		{Key: "clientver", Value: c.cfg.ClientVersion},
		{Key: "clienttime", Value: clienttime},
	}
	if token != "" {
		defaultParams = append(defaultParams, Param{Key: "token", Value: token})
	}
	if userID != "" && userID != "0" {
		defaultParams = append(defaultParams, Param{Key: "userid", Value: userID})
	}

	params := req.Params.Clone()
	if !req.ClearDefaultParams {
		params = MergeParams(defaultParams, params)
		if _, ok := params.Get("clienttime"); !ok {
			params = params.Set("clienttime", clienttime)
		}
	}

	if req.EncryptKey {
		if c.cfg.SignKeySalt == "" {
			return nil, MissingSaltError("signKey")
		}
		key := SignKey(
			params.GetString("hash"),
			c.cfg.SignKeySalt,
			c.cfg.AppID,
			params.GetString("mid"),
			params.GetString("userid"),
		)
		params = params.Set("key", key)
	}

	if !req.NotSignature && req.Sign != SignNone {
		if _, exists := params.Get("signature"); !exists {
			signature, err := c.sign(req.Sign, params, req.Body)
			if err != nil {
				return nil, err
			}
			params = params.Set("signature", signature)
		}
	}

	if req.Method == "" {
		req.Method = method
	}
	params = params.Clone()

	rawURL := req.URL
	if rawURL == "" {
		return nil, errors.New("kugou: 请求缺少 URL")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("kugou: 请求 URL 无效: %w", err)
	}
	if !u.IsAbs() {
		base := c.base
		if req.BaseURL != "" {
			parsed, perr := url.Parse(req.BaseURL)
			if perr != nil || parsed.Scheme == "" || parsed.Host == "" {
				return nil, fmt.Errorf("kugou: BaseURL 无效: %q", req.BaseURL)
			}
			base = parsed
		}
		u = base.ResolveReference(&url.URL{Path: singleSlashJoin(base.Path, u.Path), RawQuery: u.RawQuery})
	}
	q := u.Query()
	for k, vs := range params.QueryValues() {
		for _, v := range vs {
			q.Set(k, v)
		}
	}
	u.RawQuery = q.Encode()

	headers := map[string]string{}
	if !req.ClearDefaultHeaders {
		headers["User-Agent"] = c.cfg.UserAgent
		headers["dfid"] = defaultString(device.DFID, "-")
		if ct := params.GetString("clienttime"); ct != "" {
			headers["clienttime"] = ct
		}
		headers["mid"] = device.Mid()
		for k, v := range DefaultHeaders {
			headers[k] = v
		}
		for k, v := range c.cfg.Headers {
			headers[k] = v
		}
	}
	for k, v := range req.Headers {
		headers[k] = v
	}
	if req.ClearDefaultHeaders {
		if _, ok := headers["User-Agent"]; !ok {
			// 显式空值阻止 Go 自动补默认 UA，对齐 clearDefaultHeaders 语义。
			headers["User-Agent"] = ""
		}
	}

	contentType := ""
	if req.Body != nil {
		contentType = "application/json"
	}
	if ct, ok := headers["Content-Type"]; ok {
		contentType = ct
	}

	return &preparedRequest{
		method:      method,
		url:         u,
		body:        req.Body,
		headers:     headers,
		contentType: contentType,
	}, nil
}

func (c *Client) sign(kind SignType, params Params, body []byte) (string, error) {
	switch kind {
	case SignAndroid:
		if c.cfg.SignSalt == "" {
			return "", MissingSaltError("android")
		}
		return SignatureAndroid(params, body, c.cfg.SignSalt), nil
	case SignWeb:
		if c.cfg.WebSalt == "" {
			return "", MissingSaltError("web")
		}
		return SignatureWeb(params, body, c.cfg.WebSalt), nil
	case SignRegister:
		return SignatureRegister(params, c.cfg.RegisterSalt), nil
	case SignNone:
		return "", nil
	default:
		return "", fmt.Errorf("kugou: 未知签名类型 %d", kind)
	}
}

func (c *Client) withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= c.cfg.Timeout {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, c.cfg.Timeout)
}

func (c *Client) execute(ctx context.Context, req *Request, p *preparedRequest) (*Response, error) {
	retryable := isRetryable(req)
	attempts := 1
	if retryable {
		attempts += c.cfg.Retries
	}

	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			if err := sleepContext(ctx, c.cfg.RetryBackoff); err != nil {
				return nil, lastErr
			}
		}
		resp, err := c.roundTrip(ctx, p)
		if err != nil {
			lastErr = fmt.Errorf("请求 %s 失败: %w: %w", redactURL(p.url), ErrNetwork, err)
			if retryable && attempt < attempts-1 {
				continue
			}
			return nil, lastErr
		}

		out, bizErr := c.finishResponse(resp, req)
		if bizErr != nil {
			return out, bizErr
		}
		return out, nil
	}
	return nil, lastErr
}

func isRetryable(req *Request) bool {
	if req.ReadOnly {
		return true
	}
	switch strings.ToUpper(req.Method) {
	case "", http.MethodGet, http.MethodHead:
		return true
	default:
		return false
	}
}

func (c *Client) roundTrip(ctx context.Context, p *preparedRequest) (*http.Response, error) {
	httpReq, err := http.NewRequestWithContext(ctx, p.method, p.url.String(), bytes.NewReader(p.body))
	if err != nil {
		return nil, err
	}
	for k, v := range p.headers {
		httpReq.Header.Set(k, v)
	}
	if p.contentType != "" && len(p.body) > 0 {
		httpReq.Header.Set("Content-Type", p.contentType)
	}
	return c.http.Do(httpReq)
}

func (c *Client) finishResponse(httpResp *http.Response, req *Request) (*Response, error) {
	defer func() { _ = httpResp.Body.Close() }()
	const maxBody = 32 << 20
	body, err := io.ReadAll(io.LimitReader(httpResp.Body, maxBody+1))
	if err != nil {
		return nil, fmt.Errorf("读取响应失败: %w: %w", ErrNetwork, err)
	}
	if len(body) > maxBody {
		return nil, fmt.Errorf("响应体超过 %d 字节上限: %w", maxBody, ErrNetwork)
	}

	resp := &Response{
		StatusCode: httpResp.StatusCode,
		Header:     httpResp.Header.Clone(),
		Body:       body,
		SSA:        httpResp.Header.Get("ssa-code"),
	}
	for _, line := range httpResp.Header.Values("Set-Cookie") {
		if clean := cleanSetCookie(line); clean != "" {
			resp.Cookies = append(resp.Cookies, clean)
		}
	}

	env, err := ParseEnvelope(body)
	if err != nil {
		resp.EnvelopeErr = err
	} else {
		resp.Envelope = env
	}

	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		if req.AllowBizError && resp.Envelope.HasStatus {
			return resp, nil
		}
		return resp, HTTPStatusError(resp)
	}

	if resp.SSA != "" && !req.AllowBizError {
		return resp, fmt.Errorf("酷狗要求人机验证（ssa-code），请稍后重试或更换网络")
	}
	if !req.AllowBizError && resp.Envelope.HasStatus && !resp.Envelope.OK() {
		return resp, resp.Envelope.Err()
	}
	return resp, nil
}

func cleanSetCookie(raw string) string {
	if i := strings.IndexByte(raw, ';'); i >= 0 {
		raw = raw[:i]
	}
	return strings.TrimSpace(raw)
}

func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func redactURL(u *url.URL) string {
	if u == nil {
		return ""
	}
	clone := *u
	clone.User = nil
	clone.RawQuery = ""
	clone.Fragment = ""
	return clone.String()
}

func singleSlashJoin(basePath, path string) string {
	if strings.HasSuffix(basePath, "/") {
		basePath = strings.TrimSuffix(basePath, "/")
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return basePath + path
}

func defaultString(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}
