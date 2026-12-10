package tui

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
)

// waveAPI 是波 3 测试用的可编排假数据层：歌单分页、写操作失败、
// 扫码状态序列与退出登录都可在测试里设定，不访问网络。
type waveAPI struct {
	mu sync.Mutex

	loggedIn  bool
	playlists []kugou.Playlist
	songs     map[string][]kugou.Song // key: playlist ID
	daily     []kugou.Song
	pageSize  int

	addErr, removeErr, favErr, urlErr, listErr, songsErr      error
	createErr, deleteErr, collectErr, uncollectErr, renameErr error

	qrStates  []kugou.LoginState
	qrPolls   int
	qrKeySeq  int
	qrCurrent string

	logoutCalls  int
	addCalls     []string // 目标歌单 ListID
	removeCalls  []string // 被删曲目 Hash
	createCalls  []string // 新建歌单名称
	deleteCalls  []string // 删除歌单名称
	collectCalls []string // 收藏目标名称
	renameCalls  []string // 重命名后名称
	urlQualities []kugou.Quality

	// 曲目排序：list_ver、失败注入与整表提交记录。
	sortVer        int64
	sortErr        error
	sortSubmitErr  error
	sortStateCalls int
	sortCalls      []playlistSortCall
}

var (
	_ kugou.MusicAPI      = (*waveAPI)(nil)
	_ playlistDetailsAPI  = (*waveAPI)(nil)
	_ logoutAPI           = (*waveAPI)(nil)
	_ playlistCreator     = (*waveAPI)(nil)
	_ playlistDeleter     = (*waveAPI)(nil)
	_ playlistCollector   = (*waveAPI)(nil)
	_ playlistUncollector = (*waveAPI)(nil)
	_ playlistRenamer     = (*waveAPI)(nil)
	_ playlistSorter      = (*waveAPI)(nil)
)

func newWaveAPI(nPlaylists, nSongs int) *waveAPI {
	api := &waveAPI{
		loggedIn: true,
		songs:    map[string][]kugou.Song{},
		pageSize: 2,
		sortVer:  100,
		qrStates: []kugou.LoginState{{Status: kugou.LoginWaiting}},
	}
	for i := 0; i < nPlaylists; i++ {
		id := fmt.Sprintf("g%d", i)
		pl := kugou.Playlist{
			ID: id, ListID: fmt.Sprintf("l%d", i),
			Name: fmt.Sprintf("测试歌单 %02d", i+1), Owner: "我",
			Count: nSongs, Own: true,
		}
		api.playlists = append(api.playlists, pl)
		for j := 0; j < nSongs; j++ {
			api.songs[id] = append(api.songs[id], kugou.Song{
				Hash:     fmt.Sprintf("%s-h%d", id, j),
				FileID:   fmt.Sprintf("%d%02d", i+1, j+1),
				Title:    fmt.Sprintf("曲目 %02d", j+1),
				Artists:  []string{"测试歌手"},
				Album:    "测试专辑",
				Duration: time.Duration(3+j) * time.Minute,
			})
		}
	}
	api.daily = api.songs["g0"]
	return api
}

func (a *waveAPI) setLogin(loggedIn bool) {
	a.mu.Lock()
	a.loggedIn = loggedIn
	a.mu.Unlock()
}

func (a *waveAPI) setQRStates(states ...kugou.LoginState) {
	a.mu.Lock()
	a.qrStates = states
	a.qrPolls = 0
	a.mu.Unlock()
}

func (a *waveAPI) addPlaylist(pl kugou.Playlist, songs []kugou.Song) {
	a.mu.Lock()
	a.playlists = append(a.playlists, pl)
	a.songs[pl.ID] = append([]kugou.Song(nil), songs...)
	a.mu.Unlock()
}

func (a *waveAPI) setListErr(err error) {
	a.mu.Lock()
	a.listErr = err
	a.mu.Unlock()
}

func (a *waveAPI) setAddErr(err error) {
	a.mu.Lock()
	a.addErr = err
	a.mu.Unlock()
}

func (a *waveAPI) setFavErr(err error) {
	a.mu.Lock()
	a.favErr = err
	a.mu.Unlock()
}

func (a *waveAPI) setSongsErr(err error) {
	a.mu.Lock()
	a.songsErr = err
	a.mu.Unlock()
}

func (a *waveAPI) setCreateErr(err error) {
	a.mu.Lock()
	a.createErr = err
	a.mu.Unlock()
}

func (a *waveAPI) setDeleteErr(err error) {
	a.mu.Lock()
	a.deleteErr = err
	a.mu.Unlock()
}

func (a *waveAPI) setCollectErr(err error) {
	a.mu.Lock()
	a.collectErr = err
	a.mu.Unlock()
}

func (a *waveAPI) setRenameErr(err error) {
	a.mu.Lock()
	a.renameErr = err
	a.mu.Unlock()
}

func (a *waveAPI) lastCreate() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.createCalls) == 0 {
		return ""
	}
	return a.createCalls[len(a.createCalls)-1]
}

func (a *waveAPI) lastRename() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.renameCalls) == 0 {
		return ""
	}
	return a.renameCalls[len(a.renameCalls)-1]
}

