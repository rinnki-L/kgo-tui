package player

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"strings"
	"time"
)

// mediaInfo 是从文件头探出的播放所需元数据。
type mediaInfo struct {
	kind       string // "mp3" / "flac" / "ogg" / "wav"
	sampleRate int
	channels   int
	duration   time.Duration
	dataStart  int64 // 第一个音频帧的字节偏移（MP3 跳过 ID3）

	// mp3Trim 只在带 Xing/Info + LAME 扩展的 MP3 上非空，表示按编码器
	// 延迟/padding 需要裁剪的源样本范围（见 docs/audio-effects-eval.md §3.3）。
	mp3Trim *mp3Trim
}

// mp3Trim 是 MP3 首尾裁剪量，全部以源采样率下的样本计。
//
// go-mp3（beep 的 reader 是非 Seeker，见 openDecoder 的 readOnly）会把
// Xing/Info 帧当作普通音频帧解码输出，因此 skip 需要把这一整帧静音也算进去。
// 参考实测：sample.mp3 的 78×1152 − 576 − 1080 = 88200，skip = 1152 + 576。
type mp3Trim struct {
	skip   int64 // 解码输出开头需要丢弃的样本数
	length int64 // 裁剪后应输出的样本数
}

// frameHeader 是 MP3 帧头中与定位相关的字段。
type frameHeader struct {
	version    int // 1 / 2 / 25
	bitrate    int // kbps
	sampleRate int
	channels   int
	samples    int // 每帧采样数
	pad        int
}

// probe 读取流头部判断格式、采样率、声道与时长，随后把游标复位到 0。
// 探测只读取头部（ID3 可能较大，会按标签长度跳过），不等待整首下载。
func probe(s *byteStream, hint string) (mediaInfo, error) {
	var head [4]byte
	if _, err := s.Seek(0, io.SeekStart); err != nil {
		return mediaInfo{}, err
	}
	if _, err := io.ReadFull(s, head[:]); err != nil {
		return mediaInfo{}, fmt.Errorf("player: 读取音频头失败: %w", err)
	}
	// hint 来自取链的明文扩展名，也可能是 Content-Type；统一归一化后匹配。
	// 文件头探测始终优先，hint 只作为头部不明显时的兜底。
	hint = strings.ToLower(strings.TrimSpace(hint))
	var (
		info mediaInfo
		err  error
	)
	switch {
	case string(head[:]) == "fLaC":
		info, err = probeFLAC(s)
	case string(head[:3]) == "ID3" || (head[0] == 0xFF && head[1]&0xE0 == 0xE0):
		info, err = probeMP3(s)
	case string(head[:]) == "OggS":
		info, err = probeOgg(s)
	case string(head[:]) == "RIFF":
		info, err = probeWAV(s)
	case hint == "flac" || hint == "audio/flac":
		info, err = probeFLAC(s)
	case hint == "mp3" || hint == "audio/mpeg":
		info, err = probeMP3(s)
	case hint == "ogg" || hint == "oga" || hint == "vorbis" || hint == "audio/ogg" || hint == "audio/vorbis":
		info, err = probeOgg(s)
	case hint == "wav" || hint == "wave" || hint == "x-wav" || hint == "audio/wav" || hint == "audio/x-wav" || hint == "audio/wave" || hint == "audio/vnd.wave":
		info, err = probeWAV(s)
	default:
		return mediaInfo{}, ErrUnsupportedFormat
	}
	if err != nil {
		return mediaInfo{}, err
	}
	if _, err := s.Seek(0, io.SeekStart); err != nil {
		return mediaInfo{}, err
	}
	if info.sampleRate <= 0 || info.channels <= 0 || info.channels > 2 {
		return mediaInfo{}, ErrUnsupportedFormat
	}
	return info, nil
}

