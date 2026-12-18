// 管理后台「部门」Tab：多级树形部门管理、路径批量快建、部门负责人设置、
// 成员批量划归与未绑定设备预归属。面向 100+ 成员与数十个多级部门场景设计。

import { useEffect, useMemo, useState } from "react";
import type { FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, apiPost, ApiError } from "../api";
import type {
  AdminDevicesOverview,
  AdminUserRow,
  DepartmentNode,
  DepartmentsResponse,
} from "../types";
import {
  UNASSIGNED_DEPT_ID,
  buildDepartmentChildrenMap,
  formatDeptSelectLabel,
  parseBatchPathsInput,
  validMoveParentOptions,
} from "../lib/departments";

function describeDeptError(err: unknown): string {
  if (!(err instanceof ApiError)) {
    return err instanceof Error ? err.message : "操作失败";
  }
  switch (err.code) {
    case "department_name_exists":
      return "同级目录下已存在同名部门";
    case "department_has_children":
      return "该部门下仍有子部门，请先移走或删除子部门";
    case "department_cycle":
      return "不能把部门移动到自身或其子部门下面";
    case "department_too_deep":
      return "部门层级超过上限（最多 16 层）";
    case "bad_request":
      return "部门名称无效（不能为空、不能包含 / 或 \\，且不超过 64 字）";
    case "not_found":
      return "目标部门或用户不存在";
    default:
      return err.describe();
  }
}

const INPUT_CLS =
  "rounded-md border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 text-sm text-zinc-200 outline-none focus:border-zinc-500";
const BTN_CLS =
  "rounded-md border border-zinc-700 px-2.5 py-1.5 text-xs text-zinc-300 transition-colors hover:border-zinc-500 hover:text-zinc-100 disabled:opacity-40";

