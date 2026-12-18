// 会话列表主区：承载在 SessionsLayout 右侧，展示统计卡片、选中文件夹标题与无限滚动会话列表。
// 左侧项目文件夹可折叠会话树、顶栏搜索/仓库筛选、右键上下文菜单与弹窗均由 SessionsLayout 统一提供。

import { useEffect, useMemo, useRef } from "react";
import type { MouseEvent } from "react";
import { useInfiniteQuery } from "@tanstack/react-query";
import { Link, useLocation, useSearchParams } from "react-router-dom";
import { api, isLoginRequiredError, isServerNotConfiguredError } from "../api";
import type { TranscriptRow } from "../types";
import {
  formatCost,
  formatDateTime,
  formatRelativeTime,
  formatTokens,
  transcriptAuthorLabel,
} from "../lib/format";
import { folderName } from "../lib/folder";
import { matchesTranscriptSearch } from "../lib/session-tree";
import { appendSessionScopeQuery } from "../lib/session-scope";
import StatsCards from "../components/StatsCards";
import SourceBadge from "../components/SourceBadge";
import LoginPrompt from "../components/LoginPrompt";
import { useLoginModal } from "../components/LoginModal";
import { useSessionsWorkspace } from "../components/SessionsLayout";
import { inShell } from "../shell";

const PAGE_SIZE = 20;

interface TranscriptsPage {
  transcripts: TranscriptRow[];
  nextCursor: string; // 空串 = 没有下一页（read_handlers.go）
}

function MoreDotsIcon() {
  return (
    <svg viewBox="0 0 16 16" fill="currentColor" aria-hidden="true" className="h-4 w-4">
      <circle cx="3.5" cy="8" r="1.25" />
      <circle cx="8" cy="8" r="1.25" />
      <circle cx="12.5" cy="8" r="1.25" />
    </svg>
  );
}