// probeFLAC 读取 STREAMINFO 元数据块。时长由总采样数与采样率精确得出。
func probeFLAC(s *byteStream) (mediaInfo, error) {
	if _, err := s.Seek(4, io.SeekStart); err != nil {
		return mediaInfo{}, err
	}
	var hdr [4]byte
	for {
		if _, err := io.ReadFull(s, hdr[:]); err != nil {
			return mediaInfo{}, fmt.Errorf("player: 读取 FLAC 元数据失败: %w", err)
		}
		last := hdr[0]&0x80 != 0
		typ := hdr[0] & 0x7F
		length := int64(hdr[1])<<16 | int64(hdr[2])<<8 | int64(hdr[3])
		if typ == 0 && length >= 34 {
			var si [34]byte
			if _, err := io.ReadFull(s, si[:]); err != nil {
				return mediaInfo{}, fmt.Errorf("player: 读取 STREAMINFO 失败: %w", err)
			}
			packed := binary.BigEndian.Uint64(si[10:18])
			rate := int(packed >> 44)
			channels := int((packed>>41)&0x7) + 1
			total := int64(packed & ((1 << 36) - 1))
			d := time.Duration(0)
			if rate > 0 {
				d = time.Duration(total) * time.Second / time.Duration(rate)
			}
			return mediaInfo{kind: "flac", sampleRate: rate, channels: channels, duration: d}, nil
		}
		if _, err := s.Seek(length, io.SeekCurrent); err != nil {
			return mediaInfo{}, err
		}
		if last {
			return mediaInfo{}, ErrUnsupportedFormat
		}
	}
}

// probeOgg 从首个 Ogg 页里的 Vorbis 标识头读取采样率与声道数。
// 时长不在这里算：那需要扫到流尾取最后一个页面的 granule position，
// 对在线流会等整首下载完；改由 Load 在 openDecoder 后用样本数精确得出。
func probeOgg(s *byteStream) (mediaInfo, error) {
	if _, err := s.Seek(0, io.SeekStart); err != nil {
		return mediaInfo{}, err
	}
	buf := make([]byte, 512)
	n, err := io.ReadFull(s, buf)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return mediaInfo{}, fmt.Errorf("player: 读取 OGG 标识头失败: %w", err)
	}
	buf = buf[:n]
	idx := bytes.Index(buf, []byte("vorbis"))
	// "vorbis" 之后依次是 4 字节版本、1 字节声道、4 字节采样率（小端）。
	if idx < 0 || idx+15 > len(buf) {
		return mediaInfo{}, fmt.Errorf("player: 缺少 Vorbis 标识头: %w", ErrUnsupportedFormat)
	}
	channels := int(buf[idx+10])
	if channels > 2 {
		channels = 2 // beep 的 vorbis 解码器同样把多声道夹到 2
	}
	rate := int(binary.LittleEndian.Uint32(buf[idx+11 : idx+15]))
	return mediaInfo{kind: "ogg", sampleRate: rate, channels: channels}, nil
}

