# kgo-tui 技术架构

酷狗音乐概念版（`platform=lite`）在线终端播放器：单进程、单二进制，纯 Go 数据层与播放层，UI 用 Bubble Tea v2。
协议细节见 [kugou-api.md](./kugou-api.md)，布局与键位见 [ui-ux.md](./ui-ux.md)，功能与验收见 [features.md](./features.md)。本文只讲分层、数据流与约束。

## 1. 目标与非目标

| 目标 | 说明 |
| --- | --- |
| 在线概念版 | 只对接酷狗概念版，`platform=lite`；标准版 token 不通用 |
| 单进程单二进制 | 一个可执行文件，无 sidecar、无本地 HTTP 服务 |
| Linux 优先 | XDG 路径、PipeWire/ALSA；其他平台不作 v1 验收 |
| UI 可脱离音频运行 | `Playback` 有假实现，测试不需要声卡与网络 |

| 非目标 | 原因 |
| --- | --- |
| 本地曲库 / 导入 / 扫描 / 共享桌面端 DB | 概念版没有本地库语义，跨进程共享 DB 是桌面生态假设 |
| 标准版、多音源（网易云/汽水） | 一个音源的协议维护已够重，多音源抽象会拖垮 v1 |
| 插件系统 | 无第三方扩展需求，换 `MusicAPI` 实现即可 |
| Node / mpv 常驻 | 破坏单二进制与启动时间，进程生命周期成本高于收益 |
| 自维护 cgo 或 C 音频库封装 | 静态链接与交叉编译简单，CI 不需要 C 工具链 |
| 桌面集成（托盘、自动更新） | 不做；MPRIS 与桌面通知作为 phase 2 最小集已实现，仍保持终端优先 |

边界落到代码上：`internal/tui` 不出现 `http.Client`、`os/exec`、`database/sql`、图片解码。

里程碑：**v1** 交付扫码登录、每日推荐、搜索、播放、歌词、队列、我的歌单（读/加删歌/收藏）、设置、账号闭环；**phase 2** 已补私人 FM、探索发现、歌手/专辑/榜单、搜索增强、本地播放历史、短信登录与多账号、10 段 EQ、VIP 详情、MPRIS/桌面通知、PKGBUILD 模板。仍未做：托盘、自动更新、VIP 领取/升级、新建/删除歌单、Hi-Res 设置入口、环绕/多声道/无缝过渡。

## 2. 技术栈与版本

| 组件 | 版本 | import 路径 / 说明 |
| --- | --- | --- |
| Go | 1.27.4 | module `github.com/rinnki-L/kgo-tui` |
| Bubble Tea | v2.3.0 | `charm.land/bubbletea/v2` |
| Lip Gloss | v2.1.1 | `charm.land/lipgloss/v2` |
| Bubbles | v2.2.2 | `charm.land/bubbles/v2` |
| 二维码 | v0.0.0-20200617195104-da1b6568686e | `github.com/skip2/go-qrcode`，登录 URL → 模块矩阵；当前只在 TUI 画半块字符，不生成 PNG |
| oto | v3.5.1 | `github.com/ebitengine/oto/v3`，输出设备；Linux 动态加载 ALSA，无需 cgo |
| beep | v2.1.1 | `github.com/gopxl/beep/v2`，MP3/FLAC 解码、重采样、`speaker` 封装 |

`charm.land/...` 是 v2 的真实 module 路径（用 GitHub 路径会报 `module declares its path as`），拉依赖走 `GOPROXY=https://goproxy.cn,direct`。

v2 的形态决定架构：`View()` 返回 `tea.View`；`AltScreen`/`MouseMode` 是 `tea.View` 字段；按键是 `tea.KeyPressMsg`；封面走 `tea.View.Images []tea.Image`，协议探测/缩放/裁剪由框架完成。**因此本项目不实现画布、差量渲染、ANSI 生成、终端输入解析、图片协议编码。**

## 3. 进程与并发模型

三类执行体：

1. **Bubble Tea 主 goroutine**：唯一拥有 UI 状态（`tui.Model`），`Update` 只做状态变换并返回 `tea.Cmd`。
2. **`tea.Cmd` 派生的一次性 goroutine**：网络、封面下载/解码/缩放、磁盘读写、音量写入，结果以 `tea.Msg` 回到 `Update`。封面统一走 `internal/imagecache.Cache.Get`，一次调用完成下载、解码、缩放与缓存写入；`Update` 与 `View` 不接触 HTTP、图片解码或缩放。TUI 已通过 `WithImageCache` 注入共享缓存，右栏与沉浸页只读取缓存里的 `image.Image` 并放进 `tea.View.Images`。
3. **长生命周期播放 goroutine**：HTTP 分片读取、解码、缓冲、写输出；另有独立 FFT 分析 goroutine。它们不碰 UI 状态，只维护快照供 UI 轮询；FFT 在空闲时挂起（见 §6 频谱）。
4. **桌面桥接 goroutine（可选）**：`cmd` 持有 `desktop.Service` 与通知 worker；TUI 只通过 `DesktopPort.Publish` 写快照，桌面请求经 `program.Send` 变成 `DesktopActionMsg` 回主循环。无 D-Bus 会话时整条链路不启动，TUI 照常运行。

