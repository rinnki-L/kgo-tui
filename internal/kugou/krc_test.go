package kugou

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDecodeKRCFixture(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "lyric_download_krc.json"))
	if err != nil {
		t.Fatal(err)
	}
	content := extractJSONField(t, data, "content")
	text, err := DecodeKRC(content)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join("testdata", "lyric_download_krc.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(text) != strings.TrimSpace(string(want)) {
		t.Fatalf("解码结果与明文 fixture 不一致:\n got %q\nwant %q", text, string(want))
	}
}

func extractJSONField(t *testing.T, data []byte, field string) string {
	t.Helper()
	var payload map[string]any
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatal(err)
	}
	v, _ := payload[field].(string)
	return v
}

func TestParseKRCWordsAndLanguage(t *testing.T) {
	text := "\uFEFF[ti:示例]\r\n" +
		"[id:$00000000]\n" +
		"[1000,1500]<0,400,0>你<400,500,0>好\n" +
		"[3000,2000]纯文本行\n" +
		"[unrecognized]忽略\n" +
		"[5000,0]<0,0,0>\n"

	lines := ParseKRC(text)
	if len(lines) != 2 {
		t.Fatalf("行数 = %d，期望 2（元数据与空行应跳过）: %+v", len(lines), lines)
	}
	first := lines[0]
	if first.Start != time.Second || first.End != 2500*time.Millisecond || first.Text != "你好" {
		t.Errorf("首行 = %+v", first)
	}
	if len(first.Words) != 2 {
		t.Fatalf("逐字数 = %d", len(first.Words))
	}
	if first.Words[0].Start != time.Second || first.Words[0].Dur != 400*time.Millisecond {
		t.Errorf("首字时间 = %+v", first.Words[0])
	}
	if first.Words[1].Start != 1400*time.Millisecond || first.Words[1].Text != "好" {
		t.Errorf("次字时间 = %+v（应为行起始+字偏移）", first.Words[1])
	}
	second := lines[1]
	if second.Text != "纯文本行" || len(second.Words) != 0 || second.End != 5*time.Second {
		t.Errorf("无逐字行 = %+v", second)
	}
}

func TestParseKRCTolerant(t *testing.T) {
	for _, text := range []string{
		"",
		"垃圾数据\n[123]\n[1,2,3]<bad>",
		"[1,2]<0,1,0>字",
		"[abc,def]内容",
	} {
		_ = ParseKRC(text) // 只要求不 panic。
	}
}

func TestDecodeKRCErrors(t *testing.T) {
	cases := map[string]string{
		"空内容":       "",
		"非法 base64": "!!!!",
		"过短":        base64.StdEncoding.EncodeToString([]byte{1, 2, 3}),
		"zlib 头损坏":  base64.StdEncoding.EncodeToString([]byte{0, 0, 0, 0, 1, 2, 3, 4, 5}),
	}
	for name, content := range cases {
		if _, err := DecodeKRC(content); err == nil {
			t.Errorf("%s 应返回错误", name)
		}
	}
}

func TestParseLRC(t *testing.T) {
	text := "\uFEFF[ti:示例]\r\n" +
		"[00:01.00]第一行\n" +
		"[00:02.5]百分秒\n" +
		"[00:03.250]毫秒\n" +
		"[00:04.00][00:06.00]重复\n" +
		"[ar:歌手]\n"
	lines := ParseLRC(text)
	if len(lines) != 5 {
		t.Fatalf("行数 = %d，期望 5: %+v", len(lines), lines)
	}
	if lines[0].Start != time.Second || lines[0].End != 2500*time.Millisecond {
		t.Errorf("首行 = %+v", lines[0])
	}
	if lines[1].Start != 2500*time.Millisecond {
		t.Errorf("百分秒解析 = %v，期望 2.5s", lines[1].Start)
	}
	if lines[2].Start != 3250*time.Millisecond {
		t.Errorf("毫秒解析 = %v，期望 3.25s", lines[2].Start)
	}
	if lines[3].Start != 4*time.Second || lines[4].Start != 6*time.Second {
		t.Errorf("多时间标签 = %v/%v", lines[3].Start, lines[4].Start)
	}
	if lines[4].End != lines[4].Start {
		t.Errorf("末行 End 应等于 Start，得到 %+v", lines[4])
	}
	for _, line := range lines {
		if len(line.Words) != 0 {
			t.Errorf("LRC 行不应有逐字: %+v", line)
		}
	}
}
