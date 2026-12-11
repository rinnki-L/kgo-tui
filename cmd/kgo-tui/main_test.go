package main

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/config"
	"github.com/rinnki-L/kgo-tui/internal/kugou"
	"github.com/rinnki-L/kgo-tui/internal/tui"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// TestPlanImageProtocolFollowsSetting 断言启动装配按设置选择强制协议：
// 四种具体协议可强制，自动/关闭/空值/非法值交给自动探测。
func TestPlanImageProtocolFollowsSetting(t *testing.T) {
	cases := []struct {
		setting string
		proto   tea.ImageProtocol
		force   bool
	}{
		{"", tea.ImageProtocolAuto, false},
		{"auto", tea.ImageProtocolAuto, false},
		{"kitty", tea.ImageProtocolKitty, true},
		{"iterm2", tea.ImageProtocolITerm2, true},
		{"sixel", tea.ImageProtocolSixel, true},
		{"half", tea.ImageProtocolHalfBlocks, true},
		{"off", tea.ImageProtocolAuto, false},
		{"bogus", tea.ImageProtocolAuto, false},
	}
	for _, c := range cases {
		plan := planImageProtocol(c.setting)
		if plan.Protocol != c.proto || plan.Force != c.force {
			t.Fatalf("planImageProtocol(%q) = {%v %v}, want {%v %v}", c.setting, plan.Protocol, plan.Force, c.proto, c.force)
		}
		opts := imageProgramOptions(c.setting)
		if c.force && len(opts) != 1 {
			t.Fatalf("imageProgramOptions(%q) 应返回 1 个强制选项，got %d", c.setting, len(opts))
		}
		if !c.force && len(opts) != 0 {
			t.Fatalf("imageProgramOptions(%q) 不应强制协议，got %d 个选项", c.setting, len(opts))
		}
	}
}

func TestTUIOptionsInjectsSharedCacheAndAudioNotice(t *testing.T) {
	paths := testPaths(t)
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	lg := &testLogger{}
	app := assemble(paths, config.DefaultSettings(), testDeps(lg))
	defer app.Close()

	if app.Cache == nil {
		t.Fatal("装配未创建封面缓存")
	}
	opts := tuiOptions(app)
	if len(opts) < 4 {
		t.Fatalf("tuiOptions 只返回 %d 个选项，缺少缓存/提示注入", len(opts))
	}

	m := tui.New(app.Playback, opts...)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	view := next.(tui.Model).View()
	frame := view.Content
	if !strings.Contains(frame, startupAudioFallback) {
		t.Errorf("状态栏缺少音频回退提示\n%s", frame)
	}
	if !strings.Contains(frame, "骨架就绪") {
		t.Errorf("启动提示不应覆盖页面状态\n%s", frame)
	}
}

func TestSessionRefreshNotifiesLoginExpired(t *testing.T) {
	paths := testPaths(t)
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveSession(paths.SessionFile, config.Session{Token: "tok", UserID: "1"}); err != nil {
		t.Fatal(err)
	}

	lg := &testLogger{}
	deps := testDeps(lg)
	deps.LoadOrCreateDevice = func(*kugou.DeviceStore, io.Reader) (kugou.Device, bool, error) {
		return kugou.Device{
			GUID: "123e4567-e89b-42d3-a456-426614174000",
			DEV:  "AAAAAAAAAA",
			DFID: "dfid-test",
		}, false, nil
	}
	deps.NewAccount = func(cfg kugou.Config, sessionPath string) (*kugou.Account, error) {
		cfg.BaseURL = "http://kugou.test"
		cfg.RegisterBaseURL = "http://kugou.test"
		cfg.SignSalt = "s"
		cfg.WebSalt = "s"
		cfg.SignKeySalt = "s"
		cfg.HTTPClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusBadGateway,
				Status:     "502 Bad Gateway",
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"status":0,"error_code":20017,"msg":"token失效"}`)),
				Request:    r,
			}, nil
		})}
		return kugou.NewAccount(cfg, sessionPath)
	}
	app := assemble(paths, config.DefaultSettings(), deps)
	defer app.Close()
	if !app.Authenticated {
		t.Fatal("有效会话应标记为已登录")
	}

	notices := make(chan string, 1)
	app.startSessionRefresh(func(text string) { notices <- text })

	select {
	case got := <-notices:
		if got != startupLoginExpired {
			t.Fatalf("提示 = %q, want %q", got, startupLoginExpired)
		}
	case <-time.After(5 * time.Second):
		lg.mu.Lock()
		lines := append([]string(nil), lg.lines...)
		lg.mu.Unlock()
		t.Fatalf("会话刷新返回未登录后未注入提示，日志: %v", lines)
	}
	if !lg.has("登录已失效") {
		t.Fatalf("缺少登录失效日志，日志: %v", lg.lines)
	}
}
