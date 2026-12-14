#!/usr/bin/env bash
# 发行包验收：解包 → 核对 sha256 → 用**包里的二进制**（不重新编译）把全部冒烟脚本
# 过一遍 → Linux 服务端在 WSL 里真跑起来，Windows 客户端 ↔ Linux 服务端走全流程。
# scripts/release.sh 打完包会自动调用；也可以单独对一个已有的包重跑。
#
# 用法：bash scripts/release-verify.sh [本地包目录] [服务器包目录] [--skip-linux]
#   本地包目录   默认 dist-local：lumen-<版本>-win64-local.zip + 同名散件目录 + sha256
#   服务器包目录 默认 dist：lumen-<版本>-win64.zip、lumen-server-<版本>-linux64.zip
#                + 散件目录 + sha256；写 none = 只验本地包
#   --skip-linux 跳过 WSL 那一段（没有 WSL 的机器用）；汇总里标「未执行」
# 版本取本地包目录里最新的一个 zip，服务器包按同一版本找。
# 解包件、各冒烟的工作目录与日志都在 LUMEN_VERIFY_ROOT（默认 $TEMP/lumen-release-verify，
# 每次重跑清空重建）。冒烟脚本经 LUMEN_PREBUILT 拿到包里的二进制、经 LUMEN_SERVER_URL
# 指向 WSL 里的服务端（见 scripts/lib/smoke-bin.sh）。
# Linux 那一段只在 WSL 发行版的 /tmp/lumen-release-verify-<pid> 里放东西，收尾删净；
# 发行版进来时是停着的，出去时也停掉。
# 末行输出 ok = 全部通过；任何一项失败即停，并打出该项日志的末尾。
set -euo pipefail
cd "$(dirname "$0")/.."

LOCAL_DIR=dist-local SERVER_DIR=dist SKIP_LINUX=0
usage() { echo "用法：bash scripts/release-verify.sh [本地包目录] [服务器包目录|none] [--skip-linux]" >&2; }
nargs=0
for arg in "$@"; do
  case "$arg" in
    --skip-linux) SKIP_LINUX=1 ;;
    -*) usage; exit 2 ;;
    *)
      nargs=$((nargs + 1))
      case "$nargs" in
        1) LOCAL_DIR="$arg" ;;
        2) SERVER_DIR="$arg" ;;
        *) usage; exit 2 ;;
      esac
      ;;
  esac
done
LOCAL_DIR="${LOCAL_DIR%/}"

export PATH="$PATH:/c/Program Files/Go/bin:$USERPROFILE/.bun/bin"
ROOT="${LUMEN_VERIFY_ROOT:-${TEMP:-/tmp}/lumen-release-verify}"
# ROOT 与它下面各冒烟的工作目录都会被 rm -rf：不收根目录，名字也要对得上。
case "$ROOT" in /|[A-Za-z]:|[A-Za-z]:/|[A-Za-z]:\\) echo "验收工作目录不能是根目录：$ROOT" >&2; exit 2 ;; esac
case "$(basename "$ROOT")" in lumen-release-verify*) ;; *) echo "验收工作目录名要以 lumen-release-verify 开头：$ROOT" >&2; exit 2 ;; esac

fail() { echo "FAIL $*"; exit 1; }
expect() { case "$2" in *"$3"*) ;; *) fail "$1——期望包含 [$3]，得到：${2:0:300}";; esac; }
# unzip_to <zip> <目录>
unzip_to() {
  mkdir -p "$2"
  if command -v unzip >/dev/null 2>&1; then unzip -q "$1" -d "$2"
  elif [ -x /c/WINDOWS/System32/tar.exe ]; then /c/WINDOWS/System32/tar.exe -xf "$1" -C "$2"
  else powershell -NoProfile -Command "Expand-Archive -LiteralPath '$(cygpath -w "$1")' -DestinationPath '$(cygpath -w "$2")' -Force"; fi
}

