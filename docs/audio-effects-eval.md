# 音频效果可行性评估（环绕 / 多声道 / 无缝过渡 / EQ 之后的 DSP）

评估基线：`master` @ `eb1455f`。方法：读现有实现与 `docs/` 规格、读 `go.mod` 锁定版本的库源码、用仓库自带 `internal/player/testdata/` 样本实测解码行为。**本文只做方案评估，不改代码，也不改既有规格文档。**

结论先行：

| 项 | 结论 | 一句话理由 | 建议落点 |
| --- | --- | --- | --- |
| 交叉馈送 crossfeed | **条件做（推荐，默认关）** | 纯 DSP、自包含、对耳机用户收益明确；但属于偏好项，必须先有真实实现再加开关 | `internal/player`，EQ 之后、写 Sink 之前 |
| 立体声增强（M/S 加宽） | **不做（可作为 crossfeed 预设）** | 实现极便宜，但单独开关价值低，且破坏单声道兼容性 | 同上 |
| HRTF / 虚拟环绕 | **不做** | 需要 HRIR 数据集、卷积算力与听感验收，纯 Go 单进程内收益/成本不成立 | 无 |
| 多声道（>2 声道） | **不做** | oto 硬限制 1/2 声道，现有 Sink 与探测层也在 >2 时直接拒绝 | 无 |
| 无缝过渡 / gapless | **条件做（推荐，默认开）** | 当前切歌路径必然排空设备缓冲；要做需扩 `Playback`/`Queue` 边界语义 | `internal/player` + `internal/tui` 队列接线 |
| 10 段 EQ 之后的 DSP | **限幅、短淡化条件做；响度归一、混响不做** | 防削波和防爆音有真实收益，其余多为算法调参与主观验收 | `internal/player` |

---

## 0. 现状基线（代码事实）

输出链路（`internal/player/engine.go`、`internal/audio/`）：

```text
HTTP Range 流 → byteStream 内存窗口 → 解码器(beep mp3/flac/vorbis/wav)
  → beep.Resampler(quality=3) → [][2]float64 → 10 段 EQ → 音量
  → 交错 float32 → audio.Sink(oto) → 设备
```

关键事实：

- 设备格式固定为 48kHz / 2 声道（`internal/audio/oto.go:16`），oto 只允许创建**一个**上下文、**一个**采样率（oto `context.go:37,59`），且声道数**只支持 1 或 2**（`context.go:63-66`）。
- `Sink` 只接受 1/2 声道（`internal/audio/sink.go:25-27`）；设备侧写队列上限约 250ms（`oto.go:20`），写满即阻塞。
- 格式探测阶段对 `channels > 2` 直接返回 `ErrUnsupportedFormat`（`internal/player/probe.go:74`）。
- 每首曲目一个 `playSession`，只有它的 goroutine 操作 decoder/resampler/EQ 状态（`engine.go:128-151`）。`Load` 会先 `stopSession(old)`，再新建流、探测、等 128KiB、开解码器，最后停在 `StatusPaused`（`engine.go:160-246`）。
- 自然播完：`runSession` 在 resample 排空后调用 `finish`，把状态置为 `StatusPaused`（`engine.go:638-651`）。
- 切歌由 UI 轮询驱动：普通播放帧间隔 250ms（`docs/architecture.md` §10）→ `autoNext` → `Queue.OnTrackEnd` → `playSong` → 注入的 `PlayFunc` 执行 `Playback.Load` + `Play`（`internal/tui/pages.go:583-601,849-871`；`internal/player/queue.go:408-417,468-483`）。
- 队列只预取**下一首的 URL**，不预开解码器、不预解码（`queue.go:428-465,478-481`）。
- EQ 已位于重采样之后、写 Sink 之前，全平时逐位旁路（`internal/player/eq.go:8-13,129-157`）。

现有规格已明确不提供环绕/多声道/无缝过渡的可调项，也不许放假开关（`docs/features.md:182,249`；`docs/ui-ux.md:339,381`；`docs/architecture.md:26,330`）。因此任何新开关都必须等真实实现落地后再进设置页。

---

## 1. 环绕 / 空间感

