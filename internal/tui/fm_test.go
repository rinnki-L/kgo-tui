package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
	"github.com/rinnki-L/kgo-tui/internal/kugou/fake"
	"github.com/rinnki-L/kgo-tui/internal/player"
)

// fmCall 是一次 PersonalFM 请求的可观察参数。
type fmCall struct {
	mode   kugou.FMMode
	cursor kugou.FMCursor
}

type fmReport struct {
	hash   string
	played bool
}

// fmFake 是可编排的私人 FM 假数据层：不访问网络，记录请求顺序、
// 反馈动作与历史上报，用于断言「上报在前、切歌在后」。
type fmFake struct {
	*fake.API

	mu          sync.Mutex
	calls       []fmCall
	feedback    []kugou.FMAction
	reports     []fmReport
	log         []string
	songsByCall [][]kugou.Song
	callIdx     int

	fmErr, feedbackErr, reportErr error
	urlErrs                       map[string]error
}

func newFMFake() *fmFake {
	return &fmFake{API: fake.New(), urlErrs: map[string]error{}}
}

func fmTestSong(i int) kugou.Song {
	return kugou.Song{
		Hash:     fmt.Sprintf("fm-hash-%d", i),
		Title:    fmt.Sprintf("FM 示例曲目 %d", i+1),
		Artists:  []string{"示例歌手"},
		Album:    "示例专辑",
		Duration: 3*time.Minute + 45*time.Second,
	}
}

func (a *fmFake) PersonalFM(_ context.Context, mode kugou.FMMode, cursor kugou.FMCursor) (kugou.FMResult, error) {
	a.mu.Lock()
	idx := a.callIdx
	a.callIdx++
	a.calls = append(a.calls, fmCall{mode: mode, cursor: cursor})
	a.log = append(a.log, "fm:"+string(cursor.Action))
	var songs []kugou.Song
	if idx < len(a.songsByCall) {
		songs = append([]kugou.Song(nil), a.songsByCall[idx]...)
	} else {
		songs = []kugou.Song{fmTestSong(idx)}
	}
	err := a.fmErr
	a.mu.Unlock()
	if err != nil {
		return kugou.FMResult{}, err
	}
	return kugou.FMResult{
		Songs:      songs,
		HasMore:    len(songs) > 0,
		MarkList:   fmt.Sprintf("mark-%d", idx),
		CurMark:    "cur-mark",
		SyncPoint:  int64(idx + 1),
		SongPoolID: 7,
	}, nil
}

func (a *fmFake) FMFeedback(_ context.Context, _ kugou.Song, action kugou.FMAction) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.feedback = append(a.feedback, action)
	a.log = append(a.log, "feedback:"+string(action))
	return a.feedbackErr
}

func (a *fmFake) ReportPlay(_ context.Context, song kugou.Song, played bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.reports = append(a.reports, fmReport{hash: song.Hash, played: played})
	a.log = append(a.log, fmt.Sprintf("report:%v", played))
	return a.reportErr
}

func (a *fmFake) SongURL(ctx context.Context, song kugou.Song, q kugou.Quality) (kugou.AudioSource, error) {
	a.mu.Lock()
	err := a.urlErrs[song.Hash]
	a.mu.Unlock()
	if err != nil {
		return kugou.AudioSource{}, err
	}
	return a.API.SongURL(ctx, song, q)
}

func (a *fmFake) snapshot() (calls []fmCall, feedback []kugou.FMAction, reports []fmReport, log []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	calls = append([]fmCall(nil), a.calls...)
	feedback = append([]kugou.FMAction(nil), a.feedback...)
	reports = append([]fmReport(nil), a.reports...)
	log = append([]string(nil), a.log...)
	return
}

func openFM(t *testing.T, w, h int, api kugou.MusicAPI) Model {
	t.Helper()
	m := newSizedAPI(t, w, h, api)
	next, cmd := press(t, m, keyPress('2', "2"))
	return runCmds(t, next, cmd)
}

