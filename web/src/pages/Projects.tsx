// /projects 项目列表（协作设计 §12.1）：顶部「我负责的进行中任务」，下面是
// 项目卡片（名称、描述、四状态计数、角色徽章、归档标记）+ 新建项目弹层。
// 数据源：GET /api/projects、GET /api/tasks?assignee=me&status=doing、POST /api/projects。

import { useState, type FormEvent, type ReactNode } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate } from "react-router-dom";
import {
  api,
  apiPost,
  ApiError,
  isLoginRequiredError,
  isServerNotConfiguredError,
} from "../api";
import type { ProjectSummary, TaskSummary, ValidationError } from "../types";
import { formatRelativeTime } from "../lib/format";
import TopNav from "../components/TopNav";
import LoginPrompt from "../components/LoginPrompt";
import { STATUS_DOT, STATUS_LABEL, TASK_STATUSES, roleLabel } from "../lib/collab";

function describeCreateError(err: unknown): string {
  if (err instanceof ApiError && err.code === "validation_failed" && Array.isArray(err.detail)) {
    const items = (err.detail as ValidationError[]).map((v) => `${v.field}: ${v.reason}`);
    return items.length > 0 ? items.join("；") : "输入有误";
  }
  return err instanceof ApiError ? `创建失败（${err.code}）` : "创建失败";
}

function RoleBadge({ role }: { role: ProjectSummary["role"] }) {
  const cls =
    role === "admin"
      ? "border-emerald-800 bg-emerald-950/60 text-emerald-300"
      : role === "site_admin"
        ? "border-violet-800 bg-violet-950/60 text-violet-300"
        : "border-zinc-700 bg-zinc-800/60 text-zinc-400";
  return (
    <span className={`shrink-0 rounded border px-1.5 py-0.5 text-[10px] font-medium ${cls}`}>
      {roleLabel(role)}
    </span>
  );
}

export default function Projects() {
  const shouldRetry = (count: number, err: Error) =>
    !isLoginRequiredError(err) && !isServerNotConfiguredError(err) && count < 2;

  const pq = useQuery({
    queryKey: ["projects"],
    queryFn: () => api<{ projects: ProjectSummary[] }>("/api/projects"),
    retry: shouldRetry,
  });

  // 我负责的进行中任务（spec §12.1 顶部条）；列表页不轮询。
  const mineQ = useQuery({
    queryKey: ["tasks", "mine-doing"],
    queryFn: () =>
      api<{ tasks: TaskSummary[] }>("/api/tasks?assignee=me&status=doing"),
    retry: shouldRetry,
  });

  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const [createOpen, setCreateOpen] = useState(false);

  if (isLoginRequiredError(pq.error) || isServerNotConfiguredError(pq.error)) {
    return (
      <div className="mx-auto max-w-4xl px-4 py-6">
        <TopNav />
        <LoginPrompt
          title="登录后查看团队项目"
          description="项目与任务协作需要登录账号；登录后将自动绑定本机设备并归属历史会话。"
        />
      </div>
    );
  }

  const projects = pq.data?.projects ?? [];
  const mine = mineQ.data?.tasks ?? [];

  return (
    <div className="mx-auto max-w-4xl px-4 py-6">
      <TopNav />

      <div className="mb-4 flex items-end justify-between gap-4">
        <h1 className="text-xl font-semibold tracking-tight">项目</h1>
        <button
          onClick={() => setCreateOpen(true)}
          className="rounded-md bg-emerald-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-emerald-500"
        >
          + 新建项目
        </button>
      </div>

      {/* 我负责的进行中任务 */}
      {mine.length > 0 && (
        <div className="mb-4 rounded-xl border border-zinc-800 bg-zinc-900/50 p-3">
          <p className="mb-2 text-[10px] uppercase tracking-wider text-zinc-600">
            我负责的进行中任务（{mine.length}）
          </p>
          <div className="space-y-1">
            {mine.slice(0, 8).map((t) => (
              <Link
                key={t.id}
                to={`/tasks/${t.id}`}
                className="block truncate text-sm text-zinc-300 hover:text-zinc-100"
              >
                <span className="font-mono text-xs text-emerald-400">{t.id}</span>{" "}
                {t.title}
                <span className="text-xs text-zinc-600"> · {t.projectName}</span>
              </Link>
            ))}
          </div>
        </div>
      )}

      {pq.isLoading && <p className="py-16 text-center text-sm text-zinc-500">加载中…</p>}
      {pq.error && (
        <p className="rounded-lg border border-red-900 bg-red-950/50 px-4 py-3 text-sm text-red-300">
          {pq.error instanceof ApiError && pq.error.code === "endpoint_missing"
            ? "服务端版本过旧：缺少项目接口（/api/projects）。请先升级 lumen-server，再刷新。"
            : "项目列表加载失败，请刷新重试。"}
        </p>
      )}

      {!pq.isLoading && !pq.error && projects.length === 0 && (
        <div className="rounded-xl border border-dashed border-zinc-800 py-16 text-center">
          <p className="text-sm text-zinc-400">还没有项目</p>
          <p className="mt-1 text-xs text-zinc-600">
            建一个项目，把成员、仓库和任务放在一起管理
          </p>
        </div>
      )}

      <div className="grid gap-3 sm:grid-cols-2">
        {projects.map((p) => (
          <Link
            key={p.id}
            to={`/projects/${p.id}`}
            className="block rounded-lg border border-zinc-800 bg-zinc-900/50 px-4 py-3 transition-colors hover:border-zinc-600"
          >
            <div className="flex items-center gap-2">
              <span className="truncate text-sm font-medium text-zinc-100">{p.name}</span>
              {p.archivedAt && (
                <span className="shrink-0 rounded border border-amber-800 bg-amber-950/60 px-1.5 py-0.5 text-[10px] text-amber-300">
                  已归档
                </span>
              )}
              <span className="ml-auto shrink-0">
                <RoleBadge role={p.role} />
              </span>
            </div>
            {p.description && (
              <p className="mt-1 line-clamp-2 text-xs text-zinc-500">{p.description}</p>
            )}
            <div className="mt-2 flex items-center gap-3 text-xs">
              {TASK_STATUSES.map((s) => (
                <span key={s} className="flex items-center gap-1 text-zinc-400">
                  <span className={`h-1.5 w-1.5 rounded-full ${STATUS_DOT[s]}`} />
                  {STATUS_LABEL[s]} {p.counts?.[s] ?? 0}
                </span>
              ))}
              <span className="ml-auto text-zinc-600">{formatRelativeTime(p.updatedAt)}</span>
            </div>
          </Link>
        ))}
      </div>

      {createOpen && (
        <CreateProjectDialog
          onClose={() => setCreateOpen(false)}
          onCreated={(id) => {
            setCreateOpen(false);
            queryClient.invalidateQueries({ queryKey: ["projects"] });
            navigate(`/projects/${id}`);
          }}
        />
      )}
    </div>
  );
}

