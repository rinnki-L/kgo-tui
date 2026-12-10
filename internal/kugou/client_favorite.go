package kugou

import (
	"context"
	"fmt"
	"strings"
)

// favoritePlaylistName 是「我喜欢」在 /v7/get_all_list 里的展示名。
// 上游没有独立 like 端点，`listid` 也不保证固定（docs/kugou-api.md §11 待验证），
// 因此按名称定位，name 缺失或改名时返回可读错误，不猜 id。
const favoritePlaylistName = "我喜欢"

// Favorite 通过「我喜欢」歌单的加歌/删歌实现收藏与取消收藏。
// 写操作不重试；失败返回可读错误，UI 自己回滚乐观状态。
func (c *Client) Favorite(ctx context.Context, song Song, liked bool) error {
	if _, _, err := c.playlistSession(); err != nil {
		return err
	}
	if strings.TrimSpace(song.Hash) == "" {
		return fmt.Errorf("歌曲 %q 缺少 hash，无法更新收藏", song.Title)
	}

	favorite, err := c.favoritePlaylist(ctx)
	if err != nil {
		return err
	}

	if liked {
		add := song
		if strings.TrimSpace(add.MixID) == "" {
			add.MixID = add.AudioID
		}
		return c.AddSongs(ctx, favorite.ListID, []Song{add})
	}

	fileID := strings.TrimSpace(song.FileID)
	if fileID == "" {
		fileID, err = c.findFavoriteFileID(ctx, favorite, song)
		if err != nil {
			return err
		}
		if fileID == "" {
			// 目标状态（不在「我喜欢」）已经成立，按成功处理，UI 不必回滚。
			return nil
		}
	}
	return c.RemoveSongs(ctx, favorite.ListID, []Song{{FileID: fileID, Title: song.Title, Hash: song.Hash}})
}

// favoritePlaylist 从我的歌单里挑「我喜欢」。评分让精确名优先，其次包含名，
// 再退到「默认收藏」；同分保留列表顺序靠前的一条。
func (c *Client) favoritePlaylist(ctx context.Context) (Playlist, error) {
	lists, err := c.Playlists(ctx)
	if err != nil {
		return Playlist{}, fmt.Errorf("定位「%s」歌单: %w", favoritePlaylistName, err)
	}

	best := Playlist{}
	bestScore := -1
	for _, pl := range lists {
		if strings.TrimSpace(pl.ListID) == "" {
			continue
		}
		if score := favoriteNameScore(pl.Name); score > bestScore {
			best = pl
			bestScore = score
		}
	}
	if bestScore < 0 {
		return Playlist{}, fmt.Errorf("未找到「%s」歌单，请先在酷狗 App 中确认默认收藏歌单存在", favoritePlaylistName)
	}
	return best, nil
}

func favoriteNameScore(name string) int {
	switch name = strings.TrimSpace(name); {
	case name == favoritePlaylistName:
		return 1000
	case strings.Contains(name, favoritePlaylistName):
		return 800
	case name == "默认收藏":
		return 500
	case strings.Contains(name, "默认收藏"):
		return 300
	case name == "红心":
		return 200
	default:
		return -1
	}
}

// findFavoriteFileID 在「我喜欢」里按 hash（优先）或 mixsongid 找到删除所需的 fileid。
// 找到目标状态为空时不报错：调用方按「已不在收藏」处理。
func (c *Client) findFavoriteFileID(ctx context.Context, favorite Playlist, song Song) (string, error) {
	hash := strings.ToLower(strings.TrimSpace(song.Hash))
	mixID := cloudFirst(strings.TrimSpace(song.MixID), strings.TrimSpace(song.AudioID))

	for page := 1; page <= playlistMaxPages; page++ {
		songs, hasMore, err := c.PlaylistSongs(ctx, favorite, page)
		if err != nil {
			return "", fmt.Errorf("读取「%s」以定位歌曲: %w", favoritePlaylistName, err)
		}
		for _, item := range songs {
			if favoriteSongMatches(item, hash, mixID) {
				if strings.TrimSpace(item.FileID) == "" {
					return "", fmt.Errorf("「%s」中的歌曲 %q 没有 fileid，无法取消收藏", favoritePlaylistName, item.Title)
				}
				return item.FileID, nil
			}
		}
		if !hasMore || len(songs) == 0 {
			break
		}
	}
	return "", nil
}

func favoriteSongMatches(item Song, hash, mixID string) bool {
	itemHash := strings.ToLower(strings.TrimSpace(item.Hash))
	if hash != "" && itemHash != "" {
		return hash == itemHash
	}
	if mixID == "" {
		return false
	}
	return mixID == cloudFirst(strings.TrimSpace(item.MixID), strings.TrimSpace(item.AudioID))
}
