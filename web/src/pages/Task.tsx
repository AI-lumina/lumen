// /tasks/:id 任务详情（协作设计 §12.3，自上而下）：
//   标题与字段（状态流转按钮、处理人、优先级、标签、截止、仓库分支）→
//   简报（Markdown 预览 + 复制）→ 正文 / 验收 / 交付物 → 附件 → 关联会话 →
//   提交 → 评论 → 动态。
// 关联会话每条可展开内嵌 MessageFlow（数据 GET /api/transcripts/{id}）；看不见的
// 会话只显示数量（D12，悬停解释）。任务详情 15s 轮询（spec §12.4）。
// 编辑走共享的 TaskForm（PATCH /api/tasks/{id}，缺省不改、空值清空）。

import { useRef, useState, type FormEvent, type ReactNode } from "react";
import { useInfiniteQuery, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useParams } from "react-router-dom";
import {
  api,
  apiPost,
  ApiError,
  fetchMeOptional,
  isLoginRequiredError,
  isServerNotConfiguredError,
  type SessionUser,
} from "../api";
import type {
  AttachmentRejection,
  CollabEvent,
  Project,
  SessionLink,
  TaskDetail,
  TranscriptDetail,
  TranscriptRow,
  ValidationError,
} from "../types";
import { formatDateTime, formatRelativeTime } from "../lib/format";
import TopNav from "../components/TopNav";
import LoginPrompt from "../components/LoginPrompt";
import TaskForm from "../components/TaskForm";
import TaskCollaborators from "../components/TaskCollaborators";
import MessageFlow from "../components/MessageFlow";
import { Markdown } from "../components/renderers/markdown";
import {
  HOW_LABEL,
  PRIORITY_BADGE,
  PRIORITY_LABEL,
  STATUS_BADGE,
  STATUS_LABEL,
  TASK_STATUSES,
  describeEvent,
} from "../lib/collab";

const btnCls =
  "rounded-md border border-zinc-700 px-2.5 py-1 text-xs text-zinc-300 transition-colors hover:border-zinc-500 hover:text-zinc-100 disabled:cursor-not-allowed disabled:opacity-40";
const btnDangerCls =
  "rounded-md border border-red-900 px-2 py-0.5 text-xs text-red-300 transition-colors hover:bg-red-950/50 disabled:cursor-not-allowed disabled:opacity-40";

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

function Section({
  title,
  right,
  children,
}: {
  title: string;
  right?: ReactNode;
  children: ReactNode;
}) {
  return (
    <section className="rounded-xl border border-zinc-800 bg-zinc-900/50 p-4">
      <div className="mb-2 flex items-center gap-2">
        <h2 className="text-sm font-semibold text-zinc-200">{title}</h2>
        <span className="ml-auto">{right}</span>
      </div>
      {children}
    </section>
  );
}

