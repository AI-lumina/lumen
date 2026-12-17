#!/usr/bin/env bash
# 桌面壳 `lumen ui` 的全流程冒烟（设计 2026-12-05-lumen-desktop-shell-design.md §8）：
# 隔离环境里起真实的 lumen-server + 真实的 lumen 客户端（默认构建，不开浏览器）→
# 入口令牌换 Cookie → 壳内登录（= lumen login）→ 只凭 Cookie 走代理拉 /api/me、
# 会话列表 → 本机端点（状态 / 对账 / hooks）→ 注销（设备优先：吊销用户会话、清
# 用户令牌，设备身份与后台采集保留——退出不断采）→ 用户态接口再访问是 401。UI_WINDOW=1 时再起 wails 构建的真实桌面窗口，
# UI_BROWSER=1 时用无头 Edge/Chrome 打开默认构建（浏览器形态）的入口 URL——两者都
# 经 CDP 把界面走一遍（scripts/ui-window-e2e.ts）。
#
# 用法：bash ui-console-smoke.sh <lumen 仓库目录> <工作目录>
# 全部数据都在工作目录里：USERPROFILE / HOME / LUMEN_CONFIG_DIR / LOCALAPPDATA /
# APPDATA 显式隔离，不读真实家目录；单例锁探测换端口（本机可能有真实 watcher
# 占着 49731）。**登录这一步会往真实的系统凭据库写一条用户令牌**（Windows 凭据管理器：
# lumen:http://127.0.0.1:<PORT>）——壳内登录本来就是这条链，不真写就测不到；设备优先
# 模式还会落一条设备令牌（lumen-device:http://127.0.0.1:<PORT>，注销时保留）。两类条目
# 都带测试端口，碰不到成员自己的那一条；脚本开头先清一遍（上次失败的残留会让 watcher
# 捡到陈旧令牌、对新服务端 401），退出钩子再兜底删一次。
# 端口：PORT（服务器，默认 3989）、WATCH_PORT（真实 watcher 的单例锁端口，默认 49873）。
# 末行输出 ok = 通过。
set -euo pipefail
source "$(dirname "${BASH_SOURCE[0]}")/lib/smoke-bin.sh" # 发行包验收：LUMEN_PREBUILT

