# 全工具资源分发实施计划（25 家）

> 用户裁决（2026-12-07）：技能与 MCP 的团队分发要覆盖全部受支持工具，不做「先 5–6 家」的裁剪版。
> 设计事实源：`specs/2026-11-27-lumen-share-design.md` §3.2/§7、`specs/2026-12-04-lumen-stage2-sync-design.md`；
> 本文件是两者的补遗：把「两家硬编码」改成「25 家描述表 + 格式族」，并定义部分成功语义。
> 工具事实取自 teamai-cli 的 `packages/tool-*/src/definitions.ts` 与 `docs/guide/tool-support.md`（只借事实，不抄代码）。

## 0. 范围

**做**：

- `lumen sync`（git 团队仓库）与分享 S3 安装引擎，同一套描述表覆盖 **25 个工具**。
- **skills**：24 家（OpenClaw 的技能目录跟随会话工作区，没有固定用户级落点，v1 明确不支持）。
- **MCP**：22 家（JoyCode 无 MCP 通道；Trae / Trae CN 用户级无 MCP，只有项目级 `.trae/mcp.json`，v1 不做项目级）。
- `lumen mcp install` 复用同一写面，从两家扩到全部 22 家。
- 设备清单、共享页、安装状态上报显示全部 25 家；未验证通道带徽标。

**不做**（与本计划无关，别顺手加）：

- rules / culture / agents / workflows / env / models（见对比结论，属另一条产品线）。
- 项目级安装（`.cursor/`、`.trae/`、`.codex/` 等 workspace 落点）。
- 工具实例（teamai 的 `tools/<name>.yaml` 自定义实例）。
- 非用户家目录的安装（服务账号、系统级路径）。

## 1. 关键决策

| # | 决策 | 理由 |
|---|---|---|
| D1 | **描述表是唯一事实源**：`internal/agentcfg/agents.go` 的 `Agents []AgentSpec`；`hookcap.Tools` 的 25 个 ID 与它做锁定测试 | 约束 6「agent 的描述是数据，不是代码」；新增工具只改表 |
| D2 | **证据分级 V/S/A/N**：V=真机或现有实现验证；S=工具源码/官方文档；A=按家目录约定推断、未验证；N=该工具没有这个通道 | 25 家里必然有推断项，必须让用户看见「未验证」，而不是假装都验证过 |
| D3 | **A 级也写**（用户裁决「全都做」），但：清单 `unverified: true`、网页徽标、`lumen doctor` 警告、`LUMEN_AGENTS_SKIP=<id,...>` 可逐个关掉 | 全覆盖与「不污染用户目录」的折中：写，但可发现、可退出 |
| D4 | **部分成功**：新增安装状态 `partial`。一个工具写失败/冲突，不阻断其他工具；账本记每个工具的结果 | 25 家后「全有或全无」会让一个坏配置拖死整台设备 |
| D5 | **落点去重**：共享 skills 目录（`~/.agents/skills`、`~/.claude/skills`）只建一次链接，`Agents` 记全所有能看到的工具 | 现在 `LinkSkill` 逐 agent 建链接，25 家会自己和自己冲突 |
| D6 | **写入族而非 25 份代码**：13 个格式族（claude/cursor/agy/pi/muse/buddy/copilot/opencode/openclaw/hermes/dsh/codex/zcode），族内用开关表达差异 | 形状差异集中在 `agentcfg`，机制仍在 `configedit` |
| D7 | **保格式策略**：JSON 走字节 splice；JSONC（Qoder）剥离注释后 splice，注释会丢（与 hook 安装同款，`Note` 里写明）；JSON5（OpenClaw）只接受「去注释/去尾逗号后是严格 JSON」的文件，否则备份 + 拒绝，不改写；YAML（Hermes/DSH）只做顶层块的整块替换 | 不引新依赖；解析不了就停，绝不重写整个配置 |
| D8 | **旧服务端兼容**：客户端先读 `/api/me` 的 `supportedAgents`；旧服务端只认两家时，**本地仍装全量，只上报两家** | 服务端与客户端不必同版本升级；上报失败不能阻断本地落地 |
| D9 | **密钥仍是槽**：写入前解析；明文拒装、redact 闸门、账本不存明文这三条不变 | 现有安全模型不为扩面让步 |
| D10 | **账本按工具存条目指纹**：`installed` 新增 `agent_entries` JSON（agent → 写入条目的 canonical sha），MCP 的 `EntrySHA` 保留为兼容字段 | 同一 MCP 在 Claude 与 CodeBuddy 的条目形状不同，一个哈希无法判定「还是 lumen 写的那份」 |

