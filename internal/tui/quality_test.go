package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/config"
	"github.com/rinnki-L/kgo-tui/internal/kugou"
	"github.com/rinnki-L/kgo-tui/internal/kugou/fake"
	"github.com/rinnki-L/kgo-tui/internal/player"
)

func TestErrReasonRateLimitFirst(t *testing.T) {
	rate := fmt.Errorf("请求过于频繁（HTTP 429），请稍后再试: %w", kugou.ErrNetwork)
	if got := errReason(rate); got != "操作过于频繁，请稍后再试" {
		t.Fatalf("429 原因 = %q，期望限流专属文案", got)
	}
	english := fmt.Errorf("too many requests: %w", kugou.ErrNetwork)
	if got := errReason(english); got != "操作过于频繁，请稍后再试" {
		t.Fatalf("too many requests 原因 = %q", got)
	}

	cases := []struct {
		err  error
		want string
	}{
		{fmt.Errorf("包装: %w", kugou.ErrNotLoggedIn), "未登录"},
		{fmt.Errorf("包装: %w", kugou.ErrNoCopyright), "无版权"},
		{fmt.Errorf("包装: %w", kugou.ErrVIPOnly), "需要 VIP"},
		{fmt.Errorf("包装: %w", kugou.ErrURLExpired), "播放地址已过期"},
		{fmt.Errorf("包装: %w", kugou.ErrNetwork), "网络失败"},
	}
	for _, c := range cases {
		if got := errReason(c.err); got != c.want {
			t.Errorf("errReason(%v) = %q, want %q", c.err, got, c.want)
		}
	}
}

func TestErrReasonFallbackHidesRawError(t *testing.T) {
	raw := errors.New("kugou: android 签名缺少盐值配置: HTTP 500 internal")
	if got := errReason(raw); got != "请求失败" {
		t.Fatalf("兜底原因 = %q，期望固定中文", got)
	}
	if strings.Contains(errReason(raw), "kugou") || strings.Contains(errReason(raw), "android") {
		t.Fatal("兜底不得回显原始错误")
	}
}

func TestDailyRateLimitStatusKeepsRetry(t *testing.T) {
	api := &failingAPI{API: fake.New()}
	m := loadedDaily(t, 120, 40, api)
	api.setErr(fmt.Errorf("请求过于频繁（HTTP 429），请稍后再试: %w", kugou.ErrNetwork))
	next, cmd := press(t, m, keyPress('r', "r"))
	m = execCmd(t, next, cmd)

	frame := plainContent(m.View())
	for _, want := range []string{"操作过于频繁，请稍后再试", "按 r 重试"} {
		if !strings.Contains(frame, want) {
			t.Errorf("限流态缺少 %q\n%s", want, frame)
		}
	}
	if strings.Contains(frame, "网络失败") {
		t.Errorf("限流未被优先识别，仍显示网络失败\n%s", frame)
	}
}

// totalAPI 模拟实现了 SearchWithTotal 的真实客户端。
type totalAPI struct {
	*fake.API
	total int
}

func (a *totalAPI) SearchWithTotal(ctx context.Context, keyword string, page int) ([]kugou.Song, int, bool, error) {
	songs, hasMore, err := a.API.Search(ctx, keyword, page)
	return songs, a.total, hasMore, err
}

func TestSearchShowsUpstreamTotal(t *testing.T) {
	m := searched(t, 120, 40, &totalAPI{API: fake.New(), total: 45}, "示例")
	if !strings.Contains(m.status, "找到歌曲 共 45 首") {
		t.Fatalf("状态 = %q，期望显示上游总数", m.status)
	}
	if !strings.Contains(plainContent(m.View()), "搜索 · 歌曲 · 共 45 首") {
		t.Fatalf("标题未显示总数\n%s", plainContent(m.View()))
	}
}

