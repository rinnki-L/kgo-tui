package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rinnki-L/kgo-tui/internal/audio"
	"github.com/rinnki-L/kgo-tui/internal/config"
	"github.com/rinnki-L/kgo-tui/internal/kugou"
	"github.com/rinnki-L/kgo-tui/internal/player"
)

type testLogger struct {
	mu    sync.Mutex
	lines []string
	close int
}

func (l *testLogger) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func (l *testLogger) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.close++
	return nil
}

func (l *testLogger) has(substr string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, line := range l.lines {
		if strings.Contains(line, substr) {
			return true
		}
	}
	return false
}

func testPaths(t *testing.T) config.Paths {
	t.Helper()
	root := t.TempDir()
	return config.Paths{
		ConfigDir:    filepath.Join(root, "config"),
		CacheDir:     filepath.Join(root, "cache"),
		DataDir:      filepath.Join(root, "data"),
		LogDir:       filepath.Join(root, "data", "logs"),
		SettingsFile: filepath.Join(root, "config", "config.json"),
		SessionFile:  filepath.Join(root, "config", "session.json"),
		AccountsDir:  filepath.Join(root, "config", "accounts"),
		AccountsFile: filepath.Join(root, "config", "accounts", "accounts.json"),
	}
}

func testDeps(lg logSink) assembleDeps {
	return assembleDeps{
		Getenv: func(string) string { return "" },
		Rand:   zeroReader{},
		OpenSink: func(audio.Format) (audio.Sink, error) {
			return nil, fmt.Errorf("no sound card")
		},
		Logger: lg,
	}
}

// zeroReader 让设备生成走确定性路径（全 0 也能生成合法 UUID v4）。
type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 0
	}
	return len(p), nil
}

func TestAssembleWithoutSessionIsNonBlocking(t *testing.T) {
	paths := testPaths(t)
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	lg := &testLogger{}

	start := time.Now()
	app := assemble(paths, config.DefaultSettings(), testDeps(lg))
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("assemble 耗时 %v，疑似同步网络调用", elapsed)
	}
	defer app.Close()

	if app.API == nil {
		t.Fatal("API 未装配")
	}
	if app.Authenticated {
		t.Fatal("无会话时不应标记为已登录")
	}
	if app.Playback == nil {
		t.Fatal("播放实现为空")
	}
	if app.History == nil {
		t.Fatal("播放历史存储未装配")
	}
	wantHistory := filepath.Join(paths.DataDir, "history-anonymous.json")
	if got := app.History.Path(""); got != wantHistory {
		t.Fatalf("匿名历史路径 = %q, want %q", got, wantHistory)
	}
	if !app.AudioFallback || app.AudioErr == nil {
		t.Fatalf("音频设备失败应回退 Fake: fallback=%v err=%v", app.AudioFallback, app.AudioErr)
	}
	if !lg.has("无音频设备") {
		t.Fatalf("缺少静默播放提示，日志: %v", lg.lines)
	}
	if !lg.has("启动:") {
		t.Fatalf("缺少启动日志，日志: %v", lg.lines)
	}
}

func TestAssembleCorruptSessionFallsBackToLoggedOut(t *testing.T) {
	paths := testPaths(t)
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.SessionFile, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	lg := &testLogger{}
	app := assemble(paths, config.DefaultSettings(), testDeps(lg))
	defer app.Close()

	if app.Authenticated {
		t.Fatal("损坏会话不应标记为已登录")
	}
	if app.Account == nil || app.Account.SessionError() == nil {
		t.Fatal("应保留可用 Account 并暴露会话错误")
	}
	if !lg.has("会话文件损坏") {
		t.Fatalf("缺少损坏会话说明，日志: %v", lg.lines)
	}
	// 不覆盖旧文件：损坏内容必须原样保留。
	data, err := os.ReadFile(paths.SessionFile)
	if err != nil || string(data) != "{not json" {
		t.Fatalf("损坏会话文件被改动: %q err=%v", data, err)
	}
}

type stubSink struct {
	closed int
}

