package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestResolveHomeXDG(t *testing.T) {
	env := map[string]string{
		"XDG_CONFIG_HOME": "/xdg/config",
		"XDG_CACHE_HOME":  "/xdg/cache",
		"XDG_DATA_HOME":   "/xdg/data",
	}
	p := ResolveHome(func(k string) string { return env[k] }, "/home/alice")

	if got, want := p.ConfigDir, "/xdg/config/kgo-tui"; got != want {
		t.Errorf("ConfigDir = %q, want %q", got, want)
	}
	if got, want := p.CacheDir, "/xdg/cache/kgo-tui"; got != want {
		t.Errorf("CacheDir = %q, want %q", got, want)
	}
	if got, want := p.DataDir, "/xdg/data/kgo-tui"; got != want {
		t.Errorf("DataDir = %q, want %q", got, want)
	}
	if got, want := p.LogDir, "/xdg/data/kgo-tui/logs"; got != want {
		t.Errorf("LogDir = %q, want %q", got, want)
	}
	if got, want := p.SettingsFile, "/xdg/config/kgo-tui/config.json"; got != want {
		t.Errorf("SettingsFile = %q, want %q", got, want)
	}
	if got, want := p.SessionFile, "/xdg/config/kgo-tui/session.json"; got != want {
		t.Errorf("SessionFile = %q, want %q", got, want)
	}
	if got, want := p.AccountsDir, "/xdg/config/kgo-tui/accounts"; got != want {
		t.Errorf("AccountsDir = %q, want %q", got, want)
	}
	if got, want := p.AccountsFile, "/xdg/config/kgo-tui/accounts/accounts.json"; got != want {
		t.Errorf("AccountsFile = %q, want %q", got, want)
	}
}

func TestResolveHomeFallbackAndRelativeXDG(t *testing.T) {
	env := map[string]string{
		"XDG_CONFIG_HOME": "relative/config", // 非绝对路径按规范忽略
		"XDG_CACHE_HOME":  "",
	}
	p := ResolveHome(func(k string) string { return env[k] }, "/home/bob")
	if got, want := p.ConfigDir, "/home/bob/.config/kgo-tui"; got != want {
		t.Errorf("ConfigDir = %q, want %q", got, want)
	}
	if got, want := p.CacheDir, "/home/bob/.cache/kgo-tui"; got != want {
		t.Errorf("CacheDir = %q, want %q", got, want)
	}
	if got, want := p.DataDir, "/home/bob/.local/share/kgo-tui"; got != want {
		t.Errorf("DataDir = %q, want %q", got, want)
	}
}

func TestEnsureDirsModes(t *testing.T) {
	base := t.TempDir()
	p := Paths{
		ConfigDir: filepath.Join(base, "config"),
		CacheDir:  filepath.Join(base, "cache"),
		DataDir:   filepath.Join(base, "data"),
		LogDir:    filepath.Join(base, "data", "logs"),
	}
	if err := p.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs: %v", err)
	}
	for _, dir := range []string{p.ConfigDir, p.CacheDir, p.DataDir, p.LogDir} {
		fi, err := os.Stat(dir)
		if err != nil {
			t.Fatalf("Stat(%s): %v", dir, err)
		}
		if got := fi.Mode().Perm(); got != 0o700 {
			t.Errorf("%s 权限 = %o, want 700", dir, got)
		}
	}
}

func TestSaveSettingsPermissionsAndRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config", "config.json")
	s := DefaultSettings()
	s.Quality = "flac"
	s.Shuffle = true
	if err := SaveSettings(path, s); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if got := fi.Mode().Perm(); got != 0o644 {
		t.Errorf("设置权限 = %o, want 644", got)
	}
	loaded, err := LoadSettings(path)
	if err != nil {
		t.Fatalf("LoadSettings: %v", err)
	}
	if loaded.Quality != "flac" || !loaded.Shuffle {
		t.Fatalf("round trip = %+v", loaded)
	}
}

func TestLoadSettingsDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.json")
	s, err := LoadSettings(path)
	if err != nil {
		t.Fatalf("missing settings should not error: %v", err)
	}
	if !reflect.DeepEqual(s, DefaultSettings()) {
		t.Fatalf("got %+v, want defaults", s)
	}

	bad := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(bad, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err = LoadSettings(bad)
	if err == nil {
		t.Fatal("corrupt settings should return error")
	}
	if !reflect.DeepEqual(s, DefaultSettings()) {
		t.Fatalf("corrupt settings got %+v, want defaults", s)
	}
}

func TestSessionRoundTripAndPermission(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.json")
	s := Session{Token: "secret-token", Cookie: "c=1", UserID: "42", Nickname: "小明", SavedAt: time.Now()}
	if err := SaveSession(path, s); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if got := fi.Mode().Perm(); got != 0o600 {
		t.Errorf("会话权限 = %o, want 600", got)
	}
	loaded, ok, err := LoadSession(path)
	if err != nil || !ok {
		t.Fatalf("LoadSession: ok=%v err=%v", ok, err)
	}
	if loaded.Token != "secret-token" || loaded.UserID != "42" {
		t.Fatalf("loaded = %+v", loaded)
	}
}

func TestCorruptSessionTreatedAsLoggedOutAndNotOverwritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.json")
	corrupt := []byte("{\"token\": \"abc\"") // 故意截断
	if err := os.WriteFile(path, corrupt, 0o600); err != nil {
		t.Fatal(err)
	}
	_, ok, err := LoadSession(path)
	if ok {
		t.Fatal("corrupt session should not be ok")
	}
	if err == nil {
		t.Fatal("corrupt session should report an error for the log")
	}
	after, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatalf("ReadFile: %v", readErr)
	}
	if string(after) != string(corrupt) {
		t.Fatalf("损坏的会话文件被改动: %q", after)
	}
}

func TestSessionWithoutTokenTreatedAsLoggedOut(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.json")
	if err := os.WriteFile(path, []byte(`{"user_id":"42"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, ok, err := LoadSession(path)
	if ok || err == nil {
		t.Fatalf("空 token 会话应视为未登录并报错，ok=%v err=%v", ok, err)
	}
}

func TestRedactURL(t *testing.T) {
	userinfo := "https://" + "user:pass" + "@h.example:8080/v1/song.mp3?token=deadbeef"
	cases := []struct {
		in   string
		want string
	}{
		{userinfo, "https://h.example:8080/v1/song.mp3"},
		{"http://h.example/a?k=v", "http://h.example/a"},
		{"", ""},
		{"not a url", "[无效 URL]"},
	}
	for _, c := range cases {
		if got := RedactURL(c.in); got != c.want {
			t.Errorf("RedactURL(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestRedactCredential(t *testing.T) {
	cases := map[string]string{
		"":                "",
		"abc":             "***",
		"abcd":            "***",
		"abcdef":          "abcd…",
		"very-long-token": "very…",
	}
	for in, want := range cases {
		if got := RedactCredential(in); got != want {
			t.Errorf("RedactCredential(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRedactQuery(t *testing.T) {
	if got := RedactQuery("https://h/a?token=1"); strings.Contains(got, "token") {
		t.Fatalf("RedactQuery leaked token: %q", got)
	}
}
