package kugou

import (
	"context"
	"errors"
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
