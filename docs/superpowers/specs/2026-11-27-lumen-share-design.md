# Lumen Skill / MCP 分享与跨机安装设计文档

**日期**：2026-11-27
**状态**：待用户审阅
**前置**：ZCode 会话采集已合并 main（587f505）——watcher、ingest、ACL、blob、keyring、密码登录与 device flow 均已交付
**性质**：新增第四个子系统。lumen 第一次**写用户的 agent 配置**（此前只读会话文件），范围从"观测"扩到"分发"。三条架构约束全部沿用：仍是纯 watcher、不注册 hook；为分享资源新增一个与 `TranscriptCanSeeSQL` 平行的单点可见性谓词（§6）；wire 类型两端共享（§4）。

---

## 1. 背景与目标

用户需求原话——**"lumen 实现 skill 和 mcp 的跨机同步，用户登录服务端后，可以在服务端网页对 skill 和 mcp 的分享进行开启/关闭，开启分享的，会出现在 skill/mcp 分享列表，可以供其他用户客户端同步。"**

skill 和 MCP 的配置散落在每个人的机器上（`~/.claude/skills`、`~/.codex/config.toml` 等），换一台电脑或新人入职都要手工搬运。magpie 用"中央库 + WebDAV/S3 整库加密同步"解决了个人多机，但它要求每个人自己配网盘，也没有团队的权限模型。lumen 已有服务端、登录和设备授权，由服务端做中转是现成的路。

目标六条：

1. **看得见**：登录网页就能看到自己各台设备上的 skill 和 MCP。
2. **分享可控**：在网页上对任意一项开启或关闭分享；开启的进分享列表，关闭即从列表消失。
3. **自动安装**：接收者在网页点"安装"，其设备上的客户端自动取回并写进本机 agent 配置，不再手工复制粘贴。
4. **密钥不出机**：MCP 的密钥值永不上传服务端。
5. **不伤本机**：只动 lumen 自己写进去的东西，用户手写的 skill 和配置永不被覆盖或删除。
6. **不拖累采集**：分享功能的任何失败都不影响会话采集。

非目标：

- 客户端 GUI、托盘、本地 HTTP 服务。界面只在服务端网页，本机操作用最小 CLI。
- ZCode，以及 Codex / Claude Code 之外的 agent。
- 项目级配置（仓库里的 `.claude/skills`、`.mcp.json`）。只做用户级。
- **分享即自动落到全员机器、管理员强制安装。** 分享只让内容进列表；落到哪台设备，由那台设备的主人在网页上点。
- 团队密钥的集中保管与下发。
- MCP 的 OAuth 登录态、工具级开关、agent 专有字段（超时、`required` 等）。
- skill 的 marketplace 与 git 来源自动更新；hooks、子代理、slash 命令、指令文件的分享。
- 手动落地（网页生成配置片段供粘贴）。
- blob GC。

## 2. 已确认的决策

| 决策点 | 采用 | 理由 | 来源 |
|---|---|---|---|
| 界面位置 | 服务端网页是唯一界面，客户端不加 GUI | 客户端除单例锁外没有任何监听端口（`watch.go:66`）。做 GUI 要么上原生框架、破坏 `CGO_ENABLED=0` 的单二进制，要么新开入站端口并背上一套本地页面防护 | 用户选定 |
| 落地方式 | 自动安装：客户端取回并写入 | 手动粘贴不做 | 用户选定 |
| 可见性 | 两档：`team`（团队全员）、`private`（仅自己） | 逐人分配是会话 ACL 的需求，skill 分享用不上 | 用户选定 |
| 密钥 | 值永不上传，服务端只存命名的"密钥槽" | 见 §7.3 | 用户选定 |
| 分享 ≠ 安装 | 开启分享只让内容进列表；落到哪台设备由设备主人在网页上点"安装" | skill 是给 agent 的指令，MCP 配置是一条命令。落到别人机器上，必须是那个人的显式选择 | 设计默认 |
| 更新语义 | 别人的分享：有新版本只提示，点一下才更新。自己发布的分享：可在"我的设备"里开"自动保持一致" | 自动覆盖会吃掉接收者的本机修改；自己发给自己不存在信任问题 | 设计默认 |
| agent 范围 | Codex + Claude Code，用户级 | 团队一等公民（总纲 §1） | 总纲 |
| 清单上报 | 默认开启，`lumen share off` 关闭 | 与仓库采集的默认 denylist 一致（`settings.go:58`）；清单只含元数据（§7.2） | 设计默认 |
| skill 落盘 | 实体放 lumen 配置目录，各 agent 的 skills 目录放目录链接（Windows junction、类 Unix symlink） | 本机实测 Claude Code 的 skills 目录条目全是 junction（§3.3）。一份实体多处可见，更新只写一处，卸载只需删链接，不必对用户的 agent 目录做递归删除 | 设计默认 |
| 密钥槽落盘 | 安装时用本机保存的值展开，以静态值写入 agent 配置 | Codex 的 `env` 是静态值，`env_vars` 依赖 agent 进程的环境（§3.2）。引用式要求用户自己维护 shell 环境，普通用户做不到 | 设计默认 |
| 设备身份 | 一个 CLI token 对应一台设备 | `sessions` 表没有设备列，每次 `lumen login` 得到一个 token；不改登录流程 | 设计默认 |
| 指令通道 | 客户端出站轮询，不开入站端口 | 沿用 watcher 现有的出站模式 | 设计默认 |
| 同名冲突 | 本机已有同名且不是 lumen 装的，就不安装，报冲突 | 不覆盖用户的东西 | 设计默认 |
| 发布 | 显式快照，带版本号；不自动跟随本机变化 | 发布是有后果的动作，由人触发 | 设计默认 |
| 关闭分享 | 已安装的保留并标"来源已撤回"；另提供"撤回并卸载" | 关闭分享不等于有权删别人机器上的文件，但恶意内容要能远程清理 | 设计默认 |

## 3. 依据

### 3.1 lumen 现状（设计前核实）

| 事实 | 位置 | 对设计的影响 |
|---|---|---|
| `sessions` 表只有 `token_hash`、`user_id`、`expires_at` | `0001_init.sql:13` | 新增 `devices` 表承载设备身份 |
| 网页 cookie 与 CLI Bearer 共用 `sessions`，`requireAuth` 两者都收 | `middleware.go:17` | 设备端点必须只认 Bearer |
| cookie 是 HttpOnly + SameSite=Lax | `auth_handlers.go:34` | 沿用，不新增认证机制 |
| blob 的可见性只认 `transcript_blobs` 关联 | `blob_handlers.go:51` | skill 包不能走 `/api/blobs/{sha}`，要独立端点与谓词 |
| 服务端没有任何删除 blob 的代码 | `admin_handlers.go:132` | skill 包复用 `blobs` 表与 `BlobDir/blobs/` 是安全的 |
| 迁移是内嵌 SQL，按文件名版本号顺序执行 | `db.go:34` | 新增 `0002` |
| 仓库采集默认 denylist（默认上传） | `settings.go:58` | 清单上报的默认值与它对齐 |
| watcher 主循环 10 秒一轮，对服务端只有出站请求 | `watch.go:27`、`upload.go`、`commit.go` | 分享同步挂在同一进程，独立节流 |
| 本地状态库是 SQLite 的 kv 表 | `localstore.go:30` | 记账是结构化数据，新增表 |
| token 按 host 存 keyring，service 固定 `lumen` | `keyring.go:24` | 密钥值复用同一 service，键名另加前缀 |

### 3.2 两家 agent 的官方位置与语法

> 2026-12-07 起资源分发扩到 25 家：唯一事实源是 `internal/agentcfg/agents.go` 的描述表，格式族与取舍见 `plans/2026-12-07-lumen-all-agent-distribution.md`。本节两家内容仍是最初真机验证的基线，新增工具不要往这里抄。

| | Claude Code | Codex |
|---|---|---|
| 用户级 skill 目录 | `~/.claude/skills/<name>/SKILL.md` | `~/.codex/skills/`，也读 `~/.agents/skills/` |
| 用户级 MCP 配置 | `~/.claude.json` 顶层的 `mcpServers` | `~/.codex/config.toml` 的 `[mcp_servers.<name>]` |
| 传输 | stdio（`command` `args` `env`）、http、sse | stdio（`command` `args` `env` `env_vars`）、streamable HTTP（`url` `http_headers`）。**不支持 SSE** |
| 密钥写法 | `command` `args` `env` `url` `headers` 里展开 `${VAR}` | `env` 与 `http_headers` 原样发送；`env_vars`、`bearer_token_env_var`、`env_http_headers` 按名引用 Codex 自己的环境 |
| 保存配置时的锁 | `~/.claude.json.lock`：mkdir 锁，持有者定期更新时间，10 秒未更新视为陈旧 | 无 |

