// 任务抽屉（目标形态 WorkBuddy 风格）：从任务 tab 的卡片 / 表格行点开，
// 固定右侧面板 + 遮罩，不跳页。左区 = 标题（就地编辑）/ 描述 / 附件 / 动态 / 评论；
// 右栏 = 状态、处理人、开始日期、截止日期、优先级、标签（就地编辑，改完即 PATCH，
// 控件回显服务端值）。顶部 = 详情页链接、上一个 / 下一个（当前集合内导航）、关闭。
// 任务详情 10s 轮询、动态 15s 轮询；所有写操作失败都显示在抽屉内的错误条里。
// 子待办不做（此前已裁决，不放占位）。

import { useEffect, useMemo, useRef, useState, type FormEvent, type ReactNode } from "react";
import { useInfiniteQuery, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "react-router-dom";
import { api, apiPost, ApiError, fetchMe } from "../api";
import type {
  AttachmentRejection,
  CollabEvent,
  Project,
  TaskDetail,
  TaskPriority,
  TaskStatus,
  TaskUpdateInput,
  ValidationError,
} from "../types";
import {
  formatRelativeTime,
  fromDateInputValue,
  toDateInputValue,
} from "../lib/format";
import {
  PRIORITIES,
  PRIORITY_LABEL,
  STATUS_LABEL,
  TASK_STATUSES,
  describeEvent,
} from "../lib/collab";
import { PRIORITY_PILL, STATUS_PILL } from "../lib/ui";
import { Avatar, LabelPill, Pill, StatusIcon } from "./Pill";
import { Markdown } from "./renderers/markdown";
import TaskCollaborators from "./TaskCollaborators";

// 与 pages/Task.tsx 同口径的错误翻译（抽屉内自包含）。
function describeActionError(err: unknown): string {
  if (err instanceof ApiError) {
    if (err.code === "read_only") return "项目已归档，处于只读状态";
    if (err.code === "forbidden") return "没有权限执行这个操作";
    if (err.code === "not_found") return "对象不存在（可能已被删除或解除）";
    if (err.code === "body_too_large") return "文件超过大小上限（单文件 10 MiB）";
    if (err.code === "attachment_limit") return "附件数量或总大小超出上限（100 个 / 50 MiB）";
    if (err.code === "attachment_rejected") {
      const d = err.detail as AttachmentRejection | undefined;
      const where = d?.line ? `（第 ${d.line} 行）` : "";
      return `文件被安全闸门拒绝${where}：${d?.reason ?? "命中敏感规则"}`;
    }
    if (err.code === "validation_failed" && Array.isArray(err.detail)) {
      const items = (err.detail as ValidationError[]).map((v) => `${v.field}: ${v.reason}`);
      if (items.length > 0) return items.join("；");
    }
    return `操作失败（${err.code}）`;
  }
  return err instanceof Error ? err.message : "操作失败";
}

const iconBtnCls =
  "rounded-md p-1.5 text-zinc-500 transition-colors hover:bg-zinc-800 hover:text-zinc-200 disabled:cursor-not-allowed disabled:opacity-30 disabled:hover:bg-transparent disabled:hover:text-zinc-500";

// 顶部条的小图标按钮（SVG 线性图标）。
function IconBtn({
  title,
  onClick,
  disabled,
  children,
}: {
  title: string;
  onClick?: () => void;
  disabled?: boolean;
  children: ReactNode;
}) {
  return (
    <button type="button" title={title} onClick={onClick} disabled={disabled} className={iconBtnCls}>
      {children}
    </button>
  );
}

function Svg({ d, children }: { d?: string; children?: ReactNode }) {
  return (
    <svg
      viewBox="0 0 24 24"
      className="h-4 w-4"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.8"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden
    >
      {d && <path d={d} />}
      {children}
    </svg>
  );
}

// 右栏字段行：左标签 + 右控件。
function RailRow({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex items-center gap-2">
      <span className="w-14 shrink-0 text-xs text-zinc-500">{label}</span>
      <div className="min-w-0 flex-1">{children}</div>
    </div>
  );
}

// 伪 pill 下拉：底色是当前值的 pill 配色，透明的原生 select 铺在上面（点开即原生菜单）。
function PillSelect({
  value,
  options,
  pillClass,
  onChange,
  disabled,
  ariaLabel,
  children,
}: {
  value: string;
  options: { value: string; label: string }[];
  pillClass: string;
  onChange: (v: string) => void;
  disabled?: boolean;
  ariaLabel: string;
  children: ReactNode;
}) {
  return (
    <Pill className={`relative ${pillClass} ${disabled ? "opacity-60" : ""}`}>
      {children}
      <svg viewBox="0 0 24 24" className="h-3 w-3 opacity-70" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden>
        <path d="M6 9l6 6 6-6" />
      </svg>
      <select
        value={value}
        onChange={(e) => onChange(e.target.value)}
        disabled={disabled}
        aria-label={ariaLabel}
        className="absolute inset-0 cursor-pointer opacity-0"
      >
        {options.map((o) => (
          <option key={o.value} value={o.value}>
            {o.label}
          </option>
        ))}
      </select>
    </Pill>
  );
}

export default function TaskDrawer({
  taskId,
  project,
  orderIds,
  onNavigate,
  onChanged,
  onClose,
}: {
  taskId: string;
  project: Project;
  orderIds: string[]; // 当前看板 / 表格集合（过滤排序后）的任务号，供上一个 / 下一个导航
  onNavigate: (taskId: string) => void;
  onChanged: () => void; // 任何写操作后让页面刷新集合
  onClose: () => void;
}) {
  const queryClient = useQueryClient();
  const q = useQuery({
    queryKey: ["task", taskId],
    queryFn: () => api<TaskDetail>(`/api/tasks/${taskId}`),
    refetchInterval: 10000,
  });
  const meQ = useQuery({ queryKey: ["me"], queryFn: fetchMe, retry: false });
  const meId = meQ.data?.user.id;

  const [error, setError] = useState<string | null>(null);
  const readOnly = !!project.archivedAt || !!q.data?.deletedAt;
  const isProjectAdmin = project.role === "admin";
  const members = project.members;

  const commentsRef = useRef<HTMLDivElement | null>(null);

  // Esc 关闭抽屉。
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);

  // 事件 data 里只存 user_id，用项目成员表解析。
  const nameOf = useMemo(() => {
    const map = new Map(members.map((m) => [m.id, m.username]));
    return (id: string) => map.get(id);
  }, [members]);

  const idx = orderIds.indexOf(taskId);
  const canPrev = idx > 0;
  const canNext = idx >= 0 && idx < orderIds.length - 1;

  function invalidateLocal() {
    queryClient.invalidateQueries({ queryKey: ["task", taskId] });
    queryClient.invalidateQueries({ queryKey: ["events", "task", taskId] });
    onChanged();
  }

  // 统一的 PATCH：失败写进抽屉错误条（不白屏），成功后刷新抽屉 + 页面集合。
  async function patch(fields: TaskUpdateInput): Promise<boolean> {
    setError(null);
    try {
      await api(`/api/tasks/${taskId}`, {
        method: "PATCH",
        body: JSON.stringify(fields),
      });
      invalidateLocal();
      return true;
    } catch (err) {
      setError(describeActionError(err));
      return false;
    }
  }

  const t = q.data;

  return (
    <div
      className="fixed inset-0 z-50 flex justify-end bg-black/60"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="flex h-full w-full max-w-[720px] flex-col border-l border-zinc-800 bg-zinc-950 shadow-2xl">
        {/* 顶部：详情页链接 / 上一个 / 下一个 · 评论定位 · 关闭 */}
        <div className="flex shrink-0 items-center gap-0.5 border-b border-zinc-800 px-2 py-1.5">
          <Link to={`/tasks/${taskId}`} title="在详情页打开" className={iconBtnCls}>
            <Svg d="M7 17L17 7M9 7h8v8" />
          </Link>
          <IconBtn title="上一个任务" disabled={!canPrev} onClick={() => canPrev && onNavigate(orderIds[idx - 1])}>
            <Svg d="M18 15l-6-6-6 6" />
          </IconBtn>
          <IconBtn title="下一个任务" disabled={!canNext} onClick={() => canNext && onNavigate(orderIds[idx + 1])}>
            <Svg d="M6 9l6 6 6-6" />
          </IconBtn>
          <span className="ml-auto" />
          <IconBtn
            title="跳到评论"
            onClick={() => commentsRef.current?.scrollIntoView({ behavior: "smooth", block: "start" })}
          >
            <Svg d="M21 11.5a8.38 8.38 0 0 1-8.5 8.5 8.5 8.5 0 0 1-3.5-.8L3 21l1.8-5.5a8.38 8.38 0 0 1-.8-3.5 8.5 8.5 0 0 1 8.5-8.5 8.38 8.38 0 0 1 8.5 8z" />
          </IconBtn>
          <IconBtn title="关闭" onClick={onClose}>
            <Svg d="M18 6L6 18M6 6l12 12" />
          </IconBtn>
        </div>

        {error && (
          <p className="mx-4 mt-2 shrink-0 rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-xs text-red-300">
            {error}
          </p>
        )}

        {q.isLoading && (
          <div className="flex flex-1 items-center justify-center text-sm text-zinc-500">加载中…</div>
        )}

        {q.error && (
          <div className="flex flex-1 flex-col items-center justify-center gap-3">
            <p className="text-sm text-red-400">
              {q.error instanceof ApiError && q.error.status === 404
                ? "任务不存在或无权查看"
                : "任务加载失败，请刷新重试"}
            </p>
            <button
              onClick={onClose}
              className="rounded-md border border-zinc-700 px-3 py-1.5 text-xs text-zinc-300 hover:border-zinc-500"
            >
              关闭抽屉
            </button>
          </div>
        )}

        {t && (
          <div className="flex min-h-0 flex-1">
            {/* 左区：标题 / 描述 / 附件 / 动态 / 评论 */}
            <div className="min-w-0 flex-1 overflow-y-auto px-5 py-4">
              <TitleBlock title={t.title} readOnly={readOnly} onPatch={patch} />

              <div className="mt-3">
                <DescriptionBlock body={t.body} readOnly={readOnly} onPatch={patch} />
              </div>

              <div className="mt-4">
                <AttachmentBlock task={t} meId={meId} isProjectAdmin={isProjectAdmin} readOnly={readOnly} onChanged={invalidateLocal} onError={setError} />
              </div>

              <div className="mt-4">
                <TaskCollaborators
                  taskId={t.id}
                  project={project}
                  readOnly={readOnly}
                  onChanged={invalidateLocal}
                />
              </div>

              <div className="mt-5 border-t border-zinc-800 pt-4">
                <EventsBlock taskId={taskId} nameOf={nameOf} />
              </div>

              <div ref={commentsRef} className="mt-5 scroll-mt-2 border-t border-zinc-800 pt-4">
                <CommentsBlock task={t} meId={meId} isProjectAdmin={isProjectAdmin} readOnly={readOnly} onChanged={invalidateLocal} onError={setError} />
              </div>
            </div>

            {/* 右栏：字段就地编辑 */}
            <div className="w-52 shrink-0 space-y-3.5 overflow-y-auto border-l border-zinc-800 px-3.5 py-4">
              <RailRow label="状态">
                <PillSelect
                  ariaLabel="状态"
                  value={t.status}
                  disabled={readOnly}
                  pillClass={STATUS_PILL[t.status]}
                  options={TASK_STATUSES.map((s) => ({ value: s, label: STATUS_LABEL[s] }))}
                  onChange={(v) => void patch({ status: v as TaskStatus })}
                >
                  <StatusIcon status={t.status} className="h-3 w-3" />
                  {STATUS_LABEL[t.status]}
                </PillSelect>
              </RailRow>

              <RailRow label="处理人">
                <span className="relative inline-flex max-w-full items-center gap-1.5 rounded-full bg-zinc-800/70 py-0.5 pl-0.5 pr-2 text-xs text-zinc-300">
                  {t.assignee ? (
                    <>
                      <Avatar username={t.assignee.username} size="sm" />
                      <span className="truncate">{t.assignee.displayName || t.assignee.username}</span>
                    </>
                  ) : (
                    <span className="py-0.5 pl-2 text-zinc-500">未指派</span>
                  )}
                  <select
                    value={t.assignee?.id ?? ""}
                    disabled={readOnly}
                    aria-label="处理人"
                    onChange={(e) => void patch({ assigneeId: e.target.value })}
                    className="absolute inset-0 cursor-pointer rounded-full opacity-0"
                  >
                    <option value="">未指派</option>
                    {members.map((m) => (
                      <option key={m.id} value={m.id}>
                        {m.displayName || m.username}（@{m.username}）
                      </option>
                    ))}
                  </select>
                </span>
              </RailRow>

              <RailRow label="开始日期">
                <input
                  type="date"
                  value={toDateInputValue(t.startAt)}
                  disabled={readOnly}
                  aria-label="开始日期"
                  style={{ colorScheme: "dark" }}
                  onChange={(e) => void patch({ startAt: fromDateInputValue(e.target.value) })}
                  className="w-full rounded-md border border-zinc-800 bg-zinc-900 px-1.5 py-1 text-xs text-zinc-200 outline-none focus:border-zinc-500 disabled:opacity-60"
                />
              </RailRow>

              <RailRow label="截止日期">
                <input
                  type="date"
                  value={toDateInputValue(t.dueAt)}
                  disabled={readOnly}
                  aria-label="截止日期"
                  style={{ colorScheme: "dark" }}
                  onChange={(e) => void patch({ dueAt: fromDateInputValue(e.target.value) })}
                  className="w-full rounded-md border border-zinc-800 bg-zinc-900 px-1.5 py-1 text-xs text-zinc-200 outline-none focus:border-zinc-500 disabled:opacity-60"
                />
              </RailRow>

              <RailRow label="优先级">
                <PillSelect
                  ariaLabel="优先级"
                  value={t.priority}
                  disabled={readOnly}
                  pillClass={PRIORITY_PILL[t.priority]}
                  options={PRIORITIES.map((p) => ({ value: p, label: PRIORITY_LABEL[p] }))}
                  onChange={(v) => void patch({ priority: v as TaskPriority })}
                >
                  {PRIORITY_LABEL[t.priority]}
                </PillSelect>
              </RailRow>

              <RailRow label="标签">
                <LabelsEditor labels={t.labels} readOnly={readOnly} onPatch={patch} />
              </RailRow>

              <RailRow label="创建">
                <span className="text-xs text-zinc-500">
                  {t.createdBy ? `@${t.createdBy.username} · ` : ""}
                  {formatRelativeTime(t.createdAt)}
                </span>
              </RailRow>
            </div>
          </div>
        )}
      </div>
    </div>
  );
}

