package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/rinnki-L/kgo-tui/internal/audio"
	"github.com/rinnki-L/kgo-tui/internal/config"
	"github.com/rinnki-L/kgo-tui/internal/history"
	"github.com/rinnki-L/kgo-tui/internal/imagecache"
	"github.com/rinnki-L/kgo-tui/internal/kugou"
	"github.com/rinnki-L/kgo-tui/internal/player"
	"github.com/rinnki-L/kgo-tui/internal/theme"
)

// 签名盐默认内嵌上游概念版 lite 公开常量（internal/kugou/constants.go，来源见那处注释）；
// 优先读环境变量，构建时也可用
//
//	go build -ldflags "-X main.buildSignSalt=... -X main.buildWebSalt=... -X main.buildSignKeySalt=..."
//
// 注入。覆盖顺序：环境变量 > ldflags > 内嵌默认。启动日志只打印来源，不打印盐值。
var (
	buildSignSalt    string
	buildWebSalt     string
	buildSignKeySalt string
)

const (
	envSignSalt    = "KGO_SIGN_SALT"
	envWebSalt     = "KGO_WEB_SALT"
	envSignKeySalt = "KGO_SIGN_KEY_SALT"

	sessionRefreshTimeout = 15 * time.Second
	deviceRegisterTimeout = 20 * time.Second
)

// assembleDeps 是装配用到的外部依赖；零值补默认实现，测试可按需替换。
type assembleDeps struct {
	DetectMode         func(func(string) string) theme.Mode
	Getenv             func(string) string
	Rand               io.Reader
	LoadOrCreateDevice func(*kugou.DeviceStore, io.Reader) (kugou.Device, bool, error)
	NewAccount         func(kugou.Config, string) (*kugou.Account, error)
	OpenSink           func(audio.Format) (audio.Sink, error)
	NewEngine          func(audio.Sink, ...player.Option) (player.Playback, error)
	NewHTTPClient      func(concurrency int) *http.Client
	NewCache           func(imagecache.Options) *imagecache.Cache
	Logger             logSink
	Trace              func(step string)
}

func (d assembleDeps) withDefaults() assembleDeps {
	if d.DetectMode == nil {
		d.DetectMode = theme.DetectMode
	}
	if d.Getenv == nil {
		d.Getenv = os.Getenv
	}
	if d.Rand == nil {
		d.Rand = rand.Reader
	}
	if d.LoadOrCreateDevice == nil {
		d.LoadOrCreateDevice = kugou.LoadOrCreateDevice
	}
	if d.NewAccount == nil {
		d.NewAccount = kugou.NewAccount
	}
	if d.OpenSink == nil {
		d.OpenSink = audio.Open
	}
	if d.NewEngine == nil {
		d.NewEngine = func(sink audio.Sink, opts ...player.Option) (player.Playback, error) {
			return player.NewEngine(sink, opts...)
		}
	}
	if d.NewHTTPClient == nil {
		d.NewHTTPClient = newHTTPClient
	}
	if d.NewCache == nil {
		d.NewCache = imagecache.New
	}
	if d.Trace == nil {
		d.Trace = func(string) {}
	}
	return d
}

func newHTTPClient(concurrency int) *http.Client {
	if concurrency <= 0 {
		concurrency = 4
	}
	return &http.Client{
		Timeout: 15 * time.Second,
		Transport: &http.Transport{
			MaxIdleConns:          32,
			MaxIdleConnsPerHost:   concurrency,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 15 * time.Second,
		},
	}
}

// app 是一次进程运行的装配结果；Close 负责退出清理，幂等。
type app struct {
	Paths    config.Paths
	Settings config.Settings
	Theme    theme.Theme
	Volume   int // 0..100，启动时从设置旁的 volume.json 恢复
	Playback player.Playback
	API      kugou.MusicAPI
	Account  *kugou.Account
	// Accounts 是多账号存储（accounts.json），AccountSwitcher 负责切换并重载会话。
	Accounts        *config.AccountStore
	AccountSwitcher *accountSwitcher
	Cache           *imagecache.Cache
	History         *history.UserStore
	Logger          logSink
	Store           *settingsStore
	Desktop         *desktopRuntime
	Warnings        []string

	Authenticated bool
	AudioFallback bool
	AudioErr      error

	refreshCancel context.CancelFunc
	refreshWG     sync.WaitGroup

	closeOnce sync.Once
	trace     func(string)
}

