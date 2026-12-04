// /projects/:id 项目工作台（协作设计 §12.2）。
//   ?tab=plan|activity|settings（缺省 plan）+ ?view=board|table（计划的双视图）。
//   计划：四列看板（原生 HTML5 拖放换列，不引库）+ 同数据的表格视图 + 回收站入口；
//   动态：只读时间线（全部 / 与我有关，15s 轮询，cursor 加载更多）；
//   配置：管理员可改（基本信息 / 关联即同意 / 成员 / 仓库 / ACL 缺口 / 归档与删除），
//         普通成员看到只读概览。已归档项目禁用全部写控件并显示「已归档，只读」。
// 数据源：GET /api/projects/{id}、GET /api/tasks?project=、GET /api/events?project=。

import { useMemo, useState, type DragEvent, type ReactNode } from "react";
import { useInfiniteQuery, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useParams, useSearchParams } from "react-router-dom";
import { api, apiPost, ApiError, fetchMe } from "../api";
import type { CollabEvent, Project, TaskStatus, TaskSummary, ValidationError } from "../types";
import { formatDateTime, formatRelativeTime } from "../lib/format";
import TopNav from "../components/TopNav";
import TaskForm from "../components/TaskForm";
import { Markdown } from "../components/renderers/markdown";
import {
  PRIORITY_BADGE,
  PRIORITY_LABEL,
  STATUS_BADGE,
  STATUS_DOT,
  STATUS_LABEL,
  TASK_STATUSES,
  compareTasks,
  describeEvent,
  roleLabel,
} from "../lib/collab";

// 把 ApiError 翻成可读文案（映射对齐 internal/api/collab_helpers.go writeCollabErr）。
function describeActionError(err: unknown): string {
  if (!(err instanceof ApiError)) {
    return err instanceof Error ? err.message : "操作失败";
  }
  switch (err.code) {
    case "read_only":
      return "项目已归档，处于只读状态";
    case "forbidden":
      return "没有权限执行这个操作";
    case "not_found":
      return "对象不存在（可能已被删除或移除）";
    case "last_admin":
      return "不能移除或降级最后一名项目管理员";
    case "project_has_tasks":
      return "项目下还有任务（含回收站里的），只能归档、不能删除";
    case "unknown_user":
      return "用户不存在（按用户名精确匹配，注意大小写）";
    case "validation_failed": {
      if (Array.isArray(err.detail)) {
        const items = (err.detail as ValidationError[]).map(
          (v) => `${v.field}: ${v.reason}`,
        );
        if (items.length > 0) return items.join("；");
      }
      return "输入有误";
    }
    default:
      return `操作失败（${err.code}）`;
  }
}

