# Phase 2 质量门禁与验收报告

- 代码基线：`686d25d test(tui): 补充窄屏 View 每帧分配基准`（phase 2 业务代码冻结点）
- 文档基线：`b895656 docs: 更新 View 渲染优化落地现状`（验收期间另一代理提交，仅 docs/README）
- 验证环境：Linux x86_64（i5-1240P）、Go 1.27.4、`GOPROXY=https://goproxy.cn,direct`；本机有 `dbus-daemon`、`makepkg`、`fakeroot`
- 验证范围：只读验证与报告，不修改 `cmd/`、`internal/` 业务代码；未 push
- 数据脱敏：使用全新 XDG 目录；无真实账号、token、cookie、手机号写入本报告
- 结论：**工程门禁全绿，无 P0/P1**。phase 2 自动化验收项全部有测试覆盖并通过；发现 2 个 P2（FM 跨模式切歌、设置错误回显原文）与若干 P3。依赖真实账号/声卡/桌面的项已单列，不能用自动化结果代替。

## 1. 全量门禁

命令在仓库根目录执行。首轮与计时复跑结果一致（均 rc=0），下表为计时复跑：

| 门禁 | 命令 | 结果 | 耗时 |
| --- | --- | --- | --- |
| 构建 | `go build ./...` | rc=0，无输出 | 1.403s |
| 单测 | `go test ./... -count=1` | rc=0，10 包 `ok`，`internal/kugou/fake` 无测试文件 | 10.984s |
| 竞态 | `go test ./... -race -count=1` | rc=0，全部包 `ok` | 15.419s |
| flaky 探测 | `go test ./... -count=3` | rc=0，无失败/重试 | 29.829s |
| vet | `go vet ./...` | rc=0，无输出 | 0.122s |
| 格式 | `gofmt -l .` | rc=0，空输出 | 0.038s |

原始输出摘要：

```text
build rc=0
test1 rc=0   cmd/audio/config/desktop/history/imagecache/kugou/player/theme/tui 均 ok
race  rc=0   cmd/audio/config/desktop/history/imagecache/kugou/player/theme/tui 均 ok
test3 rc=0   无 FAIL、无 panic
vet   rc=0   空
gofmt rc=0   空
```

`-race` 覆盖桌面（D-Bus/通知）、历史、多账号、EQ、TUI；`-count=3` 未见 flaky。本机存在 `dbus-daemon`，MPRIS/通知集成测试实际执行而非跳过：

```text
=== RUN   TestMPRISEndToEnd                         --- PASS (0.46s)
=== RUN   TestNotifierAgainstMockService            --- PASS (0.31s)
=== RUN   TestDesktopNextPrevThroughPrivateBus
    desktop_dbus_test.go:158: 私有 D-Bus Next 后队列当前项 = b
    desktop_dbus_test.go:161: 私有 D-Bus Previous 后队列当前项 = a
--- PASS (0.01s)
```

## 2. 性能实测

命令：`./scripts/perf.sh`（脚本当前已同时跑宽屏/窄屏/沉浸三组 View 基准）。两次独立运行，数字未编造。

| 项 | 本次实测 | v1（`dc49aba`） | 判定 |
| --- | --- | --- | --- |
| 启动到首块输出（120×40，全新 XDG） | 0.1037s / 0.0889s；独立伪终端冒烟 0.0613s | 0.0525s（另 0.0415/0.0613） | 通过：网络/声卡未阻塞首帧；较 v1 略慢，未设硬预算 |
| 稳态 RSS（启动后 1s） | 34,704 kB / 27,732 kB | 31,644 kB（另 25,108/23,068） | 记录：与 v1 同量级，phase 2 桌面/账号模块带来的增量约 0–3 MB |
| 线程数（空闲） | 14 / 15 | 15 | 记录 |
| 空闲 CPU（5s 均值） | 0.040s / 5s = 0.8% 单核（两次一致） | 0.070s / 5s = 1.4% | 通过：v1 的 P3 已改善 |
| 二进制体积 | 20,102,248 B（约 19.2 MiB，`perf.sh` 未 strip）；`PKGBUILD -s -w` 产物 14,371,536 B | 15,441,088 B（约 14.7 MiB） | 记录：未 strip 体积增加约 4.7 MiB，主要来自桌面 D-Bus/通知依赖；打包 strip 后约 13.7 MiB |
| View 120×40 普通布局 | 107.4µs/op、47,724 B/op、273 allocs/op（第二次 102.9µs） | 1.044ms/op、184,127 B/op、1,778 allocs/op | 通过：v1 P2 已修复；时间约 -90%，分配约 -74% |
| View 60×24 窄屏 | 55.9µs/op、9,433 B/op、62 allocs/op | 未测 | 通过：窄屏未因宽屏优化退化 |
| View 120×40 沉浸页 | 84.5µs/op、24,872 B/op、132 allocs/op（第二次 119.3µs） | 128µs/op、26,310 B/op、193 allocs/op | 通过 |
| 频谱分析单次 | 129.5µs / 120.3µs，**0 allocs/op** | 68.0–111.8µs，0 allocs | 通过 |
| 频谱刷新率 | 34ms → 29.41fps；空闲无新样本时 ticker 挂起 | 33ms → 30.30fps 且空闲常驻 | 通过：v1 P3 已修复 |
| 封面缓存命中 | 341.6ns/op、176 B/op、2 allocs/op（第二次 548.7ns） | 364ns（359–467ns） | 记录：仍在 v1 噪声区间附近；第二次偏高，建议文档保留区间而非单值 |

