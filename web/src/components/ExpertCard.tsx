// 统一专家卡片（参考「选择专家」三列卡片风格，支持展示态与多选勾选态）。

import type { ReactNode } from "react";
import type { CatalogExpert } from "../types";
import {
  EXPERT_STATUS_BADGE,
  EXPERT_STATUS_LABEL,
  expertCategoryLabel,
  isImageUrl,
} from "../lib/experts";

export function ExpertAvatar({
  icon,
  emoji,
  size = "md",
}: {
  icon?: string;
  emoji?: string;
  size?: "sm" | "md";
}) {
  const dim = size === "sm" ? "h-9 w-9 text-base" : "h-11 w-11 text-xl";
  const src = isImageUrl(icon) ? icon : undefined;
  return (
    <div
      className={`flex ${dim} shrink-0 items-center justify-center overflow-hidden rounded-xl border border-zinc-800 bg-zinc-800/70`}
    >
      {src ? (
        <img src={src} alt="" className="h-full w-full object-cover" />
      ) : (
        <span>{emoji || (icon && !isImageUrl(icon) ? icon : "🧭")}</span>
      )}
    </div>
  );
}

export function expertSubtitleText(ex: CatalogExpert): string {
  if (ex.subtitle?.trim()) return ex.subtitle.trim();
  if (ex.projectName?.trim()) return `项目 · ${ex.projectName.trim()}`;
  if (ex.author) return ex.author.displayName || ex.author.username;
  if (ex.source === "builtin") return "Lumen 内置";
  return ex.slug;
}

export default function ExpertCard({
  expert,
  selected = false,
  disabled = false,
  showStatus = false,
  installedLocally = false,
  onToggleSelect,
  onClick,
  footer,
}: {
  expert: CatalogExpert;
  selected?: boolean;
  disabled?: boolean;
  showStatus?: boolean;
  installedLocally?: boolean;
  onToggleSelect?: () => void;
  onClick?: () => void;
  footer?: ReactNode;
}) {
  const displayTags =
    expert.tags && expert.tags.length > 0
      ? expert.tags.slice(0, 4)
      : [expertCategoryLabel(expert.category), ...(expert.skills ?? []).slice(0, 2)];
  const skillCount = expert.bundle?.skills?.length ?? expert.skills?.length ?? 0;
  const isTeam = expert.expertType === "team";

  const cardCls = selected
    ? "border-2 border-zinc-100 bg-zinc-800/50 shadow-sm"
    : "border border-zinc-800 bg-zinc-900/70 hover:border-zinc-600";

  return (
    <article
      onClick={disabled ? undefined : onClick}
      className={`relative flex flex-col rounded-2xl p-4 transition-all ${cardCls} ${
        onClick && !disabled ? "cursor-pointer" : ""
      } ${disabled ? "opacity-55" : ""}`}
    >
      {/* 独立多选圆圈（在专家广场页使用，点击只切换多选不误开详情） */}
      {onToggleSelect && !disabled && (
        <button
          type="button"
          onClick={(e) => {
            e.stopPropagation();
            onToggleSelect();
          }}
          title={selected ? "取消选择该专家" : "勾选加入多专家协同"}
          aria-label={selected ? "取消选择该专家" : "勾选加入多专家协同"}
          className={`absolute right-3 top-3 flex h-5 w-5 items-center justify-center rounded-full border text-[11px] font-bold transition-colors ${
            selected
              ? "border-zinc-100 bg-zinc-100 text-zinc-900"
              : "border-zinc-700 bg-zinc-950/80 text-transparent hover:border-zinc-400"
          }`}
        >
          ✓
        </button>
      )}

      {/* 选中对勾徽章（纯整卡多选模式，如「选择专家」弹窗） */}
      {!onToggleSelect && selected && (
        <span
          aria-label="已选择"
          className="absolute right-3 top-3 flex h-5 w-5 items-center justify-center rounded-full bg-zinc-100 text-[11px] font-bold text-zinc-900"
        >
          ✓
        </span>
      )}

      {/* 状态徽章（我的专家 / 待审核视图） */}
      {!selected && !onToggleSelect && showStatus && expert.status && (
        <span
          className={`absolute right-3 top-3 rounded-full border px-2 py-0.5 text-[10px] font-medium ${EXPERT_STATUS_BADGE[expert.status]}`}
        >
          {EXPERT_STATUS_LABEL[expert.status]}
        </span>
      )}

      {/* 头部：头像 + 名称 + 副标题 */}
      <div className="flex items-center gap-3 pr-8">
        <ExpertAvatar icon={expert.icon} emoji={expert.emoji} />
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-1.5">
            <h3 className="truncate text-sm font-semibold text-zinc-100">{expert.name}</h3>
            {isTeam && (
              <span className="shrink-0 rounded bg-violet-950/70 px-1.5 py-0.5 text-[10px] text-violet-300">
                专家团{expert.teamMembers?.length ? `·${expert.teamMembers.length}人` : ""}
              </span>
            )}
          </div>
          <div className="mt-0.5 flex items-center gap-1.5 text-xs text-zinc-500">
            <span className="truncate">{expertSubtitleText(expert)}</span>
            {skillCount > 0 && (
              <span className="shrink-0 text-[10px] text-zinc-500">· {skillCount} 专属技能</span>
            )}
            {installedLocally && (
              <span className="shrink-0 rounded bg-emerald-950/70 px-1.5 py-0.2 text-[10px] text-emerald-300">
                已装本机
              </span>
            )}
          </div>
        </div>
      </div>

      {/* 简介（两行截断，保持卡片整齐统一） */}
      <p className="mt-3 line-clamp-2 min-h-[2.5rem] text-xs leading-5 text-zinc-400">
        {expert.description || expert.vibe || "暂无简介"}
      </p>

      {/* 底部标签 pills */}
      <div className="mt-3 flex flex-wrap gap-1.5">
        {displayTags.map((tag) => (
          <span
            key={tag}
            className="rounded-md bg-zinc-800/80 px-2 py-0.5 text-[11px] text-zinc-400"
          >
            {tag}
          </span>
        ))}
      </div>

      {/* 驳回提示 */}
      {showStatus && expert.status === "rejected" && expert.reviewNote && (
        <p className="mt-2.5 rounded-md border border-red-900/80 bg-red-950/40 px-2.5 py-1.5 text-[11px] text-red-300">
          驳回原因：{expert.reviewNote}
        </p>
      )}

      {footer && (
        <div
          className="mt-3 flex flex-wrap items-center gap-1.5 border-t border-zinc-800/80 pt-2.5"
          onClick={(e) => e.stopPropagation()}
        >
          {footer}
        </div>
      )}
    </article>
  );
}
