#!/usr/bin/env bash
# Lumen 分享 S1「设备与清单」的进程级冒烟：真实的 lumen-server 与 lumen 两个进程。
#
# 用法：bash share-s1-smoke.sh <lumen 仓库目录> <工作目录>
# 单例锁端口默认换成 49872（LUMEN_SINGLETON_PORT 可再覆盖）：成员机器上常驻着真实的
# watcher，它占着 49731；不换端口的话冒烟用的 watcher 起不来，表现为「设备数是 0」。
#
# 全部数据都在工作目录里：假的家目录、配置目录、服务端数据目录。
# 不读真实的 ~/.claude、~/.codex、~/.agents，不碰 OS keyring（token 走 LUMEN_TOKEN 兜底），
# 不影响别的 lumen-server（用的是 PORT，默认 34567）。
# 仅限 Windows Git Bash（依赖 cygpath、cmd 的 mklink junction）；类 Unix 的 S3 是另一套行为。
set -euo pipefail
source "$(dirname "${BASH_SOURCE[0]}")/lib/smoke-bin.sh" # LUMEN_PREBUILT：发行包验收时拷包里的二进制

REPO="${1:?用法：bash share-s1-smoke.sh <lumen 仓库目录> <工作目录>}"
WORK="${2:?用法：bash share-s1-smoke.sh <lumen 仓库目录> <工作目录>}"
PORT="${PORT:-34567}"
LUMEN_SINGLETON_PORT="${LUMEN_SINGLETON_PORT:-49872}"
# / 与各盘符根（C:、C:/、C:\）都不能当工作目录——后面有 rm -rf "$WORK"。
case "$WORK" in /|[A-Za-z]:|[A-Za-z]:/|[A-Za-z]:\\) echo "工作目录不能是根目录：$WORK"; exit 2;; esac
export PATH="$PATH:/c/Program Files/Go/bin"

# 上一次留下的东西先清掉：junction 只删链接本身，再删整个目录。
if [ -d "$WORK/home/.claude/skills/shared" ]; then
  cmd //c rmdir "$(cygpath -w "$WORK/home/.claude/skills/shared")" >/dev/null 2>&1 || true
fi
rm -rf "$WORK"
mkdir -p "$WORK/home/.claude/skills" "$WORK/home/.codex/skills/codex-only" \
  "$WORK/home/.agents/skills/shared" "$WORK/config" "$WORK/data"

cd "$REPO"
build_bin "$WORK/lumen-server.exe" ./cmd/lumen-server
build_bin "$WORK/lumen.exe" ./cmd/lumen
BUN="$(command -v bun 2>/dev/null || true)"; [ -n "$BUN" ] || BUN="$HOME/.bun/bin/bun.exe" # 先存下来：下面要改 HOME
[ -x "$BUN" ] || { echo "需要 bun（PATH 里没有，兜底 $HOME/.bun/bin/bun.exe 也不存在）"; exit 2; }

# 隔离客户端。必须在 go build 之后：改了 USERPROFILE，Go 的 GOPATH 会跟着变，
# 模块缓存找不到就得重新下载。
# 这三个变量决定客户端读哪个家目录、哪份配置、哪份登录态。少导出一个，watcher
# 就会去读真实的 ~/.claude，并用真实的登录态向真实的服务器上报。
export USERPROFILE="$WORK/home" HOME="$WORK/home" LUMEN_CONFIG_DIR="$WORK/config"
export LUMEN_SINGLETON_PORT

# 假的家目录：一个实体 skill（Claude 的目录里是它的 junction）、一个只在 Codex
# 目录里的 skill、一个带密钥的 MCP。
printf -- '---\nname: shared\ndescription: 冒烟用的共享 skill\n---\n' > "$WORK/home/.agents/skills/shared/SKILL.md"
printf -- '---\nname: codex-only\ndescription: 只在 Codex 目录里的 skill\n---\n' > "$WORK/home/.codex/skills/codex-only/SKILL.md"
cmd //c mklink //J "$(cygpath -w "$WORK/home/.claude/skills/shared")" \
  "$(cygpath -w "$WORK/home/.agents/skills/shared")" >/dev/null
