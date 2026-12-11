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
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// --- 测试夹具与加密辅助 ---

func playlistFixture(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatalf("读取 fixture %s: %v", name, err)
	}
	return raw
}

func playlistRSAKey(t *testing.T) (*rsa.PrivateKey, string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatalf("生成测试 RSA 密钥: %v", err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatalf("编码测试公钥: %v", err)
	}
	return key, string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}

// playlistManageClient 用测试 RSA 公钥替换内置 lite 公钥，便于服务端解密 p。
func playlistManageClient(t *testing.T, baseURL, publicPEM string) *Client {
	t.Helper()
	c := testClient(t, baseURL)
	c.cfg.RegisterPublicKey = publicPEM
	c.SetSession("TOKEN-X", "42")
	return c
}

func playlistDecryptPortrait(t *testing.T, key *rsa.PrivateKey, p string) map[string]any {
	t.Helper()
	raw, err := hex.DecodeString(p)
	if err != nil {
		t.Fatalf("p 不是 hex: %v", err)
	}
	if p != strings.ToUpper(p) {
		t.Errorf("p 未转大写: %s", p)
	}
	plain, err := rsa.DecryptPKCS1v15(nil, key, raw)
	if err != nil {
		t.Fatalf("解密 p: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(plain, &out); err != nil {
		t.Fatalf("解析 p JSON %s: %v", plain, err)
	}
	return out
}

func playlistAESFromPortrait(t *testing.T, key *rsa.PrivateKey, p string) string {
	t.Helper()
	portrait := playlistDecryptPortrait(t, key, p)
	aesKey, _ := portrait["aes"].(string)
	if len(aesKey) != 6 {
		t.Fatalf("会话 aes 长度 = %d，期望 6", len(aesKey))
	}
	if portrait["token"] != "TOKEN-X" {
		t.Errorf("portrait token = %v", portrait["token"])
	}
	if portrait["uid"].(float64) != 42 {
		t.Errorf("portrait uid = %v", portrait["uid"])
	}
	return aesKey
}

func playlistEncryptResponse(t *testing.T, plain []byte, aesKey string, base64Out bool) []byte {
	t.Helper()
	enc, err := cloudAESEncrypt(plain, aesKey)
	if err != nil {
		t.Fatalf("加密响应: %v", err)
	}
	if base64Out {
		return []byte(base64.StdEncoding.EncodeToString(enc))
	}
	return enc
}

// --- 新建 / 收藏 ---

func TestCreatePlaylistSignsAndroidRequest(t *testing.T) {
	var gotBody map[string]any
	var gotQuery map[string][]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/cloudlist.service/v5/add_list" {
			t.Errorf("路径 = %q", r.URL.Path)
		}
		gotQuery = r.URL.Query()
		gotBody = playlistJSONMap(t, r)
		_, _ = w.Write(playlistFixture(t, "playlist_add_ok.json"))
	}))
	defer server.Close()

	c := playlistManageClient(t, server.URL, "")
	pl, err := c.CreatePlaylist(context.Background(), "  我的新歌单  ")
	if err != nil {
		t.Fatal(err)
	}
	if pl.ListID != "777001" || pl.ID != "777001" || pl.Name != "我的新歌单" || !pl.Own {
		t.Errorf("新建歌单返回 = %+v", pl)
	}
	if gotQuery["last_time"][0] != "1700000000" || gotQuery["last_area"][0] != "gztx" ||
		gotQuery["userid"][0] != "42" || gotQuery["token"][0] != "TOKEN-X" {
		t.Errorf("query = %v", gotQuery)
	}
	if gotBody["name"] != "我的新歌单" || gotBody["type"].(float64) != 0 ||
		gotBody["source"].(float64) != 0 || gotBody["total_ver"].(float64) != 0 ||
		gotBody["userid"].(float64) != 42 || gotBody["token"] != "TOKEN-X" {
		t.Errorf("请求体 = %v", gotBody)
	}
}

func TestCreatePlaylistMissingListIDIsUnconfirmed(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(playlistFixture(t, "playlist_add_unconfirmed.json"))
	}))
	defer server.Close()

	c := playlistManageClient(t, server.URL, "")
	_, err := c.CreatePlaylist(context.Background(), "未确认歌单")
	if !errors.Is(err, ErrPlaylistWriteUnconfirmed) {
		t.Fatalf("错误 = %v，期望 ErrPlaylistWriteUnconfirmed", err)
	}
}