### 1.1 交叉馈送 crossfeed（条件做，推荐）

**目标**：把头戴耳机下“左耳只听到左声道”的极端声像收敛为更像近场音箱的听感，缓解早期立体声录音的“左右分离/头中效应”。不改变声源内容，不需要多声道或 HRIR。

**实现落点**：`internal/player` 新增会话级处理器（例如 `crossfeed.go`），在 `writeChunk` 里 **EQ 之后、单声道 tap 与音量之前** 调用：

```text
resample → EQ → crossfeed(每声道延迟 + 对侧低通 + 混合) → 音量 → Sink
```

- 放在 `player` 而不是 `internal/audio`：Sink 已经是“交错 float32 字节 + 音量”的窄接口，而 crossfeed 需要 `[][2]float64` 的帧状态；与 EQ 同层也便于共享“块边界加载快照、全平旁路”的模式。
- 参数采用公开的 BS2B / Meier 型交叉馈送常量；具体常数与出处写进代码注释，本文不预设数值。可提供 2–3 档强度，档位间切换沿用 EQ 的“块边界渐进或短淡化”，避免爆音。
- 可选接口与 EQ 完全同构：`SetCrossfeed(preset)`，由 `cmd` 启动时恢复、TUI 通过类型断言下发。`Playback` 主接口不扩，`Fake` 不受影响。
- 输出为单声道（`Sink.Format().Channels == 1`）时直接跳过：单声道没有对侧串扰可做。

**CPU / 内存**：

- 每样本每声道常数次乘加（延迟线读取、一阶低通、对侧混合），复杂度 O(1)；运算量明显低于现有 10 段 EQ（每声道 10 个二阶节），具体占用量级应在实现后按 `eq_cpu_test.go` 的方式实测，不在本文编数字。
- 仅需每条声道的延迟线状态。若 ITD 取 ≤1ms，48kHz 下约 48 帧 × 2 声道 × 8B ≈ 768B（推导值），实际按选定参数计算，量级为个位数 KiB。

**测试方法**：

- 关闭时与输入逐位一致（沿用 EQ 的旁路测试思路）。
- 单声道脉冲只出现在左声道，断言右声道出现延迟后的低通响应，且左右总能量衰减符合所选预设。
- 立体声正弦：断言同相分量增强、反相分量减弱。
- `go test -race` 覆盖处理器只在 session goroutine 使用；基准测试参照 `internal/player/eq_cpu_test.go`。

**冲突点**：

- **设置持久化**：需要新增偏好字段。`Settings` 是旧版本共用的文件，旧版本回写会丢新字段（`docs/architecture.md` §9 对音量的处理就是因此独立成 `volume.json`）。要么把 crossfeed 并入 `volume.json` 式的独立音频偏好文件，要么接受“旧版本回写丢失”，需先定策略。
- **规格文档**：落地后必须同步 `features.md`、`ui-ux.md`、`architecture.md`；在此之前设置页不能出现开关。
- **与 EQ 的顺序**：建议固定为 EQ → crossfeed；频谱 tap 目前在 EQ 后取单声道（`engine.go:595-610`），加入 crossfeed 后频谱会反映串扰，属预期，但要在文档里说明。
- **无耳机检测**：终端应用无法可靠判断输出设备，只能手动开关；不要做“自动开启”。

### 1.2 立体声增强（不做，可并入 crossfeed 预设）

中/侧（M/S）加宽：`M=(L+R)/2, S=(L-R)/2`，把 `S` 乘一个系数后重建 L/R。每样本常数次乘加，成本可忽略。

不单独做的原因：它和 crossfeed 的目标相反（一个加宽、一个收敛），做成两个开关会让用户困惑；且 S 增益放大会破坏单声道兼容、在部分录音上产生相位感。若将来做，建议作为 crossfeed 的“宽度”参数或一个预设，而不是独立设置项。

### 1.3 HRTF / 虚拟环绕（不做）

**为什么不现实**：