export default function AdminDepartmentsTab() {
  const qc = useQueryClient();
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [collapsed, setCollapsed] = useState<Set<string>>(new Set());
  const [treeSearch, setTreeSearch] = useState("");
  const [notice, setNotice] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  const [createParentId, setCreateParentId] = useState<string | null | undefined>(undefined);
  const [newDeptName, setNewDeptName] = useState("");
  const [batchOpen, setBatchOpen] = useState(false);
  const [batchText, setBatchText] = useState("");
  const [assignModalOpen, setAssignModalOpen] = useState(false);
  const [managerModalOpen, setManagerModalOpen] = useState(false);
  const [deleteReassignTo, setDeleteReassignTo] = useState<string>(UNASSIGNED_DEPT_ID);

  // 编辑选中部门表单态
  const [editName, setEditName] = useState("");
  const [editParentId, setEditParentId] = useState("");
  const [editSortOrder, setEditSortOrder] = useState("0");

  const deptsQ = useQuery({
    queryKey: ["departments"],
    queryFn: () => api<DepartmentsResponse>("/api/departments"),
  });
  const usersQ = useQuery({
    queryKey: ["admin-users"],
    queryFn: () => api<{ users: AdminUserRow[] }>("/api/admin/users"),
  });
  const devicesQ = useQuery({
    queryKey: ["admin-devices", 7],
    queryFn: () => api<AdminDevicesOverview>("/api/admin/devices?days=7"),
  });

  const departments = deptsQ.data?.departments ?? [];
  const users = usersQ.data?.users ?? [];
  const unboundDevices = useMemo(
    () => (devicesQ.data?.devices ?? []).filter((d) => d.user == null),
    [devicesQ.data],
  );

  const childrenMap = useMemo(() => buildDepartmentChildrenMap(departments), [departments]);
  const selected = useMemo(
    () => departments.find((d) => d.id === selectedId) ?? null,
    [departments, selectedId],
  );

  // 初始默认选中第一个部门
  useEffect(() => {
    if (!selected && departments.length > 0) {
      setSelectedId(departments[0].id);
    }
  }, [selected, departments]);

  // 同步编辑态
  useEffect(() => {
    if (selected) {
      setEditName(selected.name);
      setEditParentId(selected.parentId ?? "");
      setEditSortOrder(String(selected.sortOrder));
      setDeleteReassignTo(selected.parentId ?? UNASSIGNED_DEPT_ID);
    }
  }, [selected?.id, selected?.name, selected?.parentId, selected?.sortOrder]);

  function invalidateAll() {
    void qc.invalidateQueries({ queryKey: ["departments"] });
    void qc.invalidateQueries({ queryKey: ["admin-users"] });
    void qc.invalidateQueries({ queryKey: ["admin-devices"] });
    void qc.invalidateQueries({ queryKey: ["transcript-scopes"] });
  }

  const createMut = useMutation({
    mutationFn: (payload: { parentId: string | null; name: string }) =>
      apiPost<{ department: { id: string } }>("/api/admin/departments", payload),
    onSuccess: (res) => {
      setError(null);
      setNotice("部门已创建");
      setNewDeptName("");
      setCreateParentId(undefined);
      setSelectedId(res.department.id);
      invalidateAll();
    },
    onError: (err) => {
      setNotice(null);
      setError(describeDeptError(err));
    },
  });

  const batchCreateMut = useMutation({
    mutationFn: (paths: string[]) =>
      apiPost<{ created: number }>("/api/admin/departments/batch-paths", { paths }),
    onSuccess: (res) => {
      setError(null);
      setNotice(`批量建树完成，新建 ${res.created} 个部门节点`);
      setBatchText("");
      setBatchOpen(false);
      invalidateAll();
    },
    onError: (err) => {
      setNotice(null);
      setError(describeDeptError(err));
    },
  });

  const updateMut = useMutation({
    mutationFn: (payload: {
      id: string;
      name: string;
      parentId: string | null;
      sortOrder: number;
    }) =>
      api(`/api/admin/departments/${payload.id}`, {
        method: "PATCH",
        body: JSON.stringify({
          name: payload.name,
          parentId: payload.parentId,
          sortOrder: payload.sortOrder,
        }),
      }),
    onSuccess: () => {
      setError(null);
      setNotice("部门信息已保存");
      invalidateAll();
    },
    onError: (err) => {
      setNotice(null);
      setError(describeDeptError(err));
    },
  });

  const deleteMut = useMutation({
    mutationFn: ({ id, reassignTo }: { id: string; reassignTo: string }) => {
      const qs = reassignTo ? `?reassignTo=${encodeURIComponent(reassignTo)}` : "";
      return api(`/api/admin/departments/${id}${qs}`, { method: "DELETE" });
    },
    onSuccess: () => {
      setError(null);
      setNotice("部门已删除");
      setSelectedId(null);
      invalidateAll();
    },
    onError: (err) => {
      setNotice(null);
      setError(describeDeptError(err));
    },
  });

  const unassignUserMut = useMutation({
    mutationFn: (userId: string) =>
      api(`/api/admin/users/${userId}/department`, {
        method: "PUT",
        body: JSON.stringify({ departmentId: null }),
      }),
    onSuccess: () => {
      setError(null);
      setNotice("已移出该部门");
      invalidateAll();
    },
    onError: (err) => {
      setNotice(null);
      setError(describeDeptError(err));
    },
  });

  const unassignDeviceMut = useMutation({
    mutationFn: (deviceId: string) =>
      api(`/api/admin/devices/${deviceId}/department`, {
        method: "PUT",
        body: JSON.stringify({ departmentId: null }),
      }),
    onSuccess: () => {
      setError(null);
      setNotice("已清除设备部门归属");
      invalidateAll();
    },
    onError: (err) => {
      setNotice(null);
      setError(describeDeptError(err));
    },
  });

  const directUsers = useMemo(
    () => (selected ? users.filter((u) => u.departmentId === selected.id) : []),
    [users, selected],
  );
  const directUnboundDevices = useMemo(
    () => (selected ? unboundDevices.filter((d) => d.departmentId === selected.id) : []),
    [unboundDevices, selected],
  );
  const unassignedUserCount = useMemo(
    () => users.filter((u) => !u.departmentId).length,
    [users],
  );

  const kw = treeSearch.trim().toLowerCase();
  const visibleNodes = useMemo(() => {
    if (kw) {
      return departments.filter(
        (d) =>
          d.name.toLowerCase().includes(kw) ||
          d.path.toLowerCase().includes(kw) ||
          d.managers.some(
            (m) =>
              m.username.toLowerCase().includes(kw) ||
              m.displayName.toLowerCase().includes(kw),
          ),
      );
    }
    const out: DepartmentNode[] = [];
    const walk = (parentKey: string) => {
      for (const n of childrenMap.get(parentKey) ?? []) {
        out.push(n);
        if (!collapsed.has(n.id)) {
          walk(n.id);
        }
      }
    };
    walk("");
    return out;
  }, [departments, childrenMap, collapsed, kw]);

  function toggleCollapse(id: string) {
    setCollapsed((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }

  function handleSaveDept(e: FormEvent) {
    e.preventDefault();
    if (!selected) return;
    updateMut.mutate({
      id: selected.id,
      name: editName.trim(),
      parentId: editParentId || null,
      sortOrder: Number.parseInt(editSortOrder, 10) || 0,
    });
  }

  function handleCreateSubmit(e: FormEvent) {
    e.preventDefault();
    if (createParentId === undefined) return;
    createMut.mutate({ parentId: createParentId, name: newDeptName.trim() });
  }

  function handleBatchSubmit(e: FormEvent) {
    e.preventDefault();
    const paths = parseBatchPathsInput(batchText);
    if (paths.length === 0) {
      setError("请至少输入一条部门路径");
      return;
    }
    batchCreateMut.mutate(paths);
  }

  if (deptsQ.isLoading) {
    return <p className="py-12 text-center text-sm text-zinc-500">加载组织架构中…</p>;
  }
  if (deptsQ.error) {
    return (
      <p className="py-12 text-center text-sm text-red-400">
        加载失败：{deptsQ.error instanceof Error ? deptsQ.error.message : "未知错误"}
      </p>
    );
  }

  const moveOptions = selected ? validMoveParentOptions(departments, selected.id) : [];
  const selectedHasChildren = selected ? (childrenMap.get(selected.id)?.length ?? 0) > 0 : false;

  return (
    <div className="space-y-4">
      {/* 顶部工具栏 */}
      <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-zinc-800 bg-zinc-900/40 px-4 py-3">
        <div className="flex flex-wrap items-center gap-3 text-xs text-zinc-400">
          <span>
            部门总数：<strong className="text-zinc-100">{departments.length}</strong>
          </span>
          <span>
            成员总数：<strong className="text-zinc-100">{users.length}</strong>
          </span>
          <span>
            未分配部门成员：
            <strong className={unassignedUserCount > 0 ? "text-amber-400" : "text-zinc-200"}>
              {unassignedUserCount}
            </strong>
          </span>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <button
            type="button"
            onClick={() => {
              setCreateParentId(null);
              setNewDeptName("");
            }}
            className="rounded-md bg-zinc-100 px-3 py-1.5 text-xs font-medium text-zinc-900 hover:brightness-110"
          >
            + 新建根部门
          </button>
          <button type="button" onClick={() => setBatchOpen((v) => !v)} className={BTN_CLS}>
            路径批量建树
          </button>
        </div>
      </div>

      {error && (
        <p className="rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-sm text-red-300">
          {error}
        </p>
      )}
      {!error && notice && (
        <p className="rounded-md border border-emerald-900 bg-emerald-950/50 px-3 py-2 text-sm text-emerald-300">
          {notice}
        </p>
      )}

      {/* 快捷新建单个部门行内面板 */}
      {createParentId !== undefined && (
        <form
          onSubmit={handleCreateSubmit}
          className="flex flex-wrap items-center gap-2 rounded-xl border border-zinc-700 bg-zinc-900/60 p-3"
        >
          <span className="text-xs text-zinc-400">
            {createParentId === null
              ? "新建一级根部门"
              : `在「${departments.find((d) => d.id === createParentId)?.path ?? ""}」下新建子部门`}
          </span>
          <input
            type="text"
            autoFocus
            value={newDeptName}
            onChange={(e) => setNewDeptName(e.target.value)}
            placeholder="输入部门名称（不含 /）"
            className={`min-w-52 flex-1 ${INPUT_CLS}`}
          />
          <button
            type="submit"
            disabled={!newDeptName.trim() || createMut.isPending}
            className="rounded-md bg-emerald-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-emerald-500 disabled:opacity-40"
          >
            {createMut.isPending ? "创建中…" : "确认创建"}
          </button>
          <button
            type="button"
            onClick={() => setCreateParentId(undefined)}
            className={BTN_CLS}
          >
            取消
          </button>
        </form>
      )}

      {/* 路径批量建树面板 */}
      {batchOpen && (
        <form
          onSubmit={handleBatchSubmit}
          className="rounded-xl border border-zinc-700 bg-zinc-900/60 p-4"
        >
          <div className="mb-2 flex items-center justify-between">
            <h3 className="text-sm font-medium text-zinc-100">路径批量建树（支持任意多级）</h3>
            <button
              type="button"
              onClick={() => setBatchOpen(false)}
              className="text-xs text-zinc-500 hover:text-zinc-200"
            >
              收起 ✕
            </button>
          </div>
          <p className="mb-2 text-xs text-zinc-400">
            每行一条路径，用 <code className="text-zinc-200">/</code> 分隔上下级，已存在的部门会自动复用（幂等）：
          </p>
          <textarea
            rows={5}
            value={batchText}
            onChange={(e) => setBatchText(e.target.value)}
            placeholder={"技术中心/支付部/结算组\n技术中心/支付部/风控组\n技术中心/AI平台部\n产品中心/增长部"}
            className="w-full rounded-md border border-zinc-700 bg-zinc-950 p-2.5 font-mono text-xs text-zinc-200 outline-none focus:border-zinc-500"
          />
          <div className="mt-2 flex justify-end gap-2">
            <button type="button" onClick={() => setBatchOpen(false)} className={BTN_CLS}>
              取消
            </button>
            <button
              type="submit"
              disabled={batchCreateMut.isPending || !batchText.trim()}
              className="rounded-md bg-emerald-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-emerald-500 disabled:opacity-40"
            >
              {batchCreateMut.isPending ? "创建中…" : "批量导入部门树"}
            </button>
          </div>
        </form>
      )}

      {/* 左右主工作区：左侧多级树 + 右侧详情管理 */}
      <div className="grid gap-4 lg:grid-cols-[320px_minmax(0,1fr)]">
        {/* 左侧多级部门树 */}
        <div className="rounded-xl border border-zinc-800 bg-zinc-900/40 p-3">
          <input
            type="search"
            value={treeSearch}
            onChange={(e) => setTreeSearch(e.target.value)}
            placeholder="搜索部门 / 负责人…"
            className={`mb-2 w-full ${INPUT_CLS} text-xs`}
          />

          {departments.length === 0 ? (
            <div className="rounded-lg border border-dashed border-zinc-800 py-10 text-center text-xs text-zinc-500">
              <p>还没有建立组织部门</p>
              <p className="mt-1 text-zinc-600">点击上方「路径批量建树」可一次导入多级部门</p>
            </div>
          ) : visibleNodes.length === 0 ? (
            <p className="py-8 text-center text-xs text-zinc-500">没有匹配的部门</p>
          ) : (
            <div className="max-h-[60vh] space-y-0.5 overflow-y-auto pr-1">
              {visibleNodes.map((n) => {
                const hasChildren = (childrenMap.get(n.id)?.length ?? 0) > 0;
                const isCollapsed = collapsed.has(n.id);
                const active = selected?.id === n.id;
                return (
                  <div
                    key={n.id}
                    style={{ paddingLeft: kw ? 4 : n.depth * 14 + 4 }}
                    className={`flex items-center gap-1 rounded-md py-1 pr-2 transition-colors ${
                      active
                        ? "bg-zinc-100 text-zinc-900"
                        : "text-zinc-300 hover:bg-zinc-800/60 hover:text-zinc-100"
                    }`}
                  >
                    {!kw && hasChildren ? (
                      <button
                        type="button"
                        onClick={() => toggleCollapse(n.id)}
                        className="flex h-5 w-5 shrink-0 items-center justify-center rounded hover:bg-black/10"
                        aria-label={isCollapsed ? "展开子部门" : "折叠子部门"}
                      >
                        <span className="text-[10px]">{isCollapsed ? "▸" : "▾"}</span>
                      </button>
                    ) : (
                      <span className="inline-block h-5 w-5 shrink-0 text-center text-[10px] opacity-40">
                        ·
                      </span>
                    )}
                    <button
                      type="button"
                      onClick={() => setSelectedId(n.id)}
                      className="flex min-w-0 flex-1 items-center justify-between gap-2 text-left"
                      title={n.path}
                    >
                      <span className="min-w-0 truncate text-xs font-medium">
                        {kw ? n.path : n.name}
                      </span>
                      <span
                        className={`shrink-0 text-[10px] ${
                          active ? "text-zinc-600" : "text-zinc-500"
                        }`}
                      >
                        {n.totalUsers}人
                        {n.totalUnboundDevices > 0 ? ` · ${n.totalUnboundDevices}设` : ""}
                      </span>
                    </button>
                  </div>
                );
              })}
            </div>
          )}
        </div>

        {/* 右侧部门详情 */}
        <div className="min-w-0 space-y-4">
          {!selected ? (
            <div className="rounded-xl border border-dashed border-zinc-800 py-16 text-center text-sm text-zinc-500">
              请在左侧选择一个部门进行配置
            </div>
          ) : (
            <>
              {/* 基本信息 + 调整上级 */}
              <form
                onSubmit={handleSaveDept}
                className="rounded-xl border border-zinc-800 bg-zinc-900/40 p-4"
              >
                <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
                  <div>
                    <h2 className="text-base font-semibold text-zinc-100">{selected.name}</h2>
                    <p className="text-xs text-zinc-500">{selected.path}</p>
                  </div>
                  <button
                    type="button"
                    onClick={() => {
                      setCreateParentId(selected.id);
                      setNewDeptName("");
                    }}
                    className={BTN_CLS}
                  >
                    + 新建子部门
                  </button>
                </div>

                <div className="grid gap-3 sm:grid-cols-3">
                  <div>
                    <label className="mb-1 block text-xs text-zinc-500">部门名称</label>
                    <input
                      type="text"
                      value={editName}
                      onChange={(e) => setEditName(e.target.value)}
                      className={`w-full ${INPUT_CLS}`}
                    />
                  </div>
                  <div>
                    <label className="mb-1 block text-xs text-zinc-500">上级部门</label>
                    <select
                      value={editParentId}
                      onChange={(e) => setEditParentId(e.target.value)}
                      className={`w-full ${INPUT_CLS}`}
                    >
                      <option value="">（无 — 设为一级根部门）</option>
                      {moveOptions.map((opt) => (
                        <option key={opt.id} value={opt.id}>
                          {formatDeptSelectLabel(opt)}
                        </option>
                      ))}
                    </select>
                  </div>
                  <div>
                    <label className="mb-1 block text-xs text-zinc-500">排序值（小的在前）</label>
                    <input
                      type="number"
                      value={editSortOrder}
                      onChange={(e) => setEditSortOrder(e.target.value)}
                      className={`w-full ${INPUT_CLS}`}
                    />
                  </div>
                </div>

                <div className="mt-3 flex items-center justify-between gap-2">
                  <span className="text-xs text-zinc-500">
                    直属 {selected.directUsers} 人（含子部门共 {selected.totalUsers} 人）· 未绑定设备{" "}
                    {selected.directUnboundDevices} 台（含子部门共 {selected.totalUnboundDevices} 台）
                  </span>
                  <button
                    type="submit"
                    disabled={!editName.trim() || updateMut.isPending}
                    className="rounded-md bg-zinc-100 px-3 py-1.5 text-xs font-medium text-zinc-900 hover:brightness-110 disabled:opacity-40"
                  >
                    {updateMut.isPending ? "保存中…" : "保存修改"}
                  </button>
                </div>
              </form>

              {/* 部门负责人 */}
              <div className="rounded-xl border border-zinc-800 bg-zinc-900/40 p-4">
                <div className="mb-2 flex items-center justify-between gap-2">
                  <div>
                    <h3 className="text-sm font-medium text-zinc-100">部门负责人</h3>
                    <p className="text-[11px] text-zinc-500">
                      负责人自动拥有本部门及全部子部门会话与统计的只读查看权限（不含站点管理权）。
                    </p>
                  </div>
                  <button
                    type="button"
                    onClick={() => setManagerModalOpen(true)}
                    className={BTN_CLS}
                  >
                    配置负责人
                  </button>
                </div>
                {selected.managers.length === 0 ? (
                  <p className="text-xs text-zinc-600">暂未指定负责人</p>
                ) : (
                  <div className="flex flex-wrap gap-1.5">
                    {selected.managers.map((m) => (
                      <span
                        key={m.id}
                        className="rounded border border-sky-800 bg-sky-950/50 px-2 py-0.5 text-xs text-sky-300"
                      >
                        {m.displayName || m.username} @{m.username}
                      </span>
                    ))}
                  </div>
                )}
              </div>

              {/* 直属成员 */}
              <div className="rounded-xl border border-zinc-800 bg-zinc-900/40 p-4">
                <div className="mb-3 flex items-center justify-between gap-2">
                  <h3 className="text-sm font-medium text-zinc-100">
                    直属成员 ({directUsers.length})
                  </h3>
                  <button
                    type="button"
                    onClick={() => setAssignModalOpen(true)}
                    className="rounded-md bg-emerald-600 px-2.5 py-1 text-xs font-medium text-white hover:bg-emerald-500"
                  >
                    + 批量移入成员
                  </button>
                </div>
                {directUsers.length === 0 ? (
                  <p className="text-xs text-zinc-600">该部门下暂无直属成员</p>
                ) : (
                  <div className="flex flex-wrap gap-1.5">
                    {directUsers.map((u) => (
                      <span
                        key={u.id}
                        className="inline-flex items-center gap-1.5 rounded border border-zinc-700 bg-zinc-900 px-2 py-1 text-xs text-zinc-200"
                      >
                        <span>
                          {u.displayName || u.username}{" "}
                          <span className="text-zinc-500">@{u.username}</span>
                        </span>
                        <button
                          type="button"
                          onClick={() => unassignUserMut.mutate(u.id)}
                          disabled={unassignUserMut.isPending}
                          title="移出本部门（置为未分配）"
                          className="text-zinc-500 hover:text-red-400"
                        >
                          ✕
                        </button>
                      </span>
                    ))}
                  </div>
                )}
              </div>

              {/* 直属未绑定设备 */}
              <div className="rounded-xl border border-zinc-800 bg-zinc-900/40 p-4">
                <h3 className="mb-2 text-sm font-medium text-zinc-100">
                  预归属未绑定设备 ({directUnboundDevices.length})
                </h3>
                {directUnboundDevices.length === 0 ? (
                  <p className="text-xs text-zinc-600">
                    暂无未绑定设备归属此部门（可在「客户端」Tab 为未绑定设备指派部门）
                  </p>
                ) : (
                  <div className="flex flex-wrap gap-1.5">
                    {directUnboundDevices.map((dev) => (
                      <span
                        key={dev.id}
                        className="inline-flex items-center gap-1.5 rounded border border-amber-800/70 bg-amber-950/30 px-2 py-1 text-xs text-amber-200"
                      >
                        <span>
                          💻 {dev.name} ({dev.platform})
                        </span>
                        <button
                          type="button"
                          onClick={() => unassignDeviceMut.mutate(dev.id)}
                          disabled={unassignDeviceMut.isPending}
                          title="取消该设备的部门预归属"
                          className="text-zinc-500 hover:text-red-400"
                        >
                          ✕
                        </button>
                      </span>
                    ))}
                  </div>
                )}
              </div>

              {/* 危险区：删除部门 */}
              <div className="rounded-xl border border-red-900/50 bg-red-950/10 p-4">
                <h3 className="text-sm font-medium text-red-300">删除此部门</h3>
                {selectedHasChildren ? (
                  <p className="mt-1 text-xs text-zinc-400">
                    当前部门存在子部门，需先移除或迁移其所有子部门后才可删除。
                  </p>
                ) : (
                  <div className="mt-2 flex flex-wrap items-center gap-2">
                    <span className="text-xs text-zinc-400">原直属成员与设备迁移至：</span>
                    <select
                      value={deleteReassignTo}
                      onChange={(e) => setDeleteReassignTo(e.target.value)}
                      className={`${INPUT_CLS} text-xs`}
                    >
                      <option value={UNASSIGNED_DEPT_ID}>置为未分配</option>
                      {departments
                        .filter((d) => d.id !== selected.id)
                        .map((d) => (
                          <option key={d.id} value={d.id}>
                            {d.path}
                          </option>
                        ))}
                    </select>
                    <button
                      type="button"
                      disabled={deleteMut.isPending}
                      onClick={() => {
                        if (
                          !window.confirm(
                            `确定删除部门「${selected.path}」？其成员与设备将按所选目标迁移。`,
                          )
                        ) {
                          return;
                        }
                        deleteMut.mutate({ id: selected.id, reassignTo: deleteReassignTo });
                      }}
                      className="rounded-md border border-red-800 bg-red-950/50 px-3 py-1.5 text-xs text-red-300 hover:border-red-600 disabled:opacity-40"
                    >
                      {deleteMut.isPending ? "删除中…" : "确认删除部门"}
                    </button>
                  </div>
                )}
              </div>
            </>
          )}
        </div>
      </div>

      {/* 批量分配成员弹窗 */}
      {assignModalOpen && selected && (
        <BatchAssignUsersModal
          dept={selected}
          users={users}
          onClose={() => setAssignModalOpen(false)}
          onSaved={(count) => {
            setAssignModalOpen(false);
            setError(null);
            setNotice(`已将 ${count} 位成员划归到「${selected.name}」`);
            invalidateAll();
          }}
        />
      )}

      {/* 部门负责人配置弹窗 */}
      {managerModalOpen && selected && (
        <DepartmentManagersModal
          dept={selected}
          users={users}
          onClose={() => setManagerModalOpen(false)}
          onSaved={() => {
            setManagerModalOpen(false);
            setError(null);
            setNotice(`已更新「${selected.name}」部门负责人`);
            invalidateAll();
          }}
        />
      )}
    </div>
  );
}

function BatchAssignUsersModal({
  dept,
  users,
  onClose,
  onSaved,
}: {
  dept: DepartmentNode;
  users: AdminUserRow[];
  onClose: () => void;
  onSaved: (count: number) => void;
}) {
  const [search, setSearch] = useState("");
  const [onlyUnassigned, setOnlyUnassigned] = useState(true);
  const [picked, setPicked] = useState<Set<string>>(new Set());
  const [err, setErr] = useState<string | null>(null);

  const candidates = useMemo(() => {
    const kw = search.trim().toLowerCase();
    return users.filter((u) => {
      if (u.departmentId === dept.id) return false;
      if (onlyUnassigned && u.departmentId) return false;
      if (!kw) return true;
      return (
        u.username.toLowerCase().includes(kw) ||
        u.displayName.toLowerCase().includes(kw) ||
        (u.departmentPath ?? "").toLowerCase().includes(kw)
      );
    });
  }, [users, dept.id, onlyUnassigned, search]);

  const mut = useMutation({
    mutationFn: () =>
      apiPost<{ updated: number }>("/api/admin/users/batch-department", {
        userIds: [...picked],
        departmentId: dept.id,
      }),
    onSuccess: (res) => onSaved(res.updated),
    onError: (e) => setErr(describeDeptError(e)),
  });

  function toggle(id: string) {
    setPicked((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-4"
      onClick={(e) => {
        if (e.target === e.currentTarget && !mut.isPending) onClose();
      }}
    >
      <div className="max-h-[85vh] w-full max-w-xl overflow-y-auto rounded-lg border border-zinc-800 bg-zinc-950 p-5">
        <div className="mb-3 flex items-center justify-between">
          <h3 className="text-base font-medium text-zinc-100">批量移入成员 → {dept.name}</h3>
          <button type="button" onClick={onClose} className="text-zinc-500 hover:text-zinc-200">
            ✕
          </button>
        </div>

        <div className="mb-3 flex flex-wrap items-center gap-2">
          <input
            type="search"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder="搜索用户名 / 姓名 / 原部门…"
            className={`min-w-44 flex-1 ${INPUT_CLS} text-xs`}
          />
          <label className="flex items-center gap-1.5 text-xs text-zinc-300">
            <input
              type="checkbox"
              checked={onlyUnassigned}
              onChange={(e) => setOnlyUnassigned(e.target.checked)}
              className="h-3.5 w-3.5 accent-zinc-100"
            />
            仅看未分配部门
          </label>
          <button
            type="button"
            onClick={() => setPicked(new Set(candidates.map((u) => u.id)))}
            className={BTN_CLS}
          >
            全选当前 ({candidates.length})
          </button>
        </div>

        <div className="max-h-72 overflow-y-auto rounded-md border border-zinc-800">
          {candidates.length === 0 ? (
            <p className="py-8 text-center text-xs text-zinc-500">没有符合条件的候选成员</p>
          ) : (
            candidates.map((u) => (
              <label
                key={u.id}
                className="flex items-center gap-2 border-b border-zinc-800/60 px-3 py-2 text-xs last:border-b-0 hover:bg-zinc-900/60"
              >
                <input
                  type="checkbox"
                  checked={picked.has(u.id)}
                  onChange={() => toggle(u.id)}
                  className="h-4 w-4 accent-zinc-100"
                />
                <span className="font-medium text-zinc-200">{u.displayName || u.username}</span>
                <span className="text-zinc-500">@{u.username}</span>
                <span className="ml-auto truncate text-[11px] text-zinc-500">
                  {u.departmentPath || "未分配"}
                </span>
              </label>
            ))
          )}
        </div>

        {err && (
          <p className="mt-3 rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-xs text-red-300">
            {err}
          </p>
        )}

        <div className="mt-4 flex items-center justify-end gap-2">
          <button type="button" onClick={onClose} className={BTN_CLS}>
            取消
          </button>
          <button
            type="button"
            disabled={picked.size === 0 || mut.isPending}
            onClick={() => mut.mutate()}
            className="rounded-md bg-emerald-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-emerald-500 disabled:opacity-40"
          >
            {mut.isPending ? "保存中…" : `确认移入 (${picked.size})`}
          </button>
        </div>
      </div>
    </div>
  );
}

function DepartmentManagersModal({
  dept,
  users,
  onClose,
  onSaved,
}: {
  dept: DepartmentNode;
  users: AdminUserRow[];
  onClose: () => void;
  onSaved: () => void;
}) {
  const [search, setSearch] = useState("");
  const [picked, setPicked] = useState<Set<string>>(() => new Set(dept.managers.map((m) => m.id)));
  const [err, setErr] = useState<string | null>(null);

  const filtered = useMemo(() => {
    const kw = search.trim().toLowerCase();
    if (!kw) return users;
    return users.filter(
      (u) =>
        u.username.toLowerCase().includes(kw) ||
        u.displayName.toLowerCase().includes(kw) ||
        (u.departmentPath ?? "").toLowerCase().includes(kw),
    );
  }, [users, search]);

  const mut = useMutation({
    mutationFn: () =>
      api(`/api/admin/departments/${dept.id}/managers`, {
        method: "PUT",
        body: JSON.stringify({ userIds: [...picked] }),
      }),
    onSuccess: () => onSaved(),
    onError: (e) => setErr(describeDeptError(e)),
  });

  function toggle(id: string) {
    setPicked((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-4"
      onClick={(e) => {
        if (e.target === e.currentTarget && !mut.isPending) onClose();
      }}
    >
      <div className="max-h-[85vh] w-full max-w-xl overflow-y-auto rounded-lg border border-zinc-800 bg-zinc-950 p-5">
        <div className="mb-3 flex items-center justify-between">
          <h3 className="text-base font-medium text-zinc-100">配置部门负责人 · {dept.name}</h3>
          <button type="button" onClick={onClose} className="text-zinc-500 hover:text-zinc-200">
            ✕
          </button>
        </div>

        <input
          type="search"
          value={search}
          onChange={(e) => setSearch(e.target.value)}
          placeholder="搜索用户名 / 姓名 / 部门…"
          className={`mb-3 w-full ${INPUT_CLS} text-xs`}
        />

        <div className="max-h-72 overflow-y-auto rounded-md border border-zinc-800">
          {filtered.map((u) => (
            <label
              key={u.id}
              className="flex items-center gap-2 border-b border-zinc-800/60 px-3 py-2 text-xs last:border-b-0 hover:bg-zinc-900/60"
            >
              <input
                type="checkbox"
                checked={picked.has(u.id)}
                onChange={() => toggle(u.id)}
                className="h-4 w-4 accent-zinc-100"
              />
              <span className="font-medium text-zinc-200">{u.displayName || u.username}</span>
              <span className="text-zinc-500">@{u.username}</span>
              <span className="ml-auto truncate text-[11px] text-zinc-500">
                {u.departmentPath || "未分配"}
              </span>
            </label>
          ))}
        </div>

        {err && (
          <p className="mt-3 rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-xs text-red-300">
            {err}
          </p>
        )}

        <div className="mt-4 flex items-center justify-end gap-2">
          <button type="button" onClick={onClose} className={BTN_CLS}>
            取消
          </button>
          <button
            type="button"
            disabled={mut.isPending}
            onClick={() => mut.mutate()}
            className="rounded-md bg-sky-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-sky-500 disabled:opacity-40"
          >
            {mut.isPending ? "保存中…" : `保存负责人 (${picked.size})`}
          </button>
        </div>
      </div>
    </div>
  );
}
