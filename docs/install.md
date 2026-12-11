# 安装、打包与发布建议

本文给普通用户一条命令的安装方式，也给打包者与发布者建议。仓库提供 Linux 发布二进制（`.github/workflows/release.yml` 在 tag 推送时产出 `kgo-linux-amd64` / `kgo-linux-arm64` 与 `sha256sums.txt`）；AUR 包仍是模板，尚未提交。

## 0. 一行命令安装（推荐）

已有 `v*` release 后，用安装脚本自动选择架构、下载二进制、校验 sha256 并装到 `~/.local/bin/kgo`：

```bash
curl -fsSL https://raw.githubusercontent.com/rinnki-L/kgo-tui/master/scripts/install.sh | sh
```

国内网络可先经镜像下载（镜像地址通过 `KGO_GITHUB_BASE` 覆盖）：

```bash
curl -fsSL https://raw.githubusercontent.com/rinnki-L/kgo-tui/master/scripts/install.sh | KGO_GITHUB_BASE=https://gh-proxy.com/https://github.com sh
```

更稳妥的做法是先下载脚本阅读，再执行：

```bash
curl -fsSL -o /tmp/kgo-install.sh https://raw.githubusercontent.com/rinnki-L/kgo-tui/master/scripts/install.sh
less /tmp/kgo-install.sh
sh /tmp/kgo-install.sh
```

脚本行为与可用环境变量：

- 仅支持 Linux；`uname -m` 为 `x86_64`/`amd64` 时下载 `kgo-linux-amd64`，为 `aarch64`/`arm64` 时下载 `kgo-linux-arm64`，其他架构直接报错。
- 默认查询 GitHub 最新 release，可用 `KGO_VERSION=v0.1.0` 指定版本。
- `KGO_GITHUB_BASE` 覆盖下载基础地址（默认 `https://github.com`，镜像示例 `https://gh-proxy.com/https://github.com`）；`KGO_API_BASE` 覆盖查询最新版本的 API 地址（默认 `https://api.github.com`）。
- 同时下载 `sha256sums.txt` 并校验；不匹配则报错、删除临时文件并以非 0 退出。
- 安装目录默认 `$HOME/.local/bin`，可用 `KGO_INSTALL_DIR` 覆盖；目录不在 `PATH` 时会打印 `export PATH` 提示。
- `KGO_DRY_RUN=1` 只打印将执行的动作，不下载、不写入，便于核对。
- 脚本优先使用 `curl`，缺失时用 `wget`；两者都没有会给出可读错误。

卸载就是删除该二进制：

```bash
rm ~/.local/bin/kgo
```

## 1. 构建事实

- module：`github.com/rinnki-L/kgo-tui`，Go 版本以 `go.mod` 为准（当前 1.27.4）。
- **不需要 CGO**，也不需要 C 工具链；`oto` 通过 `purego` 在运行期动态加载系统音频库。
- 单进程、单二进制；Node 只在开发期用于协议对拍，发布物不包含 Node。
- 运行期外部依赖：ALSA（`libasound`）；PulseAudio 环境需要 `libpulse`，纯 PipeWire 环境需要 `pipewire-pulse` 兼容层。
- 版本号变量在 `internal/tui/model.go`（`var Version = "0.1.0-dev"`），可由 `-ldflags -X github.com/rinnki-L/kgo-tui/internal/tui.Version=<version>` 覆盖；发布 workflow 与 PKGBUILD 都会注入真实版本，未注入时回退默认值。

## 2. 构建命令

```bash
export GOPROXY=https://goproxy.cn,direct   # 国内网络建议；可换其他镜像

# 仅编译全部包（与 CI 一致，不产出可执行文件）
make build

# 产出发布二进制（安装后的命令名是 kgo），版本号按需注入
CGO_ENABLED=0 go build -trimpath \
  -ldflags "-s -w -X main.buildVersion=0.1.0 -X github.com/rinnki-L/kgo-tui/internal/tui.Version=0.1.0" \
  -o kgo ./cmd/kgo-tui

# 验证
go test ./... -count=1
go vet ./...
gofmt -l .
```

`make build` 等价于 `go build ./...`，只保证编译通过；要得到可分发文件，请显式使用 `-o`。`GOFLAGS` 无需特殊设置；交叉编译 Linux 其他架构时保持 `CGO_ENABLED=0` 即可。

发布 workflow 产出的资产命名（安装脚本按此下载）：

```text
kgo-linux-amd64
kgo-linux-arm64
sha256sums.txt
```

`sha256sums.txt` 由 `sha256sum kgo-linux-*` 生成，安装脚本只下载对应架构的文件并校验。不要附带音频、歌词、字体或任何来自酷狗的内容。

### 安装后启动（`kgo`）

无论用哪种安装方式，安装后在终端直接输入 `kgo` 即可启动：

```bash
kgo
```

前提是把安装目录加入 `PATH`：

- `make install` 会把二进制装到 `~/.local/bin/kgo`；若提示 `kgo: command not found`，把 `~/.local/bin` 加入 `PATH`（加入 shell 配置文件后重新登录）。
- 发行版包（见第 3 节）会把 `kgo` 装到 `/usr/bin/kgo`，通常已经在 `PATH` 中。

