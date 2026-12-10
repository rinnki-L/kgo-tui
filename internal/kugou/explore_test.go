package kugou

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestDiscoveryCardsBatch(t *testing.T) {
	var requests []*http.Request
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Clone(context.Background()))
		body, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(body))
		_, _ = w.Write(fixture(t, "discovery_cards.json"))
	}))
	defer server.Close()

	cards, err := testClient(t, server.URL).DiscoveryCards(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(requests) == 0 {
		t.Fatal("没有发出发现卡片请求")
	}
	first := requests[0]
	if first.URL.Path != "/card/v1/pxy/youth_recommend" {
		t.Errorf("首轮路径 = %q，期望 /card/v1/pxy/youth_recommend", first.URL.Path)
	}
	q := first.URL.Query()
	if q.Get("appid") != "3116" || q.Get("clientver") != "11621" {
		t.Errorf("概念版身份 = appid %q clientver %q，期望 3116/11621", q.Get("appid"), q.Get("clientver"))
	}
	if q.Get("card_size") != "3" || q.Get("signature") == "" {
		t.Errorf("card_size/signature = %q / %q", q.Get("card_size"), q.Get("signature"))
	}
	if first.Header.Get("User-Agent") != conceptCardUserAgent {
		t.Errorf("User-Agent = %q", first.Header.Get("User-Agent"))
	}

	var payload struct {
		Requests []struct {
			URL    string `json:"url"`
			Body   string `json:"body"`
			Method string `json:"method"`
			Module string `json:"module"`
		} `json:"requests"`
	}
	if err := json.Unmarshal([]byte(bodies[0]), &payload); err != nil {
		t.Fatalf("解析批量请求体: %v", err)
	}
	if len(payload.Requests) != len(discoveryDefaultCards) {
		t.Fatalf("子请求数 = %d，期望 %d", len(payload.Requests), len(discoveryDefaultCards))
	}
	sub := payload.Requests[0]
	if sub.Method != http.MethodPost || sub.Module == "" {
		t.Errorf("首个子请求 = %+v", sub)
	}
	if !strings.Contains(sub.URL, "clientver=11621") || !strings.Contains(sub.URL, "signature=") {
		t.Errorf("子请求 URL 缺少概念版身份或独立签名: %s", sub.URL)
	}

	if len(cards) != 3 {
		t.Fatalf("卡片数 = %d，期望 3", len(cards))
	}
	card := cards[0]
	if card.ID != 3001 || card.Module != "y_song_module_1" || card.Title != "私人专属好歌" {
		t.Errorf("首张卡片 = id %d module %q title %q", card.ID, card.Module, card.Title)
	}
	if card.Desc != "按你口味挑的" || card.DisplayStyle != 1 {
		t.Errorf("卡片描述/样式 = %q/%d", card.Desc, card.DisplayStyle)
	}
	if len(card.Songs) != 1 {
		t.Fatalf("首张卡片歌曲数 = %d", len(card.Songs))
	}
	song := card.Songs[0]
	if song.Hash != "0123456789abcdef0123456789abcdef" || song.Title != "夜色" {
		t.Errorf("歌曲 hash/title = %q/%q", song.Hash, song.Title)
	}
	if song.Album != "示例专辑" || song.AlbumID != "3001" || song.AudioID != "2001" || song.MixID != "2001" {
		t.Errorf("歌曲映射 = album %q/%q audio %q mix %q", song.Album, song.AlbumID, song.AudioID, song.MixID)
	}
	if song.Duration != 215000000000 {
		t.Errorf("时长 = %v，期望 215s", song.Duration)
	}
	if song.CoverURL != "https://imge.kugou.com/stdmusic/240/示例封面.jpg" {
		t.Errorf("封面 = %q", song.CoverURL)
	}

	style := cards[2]
	if style.ID != 3103 || len(style.Tags) != 1 {
		t.Fatalf("曲风盲盒 = id %d tags %d", style.ID, len(style.Tags))
	}
	tag := style.Tags[0]
	if tag.Name != "摇滚" || tag.ID != 7 || tag.CoverURL != "https://imge.kugou.com/tag/240/摇滚.jpg" {
		t.Errorf("标签 = %+v", tag)
	}
	if len(tag.Songs) != 1 || tag.Songs[0].MaxQuality != Quality320 {
		t.Errorf("标签歌曲/音质 = %d/%d", len(tag.Songs), tag.Songs[0].MaxQuality)
	}
}

