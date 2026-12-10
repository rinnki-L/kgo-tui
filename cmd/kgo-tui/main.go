package main

import (
	"fmt"
	"os"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/config"
	"github.com/rinnki-L/kgo-tui/internal/player"
	"github.com/rinnki-L/kgo-tui/internal/theme"
	"github.com/rinnki-L/kgo-tui/internal/tui"
)

func main() {
	settings := config.DefaultSettings()
	if paths, err := config.Resolve(); err != nil {
		fmt.Fprintln(os.Stderr, "警告: 无法解析配置路径，使用默认设置:", err)
	} else {
		if err := paths.EnsureDirs(); err != nil {
			fmt.Fprintln(os.Stderr, "警告: 无法创建配置目录:", err)
		}
		loaded, err := config.LoadSettings(paths.SettingsFile)
		if err != nil {
			fmt.Fprintln(os.Stderr, "警告: 设置解析失败，使用默认值:", err)
		}
		settings = loaded
	}

	mode := theme.DetectMode(os.Getenv)
	if m, ok := theme.ParseMode(settings.Theme); ok {
		mode = m
	}

	playback := player.NewFake()
	defer func() { _ = playback.Close() }()

	program := tea.NewProgram(tui.New(playback, tui.WithTheme(theme.ForMode(mode))))
	if _, err := program.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "kgo-tui 启动失败:", err)
		os.Exit(1)
	}
}
