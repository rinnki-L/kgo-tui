package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"
)

// Session 是登录会话。Token/Cookie 只写入 0600 文件，绝不能进日志。
type Session struct {
	Token    string    `json:"token"`
	Cookie   string    `json:"cookie,omitempty"`
	UserID   string    `json:"user_id"`
	Nickname string    `json:"nickname,omitempty"`
	DeviceID string    `json:"device_id,omitempty"`
	VIPType  string    `json:"vip_type,omitempty"`
	VIPToken string    `json:"vip_token,omitempty"`
	T1       string    `json:"t1,omitempty"`
	SavedAt  time.Time `json:"saved_at"`
}

// LoadSession 读取会话。文件不存在、解析失败或内容不完整都按未登录处理：
// 返回 ok=false 与错误（供日志记录），调用方继续以未登录状态启动。
// 本函数绝不写文件，因此损坏的旧会话不会被覆盖。
func LoadSession(path string) (s Session, ok bool, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Session{}, false, nil
		}
		return Session{}, false, err
	}
	var loaded Session
	if err := json.Unmarshal(data, &loaded); err != nil {
		return Session{}, false, fmt.Errorf("解析会话 %s: %w", path, err)
	}
	if loaded.Token == "" {
		return Session{}, false, errors.New("会话缺少 token")
	}
	return loaded, true, nil
}

// SaveSession 原子写入会话，权限 0600，目录 0700。
func SaveSession(path string, s Session) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return atomicWrite(path, data, 0o600)
}

// ClearSession 删除会话文件。文件本就不存在时不算错误。
func ClearSession(path string) error {
	err := os.Remove(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
