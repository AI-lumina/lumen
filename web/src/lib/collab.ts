// 协作页共享的展示映射与小工具（对应 internal/task/types.go 的枚举与 §6.3 的事件表）。
// 类型单源在 types.ts；这里只有前端展示用的常量与纯函数。

import type { CollabEvent, TaskPriority, TaskStatus, TodoStatus } from "../types";

// task.Statuses：流转状态的固定顺序（看板的四列）。
export const TASK_STATUSES: TaskStatus[] = ["todo", "doing", "paused", "done"];

export const STATUS_LABEL: Record<TaskStatus, string> = {
  todo: "待开始",
  doing: "进行中",
  paused: "已暂停",
  done: "已完成",
};

// 看板列头的小圆点颜色（todo=中性灰；doing=蓝；paused=橙；done=绿）。
export const STATUS_DOT: Record<TaskStatus, string> = {
  todo: "bg-zinc-500",
  doing: "bg-sky-500",
  paused: "bg-amber-500",
  done: "bg-emerald-500",
};

export const STATUS_BADGE: Record<TaskStatus, string> = {
  todo: "border-zinc-700 bg-zinc-800/60 text-zinc-300",
  doing: "border-sky-800 bg-sky-950/60 text-sky-300",
  paused: "border-amber-800 bg-amber-950/60 text-amber-300",
  done: "border-emerald-800 bg-emerald-950/60 text-emerald-300",
};

export const TODO_STATUSES: TodoStatus[] = ["pending", "doing", "blocked", "done", "cancelled"];

export const TODO_STATUS_LABEL: Record<TodoStatus, string> = {
  pending: "待安排",
  doing: "进行中",
  blocked: "受阻",
  done: "已完成",
  cancelled: "已取消",
};

export const TODO_STATUS_BADGE: Record<TodoStatus, string> = {
  pending: "border-zinc-700 bg-zinc-800/60 text-zinc-300",
  doing: "border-sky-800 bg-sky-950/60 text-sky-300",
  blocked: "border-amber-800 bg-amber-950/60 text-amber-300",
  done: "border-emerald-800 bg-emerald-950/60 text-emerald-300",
  cancelled: "border-zinc-800 bg-zinc-950 text-zinc-500",
};

// task.Priority 的展示顺序（高在前）与排序权重。
export const PRIORITIES: TaskPriority[] = ["urgent", "high", "normal", "low"];

export const PRIORITY_RANK: Record<TaskPriority, number> = {
  urgent: 4,
  high: 3,
  normal: 2,
  low: 1,
};

export const PRIORITY_LABEL: Record<TaskPriority, string> = {
  urgent: "紧急",
  high: "高",
  normal: "中",
  low: "低",
};

export const PRIORITY_BADGE: Record<TaskPriority, string> = {
  urgent: "border-red-900 bg-red-950/60 text-red-300",
  high: "border-amber-800 bg-amber-950/60 text-amber-300",
  normal: "border-sky-800 bg-sky-950/60 text-sky-300",
  low: "border-emerald-800 bg-emerald-950/60 text-emerald-300",
};

// 看板列内排序：优先级高在前，同优先级按创建时间早在前（spec §12.2）。
export function compareTasks(
  a: { priority: TaskPriority; createdAt: number },
  b: { priority: TaskPriority; createdAt: number },
): number {
  const d = PRIORITY_RANK[b.priority] - PRIORITY_RANK[a.priority];
  return d !== 0 ? d : a.createdAt - b.createdAt;
}

// 会话关联方式（task.SessionLink.How）的展示。marker 是升级前由任务标记自动挂上的历史关联。
export const HOW_LABEL: Record<string, string> = {
  marker: "标记",
  manual: "手工",
  mcp: "MCP",
};

// 项目角色徽章文案（ProjectSummary.Role：admin/member/site_admin）。
export function roleLabel(role: string): string {
  switch (role) {
    case "admin":
      return "项目管理员";
    case "site_admin":
      return "站点管理员";
    default:
      return "成员";
  }
}

// 取事件 data 里的字符串 / 字符串数组 / 数字（data 是按 kind 解释的任意 JSON）。
function evStr(data: unknown, key: string): string {
  if (data && typeof data === "object" && key in data) {
    const v = (data as Record<string, unknown>)[key];
    if (typeof v === "string") return v;
    if (typeof v === "number") return String(v);
  }
  return "";
}

function evStrList(data: unknown, key: string): string[] {
  if (data && typeof data === "object" && key in data) {
    const v = (data as Record<string, unknown>)[key];
    if (Array.isArray(v)) return v.map(String);
  }
  return [];
}

function evNullableStr(data: unknown, key: string): string | null {
  if (data && typeof data === "object" && key in data) {
    const v = (data as Record<string, unknown>)[key];
    if (v === null) return null;
    if (typeof v === "string") return v;
  }
  return "";
}

