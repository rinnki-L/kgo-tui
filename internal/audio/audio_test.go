package audio

import (
	"encoding/binary"
	"errors"
	"io"
	"math"
	"sync"
	"testing"
	"time"
)

func TestFormatValidate(t *testing.T) {
	if err := DefaultFormat().Validate(); err != nil {
		t.Fatalf("默认格式无效: %v", err)
	}
	if err := (Format{SampleRate: 0, Channels: 2}).Validate(); err == nil {
		t.Fatal("采样率 0 应报错")
	}
	if err := (Format{SampleRate: 44100, Channels: 3}).Validate(); err == nil {
		t.Fatal("声道 3 应报错")
	}
	if _, err := Open(Format{SampleRate: 44100, Channels: 3}); !errors.Is(err, ErrBadFormat) {
		t.Fatalf("Open 非法格式 = %v, want ErrBadFormat", err)
	}
}

// newTestQueue 构造不接 oto 的队列，验证写帧/读取/音量/关闭逻辑。
func newTestQueue(limit int) *otoSink {
	s := &otoSink{format: Format{SampleRate: 48000, Channels: 2}, limit: limit}
	s.cond = sync.NewCond(&s.mu)
	s.SetVolume(1)
	return s
}

func TestQueueBlocksAtLimitAndReadDrains(t *testing.T) {
	q := newTestQueue(16) // 2 帧
	q.SetVolume(0.5)

	frames := []float32{1, -1, 0.5, -0.5} // 2 帧
	if err := q.WriteFrames(frames); err != nil {
		t.Fatalf("首次写: %v", err)
	}

	done := make(chan error, 1)
	go func() { done <- q.WriteFrames(frames) }()
	select {
	case err := <-done:
		t.Fatalf("缓冲满时不应立即返回: %v", err)
	case <-time.After(30 * time.Millisecond):
	}

	buf := make([]byte, 16)
	if _, err := io.ReadFull(q, buf); err != nil {
		t.Fatalf("读取: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("排空后写入: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("读取后写入未解除阻塞")
	}

	for i := 0; i < 4; i++ {
		got := math.Float32frombits(binary.LittleEndian.Uint32(buf[i*4:]))
		want := float32(frames[i] * 0.5)
		if math.Abs(float64(got-want)) > 1e-6 {
			t.Fatalf("样本[%d] = %v, want %v（音量应生效）", i, got, want)
		}
	}
}

func TestQueueFlushAndClose(t *testing.T) {
	q := newTestQueue(64)
	if err := q.WriteFrames([]float32{0.1, 0.2, 0.3, 0.4}); err != nil {
		t.Fatalf("写: %v", err)
	}
	if err := q.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	buf := make([]byte, 4)
	done := make(chan struct{})
	go func() {
		_, _ = q.Read(buf)
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("Flush 后不应有其他数据可读")
	case <-time.After(20 * time.Millisecond):
	}

	if err := q.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := q.Close(); err != nil {
		t.Fatalf("二次 Close: %v", err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Close 未唤醒阻塞的读取")
	}
	if err := q.WriteFrames([]float32{0, 0}); err != ErrClosed {
		t.Fatalf("关闭后写 = %v, want ErrClosed", err)
	}
	if _, err := q.Read(buf); err != io.EOF {
		t.Fatalf("关闭后读 = %v, want EOF", err)
	}
}

func TestQueueRejectsFractionalFrame(t *testing.T) {
	q := newTestQueue(64)
	if err := q.WriteFrames([]float32{1}); err != ErrBadFormat {
		t.Fatalf("半帧写入 = %v, want ErrBadFormat", err)
	}
}
