import { describe, expect, test } from "bun:test";
import {
  appendSessionScopeQuery,
  applySessionScopeToSearchParams,
  describeTeamScopeTarget,
  parseSessionScope,
  shouldShowScopeSwitcher,
} from "../src/lib/session-scope";
import type { TranscriptScopes } from "../src/types";

const mockScopes: TranscriptScopes = {
  mineSessions: 10,
  sharedSessions: 50,
  totalSessions: 60,
  unassignedSessions: 5,
  managedDepartmentIds: ["pay"],
  departments: [
    { id: "tech", parentId: null, name: "技术中心", path: "技术中心", depth: 0, sessions: 55, members: 12, unboundDevices: 1 },
    { id: "pay", parentId: "tech", name: "支付部", path: "技术中心 / 支付部", depth: 1, sessions: 30, members: 6, unboundDevices: 1 },
  ],
  users: [
    { id: "u1", username: "alice", displayName: "张爱丽", departmentId: "pay", departmentPath: "技术中心 / 支付部", sessions: 20, lastActivity: 1000 },
  ],
  unboundDevices: [
    { id: "d1", name: "BuildPC", platform: "windows", departmentId: "pay", departmentPath: "技术中心 / 支付部", sessions: 5, lastActivity: 1000 },
  ],
  projects: [{ id: "p1", name: "Lumen", sessions: 15 }],
};

describe("session-scope", () => {
  test("默认无参数时本人有会话落 mine，本人 0 条但有团队会话落 team", () => {
    expect(parseSessionScope(new URLSearchParams(), mockScopes)).toEqual({ mode: "mine" });
    expect(
      parseSessionScope(new URLSearchParams(), { ...mockScopes, mineSessions: 0 }),
    ).toEqual({ mode: "team" });
  });

  test("带部门/成员/设备参数自动解析为 team 并回写查询串", () => {
    const sp = new URLSearchParams("department=pay&ownerUser=u1");
    const state = parseSessionScope(sp, mockScopes);
    expect(state).toEqual({ mode: "team", department: "pay", ownerUser: "u1" });

    const qs = new URLSearchParams();
    appendSessionScopeQuery(qs, state, true);
    expect(qs.get("department")).toBe("pay");
    expect(qs.get("ownerUser")).toBe("u1");
    expect(qs.get("scope")).toBeNull();
  });

  test("applySessionScopeToSearchParams 切换视角时清理旧维度与 folder", () => {
    const prev = new URLSearchParams("scope=team&department=pay&folder=foo");
    const next = applySessionScopeToSearchParams(prev, { mode: "mine" });
    expect(next.toString()).toBe("scope=mine");
  });

  test("describeTeamScopeTarget 生成部门、成员、未绑定设备与项目文案", () => {
    expect(describeTeamScopeTarget({ mode: "team", department: "pay" }, mockScopes)).toEqual({
      label: "支付部",
      sub: "技术中心 / 支付部",
      isFiltered: true,
    });
    expect(describeTeamScopeTarget({ mode: "team", ownerUser: "u1" }, mockScopes).label).toContain("张爱丽");
    expect(describeTeamScopeTarget({ mode: "team", ownerDevice: "d1" }, mockScopes).label).toBe("BuildPC（未绑定）");
    expect(describeTeamScopeTarget({ mode: "team", project: "p1" }, mockScopes).label).toBe("项目 · Lumen");
  });

  test("单人无外部可见数据时隐藏切换器", () => {
    expect(
      shouldShowScopeSwitcher({
        ...mockScopes,
        sharedSessions: 0,
        users: [mockScopes.users[0]],
        unboundDevices: [],
        departments: [],
        managedDepartmentIds: [],
      }),
    ).toBe(false);
    expect(shouldShowScopeSwitcher(mockScopes)).toBe(true);
  });
});