func logIndex(log []string, want string) int {
	for i, entry := range log {
		if entry == want {
			return i
		}
	}
	return -1
}

func TestFMEntryTunesAndStartsPlayback(t *testing.T) {
	api := newFMFake()
	m := openFM(t, 120, 40, api)

	calls, _, reports, _ := api.snapshot()
	if len(calls) != 1 {
		t.Fatalf("进入 FM 应拉取一次，实际 %d", len(calls))
	}
	if calls[0].mode != kugou.FMModeNormal || calls[0].cursor.Action != kugou.FMActionLogin {
		t.Fatalf("首次调频参数 = %+v，want mode=normal action=login", calls[0])
	}
	if m.nowPlaying != "fm-hash-0" || m.nowSong.Title != "FM 示例曲目 1" {
		t.Fatalf("进入 FM 应自动起播首曲：nowPlaying=%q song=%q", m.nowPlaying, m.nowSong.Title)
	}
	if st := m.playback.State(); st.Status != player.StatusPlaying {
		t.Fatalf("播放器状态 = %v，want playing", st.Status)
	}
	if len(reports) != 1 || reports[0].hash != "fm-hash-0" || reports[0].played {
		t.Fatalf("起播应上报播放开始：%+v", reports)
	}
	if !strings.Contains(m.status, "正在播放：FM 示例曲目 1") {
		t.Fatalf("状态 = %q", m.status)
	}
}

func TestFMLikeDislikeReportsThenSwitches(t *testing.T) {
	cases := []struct {
		name   string
		key    tea.KeyPressMsg
		action kugou.FMAction
		entry  string
	}{
		{"like", keyPress('f', "f"), kugou.FMActionLike, "feedback:click_red"},
		{"dislike", keyPress('d', "d"), kugou.FMActionDislike, "feedback:garbage"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			api := newFMFake()
			api.songsByCall = [][]kugou.Song{{fmTestSong(0), fmTestSong(1)}}
			m := openFM(t, 120, 40, api)

			next, cmd := press(t, m, c.key)
			m = runCmds(t, next, cmd)

			calls, feedback, _, log := api.snapshot()
			if len(feedback) != 1 || feedback[0] != c.action {
				t.Fatalf("反馈动作 = %v，want %v", feedback, c.action)
			}
			if len(calls) != 2 {
				t.Fatalf("反馈后应切一首，FM 请求 = %d", len(calls))
			}
			if calls[1].cursor.Action != kugou.FMActionPlay || calls[1].cursor.Previous.Hash != "fm-hash-0" {
				t.Fatalf("切歌游标 = %+v，want action=play previous=fm-hash-0", calls[1])
			}
			if fi, si := logIndex(log, c.entry), logIndex(log, "fm:play"); fi < 0 || si < 0 || fi > si {
				t.Fatalf("应先上报再切歌，log = %v", log)
			}
			if m.nowPlaying != "fm-hash-1" {
				t.Fatalf("切歌后 nowPlaying = %q，want fm-hash-1", m.nowPlaying)
			}
			if _, ok := m.liked["fm-hash-0"]; c.action == kugou.FMActionLike && !ok {
				t.Fatal("喜欢后应在本地更新收藏态")
			}
		})
	}
}

func TestFMFeedbackFailureStillSwitches(t *testing.T) {
	api := newFMFake()
	api.feedbackErr = errors.New("boom")
	m := openFM(t, 120, 40, api)

	next, cmd := press(t, m, keyPress('f', "f"))
	m = runCmds(t, next, cmd)

	calls, feedback, _, _ := api.snapshot()
	if len(feedback) != 1 {
		t.Fatalf("反馈应发出一次，实际 %d", len(feedback))
	}
	if len(calls) != 2 || m.nowPlaying != "fm-hash-1" {
		t.Fatalf("上报失败后仍应切歌：calls=%d nowPlaying=%q", len(calls), m.nowPlaying)
	}
	if !strings.Contains(m.fm.notice, "上报失败") || !strings.Contains(m.fm.notice, "已继续切歌") {
		t.Fatalf("上报失败提示 = %q", m.fm.notice)
	}
	if frame := plainContent(m.View()); !strings.Contains(frame, "上报失败") {
		t.Fatalf("卡片未显示上报失败提示\n%s", frame)
	}
}

