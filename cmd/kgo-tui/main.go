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
	// 后台补设备 dfid、刷新 token；不阻塞首帧，失败只影响后续在线能力。
	app.startSessionRefresh()

	opts := []tui.Option{
		tui.WithTheme(app.Theme),
		tui.WithSettingsStore(app.Store),
	}
	if app.API != nil {
		opts = append(opts, tui.WithAPI(app.API))
	}
	program := tea.NewProgram(tui.New(app.Playback, opts...))

	code := 0
	if _, runErr := program.Run(); runErr != nil && !errors.Is(runErr, tea.ErrProgramKilled) {
		fmt.Fprintln(os.Stderr, "kgo-tui 运行失败:", runErr)
		code = 1
	}

	// q 确认、Ctrl+C、SIGTERM 都先回到这里：停后台刷新、关引擎、flush 设置、恢复终端。
	app.Close()
	return code
}
