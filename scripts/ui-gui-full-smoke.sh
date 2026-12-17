#!/usr/bin/env bash
# 桌面 GUI 全业务冒烟（设计 2026-12-05-lumen-desktop-shell-design.md）：在真实的
# Wails 桌面窗口里，用界面把 lumen 的业务功能走一遍——登录（含失败口径）、会话
# 列表与详情、项目 / 看板 / 任务 / 评论 / 附件上传 / 状态流转 / 简报、共享库
#（开启分享 → 设备打包 → 草稿 → 发布）、设备页、本机页（对账装/卸 + hook 装/卸，
# 文件系统断言）、管理（建用户 + ACL 矩阵授权）、双账号权限走查、注销（先自动
# 停后台采集，再退出）。每步截图到工作目录 shots/gui/。
#
# 用法：bash ui-gui-full-smoke.sh <lumen 仓库目录> <工作目录>
# 全部数据都在工作目录里（USERPROFILE / HOME / LUMEN_CONFIG_DIR / LOCALAPPDATA /
# APPDATA / 单例锁端口显式隔离）；登录会往系统凭据库写用户令牌条目（条目名带测试
# 端口，注销删除，收尾兜底删）；设备优先模式下设备令牌条目（lumen-device:<host>）
# 注销后保留，收尾兜底删）。`lumen login` 不在本脚本里跑（凭据经 LUMEN_TOKEN +
# server.json 给 watcher，管理员身份），桌面窗口里的登录走壳内登录。
# 端口：PORT（服务端，默认 3997）。末行输出 ok = 通过。
set -euo pipefail
source "$(dirname "${BASH_SOURCE[0]}")/lib/smoke-bin.sh" # 发行包验收：LUMEN_PREBUILT / LUMEN_SERVER_URL

REPO="${1:?用法：bash ui-gui-full-smoke.sh <lumen 仓库目录> <工作目录>}"
WORK="${2:?用法：bash ui-gui-full-smoke.sh <lumen 仓库目录> <工作目录>}"
PORT="${PORT:-3997}"
WATCH_PORT="${WATCH_PORT:-49877}"
CDP_PORT="${UI_CDP_PORT:-9383}"
case "$WORK" in /|[A-Za-z]:|[A-Za-z]:/|[A-Za-z]:\\) echo "工作目录不能是根目录：$WORK"; exit 2;; esac
export PATH="$PATH:/c/Program Files/Go/bin:$USERPROFILE/.bun/bin"
NWORK="$(cygpath -m "$WORK" 2>/dev/null || echo "$WORK")"
# 真实环境位置：wails 窗口与 WebView2 需要真实的 LOCALAPPDATA / HOME。
REAL_UP="$USERPROFILE" REAL_HOME="$HOME"

kill_work_procs() {
  powershell -NoProfile -Command "Get-CimInstance Win32_Process | Where-Object { \$_.Name -match '^(chrome|msedge|msedgewebview2|lumen)\\.exe$' -and \$_.CommandLine -and \$_.CommandLine.Contains('$NWORK') } | ForEach-Object { Stop-Process -Id \$_.ProcessId -Force -ErrorAction SilentlyContinue }" >/dev/null 2>&1 || true
}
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
mkdir -p "$WORK/data" "$WORK/cfg" "$WORK/lad" "$WORK/rad" "$WORK/home/.claude" "$WORK/home/.codex" "$WORK/home/.cursor"
cd "$REPO"

cleanup() {
  [ -n "${WATCH_PID:-}" ] && kill "$WATCH_PID" 2>/dev/null || true
  [ -n "${SERVER_PID:-}" ] && kill "$SERVER_PID" 2>/dev/null || true
  kill_work_procs
  cmdkey_ "/delete:lumen:$BASE" >/dev/null 2>&1 || true
  cmdkey_ "/delete:lumen-device:$BASE" >/dev/null 2>&1 || true
}
trap cleanup EXIT