REPO="${1:?用法：bash ui-console-smoke.sh <lumen 仓库目录> <工作目录>}"
WORK="${2:?用法：bash ui-console-smoke.sh <lumen 仓库目录> <工作目录>}"
PORT="${PORT:-3989}"
WATCH_PORT="${WATCH_PORT:-49873}"
case "$WORK" in /|[A-Za-z]:|[A-Za-z]:/|[A-Za-z]:\\) echo "工作目录不能是根目录：$WORK"; exit 2;; esac
export PATH="$PATH:/c/Program Files/Go/bin:$USERPROFILE/.bun/bin"
# 真实的家目录位置（下面隔离之前先记下）：无头浏览器要用真的，见第 12 步。
REAL_UP="$USERPROFILE" REAL_HOME="$HOME"
# purge_dir 删掉 rm 删不掉的目录：Windows 在假家目录下建出的 shell 目录（浏览器触发的
# INetCache：带 Everyone 拒绝 ACE、Content.IE5 是 junction），rm -rf 只会报「Directory
# not empty」然后让下一轮的工作目录清不干净。交给 PowerShell 逐层删。
purge_dir() {
  [ -d "$1" ] || return 0
  # 顺序有讲究：先摘 Everyone 的拒绝 ACE，再删 junction（Content.IE5 → IE），最后整体删。
  PURGE_WIN="$(cygpath -w "$1" 2>/dev/null || echo "$1")" powershell -NoProfile -Command '
    $d = $env:PURGE_WIN
    if (Test-Path -LiteralPath $d) {
      cmd /c "icacls `"$d`" /remove:d Everyone /T /Q /C" | Out-Null
      Get-ChildItem -LiteralPath $d -Recurse -Force -Attributes ReparsePoint -ErrorAction SilentlyContinue | ForEach-Object { [void]$_.Delete() }
      Remove-Item -LiteralPath $d -Recurse -Force -ErrorAction SilentlyContinue
    }' >/dev/null 2>&1 || true
}
purge_dir "$WORK/home/AppData"
rm -rf "$WORK"
mkdir -p "$WORK/home/.claude" "$WORK/home/.codex" "$WORK/cfg" "$WORK/cfg-up" "$WORK/lad" "$WORK/rad" \
  "$WORK/data" "$WORK/dummy"
# curl 是原生程序，读不了 msys 的 /tmp 这类虚拟路径：文件路径给 Windows 写法。
NWORK="$(cygpath -m "$WORK" 2>/dev/null || echo "$WORK")"
cd "$REPO"
# 页面断言与窗口 e2e 都要带真实前端产物的客户端：git 里的 dist 只有占位页，嵌入
# 占位页的二进制走的是「前端未构建」的回退控制台（对 /login 这类前端路由就是
# 404）。所以先构建前端再编译客户端；构建产物不进 git，编完立刻还原占位页。
# LUMEN_PREBUILT（发行包验收）时前端已经嵌在包里的二进制内，不构建。
if [ -n "${LUMEN_PREBUILT:-}" ]; then
  BUILT_WEB=1
else
  BUILT_WEB=0
  if command -v bun >/dev/null 2>&1; then
    (cd web && bun run build >/dev/null 2>&1) && BUILT_WEB=1
  fi
fi
[ "$BUILT_WEB" = 1 ] || { echo "FAIL 前端没构建出来（需要 bun：cd web && bun run build）——壳里只会是回退控制台"; exit 1; }
build_bin "$WORK/lumen-server.exe" ./cmd/lumen-server
build_bin "$WORK/lumen.exe" ./cmd/lumen
if [ "${UI_WINDOW:-0}" = "1" ]; then
  build_bin "$WORK/lumen-wails.exe" ./cmd/lumen -tags wails
fi
if [ -z "${LUMEN_PREBUILT:-}" ]; then git checkout -- internal/webdist/dist/index.html; fi

cleanup() {
  [ -n "${UI_PID:-}" ] && kill "$UI_PID" 2>/dev/null || true
  kill_left_watchers
  [ -n "${PROFILE_TAG:-}" ] && kill_edge
  [ -n "${SERVER_PID:-}" ] && kill "$SERVER_PID" 2>/dev/null || true
  # 兜底：测试用的凭据条目（名字带测试端口）不许留下。
  cmdkey_ "/delete:lumen:http://127.0.0.1:$PORT" >/dev/null 2>&1 || true
  cmdkey_ "/delete:lumen-device:http://127.0.0.1:$PORT" >/dev/null 2>&1 || true
  # 假家目录下可能留下的受保护 shell 目录：不删掉，下一轮的工作目录就清不干净。
  purge_dir "$WORK/home/AppData"
}
trap cleanup EXIT

expect() { case "$2" in *"$3"*) ;; *) echo "FAIL $1——期望包含 [$3]，得到：${2:0:400}"; exit 1;; esac; }
reject() { case "$2" in *"$3"*) echo "FAIL $1——不应包含 [$3]，得到：${2:0:400}"; exit 1;; *) ;; esac; }
# Git Bash 会把 /list 这类参数当成路径改写（变成 C:/Program Files/Git/list），调
# cmdkey 必须关掉参数转换。
cmdkey_() { MSYS2_ARG_CONV_EXCL='*' cmdkey "$@"; }
# 凭据口径分两家：用户令牌 lumen:<host>、设备令牌 lumen-device:<host>（注销保留的是后者）。
user_cred_entries() { cmdkey_ /list 2>/dev/null | grep -a -c "lumen:http://127.0.0.1:$PORT" || true; }
device_cred_entries() { cmdkey_ /list 2>/dev/null | grep -a -c "lumen-device:http://127.0.0.1:$PORT" || true; }
# 开头先清自己条目的两类残留：上次失败的运行留下的设备令牌会让 watcher 捡起来直接用，
# 对新起的服务端 401（自动 enroll 只在令牌缺失时触发，无效不会重注册）。
cmdkey_ "/delete:lumen:http://127.0.0.1:$PORT" >/dev/null 2>&1 || true
cmdkey_ "/delete:lumen-device:http://127.0.0.1:$PORT" >/dev/null 2>&1 || true
# kill_edge 收掉无头浏览器的整棵进程树（按唯一的配置目录名匹配，只动本次起的）。
kill_edge() {
  [ -n "${PROFILE_TAG:-}" ] || return 0
  powershell -NoProfile -Command "Get-CimInstance Win32_Process | Where-Object { \$_.CommandLine -and \$_.CommandLine.Contains('$PROFILE_TAG') } | ForEach-Object { Stop-Process -Id \$_.ProcessId -Force -ErrorAction SilentlyContinue }" >/dev/null 2>&1 || true
}
# 设备优先模式下注销不再停采集：壳拉起过的 watcher 会活到脚本结束，收尾按命令行
# 精确收掉本工作目录的（exe 在 $NWORK 且带 watch 参数的 lumen.exe），不碰别的 watcher。
kill_left_watchers() {
  powershell -NoProfile -Command "Get-CimInstance Win32_Process | Where-Object { \$_.Name -eq 'lumen.exe' -and \$_.CommandLine -and \$_.CommandLine.Contains('$NWORK') -and \$_.CommandLine.Contains(' watch') } | ForEach-Object { Stop-Process -Id \$_.ProcessId -Force -ErrorAction SilentlyContinue }" >/dev/null 2>&1 || true
}

# ---- 1) 服务端：users 表空 → 预置的管理员就是 admin ----
LUMEN_SECRET=smoke LUMEN_DATA="$WORK/data" "$WORK/lumen-server.exe" -addr "127.0.0.1:$PORT" \
  -seed-admin smoke:smoke1234 > "$WORK/server.log" 2>&1
LUMEN_SECRET=smoke LUMEN_DATA="$WORK/data" "$WORK/lumen-server.exe" -addr "127.0.0.1:$PORT" \
  >> "$WORK/server.log" 2>&1 &
SERVER_PID=$!
BASE="http://127.0.0.1:$PORT"
# 发行包里 exe 旁都有一份 defaults.json（本地包指本机、服务器包指团队地址）：壳的
#「未登录也以设备态连服务器」整条链都建立在「已有配置地址」之上，模拟之。
printf '{"serverURL":"%s"}' "$BASE" > "$WORK/defaults.json"
for _ in $(seq 1 50); do curl -s -o /dev/null "$BASE/api/me" && break; sleep 0.2; done
TOKEN=$(curl -s -X POST "$BASE/api/auth/password/login" -H 'Content-Type: application/json' \
  -d '{"username":"smoke","password":"smoke1234"}' | sed 's/.*"token":"\([^"]*\)".*/\1/')
# 必须真的是一个 token：出错时接口返回 {"error":"..."}，不校验就会把它当 token 用。
[[ "$TOKEN" =~ ^[0-9a-f]{64}$ ]] || { echo "没拿到 token，得到：$TOKEN"; cat "$WORK/server.log"; exit 1; }

# ---- 2) 放一条会话进服务器（另一个配置目录 + LUMEN_TOKEN，不碰壳的登录态）----
mkdir -p "$WORK/in/.codex/sessions/2026/01/01"
cp internal/transcript/testdata/codex-crud.jsonl "$WORK/in/.codex/sessions/2026/01/01/rollout-smoke.jsonl"
printf '{"host":"%s"}' "$BASE" > "$WORK/cfg-up/server.json"
UP_OUT=$(USERPROFILE="$WORK/home" HOME="$WORK/home" LUMEN_CONFIG_DIR="$WORK/cfg-up" \
  LUMEN_TOKEN="$TOKEN" "$WORK/lumen.exe" upload "$NWORK/in/.codex/sessions/2026/01/01/rollout-smoke.jsonl")
T_ID=$(printf '%s' "$UP_OUT" | sed -n 's/.*id=\([0-9a-f]*\).*/\1/p')
[ -n "$T_ID" ] || { echo "FAIL 预置会话失败：$UP_OUT"; exit 1; }
echo "PASS 预置了一条会话（$T_ID）"

# ---- 3) 客户端：隔离环境起壳（随机端口 + 随机主机名，不开浏览器）----
# 导出必须在 go build 之后（USERPROFILE 变了 GOPATH 跟着变）。
export USERPROFILE="$WORK/home" HOME="$WORK/home" LUMEN_CONFIG_DIR="$WORK/cfg"
export LOCALAPPDATA="$WORK/lad" APPDATA="$WORK/rad" LUMEN_SINGLETON_PORT="$WATCH_PORT"
# 启动前断言隔离生效（少导出一个就会读真实的家目录与登录态）。
[ "$USERPROFILE" = "$WORK/home" ] && [ "$HOME" = "$WORK/home" ] && [ "$LUMEN_CONFIG_DIR" = "$WORK/cfg" ] \
  || { echo "FAIL 隔离没生效"; exit 1; }
[ -e "$WORK/cfg/server.json" ] && { echo "FAIL 壳的配置目录在登录前不该有 server.json"; exit 1; }
unset LUMEN_TOKEN
LUMEN_UI_NO_OPEN=1 "$WORK/lumen.exe" ui ${UI_BROWSER_FLAG:+--browser} > "$WORK/ui.log" 2>&1 &
UI_PID=$!
URL=""
for _ in $(seq 1 50); do
  URL=$(grep -o 'http://lumen-[0-9a-f]*\.localhost:[0-9]*/?token=[0-9a-f]*' "$WORK/ui.log" | head -n1 || true)
  [ -n "$URL" ] && break
  sleep 0.2
done
[ -n "$URL" ] || { echo "FAIL 没从启动输出抓到壳的入口 URL"; cat "$WORK/ui.log"; exit 1; }
HOSTNAME_=$(printf '%s' "$URL" | sed 's#http://##; s#/?token=.*##')
ETOKEN=$(printf '%s' "$URL" | sed 's/.*token=//')
[[ "$ETOKEN" =~ ^[0-9a-f]{32}$ ]] || { echo "FAIL 入口令牌不是 32 位 hex：$ETOKEN"; exit 1; }
echo "PASS 壳起来了（$HOSTNAME_）"
# 随机主机名系统解析不了（浏览器内部把它解析到回环）：curl 用 --resolve 拨过去，
# 请求行与 Host 头用的仍是主机名。
JAR="$NWORK/cookies.txt"
c() { curl -s --resolve "$HOSTNAME_:127.0.0.1" -b "$JAR" -c "$JAR" "$@"; }
code() { c -o /dev/null -w '%{http_code}' "$@"; }
post() { c -X POST -H 'Content-Type: application/json' -d "${2:-{\}}" "http://$HOSTNAME_$1"; }

# ---- 4) 门卫：错 Host / 没凭据一律 404；入口令牌换 HttpOnly Cookie ----
[ "$(code "http://$HOSTNAME_/api/status")" = "404" ] || { echo "FAIL 没凭据的接口不是 404"; exit 1; }
[ "$(curl -s -o /dev/null -w '%{http_code}' -H "X-Lumen-Token: $ETOKEN" "http://127.0.0.1:${HOSTNAME_##*:}/api/status")" = "404" ] \
  || { echo "FAIL Host 不是随机主机名（扫端口）不该进来"; exit 1; }
[ "$(code "http://$HOSTNAME_/api/status?token=$ETOKEN")" = "404" ] || { echo "FAIL 接口地址里的 ?token= 不该算凭据"; exit 1; }
ENTRY=$(c -D - -o /dev/null "http://$HOSTNAME_/?token=$ETOKEN")
expect "入口 302" "$ENTRY" $'HTTP/1.1 302'
expect "入口种 Cookie" "$ENTRY" 'Set-Cookie: lumen_ui='
expect "Cookie 是 HttpOnly" "$ENTRY" 'HttpOnly'
expect "Cookie 是 SameSite=Strict" "$ENTRY" 'SameSite=Strict'
grep -q "lumen_ui" "$JAR" || { echo "FAIL cookie jar 里没有 lumen_ui"; cat "$JAR"; exit 1; }
[ "$(code "http://$HOSTNAME_/api/status")" = "200" ] || { echo "FAIL 只凭 Cookie 的接口应 200"; exit 1; }
# 门卫的掩蔽 404 带会话标记：前端只认这个头跳「会话已失效」，不能按纯文本 404 猜。
MASKED=$(curl -s -D - -o /dev/null --resolve "$HOSTNAME_:127.0.0.1" "http://$HOSTNAME_/api/status")
expect "掩蔽 404 带壳会话标记" "$MASKED" 'X-Lumen-Shell-Session: expired'
echo "PASS 门卫（404 掩蔽 / Host 校验 / 入口换 Cookie）"

# ---- 5) 页面：同一份 React 界面 + 壳标记；设备优先下未登录也显示配置的目标地址 ----
PAGE=$(c "http://$HOSTNAME_/login")
expect "页面带壳标记" "$PAGE" 'data-lumen-shell="1"'
expect "未登录 data-lumen-host 为配置的地址（设备优先）" "$PAGE" "data-lumen-host=\"$BASE\""
expect "页面是 React 构建产物" "$PAGE" 'id="root"'
# 设备优先（console.go resolveProxyTarget）：未登录也有设备态，被代理请求带设备令牌
# 到达服务端——/api/nope 上游没有这条路由，原样 404 透传（不再是壳的 not_logged_in 401）。
NOPE=$(c -D - -o /dev/null "http://$HOSTNAME_/api/nope")
expect "未登录的被代理接口带设备态到达上游（/api/nope 404）" "$NOPE" '404'
reject "上游 404 不带壳会话标记" "$NOPE" 'X-Lumen-Shell-Session'
echo "PASS 页面（壳标记 + 前端路由回退）"

# ---- 6) 壳内登录：= lumen login（密码换 token → 系统凭据库 + server.json）----
BAD=$(post /api/shell/login '{"host":"127.0.0.1:1","username":"smoke","password":"smoke1234"}')
expect "连不上是 502" "$BAD" '"error":"server_unreachable"'
BAD=$(post /api/shell/login '{"host":"ftp://x","username":"smoke","password":"smoke1234"}')
expect "坏地址是 400" "$BAD" '"error":"bad_server_address"'
BAD=$(post /api/shell/login "{\"host\":\"$BASE\",\"username\":\"smoke\",\"password\":\"wrong\"}")
expect "凭据错误原样 401" "$BAD" '"error":"invalid_credentials"'
# 跨站的写请求：带着偷不走的 Cookie 也发不进来。
[ "$(c -o /dev/null -w '%{http_code}' -X POST -H 'Origin: http://evil.example' -H 'Content-Type: application/json' \
  -d '{}' "http://$HOSTNAME_/api/shell/logout")" = "404" ] || { echo "FAIL 跨站 Origin 的写请求应 404"; exit 1; }
LOGIN=$(post /api/shell/login "{\"host\":\" 127.0.0.1:$PORT/ \",\"username\":\"smoke\",\"password\":\"smoke1234\"}")
expect "登录成功" "$LOGIN" '"ok":true'
expect "地址归一化（补 scheme、去结尾斜杠）" "$LOGIN" "\"host\":\"$BASE\""
reject "登录响应不回显 token" "$LOGIN" "$TOKEN"
grep -q "$BASE" "$WORK/cfg/server.json" || { echo "FAIL server.json 没记下地址"; cat "$WORK/cfg/server.json"; exit 1; }
[ "$(user_cred_entries)" -ge 1 ] || { echo "FAIL 凭据没进系统凭据库（壳内登录 = lumen login 的那条链断了）"; exit 1; }
# 登录成功后壳会自己拉起后台采集（cmd/lumen 的 ensureWatcher）：等它绑上单例锁。
for _ in $(seq 1 100); do
  c "http://$HOSTNAME_/api/shell" | grep -q '"watchRunning":true' && break
  sleep 0.2
done
expect "登录后自动拉起后台采集" "$(c "http://$HOSTNAME_/api/shell")" '"watchRunning":true'
echo "PASS 壳内登录（= lumen login：token 进系统凭据库，地址进 server.json，采集自动启动）"

# ---- 7) 代理：只凭 Cookie，服务器那边看到的是这台设备的 Bearer ----
ME=$(c "http://$HOSTNAME_/api/me")
expect "/api/me 通" "$ME" '"username":"smoke"'
LIST=$(c "http://$HOSTNAME_/api/transcripts")
expect "会话列表里有预置的会话" "$LIST" "\"id\":\"$T_ID\""
# 上游（服务端）自己的 404 必须原样透传、不带壳的会话标记——服务端旧、缺接口时
# 不能被前端误判成「壳重启过」。
UP404=$(c -D - -o /dev/null "http://$HOSTNAME_/api/teapot-on-server")
expect "服务端的状态码与头原样" "$UP404" '404'
reject "上游 404 不带壳会话标记" "$UP404" 'X-Lumen-Shell-Session'
PAGE=$(c "http://$HOSTNAME_/login")
expect "登录后 host 进壳标记" "$PAGE" "data-lumen-host=\"$BASE\""
echo "PASS 代理（/api/me、会话列表、壳标记带地址、404 区分）"

# ---- 8) 本机端点：状态（已登录）+ 对账 + hooks，与 CLI 同链 ----
STATUS=$(c "http://$HOSTNAME_/api/status")
expect "status 已登录" "$STATUS" '"loggedIn":true'
expect "status 用户名" "$STATUS" '"username":"smoke"'
expect "status host" "$STATUS" "\"host\":\"$BASE\""
expect "status watcher 运行中（登录时自动拉起）" "$STATUS" '"running":true'
expect "shell info 已登录" "$(c "http://$HOSTNAME_/api/shell")" '"loggedIn":true'

ORIGIN="$WORK/origin.git"
git init --bare -b main "$ORIGIN" >/dev/null
git clone -q "$ORIGIN" "$WORK/seed"
mkdir -p "$WORK/seed/skills/greet"
printf -- '---\nname: greet\ndescription: ui 冒烟：打招呼\n---\n# greet\nsay hi\n' > "$WORK/seed/skills/greet/SKILL.md"
git -C "$WORK/seed" add -A
git -C "$WORK/seed" -c user.name=smoke -c user.email=smoke@example.com commit -q -m "seed layout"
git -C "$WORK/seed" push -q origin main
RUN=$(post /api/sync/config "{\"repo\":\"$NWORK/origin.git\",\"ref\":\"main\"}")
expect "config 报告安装 greet" "$RUN" '"installed":["greet"]'
[ -e "$WORK/home/.claude/skills/greet" ] || { echo "FAIL junction 不在：$WORK/home/.claude/skills/greet"; echo "$RUN"; exit 1; }
mkdir -p "$WORK/home/.cursor"
HOOKS=$(post /api/hooks/install '{"tool":"cursor"}')
expect "cursor 安装成功" "$HOOKS" '"status":"installed"'
expect "状态计数 +1" "$(c "http://$HOSTNAME_/api/status")" '"installedCount":1'
post /api/hooks/remove '{"tool":"cursor"}' > /dev/null
OFF=$(post /api/sync/off '{}')
expect "off 报告卸载 greet" "$OFF" '"removed":["greet"]'
# 主题端点与 CLI 同一条 settings 链：写回亮色后，壳出的页面在 <html> 上预先挂好
# .light（亮色用户启动第一帧就是对的配色，不闪）；切回深色就不挂。
post /api/ui-theme '{"theme":"light"}' > /dev/null
expect "亮色主题预挂进页面的 <html>" "$(c "http://$HOSTNAME_/login")" "data-lumen-host=\"$BASE\" class=\"light\""
post /api/ui-theme '{"theme":"dark"}' > /dev/null
reject "切回深色后页面不再预挂 .light" "$(c "http://$HOSTNAME_/login")" 'class="light"'
echo "PASS 本机端点（状态 / 对账装与卸 / hook 装与卸 / 主题预挂）"

# ---- 9) 注销：设备优先退出——吊销用户会话、清用户令牌；设备身份与采集保留 ----
expect "后台采集在运行" "$("$WORK/lumen.exe" status 2>&1)" "watcher：运行中"
OUT=$(post /api/shell/logout '{}')
expect "注销成功（设备优先：不停采集）" "$OUT" '"ok":true'
for _ in $(seq 1 30); do
  c "http://$HOSTNAME_/api/shell" | grep -q '"loggedIn":false' && break
  sleep 0.5
done
SHELL_AFTER=$(c "http://$HOSTNAME_/api/shell")
expect "壳报告已退出登录" "$SHELL_AFTER" '"loggedIn":false'
expect "设备身份保留且就绪" "$SHELL_AFTER" '"deviceReady":true'
expect "退出不断采：壳报告采集仍在运行" "$SHELL_AFTER" '"watchRunning":true'
[ "$(code "http://$HOSTNAME_/api/me")" = "401" ] || { echo "FAIL 注销后用户态代理接口应 401"; exit 1; }
expect "status 回到未登录" "$(c "http://$HOSTNAME_/api/status")" '"loggedIn":false'
expect "lumen status 也说未登录" "$("$WORK/lumen.exe" status 2>&1)" "未登录"
expect "退出不断采：watcher 还在运行" "$("$WORK/lumen.exe" status 2>&1)" "watcher：运行中"
[ "$(user_cred_entries)" = "0" ] || { echo "FAIL 注销后系统凭据库里还有用户令牌条目"; exit 1; }
[ "$(device_cred_entries)" -ge 1 ] || { echo "FAIL 设备优先注销后设备令牌应保留在凭据库"; exit 1; }
echo "PASS 注销（设备优先：吊销用户会话、清用户令牌；设备身份与采集保留）"

# ---- 10) 壳重启：换令牌也换主机名，上一轮的 Cookie / 令牌全部作废 ----
kill "$UI_PID" 2>/dev/null || true; wait "$UI_PID" 2>/dev/null || true; UI_PID=""
sleep 1
LUMEN_UI_NO_OPEN=1 "$WORK/lumen.exe" ui ${UI_BROWSER_FLAG:+--browser} >> "$WORK/ui.log" 2>&1 &
UI_PID=$!
URL2=""
for _ in $(seq 1 50); do
  URL2=$(grep -o 'http://lumen-[0-9a-f]*\.localhost:[0-9]*/?token=[0-9a-f]*' "$WORK/ui.log" | sed -n 2p || true)
  [ -n "$URL2" ] && break
  sleep 0.2
done
[ -n "$URL2" ] || { echo "FAIL 第二次启动没抓到入口 URL"; cat "$WORK/ui.log"; exit 1; }
H2=$(printf '%s' "$URL2" | sed 's#http://##; s#/?token=.*##')
[ "$H2" != "$HOSTNAME_" ] || { echo "FAIL 重启后主机名应换新，得到 $H2"; exit 1; }
[ "$(curl -s -o /dev/null -w '%{http_code}' -H "X-Lumen-Token: $ETOKEN" "http://$H2/api/status")" = "404" ] \
  || { echo "FAIL 上一轮的令牌不该还能用"; exit 1; }
echo "PASS 重启即换令牌与主机名"

# ---- 11) 真实桌面窗口（可选）：wails 构建 + WebView2，同一套界面 e2e ----
if [ "${UI_WINDOW:-0}" = "1" ]; then
  kill "$UI_PID" 2>/dev/null || true; wait "$UI_PID" 2>/dev/null || true; UI_PID=""
  sleep 1
  UI_CDP_PORT="${UI_CDP_PORT:-9377}" bun scripts/ui-window-e2e.ts window "$NWORK/lumen-wails.exe" "$BASE" smoke smoke1234 "$NWORK" \
    || { echo "FAIL 桌面窗口 e2e"; exit 1; }
  echo "PASS 桌面窗口里的界面 e2e（截图在 $NWORK/shots/window）"
fi

# ---- 12) 浏览器形态（可选）：无头 Edge/Chrome 打开入口 URL ----
# 浏览器形态就是「本机界面服务 + 一个浏览器」：同一套界面 e2e 以 attach 模式驱动。
if [ "${UI_BROWSER:-0}" = "1" ]; then
  # 自己起一个壳。先收掉上一个实例：UI_PID 只记一个，窗口层没跑时第 10 步那个还
  # 活着，直接覆盖 UI_PID 会把它漏成孤儿——壳进程占着工作目录，下一轮清不掉
  #（发行包验收把窗口层与浏览器层拆开单独跑时踩过）。
  kill "$UI_PID" 2>/dev/null || true; wait "$UI_PID" 2>/dev/null || true; UI_PID=""
  sleep 1
  N_UI=$(wc -l < "$WORK/ui.log")
  LUMEN_UI_NO_OPEN=1 "$WORK/lumen.exe" ui ${UI_BROWSER_FLAG:+--browser} >> "$WORK/ui.log" 2>&1 &
  UI_PID=$!
  URL3=""
  for _ in $(seq 1 50); do
    URL3=$(tail -n +"$((N_UI + 1))" "$WORK/ui.log" | grep -o 'http://lumen-[0-9a-f]*\.localhost:[0-9]*/?token=[0-9a-f]*' | head -n1 || true)
    [ -n "$URL3" ] && break
    sleep 0.2
  done
  [ -n "$URL3" ] || { echo "FAIL 浏览器形态没抓到壳的入口 URL"; tail -n 5 "$WORK/ui.log"; exit 1; }
  BROWSER=""
  for b in "/c/Program Files (x86)/Microsoft/Edge/Application/msedge.exe" "/c/Program Files/Microsoft/Edge/Application/msedge.exe"            "/c/Program Files/Google/Chrome/Application/chrome.exe" "/c/Program Files (x86)/Google/Chrome/Application/chrome.exe"; do
    [ -x "$b" ] && { BROWSER="$b"; break; }
  done
  [ -n "$BROWSER" ] || { echo "FAIL 没找到 Edge / Chrome，跑不了浏览器形态的界面 e2e"; exit 1; }
  BCDP="${UI_BROWSER_CDP_PORT:-9379}"
  PROFILE_TAG="lumen-e2e-$$" # 唯一的配置目录名：收尾时按它精确清理，不碰别的浏览器进程
  rm -rf "$WORK/$PROFILE_TAG"
  # 浏览器是 Chromium：*.localhost 由它自己解析到回环，与 WebView2 同一条路。隔离
  # 靠的是独立的 --user-data-dir；家目录给它真实的——假的 USERPROFILE 会让 Windows
  # 在假家目录里建出受保护的 INetCache（见 purge_dir）。
  USERPROFILE="$REAL_UP" HOME="$REAL_HOME" \
    "$BROWSER" --headless=new --remote-debugging-port="$BCDP" --user-data-dir="$NWORK/$PROFILE_TAG" \
    --no-first-run --no-default-browser-check "$URL3" > "$WORK/edge.log" 2>&1 &
  bun scripts/ui-window-e2e.ts attach "$BCDP" "$BASE" smoke smoke1234 "$NWORK" \
    || { echo "FAIL 浏览器形态的界面 e2e"; kill_edge; exit 1; }
  kill_edge
  echo "PASS 浏览器形态的界面 e2e（截图在 $NWORK/shots/attach）"
fi

# 界面 e2e 里也登录过：全程走完不该留下任何**用户**令牌条目（设备令牌由设备优先
# 注销保留，退出钩子删）。
[ "$(user_cred_entries)" = "0" ] || { echo "FAIL 全程走完系统凭据库里还有用户令牌条目"; exit 1; }

echo ok
