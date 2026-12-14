# 文件夹关联项目与手工关联任务

**日期**：2026-12-10　　**状态**：已实现。方案经用户批准；A1–A3 三项是提问未获回答后采用的推荐项，批准时一并列入方案。
**前置**：协作子系统（`0003_collab.sql`、`internal/db/task_sessions.go`）、会话页文件夹栏（`0008_folder_index.sql`）、成员分享会话（`0009_session_shares.sql`）
**一句话**：项目成员把自己的工作目录关联到项目，该目录下本人上传的会话归属项目；会话挂到任务改为成员手工指定，任务标记自动关联下线。

## 0. 一页结论

- **新表 `project_folders`**（migration 0010）：`(project_id, user_id, folder)`，复合外键指向 `project_members`——只有成员能关联，成员被移出项目时关联自动消失。
- **归属判定只此一份**（`internal/db/project_folders.go` 的 `projectFolderSQL`）：`pf.project_id = ? AND pf.user_id = t.user_id AND pf.folder = COALESCE(t.cwd,'')`。按人，不按路径。
- **手工关联的前提**：会话是本人上传的、上传者是任务所在项目的成员、且会话归属该项目（`linkable`）。
- **归属不改变可见性**：项目会话列表仍走 `TranscriptCanSeeSQL`。
- **标记下线**：入库不再扫描 `[lumen-task:T-n]`；简报首行是 `T-n 标题`；lumen mcp 返回文本用任务号；历史 `how='marker'` 的关联原样保留。
- **接口**：`POST/DELETE /api/projects/{id}/folders`、`GET /api/transcripts?project=<id>`、`GET /api/transcripts/{id}/tasks`；`GET /api/projects/{id}` 多了 `folders`。
- **界面**：项目「会话」tab（关联文件夹 + 项目会话）、共用的「关联任务」弹窗（三处入口）、任务页「关联会话」改从项目会话里挑。

## 1. 背景

- 会话挂到任务只有两条路：简报首行的任务标记在**入库时自动挂**（`ingest.go` → `LinkTaskMarkers`），以及任务页的兜底弹层（本人最近 50 条）。
- 项目只关联**仓库**（`project_repos`，按 remote URL），没有「文件夹 ↔ 项目」的关系；会话的文件夹 key 是 `cwd`，每人机器上各不相同。

## 2. 目标与非目标

| # | 目标 | 怎么算达成 |
|---|---|---|
| G1 | 每个成员都能把文件夹关联到项目 | 普通成员（非项目管理员）可关联；非成员、站点 admin（非成员）不可 |
| G2 | 文件夹里的会话归属项目 | 项目会话列表只含归属的会话，以后新增的自动算 |
| G3 | 会话挂到任务由用户手工指定 | 三个入口都能挂 / 解除；入库不再自动挂 |
| G4 | 权限不扩大 | 项目会话列表、会话的任务列表都按原有可见性谓词过滤 |

**非目标**：批量挂任务、按规则自动挂任务、改可见性谓词与「关联即同意」语义、按路径的全局关联。

## 3. 决策

| # | 决策 | 状态 | 理由 |
|---|---|---|---|
| A1 | 关联只覆盖关联者自己的会话（按人） | 采用 | `cwd` 是每人机器上的路径；成员只能让自己的会话归属项目；与「文件夹分享只覆盖自己的会话」一致 |
| A2 | 任务标记自动关联下线，只留手工 | 采用 | 用户原话「改为用户手动指定」；标记只为自动关联而存在，留着会让人误以为还能用 |
| A3 | 手工关联仅限归属本项目的会话 | 采用 | 需求里的链条是「关联文件夹 → 会话归属项目 → 手动指定任务」；其它会话要挂，先把目录关联过去 |
| D1 | 一个文件夹可关联多个项目 | 采用 | 多对多最省事，不产生「已关联到别的项目」的冲突 |
| D2 | 「未归类」（`''`）也能关联 | 采用 | 它就是文件夹栏里的一个 key，不另开特例 |
| D3 | 只有关联者本人能解除 | 采用 | 关联是「让我的会话归属项目」，只由本人维护 |
| D4 | 解除关联 / 成员离开项目不影响已挂的任务关联 | 采用 | 任务关联是另一件事，由上传者自己解除 |
| D5 | 归属用 SQL 判定、不在 transcripts 上落 `project_id` | 采用 | 多对多 + 以后新增自动算；关联表很小 |
| D6 | `task_sessions` 的墓碑保留 | 采用 | 留下「谁何时关联、解除过」的记录；改动最小 |
| D7 | mcp 返回文本里的标记换成任务号 | 采用 | 文本里的标记只为让 agent 复述后自动关联；简报同理 |

