package desktop

import (
	"github.com/godbus/dbus/v5"
)

var (
	errNoInterface = dbus.NewError("org.freedesktop.DBus.Properties.Error.InterfaceNotFound", nil)
	errNoProperty  = dbus.NewError("org.freedesktop.DBus.Properties.Error.PropertyNotFound", nil)
	errReadOnly    = dbus.NewError("org.freedesktop.DBus.Properties.Error.ReadOnly", nil)
	errInvalidArg  = dbus.NewError("org.freedesktop.DBus.Properties.Error.InvalidArg", nil)
	errNotSupport  = dbus.NewError("org.freedesktop.DBus.Error.NotSupported", []any{"kgo-tui 不支持该操作"})
)

// rootObject 只导出 org.mpris.MediaPlayer2 的方法。
type rootObject struct{ s *Service }

// Raise 不做：终端窗口没有可靠的跨桌面激活接口。
func (o rootObject) Raise() *dbus.Error { return errNotSupport }

// Quit 把退出请求交给 UI，不绕过用户确认。
func (o rootObject) Quit() *dbus.Error {
	o.s.enqueue(Request{Kind: Quit})
	return nil
}

// playerObject 只导出 org.mpris.MediaPlayer2.Player 的方法。
type playerObject struct{ s *Service }

func (o playerObject) Play() *dbus.Error {
	o.s.enqueue(Request{Kind: Play})
	return nil
}

func (o playerObject) Pause() *dbus.Error {
	o.s.enqueue(Request{Kind: Pause})
	return nil
}

func (o playerObject) PlayPause() *dbus.Error {
	o.s.enqueue(Request{Kind: PlayPause})
	return nil
}

func (o playerObject) Stop() *dbus.Error {
	o.s.enqueue(Request{Kind: Stop})
	return nil
}

func (o playerObject) Next() *dbus.Error {
	o.s.enqueue(Request{Kind: Next})
	return nil
}

func (o playerObject) Previous() *dbus.Error {
	o.s.enqueue(Request{Kind: Prev})
	return nil
}

// SeekOffset 暴露为 MPRIS 的 Seek 方法（微秒相对量，可为负）。
func (o playerObject) SeekOffset(offset int64) *dbus.Error {
	o.s.enqueue(Request{Kind: Seek, Offset: microsToDuration(offset)})
	return nil
}

// SetPosition 校验 TrackId：过期曲目的定位请求直接忽略。
func (o playerObject) SetPosition(trackID dbus.ObjectPath, position int64) *dbus.Error {
	snap := o.s.snapshot()
	if !snap.HasTrack || !snap.CanSeek {
		return nil
	}
	if trackID != trackPath(snap.Track.ID) {
		return nil
	}
	o.s.enqueue(Request{
		Kind:     SetPosition,
		TrackID:  snap.Track.ID,
		Position: clampPosition(microsToDuration(position), snap.Track.Duration),
	})
	return nil
}

// OpenUri 不做：只在线播放酷狗曲目，没有本地 URI 语义。
func (o playerObject) OpenUri(uri string) *dbus.Error { return errNotSupport }

// propertiesObject 实现 org.freedesktop.DBus.Properties。
// 手写而不是用 prop 包，是为了让 Position 每次都直接读注入的 Position()，
// 而不是读一个滞后的存储值。
type propertiesObject struct{ s *Service }

func (o propertiesObject) Get(iface string, property string) (dbus.Variant, *dbus.Error) {
	v, err := o.s.property(iface, property)
	if err != nil {
		return dbus.Variant{}, err
	}
	return v, nil
}

func (o propertiesObject) GetAll(iface string) (map[string]dbus.Variant, *dbus.Error) {
	names, err := o.s.propertyNames(iface)
	if err != nil {
		return nil, err
	}
	out := make(map[string]dbus.Variant, len(names))
	for _, name := range names {
		v, err := o.s.property(iface, name)
		if err != nil {
			return nil, err
		}
		out[name] = v
	}
	return out, nil
}

func (o propertiesObject) Set(iface string, property string, value dbus.Variant) *dbus.Error {
	if iface != playerIface {
		if iface == rootIface {
			return errReadOnly
		}
		return errNoInterface
	}
	switch property {
	case "Volume":
		v, ok := value.Value().(float64)
		if !ok {
			return errInvalidArg
		}
		o.s.enqueue(Request{Kind: SetVolume, Volume: clampVolume(v)})
		return nil
	case "Shuffle":
		v, ok := value.Value().(bool)
		if !ok {
			return errInvalidArg
		}
		o.s.enqueue(Request{Kind: SetShuffle, Shuffle: v})
		return nil
	case "LoopStatus", "Rate":
		// 不实现循环与变速；写入按规范“忽略”处理，getter 仍返回 None/1.0。
		return nil
	case "PlaybackStatus", "Metadata", "Position", "MinimumRate", "MaximumRate",
		"CanGoNext", "CanGoPrevious", "CanPlay", "CanPause", "CanSeek", "CanControl":
		return errReadOnly
	default:
		return errNoProperty
	}
}

func (s *Service) propertyNames(iface string) ([]string, *dbus.Error) {
	switch iface {
	case rootIface:
		return []string{
			"Identity", "DesktopEntry", "CanQuit", "CanRaise", "CanSetFullscreen",
			"HasTrackList", "SupportedUriSchemes", "SupportedMimeTypes",
		}, nil
	case playerIface:
		return []string{
			"PlaybackStatus", "LoopStatus", "Rate", "Shuffle", "Metadata", "Volume",
			"Position", "MinimumRate", "MaximumRate", "CanGoNext", "CanGoPrevious",
			"CanPlay", "CanPause", "CanSeek", "CanControl",
		}, nil
	default:
		return nil, errNoInterface
	}
}