# sweep_procs <目录>：收掉命令行里还引用着这个目录的进程。冒烟异常退出（或被 timeout
# 掐掉）时留下的壳、浏览器、WebView2 会占着工作目录，下一轮就清不掉。按目录路径
# 精确匹配（斜杠无关——命令行里是反斜杠），跳过自己的祖先链（调用方的命令行里也
# 可能带着这个路径）。成员自己的 lumen 与浏览器命令行里没有验收目录，碰不到。
sweep_procs() {
  local win
  win="$(cygpath -w "$1" 2>/dev/null || echo "$1")"
  SWEEP_WIN="$win" powershell -NoProfile -Command '
    $skip = @(); $p = Get-CimInstance Win32_Process -Filter "ProcessId=$PID"
    while ($p -and -not ($skip -contains [int]$p.ProcessId)) {
      $skip += [int]$p.ProcessId
      $id = $p.ParentProcessId
      $p = Get-CimInstance Win32_Process -Filter "ProcessId=$id" -ErrorAction SilentlyContinue
    }
    $needle = $env:SWEEP_WIN
    Get-CimInstance Win32_Process | Where-Object {
      $_.CommandLine -and $_.CommandLine.Replace("/", "\").Contains($needle) -and $skip -notcontains [int]$_.ProcessId
    } | ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }' >/dev/null 2>&1 || true
}

# ---- WSL 里的 Linux 服务端（变量与收尾先定义：EXIT 钩子随时可能用到）----
WSL_DISTRO="${LUMEN_WSL_DISTRO:-}" WSL_STAGE="" WSL_PID="" WSL_IP="" WSL_TERMINATE=0
# wsl_bash [参数…]：在发行版里跑一段 bash（脚本从标准输入来）。参数关掉 msys 的路径
# 改写——/tmp/... 会被 Git Bash 改成 Git 安装目录下的路径。
wsl_bash() { MSYS2_ARG_CONV_EXCL='*' wsl.exe -d "$WSL_DISTRO" --exec bash -s "$@"; }
linux_cleanup() {
  if [ -n "$WSL_DISTRO" ] && [ -n "$WSL_STAGE" ]; then
    [ -z "$WSL_PID" ] || kill "$WSL_PID" 2>/dev/null || true
    WSL_PID=""
    wsl_bash "$WSL_STAGE" <<'EOF' || true
case "$1" in /tmp/lumen-release-verify-*) rm -rf "$1";; esac
EOF
    WSL_STAGE=""
  fi
  if [ "$WSL_TERMINATE" = 1 ]; then
    MSYS2_ARG_CONV_EXCL='*' wsl.exe --terminate "$WSL_DISTRO" >/dev/null 2>&1 || true
    WSL_TERMINATE=0
  fi
  :
}
cleanup() {
  [ -z "${PROBE_PID:-}" ] || kill "$PROBE_PID" 2>/dev/null || true
  linux_cleanup
}
trap cleanup EXIT

# ---- 1) 找包、核对 sha256、解包 ----
LOCAL_ZIP="$(ls -t "$LOCAL_DIR"/lumen-*-win64-local.zip 2>/dev/null | head -n 1 || true)"
[ -n "$LOCAL_ZIP" ] || fail "$LOCAL_DIR 里没有 lumen-<版本>-win64-local.zip"
VERSION="$(printf '%s' "$LOCAL_ZIP" | sed -e 's#.*/##' -e 's/^lumen-//' -e 's/-win64-local\.zip$//')"
echo "==> 验收发行包 ${VERSION}（本地包 $LOCAL_DIR，服务器包 $SERVER_DIR）"

echo "==> sha256"
(cd "$LOCAL_DIR" && sha256sum -c "lumen-${VERSION}.sha256")
[ "$SERVER_DIR" = none ] || (cd "$SERVER_DIR" && sha256sum -c "lumen-${VERSION}.sha256")

