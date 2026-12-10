package kugou

import (
	"errors"
	"net/http"
	"testing"
)

func TestEnvelopeParseSuccessAndFailure(t *testing.T) {
	env, err := ParseEnvelope([]byte(`{"status":1,"error_code":0,"data":{"x":1}}`))
	if err != nil {
		t.Fatal(err)
	}
	if !env.OK() || !env.HasData {
		t.Fatalf("成功响应解析错误: %+v", env)
	}
	var data struct {
		X int `json:"x"`
	}
	if err := env.DecodeData(&data); err != nil || data.X != 1 {
		t.Fatalf("DecodeData = %+v, %v", data, err)
	}

	env, _ = ParseEnvelope([]byte(`{"status":0,"error_code":20010,"msg":"未登录"}`))
	if env.OK() {
		t.Fatal("失败响应不应 OK")
	}
	if !errors.Is(env.Err(), ErrNotLoggedIn) {
		t.Fatalf("20010 应映射 ErrNotLoggedIn，实际 %v", env.Err())
	}

	env, _ = ParseEnvelope([]byte(`{"status":1,"error_code":0}`))
	if err := env.DecodeData(&data); !errors.Is(err, ErrNoData) {
		t.Fatalf("无 data 时应返回 ErrNoData，实际 %v", err)
	}
}

func TestLyricTopLevelFormat(t *testing.T) {
	body := []byte(`{"status":200,"errcode":200,"candidates":[{"id":"1","accesskey":"k"}]}`)
	env, err := ParseEnvelope(body)
	if err != nil {
		t.Fatal(err)
	}
	if !env.OK() {
		t.Fatalf("歌词 status=200 应视为成功: %+v", env)
	}
	if env.HasData {
		t.Fatal("歌词响应不应有 data 包裹")
	}
	resp := &Response{StatusCode: 200, Body: body, Envelope: env}
	var out struct {
		Candidates []struct {
			ID string `json:"id"`
		} `json:"candidates"`
	}
	if err := resp.TopLevel(&out); err != nil {
		t.Fatal(err)
	}
	if len(out.Candidates) != 1 || out.Candidates[0].ID != "1" {
		t.Fatalf("顶层 candidates 解码 = %+v", out)
	}
}

func TestErrorFromCodeMessages(t *testing.T) {
	cases := []struct {
		code int
		want error
	}{
		{20010, ErrNotLoggedIn},
		{20017, ErrNotLoggedIn},
		{20018, ErrNotLoggedIn},
	}
	for _, tc := range cases {
		if err := ErrorFromCode(tc.code, ""); !errors.Is(err, tc.want) {
			t.Errorf("code %d -> %v，期望 %v", tc.code, err, tc.want)
		}
	}
	if err := ErrorFromCode(20028, ""); err == nil {
		t.Fatal("20028 应有可读错误")
	}
	if err := ErrorFromCode(99999, ""); err == nil {
		t.Fatal("未知错误码也应有可读错误")
	}
}

func TestHTTPStatusError(t *testing.T) {
	if err := HTTPStatusError(&Response{StatusCode: 502, EnvelopeErr: errors.New("bad json")}); !errors.Is(err, ErrNetwork) {
		t.Fatalf("裸 502 = %v，期望 ErrNetwork", err)
	}
	env, _ := ParseEnvelope([]byte(`{"status":0,"error_code":20018}`))
	if err := HTTPStatusError(&Response{StatusCode: 502, Envelope: env}); !errors.Is(err, ErrNotLoggedIn) {
		t.Fatalf("502 业务错误 = %v，期望 ErrNotLoggedIn", err)
	}
	if err := HTTPStatusError(&Response{StatusCode: 500}); !errors.Is(err, ErrNetwork) {
		t.Fatalf("500 = %v，期望 ErrNetwork", err)
	}
	if err := HTTPStatusError(&Response{StatusCode: http.StatusTooManyRequests}); !errors.Is(err, ErrNetwork) {
		t.Fatalf("429 = %v，期望 ErrNetwork", err)
	}
}

func TestClassifySongURL(t *testing.T) {
	if err := ClassifySongURL(1, 0, nil); err != nil {
		t.Fatalf("成功状态应返回 nil: %v", err)
	}
	if err := ClassifySongURL(2, 0, []string{"pkg", "buy"}); !errors.Is(err, ErrVIPOnly) {
		t.Fatalf("status=2 + buy = %v，期望 ErrVIPOnly", err)
	}
	if err := ClassifySongURL(3, 0, nil); !errors.Is(err, ErrNoCopyright) {
		t.Fatalf("status=3 = %v，期望 ErrNoCopyright", err)
	}
	if err := ClassifySongURL(2, 20028, nil); err == nil || errors.Is(err, ErrVIPOnly) {
		t.Fatalf("20028 应为人机验证，实际 %v", err)
	}
	if err := ClassifySongURL(5, 0, nil); !errors.Is(err, ErrNetwork) {
		t.Fatalf("status=5 = %v，期望 ErrNetwork", err)
	}
}
