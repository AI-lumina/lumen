# Lumen 设计文档

**日期**：2026-11-19
**状态**：待用户审阅
**项目定位**：团队 AI coding agent 会话观测平台（观测型），从零用 Go 重写，取代 agentlogs fork 的定制路线。

---

## 1. 背景与动机

前序工作：对 agentlogs 做了全量源码分析并 fork 定制（`agentlogs/client-optimizations` 分支），在实战中验证了 watcher 架构（沙盒免疫采集）、一键安装体系、脱敏扩展等。fork 路线暴露的局限：

- 111MB 的 Bun 编译 exe、Windows 兼容性硬伤（hook 生态依赖 bash）
- TS 全栈导致两端 schema 同步靠纪律（计价逻辑五处复制、类型倒挂是既成事实的债）
- 权限模型（三档 visibility 语义分裂）与团队诉求（**管理员逐人分配仓库可见性**）不匹配

结论：团队一等公民只有 Codex + Claude Code 两家（转换器可裁到 ~4k 行），全量重写成本可控，收益（单二进制、schema 编译期一致、权限模型从零设计）明确。

## 2. 核心决策记录

| 决策 | 结论 | 理由 |
|---|---|---|
| 语言 | **Go 全栈**（客户端 + 服务端 API） | watcher 是 IO 型工具，任何编译语言性能都过剩；Go 的单二进制（~10-15MB vs 111MB）、交叉编译、开发速度综合最优；两端共享 schema struct，编译期一致 |
| 代码组织 | 单 Go module + 内嵌 React（go:embed） | `internal/transcript` 一份类型定义两端共用；分发物就是两个二进制 |
| 采集架构 | **纯 watcher 守护进程**（无任何 agent hook） | Codex 沙盒击穿 hook 的教训；Claude Code 插件 hook 可选保留场景仅剩 commit 链接注入，MVP 不做 |
| 权限模型 | **白名单式逐人分配**（user × repo ACL） | 管理诉求：默认不可见，admin 分配后才可见；自己上传的永远自己可见；admin 全可见 |
| 认证 | **GitHub OAuth（主）+ admin 创建账号密码（辅）**，CLI 统一 device flow | 双模式并存；`GITHUB_*` 不配置则纯密码模式可独立运行 |
| Admin 引导 | **第一个完成登录的用户自动成为 admin** | users 表为空时判定；启动日志明确提示。**2026-12-07 实现订正**：产品没有自助注册入口，密码登录只核对已有用户——空库必须先用 `-seed-admin user:pass` 创建首个管理员（此时才自动给 admin 角色），启动横幅已改为提示这一点 |
| 前端 | React 19 + Vite 纯 SPA + TanStack Query + shadcn/ui | transcript 详情渲染复杂度需要 React 级前端；embed 进服务端二进制 |

## 3. 总体架构

```
lumen/
├── cmd/lumen/              # 客户端二进制：watcher + login/install/upload 子命令
├── cmd/lumen-server/       # 服务端二进制（React 前端 go:embed 内嵌）
├── internal/transcript/    # ★ 两端共享：UnifiedTranscript struct + codex/claudecode 解析器 + usage 聚合
├── internal/redact/        # 脱敏（密钥正则 + 敏感文件规则，客户端上传前执行）
├── internal/store/         # 客户端本地状态（SQLite：指纹/commit去重）
└── web/                    # React + Vite 前端（构建产物嵌入 server）

数据流：
  lumen watcher（用户机器，开机自启）
    → 轮询 ~/.codex/sessions + ~/.claude/projects（排除 .zst 归档）
    → mtime/size 指纹 + 2 轮稳定防抖 → 解析为 UnifiedTranscript
    → 脱敏（敏感文件 + 密钥正则） → sha256 → multipart POST /api/ingest
    → commit 回读：rollout/transcript 中 function_call(_output)/tool_use(_result)
      配对解析 [branch sha] title → POST /api/commit-track（sha 持久化去重）
  lumen-server（自托管单二进制）
    → SQLite 元数据 + blob 文件（内容寻址）→ React 前端（ACL 过滤的仪表盘/详情/admin）
```

## 4. 客户端设计（cmd/lumen）

### 4.1 watcher 核心循环（继承 fork 已验证实现）