// ---- 左区：标题（就地编辑）----

function TitleBlock({
  title,
  readOnly,
  onPatch,
}: {
  title: string;
  readOnly: boolean;
  onPatch: (fields: TaskUpdateInput) => Promise<boolean>;
}) {
  const [editing, setEditing] = useState(false);
  const [value, setValue] = useState(title);
  const [busy, setBusy] = useState(false);

  async function save() {
    const v = value.trim();
    if (!v || v === title) {
      setEditing(false);
      setValue(title);
      return;
    }
    setBusy(true);
    const ok = await onPatch({ title: v });
    setBusy(false);
    if (ok) setEditing(false);
  }

  if (editing) {
    return (
      <input
        autoFocus
        value={value}
        disabled={busy}
        onChange={(e) => setValue(e.target.value)}
        onBlur={() => void save()}
        onKeyDown={(e) => {
          if (e.key === "Enter") void save();
          if (e.key === "Escape") {
            setValue(title);
            setEditing(false);
          }
        }}
        className="w-full rounded-md border border-zinc-600 bg-zinc-900 px-2 py-1.5 text-lg font-semibold text-zinc-100 outline-none focus:border-zinc-400"
      />
    );
  }
  return (
    <h2
      onClick={() => !readOnly && (setValue(title), setEditing(true))}
      title={readOnly ? undefined : "点击编辑标题"}
      className={`text-lg font-semibold leading-6 text-zinc-100 ${readOnly ? "" : "cursor-text rounded hover:bg-zinc-900/60"}`}
    >
      {title}
    </h2>
  );
}