func TestSearchWithoutTotalLabelsPageCount(t *testing.T) {
	m := searched(t, 120, 40, fake.New(), "示例")
	if !strings.Contains(m.status, "找到歌曲 本页 2 首") {
		t.Fatalf("无 total 的状态 = %q", m.status)
	}
	if !strings.Contains(plainContent(m.View()), "本页 2 首") {
		t.Fatal("无 total 时标题应标注本页条数")
	}
}

// volumeTestStore 同时实现 SettingsStore 与 VolumeStore。
type volumeTestStore struct {
	staticStore
	volume    int
	volumeErr error
	saveFails bool
	loadErr   error
}

func (s *volumeTestStore) LoadVolume() (int, error) { return s.volume, s.loadErr }
func (s *volumeTestStore) SaveVolume(v int) error {
	if s.saveFails {
		return errors.New("只读")
	}
	s.volume = v
	return nil
}

func TestVolumeRestoresAndPersists(t *testing.T) {
	store := &volumeTestStore{staticStore: staticStore{load: config.DefaultSettings()}, volume: 35}
	m := New(player.NewFake(), WithAPI(fake.New()), WithSettingsStore(store), WithVolume(store.volume))
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m = next.(Model)

	if m.volume != 35 {
		t.Fatalf("启动音量 = %d, want 35", m.volume)
	}
	if got := m.playback.State().Volume; got < 0.349 || got > 0.351 {
		t.Fatalf("启动时播放器音量 = %v, want 0.35", got)
	}

	next2, cmd := press(t, m, keyPress('+', "+"))
	m = execCmd(t, next2, cmd)
	if m.volume != 40 || store.volume != 40 {
		t.Fatalf("+ 后音量 = %d / 存储 %d, want 40/40", m.volume, store.volume)
	}
	if got := m.playback.State().Volume; got < 0.399 || got > 0.401 {
		t.Fatalf("+ 后播放器音量 = %v", got)
	}

	next3, cmd := press(t, m, keyPress('-', "-"))
	m = execCmd(t, next3, cmd)
	if m.volume != 35 || store.volume != 35 {
		t.Fatalf("- 后音量 = %d / 存储 %d", m.volume, store.volume)
	}

	// 重启：宿主从存储读出音量，再注入 TUI。
	restarted := New(player.NewFake(), WithAPI(fake.New()), WithSettingsStore(store), WithVolume(store.volume))
	if restarted.volume != 35 || restarted.playback.State().Volume < 0.349 {
		t.Fatalf("重启音量 = %d / 播放器 %v", restarted.volume, restarted.playback.State().Volume)
	}
}

func TestVolumeMuteIsZeroAndRestorable(t *testing.T) {
	store := &volumeTestStore{staticStore: staticStore{load: config.DefaultSettings()}, volume: 60}
	m := New(player.NewFake(), WithAPI(fake.New()), WithSettingsStore(store), WithVolume(60))
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m = next.(Model)

	var region hitRegion
	for _, r := range m.hitRegions() {
		if r.kind == hitVolume {
			region = r
			break
		}
	}
	if region.w == 0 {
		t.Fatal("播放栏应生成音量命中区")
	}
	v := m.View()
	clickMsg := v.OnMouse(tea.MouseClickMsg{X: region.x0, Y: region.y0, Button: tea.MouseLeft})
	if clickMsg == nil {
		t.Fatal("音量区点击未生成消息")
	}
	nextClick, saveCmd := m.Update(clickMsg())
	m = execCmd(t, nextClick.(Model), saveCmd)
	if m.volume != 0 {
		t.Fatalf("点击音量区左端 = %d%%, want 0（静音）", m.volume)
	}
	if store.volume != 0 {
		t.Fatalf("静音未持久化：存储 = %d", store.volume)
	}
	if !strings.Contains(plainContent(m.View()), "音量 0%") {
		t.Fatal("播放栏未显示 0%")
	}

	next2, cmd := press(t, m, keyPress('+', "+"))
	m = execCmd(t, next2, cmd)
	if m.volume != volumeStep || m.playback.State().Volume <= 0 {
		t.Fatalf("静音后 + 未恢复：%d / %v", m.volume, m.playback.State().Volume)
	}
}

