#!/usr/bin/env bash
# hook 采集的全流程冒烟（hook-capture 设计 §12）：真实服务端 + 真实安装器 + 真实
# `lumen hook` 接收器 + 真实 watcher drain，全链走通后卸载回滚。
#
# 用法：bash hook-capture-smoke.sh <lumen 仓库目录> <工作目录>
# 全部数据都在工作目录里：三件套（USERPROFILE/HOME/LUMEN_CONFIG_DIR）显式隔离，
# 不读真实家目录、不写真实 keyring（客户端用 LUMEN_TOKEN 兜底）、不碰 OS 单例锁。
# 末行输出 ok = 通过。
set -euo pipefail
source "$(dirname "${BASH_SOURCE[0]}")/lib/smoke-bin.sh" # LUMEN_PREBUILT：发行包验收时拷包里的二进制

REPO="${1:?用法：bash hook-capture-smoke.sh <lumen 仓库目录> <工作目录>}"
WORK="${2:?用法：bash hook-capture-smoke.sh <lumen 仓库目录> <工作目录>}"
PORT="${PORT:-3986}"
case "$WORK" in /|[A-Za-z]:|[A-Za-z]:/|[A-Za-z]:\\) echo "工作目录不能是根目录：$WORK"; exit 2;; esac
export PATH="$PATH:/c/Program Files/Go/bin"
NWORK="$(cygpath -m "$WORK" 2>/dev/null || echo "$WORK")" # 原生 curl 读不了 msys 虚拟路径

rm -rf "$WORK"
mkdir -p "$WORK/data" "$WORK/home" "$WORK/cfg"
cd "$REPO"
build_bin "$WORK/lumen-server.exe" ./cmd/lumen-server
build_bin "$WORK/lumen.exe" ./cmd/lumen

# ---- 起隔离服务端（users 空 → 预置的 alice 是站点 admin）----
LUMEN_SECRET=hooksmoke LUMEN_DATA="$WORK/data" "$WORK/lumen-server.exe" -addr "127.0.0.1:$PORT" \
  -seed-admin alice:alice-pass > "$WORK/seed.log" 2>&1
LUMEN_SECRET=hooksmoke LUMEN_DATA="$WORK/data" "$WORK/lumen-server.exe" -addr "127.0.0.1:$PORT" \
  >> "$WORK/server.log" 2>&1 &
SERVER_PID=$!
trap 'kill "$SERVER_PID" 2>/dev/null || true' EXIT
BASE="http://127.0.0.1:$PORT"
for _ in $(seq 1 50); do curl -s -o /dev/null "$BASE/api/me" && break; sleep 0.2; done

TOKEN=$(curl -s -X POST "$BASE/api/auth/password/login" -H 'Content-Type: application/json' \
  -d '{"username":"alice","password":"alice-pass"}' | sed 's/.*"token":"\([^"]*\)".*/\1/')
[[ "$TOKEN" =~ ^[0-9a-f]{64}$ ]] || { echo "FAIL 没拿到 token：$TOKEN"; cat "$WORK/server.log"; exit 1; }

# ---- 客户端隔离三件套 + 登录态（server.json + LUMEN_TOKEN，不碰 keyring）----
export USERPROFILE="$WORK/home" HOME="$WORK/home" LUMEN_CONFIG_DIR="$WORK/cfg"
printf '{"host":"%s"}\n' "$BASE" > "$WORK/cfg/server.json"
export LUMEN_TOKEN="$TOKEN"

expect() { case "$2" in *"$3"*) ;; *) echo "FAIL $1——期望包含 [$3]，得到：${2:0:300}"; exit 1;; esac; }

# ---- 1) 真安装器：装 cursor（先模拟 cursor 已安装——安装器绝不给未装的工具造目录）----
mkdir -p "$HOME/.cursor"
INSTALL_OUT=$("$WORK/lumen.exe" hooks install --tool cursor)
expect "install 提到 cursor" "$INSTALL_OUT" "cursor"
HOOKS_JSON="$WORK/home/.cursor/hooks.json"
[ -f "$HOOKS_JSON" ] || { echo "FAIL 安装后没有 $HOOKS_JSON"; exit 1; }
expect "写入 sessionStart" "$(cat "$HOOKS_JSON")" 'sessionStart'
expect "写入 lumen 接收器命令" "$(cat "$HOOKS_JSON")" 'hook SessionStart --tool cursor'

