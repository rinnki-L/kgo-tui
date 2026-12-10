package kugou

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/rinnki-L/kgo-tui/internal/config"
)

// 登录服务地址。变量形式便于 httptest 在包内替换，生产路径不经过网关。
var (
	loginUserBaseURL    = "https://login-user.kugou.com"
	loginRefreshBaseURL = "http://login.user.kugou.com"
)

const (
	qrLoginPage = "https://h5.kugou.com/apps/loginQRCode/html/index.html"
	// qrTTL 是二维码的本地展示有效期；服务端未在 key 响应里返回过期时间，
	// 按 H5 登录页约 2 分钟的约定处理（待验证）。
	qrTTL = 2 * time.Minute

	// 概念版登录模块内置的 AES 常量（module/login_token.js）。
	liteLoginKey = "c24f74ca2820225badc01946dba4fdf7"
	liteLoginIV  = "adc01946dba4fdf7"
	liteT1Key    = "5e4ef500e9597fe004bd09a46d8add98"
	liteT1IV     = "04bd09a46d8add98"
	liteT2Key    = "fd14b35e3f81af3817a20ae7adae7020"
	liteT2IV     = "17a20ae7adae7020"
	liteT3       = "MCwwLDAsMCwwLDAsMCwwLDA="
)

// SessionInfo 是扫码登录或刷新得到的概念版会话字段。
type SessionInfo struct {
	Token    string
	UserID   string
	VIPType  string
	VIPToken string
	T1       string
}

// LoginQR 获取二维码 key 并拼出 H5 登录 URL。
// 参数按概念版客户端：appid=1001、type=1、plat=4、srcappid=2919，web 签名。
// qrcode_txt 里的 appid 与二维码 URL 里的 appid 都用本客户端平台 appid（概念版 3116）：
// 服务端返回的 qrcode_img 证实两者是同一个值，缺 appid 时 H5 登录页无法完成授权。
func (c *Client) LoginQR(ctx context.Context) (QRChallenge, error) {
	appID := c.cfg.AppID
	resp, err := c.Do(ctx, &Request{
		Method: http.MethodGet,
		URL:    loginUserBaseURL + "/v2/qrcode",
		Params: Params{
			{Key: "appid", Value: 1001},
			{Key: "type", Value: 1},
			{Key: "plat", Value: 4},
			{Key: "qrcode_txt", Value: qrLoginPage + "?appid=" + appID + "&"},
			{Key: "srcappid", Value: 2919},
		},
		Sign: SignWeb,
	})
	if err != nil {
		return QRChallenge{}, err
	}

	var data struct {
		QRCode string `json:"qrcode"`
	}
	if err := resp.DecodeData(&data); err != nil {
		return QRChallenge{}, fmt.Errorf("解析二维码 key: %w", err)
	}
	key := strings.TrimSpace(data.QRCode)
	if key == "" {
		return QRChallenge{}, errors.New("二维码接口未返回 key")
	}
	return QRChallenge{
		Key:       key,
		URL:       qrLoginPage + "?appid=" + appID + "&qrcode=" + key,
		ExpiresAt: c.cfg.Now().Add(qrTTL),
	}, nil
}