// ---- 左区：描述（正文；无则「添加描述」占位）----

function DescriptionBlock({
  body,
  readOnly,
  onPatch,
}: {
  body: string;
  readOnly: boolean;
  onPatch: (fields: TaskUpdateInput) => Promise<boolean>;
}) {
  const [editing, setEditing] = useState(false);
  const [value, setValue] = useState(body);
  const [busy, setBusy] = useState(false);

  async function save() {
    setBusy(true);
    const ok = await onPatch({ body: value });
    setBusy(false);
    if (ok) setEditing(false);
  }

  if (editing) {
    return (
      <div>
        <textarea
          autoFocus
          value={value}
          disabled={busy}
          rows={5}
          onChange={(e) => setValue(e.target.value)}
          placeholder="背景与目标、输入资料的路径、依赖…（Markdown）"
          className="w-full rounded-md border border-zinc-700 bg-zinc-900 px-2.5 py-2 text-sm text-zinc-200 outline-none focus:border-zinc-500"
        />
        <div className="mt-1.5 flex gap-2">
          <button
            onClick={() => void save()}
            disabled={busy}
            className="rounded-md bg-emerald-600 px-3 py-1 text-xs font-medium text-white hover:bg-emerald-500 disabled:opacity-40"
          >
            {busy ? "保存中…" : "保存"}
          </button>
          <button
            onClick={() => {
              setValue(body);
              setEditing(false);
            }}
            disabled={busy}
            className="rounded-md border border-zinc-700 px-3 py-1 text-xs text-zinc-300 hover:border-zinc-500 disabled:opacity-40"
          >
            取消
          </button>
        </div>
      </div>
    );
  }
  if (body) {
    return (
      <div
        onClick={() => !readOnly && (setValue(body), setEditing(true))}
        title={readOnly ? undefined : "点击编辑描述"}
        className={`rounded-md text-sm leading-6 text-zinc-300 ${readOnly ? "" : "cursor-text hover:bg-zinc-900/60"}`}
      >
        <Markdown text={body} />
      </div>
    );
  }
  return readOnly ? (
    <p className="text-sm text-zinc-600">没有描述</p>
  ) : (
    <button
      onClick={() => (setValue(""), setEditing(true))}
      className="text-sm text-zinc-500 transition-colors hover:text-zinc-300"
    >
      添加描述
    </button>
  );
}

