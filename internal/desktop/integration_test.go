package desktop

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

func startTestBus(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("dbus-daemon"); err != nil {
		t.Skip("没有 dbus-daemon，跳过 MPRIS 集成测试")
	}
	dir, err := os.MkdirTemp("", "kgo-tui-dbus-")
	if err != nil {
		t.Fatalf("创建临时目录: %v", err)
	}
	sock := filepath.Join(dir, "bus")
	cmd := exec.Command("dbus-daemon", "--session", "--nofork", "--nopidfile",
		"--print-address=1", "--address=unix:path="+sock)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		os.RemoveAll(dir)
		t.Fatalf("读取 dbus-daemon stdout: %v", err)
	}
	if err := cmd.Start(); err != nil {
		os.RemoveAll(dir)
		t.Fatalf("启动 dbus-daemon: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = os.RemoveAll(dir)
	})

	type result struct {
		addr string
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		line, err := bufio.NewReader(stdout).ReadString('\n')
		ch <- result{addr: strings.TrimSpace(line), err: err}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			t.Fatalf("读取总线地址: %v (stderr: %s)", r.err, stderr.String())
		}
		if r.addr == "" {
			t.Fatalf("dbus-daemon 没有输出地址 (stderr: %s)", stderr.String())
		}
		return r.addr
	case <-time.After(5 * time.Second):
		t.Fatalf("等待 dbus-daemon 地址超时 (stderr: %s)", stderr.String())
		return ""
	}
}

func waitNameOwner(t *testing.T, client *dbus.Conn, name string, want bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var has bool
		if err := client.BusObject().Call("org.freedesktop.DBus.NameHasOwner", 0, name).Store(&has); err != nil {
			t.Fatalf("NameHasOwner %s: %v", name, err)
		}
		if has == want {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("总线名 %s 的拥有者状态没有变成 %t", name, want)
}

func waitSignal(t *testing.T, ch <-chan *dbus.Signal, name string) *dbus.Signal {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case sig := <-ch:
			if sig != nil && sig.Name == name {
				return sig
			}
		case <-deadline:
			t.Fatalf("等待信号 %s 超时", name)
			return nil
		}
	}
}

func waitNoSignal(t *testing.T, ch <-chan *dbus.Signal, d time.Duration) {
	t.Helper()
	select {
	case sig := <-ch:
		t.Fatalf("不应收到信号，却收到 %s: %#v", sig.Name, sig.Body)
	case <-time.After(d):
	}
}

func prop(t *testing.T, obj *dbus.Object, iface, name string) dbus.Variant {
	t.Helper()
	v, err := obj.GetProperty(iface + "." + name)
	if err != nil {
		t.Fatalf("读取属性 %s.%s: %v", iface, name, err)
	}
	return v
}

func expectRequest(t *testing.T, ch <-chan Request, want RequestKind) Request {
	t.Helper()
	select {
	case req := <-ch:
		if req.Kind != want {
			t.Fatalf("收到动作 %v，期望 %v", req.Kind, want)
		}
		return req
	case <-time.After(2 * time.Second):
		t.Fatalf("等待动作 %v 超时", want)
		return Request{}
	}
}

