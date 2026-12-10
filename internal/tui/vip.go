package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
)

// vipAPI 是读取会员详情的窄接口；真实客户端实现 UnionVIP，假实现可缺席。
type vipAPI interface {
	UnionVIP(ctx context.Context) (kugou.VIPStatus, error)
}

// vipState 是账号页会员详情的加载态；只由 Update 写，View 只读。
type vipState struct {
	loading bool
	loaded  bool
	status  kugou.VIPStatus
	err     error
}

type vipMsg struct {
	gen    uint64
	status kugou.VIPStatus
	err    error
}

// vipSupported 报告数据层是否提供会员详情读取；没有时不发请求、不编数据。
func (m Model) vipSupported() bool {
	if m.api == nil {
		return false
	}
	_, ok := m.api.(vipAPI)
	return ok
}

func vipCmd(api vipAPI, gen uint64) tea.Cmd {
	return func() tea.Msg {
		status, err := api.UnionVIP(context.Background())
		return vipMsg{gen: gen, status: status, err: err}
	}
}

// reloadVIP 拉取会员详情；旧代次回包丢弃。接口缺席时清空并返回 nil。
func (m *Model) reloadVIP() tea.Cmd {
	if !m.vipSupported() {
		m.vipGen++
		m.vip = vipState{}
		return nil
	}
	m.vipGen++
	m.vip.loading = true
	m.vip.err = nil
	return vipCmd(m.api.(vipAPI), m.vipGen)
}

func (m *Model) onVIPMsg(msg vipMsg) {
	if msg.gen != m.vipGen {
		return
	}
	m.vip.loading = false
	m.vip.loaded = true
	m.vip.status = msg.status
	m.vip.err = msg.err
	if m.page == PageAccount {
		if msg.err != nil {
			m.status = "加载会员详情失败：" + errReason(msg.err) + " · 按 r 重试"
			return
		}
		m.status = vipSummary(msg.status)
	}
}

// vipText 返回资料卡里的 VIP 行。接口缺席时回落到资料自带的 VIPType，
// 这是服务端字段，不是本地编造；接口存在但未成功时明确区分加载中与失败。
func (m Model) vipText() string {
	u := m.profile.user
	if !m.vipSupported() {
		vip := strings.TrimSpace(u.VIPType)
		if vip == "" {
			vip = "未开通"
		}
		return "VIP " + vip
	}
	switch {
	case m.vip.loading && !m.vip.loaded:
		return "VIP 正在读取会员详情…"
	case m.vip.err != nil:
		return "VIP 详情加载失败：" + errReason(m.vip.err) + " · r 重试"
	case m.vip.loaded:
		return vipSummary(m.vip.status)
	default:
		return "VIP 正在读取会员详情…"
	}
}

// vipSummary 把会员总览转成一行中文；只展示状态里真实存在的字段。
func vipSummary(status kugou.VIPStatus) string {
	if !status.IsVIP {
		return "VIP 非会员"
	}
	kind := "会员"
	switch status.Kind {
	case kugou.VIPKindSVIP:
		kind = "svip 会员"
	case kugou.VIPKindTVIP:
		kind = "tvip 会员"
	case kugou.VIPKindOther:
		kind = "会员"
	}
	if status.HasExpiry && !status.ExpiresAt.IsZero() {
		return fmt.Sprintf("VIP %s · 到期 %s", kind, status.ExpiresAt.Local().Format("2006-01-02"))
	}
	return "VIP " + kind + " · 到期时间未知"
}

func vipExpiryTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Local().Format("2006-01-02")
}
