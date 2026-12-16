// 任务视图（看板 / 表格 / 抽屉）共用的视觉基建：稳定哈希取色与 pill 配色映射。
// 全部是字面量 Tailwind 类（深色 zinc 风格），不含逻辑；组件在 components/Pill.tsx。

import type { TaskPriority, TaskStatus } from "../types";

// 稳定的字符串哈希（djb2）：同名标签 / 用户永远取到同一颜色。
export function hashString(s: string): number {
  let h = 5381;
  for (let i = 0; i < s.length; i++) h = ((h << 5) + h + s.charCodeAt(i)) >>> 0;
  return h;
}

// 标签 pill：8 色调色板，按标签名哈希取（同色系比截图的浅色底更深，延续 zinc 暗色）。
const LABEL_PILLS = [
  "bg-sky-500/15 text-sky-300",
  "bg-emerald-500/15 text-emerald-300",
  "bg-amber-500/15 text-amber-300",
  "bg-red-500/15 text-red-300",
  "bg-violet-500/15 text-violet-300",
  "bg-fuchsia-500/15 text-fuchsia-300",
  "bg-cyan-500/15 text-cyan-300",
  "bg-lime-500/15 text-lime-300",
];

export function labelPillClass(label: string): string {
  return LABEL_PILLS[hashString(label) % LABEL_PILLS.length];
}

// 头像底色：实色 + 白字，按用户名哈希取。
const AVATAR_BGS = [
  "bg-sky-600",
  "bg-emerald-600",
  "bg-amber-600",
  "bg-red-600",
  "bg-violet-600",
  "bg-fuchsia-600",
  "bg-cyan-600",
  "bg-teal-600",
];

export function avatarClass(username: string): string {
  return AVATAR_BGS[hashString(username) % AVATAR_BGS.length];
}

// 状态 pill（目标形态：待开始=灰、进行中=蓝、已暂停=橙、已完成=绿）。
export const STATUS_PILL: Record<TaskStatus, string> = {
  todo: "bg-zinc-500/20 text-zinc-300",
  doing: "bg-sky-500/20 text-sky-300",
  paused: "bg-amber-500/20 text-amber-300",
  done: "bg-emerald-500/20 text-emerald-300",
};

// 状态文字色（看板列头等没有底色的地方用）。
export const STATUS_TEXT: Record<TaskStatus, string> = {
  todo: "text-zinc-300",
  doing: "text-sky-300",
  paused: "text-amber-300",
  done: "text-emerald-300",
};

// 优先级 pill（低=绿、中=蓝、高=橙、紧急=红）。
export const PRIORITY_PILL: Record<TaskPriority, string> = {
  low: "bg-emerald-500/20 text-emerald-300",
  normal: "bg-sky-500/20 text-sky-300",
  high: "bg-amber-500/20 text-amber-300",
  urgent: "bg-red-500/20 text-red-300",
};