```text
 输入/鼠标/Tick/Cmd 结果 ─▶ Update(msg) ─▶ Model（唯一可变状态）─▶ View ─▶ tea.View ─▶ 终端
                                 └─ 返回 tea.Cmd（唯一 I/O 出口）─▶ goroutine（并发上限 4）
                                         └─▶ MusicAPI(HTTP) / 封面解码 / 磁盘 ─▶ tea.Msg ─▶ Update

 播放支路（独立于 UI）：
 SongURL ─▶ HTTP Range 流 ─▶ 环形缓冲 ─▶ 解码 ─▶ PCM ─┬─▶ audio.Sink（重采样→oto→设备）
                                                       ├─▶ tap ─▶ FFT(34ms≈29.41fps，空闲挂起) ─▶ Spectrum()
                                                       └─▶ PlayerState 快照（UI 轮询）
```

- `Update` 禁止：网络、解码、图片解码、磁盘等待、`time.Sleep`、长持有锁。需要时间就发 `Cmd` 或 `tea.Tick`。
- `View` 禁止：重算列表、解码图片、分配大对象；列表只渲染可视区。UI 状态不加锁，只有主 goroutine 写。
- `tea.Cmd` 的错误必须变成 `Msg` 或状态栏提示，不允许 panic 或静默丢弃。
- HTTP 并发上限默认 4（可配置）；音频流单独一条连接，不占这个额度。

## 4. 包结构

```text
cmd/kgo-tui/      入口：解析参数、装配实现、tea.NewProgram、退出清理
internal/tui/     Model/Update/View、页面、模态、输入路由、帧节奏、命中测试
internal/kugou/   MusicAPI 接口与领域模型、HTTP 客户端、签名、错误分类
internal/player/  Playback 接口与实现：队列、解码、缓冲、状态、FFT
internal/audio/   输出设备封装（oto / beep speaker）、重采样、音量
internal/imagecache/ 封面异步下载、缩放、字节 LRU 与单飞合并（TUI 已接入）
internal/history/ 本地播放历史：按账号的 `history-<userid>.json`、30 条去重、0600 原子写
internal/config/  XDG 路径、设置、会话与 Token、多账号存储 `accounts/`、日志脱敏；音量由宿主侧 `volume.json` 持久化
internal/theme/   配色 token、深浅主题、封面主色明暗适配
internal/desktop/ MPRIS（D-Bus）服务导出、Notification 客户端、快照与请求队列；只依赖标准库 + godbus（M1/M2 已实现）
packaging/        发行打包模板 `PKGBUILD`（仓库目录，不是 Go 包）
```

依赖方向（编译期事实）：

- `cmd` → `tui, kugou, player, audio, config, theme, desktop, history`；具体实现的装配只发生在这里，其他包不 `new` 实现。桌面集成由 `cmd` 装配：`cmd/kgo-tui/desktop.go` 桥接 `desktop.Service`、`Playback` 与 TUI 的 `DesktopPort`；多账号由 `cmd` 的 `accountSwitcher` 组合 `config.AccountStore` 与数据层会话；历史存储按 `paths.DataDir` 构造 `history.UserStore` 注入 TUI。
- `tui` → `kugou`(接口)、`player`(接口)、`config`、`theme`、`history`(Entry 模型与文件存储接口)；只持有 `MusicAPI`、`Playback`、`Store` 等注入值，不 import `internal/audio`，也**不 import `internal/desktop`**。封面由 `tui` 在 `tea.Cmd` 里调用注入的 `imagecache.Cache.Get`；音量通过可选的 `VolumeStore` 窄接口读写，不直接碰文件。桌面动作经 `tui.DesktopPort`（发布快照）与 `DesktopActionMsg`（接收动作）入主循环，D-Bus 细节留在 `cmd`/`desktop`。
- `desktop` → 标准库 + `github.com/godbus/dbus/v5`；不 import `tui`、`player`、`kugou`，位置通过注入的 `func() time.Duration`（`Playback.Position`）读取，状态用自己的枚举，避免把播放实现的锁带进 D-Bus 分发 goroutine；通知只入队，D-Bus 调用在独立 worker 串行执行。
- `history` → 标准库 + `config`（解析 XDG 数据目录）；不知道 UI、播放器或网络，按 userID 定位文件，读-改-写串行，损坏文件不覆盖。
- `imagecache` → 标准库、`golang.org/x/image`、`theme`（复用主色提取）；不 import Bubble Tea、`kugou` 或 `player`。
- `player` → `kugou`(仅模型)、`audio`；`audio` → `oto`/`beep`，只暴露 `Sink`（打开、写帧、音量、`Flush`、关闭）。
- `kugou` 不知道 UI 存在；错误必须能区分「未登录 / 无版权 / VIP / URL 过期 / 网络失败」。