- 轮询周期默认 10s，`--interval` 可调
- **指纹防抖**：mtime/size 组合指纹，连续 2 轮不变才上传（进行中的会话不传半成品）
- **指纹持久化**（SQLite kv）：重启后已上传且未变的文件直接跳过，不重转
- **单实例锁**：本地端口监听，崩溃自动释放
- **未登录整轮跳过**（首次 warn 一次）+ **连续失败指数退避**（上限 60s）

### 4.2 重写即做对的优化（迁移自 agentlogs 分析）

| # | 项 | 做法 |
|---|---|---|
| 1 | 计价/统计收口 | `internal/transcript/usage.go` 单一聚合点；解析器只报原始五路数据（input/cached/cacheWrite/output/reasoning），口径全系统唯一 |
| 2 | schema 同源 | Go struct 一份，两端编译共享；`go vet` 即校验 |
| 3 | token 存储 | **OS keyring**（Windows Credential Manager，go-keyring）——不做明文文件 |
| 4 | install 流程极简 | 纯 watcher 无 hook 注册、Go 单文件无需自举复制；install = 注册开机自启 + 首次登录 |
| 5 | 历史补传 | `lumen backfill` 全量扫描一轮（指纹去重），解决默认 limit 截断 |
| 6 | commit 关联内建 | watcher 回读解析，sha 持久化去重 |
| 7 | 脱敏盲区修复 | 敏感文件判定覆盖 Bash 命令触及（stdout/stderr 整段遮蔽）与 Edit diff（fork 已验证的规则移植） |
| 8 | Windows 原生 | 零 bash 依赖、路径统一 `os.tmpdir()`、`where` 探测 |

### 4.3 命令面（MVP）

```
lumen                     # 双击引导：login → install → 按 Enter 关闭（TTY）
lumen login <host>        # device flow（浏览器 8 位码），token 入 keyring
lumen watch [--once|--backfill|--interval Ns]
lumen install             # 注册开机自启 + 立即拉起 watcher（幂等）
lumen upload [file]       # 手动上传（调试/补漏）
lumen allow / deny        # 仓库 allowlist（客户端侧，默认 denylist 模式）
lumen status
```

## 5. 服务端设计（cmd/lumen-server）

### 5.1 数据模型（SQLite，迁移用 golang-migrate 风格内嵌 SQL）

```
users        id, github_id?, username, email, display_name, password_hash?(argon2id),
             role(admin|member), created_at
sessions     token_hash(sha256), user_id, expires_at        -- 只存 hash
repos        id, repo("github.com/o/r" 归一化), last_activity
repo_acl     user_id × repo_id                               -- 白名单矩阵
transcripts  id, repo_id?, user_id, transcript_id, sha256, source,
             统计字段(tokens/cost/行数/消息数...), created_at, updated_at(毫秒)
commits      transcript_id, sha, title, branch, timestamp
blobs        sha256 主键, media_type, size
transcript_blobs  多对多（兼作 blob 引用计数）
device_codes code, user_code, status, expires_at
```

### 5.2 权限模型（单点 SQL 谓词）

```
可见(transcript t, 用户 u) =
    t.user_id == u.id             // 自己上传的永远可见
    || u.role == admin            // admin 全可见
    || (u, t.repo_id) ∈ repo_acl  // 白名单命中
```

- 严格白名单：新仓库日志默认仅上传者+admin 可见；admin 分配后其他人可见
- 无仓库的私有会话（cwd 不在 git 内）= 个人区，仅本人+admin
- **ACL 只管「看」不管「传」**：任何认证用户可上传，支持「先传后分配」流程（已确认）
- 列表 / 详情 / 统计 / blob 访问全部经由同一谓词函数，杜绝 agentlogs 的语义分裂

### 5.3 服务端债的修正（重写即做对）

| agentlogs 的债 | lumen 做法 |
|---|---|
| ingest 非原子 | 全部 DB 写入单事务 + blob 批量插入 |
| blob 无 GC | `transcript_blobs` 引用计数，删 transcript 清无引用 blob |
| 存储 key 无属主隔离 | 直接用 DB id 做存储文件名 |
| 三档 visibility 语义分裂 | 砍掉，可见性完全由 ACL 决定 |
| 时间戳双轨 | 统一毫秒 |
| GitHub API 阻塞 ingest | 默认可见性判定整体删除 |

### 5.4 ingest 语义（沿用 fork 验证）

客户端声明 sha256 + 服务端重算校验 → zod 等价的 Go struct 严格解码 → `(user_id, transcript_id)` 幂等 upsert → blob 越权引用预检（引用未随请求上传的 sha 必须已有权访问）→ blob head-before-put 去重 → 事务提交。

