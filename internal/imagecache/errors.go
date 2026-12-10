// Package imagecache 负责封面图的异步下载、解码、缩放与内存 LRU 缓存。
//
// 它只依赖标准库、golang.org/x/image（解码 WebP、缩放）与 internal/theme
// （复用已有的主色提取）。包内不接触 Bubble Tea，调用方在 tea.Cmd 里调用
// Get，把 image.Image 作为 Msg 回传给 Update。
package imagecache

import "errors"

// 错误分类。调用方用 errors.Is 判断类别，文案本身已包含可读的中文说明。
var (
	// ErrInvalidRequest 表示 URL 为空/协议不支持，或目标尺寸非法。
	ErrInvalidRequest = errors.New("封面请求无效")
	// ErrFetch 表示网络层失败（连接、超时、读取中断）。
	ErrFetch = errors.New("封面下载失败")
	// ErrHTTPStatus 表示服务器返回非 2xx。
	ErrHTTPStatus = errors.New("封面请求被拒绝")
	// ErrNotImage 表示响应不是图片（Content-Type 或内容嗅探判定）。
	ErrNotImage = errors.New("封面响应不是图片")
	// ErrTooLarge 表示图片字节数超过 MaxDownloadBytes。
	ErrTooLarge = errors.New("封面文件过大")
	// ErrDecode 表示图片解码失败（数据损坏或格式不支持）。
	ErrDecode = errors.New("封面解码失败")
)
