package main

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/desktop"
	"github.com/rinnki-L/kgo-tui/internal/kugou"
	"github.com/rinnki-L/kgo-tui/internal/player"
	"github.com/rinnki-L/kgo-tui/internal/tui"
)

// buildVersion 可由 -ldflags "-X main.buildVersion=v1.2.3" 注入，默认值保持不变；
// 与 tui.Version 的默认字符串一致。发布构建时两处都要更新。
var buildVersion = "0.1.0-dev"

// desktopLogger 把 desktop 的诊断日志接到应用日志，不写敏感信息。
type desktopLogger struct{ sink logSink }

func (l desktopLogger) Printf(format string, args ...any) {
	if l.sink != nil {
		l.sink.logf(format, args...)
	}
}

// desktopNotifier 是通知客户端的最小接口，便于测试注入假实现。
type desktopNotifier interface {
	Notify(desktop.Notification)
	Close() error
}

// desktopRuntime 持有 MPRIS 服务、通知客户端与桥接 goroutine；Close 幂等。
// 桌面端动作在这里落到现有 Playback 上；队列相关动作（下一首/上一首/随机/退出）
// 等待 TUI 的 DesktopPort 接线，当前只记录一次说明，不伪造行为。
type desktopRuntime struct {
	app       *app
	svc       *desktop.Service
	notifier  desktopNotifier
	notifyCfg desktop.NotificationConfig
	log       logSink
	ctx       context.Context
	stop      context.CancelFunc
	wg        sync.WaitGroup

	mu     sync.Mutex
	warned map[desktop.RequestKind]bool

	// TUI 桥接：program.Send 由 main 在 Program 创建后注入。未注入时丢弃请求并记日志。
	senderMu sync.Mutex
	sender   func(tea.Msg)

	// 通知状态：上次播放状态用于识别 Error 跃迁；最近曲目用于切歌判定与 MPRIS 元数据。
	stateMu     sync.Mutex
	lastStatus  player.Status
	statusSeen  bool
	track       desktop.Track
	hasTrack    bool
	lastTrackID string

	// TUI 最近发布的快照；follow 轮询时合并它，避免覆盖 TUI 的元数据与 SeekSeq。
	tuiMu   sync.Mutex
	tuiSnap *desktop.Snapshot

	// cmd 侧显式 seek 的序号与目标位置；TUI 接线后由 TUI 自己的 SeekSeq 取代。
	seekSeq atomic.Uint64
	seekPos atomic.Int64

	closeOnce sync.Once
}

