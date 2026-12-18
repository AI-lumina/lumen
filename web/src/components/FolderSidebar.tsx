// 会话工作台左侧项目文件夹树：参考 Antigravity 的 Project 分组会话交互。
// 每个项目文件夹可独立折叠/展开，展开后按需加载该文件夹下的会话列表；
// 点击会话直接进入详情（/t/:id），右键会话或文件夹可弹出上下文菜单（关联任务 / 分享等）。

import { useMemo } from "react";
import type { MouseEvent, ReactNode } from "react";
import { useInfiniteQuery } from "@tanstack/react-query";
import { Link, useLocation } from "react-router-dom";
import { api, isLoginRequiredError, isServerNotConfiguredError } from "../api";
import type { FolderGroup, TranscriptRow } from "../types";
import { folderName, folderParent } from "../lib/folder";
import {
  formatCost,
  formatDateTime,
  formatRelativeTime,
  formatTokens,
  transcriptAuthorLabel,
} from "../lib/format";
import { compactSourceMeta, matchesTranscriptSearch } from "../lib/session-tree";
import {
  appendSessionScopeQuery,
  sessionScopeQueryKey,
  type SessionScopeState,
} from "../lib/session-scope";

const FOLDER_PAGE_SIZE = 15;

interface TranscriptsPage {
  transcripts: TranscriptRow[];
  nextCursor: string;
}

function ChevronIcon({ open }: { open: boolean }) {
  return (
    <svg
      viewBox="0 0 16 16"
      fill="none"
      aria-hidden="true"
      className={`h-3.5 w-3.5 shrink-0 text-zinc-500 transition-transform duration-150 ${
        open ? "rotate-90 text-zinc-300" : ""
      }`}
    >
      <path
        d="M6 3.5L10.5 8L6 12.5"
        stroke="currentColor"
        strokeWidth="1.5"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </svg>
  );
}

function FolderIcon({ open }: { open: boolean }) {
  return (
    <svg
      viewBox="0 0 16 16"
      fill="none"
      aria-hidden="true"
      className={`h-3.5 w-3.5 shrink-0 ${open ? "text-amber-400/90" : "text-zinc-500"}`}
    >
      {open ? (
        <path
          d="M1.75 4.25C1.75 3.42 2.42 2.75 3.25 2.75H6.1L7.35 4.25H12.75C13.58 4.25 14.25 4.92 14.25 5.75V6.5H3.35C2.75 6.5 2.23 6.92 2.11 7.51L1.75 9.25V4.25ZM2.72 7.75H14.1L13.15 12.16C13.02 12.79 12.46 13.25 11.81 13.25H2.89C2.06 13.25 1.44 12.48 1.62 11.67L2.72 7.75Z"
          stroke="currentColor"
          strokeWidth="1.2"
          strokeLinejoin="round"
        />
      ) : (
        <path
          d="M2 4.25C2 3.42 2.67 2.75 3.5 2.75H6.2L7.45 4.25H12.5C13.33 4.25 14 4.92 14 5.75V11.75C14 12.58 13.33 13.25 12.5 13.25H3.5C2.67 13.25 2 12.58 2 11.75V4.25Z"
          stroke="currentColor"
          strokeWidth="1.25"
          strokeLinejoin="round"
        />
      )}
    </svg>
  );
}

function MoreDotsIcon() {
  return (
    <svg viewBox="0 0 16 16" fill="currentColor" aria-hidden="true" className="h-3.5 w-3.5">
      <circle cx="3.5" cy="8" r="1.25" />
      <circle cx="8" cy="8" r="1.25" />
      <circle cx="12.5" cy="8" r="1.25" />
    </svg>
  );
}