来源：code.claude.com/docs/en/mcp（scope 表、变量展开）与 /docs/en/skills；openai/codex 的 `codex-rs/config/src/mcp_types.rs`、`codex-rs/ext/skills/src/host_roots.rs`。锁协议来自 magpie `internal/claudelock`，它按 Claude Code 2.1.316 的行为写成。

### 3.3 本机实测（2026-11-27，只读统计）

| 项 | 结果 |
|---|---|
| `~/.claude/skills` | 22 个条目，**全是 junction**；其中 21 个指向 `~/.agents/skills` |
| `~/.codex/skills` | 3 个条目，1 个 junction |
| `~/.agents/skills` | 27 个实体目录，26 个有 `SKILL.md`。合计 3.8MB，中位数 20KB，p90 325KB，最大 2.3MB |
| 三个目录合计 | 252 个文件，依赖产物目录（`node_modules`、`.git` 等）1 个 |
| Codex `config.toml` | 4 个 server：1 个 stdio（有 `env` 表），3 个远程（`url` + `http_headers`），另有 1 处 `env_vars` |
| Claude Code `~/.claude.json` | 2 个 server，都是 stdio，1 个带 `env` 值 |

三点推论：

1. 真实环境里 skill 以目录链接的形式出现是常态。扫描必须解析链接目标，并按真实路径归并。
2. 同一份内容会经链接和 `~/.agents/skills` 出现在多个 agent 面前。冲突检测必须把 `~/.agents/skills` 算进去。
3. 密钥可能出现在 env、header、url、args 四处。密钥槽必须覆盖全部四处。

### 3.4 从 magpie 借什么

| 借鉴 | 出处 |
|---|---|
| 记账：写进去时记下，收回时只动自己写的、且原样未变的 | `internal/library/library.go:159`（`Applied`） |
| 更新配置条目时三方合并，用户改过的字段保留 | `internal/library/mcp.go:1561`（`merged`） |
| 同名不同源不覆盖，并排存放 | `internal/library/skill_beside.go` |
| 配置文件编辑只触及目标位置、其余字节不变；多文件同写同败 | `internal/edit`（`PatchJSON`、`SetTOMLTable`、`Atomically`） |
| Claude Code 的配置锁；junction 的创建 | `internal/claudelock`、`internal/appdir/link_windows.go:36` |
| 不借：WebDAV/S3 整库同步、MCP router、skill router | lumen 有服务端，不需要网盘中转；router 需要常驻的本地服务 |

magpie 是 MIT 许可，移植代码时保留许可声明。

## 4. 总体架构

```
设备（watcher 进程内的分享循环，每 60 秒一个 tick）
  只读扫描  ~/.claude/skills、~/.codex/skills、~/.agents/skills、~/.claude.json、~/.codex/config.toml
      │ 清单（只有元数据）
      ▼
  PUT  /api/device/catalog ─────────────▶ device_catalog
  GET  /api/device/jobs ◀─────────────── jobs（prepare / install / uninstall）+ revoked + updates
      │
      ├─ prepare  打包、提取密钥槽 ──▶ POST /api/shares/drafts/{id}
      │                                   └─▶ drafts ─▶ 网页预览确认 ─▶ shares / share_versions / blobs
      │
      └─ install  GET …/versions/{v}/archive ─▶ 写入 agent 目录与配置 ─▶ 记账
                  └─▶ PUT /api/device/installs ─▶ device_installs
```

包划分：

| 包 | 端 | 职责 |
|---|---|---|
| `internal/share` | 两端共享 | wire 类型（清单条目、MCP 定义、密钥槽、指令）与纯函数（密钥槽的提取与展开、中立定义与各 agent 格式的互转）。唯一类型定义来源 |
| `internal/agentcfg` | 客户端 | 每个 agent 的探测、skills 目录、MCP 配置的读写，目录链接的创建与识别。不懂分享语义 |
| `internal/library` | 客户端 | 分享同步：扫描、打包、轮询、安装、更新、卸载、本地记账 |
| `internal/db/shares.go` | 服务端 | 迁移 0002、查询、`ShareCanSeeSQL` |
| `internal/api/share_handlers.go` | 服务端 | 路由与 handlers |
| `web/src/pages/Shares.tsx` | 服务端前端 | 分享列表、我的清单、草稿确认、我的设备 |

约束 3 的延伸：中立的 MCP 定义只有一份 Go struct。客户端从 agent 配置读出时转成它，写入时从它转出，两端不各自解析 JSON。

## 5. 数据模型（迁移 `0002_shares.sql`）

```sql
CREATE TABLE devices (
  id            TEXT PRIMARY KEY,
  user_id       TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  session_hash  TEXT NOT NULL UNIQUE REFERENCES sessions(token_hash) ON DELETE CASCADE,
  name          TEXT NOT NULL,
  platform      TEXT NOT NULL,
  version       TEXT NOT NULL DEFAULT '',
  agents          TEXT NOT NULL DEFAULT '[]',  -- JSON：检测到的受支持 agent
  catalog_enabled INTEGER NOT NULL DEFAULT 1,  -- 客户端清单上报开关的镜像，只用于展示
  auto_sync_own   INTEGER NOT NULL DEFAULT 0,  -- 自己发布的分享有新版本时自动安装
  last_seen_at    INTEGER NOT NULL,
  created_at    INTEGER NOT NULL
);
CREATE INDEX idx_devices_user ON devices(user_id);

CREATE TABLE device_catalog (
  device_id   TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  kind        TEXT NOT NULL CHECK (kind IN ('skill','mcp')),
  item_key    TEXT NOT NULL,   -- 设备内唯一：skill 是真实路径，mcp 是 <agent>/<name>
  name        TEXT NOT NULL,
  content_sha TEXT NOT NULL,
  meta        TEXT NOT NULL,   -- JSON，字段见 §7.2
  updated_at  INTEGER NOT NULL,
  PRIMARY KEY (device_id, kind, item_key)
);
CREATE INDEX idx_catalog_lookup ON device_catalog(kind, name, content_sha);

CREATE TABLE shares (
  id              TEXT PRIMARY KEY,
  kind            TEXT NOT NULL CHECK (kind IN ('skill','mcp')),
  owner_id        TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name            TEXT NOT NULL,
  visibility      TEXT NOT NULL CHECK (visibility IN ('team','private')),
  shared          INTEGER NOT NULL DEFAULT 1,  -- 分享开关
  current_version INTEGER NOT NULL DEFAULT 0,
  created_at      INTEGER NOT NULL,
  updated_at      INTEGER NOT NULL
);
CREATE INDEX idx_shares_list ON shares(kind, shared, visibility);

CREATE TABLE share_versions (
  share_id    TEXT NOT NULL REFERENCES shares(id) ON DELETE CASCADE,
  version     INTEGER NOT NULL,
  content_sha TEXT NOT NULL,  -- 内容指纹，确定性；判断"内容是否变化"用它
  archive_sha TEXT,           -- skill 包的 sha256，同时是 blobs 主键；MCP 为 NULL
  definition  TEXT NOT NULL,  -- skill 是 manifest JSON，MCP 是中立定义 JSON；密钥槽以占位符出现
  secrets     TEXT NOT NULL,  -- JSON：密钥槽名数组
  size        INTEGER NOT NULL,
  source_device_id TEXT REFERENCES devices(id) ON DELETE SET NULL,
  created_at  INTEGER NOT NULL,
  PRIMARY KEY (share_id, version)
);

CREATE TABLE drafts (
  id          TEXT PRIMARY KEY,
  owner_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  share_id    TEXT REFERENCES shares(id) ON DELETE CASCADE,  -- NULL 表示新分享
  kind        TEXT NOT NULL CHECK (kind IN ('skill','mcp')),
  name        TEXT NOT NULL,
  device_id   TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  item_key    TEXT NOT NULL,
  state       TEXT NOT NULL CHECK (state IN ('pending','ready','failed')),
  content_sha TEXT,
  archive_sha TEXT,
  definition  TEXT,
  secrets     TEXT,
  error       TEXT NOT NULL DEFAULT '',
  created_at  INTEGER NOT NULL,
  expires_at  INTEGER NOT NULL
);

CREATE TABLE jobs (
  id         TEXT PRIMARY KEY,
  device_id  TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind       TEXT NOT NULL CHECK (kind IN ('prepare','install','uninstall')),
  share_id   TEXT NOT NULL,
  version    INTEGER NOT NULL DEFAULT 0,
  draft_id   TEXT REFERENCES drafts(id) ON DELETE SET NULL,
  reason     TEXT NOT NULL DEFAULT '',  -- uninstall：user 或 revoked
  state      TEXT NOT NULL CHECK (state IN ('pending','done','failed','expired')),
  result     TEXT NOT NULL DEFAULT '',  -- JSON：status 与 detail
  created_by TEXT NOT NULL REFERENCES users(id),  -- 审计：谁发起
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  done_at    INTEGER
);
CREATE INDEX idx_jobs_device ON jobs(device_id, state);

CREATE TABLE device_installs (
  device_id  TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  share_id   TEXT NOT NULL REFERENCES shares(id) ON DELETE CASCADE,
  version    INTEGER NOT NULL,
  state      TEXT NOT NULL,  -- ok | modified | missing | needs_secret | conflict | source_revoked
  agents     TEXT NOT NULL,  -- JSON：装到了哪些 agent
  detail     TEXT NOT NULL DEFAULT '',
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (device_id, share_id)
);
```