// ---- 左区：附件（列出 + 上传 + 删除）----

function AttachmentBlock({
  task,
  meId,
  isProjectAdmin,
  readOnly,
  onChanged,
  onError,
}: {
  task: TaskDetail;
  meId?: string;
  isProjectAdmin: boolean;
  readOnly: boolean;
  onChanged: () => void;
  onError: (msg: string) => void;
}) {
  const fileRef = useRef<HTMLInputElement | null>(null);
  const [uploading, setUploading] = useState(false);
  const [deletingId, setDeletingId] = useState<string | null>(null);

  async function upload(file: File) {
    setUploading(true);
    onError("");
    try {
      const fd = new FormData();
      fd.append("file", file);
      await api(`/api/tasks/${task.id}/attachments`, { method: "POST", body: fd });
      onChanged();
    } catch (err) {
      onError(describeActionError(err));
    } finally {
      setUploading(false);
      if (fileRef.current) fileRef.current.value = "";
    }
  }

  async function remove(id: string) {
    setDeletingId(id);
    onError("");
    try {
      await api(`/api/attachments/${id}`, { method: "DELETE" });
      onChanged();
    } catch (err) {
      onError(describeActionError(err));
    } finally {
      setDeletingId(null);
    }
  }

  return (
    <div>
      <div className="flex items-center gap-2">
        <h3 className="text-sm font-semibold text-zinc-200">附件（{task.attachments.length}）</h3>
        {!readOnly && (
          <>
            <input
              ref={fileRef}
              type="file"
              className="hidden"
              onChange={(e) => {
                const f = e.target.files?.[0];
                if (f) void upload(f);
              }}
            />
            <button
              onClick={() => fileRef.current?.click()}
              disabled={uploading}
              className="rounded-md border border-zinc-700 px-2 py-0.5 text-[11px] text-zinc-300 transition-colors hover:border-zinc-500 disabled:opacity-40"
            >
              {uploading ? "上传中…" : "上传"}
            </button>
          </>
        )}
      </div>
      {task.attachments.length === 0 ? (
        <p className="mt-1.5 text-xs text-zinc-600">
          还没有附件；上传走服务端安全闸门（敏感内容会被拒），单文件 10 MiB。
        </p>
      ) : (
        <ul className="mt-1.5 space-y-1">
          {task.attachments.map((a) => {
            const canDelete = !readOnly && (a.uploader?.id === meId || isProjectAdmin);
            return (
              <li key={a.id} className="flex items-center gap-2 text-xs">
                <a
                  href={`/api/attachments/${a.id}`}
                  target="_blank"
                  rel="noreferrer"
                  className="truncate text-zinc-300 hover:text-zinc-100"
                  title={a.name}
                >
                  {a.name}
                </a>
                <span className="shrink-0 text-zinc-600">{(a.size / 1024).toFixed(1)} KiB</span>
                {canDelete && (
                  <button
                    onClick={() => void remove(a.id)}
                    disabled={deletingId === a.id}
                    className="ml-auto shrink-0 rounded border border-red-900 px-1.5 py-0.5 text-[10px] text-red-300 transition-colors hover:bg-red-950/50 disabled:opacity-40"
                  >
                    {deletingId === a.id ? "删除中…" : "删除"}
                  </button>
                )}
              </li>
            );
          })}
        </ul>
      )}
    </div>
  );
}

