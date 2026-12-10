package config

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func newTestAccountStore(t *testing.T) (*AccountStore, string) {
	t.Helper()
	base := t.TempDir()
	store := NewAccountStore(filepath.Join(base, "accounts"), filepath.Join(base, "session.json"))
	return store, store.legacyPath
}

func mustSession(t *testing.T, path string, sess Session) {
	t.Helper()
	if err := SaveSession(path, sess); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}
}

func mustFileMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat(%s): %v", path, err)
	}
	if got := fi.Mode().Perm(); got != want {
		t.Errorf("%s 权限 = %o, want %o", path, got, want)
	}
}

func TestSessionVIPAndT1RoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.json")
	want := Session{
		Token:    "token",
		Cookie:   "c=1",
		UserID:   "42",
		Nickname: "小明",
		VIPType:  "6",
		VIPToken: "vip-token",
		T1:       "t1-value",
		SavedAt:  time.Now(),
	}
	mustSession(t, path, want)

	got, ok, err := LoadSession(path)
	if err != nil || !ok {
		t.Fatalf("LoadSession: ok=%v err=%v", ok, err)
	}
	if got.VIPType != want.VIPType || got.VIPToken != want.VIPToken || got.T1 != want.T1 {
		t.Fatalf("VIP/T1 字段未保留: %+v", got)
	}
}

func TestLoadOldSessionWithoutVIPFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.json")
	old := []byte(`{"token":"abc","user_id":"42","saved_at":"2026-01-01T00:00:00Z"}`)
	if err := os.WriteFile(path, old, 0o600); err != nil {
		t.Fatal(err)
	}
	got, ok, err := LoadSession(path)
	if err != nil || !ok {
		t.Fatalf("旧会话应可读取: ok=%v err=%v", ok, err)
	}
	if got.VIPType != "" || got.VIPToken != "" || got.T1 != "" {
		t.Fatalf("缺失字段应为空: %+v", got)
	}
}

func TestAccountStoreMigratesLegacySession(t *testing.T) {
	store, legacy := newTestAccountStore(t)
	sess := Session{
		Token:    "legacy-token",
		UserID:   "42",
		Nickname: "旧用户",
		VIPType:  "6",
		SavedAt:  time.Now(),
	}
	mustSession(t, legacy, sess)

	list, err := store.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list.Items) != 1 || list.Items[0].UserID != "42" {
		t.Fatalf("迁移后账号列表 = %+v", list)
	}
	if list.ActiveUserID != "42" {
		t.Fatalf("ActiveUserID = %q, want 42", list.ActiveUserID)
	}
	if list.Items[0].Nickname != "旧用户" || list.Items[0].VIPType != "6" {
		t.Fatalf("迁移元数据丢失: %+v", list.Items[0])
	}

	// 账号会话文件已生成，旧 session.json 仍保留且内容未变。
	mustFileMode(t, store.sessionPath("42"), 0o600)
	if _, err := os.Stat(legacy); err != nil {
		t.Fatalf("旧 session.json 不应被删除: %v", err)
	}
	active, ok, err := store.ActiveSession()
	if err != nil || !ok {
		t.Fatalf("ActiveSession: ok=%v err=%v", ok, err)
	}
	if active.Token != "legacy-token" {
		t.Fatalf("激活会话 token = %q", active.Token)
	}
}

func TestAccountFilesPermissions(t *testing.T) {
	store, _ := newTestAccountStore(t)
	sess := Session{Token: "secret", UserID: "42", Nickname: "小明", SavedAt: time.Now()}
	if err := store.Save(sess); err != nil {
		t.Fatalf("Save: %v", err)
	}

	mustFileMode(t, store.dir, 0o700)
	mustFileMode(t, store.accountsFile(), 0o600)
	mustFileMode(t, store.sessionPath("42"), 0o600)
	mustFileMode(t, store.legacyPath, 0o600)

	data, err := os.ReadFile(store.accountsFile())
	if err != nil {
		t.Fatal(err)
	}
	if string(data) == "" {
		t.Fatal("accounts.json 为空")
	}
	if bytes.Contains(data, []byte("secret")) {
		t.Fatal("accounts.json 不应包含 token")
	}
}

