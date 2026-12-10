package player

import (
	"context"
	"testing"
	"time"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
)

func TestFakeAdvancesAtFixedRate(t *testing.T) {
	now := time.Unix(1700000000, 0)
	f := NewFake()
	f.now = func() time.Time { return now }

	if err := f.Load(context.Background(), kugou.AudioSource{URL: "https://example.invalid/a.mp3"}); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := f.Play(); err != nil {
		t.Fatalf("Play: %v", err)
	}
	now = now.Add(30 * time.Second)
	if got, want := f.Position(), 30*time.Second; got != want {
		t.Fatalf("Position = %v, want %v", got, want)
	}

	if err := f.Pause(); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	now = now.Add(10 * time.Second) // 暂停期间不推进
	if got, want := f.Position(), 30*time.Second; got != want {
		t.Fatalf("paused Position = %v, want %v", got, want)
	}
}

func TestFakeSeekAndVolumeClamp(t *testing.T) {
	f := NewFake()
	if err := f.Load(context.Background(), kugou.AudioSource{}); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := f.Seek(-5 * time.Second); err != nil {
		t.Fatalf("Seek: %v", err)
	}
	if got := f.Position(); got != 0 {
		t.Fatalf("Seek negative: got %v, want 0", got)
	}
	if err := f.Seek(24 * time.Hour); err != nil {
		t.Fatalf("Seek: %v", err)
	}
	if got := f.State().Position; got != defaultDuration {
		t.Fatalf("Seek overflow: got %v, want %v", got, defaultDuration)
	}

	f.SetVolume(-1)
	if got := f.State().Volume; got != 0 {
		t.Fatalf("volume low = %v, want 0", got)
	}
	f.SetVolume(2)
	if got := f.State().Volume; got != 1 {
		t.Fatalf("volume high = %v, want 1", got)
	}
}

func TestFakeSpectrumFixedLengthZeros(t *testing.T) {
	f := NewFake()
	s := f.Spectrum()
	if len(s) != spectrumLen {
		t.Fatalf("len(Spectrum) = %d, want %d", len(s), spectrumLen)
	}
	for i, v := range s {
		if v != 0 {
			t.Fatalf("Spectrum[%d] = %v, want 0", i, v)
		}
	}
}

func TestFakeCloseIdempotent(t *testing.T) {
	f := NewFake()
	if err := f.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if got := f.State().Status; got != StatusIdle {
		t.Fatalf("status after Close = %v, want Idle", got)
	}
	// Close 后仍可安全查询与操作，不 panic。
	_ = f.Position()
	_ = f.Play()
	_ = f.Load(context.Background(), kugou.AudioSource{})
	_ = f.Seek(time.Second)
}
