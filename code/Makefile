# uart-mcp 构建脚本（备选；本机 Windows 未安装 make 时请用 ./build.sh）
#
#   make build    编译当前平台二进制到 bin/
#   make dist     六平台静态交叉编译到 dist/
#   make check    vet + test（CI 门禁）
#   make race     竞态检测
#   make clean    清理产物

BINARY     := uart_mcp
PKG        := ./cmd/uart-mcp
BIN_DIR    := bin
DIST_DIR   := dist
VERSION    ?= 0.1.0

COMMIT     ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo dev)
BUILD_TIME ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || echo unknown)
VER_PKG    := github.com/meanshe/uart-mcp/internal/version
LDFLAGS    := -s -w \
	-X $(VER_PKG).Version=$(VERSION) \
	-X $(VER_PKG).Commit=$(COMMIT) \
	-X $(VER_PKG).BuildTime=$(BUILD_TIME)

BUILD_FLAGS := -trimpath -buildmode=exe -ldflags "$(LDFLAGS)"

.PHONY: all build dist test race vet check clean fmt tidy

all: check

## build: 编译当前平台静态二进制
build:
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=0 go build $(BUILD_FLAGS) -o $(BIN_DIR)/$(BINARY) $(PKG)
	@echo "==> $(BIN_DIR)/$(BINARY)"

## dist: 六平台静态交叉编译（参数集见 编译规范.md §6.2）
dist:
	@mkdir -p $(DIST_DIR)
	CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 GOAMD64=v1   go build $(BUILD_FLAGS) -o $(DIST_DIR)/$(BINARY)-linux-amd64    $(PKG)
	CGO_ENABLED=0 GOOS=linux   GOARCH=arm64 GOARM64=v8.0 go build $(BUILD_FLAGS) -o $(DIST_DIR)/$(BINARY)-linux-aarch64 $(PKG)
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 GOAMD64=v1   go build $(BUILD_FLAGS) -o $(DIST_DIR)/$(BINARY)-win-amd64.exe $(PKG)
	CGO_ENABLED=0 GOOS=linux   GOARCH=arm   GOARM=5      go build $(BUILD_FLAGS) -o $(DIST_DIR)/$(BINARY)-linux-armv5   $(PKG)
	CGO_ENABLED=0 GOOS=linux   GOARCH=arm   GOARM=7      go build $(BUILD_FLAGS) -o $(DIST_DIR)/$(BINARY)-linux-armv7   $(PKG)
	CGO_ENABLED=0 GOOS=linux   GOARCH=arm64 GOARM64=v8.0 go build $(BUILD_FLAGS) -o $(DIST_DIR)/$(BINARY)-linux-arm64  $(PKG)
	@echo "==> 产物在 $(DIST_DIR)/"

## test: 全部单元测试与进程内端到端
test:
	go test ./... -count=1 -timeout 600s

## race: 并发竞态检测
race:
	go test -race ./... -count=1 -timeout 300s

## vet: 静态检查
vet:
	go vet ./...

## fmt: 格式化
fmt:
	gofmt -l -w ./cmd ./internal ./tests

## tidy: 整理依赖
tidy:
	go mod tidy

## check: CI 门禁
check: vet test

## clean: 清理产物
clean:
	@rm -rf $(BIN_DIR) $(DIST_DIR)
	@echo "==> 清理完成"
