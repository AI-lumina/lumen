// 会话页左侧项目文件夹栏：按 cwd 分组的导航。只负责展示与选择，数据由 List 页传入。
// 名称/父目录用 lib/folder 的纯函数派生；完整路径、会话数、最后活动、tokens 放 title。

import type { FolderGroup } from "../types";
import { folderName, folderParent } from "../lib/folder";
import { formatRelativeTime, formatTokens } from "../lib/format";

const itemCls = (active: boolean) =>
  `w-full rounded-md px-2 py-1.5 text-left transition-colors ${
    active
      ? "bg-zinc-100 text-zinc-900"
      : "text-zinc-300 hover:bg-zinc-800/60 hover:text-zinc-100"
  }`;

export default function FolderSidebar({
  folders,
  total,
  active,
  loading,
  error,
  onSelect,
  onRetry,
}: {
  folders: FolderGroup[];
  total: number;
  active: string | null; // null = 全部会话；"" = 未归类
  loading: boolean;
  error: boolean;
  onSelect: (key: string | null) => void;
  onRetry: () => void;
}) {
  return (
    <aside className="hidden w-60 shrink-0 lg:block">
      <div className="sticky top-4 max-h-[calc(100vh-2rem)] overflow-y-auto rounded-xl border border-zinc-800 bg-zinc-900/30 p-2">
        <div className="mb-1 flex items-center justify-between px-2 py-1">
          <span className="text-[10px] uppercase tracking-wider text-zinc-500">项目文件夹</span>
          <span className="text-[10px] text-zinc-600">{folders.length}</span>
        </div>

        <button
          type="button"
          onClick={() => onSelect(null)}
          className={itemCls(active === null)}
          title="全部会话"
        >
          <span className="flex items-center justify-between gap-2">
            <span className="truncate text-xs">全部会话</span>
            <span className="shrink-0 text-[10px] text-zinc-500">{total}</span>
          </span>
        </button>

        <div className="my-1 border-t border-zinc-800" />

        {loading && (
          <>
            {[0, 1, 2].map((i) => (
              <div key={i} className="mx-2 my-1.5 h-8 animate-pulse rounded bg-zinc-800/50" />
            ))}
          </>
        )}

        {error && (
          <div className="px-2 py-2 text-xs text-zinc-500">
            <p>项目加载失败</p>
            <button type="button" onClick={onRetry} className="mt-1 text-sky-400 hover:underline">
              重试
            </button>
          </div>
        )}

        {!loading && !error && folders.length === 0 && (
          <p className="px-2 py-2 text-xs text-zinc-600">还没有会话</p>
        )}

        {!error && (
          <div className="space-y-0.5">
            {folders.map((f) => {
              const name = folderName(f.path);
              const parent = folderParent(f.path);
              return (
                <button
                  key={f.key || "__uncategorized__"}
                  type="button"
                  onClick={() => onSelect(f.key)}
                  className={itemCls(active === f.key)}
                  title={`${f.path || "未归类"}\n${f.sessions} 会话 · ${formatRelativeTime(f.lastActivity)}\n${formatTokens(f.tokens)} tok`}
                >
                  <span className="flex items-center justify-between gap-2">
                    <span className="truncate text-xs">{name}</span>
                    <span className="shrink-0 text-[10px] text-zinc-500">{f.sessions}</span>
                  </span>
                  {parent && (
                    <span className="block truncate text-[10px] text-zinc-600">{parent}</span>
                  )}
                </button>
              );
            })}
          </div>
        )}
      </div>
    </aside>
  );
}
