#!/usr/bin/env bash
# lumen 本地全流程冒烟：一个隔离环境里，服务端、客户端、后台采集、协作、分享、
# 桌面壳按真实使用顺序走一条完整的链：
#
#   服务端起（隔离数据目录）→ admin 建成员 → 成员用真实的 `lumen login`（设备码
#   流程：CLI 生成授权码，网页侧经 API 批准，浏览器会开一个指向本地测试服务端的
#   页面）→ 假家目录里放进 codex 会话文件 → 真实的 `lumen watch` 后台采集拾取、
#   解析、脱敏、上传 → 服务端可见、统计对得上 → 触摸去重 → `lumen upload` 手动传
#   → `lumen deny` 拦住 / `lumen allow` 放开 → admin 授 ACL → 协作闭环（项目 /
#   任务 / 评论 / 会话按标记自动关联 / 动态）→ 分享循环登记设备与清单 → 桌面壳
#   `lumen ui`（同一份凭据直接是登录态；经 Cookie 代理能看到采集上来的会话；注销
#   = 设备优先退出：吊销用户会话、清用户令牌，设备身份与后台采集保留——退出不断采）。
#
# 用法：bash full-pipeline-smoke.sh <lumen 仓库目录> <工作目录>
# 全部数据都在工作目录里：USERPROFILE / HOME / LUMEN_CONFIG_DIR / LOCALAPPDATA /
# APPDATA 显式隔离，不读真实家目录；单例锁探测换端口（默认 49876）。
# **登录会往真实的系统凭据库写两条**（用户令牌 lumen:<host>、设备令牌
# lumen-device:<host>；条目名带测试端口，碰不到成员自己的条目；用户条目注销删除、
# 设备条目设备优先注销后保留，两者都由退出钩子兜底删）。设备码批准那一步会在成员的桌面上开一个浏览器标签页
#（指向 127.0.0.1 的本地测试服务端，批准经 API 完成，页面不用人点）。
# 端口：PORT（服务端，默认 3996）。末行输出 ok = 通过。
set -euo pipefail
source "$(dirname "${BASH_SOURCE[0]}")/lib/smoke-bin.sh" # 发行包验收：LUMEN_PREBUILT / LUMEN_SERVER_URL

REPO="${1:?用法：bash full-pipeline-smoke.sh <lumen 仓库目录> <工作目录>}"
WORK="${2:?用法：bash full-pipeline-smoke.sh <lumen 仓库目录> <工作目录>}"
PORT="${PORT:-3996}"
WATCH_PORT="${WATCH_PORT:-49876}"
case "$WORK" in /|[A-Za-z]:|[A-Za-z]:/|[A-Za-z]:\\) echo "工作目录不能是根目录：$WORK"; exit 2;; esac
export PATH="$PATH:/c/Program Files/Go/bin:$USERPROFILE/.bun/bin"
NWORK="$(cygpath -m "$WORK" 2>/dev/null || echo "$WORK")"
# 真实环境位置先记下：`lumen login` 会开系统浏览器，得用真实家目录 / LOCALAPPDATA
# 启动它——否则 Chrome 会在假 LOCALAPPDATA 里建一整套用户配置并锁住文件（踩过）。
# 它的登录态只落在 LUMEN_CONFIG_DIR 与系统凭据库，本来就不需要假家目录。
REAL_UP="$USERPROFILE" REAL_HOME="$HOME" REAL_LAD="${LOCALAPPDATA:-}" REAL_RAD="${APPDATA:-}"

