package desktop

import (
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

// D-Bus 对象路径的元素只允许 [A-Za-z0-9_]；模块名里的连字符必须换成下划线。
const trackPathPrefix = "/com/kugou/kgo_tui/track/"

// durationMicros 把时长换算成 MPRIS 的微秒（int64），负值按 0 处理。
func durationMicros(d time.Duration) int64 {
	if d <= 0 {
		return 0
	}
	return int64(d / time.Microsecond)
}

// microsToDuration 把 MPRIS 的微秒换算成 time.Duration。
func microsToDuration(us int64) time.Duration {
	return time.Duration(us) * time.Microsecond
}

// clampVolume 把音量限制到 [0,1]。
func clampVolume(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// clampPosition 把位置限制到 [0,duration]；duration<=0 时只保证非负。
func clampPosition(pos, duration time.Duration) time.Duration {
	if pos < 0 {
		return 0
	}
	if duration > 0 && pos > duration {
		return duration
	}
	return pos
}

// trackPath 由曲目 hash 派生合法的对象路径；非法字符替换为下划线。
func trackPath(id string) dbus.ObjectPath {
	var b strings.Builder
	b.WriteString(trackPathPrefix)
	if id == "" {
		b.WriteString("unknown")
		return dbus.ObjectPath(b.String())
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
		}
	}
	return dbus.ObjectPath(b.String())
}

// metadataFor 构造 MPRIS 的 a{sv}；无当前曲目时为空 map。
// 不带 artUrl、播放 URL、token 等任何鉴权信息。
func metadataFor(s Snapshot) map[string]dbus.Variant {
	out := make(map[string]dbus.Variant)
	if !s.HasTrack {
		return out
	}
	out["mpris:trackid"] = dbus.MakeVariant(trackPath(s.Track.ID))
	if micros := durationMicros(s.Track.Duration); micros > 0 {
		out["mpris:length"] = dbus.MakeVariant(micros)
	}
	if s.Track.Title != "" {
		out["xesam:title"] = dbus.MakeVariant(s.Track.Title)
	}
	artists := s.Track.Artists
	if artists == nil {
		artists = []string{}
	}
	out["xesam:artist"] = dbus.MakeVariant(artists)
	if s.Track.Album != "" {
		out["xesam:album"] = dbus.MakeVariant(s.Track.Album)
	}
	return out
}

// propertyValues 返回会触发 PropertiesChanged 的属性集合；Position 不在其中。
func propertyValues(s Snapshot) map[string]dbus.Variant {
	return map[string]dbus.Variant{
		"PlaybackStatus": dbus.MakeVariant(string(s.PlaybackStatus())),
		"Metadata":       dbus.MakeVariant(metadataFor(s)),
		"Volume":         dbus.MakeVariant(clampVolume(s.Volume)),
		"Shuffle":        dbus.MakeVariant(s.Shuffle),
		"CanGoNext":      dbus.MakeVariant(s.CanNext),
		"CanGoPrevious":  dbus.MakeVariant(s.CanPrev),
		"CanSeek":        dbus.MakeVariant(s.CanSeek && s.HasTrack),
	}
}