// ---- 左区：动态（该任务的 Event 时间线）----

function EventsBlock({
  taskId,
  nameOf,
}: {
  taskId: string;
  nameOf: (id: string) => string | undefined;
}) {
  const q = useInfiniteQuery({
    queryKey: ["events", "task", taskId],
    queryFn: ({ pageParam }) => {
      const qs = new URLSearchParams({ task: taskId, scope: "all", limit: "20" });
      if (pageParam) qs.set("cursor", String(pageParam));
      return api<{ events: CollabEvent[]; nextCursor: string }>(`/api/events?${qs.toString()}`);
    },
    initialPageParam: "",
    getNextPageParam: (last) => last.nextCursor || undefined,
    refetchInterval: (query) => ((query.state.data?.pages.length ?? 0) <= 2 ? 15000 : false),
  });
  const events = q.data ? q.data.pages.flatMap((p) => p.events) : [];

  return (
    <div>
      <h3 className="mb-2 text-sm font-semibold text-zinc-200">动态</h3>
      {q.isLoading && <p className="text-xs text-zinc-500">加载中…</p>}
      {!q.isLoading && events.length === 0 && <p className="text-xs text-zinc-600">还没有动态。</p>}
      <ol className="space-y-2.5">
        {events.map((ev) => (
          <li key={ev.id} className="flex items-start gap-2">
            {ev.actor ? (
              <Avatar username={ev.actor.username} size="sm" />
            ) : (
              <span className="mt-1 h-4 w-4 shrink-0 rounded-full bg-zinc-700" />
            )}
            <p className="min-w-0 flex-1 text-xs leading-5 text-zinc-400">
              {ev.actor ? (
                <span className="text-zinc-200">{ev.actor.displayName || ev.actor.username}</span>
              ) : (
                "系统"
              )}{" "}
              {describeEvent(ev, nameOf)}
              <span className="ml-1 text-zinc-600">· {formatRelativeTime(ev.createdAt)}</span>
            </p>
          </li>
        ))}
      </ol>
      {q.hasNextPage && (
        <button
          onClick={() => void q.fetchNextPage()}
          disabled={q.isFetchingNextPage}
          className="mt-2 text-[11px] text-zinc-500 hover:text-zinc-300 disabled:opacity-40"
        >
          {q.isFetchingNextPage ? "加载中…" : "加载更多"}
        </button>
      )}
    </div>
  );
}

