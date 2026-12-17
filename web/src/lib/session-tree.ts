// 会话工作台左侧可折叠项目文件夹树与右键菜单的纯函数辅助模块。
// 隔离坐标防溢出、权限/文案推导、展开状态切换与搜索过滤，便于单测并供列表/侧栏共用。

import type { TranscriptRow } from "../types";
import { folderName } from "./folder";

export interface MenuPosition {
  left: number;
  top: number;
}

const VIEWPORT_PADDING = 8;

/** 计算右键菜单在视口内的安全坐标：优先向右下展开，超界时自动向左上翻转并钳制到安全边距内。 */
export function computeMenuPosition(
  anchorX: number,
  anchorY: number,
  menuWidth: number,
  menuHeight: number,
  viewportWidth: number,
  viewportHeight: number,
): MenuPosition {
  let left = anchorX;
  let top = anchorY;

  if (left + menuWidth > viewportWidth - VIEWPORT_PADDING) {
    left = anchorX - menuWidth;
  }
  if (top + menuHeight > viewportHeight - VIEWPORT_PADDING) {
    top = anchorY - menuHeight;
  }

  const maxLeft = Math.max(VIEWPORT_PADDING, viewportWidth - menuWidth - VIEWPORT_PADDING);
  const maxTop = Math.max(VIEWPORT_PADDING, viewportHeight - menuHeight - VIEWPORT_PADDING);

  return {
    left: Math.min(Math.max(VIEWPORT_PADDING, left), maxLeft),
    top: Math.min(Math.max(VIEWPORT_PADDING, top), maxTop),
  };
}

export interface SessionMenuCapabilities {
  canLinkTask: boolean;
  linkTaskLabel: string;
  linkTaskHint: string;
  canShare: boolean;
  shareLabel: string;
  shareHint: string;
}

/** 根据登录态与会话归属，决定右键菜单里「关联任务」与「分享」的可用性与文案。 */
export function sessionMenuCapabilities(params: {
  loggedIn: boolean;
  meName: string;
  transcriptUsername: string;
}): SessionMenuCapabilities {
  const { loggedIn, meName, transcriptUsername } = params;
  const isMine = loggedIn && meName !== "" && transcriptUsername === meName;

  if (!loggedIn) {
    return {
      canLinkTask: false,
      linkTaskLabel: "关联任务",
      linkTaskHint: "登录后可关联任务",
      canShare: false,
      shareLabel: "分享",
      shareHint: "登录后可分享自己的会话",
    };
  }

  if (isMine) {
    return {
      canLinkTask: true,
      linkTaskLabel: "关联任务",
      linkTaskHint: "把这条会话挂到任务上，或从任务上解除",
      canShare: true,
      shareLabel: "分享",
      shareHint: "分享这个会话（可切到整个文件夹）",
    };
  }

  return {
    canLinkTask: true,
    linkTaskLabel: "查看关联任务",
    linkTaskHint: "非本人上传的会话，仅可查看已关联的任务",
    canShare: false,
    shareLabel: "分享",
    shareHint: "仅上传者本人可分享",
  };
}

/** 切换单个文件夹的展开/折叠状态，返回新的 Set（不修改原集合）。 */
export function toggleExpandedSet(current: ReadonlySet<string>, key: string): Set<string> {
  const next = new Set(current);
  if (next.has(key)) next.delete(key);
  else next.add(key);
  return next;
}

/** 统一的会话关键词匹配（模型 / 用户名 / 设备名 / 目录名 / 完整 cwd）。 */
export function matchesTranscriptSearch(
  t: Pick<TranscriptRow, "model" | "username" | "deviceName" | "cwd">,
  keyword: string,
  folderNames?: ReadonlyMap<string, string>,
): boolean {
  const kw = keyword.trim().toLowerCase();
  if (!kw) return true;
  const cwd = t.cwd ?? "";
  const name = folderNames?.get(cwd) ?? folderName(cwd);
  return (
    (t.model ?? "").toLowerCase().includes(kw) ||
    t.username.toLowerCase().includes(kw) ||
    (t.deviceName ?? "").toLowerCase().includes(kw) ||
    name.toLowerCase().includes(kw) ||
    cwd.toLowerCase().includes(kw)
  );
}

/** 侧栏会话条目用的紧凑来源元数据（沿用 SourceBadge 的色系，亮暗主题自动翻转）。 */
export function compactSourceMeta(source: string): {
  label: string;
  dotCls: string;
  badgeCls: string;
} {
  switch (source) {
    case "claude-code":
      return {
        label: "Claude",
        dotCls: "bg-sky-400",
        badgeCls: "border-sky-800 bg-sky-950/60 text-sky-300",
      };
    case "codex":
      return {
        label: "Codex",
        dotCls: "bg-emerald-400",
        badgeCls: "border-emerald-800 bg-emerald-950/60 text-emerald-300",
      };
    case "zcode":
      return {
        label: "ZCode",
        dotCls: "bg-violet-400",
        badgeCls: "border-violet-800 bg-violet-950/60 text-violet-300",
      };
    case "antigravity":
      return {
        label: "AGY",
        dotCls: "bg-amber-400",
        badgeCls: "border-amber-800 bg-amber-950/60 text-amber-300",
      };
    default:
      return {
        label: source || "未知",
        dotCls: "bg-zinc-500",
        badgeCls: "border-zinc-700 bg-zinc-800 text-zinc-400",
      };
  }
}

const EXPANDED_STORAGE_KEY = "lumen:expanded-folders";

export function loadExpandedFolders(): Set<string> | null {
  try {
    if (typeof window === "undefined" || !window.sessionStorage) return null;
    const raw = window.sessionStorage.getItem(EXPANDED_STORAGE_KEY);
    if (raw === null) return null;
    const parsed: unknown = JSON.parse(raw);
    if (!Array.isArray(parsed)) return null;
    return new Set(parsed.filter((item): item is string => typeof item === "string"));
  } catch {
    return null;
  }
}

export function saveExpandedFolders(expanded: ReadonlySet<string>): void {
  try {
    if (typeof window === "undefined" || !window.sessionStorage) return;
    window.sessionStorage.setItem(EXPANDED_STORAGE_KEY, JSON.stringify([...expanded]));
  } catch {
    // 忽略隐私模式或配额异常
  }
}