## 2. 25 家矩阵

路径相对用户家目录；`HomeEnv` 非空时优先用环境变量顶替。证据：V 已验证 / S 源码或文档 / A 推断 / N 无此通道。

| ID | 工具 | Home | skills 落点 | MCP 文件 | MCP 族 | 传输 | 证据 | 备注 |
|---|---|---|---|---|---|---|---|---|
| `claude` | Claude Code | `~/.claude` | `.claude/skills` | `.claude.json` | claude | stdio/http/sse | V | 现有；配置锁 |
| `codex` | Codex CLI | `~/.codex` | `.codex/skills` + `.agents/skills` | `.codex/config.toml` | codex | stdio/http | V | 现有；共享目录 |
| `claude-internal` | Claude Code (internal) | `~/.claude-internal` | `.claude-internal/skills` | `.claude-internal.json` | claude | stdio/http/sse | A | MCP 路径未验证 |
| `tclaude` | tclaude | `~/.tclaude` | `.tclaude/skills` | `.tclaude/settings.json` | claude | stdio/http/sse | A | 同上 |
| `codex-internal` | Codex (internal) | `~/.codex-internal` | `.codex-internal/skills` | `.codex-internal/config.toml` | codex | stdio/http | A | 同上 |
| `tcodex` | tcodex | `~/.tcodex` | `.tcodex/skills` | `.tcodex/config.toml` | codex | stdio/http | A | 同上 |
| `cursor` | Cursor | `~/.cursor` | `.cursor/skills` | `.cursor/mcp.json` | cursor | stdio/http/sse | S | 远端条目省略 `type` |
| `copilot` | GitHub Copilot CLI | `~/.copilot` | `.copilot/skills` | `.copilot/mcp-config.json` | copilot | stdio/http/sse | V | `type: local/http` + `tools:["*"]` |
| `joycode` | JoyCode | `~/.joycode` | `.joycode/skills` | — | none | — | A/N | 无 MCP 通道 |
| `qoder` | Qoder | `~/.qoder`（`QODER_CONFIG_DIR`） | `.qoder/skills` | `.qoder/settings.json` | claude | stdio/http/sse | S | JSONC，注释会丢 |
| `qoder-cn` | Qoder CN | `~/.qoder-cn`（`QODERCN_CONFIG_DIR`） | `.qoder-cn/skills` | `.qoder-cn/settings.json` | claude | stdio/http/sse | S | 同上 |
| `kiro` | Kiro | `~/.kiro` | `.kiro/skills` | `.kiro/settings/mcp.json` | claude | stdio/http/sse | S | — |
| `trae` | Trae | `~/.trae` | `.trae/skills` | —（用户级无） | none | — | A/N | 项目级 `.trae/mcp.json` 留后 |
| `trae-cn` | Trae CN | `~/.trae-cn` | `.trae-cn/skills` | —（用户级无） | none | — | A/N | 同上 |
| `zcode` | ZCode | `~/.zcode` | `.zcode/skills` | `.zcode/cli/config.json` → `mcp.servers` | zcode | stdio/http/sse | S | 嵌套键 |
| `omp` | Oh My Pi | `~/.omp/agent` | `.omp/agent/skills` | `.omp/agent/mcp.json` | pi | stdio/http | V | `PI_CONFIG_DIR`/`PI_PROFILE` |
| `pi` | Pi | `~/.pi/agent`（`PI_CODING_AGENT_DIR`） | `.pi/agent/skills` | `.pi/agent/mcp.json` | pi | stdio/http | V | — |
| `codebuddy` | CodeBuddy | `~/.codebuddy`（`CODEBUDDY_CONFIG_DIR`） | `.codebuddy/skills` | 首个存在的 `.mcp.json` / `mcp.json` / `.codebuddy.json` | buddy | stdio/http/sse | V | first-existing |
| `openclaw` | OpenClaw | `~/.openclaw`（`OPENCLAW_STATE_DIR`） | —（跟随会话工作区） | `.openclaw/openclaw.json` → `mcp.servers` | openclaw | stdio/http/sse | S | JSON5；skills v1 不支持 |
| `hermes` | Hermes | `~/.hermes`（`HERMES_HOME`） | `.hermes/skills` | `.hermes/config.yaml` | hermes | stdio/http/sse | S | YAML；timeout 秒 |
| `dsh` | DeepSeek Harness | `~/.dsh`（`DSH_HOME`） | `.dsh/skills` | `.dsh/cordis.patch.yml` | dsh | stdio/http | S | patch insert；无 SSE |
| `workbuddy` | WorkBuddy | `~/.workbuddy` | `.workbuddy/skills` | 首个存在的 `.mcp.json` / `mcp.json` / `~/.codebuddy.json` | buddy | stdio/http/sse | V | 活根由工具决定 |
| `opencode` | OpenCode | `~/.config/opencode`（`OPENCODE_CONFIG_DIR`） | `.config/opencode/skills` + `.claude/skills` | `.config/opencode/opencode.json` | opencode | stdio/http/sse | V | `type: local/remote`、`environment` |
| `muse` | Muse Code | `~/.config/muse` | `.config/muse/skills` + `.agents/skills` + `.claude/skills` | `.config/muse/settings.json` | muse | stdio/http | V | 无 SSE |
| `agy` | Antigravity | `~/.gemini/config` | `.gemini/config/skills` + `.agents/skills` | `.gemini/config/mcp_config.json` | agy | stdio/http | V | 无 `type` 键 |

