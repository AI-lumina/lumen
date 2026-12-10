#!/usr/bin/env bash
# 协作 C1「后端」的进程级冒烟：起一个真实的 lumen-server，用 curl 走一遍最小闭环。
#
# 用法：bash collab-c1-smoke.sh <lumen 仓库目录> <工作目录>
# 全部数据都在工作目录里。只起服务端，不起 watcher 与客户端，不读任何家目录，不碰 OS keyring。
# 不影响别的 lumen-server（端口用 PORT，默认 3981）。末行输出 ok = 通过。
set -euo pipefail
source "$(dirname "${BASH_SOURCE[0]}")/lib/smoke-bin.sh" # LUMEN_PREBUILT：发行包验收时拷包里的二进制

REPO="${1:?用法：bash collab-c1-smoke.sh <lumen 仓库目录> <工作目录>}"
WORK="${2:?用法：bash collab-c1-smoke.sh <lumen 仓库目录> <工作目录>}"
PORT="${PORT:-3981}"
# / 与各盘符根（C:、C:/、C:\）都不能当工作目录——后面有 rm -rf "$WORK"。
case "$WORK" in /|[A-Za-z]:|[A-Za-z]:/|[A-Za-z]:\\) echo "工作目录不能是根目录：$WORK"; exit 2;; esac
export PATH="$PATH:/c/Program Files/Go/bin"

rm -rf "$WORK"
mkdir -p "$WORK/data"
# curl 是原生程序，读不了 msys 的 /tmp 这类虚拟路径：给它的文件路径用 Windows 写法。
NWORK="$(cygpath -m "$WORK" 2>/dev/null || echo "$WORK")"
cd "$REPO"
build_bin "$WORK/lumen-server.exe" ./cmd/lumen-server

# 起服务端。users 表是空的，预置的管理员就是 admin。
LUMEN_SECRET=smoke LUMEN_DATA="$WORK/data" "$WORK/lumen-server.exe" -addr "127.0.0.1:$PORT" \
  -seed-admin smoke:smoke1234 > "$WORK/server.log" 2>&1
LUMEN_SECRET=smoke LUMEN_DATA="$WORK/data" "$WORK/lumen-server.exe" -addr "127.0.0.1:$PORT" \
  >> "$WORK/server.log" 2>&1 &
SERVER_PID=$!
trap 'kill "$SERVER_PID" 2>/dev/null || true' EXIT
BASE="http://127.0.0.1:$PORT"
for _ in $(seq 1 50); do
  curl -s -o /dev/null "$BASE/api/me" && break
  sleep 0.2
done

TOKEN=$(curl -s -X POST "$BASE/api/auth/password/login" -H 'Content-Type: application/json' \
  -d '{"username":"smoke","password":"smoke1234"}' | sed 's/.*"token":"\([^"]*\)".*/\1/')
# 必须真的是一个 token：出错时接口返回的是 {"error":"..."}，不校验就会把它当 token 用。
[[ "$TOKEN" =~ ^[0-9a-f]{64}$ ]] || { echo "没拿到 token，得到：$TOKEN"; cat "$WORK/server.log"; exit 1; }

api() { # api <method> <path> [json body]
  if [ -n "${3:-}" ]; then
    curl -s -X "$1" "$BASE$2" -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' -d "$3"
  else
    curl -s -X "$1" "$BASE$2" -H "Authorization: Bearer $TOKEN"
  fi
}
expect() { # expect <说明> <实际> <应当包含的子串>
  case "$2" in
    *"$3"*) ;;
    *) echo "FAIL：$1——期望包含 $3，得到：$2"; exit 1;;
  esac
}
# 响应里第一个 "id"（成员与创建者的 id 排在它后面）。
hex_id() { grep -o '"id":"[0-9a-f]*"' | head -n1 | cut -d'"' -f4; }

# 建项目 → 挂仓库 → 建任务。站点 admin 自己建的项目，它同时是项目管理员与成员。
PID_=$(api POST /api/projects '{"name":"smoke project","goal":"smoke goal"}' | hex_id)
[ -n "$PID_" ] || { echo "建项目失败"; cat "$WORK/server.log"; exit 1; }
expect "仓库归一化" "$(api POST "/api/projects/$PID_/repos" '{"repo":"https://github.com/Example/Repo.git"}')" \
  '"repo":"github.com/example/repo"'
TASK=$(api POST "/api/projects/$PID_/tasks" \
  '{"title":"smoke task","acceptance":"it works","deliverables":[{"path":"out/report.md","note":"the report"}]}' \
  | grep -o '"id":"T-[0-9]*"' | head -n1 | cut -d'"' -f4)
expect "任务号" "$TASK" "T-1"
expect "简报首行" "$(api GET "/api/tasks/$TASK/brief")" '\n项目：smoke project'
expect "流转" "$(api PATCH "/api/tasks/$TASK" '{"status":"doing"}')" '"status":"doing"'

# 附件：干净的收下，带密钥的拒绝。
printf 'clean notes\n' > "$WORK/notes.txt"
printf 'api_key = "sk-ant-abcdefghijklmnopqrst"\n' > "$WORK/secret.txt"
expect "上传附件" "$(curl -s -X POST "$BASE/api/tasks/$TASK/attachments" \
  -H "Authorization: Bearer $TOKEN" -F "file=@$NWORK/notes.txt")" '"name":"notes.txt"'
expect "带密钥的附件被拒" "$(curl -s -X POST "$BASE/api/tasks/$TASK/attachments" \
  -H "Authorization: Bearer $TOKEN" -F "file=@$NWORK/secret.txt")" 'attachment_rejected'

# 带任务标记的会话经 ingest 入库，但不再自动挂上任务；成员把会话所在的目录关联到项目后
# （会话归属项目），再手工挂上去。
printf '%s' '{"v":1,"id":"smoke-session","source":"claude-code","timestamp":"2026-12-03T10:00:00Z",'\
'"cwd":"~/code/smoke",'\
'"messageCount":1,"userMessageCount":1,"tokenUsage":{"inputTokens":0,"cachedInputTokens":0,'\
'"outputTokens":0,"reasoningOutputTokens":0,"totalTokens":0},'\
'"messages":[{"type":"user","text":"[lumen-task:T-1] do the smoke task"}]}' > "$WORK/transcript.json"
SHA=$(sha256sum "$WORK/transcript.json" | cut -d' ' -f1)
curl -s -o /dev/null -X POST "$BASE/api/ingest" -H "Authorization: Bearer $TOKEN" \
  -F "sha256=$SHA" -F "unifiedTranscript=<$NWORK/transcript.json"
expect "任务标记不再自动关联" "$(api GET "/api/tasks/$TASK/sessions")" '"sessions":[]'
expect "目录关联到项目" "$(api POST "/api/projects/$PID_/folders" '{"folder":"~/code/smoke"}')" '"folder":"~/code/smoke"'
SID_=$(api GET "/api/transcripts?project=$PID_" | hex_id)
[ -n "$SID_" ] || { echo "会话没有归属项目"; cat "$WORK/server.log"; exit 1; }
expect "手工挂到任务" "$(api POST "/api/tasks/$TASK/sessions" "{\"transcriptId\":\"$SID_\"}")" '"how":"manual"'
expect "动态" "$(api GET "/api/events?project=$PID_")" 'task_session_linked'
expect "简报首行是任务号" "$(api GET "/api/tasks/$TASK/brief")" 'T-1 smoke task'

echo ok
