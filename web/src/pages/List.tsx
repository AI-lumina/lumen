// 会话列表：仓库筛选 + 防抖搜索（前端过滤已加载页）+ IntersectionObserver 无限滚动。
// 列表行字段来自 TranscriptRow（queries.go）；repo 名称由 /api/repos 的 id 映射解析。

import { useEffect, useMemo, useRef, useState } from "react";
import { useInfiniteQuery, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate } from "react-router-dom";
import { api, apiPost, fetchMe } from "../api";
import type { RepoRow, TranscriptRow } from "../types";
import { formatCost, formatRelativeTime, formatTokens } from "../lib/format";
import StatsCards from "../components/StatsCards";

const PAGE_SIZE = 20;

interface TranscriptsPage {
  transcripts: TranscriptRow[];
  nextCursor: string; // 空串 = 没有下一页（read_handlers.go）
}

function SourceBadge({ source }: { source: string }) {
  const cls =
    source === "claude-code"
      ? "border-sky-800 bg-sky-950/60 text-sky-300"
      : source === "codex"
        ? "border-emerald-800 bg-emerald-950/60 text-emerald-300"
        : source === "zcode"
          ? "border-violet-800 bg-violet-950/60 text-violet-300"
          : "border-zinc-700 bg-zinc-800 text-zinc-400";
  return (
    <span className={`shrink-0 rounded border px-1.5 py-0.5 text-[10px] font-medium ${cls}`}>
      {source === "zcode" ? "ZCode" : source}
    </span>
  );
}

export default function List() {
  const [repo, setRepo] = useState("");
  const [searchInput, setSearchInput] = useState("");
  const [search, setSearch] = useState("");

  // 搜索 300ms 防抖
  useEffect(() => {
    const t = setTimeout(() => setSearch(searchInput.trim().toLowerCase()), 300);
    return () => clearTimeout(t);
  }, [searchInput]);

  const rq = useQuery({
    queryKey: ["repos"],
    queryFn: () => api<{ repos: RepoRow[] }>("/api/repos"),
  });

  // 登录态 / 角色（仅用于 admin 导航入口的显隐）
  const meQ = useQuery({ queryKey: ["me"], queryFn: fetchMe });

  const tq = useInfiniteQuery({
    queryKey: ["transcripts", repo],
    queryFn: ({ pageParam }) => {
      const qs = new URLSearchParams({ limit: String(PAGE_SIZE) });
      if (repo) qs.set("repo", repo);
      if (pageParam) qs.set("cursor", String(pageParam));
      return api<TranscriptsPage>(`/api/transcripts?${qs.toString()}`);
    },
    initialPageParam: "",
    getNextPageParam: (last) => last.nextCursor || undefined,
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
    return all.filter(
      (t) =>
        (t.model ?? "").toLowerCase().includes(search) ||
        t.username.toLowerCase().includes(search),
    );
  }, [all, search]);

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

  // 退出登录：服务端吊销会话 → 清空缓存（避免下一个用户看到残留渲染）→ 回登录页。
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  async function onLogout() {
    try {
      await apiPost("/api/auth/logout");
    } catch {
      // 会话已失效（401 会跳登录页）也继续清理本地状态
    }
    queryClient.clear();
    navigate("/login", { replace: true });
  }

  return (
    <div className="mx-auto max-w-4xl px-4 py-6">
      <div className="mb-4 flex items-end justify-between gap-4">
        <h1 className="text-xl font-semibold tracking-tight">lumen</h1>
        <div className="flex items-center gap-2">
          <Link
            to="/shares"
            className="rounded-md border border-zinc-700 px-2.5 py-1.5 text-sm text-zinc-300 transition-colors hover:border-zinc-500 hover:text-zinc-100"
          >
            资源库
          </Link>
          {meQ.data?.user.role === "admin" && (
            <Link
              to="/admin"
              className="rounded-md border border-zinc-700 px-2.5 py-1.5 text-sm text-zinc-300 transition-colors hover:border-zinc-500 hover:text-zinc-100"
            >
              管理
            </Link>
          )}
          <button
            type="button"
            onClick={onLogout}
            title={`退出 ${meQ.data?.user.username ?? ""}`}
            className="rounded-md border border-zinc-700 px-2.5 py-1.5 text-sm text-zinc-300 transition-colors hover:border-zinc-500 hover:text-zinc-100"
          >
            退出
          </button>
          <input
            type="search"
            placeholder="搜索模型 / 用户…"
            value={searchInput}
            onChange={(e) => setSearchInput(e.target.value)}
            className="w-48 rounded-md border border-zinc-700 bg-zinc-950 px-3 py-1.5 text-sm outline-none focus:border-zinc-500"
          />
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
        </div>
      </div>

      {/* 统计卡片区（个人/团队 + 7/30 天窗口 + daily 柱状图） */}
      <StatsCards />

      {initialLoading && <p className="py-16 text-center text-sm text-zinc-500">加载中…</p>}
      {!initialLoading && loadError && (
        <p className="py-16 text-center text-sm text-red-400">
          加载失败：{loadError instanceof Error ? loadError.message : "未知错误"}
        </p>
      )}
      {!initialLoading && !loadError && filtered.length === 0 && (
        <div className="rounded-xl border border-dashed border-zinc-800 py-16 text-center">
          <p className="text-sm text-zinc-400">
            {all.length === 0 ? "还没有任何会话" : "没有匹配的会话"}
          </p>
          {all.length === 0 ? (
            <p className="mt-1 text-xs text-zinc-600">
              在仓库里安装 lumen CLI 后，agent 会话会自动出现在这里
            </p>
          ) : (
            <p className="mt-1 text-xs text-zinc-600">换个搜索词或清空筛选试试</p>
          )}
        </div>
      )}

      <div className="space-y-2">
        {filtered.map((t) => (
          <Link
            key={t.id}
            to={`/t/${t.id}`}
            className="block rounded-lg border border-zinc-800 bg-zinc-900/50 px-4 py-3 transition-colors hover:border-zinc-600"
          >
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
              {t.repoId && <span className="truncate">{repoNames.get(t.repoId) ?? t.repoId}</span>}
              <span>{t.messageCount} 条消息</span>
              <span>
                <span className="text-emerald-400">+{t.linesAdded}</span>{" "}
                <span className="text-red-400">−{t.linesRemoved}</span>
              </span>
              <span>
                {formatTokens(t.totalTokens)} tok · {formatCost(t.costUsd)}
              </span>
              <span className="ml-auto">@{t.username}</span>
            </div>
          </Link>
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
    </div>
  );
}