当前装配进度（以 HEAD 为准）：`cmd/kgo-tui` 已解析 XDG 设置/主题/会话，构造 `kugou.Account`（`Client` + 0600 会话落盘）、设备身份、`player.Engine`（失败回退 `player.Fake`）、`imagecache.Cache`、多账号 `config.AccountStore` + `accountSwitcher` 与按数据目录的 `history.UserStore`，并通过 `WithAPI`/`WithSettingsStore`/`WithImageCache`/`WithVolume`/`WithAuthState`/`WithHistoryStore`/`WithAccounts`/`WithAccountSwitcher`/`WithSMS`/`WithDesktopPort` 注入 TUI；启动时把已保存 EQ 下发播放器；后台补 dfid 并刷新 token；退出统一 `Close`（取消刷新、关桌面与通知、关引擎、flush 设置与音量、关日志）。`internal/tui` 已接线每日推荐、搜索增强、我的歌单、账号扫码/短信/多账号、播放历史、私人 FM、探索与二级页、设置与 EQ、播放栏、播放队列、沉浸页、封面、歌词、频谱与桌面发布。登录态由装配时已知的真实会话状态显式注入，数据请求成功不再推断已登录。桌面集成（`internal/desktop`）由 `cmd` 装配：启动时尝试 `desktop.Start` 与通知客户端，失败静默降级；TUI 发布快照给 MPRIS 与切歌通知，桌面动作经 `program.Send` 回到 TUI 的播放/队列路径；`Close` 幂等。测试可继续用 `WithAPI` 注入假实现，用 `WithAuthState` 指定登录态。

## 5. 接口草案

```go
// internal/kugou —— 领域模型，字段以 TUI 实际渲染为准
type Quality int

const (
	Quality128 Quality = iota // 依次 128k / 320k / FLAC / HiRes
	Quality320
	QualityFLAC
	QualityHiRes // hires，phase 2 / 取值待验证
)

type Song struct {
	Hash        string
	Title       string
	Artists     []string
	Album       string
	AlbumID     string // album_id
	AudioID     string // album_audio_id，取链/歌词用
	MixID       string // mixsongid
	FileID      string // fileid，歌单删歌用；列表未返回时为空
	Duration    time.Duration
	CoverURL    string
	Liked       bool
	MaxQuality  Quality // 可用最高音质，未知为零值
}

type Playlist struct {
	ID       string // global_collection_id，详情/歌曲列表使用
	ListID   string // 自建歌单 listid，加删歌使用；可为空
	Name     string
	CoverURL string
	Owner    string
	Count    int
	Own      bool
}

type LyricRef struct {
	Hash         string
	AlbumAudioID string
	Duration     time.Duration
}

type User struct {
	Nickname  string
	AvatarURL string
	UserID    string
	VIPType   string
}

type LyricLine struct {
	Start, End  time.Duration
	Text        string
	Translation string      // 可空
	Roman       string      // 可空
	Words       []LyricWord // KRC 逐字；LRC 为空
}

type LyricWord struct{ Start, Dur time.Duration; Text string }

type AudioSource struct{ URL, Format string; ExpiresAt time.Time; Size int64 }

// MusicAPI 是 TUI 唯一数据入口，方法只覆盖实际用到的范围。
type MusicAPI interface {
	Search(ctx context.Context, keyword string, page int) (songs []Song, hasMore bool, err error)
	SearchPlaylists(ctx context.Context, keyword string, page int) (items []Playlist, hasMore bool, err error)
	SongURL(ctx context.Context, song Song, q Quality) (AudioSource, error)
	Lyric(ctx context.Context, ref LyricRef) ([]LyricLine, error)
	DailySongs(ctx context.Context) ([]Song, error)
	Playlists(ctx context.Context) ([]Playlist, error)
	PlaylistSongs(ctx context.Context, playlist Playlist, page int) (songs []Song, hasMore bool, err error)
	AddSongs(ctx context.Context, playlistID string, songs []Song) error
	RemoveSongs(ctx context.Context, playlistID string, songs []Song) error
	Favorite(ctx context.Context, song Song, liked bool) error
	Profile(ctx context.Context) (User, error)
	LoginQR(ctx context.Context) (QRChallenge, error)                // 取二维码 key/URL
	LoginQRPoll(ctx context.Context, key string) (LoginState, error) // 轮询状态
}

// 可选窄接口：*kugou.Client 额外实现，MusicAPI 的既有签名不变。
// TUI 按可选接口探测该方法；有 total 显示「共 N 首」，没有则回退本页条数。
// 歌单搜索的 total 尚未接入。
type SongSearchWithTotal interface {
	SearchWithTotal(ctx context.Context, keyword string, page int) (songs []Song, total int, hasMore bool, err error)
}

type QRChallenge struct{ Key, URL string; ExpiresAt time.Time } // TUI 用 URL 生成二维码
type LoginStatus string // "waiting" / "scanned" / "ok" / "expired"
type LoginState struct{ Status LoginStatus; Nickname, UserID string } // 等待扫码/待确认/成功/过期

// internal/player —— 播放能力面，实现可替换，假实现用于测试与无声运行
type Status int

const (
	StatusIdle Status = iota
	StatusLoading
	StatusPlaying
	StatusPaused
	StatusStalled // 缓冲不足
	StatusError
)

type PlayerState struct {
	Status   Status
	Position time.Duration
	Duration time.Duration
	Buffered time.Duration // 已解码可播量
	Volume   float64       // 0..1
	Err      error
}

type Playback interface {
	Load(ctx context.Context, src kugou.AudioSource) error
	Play() error
	Pause() error
	Seek(d time.Duration) error
	SetVolume(v float64)
	Position() time.Duration // 轻量高频查询，帧循环用
	State() PlayerState      // 完整快照
	Spectrum() []float32     // 长度固定、0..1；无数据时全零
	Close() error
}
```

