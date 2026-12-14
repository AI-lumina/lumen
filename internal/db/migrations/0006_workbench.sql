-- WorkBuddy 风格的团队工作台增量：计划待办、统一资产、专家、技能和任务参与人。
-- 任务仍是 AI 执行的权威对象；Todo 是独立的管理对象，可通过 source_task_id 反向追溯到任务。

CREATE TABLE project_todos (
  id            TEXT PRIMARY KEY,
  project_id    TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  title         TEXT NOT NULL,
  description   TEXT NOT NULL DEFAULT '',
  status        TEXT NOT NULL DEFAULT 'pending'
                CHECK (status IN ('pending','doing','blocked','done','cancelled')),
  priority      TEXT NOT NULL DEFAULT 'normal'
                CHECK (priority IN ('low','normal','high','urgent')),
  due_at        INTEGER,
  source_task_id TEXT REFERENCES tasks(id) ON DELETE SET NULL,
  created_by    TEXT REFERENCES users(id) ON DELETE SET NULL,
  created_at    INTEGER NOT NULL,
  updated_at    INTEGER NOT NULL,
  done_at       INTEGER
);
CREATE INDEX idx_project_todos_project
  ON project_todos(project_id, status, priority, created_at);
CREATE INDEX idx_project_todos_source_task
  ON project_todos(source_task_id);

CREATE TABLE project_todo_assignees (
  todo_id    TEXT NOT NULL REFERENCES project_todos(id) ON DELETE CASCADE,
  user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  created_at INTEGER NOT NULL,
  PRIMARY KEY (todo_id, user_id)
);
CREATE INDEX idx_project_todo_assignees_user
  ON project_todo_assignees(user_id);

-- 资产索引：attachment_id 非空表示任务附件；path/url 非空表示外部文件或链接。
-- 迁移时回填已有任务附件，后续新附件在同一次写事务里自动登记。
CREATE TABLE project_assets (
  id            TEXT PRIMARY KEY,
  project_id    TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  task_id       TEXT REFERENCES tasks(id) ON DELETE SET NULL,
  attachment_id TEXT UNIQUE REFERENCES task_attachments(id) ON DELETE CASCADE,
  kind          TEXT NOT NULL CHECK (kind IN ('file','link','artifact')),
  name          TEXT NOT NULL,
  description   TEXT NOT NULL DEFAULT '',
  path          TEXT NOT NULL DEFAULT '',
  url           TEXT NOT NULL DEFAULT '',
  media_type    TEXT NOT NULL DEFAULT '',
  size          INTEGER NOT NULL DEFAULT 0,
  sha256        TEXT NOT NULL DEFAULT '',
  created_by    TEXT REFERENCES users(id) ON DELETE SET NULL,
  created_at    INTEGER NOT NULL,
  updated_at    INTEGER NOT NULL
);
CREATE INDEX idx_project_assets_project
  ON project_assets(project_id, created_at DESC);
CREATE INDEX idx_project_assets_task
  ON project_assets(task_id, created_at DESC);

INSERT INTO project_assets
  (id, project_id, task_id, attachment_id, kind, name, description, path, url,
   media_type, size, sha256, created_by, created_at, updated_at)
SELECT 'asset-' || a.id, k.project_id, k.id, a.id, 'file', a.name, '', '', '',
       a.media_type, a.size, a.sha256, a.uploader_id, a.created_at, a.created_at
FROM task_attachments a
JOIN tasks k ON k.id = a.task_id;

CREATE TABLE project_experts (
  id            TEXT PRIMARY KEY,
  project_id    TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  name          TEXT NOT NULL,
  description   TEXT NOT NULL DEFAULT '',
  prompt        TEXT NOT NULL DEFAULT '',
  provider      TEXT NOT NULL DEFAULT 'lumen',
  source        TEXT NOT NULL DEFAULT 'custom'
                CHECK (source IN ('builtin','marketplace','custom')),
  version       TEXT NOT NULL DEFAULT '',
  runtime_alias TEXT NOT NULL DEFAULT '',
  icon          TEXT NOT NULL DEFAULT '',
  enabled       INTEGER NOT NULL DEFAULT 1,
  created_by    TEXT REFERENCES users(id) ON DELETE SET NULL,
  created_at    INTEGER NOT NULL,
  updated_at    INTEGER NOT NULL
);
CREATE INDEX idx_project_experts_project
  ON project_experts(project_id, enabled, name);

CREATE TABLE project_skills (
  id          TEXT PRIMARY KEY,
  project_id  TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  name        TEXT NOT NULL,
  slug        TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  provider    TEXT NOT NULL DEFAULT 'lumen',
  source      TEXT NOT NULL DEFAULT 'project'
              CHECK (source IN ('builtin','marketplace','project','custom')),
  version     TEXT NOT NULL DEFAULT '',
  icon        TEXT NOT NULL DEFAULT '',
  enabled     INTEGER NOT NULL DEFAULT 1,
  created_by  TEXT REFERENCES users(id) ON DELETE SET NULL,
  created_at  INTEGER NOT NULL,
  updated_at  INTEGER NOT NULL,
  UNIQUE (project_id, slug)
);
CREATE INDEX idx_project_skills_project
  ON project_skills(project_id, enabled, name);

-- 项目级任务参与人。它不改变任务可见性，只表达“谁共同推进/关注这个任务”。
CREATE TABLE task_collaborators (
  task_id    TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  role       TEXT NOT NULL DEFAULT 'participant'
             CHECK (role IN ('participant','watcher')),
  added_by   TEXT REFERENCES users(id) ON DELETE SET NULL,
  created_at INTEGER NOT NULL,
  PRIMARY KEY (task_id, user_id)
);
CREATE INDEX idx_task_collaborators_user
  ON task_collaborators(user_id, created_at DESC);
