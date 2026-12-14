#!/usr/bin/env bash
# 团队仓库对账的全流程冒烟（stage-2 设计 §6）：本地 bare 仓库当 origin →
# `lumen sync` 装 skill 与 MCP → 改仓库 → 版本 +1 → 删除 → 卸载 → sync off。
#
# 用法：bash sync-smoke.sh <lumen 仓库目录> <工作目录>
# 全部数据都在工作目录里：三件套（USERPROFILE/HOME/LUMEN_CONFIG_DIR）显式隔离，
# 不读真实家目录、不写真实 keyring（MCP 无密钥槽）。对账不需要服务端与登录态。
# 末行输出 ok = 通过。
set -euo pipefail
source "$(dirname "${BASH_SOURCE[0]}")/lib/smoke-bin.sh" # LUMEN_PREBUILT：发行包验收时拷包里的二进制

REPO="${1:?用法：bash sync-smoke.sh <lumen 仓库目录> <工作目录>}"
WORK="${2:?用法：bash sync-smoke.sh <lumen 仓库目录> <工作目录>}"
case "$WORK" in /|[A-Za-z]:|[A-Za-z]:/|[A-Za-z]:\\) echo "工作目录不能是根目录：$WORK"; exit 2;; esac
export PATH="$PATH:/c/Program Files/Go/bin"
NWORK="$(cygpath -m "$WORK" 2>/dev/null || echo "$WORK")" # git/cygwin 路径形态统一

rm -rf "$WORK"
mkdir -p "$WORK/home/.claude" "$WORK/home/.codex" "$WORK/cfg" # 目录存在 = agent 已装（agentcfg.Detected）
cd "$REPO"
build_bin "$WORK/lumen.exe" ./cmd/lumen

# ---- origin：本地 bare 仓库 + 推一版团队仓库布局 ----
ORIGIN="$WORK/origin.git"
git init --bare -b main "$ORIGIN" >/dev/null
SEED="$WORK/seed"
git clone -q "$ORIGIN" "$SEED"
mkdir -p "$SEED/skills/greet" "$SEED/mcp"
cat > "$SEED/skills/greet/SKILL.md" <<'EOF'
---
name: greet
description: sync 冒烟：打招呼
---
# greet
say hi
EOF
cat > "$SEED/mcp/echo.yaml" <<'EOF'
transport: stdio
command: echo
args:
  - sync-smoke-mcp-probe
EOF
git -C "$SEED" add -A
git -C "$SEED" -c user.name=smoke -c user.email=smoke@example.com commit -q -m "seed layout"
git -C "$SEED" push -q origin main

# ---- 客户端隔离三件套（对账不需要登录态，纯本地 + git）----
export USERPROFILE="$WORK/home" HOME="$WORK/home" LUMEN_CONFIG_DIR="$WORK/cfg"

expect() { case "$2" in *"$3"*) ;; *) echo "FAIL $1——期望包含 [$3]，得到：${2:0:300}"; exit 1;; esac; }
expect_not() { case "$2" in *"$3"*) echo "FAIL $1——不应包含 [$3]"; exit 1;; esac; }

# ---- 1) sync：装上 skill 与 MCP ----
OUT=$("$WORK/lumen.exe" sync "$NWORK/origin.git" --ref main 2>&1)
expect "sync 报告安装" "$OUT" "新增"
expect "装了 greet" "$OUT" "greet"
[ -e "$WORK/home/.claude/skills/greet" ] || { echo "FAIL junction 不在：$WORK/home/.claude/skills/greet"; echo "$OUT"; exit 1; }
grep -q "sync-smoke-mcp-probe" "$WORK/home/.claude.json" || { echo "FAIL claude.json 没有 MCP 条目"; echo "$OUT"; exit 1; }
grep -q "sync-smoke-mcp-probe" "$WORK/home/.codex/config.toml" || { echo "FAIL codex config.toml 没有 MCP 条目"; exit 1; }
echo "PASS sync 安装了 skill 与 MCP"