覆盖统计：skills 24/25，MCP 22/25；其中 V 级 10 家、S 级 8 家、A 级 7 家（含 4 家 MCP 路径推断）。

## 3. 写入族与形状

| 族 | 成员 | 关键差异 |
|---|---|---|
| `claude` | claude、claude-internal、tclaude、qoder、qoder-cn、kiro | `mcpServers`；stdio 不写 type，http/sse 写 type；Qoder 文件可能有注释 |
| `cursor` | cursor | `mcpServers`；stdio 无 type，远端也不写 type（url 推断） |
| `agy` | agy | `mcpServers`；绝不写 `type`（会告警） |
| `pi` | pi、omp | `mcpServers`；stdio/http |
| `muse` | muse | `mcpServers`；拒绝 SSE（会整个加载失败） |
| `buddy` | codebuddy、workbuddy | `mcpServers`；远端 `type`，可选 `timeout` |
| `copilot` | copilot | `mcpServers`；`type: local/http`，必须有 `tools:["*"]`，stdio 的 args 必写 |
| `opencode` | opencode | `mcp`；`type: local/remote`，stdio 的 `command` 是数组，env 叫 `environment`，`enabled: true` |
| `openclaw` | openclaw | `mcp.servers`；`transport` 显式（`streamable-http`），`requestTimeoutMs`；HTTP 条目不得带 stdio 字段 |
| `hermes` | hermes | YAML `mcp_servers`；无 `transport` 即 Streamable HTTP，SSE 才写 `transport: sse`；timeout 秒 |
| `dsh` | dsh | `insert` 列表的一行：`{id, name: "@deepseek-ai/dsh-mcp-client", config:{transport, serverName, ...}}`；无 SSE |
| `codex` | codex、codex-internal、tcodex | TOML `[mcp_servers.<name>]`；stdio command/args/env，http url/http_headers |
| `zcode` | zcode | `mcp.servers.<name>` 嵌套键，其余同 claude |
| `none` | joycode、trae、trae-cn | 明确 unsupported，不写 |

传输能力矩阵进代码（`AgentSpec.Transports`）：不支持的传输在安装时返回 `unsupported`，不静默降级成别的传输。