func TestMPRISEndToEnd(t *testing.T) {
	addr := startTestBus(t)
	var pos atomic.Int64
	cfg := Config{
		Identity:     "kgo-tui test",
		DesktopEntry: "kgo-tui",
		Position:     func() time.Duration { return time.Duration(pos.Load()) },
	}
	svc, err := Start(context.Background(), cfg, WithAddress(addr))
	if err != nil {
		t.Fatalf("启动桌面服务: %v", err)
	}

	client, err := dbus.Connect(addr)
	if err != nil {
		t.Fatalf("连接私有总线: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	waitNameOwner(t, client, svc.Name(), true)
	obj, ok := client.Object(svc.Name(), ObjectPath).(*dbus.Object)
	if !ok {
		t.Fatal("无法构造 D-Bus 对象代理")
	}

	// Root 与 Player 的初始属性。
	if got := prop(t, obj, rootIface, "Identity").Value().(string); got != "kgo-tui test" {
		t.Fatalf("Identity=%q", got)
	}
	if got := prop(t, obj, rootIface, "DesktopEntry").Value().(string); got != "kgo-tui" {
		t.Fatalf("DesktopEntry=%q", got)
	}
	if got := prop(t, obj, rootIface, "CanQuit").Value().(bool); !got {
		t.Fatal("CanQuit 应为 true")
	}
	if got := prop(t, obj, rootIface, "CanRaise").Value().(bool); got {
		t.Fatal("CanRaise 应为 false")
	}
	if schemas, ok := prop(t, obj, rootIface, "SupportedUriSchemes").Value().([]string); !ok || len(schemas) != 0 {
		t.Fatalf("SupportedUriSchemes=%#v", prop(t, obj, rootIface, "SupportedUriSchemes").Value())
	}
	if got := prop(t, obj, playerIface, "PlaybackStatus").Value().(string); got != "Stopped" {
		t.Fatalf("初始 PlaybackStatus=%q", got)
	}
	if got := prop(t, obj, playerIface, "CanControl").Value().(bool); !got {
		t.Fatal("CanControl 应为 true")
	}
	if got := prop(t, obj, playerIface, "LoopStatus").Value().(string); got != "None" {
		t.Fatalf("LoopStatus=%q", got)
	}
	if got := prop(t, obj, playerIface, "Rate").Value().(float64); got != 1.0 {
		t.Fatalf("Rate=%v", got)
	}
	if got := prop(t, obj, playerIface, "Position").Value().(int64); got != 0 {
		t.Fatalf("初始 Position=%d", got)
	}

	// 订阅信号。
	if err := client.AddMatchSignal(
		dbus.WithMatchObjectPath(ObjectPath),
		dbus.WithMatchInterface(propsIface),
	); err != nil {
		t.Fatalf("订阅 PropertiesChanged: %v", err)
	}
	if err := client.AddMatchSignal(
		dbus.WithMatchObjectPath(ObjectPath),
		dbus.WithMatchInterface(playerIface),
		dbus.WithMatchMember("Seeked"),
	); err != nil {
		t.Fatalf("订阅 Seeked: %v", err)
	}
	signals := make(chan *dbus.Signal, 64)
	client.Signal(signals)

	snap := Snapshot{
		HasTrack: true,
		Track: Track{
			ID:       "abc123",
			Title:    "测试歌曲",
			Artists:  []string{"歌手甲", "歌手乙"},
			Album:    "测试专辑",
			Duration: 200 * time.Second,
		},
		State:    StatePlaying,
		Position: 0,
		Volume:   0.5,
		Shuffle:  true,
		CanNext:  true,
		CanPrev:  true,
		CanSeek:  true,
	}
	svc.Publish(snap)

	if got := prop(t, obj, playerIface, "PlaybackStatus").Value().(string); got != "Playing" {
		t.Fatalf("PlaybackStatus=%q", got)
	}
	md, ok := prop(t, obj, playerIface, "Metadata").Value().(map[string]dbus.Variant)
	if !ok {
		t.Fatal("Metadata 不是 a{sv}")
	}
	if got := md["mpris:length"].Value().(int64); got != 200000000 {
		t.Fatalf("mpris:length=%d", got)
	}
	if got := md["xesam:title"].Value().(string); got != "测试歌曲" {
		t.Fatalf("xesam:title=%q", got)
	}
	// 第一轮 Publish 的 PropertiesChanged 先收掉，后续断言只针对新变化。
	waitSignal(t, signals, propsIface+".PropertiesChanged")

	// 音量变化应触发 PropertiesChanged。
	snap.Volume = 0.7
	svc.Publish(snap)
	sig := waitSignal(t, signals, propsIface+".PropertiesChanged")
	changed := sig.Body[1].(map[string]dbus.Variant)
	if got := changed["Volume"].Value().(float64); got != 0.7 {
		t.Fatalf("PropertiesChanged Volume=%v", got)
	}
	if _, has := changed["Position"]; has {
		t.Fatal("PropertiesChanged 不应包含 Position")
	}

	// Position getter 直接读注入函数；位置变化不发信号。
	pos.Store(int64(42 * time.Second))
	if got := prop(t, obj, playerIface, "Position").Value().(int64); got != 42000000 {
		t.Fatalf("Position=%d", got)
	}
	snap.Position = 42 * time.Second
	svc.Publish(snap)
	waitNoSignal(t, signals, 250*time.Millisecond)

	// SeekSeq 递增触发 Seeked(Position)。
	snap.SeekSeq++
	svc.Publish(snap)
	seeked := waitSignal(t, signals, playerIface+".Seeked")
	if got := seeked.Body[0].(int64); got != 42000000 {
		t.Fatalf("Seeked=%d", got)
	}

	// 方法调用映射为 Request。
	if call := obj.Call(playerIface+".PlayPause", 0); call.Err != nil {
		t.Fatalf("PlayPause: %v", call.Err)
	}
	expectRequest(t, svc.Requests(), PlayPause)

	if call := obj.Call(playerIface+".Seek", 0, int64(5*time.Second/time.Microsecond)); call.Err != nil {
		t.Fatalf("Seek: %v", call.Err)
	}
	req := expectRequest(t, svc.Requests(), Seek)
	if req.Offset != 5*time.Second {
		t.Fatalf("Seek offset=%v", req.Offset)
	}

	if call := obj.Call(playerIface+".SetPosition", 0,
		trackPath("abc123"), int64(30*time.Second/time.Microsecond)); call.Err != nil {
		t.Fatalf("SetPosition: %v", call.Err)
	}
	req = expectRequest(t, svc.Requests(), SetPosition)
	if req.Position != 30*time.Second {
		t.Fatalf("SetPosition position=%v", req.Position)
	}

	// 过期 trackid 的 SetPosition 被忽略。
	if call := obj.Call(playerIface+".SetPosition", 0,
		trackPath("stale"), int64(10*time.Second/time.Microsecond)); call.Err != nil {
		t.Fatalf("SetPosition stale: %v", call.Err)
	}
	waitNoRequest(t, svc.Requests(), 200*time.Millisecond)

	// 请求队列满时丢弃而不是阻塞分发 goroutine。
	for i := 0; i < requestBuffer+8; i++ {
		if call := obj.Call(playerIface+".Play", 0); call.Err != nil {
			t.Fatalf("Play: %v", call.Err)
		}
	}
	drained := 0
	for len(svc.Requests()) > 0 {
		<-svc.Requests()
		drained++
	}
	if drained > requestBuffer {
		t.Fatalf("队列长度 %d 超过容量 %d", drained, requestBuffer)
	}
	if drained == 0 {
		t.Fatal("队列应有请求")
	}

	// Close 后名字释放，可重新启动。
	if err := svc.Close(); err != nil {
		t.Fatalf("关闭桌面服务: %v", err)
	}
	waitNameOwner(t, client, svc.Name(), false)

	svc2, err := Start(context.Background(), cfg, WithAddress(addr))
	if err != nil {
		t.Fatalf("重新启动桌面服务: %v", err)
	}
	if svc2.Name() != svc.Name() {
		t.Fatalf("重新启动拿到的名字 %q，期望 %q", svc2.Name(), svc.Name())
	}
	if err := svc2.Close(); err != nil {
		t.Fatalf("关闭第二个桌面服务: %v", err)
	}
}

func waitNoRequest(t *testing.T, ch <-chan Request, d time.Duration) {
	t.Helper()
	select {
	case req := <-ch:
		t.Fatalf("不应收到动作，却收到 %v", req.Kind)
	case <-time.After(d):
	}
}

func TestStartWithoutBus(t *testing.T) {
	addr := "unix:path=" + filepath.Join(t.TempDir(), "missing-session-bus")
	if _, err := Start(context.Background(), Config{}, WithAddress(addr)); err == nil {
		t.Fatal("连接不存在的总线应返回错误，以便调用方静默降级")
	}
}

func TestNilServiceClose(t *testing.T) {
	var svc *Service
	if err := svc.Close(); err != nil {
		t.Fatalf("nil Service.Close 应为 no-op: %v", err)
	}
	if svc.Name() != "" {
		t.Fatal("nil Service.Name 应为空")
	}
}
