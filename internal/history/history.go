// Package history 负责本地播放历史的持久化：按曲目去重、最新在前、最多 30 条。
//
// 概念版酷狗没有历史读取端点，因此这里只记录本次运行真正起播过的曲目。
// 数据写入 XDG 数据目录，文件权限 0600、目录权限 0700，并采用「临时文件 + rename」原子写。
package history

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/rinnki-L/kgo-tui/internal/config"
)

// maxEntries 是本地播放历史保留的上限。
const maxEntries = 30

// Entry 是一条播放历史，字段与 kugou.Song 对齐，PlayedAt 记录起播时间。
type Entry struct {
	Hash     string        `json:"hash"`
	Title    string        `json:"title"`
	Artists  []string      `json:"artists"`
	Album    string        `json:"album"`
	Duration time.Duration `json:"duration"`
	CoverURL string        `json:"cover_url"`
	PlayedAt time.Time     `json:"played_at"`
}

// Store 管理一个历史文件。所有方法都可被多个 goroutine 并发调用。
// 零值 Store 没有可用的 Path，请优先使用 New / NewAt。
type Store struct {
	Path string // 历史文件路径

	mu sync.Mutex // 保护 Load/Add/Clear 的读-改-写序列
}

// anonymousID 是未登录时使用的历史文件标识。
const anonymousID = "anonymous"

// dataDir 返回 XDG 数据目录下的 kgo-tui 目录；解析失败时尽量退回 XDG 变量。
func dataDir() string {
	if p, err := config.Resolve(); err == nil {
		return p.DataDir
	}
	if v := os.Getenv("XDG_DATA_HOME"); v != "" && filepath.IsAbs(v) {
		return filepath.Join(v, "kgo-tui")
	}
	return filepath.Join("kgo-tui")
}

// DefaultPath 返回旧版单文件历史路径：<XDG 数据目录>/kgo-tui/history.json。
// 运行时按账号隔离请使用 DefaultPathFor / UserStore；保留这个函数是为了兼容
// 已有测试与旧文件。
func DefaultPath() string {
	return filepath.Join(dataDir(), "history.json")
}

// DefaultPathFor 返回指定账号的历史文件路径：
// <XDG 数据目录>/kgo-tui/history-<userid>.json；空 userID 使用 anonymous。
func DefaultPathFor(userID string) string {
	return PathForUser(dataDir(), userID)
}

// PathForUser 在给定数据目录下返回指定账号的历史文件路径。
func PathForUser(dir, userID string) string {
	return filepath.Join(dir, "history-"+userFileID(userID)+".json")
}

// userFileID 把账号 ID 规范成安全的文件名片段：只保留字母、数字、'-' 与 '_'，
// 其余字符替换为 '_'，避免路径分隔符或控制字符进入路径。
func userFileID(userID string) string {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return anonymousID
	}
	var b strings.Builder
	b.Grow(len(userID))
	lastUnderscore := false
	for _, r := range userID {
		safe := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_'
		if safe {
			b.WriteRune(r)
			lastUnderscore = false
			continue
		}
		if !lastUnderscore {
			b.WriteByte('_')
			lastUnderscore = true
		}
	}
	id := strings.Trim(b.String(), "_")
	if id == "" {
		return anonymousID
	}
	return id
}

// New 使用默认（旧版单文件）路径创建 Store。
func New() *Store {
	return NewAt(DefaultPath())
}

// NewForUser 使用默认数据目录下指定账号的历史文件创建 Store。
func NewForUser(userID string) *Store {
	return NewAt(DefaultPathFor(userID))
}

// NewAt 使用指定路径创建 Store，便于测试与自定义数据目录。
func NewAt(path string) *Store {
	return &Store{Path: path}
}

// UserStore 按账号定位历史文件，并对同一个文件复用同一个 Store，
// 让读-改-写序列在账号切换期间仍然串行。零值时使用默认 XDG 数据目录。
type UserStore struct {
	Dir string // 数据目录，通常为 <XDG 数据目录>/kgo-tui

	mu     sync.Mutex
	stores map[string]*Store
}