func TestVolumeSaveFailureVisible(t *testing.T) {
	store := &volumeTestStore{staticStore: staticStore{load: config.DefaultSettings()}, volume: 60, saveFails: true}
	m := New(player.NewFake(), WithAPI(fake.New()), WithSettingsStore(store), WithVolume(60))
	next2, cmd := press(t, m, keyPress('+', "+"))
	m = execCmd(t, next2, cmd)
	if !strings.Contains(m.status, "保存失败") || !strings.Contains(m.status, "本次运行内有效") {
		t.Fatalf("保存失败状态 = %q", m.status)
	}
}

func TestSettingsVolumeRowAdjustsSameSource(t *testing.T) {
	store := &volumeTestStore{staticStore: staticStore{load: config.DefaultSettings()}, volume: 55}
	raw := New(player.NewFake(), WithAPI(newWaveAPI(1, 1)), WithSettingsStore(store), WithVolume(55))
	sized, _ := raw.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m := openSettings(t, sized.(Model))
	m = settingsCursorTo(t, m, settingsVolumeRow)
	next, cmd := press(t, m, keyPress(tea.KeyLeft, ""))
	m = execCmd(t, next, cmd)
	if m.volume != 50 || store.volume != 50 {
		t.Fatalf("设置行 -5 后音量 = %d / 存储 %d", m.volume, store.volume)
	}
	if !strings.Contains(plainContent(m.View()), "‹ 50% ›") {
		t.Fatalf("设置页未显示 50%%\n%s", plainContent(m.View()))
	}
	if m.playback.State().Volume < 0.499 || m.playback.State().Volume > 0.501 {
		t.Fatalf("设置行调整未同步播放器：%v", m.playback.State().Volume)
	}
}

func TestFavoriteSharedAcrossPagesAndPlaybar(t *testing.T) {
	m := loadedDaily(t, 120, 40, fake.New())
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = execCmd(t, next, cmd) // 第一首起播，nowSong 有值
	song := m.nowSong
	if song.Hash == "" {
		t.Fatal("起播后 nowSong 为空")
	}

	next2, cmd := press(t, m, keyPress('c', "c"))
	m = execCmd(t, next2, cmd)
	if !m.likedFor(song) {
		t.Fatal("收藏后共享状态未更新")
	}
	frame := plainContent(m.View())
	if !strings.Contains(frame, "♥") || !strings.Contains(frame, song.Title) {
		t.Errorf("播放栏未反映收藏态\n%s", frame)
	}
	if !strings.Contains(frame, "♥ 已收藏") {
		t.Errorf("右侧栏未反映收藏态\n%s", frame)
	}

	// 队列页同一 Hash 的条目同步显示 ♥。
	m, _ = press(t, m, keyPress('6', "6"))
	if m.Page() != PageQueue {
		t.Fatalf("数字键 6 后页面 = %v", m.Page())
	}
	if !strings.Contains(plainContent(m.View()), "♥") {
		t.Fatalf("队列页未反映收藏态\n%s", plainContent(m.View()))
	}

	// 取消收藏后各页面一起回退。
	m, _ = press(t, m, keyPress('1', "1"))
	next3, cmd := press(t, m, keyPress('c', "c"))
	m = execCmd(t, next3, cmd)
	if m.likedFor(song) {
		t.Fatal("取消收藏后共享状态未回退")
	}
	frame = plainContent(m.View())
	if strings.Contains(frame, "♥ 已收藏") {
		t.Errorf("右侧栏仍显示已收藏\n%s", frame)
	}
}

