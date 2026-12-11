package tui

import (
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/player"
)

// hitKind 是统一命中表的区域类型；鼠标坐标从 0 开始（docs/ui-ux.md §11）。
type hitKind int

const (
	hitNone hitKind = iota
	hitNavItem
	hitContentItem
	hitRightPane
	hitLyricLine
	hitPlayPause
	hitProgress
	hitVolume
	hitHelp
	hitModalButton
)

// hitRegion 是 View() 时生成的矩形命中区，鼠标消息到达时只查表。
type hitRegion struct {
	kind  hitKind
	x0    int
	y0    int
	w, h  int
	index int // 导航项/列表项索引
}

// hitTable 是上一帧的命中区集合。
type hitTable []hitRegion

// at 返回坐标命中的最上层区域。
func (t hitTable) at(x, y int) (hitRegion, bool) {
	for i := len(t) - 1; i >= 0; i-- {
		r := t[i]
		if x >= r.x0 && x < r.x0+r.w && y >= r.y0 && y < r.y0+r.h {
			return r, true
		}
	}
	return hitRegion{}, false
}

// mouseActionMsg 是 OnMouse 转交给 Update 的已命中动作。
type mouseActionMsg struct {
	kind   hitKind
	index  int
	x, y   int
	x0, w  int
	button tea.MouseButton
	now    time.Time
}

// modalButtonHit 生成栈顶弹窗按钮的命中区；坐标与 overlayModal 的居中一致。
func (m Model) modalButtonHit(hits hitTable) hitTable {
	mod, ok := m.topModal()
	if !ok || m.width <= 0 || m.height <= 0 {
		return hits
	}
	labels, hasButtons := modalButtonLabels(mod)
	if !hasButtons {
		return hits
	}
	x, y, w, h := m.modalRect(mod)
	if w <= 2 || h <= 2 {
		return hits
	}
	row := y + 1 + m.modalButtonRow(mod)
	if row < y || row >= y+h || row >= m.height {
		return hits
	}
	b1w := 2 + width(labels[0])
	b2w := 2 + width(labels[1])
	hits = append(hits,
		hitRegion{kind: hitModalButton, x0: x + 1, y0: row, w: b1w, h: 1, index: 0},
		hitRegion{kind: hitModalButton, x0: x + 1 + b1w + 3, y0: row, w: b2w, h: 1, index: 1},
	)
	return hits
}

