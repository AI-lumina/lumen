-- 项目 ↔ 目录：项目成员把自己机器上的工作目录关联到项目，该成员在这个目录（cwd）下上传的
-- 会话就归属项目（项目「会话」页据此列出，手工挂任务也只认这些会话）。
-- 按人关联而不是按路径：cwd 是每个人机器上的路径，而且成员只能让自己的会话归属项目。
-- 同一个目录可以关联多个项目；folder 与会话页文件夹栏的 key 是同一个表达式，'' = 未归类。
CREATE TABLE IF NOT EXISTS project_folders (
  id         TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  folder     TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  UNIQUE (project_id, user_id, folder),
  -- 只有项目成员能关联；成员被移出项目，关联随之消失（库已开 foreign_keys）。
  FOREIGN KEY (project_id, user_id) REFERENCES project_members(project_id, user_id) ON DELETE CASCADE
);