function FolderSessionsList({
  folder,
  repo,
  search,
  folderNames,
  meName,
  loggedIn,
  scopeState,
  activeTranscriptId,
  onSelectSession,
  onSessionContextMenu,
}: {
  folder: FolderGroup;
  repo: string;
  search: string;
  folderNames: ReadonlyMap<string, string>;
  meName: string;
  loggedIn: boolean;
  scopeState: SessionScopeState;
  activeTranscriptId: string | null;
  onSelectSession?: () => void;
  onSessionContextMenu: (x: number, y: number, row: TranscriptRow) => void;
}) {
  const location = useLocation();
  const scopeKey = sessionScopeQueryKey(scopeState, loggedIn);
  const q = useInfiniteQuery({
    queryKey: ["transcripts", "folder-tree", scopeKey, folder.key, repo],
    queryFn: ({ pageParam, signal }) => {
      const qs = new URLSearchParams({
        limit: String(FOLDER_PAGE_SIZE),
        folder: folder.key,
      });
      appendSessionScopeQuery(qs, scopeState, loggedIn);
      if (repo) qs.set("repo", repo);
      if (pageParam) qs.set("cursor", String(pageParam));
      return api<TranscriptsPage>(`/api/transcripts?${qs.toString()}`, { signal });
    },
    initialPageParam: "",
    getNextPageParam: (last) => last.nextCursor || undefined,
    retry: (count, err) =>
      !isLoginRequiredError(err) && !isServerNotConfiguredError(err) && count < 1,
  });

  const all = useMemo(
    () => (q.data ? q.data.pages.flatMap((p) => p.transcripts) : []),
    [q.data],
  );
  const filtered = useMemo(
    () =>
      search
        ? all.filter((t) => matchesTranscriptSearch(t, search, folderNames))
        : all,
    [all, search, folderNames],
  );

  if (q.isLoading) {
    return (
      <div className="ml-3.5 space-y-1 border-l border-zinc-800/90 py-1 pl-2">
        {[0, 1, 2].map((i) => (
          <div key={i} className="h-10 animate-pulse rounded-md bg-zinc-800/40" />
        ))}
      </div>
    );
  }

  if (q.error) {
    return (
      <div className="ml-3.5 border-l border-zinc-800/90 py-1.5 pl-2.5 text-[11px] text-zinc-500">
        <span>会话加载失败</span>
        <button
          type="button"
          onClick={() => void q.refetch()}
          className="ml-2 text-sky-400 hover:underline"
        >
          重试
        </button>
      </div>
    );
  }

  if (filtered.length === 0) {
    return (
      <div className="ml-3.5 border-l border-zinc-800/90 py-1.5 pl-2.5 text-[11px] text-zinc-600">
        {search || repo ? "当前筛选下无匹配会话" : "暂无会话"}
      </div>
    );
  }

  const remaining = !repo && !search ? Math.max(0, folder.sessions - all.length) : 0;

  return (
    <div className="ml-3.5 space-y-0.5 border-l border-zinc-800/90 py-1 pl-2">
      {filtered.map((t) => {
        const isActive = activeTranscriptId === t.id;
        const src = compactSourceMeta(t.source);
        const author = t.username.trim()
          ? `@${t.username}`
          : transcriptAuthorLabel(t.username, t.deviceName);
        const showAuthor = meName === "" || t.username !== meName;
        const tooltip = [
          `${src.label} · ${t.model ?? "未知模型"}`,
          `${t.messageCount} 条消息 · +${t.linesAdded} / −${t.linesRemoved}`,
          `${formatTokens(t.totalTokens)} tok · ${formatCost(t.costUsd)} · ${author}`,
          `更新于 ${formatDateTime(t.updatedAt || t.createdAt)}`,
          "右键可关联任务或分享",
        ].join("\n");

        return (
          <div
            key={t.id}
            onContextMenu={(e: MouseEvent) => {
              e.preventDefault();
              e.stopPropagation();
              onSessionContextMenu(e.clientX, e.clientY, t);
            }}
            className={`group relative flex items-center rounded-md transition-colors ${
              isActive
                ? "bg-zinc-800/90 text-zinc-100 ring-1 ring-zinc-700/80"
                : "text-zinc-300 hover:bg-zinc-800/50 hover:text-zinc-100"
            }`}
          >
            {isActive && (
              <span
                aria-hidden="true"
                className="absolute left-0 top-1.5 bottom-1.5 w-0.5 rounded-full bg-sky-400"
              />
            )}
            <Link
              to={{ pathname: `/t/${t.id}`, search: location.search }}
              onClick={onSelectSession}
              title={tooltip}
              className="block min-w-0 flex-1 py-1.5 pl-2 pr-7"
            >
              <div className="flex items-center gap-1.5">
                <span
                  className={`h-1.5 w-1.5 shrink-0 rounded-full ${src.dotCls}`}
                  aria-hidden="true"
                />
                <span className="min-w-0 flex-1 truncate text-xs font-medium leading-4">
                  {t.model ?? "未知模型"}
                </span>
                <span className="shrink-0 text-[10px] text-zinc-500">
                  {formatRelativeTime(t.updatedAt || t.createdAt)}
                </span>
              </div>
              <div className="mt-0.5 flex items-center gap-1.5 pl-3 text-[10px] text-zinc-500">
                <span className="shrink-0">{src.label}</span>
                <span>·</span>
                <span className="shrink-0">{t.messageCount}条</span>
                <span>·</span>
                <span className="truncate">{formatTokens(t.totalTokens)}</span>
                {showAuthor && (
                  <span className="ml-auto max-w-[72px] truncate text-zinc-600">{author}</span>
                )}
              </div>
            </Link>
            <button
              type="button"
              aria-label="更多会话操作"
              title="关联任务 / 分享"
              onClick={(e) => {
                e.preventDefault();
                e.stopPropagation();
                const rect = e.currentTarget.getBoundingClientRect();
                onSessionContextMenu(rect.right, rect.bottom + 4, t);
              }}
              className="absolute right-1 top-1/2 -translate-y-1/2 rounded p-1 text-zinc-500 opacity-0 transition-opacity hover:bg-zinc-700/60 hover:text-zinc-200 focus:opacity-100 group-hover:opacity-100"
            >
              <MoreDotsIcon />
            </button>
          </div>
        );
      })}

      {q.hasNextPage && (
        <button
          type="button"
          onClick={() => void q.fetchNextPage()}
          disabled={q.isFetchingNextPage}
          className="mt-0.5 w-full rounded-md px-2 py-1 text-left text-[11px] text-sky-400 transition-colors hover:bg-zinc-800/50 hover:text-sky-300 disabled:opacity-50"
        >
          {q.isFetchingNextPage
            ? "加载中…"
            : remaining > 0
              ? `显示更多（剩余 ${remaining}）`
              : "显示更多…"}
        </button>
      )}
    </div>
  );
}

