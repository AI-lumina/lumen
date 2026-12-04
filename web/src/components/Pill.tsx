// 计划视图共用的小型视觉组件：彩色 pill 与首字母头像。
// 看板卡（Project.tsx）、表格行（Project.tsx）、任务抽屉（TaskDrawer.tsx）三处共用；
// 配色映射在 lib/ui.ts（哈希取色），文案在 lib/collab.ts。

import type { ReactNode } from "react";
import type { TaskPriority, TaskStatus } from "../types";
import { PRIORITY_LABEL, STATUS_LABEL } from "../lib/collab";
import { PRIORITY_PILL, STATUS_PILL, avatarClass, labelPillClass } from "../lib/ui";

// 彩色小胶囊（圆角、shrink-0，pill 内可带图标）。
export function Pill({
  className = "",
  children,
  title,
}: {
  className?: string;
  children: ReactNode;
  title?: string;
}) {
  return (
    <span
      title={title}
      className={`inline-flex shrink-0 items-center gap-1 rounded-full px-2 py-0.5 text-[11px] leading-4 ${className}`}
    >
      {children}
    </span>
  );
}

// 四态小图标：待开始=虚线圈、进行中=半填充、已暂停=空心环、已完成=对勾。
// 颜色走 currentColor（pill / 列头的文字色就是图标色）。
export function StatusIcon({
  status,
  className = "h-3.5 w-3.5",
}: {
  status: TaskStatus;
  className?: string;
}) {
  if (status === "todo") {
    return (
      <svg viewBox="0 0 16 16" className={className} fill="none" aria-hidden>
        <circle
          cx="8"
          cy="8"
          r="5.5"
          stroke="currentColor"
          strokeWidth="1.5"
          strokeDasharray="2.4 2.2"
          strokeLinecap="round"
        />
      </svg>
    );
  }
  if (status === "doing") {
    return (
      <svg viewBox="0 0 16 16" className={className} aria-hidden>
        <circle cx="8" cy="8" r="6.5" fill="currentColor" />
        <path d="M8 3.2a4.8 4.8 0 0 1 0 9.6Z" fill="rgba(255,255,255,0.85)" />
      </svg>
    );
  }
  if (status === "paused") {
    return (
      <svg viewBox="0 0 16 16" className={className} fill="none" aria-hidden>
        <circle cx="8" cy="8" r="4.5" stroke="currentColor" strokeWidth="3" />
      </svg>
    );
  }
  return (
    <svg viewBox="0 0 16 16" className={className} aria-hidden>
      <circle cx="8" cy="8" r="6.5" fill="currentColor" />
      <path
        d="M4.8 8.3l2.1 2.1 4.3-4.6"
        stroke="rgba(255,255,255,0.9)"
        strokeWidth="1.6"
        fill="none"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </svg>
  );
}

export function StatusPill({ status }: { status: TaskStatus }) {
  return (
    <Pill className={STATUS_PILL[status]}>
      <StatusIcon status={status} className="h-3 w-3" />
      {STATUS_LABEL[status]}
    </Pill>
  );
}

export function PriorityPill({ priority }: { priority: TaskPriority }) {
  return <Pill className={PRIORITY_PILL[priority]}>{PRIORITY_LABEL[priority]}</Pill>;
}

export function LabelPill({ label }: { label: string }) {
  return <Pill className={labelPillClass(label)}>{label}</Pill>;
}

// 用户名首字符 + 哈希取色的圆头像。
export function Avatar({
  username,
  size = "md",
  title,
}: {
  username: string;
  size?: "sm" | "md" | "lg";
  title?: string;
}) {
  const cls =
    size === "sm"
      ? "h-4 w-4 text-[8px]"
      : size === "lg"
        ? "h-6 w-6 text-[11px]"
        : "h-5 w-5 text-[9px]";
  return (
    <span
      title={title ?? username}
      className={`inline-flex shrink-0 select-none items-center justify-center rounded-full font-medium text-white ${cls} ${avatarClass(username)}`}
    >
      {(username[0] ?? "?").toUpperCase()}
    </span>
  );
}
