#!/usr/bin/env bash
# lumen 会话同步冒烟：隔离环境里把「A 的 Codex 会话 → B 同步到本机 Codex」走通。
#
#   服务端起（隔离数据目录）→ admin 建三个成员（author / outsider / reader）→ author
#   用真实的 `lumen login` 登录、`lumen upload` 一条 Codex 会话、把它分享给 reader →
#   注销 → outsider 登录：没被分享，`lumen pull` 被拒 → 注销 → reader 登录 →
#   `lumen pull <会话行 id> --cwd <目录>` 写进隔离的 CODEX_HOME → 校验文件、账本、
#   幂等、目录建议与错误分支 → 真实的 `lumen watch --once` 把同步出来的会话当 reader
#   自己的会话采上来 → 注销。
#
# 用法：bash session-pull-smoke.sh <lumen 仓库目录> <工作目录>
# 不需要装 Codex：校验的是落盘文件本身。装了的话设 CODEX_EXE=<codex.exe 路径>，末尾
# 会多跑一步真实 Codex 的验收（scripts/session-pull-codex-e2e.mjs，需要 node）。
# 隔离口径同 full-pipeline-smoke.sh：USERPROFILE / HOME / LUMEN_CONFIG_DIR /
# LOCALAPPDATA / APPDATA / CODEX_HOME 都在工作目录里，不读真实家目录。
# **登录会往真实的系统凭据库写一条**（条目名带测试端口，碰不到成员自己的条目；注销
# 删除，退出钩子兜底删）。登录不弹浏览器：`lumen login` 靠 PATH 里的 cmd / start 开
# 浏览器，这里给它一个空 PATH——设备码流程本身不受影响，批准走 API。
# 端口：PORT（服务端，默认 3997）。末行输出 ok = 通过。
set -euo pipefail
source "$(dirname "${BASH_SOURCE[0]}")/lib/smoke-bin.sh"

REPO="${1:?用法：bash session-pull-smoke.sh <lumen 仓库目录> <工作目录>}"
WORK="${2:?用法：bash session-pull-smoke.sh <lumen 仓库目录> <工作目录>}"
PORT="${PORT:-3997}"
case "$WORK" in /|[A-Za-z]:|[A-Za-z]:/|[A-Za-z]:\\) echo "工作目录不能是根目录：$WORK"; exit 2;; esac
export PATH="$PATH:/c/Program Files/Go/bin:$USERPROFILE/.bun/bin"
NWORK="$(cygpath -m "$WORK" 2>/dev/null || echo "$WORK")"

rm -rf "$WORK"
[ ! -e "$WORK" ] || { echo "FAIL 上一轮的工作目录清不掉：$WORK"; exit 1; }
mkdir -p "$WORK/data" "$WORK/cfg" "$WORK/lad" "$WORK/rad" "$WORK/home/.codex/sessions/2026/12/10" \
  "$WORK/codex-home" "$WORK/repo/.git"
cd "$REPO"

BASE="" SERVER_PID="" LOGIN_PID=""
cleanup() {
  [ -z "$LOGIN_PID" ] || kill "$LOGIN_PID" 2>/dev/null || true
  [ -z "$SERVER_PID" ] || kill "$SERVER_PID" 2>/dev/null || true
  [ -z "$BASE" ] || cmdkey_ "/delete:lumen:$BASE" >/dev/null 2>&1 || true
}
trap cleanup EXIT

