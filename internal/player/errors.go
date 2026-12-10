package player

import (
	"errors"
)

// 播放层错误。上层用 errors.Is 判断并展示中文文案。
var (
	ErrClosed            = errors.New("player: 已关闭")
	ErrNoSource          = errors.New("player: 没有音频地址")
	ErrUnsupportedFormat = errors.New("player: 不支持的音频格式")
	ErrNoSink            = errors.New("player: 没有输出设备")
)
