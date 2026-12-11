package kugou

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestQualityParamMapping(t *testing.T) {
	cases := []struct {
		q    Quality
		want string
		ok   bool
	}{
		{Quality128, "128", true},
		{Quality320, "320", true},
		{QualityFLAC, "flac", true},
		// 概念版 high 就是 Hi-Res 档；普通无损是 flac。
		{QualityHiRes, "high", true},
		{Quality(42), "", false},
	}
	for _, c := range cases {
		got, ok := qualityParam(c.q)
		if got != c.want || ok != c.ok {
			t.Errorf("qualityParam(%d) = %q,%v，期望 %q,%v", c.q, got, ok, c.want, c.ok)
		}
	}
}

func TestVerifySongURLQuality(t *testing.T) {
	// 达到目标档位：放行。
	pass := []struct {
		name   string
		q      Quality
		format string
		bit    int64
	}{
		{"128 任意", Quality128, "mp3", 128000},
		{"320 达标", Quality320, "mp3", 320000},
		{"320 VBR 平均码率", Quality320, "mp3", 245000},
		{"FLAC 容器", QualityFLAC, "flac", 0},
		{"HiRes 24bit", QualityHiRes, "flac", 988000},
		{"HiRes 稀疏内容低码率也放行", QualityHiRes, "flac", 378000},
		{"缺信息不猜", QualityHiRes, "", 0},
		{"mflac 仍是无损容器", QualityFLAC, "mflac", 0},
	}
	for _, c := range pass {
		if err := verifySongURLQuality(c.q, c.format, c.bit); err != nil {
			t.Errorf("%s：不应拒绝，得到 %v", c.name, err)
		}
	}

	// 被服务端降级：必须返回 ErrQualityUnavailable，不能静默放行。
	fail := []struct {
		name   string
		q      Quality
		format string
		bit    int64
	}{
		{"HiRes 拿到 mp3", QualityHiRes, "mp3", 128000},
		{"HiRes 拿到加密 mgg", QualityHiRes, "mgg", 320000},
		{"FLAC 拿到 mp3", QualityFLAC, "mp3", 320000},
		{"320 拿到 128k", Quality320, "mp3", 128000},
	}
	for _, c := range fail {
		err := verifySongURLQuality(c.q, c.format, c.bit)
		if !errors.Is(err, ErrQualityUnavailable) {
			t.Errorf("%s：应为 ErrQualityUnavailable，得到 %v", c.name, err)
		}
	}
}

func TestSongURLHiResParam(t *testing.T) {
	var gotQuery string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		_, _ = io.WriteString(w, `{"status":1,"url":["https://fixture.invalid/hires.flac?ct=1700000000"],
			"fileSize":22518149,"extName":"flac","bitRate":988000}`)
	}))
	defer server.Close()

	src, err := contentClient(t, server.URL).SongURL(context.Background(), Song{Hash: "abc"}, QualityHiRes)
	if err != nil {
		t.Fatal(err)
	}
	if !containsQuery(gotQuery, "quality=high") {
		t.Errorf("Hi-Res 请求 quality 应为 high，query = %q", gotQuery)
	}
	if src.Format != "flac" || src.Size != 22518149 {
		t.Errorf("源 = %+v", src)
	}
}

func TestSongURLRejectsSilentDowngrade(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// status=1 但内容是 128k mp3：服务端把 FLAC 降级了。
		_, _ = io.WriteString(w, `{"status":1,"url":["https://fixture.invalid/a.mp3?ct=1700000000"],
			"fileSize":2914675,"extName":"mp3","bitRate":128000}`)
	}))
	defer server.Close()

	_, err := contentClient(t, server.URL).SongURL(context.Background(), Song{Hash: "abc"}, QualityFLAC)
	if !errors.Is(err, ErrQualityUnavailable) {
		t.Fatalf("FLAC 被降级为 mp3 时应报 ErrQualityUnavailable，得到 %v", err)
	}

	// 128k 档不做码率校验，正常通过。
	if _, err := contentClient(t, server.URL).SongURL(context.Background(), Song{Hash: "abc"}, Quality128); err != nil {
		t.Fatalf("128 档不应被拒绝：%v", err)
	}
}

// qualityStubAPI 只实现 SongURL，按档位是否可用返回结果，并记录请求顺序。
// 用于独立验证 SongURLBestAvailable 的降级顺序，不依赖网络。
type qualityStubAPI struct {
	available map[Quality]bool
	other     map[Quality]error // 非“该档不可用”的错误，验证不会换档掩盖
	requested []Quality
}

func (a *qualityStubAPI) SongURL(_ context.Context, song Song, q Quality) (AudioSource, error) {
	a.requested = append(a.requested, q)
	if a.other != nil {
		if err := a.other[q]; err != nil {
			return AudioSource{}, err
		}
	}
	if !a.available[q] {
		return AudioSource{}, fmt.Errorf("该档不可用: %w", ErrQualityUnavailable)
	}
	return AudioSource{URL: "https://example.invalid/" + song.Hash, Format: "mp3"}, nil
}

