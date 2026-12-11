package tui

import "github.com/rinnki-L/kgo-tui/internal/kugou"

// DataSourceCapabilities 是一份对数据层可选能力的探测结果。
//
// TUI 对探索发现、榜单、歌手、专辑、搜索增强、歌单管理与会员等功能都通过
// 窄接口按需断言（未实现就隐藏入口、不伪造数据）。真实数据层若是包装类型
// （如 cmd 的 accountAPI），漏转发任一方法都会让断言失败，功能退化得像
// “数据源未接入”。这个探测集合供装配测试断言包装类型确实补齐了全部能力，
// 也让新增窄接口时能被一处覆盖。
type DataSourceCapabilities struct {
	Explore    bool // exploreDataAPI
	Chart      bool // chartDataAPI
	Artist     bool // artistDataAPI
	Album      bool // albumDataAPI
	NameLookup bool // artistNameLookup

	AlbumSearch   bool // albumSearchAPI
	ArtistSearch  bool // artistSearchAPI
	SearchSuggest bool // searchSuggestAPI
	HotSearch     bool // hotSearchAPI
	ComplexSearch bool // complexSearchAPI
	SearchTotal   bool // songSearchWithTotal

	PlaylistDetails   bool // playlistDetailsAPI
	PlaylistSort      bool // playlistSorter
	PlaylistCreate    bool // playlistCreator
	PlaylistDelete    bool // playlistDeleter
	PlaylistCollect   bool // playlistCollector
	PlaylistUncollect bool // playlistUncollector
	PlaylistRename    bool // playlistRenamer

	VIP    bool // vipAPI
	Logout bool // logoutAPI
}

// Missing 返回未实现的能力名，空表示全部具备。
func (c DataSourceCapabilities) Missing() []string {
	var miss []string
	add := func(ok bool, name string) {
		if !ok {
			miss = append(miss, name)
		}
	}
	add(c.Explore, "Explore")
	add(c.Chart, "Chart")
	add(c.Artist, "Artist")
	add(c.Album, "Album")
	add(c.NameLookup, "NameLookup")
	add(c.AlbumSearch, "AlbumSearch")
	add(c.ArtistSearch, "ArtistSearch")
	add(c.SearchSuggest, "SearchSuggest")
	add(c.HotSearch, "HotSearch")
	add(c.ComplexSearch, "ComplexSearch")
	add(c.SearchTotal, "SearchTotal")
	add(c.PlaylistDetails, "PlaylistDetails")
	add(c.PlaylistSort, "PlaylistSort")
	add(c.PlaylistCreate, "PlaylistCreate")
	add(c.PlaylistDelete, "PlaylistDelete")
	add(c.PlaylistCollect, "PlaylistCollect")
	add(c.PlaylistUncollect, "PlaylistUncollect")
	add(c.PlaylistRename, "PlaylistRename")
	add(c.VIP, "VIP")
	add(c.Logout, "Logout")
	return miss
}

// DetectDataSourceCapabilities 对数据层做窄接口探测，只读、无副作用。
func DetectDataSourceCapabilities(api kugou.MusicAPI) DataSourceCapabilities {
	_, explore := api.(exploreDataAPI)
	_, chart := api.(chartDataAPI)
	_, artist := api.(artistDataAPI)
	_, album := api.(albumDataAPI)
	_, nameLookup := api.(artistNameLookup)

	_, albumSearch := api.(albumSearchAPI)
	_, artistSearch := api.(artistSearchAPI)
	_, searchSuggest := api.(searchSuggestAPI)
	_, hotSearch := api.(hotSearchAPI)
	_, complexSearch := api.(complexSearchAPI)
	_, searchTotal := api.(songSearchWithTotal)

	_, playlistDetails := api.(playlistDetailsAPI)
	_, playlistSort := api.(playlistSorter)
	_, playlistCreate := api.(playlistCreator)
	_, playlistDelete := api.(playlistDeleter)
	_, playlistCollect := api.(playlistCollector)
	_, playlistUncollect := api.(playlistUncollector)
	_, playlistRename := api.(playlistRenamer)

	_, vip := api.(vipAPI)
	_, logout := api.(logoutAPI)

	return DataSourceCapabilities{
		Explore:           explore,
		Chart:             chart,
		Artist:            artist,
		Album:             album,
		NameLookup:        nameLookup,
		AlbumSearch:       albumSearch,
		ArtistSearch:      artistSearch,
		SearchSuggest:     searchSuggest,
		HotSearch:         hotSearch,
		ComplexSearch:     complexSearch,
		SearchTotal:       searchTotal,
		PlaylistDetails:   playlistDetails,
		PlaylistSort:      playlistSort,
		PlaylistCreate:    playlistCreate,
		PlaylistDelete:    playlistDelete,
		PlaylistCollect:   playlistCollect,
		PlaylistUncollect: playlistUncollect,
		PlaylistRename:    playlistRename,
		VIP:               vip,
		Logout:            logout,
	}
}
