// 统计页的下钻明细：成员行（或「我的」数字卡）上点一个数字，这里列出它底下的会话或任务。
// 只拿得到调用者看得到的行，其余在末尾以条数说明——条数加行数正好是汇总里的那个数字。

import type { DrillTarget } from "../../lib/usage";
import SessionRow from "./SessionRow";
import TaskRow from "./TaskRow";
import UsageList from "./UsageList";

export default function Drilldown({
  query,
  target,
  showProject,
  onClose,
}: {
  query: string; // 范围与天数的查询串
  target: DrillTarget;
  showProject: boolean; // 全站范围的任务明细标出所属项目
  onClose: () => void;
}) {
  const base =
    target.kind === "sessions"
      ? `/api/stats/usage/sessions?${query}&user=${encodeURIComponent(target.user)}&view=${target.view}`
      : `/api/stats/usage/tasks?${query}&user=${encodeURIComponent(target.user)}&filter=${target.filter}`;
  const sessions = target.kind === "sessions";
  return (
    <div className="mt-3 rounded-lg border border-zinc-800 bg-zinc-900/40 p-2">
      <div className="mb-1 flex items-center gap-2 px-2">
        <p className="text-sm font-medium text-zinc-200">{target.title}</p>
        <button
          type="button"
          onClick={onClose}
          className="ml-auto text-xs text-zinc-500 hover:text-zinc-300"
        >
          收起
        </button>
      </div>
      <UsageList
        path={base}
        empty={sessions ? "窗口内没有这样的会话" : "窗口内没有这样的任务"}
        note={(first) =>
          "hidden" in first && first.hidden > 0 ? (
            <p className="px-2 py-2 text-xs text-zinc-600">另有 {first.hidden} 条你无权查看</p>
          ) : null
        }
        render={(p) =>
          "sessions" in p
            ? p.sessions.map((s) => <SessionRow key={s.id} s={s} showUser={false} />)
            : p.tasks.map((tk) => <TaskRow key={tk.id} tk={tk} showProject={showProject} />)
        }
      />
    </div>
  );
}
