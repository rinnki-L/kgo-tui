# v1 质量门禁与验收报告

- 首轮目标：`f24da3a feat(tui): 播放队列、沉浸页、歌词封面与频谱接入真实状态`。
- 最终交付：`dc49aba chore(qa): 加严 CI 门禁并提交 v1 质量验收报告`（包含并发代理的 `d3c48a8` 签名盐修复与 `b8ff3e5` 封面/启动提示）。
- 验证方式：先在独立 worktree 验证 `f24da3a`，再在 `/tmp/kgo-gate-final`（detached HEAD = `dc49aba`）复跑全部门禁并做伪终端启动复测，避免工作区中未提交改动污染结果。
- 环境：Linux x86_64，Go 1.27.4，i5-1240P，`GOPROXY=https://goproxy.cn,direct`，无真实酷狗账号、无真实声卡验收。
- 结论：`f24da3a` 上工程门禁全绿但默认启动存在 P0 缺陷（缺签名盐）；该缺陷已由 `d3c48a8` 修复，`dc49aba` 复测门禁全绿。最终提交仍有一个高优先级登录态误判（匿名每日推荐被当成已登录）及文档漂移、限流文案丢失等问题，详见缺陷清单。

## 1. 全量门禁原始结果

| 门禁 | 命令 | 结果 | 耗时 |
| --- | --- | --- | --- |
| 构建 | `go build ./...` | rc=0 | f24da3a 1.078s / dc49aba 1.347s |
| 单测 | `go test ./... -count=1` | rc=0 | f24da3a 5.517s / dc49aba 5.909s |
| 竞态 | `go test ./... -race -count=1` | rc=0 | f24da3a 10.497s / dc49aba 10.404s |
| flaky 探测 | `go test ./... -count=3` | rc=0 | f24da3a 13.929s / dc49aba 14.811s |
| vet | `go vet ./...` | rc=0 | <0.1s |
| 格式 | `gofmt -l .` | 空输出 | — |

`dc49aba` 的原始输出：`build rc=0`、`test1 rc=0`、`race rc=0`、`test3 rc=0`、`vet rc=0`、`gofmt` 空。

`-count=3` 各包均通过；未观察到失败或重试。`-race` 覆盖 cmd/audio/config/imagecache/kugou/player/theme/tui 全部包。

## 2. 性能预算实测

命令：`./scripts/perf.sh`（新增，见提交）。数字来自上述提交的同一台机器，未编造。

| 项 | 实测 | 预算/说明 | 判定 |
| --- | --- | --- | --- |
| 启动到首帧（120×40，伪终端，无会话） | dc49aba 0.0525s（f24da3a 0.0446s；另两次 0.0415/0.0613s） | 网络/声卡不阻塞首帧 | 通过 |
| 稳态 RSS（启动后 1s） | dc49aba 31,644 kB（f24da3a 26,416 kB；另两次 25,108/23,068） | 待实测，不编数字 | 记录 |
| 线程数（空闲） | dc49aba 15（f24da3a 12–13） | — | 记录 |
| 空闲 CPU（5s 均值） | dc49aba 0.070s / 5s = 1.4% 单核（f24da3a 1.2%） | 空闲 tick 应停止 | 偏高，见缺陷 P3 |
| 二进制体积 | dc49aba 15,441,088 B（约 14.7 MiB） | 待实测 | 记录 |
| View 每帧（120×40 普通布局，空闲） | dc49aba 1.044ms/op，184,127 B/op，1778 allocs/op | View 不分配大对象 | 偏高，见缺陷 P2 |
| View 每帧（120×40 沉浸页） | dc49aba 128µs/op，26,310 B/op，193 allocs/op | 60ms 帧节奏 | 通过 |
| 频谱分析单次 | 68.0–111.8µs，0 allocs/op | 每 33ms 一次 | 通过（约 0.2–0.3% 单核） |
| 频谱刷新率 | 33ms → 30.30fps | ≤30fps | 轻微越界，见缺陷 P3 |
| 封面缓存命中 | dc49aba 364ns/op（f24da3a 359–467ns），176 B/op，2 allocs/op | ~0.32µs/op | 轻微超预算，见缺陷 P3 |

