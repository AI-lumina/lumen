# Lumen M4（打磨与分发）设计文档

**日期**：2026-11-20
**状态**：待用户审阅
**前置**：M1（服务端骨架）、M2（采集闭环）、M3（admin 后台与加固）已合并 main
**Spec 总纲**：`2026-11-19-lumen-design.md` §11 M4 行（经修订）

---

## 1. 范围修订（相较总纲）

| 总纲原定 | M4 实际 | 理由 |
|---|---|---|
| 渲染器全家桶 | **核心渲染器**：word 级 diff、行号、图片渲染器；WebSearch/Task/MCP 维持 JSON 兜底 | 核心收官（用户选定）：低频工具观察实际使用再补，避免过度建设 |
| 统计页 | 个人概览（全员）+ 团队概览（admin） | 澄清选定 |
| backfill | 已在 M2 交付（--backfill） | — |
| 打包分发 | **内网共享 zip**（版本注入 + release 脚本 + Dockerfile + DEPLOY.md） | 澄清选定：零外部依赖 |
| （新增）图片全链路 | 补完 M2 skip 的图片管线 | 基础设施已 80% 就绪 |
| （新增）遗留清尾 | 见 §6 | M2/M3 审查遗留 |

## 2. 图片全链路（方案 A：补完既有管线）

```
转换器（claudecode/codex）
  扫 content 中 base64 图片块 / data-URL → sha256 内容寻址
  → Message.Images = [{sha256, mediaType}]（类型已有，M2 预留）
  → ConversionResult 附带 blobs map[sha][]byte
  白名单 png/jpeg/gif/webp；>10MB 拒绝；同图多次引用只留一份
watcher processReady
  Upload(..., blobs)（M2 签名已有，nil → 实传）
  upload.go 补：blob 上传前 HEAD /api/blobs/<sha> 已存在则跳过（去重）
前端
  images 渲染器：<img loading=lazy src=/api/blobs/<sha>> 缩略图 + 点击放大
```

服务端 blob 端点（ingest 收 blob 字段、GET /api/blobs + ACL 引用预检 + media_type 白名单 + nosniff）**全部已有，无需改动**。

测试：拷 `agentlogs/fixtures/claudecode/images.jsonl` + `codex/images.jsonl` 入 testdata，断言提取数量/ sha / blobs map；watcher 假服务器断言 multipart 携带 blob 字段与 HEAD 去重；mediaType 白名单拒绝用例。

## 3. 渲染器打磨（纯前端）

- **word 级 diff**：diff.tsx 行级染色升级为词级——按空白分词 + 双指针比对（~40 行，不引库），删除词红底、新增词绿底；行首 +/- 染色保留
- **行号**：file.tsx 与 diff.tsx 加行号列；diff 解析 @@ hunk 头起始行号，context/+/- 行连续编号
- **图片渲染器**：§2 的 UI 端（注册到 toolName 无关的消息级 images 字段 + tool-call 内嵌图片）

## 4. 统计页

```
GET /api/stats/overview?days=7|30（requireAuth；CanSee 谓词天然过滤）
  个人（全员可见字段）：
    sessions / totalTokens / costUsd / topModels[3] + daily[{date, count, tokens}]
  admin 附加（role==admin 才序列化）：
    team: {sessions, tokens, costUsd, activeUsers}
    topRepos[5] / topMembers[5] / modelBreakdown
前端：列表页顶部统计卡片区 + 时间范围切换（7/30 天）
     admin 显示「团队」切换；按日柱状 = 纯 div 柱（M2 活动图同款），不引图表库
```

SQL 全部为单条聚合（GROUP BY date/model/repo/user），走既有 `TranscriptCanSeeSQL` 谓词。

## 5. 打包分发（内网 zip）

- **版本注入**：`-ldflags "-X main.version=$(git describe --tags --always) -X main.commit=$(git rev-parse --short HEAD)"`；`lumen --version`；`lumen-server` 启动横幅含版本
- **`scripts/release.sh`**（Git Bash 可跑）：全量测试 → web build → 交叉编译（win/amd64 客户端+服务端，linux/amd64 服务端）→ 组装三个 zip（含 DEPLOY.md）→ 输出校验和 sha256
- **Dockerfile**：多阶段（golang build → distroless/base 或 alpine 运行静态二进制），暴露 3000，VOLUME /data，~15 行
- **DEPLOY.md**：环境变量表（LUMEN_SECRET/LUMEN_ADDR/LUMEN_DATA——纯密码模式，无 OAuth 配置项）、首次 `-seed-admin`、数据目录持久化、升级 = 停止 → 覆盖 → 启动（迁移自动跑）
- 更新方式：覆盖 exe；watcher 单例锁下先停进程（文档写明）

## 6. 遗留清尾

| # | 项 | 位置 |
|---|---|---|
| 1 | reset-password 吊销该用户全部 sessions | internal/api/admin_handlers.go + 测试 |
| 2 | vite manualChunks 拆 react / react-markdown / vendor（消 500KB 单 chunk） | web/vite.config.ts |
| 3 | lumen-server graceful shutdown（SIGTERM/SIGINT → 日志退出） | cmd/lumen-server/main.go |

## 7. 验收标准

| # | 场景 | 预期 |
|---|---|---|
| 1 | 含图片的 claude/codex 真实会话采集 | 详情页图片正常显示（blob ACL 保护的 URL）；重复上传同图不重复传 |
| 2 | word 级 diff / 行号 | Edit/Write/Read 渲染正确（fixtures 手测） |
| 3 | 统计页 | 个人卡片数字与列表一致；admin 团队 tab 出现；member 无团队字段（响应无泄露） |
| 4 | `scripts/release.sh` 本机跑通 | 产出三个 zip + sha256；`lumen --version` 输出版本；Docker build 可选验证 |
| 5 | 清尾三项 | 各自测试/验证通过 |
| 6 | 全量 | go vet/gofmt/test 全绿 + web build 绿 |

## 8. 任务分组（供实施计划）

① 版本注入 + release.sh + Dockerfile + DEPLOY.md → ② 图片链路（转换器提取 + watcher 携带 + HEAD 去重）→ ③ 渲染器（word-diff + 行号 + 图片）→ ④ 统计端点 + 卡片区 → ⑤ 清尾三项 → ⑥ 验收。
