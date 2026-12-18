// /admin 管理后台：用户管理 + 客户端监控 + ACL 权限矩阵 + 查看范围（本地 state 切换 tab）。
// 页面级守卫：me.role !== "admin" 时渲染友好 403 页（服务端仍有 requireAdmin 兜底）。
// 用户 tab 交互（internal/api/admin_handlers.go）：
//   角色内联下拉（PUT role，乐观更新 + 失败回滚）、创建用户（409/400 展示）、
//   行内重置密码小表单（客户端也校验 ≥8）、删除（confirm 后 DELETE，错误码透出）。

import { useEffect, useMemo, useState } from "react";
import type { FormEvent, ReactNode } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useSearchParams } from "react-router-dom";
import {
  api,
  apiPost,
  ApiError,
  fetchMeOptional,
  isLoginRequiredError,
  isServerNotConfiguredError,
} from "../api";
import type {
  AdminUserRow,
  DepartmentNode,
  DepartmentsResponse,
  VisibilityWindowInfo,
} from "../types";
import { parseAdminTab, type AdminTab } from "../lib/devices";
import {
  UNASSIGNED_DEPT_ID,
  collectSubtreeIds,
  formatDeptSelectLabel,
} from "../lib/departments";
import { formatDateTime } from "../lib/format";
import { inShell } from "../shell";
import AclMatrix from "../components/AclMatrix";
import AdminDepartmentsTab from "../components/AdminDepartmentsTab";
import AdminDevicesTab from "../components/AdminDevicesTab";
import TopNav from "../components/TopNav";
import LoginPrompt from "../components/LoginPrompt";

export default function Admin() {
  const [searchParams, setSearchParams] = useSearchParams();
  const tab = parseAdminTab(searchParams.get("tab"));
  const setTab = (next: AdminTab) => {
    setSearchParams(next === "users" ? {} : { tab: next }, { replace: true });
  };
  const me = useQuery({ queryKey: ["me"], queryFn: fetchMeOptional, retry: false });

  if (me.isLoading) {
    return (
      <div className="mx-auto max-w-5xl px-4 py-6">
        <TopNav />
        <p className="py-16 text-center text-sm text-zinc-500">加载中…</p>
      </div>
    );
  }
  if (
    isLoginRequiredError(me.error) ||
    isServerNotConfiguredError(me.error) ||
    (inShell && !me.error && !me.data?.user)
  ) {
    return (
      <div className="mx-auto max-w-5xl px-4 py-6">
        <TopNav />
        <LoginPrompt
          title="登录后访问管理后台"
          description="用户管理、客户端监控与权限矩阵需要管理员账号登录后查看。"
        />
      </div>
    );
  }
  if (me.error) {
    return (
      <div className="mx-auto max-w-5xl px-4 py-6">
        <TopNav />
        <p className="py-16 text-center text-sm text-red-400">
          加载失败：{me.error instanceof Error ? me.error.message : "未知错误"}
        </p>
      </div>
    );
  }
  if (me.data?.user.role !== "admin") {
    return (
      <div className="mx-auto max-w-5xl px-4 py-6">
        <TopNav />
        <div className="py-24 text-center">
          <p className="text-sm text-red-400">无权访问：此页面仅管理员可见</p>
          <Link to="/" className="mt-3 inline-block text-xs text-sky-400 hover:underline">
            ← 返回列表
          </Link>
        </div>
      </div>
    );
  }

  return (
    <div className="mx-auto max-w-5xl px-4 py-6">
      <TopNav />
      <div className="mb-4 flex items-end justify-between gap-4">
        <h1 className="text-xl font-semibold tracking-tight">管理后台</h1>
        <Link to="/" className="text-xs text-zinc-500 hover:text-zinc-300">
          ← 返回列表
        </Link>
      </div>

      <div className="mb-4 flex gap-1 border-b border-zinc-800">
        <TabButton active={tab === "users"} onClick={() => setTab("users")}>
          用户
        </TabButton>
        <TabButton active={tab === "departments"} onClick={() => setTab("departments")}>
          部门
        </TabButton>
        <TabButton active={tab === "devices"} onClick={() => setTab("devices")}>
          客户端
        </TabButton>
        <TabButton active={tab === "acl"} onClick={() => setTab("acl")}>
          权限矩阵
        </TabButton>
        <TabButton active={tab === "window"} onClick={() => setTab("window")}>
          查看范围
        </TabButton>
      </div>

      {tab === "users" ? (
        <UsersTab />
      ) : tab === "departments" ? (
        <AdminDepartmentsTab />
      ) : tab === "devices" ? (
        <AdminDevicesTab />
      ) : tab === "acl" ? (
        <AclMatrix />
      ) : (
        <VisibilityWindowTab />
      )}
    </div>
  );
}

