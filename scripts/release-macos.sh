#!/usr/bin/env bash
# 构建 lumen macOS Universal（arm64 + amd64）发行包。
# 用法：bash scripts/release-macos.sh [--no-verify] [--with-local]
#
# 产物目录：
#   dist/        团队版客户端包：lumen-<版本>-darwin-universal.zip + lumen-<版本>-darwin.sha256
#                zip 内含 Lumen.app（含 Resources/defaults.json）、外置 defaults.json、DEPLOY.md
#   dist-local/  仅在传入 --with-local 时产出：本机自测包（含 defaults-local.json 与 Universal lumen-server-darwin）
#
# 依赖（macOS）：Xcode Command Line Tools（clang / lipo / codesign / sips / iconutil）、Go、bun、zip、shasum。
set -euo pipefail
cd "$(dirname "$0")/.."

if [ "$(uname -s)" != "Darwin" ]; then
  echo "scripts/release-macos.sh 必须在 macOS 上运行（Wails v3 需要 Cocoa/WebKit 与 CGO 工具链）" >&2
  exit 1
fi

VERIFY=1
WITH_LOCAL=0
for arg in "$@"; do
  case "$arg" in
    --no-verify) VERIFY=0 ;;
    --with-local) WITH_LOCAL=1 ;;
    *) echo "未知参数：$arg（可用：--no-verify / --with-local）" >&2; exit 2 ;;
  esac
done

for tool in git go bun lipo codesign sips iconutil zip shasum; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    echo "缺少必要工具：$tool" >&2
    exit 1
  fi
done

VERSION="$(git describe --tags --always --dirty)"
COMMIT="$(git rev-parse --short HEAD)"
case "$VERSION" in ""|*[!A-Za-z0-9._-]*) echo "异常的版本号：[$VERSION]" >&2; exit 2 ;; esac

# CFBundleShortVersionString 提取纯数字语义版本（如 v0.3.0-5-gabc -> 0.3.0），无法解析时回退 0.0.0。
SHORT_VERSION="$(printf '%s' "$VERSION" | sed -E 's/^v//; s/^([0-9]+(\.[0-9]+){1,2}).*/\1/')"
case "$SHORT_VERSION" in
  [0-9]*.[0-9]*) ;;
  *) SHORT_VERSION="0.0.0" ;;
esac

LDFLAGS="-s -w -X lumen/internal/version.Version=${VERSION} -X lumen/internal/version.Commit=${COMMIT}"
export MACOSX_DEPLOYMENT_TARGET="12.0"
export CGO_CFLAGS="-mmacosx-version-min=12.0"
export CGO_LDFLAGS="-mmacosx-version-min=12.0"
export NPM_CONFIG_REGISTRY="${NPM_CONFIG_REGISTRY:-https://registry.npmmirror.com}"

STAGE_ROOT="$(mktemp -d "${TMPDIR:-/tmp}/lumen-macos-release.XXXXXX")"
STAGE_SERVER="dist/.stage-macos-server-$$"
STAGE_LOCAL="dist-local/.stage-macos-local-$$"

PLACEHOLDER=internal/webdist/dist/index.html
PLACEHOLDER_CLEAN=0
git diff --quiet -- "$PLACEHOLDER" && PLACEHOLDER_CLEAN=1

cleanup() {
  rm -rf "$STAGE_ROOT" "$STAGE_SERVER" "$STAGE_LOCAL"
  [ "$PLACEHOLDER_CLEAN" = 1 ] && git checkout -- "$PLACEHOLDER"
  :
}
trap cleanup EXIT

echo "==> release macOS ${VERSION} (${COMMIT}, short=${SHORT_VERSION})"

if [ "$VERIFY" = 1 ]; then
  echo "==> tests & vet"
  go vet ./...
  go vet -tags wails ./cmd/lumen
  test -z "$(gofmt -l .)" || { echo "gofmt dirty:"; gofmt -l .; exit 1; }
  go test ./... -count=1
fi

echo "==> web build"
(cd web && bun install && bun run build && bun run test)

echo "==> build universal client binary (arm64 + amd64, -tags wails)"
CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 go build -tags wails -ldflags "${LDFLAGS}" -o "${STAGE_ROOT}/lumen-arm64" ./cmd/lumen
CGO_ENABLED=1 GOOS=darwin GOARCH=amd64 go build -tags wails -ldflags "${LDFLAGS}" -o "${STAGE_ROOT}/lumen-amd64" ./cmd/lumen
lipo -create "${STAGE_ROOT}/lumen-arm64" "${STAGE_ROOT}/lumen-amd64" -output "${STAGE_ROOT}/lumen-universal"
chmod 0755 "${STAGE_ROOT}/lumen-universal"

LIPO_INFO="$(lipo -info "${STAGE_ROOT}/lumen-universal")"
echo "    ${LIPO_INFO}"
case "$LIPO_INFO" in
  *arm64*x86_64*|*x86_64*arm64*) ;;
  *) echo "Universal 二进制架构校验失败：${LIPO_INFO}" >&2; exit 1 ;;
esac

if [ "$WITH_LOCAL" = 1 ]; then
  echo "==> build universal local server binary"
  CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -ldflags "${LDFLAGS}" -o "${STAGE_ROOT}/lumen-server-arm64" ./cmd/lumen-server
  CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 go build -ldflags "${LDFLAGS}" -o "${STAGE_ROOT}/lumen-server-amd64" ./cmd/lumen-server
  lipo -create "${STAGE_ROOT}/lumen-server-arm64" "${STAGE_ROOT}/lumen-server-amd64" -output "${STAGE_ROOT}/lumen-server-darwin"
  chmod 0755 "${STAGE_ROOT}/lumen-server-darwin"
