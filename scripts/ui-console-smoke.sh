#!/usr/bin/env bash
# 本机控制台 `lumen ui` 的全流程冒烟（uiconsole 设计 §5 A1）：隔离三件套 +
# 本地 bare origin 推 skills 布局 → 控制台后台起（固定地址 + NO_OPEN）→
# 从启动输出抓 URL+令牌 → 带令牌 curl 走 status / sync config+run /
# hooks install → 断言 junction 与 manifest → sync off → 末行 ok。
#
# 用法：bash ui-console-smoke.sh <lumen 仓库目录> <工作目录>
# 全部数据都在工作目录里：三件套（USERPROFILE/HOME/LUMEN_CONFIG_DIR）显式隔离，
# 不读真实家目录、不碰真实 keyring、不碰真实 49731（对账与 hooks 不需要登录态；
# 状态接口的登录区块按未登录显示是预期）。末行输出 ok = 通过。
set -euo pipefail

REPO="${1:?用法：bash ui-console-smoke.sh <lumen 仓库目录> <工作目录>}"
WORK="${2:?用法：bash ui-console-smoke.sh <lumen 仓库目录> <工作目录>}"
UI_PORT="${UI_PORT:-39895}"
case "$WORK" in /|[A-Za-z]:|[A-Za-z]:/|[A-Za-z]:\\) echo "工作目录不能是根目录：$WORK"; exit 2;; esac
export PATH="$PATH:/c/Program Files/Go/bin"
NWORK="$(cygpath -m "$WORK" 2>/dev/null || echo "$WORK")" # 控制台/JSON 里的路径是 Windows 形态

rm -rf "$WORK"
mkdir -p "$WORK/home/.claude" "$WORK/home/.codex" "$WORK/cfg" # 目录存在 = agent 已装
cd "$REPO"
go build -o "$WORK/lumen.exe" ./cmd/lumen

# ---- origin：本地 bare 仓库 + 推一版团队仓库布局（skills/greet）----
ORIGIN="$WORK/origin.git"
git init --bare -b main "$ORIGIN" >/dev/null
SEED="$WORK/seed"
git clone -q "$ORIGIN" "$SEED"
mkdir -p "$SEED/skills/greet"
cat > "$SEED/skills/greet/SKILL.md" <<'EOF'
---
name: greet
description: ui 冒烟：打招呼
---
# greet
say hi
EOF
git -C "$SEED" add -A
git -C "$SEED" -c user.name=smoke -c user.email=smoke@example.com commit -q -m "seed layout"
git -C "$SEED" push -q origin main

# ---- 客户端隔离三件套（对账不需要登录态，纯本地 + git）----
export USERPROFILE="$WORK/home" HOME="$WORK/home" LUMEN_CONFIG_DIR="$WORK/cfg"
# 单例锁探测换端口：本机可能有真实 watcher 占着 49731，让状态页的"采集"区块
# 读确定值（隔离手段，生产不设）。
export LUMEN_SINGLETON_PORT=49871

expect() { case "$2" in *"$3"*) ;; *) echo "FAIL $1——期望包含 [$3]，得到：${2:0:400}"; exit 1;; esac; }
get_json() { curl -s -H "X-Lumen-Token: $TOKEN" "http://127.0.0.1:$UI_PORT$1"; }
post_json() { curl -s -X POST -H "X-Lumen-Token: $TOKEN" -H 'Content-Type: application/json' -d "$2" "http://127.0.0.1:$UI_PORT$1"; }

# ---- 1) 起控制台（固定地址 + 不开浏览器），从启动输出抓 URL+令牌 ----
LUMEN_UI_ADDR="127.0.0.1:$UI_PORT" LUMEN_UI_NO_OPEN=1 "$WORK/lumen.exe" ui > "$WORK/ui.log" 2>&1 &
UI_PID=$!
trap 'kill "$UI_PID" 2>/dev/null || true' EXIT

URL=""
for _ in $(seq 1 50); do
  URL=$(grep -o 'http://127\.0\.0\.1:[0-9]*/?token=[0-9a-f]*' "$WORK/ui.log" | head -n1 || true)
  [ -n "$URL" ] && break
  sleep 0.2
done
[ -n "$URL" ] || { echo "FAIL 没从启动输出抓到控制台 URL"; cat "$WORK/ui.log"; exit 1; }
TOKEN=$(printf '%s' "$URL" | sed 's/.*token=//')
echo "PASS 控制台起来了（$URL）"