约定：方法集合按当前里程碑增长；FM、探索、歌手/专辑/榜单、搜索增强、多账号/短信等能力已通过 `MusicAPI` 扩展或可选窄接口加入，只为实际使用的范围定义方法。歌曲收藏由 `Favorite` 封装「我喜欢」歌单的加删（上游没有独立 like 端点，`listid` 待登录态实测）；`AddSongs`/`RemoveSongs` 只用于普通歌单。错误用哨兵值 + `%w`（`ErrNotLoggedIn`、`ErrNoCopyright`、`ErrVIPOnly`、`ErrURLExpired`、`ErrNetwork`）；假实现按固定速率推进 `Position`，让 UI 在无声卡环境完整跑通。

## 6. 关键数据流

- **启动与恢复会话**：`cmd` 读 XDG 配置 → 加载设置并解析主题、恢复音量 → 构造会话/设备/数据层/播放层/封面缓存、多账号存储与按账号历史存储（`cmd/kgo-tui/assemble.go`）→ 用真实会话状态 `WithAuthState(bool)` 注入 TUI → `tea.NewProgram`。没有会话时先渲染骨架，在线请求落到可读状态；签名盐已内嵌默认值（环境变量/ldflags 可覆盖），缺省不会再向界面抛内部错误。`NewEngine` 无设备时回退 `player.Fake` 并记录警告；首个 `Cmd` 拉每日推荐，资料在账号页或登录成功后加载，数据到了再填。**登录态只来自会话/资料/扫码/退出的显式结果**：匿名每日推荐成功不会把界面标成已登录。装配后 `cmd` 尝试 `desktop.Start` 暴露 MPRIS：无 D-Bus 会话总线、名字被占用（`desktop` 回退到 `.instance<pid>`）或任何初始化失败都只记一条日志并静默降级，TUI 完整启动；`KGO_DESKTOP=off` 可整体关闭。启动后由 `desktopRuntime` 每 500ms 轮询 `Playback` 快照发布给 MPRIS，退出时 `app.Close()` 先取消桌面 context、再幂等关闭 `desktop.Service` 与播放引擎（见 `docs/desktop-integration.md` §3.4 关闭顺序）。
- **后台刷新与退出**：`startSessionRefresh` 在后台补设备 dfid，有会话时 `login_by_token` 刷新一次，不阻塞首帧；刷新返回未登录时向状态栏注入「登录已失效，请重新扫码」的一次性提示。`q` 确认、`Ctrl+C`、`SIGTERM` 都走同一个 `app.Close()`，取消刷新、关闭引擎、flush 设置与音量并关日志。
- **扫码登录**：账号页发 `LoginQR` → 得到 `QRChallenge{Key,URL}` → 在 `tea.Cmd` 内用 `github.com/skip2/go-qrcode` 生成模块矩阵并画成半块字符（`internal/tui/qr.go`，当前未走 `tea.Image`/图片协议）→ `tea.Tick` 按 1.8s 轮询 `LoginQRPoll` → 成功后写会话文件（0600）并让资料、每日推荐、歌单重取；过期或取消由用户按键触发，不自动重试。
- **搜索到播放**：输入提交 → 递增 `searchGen` → 歌曲搜索优先调用窄接口 `SearchWithTotal`（客户端实现；`MusicAPI.Search` 保持兼容）→ 回包比对代次，过期丢弃 → 选中入队 → `SongURL(song, quality)` → `Playback.Load(ctx, src)` → `Play()`。搜索状态栏有上游 `total` 时显示「共 N 首」，否则标注「本页 N 首」；歌单搜索仍只有本页条数。取链失败（VIP/无版权/网络）只提示，不自动跳下一首；队列播放时提前取下一首地址，失败不影响当前曲目。
- **FM / 探索到播放**：FM 进入时 `PersonalFM(mode, login)` 取首批并起播，之后的下一首由 `mark_list/sync_point/song_pool_id` 游标推进；自然播完先 `ReportPlay` 再取下一首，喜欢/不喜欢先上报再切歌。探索页三个栏目分别请求推荐卡片、歌单分类与榜单；歌单/榜单/歌手/专辑二级页各自维护分页代次，返回用返回栈恢复栏目与卡片。
- **播放历史持久化**：起播成功后由 TUI 发 `tea.Cmd` 把 `history.Entry` 写入当前 `historyUser` 对应的 `history.UserStore`；切换账号/退出登录时推进历史代次、清空内存并异步载入目标文件，过期回包丢弃。写失败或文件损坏只影响持久化，本次运行的内存记录照常。
- **流式缓冲到输出**：`Load` 起一条 HTTP Range 流 → 写环形缓冲 → 解码 goroutine 按帧解成 PCM → `audio.Sink` 重采样到设备采样率后交给 oto。`Position` 由已播放帧数推算，`Buffered` 由缓冲字节推算；`Seek` 重建连接或本地重定位，不牵动 UI 代次；若 Sink 实现 `audio.Flusher`，`Seek` 后调用 `Flush` 丢弃设备残留（`internal/player/engine.go:doSeek`）。
- **流窗口与断供**：单条音频流的 HTTP Range 内存窗口上限 64MiB，每次读 32KiB，起步攒 128KiB 再解码；断供约 2s 判 `StatusStalled`，恢复后继续（`internal/player/stream.go` 常量、`engine.go:stall`）。
- **定位**：FLAC 按帧精确 `Seek`；MP3 CBR 按字节比例定位、误差小于一帧，VBR 用 Xing 时长 + 字节比例估算，误差可能超过 50ms 测试阈值；缺时长信息时拒绝定位（`engine.go:seekMP3`）。
- **歌词到当前行**：`kugou.Lyric` 已能把 KRC/LRC 解析成有序 `LyricLine`（KRC 解出 `Words`）；TUI 按 `hash + album_audio_id` 在本次运行内缓存，每帧用 `Position()` 二分定位当前行；右栏显示当前行，沉浸页显示当前行居中加粗、前后行降对比，KRC 逐字按进度高亮；无歌词显示「暂无歌词 · r 重试」。
- **频谱**：解码侧每写出 N 帧就复制一段 PCM 到 `tap`（非阻塞，满了丢旧样本）→ FFT goroutine 每 34ms 取一窗加 Hann 窗做变换 → 每个对数频段取**最强的 bin**（不是整段平均，避免宽频段把窄带/稀疏成分摊薄成近似零），幅度按 Hann 相干增益 ×2 归一化后经 **-60dB 对数下限映射到 0..1**（弱高频也能看出起伏）→ 归并成固定 64 根柱、快速上升/慢速回落（每帧保留比例 `barFall=0.82`）→ 写原子快照。参数：tap 4096 样本、1024 点 FFT、64 柱、34ms 刷新（理论 29.41fps，上限 30fps，`internal/player/spectrum.go`）。TUI 沉浸页用 1/8 格精度多行柱状瀑布渲染（行数按 `rows = clamp((h-3)/3, 4, 14)` 随终端高度自适应，高度不足时再压到 `h-9` 但不低于 4 行，每柱 2 列；实测 120×40 终端约 12 行），truecolor 逐柱从主题 `Accent` 渐变到暖粉 `#FF6FA8`，16/256 色降级为单一主色；封面取色（动态主色）尚未接入。`View` 只渲染快照，不做 FFT。**空闲挂起**：没有播放且 tap 没有新样本时，`spectrumLoop` 停止 ticker、清空柱值并阻塞在 quit/wake 上；`Load`/`Play` 通过 `spectrumWake` 唤醒并重置 ticker，`Close` 直接退出。