func (s *stubSink) Format() audio.Format        { return audio.DefaultFormat() }
func (s *stubSink) WriteFrames([]float32) error { return nil }
func (s *stubSink) SetVolume(float64)           {}
func (s *stubSink) Flush() error                { return nil }
func (s *stubSink) Close() error                { s.closed++; return nil }

func TestAssembleEngineFailureClosesSinkAndFallsBack(t *testing.T) {
	paths := testPaths(t)
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	sink := &stubSink{}
	deps := testDeps(&testLogger{})
	deps.OpenSink = func(audio.Format) (audio.Sink, error) { return sink, nil }
	deps.NewEngine = func(audio.Sink, ...player.Option) (player.Playback, error) {
		return nil, fmt.Errorf("engine init failed")
	}
	app := assemble(paths, config.DefaultSettings(), deps)
	defer app.Close()

	if !app.AudioFallback {
		t.Fatal("引擎失败应回退 Fake")
	}
	if sink.closed != 1 {
		t.Fatalf("引擎失败后应关闭 Sink，实际 %d 次", sink.closed)
	}
}

func TestAssembleValidSessionIsAuthenticated(t *testing.T) {
	paths := testPaths(t)
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	sess := config.Session{Token: "token-abc", UserID: "42", Nickname: "测试"}
	if err := config.SaveSession(paths.SessionFile, sess); err != nil {
		t.Fatal(err)
	}
	lg := &testLogger{}
	app := assemble(paths, config.DefaultSettings(), testDeps(lg))
	defer app.Close()

	if !app.Authenticated {
		t.Fatal("有效会话应标记为已登录")
	}
	if got, ok := app.Account.Session(); !ok || got.UserID != "42" {
		t.Fatalf("会话未恢复: %+v ok=%v", got, ok)
	}
	if lg.has("会话文件损坏") {
		t.Fatal("有效会话不应报损坏")
	}
}

func TestCloseIsIdempotentAndOrdered(t *testing.T) {
	paths := testPaths(t)
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	var steps []string
	lg := &testLogger{}
	store := newSettingsStore(paths.SettingsFile, config.DefaultSettings())
	flushCount := 0
	store.saveFn = func(v config.Settings) error {
		flushCount++
		return nil
	}
	pb := &stubPlayback{}
	desktopStops := 0
	app := &app{
		Paths:    paths,
		Playback: pb,
		Store:    store,
		Logger:   lg,
		Desktop:  &desktopRuntime{stop: func() { desktopStops++ }, log: lg},
		trace:    func(step string) { steps = append(steps, step) },
	}

	app.Close()
	app.Close()

	want := []string{"cancel-refresh", "close-desktop", "close-playback", "flush-settings", "close-logger"}
	if fmt.Sprint(steps) != fmt.Sprint(want) {
		t.Fatalf("清理顺序 = %v, want %v", steps, want)
	}
	if desktopStops != 1 {
		t.Fatalf("桌面集成 stop 调用 %d 次，应幂等 1 次", desktopStops)
	}
	if pb.closes != 1 {
		t.Fatalf("Playback.Close 调用 %d 次，应幂等 1 次", pb.closes)
	}
	if flushCount != 1 {
		t.Fatalf("设置 flush 调用 %d 次，应幂等 1 次", flushCount)
	}
	if lg.close != 1 {
		t.Fatalf("Logger.Close 调用 %d 次，应幂等 1 次", lg.close)
	}
}

func TestSettingsStoreFlushKeepsLatestValue(t *testing.T) {
	paths := testPaths(t)
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	store := newSettingsStore(paths.SettingsFile, config.DefaultSettings())
	updated := config.DefaultSettings()
	updated.Quality = "flac"
	updated.Shuffle = true
	if err := store.Save(updated); err != nil {
		t.Fatal(err)
	}
	if err := store.Flush(); err != nil {
		t.Fatal(err)
	}
	got, err := config.LoadSettings(paths.SettingsFile)
	if err != nil {
		t.Fatal(err)
	}
	if got.Quality != "flac" || !got.Shuffle {
		t.Fatalf("flush 后设置 = %+v，未保留最新保存值", got)
	}
}

