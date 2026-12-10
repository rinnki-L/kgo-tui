// Package fake 提供内存版 MusicAPI 实现，供 TUI 骨架与测试使用。
// 它不访问网络，也不做任何签名，行为确定、可重复。
package fake

import (
	"context"
	"fmt"
	"time"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
)

// API 是 MusicAPI 的假实现。
type API struct {
	// LoggedIn 控制 Profile/SongURL/DailySongs 是否返回未登录。
	LoggedIn bool
	// Songs 是 Search/PlaylistSongs 返回的固定曲目。
	Songs []kugou.Song
	// PlaylistsData 是 Playlists 返回的固定歌单。
	PlaylistsData []kugou.Playlist

	// 短信登录：记录最近一次发送与登录参数，便于界面测试断言。
	SMSCodeErr   error
	SMSLoginErr  error
	SMSPhone     string
	SMSCodeValue string
}

var _ kugou.MusicAPI = (*API)(nil)

// New 构造一个已登录、带少量固定数据的假实现。
func New() *API {
	return &API{
		LoggedIn: true,
		Songs: []kugou.Song{
			{
				Hash: "fake-hash-1", Title: "示例歌曲一", Artists: []string{"示例歌手"},
				Album: "示例专辑", AlbumID: "1", AudioID: "a1", MixID: "m1",
				Duration: 3*time.Minute + 45*time.Second, MaxQuality: kugou.Quality320,
			},
			{
				Hash: "fake-hash-2", Title: "示例歌曲二", Artists: []string{"示例歌手", "合作歌手"},
				Album: "示例专辑", AlbumID: "1", AudioID: "a2", MixID: "m2",
				Duration: 4*time.Minute + 12*time.Second, MaxQuality: kugou.QualityFLAC,
			},
		},
		PlaylistsData: []kugou.Playlist{
			{ID: "g1", ListID: "l1", Name: "示例歌单", Owner: "我", Count: 2, Own: true},
		},
	}
}

func (a *API) Search(_ context.Context, _ string, page int) ([]kugou.Song, bool, error) {
	if page > 1 {
		return nil, false, nil
	}
	return a.Songs, false, nil
}

func (a *API) SearchPlaylists(_ context.Context, _ string, page int) ([]kugou.Playlist, bool, error) {
	if page > 1 {
		return nil, false, nil
	}
	return a.PlaylistsData, false, nil
}

func (a *API) SongURL(_ context.Context, song kugou.Song, q kugou.Quality) (kugou.AudioSource, error) {
	if !a.LoggedIn {
		return kugou.AudioSource{}, kugou.ErrNotLoggedIn
	}
	if song.Hash == "" {
		return kugou.AudioSource{}, fmt.Errorf("fake: 空 hash: %w", kugou.ErrNoCopyright)
	}
	return kugou.AudioSource{
		URL:       "https://example.invalid/" + song.Hash + ".mp3",
		Format:    "mp3",
		ExpiresAt: time.Now().Add(10 * time.Minute),
		Size:      1 << 20,
	}, nil
}

func (a *API) Lyric(_ context.Context, ref kugou.LyricRef) ([]kugou.LyricLine, error) {
	if ref.Hash == "" {
		return nil, nil
	}
	return []kugou.LyricLine{
		{Start: 0, End: 5 * time.Second, Text: "示例歌词第一行"},
		{Start: 5 * time.Second, End: 10 * time.Second, Text: "示例歌词第二行"},
	}, nil
}

func (a *API) DailySongs(_ context.Context) ([]kugou.Song, error) {
	if !a.LoggedIn {
		return nil, kugou.ErrNotLoggedIn
	}
	return a.Songs, nil
}

func (a *API) Playlists(_ context.Context) ([]kugou.Playlist, error) {
	if !a.LoggedIn {
		return nil, kugou.ErrNotLoggedIn
	}
	return a.PlaylistsData, nil
}

func (a *API) PlaylistSongs(_ context.Context, _ kugou.Playlist, page int) ([]kugou.Song, bool, error) {
	if !a.LoggedIn {
		return nil, false, kugou.ErrNotLoggedIn
	}
	if page > 1 {
		return nil, false, nil
	}
	return a.Songs, false, nil
}

func (a *API) AddSongs(_ context.Context, _ string, _ []kugou.Song) error {
	if !a.LoggedIn {
		return kugou.ErrNotLoggedIn
	}
	return nil
}

func (a *API) RemoveSongs(_ context.Context, _ string, _ []kugou.Song) error {
	if !a.LoggedIn {
		return kugou.ErrNotLoggedIn
	}
	return nil
}

func (a *API) Favorite(_ context.Context, _ kugou.Song, _ bool) error {
	if !a.LoggedIn {
		return kugou.ErrNotLoggedIn
	}
	return nil
}

func (a *API) Profile(_ context.Context) (kugou.User, error) {
	if !a.LoggedIn {
		return kugou.User{}, kugou.ErrNotLoggedIn
	}
	return kugou.User{Nickname: "示例用户", UserID: "10001", VIPType: "概念版"}, nil
}

func (a *API) LoginQR(_ context.Context) (kugou.QRChallenge, error) {
	return kugou.QRChallenge{
		Key:       "fake-qr-key",
		URL:       "https://example.invalid/qr",
		ExpiresAt: time.Now().Add(2 * time.Minute),
	}, nil
}

func (a *API) LoginQRPoll(_ context.Context, _ string) (kugou.LoginState, error) {
	if a.LoggedIn {
		return kugou.LoginState{Status: kugou.LoginOK, Nickname: "示例用户", UserID: "10001"}, nil
	}
	return kugou.LoginState{Status: kugou.LoginWaiting}, nil
}

func (a *API) SMSCode(_ context.Context, phone string) error {
	if a.SMSCodeErr != nil {
		return a.SMSCodeErr
	}
	if _, err := kugou.NormalizePhone(phone); err != nil {
		return err
	}
	a.SMSPhone = phone
	return nil
}

func (a *API) LoginSMS(_ context.Context, phone, code string) (kugou.LoginState, error) {
	if a.SMSLoginErr != nil {
		return kugou.LoginState{}, a.SMSLoginErr
	}
	if _, err := kugou.NormalizePhone(phone); err != nil {
		return kugou.LoginState{}, err
	}
	if code == "" {
		return kugou.LoginState{}, kugou.ErrSMSCodeInvalid
	}
	a.SMSPhone = phone
	a.SMSCodeValue = code
	a.LoggedIn = true
	return kugou.LoginState{Status: kugou.LoginOK, Nickname: "示例用户", UserID: "10001"}, nil
}

func (a *API) PersonalFM(_ context.Context, _ kugou.FMMode, _ kugou.FMCursor) (kugou.FMResult, error) {
	if !a.LoggedIn {
		return kugou.FMResult{}, kugou.ErrNotLoggedIn
	}
	return kugou.FMResult{
		Songs:     a.Songs,
		HasMore:   len(a.Songs) > 0,
		MarkList:  "fake-mark-list",
		CurMark:   "fake-cur-mark",
		SyncPoint: 1,
	}, nil
}

func (a *API) FMFeedback(_ context.Context, _ kugou.Song, _ kugou.FMAction) error {
	if !a.LoggedIn {
		return kugou.ErrNotLoggedIn
	}
	return nil
}

func (a *API) ReportPlay(_ context.Context, _ kugou.Song, _ bool) error {
	if !a.LoggedIn {
		return kugou.ErrNotLoggedIn
	}
	return nil
}
