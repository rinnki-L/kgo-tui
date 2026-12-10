package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
)

// 歌单管理写操作通过窄接口按需断言：真实客户端全部实现，假数据层只实现
// 自己支持的部分，未实现时界面隐藏对应入口，不显示假按钮。
type playlistCreator interface {
	CreatePlaylist(ctx context.Context, name string) (kugou.Playlist, error)
}

type playlistDeleter interface {
	DeletePlaylist(ctx context.Context, playlist kugou.Playlist) error
}

type playlistCollector interface {
	CollectPlaylist(ctx context.Context, target kugou.PlaylistTarget) error
}

type playlistUncollector interface {
	UncollectPlaylist(ctx context.Context, playlist kugou.Playlist) error
}

type playlistRenamer interface {
	RenamePlaylist(ctx context.Context, playlist kugou.Playlist, name string, totalVer int64) error
}

// maxPlaylistNameRunes 是歌单名长度上限；超出时在输入模态里直接拦下。
const maxPlaylistNameRunes = 40

// playlistNameAction 区分同一个输入模态下的新建与重命名。
type playlistNameAction int

const (
	playlistNameCreate playlistNameAction = iota
	playlistNameRename
)

type playlistCreateMsg struct {
	name     string
	playlist kugou.Playlist
	err      error
}

type playlistDeleteMsg struct {
	playlist kugou.Playlist
	err      error
}

type playlistRenameMsg struct {
	playlist kugou.Playlist
	name     string
	err      error
}

type playlistCollectMsg struct {
	playlist  kugou.Playlist
	collected bool
	err       error
}

func (m Model) playlistCreateSupported() bool {
	_, ok := m.api.(playlistCreator)
	return m.api != nil && ok
}

func (m Model) playlistDeleteSupported() bool {
	_, ok := m.api.(playlistDeleter)
	return m.api != nil && ok
}

func (m Model) playlistCollectSupported() bool {
	if m.api == nil {
		return false
	}
	_, collect := m.api.(playlistCollector)
	_, uncollect := m.api.(playlistUncollector)
	return collect || uncollect
}

func (m Model) playlistRenameSupported() bool {
	_, ok := m.api.(playlistRenamer)
	return m.api != nil && ok
}

func createPlaylistCmd(api kugou.MusicAPI, name string) tea.Cmd {
	creator, ok := api.(playlistCreator)
	if !ok {
		return nil
	}
	return func() tea.Msg {
		pl, err := creator.CreatePlaylist(context.Background(), name)
		return playlistCreateMsg{name: name, playlist: pl, err: err}
	}
}

func deletePlaylistCmd(api kugou.MusicAPI, pl kugou.Playlist) tea.Cmd {
	deleter, ok := api.(playlistDeleter)
	if !ok {
		return nil
	}
	return func() tea.Msg {
		return playlistDeleteMsg{playlist: pl, err: deleter.DeletePlaylist(context.Background(), pl)}
	}
}

func renamePlaylistCmd(api kugou.MusicAPI, pl kugou.Playlist, name string) tea.Cmd {
	renamer, ok := api.(playlistRenamer)
	if !ok {
		return nil
	}
	// total_ver 目前没有可信来源，按协议注释以 0 发送；不自动重试。
	return func() tea.Msg {
		return playlistRenameMsg{
			playlist: pl, name: name,
			err: renamer.RenamePlaylist(context.Background(), pl, name, 0),
		}
	}
}

func collectPlaylistCmd(api kugou.MusicAPI, target kugou.PlaylistTarget) tea.Cmd {
	collector, ok := api.(playlistCollector)
	if !ok {
		return nil
	}
	return func() tea.Msg {
		return playlistCollectMsg{
			playlist:  kugou.Playlist{ID: target.GlobalID, ListID: target.ListID, Name: target.Name, Owner: "", Own: false},
			collected: true,
			err:       collector.CollectPlaylist(context.Background(), target),
		}
	}
}