function TabButton({
  active,
  onClick,
  children,
}: {
  active: boolean;
  onClick: () => void;
  children: ReactNode;
}) {
  return (
    <button
      onClick={onClick}
      className={`-mb-px border-b-2 px-3 py-2 text-sm transition-colors ${
        active
          ? "border-zinc-100 font-medium text-zinc-100"
          : "border-transparent text-zinc-500 hover:text-zinc-300"
      }`}
    >
      {children}
    </button>
  );
}

// 把服务端错误码翻成中文文案（未知码原样透出，便于排查）。
function describeActionError(err: unknown): string {
  if (!(err instanceof ApiError)) {
    return err instanceof Error ? err.message : "操作失败";
  }
  switch (err.code) {
    case "cannot_delete_self":
      return "不能删除自己";
    case "last_admin":
      return "无法删除：至少需要保留一名管理员";
    case "conflict":
      return "用户名已存在";
    case "bad_request":
      return "请求无效（密码至少 8 位）";
    case "not_found":
      return "用户不存在（可能已被删除）";
    case "internal":
      return "服务器内部错误";
    default:
      return `操作失败（${err.code}）`;
  }
}

const SELECT_CLS =
  "rounded-md border border-zinc-700 bg-zinc-950 px-2 py-1.5 text-sm text-zinc-300 outline-none focus:border-zinc-500 disabled:opacity-50";

