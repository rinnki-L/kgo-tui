package tui

// 布局常量，对应 docs/ui-ux.md §2。全部以字符列计。
const (
	NavWidth        = 22 // 导航固定宽度（含边框）
	BottomHeight    = 4  // 底部播放栏固定 4 行（含边框）
	MinContentCols  = 44 // 内容区硬下限（含边框），低于它进入紧凑模式
	navBreakpoint   = 88
	rightBreakpoint = 112
	rightMinWidth   = 30
	rightMaxWidth   = 42
)

// Compact 报告内容区是否低于硬下限、需要紧凑渲染（两行条目、隐藏表头）。
func (l Layout) Compact() bool {
	return l.ContentWidth < MinContentCols
}

// Layout 是一次窗口尺寸下的四区几何。
type Layout struct {
	Width  int
	Height int

	NavVisible   bool
	RightVisible bool

	NavWidth     int
	RightWidth   int
	ContentWidth int

	TopHeight    int // 上方三区共享的高度
	BottomHeight int
}

// ComputeLayout 按终端宽度分档：
//
//	W < 88        : 内容 = W
//	88 ≤ W < 112  : 内容 = W - 22
//	W ≥ 112       : 内容 = W - 22 - R，R = clamp(30, floor(W×0.28), 42)
func ComputeLayout(w, h int) Layout {
	l := Layout{Width: w, Height: h}
	if w < 0 {
		w = 0
	}
	if h < 0 {
		h = 0
	}

	if h <= BottomHeight {
		l.TopHeight = 0
		l.BottomHeight = h
	} else {
		l.BottomHeight = BottomHeight
		l.TopHeight = h - BottomHeight
	}

	l.NavVisible = w >= navBreakpoint
	l.RightVisible = w >= rightBreakpoint
	if l.NavVisible {
		l.NavWidth = NavWidth
	}
	if l.RightVisible {
		r := w * 28 / 100 // floor(W×0.28)
		if r < rightMinWidth {
			r = rightMinWidth
		}
		if r > rightMaxWidth {
			r = rightMaxWidth
		}
		l.RightWidth = r
	}
	l.ContentWidth = w - l.NavWidth - l.RightWidth
	if l.ContentWidth < 0 {
		l.ContentWidth = 0
	}
	// 右栏不得把内容区挤到硬下限以下；宽度不足时优先收起右栏。
	if l.RightVisible && l.ContentWidth < MinContentCols {
		l = l.WithoutRight()
	}
	return l
}

// WithoutRight 收起右侧正在播放栏，把宽度归还内容区。
// 私人 FM 在任何宽度都走这条路径（docs/ui-ux.md §2）。
func (l Layout) WithoutRight() Layout {
	l.RightVisible = false
	l.RightWidth = 0
	l.ContentWidth = l.Width - l.NavWidth
	if l.ContentWidth < 0 {
		l.ContentWidth = 0
	}
	return l
}