- 需要一套可分发的 HRIR/BRIR 数据（SOFA 或自定义），涉及授权与体积；项目是单二进制，数据集只能 `go:embed`，会显著增加二进制体积。
- 立体声内容做静态 HRTF 只是“把头外化”，没有头部追踪时方位感有限；真正的多声道虚拟化又依赖多声道源（见 §2）。
- 卷积成本高：每样本两耳各一次长度为 L 的卷积，朴素实现 O(L)，必须做分块 FFT；这是新增的实时 DSP 子系统，不是“加个效果器”。
- 现有 `[][2]float64` 链路、Sink 的 2 声道、EQ 的“全平旁路”模式都不适配卷积器；测试只能证明脉冲响应，听感验收无法自动化，也不符合本项目“可自动验证”的测试策略（`docs/architecture.md` §11）。

**若将来条件做**：至少需要 `go:embed` 的小型 HRIR 集、分块卷积器、耳机输出假设，并接受“仅耳机、仅立体声源、无头追”的产品定位。当前判为不做。

---

## 2. 多声道（不做）

**能力事实（逐条可查）**：

| 层 | 事实 | 位置 |
| --- | --- | --- |
| 输出设备 | oto `ChannelCount` 只支持 1 或 2 | oto `context.go:63-66` |
| 输出设备 | 全进程只能一个上下文、一个采样率 | oto `context.go:37,59` |
| 本机封装 | `DefaultFormat` 48kHz/2；`Format.Validate` 只收 1/2 | `internal/audio/oto.go:16`；`internal/audio/sink.go:25-27` |
| 探测 | `channels > 2` 直接判为不支持格式 | `internal/player/probe.go:74` |
| FLAC 解码 | 只取 `Subframes[0]`、`Subframes[1]`，其余声道被忽略 | beep `flac/decode.go:102-118` |
| OGG 解码 | `channels > 2` 夹到 2 | beep `vorbis/decode.go:33-40` |

**概念版是否会出现多声道源**：`docs/kugou-api.md` 的音质清单（`128/320/flac/high` 等）只描述码率/格式，没有声道布局字段；仓库内也没有多声道样本或实测记录。因此“会不会出现”标 **待验证**，但当前链路即使出现也会在 `probe` 处拒绝，或按前两声道截断，**不具备输出多声道的任何条件**。

**是否值得做 downmix（5.1 → 2.0）**：不做。原因：

- 需要先有真实的 5.1/7.1 源；概念版是否有此类源未验证，为一个可能不存在的场景引入布局解析（FLAC channel mask、Vorbis channel mapping）不划算。
- 真要做，正确落点是在 `probe` 识别布局、在 `openDecoder` 之前做带权 downmix，而不是“取前两声道”；beep 的 FLAC 解码器不暴露副声道内容，得换解码层或自己重写，成本远高于收益。
- 真正的多声道输出需要更换 oto 后端或引入 cgo/C 音频库，直接违背“纯 Go、无 cgo、单二进制”的决策（`docs/architecture.md` §12）。

---

## 3. 无缝过渡 / gapless（条件做，推荐）

先明确两个概念：**gapless** 是前后两首在采样边界连续输出、中间不插入静音或排空；**crossfade** 是两首重叠并互相淡入淡出。二者不是同一件事。本节只评估 gapless；crossfade 依赖 §3 的“预备下一首”能力，建议更晚再单独评估。

### 3.1 当前切歌为什么必有间隙

自然播完的完整路径：

1. `resample.Stream` 排空 → `finish` 把状态置为 `StatusPaused`、位置置为 `Duration`（`engine.go:638-651`）。
2. UI 帧 tick（普通播放 250ms 一次，`docs/architecture.md` §10）轮询到“上首已 paused、位置到结尾”才进入 `autoNext`（`internal/tui/pages.go:829-871`）。
3. `autoNext` 清媒体、改文案，再发 `Queue.OnTrackEnd`（`pages.go:849-871`）。
4. `OnTrackEnd` 推进队列，`playSong` 解析地址并调用 `PlayFunc`（`queue.go:408-417,468-483`）。
5. `PlayFunc` 执行 `Load`：`stopSession(old)` 取消旧会话并等待其退出，新建 `byteStream`、`probe`、等待 128KiB 起步缓冲、`openDecoder`、新建 resampler 与 EQ，最后停在 Paused（`engine.go:160-246`；`internal/tui/pages.go:590-598`）。
6. `Play` 才唤醒新会话开始写帧。