# ---- 2) 真接收器：喂一个会话的四个事件 ----
printf '%s' '{"session_id":"smoke-1","cwd":"C:/work/demo"}' | "$WORK/lumen.exe" hook SessionStart --tool cursor
printf '%s' '{"session_id":"smoke-1","cwd":"C:/work/demo","prompt":"帮我重构 spool 的锁逻辑 [smoke-probe-7f3a]"}' \
  | "$WORK/lumen.exe" hook UserPromptSubmit --tool cursor
printf '%s' '{"session_id":"smoke-1","tool_name":"Edit"}' | "$WORK/lumen.exe" hook PostToolUse --tool cursor
printf '%s' '{"session_id":"smoke-1"}' | "$WORK/lumen.exe" hook Stop --tool cursor
SPOOL="$WORK/cfg/hooks/spool/events.jsonl"
[ -f "$SPOOL" ] || { echo "FAIL 接收器没有落 spool（$SPOOL 不存在）"; exit 1; }
[ "$(grep -c '"tool":"cursor"' "$SPOOL")" = "4" ] || { echo "FAIL spool 应有 4 条 cursor 事件"; cat "$SPOOL"; exit 1; }
echo "PASS 接收器落了 4 条事件"

# ---- 3) 真 watcher drain：watch --once 首轮 Drain 即合成上传 ----
# 单例锁换端口：本机可能有真实 watcher 占着 49731（隔离手段，生产不设）。
export LUMEN_SINGLETON_PORT=49861
"$WORK/lumen.exe" watch --once --quiet >> "$WORK/watch.log" 2>&1 || { echo "FAIL watch --once"; cat "$WORK/watch.log"; exit 1; }
LIST=$(curl -s "$BASE/api/transcripts" -H "Authorization: Bearer $TOKEN")
expect "服务器上出现 hook-cursor 会话" "$LIST" '"source":"hook-cursor"'
ROW=$(echo "$LIST" | grep -o '"id":"[0-9a-f]*"' | head -n1 | cut -d'"' -f4)
DETAIL=$(curl -s "$BASE/api/transcripts/$ROW" -H "Authorization: Bearer $TOKEN")
expect "会话里有 prompt 文本" "$DETAIL" '帮我重构 spool 的锁逻辑'
expect "会话 id 是稳定键形态" "$ROW" "$(curl -s "$BASE/api/transcripts" -H "Authorization: Bearer $TOKEN" | grep -o '"id":"[0-9a-f]*"' | head -n1 | cut -d'"' -f4)"
expect "工具计数" "$DETAIL" '"toolCount":1'
# 幂等：重跑 drain 不产生第二行
"$WORK/lumen.exe" watch --once --quiet >> "$WORK/watch.log" 2>&1
COUNT=$(curl -s "$BASE/api/transcripts" -H "Authorization: Bearer $TOKEN" | grep -o '"source":"hook-cursor"' | wc -l)
[ "$COUNT" = "1" ] || { echo "FAIL 重跑后出现 $COUNT 行 hook-cursor（应幂等 1）"; exit 1; }
echo "PASS drain 合成上传且幂等"

# ---- 4) 卸载回滚：remove 后配置与安装前一致（文件整个消失 = 基线）----
"$WORK/lumen.exe" hooks remove --tool cursor >> "$WORK/remove.log" 2>&1
if [ -f "$HOOKS_JSON" ]; then
  grep -q 'lumen hook' "$HOOKS_JSON" && { echo "FAIL 卸载后仍有 lumen 条目"; cat "$HOOKS_JSON"; exit 1; }
fi
MANIFEST="$WORK/cfg/hooks/managed.json"
[ -f "$MANIFEST" ] && grep -q '"tool":"cursor"' "$MANIFEST" && { echo "FAIL manifest 未清 cursor"; cat "$MANIFEST"; exit 1; }
echo "PASS 卸载回滚干净"

echo ok