## 6. 认证设计

```
GitHub OAuth（可选配置）   POST /api/auth/github/*     授权码流程，Go 自写 ~100 行
密码账号（admin 创建）     POST /api/auth/password/login   argon2id 校验
CLI 统一 device flow       POST /api/device/code|token
                             浏览器 /device 页：未登录→登录页（GitHub 或密码）
                             已登录→显示 8 位码 → Approve → CLI 轮询拿 token
Admin bootstrap            users 表为空时，第一个完成任意登录者自动 admin
                           （启动日志提示"下一个登录将成为管理员"）
Session                    随机 32B token，DB 存 SHA-256，30 天滑动过期
                           浏览器 HttpOnly cookie / CLI Bearer
```

## 7. API 面（Go 1.22 net/http + chi）

```
认证/设备   POST /api/device/code|token   POST /api/auth/password/login
           GET /api/auth/github/(login|callback)   POST /api/auth/logout
采集(Bearer) POST /api/ingest   POST /api/commit-track
           GET/HEAD /api/blobs/{sha256}（ACL 谓词控制）
业务       GET /api/me | /api/repos（我可见的）| /api/transcripts?repo=&cursor=
           GET /api/transcripts/{id}   GET /api/stats/dashboard
admin      GET/POST /api/admin/users   PUT /api/admin/users/{id}/role
           GET/PUT /api/admin/acl   DELETE /api/admin/transcripts/{id}
```

## 8. 前端设计（web/）

- React 19 + Vite 纯 SPA，TanStack Query + React Router，Tailwind + shadcn/ui（CLI 拉取）
- **详情页渲染注册表模式**：`toolName → renderer` 映射 + 通用骨架（折叠/错误标记/统计徽章）；特化渲染器（diff/文件/grep/bash/todo）各一文件——吸取 agentlogs 2300 行巨石教训
- 消息分段折叠 + `#msg-N` 锚点 + steering 嵌套组：交互模式借鉴 agentlogs 已验证设计
- admin 页：用户列表 + 仓库勾选矩阵（全选/未分配提醒）
- 开发：Vite dev server 代理 Go API；构建：`go:embed` 进 lumen-server

## 9. 部署

- **lumen-server**：单二进制 + `./data`（SQLite + blob）。`LUMEN_SECRET` 必填；`GITHUB_CLIENT_ID/SECRET` 可选（不配 = 纯密码模式独立可用）。Dockerfile（distroless ~20MB）。
- **lumen 客户端**：`GOOS=windows go build` 单 exe ~10-15MB，GitHub Releases / 内网共享分发；双击 → setup 引导。

## 10. 测试策略

- 解析器 golden test：**直接拷贝 agentlogs 的 `fixtures/claudecode、codex` 真实样例**作测试数据
- 权限矩阵集成测试表：owner / admin / ACL 命中 / ACL 未命中 / 无仓库私有 / blob 越权引用
- watcher 状态机单测（record/reset/wait/ready/skip-uploaded 五态，fork 已有同款）
- API 契约测试：ingest 幂等（created/updated/unchanged 三态）+ device flow 全流程

## 11. 里程碑

| # | 内容 | 验证 |
|---|---|---|
| M1 | 服务端骨架：迁移 + 密码登录 + device flow + admin bootstrap + ingest/commit-track | curl 全流程 + 权限矩阵测试 |
| M2 | 采集闭环：internal/transcript 两家解析器 + 脱敏 + `lumen watch` + 最小前端（列表+详情） | 本机真实会话采集上服务器 |
| M3 | GitHub OAuth + admin 后台（用户/ACL）+ keyring | 双账号验证白名单 |
| M4 | 前端打磨（渲染器全家桶/统计）+ backfill + 打包分发 | 团队真机灰度 |

## 12. 与参考项目的关系

- **借鉴**：agentlogs 的 UnifiedTranscript 概念模型、脱敏规则集、watcher 状态机（fork 已验证）、fixtures 测试数据、ingest 幂等语义、前端交互模式
- **有意偏离**：纯 watcher（弃 agent hook）、白名单 ACL（弃三档 visibility）、Go 全栈（弃 TS/Bun）、token 入 keyring（弃明文 SQLite）、双模式认证（弃 better-auth 依赖）
- fork（`agentlogs/client-optimizations`）继续可用作过渡，lumen M2 完成后切换
