// 会话工作台顶部多维视角切换器（面向 100+ 人、数十个多级部门与未绑定设备）：
// 1) 一级分段：[我的] | [团队 / 设备]（默认聚焦「我的」保持个人视图清爽）
// 2) 团队模式下提供可搜索级联浮层选择器：部门多级树 / 成员 / 未绑定设备 / 协作项目 + 最近查看
// 3) 选中部门后自动出现紧凑的「部门内成员/设备快筛条」，一键收窄到单人纯文件夹树。

import { useEffect, useMemo, useRef, useState } from "react";
import type { ScopeDepartment, TranscriptScopes } from "../types";
import {
  UNASSIGNED_DEPT_ID,
  buildDepartmentChildrenMap,
  collectSubtreeIds,
} from "../lib/departments";
import {
  describeTeamScopeTarget,
  loadRecentScopes,
  pushRecentScope,
  type RecentScopeEntry,
  type SessionScopeState,
} from "../lib/session-scope";

type PickerTab = "departments" | "users" | "devices" | "projects";

export default function ScopePicker({
  scopes,
  state,
  onChange,
}: {
  scopes: TranscriptScopes;
  state: SessionScopeState;
  onChange: (next: SessionScopeState) => void;
}) {
  const [open, setOpen] = useState(false);
  const [tab, setTab] = useState<PickerTab>("departments");
  const [search, setSearch] = useState("");
  const [collapsedDepts, setCollapsedDepts] = useState<Set<string>>(new Set());
  const [recent, setRecent] = useState<RecentScopeEntry[]>(() => loadRecentScopes());
  const wrapRef = useRef<HTMLDivElement | null>(null);
  const inputRef = useRef<HTMLInputElement | null>(null);

  // 打开浮层时自动聚焦搜索框，并监听外部点击与 Esc 关闭
  useEffect(() => {
    if (!open) return;
    const t = setTimeout(() => inputRef.current?.focus(), 0);
    function onPointerDown(e: PointerEvent) {
      if (wrapRef.current && !wrapRef.current.contains(e.target as Node)) {
        setOpen(false);
      }
    }
    function onKeyDown(e: KeyboardEvent) {
      if (e.key === "Escape") setOpen(false);
    }
    window.addEventListener("pointerdown", onPointerDown, true);
    window.addEventListener("keydown", onKeyDown);
    return () => {
      clearTimeout(t);
      window.removeEventListener("pointerdown", onPointerDown, true);
      window.removeEventListener("keydown", onKeyDown);
    };
  }, [open]);

  // 没有部门数据时默认切到「成员」页签，体验更直接
  useEffect(() => {
    if (open && scopes.departments.length === 0 && tab === "departments") {
      setTab(scopes.users.length > 0 ? "users" : "devices");
    }
  }, [open, scopes.departments.length, scopes.users.length, tab]);

  const deptChildren = useMemo(
    () => buildDepartmentChildrenMap(scopes.departments),
    [scopes.departments],
  );

  // 选定某个部门（含未分配）后，计算该部门子树内的可见成员与未绑定设备供快筛条使用
  const deptMembersAndDevices = useMemo(() => {
    if (state.mode !== "team" || !state.department) return null;
    if (state.department === UNASSIGNED_DEPT_ID) {
      return {
        users: scopes.users.filter((u) => !u.departmentId),
        devices: scopes.unboundDevices.filter((d) => !d.departmentId),
      };
    }
    const sub = collectSubtreeIds(scopes.departments, state.department);
    return {
      users: scopes.users.filter((u) => u.departmentId && sub.has(u.departmentId)),
      devices: scopes.unboundDevices.filter((d) => d.departmentId && sub.has(d.departmentId)),
    };
  }, [state.mode, state.department, scopes.departments, scopes.users, scopes.unboundDevices]);

  function pickScope(next: SessionScopeState, recentKey?: string, recentLabel?: string) {
    setOpen(false);
    setSearch("");
    onChange(next);
    if (recentKey && recentLabel) {
      setRecent(pushRecentScope({ key: recentKey, label: recentLabel, state: next }));
    }
  }

  function toggleDeptCollapse(id: string) {
    setCollapsedDepts((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }

  const kw = search.trim().toLowerCase();
  const visibleDepts = useMemo(() => {
    if (kw) {
      return scopes.departments.filter(
        (d) => d.name.toLowerCase().includes(kw) || d.path.toLowerCase().includes(kw),
      );
    }
    const out: ScopeDepartment[] = [];
    const walk = (parentKey: string) => {
      for (const n of deptChildren.get(parentKey) ?? []) {
        out.push(n);
        if (!collapsedDepts.has(n.id)) walk(n.id);
      }
    };
    walk("");
    return out;
  }, [scopes.departments, deptChildren, collapsedDepts, kw]);

  const matchedUsers = useMemo(() => {
    if (!kw) return scopes.users;
    return scopes.users.filter(
      (u) =>
        u.username.toLowerCase().includes(kw) ||
        u.displayName.toLowerCase().includes(kw) ||
        (u.departmentPath ?? "").toLowerCase().includes(kw),
    );
  }, [scopes.users, kw]);

  const matchedDevices = useMemo(() => {
    if (!kw) return scopes.unboundDevices;
    return scopes.unboundDevices.filter(
      (d) =>
        d.name.toLowerCase().includes(kw) ||
        d.platform.toLowerCase().includes(kw) ||
        (d.departmentPath ?? "").toLowerCase().includes(kw),
    );
  }, [scopes.unboundDevices, kw]);

  const matchedProjects = useMemo(() => {
    if (!kw) return scopes.projects;
    return scopes.projects.filter((p) => p.name.toLowerCase().includes(kw));
  }, [scopes.projects, kw]);

  const targetDesc = describeTeamScopeTarget(state, scopes);

  return (
    <div ref={wrapRef} className="relative mb-2 space-y-1.5">
      {/* 一级视角切换：我的 vs 团队/设备 */}
      <div className="grid grid-cols-2 gap-1 rounded-lg border border-zinc-800 bg-zinc-950/70 p-0.5">
        <button
          type="button"
          onClick={() => onChange({ mode: "mine" })}
          className={`flex items-center justify-center gap-1 rounded-md px-2 py-1 text-xs font-medium transition-colors ${
            state.mode === "mine"
              ? "bg-zinc-100 text-zinc-900"
              : "text-zinc-400 hover:text-zinc-200"
          }`}
        >
          <span>我的</span>
          <span
            className={`text-[10px] ${
              state.mode === "mine" ? "text-zinc-600" : "text-zinc-500"
            }`}
          >
            {scopes.mineSessions}
          </span>
        </button>
        <button
          type="button"
          onClick={() => {
            if (state.mode === "mine") onChange({ mode: "team" });
          }}
          className={`flex items-center justify-center gap-1 rounded-md px-2 py-1 text-xs font-medium transition-colors ${
            state.mode === "team"
              ? "bg-zinc-100 text-zinc-900"
              : "text-zinc-400 hover:text-zinc-200"
          }`}
        >
          <span>团队 / 设备</span>
          <span
            className={`text-[10px] ${
              state.mode === "team" ? "text-zinc-600" : "text-zinc-500"
            }`}
          >
            {scopes.totalSessions}
          </span>
        </button>
      </div>

      {/* 团队视角下：可搜索视角选择器按钮 */}
      {state.mode === "team" && (
        <div className="flex items-center gap-1">
          <button
            type="button"
            onClick={() => setOpen((v) => !v)}
            className="flex min-w-0 flex-1 items-center justify-between gap-1.5 rounded-md border border-zinc-700/80 bg-zinc-950/80 px-2.5 py-1.5 text-left transition-colors hover:border-zinc-500"
            title={targetDesc.sub ? `${targetDesc.label}（${targetDesc.sub}）` : targetDesc.label}
          >
            <div className="min-w-0 flex-1">
              <div className="truncate text-xs font-medium text-zinc-200">{targetDesc.label}</div>
              {targetDesc.sub && (
                <div className="truncate text-[10px] text-zinc-500">{targetDesc.sub}</div>
              )}
            </div>
            <span className="shrink-0 text-[10px] text-zinc-500">{open ? "▴" : "▾"}</span>
          </button>
          {targetDesc.isFiltered && (
            <button
              type="button"
              onClick={() => onChange({ mode: "team" })}
              title="清除筛选，查看全部可见团队与设备"
              aria-label="清除团队筛选"
              className="shrink-0 rounded-md border border-zinc-800 px-2 py-1.5 text-xs text-zinc-500 hover:border-zinc-600 hover:text-zinc-200"
            >
              ✕
            </button>
          )}
        </div>
      )}

      {/* 选中具体部门后的紧凑「部门内成员/设备快筛」 */}
      {state.mode === "team" &&
        state.department &&
        deptMembersAndDevices &&
        deptMembersAndDevices.users.length + deptMembersAndDevices.devices.length > 1 && (
          <div className="flex flex-wrap items-center gap-1 rounded-md border border-zinc-800/80 bg-zinc-950/50 p-1.5">
            <button
              type="button"
              onClick={() => onChange({ mode: "team", department: state.department })}
              className={`rounded px-1.5 py-0.5 text-[10px] transition-colors ${
                !state.ownerUser && !state.ownerDevice
                  ? "bg-sky-950/80 font-medium text-sky-300 ring-1 ring-sky-800"
                  : "text-zinc-400 hover:bg-zinc-800 hover:text-zinc-200"
              }`}
            >
              全部
            </button>
            {deptMembersAndDevices.users.slice(0, 12).map((u) => {
              const active = state.ownerUser === u.id;
              return (
                <button
                  key={u.id}
                  type="button"
                  onClick={() =>
                    onChange({
                      mode: "team",
                      department: state.department,
                      ownerUser: u.id,
                    })
                  }
                  title={`${u.displayName || u.username} (@${u.username}) · ${u.sessions} 会话`}
                  className={`max-w-28 truncate rounded px-1.5 py-0.5 text-[10px] transition-colors ${
                    active
                      ? "bg-sky-950/80 font-medium text-sky-300 ring-1 ring-sky-800"
                      : "text-zinc-400 hover:bg-zinc-800 hover:text-zinc-200"
                  }`}
                >
                  {u.displayName || `@${u.username}`}
                </button>
              );
            })}
            {deptMembersAndDevices.devices.slice(0, 6).map((d) => {
              const active = state.ownerDevice === d.id;
              return (
                <button
                  key={d.id}
                  type="button"
                  onClick={() =>
                    onChange({
                      mode: "team",
                      department: state.department,
                      ownerDevice: d.id,
                    })
                  }
                  title={`未绑定设备 ${d.name} · ${d.sessions} 会话`}
                  className={`max-w-28 truncate rounded px-1.5 py-0.5 text-[10px] transition-colors ${
                    active
                      ? "bg-amber-950/80 font-medium text-amber-300 ring-1 ring-amber-800"
                      : "text-amber-400/80 hover:bg-zinc-800 hover:text-amber-300"
                  }`}
                >
                  💻 {d.name}
                </button>
              );
            })}
            {deptMembersAndDevices.users.length > 12 && (
              <button
                type="button"
                onClick={() => {
                  setTab("users");
                  setOpen(true);
                }}
                className="rounded px-1.5 py-0.5 text-[10px] text-sky-400 hover:underline"
              >
                +{deptMembersAndDevices.users.length - 12} 人…
              </button>
            )}
          </div>
        )}

      {/* 可搜索级联浮层选择器 */}
      {open && (
        <div className="absolute left-0 right-0 z-40 mt-1 w-80 max-w-[calc(100vw-2rem)] rounded-xl border border-zinc-700/90 bg-zinc-950 p-2.5 shadow-2xl ring-1 ring-black/30">
          <input
            ref={inputRef}
            type="search"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder="搜索部门 / 成员 / 未绑定设备 / 项目…"
            className="mb-2 w-full rounded-md border border-zinc-700 bg-zinc-900 px-2.5 py-1.5 text-xs text-zinc-100 outline-none focus:border-zinc-500"
          />

          {/* 快捷重置 + 最近查看 */}
          {!kw && (
            <div className="mb-2 space-y-1.5">
              <button
                type="button"
                onClick={() => pickScope({ mode: "team" })}
                className={`flex w-full items-center justify-between rounded-md px-2 py-1 text-xs transition-colors ${
                  !targetDesc.isFiltered
                    ? "bg-zinc-800 font-medium text-zinc-100"
                    : "text-zinc-300 hover:bg-zinc-900"
                }`}
              >
                <span>全部可见团队与设备</span>
                <span className="text-[10px] text-zinc-500">{scopes.totalSessions}</span>
              </button>
              {recent.length > 0 && (
                <div>
                  <p className="mb-1 px-1 text-[10px] text-zinc-500">最近查看</p>
                  <div className="flex flex-wrap gap-1">
                    {recent.map((r) => (
                      <button
                        key={r.key}
                        type="button"
                        onClick={() => pickScope(r.state, r.key, r.label)}
                        className="max-w-36 truncate rounded border border-zinc-800 bg-zinc-900 px-2 py-0.5 text-[11px] text-zinc-300 hover:border-zinc-600 hover:text-zinc-100"
                        title={r.label}
                      >
                        {r.label}
                      </button>
                    ))}
                  </div>
                </div>
              )}
            </div>
          )}

          {/* 无搜索词时展示 4 页签 */}
          {!kw && (
            <div className="mb-2 flex gap-1 border-b border-zinc-800 pb-1.5">
              {(
                [
                  ["departments", `部门 (${scopes.departments.length})`],
                  ["users", `成员 (${scopes.users.length})`],
                  ["devices", `未绑定 (${scopes.unboundDevices.length})`],
                  ["projects", `项目 (${scopes.projects.length})`],
                ] as [PickerTab, string][]
              ).map(([k, label]) => (
                <button
                  key={k}
                  type="button"
                  onClick={() => setTab(k)}
                  className={`rounded px-1.5 py-1 text-[11px] transition-colors ${
                    tab === k
                      ? "bg-zinc-800 font-medium text-zinc-100"
                      : "text-zinc-500 hover:text-zinc-300"
                  }`}
                >
                  {label}
                </button>
              ))}
            </div>
          )}

          {/* 列表区：搜索时跨 4 类聚合，平时按当前页签展示 */}
          <div className="max-h-72 space-y-2 overflow-y-auto pr-0.5">
            {(kw || tab === "departments") && (
              <div>
                {kw && visibleDepts.length > 0 && (
                  <p className="mb-1 px-1 text-[10px] font-medium text-zinc-500">部门</p>
                )}
                {!kw && visibleDepts.length === 0 && scopes.unassignedSessions === 0 && (
                  <p className="py-4 text-center text-xs text-zinc-600">
                    尚未配置部门（管理员可在「管理 → 部门」中批量导入）
                  </p>
                )}
                <div className="space-y-0.5">
                  {visibleDepts.map((d) => {
                    const hasKids = (deptChildren.get(d.id)?.length ?? 0) > 0;
                    const isCol = collapsedDepts.has(d.id);
                    const isSelected =
                      state.department === d.id && !state.ownerUser && !state.ownerDevice;
                    return (
                      <div
                        key={d.id}
                        style={{ paddingLeft: kw ? 2 : d.depth * 12 + 2 }}
                        className={`flex items-center gap-1 rounded-md py-1 pr-2 text-xs transition-colors ${
                          isSelected
                            ? "bg-zinc-800 text-zinc-100"
                            : "text-zinc-300 hover:bg-zinc-900"
                        }`}
                      >
                        {!kw && hasKids ? (
                          <button
                            type="button"
                            onClick={(e) => {
                              e.stopPropagation();
                              toggleDeptCollapse(d.id);
                            }}
                            className="flex h-4 w-4 shrink-0 items-center justify-center text-[10px] text-zinc-500 hover:text-zinc-200"
                          >
                            {isCol ? "▸" : "▾"}
                          </button>
                        ) : (
                          <span className="inline-block h-4 w-4 shrink-0 text-center text-[10px] text-zinc-600">
                            ·
                          </span>
                        )}
                        <button
                          type="button"
                          onClick={() =>
                            pickScope(
                              { mode: "team", department: d.id },
                              `dept:${d.id}`,
                              d.name,
                            )
                          }
                          className="flex min-w-0 flex-1 items-center justify-between gap-2 text-left"
                          title={d.path}
                        >
                          <span className="truncate">{kw ? d.path : d.name}</span>
                          <span className="shrink-0 text-[10px] text-zinc-500">
                            {d.sessions}
                          </span>
                        </button>
                      </div>
                    );
                  })}
                  {!kw && scopes.unassignedSessions > 0 && (
                    <button
                      type="button"
                      onClick={() =>
                        pickScope(
                          { mode: "team", department: UNASSIGNED_DEPT_ID },
                          "dept:__unassigned__",
                          "未分配部门",
                        )
                      }
                      className={`mt-1 flex w-full items-center justify-between rounded-md px-2 py-1 text-xs ${
                        state.department === UNASSIGNED_DEPT_ID
                          ? "bg-zinc-800 text-zinc-100"
                          : "text-zinc-400 hover:bg-zinc-900 hover:text-zinc-200"
                      }`}
                    >
                      <span>未分配部门</span>
                      <span className="text-[10px] text-zinc-500">
                        {scopes.unassignedSessions}
                      </span>
                    </button>
                  )}
                </div>
              </div>
            )}

            {(kw || tab === "users") && (
              <div>
                {kw && matchedUsers.length > 0 && (
                  <p className="mb-1 px-1 text-[10px] font-medium text-zinc-500">成员</p>
                )}
                {!kw && matchedUsers.length === 0 && (
                  <p className="py-4 text-center text-xs text-zinc-600">暂无可见成员会话</p>
                )}
                <div className="space-y-0.5">
                  {matchedUsers.map((u) => {
                    const active = state.ownerUser === u.id;
                    const label =
                      u.displayName && u.displayName !== u.username
                        ? `${u.displayName} (@${u.username})`
                        : `@${u.username}`;
                    return (
                      <button
                        key={u.id}
                        type="button"
                        onClick={() =>
                          pickScope(
                            { mode: "team", ownerUser: u.id },
                            `user:${u.id}`,
                            u.displayName || `@${u.username}`,
                          )
                        }
                        className={`flex w-full items-center justify-between gap-2 rounded-md px-2 py-1.5 text-left text-xs transition-colors ${
                          active
                            ? "bg-zinc-800 text-zinc-100"
                            : "text-zinc-300 hover:bg-zinc-900"
                        }`}
                      >
                        <div className="min-w-0 flex-1">
                          <div className="truncate font-medium">{label}</div>
                          {u.departmentPath && (
                            <div className="truncate text-[10px] text-zinc-500">
                              {u.departmentPath}
                            </div>
                          )}
                        </div>
                        <span className="shrink-0 text-[10px] text-zinc-500">{u.sessions}</span>
                      </button>
                    );
                  })}
                </div>
              </div>
            )}

            {(kw || tab === "devices") && (
              <div>
                {kw && matchedDevices.length > 0 && (
                  <p className="mb-1 px-1 text-[10px] font-medium text-zinc-500">未绑定设备</p>
                )}
                {!kw && matchedDevices.length === 0 && (
                  <p className="py-4 text-center text-xs text-zinc-600">暂无可见未绑定设备</p>
                )}
                <div className="space-y-0.5">
                  {matchedDevices.map((d) => {
                    const active = state.ownerDevice === d.id;
                    return (
                      <button
                        key={d.id}
                        type="button"
                        onClick={() =>
                          pickScope(
                            { mode: "team", ownerDevice: d.id },
                            `device:${d.id}`,
                            `💻 ${d.name}`,
                          )
                        }
                        className={`flex w-full items-center justify-between gap-2 rounded-md px-2 py-1.5 text-left text-xs transition-colors ${
                          active
                            ? "bg-zinc-800 text-zinc-100"
                            : "text-zinc-300 hover:bg-zinc-900"
                        }`}
                      >
                        <div className="min-w-0 flex-1">
                          <div className="flex items-center gap-1.5">
                            <span className="truncate font-medium">💻 {d.name}</span>
                            <span className="shrink-0 rounded border border-amber-800/70 bg-amber-950/40 px-1 text-[9px] text-amber-300">
                              未绑定
                            </span>
                          </div>
                          <div className="truncate text-[10px] text-zinc-500">
                            {d.departmentPath || d.platform}
                          </div>
                        </div>
                        <span className="shrink-0 text-[10px] text-zinc-500">{d.sessions}</span>
                      </button>
                    );
                  })}
                </div>
              </div>
            )}

            {(kw || tab === "projects") && (
              <div>
                {kw && matchedProjects.length > 0 && (
                  <p className="mb-1 px-1 text-[10px] font-medium text-zinc-500">协作项目</p>
                )}
                {!kw && matchedProjects.length === 0 && (
                  <p className="py-4 text-center text-xs text-zinc-600">暂无协作项目</p>
                )}
                <div className="space-y-0.5">
                  {matchedProjects.map((p) => {
                    const active = state.project === p.id;
                    return (
                      <button
                        key={p.id}
                        type="button"
                        onClick={() =>
                          pickScope(
                            { mode: "team", project: p.id },
                            `project:${p.id}`,
                            `项目·${p.name}`,
                          )
                        }
                        className={`flex w-full items-center justify-between gap-2 rounded-md px-2 py-1.5 text-left text-xs transition-colors ${
                          active
                            ? "bg-zinc-800 text-zinc-100"
                            : "text-zinc-300 hover:bg-zinc-900"
                        }`}
                      >
                        <span className="truncate">{p.name}</span>
                        <span className="shrink-0 text-[10px] text-zinc-500">{p.sessions}</span>
                      </button>
                    );
                  })}
                </div>
              </div>
            )}

            {kw &&
              visibleDepts.length === 0 &&
              matchedUsers.length === 0 &&
              matchedDevices.length === 0 &&
              matchedProjects.length === 0 && (
                <p className="py-6 text-center text-xs text-zinc-500">没有匹配的部门、成员或设备</p>
              )}
          </div>
        </div>
      )}
    </div>
  );
}