// startDesktop 尝试启动 MPRIS；无会话总线、名字被占用或任何初始化错误都只记
// 一条警告并返回 nil，绝不影响 TUI 启动。KGO_DESKTOP=off 用于排障与 SSH/CI。
func startDesktop(a *app) *desktopRuntime {
	if a == nil || a.Playback == nil {
		return nil
	}
	if os.Getenv("KGO_DESKTOP") == "off" {
		a.Logger.logf("桌面集成: KGO_DESKTOP=off，已跳过")
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	cfg := desktop.Config{
		Identity:     "kgo-tui " + buildVersion,
		DesktopEntry: "kgo-tui",
		Position:     a.Playback.Position,
		Logger:       desktopLogger{sink: a.Logger},
	}
	rt := &desktopRuntime{
		app:    a,
		log:    a.Logger,
		ctx:    ctx,
		stop:   cancel,
		warned: make(map[desktop.RequestKind]bool),
	}

	notifyCfg, err := desktop.LoadNotificationConfig(desktopConfigPath(a))
	if err != nil {
		a.Logger.logf("警告: %s，使用默认通知设置", err)
	}
	if notifyCfg.EnableNotifications {
		notifier, nerr := desktop.StartNotifier(ctx, desktop.WithNotifierLogger(desktopLogger{sink: a.Logger}))
		if nerr != nil {
			a.Logger.logf("桌面通知不可用，已静默降级: %v", nerr)
		} else {
			rt.notifier = notifier
			rt.notifyCfg = notifyCfg
		}
	}

	svc, err := desktop.Start(ctx, cfg)
	if err != nil {
		a.Logger.logf("警告: 桌面集成不可用，已静默降级: %v", err)
	} else {
		rt.svc = svc
	}
	if rt.svc == nil && rt.notifier == nil {
		cancel()
		return nil
	}
	if rt.svc != nil {
		rt.wg.Add(1)
		go rt.bridge()
	}
	rt.wg.Add(1)
	go rt.follow()
	return rt
}

// desktopConfigPath 是通知开关文件；与 config.json 分开，避免旧版本整文件回写丢字段。
func desktopConfigPath(a *app) string {
	if a == nil || a.Paths.ConfigDir == "" {
		return ""
	}
	return filepath.Join(a.Paths.ConfigDir, "desktop.json")
}

// Publish 把 TUI 快照转给 MPRIS，并在曲目变化时按开关发切歌通知。
// 未就绪时只更新本地曲目记忆；全程只做内存写，不阻塞 UI。
func (rt *desktopRuntime) Publish(snap desktop.Snapshot) {
	if rt == nil {
		return
	}
	rt.rememberTrack(snap)
	rt.tuiMu.Lock()
	cp := snap
	cp.Track.Artists = append([]string(nil), snap.Track.Artists...)
	rt.tuiSnap = &cp
	rt.tuiMu.Unlock()
	if rt.svc != nil {
		rt.svc.Publish(snap)
	}
}

// desktopPortAdapter 把 tui.DesktopState 适配成 desktop.Snapshot 并交给运行时。
type desktopPortAdapter struct{ rt *desktopRuntime }

// Publish 实现 tui.DesktopPort；rt 未就绪时是 no-op。
func (a *desktopPortAdapter) Publish(s tui.DesktopState) {
	if a == nil || a.rt == nil {
		return
	}
	a.rt.Publish(snapshotFromTUI(s))
}

func snapshotFromTUI(s tui.DesktopState) desktop.Snapshot {
	return desktop.Snapshot{
		HasTrack: s.HasTrack,
		Track: desktop.Track{
			ID:       s.TrackID,
			Title:    s.Title,
			Artists:  append([]string(nil), s.Artists...),
			Album:    s.Album,
			Duration: s.Duration,
		},
		State:    desktopState(s.Status),
		Position: s.Position,
		Volume:   s.Volume,
		Shuffle:  s.Shuffle,
		CanNext:  s.CanNext,
		CanPrev:  s.CanPrev,
		CanSeek:  s.CanSeek,
		SeekSeq:  s.SeekSeq,
	}
}

// setSender 注入 program.Send；在 Program 创建后调用一次即可。
func (rt *desktopRuntime) setSender(fn func(tea.Msg)) {
	if rt == nil {
		return
	}
	rt.senderMu.Lock()
	rt.sender = fn
	rt.senderMu.Unlock()
}

func (rt *desktopRuntime) sendMsg(msg tea.Msg) bool {
	rt.senderMu.Lock()
	fn := rt.sender
	rt.senderMu.Unlock()
	if fn == nil {
		return false
	}
	fn(msg)
	return true
}

// desktopAction 把 desktop.Request 映射为 TUI 动作；队列相关动作不再直接改播放器。
func desktopAction(req desktop.Request) tui.DesktopActionMsg {
	msg := tui.DesktopActionMsg{
		TrackID:  req.TrackID,
		Offset:   req.Offset,
		Position: req.Position,
		Volume:   req.Volume,
		Shuffle:  req.Shuffle,
	}
	switch req.Kind {
	case desktop.Play:
		msg.Kind = tui.DesktopPlay
	case desktop.Pause:
		msg.Kind = tui.DesktopPause
	case desktop.PlayPause:
		msg.Kind = tui.DesktopPlayPause
	case desktop.Stop:
		msg.Kind = tui.DesktopStop
	case desktop.Next:
		msg.Kind = tui.DesktopNext
	case desktop.Prev:
		msg.Kind = tui.DesktopPrev
	case desktop.Seek:
		msg.Kind = tui.DesktopSeek
	case desktop.SetPosition:
		msg.Kind = tui.DesktopSetPosition
	case desktop.SetVolume:
		msg.Kind = tui.DesktopSetVolume
	case desktop.SetShuffle:
		msg.Kind = tui.DesktopSetShuffle
	case desktop.Quit:
		msg.Kind = tui.DesktopQuit
	}
	return msg
}

// rememberTrack 保存最近一次由 TUI 发布的曲目元数据，供 follow 的轮询快照复用。
// 只在曲目 ID 变化且已进入播放态时发切歌通知，默认关闭。
func (rt *desktopRuntime) rememberTrack(snap desktop.Snapshot) {
	if !snap.HasTrack {
		return
	}
	track := snap.Track
	track.Artists = append([]string(nil), track.Artists...)

	rt.stateMu.Lock()
	rt.track = track
	rt.hasTrack = true
	shouldNotify := track.ID != "" && track.ID != rt.lastTrackID && snap.State == desktop.StatePlaying
	if shouldNotify {
		rt.lastTrackID = track.ID
	}
	rt.stateMu.Unlock()

	if shouldNotify && rt.notifyCfg.NotifyTrackChange && rt.notifier != nil {
		rt.notifier.Notify(desktop.TrackNotification(track))
	}
}

func (rt *desktopRuntime) lastTUI() (desktop.Snapshot, bool) {
	rt.tuiMu.Lock()
	defer rt.tuiMu.Unlock()
	if rt.tuiSnap == nil {
		return desktop.Snapshot{}, false
	}
	snap := *rt.tuiSnap
	snap.Track.Artists = append([]string(nil), snap.Track.Artists...)
	return snap, true
}

func (rt *desktopRuntime) currentTrack() (desktop.Track, bool) {
	rt.stateMu.Lock()
	defer rt.stateMu.Unlock()
	t := rt.track
	t.Artists = append([]string(nil), t.Artists...)
	return t, rt.hasTrack
}

// follow 每 500ms 把 Playback 状态发布给 MPRIS。它只填播放器能提供的字段
// （状态/位置/时长/音量）；标题、歌手等元数据要等 TUI 的 DesktopPort 接线后
// 由 TUI 调用 Publish 补充。曲目未知时用空 ID，mpris:trackid 会落到 unknown。
func (rt *desktopRuntime) follow() {
	defer rt.wg.Done()
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-rt.ctx.Done():
			return
		case <-ticker.C:
			rt.publishPlayback()
		}
	}
}

