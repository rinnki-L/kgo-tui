# kgo-tui 桌面集成：M1/M2 已实现与可行性评估（phase 2）

本文评估 MPRIS、系统媒体键、桌面通知、托盘与自动更新，给出「做 / 不做 / 条件做」的结论、Go 生态中的真实库、Linux 现实约束，以及可以直接排期的架构落点。**MPRIS 的 M1 与桌面通知的 M2 均已落地（分别见「M1 已实现」「M2 已实现」小节），下文 §1–§11 保留完整的评估与取舍分析，作为后续阶段的依据，不因实现完成而删除。** 结论以评估基线 `b3069c0` 的 `Playback`/`Queue`/TUI 能力为准（评估期间仓库继续有提交，若后续播放接口变化需复核 §3.2）。

前置约束来自项目本身：

- 单进程、单二进制、无本地 HTTP 服务、无 Node/mpv 常驻（`docs/architecture.md` §1）。
- 纯 Go、无 cgo；不能用 C 库或 C 工具链（§12）。
- 终端优先；SSH/无图形会话下也必须完整可用（`docs/features.md` §1）。
- 桌面集成属 phase 2，v1 不验收（`docs/features.md` §2、§8）。
- `internal/tui` 不 import `internal/desktop`；D-Bus 只能通过 `tea.Cmd`/`tea.Msg` 与主循环交互。

## M1 已实现（落地状态）

MPRIS 的 M1 已落地并随 `cmd` 装配进入主二进制；`d2b4fb4` 完成 TUI `DesktopPort` 接线。下面只记录**实际落地、已知偏差、仍未做项与下一步**；评估过程、库选型与体积取舍仍见 §1–§11。

**实际落地**

- `internal/desktop`（`456b1e3`）：依赖 `github.com/godbus/dbus/v5`，导出 Root（`org.mpris.MediaPlayer2`）、Player（`org.mpris.MediaPlayer2.Player`）、Properties（`org.freedesktop.DBus.Properties`）与 Introspectable（`org.freedesktop.DBus.Introspectable`）；提供元数据、`Position`、`PlaybackStatus`，以及 `PlayPause`/`Seek`/`SetPosition`/`SetVolume` 控制。连接失败静默降级；目标总线名被占用时回退到 `org.mpris.MediaPlayer2.kgo-tui.instance<pid>`。
- `cmd` 装配（`982bf72`、`7faa68e`）：启动时尝试 `desktop.Start`，失败只记日志不影响 TUI；退出走幂等 `Close`（`sync.Once`）；版本号可由 `-ldflags "-X main.buildVersion=..."` 注入；后台每 500ms 轮询播放快照发布给 MPRIS，并把桌面请求桥接到现有 `Playback` 的基础控制；`KGO_DESKTOP=off` 可整体关闭。
- `PlaybackStatus` 已按 §3.2 的映射表把内部六态收敛为 `Playing`/`Paused`/`Stopped` 三态。
- 体积实测：+2,334,720 B（+20.7%），与 §3.5 的「+20% 左右」量级一致。

**已知偏差（§3.2 的有意偏离与实现取舍）**

- `mpris:trackid` 路径用下划线：`/com/kugou/kgo_tui/track/<hash>`（D-Bus 对象路径元素只允许 `[A-Za-z0-9_]`，模块名的连字符必须换成下划线）。
- M1 不提供 `mpris:artUrl`（可选字段，见 §3.2/§3.3）。
- `Stop` 用「暂停 + `Seek(0)`」近似，上报暂停态而不是 `Stopped`。
- 属性接口为手写实现（未用 `prop`/`introspect` 子包）：`Position` 每次必须直接读注入的 `Playback.Position()` 实时值，不能读滞后快照。

**DesktopPort 已接线（`d2b4fb4`）**

- `Next` / `Previous` / `SetShuffle` / `Quit` 已改为经 `program.Send` 进入 TUI 主循环，复用键盘同一套播放/队列路径；不再只记录说明。
- 曲目元数据由 TUI `DesktopPort.Publish` 发布，标题/歌手/专辑、`CanNext`/`CanPrev`/`CanSeek` 与 `SeekSeq` 均随快照更新；`cmd` 临时 seek 序号被 TUI 的显式 seek 记录取代。
- 私有总线测试 `TestDesktopNextPrevThroughPrivateBus` 覆盖队列实际前进/后退。

**下一步**

- 真机验证 KDE/GNOME/蓝牙 AVRCP 的媒体键与元数据展示（D-Bus 集成测试只覆盖私有总线）。
- M2：桌面通知（切歌 / 播放失败，见 §5）已于 `b4a80ca` 落地，见「M2 已实现」小节。
- M3：版本检查（见 §7.2），需先有 Release；`buildVersion` 已可由 ldflags 注入，但检查逻辑尚未实现。

## M2 已实现（落地状态）

桌面通知的 M2 已随 `b4a80ca` 落地并装配进主二进制。下面只记录**实际落地、实现偏差与未接线项**；选型、触发与限流建议、测试方案仍见 §5，不因实现完成而删除。

**实际落地**

- `internal/desktop/notify.go`（`b4a80ca`）：`Notifier` 直连 `org.freedesktop.Notifications`，`StartNotifier` 先用 `NameHasOwner` 确认通知服务存在；服务不在或总线不可用则连接失败，由 `cmd` 静默降级，不影响 TUI 启动。`Notify` 只入队（容量 16，满则丢弃并记日志），D-Bus 调用在独立 worker 串行执行，不阻塞 UI。
- 调用符合 §5.2 的形态：`app_name="kgo-tui"`、复用上次返回的 id 作 `replaces_id`、`app_icon="kgo-tui"`、`actions=[]`、`hints` 带 `urgency` 与 `desktop-entry`、`timeout=5000` ms。切歌 `summary="正在播放"`、`body="标题 — 歌手 · 专辑"`；错误 `summary="kgo-tui 播放失败"`、`body` 为已脱敏中文原因（**不含原始 error、URL、token**）。
- 限流按**同摘要 5 秒去重**（`notificationDedupe`），同一摘要复用 `replaces_id` 合并展示；这是与 §5.3 初步建议的偏差，并未实现「切歌 500–750ms 合并 / 错误 30 秒去重」。单次调用 2 秒 context 超时（`notificationCallTimeout`）；首次发送失败（服务消失 / 权限拒绝）后本进程内禁用通知，只记一条日志。
- `cmd` 触发点（`cmd/kgo-tui/desktop.go`）：每 500ms 轮询播放快照时，`notifyPlayback` 只在状态**跃迁到 Error** 时发一次中文原因通知（未登录 / 无版权 / VIP-only 等，兜底不回显原始错误），持续 Error 或重复轮询不重复弹——**已生效**。切歌路径 `rememberTrack` 在「曲目 ID 变化且进入 Playing 态」且开关开启时调用 `Notifier.Notify`。
- 配置（`internal/desktop/notify_config.go`）：独立 `~/.config/kgo-tui/desktop.json`（由 `cmd` 读取，不并入整文件回写的 `config.json`），只有两个字段——`enable_notifications`（总开关，默认 `true`）与 `notify_track_change`（切歌通知，默认 `false`）。错误通知随总开关开启、默认开，**没有单独的 `notify_errors` 字段**。文件缺失或解析失败都回退默认值（解析失败只记一次性警告，不覆盖原文件）；`KGO_DESKTOP=off` 同时关闭通知（整个桌面集成跳过）。
- 测试（`b4a80ca`）：私有 `dbus-daemon` + 假 `org.freedesktop.Notifications` 服务集成测试，覆盖调用参数、同摘要去重与服务缺失降级；通知映射与配置默认值有纯函数单测。