func TestCollectPlaylistSendsCreator(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/cloudlist.service/v5/add_list" {
			t.Errorf("路径 = %q", r.URL.Path)
		}
		body = playlistJSONMap(t, r)
		_, _ = w.Write([]byte(`{"status":1,"error_code":0}`))
	}))
	defer server.Close()

	c := playlistManageClient(t, server.URL, "")
	err := c.CollectPlaylist(context.Background(), PlaylistTarget{
		GlobalID:     "collection_1_7_55_1",
		ListID:       "55",
		Name:         "别人的歌单",
		CreateUserID: "7",
	})
	if err != nil {
		t.Fatal(err)
	}
	if body["type"].(float64) != 1 || body["source"].(float64) != 1 ||
		body["list_create_userid"].(float64) != 7 || body["list_create_listid"].(float64) != 55 ||
		body["list_create_gid"] != "collection_1_7_55_1" || body["name"] != "别人的歌单" {
		t.Errorf("收藏请求体 = %v", body)
	}
}

func TestCollectPlaylistRequiresCreatorWithoutNetwork(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("缺少创建者时不应发请求")
	}))
	defer server.Close()

	c := playlistManageClient(t, server.URL, "")
	err := c.CollectPlaylist(context.Background(), PlaylistTarget{ListID: "55", Name: "别人的歌单"})
	if err == nil || !strings.Contains(err.Error(), "list_create_userid") {
		t.Fatalf("错误 = %v，期望缺少 list_create_userid", err)
	}
}

// --- 删除 / 取消收藏（playlistAesEncrypt 路径）---

func TestDeletePlaylistEncryptsRSAAndAES(t *testing.T) {
	key, publicPEM := playlistRSAKey(t)
	var gotType float64
	var gotListID float64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/delete_list" {
			t.Errorf("路径 = %q", r.URL.Path)
		}
		if r.Header.Get("x-router") != "cloudlist.service.kugou.com" {
			t.Errorf("x-router = %q", r.Header.Get("x-router"))
		}
		q := r.URL.Query()
		if q.Get("last_area") != "gztx" || q.Get("last_time") != "1700000000" ||
			q.Get("clienttime") != "1700000000" {
			t.Errorf("query = %v", q)
		}
		wantKey := SignParamsKey("3116", "testsalt", "11440", "1700000000")
		if q.Get("key") != wantKey {
			t.Errorf("key = %q，期望 %q", q.Get("key"), wantKey)
		}

		aesKey := playlistAESFromPortrait(t, key, q.Get("p"))
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		ciphertext, err := base64.StdEncoding.DecodeString(string(raw))
		if err != nil {
			t.Fatalf("请求体不是 base64: %v", err)
		}
		plain, err := playlistAESDecrypt(ciphertext, aesKey)
		if err != nil {
			t.Fatalf("解密请求体: %v", err)
		}
		var body map[string]any
		if err := json.Unmarshal(plain, &body); err != nil {
			t.Fatalf("解析请求体 %s: %v", plain, err)
		}
		gotListID = body["listid"].(float64)
		gotType = body["type"].(float64)

		// 实测删除响应是原始 AES-CBC 密文（application/octet-stream），不是 base64。
		_, _ = w.Write(playlistEncryptResponse(t, playlistFixture(t, "playlist_delete_ok.json"), aesKey, false))
	}))
	defer server.Close()

	c := playlistManageClient(t, server.URL, publicPEM)
	err := c.DeletePlaylist(context.Background(), Playlist{ListID: "9001", Own: true})
	if err != nil {
		t.Fatal(err)
	}
	if gotListID != 9001 || gotType != 0 {
		t.Errorf("删除载荷 listid=%v type=%v", gotListID, gotType)
	}
}

func TestUncollectPlaylistUsesType1(t *testing.T) {
	key, publicPEM := playlistRSAKey(t)
	var gotType float64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		aesKey := playlistAESFromPortrait(t, key, r.URL.Query().Get("p"))
		raw, _ := io.ReadAll(r.Body)
		ciphertext, err := base64.StdEncoding.DecodeString(string(raw))
		if err != nil {
			t.Fatalf("请求体不是 base64: %v", err)
		}
		plain, err := playlistAESDecrypt(ciphertext, aesKey)
		if err != nil {
			t.Fatalf("解密请求体: %v", err)
		}
		var body map[string]any
		if err := json.Unmarshal(plain, &body); err != nil {
			t.Fatalf("解析请求体: %v", err)
		}
		gotType = body["type"].(float64)
		_, _ = w.Write(playlistEncryptResponse(t, playlistFixture(t, "playlist_delete_ok.json"), aesKey, false))
	}))
	defer server.Close()

	c := playlistManageClient(t, server.URL, publicPEM)
	if err := c.UncollectPlaylist(context.Background(), Playlist{ListID: "2002", Own: false}); err != nil {
		t.Fatal(err)
	}
	if gotType != 1 {
		t.Errorf("取消收藏 type = %v，期望 1", gotType)
	}
}