## 4. 任务拆分

### Task 1：描述表与锁定测试

- 新增 `internal/agentcfg/agents.go`：`AgentSpec{ID, Name, HomeEnv, HomeRel, SkillsDirs, MCP{Mount, Format, NestedKey, JSONC, FirstExisting}, Transports, Evidence, Note}`；`Agents` 按 ID 排序。
- `hookcap.Tools` 的 25 个 ID 与 `agentcfg.Agents` 做**双向**锁定测试：数量相等、集合相等、ID 拼写一致（`omp` 不是 `oh-my-pi` 等）。
- 每个 spec 至少有一个通道（skills 或 MCP）；`N` 级不填路径；`A` 级必须有 `Note` 说明推断依据。
- 表快照测试：任何新增/删除/改路径都必须改测试，防止悄悄漂移。

**验收**：`go test ./internal/agentcfg` 全绿；25 行表与本文矩阵逐行对应。

**实施记录（2026-12-07）**：已落地 `internal/agentcfg/agents.go` + `agents_test.go`。路径只有两种基准：不带前缀 = 解析后的工具家目录（跟随 `HomeEnv` 搬迁），`~/` = 用户家目录（共享 skills、`~/.claude.json`、`~/.codebuddy.json`）。8 组锁定测试：25 家与 hookcap 双向一致（含展示名）、按 ID 排序、路径基准与形态、通道与证据一致性、非默认 MCP 键、传输能力（sse 子集）、共享 skills 目录、家目录根文件。全量 `go vet` + `gofmt` + `go test ./...` 全绿。

### Task 2：`configedit` 增强（机制层）

- `SetJSONPath(raw, path []string, value)` / `DelJSONPath`：多级对象，复用现有 scanner；ZCode 的 `mcp.servers` 用它。
- JSONC 容错：scanner 跳过 `//`、`/* */` 与尾逗号；splice 按原字节偏移，未改区域逐字节保留。注释会丢，调用方在 `Note` 声明。
- `SetYAMLTopMapEntry(raw, key, name, block []byte)` / `DelYAMLTopMapEntry`：只处理顶层 map（Hermes `mcp_servers`），块内按 2 空格缩进重写；其余内容逐行保留。
- `SetYAMLTopListEntry` / `DelYAMLTopListEntry`：DSH `insert` 顶层列表，按 `id` 定位。
- JSON5：先做「严格化探测」——去注释/尾逗号后能整体 `json.Valid` 才 splice；否则返回 `ErrUnsupportedSyntax`，**不动文件**。
- 所有出口保留现有 `jsonGate` / TOML 门禁；新增 YAML 门禁（解析失败拒绝）。

**验收**：每个函数一组表驱动测试（插入/替换/删除/空文件/坏文件/字节保留）；`TestJSONPathNested`、`TestJSONCCommentsPreservedOutsideTarget`、`TestYAMLTopMapBlockReplace`、`TestJSON5RefusesUnquotedKeys`。

### Task 3：MCP 渲染族与读回

- `internal/agentcfg/mcp_render.go`：13 个族的 `render` / `parse`，输入统一 `share.MCPSpec`。
- 每族一个 golden 测试：同一份 stdio 与 http 定义渲染出的字节完全固定；读回再渲染幂等。
- 传输校验：`muse`/`agy`/`dsh` 无 SSE，`codex` 无 SSE；不支持的传输返回 `unsupported`，并给出人话原因。
- 超时单位：`hermes` 秒、`openclaw` 毫秒、`buddy`/`copilot` 原值；只在有 `timeout` 时写。
- 读回：按族解析出 `[]share.MCPSpec`，供清单扫描与 `mcpIntact` 使用；解析失败只影响该工具。

**验收**：`TestMCPRenderGolden`（13 族 × 2 传输）、`TestMCPReadBack`、`TestUnsupportedTransport`。

**实施记录（2026-12-07）**：22 家写→读闭环（stdio + http）且 canonical sha 一致；形状测试锁住 copilot/opencode/openclaw 等易错键。