export default function TaskPage() {
  const { id } = useParams<{ id: string }>();
  const queryClient = useQueryClient();
  const [actionError, setActionError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [briefOpen, setBriefOpen] = useState(false);
  const [copied, setCopied] = useState(false);
  const [editOpen, setEditOpen] = useState(false);
  const [linkOpen, setLinkOpen] = useState(false);
  const [expanded, setExpanded] = useState<string | null>(null); // 展开的会话 transcriptId

  const shouldRetry = (count: number, err: Error) =>
    !isLoginRequiredError(err) && !isServerNotConfiguredError(err) && count < 2;

  const q = useQuery({
    queryKey: ["task", id],
    queryFn: () => api<TaskDetail>(`/api/tasks/${id}`),
    enabled: !!id,
    retry: shouldRetry,
    refetchInterval: (query) =>
      isLoginRequiredError(query.state.error) || isServerNotConfiguredError(query.state.error)
        ? false
        : 15000,
  });
  const meQ = useQuery({ queryKey: ["me"], queryFn: fetchMeOptional, retry: false });
  const me: SessionUser | undefined = meQ.data?.user;

  // 项目（成员/仓库给编辑表单用；role 给权限判断用）
  const projectId = q.data?.projectId;
  const projectQ = useQuery({
    queryKey: ["project", projectId],
    queryFn: () => api<Project>(`/api/projects/${projectId}`),
    enabled: !!projectId,
  });
  const project = projectQ.data;
  const isProjectAdmin = project?.role === "admin";
  // 已归档项目 → 一切写操作只读；已删除的任务同样不再接受修改。
  const readOnly = !!project?.archivedAt || !!q.data?.deletedAt;

  // 简报：展开时才取（懒加载）
  const briefQ = useQuery({
    queryKey: ["task-brief", id],
    queryFn: () => api<{ brief: string }>(`/api/tasks/${id}/brief`),
    enabled: !!id && briefOpen,
  });

  function invalidate() {
    queryClient.invalidateQueries({ queryKey: ["task", id] });
    queryClient.invalidateQueries({ queryKey: ["tasks", projectId] });
    queryClient.invalidateQueries({ queryKey: ["project", projectId] }); // 状态变化影响四状态计数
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

  if (!id) return <p className="py-16 text-center text-sm text-zinc-500">缺少任务 id</p>;
  if (q.isLoading) {
    return (
      <div className="mx-auto max-w-3xl px-4 py-6">
        <TopNav />
        <p className="py-16 text-center text-sm text-zinc-500">加载中…</p>
      </div>
    );
  }
  if (q.error || !q.data) {
    if (isLoginRequiredError(q.error) || isServerNotConfiguredError(q.error)) {
      return (
        <div className="mx-auto max-w-3xl px-4 py-6">
          <TopNav />
          <LoginPrompt
            title="登录后查看任务详情"
            description="任务详情、评论与协作记录需要登录账号后查看；登录后将自动绑定本机设备。"
          />
        </div>
      );
    }
    const notFound = q.error instanceof ApiError && q.error.status === 404;
    return (
      <div className="mx-auto max-w-3xl px-4 py-6">
        <TopNav />
        <div className="py-16 text-center">
          <p className="text-sm text-red-400">
            {notFound ? "任务不存在或无权查看" : "任务加载失败，请刷新重试"}
          </p>
          <Link to="/projects" className="mt-3 inline-block text-xs text-sky-400 hover:underline">
            ← 返回项目列表
          </Link>
        </div>
      </div>
    );
  }

  const t = q.data;

  async function copyBrief() {
    if (!briefQ.data?.brief) return;
    try {
      await navigator.clipboard.writeText(briefQ.data.brief);
      setCopied(true);
      setTimeout(() => setCopied(false), 2000);
    } catch {
      // 剪贴板不可用（非安全上下文等）：静默失败，文本仍可手动选择复制
    }
  }

  // 成员 id → 用户名（事件 data 里只存 user_id）
  const nameOf = (uid: string) => project?.members.find((m) => m.id === uid)?.username;

  return (
    <div className="mx-auto max-w-3xl px-4 py-6">
      <TopNav />

      {/* 面包屑 */}
      <div className="mb-2 flex items-center gap-2 text-xs">
        {projectId ? (
          <Link to={`/projects/${projectId}`} className="text-zinc-500 hover:text-zinc-300">
            ← {t.projectName}
          </Link>
        ) : (
          <Link to="/projects" className="text-zinc-500 hover:text-zinc-300">
            ← 项目列表
          </Link>
        )}
        <span className="text-zinc-600">/</span>
        <span className="font-mono text-emerald-400">{t.id}</span>
      </div>

      {t.deletedAt && (
        <p className="mb-3 rounded-md border border-amber-900 bg-amber-950/40 px-3 py-2 text-xs text-amber-300">
          这个任务在回收站里（删除于 {formatDateTime(t.deletedAt)}）；到项目的回收站里可以恢复。
          已删除的任务不接受修改。
        </p>
      )}
      {project?.archivedAt && !t.deletedAt && (
        <p className="mb-3 rounded-md border border-amber-900 bg-amber-950/40 px-3 py-2 text-xs text-amber-300">
          所属项目已归档，内容只读。
        </p>
      )}
      {actionError && (
        <p className="mb-3 rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-sm text-red-300">
          {actionError}
        </p>
      )}

      {/* 1. 标题与字段 */}
      <section className="mb-3 rounded-xl border border-zinc-800 bg-zinc-900/50 p-4">
        <div className="flex flex-wrap items-center gap-2">
          <span className="font-mono text-sm text-emerald-400">{t.id}</span>
          <h1 className="text-lg font-semibold tracking-tight text-zinc-100">{t.title}</h1>
          <span
            className={`shrink-0 rounded border px-1.5 py-0.5 text-[10px] ${STATUS_BADGE[t.status]}`}
          >
            {STATUS_LABEL[t.status]}
          </span>
          <button
            onClick={() => setEditOpen(true)}
            disabled={readOnly || busy}
            className={`${btnCls} ml-auto shrink-0`}
          >
            编辑
          </button>
        </div>

        {/* 状态流转按钮（任意流转；done 由服务端记 doneAt） */}
        <div className="mt-3 flex flex-wrap items-center gap-1.5">
          <span className="text-xs text-zinc-500">状态</span>
          {TASK_STATUSES.map((s) => (
            <button
              key={s}
              onClick={() => void run(() => api(`/api/tasks/${id}`, { method: "PATCH", body: JSON.stringify({ status: s }) }))}
              disabled={readOnly || busy || s === t.status}
              className={
                s === t.status
                  ? "rounded-md border border-emerald-700 bg-emerald-950/50 px-2.5 py-1 text-xs font-medium text-emerald-300"
                  : btnCls
              }
            >
              {STATUS_LABEL[s]}
            </button>
          ))}
        </div>

        <div className="mt-3 grid grid-cols-2 gap-3 text-xs sm:grid-cols-3">
          <Field label="处理人">
            {t.assignee ? `@${t.assignee.username}` : "未指派"}
          </Field>
          <Field label="优先级">
            <span className={`rounded border px-1 py-0.5 text-[10px] ${PRIORITY_BADGE[t.priority]}`}>
              {PRIORITY_LABEL[t.priority]}
            </span>
          </Field>
          <Field label="截止">
            {t.dueAt ? formatDateTime(t.dueAt).slice(0, 10) : "—"}
          </Field>
          <Field label="仓库 / 分支">
            {t.repo ? (
              <span className="font-mono">
                {t.repo.repo}
                {t.branch ? <span className="text-zinc-500">:{t.branch}</span> : null}
              </span>
            ) : (
              "—"
            )}
          </Field>
          <Field label="标签">{t.labels.length > 0 ? t.labels.join("、") : "—"}</Field>
          <Field label="创建">
            {t.createdBy ? `@${t.createdBy.username} · ` : ""}
            {formatRelativeTime(t.createdAt)}
          </Field>
        </div>
      </section>

      {/* 2. 简报 */}
      <Section
        title="简报"
        right={
          <span className="flex items-center gap-2">
            <button onClick={() => setBriefOpen((v) => !v)} className={btnCls}>
              {briefOpen ? "收起" : "展开预览"}
            </button>
            {briefOpen && briefQ.data?.brief && (
              <button onClick={() => void copyBrief()} className={btnCls}>
                {copied ? "已复制 ✓" : "复制"}
              </button>
            )}
          </span>
        }
      >
        <p className="text-xs text-zinc-500">
          给 agent 的任务简报：贴进任何 agent 即可开始。会话挂到任务上由你手工完成（见下方「关联会话」）。
        </p>
        {briefOpen && (
          <div className="mt-2">
            {briefQ.isLoading && <p className="py-3 text-xs text-zinc-500">生成中…</p>}
            {briefQ.error && (
              <p className="text-xs text-red-400">简报生成失败，请稍后重试。</p>
            )}
            {briefQ.data?.brief && (
              <div className="rounded-md border border-zinc-800 bg-zinc-950/60 p-3">
                <Markdown text={briefQ.data.brief} />
              </div>
            )}
          </div>
        )}
      </Section>

      {/* 3. 正文 / 验收标准 / 交付物 */}
      {(t.body || t.acceptance || t.deliverables.length > 0) && (
        <div className="mb-3 space-y-3">
          {t.body && (
            <Section title="正文">
              <Markdown text={t.body} />
            </Section>
          )}
          {t.acceptance && (
            <Section title="验收标准">
              <Markdown text={t.acceptance} />
            </Section>
          )}
          {t.deliverables.length > 0 && (
            <Section title="交付物（声明的产出）">
              <ul className="space-y-1">
                {t.deliverables.map((d, i) => (
                  <li key={i} className="text-sm">
                    <code className="rounded bg-zinc-800 px-1 py-0.5 font-mono text-xs text-amber-300">
                      {d.path}
                    </code>
                    {d.note && <span className="ml-2 text-xs text-zinc-500">{d.note}</span>}
                  </li>
                ))}
              </ul>
            </Section>
          )}
        </div>
      )}

      {/* 4. 附件 */}
      <AttachmentSection task={t} meId={me?.id} isProjectAdmin={isProjectAdmin} readOnly={readOnly} busy={busy} run={run} />

      {/* 5. 参与人（不改变项目级任务可见性） */}
      {project && (
        <div className="mb-3">
          <TaskCollaborators
            taskId={t.id}
            project={project}
            readOnly={readOnly}
            onChanged={invalidate}
          />
        </div>
      )}

      {/* 6. 关联会话 */}
      <SessionsSection
        task={t}
        me={me}
        isProjectAdmin={isProjectAdmin}
        readOnly={readOnly}
        busy={busy}
        run={run}
        expanded={expanded}
        setExpanded={setExpanded}
        onLinkOpen={() => setLinkOpen(true)}
      />

      {/* 7. 提交 */}
      <Section title={`提交（${t.commits.length}）`}>
        {t.commits.length === 0 ? (
          <p className="text-xs text-zinc-600">关联会话里回读到的 commit 会出现在这里。</p>
        ) : (
          <ul className="space-y-1.5">
            {t.commits.map((c) => (
              <li key={c.id} className="text-xs leading-5">
                <p className="truncate text-zinc-300" title={c.title ?? ""}>
                  {c.title ?? "(无标题)"}
                </p>
                <p className="font-mono text-[10px] text-zinc-500">
                  {c.repoPath} ·{" "}
                  {c.branch && <span className="text-sky-400">[{c.branch}] </span>}
                  {c.sha ? c.sha.slice(0, 7) : "—"}
                  {c.committedAt ? ` · ${formatDateTime(c.committedAt)}` : ""}
                </p>
              </li>
            ))}
          </ul>
        )}
      </Section>

      {/* 8. 评论 */}
      <CommentsSection task={t} me={me} isProjectAdmin={isProjectAdmin} readOnly={readOnly} busy={busy} run={run} />

      {/* 9. 动态 */}
      <TaskEvents taskId={id} nameOf={nameOf} />

      {/* 编辑弹层 */}
      {editOpen && project && (
        <TaskForm
          projectId={project.id}
          members={project.members}
          repos={project.repos}
          initial={t}
          onClose={() => setEditOpen(false)}
          onSaved={() => {
            setEditOpen(false);
            invalidate();
          }}
        />
      )}

      {/* 关联会话弹层 */}
      {linkOpen && (
        <LinkSessionDialog
          task={t}
          onClose={() => {
            setLinkOpen(false);
            invalidate();
          }}
        />
      )}
    </div>
  );
}

function Field({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div>
      <p className="text-[10px] uppercase tracking-wider text-zinc-600">{label}</p>
      <div className="mt-0.5 text-zinc-300">{children}</div>
    </div>
  );
}

// ---- 附件 ----

function AttachmentSection({
  task,
  meId,
  isProjectAdmin,
  readOnly,
  busy,
  run,
}: {
  task: TaskDetail;
  meId?: string;
  isProjectAdmin: boolean;
  readOnly: boolean;
  busy: boolean;
  run: (fn: () => Promise<unknown>) => Promise<void>;
}) {
  const fileRef = useRef<HTMLInputElement | null>(null);
  const [uploading, setUploading] = useState(false);
  const [uploadError, setUploadError] = useState<string | null>(null);

  async function upload(file: File) {
    setUploading(true);
    setUploadError(null);
    try {
      const fd = new FormData();
      fd.append("file", file);
      await api(`/api/tasks/${task.id}/attachments`, { method: "POST", body: fd });
      await run(() => Promise.resolve()); // 只借用错误处理；刷新走 invalidate
    } catch (err) {
      setUploadError(describeActionError(err));
    } finally {
      setUploading(false);
      if (fileRef.current) fileRef.current.value = "";
    }
  }

  return (
    <Section
      title={`附件（${task.attachments.length}）`}
      right={
        !readOnly && (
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
              disabled={uploading || busy}
              className={btnCls}
            >
              {uploading ? "上传中…" : "上传附件"}
            </button>
          </>
        )
      }
    >
      <p className="text-xs text-zinc-500">
        上传走服务端闸门：敏感文件名与密钥内容会被拒（只报原因与行号，不回显内容）；单文件 10 MiB。
      </p>
      {uploadError && (
        <p className="mt-2 rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-xs text-red-300">
          {uploadError}
        </p>
      )}
      {task.attachments.length > 0 && (
        <ul className="mt-2 space-y-1.5">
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
                <span className="shrink-0 text-zinc-600">
                  {(a.size / 1024).toFixed(1)} KiB · {a.mediaType}
                  {a.uploader ? ` · @${a.uploader.username}` : ""} ·{" "}
                  {formatDateTime(a.createdAt)}
                </span>
                {canDelete && (
                  <button
                    onClick={() =>
                      void run(() => api(`/api/attachments/${a.id}`, { method: "DELETE" }))
                    }
                    disabled={busy}
                    className={`${btnDangerCls} ml-auto shrink-0`}
                  >
                    删除
                  </button>
                )}
              </li>
            );
          })}
        </ul>
      )}
    </Section>
  );
}

