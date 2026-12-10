// Package desktop 把播放器能力面暴露为 MPRIS（org.mpris.MediaPlayer2）。
//
// 依赖方向：本包只依赖标准库与 github.com/godbus/dbus/v5，不 import
// internal/tui、internal/player、internal/kugou。位置通过注入的
// func() time.Duration 读取；播放状态与曲目由调用方通过 Publish 写入
// 不可变快照。D-Bus 的方法与属性 getter 绝不触碰 UI 状态。
package desktop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	// DefaultName 是 MPRIS 规范要求的总线名前缀；多实例时追加 .instance<pid>。
	DefaultName = "org.mpris.MediaPlayer2.kgo-tui"
	// ObjectPath 是所有 MPRIS 播放器共用的对象路径。
	ObjectPath = dbus.ObjectPath("/org/mpris/MediaPlayer2")

	rootIface       = "org.mpris.MediaPlayer2"
	playerIface     = "org.mpris.MediaPlayer2.Player"
	propsIface      = "org.freedesktop.DBus.Properties"
	introspectIface = "org.freedesktop.DBus.Introspectable"

	requestBuffer = 16
)

// State 是播放状态，取值顺序与 internal/player.Status 一致，便于 cmd 直接映射；
// 本包不 import player，以免依赖方向反转。
type State int

const (
	StateIdle State = iota
	StateLoading
	StatePlaying
	StatePaused
	StateStalled
	StateError
)

// Status 是 MPRIS 规定的三态。
type Status string

const (
	StatusStopped Status = "Stopped"
	StatusPaused  Status = "Paused"
	StatusPlaying Status = "Playing"
)

// Track 是可公开给桌面环境的曲目元数据；不含 URL、token、手机号。
type Track struct {
	ID       string // 曲目 hash；用于派生 mpris:trackid
	Title    string
	Artists  []string
	Album    string
	Duration time.Duration
}

// Snapshot 是 TUI 发布给桌面集成的只读快照。
type Snapshot struct {
	HasTrack bool
	Track    Track
	State    State
	Position time.Duration // 发布时刻的位置，仅用于 Seeked 判定
	Volume   float64       // 0..1
	Shuffle  bool
	CanNext  bool
	CanPrev  bool
	CanSeek  bool
	SeekSeq  uint64 // 每次显式 seek 递增；desktop 据此发 Seeked
}

// PlaybackStatus 按 docs/desktop-integration.md §3.2 的表把内部状态映射为三态。
func (s Snapshot) PlaybackStatus() Status {
	if !s.HasTrack {
		return StatusStopped
	}
	switch s.State {
	case StatePlaying, StateLoading, StateStalled:
		return StatusPlaying
	case StatePaused, StateError:
		return StatusPaused
	default:
		return StatusStopped
	}
}

// RequestKind 是桌面端发来的动作类型。
type RequestKind int

const (
	Play RequestKind = iota
	Pause
	PlayPause
	Stop
	Next
	Prev
	Seek        // Offset 为相对量
	SetPosition // Position 为绝对量，TrackID 用于丢弃过期调用
	SetVolume
	SetShuffle
	Quit
)

// String 返回动作的中文名，供日志使用。
func (k RequestKind) String() string {
	switch k {
	case Play:
		return "播放"
	case Pause:
		return "暂停"
	case PlayPause:
		return "播放/暂停"
	case Stop:
		return "停止"
	case Next:
		return "下一首"
	case Prev:
		return "上一首"
	case Seek:
		return "跳转"
	case SetPosition:
		return "定位"
	case SetVolume:
		return "音量"
	case SetShuffle:
		return "随机"
	case Quit:
		return "退出"
	default:
		return "未知"
	}
}

// Request 是桌面端动作；由 cmd 消费并转换为 UI 动作。
type Request struct {
	Kind     RequestKind
	TrackID  string
	Offset   time.Duration
	Position time.Duration
	Volume   float64
	Shuffle  bool
}

// Logger 只用于诊断，不允许写敏感信息。
type Logger interface {
	Printf(format string, args ...any)
}

// Config 是桌面服务的构造参数。
type Config struct {
	// Name 是请求的总线名；默认 DefaultName。被占用时自动退到 .instance<pid>。
	Name string
	// Identity 是 org.mpris.MediaPlayer2.Identity。
	Identity string
	// DesktopEntry 是 .desktop 文件名；未安装时留空。
	DesktopEntry string
	// Position 是轻量位置读取函数，直接指向 player.Playback.Position。
	// 为空时回退到快照里的位置。
	Position func() time.Duration
	Logger   Logger

	address string // 仅测试注入，不走全局 DBUS_SESSION_BUS_ADDRESS
}

func (c Config) withDefaults() Config {
	if c.Name == "" {
		c.Name = DefaultName
	}
	if c.Identity == "" {
		c.Identity = "kgo-tui"
	}
	return c
}

// Option 是测试与装配用的可选参数。
type Option func(*Config)