性能结论：v1 的 P2（普通布局每帧分配）与 P3（频谱空闲常驻/30.3fps）均已关闭；窄屏基准已补。启动首帧、RSS、二进制体积无硬预算，按实际记录。

## 3. Phase 2 验收表

分类：**通过** = 当前 HEAD 有自动化测试且本次门禁通过；**需真机** = 依赖真实账号/短信/声卡/桌面服务，本机不能伪造；**部分** = 自动化通过但存在跨模式缺陷。

| 验收项 | 结论 | 依据测试 / 证据 |
| --- | --- | --- |
| 私人 FM 页：进入调频起播、喜欢/不喜欢上报后切歌、换一批、频道切换、自然播完只推进一次、未登录/空/失败有下一步 | **通过**（自动化）；真实推荐/上报曾由 `reports/phase2-smoke.md` 实网验证 | `TestFMEntryTunesAndStartsPlayback`、`TestFMLikeDislikeReportsThenSwitches`、`TestFMFeedbackFailureStillSwitches`、`TestFMBatchAndChannel`、`TestFMNaturalEndAdvancesOnceWithHistory`、`TestFMNotLoggedInGuidesLogin`、`TestFMStates`、`TestFMLeaveReturnsToSource` |
| 探索发现三栏目（综合/歌单广场/榜单）与歌单、榜单、歌手、专辑二级页；分区独立降级；返回保位 | **通过** | `TestExploreThreeSectionsAndCardPlay`、`TestExploreSectionDegradeIsIndependent`、`TestExplorePlaylistOpensAndReturnsToCard`、`TestChartDetailPaginationPlayAndBack`、`TestArtistTabsSortAlbumAndBack`、`TestExplorePlaylistTagSwitchAndPagination`、`TestExplorePageNoFakeData`；协议侧 `TestChartsFlattenChildren`、`TestArtistDetail`、`TestAlbumDetail`、`TestPlaylistTagsFlattensChildren` |
| 搜索建议 / 热搜 / 四类结果（歌曲/歌单/专辑/歌手）、专辑与歌手分页与二级页、`Esc` 分层、综合搜索失败回退 | **通过** | `TestSearchFourKindsAndOpenAlbum`、`TestSearchAlbumArtistPagination`、`TestSearchHotWordsAndSuggestDebounce`、`TestSearchModalEscLayersHints`、`TestComplexSearchFallback`、`TestComplexSearchSuccessShowsFourKinds`；协议侧 `TestSearchSuggest`、`TestHotSearches`、`TestSearchAlbums`、`TestSearchArtists`、`TestComplexSearch` |
| 本地播放历史按账号持久化：启动载入、起播写入、切换账号载入各自文件、清空只删当前账号、退出回匿名、损坏/写失败退回内存 | **通过** | `TestHistoryLoadsActiveAccountAtStartup`、`TestHistoryWritesOnPlayback`、`TestHistoryPlaybackWritesActiveAccountFile`、`TestHistorySwitchAccountLoadsOwnFile`、`TestHistoryClearDeletesFile`、`TestHistoryLogoutSwitchesToAnonymous`、`TestHistoryCorruptFallsBackToMemory`、`TestHistoryWriteFailureKeepsMemoryAndWarns`；存储层 `TestUserStoreIsolatesAccounts`、`TestAddCap30`、`TestPermissions` |
| 多账号列表 / 切换 / 删除：列表摘要、切换失败保留原账号、删除需确认、删除当前账号回未登录 | **通过**（自动化）；跨真实账号会话仍建议真机复核 | `TestAccountListShowsSavedAccounts`、`TestAccountSwitchReloadsAndClearsSessionState`、`TestAccountSwitchFailureKeepsOriginalState`、`TestAccountDeleteNeedsConfirmation`、`TestDeleteCurrentAccountExplainsAndLogsOut`；装配侧 `TestAccountSwitcherLoadsTargetSession`、`TestAssemblePrefersActiveAccountSession`；存储侧 `TestAccountStoreSwitchMirrorsLegacySession`、`TestAccountStoreRemove` |
| 短信验证码登录：手机号校验、60 秒倒计时、验证码校验、模态按键不触发全局键、错误中文文案 | **通过**（自动化）；真实短信到达/限流 **需真机** | `TestSMSLoginValidationAndCountdown`、`TestSMSLoginValidationAndSuccess`、`TestSMSErrorMessagesAndStateKept`、`TestSMSModalKeysAreInputNotGlobal`；协议侧 `TestSendSMSCodeRequest`、`TestLoginSMSRequestAndSession`、`TestAccountSMSLoginPersistsSession` |
| 10 段均衡器：调整即应用并持久化、越界夹取、复位/全平、播放器不支持时提示 | **通过**（自动化）；听感 **需真机**声卡 | `TestEqualizerAdjustPersistsAndApplies`、`TestEqualizerClampResetAndFlatten`、`TestEqualizerUnsupportedPlayerWarns`、`TestEqualizerDefaultFlat`、`TestEqualizerRoundTrip`、`TestAssembleRestoresEqualizer`；播放层 `TestEqualizerBandGain`、`TestEqualizerWhiteNoiseBoost`、`TestEqualizerCPUBudget` |
| VIP 详情（只读）：会员/类型/到期展示、失败重试、接口缺席回落资料字段 | **通过**（自动化）；真实 VIP 账号 **需真机** | `TestAccountVIPStates`、`TestAccountVIPErrorRetry`、`TestAccountVIPUnsupportedKeepsProfileType`；协议侧 `TestUnionVIPMapsSVIPAndRequest`、`TestUnionVIPAcceptsBusiVIPListAndTVIP`、`TestUnionVIPRequiresLogin` |
| MPRIS 媒体控制与上一首/下一首、定位、音量、随机 | **部分**：队列播放路径通过（私有 D-Bus 实跑）；FM 播放中 Next/Prev 失败（缺陷 P2-1）；真实 KDE/GNOME/蓝牙 **需真机** | `TestMPRISEndToEnd`、`TestDesktopNextPrevThroughPrivateBus`、`TestDesktopActionsChangePlaybackAndQueue`、`TestDesktopRequestMapping`、`TestStartWithoutBus` |
| 桌面通知：错误仅在跃迁到 Error 时发一次；切歌通知仅开关开启时发；默认错误开、切歌关 | **通过**（自动化 mock D-Bus）；真实通知服务 **需真机** | `TestNotifyPlaybackOnlyOnErrorTransition`、`TestPublishNotifiesTrackChangeOnlyWhenEnabled`、`TestDefaultNotificationConfig`、`TestLoadNotificationConfig`、`TestNotifierAgainstMockService`、`TestStartNotifierWithoutBus` |
| PKGBUILD 模板：语法可解析、`build()/check()/package()` 可用、包内容不含用户数据 | **通过（模板级）**；真实 tag/sha256、干净 chroot、AUR 提交未做 | `bash -n` rc=0；`makepkg --printsrcinfo` rc=0；用本地等价 tarball 执行 `makepkg -f --nodeps` 成功，`check()` 全部包 `ok`；包内仅 `usr/bin/kgo-tui`、LICENSE、README、install.md，无 session/device/日志/缓存 |