## 3. 并发与泄漏

- `player.Engine.Close`：`TestEngineCloseIdempotentStopsGoroutines` 断言关闭后 `wg.Wait()` 2s 内返回、二次 Close 幂等、关闭后 Position/State/Spectrum 可用。
- 后台刷新/装配退出：`TestCloseIsIdempotentAndOrdered`、`TestCloseCancelsBackgroundRefresh` 断言刷新 WG 退出、关闭顺序与幂等。
- tick 链：新增 `internal/tui/gate_test.go` 的 `TestEnsureTickStartsExactlyOneChain`（重复 `ensureTick` 不叠加、旧 seq 丢弃、当前 tick 继续调度）与 `TestEnsureTickStopsForPausedAtZero`（暂停且位置 0 不发 tick）。
- 未引入 goleak 依赖；以上 WaitGroup/单链断言为“等价断言”。`go test -race` 全量通过。

## 4. 缺陷清单（按严重度）

### P0 — 默认启动无签名盐（f24da3a 已修复于 d3c48a8，保留记录）

- 位置：`cmd/kgo-tui/assemble.go:171-176`（`f24da3a`）
- 复现：不设置 `KGO_SIGN_SALT/KGO_WEB_SALT/KGO_SIGN_KEY_SALT`，在 `f24da3a` 上伪终端启动，首屏状态栏出现：
  `加载每日推荐失败：kugou: android 签名缺少盐值配置 · 按 r 重试`
- 期望：未登录首屏不显示内部实现错误；缺盐应作为装配警告，不向界面抛出。
- 修复：`d3c48a8 feat(kugou): 内嵌概念版 lite 默认签名盐` 已内嵌默认盐；在 `dc49aba` 复测，首屏不再出现该错误，在线每日推荐/资料请求可发出。**该 P0 在最终提交上关闭。**

### P1 — 匿名每日推荐被误判为“已登录”，账号页短暂显示已登录

- 位置：`internal/tui/pages.go:257`（`onDailyMsg` 成功即 `m.auth = authLoggedIn`）。
- 复现（最终提交 `dc49aba`，全新 XDG 目录、无 session）：伪终端启动，2 秒内界面出现 `● 已登录`、`每日推荐 · 共 30 首`；切到 `8` 账号页显示「● 已登录 / 已登录用户 / ID：— / 正在刷新资料…」，随后资料刷新失败才翻回 `○ 未登录`。
- 依据：`每日推荐` 接口在无 token 时仍返回了 30 首公开数据，TUI 把“数据成功”当成“登录成功”。
- 期望：登录态只能由会话 / 资料接口的成功结果确认；匿名每日推荐成功不得把导航、账号页与状态栏标成已登录。否则首屏会谎报登录态，并影响退出登录、歌单/收藏入口判断。
- 影响：验收项“首次启动无会话时界面可用，所有页面给请先登录指引”与“登录态始终一致”不满足；用户在登录态文案与真实可用能力之间被误导。
- 建议：`onDailyMsg` 不再改 `auth`；仅在 `Profile`/会话恢复成功时置 `authLoggedIn`，或在装配时把已知无会话的初始 `auth` 设为 `authLoggedOut` 并跳过登录专属加载。

### P1 — 规格文档与实现漂移

- `docs/features.md:112,115,158,178` 仍称「播放队列 / 沉浸播放页仅壳层占位」「示例曲目、无封面/歌词/频谱」「移除/跳转未接」，但 HEAD 已实现并由 `TestQueuePageMirrorsPlayerQueue`、`TestRemoveCurrentLeavesNextPending`、`TestQueueJumpSourceReturnsToDaily`、`TestImmersiveLyricCurrentAndWordHighlight`、`TestQueueAndImmersiveSnapshots` 覆盖。
- `docs/architecture.md:49` 仍写「当前 TUI 尚未接入封面，右栏仍是占位图」，但 HEAD 已接入 `viewImages()` 与封面缓存。
- 影响：文档是项目规格来源，当前 §9 的 `[ ]` 与实现不一致，后续验收会误判。建议由文档代理按 HEAD 回写。