fi

# 二进制已嵌好前端，尽早将占位页还回工作树。
[ "$PLACEHOLDER_CLEAN" = 1 ] && git checkout -- "$PLACEHOLDER"
PLACEHOLDER_CLEAN=0

echo "==> generate icon.icns"
ICONSET_DIR="${STAGE_ROOT}/lumen.iconset"
mkdir -p "${ICONSET_DIR}"
ICON_SRC="web/public/icon-512.png"
if [ ! -f "$ICON_SRC" ]; then
  echo "缺少应用图标源：${ICON_SRC}" >&2
  exit 1
fi
sips -z 16 16     "$ICON_SRC" --out "${ICONSET_DIR}/icon_16x16.png"      >/dev/null
sips -z 32 32     "$ICON_SRC" --out "${ICONSET_DIR}/icon_16x16@2x.png"   >/dev/null
sips -z 32 32     "$ICON_SRC" --out "${ICONSET_DIR}/icon_32x32.png"      >/dev/null
sips -z 64 64     "$ICON_SRC" --out "${ICONSET_DIR}/icon_32x32@2x.png"   >/dev/null
sips -z 128 128   "$ICON_SRC" --out "${ICONSET_DIR}/icon_128x128.png"    >/dev/null
sips -z 256 256   "$ICON_SRC" --out "${ICONSET_DIR}/icon_128x128@2x.png" >/dev/null
sips -z 256 256   "$ICON_SRC" --out "${ICONSET_DIR}/icon_256x256.png"    >/dev/null
sips -z 512 512   "$ICON_SRC" --out "${ICONSET_DIR}/icon_256x256@2x.png" >/dev/null
sips -z 512 512   "$ICON_SRC" --out "${ICONSET_DIR}/icon_512x512.png"    >/dev/null
sips -z 1024 1024 "$ICON_SRC" --out "${ICONSET_DIR}/icon_512x512@2x.png" >/dev/null
iconutil -c icns "${ICONSET_DIR}" -o "${STAGE_ROOT}/icon.icns"

# assemble_app <target_dir> <defaults_json_src>
assemble_app() {
  local out_dir="$1"
  local defaults_src="$2"
  local app_dir="${out_dir}/Lumen.app"

  mkdir -p "${app_dir}/Contents/MacOS" "${app_dir}/Contents/Resources"
  cp "${STAGE_ROOT}/lumen-universal" "${app_dir}/Contents/MacOS/lumen"
  chmod 0755 "${app_dir}/Contents/MacOS/lumen"
  cp "${STAGE_ROOT}/icon.icns" "${app_dir}/Contents/Resources/icon.icns"
  cp "${defaults_src}" "${app_dir}/Contents/Resources/defaults.json"

  sed \
    -e "s|{{SHORT_VERSION}}|${SHORT_VERSION}|g" \
    -e "s|{{BUILD_VERSION}}|${VERSION}|g" \
    build/darwin/Info.plist.tmpl > "${app_dir}/Contents/Info.plist"

  codesign --force --deep --sign - "${app_dir}"
  codesign --verify --deep --strict "${app_dir}"
}

echo "==> assemble & sign Lumen.app (server bundle)"
mkdir -p dist "${STAGE_SERVER}"
assemble_app "${STAGE_SERVER}" build/defaults-server.json
cp build/defaults-server.json "${STAGE_SERVER}/defaults.json"
cp DEPLOY.md "${STAGE_SERVER}/DEPLOY.md"

SERVER_ZIP="lumen-${VERSION}-darwin-universal.zip"
rm -f "dist/${SERVER_ZIP}"
(cd "${STAGE_SERVER}" && zip -q -r -y "../${SERVER_ZIP}" Lumen.app defaults.json DEPLOY.md)
(cd dist && shasum -a 256 "${SERVER_ZIP}" > "lumen-${VERSION}-darwin.sha256")

if [ "$WITH_LOCAL" = 1 ]; then
  echo "==> assemble & sign Lumen.app (local bundle)"
  mkdir -p dist-local "${STAGE_LOCAL}"
  assemble_app "${STAGE_LOCAL}" build/defaults-local.json
  cp "${STAGE_ROOT}/lumen-server-darwin" "${STAGE_LOCAL}/lumen-server-darwin"
  cp build/defaults-local.json "${STAGE_LOCAL}/defaults.json"
  cp DEPLOY.md "${STAGE_LOCAL}/DEPLOY.md"

  LOCAL_ZIP="lumen-${VERSION}-darwin-universal-local.zip"
  rm -f "dist-local/${LOCAL_ZIP}"
  (cd "${STAGE_LOCAL}" && zip -q -r -y "../${LOCAL_ZIP}" Lumen.app lumen-server-darwin defaults.json DEPLOY.md)
  (cd dist-local && shasum -a 256 "${LOCAL_ZIP}" > "lumen-${VERSION}-darwin.sha256")
fi

echo "==> done: ${VERSION}"
ls -lh "dist/${SERVER_ZIP}" "dist/lumen-${VERSION}-darwin.sha256"
if [ "$WITH_LOCAL" = 1 ]; then
  ls -lh "dist-local/lumen-${VERSION}-darwin-universal-local.zip" "dist-local/lumen-${VERSION}-darwin.sha256"
fi
