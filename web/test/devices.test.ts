import { expect, test } from "bun:test";
import {
  filterAdminDevices,
  formatDurationMs,
  groupDevicesByMember,
  memberDisplayName,
  parseAdminTab,
  unboundDevicesFrom,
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

test("memberDisplayName 对 null/undefined 返回未绑定，正常用户返回展示名", () => {
  expect(memberDisplayName(null)).toBe("未绑定");
  expect(memberDisplayName(undefined)).toBe("未绑定");
  expect(memberDisplayName({ id: "u1", username: "alice", displayName: "Alice" })).toBe("Alice (@alice)");
  expect(memberDisplayName({ id: "u1", username: "alice", displayName: "alice" })).toBe("@alice");
  expect(memberDisplayName({ id: "u1", username: "alice", displayName: "" })).toBe("@alice");
});

test("filterAdminDevices 支持 bindFilter 及对 user: null 的 memberFilter 安全处理", () => {
  const list: AdminDeviceRow[] = [
    makeDevice({ id: "d1", online: true, bound: true, user: { id: "u1", username: "alice", displayName: "Alice" } }),
    makeDevice({ id: "d2", online: false, bound: true, user: { id: "u2", username: "bob", displayName: "Bob" } }),
    makeDevice({ id: "d3", online: true, bound: false, user: null }),
    makeDevice({ id: "d4", online: false, bound: false, user: null }),
  ];

  // 默认 bindFilter = "all"
  expect(filterAdminDevices(list, "all", "").map((d) => d.id)).toEqual(["d1", "d2", "d3", "d4"]);
  expect(filterAdminDevices(list, "all", "", "all").map((d) => d.id)).toEqual(["d1", "d2", "d3", "d4"]);

  // bindFilter = "bound" / "unbound"
  expect(filterAdminDevices(list, "all", "", "bound").map((d) => d.id)).toEqual(["d1", "d2"]);
  expect(filterAdminDevices(list, "all", "", "unbound").map((d) => d.id)).toEqual(["d3", "d4"]);
  expect(filterAdminDevices(list, "online", "", "unbound").map((d) => d.id)).toEqual(["d3"]);
  expect(filterAdminDevices(list, "offline", "", "unbound").map((d) => d.id)).toEqual(["d4"]);

  // memberFilter 处理 user: null 不崩溃，且支持 __unbound__
  expect(filterAdminDevices(list, "all", "u1").map((d) => d.id)).toEqual(["d1"]);
  expect(filterAdminDevices(list, "all", "__unbound__").map((d) => d.id)).toEqual(["d3", "d4"]);
  expect(filterAdminDevices(list, "online", "__unbound__").map((d) => d.id)).toEqual(["d3"]);
  // 互斥筛选：memberFilter = __unbound__ 且 bindFilter = bound => 空
  expect(filterAdminDevices(list, "all", "__unbound__", "bound").map((d) => d.id)).toEqual([]);
});

test("groupDevicesByMember 含 user: null 设备时不崩溃并安全跳过，unboundDevicesFrom 提取未绑定设备", () => {
  const members: AdminDeviceMember[] = [
    {
      user: { id: "u1", username: "alice", displayName: "Alice" },
      totalDevices: 1,
      onlineDevices: 1,
      online: true,
      onlineMs: 2 * HOUR,
      todayOnlineMs: HOUR,
      lastSeenAt: 3000,
    },
  ];
  const devices: AdminDeviceRow[] = [
    makeDevice({ id: "d1", online: true, bound: true, user: members[0].user }),
    makeDevice({ id: "d2", online: true, bound: false, user: null }),
    makeDevice({ id: "d3", online: false, bound: false, user: null }),
  ];

  const groups = groupDevicesByMember(members, devices);
  expect(groups.length).toBe(1);
  expect(groups[0].member.user.id).toBe("u1");
  expect(groups[0].devices.map((d) => d.id)).toEqual(["d1"]);

  expect(unboundDevicesFrom(devices).map((d) => d.id)).toEqual(["d2", "d3"]);
});
