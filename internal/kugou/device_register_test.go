package kugou

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestRegisterDeviceFlow(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	pubDER, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	pubPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}))

	var captured struct {
		path   string
		part   string
		platid string
		uuid   string
		sig    string
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		portraitHex := r.URL.Query().Get("p")
		encrypted, err := hex.DecodeString(portraitHex)
		if err != nil {
			t.Errorf("p 不是 hex: %v", err)
			w.WriteHeader(500)
			return
		}
		plain, err := rsa.DecryptPKCS1v15(rand.Reader, priv, encrypted)
		if err != nil {
			t.Errorf("RSA 解密 p 失败: %v", err)
			w.WriteHeader(500)
			return
		}
		var portrait struct {
			AES   string          `json:"aes"`
			UID   json.RawMessage `json:"uid"`
			Token string          `json:"token"`
		}
		if err := json.Unmarshal(plain, &portrait); err != nil {
			t.Errorf("p 明文不是 JSON: %v", err)
			w.WriteHeader(500)
			return
		}
		if len(portrait.AES) != 6 || string(portrait.UID) != "0" {
			t.Errorf("会话串 = %+v", portrait)
		}
		payload, err := playlistAESDecrypt(decodeBase64(t, body), portrait.AES)
		if err != nil {
			t.Errorf("解密请求体失败: %v", err)
			w.WriteHeader(500)
			return
		}
		var device struct {
			UUID string `json:"uuid"`
			IMEI string `json:"imei"`
		}
		if err := json.Unmarshal(payload, &device); err != nil {
			t.Errorf("请求体明文不是 JSON: %v", err)
			w.WriteHeader(500)
			return
		}
		captured.path = r.URL.Path
		captured.part = r.URL.Query().Get("part")
		captured.platid = r.URL.Query().Get("platid")
		captured.uuid = device.UUID
		captured.sig = r.URL.Query().Get("signature")

		enc, err := playlistAESEncrypt(Object{
			{Key: "status", Value: 1},
			{Key: "data", Value: Object{{Key: "dfid", Value: "dfid-123"}}},
		}, portrait.AES)
		if err != nil {
			t.Errorf("加密响应失败: %v", err)
			w.WriteHeader(500)
			return
		}
		raw, _ := base64.StdEncoding.DecodeString(string(enc))
		_, _ = w.Write(raw)
	}))
	defer server.Close()

	store := &DeviceStore{Path: t.TempDir() + "/device.json"}
	cfg := DefaultConfig()
	cfg.BaseURL = server.URL
	cfg.RegisterBaseURL = server.URL
	cfg.RegisterPublicKey = pubPEM
	cfg.SignSalt = "testsalt"
	cfg.Device = Device{GUID: testGUID, DEV: "ABCDEFGHIJ", MAC: "02:00:00:00:00:00", WEBGL: "42"}
	cfg.DeviceStore = store
	cfg.Now = func() time.Time { return time.Unix(1700000000, 0) }
	c, err := NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}

	dfid, err := c.RegisterDevice(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("register_dev dfid = %s, uuid = %s, signature = %s", dfid, captured.uuid, captured.sig)
	if dfid != "dfid-123" {
		t.Fatalf("dfid = %q", dfid)
	}
	if !c.HasDFID() {
		t.Fatal("注册后 HasDFID 应为 true")
	}
	if captured.path != "/risk/v3/r_register_dev" || captured.part != "1" || captured.platid != "1" {
		t.Fatalf("请求快照 = %+v", captured)
	}
	if captured.uuid != MD5String(testGUID) {
		t.Fatalf("uuid = %q，期望 GUID 的 MD5", captured.uuid)
	}
	if len(captured.sig) != 32 {
		t.Fatalf("register_dev 应带 android 签名，实际 %q", captured.sig)
	}

	saved, ok, err := store.Load()
	if err != nil || !ok {
		t.Fatalf("device.json 未保存: ok=%v err=%v", ok, err)
	}
	if saved.DFID != "dfid-123" || saved.RegisteredAt != 1700000000 {
		t.Fatalf("持久化设备 = %+v", saved)
	}
}

func decodeBase64(t *testing.T, b []byte) []byte {
	t.Helper()
	out, err := base64.StdEncoding.DecodeString(string(b))
	if err != nil {
		t.Fatalf("base64 解码失败: %v", err)
	}
	return out
}