### P1 — 限流专属文案丢失

- 位置：`internal/tui/pages.go:209-212`（`errReason` 先匹配 `ErrNetwork`）与 `internal/kugou/response.go:185-186`（429 包装成 `请求过于频繁（HTTP 429）...: ErrNetwork`）。
- 复现：任何接口返回 HTTP 429 → `errReason` 命中 `ErrNetwork`，界面只显示「网络失败」，丢失「操作过于频繁/稍后再试」。
- 期望：保留 `请求过于频繁（HTTP 429），请稍后再试` 专属文案与等待建议（features.md §7）。
- 影响：验收项「登录失效、限流各有专属文案与下一步」失败。

### P2 — 兜底错误直接展示原始 `err.Error()`

- 位置：`internal/tui/pages.go:212`。
- 证据：`f24da3a` 的实际首屏即通过该兜底把 `kugou: android 签名缺少盐值配置` 原样带进 UI；最终提交仍保留 `return err.Error()`，未映射错误会继续原样上屏。
- 影响：未映射错误码/服务端消息可能泄露英文原文、内部包名或技术细节，违反「不允许只显示错误码或英文原文」。建议兜底改为固定中文原因 + 可展开详情。

### P2 — 普通布局 View 每帧分配偏高

- 位置：`internal/tui/model_test.go:283` 基准；热点 pprof：`strings.(*Builder).WriteString` 56%、`panel` 29%、`ansi.Style.Styled`。
- 数字：dc49aba 1.044ms/op、184 KB/op、1778 allocs/op；按普通播放 250ms 帧节奏约 3.5 MB/s 分配，沉浸页反而只有 26 KB/帧。
- 影响：不违反帧间隔预算，但违反「View 禁止分配大对象」的精神，GC 抖动风险随列表数据增长。建议缓存静态面板/边框、复用 Builder。

### P3 — 频谱 ticker 空闲也常驻，且 30.3fps 略超 30

- 位置：`internal/player/engine.go:416-418`、`internal/player/spectrum.go:14`。
- 证据：dc49aba 空闲 5s CPU 0.070s（1.4% 单核），进程 15 线程；`33ms` 周期 = 30.30fps。
- 影响：空闲不播放时仍有 30 次/秒唤醒；虽非 `tea.Tick`，但违背「空闲 tick 停止」的节能意图，且刷新率越界 0.3fps。建议无播放/无 tap 数据时挂起 ticker，或周期设 34ms。

### P3 — 封面缓存命中略超文档预算

- 数字：dc49aba 364ns/op（f24da3a 359–467ns），文档 `~0.32µs`。差异可能含机器波动；建议文档标注区间或复核基准。

### P3 — 已知未接线项（文档已标注，不计回归）

- 搜索结果数量仍为本页条数，未接接口 `total`（`docs/features.md` §9）。
- 音量未持久化，重启回默认 60%。
- 搜索结果中的歌单不能直接打开/加入我的歌单。

### 低 — 死代码/未用脱敏辅助

- `internal/tui/view.go:171,177-208` 的「播放队列归下一波代理」「占位条目」与 `listLines` 在现有页面路由下不可达，文案已过时。
- `internal/config/redact.go` 的 `RedactCredential/RedactQuery` 与 `cmd/kgo-tui/log.go` 的 `sanitizeForLog` 仅测试引用，未在生产路径使用；不影响当前脱敏测试通过。

## 5. 状态与文案审计

逐页检查（`dailyStateLines`、`searchStateLines`、`playlistsStateLines`、`playlistDetailStateLines`、`queueStateLines`、`accountLines`、`settingsLines`、Phase2 分支）：

| 页面 | 加载 | 空 | 未登录 | 错误 | 下一步提示 |
| --- | --- | --- | --- | --- | --- |
| 每日推荐 | 有 | 有 | 有 | 有（保留旧数据） | 有 |
| 搜索 | 有 | 有（区分单类无结果） | 依赖接口错误→未登录 | 有（按 r 重试） | 有 |
| 我的歌单 | 有 | 有 | 有 | 有 | 有 |
| 歌单详情 | 有（分页） | 有 | 由列表拦截 | 有 | 有 |
| 播放队列 | 本地数据，无加载态 | 有 | 不适用 | 移除失败有文案 | 有 |
| 设置 | 无异步加载 | — | 不适用 | 保存失败可见 | 有 |
| 账号 | 二维码获取中 | 未登录提示 | 有 | 有 | 有 |
| FM/探索 | — | — | — | — | 「未开放（phase 2）」 |

