package kugou

import "errors"

// 哨兵错误供协议实现与 TUI 共同分类。实现侧用 fmt.Errorf("...: %w", ErrX) 包装，
// 调用侧用 errors.Is 判断，不要把错误降级成字符串。
var (
	ErrNotLoggedIn = errors.New("kugou: 未登录")
	ErrNoCopyright = errors.New("kugou: 无版权")
	ErrVIPOnly     = errors.New("kugou: 需要 VIP")
	ErrURLExpired  = errors.New("kugou: 播放地址已过期")
	ErrNetwork     = errors.New("kugou: 网络失败")
)