// publishPlayback 读取一份 Playback 快照并发布；纯内存，不阻塞 UI。
func (rt *desktopRuntime) publishPlayback() {
	if rt == nil || rt.svc == nil || rt.app == nil || rt.app.Playback == nil {
		return
	}
	st := rt.app.Playback.State()
	rt.notifyPlayback(st)

	hasTrack := st.Duration > 0 || st.Status != player.StatusIdle
	track, _ := rt.currentTrack()
	track.Duration = st.Duration
	snap := desktop.Snapshot{
		HasTrack: hasTrack,
		Track:    track,
		State:    desktopState(st.Status),
		Position: st.Position,
		Volume:   st.Volume,
		CanSeek:  st.Duration > 0,
		SeekSeq:  rt.seekSeq.Load(),
	}
	if hasTrack {
		pos := time.Duration(rt.seekPos.Load())
		if rt.seekSeq.Load() > 0 {
			snap.Position = pos
		}
	}
	// 合并 TUI 最近快照：元数据、音量、随机、Can* 与 SeekSeq 以 TUI 为准。
	if ts, ok := rt.lastTUI(); ok {
		snap.HasTrack = ts.HasTrack
		if ts.HasTrack {
			snap.Track = ts.Track
			if st.Duration > 0 {
				snap.Track.Duration = st.Duration
			}
		}
		snap.Volume = ts.Volume
		snap.Shuffle = ts.Shuffle
		snap.CanNext = ts.CanNext
		snap.CanPrev = ts.CanPrev
		snap.CanSeek = ts.CanSeek
		snap.SeekSeq = ts.SeekSeq
		if ts.SeekSeq > 0 {
			snap.Position = ts.Position
		}
	}
	rt.svc.Publish(snap)
}

// notifyPlayback 只在状态跃迁到 Error 时发一次通知；持续 Error 或重复轮询不重复弹。
// 通知内容用中文原因映射，不含原始 error、URL 或 token。
func (rt *desktopRuntime) notifyPlayback(st player.PlayerState) {
	if rt == nil || rt.notifier == nil {
		return
	}
	rt.stateMu.Lock()
	prev, seen := rt.lastStatus, rt.statusSeen
	rt.lastStatus = st.Status
	rt.statusSeen = true
	rt.stateMu.Unlock()

	if seen && prev != player.StatusError && st.Status == player.StatusError {
		rt.notifier.Notify(desktop.PlaybackErrorNotification(playbackErrorBody(st.Err)))
	}
}