expect() { case "$2" in *"$3"*) ;; *) echo "FAIL $1——期望包含 [$3]，得到：${2:0:400}"; exit 1;; esac; }
cmdkey_() { MSYS2_ARG_CONV_EXCL='*' cmdkey "$@"; }
api() {
  local tok="$1"; shift
  local method="$1" path="$2" body="${3:-}"
  if [ -n "$body" ]; then
    curl -s -X "$method" "$BASE$path" -H "Authorization: Bearer $tok" -H 'Content-Type: application/json' -d "$body"
  else
    curl -s -X "$method" "$BASE$path" -H "Authorization: Bearer $tok"
  fi
}

# ---- 1) 构建（先于隔离导出）与隔离的服务端 ----
# 前端产物只在非发行包验收时构建（那时才 go build）；顺序不能变：先 build web，再
# 编二进制（嵌的是同一份产物），编完立刻还原占位页。LUMEN_PREBUILT 时前端已经
# 嵌在包里的二进制内。
if [ -z "${LUMEN_PREBUILT:-}" ]; then
  (cd web && bun run build >/dev/null 2>&1) || { echo "FAIL web 构建失败"; exit 1; }
fi
build_bin "$WORK/lumen.exe" ./cmd/lumen
build_bin "$WORK/lumen-wails.exe" ./cmd/lumen -tags wails
if [ -z "${LUMEN_PREBUILT:-}" ]; then git checkout -- internal/webdist/dist/index.html; fi
# LUMEN_SERVER_URL：用外面起好的服务端（发行包验收的 Linux 服务端），管理员须已按
# Admin:AdminPass1 预置——下面的登录就是对它的断言。
BASE="${LUMEN_SERVER_URL:-http://127.0.0.1:$PORT}"
# 开头先清自己条目的两类残留（用户 + 设备）：上次失败的运行留下的设备令牌会让
# watcher 捡起来直接用，对新起的服务端 401（自动 enroll 只在令牌缺失时触发）。
cmdkey_ "/delete:lumen:$BASE" >/dev/null 2>&1 || true
cmdkey_ "/delete:lumen-device:$BASE" >/dev/null 2>&1 || true
if [ -z "${LUMEN_SERVER_URL:-}" ]; then
  build_bin "$WORK/lumen-server.exe" ./cmd/lumen-server
  LUMEN_SECRET=smoke LUMEN_DATA="$WORK/data" "$WORK/lumen-server.exe" -addr "127.0.0.1:$PORT" \
    -seed-admin Admin:AdminPass1 > "$WORK/server.log" 2>&1
  LUMEN_SECRET=smoke LUMEN_DATA="$WORK/data" "$WORK/lumen-server.exe" -addr "127.0.0.1:$PORT" \
    >> "$WORK/server.log" 2>&1 &
  SERVER_PID=$!
else
  : > "$WORK/server.log" # 失败提示会打印它；外面起的服务端没有本地日志
fi
for _ in $(seq 1 50); do curl -s -o /dev/null "$BASE/api/me" && break; sleep 0.2; done
ADMIN_TOKEN=$(curl -s -X POST "$BASE/api/auth/password/login" -H 'Content-Type: application/json' \
  -d '{"username":"Admin","password":"AdminPass1"}' | sed 's/.*"token":"\([^"]*\)".*/\1/')
[[ "$ADMIN_TOKEN" =~ ^[0-9a-f]{64}$ ]] || { echo "FAIL admin 登录"; cat "$WORK/server.log"; exit 1; }
api "$ADMIN_TOKEN" POST /api/admin/users "$(printf '{"username":"member","password":"Member123"}')" > /dev/null
echo "PASS 服务端 + admin + member"