**限制 / 未接线项**

- **切歌通知已生效（默认关闭）**：触发点在曲目快照 `Publish`（TUI `DesktopPort.Publish` → `desktopRuntime.Publish` → `rememberTrack`）；`DesktopPort` 已接线（`d2b4fb4`），把 `notify_track_change` 设为 `true` 后，进入 Playing 且曲目 ID 变化时发通知。
- 去重粒度是「同摘要 5 秒」，与 §5.3 的初步建议不同；若真机上觉得吵或漏报，再按实际体验调整。
- 托盘、自更新 / 版本检查仍未实现（见 §6、§7），不属于 M2。

**下一步**

- TUI `DesktopPort` 接线（§8.2）：补齐队列动作与曲目元数据，同时让切歌通知生效。
- M3：版本检查（见 §7.2），需先有 Release；检查逻辑尚未实现。

## 1. 结论速览

| 项目 | 结论 | 一句话理由 | 建议阶段 |
| --- | --- | --- | --- |
| MPRIS（D-Bus） | **做** | Linux 桌面媒体控制的事实标准；纯 Go 可实现，无 cgo；无 D-Bus 时静默降级 | M1 |
| 系统媒体键 | **只做 MPRIS，不直接抓键** | KDE/GNOME/蓝牙 AVRCP 都消费 MPRIS；直接抓键要 X11 或 Wayland portal，破坏终端边界 | M1 随 MPRIS 获得，不单独做 |
| 桌面通知 | **M2 已实现** | 只做「切歌 / 播放失败」两类，默认切歌关、错误开，可整体关闭；D-Bus 直连，不调 `notify-send`；`DesktopPort` 接线后切歌通知可用 | M2 |
| 托盘 | **不做** | 终端应用没有可恢复的 GUI 窗口；图标/DesktopEntry/生命周期成本高，tmux/systemd 是更好的常驻方案 | 不排期 |
| 自动更新（自替换二进制） | **不做** | 包管理器所有权、签名信任与回滚风险远大于收益 | 不排期 |
| 版本检查（只提示新版） | **条件做** | 无副作用，但仓库当前没有发布产物，需先有 Release | M3 |
| 新增依赖 | 仅 `github.com/godbus/dbus/v5` | 纯 Go，`CGO_ENABLED=0` 可构建；已实测 | M1 |

## 2. 现状与约束（为什么这些结论成立）

当前播放能力面只有一个窄接口（`internal/player/playback.go`）：

```go
type Playback interface {
	Load(ctx context.Context, src kugou.AudioSource) error
	Play() error
	Pause() error
	Seek(d time.Duration) error
	SetVolume(v float64)
	Position() time.Duration
	State() PlayerState
	Spectrum() []float32
	Close() error
}
```

- 没有 `Stop()`，没有「已停止但仍有当前曲目」的状态；`PlaybackStatus` 只能从 `Idle/Loading/Playing/Paused/Stalled/Error` 推导。
- 曲目元数据在 `tui.Model`（`nowSong`、`queue`）里，不在 `Playback`；`Queue` 提供 `Next`/`Prev`/`PeekNext`/`Current`/`Shuffle`/`SetShuffle`（`internal/player/queue.go`），TUI 已有 `skipTrack(±1)` 与 `seekTo`。
- `Position()` 是无锁原子读，本来就是给帧循环高频调用的（`internal/player/engine.go`），可以直接给 D-Bus 属性读取，不必把位置写回 TUI 快照。
- `Version` 目前是 `const`（`internal/tui/model.go`），不是可由 `-ldflags` 注入的变量；任何版本检查都要先改这一处。
- 配置 `config.Settings` 是整文件 JSON 重写（`internal/config/settings.go`）；旧版本回写会丢掉新字段——这与 `volume.json` 单独存放的理由相同（`docs/architecture.md` §9）。桌面集成的开关也应使用独立文件。

## 3. MPRIS（D-Bus）

### 3.1 协议范围

规范：<https://specifications.freedesktop.org/mpris-spec/latest/>（Root 接口为 `org.mpris.MediaPlayer2`，播放控制为 `org.mpris.MediaPlayer2.Player`；两者都通过 `org.freedesktop.DBus.Properties` 访问属性）。

最小可用对象：

- 总线名：`org.mpris.MediaPlayer2.kgo-tui`
- 对象路径：`/org/mpris/MediaPlayer2`
- Root 接口：`Identity`（`"kgo-tui"`）、`CanQuit=true`、`CanRaise=false`、`CanSetFullscreen=false`、`HasTrackList=false`、`DesktopEntry`（仅当安装了 `.desktop` 时填 `"kgo-tui"`，否则空串）、`SupportedUriSchemes=[]`、`SupportedMimeTypes=[]`。
- Player 接口：方法 `Play`/`Pause`/`PlayPause`/`Stop`/`Next`/`Previous`/`Seek`/`SetPosition`/`OpenUri`；信号 `Seeked(int64)`；属性 `PlaybackStatus`、`LoopStatus`、`Rate`、`Shuffle`、`Metadata`、`Volume`、`Position`、`MinimumRate`、`MaximumRate`、`CanGoNext`、`CanGoPrevious`、`CanPlay`、`CanPause`、`CanSeek`、`CanControl`。

`OpenUri` 不做：本应用只在线播放酷狗曲目，没有本地 URI 语义；返回 `org.freedesktop.DBus.Error.NotSupported`，并把 `SupportedUriSchemes`/`SupportedMimeTypes` 留空。

多实例：先请求无后缀总线名；若已被占用（同机开了多个 tmux 会话），退到 `org.mpris.MediaPlayer2.kgo-tui.instance<pid>`。副作用是 KDE 的媒体小部件可能会列出多个条目；这是多实例的真实反映，不隐藏。单实例时保持干净的名字。

### 3.2 能力映射与缺口