func TestDeletePlaylistDecryptsRawBizError(t *testing.T) {
	key, publicPEM := playlistRSAKey(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		aesKey := playlistAESFromPortrait(t, key, r.URL.Query().Get("p"))
		_, _ = w.Write(playlistEncryptResponse(t, playlistFixture(t, "playlist_cloud_biz_error.json"), aesKey, false))
	}))
	defer server.Close()

	c := playlistManageClient(t, server.URL, publicPEM)
	err := c.DeletePlaylist(context.Background(), Playlist{ListID: "9001", Own: true})
	if err == nil || !strings.Contains(err.Error(), "签名或接口校验失败") {
		t.Fatalf("错误 = %v，期望解密后的业务错误分类", err)
	}
	if errors.Is(err, ErrPlaylistWriteUnconfirmed) {
		t.Errorf("解密成功后的业务失败不应归为无法确认: %v", err)
	}
}

// encryptRawWithFirstByte 用不同的 6 位十六进制 aes key 逐个尝试，找到使
// 原始 AES-CBC 密文首字节恰为 want 的 key；用于确定性复现“首字节随机撞上
// '{'/'[' 被误判为明文”的缺陷（实测约 2/256，正常重试 200 次内必中）。
func encryptRawWithFirstByte(t *testing.T, plain []byte, want byte) ([]byte, string) {
	t.Helper()
	for i := 0; i < 1<<20; i++ {
		key := fmt.Sprintf("%06x", i)
		enc, err := cloudAESEncrypt(plain, key)
		if err != nil {
			t.Fatalf("加密: %v", err)
		}
		if len(enc) > 0 && enc[0] == want {
			return enc, key
		}
	}
	t.Fatalf("未能在 2^20 次内找到首字节为 %#x 的密文", want)
	return nil, ""
}

// TestDeletePlaylistDecryptsRawCiphertextWithJSONFirstByte 确定性复现并锁定
// 修复：原始密文首字节恰好是 '{' 或 '[' 时，旧逻辑会把它当明文 JSON，导致
// 解密成功却被报成 ErrPlaylistWriteUnconfirmed；新逻辑按“能否解析信封”判定，
// 仍能正确解密并按 status/error_code 分类。
func TestDeletePlaylistDecryptsRawCiphertextWithJSONFirstByte(t *testing.T) {
	cases := []struct {
		name    string
		fixture string
		bizErr  bool
	}{
		{"业务失败", "playlist_cloud_biz_error.json", true},
		{"成功", "playlist_delete_ok.json", false},
	}
	for _, tc := range cases {
		plain := playlistFixture(t, tc.fixture)
		for _, first := range []byte{'{', '['} {
			t.Run(fmt.Sprintf("%s-首字节%#x", tc.name, first), func(t *testing.T) {
				enc, key := encryptRawWithFirstByte(t, plain, first)
				if enc[0] != first {
					t.Fatalf("构造密文首字节 = %#x，期望 %#x", enc[0], first)
				}
				err := decryptPlaylistAESResponse(&Response{StatusCode: http.StatusOK, Body: enc}, key, "删除歌单")
				if tc.bizErr {
					if err == nil || !strings.Contains(err.Error(), "签名或接口校验失败") {
						t.Fatalf("错误 = %v，期望解密后的业务错误分类", err)
					}
					if errors.Is(err, ErrPlaylistWriteUnconfirmed) {
						t.Errorf("业务失败不应归为无法确认: %v", err)
					}
				} else if err != nil {
					t.Fatalf("成功响应解密后应无错，得到: %v", err)
				}
			})
		}
	}
}

