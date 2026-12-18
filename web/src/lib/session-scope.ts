// 会话工作台多维视角状态（我的 / 团队·部门·成员·未绑定设备·项目）的 URL 编解码、
// 查询参数拼装与最近查看持久化。

import type { TranscriptScopes } from "../types";
import { UNASSIGNED_DEPT_ID } from "./departments";

export interface SessionScopeState {
  mode: "mine" | "team";
  department?: string; // 具体部门 ID 或 "__unassigned__"
  ownerUser?: string;
  ownerDevice?: string;
  project?: string;
}

/** 是否需要展示视角切换器：仅当用户能看到他人/未绑定设备会话或存在可浏览部门时展示。 */
export function shouldShowScopeSwitcher(scopes: TranscriptScopes | undefined): boolean {
  if (!scopes) return false;
  return (
    scopes.sharedSessions > 0 ||
    scopes.users.length > 1 ||
    scopes.unboundDevices.length > 0 ||
    scopes.departments.length > 0 ||
    scopes.managedDepartmentIds.length > 0
  );
}

/** 从 URLSearchParams 解析当前视角；默认落「我的」（若本人 0 条但团队有会话则自动落团队）。 */
export function parseSessionScope(
  sp: URLSearchParams,
  scopes?: TranscriptScopes,
): SessionScopeState {
  const department = sp.get("department") || undefined;
  const ownerUser = sp.get("ownerUser") || undefined;
  const ownerDevice = sp.get("ownerDevice") || undefined;
  const project = sp.get("project") || undefined;
  const rawScope = sp.get("scope");

  if (department || ownerUser || ownerDevice || project || rawScope === "team") {
    return {
      mode: "team",
      ...(department ? { department } : {}),
      ...(ownerUser ? { ownerUser } : {}),
      ...(ownerDevice ? { ownerDevice } : {}),
      ...(project ? { project } : {}),
    };
  }
  if (rawScope === "mine") {
    return { mode: "mine" };
  }
  // 无显式参数：有本人会话时默认「我的」保持零噪音；若本人 0 条但可见团队会话则落「团队」避免空屏。
  if (scopes && scopes.mineSessions === 0 && scopes.sharedSessions > 0) {
    return { mode: "team" };
  }
  return { mode: "mine" };
}

/** 把视角状态写回 URLSearchParams（切视角时默认清除已选 folder，避免跨人目录残留）。 */
export function applySessionScopeToSearchParams(
  prev: URLSearchParams,
  next: SessionScopeState,
  clearFolder = true,
): URLSearchParams {
  const sp = new URLSearchParams(prev);
  sp.delete("scope");
  sp.delete("department");
  sp.delete("ownerUser");
  sp.delete("ownerDevice");
  sp.delete("project");
  if (clearFolder) sp.delete("folder");

  if (next.mode === "mine") {
    sp.set("scope", "mine");
    return sp;
  }
  sp.set("scope", "team");
  if (next.department) sp.set("department", next.department);
  if (next.ownerUser) sp.set("ownerUser", next.ownerUser);
  if (next.ownerDevice) sp.set("ownerDevice", next.ownerDevice);
  if (next.project) sp.set("project", next.project);
  return sp;
}

/** 把视角状态转换为后端 API 查询串参数（/api/transcripts*、/api/stats/overview 共用）。 */
export function appendSessionScopeQuery(
  qs: URLSearchParams,
  state: SessionScopeState,
  loggedIn: boolean,
): void {
  if (!loggedIn) return;
  if (state.mode === "mine") {
    qs.set("scope", "mine");
    return;
  }
  if (state.department) qs.set("department", state.department);
  if (state.ownerUser) qs.set("ownerUser", state.ownerUser);
  if (state.ownerDevice) qs.set("ownerDevice", state.ownerDevice);
  if (state.project) qs.set("project", state.project);
}

/** 生成用于 React Query key 的稳定序列化键。 */
export function sessionScopeQueryKey(state: SessionScopeState, loggedIn: boolean): string {
  if (!loggedIn) return "device";
  if (state.mode === "mine") return "mine";
  return [
    "team",
    state.department ?? "",
    state.ownerUser ?? "",
    state.ownerDevice ?? "",
    state.project ?? "",
  ].join("|");
}

/** 生成当前团队视角的简明可读文案。 */
export function describeTeamScopeTarget(
  state: SessionScopeState,
  scopes?: TranscriptScopes,
): { label: string; sub?: string; isFiltered: boolean } {
  if (state.mode === "mine") {
    return { label: "我的会话", isFiltered: false };
  }
  if (state.ownerUser) {
    const u = scopes?.users.find((x) => x.id === state.ownerUser);
    if (u) {
      const name = u.displayName && u.displayName !== u.username ? `${u.displayName} (@${u.username})` : `@${u.username}`;
      return { label: name, sub: u.departmentPath, isFiltered: true };
    }
    return { label: "指定成员", isFiltered: true };
  }
  if (state.ownerDevice) {
    const d = scopes?.unboundDevices.find((x) => x.id === state.ownerDevice);
    if (d) {
      return {
        label: `${d.name}（未绑定）`,
        sub: d.departmentPath || d.platform,
        isFiltered: true,
      };
    }
    return { label: "未绑定设备", isFiltered: true };
  }
  if (state.project) {
    const p = scopes?.projects.find((x) => x.id === state.project);
    return { label: p ? `项目 · ${p.name}` : "指定项目", isFiltered: true };
  }
  if (state.department) {
    if (state.department === UNASSIGNED_DEPT_ID) {
      return { label: "未分配部门", isFiltered: true };
    }
    const dept = scopes?.departments.find((x) => x.id === state.department);
    return {
      label: dept ? dept.name : "指定部门",
      sub: dept && dept.path !== dept.name ? dept.path : undefined,
      isFiltered: true,
    };
  }
  return { label: "全部可见团队与设备", isFiltered: false };
}

export interface RecentScopeEntry {
  key: string;
  label: string;
  state: SessionScopeState;
}

const RECENT_KEY = "lumen:recent-session-scopes";
const MAX_RECENT = 5;

export function loadRecentScopes(): RecentScopeEntry[] {
  try {
    if (typeof window === "undefined" || !window.localStorage) return [];
    const raw = window.localStorage.getItem(RECENT_KEY);
    if (!raw) return [];
    const parsed: unknown = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    return parsed.filter(
      (item): item is RecentScopeEntry =>
        typeof item === "object" &&
        item !== null &&
        typeof (item as RecentScopeEntry).key === "string" &&
        typeof (item as RecentScopeEntry).label === "string" &&
        typeof (item as RecentScopeEntry).state === "object",
    );
  } catch {
    return [];
  }
}

export function pushRecentScope(entry: RecentScopeEntry): RecentScopeEntry[] {
  const existing = loadRecentScopes().filter((e) => e.key !== entry.key);
  const next = [entry, ...existing].slice(0, MAX_RECENT);
  try {
    if (typeof window !== "undefined" && window.localStorage) {
      window.localStorage.setItem(RECENT_KEY, JSON.stringify(next));
    }
  } catch {
    // 忽略存储异常
  }
  return next;
}