# kill_work_procs 收掉仍在引用工作目录的浏览器 / WebView2 进程（按命令行里的工作
# 目录匹配；只动这几家进程，绝不碰成员自己的浏览器——它们的命令行里没有这个路径）。
kill_work_procs() {
  powershell -NoProfile -Command "Get-CimInstance Win32_Process | Where-Object { \$_.Name -match '^(chrome|msedge|msedgewebview2)\\.exe$' -and \$_.CommandLine -and \$_.CommandLine.Contains('$NWORK') } | ForEach-Object { Stop-Process -Id \$_.ProcessId -Force -ErrorAction SilentlyContinue }" >/dev/null 2>&1 || true
}
# purge_dir 删掉 rm 删不掉的残留（Windows 的 shell 缓存目录带拒绝 ACE / junction）。
purge_dir() {
  [ -d "$1" ] || return 0
  PURGE_WIN="$(cygpath -w "$1" 2>/dev/null || echo "$1")" powershell -NoProfile -Command '
    $d = $env:PURGE_WIN
    if (Test-Path -LiteralPath $d) {
      cmd /c "icacls `"$d`" /remove:d Everyone /T /Q /C" | Out-Null
      Get-ChildItem -LiteralPath $d -Recurse -Force -Attributes ReparsePoint -ErrorAction SilentlyContinue | ForEach-Object { [void]$_.Delete() }
      Remove-Item -LiteralPath $d -Recurse -Force -ErrorAction SilentlyContinue
    }' >/dev/null 2>&1 || true
}
rm -rf "$WORK" 2>/dev/null || { kill_work_procs; sleep 2; purge_dir "$WORK/home/AppData"; purge_dir "$WORK/lad"; rm -rf "$WORK"; }
[ ! -e "$WORK" ] || { echo "FAIL 上一轮的工作目录清不掉：$WORK"; exit 1; }
mkdir -p "$WORK/data" "$WORK/cfg" "$WORK/lad" "$WORK/rad" \
  "$WORK/home/.claude" "$WORK/home/.codex"
cd "$REPO"

cleanup() {
  [ -n "${WATCH_PID:-}" ] && kill "$WATCH_PID" 2>/dev/null || true
  [ -n "${UI_PID:-}" ] && kill "$UI_PID" 2>/dev/null || true
  [ -n "${LOGIN_PID:-}" ] && kill "$LOGIN_PID" 2>/dev/null || true
  [ -n "${SERVER_PID:-}" ] && kill "$SERVER_PID" 2>/dev/null || true
  kill_work_procs
  cmdkey_ "/delete:lumen:$BASE" >/dev/null 2>&1 || true
  cmdkey_ "/delete:lumen-device:$BASE" >/dev/null 2>&1 || true
}
trap cleanup EXIT

expect() { case "$2" in *"$3"*) ;; *) echo "FAIL $1——期望包含 [$3]，得到：${2:0:400}"; exit 1;; esac; }
expect_eq() { [ "$2" = "$3" ] || { echo "FAIL $1——期望 [$3]，得到 [$2]"; exit 1; }; }
# Git Bash 会把 /list /delete 这类参数当路径改写：调 cmdkey 必须关掉参数转换。
cmdkey_() { MSYS2_ARG_CONV_EXCL='*' cmdkey "$@"; }
cred_count() { cmdkey_ /list 2>/dev/null | grep -a -c "lumen:$BASE" || true; }
api() { # api <token> <method> <path> [json body]
  local tok="$1"; shift
  local method="$1" path="$2" body="${3:-}"
  if [ -n "$body" ]; then
    curl -s -X "$method" "$BASE$path" -H "Authorization: Bearer $tok" -H 'Content-Type: application/json' -d "$body"
  else
    curl -s -X "$method" "$BASE$path" -H "Authorization: Bearer $tok"
  fi
}
hex_id() { grep -o '"id":"[0-9a-f]*"' | head -n1 | cut -d'"' -f4; }
# utf8_body <json>：把请求体写成 UTF-8 文件、以 @文件 形态交给 curl。中文直接放在
# 命令行参数里会被 msys 按系统码页（GBK）转码，服务端存进去的就是乱码（踩过）。
utf8_body() { printf '%s' "$1" > "$WORK/body.json"; printf '@%s' "$NWORK/body.json"; }
# count_sessions <token>：服务端能看到的会话数（python 解析 JSON，别用 grep 数引号）。
count_sessions() {
  api "$1" GET /api/transcripts | python -c 'import json,sys; print(len(json.load(sys.stdin).get("transcripts",[])))'
}
# await_count <token> <期望条数> <说明>：轮询到会话数到位为止（采集是异步的）。
await_count() {
  local want="$2" label="$3" got="" deadline=$((SECONDS + 60))
  while :; do
    got="$(count_sessions "$1")"
    [ "$got" = "$want" ] && { echo "PASS $label（会话数 $got）"; return 0; }
    [ "$SECONDS" -ge "$deadline" ] && { echo "FAIL $label——60 秒内会话数停在 $got（要 $want）"; tail -n 12 "$WORK/watch.log"; exit 1; }
    sleep 1
  done
}

# ---- A) 构建（先于隔离导出：USERPROFILE 一变 GOPATH 跟着变）与服务端 ----
build_bin "$WORK/lumen.exe" ./cmd/lumen
# LUMEN_SERVER_URL：用外面起好的服务端（发行包验收的 Linux 服务端），管理员须已按
# admin:AdminPass1 预置——下面的 admin 登录就是对它的断言。
BASE="${LUMEN_SERVER_URL:-http://127.0.0.1:$PORT}"
# 上一次失败的运行可能在真实凭据库留下本条目的设备令牌（设备优先注销会保留它，
# 收尾钩子失败跳过时也留）：先清掉。否则 watcher 会捡到陈旧令牌直接用——对新起
# 的空服务端 401，而自动 enroll 只在令牌缺失时触发，无效不会重注册（2026-12-17 踩过）。
cmdkey_ "/delete:lumen:$BASE" >/dev/null 2>&1 || true
cmdkey_ "/delete:lumen-device:$BASE" >/dev/null 2>&1 || true
if [ -z "${LUMEN_SERVER_URL:-}" ]; then
  build_bin "$WORK/lumen-server.exe" ./cmd/lumen-server
  LUMEN_SECRET=smoke LUMEN_DATA="$WORK/data" "$WORK/lumen-server.exe" -addr "127.0.0.1:$PORT" \
    -seed-admin admin:AdminPass1 > "$WORK/server.log" 2>&1
  LUMEN_SECRET=smoke LUMEN_DATA="$WORK/data" "$WORK/lumen-server.exe" -addr "127.0.0.1:$PORT" \
    >> "$WORK/server.log" 2>&1 &
  SERVER_PID=$!
else
  : > "$WORK/server.log" # 失败提示会打印它；外面起的服务端没有本地日志
fi
for _ in $(seq 1 50); do curl -s -o /dev/null "$BASE/api/me" && break; sleep 0.2; done

ADMIN_TOKEN=$(curl -s -X POST "$BASE/api/auth/password/login" -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"AdminPass1"}' | sed 's/.*"token":"\([^"]*\)".*/\1/')
[[ "$ADMIN_TOKEN" =~ ^[0-9a-f]{64}$ ]] || { echo "FAIL admin 登录：$ADMIN_TOKEN"; cat "$WORK/server.log"; exit 1; }
expect "admin 是 admin 角色" "$(api "$ADMIN_TOKEN" GET /api/me)" '"role":"admin"'
echo "PASS 服务端起来了（$BASE，admin 预置）"

# ---- B) admin 建成员；成员的网页会话（等会儿批准设备码用的就是它）----
api "$ADMIN_TOKEN" POST /api/admin/users "$(utf8_body '{"username":"member","password":"Member123","displayName":"冒烟成员"}')" > /dev/null
MEMBER_TOKEN=$(curl -s -X POST "$BASE/api/auth/password/login" -H 'Content-Type: application/json' \
  -d '{"username":"member","password":"Member123"}' | sed 's/.*"token":"\([^"]*\)".*/\1/')
[[ "$MEMBER_TOKEN" =~ ^[0-9a-f]{64}$ ]] || { echo "FAIL 建成员/成员登录：$MEMBER_TOKEN"; exit 1; }
expect "成员是 member 角色" "$(api "$MEMBER_TOKEN" GET /api/me)" '"role":"member"'
echo "PASS admin 建了成员 member，成员能登录网页"

# ---- C) 客户端隔离 + 真实的设备码登录（= lumen login：token 进系统凭据库）----
export USERPROFILE="$WORK/home" HOME="$WORK/home" LUMEN_CONFIG_DIR="$WORK/cfg"
export LOCALAPPDATA="$WORK/lad" APPDATA="$WORK/rad" LUMEN_SINGLETON_PORT="$WATCH_PORT"
[ "$USERPROFILE" = "$WORK/home" ] && [ "$LUMEN_CONFIG_DIR" = "$WORK/cfg" ] || { echo "FAIL 隔离没生效"; exit 1; }
"$WORK/lumen.exe" status 2>&1 | head -1 | grep -q "未登录" || { echo "FAIL 全新环境应显示未登录"; exit 1; }
echo "PASS 全新环境 lumen status 显示未登录"

# 真实的 `lumen login`：浏览器用真实环境位置（见顶注），配置目录仍隔离。
USERPROFILE="$REAL_UP" HOME="$REAL_HOME" LOCALAPPDATA="$REAL_LAD" APPDATA="$REAL_RAD" \
  "$WORK/lumen.exe" login "$BASE" > "$WORK/login.log" 2>&1 &
LOGIN_PID=$!
CODE=""
for _ in $(seq 1 50); do
  CODE=$(grep -ao '授权码：[A-HJ-NP-Z2-9]\{8\}' "$WORK/login.log" | tail -n1 | sed 's/.*：//' || true)
  [ -n "$CODE" ] && break
  sleep 0.2
done
[ -n "$CODE" ] || { echo "FAIL 没抓到设备码"; cat "$WORK/login.log"; exit 1; }
echo "PASS lumen login 生成了设备码 $CODE（浏览器页已指向本地服务端；批准走 API）"
expect "成员批准自己的设备码" "$(api "$MEMBER_TOKEN" POST /api/device/approve "{\"user_code\":\"$CODE\"}")" '"ok":true'
for _ in $(seq 1 60); do
  grep -q "登录成功" "$WORK/login.log" && break
  sleep 0.5
done
grep -q "登录成功" "$WORK/login.log" || { echo "FAIL CLI 没等到授权"; cat "$WORK/login.log"; exit 1; }
grep -q "$BASE" "$WORK/cfg/server.json" || { echo "FAIL server.json 没记地址"; cat "$WORK/cfg/server.json"; exit 1; }
[ "$(cred_count)" -ge 1 ] || { echo "FAIL token 没进系统凭据库"; exit 1; }
STATUS_OUT=$("$WORK/lumen.exe" status 2>&1)
expect "status 显示已登录成员" "$STATUS_OUT" "member"
echo "PASS 设备码登录完成（= lumen login：凭据落盘，status 认账）"

# ---- D) 假仓库 + 第一条 codex 会话（后台采集的目标）----
REPODIR="$WORK/repo"
mkdir -p "$REPODIR/.git"
printf '[remote "origin"]\n\turl = https://github.com/team/repo.git\n' > "$REPODIR/.git/config"
mkdir -p "$WORK/home/.claude/skills/greet" "$WORK/home/.codex/skills/codex-only"
printf -- '---\nname: greet\ndescription: 全链路冒烟 skill\n---\nsay hi\n' > "$WORK/home/.claude/skills/greet/SKILL.md"
printf -- '---\nname: codex-only\ndescription: 只在 Codex 目录\n---\nhi\n' > "$WORK/home/.codex/skills/codex-only/SKILL.md"

# craft_session <输出文件> <会话id> [标记]：拿 testdata 的 codex 会话改 cwd / id / 首条用户消息。
# cwd 传 Windows 形态（解析器只认真实文件系统路径）；session_meta 与 turn_context
# 里的 cwd 都要改——turn_context 每次出现都会覆盖（convert.go 的既有语义）。
# 时间戳也要改成「刚刚」：ingest 现在按会话内容时间落 created_at（2026-12-08 起），
# 夹具里的 1 月时间会正确地落到统计窗口（默认 7 天）之外，统计断言就对不上了。
craft_session() {
  python - "$REPO/internal/transcript/testdata/codex-crud.jsonl" "$1" "$2" "$NWORK/repo" "${3:-}" <<'PY'
import json, pathlib, sys
from datetime import datetime, timedelta, timezone
src, dst, sess_id, cwd, marker = sys.argv[1], sys.argv[2], sys.argv[3], sys.argv[4], sys.argv[5]
lines = pathlib.Path(src).read_text(encoding="utf-8").splitlines()
now = datetime.now(timezone.utc)
def retimes(v, offset_seconds):
    if isinstance(v, dict):
        for k, item in v.items():
            if k == "timestamp" and isinstance(item, str):
                v[k] = (now - timedelta(seconds=offset_seconds)).isoformat().replace("+00:00", "Z")
            else:
                retimes(item, offset_seconds)
    elif isinstance(v, list):
        for item in v:
            retimes(item, offset_seconds)
out = []
for i, line in enumerate(lines):
    d = json.loads(line)
    # 先后的记录保持先后：整体落在过去一分钟内，越靠后的行越新。
    retimes(d, len(lines) - i)
    p = d.get("payload", {})
    if p.get("cwd"):
        p["cwd"] = cwd
    # 仓库归属优先取会话自带的 git 信息（codex 的真实行为）；改写成假仓库的 origin，
    # 归一化后应为 github.com/team/repo。
    if isinstance(p.get("git"), dict):
        p["git"]["repository_url"] = "https://github.com/team/repo.git"
    if d.get("type") == "session_meta":
        p["id"] = sess_id
    if marker and i == 2:
        p["content"] = [{"type": "input_text", "text": marker + " 请完成这条冒烟任务"}]
    out.append(json.dumps(d, ensure_ascii=False))
pathlib.Path(dst).write_text("\n".join(out) + "\n", encoding="utf-8")
PY
}
SESS_DIR="$WORK/home/.codex/sessions/2026/12/05"
mkdir -p "$SESS_DIR"
craft_session "$SESS_DIR/rollout-1.jsonl" "fp-session-1"
echo "PASS 造好了假仓库与会话文件（cwd 指向带 origin 的假仓库）"

# ---- E) 后台采集：真实的 lumen watch 把会话采上来 ----
"$WORK/lumen.exe" watch --interval 2s > "$WORK/watch.log" 2>&1 &
WATCH_PID=$!
await_count "$MEMBER_TOKEN" 1 "后台采集把会话传上来了"
# 会话的仓库归属：列表项带 repoId，名字在 /api/repos——两者对上才算归一化正确。
api "$MEMBER_TOKEN" GET /api/repos > "$WORK/repos.json"
api "$MEMBER_TOKEN" GET /api/transcripts > "$WORK/list.json"
python - "$WORK/repos.json" "$WORK/list.json" <<'PY' || { echo "FAIL 仓库归属不对"; exit 1; }
import json, pathlib, sys
repos = {r["id"]: r["repo"] for r in json.loads(pathlib.Path(sys.argv[1]).read_text(encoding="utf-8"))["repos"]}
t = json.loads(pathlib.Path(sys.argv[2]).read_text(encoding="utf-8"))["transcripts"][0]
assert repos.get(t["repoId"]) == "github.com/team/repo", (repos, t["repoId"])
assert t["username"] == "member" and t["cwd"].endswith("/repo"), t
PY
echo "PASS 会话归属归一化的仓库（github.com/team/repo，上传者可见）"
STATS=$(api "$MEMBER_TOKEN" GET /api/stats/overview)
python - "$STATS" <<'PY' || { echo "FAIL 统计不对：$STATS"; exit 1; }
import json, sys
s = json.loads(sys.argv[1])["mine"]
assert s["sessions"] == 1, s
assert s["totalTokens"] > 0, s
PY
echo "PASS 统计（个人总览：1 条会话，tokens > 0）"

# ---- F) 去重：同一文件被再次扫描（mtime 变了、内容没变）不产生第二条 ----
touch "$SESS_DIR/rollout-1.jsonl"
sleep 7
await_count "$MEMBER_TOKEN" 1 "去重（同内容重扫不重复上传）"

# ---- G) lumen upload 手动上传第二条（路径须在 .codex/sessions 之下才会被识别来源）----
craft_session "$SESS_DIR/rollout-manual.jsonl" "fp-session-2"
UP_OUT=$("$WORK/lumen.exe" upload "$NWORK/home/.codex/sessions/2026/12/05/rollout-manual.jsonl")
expect "手动上传成功" "$UP_OUT" "上传成功"
await_count "$MEMBER_TOKEN" 2 "lumen upload 的会话可见"
echo "PASS 手动上传（lumen upload）"

# ---- H) deny 拦住 / allow 放开（denylist 默认）----
(cd "$REPODIR" && "$WORK/lumen.exe" deny) > /dev/null
craft_session "$SESS_DIR/rollout-3.jsonl" "fp-session-3"
sleep 10
await_count "$MEMBER_TOKEN" 2 "deny 后同仓库的新会话不上传"
(cd "$REPODIR" && "$WORK/lumen.exe" allow) > /dev/null
await_count "$MEMBER_TOKEN" 3 "allow 后恢复上传"
grep -q '"repos"' "$WORK/cfg/settings.json" || { echo "FAIL settings.json 没记 allow/deny"; exit 1; }
echo "PASS allow / deny（当前目录对应仓库的上传开关）"

# ---- I) admin 的 ACL：把仓库授给成员（矩阵里出现这条 grant）----
ACL=$(api "$ADMIN_TOKEN" GET /api/admin/acl)
UID_=$(printf '%s' "$ACL" | python -c 'import json,sys; d=json.load(sys.stdin); print(next(u["id"] for u in d["users"] if u["username"]=="member"))')
RID_=$(printf '%s' "$ACL" | python -c 'import json,sys; d=json.load(sys.stdin); print(next(r["id"] for r in d["repos"] if r["repo"]=="github.com/team/repo"))')
[ -n "$UID_" ] && [ -n "$RID_" ] || { echo "FAIL ACL 里找不到成员或仓库：$ACL"; exit 1; }
api "$ADMIN_TOKEN" PUT /api/admin/acl "{\"grants\":[[\"$UID_\",\"$RID_\"]]}" > /dev/null
expect "grant 记进矩阵" "$(api "$ADMIN_TOKEN" GET /api/admin/acl)" "[[\"$UID_\",\"$RID_\"]]"
echo "PASS admin ACL（成员 × 仓库授权进矩阵）"

# ---- J) 协作闭环：项目 / 任务 / 评论 / 文件夹关联 / 手工把会话挂到任务 / 动态 ----
PID_=$(api "$MEMBER_TOKEN" POST /api/projects "$(utf8_body '{"name":"全链路冒烟项目","goal":"跑通一条链"}')" | hex_id)
[ -n "$PID_" ] || { echo "FAIL 建项目"; exit 1; }
expect "项目挂仓库（归一化）" "$(api "$MEMBER_TOKEN" POST "/api/projects/$PID_/repos" '{"repo":"https://github.com/team/repo.git"}')" '"repo":"github.com/team/repo"'
TASK=$(api "$MEMBER_TOKEN" POST "/api/projects/$PID_/tasks" "$(utf8_body '{"title":"冒烟任务","acceptance":"成员手工把会话挂上来"}')" | grep -o '"id":"T-[0-9]*"' | head -n1 | cut -d'"' -f4)
expect "任务号" "$TASK" "T-1"
BRIEF=$(api "$MEMBER_TOKEN" GET "/api/tasks/$TASK/brief")
expect "简报能渲染" "$BRIEF" "项目：全链路冒烟项目"
expect "简报首行是任务号加标题" "$BRIEF" "T-1 冒烟任务"
case "$BRIEF" in *lumen-task*) echo "FAIL 简报不应再带任务标记：$BRIEF"; exit 1;; esac
expect "评论" "$(api "$MEMBER_TOKEN" POST "/api/tasks/$TASK/comments" "$(utf8_body '{"body":"采集链路就绪，等会话挂上来"}')" | grep -o '"body":"[^"]*"')" '"body":"采集链路就绪，等会话挂上来"'

# 会话归属项目：成员把自己会话所在的目录关联到项目（按人关联；之后该目录下上传的会话都算）。
api "$MEMBER_TOKEN" GET /api/transcripts > "$WORK/proj-list.json"
CWD_J=$(python -c 'import json,sys; d=json.load(open(sys.argv[1],encoding="utf-8")); print(d["transcripts"][0]["cwd"] or "")' "$WORK/proj-list.json")
[ -n "$CWD_J" ] || { echo "FAIL 拿不到会话的 cwd"; exit 1; }
FOLDER_BODY=$(python -c 'import json,sys; print(json.dumps({"folder":sys.argv[1]}))' "$CWD_J")
expect "成员把自己的目录关联到项目" "$(api "$MEMBER_TOKEN" POST "/api/projects/$PID_/folders" "$(utf8_body "$FOLDER_BODY")")" '"sessions":3'

# 消息里带着任务标记的会话照常采集，但不再自动挂到任务上——挂任务只认手工。
craft_session "$SESS_DIR/rollout-4.jsonl" "fp-session-4" "[lumen-task:$TASK]"
await_count "$MEMBER_TOKEN" 4 "带任务标记的会话照常采集上来"
expect "任务标记不再自动关联" "$(api "$MEMBER_TOKEN" GET "/api/tasks/$TASK/sessions")" '"sessions":[]'
PROJ=$(api "$MEMBER_TOKEN" GET "/api/transcripts?project=$PID_")
expect "目录下的会话归属项目" "$(printf '%s' "$PROJ" | python -c 'import json,sys; print(len(json.load(sys.stdin).get("transcripts",[])))')" "4"
SID_J=$(printf '%s' "$PROJ" | python -c 'import json,sys; d=json.load(sys.stdin); print(next((t["id"] for t in d["transcripts"] if t["transcriptId"]=="fp-session-4"), ""))')
[ -n "$SID_J" ] || { echo "FAIL 项目会话里找不到 fp-session-4：$PROJ"; exit 1; }
LINK_BODY=$(python -c 'import json,sys; print(json.dumps({"transcriptId":sys.argv[1]}))' "$SID_J")
expect "手工把会话挂到任务" "$(api "$MEMBER_TOKEN" POST "/api/tasks/$TASK/sessions" "$(utf8_body "$LINK_BODY")")" '"how":"manual"'
expect "项目会话行上带着已挂的任务" "$(api "$MEMBER_TOKEN" GET "/api/transcripts?project=$PID_")" "\"id\":\"$TASK\""
EVENTS=$(api "$MEMBER_TOKEN" GET "/api/events?project=$PID_")
expect "动态：文件夹关联" "$EVENTS" "project_folder_added"
expect "动态：手工关联" "$EVENTS" "task_session_linked"
expect "动态：评论" "$EVENTS" "task_commented"
expect "动态：建任务" "$EVENTS" "task_created"
echo "PASS 协作闭环（项目 / 仓库 / 任务 / 简报 / 评论 / 文件夹关联 / 手工挂任务 / 动态）"

# ---- J2) 普通成员分享会话：单会话 / 整个文件夹（含以后新增）/ 撤销 ----
api "$ADMIN_TOKEN" POST /api/admin/users "$(utf8_body '{"username":"member2","password":"Member123"}')" > /dev/null
MEMBER2_TOKEN=$(curl -s -X POST "$BASE/api/auth/password/login" -H 'Content-Type: application/json' \
  -d '{"username":"member2","password":"Member123"}' | sed 's/.*"token":"\([^"]*\)".*/\1/')
[[ "$MEMBER2_TOKEN" =~ ^[0-9a-f]{64}$ ]] || { echo "FAIL member2 登录：$MEMBER2_TOKEN"; exit 1; }
M2ID=$(api "$MEMBER_TOKEN" GET /api/users/directory | python -c 'import json,sys; d=json.load(sys.stdin); print(next(u["id"] for u in d["users"] if u["username"]=="member2"))')
[ -n "$M2ID" ] || { echo "FAIL 成员目录里没有 member2"; exit 1; }
echo "PASS 成员目录可用来选择分享对象（member2）"

await_count "$MEMBER2_TOKEN" 0 "分享前 member2 看不到任何会话"
api "$MEMBER_TOKEN" GET /api/transcripts > "$WORK/share-list.json"
SID_=$(python -c 'import json,sys; d=json.load(open(sys.argv[1],encoding="utf-8")); print(d["transcripts"][0]["id"])' "$WORK/share-list.json")
CWD_=$(python -c 'import json,sys; d=json.load(open(sys.argv[1],encoding="utf-8")); print(d["transcripts"][0]["cwd"] or "")' "$WORK/share-list.json")
[ -n "$SID_" ] && [ -n "$CWD_" ] || { echo "FAIL 拿不到会话 id / cwd"; exit 1; }

# 单一授权：只分享这一个会话。
SHARE_ONE=$(python -c 'import json,sys; print(json.dumps({"scope":"session","transcriptId":sys.argv[1],"grantees":[sys.argv[2]]}))' "$SID_" "$M2ID")
expect "单会话分享" "$(api "$MEMBER_TOKEN" POST /api/session-shares "$(utf8_body "$SHARE_ONE")")" '"scope":"session"'
await_count "$MEMBER2_TOKEN" 1 "单会话分享后 member2 看到 1 条"

# 全部授权：整个文件夹（含以后新增）。
SHARE_ALL=$(python -c 'import json,sys; print(json.dumps({"scope":"folder","folder":sys.argv[1],"grantees":[sys.argv[2]]}))' "$CWD_" "$M2ID")
expect "文件夹分享" "$(api "$MEMBER_TOKEN" POST /api/session-shares "$(utf8_body "$SHARE_ALL")")" '"scope":"folder"'
await_count "$MEMBER2_TOKEN" 4 "文件夹分享后 member2 看到全部 4 条"
craft_session "$SESS_DIR/rollout-5.jsonl" "fp-session-5"
await_count "$MEMBER2_TOKEN" 5 "文件夹分享覆盖以后新增的会话"

# 撤销：先撤文件夹（回到单会话的 1 条），再撤单会话（回到 0）。
SHARES=$(api "$MEMBER_TOKEN" GET /api/session-shares)
FSID=$(printf '%s' "$SHARES" | python -c 'import json,sys; d=json.load(sys.stdin); print(next((s["id"] for s in d["shares"] if s["scope"]=="folder"), ""))')
SSID=$(printf '%s' "$SHARES" | python -c 'import json,sys; d=json.load(sys.stdin); print(next((s["id"] for s in d["shares"] if s["scope"]=="session"), ""))')
[ -n "$FSID" ] && [ -n "$SSID" ] || { echo "FAIL 分享列表里找不到授权：$SHARES"; exit 1; }
expect "撤销文件夹授权" "$(api "$MEMBER_TOKEN" DELETE "/api/session-shares/$FSID")" '"ok":true'
await_count "$MEMBER2_TOKEN" 1 "撤销文件夹后只剩单会话授权"
expect "撤销单会话授权" "$(api "$MEMBER_TOKEN" DELETE "/api/session-shares/$SSID")" '"ok":true'
await_count "$MEMBER2_TOKEN" 0 "撤销后 member2 看不到任何会话"
echo "PASS 普通成员分享（单会话 / 整个文件夹含以后新增 / 撤销）"

# ---- K) 分享循环：设备登记 + 清单（S1 链路在同一个采集进程里）----
DEVICES=$(api "$MEMBER_TOKEN" GET /api/devices)
expect "设备登记了" "$DEVICES" '"name"'
expect "两家的 agent 都检测到" "$DEVICES" '"agents":["claude","codex"]'
# 清单在「我的清单」（/api/shares/catalog）：归并后的 skill 与 MCP。
CATALOG=$(api "$MEMBER_TOKEN" GET /api/shares/catalog)
expect "Claude 目录里的 skill 进清单" "$CATALOG" '"greet"'
expect "Codex 目录里的 skill 进清单" "$CATALOG" '"codex-only"'
expect "没有 MCP 配置就没有 MCP 条目" "$(printf '%s' "$CATALOG" | python -c 'import json,sys; d=json.load(sys.stdin); print(len(d.get("mcps",[])))')" "0"
expect "清单归并出两个 skill" "$(printf '%s' "$CATALOG" | python -c 'import json,sys; d=json.load(sys.stdin); print(len(d.get("skills",[])))')" "2"
echo "PASS 分享循环（设备 + skill 清单归并；假环境没有 MCP 配置，mcps 为空）"

# ---- L) 桌面壳：同一份凭据、经 Cookie 代理看到采集结果、注销链 ----
LUMEN_UI_NO_OPEN=1 "$WORK/lumen.exe" ui ${UI_BROWSER_FLAG:+--browser} > "$WORK/ui.log" 2>&1 &
UI_PID=$!
URL=""
for _ in $(seq 1 50); do
  URL=$(grep -o 'http://lumen-[0-9a-f]*\.localhost:[0-9]*/?token=[0-9a-f]*' "$WORK/ui.log" | head -n1 || true)
  [ -n "$URL" ] && break
  sleep 0.2
done
[ -n "$URL" ] || { echo "FAIL 壳没起来"; cat "$WORK/ui.log"; exit 1; }
HOSTNAME_=$(printf '%s' "$URL" | sed 's#http://##; s#/?token=.*##')
JAR="$NWORK/cookies.txt"
sc() { curl -s --resolve "$HOSTNAME_:127.0.0.1" -b "$JAR" -c "$JAR" "$@"; }
expect "入口换 Cookie" "$(sc -D - -o /dev/null "http://$HOSTNAME_/?token=$(printf '%s' "$URL" | sed 's/.*token=//')")" 'Set-Cookie: lumen_ui='
SHELL_INFO=$(sc "http://$HOSTNAME_/api/shell")
expect "壳直接是登录态（凭据只有一份）" "$SHELL_INFO" "\"host\":\"$BASE\""
expect "壳知道后台采集在跑" "$SHELL_INFO" '"watchRunning":true'
expect "壳的状态页确认已登录成员" "$(sc "http://$HOSTNAME_/api/status")" '"username":"member"'
THROUGH=$(sc "http://$HOSTNAME_/api/transcripts" | python -c 'import json,sys; print(len(json.load(sys.stdin).get("transcripts",[])))')
expect_eq "经壳的代理能看到采集上来的会话" "$THROUGH" "5"
OUT=$(sc -X POST -H 'Content-Type: application/json' -d '{}' "http://$HOSTNAME_/api/shell/logout")
expect "注销成功（设备优先：吊销用户会话、清用户令牌，不停采集）" "$OUT" '"ok":true'
echo "PASS 桌面壳（登录态共享 / 经 Cookie 代理可见采集结果）"
# 设备优先模式退出不断采（shell.go handleShellLogout：不停止 watcher、保留 server.json
# 与 device_token）：给吊销与清令牌一点时间，之后壳的状态应是
# 「未登录 + 设备就绪 + 采集仍在跑」。
for _ in $(seq 1 30); do
  sc "http://$HOSTNAME_/api/shell" | grep -q '"loggedIn":false' && break
  sleep 0.5
done
SHELL_AFTER=$(sc "http://$HOSTNAME_/api/shell")
expect "壳报告已退出登录" "$SHELL_AFTER" '"loggedIn":false'
expect "设备身份保留且就绪" "$SHELL_AFTER" '"deviceReady":true'
expect "退出不断采：壳报告采集仍在运行" "$SHELL_AFTER" '"watchRunning":true'
expect "注销后服务端用户会话已吊销" "$(sc -o /dev/null -w '%{http_code}' "http://$HOSTNAME_/api/me")" "401"
expect "lumen status 也说未登录" "$("$WORK/lumen.exe" status 2>&1)" "未登录"
[ "$(cred_count)" = "0" ] || { echo "FAIL 注销后系统凭据库里还有用户令牌条目"; exit 1; }
cmdkey_ /list 2>/dev/null | grep -a -q "lumen-device:$BASE" || { echo "FAIL 设备优先注销后设备令牌应保留在凭据库"; exit 1; }
grep -q "\"host\": \"$BASE\"" "$WORK/cfg/server.json" || grep -q "\"host\":\"$BASE\"" "$WORK/cfg/server.json" || { echo "FAIL 设备优先注销后 server.json 的 host 应保留：$(cat "$WORK/cfg/server.json")"; exit 1; }
echo "PASS 注销链（设备优先：吊销用户会话、清用户令牌；设备身份、server.json 与采集保留）"

# ---- M) 管理员设置查看时间：普通用户只看得到该时间之后活跃的会话 ----
MEMBER_TOKEN=$(curl -s -X POST "$BASE/api/auth/password/login" -H 'Content-Type: application/json' \
  -d '{"username":"member","password":"Member123"}' | sed 's/.*"token":"\([^"]*\)".*/\1/')
[[ "$MEMBER_TOKEN" =~ ^[0-9a-f]{64}$ ]] || { echo "FAIL member 重新登录：$MEMBER_TOKEN"; exit 1; }
expect_eq "未设置查看时间时 member 看到全部" "$(count_sessions "$MEMBER_TOKEN")" "5"
NOW_MS_=$(python -c 'import time; print(int(time.time() * 1000))')
expect "member 不能设置查看时间" "$(api "$MEMBER_TOKEN" PUT /api/admin/visibility-window "{\"sinceMs\":$NOW_MS_}")" '"error":"forbidden"'
expect "admin 设置查看时间" "$(api "$ADMIN_TOKEN" PUT /api/admin/visibility-window "{\"sinceMs\":$NOW_MS_}")" '"ok":true'
WINDOW=$(api "$ADMIN_TOKEN" GET /api/admin/visibility-window)
expect "设置已保存并带影响面" "$WINDOW" "\"sinceMs\":$NOW_MS_"
expect "当前设置下可见 0 条" "$(printf '%s' "$WINDOW" | python -c 'import json,sys; print(json.load(sys.stdin)["visibleSessions"])')" "0"
expect_eq "设置后 member 只看到 0 条" "$(count_sessions "$MEMBER_TOKEN")" "0"
EXPECT_ME=$(api "$MEMBER_TOKEN" GET /api/me | python -c 'import json,sys; print(json.load(sys.stdin)["visibilitySince"])')
expect_eq "member 的 /api/me 带查看范围" "$EXPECT_ME" "$NOW_MS_"
expect_eq "admin 不受查看时间限制" "$(count_sessions "$ADMIN_TOKEN")" "5"
expect "清除查看时间" "$(api "$ADMIN_TOKEN" PUT /api/admin/visibility-window '{"sinceMs":null}')" '"ok":true'
expect_eq "清除后 member 恢复全部可见" "$(count_sessions "$MEMBER_TOKEN")" "5"
echo "PASS 管理员查看时间（普通用户只看得到之后活跃的会话，admin 不受限）"

# ---- N) 统计页（AI 使用观察）：成员行全量、下钻受限、返工与停滞两条线索 ----
# 三个接口共用一套范围校验（设计 2026-12-10 usage-stats §5、§8）。设备优先模式下采集
# 在 L 段注销后仍在跑，但它不会生成新会话文件；N 段的会话不经采集、直接传给服务端。
# 顺序有讲究：先把任务标成已完成，再传一条新会话并挂上去——它开始于
# 完成之后，才构成「完成后又开了会话」。
post_transcript() { # post_transcript <token> <会话id> <开始时间（毫秒）>：不经采集，直接传一条会话
  python - "$2" "$3" "$CWD_J" > "$WORK/ingest.json" <<'PY'
import datetime, json, sys
ts = datetime.datetime.fromtimestamp(int(sys.argv[2]) / 1000, datetime.timezone.utc).isoformat(timespec="milliseconds").replace("+00:00", "Z")
msg = lambda kind, **kw: dict(type=kind, timestamp=ts, **kw)
print(json.dumps({"v": 1, "id": sys.argv[1], "source": "codex", "timestamp": ts, "cwd": sys.argv[3],
    "tokenUsage": {"inputTokens": 10, "cachedInputTokens": 0, "outputTokens": 5, "reasoningOutputTokens": 0, "totalTokens": 15},
    "messageCount": 5, "toolCount": 1, "userMessageCount": 1,
    "messages": [msg("user", text="hi"), msg("compaction-summary", text="上下文已压缩"), msg("tool-call", toolName="bash"),
                 msg("compaction-summary", text="又压缩了一次"), msg("agent", text="ok")]}))
PY
  # unifiedTranscript 用 <文件 而不是 @文件：前者是普通表单字段，后者是文件 part，服务端读不到。
  curl -s -X POST "$BASE/api/ingest" -H "Authorization: Bearer $1" \
    -F "sha256=$(python -c 'import hashlib,sys; print(hashlib.sha256(open(sys.argv[1], "rb").read()).hexdigest())' "$NWORK/ingest.json")" \
    -F "unifiedTranscript=<$NWORK/ingest.json" > /dev/null
}
MID_=$(api "$MEMBER_TOKEN" GET /api/me | python -c 'import json,sys; print(json.load(sys.stdin)["user"]["id"])')
expect "任务指定处理人并标成已完成" "$(api "$MEMBER_TOKEN" PATCH "/api/tasks/$TASK" "{\"assigneeId\":\"$MID_\",\"status\":\"done\"}")" '"status":"done"'
# 新会话的「开始时间」取服务端的时钟（响应头 Date，整秒），不取本机时钟：发行验收时服务端在
# 另一台机器上，两边差几秒，这条会话就可能排不到「完成」之后。先睡 1 秒再取，保证它晚于完成时间。
sleep 1
SRV_MS_=$(curl -s -D - -o /dev/null "$BASE/api/me" | python -c 'import email.utils, sys; print(int(email.utils.parsedate_to_datetime(next(l for l in sys.stdin if l.lower().startswith("date:")).split(":", 1)[1].strip()).timestamp() * 1000))')
post_transcript "$MEMBER_TOKEN" "fp-session-6" "$SRV_MS_"
expect_eq "直接传上来的第 6 条会话" "$(count_sessions "$MEMBER_TOKEN")" "6"
SID_6=$(api "$MEMBER_TOKEN" GET "/api/transcripts?project=$PID_" | python -c 'import json,sys; d=json.load(sys.stdin); print(next((t["id"] for t in d["transcripts"] if t["transcriptId"]=="fp-session-6"), ""))')
[ -n "$SID_6" ] || { echo "FAIL 项目会话里找不到 fp-session-6"; exit 1; }
expect "完成之后开始的会话挂到任务上" "$(api "$MEMBER_TOKEN" POST "/api/tasks/$TASK/sessions" "{\"transcriptId\":\"$SID_6\"}")" '"how":"manual"'

USAGE=$(api "$MEMBER_TOKEN" GET "/api/stats/usage?scope=project&project=$PID_&days=7")
python - "$USAGE" <<'PY' || { echo "FAIL 项目范围的统计不对：$USAGE"; exit 1; }
import json, sys
o = json.loads(sys.argv[1])
assert o["scope"] == "project" and o["days"] == 7, o
team = o["team"]
assert team["total"] == 1 and team["active"] == 1, team
row = team["rows"][0]
assert row["user"]["username"] == "member", row
assert row["sessions"] == 6 and row["compactedSessions"] == 1, row
assert row["foldersLinked"] == 1 and row["activeDays"] >= 1, row
assert row["tasksDone"] == 1 and row["tasksCreated"] == 1, row
t = o["tasks"]
assert t["done"] == 1 and t["linkedDone"] == 1 and t["sessionsPerDoneTask"] == 2, t
assert t["cycleMedianDays"] is not None, t
assert len(o["lengths"]) == 5 and len(o["toolsPerPrompt"]) == 4, o
assert len(o["trend"]["buckets"]) == 7, o["trend"]
PY
echo "PASS 项目范围的统计（成员行全量、任务汇总、直方图与趋势齐全）"

expect "完成后又开了会话" "$(api "$MEMBER_TOKEN" GET "/api/stats/usage/tasks?scope=project&project=$PID_&days=7&filter=reworked")" "\"id\":\"$TASK\""
expect "反复压缩过的会话（第 6 条压了 2 次）" "$(api "$MEMBER_TOKEN" GET "/api/stats/usage/sessions?scope=project&project=$PID_&days=7&view=compacted")" "\"id\":\"$SID_6\""
expect "停滞列表（刚改过的任务不算）" "$(api "$MEMBER_TOKEN" GET "/api/stats/usage/tasks?scope=project&project=$PID_&days=7&filter=stalled&idle=7")" '"total":0'
expect "完成的任务列表" "$(api "$MEMBER_TOKEN" GET "/api/stats/usage/tasks?scope=project&project=$PID_&days=7&filter=done")" '"total":1'
DRILL=$(api "$MEMBER_TOKEN" GET "/api/stats/usage/sessions?scope=project&project=$PID_&days=7&view=started&limit=2")
python - "$DRILL" <<'PY' || { echo "FAIL 会话下钻不对：$DRILL"; exit 1; }
import json, sys
d = json.loads(sys.argv[1])
assert d["total"] == 6 and d["hidden"] == 0 and len(d["sessions"]) == 2, d
assert d["sessions"][0]["username"] == "member", d
PY
echo "PASS 任务线索与会话下钻（返工 1 条、停滞 0 条、下钻 6 条）"

# §12 增补：趋势每格四个数（含 agent 累计工作时间）与按人筛选（user 只对 team/project 生效）。
USER_ID_=$(python -c 'import json,sys; print(json.loads(sys.argv[1])["team"]["rows"][0]["user"]["id"])' "$USAGE")
python - "$(api "$MEMBER_TOKEN" GET "/api/stats/usage?scope=project&project=$PID_&days=7&user=$USER_ID_")" <<'PY' || { echo "FAIL 按人筛选的统计不对"; exit 1; }
import json, sys
o = json.loads(sys.argv[1])
team = o["team"]
assert team["total"] == 1 and team["rows"][0]["user"]["username"] == "member", team
buckets = o["trend"]["buckets"]
assert len(buckets) == 7, o["trend"]
last = buckets[-1]
assert "activeSessions" in last and "workMs" in last, last
assert last["activeSessions"] >= 1, last  # 最近一天仍有会话活动
assert o["tasks"]["done"] == 1, o["tasks"]  # 任务汇总只看这个人负责的
PY
expect "me 范围忽略 user（仍返回本人数字）" "$(api "$MEMBER_TOKEN" GET "/api/stats/usage?scope=me&user=$USER_ID_&days=7")" '"scope":"me"'
echo "PASS 趋势四数与按人筛选（roster 不变、activeSessions/workMs 齐全）"

# 汇总全量、下钻受限：member2 不是成员时连项目都看不到（404）；普通成员选不了全站（403）；
# 加进来并升为项目管理员后，看得到成员行的数字，但看不到 member 的会话内容。
expect "圈外人看不到项目的统计" "$(api "$MEMBER2_TOKEN" GET "/api/stats/usage?scope=project&project=$PID_")" '"error":"not_found"'
expect "普通成员选不了全站" "$(api "$MEMBER2_TOKEN" GET "/api/stats/usage?scope=team")" '"error":"forbidden"'
expect "member2 进项目并成为项目管理员" "$(api "$MEMBER_TOKEN" POST "/api/projects/$PID_/members" '{"username":"member2","role":"admin"}')" '"username":"member2"'
python - "$(api "$MEMBER2_TOKEN" GET "/api/stats/usage?scope=project&project=$PID_&days=7")" <<'PY' || { echo "FAIL 第二个项目管理员看不到成员行"; exit 1; }
import json, sys
o = json.loads(sys.argv[1])
rows = {r["user"]["username"]: r for r in o["team"]["rows"]}
assert o["team"]["total"] == 2, o["team"]
assert rows["member"]["sessions"] == 6, rows
assert rows["member2"]["sessions"] == 0 and rows["member2"]["foldersLinked"] == 0, rows
PY
python - "$(api "$MEMBER2_TOKEN" GET "/api/stats/usage/sessions?scope=project&project=$PID_&days=7&view=started")" <<'PY' || { echo "FAIL 下钻受限不对"; exit 1; }
import json, sys
d = json.loads(sys.argv[1])
assert d["total"] == 0 and d["hidden"] == 6 and d["sessions"] == [], d
PY
echo "PASS 汇总全量、下钻受限（成员行 6 条会话；明细 0 行、另有 6 条无权查看）"

# 全站（站点管理员）与「我的」。
python - "$(api "$ADMIN_TOKEN" GET "/api/stats/usage?scope=team&days=30")" <<'PY' || { echo "FAIL 全站统计不对"; exit 1; }
import json, sys
o = json.loads(sys.argv[1])
assert o["scope"] == "team" and "me" not in o, o
rows = {r["user"]["username"]: r for r in o["team"]["rows"]}
assert o["team"]["total"] == 3 and o["team"]["active"] == 1, o["team"]
assert rows["member"]["sessions"] == 6 and rows["member"]["tasksDone"] == 1, rows
assert o["tasks"]["done"] == 1, o["tasks"]
PY
python - "$(api "$MEMBER_TOKEN" GET "/api/stats/usage")" <<'PY' || { echo "FAIL 我的统计不对"; exit 1; }
import json, sys
o = json.loads(sys.argv[1])
assert o["scope"] == "me" and o["days"] == 30 and "team" not in o, o
assert o["me"]["user"]["username"] == "member" and o["me"]["sessions"] == 6, o["me"]
PY
python - "$(api "$MEMBER_TOKEN" GET "/api/stats/usage/sessions?limit=1")" <<'PY' || { echo "FAIL 我的下钻不对"; exit 1; }
import json, sys
d = json.loads(sys.argv[1])
assert d["total"] == 6 and len(d["sessions"]) == 1 and "username" not in d["sessions"][0], d
PY
expect "参数校验" "$(api "$MEMBER_TOKEN" GET "/api/stats/usage?days=0")" '"error":"bad_request"'
expect "按创建人筛必须带 user" "$(api "$MEMBER_TOKEN" GET "/api/stats/usage/tasks?filter=created")" '"error":"bad_request"'
echo "PASS 全站与我的（缺省范围、缺省天数、下钻不报归属人）"

echo ok