// ---- 左区：评论（列表 + 输入框回车发表）----

function CommentsBlock({
  task,
  meId,
  isProjectAdmin,
  readOnly,
  onChanged,
  onError,
}: {
  task: TaskDetail;
  meId?: string;
  isProjectAdmin: boolean;
  readOnly: boolean;
  onChanged: () => void;
  onError: (msg: string) => void;
}) {
  const [body, setBody] = useState("");
  const [posting, setPosting] = useState(false);
  const [deletingId, setDeletingId] = useState<string | null>(null);

  async function post(e: FormEvent) {
    e.preventDefault();
    const v = body.trim();
    if (!v) return;
    setPosting(true);
    onError("");
    try {
      await apiPost(`/api/tasks/${task.id}/comments`, { body: v });
      setBody("");
      onChanged();
    } catch (err) {
      onError(describeActionError(err));
    } finally {
      setPosting(false);
    }
  }

  async function remove(id: string) {
    setDeletingId(id);
    onError("");
    try {
      await api(`/api/comments/${id}`, { method: "DELETE" });
      onChanged();
    } catch (err) {
      onError(describeActionError(err));
    } finally {
      setDeletingId(null);
    }
  }

  return (
    <div className="flex flex-col">
      <h3 className="mb-2 text-sm font-semibold text-zinc-200">评论（{task.comments.length}）</h3>
      {task.comments.length === 0 && (
        <p className="mb-2 text-xs text-zinc-600">还没有评论；多行评论与编辑到详情页操作。</p>
      )}
      <ul className="space-y-2.5">
        {task.comments.map((c) => {
          const canDelete = !readOnly && (c.author?.id === meId || isProjectAdmin);
          return (
            <li key={c.id} className="flex items-start gap-2">
              {c.author ? (
                <Avatar username={c.author.username} size="sm" />
              ) : (
                <span className="h-4 w-4 shrink-0 rounded-full bg-zinc-700" />
              )}
              <div className="min-w-0 flex-1">
                <p className="text-xs leading-4">
                  <span className="text-zinc-200">
                    {c.author ? c.author.displayName || c.author.username : "未知用户"}
                  </span>
                  <span className="ml-1 text-zinc-600">· {formatRelativeTime(c.createdAt)}</span>
                </p>
                <div className="mt-0.5 text-sm leading-6 text-zinc-300">
                  <Markdown text={c.body} />
                </div>
              </div>
              {canDelete && (
                <button
                  onClick={() => void remove(c.id)}
                  disabled={deletingId === c.id}
                  className="shrink-0 rounded border border-red-900 px-1.5 py-0.5 text-[10px] text-red-300 transition-colors hover:bg-red-950/50 disabled:opacity-40"
                >
                  {deletingId === c.id ? "删除中…" : "删除"}
                </button>
              )}
            </li>
          );
        })}
      </ul>

      {!readOnly && (
        <form onSubmit={post} className="mt-3">
          <input
            value={body}
            onChange={(e) => setBody(e.target.value)}
            placeholder="添加评论（回车发表）"
            disabled={posting}
            className="w-full rounded-full border border-zinc-800 bg-zinc-900 px-4 py-2 text-sm text-zinc-200 outline-none placeholder:text-zinc-600 focus:border-zinc-500 disabled:opacity-60"
          />
        </form>
      )}
    </div>
  );
}

