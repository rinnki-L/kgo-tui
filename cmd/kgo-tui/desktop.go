package main

import (
	"context"
	"math"
	"os"
	"sync"
	"time"

	"github.com/rinnki-L/kgo-tui/internal/desktop"
	"github.com/rinnki-L/kgo-tui/internal/player"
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

// desktopRuntime 持有 MPRIS 服务与桥接 goroutine；Close 幂等。
// 桌面端动作在这里落到现有 Playback 上；队列相关动作（下一首/上一首/随机/退出）
// 等待 TUI 的 DesktopPort 接线，当前只记录一次说明，不伪造行为。
type desktopRuntime struct {
	app  *app
	svc  *desktop.Service
	log  logSink
	ctx  context.Context
	stop context.CancelFunc
	wg   sync.WaitGroup

	mu     sync.Mutex
	warned map[desktop.RequestKind]bool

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
	svc, err := desktop.Start(ctx, cfg)
	if err != nil {
		cancel()
		a.Logger.logf("警告: 桌面集成不可用，已静默降级: %v", err)
		return nil
	}
	rt := &desktopRuntime{
		app:    a,
		svc:    svc,
		log:    a.Logger,
		ctx:    ctx,
		stop:   cancel,
		warned: make(map[desktop.RequestKind]bool),
	}
	rt.wg.Add(1)
	go rt.bridge()
	return rt
}

// Publish 把 TUI 快照转给 MPRIS；未就绪时 no-op，且只做内存写。
func (rt *desktopRuntime) Publish(snap desktop.Snapshot) {
	if rt == nil || rt.svc == nil {
		return
	}
	rt.svc.Publish(snap)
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
			rt.handle(req)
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
	case desktop.Seek:
		st := pb.State()
		_ = pb.Seek(clampPosition(st.Position+req.Offset, st.Duration))
	case desktop.SetPosition:
		st := pb.State()
		_ = pb.Seek(clampPosition(req.Position, st.Duration))
	case desktop.SetVolume:
		rt.setVolume(req.Volume)
	case desktop.Next, desktop.Prev, desktop.SetShuffle, desktop.Quit:
		rt.warnUnhandled(req.Kind)
	}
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
		if rt.svc != nil {
			if err := rt.svc.Close(); err != nil {
				rt.log.logf("关闭桌面集成失败: %v", err)
			}
		}
	})
}
