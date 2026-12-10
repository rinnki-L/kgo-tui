package tui

import (
	"context"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
	"github.com/rinnki-L/kgo-tui/internal/player"
)

type recordingPort struct {
	states []DesktopState
}

func (r *recordingPort) Publish(s DesktopState) {
	r.states = append(r.states, s)
}

func desktopModel(t *testing.T, q *player.Queue, port DesktopPort) Model {
	t.Helper()
	m := New(player.NewFake(), WithQueue(q), WithQueueSource(fakeSource), WithDesktopPort(port))
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	return next.(Model)
}

func applyDesktop(t *testing.T, m Model, msg DesktopActionMsg) Model {
	t.Helper()
	upd, cmd := m.Update(msg)
	return execCmd(t, upd.(Model), cmd)
}

func fakeSource(context.Context, kugou.Song) (kugou.AudioSource, error) {
	return kugou.AudioSource{URL: "https://example.invalid/a.mp3"}, nil
}

func testQueue() *player.Queue {
	q := player.NewQueue(
		player.WithSource(func(context.Context, kugou.Song) (kugou.AudioSource, error) {
			return kugou.AudioSource{URL: "https://example.invalid/a.mp3"}, nil
		}),
		player.WithPlay(func(context.Context, kugou.Song, kugou.AudioSource) error { return nil }),
	)
	q.Replace([]kugou.Song{
		{Hash: "a", Title: "A", Artists: []string{"歌手A"}, Album: "专辑", Duration: 3 * time.Minute},
		{Hash: "b", Title: "B", Artists: []string{"歌手B"}, Album: "专辑", Duration: 4 * time.Minute},
		{Hash: "c", Title: "C", Artists: []string{"歌手C"}, Album: "专辑", Duration: 5 * time.Minute},
	})
	return q
}

func TestDesktopActionsChangePlaybackAndQueue(t *testing.T) {
	q := testQueue()
	pb := player.NewFake()
	m := New(pb, WithQueue(q), WithQueueSource(fakeSource))
	sz, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m = sz.(Model)
	// 从第一首起播，让 nowSong/nowPlaying 与队列一致。
	next, cmd := press(t, m, keyPress('6', "6"))
	m = execCmd(t, next, cmd)
	// 队列页可用 Enter 起播选中项。
	next, cmd = press(t, m, keyPress(tea.KeyEnter, ""))
	m = execCmd(t, next, cmd)
	if m.nowPlaying != "a" {
		t.Fatalf("初始曲目 = %q, want a", m.nowPlaying)
	}

	// Next / Previous 改变队列与当前曲目。
	m = applyDesktop(t, m, DesktopActionMsg{Kind: DesktopNext})
	if cur, _ := q.Current(); cur.Hash != "b" || m.nowSong.Hash != "b" {
		t.Fatalf("Next 后队列=%q nowSong=%q", cur.Hash, m.nowSong.Hash)
	}
	m = applyDesktop(t, m, DesktopActionMsg{Kind: DesktopPrev})
	if cur, _ := q.Current(); cur.Hash != "a" {
		t.Fatalf("Previous 后队列=%q, want a", cur.Hash)
	}

	// PlayPause 切换状态。
	m = applyDesktop(t, m, DesktopActionMsg{Kind: DesktopPlayPause})
	if pb.State().Status != player.StatusPaused {
		t.Fatalf("PlayPause 后状态 = %v, want paused", pb.State().Status)
	}

	// Seek / SetPosition 改变位置并递增 SeekSeq。
	m = applyDesktop(t, m, DesktopActionMsg{Kind: DesktopSeek, Offset: 30 * time.Second})
	if got := pb.State().Position; got < 29*time.Second {
		t.Fatalf("Seek 后位置 = %v", got)
	}
	seq := m.desktopSeekSeq
	m = applyDesktop(t, m, DesktopActionMsg{Kind: DesktopSetPosition, TrackID: "a", Position: 10 * time.Second})
	if pb.State().Position != 10*time.Second || m.desktopSeekSeq <= seq {
		t.Fatalf("SetPosition 后位置=%v seq=%d", pb.State().Position, m.desktopSeekSeq)
	}
	// 过期 TrackID 不改变位置。
	m = applyDesktop(t, m, DesktopActionMsg{Kind: DesktopSetPosition, TrackID: "stale", Position: 90 * time.Second})
	if pb.State().Position != 10*time.Second {
		t.Fatalf("过期 SetPosition 不应生效：%v", pb.State().Position)
	}

	// Stop 用暂停 + 回曲首近似。
	_ = pb.Play()
	m = applyDesktop(t, m, DesktopActionMsg{Kind: DesktopStop})
	if pb.State().Position != 0 || pb.State().Status == player.StatusPlaying {
		t.Fatalf("Stop 后 state=%+v", pb.State())
	}

	// SetVolume 改变音量。
	m = applyDesktop(t, m, DesktopActionMsg{Kind: DesktopSetVolume, Volume: 0.25})
	if m.volume != 25 || pb.State().Volume < 0.24 || pb.State().Volume > 0.26 {
		t.Fatalf("SetVolume 后 volume=%d/%v", m.volume, pb.State().Volume)
	}

	// SetShuffle 显式设置并同步队列。
	m = applyDesktop(t, m, DesktopActionMsg{Kind: DesktopSetShuffle, Shuffle: true})
	if !m.settings.Shuffle || !q.Shuffle() {
		t.Fatalf("SetShuffle 后 settings=%v queue=%v", m.settings.Shuffle, q.Shuffle())
	}

	// Quit 只打开退出确认，不绕过确认直接退出。
	m = applyDesktop(t, m, DesktopActionMsg{Kind: DesktopQuit})
	if len(m.modals) != 1 || m.modals[0].Kind != ModalQuit {
		t.Fatalf("Quit 应打开退出确认，modals=%+v", m.modals)
	}
}

func TestDesktopPublishSnapshot(t *testing.T) {
	q := testQueue()
	port := &recordingPort{}
	m := desktopModel(t, q, port)
	m.nowPlaying = "b"
	m.nowSong = q.List()[1]
	m.volume = 42
	m.settings.Shuffle = true
	m.desktopSeekSeq = 7

	port.states = nil // New 构造时会先发布一次初始快照。
	m.Publish("b")
	if len(port.states) != 1 {
		t.Fatalf("Publish 次数 = %d", len(port.states))
	}
	s := port.states[0]
	if !s.HasTrack || s.TrackID != "b" || s.Title != "B" || s.Artists[0] != "歌手B" || s.Album != "专辑" {
		t.Fatalf("快照曲目 = %+v", s)
	}
	if s.Volume != 0.42 || !s.Shuffle || s.SeekSeq != 7 || !s.CanSeek || !s.CanNext || !s.CanPrev {
		t.Fatalf("快照字段 = %+v", s)
	}
}
