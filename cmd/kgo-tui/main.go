package main

import (
	"errors"
	"fmt"
	"os"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/config"
	"github.com/rinnki-L/kgo-tui/internal/tui"
)

func main() {
	os.Exit(run())
}

// 启动提示文案：与状态栏页面状态并存，10 秒或首次按键后消失。
const (
	startupAudioFallback = "无音频设备，使用静默播放"
	startupLoginExpired  = "登录已失效，请重新扫码"
)

// run 是完整启动链路：解析 XDG → 加载设置/主题/会话 → 装配真实实现 →
// 注入 TUI → 进入事件循环 → 统一退出清理。返回值即进程退出码。
func run() int {
	settings := config.DefaultSettings()
	paths, err := config.Resolve()
	if err != nil {
		fmt.Fprintln(os.Stderr, "警告: 无法解析配置路径，使用默认设置:", err)
		paths = config.ResolveHome(os.Getenv, ".")
	}
	if err := paths.EnsureDirs(); err != nil {
		fmt.Fprintln(os.Stderr, "警告: 无法创建配置目录:", err)
	}
	if loaded, err := config.LoadSettings(paths.SettingsFile); err != nil {
		fmt.Fprintln(os.Stderr, "警告: 设置解析失败，使用默认值:", err)
	} else {
		settings = loaded
	}

	app := assemble(paths, settings, assembleDeps{})
	// 桌面集成（MPRIS）是可选项：无会话总线/名字被占用时静默降级，不影响 TUI。
	app.Desktop = startDesktop(app)

	opts := tuiOptions(app)
	if app.Desktop != nil {
		opts = append(opts, tui.WithDesktopPort(&desktopPortAdapter{rt: app.Desktop}))
	}
	program := tea.NewProgram(tui.New(app.Playback, opts...))
	// MPRIS 请求经 program.Send 进入 TUI 主循环，与键盘走同一套播放/队列路径。
	if app.Desktop != nil {
		app.Desktop.setSender(program.Send)
	}
	// 后台补设备 dfid、刷新 token；不阻塞首帧，失败只影响后续在线能力。
	// 刷新发现未登录时，通过 NoticeMsg 把一次性提示送进运行中的状态栏。
	app.startSessionRefresh(func(text string) {
		program.Send(tui.NoticeMsg{Text: text})
	})

	code := 0
	if _, runErr := program.Run(); runErr != nil && !errors.Is(runErr, tea.ErrProgramKilled) {
		fmt.Fprintln(os.Stderr, "kgo-tui 运行失败:", runErr)
		code = 1
	}

	// q 确认、Ctrl+C、SIGTERM 都先回到这里：停后台刷新、关引擎、flush 设置、恢复终端。
	app.Close()
	return code
}

// tuiOptions 把装配结果注入 TUI。封面缓存与数据层共享同一份设置/客户端，
// 音频回退时额外播报一条一次性启动提示。拆成函数便于在测试里断言注入路径。
func tuiOptions(a *app) []tui.Option {
	opts := []tui.Option{
		tui.WithTheme(a.Theme),
	}
	// 日志先于设置存储注入：设置读取失败时原始错误只进脱敏日志。
	if a.Logger != nil {
		opts = append(opts, tui.WithErrorLogger(a.Logger.logf))
	}
	opts = append(opts,
		tui.WithSettingsStore(a.Store),
		tui.WithImageCache(a.Cache),
		tui.WithVolume(a.Volume),
		tui.WithAuthState(a.Authenticated),
		tui.WithQRExportDir(a.Paths.CacheDir),
	)
	if a.History != nil {
		opts = append(opts, tui.WithHistoryStore(a.History))
	}
	if a.API != nil {
		opts = append(opts, tui.WithAPI(a.API))
	}
	if a.Accounts != nil {
		opts = append(opts, tui.WithAccounts(a.Accounts))
	}
	if a.AccountSwitcher != nil {
		opts = append(opts, tui.WithAccountSwitcher(a.AccountSwitcher))
	}
	if sms, ok := a.API.(tui.SMSLoginAPI); ok {
		opts = append(opts, tui.WithSMS(sms))
	}
	if a.AudioFallback {
		opts = append(opts, tui.WithStartupNotice(startupAudioFallback))
	}
	return opts
}