// probeWAV 解析 RIFF/WAVE 的 fmt 与 data 块，得到采样率、声道与精确时长。
func probeWAV(s *byteStream) (mediaInfo, error) {
	if _, err := s.Seek(8, io.SeekStart); err != nil {
		return mediaInfo{}, err
	}
	var wave [4]byte
	if _, err := io.ReadFull(s, wave[:]); err != nil {
		return mediaInfo{}, fmt.Errorf("player: 读取 WAVE 容器头失败: %w", err)
	}
	if string(wave[:]) != "WAVE" {
		return mediaInfo{}, fmt.Errorf("player: 不是 WAVE 容器: %w", ErrUnsupportedFormat)
	}

	var (
		info       mediaInfo
		byteRate   uint32
		blockAlign uint16
		dataSize   uint32
		haveFmt    bool
		haveData   bool
	)
	for !haveFmt || !haveData {
		var id [4]byte
		if _, err := io.ReadFull(s, id[:]); err != nil {
			return mediaInfo{}, fmt.Errorf("player: 读取 WAVE 块头失败: %w", err)
		}
		var size uint32
		if err := binary.Read(s, binary.LittleEndian, &size); err != nil {
			return mediaInfo{}, fmt.Errorf("player: 读取 WAVE 块长度失败: %w", err)
		}
		switch string(id[:]) {
		case "fmt ":
			if size < 16 {
				return mediaInfo{}, fmt.Errorf("player: WAVE fmt 块过短: %w", ErrUnsupportedFormat)
			}
			var body [16]byte
			if _, err := io.ReadFull(s, body[:]); err != nil {
				return mediaInfo{}, fmt.Errorf("player: 读取 WAVE fmt 块失败: %w", err)
			}
			tag := binary.LittleEndian.Uint16(body[0:2])
			if tag != 1 && tag != 0xFFFE { // PCM / WAVEFORMATEXTENSIBLE
				return mediaInfo{}, fmt.Errorf("player: 不支持的 WAVE 编码 %d: %w", tag, ErrUnsupportedFormat)
			}
			info.channels = int(binary.LittleEndian.Uint16(body[2:4]))
			info.sampleRate = int(binary.LittleEndian.Uint32(body[4:8]))
			byteRate = binary.LittleEndian.Uint32(body[8:12])
			blockAlign = binary.LittleEndian.Uint16(body[12:14])
			haveFmt = true
			if size > 16 {
				if _, err := s.Seek(int64(size-16), io.SeekCurrent); err != nil {
					return mediaInfo{}, err
				}
			}
		case "data":
			dataSize = size
			haveData = true
			// 若 fmt 已在前，跳出循环；否则跳过 data 负载继续找 fmt。
			if haveFmt {
				continue
			}
			if _, err := s.Seek(int64(size)+(int64(size)&1), io.SeekCurrent); err != nil {
				return mediaInfo{}, err
			}
		default:
			if _, err := s.Seek(int64(size)+(int64(size)&1), io.SeekCurrent); err != nil {
				return mediaInfo{}, err
			}
		}
	}
	if !haveFmt || !haveData {
		return mediaInfo{}, fmt.Errorf("player: WAVE 缺少 fmt/data 块: %w", ErrUnsupportedFormat)
	}
	perFrame := int64(blockAlign)
	if perFrame <= 0 && byteRate > 0 && info.sampleRate > 0 {
		perFrame = int64(byteRate) / int64(info.sampleRate)
	}
	if perFrame > 0 && info.sampleRate > 0 {
		info.duration = time.Duration(int64(dataSize)/perFrame) * time.Second / time.Duration(info.sampleRate)
	}
	info.kind = "wav"
	return info, nil
}

// id3End 计算 ID3v2 标签结束偏移；没有标签时返回 0。
func id3End(s *byteStream) (int64, error) {
	if _, err := s.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	var h [10]byte
	if _, err := io.ReadFull(s, h[:]); err != nil {
		return 0, nil // 文件太短交给后续探测报错
	}
	if string(h[:3]) != "ID3" {
		return 0, nil
	}
	size := int64(h[6]&0x7F)<<21 | int64(h[7]&0x7F)<<14 | int64(h[8]&0x7F)<<7 | int64(h[9]&0x7F)
	end := 10 + size
	if h[5]&0x10 != 0 { // footer
		end += 10
	}
	return end, nil
}

// probeMP3 跳到 ID3 之后找第一帧，尽量从 Xing/Info 或 CBR 比特率得到时长。
func probeMP3(s *byteStream) (mediaInfo, error) {
	start, err := id3End(s)
	if err != nil {
		return mediaInfo{}, err
	}
	if _, err := s.Seek(start, io.SeekStart); err != nil {
		return mediaInfo{}, err
	}
	off, fh, err := scanMP3(s)
	if err != nil {
		return mediaInfo{}, err
	}
	info := mediaInfo{
		kind:       "mp3",
		sampleRate: fh.sampleRate,
		channels:   fh.channels,
	}
	if xing, ok := readMP3Xing(s, off, fh); ok && fh.sampleRate > 0 && xing.hasFrames {
		total := int64(xing.frames) * int64(fh.samples)
		// 只认带 LAME 扩展、delay/padding 可解析且总长仍为正的标签。
		// 没有 LAME 扩展（或解析结果不合理）时保持旧行为：时长取帧数，
		// 不做首尾裁剪，避免把普通 Xing 文件的音频误裁掉。
		if xing.hasLAME {
			if length := total - int64(xing.delay) - int64(xing.padding); total > 0 && length > 0 {
				info.mp3Trim = &mp3Trim{
					skip:   int64(fh.samples) + int64(xing.delay),
					length: length,
				}
				info.duration = samplesDuration(length, fh.sampleRate)
			}
		}
		if info.mp3Trim == nil {
			info.duration = samplesDuration(total, fh.sampleRate)
		}
	}
	if info.duration <= 0 && fh.bitrate > 0 {
		size, _ := s.downloaded()
		if size > off {
			bits := (size - off) * 8
			info.duration = time.Duration(bits/1000) * time.Second / time.Duration(fh.bitrate)
		}
	}
	info.dataStart = off
	return info, nil
}

