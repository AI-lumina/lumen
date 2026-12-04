// 新建 / 编辑任务的弹层表单（协作设计 §12.2：标题、正文、验收标准、交付物、
// 优先级、标签、处理人、仓库与分支、开始日期、截止日期；编辑模式多一个状态）。
// 处理人下拉 = 项目成员，仓库下拉 = 项目仓库（服务端还会校验一次）。
// 创建走 POST /api/projects/{id}/tasks，编辑走 PATCH /api/tasks/{id}：
// 编辑时全量提交，assigneeId/repoId/branch 传空串、startAt/dueAt 传 0 即清空。

import { useState, type FormEvent, type ReactNode } from "react";
import { api, ApiError } from "../api";
import type {
  Deliverable,
  ProjectMember,
  RepoRef,
  Task,
  TaskPriority,
  TaskStatus,
  TaskUpdateInput,
  ValidationError,
} from "../types";
import {
  PRIORITIES,
  PRIORITY_LABEL,
  STATUS_LABEL,
  TASK_STATUSES,
} from "../lib/collab";
import { fromDateInputValue, toDateInputValue } from "../lib/format";

const FIELD_LABEL: Record<string, string> = {
  title: "标题",
  body: "正文",
  acceptance: "验收标准",
  deliverables: "交付物",
  labels: "标签",
  assigneeId: "处理人",
  repoId: "仓库",
  branch: "分支",
  startAt: "开始日期",
  dueAt: "截止日期",
  status: "状态",
};

// 把 validation_failed 的 detail 翻成可读列表；其余错误透出。
function describeError(err: unknown): string {
  if (err instanceof ApiError && err.code === "validation_failed" && Array.isArray(err.detail)) {
    const items = (err.detail as ValidationError[]).map(
      (v) => `${FIELD_LABEL[v.field] ?? v.field}：${v.reason}`,
    );
    return items.length > 0 ? items.join("；") : "输入有误";
  }
  if (err instanceof ApiError) {
    if (err.code === "read_only") return "项目已归档，处于只读状态";
    if (err.code === "forbidden") return "没有权限执行这个操作";
    return `操作失败（${err.code}）`;
  }
  return err instanceof Error ? err.message : "操作失败";
}

function Label({ children }: { children: ReactNode }) {
  return <label className="mb-1 block text-xs text-zinc-500">{children}</label>;
}

const inputCls =
  "w-full rounded-md border border-zinc-800 bg-zinc-900 px-3 py-2 text-sm text-zinc-200 outline-none focus:border-zinc-500";