// ---- 关联会话 ----

const D12_HINT =
  "「关联即同意」默认关闭时，会话可见性仍由仓库 ACL 决定：没有对应仓库 ACL 的项目成员看不到这些会话的内容（标题、消息都看不见）。项目管理员在项目配置里开启「关联即同意」后，关联到本项目任务的会话才对全体项目成员可见（而且是整个会话）。";

function SessionsSection({
  task,
  me,
  isProjectAdmin,
  readOnly,
  busy,
  run,
  expanded,
  setExpanded,
  onLinkOpen,
}: {
  task: TaskDetail;
  me?: SessionUser;
  isProjectAdmin: boolean;
  readOnly: boolean;
  busy: boolean;
  run: (fn: () => Promise<unknown>) => Promise<void>;
  expanded: string | null;
  setExpanded: (tid: string | null) => void;
  onLinkOpen: () => void;
}) {
  return (
    <Section
      title={`关联会话（${task.sessions.length}）`}
      right={
        !readOnly && (
          <button onClick={onLinkOpen} className={btnCls}>
            关联会话
          </button>
        )
      }
    >
      {task.sessions.length === 0 && (
        <p className="text-xs text-zinc-600">
          还没有关联会话。点「关联会话」从归属本项目的会话里挑。
        </p>
      )}
      <div className="space-y-1.5">
        {task.sessions.map((s) => (
          <SessionRow
            key={s.transcriptId}
            link={s}
            open={expanded === s.transcriptId}
            onToggle={() => setExpanded(expanded === s.transcriptId ? null : s.transcriptId)}
            canUnlink={!readOnly && (s.username === me?.username || isProjectAdmin)}
            busy={busy}
            onUnlink={() =>
              void run(() =>
                api(`/api/tasks/${task.id}/sessions/${s.transcriptId}`, { method: "DELETE" }),
              )
            }
          />
        ))}
      </div>
      {task.hiddenSessions > 0 && (
        <p
          className="mt-2 cursor-help text-xs text-amber-400/90"
          title={D12_HINT}
        >
          另有 {task.hiddenSessions} 个会话你没有权限查看（悬停解释）
        </p>
      )}
    </Section>
  );
}