说明：

- `devices.session_hash` 指向 `sessions` 的主键，一对一。token 失效后设备记录保留，网页按 `last_seen_at` 显示"失活"，用户可以移除。
- `devices.catalog_enabled` 只是客户端设置的镜像，供网页显示。事实源仍是设备上的 `settings.json`，设备在开关变化时重发 register 来同步它。关闭上报不删除已经上报的清单，网页标注"上报已关闭"。
- `jobs.share_id` 故意不加外键。"撤回并卸载"要先为各台设备建好 `uninstall` 指令，再删分享；级联删除会把卸载指令一起删掉。`user_id` 是设备所有者，`created_by` 是发起人，admin 下架时两者不同。
- 过期的草稿与指令由服务端每小时清理一次。
- `device_catalog` 与 `device_installs` 以客户端最后一次全量上报为准。
- `share_versions` 有两个 hash，因为它们回答不同的问题：`content_sha` 是文件清单的指纹，相同内容必得相同值；`archive_sha` 是包在磁盘上的寻址与校验。MCP 的定义 JSON 是确定性的，只填 `content_sha`。
- `drafts` 是发布两阶段之间的暂存，仅发布者可见，24 小时未确认即删。
- 时间戳统一毫秒（总纲 §5.3）。

## 6. 权限

```go
// ShareCanSeeSQL 是分享资源的唯一可见性谓词，作用于别名为 s 的 shares 表；占位符是 userID。
// 开关开启的 team 分享对全员可见；其余只有发布者本人可见。
const ShareCanSeeSQL = `((s.visibility = 'team' AND s.shared = 1) OR s.owner_id = ?)`
```

- **分享列表、详情、内容下载、指令创建，全部经这一个谓词。** 新增查询不得另写条件。
- 发布者对自己的分享始终可见，包括已关闭的，否则无法重新开启。
- **admin 看不到 `private` 分享。** 这是对"admin 全可见"的有意偏离：标为"仅自己"的内容并没有分享，只是借服务器做多机同步。admin 可以下架任何 team 分享，但看不到 private 的内容。
- 设备归它的所有者：只有所有者能给它建指令、改它的设置、看它的清单。`prepare` 与 `install` 引用的分享还必须对该所有者可见；`uninstall` 不要求，撤回之后也要能卸载。
- §8 第一组端点只认 `Authorization: Bearer`。持 cookie 的网页会话调用得到 401，网页会话永远不会被登记成设备。
- 撤回不落状态。设备每轮取指令时，服务端对它已安装的每个分享求一次谓词，不通过的放进响应的 `revoked`。关闭开关、team 改成 private、发布者被删，都自然走这条路径。

## 7. 客户端设计

### 7.1 触发与节流

分享循环跑在 watcher 进程内的独立 goroutine，每 60 秒一个 tick，随 ctx 一起退出；`--once` 模式不启动。一个 tick 依次做：

1. 登记设备（首次，以及检测到的 agent 列表或清单上报开关变化时）。
2. 取指令并逐个执行；然后重试因缺密钥而停下的安装里，槽已经录齐的那些（§7.8）。
3. 重扫清单，有变化才上报。
4. 检查已安装项的本地状态，有变化才上报。

不拖累采集（目标 6）：

- tick 的失败只写日志，不进 `runPass` 的失败数，不触发会话采集的退避。
- tick 与采集不共享进程内状态。记账只走 SQL，不碰 `LocalStore.commits` 这个无锁的缓存。
- 单个网络请求的超时沿用现有的 10 秒。

### 7.2 清单扫描与上报

两家的目录沿用 watcher 采集的同一条规则：`~/.claude` 与 `~/.codex`（`fillHomeDirs`），不读 `CLAUDE_CONFIG_DIR` 与 `CODEX_HOME`。**目录存在即视为该 agent 已安装**；目录不存在时 lumen 不会去创建它，也就不往里写任何东西。

扫描范围（全部只读）：

- **skill**：Claude Code 与 Codex 的用户级目录，加上 `~/.agents/skills`。条目是含 `SKILL.md` 的目录；链接先解析出真实目录。
- **MCP**：`~/.claude.json` 的 `mcpServers`、`~/.codex/config.toml` 的 `mcp_servers`。

归并：skill 按**真实路径**，MCP 按**提取密钥槽之后的定义**的 hash。同一份内容出现在多个 agent 面前是一个条目，`agents` 字段列出谁能看到它。两个不同的真实目录同名、内容不同就是两个条目，都标 `nameClash`。**`nameClash` 不阻止发布**：点哪一行就是在选哪一份，网页在行里写明这一份在哪；真要撞上已发布的同名分享，发布时要再确认一次（§15.2 J3、J4）。名字相同、内容也相同的不算 `nameClash`（§15.2 J1）。进不了清单的 skill（目录里有链接、超过体积上限）带着原因上报，没有 `content_sha`，不能发布（§15.2 J8）。

上报的内容：

| | skill | MCP |
|---|---|---|
| 名字、`content_sha` | ✓ | ✓ |
| 大小、文件数、`SKILL.md` 的 description | ✓ | — |
| 可见的 agent | ✓ | ✓ |
| transport、`command` 的可执行文件名、密钥槽名 | — | ✓ |
| args、url、env 与 header 的值 | ✗ | ✗ |

最后一行只在用户开启分享后的草稿里上传（§7.3）。

`content_sha` 的算法：

- skill：按路径排序的 `(相对路径, 文件 sha256, 是否可执行)` 清单的 sha256，排除 §7.3 列出的排除项。可执行位在类 Unix 上取文件 mode，Windows 上按扩展名推断。
- MCP：提取密钥槽后的规范化 JSON（键排序）的 sha256。

排除值是为了让同一份配置在密钥值不同的机器上归并成同一个条目。

### 7.3 打包与密钥槽（发布第一阶段）

用户在网页"我的清单"里点"开启分享"，或在已发布的分享上点"发布新版本"。服务端给内容所在的设备建一条 `prepare` 指令，客户端执行：

**skill**

1. 排除 `.git/`、`node_modules/`、`__pycache__/`、`.venv/`、`.DS_Store`、`*.pyc`。
2. 对其余每个文件跑 `internal/redact` 的敏感文件规则与密钥正则。**命中即阻止发布**，错误信息给出文件与行号，不给值。不做静默替换：替换后的 skill 看起来正常却跑不通，比装不上更糟。
3. 打成 tar.gz，打包是规范化的（固定的 mtime 与属主、路径排序、mode 按固定规则），相同内容必得相同的包。

现有 `redact` 的入口只接受 `UnifiedTranscript`。在它包内新增面向文件名与 `[]byte` 的检测入口，规则本身不复制。

**MCP**

把条目转成中立定义，同时找出密钥槽：

