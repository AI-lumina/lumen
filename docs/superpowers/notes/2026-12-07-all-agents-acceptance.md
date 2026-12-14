# 全工具资源分发验收记录（2026-12-07）

计划：`plans/2026-12-07-lumen-all-agent-distribution.md`。范围：skills 24/25、MCP 22/25、部分成功状态、25 家冒烟与前端展示。

## 1. 自动化结果

| 项 | 结果 |
|---|---|
| `go vet ./...` | 通过 |
| `gofmt -l .` | 空 |
| `go test ./... -count=1` | 全绿（含 agentcfg / library / api / db / reconcile / uiconsole） |
| web `tsc --noEmit && vite build` | 通过 |
| `scripts/all-agents-smoke.sh` | 末行 `ok`：24 个 skills 落点、22 个 MCP 文件、幂等、部分成功、off 清干净 |
| 22 家 MCP 写→读闭环 | 每家 stdio + http，读回 canonical sha 与写入一致 |
| 旧服务端降级 | `TestRegisterFallsBackToLegacyAgents`：第一次 25 家被 400，第二次只带 claude/codex 成功 |
| 迁移 0005 | `device_installs` 重建后接受 `partial`，schema 版本 5 |

## 2. 落地内容

- `internal/agentcfg/agents.go`：25 家 `AgentSpec`，路径两种基准（工具家目录 / `~/` 用户家目录），逐通道证据 V/S/A/N。
- `internal/configedit/jsonpath.go`：多级 JSON 键、JSONC/JSON5 严格化（注释与尾逗号替换成空格，不整文件重写）。
- `internal/configedit/yaml.go`：YAML 顶层映射/列表的整块替换、读回与枚举；拒 tab。
- `internal/agentcfg/mcp_formats.go`：13 个格式族的 render/parse；`mcp_write.go` 分派与备份/原子写。
- `internal/library`：`OwnSkillsDirs` 逐落点建链接、MCP 逐 agent 写入、`partial` 状态、`agent_entries` 逐 agent 记账；卸载按逐 agent sha 判断「还是 lumen 写的那份」。
- 服务端：`share.SupportedAgents` 25、`InstallStates` 加 `partial`、迁移 0005、`GET /api/agents`。
- 网页：设备行的 agent 标签（25 家）、`partial` 徽标、`assumed` 路径的「≈」提示。
- `lumen mcp install/uninstall/status`：从两家扩到 22 家；`--print` 给出两种参考形状。

## 3. 显式裁决与上限

1. **OpenClaw 的 skills 不投递**：它的技能目录跟随会话工作区，没有固定用户级落点；MCP 正常。
2. **JoyCode 无 MCP；Trae / Trae CN 用户级无 MCP**（只有项目级 `.trae/mcp.json`，v1 不做项目级）。
3. **A 级路径照写**（用户裁决全覆盖），但 `GET /api/agents` 暴露证据级别，网页标「≈」，`LUMEN_AGENTS_SKIP=<id,...>` 可逐个关闭（检测、扫描、安装都不碰）。
4. **WorkBuddy 活根**未实现：按 `~/.workbuddy` 写，未按 `last-launch.json` 在 `.workbuddy` / `.workbuddy-ai` 间选择。
5. **Hermes profiles / OMP profile** 未接入：先按 `HERMES_HOME` / `~/.omp/agent`。
6. **Qoder 的 JSONC 注释会丢**（与 hook 安装同款）；OpenClaw 的 JSON5 只接受能严格化的文件，否则备份后拒绝，不整文件重写。
7. **DSH 的服务器名只收 `[A-Za-z0-9_-]{1,32}`**，不合规的分享名在该工具按失败跳过，其余照装。
8. **部分成功不是回滚**：一个工具写失败/冲突，其他工具保留已装内容；状态 `partial` + detail 列出冲突/失败项。

## 4. 真机手测（DEFERRED-USER）

自动化用的是临时 HOME 与真实二进制，只证明「落点与格式正确、幂等、可卸载」；**没有在 25 个真实工具里逐个确认工具会读取**。每家一行，按此清单走：

| 工具 | 装 | 工具里能列出 skill / MCP | 卸载 |
|---|---|---|---|
| Claude Code | `lumen sync` | skill 列表 / `claude mcp list` | `lumen sync off` |
| Codex | 同上 | `codex` 内 skill / MCP | 同上 |
| Cursor | 同上 | Settings → MCP / Rules | 同上 |
| Copilot CLI | 同上 | `copilot` 内 skill / MCP | 同上 |
| CodeBuddy / WorkBuddy | 同上 | 技能面板 / MCP 设置 | 同上 |
| Qoder / Qoder CN | 同上 | 设置里的 MCP / rules | 同上 |
| Kiro | 同上 | steering / MCP | 同上 |
| Trae / Trae CN | 同上 | skills（用户级 MCP 不支持） | 同上 |
| ZCode | 同上 | `config.json` 的 mcp.servers / skills | 同上 |
| Oh My Pi / Pi | 同上 | `mcp.json` / skills | 同上 |
| OpenCode | 同上 | `opencode` 的 MCP / skill | 同上 |
| Muse | 同上 | settings / skills | 同上 |
| Antigravity | 同上 | `mcp_config.json` / skills | 同上 |
| Hermes | 同上 | `config.yaml` 的 mcp_servers / skills | 同上 |
| DSH | 同上 | `cordis.patch.yml` 的 insert / skills | 同上 |
| OpenClaw | 同上 | 仅 MCP（skills 不支持） | 同上 |
| JoyCode | 同上 | 仅 skills | 同上 |

优先顺序：Claude Code、Codex、Cursor（计划要求）→ 团队最常用的 3 家 → 其余。
