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
	program := tea.NewProgram(tui.New(app.Playback, opts...), imageProgramOptions(app.Settings.ImageProtocol)...)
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

// imageProtocolLaunch 描述启动时如何把设置里的图片协议交给 Bubble Tea：
// Protocol 是最终协议，Force 为 true 表示用 tea.WithImageProtocol 强制指定，
// 为 false 表示交给 Bubble Tea 自动探测（auto/off）。
type imageProtocolLaunch struct {
	Protocol tea.ImageProtocol
	Force    bool
}

// planImageProtocol 把持久化设置映射为启动参数。
//
// Bubble Tea v2 的协议选择依据（模块源码，go env GOMODCACHE 下
// charm.land/bubbletea/v2@v2.3.0）：
//   - options.go:165-169 WithImageProtocol 直接写 Program.imageProtocol 字段；
//   - tea.go:635-636 该字段即「图像如何绘制」；
//   - image_detect.go:206-213 finishImageQuery 在 imageProtocol != Auto 时
//     直接采用它、跳过探测；image_detect.go:92 非 Auto 时也不再发探测查询。
//
// 结论：Kitty / iTerm2 / Sixel / 半块四种协议都可以被强制指定；自动则完全交由
// 探测。关闭不是一种协议，而是在渲染层不放 View.Images（见 tui viewImages），
// 启动层按自动处理即可。
func planImageProtocol(setting string) imageProtocolLaunch {
	switch setting {
	case "kitty":
		return imageProtocolLaunch{Protocol: tea.ImageProtocolKitty, Force: true}
	case "iterm2":
		return imageProtocolLaunch{Protocol: tea.ImageProtocolITerm2, Force: true}
	case "sixel":
		return imageProtocolLaunch{Protocol: tea.ImageProtocolSixel, Force: true}
	case "half":
		return imageProtocolLaunch{Protocol: tea.ImageProtocolHalfBlocks, Force: true}
	default:
		// auto、off、空值与非法值都交给自动探测；off 的图像抑制在 UI 层完成。
		return imageProtocolLaunch{Protocol: tea.ImageProtocolAuto, Force: false}
	}
}

// imageProgramOptions 返回启动 Program 时应追加的图像协议选项；
// 只有具体协议才生成强制选项，自动/关闭返回 nil。
func imageProgramOptions(setting string) []tea.ProgramOption {
	plan := planImageProtocol(setting)
	if !plan.Force {
		return nil
	}
	return []tea.ProgramOption{tea.WithImageProtocol(plan.Protocol)}
}