这中间设备写队列（上限约 250ms，`oto.go:20`）会先被排空；`otoSink.Read` 在缓冲为空时阻塞（`oto.go:170-179`），设备侧就是一次欠载。即使第 4 步的 URL 已被预取，第 5 步的探测、起步缓冲与解码器建立仍会发生。**结论：现有路径不可能零间隙，且间隙至少包含 UI 检测延迟 + 设备缓冲排空。**

另一个独立问题：MP3 的首尾样本没有被裁剪，见 §3.3。

### 3.2 目标设计

核心是两点：**边界前把下一首准备好**，**边界处不经过 Paused、不 Flush、不重建 Sink**。

建议接口（评估用，不是当前代码）：

```go
// 可选能力；不扩 Playback 主接口，Fake 与第三方实现不受影响。
type GaplessPlayback interface {
    // LoadNext 为下一首建立解码会话并预热，不停止当前曲目。
    // 返回后引擎持有 next session；当前曲目结束时可无缝接管。
    LoadNext(ctx context.Context, src kugou.AudioSource) error
}

// 可放进 PlayerState（结构体加字段对调用方兼容）：
type PlayerState struct {
    // ...既有字段...
    TrackSeq uint64 // 每次跨曲目边界递增，UI 据此切文案/元数据
}
```

需要同步调整的语义：

- **Engine**：保留 `current`/`next` 两个 session；`runSession` 在当前 resample 排空后不调用 `finish`，而是切换到 `next`，在同一个 Sink 上继续写帧；`posNs` 归零、`bufferNs` 切到新曲目；`TrackSeq++`。
- **边界前预解码**：设备缓冲约 250ms 是唯一的从容时间。建议在 `LoadNext` 阶段至少预解一个 `chunkFrames`（`engine.go:494`，1024 帧）到一个小 PCM 暂存，边界处直接写；否则边界瞬间才开始解码，遇到慢盘/慢网络仍会欠载。
- **位置与时长**：`Position`/`Duration` 必须变成“当前曲目”的语义；UI 的进度条、MPRIS、歌词二分都依赖它。切换边界时要原子地一起换，不能出现“位置已归零、时长还是上一首”。
- **边界通知**：两种可选。轮询 `PlayerState.TrackSeq` 最省事，但有 UI 帧间隔的滞后（显示层面可接受）；更精确的是新增可选接口 `TrackEvents() <-chan TrackChange`，由 TUI 的一个 `tea.Cmd` goroutine 等待并转成 `tea.Msg`。无论哪种，音频边界都由 Engine 在采样点决定，UI 只跟随。
- **Queue 语义**：现有 `OnTrackEnd` 是“推进 + 取链 + 起播”三合一，gapless 需要拆开。建议新增 `Queue.CommitNext()`（只推进索引、返回当前曲目）与复用已有 `PrefetchNext` 取链；TUI 在边界消息到达时调用 `CommitNext` 更新 `nowPlaying`/桌面快照，不再走 `OnTrackEnd`。随机序列、删除当前项、FM 独立游标都要逐一核对。
- **失败降级**：`LoadNext` 失败（地址过期、无版权、解码失败）时保留当前曲目，按现有路径在真正结束时再取一次；仍失败则退回“有间隙 + 错误提示”，绝不自动跳歌（`docs/architecture.md` §7 的既有规则）。
- **URL 过期**：预备的下一首可能等待很久。边界前应像 `resolveSource` 一样检查 `ExpiresAt`，过期就重取一次（`queue.go:486-547`）。
- **暂停/Seek/删除**：暂停不丢 next（继续保留预热）；Seek 只作用于当前曲目；删除当前项或清空队列时取消 next；`Close` 必须取消并 `wait` 掉两个 session 与 stream，`go test -race` + 泄漏断言。
- **Flush 禁止**：边界处不能调用 `Flush`（`engine.go:689-691` 只在 Seek 用），否则正好把当前缓冲丢掉，制造间隙。

