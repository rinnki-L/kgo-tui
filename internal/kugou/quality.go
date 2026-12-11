package kugou

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// ErrQualityUnavailable 表示服务端没有返回请求的音质：该曲目没有该档资源，
// 或当前账号无权访问。SongURL 不会静默降级，调用方拿这个错误自行决定
// 是否换档重取（例如提示用户并回落到 FLAC/320）。
var ErrQualityUnavailable = errors.New("kugou: 该音质不可用")

// losslessFormats 是能确认“无损容器”的扩展名。mflac 是加密 FLAC，
// 音质本身无损，但当前播放层不能解码（见 client_privurl.go 的结论）。
var losslessFormats = map[string]bool{
	"flac":  true,
	"ape":   true,
	"wav":   true,
	"mflac": true,
}

// 概念版取链实际会出现的音频容器（据 docs/kugou-api.md、实网 fixture 与上游
// module/song_url*.js）：
//
//	mp3     128 / 320 档，/v5/url 与 /v6/priv_url 的明文主路径；
//	flac    flac（普通无损）与 high（24bit Hi-Res）档，同样有明文地址；
//	mflac   high 档的加密无损，只出现在 /v6/priv_url 的 en_tracker_url；
//	mgg     128/320 档的加密 OGG，同上；
//	mkv     multitrack（人声/伴奏分离），多音轨，需选轨才能播；
//	ogg     need_ogg=1 的 auth 取链（phase 2），v1 不请求；
//	dsf/dff super（DSD），资源极少。
//
// 播放层现状（internal/player）：beep 只接了 mp3 与 flac；beep 自带的
// wav、vorbis(ogg) 解码器已在依赖里但未接线。结论：
//   - 必须支持：mp3、flac（明文链路的全部内容）；
//   - 值得接：wav（极少）、ogg/vorbis（phase 2 的 auth 链路）；
//   - 不值得接：mgg/mflac（需要私钥解密，见 ErrEncryptedAudio）、
//     mkv（多音轨语义未定义）、dsf/dff（资源罕见且 beep 无解码器）；
//   - mp4/m4a 只在歌单元数据里出现，取链不会返回。
//
// 这些判断只写在协议层注释里，播放层的取舍由 player 代理决定。

func isLosslessFormat(format string) bool {
	return losslessFormats[strings.ToLower(strings.TrimSpace(format))]
}

// normalizeBitRate 把服务端码率统一到 bps。`/v5/url` 返回 128000，
// `/v6/priv_url` 的 info.bitrate 返回 128；小于 10000 的值按 kbps 处理。
func normalizeBitRate(raw int64) int64 {
	if raw > 0 && raw < 10_000 {
		return raw * 1000
	}
	return raw
}

// 320 档的最低可接受码率（bps）。服务端 320 档实测返回 320000，但 VBR 320
// 的平均码率会低到约 245kbps；下一档是 192k，因此用 200k 作为“明显降级”的
// 分界，避免把正常的 VBR 320 判成降级。
const quality320MinBitRate = 200_000

// verifySongURLQuality 检查响应内容是否真的达到请求的档位。
//
// 背景：`/v5/url` 的 `quality` 只是“期望值”，服务端在没有对应资源或账号无权限时
// 可能直接返回低档文件（常见是 128k mp3），而 status 仍是 1。v1 的做法是
// “降级并告知”，phase 2 改为在协议层拒绝：返回 ErrQualityUnavailable，
// 由上层决定提示或换档，避免把 128k 当 FLAC 播放。
//
// 判定能力有边界，这里只做能证伪的检查：
//   - 320 档：响应带 bitRate 且明显低于 320k，说明被降成了 128k/192k；
//   - FLAC / Hi-Res：容器不是无损（mp3/ogg/mgg 等），说明被降成了有损。
//
// 不按码率判定 Hi-Res：FLAC 码率随内容波动极大（实网同一首歌 16bit 稀疏钢琴
// 378kbps、24bit 版本 988kbps，密集编曲的 16bit 也能超过 900kbps），码率阈值
// 会同时误杀与漏判。16bit 与 24bit 都是 flac 容器，协议层无法从
// /v5/url 的字段区分；需要精确判定只能读 FLAC STREAMINFO（播放层职责）。
// 这条限制是“待验证”项，见 docs/kugou-api.md §11。
//
// 字段缺失时无法证明降级，按通过处理（不猜）。
func verifySongURLQuality(q Quality, format string, bitRate int64) error {
	bitRate = normalizeBitRate(bitRate)
	lossless := isLosslessFormat(format)

	switch q {
	case QualityHiRes:
		if format != "" && !lossless {
			return fmt.Errorf("该歌曲没有 Hi-Res 音质（服务端返回 %s），已拒绝降级: %w", format, ErrQualityUnavailable)
		}
	case QualityFLAC:
		if format != "" && !lossless {
			return fmt.Errorf("该歌曲没有 FLAC 音质（服务端返回 %s），已拒绝降级: %w", format, ErrQualityUnavailable)
		}
	case Quality320:
		if bitRate > 0 && bitRate < quality320MinBitRate {
			return fmt.Errorf("该歌曲没有 320k 音质（服务端返回 %d kbps），已拒绝降级: %w", bitRate/1000, ErrQualityUnavailable)
		}
	}
	return nil
}

