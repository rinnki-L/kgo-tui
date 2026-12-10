package desktop

import (
	"testing"
	"time"
)

func TestTrackNotificationMapping(t *testing.T) {
	tests := []struct {
		name string
		t    Track
		body string
	}{
		{
			name: "完整元数据",
			t:    Track{Title: "晴天", Artists: []string{"周杰伦"}, Album: "叶惠美"},
			body: "晴天 — 周杰伦 · 叶惠美",
		},
		{
			name: "多歌手",
			t:    Track{Title: "歌", Artists: []string{"甲", "", "乙"}, Album: ""},
			body: "歌 — 甲 / 乙",
		},
		{
			name: "无专辑无歌手",
			t:    Track{Title: "纯音乐"},
			body: "纯音乐",
		},
		{
			name: "空元数据",
			t:    Track{},
			body: "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := TrackNotification(tt.t)
			if got.Summary != "正在播放" {
				t.Fatalf("summary = %q", got.Summary)
			}
			if got.Body != tt.body {
				t.Fatalf("body = %q, want %q", got.Body, tt.body)
			}
			if got.Urgency != UrgencyNormal {
				t.Fatalf("urgency = %d, want normal", got.Urgency)
			}
			if got.Timeout != 5*time.Second {
				t.Fatalf("timeout = %v", got.Timeout)
			}
		})
	}
}

func TestPlaybackErrorNotificationMapping(t *testing.T) {
	got := PlaybackErrorNotification("无版权")
	if got.Summary != "kgo-tui 播放失败" {
		t.Fatalf("summary = %q", got.Summary)
	}
	if got.Body != "无版权" {
		t.Fatalf("body = %q", got.Body)
	}
	if got.Urgency != UrgencyCritical {
		t.Fatalf("urgency = %d, want critical", got.Urgency)
	}
	if got.Timeout != 5*time.Second {
		t.Fatalf("timeout = %v", got.Timeout)
	}

	fallback := PlaybackErrorNotification("  ")
	if fallback.Body != "请检查网络或版权后重试" {
		t.Fatalf("空原因应使用兜底文案，得到 %q", fallback.Body)
	}
}
