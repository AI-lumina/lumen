// 会话列表：左侧项目文件夹栏（按 cwd 归类）+ 仓库次级筛选 + 防抖搜索 + 无限滚动。
// folder 选择存 URL（?folder=<cwd>），统计卡片跟随；名称/父目录由 lib/folder 派生。
// 本人会话的行上有「分享」与「关联任务」两个入口。

import { Suspense, lazy, useEffect, useMemo, useRef, useState } from "react";
import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { Link, useSearchParams } from "react-router-dom";
import { api, fetchMeOptional, isLoginRequiredError, isServerNotConfiguredError } from "../api";
import type { FolderGroup, RepoRow, TranscriptRow } from "../types";
import {
  formatCost,
  formatDateTime,
  formatRelativeTime,
  formatTokens,
  transcriptAuthorLabel,
} from "../lib/format";
import { folderName } from "../lib/folder";
import StatsCards from "../components/StatsCards";
import TopNav from "../components/TopNav";
import FolderSidebar from "../components/FolderSidebar";
import SourceBadge from "../components/SourceBadge";
import LoginPrompt from "../components/LoginPrompt";
import { useLoginModal } from "../components/LoginModal";
import { inShell } from "../shell";
import type { ShareTarget } from "../components/ShareDialog";

const ShareDialog = lazy(() => import("../components/ShareDialog"));
const LinkTaskDialog = lazy(() => import("../components/LinkTaskDialog"));

// 独立受控防抖输入框：把按键输入状态隔离在内部，防止每敲一个字符都重渲整个列表页与数百张会话卡片。
function DebouncedSearchInput({ onDebouncedChange }: { onDebouncedChange: (v: string) => void }) {
  const [val, setVal] = useState("");
  useEffect(() => {
    const t = setTimeout(() => onDebouncedChange(val.trim().toLowerCase()), 300);
    return () => clearTimeout(t);
  }, [val, onDebouncedChange]);
  return (
    <input
      type="search"
      placeholder="搜索模型 / 用户 / 设备 / 目录…"
      value={val}
      onChange={(e) => setVal(e.target.value)}
      className="w-48 rounded-md border border-zinc-700 bg-zinc-950 px-3 py-1.5 text-sm outline-none focus:border-zinc-500"
    />
  );
}

const PAGE_SIZE = 20;

interface TranscriptsPage {
  transcripts: TranscriptRow[];
  nextCursor: string; // 空串 = 没有下一页（read_handlers.go）
}

