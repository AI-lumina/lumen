import { expect, test } from "bun:test";
import {
  filterAdminDevices,
  formatDurationMs,
  groupDevicesByMember,
  parseAdminTab,
} from "../src/lib/devices";
import type { AdminDeviceMember, AdminDeviceRow } from "../src/types";

const MIN = 60_000;
const HOUR = 60 * MIN;

function makeDevice(extra: Partial<AdminDeviceRow> = {}): AdminDeviceRow {
  return {
    id: "d1",
    user: { id: "u1", username: "alice", displayName: "Alice" },
    name: "pc-1",
    platform: "windows/amd64",
    version: "1.0",
    agents: ["claude"],
    createdAt: 1000,
    lastSeenAt: 2000,
    online: true,
    currentSessionStartedAt: 1500,
    currentOnlineMs: 500,
    todayOnlineMs: HOUR,
    windowOnlineMs: 2 * HOUR,
    ...extra,
  };
}

test("formatDurationMs 覆盖 0、不足一分钟、分钟与小时组合", () => {
  expect(formatDurationMs(0)).toBe("0 分钟");
  expect(formatDurationMs(-500)).toBe("0 分钟");
  expect(formatDurationMs(20_000)).toBe("< 1 分钟");
  expect(formatDurationMs(MIN)).toBe("1 分钟");
  expect(formatDurationMs(45 * MIN)).toBe("45 分钟");
  expect(formatDurationMs(2 * HOUR)).toBe("2 小时");
  expect(formatDurationMs(2 * HOUR + 15 * MIN)).toBe("2 小时 15 分");
  expect(formatDurationMs(26 * HOUR + 5 * MIN)).toBe("26 小时 5 分");
});

test("filterAdminDevices 支持按在线状态与成员筛选", () => {
  const list = [
    makeDevice({ id: "d1", online: true, user: { id: "u1", username: "alice", displayName: "Alice" } }),
    makeDevice({ id: "d2", online: false, user: { id: "u1", username: "alice", displayName: "Alice" } }),
    makeDevice({ id: "d3", online: true, user: { id: "u2", username: "bob", displayName: "Bob" } }),
  ];
  expect(filterAdminDevices(list, "online", "").map((d) => d.id)).toEqual(["d1", "d3"]);
  expect(filterAdminDevices(list, "offline", "").map((d) => d.id)).toEqual(["d2"]);
  expect(filterAdminDevices(list, "all", "u1").map((d) => d.id)).toEqual(["d1", "d2"]);
  expect(filterAdminDevices(list, "offline", "u2").map((d) => d.id)).toEqual([]);
});

test("groupDevicesByMember 按成员顺序分组并跳过筛选后无设备的成员", () => {
  const members: AdminDeviceMember[] = [
    {
      user: { id: "u1", username: "alice", displayName: "Alice" },
      totalDevices: 2,
      onlineDevices: 1,
      online: true,
      onlineMs: 5 * HOUR,
      todayOnlineMs: 3 * HOUR,
      lastSeenAt: 3000,
    },
    {
      user: { id: "u2", username: "bob", displayName: "Bob" },
      totalDevices: 1,
      onlineDevices: 0,
      online: false,
      onlineMs: HOUR,
      todayOnlineMs: HOUR,
      lastSeenAt: 2000,
    },
  ];
  const devices = [
    makeDevice({ id: "d1", online: true, user: members[0].user }),
  ];
  const groups = groupDevicesByMember(members, devices);
  expect(groups.length).toBe(1);
  expect(groups[0].member.user.id).toBe("u1");
  expect(groups[0].devices.map((d) => d.id)).toEqual(["d1"]);
});

test("parseAdminTab 解析合法 tab 并将缺省/非法值回退为 users", () => {
  expect(parseAdminTab(null)).toBe("users");
  expect(parseAdminTab("")).toBe("users");
  expect(parseAdminTab("unknown")).toBe("users");
  expect(parseAdminTab("users")).toBe("users");
  expect(parseAdminTab("devices")).toBe("devices");
  expect(parseAdminTab("acl")).toBe("acl");
  expect(parseAdminTab("window")).toBe("window");
});