# ---- 2) 令牌掩蔽：无令牌 404，不泄露任何内容 ----
if [ "$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:$UI_PORT/api/status")" != "404" ]; then
  echo "FAIL 无令牌的 API 不是 404"; exit 1
fi
if [ "$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:$UI_PORT/")" != "404" ]; then
  echo "FAIL 无令牌的页面不是 404"; exit 1
fi
echo "PASS 无令牌一律 404"

# ---- 3) 状态总览：形状齐全、未登录 ----
STATUS=$(get_json /api/status)
expect "status 有 login" "$STATUS" '"login":'
expect "status 有 watch" "$STATUS" '"watch":'
expect "status 有 sync" "$STATUS" '"sync":'
expect "status 有 hooks" "$STATUS" '"installedCount"'
expect "status 有 teamWebURL" "$STATUS" '"teamWebURL"'
echo "PASS 状态总览形状齐全"

# ---- 4) 对账：config（保存+立即跑一轮）→ junction 落地 ----
RUN=$(post_json /api/sync/config "{\"repo\":\"$NWORK/origin.git\",\"ref\":\"main\"}")
expect "config 报告安装 greet" "$RUN" '"installed":["greet"]'
[ -e "$WORK/home/.claude/skills/greet" ] || { echo "FAIL junction 不在：$WORK/home/.claude/skills/greet"; echo "$RUN"; exit 1; }
grep -q '"sync"' "$WORK/cfg/settings.json" || { echo "FAIL settings.json 没有 sync 配置"; exit 1; }
echo "PASS 对账装了 greet（junction 落地 + settings 落盘）"

# run 再跑一轮：no-op（第二轮没有桶）
RUN2=$(post_json /api/sync/run '{}')
case "$RUN2" in *'"installed"'*|*'"updated"'*|*'"removed"'*) echo "FAIL 第二轮应 no-op：$RUN2"; exit 1;; esac
echo "PASS 第二轮 no-op"

# sync info：配置 + 最近一轮 + git 条目
INFO=$(get_json /api/sync)
expect "info 有 repo" "$INFO" 'origin.git'
expect "info 有 lastResult" "$INFO" '"lastResult"'
expect "info 列出 greet" "$INFO" '"name":"greet"'
echo "PASS 对账状态齐全"

# ---- 5) hooks：安装 cursor（先模拟已装）→ 配置与 manifest 落盘 ----
mkdir -p "$WORK/home/.cursor"
HOOKS=$(post_json /api/hooks/install '{"tool":"cursor"}')
expect "cursor 安装成功" "$HOOKS" '"status":"installed"'
HOOKS_JSON="$WORK/home/.cursor/hooks.json"
[ -f "$HOOKS_JSON" ] || { echo "FAIL 安装后没有 $HOOKS_JSON"; exit 1; }
grep -q 'hook SessionStart --tool cursor' "$HOOKS_JSON" || { echo "FAIL hooks.json 缺 lumen 条目"; cat "$HOOKS_JSON"; exit 1; }
grep -q '"tool": "cursor"' "$WORK/cfg/hooks/managed.json" || { echo "FAIL manifest 没记 cursor"; cat "$WORK/cfg/hooks/managed.json" 2>/dev/null; exit 1; }
LIST=$(get_json /api/hooks)
expect "hooks 列表报 cursor 已装" "$LIST" '"state":"installed"'
COUNT=$(get_json /api/status)
expect "状态计数 +1" "$COUNT" '"installedCount":1'
echo "PASS hook 采集安装（配置 + manifest 记账）"

# ---- 6) 卸载 cursor 回滚 + sync off 卸载 greet ----
post_json /api/hooks/remove '{"tool":"cursor"}' > /dev/null
if [ -f "$HOOKS_JSON" ] && grep -q 'lumen hook' "$HOOKS_JSON"; then
  echo "FAIL 卸载后仍有 lumen 条目"; cat "$HOOKS_JSON"; exit 1
fi
OFF=$(post_json /api/sync/off '{}')
expect "off 报告卸载 greet" "$OFF" '"removed":["greet"]'
[ ! -e "$WORK/home/.claude/skills/greet" ] || { echo "FAIL off 后 junction 还在"; exit 1; }
grep -q '"sync"' "$WORK/cfg/settings.json" && { echo "FAIL off 后 settings.json 还有 sync"; exit 1; }
echo "PASS 卸载回滚干净（hook 条目 + git 来源 + 配置）"

echo ok
