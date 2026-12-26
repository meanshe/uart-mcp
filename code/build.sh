#!/usr/bin/env bash
# uart-mcp 六平台静态交叉编译 + 投放（依 arm-devtool 编译规范 §7 Step 0-6）
#
# 用法：
#   ./build.sh             门禁 + 六份编译 + 投放 + 软链 + SHA256 校验
#   VERSION=1.2.0 ./build.sh
#   REPO=<arm-devtool 仓库根目录> ./build.sh   # 兄弟仓库不在相邻目录时显式指定
#
# 产物：CGO_ENABLED=0 的单文件静态二进制，目标机不需要 Go / Python / Node 运行时。
set -euo pipefail

cd "$(dirname "$0")"

# 投放宿主根目录：REPO 显式指定优先，其次取与本仓相邻的兄弟检出；绝不写死某台机器的路径。
DEFAULT_REPO="$(cd ../../arm-devtool-mcp 2>/dev/null && pwd || true)"
REPO="${REPO:-$DEFAULT_REPO}"
if [ -z "$REPO" ] || [ ! -d "$REPO/arm-devtool" ]; then
  echo "错误：找不到 arm-devtool 仓库，请用 REPO=<arm-devtool 仓库根目录> 指定" >&2
  exit 1
fi
CMD=./cmd/uart-mcp
PKG=uart-mcp
NAME=uart_mcp
ROOT="$REPO/arm-devtool"
STAGE="$(mktemp -d)"
trap 'rm -rf -- "$STAGE" >/dev/null 2>&1 || true' EXIT

VERSION="${VERSION:-0.1.0}"
COMMIT="${COMMIT:-$(git rev-parse --short HEAD 2>/dev/null || echo dev)}"
BUILD_TIME="${BUILD_TIME:-$(date -u +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || echo unknown)}"
VER_PKG="github.com/meanshe/uart-mcp/internal/version"
LDFLAGS="-s -w -X ${VER_PKG}.Version=${VERSION} -X ${VER_PKG}.Commit=${COMMIT} -X ${VER_PKG}.BuildTime=${BUILD_TIME}"

command -v go >/dev/null 2>&1 || { echo "错误：找不到 go 命令" >&2; exit 1; }

place() {
  mkdir -p "$(dirname "$2")"
  if command -v install >/dev/null 2>&1; then
    install -m 0755 "$1" "$2"
  else
    cp "$1" "$2"
    chmod 0755 "$2"
  fi
}

sha() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | cut -d' ' -f1
  else
    openssl dgst -sha256 -r "$1" | cut -d' ' -f1
  fi
}

echo "== Step 1 源码门禁（§6.1） =="
if [ -n "$(gofmt -l .)" ]; then
  echo "错误：gofmt 未通过：" >&2
  gofmt -l . >&2
  exit 1
fi
go vet ./...
go test ./... -count=1
go test -race ./... -count=1 -timeout 300s

echo "== Step 2 六份交叉编译（§6.2 / §7 Step 2，唯一参数集） =="
CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 GOAMD64=v1   go build -trimpath -buildmode=exe -ldflags "$LDFLAGS" -o "$STAGE/${NAME}-linux-amd64"    "$CMD"
CGO_ENABLED=0 GOOS=linux   GOARCH=arm64 GOARM64=v8.0 go build -trimpath -buildmode=exe -ldflags "$LDFLAGS" -o "$STAGE/${NAME}-linux-aarch64" "$CMD"
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 GOAMD64=v1   go build -trimpath -buildmode=exe -ldflags "$LDFLAGS" -o "$STAGE/${NAME}-win-amd64.exe" "$CMD"
CGO_ENABLED=0 GOOS=linux   GOARCH=arm   GOARM=5      go build -trimpath -buildmode=exe -ldflags "$LDFLAGS" -o "$STAGE/${NAME}-linux-armv5"    "$CMD"
CGO_ENABLED=0 GOOS=linux   GOARCH=arm   GOARM=7      go build -trimpath -buildmode=exe -ldflags "$LDFLAGS" -o "$STAGE/${NAME}-linux-armv7"    "$CMD"
CGO_ENABLED=0 GOOS=linux   GOARCH=arm64 GOARM64=v8.0 go build -trimpath -buildmode=exe -ldflags "$LDFLAGS" -o "$STAGE/${NAME}-linux-arm64"   "$CMD"

