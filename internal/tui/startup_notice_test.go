package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/rinnki-L/kgo-tui/internal/player"
)

func TestStartupNoticeShowsAlongsidePageStatus(t *testing.T) {
	m := New(player.NewFake(), WithStartupNotice("登录已失效，请重新扫码"))
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m = next.(Model)
	m.status = "每日推荐 · 共 3 首"

	if m.startupNotice != "登录已失效，请重新扫码" {
		t.Fatalf("启动提示未注入：%q", m.startupNotice)
	}
	frame := plainContent(m.View())
	if !strings.Contains(frame, "登录已失效，请重新扫码") {
		t.Errorf("状态栏缺少启动提示\n%s", frame)
	}
	if !strings.Contains(frame, "每日推荐 · 共 3 首") {
		t.Errorf("启动提示不应覆盖页面状态\n%s", frame)
	}
}

func TestStartupNoticeExpiresAndIgnoresStaleTicks(t *testing.T) {
	m := New(player.NewFake(), WithStartupNotice("无音频设备，使用静默播放"))
	m.status = "页面状态保留"
	seq := m.noticeSeq

	next, _ := m.Update(startupNoticeMsg{seq: seq - 1})
	m = next.(Model)
	if m.startupNotice == "" {
		t.Fatal("过期序号不应清除当前提示")
	}

	next, cmd := m.Update(startupNoticeMsg{seq: seq})
	m = next.(Model)
	if m.startupNotice != "" {
		t.Fatalf("到期后提示应清除，剩余 %q", m.startupNotice)
	}
	if cmd != nil {
		t.Fatal("提示到期不应再派生命令")
	}
	if m.status != "页面状态保留" {
		t.Fatalf("提示到期不应改动页面状态：%q", m.status)
	}
}

func TestStartupNoticeClearsOnKeyWithoutChangingStatus(t *testing.T) {
	m := New(player.NewFake(), WithStartupNotice("无音频设备，使用静默播放"))
	m.status = "页面状态保留"

	next, _ := press(t, m, keyPress('z', "z"))
	m = next
	if m.startupNotice != "" {
		t.Fatalf("按键后提示应清除，剩余 %q", m.startupNotice)
	}
	if m.status != "页面状态保留" {
		t.Fatalf("按键清除提示不应改动页面状态：%q", m.status)
	}
}

func TestRuntimeNoticeMsgReplacesWithFreshTTL(t *testing.T) {
	m := New(player.NewFake())
	next, cmd := m.Update(NoticeMsg{Text: "登录已失效，请重新扫码"})
	m = next.(Model)
	if m.startupNotice != "登录已失效，请重新扫码" {
		t.Fatalf("运行中提示未落地：%q", m.startupNotice)
	}
	if cmd == nil {
		t.Fatal("运行中提示应启动过期计时")
	}

	next, _ = m.Update(NoticeMsg{Text: "无音频设备，使用静默播放"})
	m = next.(Model)
	if m.startupNotice != "无音频设备，使用静默播放" {
		t.Fatalf("第二条提示应替换旧提示：%q", m.startupNotice)
	}
	next, _ = m.Update(startupNoticeMsg{seq: m.noticeSeq})
	m = next.(Model)
	if m.startupNotice != "" {
		t.Fatalf("新提示到期后应清除，剩余 %q", m.startupNotice)
	}
}

func TestStartupNoticeTruncatedOnNarrowScreen(t *testing.T) {
	m := New(player.NewFake(), WithStartupNotice("登录已失效，请重新扫码登录以继续使用在线功能"))
	next, _ := m.Update(tea.WindowSizeMsg{Width: 40, Height: 15})
	m = next.(Model)

	frame := plainContent(m.View())
	for _, line := range strings.Split(frame, "\n") {
		if w := lipgloss.Width(line); w > 40 {
			t.Fatalf("窄屏行宽 %d 超出窗口 40：%q\n%s", w, line, frame)
		}
	}
	if !strings.Contains(frame, "⚠") {
		t.Fatalf("窄屏仍应显示提示标记\n%s", frame)
	}
	if strings.Contains(frame, "登录已失效，请重新扫码登录以继续使用在线功能") {
		t.Fatalf("窄屏应截断长提示\n%s", frame)
	}
}

func TestStartupNoticeTTL(t *testing.T) {
	if startupNoticeTTL != 10*time.Second {
		t.Fatalf("startupNoticeTTL = %v, want 10s", startupNoticeTTL)
	}
}
