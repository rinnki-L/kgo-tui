package kugou

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// KRC 解码用的 16 字节固定 XOR key（上游 util/util.js:decodeLyrics）。
// 它不是凭证，但仍只在协议层使用，不用于其它加密。
var krcXORKey = []byte{
	64, 71, 97, 119, 94, 50, 116, 71,
	81, 54, 49, 45, 206, 210, 110, 105,
}

var (
	krcLineRE = regexp.MustCompile(`^\[(\d+),(\d+)\](.*)$`)
	krcWordRE = regexp.MustCompile(`<(\d+),(\d+),(-?\d+)>`)
	// language 标签内容是 base64 的 JSON，含罗马音/翻译；允许换行前的任意空白。
	krcLanguageRE = regexp.MustCompile(`\[language:([A-Za-z0-9+/=\\]+)\]`)
	lrcTimeRE     = regexp.MustCompile(`\[(\d{1,3}):(\d{1,2})(?:[.:](\d{1,3}))?\]`)
)

// DecodeKRC 解包 KRC：base64 → 丢前 4 字节 → 16 字节循环 XOR → zlib → UTF-8。
func DecodeKRC(content string) (string, error) {
	content = strings.TrimSpace(content)
	if content == "" {
		return "", fmt.Errorf("歌词内容为空")
	}
	encoded, err := base64.StdEncoding.DecodeString(content)
	if err != nil {
		// 部分响应带 URL-safe base64 或缺失填充。
		encoded, err = base64.RawURLEncoding.DecodeString(strings.TrimRight(content, "="))
		if err != nil {
			return "", fmt.Errorf("歌词不是合法的 base64: %w", err)
		}
	}
	if len(encoded) <= 4 {
		return "", fmt.Errorf("KRC 内容过短（%d 字节）", len(encoded))
	}
	body := encoded[4:]
	for i := range body {
		body[i] ^= krcXORKey[i%len(krcXORKey)]
	}

	reader, err := zlib.NewReader(bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("解压 KRC 失败: %w", err)
	}
	defer func() { _ = reader.Close() }()
	plain, err := io.ReadAll(io.LimitReader(reader, 8<<20))
	if err != nil {
		return "", fmt.Errorf("解压 KRC 失败: %w", err)
	}
	return string(plain), nil
}

func decodeBase64Text(content string) (string, error) {
	content = strings.TrimSpace(content)
	raw, err := base64.StdEncoding.DecodeString(content)
	if err != nil {
		raw, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(content, "="))
		if err != nil {
			return "", fmt.Errorf("歌词不是合法的 base64: %w", err)
		}
	}
	return string(raw), nil
}

// ParseKRC 把解密后的 KRC 文本解析成有序歌词行。
// 行格式：[行起始ms,行时长ms]<字偏移ms,字时长ms,标志>字...
// 容错优先：无法识别的标签忽略，不 panic。
func ParseKRC(text string) []LyricLine {
	text = strings.TrimPrefix(text, "\uFEFF")
	text = strings.ReplaceAll(text, "\r", "")

	translations, romans := parseKRCLanguage(&text)

	type rawLine struct {
		line LyricLine
		idx  int
	}
	lines := make([]rawLine, 0, 64)
	lineIndex := 0
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		m := krcLineRE.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		index := lineIndex
		lineIndex++
		startMS, _ := strconv.ParseInt(m[1], 10, 64)
		durMS, _ := strconv.ParseInt(m[2], 10, 64)
		body := m[3]

		words := make([]LyricWord, 0, 8)
		var textBuilder strings.Builder
		matches := krcWordRE.FindAllStringSubmatchIndex(body, -1)
		for i, idx := range matches {
			offsetMS, _ := strconv.ParseInt(body[idx[2]:idx[3]], 10, 64)
			wordMS, _ := strconv.ParseInt(body[idx[4]:idx[5]], 10, 64)
			wordStart := idx[1]
			wordEnd := len(body)
			if i+1 < len(matches) {
				wordEnd = matches[i+1][0]
			}
			wordText := body[wordStart:wordEnd]
			textBuilder.WriteString(wordText)
			words = append(words, LyricWord{
				Start: time.Duration(startMS+offsetMS) * time.Millisecond,
				Dur:   time.Duration(wordMS) * time.Millisecond,
				Text:  wordText,
			})
		}
		lineText := textBuilder.String()
		if len(words) == 0 {
			lineText = strings.TrimSpace(body)
		}
		if lineText == "" {
			continue
		}
		lines = append(lines, rawLine{
			line: LyricLine{
				Start: time.Duration(startMS) * time.Millisecond,
				End:   time.Duration(startMS+durMS) * time.Millisecond,
				Text:  lineText,
				Words: words,
			},
			idx: index,
		})
	}

	sort.SliceStable(lines, func(i, j int) bool { return lines[i].line.Start < lines[j].line.Start })
	out := make([]LyricLine, 0, len(lines))
	for _, item := range lines {
		if item.idx < len(translations) {
			item.line.Translation = translations[item.idx]
		}
		if item.idx < len(romans) {
			item.line.Roman = romans[item.idx]
		}
		out = append(out, item.line)
	}
	return out
}

