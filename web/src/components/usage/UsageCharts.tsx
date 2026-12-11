// 统计页的趋势图、两个直方图与两个榜单。柱子用 div 画，不引图表库。

import type { ReactNode } from "react";
import type { UsageBucket, UsageSession, UsageTrend } from "../../types";
import { barHeight, deletionShare } from "../../lib/usage";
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

// TrendChart 每格两根柱：活跃数（管理范围是活跃成员数，「我的」是活跃天数）与窗口内开始的会话数。
export function TrendChart({ trend, isMe }: { trend: UsageTrend; isMe: boolean }) {
  const max = Math.max(1, ...trend.buckets.flatMap((b) => [b.active, b.sessions]));
  const activeLabel = isMe ? "活跃天数" : "活跃成员";
  return (
    <div>
      <div className="flex h-28 items-end gap-1">
        {trend.buckets.map((b) => (
          <div
            key={b.label}
            className="flex h-full min-w-0 flex-1 items-end gap-0.5"
            title={`${b.label}：${activeLabel} ${b.active} · 新开始会话 ${b.sessions}`}
          >
            {bar(b.active, max, "flex-1 rounded-sm bg-sky-700/80")}
            {bar(b.sessions, max, "flex-1 rounded-sm bg-zinc-600")}
          </div>
        ))}
        {trend.buckets.length === 0 && <p className="text-xs text-zinc-600">窗口内没有数据</p>}
      </div>
      <Labels labels={trend.buckets.map((b) => b.label)} />
      <p className="mt-1 text-[10px] text-zinc-600">
        <span className="mr-1 inline-block h-2 w-2 rounded-sm bg-sky-700/80 align-middle" />
        {activeLabel}
        <span className="ml-3 mr-1 inline-block h-2 w-2 rounded-sm bg-zinc-600 align-middle" />
        新开始会话{trend.unit === "week" ? "（每柱一周，从周一起）" : "（每柱一天）"}
      </p>
    </div>
  );
}

// Histogram 是一个分档直方图；条数写在悬停提示与下面一行里。
export function Histogram({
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
}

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
export function TopLists({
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
}