// samplesDuration 把源样本数换算成时长（截断到纳秒）。
func samplesDuration(samples int64, rate int) time.Duration {
	if samples <= 0 || rate <= 0 {
		return 0
	}
	return time.Duration(samples) * time.Second / time.Duration(rate)
}

// scanMP3 从当前游标向后寻找第一个合法帧头，并把游标留在帧首。
// 按块读取，避免对每个字节都 Seek；最大扫描 256KiB。
func scanMP3(s *byteStream) (int64, frameHeader, error) {
	start, err := s.Seek(0, io.SeekCurrent)
	if err != nil {
		return 0, frameHeader{}, err
	}
	chunk := make([]byte, 4096)
	tail := make([]byte, 0, 3)
	base := start
	for scanned := int64(0); scanned < 256<<10; {
		n, rerr := s.Read(chunk)
		if n > 0 {
			// 保留上一块末尾 3 字节，拼上新数据后按绝对偏移搜索。
			tailLen := len(tail)
			joined := make([]byte, 0, tailLen+n)
			joined = append(joined, tail...)
			joined = append(joined, chunk[:n]...)
			for i := 0; i+4 <= len(joined); i++ {
				if joined[i] != 0xFF || joined[i+1]&0xE0 != 0xE0 {
					continue
				}
				if fh, ok := parseMP3Header(joined[i : i+4]); ok {
					abs := base - int64(tailLen) + int64(i)
					if _, err := s.Seek(abs, io.SeekStart); err != nil {
						return 0, frameHeader{}, err
					}
					return abs, fh, nil
				}
			}
			base += int64(n)
			scanned += int64(n)
			if len(joined) >= 3 {
				tail = append(tail[:0], joined[len(joined)-3:]...)
			} else {
				tail = append(tail[:0], joined...)
			}
		}
		if rerr != nil {
			if rerr == io.EOF || rerr == io.ErrUnexpectedEOF {
				break
			}
			return 0, frameHeader{}, rerr
		}
	}
	return 0, frameHeader{}, fmt.Errorf("player: 找不到 MP3 帧: %w", ErrUnsupportedFormat)
}

var mp3BitrateV1 = [16]int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 0}
var mp3BitrateV2 = [16]int{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160, 0}

var mp3RatesV1 = [3]int{44100, 48000, 32000}
var mp3RatesV2 = [3]int{22050, 24000, 16000}
var mp3RatesV25 = [3]int{11025, 12000, 8000}

