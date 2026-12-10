package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
	"github.com/rinnki-L/kgo-tui/internal/player"
)

// TestEnsureTickStartsExactlyOneChain 验证 tick 链只有一条：重复调用不会叠加，
// 旧链通过 seq 丢弃。这是空闲/暂停时不发高频 tick 的前提（architecture §10）。
func TestEnsureTickStartsExactlyOneChain(t *testing.T) {
	m := newSized(t, 120, 40)
	m, first := press(t, m, keyPress(tea.KeySpace, ""))
	if first == nil {
		t.Fatal("播放中首次 tick 应返回命令")
	}
	if !m.ticking {
		t.Fatal("起播后 ticking 应为 true")
	}
	if second := m.ensureTick(); second != nil {
		t.Fatal("重复 ensureTick 不应叠加第二条 tick 链")
	}

	// 旧代次的 tick 被丢弃，不改变 ticking。
	msg := first()
	tick, ok := msg.(tickMsg)
	if !ok {
		t.Fatalf("tick 返回 %T", msg)
	}
	next, cmd := m.Update(tickMsg{seq: tick.seq - 1})
	m = next.(Model)
	if cmd != nil {
		t.Fatal("旧代次 tick 不应继续调度")
	}
	if !m.ticking {
		t.Fatal("丢弃旧 tick 不应释放当前链")
	}

	// 当前代次 tick 处理后会继续调度下一条。
	next, cmd = m.Update(tick)
	m = next.(Model)
	if cmd == nil {
		t.Fatal("播放中当前 tick 处理完应继续调度")
	}
}

// TestEnsureTickStopsForPausedAtZero 验证暂停且位置为 0 时不启动 tick。
func TestEnsureTickStopsForPausedAtZero(t *testing.T) {
	m := newSized(t, 120, 40)
	if err := m.playback.Load(context.Background(), kugou.AudioSource{}); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if st := m.playback.State(); st.Status != player.StatusPaused {
		t.Fatalf("Load 后状态 = %v, want Paused", st.Status)
	}
	if cmd := m.ensureTick(); cmd != nil {
		t.Fatal("暂停且位置为 0 时不应启动 tick")
	}
	if m.ticking {
		t.Fatal("暂停且位置为 0 时 ticking 应为 false")
	}
}

// BenchmarkModelViewImmersive 记录沉浸页（60ms 帧节奏下的最差绘制路径）每帧分配。
func BenchmarkModelViewImmersive(b *testing.B) {
	m := New(player.NewFake())
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m = next.(Model)
	m.immersive = true
	m.nowSong = kugou.Song{Hash: "bench", Title: "基准曲目", Artists: []string{"基准歌手"}, Duration: 3 * time.Minute}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = m.View()
	}
}

// BenchmarkModelViewNarrow 记录窄屏（无导航栏、两行条目）普通布局每帧分配，
// 与 BenchmarkModelView 一起防止宽屏优化以窄屏退化为代价。
func BenchmarkModelViewNarrow(b *testing.B) {
	m := New(player.NewFake())
	next, _ := m.Update(tea.WindowSizeMsg{Width: 60, Height: 24})
	m = next.(Model)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = m.View()
	}
}

// TestExplorePageNoFakeData 是 phase 2 边界：探索发现已接线，未注入数据层时
// 只显示「数据服务未接入」，不能出现示例卡片、示例歌单或假交互。
func TestExplorePageNoFakeData(t *testing.T) {
	m := newSized(t, 120, 40)
	next, _ := press(t, m, keyPress('3', "3"))
	m = next
	frame := plainContent(m.View())
	if !strings.Contains(frame, "探索发现 · 综合") {
		t.Fatalf("探索页缺少栏目标题\n%s", frame)
	}
	if !strings.Contains(frame, "数据服务未接入") {
		t.Fatalf("未注入数据层时应提示数据服务未接入\n%s", frame)
	}
	if strings.Contains(frame, "示例歌曲") || strings.Contains(frame, "示例歌单") {
		t.Fatalf("探索页出现假数据\n%s", frame)
	}
}