| MPRIS 能力 | 现有落点 | 缺口 | 决策 |
| --- | --- | --- | --- |
| `Play` / `Pause` / `PlayPause` | `Playback.Play`/`Pause`，TUI 已有播放/暂停切换 | 无 | **M1 做**：动作进 `Update`，与键位走同一路径 |
| `Next` / `Previous` | `Queue.Next`/`Prev` + `tui.skipTrack(±1)` | `Queue` 没有 `PeekPrev`；`CanGoPrevious` 只能按「队列非空 / `Index()>0`」判断 | **M1 做**；`CanGoPrevious` 在队列非空时为 `true`（规范允许不确定时置 true） |
| `Stop` | 无 `Playback.Stop`，无 stopped 状态 | 规范要求 `Stop` 后 `PlaybackStatus="Stopped"`、`Play` 从曲首开始；现有模型没有这个状态 | **条件做**：M1 用「暂停 + `Seek(0)`」近似，上报 `Paused` 并在文档标明偏离；只有真实用户需求出现，才为 `Playback` 增加 `Stop()` 与 TUI 停止态（会牵动 Fake/Engine/所有测试） |
| `Seek` / `SetPosition` | `Playback.Seek`、`tui.seek`/`seekTo`，`Seek` 等 ack | `SetPosition` 要校验 `TrackId` 是否当前曲目（stale 调用忽略） | **M1 做**；偏移与目标位置都 clamp 到 `[0, duration]` |
| `Metadata` | `kugou.Song{Hash,Title,Artists,Album,Duration}` | 无本地封面路径（`imagecache` 只有内存图，不落盘）；无 `mpris:trackid` | **M1 做基础元数据**，`mpris:artUrl` 暂不提供（可选字段）；`trackid` 用 `/com/kugou/kgo-tui/track/<hash>`。若要封面，先在 `~/.cache/kgo-tui/cover/<hash>.png` 落盘再给 `file://`，这是 M4 条件任务 |
| `Position` | `Playback.Position()` 原子读 | 无 | **M1 做**：属性 getter 直接读注入的 `func() time.Duration`，不发 `PropertiesChanged`（规范明确 Position 变化不发该信号） |
| `Seeked` | `Seek` 同步返回，TUI 知道新位置 | 没有事件源 | **M1 做**：TUI 发布快照时带 `SeekSeq`；desktop goroutine 检测序号变化后发 `Seeked(position)`。自然播放推进不产生信号 |
| `Volume` | `Playback.SetVolume`（0..1）+ `volume.json` | MPRIS 写入要走 TUI 才能持久化 | **M1 做**：动作 → `Update` → `SetVolume` + `VolumeStore`；负值 clamp 到 0，>1 clamp 到 1 |
| `Shuffle` | `Queue.SetShuffle` + 设置持久化 | TUI 现在只有切换键，没有「显式设为 true/false」的入口 | **M1 做**：新增显式设置分支，沿用现有持久化路径 |
| `LoopStatus` | 队列播完即停，不循环 | 无循环模式 | **不做**：只读返回 `"None"`；写入忽略并返回 `None`（不做假循环） |
| `Rate` / `MinimumRate` / `MaximumRate` | 无变速 | 无 | **不做**：全部返回 `1.0`，写入忽略 |
| `CanControl` / `Can*` | 由 `Queue`、`Duration`、当前曲目推导 | `Loading`/`Stalled`/`Error` 到三态 `PlaybackStatus` 的映射需定规则 | **M1 做**：见下 |
| Root `Quit` | TUI 已有退出确认 | 无 | **M1 做**：`Quit` 只发一个动作，`Update` 打开现有退出确认，不绕过用户确认 |
| Root `Raise` | 终端应用 | 无可靠办法把终端窗口提到前面（Wayland 没有通用激活接口） | **不做**：`CanRaise=false` |

`PlaybackStatus` 映射建议（规范只有三个值）：

| 内部状态 | MPRIS | 理由 |
| --- | --- | --- |
| `StatusPlaying`、`StatusLoading`、`StatusStalled` | `"Playing"` | 用户已按下播放；桌面控件应显示「正在播放」而不是「已暂停」 |
| `StatusPaused`、`StatusError` | `"Paused"` | 有当前曲目但不在出声；错误态保留可重试 |
| `StatusIdle`、无当前曲目 | `"Stopped"` | 没有当前曲目，`Metadata` 为空 map |

`CanPlay`/`CanPause` = 有当前曲目；`CanSeek` = `Duration>0` 且当前曲目可定位；`CanGoNext` = `Queue.PeekNext()` 成功；`CanGoPrevious` = 队列非空。所有 `Can*` 在 `CanControl=true` 时按规范联动。

### 3.3 元数据键

`Metadata` 是 `a{sv}`；键名与类型按 MPRIS 规范：

| 键 | D-Bus 类型 | 来源 | 备注 |
| --- | --- | --- | --- |
| `mpris:trackid` | `o` | `/com/kugou/kgo-tui/track/<hash>` | 有当前曲目时必填；不能以 `/org/mpris` 开头 |
| `mpris:length` | `x` | `Song.Duration` 换算微秒 | 未知时长时不填 |
| `xesam:title` | `s` | `Song.Title` | |
| `xesam:artist` | `as` | `Song.Artists` | 空时填空数组，不要填 `[""]` |
| `xesam:album` | `s` | `Song.Album` | 空时省略 |
| `mpris:artUrl` | `s` | 暂不提供 | 见 3.2；不要放带签名/查询参数的酷狗 URL |

隐私：`Metadata` 会暴露给同一用户会话内的任何进程（这是 MPRIS 的设计），因此只放标题/歌手/专辑与曲目 hash，**不放** token、播放 URL、手机号、二维码 key。通知同理。

### 3.4 线程边界与时序

D-Bus 由 godbus 自己的分发 goroutine 驱动。约束：

1. **D-Bus 方法/属性 getter 绝不碰 `tui.Model`。**
   - 属性 getter 只读 `desktop` 自己持有的不可变快照（互斥锁/RWMutex）与注入的 `func() time.Duration`（`Playback.Position`，无锁原子读）。
   - 方法只把 `Request` 写入容量 16 的带缓冲 channel；满了就丢弃并记日志，不阻塞分发 goroutine。
2. **动作只能以 `tea.Msg` 进主循环。**
   `cmd` 里有一条桥接 goroutine：`for req := range svc.Requests() { program.Send(tui.DesktopActionMsg{...}) }`。`Update` 收到后调用现有 `togglePlay`/`skipTrack`/`seekTo`/音量与随机设置方法，返回相应 `tea.Cmd`（取链、持久化都在 Cmd 里）。
3. **发布快照是非阻塞内存写。**
   `Update` 在状态变化后调用 `desktopPort.Publish(state)`；实现只做「复制字段 + 加锁存快照 + 非阻塞唤醒」，**不做 D-Bus 调用、不写磁盘、不等待**。这是整个桌面集成里唯一允许在 `Update` 里出现的副作用，并且必须是常数时间。
4. **所有 D-Bus 出站写在一个 desktop goroutine 里。**
   该 goroutine 合并快照变化，发 `PropertiesChanged`（状态/曲目/音量/随机/Can* 变化时）与 `Seeked`（`SeekSeq` 变化时）。`Position` 不发信号。通知也在同一 goroutine 或独立 worker 里，带 2s context 超时。
5. **关闭顺序**：`program.Run` 返回 → `desktop.Close()`（取消 context、关闭请求 channel、ReleaseName、关闭连接）→ 其余 `app.Close`。`Close` 幂等，未启动成功时是 no-op。