// ---- 右栏：标签（pill + 添加，回车新增 / 点删）----

function LabelsEditor({
  labels,
  readOnly,
  onPatch,
}: {
  labels: string[];
  readOnly: boolean;
  onPatch: (fields: TaskUpdateInput) => Promise<boolean>;
}) {
  const [adding, setAdding] = useState(false);
  const [value, setValue] = useState("");
  const [busy, setBusy] = useState(false);

  async function commit(list: string[]) {
    setBusy(true);
    await onPatch({ labels: list });
    setBusy(false);
  }

  async function add() {
    const v = value.trim();
    if (!v || labels.includes(v)) {
      setValue("");
      setAdding(false);
      return;
    }
    await commit([...labels, v]);
    setValue("");
    setAdding(false);
  }

  return (
    <div className="flex flex-wrap items-center gap-1">
      {labels.map((l) => (
        <span key={l} className="group/label relative inline-flex">
          <LabelPill label={l} />
          {!readOnly && (
            <button
              onClick={() => void commit(labels.filter((x) => x !== l))}
              disabled={busy}
              title="删除标签"
              className="absolute -right-1 -top-1 hidden h-3.5 w-3.5 items-center justify-center rounded-full bg-zinc-700 text-[8px] leading-none text-zinc-300 hover:bg-red-800 hover:text-white group-hover/label:flex"
            >
              ✕
            </button>
          )}
        </span>
      ))}
      {!readOnly && adding ? (
        <input
          autoFocus
          value={value}
          disabled={busy}
          onChange={(e) => setValue(e.target.value)}
          onBlur={() => void add()}
          onKeyDown={(e) => {
            if (e.key === "Enter") void add();
            if (e.key === "Escape") {
              setValue("");
              setAdding(false);
            }
          }}
          placeholder="标签名，回车"
          className="w-24 rounded-full border border-zinc-700 bg-zinc-900 px-2 py-0.5 text-[11px] text-zinc-200 outline-none focus:border-zinc-500"
        />
      ) : (
        !readOnly && (
          <button
            onClick={() => setAdding(true)}
            title="添加标签"
            className="flex h-5 w-5 items-center justify-center rounded-full border border-dashed border-zinc-600 text-xs leading-none text-zinc-500 transition-colors hover:border-zinc-400 hover:text-zinc-300"
          >
            +
          </button>
        )
      )}
    </div>
  );
}
