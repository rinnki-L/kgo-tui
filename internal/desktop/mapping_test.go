package desktop

import (
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

func TestPlaybackStatusMapping(t *testing.T) {
	tests := []struct {
		name     string
		state    State
		hasTrack bool
		want     Status
	}{
		{"播放中", StatePlaying, true, StatusPlaying},
		{"加载中也显示播放", StateLoading, true, StatusPlaying},
		{"缓冲中也显示播放", StateStalled, true, StatusPlaying},
		{"暂停", StatePaused, true, StatusPaused},
		{"错误保留可重试", StateError, true, StatusPaused},
		{"空闲", StateIdle, true, StatusStopped},
		{"无曲目", StatePlaying, false, StatusStopped},
		{"无曲目暂停", StatePaused, false, StatusStopped},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Snapshot{State: tt.state, HasTrack: tt.hasTrack}.PlaybackStatus()
			if got != tt.want {
				t.Fatalf("PlaybackStatus()=%q, want %q", got, tt.want)
			}
		})
	}
}

func TestDurationMicros(t *testing.T) {
	tests := []struct {
		in   time.Duration
		want int64
	}{
		{0, 0},
		{-3 * time.Second, 0},
		{1 * time.Microsecond, 1},
		{3*time.Minute + 2*time.Second + 500*time.Millisecond, 182500000},
	}
	for _, tt := range tests {
		if got := durationMicros(tt.in); got != tt.want {
			t.Fatalf("durationMicros(%v)=%d, want %d", tt.in, got, tt.want)
		}
	}
	if got, want := microsToDuration(182500000), 3*time.Minute+2*time.Second+500*time.Millisecond; got != want {
		t.Fatalf("microsToDuration=%v, want %v", got, want)
	}
}

func TestClampVolume(t *testing.T) {
	cases := []struct{ in, want float64 }{
		{-0.5, 0}, {0, 0}, {0.42, 0.42}, {1, 1}, {3, 1},
	}
	for _, c := range cases {
		if got := clampVolume(c.in); got != c.want {
			t.Fatalf("clampVolume(%v)=%v, want %v", c.in, got, c.want)
		}
	}
}

func TestClampPosition(t *testing.T) {
	dur := 100 * time.Second
	cases := []struct {
		pos, dur, want time.Duration
	}{
		{-1 * time.Second, dur, 0},
		{30 * time.Second, dur, 30 * time.Second},
		{120 * time.Second, dur, dur},
		{30 * time.Second, 0, 30 * time.Second},
	}
	for _, c := range cases {
		if got := clampPosition(c.pos, c.dur); got != c.want {
			t.Fatalf("clampPosition(%v,%v)=%v, want %v", c.pos, c.dur, got, c.want)
		}
	}
}

func TestTrackPath(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", trackPathPrefix + "unknown"},
		{"abc123", trackPathPrefix + "abc123"},
		{"A-B/C.D", trackPathPrefix + "A_B_C_D"},
	}
	for _, c := range cases {
		if got := string(trackPath(c.in)); got != c.want {
			t.Fatalf("trackPath(%q)=%q, want %q", c.in, got, c.want)
		}
	}
	if !trackPath("hash").IsValid() {
		t.Fatal("派生出的 trackid 必须是合法对象路径")
	}
}

func TestMetadataFor(t *testing.T) {
	snap := Snapshot{
		HasTrack: true,
		Track: Track{
			ID:       "abc123",
			Title:    "测试歌曲",
			Artists:  []string{"歌手甲", "歌手乙"},
			Album:    "测试专辑",
			Duration: 200 * time.Second,
		},
	}
	md := metadataFor(snap)
	if got := md["mpris:trackid"].Value().(dbus.ObjectPath); string(got) != trackPathPrefix+"abc123" {
		t.Fatalf("trackid=%q", got)
	}
	if got := md["mpris:length"].Value().(int64); got != 200000000 {
		t.Fatalf("length=%d", got)
	}
	if got := md["xesam:title"].Value().(string); got != "测试歌曲" {
		t.Fatalf("title=%q", got)
	}
	artists, ok := md["xesam:artist"].Value().([]string)
	if !ok || len(artists) != 2 || artists[0] != "歌手甲" {
		t.Fatalf("artist=%#v", md["xesam:artist"].Value())
	}
	if got := md["xesam:album"].Value().(string); got != "测试专辑" {
		t.Fatalf("album=%q", got)
	}
	if _, ok := md["mpris:artUrl"]; ok {
		t.Fatal("M1 不提供 artUrl")
	}
}

func TestMetadataForEmptyFields(t *testing.T) {
	md := metadataFor(Snapshot{
		HasTrack: true,
		Track:    Track{ID: "h", Title: "只有标题"},
	})
	if _, ok := md["xesam:album"]; ok {
		t.Fatal("空专辑应省略")
	}
	if artists, ok := md["xesam:artist"].Value().([]string); !ok || len(artists) != 0 {
		t.Fatalf("空歌手应为空数组: %#v", md["xesam:artist"].Value())
	}
	if _, ok := md["mpris:length"]; ok {
		t.Fatal("时长未知时应省略 mpris:length")
	}
}

func TestMetadataForNoTrack(t *testing.T) {
	if md := metadataFor(Snapshot{HasTrack: false, Track: Track{Title: "残留"}}); len(md) != 0 {
		t.Fatalf("无当前曲目时 Metadata 必须是空 map: %#v", md)
	}
}

func TestNormalizeSnapshot(t *testing.T) {
	artists := []string{"甲"}
	snap := normalizeSnapshot(Snapshot{
		HasTrack: true,
		Track:    Track{Artists: artists, Duration: 10 * time.Second},
		Volume:   2,
		Position: 20 * time.Second,
	})
	if snap.Volume != 1 {
		t.Fatalf("volume=%v", snap.Volume)
	}
	if snap.Position != 10*time.Second {
		t.Fatalf("position=%v", snap.Position)
	}
	artists[0] = "改掉"
	if snap.Track.Artists[0] != "甲" {
		t.Fatal("Publish 必须复制歌手切片，避免调用方后续修改快照")
	}
}

func TestPropertyValuesExcludePosition(t *testing.T) {
	vals := propertyValues(Snapshot{HasTrack: true, Track: Track{Duration: time.Minute}})
	if _, ok := vals["Position"]; ok {
		t.Fatal("Position 变化不应触发 PropertiesChanged")
	}
	for _, name := range []string{"PlaybackStatus", "Metadata", "Volume", "Shuffle", "CanGoNext", "CanGoPrevious", "CanSeek"} {
		if _, ok := vals[name]; !ok {
			t.Fatalf("缺少会变化的属性 %s", name)
		}
	}
}