function SessionRow({
  link,
  open,
  onToggle,
  canUnlink,
  busy,
  onUnlink,
}: {
  link: SessionLink;
  open: boolean;
  onToggle: () => void;
  canUnlink: boolean;
  busy: boolean;
  onUnlink: () => void;
}) {
  // 展开时才拉会话详情（懒加载，一次拉了就进缓存）。
  // 与详情页共用 ["transcript", id]：同样是最重的查询，staleTime 对齐 60s。
  const q = useQuery({
    queryKey: ["transcript", link.transcriptId],
    queryFn: () => api<TranscriptDetail>(`/api/transcripts/${link.transcriptId}`),
    enabled: open,
    staleTime: 60_000,
  });
  return (
    <div className="rounded-lg border border-zinc-800 bg-zinc-900/60">
      <div className="flex flex-wrap items-center gap-2 px-2.5 py-1.5 text-xs">
        <button onClick={onToggle} className="shrink-0 text-zinc-500 hover:text-zinc-300">
          {open ? "▼" : "▶"}
        </button>
        <span className="truncate text-zinc-300">
          {link.model ?? "未知模型"}
          <span className="text-zinc-600"> · @{link.username}</span>
        </span>
        <span className="shrink-0 rounded border border-zinc-700 bg-zinc-800/60 px-1 py-0.5 text-[10px] text-zinc-400">
          {HOW_LABEL[link.how] ?? link.how}
        </span>
        <span className="shrink-0 text-zinc-600">{link.messageCount} 条消息</span>
        <span className="shrink-0 text-zinc-600">{formatRelativeTime(link.updatedAt)}</span>
        <span className="ml-auto flex shrink-0 items-center gap-2">
          <Link to={`/t/${link.transcriptId}`} className="text-sky-400 hover:underline">
            详情页
          </Link>
          {canUnlink && (
            <button onClick={onUnlink} disabled={busy} className={btnDangerCls}>
              解除关联
            </button>
          )}
        </span>
      </div>
      {open && (
        <div className="border-t border-zinc-800 px-3 py-2">
          {q.isLoading && <p className="py-3 text-xs text-zinc-500">加载会话…</p>}
          {q.error && (
            <p className="py-3 text-xs text-red-400">会话加载失败或无权查看。</p>
          )}
          {q.data && <MessageFlow messages={q.data.transcript.messages} />}
        </div>
      )}
    </div>
  );
}