// TestDeletePlaylistDecryptsCiphertextWithWhitespaceEdge 锁定“原始密文不能被
// TrimSpace 破坏”：密文首/尾字节恰为空白字节时，解密仍必须成功并按 status
// 分类，而不是被裁掉字节后解不出而报“无法确认”。
func TestDeletePlaylistDecryptsCiphertextWithWhitespaceEdge(t *testing.T) {
	plain := playlistFixture(t, "playlist_cloud_biz_error.json")
	isSpace := func(b byte) bool {
		return b == '\t' || b == '\n' || b == '\v' || b == '\f' || b == '\r' || b == ' '
	}
	find := func(edge func(enc []byte) bool) ([]byte, string) {
		for i := 0; i < 1<<20; i++ {
			key := fmt.Sprintf("%06x", i)
			enc, err := cloudAESEncrypt(plain, key)
			if err != nil {
				t.Fatalf("加密: %v", err)
			}
			if len(enc) > 0 && edge(enc) {
				return enc, key
			}
		}
		t.Fatal("未能构造出满足条件的密文")
		return nil, ""
	}
	cases := map[string]func([]byte) bool{
		"首字节空白": func(enc []byte) bool { return isSpace(enc[0]) },
		"尾字节空白": func(enc []byte) bool { return isSpace(enc[len(enc)-1]) },
	}
	for name, edge := range cases {
		t.Run(name, func(t *testing.T) {
			enc, key := find(edge)
			err := decryptPlaylistAESResponse(&Response{StatusCode: http.StatusOK, Body: enc}, key, "删除歌单")
			if err == nil || !strings.Contains(err.Error(), "签名或接口校验失败") {
				t.Fatalf("错误 = %v，期望解密后的业务错误分类", err)
			}
			if errors.Is(err, ErrPlaylistWriteUnconfirmed) {
				t.Errorf("解密成功后的业务失败不应归为无法确认: %v", err)
			}
		})
	}
}

// TestDeletePlaylistDecryptsBase64Response 保住 base64 路径：上游部分路径把
// 密文 base64 后再返回，仍要能解出并分类。
func TestDeletePlaylistDecryptsBase64Response(t *testing.T) {
	plain := playlistFixture(t, "playlist_cloud_biz_error.json")
	enc, err := cloudAESEncrypt(plain, "secret")
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(base64.StdEncoding.EncodeToString(enc))
	err = decryptPlaylistAESResponse(&Response{StatusCode: http.StatusOK, Body: body}, "secret", "删除歌单")
	if err == nil || !strings.Contains(err.Error(), "签名或接口校验失败") {
		t.Fatalf("错误 = %v，期望 base64 解密后的业务错误分类", err)
	}
	if errors.Is(err, ErrPlaylistWriteUnconfirmed) {
		t.Errorf("base64 解密成功后的业务失败不应归为无法确认: %v", err)
	}
}

// TestDeletePlaylistGarbageResponseIsUnconfirmed 保住“确实无法确认”的哨兵：
// 非 JSON、非 base64、也无法按 AES 解出的响应不能当成业务失败或成功。
func TestDeletePlaylistGarbageResponseIsUnconfirmed(t *testing.T) {
	key, publicPEM := playlistRSAKey(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = playlistAESFromPortrait(t, key, r.URL.Query().Get("p"))
		_, _ = w.Write([]byte("not-json-not-aes"))
	}))
	defer server.Close()

	c := playlistManageClient(t, server.URL, publicPEM)
	err := c.DeletePlaylist(context.Background(), Playlist{ListID: "9001", Own: true})
	if !errors.Is(err, ErrPlaylistWriteUnconfirmed) {
		t.Fatalf("错误 = %v，期望 ErrPlaylistWriteUnconfirmed", err)
	}
}

