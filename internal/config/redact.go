package config

import (
	"net/url"
	"strings"
)

// RedactURL 用于日志：只保留 scheme、host 与 path，去掉 userinfo、查询串和片段。
// 解析失败时返回占位符，避免把原始字符串（可能含 token）写进日志。
func RedactURL(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "[无效 URL]"
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	u.RawFragment = ""
	return u.String()
}

// RedactCredential 用于日志：凭证只保留前 4 位，其余以省略号代替。
// 长度不超过 4 的凭证完全隐藏。
func RedactCredential(s string) string {
	if s == "" {
		return ""
	}
	// 按字节截取前 4 位；凭证通常为 ASCII，且这里只用于脱敏展示。
	if len(s) <= 4 {
		return "***"
	}
	return s[:4] + "…"
}

// RedactQuery 把查询串整体替换为占位符（如需要保留参数结构时使用）。
func RedactQuery(raw string) string {
	if i := strings.IndexByte(raw, '?'); i >= 0 {
		return raw[:i] + "?…"
	}
	return raw
}
