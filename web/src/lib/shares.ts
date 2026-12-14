// 资源库「我的」清单的纯逻辑：每一行的动作判定、同名提示、操作错误码的翻译。
// 页面（pages/Shares.tsx）只负责渲染；判定放在这里，test/shares.test.ts 直接
// 驱动（本文件不碰 DOM，也不从 api.ts 引运行时的东西）。

import type { CatalogEntry, ShareRow } from "../types";

// 25 家（与 internal/agentcfg/agents.go 的 ID/Name 同名）。未列出的 id 原样显示。
export const AGENT_LABEL: Record<string, string> = {
  agy: "Antigravity",
  claude: "Claude Code",
  "claude-internal": "Claude Code (internal)",
  codebuddy: "CodeBuddy",
  codex: "Codex",
  "codex-internal": "Codex (internal)",
  copilot: "GitHub Copilot CLI",
  cursor: "Cursor",
  dsh: "DeepSeek Harness",
  hermes: "Hermes",
  joycode: "JoyCode",
  kiro: "Kiro",
  muse: "Muse",
  omp: "Oh-My-Pi",
  openclaw: "OpenClaw",
  opencode: "OpenCode",
  pi: "Pi",
  qoder: "Qoder",
  "qoder-cn": "Qoder (CN)",
  tclaude: "tclaude",
  tcodex: "tcodex",
  trae: "Trae",
  "trae-cn": "Trae (CN)",
  workbuddy: "WorkBuddy",
  zcode: "ZCode",
};
export const TRANSPORT_LABEL: Record<string, string> = {
  stdio: "本地进程",
  http: "HTTP",
  sse: "SSE",
};

// 一行清单能做什么：开启分享 / 给已有的分享发新版本 / 已是最新 / 不能分享。
export type CatalogAction =
  | { type: "share" }
  | { type: "publish"; shareId: string }
  | { type: "current" }
  | { type: "blocked"; reason: "invalidName" | "problem" };

// catalogAction 判断设备上这一份内容该怎么发。进不了清单的（带着原因，没有
// 可分享的内容）和名字用不了的（会用作目录名）都没法发。已发布按「类型 +
// 名字」认——分享的身份就是这个组合；本机内容的指纹与已发布的当前版本一致
// 就是已是最新，不一致才能发新版本。「同名但内容不同」不是拦截理由：点哪
// 一行就是在选哪一份，发布时服务端还会就同名替换要一次确认。
export function catalogAction(
  entry: CatalogEntry,
  kind: "skill" | "mcp",
  myShares: ShareRow[],
): CatalogAction {
  if (entry.problem) return { type: "blocked", reason: "problem" };
  if (!entry.validName) return { type: "blocked", reason: "invalidName" };
  const published = myShares.find((s) => s.kind === kind && s.name === entry.name);
  if (!published) return { type: "share" };
  if (published.contentSha === entry.contentSha) return { type: "current" };
  return { type: "publish", shareId: published.id };
}

// clashWhere 是「同名但内容不同」时这一份在哪：skill 是设备上的真实路径，MCP
// 是 <agent>/<名字>。提示里说清楚分享的是哪一份，用户不用猜。
export function clashWhere(kind: "skill" | "mcp", entry: CatalogEntry): string {
  const key = entry.devices[0]?.itemKey ?? "";
  if (!key) return "";
  if (kind === "skill") return key;
  const agent = key.split("/")[0] ?? "";
  return [AGENT_LABEL[agent] ?? agent, TRANSPORT_LABEL[entry.transport ?? ""]]
    .filter(Boolean)
    .join(" · ");
}

// describeShareError 把分享操作的错误码翻成可读文案（未知码原样透出，便于
// 排查）。映射对齐 internal/api/share_handlers.go 的 writeDBErr。
export function describeShareError(code: string): string {
  switch (code) {
    case "catalog_mismatch":
      return "设备上的条目已改名或移除，请刷新后重试";
    case "draft_not_ready":
      return "草稿还没打包完成（设备尚未上传内容），稍等片刻再试";
    case "content_unchanged":
      return "内容与当前版本相同，没有可发布的变化";
    case "name_in_use":
      return "你已经分享过同名的条目";
    case "bad_visibility":
      return "可见性取值非法";
    case "not_found":
      return "对象不存在（可能已被删除、发布或移除）";
    case "not_allowed":
      return "没有权限执行这个操作";
    default:
      return `操作失败（${code}）`;
  }
}