func TestFMImmersiveSkipUsesFMCursorNotQueue(t *testing.T) {
	api := newFMFake()
	q := testQueue()
	m := New(player.NewFake(), WithAPI(api), WithAuthState(true), WithQueue(q), WithQueueSource(fakeSource))
	sized, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m = sized.(Model)
	next, cmd := press(t, m, keyPress('2', "2"))
	m = runCmds(t, next, cmd)
	if m.nowPlaying != "fm-hash-0" {
		t.Fatalf("FM 未起播：nowPlaying=%q", m.nowPlaying)
	}
	queueBefore, _ := q.Current()

	next, cmd = press(t, m, keyPress('i', "i"))
	m = runCmds(t, next, cmd)
	if !m.immersive {
		t.Fatal("i 应进入沉浸播放页")
	}
	next, cmd = press(t, m, keyPress('n', "n"))
	m = runCmds(t, next, cmd)

	calls, _, reports, _ := api.snapshot()
	if len(calls) != 2 {
		t.Fatalf("沉浸页 n 应切一首 FM，实际 FM 请求 %d", len(calls))
	}
	if calls[1].cursor.Action != kugou.FMActionPlay || calls[1].cursor.Previous.Hash != "fm-hash-0" {
		t.Fatalf("切歌游标 = %+v，want action=play previous=fm-hash-0", calls[1])
	}
	if m.nowPlaying != "fm-hash-1" {
		t.Fatalf("沉浸页 n 后 nowPlaying = %q，want fm-hash-1", m.nowPlaying)
	}
	if queueAfter, _ := q.Current(); queueAfter.Hash != queueBefore.Hash {
		t.Fatalf("FM 切歌不应改动旧队列：before=%q after=%q", queueBefore.Hash, queueAfter.Hash)
	}
	found := false
	for _, r := range reports {
		if r.hash == "fm-hash-1" && !r.played {
			found = true
		}
	}
	if !found {
		t.Fatalf("切到新 FM 曲目后应上报起播：%+v", reports)
	}
}

func TestFMDesktopNextUsesFMCursor(t *testing.T) {
	api := newFMFake()
	m := openFM(t, 120, 40, api)

	upd, cmd := m.Update(DesktopActionMsg{Kind: DesktopNext})
	m = runCmds(t, upd.(Model), cmd)

	calls, _, _, _ := api.snapshot()
	if len(calls) != 2 {
		t.Fatalf("桌面 Next 应切一首 FM，实际 FM 请求 %d", len(calls))
	}
	if calls[1].cursor.Action != kugou.FMActionPlay || calls[1].cursor.Previous.Hash != "fm-hash-0" {
		t.Fatalf("桌面 Next 游标 = %+v，want action=play previous=fm-hash-0", calls[1])
	}
	if m.nowPlaying != "fm-hash-1" {
		t.Fatalf("桌面 Next 后 nowPlaying = %q，want fm-hash-1", m.nowPlaying)
	}
}

func TestFMDesktopPrevPromptsWithoutTouchingQueue(t *testing.T) {
	api := newFMFake()
	q := testQueue()
	m := New(player.NewFake(), WithAPI(api), WithAuthState(true), WithQueue(q), WithQueueSource(fakeSource))
	sized, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m = sized.(Model)
	next, cmd := press(t, m, keyPress('2', "2"))
	m = runCmds(t, next, cmd)
	queueBefore, _ := q.Current()

	upd, cmd := m.Update(DesktopActionMsg{Kind: DesktopPrev})
	m = runCmds(t, upd.(Model), cmd)

	if calls, _, _, _ := api.snapshot(); len(calls) != 1 {
		t.Fatalf("FM 没有上一首，不应发起 FM 请求，实际 %d", len(calls))
	}
	if queueAfter, _ := q.Current(); queueAfter.Hash != queueBefore.Hash {
		t.Fatalf("FM 上一首不应改动旧队列：before=%q after=%q", queueBefore.Hash, queueAfter.Hash)
	}
	if !strings.Contains(m.status, "没有上一首") || !strings.Contains(m.status, "n 下一首") {
		t.Fatalf("FM 上一首提示 = %q", m.status)
	}
}