## 7. 异步与状态

| 规则 | 做法 |
| --- | --- |
| 请求代次 | 搜索、页面加载、歌单、FM、歌词各自一个 `gen`；发请求时捕获，回包不等即丢弃 |
| 取消 | 切页/关模态时 `context.Cancel()`；服务端不响应也本地丢弃结果 |
| 播放失败 | 停在错误态，播放栏给原因与「重试/下一首」；**不自动跳歌**，避免整队列连跳 |
| 写操作 | 收藏、增删歌单不自动重试；失败提示并保留原状态，由用户再触发 |
| 读请求 | 网络错误最多重试 2 次、退避约 300ms；4xx 与业务错误不重试 |
| URL 过期 | 播放中 401/403 或断流且 `ExpiresAt` 已过 → 重取 URL 一次，仍失败进错误态 |
| 失败可见 | 所有错误落到状态栏 + 页面提示，不能只写日志 |
| 错误文案 | `errReason` 顺序固定：限流 → 未登录 → VIP/无版权 → 地址过期 → 网络 → 兜底。HTTP 429 / 上游「频繁」给专属中文「操作过于频繁，请稍后再试」；兜底固定「请求失败」，**不把原始 `err.Error()` 上屏**，技术细节只进脱敏日志 |

## 8. 缓存