echo "== Step 3 build info 校验 =="
for f in "$STAGE"/*; do
  echo "--- $(basename "$f")"
  go version -m "$f" | grep -E 'GOOS|GOARCH|GOARM|CGO_ENABLED|-trimpath|-buildmode' || true
done

echo "== Step 4 投放宿主实体（§7 Step 4） =="
place "$STAGE/${NAME}-linux-amd64"    "$ROOT/tools/mcp/packages/$PKG/bin/linux-amd64/$NAME"
place "$STAGE/${NAME}-linux-aarch64"  "$ROOT/tools/mcp/packages/$PKG/bin/linux-aarch64/$NAME"
place "$STAGE/${NAME}-win-amd64.exe"  "$ROOT/tools/mcp/packages/$PKG/bin/win-amd64/$NAME.exe"

echo "== Step 5 投放板端资产（§7 Step 5） =="
for b in linux-armv5 linux-armv7 linux-arm64; do
  place "$STAGE/${NAME}-$b" "$ROOT/tools/mcp/packages/$PKG/target/$b/$NAME"
done

echo "== Step 6 建立三条 PATH 入口软链（§7 Step 6） =="
ln -sfn "../../packages/$PKG/bin/linux-amd64/$NAME"      "$ROOT/tools/mcp/bin/linux-amd64/$NAME"      || echo "WARN: linux-amd64 软链创建失败（Windows 需开发者模式或管理员权限）" >&2
ln -sfn "../../packages/$PKG/bin/linux-aarch64/$NAME"    "$ROOT/tools/mcp/bin/linux-aarch64/$NAME"    || echo "WARN: linux-aarch64 软链创建失败" >&2
ln -sfn "../../packages/$PKG/bin/win-amd64/$NAME.exe"    "$ROOT/tools/mcp/bin/win-amd64/$NAME.exe"    || echo "WARN: win-amd64 软链创建失败" >&2
for l in \
  "$ROOT/tools/mcp/bin/linux-amd64/$NAME" \
  "$ROOT/tools/mcp/bin/linux-aarch64/$NAME" \
  "$ROOT/tools/mcp/bin/win-amd64/$NAME.exe"; do
  if [ ! -L "$l" ]; then
    echo "WARN: $l 不是符号链接；请用支持 symlink 的 shell 重建（规范 §7 注释）" >&2
  fi
done

echo "== Step 7 三份板端 SHA256 必须互不相同 =="
A="$(sha "$ROOT/tools/mcp/packages/$PKG/target/linux-armv5/$NAME")"
B="$(sha "$ROOT/tools/mcp/packages/$PKG/target/linux-armv7/$NAME")"
C="$(sha "$ROOT/tools/mcp/packages/$PKG/target/linux-arm64/$NAME")"
echo "armv5  $A"
echo "armv7  $B"
echo "arm64  $C"
if [ "$A" = "$B" ] || [ "$B" = "$C" ] || [ "$A" = "$C" ]; then
  echo "错误：三份板端资产 SHA256 有重复，GOARM/GOARM64 参数可能未生效" >&2
  exit 1
fi

echo
echo "== 完成 =="
echo "产物目录：$ROOT/tools/mcp/packages/$PKG/"
echo "版本：$VERSION  提交：$COMMIT  构建时间：$BUILD_TIME"
echo "下一步：同步 packaging/targets.json（§6.5），然后执行三次 build_allinone.py --clean"