// 事件的一句可读文案（spec §6.3 的 kind 表）。resolveUser 把 user_id 翻成
// 用户名（调用方用项目成员表解析；解析不了就显示原 id）。
export function describeEvent(
  ev: CollabEvent,
  resolveUser: (id: string) => string | undefined,
): string {
  const d = ev.data;
  switch (ev.kind) {
    case "task_created":
      return `创建了任务「${evStr(d, "title") || ev.taskTitle || ""}」`;
    case "task_updated": {
      const fields = evStrList(d, "fields");
      return fields.length > 0 ? `更新了 ${fields.join("、")}` : "更新了任务";
    }
    case "task_status": {
      const from = evStr(d, "from") as TaskStatus;
      const to = evStr(d, "to") as TaskStatus;
      const fmt = (s: TaskStatus) => STATUS_LABEL[s] ?? s;
      return `状态 ${fmt(from)} → ${fmt(to)}`;
    }
    case "task_assigned": {
      const to = evNullableStr(d, "to");
      if (to === null || to === "") return "清空了处理人";
      const name = resolveUser(to);
      return `指派给 ${name ? "@" + name : to}`;
    }
    case "task_commented":
      return "发表了评论";
    case "task_attachment":
      return `上传了附件 ${evStr(d, "name") || ""}`.trim();
    case "task_session_linked":
      return `关联了会话（${HOW_LABEL[evStr(d, "how")] || evStr(d, "how")}）`;
    case "task_session_unlinked":
      return "解除了会话关联";
    case "task_deleted":
      return "删除了任务（进回收站）";
    case "task_restored":
      return "从回收站恢复了任务";
    case "project_member_added": {
      const name = resolveUser(evStr(d, "user_id"));
      return `添加了成员 ${name ? "@" + name : evStr(d, "user_id")}`;
    }
    case "project_member_removed": {
      const name = resolveUser(evStr(d, "user_id"));
      return `移除了成员 ${name ? "@" + name : evStr(d, "user_id")}`;
    }
    case "project_member_role_changed":
    // db 层实际写入的 kind 是 project_role_changed（spec §6.3 表里写的是
    // project_member_role_changed，以代码为准）；两个都接住。
    case "project_role_changed": {
      const name = resolveUser(evStr(d, "user_id"));
      const role = evStr(d, "role");
      return `把 ${name ? "@" + name : evStr(d, "user_id")} 的角色改为 ${role === "admin" ? "管理员" : "成员"}`;
    }
    case "project_repo_added":
      return `关联了仓库 ${evStr(d, "repo")}`;
    case "project_repo_removed":
      return `移除了仓库 ${evStr(d, "repo")}`;
    case "project_folder_added":
      return `关联了文件夹 ${evStr(d, "folder") || "未归类"}`;
    case "project_folder_removed":
      return `解除了文件夹 ${evStr(d, "folder") || "未归类"} 的关联`;
    case "project_updated": {
      const fields = evStrList(d, "fields");
      return fields.length > 0 ? `更新了项目 ${fields.join("、")}` : "更新了项目";
    }
    case "todo_created":
      return `创建了计划「${evStr(d, "title") || evStr(d, "todo_title") || ""}」`;
    case "todo_updated": {
      const fields = evStrList(d, "fields");
      return fields.length > 0
        ? `更新了计划「${evStr(d, "todo_title")}」的 ${fields.join("、")}`
        : `更新了计划「${evStr(d, "todo_title")}」`;
    }
    case "todo_status_changed": {
      const from = evStr(d, "from") as TodoStatus;
      const to = evStr(d, "to") as TodoStatus;
      return `计划「${evStr(d, "todo_title")}」状态 ${TODO_STATUS_LABEL[from] ?? from} → ${TODO_STATUS_LABEL[to] ?? to}`;
    }
    case "todo_assignees_changed": {
      const names = evStrList(d, "assignees")
        .map((id) => resolveUser(id) || id)
        .map((name) => `@${name}`)
        .join("、");
      return `调整了计划「${evStr(d, "todo_title")}」的负责人${names ? `：${names}` : ""}`;
    }
    case "todo_deleted":
      return `删除了计划「${evStr(d, "todo_title")}」`;
    case "asset_added":
      return `新增了资产 ${evStr(d, "name") || ""}`.trim();
    case "asset_updated":
      return `更新了资产 ${evStr(d, "name") || ""}`.trim();
    case "asset_deleted":
      return `删除了资产 ${evStr(d, "name") || ""}`.trim();
    case "expert_added":
      return `添加了专家 ${evStr(d, "name") || ""}`.trim();
    case "expert_updated":
      return `更新了专家 ${evStr(d, "name") || ""}`.trim();
    case "expert_removed":
      return `移除了专家 ${evStr(d, "name") || ""}`.trim();
    case "skill_added":
      return `添加了技能 ${evStr(d, "name") || evStr(d, "slug") || ""}`.trim();
    case "skill_updated":
      return `更新了技能 ${evStr(d, "name") || ""}`.trim();
    case "skill_removed":
      return `移除了技能 ${evStr(d, "name") || ""}`.trim();
    case "task_collaborator_added": {
      const name = resolveUser(evStr(d, "user_id"));
      return `把 ${name ? "@" + name : evStr(d, "user_id")} 加入了任务协作`;
    }
    case "task_collaborator_removed": {
      const name = resolveUser(evStr(d, "user_id"));
      return `把 ${name ? "@" + name : evStr(d, "user_id")} 移出了任务协作`;
    }
    default:
      return ev.kind;
  }
}