func uncollectPlaylistCmd(api kugou.MusicAPI, pl kugou.Playlist) tea.Cmd {
	uncollector, ok := api.(playlistUncollector)
	if !ok {
		return nil
	}
	return func() tea.Msg {
		return playlistCollectMsg{playlist: pl, collected: false, err: uncollector.UncollectPlaylist(context.Background(), pl)}
	}
}

// playlistTargetOf 把歌单行转成收藏目标。创作者 userid 从 global_collection_id
// 的 collection_{type}_{userid}_{listid}_{x} 结构解析；解析不到时留空，由协议层
// 明确报错而不是按名称猜测。
func playlistTargetOf(pl kugou.Playlist) kugou.PlaylistTarget {
	gid := strings.TrimSpace(pl.CreatorGID)
	if gid == "" {
		gid = strings.TrimSpace(pl.ID)
	}
	userID := ""
	parts := strings.Split(gid, "_")
	if len(parts) == 5 && strings.EqualFold(parts[0], "collection") {
		userID = strings.TrimSpace(parts[2])
	}
	return kugou.PlaylistTarget{
		GlobalID:     gid,
		ListID:       strings.TrimSpace(pl.ListID),
		Name:         strings.TrimSpace(pl.Name),
		CreateUserID: userID,
		Source:       1,
	}
}

// findMyPlaylist 在我的歌单里定位同一个歌单；ID/ListID/CreatorGID 任一相等即可。
func (m Model) findMyPlaylist(pl kugou.Playlist) (kugou.Playlist, int, bool) {
	for i, mine := range m.playlists {
		if pl.ID != "" && mine.ID == pl.ID {
			return mine, i, true
		}
		if pl.ListID != "" && mine.ListID == pl.ListID {
			return mine, i, true
		}
		if pl.CreatorGID != "" && mine.CreatorGID == pl.CreatorGID {
			return mine, i, true
		}
		// 搜索结果往往只有源歌单的 global id；收藏行把它记在 CreatorGID。
		if pl.ID != "" && mine.CreatorGID == pl.ID {
			return mine, i, true
		}
	}
	return kugou.Playlist{}, -1, false
}

// selectedPlaylist 返回当前页面选中的歌单：我的歌单列表按选中行；详情使用
// 当前打开的歌单；搜索结果与探索歌单广场取各自列表的选中行。
func (m Model) selectedPlaylist() (kugou.Playlist, bool) {
	switch {
	case m.page == PagePlaylists && m.detail:
		return m.detailState.playlist, true
	case m.page == PagePlaylists:
		idx := m.contentState().sel
		if idx >= 0 && idx < len(m.playlists) {
			return m.playlists[idx], true
		}
	case m.page == PageSearch && m.search.kind == searchKindPlaylists:
		idx := m.contentState().sel
		if idx >= 0 && idx < len(m.search.playlists) {
			return m.search.playlists[idx], true
		}
	case m.page == PageExplore && m.sub == subNone && m.explore.section == explorePlaylists:
		idx := m.contentState().sel
		if idx >= 0 && idx < len(m.explore.playlists) {
			return m.explore.playlists[idx], true
		}
	}
	return kugou.Playlist{}, false
}

// openCreatePlaylist 打开发起新建歌单的输入模态；未实现时明确说明而不是假按钮。
func (m *Model) openCreatePlaylist() {
	if !m.playlistCreateSupported() {
		m.status = "当前数据源未接入新建歌单 · 可去搜索收藏他人歌单"
		return
	}
	if m.auth == authLoggedOut {
		m.pushModal(newLoginModal("新建歌单需要登录。"))
		m.status = "需要登录后才能新建歌单 · F5 扫码"
		return
	}
	m.pushModal(Modal{Kind: ModalPlaylistName, Title: "新建歌单", NameAction: playlistNameCreate, Focus: 0})
	m.status = "新建歌单 · 输入名称 · Enter 创建 · Esc 取消"
}

