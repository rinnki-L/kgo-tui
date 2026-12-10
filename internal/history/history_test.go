package history

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"
)

func TestDefaultPathXDG(t *testing.T) {
	base := t.TempDir()
	t.Setenv("XDG_DATA_HOME", base)
	if got, want := DefaultPath(), filepath.Join(base, "kgo-tui", "history.json"); got != want {
		t.Fatalf("DefaultPath() = %q, want %q", got, want)
	}
	if got := New().Path; got != DefaultPath() {
		t.Fatalf("New().Path = %q, want %q", got, DefaultPath())
	}
}

func TestLoadMissingIsEmpty(t *testing.T) {
	s := NewAt(filepath.Join(t.TempDir(), "未创建", "history.json"))
	entries, err := s.Load()
	if err != nil {
		t.Fatalf("缺失文件应无错误: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("缺失文件应返回空列表, got %+v", entries)
	}
}

func TestRoundTrip(t *testing.T) {
	played := time.Date(2026, 12, 10, 9, 30, 0, 0, time.UTC)
	want := []Entry{
		{
			Hash: "hash-1", Title: "歌一", Artists: []string{"甲", "乙"}, Album: "专辑一",
			Duration: 3*time.Minute + 12*time.Second, CoverURL: "https://img.example/1.jpg", PlayedAt: played,
		},
		{
			Hash: "hash-2", Title: "歌二", Artists: []string{"丙"}, Album: "专辑二",
			Duration: 215 * time.Second, CoverURL: "https://img.example/2.jpg", PlayedAt: played.Add(-time.Hour),
		},
	}
	s := NewAt(filepath.Join(t.TempDir(), "data", "history.json"))
	// 倒序写入，使最终顺序为 want（最新在前）。
	for i := len(want) - 1; i >= 0; i-- {
		if err := s.Add(want[i]); err != nil {
			t.Fatalf("Add(%d): %v", i, err)
		}
	}

	got, err := s.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("往返结果不一致\ngot  = %+v\nwant = %+v", got, want)
	}
}

func TestAddDedupAndNewestFirst(t *testing.T) {
	s := NewAt(filepath.Join(t.TempDir(), "history.json"))
	base := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	a := Entry{Hash: "a", Title: "A", Artists: []string{"甲"}, PlayedAt: base}
	b := Entry{Hash: "b", Title: "B", Artists: []string{"乙"}, PlayedAt: base.Add(time.Minute)}
	if err := s.Add(a); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(b); err != nil {
		t.Fatal(err)
	}
	a2 := a
	a2.Title = "A-最新"
	a2.PlayedAt = base.Add(2 * time.Minute)
	if err := s.Add(a2); err != nil {
		t.Fatal(err)
	}

	got, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("按 Hash 去重后应有 2 条, got %d: %+v", len(got), got)
	}
	if got[0].Hash != "a" || got[0].Title != "A-最新" {
		t.Fatalf("最新一次同 Hash 记录应置顶并更新, got %+v", got[0])
	}
	if got[1].Hash != "b" || got[1].Title != "B" {
		t.Fatalf("旧记录顺序不对, got %+v", got[1])
	}
}

func TestAddCap30(t *testing.T) {
	s := NewAt(filepath.Join(t.TempDir(), "history.json"))
	for i := 0; i < 35; i++ {
		if err := s.Add(Entry{Hash: fmt.Sprintf("h%02d", i), Title: fmt.Sprintf("歌%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != maxEntries {
		t.Fatalf("应只保留 %d 条, got %d", maxEntries, len(got))
	}
	if got[0].Hash != "h34" || got[len(got)-1].Hash != "h05" {
		t.Fatalf("上限截断后应保留最新的 30 条, 首=%q 末=%q", got[0].Hash, got[len(got)-1].Hash)
	}
}

func TestLoadCorruptKeepsFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	corrupt := []byte(`{"hash": `) // 截断的 JSON，且不是数组
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, corrupt, 0o600); err != nil {
		t.Fatal(err)
	}

	s := NewAt(path)
	got, err := s.Load()
	if err == nil {
		t.Fatal("损坏文件应返回可读错误")
	}
	if len(got) != 0 {
		t.Fatalf("损坏文件应返回空列表, got %+v", got)
	}
	after, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if !bytes.Equal(after, corrupt) {
		t.Fatalf("损坏文件被改动了: %q", after)
	}
}

func TestAddOnCorruptDoesNotOverwrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	corrupt := []byte("not json at all")
	if err := os.WriteFile(path, corrupt, 0o600); err != nil {
		t.Fatal(err)
	}

	s := NewAt(path)
	if err := s.Add(Entry{Hash: "h"}); err == nil {
		t.Fatal("损坏文件上的 Add 应返回错误")
	}
	after, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if !bytes.Equal(after, corrupt) {
		t.Fatalf("损坏文件被覆盖了: %q", after)
	}
}

func TestPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "kgo-tui")
	path := filepath.Join(dir, "history.json")
	// 预先存在的目录权限过宽，Add 应修正为 0700。
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	s := NewAt(path)
	if err := s.Add(Entry{Hash: "h"}); err != nil {
		t.Fatal(err)
	}

	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got != 0o600 {
		t.Errorf("文件权限 = %o, want 600", got)
	}
	di, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := di.Mode().Perm(); got != 0o700 {
		t.Errorf("目录权限 = %o, want 700", got)
	}
}

func TestClear(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	s := NewAt(path)
	if err := s.Add(Entry{Hash: "h"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Clear(); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Clear 后文件应不存在, err=%v", err)
	}
	entries, err := s.Load()
	if err != nil || len(entries) != 0 {
		t.Fatalf("Clear 后 Load = %+v, %v", entries, err)
	}
	// 重复清空不应报错。
	if err := s.Clear(); err != nil {
		t.Fatalf("重复 Clear: %v", err)
	}
}

func TestConcurrentAdd(t *testing.T) {
	s := NewAt(filepath.Join(t.TempDir(), "history.json"))
	const n = 60
	var wg sync.WaitGroup
	errCh := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			entry := Entry{
				Hash:     fmt.Sprintf("h%03d", i),
				Title:    fmt.Sprintf("歌%d", i),
				PlayedAt: time.Now(),
			}
			if err := s.Add(entry); err != nil {
				errCh <- err
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Errorf("并发 Add: %v", err)
	}

	got, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != maxEntries {
		t.Fatalf("并发写入后应保留 %d 条, got %d", maxEntries, len(got))
	}
	seen := make(map[string]bool, len(got))
	for _, e := range got {
		if seen[e.Hash] {
			t.Fatalf("出现重复 Hash: %q", e.Hash)
		}
		seen[e.Hash] = true
	}
}
