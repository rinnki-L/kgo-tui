package main

import (
	"testing"
	"time"

	"github.com/rinnki-L/kgo-tui/internal/desktop"
	"github.com/rinnki-L/kgo-tui/internal/player"
)

func TestDesktopStateMapping(t *testing.T) {
	tests := []struct {
		in   player.Status
		want desktop.State
	}{
		{player.StatusIdle, desktop.StateIdle},
		{player.StatusLoading, desktop.StateLoading},
		{player.StatusPlaying, desktop.StatePlaying},
		{player.StatusPaused, desktop.StatePaused},
		{player.StatusStalled, desktop.StateStalled},
		{player.StatusError, desktop.StateError},
	}
	for _, tt := range tests {
		if got := desktopState(tt.in); got != tt.want {
			t.Fatalf("desktopState(%v)=%v, want %v", tt.in, got, tt.want)
		}
	}
}

func TestClampPosition(t *testing.T) {
	const dur = 90 * time.Second
	cases := []struct {
		pos, dur, want time.Duration
	}{
		{-time.Second, dur, 0},
		{30 * time.Second, dur, 30 * time.Second},
		{2 * time.Minute, dur, dur},
		{15 * time.Second, 0, 15 * time.Second},
	}
	for _, c := range cases {
		if got := clampPosition(c.pos, c.dur); got != c.want {
			t.Fatalf("clampPosition(%v,%v)=%v, want %v", c.pos, c.dur, got, c.want)
		}
	}
}

func TestStartDesktopSkipSwitch(t *testing.T) {
	t.Setenv("KGO_DESKTOP", "off")
	a := &app{Playback: player.NewFake(), Logger: &stderrLogger{}}
	if rt := startDesktop(a); rt != nil {
		rt.Close()
		t.Fatal("KGO_DESKTOP=off 时不应启动桌面集成")
	}
}

func TestStartDesktopNilApp(t *testing.T) {
	if rt := startDesktop(nil); rt != nil {
		rt.Close()
		t.Fatal("nil app 不应启动桌面集成")
	}
}

func TestBuildVersionDefault(t *testing.T) {
	if buildVersion != "0.1.0-dev" {
		t.Fatalf("buildVersion 默认值被改动: %q", buildVersion)
	}
}