func (s *Service) property(iface string, property string) (dbus.Variant, *dbus.Error) {
	snap := s.snapshot()
	switch iface {
	case rootIface:
		switch property {
		case "Identity":
			return dbus.MakeVariant(s.cfg.Identity), nil
		case "DesktopEntry":
			return dbus.MakeVariant(s.cfg.DesktopEntry), nil
		case "CanQuit":
			return dbus.MakeVariant(true), nil
		case "CanRaise", "CanSetFullscreen", "HasTrackList":
			return dbus.MakeVariant(false), nil
		case "SupportedUriSchemes", "SupportedMimeTypes":
			return dbus.MakeVariant([]string{}), nil
		default:
			return dbus.Variant{}, errNoProperty
		}
	case playerIface:
		switch property {
		case "PlaybackStatus":
			return dbus.MakeVariant(string(snap.PlaybackStatus())), nil
		case "LoopStatus":
			return dbus.MakeVariant("None"), nil
		case "Rate", "MinimumRate", "MaximumRate":
			return dbus.MakeVariant(1.0), nil
		case "Shuffle":
			return dbus.MakeVariant(snap.Shuffle), nil
		case "Metadata":
			return dbus.MakeVariant(metadataFor(snap)), nil
		case "Volume":
			return dbus.MakeVariant(clampVolume(snap.Volume)), nil
		case "Position":
			return dbus.MakeVariant(durationMicros(s.position())), nil
		case "CanGoNext":
			return dbus.MakeVariant(snap.CanNext), nil
		case "CanGoPrevious":
			return dbus.MakeVariant(snap.CanPrev), nil
		case "CanPlay", "CanPause":
			return dbus.MakeVariant(snap.HasTrack), nil
		case "CanSeek":
			return dbus.MakeVariant(snap.CanSeek && snap.HasTrack), nil
		case "CanControl":
			return dbus.MakeVariant(true), nil
		default:
			return dbus.Variant{}, errNoProperty
		}
	default:
		return dbus.Variant{}, errNoInterface
	}
}

// introspectObject 只用于 gdbus/playerctl 读取接口形状。
type introspectObject struct{}

func (introspectObject) Introspect() (string, *dbus.Error) {
	return introspectXML, nil
}

const introspectXML = `<node>
  <interface name="org.mpris.MediaPlayer2">
    <method name="Raise"/>
    <method name="Quit"/>
    <property name="Identity" type="s" access="read"/>
    <property name="DesktopEntry" type="s" access="read"/>
    <property name="CanQuit" type="b" access="read"/>
    <property name="CanRaise" type="b" access="read"/>
    <property name="CanSetFullscreen" type="b" access="read"/>
    <property name="HasTrackList" type="b" access="read"/>
    <property name="SupportedUriSchemes" type="as" access="read"/>
    <property name="SupportedMimeTypes" type="as" access="read"/>
  </interface>
  <interface name="org.mpris.MediaPlayer2.Player">
    <method name="Next"/>
    <method name="Previous"/>
    <method name="Pause"/>
    <method name="PlayPause"/>
    <method name="Stop"/>
    <method name="Play"/>
    <method name="Seek">
      <arg name="Offset" type="x" direction="in"/>
    </method>
    <method name="SetPosition">
      <arg name="TrackId" type="o" direction="in"/>
      <arg name="Position" type="x" direction="in"/>
    </method>
    <method name="OpenUri">
      <arg name="Uri" type="s" direction="in"/>
    </method>
    <signal name="Seeked">
      <arg name="Position" type="x"/>
    </signal>
    <property name="PlaybackStatus" type="s" access="read"/>
    <property name="LoopStatus" type="s" access="readwrite"/>
    <property name="Rate" type="d" access="readwrite"/>
    <property name="Shuffle" type="b" access="readwrite"/>
    <property name="Metadata" type="a{sv}" access="read"/>
    <property name="Volume" type="d" access="readwrite"/>
    <property name="Position" type="x" access="read"/>
    <property name="MinimumRate" type="d" access="read"/>
    <property name="MaximumRate" type="d" access="read"/>
    <property name="CanGoNext" type="b" access="read"/>
    <property name="CanGoPrevious" type="b" access="read"/>
    <property name="CanPlay" type="b" access="read"/>
    <property name="CanPause" type="b" access="read"/>
    <property name="CanSeek" type="b" access="read"/>
    <property name="CanControl" type="b" access="read"/>
  </interface>
  <interface name="org.freedesktop.DBus.Properties">
    <method name="Get">
      <arg name="interface" type="s" direction="in"/>
      <arg name="property" type="s" direction="in"/>
      <arg name="value" type="v" direction="out"/>
    </method>
    <method name="GetAll">
      <arg name="interface" type="s" direction="in"/>
      <arg name="props" type="a{sv}" direction="out"/>
    </method>
    <method name="Set">
      <arg name="interface" type="s" direction="in"/>
      <arg name="property" type="s" direction="in"/>
      <arg name="value" type="v" direction="in"/>
    </method>
  </interface>
  <interface name="org.freedesktop.DBus.Introspectable">
    <method name="Introspect">
      <arg name="out" type="s" direction="out"/>
    </method>
  </interface>
</node>`
