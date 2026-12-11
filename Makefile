GOPROXY ?= https://goproxy.cn,direct
export GOPROXY

.PHONY: run build install test vet fmt check bench pprof clean

run:
	go run ./cmd/kgo-tui

build:
	go build ./...

# 安装后命令名为 kgo，放到 ~/.local/bin（需确保该目录在 PATH 中）。
install:
	mkdir -p $(HOME)/.local/bin
	go build -trimpath -o $(HOME)/.local/bin/kgo ./cmd/kgo-tui

test:
	go test ./... -count=1

vet:
	go vet ./...

fmt:
	gofmt -w .

check: build test vet
	@out=$$(gofmt -l .); if [ -n "$$out" ]; then echo "需要 gofmt:"; echo "$$out"; exit 1; fi

bench:
	go test ./internal/tui -run '^$$' -bench . -benchmem

# 内存基准：跑 BenchmarkModelView 并输出 pprof top。
pprof:
	@mkdir -p /tmp/kgo-tui-pprof
	go test ./internal/tui -run '^$$' -bench BenchmarkModelView -benchmem -memprofile /tmp/kgo-tui-pprof/mem.out
	go tool pprof -top -nodecount=20 /tmp/kgo-tui-pprof/mem.out

clean:
	rm -f $(HOME)/.local/bin/kgo
