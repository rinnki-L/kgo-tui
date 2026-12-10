package kugou

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/rinnki-L/kgo-tui/internal/config"
)

// Device 是概念版 lite 的设备指纹。首次生成后固定复用；
// dfid 由 register_dev 返回，取播放地址前必须已有。
type Device struct {
	GUID         string `json:"guid"` // UUID v4（或上游 md5 后的 32 位 hex）
	DEV          string `json:"dev"`  // 10 位大写设备标识
	MAC          string `json:"mac"`  // 默认 02:00:00:00:00:00
	WEBGL        string `json:"webgl"`
	DFID         string `json:"dfid,omitempty"`
	RegisteredAt int64  `json:"registered_at,omitempty"` // Unix 秒，仅作参考
}

// IsUUIDv4 判断字符串是否为标准 UUID v4。
func IsUUIDv4(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		case 14:
			if c != '4' {
				return false
			}
		case 19:
			if c != '8' && c != '9' && c != 'a' && c != 'b' &&
				c != 'A' && c != 'B' && c != 'C' && c != 'D' && c != 'E' && c != 'F' {
				return false
			}
		default:
			if !isHex(c) {
				return false
			}
		}
	}
	return true
}

func isHex(c rune) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

// FingerprintGUID 返回用于 mid 与 register_dev 的 GUID：
// 合法 v4 先取 MD5，其余原样使用（与上游 server.js 一致）。
func (d Device) FingerprintGUID() string {
	if IsUUIDv4(d.GUID) {
		return MD5String(d.GUID)
	}
	return d.GUID
}

// Mid 计算设备 mid：MD5(处理后 GUID) 的 32 位 hex 当作 128 位大整数转十进制。
func (d Device) Mid() string {
	return ComputeMid(d.GUID)
}

// ComputeMid 按 GUID 计算 mid；合法 v4 会先取一次 MD5。
func ComputeMid(guid string) string {
	if strings.TrimSpace(guid) == "" {
		return ""
	}
	fingerprint := guid
	if IsUUIDv4(guid) {
		fingerprint = MD5String(guid)
	}
	digest := MD5String(fingerprint)
	n, ok := new(big.Int).SetString(digest, 16)
	if !ok {
		return ""
	}
	return n.String()
}

// Validate 检查设备指纹是否完整可用。DFID 为空是合法的（尚未注册）。
func (d Device) Validate() error {
	problems := make([]string, 0, 4)
	if strings.TrimSpace(d.GUID) == "" {
		problems = append(problems, "缺少 guid")
	}
	if len(d.DEV) != 10 {
		problems = append(problems, "dev 必须为 10 位")
	}
	if _, err := net.ParseMAC(d.MAC); err != nil {
		problems = append(problems, "mac 格式无效")
	}
	if strings.TrimSpace(d.WEBGL) == "" {
		problems = append(problems, "缺少 webgl")
	}
	if len(problems) > 0 {
		return fmt.Errorf("设备指纹无效: %s", strings.Join(problems, "，"))
	}
	return nil
}

// Ensure 补齐缺失或明显损坏的字段，已有合法值保持不变。
// r 为 nil 时使用 crypto/rand.Reader。
func (d *Device) Ensure(r io.Reader) error {
	if r == nil {
		r = rand.Reader
	}
	if strings.TrimSpace(d.GUID) == "" {
		guid, err := NewUUIDv4(r)
		if err != nil {
			return err
		}
		d.GUID = guid
	}
	if len(d.DEV) != 10 {
		dev, err := RandomString(r, 10)
		if err != nil {
			return err
		}
		d.DEV = strings.ToUpper(dev)
	}
	if _, err := net.ParseMAC(d.MAC); err != nil {
		d.MAC = "02:00:00:00:00:00"
	}
	if strings.TrimSpace(d.WEBGL) == "" {
		webgl, err := RandomUint64Decimal(r)
		if err != nil {
			return err
		}
		d.WEBGL = webgl
	}
	return nil
}