expect() { case "$2" in *"$3"*) ;; *) echo "FAIL $1——期望包含 [$3]，得到：${2:0:400}"; exit 1;; esac; }
# Git Bash 会把 /list /delete 这类参数当路径改写：调 cmdkey 必须关掉参数转换。
cmdkey_() { MSYS2_ARG_CONV_EXCL='*' cmdkey "$@"; }
api() { # api <token> <method> <path> [json body]
  local tok="$1"; shift
  local method="$1" path="$2" body="${3:-}"
  if [ -n "$body" ]; then
    curl -s -X "$method" "$BASE$path" -H "Authorization: Bearer $tok" -H 'Content-Type: application/json' -d "$body"
  else
    curl -s -X "$method" "$BASE$path" -H "Authorization: Bearer $tok"
  fi
}
# jget <取值表达式，变量名是 d>：从 stdin 的 JSON 应答里取一个值。按字节读、按 UTF-8
# 解，不受控制台码页影响。
jget() { python -c "import json,sys; d=json.loads(sys.stdin.buffer.read().decode('utf-8')); print($1)"; }
web_token() { # web_token <用户名> <密码>：网页侧登录拿 token（批准设备码、建分享用）
  curl -s -X POST "$BASE/api/auth/password/login" -H 'Content-Type: application/json' \
    -d "{\"username\":\"$1\",\"password\":\"$2\"}" | sed 's/.*"token":"\([^"]*\)".*/\1/'
}
# device_login <批准者的网页 token> <日志文件>：真实的 `lumen login`。PATH 清空后它开
# 不了浏览器（只提示一句），设备码与轮询照常；批准走 API。
device_login() {
  local approver="$1" log="$2" code=""
  PATH=/nonexistent "$WORK/lumen.exe" login "$BASE" > "$log" 2>&1 &
  LOGIN_PID=$!
  for _ in $(seq 1 50); do
    code=$(grep -ao '授权码：[A-HJ-NP-Z2-9]\{8\}' "$log" | tail -n1 | sed 's/.*：//' || true)
    [ -n "$code" ] && break
    sleep 0.2
  done
  [ -n "$code" ] || { echo "FAIL 没抓到设备码"; cat "$log"; exit 1; }
  expect "批准设备码" "$(api "$approver" POST /api/device/approve "{\"user_code\":\"$code\"}")" '"ok":true'
  for _ in $(seq 1 60); do
    grep -q "登录成功" "$log" && break
    sleep 0.5
  done
  grep -q "登录成功" "$log" || { echo "FAIL CLI 没等到授权"; cat "$log"; exit 1; }
  wait "$LOGIN_PID" 2>/dev/null || true
  LOGIN_PID=""
}
count_rollouts() { find "$CODEX_HOME/sessions" -name 'rollout-*.jsonl' 2>/dev/null | wc -l | tr -d ' '; }

# ---- A) 构建（先于隔离导出：USERPROFILE 一变 GOPATH 跟着变）与服务端 ----
build_bin "$WORK/lumen.exe" ./cmd/lumen
build_bin "$WORK/lumen-server.exe" ./cmd/lumen-server
LUMEN_SECRET=smoke LUMEN_DATA="$WORK/data" "$WORK/lumen-server.exe" -addr "127.0.0.1:$PORT" \
  -seed-admin admin:AdminPass1 > "$WORK/server.log" 2>&1
LUMEN_SECRET=smoke LUMEN_DATA="$WORK/data" "$WORK/lumen-server.exe" -addr "127.0.0.1:$PORT" \
  >> "$WORK/server.log" 2>&1 &
SERVER_PID=$!
BASE="http://127.0.0.1:$PORT"
for _ in $(seq 1 50); do curl -s -o /dev/null "$BASE/api/me" && break; sleep 0.2; done
ADMIN_TOKEN=$(web_token admin AdminPass1)
[[ "$ADMIN_TOKEN" =~ ^[0-9a-f]{64}$ ]] || { echo "FAIL admin 登录：$ADMIN_TOKEN"; cat "$WORK/server.log"; exit 1; }
echo "PASS 服务端起来了（$BASE，admin 预置）"

# ---- B) admin 建三个成员：author（上传并分享）、outsider（没被分享）、reader（同步）----
api "$ADMIN_TOKEN" POST /api/admin/users '{"username":"author","password":"AuthorPass1","displayName":"author"}' > /dev/null
api "$ADMIN_TOKEN" POST /api/admin/users '{"username":"outsider","password":"OutsiderPass1","displayName":"outsider"}' > /dev/null
api "$ADMIN_TOKEN" POST /api/admin/users '{"username":"reader","password":"ReaderPass1","displayName":"reader"}' > /dev/null
AUTHOR_TOKEN=$(web_token author AuthorPass1)
OUTSIDER_TOKEN=$(web_token outsider OutsiderPass1)
READER_TOKEN=$(web_token reader ReaderPass1)
[[ "$AUTHOR_TOKEN" =~ ^[0-9a-f]{64}$ && "$OUTSIDER_TOKEN" =~ ^[0-9a-f]{64}$ && "$READER_TOKEN" =~ ^[0-9a-f]{64}$ ]] \
  || { echo "FAIL 建成员 / 成员登录网页"; exit 1; }