function UsersTab() {
  const qc = useQueryClient();
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [resettingId, setResettingId] = useState<string | null>(null);
  const [deptFilter, setDeptFilter] = useState<string>("");
  const [search, setSearch] = useState<string>("");
  const [selectedIds, setSelectedIds] = useState<Set<string>>(new Set());
  const [batchDeptId, setBatchDeptId] = useState<string>("");

  const q = useQuery({
    queryKey: ["admin-users"],
    queryFn: () => api<{ users: AdminUserRow[] }>("/api/admin/users"),
  });
  const deptsQ = useQuery({
    queryKey: ["departments"],
    queryFn: () => api<DepartmentsResponse>("/api/departments"),
  });
  const departments = deptsQ.data?.departments ?? [];

  // 角色修改：乐观更新 + 失败回滚
  const roleMut = useMutation({
    mutationFn: ({ id, role }: { id: string; role: AdminUserRow["role"] }) =>
      api(`/api/admin/users/${id}/role`, { method: "PUT", body: JSON.stringify({ role }) }),
    onMutate: async ({ id, role }) => {
      await qc.cancelQueries({ queryKey: ["admin-users"] });
      const prev = qc.getQueryData<{ users: AdminUserRow[] }>(["admin-users"]);
      if (prev) {
        qc.setQueryData<{ users: AdminUserRow[] }>(["admin-users"], {
          users: prev.users.map((u) => (u.id === id ? { ...u, role } : u)),
        });
      }
      return { prev };
    },
    onError: (err, _vars, ctx) => {
      if (ctx?.prev) qc.setQueryData(["admin-users"], ctx.prev);
      setNotice(null);
      setError(describeActionError(err));
    },
    onSettled: () => qc.invalidateQueries({ queryKey: ["admin-users"] }),
  });

  const deptMut = useMutation({
    mutationFn: ({ id, departmentId }: { id: string; departmentId: string | null }) =>
      api(`/api/admin/users/${id}/department`, {
        method: "PUT",
        body: JSON.stringify({ departmentId }),
      }),
    onSuccess: () => {
      setError(null);
      setNotice("成员部门已更新");
    },
    onError: (err) => {
      setNotice(null);
      setError(describeActionError(err));
    },
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: ["admin-users"] });
      void qc.invalidateQueries({ queryKey: ["departments"] });
      void qc.invalidateQueries({ queryKey: ["transcript-scopes"] });
    },
  });

  const batchDeptMut = useMutation({
    mutationFn: ({ userIds, departmentId }: { userIds: string[]; departmentId: string | null }) =>
      apiPost<{ updated: number }>("/api/admin/users/batch-department", { userIds, departmentId }),
    onSuccess: (res) => {
      setError(null);
      setNotice(`已批量调整 ${res.updated} 位成员的部门`);
      setSelectedIds(new Set());
    },
    onError: (err) => {
      setNotice(null);
      setError(describeActionError(err));
    },
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: ["admin-users"] });
      void qc.invalidateQueries({ queryKey: ["departments"] });
      void qc.invalidateQueries({ queryKey: ["transcript-scopes"] });
    },
  });

  const deleteMut = useMutation({
    mutationFn: (id: string) => api(`/api/admin/users/${id}`, { method: "DELETE" }),
    onSuccess: () => {
      setError(null);
      setNotice("用户已删除");
    },
    onError: (err) => {
      setNotice(null);
      setError(describeActionError(err));
    },
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: ["admin-users"] });
      void qc.invalidateQueries({ queryKey: ["departments"] });
    },
  });

  const users = q.data?.users ?? [];
  const filteredUsers = useMemo(() => {
    const kw = search.trim().toLowerCase();
    const subtree =
      deptFilter && deptFilter !== UNASSIGNED_DEPT_ID
        ? collectSubtreeIds(departments, deptFilter)
        : null;
    return users.filter((u) => {
      if (deptFilter === UNASSIGNED_DEPT_ID && u.departmentId) return false;
      if (subtree && (!u.departmentId || !subtree.has(u.departmentId))) return false;
      if (!kw) return true;
      return (
        u.username.toLowerCase().includes(kw) ||
        u.displayName.toLowerCase().includes(kw) ||
        (u.departmentPath ?? "").toLowerCase().includes(kw)
      );
    });
  }, [users, departments, deptFilter, search]);

  function onDelete(u: AdminUserRow) {
    if (
      !window.confirm(`确定删除用户「${u.username}」？其会话与仓库权限将被一并移除。`)
    ) {
      return;
    }
    deleteMut.mutate(u.id);
  }

  function toggleSelect(id: string) {
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }

  const allFilteredSelected =
    filteredUsers.length > 0 && filteredUsers.every((u) => selectedIds.has(u.id));

  if (q.isLoading) {
    return <p className="py-16 text-center text-sm text-zinc-500">加载中…</p>;
  }
  if (q.error) {
    return (
      <p className="py-16 text-center text-sm text-red-400">
        加载失败：{q.error instanceof Error ? q.error.message : "未知错误"}
      </p>
    );
  }

  return (
    <div>
      <CreateUserForm
        departments={departments}
        onCreated={() => {
          setError(null);
          setNotice("用户已创建");
        }}
        onError={(msg) => {
          setNotice(null);
          setError(msg);
        }}
      />

      {/* 筛选与批量调部门条 */}
      <div className="mb-3 flex flex-wrap items-center gap-2">
        <input
          type="search"
          value={search}
          onChange={(e) => setSearch(e.target.value)}
          placeholder="搜索用户名 / 姓名 / 部门…"
          className="w-52 rounded-md border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 text-xs text-zinc-200 outline-none focus:border-zinc-500"
        />
        <select
          value={deptFilter}
          onChange={(e) => setDeptFilter(e.target.value)}
          className={`${SELECT_CLS} text-xs`}
        >
          <option value="">全部部门（{users.length} 人）</option>
          <option value={UNASSIGNED_DEPT_ID}>
            未分配部门（{users.filter((u) => !u.departmentId).length} 人）
          </option>
          {departments.map((d) => (
            <option key={d.id} value={d.id}>
              {formatDeptSelectLabel(d)}（{d.totalUsers}）
            </option>
          ))}
        </select>

        {selectedIds.size > 0 && (
          <div className="ml-auto flex flex-wrap items-center gap-2 rounded-md border border-zinc-700 bg-zinc-900 px-2.5 py-1">
            <span className="text-xs text-zinc-300">已选 {selectedIds.size} 人</span>
            <select
              value={batchDeptId}
              onChange={(e) => setBatchDeptId(e.target.value)}
              className="rounded border border-zinc-700 bg-zinc-950 px-2 py-1 text-xs text-zinc-200 outline-none"
            >
              <option value="">设为未分配</option>
              {departments.map((d) => (
                <option key={d.id} value={d.id}>
                  {formatDeptSelectLabel(d)}
                </option>
              ))}
            </select>
            <button
              type="button"
              disabled={batchDeptMut.isPending}
              onClick={() =>
                batchDeptMut.mutate({
                  userIds: [...selectedIds],
                  departmentId: batchDeptId || null,
                })
              }
              className="rounded bg-emerald-600 px-2 py-1 text-xs font-medium text-white hover:bg-emerald-500 disabled:opacity-40"
            >
              {batchDeptMut.isPending ? "调整中…" : "批量调整部门"}
            </button>
          </div>
        )}
      </div>

      {/* 操作结果 / 错误提示 */}
      {error && (
        <p className="mb-3 rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-sm text-red-300">
          {error}
        </p>
      )}
      {!error && notice && (
        <p className="mb-3 rounded-md border border-emerald-900 bg-emerald-950/50 px-3 py-2 text-sm text-emerald-300">
          {notice}
        </p>
      )}

      <div className="overflow-x-auto rounded-xl border border-zinc-800 bg-zinc-900/50">
        <table className="w-full text-left text-sm">
          <thead>
            <tr className="border-b border-zinc-800 text-xs text-zinc-500">
              <th className="w-9 px-3 py-2">
                <input
                  type="checkbox"
                  checked={allFilteredSelected}
                  onChange={(e) => {
                    if (e.target.checked) {
                      setSelectedIds(new Set(filteredUsers.map((u) => u.id)));
                    } else {
                      setSelectedIds(new Set());
                    }
                  }}
                  aria-label="全选当前筛选成员"
                  className="h-3.5 w-3.5 accent-zinc-100"
                />
              </th>
              <th className="px-4 py-2 font-medium">用户名</th>
              <th className="px-4 py-2 font-medium">所属部门</th>
              <th className="px-4 py-2 font-medium">角色</th>
              <th className="px-4 py-2 font-medium">创建时间</th>
              <th className="px-4 py-2 font-medium">操作</th>
            </tr>
          </thead>
          <tbody>
            {filteredUsers.map((u) => (
              <UserRow
                key={u.id}
                user={u}
                departments={departments}
                checked={selectedIds.has(u.id)}
                rolePending={roleMut.isPending && roleMut.variables?.id === u.id}
                deptPending={deptMut.isPending && deptMut.variables?.id === u.id}
                deletePending={deleteMut.isPending && deleteMut.variables === u.id}
                resetting={resettingId === u.id}
                onToggleCheck={() => toggleSelect(u.id)}
                onRoleChange={(role) => roleMut.mutate({ id: u.id, role })}
                onDeptChange={(departmentId) => deptMut.mutate({ id: u.id, departmentId })}
                onResetStart={() => setResettingId(u.id)}
                onDelete={() => onDelete(u)}
              />
            ))}
          </tbody>
        </table>
      </div>

      {filteredUsers.length === 0 && (
        <p className="py-8 text-center text-sm text-zinc-500">
          {users.length === 0 ? "还没有用户" : "当前筛选下没有匹配的用户"}
        </p>
      )}

      {/* 行内重置密码表单（渲染在对应行下方） */}
      {resettingId && (
        <ResetPasswordForm
          user={users.find((u) => u.id === resettingId) ?? null}
          onDone={() => {
            setResettingId(null);
            setError(null);
            setNotice("密码已重置");
          }}
          onCancel={() => setResettingId(null)}
          onError={(msg) => {
            setNotice(null);
            setError(msg);
          }}
        />
      )}
    </div>
  );
}

