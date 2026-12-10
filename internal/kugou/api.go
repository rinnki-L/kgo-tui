package kugou

import "context"

// MusicAPI 是 TUI 唯一的数据入口，方法只覆盖当前里程碑实际用到的范围。
// phase 2（FM、探索、歌手/专辑/榜单等）在进入该里程碑时再加入方法。
type MusicAPI interface {
	Search(ctx context.Context, keyword string, page int) (songs []Song, hasMore bool, err error)
	SearchPlaylists(ctx context.Context, keyword string, page int) (items []Playlist, hasMore bool, err error)
	SongURL(ctx context.Context, song Song, q Quality) (AudioSource, error)
	Lyric(ctx context.Context, ref LyricRef) ([]LyricLine, error)
	DailySongs(ctx context.Context) ([]Song, error)
	Playlists(ctx context.Context) ([]Playlist, error)
	PlaylistSongs(ctx context.Context, playlist Playlist, page int) (songs []Song, hasMore bool, err error)
	AddSongs(ctx context.Context, playlistID string, songs []Song) error
	RemoveSongs(ctx context.Context, playlistID string, songs []Song) error
	Favorite(ctx context.Context, song Song, liked bool) error
	Profile(ctx context.Context) (User, error)
	LoginQR(ctx context.Context) (QRChallenge, error)                // 取二维码 key/URL
	LoginQRPoll(ctx context.Context, key string) (LoginState, error) // 轮询状态

	// 短信登录（phase 2）。倒计时由调用方维护；频控/验证码错误用 kugou.Err* 分类。
	SMSCode(ctx context.Context, phone string) error
	LoginSMS(ctx context.Context, phone, code string) (LoginState, error)

	// 私人 FM 与播放历史（phase 2）。
	// PersonalFM 取推荐；反馈与历史上报是写操作，不重试且需要登录。
	PersonalFM(ctx context.Context, mode FMMode, cursor FMCursor) (FMResult, error)
	FMFeedback(ctx context.Context, song Song, action FMAction) error
	ReportPlay(ctx context.Context, song Song, played bool) error
}