func TestFMBatchAndChannel(t *testing.T) {
	api := newFMFake()
	m := openFM(t, 120, 40, api)

	next, cmd := press(t, m, keyPress('b', "b"))
	m = runCmds(t, next, cmd)
	calls, _, _, _ := api.snapshot()
	if len(calls) != 2 {
		t.Fatalf("换一批应再取一次，实际 %d", len(calls))
	}
	if calls[1].cursor.Action != kugou.FMActionLogin {
		t.Fatalf("换一批应重置游标用 login，实际 %q", calls[1].cursor.Action)
	}
	if calls[1].mode != kugou.FMModeNormal {
		t.Fatalf("换一批不应改频道：%q", calls[1].mode)
	}

	next, cmd = press(t, m, keyPress('m', "m"))
	m = runCmds(t, next, cmd)
	calls, _, _, _ = api.snapshot()
	if len(calls) != 3 {
		t.Fatalf("切频道应再取一次，实际 %d", len(calls))
	}
	if m.fm.mode != kugou.FMModeSmall || calls[2].mode != kugou.FMModeSmall {
		t.Fatalf("频道未切换：state=%q call=%q", m.fm.mode, calls[2].mode)
	}
	if !strings.Contains(plainContent(m.View()), "频道 ‹ 小众 ›") {
		t.Fatalf("界面未显示新频道\n%s", plainContent(m.View()))
	}
}

func TestFMNaturalEndAdvancesOnceWithHistory(t *testing.T) {
	api := newFMFake()
	api.songsByCall = [][]kugou.Song{{fmTestSong(0)}}
	m := openFM(t, 120, 40, api)

	m.lastPlayer = m.playback.State()
	_ = m.playback.Seek(m.playback.State().Duration)

	next, cmd := m.Update(tickMsg{seq: m.tickSeq})
	m = next.(Model)
	m = runCmds(t, m, cmd)

	calls, _, reports, log := api.snapshot()
	if len(calls) != 2 {
		t.Fatalf("自然播完应推进一次，实际 FM 请求 %d", len(calls))
	}
	if calls[1].cursor.Action != kugou.FMActionPlay ||
		calls[1].cursor.Previous.Hash != "fm-hash-0" ||
		!calls[1].cursor.Overplay {
		t.Fatalf("自然结束游标 = %+v，want play/previous/overplay", calls[1].cursor)
	}
	found := false
	for _, r := range reports {
		if r.hash == "fm-hash-0" && r.played {
			found = true
		}
	}
	if !found {
		t.Fatalf("自然结束未上报完成：%+v", reports)
	}
	if ri, fi := logIndex(log, "report:true"), logIndex(log, "fm:play"); ri < 0 || fi < 0 || ri > fi {
		t.Fatalf("应先上报完成再推进，log = %v", log)
	}
	if m.nowPlaying != "fm-hash-1" {
		t.Fatalf("续播后 nowPlaying = %q", m.nowPlaying)
	}

	// 同一首结束不重复推进。
	next, cmd = m.Update(tickMsg{seq: m.tickSeq})
	m = next.(Model)
	m = runCmds(t, m, cmd)
	if calls, _, _, _ = api.snapshot(); len(calls) != 2 {
		t.Fatalf("结束只应推进一次，后续 tick 又请求了 %d 次", len(calls))
	}
}