func TestAnonymousDailySuccessKeepsLoggedOut(t *testing.T) {
	// 匿名每日推荐仍可能返回公开数据；这里模拟接口成功但会话为空。
	m := New(player.NewFake(), WithAPI(fake.New()), WithAuthState(false))
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m = execCmd(t, next.(Model), m.Init())

	if m.auth != authLoggedOut {
		t.Fatalf("匿名每日推荐成功后 auth = %v, want loggedOut", m.auth)
	}
	if len(m.daily.songs) == 0 {
		t.Fatal("匿名数据应正常展示，不应被丢弃")
	}
	frame := plainContent(m.View())
	if !strings.Contains(frame, "○ 未登录") || !strings.Contains(frame, "F5 扫码") {
		t.Errorf("未登录文案缺失\n%s", frame)
	}
	if strings.Contains(frame, "● 已登录") {
		t.Errorf("匿名每日推荐成功不得显示已登录\n%s", frame)
	}
}

func TestWithAuthStateInjectedShowsLoggedIn(t *testing.T) {
	loggedIn := New(player.NewFake(), WithAuthState(true))
	next, _ := loggedIn.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	if frame := plainContent(next.(Model).View()); !strings.Contains(frame, "● 已登录") {
		t.Errorf("注入已登录后导航未显示\n%s", frame)
	}

	anon := New(player.NewFake(), WithAuthState(false))
	next, _ = anon.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	if frame := plainContent(next.(Model).View()); strings.Contains(frame, "● 已登录") || !strings.Contains(frame, "○ 未登录") {
		t.Errorf("注入未登录后导航状态错误\n%s", frame)
	}
}

func TestLoginSuccessThenLogoutUpdatesAuth(t *testing.T) {
	api := newWaveAPI(1, 1)
	api.setLogin(false)
	api.setQRStates(
		kugou.LoginState{Status: kugou.LoginWaiting},
		kugou.LoginState{Status: kugou.LoginScanned},
		kugou.LoginState{Status: kugou.LoginOK, Nickname: "测试用户", UserID: "90001"},
	)
	m := New(player.NewFake(), WithAPI(api), WithAuthState(false))
	sized, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m = sized.(Model)
	m = execCmd(t, m, m.Init())
	next, cmd := press(t, m, keyPress('8', "8"))
	m = execCmd(t, next, cmd)
	if m.auth != authLoggedOut {
		t.Fatalf("登录前 auth = %v, want loggedOut", m.auth)
	}

	m = startQR(t, m)
	m, _ = pollOnce(t, m)
	m, _ = pollOnce(t, m)
	m, follow := pollOnce(t, m)
	m = execCmd(t, m, follow)
	if m.auth != authLoggedIn {
		t.Fatalf("扫码成功后 auth = %v, want loggedIn", m.auth)
	}

	next, _ = press(t, m, keyPress(tea.KeyF9, ""))
	m = next
	next, _ = press(t, m, keyPress(tea.KeyTab, ""))
	m = next
	next, cmd = press(t, m, keyPress(tea.KeyEnter, ""))
	m = execCmd(t, next, cmd)
	if m.auth != authLoggedOut {
		t.Fatalf("退出登录后 auth = %v, want loggedOut", m.auth)
	}
}

// qualityAPI 在 waveAPI 基础上按音质返回不同结果，用于验证 Hi-Res 降级。
type qualityAPI struct {
	*waveAPI
	highErr, flacErr, q320Err error
	requested                 []kugou.Quality
}

func (a *qualityAPI) SongURL(_ context.Context, song kugou.Song, q kugou.Quality) (kugou.AudioSource, error) {
	a.requested = append(a.requested, q)
	var err error
	switch q {
	case kugou.QualityHiRes:
		err = a.highErr
	case kugou.QualityFLAC:
		err = a.flacErr
	default:
		err = a.q320Err
	}
	if err != nil {
		return kugou.AudioSource{}, err
	}
	return kugou.AudioSource{
		URL: "https://example.invalid/" + song.Hash + ".flac", Format: "flac",
		ExpiresAt: time.Now().Add(10 * time.Minute), Size: 1 << 20,
	}, nil
}

