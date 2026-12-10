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