// parseMP3Header 解析 4 字节 MPEG Layer III 帧头。
func parseMP3Header(b []byte) (frameHeader, bool) {
	if len(b) < 4 || b[0] != 0xFF || b[1]&0xE0 != 0xE0 {
		return frameHeader{}, false
	}
	verBits := (b[1] >> 3) & 0x3
	layer := (b[1] >> 1) & 0x3
	brIdx := (b[2] >> 4) & 0xF
	srIdx := (b[2] >> 2) & 0x3
	pad := int((b[2] >> 1) & 0x1)
	mode := (b[3] >> 6) & 0x3
	if layer != 1 || brIdx == 0 || brIdx == 15 || srIdx == 3 || verBits == 1 {
		return frameHeader{}, false
	}
	var version int
	var bitrates *[16]int
	var rates *[3]int
	var samples int
	switch verBits {
	case 3:
		version, bitrates, rates, samples = 1, &mp3BitrateV1, &mp3RatesV1, 1152
	case 2:
		version, bitrates, rates, samples = 2, &mp3BitrateV2, &mp3RatesV2, 576
	case 0:
		version, bitrates, rates, samples = 25, &mp3BitrateV2, &mp3RatesV25, 576
	}
	channels := 2
	if mode == 3 {
		channels = 1
	}
	br := bitrates[brIdx]
	if br == 0 {
		return frameHeader{}, false
	}
	return frameHeader{
		version:    version,
		bitrate:    br,
		sampleRate: rates[srIdx],
		channels:   channels,
		samples:    samples,
		pad:        pad,
	}, true
}

// mp3XingTag 是 Xing/Info 头里与时长和裁剪相关的字段。
type mp3XingTag struct {
	frames    int
	hasFrames bool
	hasLAME   bool
	delay     int // LAME 编码器延迟（源样本）
	padding   int // LAME 尾部 padding（源样本）
}

// readMP3Xing 解析帧首部的 Xing/Info 计数与紧随其后的 LAME 扩展。
// 字段顺序见 Xing 头规范：flags 后按位依次是 frames、bytes、TOC、quality，
// 再之后才是 9 字节编码器串开头的 LAME 标签；delay/padding 位于 LAME 标签
// 偏移 21..23（12-bit + 12-bit 大端打包）。
func readMP3Xing(s *byteStream, frameOff int64, fh frameHeader) (mp3XingTag, bool) {
	sideInfo := 32
	if fh.channels == 1 {
		sideInfo = 17
	}
	if fh.version != 1 {
		sideInfo = 17
		if fh.channels == 1 {
			sideInfo = 9
		}
	}
	tagOff := frameOff + 4 + int64(sideInfo)
	if _, err := s.Seek(tagOff, io.SeekStart); err != nil {
		return mp3XingTag{}, false
	}
	var tag [8]byte
	if _, err := io.ReadFull(s, tag[:]); err != nil {
		return mp3XingTag{}, false
	}
	if string(tag[:4]) != "Xing" && string(tag[:4]) != "Info" {
		return mp3XingTag{}, false
	}
	flags := binary.BigEndian.Uint32(tag[4:])
	var out mp3XingTag
	p := tagOff + 8
	var b [4]byte
	if flags&0x1 != 0 {
		if _, err := io.ReadFull(s, b[:]); err != nil {
			return mp3XingTag{}, false
		}
		out.frames = int(binary.BigEndian.Uint32(b[:]))
		out.hasFrames = true
		p += 4
	}
	if flags&0x2 != 0 {
		p += 4
	}
	if flags&0x4 != 0 {
		p += 100
	}
	if flags&0x8 != 0 {
		p += 4
	}

	// LAME 扩展：9 字节编码器串、若干固定字段，delay/padding 在 [21..23]。
	if _, err := s.Seek(p, io.SeekStart); err != nil {
		return out, true
	}
	var lame [24]byte
	if _, err := io.ReadFull(s, lame[:]); err != nil {
		return out, true
	}
	if !plausibleLAMEEncoder(lame[:9]) {
		return out, true
	}
	delay := int(lame[21])<<4 | int(lame[22])>>4
	padding := int(lame[22]&0x0F)<<8 | int(lame[23])
	// 合理的 LAME 延迟/padding 都远小于几个 MP3 帧；超出范围视为无扩展。
	if delay+padding > 0 && delay+padding < 4*2880 {
		out.hasLAME = true
		out.delay = delay
		out.padding = padding
	}
	return out, true
}

// plausibleLAMEEncoder 判断 9 字节编码器串是否像 LAME 标签：全部可打印且含字母。
func plausibleLAMEEncoder(b []byte) bool {
	letters := false
	for _, c := range b {
		if c < 0x20 || c > 0x7E {
			return false
		}
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') {
			letters = true
		}
	}
	return letters
}