// 关联会话（任务侧）：从归属本项目、本人上传的会话里挑（GET /api/transcripts?project=&mine=1），
// 过滤已在任务上的，POST 关联。会话要先归属项目——成员在项目「会话」页把自己的文件夹关联上去。
function LinkSessionDialog({ task, onClose }: { task: TaskDetail; onClose: () => void }) {
  const [filter, setFilter] = useState("");
  const [busyId, setBusyId] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const q = useQuery({
    queryKey: ["transcripts", "project-link", task.projectId],
    queryFn: () =>
      api<{ transcripts: TranscriptRow[] }>(
        `/api/transcripts?project=${encodeURIComponent(task.projectId)}&mine=1&limit=100`,
      ),
  });

  const linked = new Set(task.sessions.map((s) => s.transcriptId));
  const rows = (q.data?.transcripts ?? []).filter((r) => {
    if (linked.has(r.id)) return false;
    if (!filter) return true;
    const f = filter.toLowerCase();
    return (r.model ?? "").toLowerCase().includes(f) || (r.cwd ?? "").toLowerCase().includes(f);
  });

  async function link(transcriptId: string) {
    setBusyId(transcriptId);
    setError(null);
    try {
      await apiPost(`/api/tasks/${task.id}/sessions`, { transcriptId });
      onClose();
    } catch (err) {
      setError(describeActionError(err));
      setBusyId(null);
    }
  }

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-4"
      onClick={(e) => {
        if (e.target === e.currentTarget && !busyId) onClose();
      }}
    >
      <div className="max-h-[80vh] w-full max-w-xl overflow-y-auto rounded-lg border border-zinc-800 bg-zinc-950 p-5">
        <div className="mb-3 flex items-center justify-between">
          <h3 className="text-base font-medium text-zinc-100">关联会话</h3>
          <button
            onClick={onClose}
            disabled={!!busyId}
            className="text-zinc-500 hover:text-zinc-300 disabled:opacity-40"
          >
            ✕
          </button>
        </div>
        <p className="mb-3 text-xs text-zinc-500">
          候选是归属本项目、由你上传的会话（最近 100 条）；只能挂自己的会话。
        </p>
        {error && (
          <p className="mb-3 rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-sm text-red-300">
            {error}
          </p>
        )}
        <input
          type="search"
          value={filter}
          onChange={(e) => setFilter(e.target.value)}
          placeholder="按模型 / 工作目录过滤…"
          className="mb-3 w-full rounded-md border border-zinc-700 bg-zinc-950 px-3 py-1.5 text-sm outline-none focus:border-zinc-500"
        />
        {q.isLoading && <p className="py-8 text-center text-sm text-zinc-500">加载中…</p>}
        {!q.isLoading && rows.length === 0 && (
          <div className="py-8 text-center text-sm text-zinc-500">
            {q.error ? (
              "会话列表加载失败。"
            ) : (
              <>
                <p>
                  {q.data && q.data.transcripts.length > 0
                    ? "项目里的会话都已挂在这个任务上。"
                    : "还没有归属本项目、由你上传的会话。"}
                </p>
                <Link
                  to={`/projects/${task.projectId}?tab=sessions`}
                  onClick={onClose}
                  className="mt-2 inline-block text-xs text-sky-400 hover:underline"
                >
                  去项目的「会话」页关联文件夹 →
                </Link>
              </>
            )}
          </div>
        )}
        <div className="space-y-1">
          {rows.map((r) => (
            <div
              key={r.id}
              className="flex items-center gap-2 rounded-md border border-zinc-800 px-2.5 py-1.5 text-xs"
            >
              <div className="min-w-0 flex-1">
                <p className="truncate text-zinc-300">
                  {r.model ?? "未知模型"}
                  <span className="text-zinc-600"> · {r.messageCount} 条消息 · @{r.username}</span>
                </p>
                <p className="truncate font-mono text-[10px] text-zinc-600">
                  {r.cwd || "—"} · {formatRelativeTime(r.createdAt)}
                </p>
              </div>
              <button
                onClick={() => void link(r.id)}
                disabled={busyId === r.id}
                className={`${btnCls} shrink-0`}
              >
                {busyId === r.id ? "关联中…" : "关联"}
              </button>
            </div>
          ))}
        </div>
      </div>
    </div>
  );
}

