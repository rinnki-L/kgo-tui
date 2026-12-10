package tui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/rinnki-L/kgo-tui/internal/history"
	"github.com/rinnki-L/kgo-tui/internal/kugou"
	"github.com/rinnki-L/kgo-tui/internal/kugou/fake"
	"github.com/rinnki-L/kgo-tui/internal/player"
)

// executeUntilIdle 递归执行命令与后续命令，跳过 tick 链，避免测试挂起。
func executeUntilIdle(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	queue := []tea.Cmd{cmd}
	for i := 0; len(queue) > 0; i++ {
		if i > 256 {
			t.Fatal("命令链未结束")
		}
		c := queue[0]
		queue = queue[1:]
		if c == nil {
			continue
		}
		msg := c()
		if batch, ok := msg.(tea.BatchMsg); ok {
			queue = append(queue, batch...)
			continue
		}
		switch msg.(type) {
		case tickMsg, startupNoticeMsg:
			continue
		}
		next, follow := m.Update(msg)
		m = next.(Model)
		queue = append(queue, follow)
	}
	return m
}

func historyTestModel(t *testing.T, store HistoryStore, opts ...Option) Model {
	t.Helper()
	all := append([]Option{WithHistoryStore(store)}, opts...)
	m := New(player.NewFake(), all...)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	return next.(Model)
}

func TestHistoryLoadsAnonymousAtStartup(t *testing.T) {
	dir := t.TempDir()
	store := history.NewUserStoreAt(dir)
	if err := store.Add("", history.Entry{Hash: "old", Title: "上次的歌"}); err != nil {
		t.Fatal(err)
	}
	m := historyTestModel(t, store)
	m = executeUntilIdle(t, m, m.Init())
	if len(m.history.songs) != 1 || m.history.songs[0].Title != "上次的歌" {
		t.Fatalf("启动未加载匿名历史: %+v", m.history.songs)
	}
	if _, err := os.Stat(filepath.Join(dir, "history-anonymous.json")); err != nil {
		t.Fatalf("匿名历史文件不存在: %v", err)
	}
}

func TestHistoryLoadsActiveAccountAtStartup(t *testing.T) {
	dir := t.TempDir()
	store := history.NewUserStoreAt(dir)
	if err := store.Add("1001", history.Entry{Hash: "a", Title: "账号一的歌"}); err != nil {
		t.Fatal(err)
	}
	accounts := newHubStore("1001", savedAccount("1001", "甲用户", "", true))
	m := historyTestModel(t, store, WithAPI(fake.New()), WithAuthState(true), WithAccounts(accounts))
	m = executeUntilIdle(t, m, m.Init())
	if m.historyUser != "1001" {
		t.Fatalf("启动历史账号 = %q, want 1001", m.historyUser)
	}
	if len(m.history.songs) != 1 || m.history.songs[0].Title != "账号一的歌" {
		t.Fatalf("启动未加载激活账号历史: %+v", m.history.songs)
	}
}

func TestHistoryWritesOnPlayback(t *testing.T) {
	dir := t.TempDir()
	store := history.NewUserStoreAt(dir)
	m := historyTestModel(t, store, WithAPI(fake.New()), WithAuthState(true))
	m = executeUntilIdle(t, m, m.Init())
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = executeUntilIdle(t, next, cmd)
	if len(m.history.songs) == 0 {
		t.Fatal("起播后内存历史为空")
	}
	entries, err := store.Load("")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Title != m.history.songs[0].Title {
		t.Fatalf("起播未写入历史文件: %+v", entries)
	}
	if entries[0].PlayedAt.IsZero() {
		t.Fatal("起播时间未写入")
	}
}

