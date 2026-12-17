// 会话详情：承载在 SessionsLayout 右侧，头部元信息 + MessageFlow 消息流 + Commits 侧栏。
// 加载完成后自动在左侧项目文件夹树中展开当前会话所属目录，方便随时切换同项目或跨项目会话。
// 响应形态（read_handlers.go handleGetTranscript）：
//   { ...TranscriptRow 平铺字段, transcript: UnifiedTranscript, commits: [...] }

import { useQuery } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import type { ReactNode } from "react";
import { Link, useParams } from "react-router-dom";
import {
  api,
  ApiError,
  isLoginRequiredError,
  isServerNotConfiguredError,
} from "../api";
import type { TranscriptDetail, TranscriptTasks } from "../types";
import MessageFlow from "../components/MessageFlow";
import PullDialog from "../components/PullDialog";
import LoginPrompt from "../components/LoginPrompt";
import { useLoginModal } from "../components/LoginModal";
import { useSessionsWorkspace } from "../components/SessionsLayout";
import { inShell } from "../shell";
import { folderName } from "../lib/folder";
import { formatCost, formatDateTime, formatTokens, transcriptAuthorLabel } from "../lib/format";

function HeaderMeta({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="min-w-0">
      <p className="text-[10px] uppercase tracking-wider text-zinc-600">{label}</p>
      <div className="mt-0.5 text-xs text-zinc-300">{children}</div>
    </div>
  );
}

