# Lumen M3（Admin 后台与安全加固）Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Admin 后台（用户管理 + ACL 矩阵 UI 与端点）、密钥正则全量 1648、M2 Minor 债清理，通过验收。

**Architecture:** 在 M1/M2 基础上增量：服务端 4 个 admin 端点（复用 TranscriptCanSeeSQL 谓词体系与 requireAdmin 中间件）；前端 /admin 两 tab（纯 Tailwind，无新依赖）；一次性 Go 生成器把 agentlogs 的 1648 条 TS 正则转 RE2 生成 patterns_full.go。

**Tech Stack:** Go 1.27（modernc sqlite、chi）、React 19 + Vite + Tailwind v4（已有）、Bun（web 构建，npmmirror 已配）。

**Spec:** `docs/superpowers/specs/2026-11-20-lumen-m3-admin.md`

**约定（所有任务通用）：** `export PATH="$PATH:/c/Program Files/Go/bin"`；bun 在 `"$USERPROFILE/.bun/bin/bun.exe"`；`export NPM_CONFIG_REGISTRY=https://registry.npmmirror.com`；TDD（test → fail → impl → pass → commit）；`go vet ./... && gofmt -l .` 干净；分支 `m3-admin`。

---

### Task 1: ACL 矩阵端点（GET/PUT）

**Files:** Create `internal/db/acl_admin.go`、`internal/db/acl_admin_test.go`；Modify `internal/api/admin_handlers.go`、`server.go`（注册路由）；Test `internal/api/admin_acl_test.go`

- [ ] **db 层失败测试**（acl_admin_test.go）：

```go
func TestSyncACLFullMatrix(t *testing.T) {
	d := newTestDB(t)
	u1, _ := d.CreateUser(CreateUserParams{Username: "a"})
	u2, _ := d.CreateUser(CreateUserParams{Username: "b"})
	r1 := d.mustCreateRepo(t, "github.com/o/r1")
	r2 := d.mustCreateRepo(t, "github.com/o/r2")
	// 初始：u1→r1；同步到 {u1→r2, u2→r1, u2→r2}：删 u1r1、增 3 条、r1r2 都在 repos
	if err := d.SyncACL([]Grant{{u1.ID, r1}}); err != nil { t.Fatal(err) }
	err := d.SyncACL([]Grant{{u1.ID, r2}, {u2.ID, r1}, {u2.ID, r2}})
	if err != nil { t.Fatal(err) }
	got, _ := d.ListAllACL()
	if len(got) != 3 { t.Fatalf("grants=%v", got) }
	// 幂等：重复同矩阵 → 零变化
	d.SyncACL([]Grant{{u1.ID, r2}, {u2.ID, r1}, {u2.ID, r2}})
	got2, _ := d.ListAllACL()
	if len(got2) != 3 { t.Fatalf("not idempotent: %v", got2) }
}

func TestSyncACLRejectsUnknownRefs(t *testing.T) {
	d := newTestDB(t)
	if err := d.SyncACL([]Grant{{"no-user", "no-repo"}}); err == nil {
		t.Fatal("expected FK error surfaced")
	}
}
```

（`Grant struct{ UserID, RepoID string }`；`mustCreateRepo` 已存在于 acl_test.go。）

- [ ] **db 实现**（acl_admin.go）：

