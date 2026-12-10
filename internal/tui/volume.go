package tui

import (
	"fmt"
	"math"

	tea "charm.land/bubbletea/v2"
)

const (
	// defaultVolume 是首次启动音量（百分比）。
	defaultVolume = 60
	// volumeStep 是键盘/滚轮/设置行的音量步进。
	volumeStep = 5
)

// VolumeStore 是音量持久化的可选窄接口。SettingsStore 的既有签名不变，
// 由宿主实现该接口；未实现时音量只在本次运行内生效。
type VolumeStore interface {
	LoadVolume() (int, error)
	SaveVolume(volume int) error
}

type volumeSavedMsg struct {
	volume int
	err    error
}

// WithVolume 注入启动音量（0..100）。宿主从持久化设置恢复后传入，
// TUI 在 New 里应用到播放器，不在这里读盘。
func WithVolume(v int) Option {
	return func(m *Model) {
		m.volume = clampInt(v, 0, 100)
	}
}

// setVolumePercent 是键盘 +/-、鼠标点击与设置页共用的唯一入口：
// 夹取到 0..100、即时应用到播放器、即时发起保存。
func (m *Model) setVolumePercent(v int) tea.Cmd {
	v = clampInt(v, 0, 100)
	m.volume = v
	if m.playback != nil {
		m.playback.SetVolume(float64(v) / 100)
	}
	m.status = fmt.Sprintf("音量 %d%%", v)
	m.publishDesktop()
	return m.saveVolumeCmd()
}

// setVolumeFraction 接收 0..1 的点击比例，转换为整数百分比。
func (m *Model) setVolumeFraction(frac float64) tea.Cmd {
	if frac < 0 {
		frac = 0
	}
	if frac > 1 {
		frac = 1
	}
	return m.setVolumePercent(int(math.Round(frac * 100)))
}

// adjustVolumeBy 按百分比步进调整音量。
func (m *Model) adjustVolumeBy(delta int) tea.Cmd {
	return m.setVolumePercent(m.volume + delta)
}

// saveVolumeCmd 用可选 VolumeStore 持久化当前音量；未接入时返回 nil。
func (m *Model) saveVolumeCmd() tea.Cmd {
	store, ok := m.settingsStore.(VolumeStore)
	if !ok {
		return nil
	}
	v := m.volume
	return func() tea.Msg {
		return volumeSavedMsg{volume: v, err: store.SaveVolume(v)}
	}
}

func (m *Model) onVolumeSavedMsg(msg volumeSavedMsg) {
	if msg.err == nil {
		return
	}
	m.status = fmt.Sprintf("音量 %d%% · 保存失败，本次运行内有效", msg.volume)
}
