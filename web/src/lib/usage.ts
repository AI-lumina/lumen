// 统计页的纯函数：网址参数、成员表排序、数字格式。不依赖 React，可以直接测（test/usage.test.ts）。

import type { UsageMember } from "../types";

export type UsageDays = 7 | 30 | 90;
export const USAGE_DAYS: UsageDays[] = [7, 30, 90];

export interface UsageParams {
  scope: "me" | "team" | "department" | "project";
  project?: string;
  department?: string;
  days: UsageDays;
  user?: string; // 按人筛选（管理范围）：只看这个成员。「我的」恒为本人，不设
}

// parseUsageParams 从网址里读范围、天数与按人筛选。缺省（没写或不合法）：站点管理员进「全站」，
// 其他人进「我的」，天数 30——不报错，网址是可以手改的。选了别人的项目/部门要等接口回 403/404 才知道，
// 页面据此给出「回到我的」。
export function parseUsageParams(search: string, isAdmin: boolean): UsageParams {
  const q = new URLSearchParams(search);
  const scope = q.get("scope");
  const project = q.get("project") ?? undefined;
  const department = q.get("department") ?? undefined;
  const days = Number(q.get("days"));
  const byDefault = isAdmin ? "team" : "me";
  const resolvedScope: UsageParams["scope"] =
    scope === "me"
      ? "me"
      : scope === "team"
        ? isAdmin
          ? "team"
          : "me"
        : scope === "department" && department
          ? "department"
          : scope === "project" && project
            ? "project"
            : byDefault;
  const out: UsageParams = {
    scope: resolvedScope,
    project: resolvedScope === "project" ? project : undefined,
    department: resolvedScope === "department" ? department : undefined,
    days: days === 7 || days === 30 || days === 90 ? days : 30,
  };
  // 按人筛选只对管理范围有意义：「我的」恒为本人，网址里写了也不认。
  if (out.scope !== "me") out.user = q.get("user") ?? undefined;
  return out;
}

// usageQuery 是这三个接口共用的查询串，也是网址里的参数（按人筛选的 user 也在里面）。
export function usageQuery(p: UsageParams): string {
  const qs = new URLSearchParams({ scope: p.scope, days: String(p.days) });
  if (p.project) qs.set("project", p.project);
  if (p.department) qs.set("department", p.department);
  if (p.user) qs.set("user", p.user);
  return qs.toString();
}

// memberName 是成员在下拉、标题里显示的名字：有显示名用显示名，没有用用户名。
export function memberName(r: UsageMember): string {
  return r.user.displayName || r.user.username;
}

const zhCollator = new Intl.Collator("zh-Hans-CN");

// sortMembersByName 按显示名排（成员下拉用）。返回新数组。
export function sortMembersByName(rows: UsageMember[]): UsageMember[] {
  return [...rows].sort(
    (a, b) =>
      zhCollator.compare(memberName(a), memberName(b)) ||
      zhCollator.compare(a.user.username, b.user.username),
  );
}

export type MemberSortKey =
  | "activeDays"
  | "sessions"
  | "prompts"
  | "toolsPerPrompt"
  | "compactedSessions"
  | "tasksDone"
  | "onTime"
  | "tasksCreated"
  | "tasksCollab";

// memberSortValue 是排序用的数值。比率为空的（没有提问、没有截止日的任务）记 -1，排在最后。
export function memberSortValue(row: UsageMember, key: MemberSortKey): number {
  switch (key) {
    case "toolsPerPrompt":
      return row.toolsPerPrompt ?? -1;
    case "onTime":
      return row.withDue > 0 ? row.onTime / row.withDue : -1;
    default:
      return row[key];
  }
}

