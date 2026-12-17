// 统计页两个列表（下钻明细、任务区）共用的分页取数与「加载更多」。每页 50 行，按 offset 接着取。
// 加载失败就地报错并给重试，不影响页面上其它部分。

import type { ReactNode } from "react";
import { useInfiniteQuery } from "@tanstack/react-query";
import { api, ApiError, isLoginRequiredError, isServerNotConfiguredError } from "../../api";
import type { UsageSessionPage, UsageTaskPage } from "../../types";

export type UsagePage = UsageSessionPage | UsageTaskPage;

const PAGE = 50;
const rowCount = (p: UsagePage) => ("sessions" in p ? p.sessions.length : p.tasks.length);

// describeUsageError 把接口错误翻成一句人话。汇总与明细共用：what 是出错的那一块（「统计」），
// 不传就是明细自己。
export function describeUsageError(err: unknown, what = ""): string {
  if (err instanceof ApiError && err.code === "endpoint_missing") {
    return "服务端版本过旧：缺少统计接口（/api/stats/usage）。请先升级 lumen-server，再刷新。";
  }
  return `${what}加载失败`;
}

function useUsagePages(path: string) {
  return useInfiniteQuery({
    queryKey: ["usage-pages", path],
    queryFn: ({ pageParam }) => api<UsagePage>(`${path}&limit=${PAGE}&offset=${pageParam * PAGE}`),
    initialPageParam: 0,
    getNextPageParam: (last, all) =>
      all.reduce((n, p) => n + rowCount(p), 0) < last.total ? all.length : undefined,
    retry: (count, err) =>
      !isLoginRequiredError(err) && !isServerNotConfiguredError(err) && count < 2,
  });
}

export default function UsageList({
  path,
  empty,
  note,
  render,
}: {
  path: string; // 不带分页参数的接口地址
  empty: string; // 一行都没有时的话
  note?: (first: UsagePage) => ReactNode; // 列表末尾的说明（例如无权查看的条数）
  render: (page: UsagePage) => ReactNode;
}) {
  const q = useUsagePages(path);
  const pages = q.data?.pages ?? [];
  const count = pages.reduce((n, p) => n + rowCount(p), 0);
  if (q.isLoading) return <p className="px-2 py-3 text-xs text-zinc-500">加载中…</p>;
  if (q.error) {
    return (
      <p className="px-2 py-3 text-xs text-red-300">
        {describeUsageError(q.error)}
        <button
          type="button"
          onClick={() => void q.refetch()}
          className="ml-2 underline hover:text-red-200"
        >
          重试
        </button>
      </p>
    );
  }
  return (
    <>
      {pages.map((p, i) => <div key={i}>{render(p)}</div>)}
      {count === 0 && <p className="px-2 py-3 text-xs text-zinc-600">{empty}</p>}
      {pages.length > 0 && note?.(pages[0])}
      {q.hasNextPage && (
        <button
          type="button"
          onClick={() => void q.fetchNextPage()}
          disabled={q.isFetchingNextPage}
          className="mt-1 w-full rounded-md border border-zinc-800 py-1.5 text-xs text-zinc-400 transition-colors hover:border-zinc-600 hover:text-zinc-200 disabled:opacity-40"
        >
          {q.isFetchingNextPage ? "加载中…" : "加载更多"}
        </button>
      )}
    </>
  );
}