// parseKRCLanguage 取出并移除 [language:<base64>] 标签，返回翻译/罗马音的行数组。
// 上游 type=1 为翻译，type=0 为罗马音；语义仍待实测，缺失时保持为空。
func parseKRCLanguage(text *string) (translations, romans []string) {
	m := krcLanguageRE.FindStringSubmatch(*text)
	if m == nil {
		return nil, nil
	}
	*text = krcLanguageRE.ReplaceAllString(*text, "")
	decoded, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(m[1], `\`, ""))
	if err != nil {
		return nil, nil
	}
	var payload struct {
		Content []struct {
			Type         int        `json:"type"`
			LyricContent [][]string `json:"lyricContent"`
		} `json:"content"`
	}
	if err := json.Unmarshal(decoded, &payload); err != nil {
		return nil, nil
	}
	for _, item := range payload.Content {
		joined := make([]string, 0, len(item.LyricContent))
		for _, parts := range item.LyricContent {
			joined = append(joined, strings.Join(parts, ""))
		}
		switch item.Type {
		case 0:
			romans = joined
		case 1:
			translations = joined
		}
	}
	return translations, romans
}

// ParseLRC 解析普通 LRC。KRC 的 Words 为空，这里同样只填行级时间。
// 同一行可有多个时间标签；End 由下一行开始时间推出，最后一行 End=Start。
func ParseLRC(text string) []LyricLine {
	text = strings.TrimPrefix(text, "\uFEFF")
	text = strings.ReplaceAll(text, "\r", "")

	type timed struct {
		start time.Duration
		text  string
	}
	items := make([]timed, 0, 64)
	for _, line := range strings.Split(text, "\n") {
		tags := lrcTimeRE.FindAllStringSubmatchIndex(line, -1)
		if len(tags) == 0 {
			continue
		}
		body := strings.TrimSpace(line[tags[len(tags)-1][1]:])
		if body == "" {
			continue
		}
		for _, tag := range tags {
			min, _ := strconv.ParseInt(line[tag[2]:tag[3]], 10, 64)
			sec, _ := strconv.ParseInt(line[tag[4]:tag[5]], 10, 64)
			var frac int64
			if tag[6] >= 0 && tag[7] > tag[6] {
				digits := line[tag[6]:tag[7]]
				v, _ := strconv.ParseInt(digits, 10, 64)
				switch len(digits) {
				case 1:
					v *= 100 // 十分秒
				case 2:
					v *= 10 // 百分秒
				case 3:
					// 毫秒
				default:
					v = v / 1000
				}
				frac = v
			}
			start := time.Duration(min*60+sec)*time.Second + time.Duration(frac)*time.Millisecond
			items = append(items, timed{start: start, text: body})
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].start < items[j].start })

	out := make([]LyricLine, 0, len(items))
	for i, item := range items {
		end := item.start
		if i+1 < len(items) {
			end = items[i+1].start
		}
		out = append(out, LyricLine{Start: item.start, End: end, Text: item.text})
	}
	return out
}