### 3.3 MP3 编码器延迟与 padding（实测）

`go-mp3` / beep 的 MP3 解码不解析 LAME 标签，也不裁剪首尾（beep `mp3/decode.go:25-40` 只把 `go-mp3` 的 PCM 转成 beep 帧）。用本仓库 fixture 实测（`internal/player/testdata/sample.mp3`，ffmpeg/Lavc 生成，2 秒 44.1kHz 立体声）：

- file 内 `Info`（Xing）帧在字节 81；`frames=78`，编码器串 `Lavc63.24`，LAME 扩展里的 `delay=576`、`padding=1080`。
- 算术核对：`78 × 1152 − 576 − 1080 = 88200`，即 2.000s @44.1kHz，与 `ffprobe` 报的 `duration=2.000000` 一致。
- beep/go-mp3 的实际解码长度是 `91008 = 79 × 1152`；逐块解码显示**第 0 块 1152 个样本全为 0**，第 1 块才开始有信号。也就是说，当前链路会额外输出一个 Xing/Info 静音帧，再加 576 个延迟样本和 1080 个尾部 padding。
- 现有 `probeMP3` 用 Xing 的 `frames` 算时长（`probe.go:246-275,376-407`），得到的是未裁剪的 `78×1152/44100`，比真实音乐长度多出 `(576+1080)/44100`。这属于当前就存在的轻微时长误差，gapless 工作会顺带修掉。

**要做 gapless，MP3 必须**：

1. 在 `probe` 里解析 Xing/Info + LAME 扩展的 12-bit delay/padding（并识别是否存在 Xing 帧）；
2. 在解码输出与重采样之间加一个裁剪流：跳过 Xing 静音帧（若 go-mp3 确实输出它）、跳掉 `delay` 个源样本、在 `Len−padding` 处停止；
3. 用多来源 MP3 样本验证“go-mp3 总会输出 Xing 帧”这一假设；本仓库 fixture 只能证明这一例，不能外推。若不同编码器行为不一致，以 LAME 的 music length 字段为准做总长约束。

注意裁剪应在**重采样之前**（延迟/padding 是源采样域的量）；若先重采样再按输出样本裁剪，会引入换算误差。

### 3.4 FLAC / OGG 的边界

- **FLAC**：无编码器延迟/padding；解码输出总数由 `STREAMINFO` 的总采样数给出（`probe.go:81-115`；beep `flac/decode.go:48,127-129`），必须严格输出 `Len()` 个样本。FLAC 是 gapless 最干净的格式，应作为第一条验收链路。
- **OGG/Vorbis**：`oggvorbis` 的 reader 按 Ogg granule position 对齐开头并裁掉最后一包的超出部分（`reader.go:47-57,207-211`），beep 只是转交。理论上首尾是样本级正确的，但仍需用 fixture 断言总样本数；不要在评估阶段假定所有 OGG 都无延迟。
- **重采样器边界**：每首新建 `beep.Resampler`（`engine.go:226,672,729`）。切换时不会产生“静音间隙”，但滤波状态从零开始，边界可能有极短的相位不连续（不是 gap）。采样率相同的相邻曲目若要更严格，可复用同一个 Resampler，但不同采样率时必须重建。此项在听感验收里单独确认，不做过度设计。

### 3.5 与现有 Playback / Queue / 持久化的冲突