# 上一轮留下的进程先收掉（它们占着目录），再清；进程退出到句柄释放有一小段窗口，
# rm 轮询几秒。
sweep_procs "$ROOT"
for _ in $(seq 1 10); do rm -rf "$ROOT" 2>/dev/null || true; [ ! -e "$ROOT" ] && break; sleep 1; done
[ ! -e "$ROOT" ] || fail "上一轮的验收目录清不掉：$ROOT（先手动删掉）"
mkdir -p "$ROOT/local" "$ROOT/server" "$ROOT/linux" "$ROOT/logs" "$ROOT/work"
unzip_to "$LOCAL_ZIP" "$ROOT/local"
[ "$SERVER_DIR" = none ] || {
  unzip_to "$SERVER_DIR/lumen-${VERSION}-win64.zip" "$ROOT/server"
  unzip_to "$SERVER_DIR/lumen-server-${VERSION}-linux64.zip" "$ROOT/linux"
}

# 散件目录是「解包即用」的便利，可能因被占用（终端的工作目录 / 正在运行的 exe）
# 而没更新；zip 才是交付物。不一致时醒目提示但不阻塞——sha256 与解包后的二进制
# 检查照做不误。
LOOSE_STALE=0
loose_check() { # loose_check <zip解包目录> <散件目录> <相对路径…>
  local a="$1" b="$2" f; shift 2
  for f in "$@"; do
    if [ ! -f "$a/$f" ] || [ ! -f "$b/$f" ] \
      || [ "$(sha256sum < "$a/$f")" != "$(sha256sum < "$b/$f")" ]; then
      LOOSE_STALE=1
      return 0
    fi
  done
}
loose_check "$ROOT/local" "$LOCAL_DIR/lumen-${VERSION}" lumen.exe lumen-server.exe defaults.json DEPLOY.md
[ "$SERVER_DIR" = none ] || {
  loose_check "$ROOT/server" "$SERVER_DIR/lumen-${VERSION}" lumen.exe defaults.json DEPLOY.md
  loose_check "$ROOT/linux" "$SERVER_DIR/lumen-${VERSION}" lumen-server-linux Dockerfile DEPLOY.md
  # 两个包里的客户端是同一次构建。
  cmp -s "$ROOT/local/lumen.exe" "$ROOT/server/lumen.exe" || fail "本地包与服务器包里的 lumen.exe 不是同一个文件"
}
if [ "$LOOSE_STALE" = 1 ]; then
  echo "WARN 散件目录与 zip 不一致（被占用、本轮未更新），以 zip 为准"
else
  echo "PASS sha256 全部吻合；散件目录与 zip 内容一致"
fi
# 默认服务器地址是外部配置文件：本地包指向本机、服务器包指向团队地址。
expect "本地包 defaults.json 指向本机" "$(cat "$ROOT/local/defaults.json")" "127.0.0.1:3000"
[ "$SERVER_DIR" = none ] || expect "服务器包 defaults.json 指向团队服务器" "$(cat "$ROOT/server/defaults.json")" "lumen.darkchaser.com"

# ---- 2) 包里到底是什么：构建信息、版本号、内嵌的前端 ----
# check_build <二进制> <GOOS> [还要出现的构建设置…]
check_build() {
  local bin="$1" os="$2" info setting; shift 2
  info="$(go version -m "$bin")"
  expect "$(basename "$bin") 的目标平台" "$info" "GOOS=${os}"
  expect "$(basename "$bin") 的目标平台" "$info" "GOARCH=amd64"
  expect "$(basename "$bin") 注入的版本号" "$info" "-X lumen/internal/version.Version=${VERSION}"
  for setting in "$@"; do expect "$(basename "$bin") 的构建设置" "$info" "$setting"; done
}
check_build "$ROOT/local/lumen.exe" windows "-tags=wails"   # 发行包里的客户端是桌面窗口构建
check_build "$ROOT/local/lumen-server.exe" windows
[ "$SERVER_DIR" = none ] || {
  check_build "$ROOT/linux/lumen-server-linux" linux
  # ELF、64 位、小端、x86-64（od 从第 16 字节起再读 4 字节：类型 + 机器码）。
  [ "$(od -An -tx1 -N16 "$ROOT/linux/lumen-server-linux" | tr -d ' \n')" = "7f454c46020101000000000000000000" ] \
    || fail "lumen-server-linux 不是 64 位小端 ELF"
  expect "lumen-server-linux 的机器码" "$(od -An -tx1 -j18 -N2 "$ROOT/linux/lumen-server-linux" | tr -d ' \n')" "3e00"
}