`Position` 读取的细节：`Playback.Position()` 返回的是原子纳秒值，D-Bus getter 可以在分发 goroutine 直接调用；但只允许读这一个方法，不允许调用 `State()` 之类可能加锁的方法。若担心未来实现变化，注入一个 `Position func() time.Duration` 而不是整个 `Playback`。

### 3.5 库选型（真实模块与验证）

**唯一新增依赖：`github.com/godbus/dbus/v5`。**

- 模块：`github.com/godbus/dbus/v5`，评估时最新 `v5.2.4`（2026-10-13），`go.mod` 声明 `go 1.20`，仅依赖 `golang.org/x/sys`（项目已以 `v0.47.0` indirect 存在，MVS 不会降级）。pkg.go.dev：<https://pkg.go.dev/github.com/godbus/dbus/v5>。
- 纯 Go：模块内唯一的 `import "C"` 在 `transport_unixcred_dragonfly.go`（DragonFly BSD 专用文件）；Linux 构建路径不含 cgo。已实测 `CGO_ENABLED=0 go build` 通过（见 §11）。
- 附带子包：`github.com/godbus/dbus/v5/prop`（`org.freedesktop.DBus.Properties` 的标准实现）与 `.../introspect`（`Introspectable` 的 XML）。建议用它们，而不是手写 Properties：少 100 多行、类型检查更可靠；代价约 0.1 MiB 体积（见下）。pkg.go.dev：<https://pkg.go.dev/github.com/godbus/dbus/v5/prop>。
- 不选 `github.com/esiqveland/notify`（通知封装）：它本身依赖 godbus，额外带来 manager/信号处理；本应用只调用一次 `Notify`，直连更简单。pkg.go.dev：<https://pkg.go.dev/github.com/esiqveland/notify>。
- 不选任何 C 绑定库（libdbus、GLib）：违反无 cgo 约束，且运行期多一层系统依赖。

**体积（实测，不是估算）**：在干净 HEAD（`git archive b3069c0`）上，用
`CGO_ENABLED=0 go build -trimpath -ldflags "-s -w"` 构建：

| 构建 | 字节数 | 相对基线 |
| --- | --- | --- |
| 基线 `cmd/kgo-tui` | 11,264,263 | — |
| 仅客户端（连接 + 一次 `ListNames` 调用） | 11,530,503 | +266,240 B（+0.25 MiB，+2.4%） |
| MPRIS 服务端（手写 Properties） | 13,545,735 | +2,281,472 B（+2.18 MiB，+20.3%） |
| MPRIS 服务端（`prop` + `introspect`） | 13,660,423 | +2,396,160 B（+2.29 MiB，+21.3%） |

解释：`godbus` 自身符号约 123.5 KiB；体积增长主要来自 `Export`/反射把一批原本被链接器裁掉的 stdlib 方法重新变为可达（实测现象，不同最终实现会有小幅差异）。**结论**：MPRIS 的静态体积成本约 2.2–2.3 MiB（+20% 左右），是本方案最显著的代价；如果维护者认为不可接受，MPRIS 应作为构建标签/可选发行版，而不是无条件进主二进制。这一点必须在 M1 开工前确认。构建标签方案本身会带来「双二进制」，与「单二进制」目标冲突，默认不建议。

### 3.6 测试与 CI

**单元测试（必须）**

- 元数据映射：空曲目、无专辑、多歌手、时长 0、hash 为空。
- 状态映射表、`Can*` 推导、`Seek` offset 的 clamp 与负值、`Volume` 越界、`SetPosition` 的 stale `trackId`。
- 纯函数，不需要 D-Bus。

**集成测试（必须，可跳过）**

做法（本机已验证可行）：测试启动一个私有会话总线，不碰用户真实会话：

```bash
dbus-daemon --session --print-address=1 --nofork --address=unix:path=$TMPDIR/bus
```

`desktop.Service` 提供 `WithAddress(string)` 测试选项，内部用 `dbus.Connect(addr)`（`conn.go:158`）而不是读全局环境；测试客户端同样 `dbus.Connect(addr)`。这样测试之间不需要改 `DBUS_SESSION_BUS_ADDRESS`，可以 `t.Parallel`。

已验证的最小闭环（本次评估实际跑过）：

- 启动私有 `dbus-daemon`；
- `godbus` 导出 `/org/mpris/MediaPlayer2`、请求 `org.mpris.MediaPlayer2.probe`（返回 `primary owner`）；
- `gdbus introspect` 能看到 Player 方法与 `Seeked` 信号；
- `gdbus call ... PlayPause` 成功触发 Go 方法。

测试用例：

1. 启动后总线名存在、Root/Player 属性类型正确、`Metadata` 的 variant 类型符合规范。
2. `Publish` 状态变化后，客户端收到 `PropertiesChanged`；`Position` 变化不发信号。
3. `SeekSeq` 递增后收到 `Seeked(position)`。
4. 客户端调用 `PlayPause` 后 `Requests()` 收到对应请求；channel 满时丢弃而不是阻塞（可构造）。
5. `Close()` 后 `NameHasNoOwner` 为 true，再 `Start` 能重新拿到名字。
6. 通知：先在私有总线上注册假 `org.freedesktop.Notifications`（导出 `Notify`），断言 `app_name`/`summary`/`body`/`replaces_id`/`timeout`；服务缺失时只禁用通知，不影响 MPRIS。
7. 无总线：`WithAddress("unix:path=/nonexistent")` 返回错误，`Start` 调用方静默降级，不 panic。

**CI 影响**

- 现有 CI 是 `ubuntu-latest`（`.github/workflows/ci.yml`），只跑 build/test/vet/gofmt。godbus 的编译与单元测试不依赖任何系统服务，CI 无新增系统依赖。
- 集成测试依赖 `dbus-daemon`。本机 `dbus-daemon 1.16.6` 已验证；**GitHub `ubuntu-latest` 镜像是否预装 `dbus-daemon` 未验证（标「待验证」）**。建议：
  - 测试开头 `exec.LookPath("dbus-daemon")`，不存在则 `t.Skip`；
  - CI 增加一个可选步骤 `command -v dbus-daemon || sudo apt-get install -y dbus`（或 `dbus-daemon` 已在镜像内，则无需改 CI）；
  - 集成测试单独文件/短超时，失败时保留 daemon 日志，避免拖慢主测试。
- `go test -race ./...` 不受影响；`internal/desktop` 的 goroutine 必须能被 `Close` 收干净，否则加 goleak 断言。

**人工验收（真机桌面）**

```bash
# 需安装 playerctl（本机当前未安装，待验证）
playerctl -l
playerctl -p kgo-tui status
playerctl -p kgo-tui metadata
playerctl -p kgo-tui play-pause
playerctl -p kgo-tui next
gdbus introspect --session -d org.mpris.MediaPlayer2.kgo-tui -o /org/mpris/MediaPlayer2
```

KDE 媒体键、GNOME 顶栏、蓝牙耳机 AVRCP（经 `mpris-proxy`）都消费 MPRIS，不需要额外适配。