// WithAddress 让服务连接指定地址而不是全局会话总线，测试用私有 dbus-daemon。
func WithAddress(addr string) Option {
	return func(c *Config) {
		if addr != "" {
			c.address = addr
		}
	}
}

// WithLogger 注入诊断日志。
func WithLogger(l Logger) Option {
	return func(c *Config) { c.Logger = l }
}

// Service 是一次 MPRIS 导出；Close 幂等，未成功启动时 Close 是 no-op。
type Service struct {
	cfg  Config
	conn *dbus.Conn
	name string

	reqs   chan Request
	wake   chan struct{}
	done   chan struct{}
	cancel context.CancelFunc

	mu          sync.Mutex
	snap        Snapshot
	lastValues  map[string]dbus.Variant
	lastSeekSeq uint64
	closed      bool

	wg        sync.WaitGroup
	closeOnce sync.Once
}

// Start 连接总线、导出 Root/Player 接口并请求总线名。任何失败都返回错误，
// 调用方据此静默降级；Start 成功后由调用方负责 Close。
func Start(ctx context.Context, cfg Config, opts ...Option) (*Service, error) {
	cfg = cfg.withDefaults()
	for _, opt := range opts {
		opt(&cfg)
	}

	runCtx, cancel := context.WithCancel(ctx)
	s := &Service{
		cfg:    cfg,
		reqs:   make(chan Request, requestBuffer),
		wake:   make(chan struct{}, 1),
		done:   make(chan struct{}),
		cancel: cancel,
		snap:   Snapshot{Volume: 1},
	}
	s.lastValues = propertyValues(s.snap)

	if err := s.connect(); err != nil {
		cancel()
		return nil, err
	}
	if err := s.export(); err != nil {
		_ = s.conn.Close()
		cancel()
		return nil, err
	}
	if err := s.requestName(); err != nil {
		_ = s.conn.Close()
		cancel()
		return nil, err
	}

	s.wg.Add(1)
	go s.emitLoop(runCtx)

	if cfg.Logger != nil {
		cfg.Logger.Printf("桌面集成: MPRIS 已注册为 %s", s.name)
	}
	return s, nil
}

func (s *Service) connect() error {
	if s.cfg.address != "" {
		conn, err := dbus.Connect(s.cfg.address)
		if err != nil {
			return fmt.Errorf("连接 D-Bus %s: %w", s.cfg.address, err)
		}
		s.conn = conn
		return nil
	}
	conn, err := connectSessionBus()
	if err != nil {
		return err
	}
	s.conn = conn
	return nil
}

// connectSessionBus 只使用已有的会话总线，不触发 dbus-launch/autolaunch；
// SSH/纯 TTY 环境下没有总线时直接返回错误，由调用方静默降级。
func connectSessionBus() (*dbus.Conn, error) {
	if addr := os.Getenv("DBUS_SESSION_BUS_ADDRESS"); addr != "" && addr != "autolaunch:" {
		conn, err := dbus.Connect(addr)
		if err != nil {
			return nil, fmt.Errorf("连接会话总线: %w", err)
		}
		return conn, nil
	}
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		sock := filepath.Join(dir, "bus")
		if _, err := os.Stat(sock); err == nil {
			conn, err := dbus.Connect("unix:path=" + sock)
			if err != nil {
				return nil, fmt.Errorf("连接会话总线 %s: %w", sock, err)
			}
			return conn, nil
		}
	}
	return nil, errors.New("未找到 D-Bus 会话总线")
}

func (s *Service) export() error {
	if err := s.conn.Export(rootObject{s}, ObjectPath, rootIface); err != nil {
		return fmt.Errorf("导出 Root 接口: %w", err)
	}
	if err := s.conn.ExportWithMap(playerObject{s}, map[string]string{"SeekOffset": "Seek"}, ObjectPath, playerIface); err != nil {
		return fmt.Errorf("导出 Player 接口: %w", err)
	}
	if err := s.conn.Export(propertiesObject{s}, ObjectPath, propsIface); err != nil {
		return fmt.Errorf("导出 Properties 接口: %w", err)
	}
	if err := s.conn.Export(introspectObject{}, ObjectPath, introspectIface); err != nil {
		return fmt.Errorf("导出 Introspectable 接口: %w", err)
	}
	return nil
}

func (s *Service) requestName() error {
	reply, err := s.conn.RequestName(s.cfg.Name, dbus.NameFlagDoNotQueue)
	if err == nil && (reply == dbus.RequestNameReplyPrimaryOwner || reply == dbus.RequestNameReplyAlreadyOwner) {
		s.name = s.cfg.Name
		return nil
	}
	fallback := fmt.Sprintf("%s.instance%d", s.cfg.Name, os.Getpid())
	reply, err = s.conn.RequestName(fallback, dbus.NameFlagDoNotQueue)
	if err != nil {
		return fmt.Errorf("请求总线名 %s: %w", fallback, err)
	}
	if reply != dbus.RequestNameReplyPrimaryOwner && reply != dbus.RequestNameReplyAlreadyOwner {
		return fmt.Errorf("请求总线名 %s 失败: %v", fallback, reply)
	}
	s.name = fallback
	return nil
}

