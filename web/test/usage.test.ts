import { expect, test } from "bun:test";
import {
  USAGE_DAYS,
  barHeight,
  deletionShare,
  drillOf,
  formatOnTime,
  formatRate,
  formatRatio,
  formatWorkTime,
  memberName,
  memberSortValue,
  parseUsageParams,
  sameTarget,
  sortMembers,
  sortMembersByName,
  usageQuery,
} from "../src/lib/usage";
import type { UsageMember } from "../src/types";

function member(
  username: string,
  extra: Partial<UsageMember> = {},
): UsageMember {
  return {
    user: { id: username, username, displayName: "" },
    activeDays: 0,
    sessions: 0,
    prompts: 0,
    toolsPerPrompt: null,
    compactedSessions: 0,
    tasksDone: 0,
    onTime: 0,
    withDue: 0,
    tasksCreated: 0,
    tasksCollab: 0,
    ...extra,
  };
}

test("网址参数：缺省值随角色，非法值退回缺省，查询串与网址同一个形态", () => {
  expect(USAGE_DAYS).toEqual([7, 30, 90]);
  // 什么都没写：站点管理员进全站，其他人进我的；天数 30。
  expect(parseUsageParams("", true)).toEqual({ scope: "team", project: undefined, days: 30 });
  expect(parseUsageParams("", false)).toEqual({ scope: "me", project: undefined, days: 30 });
  // 普通成员不能选全站；项目必须带 id（没有就退回各自的缺省）；显式的「我的」保留。
  expect(parseUsageParams("scope=team&days=7", false)).toEqual({ scope: "me", project: undefined, days: 7 });
  expect(parseUsageParams("scope=me", true)).toEqual({ scope: "me", project: undefined, days: 30 });
  expect(parseUsageParams("scope=project", true)).toEqual({ scope: "team", project: undefined, days: 30 });
  expect(parseUsageParams("scope=project", false)).toEqual({ scope: "me", project: undefined, days: 30 });
  expect(parseUsageParams("scope=project&project=p1", false)).toEqual({
    scope: "project",
    project: "p1",
    days: 30,
  });
  // 非法的天数退回 30。
  expect(parseUsageParams("days=45", false).days).toBe(30);
  expect(parseUsageParams("days=abc", false).days).toBe(30);
  expect(parseUsageParams("days=0", false).days).toBe(30);
  // 查询串：范围、天数、（项目范围时）项目。
  expect(usageQuery({ scope: "me", days: 90 })).toBe("scope=me&days=90");
  expect(usageQuery({ scope: "project", project: "p 1", days: 7 })).toBe(
    "scope=project&days=7&project=p+1",
  );
});

test("按人筛选：只有管理范围认 user，「我的」里写了也丢掉；查询串带上 user", () => {
  // 管理范围：网址里写了 user 就筛这个人。
  expect(parseUsageParams("scope=team&user=u1", true)).toMatchObject({ scope: "team", user: "u1" });
  expect(parseUsageParams("scope=project&project=p1&user=u 1", false)).toMatchObject({
    scope: "project",
    user: "u 1",
  });
  // 没写就不设这个键。
  expect(parseUsageParams("scope=team", true).user).toBeUndefined();
  // 「我的」恒为本人：普通成员写了 team + user 退回「我的」，显式的「我的」同理；user 一并丢掉。
  expect(parseUsageParams("scope=team&user=u1", false).scope).toBe("me");
  expect(parseUsageParams("scope=team&user=u1", false).user).toBeUndefined();
  expect(parseUsageParams("scope=me&user=u1", true).user).toBeUndefined();
  // 查询串：user 排在最后。
  expect(usageQuery({ scope: "team", days: 7, user: "u1" })).toBe("scope=team&days=7&user=u1");
});

test("成员下拉：显示名与按名排序", () => {
  const named = (username: string, displayName: string) =>
    member(username, { user: { id: username, username, displayName } });
  const anon = member("carl"); // 没有显示名
  expect(memberName(named("zhang", "张三"))).toBe("张三");
  expect(memberName(anon)).toBe("carl");
  // 按显示名排；没有显示名的拿用户名参与。名字只用拉丁字母：汉字的先后随浏览器的语言变，不在这里断言。
  expect(sortMembersByName([named("u1", "Bob"), anon, named("u2", "Alice")]).map(memberName)).toEqual([
    "Alice",
    "Bob",
    "carl",
  ]);
  // 显示名相同的按用户名。
  const zhang = named("zhang", "同名");
  const li = named("li", "同名");
  expect(sortMembersByName([zhang, li]).map((r) => r.user.username)).toEqual(["li", "zhang"]);
  // 不改原数组。
  expect([zhang, li].map((r) => r.user.username)).toEqual(["zhang", "li"]);
});