export default function List() {
  const location = useLocation();
  const [searchParams] = useSearchParams();
  const folder = searchParams.has("folder") ? (searchParams.get("folder") ?? "") : null;
  const { openLoginModal } = useLoginModal();
  const {
    folders,
    folderNames,
    foldersError,
    scopeState,
    scopeKey,
    loggedIn,
    repo,
    setRepo,
    repoNames,
    search,
    resetSearch,
    meName,
    meRole,
    visibilitySince,
    selectFolder,
    openShareDialog,
    openSessionContextMenu,
  } = useSessionsWorkspace();

  const shouldRetry = (count: number, err: Error) =>
    !isLoginRequiredError(err) && !isServerNotConfiguredError(err) && count < 2;

  const folderKey = folder ?? "";
  const activeFolder = folder === null ? null : folders.find((f) => f.key === folderKey);

  const tq = useInfiniteQuery({
    queryKey: ["transcripts", scopeKey, folder, repo],
    queryFn: ({ pageParam, signal }) => {
      const qs = new URLSearchParams({ limit: String(PAGE_SIZE) });
      appendSessionScopeQuery(qs, scopeState, loggedIn);
      if (folder !== null) qs.set("folder", folder);
      if (repo) qs.set("repo", repo);
      if (pageParam) qs.set("cursor", String(pageParam));
      return api<TranscriptsPage>(`/api/transcripts?${qs.toString()}`, { signal });
    },
    initialPageParam: "",
    getNextPageParam: (last) => last.nextCursor || undefined,
    retry: shouldRetry,
  });

  const all = useMemo(
    () => (tq.data ? tq.data.pages.flatMap((p) => p.transcripts) : []),
    [tq.data],
  );

  const filtered = useMemo(() => {
    if (!search) return all;
    return all.filter((t) => matchesTranscriptSearch(t, search, folderNames));
  }, [all, search, folderNames]);

  // 无限滚动哨兵
  const sentinelRef = useRef<HTMLDivElement | null>(null);
  useEffect(() => {
    const el = sentinelRef.current;
    if (!el) return;
    const obs = new IntersectionObserver(
      (entries) => {
        if (entries[0].isIntersecting && tq.hasNextPage && !tq.isFetchingNextPage) {
          tq.fetchNextPage();
        }
      },
      { rootMargin: "400px" },
    );
    obs.observe(el);
    return () => obs.disconnect();
  }, [tq.hasNextPage, tq.isFetchingNextPage, tq.fetchNextPage]);

  const initialLoading = tq.isLoading;
  const loadError = tq.error;
  const serverNotConfigured =
    isServerNotConfiguredError(tq.error) || isServerNotConfiguredError(foldersError);
  const loginRequired =
    !serverNotConfigured &&
    (isLoginRequiredError(tq.error) || isLoginRequiredError(foldersError));
  const repoFiltered = repo !== "";
  const searchFiltered = search !== "";

  let emptyTitle = "没有匹配的会话";
  if (repoFiltered || searchFiltered) {
    emptyTitle = "当前筛选下没有会话";
  } else if (folder !== null) {
    emptyTitle = "这个文件夹还没有会话";
  } else if (all.length === 0) {
    emptyTitle = "还没有任何会话";
  }

  return (
    <main className="min-w-0">
      {/* 管理员设置了查看时间下限：普通用户只看得到该时间之后活跃的会话，提示一句 */}
      {visibilitySince !== null && meRole !== "admin" && (
        <p className="mb-3 rounded-md border border-amber-900/60 bg-amber-950/40 px-3 py-2 text-xs text-amber-300">
          管理员设置了查看范围：仅显示 {formatDateTime(visibilitySince)} 之后活跃过的会话。
        </p>
      )}

      {/* 统计卡片区（跟随选中视角与文件夹；个人/团队 + 7/30 天窗口 + daily 柱状图） */}
      <StatsCards folder={folder} scopeState={scopeState} loggedIn={loggedIn} />

      {folder !== null && (
        <div className="mb-3 flex flex-wrap items-baseline gap-2">
          <h2 className="truncate text-sm font-semibold text-zinc-100">
            {folderName(folder)}
          </h2>
          <span
            className="truncate font-mono text-[11px] text-zinc-500"
            title={folder || "未归类"}
          >
            {folder || "未归类"}
          </span>
          {activeFolder && (
            <span className="shrink-0 text-xs text-zinc-500">
              {activeFolder.sessions} 会话
            </span>
          )}
          {meName !== "" && activeFolder && activeFolder.mine > 0 && (
            <button
              type="button"
              onClick={() =>
                openShareDialog({
                  scope: "folder",
                  folder: folderKey,
                  label: folderKey
                    ? `${folderName(folderKey)}（${folderKey}）`
                    : "未归类",
                })
              }
              className="shrink-0 text-xs text-sky-400 hover:underline"
              title={`分享你在该文件夹上传的 ${activeFolder.mine} 个会话（含以后新增）`}
            >
              分享此文件夹
            </button>
          )}
          <button
            type="button"
            onClick={() => selectFolder(null)}
            className="shrink-0 text-xs text-sky-400 hover:underline"
          >
            全部会话
          </button>
        </div>
      )}

      {initialLoading && <p className="py-16 text-center text-sm text-zinc-500">加载中…</p>}
      {!initialLoading && serverNotConfigured && (
        <div className="mx-auto my-8 max-w-md rounded-xl border border-zinc-800 bg-zinc-900/60 p-8 text-center">
          <h2 className="text-base font-semibold text-zinc-100">尚未配置服务器地址</h2>
          <p className="mt-2 text-sm leading-6 text-zinc-400">
            尚未配置服务器地址，配置后即可开始采集并查看会话。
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
      )}
      {!initialLoading && loginRequired && (
        <LoginPrompt
          title="登录后查看会话"
          description="当前服务端需要登录账号后才能查看会话；登录后将自动绑定本机设备。"
        />
      )}
      {!initialLoading && !serverNotConfigured && !loginRequired && loadError && (
        <p className="py-16 text-center text-sm text-red-400">
          加载失败：{loadError instanceof Error ? loadError.message : "未知错误"}
        </p>
      )}
      {!initialLoading && !serverNotConfigured && !loginRequired && !loadError && filtered.length === 0 && (
        <div className="rounded-xl border border-dashed border-zinc-800 py-16 text-center">
          <p className="text-sm text-zinc-400">{emptyTitle}</p>
          {repoFiltered || searchFiltered ? (
            <div className="mt-2 flex justify-center gap-3">
              {repoFiltered && (
                <button
                  type="button"
                  onClick={() => setRepo("")}
                  className="text-xs text-sky-400 hover:underline"
                >
                  清除仓库筛选
                </button>
              )}
              {searchFiltered && (
                <button
                  type="button"
                  onClick={resetSearch}
                  className="text-xs text-sky-400 hover:underline"
                >
                  清除搜索
                </button>
              )}
            </div>
          ) : folder === null && all.length === 0 ? (
            <p className="mt-1 text-xs text-zinc-600">
              在仓库里安装 lumen CLI 后，agent 会话会自动出现在这里
            </p>
          ) : null}
        </div>
      )}

      <div className="space-y-2">
        {filtered.map((t) => (
          <div
            key={t.id}
            onContextMenu={(e: MouseEvent) => {
              e.preventDefault();
              openSessionContextMenu(e.clientX, e.clientY, t);
            }}
            className="group flex items-stretch rounded-lg border border-zinc-800 bg-zinc-900/50 transition-colors hover:border-zinc-600 [content-visibility:auto] [contain-intrinsic-size:auto_76px]"
          >
            <Link to={{ pathname: `/t/${t.id}`, search: location.search }} className="block min-w-0 flex-1 px-4 py-3">
              <div className="flex items-center justify-between gap-3">
                <div className="flex min-w-0 items-center gap-2">
                  <SourceBadge source={t.source} />
                  <span className="truncate text-sm text-zinc-200">
                    {t.model ?? "未知模型"}
                  </span>
                </div>
                <span className="shrink-0 text-xs text-zinc-500">
                  {formatRelativeTime(t.createdAt)}
                </span>
              </div>
              <div className="mt-2 flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-zinc-500">
                {folder === null && (
                  <span className="truncate" title={t.cwd ?? "未归类"}>
                    📁 {folderNames.get(t.cwd ?? "") ?? folderName(t.cwd ?? "")}
                  </span>
                )}
                {t.repoId && (
                  <span className="truncate">{repoNames.get(t.repoId) ?? t.repoId}</span>
                )}
                <span>{t.messageCount} 条消息</span>
                <span>
                  <span className="text-emerald-400">+{t.linesAdded}</span>{" "}
                  <span className="text-red-400">−{t.linesRemoved}</span>
                </span>
                <span>
                  {formatTokens(t.totalTokens)} tok · {formatCost(t.costUsd)}
                </span>
                <span className="ml-auto">
                  {t.username.trim()
                    ? `@${t.username}`
                    : transcriptAuthorLabel(t.username, t.deviceName)}
                </span>
              </div>
            </Link>
            <button
              type="button"
              aria-label="会话操作菜单"
              title="右键整行或点击此处：关联任务 / 分享"
              onClick={(e) => {
                const rect = e.currentTarget.getBoundingClientRect();
                openSessionContextMenu(rect.right, rect.bottom + 4, t);
              }}
              className="flex shrink-0 items-center justify-center rounded-r-lg border-l border-zinc-800/80 px-2.5 text-zinc-500 transition-colors hover:bg-zinc-800/60 hover:text-zinc-200"
            >
              <MoreDotsIcon />
            </button>
          </div>
        ))}
      </div>

      {/* 无限滚动哨兵 */}
      <div ref={sentinelRef} className="h-4" />
      {tq.isFetchingNextPage && (
        <p className="py-4 text-center text-xs text-zinc-600">加载更多…</p>
      )}
      {!tq.hasNextPage && all.length > 0 && (
        <p className="py-6 text-center text-xs text-zinc-700">到底了</p>
      )}
    </main>
  );
}