func (a *waveAPI) deleteCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.deleteCalls)
}

func (a *waveAPI) lastURLQuality() kugou.Quality {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.urlQualities) == 0 {
		return 0
	}
	return a.urlQualities[len(a.urlQualities)-1]
}

func (a *waveAPI) collectCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.collectCalls)
}

func (a *waveAPI) logoutCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.logoutCalls
}

func (a *waveAPI) lastAdd() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.addCalls) == 0 {
		return ""
	}
	return a.addCalls[len(a.addCalls)-1]
}

func (a *waveAPI) lastRemove() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.removeCalls) == 0 {
		return ""
	}
	return a.removeCalls[len(a.removeCalls)-1]
}

func (a *waveAPI) Search(ctx context.Context, keyword string, page int) ([]kugou.Song, bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]kugou.Song(nil), a.daily...), false, nil
}

func (a *waveAPI) SearchPlaylists(_ context.Context, _ string, page int) ([]kugou.Playlist, bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]kugou.Playlist(nil), a.playlists...), false, nil
}

func (a *waveAPI) SongURL(_ context.Context, song kugou.Song, q kugou.Quality) (kugou.AudioSource, error) {
	a.mu.Lock()
	err := a.urlErr
	a.urlQualities = append(a.urlQualities, q)
	a.mu.Unlock()
	if err != nil {
		return kugou.AudioSource{}, err
	}
	return kugou.AudioSource{
		URL: "https://example.invalid/" + song.Hash + ".mp3", Format: "mp3",
		ExpiresAt: time.Now().Add(10 * time.Minute), Size: 1 << 20,
	}, nil
}

func (a *waveAPI) Lyric(context.Context, kugou.LyricRef) ([]kugou.LyricLine, error) {
	return nil, nil
}

func (a *waveAPI) DailySongs(context.Context) ([]kugou.Song, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.loggedIn {
		return nil, kugou.ErrNotLoggedIn
	}
	return append([]kugou.Song(nil), a.daily...), nil
}

func (a *waveAPI) Playlists(context.Context) ([]kugou.Playlist, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.loggedIn {
		return nil, kugou.ErrNotLoggedIn
	}
	if a.listErr != nil {
		return nil, a.listErr
	}
	return append([]kugou.Playlist(nil), a.playlists...), nil
}

func (a *waveAPI) PlaylistSongs(_ context.Context, pl kugou.Playlist, page int) ([]kugou.Song, bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.loggedIn {
		return nil, false, kugou.ErrNotLoggedIn
	}
	if a.songsErr != nil {
		return nil, false, a.songsErr
	}
	songs := a.songs[pl.ID]
	if page < 1 {
		page = 1
	}
	start := (page - 1) * a.pageSize
	if start >= len(songs) {
		return nil, false, nil
	}
	end := start + a.pageSize
	if end > len(songs) {
		end = len(songs)
	}
	return append([]kugou.Song(nil), songs[start:end]...), end < len(songs), nil
}

func (a *waveAPI) PlaylistDetails(_ context.Context, ids []string) ([]kugou.Playlist, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]kugou.Playlist, 0, len(ids))
	for _, id := range ids {
		for _, pl := range a.playlists {
			if pl.ID == id {
				out = append(out, pl)
			}
		}
	}
	return out, nil
}

func (a *waveAPI) AddSongs(_ context.Context, playlistID string, songs []kugou.Song) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.loggedIn {
		return kugou.ErrNotLoggedIn
	}
	if a.addErr != nil {
		return a.addErr
	}
	a.addCalls = append(a.addCalls, playlistID)
	for i := range a.playlists {
		if a.playlists[i].ListID == playlistID {
			a.playlists[i].Count += len(songs)
		}
	}
	return nil
}

func (a *waveAPI) RemoveSongs(_ context.Context, playlistID string, songs []kugou.Song) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.loggedIn {
		return kugou.ErrNotLoggedIn
	}
	if a.removeErr != nil {
		return a.removeErr
	}
	if len(songs) > 0 {
		a.removeCalls = append(a.removeCalls, songs[0].Hash)
	}
	return nil
}

func (a *waveAPI) Favorite(_ context.Context, _ kugou.Song, _ bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.favErr
}

func (a *waveAPI) Profile(context.Context) (kugou.User, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.loggedIn {
		return kugou.User{}, kugou.ErrNotLoggedIn
	}
	return kugou.User{Nickname: "测试用户", UserID: "90001", VIPType: "概念版 VIP"}, nil
}

func (a *waveAPI) LoginQR(context.Context) (kugou.QRChallenge, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.qrKeySeq++
	a.qrCurrent = fmt.Sprintf("fake-qr-key-%06d", a.qrKeySeq)
	return kugou.QRChallenge{
		Key:       a.qrCurrent,
		URL:       "https://kugou.example/login?qrcode=" + a.qrCurrent,
		ExpiresAt: time.Now().Add(2 * time.Minute),
	}, nil
}