func TestFMNotLoggedInGuidesLogin(t *testing.T) {
	api := newFMFake()
	api.API.LoggedIn = false
	m := New(player.NewFake(), WithAPI(api), WithAuthState(false))
	resized, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m = resized.(Model)
	next, cmd := press(t, m, keyPress('2', "2"))
	m = runCmds(t, next, cmd)

	if calls, _, _, _ := api.snapshot(); len(calls) != 0 {
		t.Fatalf("未登录不应请求 FM，实际 %d 次", len(calls))
	}
	frame := plainContent(m.View())
	if !strings.Contains(frame, "未登录") || !strings.Contains(frame, "F5 扫码") {
		t.Fatalf("未登录态缺少登录引导\n%s", frame)
	}
	if !strings.Contains(m.status, "需要登录") {
		t.Fatalf("未登录状态栏 = %q", m.status)
	}
}

func TestFMStates(t *testing.T) {
	t.Run("tuning", func(t *testing.T) {
		m := newSizedAPI(t, 120, 40, newFMFake())
		next, _ := press(t, m, keyPress('2', "2"))
		m = next
		if !m.fm.loading {
			t.Fatal("进入 FM 后应处于调频中")
		}
		frame := plainContent(m.View())
		if !strings.Contains(frame, "正在调频…") || !strings.Contains(frame, "Esc/q 返回") {
			t.Fatalf("调频中状态缺少文案\n%s", frame)
		}
	})

	t.Run("no-recommendation", func(t *testing.T) {
		api := newFMFake()
		api.songsByCall = [][]kugou.Song{nil}
		m := openFM(t, 120, 40, api)
		frame := plainContent(m.View())
		if !strings.Contains(frame, "暂无推荐") || !strings.Contains(frame, "b 换一批") {
			t.Fatalf("无推荐态缺少下一步\n%s", frame)
		}
	})

	t.Run("playback-failed", func(t *testing.T) {
		api := newFMFake()
		api.urlErrs["fm-hash-0"] = kugou.ErrNoCopyright
		m := openFM(t, 120, 40, api)
		frame := plainContent(m.View())
		if !strings.Contains(frame, "播放失败") || !strings.Contains(frame, "Enter 重试") {
			t.Fatalf("播放失败态缺少下一步\n%s", frame)
		}
		if m.nowPlaying != "" {
			t.Fatalf("播放失败不应标记正在播放：%q", m.nowPlaying)
		}
	})
}

func TestFMSnapshots(t *testing.T) {
	for _, c := range []struct {
		name string
		w, h int
	}{
		{"fm-120x40", 120, 40},
		{"fm-60x24", 60, 24},
	} {
		t.Run(c.name, func(t *testing.T) {
			api := newFMFake()
			api.songsByCall = [][]kugou.Song{{fmTestSong(0), fmTestSong(1)}}
			m := openFM(t, c.w, c.h, api)
			_ = m.playback.Seek(42 * time.Second)
			_ = m.playback.Pause()
			m.setFMStatus()

			assertFullFrame(t, m, c.w, c.h)
			frame := plainContent(m.View())
			for _, want := range []string{"私人 FM", "FM 示例曲目 1", "下一首：FM 示例曲目 2", "音量 60%"} {
				if !strings.Contains(frame, want) {
					t.Errorf("帧中缺少 %q\n%s", want, frame)
				}
			}
			goldenView(t, c.name, m)
		})
	}
}

func TestFMLeaveReturnsToSource(t *testing.T) {
	api := newFMFake()
	m := openFM(t, 120, 40, api)
	next, _ := press(t, m, keyPress('q', "q"))
	m = next
	if m.Page() != PageDaily {
		t.Fatalf("Esc/q 应返回来源页，page = %v", m.Page())
	}
	if m.nowPlaying == "" {
		t.Fatal("离开 FM 不应停止播放")
	}
	if !strings.Contains(m.status, "私人 FM 继续播放") {
		t.Fatalf("返回状态 = %q", m.status)
	}
}
