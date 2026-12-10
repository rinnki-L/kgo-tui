// Package kugou 定义酷狗概念版（platform=lite）的领域模型与数据入口。
package kugou

import "time"

// Quality 是音质档位，从低到高排列。
type Quality int

const (
	Quality128   Quality = iota // 128k
	Quality320                  // 320k
	QualityFLAC                 // FLAC
	QualityHiRes                // HiRes，phase 2 / 取值待验证
)

// Song 是列表与播放使用的一首歌。
type Song struct {
	Hash       string
	Title      string
	Artists    []string
	Album      string
	AlbumID    string // album_id
	AudioID    string // album_audio_id，取链/歌词用
	MixID      string // mixsongid
	FileID     string // fileid，歌单删歌用；列表未返回时为空
	Duration   time.Duration
	CoverURL   string
	Liked      bool
	MaxQuality Quality // 可用最高音质，未知为零值
}

// Playlist 是自建或收藏的在线歌单。
type Playlist struct {
	ID       string // global_collection_id，详情/歌曲列表使用
	ListID   string // 自建歌单 listid，加删歌使用；可为空
	Name     string
	CoverURL string
	Owner    string
	Count    int
	Own      bool
	// CreatorGID 是收藏歌单原始作者的 global_collection_id（list_create_gid）。
	// 收藏歌单的歌曲只能通过公开接口按这个 id 读取，用自己的 listid 会返回空列表。
	CreatorGID string
}

// LyricRef 定位一首歌的歌词。
type LyricRef struct {
	Hash         string
	AlbumAudioID string
	Duration     time.Duration
}

// User 是当前登录用户。
type User struct {
	Nickname  string
	AvatarURL string
	UserID    string
	VIPType   string
}

// LyricLine 是一行歌词，可能带翻译、罗马音和 KRC 逐字时间轴。
type LyricLine struct {
	Start, End  time.Duration
	Text        string
	Translation string      // 可空
	Roman       string      // 可空
	Words       []LyricWord // KRC 逐字；LRC 为空
}

// LyricWord 是 KRC 逐字时间轴的一项。
type LyricWord struct {
	Start, Dur time.Duration
	Text       string
}

// AudioSource 是一次取链得到的可播放地址。
type AudioSource struct {
	URL       string
	Format    string
	ExpiresAt time.Time
	Size      int64
}

// QRChallenge 是扫码登录的二维码信息，TUI 用 URL 生成二维码。
type QRChallenge struct {
	Key       string
	URL       string
	ExpiresAt time.Time
}

// LoginStatus 是扫码登录的轮询状态。
type LoginStatus string

const (
	LoginWaiting LoginStatus = "waiting" // 等待扫码
	LoginScanned LoginStatus = "scanned" // 已扫码待确认
	LoginOK      LoginStatus = "ok"      // 登录成功
	LoginExpired LoginStatus = "expired" // 二维码过期
)

// LoginState 是一次扫码轮询的结果。
type LoginState struct {
	Status   LoginStatus
	Nickname string
	UserID   string
}

// FMMode 是私人 FM 的推荐频道，对应 personal_recommend 的 mode。
type FMMode string

const (
	FMModeNormal FMMode = "normal" // 发现（红心 Radio），默认
	FMModeSmall  FMMode = "small"  // 小众
	FMModePeak   FMMode = "peak"   // 30 秒高潮
	FMModeRadio  FMMode = "radio"  // 电台
)

// FMAction 是私人 FM 请求的动作。取歌用 login/play，反馈用 click_red/garbage 等。
type FMAction string

const (
	FMActionLogin     FMAction = "login"          // 首次进入，取首批推荐
	FMActionPlay      FMAction = "play"           // 切歌/续播，回传上一首与本地剩余数
	FMActionLike      FMAction = "click_red"      // 红心
	FMActionUnlike    FMAction = "cancel_red"     // 取消红心
	FMActionDislike   FMAction = "garbage"        // 不喜欢并切歌
	FMActionUndislike FMAction = "cancel_garbage" // 取消不喜欢
)

// FMCursor 是调用方持有的一次 FM 会话状态，跨请求回传给服务端。
// 零值表示首次进入：Action 为空时按 Previous 自动选择 login/play。
type FMCursor struct {
	Action     FMAction      // 空值时按 Previous 自动选择
	Previous   Song          // action=play 时的上一首
	Playtime   time.Duration // 上一首已播放时长
	Remain     int           // 本地剩余未播放数；>4 时服务端通常不补歌
	Overplay   bool          // 上一首是否已播放完成
	MarkList   string        // 上一响应 data.mark_list
	CurMark    string        // 上一响应 data.cur_mark
	SyncPoint  int64         // 上一响应 data.sync_point
	SongPoolID int64         // 推荐池，0 为默认
}

// FMResult 是一次 FM 取歌结果。FM 没有页码与结束标记，服务端按 remain_songcnt
// 决定是否补歌；HasMore 表示本批是否带回新歌，空列表即 false。
type FMResult struct {
	Songs      []Song
	HasMore    bool
	MarkList   string
	CurMark    string
	SyncPoint  int64
	SongPoolID int64
}
