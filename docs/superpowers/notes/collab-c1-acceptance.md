# 协作 C1「后端」验收记录

**日期**：2026-12-03　**基线**：分支 `collab-c1`（自 `main`@`749573d` 切出；执行期间未提交，见 §5）
**范围**：`docs/superpowers/plans/2026-12-03-lumen-collab-c1-backend.md` 的 Task 1–18。网页与 `lumen mcp` 不在本记录内。

## 1. 自动化结果

| 项 | 结果 |
|---|---|
| `go vet ./...` | 通过（无输出） |
| `gofmt -l .` | 空（干净） |
| `go test ./... -count=1` | 17 个含测试的包全部 `ok`（原有 16 个 + 新增 `internal/task`；无 FAIL / panic） |
| `bash scripts/collab-c1-smoke.sh . "$TEMP/lumen-c1-smoke"` | 末行 `ok`：建项目 → 挂仓库（归一化小写）→ 建任务取号 T-1 → 取简报 → 改状态 → 附件（干净收下、带密钥拒绝 `attachment_rejected`）→ 带标记会话经 ingest 自动关联（`"how":"marker"`）→ 动态含 `task_session_linked`；服务端进程无残留 |

**保真度**：Task 1–17 每个任务完成后，工作树都与「`git archive 749573d` + 计划应用到任务 N」做过逐字节比对（控制器侧脚本），全部一致；计划本身在此之前已在仓库外整份预演过（见计划附录 B「预演记录」）。

**独立双审**：Task 1–4 由实现子 agent + 规格审查 + 质量审查三个独立子 agent 完成（审查采纳的意见记入计划附录 B 第 1–6 条）。Task 5–17 因当日子的子 agent 用量上限，由控制器按计划逐字落地（同一条比对与门禁流水线），独立的子 agent 双审待额度恢复后补做；补做完成前，本记录的 §2 结果以自动化证据为准。

## 2. 对照 spec 的验收标准

spec §18 里由后端覆盖的条目；A16–A18 是真机项，留给 `lumen mcp` 里程碑。

| # | 场景 | 证据 | 结果 |
|---|---|---|---|
| A1 | 老库升级 | `TestCollabMigrationCreatesTables`（含 CHECK / 外键探针）、`TestMigrateIdempotent`、分享七表的迁移测试（版本号断言已随 0003 更新） | PASS |
| A2 | 项目与成员 | `TestProjectEndpoints`、`TestMemberAndRepoEndpoints` | PASS |
| A6 | 标记关联 | `TestIngestLinksTaskMarkers`、`TestLinkTaskMarkers`、`TestTaskMarkers*`（三家解析器真实夹具） | PASS |
| A7 | 采集不受影响 | `TestIngestSurvivesLinkFailure`；现有 ingest / ACL / 分享测试不改断言全绿 | PASS |
| A8 | D12 默认 | `TestConsentBranch`（含「软删除/归档不收回可见性」两条取舍钉子）、`TestSessionLinkEndpoints` | PASS |
| A9 | 手工关联 | `TestSessionLinksManual`、`TestSessionLinkEndpoints` | PASS |
| A10 | 附件 | `TestAttachmentEndpoints`、`TestAttachments`、`TestCheckAttachment`（闸门不回显内容、首个命中） | PASS |

## 3. 显式裁决（执行中做出的、spec 没写明的取舍）

执行中的两处取舍（会话谓词第四分支不看 `tasks.deleted_at` 与 `projects.archived_at`）已补进 spec §7.2 并由测试钉住，不再重复。其余：无。

## 4. DEFERRED

| 项 | 归属 |
|---|---|
| A3、A4、A5 的界面部分、A14 | 网页计划 |
| A11–A13 | `lumen mcp` 计划 |
| A15 的体积断言 | `lumen mcp` 计划（后端不引入新依赖，二进制体积变化可忽略） |
| A16–A18 | 真机，`lumen mcp` 里程碑 |
| Task 5–17 的独立子 agent 双审 | 控制器，见 §1（额度恢复后补做） |

## 5. 提交说明

按仓库约定「仅在用户要求时提交」，整个执行期间未做任何 commit；分支 `collab-c1` 上的全部改动（9 个既有文件修改 + 41 个新文件 + 4 份文档，`internal/api/webdist/` 占位页未动）保持工作树状态，等待用户决定提交与合并方式。
