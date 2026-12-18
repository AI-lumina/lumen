// 管理后台「客户端」Tab：查看全团队所有客户端的实时在线状态、本次连续在线时长、
// 今日/窗口累计时长、每日在线明细、上下线时段流水以及按成员去重汇总视图。
// 数据源：GET /api/admin/devices、GET /api/admin/devices/{id}/online（均需 admin 权限）。

import { useMemo, useState } from "react";
import { keepPreviousData, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "../api";
import { formatDateTime } from "../lib/format";
import { AGENT_LABEL } from "../lib/shares";
import { formatDeptSelectLabel } from "../lib/departments";
import {
  DEVICE_WINDOW_OPTIONS,
  UNBOUND_MEMBER_FILTER,
  filterAdminDevices,
  formatDurationMs,
  groupDevicesByMember,
  memberDisplayName,
  unboundDevicesFrom,
  type DeviceBindFilter,
  type DeviceStatusFilter,
} from "../lib/devices";
import type {
  AdminDeviceOnlineDetail,
  AdminDeviceRow,
  AdminDevicesOverview,
  DepartmentNode,
  DepartmentsResponse,
} from "../types";

type ViewMode = "devices" | "members";

const segCls = (active: boolean) =>
  `rounded-md px-2.5 py-1 text-xs transition-colors ${
    active
      ? "bg-zinc-100 font-medium text-zinc-900"
      : "border border-zinc-700 text-zinc-300 hover:border-zinc-500 hover:text-zinc-100"
  }`;

const selectCls =
  "rounded-md border border-zinc-700 bg-zinc-950 px-2.5 py-1 text-xs text-zinc-200 outline-none focus:border-zinc-500";

function formatRelativeFrom(ms: number, now: number): string {
  const diff = Math.max(0, now - ms);
  const MIN = 60_000;
  const HOUR = 60 * MIN;
  const DAY = 24 * HOUR;
  if (diff < MIN) return "刚刚";
  if (diff < HOUR) return `${Math.floor(diff / MIN)} 分钟前`;
  if (diff < DAY) return `${Math.floor(diff / HOUR)} 小时前`;
  if (diff < 30 * DAY) return `${Math.floor(diff / DAY)} 天前`;
  return formatDateTime(ms);
}

function formatShortDateTime(ms: number): string {
  // "YYYY-MM-DD HH:mm" -> "MM-DD HH:mm"
  return formatDateTime(ms).slice(5);
}

export default function AdminDevicesTab() {
  const [days, setDays] = useState<number>(7);
  const [statusFilter, setStatusFilter] = useState<DeviceStatusFilter>("all");
  const [bindFilter, setBindFilter] = useState<DeviceBindFilter>("all");
  const [memberFilter, setMemberFilter] = useState<string>("");
  const [viewMode, setViewMode] = useState<ViewMode>("devices");
  const [expandedId, setExpandedId] = useState<string | null>(null);
  const [unboundSectionOpen, setUnboundSectionOpen] = useState<boolean>(true);

  const qc = useQueryClient();
  const q = useQuery({
    queryKey: ["admin-devices", days],
    queryFn: ({ signal }) =>
      api<AdminDevicesOverview>(`/api/admin/devices?days=${days}`, { signal }),
    refetchInterval: 30_000,
    placeholderData: keepPreviousData,
  });
  const deptsQ = useQuery({
    queryKey: ["departments"],
    queryFn: () => api<DepartmentsResponse>("/api/departments"),
  });
  const departments = deptsQ.data?.departments ?? [];
  const devDeptMut = useMutation({
    mutationFn: ({ id, departmentId }: { id: string; departmentId: string | null }) =>
      api(`/api/admin/devices/${id}/department`, {
        method: "PUT",
        body: JSON.stringify({ departmentId }),
      }),
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: ["admin-devices"] });
      void qc.invalidateQueries({ queryKey: ["departments"] });
      void qc.invalidateQueries({ queryKey: ["transcript-scopes"] });
    },
  });

  const data = q.data;
  const windowLabel = days === 1 ? "今日" : `近 ${days} 天`;

  const filteredDevices = useMemo(
    () => filterAdminDevices(data?.devices ?? [], statusFilter, memberFilter, bindFilter),
    [data?.devices, statusFilter, memberFilter, bindFilter],
  );

  const memberGroups = useMemo(
    () => groupDevicesByMember(data?.members ?? [], filteredDevices),
    [data?.members, filteredDevices],
  );

  const filteredUnboundDevices = useMemo(
    () => unboundDevicesFrom(filteredDevices),
    [filteredDevices],
  );

  function toggleExpand(id: string) {
    setExpandedId((prev) => (prev === id ? null : id));
  }

  function handleBindFilterChange(next: DeviceBindFilter) {
    setBindFilter(next);
    if (next === "unbound") {
      if (viewMode === "members") setViewMode("devices");
      if (memberFilter && memberFilter !== UNBOUND_MEMBER_FILTER) {
        setMemberFilter("");
      }
    } else if (next === "bound" && memberFilter === UNBOUND_MEMBER_FILTER) {
      setMemberFilter("");
    }
  }

  function handleMemberFilterChange(next: string) {
    setMemberFilter(next);
    if (next === UNBOUND_MEMBER_FILTER && bindFilter === "bound") {
      setBindFilter("all");
    } else if (next && next !== UNBOUND_MEMBER_FILTER && bindFilter === "unbound") {
      setBindFilter("all");
    }
  }

  if (q.isLoading && !data) {
    return <p className="py-12 text-center text-sm text-zinc-500">加载客户端在线数据中…</p>;
  }

  if (q.error && !data) {
    return (
      <p className="rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-sm text-red-300">
        加载失败：{q.error instanceof Error ? q.error.message : "未知错误"}
      </p>
    );
  }

  if (!data) return null;

  const { summary } = data;
  const unboundCount = summary.unboundDevices ?? unboundDevicesFrom(data.devices).length;

  return (
    <div className="space-y-4">
      {/* 顶部 4 张概览指标卡 */}
      <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
        <SummaryCard
          label="在线客户端"
          value={
            <span className="flex items-baseline gap-1.5">
              <span className="inline-block h-2 w-2 rounded-full bg-emerald-400" />
              <span className="text-emerald-400">{summary.onlineDevices}</span>
              <span className="text-sm font-normal text-zinc-500">/ {summary.totalDevices} 台</span>
            </span>
          }
          sub={
            <span>
              在线 {summary.onlineDevices} · 离线 {summary.offlineDevices} ·{" "}
              <span className={unboundCount > 0 ? "font-medium text-amber-400" : undefined}>
                未绑定 {unboundCount}
              </span>
            </span>
          }
        />
        <SummaryCard
          label="在线成员"
          value={
            <span className="flex items-baseline gap-1">
              <span>{summary.onlineMembers}</span>
              <span className="text-sm font-normal text-zinc-500">/ {summary.totalMembers} 人</span>
            </span>
          }
        />
        <SummaryCard
          label="离线客户端"
          value={
            <span className="flex items-baseline gap-1">
              <span className="text-zinc-300">{summary.offlineDevices}</span>
              <span className="text-sm font-normal text-zinc-500">台</span>
            </span>
          }
        />
        <SummaryCard
          label={`${windowLabel}累计在线`}
          value={formatDurationMs(summary.totalOnlineMs)}
          sub="按成员多设备去重求和"
        />
      </div>

      {/* 筛选与视图控制栏 */}
      <div className="flex flex-wrap items-center gap-2 rounded-lg border border-zinc-800 bg-zinc-900/40 px-3 py-2.5">
        <div className="flex items-center gap-1">
          {DEVICE_WINDOW_OPTIONS.map((opt) => (
            <button
              key={opt.days}
              type="button"
              onClick={() => setDays(opt.days)}
              className={segCls(days === opt.days)}
            >
              {opt.label}
            </button>
          ))}
        </div>

        <span className="hidden h-4 w-px bg-zinc-800 sm:inline-block" />

        <div className="flex items-center gap-1">
          {(
            [
              ["all", "全部"],
              ["online", "仅在线"],
              ["offline", "仅离线"],
            ] as const
          ).map(([val, label]) => (
            <button
              key={val}
              type="button"
              onClick={() => setStatusFilter(val)}
              className={segCls(statusFilter === val)}
            >
              {label}
            </button>
          ))}
        </div>

        <span className="hidden h-4 w-px bg-zinc-800 sm:inline-block" />

        <div className="flex items-center gap-1" role="group" aria-label="绑定状态筛选">
          {(
            [
              ["all", "全部"],
              ["bound", "已绑定"],
              ["unbound", "未绑定"],
            ] as const
          ).map(([val, label]) => (
            <button
              key={val}
              type="button"
              onClick={() => handleBindFilterChange(val)}
              className={segCls(bindFilter === val)}
            >
              {label}
              {val === "unbound" && unboundCount > 0 ? ` (${unboundCount})` : ""}
            </button>
          ))}
        </div>

        <select
          aria-label="按成员筛选"
          value={memberFilter}
          onChange={(e) => handleMemberFilterChange(e.target.value)}
          className={selectCls}
        >
          <option value="">全部成员（{data.members.length}）</option>
          {unboundCount > 0 && (
            <option value={UNBOUND_MEMBER_FILTER}>未绑定设备 ({unboundCount})</option>
          )}
          {data.members.map((m) => (
            <option key={m.user.id} value={m.user.id}>
              {memberDisplayName(m.user)} · {m.online ? "在线" : "离线"} ({m.onlineDevices}/{m.totalDevices})
            </option>
          ))}
        </select>

        <div className="flex items-center gap-1">
          <button
            type="button"
            onClick={() => setViewMode("devices")}
            className={segCls(viewMode === "devices")}
          >
            设备列表
          </button>
          <button
            type="button"
            onClick={() => setViewMode("members")}
            className={segCls(viewMode === "members")}
          >
            按成员分组
          </button>
        </div>

        <div className="ml-auto flex items-center gap-2 text-xs text-zinc-500">
          <span title={`服务端数据时间：${formatDateTime(data.now)}`}>
            每 30 秒自动刷新
          </span>
          <button
            type="button"
            onClick={() => void q.refetch()}
            disabled={q.isFetching}
            className="rounded-md border border-zinc-700 px-2 py-1 text-xs text-zinc-300 hover:border-zinc-500 hover:text-zinc-100 disabled:opacity-40"
          >
            {q.isFetching ? "刷新中…" : "刷新"}
          </button>
        </div>
      </div>

      {q.error && (
        <p className="rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-xs text-red-300">
          刷新失败：{q.error instanceof Error ? q.error.message : "未知错误"}
        </p>
      )}

      {/* 空态 */}
      {data.devices.length === 0 ? (
        <div className="rounded-lg border border-zinc-800 bg-zinc-900/30 py-12 text-center text-sm text-zinc-500">
          暂无已登记的客户端设备。成员登录并启动 lumen 客户端后会自动出现在这里。
        </div>
      ) : filteredDevices.length === 0 ? (
        <div className="rounded-lg border border-zinc-800 bg-zinc-900/30 py-10 text-center text-sm text-zinc-500">
          当前筛选条件下没有匹配的客户端。
        </div>
      ) : viewMode === "devices" ? (
        <div className="space-y-2">
          {filteredDevices.map((d) => (
            <DeviceMonitorRow
              key={d.id}
              device={d}
              serverNow={data.now}
              days={days}
              windowLabel={windowLabel}
              showOwner
              expanded={expandedId === d.id}
              onToggle={() => toggleExpand(d.id)}
              departments={departments}
              deptPending={devDeptMut.isPending && devDeptMut.variables?.id === d.id}
              onDeptChange={
                d.user == null
                  ? (departmentId) => devDeptMut.mutate({ id: d.id, departmentId })
                  : undefined
              }
            />
          ))}
        </div>
      ) : (
        <div className="space-y-3">
          {memberGroups.map(({ member, devices }) => (
            <div
              key={member.user.id}
              className="rounded-xl border border-zinc-800 bg-zinc-900/30 p-3"
            >
              <div className="mb-2.5 flex flex-wrap items-center justify-between gap-2 border-b border-zinc-800/80 pb-2">
                <div className="flex items-center gap-2">
                  <span
                    className={`inline-block h-2 w-2 rounded-full ${
                      member.online ? "bg-emerald-400" : "bg-zinc-600"
                    }`}
                  />
                  <span className="text-sm font-medium text-zinc-100">
                    {memberDisplayName(member.user)}
                  </span>
                  <span className="rounded border border-zinc-800 bg-zinc-900 px-1.5 py-0.5 text-[11px] text-zinc-400">
                    在线 {member.onlineDevices}/{member.totalDevices} 台
                  </span>
                </div>
                <div className="flex flex-wrap items-center gap-4 text-xs text-zinc-400">
                  <span>
                    今日去重：<strong className="font-medium text-zinc-200">{formatDurationMs(member.todayOnlineMs)}</strong>
                  </span>
                  {days > 1 && (
                    <span>
                      {windowLabel}去重：<strong className="font-medium text-zinc-200">{formatDurationMs(member.onlineMs)}</strong>
                    </span>
                  )}
                  <span title={formatDateTime(member.lastSeenAt)}>
                    最近活跃 {formatRelativeFrom(member.lastSeenAt, data.now)}
                  </span>
                </div>
              </div>
              <div className="space-y-2">
                {devices.map((d) => (
                  <DeviceMonitorRow
                    key={d.id}
                    device={d}
                    serverNow={data.now}
                    days={days}
                    windowLabel={windowLabel}
                    showOwner={false}
                    expanded={expandedId === d.id}
                    onToggle={() => toggleExpand(d.id)}
                  />
                ))}
              </div>
            </div>
          ))}

          {filteredUnboundDevices.length > 0 && (
            <div className="rounded-xl border border-zinc-800 bg-zinc-900/30 p-3">
              <button
                type="button"
                onClick={() => setUnboundSectionOpen((prev) => !prev)}
                className={`flex w-full flex-wrap items-center justify-between gap-2 text-left ${
                  unboundSectionOpen ? "mb-2.5 border-b border-zinc-800/80 pb-2" : ""
                }`}
              >
                <div className="flex items-center gap-2">
                  <span className="w-3 shrink-0 text-xs text-zinc-500">
                    {unboundSectionOpen ? "▾" : "▸"}
                  </span>
                  <span className="inline-flex items-center rounded border border-zinc-700 bg-zinc-800/60 px-1.5 py-0.5 text-xs font-medium text-zinc-300">
                    未绑定设备
                  </span>
                  <span className="rounded border border-zinc-800 bg-zinc-900 px-1.5 py-0.5 text-[11px] text-zinc-400">
                    在线 {filteredUnboundDevices.filter((d) => d.online).length}/
                    {filteredUnboundDevices.length} 台
                  </span>
                </div>
                <span className="text-xs text-zinc-500">
                  尚未绑定成员账号 · 点击{unboundSectionOpen ? "收起" : "展开"}
                </span>
              </button>
              {unboundSectionOpen && (
                <div className="space-y-2">
                  {filteredUnboundDevices.map((d) => (
                    <DeviceMonitorRow
                      key={d.id}
                      device={d}
                      serverNow={data.now}
                      days={days}
                      windowLabel={windowLabel}
                      showOwner={false}
                      expanded={expandedId === d.id}
                      onToggle={() => toggleExpand(d.id)}
                      departments={departments}
                      deptPending={devDeptMut.isPending && devDeptMut.variables?.id === d.id}
                      onDeptChange={(departmentId) =>
                        devDeptMut.mutate({ id: d.id, departmentId })
                      }
                    />
                  ))}
                </div>
              )}
            </div>
          )}
        </div>
      )}

      <p className="text-xs text-zinc-500">
        口径说明：按客户端后台保活心跳统计，连续 {Math.round(data.offlineThresholdMs / 60_000)}{" "}
        分钟无心跳记为离线；在线时长自功能启用后开始累计。点击任意客户端行可展开查看每日在线明细与上下线时段。
      </p>
    </div>
  );
}