| 冲突 | 说明 | 处理建议 |
| --- | --- | --- |
| `Playback` 主接口 | 加方法会强迫 `Fake` 与所有实现改动 | 用可选窄接口 `GaplessPlayback`，TUI 类型断言；`Fake` 继续走旧路径 |
| `PlayerState` | 需要 `TrackSeq` 及“当前曲目”语义的 Position/Duration | 加字段；`Fake` 可保持 0，TUI 对 0 回退旧逻辑 |
| `Queue.OnTrackEnd` | 现在是推进+取链+起播三合一 | 拆出 `CommitNext`；`OnTrackEnd` 保留给无 gapless 的路径 |
| TUI `autoNext` | 以“上首 paused 且到结尾”为触发条件 | gapless 下不再出现 paused，必须改用边界事件/`TrackSeq` |
| 桌面/MPRIS/通知 | 切歌元数据在起播后发布（`pages.go:897-901`） | 在边界消息里发布，避免元数据早于/晚于音频太多 |
| 私人 FM | 下一首要“先上报完成、再拉取”，不是预取 URL | 能否 gapless 取决于下一首是否已在本地预备；否则 FM 保留有间隙路径 |
| 内存 | 每个 `byteStream` 窗口上限 64MiB（`stream.go:19`） | 预备下一首**不能**再开一个 64MiB 窗口：给 prepared stream 设小窗口（起步缓冲 + 少量预读），切换后再放宽；否则内存占用可能接近翻倍 |
| 连接数 | 音频流本来独占一条连接，不计入 HTTP 并发额度 | 预备阶段会短暂同时存在两条音频连接，需确认服务端不限制，且不占用 `HTTPConcurrency` 以外的额度 |
| 设置持久化 | 是否提供“无缝过渡”开关 | 建议默认开启、不提供开关；若要开关，沿用 §1.1 的独立偏好文件策略，避免旧版本回写丢字段 |

### 3.6 测试与验收

- **离线（不需要声卡）**：用可记录 PCM 的 fake Sink（参照 `internal/player/engine_test.go:21-49`），准备两段样本数已知的 WAV（可直接生成静音+正弦），调用 `LoadNext` 后跑完整边界；断言输出总样本数 = A + B、边界处没有整段零样本、`TrackSeq` 恰在 A 的最后一个样本后递增。
- **MP3 裁剪**：对 `sample.mp3` 断言裁剪后总样本 = 88200，且裁剪后第一个样本块不再是全零；再补一个无 Xing 标签的 MP3 用例，确认不会误裁。
- **FLAC**：两段 `sample.flac` 拼接，断言输出 `Len()` 精确相加。
- **失败路径**：`LoadNext` 返回错误时断言当前曲目继续、状态不跳错、下一首结束时回退旧路径；URL 过期时断言重取一次。
- **并发/泄漏**：`go test -race`；`Close` 时 `LoadNext` 已预备 → 两个 session/stream 都要退出，用 `goleak` 或显式 WaitGroup 断言（`docs/architecture.md` §11）。
- **真机**：用首尾相接的连续正弦分两文件播放，录音回环（如 `parecord`/`pw-record`）检查边界是否有静音段；真声卡验收在 `docs/architecture.md` §13 里本来就标为待实测，不能只靠单测宣称“听感无缝”。

---

## 4. 10 段 EQ 之后还值得做的 DSP

按“真实收益 / 实现与验收成本”排序：

### 4.1 输出限幅 / 削波保护（条件做，优先）

10 段 EQ 允许每段 +12 dB（`internal/player/eq.go:19-22`），叠加后很容易让满幅录音超过 float32 的 ±1.0，可能在设备/驱动侧硬削。建议加一个**只在接近或超过 0 dBFS 时工作**的软限幅/峰值保护，位置在 EQ（及未来的 crossfeed）之后、音量与 tap 之前。

- CPU：每样本数次比较/乘加；只有超阈值样本进入软限幅分支。内存：无状态或极短状态。
- 测试：满幅正弦 + 全段 +12 dB，断言输出绝对值 ≤ 1.0、THD 在可接受范围；全平且未超阈值时仍逐位旁路。
- 冲突：若“全平 = 逐位一致”是硬约束（当前 EQ 的设计目标），限幅器必须在全平且无过载时完全旁路，否则会破坏该断言。默认开启与否需要产品决策；建议默认开启，文档里明确“全平且不过载时逐位一致”。

### 4.2 短淡化 / 爆音抑制（条件做）

暂停、Seek、曲目边界（含 gapless 边界）都可能出现采样跳变。在状态切换处做几毫秒的线性/等功率淡化，比任何“空间效果”都更直接改善听感。

- 落点：`engine.writeChunk` 与 session 切换处；只对切换瞬间的帧乘增益包络，稳态不改变信号。
- 测试：构造从满幅到静音的硬切，断言边界斜率受限；稳态段逐位一致。
- 冲突：与“暂停立即停”语义一致，不改变位置计算；需要定义淡化期间 Seek 的行为（建议立即结束淡化并 Flush 后重定位）。