| 位置 | 成为密钥槽的条件 | 槽名 |
|---|---|---|
| env 的值、header 的值 | 名字含敏感词，或值匹配密钥正则 | env 用变量名原样；header 用 `HEADER__` 加头名大写、非字母数字换 `_` |
| url 的 query 参数、args 里的 `--name value` 与 `--name=value` | 参数名含敏感词 | `URL__` 或 `ARG__` 加参数名大写、去前导 `-`、非字母数字换 `_` |
| 其余任何位置 | 值匹配密钥正则 | 不成槽，**阻止发布**并指出位置 |

敏感词表（大小写不敏感的子串）：`KEY` `TOKEN` `SECRET` `PASSWORD` `PASSWD` `PWD` `AUTH` `CREDENTIAL` `CERT` `PRIVATE`。

槽名是确定性的：同一份配置在任何设备上、任何版本里得到相同的槽名，接收者录入一次之后，更新不必重录。槽在定义里写成 `{{lumen-secret:<槽名>}}`。这个写法不会与 agent 自己的 `${VAR}` 混淆，用户定义里原有的环境变量引用原样保留。

客户端的 contract 测试断言一个不变量：**打包请求体的任何字节里都不含任何槽的原始值。** 服务端不知道原始值，只做结构校验。

名字的合法形式是 `[A-Za-z0-9._-]+`，它是两个 agent 的目录名与键名都安全的形式。不合法的名字不能发布，网页提示先在本机改名。

### 7.4 发布第二阶段（服务端与网页）

草稿 `ready` 后，网页显示预览：skill 的文件清单与 `SKILL.md` 正文；MCP 的完整定义，槽显示为"密钥：槽名"。用户选可见性（默认 `team`），点"确认发布"。首次发布生成版本 1，之后每次加一。点"放弃"则删草稿。

预览是"默认脱敏、由人确认"原则的落点：用户看到的就是将要公开的内容。发现不该公开的东西，放弃即可。漏判的值只到过仅本人可见的草稿，草稿删除即消失。

新版本的 `content_sha` 与当前版本相同时，服务端拒绝生成版本，网页提示"内容没有变化"。发布新版本时，所选设备上条目的名字必须与分享的名字相同，由服务端校验。

### 7.5 指令通道

设备首次 tick 时 `POST /api/device/register`（主机名、平台、版本、检测到的 agent），之后每轮 `GET /api/device/jobs`。取指令可以带 `?wait=N` 等待式地取：有指令立即返回，没有就由服务端 hold 最多 N 秒（§15.2 J7）。响应有三部分：

- `jobs`：待执行的指令。
- `revoked`：本机已装、但已对该用户不可见的分享。
- `updates`：本机已装且有更新版本的分享。只是信息，供日志与 CLI 展示。

| 指令 | 动作 | 重放时的行为 |
|---|---|---|
| `prepare` | 按 §7.3 打包并上传草稿 | 重复上传覆盖同一份草稿 |
| `install` | 按 §7.6 落盘 | 已装同一版本且 hash 一致，直接成功 |
| `uninstall` | 按 §7.7 卸载 | 目标已不存在，直接成功 |

指令不预取、不锁定：设备取到指令后崩溃，下一轮还会拿到同一条，所以三种指令都必须可重放。pending 超过 7 天的指令由服务端标为 `expired`。

指令只带分享的 ID 与版本号，不带内容。客户端执行 `install` 时再向服务端取定义或包，取的时候同样过谓词。所以分享被撤回之后，就算指令还留在设备上，也装不上。

指令的结果状态：

| 状态 | 含义 |
|---|---|
| `ok` | 完成；`detail` 里列出实际装到或跳过的 agent |
| `needs_secret` | 缺密钥槽，`detail` 列出槽名。没有写入任何配置 |
| `conflict` | 本机有同名的非 lumen 内容，`detail` 列出冲突路径。没有写入任何东西 |
| `unsupported` | 能力不支持，结果没有任何 agent 装上：设备上没有受支持的 agent，或者只有 Codex 而 MCP 是 SSE |
| `failed` | 其他错误，`detail` 给出原因 |

### 7.6 安装

**skill**

1. 下载包，校验 sha256 与版本的 `archive_sha` 一致。
2. 解包到 `<配置目录>/library/tmp/` 下的临时目录，与实体目录在同一个卷上。拒绝绝对路径、`..` 和任何链接条目；解压后总量不超过 100MB，文件数不超过 5000。
3. 对本机每个检测到的受支持 agent 做冲突检查：agent 的 skills 目录下已有同名的非 lumen 条目，或 `~/.agents/skills` 下已有同名。`~/.agents/skills` 对两个 agent 都检查，因为 Codex 直接读它，而 Claude Code 是否读它没有确认，宁可贵一点。已有的同名链接是 lumen 建的、但属于另一个分享时同样算冲突，不覆盖（§15.2 J5）。**先全部检查，再落盘，全有或全无。**
4. 实体移到 `<配置目录>/library/skills/<shareID>/<version>/`，在各 agent 的 skills 目录建链接 `<name>` 指向它。
5. 记账。

**MCP**

1. 解析槽：逐个从本机密钥库取值（§7.8），取不到再查进程环境。任一槽缺失就是 `needs_secret`，**不写任何配置**。不在配置里留占位符，Codex 会把它原样发给 MCP 进程。此时记一条状态为 `needs_secret` 的记账，只含分享的 ID、版本和缺失的槽名，这样 `lumen secret` 能按名字找到它，下一轮 tick 能重试。
2. 冲突检查，全有或全无：agent 的 MCP 配置里已有同名条目且不是 lumen 装的。
3. 写入。每个 agent 一步，三件保障：
   - **锁**：写 `~/.claude.json` 之前先取 Claude Code 自己的那把锁。等不到就失败，下一轮重试。
   - **备份**：写之前把原文件复制到 `<配置目录>/library/backup/`。
   - **原子替换，最小改动**：`~/.claude.json` 只替换 `mcpServers.<name>` 这一个条目，其余的键与顺序不变；`config.toml` 只替换 `[mcp_servers.<name>]` 及其子表的行范围，其余字节（注释、顺序、引号风格）不动。一个 agent 的多个文件同写同败。
4. 记账。记下的是 lumen 写进去的那份条目，它是更新时三方合并的基准。

能力差异只有一处：SSE 类型的 MCP 不装给 Codex。本机还有别的 agent 就装给别的，结果记为 `ok`，`detail` 注明跳过了 Codex；一个都装不上就是 `unsupported`。装到哪些 agent 不让用户逐个选：该设备上所有检测到的受支持 agent。

### 7.7 更新、本地修改、卸载、撤回

**本地修改检测**：每轮 tick 对已安装的 skill 重算实体目录的 `content_sha`，与记账比较，不同就是 `modified`。MCP 比较文件里的当前条目与记账条目。链接被用户删掉就是 `missing`。

**更新 skill**：与安装相同，另加两条——状态是 `modified` 时，先把实体目录整体移到 `library/backup/<shareID>-<旧版本>-<时间>/`，再切换链接；没被改过就在切换之后删除旧版本的实体目录。备份不自动清理。

**更新 MCP：三方合并**。基准是记账里的条目，当前是文件里现在的条目，新是分享的新定义。

| 字段 | 当前等于基准（用户没改） | 当前不等于基准（用户改过） |
|---|---|---|
| 非密钥字段：`command`、`args`、`url` | 取新定义 | 保留当前 |
| 基准有、新定义没有 | 删除 | 保留 |
| env 与 header 的值 | 以本机当前值为准；当前没有才用新定义，是槽就重新展开 | 同左 |
| env 与 header 里新定义不再需要的键 | 删除 | 保留 |
| lumen 不认识的键 | 原样保留 | 原样保留 |

更新需要的新槽在本机取不到值时，整个更新不执行，结果是 `needs_secret`。

**卸载**。入口有两个：网页的"卸载"按钮下发 `uninstall` 指令；`lumen library uninstall <name>` 在本地直接执行。

- skill：删除 agent 目录里的链接，**只删链接本身**。实体目录没被改过就删除，改过就移到 backup。链接已经不指向**这个分享**的实体目录（被用户换掉了，或属于另一个分享）就不动，报告出来（§15.2 J5）。
- MCP：当前条目与记账条目一致才删除。用户改过就保留，只清除记账，报告"条目已被修改，保留未删"。

