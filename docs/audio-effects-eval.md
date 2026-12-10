# 音频效果可行性评估（环绕 / 多声道 / 无缝过渡 / EQ 之后的 DSP）

评估基线：`master` @ `eb1455f`（初稿方案评估的起点）。方法：读现有实现与 `docs/` 规格、读 `go.mod` 锁定版本的库源码、用仓库自带 `internal/player/testdata/` 样本实测解码行为。初稿结论为「条件做」的两项此后已落地：**MP3 LAME delay/padding 裁剪（`bff8ae6`）、Engine gapless（`a420414`）、crossfeed（`61b983d` / `5ecb21f`）**，对应章节已更新为「已实现」并补上方法名、默认值与实测数字；未实现项仍按初稿评估。本文只做文档更新，不改代码。

结论先行：

| 项 | 结论 | 一句话理由 | 建议落点 |
| --- | --- | --- | --- |
| 交叉馈送 crossfeed | **已实现（默认关）** | Meier/BS2B 型一阶低通 + 延时串扰，4 档；`SetCrossfeed`，EQ 之后、音量之前 | `internal/player/crossfeed.go`（`61b983d` / `5ecb21f`）；设置页开关以实际界面为准 |
| 立体声增强（M/S 加宽） | **不做（可作为 crossfeed 预设）** | 实现极便宜，但单独开关价值低，且破坏单声道兼容性 | 同上 |
| HRTF / 虚拟环绕 | **不做** | 需要 HRIR 数据集、卷积算力与听感验收，纯 Go 单进程内收益/成本不成立 | 无 |
| 多声道（>2 声道） | **不做** | oto 硬限制 1/2 声道，现有 Sink 与探测层也在 >2 时直接拒绝 | 无 |
| 无缝过渡 / gapless | **已实现（默认开）** | 双 session 在采样边界无缝接管，不经过 Paused/Flush；`Playback` 接口未变 | `internal/player/engine.go`（`bff8ae6` / `a420414`）；TUI 接线以实际界面为准 |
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

### 1.1 交叉馈送 crossfeed（已实现，默认关）

**目标**：把头戴耳机下“左耳只听到左声道”的极端声像收敛为更像近场音箱的听感，缓解早期立体声录音的“左右分离/头中效应”。不改变声源内容，不需要多声道或 HRIR。

**已实现事实**（`61b983d` / `5ecb21f`）：

- **落点**：`internal/player/crossfeed.go`，在 `engine.writeChunk` 里 **EQ 之后、单声道 tap 与音量之前** 就地处理 `[][2]float64`：`resample → EQ → crossfeed → 音量 → Sink`。与初稿建议一致；放在 `player` 而非 `internal/audio`，因为 Sink 只收“交错 float32 + 音量”，crossfeed 需要帧状态，与 EQ 同层也便于共享“块边界加载快照、旁路”的模式。
- **算法**：Meier / BS2B 型交叉馈送——对侧声道经短延时（ITD 0.25–0.40ms）+ 一阶低通（截止 600–700Hz，每声道两级 Butterworth）后混入对侧，同时从本声道减去同一低通项，使单声道内容、高频与整体电平不被抬高；档位越强侧信号收敛越多。参数常量与出处写在代码注释里，反相信号侧能量上界为 `1−2g`，任何相位都不放大。
- **档位**：`CrossfeedPreset` 共 4 档——`CrossfeedOff`（**默认**）、`CrossfeedLight` / `CrossfeedMedium` / `CrossfeedStrong`，中文名「关闭 / 轻 / 中 / 强」，越界值按关闭处理；`CrossfeedPresets()` 返回全部档位供设置页顺序展示。
- **方法**：`Engine.SetCrossfeed(preset)` 选择档位、`Engine.Crossfeed()` 读取当前档位；两者都不在 `Playback` 主接口里，`Fake` 不受影响。设置只替换 `atomic.Pointer` 不可变快照，播放 goroutine 每块加载一次；档位切换在块边界把混合系数约 100ms 线性过渡，避免爆音。
- **开销**：**默认关闭时每块只做一次原子读，`process` 立即返回，零逐样本运算开销。** 实测 1024 帧强档约 3.6–4µs/块（`TestCrossfeedCPUBudget`），`TestCrossfeedProcessNoAlloc` 断言 0 alloc，远低于 1ms 实时预算，量级明显低于 10 段 EQ；状态仅为每声道环形延时线与低通变量，量级个位数 KiB。
- **单声道**（`Sink.Format().Channels == 1`）直接跳过，无对侧串扰可做。
- **测试**：`crossfeed_test.go` 覆盖关闭逐位一致、单声道低频保持、对侧能量与档位单调、宽立体声收窄、低通截止、参数有界、无分配、切换渐进，以及引擎默认关闭 / 设置 / 非法值回落与并发切换；`crossfeed_cpu_test.go` 测强档耗时（`-race` 下不跑）。