// hitRegions 基于当前（上一帧）布局生成命中区。
func (m Model) hitRegions() hitTable {
	if m.width <= 0 || m.height <= 0 {
		return nil
	}
	if m.immersive {
		sc := m.immersiveScene()
		var hits hitTable
		if sc.hasBar {
			hits = append(hits, hitRegion{kind: hitProgress, x0: sc.barX, y0: sc.barY, w: sc.barW, h: 1})
		}
		if sc.playW > 0 {
			hits = append(hits, hitRegion{kind: hitPlayPause, x0: sc.playX, y0: sc.playY, w: sc.playW, h: 1})
		}
		hits = append(hits, hitRegion{
			kind: hitRightPane, x0: sc.coverX, y0: sc.coverY, w: sc.coverW, h: sc.coverH,
		})
		// 歌词逐行命中：窗口位置与渲染共用同一份布局，点击行即 seek 到该行时间戳。
		lyricX, lyricW := sc.lyricX, sc.lyricW
		if lyricW <= 0 {
			lyricX, lyricW = 0, m.width
		}
		for i, line := range sc.lyricRowLine {
			y := sc.lyricY + i
			if line < 0 || y < 0 || y >= m.height {
				continue
			}
			hits = append(hits, hitRegion{kind: hitLyricLine, x0: lyricX, y0: y, w: lyricW, h: 1, index: line})
		}
		return hits
	}
	l := m.layout
	var hits hitTable

	// 导航项：面板内第 1 行起，每页一行。
	if l.NavVisible {
		innerH := max(0, l.TopHeight-2)
		for i := 0; i < 8 && i < innerH; i++ {
			hits = append(hits, hitRegion{kind: hitNavItem, x0: 0, y0: 1 + i, w: NavWidth, h: 1, index: i})
		}
	}

	// 内容行：探索根栏目按卡片网格命中；其余列表按可视窗口与滚动偏移映射。
	if l.ContentWidth > 0 && l.TopHeight > 2 && m.listPage() {
		innerH := m.contentInnerHeight()
		innerW := l.ContentWidth - 2
		x := l.NavWidth + 1
		if m.exploreRoot() {
			cols, cardW := m.exploreGridCols(innerW)
			header := len(m.exploreHeaderLines(innerW))
			st := m.contentState()
			rows := m.exploreGridRows(innerH)
			count := m.listCount()
			for r := 0; r < rows; r++ {
				rowStart := st.scroll + r*cols
				if rowStart >= count {
					break
				}
				for c := 0; c < cols; c++ {
					idx := rowStart + c
					if idx >= count {
						break
					}
					hits = append(hits, hitRegion{
						kind: hitContentItem,
						x0:   x + c*(cardW+exploreCardGap),
						y0:   1 + header + r*(exploreCardH+exploreCardGap),
						w:    cardW, h: exploreCardH, index: idx,
					})
				}
			}
		} else {
			st := m.contentState()
			rowH := m.rowHeight()
			top := 1 + m.listLeading(innerH)
			if !l.Compact() {
				top++ // 表头
			}
			vis := m.visibleItems(innerH)
			for i := 0; i < vis; i++ {
				idx := st.scroll + i
				if idx >= m.listCount() {
					break
				}
				hits = append(hits, hitRegion{
					kind: hitContentItem, x0: x, y0: top + i*rowH, w: innerW, h: rowH, index: idx,
				})
			}
		}
	}

	// 右侧栏：单击不抢焦点，双击进沉浸页。
	if l.RightVisible {
		hits = append(hits, hitRegion{
			kind: hitRightPane, x0: l.Width - l.RightWidth, y0: 0, w: l.RightWidth, h: l.TopHeight,
		})
	}

	// 私人 FM 卡片：进度条与播放/暂停按钮使用统一命中类型。
	if m.page == PageFM && !m.immersive && l.ContentWidth > 0 && l.TopHeight > 2 {
		sc := m.fmScene(l.ContentWidth-2, l.TopHeight-2)
		xb := l.NavWidth + 1
		yb := 1
		if sc.hasBar && sc.barW > 0 {
			hits = append(hits, hitRegion{
				kind: hitProgress, x0: xb + sc.barX, y0: yb + sc.barY, w: sc.barW, h: 1,
			})
		}
		if sc.playW > 0 {
			hits = append(hits, hitRegion{
				kind: hitPlayPause, x0: xb + sc.playX, y0: yb + sc.playY, w: sc.playW, h: 1,
			})
		}
	}

	// 播放栏：播放/暂停、进度条、音量、帮助。
	if l.BottomHeight >= 2 && l.Width >= 2 {
		innerW := l.Width - 2
		y0 := l.TopHeight
		st := playerState(m.playback)
		g := m.bottomGeom(innerW, st)

		hits = append(hits, hitRegion{kind: hitPlayPause, x0: 0, y0: y0 + 1, w: 5, h: 1})
		if g.hasBar {
			hits = append(hits, hitRegion{
				kind: hitProgress, x0: 1 + g.barX, y0: y0 + 1, w: g.barW, h: 1,
			})
		}
		if g.hasVol {
			hits = append(hits, hitRegion{
				kind: hitVolume, x0: 1 + g.volX, y0: y0 + 1, w: g.volW, h: 1,
			})
		}
		help := "? 帮助"
		hits = append(hits, hitRegion{
			kind: hitHelp, x0: innerW - width(help), y0: y0 + 2, w: width(help), h: 1,
		})
	}

	return m.modalButtonHit(hits)
}

// onMouse 把上一帧命中表封进 OnMouse 回调；命中后返回一条 Update 可处理的 Msg。
func (m Model) onMouse(hits hitTable) func(tea.MouseMsg) tea.Cmd {
	return func(msg tea.MouseMsg) tea.Cmd {
		mm := msg.Mouse()
		r, ok := hits.at(mm.X, mm.Y)
		if !ok {
			// 右键是分层返回/Esc 的等价物，不要求命中具体控件。
			if mm.Button != tea.MouseRight {
				return nil
			}
			r = hitRegion{kind: hitNone}
		}
		action := mouseActionMsg{
			kind: r.kind, index: r.index,
			x: mm.X, y: mm.Y, x0: r.x0, w: r.w,
			button: mm.Button, now: time.Now(),
		}
		return func() tea.Msg { return action }
	}
}

func playerState(pb player.Playback) player.PlayerState {
	if pb == nil {
		return player.PlayerState{Duration: 3*time.Minute + 45*time.Second, Volume: 0.6}
	}
	return pb.State()
}