export default function List() {
  const [searchParams, setSearchParams] = useSearchParams();
  const folder = searchParams.has("folder") ? (searchParams.get("folder") ?? "") : null;
  const [repo, setRepo] = useState("");
  const [search, setSearch] = useState("");
  const [searchResetKey, setSearchResetKey] = useState(0);
  const [shareTarget, setShareTarget] = useState<ShareTarget | null>(null);
  const [linkTarget, setLinkTarget] = useState<{ id: string; label: string } | null>(null);
  const { openLoginModal } = useLoginModal();
  // 分享入口只对本人会话显示；wire 上没有 userId（Go json:"-"），按唯一的用户名判断。
  const meQ = useQuery({ queryKey: ["me"], queryFn: fetchMeOptional, retry: false });
  const meName = meQ.data?.user.username ?? "";
  const visibilitySince = meQ.data?.visibilitySince ?? null;
  const shouldRetry = (count: number, err: Error) =>
    !isLoginRequiredError(err) && !isServerNotConfiguredError(err) && count < 2;

  function selectFolder(key: string | null) {
    setSearchParams(
      (prev) => {
        const next = new URLSearchParams(prev);
        if (key === null) next.delete("folder");
        else next.set("folder", key);
        return next;
      },
      { replace: false },
    );
  }

  const foldersQ = useQuery({
    queryKey: ["folders"],
    queryFn: ({ signal }) => api<{ folders: FolderGroup[] }>("/api/transcripts/folders", { signal }),
    retry: shouldRetry,
  });
  const folders = useMemo(() => foldersQ.data?.folders ?? [], [foldersQ.data]);
  const totalSessions = useMemo(
    () => folders.reduce((n, f) => n + f.sessions, 0),
    [folders],
  );
  const folderNames = useMemo(() => {
    const map = new Map<string, string>();
    for (const f of folders) map.set(f.key, folderName(f.path));
    return map;
  }, [folders]);
  const folderKey = folder ?? "";
  const activeFolder = folder === null ? null : folders.find((f) => f.key === folderKey);
  const folderMissing = folder !== null && !folders.some((f) => f.key === folderKey);

  const rq = useQuery({
    queryKey: ["repos"],
    queryFn: () => api<{ repos: RepoRow[] }>("/api/repos"),
    retry: shouldRetry,
  });

  const tq = useInfiniteQuery({
    queryKey: ["transcripts", folder, repo],
    queryFn: ({ pageParam, signal }) => {
      const qs = new URLSearchParams({ limit: String(PAGE_SIZE) });
      if (folder !== null) qs.set("folder", folder);
      if (repo) qs.set("repo", repo);
      if (pageParam) qs.set("cursor", String(pageParam));
      return api<TranscriptsPage>(`/api/transcripts?${qs.toString()}`, { signal });
    },
    initialPageParam: "",
    getNextPageParam: (last) => last.nextCursor || undefined,
    retry: shouldRetry,
  });

  // repoId → repo 名（列表行里只有 repoId）
  const repoNames = useMemo(() => {
    const map = new Map<string, string>();
    for (const r of rq.data?.repos ?? []) map.set(r.id, r.repo);
    return map;
  }, [rq.data]);

  const all = useMemo(
    () => (tq.data ? tq.data.pages.flatMap((p) => p.transcripts) : []),
    [tq.data],
  );

  const filtered = useMemo(() => {
    if (!search) return all;
    return all.filter((t) => {
      const cwd = t.cwd ?? "";
      const name = folderNames.get(cwd) ?? folderName(cwd);
      return (
        (t.model ?? "").toLowerCase().includes(search) ||
        t.username.toLowerCase().includes(search) ||
        (t.deviceName ?? "").toLowerCase().includes(search) ||
        name.toLowerCase().includes(search) ||
        cwd.toLowerCase().includes(search)
      );
    });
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
    isServerNotConfiguredError(tq.error) || isServerNotConfiguredError(foldersQ.error);
  const loginRequired =
    !serverNotConfigured &&
    (isLoginRequiredError(tq.error) || isLoginRequiredError(foldersQ.error));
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
    <div className="mx-auto max-w-7xl px-4 py-6">
      <TopNav>
        <select
          value={folder === null ? "__all__" : folder}
          onChange={(e) => selectFolder(e.target.value === "__all__" ? null : e.target.value)}
          className="rounded-md border border-zinc-700 bg-zinc-950 px-2 py-1.5 text-sm text-zinc-300 outline-none focus:border-zinc-500 lg:hidden"
        >
          <option value="__all__">全部会话</option>
          {folders.map((f) => (
            <option key={f.key || "__uncategorized__"} value={f.key}>
              {folderName(f.path)}
            </option>
          ))}
          {folderMissing && (
            <option value={folderKey}>{folderName(folderKey)}</option>
          )}
        </select>
        <DebouncedSearchInput key={searchResetKey} onDebouncedChange={setSearch} />
        <select
          value={repo}
          onChange={(e) => setRepo(e.target.value)}
          className="rounded-md border border-zinc-700 bg-zinc-950 px-2 py-1.5 text-sm text-zinc-300 outline-none focus:border-zinc-500"
        >
          <option value="">全部仓库</option>
          {(rq.data?.repos ?? []).map((r) => (
            <option key={r.id} value={r.id}>
              {r.repo}
            </option>
          ))}
        </select>
      </TopNav>

      <div className="lg:grid lg:grid-cols-[240px_minmax(0,1fr)] lg:gap-6">
        <FolderSidebar
          folders={folders}
          total={totalSessions}
          active={folder}
          loading={foldersQ.isLoading}
          error={foldersQ.isError && !serverNotConfigured && !loginRequired}
          onSelect={selectFolder}
          onRetry={() => void foldersQ.refetch()}
        />

        <main className="min-w-0">
          {/* 管理员设置了查看时间下限：普通用户只看得到该时间之后活跃的会话，提示一句 */}
          {visibilitySince !== null && meQ.data?.user.role !== "admin" && (
            <p className="mb-3 rounded-md border border-amber-900/60 bg-amber-950/40 px-3 py-2 text-xs text-amber-300">
              管理员设置了查看范围：仅显示 {formatDateTime(visibilitySince)} 之后活跃过的会话。
            </p>
          )}
          {/* 统计卡片区（跟随选中文件夹；个人/团队 + 7/30 天窗口 + daily 柱状图） */}
          <StatsCards folder={folder} />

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
                    setShareTarget({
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
                      onClick={() => {
                        setSearchResetKey((k) => k + 1);
                        setSearch("");
                      }}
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
                className="flex items-stretch rounded-lg border border-zinc-800 bg-zinc-900/50 transition-colors hover:border-zinc-600 [content-visibility:auto] [contain-intrinsic-size:auto_76px]"
              >
                <Link to={`/t/${t.id}`} className="block min-w-0 flex-1 px-4 py-3">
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
                    {t.repoId && <span className="truncate">{repoNames.get(t.repoId) ?? t.repoId}</span>}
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
                {meName !== "" && t.username === meName && (
                  <>
                    <button
                      type="button"
                      onClick={() =>
                        setShareTarget({
                          scope: "session",
                          transcriptId: t.id,
                          folder: t.cwd ?? "",
                          label: `${t.model ?? "未知模型"} · ${
                            folderNames.get(t.cwd ?? "") ?? folderName(t.cwd ?? "")
                          }`,
                        })
                      }
                      title="分享这个会话（可只分享这一个，或整个文件夹）"
                      className="shrink-0 border-l border-zinc-800 px-3 text-xs text-sky-400 transition-colors hover:bg-zinc-800/60 hover:text-sky-300"
                    >
                      分享
                    </button>
                    <button
                      type="button"
                      onClick={() =>
                        setLinkTarget({
                          id: t.id,
                          label: `${t.model ?? "未知模型"} · ${
                            folderNames.get(t.cwd ?? "") ?? folderName(t.cwd ?? "")
                          }`,
                        })
                      }
                      title="把这条会话挂到任务上（会话需先归属某个项目）"
                      className="shrink-0 rounded-r-lg border-l border-zinc-800 px-3 text-xs text-emerald-400 transition-colors hover:bg-zinc-800/60 hover:text-emerald-300"
                    >
                      关联任务
                    </button>
                  </>
                )}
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
      </div>

      <Suspense fallback={null}>
        {shareTarget && (
          <ShareDialog target={shareTarget} onClose={() => setShareTarget(null)} />
        )}
        {linkTarget && (
          <LinkTaskDialog
            transcriptId={linkTarget.id}
            label={linkTarget.label}
            onClose={() => setLinkTarget(null)}
          />
        )}
      </Suspense>
    </div>
  );
}
