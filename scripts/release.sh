#!/usr/bin/env bash
# 构建 lumen 发行 zip（内网共享分发）。用法: bash scripts/release.sh
# 依赖：git、Go、bun、sha256sum（Git Bash 自带）；zip 打包按优先级使用
# zip 命令 → Windows 自带 bsdtar（System32\tar.exe，-a 按扩展名产出真 zip）
# → PowerShell Compress-Archive，任一可用即可。
set -euo pipefail
cd "$(dirname "$0")/.."

VERSION="$(git describe --tags --always)"
COMMIT="$(git rev-parse --short HEAD)"
LDFLAGS="-X lumen/internal/version.Version=${VERSION} -X lumen/internal/version.Commit=${COMMIT}"
DIST="dist/lumen-${VERSION}"

# zip_out <archive> <files...>：在当前目录把文件打进 archive（相对路径）。
zip_out() {
  local out="$1"; shift
  if command -v zip >/dev/null 2>&1; then
    zip -q "$out" "$@"
  elif [ -x /c/WINDOWS/System32/tar.exe ]; then
    /c/WINDOWS/System32/tar.exe -a -c -f "$out" "$@"
  elif command -v powershell >/dev/null 2>&1; then
    local paths
    paths="$(IFS=,; echo "$*")"
    powershell -NoProfile -Command "Compress-Archive -Path ${paths} -DestinationPath ${out} -Force"
  else
    echo "no zip tool available (zip / System32 tar.exe / powershell)" >&2
    return 1
  fi
}

echo "==> release ${VERSION} (${COMMIT})"

echo "==> tests"
export PATH="$PATH:/c/Program Files/Go/bin"
go vet ./...
# gofmt -l 退出码恒 0，必须按输出内容判定（空=干净）
test -z "$(gofmt -l .)" || { echo "gofmt dirty:"; gofmt -l .; exit 1; }
go test ./... -count=1

echo "==> web build"
(cd web && bun install && bun run build)

echo "==> build binaries"
rm -rf "${DIST}"
mkdir -p "${DIST}"
# Windows 客户端必带桌面窗口（Wails v3，纯 Go、CGO_ENABLED=0），写死 -tags wails；
# linux64 服务端不受影响（GUI 代码只在 cmd/lumen 且有 tag 隔离）。
# 可选：本机装了 go-winres 时给 lumen.exe 嵌入图标资源。.syso 必须落在 cmd/lumen
# （主包目录）才会被 go build 自动吃掉，且只包住客户端这次构建（别带进服务端）；
# winres.json 里的图标路径按 go-winres 语义相对 json 所在目录解析，PNG 自动转
# ico 并缩出多尺寸。没装 go-winres 则跳过，二进制无资源图标，功能无损。
WINRES_SYSO=""
if command -v go-winres >/dev/null 2>&1; then
  echo "==> go-winres (icon resource)"
  go-winres make --in build/windows/winres.json --out cmd/lumen/rsrc --arch amd64
  WINRES_SYSO="cmd/lumen/rsrc_windows_amd64.syso"
else
  echo "==> go-winres not found, skip icon resource (install: go install github.com/tc-hib/go-winres@latest)"
fi
# 注意：web build 产物在 internal/api/webdist，先 build web 再 build server 才会嵌入
GOOS=windows GOARCH=amd64 go build -tags wails -ldflags "${LDFLAGS}" -o "${DIST}/lumen.exe" ./cmd/lumen
[ -n "$WINRES_SYSO" ] && rm -f "$WINRES_SYSO"
GOOS=windows GOARCH=amd64 go build -ldflags "${LDFLAGS}" -o "${DIST}/lumen-server.exe" ./cmd/lumen-server
GOOS=linux  GOARCH=amd64 go build -ldflags "${LDFLAGS}" -o "${DIST}/lumen-server-linux" ./cmd/lumen-server
cp DEPLOY.md Dockerfile "${DIST}/"

echo "==> zips + checksums"
(cd "${DIST}" \
  && zip_out "../lumen-${VERSION}-win64.zip" lumen.exe lumen-server.exe DEPLOY.md \
  && zip_out "../lumen-server-${VERSION}-linux64.zip" lumen-server-linux Dockerfile DEPLOY.md)
(cd dist && sha256sum lumen-*.zip > "lumen-${VERSION}.sha256")
echo "==> done:"; ls -lh dist/ | tail -4
