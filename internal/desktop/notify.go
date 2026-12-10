package desktop

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	notificationsBusName = "org.freedesktop.Notifications"
	notificationsPath    = dbus.ObjectPath("/org/freedesktop/Notifications")
	notificationsIface   = "org.freedesktop.Notifications"

	notificationAppName = "kgo-tui"
	notificationIcon    = "kgo-tui"

	// notificationTimeout 是通知在服务端的展示时长（毫秒）。
	notificationTimeout = int32(5000)
	// notificationDedupe 内同摘要只发一次，避免播放错误每帧重复弹窗。
	notificationDedupe = 5 * time.Second
	// notificationCallTimeout 防止通知服务无响应时 worker 卡死。
	notificationCallTimeout = 2 * time.Second
	notificationQueueSize   = 16
)

// Urgency 对应通知规范的 urgency hint（0=低、1=普通、2=紧急）。
type Urgency byte

const (
	UrgencyLow Urgency = iota
	UrgencyNormal
	UrgencyCritical
)

// Notification 是已脱敏的通知内容；Body 不含 URL、token 或原始 error。
type Notification struct {
	Summary string
	Body    string
	Urgency Urgency
	Timeout time.Duration // 0 使用默认 5 秒
}

// TrackNotification 把曲目元数据映射成「正在播放」通知。
// 空标题/歌手/专辑会安全拼接，不产生悬空分隔符。
func TrackNotification(t Track) Notification {
	body := strings.TrimSpace(t.Title)
	if artists := joinArtists(t.Artists); artists != "" {
		if body == "" {
			body = artists
		} else {
			body += " — " + artists
		}
	}
	if album := strings.TrimSpace(t.Album); album != "" {
		if body == "" {
			body = album
		} else {
			body += " · " + album
		}
	}
	return Notification{
		Summary: "正在播放",
		Body:    body,
		Urgency: UrgencyNormal,
		Timeout: notificationTimeoutDuration(),
	}
}

// PlaybackErrorNotification 把已翻译的中文原因映射成错误通知。
// 原因里的原始错误、URL 与 token 必须由调用方提前去掉。
func PlaybackErrorNotification(reason string) Notification {
	body := strings.TrimSpace(reason)
	if body == "" {
		body = "请检查网络或版权后重试"
	}
	return Notification{
		Summary: "kgo-tui 播放失败",
		Body:    body,
		Urgency: UrgencyCritical,
		Timeout: notificationTimeoutDuration(),
	}
}

func notificationTimeoutDuration() time.Duration {
	return time.Duration(notificationTimeout) * time.Millisecond
}

// joinArtists 用「 / 」连接多位歌手，并跳过空白项。
func joinArtists(artists []string) string {
	var parts []string
	for _, a := range artists {
		if a = strings.TrimSpace(a); a != "" {
			parts = append(parts, a)
		}
	}
	return strings.Join(parts, " / ")
}

// NotifierOption 只用于通知客户端；与 MPRIS 的 Option 分开，避免把服务参数
// 误传给通知客户端。
type NotifierOption func(*notifierConfig)

type notifierConfig struct {
	address string
	logger  Logger
}

// WithNotifierAddress 让通知客户端连接指定地址，测试用私有 dbus-daemon。
func WithNotifierAddress(addr string) NotifierOption {
	return func(c *notifierConfig) {
		if addr != "" {
			c.address = addr
		}
	}
}

// WithNotifierLogger 注入诊断日志。
func WithNotifierLogger(l Logger) NotifierOption {
	return func(c *notifierConfig) { c.logger = l }
}

// Notifier 是 org.freedesktop.Notifications 的最小客户端。
// Notify 只入队，D-Bus 调用在独立 worker 里串行执行，不阻塞 UI。
type Notifier struct {
	conn *dbus.Conn
	cfg  notifierConfig

	queue chan Notification
	ctx   context.Context
	stop  context.CancelFunc
	wg    sync.WaitGroup

	mu       sync.Mutex
	disabled bool
	lastID   map[string]uint32
	lastSent map[string]time.Time
	now      func() time.Time

	closeOnce sync.Once
}