func TestAccountStoreSwitchMirrorsLegacySession(t *testing.T) {
	store, legacy := newTestAccountStore(t)
	a := Session{Token: "token-a", UserID: "1", Nickname: "A", SavedAt: time.Now()}
	b := Session{Token: "token-b", UserID: "2", Nickname: "B", SavedAt: time.Now()}
	if err := store.Save(a); err != nil {
		t.Fatalf("Save A: %v", err)
	}
	if err := store.Save(b); err != nil {
		t.Fatalf("Save B: %v", err)
	}

	if err := store.Switch("1"); err != nil {
		t.Fatalf("Switch: %v", err)
	}
	list, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if list.ActiveUserID != "1" || len(list.Items) != 2 {
		t.Fatalf("切换后列表 = %+v", list)
	}
	mirrored, ok, err := LoadSession(legacy)
	if err != nil || !ok {
		t.Fatalf("镜像会话: ok=%v err=%v", ok, err)
	}
	if mirrored.Token != "token-a" {
		t.Fatalf("镜像 token = %q, want token-a", mirrored.Token)
	}
	// 两个账号的会话文件都还在，切换不复制、不删除。
	bSess, ok, err := store.LoadAccountSession("2")
	if err != nil || !ok || bSess.Token != "token-b" {
		t.Fatalf("B 会话被改动: %+v ok=%v err=%v", bSess, ok, err)
	}

	if err := store.Switch("不存在"); err == nil {
		t.Fatal("切换到不存在账号应失败")
	}
	after, _ := store.List()
	if after.ActiveUserID != "1" {
		t.Fatalf("失败切换改动了激活指针: %q", after.ActiveUserID)
	}
}