**仍待做 / 待决策**：

- **设置页接线**：crossfeed 档位偏好字段、持久化与设置页开关以实际界面为准；本文依据的提交中尚未接入。落地时需定持久化策略——`Settings` 为旧版本共用文件，回写会丢新字段（`docs/architecture.md` §9 对音量的处理因此独立成 `volume.json`）；要么并入独立音频偏好文件，要么接受旧版本回写丢失。
- **规格同步**：`features.md` / `ui-ux.md` / `architecture.md` 中「无缝过渡 / 环绕不提供可调项」的边界需按实际接线更新；设置页不出现假开关。
- **频谱 tap**：在 EQ 后取单声道（`engine.go:595-610`），加入 crossfeed 后频谱会反映串扰，属预期，已在文档说明。
- **无耳机检测**：终端应用无法可靠判断输出设备，只能手动开关；不做“自动开启”。
- **听感调参**：档位截止 / 延时 / 混合系数与切换时长属于主观验收，实现后需用真实耳机再确认。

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

## 3. 无缝过渡 / gapless（已实现，默认开）

先明确两个概念：**gapless** 是前后两首在采样边界连续输出、中间不插入静音或排空；**crossfade** 是两首重叠并互相淡入淡出。二者不是同一件事。本节只评估 gapless；crossfade 依赖 §3 的“预备下一首”能力，仍待单独评估。

**状态**：gapless 已在引擎落地并默认开启（`a420414`），§3.1 记录的是初稿评估时的旧切歌路径（无 gapless），保留作为设计依据；实测结果与仍待做项见 §3.2 / §3.6。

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

### 3.2 已实现设计

核心是两点：**边界前把下一首准备好**，**边界处不经过 Paused、不 Flush、不重建 Sink**。引擎已按此实现（`a420414`）。

实际落地的可选方法（**`Playback` 主接口未变**，仍只有 `Load/Play/Pause/Seek/SetVolume/Position/State/Spectrum/Close` 九个方法，`Fake` 与第三方实现不受影响）：

- `Engine.SetNext(ctx, src)`：为下一首建流、探测、解码并预热第一块 PCM，不停止当前曲目；失败只返回错误并写入 `NextReason`，当前曲目按旧路径继续。
- `Engine.NextReady()`：是否已有预热的下一首等待接管。
- `Engine.NextReason()`：最近一次无法无缝衔接的可读原因；空串表示未发生回退。
- `Engine.TrackSeq()`：跨曲目边界计数，每次无缝切到下一首 +1（起播前为 0），UI 据此切文案 / 元数据。
- `Engine.SetGapless(on)` / `Engine.Gapless()`：开关无缝衔接，**默认开启**；关闭时立即丢弃已预热会话，边界退回「停到 Paused 再由 UI 起播」的旧行为。

引擎保留 `current` / `next` 两个 session：当前曲目 resample 排空后不调用 `finish`，而是在同一个 Sink 上切换到 `next` 继续写帧，`posNs` / `bufferNs` 原子切到新曲目、`TrackSeq++`，边界处不 `Flush`。配合 §3.3 的 MP3 首尾裁剪，实测见 §3.6。

需要同步调整的语义（引擎侧已落地，Queue / TUI 侧仍在推进）：

- **Engine（已实现）**：保留 `current`/`next` 两个 session，边界在同一个 Sink 上继续写帧；`TrackSeq++`，边界不调用 `Flush`（`engine.go:689-691` 只在 Seek 用）。
- **边界前预解码（已实现）**：`SetNext` 阶段已预热首块 PCM，避免边界瞬间才开始解码而欠载（设备缓冲约 250ms 是从容时间）。
- **位置与时长（已实现）**：`Position`/`Duration` 在边界原子切换为“当前曲目”语义；测试断言切换后 `Duration≈2s`、`Position≈2s`，不会“位置归零、时长还是上一首”。UI 进度条 / MPRIS / 歌词二分都依赖这一语义。
- **失败降级（已实现）**：`SetNext` 失败（地址不可用、格式损坏）只返回错误，当前曲目继续停在 `Paused` 不跳歌，原因写入 `NextReason`，绝不自动跳歌（`docs/architecture.md` §7 的既有规则）。
- **Close（已实现）**：取消并等待两个 session / stream；`TestEngineCloseWithPreparedNext` 断言不残留 goroutine。
- **跨采样率 / 声道（当前回退，待决策）**：格式不一致时边界回退为常规切歌（停在 `Paused`）并给出可读 `NextReason`；是否支持跨采样率无缝（在预备会话里重采样）仍待产品决策。
- **边界通知（TUI 接线以实际界面为准）**：轮询 `PlayerState.TrackSeq` 最省事但有 UI 帧间隔滞后（显示层面可接受）；更精确的可选 `TrackEvents()` 通道尚未引入。音频边界由 Engine 在采样点决定，UI 只跟随。
- **Queue 语义（以实际界面为准）**：`OnTrackEnd` 仍是“推进 + 取链 + 起播”三合一，需要拆出 `Queue.CommitNext()` 并复用 `PrefetchNext`；TUI 在边界更新 `nowPlaying` / 桌面快照，不再走 `OnTrackEnd`。随机序列、删除当前项、FM 独立游标都要逐一核对。
- **URL 过期（待做）**：预备的下一首可能等待很久，边界前需像 `resolveSource` 一样检查 `ExpiresAt`，过期重取一次（`queue.go:486-547`）。
- **暂停 / Seek / 删除（以实际界面为准）**：暂停不丢 next、Seek 只作用于当前曲目；删除当前项或清空队列时取消 next 的 TUI 侧联动尚未接线。