// openRenamePlaylist 打开重命名输入模态，预填当前名称。
func (m *Model) openRenamePlaylist() {
	pl, ok := m.selectedPlaylist()
	if !ok {
		m.status = "当前没有可重命名的歌单"
		return
	}
	if !m.playlistRenameSupported() {
		m.status = "当前数据源未接入重命名歌单"
		return
	}
	if m.auth == authLoggedOut {
		m.pushModal(newLoginModal("重命名歌单需要登录。"))
		m.status = "需要登录后才能重命名歌单 · F5 扫码"
		return
	}
	name := pl.Name
	m.pushModal(Modal{
		Kind: ModalPlaylistName, Title: "重命名歌单",
		Text: name, Cursor: utf8.RuneCountInString(name),
		Playlist: pl, NameAction: playlistNameRename, Focus: 0,
	})
	m.status = "重命名歌单 · Enter 保存 · Esc 取消"
}

// requestDeletePlaylist 打开删除歌单的二次确认，并说明后果。
func (m *Model) requestDeletePlaylist() {
	pl, ok := m.selectedPlaylist()
	if !ok {
		m.status = "当前没有可删除的歌单"
		return
	}
	if !pl.Own {
		m.status = "收藏的他人歌单请按 c 取消收藏 · d 只删除自建歌单"
		return
	}
	if !m.playlistDeleteSupported() {
		m.status = "当前数据源未接入删除歌单"
		return
	}
	if m.auth == authLoggedOut {
		m.pushModal(newLoginModal("删除歌单需要登录。"))
		m.status = "需要登录后才能删除歌单 · F5 扫码"
		return
	}
	m.pushModal(Modal{Kind: ModalDeletePlaylist, Title: "删除歌单", Text: pl.Name, Playlist: pl, Focus: 0})
}

func (m *Model) confirmDeletePlaylist() tea.Cmd {
	top := m.modals[len(m.modals)-1]
	m.modals = m.modals[:len(m.modals)-1]
	m.status = "正在删除歌单「" + top.Playlist.Name + "」…"
	return deletePlaylistCmd(m.api, top.Playlist)
}

// toggleCollectPlaylist 对他人歌单收藏/取消收藏；已在我的歌单里则取消。
func (m *Model) toggleCollectPlaylist() tea.Cmd {
	pl, ok := m.selectedPlaylist()
	if !ok {
		m.status = "当前没有可收藏的歌单"
		return nil
	}
	if m.auth == authLoggedOut {
		m.pushModal(newLoginModal("收藏歌单需要登录。"))
		m.status = "需要登录后才能收藏歌单 · F5 扫码"
		return nil
	}
	if pl.Own {
		m.status = "自建歌单无需收藏 · 可 n 新建 · d 删除 · r 重命名"
		return nil
	}
	if !m.playlistCollectSupported() {
		m.status = "当前数据源未接入收藏歌单 · 可先打开我的歌单"
		return nil
	}
	if mine, _, found := m.findMyPlaylist(pl); found {
		if _, ok := m.api.(playlistUncollector); !ok {
			m.status = "已收藏「" + mine.Name + "」，但当前数据源不支持取消收藏"
			return nil
		}
		m.status = "正在取消收藏歌单「" + mine.Name + "」…"
		return uncollectPlaylistCmd(m.api, mine)
	}
	if _, ok := m.api.(playlistCollector); !ok {
		m.status = "当前数据源不支持收藏歌单"
		return nil
	}
	if strings.TrimSpace(pl.Name) == "" {
		m.status = "歌单缺少名称，无法收藏 · r 刷新后重试"
		return nil
	}
	target := playlistTargetOf(pl)
	if strings.TrimSpace(target.CreateUserID) == "" {
		m.status = "该歌单缺少创建者信息，暂时无法收藏 · 可先在我的歌单查看已收藏"
		return nil
	}
	m.status = "正在收藏歌单「" + pl.Name + "」…"
	return collectPlaylistCmd(m.api, target)
}