func TestCloseCancelsBackgroundRefresh(t *testing.T) {
	paths := testPaths(t)
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveSession(paths.SessionFile, config.Session{Token: "tok", UserID: "1"}); err != nil {
		t.Fatal(err)
	}

	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	timer := time.AfterFunc(3*time.Second, unblock)
	defer timer.Stop()
	defer unblock()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()

	before := runtime.NumGoroutine()
	deps := testDeps(&testLogger{})
	deps.NewAccount = func(cfg kugou.Config, sessionPath string) (*kugou.Account, error) {
		cfg.BaseURL = srv.URL
		cfg.RegisterBaseURL = srv.URL
		cfg.SignSalt = "s"
		cfg.WebSalt = "s"
		cfg.SignKeySalt = "s"
		return kugou.NewAccount(cfg, sessionPath)
	}
	app := assemble(paths, config.DefaultSettings(), deps)
	app.startSessionRefresh()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("后台刷新未发出请求")
	}

	begin := time.Now()
	app.Close()
	if elapsed := time.Since(begin); elapsed > 2*time.Second {
		unblock()
		t.Fatalf("Close 未及时取消后台请求: %v", elapsed)
	}
	unblock()
	// 允许测试框架自身 goroutine 抖动，只断言没有随 Close 留存的新 goroutine。
	deadline := time.Now().Add(time.Second)
	for runtime.NumGoroutine() > before+2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > before+2 {
		t.Fatalf("Close 后 goroutine 数 %d > 起始 %d+2", n, before)
	}
}

func TestAssembleSaltOverrideChainAndSourceLogging(t *testing.T) {
	paths := testPaths(t)
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}

	oldBuildSign := buildSignSalt
	oldBuildWeb := buildWebSalt
	oldBuildKey := buildSignKeySalt
	t.Cleanup(func() {
		buildSignSalt = oldBuildSign
		buildWebSalt = oldBuildWeb
		buildSignKeySalt = oldBuildKey
	})

	lg := &testLogger{}
	var got kugou.Config
	deps := testDeps(lg)
	deps.Getenv = func(key string) string {
		if key == envSignSalt {
			return "env-android-salt"
		}
		return ""
	}
	// ldflags 注入只作次选：android 被环境变量覆盖，web 用构建注入，signKey 回落内嵌。
	buildSignSalt = "build-android-salt"
	buildWebSalt = "build-web-salt"
	buildSignKeySalt = ""
	deps.NewAccount = func(cfg kugou.Config, sessionPath string) (*kugou.Account, error) {
		got = cfg
		return kugou.NewAccount(cfg, sessionPath)
	}

	app := assemble(paths, config.DefaultSettings(), deps)
	defer app.Close()

	if got.SignSalt != "env-android-salt" {
		t.Fatalf("环境变量未覆盖 android 盐: %q", got.SignSalt)
	}
	if got.WebSalt != "build-web-salt" {
		t.Fatalf("构建注入未作为 web 盐次选: %q", got.WebSalt)
	}
	if got.SignKeySalt != kugou.DefaultSignKeySalt {
		t.Fatalf("signKey 盐未回落内嵌默认: %q", got.SignKeySalt)
	}
	if !lg.has("签名盐来源: android=环境 web=构建注入 signKey=内嵌") {
		t.Fatalf("缺少盐来源日志，日志: %v", lg.lines)
	}
	for _, line := range lg.lines {
		secrets := map[string]string{
			"DefaultSignSalt":    kugou.DefaultSignSalt,
			"DefaultWebSalt":     kugou.DefaultWebSalt,
			"DefaultSignKeySalt": kugou.DefaultSignKeySalt,
			"env-sign-salt":      "env-android-salt",
			"build-web-salt":     "build-web-salt",
		}
		for name, secret := range secrets {
			if strings.Contains(line, secret) {
				t.Fatalf("日志泄漏盐值（%s）: %s", name, line)
			}
		}
	}
}

