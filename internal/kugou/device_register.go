package kugou

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// LiteRegisterPublicKey 是概念版客户端内置的 RSA 公钥（1024 位，公开材料）。
// register_dev 的 p 字段必须使用概念版公钥，不能回退到标准版。
const LiteRegisterPublicKey = `-----BEGIN PUBLIC KEY-----
MIGfMA0GCSqGSIb3DQEBAQUAA4GNADCBiQKBgQDECi0Np2UR87scwrvTr72L6oO01rBbbBPriSDFPxr3
Z5syug0O24QyQO8bg27+0+4kBzTBTBOZ/WWU0WryL1JSXRTXLgFVxtzIY41Pe7lPOgsfTCn5kZcvKhYK
JesKnnJDNr5/abvTGf+rHG3YRwsCHcQ08/q6ifSioBszvb3QiwIDAQAB
-----END PUBLIC KEY-----`

// RegisterDevice 调用 register_dev 换取 dfid，成功后更新内存设备并持久化。
// 取播放地址前必须先有 dfid；注册属于写操作，不自动重试（Do 对 POST 默认不重试）。
func (c *Client) RegisterDevice(ctx context.Context) (string, error) {
	d := c.Device()
	if err := d.Ensure(c.cfg.Rand); err != nil {
		return "", err
	}
	if err := d.Validate(); err != nil {
		return "", err
	}

	aesKey, err := RandomString(c.cfg.Rand, 6)
	if err != nil {
		return "", err
	}
	aesKey = strings.ToLower(aesKey)
	ciphertext, err := playlistAESEncrypt(buildRegisterPayload(d), aesKey)
	if err != nil {
		return "", err
	}

	uid := c.Cookie().UserID
	if uid == "" {
		uid = "0"
	}
	portrait, err := rsaPortrait(aesKey, uid, c.Cookie().Token, c.cfg.RegisterPublicKey, c.cfg.Rand)
	if err != nil {
		return "", err
	}

	regBase := c.cfg.RegisterBaseURL
	if regBase == "" {
		regBase = DefaultRegisterBaseURL
	}
	req := &Request{
		Method: http.MethodPost,
		URL:    strings.TrimRight(regBase, "/") + "/risk/v3/r_register_dev",
		Params: Params{
			{Key: "part", Value: 1},
			{Key: "platid", Value: 1},
			{Key: "p", Value: portrait},
		},
		Body: ciphertext,
		Sign: SignAndroid,
	}

	resp, err := c.Do(ctx, req)
	if err != nil {
		return "", err
	}
	plain, err := playlistAESDecrypt(resp.Body, aesKey)
	if err != nil {
		return "", fmt.Errorf("解密 register_dev 响应: %w", err)
	}
	env, err := ParseEnvelope(plain)
	if err != nil {
		return "", fmt.Errorf("解析 register_dev 响应: %w", err)
	}
	if !env.OK() {
		return "", env.Err()
	}
	var data struct {
		DFID string `json:"dfid"`
	}
	if err := env.DecodeData(&data); err != nil {
		return "", fmt.Errorf("读取 register_dev 返回的 dfid: %w", err)
	}
	if data.DFID == "" {
		return "", errors.New("register_dev 未返回 dfid")
	}

	d.DFID = data.DFID
	d.RegisteredAt = c.cfg.Now().Unix()
	c.SetDevice(d)
	if c.cfg.DeviceStore != nil {
		if err := c.cfg.DeviceStore.Save(d); err != nil {
			return data.DFID, fmt.Errorf("保存设备 dfid: %w", err)
		}
	}
	return data.DFID, nil
}

// HasDFID 判断是否已经完成设备注册（取链前的必要条件）。
func (c *Client) HasDFID() bool {
	return strings.TrimSpace(c.Device().DFID) != ""
}

func buildRegisterPayload(d Device) Object {
	guid := d.FingerprintGUID()
	empty := func(v string) string { return v }
	return Object{
		{Key: "availableRamSize", Value: int64(4983533568)},
		{Key: "availableRomSize", Value: int64(48114719)},
		{Key: "availableSDSize", Value: int64(48114717)},
		{Key: "basebandVer", Value: empty("")},
		{Key: "batteryLevel", Value: 100},
		{Key: "batteryStatus", Value: 3},
		{Key: "brand", Value: "Redmi"},
		{Key: "buildSerial", Value: "unknown"},
		{Key: "device", Value: "marble"},
		{Key: "imei", Value: guid},
		{Key: "imsi", Value: empty("")},
		{Key: "manufacturer", Value: "Xiaomi"},
		{Key: "uuid", Value: guid},
		{Key: "accelerometer", Value: false},
		{Key: "accelerometerValue", Value: empty("")},
		{Key: "gravity", Value: false},
		{Key: "gravityValue", Value: empty("")},
		{Key: "gyroscope", Value: false},
		{Key: "gyroscopeValue", Value: empty("")},
		{Key: "light", Value: false},
		{Key: "lightValue", Value: empty("")},
		{Key: "magnetic", Value: false},
		{Key: "magneticValue", Value: empty("")},
		{Key: "orientation", Value: false},
		{Key: "orientationValue", Value: empty("")},
		{Key: "pressure", Value: false},
		{Key: "pressureValue", Value: empty("")},
		{Key: "step_counter", Value: false},
		{Key: "step_counterValue", Value: empty("")},
		{Key: "temperature", Value: false},
		{Key: "temperatureValue", Value: empty("")},
	}
}

