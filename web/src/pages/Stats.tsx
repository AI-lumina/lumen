// /stats 统计页（AI 使用观察，设计 2026-12-10 usage-stats）：按范围（我的 / 全站 / 某个项目）和
// 时间窗口（近 7 / 30 / 90 天）看成员的 AI 使用、任务交付与返工线索，每个数字都能下钻。
// 范围、项目、天数写在网址里，可以收藏。数据源：GET /api/stats/usage 及其下的 sessions / tasks。

import { useMemo, useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { useSearchParams } from "react-router-dom";
import { api, ApiError, fetchMe } from "../api";
import type { ProjectSummary, UsageOverview } from "../types";
import {
  USAGE_DAYS,
  parseUsageParams,
  sortMembers,
  usageQuery,
  type DrillTarget,
  type MemberSortKey,
  type UsageParams,
} from "../lib/usage";
import TopNav from "../components/TopNav";
import Drilldown from "../components/usage/Drilldown";
import MemberTable, { MemberCards } from "../components/usage/MemberTable";
import TaskPanel from "../components/usage/TaskPanel";
import { describeUsageError } from "../components/usage/UsageList";
import { Histogram, TopLists, TrendChart } from "../components/usage/UsageCharts";
import { segBtn } from "../components/usage/ui";

const selectCls =
  "rounded-md border border-zinc-700 bg-zinc-900 px-2 py-1 text-xs text-zinc-200 outline-none focus:border-zinc-500";

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="mb-6 rounded-xl border border-zinc-800 bg-zinc-900/30 p-4">
      <h2 className="mb-3 text-base font-semibold tracking-tight">{title}</h2>
      {children}
    </section>
  );
}