func TestAssemblePrefersActiveAccountSession(t *testing.T) {
	paths := testPaths(t)
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	store := paths.AccountStore()
	if err := store.Save(config.Session{Token: "token-abc", UserID: "7", Nickname: "账号七"}); err != nil {
		t.Fatal(err)
	}
	// 旧 session.json 指向另一个账号，验证启动优先使用多账号存储的激活会话。
	if err := config.SaveSession(paths.SessionFile, config.Session{Token: "legacy-token", UserID: "9", Nickname: "旧账号"}); err != nil {
		t.Fatal(err)
	}
	lg := &testLogger{}

	app := assemble(paths, config.DefaultSettings(), testDeps(lg))
	defer app.Close()

	if !app.Authenticated {
		t.Fatal("激活账号会话有效时应标记为已登录")
	}
	got, ok := app.Account.Session()
	if !ok || got.UserID != "7" || got.Nickname != "账号七" {
		t.Fatalf("未采用激活账号会话: %+v ok=%v", got, ok)
	}
	if !lg.has("会话来源: 账号") {
		t.Fatalf("缺少账号会话来源日志: %v", lg.lines)
	}
	if _, err := os.Stat(filepath.Join(paths.AccountsDir, "session-7.json")); err != nil {
		t.Fatalf("激活账号会话文件不存在: %v", err)
	}
}

func TestAssembleWithoutAccountsFallsBackToLegacySession(t *testing.T) {
	paths := testPaths(t)
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveSession(paths.SessionFile, config.Session{Token: "token-abc", UserID: "9", Nickname: "旧账号"}); err != nil {
		t.Fatal(err)
	}
	lg := &testLogger{}

	app := assemble(paths, config.DefaultSettings(), testDeps(lg))
	defer app.Close()

	if !app.Authenticated {
		t.Fatal("只有旧会话时应回退并标记为已登录")
	}
	got, ok := app.Account.Session()
	if !ok || got.UserID != "9" {
		t.Fatalf("未回退旧会话: %+v ok=%v", got, ok)
	}
	if !lg.has("会话来源: 旧会话") {
		t.Fatalf("缺少旧会话来源日志: %v", lg.lines)
	}
	if _, err := os.Stat(paths.AccountsFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("启动不应触发生成 accounts.json: %v", err)
	}
}