function Field({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div>
      <label className="mb-1 block text-xs text-zinc-500">{label}</label>
      {children}
    </div>
  );
}

const inputCls =
  "w-full rounded-md border border-zinc-800 bg-zinc-900 px-3 py-2 text-sm text-zinc-200 outline-none focus:border-zinc-500";

function CreateProjectDialog({
  onClose,
  onCreated,
}: {
  onClose: () => void;
  onCreated: (id: string) => void;
}) {
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [goal, setGoal] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const mut = useMutation({
    mutationFn: (payload: { name: string; description?: string; goal?: string }) =>
      apiPost<ProjectSummary>("/api/projects", payload),
  });

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!name.trim()) {
      setError("名称：不能为空");
      return;
    }
    setBusy(true);
    setError(null);
    try {
      const pr = await mut.mutateAsync({
        name: name.trim(),
        ...(description.trim() ? { description: description.trim() } : {}),
        ...(goal.trim() ? { goal: goal.trim() } : {}),
      });
      onCreated(pr.id);
    } catch (err) {
      setError(describeCreateError(err));
      setBusy(false);
    }
  }

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-4"
      onClick={(e) => {
        if (e.target === e.currentTarget && !busy) onClose();
      }}
    >
      <form
        onSubmit={submit}
        className="w-full max-w-md rounded-lg border border-zinc-800 bg-zinc-950 p-5"
      >
        <div className="mb-3 flex items-center justify-between">
          <h3 className="text-base font-medium text-zinc-100">新建项目</h3>
          <button
            type="button"
            onClick={onClose}
            disabled={busy}
            className="text-zinc-500 hover:text-zinc-300 disabled:opacity-40"
          >
            ✕
          </button>
        </div>
        {error && (
          <p className="mb-3 rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-sm text-red-300">
            {error}
          </p>
        )}
        <div className="space-y-3">
          <Field label="名称（必填）">
            <input
              value={name}
              onChange={(e) => setName(e.target.value)}
              autoFocus
              className={inputCls}
            />
          </Field>
          <Field label="说明">
            <textarea
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              rows={2}
              className={inputCls}
            />
          </Field>
          <Field label="项目目标（一句话；会写进给 agent 的任务简报）">
            <textarea
              value={goal}
              onChange={(e) => setGoal(e.target.value)}
              rows={2}
              className={inputCls}
            />
          </Field>
        </div>
        <p className="mt-2 text-xs text-zinc-600">创建后你自动成为这个项目的管理员。</p>
        <div className="mt-4 flex justify-end gap-2">
          <button
            type="button"
            onClick={onClose}
            disabled={busy}
            className="rounded-md border border-zinc-700 px-3 py-1.5 text-sm text-zinc-300 hover:border-zinc-500 hover:text-zinc-100 disabled:opacity-40"
          >
            取消
          </button>
          <button
            type="submit"
            disabled={busy}
            className="rounded-md bg-emerald-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-emerald-500 disabled:opacity-40"
          >
            {busy ? "创建中…" : "创建"}
          </button>
        </div>
      </form>
    </div>
  );
}
