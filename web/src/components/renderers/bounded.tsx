// 工具输出行渲染的 DOM 上限：Read（file.tsx）与 Edit/Write（diff.tsx）的行数不设防时，
// 一条 MB 级输出就是几万个节点。先渲染前 MAX_ROWS 行，超出给「显示全部」按钮，
// 点开后全量渲染（行号、选区、复制行为与原来一致，只是把到达全量的时机交给用户）。

import { useState } from "react";

export const MAX_ROWS = 2000;

// 各视图自己持有 showAll 状态：同一张卡片的数据在会话刷新前不变，
// 状态跟着组件实例走即可。
export function useBoundedRows<T>(rows: T[]): {
  shown: T[];
  total: number;
  clipped: boolean;
  expand: () => void;
} {
  const [showAll, setShowAll] = useState(false);
  const clipped = !showAll && rows.length > MAX_ROWS;
  return {
    shown: clipped ? rows.slice(0, MAX_ROWS) : rows,
    total: rows.length,
    clipped,
    expand: () => setShowAll(true),
  };
}

// 「显示全部」按钮：放在滚动区外（卡片底部），不用滚到底就能看到。
export function ShowAllRowsButton({ total, onExpand }: { total: number; onExpand: () => void }) {
  return (
    <button
      type="button"
      onClick={onExpand}
      className="w-full border-t border-zinc-800 px-2 py-1.5 text-left text-xs text-yellow-600 transition-colors hover:bg-zinc-900 hover:text-yellow-500"
    >
      显示全部（共 {total.toLocaleString()} 行）
    </button>
  );
}