export default function Stats() {
  const meQ = useQuery({ queryKey: ["me"], queryFn: fetchMe, retry: false });
  const [searchParams, setSearchParams] = useSearchParams();
  const isAdmin = meQ.data?.user.role === "admin";
  // 范围缺省随角色：站点管理员进「全站」，其他人进「我的」。网址里没写时不回写网址。
  const params = useMemo(
    () => parseUsageParams(searchParams.toString(), isAdmin),
    [searchParams, isAdmin],
  );
  const [sortKey, setSortKey] = useState<MemberSortKey>("activeDays");
  const [sortDir, setSortDir] = useState<"asc" | "desc">("desc");
  const [picked, setPicked] = useState<DrillTarget | null>(null);

  // 范围下拉的候选：站点管理员能看全部项目，项目管理员能看自己管理的项目。
  const projectsQ = useQuery({
    queryKey: ["projects"],
    queryFn: () => api<{ projects: ProjectSummary[] }>("/api/projects"),
    enabled: meQ.isSuccess,
  });
  const manageable = (projectsQ.data?.projects ?? []).filter((p) => isAdmin || p.role === "admin");
  const showScope = isAdmin || manageable.length > 0;
  const isMe = params.scope === "me";

  // 改范围或天数：写进网址，并收起已展开的明细（它属于上一个范围）。
  const go = (next: UsageParams) => {
    setPicked(null);
    setSearchParams(usageQuery(next), { replace: true });
  };

  const query = usageQuery(params);
  const q = useQuery({
    queryKey: ["usage", query],
    queryFn: () => api<UsageOverview>(`/api/stats/usage?${query}`),
    enabled: meQ.isSuccess,
  });
  const data = q.data;
  const rows = useMemo(
    () => sortMembers(data?.team?.rows ?? [], sortKey, sortDir),
    [data, sortKey, sortDir],
  );

  function onSort(key: MemberSortKey) {
    if (key === sortKey) {
      setSortDir((d) => (d === "desc" ? "asc" : "desc"));
    } else {
      setSortKey(key);
      setSortDir("desc");
    }
  }

  // 范围被拒绝（不是管理员 / 项目看不到）：给一条回到「我的」的路，而不是让人重试。
  const denied =
    q.error instanceof ApiError &&
    (q.error.status === 403 || q.error.status === 404) &&
    q.error.code !== "endpoint_missing";
  const selectValue = params.scope === "project" ? `project:${params.project}` : params.scope;
  // 网址里的项目不在候选里（例如已归档）：补一个占位选项，下拉才显示得出当前值。
  const projectMissing =
    params.scope === "project" && !manageable.some((p) => p.id === params.project);

  const drilldown = picked && (
    <Drilldown
      key={JSON.stringify(picked)}
      query={query}
      target={picked}
      showProject={params.scope === "team"}
      onClose={() => setPicked(null)}
    />
  );

  return (
    <div className="mx-auto max-w-6xl px-4 py-6">
      <TopNav />

      <div className="mb-4 flex flex-wrap items-end justify-between gap-3">
        <h1 className="text-xl font-semibold tracking-tight">统计</h1>
        <div className="flex flex-wrap items-center gap-2">
          {showScope && (
            <select
              value={selectValue}
              onChange={(e) => {
                const v = e.target.value;
                if (v === "me" || v === "team") {
                  go({ scope: v, days: params.days });
                } else {
                  go({ scope: "project", project: v.slice("project:".length), days: params.days });
                }
              }}
              aria-label="范围"
              className={selectCls}
            >
              <option value="me">我的</option>
              {isAdmin && <option value="team">全站</option>}
              {manageable.map((p) => (
                <option key={p.id} value={`project:${p.id}`}>
                  项目：{p.name}
                </option>
              ))}
              {projectMissing && <option value={selectValue}>项目</option>}
            </select>
          )}
          <div className="flex overflow-hidden rounded-md border border-zinc-700">
            {USAGE_DAYS.map((d) => (
              <button
                key={d}
                type="button"
                onClick={() => go({ ...params, days: d })}
                className={segBtn(params.days === d)}
              >
                {d} 天
              </button>
            ))}
          </div>
        </div>
      </div>

      {(meQ.isLoading || q.isLoading) && (
        <p className="py-16 text-center text-sm text-zinc-500">加载中…</p>
      )}
      {q.error && (
        <div className="rounded-xl border border-red-900 bg-red-950/50 p-6 text-center">
          <p className="text-sm text-red-300">
            {denied ? "没有权限查看这个范围" : describeUsageError(q.error, "统计")}
          </p>
          <button
            type="button"
            onClick={() => {
              if (denied) {
                go({ scope: "me", days: params.days });
              } else {
                void q.refetch();
              }
            }}
            className="mt-3 rounded-md border border-zinc-700 px-3 py-1.5 text-sm text-zinc-300 hover:border-zinc-500 hover:text-zinc-100"
          >
            {denied ? "回到我的" : "重试"}
          </button>
        </div>
      )}

      {data && (
        <>
          <Section
            title={
              isMe
                ? `近 ${data.days} 天活跃 ${data.me?.activeDays ?? 0} 天`
                : `近 ${data.days} 天活跃成员 ${data.team?.active ?? 0} 人，共 ${data.team?.total ?? 0} 人`
            }
          >
            <TrendChart trend={data.trend} isMe={isMe} />
          </Section>

          {/* 项目范围的那句说明（会话只算关联目录的）在成员表自己脚下，不在这里重复。 */}
          <Section title={isMe ? "我的数字" : "成员"}>
            {isMe && data.me && (
              <>
                <MemberCards row={data.me} onPick={setPicked} picked={picked} />
                {drilldown}
              </>
            )}
            {!isMe && (
              <>
                <MemberTable
                  rows={rows}
                  projectScope={params.scope === "project"}
                  sortKey={sortKey}
                  sortDir={sortDir}
                  onSort={onSort}
                  onPick={setPicked}
                  picked={picked}
                />
                {drilldown}
              </>
            )}
          </Section>

          <TaskPanel query={query} summary={data.tasks} showProject={params.scope === "team"} />
          <p className="-mt-4 mb-6 text-xs text-zinc-600">
            成员表各行相加可能不等于任务汇总：汇总里还有没指定处理人的任务和已离开项目的成员做的任务。
            按期按现在的截止时间算。
          </p>

          <Section title="用法">
            <div className="grid gap-6 lg:grid-cols-2">
              <Histogram
                title="会话长度分布"
                buckets={data.lengths}
                hint="窗口内开始的会话按消息数分档"
              />
              <Histogram
                title="工具调用/提问分布"
                buckets={data.toolsPerPrompt}
                hint="按单条会话的「工具调用 ÷ 提问数」分档；没有提问的会话不参与"
              />
            </div>
            <div className="mt-6">
              <TopLists
                compactions={data.topCompactions}
                deletions={data.topDeletions}
                showUser={!isMe}
              />
            </div>
          </Section>
        </>
      )}
    </div>
  );
}