function RoleBadge({ role }: { role: string }) {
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

function SectionCard({ title, children, hint }: { title: string; children: ReactNode; hint?: ReactNode }) {
  return (
    <div className="rounded-xl border border-zinc-800 bg-zinc-900/50 p-4">
      <h3 className="mb-1 text-sm font-semibold text-zinc-200">{title}</h3>
      {hint && <p className="mb-2 text-xs text-zinc-500">{hint}</p>}
      <div className="mt-2">{children}</div>
    </div>
  );
}

const inputCls =
  "rounded-md border border-zinc-800 bg-zinc-900 px-2.5 py-1.5 text-sm text-zinc-200 outline-none focus:border-zinc-500";
const btnCls =
  "rounded-md border border-zinc-700 px-2.5 py-1 text-xs text-zinc-300 transition-colors hover:border-zinc-500 hover:text-zinc-100 disabled:cursor-not-allowed disabled:opacity-40";
const btnDangerCls =
  "rounded-md border border-red-900 px-2.5 py-1 text-xs text-red-300 transition-colors hover:bg-red-950/50 disabled:cursor-not-allowed disabled:opacity-40";

export default function ProjectPage() {
  const { id } = useParams<{ id: string }>();
  const [params, setParams] = useSearchParams();
  const tab = params.get("tab") === "activity" || params.get("tab") === "settings" ? params.get("tab")! : "plan";
  const view = params.get("view") === "table" ? "table" : "board";

  const pq = useQuery({
    queryKey: ["project", id],
    queryFn: () => api<Project>(`/api/projects/${id}`),
    enabled: !!id,
  });
  // 看板 / 表格共用一份任务列表，15s 轮询（spec §12.4）。
  const tasksQ = useQuery({
    queryKey: ["tasks", id],
    queryFn: () => api<{ tasks: TaskSummary[] }>(`/api/tasks?project=${id}`),
    enabled: !!id,
    refetchInterval: 15000,
  });

  const queryClient = useQueryClient();
  const [actionError, setActionError] = useState<string | null>(null);
  const [createOpen, setCreateOpen] = useState(false);
  const [briefTask, setBriefTask] = useState<TaskSummary | null>(null);
  const [trashOpen, setTrashOpen] = useState(false);
  const [busy, setBusy] = useState(false);

  function setTab(t: string) {
    const next = new URLSearchParams(params);
    next.set("tab", t);
    setParams(next, { replace: true });
  }
  function setView(v: string) {
    const next = new URLSearchParams(params);
    next.set("view", v);
    setParams(next, { replace: true });
  }

  function invalidate() {
    queryClient.invalidateQueries({ queryKey: ["project", id] });
    queryClient.invalidateQueries({ queryKey: ["tasks", id] });
    queryClient.invalidateQueries({ queryKey: ["tasks-trash", id] });
    queryClient.invalidateQueries({ queryKey: ["events"] });
  }

  async function run(fn: () => Promise<unknown>) {
    setBusy(true);
    setActionError(null);
    try {
      await fn();
      invalidate();
    } catch (err) {
      setActionError(describeActionError(err));
    } finally {
      setBusy(false);
    }
  }

  async function changeStatus(taskId: string, status: TaskStatus) {
    await run(() => api(`/api/tasks/${taskId}`, { method: "PATCH", body: JSON.stringify({ status }) }));
  }

  if (!id) return <p className="py-16 text-center text-sm text-zinc-500">缺少项目 id</p>;
  if (pq.isLoading) {
    return (
      <div className="mx-auto max-w-6xl px-4 py-6">
        <TopNav />
        <p className="py-16 text-center text-sm text-zinc-500">加载中…</p>
      </div>
    );
  }
  if (pq.error || !pq.data) {
    const notFound = pq.error instanceof ApiError && pq.error.status === 404;
    return (
      <div className="mx-auto max-w-6xl px-4 py-6">
        <TopNav />
        <div className="py-16 text-center">
          <p className="text-sm text-red-400">
            {notFound ? "项目不存在或无权查看" : "项目加载失败，请刷新重试"}
          </p>
          <Link to="/projects" className="mt-3 inline-block text-xs text-sky-400 hover:underline">
            ← 返回项目列表
          </Link>
        </div>
      </div>
    );
  }

  const project = pq.data;
  const readOnly = project.archivedAt !== null;
  const tasks = tasksQ.data?.tasks ?? [];
  const activeTasks = tasks.filter((t) => !t.deletedAt);

  return (
    <div className="mx-auto max-w-6xl px-4 py-6">
      <TopNav />

      {/* 头部：面包屑 + 名称 + 徽章 */}
      <div className="mb-3 flex flex-wrap items-center gap-2">
        <Link to="/projects" className="text-xs text-zinc-500 hover:text-zinc-300">
          项目
        </Link>
        <span className="text-xs text-zinc-600">/</span>
        <h1 className="text-xl font-semibold tracking-tight">{project.name}</h1>
        {readOnly && (
          <span className="rounded border border-amber-800 bg-amber-950/60 px-1.5 py-0.5 text-[10px] text-amber-300">
            已归档，只读
          </span>
        )}
        <RoleBadge role={project.role} />
        <span className="ml-auto text-xs text-zinc-600">
          {TASK_STATUSES.map((s) => (
            <span key={s} className="ml-2 inline-flex items-center gap-1 text-zinc-400">
              <span className={`h-1.5 w-1.5 rounded-full ${STATUS_DOT[s]}`} />
              {project.counts?.[s] ?? 0}
            </span>
          ))}
        </span>
      </div>

      {project.goal && <p className="mb-3 text-sm text-zinc-400">{project.goal}</p>}

      {actionError && (
        <p className="mb-3 rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-sm text-red-300">
          {actionError}
        </p>
      )}

      {/* tab 行 + 计划视图切换 + 操作按钮 */}
      <div className="mb-4 flex flex-wrap items-center gap-2 border-b border-zinc-800 pb-2">
        <TabButton active={tab === "plan"} onClick={() => setTab("plan")}>
          计划
        </TabButton>
        <TabButton active={tab === "activity"} onClick={() => setTab("activity")}>
          动态
        </TabButton>
        <TabButton active={tab === "settings"} onClick={() => setTab("settings")}>
          配置
        </TabButton>
        {tab === "plan" && (
          <span className="ml-4 flex items-center gap-1 text-xs text-zinc-500">
            <button onClick={() => setView("board")} className={view === "board" ? "font-medium text-zinc-100" : "hover:text-zinc-300"}>
              看板
            </button>
            <span className="text-zinc-600">/</span>
            <button onClick={() => setView("table")} className={view === "table" ? "font-medium text-zinc-100" : "hover:text-zinc-300"}>
              表格
            </button>
          </span>
        )}
        <span className="ml-auto flex items-center gap-2">
          <button
            onClick={() => setTrashOpen((v) => !v)}
            className={btnCls}
            title="已删除任务的回收站（删除与恢复在归档后不可用）"
          >
            回收站
          </button>
          <button
            onClick={() => setCreateOpen(true)}
            disabled={readOnly || busy}
            className="rounded-md bg-emerald-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-emerald-500 disabled:cursor-not-allowed disabled:opacity-40"
          >
            + 新建任务
          </button>
        </span>
      </div>
      {readOnly && (
        <p className="mb-3 rounded-md border border-amber-900 bg-amber-950/40 px-3 py-2 text-xs text-amber-300">
          项目已归档，所有内容只读；写操作（建任务、改状态、配置修改、回收站）都不可用。
        </p>
      )}

      {tab === "plan" && (
        <>
          {tasksQ.isLoading && <p className="py-12 text-center text-sm text-zinc-500">加载中…</p>}
          {!tasksQ.isLoading && view === "board" && (
            <BoardView tasks={activeTasks} readOnly={readOnly} onMove={changeStatus} />
          )}
          {!tasksQ.isLoading && view === "table" && <TableView tasks={activeTasks} />}

          {trashOpen && (
            <TrashSection
              projectId={id}
              readOnly={readOnly}
              busy={busy}
              onRestore={(taskId) => run(() => apiPost(`/api/tasks/${taskId}/restore`))}
            />
          )}
        </>
      )}

      {tab === "activity" && <EventsTab projectId={id} members={project.members} />}

      {tab === "settings" && <SettingsTab project={project} busy={busy} run={run} />}

      {createOpen && (
        <TaskForm
          projectId={id}
          members={project.members}
          repos={project.repos}
          onClose={() => setCreateOpen(false)}
          onSaved={(t) => {
            setCreateOpen(false);
            invalidate();
            setBriefTask(t); // 新建成功后弹出简报对话框（spec §12.2）
          }}
        />
      )}

      {briefTask && <BriefDialog task={briefTask} onClose={() => setBriefTask(null)} />}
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
      className={`rounded-md px-3 py-1 text-sm transition-colors ${
        active
          ? "bg-zinc-100 font-medium text-zinc-900"
          : "text-zinc-400 hover:text-zinc-100"
      }`}
    >
      {children}
    </button>
  );
}

// ---- 计划：看板 ----

const PRIORITY_ORDER_LABEL = "按优先级 + 创建时间排序";

function BoardView({
  tasks,
  readOnly,
  onMove,
}: {
  tasks: TaskSummary[];
  readOnly: boolean;
  onMove: (taskId: string, status: TaskStatus) => Promise<void>;
}) {
  const [dragId, setDragId] = useState<string | null>(null);
  const [overCol, setOverCol] = useState<TaskStatus | null>(null);

  function onDragStart(e: DragEvent, t: TaskSummary) {
    e.dataTransfer.setData("text/plain", t.id);
    setDragId(t.id);
  }
  function onDrop(e: DragEvent, status: TaskStatus) {
    e.preventDefault();
    const tid = e.dataTransfer.getData("text/plain") || dragId;
    setDragId(null);
    setOverCol(null);
    if (!tid) return;
    const t = tasks.find((x) => x.id === tid);
    if (t && t.status !== status) void onMove(tid, status);
  }

  return (
    <div className="grid grid-cols-1 gap-3 md:grid-cols-2 xl:grid-cols-4">
      {TASK_STATUSES.map((status) => {
        const col = tasks.filter((t) => t.status === status).sort(compareTasks);
        return (
          <div
            key={status}
            onDragOver={(e) => {
              e.preventDefault();
              setOverCol(status);
            }}
            onDragLeave={() => setOverCol((c) => (c === status ? null : c))}
            onDrop={(e) => onDrop(e, status)}
            className={`rounded-xl border p-2 transition-colors ${
              overCol === status && !readOnly
                ? "border-emerald-700 bg-emerald-950/20"
                : "border-zinc-800 bg-zinc-900/40"
            }`}
          >
            <div className="mb-2 flex items-center gap-1.5 px-1">
              <span className={`h-2 w-2 rounded-full ${STATUS_DOT[status]}`} />
              <span className="text-xs font-medium text-zinc-300">{STATUS_LABEL[status]}</span>
              <span className="text-xs text-zinc-600">{col.length}</span>
            </div>
            <div className="space-y-2">
              {col.map((t) => (
                <TaskCard
                  key={t.id}
                  task={t}
                  draggable={!readOnly}
                  onDragStart={(e) => onDragStart(e, t)}
                />
              ))}
              {col.length === 0 && (
                <p className="px-1 py-4 text-center text-[10px] text-zinc-700">
                  {readOnly ? "—" : "拖任务到这里"}
                </p>
              )}
            </div>
            <p className="mt-2 px-1 text-[10px] text-zinc-700">{PRIORITY_ORDER_LABEL}</p>
          </div>
        );
      })}
    </div>
  );
}

function TaskCard({
  task,
  draggable,
  onDragStart,
}: {
  task: TaskSummary;
  draggable: boolean;
  onDragStart: (e: DragEvent<HTMLAnchorElement>) => void;
}) {
  return (
    <Link
      to={`/tasks/${task.id}`}
      draggable={draggable}
      onDragStart={onDragStart}
      className="block rounded-lg border border-zinc-800 bg-zinc-900/80 px-2.5 py-2 transition-colors hover:border-zinc-600"
    >
      <div className="flex items-center gap-1.5">
        <span className="shrink-0 font-mono text-[10px] text-emerald-400">{task.id}</span>
        <span
          className={`shrink-0 rounded border px-1 py-0.5 text-[10px] ${PRIORITY_BADGE[task.priority]}`}
        >
          {PRIORITY_LABEL[task.priority]}
        </span>
        {task.dueAt && (
          <span className="ml-auto shrink-0 text-[10px] text-amber-400/80">
            {formatDateTime(task.dueAt).slice(5)}
          </span>
        )}
      </div>
      <p className="mt-1 line-clamp-2 text-sm text-zinc-200">{task.title}</p>
      {(task.labels.length > 0 || task.assignee) && (
        <div className="mt-1 flex flex-wrap items-center gap-1 text-[10px] text-zinc-500">
          {task.labels.map((l) => (
            <span key={l} className="rounded bg-zinc-800 px-1 py-0.5">
              {l}
            </span>
          ))}
          {task.assignee && <span className="ml-auto">@{task.assignee.username}</span>}
        </div>
      )}
      <div className="mt-1 flex items-center gap-2 text-[10px] text-zinc-600">
        {task.repo && (
          <span className="truncate font-mono" title={`${task.repo.repo}${task.branch ? ":" + task.branch : ""}`}>
            {task.repo.repo.split("/").slice(-1)[0]}
            {task.branch ? `:${task.branch}` : ""}
          </span>
        )}
        {task.sessionCount > 0 && <span>{task.sessionCount} 会话</span>}
        <span className="ml-auto">{formatRelativeTime(task.lastActivityAt || task.updatedAt)}</span>
      </div>
    </Link>
  );
}

// ---- 计划：表格 ----

function TableView({ tasks }: { tasks: TaskSummary[] }) {
  if (tasks.length === 0) {
    return <p className="py-12 text-center text-sm text-zinc-500">还没有任务</p>;
  }
  const sorted = [...tasks].sort(compareTasks);
  return (
    <div className="overflow-x-auto rounded-xl border border-zinc-800">
      <table className="w-full text-left text-xs">
        <thead className="bg-zinc-900/60 text-zinc-500">
          <tr>
            <th className="px-3 py-2 font-medium">任务</th>
            <th className="px-3 py-2 font-medium">状态</th>
            <th className="px-3 py-2 font-medium">优先级</th>
            <th className="px-3 py-2 font-medium">处理人</th>
            <th className="px-3 py-2 font-medium">仓库 / 分支</th>
            <th className="px-3 py-2 font-medium">标签</th>
            <th className="px-3 py-2 font-medium">截止</th>
            <th className="px-3 py-2 font-medium">会话</th>
            <th className="px-3 py-2 font-medium">最近活动</th>
          </tr>
        </thead>
        <tbody>
          {sorted.map((t) => (
            <tr key={t.id} className="border-t border-zinc-800 hover:bg-zinc-900/40">
              <td className="px-3 py-2">
                <Link to={`/tasks/${t.id}`} className="text-zinc-200 hover:text-zinc-100">
                  <span className="font-mono text-emerald-400">{t.id}</span> {t.title}
                </Link>
              </td>
              <td className="px-3 py-2">
                <span className={`rounded border px-1 py-0.5 text-[10px] ${STATUS_BADGE[t.status]}`}>
                  {STATUS_LABEL[t.status]}
                </span>
              </td>
              <td className="px-3 py-2">
                <span className={`rounded border px-1 py-0.5 text-[10px] ${PRIORITY_BADGE[t.priority]}`}>
                  {PRIORITY_LABEL[t.priority]}
                </span>
              </td>
              <td className="px-3 py-2 text-zinc-400">{t.assignee ? `@${t.assignee.username}` : "—"}</td>
              <td className="px-3 py-2 font-mono text-zinc-500">
                {t.repo ? (
                  <span className="truncate">
                    {t.repo.repo}
                    {t.branch ? `:${t.branch}` : ""}
                  </span>
                ) : (
                  "—"
                )}
              </td>
              <td className="px-3 py-2 text-zinc-500">{t.labels.join("、") || "—"}</td>
              <td className="px-3 py-2 text-zinc-500">{t.dueAt ? formatDateTime(t.dueAt).slice(0, 10) : "—"}</td>
              <td className="px-3 py-2 text-zinc-500">{t.sessionCount}</td>
              <td className="px-3 py-2 text-zinc-500">{formatRelativeTime(t.lastActivityAt || t.updatedAt)}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

// ---- 回收站 ----

function TrashSection({
  projectId,
  readOnly,
  busy,
  onRestore,
}: {
  projectId: string;
  readOnly: boolean;
  busy: boolean;
  onRestore: (taskId: string) => Promise<void>;
}) {
  const q = useQuery({
    queryKey: ["tasks-trash", projectId],
    queryFn: () => api<{ tasks: TaskSummary[] }>(`/api/tasks?project=${projectId}&deleted=1`),
  });
  const rows = q.data?.tasks ?? [];
  return (
    <div className="mt-4 rounded-xl border border-zinc-800 bg-zinc-900/40 p-3">
      <p className="mb-2 text-xs font-medium text-zinc-400">
        回收站（非管理员只能看到自己建的）{readOnly && " · 已归档项目冻结，不能删除或恢复"}
      </p>
      {q.isLoading && <p className="py-3 text-center text-xs text-zinc-500">加载中…</p>}
      {!q.isLoading && rows.length === 0 && <p className="py-2 text-xs text-zinc-600">回收站是空的。</p>}
      <div className="space-y-1">
        {rows.map((t) => (
          <div key={t.id} className="flex items-center gap-2 text-xs">
            <span className="font-mono text-emerald-400/70">{t.id}</span>
            <span className="truncate text-zinc-400">{t.title}</span>
            <span className="shrink-0 text-zinc-600">
              删除于 {formatDateTime(t.deletedAt ?? 0)}
            </span>
            <button
              onClick={() => void onRestore(t.id)}
              disabled={readOnly || busy}
              className={`${btnCls} ml-auto shrink-0`}
            >
              恢复
            </button>
          </div>
        ))}
      </div>
    </div>
  );
}

// ---- 动态 ----

function EventsTab({
  projectId,
  members,
}: {
  projectId: string;
  members: Project["members"];
}) {
  const [scope, setScope] = useState<"all" | "me">("all");
  const q = useInfiniteQuery({
    queryKey: ["events", "project", projectId, scope],
    queryFn: ({ pageParam }) => {
      const qs = new URLSearchParams({ project: projectId, scope, limit: "30" });
      if (pageParam) qs.set("cursor", String(pageParam));
      return api<{ events: CollabEvent[]; nextCursor: string }>(
        `/api/events?${qs.toString()}`,
      );
    },
    initialPageParam: "",
    getNextPageParam: (last) => last.nextCursor || undefined,
    refetchInterval: 15000,
  });

  // user_id → username（事件 data 里只存 id）
  const nameOf = useMemo(() => {
    const map = new Map(members.map((m) => [m.id, m.username]));
    return (id: string) => map.get(id);
  }, [members]);

  const events = q.data ? q.data.pages.flatMap((p) => p.events) : [];

  return (
    <div className="mx-auto max-w-2xl">
      <div className="mb-3 flex items-center gap-2">
        <span className="text-xs text-zinc-500">范围</span>
        <button
          onClick={() => setScope("all")}
          className={scope === "all" ? "rounded bg-zinc-100 px-2 py-0.5 text-xs font-medium text-zinc-900" : btnCls}
        >
          全部
        </button>
        <button
          onClick={() => setScope("me")}
          className={scope === "me" ? "rounded bg-zinc-100 px-2 py-0.5 text-xs font-medium text-zinc-900" : btnCls}
        >
          与我有关
        </button>
        <span className="ml-auto text-[10px] text-zinc-600">每 15 秒自动刷新</span>
      </div>

      {q.isLoading && <p className="py-12 text-center text-sm text-zinc-500">加载中…</p>}
      {q.error && (
        <p className="rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-sm text-red-300">
          动态加载失败，请刷新重试。
        </p>
      )}
      {!q.isLoading && !q.error && events.length === 0 && (
        <p className="py-12 text-center text-sm text-zinc-500">还没有动态。</p>
      )}

      <ol className="space-y-0">
        {events.map((ev) => (
          <li key={ev.id} className="flex gap-3 border-l border-zinc-800 pb-4 pl-3 last:pb-0">
            <span className="mt-1.5 h-1.5 w-1.5 shrink-0 rounded-full bg-zinc-600" />
            <div className="min-w-0 flex-1 text-sm">
              <p className="text-zinc-300">
                {ev.actor ? <span className="text-zinc-100">@{ev.actor.username}</span> : "系统"}{" "}
                {describeEvent(ev, nameOf)}
                {ev.taskId && (
                  <>
                    {" · "}
                    <Link to={`/tasks/${ev.taskId}`} className="text-sky-400 hover:underline">
                      <span className="font-mono text-xs">{ev.taskId}</span>
                      {ev.taskTitle ? ` ${ev.taskTitle}` : ""}
                    </Link>
                  </>
                )}
              </p>
              <p className="mt-0.5 text-[10px] text-zinc-600">{formatDateTime(ev.createdAt)}</p>
            </div>
          </li>
        ))}
      </ol>

      {q.hasNextPage && (
        <div className="mt-3 text-center">
          <button
            onClick={() => void q.fetchNextPage()}
            disabled={q.isFetchingNextPage}
            className={btnCls}
          >
            {q.isFetchingNextPage ? "加载中…" : "加载更多"}
          </button>
        </div>
      )}
      {!q.hasNextPage && events.length > 0 && (
        <p className="mt-4 text-center text-[10px] text-zinc-700">到底了</p>
      )}
    </div>
  );
}

// ---- 配置 ----

function SettingsTab({
  project,
  busy,
  run,
}: {
  project: Project;
  busy: boolean;
  run: (fn: () => Promise<unknown>) => Promise<void>;
}) {
  // 登录态（是否站点 admin 决定 ACL 缺口区的提示口径）；与 TopNav 共用 ["me"] 缓存。
  const meQ = useQuery({ queryKey: ["me"], queryFn: fetchMe, retry: false });
  const isSiteAdmin = meQ.data?.user.role === "admin";
  const canManage = project.role === "admin";

  if (!canManage) {
    // 普通成员：只读概览。
    return (
      <div className="mx-auto max-w-2xl space-y-3">
        <SectionCard title="项目信息">
          <dl className="space-y-2 text-sm">
            <div>
              <dt className="text-xs text-zinc-500">名称</dt>
              <dd className="text-zinc-200">{project.name}</dd>
            </div>
            {project.description && (
              <div>
                <dt className="text-xs text-zinc-500">说明</dt>
                <dd className="text-zinc-300">{project.description}</dd>
              </div>
            )}
            {project.goal && (
              <div>
                <dt className="text-xs text-zinc-500">目标</dt>
                <dd className="text-zinc-300">{project.goal}</dd>
              </div>
            )}
          </dl>
          <p className="mt-3 text-xs text-zinc-600">只有项目管理员可以修改配置。</p>
        </SectionCard>
        <SectionCard title={`成员（${project.members.length}）`}>
          <MemberList project={project} readOnly />
        </SectionCard>
        <SectionCard title={`仓库（${project.repos.length}）`}>
          <RepoList project={project} />
        </SectionCard>
        <ResourceNote />
      </div>
    );
  }

  return (
    <div className="mx-auto max-w-2xl space-y-3">
      <BasicsSection project={project} busy={busy} run={run} />
      <ConsentSection project={project} busy={busy} run={run} />
      <MembersSection project={project} meId={meQ.data?.user.id} busy={busy} run={run} />
      <ReposSection project={project} busy={busy} run={run} />
      {project.aclGaps && project.aclGaps.length > 0 && (
        <AclGapsSection project={project} isSiteAdmin={isSiteAdmin} />
      )}
      <ResourceNote />
      <DangerSection project={project} />
    </div>
  );
}

function ResourceNote() {
  return (
    <p className="rounded-lg border border-zinc-800 bg-zinc-900/50 px-4 py-3 text-xs text-zinc-500">
      指令、技能、连接器等团队资源在阶段二迁入项目 git 仓库，当前暂未开放。
    </p>
  );
}

function BasicsSection({
  project,
  busy,
  run,
}: {
  project: Project;
  busy: boolean;
  run: (fn: () => Promise<unknown>) => Promise<void>;
}) {
  const [name, setName] = useState(project.name);
  const [description, setDescription] = useState(project.description);
  const [goal, setGoal] = useState(project.goal);
  const dirty =
    name !== project.name || description !== project.description || goal !== project.goal;
  return (
    <SectionCard title="基本信息" hint="名称、说明与项目目标（目标会写进给 agent 的任务简报）。">
      <div className="space-y-2">
        <input value={name} onChange={(e) => setName(e.target.value)} className={`${inputCls} w-full`} placeholder="项目名称" />
        <textarea
          value={description}
          onChange={(e) => setDescription(e.target.value)}
          rows={2}
          className={`${inputCls} w-full`}
          placeholder="说明"
        />
        <textarea
          value={goal}
          onChange={(e) => setGoal(e.target.value)}
          rows={2}
          className={`${inputCls} w-full`}
          placeholder="项目目标（一句话）"
        />
        <button
          onClick={() =>
            void run(() =>
              api(`/api/projects/${project.id}`, {
                method: "PATCH",
                body: JSON.stringify({ name, description, goal }),
              }),
            )
          }
          disabled={busy || !dirty || !name.trim()}
          className={btnCls}
        >
          保存
        </button>
      </div>
    </SectionCard>
  );
}

function ConsentSection({
  project,
  busy,
  run,
}: {
  project: Project;
  busy: boolean;
  run: (fn: () => Promise<unknown>) => Promise<void>;
}) {
  const [consent, setConsent] = useState(project.linkConsent);
  const changed = consent !== project.linkConsent;
  return (
    <SectionCard title="关联即同意">
      <label className="flex items-start gap-2 text-sm">
        <input
          type="checkbox"
          checked={consent}
          onChange={(e) => setConsent(e.target.checked)}
          className="mt-1 h-4 w-4"
        />
        <span className="text-zinc-300">
          开启「关联即同意」
          <span className="mt-1 block text-xs text-zinc-500">
            开启后，关联到本项目任务的会话对全体项目成员可见，而且是整个会话。
            关闭时，没有仓库 ACL 的成员看不到关联会话的内容，只能在任务页看到「另有 N 个会话」。
          </span>
        </span>
      </label>
      <button
        onClick={() =>
          void run(() =>
            api(`/api/projects/${project.id}`, {
              method: "PATCH",
              body: JSON.stringify({ linkConsent: consent }),
            }),
          )
        }
        disabled={busy || !changed}
        className={`${btnCls} mt-2`}
      >
        保存
      </button>
    </SectionCard>
  );
}

function MemberList({
  project,
  readOnly,
  meId,
  onRoleChange,
  onRemove,
}: {
  project: Project;
  readOnly?: boolean;
  meId?: string;
  onRoleChange?: (userId: string, role: string) => void;
  onRemove?: (userId: string) => void;
}) {
  return (
    <div className="space-y-1">
      {project.members.map((m) => (
        <div key={m.id} className="flex items-center gap-2 text-sm">
          <span className="text-zinc-200">{m.displayName || m.username}</span>
          <span className="text-xs text-zinc-500">@{m.username}</span>
          {m.id === meId && <span className="text-[10px] text-zinc-600">（自己）</span>}
          <span className="ml-auto">
            {readOnly ? (
              <span className="text-xs text-zinc-500">{m.role === "admin" ? "管理员" : "成员"}</span>
            ) : (
              <select
                value={m.role}
                onChange={(e) => onRoleChange?.(m.id, e.target.value)}
                disabled={readOnly}
                className="rounded border border-zinc-700 bg-zinc-950 px-1.5 py-0.5 text-xs text-zinc-300"
              >
                <option value="member">成员</option>
                <option value="admin">管理员</option>
              </select>
            )}
          </span>
          {!readOnly && (
            <button onClick={() => onRemove?.(m.id)} disabled={readOnly} className={btnDangerCls}>
              移除
            </button>
          )}
        </div>
      ))}
    </div>
  );
}

function MembersSection({
  project,
  meId,
  busy,
  run,
}: {
  project: Project;
  meId?: string;
  busy: boolean;
  run: (fn: () => Promise<unknown>) => Promise<void>;
}) {
  const [username, setUsername] = useState("");
  const [role, setRole] = useState("member");
  return (
    <SectionCard
      title={`成员（${project.members.length}）`}
      hint="按用户名精确添加；至少要保留一名项目管理员。"
    >
      <div className="mb-3 flex items-center gap-2">
        <input
          value={username}
          onChange={(e) => setUsername(e.target.value)}
          placeholder="用户名"
          className={`${inputCls} w-40`}
        />
        <select
          value={role}
          onChange={(e) => setRole(e.target.value)}
          className="rounded border border-zinc-700 bg-zinc-950 px-1.5 py-1.5 text-xs text-zinc-300"
        >
          <option value="member">成员</option>
          <option value="admin">管理员</option>
        </select>
        <button
          onClick={() => {
            if (!username.trim()) return;
            void run(async () => {
              await apiPost(`/api/projects/${project.id}/members`, {
                username: username.trim(),
                role,
              });
              setUsername("");
            });
          }}
          disabled={busy || !username.trim()}
          className={btnCls}
        >
          添加
        </button>
      </div>
      <MemberList
        project={project}
        meId={meId}
        onRoleChange={(userId, r) =>
          void run(() =>
            api(`/api/projects/${project.id}/members/${userId}`, {
              method: "PATCH",
              body: JSON.stringify({ role: r }),
            }),
          )
        }
        onRemove={(userId) =>
          void run(() =>
            api(`/api/projects/${project.id}/members/${userId}`, { method: "DELETE" }),
          )
        }
      />
    </SectionCard>
  );
}

function RepoList({ project }: { project: Project }) {
  return (
    <div className="space-y-1">
      {project.repos.length === 0 && <p className="text-xs text-zinc-600">还没有关联仓库。</p>}
      {project.repos.map((r) => (
        <div key={r.id} className="flex items-center gap-2 font-mono text-xs text-zinc-300">
          <span className="truncate">{r.repo}</span>
        </div>
      ))}
    </div>
  );
}

// 输入框下方的归一化预览：与服务端 NormalizeRepo 同方向的近似
//（小写、去 .git 后缀；URL 形式提取 host/owner/repo）。
function normalizePreview(raw: string): string {
  const s = raw.trim();
  if (!s) return "";
  const m = s.match(/^(?:https?:\/\/)?[^/]+[/:]([^/:]+)\/([^/:]+?)(?:\.git)?$/i);
  if (m) return `${m[1]}/${m[2]}`.toLowerCase();
  return s.toLowerCase().replace(/\.git$/, "");
}

function ReposSection({
  project,
  busy,
  run,
}: {
  project: Project;
  busy: boolean;
  run: (fn: () => Promise<unknown>) => Promise<void>;
}) {
  const [repo, setRepo] = useState("");
  const preview = normalizePreview(repo);
  return (
    <SectionCard
      title={`仓库（${project.repos.length}）`}
      hint="填 remote URL 或 host/owner/repo，服务端归一成小写 host/owner/repo。"
    >
      <div className="mb-3 flex items-center gap-2">
        <input
          value={repo}
          onChange={(e) => setRepo(e.target.value)}
          placeholder="https://github.com/owner/repo.git 或 github.com/owner/repo"
          className={`${inputCls} flex-1 font-mono text-xs`}
        />
        <button
          onClick={() => {
            if (!repo.trim()) return;
            void run(async () => {
              await apiPost(`/api/projects/${project.id}/repos`, { repo: repo.trim() });
              setRepo("");
            });
          }}
          disabled={busy || !repo.trim()}
          className={btnCls}
        >
          关联
        </button>
      </div>
      {preview && preview !== repo.trim() && (
        <p className="mb-2 text-[10px] text-zinc-600">将添加为 {preview}</p>
      )}
      <div className="space-y-1">
        {project.repos.length === 0 && (
          <p className="text-xs text-zinc-600">还没有关联仓库。</p>
        )}
        {project.repos.map((r) => (
          <div key={r.id} className="flex items-center gap-2">
            <span className="truncate font-mono text-xs text-zinc-300">{r.repo}</span>
            <button
              onClick={() =>
                void run(() =>
                  api(`/api/projects/${project.id}/repos/${r.id}`, { method: "DELETE" }),
                )
              }
              disabled={busy}
              className={`${btnDangerCls} ml-auto shrink-0`}
            >
              移除
            </button>
          </div>
        ))}
      </div>
    </SectionCard>
  );
}

function AclGapsSection({ project, isSiteAdmin }: { project: Project; isSiteAdmin: boolean }) {
  const gaps = project.aclGaps ?? [];
  return (
    <SectionCard
      title="ACL 缺口"
      hint="没有仓库 ACL 的成员看不到关联会话的内容（设计文档 §7.6 / D12）。"
    >
      <div className="overflow-x-auto rounded-lg border border-zinc-800">
        <table className="w-full text-left text-xs">
          <thead className="bg-zinc-900/60 text-zinc-500">
            <tr>
              <th className="px-2 py-1.5 font-medium">成员</th>
              <th className="px-2 py-1.5 font-medium">仓库</th>
              <th className="px-2 py-1.5 font-medium">仓库 ACL</th>
            </tr>
          </thead>
          <tbody>
            {gaps.map((g, i) => (
              <tr key={`${g.userId}:${g.repo}:${i}`} className="border-t border-zinc-800">
                <td className="px-2 py-1.5 text-zinc-300">@{g.username}</td>
                <td className="px-2 py-1.5 font-mono text-zinc-400">{g.repo}</td>
                <td className="px-2 py-1.5">
                  {g.hasAcl ? (
                    <span className="text-emerald-400">有</span>
                  ) : (
                    <span className="text-amber-400">无</span>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <p className="mt-2 text-xs text-zinc-500">
        {isSiteAdmin ? (
          <>
            到{" "}
            <Link to="/admin" className="text-sky-400 hover:underline">
              /admin 权限矩阵
            </Link>{" "}
            里给缺 ACL 的成员授权。
          </>
        ) : (
          "请站点管理员到 /admin 的权限矩阵里授权（项目管理员改不了仓库 ACL）。"
        )}
      </p>
    </SectionCard>
  );
}

function DangerSection({ project }: { project: Project }) {
  const [confirm, setConfirm] = useState<"archive" | "delete" | null>(null);
  const queryClient = useQueryClient();
  const [error, setError] = useState<string | null>(null);
  const [busyLocal, setBusyLocal] = useState(false);

  async function act(kind: "archive" | "delete") {
    setBusyLocal(true);
    setError(null);
    try {
      if (kind === "archive") {
        await apiPost(`/api/projects/${project.id}/archive`);
        queryClient.invalidateQueries({ queryKey: ["project", project.id] });
      } else {
        await api(`/api/projects/${project.id}`, { method: "DELETE" });
        queryClient.invalidateQueries({ queryKey: ["projects"] });
        window.location.assign("/projects");
      }
      setConfirm(null);
    } catch (err) {
      setError(describeActionError(err));
    } finally {
      setBusyLocal(false);
    }
  }

  return (
    <SectionCard title="归档与删除" hint="有任务的项目只能归档（归档后只读、本期不可逆）；没有任何任务才能删除。">
      {error && (
        <p className="mb-2 rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-sm text-red-300">
          {error}
        </p>
      )}
      <div className="flex items-center gap-2">
        <button
          onClick={() => setConfirm("archive")}
          disabled={busyLocal || project.archivedAt !== null}
          className={btnCls}
          title={project.archivedAt !== null ? "已归档" : "归档后只读"}
        >
          {project.archivedAt !== null ? "已归档" : "归档项目"}
        </button>
        <button
          onClick={() => setConfirm("delete")}
          disabled={busyLocal || project.archivedAt !== null}
          className={btnDangerCls}
          title={project.archivedAt !== null ? "已归档的项目不能删除（只能归档前处理）" : undefined}
        >
          删除项目
        </button>
      </div>
      {confirm && (
        <ConfirmDialog
          danger
          title={confirm === "archive" ? "归档项目" : "删除项目"}
          body={
            confirm === "archive"
              ? `确定归档「${project.name}」？归档后项目只读，本期不可逆（没有取消归档的接口）。`
              : `确定删除「${project.name}」？只有没有任何任务的项目才能删除。`
          }
          confirmLabel={confirm === "archive" ? "归档" : "删除"}
          busy={busyLocal}
          onCancel={() => setConfirm(null)}
          onConfirm={() => act(confirm)}
        />
      )}
    </SectionCard>
  );
}

// ---- 通用确认弹层 ----

function ConfirmDialog({
  title,
  body,
  confirmLabel,
  danger,
  busy,
  onCancel,
  onConfirm,
}: {
  title: string;
  body: string;
  confirmLabel: string;
  danger?: boolean;
  busy: boolean;
  onCancel: () => void;
  onConfirm: () => void | Promise<void>;
}) {
  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-4"
      onClick={(e) => {
        if (e.target === e.currentTarget && !busy) onCancel();
      }}
    >
      <div className="w-full max-w-sm rounded-lg border border-zinc-800 bg-zinc-950 p-5">
        <h3 className="mb-2 text-base font-medium text-zinc-100">{title}</h3>
        <p className="mb-4 text-sm text-zinc-400">{body}</p>
        <div className="flex justify-end gap-2">
          <button
            onClick={onCancel}
            disabled={busy}
            className="rounded-md border border-zinc-700 px-3 py-1.5 text-sm text-zinc-300 hover:border-zinc-500 hover:text-zinc-100 disabled:opacity-40"
          >
            取消
          </button>
          <button
            onClick={() => void onConfirm()}
            disabled={busy}
            className={`rounded-md px-3 py-1.5 text-sm font-medium text-white disabled:opacity-40 ${
              danger ? "bg-red-700 hover:bg-red-600" : "bg-emerald-600 hover:bg-emerald-500"
            }`}
          >
            {busy ? "处理中…" : confirmLabel}
          </button>
        </div>
      </div>
    </div>
  );
}

// ---- 新建成功后的简报对话框（spec §12.2）----

function BriefDialog({ task, onClose }: { task: TaskSummary; onClose: () => void }) {
  const q = useQuery({
    queryKey: ["task-brief", task.id],
    queryFn: () => api<{ brief: string }>(`/api/tasks/${task.id}/brief`),
  });
  const [copied, setCopied] = useState(false);
  const brief = q.data?.brief ?? "";

  async function copy() {
    try {
      await navigator.clipboard.writeText(brief);
      setCopied(true);
      setTimeout(() => setCopied(false), 2000);
    } catch {
      // 剪贴板不可用（非安全上下文等）：静默失败，文本仍可手动选择复制
    }
  }

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-4"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="max-h-[85vh] w-full max-w-xl overflow-y-auto rounded-lg border border-zinc-800 bg-zinc-950 p-5">
        <div className="mb-3 flex items-center justify-between">
          <h3 className="text-base font-medium text-zinc-100">
            任务简报 <span className="font-mono text-sm text-emerald-400">{task.id}</span>
          </h3>
          <button onClick={onClose} className="text-zinc-500 hover:text-zinc-300">
            ✕
          </button>
        </div>
        <p className="mb-3 text-xs text-zinc-500">
          把这段简报粘给 agent（任务标记 {task.id} 在里面，agent 复述它就会把会话关联上）。
        </p>
        {q.isLoading && <p className="py-8 text-center text-sm text-zinc-500">生成中…</p>}
        {q.error && (
          <p className="rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-sm text-red-300">
            简报生成失败，稍后在任务页重试。
          </p>
        )}
        {brief && (
          <>
            <div className="rounded-md border border-zinc-800 bg-zinc-900/50 p-3">
              <Markdown text={brief} />
            </div>
            <div className="mt-3 flex justify-end gap-2">
              <button onClick={copy} className={btnCls}>
                {copied ? "已复制 ✓" : "复制简报"}
              </button>
              <button
                onClick={onClose}
                className="rounded-md border border-zinc-700 px-3 py-1.5 text-sm text-zinc-300 hover:border-zinc-500 hover:text-zinc-100"
              >
                关闭
              </button>
            </div>
          </>
        )}
      </div>
    </div>
  );
}