| 缓存 | 键 | 策略 |
| --- | --- | --- |
| 封面 `image.Image`（已缩放） | 封面 URL 的 SHA-256 + 目标像素尺寸 `(w,h)` | 内存字节 LRU，默认 48MiB，可配 32–64MiB；按总字节淘汰，不按条数 |
| 歌词 | `hash + album_audio_id` | 目标为内存 LRU + 磁盘缓存；当前只在本次运行内用内存 map 缓存，磁盘缓存未实现 |
| 列表（推荐/歌单/FM） | 接口 + 用户 + 分页 | 目标为内存 TTL 数分钟；手动刷新绕过；当前未实现 |
| 播放 URL | 当前播放会话 | **不缓存**；只在当前曲目持有，切歌/失败重新取链，不落盘 |
| 音频数据 | `hash` + 音质 | 可选磁盘分片/整文件缓存，仅已完成曲目，LRU 淘汰；当前未实现 |

封面缓存（`internal/imagecache/cache.go`）的具体约束：

- **键**=`sha256(URL)` + `w`×`h`；缓存里不保留带鉴权参数的完整 URL。同一 URL 可按不同目标尺寸各存一份缩放结果。
- **单飞**：按 URL 合并并发请求，同一 URL 同时只发一次下载；不同尺寸共享原图，各自缩放后入缓存。无等待者时取消共享请求。
- **下载**：默认 `http.Client` 超时 15s；单张上限 16MiB（`DefaultMaxDownloadBytes`）；信号量限制并发，默认 4、最大 16（`DefaultConcurrency`）。
- **格式**：PNG/JPEG/GIF/WebP；WebP 由 `golang.org/x/image/webp` 注册解码器。缩放用 Catmull-Rom，输出 RGBA。
- **主色**：`Cache.Dominant`/`Cache.Accent` 复用 `internal/theme` 的取色与明暗适配，避免二次解码。
- **错误**：`ErrInvalidRequest`、`ErrFetch`、`ErrHTTPStatus`、`ErrNotImage`、`ErrTooLarge`、`ErrDecode`，调用方用 `errors.Is` 分类后转成状态栏文案。
- **状态**：`Stats()` 暴露条目数、字节数、上限、命中/未命中/淘汰次数与在途下载数，供状态栏与基准使用。
- **接入**：TUI 由 `WithImageCache` 注入缓存，右栏封面目标 8×4 字符格、沉浸页按布局计算；字符格按 8×16 像素换算请求尺寸，`View` 只把已缓存的 `image.Image` 放进 `tea.View.Images`。账号头像、歌单封面仍是文字占位。

原则：URL 带时效与鉴权参数，长缓存必然过期并留下会话痕迹；值得缓存的是字节与解析后的结构，不是带 token 的地址。

## 9. 持久化与安全

