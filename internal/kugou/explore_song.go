package kugou

import (
	"bytes"
	"encoding/json"
	"strings"
)

// KMR / 搜索 / 榜单 / 专辑曲目共用一套歌曲实体。不同端点的字段有扁平与嵌套
// （audio_info/base/album_info/authors）两种形态，这里统一收敛成 Song。
type songWire struct {
	Hash        string `json:"hash"`
	FileHash    string `json:"FileHash"`
	Hash128     string `json:"hash_128"`
	Hash320     string `json:"hash_320"`
	HashFlac    string `json:"hash_flac"`
	HashHigh    string `json:"hash_high"`
	Hash192     string `json:"hash_192"`
	FileName    string `json:"filename"`
	AudioName   string `json:"audio_name"`
	SongName    string `json:"songname"`
	SongNameCap string `json:"SongName"`
	OriName     string `json:"ori_audio_name"`
	AuthorName  string `json:"author_name"`
	SingerName  string `json:"singername"`
	SingerCap   string `json:"SingerName"`
	AlbumName   string `json:"album_name"`
	AlbumCap    string `json:"AlbumName"`

	MixSongID    json.RawMessage `json:"mixsongid"`
	MixSongIDCap json.RawMessage `json:"MixSongID"`
	AlbumID      json.RawMessage `json:"album_id"`
	AlbumIDCap   json.RawMessage `json:"AlbumID"`
	AlbumAudio   json.RawMessage `json:"album_audio_id"`
	AlbumAudioID json.RawMessage `json:"AlbumAudioId"`
	ID           json.RawMessage `json:"ID"`
	FileID       json.RawMessage `json:"fileid"`
	FileIDCap    json.RawMessage `json:"FileID"`

	Duration    json.RawMessage `json:"duration"`
	TimeLength  json.RawMessage `json:"timelength"`
	TimeLen     json.RawMessage `json:"timelen"`
	TimeLength2 json.RawMessage `json:"time_length"`
	Privilege   json.RawMessage `json:"privilege"`

	Cover      string `json:"cover"`
	Sizable    string `json:"sizable_cover"`
	AlbumCover string `json:"album_cover"`

	// TransParam 里的 union_cover 是部分端点（FM、榜单预览）唯一可用的封面，
	// 形态为 http://imge.kugou.com/stdmusic/{size}/xxx.jpg。
	TransParam struct {
		UnionCover string `json:"union_cover"`
	} `json:"trans_param"`

	Song      json.RawMessage `json:"song"`
	AudioInfo audioInfoWire   `json:"audio_info"`
	Base      baseInfoWire    `json:"base"`
	AlbumInfo albumInfoWire   `json:"album_info"`
	Authors   []authorWire    `json:"authors"`
	Singers   []wireSinger    `json:"Singers"`
	SingerRow []wireSinger    `json:"singerinfo"`
}

type audioInfoWire struct {
	Hash       string          `json:"hash"`
	Hash128    string          `json:"hash_128"`
	Hash320    string          `json:"hash_320"`
	HashFlac   string          `json:"hash_flac"`
	HashHigh   string          `json:"hash_high"`
	HashSuper  string          `json:"hash_super"`
	Duration   json.RawMessage `json:"duration"`
	TimeLength json.RawMessage `json:"timelength"`
	TimeLen    json.RawMessage `json:"timelen"`
	// 榜单音频接口（/openapi/kmr/v2/rank/audio）只给分档时长。
	Duration128  json.RawMessage `json:"duration_128"`
	Duration320  json.RawMessage `json:"duration_320"`
	DurationFlac json.RawMessage `json:"duration_flac"`
	DurationHigh json.RawMessage `json:"duration_high"`
	FileSize     json.RawMessage `json:"filesize"`
	Privilege    json.RawMessage `json:"privilege"`
}

type baseInfoWire struct {
	AudioName    string          `json:"audio_name"`
	SongName     string          `json:"songname"`
	SongNameCap  string          `json:"SongName"`
	OriName      string          `json:"ori_audio_name"`
	FileName     string          `json:"filename"`
	AuthorName   string          `json:"author_name"`
	AlbumName    string          `json:"album_name"`
	AlbumID      json.RawMessage `json:"album_id"`
	AlbumAudioID json.RawMessage `json:"album_audio_id"`
	Cover        string          `json:"cover"`
	SizableCover string          `json:"sizable_cover"`
}

type albumInfoWire struct {
	AlbumID      json.RawMessage `json:"album_id"`
	AlbumName    string          `json:"album_name"`
	Name         string          `json:"name"`
	SizableCover string          `json:"sizable_cover"`
	Cover        string          `json:"cover"`
	Img          string          `json:"img"`
}

type authorWire struct {
	ID   json.RawMessage `json:"author_id"`
	Name string          `json:"author_name"`
}