// submitPlaylistName 校验并提交新建/重命名输入。校验失败只改弹窗提示，
// 不关闭弹窗、不发请求。
func (m *Model) submitPlaylistName() tea.Cmd {
	top := &m.modals[len(m.modals)-1]
	name := strings.TrimSpace(top.Text)
	switch {
	case name == "":
		top.Err = "名称不能为空"
		return nil
	case utf8.RuneCountInString(name) > maxPlaylistNameRunes:
		top.Err = fmt.Sprintf("名称最多 %d 个字符", maxPlaylistNameRunes)
		return nil
	}
	for _, mine := range m.playlists {
		if mine.Name != name {
			continue
		}
		if top.NameAction == playlistNameRename && samePlaylist(mine, top.Playlist) {
			continue
		}
		top.Err = "已有同名歌单「" + name + "」"
		return nil
	}
	top.Err = ""
	if top.NameAction == playlistNameCreate {
		if !m.playlistCreateSupported() {
			top.Err = "当前数据源未接入新建歌单"
			return nil
		}
		m.modals = m.modals[:len(m.modals)-1]
		m.status = "正在创建歌单「" + name + "」…"
		return createPlaylistCmd(m.api, name)
	}
	if !m.playlistRenameSupported() {
		top.Err = "当前数据源未接入重命名歌单"
		return nil
	}
	pl := top.Playlist
	m.modals = m.modals[:len(m.modals)-1]
	m.status = "正在重命名歌单「" + pl.Name + "」…"
	return renamePlaylistCmd(m.api, pl, name)
}

func (m *Model) handlePlaylistNameKey(msg tea.KeyPressMsg) tea.Cmd {
	top := &m.modals[len(m.modals)-1]
	k := msg.String()
	// 终端把 Ctrl+U 直接送成控制字符时 String() 不是 "ctrl+u"，按码位兜底。
	if msg.Key().Code == 0x15 {
		top.Text, top.Cursor, top.Err = "", 0, ""
		return nil
	}
	switch k {
	case "esc":
		m.modals = m.modals[:len(m.modals)-1]
		m.status = "已取消"
		return nil
	case "enter":
		return m.submitPlaylistName()
	case "left":
		if top.Cursor > 0 {
			top.Cursor--
		}
		return nil
	case "right":
		if top.Cursor < utf8.RuneCountInString(top.Text) {
			top.Cursor++
		}
		return nil
	case "home":
		top.Cursor = 0
		return nil
	case "end":
		top.Cursor = utf8.RuneCountInString(top.Text)
		return nil
	case "backspace":
		runes := []rune(top.Text)
		if top.Cursor > 0 {
			runes = append(runes[:top.Cursor-1], runes[top.Cursor:]...)
			top.Text = string(runes)
			top.Cursor--
		}
		top.Err = ""
		return nil
	case "ctrl+u":
		top.Text, top.Cursor, top.Err = "", 0, ""
		return nil
	}
	key := msg.Key()
	if key.Text == "" || key.Mod&(tea.ModCtrl|tea.ModAlt|tea.ModSuper) != 0 {
		return nil
	}
	runes := []rune(top.Text)
	ins := []rune(key.Text)
	next := make([]rune, 0, len(runes)+len(ins))
	next = append(next, runes[:top.Cursor]...)
	next = append(next, ins...)
	next = append(next, runes[top.Cursor:]...)
	top.Text = string(next)
	top.Cursor += len(ins)
	top.Err = ""
	return nil
}

func samePlaylist(a, b kugou.Playlist) bool {
	if a.ID != "" && b.ID != "" {
		return a.ID == b.ID
	}
	if a.ListID != "" && b.ListID != "" {
		return a.ListID == b.ListID
	}
	return a.Name == b.Name
}

func (m *Model) onCreatePlaylistMsg(msg playlistCreateMsg) {
	if msg.err != nil {
		m.status = "新建歌单失败：" + errReason(msg.err) + " · 原列表未改动 · 可再按 n 重试"
		return
	}
	pl := msg.playlist
	if pl.Name == "" {
		pl.Name = msg.name
	}
	pl.Own = true
	if pl.ID == "" {
		pl.ID = pl.ListID
	}
	m.playlists = append(m.playlists, pl)
	m.playlistsLoaded = true
	m.clampContent(m.contentInnerHeight())
	m.status = fmt.Sprintf("已新建歌单「%s」· 共 %d 个", pl.Name, len(m.playlists))
}