func highQualityModel(t *testing.T, api kugou.MusicAPI) Model {
	t.Helper()
	settings := config.DefaultSettings()
	settings.Quality = "high"
	store := &staticStore{load: settings}
	m := New(player.NewFake(), WithAPI(api), WithSettingsStore(store), WithAuthState(true))
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m = execCmd(t, next.(Model), next.(Model).Init())
	return m
}

func TestSettingsQualityHiResOptionPersists(t *testing.T) {
	store := &staticStore{load: config.DefaultSettings()}
	m := openSettings(t, newSizedWithStore(t, 120, 40, WithSettingsStore(store)))
	m = settingsCursorTo(t, m, 0)
	// 320K → FLAC → Hi-Res；逐次执行保存命令，避免保存期间按键被忽略。
	next, cmd := press(t, m, keyPress(tea.KeyRight, ""))
	m = execCmd(t, next, cmd)
	next, cmd = press(t, m, keyPress(tea.KeyRight, ""))
	if !strings.Contains(next.status, "Hi-Res") || !strings.Contains(next.status, "下一次取地址生效") {
		t.Fatalf("状态 = %q", next.status)
	}
	m = execCmd(t, next, cmd)
	if m.settings.Quality != "high" || m.quality != kugou.QualityHiRes {
		t.Fatalf("音质 = %q/%v, want high/HiRes", m.settings.Quality, m.quality)
	}
	if store.saved == nil || store.saved.Quality != "high" {
		t.Fatalf("Hi-Res 未持久化：%+v", store.saved)
	}
	if !strings.Contains(plainContent(m.View()), "Hi-Res") {
		t.Fatalf("设置页未显示 Hi-Res\n%s", plainContent(m.View()))
	}
}

func TestSettingsQualityChangeAffectsNextFetch(t *testing.T) {
	api := &qualityAPI{waveAPI: newWaveAPI(1, 1)}
	store := &staticStore{load: config.DefaultSettings()}
	m := newSizedWithStore(t, 120, 40, WithAPI(api), WithSettingsStore(store), WithAuthState(true))
	m = execCmd(t, m, m.Init())
	m = openSettings(t, m)
	m = settingsCursorTo(t, m, 0)
	next, cmd := press(t, m, keyPress(tea.KeyRight, ""))
	m = execCmd(t, next, cmd)
	next, cmd = press(t, m, keyPress(tea.KeyRight, ""))
	m = execCmd(t, next, cmd)
	if m.quality != kugou.QualityHiRes {
		t.Fatalf("音质 = %v, want HiRes", m.quality)
	}

	// 回到每日推荐起播：取链必须使用刚切换的 Hi-Res。
	m, _ = press(t, m, keyPress('1', "1"))
	next, cmd = press(t, m, keyPress(tea.KeyEnter, ""))
	m = execCmd(t, next, cmd)
	if len(api.requested) == 0 || api.requested[0] != kugou.QualityHiRes {
		t.Fatalf("取链音质序列 = %v, want 首次 HiRes", api.requested)
	}
}

func TestHiResUnavailableFallsBackToFLACWithNotice(t *testing.T) {
	api := &qualityAPI{waveAPI: newWaveAPI(1, 1), highErr: kugou.ErrQualityUnavailable}
	m := highQualityModel(t, api)
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = execCmd(t, next, cmd)

	if m.nowPlaying == "" {
		t.Fatal("Hi-Res 不可用后 FLAC 应成功起播")
	}
	for _, want := range []string{"该曲不支持 Hi-Res", "已按 FLAC 播放", "设置页可改音质"} {
		if !strings.Contains(m.status, want) {
			t.Errorf("降级提示缺少 %q：%q", want, m.status)
		}
	}
	if len(api.requested) < 2 || api.requested[0] != kugou.QualityHiRes || api.requested[1] != kugou.QualityFLAC {
		t.Fatalf("取链音质序列 = %v, want HiRes→FLAC", api.requested)
	}
}