func TestHistoryPlaybackWritesActiveAccountFile(t *testing.T) {
	dir := t.TempDir()
	store := history.NewUserStoreAt(dir)
	accounts := newHubStore("1001", savedAccount("1001", "甲用户", "", true))
	m := historyTestModel(t, store, WithAPI(fake.New()), WithAuthState(true), WithAccounts(accounts))
	m = executeUntilIdle(t, m, m.Init())
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = executeUntilIdle(t, next, cmd)
	entries, err := store.Load("1001")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 || entries[0].Title != m.history.songs[0].Title {
		t.Fatalf("起播未写入账号 1001 历史: %+v", entries)
	}
	if anon, _ := store.Load(""); len(anon) != 0 {
		t.Fatalf("登录账号起播写入了 anonymous 文件: %+v", anon)
	}
}

func TestHistoryClearDeletesFile(t *testing.T) {
	dir := t.TempDir()
	store := history.NewUserStoreAt(dir)
	_ = store.Add("", history.Entry{Hash: "old", Title: "旧歌"})
	m := historyTestModel(t, store, WithAuthState(true))
	m = executeUntilIdle(t, m, m.Init())
	m, _ = press(t, m, keyPress('8', "8"))
	next, cmd := press(t, m, keyPress('h', "h"))
	m = executeUntilIdle(t, next, cmd)
	next, _ = press(t, m, keyPress('x', "x"))
	next, cmd = press(t, next, keyPress('y', "y"))
	m = executeUntilIdle(t, next, cmd)
	if len(m.history.songs) != 0 {
		t.Fatalf("清空后内存仍有 %d 条", len(m.history.songs))
	}
	path := store.Path("")
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("清空后文件仍存在: %v", err)
	}
	entries, err := store.Load("")
	if err != nil || len(entries) != 0 {
		t.Fatalf("清空后 Load = %+v, %v", entries, err)
	}
}

func TestHistorySwitchAccountLoadsOwnFile(t *testing.T) {
	dir := t.TempDir()
	store := history.NewUserStoreAt(dir)
	_ = store.Add("1001", history.Entry{Hash: "a", Title: "甲的歌"})
	_ = store.Add("1002", history.Entry{Hash: "b", Title: "乙的歌"})
	accounts := newHubStore("1001",
		savedAccount("1001", "甲用户", "", true),
		savedAccount("1002", "乙用户", "", false),
	)
	sw := &fakeSwitcher{store: accounts}
	m := accountHubModel(t, 120, 40, newAccountFakeAPI(), accounts, sw)
	m.historyStore = store
	m.historyUser = "1001"
	m.historyLoaded = true
	m.history.songs = []kugou.Song{{Hash: "old", Title: "切换前占位"}}

	next, _ := press(t, m, keyPress('j', "j"))
	next, cmd := press(t, next, keyPress(tea.KeyEnter, ""))
	m = executeUntilIdle(t, next, cmd)
	if m.historyUser != "1002" {
		t.Fatalf("切换后历史账号 = %q, want 1002", m.historyUser)
	}
	if len(m.history.songs) != 1 || m.history.songs[0].Title != "乙的歌" {
		t.Fatalf("切换后未加载账号 1002 的历史: %+v", m.history.songs)
	}

	// 再切回账号 1001，列表应换成甲的历史。
	m.accounts.active = "1002"
	next, cmd = press(t, m, keyPress('k', "k"))
	next, cmd = press(t, next, keyPress(tea.KeyEnter, ""))
	m = executeUntilIdle(t, next, cmd)
	if m.historyUser != "1001" || len(m.history.songs) != 1 || m.history.songs[0].Title != "甲的歌" {
		t.Fatalf("切回账号 1001 未加载对应历史: user=%q songs=%+v", m.historyUser, m.history.songs)
	}
}

