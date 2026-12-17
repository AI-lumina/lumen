// /projects/:id 项目工作台（协作设计 §12.2，工作台增量见 2026-12-08 逆向分析）。
//   ?tab=tasks|sessions|assets|experts|skills|activity|settings（缺省 tasks）；
//   ?view=board|table 只作用于任务的双视图。
//   任务：四列看板（原生 HTML5 拖放换列，不引库）+ 同数据的表格视图 + 回收站入口；
//         行 / 卡片点击开右侧任务抽屉（components/TaskDrawer.tsx），不跳页；
//         工具栏（双视图共用）：筛选（状态/优先级/标签/处理人，纯客户端）+ 标题搜索；
//         表格支持多选批量移入回收站、末行「+」内联快建；看板列头「+」列内快建。
//   资产 / 专家 / 技能：项目工作台资源面；
//   会话：成员的文件夹关联（目录下的会话归属项目）+ 归属本项目的会话，自己的会话可在此关联任务；
//   动态：只读时间线（全部 / 与我有关，15s 轮询，cursor 加载更多）；
//   配置：管理员可改（基本信息 / 关联即同意 / 成员 / 仓库 / ACL 缺口 / 归档与删除），
//         普通成员看到只读概览。已归档项目禁用全部写控件并显示「已归档，只读」。
// 数据源：GET /api/projects/{id}、/tasks、/assets、/experts、/skills 与 /events。

import { Suspense, lazy, useDeferredValue, useMemo, useState, type DragEvent, type ReactNode } from "react";
import { useInfiniteQuery, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useParams, useSearchParams } from "react-router-dom";
import {
  api,
  apiPost,
  ApiError,
  fetchMe,
  isLoginRequiredError,
  isServerNotConfiguredError,
} from "../api";
import type {
  CollabEvent,
  Project,
  TaskPriority,
  TaskStatus,
  TaskSummary,
  TaskUpdateInput,
  ValidationError,
} from "../types";
import { formatDateTime, formatRelativeTime, formatDate } from "../lib/format";
import TopNav from "../components/TopNav";
import LoginPrompt from "../components/LoginPrompt";
import { Avatar, LabelPill, PriorityPill, StatusIcon, StatusPill } from "../components/Pill";

// 重型 Tab / 抽屉 / Markdown 组件按需懒加载，避免进入项目页首屏强拉 270KB+ JS。
const TaskForm = lazy(() => import("../components/TaskForm"));
const TaskDrawer = lazy(() => import("../components/TaskDrawer"));
const ProjectAssets = lazy(() => import("../components/ProjectAssets"));
const ProjectExperts = lazy(() => import("../components/ProjectExperts"));
const ProjectSkills = lazy(() => import("../components/ProjectSkills"));
const ProjectSessions = lazy(() => import("../components/ProjectSessions"));
const Markdown = lazy(() =>
  import("../components/renderers/markdown").then((m) => ({ default: m.Markdown })),
);
import {
  PRIORITIES,
  PRIORITY_LABEL,
  STATUS_DOT,
  STATUS_LABEL,
  TASK_STATUSES,
  compareTasks,
  describeEvent,
  roleLabel,
} from "../lib/collab";
import { STATUS_TEXT } from "../lib/ui";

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

// 任务视图的客户端筛选条件（四个维度，空数组 = 不限）。
interface TaskFilter {
  statuses: TaskStatus[];
  priorities: TaskPriority[];
  labels: string[];
  assignees: string[]; // 用户 id
}

const EMPTY_FILTER: TaskFilter = { statuses: [], priorities: [], labels: [], assignees: [] };

