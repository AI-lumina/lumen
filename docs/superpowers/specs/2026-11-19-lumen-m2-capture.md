# Lumen M2（采集闭环）设计文档

**日期**：2026-11-19
**状态**：待用户审阅
**前置**：M1 已合并 main（7b95752）——认证/device flow/ingest/commit-track/ACL 谓词已交付
**Spec 总纲**：`2026-11-19-lumen-design.md` §11 M2 行

---

## 1. 目标与范围

让 lumen 端到端跑起来：**真实 agent 会话 → watcher 自动采集 → 服务端入库 → 前端可视化**，验收通过后即可替换 agentlogs fork。

不在 M2 范围（按总纲）：GitHub OAuth 与 admin 后台 UI（M3）、渲染器全家桶/统计页/打包分发（M4）。

## 2. 澄清期决策（未逐条问答，按推荐默认执行，可随时纠偏）

| 决策点 | 采用 | 理由 |
|---|---|---|
| 前端范围 | 可用版：登录 + /device + 列表（筛选/搜索）+ 详情（折叠/markdown/diff/bash/工具卡片） | 贴合「最小前端」边界；渲染器全家桶归 M4 |
| 解析器策略 | Go 语义化精简重写 + agentlogs fixtures golden test 对照 | 忠实翻译 3900 行 TS 会带入复杂度债；lumen 设计要求计价收口单点 |
| 客户端命令面 | login/status/watch/install/upload/allow/deny | allow/deny 便宜且承载隐私默认（denylist 模式） |
| M2 部署目标 | 本机 lumen-server 联调 | 生产部署（域名/Docker）由用户后续决定 |

## 3. 消息类型与解析器（internal/transcript/）

### 3.1 消息联合（补齐 M1 的 RawMessage 占位）

```go
type Message struct {
  Type      MessageType // user | agent | thinking | tool-call | command | compaction-summary
  Text      string      // user/agent/thinking/compaction
  Variant   string      // user: "steering"
  ToolName  *string     // tool-call
  Input     json.RawMessage
  Output    json.RawMessage
  Error     *string
  Timestamp *time.Time
  Model     *string
}
```

### 3.2 两家解析器重写要点（做减法）

| 来源 | agentlogs 行为 | lumen M2 |
|---|---|---|
| claudecode | sidechain 丢弃、双写去重、系统注入启发式、命令两阶段合并、Edit old/new→diff 改写 | 全部保留（正确性核心）；去重键用记录 uuid（fork 审核修正） |
| codex | shell→工具重建 + token 增量推算 | 重建裁剪至高频路径（cat→Read、rg→Grep、apply_patch→Edit），其余保持 Bash；usage 优先 event_msg 的 token_count 增量 |
| 计价 | 5 处复制 | `usage.go` 单点：解析器只报原始五路；价表为内嵌静态 JSON（从 LiteLLM 上游表手工提取常用 ~50 模型，随代码更新；无运行时拉取，找不到定价记 0 并在 transcript 标注 unpriced） |

### 3.3 golden test

- 数据：从 `agentlogs/fixtures/{claudecode,codex}` 拷入 `internal/transcript/testdata/`
- 断言：消息序列（type+toolName 串）、统计字段容差比对、脱敏前后对照（.env 场景）——非逐字节一致，容忍口径修正

## 4. 脱敏（internal/redact/）

- 敏感文件规则 45 条全量移植（.env*/SSH key/.aws/credentials/.npmrc/kubeconfig 等；Read/Write/Edit/Bash 命令触及四种场景，Bash stdout 整段遮蔽 + Edit diff 遮蔽——fork 已验证规则）
- 密钥正则精选 ~200 条（AI 厂商/JWT/GitHub PAT/数据库连接串等高频），由 agentlogs 的 secret-patterns 精选移植；M3 评估是否全量 1648 条
- 全部在客户端上传前执行；等长替换保持 JSON 结构

## 5. watcher 与 CLI

### 5.1 watcher（internal/watcher/）