// StartNotifier 连接总线并确认通知服务存在；无总线或服务不在时返回错误，
// 调用方静默降级即可。成功后由调用方负责 Close。
func StartNotifier(ctx context.Context, opts ...NotifierOption) (*Notifier, error) {
	cfg := notifierConfig{}
	for _, opt := range opts {
		opt(&cfg)
	}

	conn, err := connectNotifierBus(cfg.address)
	if err != nil {
		return nil, err
	}
	var owner bool
	if err := conn.BusObject().Call("org.freedesktop.DBus.NameHasOwner", 0, notificationsBusName).Store(&owner); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("查询通知服务 %s: %w", notificationsBusName, err)
	}
	if !owner {
		_ = conn.Close()
		return nil, fmt.Errorf("通知服务 %s 不在总线上", notificationsBusName)
	}

	runCtx, cancel := context.WithCancel(ctx)
	n := &Notifier{
		conn:     conn,
		cfg:      cfg,
		queue:    make(chan Notification, notificationQueueSize),
		ctx:      runCtx,
		stop:     cancel,
		lastID:   make(map[string]uint32),
		lastSent: make(map[string]time.Time),
		now:      time.Now,
	}
	n.wg.Add(1)
	go n.loop()
	return n, nil
}

func connectNotifierBus(addr string) (*dbus.Conn, error) {
	if addr != "" {
		conn, err := dbus.Connect(addr)
		if err != nil {
			return nil, fmt.Errorf("连接 D-Bus %s: %w", addr, err)
		}
		return conn, nil
	}
	return connectSessionBus()
}

// Notify 非阻塞投递；队列满或已禁用时直接丢弃。相同摘要 5 秒内由 worker 去重。
func (n *Notifier) Notify(ev Notification) {
	if n == nil {
		return
	}
	select {
	case n.queue <- ev:
	default:
		n.logf("通知 %q 队列已满，已丢弃", ev.Summary)
	}
}

func (n *Notifier) loop() {
	defer n.wg.Done()
	for {
		select {
		case <-n.ctx.Done():
			return
		case ev := <-n.queue:
			n.send(ev)
		}
	}
}

func (n *Notifier) send(ev Notification) {
	summary := strings.TrimSpace(ev.Summary)
	if summary == "" || strings.TrimSpace(ev.Body) == "" {
		return
	}

	n.mu.Lock()
	if n.disabled {
		n.mu.Unlock()
		return
	}
	now := n.now()
	if last, ok := n.lastSent[summary]; ok && now.Sub(last) < notificationDedupe {
		n.mu.Unlock()
		return
	}
	replaces := n.lastID[summary]
	n.mu.Unlock()

	timeout := notificationTimeout
	if ev.Timeout > 0 {
		timeout = int32(ev.Timeout / time.Millisecond)
	}
	hints := map[string]dbus.Variant{
		"urgency":       dbus.MakeVariant(byte(ev.Urgency)),
		"desktop-entry": dbus.MakeVariant(notificationAppName),
	}

	ctx, cancel := context.WithTimeout(n.ctx, notificationCallTimeout)
	defer cancel()

	var id uint32
	err := n.conn.Object(notificationsBusName, notificationsPath).CallWithContext(
		ctx, notificationsIface+".Notify", 0,
		notificationAppName, replaces, notificationIcon,
		summary, ev.Body, []string{}, hints, timeout,
	).Store(&id)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, dbus.ErrClosed) {
			return
		}
		// 首次失败（服务消失/权限拒绝）后本进程内禁用，只记一次日志。
		n.mu.Lock()
		n.disabled = true
		n.mu.Unlock()
		n.logf("发送桌面通知失败，已禁用通知: %v", err)
		return
	}

	n.mu.Lock()
	n.lastSent[summary] = now
	n.lastID[summary] = id
	n.mu.Unlock()
}

func (n *Notifier) logf(format string, args ...any) {
	if n.cfg.logger != nil {
		n.cfg.logger.Printf(format, args...)
	}
}

// Close 取消 worker、等待在途通知退出并关闭连接；可重复调用。
func (n *Notifier) Close() error {
	if n == nil {
		return nil
	}
	var err error
	n.closeOnce.Do(func() {
		n.stop()
		n.wg.Wait()
		if n.conn != nil {
			if closeErr := n.conn.Close(); closeErr != nil {
				err = closeErr
			}
		}
	})
	return err
}