### Task 4：`agentcfg` 表驱动重构

- `Config` 从四个字段改为 `Homes map[string]string` + `StateHome`；保留 `Fill()` 的推导顺序：`HomeEnv` → `HomeRel` → 默认。
- `Detected()`：home 目录存在即算；`SkillsDirs(agent)` 返回去重后的绝对路径；`ReadsSharedSkills` 改成描述表字段。
- `WriteMCP` / `ReadMCP` 按 `MCP.Format` 分派；`SupportsSSE` 改成查 `Transports`。
- `SkillConflicts` 按「每个真实落点只查一次」去重；返回 `agent → 冲突路径`，不再是一个大字符串。
- 保留旧字段一个版本作为兼容别名（只读），调用方逐个迁移，最后删。

**验收**：现有 Claude/Codex 的 21 个包测试不改断言全绿；新增 `TestDetectedAll25`、`TestSkillsDirsDedup`。

**实施记录（2026-12-07）**：`Config{UserHome,Homes,Skipped}` 表驱动；`SkillsDirs`/`OwnSkillsDirs`/`MCMPaths`/`Home`/`Detected`；`LUMEN_AGENTS_SKIP` 接线；旧字段 ClaudeDir/ClaudeJSON/CodexDir 保留兼容。

### Task 5：`library` 接线（安装/卸载/扫描/上报）

- `Scan`：遍历 25 家；共享目录按 real path 归并，`Agents` 记全。
- **skill 安装**：先算「唯一落点集」（real path 去重）；逐落点建 junction/symlink；每个落点失败只记该落点与其工具，已成功的保留；全部成功 = `ok`，部分 = `partial`，全失败 = `conflict`/`failed`。
- **MCP 安装**：逐工具写入；账本 `agent_entries` 记每个工具的条目 sha；部分成功同上。缺密钥槽仍整体 `needs_secret`（所有工具都写不了）。
- **卸载**：按账本 `LinkPaths` 与 `agent_entries` 逐工具删；删不掉的记 `partial` 并保留账本。
- **`mcpIntact`**：按 `agent_entries` 逐工具核对，不再用单一 `EntrySHA`。
- **上报**：`InstallReport.State` 支持 `partial`；旧服务端不认时降级成 `ok` 并带 detail（D8）。

**验收**：`TestInstallAll25`（假 HOME）、`TestPartialOnOneConflict`、`TestSharedSkillsLinkedOnce`、`TestUninstallAll25`、`TestMCPIntactPerAgent`。

**实施记录（2026-12-07）**：`partial` + 逐落点/逐 agent 失败分桶；`agent_entries` 逐 agent 记账；卸载与对账按 agent sha 判定；扫描走 `SkillsDirs` 去重。

### Task 6：服务端与网页

- `share.SupportedAgents` 扩到 25；`/api/device/register`、catalog、install 的白名单同步。
- 新增 `GET /api/agents`：id、name、skills/MCP 通道、证据级别、传输；供网页渲染与客户端启动时校验。
- 迁移 `0005_partial_state.sql`：`device_installs.state` 的 CHECK 加 `partial`（SQLite 需重建表），`share.InstallStates` 同步。
- 网页：Shares 页的「安装到」与 Device 页的工具列表改成分组（已验证 / 文档 / 推断）、折叠、`未验证` 徽标；七态徽标加 `partial`。
- `lumen mcp install` 扩到 22 家；`--print` 按族打印可选片段。

**验收**：`TestSupportedAgents25`、`TestRegisterUnknownAgent`、`TestInstallStatesPartial`；网页 `tsc + build`；浏览器走查 25 家列表。

**实施记录（2026-12-07）**：`SupportedAgents` 25、迁移 0005、`GET /api/agents`、网页 25 家标签 + `partial` + `≈`；`lumen mcp install/uninstall/status` 扩到 22 家。

### Task 7：25 家冒烟世界

