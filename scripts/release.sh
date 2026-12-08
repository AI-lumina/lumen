#!/usr/bin/env bash
# 构建 lumen 发行包，并做发行包的全流程验收。用法: bash scripts/release.sh [--no-verify] [--skip-linux]
#
# 两个产物目录（都是「散件目录 + zip + sha256 清单」；别的版本的包原地保留）：
#
#   dist-local/  本地包——Windows 客户端 + Windows 服务端。一台 Windows 机器上就能
#                跑通全流程：起 lumen-server.exe，双击 lumen.exe 在壳里登录。
#   dist/        服务器包——Windows 客户端 + Linux 服务端。lumen-server-<版本>-linux64.zip
#                传服务器；lumen-<版本>-win64.zip 发给同事。
#
# 两个包里的 lumen.exe 是同一次构建（带桌面窗口，-tags wails）。版本号取
# git describe --tags --always --dirty：工作树有未提交的改动时带 -dirty 后缀，
# 这种包别当正式版发。同一版本号重跑会覆盖上一次的产物。
#
# 打完包默认接着跑 scripts/release-verify.sh：解包、核对 sha256，用**包里的二进制**
# （不重新编译）把全部冒烟脚本过一遍，再把 Linux 服务端在 WSL 里真跑起来，
# Windows 客户端 ↔ Linux 服务端走全流程。
#   --no-verify   只打包，不验收
#   --skip-linux  验收时跳过 WSL 里那一段（没有 WSL 的机器用；汇总里标「未执行」）
#
# 依赖：git、Go、bun、sha256sum（Git Bash 自带）；zip 打包按优先级使用
# zip 命令 → Windows 自带 bsdtar（System32\tar.exe，-a 按扩展名产出真 zip）
# → PowerShell Compress-Archive，任一可用即可。
set -euo pipefail
cd "$(dirname "$0")/.."

VERIFY=1 SKIP_LINUX=0
for arg in "$@"; do
  case "$arg" in
    --no-verify) VERIFY=0 ;;
    --skip-linux) SKIP_LINUX=1 ;;
    *) echo "未知参数：$arg（可用：--no-verify / --skip-linux）" >&2; exit 2 ;;
  esac
done

VERSION="$(git describe --tags --always --dirty)"
COMMIT="$(git rev-parse --short HEAD)"
# VERSION 进了 rm -rf 的路径：只放行 git describe 会产出的字符。
case "$VERSION" in ""|*[!A-Za-z0-9._-]*) echo "异常的版本号：[$VERSION]" >&2; exit 2 ;; esac
LDFLAGS="-X lumen/internal/version.Version=${VERSION} -X lumen/internal/version.Commit=${COMMIT}"
DIST_LOCAL="dist-local/lumen-${VERSION}" # 本地包散件：客户端 + Windows 服务端
DIST_SERVER="dist/lumen-${VERSION}"      # 服务器包散件：客户端 + Linux 服务端
# 先构建到暂存目录再产出 zip：散件目录可能是某个终端的工作目录、里面的 exe 可能
# 正在运行（Windows 不允许删），打包不该因此失败（2026-12-08 用户边用边打包踩过）。
STAGE_LOCAL="dist-local/.stage-local-$$"
STAGE_SERVER="dist/.stage-server-$$"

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

# web build 会把 git 里的占位页 internal/webdist/dist/index.html 换成真实产物，这个
# 改动不许提交（全新克隆只 go build 会白屏）。二进制编完就还回去——只在这个文件
# 跑脚本前本来干净时才还，别盖掉已有的改动；中途失败也要还（EXIT 钩子兜一次）。
PLACEHOLDER=internal/webdist/dist/index.html
PLACEHOLDER_CLEAN=0
git diff --quiet -- "$PLACEHOLDER" && PLACEHOLDER_CLEAN=1
WINRES_SYSO=""
cleanup() {
  [ -z "$WINRES_SYSO" ] || rm -f "$WINRES_SYSO"
  [ "$PLACEHOLDER_CLEAN" = 1 ] && git checkout -- "$PLACEHOLDER"
  # EXIT 钩子最后一条命令的退出码会成为脚本的退出码：「无需还原」不能变成打包失败。
  :
}
trap cleanup EXIT

export PATH="$PATH:/c/Program Files/Go/bin:$USERPROFILE/go/bin:$USERPROFILE/.bun/bin"
# bun install 的源：本机直连 npm 不通时走镜像（已设了就不动）。
export NPM_CONFIG_REGISTRY="${NPM_CONFIG_REGISTRY:-https://registry.npmmirror.com}"

echo "==> release ${VERSION} (${COMMIT})"

echo "==> tests"
go vet ./...
# 发行包里的 lumen.exe 是 wails 构建：那一组源文件只在这个 tag 下存在，单独过一遍。
go vet -tags wails ./cmd/lumen
# gofmt -l 退出码恒 0，必须按输出内容判定（空=干净）
test -z "$(gofmt -l .)" || { echo "gofmt dirty:"; gofmt -l .; exit 1; }
go test ./... -count=1

echo "==> web build"
(cd web && bun install && bun run build && bun run test)

# publish_dir <暂存目录> <散件目录>：把本轮构建换进散件目录；目录被占用（有进程的
# 工作目录或正在运行的 exe 在里面）时保持旧的、返回 1，由调用方提示用 zip。
# 先改名再换位：rm -rf 一个被占用的目录可能删掉一半才失败，绝不能那么做。
publish_dir() {
  local stage="$1" dest="$2" old="${2}.old-$$"
  if [ -e "$dest" ]; then
    mv "$dest" "$old" 2>/dev/null || return 1 # 被占用：原样保留
  fi
  if mv "$stage" "$dest" 2>/dev/null; then
    rm -rf "$old" 2>/dev/null || true
    return 0
  fi
  [ ! -e "$old" ] || mv "$old" "$dest" 2>/dev/null || true # 失败回滚
  return 1
}