function UserRow({
  user,
  departments,
  checked,
  rolePending,
  deptPending,
  deletePending,
  resetting,
  onToggleCheck,
  onRoleChange,
  onDeptChange,
  onResetStart,
  onDelete,
}: {
  user: AdminUserRow;
  departments: DepartmentNode[];
  checked: boolean;
  rolePending: boolean;
  deptPending: boolean;
  deletePending: boolean;
  resetting: boolean;
  onToggleCheck: () => void;
  onRoleChange: (role: AdminUserRow["role"]) => void;
  onDeptChange: (departmentId: string | null) => void;
  onResetStart: () => void;
  onDelete: () => void;
}) {
  return (
    <tr className="border-b border-zinc-800 last:border-b-0">
      <td className="px-3 py-2.5">
        <input
          type="checkbox"
          checked={checked}
          onChange={onToggleCheck}
          aria-label={`选择 ${user.username}`}
          className="h-3.5 w-3.5 accent-zinc-100"
        />
      </td>
      <td className="px-4 py-2.5">
        <div className="flex items-center gap-2">
          <span className="font-medium text-zinc-200">{user.username}</span>
          {user.displayName && user.displayName !== user.username && (
            <span className="text-xs text-zinc-500">{user.displayName}</span>
          )}
        </div>
      </td>
      <td className="px-4 py-2.5">
        <select
          value={user.departmentId ?? ""}
          disabled={deptPending}
          onChange={(e) => onDeptChange(e.target.value || null)}
          title={user.departmentPath || "未分配部门"}
          className={`${SELECT_CLS} max-w-52 text-xs`}
          aria-label={`部门：${user.username}`}
        >
          <option value="">未分配</option>
          {departments.map((d) => (
            <option key={d.id} value={d.id}>
              {formatDeptSelectLabel(d)}
            </option>
          ))}
        </select>
      </td>
      <td className="px-4 py-2.5">
        <select
          value={user.role}
          disabled={rolePending}
          onChange={(e) => onRoleChange(e.target.value as AdminUserRow["role"])}
          className={SELECT_CLS}
          aria-label={`角色：${user.username}`}
        >
          <option value="admin">管理员</option>
          <option value="member">成员</option>
        </select>
      </td>
      <td className="px-4 py-2.5 text-zinc-400">{formatDateTime(user.createdAt)}</td>
      <td className="px-4 py-2.5">
        <div className="flex items-center gap-3">
          <button
            onClick={onResetStart}
            disabled={resetting}
            className="text-xs text-zinc-400 hover:text-zinc-100 disabled:opacity-50"
          >
            重置密码
          </button>
          <button
            onClick={onDelete}
            disabled={deletePending}
            className="text-xs text-red-400 hover:text-red-300 disabled:opacity-50"
          >
            {deletePending ? "删除中…" : "删除"}
          </button>
        </div>
      </td>
    </tr>
  );
}