// qualityName 把档位转成面向用户可读的名字，用于取链降级时的错误与提示。
func qualityName(q Quality) string {
	switch q {
	case Quality128:
		return "128K"
	case Quality320:
		return "320K"
	case QualityFLAC:
		return "FLAC"
	case QualityHiRes:
		return "Hi-Res"
	default:
		return fmt.Sprintf("未知档位(%d)", int(q))
	}
}

// qualityChain 返回从所选档 want 起、向下到 128K 的候选档位（高→低）。
// 取链时按这个顺序逐档尝试，取到该歌曲实际可用的最高档。
//
//	Hi-Res → FLAC → 320 → 128
//	FLAC   → 320 → 128
//	320    → 128
//	128    → 128
//
// 档位顺序以 models.go 的 Quality 常量定义为准（128 < 320 < FLAC < HiRes）。
func qualityChain(want Quality) []Quality {
	switch want {
	case QualityHiRes:
		return []Quality{QualityHiRes, QualityFLAC, Quality320, Quality128}
	case QualityFLAC:
		return []Quality{QualityFLAC, Quality320, Quality128}
	case Quality320:
		return []Quality{Quality320, Quality128}
	case Quality128:
		return []Quality{Quality128}
	default:
		return nil
	}
}

// SongURLer 只暴露取链所需的最小能力，便于降级逻辑独立测试与复用。
// *Client 与上层 MusicAPI 都满足该接口。
type SongURLer interface {
	SongURL(ctx context.Context, song Song, q Quality) (AudioSource, error)
}

// SongURLBestAvailable 从所选档 want 起，按 qualityChain 向下逐档取链，
// 返回该歌曲实际可用的最高档（actual）与对应地址。
//
//   - 选中档可用：直接返回，actual == want，不算降级。
//   - 选中档不可用（ErrQualityUnavailable）：继续向下尝试，直到某档可用。
//   - 遇到其它错误（网络、未登录、无版权、加密等）：立即返回，不换档掩盖。
//   - 各档全部不可用：返回错误，带可读原因，并 %w 包装最后一个
//     ErrQualityUnavailable，供上层用 errors.Is 识别。
//
// 只向“更低”档回退，绝不会把某个低档当作高一级播放：SongURL 自身已对内容
// 是否达到请求档位做了证伪，本函数只在确认不可用后换档。
func SongURLBestAvailable(ctx context.Context, api SongURLer, song Song, want Quality) (AudioSource, Quality, error) {
	chain := qualityChain(want)
	if len(chain) == 0 {
		return AudioSource{}, want, fmt.Errorf("不支持的音质档位 %d", want)
	}
	var last error
	for _, q := range chain {
		src, err := api.SongURL(ctx, song, q)
		if err == nil {
			return src, q, nil
		}
		if !errors.Is(err, ErrQualityUnavailable) {
			return AudioSource{}, want, err
		}
		last = err
	}
	return AudioSource{}, want, fmt.Errorf("该歌曲在 %s 及以下各档均无可用音质: %w", qualityName(want), last)
}
