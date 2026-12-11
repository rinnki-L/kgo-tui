package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"github.com/rinnki-L/kgo-tui/internal/config"
	"github.com/rinnki-L/kgo-tui/internal/kugou"
)

// smsLoginAPI 是短信登录的最小能力集合，供装配测试断言 API 暴露的能力。
// TUI 使用结构相同的 tui.SMSLoginAPI 窄接口，不依赖整个 MusicAPI。
type smsLoginAPI interface {
	SMSCode(ctx context.Context, phone string) error
	LoginSMS(ctx context.Context, phone, code string) (kugou.LoginState, error)
}

var _ smsLoginAPI = (*accountAPI)(nil)

// accountAPI 把 Account 的登录/资料能力与 Client 的内容端点合成一个 MusicAPI。
// 扫码/短信登录必须走 Account：它会写入 0600 会话文件；Client 的同名方法只更新内存。
//
// 切换账号时数据层会整体替换 Account 与 Client，因此 acct/client 用读写锁保护，
// 每个请求先取一次快照，避免切换过程中读到半新半旧的组合。
type accountAPI struct {
	mu     sync.RWMutex
	acct   *kugou.Account
	client *kugou.Client
	store  *config.AccountStore
	dir    string // 多账号会话目录；空表示只支持单账号会话文件
}

var _ kugou.MusicAPI = (*accountAPI)(nil)

func newAccountAPI(acct *kugou.Account, store *config.AccountStore, dir string) *accountAPI {
	return &accountAPI{acct: acct, client: acct.Client(), store: store, dir: dir}
}

func (a *accountAPI) pair() (*kugou.Account, *kugou.Client) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.acct, a.client
}

func (a *accountAPI) account() *kugou.Account {
	acct, _ := a.pair()
	return acct
}

func (a *accountAPI) backendClient() *kugou.Client {
	_, client := a.pair()
	return client
}

func (a *accountAPI) setPair(acct *kugou.Account, client *kugou.Client) {
	a.mu.Lock()
	a.acct = acct
	a.client = client
	a.mu.Unlock()
}

// persistAccount 把 Account 当前会话登记到多账号存储；没有 store 时不动。
// 登录成功后调用，保证账号列表能看到新账号；失败不回滚登录。
func (a *accountAPI) persistAccount() {
	if a.store == nil {
		return
	}
	acct := a.account()
	if acct == nil {
		return
	}
	sess, ok := acct.Session()
	if !ok {
		return
	}
	_ = a.store.Save(sess)
	// 扫码/短信可能登录到与当前 Account 不同的账号；把数据层重绑到该账号
	// 自己的会话文件，避免后续刷新把新 token 写进上一个账号的文件。
	if a.dir == "" {
		return
	}
	cfg := acct.Client().Config()
	cfg.Token = ""
	cfg.UserID = ""
	target := filepath.Join(a.dir, "session-"+sess.UserID+".json")
	fresh, err := kugou.NewAccount(cfg, target)
	if err != nil {
		return
	}
	if got, ok := fresh.Session(); ok && got.UserID == sess.UserID {
		a.setPair(fresh, fresh.Client())
	}
}

func (a *accountAPI) Search(ctx context.Context, keyword string, page int) ([]kugou.Song, bool, error) {
	return a.backendClient().Search(ctx, keyword, page)
}

func (a *accountAPI) SearchPlaylists(ctx context.Context, keyword string, page int) ([]kugou.Playlist, bool, error) {
	return a.backendClient().SearchPlaylists(ctx, keyword, page)
}

func (a *accountAPI) SongURL(ctx context.Context, song kugou.Song, q kugou.Quality) (kugou.AudioSource, error) {
	return a.backendClient().SongURL(ctx, song, q)
}

func (a *accountAPI) Lyric(ctx context.Context, ref kugou.LyricRef) ([]kugou.LyricLine, error) {
	return a.backendClient().Lyric(ctx, ref)
}

func (a *accountAPI) DailySongs(ctx context.Context) ([]kugou.Song, error) {
	return a.backendClient().DailySongs(ctx)
}

func (a *accountAPI) Playlists(ctx context.Context) ([]kugou.Playlist, error) {
	return a.backendClient().Playlists(ctx)
}

func (a *accountAPI) PlaylistSongs(ctx context.Context, playlist kugou.Playlist, page int) ([]kugou.Song, bool, error) {
	return a.backendClient().PlaylistSongs(ctx, playlist, page)
}

func (a *accountAPI) AddSongs(ctx context.Context, playlistID string, songs []kugou.Song) error {
	return a.backendClient().AddSongs(ctx, playlistID, songs)
}

func (a *accountAPI) RemoveSongs(ctx context.Context, playlistID string, songs []kugou.Song) error {
	return a.backendClient().RemoveSongs(ctx, playlistID, songs)
}

func (a *accountAPI) Favorite(ctx context.Context, song kugou.Song, liked bool) error {
	return a.backendClient().Favorite(ctx, song, liked)
}

