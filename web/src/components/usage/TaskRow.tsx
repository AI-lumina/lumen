// 统计页的任务行：任务号、标题、状态、处理人、周期、按期、会话数；点行进任务页。

import { Link } from "react-router-dom";
import type { UsageTask } from "../../types";
import { STATUS_DOT, STATUS_LABEL } from "../../lib/collab";
import { formatDate } from "../../lib/format";

export default function TaskRow({ tk, showProject }: { tk: UsageTask; showProject: boolean }) {
  const onTime =
    tk.onTime === null ? (
      <span className="text-zinc-600">{tk.dueAt === null ? "无截止日" : "未完成"}</span>
    ) : (
      <span className={tk.onTime ? "text-emerald-400" : "text-red-400"}>{tk.onTime ? "按期" : "超期"}</span>
    );
  return (
    <Link
      to={`/tasks/${tk.id}`}
      className="flex items-center gap-3 rounded-md px-2 py-1.5 text-xs transition-colors hover:bg-zinc-800/60"
    >
      <span className="shrink-0 font-mono text-emerald-400">{tk.id}</span>
      <span
        title={STATUS_LABEL[tk.status]}
        aria-label={STATUS_LABEL[tk.status]}
        className={`h-1.5 w-1.5 shrink-0 rounded-full ${STATUS_DOT[tk.status]}`}
      />
      <span className="min-w-0 flex-1 truncate text-zinc-200">{tk.title}</span>
      {showProject && <span className="hidden shrink-0 text-zinc-600 md:inline">{tk.projectName}</span>}
      <span className="shrink-0 text-zinc-500">
        {tk.assignee ? tk.assignee.displayName || tk.assignee.username : "未指定处理人"}
      </span>
      {tk.dueAt !== null && <span className="hidden shrink-0 text-zinc-600 xl:inline">截止 {formatDate(tk.dueAt)}</span>}
      {tk.idleDays !== null && (
        <span className="shrink-0 text-amber-400">{tk.idleDays.toFixed(1)} 天没动</span>
      )}
      {tk.cycleDays !== null && <span className="shrink-0 text-zinc-500">周期 {tk.cycleDays.toFixed(1)} 天</span>}
      {onTime}
      <span className="shrink-0 text-zinc-500">会话 {tk.links}</span>
    </Link>
  );
}
