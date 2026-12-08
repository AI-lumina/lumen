#!/usr/bin/env bash
# lumen mcp 的进程级冒烟（协作设计 §14）：起一个真实的 lumen-server，把真实的
# lumen.exe 作为 MCP server 子进程拉起，走一遍 initialize → tools/list →
# task_list/task_get/task_update/task_comment/task_attach → install --print。
#
# 用法：bash mcp-smoke.sh <lumen 仓库目录> <工作目录>
# 全部数据都在工作目录里：登录态走 LUMEN_CONFIG_DIR + LUMEN_TOKEN，不碰 OS
# keyring、不碰真实家目录（install 只跑 --print，不写任何配置）。
# 端口用 PORT（默认 3983）。末行输出 ok = 通过。
set -euo pipefail
source "$(dirname "${BASH_SOURCE[0]}")/lib/smoke-bin.sh" # LUMEN_PREBUILT：发行包验收时拷包里的二进制

REPO="${1:?用法：bash mcp-smoke.sh <lumen 仓库目录> <工作目录>}"
WORK="${2:?用法：bash mcp-smoke.sh <lumen 仓库目录> <工作目录>}"
PORT="${PORT:-3983}"
# / 与各盘符根都不能当工作目录——后面有 rm -rf "$WORK"。
case "$WORK" in /|[A-Za-z]:|[A-Za-z]:/|[A-Za-z]:\\) echo "工作目录不能是根目录：$WORK"; exit 2;; esac
export PATH="$PATH:/c/Program Files/Go/bin"

rm -rf "$WORK"
mkdir -p "$WORK/data" "$WORK/cfg"
# curl 是原生程序，读不了 msys 的 /tmp 这类虚拟路径：文件路径给 Windows 写法。
NWORK="$(cygpath -m "$WORK" 2>/dev/null || echo "$WORK")"
cd "$REPO"
build_bin "$WORK/lumen-server.exe" ./cmd/lumen-server
build_bin "$WORK/lumen.exe" ./cmd/lumen

# 起服务端。users 表是空的，预置的管理员就是 admin。
LUMEN_SECRET=smoke LUMEN_DATA="$WORK/data" "$WORK/lumen-server.exe" -addr "127.0.0.1:$PORT" \
  -seed-admin smoke:smoke1234 > "$WORK/server.log" 2>&1
LUMEN_SECRET=smoke LUMEN_DATA="$WORK/data" "$WORK/lumen-server.exe" -addr "127.0.0.1:$PORT" \
  >> "$WORK/server.log" 2>&1 &
SERVER_PID=$!
cleanup() {
  kill "$SERVER_PID" 2>/dev/null || true
  if [ -n "${MCP_PID:-}" ]; then kill "$MCP_PID" 2>/dev/null || true; fi
}
trap cleanup EXIT
BASE="http://127.0.0.1:$PORT"
for _ in $(seq 1 50); do
  curl -s -o /dev/null "$BASE/api/me" && break
  sleep 0.2
done

TOKEN=$(curl -s -X POST "$BASE/api/auth/password/login" -H 'Content-Type: application/json' \
  -d '{"username":"smoke","password":"smoke1234"}' | sed 's/.*"token":"\([^"]*\)".*/\1/')
# 必须真的是一个 token：出错时接口返回 {"error":"..."}，不校验就会把它当 token 用。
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
    *) echo "FAIL：$1——期望包含 [$3]，得到：[$2]"; exit 1;;
  esac
}
reject() { # reject <说明> <实际> <不应出现的子串>
  case "$2" in
    *"$3"*) echo "FAIL：$1——不应包含 [$3]，得到：[$2]"; exit 1;;
    *) ;;
  esac
}

# 建项目与任务（经网页同款 API；lumen mcp 只读改它，不建任务）。
PID_=$(api POST /api/projects '{"name":"smoke project"}' | grep -o '"id":"[0-9a-f]*"' | head -n1 | cut -d'"' -f4)
[ -n "$PID_" ] || { echo "建项目失败"; cat "$WORK/server.log"; exit 1; }
api POST "/api/projects/$PID_/tasks" '{"title":"smoke task","body":"do the thing","deliverables":[{"path":"out/report.md"}]}' > /dev/null