function CreateUserForm({
  departments,
  onCreated,
  onError,
}: {
  departments: DepartmentNode[];
  onCreated: () => void;
  onError: (msg: string) => void;
}) {
  const qc = useQueryClient();
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [departmentId, setDepartmentId] = useState("");
  const [localError, setLocalError] = useState<string | null>(null);

  const mut = useMutation({
    mutationFn: () =>
      api<{ id: string }>("/api/admin/users", {
        method: "POST",
        body: JSON.stringify({
          username,
          password,
          ...(departmentId ? { departmentId } : {}),
        }),
      }),
    onSuccess: () => {
      setUsername("");
      setPassword("");
      setLocalError(null);
      onCreated();
      void qc.invalidateQueries({ queryKey: ["admin-users"] });
      void qc.invalidateQueries({ queryKey: ["departments"] });
    },
    onError: (err) => {
      if (err instanceof ApiError && err.code === "conflict") {
        setLocalError("用户名已存在");
      } else {
        onError(describeActionError(err));
      }
    },
  });

  function submit(e: FormEvent) {
    e.preventDefault();
    if (!username.trim()) {
      setLocalError("用户名不能为空");
      return;
    }
    if (password.length < 8) {
      setLocalError("密码至少 8 位");
      return;
    }
    setLocalError(null);
    mut.mutate();
  }

  return (
    <form
      onSubmit={submit}
      className="mb-4 flex flex-wrap items-end gap-3 rounded-xl border border-zinc-800 bg-zinc-900/50 p-4"
    >
      <div>
        <label htmlFor="new-username" className="mb-1 block text-xs text-zinc-500">
          用户名
        </label>
        <input
          id="new-username"
          autoComplete="off"
          value={username}
          onChange={(e) => setUsername(e.target.value)}
          className="w-40 rounded-md border border-zinc-700 bg-zinc-950 px-3 py-2 text-sm outline-none focus:border-zinc-500"
        />
      </div>
      <div>
        <label htmlFor="new-password" className="mb-1 block text-xs text-zinc-500">
          初始密码
        </label>
        <input
          id="new-password"
          type="password"
          autoComplete="new-password"
          value={password}
          onChange={(e) => setPassword(e.target.value)}
          className="w-44 rounded-md border border-zinc-700 bg-zinc-950 px-3 py-2 text-sm outline-none focus:border-zinc-500"
        />
      </div>
      {departments.length > 0 && (
        <div>
          <label htmlFor="new-dept" className="mb-1 block text-xs text-zinc-500">
            所属部门（可选）
          </label>
          <select
            id="new-dept"
            value={departmentId}
            onChange={(e) => setDepartmentId(e.target.value)}
            className="max-w-52 rounded-md border border-zinc-700 bg-zinc-950 px-2.5 py-2 text-sm text-zinc-300 outline-none focus:border-zinc-500"
          >
            <option value="">暂不分配</option>
            {departments.map((d) => (
              <option key={d.id} value={d.id}>
                {formatDeptSelectLabel(d)}
              </option>
            ))}
          </select>
        </div>
      )}
      <button
        type="submit"
        disabled={mut.isPending}
        className="rounded-md bg-zinc-100 px-3 py-2 text-sm font-medium text-zinc-900 hover:brightness-110 disabled:opacity-50"
      >
        {mut.isPending ? "创建中…" : "创建用户"}
      </button>
      {localError && (
        <p className="w-full text-sm text-red-400">{localError}</p>
      )}
    </form>
  );
}