// decodeSong 解析单个歌曲实体；不是对象或没有可用身份字段时返回 false。
func decodeSong(raw json.RawMessage) (Song, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return Song{}, false
	}
	var w songWire
	if err := json.Unmarshal(raw, &w); err != nil {
		return Song{}, false
	}

	if nested := bytes.TrimSpace(w.Song); len(nested) > 0 && nested[0] == '{' {
		inner, ok := decodeSong(nested)
		if ok {
			outer := w.song()
			fillMissingSong(&inner, outer)
			return inner, true
		}
	}

	song := w.song()
	return song, song.Hash != "" || song.AudioID != "" || song.Title != ""
}

func (w songWire) song() Song {
	hash128 := firstText(w.AudioInfo.Hash128, w.AudioInfo.Hash, w.Hash128, w.Hash, w.FileHash)
	quality := Quality128
	switch {
	case hasAnyText(w.AudioInfo.HashSuper, w.AudioInfo.HashHigh, w.HashHigh):
		quality = QualityHiRes
	case hasAnyText(w.AudioInfo.HashFlac, w.HashFlac):
		quality = QualityFLAC
	case hasAnyText(w.AudioInfo.Hash320, w.Hash320, w.Hash192):
		quality = Quality320
	}

	title := firstText(
		w.SongNameCap, w.SongName, w.OriName, w.AudioName,
		w.Base.SongNameCap, w.Base.SongName, w.Base.OriName, w.Base.AudioName,
		w.FileName, w.Base.FileName,
	)
	artists := authorNames(w.Authors)
	if len(artists) == 0 {
		artists = singerNames(w.Singers)
	}
	if len(artists) == 0 {
		artists = singerNames(w.SingerRow)
	}
	if len(artists) == 0 {
		artists = splitArtists(firstText(w.AuthorName, w.SingerName, w.SingerCap, w.Base.AuthorName))
	}

	album := firstText(w.AlbumInfo.AlbumName, w.AlbumInfo.Name, w.AlbumCap, w.AlbumName, w.Base.AlbumName)
	albumID := contentString(firstRaw(w.AlbumID, w.AlbumIDCap, w.Base.AlbumID, w.AlbumInfo.AlbumID))
	audioID := contentString(firstRaw(w.MixSongID, w.MixSongIDCap, w.AlbumAudio, w.AlbumAudioID, w.Base.AlbumAudioID, w.ID))
	mixID := contentString(firstRaw(w.MixSongID, w.MixSongIDCap))
	if mixID == "" {
		mixID = audioID
	}
	duration := flexibleDuration(firstRaw(
		w.AudioInfo.Duration, w.AudioInfo.TimeLength, w.AudioInfo.TimeLen,
		w.Duration, w.TimeLength, w.TimeLen, w.TimeLength2,
	))
	if duration == 0 {
		// /openapi/kmr/v2/rank/audio 只给分档时长（duration_128/320/flac/high），
		// 没有通用 duration/timelength；取任一档即可，同一首歌各档时长一致。
		duration = flexibleDuration(firstRaw(
			w.AudioInfo.Duration128, w.AudioInfo.Duration320,
			w.AudioInfo.DurationFlac, w.AudioInfo.DurationHigh,
		))
	}
	cover := firstText(w.AlbumInfo.SizableCover, w.AlbumInfo.Cover, w.AlbumInfo.Img, w.Sizable, w.AlbumCover, w.Cover, w.Base.SizableCover, w.Base.Cover, w.TransParam.UnionCover)

	return Song{
		Hash:       strings.TrimSpace(hash128),
		Title:      strings.TrimSpace(title),
		Artists:    artists,
		Album:      strings.TrimSpace(album),
		AlbumID:    albumID,
		AudioID:    audioID,
		MixID:      mixID,
		FileID:     contentString(firstRaw(w.FileID, w.FileIDCap)),
		Duration:   duration,
		CoverURL:   normalizeCover(cover),
		MaxQuality: quality,
	}
}

func hasAnyText(values ...string) bool {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

func authorNames(authors []authorWire) []string {
	out := make([]string, 0, len(authors))
	for _, a := range authors {
		if name := strings.TrimSpace(a.Name); name != "" {
			out = append(out, name)
		}
	}
	return out
}

func fillMissingSong(dst *Song, src Song) {
	if dst.Hash == "" {
		dst.Hash = src.Hash
	}
	if dst.Title == "" {
		dst.Title = src.Title
	}
	if len(dst.Artists) == 0 {
		dst.Artists = src.Artists
	}
	if dst.Album == "" {
		dst.Album = src.Album
	}
	if dst.AlbumID == "" {
		dst.AlbumID = src.AlbumID
	}
	if dst.AudioID == "" {
		dst.AudioID = src.AudioID
	}
	if dst.MixID == "" {
		dst.MixID = src.MixID
	}
	if dst.FileID == "" {
		dst.FileID = src.FileID
	}
	if dst.Duration == 0 {
		dst.Duration = src.Duration
	}
	if dst.CoverURL == "" {
		dst.CoverURL = src.CoverURL
	}
	if dst.MaxQuality == Quality128 {
		dst.MaxQuality = src.MaxQuality
	}
}
