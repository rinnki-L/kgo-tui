package tui

import (
	"fmt"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/player"
)

// Update 只做状态变换并返回 tea.Cmd；不做网络、磁盘、解码或等待。
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.layout = ComputeLayout(msg.Width, msg.Height)
		m.clampNav()
		return m, nil

	case tickMsg:
		if msg.seq != m.tickSeq {
			return m, nil // 旧 tick 链，丢弃
		}
		m.ticking = false
		return m, m.ensureTick()

	case tea.KeyPressMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

func (m Model) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	k := msg.String()
	if k == "ctrl+c" {
		return m, tea.Quit
	}
	if len(m.modals) > 0 {
		return m.handleModalKey(k)
	}

	switch k {
	case "q":
		m.pushModal(Modal{Kind: ModalQuit, Title: "退出 kgo-tui"})
	case "?":
		m.pushModal(Modal{Kind: ModalHelp, Title: "快捷键"})
	case "esc":
		if m.immersive {
			m.immersive = false
			m.status = "已退出沉浸播放页"
			return m, m.ensureTick()
		}
		if m.focus == FocusNavigation {
			m.focus = FocusContent
		} else {
			m.pushModal(Modal{Kind: ModalQuit, Title: "退出 kgo-tui"})
		}
		return m, nil

	case "tab":
		if m.layout.NavVisible {
			if m.focus == FocusNavigation {
				m.focus = FocusContent
			} else {
				m.focus = FocusNavigation
			}
		} else {
			m.focus = FocusContent
			m.status = "导航已收起，按 1–8 切页"
		}
		return m, nil

	case "i":
		m.immersive = !m.immersive
		if m.immersive {
			m.status = "沉浸播放页（骨架）"
		} else {
			m.status = "已退出沉浸播放页"
		}
		return m, m.ensureTick()

	case "up", "k":
		if m.focus == FocusNavigation {
			m.navIdx--
			m.clampNav()
		}
		return m, nil
	case "down", "j":
		if m.focus == FocusNavigation {
			m.navIdx++
			m.clampNav()
		}
		return m, nil
	case "enter":
		if m.focus == FocusNavigation {
			m.page = Page(m.navIdx + 1)
			m.focus = FocusContent
			m.setPageStatus()
		}
		return m, nil

	case "space":
		if m.playback != nil {
			if m.playback.State().Status == player.StatusPlaying {
				_ = m.playback.Pause()
				m.status = "已暂停"
			} else {
				_ = m.playback.Play()
				m.status = "开始播放（假数据）"
			}
		}
		return m, m.ensureTick()
	case "+", "=":
		m.adjustVolume(0.05)
		return m, nil
	case "-", "_":
		m.adjustVolume(-0.05)
		return m, nil
	case "r":
		m.status = "已刷新（骨架）"
		return m, nil
	case "n", "b":
		m.status = "队列尚未实现（骨架）"
		return m, nil
	case "f5":
		m.page = PageAccount
		m.navIdx = int(PageAccount) - 1
		m.focus = FocusContent
		m.status = "扫码登录尚未接入（骨架）"
		return m, nil
	}

	// 数字切页：1–8。
	if len(k) == 1 && k >= "1" && k <= "8" {
		m.page = Page(int(k[0] - '0'))
		m.navIdx = int(m.page) - 1
		m.focus = FocusContent
		m.setPageStatus()
		if m.immersive {
			m.immersive = false
		}
	}
	return m, nil
}

func (m Model) handleModalKey(k string) (tea.Model, tea.Cmd) {
	top := m.modals[len(m.modals)-1]
	switch top.Kind {
	case ModalQuit:
		switch k {
		case "y", "Y", "enter":
			return m, tea.Quit
		case "n", "N", "esc", "q":
			m.modals = m.modals[:len(m.modals)-1]
		}
	case ModalHelp:
		// 帮助弹窗任意键关闭。
		m.modals = m.modals[:len(m.modals)-1]
	}
	return m, nil
}

func (m *Model) pushModal(mod Modal) {
	m.modals = append(m.modals, mod)
}

func (m *Model) clampNav() {
	if m.navIdx < 0 {
		m.navIdx = 0
	}
	if m.navIdx > 7 {
		m.navIdx = 7
	}
	if !m.layout.NavVisible {
		m.focus = FocusContent
	}
}

func (m *Model) setPageStatus() {
	if m.page.Phase2() {
		m.status = m.page.Title() + " 未开放（phase 2）"
		return
	}
	m.status = "已切换到" + m.page.Title() + " · 页面业务待实现"
}

func (m *Model) adjustVolume(delta float64) {
	if m.playback == nil {
		return
	}
	st := m.playback.State()
	v := st.Volume + delta
	if v < 0 {
		v = 0
	}
	if v > 1 {
		v = 1
	}
	m.playback.SetVolume(v)
	m.status = fmt.Sprintf("音量 %.0f%%", v*100)
}