printf '%s' '{"mcpServers":{"github":{"type":"stdio","command":"npx","args":["-y","server-github"],'\
'"env":{"GITHUB_TOKEN":"ghp_SMOKE"}},"remote":{"type":"http","url":"https://mcp.example.invalid/mcp"}}}' > "$WORK/home/.claude.json"

# 起服务端。users 表是空的，预置的管理员就是 admin。
LUMEN_SECRET=smoke LUMEN_DATA="$WORK/data" "$WORK/lumen-server.exe" -addr "127.0.0.1:$PORT" \
  -seed-admin smoke:smoke1234 > "$WORK/server.log" 2>&1
LUMEN_SECRET=smoke LUMEN_DATA="$WORK/data" "$WORK/lumen-server.exe" -addr "127.0.0.1:$PORT" \
  >> "$WORK/server.log" 2>&1 &
SERVER_PID=$!
cleanup() { kill "$WATCH_PID" "$SERVER_PID" 2>/dev/null || true; }
WATCH_PID=""
trap cleanup EXIT
BASE="http://127.0.0.1:$PORT"
for _ in $(seq 1 50); do
  curl -s -o /dev/null "$BASE/api/me" && break
  sleep 0.2
done

# 登录走 device flow，和 lumen login 一样，只是不经过浏览器。
WEB_TOKEN=$(curl -s -X POST "$BASE/api/auth/password/login" -H 'Content-Type: application/json' \
  -d '{"username":"smoke","password":"smoke1234"}' | sed 's/.*"token":"\([^"]*\)".*/\1/')
# 必须真的是一个 token：出错时接口返回的是 {"error":"..."}，不校验就会把它当 token 用。
[[ "$WEB_TOKEN" =~ ^[0-9a-f]{64}$ ]] || {
  echo "密码登录没拿到 token，得到：$WEB_TOKEN"; cat "$WORK/server.log"; exit 1; }
CODE=$(curl -s -X POST "$BASE/api/device/code")
DEVICE_CODE=$(echo "$CODE" | sed 's/.*"device_code":"\([^"]*\)".*/\1/')
USER_CODE=$(echo "$CODE" | sed 's/.*"user_code":"\([^"]*\)".*/\1/')
curl -s -o /dev/null -X POST "$BASE/api/device/approve" -H "Authorization: Bearer $WEB_TOKEN" \
  -H 'Content-Type: application/json' -d "{\"user_code\":\"$USER_CODE\"}"
CLI_TOKEN=$(curl -s -X POST "$BASE/api/device/token" -H 'Content-Type: application/json' \
  -d "{\"device_code\":\"$DEVICE_CODE\"}" | sed 's/.*"token":"\([^"]*\)".*/\1/')
# 必须真的是一个 token：出错时接口返回的是 {"error":"..."}，不校验就会把它当 token 用。
[[ "$CLI_TOKEN" =~ ^[0-9a-f]{64}$ ]] || {
  echo "device flow 没拿到 token，得到：$CLI_TOKEN"; cat "$WORK/server.log"; exit 1; }

# 客户端：token 走 LUMEN_TOKEN，服务器地址走 server.json。
printf '{"host":"%s"}' "$BASE" > "$WORK/config/server.json"
# 最后一道闸：隔离没生效就不启动。
[ "$USERPROFILE" = "$WORK/home" ] && [ -d "$USERPROFILE/.claude" ] && [ -f "$LUMEN_CONFIG_DIR/server.json" ] || {
  echo "隔离没有生效，不启动 watcher（USERPROFILE=$USERPROFILE，LUMEN_CONFIG_DIR=$LUMEN_CONFIG_DIR）"
  exit 2
}
# 分享循环启动后立刻跑第一轮；轮询等设备登记（最多 30 秒）——发行包验收里各冒烟
# 背靠背跑，机器忙时固定 sleep 8 秒会偶发不够（2026-12-09 验收踩过：设备数 0）。
LUMEN_TOKEN="$CLI_TOKEN" "$WORK/lumen.exe" watch --quiet > "$WORK/watch.log" 2>&1 &
WATCH_PID=$!
REGISTERED=""
for _ in $(seq 1 60); do
  REGISTERED=$(curl -sf -H "Authorization: Bearer $WEB_TOKEN" "$BASE/api/shares/catalog" 2>/dev/null |
    python -c 'import json,sys; print(len(json.load(sys.stdin).get("devices", [])))' 2>/dev/null || echo 0)
  [ "$REGISTERED" = "1" ] && break
  sleep 0.5