- 日志脱敏抽查：`TestRedactTextRemovesSecretsAndQuery`、`TestLoggerWritesPrivateDailyRotatedFiles` 通过；token/cookie/qrcode/signature 与 URL query 均被替换，日志文件 0600、目录 0700。
- 首次启动实测：加载态正常，但匿名每日推荐成功会把登录态误标为已登录（P1）；f24da3a 的缺盐内部错误已由 d3c48a8 修复。
- 文案缺陷：P1 登录态误判、P1 限流文案丢失、P2 兜底原始错误（见上）。

## 6. v1 验收表

分类：**通过** = 有自动化测试且当前提交通过；**失败** = 自动化可证明不满足；**需真机** = 依赖真实账号/声卡/终端，不在本机伪造。

### 登录与账号

| 验收项 | 结论 | 依据 |
| --- | --- | --- |
| 首次启动无会话界面可用，各页给请先登录 | **最终提交失败**（f24da3a 另有 P0） | `dc49aba` 首屏匿名加载每日推荐并把导航/账号页标成 `● 已登录`，随后才回未登录（P1）；`TestPlaylistsPageStates/未登录` 只覆盖歌单页；f24da3a 的缺盐 P0 已由 d3c48a8 修复 |
| 二维码过期原地刷新、轮询期间可切页 | 通过 | `TestQRExpiredCanRefreshInPlace`、`TestQRCancelledOnPageSwitchAndNoRepeatPoll`、`TestQRCancelWithEsc` |
| 登录成功后昵称/每日/歌单刷新 | 通过 | `TestQRStateMachine`、`TestAccountSnapshots` |
| 重启恢复会话；失效按未登录处理并说明原因 | 通过（单测） / **需真机**（真实 token 失效） | `TestAssembleValidSessionIsAuthenticated`、`TestSessionRoundTripAndPermission`、`TestRefreshSessionInvalidLoginClearsMemory` |
| 退出登录确认、清数据、停轮询 | 通过（单测） / 受 P1 登录态误判影响 | `TestLogoutConfirmClearsLoggedInData`、`TestCloseCancelsBackgroundRefresh`；匿名启动时 F9 面向错误登录态 |

### 搜索与浏览

| 验收项 | 结论 | 依据 |
| --- | --- | --- |
| `/` 弹窗任意页打开、取消还原 | 通过 | `TestSearchModalTabFocusAndCancel`、`TestSearchModalEmptySubmitStaysOpen`、`TestSearchModalConsumesPageKeys` |
| 结果数量 / 只有歌单自动切 / 空关键词不发请求 | **失败**（数量未接 `total`） | `TestSearchAutoSwitchesToPlaylists`、`TestSearchEmptyKeywordNoRequest` 通过；数量仍为本页条数 |
| 无结果可重新输入；详情返回来源 | 通过 | `TestSearchEmptyResultRetry`、`TestBackStackRestoresSelectionAndScroll`（榜单属 phase 2） |

### 播放与歌词