// playbackErrorBody 把播放器错误翻译成用户能看懂的中文，兜底不回显原始错误。
func playbackErrorBody(err error) string {
	switch {
	case err == nil:
		return "请检查网络或版权后重试"
	case errors.Is(err, kugou.ErrNotLoggedIn):
		return "登录已失效，请重新扫码"
	case errors.Is(err, kugou.ErrNoCopyright):
		return "当前曲目无版权"
	case errors.Is(err, kugou.ErrVIPOnly):
		return "当前曲目需要 VIP"
	case errors.Is(err, kugou.ErrURLExpired):
		return "播放地址已过期，请重试"
	case errors.Is(err, kugou.ErrNetwork):
		return "网络失败，请检查连接后重试"
	default:
		return "播放中断，请检查网络或版权后重试"
	}
}

func desktopState(s player.Status) desktop.State {
	switch s {
	case player.StatusLoading:
		return desktop.StateLoading
	case player.StatusPlaying:
		return desktop.StatePlaying
	case player.StatusPaused:
		return desktop.StatePaused
	case player.StatusStalled:
		return desktop.StateStalled
	case player.StatusError:
		return desktop.StateError
	default:
		return desktop.StateIdle
	}
}

func (rt *desktopRuntime) bridge() {
	defer rt.wg.Done()
	for {
		select {
		case <-rt.ctx.Done():
			return
		case req, ok := <-rt.svc.Requests():
			if !ok {
				return
			}
			if !rt.sendMsg(desktopAction(req)) {
				rt.warnUnhandled(req.Kind)
			}
		}
	}
}

func (rt *desktopRuntime) handle(req desktop.Request) {
	pb := rt.app.Playback
	if pb == nil {
		return
	}
	switch req.Kind {
	case desktop.Play:
		_ = pb.Play()
	case desktop.Pause:
		_ = pb.Pause()
	case desktop.PlayPause:
		switch pb.State().Status {
		case player.StatusPlaying, player.StatusLoading, player.StatusStalled:
			_ = pb.Pause()
		default:
			_ = pb.Play()
		}
	case desktop.Stop:
		// Playback 没有 Stop；按 docs/desktop-integration.md §3.2 用「暂停 + 回曲首」近似。
		_ = pb.Pause()
		_ = pb.Seek(0)
		rt.markSeek(0)
	case desktop.Seek:
		st := pb.State()
		target := clampPosition(st.Position+req.Offset, st.Duration)
		_ = pb.Seek(target)
		rt.markSeek(target)
	case desktop.SetPosition:
		st := pb.State()
		target := clampPosition(req.Position, st.Duration)
		_ = pb.Seek(target)
		rt.markSeek(target)
	case desktop.SetVolume:
		rt.setVolume(req.Volume)
	case desktop.Next, desktop.Prev, desktop.SetShuffle, desktop.Quit:
		rt.warnUnhandled(req.Kind)
		return
	}
	rt.publishPlayback()
}

// markSeek 记录显式 seek，供 desktop 发 Seeked(position)。
func (rt *desktopRuntime) markSeek(target time.Duration) {
	rt.seekPos.Store(int64(target))
	rt.seekSeq.Add(1)
}

func clampPosition(pos, duration time.Duration) time.Duration {
	if pos < 0 {
		return 0
	}
	if duration > 0 && pos > duration {
		return duration
	}
	return pos
}

// setVolume 与 TUI 的音量键走同一份持久化：更新 Playback、内存音量与 volume.json。
func (rt *desktopRuntime) setVolume(v float64) {
	v = math.Max(0, math.Min(1, v))
	rt.app.Playback.SetVolume(v)
	volume := int(math.Round(v * 100))
	rt.app.Volume = volume
	if rt.app.Store != nil {
		if err := rt.app.Store.SaveVolume(volume); err != nil {
			rt.log.logf("桌面音量写入失败: %v", err)
		}
	}
}

func (rt *desktopRuntime) warnUnhandled(kind desktop.RequestKind) {
	rt.mu.Lock()
	seen := rt.warned[kind]
	rt.warned[kind] = true
	rt.mu.Unlock()
	if !seen {
		rt.log.logf("桌面动作 %s 暂未接入 TUI 队列，已忽略", kind)
	}
}

// Close 停止桥接、关闭 MPRIS；可重复调用。
func (rt *desktopRuntime) Close() {
	if rt == nil {
		return
	}
	rt.closeOnce.Do(func() {
		rt.stop()
		rt.wg.Wait()
		if rt.notifier != nil {
			if err := rt.notifier.Close(); err != nil {
				rt.log.logf("关闭桌面通知失败: %v", err)
			}
		}
		if rt.svc != nil {
			if err := rt.svc.Close(); err != nil {
				rt.log.logf("关闭桌面集成失败: %v", err)
			}
		}
	})
}