func (m *Model) onDeletePlaylistMsg(msg playlistDeleteMsg) {
	if msg.err != nil {
		m.status = "删除歌单失败：" + errReason(msg.err) + " · 原列表未改动 · 可再按 d 重试"
		return
	}
	idx := -1
	for i := range m.playlists {
		if samePlaylist(m.playlists[i], msg.playlist) {
			idx = i
			break
		}
	}
	if idx >= 0 {
		m.playlists = append(m.playlists[:idx], m.playlists[idx+1:]...)
		if m.detail && samePlaylist(m.detailState.playlist, msg.playlist) {
			m.popBack()
		}
	}
	if m.contentState().sel >= len(m.playlists) {
		m.setContentState(contentState{sel: max(0, len(m.playlists)-1)})
	}
	m.clampContent(m.contentInnerHeight())
	m.status = "已删除歌单「" + msg.playlist.Name + "」· 歌单内曲目不会从曲库消失"
}

func (m *Model) onRenamePlaylistMsg(msg playlistRenameMsg) {
	if msg.err != nil {
		m.status = "重命名歌单失败：" + errReason(msg.err) + " · 名称未改动 · 可再按 r 重试"
		return
	}
	for i := range m.playlists {
		if samePlaylist(m.playlists[i], msg.playlist) {
			m.playlists[i].Name = msg.name
		}
	}
	if m.detail && samePlaylist(m.detailState.playlist, msg.playlist) {
		m.detailState.playlist.Name = msg.name
	}
	m.status = "已重命名歌单「" + msg.playlist.Name + "」为「" + msg.name + "」"
}

func (m *Model) onCollectPlaylistMsg(msg playlistCollectMsg) tea.Cmd {
	if msg.err != nil {
		if errors.Is(msg.err, kugou.ErrNotLoggedIn) {
			m.auth = authLoggedOut
			m.pushModal(newLoginModal("收藏歌单需要登录。"))
		}
		if msg.collected {
			m.status = "收藏歌单「" + msg.playlist.Name + "」失败：" + errReason(msg.err) + " · 歌单未加入，可再按 c 重试"
		} else {
			m.status = "取消收藏歌单「" + msg.playlist.Name + "」失败：" + errReason(msg.err) + " · 收藏状态未改变，可再按 c 重试"
		}
		return nil
	}
	if msg.collected {
		m.status = "已收藏歌单「" + msg.playlist.Name + "」· 下次进入我的歌单可见"
		// 收藏响应只确认结果，不返回新 listid；重新拉取列表取得权威条目。
		if m.api != nil && !m.playlistsLoading {
			return m.reloadPlaylists()
		}
		return nil
	}
	idx := -1
	for i := range m.playlists {
		if samePlaylist(m.playlists[i], msg.playlist) {
			idx = i
			break
		}
	}
	if idx >= 0 {
		m.playlists = append(m.playlists[:idx], m.playlists[idx+1:]...)
		m.clampContent(m.contentInnerHeight())
	}
	m.status = "已取消收藏歌单「" + msg.playlist.Name + "」"
	return nil
}

// playlistManageHint 返回我的歌单列表可用的管理入口提示；未接入的入口不出现。
func (m Model) playlistManageHint() string {
	var hints []string
	hints = append(hints, "Enter 打开")
	if m.playlistCreateSupported() {
		hints = append(hints, "n 新建")
	}
	if m.playlistRenameSupported() {
		hints = append(hints, "r 重命名")
	}
	if m.playlistDeleteSupported() {
		hints = append(hints, "d 删除")
	}
	if m.api != nil {
		_, collect := m.api.(playlistCollector)
		_, uncollect := m.api.(playlistUncollector)
		switch {
		case collect && uncollect:
			hints = append(hints, "c 收藏/取消收藏")
		case collect:
			hints = append(hints, "c 收藏")
		case uncollect:
			hints = append(hints, "c 取消收藏")
		}
	}
	hints = append(hints, "R 刷新")
	return strings.Join(hints, " · ")
}
