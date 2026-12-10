package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/rinnki-L/kgo-tui/internal/config"
)

func TestSettingsStoreVolumeSidecar(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	store := newSettingsStore(path, config.DefaultSettings())

	if v, err := store.LoadVolume(); err != nil || v != defaultVolume {
		t.Fatalf("默认音量 = %d/%v, want %d", v, err, defaultVolume)
	}
	if err := store.SaveVolume(25); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, "volume.json"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Fatalf("volume.json 权限 = %v, want 0644", info.Mode().Perm())
	}

	reloaded := newSettingsStore(path, config.DefaultSettings())
	if v, err := reloaded.LoadVolume(); err != nil || v != 25 {
		t.Fatalf("重启后音量 = %d/%v, want 25", v, err)
	}
	if err := reloaded.SaveVolume(150); err != nil {
		t.Fatal(err)
	}
	if v, _ := reloaded.LoadVolume(); v != 100 {
		t.Fatalf("超上限音量 = %d, want 100", v)
	}
	if err := reloaded.SaveVolume(-5); err != nil {
		t.Fatal(err)
	}
	if v, _ := reloaded.LoadVolume(); v != 0 {
		t.Fatalf("负音量 = %d, want 0（静音）", v)
	}
}

func TestRestoreVolumeFromSettings(t *testing.T) {
	paths := testPaths(t)
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	store := newSettingsStore(paths.SettingsFile, config.DefaultSettings())
	if err := store.SaveVolume(30); err != nil {
		t.Fatal(err)
	}
	pb := &stubPlayback{}
	a := &app{Store: store, Playback: pb, Logger: &testLogger{}}
	a.restoreVolume()
	if a.Volume != 30 {
		t.Fatalf("恢复音量 = %d, want 30", a.Volume)
	}
	if pb.volume < 0.299 || pb.volume > 0.301 {
		t.Fatalf("启动时播放器音量 = %v, want 0.3", pb.volume)
	}
}

func TestCorruptVolumeFallsBackToDefault(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(filepath.Join(dir, "volume.json"), []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	store := newSettingsStore(path, config.DefaultSettings())
	v, err := store.LoadVolume()
	if err == nil {
		t.Fatal("损坏的 volume.json 应返回错误供日志记录")
	}
	if v != defaultVolume {
		t.Fatalf("损坏文件回落音量 = %d, want %d", v, defaultVolume)
	}
	pb := &stubPlayback{}
	a := &app{Store: store, Playback: pb, Logger: &testLogger{}}
	a.restoreVolume()
	if a.Volume != defaultVolume || pb.volume < 0.599 {
		t.Fatalf("损坏文件后音量 = %d / %v", a.Volume, pb.volume)
	}
}