| 验收项 | 结论 | 依据 |
| --- | --- | --- |
| 每日/搜索/歌单起播顺序 | 通过 | `TestEnterPlaysWithQueueContext`、`TestPlaylistPlayWholeUsesOriginalOrder` |
| 暂停恢复不丢进度；切歌/快进歌词对齐 | 通过（单测） / **需真机**（声卡时基） | `TestEngineMP3LoadPlayPause`、`TestEngineMP3SeekEstimateWithinTolerance`、`TestImmersiveLyricCurrentAndWordHighlight` |
| 音量 0% 静音可恢复、重启保持 | **失败**（重启不持久化） | `TestFakeSeekAndVolumeClamp` 通过；设置无音量字段 |
| 随机开关恢复原序并重定位 | 通过 | `TestQueueShufflePreservesOriginalAndRestores`、`TestQueueShufflePreservesOriginalOrder` |
| 未登录点播登录引导、取消不丢状态 | 通过 | `TestPlayNotLoggedInShowsLoginGuide`、`TestLoginModalMouseCancel` |
| 地址失效最多重取一次、失败不自动跳歌 | 通过（单测） / **需真机**（真实过期/403） | `TestQueueURLRefreshOnce`、`TestTrackEndFailureDoesNotSkipAgain`、`TestQueuePlayFailureDoesNotSkipFurther` |
| 逐字歌词高亮、暂无歌词、模式退化 | 通过 | `TestImmersiveLyricCurrentAndWordHighlight`、`TestLyricMsgGenerationDropsStale`、快照含「暂无歌词」、`TestSettingsFallbackUnavailableValues` |

### 队列与歌单

| 验收项 | 结论 | 依据 |
| --- | --- | --- |
| 队列与播放器一致；移除当前项不假播放 | 通过 | `TestQueuePageMirrorsPlayerQueue`、`TestRemoveCurrentLeavesNextPending`、`TestQueueEmptyStateGuidesNextStep` |
| 插入下一首为移动而非重复 | 通过 | `TestInsertNextMovesExisting`、`TestQueueInsertNextMovesExisting` |
| 歌单曲目数/大歌单分页/收藏即时反映 | **失败**（播放栏收藏态未反映） | `TestPlaylistsListShowsCountAndSelection`、`TestPlaylistDetailPaginationByScrolling` 通过；收藏仅在列表/详情回滚 |
| 删歌确认/即时更新/重名只删所选 | 通过 | `TestPlaylistDeleteConfirmOnlySelectedDuplicate` |

### 设置与错误态

| 验收项 | 结论 | 依据 |
| --- | --- | --- |
| 设置重启保持、音质不可用降级告知 | 通过 | `TestSettingsPersistAndReload`、`TestSettingsFallbackUnavailableValues`、`TestSettingsSaveFailureVisible` |
| 网络失败保留数据可重试；登录失效/限流专属文案 | **失败**（限流文案丢失，P1） | `TestDailyEmptyAndErrorStates` 网络失败通过；429 经 `errReason` 归为「网络失败」 |
| 每个空/加载/错误态都有下一步 | 通过（首启动除外） | 上表逐页审计；`TestPlaylistsPageStates`、`TestDailyEmptyAndErrorStates`、`TestSearchEmptyResultRetry`、`TestQueueEmptyStateGuidesNextStep` |

### 波 5（phase 2）边界

| 检查 | 结论 | 依据 |
| --- | --- | --- |
| 私人 FM / 探索发现入口显示「未开放」 | 通过 | 新增 `TestPhase2PagesShowNotOpen`；`view.go:162-168` 输出「未开放 / 这是 phase 2 目标页」 |
| 无假数据、无假交互 | 通过 | 同上断言不含「示例歌曲/示例歌单」；`TestFMHidesRightPane` |
| 短信登录入口标明暂未开放 | 通过 | `pages_view.go:409`、`update.go:375` |

## 7. CI 变更

`.github/workflows/ci.yml` 在原有 build/test/vet/gofmt 基础上新增：

- `go test ./... -race -count=1`
- `go test ./... -count=3`（flaky 探测）

保留 `go-version-file: go.mod` 与 `GOPROXY` 镜像，不引入 Node。本机 Go 1.27.4 可运行；GitHub Actions runner 是否已提供 1.27.4 未在本机验证——若 setup-go 拉不到该版本，CI 会失败，届时只需在报告注明，不改 `go.mod`。

## 8. 本次新增/修改文件

- `.github/workflows/ci.yml`：加入 `-race` 与 `-count=3`。
- `scripts/perf.sh`：一键实测 View/频谱/封面基准、启动首帧、RSS、空闲 CPU、退出码。
- `internal/tui/gate_test.go`：tick 单链/暂停不 tick、phase 2 未开放断言、沉浸页分配基准。
- `reports/v1-quality-gate.md`：本报告。

未修改 `internal/` 业务代码与 `cmd/` 业务代码。