# `--version` 在子命令分发之前就返回（不碰家目录）；照规矩仍然隔离着跑。
mkdir -p "$ROOT/work/probe" "$ROOT/work/probe-cfg"
VERSION_OUT="$(USERPROFILE="$ROOT/work/probe" HOME="$ROOT/work/probe" LUMEN_CONFIG_DIR="$ROOT/work/probe-cfg" \
  "$ROOT/local/lumen.exe" --version)"
case "$VERSION_OUT" in
  "lumen ${VERSION} ("*")") echo "PASS 包里的客户端版本：$VERSION_OUT" ;;
  *) fail "lumen.exe --version 得到：$VERSION_OUT（期望 lumen ${VERSION} (<commit>)）" ;;
esac

# 包里的 Windows 服务端单独起一下：启动横幅的版本、首页是真前端而不是占位页
# （只 go build 不 build web 的二进制嵌的是占位页，发行包不许是那样）。
PROBE_PORT="${LUMEN_PROBE_PORT:-3993}"
PROBE_PID=""
mkdir -p "$ROOT/work/probe-server/data"
LUMEN_SECRET=verify LUMEN_DATA="$ROOT/work/probe-server/data" "$ROOT/local/lumen-server.exe" \
  -addr "127.0.0.1:$PROBE_PORT" > "$ROOT/work/probe-server/server.log" 2>&1 &
PROBE_PID=$!
for _ in $(seq 1 50); do curl -s -o /dev/null --max-time 2 "http://127.0.0.1:$PROBE_PORT/api/me" && break; sleep 0.2; done
expect "Windows 服务端启动横幅" "$(cat "$ROOT/work/probe-server/server.log")" "lumen-server ${VERSION} ("
expect "Windows 服务端内嵌的是真前端" "$(curl -s --max-time 5 "http://127.0.0.1:$PROBE_PORT/")" 'id="root"'
kill "$PROBE_PID" 2>/dev/null || true; wait "$PROBE_PID" 2>/dev/null || true; PROBE_PID=""
echo "PASS 包里的 Windows 服务端：版本横幅 + 真前端"

# ---- 3) 本地包：全部冒烟用包里的二进制过一遍 ----
# smoke <名字> <脚本> [KEY=VALUE…]：环境里带 LUMEN_PREBUILT=<包里的二进制>（后面的
# 赋值覆盖它）。退出码 0 且末行是 ok（share-s1 是「ok   说明…」）才算过。
RESULTS=()
smoke() {
  local name="$1" script="$2"; shift 2
  local log="$ROOT/logs/$name.log" t0=$SECONDS rc=0
  echo "==> $name"
  # env 写绝对路径：本机 ~/.local/bin 里 uv 装的 env 是个 PATH 垫片，不是 coreutils 的
  # env——吞掉参数、静默退出 0，裸写 `env KEY=V cmd` 等于什么都没跑。
  timeout "${SMOKE_TIMEOUT:-1500}" /usr/bin/env "LUMEN_PREBUILT=$ROOT/local" "$@" \
    bash "scripts/$script" "$PWD" "$ROOT/work/$name" > "$log" 2>&1 || rc=$?
  # 冒烟自己的收尾漏下的进程不许活过这一项（占着工作目录，也会干扰后面的项）。
  sweep_procs "$ROOT/work/$name"
  local last passed=1; last="$(tail -n 1 "$log")"
  case "$last" in ok|ok[[:space:]]*) ;; *) passed=0 ;; esac
  if [ "$rc" = 0 ] && [ "$passed" = 1 ]; then
    echo "PASS $name（$((SECONDS - t0))s）"
    RESULTS+=("PASS  $name")
    return 0
  fi
  echo "FAIL $name——退出码 $rc，末行 [$last]（完整日志：$log），日志末尾："
  tail -n 30 "$log"
  exit 1
}