# ---- 2) 假环境：两家的 agent 目录 + skill 清单 + 本地 bare origin + 一条会话 ----
mkdir -p "$WORK/home/.claude/skills/greet" "$WORK/home/.codex/skills/codex-only"
printf -- '---\nname: greet\ndescription: GUI 冒烟 skill\n---\nsay hi\n' > "$WORK/home/.claude/skills/greet/SKILL.md"
printf -- '---\nname: codex-only\ndescription: 只在 Codex 目录\n---\nhi\n' > "$WORK/home/.codex/skills/codex-only/SKILL.md"
ORIGIN="$WORK/origin.git"
git init --bare -b main "$ORIGIN" >/dev/null
# origin 里得有内容（skills/teamskill 布局）：对账从这里装 teamskill。名字故意与
# 共享清单用的 greet 不同——假家目录里已有一个真实的 .claude/skills/greet（给清单
# 扫描用），对账装同名 skill 会撞冲突检查（产品行为正确，夹具别自己撞）。
git clone -q "$ORIGIN" "$WORK/seed"
mkdir -p "$WORK/seed/skills/teamskill"
printf -- '---\nname: teamskill\ndescription: 对账装进来的 skill\n---\nteam hi\n' > "$WORK/seed/skills/teamskill/SKILL.md"
git -C "$WORK/seed" add -A
git -C "$WORK/seed" -c user.name=smoke -c user.email=smoke@example.com commit -q -m "seed layout"
git -C "$WORK/seed" push -q origin main

REPODIR="$WORK/repo"; mkdir -p "$REPODIR/.git"
printf '[remote "origin"]\n\turl = https://github.com/team/repo.git\n' > "$REPODIR/.git/config"
mkdir -p "$WORK/home/.codex/sessions/2026/12/06"
python - "$REPO/internal/transcript/testdata/codex-crud.jsonl" \
  "$WORK/home/.codex/sessions/2026/12/06/rollout-gui.jsonl" "gui-session-1" "$NWORK/repo" <<'PY'
import json, pathlib, sys
src, dst, sess_id, cwd = sys.argv[1], sys.argv[2], sys.argv[3], sys.argv[4]
out = []
for line in pathlib.Path(src).read_text(encoding="utf-8").splitlines():
    d = json.loads(line)
    p = d.get("payload", {})
    if p.get("cwd"):
        p["cwd"] = cwd
    if isinstance(p.get("git"), dict):
        p["git"]["repository_url"] = "https://github.com/team/repo.git"
    if d.get("type") == "session_meta":
        p["id"] = sess_id
    out.append(json.dumps(d, ensure_ascii=False))
pathlib.Path(dst).write_text("\n".join(out) + "\n", encoding="utf-8")
PY

# ---- 3) 后台采集以 admin 身份跑（凭据走 LUMEN_TOKEN + server.json，不碰凭据库）----
export USERPROFILE="$WORK/home" HOME="$WORK/home" LUMEN_CONFIG_DIR="$WORK/cfg"
export LOCALAPPDATA="$WORK/lad" APPDATA="$WORK/rad" LUMEN_SINGLETON_PORT="$WATCH_PORT"
printf '{"host":"%s"}' "$BASE" > "$WORK/cfg/server.json"
LUMEN_TOKEN="$ADMIN_TOKEN" "$WORK/lumen.exe" watch --interval 2s > "$WORK/watch.log" 2>&1 &
WATCH_PID=$!
COUNT=""
for _ in $(seq 1 60); do
  COUNT=$(api "$ADMIN_TOKEN" GET /api/transcripts | python -c 'import json,sys; print(len(json.load(sys.stdin).get("transcripts",[])))' 2>/dev/null || echo 0)
  [ "$COUNT" -ge 1 ] && break
  sleep 1
done
[ "${COUNT:-0}" -ge 1 ] || { echo "FAIL 会话没被采集上来"; tail -5 "$WORK/watch.log"; exit 1; }
echo "PASS 后台采集就位（会话 ≥1，设备/清单循环已启动）"

# ---- 4) 真实桌面窗口 + GUI 全业务走查 ----
UI_E2E_TIMEOUT_MS=900000 UI_CDP_PORT="$CDP_PORT" bun scripts/ui-gui-full-e2e.ts \
  "$NWORK/lumen-wails.exe" "$BASE" Admin AdminPass1 member Member123 "$NWORK" \
  || { echo "FAIL 桌面 GUI 全业务 e2e"; exit 1; }

# ---- 5) 收尾断言：凭据库里没有测试条目（e2e 结束前 member 已退出）----
sleep 1
[ "$(cmdkey_ /list 2>/dev/null | grep -a -c "lumen:$BASE")" = "0" ] || { echo "FAIL 系统凭据库残留测试条目"; exit 1; }

echo ok