其中 `make install` 等价于 `mkdir -p ~/.local/bin && go build -trimpath -o ~/.local/bin/kgo ./cmd/kgo-tui`。

如果用 `go install` 安装，请注意它生成的可执行名**仍是 `kgo-tui`**（取自 `cmd/kgo-tui` 目录名），不是 `kgo`：

```bash
go install github.com/rinnki-L/kgo-tui/cmd/kgo-tui@latest
# 产物在 ~/go/bin/kgo-tui；需要重命名为 kgo 并放入 PATH 中的目录，例如：
mkdir -p ~/.local/bin
mv ~/go/bin/kgo-tui ~/.local/bin/kgo
# 之后即可直接输入 kgo 启动
```

也可以直接改用 `make install`，一步得到 `~/.local/bin/kgo`。

## 3. Arch Linux / AUR 建议

这里只给 PKGBUILD 结构建议，**未向 AUR 提交，也未验证包名可用性**。仓库内提供可直接参考的模板 [`packaging/PKGBUILD`](../packaging/PKGBUILD)（同样是模板，不是已发布配方）；模板已含 `build()` / `check()` / `package()`，并安装 LICENSE、README 与本文件。

- 包名：模板选 `kgo-tui`（发布 tarball 版），而非 `kgo-tui-git`（VCS 版）。原因：仓库尚无 Release/tag，模板的 `pkgver` 与 tarball URL 均为占位、`sha256sums=('SKIP')`，发布前必须改成真实 sha256；这套流程只适用于发布 tarball。若改做 `-git` 包，可把 `source` 换成 `git+https://github.com/rinnki-L/kgo-tui.git` 并长期保留 SKIP（VCS 源惯例）。
- 依赖：`depends=('alsa-lib')`；`optdepends=('pipewire-pulse: PipeWire 下的 PulseAudio 兼容' 'libpulse: PulseAudio 后端')`。
- 构建依赖：`makedepends=('go')`；若上游要求特定 Go 小版本，用 `go` 的版本约束或文档说明，而不是在 PKGBUILD 里下载私有工具链。
- 构建：在 `build()` 中设置 `export GOPROXY=${GOPROXY:-https://goproxy.cn,direct}`、`export CGO_ENABLED=0`，执行 `go build -trimpath -ldflags "-s -w -X main.buildVersion=${pkgver} -X github.com/rinnki-L/kgo-tui/internal/tui.Version=${pkgver}" -o kgo ./cmd/kgo-tui`。`buildVersion` 是 `cmd/kgo-tui/desktop.go` 里的变量（用于 MPRIS 身份串）；TUI 界面显示的 `tui.Version` 同样是变量，一并注入真实版本（见第 1 节）。
- 安装：`install -Dm755 kgo "$pkgdir/usr/bin/kgo"`；`install -Dm644 LICENSE "$pkgdir/usr/share/licenses/$pkgname/LICENSE"`；README 与 docs 可按需安装到 `/usr/share/doc/$pkgname/`。包名仍为 `kgo-tui` 时，用 `provides=('kgo')` 声明安装后的命令名。
- 不要安装 `session.json`、`device.json`、`volume.json`、日志或缓存；这些由程序首次启动时在用户 XDG 目录下创建，目录 0700，会话/设备文件 0600。

AUR 提交前必须自行完成：许可证核对（仓库根 `LICENSE` 为 MIT）、包构建与 `namcap`、在干净 chroot 中启动一次无音频设备回退路径、确认不打包任何酷狗内容。

## 4. 其他发行版

- Debian/Ubuntu：运行时依赖 `libasound2`；PulseAudio/PipeWire 环境加 `libpulse0`。包内只放二进制、LICENSE 与文档，`Description` 注明非官方客户端。
- Fedora：`alsa-lib`，可选 `pulseaudio-libs`。
- 通用 tarball：优先提供 `linux-amd64` / `linux-arm64`。`CGO_ENABLED=0` 构建的产物是单文件、无外部进程依赖，但并非静态链接：它动态链接 glibc，并在运行期通过 `purego` 动态加载系统音频库（ALSA/Pulse）；目标机仍需这些音频库，无音频库时程序会回退静默播放并提示，不应把它伪装成“完整可用”。需要更小体积可用 `strip` 或 `-ldflags "-s -w"`（PKGBUILD 已用）。

## 5. 发布检查清单

1. `make check` 全绿（`go build ./...`、`go test ./... -count=1`、`go vet ./...`、`gofmt -l .` 为空）。
2. `go test ./... -race -count=1` 通过；CI 见 `.github/workflows/ci.yml`。
3. README 中的键位、路径、依赖与实际代码一致；`docs/` 的待确认项没有被写成已承诺能力。
4. LICENSE、README 免责声明（逆向实现、上游 MIT 只覆盖代码、内容版权归酷狗、仅供个人学习）随包发布。
5. 二进制不包含 token、cookie、设备指纹、播放 URL 或任何用户数据；发布前在全新 XDG 目录启动检查一次。
6. 发布说明写清已知限制：真实声卡验收范围、VBR Seek 误差、URL/二维码有效期推断、歌单搜索数量、头像与动态主色占位。