func TestHiResUnavailableFallsBackTo320(t *testing.T) {
	api := &qualityAPI{
		waveAPI: newWaveAPI(1, 1),
		highErr: kugou.ErrQualityUnavailable,
		flacErr: kugou.ErrQualityUnavailable,
	}
	m := highQualityModel(t, api)
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = execCmd(t, next, cmd)

	if m.nowPlaying == "" {
		t.Fatal("FLAC 也不可用后 320K 应成功起播")
	}
	for _, want := range []string{"该曲不支持 Hi-Res", "已按 320K 播放", "设置页可改音质"} {
		if !strings.Contains(m.status, want) {
			t.Errorf("降级提示缺少 %q：%q", want, m.status)
		}
	}
	if len(api.requested) < 3 || api.requested[2] != kugou.Quality320 {
		t.Fatalf("取链音质序列 = %v, want HiRes→FLAC→320", api.requested)
	}
}

func TestHiResAllFallbacksFailShowsNextStep(t *testing.T) {
	api := &qualityAPI{
		waveAPI: newWaveAPI(1, 1),
		highErr: kugou.ErrQualityUnavailable,
		flacErr: kugou.ErrQualityUnavailable,
		q320Err: kugou.ErrQualityUnavailable,
	}
	m := highQualityModel(t, api)
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = execCmd(t, next, cmd)

	if m.nowPlaying != "" {
		t.Fatalf("全部回退失败后不应显示正在播放：%q", m.nowPlaying)
	}
	for _, want := range []string{"该曲不支持 Hi-Res", "回退也未取到地址", "设置页可改音质", "n 手动下一首"} {
		if !strings.Contains(m.status, want) {
			t.Errorf("失败提示缺少 %q：%q", want, m.status)
		}
	}
	if len(api.requested) != 4 {
		t.Fatalf("取链次数 = %v, want HiRes/FLAC/320/128 各一次", api.requested)
	}
	for i, want := range []kugou.Quality{kugou.QualityHiRes, kugou.QualityFLAC, kugou.Quality320, kugou.Quality128} {
		if api.requested[i] != want {
			t.Fatalf("取链序列 = %v, 第 %d 位应为 %v", api.requested, i, want)
		}
	}
}

// chainAPI 按档位表决定每个音质是否可用，并记录请求顺序；用于验证任意起始档
// 的“从所选档向下取最高可用档”行为（不依赖网络）。
type chainAPI struct {
	*waveAPI
	available map[kugou.Quality]bool
	requested []kugou.Quality
}

func (a *chainAPI) SongURL(_ context.Context, song kugou.Song, q kugou.Quality) (kugou.AudioSource, error) {
	a.requested = append(a.requested, q)
	if !a.available[q] {
		return kugou.AudioSource{}, fmt.Errorf("该档不可用: %w", kugou.ErrQualityUnavailable)
	}
	return kugou.AudioSource{
		URL: "https://example.invalid/" + song.Hash, Format: "mp3",
		ExpiresAt: time.Now().Add(10 * time.Minute), Size: 1 << 20,
	}, nil
}

// qualityModel 用指定音质档构造并初始化一个可起播的模型。
func qualityModel(t *testing.T, api kugou.MusicAPI, setting string) Model {
	t.Helper()
	settings := config.DefaultSettings()
	settings.Quality = setting
	store := &staticStore{load: settings}
	m := New(player.NewFake(), WithAPI(api), WithSettingsStore(store), WithAuthState(true))
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	return execCmd(t, next.(Model), next.(Model).Init())
}

