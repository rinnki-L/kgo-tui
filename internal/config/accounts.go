package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// SavedAccount 是账号列表里的展示用元数据，和 kugou.SavedAccount 的 JSON
// 结构保持一致。config 不能 import kugou（kugou 依赖 config），所以在这里
// 重复声明；字段变化时两边要同步。这里绝不包含 token，避免账号列表被日志
// 或界面误打印。
type SavedAccount struct {
	UserID      string    `json:"user_id"`
	Nickname    string    `json:"nickname,omitempty"`
	PhoneMasked string    `json:"phone_masked,omitempty"`
	VIPType     string    `json:"vip_type,omitempty"`
	LastLoginAt time.Time `json:"last_login_at,omitempty"`
}

// Accounts 是 accounts.json 的内容：账号列表与当前激活账号。
type Accounts struct {
	Items        []SavedAccount `json:"items"`
	ActiveUserID string         `json:"active_user_id,omitempty"`
}

// Active 返回当前激活账号。ActiveUserID 为空或不在列表中时 ok=false。
func (a Accounts) Active() (SavedAccount, bool) {
	if a.ActiveUserID == "" {
		return SavedAccount{}, false
	}
	return a.Find(a.ActiveUserID)
}

// Find 按 userid 查找账号。
func (a Accounts) Find(userID string) (SavedAccount, bool) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return SavedAccount{}, false
	}
	for _, item := range a.Items {
		if item.UserID == userID {
			return item, true
		}
	}
	return SavedAccount{}, false
}

// normalize 去掉空 userid 与重复项，并丢弃指向不存在账号的激活指针。
func (a Accounts) normalize() Accounts {
	seen := make(map[string]bool, len(a.Items))
	items := a.Items[:0]
	for _, item := range a.Items {
		id := strings.TrimSpace(item.UserID)
		if id == "" || seen[id] {
			continue
		}
		item.UserID = id
		seen[id] = true
		items = append(items, item)
	}
	a.Items = items
	if a.ActiveUserID != "" {
		if _, ok := a.Find(a.ActiveUserID); !ok {
			a.ActiveUserID = ""
		}
	}
	return a
}

// upsert 更新或追加账号元数据，保留已有的手机号脱敏值。
func (a Accounts) upsert(item SavedAccount) Accounts {
	for i := range a.Items {
		if a.Items[i].UserID == item.UserID {
			item.PhoneMasked = a.Items[i].PhoneMasked
			a.Items[i] = item
			return a
		}
	}
	a.Items = append(a.Items, item)
	return a
}

// AccountStore 管理多账号存储：
//
//	<dir>/accounts.json          账号列表与激活指针（0600）
//	<dir>/session-<userid>.json  每个账号的会话（0600）
//
// 旧版单账号文件 legacySessionPath（通常是 <ConfigDir>/session.json）继续
// 保留并镜像当前激活账号，供旧版本回退读取。
type AccountStore struct {
	dir        string
	legacyPath string
}

// NewAccountStore 构造多账号存储。legacySessionPath 为空时只使用多账号文件。
func NewAccountStore(accountsDir, legacySessionPath string) *AccountStore {
	return &AccountStore{dir: accountsDir, legacyPath: legacySessionPath}
}

// AccountStore 返回当前 Paths 对应的多账号存储。
func (p Paths) AccountStore() *AccountStore {
	return NewAccountStore(p.AccountsDir, p.SessionFile)
}

func (s *AccountStore) accountsFile() string {
	return filepath.Join(s.dir, "accounts.json")
}

func (s *AccountStore) sessionPath(userID string) string {
	return filepath.Join(s.dir, "session-"+strings.TrimSpace(userID)+".json")
}