| 内容 | 路径 | 权限 |
| --- | --- | --- |
| 设置 | `~/.config/kgo-tui/config.*` | 0644 |
| 音量 | `~/.config/kgo-tui/volume.json` | 0644，原子写 |
| 会话 / Token / Cookie | `~/.config/kgo-tui/session.json` | 0600，目录 0700 |
| 多账号列表 / 各账号会话 | `~/.config/kgo-tui/accounts/`（`accounts.json`、`session-<userid>.json`） | 0600，目录 0700 |
| 桌面通知开关 | `~/.config/kgo-tui/desktop.json` | 用户维护，缺失用默认值 |
| 本地播放历史 | `~/.local/share/kgo-tui/history-<userid>.json`（未登录 `history-anonymous.json`） | 0600，目录 0700，原子写 |
| 封面、歌词、音频缓存 | `~/.cache/kgo-tui/` | 0700 |
| 队列快照等数据 | `~/.local/share/kgo-tui/` | 0700 |
| 日志 | `~/.local/share/kgo-tui/logs/` | 0700，按日轮转 |

- 路径尊重 `XDG_CONFIG_HOME` / `XDG_CACHE_HOME` / `XDG_DATA_HOME`，缺省回落 `~`。
- **音量持久化**：不改 `config.Settings` 的既有字段与文件格式，把 0–100 的音量单独写入同目录 `volume.json`（`{"volume": 60}`，0644，「临时文件 + rename」原子写）。原因：设置文件已被用户与旧版本共用，新增字段会让旧版本回写时丢失；独立文件也让音量可以每次调整即时保存而不重写整份设置。启动时 `cmd` 读取并 `WithVolume` 注入、同步 `Playback.SetVolume`；TUI 通过可选 `VolumeStore` 接口写入，未实现该接口时只在本次运行内生效。文件缺失用默认 60，解析失败提示一次并回落默认，退出 `Flush` 只在读取成功时重写，避免覆盖仍有效的旧文件。后续若把音量并入设置，需要一次迁移：读 `volume.json` → 写入新字段 → 删除旧文件。
- **历史文件**：`history.PathForUser` 把 userID 规范成安全文件名片段（仅字母/数字/`-`/`_`，其余替换为 `_`，空 ID 用 `anonymous`）；`UserStore` 对同一路径复用同一个 `Store`，读-改-写加锁串行；文件损坏返回可读错误且**不覆盖原文件**，调用方退回内存记录并提示用 `x` 清空重建。
- 日志禁止出现 Token、Cookie、带查询串的播放 URL、手机号、二维码 key 原文；脱敏在日志层统一做：URL 只留 host+path，凭证只留前 4 位。
- 会话用「临时文件 + rename」原子写，解析失败按未登录处理，不崩溃、不覆盖旧文件；异常退出与 `Ctrl+C` 走同一清理路径（恢复终端、关闭设备、flush 配置）。

## 10. 性能预算

| 项 | 预算 | 备注 |
| --- | --- | --- |
| 帧间隔（沉浸播放） | 60ms | 频谱与逐字歌词 |
| 帧间隔（普通播放） | 250ms | 进度条与状态栏 |
| 帧间隔（空闲/暂停） | 900ms | 暂停不驱动动画 |
| 空闲 tick | 停止 | 无播放、无加载、无倒计时就不发 `tea.Tick`；频谱 ticker 此时也挂起 |
| 封面解码 | 每张一次 | 按目标格尺寸缩小后缓存，View 只取引用 |
| 频谱 | ≤30fps | 34ms（29.41fps）；空闲且无新样本时挂起 ticker，慢帧不积压 |
| 封面缓存命中 | ~0.32–0.37µs/op | `BenchmarkCacheHit`：176 B/op、2 allocs/op（i5-1240P，Go 1.27.4；48×48 命中，不含网络与解码；实测 359–467ns） |
| 启动到首帧、稳态 RSS、二进制体积 | 待实测 | 不编数字；目标是网络与声卡不阻塞首帧，缓存上限与解码库决定资源占用 |

## 11. 测试策略

- **协议层**：端点与参数用 golden test（请求快照），签名只验证「输入→输出」确定性，不写死密钥；响应解析用上游真实样例裁剪成 fixture。
- **对拍**：开发期用 `MakcRe/KuGouMusicApi`（MIT）跑同一请求，比对关键字段映射；Node 不进运行时，CI 不依赖 Node。
- **播放层**：短样本验证采样率/声道/时长；`Seek` 断言帧级误差；首块未到、中途断流、EOF 各有用例。解码不依赖声卡，输出抽象成可替换 `Sink`。
- **TUI**：以纯文本帧快照为主（固定宽高 + 固定数据，断言 `View()` 文本），窄/宽/极窄各一组；断言模态打开时页面快捷键失效。
- **状态机**：代次丢弃、播放失败不跳歌、写操作不重试，表驱动覆盖。
- **竞态与泄漏**：`go test -race` 全量；`Close()` 后播放 goroutine 与 tick 必须退出（WaitGroup 或 goleak 断言）。提交门禁：`go vet ./...` + `gofmt -l .`。