### 4.3 响度归一 / ReplayGain（不做）

概念版取链响应没有携带 ReplayGain/loudness 元数据（`docs/kugou-api.md` 的取链字段清单里没有），只能靠本地扫描或实时 EBU R128 测量。实时测量会引入增益泵动、延迟与额外 CPU，且不同曲目/音质的基准不一致；离线扫描又需要整首下载，与流式播放冲突。当前没有可靠数据源，判为不做。

### 4.4 单声道下混开关（可选，低优先）

`beep/effects` 已有 `Mono`（`effects/mono.go`），实现成本几乎为零，对单耳/单音箱用户有用。但它属于易用性选项而非音质增强，建议等设置页有明确位置时再做，且不要和 crossfeed 混在一起。

### 4.5 混响 / “现场感”（不做）

需要 IR 卷积（与 §1.3 同类的成本与授权问题），对音乐回放通常弊大于利；终端播放器的目标用户也不需要。不做。

### 4.6 其他

- 低音增强、等响度补偿：EQ 已能覆盖，单独开关是营销项，不做。
- 动态范围压缩/夜间模式：算法调参与主观验收成本高，且会改变动态，暂不做。
- 平衡（Balance）：EQ/音量已足够，且现有链路没有左右独立音量需求，不做。

---

## 5. 排期建议：先 gapless，后 crossfeed

**推荐顺序**：

1. **阶段 A：MP3 首尾裁剪（独立小步，先做）**
   解析 LAME/Xing 的 delay/padding + 裁剪流 + fixture 测试。它单独就能修正当前 MP3 开头静音、结尾 padding 与时长偏差，且是 gapless 的前置。
2. **阶段 B：gapless 主链路**
   `Engine` 的 `LoadNext`/双 session/边界事件；`Queue.CommitNext`；TUI 边界接线；FM 回退；prepared stream 的小窗口与关闭/泄漏路径。以 FLAC 两条连续样本先通，再上 MP3，最后确认真机回环无静音段。
3. **阶段 C：crossfeed**
   在已经稳定的“EQ → 写 Sink”链上加入；随后按需补限幅（§4.1）与短淡化（§4.2）。
4. **阶段 D（更晚，另立评估）**：crossfade（两首重叠）、mono 开关等。

**为什么先 gapless 而不是 crossfeed**：

- **收益面**：gapless 影响每一首歌的默认体验，且当前路径必然排空设备缓冲（上限约 250ms）；crossfeed 是默认关闭的耳机偏好项，不做也不影响大多数人。
- **依赖关系**：gapless 会确定“每首 session 如何交接、DSP 状态放在哪、边界如何通知 UI”。crossfeed/限幅/淡化都需要一个稳定的“跨曲目 DSP 链”落点；先做 gapless 可以避免 crossfeed 写完后再被 session 重构返工。反之，先做 crossfeed 不阻塞 gapless。
- **风险**：gapless 工作量大、触及 `Playback`/`Queue`/TUI/桌面快照，失败模式多（内存翻倍、闭包泄漏、FM 语义）；crossfeed 是自包含 DSP，风险低。若排期只够一个“小而不返工”的交付，可先做 crossfeed 作为低风险收益，但要有心理准备在 gapless 落地时调整它的状态归属与设置持久化方式。
- **crossfade 不要和 gapless 混做**：crossfade 需要同时解码两首并混音，还会改变“切歌点”的语义；先把 gapless 的“预备下一首 + 采样边界切换”做稳，再评估 crossfade，成本会低得多。

若只能选一个并且要求“尽快让用户感知到变化”，选 **gapless**；若要求“用最小改动验证 DSP 链路与设置持久化模式”，选 **crossfeed**。两者不冲突，但本文推荐上述顺序。

---

## 6. 待验证 / 风险清单

