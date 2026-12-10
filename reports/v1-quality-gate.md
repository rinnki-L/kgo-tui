# v1 质量门禁与验收报告

- 目标提交：`f24da3a feat(tui): 播放队列、沉浸页、歌词封面与频谱接入真实状态`（master）
- 验证方式：在独立 worktree `/tmp/kgo-gate-head`（detached HEAD = `f24da3a`）上运行，避免工作区中其他代理的未提交改动污染结果。
- 环境：Linux x86_64，Go 1.27.4，i5-1240P，`GOPROXY=https://goproxy.cn,direct`，无真实酷狗账号、无真实声卡验收。
- 结论：工程门禁全绿；**默认启动路径存在 P0 缺陷**（缺签名盐导致在线请求失败并泄露内部错误），另有文档漂移与限流文案丢失等问题，详见缺陷清单。

## 1. 全量门禁原始结果

| 门禁 | 命令 | 结果 | 耗时 |
| --- | --- | --- | --- |
| 构建 | `go build ./...` | rc=0 | 1.078s |
| 单测 | `go test ./... -count=1` | rc=0 | 5.517s |
| 竞态 | `go test ./... -race -count=1` | rc=0 | 10.497s |
| flaky 探测 | `go test ./... -count=3` | rc=0 | 13.929s |
| vet | `go vet ./...` | rc=0 | <0.1s |
| 格式 | `gofmt -l .` | 空输出 | — |

`-count=3` 各包均通过；未观察到失败或重试。`-race` 覆盖 cmd/audio/config/imagecache/kugou/player/theme/tui 全部包。

## 2. 性能预算实测

命令：`./scripts/perf.sh`（新增，见提交）。数字来自上述提交的同一台机器，未编造。

| 项 | 实测 | 预算/说明 | 判定 |
| --- | --- | --- | --- |
| 启动到首帧（120×40，伪终端，无会话） | 0.0446s（另两次 0.0415s / 0.0613s） | 网络/声卡不阻塞首帧 | 通过 |
| 稳态 RSS（启动后 1s） | 26,416 kB（另两次 25,108 / 23,068 kB） | 待实测，不编数字 | 记录 |
| 线程数（空闲） | 12（另一次 13） | — | 记录 |
| 空闲 CPU（5s 均值） | 0.060s / 5s = 1.2% 单核 | 空闲 tick 应停止 | 偏高，见缺陷 M3 |
| 二进制体积 | 15,421,984 B（约 14.7 MiB） | 待实测 | 记录 |
| View 每帧（120×40 普通布局，空闲） | 881–909µs/op，184,127 B/op，1778 allocs/op | View 不分配大对象 | 偏高，见缺陷 M2 |
| View 每帧（120×40 沉浸页） | 121µs/op，26,309 B/op，193 allocs/op | 60ms 帧节奏 | 通过 |
| 频谱分析单次 | 62.8–111.8µs，0 allocs/op | 每 33ms 一次 | 通过（约 0.2–0.3% 单核） |
| 频谱刷新率 | 33ms → 30.30fps | ≤30fps | 轻微越界，见缺陷 L1 |
| 封面缓存命中 | 359ns/op（另一次 467ns），176 B/op，2 allocs/op | ~0.32µs/op | 轻微超预算，见缺陷 L2 |

## 3. 并发与泄漏

- `player.Engine.Close`：`TestEngineCloseIdempotentStopsGoroutines` 断言关闭后 `wg.Wait()` 2s 内返回、二次 Close 幂等、关闭后 Position/State/Spectrum 可用。
- 后台刷新/装配退出：`TestCloseIsIdempotentAndOrdered`、`TestCloseCancelsBackgroundRefresh` 断言刷新 WG 退出、关闭顺序与幂等。
- tick 链：新增 `internal/tui/gate_test.go` 的 `TestEnsureTickStartsExactlyOneChain`（重复 `ensureTick` 不叠加、旧 seq 丢弃、当前 tick 继续调度）与 `TestEnsureTickStopsForPausedAtZero`（暂停且位置 0 不发 tick）。
- 未引入 goleak 依赖；以上 WaitGroup/单链断言为“等价断言”。`go test -race` 全量通过。

## 4. 缺陷清单（按严重度）

### P0 — 默认启动无签名盐，在线请求必失败并泄露内部错误