// Profile 走 Account：token 失效时会自动 refresh 一次并落盘。
func (a *accountAPI) Profile(ctx context.Context) (kugou.User, error) {
	return a.account().Profile(ctx)
}

// LoginQR/LoginQRPoll 走 Account：扫码成功时原子写入会话文件，并登记到账号列表。
func (a *accountAPI) LoginQR(ctx context.Context) (kugou.QRChallenge, error) {
	return a.account().LoginQR(ctx)
}

func (a *accountAPI) LoginQRPoll(ctx context.Context, key string) (kugou.LoginState, error) {
	state, err := a.account().LoginQRPoll(ctx, key)
	if err == nil && state.Status == kugou.LoginOK {
		a.persistAccount()
	}
	return state, err
}

// SMSCode/LoginSMS 走 Account：登录成功后刷新资料并写入会话文件与账号列表。
func (a *accountAPI) SMSCode(ctx context.Context, phone string) error {
	return a.account().SMSCode(ctx, phone)
}

func (a *accountAPI) LoginSMS(ctx context.Context, phone, code string) (kugou.LoginState, error) {
	state, err := a.account().LoginSMS(ctx, phone, code)
	if err == nil && state.Status == kugou.LoginOK {
		a.persistAccount()
	}
	return state, err
}

func (a *accountAPI) PersonalFM(ctx context.Context, mode kugou.FMMode, cursor kugou.FMCursor) (kugou.FMResult, error) {
	return a.backendClient().PersonalFM(ctx, mode, cursor)
}

func (a *accountAPI) FMFeedback(ctx context.Context, song kugou.Song, action kugou.FMAction) error {
	return a.backendClient().FMFeedback(ctx, song, action)
}

func (a *accountAPI) ReportPlay(ctx context.Context, song kugou.Song, played bool) error {
	return a.backendClient().ReportPlay(ctx, song, played)
}

// ---- 探索发现 / 榜单 / 歌手 / 专辑 ----
//
// TUI 对这些内容端点使用窄接口按需断言（exploreDataAPI 等），而不是塞进
// kugou.MusicAPI。accountAPI 是运行期唯一的真实数据层，必须把这些方法一并
// 转发到 *kugou.Client；否则类型断言失败，页面会显示“当前数据源未接入”。
// 错误一律原样透传（未登录时为 kugou.ErrNotLoggedIn），不伪造数据。

func (a *accountAPI) DiscoveryCards(ctx context.Context) ([]kugou.DiscoveryCard, error) {
	return a.backendClient().DiscoveryCards(ctx)
}

func (a *accountAPI) PlaylistTags(ctx context.Context) ([]kugou.PlaylistTag, error) {
	return a.backendClient().PlaylistTags(ctx)
}

func (a *accountAPI) CategoryPlaylists(ctx context.Context, categoryID, page int) ([]kugou.Playlist, bool, error) {
	return a.backendClient().CategoryPlaylists(ctx, categoryID, page)
}

func (a *accountAPI) Charts(ctx context.Context) ([]kugou.Chart, error) {
	return a.backendClient().Charts(ctx)
}

func (a *accountAPI) ChartDetail(ctx context.Context, rankID string) (kugou.Chart, error) {
	return a.backendClient().ChartDetail(ctx, rankID)
}

func (a *accountAPI) ChartSongs(ctx context.Context, chart kugou.Chart, page int) ([]kugou.Song, bool, error) {
	return a.backendClient().ChartSongs(ctx, chart, page)
}

func (a *accountAPI) ArtistDetail(ctx context.Context, artistID string) (kugou.Artist, error) {
	return a.backendClient().ArtistDetail(ctx, artistID)
}

func (a *accountAPI) ArtistSongs(ctx context.Context, artistID string, page int, sort kugou.ArtistSort) ([]kugou.Song, bool, error) {
	return a.backendClient().ArtistSongs(ctx, artistID, page, sort)
}

func (a *accountAPI) ArtistAlbums(ctx context.Context, artistID string, page int, sort kugou.ArtistSort) ([]kugou.Album, bool, error) {
	return a.backendClient().ArtistAlbums(ctx, artistID, page, sort)
}

func (a *accountAPI) AlbumDetail(ctx context.Context, albumID string) (kugou.Album, error) {
	return a.backendClient().AlbumDetail(ctx, albumID)
}

func (a *accountAPI) AlbumSongs(ctx context.Context, albumID string, page int) ([]kugou.Song, bool, error) {
	return a.backendClient().AlbumSongs(ctx, albumID, page)
}

// ---- 搜索增强（phase 2）----
// 与 internal/tui/search_ext.go 的窄接口一一对应；缺席时界面会隐藏相应入口。

func (a *accountAPI) SearchAlbums(ctx context.Context, keyword string, page int, sort kugou.AlbumSearchSort) ([]kugou.AlbumHit, bool, error) {
	return a.backendClient().SearchAlbums(ctx, keyword, page, sort)
}

func (a *accountAPI) SearchArtists(ctx context.Context, keyword string, page int) ([]kugou.ArtistHit, bool, error) {
	return a.backendClient().SearchArtists(ctx, keyword, page)
}