```
state.go     五态机：record → wait → ready → (上传) → skip-uploaded；变化即 reset
discover.go  两家文件发现（排除 .zst 归档）；mtime 粗排 limit 200 + --backfill 全量
upload.go    multipart 客户端：Bearer + sha256 + blob:* 字段（对接 M1 ingest 协议）
commit.go    commit 回读：claude tool_use/tool_result 配对 + codex function_call/output 配对
             → [branch sha] title → POST /api/commit-track，sha 持久化去重
watch.go     主循环：10s 轮询、2 轮稳定防抖、未登录整轮跳过（warn 一次）、
             连续失败指数退避（上限 60s）、本地端口单例锁
```

### 5.2 客户端本地状态

| 数据 | 存储 |
|---|---|
| token | OS keyring（go-keyring / Windows Credential Manager） |
| 指纹 / commit sha | `%LOCALAPPDATA%\lumen\state.db`（SQLite，modernc 复用） |
| allow/deny | `~/.config/lumen/settings.json`（人类可编辑） |

### 5.3 CLI（cmd/lumen，stdlib flag 手写子命令分发，不引 cobra）

```
lumen                # 双击引导：已登录→install；未登录→login→install→Enter 关闭
lumen login <host>   # device flow → /device 页 Approve → token 入 keyring
lumen status         # 登录态 + watcher 进程 + 最近上传
lumen watch [--once|--interval|--backfill]
lumen install        # 自举到 %LOCALAPPDATA%\Programs\lumen\ + HKCU Run + 拉起（幂等）
lumen upload [file]
lumen allow / deny   # 当前目录 git remote → settings.json（denylist 默认）
```

相对 fork 的简化：零 hook 注册、零 bash 依赖；自举保留（Run 键需稳定路径）。

## 6. 服务端增量（M2 补读路径）

```
GET /api/repos                     我可见的仓库（owner/admin/ACL）
GET /api/transcripts?repo=&cursor= 列表（CanSee 过滤 + keyset 分页）
GET /api/transcripts/{id}          详情（读回 storeTranscriptJSON 落盘 JSON）+ commits
GET /api/blobs/{sha256}            blob 内容（CanSee 关联校验；checkBlobRefs 同步 ACL 化）
```

## 7. 前端（web/）

React 19 + Vite + TanStack Query + React Router + Tailwind + shadcn/ui；`go:embed` 内嵌，dev 模式 Vite proxy。

```
/login    密码表单（OAuth 按钮位 M3）
/device   授权页：8 位码 + Approve/Deny（CLI 登录硬依赖）
/         列表：时间线 + 仓库筛选 + 搜索 + 无限滚动
/t/:id    详情：消息流折叠分段 + markdown + 工具渲染注册表
          （toolName→renderer：diff/文件/grep/bash/todo + JSON 兜底）+ 侧栏 commits
```

## 8. 验收标准（全过才算 M2 完成）

| # | 场景 | 预期 |
|---|---|---|
| 1 | 本机 server + seed-admin + 创建成员 | 密码登录成功 |
| 2 | `lumen login` + 浏览器 Approve | token 入 keyring，status 已登录 |
| 3 | test-team-ai-2 真实 Codex 会话（编辑+commit） | ~30s 自动上传，列表出现 |
| 4 | Claude Code 会话同样验证 | 两家解析器真实数据通过 |
| 5 | 权限矩阵 | admin 全见；成员只见自己；`PUT /api/admin/acl` 后立见 |
| 6 | 详情页 | 折叠/markdown/diff/bash/工具卡片正确 |
| 7 | commit 关联 | 侧栏 `[main abc] title` |
| 8 | 脱敏 | `cat .env` 输出全 `*` |
| 9 | 幂等 | 会话续聊 3 轮，列表 1 条，updated_at 变 |
| 10 | 双击 exe | 引导 → 自启生效 |

## 9. 任务分组（供实施计划拆解）

① 消息类型 + 两家解析器 + golden → ② redact → ③ 服务端读端点（含 blob ACL）→ ④ watcher 四模块 → ⑤ CLI + keyring → ⑥ 前端四页 → ⑦ 联调验收。

## 10. 新增依赖

`github.com/zalando/go-keyring`（keyring）；前端侧 Vite/React/Tailwind/shadcn（Node/Bun 工具链——本机已有 Bun 1.4.4）。