// ---- 评论 ----

function CommentsSection({
  task,
  me,
  isProjectAdmin,
  readOnly,
  busy,
  run,
}: {
  task: TaskDetail;
  me?: SessionUser;
  isProjectAdmin: boolean;
  readOnly: boolean;
  busy: boolean;
  run: (fn: () => Promise<unknown>) => Promise<void>;
}) {
  const [body, setBody] = useState("");
  const [posting, setPosting] = useState(false);
  const [editingId, setEditingId] = useState<string | null>(null);
  const [editBody, setEditBody] = useState("");

  async function post(e: FormEvent) {
    e.preventDefault();
    if (!body.trim()) return;
    setPosting(true);
    try {
      await run(() => apiPost(`/api/tasks/${task.id}/comments`, { body: body.trim() }));
      setBody("");
    } finally {
      setPosting(false);
    }
  }

  return (
    <Section title={`评论（${task.comments.length}）`}>
      {task.comments.length === 0 && (
        <p className="text-xs text-zinc-600">还没有评论。给任务补充信息、或把建议留给下一个处理人。</p>
      )}
      <ul className="space-y-2">
        {task.comments.map((c) => {
          const mine = c.author?.id === me?.id;
          const canEdit = !readOnly && mine;
          const canDelete = !readOnly && (mine || isProjectAdmin);
          return (
            <li key={c.id} className="rounded-lg border border-zinc-800 bg-zinc-900/60 px-3 py-2">
              <div className="flex items-center gap-2 text-xs">
                <span className="text-zinc-300">
                  {c.author ? `@${c.author.username}` : "未知用户"}
                </span>
                <span className="text-zinc-600">
                  {formatDateTime(c.createdAt)}
                  {c.editedAt ? " · 已编辑" : ""}
                </span>
                <span className="ml-auto flex items-center gap-2">
                  {canEdit && editingId !== c.id && (
                    <button
                      onClick={() => {
                        setEditingId(c.id);
                        setEditBody(c.body);
                      }}
                      className={btnCls}
                    >
                      编辑
                    </button>
                  )}
                  {canDelete && (
                    <button
                      onClick={() =>
                        void run(() => api(`/api/comments/${c.id}`, { method: "DELETE" }))
                      }
                      disabled={busy}
                      className={btnDangerCls}
                    >
                      删除
                    </button>
                  )}
                </span>
              </div>
              {editingId === c.id ? (
                <div className="mt-1.5">
                  <textarea
                    value={editBody}
                    onChange={(e) => setEditBody(e.target.value)}
                    rows={3}
                    className="w-full rounded-md border border-zinc-800 bg-zinc-950 px-2.5 py-1.5 text-sm text-zinc-200 outline-none focus:border-zinc-500"
                  />
                  <div className="mt-1 flex gap-2">
                    <button
                      onClick={() =>
                        void run(async () => {
                          await api(`/api/comments/${c.id}`, {
                            method: "PATCH",
                            body: JSON.stringify({ body: editBody.trim() }),
                          });
                          setEditingId(null);
                        })
                      }
                      disabled={busy || !editBody.trim()}
                      className={btnCls}
                    >
                      保存
                    </button>
                    <button
                      onClick={() => setEditingId(null)}
                      disabled={busy}
                      className={btnCls}
                    >
                      取消
                    </button>
                  </div>
                </div>
              ) : (
                <div className="mt-1 text-sm text-zinc-300">
                  <Markdown text={c.body} />
                </div>
              )}
            </li>
          );
        })}
      </ul>

      {!readOnly && (
        <form onSubmit={post} className="mt-3">
          <textarea
            value={body}
            onChange={(e) => setBody(e.target.value)}
            rows={3}
            placeholder="写评论…（Markdown）"
            className="w-full rounded-md border border-zinc-800 bg-zinc-950 px-3 py-2 text-sm text-zinc-200 outline-none focus:border-zinc-500"
          />
          <div className="mt-1.5 flex justify-end">
            <button
              type="submit"
              disabled={posting || busy || !body.trim()}
              className="rounded-md bg-emerald-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-emerald-500 disabled:opacity-40"
            >
              {posting ? "发表中…" : "发表评论"}
            </button>
          </div>
        </form>
      )}
    </Section>
  );
}

