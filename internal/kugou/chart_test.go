package kugou

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestChartsFlattenChildren(t *testing.T) {
	var got *http.Request
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		_, _ = w.Write(fixture(t, "chart_list.json"))
	}))
	defer server.Close()

	charts, err := testClient(t, server.URL).Charts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	q := got.URL.Query()
	if got.URL.Path != "/ocean/v6/rank/list" || q.Get("plat") != "2" || q.Get("withsong") != "1" || q.Get("parentid") != "0" {
		t.Errorf("请求 = %s %v", got.URL.Path, q)
	}
	if len(charts) != 2 {
		t.Fatalf("榜单数 = %d，期望 2（children 展平）", len(charts))
	}
	first := charts[0]
	if first.ID != "8888" || first.Name != "酷狗TOP500" || first.Group != "特色榜" {
		t.Errorf("首个榜单 = %+v", first)
	}
	if first.SongCount != 500 || first.RankType != 2 || first.Classify != 1 || first.UpdateFrequency != "每天" {
		t.Errorf("榜单元数据 = %+v", first)
	}
	if first.CoverURL != "https://imge.kugou.com/rank/240/8888.jpg" {
		t.Errorf("封面 = %q", first.CoverURL)
	}
	if len(first.PreviewSongs) != 3 {
		t.Fatalf("预览歌曲数 = %d，期望最多 3 首", len(first.PreviewSongs))
	}
	if first.PreviewSongs[0].Title != "第一首" || first.PreviewSongs[0].Artists[0] != "一" || first.PreviewSongs[0].Hash != "11111111111111111111111111111111" {
		t.Errorf("首首预览 = %+v", first.PreviewSongs[0])
	}
	if charts[1].ID != "9999" || charts[1].Name != "酷狗飙升榜" || charts[1].Group != "特色榜" || len(charts[1].PreviewSongs) != 1 {
		t.Errorf("第二个榜单 = %+v", charts[1])
	}
}

func TestChartDetail(t *testing.T) {
	var got *http.Request
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		_, _ = w.Write(fixture(t, "chart_info.json"))
	}))
	defer server.Close()

	chart, err := testClient(t, server.URL).ChartDetail(context.Background(), "8888")
	if err != nil {
		t.Fatal(err)
	}
	q := got.URL.Query()
	if got.URL.Path != "/ocean/v6/rank/info" || q.Get("rankid") != "8888" || q.Get("with_album_img") != "1" {
		t.Errorf("请求 = %s %v", got.URL.Path, q)
	}
	if chart.ID != "8888" || chart.Name != "酷狗TOP500" || chart.Intro != "每日更新" {
		t.Errorf("榜单 = %+v", chart)
	}
	if chart.BannerURL != "https://imge.kugou.com/banner/240/8888.jpg" || chart.RankType != 2 || chart.Classify != 1 {
		t.Errorf("榜单元数据 = %+v", chart)
	}
}

func TestChartSongsPagination(t *testing.T) {
	var got *http.Request
	var body struct {
		RankID   json.RawMessage `json:"rank_id"`
		RankCid  json.RawMessage `json:"rank_cid"`
		Page     int             `json:"page"`
		Pagesize int             `json:"pagesize"`
		Type     int             `json:"type"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		_, _ = w.Write(fixture(t, "chart_songs.json"))
	}))
	defer server.Close()

	chart := Chart{ID: "8888", Cid: "76442"}
	songs, hasMore, err := testClient(t, server.URL).ChartSongs(context.Background(), chart, 1)
	if err != nil {
		t.Fatal(err)
	}
	if got.URL.Path != "/openapi/kmr/v2/rank/audio" || got.Header.Get("kg-tid") != "369" {
		t.Errorf("请求 = %s tid %q", got.URL.Path, got.Header.Get("kg-tid"))
	}
	if contentString(body.RankID) != "8888" || contentString(body.RankCid) != "76442" || body.Page != 1 || body.Pagesize != 30 || body.Type != 1 {
		t.Errorf("请求体 = %+v", body)
	}
	if len(songs) != 2 || !hasMore {
		t.Fatalf("歌曲数/hasMore = %d/%v，期望 2/true", len(songs), hasMore)
	}
	if songs[0].Title != "榜单一" || songs[0].Artists[0] != "歌手甲" || songs[0].AlbumID != "8001" {
		t.Errorf("首曲 = %+v", songs[0])
	}
	if songs[0].MaxQuality != Quality320 || songs[0].Duration != 190000000000 {
		t.Errorf("首曲音质/时长 = %d/%v", songs[0].MaxQuality, songs[0].Duration)
	}
	if _, _, err := testClient(t, server.URL).ChartSongs(context.Background(), Chart{}, 1); err == nil {
		t.Error("缺少榜单 ID 应返回错误")
	}
}

func TestChartsEmpty(t *testing.T) {
	server := serveFixture(t, "empty_list.json", nil)
	defer server.Close()

	charts, err := testClient(t, server.URL).Charts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if charts == nil || len(charts) != 0 {
		t.Fatalf("空榜单应返回非 nil 空切片，得到 %#v", charts)
	}
}

// 实网 rank/list 没有 song_total，曲目数在 extra.resp.all_total；play_times 是
// 播放次数，不能当曲目数（曾把 10708320 显示成「10708320 首」）。
func TestChartsSongCountFromExtra(t *testing.T) {
	server := serveFixture(t, "chart_list_live.json", nil)
	defer server.Close()

	charts, err := testClient(t, server.URL).Charts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(charts) != 1 {
		t.Fatalf("榜单数 = %d", len(charts))
	}
	if charts[0].SongCount != 500 {
		t.Errorf("SongCount = %d，期望 500（extra.resp.all_total）", charts[0].SongCount)
	}
}

// 榜单音频接口只给分档时长（duration_128/320/flac/high），没有 duration/timelength。
func TestChartSongsDurationFromPerQuality(t *testing.T) {
	server := serveFixture(t, "chart_songs_live.json", nil)
	defer server.Close()

	songs, _, err := testClient(t, server.URL).ChartSongs(context.Background(), Chart{ID: "8888"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(songs) != 1 {
		t.Fatalf("歌曲数 = %d", len(songs))
	}
	if songs[0].Duration != 211*time.Second {
		t.Errorf("时长 = %v，期望 211s（来自 duration_128）", songs[0].Duration)
	}
	if songs[0].CoverURL != "https://imge.kugou.com/album/240/48086038.jpg" {
		t.Errorf("封面 = %q", songs[0].CoverURL)
	}
	if songs[0].MaxQuality != QualityHiRes {
		t.Errorf("音质 = %v，期望 HiRes（有 hash_high）", songs[0].MaxQuality)
	}
}
