package tui

import (
	"context"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
)

// 播放器的无缝衔接能力全部通过可选窄接口做类型断言，
// 不把方法加进 player.Playback，旧的 Fake/实现照常工作。
type gaplessSetter interface {
	SetGapless(bool)
}

type nextSetter interface {
	SetNext(ctx context.Context, src kugou.AudioSource) error
}

type trackSeqReader interface {
	TrackSeq() uint64
}

type nextReadyReader interface {
	NextReady() bool
}

type nextReasonReader interface {
	NextReason() string
}

// nextPrefetchMsg 是一次「预取下一首并交给引擎预热」的结果。
type nextPrefetchMsg struct {
	gen    uint64
	song   kugou.Song
	err    error
	reason string
}

// applyGapless 把设置里的无缝开关同步到播放器；不支持时返回 false。
func (m *Model) applyGapless() bool {
	setter, ok := m.playback.(gaplessSetter)
	if !ok || m.playback == nil {
		return false
	}
	setter.SetGapless(m.settings.Gapless)
	return true
}

// prefetchNextCmd 在起播后为队列下一首取链，并把地址交给引擎预热。
// 预取或预热失败只产生提示，不触碰当前播放，也不打断队列推进。
func (m *Model) prefetchNextCmd() tea.Cmd {
	q := m.queue
	pb := m.playback
	if q == nil || pb == nil || !m.settings.Gapless {
		return nil
	}
	// 起播命令可能由测试或外部直接投递；这里幂等接线，确保队列能取链。
	m.prepareQueue()
	setter, ok := pb.(nextSetter)
	if !ok {
		return nil
	}
	next, ok := q.PeekNext()
	if !ok {
		return nil
	}
	gen := m.playGen
	return func() tea.Msg {
		ctx := context.Background()
		src, err := q.PrefetchNext(ctx)
		if err != nil {
			return nextPrefetchMsg{gen: gen, song: next, err: err}
		}
		if err := setter.SetNext(ctx, src); err != nil {
			reason := ""
			if reader, ok := pb.(nextReasonReader); ok {
				reason = strings.TrimSpace(reader.NextReason())
			}
			return nextPrefetchMsg{gen: gen, song: next, err: err, reason: reason}
		}
		return nextPrefetchMsg{gen: gen, song: next}
	}
}

// onNextPrefetchMsg 只更新提示；当前曲目的播放状态不受影响。
func (m *Model) onNextPrefetchMsg(msg nextPrefetchMsg) tea.Cmd {
	if msg.gen != m.playGen {
		return nil
	}
	if msg.err == nil {
		m.nextNote = ""
		return nil
	}
	reason := msg.reason
	if reason == "" {
		reason = errReason(msg.err)
	}
	m.nextNote = "下一首无法无缝衔接：" + reason
	m.status = m.nextNote + " · 到时按常规切歌，当前播放不受影响"
	return nil
}

// pollGaplessBoundary 读取引擎的跨曲目计数；引擎自行接管下一首后 +1。
// 返回 changed 表示这一帧已处理边界（无论是否真推进了队列）。
func (m *Model) pollGaplessBoundary() (tea.Cmd, bool) {
	reader, ok := m.playback.(trackSeqReader)
	if !ok {
		return nil, false
	}
	seq := reader.TrackSeq()
	if seq == m.lastTrackSeq {
		return nil, false
	}
	m.lastTrackSeq = seq
	if m.fm.active {
		// FM 有独立游标，不推进旧队列。
		m.gaplessAhead = false
		return nil, true
	}
	if m.gaplessAhead {
		// 已经在 NextReady 分支推进过队列，等待的正是这次确认。
		m.gaplessAhead = false
		return nil, true
	}
	return m.advanceQueueForGapless(false, ""), true
}

// nextReady 报告播放器是否已有预热的下一首（不支持时视为 false）。
func (m *Model) nextReady() bool {
	reader, ok := m.playback.(nextReadyReader)
	return ok && reader.NextReady()
}

// fallbackReason 读取引擎最近一次回退原因；不支持时为空。
func (m *Model) fallbackReason() string {
	reader, ok := m.playback.(nextReasonReader)
	if !ok {
		return ""
	}
	if r := strings.TrimSpace(reader.NextReason()); r != "" {
		m.nextNote = r
	}
	return m.nextNote
}

// advanceQueueForGapless 只推进队列指针并刷新显示，不调用 Load 重建解码器。
// awaitSeq 为 true 时表示引擎尚未确认接管，下一次 TrackSeq 变化只做确认。
func (m *Model) advanceQueueForGapless(awaitSeq bool, status string) tea.Cmd {
	if m.queue == nil {
		return nil
	}
	next, ok := m.queue.Next()
	if !ok {
		m.gaplessAhead = false
		m.nowPlaying = ""
		m.status = "队列已播完 · 按 6 查看队列 · 在列表 Enter 重新起播"
		return nil
	}
	if awaitSeq {
		m.gaplessAhead = true
	}
	m.playGen++
	m.advancing = false
	m.nextNote = ""
	m.clearMediaForSwitch()
	m.nowSong = next
	m.nowPlaying = next.Hash
	if status == "" {
		status = "正在无缝播放：" + songLabel(next)
	}
	m.status = status
	m.publishDesktop()

	cmds := make([]tea.Cmd, 0, 2)
	if cmd := m.afterTrackStarted(next); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if cmd := m.prefetchNextCmd(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if len(cmds) == 0 {
		return nil
	}
	return tea.Batch(cmds...)
}
