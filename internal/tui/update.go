package tui

import (
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/rinnki-L/kgo-tui/internal/kugou"
	"github.com/rinnki-L/kgo-tui/internal/player"
)

// Update 只做状态变换并返回 tea.Cmd；不做网络、磁盘、解码或等待。
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.recomputeLayout()
		m.clampNav()
		m.clampContent(m.contentInnerHeight())
		if m.immersive {
			return m, m.refreshCover(m.nowSong)
		}
		return m, nil

	case tea.ColorProfileMsg:
		// 低色深终端把频谱降级成单一主色；truecolor 保留主色→暖粉渐变。
		m.colorProfile = msg.Profile
		return m, nil

	case tickMsg:
		if msg.seq != m.tickSeq {
			return m, nil // 旧 tick 链，丢弃
		}
		m.ticking = false
		// 沉浸歌词复用帧 tick 做缓动滚动；暂停/空闲时该函数直接对齐目标。
		m.advanceLyricScroll()
		// 播放中保留最后一帧非空频谱，暂停后冻结显示。
		m.captureSpectrumFrame()
		if cmd := m.pollTrackEnd(); cmd != nil {
			return m, tea.Batch(cmd, m.ensureTick())
		}
		return m, m.ensureTick()

	case startupNoticeMsg:
		if msg.seq != m.noticeSeq || m.startupNotice == "" {
			return m, nil
		}
		m.noticeSeq++
		m.startupNotice = ""
		return m, nil

	case NoticeMsg:
		return m, m.setStartupNotice(msg.Text)

	case tea.KeyPressMsg:
		return m.handleKey(msg)

	case dailyMsg:
		return m, m.onDailyMsg(msg)

	case searchSongsMsg:
		m.onSearchSongsMsg(msg)
		return m, nil

	case searchPlaylistsMsg:
		m.onSearchPlaylistsMsg(msg)
		return m, nil

	case searchAlbumsMsg:
		m.onSearchAlbumsMsg(msg)
		return m, nil

	case searchArtistsMsg:
		m.onSearchArtistsMsg(msg)
		return m, nil

	case searchSuggestDebounceMsg:
		return m, m.onSearchSuggestDebounce(msg)

	case searchSuggestMsg:
		m.onSearchSuggestMsg(msg)
		return m, nil

	case hotSearchMsg:
		m.onHotSearchMsg(msg)
		return m, nil

	case complexSearchMsg:
		return m, m.onComplexSearchMsg(msg)

	case playResultMsg:
		return m, m.onPlayResult(msg)

	case trackEndMsg:
		return m, m.onTrackEndMsg(msg)

	case nextPrefetchMsg:
		return m, m.onNextPrefetchMsg(msg)

	case fmTuneMsg:
		return m, m.onFMTuneMsg(msg)

	case fmNextMsg:
		return m, m.onFMNextMsg(msg)

	case fmPlayMsg:
		return m, m.onFMPlayMsg(msg)

	case fmFeedbackMsg:
		return m, m.onFMFeedbackMsg(msg)

	case fmReportMsg:
		// ReportPlay 是写操作；失败不打断播放，也不自动重试。
		return m, nil

	case exploreCardsMsg:
		m.onExploreCardsMsg(msg)
		return m, nil

	case exploreTagsMsg:
		return m, m.onExploreTagsMsg(msg)

	case explorePlaylistsMsg:
		return m, m.onExplorePlaylistsMsg(msg)

	case exploreChartsMsg:
		m.onExploreChartsMsg(msg)
		return m, nil

	case chartDetailMsg:
		return m, m.onChartDetailMsg(msg)

	case chartSongsMsg:
		return m, m.onChartSongsMsg(msg)

	case artistDetailMsg:
		return m, m.onArtistDetailMsg(msg)

	case artistSongsMsg:
		return m, m.onArtistSongsMsg(msg)

	case artistAlbumsMsg:
		return m, m.onArtistAlbumsMsg(msg)

	case albumDetailMsg:
		return m, m.onAlbumDetailMsg(msg)

	case albumSongsMsg:
		return m, m.onAlbumSongsMsg(msg)

	case artistResolveMsg:
		return m, m.onArtistResolveMsg(msg)

	case lyricMsg:
		m.onLyricMsg(msg)
		return m, nil

	case coverResultMsg:
		m.onCoverMsg(msg)
		return m, nil

	case favoriteMsg:
		m.onFavoriteMsg(msg)
		return m, nil

	case playlistsMsg:
		m.onPlaylistsMsg(msg)
		return m, nil

	case playlistSongsMsg:
		return m, m.onPlaylistSongsMsg(msg)

	case playlistMetaMsg:
		m.onPlaylistMetaMsg(msg)
		return m, nil

	case addSongMsg:
		m.onAddSongMsg(msg)
		return m, nil

	case removeSongMsg:
		return m, m.onRemoveSongMsg(msg)

	case playlistSortStateMsg:
		m.onPlaylistSortStateMsg(msg)
		return m, nil

	case playlistSortMsg:
		m.onPlaylistSortMsg(msg)
		return m, nil

	case playlistCreateMsg:
		m.onCreatePlaylistMsg(msg)
		return m, nil

	case playlistDeleteMsg:
		m.onDeletePlaylistMsg(msg)
		return m, nil

	case playlistRenameMsg:
		m.onRenamePlaylistMsg(msg)
		return m, nil

	case playlistCollectMsg:
		return m, m.onCollectPlaylistMsg(msg)

	case profileMsg:
		return m, m.onProfileMsg(msg)

	case vipMsg:
		m.onVIPMsg(msg)
		return m, nil

	case avatarMsg:
		m.onAvatarMsg(msg)
		return m, nil

	case historyLoadedMsg:
		m.onHistoryLoadedMsg(msg)
		return m, nil

	case historyPersistMsg:
		m.onHistoryPersistMsg(msg)
		return m, nil

	case qrStartMsg:
		return m, m.onQRStartMsg(msg)

	case qrPollTickMsg:
		return m, m.onQRPollTickMsg(msg)

	case qrPollMsg:
		return m, m.onQRPollMsg(msg)

	case qrExportMsg:
		m.onQRExportMsg(msg)
		return m, nil

	case logoutMsg:
		return m, m.onLogoutMsg(msg)

	case accountsMsg:
		return m, m.onAccountsMsg(msg)

	case accountSwitchMsg:
		return m, m.onAccountSwitchMsg(msg)

	case accountRemoveMsg:
		return m, m.onAccountRemoveMsg(msg)

	case smsSendMsg:
		return m, m.onSMSSendMsg(msg)

	case smsLoginMsg:
		return m, m.onSMSLoginMsg(msg)

	case smsTickMsg:
		return m, m.onSMSTickMsg(msg)

	case settingsSavedMsg:
		return m, m.onSettingsSavedMsg(msg)

	case DesktopActionMsg:
		return m, m.onDesktopAction(msg)

	case volumeSavedMsg:
		m.onVolumeSavedMsg(msg)
		return m, nil

	case mouseActionMsg:
		return m.handleMouse(msg)
	}
	return m, nil
}

