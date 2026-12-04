# 阶段二对账引擎实施计划

> 控制器 inline + 子 agent 混合执行；设计唯一事实源：`specs/2026-12-04-lumen-stage2-sync-design.md`。S3 引擎勘察报告（2026-12-04）是 install.go 拆分的依据。

### Task 1: `internal/reconcile` —— ScanRepo + 打包 + redact 闸门（T1/T2）
### Task 2: `library.InstallFromContent` / `InstallMCPFromContent` 抽取（T3）——install.go 的 installVersion 拆成「取输入」与「installFromContent(ver, archive)」，既有 job 路径行为不变
### Task 3: 对账引擎本体（desired/actual diff、版本计数、冲突即停、消失即卸、上报过滤）（T4/T5）
### Task 4: `lumen sync` 配置面 + watcher ReconcileLoop 接线（T6）
### Task 5: `scripts/sync-smoke.sh` + 验收记录 + 文档（AGENTS/DEPLOY/方向文档 §9）

### 网页（并行实施，spec §12）
- 页面：Projects 列表（`/projects`）、Project 工作台（`/projects/:id`，看板/任务表格/动态 tab + 配置面板：成员/仓库/关联即同意/归档）、Task 详情（`/tasks/:id`：字段、简报复制、评论、附件、关联会话含「另有 N 个」、提交、动态）。
- 模式：TanStack Query（refetchInterval 15s 于看板/动态）；类型镜像 `internal/task/types.go`；路由与 TopNav 抽出（main.tsx 现无壳）；PWA manifest + 两枚图标 + `<link rel="manifest">`；构建 `tsc --noEmit && vite build`。
- 验收：spec §18 A3（项目页）、A4（任务页与看板）、A5（简报复制）、A14（manifest）——浏览器手测部分由控制器以浏览器自动化执行。

### 全链路总装（最后）
用户测试仓库（GitHub `JJFighting/lumen-test`，现为空）：推送团队仓库布局 → `lumen sync <url>` 真实拉取 → claude 隔离 HOME 落 skill junction → claude hook（安装 + 接收器事件 + drain）→ `lumen mcp install --print` + server 冒烟 → web 构建 embed + 浏览器走查。hook 相关只测 claude（用户指定）。

## 计划级修订记录

| # | 修订 | 原因 | 日期 |
|---|---|---|---|
| 1 | 对账 MCP 的密钥扫描跑在剥掉整行注释之后的文本上 | 用户仓库 yaml 的注释含语法示例 `{{lumen-secret:槽}}`，全文本扫描会误判「槽名不合法」而拒装（e2e 实测暴露） | 2026-12-04 |
| 2 | 槽形态但槽名不在 `[A-Z0-9_]` 的条目拒装（Problem），不再静默把字面量写进 agent 配置 | 同一轮 e2e 暴露：小写槽提取不到 → 引擎当无槽 → 状态 ok 但配置里是未解析字面量 | 2026-12-04 |
| 3 | `ensureCheckout` 校验 origin URL；换仓库时重克隆 | 实现子 agent 自测发现：只比分支的话换仓库后 pull 永远拉旧仓库 | 2026-12-04 |
| 4 | 同内容但实体/链接/配置条目被破坏 → 同版本重装自愈（版本不涨）；换仓库后旧 slug 条目按消失卸载 | 收敛语义，实现子 agent 补充并有测试覆盖 | 2026-12-04 |