func (a *waveAPI) LoginQRPoll(_ context.Context, key string) (kugou.LoginState, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.qrPolls++
	if len(a.qrStates) == 0 {
		return kugou.LoginState{Status: kugou.LoginWaiting}, nil
	}
	idx := a.qrPolls - 1
	if idx >= len(a.qrStates) {
		idx = len(a.qrStates) - 1
	}
	state := a.qrStates[idx]
	if state.Status == kugou.LoginOK {
		a.loggedIn = true
	}
	return state, nil
}

func (a *waveAPI) Logout() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.logoutCalls++
	a.loggedIn = false
	return nil
}

// phase 2：波 3 的假数据层只需要满足接口，FM 行为由 phase 2 测试自行编排。
func (a *waveAPI) PersonalFM(_ context.Context, _ kugou.FMMode, _ kugou.FMCursor) (kugou.FMResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.loggedIn {
		return kugou.FMResult{}, kugou.ErrNotLoggedIn
	}
	return kugou.FMResult{Songs: a.daily, HasMore: len(a.daily) > 0}, nil
}

func (a *waveAPI) FMFeedback(_ context.Context, _ kugou.Song, _ kugou.FMAction) error {
	if !a.loggedIn {
		return kugou.ErrNotLoggedIn
	}
	return nil
}

func (a *waveAPI) ReportPlay(_ context.Context, _ kugou.Song, _ bool) error {
	if !a.loggedIn {
		return kugou.ErrNotLoggedIn
	}
	return nil
}

// SMSCode/LoginSMS 只是让 waveAPI 继续满足 MusicAPI；短信登录不在本文件的
// 用例范围内，真实流程由 internal/kugou 的客户端测试覆盖。
func (a *waveAPI) SMSCode(_ context.Context, _ string) error { return nil }

func (a *waveAPI) LoginSMS(_ context.Context, _, _ string) (kugou.LoginState, error) {
	return kugou.LoginState{}, nil
}

// ---- phase 2 歌单管理写操作：供 UI 测试编排，不访问网络 ----

func (a *waveAPI) CreatePlaylist(_ context.Context, name string) (kugou.Playlist, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.loggedIn {
		return kugou.Playlist{}, kugou.ErrNotLoggedIn
	}
	if a.createErr != nil {
		return kugou.Playlist{}, a.createErr
	}
	a.createCalls = append(a.createCalls, name)
	id := fmt.Sprintf("g%d", len(a.playlists))
	pl := kugou.Playlist{ID: id, ListID: "l" + id, Name: name, Owner: "我", Own: true}
	a.playlists = append(a.playlists, pl)
	a.songs[id] = nil
	return pl, nil
}

func (a *waveAPI) DeletePlaylist(_ context.Context, pl kugou.Playlist) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.loggedIn {
		return kugou.ErrNotLoggedIn
	}
	if a.deleteErr != nil {
		return a.deleteErr
	}
	a.deleteCalls = append(a.deleteCalls, pl.Name)
	for i := range a.playlists {
		if a.playlists[i].ID == pl.ID || (pl.ListID != "" && a.playlists[i].ListID == pl.ListID) {
			a.playlists = append(a.playlists[:i], a.playlists[i+1:]...)
			break
		}
	}
	return nil
}

func (a *waveAPI) CollectPlaylist(_ context.Context, target kugou.PlaylistTarget) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.loggedIn {
		return kugou.ErrNotLoggedIn
	}
	if a.collectErr != nil {
		return a.collectErr
	}
	a.collectCalls = append(a.collectCalls, target.Name)
	id := fmt.Sprintf("collected-%d", len(a.collectCalls))
	// 模拟“收藏后我的歌单出现新条目”：同名源行被收藏行取代。
	for i := range a.playlists {
		if a.playlists[i].Name == target.Name && !a.playlists[i].Own {
			a.playlists = append(a.playlists[:i], a.playlists[i+1:]...)
			break
		}
	}
	a.playlists = append(a.playlists, kugou.Playlist{
		ID: id, ListID: "lc" + id, Name: target.Name, Owner: "他人",
		Own: false, CreatorGID: target.GlobalID,
	})
	return nil
}

func (a *waveAPI) UncollectPlaylist(_ context.Context, pl kugou.Playlist) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.loggedIn {
		return kugou.ErrNotLoggedIn
	}
	if a.uncollectErr != nil {
		return a.uncollectErr
	}
	for i := range a.playlists {
		if a.playlists[i].ID == pl.ID || (pl.ListID != "" && a.playlists[i].ListID == pl.ListID) {
			a.playlists = append(a.playlists[:i], a.playlists[i+1:]...)
			break
		}
	}
	return nil
}

func (a *waveAPI) RenamePlaylist(_ context.Context, pl kugou.Playlist, name string, _ int64) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.loggedIn {
		return kugou.ErrNotLoggedIn
	}
	if a.renameErr != nil {
		return a.renameErr
	}
	a.renameCalls = append(a.renameCalls, name)
	for i := range a.playlists {
		if a.playlists[i].ID == pl.ID || (pl.ListID != "" && a.playlists[i].ListID == pl.ListID) {
			a.playlists[i].Name = name
			break
		}
	}
	return nil
}
