// Package config 负责 XDG 路径、设置与会话持久化，以及日志脱敏。
package config

import (
	"os"
	"path/filepath"
)

const appName = "kgo-tui"

// Paths 是本应用的 XDG 路径集合。
type Paths struct {
	ConfigDir    string // 设置与会话
	CacheDir     string // 封面、歌词、音频缓存
	DataDir      string // 队列快照等数据
	LogDir       string // 日志
	SettingsFile string // <ConfigDir>/config.json
	SessionFile  string // <ConfigDir>/session.json
	AccountsDir  string // <ConfigDir>/accounts
	AccountsFile string // <ConfigDir>/accounts/accounts.json
}

// Resolve 读取当前环境的 XDG 变量与用户主目录。
func Resolve() (Paths, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Paths{}, err
	}
	return ResolveHome(os.Getenv, home), nil
}

// ResolveHome 是 Resolve 的纯函数版本，便于测试。
// XDG 变量为空或不是绝对路径时按规范忽略，回落 ~/.config 等默认值。
func ResolveHome(getenv func(string) string, home string) Paths {
	configDir := xdgDir(getenv("XDG_CONFIG_HOME"), home, ".config")
	cacheDir := xdgDir(getenv("XDG_CACHE_HOME"), home, ".cache")
	dataDir := xdgDir(getenv("XDG_DATA_HOME"), home, ".local/share")
	return Paths{
		ConfigDir:    configDir,
		CacheDir:     cacheDir,
		DataDir:      dataDir,
		LogDir:       filepath.Join(dataDir, "logs"),
		SettingsFile: filepath.Join(configDir, "config.json"),
		SessionFile:  filepath.Join(configDir, "session.json"),
		AccountsDir:  filepath.Join(configDir, "accounts"),
		AccountsFile: filepath.Join(configDir, "accounts", "accounts.json"),
	}
}

func xdgDir(value, home, fallback string) string {
	if value != "" && filepath.IsAbs(value) {
		return filepath.Join(value, appName)
	}
	return filepath.Join(home, fallback, appName)
}

// EnsureDirs 创建所有需要的目录，权限 0700。
func (p Paths) EnsureDirs() error {
	for _, dir := range []string{p.ConfigDir, p.CacheDir, p.DataDir, p.LogDir, p.AccountsDir} {
		if dir == "" {
			continue
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			return err
		}
	}
	return nil
}
