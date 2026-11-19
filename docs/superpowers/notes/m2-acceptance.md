# M2 验收记录（Task 16）

日期：2026-11-20 · 分支 `m2-capture`（HEAD 60e0eec）· 本机执行

环境：Go 1.27.4；server 二进制 `-o /tmp/lumen-server.exe`（webdist 已构建后重编，embed 为真实前端）；
CLI `-o /tmp/lumen.exe`（仅用于确认 watch 依赖真实 keyring，未实际跑 login）。
数据目录 / 配置目录 / 假 home 全部在 `%TEMP%\lumen-acc\`，未触碰真实
`~/.codex`、`~/.claude`、`~/.config/lumen`、`%LOCALAPPDATA%\Programs\lumen`。

server：`LUMEN_SECRET=acceptance-secret /tmp/lumen-server.exe -data <tmp>/data -addr 127.0.0.1:3994`（后台）。
seed：`/tmp/lumen-server.exe -data <tmp>/data -seed-admin admin:acceptpass123` → `seeded user "admin" role=admin`。

watcher 驱动方式：`lumen watch` 的 token 只能来自 OS keyring（`client.LoadAuth` 硬编码
`KeyringStore`，无环境变量覆盖），为不污染本机凭据管理器，用一个一次性 Go 程序直接调
`watcher.Run(context, Config{ServerURL, Token, CodexDir, ClaudeDir, Once: true})` —— 走的是
真实 watcher 管线（discover → 去抖状态机 → convert → redact → upload → commit 回读），
仅绕过 keyring 读取。程序放在仓库内临时目录 `tmp-acceptance/`（`internal/` 包无法从模块外
import），运行后已删除，未提交。

| # | 场景 | 结果 | 证据摘要 |
|---|------|------|----------|
| 1 | 密码登录 + 成员账号 | **PASS** | admin 登录 200（token 64 字符，role=admin）；`POST /api/admin/users` 建 bob/memberpass123 → role=member；bob 登录 200；错误密码 401 invalid_credentials |
| 2 | CLI 登录（device flow） | **PASS**（API 级） | `POST /api/device/code` → user_code=4JKDR9XL；批准前轮询 → 400 authorization_pending；admin 批准 `POST /api/device/approve` → ok；再轮询 → 200 token；该 token 调 `/api/me` 返回 admin。keyring 落盘 + 浏览器整链留待用户实机验证 |
| 3 | 真实 Codex 会话自动上传 | **PASS** | 从真实 `~/.codex/sessions/2026/11/18/` 复制 2 个 rollout（只读复制）进假 home，watcher --once → 两条 `status=created`（27 条消息 / 7 条消息）；repo 归属 `github.com/jige27073-gif/test-team-ai`（真实 origin 解析）；totalTokens 600911 / 30230 |
| 4 | 真实 Claude Code 会话 | **PASS** | 复制真实 `~/.claude/projects/…test-team-ai-2/` 2 个 jsonl → `status=created`（30 / 18 条消息）；消息含 user/thinking/agent/tool-call，工具 Read/Write/Skill/PowerShell/Bash；repo 归属同上（该目录 origin 即 test-team-ai）；totalTokens 341142 / 194392 |
| 5 | 权限矩阵 | **PASS** | bob（member）`GET /api/transcripts` → 0 条；bob 取 admin 的详情 → 404 not_found；无 token → 401；admin → 全部 5 条。注：repo 级 ACL 授予 API（`PUT /api/admin/acl`）属 M3，本期仅验证默认拒绝语义；`db.GrantRepoAccess` 原语有单元测试 |
| 6 | 详情页 | **PASS**（数据层 + 静态服务） | `GET /api/transcripts/{id}`：codex 明细 12 个 tool-call（Bash/Edit），tokenUsage.totalTokens=600911，git.repo/branch 齐；claude 明细 thinking/agent/tool-call 齐。`/`、`/t/<id>`、`/device`、`/login` 均 200 index.html，hash 资产 js/css 200。渲染器视觉（折叠/diff/bash 卡片）留待浏览器人工检查 |
| 7 | commit 关联 | **PASS** | codex 会话详情 commits=[749340c "feat: helloworld 控制台输出添加时间戳"、0810667 "chore: 更新测试文件…"]，claude 两条各 1 commit（7ce4ee6 / e86421e），sha/branch/title 齐。重复 --once 两轮后 commit 行仍 4 条，无重复（本地 KnownCommit 去重 + 服务端幂等）。小文件 5e4384d1 的 `[main …]` 文本出现在 event_msg，无配对 function_call → 不上报，语义正确（同 commit 已归另一 transcript） |
| 8 | 脱敏端到端 | **PASS** | 造合成 claude 文件（Bash `cat .env`，tool_result 含 `API_KEY=sk-ant-api03-…` 与 `password=abcdef1234`）→ watcher 上传后存储详情：stdout 整段 `*` 遮蔽，全文无 sk-ant / 无明文 password；agent 正文完整保留；JSON 往返有效（服务端 zod…即 Go 端校验接受）。附带验证计价：model=claude-sonnet-4-5 → costUsd=0.00195（300 in×$3/M + 70 out×$15/M，精确）。真实会话 costUsd=0 属预期：模型 zcode/GLM-5.3-Flash 不在价表（未知模型计 0 是既定语义） |
| 9 | 幂等 | **PASS** | 原样再跑 2 轮 --once：列表恒 5 条、0 重复 transcriptId、全部行 sha256+updatedAt 不变（指纹跳过，无重复行，UNIQUE(user_id+transcript_id) 兜底）。续聊场景：给合成会话追加 1 条记录再跑 → `status=updated`，仍是 1 行，updatedAt 变化，messageCount 3→4 |
| 10 | 双击引导 + 自启 | **DEFERRED** | 涉及真实安装路径与机器状态（复制到稳定路径、注册自启、拉起常驻），留给用户实机验证 |

## 发现的问题

无需修复的缺陷。两点记录在案：

- **`lumen watch` 无 token 注入口**（keyring 硬编码）：自动化验收需一次性 Go 程序直调
  `watcher.Run`。可作为后续小改进（如 `LUMEN_TOKEN` 测试环境变量），本期未改码。
- **未知模型 costUsd=0**（真实会话走 zcode 代理模型）：既定语义，价表覆盖
  claude/gpt 系列，计价管线由合成会话（claude-sonnet-4-5）验证非零且金额精确。

## 覆盖范围外（用户实机验证清单）

1. `lumen login` 完整浏览器授权 + token 落 OS keyring（Windows 凭据管理器）。
2. `/device`、`/t/<id>` 详情页渲染器视觉效果（折叠 / markdown / diff / bash 卡片）。
3. `lumen install` 双击引导 → 复制稳定路径 → 开机自启 → 常驻采集。