```go
package db

// ListAllACL 返回全量矩阵（admin UI 用）。
func (d *DB) ListAllACL() ([]Grant, error) {
	rows, err := d.Query(`SELECT user_id, repo_id FROM repo_acl`)
	if err != nil { return nil, err }
	defer rows.Close()
	var out []Grant
	for rows.Next() {
		var g Grant
		if err := rows.Scan(&g.UserID, &g.RepoID); err != nil { return nil, err }
		out = append(out, g)
	}
	return out, rows.Err()
}

// SyncACL 全量矩阵替换：事务内 DELETE 全部 + 批量 INSERT（外键校验依赖 schema）。
func (d *DB) SyncACL(grants []Grant) error {
	tx, err := d.Begin()
	if err != nil { return err }
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM repo_acl`); err != nil { return err }
	for _, g := range grants {
		if _, err := tx.Exec(`INSERT INTO repo_acl (user_id, repo_id) VALUES (?,?)`, g.UserID, g.RepoID); err != nil {
			return err
		}
	}
	return tx.Commit()
}
```

- [ ] **api 失败测试**（admin_acl_test.go）：admin GET → 矩阵含 users/repos/grants 三键；PUT 同体 round-trip；member PUT → 403；PUT 引用不存在 user id → 400。

- [ ] **handler 实现**：`handleAdminGetACL`（ListAllACL + `GET users id/username/role` + `GET repos id/repo/last_activity`）与 `handleAdminPutACL`（解码 `{grants:[[uid,rid],...]}`，uid/rid 必须在库——先 SELECT 校验集合，否则 400 `unknown_ref`，再 SyncACL）。注册 `admin.Get("/acl", ...)`、`admin.Put("/acl", ...)`。

- [ ] 全绿 → Commit `feat(db,api): full-matrix ACL endpoints`

### Task 2: reset-password + delete user

**Files:** Modify `internal/db/user.go`（UpdatePassword/DeleteUser/CountAdmins）；Modify `internal/api/admin_handlers.go` + `server.go`；Test 并入 admin_acl_test.go

- [ ] **失败测试**：

```go
func TestAdminResetAndDeleteUser(t *testing.T) {
	s, ts := newTestServer(t)
	admin := createPasswordUser(t, s, "admin", "pw123456") // 第一个=admin
	member := mustCreateUser(t, s, "victim")
	token := login(t, ts, "admin", "pw123456")
	// reset-password：member 无密码 → admin 设新密码 → member 可用新密码登录
	authedPost(t, ts, token, "/api/admin/users/"+member.ID+"/reset-password",
		`{"password":"newpass99"}`, 200)
	if login(t, ts, "victim", "newpass99") == "" { t.Fatal("new password not effective") }
	// 短密码 400
	authedPost(t, ts, token, "/api/admin/users/"+member.ID+"/reset-password",
		`{"password":"short"}`, 400)
	// 删除保护：删自己 400；member 不存在后 404
	authedDelete(t, ts, token, "/api/admin/users/"+admin.ID, 400)
	authedDelete(t, ts, token, "/api/admin/users/"+member.ID, 200)
	authedGet(t, ts, token, "/api/admin/users") // 列表只剩 admin
}
func TestDeleteLastAdminProtected(t *testing.T) {
	s, ts := newTestServer(t)
	admin := createPasswordUser(t, s, "root", "pw123456")
	token := login(t, ts, "root", "pw123456")
	// 降级自己为 member → 那将是 0 admin → 拒绝？本测试聚焦 delete：仅剩 admin 时删除被拒
	authedDelete(t, ts, token, "/api/admin/users/"+admin.ID, 400)
}
```

- [ ] **db 实现**：`UpdatePassword(id string, hash *string) error`（hash 为 nil 时清密码=变 OAuth-only，M3 直接支持字符串哈希即可）；`DeleteUser(id string) error`；`CountAdmins() (int, error)`。

- [ ] **handler**：`handleAdminResetPassword`（`auth.HashPassword` + ≥8 校验 + UpdatePassword）；`handleAdminDeleteUser`（`UserFrom(r).ID == chi.URLParam id` → 400 `cannot_delete_self`；目标 role==admin 且 `CountAdmins()==1` → 400 `last_admin`；`DeleteUser`；FK 级联清 sessions/repo_acl 已由 schema 保证）。注册路由。

- [ ] 全绿 → Commit `feat(api): admin reset-password + delete user with last-admin guard`

### Task 3: 前端 /admin 布局 + 用户 tab

**Files:** Create `web/src/pages/Admin.tsx`；Modify `web/src/main.tsx`（路由）、`web/src/api.ts`（如需 DELETE/PUT 泛型已够则不动）；Modify `web/src/pages/List.tsx`（导航加 admin 入口，仅 role==admin 显示——从 /api/me 读）

- [ ] 实现规格：
  - `/admin` 路由；页头两个 tab（用户 / 权限矩阵），本地 state 切换
  - 用户 tab：`useQuery ['/api/admin/users']` 表格（username/role/createdAt）；行内角色 `<select>`（admin/member，onChange 即 PUT role，乐观更新+失败回滚+错误提示）；「重置密码」按钮 → 行内小表单（password input + 确认，POST reset-password）；「删除」→ `confirm()` 后 DELETE，400 时展示服务端 error code（cannot_delete_self/last_admin）
  - 创建用户表单沿用 POST /api/admin/users（username+password，错误 409 提示）
  - List.tsx 导航条加 "Admin" 链接（`me.role === "admin"` 才渲染；me 来自现有 /api/me 调用——若无现成调用则在 App 层加 useQuery me）
- [ ] `bun run build` 绿；Commit `feat(web): admin page with users tab`

### Task 4: 前端 ACL 矩阵 tab

**Files:** Modify `web/src/pages/Admin.tsx`（矩阵 tab）或 Create `web/src/components/AclMatrix.tsx`

- [ ] 实现规格：
  - `useQuery ['/api/admin/acl']` → users/repos/grants；本地 `Set<"uid|rid">` 编辑态（初始来自 grants）
  - 矩阵表格：行=用户、列=仓库（repo 名截断显示，title 全名）；checkbox 受控；行头/列头全选（半选态：indeterminate）；从未被任何 grant 覆盖的仓库列头加黄点 title="尚未分配给任何人"
  - 脏检查：编辑态 ≠ 初始 grants → 顶部粘性条「有未保存的更改 [保存] [放弃]」；保存 = PUT 全量 grants（数组 [[uid,rid],...]）→ 成功 invalidate 刷新 + toast 文案；放弃 = 重置本地态
  - 保存失败（400 unknown_ref 等）展示错误码
- [ ] 手测路径与 Task 8 验收 #2 一致；`bun run build` 绿；Commit `feat(web): ACL matrix tab with full-matrix save`

### Task 5: genredact 生成器 + patterns_full

**Files:** Create `tools/genredact/main.go`；Generate `internal/redact/patterns_full.go`（产物提交）；Modify `internal/redact/patterns.go`（合并加载两个列表）；Test `internal/redact/patterns_full_test.go`

- [ ] **生成器核心**（main.go，读 TS 源转 Go）：

```go
// 输入: ../agentlogs/packages/shared/src/secret-patterns.ts（形如 {"Name": "...", "Regex": "..."} 数组）
// 转换规则: 提取 Regex 字符串 → 尝试 regexp.Compile(转换后)；
//   TS "(?i)" 前缀 Go 原生支持；其余不兼容（lookahead/lookbehind/backref）→ 跳过并计数
// 输出: internal/redact/patterns_full.go = package redact + var fullPatternsSrc = []string{...}（原始正则字面量）
// 报告: total / compiled / skipped（跳过的打印 Name 与原因）
```

解析 TS 用正则抽取 `"Regex": "(...)"`（注意转义还原：TS 字符串 `\\` `\u001b` 等在 Go 字面量里原样保留——生成 `strconv.Quote` 处理）。**生成器对 agentlogs 目录只读。**

- [ ] **失败测试**（patterns_full_test.go）：

```go
func TestFullPatternsCompileAndCount(t *testing.T) {
	parsed := compileFullPatterns()
	if len(fullPatternsSrc) < 1500 { t.Fatalf("generated too few: %d", len(fullPatternsSrc)) }
	if len(parsed) < len(fullPatternsSrc)-100 { t.Fatalf("too many skipped: %d/%d", len(fullPatternsSrc)-len(parsed), len(fullPatternsSrc)) }
}
func TestFullPatternsCatchLongtail(t *testing.T) {
	// 抽查 3 条长尾：SendGrid SG.x.x 已有；这里换 2 条仅全量集有的（从生成报告中选 2 个编译成功样本，断言其原样正则命中对应构造的字符串）
	// 实现时先跑生成器看报告，把两个具体样本写死在此
}
func TestRedactStillUsesCuratedFirst(t *testing.T) {
	// 27 条精选仍然优先且既有断言不回归（跑包内全部测试即可，此测试断言 containsSecret 走合并列表）
}
```

- [ ] **合并加载**：patterns.go 的初始化改为 `allPatterns = append(curatedPatterns, compileFullPatterns()...)`（编译失败条目在 init 时跳过并 log——不可 panic，agentlogs 上游本就有坏模式）；`ContainsSecret/RedactString` 不变（只是列表变长）。
- [ ] 执行：`go run ./tools/genredact`（相对路径按仓库根跑）→ 检查报告 → `gofmt -w internal/redact/patterns_full.go` → 全量测试。
- [ ] Commit `feat(redact): full 1648-pattern set via generator (+skipped report)`

### Task 6: Minor 债 1+2（DenyDeviceCode 错误 + embed 测试）

**Files:** Modify `internal/auth/device.go`（DenyDeviceCode 返回 error）；Modify `internal/api/auth_handlers.go`（deny 端点传播错误）；Create `internal/api/embed_test.go`

- [ ] DenyDeviceCode：`d.Exec` 错误返回（handler 500）；测试：正常 deny 仍 200（既有测试回归）。
- [ ] embed_test.go（httptest + 临时 webdist 结构——用真实的 embed FS）：`/` 200 html、`/t/x` SPA fallback 200、`/api/missing` 404 JSON 不落 fallback、`..` 遍历被拒、assets 路径 immutable 头、index no-cache 头。
- [ ] 全绿 → Commit `fix(auth,api): deny error propagation + embed static tests`

### Task 7: Minor 债 3+4+5（输出截断 + userId 省略 + LUMEN_TOKEN）

**Files:** Modify `web/src/components/renderers/{bash,grep,json}.tsx`、`internal/api/read_handlers.go`（TranscriptRow.UserID `json:"-"`）、`internal/client/keyring.go` + `cmd/lumen/cmd_watch.go`（LUMEN_TOKEN）

- [ ] 截断：三个渲染器对字符串输出统一 `MAX_RENDER = 100_000` 字符，超出 slice + 尾部提示「输出已截断（N → 100000 字符）」；类型层 `web/src/lib/format.ts` 加 `clampOutput(s: string): {text, truncated}`（单点实现，三处复用）；`bun run build` 绿。
- [ ] userId：`TranscriptRow` 的 `UserID` 加 `json:"-"`（服务端内部用不变——详情定位文件处确认仍可用结构体字段）；api 测试断言列表 JSON 无 `userId` 键。
- [ ] LUMEN_TOKEN：`client.LoadAuth` 在 keyring ErrNoToken 后检查 `os.Getenv("LUMEN_TOKEN")`（非空即用，来源标注 env）；cmd_watch 的「未登录」提示文案补一句「或设置 LUMEN_TOKEN」；测试：`t.Setenv("LUMEN_TOKEN","x")` + MemoryStore 空 → LoadAuth 返回 x。
- [ ] 全绿（go + web build）→ Commit `fix(web,api,client): output clamping, hide owner userId, LUMEN_TOKEN injection`

### Task 8: M3 验收

**Files:** Create `docs/superpowers/notes/m3-acceptance.md`

- [ ] 自动化项（子代理执行，证据入 notes）：
  1. 起 server（临时目录）+ seed admin + 建成员；浏览器层无法自动化——API 层驱动：GET/PUT acl 矩阵 round-trip、成员列表可见性变化（grant 后立见 / 撤销后立失）、两次同 PUT 第二次幂等
  2. 用户管理 API 全操作（建/改角色/重置密码/删除含保护）
  3. 正则：生成报告数字、3 个真实样本遮蔽（sk-ant/ghp_/AKIA）、全量 `go test ./...`
  4. Minor 债各项对应测试通过
  5. web build + 手测路径代码级确认（/admin 路由存在、矩阵组件在 bundle）
- [ ] 用户实机项（清单写入 notes，标注 DEFERRED-USER）：`lumen login` 浏览器流程 + keyring、`install` 自启、真实会话采集、/admin 页面视觉
- [ ] Commit `docs: M3 acceptance results`

---

## Self-Review

1. **Spec 覆盖**：§2 端点→Task 1/2；§3 前端→Task 3/4；§4 正则→Task 5；§5 债 1-5→Task 6/7；§6 验收→Task 8。✓（§5 #5 LUMEN_TOKEN 落 Task 7）
2. **占位符**：Task 3/4 为规格式（交互与状态语义明确，与 M2 Unit H 同模式）；Task 5 生成器给了核心转换规则与输出契约；无 TBD。
3. **类型一致性**：`Grant{UserID,RepoID}`（Task 1 db）与 handler 的 `[[uid,rid]]` wire 形状（Task 4 前端 PUT）一致；`SyncACL/ListAllACL` 命名贯穿；`clampOutput` 单点定义于 format.ts。