READER_ID=$(api "$READER_TOKEN" GET /api/me | jget 'd["user"]["id"]')
[[ "$READER_ID" =~ ^[0-9a-f]{32}$ ]] || { echo "FAIL 取 reader 的用户 id：$READER_ID"; exit 1; }
echo "PASS admin 建了 author / outsider / reader，三个都能登录网页"

# ---- C) 客户端隔离 + 真实的设备码登录（= lumen login：token 进系统凭据库）----
export USERPROFILE="$WORK/home" HOME="$WORK/home" LUMEN_CONFIG_DIR="$WORK/cfg"
export LOCALAPPDATA="$WORK/lad" APPDATA="$WORK/rad" LUMEN_SINGLETON_PORT="${WATCH_PORT:-49877}"
export CODEX_HOME="$NWORK/codex-home"
[ "$USERPROFILE" = "$WORK/home" ] && [ "$LUMEN_CONFIG_DIR" = "$WORK/cfg" ] && [ "$CODEX_HOME" = "$NWORK/codex-home" ] \
  || { echo "FAIL 隔离没生效"; exit 1; }
"$WORK/lumen.exe" status 2>&1 | head -1 | grep -q "未登录" || { echo "FAIL 全新环境应显示未登录"; exit 1; }

# ---- D) author 登录，上传一条 Codex 会话并分享给 reader ----
device_login "$AUTHOR_TOKEN" "$WORK/login-author.log"
expect "status 显示已登录 author" "$("$WORK/lumen.exe" status 2>&1)" "author"
# 拿 testdata 的 codex 会话改 id / cwd / 时间，并把首条用户消息换成已知文本。
# cwd 传 Windows 形态（解析器只认真实文件系统路径）。
SESS="$WORK/home/.codex/sessions/2026/12/10/rollout-author.jsonl"
python - "$REPO/internal/transcript/testdata/codex-crud.jsonl" "$SESS" pull-smoke-session "$NWORK/repo" <<'PY'
import json, pathlib, sys
from datetime import datetime, timedelta, timezone
src, dst, sess_id, cwd = sys.argv[1:5]
now = datetime.now(timezone.utc)
def retime(v, offset):
    if isinstance(v, dict):
        for k, item in v.items():
            if k == "timestamp" and isinstance(item, str):
                v[k] = (now - timedelta(seconds=offset)).isoformat().replace("+00:00", "Z")
            else:
                retime(item, offset)
    elif isinstance(v, list):
        for item in v:
            retime(item, offset)
out = []
for i, line in enumerate(pathlib.Path(src).read_text(encoding="utf-8").splitlines()):
    d = json.loads(line)
    retime(d, 100 - i)  # 先后的记录保持先后：整体落在过去一两分钟内
    p = d.get("payload", {})
    if not isinstance(p, dict):
        p = {}
    if p.get("cwd"):
        p["cwd"] = cwd
    if d.get("type") == "session_meta":
        p["id"] = sess_id
    if i == 2:  # 首条用户消息：换成已知文本，后面校验「内容真的带过来了」
        p["content"] = [{"type": "input_text", "text": "LUMEN-PULL-SMOKE 帮我把 crud 的接口过一遍"}]
    out.append(json.dumps(d, ensure_ascii=False))
pathlib.Path(dst).write_text("\n".join(out) + "\n", encoding="utf-8")
PY
expect "author 上传会话" "$("$WORK/lumen.exe" upload "$NWORK/home/.codex/sessions/2026/12/10/rollout-author.jsonl" 2>&1)" "上传成功"
ROW_ID=$(api "$AUTHOR_TOKEN" GET /api/transcripts | jget 'd["transcripts"][0]["id"]')
[[ "$ROW_ID" =~ ^[0-9a-f]{32}$ ]] || { echo "FAIL 取会话行 id：$ROW_ID"; exit 1; }
expect "author 把会话分享给 reader" \
  "$(api "$AUTHOR_TOKEN" POST /api/session-shares "{\"scope\":\"session\",\"transcriptId\":\"$ROW_ID\",\"grantees\":[\"$READER_ID\"]}")" '"id"'
