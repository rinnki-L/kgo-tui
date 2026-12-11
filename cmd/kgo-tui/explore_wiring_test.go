package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
	"github.com/rinnki-L/kgo-tui/internal/tui"
)

// TestAccountAPIImplementsAllTUICapabilities 证明运行期唯一的数据层包装
// *accountAPI 实现了 TUI 通过窄接口按需断言的全部可选能力（探索/榜单/歌手/
// 专辑/搜索增强/歌单/会员/退出）。任一漏转发都会在这里列出，避免出现
// “当前数据源未接入探索发现”这类静默退化。
func TestAccountAPIImplementsAllTUICapabilities(t *testing.T) {
	acct, err := kugou.NewAccount(kugou.DefaultConfig(), "")
	if err != nil {
		t.Fatalf("构造账号失败: %v", err)
	}
	api := newAccountAPI(acct, nil, "")

	caps := tui.DetectDataSourceCapabilities(api)
	if missing := caps.Missing(); len(missing) > 0 {
		t.Fatalf("accountAPI 缺少 TUI 窄接口: %v", missing)
	}
}

// TestAccountAPIForwardsExploreEndpoints 用 httptest 扮演网关，走真实
// kugou.Client → accountAPI 的转发链路，断言探索发现/榜单/歌手/专辑能拿到数据。
func TestAccountAPIForwardsExploreEndpoints(t *testing.T) {
	mux := http.NewServeMux()

	mux.HandleFunc("/ocean/v6/rank/list", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, `{"status":1,"error_code":0,"data":{"info":[{"rankid":7777,"rankname":"测试榜","song_total":12}]}}`)
	})
	mux.HandleFunc("/kmr/v3/author", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, `{"status":1,"error_code":0,"data":{"author_id":1,"author_name":"测试歌手"}}`)
	})
	mux.HandleFunc("/kmr/v2/albums", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, `{"status":1,"error_code":0,"data":[{"album_id":"9","album_name":"测试专辑"}]}`)
	})
	mux.HandleFunc("/card/v1/pxy/youth_recommend", func(w http.ResponseWriter, _ *http.Request) {
		// 一张卡片：子接口原始响应放在 responses[].body（字符串）。
		inner := `{"card_info":{"card_id":3032,"card_title":"测试卡片"},"song_list":[]}`
		resp := map[string]any{
			"status":     1,
			"error_code": 0,
			"data": map[string]any{
				"responses": []any{
					map[string]any{"module": "y_song_module_32", "status": 1, "body": inner},
				},
			},
		}
		if err := json.NewEncoder(w).Encode(resp); err != nil {
			t.Errorf("编码发现卡片响应失败: %v", err)
		}
	})
	// 首轮拿到 3032 后仍有卡片待补，会再请求 listen；返回空即结束。
	mux.HandleFunc("/card/v1/pxy/listen", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(t, w, `{"status":1,"error_code":0,"data":{"responses":[]}}`)
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	client, err := kugou.NewClient(kugou.Config{BaseURL: srv.URL})
	if err != nil {
		t.Fatalf("构造客户端失败: %v", err)
	}
	// 直接给包装类型注入后端客户端，绕开真实网关；转发方法与 Account 无关。
	api := &accountAPI{client: client}
	ctx := context.Background()

	charts, err := api.Charts(ctx)
	if err != nil {
		t.Fatalf("Charts 失败: %v", err)
	}
	if len(charts) != 1 || charts[0].Name != "测试榜" {
		t.Fatalf("Charts 结果不符: %+v", charts)
	}

	artist, err := api.ArtistDetail(ctx, "1")
	if err != nil {
		t.Fatalf("ArtistDetail 失败: %v", err)
	}
	if artist.Name != "测试歌手" {
		t.Fatalf("ArtistDetail 结果不符: %+v", artist)
	}

	album, err := api.AlbumDetail(ctx, "9")
	if err != nil {
		t.Fatalf("AlbumDetail 失败: %v", err)
	}
	if album.Name != "测试专辑" {
		t.Fatalf("AlbumDetail 结果不符: %+v", album)
	}

	cards, err := api.DiscoveryCards(ctx)
	if err != nil {
		t.Fatalf("DiscoveryCards 失败: %v", err)
	}
	if len(cards) == 0 || cards[0].Title != "测试卡片" {
		t.Fatalf("DiscoveryCards 结果不符: %+v", cards)
	}
}

func writeJSON(t *testing.T, w http.ResponseWriter, body string) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if _, err := w.Write([]byte(body)); err != nil {
		t.Errorf("写响应失败: %v", err)
	}
}
