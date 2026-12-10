package desktop

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
)

// NotificationConfig 是通知开关，存放在独立的 desktop.json 里。
// 不并入 config.Settings：旧版本整文件回写 config.json 会丢字段，
// 与 volume.json 独立存放的理由相同（docs/desktop-integration.md §8.5）。
type NotificationConfig struct {
	EnableNotifications bool `json:"enable_notifications"` // 总开关，默认开
	NotifyTrackChange   bool `json:"notify_track_change"`  // 切歌通知，默认关
}

// DefaultNotificationConfig 返回文档约定的默认值：通知开、切歌关。
func DefaultNotificationConfig() NotificationConfig {
	return NotificationConfig{
		EnableNotifications: true,
		NotifyTrackChange:   false,
	}
}

// LoadNotificationConfig 读取 desktop.json。文件缺失返回默认值且无错误；
// 解析失败也返回默认值，同时返回错误供调用方记一条一次性警告，不覆盖原文件。
func LoadNotificationConfig(path string) (NotificationConfig, error) {
	cfg := DefaultNotificationConfig()
	if path == "" {
		return cfg, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return cfg, nil
		}
		return cfg, err
	}
	var stored struct {
		EnableNotifications *bool `json:"enable_notifications"`
		NotifyTrackChange   *bool `json:"notify_track_change"`
	}
	if err := json.Unmarshal(data, &stored); err != nil {
		return cfg, fmt.Errorf("解析桌面设置 %s: %w", path, err)
	}
	if stored.EnableNotifications != nil {
		cfg.EnableNotifications = *stored.EnableNotifications
	}
	if stored.NotifyTrackChange != nil {
		cfg.NotifyTrackChange = *stored.NotifyTrackChange
	}
	return cfg, nil
}