smoke collab-c1 collab-c1-smoke.sh
smoke mcp mcp-smoke.sh
smoke sync sync-smoke.sh
smoke hook-capture hook-capture-smoke.sh
smoke share-s1 share-s1-smoke.sh
smoke full-pipeline full-pipeline-smoke.sh
smoke ui-console ui-console-smoke.sh
smoke ui-console-window ui-console-smoke.sh UI_WINDOW=1
smoke ui-console-browser ui-console-smoke.sh UI_BROWSER=1
smoke gui-full ui-gui-full-smoke.sh

# ---- 4) 服务器包：Linux 服务端在 WSL 里真跑，× 服务器包里的 Windows 客户端 ----
if [ "$SERVER_DIR" = none ]; then
  RESULTS+=("SKIP  Linux 服务端（未给服务器包）")
elif [ "$SKIP_LINUX" = 1 ]; then
  RESULTS+=("SKIP  Linux 服务端未实跑（--skip-linux）")
else
  if [ -z "$WSL_DISTRO" ]; then
    # 列表输出是 UTF-16：去掉 NUL（顺手去掉可能有的 BOM 字节）再读。docker-desktop
    # 之类不是通用发行版，跳过。
    WSL_DISTRO="$(MSYS2_ARG_CONV_EXCL='*' wsl.exe -l -q 2>/dev/null | tr -d '\0\r\377\376\357\273\277' \
      | grep -v -i '^docker-desktop' | head -n 1 || true)"
  fi
  [ -n "$WSL_DISTRO" ] \
    || fail "本机没有 WSL 发行版，Linux 服务端没法实跑——确认只要打包就加 --skip-linux"
  # 进来时在跑就别动它（里面可能有别人的进程）；是停着的，出去时停回去。
  WSL_STATE="$(MSYS2_ARG_CONV_EXCL='*' wsl.exe -l -v 2>/dev/null | tr -d '\0' \
    | grep -F " $WSL_DISTRO " | awk '{print $(NF - 1)}' || true)"
  [ "$WSL_STATE" = "Running" ] || WSL_TERMINATE=1
  echo "==> WSL 发行版：$WSL_DISTRO（$WSL_STATE）"

  # Linux 那边的暂存目录只放本次的二进制与一个启动脚本（文件系统用发行版自己的，
  # 不放 /mnt/c：那边的权限位与 SQLite 的锁都不可靠）。
  WSL_STAGE="/tmp/lumen-release-verify-$$"
  wsl_bash "$WSL_STAGE" "$(cygpath -m "$ROOT/linux/lumen-server-linux")" <<'EOF'
set -eu
dir="$1"
case "$dir" in /tmp/lumen-release-verify-*) ;; *) echo "异常的暂存目录：$dir" >&2; exit 2 ;; esac
rm -rf "$dir"
mkdir -p "$dir"
cp "$(wslpath -u "$2")" "$dir/lumen-server"
chmod +x "$dir/lumen-server"
cat > "$dir/run.sh" <<'SH'
#!/bin/bash
# run.sh <流程名> <端口> [预置管理员 user:pass]：每条流程一个全新的数据目录（冒烟
# 脚本预置的管理员只有在空库上才是 admin），有预置参数就先建用户，再前台起服务端。
# Windows 那边握着 wsl.exe 的进程、日志也落在那边；对 $$ 发 TERM 即优雅停机。
set -eu
cd "$(dirname "$0")"
data="$PWD/data-$1"
if [ -n "${3:-}" ]; then
  LUMEN_DATA="$data" ./lumen-server -seed-admin "$3"
