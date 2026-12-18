-- 多级树形部门、部门负责人与成员/未绑定设备部门归属（设计文档 docs/superpowers/specs/2026-12-18-org-departments-and-session-scope-design.md §3）。

-- 1. 多级树形部门表（邻接表 + 同级唯一名称约束）
CREATE TABLE departments (
  id          TEXT PRIMARY KEY,
  parent_id   TEXT REFERENCES departments(id) ON DELETE RESTRICT,
  name        TEXT NOT NULL,
  sort_order  INTEGER NOT NULL DEFAULT 0,
  created_at  INTEGER NOT NULL,
  updated_at  INTEGER NOT NULL
);
CREATE INDEX idx_departments_parent ON departments(parent_id, sort_order, name);
CREATE UNIQUE INDEX idx_departments_root_name
  ON departments(name) WHERE parent_id IS NULL;
CREATE UNIQUE INDEX idx_departments_child_name
  ON departments(parent_id, name) WHERE parent_id IS NOT NULL;

-- 2. 部门负责人（多对多：支持一部门多负责人、一人管多部门）
CREATE TABLE department_managers (
  department_id TEXT NOT NULL REFERENCES departments(id) ON DELETE CASCADE,
  user_id       TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  created_at    INTEGER NOT NULL,
  PRIMARY KEY (department_id, user_id)
);
CREATE INDEX idx_dept_managers_user ON department_managers(user_id);

-- 3. 成员主部门（纵向汇报归属；横向协作继续走 projects）
ALTER TABLE users ADD COLUMN department_id TEXT REFERENCES departments(id) ON DELETE SET NULL;
CREATE INDEX idx_users_department ON users(department_id);

-- 4. 未绑定设备预归属部门（绑定到用户后，按所属用户的部门归类）
ALTER TABLE devices ADD COLUMN department_id TEXT REFERENCES departments(id) ON DELETE SET NULL;
CREATE INDEX idx_devices_department ON devices(department_id);