// 输入路由顺序：模态栈顶 > 输入框（含在模态内）> 沉浸页 > 全局键 > 数字切页 > 页面键。
func (m Model) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	k := msg.String()
	// 任意按键立即收掉一次性提示，但不改变页面状态 m.status。
	m.clearStartupNotice()
	if k == "ctrl+c" {
		return m, tea.Quit
	}

	// 1) 模态栈只处理栈顶；页面键与数字切页全部失效。
	if len(m.modals) > 0 {
		return m.handleModalKey(msg)
	}

	// 2) 沉浸播放页优先于全局键与数字切页。
	if m.immersive {
		return m.handleImmersiveKey(msg)
	}

	// 账号页的扫码轮询取消优先于退出确认：Esc/q 只停轮询。
	if m.page == PageAccount && m.qr.active && (k == "esc" || k == "q") {
		m.cancelQR()
		return m, nil
	}

	// 私人 FM 页面键：Esc/q 返回来源页，n/b/m/d/f/r/Enter 是 FM 语义。
	if m.page == PageFM {
		if cmd, handled := m.handleFMKey(k); handled {
			return m, cmd
		}
	}

	// 探索发现：Tab 切栏目、方向键二维移动、二级页自己的分页与 Tab 语义。
	if m.page == PageExplore {
		if cmd, handled := m.handleExploreKey(k); handled {
			return m, cmd
		}
	}

	// 账号页内的本地播放历史：独立内容页，Esc/h 回到资料页。
	if m.page == PageAccount && m.historyOpen {
		if cmd, handled := m.handleHistoryKey(k); handled {
			return m, cmd
		}
	}
	if m.page == PageAccount && !m.historyOpen && k == "h" && !m.qr.active && m.focus == FocusContent {
		return m, m.openHistory()
	}

	// 账号页多账号列表：方向键选择、Enter 切换、d 删除、n 新增。
	if m.accountSectionVisible() && m.focus == FocusContent {
		switch k {
		case "up", "k":
			m.moveAccountSelection(-1)
			return m, nil
		case "down", "j":
			m.moveAccountSelection(1)
			return m, nil
		case "enter":
			return m, m.activateSelectedAccount()
		case "d", "delete":
			m.requestRemoveAccount()
			return m, nil
		case "n":
			m.status = "新增账号：扫码成功后会加入账号列表 · F6 改用短信"
			return m, m.startQR()
		}
	}
	if m.page == PageAccount && !m.historyOpen && k == "h" && !m.qr.active && m.focus == FocusContent {
		return m, m.openHistory()
	}

	// 我的歌单页管理键：列表里 n 新建、d 删除、c 取消收藏、r 重命名、R 刷新；
	// 详情里 d 删除当前歌单。未接入的写接口由方法内部给出说明，不伪造按钮。
	if m.page == PagePlaylists && m.focus == FocusContent {
		if !m.detail {
			switch k {
			case "n":
				m.openCreatePlaylist()
				return m, nil
			case "d", "delete":
				m.requestDeletePlaylist()
				return m, nil
			case "c":
				return m, m.toggleCollectPlaylist()
			case "r":
				if !m.playlistsLoaded || m.playlistsErr != nil {
					return m, m.reloadPlaylists()
				}
				m.openRenamePlaylist()
				return m, nil
			case "R":
				return m, m.reloadPlaylists()
			}
		} else if k == "d" || k == "delete" {
			m.requestDeletePlaylist()
			return m, nil
		}
	}

	// 歌单详情排序：K/J 是内容区的大写快捷键，必须在全局 k/j 上下移动之前截获。
	// 只有内容区聚焦时生效；模态栈已在上面分流，输入框也不会走到这里。
	if m.inPlaylistDetail() && m.focus == FocusContent {
		switch k {
		case "K":
			return m, m.moveSelectedSong(-1)
		case "J":
			return m, m.moveSelectedSong(1)
		}
	}

	// 3) 返回栈：Esc / Backspace / q 调用同一套返回逻辑。
	if (k == "esc" || k == "backspace" || k == "q") && m.backDepth > 0 {
		m.popBack()
		m.status = "已返回" + m.page.Title()
		return m, nil
	}

	switch k {
	case "q":
		m.pushModal(newQuitModal())
		return m, nil

	case "?":
		m.pushModal(newHelpModal())
		return m, nil

	case "/":
		m.pushModal(newSearchModal())
		m.status = "搜索窗壳：Enter 提交 · Esc 关闭 · Tab 切换 · ↑/↓ 选热搜/建议"
		return m, m.startHotSearches()

	case "esc":
		if m.focus == FocusNavigation && m.layout.NavVisible {
			m.focus = FocusContent
			return m, nil
		}
		m.pushModal(newQuitModal())
		return m, nil

	case "tab":
		if m.layout.NavVisible {
			if m.focus == FocusNavigation {
				m.focus = FocusContent
			} else {
				m.focus = FocusNavigation
			}
		} else {
			m.focus = FocusContent
			m.status = "导航已收起，按 1–8 切页"
		}
		return m, nil

	case "i":
		m.immersive = true
		m.status = "沉浸播放页 · Space 暂停 · n/b 切歌 · i/Esc/q 退出"
		cmds := []tea.Cmd{m.ensureTick()}
		if cmd := m.refreshCover(m.nowSong); cmd != nil {
			cmds = append(cmds, cmd)
		}
		return m, tea.Batch(cmds...)

	case "up", "k":
		if m.focus == FocusNavigation {
			m.navIdx--
			m.clampNav()
			return m, nil
		}
		if m.page == PageSettings {
			if m.settingsCursor > 0 {
				m.settingsCursor--
			}
			return m, nil
		}
		m.moveContent(-1)
		return m, m.maybeLoadMore()
	case "down", "j":
		if m.focus == FocusNavigation {
			m.navIdx++
			m.clampNav()
			return m, nil
		}
		if m.page == PageSettings {
			if m.settingsCursor < settingsRows-1 {
				m.settingsCursor++
			}
			return m, nil
		}
		m.moveContent(1)
		return m, m.maybeLoadMore()

	case "pgup":
		m.moveContent(-12)
		return m, m.maybeLoadMore()
	case "pgdown":
		m.moveContent(12)
		return m, m.maybeLoadMore()
	case "home":
		m.moveContent(-1 << 20)
		return m, nil
	case "end":
		m.moveContent(1 << 20)
		return m, m.maybeLoadMore()

	case "enter":
		if m.focus == FocusNavigation {
			m.switchPage(Page(m.navIdx + 1))
			m.focus = FocusContent
			m.setPageStatus()
			return m, m.pageEntryCmd()
		}
		switch m.page {
		case PageDaily:
			return m, m.playSelected()
		case PageSearch:
			return m, m.activateSearchSelected()
		case PagePlaylists:
			if m.detail {
				return m, m.playSelected()
			}
			return m, m.openSelectedPlaylist()
		case PageQueue:
			return m, m.playQueueSelected()
		case PageSettings:
			return m, m.adjustSettings(1)
		case PageAccount:
			if m.auth != authLoggedIn {
				return m, m.startQR()
			}
			return m, m.reloadProfile()
		}
		m.status = "当前页没有可打开的项目"
		return m, nil

	case "left", "h":
		if m.page == PageSettings {
			if m.settingsCursor == settingsEqualizerRow {
				m.moveEqualizerBand(-1)
				return m, nil
			}
			return m, m.adjustSettings(-1)
		}
		m.seek(-10 * time.Second)
		return m, nil
	case "right":
		if m.page == PageSettings {
			if m.settingsCursor == settingsEqualizerRow {
				m.moveEqualizerBand(1)
				return m, nil
			}
			return m, m.adjustSettings(1)
		}
		m.seek(10 * time.Second)
		return m, nil
	case "l":
		if m.page == PageSettings {
			if m.settingsCursor == settingsEqualizerRow {
				m.moveEqualizerBand(1)
				return m, nil
			}
			return m, m.adjustSettings(1)
		}
		m.seek(10 * time.Second)
		return m, nil

	case "space":
		return m, m.togglePlay()
	case "+", "=":
		if m.page == PageSettings && m.settingsCursor == settingsEqualizerRow {
			return m, m.adjustEqualizerBand(1)
		}
		return m, m.adjustVolumeBy(volumeStep)
	case "-", "_":
		if m.page == PageSettings && m.settingsCursor == settingsEqualizerRow {
			return m, m.adjustEqualizerBand(-1)
		}
		return m, m.adjustVolumeBy(-volumeStep)

	case "r":
		switch m.page {
		case PageDaily:
			return m, m.reloadDaily()
		case PageSearch:
			return m, m.rerunSearch()
		case PagePlaylists:
			if m.detail {
				return m, m.reloadDetail()
			}
			return m, m.reloadPlaylists()
		case PageQueue:
			m.queueStatus()
			return m, nil
		case PageSettings:
			m.settingsEnterStatus()
			return m, nil
		case PageAccount:
			var cmds []tea.Cmd
			if m.accountsStore != nil {
				cmds = append(cmds, m.reloadAccounts())
			}
			if m.auth == authLoggedIn {
				// r 同时重试加载失败的头像与会员详情；已加载成功的图保留，避免闪烁。
				if m.avatar.err != nil {
					m.clearAvatar()
				}
				cmds = append(cmds, m.reloadProfile(), m.reloadVIP())
			} else if !m.accountSectionVisible() {
				cmds = append(cmds, m.startQR())
			}
			return m, tea.Batch(cmds...)
		}
		m.status = "当前页没有可刷新的数据 · 按 ? 查看键位"
		return m, nil
	case "c":
		if (m.page == PageSearch && m.search.kind == searchKindPlaylists) ||
			(m.page == PageExplore && m.sub == subNone && m.explore.section == explorePlaylists) {
			return m, m.toggleCollectPlaylist()
		}
		if m.page == PageDaily || m.page == PageSearch || (m.page == PagePlaylists && m.detail) ||
			(m.page == PageExplore && m.exploreHasSongList()) {
			return m, m.toggleFavorite()
		}
		m.status = "当前页没有可收藏的歌曲"
		return m, nil
	case "a":
		if m.page == PageDaily || m.page == PageSearch || m.page == PageQueue || (m.page == PagePlaylists && m.detail) ||
			(m.page == PageExplore && m.exploreHasSongList()) {
			m.insertNext()
			return m, nil
		}
		m.status = "当前页没有可插入队列的歌曲"
		return m, nil
	case "g":
		if m.page == PageQueue {
			return m, m.jumpQueueSource()
		}
		if m.page == PageDaily || m.page == PageSearch || (m.page == PagePlaylists && m.detail) ||
			(m.page == PageExplore && m.exploreHasSongList()) {
			return m, m.openArtistFromSelected()
		}
		m.status = "当前页没有可进入的歌手 · 按 / 搜索歌手名"
		return m, nil
	case "f":
		if m.page == PageQueue {
			return m, m.openQueuePlaylistPicker()
		}
		if (m.page == PagePlaylists && m.detail) || (m.page == PageExplore && m.sub == subPlaylist && m.detail) {
			m.openPlaylistPicker()
			return m, nil
		}
		m.status = "f 仅在歌单详情或播放队列把曲目加入其他歌单"
		return m, nil
	case "x", "delete":
		if m.page == PageSettings && m.settingsCursor == settingsEqualizerRow {
			return m, m.flattenEqualizer()
		}
		if m.page == PageQueue {
			return m, m.removeQueueSelected()
		}
		if m.page == PagePlaylists && m.detail {
			m.requestRemoveSong()
			return m, nil
		}
		m.status = "当前页没有可移除项 · x 仅用于播放队列与歌单详情"
		return m, nil
	case "0", "m":
		if m.page == PageSettings && m.settingsCursor == settingsEqualizerRow {
			return m, m.resetEqualizerBand()
		}
		m.status = "0/m 仅在设置页均衡器行用于复位当前段 · 按 ? 查看键位"
		return m, nil
	case "s":
		return m, m.toggleShuffleShortcut()
	case "v":
		if m.page == PageSearch {
			m.toggleSearchKind()
			return m, nil
		}
		m.status = "v 仅在搜索页切换结果类型"
		return m, nil
	case "[":
		if m.page == PageSearch {
			m.cycleSearchKind(-1)
			return m, nil
		}
		m.status = "[ 仅在搜索页反向切换结果类型"
		return m, nil
	case "]":
		if m.page == PageSearch {
			m.cycleSearchKind(1)
			return m, nil
		}
		m.status = "] 仅在搜索页切换结果类型"
		return m, nil
	case "n", "b":
		if k == "n" {
			return m, m.skipTrack(1)
		}
		return m, m.skipTrack(-1)
	case "p":
		return m, m.cycleImageProtocolSetting()
	case "e":
		if m.page == PageAccount && m.qr.active {
			return m, m.exportQR()
		}
		m.status = "e 仅在账号页扫码时导出二维码 PNG"
		return m, nil
	case "u":
		if m.page == PageAccount && m.qr.active {
			m.showQRURL()
			return m, nil
		}
		m.status = "u 仅在账号页扫码时显示登录链接"
		return m, nil
	case "f5":
		m.switchPage(PageAccount)
		m.focus = FocusContent
		if m.auth == authLoggedIn && !m.qr.active {
			m.status = "切换账号：扫码成功后将替换当前登录 · Esc 取消"
			return m, m.startQR()
		}
		return m, m.startQR()
	case "f6":
		if m.qr.active {
			m.cancelQR()
		}
		m.switchPage(PageAccount)
		m.focus = FocusContent
		m.openSMSLogin()
		if m.accountsStore != nil && !m.accounts.loaded {
			return m, m.reloadAccounts()
		}
		return m, nil
	case "f9", "L":
		m.requestLogout()
		return m, nil
	}

	// 数字切页：1–8。
	if len(k) == 1 && k >= "1" && k <= "8" {
		m.switchPage(Page(int(k[0] - '0')))
		m.focus = FocusContent
		m.setPageStatus()
		return m, m.pageEntryCmd()
	}
	return m, nil
}

