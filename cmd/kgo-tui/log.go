package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/rinnki-L/kgo-tui/internal/config"
)

// 日志按日写入 ~/.local/share/kgo-tui/logs/kgo-tui-YYYY-MM-DD.log（0600，目录 0700）。
// 所有写入都经过 redactText，禁止 token/cookie/二维码 key/带查询串 URL 落盘。

var (
	// logURLRe 匹配明文 URL；RedactURL 只保留 scheme/host/path。
	logURLRe = regexp.MustCompile(`(?i)\bhttps?://[^\s"'<>)\]]+`)
	// logSecretRe 匹配 key=value / key: value 形式的凭证与二维码 key。
	logSecretRe = regexp.MustCompile(`(?i)\b(token|cookie|qrcode|qr_key|qrkey|signature|authorization|password|secret)\b(\s*[:=]\s*)("[^"]*"|'[^']*'|[^\s,;&"')\]]+)`)
)

// logger 是带按日轮转的简单日志器；并发安全，Close 幂等。
type logger struct {
	mu     sync.Mutex
	dir    string
	day    string
	file   *os.File
	now    func() time.Time
	closed bool
}

// newLogger 创建日志器。目录无法写入时返回错误，由调用方回退到 stderr。
func newLogger(dir string, now func() time.Time) (*logger, error) {
	if now == nil {
		now = time.Now
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, err
	}
	l := &logger{dir: dir, now: now}
	if err := l.rotateLocked(); err != nil {
		return nil, err
	}
	return l, nil
}

func (l *logger) logf(format string, args ...any) {
	if l == nil {
		return
	}
	msg := redactText(fmt.Sprintf(format, args...))
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return
	}
	if l.day != l.now().Format("2006-01-02") {
		if err := l.rotateLocked(); err != nil {
			// 轮转失败时丢弃这一行，避免写进旧日期文件。
			return
		}
	}
	if l.file == nil {
		return
	}
	line := fmt.Sprintf("%s %s\n", l.now().Format("2006-01-02 15:04:05.000"), msg)
	_, _ = l.file.WriteString(line)
}

func (l *logger) rotateLocked() error {
	if l.file != nil {
		_ = l.file.Close()
		l.file = nil
	}
	day := l.now().Format("2006-01-02")
	path := filepath.Join(l.dir, "kgo-tui-"+day+".log")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	l.file = f
	l.day = day
	return nil
}

// Close 关闭日志文件；重复调用无副作用。
func (l *logger) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil
	}
	l.closed = true
	if l.file == nil {
		return nil
	}
	err := l.file.Close()
	l.file = nil
	return err
}

// redactText 是日志落盘前的最后一道脱敏：URL 去掉查询串与 userinfo，
// 凭证与二维码 key 只留占位符。
func redactText(s string) string {
	if s == "" {
		return ""
	}
	s = logSecretRe.ReplaceAllString(s, `$1$2***`)
	s = logURLRe.ReplaceAllStringFunc(s, config.RedactURL)
	return s
}

// stderrLogger 在日志目录不可用时兜底，仍然走同一脱敏逻辑。
type stderrLogger struct {
	mu sync.Mutex
}

func (l *stderrLogger) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	fmt.Fprintln(os.Stderr, redactText(fmt.Sprintf(format, args...)))
}

func (l *stderrLogger) Close() error { return nil }

// logSink 是装配层使用的最小日志接口，便于测试注入。
type logSink interface {
	logf(format string, args ...any)
	Close() error
}

// sanitizeForLog 供需要单独脱敏的字符串复用（测试与错误摘要）。
func sanitizeForLog(s string) string { return strings.TrimSpace(redactText(s)) }