- `scripts/all-agents-smoke.sh`：临时 HOME 下造 25 个工具目录与配置文件（数据驱动，不手写 25 份），本地 bare origin 放 1 个 skill + 1 个 stdio MCP + 1 个 http MCP。
- 断言：
  1. 24 个 skills 落点都有链接，共享目录只有一份；
  2. 22 个 MCP 文件都有条目，形状按族断言（`jq` / 原生 Go 探针，不引 yq）；
  3. 再跑一轮字节级无变化（幂等）；
  4. 预置一个同名 skill 目录 → 该工具 `partial`，其余工具 `ok`；
  5. `lumen sync off` 后全部清掉，账本为空。
- 真机矩阵：Claude Code、Codex、Cursor 三家必须真跑；其余 22 家进 `notes/*-acceptance.md` 的 DEFERRED-USER 清单（每家一行：装 → 工具里能否列出 → 卸载）。

**验收**：冒烟末行 `ok`；真机三家通过；DEFERRED 清单完整。

**实施记录（2026-12-07）**：`scripts/all-agents-smoke.sh` 末行 `ok`（24 skills / 22 MCP / 幂等 / 部分成功 / off）；真机三家未跑，进 DEFERRED。

### Task 8：文档与验收

- `AGENTS.md`：命令、目录、约束（部分成功、证据级别、去重）更新。
- `USAGE.md`：团队仓库布局、支持工具表、未验证通道的说明与关闭方式。
- 分享设计 §3.2 的「两家」表替换为本文矩阵（或注明以本文为准）。
- `docs/superpowers/notes/2026-12-07-all-agents-acceptance.md`：自动化结果、真机结果、显式裁决、DEFERRED。

## 5. 风险与对策

| 风险 | 对策 |
|---|---|
| 推断路径写进用户目录，工具并不读 | 只写已存在的 home；A 级标记 `unverified`；`doctor` 警告；`LUMEN_AGENTS_SKIP` 退出；删除时只删账本记过的路径 |
| JSONC/JSON5/YAML 改写破坏原文件 | 只做最小 splice；解析失败备份 + 拒绝；不整文件重写；测试断言「非目标区域逐字节一致」 |
| 25 家共享目录重复建链接 | 先算唯一 real path 集，再落盘；账本 `LinkPaths` 去重 |
| 一家坏配置拖死整台设备 | `partial` 状态 + 逐工具记账；失败工具下轮重试 |
| 旧服务端拒收新 agent | D8 降级上报；本地不阻断 |
| 真机验证量太大 | 冒烟覆盖格式与幂等，真机只验「工具能否列出」；其余 DEFERRED 明确列出 |

## 6. 验收清单

- [x] A1 25 个 ID 与 hookcap 表双向一致，表快照测试通过。
- [x] A2 13 个格式族 golden + 读回幂等；不支持的传输返回 `unsupported`。
- [x] A3 假 HOME 全量冒烟：24 skills、22 MCP、幂等、卸载干净。
- [x] A4 部分成功：一个工具冲突不影响其余，状态 `partial`。
- [x] A5 Claude/Codex 既有行为零回归（21 包测试不改断言）。
- [x] A6 服务端接受 25 家；旧服务端降级路径有测试。
- [x] A7 网页显示分组与未验证徽标；`partial` 有徽标。
- [ ] A8 真机 Claude/Codex/Cursor 三家能列出团队 skill 与 MCP（DEFERRED-USER，见 acceptance 记录 §4）。
- [x] A9 文档与 DEFERRED 清单完整。
- [x] A10 `go vet` + `gofmt` + `go test ./...` + web `tsc`/build 全绿。

## 7. 实施顺序与提交拆分

1. Task 1（描述表 + 测试）——纯数据，先锁事实。
2. Task 2（configedit 机制）——独立可测，不动业务。
3. Task 3（渲染族）——依赖 1/2，golden 驱动。
4. Task 4（agentcfg 重构）——保持两家回归。
5. Task 5（library 接线）——功能主体。
6. Task 6（服务端/网页）——可与 5 并行。
7. Task 7（冒烟/真机）。
8. Task 8（文档/验收）。

每步一个原子提交，提交信息按 `feat: <中文描述>`；Task 5 与 Task 6 分开提交，避免「状态机 + 界面」混在一个 diff 里。
