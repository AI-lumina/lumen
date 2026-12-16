// 专家目录的分类体系、发布审核状态徽章与 Markdown frontmatter 解析。

import type { ExpertPublishStatus } from "../types";

export const EXPERT_CATEGORIES = [
  "product",
  "engineering",
  "design",
  "data",
  "content",
  "marketing",
  "operations",
  "general",
] as const;

export const EXPERT_CATEGORY_LABEL: Record<string, string> = {
  product: "产品设计",
  engineering: "技术工程",
  design: "视觉设计",
  data: "数据智能",
  content: "内容创作",
  marketing: "营销增长",
  operations: "运营管理",
  general: "通用",
};

export const EXPERT_CATEGORY_BADGE: Record<string, string> = {
  product: "border-emerald-800 bg-emerald-950/60 text-emerald-300",
  engineering: "border-sky-800 bg-sky-950/60 text-sky-300",
  design: "border-violet-800 bg-violet-950/60 text-violet-300",
  data: "border-amber-800 bg-amber-950/60 text-amber-300",
  content: "border-emerald-800 bg-emerald-950/50 text-emerald-300",
  marketing: "border-amber-800 bg-amber-950/50 text-amber-300",
  operations: "border-sky-800 bg-sky-950/50 text-sky-300",
  general: "border-zinc-700 bg-zinc-800/60 text-zinc-300",
};

export const EXPERT_STATUS_LABEL: Record<ExpertPublishStatus, string> = {
  draft: "草稿",
  pending: "待审核",
  published: "已发布",
  rejected: "已驳回",
};

export const EXPERT_STATUS_BADGE: Record<ExpertPublishStatus, string> = {
  draft: "border-zinc-700 bg-zinc-800/70 text-zinc-300",
  pending: "border-amber-800 bg-amber-950/60 text-amber-300",
  published: "border-emerald-800 bg-emerald-950/60 text-emerald-300",
  rejected: "border-red-900 bg-red-950/60 text-red-300",
};

export function expertCategoryLabel(cat: string): string {
  const key = cat.trim().toLowerCase();
  return EXPERT_CATEGORY_LABEL[key] ?? (cat.trim() || "通用");
}

export function expertCategoryBadge(cat: string): string {
  const key = cat.trim().toLowerCase();
  return EXPERT_CATEGORY_BADGE[key] ?? EXPERT_CATEGORY_BADGE.general;
}

export function isImageUrl(s?: string): boolean {
  const v = (s ?? "").trim();
  return v.startsWith("http://") || v.startsWith("https://") || v.startsWith("/");
}

export function parseTagsInput(raw: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const part of raw.split(/[,，、;\n]+/)) {
    const t = part.trim();
    if (!t || seen.has(t)) continue;
    seen.add(t);
    out.push(t);
    if (out.length >= 8) break;
  }
  return out;
}

export interface ParsedExpertMarkdown {
  slug: string;
  name: string;
  subtitle: string;
  category: string;
  tags: string[];
  description: string;
  vibe: string;
  emoji: string;
  skills: string[];
  prompt: string;
}

function unquote(s: string): string {
  if (s.length >= 2 && ((s.startsWith('"') && s.endsWith('"')) || (s.startsWith("'") && s.endsWith("'")))) {
    return s.slice(1, -1);
  }
  return s;
}

// 解析带可选 YAML frontmatter 的专家 Markdown 文件，便于直接上传 .md 导入专家。
export function parseExpertMarkdown(raw: string, fallbackFileName = ""): ParsedExpertMarkdown {
  const text = raw.replace(/\r\n/g, "\n").replace(/^\uFEFF/, "");
  const meta: Record<string, string> = {};
  const lists: Record<string, string[]> = {};
  let body = text.trim();

  if (text.startsWith("---\n")) {
    const rest = text.slice(4);
    const lines = rest.split("\n");
    const endIdx = lines.findIndex((line) => line.trim() === "---");
    if (endIdx >= 0) {
      let curListKey = "";
      for (const line of lines.slice(0, endIdx)) {
        const trimmed = line.trim();
        if (!trimmed || trimmed.startsWith("#")) continue;
        if (curListKey && (trimmed.startsWith("- ") || trimmed === "-")) {
          const item = unquote(trimmed.slice(1).trim());
          if (item) {
            lists[curListKey] = [...(lists[curListKey] ?? []), item];
          }
          continue;
        }
        const colon = line.indexOf(":");
        if (colon <= 0) {
          curListKey = "";
          continue;
        }
        const key = line.slice(0, colon).trim().toLowerCase();
        const val = line.slice(colon + 1).trim();
        if (!val) {
          curListKey = key;
          continue;
        }
        curListKey = "";
        if (val.startsWith("[") && val.endsWith("]")) {
          const inner = val.slice(1, -1).trim();
          lists[key] = inner
            ? inner
                .split(",")
                .map((p) => unquote(p.trim()))
                .filter(Boolean)
            : [];
          continue;
        }
        meta[key] = unquote(val);
      }
      body = lines
        .slice(endIdx + 1)
        .join("\n")
        .trim();
    }
  }

  const fileStem = fallbackFileName.replace(/\.[^.]+$/, "").trim();
  const rawName = (meta.name ?? "").trim();
  const displayName = (meta.displayname ?? meta.title ?? "").trim();
  const slug = (rawName || fileStem)
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "");

  return {
    slug,
    name: displayName || rawName || fileStem || "未命名专家",
    subtitle: (meta.subtitle ?? "").trim(),
    category: (meta.category ?? "general").trim().toLowerCase() || "general",
    tags: lists.tags ?? [],
    description: (meta.description ?? "").trim(),
    vibe: (meta.vibe ?? "").trim(),
    emoji: (meta.emoji ?? "").trim(),
    skills: lists.skills ?? [],
    prompt: body,
  };
}

export interface ExpertCommandTarget {
  slug: string;
  name: string;
  projectId?: string;
}

// 生成可直接粘贴到任意 AI 工具对话框（Claude Code / Cursor / Codex / WorkBuddy 等）的使用命令。
// 支持单专家与多专家协同；如果带 projectId，会自动附带项目上下文参数以加载项目定制设定。
export function buildExpertUsageCommand(
  targets: ExpertCommandTarget[],
  opts?: { projectId?: string },
): string {
  const clean = targets
    .map((t) => ({
      slug: t.slug.trim(),
      name: t.name.trim() || t.slug.trim(),
      projectId: t.projectId?.trim() || opts?.projectId?.trim() || "",
    }))
    .filter((t) => t.slug !== "");
  if (clean.length === 0) return "";

  if (clean.length === 1) {
    const one = clean[0];
    const callArgs = one.projectId
      ? `expert="${one.slug}", project="${one.projectId}"`
      : `expert="${one.slug}"`;
    return `请通过 lumen MCP 调用 expert_get(${callArgs}) 加载「${one.name}」专家设定，按该专家的方法论和交付物规范协助我处理接下来的需求：`;
  }

  const slugs = clean.map((t) => t.slug).join(",");
  const sharedProject = opts?.projectId?.trim() || "";
  const callArgs = sharedProject
    ? `expert="${slugs}", project="${sharedProject}"`
    : `expert="${slugs}"`;
  const lines = clean.map((t, i) => `${i + 1}. ${t.name}（${t.slug}）`);
  return [
    `请通过 lumen MCP 调用 expert_get(${callArgs}) 同时加载以下 ${clean.length} 位专家设定，进入多专家协同模式：`,
    ...lines,
    "",
    "请先分别以各位专家的视角拆解要点、风险与约束，再整合成一份统一、可落地的方案。我的需求如下：",
  ].join("\n");
}
