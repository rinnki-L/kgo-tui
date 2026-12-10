#!/usr/bin/env bash
# 内存基准：运行 TUI View 基准并输出 pprof top。
set -euo pipefail
cd "$(dirname "$0")/.."

export GOPROXY="${GOPROXY:-https://goproxy.cn,direct}"
outdir="${TMPDIR:-/tmp}/kgo-tui-pprof"
mkdir -p "$outdir"

go test ./internal/tui -run '^$' -bench BenchmarkModelView -benchmem -memprofile "$outdir/mem.out"
go tool pprof -top -nodecount=20 "$outdir/mem.out"