# ---- 2) status：仓库 + 最近一轮 + git 来源安装 ----
STATUS=$("$WORK/lumen.exe" sync status 2>&1)
expect "status 显示仓库" "$STATUS" "origin.git"
expect "status 显示最近一轮" "$STATUS" "最近一轮"
expect "status 列出 git 来源安装" "$STATUS" "greet"
echo "PASS sync status"

# ---- 3) 更新：改 SKILL.md 再推 → 版本 +1、旧实体清理 ----
printf '# greet v2\nsay hi again\n' >> "$SEED/skills/greet/SKILL.md"
git -C "$SEED" add -A
git -C "$SEED" -c user.name=smoke -c user.email=smoke@example.com commit -q -m "greet v2"
git -C "$SEED" push -q origin main
OUT=$("$WORK/lumen.exe" sync "$NWORK/origin.git" 2>&1)
expect "sync 报告更新" "$OUT" "更新"
LIST=$("$WORK/lumen.exe" library list 2>&1)
expect "library list 显示 v2" "$LIST" "v2"
ENTITY_GREET=$(find "$WORK/cfg/library/skills" -type d -name greet | head -n1)
[ -d "$ENTITY_GREET/2" ] || { echo "FAIL v2 实体不在：$ENTITY_GREET/2"; exit 1; }
[ "$(ls "$ENTITY_GREET" | wc -l)" = "1" ] || { echo "FAIL 旧版本实体没清理"; ls "$ENTITY_GREET"; exit 1; }
echo "PASS 更新到 v2 且旧实体清理"

# ---- 4) 明文密钥拒装：改 MCP 带密钥再推 → echo 保留旧版 ----
cat > "$SEED/mcp/echo.yaml" <<'EOF'
transport: stdio
command: echo
args:
  - sync-smoke-mcp-probe
env:
  LEAKY_KEY: "sk-ant-abcdefghijklmnopqrst"
EOF
git -C "$SEED" add -A
git -C "$SEED" -c user.name=smoke -c user.email=smoke@example.com commit -q -m "leaky"
git -C "$SEED" push -q origin main
OUT=$("$WORK/lumen.exe" sync "$NWORK/origin.git" 2>&1)
expect "sync 报告阻断" "$OUT" "阻断"
grep -q "sk-ant" "$WORK/home/.claude.json" && { echo "FAIL 明文密钥写进了配置"; exit 1; }
grep -q "sync-smoke-mcp-probe" "$WORK/home/.claude.json" || { echo "FAIL 旧版 MCP 条目被动过"; exit 1; }
echo "PASS 明文密钥拒装且旧版保留"

# ---- 5) 删除：仓库树去掉 skill → 卸载（junction 与实体消失）----
git -C "$SEED" rm -rq skills/greet
git -C "$SEED" -c user.name=smoke -c user.email=smoke@example.com commit -q -m "remove greet"
git -C "$SEED" push -q origin main
OUT=$("$WORK/lumen.exe" sync "$NWORK/origin.git" 2>&1)
expect "sync 报告卸载" "$OUT" "卸载"
[ ! -e "$WORK/home/.claude/skills/greet" ] || { echo "FAIL 卸载后 junction 还在"; exit 1; }
echo "PASS 消失即卸"

# ---- 6) sync off：清配置 + 卸载剩余 git 条目 ----
"$WORK/lumen.exe" sync off >/dev/null 2>&1
[ ! -e "$WORK/home/.claude/skills/greet" ] || { echo "FAIL off 后 junction 还在"; exit 1; }
grep -q "sync-smoke-mcp-probe" "$WORK/home/.claude.json" && { echo "FAIL off 后 MCP 条目还在"; exit 1; }
STATUS=$("$WORK/lumen.exe" sync status 2>&1)
expect_not "off 后 status 显示未配置" "$STATUS" "分支"
echo "PASS sync off"

echo ok