function SummaryCard({
  label,
  value,
  sub,
}: {
  label: string;
  value: React.ReactNode;
  sub?: React.ReactNode;
}) {
  return (
    <div className="rounded-lg border border-zinc-800 bg-zinc-900/50 px-3.5 py-3">
      <div className="text-xs text-zinc-500">{label}</div>
      <div className="mt-1 text-lg font-semibold tracking-tight text-zinc-100">{value}</div>
      {sub && <div className="mt-0.5 text-[11px] text-zinc-500">{sub}</div>}
    </div>
  );
}

function DeviceMonitorRow({
  device,
  serverNow,
  days,
  windowLabel,
  showOwner,
  expanded,
  onToggle,
  departments,
  deptPending,
  onDeptChange,
}: {
  device: AdminDeviceRow;
  serverNow: number;
  days: number;
  windowLabel: string;
  showOwner: boolean;
  expanded: boolean;
  onToggle: () => void;
  departments?: DepartmentNode[];
  deptPending?: boolean;
  onDeptChange?: (departmentId: string | null) => void;
}) {
  return (
    <div className="rounded-lg border border-zinc-800 bg-zinc-900/50 transition-colors hover:border-zinc-700">
      <button
        type="button"
        onClick={onToggle}
        className="flex w-full flex-wrap items-center gap-3 px-3.5 py-2.5 text-left"
      >
        <span className="w-3 shrink-0 text-xs text-zinc-500">{expanded ? "▾" : "▸"}</span>

        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-2">
            <span
              className={`inline-flex items-center gap-1 rounded border px-1.5 py-0.5 text-[11px] font-medium ${
                device.online
                  ? "border-emerald-800 bg-emerald-950/60 text-emerald-300"
                  : "border-zinc-800 bg-zinc-900 text-zinc-500"
              }`}
            >
              <span
                className={`h-1.5 w-1.5 rounded-full ${
                  device.online ? "bg-emerald-400" : "bg-zinc-600"
                }`}
              />
              {device.online ? "在线" : "离线"}
            </span>
            <span className="truncate text-sm font-medium text-zinc-100">{device.name}</span>
            {showOwner &&
              (device.user ? (
                <span className="text-xs text-sky-400">{memberDisplayName(device.user)}</span>
              ) : (
                <span className="inline-flex items-center rounded border border-zinc-700 bg-zinc-800/60 px-1.5 py-0.5 text-xs text-zinc-400">
                  未绑定
                </span>
              ))}
            {device.departmentPath && (
              <span
                className="max-w-44 truncate rounded border border-zinc-800 bg-zinc-950 px-1.5 py-0.5 text-[11px] text-zinc-400"
                title={device.departmentPath}
              >
                {device.departmentPath}
              </span>
            )}
          </div>
          <div className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-0.5 text-xs text-zinc-500">
            <span>{device.platform}</span>
            {device.version && (
              <span>· {device.version.startsWith("v") ? device.version : `v${device.version}`}</span>
            )}
            {device.agents.length > 0 && (
              <span>
                · {device.agents.map((a) => AGENT_LABEL[a] ?? a).join(" / ")}
              </span>
            )}
          </div>
        </div>

        {/* 当前状态时长 / 上次在线 */}
        <div className="min-w-36 text-right text-xs">
          {device.online ? (
            <div
              className="text-emerald-400"
              title={
                device.currentSessionStartedAt
                  ? `本次上线时间：${formatDateTime(device.currentSessionStartedAt)}`
                  : undefined
              }
            >
              已连续在线 {formatDurationMs(device.currentOnlineMs)}
            </div>
          ) : (
            <div className="text-zinc-400" title={`上次心跳：${formatDateTime(device.lastSeenAt)}`}>
              上次在线 {formatRelativeFrom(device.lastSeenAt, serverNow)}
            </div>
          )}
          <div className="mt-0.5 text-[11px] text-zinc-500">
            最后心跳 {formatShortDateTime(device.lastSeenAt)}
          </div>
        </div>

        {/* 今日与窗口累计时长 */}
        <div className="flex shrink-0 items-center gap-4 border-l border-zinc-800 pl-3 text-right text-xs">
          <div className="min-w-20">
            <div className="text-[11px] text-zinc-500">今日</div>
            <div className="font-medium text-zinc-200">{formatDurationMs(device.todayOnlineMs)}</div>
          </div>
          {days > 1 && (
            <div className="min-w-24">
              <div className="text-[11px] text-zinc-500">{windowLabel}</div>
              <div className="font-medium text-zinc-100">
                {formatDurationMs(device.windowOnlineMs)}
              </div>
            </div>
          )}
        </div>
      </button>

      {expanded && (
        <>
          {device.user == null && onDeptChange && departments && departments.length > 0 && (
            <div className="flex flex-wrap items-center gap-2 border-t border-zinc-800 bg-zinc-900/60 px-4 py-2 text-xs">
              <span className="text-zinc-400">未绑定设备预归属部门：</span>
              <select
                value={device.departmentId ?? ""}
                disabled={deptPending}
                onChange={(e) => onDeptChange(e.target.value || null)}
                className={selectCls}
              >
                <option value="">未分配部门</option>
                {departments.map((dept) => (
                  <option key={dept.id} value={dept.id}>
                    {formatDeptSelectLabel(dept)}
                  </option>
                ))}
              </select>
              <span className="text-[11px] text-zinc-500">
                设备登录后将自动跟随所绑定成员的部门。
              </span>
            </div>
          )}
          <DeviceOnlineDetailPanel deviceId={device.id} days={days} />
        </>
      )}
    </div>
  );
}