func TestAccountStoreSwitchRollsBackOnLegacyMirrorFailure(t *testing.T) {
	store, legacy := newTestAccountStore(t)
	a := Session{Token: "token-a", UserID: "1", Nickname: "A", SavedAt: time.Now()}
	b := Session{Token: "token-b", UserID: "2", Nickname: "B", SavedAt: time.Now()}
	if err := store.Save(a); err != nil {
		t.Fatalf("Save A: %v", err)
	}
	if err := store.Save(b); err != nil {
		t.Fatalf("Save B: %v", err)
	}
	// 让旧 session.json 镜像写入必然失败：把目标路径换成目录。
	if err := os.Remove(legacy); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(legacy, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := store.Switch("1"); err == nil {
		t.Fatal("镜像写入失败时 Switch 应报错")
	}
	after, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if after.ActiveUserID != "2" {
		t.Fatalf("镜像失败后应回滚激活指针到原账号 2，实际 %q", after.ActiveUserID)
	}
}

func TestAccountStoreRemove(t *testing.T) {
	store, legacy := newTestAccountStore(t)
	a := Session{Token: "token-a", UserID: "1", SavedAt: time.Now()}
	b := Session{Token: "token-b", UserID: "2", SavedAt: time.Now()}
	if err := store.Save(a); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(b); err != nil {
		t.Fatal(err)
	}

	if err := store.Remove("1"); err != nil {
		t.Fatalf("Remove 非激活账号: %v", err)
	}
	if _, err := os.Stat(store.sessionPath("1")); !os.IsNotExist(err) {
		t.Fatalf("账号 1 会话文件应被删除: %v", err)
	}
	if _, ok, _ := store.Find("1"); ok {
		t.Fatal("账号 1 仍在列表")
	}
	mirrored, ok, err := LoadSession(legacy)
	if err != nil || !ok || mirrored.Token != "token-b" {
		t.Fatalf("删除非激活账号后镜像 = %+v ok=%v err=%v", mirrored, ok, err)
	}

	if err := store.Remove("2"); err != nil {
		t.Fatalf("Remove 激活账号: %v", err)
	}
	list, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 0 || list.ActiveUserID != "" {
		t.Fatalf("删除激活账号后列表 = %+v", list)
	}
	if _, ok, _ := store.ActiveSession(); ok {
		t.Fatal("没有激活账号时不应返回会话")
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatalf("激活账号删除后旧镜像应清除: %v", err)
	}

	if err := store.Remove("不存在"); err != nil {
		t.Fatalf("删除不存在账号应为幂等成功: %v", err)
	}
}

func TestCorruptAccountsFallBackToLegacy(t *testing.T) {
	store, legacy := newTestAccountStore(t)
	mustSession(t, legacy, Session{Token: "legacy-token", UserID: "42", SavedAt: time.Now()})
	if err := os.MkdirAll(store.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	corrupt := []byte(`{"items": [`)
	if err := os.WriteFile(store.accountsFile(), corrupt, 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := store.List(); err == nil {
		t.Fatal("损坏的账号列表应返回错误")
	}
	active, ok, err := store.ActiveSession()
	if err != nil || !ok {
		t.Fatalf("损坏时回退旧会话: ok=%v err=%v", ok, err)
	}
	if active.Token != "legacy-token" {
		t.Fatalf("回退 token = %q", active.Token)
	}
	after, err := os.ReadFile(store.accountsFile())
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(corrupt) {
		t.Fatalf("损坏的 accounts.json 被覆盖: %q", after)
	}

	// 账号列表正常但激活账号的会话损坏时，切换应拒绝而不是写入坏状态。
	store2, _ := newTestAccountStore(t)
	if err := store2.Save(Session{Token: "a", UserID: "1", SavedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := store2.Save(Session{Token: "b", UserID: "2", SavedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	bad := []byte(`{"token":`)
	if err := os.WriteFile(store2.sessionPath("1"), bad, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store2.Switch("1"); err == nil {
		t.Fatal("切换到损坏会话的账号应失败")
	}
	list, _ := store2.List()
	if list.ActiveUserID != "2" {
		t.Fatalf("失败切换改动了激活指针: %q", list.ActiveUserID)
	}
}

func TestMigrationFailureKeepsLegacyFile(t *testing.T) {
	base := t.TempDir()
	legacy := filepath.Join(base, "session.json")
	sess := Session{Token: "legacy-token", UserID: "42", SavedAt: time.Now()}
	mustSession(t, legacy, sess)
	before, err := os.ReadFile(legacy)
	if err != nil {
		t.Fatal(err)
	}

	// 让 accounts 目录路径被一个普通文件占用，MkdirAll 必然失败。
	blockedDir := filepath.Join(base, "accounts")
	if err := os.WriteFile(blockedDir, []byte("not a dir"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := NewAccountStore(blockedDir, legacy)

	if _, err := store.List(); err == nil {
		t.Fatal("导入失败应返回错误")
	}
	after, err := os.ReadFile(legacy)
	if err != nil {
		t.Fatalf("导入失败删除了旧文件: %v", err)
	}
	if string(after) != string(before) {
		t.Fatalf("导入失败改动了旧文件: %q", after)
	}

	active, ok, err := store.ActiveSession()
	if err != nil || !ok || active.Token != "legacy-token" {
		t.Fatalf("导入失败应回退旧单账号: %+v ok=%v err=%v", active, ok, err)
	}
}

func TestAccountSaveKeepsVIPMetadata(t *testing.T) {
	store, _ := newTestAccountStore(t)
	sess := Session{
		Token:    "secret",
		UserID:   "42",
		Nickname: "小明",
		VIPType:  "6",
		VIPToken: "vip",
		T1:       "t1",
		SavedAt:  time.Now(),
	}
	if err := store.Save(sess); err != nil {
		t.Fatal(err)
	}
	item, ok, err := store.Active()
	if err != nil || !ok {
		t.Fatalf("Active: ok=%v err=%v", ok, err)
	}
	if item.VIPType != "6" || item.Nickname != "小明" {
		t.Fatalf("账号元数据 = %+v", item)
	}
	loaded, ok, err := store.LoadAccountSession("42")
	if err != nil || !ok {
		t.Fatalf("LoadAccountSession: ok=%v err=%v", ok, err)
	}
	if loaded.VIPToken != "vip" || loaded.T1 != "t1" {
		t.Fatalf("账号会话 VIP/T1 丢失: %+v", loaded)
	}
}
