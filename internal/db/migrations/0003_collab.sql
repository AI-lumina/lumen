-- 协作子系统（设计文档 2026-12-03-lumen-collaboration-design.md §6）。
-- 八张业务表加一张取号表。时间戳为毫秒；枚举用 CHECK；JSON 放 TEXT 列。

-- 任务号取号：单行原子自增，保证任务号不复用（任务只软删除）。
CREATE TABLE counters (
  name  TEXT PRIMARY KEY,
  value INTEGER NOT NULL
);

CREATE TABLE projects (
  id           TEXT PRIMARY KEY,
  name         TEXT NOT NULL,
  description  TEXT NOT NULL DEFAULT '',
  goal         TEXT NOT NULL DEFAULT '',     -- 项目目标与共享上下文（Markdown）
  link_consent INTEGER NOT NULL DEFAULT 0,   -- D12：「关联即视为成员同意」，默认关
  created_by   TEXT REFERENCES users(id) ON DELETE SET NULL,
  created_at   INTEGER NOT NULL,
  updated_at   INTEGER NOT NULL,
  archived_at  INTEGER
);

CREATE TABLE project_members (
  project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  role       TEXT NOT NULL DEFAULT 'member' CHECK (role IN ('admin','member')),
  created_at INTEGER NOT NULL,
  PRIMARY KEY (project_id, user_id)
);
CREATE INDEX idx_project_members_user ON project_members(user_id);

CREATE TABLE project_repos (
  project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  repo_id    TEXT NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
  PRIMARY KEY (project_id, repo_id)
);

CREATE TABLE tasks (
  id           TEXT PRIMARY KEY,             -- 'T-<n>'，全局单调
  project_id   TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  title        TEXT NOT NULL,
  body         TEXT NOT NULL DEFAULT '',     -- 背景、输入资料、依赖（Markdown）
  acceptance   TEXT NOT NULL DEFAULT '',     -- 验收标准（Markdown）
  deliverables TEXT NOT NULL DEFAULT '[]',   -- JSON：[{"path","note"}]
  status       TEXT NOT NULL DEFAULT 'todo'
               CHECK (status IN ('todo','doing','paused','done')),
  priority     TEXT NOT NULL DEFAULT 'normal'
               CHECK (priority IN ('low','normal','high','urgent')),
  labels       TEXT NOT NULL DEFAULT '[]',   -- JSON：string[]
  assignee_id  TEXT REFERENCES users(id) ON DELETE SET NULL,
  repo_id      TEXT REFERENCES repos(id) ON DELETE SET NULL,
  branch       TEXT NOT NULL DEFAULT '',
  start_at     INTEGER,
  due_at       INTEGER,
  created_by   TEXT REFERENCES users(id) ON DELETE SET NULL,
  created_at   INTEGER NOT NULL,
  updated_at   INTEGER NOT NULL,
  done_at      INTEGER,
  deleted_at   INTEGER                       -- 软删除；回收站
);
CREATE INDEX idx_tasks_project ON tasks(project_id, status, priority, created_at);
CREATE INDEX idx_tasks_assignee ON tasks(assignee_id, status);

-- 任务 ↔ 会话。解除关联不删行，写 removed_at（墓碑）：标记不会把解除掉的关联再加回来。
CREATE TABLE task_sessions (
  task_id       TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  transcript_id TEXT NOT NULL REFERENCES transcripts(id) ON DELETE CASCADE,
  how           TEXT NOT NULL CHECK (how IN ('marker','manual','mcp')),
  linked_by     TEXT REFERENCES users(id) ON DELETE SET NULL,
  created_at    INTEGER NOT NULL,
  removed_at    INTEGER,
  PRIMARY KEY (task_id, transcript_id)
);
CREATE INDEX idx_task_sessions_transcript ON task_sessions(transcript_id);

CREATE TABLE task_comments (
  id         TEXT PRIMARY KEY,
  task_id    TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  author_id  TEXT REFERENCES users(id) ON DELETE SET NULL,
  body       TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  edited_at  INTEGER
);
CREATE INDEX idx_task_comments_task ON task_comments(task_id, created_at);

CREATE TABLE task_attachments (
  id          TEXT PRIMARY KEY,
  task_id     TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  sha256      TEXT NOT NULL REFERENCES blobs(sha256) ON DELETE CASCADE,
  name        TEXT NOT NULL,                 -- 原文件名，仅展示
  media_type  TEXT NOT NULL,                 -- 写入前经 api 包的 normalizeBlobMediaType 白名单收口
  size        INTEGER NOT NULL,
  uploader_id TEXT REFERENCES users(id) ON DELETE SET NULL,
  created_at  INTEGER NOT NULL
);
CREATE INDEX idx_task_attachments_task ON task_attachments(task_id, created_at);

-- 动态只读这一张表。task_id 可空：项目级事件（成员、仓库、设置）。
CREATE TABLE project_events (
  id         TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  task_id    TEXT REFERENCES tasks(id) ON DELETE CASCADE,
  actor_id   TEXT REFERENCES users(id) ON DELETE SET NULL,
  kind       TEXT NOT NULL,
  data       TEXT NOT NULL DEFAULT '{}',     -- JSON，按 kind 不同
  created_at INTEGER NOT NULL
);
CREATE INDEX idx_project_events_project ON project_events(project_id, created_at DESC);
CREATE INDEX idx_project_events_task ON project_events(task_id, created_at);
