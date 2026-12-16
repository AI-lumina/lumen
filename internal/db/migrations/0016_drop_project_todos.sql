-- 移除项目工作台里的「计划（project_todos）」，项目内统一只保留「任务（tasks）」。
-- 先清依赖表和关联动态事件，再删主表。

DELETE FROM project_events
 WHERE kind IN (
   'todo_created',
   'todo_updated',
   'todo_status_changed',
   'todo_assignees_changed',
   'todo_deleted'
 );

DROP TABLE IF EXISTS project_todo_assignees;
DROP TABLE IF EXISTS project_todos;
