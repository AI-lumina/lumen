# Lumen M3（Admin 后台与安全加固）设计文档

**日期**：2026-11-20
**状态**：待用户审阅
**前置**：M1（aa0a761 前）、M2（采集闭环）已合并 main
**Spec 总纲**：`2026-11-19-lumen-design.md` §11 M3 行（经修订）

---

## 1. 范围修订（相较总纲）

| 总纲原定 | M3 实际 | 理由 |
|---|---|---|
| GitHub OAuth | **砍掉** | 团队规模小，密码模式（M2 已验证）+ admin 建号足够；省 OAuth App 配置/回调/账号合并复杂度；架构已预留（users.github_id 列存在），将来需要可补 |
| admin 后台（用户/ACL） | **保留，M3 核心** | 本里程碑主体 |
| keyring | 已在 M2 提前交付 | — |
| 密钥正则扩量 | 全量 1648 条 | M2 终审指出的 spec 承诺兑现 |
| （新增）M2 Minor 债清理 | 并入 | 终审遗留清单 |
| （新增）实机验证项 | 并入验收 | M2 验收 DEFERRED 项 |

## 2. 服务端增量

```
GET    /api/admin/acl                    全量矩阵：{users:[{id,username,role}],
                                          repos:[{id,repo,lastActivity}], grants:[[uid,rid],...]}
PUT    /api/admin/acl                    body 同 GET → 事务内 diff 同步 repo_acl（幂等）
POST   /api/admin/users/{id}/reset-password   {password}（≥8 位）→ 新 argon2id
DELETE /api/admin/users/{id}             拒绝：删自己、删最后一个 admin；级联清 sessions/repo_acl
```

- 全量矩阵 PUT 语义（方案 A）：小团队矩阵 <10KB，UI 无需细粒度操作追踪，幂等简单
- ACL 生效实时：`ValidateSession` 每请求重读角色 + ACL 查询实时（M2 已验证的行为）
- 测试：矩阵 round-trip、diff 增/删/不变、reset-password 旧密码失效、删用户级联 + 最后 admin 保护、member 403

## 3. 前端 Admin 页（/admin）

- admin 角色导航入口；两个 tab
- **用户 tab**：表格（用户名/角色/创建时间）+ 行操作（角色下拉即改 / 重置密码弹层 / 删除带确认）
- **ACL 矩阵 tab**：用户×仓库勾选表格；列头全选 / 行头全选；未分配仓库黄点提示；未保存更改提示条 + 保存（全量 PUT → invalidate 刷新）
- 纯 Tailwind 暗色，沿用 M2 风格，无新依赖

## 4. 正则全量扩量

- 一次性生成器 `tools/genredact/main.go`：读 `../agentlogs/packages/shared/src/secret-patterns.ts`，TS 正则→RE2 转换（`(?i)` 内联前缀转 Go 语法、lookaround 等不兼容模式跳过并计数输出报告），生成 `internal/redact/patterns_full.go`
- 现有 27 条精选保留为优先集；全量集追加（去重）
- 测试：生成条数 >1500、MustCompile 全部成功（生成器保证）、sk-ant 等既有断言不回归、抽查 3 条长尾正则命中
- 生成器产物提交入库（agentlogs 目录不参与构建）

## 5. M2 Minor 债清理

| # | 项 | 位置 |
|---|---|---|
| 1 | DenyDeviceCode 返回 Exec 错误 | internal/auth/device.go |
| 2 | embed.go 补测试（SPA fallback/缓存头/遍历守卫） | internal/api |
| 3 | 大输出字符截断（bash/grep/json 渲染器 ~100KB 上限 + 展开提示） | web/src/components/renderers |
| 4 | TranscriptRow wire 省略 owner userId | internal/api/read_handlers.go（json:"-"） |
| 5 | `LUMEN_TOKEN` 环境变量注入口（watch/login 调试用，优先级低于 keyring） | cmd/lumen + internal/client |

## 6. 验收标准

| # | 场景 | 预期 |
|---|---|---|
| 1 | admin 打开 /admin → 用户 tab | 列表/建号/改角色/重置密码/删除全可用 |
| 2 | ACL 矩阵勾选保存 | member 列表立即可见授权仓库；取消后立即不可见 |
| 3 | 全量矩阵并发安全 | 两次连续 PUT 幂等（第二次零 diff） |
| 4 | 正则扩量 | 生成 >1500 条编译全过；真实密钥样本（sk-/ghp_/AKIA/JWT）全部遮蔽；既有测试零回归 |
| 5 | Minor 债 | 各项对应测试/验证通过 |
| 6 | 实机（用户执行） | `lumen login` 浏览器流程 + keyring 落盘 + `install` 自启 + 真实会话采集（M2 遗留） |

## 7. 任务分组（供实施计划）

① ACL/用户管理服务端端点（TDD）→ ② 前端 /admin 两 tab → ③ genredact 生成器 + patterns_full + 回归 → ④ Minor 债五项 → ⑤ 验收（自动化 + 用户实机清单）。