export default function Detail() {
  const { id } = useParams<{ id: string }>();
  const { openLoginModal } = useLoginModal();
  const {
    loggedIn,
    meName,
    ensureFolderExpanded,
    openShareDialog,
    openLinkTaskDialog,
  } = useSessionsWorkspace();
  const [pullOpen, setPullOpen] = useState(false);

  const q = useQuery({
    queryKey: ["transcript", id],
    queryFn: ({ signal }) => api<TranscriptDetail>(`/api/transcripts/${id}`, { signal }),
    enabled: !!id,
    retry: (count, err) =>
      !isLoginRequiredError(err) && !isServerNotConfiguredError(err) && count < 2,
    // 全站最重的查询（整条会话，可达数 MB）：比全局 staleTime 更宽，来回切页不重复拉取。
    staleTime: 60_000,
  });

  // 这条会话挂到了哪些任务。数据键与「关联任务」弹窗共用：弹窗里的改动会同步到这一行。
  const tasksQ = useQuery({
    queryKey: ["transcript-tasks", id],
    queryFn: ({ signal }) => api<TranscriptTasks>(`/api/transcripts/${id}/tasks`, { signal }),
    enabled: !!id && loggedIn,
    retry: false,
  });

  // 详情加载出来后，自动在左侧项目文件夹树中展开它所在的目录，让当前会话立即可见。
  const loadedCwd = q.data ? (q.data.cwd ?? "") : null;
  useEffect(() => {
    if (loadedCwd !== null) {
      ensureFolderExpanded(loadedCwd);
    }
  }, [loadedCwd, ensureFolderExpanded]);

  if (!id) return <p className="py-16 text-center text-sm text-zinc-500">缺少会话 id</p>;
  if (q.isLoading) return <p className="py-16 text-center text-sm text-zinc-500">加载中…</p>;
  if (q.error) {
    if (isServerNotConfiguredError(q.error)) {
      return (
        <div className="mx-auto my-8 max-w-md rounded-xl border border-zinc-800 bg-zinc-900/60 p-8 text-center">
          <h2 className="text-base font-semibold text-zinc-100">尚未配置服务器地址</h2>
          <p className="mt-2 text-sm leading-6 text-zinc-400">
            尚未配置服务器地址，配置后即可开始采集并查看会话详情。
          </p>
          <div className="mt-5 flex flex-wrap items-center justify-center gap-2">
            {inShell && (
              <Link
                to="/local"
                className="rounded-md border border-zinc-700 px-4 py-2 text-sm text-zinc-200 transition-colors hover:border-zinc-500 hover:text-zinc-100"
              >
                去本机配置
              </Link>
            )}
            <button
              type="button"
              onClick={openLoginModal}
              className="rounded-md bg-zinc-100 px-4 py-2 text-sm font-medium text-zinc-900 transition-all hover:brightness-110"
            >
              直接登录
            </button>
          </div>
        </div>
      );
    }
    if (isLoginRequiredError(q.error)) {
      return (
        <LoginPrompt
          title="登录后查看会话详情"
          description="该会话需要登录账号后才能查看；登录后将自动绑定本机设备。"
        />
      );
    }
    const notFound = q.error instanceof ApiError && q.error.status === 404;
    return (
      <div className="py-16 text-center">
        <p className="text-sm text-red-400">
          {notFound ? "会话不存在或无权查看" : `加载失败：${q.error.message}`}
        </p>
        <Link to="/" className="mt-3 inline-block text-xs text-sky-400 hover:underline">
          ← 返回会话概览
        </Link>
      </div>
    );
  }
  const d = q.data;
  if (!d) return null;
  const git = d.transcript.git;
  const cwd = d.cwd ?? "";
  const sessionLabel = `${d.model ?? "未知模型"} · ${folderName(cwd)}`;

  return (
    <div className="min-w-0">
      <div className="mb-3 flex flex-wrap items-center gap-2 text-xs text-zinc-500">
        <Link to="/" className="hover:text-zinc-300">
          ← 会话概览
        </Link>
        <span>/</span>
        <Link
          to={`/?folder=${encodeURIComponent(cwd)}`}
          className="truncate hover:text-zinc-300"
          title={cwd || "未归类"}
        >
          📁 {folderName(cwd)}
        </Link>
      </div>

      {/* 头部元信息 */}
      <div className="rounded-xl border border-zinc-800 bg-zinc-900/50 px-4 py-3">
        <div className="flex flex-wrap items-center gap-2">
          <span
            className={`rounded border px-1.5 py-0.5 text-[10px] font-medium ${
              d.source === "claude-code"
                ? "border-sky-800 bg-sky-950/60 text-sky-300"
                : d.source === "codex"
                  ? "border-emerald-800 bg-emerald-950/60 text-emerald-300"
                  : d.source === "zcode"
                    ? "border-violet-800 bg-violet-950/60 text-violet-300"
                    : d.source === "antigravity"
                      ? "border-amber-800 bg-amber-950/60 text-amber-300"
                      : "border-zinc-700 bg-zinc-800 text-zinc-400"
            }`}
          >
            {d.source === "zcode"
              ? "ZCode"
              : d.source === "antigravity"
                ? "Antigravity"
                : d.source}
          </span>
          <h1 className="text-base font-semibold text-zinc-100">
            {d.model ?? "未知模型"}
          </h1>
          <span className="text-xs text-zinc-600">by</span>
          <span className="text-xs text-zinc-400">
            {d.username.trim()
              ? `@${d.username}`
              : transcriptAuthorLabel(d.username, d.deviceName)}
          </span>
          {meName !== "" && d.username === meName && (
            <button
              type="button"
              onClick={() =>
                openShareDialog({
                  scope: "session",
                  transcriptId: d.id,
                  folder: cwd,
                  label: sessionLabel,
                })
              }
              title="分享这个会话（可只分享这一个，或整个文件夹）"
              className="ml-auto rounded-md border border-zinc-700 px-2 py-1 text-xs text-sky-400 transition-colors hover:border-sky-700 hover:text-sky-300"
            >
              分享
            </button>
          )}
          {inShell && d.source === "codex" && (
            <button
              type="button"
              onClick={() => setPullOpen(true)}
              title="把这条会话写进本机的 Codex，接着聊"
              className={`rounded-md border border-zinc-700 px-2 py-1 text-xs text-sky-400 transition-colors hover:border-sky-700 hover:text-sky-300 ${
                meName !== "" && d.username === meName ? "" : "ml-auto"
              }`}
            >
              同步到本地
            </button>
          )}
        </div>
        <div className="mt-3 grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-6">
          <HeaderMeta label="仓库">
            {git?.repo ? (
              // truncate 必须落在块级元素上：行内 span 上 overflow 不生效，长仓库名会
              // 直接压到右边的「Tokens」格上。
              <span className="block truncate font-mono">
                {git.repo}
                {git.branch ? <span className="text-zinc-500">:{git.branch}</span> : null}
              </span>
            ) : (
              "—"
            )}
          </HeaderMeta>
          <HeaderMeta label="Tokens">
            {formatTokens(d.totalTokens)}{" "}
            <span className="text-zinc-600">({formatTokens(d.blendedTokens)} 混合)</span>
          </HeaderMeta>
          <HeaderMeta label="费用">{formatCost(d.costUsd)}</HeaderMeta>
          <HeaderMeta label="消息">
            {d.messageCount} 条 / 工具 {d.toolCount} 次
          </HeaderMeta>
          <HeaderMeta label="开始">{formatDateTime(d.createdAt)}</HeaderMeta>
          <HeaderMeta label="最后活动">{formatDateTime(d.updatedAt)}</HeaderMeta>
        </div>

        {/* 关联任务：仅登录后展示，避免未登录设备态触发无意义的 /tasks 查询 */}
        {loggedIn && (
          <div className="mt-3 flex flex-wrap items-center gap-1.5 border-t border-zinc-800 pt-2 text-xs">
            <span className="shrink-0 text-zinc-600">关联任务</span>
            {tasksQ.isLoading && <span className="text-zinc-600">加载中…</span>}
            {tasksQ.error && <span className="text-zinc-600">加载失败</span>}
            {tasksQ.data && tasksQ.data.tasks.length === 0 && (
              <span className="text-zinc-600">暂无</span>
            )}
            {tasksQ.data?.tasks.map((t) => (
              <Link
                key={t.id}
                to={`/tasks/${t.id}`}
                title={`${t.projectName} · ${t.title}`}
                className="max-w-[18rem] truncate rounded border border-emerald-800 bg-emerald-950/40 px-1.5 py-0.5 text-[11px] text-emerald-300 hover:border-emerald-600"
              >
                <span className="font-mono">{t.id}</span> {t.title}
              </Link>
            ))}
            {meName !== "" && d.username === meName && (
              <button
                type="button"
                onClick={() => openLinkTaskDialog({ id: d.id, label: sessionLabel })}
                title="把这条会话挂到任务上（或从任务上摘下来）"
                className="ml-auto shrink-0 rounded-md border border-zinc-700 px-2 py-1 text-xs text-emerald-400 transition-colors hover:border-emerald-700 hover:text-emerald-300"
              >
                关联任务
              </button>
            )}
          </div>
        )}
      </div>

      {/* 消息流 + commits 侧栏（超大屏左右分栏，中屏不挤压消息流） */}
      <div className="mt-4 flex flex-col gap-5 xl:flex-row">
        <main className="min-w-0 flex-1">
          <MessageFlow key={d.id} messages={d.transcript.messages} />
        </main>
        <aside className="w-full shrink-0 xl:w-60">
          <div className="sticky top-6 rounded-xl border border-zinc-800 bg-zinc-900/50 px-3 py-3">
            <p className="mb-2 text-[10px] uppercase tracking-wider text-zinc-600">
              Commits ({d.commits.length})
            </p>
            {d.commits.length === 0 && (
              <p className="text-xs text-zinc-600">无关联 commit</p>
            )}
            <ul className="space-y-2">
              {d.commits.map((c) => (
                <li key={c.id} className="text-xs leading-5">
                  <p className="truncate text-zinc-300" title={c.title ?? ""}>
                    {c.title ?? "(无标题)"}
                  </p>
                  <p className="font-mono text-[10px] text-zinc-500">
                    {c.branch && <span className="text-sky-400">[{c.branch}] </span>}
                    {c.sha ? c.sha.slice(0, 7) : "—"}
                  </p>
                </li>
              ))}
            </ul>
          </div>
        </aside>
      </div>

      {pullOpen && <PullDialog transcriptId={d.id} onClose={() => setPullOpen(false)} />}
    </div>
  );
}
