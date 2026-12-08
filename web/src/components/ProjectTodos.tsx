import { useState, type FormEvent } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api, apiPost, ApiError } from "../api";
import type { Project, TaskPriority, Todo, TodoStatus, TodoUpdateInput } from "../types";
import {
  PRIORITIES,
  PRIORITY_LABEL,
  TODO_STATUSES,
  TODO_STATUS_BADGE,
  TODO_STATUS_LABEL,
} from "../lib/collab";
import { fromDateInputValue, formatDate, toDateInputValue } from "../lib/format";
import { Avatar, PriorityPill } from "./Pill";

const inputCls =
  "w-full rounded-md border border-zinc-800 bg-zinc-900 px-2.5 py-1.5 text-sm text-zinc-200 outline-none focus:border-zinc-500";
const btnCls =
  "rounded-md border border-zinc-700 px-2.5 py-1 text-xs text-zinc-300 transition-colors hover:border-zinc-500 hover:text-zinc-100 disabled:cursor-not-allowed disabled:opacity-40";
const primaryBtn =
  "rounded-md bg-emerald-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-emerald-500 disabled:cursor-not-allowed disabled:opacity-40";

function errorText(err: unknown): string {
  if (!(err instanceof ApiError)) return err instanceof Error ? err.message : "操作失败";
  if (err.code === "read_only") return "项目已归档，不能修改计划";
  if (err.code === "validation_failed" && Array.isArray(err.detail)) {
    return (err.detail as { field: string; reason: string }[])
      .map((item) => `${item.field}: ${item.reason}`)
      .join("；");
  }
  return err.describe();
}

