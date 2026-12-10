package tui

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
)

// exploreFakeAPI 在 waveAPI 之上实现探索/榜单/歌手/专辑的窄接口，
// 不访问网络；分页大小固定为 2，便于测试翻页。
type exploreFakeAPI struct {
	*waveAPI
	mu sync.Mutex

	cards        []kugou.DiscoveryCard
	tags         []kugou.PlaylistTag
	categories   map[int][]kugou.Playlist
	charts       []kugou.Chart
	chartSongs   map[string][]kugou.Song
	artists      map[string]kugou.Artist
	artistSongs  map[string][]kugou.Song
	artistAlbums map[string][]kugou.Album
	albums       map[string]kugou.Album
	albumSongs   map[string][]kugou.Song

	pageSize int

	cardsErr, tagsErr, playlistsErr, chartsErr error
	chartErr, artistErr, albumErr              error

	artistQueries []string
	lastSort      kugou.ArtistSort
}

var (
	_ kugou.MusicAPI   = (*exploreFakeAPI)(nil)
	_ exploreDataAPI   = (*exploreFakeAPI)(nil)
	_ chartDataAPI     = (*exploreFakeAPI)(nil)
	_ artistDataAPI    = (*exploreFakeAPI)(nil)
	_ albumDataAPI     = (*exploreFakeAPI)(nil)
	_ artistNameLookup = (*exploreFakeAPI)(nil)
)

func newExploreFake() *exploreFakeAPI {
	api := &exploreFakeAPI{
		waveAPI:      newWaveAPI(0, 0),
		categories:   map[int][]kugou.Playlist{},
		chartSongs:   map[string][]kugou.Song{},
		artists:      map[string]kugou.Artist{},
		artistSongs:  map[string][]kugou.Song{},
		artistAlbums: map[string][]kugou.Album{},
		albums:       map[string]kugou.Album{},
		albumSongs:   map[string][]kugou.Song{},
		pageSize:     2,
	}
	api.tags = []kugou.PlaylistTag{{ID: 10, Name: "治愈"}, {ID: 20, Name: "通勤"}}
	api.cards = []kugou.DiscoveryCard{
		{ID: 3001, Title: "私人专属好歌", Desc: "根据口味挑选", Songs: exploreSongs("card-a", 2)},
		{ID: 3103, Title: "曲风盲盒", Desc: "随机心动", Tags: []kugou.DiscoveryTag{{ID: 1, Name: "民谣", Songs: exploreSongs("card-b", 1)}}},
		{ID: 3004, Title: "小众宝藏", Desc: "冷门佳选", Songs: exploreSongs("card-c", 3)},
	}
	api.categories[10] = []kugou.Playlist{
		{ID: "pl-a", ListID: "la", Name: "晨间歌单", Owner: "编辑", Count: 3},
		{ID: "pl-b", ListID: "lb", Name: "夜间歌单", Owner: "编辑", Count: 2},
		{ID: "pl-c", ListID: "lc", Name: "周末歌单", Owner: "编辑", Count: 1},
	}
	api.categories[20] = []kugou.Playlist{
		{ID: "pl-x", ListID: "lx", Name: "通勤歌单", Owner: "编辑", Count: 2},
	}
	for _, pl := range append(api.categories[10], api.categories[20]...) {
		api.waveAPI.songs[pl.ID] = exploreSongs(pl.ID, pl.Count)
	}
	api.charts = []kugou.Chart{
		{ID: "100", Name: "飙升榜", Group: "特色榜", UpdateFrequency: "每日更新", SongCount: 3, PreviewSongs: exploreSongs("chart-100-preview", 3)},
		{ID: "200", Name: "新歌榜", Group: "特色榜", UpdateFrequency: "每周更新", SongCount: 2, PreviewSongs: exploreSongs("chart-200-preview", 2)},
	}
	api.chartSongs["100"] = exploreSongs("chart-100", 3)
	api.chartSongs["200"] = exploreSongs("chart-200", 2)
	api.artists["888"] = kugou.Artist{ID: "888", Name: "探索歌手", Identity: "创作歌手", FansCount: 1234, AlbumCount: 2, SongCount: 4}
	api.artistSongs["888"] = exploreSongs("artist-888", 4)
	api.artistAlbums["888"] = []kugou.Album{
		{ID: "900", Name: "第一张专辑", Artists: []string{"探索歌手"}, PublishDate: "2024-01-01", Language: "国语"},
		{ID: "901", Name: "第二张专辑", Artists: []string{"探索歌手"}, PublishDate: "2025-02-02", Language: "国语"},
	}
	api.albums["900"] = api.artistAlbums["888"][0]
	api.albums["901"] = api.artistAlbums["888"][1]
	api.albumSongs["900"] = exploreSongs("album-900", 4)
	api.albumSongs["901"] = exploreSongs("album-901", 2)
	return api
}

func exploreSongs(prefix string, n int) []kugou.Song {
	out := make([]kugou.Song, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, kugou.Song{
			Hash:     fmt.Sprintf("%s-h%d", prefix, i),
			Title:    fmt.Sprintf("%s 曲目 %d", prefix, i+1),
			Artists:  []string{"探索歌手"},
			Album:    "探索专辑",
			Duration: time.Duration(3+i) * time.Minute,
		})
	}
	return out
}