### 3.3 MP3 编码器延迟与 padding（实测，已裁剪）

`go-mp3` / beep 的 MP3 解码不解析 LAME 标签，也不裁剪首尾（beep `mp3/decode.go:25-40` 只把 `go-mp3` 的 PCM 转成 beep 帧）。用本仓库 fixture 实测（`internal/player/testdata/sample.mp3`，ffmpeg/Lavc 生成，2 秒 44.1kHz 立体声）：

- file 内 `Info`（Xing）帧在字节 81；`frames=78`，编码器串 `Lavc63.24`，LAME 扩展里的 `delay=576`、`padding=1080`。
- 算术核对：`78 × 1152 − 576 − 1080 = 88200`，即 2.000s @44.1kHz，与 `ffprobe` 报的 `duration=2.000000` 一致。
- beep/go-mp3 的实际解码长度是 `91008 = 79 × 1152`；逐块解码显示**第 0 块 1152 个样本全为 0**，第 1 块才开始有信号。也就是说，当前链路会额外输出一个 Xing/Info 静音帧，再加 576 个延迟样本和 1080 个尾部 padding。
- 现有 `probeMP3` 用 Xing 的 `frames` 算时长（`probe.go:246-275,376-407`），得到的是未裁剪的 `78×1152/44100`，比真实音乐长度多出 `(576+1080)/44100`。这属于当前就存在的轻微时长误差，gapless 工作会顺带修掉。

**已实现**（`bff8ae6`）：`probe` 解析 Xing/Info + LAME 扩展的 12-bit delay/padding（识别 Xing 帧是否存在），解码输出与重采样之间加裁剪流：跳过 Xing 静音帧、跳掉 `delay` 个源样本、在 `Len−padding` 处停止；裁剪在**重采样之前**（delay/padding 是源采样域的量，先重采样会引入换算误差）。`trim_test.go` 断言 `sample.mp3` 裁剪后正好 **88200 样本（2.000s @44.1kHz）**，`skip = 1152 + 576 = 1728`、`length = 88200`。

**初稿列出的前置条件（已按此落地）**：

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
| `Playback` 主接口 | 加方法会强迫 `Fake` 与所有实现改动 | **已确认不改**；改用 `Engine` 可选方法（`SetNext`/`NextReady`/…），`Fake` 继续走旧路径 |
| `PlayerState` | 需要 `TrackSeq` 及“当前曲目”语义的 Position/Duration | 引擎已加 `TrackSeq()`；`Fake` 保持 0，TUI 对 0 回退旧逻辑 |
| `Queue.OnTrackEnd` | 现在是推进+取链+起播三合一 | 待做：拆出 `CommitNext`；`OnTrackEnd` 保留给无 gapless / 回退路径 |
| TUI `autoNext` | 以“上首 paused 且到结尾”为触发条件 | 按实际接线：改用边界事件 / `TrackSeq`（以实际界面为准） |
| 桌面/MPRIS/通知 | 切歌元数据在起播后发布（`pages.go:897-901`） | 在边界消息里发布，避免元数据早于/晚于音频太多 |
| 私人 FM | 下一首要“先上报完成、再拉取”，不是预取 URL | 能否 gapless 取决于下一首是否已在本地预备；否则 FM 保留有间隙路径 |
| 内存 | 每个 `byteStream` 窗口上限 64MiB（`stream.go:19`） | 预备下一首**不能**再开一个 64MiB 窗口：给 prepared stream 设小窗口（起步缓冲 + 少量预读），切换后再放宽；否则内存占用可能接近翻倍 |
| 连接数 | 音频流本来独占一条连接，不计入 HTTP 并发额度 | 预备阶段会短暂同时存在两条音频连接，需确认服务端不限制，且不占用 `HTTPConcurrency` 以外的额度 |
| 设置持久化 | 是否提供“无缝过渡”开关 | 引擎默认开启；设置页开关以实际界面为准，若提供需沿用 §1.1 独立偏好文件策略 |

