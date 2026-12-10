package desktop

import (
	"context"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

type testLogger struct{ t *testing.T }

func (l testLogger) Printf(format string, args ...any) { l.t.Logf(format, args...) }

type receivedNotification struct {
	appName      string
	replacesID   uint32
	appIcon      string
	summary      string
	body         string
	actions      []string
	hints        map[string]dbus.Variant
	expireMillis int32
}

type mockNotifications struct {
	calls chan receivedNotification
	next  uint32
}

func (m *mockNotifications) Notify(appName string, replacesID uint32, appIcon, summary, body string, actions []string, hints map[string]dbus.Variant, expireMillis int32) (uint32, *dbus.Error) {
	m.next++
	m.calls <- receivedNotification{
		appName:      appName,
		replacesID:   replacesID,
		appIcon:      appIcon,
		summary:      summary,
		body:         body,
		actions:      actions,
		hints:        hints,
		expireMillis: expireMillis,
	}
	return m.next, nil
}

func startMockNotificationService(t *testing.T, addr string) (*dbus.Conn, *mockNotifications) {
	t.Helper()
	conn, err := dbus.Connect(addr)
	if err != nil {
		t.Fatalf("连接测试总线: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	mock := &mockNotifications{calls: make(chan receivedNotification, 8)}
	if err := conn.Export(mock, notificationsPath, notificationsIface); err != nil {
		t.Fatalf("导出通知服务: %v", err)
	}
	reply, err := conn.RequestName(notificationsBusName, dbus.NameFlagDoNotQueue)
	if err != nil {
		t.Fatalf("请求通知服务总线名: %v", err)
	}
	if reply != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("通知服务总线名被占用: %v", reply)
	}
	return conn, mock
}

func waitNotification(t *testing.T, ch <-chan receivedNotification) receivedNotification {
	t.Helper()
	select {
	case got := <-ch:
		return got
	case <-time.After(3 * time.Second):
		t.Fatal("等待通知超时")
		return receivedNotification{}
	}
}

func TestNotifierAgainstMockService(t *testing.T) {
	addr := startTestBus(t)
	_, mock := startMockNotificationService(t, addr)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	n, err := StartNotifier(ctx, WithNotifierAddress(addr), WithNotifierLogger(testLogger{t}))
	if err != nil {
		t.Fatalf("StartNotifier: %v", err)
	}
	defer func() {
		if err := n.Close(); err != nil {
			t.Errorf("Notifier.Close: %v", err)
		}
	}()

	track := Track{ID: "hash1", Title: "晴天", Artists: []string{"周杰伦"}, Album: "叶惠美"}
	n.Notify(TrackNotification(track))
	got := waitNotification(t, mock.calls)
	if got.appName != "kgo-tui" {
		t.Errorf("app_name = %q", got.appName)
	}
	if got.summary != "正在播放" {
		t.Errorf("summary = %q", got.summary)
	}
	if got.body != "晴天 — 周杰伦 · 叶惠美" {
		t.Errorf("body = %q", got.body)
	}
	if got.appIcon != "kgo-tui" {
		t.Errorf("app_icon = %q", got.appIcon)
	}
	if got.expireMillis != 5000 {
		t.Errorf("timeout = %d", got.expireMillis)
	}
	if len(got.actions) != 0 {
		t.Errorf("actions = %v", got.actions)
	}
	if u := got.hints["urgency"]; u.Value() != byte(UrgencyNormal) {
		t.Errorf("urgency = %#v", u.Value())
	}
	if got.replacesID != 0 {
		t.Errorf("首次通知 replaces_id = %d, want 0", got.replacesID)
	}

	// 相同摘要 5 秒内只发一次。
	n.Notify(TrackNotification(track))
	select {
	case dup := <-mock.calls:
		t.Fatalf("5 秒内重复通知不应再次发送: %+v", dup)
	case <-time.After(300 * time.Millisecond):
	}

	// 不同摘要（错误通知）不受切歌去重影响，并复用各自的 replaces_id 命名空间。
	n.Notify(PlaybackErrorNotification("无版权"))
	errNote := waitNotification(t, mock.calls)
	if errNote.summary != "kgo-tui 播放失败" || errNote.body != "无版权" {
		t.Fatalf("错误通知字段: %+v", errNote)
	}
	if errNote.replacesID != 0 {
		t.Errorf("首次错误通知 replaces_id = %d, want 0", errNote.replacesID)
	}
	if u := errNote.hints["urgency"]; u.Value() != byte(UrgencyCritical) {
		t.Errorf("错误 urgency = %#v", u.Value())
	}
}

func TestStartNotifierWithoutService(t *testing.T) {
	addr := startTestBus(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	n, err := StartNotifier(ctx, WithNotifierAddress(addr), WithNotifierLogger(testLogger{t}))
	if err == nil {
		_ = n.Close()
		t.Fatal("没有通知服务时 StartNotifier 应返回错误")
	}
}

func TestStartNotifierWithoutBus(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	n, err := StartNotifier(ctx, WithNotifierAddress("unix:path=/nonexistent/kgo-tui-bus"))
	if err == nil {
		_ = n.Close()
		t.Fatal("总线不存在时应返回错误")
	}
}