## 4. 边界确认

| 边界 | 结论 | 证据 |
| --- | --- | --- |
| 探索 `3104` 频道入口按用户决定不做 | **通过** | `internal/kugou/explore.go:458` 仅请求频道子接口，解析只收歌曲，频道项被跳过；UI 无频道入口；`docs/features.md:145,306`、`docs/ui-ux.md:307` 均写明不做；`TestExplorePageNoFakeData` 断言无假数据 |
| 综合搜索默认关闭 | **通过** | `internal/tui/model.go:203` 仅 `WithComplexSearch(true)` 开启；`cmd/` 未调用该选项；相关测试显式传 `true`；失败自动回退分类搜索（`TestComplexSearchFallback`） |
| `/v6/priv_url` 加密条目不可直接播放已文档化 | **通过** | `docs/kugou-api.md:159,212,238` 明确“只回加密条目、仅用于查档位、播放走 `/v5/url`”；`reports/phase2-smoke.md` 8 首×4 档实网结论；代码仅用于可用性判断 |
| 托盘与自更新不做 | **通过** | 仓库无托盘/自更新实现代码；`docs/desktop-integration.md:74-75`、`docs/architecture.md:22` 明确不做；仅评估文档保留 |

## 5. 缺陷清单（按严重度）

**P0：无。P1：无。**

