// 统计页的任务区：四个汇总数 + 三个筛选页签（全部 / 完成后又开了会话 / 进行中很久）+ 任务列表。

import { memo, useState } from "react";
import type { UsageTaskSummary } from "../../types";
import { formatOnTime, formatRate, formatRatio } from "../../lib/usage";
import TaskRow from "./TaskRow";
import UsageList from "./UsageList";
import { segBtn } from "./ui";

type TaskFilter = "done" | "reworked" | "stalled";

const FILTERS: { key: TaskFilter; label: string; empty: string }[] = [
  { key: "done", label: "全部", empty: "窗口内没有完成的任务" },
  { key: "reworked", label: "完成后又开了会话", empty: "窗口内没有完成后又开了会话的任务" },
  { key: "stalled", label: "进行中很久", empty: "没有停了很久的进行中任务" },
];
const IDLE_DAYS = [7, 14, 30] as const;

function Stat({ label, value, sub }: { label: string; value: string; sub?: string }) {
  return (
    <div className="min-w-0">
      <p className="text-xs text-zinc-500">{label}</p>
      <p className="mt-0.5 text-lg font-semibold tabular-nums text-zinc-100">{value}</p>
      {sub && <p className="text-xs text-zinc-600">{sub}</p>}
    </div>
  );
}

const TaskPanel = memo(function TaskPanel({
  query,
  summary,
  showProject,
  who,
}: {
  query: string; // 范围与天数的查询串（按人筛选时带着 user：只列这个人负责的任务）
  summary: UsageTaskSummary;
  showProject: boolean; // 全站范围要标出任务属于哪个项目
  who?: string; // 按人筛选时的成员名字，写在标题里
}) {
  const [filter, setFilter] = useState<TaskFilter>("done");
  const [idle, setIdle] = useState<(typeof IDLE_DAYS)[number]>(14);
  const path =
    filter === "stalled"
      ? `/api/stats/usage/tasks?${query}&filter=stalled&idle=${idle}`
      : `/api/stats/usage/tasks?${query}&filter=${filter}`;
  const current = FILTERS.find((f) => f.key === filter) ?? FILTERS[0];
  return (
    <section className="mb-6 rounded-xl border border-zinc-800 bg-zinc-900/30 p-4">
      <h2 className="mb-3 text-base font-semibold tracking-tight">
        任务{who && <span className="text-sm font-normal text-zinc-400">（{who} 负责的）</span>}
      </h2>
      <div className="mb-3 flex flex-wrap gap-x-8 gap-y-2">
        <Stat label="完成" value={String(summary.done)} />
        <Stat
          label="按期（按时 / 有截止日）"
          value={formatOnTime(summary.onTime, summary.withDue)}
          sub={`有截止日的占 ${formatRate(summary.withDue, summary.done)}`}
        />
        <Stat label="周期中位数" value={formatRatio(summary.cycleMedianDays)} sub="创建到完成，单位天" />
        <Stat
          label="每任务会话数"
          value={formatRatio(summary.sessionsPerDoneTask)}
          sub={`挂了会话的占 ${formatRate(summary.linkedDone, summary.done)}`}
        />
      </div>
      <div className="mb-1 flex flex-wrap items-center gap-2">
        <div className="flex overflow-hidden rounded-md border border-zinc-700">
          {FILTERS.map((f) => (
            <button
              key={f.key}
              type="button"
              onClick={() => setFilter(f.key)}
              className={segBtn(filter === f.key)}
            >
              {f.label}
            </button>
          ))}
        </div>
        {filter === "stalled" && (
          <div className="flex overflow-hidden rounded-md border border-zinc-700">
            {IDLE_DAYS.map((n) => (
              <button
                key={n}
                type="button"
                onClick={() => setIdle(n)}
                className={segBtn(idle === n)}
              >
                {n} 天没动
              </button>
            ))}
          </div>
        )}
      </div>
      {filter === "reworked" && (
        <p className="mb-1 px-1 text-xs text-zinc-600">
          这是返工的线索，不是结论：收尾、补充、提问都会落进来，点开看。
        </p>
      )}
      <UsageList
        path={path}
        empty={current.empty}
        render={(p) =>
          "tasks" in p
            ? p.tasks.map((tk) => <TaskRow key={tk.id} tk={tk} showProject={showProject} />)
            : null
        }
      />
    </section>
  );
});

export default TaskPanel;