- 概念版是否实际返回多声道或带特殊布局的无损源：**待验证**（当前链路无论如何都输出不了）。
- go-mp3 是否对所有带 Xing/Info 的 MP3 都解码出静音首帧：目前只有本仓库 fixture 的证据，需多编码器样本验证；否则以 LAME music length/帧计数为准。
- OGG/Vorbis 的首尾裁剪是否对所有上游文件都精确：需 fixture 断言总样本数。
- 真机 oto/ALSA/PipeWire 下的无缝边界、欠载与设备热插拔：`docs/architecture.md` §13 已列为待实测。
- 预备下一首的第二个 `byteStream` 窗口对内存的影响：必须在实现时实测 RSS，并把 prepared 窗口单独设上限。
- crossfeed 的档位参数、限幅器的阈值/软膝、淡化时长都属于听感调参，需在实现后单独做主观验收，本文不预设数值。

---

## 附录 A：实测命令与输出（MP3 首尾证据）

用仓库现有依赖直接解码 fixture（不修改仓库代码，程序放在 `/tmp/opencode`）：

```text
$ go run /tmp/opencode/decprobe/main.go internal/player/testdata/sample.mp3
... Len=91008 sr=44100 ch=2 bytes/sample=2
block 0 n=1152 ok=true rms=0.000000 first=0.000000
block 1 n=1152 ok=true rms=0.012385 first=0.000000
block 2 n=1152 ok=true rms=0.059366 first=0.016174
...
```

```text
$ ffprobe -v error -show_entries format=duration,start_time \
    -show_entries stream=codec_name,sample_rate,channels,duration \
    -of default=noprint_wrappers=1 internal/player/testdata/sample.mp3
codec_name=mp3
sample_rate=44100
channels=2
start_time=0.025057
duration=2.000000
```

`Info`/LAME 字段（脚本读取帧内标签）：`frames=78`、`delay=576`、`padding=1080`；`78×1152−576−1080=88200` 与 `duration=2.000000` 一致。`91008=79×1152`，首块全零，说明当前解码把 Xing/Info 帧当成了音频输出。

---

## 附录 B：引用依据（源码/文档位置）

- `internal/audio/sink.go:25-27`：Sink 只接受 1/2 声道。
- `internal/audio/oto.go:14-20,59-64,94-101,108-129,170-179`：48kHz/2、单上下文、250ms 写队列、阻塞写与拉取。
- `internal/player/engine.go:128-151,160-246,496-571,594-619,638-651,689-691,765-786`：每曲 session、Load 路径、写块、finish、Seek Flush、解码器装配。
- `internal/player/queue.go:408-417,428-465,468-483,486-547`：OnTrackEnd、URL 预取、取链与过期重取。
- `internal/player/stream.go:15-22,52-76`：128KiB 起步、64MiB 窗口。
- `internal/player/probe.go:74,246-275,376-407`：>2 声道拒绝、MP3 时长与 Xing 解析。
- `internal/player/eq.go:8-13,19-30,129-157`：EQ 位置、增益范围与旁路。
- `internal/tui/pages.go:583-601,829-871,897-901`：PlayFunc、autoNext、切歌后桌面发布。
- `docs/features.md:39,181-184,209,247-249`：设置/EQ 现状与“不提供假开关”。
- `docs/ui-ux.md:339,381`：不伪造环绕/多声道/无缝过渡。
- `docs/architecture.md:26,330,294-305,307-314`：里程碑边界、关键决策、性能预算与测试策略。
- oto v3.5.1 `context.go:37,59,63-66`：单上下文、单采样率、声道 1/2。
- beep v2.1.1 `mp3/decode.go:25-40`、`flac/decode.go:48,102-118,127-129`、`vorbis/decode.go:33-40`、`resample.go:1-50`、`effects/{doc,transition,pan,mono}.go`：解码与效果器能力；`effects` 目录只有 doppler/equalizer/gain/mono/pan/swap/transition/volume，**没有 crossfeed、HRTF、gapless**。
- jfreymuth/oggvorbis v1.0.5 `reader.go:47-57,207-211`：Ogg granule 对齐与尾部裁剪。
- hajimehoshi/go-mp3 v0.3.4 `decode.go:131-190,195-197`：帧表与 `Length` 的来源（MP3 首尾裁剪需另做）。