## 4. 数据模型

```sql
CREATE TABLE project_folders (
  id         TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  folder     TEXT NOT NULL,          -- 与 COALESCE(transcripts.cwd,'') 同一个 key；'' = 未归类
  created_at INTEGER NOT NULL,
  UNIQUE (project_id, user_id, folder),
  FOREIGN KEY (project_id, user_id) REFERENCES project_members(project_id, user_id) ON DELETE CASCADE
);
```

## 5. 规则

- **谁能关联**：项目成员（不限管理员）；项目已归档则只读（`read_only`）。站点 admin 看得到项目但不是成员 → `403 not_a_member`；看不到项目 → `404`。
- **谁能挂任务**：`linkable` = 任务未删除、项目未归档、上传者是项目成员、会话是本人的、会话归属该项目。不满足一律 `404`。
- **谁能解除**：目录关联——本人；任务关联——沿用原规则（上传者或任务管理员）。
- **可见性**：`GET /api/transcripts?project=` 要求调用者看得到项目（否则 404），行上的 `tasks` 是本项目里的任务；`GET /api/transcripts/{id}/tasks` 对非上传者要求看得到会话，任务列表按 `ProjectCanSeeSQL` 过滤，候选项目只给上传者。
- **动态**：`project_folder_added` / `project_folder_removed`（data：`user_id`、`folder`）。

## 6. 接口

| 接口 | 作用 |
|---|---|
| `GET /api/projects/{id}` | 响应新增 `folders`（归属人、目录、该人在该目录下的会话总数） |
| `POST /api/projects/{id}/folders` `{folder}` | 幂等；返回更新后的项目 |
| `DELETE /api/projects/{id}/folders/{folderId}` | 解除自己的关联 |
| `GET /api/transcripts?project=<id>`（可叠加 `mine=1`、`folder`、`cursor`） | 归属项目的会话，行上带 `tasks` |
| `GET /api/transcripts/{id}/tasks` | `{owned, tasks, projects}` |
| `POST/DELETE /api/tasks/{id}/sessions/...` | 路由不变，服务端按 A3 收紧 |

## 7. 界面

- **项目「会话」tab**（`web/src/components/ProjectSessions.tsx`）：关联文件夹列表（自己的可解除）+「＋ 关联文件夹」（从 `/api/transcripts/folders` 里 `mine > 0` 且本人未关联的目录里挑）；项目会话列表（按文件夹 / 只看我的 / 搜索，无限滚动，15 秒轮询）；自己的会话行有「关联任务」，行上带已挂的任务徽标。
- **「关联任务」弹窗**（`web/src/components/LinkTaskDialog.tsx`）：已关联（✕ 解除）+ 候选「项目 → 任务」勾选即时生效。入口：项目「会话」tab、会话列表里本人会话的行、会话详情页。数据键 `["transcript-tasks", id]` 与详情页共用。
- **任务页「关联会话」**：候选改为 `GET /api/transcripts?project=<id>&mine=1`；为空时给出「去项目的「会话」页关联文件夹」的链接。

## 8. 验证

- `go test ./...`、`go vet ./...`：`internal/db`（目录关联、按人归属、成员移出级联、会话侧任务状态、先归属才能挂）、`internal/api`（目录关联端点、归属过滤、会话任务端点、入库不再自动关联）、`internal/task`（简报）、`internal/mcpserver`（返回文本）。
- `bun run build`、`bun test`。
- `scripts/full-pipeline-smoke.sh`（J 段：关联文件夹 → 带标记的会话不再自动挂 → 手工挂上）、`scripts/collab-c1-smoke.sh`、`scripts/mcp-smoke.sh`、`scripts/ui-gui-full-smoke.sh`（新增 9b 步：关联文件夹 → 关联任务 → 任务页出现关联会话）。