// 行内重置密码小表单：渲染为表格下方的浮层卡片（避免打断表格布局）。
function ResetPasswordForm({
  user,
  onDone,
  onCancel,
  onError,
}: {
  user: AdminUserRow | null;
  onDone: () => void;
  onCancel: () => void;
  onError: (msg: string) => void;
}) {
  const [password, setPassword] = useState("");
  const [localError, setLocalError] = useState<string | null>(null);

  const mut = useMutation({
    mutationFn: (id: string) =>
      api(`/api/admin/users/${id}/reset-password`, {
        method: "POST",
        body: JSON.stringify({ password }),
      }),
    onSuccess: () => {
      setLocalError(null);
      onDone();
    },
    onError: (err) => {
      onError(describeActionError(err));
    },
  });

  function submit(e: FormEvent) {
    e.preventDefault();
    if (!user) return;
    if (password.length < 8) {
      setLocalError("密码至少 8 位");
      return;
    }
    setLocalError(null);
    mut.mutate(user.id);
  }

  return (
    <div className="mt-3 rounded-xl border border-zinc-700 bg-zinc-900 p-4 shadow-lg">
      <p className="mb-3 text-sm text-zinc-300">
        重置密码：<span className="font-medium">{user?.username}</span>
      </p>
      <form onSubmit={submit} className="flex flex-wrap items-end gap-3">
        <div>
          <label htmlFor="reset-password" className="mb-1 block text-xs text-zinc-500">
            新密码（至少 8 位）
          </label>
          <input
            id="reset-password"
            type="password"
            autoComplete="new-password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            className="w-56 rounded-md border border-zinc-700 bg-zinc-950 px-3 py-2 text-sm outline-none focus:border-zinc-500"
          />
        </div>
        <button
          type="submit"
          disabled={mut.isPending}
          className="rounded-md bg-zinc-100 px-3 py-2 text-sm font-medium text-zinc-900 hover:brightness-110 disabled:opacity-50"
        >
          {mut.isPending ? "保存中…" : "保存"}
        </button>
        <button
          type="button"
          onClick={onCancel}
          className="rounded-md border border-zinc-700 px-3 py-2 text-sm text-zinc-400 hover:text-zinc-200"
        >
          取消
        </button>
      </form>
      {localError && <p className="mt-2 text-sm text-red-400">{localError}</p>}
    </div>
  );
}