// LoginQRPoll 查询一次二维码状态。轮询节奏由调用方控制，这里不启动循环。
// 状态 0/1/2/4 分别映射 expired/waiting/scanned/ok；4 时写入内存会话。
func (c *Client) LoginQRPoll(ctx context.Context, key string) (LoginState, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return LoginState{}, errors.New("二维码 key 为空")
	}
	device := c.Device()
	resp, err := c.Do(ctx, &Request{
		Method: http.MethodGet,
		URL:    loginUserBaseURL + "/v2/get_userinfo_qrcode",
		Params: Params{
			{Key: "plat", Value: 4},
			{Key: "appid", Value: c.cfg.AppID},
			{Key: "srcappid", Value: 2919},
			{Key: "qrcode", Value: key},
			{Key: "dev", Value: device.DEV},
		},
		Sign: SignWeb,
	})
	if err != nil {
		return LoginState{}, err
	}

	var data struct {
		Status   int             `json:"status"`
		Token    string          `json:"token"`
		UserID   json.RawMessage `json:"userid"`
		Nickname string          `json:"nickname"`
	}
	if err := resp.DecodeData(&data); err != nil {
		return LoginState{}, fmt.Errorf("解析二维码状态: %w", err)
	}

	state := LoginState{UserID: rawString(data.UserID), Nickname: data.Nickname}
	switch data.Status {
	case 0:
		state.Status = LoginExpired
	case 1:
		state.Status = LoginWaiting
	case 2:
		state.Status = LoginScanned
	case 4:
		token := strings.TrimSpace(data.Token)
		if token == "" {
			return LoginState{}, errors.New("二维码已授权但响应缺少 token")
		}
		if state.UserID == "" {
			state.UserID = c.Cookie().UserID
		}
		c.SetSession(token, state.UserID)
		state.Status = LoginOK
	default:
		return LoginState{}, fmt.Errorf("未知二维码状态 %d", data.Status)
	}
	return state, nil
}

// RefreshSession 用当前 token 调用 login_by_token，成功后更新内存会话。
// t1 由扫码登录带入；为空时按上游行为发送空 t1。
func (c *Client) RefreshSession(ctx context.Context) (SessionInfo, error) {
	cookie := c.Cookie()
	if strings.TrimSpace(cookie.Token) == "" {
		return SessionInfo{}, fmt.Errorf("刷新登录需要 token: %w", ErrNotLoggedIn)
	}
	return c.loginByToken(ctx, cookie.Token, cookie.UserID, "")
}

// loginByToken 是 login_by_token 的实现，token/userid/t1 显式传入以便
// “失效后刷新”使用调用开始时捕获的旧会话。
func (c *Client) loginByToken(ctx context.Context, token, userID, t1 string) (SessionInfo, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return SessionInfo{}, fmt.Errorf("刷新登录需要 token: %w", ErrNotLoggedIn)
	}
	device := c.Device()
	now := c.cfg.Now()
	ms := now.UnixMilli()

	tempKey, err := RandomString(c.cfg.Rand, 16)
	if err != nil {
		return SessionInfo{}, err
	}
	tempKey = strings.ToLower(tempKey)
	paramsHex, err := aesEncryptHex([]byte("{}"), aesLoginKey(tempKey), loginKeyIV(tempKey))
	if err != nil {
		return SessionInfo{}, err
	}
	p3, err := aesEncryptHex([]byte(fmt.Sprintf(`{"clienttime":%d,"token":%s}`, now.Unix(), jsonString(token))), liteLoginKey, liteLoginIV)
	if err != nil {
		return SessionInfo{}, err
	}
	t1Plain := "|" + big.NewInt(ms).String()
	if strings.TrimSpace(t1) != "" {
		t1Plain = strings.TrimSpace(t1) + "|" + big.NewInt(ms).String()
	}
	t1Hex, err := aesEncryptHex([]byte(t1Plain), liteT1Key, liteT1IV)
	if err != nil {
		return SessionInfo{}, err
	}
	t2Plain := strings.Join([]string{
		device.GUID, "0f607264fc6318a92b9e13c65db7cd3c", device.MAC, device.DEV, big.NewInt(ms).String(),
	}, "|")
	t2Hex, err := aesEncryptHex([]byte(t2Plain), liteT2Key, liteT2IV)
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

	body, err := marshalJSONValue(Object{
		{Key: "dfid", Value: defaultString(device.DFID, "-")},
		{Key: "p3", Value: p3},
		{Key: "plat", Value: 1},
		{Key: "t1", Value: t1Hex},
		{Key: "t2", Value: t2Hex},
		{Key: "t3", Value: liteT3},
		{Key: "pk", Value: pk},
		{Key: "params", Value: paramsHex},
		{Key: "userid", Value: numericOrString(defaultString(userID, "0"))},
		{Key: "clienttime_ms", Value: ms},
		{Key: "dev", Value: device.DEV},
	})
	if err != nil {
		return SessionInfo{}, err
	}

	resp, err := c.Do(ctx, &Request{
		Method:  http.MethodPost,
		URL:     loginRefreshBaseURL + "/v5/login_by_token",
		Body:    body,
		Sign:    SignAndroid,
		Headers: map[string]string{"Content-Type": "application/json"},
	})
	if err != nil {
		c.clearSessionOnInvalid(resp)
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
		return SessionInfo{}, fmt.Errorf("解析刷新登录响应: %w", err)
	}

	if data.SecuParams != "" {
		plain, derr := aesDecryptHex(data.SecuParams, aesLoginKey(tempKey), loginKeyIV(tempKey))
		if derr != nil {
			return SessionInfo{}, fmt.Errorf("解密刷新登录响应: %w", derr)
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
		return SessionInfo{}, errors.New("刷新登录响应缺少 token")
	}
	if info.UserID == "" {
		info.UserID = c.Cookie().UserID
	}
	c.SetSession(info.Token, info.UserID)
	return info, nil
}

