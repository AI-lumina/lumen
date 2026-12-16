-- 团队专家库（客户端创建、提交发布、管理员审核后全员可用）：
-- status 状态机：draft（草稿）→ pending（待审核）→ published（已发布） / rejected（已驳回）。

CREATE TABLE experts (
  id           TEXT PRIMARY KEY,
  slug         TEXT NOT NULL,
  name         TEXT NOT NULL,
  subtitle     TEXT NOT NULL DEFAULT '',
  category     TEXT NOT NULL DEFAULT 'general',
  tags         TEXT NOT NULL DEFAULT '[]',
  description  TEXT NOT NULL DEFAULT '',
  vibe         TEXT NOT NULL DEFAULT '',
  emoji        TEXT NOT NULL DEFAULT '',
  color        TEXT NOT NULL DEFAULT '',
  icon         TEXT NOT NULL DEFAULT '',
  skills       TEXT NOT NULL DEFAULT '[]',
  prompt       TEXT NOT NULL DEFAULT '',
  status       TEXT NOT NULL DEFAULT 'draft'
               CHECK (status IN ('draft','pending','published','rejected')),
  review_note  TEXT NOT NULL DEFAULT '',
  reviewed_by  TEXT REFERENCES users(id) ON DELETE SET NULL,
  reviewed_at  INTEGER,
  usage_count  INTEGER NOT NULL DEFAULT 0,
  author_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  created_at   INTEGER NOT NULL,
  updated_at   INTEGER NOT NULL
);

CREATE INDEX idx_experts_status_cat ON experts(status, category, updated_at DESC);
CREATE INDEX idx_experts_author ON experts(author_id, updated_at DESC);
CREATE INDEX idx_experts_slug ON experts(slug);