export interface FolderSidebarProps {
  folders: FolderGroup[];
  folderNames: ReadonlyMap<string, string>;
  total: number;
  activeFolder: string | null; // null = 全部会话；"" = 未归类
  activeTranscriptId: string | null;
  expandedFolders: ReadonlySet<string>;
  repo: string;
  search: string;
  meName: string;
  loggedIn: boolean;
  scopeState: SessionScopeState;
  scopeSlot?: ReactNode;
  loading: boolean;
  error: boolean;
  onSelectAll: () => void;
  onToggleFolder: (key: string) => void;
  onCollapseAll: () => void;
  onRetry: () => void;
  onSessionContextMenu: (x: number, y: number, row: TranscriptRow) => void;
  onFolderContextMenu: (x: number, y: number, folder: FolderGroup) => void;
  onSelectSession?: () => void;
  onCollapseSidebar?: () => void;
  className?: string;
}

export default function FolderSidebar({
  folders,
  folderNames,
  total,
  activeFolder,
  activeTranscriptId,
  expandedFolders,
  repo,
  search,
  meName,
  loggedIn,
  scopeState,
  scopeSlot,
  loading,
  error,
  onSelectAll,
  onToggleFolder,
  onCollapseAll,
  onRetry,
  onSessionContextMenu,
  onFolderContextMenu,
  onSelectSession,
  onCollapseSidebar,
  className = "hidden w-72 shrink-0 lg:block",
}: FolderSidebarProps) {
  const isAllActive = activeFolder === null && activeTranscriptId === null;
  const hasExpanded = expandedFolders.size > 0;

  return (
    <aside className={className}>
      <div className="sticky top-4 flex max-h-[calc(100vh-2rem)] flex-col rounded-xl border border-zinc-800 bg-zinc-900/30 p-2">
        {scopeSlot}
        <div className="mb-1 flex items-center justify-between gap-1 px-2 py-1">
          <div className="flex items-center gap-1.5">
            <span className="text-[10px] font-medium uppercase tracking-wider text-zinc-500">
              项目文件夹
            </span>
            <span className="rounded bg-zinc-800/80 px-1.5 py-0.5 text-[10px] text-zinc-400">
              {folders.length}
            </span>
          </div>
          <div className="flex items-center gap-1">
            {hasExpanded && (
              <button
                type="button"
                onClick={onCollapseAll}
                title="全部折叠"
                className="rounded px-1.5 py-0.5 text-[10px] text-zinc-500 transition-colors hover:bg-zinc-800 hover:text-zinc-200"
              >
                收起全部
              </button>
            )}
            {onCollapseSidebar && (
              <button
                type="button"
                onClick={onCollapseSidebar}
                title="隐藏项目文件夹栏"
                aria-label="隐藏项目文件夹栏"
                className="rounded p-1 text-zinc-500 transition-colors hover:bg-zinc-800 hover:text-zinc-200"
              >
                <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className="h-3.5 w-3.5">
                  <path
                    d="M10 3.5L5.5 8L10 12.5"
                    stroke="currentColor"
                    strokeWidth="1.5"
                    strokeLinecap="round"
                    strokeLinejoin="round"
                  />
                </svg>
              </button>
            )}
          </div>
        </div>

        <button
          type="button"
          onClick={onSelectAll}
          className={`w-full rounded-md px-2 py-1.5 text-left transition-colors ${
            isAllActive
              ? "bg-zinc-100 text-zinc-900"
              : "text-zinc-300 hover:bg-zinc-800/60 hover:text-zinc-100"
          }`}
          title="查看全部会话与统计"
        >
          <span className="flex items-center justify-between gap-2">
            <span className="truncate text-xs font-medium">全部会话</span>
            <span
              className={`shrink-0 text-[10px] ${isAllActive ? "text-zinc-600" : "text-zinc-500"}`}
            >
              {total}
            </span>
          </span>
        </button>

        <div className="my-1.5 border-t border-zinc-800" />

        <div className="min-h-0 flex-1 overflow-y-auto pr-0.5">
          {loading && (
            <div className="space-y-1.5 px-1 py-1">
              {[0, 1, 2, 3].map((i) => (
                <div key={i} className="h-9 animate-pulse rounded-md bg-zinc-800/50" />
              ))}
            </div>
          )}

          {error && (
            <div className="px-2 py-2 text-xs text-zinc-500">
              <p>项目加载失败</p>
              <button
                type="button"
                onClick={onRetry}
                className="mt-1 text-sky-400 hover:underline"
              >
                重试
              </button>
            </div>
          )}

          {!loading && !error && folders.length === 0 && (
            <p className="px-2 py-2 text-xs text-zinc-600">还没有会话</p>
          )}

          {!error && folders.length > 0 && (
            <div className="space-y-0.5">
              {folders.map((f) => {
                const name = folderNames.get(f.key) ?? folderName(f.path);
                const parent = folderParent(f.path);
                const isExpanded = expandedFolders.has(f.key);
                const isFolderSelected =
                  activeTranscriptId === null && activeFolder === f.key;

                return (
                  <div key={f.key || "__uncategorized__"}>
                    <div
                      onContextMenu={(e: MouseEvent) => {
                        e.preventDefault();
                        e.stopPropagation();
                        onFolderContextMenu(e.clientX, e.clientY, f);
                      }}
                      className={`group relative flex items-center rounded-md transition-colors ${
                        isFolderSelected
                          ? "bg-zinc-800/90 text-zinc-100"
                          : "text-zinc-300 hover:bg-zinc-800/60 hover:text-zinc-100"
                      }`}
                    >
                      <button
                        type="button"
                        aria-expanded={isExpanded}
                        onClick={() => onToggleFolder(f.key)}
                        className="flex min-w-0 flex-1 items-start gap-1.5 px-2 py-1.5 text-left"
                        title={`${f.path || "未归类"}\n${f.sessions} 会话 · ${formatRelativeTime(
                          f.lastActivity,
                        )}\n${formatTokens(f.tokens)} tok\n点击展开/折叠，右键查看更多操作`}
                      >
                        <span className="mt-0.5 flex items-center gap-1">
                          <ChevronIcon open={isExpanded} />
                          <FolderIcon open={isExpanded} />
                        </span>
                        <span className="min-w-0 flex-1">
                          <span className="flex items-center justify-between gap-1.5">
                            <span
                              className={`truncate text-xs ${
                                isExpanded || isFolderSelected
                                  ? "font-medium text-zinc-100"
                                  : "text-zinc-300"
                              }`}
                            >
                              {name}
                            </span>
                            <span className="shrink-0 text-[10px] text-zinc-500">
                              {f.sessions}
                            </span>
                          </span>
                          {parent && (
                            <span className="block truncate text-[10px] text-zinc-600">
                              {parent}
                            </span>
                          )}
                        </span>
                      </button>
                      <button
                        type="button"
                        aria-label="更多文件夹操作"
                        title="文件夹操作"
                        onClick={(e) => {
                          e.stopPropagation();
                          const rect = e.currentTarget.getBoundingClientRect();
                          onFolderContextMenu(rect.right, rect.bottom + 4, f);
                        }}
                        className="mr-1 shrink-0 rounded p-1 text-zinc-500 opacity-0 transition-opacity hover:bg-zinc-700/60 hover:text-zinc-200 focus:opacity-100 group-hover:opacity-100"
                      >
                        <MoreDotsIcon />
                      </button>
                    </div>

                    {isExpanded && (
                      <FolderSessionsList
                        folder={f}
                        repo={repo}
                        search={search}
                        folderNames={folderNames}
                        meName={meName}
                        loggedIn={loggedIn}
                        scopeState={scopeState}
                        activeTranscriptId={activeTranscriptId}
                        onSelectSession={onSelectSession}
                        onSessionContextMenu={onSessionContextMenu}
                      />
                    )}
                  </div>
                );
              })}
            </div>
          )}
        </div>

        <p className="mt-1.5 border-t border-zinc-800/80 px-2 pt-1.5 text-[10px] text-zinc-600">
          点开项目查看会话 · 右键可关联任务 / 分享
        </p>
      </div>
    </aside>
  );
}
