#!/usr/bin/env bash
# 25 家资源分发的全流程冒烟（计划 Task 7）：本地 bare 仓库 → `lumen sync` →
# 24 个 skills 落点 + 22 个 MCP 配置文件 → 幂等 → 部分成功 → sync off 清干净。
#
# 用法：bash all-agents-smoke.sh <lumen 仓库目录> <工作目录>
# 三件套（USERPROFILE/HOME/LUMEN_CONFIG_DIR）显式隔离；所有 HomeEnv 全部清空，
# 不读真实家目录、不碰真实 keyring（MCP 无密钥槽）。末行 ok = 通过。
set -euo pipefail
source "$(dirname "${BASH_SOURCE[0]}")/lib/smoke-bin.sh"

REPO="${1:?用法：bash all-agents-smoke.sh <lumen 仓库目录> <工作目录>}"
WORK="${2:?用法：bash all-agents-smoke.sh <lumen 仓库目录> <工作目录>}"
case "$WORK" in /|[A-Za-z]:|[A-Za-z]:/|[A-Za-z]:\\) echo "工作目录不能是根目录：$WORK"; exit 2;; esac
export PATH="$PATH:/c/Program Files/Go/bin"
NWORK="$(cygpath -m "$WORK" 2>/dev/null || echo "$WORK")"

rm -rf "$WORK"
mkdir -p "$WORK/home" "$WORK/cfg"
cd "$REPO"
build_bin "$WORK/lumen.exe" ./cmd/lumen

# ---- 25 家的 home（目录存在 = agent 已装）与落点 ----
HOMES=(
  .claude .claude-internal .codex .codex-internal .tclaude .tcodex
  .cursor .copilot .joycode .qoder .qoder-cn .kiro .trae .trae-cn .zcode
  .omp/agent .pi/agent .codebuddy .openclaw .hermes .dsh .workbuddy
  .config/opencode .config/muse .gemini/config
)
for d in "${HOMES[@]}"; do mkdir -p "$WORK/home/$d"; done

# skills：除 OpenClaw（跟随会话工作区）外的 24 家
SKILL_HOMES=(
  .claude .claude-internal .codex .codex-internal .tclaude .tcodex
  .cursor .copilot .joycode .qoder .qoder-cn .kiro .trae .trae-cn .zcode
  .omp/agent .pi/agent .codebuddy .hermes .dsh .workbuddy
  .config/opencode .config/muse .gemini/config
)
# MCP：22 家（JoyCode 无通道；Trae/Trae CN 用户级无通道）
MCP_FILES=(
  .claude.json .claude-internal.json .codex/config.toml .codex-internal/config.toml
  .tclaude/settings.json .tcodex/config.toml .cursor/mcp.json .copilot/mcp-config.json
  .qoder/settings.json .qoder-cn/settings.json .kiro/settings/mcp.json
  .zcode/cli/config.json .omp/agent/mcp.json .pi/agent/mcp.json
  .codebuddy/.mcp.json .openclaw/openclaw.json .hermes/config.yaml
  .dsh/cordis.patch.yml .workbuddy/.mcp.json .config/opencode/opencode.json
  .config/muse/settings.json .gemini/config/mcp_config.json
)

# ---- origin ----
ORIGIN="$WORK/origin.git"
git init --bare -b main "$ORIGIN" >/dev/null
SEED="$WORK/seed"
git clone -q "$ORIGIN" "$SEED"
mkdir -p "$SEED/skills/greet" "$SEED/mcp"
cat > "$SEED/skills/greet/SKILL.md" <<'EOF'
---
name: greet
description: 25 家冒烟
---
# greet
EOF
cat > "$SEED/mcp/echo.yaml" <<'EOF'
transport: stdio
command: echo
args:
  - all-agents-mcp-probe
EOF
git -C "$SEED" add -A
git -C "$SEED" -c user.name=smoke -c user.email=smoke@example.com commit -q -m seed
git -C "$SEED" push -q origin main

# ---- 隔离：三件套 + 清空所有工具的 HomeEnv ----
export USERPROFILE="$WORK/home" HOME="$WORK/home" LUMEN_CONFIG_DIR="$WORK/cfg"
unset CODEBUDDY_CONFIG_DIR DSH_HOME HERMES_HOME OPENCLAW_STATE_DIR \
  OPENCODE_CONFIG_DIR PI_CODING_AGENT_DIR QODER_CONFIG_DIR QODERCN_CONFIG_DIR \
  CLAUDE_CONFIG_DIR CODEX_HOME XDG_CONFIG_HOME 2>/dev/null || true

fail() { echo "FAIL $*"; exit 1; }
expect() { case "$2" in *"$3"*) ;; *) fail "$1——期望包含 [$3]，得到：${2:0:400}";; esac; }

# ---- 1) sync ----
OUT=$("$WORK/lumen.exe" sync "$NWORK/origin.git" --ref main 2>&1)
expect "sync 报告新增" "$OUT" "新增"
for d in "${SKILL_HOMES[@]}"; do
  [ -e "$WORK/home/$d/skills/greet" ] || fail "skills 落点缺 $d/skills/greet"
done
for f in "${MCP_FILES[@]}"; do
  [ -e "$WORK/home/$f" ] || fail "MCP 文件没建：$f"
  grep -q "all-agents-mcp-probe" "$WORK/home/$f" || fail "MCP 条目缺 probe：$f"
done
# 共享目录只读：~/.agents/skills 不建链接
[ ! -e "$WORK/home/.agents/skills/greet" ] || fail "共享目录被写入"
echo "PASS 24 个 skills 落点 + 22 个 MCP 文件"

# ---- 2) 幂等：同内容第二轮不应新增/更新 ----
OUT=$("$WORK/lumen.exe" sync "$NWORK/origin.git" --ref main 2>&1)
case "$OUT" in *新增*|*更新*) fail "第二轮不幂等：$OUT";; esac
echo "PASS 幂等"

# ---- 3) 部分成功：cursor 预置外来同名目录 → partial，其余照装 ----
"$WORK/lumen.exe" sync off >/dev/null 2>&1
mkdir -p "$WORK/home/.cursor/skills/greet"
echo mine > "$WORK/home/.cursor/skills/greet/user.txt"
OUT=$("$WORK/lumen.exe" sync "$NWORK/origin.git" --ref main 2>&1)
expect "部分成功状态" "$OUT" "部分"
[ -f "$WORK/home/.cursor/skills/greet/user.txt" ] || fail "外来内容被删"
[ -e "$WORK/home/.codex/skills/greet" ] || fail "其余工具应照装"
echo "PASS 部分成功"

# ---- 4) sync off：全部清掉 ----
"$WORK/lumen.exe" sync off >/dev/null 2>&1
for d in "${SKILL_HOMES[@]}"; do
  [ "$d" = ".cursor" ] && continue # cursor 是预置的外来目录，off 不该动它
  [ ! -e "$WORK/home/$d/skills/greet" ] || fail "off 后 skills 还在：$d"
done
for f in "${MCP_FILES[@]}"; do
  grep -q "all-agents-mcp-probe" "$WORK/home/$f" && fail "off 后 MCP 条目还在：$f"
done
[ -f "$WORK/home/.cursor/skills/greet/user.txt" ] || fail "off 误删外来内容"
echo "PASS sync off 清干净"

echo ok