## 4. 系统媒体键

**结论：只做 MPRIS，不直接抓键，不引入 X11 依赖。**

理由与 Linux 现实：

- 桌面媒体键由桌面环境的快捷键服务转发（KDE 的 kglobalaccel、GNOME 的 gsd-media-keys 等），最终落到当前 MPRIS 播放器；这是标准路径。
- 蓝牙耳机/键盘的 AVRCP 也通过 BlueZ 的 `mpris-proxy` 进入 MPRIS，不经过应用。
- 直接抓键有两个互斥实现：
  - X11：`XGrabKey`，需要 X11 连接；Wayland 下不生效；纯 Go 有 `github.com/jezek/xgb`，但引入一套窗口系统依赖，且和「终端应用」边界冲突。
  - Wayland：只能走 `org.freedesktop.portal.GlobalShortcuts`（xdg-desktop-portal），需要用户授权、portal 版本支持，且不同合成器实现不一；为几个媒体键引入 portal 不值得。
- 终端复用器（tmux/screen）或终端本身可能吞掉媒体键，这属于用户环境问题，应用侧无法可靠修复。

因此：媒体键验收合并到 MPRIS 验收（§3.6），不新增代码、不新增依赖、不新增权限。

## 5. 桌面通知

**结论：M2 已实现——只发「切歌」与「播放失败」，D-Bus 直连 `org.freedesktop.Notifications`，不调 `notify-send`，可整体关闭；落地状态见「M2 已实现」小节，下文 §5.1–§5.4 保留原评估分析。**

### 5.1 为什么不用 `notify-send`

- 子进程带来额外的进程生命周期、PATH 依赖（最小系统/SSH 环境可能没有）、参数转义与错误语义不稳定（退出码不等于通知被展示）。
- 无法控制 `replaces_id`（连续切歌会堆一列通知），拿不到通知 id，也无法合并。
- 违反「不把外部进程作为运行时依赖」的项目约束。

直连 D-Bus 只需一次方法调用；通知服务不存在时静默禁用即可。

### 5.2 调用形态

`org.freedesktop.Notifications.Notify` 签名：
`(s app_name, u replaces_id, s app_icon, s summary, s body, as actions, a{sv} hints, i timeout) -> u id`。
规范：<https://specifications.freedesktop.org/notification-spec/latest/>。

建议参数：

| 参数 | 值 |
| --- | --- |
| `app_name` | `"kgo-tui"` |
| `replaces_id` | 上一次切歌通知返回的 id；0 表示新通知 |
| `app_icon` | `"kgo-tui"`（仅当安装了同名 `.desktop`/图标），否则空串 |
| `summary` | 切歌：`"正在播放"`；错误：`"kgo-tui 播放失败"` |
| `body` | 切歌：`"标题 — 歌手 · 专辑"`；错误：现有中文错误文案（`errReason` 的结果），**不带原始 error、URL、token** |
| `actions` | 空数组（不提供按钮） |
| `hints` | `urgency`（byte，普通 1 / 错误 2 谨慎使用）、可选 `desktop-entry`=`"kgo-tui"`；不要放封面 URL |
| `timeout` | `5000`（5 秒；`-1` 让服务端决定也可） |

### 5.3 触发与限流

- **切歌**：在曲目真正起播之后触发（现有 `afterTrackStarted` 的 Cmd 路径），不是用户按 `n` 的瞬间；只在该曲目 hash 与「上次已通知 hash」不同时发。快速连按切歌时用 500–750ms 合并（只保留最后一首）。
- **错误**：只在播放失败/登录失效这类需要用户行动的错误上发；同一文案 30 秒内不重复。
- 默认值建议：**切歌通知关闭、错误通知开启**。理由：MPRIS 已让桌面显示「正在播放」；切歌通知在频繁切歌时很吵。两个开关都可在设置里改。
- 通知调用在 desktop goroutine 内异步执行，2s context 超时；首次失败（服务不存在/权限拒绝）后本进程内禁用，只记一次 debug 日志，不打扰用户。
- 无 D-Bus 会话（SSH、纯 TTY）时完全跳过。

> **实现偏差（`b4a80ca`，细节见「M2 已实现」）**：实际去重为「同摘要 5 秒」并复用 `replaces_id`，未实现 500–750ms 合并与错误 30 秒去重；默认值与上述建议一致，但开关落在 `desktop.json` 的 `enable_notifications` / `notify_track_change`，没有设置界面。切歌触发点接在快照 `Publish`，`d2b4fb4` 后 TUI 已调用，开关开启时生效。

### 5.4 库与测试

- 直连 `godbus`，不新增模块；`notify` 封装库（§3.5）不必要。
- 测试用私有总线注册假 Notifications 服务，断言参数（§3.6 第 6 条）。
- 真实桌面上 `notify-send` 可用来对照，但应用不依赖它。

## 6. 托盘

**结论：不做。**

技术可行性先说清楚（避免基于过时认知）：

- `fyne.io/systray v1.12.2` 的 Linux 实现是纯 Go：走 `org.kde.StatusNotifierItem` + `com.canonical.dbusmenu`（D-Bus），不依赖 GTK/appindicator 的 cgo；已实测 `CGO_ENABLED=0` 构建通过。pkg.go.dev：<https://pkg.go.dev/fyne.io/systray>。
- 对比：`github.com/getlantern/systray v1.2.2` 的 Linux 实现是 cgo + appindicator（`systray_linux.c`），在本项目约束下直接出局。pkg.go.dev：<https://pkg.go.dev/github.com/getlantern/systray>。
- 还需要 `org.kde.StatusNotifierWatcher`：KDE 默认有（本机会话已观察到该名字），GNOME 默认没有，需 AppIndicator 扩展。托盘图标需要额外的 PNG/SVG 资源与 `.desktop` 文件。

即使技术上能做，仍然建议不做：

1. **终端应用没有可恢复的 GUI 窗口。** 托盘菜单的「显示/隐藏」无法可靠地把终端窗口带到前台：X11 需要 `xdotool`/窗口 ID，Wayland 没有通用激活协议；结果是一个点了没反应的托盘项。
2. **生命周期语义冲突。** 用户关掉终端，TUI 应该退出；托盘却要求进程常驻。为托盘单独维护「后台进程 + 无 UI」状态，等于新增一个产品模式，超出 phase 2。
3. **打包成本。** 图标、DesktopEntry、AppStream 元数据、不同桌面环境的兼容性，都要长期维护；收益只是「少开一个终端」。
4. **常驻需求已有更好的答案：** tmux/screen 会话，或 systemd user service + `attach`。这些不增加应用代码和依赖。

条件重开：如果将来出现「无终端界面的后台播放/服务模式（daemon + attach）」，托盘才有意义；届时复用 `internal/desktop` 的 D-Bus 连接即可。

## 7. 自动更新

**结论：不做自替换二进制；只做版本检查（条件做，先有 Release 再说）。**

### 7.1 自更新的风险（为什么不做）