done
kill "$WATCH_PID" 2>/dev/null || true
wait "$WATCH_PID" 2>/dev/null || true
WATCH_PID=""

curl -sf -H "Authorization: Bearer $WEB_TOKEN" "$BASE/api/shares/catalog" > "$WORK/catalog.json"
if [ -s "$WORK/watch.log" ]; then echo "--- watcher 日志 ---"; cat "$WORK/watch.log"; fi
[ "$REGISTERED" = "1" ] || echo "注意：等待期内设备没有登记上来（watcher 可能没起来）"

CATALOG="$WORK/catalog.json" "$BUN" -e '
const v = JSON.parse(require("fs").readFileSync(process.env.CATALOG, "utf8"));
const skill = Object.fromEntries(v.skills.map((s) => [s.name, s]));
const norm = (p) => p.replace(/\\/g, "/"); // Windows 的路径分隔符
const fail = [];
if (v.devices.length !== 1) fail.push(`设备数是 ${v.devices.length}，应当是 1`);
const d = v.devices[0];
if (!d.agents.includes("claude") || !d.agents.includes("codex")) fail.push(`检测到的 agent 是 ${d.agents}`);
if (!d.catalogEnabled) fail.push("清单上报的开关是关的");
// skill 数量是隔离的行为级证明：隔离被击穿时，真实家目录的 22 个 junction skill
// 会混进来，存在性检查全都照样通过，只有总数会暴露。
if (v.skills.length !== 2) fail.push(`skill 数是 ${v.skills.length}，应当是 2`);
const shared = skill["shared"];
if (!shared || shared.description !== "冒烟用的共享 skill") fail.push("shared 不在清单里，或描述不对");
if (shared && shared.validName !== true) fail.push("shared 的 validName 不是 true");
if (shared && !norm(shared.devices[0].itemKey).endsWith(".agents/skills/shared")) {
  fail.push(`shared 的位置是 ${shared.devices[0].itemKey}，应当是链接指向的真实目录`);
}
if (shared && shared.devices.length !== 1) fail.push("junction 形式的 shared 没有归并成一个条目");
if (!skill["codex-only"] || norm(skill["codex-only"].devices[0].itemKey).includes(".agents")) {
  fail.push("codex-only 不在清单里，或位置不对");
}
const mcp = Object.fromEntries(v.mcps.map((m) => [m.name, m]));
if (v.mcps.length !== 2 || !mcp["github"] || !mcp["remote"]) fail.push(`MCP 是 ${v.mcps.map((m) => m.name)}`);
if (mcp["github"] && JSON.stringify(mcp["github"].secrets) !== JSON.stringify(["GITHUB_TOKEN"])) fail.push(`密钥槽是 ${mcp["github"].secrets}`);
for (const m of v.mcps) if (m.hasLeftover) fail.push(`${m.name} 带出了 leftover`);
if (JSON.stringify(v).includes("ghp_SMOKE")) fail.push("清单里带出了密钥值");
if (JSON.stringify(v).includes("server-github")) fail.push("清单里带出了 args");
if (JSON.stringify(v).includes("https://mcp.example.invalid/mcp")) fail.push("清单里带出了 url");
console.log(fail.length ? "FAIL\n  " + fail.join("\n  ") : "ok   设备已登记，两个 skill 与两个 MCP 在清单里，junction 归并了，密钥值没有上传");
process.exit(fail.length ? 1 : 0);
'
