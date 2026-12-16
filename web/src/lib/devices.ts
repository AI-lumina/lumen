import type { AdminDeviceMember, AdminDeviceRow } from "../types";

export type DeviceStatusFilter = "all" | "online" | "offline";
export type AdminTab = "users" | "devices" | "acl" | "window";

export function parseAdminTab(raw: string | null | undefined): AdminTab {
  if (raw === "devices" || raw === "acl" || raw === "window") return raw;
  return "users";
}

export const DEVICE_WINDOW_OPTIONS = [
  { days: 1, label: "今日" },
  { days: 7, label: "近 7 天" },
  { days: 30, label: "近 30 天" },
] as const;

export function formatDurationMs(ms: number): string {
  if (!Number.isFinite(ms) || ms <= 0) return "0 分钟";
  const totalMinutes = Math.floor(ms / 60_000);
  if (totalMinutes < 1) return "< 1 分钟";
  const hours = Math.floor(totalMinutes / 60);
  const mins = totalMinutes % 60;
  if (hours === 0) return `${mins} 分钟`;
  if (mins === 0) return `${hours} 小时`;
  return `${hours} 小时 ${mins} 分`;
}

export function memberDisplayName(user: { username: string; displayName?: string }): string {
  const dn = (user.displayName ?? "").trim();
  return dn && dn !== user.username ? `${dn} (@${user.username})` : `@${user.username}`;
}

export function filterAdminDevices(
  devices: AdminDeviceRow[],
  status: DeviceStatusFilter,
  userId: string,
): AdminDeviceRow[] {
  return devices.filter((d) => {
    if (status === "online" && !d.online) return false;
    if (status === "offline" && d.online) return false;
    if (userId && d.user.id !== userId) return false;
    return true;
  });
}

export interface MemberDeviceGroup {
  member: AdminDeviceMember;
  devices: AdminDeviceRow[];
}

export function groupDevicesByMember(
  members: AdminDeviceMember[],
  filteredDevices: AdminDeviceRow[],
): MemberDeviceGroup[] {
  const byUser = new Map<string, AdminDeviceRow[]>();
  for (const d of filteredDevices) {
    const arr = byUser.get(d.user.id);
    if (arr) arr.push(d);
    else byUser.set(d.user.id, [d]);
  }
  const out: MemberDeviceGroup[] = [];
  for (const m of members) {
    const list = byUser.get(m.user.id);
    if (list && list.length > 0) {
      out.push({ member: m, devices: list });
    }
  }
  return out;
}