func (a *exploreFakeAPI) page(items []kugou.Song, page int) ([]kugou.Song, bool) {
	if page < 1 {
		page = 1
	}
	start := (page - 1) * a.pageSize
	if start >= len(items) {
		return nil, false
	}
	end := start + a.pageSize
	if end > len(items) {
		end = len(items)
	}
	return append([]kugou.Song(nil), items[start:end]...), end < len(items)
}

func (a *exploreFakeAPI) DiscoveryCards(context.Context) ([]kugou.DiscoveryCard, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.loggedIn {
		return nil, kugou.ErrNotLoggedIn
	}
	if a.cardsErr != nil {
		return nil, a.cardsErr
	}
	return append([]kugou.DiscoveryCard(nil), a.cards...), nil
}

func (a *exploreFakeAPI) PlaylistTags(context.Context) ([]kugou.PlaylistTag, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.tagsErr != nil {
		return nil, a.tagsErr
	}
	return append([]kugou.PlaylistTag(nil), a.tags...), nil
}

func (a *exploreFakeAPI) CategoryPlaylists(_ context.Context, categoryID, page int) ([]kugou.Playlist, bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.playlistsErr != nil {
		return nil, false, a.playlistsErr
	}
	items := a.categories[categoryID]
	if page < 1 {
		page = 1
	}
	start := (page - 1) * a.pageSize
	if start >= len(items) {
		return nil, false, nil
	}
	end := start + a.pageSize
	if end > len(items) {
		end = len(items)
	}
	return append([]kugou.Playlist(nil), items[start:end]...), end < len(items), nil
}

func (a *exploreFakeAPI) Charts(context.Context) ([]kugou.Chart, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.chartsErr != nil {
		return nil, a.chartsErr
	}
	return append([]kugou.Chart(nil), a.charts...), nil
}

func (a *exploreFakeAPI) ChartDetail(_ context.Context, rankID string) (kugou.Chart, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.chartErr != nil {
		return kugou.Chart{}, a.chartErr
	}
	for _, ch := range a.charts {
		if ch.ID == rankID {
			return ch, nil
		}
	}
	return kugou.Chart{}, fmt.Errorf("榜单不存在")
}

func (a *exploreFakeAPI) ChartSongs(_ context.Context, chart kugou.Chart, page int) ([]kugou.Song, bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	songs, more := a.page(a.chartSongs[chart.ID], page)
	return songs, more, nil
}

func (a *exploreFakeAPI) ArtistDetail(_ context.Context, artistID string) (kugou.Artist, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.artistErr != nil {
		return kugou.Artist{}, a.artistErr
	}
	artist, ok := a.artists[artistID]
	if !ok {
		return kugou.Artist{}, fmt.Errorf("歌手不存在")
	}
	return artist, nil
}

func (a *exploreFakeAPI) ArtistSongs(_ context.Context, artistID string, page int, sort kugou.ArtistSort) ([]kugou.Song, bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.artistQueries = append(a.artistQueries, artistID)
	a.lastSort = sort
	songs, more := a.page(a.artistSongs[artistID], page)
	return songs, more, nil
}

func (a *exploreFakeAPI) ArtistAlbums(_ context.Context, artistID string, page int, sort kugou.ArtistSort) ([]kugou.Album, bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	items := a.artistAlbums[artistID]
	if page < 1 {
		page = 1
	}
	start := (page - 1) * a.pageSize
	if start >= len(items) {
		return nil, false, nil
	}
	end := start + a.pageSize
	if end > len(items) {
		end = len(items)
	}
	return append([]kugou.Album(nil), items[start:end]...), end < len(items), nil
}

func (a *exploreFakeAPI) AlbumDetail(_ context.Context, albumID string) (kugou.Album, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.albumErr != nil {
		return kugou.Album{}, a.albumErr
	}
	album, ok := a.albums[albumID]
	if !ok {
		return kugou.Album{}, fmt.Errorf("专辑不存在")
	}
	return album, nil
}

func (a *exploreFakeAPI) AlbumSongs(_ context.Context, albumID string, page int) ([]kugou.Song, bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	songs, more := a.page(a.albumSongs[albumID], page)
	return songs, more, nil
}

func (a *exploreFakeAPI) SearchArtists(_ context.Context, keyword string, _ int) ([]kugou.ArtistHit, bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.artistQueries = append(a.artistQueries, keyword)
	for _, artist := range a.artists {
		if artist.Name == keyword {
			return []kugou.ArtistHit{{ID: artist.ID, Name: artist.Name, FansCount: artist.FansCount}}, false, nil
		}
	}
	return nil, false, nil
}

// 测试编排辅助。
func (a *exploreFakeAPI) setErr(cards, tags, playlists, charts error) {
	a.mu.Lock()
	a.cardsErr, a.tagsErr, a.playlistsErr, a.chartsErr = cards, tags, playlists, charts
	a.mu.Unlock()
}