**撤回**：客户端收到 `revoked` 后只把本地记账标为 `source_revoked`，不删任何东西。"撤回并卸载"是一条普通的 `uninstall` 指令，`reason` 是 `revoked`。分享重新可见之后，下一轮的 `revoked` 里不再有它，状态随之恢复。

**自动保持一致**：设备开了 `auto_sync_own` 之后，它的所有者每发布一个新版本，服务端就为这台设备自动建 `install` 指令。只对设备所有者自己发布的分享生效，与可见性无关。

### 7.8 密钥值

- 存放在 OS keyring，service `lumen`，键名 `secret:<shareID>:<槽名>`，与 token 的 host 键不冲突。
- 录入用 `lumen secret set <MCP 名> <槽名>`，隐藏输入。watcher 是另一个进程，`lumen secret` 不去通知它；下一轮 tick（一分钟内）发现槽已经录齐就重试。重试时重新向服务端取该版本的定义，分享已经不可见就不装。
- keyring 取不到时查 lumen 进程的环境变量，思路与 `LUMEN_TOKEN` 相同，供 CI 和没有 keyring 的环境使用。
- 卸载时保留已录入的值，重装不必重录；`lumen secret rm` 删除。
- 展开后的值以明文进入 agent 配置，这与用户手工配置 MCP 的结果相同。lumen 自己的副本始终在 keyring，不写任何明文文件。

### 7.9 本地状态、设置与命令面

本地状态库 `state.db` 新增 `installed` 表：kind、share_id、version、content_sha、agents、链接路径、记账条目 JSON、状态。`settings.json` 新增 `"share": {"catalog": true}`。

```
lumen share on | off                清单上报开关
lumen secret set <MCP> <槽>         录入密钥值（隐藏输入）
lumen secret rm <MCP> <槽>
lumen library list                  本机已装的分享：版本、状态、缺哪些槽
lumen library uninstall <name>      本地卸载，不联网；下次上报时同步到服务端
```

## 8. 服务端 API

设备侧，只认 Bearer：

| 方法与路径 | 作用 |
|---|---|
| `POST /api/device/register` | 登记或更新设备，幂等。带上检测到的 agent 与清单上报开关 |
| `GET /api/device/jobs` | 取指令，刷新 `last_seen_at` |
| `POST /api/device/jobs/{id}/result` | 回报结果，重复回报无副作用 |
| `PUT /api/device/catalog` | 整体替换该设备的清单 |
| `PUT /api/device/installs` | 整体替换该设备的已安装状态 |
| `POST /api/shares/drafts/{id}` | 上传草稿，multipart：manifest 加 skill 包 |
| `GET /api/shares/skill/{id}/versions/{v}/archive` | 下载 skill 包，上限 20MB |

分享侧，cookie 或 Bearer：

| 方法与路径 | 作用 |
|---|---|
| `GET /api/shares/catalog` | 我的清单，跨设备归并 |
| `POST /api/shares/prepare` | 开启分享或发新版本。`{kind, deviceId, itemKey, shareId?}`，建指令与草稿 |
| `GET /api/shares/drafts/{id}` | 草稿的状态与预览 |
| `POST /api/shares/drafts/{id}/publish` | `{visibility}`，生成版本 |
| `DELETE /api/shares/drafts/{id}` | 放弃草稿 |
| `GET /api/shares?kind=` | 我可见的分享列表，附我的设备上的安装状态 |
| `GET /api/shares/{kind}/{id}` | 详情、版本历史、当前版本的预览 |
| `GET /api/shares/{kind}/{id}/versions/{v}` | 某个版本的定义。客户端装 MCP 时从这里取，重试时也从这里取 |
| `PUT /api/shares/{kind}/{id}` | `{shared, visibility}`：开关与可见性 |
| `DELETE /api/shares/{kind}/{id}?uninstall=0\|1` | 删除分享；`uninstall=1` 就是"撤回并卸载" |
| `POST /api/shares/{kind}/{id}/install` | `{deviceId}`，建 `install` 指令 |
| `POST /api/shares/{kind}/{id}/uninstall` | `{deviceId}`，建 `uninstall` 指令 |
| `GET /api/jobs/{id}` | 指令的状态与结果。只有设备所有者可读 |
| `GET /api/devices`、`PUT /api/devices/{id}`、`DELETE /api/devices/{id}` | 我的设备：列表、改名与自动同步开关、移除 |

开关与删除的权限：发布者，或 admin 对 team 分享。`private` 只有发布者自己能操作。

## 9. 网页

顶栏加"分享"入口，所有登录用户可见，与管理、退出并列。一个页面 `/shares`，四个区块：

| 区块 | 内容 |
|---|---|
| 分享列表 | Skill 与 MCP 两个 tab。每行是名字、发布者、版本、更新时间，右侧"安装到我的设备"（选设备）。已装的显示本机状态：已是最新、有新版本、本机已修改、缺密钥、冲突、来源已撤回、已被移除 |
| 我的清单 | 按设备分组。每行是名字、描述、来源 agent、可见于哪些 agent，右侧"开启分享"；已发布的分享，设备上的内容与当前版本不同时显示"发布新版本"，相同时显示"已是最新"。`nameClash` 的条目不置灰，行里写明这里分享的是哪一份（skill 给路径，MCP 给 agent 与接法）。进不了清单的条目置灰、给出原因，没有任何动作 |
| 草稿确认 | 开启分享后出现：等待设备上线，预览，选可见性，确认发布或放弃 |
| 我的设备 | 名字、平台、版本、最近在线、"自动保持一致"开关。清单上报的状态只读，关闭它用 CLI |

安装之前弹确认框，展示 MCP 的 `command`、`args`、`url` 与 skill 的 `SKILL.md`。没有受支持 agent 的设备在选择时置灰。

点击安装之后，行内显示"等待设备执行"，前端每 3 秒轮询一次这条指令的状态，直到设备回报结果，或 2 分钟后提示"设备可能离线"。

## 10. 安全约束

1. **只动自己的**。安装、更新、卸载只作用于记账里登记的路径与条目。删除 agent 目录里的链接只用 `os.Remove`，**禁止对链接用 `RemoveAll`**；递归删除只发生在 `<配置目录>/library/` 之内。
2. **全有或全无**。冲突不覆盖、不半装；落盘中途失败时回滚已建的部分。
3. **值不上传**。清单只有 §7.2 列出的元数据；草稿的定义里，密钥槽只能是占位符。
4. **发布必须过人**。两阶段加预览；redact 命中就阻止发布。
5. **解包防护**。路径穿越、链接条目、体积与文件数上限、sha256 校验。
6. **写配置三件套**。锁、备份、原子替换加最小改动。
7. **设备端点只认 Bearer**。`prepare` 与 `install` 只能由设备所有者创建，且分享对其可见；`uninstall` 另可由 admin 在下架时下发。
8. **指令可重放**。
9. **不拖累采集**（§7.1）。

清单条目的 `item_key` 含设备本地的绝对路径（Windows 上含用户名），会存进服务端。这是有意的设计：S2 的 prepare 指令需要它定位那台设备上的文件。除此之外清单不含任何用户身份或配置值（§7.2）。

供应链风险：任何成员都能把 skill 或 MCP 发布给全员，而 MCP 配置就是一条命令。缓解是第 1、3、4 条，再加上：安装必须由设备主人点击，并在确认框里看到完整定义；列表显示发布者；admin 可以下架并远程卸载。**第一版不做发布审批**，记在 §14。

## 11. 错误处理

| 情况 | 行为 |
|---|---|
| 设备离线时点安装或开启分享 | 指令保持 pending，网页提示等待；7 天后过期 |
| 设备重新登录，换了 token | 出现新的设备记录；旧的失活，用户可以移除 |
| 源文件在指令创建与打包之间被改 | 以打包那一刻的内容为准 |
| 服务端返回 401 | 本轮 tick 放弃，不清 token，与采集一致 |
| keyring 不可用，例如没有桌面环境的 Linux | `needs_secret`，提示用环境变量兜底 |
| 链接创建失败，例如非 NTFS 或网络盘 | 安装失败并说明原因，不降级为拷贝 |
| 用户在 agent 目录里自己删了 lumen 装的 skill | 下一轮检测到，状态 `missing`，可以重新安装 |
| 源设备下线之后想发新版本 | 做不到，内容只在那台设备上（§14） |