// sortMembers 按某一列排，并列的按用户名升序。返回新数组。
export function sortMembers(
  rows: UsageMember[],
  key: MemberSortKey,
  dir: "asc" | "desc",
): UsageMember[] {
  return [...rows].sort((a, b) => {
    const va = memberSortValue(a, key);
    const vb = memberSortValue(b, key);
    if (va !== vb) return dir === "desc" ? vb - va : va - vb;
    return zhCollator.compare(a.user.username, b.user.username);
  });
}

// formatRatio：一位小数；空值显示「—」。
export function formatRatio(v: number | null | undefined): string {
  return v === null || v === undefined ? "—" : v.toFixed(1);
}

// formatOnTime：「按时数 / 有截止日数」；一个有截止日的都没有时是「—」。
export function formatOnTime(onTime: number, withDue: number): string {
  return withDue > 0 ? `${onTime}/${withDue}` : "—";
}

// formatRate：覆盖率（整百分比）；分母为 0 时是「—」。
export function formatRate(num: number, den: number): string {
  return den > 0 ? `${Math.round((num / den) * 100)}%` : "—";
}

// barHeight 是柱高（百分比，0–100）：最大的一根到顶，其余按比例；有值的不低于 6，免得看不见。
export function barHeight(value: number, max: number): number {
  if (value <= 0 || max <= 0) return 0;
  return Math.max(6, Math.round((value / max) * 100));
}

// deletionShare 是一条会话「删行 ÷ 增删合计」的整百分比；没有改动时是空。
export function deletionShare(added: number, removed: number): number | null {
  const total = added + removed;
  return total > 0 ? Math.round((removed / total) * 100) : null;
}

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;

// formatWorkTime 是一段时长（毫秒）的说法：满一小时按小时（一位小数），不满按分钟，不足一分钟是
// 「不到 1 分钟」，没有是「0」。
export function formatWorkTime(ms: number): string {
  if (ms <= 0) return "0";
  if (ms < MINUTE) return "不到 1 分钟";
  if (ms < HOUR) return `${Math.floor(ms / MINUTE)} 分钟`;
  return `${(ms / HOUR).toFixed(1)} 小时`;
}

// DrillTarget 是「点了一个数字之后列出什么」：会话明细（按 view 取集合）或任务列表（按 filter）。
export type DrillTarget =
  | { kind: "sessions"; view: "active" | "started" | "compacted"; user: string; title: string }
  | { kind: "tasks"; filter: "done" | "created" | "collab"; user: string; title: string };

// drillOf：成员行上点某一列时列出什么（设计 §6 的下钻表）。
export function drillOf(row: UsageMember, key: MemberSortKey): DrillTarget {
  const prefix = `${row.user.displayName || row.user.username} · `;
  const user = row.user.id;
  switch (key) {
    case "activeDays":
      return { kind: "sessions", view: "active", user, title: `${prefix}窗口内有活动的会话` };
    case "compactedSessions":
      return { kind: "sessions", view: "compacted", user, title: `${prefix}压缩 2 次及以上的会话` };
    case "tasksDone":
    case "onTime":
      return { kind: "tasks", filter: "done", user, title: `${prefix}窗口内完成的任务` };
    case "tasksCreated":
      return { kind: "tasks", filter: "created", user, title: `${prefix}窗口内创建的任务` };
    case "tasksCollab":
      return { kind: "tasks", filter: "collab", user, title: `${prefix}窗口内完成且参与的任务` };
    default: // 会话数、提问、工具调用/提问
      return { kind: "sessions", view: "started", user, title: `${prefix}窗口内开始的会话` };
  }
}

export function drillKey(t: DrillTarget): string {
  return t.kind === "sessions"
    ? `s:${t.user}:${t.view}:${t.title}`
    : `t:${t.user}:${t.filter}:${t.title}`;
}

export function sameTarget(a: DrillTarget | null, b: DrillTarget): boolean {
  if (a === null || a.kind !== b.kind || a.user !== b.user || a.title !== b.title) {
    return false;
  }
  return a.kind === "sessions" ? a.view === (b as typeof a).view : a.filter === (b as typeof a).filter;
}
