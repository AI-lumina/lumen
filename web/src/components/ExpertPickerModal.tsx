// 参考图风格的「选择专家」多选弹窗：
//   - 顶部：左侧「选择专家」标题 + 右侧「搜索专家」输入框 + 关闭 ✕
//   - 二级：左侧「专家 / 我的专家」切换 + 右侧「综合 / 最热 / 最新」排序
//   - 三级：横向分类筛选（全部 / 产品设计 / 技术工程 / 视觉设计 / 数据智能 / 内容创作 / 营销增长 / 运营管理 / 通用）
//   - 主体：三列卡片网格，点击卡片切换勾选态（粗边框 + 右上角圆形 ✓）
//   - 底部：左侧「已选 N 位」，右侧「取消」「确认」批量装配所选专家。

import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { api } from "../api";
import type { CatalogExpert } from "../types";
import ExpertCard from "./ExpertCard";
import { EXPERT_CATEGORIES, expertCategoryLabel } from "../lib/experts";

type PickerScope = "public" | "mine";
type SortMode = "composite" | "hot" | "latest";

function expertKey(ex: CatalogExpert): string {
  return ex.id ? `hub:${ex.id}` : `slug:${ex.slug.toLowerCase()}`;
}

export default function ExpertPickerModal({
  existingAliases,
  busy,
  onClose,
  onConfirm,
}: {
  existingAliases: Set<string>;
  busy: boolean;
  onClose: () => void;
  onConfirm: (selected: CatalogExpert[]) => Promise<void>;
}) {
  const [scope, setScope] = useState<PickerScope>("public");
  const [sort, setSort] = useState<SortMode>("composite");
  const [category, setCategory] = useState("all");
  const [search, setSearch] = useState("");
  const [picked, setPicked] = useState<Map<string, CatalogExpert>>(() => new Map());
  const [submitting, setSubmitting] = useState(false);

  const q = useQuery({
    queryKey: ["expert-picker", scope, sort, category, search.trim()],
    queryFn: ({ signal }) => {
      const sp = new URLSearchParams();
      sp.set("scope", scope);
      sp.set("sort", sort);
      if (category !== "all") sp.set("category", category);
      if (search.trim()) sp.set("q", search.trim());
      return api<{ experts: CatalogExpert[] }>(`/api/experts?${sp.toString()}`, { signal });
    },
  });

  // 过滤掉项目自身回流条目，避免选自己。
  const rows = useMemo(
    () => (q.data?.experts ?? []).filter((e) => !e.projectId),
    [q.data],
  );

  function toggle(ex: CatalogExpert) {
    if (existingAliases.has(ex.slug.toLowerCase())) return;
    const key = expertKey(ex);
    setPicked((prev) => {
      const next = new Map(prev);
      if (next.has(key)) {
        next.delete(key);
      } else {
        next.set(key, ex);
      }
      return next;
    });
  }

  async function handleConfirm() {
    if (picked.size === 0 || submitting || busy) return;
    setSubmitting(true);
    try {
      await onConfirm(Array.from(picked.values()));
    } finally {
      setSubmitting(false);
    }
  }

  const totalSelected = existingAliases.size + picked.size;

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-4"
      onClick={(e) => {
        if (e.target === e.currentTarget && !submitting && !busy) onClose();
      }}
    >
      <div className="flex h-[86vh] w-full max-w-5xl flex-col overflow-hidden rounded-2xl border border-zinc-800 bg-zinc-950 shadow-2xl">
        {/* 顶部栏：标题 + 搜索 + 关闭 */}
        <div className="flex items-center gap-3 border-b border-zinc-800/80 px-6 py-4">
          <h3 className="text-base font-semibold text-zinc-100">选择专家</h3>
          <div className="relative ml-auto">
            <span className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-xs text-zinc-500">
              🔍
            </span>
            <input
              type="search"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder="搜索专家"
              className="w-56 rounded-lg border border-zinc-800 bg-zinc-900 py-1.5 pl-8 pr-3 text-xs text-zinc-200 outline-none placeholder:text-zinc-500 focus:border-zinc-500"
            />
          </div>
          <button
            type="button"
            onClick={onClose}
            disabled={submitting || busy}
            className="rounded-md p-1 text-zinc-500 hover:bg-zinc-900 hover:text-zinc-200"
            aria-label="关闭"
          >
            ✕
          </button>
        </div>

        {/* 二级条：专家 / 我的专家 + 综合 / 最热 / 最新 */}
        <div className="flex flex-wrap items-center gap-2 px-6 pt-3.5">
          <div className="flex items-center gap-1">
            <button
              type="button"
              onClick={() => setScope("public")}
              className={`rounded-lg px-3 py-1.5 text-xs transition-colors ${
                scope === "public"
                  ? "bg-zinc-800 font-semibold text-zinc-100"
                  : "text-zinc-400 hover:bg-zinc-900 hover:text-zinc-200"
              }`}
            >
              专家
            </button>
            <button
              type="button"
              onClick={() => setScope("mine")}
              className={`rounded-lg px-3 py-1.5 text-xs transition-colors ${
                scope === "mine"
                  ? "bg-zinc-800 font-semibold text-zinc-100"
                  : "text-zinc-400 hover:bg-zinc-900 hover:text-zinc-200"
              }`}
            >
              我的专家
            </button>
          </div>

          <div className="ml-auto flex items-center rounded-lg border border-zinc-800 bg-zinc-900/70 p-0.5 text-xs">
            {(
              [
                ["composite", "综合"],
                ["hot", "最热"],
                ["latest", "最新"],
              ] as const
            ).map(([key, label]) => (
              <button
                key={key}
                type="button"
                onClick={() => setSort(key)}
                className={`rounded-md px-2.5 py-1 transition-colors ${
                  sort === key
                    ? "bg-zinc-800 font-medium text-zinc-100"
                    : "text-zinc-500 hover:text-zinc-200"
                }`}
              >
                {label}
              </button>
            ))}
          </div>
        </div>

        {/* 分类横条 */}
        <div className="flex items-center gap-1.5 overflow-x-auto px-6 py-3">
          <button
            type="button"
            onClick={() => setCategory("all")}
            className={`shrink-0 rounded-lg px-3 py-1.5 text-xs transition-colors ${
              category === "all"
                ? "bg-zinc-800 font-medium text-zinc-100"
                : "text-zinc-400 hover:bg-zinc-900 hover:text-zinc-200"
            }`}
          >
            全部
          </button>
          {EXPERT_CATEGORIES.map((cat) => (
            <button
              key={cat}
              type="button"
              onClick={() => setCategory(cat)}
              className={`shrink-0 rounded-lg px-3 py-1.5 text-xs transition-colors ${
                category === cat
                  ? "bg-zinc-800 font-medium text-zinc-100"
                  : "text-zinc-400 hover:bg-zinc-900 hover:text-zinc-200"
              }`}
            >
              {expertCategoryLabel(cat)}
            </button>
          ))}
        </div>

        {/* 三列卡片列表 */}
        <div className="flex-1 overflow-y-auto px-6 pb-5">
          {q.isLoading && <p className="py-16 text-center text-sm text-zinc-500">加载专家中…</p>}
          {!q.isLoading && rows.length === 0 && (
            <div className="rounded-2xl border border-dashed border-zinc-800 py-16 text-center">
              <p className="text-sm text-zinc-400">没有符合条件的专家</p>
              <p className="mt-1 text-xs text-zinc-500">
                可切换分类、关键词，或在顶部「专家」页创建新的专家。
              </p>
            </div>
          )}
          <div className="grid gap-3.5 sm:grid-cols-2 lg:grid-cols-3">
            {rows.map((ex) => {
              const alreadyAdded = existingAliases.has(ex.slug.toLowerCase());
              const key = expertKey(ex);
              const isSelected = alreadyAdded || picked.has(key);
              return (
                <ExpertCard
                  key={key}
                  expert={ex}
                  selected={isSelected}
                  disabled={alreadyAdded}
                  showStatus={scope === "mine" && !isSelected}
                  onClick={() => toggle(ex)}
                />
              );
            })}
          </div>
        </div>

        {/* 底部栏：已选 N 位 + 取消 / 确认 */}
        <div className="flex items-center gap-3 border-t border-zinc-800 bg-zinc-950 px-6 py-3.5">
          <span className="text-xs text-zinc-400">
            已选 <strong className="font-semibold text-zinc-100">{totalSelected}</strong> 位
            {picked.size > 0 && (
              <span className="ml-1.5 text-zinc-500">（本次新增 {picked.size} 位）</span>
            )}
          </span>
          <div className="ml-auto flex items-center gap-2">
            <button
              type="button"
              onClick={onClose}
              disabled={submitting || busy}
              className="rounded-lg border border-zinc-700 px-4 py-1.5 text-xs text-zinc-300 hover:border-zinc-500 hover:text-zinc-100 disabled:opacity-40"
            >
              取消
            </button>
            <button
              type="button"
              disabled={picked.size === 0 || submitting || busy}
              onClick={() => void handleConfirm()}
              className="rounded-lg bg-zinc-100 px-4 py-1.5 text-xs font-medium text-zinc-900 transition-opacity hover:opacity-90 disabled:cursor-not-allowed disabled:opacity-40"
            >
              {submitting ? "导入中…" : "确认"}
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}