func validateUserID(userID string) error {
	id := strings.TrimSpace(userID)
	if id == "" {
		return errors.New("账号 userid 为空")
	}
	if id == "." || id == ".." || strings.ContainsAny(id, `/\`) || strings.ContainsRune(id, 0) {
		return fmt.Errorf("账号 userid 含非法字符: %q", id)
	}
	return nil
}

// ensureDir 创建账号目录并强制 0700。
func (s *AccountStore) ensureDir() error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	return os.Chmod(s.dir, 0o700)
}

// read 读取账号列表。文件不存在返回 existed=false 且不报错；内容损坏时
// 原样保留文件并返回错误，调用方可回退旧单账号会话。
func (s *AccountStore) read() (a Accounts, existed bool, err error) {
	data, err := os.ReadFile(s.accountsFile())
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Accounts{}, false, nil
		}
		return Accounts{}, false, err
	}
	if err := json.Unmarshal(data, &a); err != nil {
		return Accounts{}, true, fmt.Errorf("解析账号列表 %s: %w", s.accountsFile(), err)
	}
	return a.normalize(), true, nil
}

// write 原子写入账号列表，权限 0600。
func (s *AccountStore) write(a Accounts) error {
	if err := s.ensureDir(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(a.normalize(), "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return atomicWrite(s.accountsFile(), data, 0o600)
}

// List 返回账号列表。accounts.json 不存在且旧单账号会话存在时，先把它导入
// 为首个账号并设为激活；导入失败返回错误，旧文件保持不动。
func (s *AccountStore) List() (Accounts, error) {
	a, _, err := s.load(true)
	return a, err
}

func (s *AccountStore) load(migrate bool) (Accounts, bool, error) {
	a, existed, err := s.read()
	if err != nil {
		return Accounts{}, true, err
	}
	if existed {
		return a, true, nil
	}
	if !migrate {
		return Accounts{}, false, nil
	}
	migrated, err := s.migrateLegacy()
	return migrated, false, err
}

// migrateLegacy 把旧 session.json 导入为第一个账号。先写账号会话文件，再写
// 账号列表；任一步失败都保留旧文件，调用方继续走单账号路径。
func (s *AccountStore) migrateLegacy() (Accounts, error) {
	if s.legacyPath == "" {
		return Accounts{}, nil
	}
	sess, ok, err := LoadSession(s.legacyPath)
	if err != nil {
		return Accounts{}, fmt.Errorf("迁移旧会话: %w", err)
	}
	if !ok {
		return Accounts{}, nil
	}
	if err := validateUserID(sess.UserID); err != nil {
		return Accounts{}, fmt.Errorf("迁移旧会话: %w", err)
	}
	if err := s.ensureDir(); err != nil {
		return Accounts{}, err
	}
	if err := SaveSession(s.sessionPath(sess.UserID), sess); err != nil {
		return Accounts{}, err
	}
	a := Accounts{
		Items:        []SavedAccount{accountFromSession(sess)},
		ActiveUserID: sess.UserID,
	}
	if err := s.write(a); err != nil {
		return Accounts{}, err
	}
	// 旧 session.json 不删除，继续作为激活账号的镜像。
	return a, nil
}

func accountFromSession(sess Session) SavedAccount {
	at := sess.SavedAt
	if at.IsZero() {
		at = time.Now().UTC()
	}
	return SavedAccount{
		UserID:      sess.UserID,
		Nickname:    sess.Nickname,
		VIPType:     sess.VIPType,
		LastLoginAt: at,
	}
}

// Active 返回当前激活账号；没有账号或激活指针无效时 ok=false。
func (s *AccountStore) Active() (SavedAccount, bool, error) {
	a, err := s.List()
	if err != nil {
		return SavedAccount{}, false, err
	}
	item, ok := a.Active()
	return item, ok, nil
}

// Find 按 userid 查找已保存账号。
func (s *AccountStore) Find(userID string) (SavedAccount, bool, error) {
	a, err := s.List()
	if err != nil {
		return SavedAccount{}, false, err
	}
	item, ok := a.Find(userID)
	return item, ok, nil
}

// Save 保存一个账号的会话并设为激活。会话文件先落盘，再更新账号列表，
// 最后把激活会话镜像到旧 session.json。账号列表损坏时拒绝覆盖。
func (s *AccountStore) Save(sess Session) error {
	sess.UserID = strings.TrimSpace(sess.UserID)
	if strings.TrimSpace(sess.Token) == "" {
		return errors.New("保存账号：会话缺少 token")
	}
	if err := validateUserID(sess.UserID); err != nil {
		return fmt.Errorf("保存账号：%w", err)
	}

	a, existed, err := s.load(true)
	if err != nil {
		if existed {
			return err
		}
		// 旧会话损坏导致迁移失败：本次是新登录，按全新账号列表开始。
		a = Accounts{}
	}

	if err := SaveSession(s.sessionPath(sess.UserID), sess); err != nil {
		return err
	}
	a = a.upsert(accountFromSession(sess))
	a.ActiveUserID = sess.UserID
	if err := s.write(a); err != nil {
		return err
	}
	if s.legacyPath == "" {
		return nil
	}
	return SaveSession(s.legacyPath, sess)
}

// Switch 切换激活账号：只改激活指针并重写旧 session.json 镜像，不复制会话。
// 目标账号的会话文件缺失或损坏时拒绝切换，避免把损坏状态设成当前账号。
func (s *AccountStore) Switch(userID string) error {
	userID = strings.TrimSpace(userID)
	if err := validateUserID(userID); err != nil {
		return err
	}
	a, err := s.List()
	if err != nil {
		return err
	}
	if _, ok := a.Find(userID); !ok {
		return fmt.Errorf("账号不存在: %s", userID)
	}
	sess, ok, err := LoadSession(s.sessionPath(userID))
	if err != nil {
		return fmt.Errorf("读取账号 %s 的会话: %w", userID, err)
	}
	if !ok {
		return fmt.Errorf("账号 %s 的登录会话缺失或无效", userID)
	}

	a.ActiveUserID = userID
	previous := a
	previous.ActiveUserID = ""
	// 记录旧激活指针，写入失败时回滚，避免磁盘上的激活账号与数据层不一致。
	if old, ok := s.readActive(); ok {
		previous.ActiveUserID = old
	}
	if err := s.write(a); err != nil {
		return err
	}
	if s.legacyPath == "" {
		return nil
	}
	if err := SaveSession(s.legacyPath, sess); err != nil {
		// 镜像会话写失败时账号列表已改；回滚到旧激活指针，保持磁盘状态一致。
		if rbErr := s.write(previous); rbErr != nil {
			return fmt.Errorf("%w（回滚激活账号失败: %v）", err, rbErr)
		}
		return err
	}
	return nil
}

// readActive 读取当前激活指针，供回滚使用；列表损坏时视为没有旧指针。
func (s *AccountStore) readActive() (string, bool) {
	a, _, err := s.read()
	if err != nil {
		return "", false
	}
	return a.ActiveUserID, a.ActiveUserID != ""
}

// Remove 删除账号及其会话文件。删除激活账号时清空激活指针并清掉旧
// session.json 镜像；删除其他账号不影响当前登录。账号不存在时视为成功。
func (s *AccountStore) Remove(userID string) error {
	userID = strings.TrimSpace(userID)
	if err := validateUserID(userID); err != nil {
		return err
	}
	a, err := s.List()
	if err != nil {
		return err
	}
	idx := -1
	for i := range a.Items {
		if a.Items[i].UserID == userID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil
	}
	wasActive := a.ActiveUserID == userID
	a.Items = append(a.Items[:idx], a.Items[idx+1:]...)
	if wasActive {
		a.ActiveUserID = ""
	}

	if err := os.Remove(s.sessionPath(userID)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := s.write(a); err != nil {
		return err
	}
	if wasActive {
		return ClearSession(s.legacyPath)
	}
	return nil
}

// LoadAccountSession 读取指定账号的会话。
func (s *AccountStore) LoadAccountSession(userID string) (Session, bool, error) {
	if err := validateUserID(userID); err != nil {
		return Session{}, false, err
	}
	return LoadSession(s.sessionPath(userID))
}

// ActiveSession 读取当前激活账号的会话。多账号文件缺失、损坏、迁移失败或
// 激活账号的会话无效时，回退到旧 session.json，保证旧版单账号仍能启动。
func (s *AccountStore) ActiveSession() (Session, bool, error) {
	a, aerr := s.List()
	if aerr == nil {
		if item, ok := a.Active(); ok {
			sess, ok, err := LoadSession(s.sessionPath(item.UserID))
			if err == nil && ok {
				return sess, true, nil
			}
		}
	}
	if s.legacyPath == "" {
		if aerr != nil {
			return Session{}, false, aerr
		}
		return Session{}, false, nil
	}
	sess, ok, lerr := LoadSession(s.legacyPath)
	if lerr != nil {
		if aerr != nil {
			return Session{}, false, aerr
		}
		return Session{}, false, lerr
	}
	return sess, ok, nil
}