### P2-1 — FM 播放中，沉浸页 `n`/`b` 与桌面 Next/Prev 走到旧队列，而不是 FM 游标

- 位置：`internal/tui/pages.go:793`（`skipTrack` 只看 `queue`）；调用点 `internal/tui/update.go:678-681`（沉浸页）、`internal/tui/desktop.go:153-155`（MPRIS/桌面动作）；全局 `n/b` 在 `internal/tui/update.go:593-595` 同样只走队列。
- 复现（已用临时探针实测，探针随后删除）：
  1. 按 `2` 进入私人 FM，自动起播首曲（`nowPlaying=fm-hash-0`）；
  2. 按 `i` 进入沉浸页，按 `n`；
  3. 状态栏显示 `队列为空 · 先去每日推荐按 Enter 播放`，`PersonalFM` 请求次数仍为 1，FM 未切歌。
- 同样在 FM 播放中发送 `DesktopActionMsg{Kind: DesktopNext}`，状态相同；若此前存在旧队列，会切到旧队列曲目，破坏 FM 模式。
- 影响：phase 2 两个能力（FM、MPRIS）交叉路径不可用；FM 页内 `n` 正常，离开 FM 页/进入沉浸页后语义变化，用户无法预期。注意：`docs/desktop-integration.md:125` 与 `docs/ui-ux.md:231` 当前把全局 `n/b` 定义成“队列顺序”，MPRIS 也注明复用该路径；因此这是**规格未覆盖 FM 模式的缺口**，不完全是实现偏离文档。但 FM 是 phase 2 已交付能力，进入沉浸页或按媒体键后只能操作旧队列，仍应按 P2 修复或明确写入限制。
- 建议：`skipTrack` 或调用层在 `fm.active && fm.current.Hash == nowPlaying` 时改走 `fmNext()`；上一首在 FM 无历史曲目时应提示而非操作旧队列。同步更新 `docs/ui-ux.md` 与 `docs/desktop-integration.md`，补对应测试。

### P2-2 — 设置保存/读取失败把原始 `err.Error()` 直接上屏

- 位置：`internal/tui/settings.go:386-387`（保存失败）、`internal/tui/settings.go:423`（读取失败）。
- 复现：`TestSettingsSaveFailureVisible` 注入 `errors.New("disk full")`，断言状态栏包含 `disk full`（`internal/tui/settings_test.go:159-171`）；真实磁盘满/权限错误会把英文系统错误与路径带进界面。
- 影响：违反 `docs/features.md` §7「兜底固定中文‘请求失败’，不把 `err.Error()` 原样上屏，技术细节只进脱敏日志」；其余页面已统一使用 `errReason`，设置页是遗漏点。
- 建议：改为固定中文「设置保存失败，请检查配置目录权限」+ 可展开详情/日志；读取失败同理。更新测试断言，不再要求回显 `disk full`。

### P3-1 — 短信多账号错误文案泄露内部 Go 方法名

- 位置：`internal/tui/accounts.go:604`。
- 文案：`该手机号关联多个账号 · 请选择已有账号登录，或用 LoginSMSWithUser 指定账号`。
- 问题：`LoginSMSWithUser` 是内部方法，终端里没有对应操作；用户无法执行。触发条件为该手机号关联多个账号（协议返回 `ErrPhoneMultiAccount`）。
- 建议：改为「请选择已有账号登录，或改用扫码登录」。

### P3-2 — 沉浸页状态仍写「壳层」

- 位置：`internal/tui/update.go:356`、`internal/tui/update.go:1116`。
- 文案：`沉浸播放页（壳层）· i / Esc / q 退出`。沉浸页已接入真实曲目、封面、歌词、频谱，不再是小壳层；对用户是过时信息。
- 建议：改为「沉浸播放页 · Space 暂停 · n/b 切歌 · i/Esc 退出」等实际键位。

### P3-3 — README 对 View 渲染优化自相矛盾

- 位置：`README.md:95` 写「已有样式/边框缓存与逐行拼接的提交，仍会继续调整」；`README.md:250` 未实现列表仍写「View 渲染优化进行中，尚未落地」。
- 证据：代码 `f1f1c70` 已落地缓存与逐行拼接，本次基准显示普通布局从 1.044ms/184KB 降到约 103–107µs/47.7KB；`docs/features.md:249` 已改为「进行中，已有提交」，仅 README:250 未同步。
- 建议：删除「尚未落地」，统一为「已落地样式/边框缓存与逐行拼接，仍会继续优化」。

