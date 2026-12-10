# AGENTS.md

## 项目

`kgo-tui`：用 Go + Bubble Tea v2 写的**酷狗音乐概念版在线终端播放器**，Linux 优先。

当前是绿地项目：没有 `go.mod`、没有源码，已有规格文档。产品边界是**在线概念版**——不做本地曲库/导入/扫描，不做标准版或多音源，不做插件系统。

## 先读什么

| 文档 | 用途 |
|---|---|
| `docs/architecture.md` | 进程模型、包边界、`MusicAPI`/`Playback` 接口、数据流、性能与持久化 |
| `docs/features.md` | 页面范围、用户流程、每页功能、v1/phase 2、验收标准 |
| `docs/ui-ux.md` | 四区布局、视觉 token、组件、焦点、键位、鼠标、帧节奏 |
| `docs/kugou-api.md` | 概念版 lite 配置、签名、设备身份、登录、端点清单、KRC |
| `kamusic-tui-源码通读.md` | 仅作背景资料。它是 C# KaMusic TUI 的通读，噪声多；**不要当当前规格，也不要照搬实现** |

写 UI 前读 `ui-ux.md`，写功能前读 `features.md`，写数据层前读 `kugou-api.md`，动架构前读 `architecture.md`。

## 技术栈（已确认）

- Go 1.27.4，module：`github.com/rinnki-L/kgo-tui`
- Bubble Tea v2.3.0、Lip Gloss v2.1.1、Bubbles v2.2.2
- v2 的 module 路径是 `charm.land/...`，不是 `github.com/charmbracelet/.../v2`；用 GitHub 路径会报 `module declares its path as: charm.land/bubbletea/v2`。
- 数据层：**原生 Go** 重实现 `MakcRe/KuGouMusicApi` 的协议子集（`platform=lite`）。Node 不进运行时，只作为开发期对拍工具。
- 播放层：**纯 Go** 解码（先 MP3/FLAC）+ `oto` 输出；不使用 cgo；不把 mpv 作为默认后端。mpv 只在某个格式纯 Go 解不了时，作为 `Playback` 的可选回退。
- 单进程、单二进制、无本地 HTTP 服务、无 Node/mpv 常驻进程。

```bash
export GOPROXY=https://goproxy.cn,direct   # 本机直连 proxy.golang.org 失败，必须走镜像
go mod init github.com/rinnki-L/kgo-tui
go get charm.land/bubbletea/v2@v2.3.0 charm.land/lipgloss/v2@v2.1.1 charm.land/bubbles/v2@v2.2.2
go get github.com/ebitengine/oto/v3@v3.5.1 github.com/gopxl/beep/v2@v2.1.1
```

## 命令

```bash
go run ./cmd/kgo-tui          # 运行
go build ./...                # 构建
go test ./...                 # 全部测试
go test ./internal/tui -run TestName -v   # 单个测试
go vet ./... && gofmt -l .    # 提交前检查
```

目录约定：`cmd/kgo-tui/`（入口）、`internal/tui/`（Model/Update/View、页面、模态）、`internal/kugou/`（原生 API 客户端）、`internal/player/`（队列、解码、缓冲、状态）、`internal/audio/`（输出、重采样）、`internal/config/`（设置与会话）、`internal/theme/`（配色与动态主色）。

## Bubble Tea v2 易错点

网上大量教程是 v1，直接照抄会编译失败：

- `View()` 返回 `tea.View`，用 `tea.NewView(s)` 构造，**不是返回 `string`**。
- `AltScreen`、`MouseMode`、`WindowTitle` 等是 `tea.View` 的字段，每帧在 `View()` 里设置；v2 没有 `tea.WithAltScreen()` / `tea.WithMouseCellMotion()`。
- 按键消息是 `tea.KeyPressMsg` / `tea.KeyReleaseMsg`（不是 `tea.KeyMsg`）；判断用 `msg.String()` 或 `msg.Key().Code`。
- 鼠标消息有具体类型（`MouseClickMsg`、`MouseWheelMsg` 等），坐标从 0 开始；可在 `tea.View.OnMouse` 里做基于上一帧内容的命中测试，不要手写 SGR 解析。
- **图片协议已内置**：`tea.View.Images []tea.Image` 自动探测 Kitty / iTerm2 / Sixel / 半块，并做缩放与裁剪。不要移植 C# 的 `TerminalCapabilities`、`ImageProtocolEncoder`、`Canvas` 图片占位和 `TerminalRenderer`；只需在 `tea.Cmd` 里下载/解码封面，缓存 `image.Image`。
- 帧刷新用 `tea.Tick` / `tea.Every` 驱动，不要自己写事件循环、差量渲染、ANSI 生成。Bubble Tea 的渲染器负责这些。

## 实现硬约束

- 数据层只做概念版 `lite`；标准版与概念版 Token/Cookie 不通用。
- 播放/网络/解码/图片处理不得在 `Update` 里同步执行；全部走 `tea.Cmd` 或后台 goroutine。
- 异步请求带代次，过期结果丢弃；写操作不自动重试。
- 帧节奏：沉浸播放约 60ms、普通播放 250ms、空闲/暂停 900ms；暂停时不要高频 tick。
- 焦点只有 `Navigation` / `Content`；输入顺序：模态 > 输入框 > 全局键 > 页面键；`Esc` 分层。
- 选中态 = 背景 + `▸`，不能只靠背景色；16 色终端也要可辨认。
- CJK/全角/emoji 宽度交给 Lip Gloss/Bubble Tea（uniseg），不要自己数 rune/字节。
- 界面文案用中文；空态/加载态/未登录态都要告诉用户下一步按什么。
- 封面按目标尺寸缩小后缓存；不要每帧新建图片值。
- 频谱从解码 PCM 取样，单次解码共用；FFT 刷新上限约 30fps。
- 持久化用 XDG（`~/.config/kgo-tui`、`~/.local/share/kgo-tui` 或 `~/.cache/kgo-tui`）；会话/Token 权限 `0600`，不得写进日志。
- v1 不验收私人 FM/探索发现；未完成时入口显示未开放，不做假数据。新建/删除歌单、短信登录、Hi-Res、FM 红心/不喜欢上报都按 phase 2 处理。
- 图片协议由 Bubble Tea 启动时探测；设置页只写偏好，下次启动生效，不要承诺运行中切换。设置里的“关闭图片”是应用层不放入 `View.Images`。

## 文档维护

- `docs/` 是当前实现的规格来源；行为变化时同步改对应文档，不要只改代码。
- UI/布局/键位变化 → `docs/ui-ux.md`；功能与范围变化 → `docs/features.md`；接口/并发/缓存变化 → `docs/architecture.md`；端点/签名/字段变化 → `docs/kugou-api.md`。
- 不要把《源码通读》里的 C# 类名、`%APPDATA%`、BASS、本地 `kugou-player.db`、Windows DPAPI 等噪声带进 Go 实现。
- 端点和参数以 `docs/kugou-api.md` 为准；不确定的标“待验证”，不要猜。