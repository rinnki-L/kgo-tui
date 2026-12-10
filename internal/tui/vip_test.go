package tui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
	"github.com/rinnki-L/kgo-tui/internal/player"
)

// vipFakeAPI 在 waveAPI 上增加会员详情，用于账号页四态测试。
type vipFakeAPI struct {
	*waveAPI
	status kugou.VIPStatus
	err    error
	calls  int
}

func (a *vipFakeAPI) UnionVIP(context.Context) (kugou.VIPStatus, error) {
	a.calls++
	return a.status, a.err
}

func vipAccountPage(t *testing.T, w, h int, api *vipFakeAPI) Model {
	t.Helper()
	m := New(player.NewFake(), WithAPI(api), WithAuthState(true))
	sz, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	m = sz.(Model)
	if cmd := m.Init(); cmd != nil {
		m = execCmd(t, m, cmd)
	}
	next, cmd := press(t, m, keyPress('8', "8"))
	return execCmdDeep(t, next, cmd)
}

func TestAccountVIPStates(t *testing.T) {
	expiry := time.Date(2027, 1, 2, 0, 0, 0, 0, time.Local)
	tests := []struct {
		name   string
		status kugou.VIPStatus
		want   []string
	}{
		{"none", kugou.VIPStatus{}, []string{"VIP 非会员"}},
		{"svip", kugou.VIPStatus{IsVIP: true, Kind: kugou.VIPKindSVIP, HasExpiry: true, ExpiresAt: expiry},
			[]string{"svip 会员", "到期 2027-01-02"}},
		{"tvip", kugou.VIPStatus{IsVIP: true, Kind: kugou.VIPKindTVIP},
			[]string{"tvip 会员", "到期时间未知"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := &vipFakeAPI{waveAPI: newWaveAPI(1, 1), status: tt.status}
			m := vipAccountPage(t, 120, 40, api)
			frame := plainContent(m.View())
			for _, want := range tt.want {
				if !strings.Contains(frame, want) {
					t.Fatalf("VIP 状态缺少 %q\n%s", want, frame)
				}
			}
			if api.calls == 0 {
				t.Fatal("账号页应调用 UnionVIP")
			}
			assertFullFrame(t, m, 120, 40)
		})
	}
}

func TestAccountVIPErrorRetry(t *testing.T) {
	api := &vipFakeAPI{waveAPI: newWaveAPI(1, 1), err: errors.New("upstream timeout")}
	m := vipAccountPage(t, 60, 24, api)
	frame := plainContent(m.View())
	if !strings.Contains(frame, "VIP 详情加载失败") || !strings.Contains(frame, "r 重试") {
		t.Fatalf("加载失败应给可读提示\n%s", frame)
	}
	assertFullFrame(t, m, 60, 24)

	api.err = nil
	api.status = kugou.VIPStatus{IsVIP: true, Kind: kugou.VIPKindSVIP}
	next, cmd := press(t, m, keyPress('r', "r"))
	m = execCmdDeep(t, next, cmd)
	frame = plainContent(m.View())
	if !strings.Contains(frame, "svip 会员") {
		t.Fatalf("r 重试后未刷新会员详情\n%s", frame)
	}
}

// TestAccountVIPUnsupportedKeepsProfileType 保证没有 UnionVIP 的数据层回落到
// 资料自带的 VIPType，不伪造会员详情。
func TestAccountVIPUnsupportedKeepsProfileType(t *testing.T) {
	m := accountPage(t, 120, 40, newWaveAPI(1, 1))
	if !strings.Contains(plainContent(m.View()), "VIP 概念版 VIP") {
		t.Fatalf("无 UnionVIP 时应保留资料 VIPType\n%s", plainContent(m.View()))
	}
}
