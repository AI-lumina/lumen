-- 普通成员分享自己的会话：单个会话或整个文件夹（按 cwd，含以后新增），
-- 授权对象为指定成员或全体成员（grantee_id IS NULL = 全体）。
-- 只能分享本人上传的会话（owner_id = transcripts.user_id），可见性谓词在 acl.go。
CREATE TABLE IF NOT EXISTS session_shares (
  id            TEXT PRIMARY KEY,
  owner_id      TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  scope         TEXT NOT NULL CHECK (scope IN ('session','folder')),
  transcript_id TEXT REFERENCES transcripts(id) ON DELETE CASCADE,
  folder        TEXT,
  grantee_id    TEXT REFERENCES users(id) ON DELETE CASCADE,
  created_at    INTEGER NOT NULL,
  CHECK ((scope = 'session' AND transcript_id IS NOT NULL AND folder IS NULL)
      OR (scope = 'folder'  AND transcript_id IS NULL     AND folder IS NOT NULL)),
  CHECK (grantee_id IS NULL OR grantee_id <> owner_id)
);

-- 同一目标对同一人只留一行；重复分享幂等。表达式索引把 NULL grantee（全体）
-- 归一成空串参与去重。
CREATE UNIQUE INDEX IF NOT EXISTS idx_session_shares_unique
  ON session_shares(owner_id, scope, COALESCE(transcript_id, ''), COALESCE(folder, ''), COALESCE(grantee_id, ''));

-- 可见性谓词按 (owner, grantee, scope) 找候选行。
CREATE INDEX IF NOT EXISTS idx_session_shares_lookup
  ON session_shares(owner_id, grantee_id, scope);

-- 会话删除时级联清理（外键还需要 transcript_id 上的索引）。
CREATE INDEX IF NOT EXISTS idx_session_shares_transcript
  ON session_shares(transcript_id);
