package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRedactTextRemovesSecretsAndQuery(t *testing.T) {
	raw := `cookie: dfid=abc123; token=SECRETTOKEN value qrcode=QRKEYQRKEY ` +
		`url https://gateway.kugou.com/v2/login?qrcode=QRKEYQRKEY&token=SECRETTOKEN` +
		` signature=SIGSECRET`
	got := redactText(raw)

	for _, secret := range []string{"SECRETTOKEN", "QRKEYQRKEY", "SIGSECRET", "dfid=abc123", "?qrcode="} {
		if strings.Contains(got, secret) {
			t.Fatalf("脱敏后仍含 %q: %s", secret, got)
		}
	}
	if !strings.Contains(got, "https://gateway.kugou.com/v2/login") {
		t.Fatalf("应保留 URL host+path，实际: %s", got)
	}
	if strings.Contains(got, "gateway.kugou.com/v2/login?") {
		t.Fatalf("URL 查询串未去除: %s", got)
	}
}

func TestLoggerWritesPrivateDailyRotatedFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")
	now := time.Date(2026, 12, 10, 8, 0, 0, 0, time.Local)
	lg, err := newLogger(dir, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}

	lg.logf("第一行 token=%s", "SECRETTOKEN")
	now = now.Add(24 * time.Hour)
	lg.logf("第二天 qrcode=%s", "QRKEYQRKEY")
	if err := lg.Close(); err != nil {
		t.Fatal(err)
	}
	// Close 幂等。
	if err := lg.Close(); err != nil {
		t.Fatal(err)
	}

	first := filepath.Join(dir, "kgo-tui-2026-12-10.log")
	second := filepath.Join(dir, "kgo-tui-2026-12-11.log")
	for _, path := range []string{first, second} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("缺少日志文件 %s: %v", path, err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("%s 权限 = %o, want 600", path, info.Mode().Perm())
		}
	}
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("日志目录权限异常: %v %v", info, err)
	}

	data, err := os.ReadFile(first)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "SECRETTOKEN") {
		t.Fatalf("日志文件泄露 token: %s", data)
	}
	data, err = os.ReadFile(second)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "QRKEYQRKEY") {
		t.Fatalf("日志文件泄露二维码 key: %s", data)
	}
	if !strings.Contains(string(data), "第二天") {
		t.Fatalf("第二天日志未写入新文件: %s", data)
	}
}
