-- 专家包（Expert Bundle）扩展：支持 .tar.gz 完整包存储、真实头像 blob、专家团成员、
-- 快捷开场白与专属技能/规则/参考资料清单（专属技能严格与专家绑定，不与本机全局技能混淆）。

ALTER TABLE experts ADD COLUMN expert_type TEXT NOT NULL DEFAULT 'agent';
ALTER TABLE experts ADD COLUMN avatar_sha256 TEXT NOT NULL DEFAULT '';
ALTER TABLE experts ADD COLUMN avatar_media_type TEXT NOT NULL DEFAULT '';
ALTER TABLE experts ADD COLUMN quick_prompts TEXT NOT NULL DEFAULT '[]';
ALTER TABLE experts ADD COLUMN team_members TEXT NOT NULL DEFAULT '[]';
ALTER TABLE experts ADD COLUMN bundle_sha256 TEXT NOT NULL DEFAULT '';
ALTER TABLE experts ADD COLUMN bundle_size INTEGER NOT NULL DEFAULT 0;
ALTER TABLE experts ADD COLUMN bundle_manifest TEXT NOT NULL DEFAULT '{}';
