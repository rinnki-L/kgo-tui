package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/godbus/dbus/v5"

	"github.com/rinnki-L/kgo-tui/internal/desktop"
	"github.com/rinnki-L/kgo-tui/internal/kugou"
	"github.com/rinnki-L/kgo-tui/internal/kugou/fake"
	"github.com/rinnki-L/kgo-tui/internal/player"
	"github.com/rinnki-L/kgo-tui/internal/tui"
)

func startDesktopTestBus(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("dbus-daemon"); err != nil {
		t.Skip("没有 dbus-daemon，跳过 MPRIS 动作集成测试")
	}
	dir := t.TempDir()
	sock := filepath.Join(dir, "bus")
	cmd := exec.Command("dbus-daemon", "--session", "--nofork", "--nopidfile",
		"--print-address=1", "--address=unix:path="+sock)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("读取 dbus-daemon stdout: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("启动 dbus-daemon: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	ch := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(stdout).ReadString('\n')
		ch <- strings.TrimSpace(line)
	}()
	select {
	case addr := <-ch:
		if addr == "" {
			t.Fatalf("dbus-daemon 没有输出地址 (stderr: %s)", stderr.String())
		}
		return addr
	case <-time.After(5 * time.Second):
		t.Fatalf("等待 dbus-daemon 地址超时 (stderr: %s)", stderr.String())
		return ""
	}
}

// TestDesktopNextPrevThroughPrivateBus 用私有总线真实调用 MPRIS Next/Previous，
// 请求经 desktopRuntime.bridge → program.Send 等价路径进入 TUI，队列实际前进/后退。
func TestDesktopNextPrevThroughPrivateBus(t *testing.T) {
	addr := startDesktopTestBus(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	svc, err := desktop.Start(ctx, desktop.Config{Identity: "kgo-tui test"},
		desktop.WithAddress(addr))
	if err != nil {
		t.Fatalf("启动 MPRIS: %v", err)
	}
	defer svc.Close()

	q := player.NewQueue(
		player.WithSource(func(context.Context, kugou.Song) (kugou.AudioSource, error) {
			return kugou.AudioSource{URL: "https://example.invalid/a.mp3"}, nil
		}),
		player.WithPlay(func(context.Context, kugou.Song, kugou.AudioSource) error { return nil }),
	)
	q.Replace([]kugou.Song{
		{Hash: "a", Title: "A", Artists: []string{"歌手A"}},
		{Hash: "b", Title: "B", Artists: []string{"歌手B"}},
		{Hash: "c", Title: "C", Artists: []string{"歌手C"}},
	})
	pb := player.NewFake()
	model := tui.New(pb, tui.WithQueue(q))
	var mu sync.Mutex

	rt := &desktopRuntime{svc: svc, ctx: ctx, stop: cancel, log: &stderrLogger{}}
	rt.setSender(func(msg tea.Msg) {
		mu.Lock()
		defer mu.Unlock()
		upd, cmd := model.Update(msg)
		model = upd.(tui.Model)
		for cmd != nil {
			result := cmd()
			if batch, ok := result.(tea.BatchMsg); ok {
				for _, c := range batch {
					if c == nil {
						continue
					}
					u, next := model.Update(c())
					model = u.(tui.Model)
					cmd = next
				}
				break
			}
			u, next := model.Update(result)
			model = u.(tui.Model)
			cmd = next
		}
	})
	rt.wg.Add(1)
	go rt.bridge()
	defer func() {
		cancel()
		rt.wg.Wait()
	}()

	conn, err := dbus.Connect(addr)
	if err != nil {
		t.Fatalf("连接私有总线: %v", err)
	}
	defer conn.Close()
	obj := conn.Object(desktop.DefaultName, desktop.ObjectPath)

	call := func(method string) {
		if err := obj.Call("org.mpris.MediaPlayer2.Player."+method, 0).Err; err != nil {
			t.Fatalf("MPRIS %s: %v", method, err)
		}
	}
	waitHash := func(want string) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			mu.Lock()
			cur, ok := q.Current()
			got := ""
			if ok {
				got = cur.Hash
			}
			mu.Unlock()
			if got == want {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		mu.Lock()
		cur, _ := q.Current()
		mu.Unlock()
		t.Fatalf("等待队列当前项 %q 超时，当前 %q", want, cur.Hash)
	}

	call("Next")
	waitHash("b")
	t.Logf("私有 D-Bus Next 后队列当前项 = %s", mustHash(q))
	call("Previous")
	waitHash("a")
	t.Logf("私有 D-Bus Previous 后队列当前项 = %s", mustHash(q))
}

func mustHash(q *player.Queue) string {
	cur, ok := q.Current()
	if !ok {
		return ""
	}
	return cur.Hash
}

// countingFMAPI 让私有总线测试观察 PersonalFM 是否真的被 MPRIS Next 推进。
type countingFMAPI struct {
	*fake.API
	mu    sync.Mutex
	calls int
	prevs []string
}

func (a *countingFMAPI) PersonalFM(_ context.Context, _ kugou.FMMode, cursor kugou.FMCursor) (kugou.FMResult, error) {
	a.mu.Lock()
	idx := a.calls
	a.calls++
	a.prevs = append(a.prevs, cursor.Previous.Hash)
	a.mu.Unlock()
	return kugou.FMResult{
		Songs: []kugou.Song{{
			Hash: fmt.Sprintf("fm-hash-%d", idx), Title: fmt.Sprintf("FM 曲目 %d", idx+1),
			Artists: []string{"示例歌手"}, Duration: 3 * time.Minute,
		}},
		HasMore: true, MarkList: fmt.Sprintf("mark-%d", idx), CurMark: "cur", SyncPoint: int64(idx + 1),
	}, nil
}

func (a *countingFMAPI) callCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.calls
}