// handleFMKey 处理私人 FM 页面键；返回 handled=false 的按键继续走全局层。
func (m *Model) handleFMKey(k string) (tea.Cmd, bool) {
	switch k {
	case "esc", "q":
		m.leaveFM()
		return nil, true
	case "n":
		return m.fmNext(), true
	case "b", "r":
		return m.tuneFM(), true
	case "m":
		return m.fmCycleChannel(), true
	case "d":
		return m.fmFeedback(kugou.FMActionDislike), true
	case "f":
		return m.fmFeedback(kugou.FMActionLike), true
	case "enter":
		return m.fmRetry(), true
	}
	return nil, false
}

func (m Model) handleImmersiveKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	k := msg.String()
	switch k {
	case "i", "esc", "q", "backspace":
		m.immersive = false
		m.status = "已退出沉浸播放页"
		// 回到右栏后用较小的目标尺寸重新取图，避免沉浸页大图缩到 8×4。
		return m, tea.Batch(m.ensureTick(), m.refreshCover(m.nowSong))
	case "space":
		return m, m.togglePlay()
	case "n":
		return m, m.skipTrack(1)
	case "b":
		return m, m.skipTrack(-1)
	case "left", "h":
		m.seek(-10 * time.Second)
		return m, nil
	case "right":
		m.seek(10 * time.Second)
		return m, nil
	case "l":
		return m, m.cycleLyricMode()
	case "j", "ctrl+down":
		m.adjustLyricScroll(1)
		return m, nil
	case "k", "ctrl+up":
		m.adjustLyricScroll(-1)
		return m, nil
	case "r":
		return m, tea.Batch(m.reloadLyricCmd(), m.reloadCoverCmd())
	case "p":
		return m, m.cycleImageProtocolSetting()
	case "?":
		m.pushModal(newHelpModal())
		return m, nil
	case "+", "=":
		return m, m.adjustVolumeBy(volumeStep)
	case "-", "_":
		return m, m.adjustVolumeBy(-volumeStep)
	}
	// 沉浸页里数字键退出沉浸并切页（docs/ui-ux.md §9）。
	if len(k) == 1 && k >= "1" && k <= "8" {
		m.immersive = false
		m.switchPage(Page(int(k[0] - '0')))
		m.focus = FocusContent
		m.setPageStatus()
		return m, tea.Batch(m.ensureTick(), m.refreshCover(m.nowSong))
	}
	return m, m.ensureTick()
}

