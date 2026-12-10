package kugou

import (
	"bytes"
	"crypto/rand"
	"os"
	"strings"
	"testing"
)

func TestComputeMid(t *testing.T) {
	cases := []struct {
		guid string
		want string
	}{
		{"550e8400-e29b-41d4-a716-446655440000", "150330140572226157714874292511398898608"},
		{"abcdef0123456789abcdef0123456789", "35555085893254787475123488566710864545"},
	}
	for _, tc := range cases {
		if got := ComputeMid(tc.guid); got != tc.want {
			t.Errorf("ComputeMid(%q) = %s，期望 %s", tc.guid, got, tc.want)
		}
	}
	if !IsUUIDv4("550e8400-e29b-41d4-a716-446655440000") {
		t.Fatal("合法 UUID v4 未被识别")
	}
	if IsUUIDv4("550e8400-e29b-11d4-a716-446655440000") {
		t.Fatal("非 v4 UUID 被误判")
	}
}

func TestNewDeviceAndValidate(t *testing.T) {
	d, err := NewDevice(bytes.NewReader(bytes.Repeat([]byte{0x2a}, 64)))
	if err != nil {
		t.Fatal(err)
	}
	if !IsUUIDv4(d.GUID) {
		t.Fatalf("GUID 不是 v4: %q", d.GUID)
	}
	if len(d.DEV) != 10 || d.DEV != strings.ToUpper(d.DEV) {
		t.Fatalf("DEV 格式 = %q，期望 10 位大写", d.DEV)
	}
	if d.MAC != "02:00:00:00:00:00" {
		t.Fatalf("MAC 默认值 = %q", d.MAC)
	}
	if d.WEBGL == "" {
		t.Fatal("WEBGL 为空")
	}
	if err := d.Validate(); err != nil {
		t.Fatalf("生成后的设备应通过校验: %v", err)
	}
	if d.Mid() != ComputeMid(d.GUID) {
		t.Fatal("Device.Mid 与 ComputeMid 不一致")
	}
}

func TestDeviceEnsureFillsOnlyMissing(t *testing.T) {
	d := Device{GUID: "550e8400-e29b-41d4-a716-446655440000", DEV: "ABCDEFGHIJ", MAC: "02:00:00:00:00:00"}
	if err := d.Ensure(rand.Reader); err != nil {
		t.Fatal(err)
	}
	if d.GUID != "550e8400-e29b-41d4-a716-446655440000" || d.DEV != "ABCDEFGHIJ" {
		t.Fatal("Ensure 不应覆盖已有的合法值")
	}
	if d.WEBGL == "" {
		t.Fatal("Ensure 应补齐 WEBGL")
	}

	bad := Device{GUID: "x", DEV: "short", MAC: "nope"}
	if err := bad.Validate(); err == nil {
		t.Fatal("无效设备应校验失败")
	}
}

func TestDeviceStoreRoundTrip(t *testing.T) {
	store := &DeviceStore{Path: t.TempDir() + "/device.json"}
	d := Device{
		GUID: "550e8400-e29b-41d4-a716-446655440000", DEV: "ABCDEFGHIJ",
		MAC: "02:00:00:00:00:00", WEBGL: "42", DFID: "dfid-1",
	}
	if err := store.Save(d); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(store.Path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("device.json 权限 = %o，期望 600", info.Mode().Perm())
	}
	got, ok, err := store.Load()
	if err != nil || !ok {
		t.Fatalf("Load = %v, %v", ok, err)
	}
	if got != d {
		t.Fatalf("Load 结果 = %+v，期望 %+v", got, d)
	}
}

func TestLoadOrCreateDeviceReuse(t *testing.T) {
	store := &DeviceStore{Path: t.TempDir() + "/device.json"}
	first, created, err := LoadOrCreateDevice(store, rand.Reader)
	if err != nil || !created {
		t.Fatalf("首次创建 = %+v, created=%v, err=%v", first, created, err)
	}
	second, created, err := LoadOrCreateDevice(store, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if created {
		t.Fatal("第二次不应重新创建")
	}
	if second.GUID != first.GUID || second.DEV != first.DEV || second.WEBGL != first.WEBGL {
		t.Fatal("持久化的设备指纹未被复用")
	}
}