// NewUserStore 使用默认 XDG 数据目录创建 UserStore。
func NewUserStore() *UserStore {
	return NewUserStoreAt(dataDir())
}

// NewUserStoreAt 在指定数据目录创建 UserStore，便于测试与自定义路径。
func NewUserStoreAt(dir string) *UserStore {
	return &UserStore{Dir: dir, stores: map[string]*Store{}}
}

// Path 返回指定账号的历史文件路径；空 userID 表示未登录。
func (s *UserStore) Path(userID string) string {
	dir := s.Dir
	if dir == "" {
		dir = dataDir()
	}
	return PathForUser(dir, userID)
}

func (s *UserStore) store(userID string) *Store {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stores == nil {
		s.stores = map[string]*Store{}
	}
	path := s.Path(userID)
	if st, ok := s.stores[path]; ok {
		return st
	}
	st := NewAt(path)
	s.stores[path] = st
	return st
}

// Load 读取指定账号的历史；空 userID 使用 anonymous 文件。
func (s *UserStore) Load(userID string) ([]Entry, error) {
	return s.store(userID).Load()
}

// Add 向指定账号的历史记录一次起播。
func (s *UserStore) Add(userID string, entry Entry) error {
	return s.store(userID).Add(entry)
}

// Clear 清空指定账号的历史文件。
func (s *UserStore) Clear(userID string) error {
	return s.store(userID).Clear()
}

// Load 读取历史。文件不存在时返回空列表且无错误；文件损坏时返回空列表和一条
// 可读错误（供调用方记日志），并且绝不改动原文件。
func (s *Store) Load() ([]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadLocked()
}

// Add 记录一次起播：按 Hash 去重（同 Hash 的旧记录被移除），新记录置于最前，
// 只保留最新的 maxEntries 条。若现有文件损坏，返回错误且不覆盖原文件。
func (s *Store) Add(entry Entry) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	entries, err := s.loadLocked()
	if err != nil {
		// 损坏的旧文件不覆盖：交给调用方记录错误并决定是否 Clear。
		return err
	}

	kept := make([]Entry, 0, len(entries)+1)
	kept = append(kept, entry) // 最新在前
	for _, old := range entries {
		if old.Hash == entry.Hash {
			continue // 去重，同一个 Hash 只留最新一次
		}
		kept = append(kept, old)
	}
	if len(kept) > maxEntries {
		kept = kept[:maxEntries]
	}
	return s.writeLocked(kept)
}

// Clear 清空历史：删除历史文件。文件本就不存在时不算错误。
func (s *Store) Clear() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	err := os.Remove(s.Path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// loadLocked 是 Load 的无锁内部版本，调用方须持有 s.mu。
func (s *Store) loadLocked() ([]Entry, error) {
	data, err := os.ReadFile(s.Path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return []Entry{}, nil
		}
		return []Entry{}, fmt.Errorf("读取播放历史 %s: %w", s.Path, err)
	}
	var entries []Entry
	if err := json.Unmarshal(data, &entries); err != nil {
		return []Entry{}, fmt.Errorf("解析播放历史 %s: %w", s.Path, err)
	}
	if entries == nil { // JSON 为 null
		return []Entry{}, nil
	}
	return entries, nil
}

// writeLocked 把整个列表原子写回文件，调用方须持有 s.mu。
func (s *Store) writeLocked(entries []Entry) error {
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return atomicWrite(s.Path, data, 0o600)
}

// atomicWrite 用「临时文件 + rename」原子替换目标文件，目录 0700、文件 0600。
// 临时文件在写入前 chmod 到目标权限，写完 fsync 文件与目录后再 rename。
func atomicWrite(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		// rename 成功后 Remove 会失败，忽略即可。
		_ = os.Remove(tmpName)
	}()

	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}