## 12. 测试策略

- **可见性矩阵**：team 开与关、private（发布者、他人、admin）、包下载越权、给别人的设备建指令、持 cookie 调设备端点。
- **密钥槽**：表驱动，覆盖四类位置、值正则、槽名的确定性。不变量测试用 `internal/redact` 现有的用例做向量，断言打包请求体不含任何原始密钥值。
- **打包与解包**：round-trip、排除项、路径穿越、链接条目、上限、可执行位的保真。
- **MCP 读写**：fixtures 是带注释与多种 TOML 写法的 `config.toml`，和含大量项目历史的 `~/.claude.json` 样例。安装、更新、卸载之后断言目标位置以外的字节不变。三方合并表驱动：用户改过的字段保留，没改的取新定义。
- **目录链接**：创建、识别、只删链接不删目标。Windows junction 与类 Unix symlink 各一组。
- **清单扫描**：识别链接、按真实路径归并、同名不同内容。
- **指令重放**：每种指令执行两次，结果与文件系统状态一致。
- **采集隔离**：tick 全程失败时 `runPass` 返回的失败数是 0。
- 写这类测试时**必须显式覆盖 HOME 与配置目录**（Gotchas：M2 验收事故）。本功能多一层：`~/.claude.json` 与 `~/.codex` 现在会被写。

## 13. 里程碑

| # | 内容 | 验证 |
|---|---|---|
| S1 设备与清单 | `devices` 表、register、清单的扫描与上报、网页"我的清单"只读页、"我的设备" | 本机三个 skills 目录的 52 个条目与 6 个 MCP 出现在网页，指向同一实体的链接归并成一个 |
| S2 发布 | `prepare` 指令、打包、密钥槽、redact 阻断、草稿与预览确认、分享列表与开关 | 发布一个 skill 和一个带密钥的 MCP；抓包确认请求体没有密钥值 |
| S3 安装 | `install` 指令、skill 链接安装、MCP 写入三件套、记账、`lumen secret set` | 在第二个 HOME 里装上之后，Claude Code 与 Codex 都能列出这个 skill 和 MCP |
| S4 生命周期 | 三方合并更新、本地修改备份、卸载、撤回并卸载、自动保持一致、admin 下架 | 用户改过的条目在更新后保留；卸载之后用户自己的配置原样 |

## 14. 风险与已知限制

| 风险或限制 | 说明 | 对策 |
|---|---|---|
| 密钥启发式漏判 | 名字与正则都没命中的值会进草稿 | 草稿仅本人可见；预览确认；放弃即删；24 小时过期 |
| agent 的行为会变 | 配置格式、锁协议、对链接的处理都随版本变 | 适配器集中在 `internal/agentcfg`；fixtures 记录依据的版本 |
| 真机未验证 | Codex 在沙盒下读取 junction 里的 skill；lumen 与 Claude Code 并发写 `~/.claude.json`；Windows 上删除 junction 的实际行为；真实 agent 能列出 lumen 装的 skill 与 MCP | DEFERRED-USER，写入验收记录 |
| skill 依赖被排除的产物 | 接收者要自己装 `node_modules` 等 | 明示；后续可加安装后的命令 |
| 源设备离线 | 不能发新版本 | 后续可允许从任一已安装的设备发布 |
| 不读环境变量覆盖 | 用了 `CLAUDE_CONFIG_DIR` 或 `CODEX_HOME` 的用户，分享功能找不到他的 agent | 与采集保持同一条规则；后续两边一起加 |

后续候选，不在本 spec：发布审批模式、对别人的分享开"自动更新"、ZCode 支持、项目级配置、客户端手动标记密钥、从已安装的设备发布。

## 15. 计划阶段的修订

写 S1「设备与清单」的实施计划时，在仓库的临时副本上把代码整体干跑了一遍。下面是干跑中发现、并已按其修正的设计点。代码以这张表为准，与前文的出入以这张表为准。