// 查看范围 tab：设置查看时间下限（internal/api/visibility_handlers.go）。
// 设置后普通用户只能看到「最后活动」在该时间之后的会话（含自己上传的旧会话）；
// 管理员不受影响；清除 = 全部可见。影响面计数由服务端返回。
function VisibilityWindowTab() {
  const qc = useQueryClient();
  const q = useQuery({
    queryKey: ["visibility-window"],
    queryFn: () => api<VisibilityWindowInfo>("/api/admin/visibility-window"),
  });
  // datetime-local 输入值（本地时间）；null = 服务端数据还没到、不回填。
  const [value, setValue] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);

  useEffect(() => {
    if (value === null && q.data) {
      setValue(q.data.sinceMs ? msToLocalInput(q.data.sinceMs) : "");
    }
  }, [q.data, value]);

  const mut = useMutation({
    mutationFn: (sinceMs: number | null) =>
      api("/api/admin/visibility-window", {
        method: "PUT",
        body: JSON.stringify({ sinceMs }),
      }),
    onSuccess: () => {
      setError(null);
      setNotice("已保存");
      void qc.invalidateQueries({ queryKey: ["visibility-window"] });
      // 成员端的提示条来自 /api/me 的 visibilitySince。
      void qc.invalidateQueries({ queryKey: ["me"] });
    },
    onError: (err) => {
      setNotice(null);
      setError(describeActionError(err));
    },
  });

  function save() {
    if (!value) {
      mut.mutate(null); // 清空输入 = 清除限制
      return;
    }
    const ms = new Date(value).getTime();
    if (!Number.isFinite(ms) || ms < 0) {
      setError("时间无效");
      return;
    }
    mut.mutate(ms);
  }

  const hidden =
    q.data == null ? null : q.data.totalSessions - q.data.visibleSessions;

  return (
    <div className="rounded-xl border border-zinc-800 bg-zinc-900/50 p-4">
      <p className="text-sm font-medium text-zinc-200">查看时间下限</p>
      <p className="mt-1 text-xs leading-5 text-zinc-500">
        设置后，普通用户只能看到「最后活动」在该时间之后的会话——
        <span className="text-amber-300">包括成员自己上传的旧会话</span>；管理员不受影响。
        清除后恢复全部可见。
      </p>

      <div className="mt-3 flex flex-wrap items-center gap-2">
        <input
          type="datetime-local"
          value={value ?? ""}
          onChange={(e) => {
            setValue(e.target.value);
            setError(null);
            setNotice(null);
          }}
          className={SELECT_CLS}
          aria-label="查看时间下限"
        />
        <button
          type="button"
          onClick={save}
          disabled={mut.isPending || value === null}
          className="rounded-md bg-zinc-100 px-3 py-1.5 text-sm font-medium text-zinc-900 hover:brightness-110 disabled:opacity-50"
        >
          {mut.isPending ? "保存中…" : "保存"}
        </button>
        <button
          type="button"
          onClick={() => {
            setValue("");
            mut.mutate(null);
          }}
          disabled={mut.isPending || q.data?.sinceMs == null}
          className="rounded-md border border-zinc-700 px-3 py-1.5 text-sm text-zinc-400 hover:text-zinc-200 disabled:opacity-50"
        >
          清除（全部可见）
        </button>
      </div>

      {q.data && (
        <p className="mt-3 text-xs text-zinc-500">
          {q.data.sinceMs ? (
            <>
              当前设置：仅显示 {formatDateTime(q.data.sinceMs)} 之后活跃的会话——可见{" "}
              {q.data.visibleSessions} / 共 {q.data.totalSessions} 条（隐藏 {hidden} 条）。
            </>
          ) : (
            <>当前未设置：全部 {q.data.totalSessions} 条会话对普通用户可见。</>
          )}
        </p>
      )}

      {error && (
        <p className="mt-3 rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-sm text-red-300">
          {error}
        </p>
      )}
      {!error && notice && (
        <p className="mt-3 rounded-md border border-emerald-900 bg-emerald-950/50 px-3 py-2 text-sm text-emerald-300">
          {notice}
        </p>
      )}
    </div>
  );
}

// unix 毫秒 → datetime-local 输入值（本地时间，分钟精度）。
function msToLocalInput(ms: number): string {
  const d = new Date(ms);
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}