export default function ProjectTodos({
  project,
  readOnly,
  onChanged,
}: {
  project: Project;
  readOnly: boolean;
  onChanged: () => void;
}) {
  const qc = useQueryClient();
  const q = useQuery({
    queryKey: ["project-todos", project.id],
    queryFn: () => api<{ todos: Todo[] }>(`/api/projects/${project.id}/todos`),
    refetchInterval: 15000,
  });
  const [editing, setEditing] = useState<Todo | "new" | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const todos = q.data?.todos ?? [];

  async function run(fn: () => Promise<unknown>): Promise<boolean> {
    setBusy(true);
    setError(null);
    try {
      await fn();
      await qc.invalidateQueries({ queryKey: ["project-todos", project.id] });
      onChanged();
      return true;
    } catch (err) {
      setError(errorText(err));
      return false;
    } finally {
      setBusy(false);
    }
  }

  function update(todo: Todo, patch: TodoUpdateInput) {
    return run(() =>
      api(`/api/projects/${project.id}/todos/${todo.id}`, {
        method: "PATCH",
        body: JSON.stringify(patch),
      }),
    );
  }

  return (
    <section>
      <div className="mb-3 flex flex-wrap items-center gap-2">
        <div>
          <h2 className="text-sm font-semibold text-zinc-200">项目计划</h2>
          <p className="mt-0.5 text-xs text-zinc-500">
            把目标拆成可分配、可跟踪的工作项；需要 AI 执行时再关联或创建任务。
          </p>
        </div>
        <button
          className={`${primaryBtn} ml-auto`}
          disabled={readOnly || busy}
          onClick={() => setEditing("new")}
        >
          + 新建计划项
        </button>
      </div>
      {error && (
        <p className="mb-3 rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-sm text-red-300">
          {error}
        </p>
      )}
      {q.isLoading && <p className="py-12 text-center text-sm text-zinc-500">加载计划中…</p>}
      {!q.isLoading && todos.length === 0 && (
        <div className="rounded-xl border border-dashed border-zinc-800 py-14 text-center">
          <p className="text-sm text-zinc-400">还没有计划项</p>
          <p className="mt-1 text-xs text-zinc-600">先写清目标、负责人和截止时间，再开始执行。</p>
        </div>
      )}
      <div className="grid gap-3 lg:grid-cols-5">
        {TODO_STATUSES.map((status) => {
          const rows = todos.filter((todo) => todo.status === status);
          return (
            <div key={status} className="min-w-0 rounded-xl border border-zinc-800 bg-zinc-950/60">
              <div className="flex items-center gap-2 border-b border-zinc-800 px-3 py-2">
                <span className={`rounded border px-1.5 py-0.5 text-[10px] ${TODO_STATUS_BADGE[status]}`}>
                  {TODO_STATUS_LABEL[status]}
                </span>
                <span className="text-xs text-zinc-600">{rows.length}</span>
              </div>
              <div className="space-y-2 p-2">
                {rows.map((todo) => (
                  <article
                    key={todo.id}
                    className="rounded-lg border border-zinc-800 bg-zinc-900/80 p-2.5"
                  >
                    <div className="flex items-start gap-2">
                      <button
                        className="min-w-0 flex-1 text-left text-sm font-medium text-zinc-100 hover:text-emerald-300"
                        onClick={() => setEditing(todo)}
                      >
                        {todo.title}
                      </button>
                      <PriorityPill priority={todo.priority} />
                    </div>
                    {todo.description && (
                      <p className="mt-1 line-clamp-2 text-xs text-zinc-500">{todo.description}</p>
                    )}
                    <div className="mt-2 flex flex-wrap items-center gap-1.5">
                      {todo.assignees.map((u) => (
                        <Avatar key={u.id} username={u.username} title={u.displayName || u.username} />
                      ))}
                      {todo.dueAt && (
                        <span className="ml-auto text-[10px] text-zinc-500">
                          截止 {formatDate(todo.dueAt)}
                        </span>
                      )}
                    </div>
                    <div className="mt-2 flex items-center gap-1.5">
                      <select
                        value={todo.status}
                        disabled={readOnly || busy}
                        onChange={(e) =>
                          void update(todo, { status: e.target.value as TodoStatus })
                        }
                        className="min-w-0 flex-1 rounded border border-zinc-800 bg-zinc-950 px-1.5 py-1 text-[11px] text-zinc-300"
                      >
                        {TODO_STATUSES.map((s) => (
                          <option key={s} value={s}>
                            {TODO_STATUS_LABEL[s]}
                          </option>
                        ))}
                      </select>
                      <button
                        disabled={readOnly || busy}
                        onClick={() => {
                          if (window.confirm(`删除计划项「${todo.title}」？`)) {
                            void run(() =>
                              api(`/api/projects/${project.id}/todos/${todo.id}`, {
                                method: "DELETE",
                              }),
                            );
                          }
                        }}
                        className="rounded border border-zinc-800 px-1.5 py-1 text-[11px] text-zinc-500 hover:border-red-900 hover:text-red-300 disabled:opacity-40"
                      >
                        删除
                      </button>
                    </div>
                  </article>
                ))}
                {rows.length === 0 && (
                  <p className="px-2 py-6 text-center text-[11px] text-zinc-700">暂无</p>
                )}
              </div>
            </div>
          );
        })}
      </div>
      {editing && (
        <TodoDialog
          project={project}
          todo={editing === "new" ? null : editing}
          busy={busy}
          onClose={() => setEditing(null)}
          onSave={async (payload) => {
            let ok = false;
            if (editing === "new") {
              ok = await run(() => apiPost(`/api/projects/${project.id}/todos`, payload));
            } else {
              ok = await run(() =>
                api(`/api/projects/${project.id}/todos/${editing.id}`, {
                  method: "PATCH",
                  body: JSON.stringify(payload),
                }),
              );
            }
            if (ok) setEditing(null);
          }}
          error={error}
        />
      )}
    </section>
  );
}

