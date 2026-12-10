package main

import (
	"bufio"
	"bytes"
	"context"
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