expect "reader 网页侧看得到这条会话" "$(api "$READER_TOKEN" GET "/api/transcripts/$ROW_ID")" "\"id\":\"$ROW_ID\""
"$WORK/lumen.exe" logout > "$WORK/logout-author.log" 2>&1
"$WORK/lumen.exe" status 2>&1 | head -1 | grep -q "未登录" || { echo "FAIL author 注销后应显示未登录"; exit 1; }
echo "PASS author 上传并分享了一条 Codex 会话（行 id $ROW_ID），随后注销"

# ---- E) 没被分享的成员：看得到接口，但取不到会话 ----
device_login "$OUTSIDER_TOKEN" "$WORK/login-outsider.log"
set +e
OUT=$("$WORK/lumen.exe" pull "$ROW_ID" --cwd "$NWORK/repo" 2>&1); RC=$?
set -e
[ "$RC" != 0 ] || { echo "FAIL outsider 不该同步成功：$OUT"; exit 1; }
expect "outsider 被拒" "$OUT" "会话不存在或无权查看"
[ "$(count_rollouts)" = 0 ] || { echo "FAIL outsider 被拒后不该有落盘文件"; exit 1; }
"$WORK/lumen.exe" logout > "$WORK/logout-outsider.log" 2>&1
echo "PASS 没被分享的成员同步不了（权限不扩大）"

# ---- F) reader 登录，同步到本机 ----
device_login "$READER_TOKEN" "$WORK/login-reader.log"
expect "status 显示已登录 reader" "$("$WORK/lumen.exe" status 2>&1)" "reader"
PULL_OUT=$("$WORK/lumen.exe" pull "$ROW_ID" --cwd "$NWORK/repo" 2>&1)
expect "同步成功" "$PULL_OUT" "已同步到本机 Codex"
THREAD_ID=$(printf '%s\n' "$PULL_OUT" | sed -n 's/^  线程：//p')
[[ "$THREAD_ID" =~ ^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$ ]] \
  || { echo "FAIL 没解析出线程 id：$PULL_OUT"; exit 1; }
FILE=$(ls "$CODEX_HOME"/sessions/*/*/*/"rollout-"*-"$THREAD_ID".jsonl)
python - "$FILE" "$NWORK/repo" <<'PY' || { echo "FAIL 落盘文件不对"; exit 1; }
import json, pathlib, sys
path, cwd = sys.argv[1], sys.argv[2]
raw = pathlib.Path(path).read_text(encoding="utf-8")
lines = [json.loads(l) for l in raw.splitlines() if l.strip()]
meta = lines[0]
assert meta["type"] == "session_meta", meta
p = meta["payload"]
assert sorted(p) == ["cli_version", "cwd", "id", "model_provider", "originator", "source", "timestamp"], sorted(p)
assert p["originator"] == "lumen" and p["source"] == "cli" and p["model_provider"] == "openai", p
assert pathlib.Path(p["cwd"]) == pathlib.Path(cwd), (p["cwd"], cwd)
assert "LUMEN-PULL-SMOKE" in raw, "session content missing"
assert "<LUMEN SESSION SYNCED>" in raw, "sync marker missing"
for bad in ("turn_context", "base_instructions", "token_count"):
    assert bad not in raw, "must not contain " + bad
kinds = [l["type"] + "/" + str((l.get("payload") or {}).get("type")) for l in lines]
assert "event_msg/user_message" in kinds, kinds
assert kinds.count("event_msg/task_started") == kinds.count("event_msg/task_complete") >= 1, kinds
calls = [l for l in lines if l["type"] == "response_item" and l["payload"].get("type") == "function_call"]
outs = {l["payload"].get("call_id") for l in lines if l["type"] == "response_item" and l["payload"].get("type") == "function_call_output"}
assert {c["payload"]["call_id"] for c in calls} == outs, "every function_call needs its output"
PY
echo "PASS 落盘文件：session_meta 7 个字段、内容完整、带同步标记、没有原作者的运行配置"