export default function ProjectPage() {
  const { id } = useParams<{ id: string }>();
  const [params, setParams] = useSearchParams();
  const rawTab = params.get("tab");
  const tab: "tasks" | "sessions" | "assets" | "experts" | "skills" | "activity" | "settings" =
    rawTab === "sessions" ||
    rawTab === "assets" ||
    rawTab === "experts" ||
    rawTab === "skills" ||
    rawTab === "activity" ||
    rawTab === "settings"
      ? rawTab
      : "tasks";
  const view = params.get("view") === "table" ? "table" : "board";
  // 任务视图的筛选 / 搜索（纯客户端）与任务抽屉。
  const [search, setSearch] = useState("");
  const [filters, setFilters] = useState<TaskFilter>(EMPTY_FILTER);
  const [drawerTaskId, setDrawerTaskId] = useState<string | null>(null);

  const shouldRetry = (count: number, err: Error) =>
    !isLoginRequiredError(err) && !isServerNotConfiguredError(err) && count < 2;

  const pq = useQuery({
    queryKey: ["project", id],
    queryFn: ({ signal }) => api<Project>(`/api/projects/${id}`, { signal }),
    enabled: !!id,
    retry: shouldRetry,
  });
  // 看板 / 表格共用一份任务列表：仅在「任务」Tab 或打开任务抽屉时拉取与轮询，消除跨 Tab 幽灵轮询。
  const tasksQ = useQuery({
    queryKey: ["tasks", id],
    queryFn: ({ signal }) => api<{ tasks: TaskSummary[] }>(`/api/tasks?project=${id}`, { signal }),
    enabled: !!id && (tab === "tasks" || drawerTaskId !== null),
    retry: shouldRetry,
    refetchInterval: (query) =>
      tab === "tasks" &&
      !isLoginRequiredError(query.state.error) &&
      !isServerNotConfiguredError(query.state.error)
        ? 15000
        : false,
  });
  const tasks = tasksQ.data?.tasks ?? [];
  const activeTasks = useMemo(() => tasks.filter((t) => !t.deletedAt), [tasksQ.data]);
  const deferredSearch = useDeferredValue(search);
  // 任务视图（看板 / 表格 / 抽屉导航）共用的可见集合：客户端筛选 + 标题搜索。
  const visibleTasks = useMemo(() => {
    const kw = deferredSearch.trim().toLowerCase();
    return activeTasks
      .filter((t) => {
        if (filters.statuses.length > 0 && !filters.statuses.includes(t.status)) return false;
        if (filters.priorities.length > 0 && !filters.priorities.includes(t.priority)) return false;
        if (filters.labels.length > 0 && !t.labels.some((l) => filters.labels.includes(l))) {
          return false;
        }
        if (filters.assignees.length > 0 && !(t.assignee && filters.assignees.includes(t.assignee.id))) {
          return false;
        }
        if (kw && !t.title.toLowerCase().includes(kw)) return false;
        return true;
      })
      .sort(compareTasks);
  }, [activeTasks, filters, deferredSearch]);
  const orderIds = useMemo(() => visibleTasks.map((t) => t.id), [visibleTasks]);
  const tasksFiltered =
    search.trim() !== "" ||
    filters.statuses.length > 0 ||
    filters.priorities.length > 0 ||
    filters.labels.length > 0 ||
    filters.assignees.length > 0;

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
    if (isLoginRequiredError(pq.error) || isServerNotConfiguredError(pq.error)) {
      return (
        <div className="mx-auto max-w-6xl px-4 py-6">
          <TopNav />
          <LoginPrompt
            title="登录后查看项目工作台"
            description="项目任务、资产与协作动态需要登录账号后查看；登录后将自动绑定本机设备。"
          />
        </div>
      );
    }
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

  // 快速创建（看板列「+」/ 表格末行「+」）：只带标题与可选状态；错误抛给调用方就地显示。
  async function createTask(title: string, status: TaskStatus | null) {
    const payload: TaskUpdateInput = { title: title.trim() };
    if (status) payload.status = status;
    await apiPost(`/api/projects/${id}/tasks`, payload);
    invalidate();
  }

  // 批量移入回收站：5 并发分批 DELETE；部分失败不中断其余，汇总进页面错误条。
  async function deleteTasks(taskIds: string[]) {
    setBusy(true);
    setActionError(null);
    let failed = 0;
    let lastError = "";
    const CONCURRENCY = 5;
    for (let i = 0; i < taskIds.length; i += CONCURRENCY) {
      const batch = taskIds.slice(i, i + CONCURRENCY);
      const results = await Promise.allSettled(
        batch.map((taskId) => api(`/api/tasks/${taskId}`, { method: "DELETE" })),
      );
      for (const r of results) {
        if (r.status === "rejected") {
          failed += 1;
          lastError = describeActionError(r.reason);
        }
      }
    }
    setBusy(false);
    if (failed > 0) {
      setActionError(`已删除 ${taskIds.length - failed} 个任务，${failed} 个失败：${lastError}`);
    }
    invalidate();
  }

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

      {/* tab 行（任务视图的工具栏在任务区内，见 TaskToolbar） */}
      <div className="mb-4 flex flex-wrap items-center gap-2 border-b border-zinc-800 pb-2">
        <TabButton active={tab === "tasks"} onClick={() => setTab("tasks")}>
          任务
        </TabButton>
        <TabButton active={tab === "sessions"} onClick={() => setTab("sessions")}>
          会话
        </TabButton>
        <TabButton active={tab === "assets"} onClick={() => setTab("assets")}>
          资产
        </TabButton>
        <TabButton active={tab === "experts"} onClick={() => setTab("experts")}>
          专家
        </TabButton>
        <TabButton active={tab === "skills"} onClick={() => setTab("skills")}>
          技能
        </TabButton>
        <TabButton active={tab === "activity"} onClick={() => setTab("activity")}>
          动态
        </TabButton>
        <TabButton active={tab === "settings"} onClick={() => setTab("settings")}>
          配置
        </TabButton>
      </div>
      {readOnly && (
        <p className="mb-3 rounded-md border border-amber-900 bg-amber-950/40 px-3 py-2 text-xs text-amber-300">
          项目已归档，所有内容只读；写操作（建任务、改状态、配置修改、回收站）都不可用。
        </p>
      )}

      <Suspense fallback={<p className="py-12 text-center text-sm text-zinc-500">加载中…</p>}>
        {tab === "tasks" && (
          <>
            <TaskToolbar
              view={view}
              setView={setView}
              search={search}
              setSearch={setSearch}
              filters={filters}
              setFilters={setFilters}
              tasks={activeTasks}
              trashOpen={trashOpen}
              setTrashOpen={setTrashOpen}
              onCreate={() => setCreateOpen(true)}
            />
            {tasksQ.isLoading && <p className="py-12 text-center text-sm text-zinc-500">加载中…</p>}
            {!tasksQ.isLoading && view === "board" && (
              <BoardView
                tasks={visibleTasks}
                readOnly={readOnly}
                onMove={changeStatus}
                onOpen={setDrawerTaskId}
                onCreate={createTask}
              />
            )}
            {!tasksQ.isLoading && view === "table" && (
              <TableView
                tasks={visibleTasks}
                filtered={tasksFiltered}
                readOnly={readOnly}
                onOpen={setDrawerTaskId}
                onCreate={(title) => createTask(title, null)}
                onDeleteMany={deleteTasks}
              />
            )}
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

        {tab === "sessions" && (
          <ProjectSessions project={project} readOnly={readOnly} onChanged={invalidate} />
        )}

        {tab === "assets" && (
          <ProjectAssets project={project} readOnly={readOnly} onChanged={invalidate} />
        )}

        {tab === "experts" && (
          <ProjectExperts project={project} readOnly={readOnly} onChanged={invalidate} />
        )}

        {tab === "skills" && (
          <ProjectSkills project={project} readOnly={readOnly} onChanged={invalidate} />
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

        {/* 任务抽屉：从看板卡 / 表格行点开；key 换任务时整块重挂（编辑态复位） */}
        {drawerTaskId && (
          <TaskDrawer
            key={drawerTaskId}
            taskId={drawerTaskId}
            project={project}
            orderIds={orderIds}
            onNavigate={setDrawerTaskId}
            onChanged={() => invalidate()}
            onClose={() => setDrawerTaskId(null)}
          />
        )}
      </Suspense>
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

// ---- 任务：工具栏（表格 / 看板共用）----

function TaskToolbar({
  view,
  setView,
  search,
  setSearch,
  filters,
  setFilters,
  tasks,
  trashOpen,
  setTrashOpen,
  onCreate,
}: {
  view: string;
  setView: (v: string) => void;
  search: string;
  setSearch: (s: string) => void;
  filters: TaskFilter;
  setFilters: (f: TaskFilter) => void;
  tasks: TaskSummary[];
  trashOpen: boolean;
  setTrashOpen: (v: boolean) => void;
  onCreate: () => void;
}) {
  return (
    <div className="mb-3 flex flex-wrap items-center gap-2">
      {/* 视图切换 */}
      <div className="flex items-center rounded-md border border-zinc-800 bg-zinc-900/60 p-0.5 text-xs">
        <ViewBtn
          active={view === "table"}
          onClick={() => setView("table")}
          icon={
            <svg viewBox="0 0 16 16" className="h-3.5 w-3.5" fill="none" stroke="currentColor" aria-hidden>
              <rect x="1.5" y="2.5" width="13" height="11" rx="1.5" />
              <path d="M1.5 6h13M6 6v7.5" />
            </svg>
          }
        >
          表格
        </ViewBtn>
        <ViewBtn
          active={view === "board"}
          onClick={() => setView("board")}
          icon={
            <svg viewBox="0 0 16 16" className="h-3.5 w-3.5" fill="currentColor" aria-hidden>
              <rect x="1.5" y="2.5" width="4" height="11" rx="1" />
              <rect x="6.5" y="2.5" width="4" height="7.5" rx="1" />
              <rect x="11.5" y="2.5" width="3" height="9" rx="1" />
            </svg>
          }
        >
          看板
        </ViewBtn>
      </div>
      <span className="ml-auto flex flex-wrap items-center gap-2">
        <FilterPopover filters={filters} setFilters={setFilters} tasks={tasks} />
        <input
          type="search"
          value={search}
          onChange={(e) => setSearch(e.target.value)}
          placeholder="搜索标题…"
          className="w-36 rounded-md border border-zinc-800 bg-zinc-900 px-2.5 py-1 text-xs text-zinc-200 outline-none transition-all placeholder:text-zinc-600 focus:w-52 focus:border-zinc-500"
        />
        <button
          onClick={() => setTrashOpen(!trashOpen)}
          className={trashOpen ? "rounded-md border border-zinc-500 bg-zinc-800 px-2.5 py-1 text-xs text-zinc-100" : btnCls}
          title="已删除任务的回收站（删除与恢复在归档后不可用）"
        >
          回收站
        </button>
        <button
          onClick={onCreate}
          className="rounded-md bg-emerald-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-emerald-500"
        >
          添加
        </button>
      </span>
    </div>
  );
}

function ViewBtn({
  active,
  onClick,
  icon,
  children,
}: {
  active: boolean;
  onClick: () => void;
  icon: ReactNode;
  children: ReactNode;
}) {
  return (
    <button
      onClick={onClick}
      className={`flex items-center gap-1 rounded px-2 py-1 transition-colors ${
        active ? "bg-zinc-100 font-medium text-zinc-900" : "text-zinc-400 hover:text-zinc-100"
      }`}
    >
      {icon}
      {children}
    </button>
  );
}

// 筛选弹层：状态 / 优先级 / 标签 / 处理人四个维度的多选 chip，纯客户端过滤。
function FilterPopover({
  filters,
  setFilters,
  tasks,
}: {
  filters: TaskFilter;
  setFilters: (f: TaskFilter) => void;
  tasks: TaskSummary[];
}) {
  const [open, setOpen] = useState(false);

  const labels = useMemo(() => {
    const set = new Set<string>();
    tasks.forEach((t) => t.labels.forEach((l) => set.add(l)));
    return [...set].sort();
  }, [tasks]);
  const assignees = useMemo(() => {
    const map = new Map<string, string>();
    tasks.forEach((t) => {
      if (t.assignee) map.set(t.assignee.id, t.assignee.username);
    });
    return [...map.entries()].map(([uid, username]) => ({ uid, username }));
  }, [tasks]);
  const count =
    filters.statuses.length +
    filters.priorities.length +
    filters.labels.length +
    filters.assignees.length;

  function toggle<T>(list: T[], v: T): T[] {
    return list.includes(v) ? list.filter((x) => x !== v) : [...list, v];
  }

  return (
    <span className="relative">
      <button
        onClick={() => setOpen((v) => !v)}
        className={count > 0 ? "rounded-md border border-sky-700 bg-sky-950/60 px-2.5 py-1 text-xs text-sky-300" : btnCls}
      >
        筛选{count > 0 ? ` · ${count}` : ""}
      </button>
      {open && (
        <>
          <div className="fixed inset-0 z-40" onClick={() => setOpen(false)} />
          <div className="absolute right-0 z-50 mt-1 w-64 space-y-3 rounded-lg border border-zinc-700 bg-zinc-950 p-3 text-xs shadow-xl">
            <div>
              <p className="mb-1.5 text-zinc-500">状态</p>
              <div className="flex flex-wrap gap-1.5">
                {TASK_STATUSES.map((s) => (
                  <CheckChip
                    key={s}
                    checked={filters.statuses.includes(s)}
                    label={STATUS_LABEL[s]}
                    onClick={() => setFilters({ ...filters, statuses: toggle(filters.statuses, s) })}
                  />
                ))}
              </div>
            </div>
            <div>
              <p className="mb-1.5 text-zinc-500">优先级</p>
              <div className="flex flex-wrap gap-1.5">
                {PRIORITIES.map((p) => (
                  <CheckChip
                    key={p}
                    checked={filters.priorities.includes(p)}
                    label={PRIORITY_LABEL[p]}
                    onClick={() => setFilters({ ...filters, priorities: toggle(filters.priorities, p) })}
                  />
                ))}
              </div>
            </div>
            <div>
              <p className="mb-1.5 text-zinc-500">标签</p>
              {labels.length === 0 ? (
                <p className="text-zinc-600">还没有标签</p>
              ) : (
                <div className="flex flex-wrap gap-1.5">
                  {labels.map((l) => (
                    <CheckChip
                      key={l}
                      checked={filters.labels.includes(l)}
                      label={l}
                      onClick={() => setFilters({ ...filters, labels: toggle(filters.labels, l) })}
                    />
                  ))}
                </div>
              )}
            </div>
            <div>
              <p className="mb-1.5 text-zinc-500">处理人</p>
              {assignees.length === 0 ? (
                <p className="text-zinc-600">还没有指派</p>
              ) : (
                <div className="flex flex-wrap gap-1.5">
                  {assignees.map((a) => (
                    <CheckChip
                      key={a.uid}
                      checked={filters.assignees.includes(a.uid)}
                      label={`@${a.username}`}
                      onClick={() => setFilters({ ...filters, assignees: toggle(filters.assignees, a.uid) })}
                    />
                  ))}
                </div>
              )}
            </div>
            {count > 0 && (
              <button
                onClick={() => setFilters(EMPTY_FILTER)}
                className="text-[11px] text-sky-400 hover:underline"
              >
                清除全部筛选
              </button>
            )}
          </div>
        </>
      )}
    </span>
  );
}

function CheckChip({
  checked,
  label,
  onClick,
}: {
  checked: boolean;
  label: string;
  onClick: () => void;
}) {
  return (
    <button
      onClick={onClick}
      className={`rounded-full border px-2 py-0.5 text-[11px] transition-colors ${
        checked
          ? "border-sky-700 bg-sky-950/60 text-sky-300"
          : "border-zinc-700 text-zinc-400 hover:border-zinc-500 hover:text-zinc-200"
      }`}
    >
      {checked ? "✓ " : ""}
      {label}
    </button>
  );
}

// ---- 任务：看板 ----

function BoardView({
  tasks,
  readOnly,
  onMove,
  onOpen,
  onCreate,
}: {
  tasks: TaskSummary[];
  readOnly: boolean;
  onMove: (taskId: string, status: TaskStatus) => Promise<void>;
  onOpen: (taskId: string) => void;
  onCreate: (title: string, status: TaskStatus | null) => Promise<void>;
}) {
  const [dragId, setDragId] = useState<string | null>(null);
  const [overCol, setOverCol] = useState<TaskStatus | null>(null);
  // 列内快建：quickCol = 正在输入的列。
  const [quickCol, setQuickCol] = useState<TaskStatus | null>(null);
  const [quickTitle, setQuickTitle] = useState("");
  const [creating, setCreating] = useState(false);
  const [quickError, setQuickError] = useState<string | null>(null);

  function onDragStart(e: DragEvent<HTMLDivElement>, t: TaskSummary) {
    e.dataTransfer.setData("text/plain", t.id);
    setDragId(t.id);
  }
  function onDrop(e: DragEvent<HTMLDivElement>, status: TaskStatus) {
    e.preventDefault();
    const tid = e.dataTransfer.getData("text/plain") || dragId;
    setDragId(null);
    setOverCol(null);
    if (!tid) return;
    const t = tasks.find((x) => x.id === tid);
    if (t && t.status !== status) void onMove(tid, status);
  }

  async function submitQuick(status: TaskStatus) {
    const title = quickTitle.trim();
    if (!title || creating) return;
    setCreating(true);
    setQuickError(null);
    try {
      await onCreate(title, status);
      setQuickTitle(""); // 成功后清空并保留输入框，方便连续建卡
    } catch (err) {
      setQuickError(describeActionError(err));
    } finally {
      setCreating(false);
    }
  }

  return (
    <div className="grid grid-cols-1 gap-3 md:grid-cols-2 xl:grid-cols-4">
      {TASK_STATUSES.map((status) => {
        const col = tasks.filter((t) => t.status === status);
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
              <StatusIcon status={status} className="h-3.5 w-3.5" />
              <span className={`text-xs font-medium ${STATUS_TEXT[status]}`}>
                {STATUS_LABEL[status]}
              </span>
              <span className="text-xs text-zinc-600">{col.length}</span>
              {!readOnly && (
                <button
                  title="在此列新建任务"
                  onClick={() => {
                    setQuickCol(quickCol === status ? null : status);
                    setQuickTitle("");
                    setQuickError(null);
                  }}
                  className="ml-auto rounded p-0.5 text-zinc-500 transition-colors hover:bg-zinc-800 hover:text-zinc-200"
                >
                  <svg viewBox="0 0 16 16" className="h-3.5 w-3.5" fill="none" stroke="currentColor" strokeWidth="1.6" aria-hidden>
                    <path d="M8 3v10M3 8h10" strokeLinecap="round" />
                  </svg>
                </button>
              )}
            </div>
            {quickCol === status && !readOnly && (
              <div className="mb-2 rounded-lg border border-zinc-700 bg-zinc-900 px-2 py-1.5">
                <input
                  autoFocus
                  value={quickTitle}
                  disabled={creating}
                  onChange={(e) => setQuickTitle(e.target.value)}
                  placeholder="标题，回车创建"
                  onKeyDown={(e) => {
                    if (e.key === "Enter") void submitQuick(status);
                    if (e.key === "Escape") setQuickCol(null);
                  }}
                  className="w-full bg-transparent text-xs text-zinc-200 outline-none placeholder:text-zinc-600"
                />
                {quickError && <p className="mt-1 text-[10px] text-red-400">{quickError}</p>}
              </div>
            )}
            <div className="space-y-2">
              {col.map((t) => (
                <TaskCard
                  key={t.id}
                  task={t}
                  draggable={!readOnly}
                  onDragStart={(e) => onDragStart(e, t)}
                  onOpen={() => onOpen(t.id)}
                />
              ))}
              {col.length === 0 && (
                <p className="py-6 text-center text-xs text-zinc-600">暂无事项</p>
              )}
            </div>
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
  onOpen,
}: {
  task: TaskSummary;
  draggable: boolean;
  onDragStart: (e: DragEvent<HTMLDivElement>) => void;
  onOpen: () => void;
}) {
  return (
    <div
      role="button"
      tabIndex={0}
      draggable={draggable}
      onDragStart={onDragStart}
      onClick={onOpen}
      onKeyDown={(e) => {
        if (e.key === "Enter") onOpen();
      }}
      className="cursor-pointer rounded-lg border border-zinc-800 bg-zinc-900/80 px-2.5 py-2 transition-colors hover:border-zinc-600"
    >
      <p className="line-clamp-2 text-sm leading-5 text-zinc-100">{task.title}</p>
      <div className="mt-1.5 flex flex-wrap items-center gap-1">
        <StatusPill status={task.status} />
        <PriorityPill priority={task.priority} />
      </div>
      {task.labels.length > 0 && (
        <div className="mt-1 flex flex-wrap gap-1">
          {task.labels.map((l) => (
            <LabelPill key={l} label={l} />
          ))}
        </div>
      )}
      <div className="mt-2 flex items-center">
        {task.assignee ? (
          <Avatar username={task.assignee.username} size="sm" />
        ) : (
          <span className="h-4 w-4 rounded-full border border-dashed border-zinc-700" title="未指派" />
        )}
        <span className="ml-auto text-[10px] text-zinc-500">
          {formatRelativeTime(task.lastActivityAt || task.updatedAt)}
        </span>
      </div>
    </div>
  );
}

// ---- 任务：表格 ----

function TableView({
  tasks,
  filtered,
  readOnly,
  onOpen,
  onCreate,
  onDeleteMany,
}: {
  tasks: TaskSummary[];
  filtered: boolean; // 是否有筛选 / 搜索生效（空结果文案区分）
  readOnly: boolean;
  onOpen: (taskId: string) => void;
  onCreate: (title: string) => Promise<void>;
  onDeleteMany: (taskIds: string[]) => Promise<void>;
}) {
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [confirmOpen, setConfirmOpen] = useState(false);
  const [deleting, setDeleting] = useState(false);
  // 末行内联快建。
  const [quickTitle, setQuickTitle] = useState("");
  const [creating, setCreating] = useState(false);
  const [quickError, setQuickError] = useState<string | null>(null);

  // visibleTasks 已在父组件按 compareTasks 排好序，不再重复排序。
  const sorted = tasks;
  const allChecked = sorted.length > 0 && sorted.every((t) => selected.has(t.id));

  function toggleOne(taskId: string) {
    setSelected((prev) => {
      const next = new Set(prev);
      if (next.has(taskId)) next.delete(taskId);
      else next.add(taskId);
      return next;
    });
  }
  function toggleAll() {
    setSelected(allChecked ? new Set() : new Set(sorted.map((t) => t.id)));
  }

  async function quickCreate() {
    const title = quickTitle.trim();
    if (!title || creating) return;
    setCreating(true);
    setQuickError(null);
    try {
      await onCreate(title);
      setQuickTitle("");
    } catch (err) {
      setQuickError(describeActionError(err));
    } finally {
      setCreating(false);
    }
  }

  async function deleteSelected() {
    setDeleting(true);
    try {
      await onDeleteMany([...selected]);
      setSelected(new Set());
      setConfirmOpen(false);
    } finally {
      setDeleting(false);
    }
  }

  if (sorted.length === 0) {
    // 空列表也保留表头与末行「+」快建（新建的项目不该没有入口）。
    return (
      <div className="overflow-x-auto rounded-xl border border-zinc-800">
        <table className="w-full text-left text-xs">
          <thead className="bg-zinc-900/60 text-zinc-500">
            <tr>
              <th className="w-8 py-2 pl-3 pr-1" />
              <th className="w-10 px-2 py-2 font-medium">#</th>
              <th className="px-2 py-2 font-medium">标题</th>
              <th className="px-2 py-2 font-medium">状态</th>
              <th className="px-2 py-2 font-medium">处理人</th>
              <th className="px-2 py-2 font-medium">优先级</th>
              <th className="px-2 py-2 font-medium">标签</th>
              <th className="px-2 py-2 font-medium">附件</th>
              <th className="px-2 py-2 font-medium">开始日期</th>
              <th className="px-2 py-2 font-medium">截止日期</th>
              <th className="px-2 py-2 font-medium">创建时间</th>
              <th className="px-2 py-2 font-medium">更新时间</th>
            </tr>
          </thead>
          <tbody>
            <tr className="border-t border-zinc-800">
              <td colSpan={12} className="py-10 text-center text-sm text-zinc-500">
                {filtered ? "没有符合筛选条件的任务" : "还没有任务"}
              </td>
            </tr>
            {!readOnly && (
              <tr className="border-t border-zinc-800">
                <td className="py-1.5 pl-3 pr-1 text-center text-zinc-500">+</td>
                <td colSpan={11} className="px-2 py-1.5">
                  <input
                    value={quickTitle}
                    disabled={creating}
                    onChange={(e) => setQuickTitle(e.target.value)}
                    onKeyDown={(e) => {
                      if (e.key === "Enter") void quickCreate();
                    }}
                    placeholder="输入标题后回车，快速创建任务"
                    className="w-full bg-transparent text-sm text-zinc-200 outline-none placeholder:text-zinc-600"
                  />
                  {quickError && <p className="pb-1 text-[10px] text-red-400">{quickError}</p>}
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>
    );
  }

  return (
    <div>
      {selected.size > 0 && (
        <div className="mb-2 flex items-center gap-3 rounded-lg border border-zinc-700 bg-zinc-900 px-3 py-2 text-xs">
          <span className="text-zinc-300">已选择 {selected.size} 项</span>
          {!readOnly && (
            <button
              onClick={() => setConfirmOpen(true)}
              disabled={deleting}
              className="rounded-md border border-red-900 px-2 py-1 text-red-300 transition-colors hover:bg-red-950/50 disabled:opacity-40"
            >
              移入回收站
            </button>
          )}
          <button
            onClick={() => setSelected(new Set())}
            disabled={deleting}
            className="text-zinc-500 transition-colors hover:text-zinc-300 disabled:opacity-40"
          >
            取消选择
          </button>
        </div>
      )}
      <div className="overflow-x-auto rounded-xl border border-zinc-800">
        <table className="w-full text-left text-xs">
          <thead className="bg-zinc-900/60 text-zinc-500">
            <tr>
              <th className="w-8 py-2 pl-3 pr-1">
                <input
                  type="checkbox"
                  checked={allChecked}
                  onChange={toggleAll}
                  aria-label="全选"
                  className="h-3.5 w-3.5 accent-emerald-600"
                />
              </th>
              <th className="w-10 px-2 py-2 font-medium">#</th>
              <th className="px-2 py-2 font-medium">标题</th>
              <th className="px-2 py-2 font-medium">状态</th>
              <th className="px-2 py-2 font-medium">处理人</th>
              <th className="px-2 py-2 font-medium">优先级</th>
              <th className="px-2 py-2 font-medium">标签</th>
              <th className="px-2 py-2 font-medium">附件</th>
              <th className="px-2 py-2 font-medium">开始日期</th>
              <th className="px-2 py-2 font-medium">截止日期</th>
              <th className="px-2 py-2 font-medium">创建时间</th>
              <th className="px-2 py-2 font-medium">更新时间</th>
            </tr>
          </thead>
          <tbody>
            {sorted.map((t, i) => (
              <tr
                key={t.id}
                onClick={() => onOpen(t.id)}
                className="cursor-pointer border-t border-zinc-800 transition-colors hover:bg-zinc-900/40"
              >
                <td className="py-2 pl-3 pr-1 align-middle" onClick={(e) => e.stopPropagation()}>
                  <input
                    type="checkbox"
                    checked={selected.has(t.id)}
                    onChange={() => toggleOne(t.id)}
                    aria-label={`选择 ${t.title}`}
                    className="h-3.5 w-3.5 accent-emerald-600"
                  />
                </td>
                <td className="px-2 py-2 text-zinc-600">{i + 1}</td>
                <td className="max-w-[18rem] truncate px-2 py-2 text-zinc-200" title={t.title}>
                  {t.title}
                </td>
                <td className="px-2 py-2">
                  <StatusPill status={t.status} />
                </td>
                <td className="px-2 py-2">
                  {t.assignee ? (
                    <span className="inline-flex max-w-[10rem] items-center gap-1.5 text-zinc-300">
                      <Avatar username={t.assignee.username} size="sm" />
                      <span className="truncate">
                        {t.assignee.displayName || t.assignee.username}
                      </span>
                    </span>
                  ) : (
                    <span className="text-zinc-600">—</span>
                  )}
                </td>
                <td className="px-2 py-2">
                  <PriorityPill priority={t.priority} />
                </td>
                <td className="px-2 py-2">
                  <div className="flex max-w-[10rem] flex-wrap gap-1">
                    {t.labels.map((l) => (
                      <LabelPill key={l} label={l} />
                    ))}
                  </div>
                </td>
                <td className="px-2 py-2 text-zinc-500">{t.attachmentCount ?? 0}</td>
                <td className="whitespace-nowrap px-2 py-2 text-zinc-400">
                  {t.startAt ? formatDate(t.startAt) : "—"}
                </td>
                <td className="whitespace-nowrap px-2 py-2 text-zinc-400">
                  {t.dueAt ? formatDate(t.dueAt) : "—"}
                </td>
                <td className="whitespace-nowrap px-2 py-2 text-zinc-500">
                  {formatDateTime(t.createdAt)}
                </td>
                <td
                  className="whitespace-nowrap px-2 py-2 text-zinc-500"
                  title={formatDateTime(t.lastActivityAt || t.updatedAt)}
                >
                  {formatRelativeTime(t.lastActivityAt || t.updatedAt)}
                </td>
              </tr>
            ))}
            {!readOnly && (
              <tr className="border-t border-zinc-800">
                <td className="py-1.5 pl-3 pr-1 text-center text-zinc-500">+</td>
                <td colSpan={11} className="px-2 py-1.5">
                  <input
                    value={quickTitle}
                    disabled={creating}
                    onChange={(e) => setQuickTitle(e.target.value)}
                    onKeyDown={(e) => {
                      if (e.key === "Enter") void quickCreate();
                    }}
                    placeholder="输入标题后回车，快速创建任务"
                    className="w-full bg-transparent text-sm text-zinc-200 outline-none placeholder:text-zinc-600"
                  />
                  {quickError && <p className="pb-1 text-[10px] text-red-400">{quickError}</p>}
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>

      {confirmOpen && (
        <ConfirmDialog
          danger
          title="移入回收站"
          body={`确定把选中的 ${selected.size} 个任务移入回收站？`}
          confirmLabel="移入回收站"
          busy={deleting}
          onCancel={() => setConfirmOpen(false)}
          onConfirm={deleteSelected}
        />
      )}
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
    // 仅在加载页数 <= 2 时自动轮询，防止向下翻多页后每次定时按序串行重拉全部 N 页。
    refetchInterval: (query) => ((query.state.data?.pages.length ?? 0) <= 2 ? 15000 : false),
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
