package desktop

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultNotificationConfig(t *testing.T) {
	cfg := DefaultNotificationConfig()
	if !cfg.EnableNotifications {
		t.Fatal("通知默认应开启")
	}
	if cfg.NotifyTrackChange {
		t.Fatal("切歌通知默认应关闭")
	}
}

func TestLoadNotificationConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "desktop.json")

	t.Run("文件缺失用默认", func(t *testing.T) {
		cfg, err := LoadNotificationConfig(path)
		if err != nil {
			t.Fatalf("缺失文件不应报错: %v", err)
		}
		if cfg != DefaultNotificationConfig() {
			t.Fatalf("cfg = %+v", cfg)
		}
	})

	t.Run("部分字段保留默认", func(t *testing.T) {
		if err := os.WriteFile(path, []byte(`{"notify_track_change": true}`), 0o644); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadNotificationConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		if !cfg.EnableNotifications || !cfg.NotifyTrackChange {
			t.Fatalf("cfg = %+v", cfg)
		}
	})

	t.Run("关闭通知", func(t *testing.T) {
		if err := os.WriteFile(path, []byte(`{"enable_notifications": false}`), 0o644); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadNotificationConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.EnableNotifications || cfg.NotifyTrackChange {
			t.Fatalf("cfg = %+v", cfg)
		}
	})

	t.Run("解析失败用默认并报错", func(t *testing.T) {
		if err := os.WriteFile(path, []byte(`{`), 0o644); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadNotificationConfig(path)
		if err == nil {
			t.Fatal("损坏文件应返回错误")
		}
		if cfg != DefaultNotificationConfig() {
			t.Fatalf("cfg = %+v", cfg)
		}
	})
}