function DeviceOnlineDetailPanel({
  deviceId,
  days,
}: {
  deviceId: string;
  days: number;
}) {
  const q = useQuery({
    queryKey: ["admin-device-online", deviceId, days],
    queryFn: ({ signal }) =>
      api<AdminDeviceOnlineDetail>(`/api/admin/devices/${deviceId}/online?days=${days}`, {
        signal,
      }),
    refetchInterval: 30_000,
  });

  if (q.isLoading) {
    return (
      <div className="border-t border-zinc-800 px-4 py-4 text-xs text-zinc-500">
        正在加载每日明细与上下线时段…
      </div>
    );
  }
  if (q.error || !q.data) {
    return (
      <div className="border-t border-zinc-800 px-4 py-3 text-xs text-red-400">
        明细加载失败：{q.error instanceof Error ? q.error.message : "未知错误"}
      </div>
    );
  }

  const { daily, sessions } = q.data;
  const maxDailyMs = daily.reduce((m, d) => Math.max(m, d.onlineMs), 0);

  return (
    <div className="grid gap-4 border-t border-zinc-800 bg-zinc-950/60 p-4 md:grid-cols-2">
      {/* 每日在线时长明细 */}
      <div>
        <h4 className="mb-2 text-xs font-medium text-zinc-300">
          每日在线时长（{days === 1 ? "今日" : `近 ${days} 天`}）
        </h4>
        <div className="max-h-60 space-y-1.5 overflow-y-auto pr-1">
          {[...daily].reverse().map((d) => {
            const pct = maxDailyMs > 0 ? Math.max(d.onlineMs > 0 ? 3 : 0, Math.round((d.onlineMs / maxDailyMs) * 100)) : 0;
            return (
              <div key={d.date} className="flex items-center gap-2 text-xs">
                <span className="w-12 shrink-0 font-mono text-zinc-400" title={d.date}>
                  {d.label}
                </span>
                <div className="h-2.5 flex-1 overflow-hidden rounded bg-zinc-800/80">
                  {pct > 0 && (
                    <div
                      className="h-full rounded bg-emerald-400/80 transition-all"
                      style={{ width: `${pct}%` }}
                    />
                  )}
                </div>
                <span className="w-24 shrink-0 text-right font-mono text-zinc-300">
                  {formatDurationMs(d.onlineMs)}
                </span>
              </div>
            );
          })}
        </div>
      </div>

      {/* 上下线时段流水 */}
      <div>
        <h4 className="mb-2 text-xs font-medium text-zinc-300">
          上下线时段记录（{sessions.length} 段）
        </h4>
        {sessions.length === 0 ? (
          <p className="text-xs text-zinc-500">该时间窗口内暂无在线时段记录。</p>
        ) : (
          <div className="max-h-60 overflow-y-auto rounded-md border border-zinc-800">
            <table className="w-full text-left text-xs">
              <thead className="sticky top-0 bg-zinc-900 text-[11px] text-zinc-500">
                <tr>
                  <th className="px-2.5 py-1.5 font-medium">上线时间</th>
                  <th className="px-2.5 py-1.5 font-medium">下线时间</th>
                  <th className="px-2.5 py-1.5 text-right font-medium">持续时长</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-zinc-800/70">
                {sessions.map((s) => (
                  <tr key={s.id} className="hover:bg-zinc-900/40">
                    <td className="px-2.5 py-1.5 font-mono text-zinc-300" title={formatDateTime(s.startedAt)}>
                      {formatShortDateTime(s.startedAt)}
                    </td>
                    <td className="px-2.5 py-1.5 font-mono">
                      {s.active ? (
                        <span className="inline-flex items-center gap-1 rounded border border-emerald-800 bg-emerald-950/60 px-1.5 py-0.5 text-[10px] text-emerald-300">
                          在线中
                        </span>
                      ) : (
                        <span className="text-zinc-400" title={formatDateTime(s.endedAt)}>
                          {formatShortDateTime(s.endedAt)}
                        </span>
                      )}
                    </td>
                    <td className="px-2.5 py-1.5 text-right font-mono text-zinc-200">
                      {formatDurationMs(s.durationMs)}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>
    </div>
  );
}
