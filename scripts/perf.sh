#!/usr/bin/env bash
# 性能预算实测：View 每帧分配、频谱分析、封面缓存命中、启动首帧、稳态 RSS 与空闲 CPU。
# 结果只打印，不写入仓库；人工核对 docs/architecture.md §10 的预算。
set -euo pipefail
cd "$(dirname "$0")/.."

export GOPROXY="${GOPROXY:-https://goproxy.cn,direct}"
outdir="${TMPDIR:-/tmp}/kgo-tui-perf"
mkdir -p "$outdir"

echo "== 构建 =="
go build -o "$outdir/kgo-tui" ./cmd/kgo-tui
ls -l "$outdir/kgo-tui" | awk '{print "binary_bytes=" $5}'

echo
echo "== View 每帧分配（120x40 空闲帧） =="
go test ./internal/tui -run '^$' -bench BenchmarkModelView -benchmem -benchtime=2s

echo
echo "== 频谱分析（30fps 上限下的单次成本） =="
go test ./internal/player -run '^$' -bench BenchmarkAnalyzerUpdate -benchmem -benchtime=2s

echo
echo "== 封面缓存命中 =="
go test ./internal/imagecache -run '^$' -bench BenchmarkCacheHit -benchmem -benchtime=1s

echo
echo "== 启动到首帧 / 稳态 RSS / 空闲 CPU（120x40，伪终端） =="
BIN="$outdir/kgo-tui" python3 - <<'PY'
import fcntl, os, pty, select, signal, struct, termios, time

binpath = os.environ["BIN"]
w, h = 120, 40
env = dict(os.environ)
base = os.environ.get("TMPDIR", "/tmp") + "/kgo-tui-perf/run"
env["XDG_CONFIG_HOME"] = base + "/config"
env["XDG_DATA_HOME"] = base + "/data"
env["XDG_CACHE_HOME"] = base + "/cache"
env["TERM"] = "xterm-256color"

pid, fd = pty.fork()
if pid == 0:
    os.execvpe(binpath, [binpath], env)
fcntl.ioctl(fd, termios.TIOCSWINSZ, struct.pack("HHHH", h, w, 0, 0))

start = time.monotonic()
first = None
buf = b""
while time.monotonic() - start < 8:
    r, _, _ = select.select([fd], [], [], 0.02)
    if fd in r:
        try:
            data = os.read(fd, 65536)
        except OSError:
            break
        if not data:
            break
        buf += data
        if first is None and b"\x1b[" in buf and len(buf) > 200:
            first = time.monotonic() - start
            break

time.sleep(1.0)
rss = ""
threads = ""
with open(f"/proc/{pid}/status") as f:
    for line in f:
        if line.startswith("VmRSS:"):
            rss = line.split(":", 1)[1].strip()
        elif line.startswith("Threads:"):
            threads = line.split(":", 1)[1].strip()

def cpu(pid):
    with open(f"/proc/{pid}/stat") as f:
        parts = f.read().split()
    return (int(parts[13]) + int(parts[14])) / os.sysconf("SC_CLK_TCK")

c0 = cpu(pid)
time.sleep(5.0)
c1 = cpu(pid)

print(f"first_frame_s={first:.4f}" if first is not None else "first_frame_s=timeout")
print(f"vmrss_1s_kb={rss}")
print(f"threads={threads}")
print(f"idle_cpu_5s_s={c1 - c0:.3f} ({((c1 - c0) / 5.0) * 100:.1f}% of one core)")

os.kill(pid, signal.SIGTERM)
deadline = time.monotonic() + 5
code = None
while time.monotonic() < deadline:
    r, _, _ = select.select([fd], [], [], 0.05)
    if fd in r:
        try:
            os.read(fd, 65536)
        except OSError:
            pass
    got, st = os.waitpid(pid, os.WNOHANG)
    if got == pid:
        code = os.waitstatus_to_exitcode(st)
        break
print(f"shutdown_exit_code={code}")
if code is None:
    os.kill(pid, signal.SIGKILL)
PY