func (c *Client) clearSessionOnInvalid(resp *Response) {
	if resp == nil || !resp.Envelope.HasStatus {
		return
	}
	if resp.Envelope.ErrorCode == 20017 || resp.Envelope.ErrorCode == 20018 {
		c.clearSession()
	}
}

func (c *Client) clearSession() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.token = ""
	c.userID = ""
}

// 登录相关的 AES 密钥编码：key 直接用 32 个 ASCII 字符，iv 用 16 个。
func aesLoginKey(key string) string {
	return MD5String(key)
}

func loginKeyIV(key string) string {
	return aesLoginKey(key)[16:]
}

func aesEncryptHex(plain []byte, key, iv string) (string, error) {
	block, err := aes.NewCipher([]byte(key))
	if err != nil {
		return "", fmt.Errorf("初始化 AES: %w", err)
	}
	padded := pkcs7Pad(plain, aes.BlockSize)
	out := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, []byte(iv)).CryptBlocks(out, padded)
	return hex.EncodeToString(out), nil
}

func aesDecryptHex(cipherHex, key, iv string) ([]byte, error) {
	raw, err := hex.DecodeString(strings.TrimSpace(cipherHex))
	if err != nil {
		return nil, fmt.Errorf("解析 AES 密文: %w", err)
	}
	if len(raw) == 0 || len(raw)%aes.BlockSize != 0 {
		return nil, errors.New("AES 密文长度不是块大小的整数倍")
	}
	block, err := aes.NewCipher([]byte(key))
	if err != nil {
		return nil, fmt.Errorf("初始化 AES: %w", err)
	}
	out := make([]byte, len(raw))
	cipher.NewCBCDecrypter(block, []byte(iv)).CryptBlocks(out, raw)
	return pkcs7Unpad(out, aes.BlockSize)
}

