#!/bin/sh
# kgo-tui 安装脚本：下载对应 Linux 架构的 release 二进制、校验 sha256 并安装到 PATH。
#
# 用法：
#   curl -fsSL https://raw.githubusercontent.com/rinnki-L/kgo-tui/master/scripts/install.sh | sh
#
# 可选环境变量：
#   KGO_VERSION       指定版本 tag（如 v0.1.0），默认取最新 release
#   KGO_GITHUB_BASE   下载基础地址，默认 https://github.com
#                     国内镜像示例：https://gh-proxy.com/https://github.com
#   KGO_API_BASE      查询最新 release 的 API 地址，默认 https://api.github.com
#   KGO_INSTALL_DIR   安装目录，默认 $HOME/.local/bin
#   KGO_DRY_RUN=1     只打印将执行的动作，不实际下载或写入
set -eu

OWNER="rinnki-L"
REPO="kgo-tui"

GITHUB_BASE="${KGO_GITHUB_BASE:-https://github.com}"
API_BASE="${KGO_API_BASE:-https://api.github.com}"
INSTALL_DIR="${KGO_INSTALL_DIR:-$HOME/.local/bin}"
DRY_RUN="${KGO_DRY_RUN:-}"

# 去掉可能存在的末尾斜杠，避免拼出双斜杠。
GITHUB_BASE="${GITHUB_BASE%/}"
API_BASE="${API_BASE%/}"

say() { printf '%s\n' "$*"; }
err() { printf '错误：%s\n' "$*" >&2; exit 1; }

run() {
	if [ -n "$DRY_RUN" ]; then
		printf '[dry-run] %s\n' "$*"
	else
		"$@"
	fi
}

# 仅支持 Linux。
os="$(uname -s)"
[ "$os" = "Linux" ] || err "仅支持 Linux，当前系统为 $os"

# 架构映射。
machine="$(uname -m)"
case "$machine" in
	x86_64 | amd64) arch="amd64" ;;
	aarch64 | arm64) arch="arm64" ;;
	*) err "暂不支持当前架构 '$machine'（仅支持 x86_64/amd64 与 aarch64/arm64）" ;;
esac

# 选择下载工具。
if command -v curl >/dev/null 2>&1; then
	downloader="curl"
elif command -v wget >/dev/null 2>&1; then
	downloader="wget"
else
	err "未找到 curl 或 wget，请先安装其中之一"
fi

# 校验工具。
if command -v sha256sum >/dev/null 2>&1; then
	sha_cmd="sha256sum"
elif command -v shasum >/dev/null 2>&1; then
	sha_cmd="shasum -a 256"
else
	err "未找到 sha256sum 或 shasum，无法校验下载文件"
fi

# 取 URL 内容到标准输出（用于查询 release API）。
fetch_stdout() {
	url="$1"
	if [ "$downloader" = "curl" ]; then
		curl -fsSL "$url"
	else
		wget -q -O - "$url"
	fi
}

# 下载到文件。
fetch_file() {
	url="$1"
	out="$2"
	if [ "$downloader" = "curl" ]; then
		curl -fsSL -o "$out" "$url"
	else
		wget -q -O "$out" "$url"
	fi
}

# 解析版本。
version="${KGO_VERSION:-}"
if [ -z "$version" ]; then
	api_url="$API_BASE/repos/$OWNER/$REPO/releases/latest"
	if [ -n "$DRY_RUN" ]; then
		printf '[dry-run] 查询最新版本：%s\n' "$api_url"
		version="<latest>"
	else
		say "正在查询最新版本：$api_url"
		release_json="$(fetch_stdout "$api_url")" ||
			err "查询最新 release 失败，可设置 KGO_VERSION（如 v0.1.0）后重试"
		version="$(printf '%s\n' "$release_json" |
			sed -n 's/.*"tag_name":[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)"
		[ -n "$version" ] || err "无法从 release API 解析版本号，请设置 KGO_VERSION 后重试"
	fi
fi

asset="kgo-linux-$arch"
download_base="$GITHUB_BASE/repos/$OWNER/$REPO/releases/download/$version"
asset_url="$download_base/$asset"
sums_url="$download_base/sha256sums.txt"

say "版本：$version"
say "架构：linux/$arch"
say "安装目录：$INSTALL_DIR"

if [ -z "$DRY_RUN" ]; then
	tmpdir="$(mktemp -d)"
	cleanup() { rm -rf "$tmpdir"; }
	trap cleanup EXIT
	trap 'cleanup; exit 1' INT TERM
	bin_path="$tmpdir/$asset"
	sums_path="$tmpdir/sha256sums.txt"

	say "正在下载：$asset_url"
	fetch_file "$asset_url" "$bin_path" || err "下载二进制失败：$asset_url"

	say "正在下载：$sums_url"
	fetch_file "$sums_url" "$sums_path" || err "下载校验文件失败：$sums_url"

	expected="$(awk -v name="$asset" '$2 == name || $2 == "*" name { print $1; exit }' "$sums_path")"
	[ -n "$expected" ] || err "校验文件中找不到 $asset 的记录"
	actual="$($sha_cmd "$bin_path" | awk '{ print $1 }')"
	if [ "$expected" != "$actual" ]; then
		rm -f "$bin_path" "$sums_path"
		err "sha256 校验失败：期望 $expected，实际 $actual（已删除临时文件）"
	fi
	say "sha256 校验通过：$actual"

	run mkdir -p "$INSTALL_DIR"
	run install -m 755 "$bin_path" "$INSTALL_DIR/kgo"
	say "已安装：$INSTALL_DIR/kgo"
else
	printf '[dry-run] %s\n' "下载 $asset_url -> <临时目录>/$asset"
	printf '[dry-run] %s\n' "下载 $sums_url -> <临时目录>/sha256sums.txt"
	printf '[dry-run] %s\n' "校验 $asset 的 sha256"
	printf '[dry-run] %s\n' "mkdir -p $INSTALL_DIR"
	printf '[dry-run] %s\n' "install -m 755 <临时目录>/$asset $INSTALL_DIR/kgo"
	printf '[dry-run] %s\n' "已安装（dry-run 未写入）：$INSTALL_DIR/kgo"
fi

# 检查安装目录是否在 PATH 中。
case ":${PATH:-}:" in
	*":$INSTALL_DIR:"*) ;;
	*)
		say "提示：$INSTALL_DIR 不在 PATH 中，请把下面这行加入 shell 配置并重新登录："
		say "  export PATH=\"$INSTALL_DIR:\$PATH\""
		;;
esac

say "输入 kgo 启动"