- 位置：`cmd/kgo-tui/assemble.go:171-176`（HEAD）
- 复现：不设置 `KGO_SIGN_SALT/KGO_WEB_SALT/KGO_SIGN_KEY_SALT`，直接运行 `go run ./cmd/kgo-tui`（伪终端 120×40）。首屏状态栏出现：
  `加载每日推荐失败：kugou: android 签名缺少盐值配置 · 按 r 重试`
- 期望：未登录首屏应显示「需要登录后才能使用 · F5 扫码 · 8 账号页」，不显示内部实现错误；缺盐应作为装配警告，不向界面抛出。
- 影响：无环境变量的默认安装，每日推荐/搜索/登录全部不可用；验收项“首次启动无会话时界面可用，所有页面给请先登录指引”实际失败；错误文案含 `kugou: android` 英文/内部术语。
- 备注：验证时工作区中另一代理已新增 `internal/kugou/constants.go` 内嵌默认盐并修改此处；该改动**未包含在 `f24da3a`**，故按目标提交判失败。需要该代理的改动合入后复测启动路径。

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
- 证据：P0 的实际首屏即通过该兜底把 `kugou: android 签名缺少盐值配置` 原样带进 UI。
- 影响：未映射错误码/服务端消息可能泄露英文原文、内部包名或技术细节，违反「不允许只显示错误码或英文原文」。建议兜底改为固定中文原因 + 可展开详情。

### P2 — 普通布局 View 每帧分配偏高

- 位置：`internal/tui/model_test.go:283` 基准；热点 pprof：`strings.(*Builder).WriteString` 56%、`panel` 29%、`ansi.Style.Styled`。
- 数字：882µs/op、184 KB/op、1778 allocs/op；按普通播放 250ms 帧节奏约 3.5 MB/s 分配，沉浸页反而只有 26 KB/帧。
- 影响：不违反帧间隔预算，但违反「View 禁止分配大对象」的精神，GC 抖动风险随列表数据增长。建议缓存静态面板/边框、复用 Builder。

### P3 — 频谱 ticker 空闲也常驻，且 30.3fps 略超 30

- 位置：`internal/player/engine.go:416-418`、`internal/player/spectrum.go:14`。
- 证据：空闲 5s CPU 0.060s（1.2% 单核），进程 12 线程；`33ms` 周期 = 30.30fps。
- 影响：空闲不播放时仍有 30 次/秒唤醒；虽非 `tea.Tick`，但违背「空闲 tick 停止」的节能意图，且刷新率越界 0.3fps。建议无播放/无 tap 数据时挂起 ticker，或周期设 34ms。

### P3 — 封面缓存命中略超文档预算

- 数字：359ns/op（另一次 467ns），文档 `~0.32µs`。差异可能含机器波动；建议文档标注区间或复核基准。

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
- 文案缺陷：P0 内部错误泄露、P1 限流文案丢失、P2 兜底原始错误（见上）。

## 6. v1 验收表

分类：**通过** = 有自动化测试且当前提交通过；**失败** = 自动化可证明不满足；**需真机** = 依赖真实账号/声卡/终端，不在本机伪造。

### 登录与账号

| 验收项 | 结论 | 依据 |
| --- | --- | --- |
| 首次启动无会话界面可用，各页给请先登录 | **失败** | 伪终端实测首屏显示签名盐内部错误（P0）；`TestPlaylistsPageStates/未登录` 只覆盖歌单页 |
| 二维码过期原地刷新、轮询期间可切页 | 通过 | `TestQRExpiredCanRefreshInPlace`、`TestQRCancelledOnPageSwitchAndNoRepeatPoll`、`TestQRCancelWithEsc` |
| 登录成功后昵称/每日/歌单刷新 | 通过 | `TestQRStateMachine`、`TestAccountSnapshots` |
| 重启恢复会话；失效按未登录处理并说明原因 | 通过（单测） / **需真机**（真实 token 失效） | `TestAssembleValidSessionIsAuthenticated`、`TestSessionRoundTripAndPermission`、`TestRefreshSessionInvalidLoginClearsMemory` |
| 退出登录确认、清数据、停轮询 | 通过 | `TestLogoutConfirmClearsLoggedInData`、`TestCloseCancelsBackgroundRefresh` |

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