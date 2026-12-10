package main

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/rinnki-L/kgo-tui/internal/desktop"
	"github.com/rinnki-L/kgo-tui/internal/kugou"
	"github.com/rinnki-L/kgo-tui/internal/player"
	"github.com/rinnki-L/kgo-tui/internal/tui"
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

type fakeNotifier struct {
	mu     sync.Mutex
	notes  []desktop.Notification
	closes int
}

func (f *fakeNotifier) Notify(n desktop.Notification) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.notes = append(f.notes, n)
}

func (f *fakeNotifier) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closes++
	return nil
}

func (f *fakeNotifier) snapshot() []desktop.Notification {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]desktop.Notification(nil), f.notes...)
}

func TestPlaybackErrorBody(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{nil, "请检查网络或版权后重试"},
		{kugou.ErrNotLoggedIn, "登录已失效，请重新扫码"},
		{kugou.ErrNoCopyright, "当前曲目无版权"},
		{kugou.ErrVIPOnly, "当前曲目需要 VIP"},
		{kugou.ErrURLExpired, "播放地址已过期，请重试"},
		{kugou.ErrNetwork, "网络失败，请检查连接后重试"},
		{errors.New("https://example.com/x?token=secret"), "播放中断，请检查网络或版权后重试"},
	}
	for _, c := range cases {
		if got := playbackErrorBody(c.err); got != c.want {
			t.Errorf("playbackErrorBody(%v) = %q, want %q", c.err, got, c.want)
		}
	}
}

func TestNotifyPlaybackOnlyOnErrorTransition(t *testing.T) {
	fn := &fakeNotifier{}
	rt := &desktopRuntime{notifier: fn}

	// 首次看到 Playing 不应通知。
	rt.notifyPlayback(player.PlayerState{Status: player.StatusPlaying})
	if got := fn.snapshot(); len(got) != 0 {
		t.Fatalf("首次状态不应发通知: %+v", got)
	}

	rt.notifyPlayback(player.PlayerState{Status: player.StatusError, Err: kugou.ErrNoCopyright})
	notes := fn.snapshot()
	if len(notes) != 1 {
		t.Fatalf("Error 跃迁应发 1 条通知，得到 %d", len(notes))
	}
	if notes[0].Summary != "kgo-tui 播放失败" || notes[0].Body != "当前曲目无版权" {
		t.Fatalf("通知内容 = %+v", notes[0])
	}

	// 持续 Error 不重复弹。
	rt.notifyPlayback(player.PlayerState{Status: player.StatusError, Err: kugou.ErrNoCopyright})
	if got := fn.snapshot(); len(got) != 1 {
		t.Fatalf("持续 Error 不应重复通知，得到 %d", len(got))
	}

	// 暂停后再次失败应视为新的跃迁。
	rt.notifyPlayback(player.PlayerState{Status: player.StatusPaused})
	rt.notifyPlayback(player.PlayerState{Status: player.StatusError, Err: kugou.ErrNetwork})
	if got := fn.snapshot(); len(got) != 2 {
		t.Fatalf("第二次 Error 跃迁应发通知，得到 %d", len(got))
	}
}

func TestPublishNotifiesTrackChangeOnlyWhenEnabled(t *testing.T) {
	fn := &fakeNotifier{}
	rt := &desktopRuntime{
		notifier:  fn,
		notifyCfg: desktop.NotificationConfig{EnableNotifications: true, NotifyTrackChange: true},
	}
	snapA := desktop.Snapshot{
		HasTrack: true,
		State:    desktop.StatePlaying,
		Track:    desktop.Track{ID: "a", Title: "A"},
	}
	rt.Publish(snapA)
	rt.Publish(snapA)
	if got := fn.snapshot(); len(got) != 1 {
		t.Fatalf("同一曲目只应通知一次，得到 %d", len(got))
	}

	// 暂停态下的曲目变化只记元数据，不发切歌通知。
	rt.Publish(desktop.Snapshot{HasTrack: true, State: desktop.StatePaused, Track: desktop.Track{ID: "b", Title: "B"}})
	if got := fn.snapshot(); len(got) != 1 {
		t.Fatalf("暂停时不应发切歌通知，得到 %d", len(got))
	}
	rt.Publish(desktop.Snapshot{HasTrack: true, State: desktop.StatePlaying, Track: desktop.Track{ID: "b", Title: "B"}})
	if got := fn.snapshot(); len(got) != 2 {
		t.Fatalf("新曲目起播应通知，得到 %d", len(got))
	}

	// 关闭切歌通知后不再发。
	fn2 := &fakeNotifier{}
	rtOff := &desktopRuntime{notifier: fn2}
	rtOff.Publish(snapA)
	if got := fn2.snapshot(); len(got) != 0 {
		t.Fatalf("默认关闭时不应发切歌通知，得到 %d", len(got))
	}
}

func TestDesktopRuntimeCloseClosesNotifierOnce(t *testing.T) {
	fn := &fakeNotifier{}
	rt := &desktopRuntime{notifier: fn, log: &stderrLogger{}, stop: func() {}}
	rt.Close()
	rt.Close()
	if fn.closes != 1 {
		t.Fatalf("通知客户端 Close 调用 %d 次，应幂等 1 次", fn.closes)
	}
}

// TestDesktopPortAdapterTriggersTrackNotification 验证 TUI 的 DesktopState 经
// 适配器进入 desktopRuntime.Publish 后，只在曲目变化且进入播放态时发切歌通知。
func TestDesktopPortAdapterTriggersTrackNotification(t *testing.T) {
	fn := &fakeNotifier{}
	rt := &desktopRuntime{
		notifier:  fn,
		notifyCfg: desktop.NotificationConfig{EnableNotifications: true, NotifyTrackChange: true},
	}
	port := &desktopPortAdapter{rt: rt}
	port.Publish(tui.DesktopState{
		HasTrack: true, TrackID: "a", Title: "A", Status: player.StatusPlaying,
	})
	port.Publish(tui.DesktopState{
		HasTrack: true, TrackID: "a", Title: "A", Status: player.StatusPlaying,
	})
	if got := fn.snapshot(); len(got) != 1 {
		t.Fatalf("同一曲目只应通知一次，得到 %d", len(got))
	}
	port.Publish(tui.DesktopState{
		HasTrack: true, TrackID: "b", Title: "B", Status: player.StatusPlaying,
	})
	if got := fn.snapshot(); len(got) != 2 {
		t.Fatalf("新曲目应触发切歌通知，得到 %d", len(got))
	}
}

func TestDesktopRequestMapping(t *testing.T) {
	cases := []struct {
		in   desktop.RequestKind
		want tui.DesktopActionKind
	}{
		{desktop.Play, tui.DesktopPlay},
		{desktop.Pause, tui.DesktopPause},
		{desktop.PlayPause, tui.DesktopPlayPause},
		{desktop.Stop, tui.DesktopStop},
		{desktop.Next, tui.DesktopNext},
		{desktop.Prev, tui.DesktopPrev},
		{desktop.Seek, tui.DesktopSeek},
		{desktop.SetPosition, tui.DesktopSetPosition},
		{desktop.SetVolume, tui.DesktopSetVolume},
		{desktop.SetShuffle, tui.DesktopSetShuffle},
		{desktop.Quit, tui.DesktopQuit},
	}
	for _, c := range cases {
		if got := desktopAction(desktop.Request{Kind: c.in}).Kind; got != c.want {
			t.Errorf("desktopAction(%v).Kind = %v, want %v", c.in, got, c.want)
		}
	}
}