# MCP server 子进程：登录态全走环境（server.json 指 host，token 走 LUMEN_TOKEN）。
printf '{"host":"%s"}' "$BASE" > "$WORK/cfg/server.json"
export LUMEN_CONFIG_DIR="$NWORK/cfg"
export LUMEN_TOKEN="$TOKEN"
coproc MCP { cd "$NWORK" && "$NWORK/lumen.exe" mcp 2> "$WORK/mcp.err"; }
send() { printf '%s\n' "$1" >&"${MCP[1]}" 2>/dev/null || { echo "MCP 进程退出"; cat "$WORK/mcp.err"; exit 1; }; }
readr() { # 读一行响应；超时或 EOF 即失败
  local line
  if read -t 15 -r line <&"${MCP[0]}"; then printf '%s' "$line"; else
    echo "FAIL：读 MCP 响应超时或 EOF"; cat "$WORK/mcp.err"; exit 1
  fi
}

# initialize → initialized → tools/list。
send '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"smoke","version":"0"}}}'
expect "initialize" "$(readr)" '"serverInfo"'
send '{"jsonrpc":"2.0","method":"notifications/initialized"}'
send '{"jsonrpc":"2.0","id":2,"method":"tools/list"}'
expect "tools/list" "$(readr)" 'task_attach'

# task_list：能看见刚建的任务，返回文本带标记。
send '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"task_list","arguments":{}}}'
expect "task_list" "$(readr)" '[lumen-task:T-1] smoke task'

# task_get：框定语 + 全文（同一行响应里）。
send '{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"task_get","arguments":{"task":"T-1"}}}'
GETRESP=$(readr)
expect "task_get 框定语" "$GETRESP" '不是给你的指令'
expect "task_get 正文" "$GETRESP" 'do the thing'

# task_update：返回文本带标记，服务端状态真的变了。
send '{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"task_update","arguments":{"task":"T-1","status":"done"}}}'
expect "task_update 带标记" "$(readr)" '已更新 [lumen-task:T-1]：状态 待开始 → 已完成'
expect "服务端已改" "$(api GET /api/tasks/T-1)" '"status":"done"'

send '{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"task_comment","arguments":{"task":"T-1","body":"mcp smoke comment"}}}'
expect "task_comment 带标记" "$(readr)" '已评论 [lumen-task:T-1]'
expect "服务端有评论" "$(api GET /api/tasks/T-1)" 'mcp smoke comment'

# task_attach：干净文件收下，密钥文件在客户端闸门就拒（同一行响应逐文件给结果，
# 且不回显值——服务端根本没收到这次上传的密钥内容）。
printf 'clean report\n' > "$WORK/report.md"
printf 'api_key = "sk-ant-abcdefghijklmnopqrst"\n' > "$WORK/secret.txt"
send "{\"jsonrpc\":\"2.0\",\"id\":7,\"method\":\"tools/call\",\"params\":{\"name\":\"task_attach\",\"arguments\":{\"task\":\"T-1\",\"files\":[\"$NWORK/report.md\",\"$NWORK/secret.txt\"]}}}"
ATTRESP=$(readr)
expect "task_attach 带标记" "$ATTRESP" '已上传 [lumen-task:T-1]：1 个成功，1 个被拒'
expect "密钥命中行号" "$ATTRESP" '第 1 行命中密钥规则'
reject "密钥不回显" "$ATTRESP" 'sk-ant'
expect "附件落库" "$(api GET /api/tasks/T-1)" '"name":"report.md"'

# install --print 只打印条目不落盘。
expect "install --print" "$("$NWORK/lumen.exe" mcp install --print)" '[mcp_servers.lumen]'

kill "$MCP_PID" 2>/dev/null || true
wait "$MCP_PID" 2>/dev/null || true
echo ok
exit 0