function TodoDialog({
  project,
  todo,
  busy,
  error,
  onClose,
  onSave,
}: {
  project: Project;
  todo: Todo | null;
  busy: boolean;
  error: string | null;
  onClose: () => void;
  onSave: (payload: TodoUpdateInput) => Promise<void>;
}) {
  const [title, setTitle] = useState(todo?.title ?? "");
  const [description, setDescription] = useState(todo?.description ?? "");
  const [status, setStatus] = useState<TodoStatus>(todo?.status ?? "pending");
  const [priority, setPriority] = useState<TaskPriority>(todo?.priority ?? "normal");
  const [due, setDue] = useState(toDateInputValue(todo?.dueAt));
  const [assigneeIds, setAssigneeIds] = useState<string[]>(todo?.assignees.map((u) => u.id) ?? []);
  const [localError, setLocalError] = useState<string | null>(null);

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!title.trim()) {
      setLocalError("标题不能为空");
      return;
    }
    setLocalError(null);
    await onSave({
      title: title.trim(),
      description,
      status,
      priority,
      dueAt: due ? fromDateInputValue(due) : 0,
      assigneeIds,
    });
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
        className="max-h-[90vh] w-full max-w-xl overflow-y-auto rounded-xl border border-zinc-800 bg-zinc-950 p-5"
      >
        <div className="mb-4 flex items-center">
          <h3 className="text-base font-medium text-zinc-100">{todo ? "编辑计划项" : "新建计划项"}</h3>
          <button
            type="button"
            className="ml-auto text-zinc-500 hover:text-zinc-200"
            onClick={onClose}
            disabled={busy}
          >
            ✕
          </button>
        </div>
        {(localError || error) && (
          <p className="mb-3 rounded border border-red-900 bg-red-950/50 px-3 py-2 text-xs text-red-300">
            {localError || error}
          </p>
        )}
        <div className="space-y-3">
          <label className="block text-xs text-zinc-500">
            标题
            <input
              autoFocus
              value={title}
              onChange={(e) => setTitle(e.target.value)}
              className={`${inputCls} mt-1`}
            />
          </label>
          <label className="block text-xs text-zinc-500">
            说明
            <textarea
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              rows={4}
              className={`${inputCls} mt-1`}
            />
          </label>
          <div className="grid gap-3 sm:grid-cols-3">
            <label className="block text-xs text-zinc-500">
              状态
              <select
                value={status}
                onChange={(e) => setStatus(e.target.value as TodoStatus)}
                className={`${inputCls} mt-1`}
              >
                {TODO_STATUSES.map((s) => (
                  <option key={s} value={s}>
                    {TODO_STATUS_LABEL[s]}
                  </option>
                ))}
              </select>
            </label>
            <label className="block text-xs text-zinc-500">
              优先级
              <select
                value={priority}
                onChange={(e) => setPriority(e.target.value as TaskPriority)}
                className={`${inputCls} mt-1`}
              >
                {PRIORITIES.map((p) => (
                  <option key={p} value={p}>
                    {PRIORITY_LABEL[p]}
                  </option>
                ))}
              </select>
            </label>
            <label className="block text-xs text-zinc-500">
              截止日期
              <input
                type="date"
                value={due}
                onChange={(e) => setDue(e.target.value)}
                className={`${inputCls} mt-1`}
              />
            </label>
          </div>
          <div>
            <p className="mb-1 text-xs text-zinc-500">负责人</p>
            <div className="grid gap-1.5 rounded-md border border-zinc-800 bg-zinc-900/50 p-2 sm:grid-cols-2">
              {project.members.map((member) => (
                <label key={member.id} className="flex items-center gap-2 text-xs text-zinc-300">
                  <input
                    type="checkbox"
                    checked={assigneeIds.includes(member.id)}
                    onChange={(e) =>
                      setAssigneeIds((ids) =>
                        e.target.checked
                          ? [...ids, member.id]
                          : ids.filter((id) => id !== member.id),
                      )
                    }
                  />
                  <Avatar username={member.username} size="sm" />
                  <span className="truncate">{member.displayName || member.username}</span>
                </label>
              ))}
            </div>
          </div>
        </div>
        <div className="mt-4 flex justify-end gap-2">
          <button type="button" className={btnCls} onClick={onClose} disabled={busy}>
            取消
          </button>
          <button type="submit" className={primaryBtn} disabled={busy}>
            {busy ? "保存中…" : "保存"}
          </button>
        </div>
      </form>
    </div>
  );
}