fi
echo $$ > "server-$1.pid"
exec env LUMEN_SECRET=verify LUMEN_DATA="$data" ./lumen-server -addr "0.0.0.0:$2"
SH
chmod +x "$dir/run.sh"
echo staged
EOF
  # Windows 侧连 WSL 里的服务端：先试 127.0.0.1（localhost 转发），不行再用发行版的 IP。
  WSL_IP="$(wsl_bash <<<'hostname -I | cut -d" " -f1' | tr -d '\r' || true)"

  # linux_start <流程名> <端口> [预置管理员]
  linux_start() {
    local name="$1" port="$2" seed="${3:-}" log="$ROOT/logs/linux-server-$1.log" tries base
    curl -s -o /dev/null --max-time 1 "http://127.0.0.1:$port/" && fail "端口 $port 已被占用"
    rm -f "$log"
    MSYS2_ARG_CONV_EXCL='*' wsl.exe -d "$WSL_DISTRO" --exec "$WSL_STAGE/run.sh" "$name" "$port" $seed \
      > "$log" 2>&1 &
    WSL_PID=$!
    LINUX_BASE=""
    for tries in $(seq 1 150); do
      for base in "http://127.0.0.1:$port" "http://$WSL_IP:$port"; do
        if curl -s -o /dev/null --max-time 2 "$base/api/me"; then LINUX_BASE="$base"; break 2; fi
      done
      kill -0 "$WSL_PID" 2>/dev/null || break # 服务端进程已经退出：起不来，日志里有原因
      sleep 0.3
    done
    [ -n "$LINUX_BASE" ] || { echo "FAIL Linux 服务端（$name）没起来："; cat "$log"; exit 1; }
    expect "Linux 服务端预置的管理员是 admin" "$(cat "$log")" "role=admin"
    expect "Linux 服务端启动横幅" "$(cat "$log")" "lumen-server ${VERSION} ("
    expect "Linux 服务端内嵌的是真前端" "$(curl -s --max-time 5 "$LINUX_BASE/")" 'id="root"'
    echo "PASS Linux 服务端起来了（$name：$LINUX_BASE）"
  }
  # linux_stop <流程名>：先在 Linux 侧优雅停机（SIGTERM → 10 秒内排空），兜底再杀 wsl.exe。
  linux_stop() {
    local name="$1" _
    [ -n "$WSL_PID" ] || return 0
    wsl_bash "$WSL_STAGE" "$name" <<'EOF' || true
[ -f "$1/server-$2.pid" ] && kill "$(cat "$1/server-$2.pid")" 2>/dev/null
EOF
    for _ in $(seq 1 60); do kill -0 "$WSL_PID" 2>/dev/null || break; sleep 0.25; done
    kill "$WSL_PID" 2>/dev/null || true
    WSL_PID=""
  }

  # linux_flow <流程名> <端口> <预置管理员> <冒烟脚本>：全新的服务端实例 + 服务器包里
  # 的客户端；脚本经 LUMEN_SERVER_URL 用这个实例（不再自己起服务端）。
  linux_flow() {
    local name="$1" port="$2" seed="$3" script="$4"
    echo "==> Linux 服务端 × 服务器包的 Windows 客户端：$name"
    linux_start "$name" "$port" "$seed"
    smoke "$name" "$script" "LUMEN_PREBUILT=$ROOT/server" "LUMEN_SERVER_URL=$LINUX_BASE"
    linux_stop "$name"
  }

  # 两条端到端的流程：真实 lumen 登录 + 后台采集 + 协作 + 分享 + 桌面壳注销链；
  # 以及桌面 GUI 全业务走查。端口各用各的，不与本地包那一段的默认端口重叠。
  linux_flow linux-full-pipeline "${LINUX_PORT:-3995}" admin:AdminPass1 full-pipeline-smoke.sh
  linux_flow linux-gui-full "$(( ${LINUX_PORT:-3995} - 1 ))" Admin:AdminPass1 ui-gui-full-smoke.sh
  RESULTS+=("PASS  Linux 服务端（WSL：$WSL_DISTRO）× 服务器包的 Windows 客户端")
fi

echo "==> 汇总（${VERSION}）"
printf '%s\n' "${RESULTS[@]}"
echo ok