func (m Model) handleModalKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	top := &m.modals[len(m.modals)-1]
	k := msg.String()

	switch top.Kind {
	case ModalHelp:
		// 帮助弹窗任意键关闭，但不把这次按键继续派发。
		m.modals = m.modals[:len(m.modals)-1]

	case ModalQuit:
		switch k {
		case "y", "Y":
			return m, tea.Quit
		case "n", "N", "esc", "q":
			m.modals = m.modals[:len(m.modals)-1]
		case "tab", "left", "right", "shift+tab":
			top.Focus ^= 1
		case "enter":
			if top.Focus == 1 {
				return m, tea.Quit
			}
			m.modals = m.modals[:len(m.modals)-1]
		}

	case ModalSearch:
		return m, m.handleSearchKey(top, msg)

	case ModalLogin:
		switch k {
		case "esc", "q", "n", "N":
			m.modals = m.modals[:len(m.modals)-1]
			m.status = "已取消 · 停留在" + m.page.Title()
		case "tab", "left", "right", "shift+tab":
			top.Focus ^= 1
		case "enter", "y", "Y":
			if top.Focus == 1 {
				m.modals = m.modals[:len(m.modals)-1]
				m.status = "已取消 · 停留在" + m.page.Title()
				break
			}
			m.modals = m.modals[:len(m.modals)-1]
			m.switchPage(PageAccount)
			m.focus = FocusContent
			return m, m.startQR()
		}

	case ModalLogout:
		switch k {
		case "y", "Y":
			return m, m.confirmLogout()
		case "n", "N", "esc", "q":
			m.modals = m.modals[:len(m.modals)-1]
			m.status = "已取消退出登录"
		case "tab", "left", "right", "shift+tab":
			top.Focus ^= 1
		case "enter":
			if top.Focus == 1 {
				return m, m.confirmLogout()
			}
			m.modals = m.modals[:len(m.modals)-1]
			m.status = "已取消退出登录"
		}

	case ModalDeleteSong:
		switch k {
		case "y", "Y":
			return m, m.confirmRemoveSong()
		case "n", "N", "esc", "q":
			m.modals = m.modals[:len(m.modals)-1]
			m.status = "已取消删除"
		case "tab", "left", "right", "shift+tab":
			top.Focus ^= 1
		case "enter":
			if top.Focus == 1 {
				return m, m.confirmRemoveSong()
			}
			m.modals = m.modals[:len(m.modals)-1]
			m.status = "已取消删除"
		}

	case ModalDeleteAccount:
		switch k {
		case "y", "Y":
			return m, m.confirmRemoveAccount(*top)
		case "n", "N", "esc", "q":
			m.modals = m.modals[:len(m.modals)-1]
			m.status = "已取消删除账号"
		case "tab", "left", "right", "shift+tab":
			top.Focus ^= 1
		case "enter":
			if top.Focus == 1 {
				return m, m.confirmRemoveAccount(*top)
			}
			m.modals = m.modals[:len(m.modals)-1]
			m.status = "已取消删除账号"
		}

	case ModalSMS:
		return m, m.handleSMSKey(msg)

	case ModalClearHistory:
		switch k {
		case "y", "Y":
			return m, m.confirmClearHistory()
		case "n", "N", "esc", "q":
			m.modals = m.modals[:len(m.modals)-1]
			m.status = "已取消清空播放历史"
		case "tab", "left", "right", "shift+tab":
			top.Focus ^= 1
		case "enter":
			if top.Focus == 1 {
				return m, m.confirmClearHistory()
			} else {
				m.modals = m.modals[:len(m.modals)-1]
				m.status = "已取消清空播放历史"
			}
		}

	case ModalPlaylistName:
		return m, m.handlePlaylistNameKey(msg)

	case ModalDeletePlaylist:
		switch k {
		case "y", "Y":
			return m, m.confirmDeletePlaylist()
		case "n", "N", "esc", "q":
			m.modals = m.modals[:len(m.modals)-1]
			m.status = "已取消删除歌单"
		case "tab", "left", "right", "shift+tab":
			top.Focus ^= 1
		case "enter":
			if top.Focus == 1 {
				return m, m.confirmDeletePlaylist()
			}
			m.modals = m.modals[:len(m.modals)-1]
			m.status = "已取消删除歌单"
		}

	case ModalPlaylistPick:
		targets := m.pickerTargets()
		switch k {
		case "esc", "q":
			m.modals = m.modals[:len(m.modals)-1]
			m.status = "已取消加入歌单"
		case "up", "k":
			if top.Picker > 0 {
				top.Picker--
			}
		case "down", "j":
			if top.Picker < len(targets)-1 {
				top.Picker++
			}
		case "enter":
			return m, m.confirmPlaylistPick()
		case "tab", "left", "right", "shift+tab":
			// 单列列表不需要按钮焦点，Tab 与方向键同语义。
			if k == "down" || k == "right" {
				if top.Picker < len(targets)-1 {
					top.Picker++
				}
			}
		}
	}
	return m, nil
}

