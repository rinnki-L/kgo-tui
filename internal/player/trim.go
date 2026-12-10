package player

import "github.com/gopxl/beep/v2"

// applyTrim 在解码器与重采样器之间插入 MP3 首尾裁剪流。
//
// 裁剪必须发生在重采样之前：delay/padding 是源采样域的量，先重采样再按
// 输出样本裁会引入换算误差（docs/audio-effects-eval.md §3.3）。没有可信的
// LAME 标签时原样返回解码器，保持旧行为，绝不假设“首帧一定可裁”。
func applyTrim(info mediaInfo, decoder beep.StreamSeekCloser) beep.StreamSeekCloser {
	if info.mp3Trim == nil || info.mp3Trim.length <= 0 {
		return decoder
	}
	return &trimmedStream{
		inner:      decoder,
		skip:       info.mp3Trim.skip,
		initSkip:   info.mp3Trim.skip,
		remaining:  info.mp3Trim.length,
		length:     info.mp3Trim.length,
		haveLength: true,
	}
}

// trimmedStream 丢弃开头的 Xing/Info 静音帧与编码器 delay，并在音乐长度处
// 结束，从而把总输出样本数约束为 LAME 标签给出的真实音乐长度。
//
// 它不分配内存：跳过阶段复用调用方传入的 samples 缓冲，稳态只做计数与切片。
type trimmedStream struct {
	inner      beep.StreamSeekCloser
	skip       int64 // 仍需丢弃的开头样本数
	initSkip   int64 // 定位/Position 需要还原的初始偏移
	remaining  int64 // 还能输出的样本数
	length     int64 // 裁剪后的总样本数
	haveLength bool
}

func (t *trimmedStream) Stream(samples [][2]float64) (int, bool) {
	// 尽量填满调用方缓冲：重采样器把“一次返回不足缓冲”当作流结束，
	// 因此跳过开头时不能返回短块，必须在内部把剩余槽位继续读满。
	n := 0
	for n < len(samples) {
		m, ok := t.inner.Stream(samples[n:])
		if m <= 0 {
			if !ok {
				return t.limit(n, false)
			}
			continue
		}
		if t.skip > 0 {
			if int64(m) <= t.skip {
				t.skip -= int64(m)
				if !ok && t.skip > 0 {
					return t.limit(n, false)
				}
				continue
			}
			drop := int(t.skip)
			t.skip = 0
			copy(samples[n:], samples[n+drop:n+m])
			m -= drop
		}
		n += m
		if !ok {
			return t.limit(n, false)
		}
		if t.haveLength && int64(n) >= t.remaining {
			return t.limit(n, true)
		}
	}
	return t.limit(n, true)
}

// limit 按剩余音乐长度截断本次输出；到达末尾时把 ok 置为 false。
func (t *trimmedStream) limit(n int, ok bool) (int, bool) {
	if t.haveLength {
		if int64(n) >= t.remaining {
			n = int(t.remaining)
			ok = false
		}
		t.remaining -= int64(n)
		if t.remaining <= 0 {
			ok = false
		}
	}
	return n, ok
}

func (t *trimmedStream) Err() error { return t.inner.Err() }

func (t *trimmedStream) Len() int {
	if t.haveLength {
		return int(t.length)
	}
	return t.inner.Len()
}

// Position 返回裁剪域中的当前位置（不含已丢弃的 Xing 帧与 delay）。
func (t *trimmedStream) Position() int {
	pos := int64(t.inner.Position()) - t.initSkip
	if pos < 0 {
		pos = 0
	}
	if t.haveLength && pos > t.length {
		pos = t.length
	}
	return int(pos)
}

func (t *trimmedStream) Seek(p int) error {
	if p < 0 {
		p = 0
	}
	if t.haveLength && int64(p) > t.length {
		p = int(t.length)
	}
	if err := t.inner.Seek(p + int(t.initSkip)); err != nil {
		return err
	}
	t.skip = 0
	if t.haveLength {
		t.remaining = t.length - int64(p)
	}
	return nil
}

func (t *trimmedStream) Close() error { return t.inner.Close() }
