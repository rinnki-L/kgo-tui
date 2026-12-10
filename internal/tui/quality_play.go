package tui

import (
	"context"
	"errors"
	"fmt"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
)

// qualityFallbackNotice 记录一次自动降级：目标音质不可用时，本次取链实际
// 用了哪一档。由取链 goroutine 投递，onPlayResult 起播后读取并明确提示。
type qualityFallbackNotice struct {
	hash string
	from kugou.Quality
	to   kugou.Quality
}

// fetchPlaybackSource 取播放地址；Hi-Res 不可用时自动尝试 FLAC、再退 320K，
// 并把降级结果投递到 notices。降级绝不静默：起播后状态栏会说明本次实际档位
// 和下一步。写操作与取链都不自动重试同一请求，这里换的是音质档位。
func fetchPlaybackSource(
	ctx context.Context,
	api kugou.MusicAPI,
	song kugou.Song,
	want kugou.Quality,
	notices chan<- qualityFallbackNotice,
) (kugou.AudioSource, error) {
	src, err := api.SongURL(ctx, song, want)
	if err == nil {
		return src, nil
	}
	if want != kugou.QualityHiRes || !errors.Is(err, kugou.ErrQualityUnavailable) {
		return kugou.AudioSource{}, err
	}
	var last error
	for _, alt := range []kugou.Quality{kugou.QualityFLAC, kugou.Quality320} {
		src, altErr := api.SongURL(ctx, song, alt)
		if altErr == nil {
			if notices != nil {
				select {
				case notices <- qualityFallbackNotice{hash: song.Hash, from: want, to: alt}:
				default:
				}
			}
			return src, nil
		}
		last = altErr
	}
	if last == nil {
		last = err
	}
	return kugou.AudioSource{}, fmt.Errorf("Hi-Res 不可用，FLAC 与 320K 回退也失败：%w", last)
}

// takeQualityFallback 取走指定曲目的降级提示；其他曲目的陈旧提示丢弃。
func (m *Model) takeQualityFallback(hash string) (qualityFallbackNotice, bool) {
	if m.qualityFallback == nil {
		return qualityFallbackNotice{}, false
	}
	for {
		select {
		case n := <-m.qualityFallback:
			if n.hash == hash {
				return n, true
			}
		default:
			return qualityFallbackNotice{}, false
		}
	}
}