echo "==> build binaries"
rm -rf "${STAGE_LOCAL}" "${STAGE_SERVER}"
mkdir -p "${STAGE_LOCAL}" "${STAGE_SERVER}"
# Windows 客户端必带桌面窗口（Wails v3，纯 Go、CGO_ENABLED=0），写死 -tags wails；
# linux64 服务端不受影响（GUI 代码只在 cmd/lumen 且有 tag 隔离）。
# 可选：本机装了 go-winres 时给 lumen.exe 嵌入图标资源。.syso 必须落在 cmd/lumen
# （主包目录）才会被 go build 自动吃掉，且只包住客户端这次构建（别带进服务端）；
# winres.json 里的图标路径按 go-winres 语义相对 json 所在目录解析，PNG 自动转
# ico 并缩出多尺寸。没装 go-winres 则跳过，二进制无资源图标，功能无损。
if command -v go-winres >/dev/null 2>&1; then
  echo "==> go-winres (icon resource)"
  go-winres make --in build/windows/winres.json --out cmd/lumen/rsrc --arch amd64
  WINRES_SYSO="cmd/lumen/rsrc_windows_amd64.syso"
else
  echo "==> go-winres not found, skip icon resource (install: go install github.com/tc-hib/go-winres@latest)"
fi
# 注意：web build 产物在 internal/webdist/dist，先 build web 再 build 二进制才会嵌入
#（服务端与客户端共用这一份：lumen ui 的完整界面也在里面）
GOOS=windows GOARCH=amd64 go build -tags wails -ldflags "${LDFLAGS}" -o "${STAGE_LOCAL}/lumen.exe" ./cmd/lumen
[ -z "$WINRES_SYSO" ] || rm -f "$WINRES_SYSO"
WINRES_SYSO=""
GOOS=windows GOARCH=amd64 go build -ldflags "${LDFLAGS}" -o "${STAGE_LOCAL}/lumen-server.exe" ./cmd/lumen-server
GOOS=linux  GOARCH=amd64 go build -ldflags "${LDFLAGS}" -o "${STAGE_SERVER}/lumen-server-linux" ./cmd/lumen-server
cp DEPLOY.md "${STAGE_LOCAL}/"
# 默认服务器地址是外部配置文件（不再编进二进制）：本地包的客户端默认连本机；
# 服务器包带团队地址。两者都可被设备配置目录的同名文件覆盖。
cp build/defaults-local.json "${STAGE_LOCAL}/defaults.json"
# 服务器包里的客户端就是本地包里那一个（同一次构建，拷一份）。
cp "${STAGE_LOCAL}/lumen.exe" DEPLOY.md Dockerfile "${STAGE_SERVER}/"
cp build/defaults-server.json "${STAGE_SERVER}/defaults.json"
# 二进制已嵌好前端，占位页还回工作树。
[ "$PLACEHOLDER_CLEAN" = 1 ] && git checkout -- "$PLACEHOLDER"
PLACEHOLDER_CLEAN=0

echo "==> zips + checksums"
(cd "${STAGE_LOCAL}" \
  && zip_out "../lumen-${VERSION}-win64-local.zip" lumen.exe lumen-server.exe defaults.json DEPLOY.md)
(cd "${STAGE_SERVER}" \
  && zip_out "../lumen-${VERSION}-win64.zip" lumen.exe defaults.json DEPLOY.md \
  && zip_out "../lumen-server-${VERSION}-linux64.zip" lumen-server-linux Dockerfile DEPLOY.md)
(cd dist-local && sha256sum "lumen-${VERSION}-win64-local.zip" > "lumen-${VERSION}.sha256")
(cd dist && sha256sum "lumen-${VERSION}-win64.zip" "lumen-server-${VERSION}-linux64.zip" > "lumen-${VERSION}.sha256")

# zip 是交付物，先产出；散件目录只是解包即用的便利，更新不了不算失败。
LOOSE_STALE=0
publish_dir "${STAGE_LOCAL}" "${DIST_LOCAL}" \
  && rm -rf "${STAGE_LOCAL}" \
  || { LOOSE_STALE=1; echo "WARN ${DIST_LOCAL} 被占用（有终端的工作目录或正在运行的 lumen.exe 在里面），散件目录保持旧版本；新版本在 zip 里（解压到新目录运行，或关掉占用后重跑）。" >&2; }
publish_dir "${STAGE_SERVER}" "${DIST_SERVER}" \
  && rm -rf "${STAGE_SERVER}" \
  || { LOOSE_STALE=1; echo "WARN ${DIST_SERVER} 被占用，散件目录保持旧版本；新版本在 zip 里。" >&2; }

if [ "$VERIFY" = 1 ]; then
  # 别写 ${SKIP_LINUX:+--skip-linux}：那个只看变量「非空」，默认值 0 也会把跳过参数
  # 带上——Linux 那一段就被静默跳过了（踩过）。
  LINUX_ARGS=()
  [ "$SKIP_LINUX" = 1 ] && LINUX_ARGS+=(--skip-linux)
  bash scripts/release-verify.sh dist-local dist "${LINUX_ARGS[@]}"
fi

echo "==> done: ${VERSION}"
ls -lh dist-local/lumen-"${VERSION}"* "dist/lumen-${VERSION}"* "dist/lumen-server-${VERSION}-linux64.zip"
