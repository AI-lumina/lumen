// 统计页的成员表（管理范围）与「我的」数字卡：每个数字可点，点下去在下方展开它底下的明细。
// 点表头排序；缺省按活跃天数降序、用户名升序（接口就是这么返回的）。

import { memo } from "react";
import type { UsageMember } from "../../types";
import {
  drillOf,
  formatOnTime,
  formatRatio,
  sameTarget,
  type DrillTarget,
  type MemberSortKey,
} from "../../lib/usage";
import { cardCls } from "./ui";

// COLUMNS 是成员表的九个数字列：标签、排序键、悬停说明（口径的速记）。
export const COLUMNS: { key: MemberSortKey; label: string; hint: string }[] = [
  { key: "activeDays", label: "活跃天数", hint: "窗口内有会话活动的天数；跨天的会话每天都算" },
  { key: "sessions", label: "会话", hint: "窗口内开始的会话数" },
  { key: "prompts", label: "提问", hint: "这些会话里本人发的消息数之和" },
  {
    key: "toolsPerPrompt",
    label: "工具调用/提问",
    hint: "每次提问带出多少次工具调用：低是一问一答，高是把活交给 agent 连着干",
  },
  { key: "compactedSessions", label: "反复压缩", hint: "压缩了 2 次及以上的会话数" },
  { key: "tasksDone", label: "完成", hint: "窗口内完成、本人是处理人的任务" },
  { key: "onTime", label: "按期", hint: "完成的任务里，有截止日的当中按时完成的：按时数 / 有截止日数" },
  { key: "tasksCreated", label: "创建", hint: "窗口内创建、本人是创建者的任务" },
  { key: "tasksCollab", label: "协作", hint: "窗口内完成、本人参与的任务；仅关注的不算" },
];

function cell(row: UsageMember, key: MemberSortKey): string {
  switch (key) {
    case "toolsPerPrompt":
      return formatRatio(row.toolsPerPrompt);
    case "onTime":
      return formatOnTime(row.onTime, row.withDue);
    default:
      return String(row[key]);
  }
}

const MemberTable = memo(function MemberTable({
  rows,
  projectScope,
  sortKey,
  sortDir,
  onSort,
  onPick,
  picked,
}: {
  rows: UsageMember[];
  projectScope: boolean;
  sortKey: MemberSortKey;
  sortDir: "asc" | "desc";
  onSort: (key: MemberSortKey) => void;
  onPick: (target: DrillTarget) => void;
  picked: DrillTarget | null;
}) {
  const hasDept = rows.some((r) => Boolean(r.departmentPath));
  return (
    <div className="overflow-x-auto">
      <table className="w-full min-w-max text-left text-xs">
        <thead>
          <tr className="border-b border-zinc-800 text-zinc-500">
            <th className="px-2 py-1.5 font-medium">成员</th>
            {hasDept && <th className="px-2 py-1.5 font-medium">部门</th>}
            {COLUMNS.map((c) => (
              <th key={c.key} className="px-2 py-1.5 font-medium">
                <button
                  type="button"
                  onClick={() => onSort(c.key)}
                  title={c.hint}
                  className="hover:text-zinc-200"
                >
                  {c.label}
                  {c.key === sortKey ? (sortDir === "desc" ? " ↓" : " ↑") : ""}
                </button>
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map((row) => (
            <tr key={row.user.id} className="border-b border-zinc-800/60 last:border-0">
              <td className="whitespace-nowrap px-2 py-1.5 text-zinc-200">
                {row.user.displayName || row.user.username}
                {projectScope && row.foldersLinked === 0 && (
                  <span
                    title="这个成员还没有把目录关联到项目，他的会话不会出现在项目统计里"
                    className="ml-2 rounded border border-amber-800 bg-amber-950/60 px-1.5 py-0.5 text-[10px] text-amber-300"
                  >
                    未关联目录
                  </span>
                )}
              </td>
              {hasDept && (
                <td
                  className="max-w-44 truncate px-2 py-1.5 text-zinc-400"
                  title={row.departmentPath || "未分配部门"}
                >
                  {row.departmentPath || "—"}
                </td>
              )}
              {COLUMNS.map((c) => {
                const target = drillOf(row, c.key);
                return (
                  <td key={c.key} className="px-2 py-1.5">
                    <button
                      type="button"
                      onClick={() => onPick(target)}
                      title={c.hint}
                      className={`w-full rounded px-1.5 py-0.5 text-right tabular-nums transition-colors hover:bg-zinc-800 ${
                        sameTarget(picked, target) ? "bg-sky-950/60 text-sky-200" : "text-zinc-200"
                      }`}
                    >
                      {cell(row, c.key)}
                    </button>
                  </td>
                );
              })}
            </tr>
          ))}
        </tbody>
      </table>
      {projectScope && (
        <p className="mt-2 text-xs text-zinc-600">
          会话只统计通过关联目录归属本项目的；标了「未关联目录」的成员，会话数一定是 0。
        </p>
      )}
      {rows.length === 0 && <p className="mt-2 text-xs text-zinc-600">这个范围里还没有成员</p>}
    </div>
  );
});

export default MemberTable;

// MemberCards 是「我的」：同一行九个数字摆成卡片，同样可点。
export const MemberCards = memo(function MemberCards({
  row,
  onPick,
  picked,
}: {
  row: UsageMember;
  onPick: (target: DrillTarget) => void;
  picked: DrillTarget | null;
}) {
  return (
    <div className="grid grid-cols-2 gap-2 sm:grid-cols-3 lg:grid-cols-5">
      {COLUMNS.map((c) => {
        const target = drillOf(row, c.key);
        return (
          <button
            key={c.key}
            type="button"
            onClick={() => onPick(target)}
            title={c.hint}
            className={`${cardCls} ${
              sameTarget(picked, target)
                ? "border-sky-700 bg-sky-950/30"
                : "border-zinc-800 bg-zinc-900/50 hover:border-zinc-600"
            }`}
          >
            <p className="truncate text-xs text-zinc-500">{c.label}</p>
            <p className="mt-1 truncate text-lg font-semibold tabular-nums text-zinc-100">
              {cell(row, c.key)}
            </p>
          </button>
        );
      })}
    </div>
  );
});