func (a *countingFMAPI) lastPrevious() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.prevs) == 0 {
		return ""
	}
	return a.prevs[len(a.prevs)-1]
}

// TestDesktopFMNextThroughPrivateBus 用私有总线真实发 MPRIS Next，验证 FM
// 播放中媒体键走 FM 游标而不是旧队列；旧队列保持不动。
func TestDesktopFMNextThroughPrivateBus(t *testing.T) {
	addr := startDesktopTestBus(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	svc, err := desktop.Start(ctx, desktop.Config{Identity: "kgo-tui fm test"},
		desktop.WithAddress(addr))
	if err != nil {
		t.Fatalf("启动 MPRIS: %v", err)
	}
	defer svc.Close()

	q := player.NewQueue(
		player.WithSource(func(context.Context, kugou.Song) (kugou.AudioSource, error) {
			return kugou.AudioSource{URL: "https://example.invalid/a.mp3"}, nil
		}),
		player.WithPlay(func(context.Context, kugou.Song, kugou.AudioSource) error { return nil }),
	)
	q.Replace([]kugou.Song{{Hash: "a", Title: "A"}, {Hash: "b", Title: "B"}})
	api := &countingFMAPI{API: fake.New()}
	model := tui.New(player.NewFake(), tui.WithAPI(api), tui.WithAuthState(true),
		tui.WithQueue(q), tui.WithQueueSource(func(context.Context, kugou.Song) (kugou.AudioSource, error) {
			return kugou.AudioSource{URL: "https://example.invalid/a.mp3"}, nil
		}))
	var mu sync.Mutex
	drain := func(msg tea.Msg) {
		mu.Lock()
		defer mu.Unlock()
		upd, cmd := model.Update(msg)
		model = upd.(tui.Model)
		for cmd != nil {
			result := cmd()
			if batch, ok := result.(tea.BatchMsg); ok {
				for _, c := range batch {
					if c == nil {
						continue
					}
					u, next := model.Update(c())
					model = u.(tui.Model)
					cmd = next
				}
				break
			}
			u, next := model.Update(result)
			model = u.(tui.Model)
			cmd = next
		}
	}
	drain(tea.WindowSizeMsg{Width: 120, Height: 40})
	drain(tea.KeyPressMsg{Code: '2', Text: "2"})
	if got := api.callCount(); got != 1 {
		t.Fatalf("进入 FM 应发起一次调频，实际 %d", got)
	}
	queueBefore := mustHash(q)

	rt := &desktopRuntime{svc: svc, ctx: ctx, stop: cancel, log: &stderrLogger{}}
	rt.setSender(drain)
	rt.wg.Add(1)
	go rt.bridge()
	defer func() {
		cancel()
		rt.wg.Wait()
	}()

	conn, err := dbus.Connect(addr)
	if err != nil {
		t.Fatalf("连接私有总线: %v", err)
	}
	defer conn.Close()
	obj := conn.Object(desktop.DefaultName, desktop.ObjectPath)
	if err := obj.Call("org.mpris.MediaPlayer2.Player.Next", 0).Err; err != nil {
		t.Fatalf("MPRIS Next: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && api.callCount() < 2 {
		time.Sleep(20 * time.Millisecond)
	}
	if got := api.callCount(); got != 2 {
		t.Fatalf("私有 D-Bus Next 应推进 FM 到第二首，实际 FM 请求 %d", got)
	}
	if prev := api.lastPrevious(); prev != "fm-hash-0" {
		t.Fatalf("FM 切歌游标 Previous = %q，want fm-hash-0", prev)
	}
	if after := mustHash(q); after != queueBefore {
		t.Fatalf("MPRIS Next 不应改动旧队列：before=%q after=%q", queueBefore, after)
	}
	t.Logf("私有 D-Bus Next 后 FM 游标 Previous=%s，旧队列仍为 %s，FM 请求 %d 次",
		api.lastPrevious(), queueBefore, api.callCount())
}