// assemble 只做本地构造：读设置/会话/设备，不发起任何网络请求，
// 因此无会话、无网络都能立即返回可渲染的骨架。真正的会话刷新在
// startSessionRefresh 里后台进行。
func assemble(paths config.Paths, settings config.Settings, deps assembleDeps) *app {
	deps = deps.withDefaults()
	settings = settings.Normalize()

	a := &app{
		Paths:    paths,
		Settings: settings,
		Theme:    theme.ForMode(pickMode(settings, deps)),
		Store:    newSettingsStore(paths.SettingsFile, settings),
		trace:    deps.Trace,
	}
	if paths.DataDir != "" {
		a.History = history.NewUserStoreAt(paths.DataDir)
	} else {
		a.History = history.NewUserStore()
	}
	if deps.Logger != nil {
		a.Logger = deps.Logger
	} else {
		lg, err := newLogger(paths.LogDir, time.Now)
		if err != nil {
			a.Logger = &stderrLogger{}
			a.warn("日志目录不可用，回退到 stderr: %v", err)
		} else {
			a.Logger = lg
		}
	}

	store := kugou.DeviceStoreFor(paths)
	device, _, devErr := deps.LoadOrCreateDevice(store, deps.Rand)
	if devErr != nil {
		a.warn("读取设备身份失败，继续以临时设备启动: %v", devErr)
	}

	cfg := kugou.DefaultConfig()
	cfg.Device = device
	cfg.DeviceStore = store
	cfg.Concurrency = settings.HTTPConcurrency
	cfg.Proxy = strings.TrimSpace(deps.Getenv("KUGOU_API_PROXY"))
	var signSaltOrigin, webSaltOrigin, signKeySaltOrigin saltOrigin
	cfg.SignSalt, signSaltOrigin = resolveSalt(deps.Getenv(envSignSalt), buildSignSalt, kugou.DefaultSignSalt)
	cfg.WebSalt, webSaltOrigin = resolveSalt(deps.Getenv(envWebSalt), buildWebSalt, kugou.DefaultWebSalt)
	cfg.SignKeySalt, signKeySaltOrigin = resolveSalt(deps.Getenv(envSignKeySalt), buildSignKeySalt, kugou.DefaultSignKeySalt)

	var accountStore *config.AccountStore
	if paths.AccountsDir != "" {
		accountStore = paths.AccountStore()
	}
	a.Accounts = accountStore

	sessionPath, sessionSource := a.resolveSessionPath()
	acct, err := deps.NewAccount(cfg, sessionPath)
	if err != nil {
		a.warn("构造登录客户端失败，数据层不可用: %v", err)
	} else {
		a.Account = acct
		api := newAccountAPI(acct, accountStore, paths.AccountsDir)
		a.API = api
		if accountStore != nil {
			a.AccountSwitcher = newAccountSwitcher(api, accountStore, paths.AccountsDir, acct.Client().Config())
		}
		if sessErr := acct.SessionError(); sessErr != nil {
			a.warn("会话文件损坏，按未登录处理: %v", sessErr)
		}
		if _, ok := acct.Session(); ok {
			a.Authenticated = true
		}
	}

	a.Cache = deps.NewCache(imagecache.Options{
		Client:      deps.NewHTTPClient(settings.HTTPConcurrency),
		Concurrency: settings.HTTPConcurrency,
		UserAgent:   "kgo-tui",
	})

	a.Playback, a.AudioFallback, a.AudioErr = buildPlayback(deps)
	if a.AudioFallback {
		a.warn("无音频设备，使用静默播放: %v", a.AudioErr)
	}
	a.restoreVolume()
	a.restoreEqualizer()

	a.Logger.logf(
		"启动: 数据层=%t 已登录=%t 音频回退=%t 并发=%d 主题=%s",
		a.API != nil, a.Authenticated, a.AudioFallback, settings.HTTPConcurrency, settings.Theme,
	)
	a.Logger.logf("会话来源: %s", sessionSource)
	a.Logger.logf(
		"签名盐来源: android=%s web=%s signKey=%s",
		signSaltOrigin, webSaltOrigin, signKeySaltOrigin,
	)
	return a
}

func pickMode(settings config.Settings, deps assembleDeps) theme.Mode {
	if m, ok := theme.ParseMode(settings.Theme); ok {
		return m
	}
	return deps.DetectMode(deps.Getenv)
}

// resolveSessionPath 选择启动时交给 Account 加载的会话文件。
// 优先 readonly 地使用多账号存储的激活会话；accounts.json 缺失、损坏、
// 没有激活账号或激活账号的会话无效时，回退到旧版单账号 session.json。
// 这里只读不写：迁移与旧文件镜像仍由 config.AccountStore 的 Save/Switch 完成。
// 失败只记脱敏警告（错误只含路径或解析位置），随后按未登录启动。
func (a *app) resolveSessionPath() (string, string) {
	const legacySource = "旧会话"
	legacy := a.Paths.SessionFile
	if a.Paths.AccountsDir == "" || a.Paths.AccountsFile == "" {
		return legacy, legacySource
	}
	if _, err := os.Stat(a.Paths.AccountsFile); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			a.warn("检查账号列表失败，回退旧会话: %v", err)
		}
		return legacy, legacySource
	}

	store := a.Paths.AccountStore()
	item, ok, err := store.Active()
	switch {
	case err != nil:
		a.warn("读取账号列表失败，回退旧会话: %v", err)
		return legacy, legacySource
	case !ok:
		a.warn("账号列表没有有效的激活账号，回退旧会话")
		return legacy, legacySource
	}
	if _, ok, err := store.LoadAccountSession(item.UserID); err != nil {
		a.warn("读取激活账号会话失败，回退旧会话: %v", err)
		return legacy, legacySource
	} else if !ok {
		a.warn("激活账号的会话缺失，回退旧会话")
		return legacy, legacySource
	}
	// 路径约定与 config.AccountStore.sessionPath 保持一致。
	return filepath.Join(a.Paths.AccountsDir, "session-"+item.UserID+".json"), "账号"
}