BEFORE=$(count_rollouts)
expect "同版本再同步：不重复写入" "$("$WORK/lumen.exe" pull "$ROW_ID" --cwd "$NWORK/repo" 2>&1)" "已经同步过"
[ "$(count_rollouts)" = "$BEFORE" ] || { echo "FAIL 幂等失败：多出了文件"; exit 1; }
set +e
OUT=$("$WORK/lumen.exe" pull "$ROW_ID" --cwd "$NWORK/nope" 2>&1); RC=$?
set -e
[ "$RC" != 0 ] && expect "目录不存在被拦住" "$OUT" "目录不存在"
expect "不带 --cwd：目录建议恰好一个（会话原目录），直接用" "$("$WORK/lumen.exe" pull "$ROW_ID" 2>&1)" "已经同步过"
[ "$(count_rollouts)" = "$BEFORE" ] || { echo "FAIL 幂等失败：多出了文件"; exit 1; }
# 账本在状态目录里（设了 LUMEN_CONFIG_DIR 时就是它）。
python - "$WORK/cfg/pull-ledger.json" "$ROW_ID" "$THREAD_ID" <<'PY' || { echo "FAIL 账本不对"; exit 1; }
import json, pathlib, sys
entries = json.loads(pathlib.Path(sys.argv[1]).read_text(encoding="utf-8"))
assert len(entries) == 1, entries
e = entries[0]
assert e["transcriptId"] == sys.argv[2] and e["threadId"] == sys.argv[3] and e["host"], e
PY
echo "PASS 幂等 / 目录校验 / 目录建议 / 账本（线程 $THREAD_ID）"

# ---- F2) 同步出来的会话会被本机采集当成自己的会话上传 ----
# 不设 CODEX_HOME 时，同步的文件本来就落在采集看的 ~/.codex/sessions 里。这里 CODEX_HOME 是
# 隔离开的，所以把同一份文件原样放进隔离的 ~/.codex/sessions（一个字节不改），跑一轮真实
# 的采集：服务端应当多出一条 reader 名下的会话，线程 id 就是同步出来的那个，内容是同步过来
# 的对话。同步标记和思考过程只写了界面事件，正向解析器不读，所以不会回到平台。
cp "$FILE" "$WORK/home/.codex/sessions/2026/12/10/"
"$WORK/lumen.exe" watch --once --quiet > "$WORK/watch.log" 2>&1 || { echo "FAIL watch --once"; cat "$WORK/watch.log"; exit 1; }
python - "$BASE" "$READER_TOKEN" "$THREAD_ID" <<'PY' || { echo "FAIL 采集没有把同步出来的会话传上去"; cat "$WORK/watch.log" 2>/dev/null; exit 1; }
import json, sys, urllib.request
base, tok, thread = sys.argv[1:4]
def get(path):
    req = urllib.request.Request(base + path, headers={"Authorization": "Bearer " + tok})
    return json.load(urllib.request.urlopen(req))
rows = [r for r in get("/api/transcripts")["transcripts"] if r["username"] == "reader" and r["transcriptId"] == thread]
assert len(rows) == 1, f"reader 名下线程 {thread} 的会话应有 1 条，得到 {len(rows)}"
msgs = get("/api/transcripts/" + rows[0]["id"])["transcript"]["messages"]
text = json.dumps(msgs, ensure_ascii=False)
assert "LUMEN-PULL-SMOKE 帮我把 crud 的接口过一遍" in text, "同步过来的对话不在"
assert "Created `JOKE.md`" in text, "最后一条助手消息不在"
types = [m.get("type") for m in msgs]
assert "thinking" not in types, "思考过程只写给界面，不应随同步会话回到平台"
assert "<LUMEN SESSION SYNCED>" not in text, "同步标记只写给界面，不应随同步会话回到平台"
print("PASS 采集把同步出来的会话传了上去（reader 名下，%d 条消息：%s；不含思考过程和同步标记）"
      % (len(msgs), " ".join("%s×%d" % (t, types.count(t)) for t in dict.fromkeys(types))))
PY

# ---- G) （可选）真实 Codex：会话列表、轮次、resume、模型输入 ----
if [ -n "${CODEX_EXE:-}" ]; then
  node "$REPO/scripts/session-pull-codex-e2e.mjs" "$CODEX_EXE" "$NWORK/codex-home" "$THREAD_ID" "LUMEN-PULL-SMOKE"
else
  echo "SKIP 真实 Codex 验收（设 CODEX_EXE=<codex.exe 路径> 会跑）"
fi

# ---- H) reader 注销（凭据出系统凭据库）----
"$WORK/lumen.exe" logout > "$WORK/logout-reader.log" 2>&1
"$WORK/lumen.exe" status 2>&1 | head -1 | grep -q "未登录" || { echo "FAIL reader 注销后应显示未登录"; exit 1; }
echo "ok"