// ---- 任务动态 ----

function TaskEvents({
  taskId,
  nameOf,
}: {
  taskId: string;
  nameOf: (id: string) => string | undefined;
}) {
  const q = useInfiniteQuery({
    queryKey: ["events", "task", taskId],
    queryFn: ({ pageParam }) => {
      const qs = new URLSearchParams({ task: taskId, scope: "all", limit: "30" });
      if (pageParam) qs.set("cursor", String(pageParam));
      return api<{ events: CollabEvent[]; nextCursor: string }>(`/api/events?${qs.toString()}`);
    },
    initialPageParam: "",
    getNextPageParam: (last) => last.nextCursor || undefined,
    refetchInterval: 15000,
  });
  const events = q.data ? q.data.pages.flatMap((p) => p.events) : [];

  return (
    <Section
      title="动态"
      right={<span className="text-[10px] text-zinc-600">每 15 秒自动刷新</span>}
    >
      {q.isLoading && <p className="py-3 text-xs text-zinc-500">加载中…</p>}
      {!q.isLoading && events.length === 0 && (
        <p className="text-xs text-zinc-600">还没有动态。</p>
      )}
      <ol className="space-y-0">
        {events.map((ev) => (
          <li key={ev.id} className="flex gap-3 border-l border-zinc-800 pb-3 pl-3 last:pb-0">
            <span className="mt-1.5 h-1.5 w-1.5 shrink-0 rounded-full bg-zinc-600" />
            <div className="min-w-0 flex-1 text-sm">
              <p className="text-zinc-300">
                {ev.actor ? <span className="text-zinc-100">@{ev.actor.username}</span> : "系统"}{" "}
                {describeEvent(ev, nameOf)}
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
    </Section>
  );
}