func TestQualityDowngradeToBestAvailable(t *testing.T) {
	cases := []struct {
		name      string
		setting   string
		want      kugou.Quality
		available map[kugou.Quality]bool
		actual    kugou.Quality
	}{
		{"选 Hi-Res 只有 FLAC", "high", kugou.QualityHiRes, map[kugou.Quality]bool{kugou.QualityFLAC: true}, kugou.QualityFLAC},
		{"选 Hi-Res 只有 320", "high", kugou.QualityHiRes, map[kugou.Quality]bool{kugou.Quality320: true}, kugou.Quality320},
		{"选 Hi-Res 只有 128", "high", kugou.QualityHiRes, map[kugou.Quality]bool{kugou.Quality128: true}, kugou.Quality128},
		{"选 FLAC 只有 320", "flac", kugou.QualityFLAC, map[kugou.Quality]bool{kugou.Quality320: true}, kugou.Quality320},
		{"选 320 只有 128", "320", kugou.Quality320, map[kugou.Quality]bool{kugou.Quality128: true}, kugou.Quality128},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			api := &chainAPI{waveAPI: newWaveAPI(1, 1), available: c.available}
			m := qualityModel(t, api, c.setting)
			next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
			m = execCmd(t, next, cmd)

			if m.nowPlaying == "" {
				t.Fatalf("应起播，status=%q", m.status)
			}
			wantStatus := fmt.Sprintf("该曲不支持 %s，已按 %s 播放", qualityLabel(c.want), qualityLabel(c.actual))
			if !strings.Contains(m.status, wantStatus) {
				t.Errorf("降级提示 = %q，期望含 %q", m.status, wantStatus)
			}
			if !strings.Contains(m.status, "设置页可改音质") {
				t.Errorf("降级提示应给出下一步：%q", m.status)
			}
			if len(api.requested) == 0 || api.requested[0] != c.want {
				t.Fatalf("首次取链档位 = %v，want 起始 %v", api.requested, c.want)
			}
			for _, q := range api.requested {
				if q > c.want {
					t.Errorf("不应向上尝试：请求 %v 高于起始 %v", qualityLabel(q), qualityLabel(c.want))
				}
			}
		})
	}
}

func TestQualityAvailableNoDowngradeNotice(t *testing.T) {
	// 选中档可用：直接起播，不得出现“该曲不支持 / 已按”的降级提示。
	api := &chainAPI{waveAPI: newWaveAPI(1, 1), available: map[kugou.Quality]bool{kugou.QualityHiRes: true}}
	m := qualityModel(t, api, "high")
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = execCmd(t, next, cmd)

	if m.nowPlaying == "" {
		t.Fatalf("Hi-Res 可用时应直接起播，status=%q", m.status)
	}
	if strings.Contains(m.status, "该曲不支持") || strings.Contains(m.status, "已按") {
		t.Errorf("不应出现降级提示：%q", m.status)
	}
	if len(api.requested) != 1 || api.requested[0] != kugou.QualityHiRes {
		t.Errorf("取链序列 = %v，want 仅 HiRes", api.requested)
	}
}

func TestQualityAllUnavailableReportsError(t *testing.T) {
	// 选 320，歌曲连 128 都没有：报错且不起播，不播放错误内容。
	api := &chainAPI{waveAPI: newWaveAPI(1, 1), available: map[kugou.Quality]bool{}}
	m := qualityModel(t, api, "320")
	next, cmd := press(t, m, keyPress(tea.KeyEnter, ""))
	m = execCmd(t, next, cmd)

	if m.nowPlaying != "" {
		t.Fatalf("全不可用不应起播：%q", m.nowPlaying)
	}
	for _, want := range []string{"该曲不支持 320K", "设置页可改音质", "n 手动下一首"} {
		if !strings.Contains(m.status, want) {
			t.Errorf("错误提示缺少 %q：%q", want, m.status)
		}
	}
	if len(api.requested) != 2 || api.requested[0] != kugou.Quality320 || api.requested[1] != kugou.Quality128 {
		t.Errorf("取链序列 = %v，want [320 128]", api.requested)
	}
}