| # | 原设计 | 修订 | 原因 |
|---|---|---|---|
| 1 | 没提依赖 | 新增直接依赖 `github.com/pelletier/go-toml/v2` | 读 Codex 的 `config.toml` 必须解析 TOML，自己写解析器不可靠 |
| 2 | 敏感词"大小写不敏感的子串" | 按词匹配：按非字母数字切成词，一个词等于敏感词或以敏感词结尾。词表补 `AUTHORIZATION` `COOKIE` `CREDENTIALS` | 子串会把 `--author` 当成 `--auth`；而 `Authorization` 按词不以 `AUTH` 结尾，干跑时整个授权头漏了掩码 |
| 3 | 名字 `[A-Za-z0-9._-]+` | 首字符不能是点，不允许连续的点，长度不超过 100 | `..` 能通过原规则，而名字会成为目录名 |
| 4 | 未提 | Codex 的 `env_vars`、`bearer_token_env_var`、`env_http_headers` 读出来时直接变成槽 | 它们按名引用 Codex 自己的环境，文件里没有值可读，本来就是"这是密钥"的声明 |
| 5 | 未提 | 定义里原本就有的槽保留原槽名，并计入槽名列表；检查残留之前先把槽去掉 | 干跑发现已有的槽被又包了一层、丢了原槽名；占位符自己会被 redact 的长尾正则当成残留的密钥 |
| 6 | 接收端解包拒绝链接条目 | 发送端同样：skill 目录里再有链接，这个 skill 不进清单 | 这样的包发出去也装不上 |
| 7 | 未提 | skill 的体积上限：单文件 50MB、合计 100MB | 与接收端解包的上限一致 |
| 8 | skill 实体"放 lumen 配置目录" | 放 `state.db` 所在的目录，Windows 上是 `%LOCALAPPDATA%\lumen\library\` | Windows 上有两个配置目录：`settings.json` 在 `Roaming` 下，会随域策略漫游，几十 MB 的实体不该跟着走 |
| 9 | 未提 | Windows 的 junction：`DirEntry.IsDir()` 是 false，模式是 `ModeIrregular`，`EvalSymlinks` 不认它，解析目标只能用 `os.Readlink`；`os.Remove` 只删链接 | 探针实测（Go 1.27，Windows 11）。按"是目录"过滤会把 junction 形式的 skill 全部漏掉，而本机 22 个条目全是 junction |
| 10 | §9「我的设备」含"自动保持一致"开关 | S1 只做改名、最近在线、清单上报状态、移除；开关随 S4 的行为一起做 | 行为还不存在时放一个开关只会误导 |
| 11 | 未提 | 同一份内容在几台设备上元数据不一致时互相补全；条目的设备列表按最近在线在前排，发布时默认取第一台 | 设备的先后取决于随机生成的 ID，不能只认先遍历到的那台 |
| 12 | 未提 | `GET /api/device/jobs` 在 S1 就上线，返回三个空列表 | 客户端的轮询从第一轮起就有，S2 开始往里放指令 |
| 13 | §6「持 cookie 调设备端点得到 401」 | 新增中间件 `requireBearer`，把 token 的哈希放进上下文；`auth.TokenHash` 成为哈希算法的单一来源 | 现有的 `requireAuth` 只把用户放进上下文，设备端点拿不到当前 token |
| 14 | 未提 | agent 目录一律由调用方显式传入；测试用临时目录覆盖家目录 | 沿用 watcher 采集的测试做法（Gotchas：M2 验收事故） |

### 15.1 执行阶段的修订（代码审查发现，已修在提交 22bd31d）

| # | 问题 | 修订 |
|---|---|---|
| E1 | 全非 `[A-Z0-9_]` 的键名（如中文 env 键）会产生 `{{lumen-secret:}}`——连包自己都无法解析的死占位符 | 槽名为空时该值留在定义里并记入 leftover，阻止发布，用户改名后重试 |
| E2 | `ValidName` 放行 Windows 敌对名字：`a.`（Win32 剥尾随点，与已有目录静默冲突）、`con`/`com1` 等保留设备名（mkdir 失败） | 名字不得以 `.` 结尾；新增保留名表 CON/PRN/AUX/NUL/COM1-9/LPT1-9（大小写不敏感） |
| E3 | `args` 以裸 `--flag` 结尾（无值）时会产生无处安放的"幽灵槽"，用户被多提示录一个密钥 | 确认有值可消费之后才成槽；裸 flag 不产生槽也不进 leftover |
| E4 | `ClipDescription` 按字节截断可切碎 UTF-8，预览出乱码 | 截断后回退到符界 |
| E5 | 空文件清单的指纹：nil 序列化成 `null`、空切片成 `[]`，同一内容两种指纹 | `ContentSHA` 统一按 `[]` 处理 |
| E6 | 已知取舍（记入 S2 计划备注）：front matter 的 `\|` 字面块标量按 `>` 折叠（预览文案略丑，不做真 YAML 语义）；值尾 `#` 注释不剥离（需区分引号内外，投入产出不匹配） | 维持宽松解析，函数注释已写明支持范围 |
| E7 | `devices.session_hash` 的 `ON DELETE CASCADE` 与 §5「token 失效后设备记录保留、显示失活」直接矛盾：admin 重置密码删 sessions 会把用户全部设备、清单、安装记录一次清零（审查探针实测） | **去掉该外键，保留 UNIQUE**（提交 6bb2c69）。session 行被删后设备幸存并显示失活，重登录（新 token 新设备）或用户移除后才消失；孤儿方向仍随 `user_id` 级联 |
| E8 | **行为反转声明**：计划任务书 Task 2 写的「session 行没了，绑在它上面的设备也没了」已被 E7 推翻，以本表与本 spec §5 为准 | 对应测试反转为断言设备幸存 |
| E9 | `jobs.created_by` 无 ON DELETE 子句，用户当过一次别人设备上 job 的发起人后，删该用户会 FK 报错 | 改为 `ON DELETE SET NULL` 并去掉 NOT NULL（提交 6bb2c69）：指令必须比发起人活得久，审计留空 |
| E10 | `device_installs.state` 缺 CHECK（全 schema 唯一没 CHECK 的枚举列）；缺 `share_id` 索引（S4 撤回并卸载按分享查设备要全表扫） | 补 CHECK 六值白名单与 `idx_installs_share`（提交 6bb2c69）；share_id CASCADE 上方留 S4 注释锚点：上报 handler 必须过滤未知 share_id |
| E11 | `UpdateDevice` 读-改-写两列合一条 UPDATE：并发改名与切开关互丢列；设备被删后静默返回幽灵设备 | 按字段各发一条 UPDATE 并检查 RowsAffected，0 → `ErrNotFound`（提交 6bb2c69，签名不变） |
| E12 | 已知取舍（Task 2 审查裁决）：清单 `meta` 的 JSON 合法性与字段非空校验是 S2 API 层职责，DB 层原样保存（注释锚点已留）；scanDevice 的 agents 坏 JSON 路径不专测（自家库损坏属灾难场景） | 维持现状 |
| E13 | `readCodexMCP` 的 env 表按 `map[string]string` 严格解码：TOML 里 `TIMEOUT = 30` 这类非字符串值会让整个 Codex MCP 读取失败（该家定义从目录消失，报一条 problem） | **维持严格解码**（Task 3 审查裁决，提交 53c0376）：Codex 自身的 env 也是 `HashMap<String,String>`，同样拒绝这种配置，lumen 同样报错是忠实行为；失败形态安全，只丢目录。若将来有真实用户命中再改容错解码 |
| E14 | agentcfg 引用式密钥转槽（`env_vars` 等）没有空槽名防护：TOML 键理论上可以是全中文变量名，写出 `{{lumen-secret:}}` 死占位符 | **暂不修**（Task 3 审查裁决）：env 变量名按 shell 规则必含字母数字下划线，实际不可达；即便出现，S2 的发布校验（定义中的槽与 secrets 清单比对）会兜底拒绝 |
| E15 | 目录语义决策：Codex `enabled = false` 的条目只要配了 url/command 仍进目录 | **目录只反映配置、不反映启停**（Task 3 审查裁决，记入 S2 计划备注）；Claude 侧 command/url 都缺的条目两侧行为不对称，同为已知取舍 |
| F1 | `library.New`/`Tick` 从不 Fill 配置：零值 Config 的 `Detected()` 拿到相对路径，按进程 CWD 探测（从仓库目录启动会注册幽灵 agent），且检测与扫描看到两棵树 | `New` 里 Fill 一次，失败存 `fillErr`，`Tick` 开头一次性报错并直接 return——不登记、不取指令、不上报（提交 529d747） |
| F2 | `Scan` 无整轮失败通道：Fill 失败返回空报告 + problem，Tick 照常 PUT，而 `PutCatalog` 是整体替换——**环境坏一下就把服务端清单清空**；「环境坏了」与「真的没有条目」不可区分 | `Scan` 签名改为 `(report, problems, error)`（控制器核准的偏离）：Fill 失败走 error，Tick 跳过本轮上报下一轮重试；「无 agent → 空清单」的合法清空保持 error nil + 空切片（提交 529d747） |
| F3 | 超限文件先全文读完算 sha 再判体积上限：目录里混进一个大文件，清单开着时每 60 秒完整读一遍 | WalkDir 先 `d.Info()` 拿 size，单文件与累计上限都在读之前拦截（提交 529d747；探针实测 600MB 稀疏文件 549µs 拦截） |
| F4 | MCP 名字不过密钥检查：名字粘进密钥会带着 `HasLeftover=false` 上报 | 建条目时对 `spec.Name` 补 `redact.ContainsSecret` 检查（提交 529d747） |
| F5 | `--quiet` 吞掉有后果的 problem（坏 `~/.claude.json` 让用户的 MCP 无声消失） | problems 按含「失败」分流 errorf/infof（务实做法，注释已声明）；补测试 `TestScanBadClaudeJSONKeepsSkills` 钉住放大防护 |
| F6 | settings.json 坏时每 60 秒刷一条重复 error | 状态变化才记一次、恢复即复位（fillErr 复用同一机制） |
| F7 | 隐私显式承认：`item_key`（skill 的真实路径）含设备本地路径与 Windows 用户名，会存进服务端 | 这是设计已批准的决定（S2 prepare 需要它定位文件），§10 已补一句显式承认 |
| F8 | 待裁决（Task 7 注入点）：`library.Run` 无 recover，而包注释承诺「任何失败只写日志不冒泡」对 panic 不成立；全仓库现状是 internal/ 零 recover | Task 7 实施时二选一：注入处包 recover，或收回注释措辞 |
| F9 | 待接住（S2 计划）：catalog 关闭期间服务端旧行不清、设备也不补报，正确性依赖服务端按 `devices.catalog_enabled` 过滤——该契约必须在 S2 的查询里落实 | 已记入 S2 计划备注 |
| G1 | 同一份清单报告里的重复 Key 落成 500（INSERT 违反 PK），客户端错误污染 500 监控 | `handleDeviceCatalog` 加 `seen` 检查，重复即 400 且整份被拒（事务保证旧清单完好）（提交 0abba35） |
| G2 | 登记的 version 与清单条目的 Key/Name 无长度上限：900KB 的 version 实测被接受并毒化之后每个列表响应 | version ≤ 64、Key ≤ 512、Name ≤ `share.MaxNameLen`（私有常量导出，api 引用不抄数字）（提交 0abba35） |
| G3 | **计划缺陷（验收标准 A4 不可达）**：网页移除设备后，长跑 watcher 的 `Tick` 把 `device_not_registered` 404 当整轮失败吞掉，`registered` 标记又不依赖服务端——永不重新登记，直到进程重启；与"重启会复活设备"不一致 | 控制器核准的跨包修复（提交 0abba35）：`client.IsDeviceNotRegistered`（errors.As 识别）+ `library.Tick` 命中后重置 `registered`/`reported`（新设备行是空目录，指纹必须作废）；e2e 钉住"删设备 → 两轮 → 新设备行 + 目录重报"。注：自愈实际间隔约两个 tick（先检测重置、再重登重报），A4 的意图（不重启即自愈）达成 |
| G4 | 设备在 GetDevice 与写之间被删（竞态）时，改名/删除落成 500 | `errors.Is(err, db.ErrNotFound)` → 404，接住 DB 层专门建的语义（提交 0abba35） |
| G5 | 已知取舍（挪最终整体审查裁决）：分享的 wire 设备类型存在三份（`db.Device` 序列化 / `share.Device` 解码 / e2e 测试类型），今天逐字段同形（`UserID` 靠 `json:"-"` 藏住）；e2e 未断言 userID 不在 JSON 里 | 维持现状，最终审查时决定是否收敛或加同形断言 |
| G6 | 已知取舍（S2 备忘）：同一设备上同名同内容但不同 `item_key` 的条目，归并视图会出现重复 DeviceID 的 ref，且相互顺序不稳定（非稳定排序 + ORDER BY 不含 item_key）；S2 不得假设 ref 的 DeviceID 唯一 | 记录在案 |
| H1 | **F8 的裁决（Task 7 落地）**：`startShareLoop` 的 goroutine 包 recover——分享循环 panic 会带走整个 watcher 进程（含会话采集主功能），recover 打 `cfg.logErrf` + `debug.Stack()`（堆栈是无人值守场景下仅有的诊断线索），消息写明"分享循环停摆直到 watcher 重启"；**不自动重启**——带退避的重启会把 library 的真 bug 掩盖成偶发噪音，停摆到重启是核准偏离下的合理取舍，取舍已写进注释与日志（提交 4cbdcaf + a97f93d；红灯实证：无 recover 时测试进程直接崩） |
| H2 | 已知取舍（Task 7 审查裁决）：cmd_watch 的 Fill 错误分支实际不可达（保留作纵深防御）；`watch.go` 的接线行与 cmd 层无直接测试（全仓库既有边界，library/client 各自包内覆盖充分）；`TestShareLoopCoexistsWithCapture` 只做共存冒烟，深层隔离由依赖方向在编译期保证（注释已如实声明） | 记录在案 |
| I1 | **契约反转**：计划与 §8 写的「再次登记时刷新名字」会让网页改名被 hostname 无声退回（register 在 agent 变化、开关切换、watcher 重启时触发，携带 `Name: hostname()`） | `UpsertDevice` 的 ON CONFLICT 不再覆盖 name——名字只在首登记写入，之后网页改名是粘性的，平台/版本/agents/开关照旧刷新（提交 0a7e535）；db/api 测试已反转断言。主机名变化想改名走网页 |
| I2 | 网页按字符限长、后端按字节限长：30 个中文的设备名提交被 400，且错误文案误导 | 前端 `RenameForm` 提交前按 UTF-8 字节校验并给出正确文案；bad_request 文案改为不误导的表述（提交 0a7e535） |
| I3 | register 请求的 `Name` 字段在已有设备上是服务端忽略的载荷（I1 的后果），客户端未改 | 可接受（Task 8 审查裁决）：首登记时仍是唯一取名来源；`library.register` 处已留注释锚点防将来"修"回覆盖行为；S2 可顺手精简 |