func buildPlayback(deps assembleDeps) (player.Playback, bool, error) {
	sink, err := deps.OpenSink(audio.DefaultFormat())
	if err != nil {
		return player.NewFake(), true, err
	}
	pb, err := deps.NewEngine(sink)
	if err != nil {
		_ = sink.Close()
		return player.NewFake(), true, err
	}
	return pb, false, nil
}

// restoreVolume 从持久化存储恢复启动音量并应用到播放器；失败回落默认值。
func (a *app) restoreVolume() {
	if a.Store == nil {
		a.Volume = defaultVolume
	} else if vol, err := a.Store.LoadVolume(); err != nil {
		a.warn("读取音量设置失败，使用默认 %d%%: %v", defaultVolume, err)
		a.Volume = defaultVolume
	} else {
		a.Volume = vol
	}
	if a.Playback != nil {
		a.Playback.SetVolume(float64(a.Volume) / 100)
	}
}

// restoreEqualizer 把设置的 10 段增益注入播放引擎。Fake（无音频设备时的静默
// 回退）没有 SetEqualizer，用可选接口安全跳过；注入失败不影响启动。
func (a *app) restoreEqualizer() {
	if a.Playback == nil || len(a.Settings.Equalizer) == 0 {
		return
	}
	eq, ok := a.Playback.(interface{ SetEqualizer([]float64) })
	if !ok {
		a.trace("skip-equalizer")
		return
	}
	eq.SetEqualizer(a.Settings.Equalizer)
	a.trace("apply-equalizer")
}

// warn 记录一条降级/异常说明：进 Warnings 供测试与日志，同时写日志。
func (a *app) warn(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	a.Warnings = append(a.Warnings, msg)
	a.Logger.logf("警告: %s", msg)
}

// startSessionRefresh 在后台补设备 dfid，并在有会话时调用 login_by_token 刷新。
// 不阻塞首帧；失败只记日志并保留/清理会话，由 TUI 的 Profile 流程显示未登录。
// 可选 onNotice 接收运行中需要提醒用户的一次性状态栏文案。
func (a *app) startSessionRefresh(onNotice ...func(string)) {
	if a.Account == nil {
		return
	}
	notify := func(text string) {
		if len(onNotice) > 0 && onNotice[0] != nil {
			onNotice[0](text)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), sessionRefreshTimeout+deviceRegisterTimeout)
	a.refreshCancel = cancel
	a.refreshWG.Add(1)
	go func() {
		defer a.refreshWG.Done()
		client := a.Account.Client()
		if !client.HasDFID() {
			dctx, dcancel := context.WithTimeout(ctx, deviceRegisterTimeout)
			_, err := client.RegisterDevice(dctx)
			dcancel()
			if err != nil {
				a.Logger.logf("设备注册失败，播放地址可能不可用: %v", err)
			} else {
				a.Logger.logf("设备注册成功，已写入 dfid")
			}
		}
		if !a.Authenticated {
			return
		}
		rctx, rcancel := context.WithTimeout(ctx, sessionRefreshTimeout)
		_, err := a.Account.Refresh(rctx)
		rcancel()
		switch {
		case err == nil:
			a.Logger.logf("会话刷新成功")
		case errors.Is(err, kugou.ErrNotLoggedIn):
			a.Logger.logf("登录已失效，已清空会话并按未登录处理，请重新扫码")
			notify(startupLoginExpired)
		default:
			a.Logger.logf("会话刷新失败（网络或服务端），保留本地登录态: %v", err)
		}
	}()
}

