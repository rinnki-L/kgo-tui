# AGENTS.md

## 项目

`kgo-tui`：用 Go + Bubble Tea 写的酷狗音乐概念版终端播放器（Linux 优先）。

当前是绿地项目：仓库里只有设计参考文档 `kamusic-tui-源码通读.md`，没有 `go.mod`、没有源码。写任何代码前先读该文档的 §4（界面骨架）、§7（输入与模态）、§14（移植建议）；它是 **UI/UX 规格**，不是要逐行翻译的代码。

## 技术栈（已确认）

- Go 1.27.4（本机），module：`github.com/rinnki-L/kgo-tui`
- Bubble Tea v2.3.0、Lip Gloss v2.1.1、Bubbles v2.2.2
- **v2 的 module 路径是 `charm.land/...`，不是 `github.com/charmbracelet/.../v2`**。用 GitHub 路径 `go get` 会报 `module declares its path as: charm.land/bubbletea/v2`。
- 音频先不接：UI 只依赖自定义 `Playback` 接口 + 假实现。后续后端优先用本机已装的 `mpv` + JSON IPC，不要把 mpv 调用散进 UI 代码。

```bash
export GOPROXY=https://goproxy.cn,direct   # 本机直连 proxy.golang.org 失败，必须走镜像
go mod init github.com/rinnki-L/kgo-tui
go get charm.land/bubbletea/v2@v2.3.0 charm.land/lipgloss/v2@v2.1.1 charm.land/bubbles/v2@v2.2.2
```

## 命令

```bash
go run ./cmd/kgo-tui          # 运行
go build ./...                # 构建
go test ./...                 # 全部测试
go test ./internal/tui -run TestName -v   # 单个测试
go vet ./... && gofmt -l .     # 提交前检查
```

目录约定：`cmd/kgo-tui/`（入口）、`internal/tui/`（Model/Update/View、页面、模态）、`internal/player/`（Playback 接口与假实现）、`internal/kugou/`（API 客户端）、`internal/config/`（设置与会话）。

## Bubble Tea v2 易错点

网上大量教程是 v1，直接照抄会编译失败：

- `View()` 返回 `tea.View`，用 `tea.NewView(s)` 构造，**不是返回 `string`**。
- `AltScreen`、`MouseMode`、`WindowTitle` 等是 `tea.View` 的字段，每帧在 `View()` 里设置；v2 没有 `tea.WithAltScreen()` / `tea.WithMouseCellMotion()`。
- 按键消息是 `tea.KeyPressMsg` / `tea.KeyReleaseMsg`（不是 `tea.KeyMsg`）；判断用 `msg.String()` 或 `msg.Key().Code`。
- 鼠标消息有具体类型（`MouseClickMsg`、`MouseWheelMsg` 等），坐标从 0 开始；可在 `tea.View.OnMouse` 里做基于上一帧内容的命中测试，不要手写 SGR 解析。
- **图片协议已内置**：`tea.View.Images []tea.Image` 自动探测 Kitty / iTerm2 / Sixel / 半块，并做缩放与裁剪。不要移植 C# 的 `TerminalCapabilities`、`ImageProtocolEncoder`、`Canvas` 图片占位和 `TerminalRenderer`；只需在 `tea.Cmd` 里下载/解码封面，缓存 `image.Image`。
- 帧刷新用 `tea.Tick` / `tea.Every` 驱动，不要自己写事件循环、差量渲染、ANSI 生成。Bubble Tea 的渲染器负责这些。

## 必须遵守的 UI 规格

数值见文档 §14.1，先从照搬开始：底部播放栏 4 行；宽度 ≥88 显示 22 列导航栏；≥112 显示右侧栏（`clamp(28%, 30, 42)`）；私人 FM 隐藏右侧栏；探索网格 ≥96 三列 / ≥50 两列 / 否则一列；卡片高 6 行。

- 帧节奏：沉浸播放 60ms、普通播放 250ms、空闲 900ms；暂停/空闲不要高频重绘。
- 焦点只有 `Navigation` 与 `Content`，`Tab` 切换，聚焦边框用 accent。
- 输入路由顺序固定：模态 > 输入框 > 全局键 > 页面键。模态打开时页面快捷键必须失效；`Esc` 不是无条件退出，先返回上一层/关模态。
- 异步加载带请求代次（generation）：`tea.Cmd` 的结果返回后，代次过期就丢弃，避免快速切页闪回旧数据。
- 选中态不能只靠背景色：保留 `▸` 标记，低色深终端也要可辨认。
- 页面清单与键位以文档 §4.3、§7 为准，不要自创；界面文案用中文，并保留「空态/加载态/未登录态告诉用户下一步按什么」的习惯。
- CJK 宽度交给 Lip Gloss / Bubble Tea（uniseg），不要自己数字节或 rune 宽度；不要移植 `TextWidth`。

## 移植时不要照搬的部分

- C# 的 `Tui/` 整层（输入、画布、差量渲染、ANSI、宽度）在 Go 侧由 Bubble Tea/Lip Gloss 提供，重写只会重复造轮子。
- `%APPDATA%/kugou/...` 路径、Windows DPAPI、与桌面端共享 `kugou-player.db` 都是 C# 桌面生态的假设。Linux 用 XDG（`~/.config/kgo-tui`、`~/.local/share/kgo-tui`）；会话/Token 文件权限 `0600`，不得写进日志；没有桌面端就不要假设共享数据库。
- 文档中的 BASS、多声道/环绕/EQ/无缝过渡属于音频后端能力，UI 先行阶段只用接口占位，别在 view 层伪造实现。