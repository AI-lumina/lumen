# M3 验收记录（Task 8）+ 里程碑终审

日期：2026-11-20 · 分支 `m3-admin`（HEAD 779bb37）· 本机执行

环境：Go 1.27（`/c/Program Files/Go/bin`）；web 构建用 bun；server 二进制
`go build -o %TEMP%/m3-accept/lumen-server.exe ./cmd/lumen-server`（webdist 已先
`bun run build`，embed 为真实前端）。
数据目录 `%TEMP%\m3-accept\data\`（seed：`-seed-admin admin:adminpass123` →
`seeded user "admin" role=admin`），server：
`LUMEN_SECRET=m3-acceptance-secret-0123456789abcdef lumen-server.exe -addr 127.0.0.1:3996 -data <tmp>/data`（后台，已停）。
全部状态在 %TEMP%，未触碰真实用户配置 / keyring。

---

## 一、验收结果（spec §6）

| # | 场景 | 结果 | 证据摘要 |
|---|------|------|----------|
| 1 | 用户 tab API 全操作 | **PASS** | admin 登录 200（Bearer + Cookie 两路径均 200）。建 bob → 200 `role=member`；短密码 → 400 `bad_request`；重名 → 409 `conflict`；列表含 createdAt。改角色 bob→admin 200，bob 即刻 `/api/me` role=admin（ValidateSession 实时重读）；`role:"superadmin"` → 400；改回 member 200。重置密码 200 → 新密码登录 200、旧密码 401；短密码重置 400；未知用户 404。删除：自删 400 `cannot_delete_self`；2-admin 场景删另一 admin 200（sessions/repo_acl FK 级联，测试 `TestAdminResetAndDeleteUser` 断言级联为 0）；再删 404；列表只剩 admin |
| 2 | ACL 矩阵生效 | **PASS** | admin ingest `github.com/acme/demo`（repo 行 1914a7d5…）；carol（member）授权前列表空。`PUT /api/admin/acl {grants:[[carol,repo]]}` 200 → **立即**可见（transcripts 含该行且响应无 userId 键）；同矩阵再 PUT → grants 仍 1 条（幂等）；`{grants:[]}` → **立即**不可见；`no-user`/`no-repo` → 400 `unknown_ref`（detail 报第一个违规者）且失败 PUT 不改矩阵；member PUT 矩阵 / 用户列表 → 403 |
| 3 | 正则扩量 | **PASS** | `go test ./internal/redact/ -count=1 -v`：12 个测试全绿。`patterns_full.go` grep `'^	"'` = **1647** 条（生成器报告 total=1647 compiled=1647 skipped=0；TS 文件头写 1648 是把 interface 声明行误计入，提交 44c8a4f 消息已勘误）。真实样本遮蔽（临时测试，验后已删）：sk-ant-api03-… 82 字符全遮；`ghp_`+36 位 → 40 个 `*`；`AKIA`+16 位（AWS 样例）→ 20 个 `*`。既有精选 27 条优先、负例测试零回归 |
| 4 | Minor 债清理 | **PASS** | `go test ./... -count=1` 10 个包全 ok；`cd web && bun run build`（tsc --noEmit + vite）绿。各项覆盖见下表 |
| 5 | web build + bundle | **PASS** | 构建产物 `index-DswLeeCY.js`（510KB/gzip 157KB）grep 确认含 `"/admin"` 路由、「权限矩阵」「管理后台」「有未保存的更改」「尚未分配给任何人」、错误码 `cannot_delete_self`/`unknown_ref`；`GET /admin` → 200 text/html；hash 资产 `Cache-Control: immutable` |
| 6 | 实机（用户执行） | **DEFERRED-USER** | 清单见下节 |

### Minor 债 → 测试覆盖

| # | 债项 | 提交 | 覆盖 |
|---|------|------|------|
| 1 | DenyDeviceCode 返回 Exec 错误 | 4674b0b | `TestDenyDeviceCodePropagatesExecError`（关连接池构造底层故障）；deny 端点 `writeErr(500)` 分支 + 既有 deny 200 回归 |
| 2 | embed.go 静态测试 | 4674b0b | `embed_test.go` 4 个测试：根路径 html+no-cache、`/t/x` SPA fallback、`/api/missing` 不落 fallback、`..%2f` 遍历拒绝、assets immutable 头（计划 6 项全覆盖） |
| 3 | 渲染器输出截断 | **未提交（工作树）** | bash/grep/json 三处走 `format.ts clampOutput`（单点实现，MAX_RENDER_CHARS=100_000）+ 截断黄字提示；`tsc --noEmit` + vite 构建绿（web 无测试设施，build 即验收，与计划一致）。⚠️ 见 finding I-2 |
| 4 | wire 省略 owner userId | 7b21b76 | `TestTranscriptRowHidesOwnerUserID`（列表+详情双断言）；实机 grep 列表响应 0 处 `userId` |
| 5 | LUMEN_TOKEN 注入口 | 779bb37 | `TestLoadAuthEnvTokenFallback`（env 回退 + keyring 优先于 env）；watch 未登录文案已补提示 |

---

## 二、终审发现（fresh eyes）

### Critical

无。

### Important

- **I-1 唯一 admin 自降角色 → 全系统 0 admin 锁死（已在实机复现）**。
  `PUT /api/admin/users/{id}/role` 对「降级唯一 admin（含自降）」无守卫：
  `SetUserRole`（internal/db/user.go:80）无条件 UPDATE，`handleAdminSetRole`
  （internal/api/admin_handlers.go:80）只校验枚举值。复现：唯一 admin 自降 member
  → 200 → 全部 `/api/admin/*` 403，无任何 API 路径可恢复（bootstrap「首用户=admin」
  仅在 users 表为空时触发），只能直接改库。删除路径有 `cannot_delete_self` +
  `last_admin` 双守卫，角色变更路径完全没有。建议：demote 前查 `CountAdmins()`
  （复用现成函数），目标为 admin 且 `n<=1` → 400 `last_admin`；前端 select 对自己
  亦可给出同样提示。UI 侧 Admin.tsx 角色 select 对包括自己在内的所有行开放，放大了
  误操作风险。**建议合并前修复（小改动）**。
- **I-2 Minor 债 #3（渲染器截断）实现在工作树、未提交**。5 个文件未提交：
  `web/src/lib/format.ts`、`web/src/components/renderers/{bash,grep,json}.tsx`、
  `internal/api/webdist/index.html`（新构建产物 hash）。本验收是按工作树状态验证的
  （全部通过）；但按提交历史验收则债 #3 缺失，且已提交的 index.html 引用的旧 hash
  资产本地已不存在。**合并前需补提交（如 `fix(web): renderer output clamping`）**。

### Minor

- **M-1 reset-password 不吊销既有会话**。admin 重置密码（如怀疑凭据泄露）后，目标
  用户旧 session token 仍有效。删除用户有 FK 级联清 sessions，重置密码没有对应动作。
  spec 未要求，记录为后续加固项（`DELETE FROM sessions WHERE user_id=?`）。
- **M-2 PUT /api/admin/acl 校验与写入非同一事务（TOCTOU 窗口）**。`existingIDs`
  预检与 `SyncACL` 之间若有用户被删，INSERT 触发 FK 错误 → 500（而非 400）。
  事务回滚保证矩阵不被破坏（已测失败 PUT 零副作用），仅状态码语义不精确，概率极低。
- **M-3 username 无格式约束**。空串被拒，但纯空白 / 超长 / 控制字符用户名可建
  （`handleAdminCreateUser` 只查 `== ""`）；唯一索引为 `WHERE username != ''`。
  建议后续加 trim + 长度上限。前端渲染均为 React 文本节点（无
  dangerouslySetInnerHTML，全仓库 grep 为零），无 XSS 面，仅展示观感问题。
- **M-4 `last_admin` 删除守卫实际不可达**（纵深防御定位正确）：唯一 admin 删自己
  先命中 `cannot_delete_self`。测试注释已如实说明。配合 I-1 修复后角色降级才真正
  需要 `CountAdmins` 守卫。
- **M-5 `existingIDs` IN 占位符数量无上限**。grants 引用超过 SQLite 变量上限
  （modernc 默认 32766）会报错 → 500。小团队矩阵远达不到，记录备查。
- **M-6 webdist 资产不入库为既有模式**（.gitignore 忽略 assets/ 仅留 index.html），
  新 clone 后必须先 `bun run build` 再 `go run`，否则 embed 引用 404。M1/M2 已如此，
  非本里程碑引入，建议后续在 README 记一笔。
- **M-7 粘性保存条在底部**（AclMatrix.tsx `sticky bottom-0`），plan Task 4 写的是
  「顶部粘性条」。宽矩阵横向滚动时底部条更合理，属规格偏差但体验更优，不改。

### 债务提交 / Admin UI 复查结论

- 4674b0b / 7b21b76 / 779bb37（controller 直写）：实现与测试一一对应，无过度设计；
  device.go 错误传播、`json:"-"`（服务端内部仍可用结构体字段）、LUMEN_TOKEN 优先级
  （keyring > env）均正确。通过。
- Admin.tsx / AclMatrix.tsx：React 文本节点渲染无 XSS；乐观更新 + 回滚 + onSettled
  invalidate 正确；矩阵编辑态 `uid|rid`（id 为 128-bit hex，无 `|`）+ grantsKey 内容
  比对避免窗口重取打断编辑，脏检查/放弃/保存语义正确；TriStateCheckbox indeterminate
  用 ref 驱动正确。唯一状态瑕疵：admin 自降后本地 `me` 缓存未失效，导航仍显示 Admin
  入口直至下次请求 403（服务端兜底，属 UX 小项，且根因是 I-1 的服务端缺口）。

---

## 三、整体检查

- `go vet ./...` 干净；`gofmt -l .` 无输出；`go test ./... -count=1 -v`：**116/116 PASS**。
- `cd web && bun run build`：tsc --noEmit + vite 绿（352 模块）。
- git log：13 个提交，`feat/fix/docs` conventional 前缀、小步原子、无 merge 噪声；
  spec → plan → 8 个实现提交 → 3 个债务提交，顺序与 plan 任务分组一致。
- spec §6 覆盖：1-5 自动化全 PASS，6 实机项转入用户清单。

## 四、DEFERRED-USER（用户实机清单）

1. 浏览器视觉走查 `/admin`：两个 tab 布局、角色下拉、重置密码浮层卡片、删除确认框、
   矩阵行/列全选半选态、未授权仓库黄点、底部粘性保存条（自动化只能到 API/bundle 层）。
2. `lumen login` 真实浏览器 device flow + keyring 落盘（M2 遗留）。
3. `lumen install` 自启注册 + 真实会话采集端到端（M2 遗留）。

## 五、结论

验收 1-5 全部 PASS，116/116 测试绿，vet/gofmt/build 干净。**结论：待两件事完成后即可合并**——
① 补提交工作树中的债 #3 五个文件（I-2）；② 建议（非阻塞但强烈建议）顺手修复 I-1
角色降级守卫（约 10 行 + 1 个测试）。其余为 Minor 记录项，不阻塞。
