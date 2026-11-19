CREATE TABLE users (
  id            TEXT PRIMARY KEY,
  github_id     TEXT UNIQUE,
  username      TEXT NOT NULL,
  email         TEXT,
  display_name  TEXT NOT NULL DEFAULT '',
  password_hash TEXT,
  role          TEXT NOT NULL DEFAULT 'member' CHECK (role IN ('admin','member')),
  created_at    INTEGER NOT NULL
);
CREATE UNIQUE INDEX idx_users_username ON users(username) WHERE username != '';

CREATE TABLE sessions (
  token_hash TEXT PRIMARY KEY,
  user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  expires_at INTEGER NOT NULL,
  created_at INTEGER NOT NULL
);
CREATE INDEX idx_sessions_user ON sessions(user_id);

CREATE TABLE repos (
  id            TEXT PRIMARY KEY,
  repo          TEXT NOT NULL UNIQUE,
  last_activity INTEGER,
  created_at    INTEGER NOT NULL
);

CREATE TABLE repo_acl (
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  repo_id TEXT NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
  PRIMARY KEY (user_id, repo_id)
);

CREATE TABLE transcripts (
  id             TEXT PRIMARY KEY,
  repo_id        TEXT REFERENCES repos(id) ON DELETE SET NULL,
  user_id        TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  transcript_id  TEXT NOT NULL,
  source         TEXT NOT NULL,
  sha256         TEXT NOT NULL,
  model          TEXT,
  cwd            TEXT,
  blended_tokens INTEGER NOT NULL DEFAULT 0,
  cost_usd       REAL NOT NULL DEFAULT 0,
  message_count  INTEGER NOT NULL DEFAULT 0,
  tool_count     INTEGER NOT NULL DEFAULT 0,
  user_msg_count INTEGER NOT NULL DEFAULT 0,
  files_changed  INTEGER NOT NULL DEFAULT 0,
  lines_added    INTEGER NOT NULL DEFAULT 0,
  lines_removed  INTEGER NOT NULL DEFAULT 0,
  input_tokens      INTEGER NOT NULL DEFAULT 0,
  cached_input_tokens INTEGER NOT NULL DEFAULT 0,
  output_tokens     INTEGER NOT NULL DEFAULT 0,
  reasoning_tokens  INTEGER NOT NULL DEFAULT 0,
  total_tokens      INTEGER NOT NULL DEFAULT 0,
  created_at     INTEGER NOT NULL,
  updated_at     INTEGER NOT NULL,
  UNIQUE (user_id, transcript_id)
);
CREATE INDEX idx_transcripts_repo ON transcripts(repo_id, created_at DESC);
CREATE INDEX idx_transcripts_user ON transcripts(user_id, created_at DESC);

CREATE TABLE commits (
  id            TEXT PRIMARY KEY,
  transcript_id TEXT NOT NULL REFERENCES transcripts(id) ON DELETE CASCADE,
  repo_path     TEXT NOT NULL,
  sha           TEXT,
  title         TEXT,
  branch        TEXT,
  committed_at  INTEGER,
  created_at    INTEGER NOT NULL
);
CREATE INDEX idx_commits_transcript ON commits(transcript_id);

CREATE TABLE blobs (
  sha256     TEXT PRIMARY KEY,
  media_type TEXT NOT NULL,
  size       INTEGER NOT NULL,
  created_at INTEGER NOT NULL
);

CREATE TABLE transcript_blobs (
  transcript_id TEXT NOT NULL REFERENCES transcripts(id) ON DELETE CASCADE,
  sha256        TEXT NOT NULL REFERENCES blobs(sha256) ON DELETE CASCADE,
  PRIMARY KEY (transcript_id, sha256)
);

CREATE TABLE device_codes (
  device_code   TEXT PRIMARY KEY,
  user_code     TEXT NOT NULL UNIQUE,
  status        TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','authorized','denied')),
  user_id       TEXT REFERENCES users(id) ON DELETE SET NULL,
  expires_at    INTEGER NOT NULL,
  last_poll_at  INTEGER NOT NULL DEFAULT 0,
  created_at    INTEGER NOT NULL
);