- **包管理器所有权**：通过 AUR/发行版安装的二进制位于 `/usr/bin`，自更新会覆盖 pacman/dpkg 记录的文件，造成校验失败、升级冲突；用户也没给应用写系统目录的权限。
- **签名与信任**：自更新必须验证发布签名/校验和，否则一次 CDN/代理/账号泄露就是全用户 RCE。签名公钥要内嵌，密钥轮换、吊销、防降级（anti-rollback）都要设计；这已经是一个独立的安全子系统。
- **原子性与回滚**：下载中断、磁盘满、rename 失败、运行中被替换（Linux 可以 rename 正在运行的文件，但会留下旧 inode 与临时文件）、SELinux/只读文件系统，都需要处理；失败后要能回滚到旧版本。
- **发布渠道**：仓库当前没有预编译产物（`docs/install.md` §1），自更新没有可用的更新源；先做自更新是本末倒置。

Go 生态里确实有纯 Go 方案：`github.com/minio/selfupdate v0.6.0`（pkg.go.dev：<https://pkg.go.dev/github.com/minio/selfupdate>），支持 minisign 验签，模块无 cgo（已探测）。但「库能做」不等于「应该做」；上述产品与供应链问题不会因为库现成而消失。

### 7.2 只做版本检查（M3）

前提：仓库开始发布 GitHub Release（带版本 tag 与校验和）。在此之前不做。

- 启动后延迟（例如 30s）、每天最多一次、后台请求 `https://api.github.com/repos/rinnki-L/kgo-tui/releases/latest`，带 `User-Agent`；未登录 API 限流 60 次/小时/IP，日级缓存足够。
- 解析 `tag_name`，与当前版本比较；**只提示，不下载、不执行**。设置页/状态栏显示「发现新版本 vX.Y.Z」与发行页链接。
- 缓存 `~/.cache/kgo-tui/update-check.json`（0644，含时间戳与最新 tag）；网络失败静默，不重试、不打扰。
- 当前 `Version` 是 `const "0.1.0-dev"`；需要先改成可由 `-ldflags -X` 注入的 `var`，且对 `-dev` 版本跳过检查，否则每个开发构建都会「发现新版本」。
- 开关：`version_check`，默认开；`KGO_DESKTOP=off` 同时关闭（见 §8.5）。
- 测试：`httptest` 返回 releases JSON，覆盖「有新版本 / 同版本 / 预发布 / 非法 tag / 网络失败 / 缓存未过期」。

替代渠道：AUR `kgo-tui` / `kgo-tui-git` 与发行版包（`docs/install.md` §3 已有 PKGBUILD 建议），由包管理器负责更新与回滚。这是本项目应优先投入的方向。

若未来真的要做自更新，最低门槛：显式 opt-in、固定更新源、minisign/Ed25519 验签 + SHA-256、临时文件 + `rename` 原子替换、拒绝在包管理目录写入、失败保留旧二进制、发布页提供手工回滚。默认仍不开启。

## 8. 架构落点

### 8.1 包边界

新增：

```text
internal/desktop/       D-Bus 会话连接、MPRIS 导出、通知发送；只依赖标准库 + godbus
  service.go            连接、生命周期、快照与请求队列
  mpris.go              Root/Player 接口、属性、信号
  notify.go             org.freedesktop.Notifications
  config.go              desktop.json 读取/默认值（或由 cmd 传入，二选一）
```

依赖方向：

- `internal/desktop` → `github.com/godbus/dbus/v5`（及其 `prop`/`introspect`）、标准库。**不 import `internal/tui`、`internal/player`、`internal/kugou`**；位置通过注入的 `func() time.Duration`，状态用自己定义的字符串/枚举。
- `internal/tui` **不 import `internal/desktop`**。它只认识一个本地窄接口（见 8.2），实现由 `cmd` 提供。
- `cmd` 负责装配与双向桥接：TUI 状态 → `desktop.Snapshot`；`desktop.Request` → `tui.DesktopActionMsg`。
- 版本检查不属于 `internal/desktop`（避免把 `net/http` 拉进这个「只依赖 godbus」的包）；放 `cmd` 或将来的 `internal/update`，M3 再定。

`go.mod` 只新增一条直接依赖（`github.com/godbus/dbus/v5 v5.2.4`），`golang.org/x/sys` 已是 indirect，无需新增模块。

### 8.2 TUI 侧接口（草案）

`internal/tui/desktop.go`（新文件，仅类型与窄接口）：

```go
// DesktopState 是 TUI 发布给桌面集成的只读快照；不含 URL、token。
type DesktopState struct {
	HasTrack  bool
	TrackID   string // 由 Song.Hash 派生，不含鉴权信息
	Title     string
	Artists   []string
	Album     string
	Duration  time.Duration
	Status    player.Status // tui 已依赖 player
	Position  time.Duration // 发布时刻的位置，仅用于 Seeked 判定
	Volume    float64
	Shuffle   bool
	CanNext   bool
	CanPrev   bool
	CanSeek   bool
	SeekSeq   uint64 // 每次显式 seek 递增；desktop 据此发 Seeked
}

// DesktopPort 由 cmd 适配 desktop.Service；实现必须非阻塞。
type DesktopPort interface {
	Publish(DesktopState)
}

func WithDesktopPort(p DesktopPort) Option { /* ... */ }

// DesktopActionMsg 由 cmd 桥接 program.Send 注入。
type DesktopActionMsg struct {
	Kind     DesktopActionKind
	Offset   time.Duration // Seek 相对量
	Position time.Duration // SetPosition 目标
	Volume   float64
	Shuffle  bool
}

type DesktopActionKind int

const (
	DesktopPlay DesktopActionKind = iota
	DesktopPause
	DesktopPlayPause
	DesktopStop
	DesktopNext
	DesktopPrev
	DesktopSeek
	DesktopSetPosition
	DesktopSetVolume
	DesktopSetShuffle
	DesktopQuit
)
```

`Update` 里：

- 处理 `DesktopActionMsg`：复用现有 `togglePlay`、`skipTrack`、`seek`/`seekTo`、音量写入与随机设置；`DesktopQuit` 打开现有退出确认；所有持久化仍走 `tea.Cmd`。
- 在「曲目变化 / 播放状态变化 / 音量 / 随机 / 显式 seek / 队列推进」后调用 `m.desktop.Publish(state)`；`View` 不发布。
- 发布必须是纯内存操作；实现里不加 `time.Sleep`、不发 D-Bus、不写文件。

这样做满足两条硬约束：`tui` 不 import `desktop`；D-Bus 永远不直接改 UI 状态。

### 8.3 `cmd` 桥接

`cmd/kgo-tui/desktop.go`（新文件）里：

```go
type desktopAdapter struct {
	svc atomic.Pointer[desktop.Service] // 异步启动完成前为 nil
}

// 实现 tui.DesktopPort；svc 未就绪时 no-op。
func (a *desktopAdapter) Publish(s tui.DesktopState) {
	if svc := a.svc.Load(); svc != nil {
		svc.Publish(convertState(s))
	}
}
```

