package main

import (
	"context"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
)

// accountAPI 把 Account 的登录/资料能力与 Client 的内容端点合成一个 MusicAPI。
// 扫码登录必须走 Account：它会写入 0600 会话文件；Client 的同名方法只更新内存。
type accountAPI struct {
	acct   *kugou.Account
	client *kugou.Client
}

var _ kugou.MusicAPI = (*accountAPI)(nil)

// smsLoginAPI 是短信登录的最小能力集合。MusicAPI 已包含这两个方法，
// 这里再声明一份窄接口，供后续账号页按需断言，不必依赖整个 MusicAPI。
type smsLoginAPI interface {
	SMSCode(ctx context.Context, phone string) error
	LoginSMS(ctx context.Context, phone, code string) (kugou.LoginState, error)
}

var _ smsLoginAPI = (*accountAPI)(nil)

func (a *accountAPI) Search(ctx context.Context, keyword string, page int) ([]kugou.Song, bool, error) {
	return a.client.Search(ctx, keyword, page)
}

func (a *accountAPI) SearchPlaylists(ctx context.Context, keyword string, page int) ([]kugou.Playlist, bool, error) {
	return a.client.SearchPlaylists(ctx, keyword, page)
}

func (a *accountAPI) SongURL(ctx context.Context, song kugou.Song, q kugou.Quality) (kugou.AudioSource, error) {
	return a.client.SongURL(ctx, song, q)
}

func (a *accountAPI) Lyric(ctx context.Context, ref kugou.LyricRef) ([]kugou.LyricLine, error) {
	return a.client.Lyric(ctx, ref)
}

func (a *accountAPI) DailySongs(ctx context.Context) ([]kugou.Song, error) {
	return a.client.DailySongs(ctx)
}

func (a *accountAPI) Playlists(ctx context.Context) ([]kugou.Playlist, error) {
	return a.client.Playlists(ctx)
}

func (a *accountAPI) PlaylistSongs(ctx context.Context, playlist kugou.Playlist, page int) ([]kugou.Song, bool, error) {
	return a.client.PlaylistSongs(ctx, playlist, page)
}

func (a *accountAPI) AddSongs(ctx context.Context, playlistID string, songs []kugou.Song) error {
	return a.client.AddSongs(ctx, playlistID, songs)
}

func (a *accountAPI) RemoveSongs(ctx context.Context, playlistID string, songs []kugou.Song) error {
	return a.client.RemoveSongs(ctx, playlistID, songs)
}

func (a *accountAPI) Favorite(ctx context.Context, song kugou.Song, liked bool) error {
	return a.client.Favorite(ctx, song, liked)
}

// Profile 走 Account：token 失效时会自动 refresh 一次并落盘。
func (a *accountAPI) Profile(ctx context.Context) (kugou.User, error) {
	return a.acct.Profile(ctx)
}

// LoginQR/LoginQRPoll 走 Account：扫码成功时原子写入会话文件。
func (a *accountAPI) LoginQR(ctx context.Context) (kugou.QRChallenge, error) {
	return a.acct.LoginQR(ctx)
}

func (a *accountAPI) LoginQRPoll(ctx context.Context, key string) (kugou.LoginState, error) {
	return a.acct.LoginQRPoll(ctx, key)
}

// SMSCode/LoginSMS 走 Account：登录成功后刷新资料并写入会话文件。
func (a *accountAPI) SMSCode(ctx context.Context, phone string) error {
	return a.acct.SMSCode(ctx, phone)
}

func (a *accountAPI) LoginSMS(ctx context.Context, phone, code string) (kugou.LoginState, error) {
	return a.acct.LoginSMS(ctx, phone, code)
}

func (a *accountAPI) PersonalFM(ctx context.Context, mode kugou.FMMode, cursor kugou.FMCursor) (kugou.FMResult, error) {
	return a.client.PersonalFM(ctx, mode, cursor)
}

func (a *accountAPI) FMFeedback(ctx context.Context, song kugou.Song, action kugou.FMAction) error {
	return a.client.FMFeedback(ctx, song, action)
}

func (a *accountAPI) ReportPlay(ctx context.Context, song kugou.Song, played bool) error {
	return a.client.ReportPlay(ctx, song, played)
}