## 12. 关键决策

| 决策 | 选择 | 理由 | 代价 |
| --- | --- | --- | --- |
| 数据层 | 纯 Go 重实现协议子集 | 单二进制、无 Node 运行时、错误可分类、可直接单测 | 协议变更自己跟；Node 只作对拍 |
| 播放层 | 纯 Go 解码 + oto 输出 | 能拿到 PCM（频谱/逐字歌词），seek 与缓冲可控，无外部进程 | 格式覆盖靠自己，解码正确性要测 |
| Node / mpv | 不作默认，mpv 仅作格式回退 | 常驻进程带来生命周期、socket、打包负担 | 少数格式可能播不了 |
| cgo | 不用 | 交叉编译与静态链接简单，CI 无 C 工具链要求 | 运行期依赖系统 ALSA/Pulse 库（见 §13） |
| 定位 | 只做概念版 lite | 协议面小、页面少、能真正做完 | 放弃标准版与多音源的想象空间 |
| 渲染 | 全交给 Bubble Tea / Lip Gloss | v2 已含画布、差量、图片协议、输入解析、宽度 | 深度定制要等上游 |
| 音频隔离 | `internal/audio` 只暴露 `Sink` | 无声卡环境仍能构建与开发 UI | 多一层封装 |

## 13. 待确认

- **音频输出运行期依赖**：oto 动态加载 ALSA，机器上需要 `libasound` 或 PulseAudio/PipeWire-Pulse 兼容层；纯 PipeWire 无 pulse 兼容时的行为待实测，必要时优先 PulseAudio 后端。
- **真实扫码登录**：自动化只覆盖状态机与二维码解析；已在真机用真实酷狗账号走通「扫码 → 待确认 → 成功 → 资料/每日推荐/歌单刷新」，重启恢复与真实 token 失效、账号权限待继续实测。二维码 URL 已补平台 `appid`。
- **格式与音质**：v1 承诺 128/320/FLAC 的 MP3/FLAC 解码；Hi-Res 明文链（`/v5/url` + `quality=high`，需 `hash_high`）已实网验证，但设置页未提供入口；`/v6/priv_url` 只回加密条目、不可直接播放；DSD 等待验证。
- **FM 与探索**：已实现。FM 用 `mark_list/sync_point/song_pool_id` 游标推进，喜欢/不喜欢/完成都会上报；探索三栏目与二级页已接线，`3104` 频道卡片仍按空卡降级、不做入口。FM 红心走 FM 上报，与「我喜欢」歌单不是同一套。
- **短信登录**：协议与 UI 已实现，真实短信到达、限流与手机号关联多账号仍待真机。
- **歌单写操作**：v1 做加歌/删歌/收藏；新建/删除歌单与云歌单加密（AES/RSA）界面未做。
- **VIP 曲目**：无权限时隐藏、置灰还是允许试听；需要上游明确错误码。
- **「我喜欢」定位**：上游没有独立 like 端点，`listid` 也不保证固定；当前按歌单名「我喜欢 / 默认收藏 / 红心」评分定位，需登录态实测确认名称与 `listid` 是否稳定。
- **歌单响应形状**：`/v7/get_all_list`、`/v4/get_list_all_file_v3` 的 `data.info/lists/list/songs` 字段形状来自当前样例；分页 `total/count` 缺失时按整页判定，需真实账号验证。
- **搜索结果数量（歌单）**：歌曲搜索已接上游 `total`；`/v1/search/special` 的 `total` 尚未接入，歌单结果仍显示本页条数，字段与口径待真实响应确认。
- **二维码 TTL**：服务端未在 key 响应返回过期时间，当前本地按 2 分钟展示；真实有效期与轮询到过期的行为待登录态实测。
- **取链 `ExpiresAt`**：由 URL 的 `ct` 签名时间戳 + 推断 1 小时得出，真实过期时长与 401/403 表现待实测。
- **真实声卡**：oto/ALSA 与 PipeWire-Pulse 下的首播、暂停、Seek、音量与设备热插拔未在真机验收。
- **VBR Seek 误差**：MP3 VBR 用 Xing 时长 + 字节比例估算，实际误差是否超过 50ms、是否应退回重建连接待实测。