func TestHistoryLogoutSwitchesToAnonymous(t *testing.T) {
	dir := t.TempDir()
	store := history.NewUserStoreAt(dir)
	_ = store.Add("", history.Entry{Hash: "anon", Title: "匿名的歌"})
	_ = store.Add("1001", history.Entry{Hash: "u1", Title: "登录的歌"})
	m := historyTestModel(t, store, WithAuthState(true))
	m.historyUser = "1001"
	m.historyLoaded = true
	m.history.songs = []kugou.Song{{Hash: "u1", Title: "登录的歌"}}
	m = executeUntilIdle(t, m, m.applyLoggedOut(true, nil))
	if m.historyUser != "" {
		t.Fatalf("退出登录后历史账号 = %q, want anonymous", m.historyUser)
	}
	if len(m.history.songs) != 1 || m.history.songs[0].Title != "匿名的歌" {
		t.Fatalf("退出登录后未加载匿名历史: %+v", m.history.songs)
	}
}

func TestHistoryCorruptFallsBackToMemory(t *testing.T) {
	dir := t.TempDir()
	store := history.NewUserStoreAt(dir)
	path := store.Path("")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := historyTestModel(t, store, WithAuthState(true))
	m = executeUntilIdle(t, m, m.Init())
	if m.historyErr == nil {
		t.Fatal("损坏文件应留下错误提示")
	}
	if len(m.history.songs) != 0 {
		t.Fatalf("损坏文件不应产生历史条目: %+v", m.history.songs)
	}

	// 起播仍记录在内存；写入失败只影响文件。
	next, cmd := press(t, m, keyPress('8', "8"))
	m = executeUntilIdle(t, next, cmd)
	next, cmd = press(t, m, keyPress('h', "h"))
	m = executeUntilIdle(t, next, cmd)
	m.recordHistory(kugou.Song{Hash: "h1", Title: "内存里的歌"})
	if len(m.history.songs) != 1 {
		t.Fatalf("损坏后内存历史 = %d, want 1", len(m.history.songs))
	}
	if frame := plainContent(m.View()); !strings.Contains(frame, "播放历史文件不可用") {
		t.Fatalf("历史页未提示文件不可用:\n%s", frame)
	}
}

type failingHistoryStore struct {
	err error
}

func (s failingHistoryStore) Load(string) ([]history.Entry, error) { return nil, s.err }
func (s failingHistoryStore) Add(string, history.Entry) error      { return s.err }
func (s failingHistoryStore) Clear(string) error                   { return s.err }

func TestHistoryWriteFailureKeepsMemoryAndWarns(t *testing.T) {
	store := failingHistoryStore{err: errors.New("磁盘只读")}
	m := historyTestModel(t, store, WithAuthState(true))
	m = executeUntilIdle(t, m, m.Init())
	cmd := m.recordHistory(kugou.Song{Hash: "h1", Title: "只读会话"})
	m = executeUntilIdle(t, m, cmd)
	if len(m.history.songs) != 1 || m.history.songs[0].Title != "只读会话" {
		t.Fatalf("写失败后内存历史丢失: %+v", m.history.songs)
	}
	if m.historyErr == nil {
		t.Fatal("写失败应记录错误")
	}
	next, _ := press(t, m, keyPress('8', "8"))
	next, cmd = press(t, next, keyPress('h', "h"))
	m = executeUntilIdle(t, next, cmd)
	if frame := plainContent(m.View()); !strings.Contains(frame, "播放历史文件不可用") {
		t.Fatalf("写失败后历史页未提示:\n%s", frame)
	}
}

func TestHistoryLoadSkipsBlankEntriesAndKeepsLimit(t *testing.T) {
	dir := t.TempDir()
	store := history.NewUserStoreAt(dir)
	for i := 0; i < historyLimit+10; i++ {
		_ = store.Add("", history.Entry{
			Hash:     "h" + itoa(i),
			Title:    "曲目" + itoa(i),
			PlayedAt: time.Now(),
		})
	}
	m := historyTestModel(t, store)
	m = executeUntilIdle(t, m, m.Init())
	if len(m.history.songs) != historyLimit {
		t.Fatalf("加载后历史上限 = %d, want %d", len(m.history.songs), historyLimit)
	}
	for _, song := range m.history.songs {
		if song.Title == "" && song.Hash == "" {
			t.Fatalf("空白条目进入历史: %+v", m.history.songs)
		}
	}
}
