package tui

import (
	"context"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
)

// qualityFallbackNotice 记录一次自动降级：目标音质不可用时，本次取链实际
// 用了哪一档。由取链 goroutine 投递，onPlayResult 起播后读取并明确提示。
type qualityFallbackNotice struct {
	hash string
	from kugou.Quality
	to   kugou.Quality
}

// fetchPlaybackSource 取播放地址。从所选档 want 起按 Hi-Res → FLAC → 320 → 128
// 逐档向下（由 kugou.SongURLBestAvailable 决定顺序），取该歌曲实际可用的最高档。
// 选中档可用时不产生降级提示；发生降级时把 from/to 投递到 notices，起播后由
// onPlayResult 明确告知本次实际档位。降级绝不静默。
//
// 写操作与取链都不自动重试同一请求，这里换的是音质档位；非“该档不可用”的错误
// （网络、未登录、无版权等）直接返回，不靠换档掩盖。
func fetchPlaybackSource(
	ctx context.Context,
	api kugou.MusicAPI,
	song kugou.Song,
	want kugou.Quality,
	notices chan<- qualityFallbackNotice,
) (kugou.AudioSource, error) {
	src, actual, err := kugou.SongURLBestAvailable(ctx, api, song, want)
	if err != nil {
		return kugou.AudioSource{}, err
	}
	if actual != want && notices != nil {
		select {
		case notices <- qualityFallbackNotice{hash: song.Hash, from: want, to: actual}:
		default:
		}
	}
	return src, nil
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