func TestDiscoveryCardSingle(t *testing.T) {
	var got *http.Request
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		_, _ = w.Write(fixture(t, "discovery_card_single.json"))
	}))
	defer server.Close()

	card, err := testClient(t, server.URL).DiscoveryCard(context.Background(), 3004)
	if err != nil {
		t.Fatal(err)
	}
	if got.URL.Path != "/youth/v1/song/single_card_recommend" {
		t.Errorf("路径 = %q", got.URL.Path)
	}
	if got.URL.Query().Get("card_id") != "3004" || got.URL.Query().Get("pagesize") != "10" {
		t.Errorf("card_id/pagesize = %q/%q", got.URL.Query().Get("card_id"), got.URL.Query().Get("pagesize"))
	}
	if got.URL.Query().Get("signature") == "" {
		t.Error("单卡片请求缺少 signature")
	}
	if card.ID != 3004 || card.Title != "小众宝藏佳作" || len(card.Songs) != 1 {
		t.Fatalf("卡片 = %+v", card)
	}
	if card.Songs[0].Duration.String() != "3m2s" {
		t.Errorf("字符串秒时长 = %v，期望 3m2s", card.Songs[0].Duration)
	}
	if _, err := testClient(t, server.URL).DiscoveryCard(context.Background(), 9999); err == nil {
		t.Error("未知卡片 ID 应返回错误")
	}
}

// 3107（AI 免费听）卡片把歌曲放在 data.list，而不是 data.song_list；
// 只读 song_list 会让这张卡片被当成空卡片。
func TestDiscoveryCardSongsInList(t *testing.T) {
	server := serveFixture(t, "discovery_card_list.json", nil)
	defer server.Close()

	card, err := testClient(t, server.URL).DiscoveryCard(context.Background(), 3107)
	if err != nil {
		t.Fatal(err)
	}
	if card.ID != 3107 || card.Title != "AI免费听" {
		t.Fatalf("卡片 = %+v", card)
	}
	if len(card.Songs) != 1 {
		t.Fatalf("歌曲数 = %d，期望 1（来自 data.list）", len(card.Songs))
	}
	song := card.Songs[0]
	if song.Hash != "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee" || song.Title != "AI 示例曲" || song.AudioID != "990000001" {
		t.Errorf("歌曲映射 = %+v", song)
	}
	if song.Album != "AI 专辑" || song.CoverURL != "https://imge.kugou.com/stdmusic/240/ai.jpg" {
		t.Errorf("专辑/封面 = %q/%q", song.Album, song.CoverURL)
	}
}

func TestPlaylistTags(t *testing.T) {
	var got *http.Request
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		_, _ = w.Write(fixture(t, "playlist_tags.json"))
	}))
	defer server.Close()

	tags, err := testClient(t, server.URL).PlaylistTags(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.URL.Path != "/pubsongs/v1/get_tags_by_type" || got.Method != http.MethodPost {
		t.Errorf("请求 = %s %s", got.Method, got.URL.Path)
	}
	if body["tag_type"] != "collection" || body["source"] != float64(3) {
		t.Errorf("请求体 = %v", body)
	}
	if len(tags) != 2 {
		t.Fatalf("分类数 = %d", len(tags))
	}
	if tags[0].ID != 0 || tags[0].Name != "推荐" {
		t.Errorf("首个分类 = %+v", tags[0])
	}
	if tags[1].ID != 2 || tags[1].Name != "流行" || tags[1].Count != 42 || tags[1].CoverURL != "https://imge.kugou.com/special/240/流行.jpg" {
		t.Errorf("第二个分类 = %+v", tags[1])
	}
}