func (a *accountAPI) SearchSuggest(ctx context.Context, keyword string, limit int) ([]string, error) {
	return a.backendClient().SearchSuggest(ctx, keyword, limit)
}

func (a *accountAPI) HotSearches(ctx context.Context) ([]kugou.HotSearchGroup, error) {
	return a.backendClient().HotSearches(ctx)
}

func (a *accountAPI) ComplexSearch(ctx context.Context, keyword string, page int) (kugou.ComplexSearchResult, error) {
	return a.backendClient().ComplexSearch(ctx, keyword, page)
}

// SearchWithTotal 是 kugou.Client 额外导出的带总数搜索；TUI 用窄接口可选调用。
func (a *accountAPI) SearchWithTotal(ctx context.Context, keyword string, page int) ([]kugou.Song, int, bool, error) {
	return a.backendClient().SearchWithTotal(ctx, keyword, page)
}

// ---- 歌单详情 / 排序 / 管理 ----
// 对应 internal/tui 的 playlistDetailsAPI / playlistSorter / playlist* 窄接口。

func (a *accountAPI) PlaylistDetails(ctx context.Context, ids []string) ([]kugou.Playlist, error) {
	return a.backendClient().PlaylistDetails(ctx, ids)
}

func (a *accountAPI) PlaylistSortState(ctx context.Context, playlist kugou.Playlist) (kugou.PlaylistSortState, error) {
	return a.backendClient().PlaylistSortState(ctx, playlist)
}

func (a *accountAPI) SortPlaylistSongs(ctx context.Context, playlist kugou.Playlist, listVer int64, order []kugou.SongOrder) (kugou.PlaylistSortResult, error) {
	return a.backendClient().SortPlaylistSongs(ctx, playlist, listVer, order)
}

func (a *accountAPI) CreatePlaylist(ctx context.Context, name string) (kugou.Playlist, error) {
	return a.backendClient().CreatePlaylist(ctx, name)
}

func (a *accountAPI) DeletePlaylist(ctx context.Context, playlist kugou.Playlist) error {
	return a.backendClient().DeletePlaylist(ctx, playlist)
}

func (a *accountAPI) CollectPlaylist(ctx context.Context, target kugou.PlaylistTarget) error {
	return a.backendClient().CollectPlaylist(ctx, target)
}

func (a *accountAPI) UncollectPlaylist(ctx context.Context, playlist kugou.Playlist) error {
	return a.backendClient().UncollectPlaylist(ctx, playlist)
}

func (a *accountAPI) RenamePlaylist(ctx context.Context, playlist kugou.Playlist, name string, totalVer int64) error {
	return a.backendClient().RenamePlaylist(ctx, playlist, name, totalVer)
}

// ---- 会员 / 退出登录 ----

// UnionVIP 读会员详情，走 Client（未登录时返回 kugou.ErrNotLoggedIn）。
func (a *accountAPI) UnionVIP(ctx context.Context) (kugou.VIPStatus, error) {
	return a.backendClient().UnionVIP(ctx)
}

// Logout 走 Account：取消在途请求、清空内存会话并删除会话文件。
func (a *accountAPI) Logout() error {
	acct := a.account()
	if acct == nil {
		return errors.New("退出登录：账号上下文未接入")
	}
	return acct.Logout()
}

// accountSwitcher 实现 tui.AccountSwitcher：先用目标账号自己的会话文件
// 重建 Account/Client，成功后再让 AccountStore 切换激活指针，避免加载失败
// 时磁盘上的激活账号已经指向目标；写入失败由 AccountStore 内部回滚。
// 任一步失败都不改动当前数据层，调用方保留原账号。
type accountSwitcher struct {
	api   *accountAPI
	store *config.AccountStore
	dir   string
	cfg   kugou.Config
}

func newAccountSwitcher(api *accountAPI, store *config.AccountStore, dir string, cfg kugou.Config) *accountSwitcher {
	// 基线配置只保留客户端参数；token/userid 必须由目标会话文件提供。
	cfg.Token = ""
	cfg.UserID = ""
	return &accountSwitcher{api: api, store: store, dir: dir, cfg: cfg}
}

func (s *accountSwitcher) Switch(userID string) error {
	if s == nil || s.api == nil || s.store == nil {
		return errors.New("切换账号：账号存储或数据层未接入")
	}
	userID = strings.TrimSpace(userID)
	// 先加载目标账号，再写激活指针：NewAccount/会话校验失败时磁盘状态不变。
	sessionPath := filepath.Join(s.dir, "session-"+userID+".json")
	acct, err := kugou.NewAccount(s.cfg, sessionPath)
	if err != nil {
		return fmt.Errorf("加载账号会话: %w", err)
	}
	if _, ok := acct.Session(); !ok {
		return fmt.Errorf("账号 %s 的会话无法加载", userID)
	}
	if err := s.store.Switch(userID); err != nil {
		return err
	}
	s.api.setPair(acct, acct.Client())
	return nil
}