// Close 是统一退出路径：取消后台刷新 → 关闭播放引擎 → flush 设置 → 关闭日志。
// q 确认、Ctrl+C、SIGTERM 最终都走到这里；重复调用只执行一次。
func (a *app) Close() {
	a.closeOnce.Do(func() {
		a.trace("cancel-refresh")
		if a.refreshCancel != nil {
			a.refreshCancel()
		}
		a.refreshWG.Wait()

		a.trace("close-desktop")
		if a.Desktop != nil {
			a.Desktop.Close()
		}

		a.trace("close-playback")
		if a.Playback != nil {
			if err := a.Playback.Close(); err != nil {
				a.Logger.logf("关闭播放引擎失败: %v", err)
			}
		}

		a.trace("flush-settings")
		if a.Store != nil {
			if err := a.Store.Flush(); err != nil {
				a.Logger.logf("退出时保存设置失败: %v", err)
			}
		}

		a.Logger.logf("退出清理完成")
		a.trace("close-logger")
		if err := a.Logger.Close(); err != nil {
			// 日志已关闭，只能写 stderr。
			fmt.Fprintln(os.Stderr, "关闭日志失败:", err)
		}
	})
}

// saltOrigin 说明某个签名盐来自哪里；只用于日志，不携带盐值。
type saltOrigin string

const (
	saltOriginEmbedded saltOrigin = "内嵌"
	saltOriginEnv      saltOrigin = "环境"
	saltOriginBuild    saltOrigin = "构建注入"
)

// resolveSalt 按「环境变量 > ldflags > 内嵌默认」选择盐，并返回来源。
// 空白值视为未设置。
func resolveSalt(env, build, fallback string) (string, saltOrigin) {
	if v := strings.TrimSpace(env); v != "" {
		return v, saltOriginEnv
	}
	if v := strings.TrimSpace(build); v != "" {
		return v, saltOriginBuild
	}
	return fallback, saltOriginEmbedded
}

// settingsStore 在 config.LoadSettings/SaveSettings 之上记录最后一次成功值，
// 让退出清理可以幂等 flush，而不会用启动时的旧值覆盖用户中途的修改。
// 音量不在 config.Settings 内（该文件既有字段未改动），用同目录的 volume.json
// 单独持久化；TUI 通过可选 VolumeStore 接口读写。
type settingsStore struct {
	mu         sync.Mutex
	path       string
	volumePath string
	last       config.Settings
	volume     int
	load       error
	volumeErr  error
	saveFn     func(config.Settings) error
	closed     bool
}

const defaultVolume = 60

func newSettingsStore(path string, fallback config.Settings) *settingsStore {
	s := &settingsStore{
		path:       path,
		volumePath: filepath.Join(filepath.Dir(path), "volume.json"),
		last:       fallback.Normalize(),
	}
	s.saveFn = func(v config.Settings) error { return config.SaveSettings(path, v) }
	if loaded, err := config.LoadSettings(path); err == nil {
		s.last = loaded.Normalize()
	} else {
		s.last = loaded.Normalize()
		s.load = err
	}
	s.volume, s.volumeErr = loadVolumeFile(s.volumePath)
	return s
}

// LoadVolume 返回持久化音量（0..100）；文件缺失时用默认 60。
func (s *settingsStore) LoadVolume() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.volume, s.volumeErr
}

// SaveVolume 即时写入音量，供 TUI 调整后调用。
func (s *settingsStore) SaveVolume(volume int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("设置存储已关闭")
	}
	volume = clampVolume(volume)
	if err := saveVolumeFile(s.volumePath, volume); err != nil {
		return err
	}
	s.volume = volume
	s.volumeErr = nil
	return nil
}

// Flush 在退出前再写一次最后成功值，兼容文件被外部改坏的情况。
func (s *settingsStore) Flush() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	if err := s.saveFn(s.last); err != nil {
		return err
	}
	if s.volumeErr != nil {
		return nil // volume.json 读取失败时不覆盖用户可能仍有效的旧文件。
	}
	return saveVolumeFile(s.volumePath, s.volume)
}

func clampVolume(volume int) int {
	if volume < 0 {
		return 0
	}
	if volume > 100 {
		return 100
	}
	return volume
}

// volumeFile 是 volume.json 的线格式，独立于 config.Settings。
type volumeFile struct {
	Volume int `json:"volume"`
}

func loadVolumeFile(path string) (int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return defaultVolume, nil
		}
		return defaultVolume, err
	}
	var v volumeFile
	if err := json.Unmarshal(data, &v); err != nil {
		return defaultVolume, fmt.Errorf("解析音量设置 %s: %w", path, err)
	}
	return clampVolume(v.Volume), nil
}

func saveVolumeFile(path string, volume int) error {
	data, err := json.MarshalIndent(volumeFile{Volume: clampVolume(volume)}, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writeFileAtomic(path, data, 0o644)
}

// writeFileAtomic 用「临时文件 + rename」原子替换，避免半写入。
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-volume-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

func (s *settingsStore) Load() (config.Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.last, s.load
}

func (s *settingsStore) Save(v config.Settings) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("设置存储已关闭")
	}
	v = v.Normalize()
	if err := s.saveFn(v); err != nil {
		return err
	}
	s.last = v
	return nil
}