func TestAssembleAccountCorruptionFallsBackToLegacySession(t *testing.T) {
	t.Run("账号列表损坏", func(t *testing.T) {
		paths := testPaths(t)
		if err := paths.EnsureDirs(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(paths.AccountsFile, []byte("{not json"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := config.SaveSession(paths.SessionFile, config.Session{Token: "token-abc", UserID: "9"}); err != nil {
			t.Fatal(err)
		}
		lg := &testLogger{}
		app := assemble(paths, config.DefaultSettings(), testDeps(lg))
		defer app.Close()

		if !app.Authenticated {
			t.Fatal("账号列表损坏时应回退旧会话并保持登录")
		}
		if got, ok := app.Account.Session(); !ok || got.UserID != "9" {
			t.Fatalf("未回退旧会话: %+v ok=%v", got, ok)
		}
		if !lg.has("读取账号列表失败，回退旧会话") {
			t.Fatalf("缺少账号列表损坏日志: %v", lg.lines)
		}
		// 损坏的账号列表不能被启动流程覆盖。
		data, err := os.ReadFile(paths.AccountsFile)
		if err != nil || string(data) != "{not json" {
			t.Fatalf("账号列表被改动: %q err=%v", data, err)
		}
	})

	t.Run("激活账号会话损坏", func(t *testing.T) {
		paths := testPaths(t)
		if err := paths.EnsureDirs(); err != nil {
			t.Fatal(err)
		}
		store := paths.AccountStore()
		if err := store.Save(config.Session{Token: "token-abc", UserID: "7"}); err != nil {
			t.Fatal(err)
		}
		if err := config.SaveSession(paths.SessionFile, config.Session{Token: "token-abc", UserID: "9"}); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(paths.AccountsDir, "session-7.json"), []byte("{not json"), 0o600); err != nil {
			t.Fatal(err)
		}
		lg := &testLogger{}
		app := assemble(paths, config.DefaultSettings(), testDeps(lg))
		defer app.Close()

		if !app.Authenticated {
			t.Fatal("激活账号会话损坏时应回退旧会话并保持登录")
		}
		if got, ok := app.Account.Session(); !ok || got.UserID != "9" {
			t.Fatalf("未回退旧会话: %+v ok=%v", got, ok)
		}
		if !lg.has("读取激活账号会话失败，回退旧会话") {
			t.Fatalf("缺少激活账号会话损坏日志: %v", lg.lines)
		}
	})
}

func TestAssembleRestoresEqualizer(t *testing.T) {
	paths := testPaths(t)
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	pb := &stubPlayback{}
	deps := testDeps(&testLogger{})
	deps.OpenSink = func(audio.Format) (audio.Sink, error) { return &stubSink{}, nil }
	deps.NewEngine = func(audio.Sink, ...player.Option) (player.Playback, error) { return pb, nil }

	settings := config.DefaultSettings()
	settings.Equalizer = []float64{-12, -6, -2, 0, 1, 3, 5, 7, 9, 12}
	app := assemble(paths, settings, deps)
	defer app.Close()

	want := settings.Normalize().Equalizer
	if !reflect.DeepEqual(pb.eq, want) {
		t.Fatalf("均衡器未注入: got %v want %v", pb.eq, want)
	}
}

func TestAssembleSkipsEqualizerOnPlaybackWithoutSupport(t *testing.T) {
	paths := testPaths(t)
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	var traced []string
	deps := testDeps(&testLogger{})
	deps.Trace = func(step string) { traced = append(traced, step) }

	settings := config.DefaultSettings()
	settings.Equalizer = []float64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	app := assemble(paths, settings, deps) // 无音频设备 → player.Fake，无 SetEqualizer
	defer app.Close()

	if _, ok := app.Playback.(interface{ SetEqualizer([]float64) }); ok {
		t.Fatal("回退播放器不应支持均衡器")
	}
	if !hasStep(traced, "skip-equalizer") {
		t.Fatalf("未记录跳过均衡器: %v", traced)
	}
}

func hasStep(steps []string, want string) bool {
	for _, step := range steps {
		if step == want {
			return true
		}
	}
	return false
}

func TestAccountAPIForwardsSMSToAccount(t *testing.T) {
	paths := testPaths(t)
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	app := assemble(paths, config.DefaultSettings(), testDeps(&testLogger{}))
	defer app.Close()

	api, ok := app.API.(smsLoginAPI)
	if !ok {
		t.Fatalf("API 未暴露窄接口短信登录能力: %T", app.API)
	}
	ctx := context.Background()
	// 非法手机号在协议层本地校验即失败，不发起任何网络请求。
	if err := api.SMSCode(ctx, "123"); !errors.Is(err, kugou.ErrInvalidPhone) {
		t.Fatalf("SMSCode 未转发到账号层: %v", err)
	}
	if _, err := api.LoginSMS(ctx, "123", "000000"); !errors.Is(err, kugou.ErrInvalidPhone) {
		t.Fatalf("LoginSMS 未转发到账号层: %v", err)
	}
}

type stubPlayback struct {
	closes  int
	volume  float64
	eq      []float64
	onClose func()
}

func (p *stubPlayback) Load(context.Context, kugou.AudioSource) error { return nil }
func (p *stubPlayback) Play() error                                   { return nil }
func (p *stubPlayback) Pause() error                                  { return nil }
func (p *stubPlayback) Seek(time.Duration) error                      { return nil }
func (p *stubPlayback) SetVolume(v float64)                           { p.volume = v }
func (p *stubPlayback) SetEqualizer(bands []float64)                  { p.eq = append([]float64(nil), bands...) }
func (p *stubPlayback) Position() time.Duration                       { return 0 }
func (p *stubPlayback) State() player.PlayerState                     { return player.PlayerState{} }
func (p *stubPlayback) Spectrum() []float32                           { return nil }
func (p *stubPlayback) Close() error {
	p.closes++
	if p.onClose != nil {
		p.onClose()
	}
	return nil
}