### 3.6 测试与验收

- **离线（已实现，不需要声卡）**：`gapless_test.go` 用可记录 PCM 的 fake Sink 跑两段 `sample.mp3` 完整边界（`SetNext` 预载）：断言输出 **192000 帧（4.000s @48kHz）**、边界最长全零 **1 帧**、Flush **0 次**、`TrackSeq` 由 0 变 1、切换后 `Duration≈2s`；另有预载失败回退、格式不一致回退、关闭 gapless、Close 不残留 goroutine 的用例。初稿列的 WAV 拼接用例仍可补。
- **MP3 裁剪（已实现）**：`trim_test.go` 断言 `sample.mp3` 裁剪后 = 88200 样本、`skip=1728` / `length=88200`；仍待补一个无 Xing 标签的 MP3 用例，确认不会误裁。
- **FLAC**：两段 `sample.flac` 拼接，断言输出 `Len()` 精确相加。
- **失败路径**：`SetNext` 返回错误时断言当前曲目继续、状态不跳错、下一首结束时回退旧路径；URL 过期时断言重取一次。
- **并发/泄漏**：`go test -race`；`Close` 时 `SetNext` 已预备 → 两个 session/stream 都要退出，用 `goleak` 或显式 WaitGroup 断言（`docs/architecture.md` §11）。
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

## 5. 落地进度：A/B/C 已完成，D 待评估

初稿推荐顺序 A → B → C → D；截至 HEAD 前三项已落地，最后一项仍待评估：

1. **阶段 A：MP3 首尾裁剪（已实现，`bff8ae6`）**
   解析 LAME/Xing 的 delay/padding + 裁剪流 + fixture 测试，修正 MP3 开头静音、结尾 padding 与时长偏差。
2. **阶段 B：gapless 主链路（引擎已实现，`a420414`）**
   `Engine` 的 `SetNext`/双 session/采样边界接管、`TrackSeq`、`SetGapless` 已落地；**TUI 边界接线（队列推进、桌面快照、FM 回退）以实际界面为准**。以 FLAC 两条连续样本先通、再上 MP3 的验收仍可补；真机回环无静音段待实测。
3. **阶段 C：crossfeed（已实现，`61b983d` / `5ecb21f`）**
   已在稳定的“EQ → 写 Sink”链上加入 4 档默认关闭的交叉馈送；限幅（§4.1）与短淡化（§4.2）按需补。
4. **阶段 D（更晚，另立评估）**：crossfade（两首重叠）、mono 开关等，仍未做。

初稿的取舍理由保留供参考：gapless 影响每一首歌的默认体验、crossfeed 是默认关闭的耳机偏好项；gapless 确定“每首 session 如何交接、DSP 状态放在哪、边界如何通知 UI”，crossfeed/限幅/淡化都依赖这个稳定落点，所以先做 gapless 可避免返工。crossfade 不要和 gapless 混做——它需同时解码两首并混音、还会改变“切歌点”语义。

---

## 6. 待验证 / 风险清单

- 概念版是否实际返回多声道或带特殊布局的无损源：**待验证**（当前链路无论如何都输出不了）。
- go-mp3 是否对所有带 Xing/Info 的 MP3 都解码出静音首帧：裁剪已按 LAME delay/padding 实现，但证据仍只有本仓库 fixture，需多编码器样本验证；否则以 LAME music length/帧计数为准。
- OGG/Vorbis 的首尾裁剪是否对所有上游文件都精确：需 fixture 断言总样本数。
- 真机 oto/ALSA/PipeWire 下的无缝边界、欠载与设备热插拔：`docs/architecture.md` §13 已列为待实测。
- 预备下一首的第二个 `byteStream` 窗口对内存的影响：必须在实现时实测 RSS，并把 prepared 窗口单独设上限。
- crossfeed 档位参数已落地但仍需真实耳机主观验收；限幅器阈值/软膝、淡化时长属于听感调参，需在实现后单独做主观验收，本文不预设数值。
- 跨采样率 / 声道不一致是否支持 gapless：当前回退为常规切歌并给出 `NextReason`，支持与否待产品决策。
- gapless / crossfeed 的 TUI 设置接线与持久化以实际界面为准；引擎已实现，界面状态变化后需同步规格文档。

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