func equalQualities(got, want []Quality) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func TestSongURLBestAvailable(t *testing.T) {
	cases := []struct {
		name      string
		want      Quality
		available map[Quality]bool
		actual    Quality
		chain     []Quality
	}{
		{
			"选中 Hi-Res 可用直接用", QualityHiRes,
			map[Quality]bool{QualityHiRes: true, QualityFLAC: true, Quality320: true, Quality128: true},
			QualityHiRes, []Quality{QualityHiRes},
		},
		{
			"选 Hi-Res 只有 FLAC", QualityHiRes,
			map[Quality]bool{QualityFLAC: true},
			QualityFLAC, []Quality{QualityHiRes, QualityFLAC},
		},
		{
			"选 Hi-Res 只有 320", QualityHiRes,
			map[Quality]bool{Quality320: true},
			Quality320, []Quality{QualityHiRes, QualityFLAC, Quality320},
		},
		{
			"选 Hi-Res 只有 128", QualityHiRes,
			map[Quality]bool{Quality128: true},
			Quality128, []Quality{QualityHiRes, QualityFLAC, Quality320, Quality128},
		},
		{
			"选 FLAC 只有 320", QualityFLAC,
			map[Quality]bool{Quality320: true},
			Quality320, []Quality{QualityFLAC, Quality320},
		},
		{
			"选 FLAC 只有 128", QualityFLAC,
			map[Quality]bool{Quality128: true},
			Quality128, []Quality{QualityFLAC, Quality320, Quality128},
		},
		{
			"选 320 只有 128", Quality320,
			map[Quality]bool{Quality128: true},
			Quality128, []Quality{Quality320, Quality128},
		},
		{
			"选 128 直接", Quality128,
			map[Quality]bool{Quality128: true},
			Quality128, []Quality{Quality128},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			api := &qualityStubAPI{available: c.available}
			src, actual, err := SongURLBestAvailable(context.Background(), api, Song{Hash: "h"}, c.want)
			if err != nil {
				t.Fatalf("应成功，得到 %v", err)
			}
			if actual != c.actual {
				t.Errorf("实际档位 = %v，want %v", actual, c.actual)
			}
			if src.URL == "" {
				t.Error("成功时应有地址")
			}
			if !equalQualities(api.requested, c.chain) {
				t.Errorf("请求序列 = %v，want %v", api.requested, c.chain)
			}
		})
	}
}

func TestSongURLBestAvailableAllFail(t *testing.T) {
	for _, want := range []Quality{QualityHiRes, QualityFLAC, Quality320, Quality128} {
		t.Run(qualityName(want), func(t *testing.T) {
			api := &qualityStubAPI{available: map[Quality]bool{}}
			_, _, err := SongURLBestAvailable(context.Background(), api, Song{Hash: "h"}, want)
			if !errors.Is(err, ErrQualityUnavailable) {
				t.Fatalf("全部不可用应返回 ErrQualityUnavailable，得到 %v", err)
			}
			if len(api.requested) != len(qualityChain(want)) {
				t.Errorf("请求序列 = %v，want %d 次", api.requested, len(qualityChain(want)))
			}
		})
	}
}

func TestSongURLBestAvailableStopsOnOtherError(t *testing.T) {
	api := &qualityStubAPI{
		available: map[Quality]bool{Quality128: true},
		other:     map[Quality]error{QualityHiRes: fmt.Errorf("网络失败: %w", ErrNetwork)},
	}
	_, _, err := SongURLBestAvailable(context.Background(), api, Song{Hash: "h"}, QualityHiRes)
	if !errors.Is(err, ErrNetwork) {
		t.Fatalf("非“该档不可用”的错误应原样返回，得到 %v", err)
	}
	if len(api.requested) != 1 || api.requested[0] != QualityHiRes {
		t.Errorf("遇到其它错误应立即停止，请求序列 = %v", api.requested)
	}
}

// TestSongURLBestAvailableIntegration 用真实 Client + fixture 验证：服务端把
// Hi-Res 降成 mp3（被 verifySongURLQuality 判为不可用）时，会自动换到 flac 档。
func TestSongURLBestAvailableIntegration(t *testing.T) {
	var got []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("quality")
		got = append(got, q)
		switch q {
		case "high":
			// 请求 Hi-Res，服务端却返回 128k mp3：应被协议层拒绝。
			_, _ = io.WriteString(w, `{"status":1,"url":["https://fixture.invalid/a.mp3?ct=1700000000"],
				"fileSize":2914675,"extName":"mp3","bitRate":128000}`)
		case "flac":
			_, _ = io.WriteString(w, `{"status":1,"url":["https://fixture.invalid/a.flac?ct=1700000000"],
				"fileSize":22518149,"extName":"flac","bitRate":900000}`)
		default:
			http.Error(w, "unexpected quality", http.StatusBadRequest)
		}
	}))
	defer server.Close()

	src, actual, err := SongURLBestAvailable(context.Background(), contentClient(t, server.URL), Song{Hash: "abc"}, QualityHiRes)
	if err != nil {
		t.Fatalf("应降级到 FLAC 成功，得到 %v", err)
	}
	if actual != QualityFLAC {
		t.Errorf("实际档位 = %v，want FLAC", actual)
	}
	if src.Format != "flac" {
		t.Errorf("源格式 = %q，want flac", src.Format)
	}
	if len(got) != 2 || got[0] != "high" || got[1] != "flac" {
		t.Errorf("请求 quality 序列 = %v，want [high flac]", got)
	}
}

func containsQuery(query, want string) bool {
	for _, part := range splitAnd(query) {
		if part == want {
			return true
		}
	}
	return false
}

func splitAnd(query string) []string {
	var out []string
	start := 0
	for i := 0; i <= len(query); i++ {
		if i == len(query) || query[i] == '&' {
			out = append(out, query[start:i])
			start = i + 1
		}
	}
	return out
}
