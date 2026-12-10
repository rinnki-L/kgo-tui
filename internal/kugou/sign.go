package kugou

import (
	"crypto/md5" //nolint:gosec // 酷狗协议固定使用 MD5 做签名，非安全用途
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

// SignType 选择签名算法，对应上游 request.js 的 encryptType。
type SignType int

const (
	// SignNone 不生成 signature，仅用于明确跳过签名的请求。
	SignNone SignType = iota
	// SignAndroid 是网关端点默认签名（lite 盐由 Config.SignSalt 注入）。
	SignAndroid
	// SignWeb 用于二维码 / H5 登录，参数串整体排序。
	SignWeb
	// SignRegister 只对参数值排序，固定盐默认 "1014"。
	SignRegister
)

// MD5Hex 返回小写 32 位 MD5 hex，供签名与设备标识复用。
func MD5Hex(data []byte) string {
	sum := md5.Sum(data) //nolint:gosec // 协议要求
	return hex.EncodeToString(sum[:])
}

// MD5String 返回字符串的小写 MD5 hex。
func MD5String(s string) string {
	return MD5Hex([]byte(s))
}

// SignAndroid 实现上游 signatureAndroidParams：
// key 升序，拼 key=value（对象值 JSON.stringify），无分隔符，
// 再拼请求体原样字节，前后夹盐，取 MD5 小写 hex。
func SignatureAndroid(params Params, body []byte, salt string) string {
	keys := params.SortedKeys()
	var b strings.Builder
	for _, key := range keys {
		value, _ := params.Get(key)
		b.WriteString(key)
		b.WriteByte('=')
		b.WriteString(valueString(value))
	}
	return signWithSalt(b.String(), body, salt)
}

// SignWeb 实现上游 signatureWebParams：
// 先拼 key=value，再对整串排序，无分隔符，拼 body 后夹盐取 MD5。
func SignatureWeb(params Params, body []byte, salt string) string {
	pairs := make([]string, 0, len(params))
	for _, kv := range params {
		pairs = append(pairs, kv.Key+"="+valueString(kv.Value))
	}
	sort.Strings(pairs)
	return signWithSalt(strings.Join(pairs, ""), body, salt)
}

// SignRegister 实现上游 signatureRegisterParams：
// 只取参数值，升序排序后无分隔符拼接，前后夹盐（默认 "1014"）取 MD5。
func SignatureRegister(params Params, salt string) string {
	values := make([]string, 0, len(params))
	for _, kv := range params {
		values = append(values, valueString(kv.Value))
	}
	sort.Strings(values)
	return MD5String(salt + strings.Join(values, "") + salt)
}

// SignKey 生成 encryptKey=true 时的 key 参数：
// MD5(hash + salt + appid + mid + userid)，userid 为空时按 0。
func SignKey(hash, salt, appid, mid, userid string) string {
	if userid == "" {
		userid = "0"
	}
	return MD5String(hash + salt + appid + mid + userid)
}

// SignParamsKey 生成部分端点需要的 sign 参数：
// MD5(appid + salt + clientver + data)。
func SignParamsKey(appid, salt, clientver, data string) string {
	return MD5String(appid + salt + clientver + data)
}

func signWithSalt(paramsString string, body []byte, salt string) string {
	h := md5.New() //nolint:gosec // 协议要求
	_, _ = h.Write([]byte(salt))
	_, _ = h.Write([]byte(paramsString))
	_, _ = h.Write(body)
	_, _ = h.Write([]byte(salt))
	return hex.EncodeToString(h.Sum(nil))
}

// MissingSaltError 表示某类签名缺少盐值配置。
func MissingSaltError(kind string) error {
	return fmt.Errorf("kugou: %s 签名缺少盐值配置", kind)
}