// rsaRawEncryptHex 复现上游 cryptoRSAEncrypt / rsaRawEncrypt：
// 明文右侧补零到密钥长度（上游用 Uint8Array.set 从下标 0 写入，零在尾部），
// 再把整块按大端整数做裸 RSA（无 PKCS#1 头），输出定长小写 hex。
// 登录刷新与用户资料端点使用这套算法；补零方向写反会解不出 JSON，服务端返回 20006。
func rsaRawEncryptHex(plain []byte, publicKeyPEM string, r io.Reader) (string, error) {
	if publicKeyPEM == "" {
		publicKeyPEM = LiteRegisterPublicKey
	}
	pub, err := parseRSAPublicKey(publicKeyPEM)
	if err != nil {
		return "", err
	}
	keyLen := (pub.N.BitLen() + 7) / 8
	if len(plain) > keyLen {
		return "", errors.New("RSA 明文超过密钥长度")
	}
	buf := make([]byte, keyLen)
	copy(buf, plain)
	message := new(big.Int).SetBytes(buf)
	if message.Cmp(pub.N) >= 0 {
		return "", errors.New("RSA 明文不小于模数")
	}
	encrypted := new(big.Int).Exp(message, big.NewInt(int64(pub.E)), pub.N)
	return hex.EncodeToString(encrypted.FillBytes(make([]byte, keyLen))), nil
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// rawString 兼容数字与字符串两种 JSON 标量，缺失/null 返回空串。
func rawString(raw json.RawMessage) string {
	raw = json.RawMessage(strings.TrimSpace(string(raw)))
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return strings.Trim(string(raw), `"`)
}

// Account 把 Client 与会话文件装配在一起，供 cmd 直接构造：
// 有会话则恢复 token，扫码成功后自动落盘，退出时取消在途请求并清文件。
type Account struct {
	client   *Client
	path     string
	loadErr  error
	nickname string
	t1       string

	mu     sync.Mutex
	ctx    context.Context
	cancel context.CancelFunc
}

// NewAccount 读取持久化会话并构造 Client。会话文件缺失不是错误；
// 解析失败时返回可用的 Account，并通过 SessionError 暴露原因（按未登录启动）。
func NewAccount(cfg Config, sessionPath string) (*Account, error) {
	baseCtx, cancel := context.WithCancel(context.Background())
	a := &Account{path: sessionPath, ctx: baseCtx, cancel: cancel}
	if sessionPath != "" {
		sess, ok, err := config.LoadSession(sessionPath)
		if err != nil {
			a.loadErr = err
		} else if ok {
			if cfg.Token == "" {
				cfg.Token = sess.Token
				cfg.UserID = sess.UserID
			}
			a.nickname = sess.Nickname
			if cfg.Device.DFID == "" && sess.DeviceID != "" {
				cfg.Device.DFID = sess.DeviceID
			}
		}
	}
	client, err := NewClient(cfg)
	if err != nil {
		cancel()
		return nil, err
	}
	a.client = client
	return a, nil
}

// Client 返回底层协议客户端，供需要 MusicAPI 其它方法的调用方使用。
func (a *Account) Client() *Client { return a.client }

// SessionError 返回启动时读取会话文件的警告；没有则为 nil。
func (a *Account) SessionError() error { return a.loadErr }

// Session 返回当前内存会话的快照。
func (a *Account) Session() (config.Session, bool) {
	cookie := a.client.Cookie()
	if strings.TrimSpace(cookie.Token) == "" {
		return config.Session{}, false
	}
	return config.Session{
		Token:    cookie.Token,
		UserID:   cookie.UserID,
		Nickname: a.nickname,
		DeviceID: a.client.Device().DFID,
		SavedAt:  a.client.cfg.Now(),
	}, true
}

// LoginQR 在账号上下文内获取二维码。
func (a *Account) LoginQR(ctx context.Context) (QRChallenge, error) {
	ctx, cancel := a.callContext(ctx)
	defer cancel()
	return a.client.LoginQR(ctx)
}

// LoginQRPoll 轮询一次二维码状态；登录成功时先刷新一次会话（补 t1/延长有效期），
// 再补昵称并原子写入 0600 会话文件。刷新失败不阻断登录：扫码 token 本身仍可用。
func (a *Account) LoginQRPoll(ctx context.Context, key string) (LoginState, error) {
	ctx, cancel := a.callContext(ctx)
	defer cancel()
	state, err := a.client.LoginQRPoll(ctx, key)
	if err != nil {
		return state, err
	}
	if state.Status != LoginOK {
		return state, nil
	}

	// 刚扫码得到的 token 先经 login_by_token 交换一次：概念版客户端在登录后
	// 都会刷新登录态拿 t1/vip_token；紧随其后的资料、歌单请求依赖完整会话。
	// 用返回的 token/userid 覆盖内存会话；失败则恢复扫码 token，
	// 避免刷新失败把刚拿到的登录态清空、随后把空会话写进文件。
	qrToken, qrUserID := a.client.Cookie().Token, a.client.Cookie().UserID
	if info, rerr := a.client.loginByToken(ctx, qrToken, state.UserID, ""); rerr == nil {
		if strings.TrimSpace(info.UserID) != "" {
			state.UserID = strings.TrimSpace(info.UserID)
		}
		if strings.TrimSpace(info.T1) != "" {
			a.mu.Lock()
			a.t1 = strings.TrimSpace(info.T1)
			a.mu.Unlock()
		}
	} else {
		a.client.SetSession(qrToken, qrUserID)
	}

	if state.Nickname == "" {
		if user, perr := a.client.Profile(ctx); perr == nil {
			state.Nickname = user.Nickname
		}
	}
	if state.Nickname != "" {
		a.nickname = state.Nickname
	}
	sess, _ := a.Session()
	if err := a.saveSession(sess); err != nil {
		return state, err
	}
	return state, nil
}

// Profile 读取当前用户资料。token 失效或资料响应为空时，
// 用捕获的旧 token 自动刷新一次再重试。
func (a *Account) Profile(ctx context.Context) (User, error) {
	ctx, cancel := a.callContext(ctx)
	defer cancel()

	oldToken := a.client.Cookie().Token
	oldUserID := a.client.Cookie().UserID
	user, err := a.client.Profile(ctx)
	if err == nil {
		if user.Nickname != "" {
			a.nickname = user.Nickname
		}
		return user, nil
	}
	retryable := errors.Is(err, ErrNotLoggedIn) || errors.Is(err, ErrProfileEmpty)
	if !retryable || strings.TrimSpace(oldToken) == "" {
		if errors.Is(err, ErrNotLoggedIn) {
			_ = a.clearPersisted()
		}
		return user, err
	}

	a.mu.Lock()
	t1 := a.t1
	a.mu.Unlock()
	info, rerr := a.client.loginByToken(ctx, oldToken, oldUserID, t1)
	if rerr != nil {
		if errors.Is(rerr, ErrNotLoggedIn) {
			_ = a.clearPersisted()
		}
		return User{}, rerr
	}
	if err := a.applySession(info); err != nil {
		return User{}, err
	}
	user, err = a.client.Profile(ctx)
	if err != nil {
		return user, err
	}
	if user.Nickname != "" {
		a.nickname = user.Nickname
	}
	return user, nil
}

// Refresh 用当前 token 刷新会话并落盘。
func (a *Account) Refresh(ctx context.Context) (SessionInfo, error) {
	ctx, cancel := a.callContext(ctx)
	defer cancel()
	token := a.client.Cookie().Token
	userID := a.client.Cookie().UserID
	a.mu.Lock()
	t1 := a.t1
	a.mu.Unlock()
	info, err := a.client.loginByToken(ctx, token, userID, t1)
	if err != nil {
		if errors.Is(err, ErrNotLoggedIn) {
			_ = a.clearPersisted()
		}
		return info, err
	}
	if err := a.applySession(info); err != nil {
		return info, err
	}
	return info, nil
}

// Logout 取消账号上下文的在途请求、清空内存会话并删除会话文件。
// 不调用远端登出端点；清空后账号仍可重新扫码。
func (a *Account) Logout() error {
	a.mu.Lock()
	a.cancel()
	a.ctx, a.cancel = context.WithCancel(context.Background())
	a.t1 = ""
	a.mu.Unlock()
	a.client.clearSession()
	a.nickname = ""
	if a.path == "" {
		return nil
	}
	return config.ClearSession(a.path)
}

func (a *Account) applySession(info SessionInfo) error {
	a.mu.Lock()
	a.t1 = info.T1
	a.mu.Unlock()
	sess, _ := a.Session()
	sess.Token = info.Token
	sess.UserID = info.UserID
	sess.DeviceID = a.client.Device().DFID
	return a.saveSession(sess)
}

func (a *Account) saveSession(sess config.Session) error {
	if a.path == "" {
		return nil
	}
	sess.SavedAt = a.client.cfg.Now()
	if sess.DeviceID == "" {
		sess.DeviceID = a.client.Device().DFID
	}
	if sess.Nickname == "" {
		sess.Nickname = a.nickname
	}
	if err := config.SaveSession(a.path, sess); err != nil {
		return fmt.Errorf("保存登录会话: %w", err)
	}
	return nil
}

func (a *Account) clearPersisted() error {
	a.client.clearSession()
	a.nickname = ""
	if a.path == "" {
		return nil
	}
	return config.ClearSession(a.path)
}

func (a *Account) callContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	a.mu.Lock()
	base := a.ctx
	a.mu.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(base, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}
