// 统计页的趋势图、两个直方图与两个榜单。柱子用 div 画，不引图表库。

import { memo, type ReactNode } from "react";
import type { UsageBucket, UsageSession, UsageTrend } from "../../types";
import { barHeight, deletionShare, formatWorkTime } from "../../lib/usage";
import SessionRow from "./SessionRow";

function bar(value: number, max: number, cls: string) {
  return <div className={cls} style={{ height: `${barHeight(value, max)}%` }} />;
}

// Labels 是柱子底下的一行刻度。
function Labels({ labels }: { labels: string[] }) {
  return (
    <div className="mt-1 flex gap-1">
      {labels.map((l, i) => (
        <span key={`${l}-${i}`} className="min-w-0 flex-1 truncate text-center text-[10px] text-zinc-600">
          {l}
        </span>
      ))}
    </div>
  );
}

function Swatch({ cls }: { cls: string }) {
  return <span className={`mr-1 inline-block h-2 w-2 rounded-sm align-middle ${cls}`} />;
}

// TrendChart 每格两排、共用一根横轴，一格是一天（近 7 天）或一周：轴上是三个计数——活跃数、新开始的
// 会话数、有活动的会话数——同一把尺；轴下是 agent 累计工作时间，另用一把尺。时长和条数差着量级，
// 画在同一个尺上，小的那几根就看不见了。
// onePerson：只看一个人（「我的」或按人筛选），活跃数是活跃天数而不是人数。
export const TrendChart = memo(function TrendChart({ trend, onePerson }: { trend: UsageTrend; onePerson: boolean }) {
  const maxCount = Math.max(
    1,
    ...trend.buckets.flatMap((b) => [b.active, b.sessions, b.activeSessions]),
  );
  const maxWork = Math.max(1, ...trend.buckets.map((b) => b.workMs));
  const activeLabel = onePerson ? "活跃天数" : "活跃成员";
  const workTotal = trend.buckets.reduce((n, b) => n + b.workMs, 0);
  return (
    // 窄屏上每格有四根柱，放不下就横向滚动，不把柱挤成一条线。
    <div className="overflow-x-auto">
      <div className="min-w-[36rem]">
        <div className="flex gap-2">
          {trend.buckets.map((b) => (
            <div
              key={b.label}
              className="min-w-0 flex-1"
              title={`${b.label}：${activeLabel} ${b.active} · 新开始会话 ${b.sessions} · 会话数 ${b.activeSessions} · agent 累计工作时间 ${formatWorkTime(b.workMs)}`}
            >
              <div className="flex h-24 items-end gap-0.5">
                {bar(b.active, maxCount, "flex-1 rounded-sm bg-sky-700/80")}
                {bar(b.sessions, maxCount, "flex-1 rounded-sm bg-zinc-600")}
                {bar(b.activeSessions, maxCount, "flex-1 rounded-sm bg-teal-600/70")}
              </div>
              <div className="flex h-16 items-start gap-0.5 border-t border-zinc-700">
                {bar(b.workMs, maxWork, "flex-1 rounded-sm bg-amber-500/70")}
              </div>
            </div>
          ))}
          {trend.buckets.length === 0 && <p className="text-xs text-zinc-600">窗口内没有数据</p>}
        </div>
        <Labels labels={trend.buckets.map((b) => b.label)} />
        <p className="mt-1 flex flex-wrap gap-x-3 gap-y-1 text-[10px] text-zinc-600">
          <span>
            <Swatch cls="bg-sky-700/80" />
            {activeLabel}
          </span>
          <span>
            <Swatch cls="bg-zinc-600" />
            新开始会话{trend.unit === "week" ? "（每柱一周，从周一起）" : "（每柱一天）"}
          </span>
          <span>
            <Swatch cls="bg-teal-600/70" />
            会话数（{trend.unit === "week" ? "当周" : "当天"}有活动）
          </span>
          <span>
            <Swatch cls="bg-amber-500/70" />
            agent 累计工作时间（共 {formatWorkTime(workTotal)}）
          </span>
        </p>
      </div>
    </div>
  );
});

// Histogram 是一个分档直方图；条数写在悬停提示与下面一行里。
export const Histogram = memo(function Histogram({
  title,
  buckets,
  hint,
}: {
  title: string;
  buckets: UsageBucket[];
  hint: string;
}) {
  const max = Math.max(1, ...buckets.map((b) => b.sessions));
  return (
    <div>
      <p className="mb-1 text-xs font-medium text-zinc-400" title={hint}>
        {title}
      </p>
      <div className="flex h-24 items-end gap-2">
        {buckets.map((b) => (
          <div
            key={b.label}
            className="flex h-full flex-1 flex-col justify-end"
            title={`${b.label}：${b.sessions} 条会话`}
          >
            <div
              className="w-full rounded-sm bg-violet-700/70"
              style={{ height: `${barHeight(b.sessions, max)}%` }}
            />
          </div>
        ))}
      </div>
      <Labels labels={buckets.map((b) => b.label)} />
      <p className="mt-1 text-[10px] text-zinc-600">
        {buckets.map((b) => `${b.label}：${b.sessions}`).join(" · ")}
      </p>
    </div>
  );
});

function RankList({
  title,
  sessions,
  metric,
  showUser,
}: {
  title: string;
  sessions: UsageSession[];
  metric: (s: UsageSession) => ReactNode; // 排名依据
  showUser: boolean;
}) {
  return (
    <div className="min-w-0">
      <p className="mb-1 text-xs font-medium text-zinc-400">{title}</p>
      {sessions.length === 0 ? (
        <p className="text-xs text-zinc-600">窗口内没有这样的会话</p>
      ) : (
        sessions.map((s) => (
          <SessionRow key={s.id} s={s} showUser={showUser} trailing={metric(s)} />
        ))
      )}
    </div>
  );
}

// TopLists 是两个前 20 名榜单：只列调用者看得到的会话。
export const TopLists = memo(function TopLists({
  compactions,
  deletions,
  showUser,
}: {
  compactions: UsageSession[];
  deletions: UsageSession[];
  showUser: boolean;
}) {
  return (
    <div className="grid gap-6 lg:grid-cols-2">
      <RankList
        title="反复压缩最多的会话（前 20）"
        sessions={compactions}
        showUser={showUser}
        metric={(s) => `压缩 ${s.compactionCount} 次`}
      />
      <RankList
        title="删行占比最高的会话（前 20，改动不少于 100 行）"
        sessions={deletions}
        showUser={showUser}
        metric={(s) => `删行占 ${deletionShare(s.linesAdded, s.linesRemoved)}%`}
      />
    </div>
  );
});