// 实网 /pubsongs/v1/get_tags_by_type 是「父分类 + son[] 叶子」两层，data 本身是数组。
// 只有叶子 id 能作为 CategoryPlaylists 的 categoryid；父 id 会返回空列表。
func TestPlaylistTagsFlattensChildren(t *testing.T) {
	server := serveFixture(t, "playlist_tags_tree.json", nil)
	defer server.Close()

	tags, err := testClient(t, server.URL).PlaylistTags(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(tags) != 3 {
		t.Fatalf("分类数 = %d，期望 3（2 个场景叶子 + 1 个语种叶子）", len(tags))
	}
	if tags[0].ID != 587 || tags[0].Name != "学习" || tags[0].Intro != "场景" {
		t.Errorf("首个叶子 = %+v", tags[0])
	}
	if tags[1].ID != 660 || tags[1].Name != "工作" {
		t.Errorf("第二个叶子 = %+v", tags[1])
	}
	if tags[2].ID != 1104 || tags[2].Name != "国语" || tags[2].Intro != "语种" {
		t.Errorf("第三个叶子 = %+v", tags[2])
	}
}

func TestCategoryPlaylistsPagination(t *testing.T) {
	var got *http.Request
	var body struct {
		Page    int `json:"page"`
		Special struct {
			CategoryID int `json:"categoryid"`
		} `json:"special_recommend"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		_, _ = w.Write(fixture(t, "category_playlists.json"))
	}))
	defer server.Close()

	items, hasMore, err := testClient(t, server.URL).CategoryPlaylists(context.Background(), 2, 1)
	if err != nil {
		t.Fatal(err)
	}
	if got.URL.Path != "/v2/special_recommend" || got.Header.Get("x-router") != "specialrec.service.kugou.com" {
		t.Errorf("请求 = %s %s x-router %q", got.Method, got.URL.Path, got.Header.Get("x-router"))
	}
	if body.Page != 1 || body.Special.CategoryID != 2 {
		t.Errorf("请求体 page/categoryid = %d/%d", body.Page, body.Special.CategoryID)
	}
	if len(items) != 2 || !hasMore {
		t.Fatalf("歌单数/hasMore = %d/%v，期望 2/true", len(items), hasMore)
	}
	if items[0].ID != "gid-11" || items[0].ListID != "11" || items[0].Name != "通勤歌单" || items[0].Count != 20 || items[0].Owner != "小编" {
		t.Errorf("首个歌单 = %+v", items[0])
	}
	if items[1].ID != "12" || items[1].Count != 9 {
		t.Errorf("第二个歌单 = %+v", items[1])
	}
}

func TestExploreEmptyAndErrorClassification(t *testing.T) {
	empty := serveFixture(t, "empty_list.json", nil)
	defer empty.Close()
	tags, err := testClient(t, empty.URL).PlaylistTags(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if tags == nil || len(tags) != 0 {
		t.Fatalf("空分类应返回非 nil 空切片，得到 %#v", tags)
	}

	failed := serveFixture(t, "error_not_logged_in.json", nil)
	defer failed.Close()
	_, err = testClient(t, failed.URL).PlaylistTags(context.Background())
	if !errors.Is(err, ErrNotLoggedIn) {
		t.Fatalf("错误分类 = %v，期望 ErrNotLoggedIn", err)
	}
}

func TestExploreReadRetries(t *testing.T) {
	tr := &flakyTransport{failures: 2, body: string(fixture(t, "playlist_tags.json"))}
	c := testClient(t, "https://gateway.invalid")
	c.http = &http.Client{Transport: tr}

	tags, err := c.PlaylistTags(context.Background())
	if err != nil {
		t.Fatalf("两次网络错误后应重试成功: %v", err)
	}
	if len(tags) != 2 {
		t.Fatalf("分类数 = %d", len(tags))
	}
	if got := atomic.LoadInt32(&tr.attempts); got != 3 {
		t.Fatalf("尝试次数 = %d，期望 3（1 次 + 重试 2 次）", got)
	}
}