export default function TaskForm({
  projectId,
  members,
  repos,
  initial,
  onClose,
  onSaved,
}: {
  projectId: string;
  members: ProjectMember[];
  repos: RepoRef[];
  initial?: Task | null; // 有 = 编辑模式
  onClose: () => void;
  onSaved: (t: Task) => void;
}) {
  const editing = !!initial;
  const [title, setTitle] = useState(initial?.title ?? "");
  const [body, setBody] = useState(initial?.body ?? "");
  const [acceptance, setAcceptance] = useState(initial?.acceptance ?? "");
  const [deliverables, setDeliverables] = useState<Deliverable[]>(
    initial ? initial.deliverables.map((d) => ({ ...d })) : [],
  );
  const [labelsInput, setLabelsInput] = useState((initial?.labels ?? []).join(", "));
  const [assigneeId, setAssigneeId] = useState(initial?.assignee?.id ?? "");
  const [repoId, setRepoId] = useState(initial?.repo?.id ?? "");
  const [branch, setBranch] = useState(initial?.branch ?? "");
  const [priority, setPriority] = useState<TaskPriority>(initial?.priority ?? "normal");
  const [status, setStatus] = useState<TaskStatus>(initial?.status ?? "todo");
  const [startInput, setStartInput] = useState(toDateInputValue(initial?.startAt));
  const [dueInput, setDueInput] = useState(toDateInputValue(initial?.dueAt));
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  function setDel(i: number, patch: Partial<Deliverable>) {
    setDeliverables((rows) => rows.map((r, k) => (k === i ? { ...r, ...patch } : r)));
  }

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!title.trim()) {
      setError("标题：不能为空");
      return;
    }
    setBusy(true);
    setError(null);
    // 标签：逗号 / 顿号 / 空白分隔，去重去空。
    const labels = labelsInput
      .split(/[,，、\s]+/)
      .map((s) => s.trim())
      .filter((s, i, arr) => s.length > 0 && arr.indexOf(s) === i);

    const payload: TaskUpdateInput = editing
      ? {
          // 编辑：全量提交，空值即清空（wire 约定：缺省不改，空值清空）。
          title: title.trim(),
          body,
          acceptance,
          deliverables: deliverables
            .map((d) => ({ path: d.path.trim(), note: (d.note ?? "").trim() }))
            .filter((d) => d.path.length > 0),
          status,
          priority,
          labels,
          assigneeId,
          repoId,
          branch: branch.trim(),
          startAt: fromDateInputValue(startInput),
          dueAt: fromDateInputValue(dueInput),
        }
      : {
          // 创建：只带非空字段。
          title: title.trim(),
          ...(body.trim() ? { body: body.trim() } : {}),
          ...(acceptance.trim() ? { acceptance: acceptance.trim() } : {}),
          ...(deliverables.some((d) => d.path.trim())
            ? {
                deliverables: deliverables
                  .map((d) => ({ path: d.path.trim(), note: (d.note ?? "").trim() }))
                  .filter((d) => d.path.length > 0),
              }
            : {}),
          ...(status !== "todo" ? { status } : {}),
          ...(priority !== "normal" ? { priority } : {}),
          ...(labels.length > 0 ? { labels } : {}),
          ...(assigneeId ? { assigneeId } : {}),
          ...(repoId ? { repoId } : {}),
          ...(branch.trim() ? { branch: branch.trim() } : {}),
          ...(fromDateInputValue(startInput) ? { startAt: fromDateInputValue(startInput) } : {}),
          ...(fromDateInputValue(dueInput) ? { dueAt: fromDateInputValue(dueInput) } : {}),
        };

    try {
      const out = editing
        ? await api<Task>(`/api/tasks/${initial!.id}`, {
            method: "PATCH",
            body: JSON.stringify(payload),
          })
        : await api<Task>(`/api/projects/${projectId}/tasks`, {
            method: "POST",
            body: JSON.stringify(payload),
          });
      onSaved(out);
    } catch (err) {
      setError(describeError(err));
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
        className="max-h-[90vh] w-full max-w-2xl overflow-y-auto rounded-lg border border-zinc-800 bg-zinc-950 p-5"
      >
        <div className="mb-3 flex items-center justify-between">
          <h3 className="text-base font-medium text-zinc-100">
            {editing ? `编辑任务 ${initial!.id}` : "新建任务"}
          </h3>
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
          <div>
            <Label>标题（必填）</Label>
            <input
              value={title}
              onChange={(e) => setTitle(e.target.value)}
              className={inputCls}
              autoFocus
            />
          </div>

          <div>
            <Label>正文（背景与目标、输入资料的路径、依赖）</Label>
            <textarea
              value={body}
              onChange={(e) => setBody(e.target.value)}
              rows={5}
              className={`${inputCls} font-mono`}
              placeholder="背景与目标、输入资料的路径、依赖…（Markdown）"
            />
          </div>

          <div>
            <Label>验收标准</Label>
            <textarea
              value={acceptance}
              onChange={(e) => setAcceptance(e.target.value)}
              rows={3}
              className={`${inputCls} font-mono`}
              placeholder="怎样算做完？逐条列出（Markdown）"
            />
          </div>

          <div>
            <Label>交付物（路径 + 说明；路径必须写明）</Label>
            {deliverables.length > 0 && (
              <div className="mb-1 space-y-1">
                {deliverables.map((d, i) => (
                  <div key={i} className="flex items-center gap-1.5">
                    <input
                      value={d.path}
                      onChange={(e) => setDel(i, { path: e.target.value })}
                      placeholder="交付物路径，如 docs/report.md"
                      className={`${inputCls} flex-1 font-mono text-xs`}
                    />
                    <input
                      value={d.note ?? ""}
                      onChange={(e) => setDel(i, { note: e.target.value })}
                      placeholder="说明"
                      className={`${inputCls} w-44 text-xs`}
                    />
                    <button
                      type="button"
                      onClick={() => setDeliverables((rows) => rows.filter((_, k) => k !== i))}
                      className="shrink-0 rounded-md border border-zinc-700 px-2 py-1 text-xs text-zinc-400 hover:border-red-800 hover:text-red-300"
                    >
                      删
                    </button>
                  </div>
                ))}
              </div>
            )}
            <button
              type="button"
              onClick={() => setDeliverables((rows) => [...rows, { path: "", note: "" }])}
              className="rounded-md border border-zinc-700 px-2.5 py-1 text-xs text-zinc-300 hover:border-zinc-500"
            >
              + 添加交付物
            </button>
          </div>

          <div className="grid grid-cols-2 gap-3">
            <div>
              <Label>处理人（项目成员）</Label>
              <select
                value={assigneeId}
                onChange={(e) => setAssigneeId(e.target.value)}
                className={inputCls}
              >
                <option value="">未指派</option>
                {members.map((m) => (
                  <option key={m.id} value={m.id}>
                    {m.displayName || m.username}（@{m.username}）
                  </option>
                ))}
              </select>
            </div>
            <div>
              <Label>状态</Label>
              <select
                value={status}
                onChange={(e) => setStatus(e.target.value as TaskStatus)}
                className={inputCls}
              >
                {TASK_STATUSES.map((s) => (
                  <option key={s} value={s}>
                    {STATUS_LABEL[s]}
                  </option>
                ))}
              </select>
            </div>
            <div>
              <Label>仓库（项目仓库）</Label>
              <select
                value={repoId}
                onChange={(e) => setRepoId(e.target.value)}
                className={inputCls}
              >
                <option value="">不关联仓库</option>
                {repos.map((r) => (
                  <option key={r.id} value={r.id}>
                    {r.repo}
                  </option>
                ))}
              </select>
            </div>
            <div>
              <Label>分支</Label>
              <input
                value={branch}
                onChange={(e) => setBranch(e.target.value)}
                placeholder="如 feature/xxx"
                className={`${inputCls} font-mono`}
              />
            </div>
            <div>
              <Label>优先级</Label>
              <select
                value={priority}
                onChange={(e) => setPriority(e.target.value as TaskPriority)}
                className={inputCls}
              >
                {PRIORITIES.map((p) => (
                  <option key={p} value={p}>
                    {PRIORITY_LABEL[p]}
                  </option>
                ))}
              </select>
            </div>
            <div>
              <Label>开始日期</Label>
              <input
                type="date"
                value={startInput}
                onChange={(e) => setStartInput(e.target.value)}
                className={inputCls}
              />
            </div>
            <div>
              <Label>截止日期</Label>
              <input
                type="date"
                value={dueInput}
                onChange={(e) => setDueInput(e.target.value)}
                className={inputCls}
              />
            </div>
          </div>

          <div>
            <Label>标签（逗号或空格分隔）</Label>
            <input
              value={labelsInput}
              onChange={(e) => setLabelsInput(e.target.value)}
              placeholder="如 bug, review"
              className={inputCls}
            />
          </div>
        </div>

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
            {busy ? "保存中…" : editing ? "保存" : "创建任务"}
          </button>
        </div>
      </form>
    </div>
  );
}