### P3-4 — 安装文档称发布物为“静态 Go 二进制”，实际动态链接 libc

- 位置：`docs/install.md:61`（“静态 Go 二进制可直接运行”）；`README.md:122` 的“静态链接风格”表述较含糊。
- 证据：`CGO_ENABLED=0 go build` 产物 `ldd` 显示依赖 `libc.so.6`、`libdl.so.2`、`libpthread.so.0`（`purego/internal/fakecgo` 路径）；PKGBUILD 产物同样为 dynamic ELF。功能不受影响（Arch base 有 glibc），但“静态”不准确。
- 建议：改为「单文件、无外部进程；动态链接 libc，运行期动态加载 ALSA/Pulse 库」，或明确仅保证单文件分发而非静态链接。

### P3-5 — 综合搜索代码注释与文档漂移

- 位置：`internal/tui/model.go:200-202` 仍写「综合搜索端点尚未列入 docs 端点表」。
- 证据：`docs/kugou-api.md` 已列 `/v6/search/complex` 并记录实网 `status=1`；默认关闭的理由应改为“产品决定默认关闭/待确认分页口径”，而非“未列入文档”。
- 建议：同步注释，避免后续代理误判。

### P3-6 — 账号切换在极端失败路径下可能已改激活指针但未切数据层

- 位置：`cmd/kgo-tui/api.go:199-217` 先 `store.Switch(userID)`（会写 `accounts.json` 激活指针与旧 session 镜像），随后才 `kugou.NewAccount` 加载会话；后两步失败时直接返回错误，未回滚激活指针。
- 触发条件：`LoadSession` 成功但 `NewAccount` 再读失败（文件在两步之间被删/损坏、配置校验失败）。日常难触发；TUI 会提示「已保留原账号」，但磁盘上的激活账号已指向目标，重启后行为不一致。
- 建议：先加载新 Account 成功后再写激活指针，或失败时回滚 `store.Switch`；补故障注入测试。

### 观察项（不计缺陷）

- 封面缓存第二次基准 548.7ns 高于文档 `~0.32–0.37µs`，第一次 341.6ns 正常，仍为 176 B/2 allocs；属测量波动，建议文档写区间并复测。
- 启动首帧 0.0613–0.1037s，较 v1 0.0525s 略慢但无预算；网络/音频未阻塞首帧。
- 未 strip 二进制 20.1MB、RSS 27.7–34.7MB，较 v1 增长，未设硬预算；PKGBUILD strip 后 14.37MB。

## 6. 仍需真机 / 真实账号确认

1. 私人 FM 与探索的真实推荐、喜欢/不喜欢上报对后续推荐的影响（本机无真实登录态；`reports/phase2-smoke.md` 已做只读实网冒烟）。
2. 短信登录的真实短信到达、60 秒限流、同手机号多账号关联。
3. VIP 详情在真实会员/非会员/过期账号上的字段与到期日。
4. 10 段 EQ 在真实声卡（oto/ALSA/PipeWire-Pulse）下的即时听感与重启恢复。
5. MPRIS 在 KDE/GNOME/蓝牙 AVRCP 真实会话中的媒体键、Seek、音量与随机；本次只在私有 D-Bus 验证。
6. 桌面通知在真实通知服务上的展示、默认开关与切歌开关。
7. PKGBUILD 发布前：创建真实 tag、替换 `pkgver`/tarball URL/`sha256sums`，在干净 chroot 执行 `makepkg`、`namcap`，再决定是否提交 AUR。

## 7. 证据与复现

- 门禁日志与计时：`/tmp/opencode/phase2-gate/timed.txt`、`timed-*.log`、`time-*.txt`
- 性能原始输出：`/tmp/opencode/phase2-gate/perf.log`、`perf2.log`
- 启动冒烟：`/tmp/opencode/phase2-gate/smoke.py` 输出 `first_chunk_s=0.0613`、`已登录=False`、`未登录=True`、`exit_code=0`；首屏显示「需要登录后才能使用 / 登录后自动加载每日推荐」，匿名每日推荐不误标登录态（v1 P1 已关闭）。
- PKGBUILD 验证目录：`/tmp/opencode/pkgcheck`（本地等价 tarball，`makepkg -f --nodeps` rc=0；包 4.9 MiB，`check()` 全绿）
- 代码基线：`686d25d`；文档基线：`b895656`；验证期间工作区干净，未修改业务代码。
- 报告文件：`reports/phase2-acceptance.md`