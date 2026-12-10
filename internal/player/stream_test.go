package player

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestParseContentRange(t *testing.T) {
	cases := []struct {
		in    string
		start int64
		total int64
		ok    bool
	}{
		{"bytes 0-1023/4096", 0, 4096, true},
		{"bytes 128-255/*", 128, -1, true},
		{"items 0-1/2", 0, 0, false},
		{"bytes 0-1", 0, 0, false},
	}
	for _, c := range cases {
		start, total, err := parseContentRange(c.in)
		if c.ok && err != nil {
			t.Fatalf("%q: %v", c.in, err)
		}
		if !c.ok && err == nil {
			t.Fatalf("%q: 期望错误", c.in)
		}
		if c.ok && (start != c.start || total != c.total) {
			t.Fatalf("%q => %d/%d, want %d/%d", c.in, start, total, c.start, c.total)
		}
	}
}

func TestByteStreamWindowLimit(t *testing.T) {
	data := strings.Repeat("0123456789", 400) // 4000 字节
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, data)
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	s := newByteStream(ctx, srv.URL, int64(len(data)), streamConfig{windowBytes: 1024})
	defer s.Close()

	_, err := io.ReadAll(s)
	if !errors.Is(err, ErrBufferLimit) {
		t.Fatalf("ReadAll err = %v, want ErrBufferLimit", err)
	}
	s.wait()
}

func TestByteStreamSeekWithinDownloaded(t *testing.T) {
	data := []byte("0123456789abcdefghij")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "x.bin", time.Time{}, strings.NewReader(string(data)))
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	s := newByteStream(ctx, srv.URL, int64(len(data)), streamConfig{})
	defer s.Close()

	buf := make([]byte, 10)
	if _, err := io.ReadFull(s, buf); err != nil {
		t.Fatalf("首读: %v", err)
	}
	if _, err := s.Seek(5, io.SeekStart); err != nil {
		t.Fatalf("Seek: %v", err)
	}
	if _, err := io.ReadFull(s, buf[:5]); err != nil {
		t.Fatalf("回读: %v", err)
	}
	if string(buf[:5]) != "56789" {
		t.Fatalf("回读 = %q, want 56789", buf[:5])
	}
}
