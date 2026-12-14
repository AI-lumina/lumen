// 统计页共用的几个类名。

// 分段按钮（天数、任务筛选页签）。
export const segBtn = (active: boolean) =>
  `px-2.5 py-1 text-xs transition-colors ${
    active ? "bg-zinc-700 text-zinc-100" : "bg-zinc-900 text-zinc-400 hover:text-zinc-200"
  }`;

// 「我的」数字卡。
export const cardCls = "min-w-0 rounded-lg border px-4 py-3 text-left transition-colors";