### 15.2 执行阶段的修订（S2 落地后的复查，2026-12-12）

S2 落地之后，从网页上「本机另有同名而内容不同的条目，先在本机改名」这句提示出发，把清单扫描、跨设备归并、发布入口、安装与卸载的链接归属、取指令整条链路复查了一遍。下面是发现的问题与修订，前文与这张表有出入的地方以这张表为准；「依据」一列是钉住它的测试，先看到它失败再改代码。

| # | 问题 / 原设计 | 修订 | 依据 |
|---|---|---|---|
| J1 | `nameClash` 误报：同一个名字下有几个条目就标，内容相同的多份拷贝（真实路径不同）也互相标成「同名而内容不同」 | 按名字下**不同的内容指纹**计数，两个及以上才标 | `TestScanSkillsSameNameSameContentIsNotClash` |
| J2 | 链接只解析一跳：A → B → C 时 B、C 被当成两个条目，`prepare` 按未解析的路径找不到目录 | 解析跟随整条链，上限 32 跳并防成环；`prepareSkill` 用解析后的真实路径打包 | `TestScanSkillsFollowsLinkChain`、`TestResolveFollowsChain`、`TestResolveStopsOnLoop` |
| J3 | 「发布新版本」没有入口：已发布的分享，设备上的内容变了，网页上仍只显示「已开启」 | 分享列表带出当前版本的 `contentSha`；清单每一行的动作由 `web/src/lib/shares.ts` 的 `catalogAction` 判定——没分享过是「开启分享」，已发布且内容不同是「发布新版本」，相同是「已是最新」。`nameClash` 不再是拦截理由，行里写明这一份在哪 | `web/test/shares.test.ts` |
| J4 | 同名发布静默替换：已有同名分享（身份是所有者 + 类型 + 名字）时再开启分享，直接变成它的新版本 | 内容不同时服务端回 409 `name_in_use`、草稿不消耗；网页说明将替换哪个分享的哪个版本，用户点「替换为新版本」（请求带 `replace`）才发布 | `TestPublishSameNameDifferentContentNeedsConfirm`、`TestPublishSameNameNeedsConfirm` |
| J5 | 链接不分归属：安装、卸载、状态核对、对账只看「链接指向 lumen 的库」，不分是哪个分享的——另一个分享装的同名链接在安装时被覆盖，卸载时被删，状态被报成 `missing` | 一律按「指向**这个分享**的实体目录」判断（`agentcfg.SkillLinkPointsInto`）。别的分享的链接：安装算冲突、不覆盖；卸载时保留并报告；状态不算 `missing` | `TestInstallSkillConflictsWithOtherShareLink`、`TestUninstallKeepsOtherShareLink`、`TestCurrentInstallStateForeignLinkIsMissing`、`TestSkillIntactForeignShareLink`、`TestLinkSkillRefusesOtherShareLink` |
| J6 | 仅本机可用的 MCP 没有提示：地址是回环地址，或命令是这台机器上的绝对路径，装到别的设备上不能用 | 清单条目与分享版本带 `localOnly`，网页提示。不阻止发布：两台设备上路径可能相同 | `TestMCPLocalOnly`、`TestScanMCPMarksLocalOnly`、`TestLocalOnlyMCPPassthrough` |
| J7 | 取指令的延迟：设备每 60 秒取一次，点了安装或开启分享要等将近一分钟 | 等待式取指令。设备带 `?wait=N` 请求，服务端没有指令时挂起、每秒查一次、最多 25 秒；一轮里空手而归就接着等，直到本轮间隔用完（默认每段 20 秒）。旧服务端不认等待式（没有响应头 `X-Lumen-Long-Poll`），客户端保持每轮一次，不连着重试。开了等待式的进程第一轮先上报清单再开始等；指令执行完立刻上报安装状态，不等一轮结束 | `TestDeviceJobsLongPoll`、`TestPullJobsWait`、`TestPullJobsWaitOldServer`、`TestTickLongPollWaitsUntilHorizon`、`TestTickLongPollOldServerFallsBack`、`TestTickLongPollReportsCatalogBeforeWaiting`、`TestShareLoopLongPollAgainstServer` |
| J8 | 进不了清单的 skill 不见了：目录里有链接、超过体积上限的 skill 只写日志，清单里没有这一行——用户不知道有这个 skill，也不知道为什么分享不了 | 清单带上它：带原因（`problem`）、没有 `content_sha`。服务端按设备和条目各列一条（两台设备上的原因未必一样），不接受对它的发布（409 `catalog_mismatch`）。它不参与 `nameClash`。网页上置灰、写出原因，没有任何动作 | `TestScanSkillsProblems`、`TestScanSkillsProblemDoesNotClash`、`TestCatalogProblemItems`、`TestPrepareRejectsProblemItem` |
| J9 | **F9 的落实**。`ListCatalogMerged` 写好了但接口没接上，`handleShareCatalog` 仍调不过滤的旧查询：设备关掉清单上报之后，库里留着它上次的清单行，网页照旧列出，还能对着这些行点「开启分享」 | 接口改用 `ListCatalogMerged`（`catalog_enabled = 1`），旧查询 `ListCatalogForUser` 删除 | `TestCatalogViewHidesCatalogDisabledDevice`、`TestListCatalogMergedOrderedByKindNameSHADevice` |
| J10 | **G6 的落实**。同一设备上同名同内容、位置不同的几份归并成一条之后，先后取决于上报顺序 | 查询的排序加 `item_key` 决胜；接口里排设备的比较函数同样带上位置（`slices.SortFunc` 不保证稳定）。**这条没有能变红的测试**：当前的 SQLite 即使不排也按这个顺序返回（去掉 `item_key` 后测试照样通过，做过变异检验），它是把隐含的顺序写成显式的契约 | `TestListCatalogMergedStableOrder`、`TestCatalogViewOrdersSameDeviceByItemKey`（钉的是对外的行为） |