// TestAddListIDResponseShapes 覆盖实测的 data.info.listid 与旧样例的 data.listid。
func TestAddListIDResponseShapes(t *testing.T) {
	cases := map[string]struct {
		body string
		want string
		err  bool
	}{
		"实测 data.info.listid": {
			body: `{"status":1,"error_code":0,"data":{"info":{"listid":777001},"list_count":2}}`,
			want: "777001",
		},
		"data.listid 兜底": {
			body: `{"status":1,"error_code":0,"data":{"listid":"777002"}}`,
			want: "777002",
		},
		"info 里用 list_id 别名": {
			body: `{"status":1,"error_code":0,"data":{"info":{"list_id":777003}}}`,
			want: "777003",
		},
		"info 缺少 id": {
			body: `{"status":1,"error_code":0,"data":{"info":{"name":"x"}}}`,
			err:  true,
		},
		"没有 data": {
			body: `{"status":1,"error_code":0}`,
			err:  true,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			env, err := ParseEnvelope([]byte(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			got, err := addListID(&Response{Envelope: env, Body: []byte(tc.body)})
			if tc.err {
				if !errors.Is(err, ErrPlaylistWriteUnconfirmed) {
					t.Fatalf("错误 = %v，期望 ErrPlaylistWriteUnconfirmed", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("listid = %q，期望 %q", got, tc.want)
			}
		})
	}
}

// --- 重命名（createCloudRequest 路径）---

func TestRenamePlaylistCloudEncryption(t *testing.T) {
	key, publicPEM := playlistRSAKey(t)
	var gotBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/modify_list" {
			t.Errorf("路径 = %q", r.URL.Path)
		}
		q := r.URL.Query()
		wantKey := MD5String("3116" + "testsalt" + "11440" + "1700000000")
		if q.Get("key") != wantKey {
			t.Errorf("云歌单 key = %q，期望 %q", q.Get("key"), wantKey)
		}
		if q.Get("appid") != "3116" || q.Get("clientver") != "11440" ||
			q.Get("clienttime") != "1700000000" || q.Get("mid") == "" || q.Get("dfid") == "" {
			t.Errorf("query = %v", q)
		}
		if q.Get("signature") != "" {
			t.Errorf("云歌单请求不应带普通 signature: %q", q.Get("signature"))
		}
		if r.Header.Get("Content-Type") != "application/json;charset=utf-8" {
			t.Errorf("Content-Type = %q", r.Header.Get("Content-Type"))
		}

		aesKey := playlistAESFromPortrait(t, key, q.Get("p"))
		raw, _ := io.ReadAll(r.Body)
		plain, err := cloudAESDecrypt(raw, aesKey)
		if err != nil {
			t.Fatalf("解密请求体: %v", err)
		}
		if err := json.Unmarshal(plain, &gotBody); err != nil {
			t.Fatalf("解析请求体 %s: %v", plain, err)
		}
		_, _ = w.Write(playlistEncryptResponse(t, playlistFixture(t, "playlist_rename_ok.json"), aesKey, false))
	}))
	defer server.Close()

	c := playlistManageClient(t, server.URL, publicPEM)
	err := c.RenamePlaylist(context.Background(), Playlist{ListID: "3003", Own: true}, "改名后", 12)
	if err != nil {
		t.Fatal(err)
	}
	if gotBody["listid"].(float64) != 3003 || gotBody["type"].(float64) != 0 ||
		gotBody["name"] != "改名后" || gotBody["total_ver"].(float64) != 12 {
		t.Errorf("重命名载荷 = %v", gotBody)
	}
}

func TestRenamePlaylistCloudBizError(t *testing.T) {
	key, publicPEM := playlistRSAKey(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		aesKey := playlistAESFromPortrait(t, key, r.URL.Query().Get("p"))
		_, _ = w.Write(playlistEncryptResponse(t, playlistFixture(t, "playlist_cloud_biz_error.json"), aesKey, false))
	}))
	defer server.Close()

	c := playlistManageClient(t, server.URL, publicPEM)
	err := c.RenamePlaylist(context.Background(), Playlist{ListID: "3003", Own: true}, "改名后", 12)
	if err == nil || !strings.Contains(err.Error(), "签名或接口校验失败") {
		t.Fatalf("错误 = %v，期望业务错误分类", err)
	}
	if errors.Is(err, ErrPlaylistWriteUnconfirmed) {
		t.Errorf("业务失败不应归为无法确认: %v", err)
	}
}

// --- 登录与参数校验 ---

func TestPlaylistManageRequiresLogin(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("未登录时不应发请求")
	}))
	defer server.Close()

	c := testClient(t, server.URL)
	if _, err := c.CreatePlaylist(context.Background(), "x"); !errors.Is(err, ErrNotLoggedIn) {
		t.Errorf("新建歌单未登录错误 = %v", err)
	}
	if err := c.DeletePlaylist(context.Background(), Playlist{ListID: "1"}); !errors.Is(err, ErrNotLoggedIn) {
		t.Errorf("删除歌单未登录错误 = %v", err)
	}
	if err := c.RenamePlaylist(context.Background(), Playlist{ListID: "1"}, "x", 0); !errors.Is(err, ErrNotLoggedIn) {
		t.Errorf("重命名未登录错误 = %v", err)
	}
}