启动顺序（不阻塞首帧）：

1. `assemble` 完成（不碰 D-Bus）。
2. 创建 adapter；`tui.New(..., tui.WithDesktopPort(adapter))`。
3. `program := tea.NewProgram(...)`。
4. **后台 goroutine** 读取 `desktop.json`、`desktop.Start(ctx, cfg)`；成功则存入 `adapter.svc`，并启动桥接 goroutine：
   `for req := range svc.Requests() { program.Send(tui.DesktopActionMsg{...}) }`。
5. `program.Run()`。
6. `app.Close()`：先取消 desktop context（停止新请求），再 `svc.Close()`、等待桥接 goroutine 退出。

若连接失败（无 `DBUS_SESSION_BUS_ADDRESS`、总线不存在、权限拒绝），只记一条 debug/警告，adapter 保持 nil，程序完整运行。若 MPRIS 名字被占用，退到 `.instance<pid>`；若通知服务缺失，只禁用通知。**任何桌面集成错误都不能让启动失败或把错误弹到界面。**

桥接 goroutine 里 `program.Send` 可能在 `Run` 之前阻塞；这只会阻塞桥接 goroutine，desktop 的 `Requests` channel（容量 16）继续吸收/丢弃请求，UI 启动不受影响。这与现有 `startSessionRefresh` 通过 `program.Send(tui.NoticeMsg{...})` 注入提示的模式一致。

### 8.4 `internal/desktop` 接口（草案）

```go
package desktop

type Config struct {
	MPRIS             bool
	Notifications     bool
	NotifyTrackChange bool
	NotifyErrors      bool
}

type Status string // "Stopped" / "Paused" / "Playing"

type Track struct {
	ID       string
	Title    string
	Artists  []string
	Album    string
	Duration time.Duration
}

type Snapshot struct {
	HasTrack  bool
	Track     Track
	Status    Status
	Position  time.Duration
	Volume    float64
	Shuffle   bool
	CanNext   bool
	CanPrev   bool
	CanSeek   bool
	SeekSeq   uint64
}

type RequestKind int
const (
	Play RequestKind = iota
	Pause
	PlayPause
	Stop
	Next
	Prev
	Seek      // Offset
	SetPosition // Position + TrackID
	SetVolume   // Volume
	SetShuffle  // Shuffle
	Quit
)

type Request struct {
	Kind     RequestKind
	TrackID  string
	Offset   time.Duration
	Position time.Duration
	Volume   float64
	Shuffle  bool
}

type EventKind int
const (
	EventTrackStarted EventKind = iota
	EventPlaybackError
)

type Event struct {
	Kind    EventKind
	Track   Track
	Message string // 已脱敏的中文文案
}

type Service struct{ /* conn, name, prop, channels, wg */ }

func Start(ctx context.Context, cfg Config, opts ...Option) (*Service, error)
func (s *Service) Publish(Snapshot)     // 非阻塞，仅内存
func (s *Service) Notify(Event)         // 非阻塞入队
func (s *Service) Requests() <-chan Request
func (s *Service) Close() error

// 测试用
func WithAddress(addr string) Option
```

实现要点：

- `Start` 连接会话总线、导出 Root/Player、请求总线名；notification 用同一个连接按需调用。
- `Publish` 持锁更新快照并标记脏；desktop goroutine 合并后发 `PropertiesChanged`（只发变化的属性）；`Position` 不发。
- `SeekSeq` 变化时发 `Seeked(Position)`；这条信号只在显式 seek 后发，符合规范「播放状态与 Position 不一致」的语义。
- `Notify` 由独立 worker 串行执行，保存 `replaces_id`；500–750ms 合并；2s 超时；首次失败禁用。
- `Close`：cancel → 关闭请求 channel → ReleaseName → 关连接 → 等 worker 退出。

### 8.5 配置与降级

新增 `~/.config/kgo-tui/desktop.json`（0644，原子写；与 `volume.json` 同理，避免旧版本整文件回写 `config.json` 时丢字段）：

```json
{
  "mpris": true,
  "notifications": true,
  "notify_track_change": false,
  "notify_errors": true,
  "version_check": true
}
```

- 文件缺失 → 上述默认值；解析失败 → 默认值 + 一次性警告，不覆盖旧文件。
- `KGO_DESKTOP=off` 强制全部关闭（排障、纯 SSH 环境、CI）。
- 设置页（phase 2 接线时）只展示「MPRIS」「通知」「切歌通知」「版本检查」四项；v1 不显示，不承诺。
- 无 D-Bus：所有功能跳过；应用行为与 v1 完全一致。
- 回退：删除 `internal/desktop/` 与 `cmd` 的桥接文件即可；`desktop.json` 留着也无害。

> M2 实际读取的字段只有 `enable_notifications`（默认 true）与 `notify_track_change`（默认 false）：错误通知随总开关开启、默认开，没有 `notify_errors`；`mpris` / `version_check` 仍是规划项，尚未落盘（见 §7、§8.6）。

### 8.6 阶段顺序与任务拆分

| 阶段 | 内容 | 依赖 | 验收 |
| --- | --- | --- | --- |
| M0 | 本文与决策 | 无 | 评审通过；确认是否接受 +2.2 MiB 体积 |
| M1a | `desktop.json`、`desktop.Start` 骨架、无总线降级、adapter 与空桥接 | godbus | 无总线/无服务时启动、退出正常；测试覆盖 |
| M1b | MPRIS Root + Player 属性（只读）、总线名与多实例、`prop`/`introspect` | M1a | `gdbus introspect` 属性类型正确；`playerctl metadata/status/position` 可读 |
| M1c | MPRIS 动作（Play/Pause/PlayPause/Next/Prev/Seek/SetPosition/Volume/Shuffle/Quit） | M1b | 桌面媒体键与 `playerctl` 控制生效；`Update` 无阻塞；race 通过 |
| M1d | `Seeked`、`PropertiesChanged`、`Metadata`、`PlaybackStatus` 同步 | M1c | seek 后客户端收到 `Seeked`；曲目切换元数据更新；位置不发信号 |
| M2（已实现 `b4a80ca`） | 通知（切歌/错误、开关、去重、假服务测试）；切歌通知已随 `d2b4fb4` 接线 | M1a | 假服务断言通过；无通知服务时静默 |
| M3 | 版本检查（需先有 Release 与可注入版本号） | 发布流程 | 单测覆盖缓存/限流/失败；仅提示 |
| M4（条件） | 封面 `artUrl` 落盘、严格 `Stop` 状态、托盘 | 用户需求 | 单独评估，不在 M1–M3 内 |

建议先做 M1a–M1b（可观察、低风险），再决定是否继续 M1c–M1d；通知与版本检查可以独立排期。

## 9. 每项的依赖 / 权限 / CI / 回退