test("工作时长：小时、分钟、不足一分钟、零", () => {
  const minute = 60_000;
  const hour = 60 * minute;
  expect(formatWorkTime(0)).toBe("0");
  expect(formatWorkTime(30_000)).toBe("不到 1 分钟");
  expect(formatWorkTime(42 * minute)).toBe("42 分钟");
  expect(formatWorkTime(59.9 * minute)).toBe("59 分钟"); // 不满一小时不进位成「60 分钟」
  expect(formatWorkTime(3.25 * hour)).toBe("3.3 小时");
  expect(formatWorkTime(hour)).toBe("1.0 小时");
});

test("成员表排序：按列升降，空比率排在最后，并列按用户名", () => {
  const rows = [
    member("wangle", { sessions: 3, toolsPerPrompt: null, onTime: 0, withDue: 0 }),
    member("zhang", { sessions: 3, toolsPerPrompt: 2.5, onTime: 3, withDue: 4 }),
    member("li", { sessions: 10, toolsPerPrompt: 12, onTime: 1, withDue: 1 }),
  ];
  // memberSortValue：工具调用/提问为空是 -1；按期取比率。
  expect(memberSortValue(rows[0], "toolsPerPrompt")).toBe(-1);
  expect(memberSortValue(rows[1], "toolsPerPrompt")).toBe(2.5);
  expect(memberSortValue(rows[2], "onTime")).toBe(1);
  expect(memberSortValue(rows[1], "onTime")).toBe(0.75);
  expect(memberSortValue(rows[0], "onTime")).toBe(-1);

  const names = (sorted: UsageMember[]) => sorted.map((r) => r.user.username);
  // 降序：大在前，空在最后；并列按用户名升序。
  expect(names(sortMembers(rows, "sessions", "desc"))).toEqual(["li", "wangle", "zhang"]);
  expect(names(sortMembers(rows, "toolsPerPrompt", "desc"))).toEqual(["li", "zhang", "wangle"]);
  // 升序：空比率仍是 -1，所以排最前。
  expect(names(sortMembers(rows, "toolsPerPrompt", "asc"))).toEqual(["wangle", "zhang", "li"]);
  // 升序时并列也按用户名升序。
  expect(names(sortMembers(rows, "onTime", "desc"))).toEqual(["li", "zhang", "wangle"]);
  // 不改原数组。
  expect(names(rows)).toEqual(["wangle", "zhang", "li"]);
});

test("数字格式：比率、按期、覆盖率、柱高、删行占比", () => {
  expect(formatRatio(12)).toBe("12.0");
  expect(formatRatio(1.25)).toBe("1.3");
  expect(formatRatio(null)).toBe("—");
  expect(formatRatio(undefined)).toBe("—");
  expect(formatOnTime(7, 8)).toBe("7/8");
  expect(formatOnTime(0, 0)).toBe("—");
  expect(formatRate(14, 15)).toBe("93%");
  expect(formatRate(0, 0)).toBe("—");
  expect(barHeight(0, 10)).toBe(0);
  expect(barHeight(10, 10)).toBe(100);
  expect(barHeight(1, 100)).toBe(6); // 有值就看得见
  expect(barHeight(5, 0)).toBe(0); // 没有最大值
  expect(deletionShare(900, 300)).toBe(25); // 增 900、删 300
  expect(deletionShare(0, 0)).toBeNull();
});

test("下钻：点哪一列列出什么", () => {
  const row = member("zhang", { user: { id: "u1", username: "zhang", displayName: "张三" } });
  expect(drillOf(row, "activeDays")).toEqual({
    kind: "sessions",
    view: "active",
    user: "u1",
    title: "张三 · 窗口内有活动的会话",
  });
  // 没有显示名时用用户名。
  expect(drillOf(member("li"), "sessions")).toEqual({
    kind: "sessions",
    view: "started",
    user: "li",
    title: "li · 窗口内开始的会话",
  });
  const viewOf = (key: Parameters<typeof drillOf>[1]) => {
    const t = drillOf(row, key);
    return t.kind === "sessions" ? t.view : `not sessions: ${t.filter}`;
  };
  expect(viewOf("prompts")).toBe("started");
  expect(viewOf("toolsPerPrompt")).toBe("started");
  expect(viewOf("compactedSessions")).toBe("compacted");
  // 完成与按期列出同一个列表。
  expect(drillOf(row, "tasksDone")).toEqual(drillOf(row, "onTime"));
  expect(drillOf(row, "tasksDone")).toMatchObject({ kind: "tasks", filter: "done" });
  expect(drillOf(row, "tasksCreated")).toMatchObject({ kind: "tasks", filter: "created" });
  expect(drillOf(row, "tasksCollab")).toMatchObject({ kind: "tasks", filter: "collab" });
  // sameTarget：同一行同一列才算同一个。
  expect(sameTarget(drillOf(row, "sessions"), drillOf(row, "sessions"))).toBe(true);
  expect(sameTarget(null, drillOf(row, "sessions"))).toBe(false);
  expect(sameTarget(drillOf(row, "sessions"), drillOf(row, "activeDays"))).toBe(false);
});