// playlistAESEncrypt 生成上游 playlistAesEncrypt 的密文与随机 key 语义：
// key 为 6 字符，AES key/IV 取 MD5(key) 的前/后 16 个 hex 字符，CBC + PKCS7，输出 base64。
func playlistAESEncrypt(data Object, key string) ([]byte, error) {
	plain, err := marshalJSONValue(data)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(aesKeyBytes(key)[:16])
	if err != nil {
		return nil, err
	}
	iv := aesKeyBytes(key)[16:32]
	padded := pkcs7Pad(plain, aes.BlockSize)
	out := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(out, padded)
	return []byte(base64.StdEncoding.EncodeToString(out)), nil
}

// playlistAESDecrypt 解密 register_dev 响应（原始 AES-CBC 密文字节）。
func playlistAESDecrypt(data []byte, key string) ([]byte, error) {
	ciphertext := data
	if len(ciphertext) == 0 || len(ciphertext)%aes.BlockSize != 0 {
		return nil, errors.New("密文长度不是 AES 块大小的整数倍")
	}
	block, err := aes.NewCipher(aesKeyBytes(key)[:16])
	if err != nil {
		return nil, err
	}
	iv := aesKeyBytes(key)[16:32]
	out := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(out, ciphertext)
	return pkcs7Unpad(out, aes.BlockSize)
}

// aesKeyBytes 返回 MD5(key) 的 32 个 hex ASCII 字符。
func aesKeyBytes(key string) []byte {
	return []byte(MD5String(key))
}

func pkcs7Pad(data []byte, blockSize int) []byte {
	padding := blockSize - len(data)%blockSize
	out := make([]byte, len(data)+padding)
	copy(out, data)
	for i := len(data); i < len(out); i++ {
		out[i] = byte(padding)
	}
	return out
}

func pkcs7Unpad(data []byte, blockSize int) ([]byte, error) {
	if len(data) == 0 || len(data)%blockSize != 0 {
		return nil, errors.New("无效的 PKCS7 数据")
	}
	pad := int(data[len(data)-1])
	if pad == 0 || pad > blockSize || pad > len(data) {
		return nil, errors.New("无效的 PKCS7 填充")
	}
	for _, b := range data[len(data)-pad:] {
		if int(b) != pad {
			return nil, errors.New("无效的 PKCS7 填充")
		}
	}
	return data[:len(data)-pad], nil
}

func rsaPortrait(aesKey, uid, token, publicKeyPEM string, r io.Reader) (string, error) {
	if publicKeyPEM == "" {
		publicKeyPEM = LiteRegisterPublicKey
	}
	pub, err := parseRSAPublicKey(publicKeyPEM)
	if err != nil {
		return "", err
	}
	plain, err := marshalJSONValue(Object{
		{Key: "aes", Value: aesKey},
		{Key: "uid", Value: numericOrString(uid)},
		{Key: "token", Value: token},
	})
	if err != nil {
		return "", err
	}
	encrypted, err := rsa.EncryptPKCS1v15(r, pub, plain)
	if err != nil {
		return "", fmt.Errorf("RSA 加密 register_dev 会话串: %w", err)
	}
	return hex.EncodeToString(encrypted), nil
}

// numericOrString 让 userid 以数字进 JSON（上游 uid 为 number）。
func numericOrString(v string) any {
	if n, err := strconv.ParseInt(v, 10, 64); err == nil {
		return n
	}
	return v
}

func parseRSAPublicKey(pemText string) (*rsa.PublicKey, error) {
	block, _ := pem.Decode([]byte(pemText))
	if block == nil {
		return nil, errors.New("RSA 公钥 PEM 无效")
	}
	if key, err := x509.ParsePKIXPublicKey(block.Bytes); err == nil {
		if rsaKey, ok := key.(*rsa.PublicKey); ok {
			return rsaKey, nil
		}
		return nil, errors.New("RSA 公钥类型不正确")
	}
	if key, err := x509.ParsePKCS1PublicKey(block.Bytes); err == nil {
		return key, nil
	}
	return nil, errors.New("无法解析 RSA 公钥")
}