func (m *Model) handleSearchKey(top *Modal, msg tea.KeyPressMsg) tea.Cmd {
	k := msg.String()
	switch k {
	case "esc":
		// Esc 分层：先收掉建议列表，再关闭搜索窗。
		if len(top.Hints) > 0 {
			top.Hints = nil
			top.HintSel = -1
			top.HintGen++
			return nil
		}
		m.modals = m.modals[:len(m.modals)-1]
		return nil
	case "tab":
		top.Focus = (top.Focus + 1) % 3
		return nil
	case "shift+tab":
		top.Focus = (top.Focus + 2) % 3
		return nil
	case "up":
		m.moveSearchCandidate(top, -1)
		return nil
	case "down":
		m.moveSearchCandidate(top, 1)
		return nil
	case "left":
		if top.Focus == 0 && top.Cursor > 0 {
			top.Cursor--
		}
		return nil
	case "right":
		if top.Focus == 0 && top.Cursor < len([]rune(top.Text)) {
			top.Cursor++
		}
		return nil
	case "home":
		top.Cursor = 0
		return nil
	case "end":
		top.Cursor = len([]rune(top.Text))
		return nil
	case "backspace":
		if top.Focus == 0 {
			runes := []rune(top.Text)
			if top.Cursor > 0 {
				runes = append(runes[:top.Cursor-1], runes[top.Cursor:]...)
				top.Text = string(runes)
				top.Cursor--
			}
			return m.scheduleSearchSuggest(top)
		}
		return nil
	case "ctrl+u":
		top.Text, top.Cursor = "", 0
		return m.scheduleSearchSuggest(top)
	case "enter":
		if top.Focus == 2 {
			m.modals = m.modals[:len(m.modals)-1]
			return nil
		}
		if keyword, ok := m.selectedSearchCandidate(top); ok {
			top.Text = keyword
			top.Cursor = len([]rune(keyword))
		}
		return m.submitSearchModal()
	}

	// 输入框聚焦时，可打印字符（含数字、q、?）都属于输入，不触发全局键。
	if top.Focus != 0 {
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
	return m.scheduleSearchSuggest(top)
}

// searchCandidates 返回当前弹窗可选的词：空输入用热搜，非空用输入建议。
func (m Model) searchCandidates(top *Modal) []string {
	if strings.TrimSpace(top.Text) == "" {
		return m.hotWords()
	}
	return top.Hints
}

func (m *Model) moveSearchCandidate(top *Modal, delta int) {
	if top.Focus != 0 {
		return
	}
	candidates := m.searchCandidates(top)
	if len(candidates) == 0 {
		return
	}
	var sel *int
	if strings.TrimSpace(top.Text) == "" {
		sel = &top.HotSel
	} else {
		sel = &top.HintSel
	}
	next := *sel + delta
	if *sel < 0 {
		if delta < 0 {
			next = len(candidates) - 1
		} else {
			next = 0
		}
	}
	if next < 0 {
		next = len(candidates) - 1
	}
	if next >= len(candidates) {
		next = 0
	}
	*sel = next
}

func (m Model) selectedSearchCandidate(top *Modal) (string, bool) {
	candidates := m.searchCandidates(top)
	if len(candidates) == 0 {
		return "", false
	}
	sel := top.HintSel
	if strings.TrimSpace(top.Text) == "" {
		sel = top.HotSel
	}
	if sel < 0 || sel >= len(candidates) {
		return "", false
	}
	return candidates[sel], true
}

func (m Model) handleMouse(msg mouseActionMsg) (tea.Model, tea.Cmd) {
	// 模态打开时背景命中失效，只处理栈顶弹窗按钮与右键关闭。
	if len(m.modals) > 0 {
		if msg.button == tea.MouseLeft && msg.kind == hitModalButton {
			return m, m.activateTopModal(msg.index)
		}
		if msg.button == tea.MouseRight {
			m.modals = m.modals[:len(m.modals)-1]
		}
		return m, nil
	}

	// 沉浸页覆盖四区布局：右键退出，进度条/播放键沿用统一命中表（§11）。
	if m.immersive {
		switch msg.button {
		case tea.MouseRight:
			m.immersive = false
			m.status = "已退出沉浸播放页"
			return m, tea.Batch(m.ensureTick(), m.refreshCover(m.nowSong))
		case tea.MouseWheelUp:
			return m, m.adjustVolumeBy(-volumeStep)
		case tea.MouseWheelDown:
			return m, m.adjustVolumeBy(volumeStep)
		case tea.MouseLeft:
			switch msg.kind {
			case hitProgress:
				if msg.w > 1 {
					frac := float64(msg.x-msg.x0) / float64(msg.w-1)
					frac = clamp01(frac)
					st := playerState(m.playback)
					m.seekTo(time.Duration(frac * float64(st.Duration)))
				}
			case hitPlayPause:
				return m, m.togglePlay()
			case hitLyricLine:
				if msg.index < 0 || msg.index >= len(m.lyric.lines) {
					break
				}
				cur := currentLyricIndex(m.lyric.lines, playerState(m.playback).Position)
				if msg.index == cur {
					m.status = "已在此行 · 无需跳转"
					break
				}
				m.seekTo(m.lyric.lines[msg.index].Start)
				m.status = "已跳到歌词：" + truncateText(m.lyric.lines[msg.index].Text, 18)
			case hitRightPane:
				if m.isDoubleClick(msg.x, msg.y, msg.now) {
					// 新布局封面在左栏；双击封面退出沉浸页，不改变播放状态，
					// 避免误触把正在播放的歌曲暂停。
					m.immersive = false
					m.status = "已退出沉浸播放页"
					return m, tea.Batch(m.ensureTick(), m.refreshCover(m.nowSong))
				}
			}
		}
		return m, nil
	}

	switch msg.button {
	case tea.MouseRight:
		if m.page == PageAccount && m.historyOpen {
			m.closeHistory()
			return m, nil
		}
		if m.popBack() {
			m.status = "已返回" + m.page.Title()
			return m, nil
		}
		return m, nil

	case tea.MouseWheelUp, tea.MouseWheelDown:
		dir := 1
		if msg.button == tea.MouseWheelUp {
			dir = -1
		}
		switch msg.kind {
		case hitNavItem:
			m.navIdx += dir
			m.clampNav()
		case hitContentItem:
			m.moveContent(dir * 3)
			return m, m.maybeLoadMore()
		case hitPlayPause, hitProgress, hitVolume, hitHelp:
			return m, m.adjustVolumeBy(dir * volumeStep)
		case hitRightPane:
			return m, m.adjustVolumeBy(dir * volumeStep)
		}
		return m, nil
	}

	if msg.button != tea.MouseLeft {
		return m, nil
	}

	switch msg.kind {
	case hitNavItem:
		m.switchPage(Page(msg.index + 1))
		m.focus = FocusNavigation
		m.setPageStatus()
		return m, m.pageEntryCmd()
	case hitContentItem:
		m.focus = FocusContent
		if m.listPage() {
			st := m.contentState()
			st.sel = msg.index
			m.setContentState(st)
			m.clampContent(m.contentInnerHeight())
			if m.isDoubleClick(msg.x, msg.y, msg.now) {
				switch m.page {
				case PageDaily:
					return m, m.playSelected()
				case PageSearch:
					return m, m.activateSearchSelected()
				case PagePlaylists:
					if m.detail {
						return m, m.playSelected()
					}
					return m, m.openSelectedPlaylist()
				case PageQueue:
					return m, m.playQueueSelected()
				case PageAccount:
					if m.historyOpen {
						return m, m.playSelected()
					}
				case PageExplore:
					return m, m.exploreActivate()
				}
			}
		}
	case hitRightPane:
		if m.isDoubleClick(msg.x, msg.y, msg.now) {
			m.immersive = true
			m.status = "沉浸播放页 · Space 暂停 · n/b 切歌 · i/Esc/q 退出"
			return m, tea.Batch(m.ensureTick(), m.refreshCover(m.nowSong))
		}
	case hitPlayPause:
		return m, m.togglePlay()
	case hitProgress:
		if msg.w > 1 {
			frac := float64(msg.x-msg.x0) / float64(msg.w-1)
			if frac < 0 {
				frac = 0
			}
			if frac > 1 {
				frac = 1
			}
			st := playerState(m.playback)
			m.seekTo(time.Duration(frac * float64(st.Duration)))
		}
	case hitVolume:
		if msg.w > 0 {
			frac := float64(msg.x-msg.x0) / float64(msg.w)
			if frac < 0 {
				frac = 0
			}
			if frac > 1 {
				frac = 1
			}
			return m, m.setVolumeFraction(frac)
		}
	case hitHelp:
		m.pushModal(newHelpModal())
	}
	return m, nil
}

// isDoubleClick 报告本次点击是否与上一次同坐标且间隔 ≤420ms。
func (m *Model) isDoubleClick(x, y int, now time.Time) bool {
	double := x == m.lastClickX && y == m.lastClickY &&
		!m.lastClickAt.IsZero() && now.Sub(m.lastClickAt) <= 420*time.Millisecond
	m.lastClickX, m.lastClickY, m.lastClickAt = x, y, now
	return double
}

func (m *Model) moveContent(delta int) {
	if !m.listPage() {
		return
	}
	st := m.contentState()
	st.sel += delta
	m.setContentState(st)
	m.clampContent(m.contentInnerHeight())
}

func (m *Model) togglePlay() tea.Cmd {
	if m.playback == nil {
		m.status = "未装配播放器 · 按 1–8 切页"
		return nil
	}
	st := m.playback.State()
	if st.Status == player.StatusPlaying {
		m.captureSpectrumFrame()
		_ = m.playback.Pause()
		m.status = "已暂停 · Space 继续"
		m.publishDesktop()
		return m.ensureTick()
	}
	// FM 起播失败后 Space 重试当前推荐，而不是去碰旧的播放队列。
	if m.page == PageFM && m.fm.active && m.fm.hasCurrent && m.nowPlaying == "" {
		return m.fmStartPlay(m.fm.current)
	}
	// 队列指针停在待播项（如移除当前项后）：Space 从该曲目重新起播，
	// 而不是恢复已经失效的旧音频。
	if m.nowPlaying == "" && m.queue != nil {
		if _, ok := m.queue.Current(); ok {
			return m.playQueueCurrent()
		}
	}
	_ = m.playback.Play()
	m.status = "继续播放 · Space 暂停"
	m.publishDesktop()
	return m.ensureTick()
}

func (m *Model) seek(d time.Duration) {
	if m.playback == nil {
		return
	}
	st := m.playback.State()
	pos := st.Position + d
	_ = m.playback.Seek(pos)
	m.markDesktopSeek(pos)
	m.status = "跳转到 " + fmtTime(pos)
}

func (m *Model) seekTo(pos time.Duration) {
	if m.playback == nil {
		return
	}
	_ = m.playback.Seek(pos)
	m.markDesktopSeek(pos)
	m.status = "跳转到 " + fmtTime(pos)
}

// submitSearchModal 从栈顶搜索弹窗提交；空关键词留在弹窗内。
func (m *Model) submitSearchModal() tea.Cmd {
	if len(m.modals) == 0 {
		return nil
	}
	top := m.modals[len(m.modals)-1]
	q := strings.TrimSpace(top.Text)
	if q == "" {
		m.status = "请输入搜索关键词"
		return nil
	}
	m.searchQuery = q
	m.modals = m.modals[:len(m.modals)-1]
	m.switchPage(PageSearch)
	m.focus = FocusContent
	return m.submitSearch()
}

// activateTopModal 处理弹窗按钮（键盘 Enter 与鼠标左键共用同一套结果）。
// button：0 左按钮，1 右按钮。
func (m *Model) activateTopModal(button int) tea.Cmd {
	if len(m.modals) == 0 {
		return nil
	}
	mod := m.modals[len(m.modals)-1]
	switch mod.Kind {
	case ModalQuit:
		m.modals = m.modals[:len(m.modals)-1]
		if button == 1 {
			return tea.Quit
		}
		m.status = "已取消退出"
	case ModalSearch:
		if button == 1 {
			m.modals = m.modals[:len(m.modals)-1]
			return nil
		}
		return m.submitSearchModal()
	case ModalLogin:
		m.modals = m.modals[:len(m.modals)-1]
		if button == 0 {
			m.switchPage(PageAccount)
			m.focus = FocusContent
			return m.startQR()
		}
		m.status = "已取消 · 停留在" + m.page.Title()
	case ModalLogout:
		if button == 1 {
			return m.confirmLogout()
		}
		m.modals = m.modals[:len(m.modals)-1]
		m.status = "已取消退出登录"
	case ModalDeleteSong:
		if button == 1 {
			return m.confirmRemoveSong()
		}
		m.modals = m.modals[:len(m.modals)-1]
		m.status = "已取消删除"
	case ModalClearHistory:
		if button == 1 {
			return m.confirmClearHistory()
		} else {
			m.modals = m.modals[:len(m.modals)-1]
			m.status = "已取消清空播放历史"
		}
	case ModalPlaylistName:
		// 输入弹窗没有按钮行，鼠标点击只取消。
		m.modals = m.modals[:len(m.modals)-1]
		m.status = "已取消"
		return nil
	case ModalDeletePlaylist:
		if button == 1 {
			return m.confirmDeletePlaylist()
		}
		m.modals = m.modals[:len(m.modals)-1]
		m.status = "已取消删除歌单"
	case ModalDeleteAccount:
		if button == 1 {
			return m.confirmRemoveAccount(mod)
		}
		m.modals = m.modals[:len(m.modals)-1]
		m.status = "已取消删除账号"
	case ModalPlaylistPick:
		if button == 1 {
			m.modals = m.modals[:len(m.modals)-1]
			m.status = "已取消加入歌单"
			return nil
		}
		return m.confirmPlaylistPick()
	}
	return nil
}

func newQuitModal() Modal {
	// 破坏性操作默认焦点在「取消」（docs/ui-ux.md §7.6）。
	return Modal{Kind: ModalQuit, Title: "退出 kgo-tui", Focus: 0}
}

func newHelpModal() Modal {
	return Modal{Kind: ModalHelp, Title: "快捷键"}
}

func newSearchModal() Modal {
	return Modal{Kind: ModalSearch, Title: "搜索", HintSel: -1, HotSel: -1}
}

// newLoginModal 是未登录点播/收藏时的引导；取消后停在原页面并保留选中项。
func newLoginModal(text string) Modal {
	return Modal{Kind: ModalLogin, Title: "需要登录", Text: text, Focus: 0}
}

func (m *Model) pushModal(mod Modal) {
	m.modals = append(m.modals, mod)
}

func (m *Model) clampNav() {
	if m.navIdx < 0 {
		m.navIdx = 0
	}
	if m.navIdx > 7 {
		m.navIdx = 7
	}
	if !m.layout.NavVisible {
		m.focus = FocusContent
	}
}