// Name 返回实际拿到的总线名，供测试与日志使用。
func (s *Service) Name() string {
	if s == nil {
		return ""
	}
	return s.name
}

// Requests 返回桌面动作，容量固定；满了以后新动作被丢弃而不是阻塞分发 goroutine。
func (s *Service) Requests() <-chan Request {
	if s == nil {
		ch := make(chan Request)
		close(ch)
		return ch
	}
	return s.reqs
}

// Publish 只做内存复制与加锁，纯常数时间，可在 UI 帧循环里调用。
func (s *Service) Publish(snap Snapshot) {
	if s == nil {
		return
	}
	snap = normalizeSnapshot(snap)

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.snap = snap
	s.mu.Unlock()

	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func normalizeSnapshot(s Snapshot) Snapshot {
	s.Track.Artists = append([]string(nil), s.Track.Artists...)
	s.Volume = clampVolume(s.Volume)
	if s.Position < 0 {
		s.Position = 0
	}
	if s.Track.Duration > 0 && s.Position > s.Track.Duration {
		s.Position = s.Track.Duration
	}
	if !s.HasTrack {
		s.Track = Track{}
	}
	return s
}

// enqueue 是非阻塞投递；channel 满时丢弃并记一条日志。
func (s *Service) enqueue(req Request) {
	s.mu.Lock()
	closed := s.closed
	if !closed {
		select {
		case s.reqs <- req:
		default:
			if s.cfg.Logger != nil {
				s.mu.Unlock()
				s.cfg.Logger.Printf("桌面动作 %s 队列已满，已丢弃", req.Kind)
				return
			}
		}
	}
	s.mu.Unlock()
}

func (s *Service) logf(format string, args ...any) {
	if s.cfg.Logger != nil {
		s.cfg.Logger.Printf(format, args...)
	}
}

func (s *Service) snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snap
}

// position 读取注入的 Playback.Position（无锁原子读），并 clamp 到曲目时长。
func (s *Service) position() time.Duration {
	s.mu.Lock()
	pos, dur := s.snap.Position, s.snap.Track.Duration
	s.mu.Unlock()
	if s.cfg.Position != nil {
		pos = s.cfg.Position()
	}
	return clampPosition(pos, dur)
}

func (s *Service) emitLoop(ctx context.Context) {
	defer s.wg.Done()
	for {
		for s.flush() {
			// 合并期间连续 Publish 的多批变化，直到没有新值。
		}
		select {
		case <-ctx.Done():
			return
		case <-s.done:
			return
		case <-s.wake:
		}
	}
}

// flush 比较快照与上次已发送的值，发 PropertiesChanged 与 Seeked。
// 返回是否发出了任何信号。
func (s *Service) flush() bool {
	s.mu.Lock()
	snap := s.snap
	last := s.lastValues
	lastSeq := s.lastSeekSeq
	s.mu.Unlock()

	cur := propertyValues(snap)
	changed := make(map[string]dbus.Variant)
	for name, value := range cur {
		if old, ok := last[name]; !ok || !reflect.DeepEqual(old, value) {
			changed[name] = value
		}
	}
	seeked := snap.SeekSeq != lastSeq
	if len(changed) == 0 && !seeked {
		return false
	}

	if len(changed) > 0 {
		if err := s.conn.Emit(ObjectPath, propsIface+".PropertiesChanged", playerIface, changed, []string{}); err != nil && !errors.Is(err, dbus.ErrClosed) {
			s.logf("发送 PropertiesChanged 失败: %v", err)
		}
	}
	if seeked {
		if err := s.conn.Emit(ObjectPath, playerIface+".Seeked", durationMicros(snap.Position)); err != nil && !errors.Is(err, dbus.ErrClosed) {
			s.logf("发送 Seeked 失败: %v", err)
		}
	}

	s.mu.Lock()
	s.lastValues = cur
	s.lastSeekSeq = snap.SeekSeq
	s.mu.Unlock()
	return true
}

// Close 取消后台 goroutine、关闭请求队列、释放总线名并关闭连接；可重复调用。
func (s *Service) Close() error {
	if s == nil {
		return nil
	}
	var err error
	s.closeOnce.Do(func() {
		s.cancel()
		close(s.done)

		s.mu.Lock()
		s.closed = true
		close(s.reqs)
		s.mu.Unlock()

		s.wg.Wait()

		if s.name != "" {
			if _, relErr := s.conn.ReleaseName(s.name); relErr != nil {
				s.logf("释放总线名失败: %v", relErr)
			}
		}
		if closeErr := s.conn.Close(); closeErr != nil {
			err = closeErr
		}
		if s.cfg.Logger != nil {
			s.cfg.Logger.Printf("桌面集成: 已关闭 %s", s.name)
		}
	})
	return err
}