| 项目 | 新增依赖 | 权限 / 运行期要求 | CI 影响 | 回退方式 |
| --- | --- | --- | --- | --- |
| MPRIS | `github.com/godbus/dbus/v5 v5.2.4`（纯 Go）；可选 `prop`/`introspect` 子包 | 会话总线 socket 读写（`$DBUS_SESSION_BUS_ADDRESS`，通常 `/run/user/<uid>/bus`）；无 root、无 system bus | 编译/单测无影响；集成测试需 `dbus-daemon`，缺失则 skip；可选 `apt-get install dbus` | `desktop.json` 设 `mpris:false` 或 `KGO_DESKTOP=off`；删除桥接代码；无 D-Bus 自动降级 |
| 系统媒体键 | 无（复用 MPRIS） | 由桌面环境转发 | 无 | 同 MPRIS |
| 桌面通知（M2 已实现） | 无（复用 godbus） | 会话总线 + 通知服务（KDE/GNOME 默认有；裸窗口管理器可能没有）；无 portal 需求（非 Flatpak） | 假通知服务集成测试；无额外二进制 | `enable_notifications:false`；服务缺失自动禁用 |
| 托盘 | `fyne.io/systray v1.12.2`（Linux 纯 Go）+ godbus；图标/`.desktop` 资源 | `org.kde.StatusNotifierWatcher`（KDE 默认有；GNOME 需扩展） | 需新增 tray 冒烟测试；资源校验 | 不引入；若引入，删除包与资源即可 |
| 自动更新（自替换） | `github.com/minio/selfupdate v0.6.0`（纯 Go，minisign）如将来做 | 目标目录写权限、签名密钥管理、发布基础设施 | 需要签名/校验测试，CI 复杂 | 不做；只能手工回滚 |
| 版本检查 | 标准库 `net/http`（已在用） | 出站 HTTPS 到 GitHub API；限流 60/h/IP（未登录） | `httptest` 单测 | `version_check:false`；网络失败静默 |
| 架构（整体） | 仅 godbus | 无 | 见上 | 包隔离，删除即回退 |

## 10. 风险与待验证

1. **体积**：+2.2–2.3 MiB（+20% 左右）已实测；最终实现可能略高/略低。若维护者不接受，需要先决定是否放弃 MPRIS 或改为可选构建（与单二进制目标冲突）。
2. **MPRIS 规范细节**：`Stop` 的近似实现、`LoopStatus` 只读 `None`、`CanGoPrevious` 用「队列非空」推断，都是有意偏离；需在用户文档中写清，避免被当成 bug。
3. **多实例**：`.instance<pid>` 在部分桌面小部件里会重复展示；是否改为「只允许一个实例拥有 MPRIS」需真机体验后定。
4. **通知频率**：合并窗口、默认开关需要真机体验调整；不能凭感觉写死。
5. **桌面差异**：KDE 本机会话已观察到 `org.kde.StatusNotifierWatcher`、MPRIS 播放器与 Notifications 服务；GNOME、Sway/Hyprland（无通知服务、无托盘）未验证，标「待验证」。
6. **CI**：`ubuntu-latest` 是否自带 `dbus-daemon` 未验证；集成测试必须可跳过。
7. **`playerctl` 未安装**：本机没有 `playerctl`，人工验收命令待装后再跑；这不影响私有总线集成测试。
8. **版本检查**：仓库当前没有 Release 产物（`docs/install.md` §1），M3 必须等发布流程就绪；`Version` 需先改为可注入变量。
9. **Flatpak/Snap**：不在目标内；若将来打包，通知与 MPRIS 可能受沙箱限制，需要 portal，本文不承诺。

## 11. 证明与复现

### 11.1 库事实

```bash
export GOPROXY=https://goproxy.cn,direct
mkdir -p /tmp/opencode/dbusprobe && cd /tmp/opencode/dbusprobe
go mod init probe.local/dbusprobe
go get github.com/godbus/dbus/v5@v5.2.4
go list -m -json github.com/godbus/dbus/v5
# Path/Version/GoVersion: github.com/godbus/dbus/v5, v5.2.4, go 1.20
# 唯一 cgo 文件：transport_unixcred_dragonfly.go（DragonFly BSD）
CGO_ENABLED=0 go build -o probe .   # 本次评估通过
```

- 模块路径与版本：`github.com/godbus/dbus/v5 v5.2.4`；pkg.go.dev：<https://pkg.go.dev/github.com/godbus/dbus/v5>。
- `prop`：<https://pkg.go.dev/github.com/godbus/dbus/v5/prop>；`introspect`：<https://pkg.go.dev/github.com/godbus/dbus/v5/introspect>。
- 纯 Go 结论依据：Linux 构建文件不含 `import "C"`；`CGO_ENABLED=0` 构建与运行通过。

### 11.2 MPRIS 闭环（私有总线）

```bash
cd /tmp/opencode/dbusprobe
dbus-daemon --session --print-address=1 --nofork > addr.txt 2>/dev/null &
# 记下 addr.txt 里的 unix:path=...；测试实现里用 --address=unix:path=$TMPDIR/bus 隔离到临时路径
DBUS_SESSION_BUS_ADDRESS="unix:path=..." ./probe
gdbus introspect --session -d org.mpris.MediaPlayer2.probe -o /org/mpris/MediaPlayer2
gdbus call --session -d org.mpris.MediaPlayer2.probe -o /org/mpris/MediaPlayer2 \
  -m org.mpris.MediaPlayer2.Player.PlayPause
```

本次评估实际输出：`name reply: primary owner`；`gdbus introspect` 看到 Player 方法与 `Seeked` 信号；调用后进程打印 `PlayPause called`。说明「私有 `dbus-daemon` + godbus 服务端 + 标准客户端」在无桌面环境也能闭环，CI 集成测试可行。

### 11.3 体积测量

```bash
cd /tmp/opencode/kgo-clean           # git archive b3069c0 的干净快照
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o base ./cmd/kgo-tui
# 加入 MPRIS 形状的服务端代码（Player 方法 + prop.Export + introspect + RequestName）
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o dbus ./cmd/kgo-tui
ls -l base dbus
```

结果见表（§3.5）：11,264,263 → 13,660,423 字节（使用 `prop`+`introspect`）。仅客户端 +266,240 字节；说明成本主要在导出服务端的反射/反射可达代码，而不是 D-Bus 协议本身。

### 11.4 托盘库探测

```bash
mkdir -p /tmp/opencode/trayprobe && cd /tmp/opencode/trayprobe
go mod init probe.local/trayprobe
go get fyne.io/systray@v1.12.2
CGO_ENABLED=0 go build .   # 通过
```

`fyne.io/systray` 的 Linux 文件使用 godbus + StatusNotifierItem/dbusmenu；`getlantern/systray` 的 Linux 文件使用 cgo（`systray_linux.c`），不作为候选。

### 11.5 本机环境观察

- `dbus-daemon 1.16.6`；`dbus-send`、`gdbus`、`busctl`、`notify-send` 可用。
- 当前用户会话总线存在 `org.freedesktop.Notifications`、`org.kde.StatusNotifierWatcher` 与多个 `org.mpris.MediaPlayer2.*` 名字（KDE 环境）。
- `playerctl` 未安装（人工验收前需装）。