// NewDevice 生成一组新设备指纹（未注册，DFID 为空）。
func NewDevice(r io.Reader) (Device, error) {
	if r == nil {
		r = rand.Reader
	}
	var d Device
	if err := d.Ensure(r); err != nil {
		return Device{}, err
	}
	return d, nil
}

// NewUUIDv4 生成标准 UUID v4。
func NewUUIDv4(r io.Reader) (string, error) {
	var b [16]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return "", fmt.Errorf("生成 UUID: %w", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	var out [36]byte
	hex.Encode(out[0:8], b[0:4])
	out[8] = '-'
	hex.Encode(out[9:13], b[4:6])
	out[13] = '-'
	hex.Encode(out[14:18], b[6:8])
	out[18] = '-'
	hex.Encode(out[19:23], b[8:10])
	out[23] = '-'
	hex.Encode(out[24:36], b[10:16])
	return string(out[:]), nil
}

const randomAlphabet = "0123456789" + "ABCDEFGHIJKLMNOPQRSTUVWXYZ"

// RandomString 从与上游相同的字符池取 n 个字符（大小写由调用方决定）。
func RandomString(r io.Reader, n int) (string, error) {
	if r == nil {
		r = rand.Reader
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return "", fmt.Errorf("生成随机字符串: %w", err)
	}
	for i := range buf {
		buf[i] = randomAlphabet[int(buf[i])%len(randomAlphabet)]
	}
	return string(buf), nil
}

// RandomUint64Decimal 生成 uint64 十进制字符串（非浏览器环境的上游做法）。
func RandomUint64Decimal(r io.Reader) (string, error) {
	if r == nil {
		r = rand.Reader
	}
	var b [8]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return "", fmt.Errorf("生成 WebGL 指纹: %w", err)
	}
	return strconv.FormatUint(binary.BigEndian.Uint64(b[:]), 10), nil
}

// DeviceStore 把设备指纹持久化到 config 目录下的 device.json（0600）。
type DeviceStore struct {
	Path string
}

// DeviceStoreFor 使用 internal/config 已解析的路径：<ConfigDir>/device.json。
func DeviceStoreFor(paths config.Paths) *DeviceStore {
	return &DeviceStore{Path: filepath.Join(paths.ConfigDir, "device.json")}
}

// Load 读取设备指纹。文件不存在按未创建处理，返回 ok=false 且无错误。
func (s *DeviceStore) Load() (d Device, ok bool, err error) {
	if s == nil || s.Path == "" {
		return Device{}, false, nil
	}
	data, err := os.ReadFile(s.Path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Device{}, false, nil
		}
		return Device{}, false, err
	}
	if err := json.Unmarshal(data, &d); err != nil {
		return Device{}, false, fmt.Errorf("解析设备文件 %s: %w", s.Path, err)
	}
	if err := d.Validate(); err != nil {
		return Device{}, false, fmt.Errorf("设备文件 %s: %w", s.Path, err)
	}
	return d, true, nil
}

// Save 原子写入设备指纹，权限 0600。
func (s *DeviceStore) Save(d Device) error {
	if s == nil || s.Path == "" {
		return errors.New("kugou: 未配置设备文件路径")
	}
	data, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return atomicWriteDevice(s.Path, data)
}

// LoadOrCreateDevice 优先读取已有设备；没有时生成并落盘，保证跨进程复用。
func LoadOrCreateDevice(store *DeviceStore, r io.Reader) (Device, bool, error) {
	if store != nil {
		d, ok, err := store.Load()
		if err != nil {
			return Device{}, false, err
		}
		if ok {
			if ensureErr := d.Ensure(r); ensureErr != nil {
				return Device{}, false, ensureErr
			}
			return d, false, nil
		}
	}
	d, err := NewDevice(r)
	if err != nil {
		return Device{}, false, err
	}
	if store != nil {
		if err := store.Save(d); err != nil {
			return Device{}, false, err
		}
	}
	return d, true, nil
}

func atomicWriteDevice(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".device-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if err := tmp.Chmod(0o600); err != nil {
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
