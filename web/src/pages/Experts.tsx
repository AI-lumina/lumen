// /experts 专家广场与专家管理中心：
//   - 「专家」：团队可用专家（内置 + 管理员审核通过的团队发布专家）
//   - 「我的专家」：我创建的专家（草稿 / 待审核 / 已发布 / 已驳回），支持新建、导入 .md、编辑、提交发布与撤回
//   - 「待审核」（站点管理员可见）：查看成员提交发布的专家并审核通过 / 驳回
//   - 顶部提供「搜索专家」、二级提供「综合 / 最热 / 最新」排序与横向分类筛选，三列简洁卡片风格。

import { Suspense, lazy, useState, type ChangeEvent, type FormEvent } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  api,
  apiPost,
  ApiError,
  fetchMeOptional,
  isLoginRequiredError,
  isServerNotConfiguredError,
} from "../api";
import type {
  CatalogExpert,
  HubExpertInput,
  LocalInstalledExpert,
  ValidationError,
} from "../types";
import { inShell } from "../shell";
import TopNav from "../components/TopNav";
import LoginPrompt from "../components/LoginPrompt";
import ExpertCard, { ExpertAvatar, expertSubtitleText } from "../components/ExpertCard";
import ExpertBundleImportModal from "../components/ExpertBundleImportModal";
import {
  EXPERT_CATEGORIES,
  EXPERT_STATUS_BADGE,
  EXPERT_STATUS_LABEL,
  buildExpertUsageCommand,
  expertCategoryLabel,
  parseExpertMarkdown,
  parseTagsInput,
} from "../lib/experts";

const Markdown = lazy(() =>
  import("../components/renderers/markdown").then((m) => ({ default: m.Markdown })),
);

type ScopeTab = "public" | "mine" | "local" | "pending";
type SortMode = "composite" | "hot" | "latest";

const inputCls =
  "w-full rounded-lg border border-zinc-800 bg-zinc-900 px-3 py-1.5 text-sm text-zinc-200 outline-none focus:border-zinc-500";
const btnCls =
  "rounded-lg border border-zinc-700 px-2.5 py-1 text-xs text-zinc-300 transition-colors hover:border-zinc-500 hover:text-zinc-100 disabled:cursor-not-allowed disabled:opacity-40";
const primaryBtn =
  "rounded-lg bg-zinc-100 px-3.5 py-1.5 text-xs font-medium text-zinc-900 transition-opacity hover:opacity-90 disabled:cursor-not-allowed disabled:opacity-40";

function describeErr(err: unknown): string {
  if (!(err instanceof ApiError)) return err instanceof Error ? err.message : "操作失败";
  switch (err.code) {
    case "conflict":
      return "专家标识（slug）与已有已发布或内置专家冲突，请更换标识";
    case "forbidden":
      return "没有权限执行这个操作";
    case "not_found":
      return "专家不存在或无权查看";
    case "validation_failed":
      if (Array.isArray(err.detail)) {
        const items = (err.detail as ValidationError[]).map((v) => `${v.field}: ${v.reason}`);
        if (items.length > 0) return items.join("；");
      }
      return "输入有误，请检查表单";
    default:
      return err.describe();
  }
}

async function copyText(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    return false;
  }
}

export default function ExpertsPage() {
  const qc = useQueryClient();
  const meQ = useQuery({ queryKey: ["me"], queryFn: fetchMeOptional, retry: false });
  const loggedIn = Boolean(meQ.data?.user);
  const isSiteAdmin = meQ.data?.user.role === "admin";

  const [scope, setScope] = useState<ScopeTab>("public");
  const [sort, setSort] = useState<SortMode>("composite");
  const [category, setCategory] = useState<string>("all");
  const [search, setSearch] = useState("");
  const [mcpGuideOpen, setMcpGuideOpen] = useState(false);

  const [active, setActive] = useState<CatalogExpert | null>(null);
  const [editing, setEditing] = useState<CatalogExpert | "new" | null>(null);
  const [importingBundle, setImportingBundle] = useState(false);
  const [notice, setNotice] = useState<string | null>(null);
  const [actionErr, setActionErr] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  // 桌面客户端：拉取本机独立隔离目录已安装的专家列表
  const localQ = useQuery({
    queryKey: ["local-experts"],
    queryFn: ({ signal }) => api<{ experts: LocalInstalledExpert[] }>("/api/local/experts", { signal }),
    enabled: inShell,
  });
  const localList = localQ.data?.experts ?? [];
  const localBySlug = new Map(localList.map((item) => [item.slug.toLowerCase(), item]));
  // 跨分类多选协同状态 + 复制反馈
  const [selectedMap, setSelectedMap] = useState<Map<string, CatalogExpert>>(() => new Map());
  const [copiedCardKey, setCopiedCardKey] = useState<string | null>(null);
  const [copiedBatch, setCopiedBatch] = useState(false);

  function expertSelectionKey(ex: CatalogExpert): string {
    return ex.id ? `hub:${ex.id}` : `slug:${ex.slug.toLowerCase()}`;
  }

  function toggleSelect(ex: CatalogExpert) {
    const key = expertSelectionKey(ex);
    setSelectedMap((prev) => {
      const next = new Map(prev);
      if (next.has(key)) {
        next.delete(key);
      } else {
        if (next.size >= 8) {
          setActionErr("单次最多同时选择 8 位专家协同");
          return prev;
        }
        next.set(key, ex);
      }
      setActionErr(null);
      return next;
    });
  }

  async function copySingleCommand(ex: CatalogExpert) {
    const cmd = buildExpertUsageCommand([{ slug: ex.slug, name: ex.name, projectId: ex.projectId }]);
    if (await copyText(cmd)) {
      const key = expertSelectionKey(ex);
      setCopiedCardKey(key);
      window.setTimeout(() => setCopiedCardKey((cur) => (cur === key ? null : cur)), 2000);
    }
  }

  async function copyMultiCommand() {
    const targets = Array.from(selectedMap.values()).map((ex) => ({
      slug: ex.slug,
      name: ex.name,
      projectId: ex.projectId,
    }));
    const cmd = buildExpertUsageCommand(targets);
    if (cmd && (await copyText(cmd))) {
      setCopiedBatch(true);
      window.setTimeout(() => setCopiedBatch(false), 2200);
    }
  }

  const listQuery = useQuery({
    queryKey: ["hub-experts", scope, sort, category, search.trim()],
    queryFn: ({ signal }) => {
      const sp = new URLSearchParams();
      sp.set("scope", scope === "local" ? "public" : scope);
      sp.set("sort", sort);
      if (category !== "all") sp.set("category", category);
      if (search.trim()) sp.set("q", search.trim());
      return api<{ experts: CatalogExpert[]; pendingCount?: number }>(
        `/api/experts?${sp.toString()}`,
        { signal },
      );
    },
    enabled: scope !== "local",
    retry: (count, err) =>
      !isLoginRequiredError(err) && !isServerNotConfiguredError(err) && count < 2,
  });
  const hubLoginRequired =
    scope !== "local" &&
    (isLoginRequiredError(listQuery.error) || isServerNotConfiguredError(listQuery.error));

  const experts: CatalogExpert[] =
    scope === "local"
      ? localList
          .map((item) => item.expert)
          .filter((ex) => {
            if (category !== "all" && (ex.category || "general").toLowerCase() !== category) {
              return false;
            }
            const kw = search.trim().toLowerCase();
            if (!kw) return true;
            return (
              ex.name.toLowerCase().includes(kw) ||
              ex.slug.toLowerCase().includes(kw) ||
              ex.description.toLowerCase().includes(kw) ||
              ex.tags.some((t) => t.toLowerCase().includes(kw))
            );
          })
      : (listQuery.data?.experts ?? []);
  const pendingCount = listQuery.data?.pendingCount ?? 0;

  function invalidateAll() {
    void qc.invalidateQueries({ queryKey: ["hub-experts"] });
    void qc.invalidateQueries({ queryKey: ["catalog-experts"] });
    void qc.invalidateQueries({ queryKey: ["catalog-expert-detail"] });
    void qc.invalidateQueries({ queryKey: ["local-experts"] });
  }

  async function runAction(fn: () => Promise<unknown>): Promise<boolean> {
    setBusy(true);
    setActionErr(null);
    try {
      await fn();
      invalidateAll();
      return true;
    } catch (err) {
      setActionErr(describeErr(err));
      return false;
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="mx-auto max-w-6xl px-4 py-6">
      <TopNav />

      {/* 顶部标题 + 搜索专家 + 创建按钮 */}
      <div className="mb-4 flex flex-wrap items-center gap-3">
        <h1 className="text-xl font-semibold tracking-tight text-zinc-100">专家</h1>
        <div className="ml-auto flex flex-wrap items-center gap-2">
          <div className="relative">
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
            onClick={() => setMcpGuideOpen((v) => !v)}
            className={btnCls}
          >
            {mcpGuideOpen ? "收起 MCP 指引" : "MCP 调用方式"}
          </button>
          <button
            type="button"
            onClick={() => setImportingBundle(true)}
            className={btnCls}
          >
            导入压缩包 (.tar.gz)
          </button>
          {(!inShell || loggedIn) && (
            <button
              type="button"
              onClick={() => setEditing("new")}
              className={primaryBtn}
            >
              + 创建专家
            </button>
          )}
        </div>
      </div>

      {mcpGuideOpen && (
        <div className="mb-4 rounded-2xl border border-zinc-800 bg-zinc-900/60 p-4 text-xs leading-6 text-zinc-300">
          <p className="font-medium text-zinc-100">通过 Lumen MCP 在 AI 工具中使用团队专家</p>
          <ol className="mt-1.5 list-decimal space-y-1 pl-4 text-zinc-400">
            <li>
              安装一次 MCP：
              <code className="rounded bg-zinc-950 px-1.5 py-0.5 font-mono text-emerald-300">
                lumen mcp install
              </code>
              ，重启你的 AI 工具（Claude Code / Cursor / Codex / WorkBuddy 等）。
            </li>
            <li>
              任意成员创建的专家提交发布并经管理员审核通过后，全员的{" "}
              <code className="rounded bg-zinc-950 px-1 py-0.5 font-mono text-zinc-200">expert_list</code> /{" "}
              <code className="rounded bg-zinc-950 px-1 py-0.5 font-mono text-zinc-200">expert_get</code>{" "}
              立刻可用；内置专家还可直接输入{" "}
              <code className="rounded bg-zinc-950 px-1.5 py-0.5 font-mono text-sky-300">
                /lumen:&lt;slug&gt;
              </code>{" "}
              斜杠命令召唤。
            </li>
          </ol>
        </div>
      )}

      {notice && (
        <div className="mb-3 flex items-center justify-between gap-2 rounded-xl border border-emerald-900 bg-emerald-950/40 px-3.5 py-2 text-xs text-emerald-300">
          <span>{notice}</span>
          <button type="button" onClick={() => setNotice(null)} className="text-emerald-400 hover:text-emerald-200">
            ✕
          </button>
        </div>
      )}

      {actionErr && (
        <p className="mb-3 rounded-xl border border-red-900 bg-red-950/50 px-3.5 py-2 text-xs text-red-300">
          {actionErr}
        </p>
      )}

      {/* 一级视图切换（专家 / 我的专家 / 本机已装 / 待审核） + 右侧排序（综合 / 最热 / 最新） */}
      <div className="mb-3 flex flex-wrap items-center gap-2">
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
          {inShell && (
            <button
              type="button"
              onClick={() => setScope("local")}
              className={`inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs transition-colors ${
                scope === "local"
                  ? "bg-zinc-800 font-semibold text-zinc-100"
                  : "text-zinc-400 hover:bg-zinc-900 hover:text-zinc-200"
              }`}
            >
              本机已装
              {localList.length > 0 && (
                <span className="rounded-full bg-emerald-500/20 px-1.5 py-0.2 text-[10px] font-semibold text-emerald-300">
                  {localList.length}
                </span>
              )}
            </button>
          )}
          {isSiteAdmin && (
            <button
              type="button"
              onClick={() => setScope("pending")}
              className={`inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs transition-colors ${
                scope === "pending"
                  ? "bg-zinc-800 font-semibold text-zinc-100"
                  : "text-zinc-400 hover:bg-zinc-900 hover:text-zinc-200"
              }`}
            >
              待审核
              {pendingCount > 0 && (
                <span className="rounded-full bg-amber-500/20 px-1.5 py-0.2 text-[10px] font-semibold text-amber-300">
                  {pendingCount}
                </span>
              )}
            </button>
          )}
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

      {/* 分类横条（参考图样式） */}
      <div className="mb-5 flex items-center gap-1.5 overflow-x-auto pb-1">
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

      {scope !== "local" && listQuery.isLoading && (
        <p className="py-16 text-center text-sm text-zinc-500">加载专家中…</p>
      )}
      {hubLoginRequired && (
        <LoginPrompt
          title={scope === "mine" ? "登录后管理我的专家" : "登录后浏览团队专家"}
          description={
            inShell
              ? "团队专家广场与云端管理需要登录账号；你也可以切换到「本机已装」查看已安装的本机专家。"
              : "团队专家广场与云端管理需要登录账号。"
          }
        />
      )}
      {scope !== "local" && !hubLoginRequired && listQuery.error && (
        <p className="rounded-xl border border-red-900 bg-red-950/50 px-4 py-3 text-sm text-red-300">
          专家列表加载失败，请刷新重试。
        </p>
      )}
      {scope === "local" && localQ.isLoading && (
        <p className="py-16 text-center text-sm text-zinc-500">加载本机专家中…</p>
      )}
      {!hubLoginRequired &&
        (scope === "local" ? !localQ.isLoading : !listQuery.isLoading && !listQuery.error) &&
        experts.length === 0 && (
        <div className="rounded-2xl border border-dashed border-zinc-800 py-16 text-center">
          <p className="text-sm text-zinc-400">
            {scope === "local"
              ? "本机还没有安装专家"
              : scope === "mine"
                ? "你还没有创建专家"
                : scope === "pending"
                  ? "目前没有待审核的专家"
                  : "当前条件下没有找到专家"}
          </p>
          <p className="mt-1.5 text-xs text-zinc-500">
            {scope === "local"
              ? "可以导入本地 .tar.gz 专家压缩包，或登录后从团队专家广场一键安装。"
              : scope === "mine"
                ? "点击右上角「+ 创建专家」或导入 .md 文件，提交审核通过后即可分享给全团队使用。"
                : "试试切换分类或清空搜索词。"}
          </p>
        </div>
      )}

      {/* 三列卡片网格 */}
      <div className={`grid gap-3.5 sm:grid-cols-2 lg:grid-cols-3 ${selectedMap.size > 0 ? "pb-20" : ""}`}>
        {experts.map((ex) => {
          const canManageMine = scope === "mine" && !!ex.id;
          const canReview = scope === "pending" && isSiteAdmin && !!ex.id;
          const selKey = expertSelectionKey(ex);
          const isPicked = selectedMap.has(selKey);
          const isCopied = copiedCardKey === selKey;
          const allowSelect = scope !== "pending";
          const isLocalInstalled = inShell && localBySlug.has(ex.slug.toLowerCase());
          return (
            <ExpertCard
              key={ex.id ? `hub:${ex.id}` : `${ex.projectId ?? "builtin"}:${ex.slug}`}
              expert={ex}
              selected={isPicked}
              showStatus={scope === "mine" || scope === "pending"}
              installedLocally={isLocalInstalled}
              onToggleSelect={allowSelect ? () => toggleSelect(ex) : undefined}
              onClick={() => setActive(ex)}
              footer={
                scope === "local" ? (
                  <>
                    <button
                      type="button"
                      className={btnCls}
                      onClick={() => void copySingleCommand(ex)}
                    >
                      {isCopied ? "✓ 已复制命令" : "复制使用命令"}
                    </button>
                    <button
                      type="button"
                      className="ml-auto rounded-lg border border-red-950 px-2 py-1 text-xs text-zinc-500 hover:text-red-300 disabled:opacity-40"
                      disabled={busy}
                      onClick={() => {
                        if (window.confirm(`从本机卸载专家「${ex.name}」及其专属技能？`)) {
                          void runAction(async () => {
                            await apiPost("/api/local/experts/uninstall", { slug: ex.slug });
                            setNotice(`已从本机卸载「${ex.name}」及其专属技能`);
                          });
                        }
                      }}
                    >
                      卸载本机
                    </button>
                  </>
                ) : canManageMine ? (
                  <>
                    <button
                      type="button"
                      className={btnCls}
                      onClick={() => void copySingleCommand(ex)}
                    >
                      {isCopied ? "✓ 已复制" : "复制命令"}
                    </button>
                    <button
                      type="button"
                      className={btnCls}
                      disabled={busy}
                      onClick={async () => {
                        const full = await api<CatalogExpert>(
                          `/api/experts/${encodeURIComponent(ex.id!)}?track=0`,
                        );
                        setEditing(full);
                      }}
                    >
                      编辑
                    </button>
                    {(ex.status === "draft" || ex.status === "rejected") && (
                      <button
                        type="button"
                        className="rounded-lg bg-emerald-600 px-2.5 py-1 text-xs font-medium text-white hover:bg-emerald-500 disabled:opacity-40"
                        disabled={busy}
                        onClick={() =>
                          void runAction(() => apiPost(`/api/experts/${ex.id}/submit`))
                        }
                      >
                        {isSiteAdmin ? "直接发布" : "提交发布"}
                      </button>
                    )}
                    {ex.status === "pending" && (
                      <button
                        type="button"
                        className={btnCls}
                        disabled={busy}
                        onClick={() =>
                          void runAction(() => apiPost(`/api/experts/${ex.id}/withdraw`))
                        }
                      >
                        撤回草稿
                      </button>
                    )}
                    <button
                      type="button"
                      className="ml-auto rounded-lg border border-red-950 px-2 py-1 text-xs text-zinc-500 hover:text-red-300 disabled:opacity-40"
                      disabled={busy}
                      onClick={() => {
                        if (window.confirm(`删除专家「${ex.name}」？删除后无法恢复。`)) {
                          void runAction(() => api(`/api/experts/${ex.id}`, { method: "DELETE" }));
                        }
                      }}
                    >
                      删除
                    </button>
                  </>
                ) : canReview ? (
                  <>
                    <button
                      type="button"
                      className="rounded-lg bg-emerald-600 px-2.5 py-1 text-xs font-medium text-white hover:bg-emerald-500 disabled:opacity-40"
                      disabled={busy}
                      onClick={() =>
                        void runAction(() =>
                          apiPost(`/api/admin/experts/${ex.id}/approve`, { note: "" }),
                        )
                      }
                    >
                      审核通过
                    </button>
                    <button
                      type="button"
                      className="rounded-lg border border-red-900 px-2.5 py-1 text-xs text-red-300 hover:bg-red-950/50 disabled:opacity-40"
                      disabled={busy}
                      onClick={() => {
                        const note = window.prompt("请输入驳回原因（将展示给提交者）：", "");
                        if (note === null) return;
                        void runAction(() =>
                          apiPost(`/api/admin/experts/${ex.id}/reject`, { note }),
                        );
                      }}
                    >
                      驳回
                    </button>
                    <button
                      type="button"
                      className={`${btnCls} ml-auto`}
                      onClick={() => setActive(ex)}
                    >
                      查看设定
                    </button>
                  </>
                ) : (
                  <>
                    <button
                      type="button"
                      className={btnCls}
                      onClick={() => void copySingleCommand(ex)}
                      title="一键复制给 AI 的 MCP 调用命令"
                    >
                      {isCopied ? "✓ 已复制命令" : "复制使用命令"}
                    </button>
                    {inShell && ex.bundleSha256 && !isLocalInstalled && (
                      <button
                        type="button"
                        className="rounded-lg border border-emerald-800 bg-emerald-950/50 px-2.5 py-1 text-xs text-emerald-300 hover:bg-emerald-950 disabled:opacity-40"
                        disabled={busy}
                        onClick={() =>
                          void runAction(async () => {
                            await apiPost("/api/local/experts/install", { ref: ex.id || ex.slug });
                            setNotice(`已安装「${ex.name}」及专属技能到本机独立目录`);
                          })
                        }
                      >
                        安装本机
                      </button>
                    )}
                    <button
                      type="button"
                      className={`${btnCls} ml-auto`}
                      onClick={() => toggleSelect(ex)}
                    >
                      {isPicked ? "✓ 已加入协同" : "+ 多选协同"}
                    </button>
                  </>
                )
              }
            />
          );
        })}
      </div>

      {/* 吸底多专家协同工具条：跨分类勾选 ≥1 位专家后自动浮出 */}
      {selectedMap.size > 0 && (
        <div className="fixed inset-x-0 bottom-4 z-40 mx-auto max-w-4xl px-4">
          <div className="flex flex-wrap items-center gap-2 rounded-2xl border border-zinc-700 bg-zinc-950/95 px-4 py-3 shadow-2xl backdrop-blur">
            <span className="text-xs font-medium text-zinc-300">
              已选 <strong className="text-zinc-100">{selectedMap.size}</strong> 位专家：
            </span>
            <div className="flex flex-1 flex-wrap items-center gap-1.5">
              {Array.from(selectedMap.values()).map((ex) => (
                <span
                  key={expertSelectionKey(ex)}
                  className="inline-flex items-center gap-1 rounded-full border border-zinc-700 bg-zinc-900 px-2.5 py-0.5 text-xs text-zinc-200"
                >
                  <span>{ex.emoji || "🧭"}</span>
                  <span className="max-w-28 truncate">{ex.name}</span>
                  <button
                    type="button"
                    onClick={() => toggleSelect(ex)}
                    className="ml-0.5 text-zinc-500 hover:text-zinc-200"
                    aria-label={`移除 ${ex.name}`}
                  >
                    ×
                  </button>
                </span>
              ))}
            </div>
            <button
              type="button"
              onClick={() => setSelectedMap(new Map())}
              className={btnCls}
            >
              清空
            </button>
            <button
              type="button"
              onClick={() => void copyMultiCommand()}
              className={primaryBtn}
            >
              {copiedBatch
                ? "✓ 已复制，直接粘贴到 AI 对话框"
                : selectedMap.size === 1
                  ? "一键复制使用命令"
                  : `一键复制协同命令（${selectedMap.size} 位）`}
            </button>
          </div>
        </div>
      )}

      {active && (
        <ExpertDetailModal
          expert={active}
          loggedIn={!inShell || loggedIn}
          isSiteAdmin={isSiteAdmin}
          localInstall={inShell ? localBySlug.get(active.slug.toLowerCase()) : undefined}
          busy={busy}
          onClose={() => setActive(null)}
          onInstallLocal={
            inShell && active.bundleSha256
              ? async () => {
                  const ok = await runAction(() =>
                    apiPost("/api/local/experts/install", { ref: active.id || active.slug }),
                  );
                  if (ok) setNotice(`已安装「${active.name}」及专属技能到本机独立目录`);
                }
              : undefined
          }
          onUninstallLocal={
            inShell && localBySlug.has(active.slug.toLowerCase())
              ? async () => {
                  const ok = await runAction(() =>
                    apiPost("/api/local/experts/uninstall", { slug: active.slug }),
                  );
                  if (ok) setNotice(`已从本机卸载「${active.name}」及其专属技能`);
                }
              : undefined
          }
          onApprove={
            isSiteAdmin && active.id && active.status === "pending"
              ? async () => {
                  const ok = await runAction(() =>
                    apiPost(`/api/admin/experts/${active.id}/approve`, { note: "" }),
                  );
                  if (ok) setActive(null);
                }
              : undefined
          }
          onReject={
            isSiteAdmin && active.id && active.status === "pending"
              ? async (note: string) => {
                  const ok = await runAction(() =>
                    apiPost(`/api/admin/experts/${active.id}/reject`, { note }),
                  );
                  if (ok) setActive(null);
                }
              : undefined
          }
        />
      )}

      {importingBundle && (
        <ExpertBundleImportModal
          isSiteAdmin={isSiteAdmin}
          onClose={() => setImportingBundle(false)}
          onImported={(res) => {
            setImportingBundle(false);
            invalidateAll();
            const parts: string[] = [];
            if (res.installed) {
              const sk = res.installed.expert.skills?.length ?? 0;
              parts.push(
                `已安装「${res.installed.expert.name}」到本机独立目录${sk > 0 ? `（含 ${sk} 个专属技能）` : ""}`,
              );
            }
            if (res.published) {
              parts.push(
                res.published.status === "published"
                  ? `已发布「${res.published.name}」给全团队`
                  : res.published.status === "pending"
                    ? `已提交「${res.published.name}」等待管理员审核`
                    : `已保存「${res.published.name}」为草稿`,
              );
            }
            if (res.publishErr) {
              setActionErr(res.publishErr);
            }
            if (parts.length > 0) {
              setNotice(parts.join("；"));
            }
          }}
        />
      )}

      {editing && (
        <ExpertEditorModal
          expert={editing === "new" ? null : editing}
          isSiteAdmin={isSiteAdmin}
          busy={busy}
          error={actionErr}
          onClose={() => {
            setEditing(null);
            setActionErr(null);
          }}
          onSave={async (payload) => {
            const ok =
              editing === "new"
                ? await runAction(() => apiPost("/api/experts", payload))
                : await runAction(() =>
                    api(`/api/experts/${editing.id}`, {
                      method: "PATCH",
                      body: JSON.stringify(payload),
                    }),
                  );
            if (ok) setEditing(null);
          }}
        />
      )}
    </div>
  );
}

function ExpertDetailModal({
  expert,
  loggedIn,
  isSiteAdmin,
  localInstall,
  busy,
  onClose,
  onInstallLocal,
  onUninstallLocal,
  onApprove,
  onReject,
}: {
  expert: CatalogExpert;
  loggedIn: boolean;
  isSiteAdmin: boolean;
  localInstall?: LocalInstalledExpert;
  busy: boolean;
  onClose: () => void;
  onInstallLocal?: () => Promise<void>;
  onUninstallLocal?: () => Promise<void>;
  onApprove?: () => Promise<void>;
  onReject?: (note: string) => Promise<void>;
}) {
  const [copied, setCopied] = useState<string | null>(null);
  const [rejectNote, setRejectNote] = useState("");
  const [rejecting, setRejecting] = useState(false);
  const [previewPath, setPreviewPath] = useState<string | null>(null);

  const refKey = expert.id || expert.slug;
  const path = `/api/experts/${encodeURIComponent(refKey)}${
    expert.projectId ? `?project=${encodeURIComponent(expert.projectId)}&track=0` : "?track=0"
  }`;
  const detailQ = useQuery({
    queryKey: ["catalog-expert-detail", refKey, expert.projectId ?? ""],
    queryFn: ({ signal }) => api<CatalogExpert>(path, { signal }),
    enabled: loggedIn && (!localInstall || !!expert.id || expert.source === "builtin"),
    retry: false,
  });

  const item = detailQ.data ?? localInstall?.expert ?? expert;
  const promptText = item.prompt ?? "";

  const fileQ = useQuery({
    queryKey: ["expert-bundle-file", item.id || item.slug, previewPath],
    queryFn: ({ signal }) =>
      api<{ path: string; content: string }>(
        `/api/experts/${encodeURIComponent(item.id || item.slug)}/files?path=${encodeURIComponent(previewPath!)}`,
        { signal },
      ),
    enabled: loggedIn && !!previewPath && !!item.bundleSha256,
    retry: false,
  });

  async function doCopy(kind: string, content: string) {
    if (await copyText(content)) {
      setCopied(kind);
      window.setTimeout(() => setCopied((cur) => (cur === kind ? null : cur)), 2000);
    }
  }

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/75 p-4"
      onClick={(e) => {
        if (e.target === e.currentTarget && !busy) onClose();
      }}
    >
      <div className="flex max-h-[90vh] w-full max-w-3xl flex-col overflow-hidden rounded-2xl border border-zinc-800 bg-zinc-950">
        <div className="flex items-start gap-3 border-b border-zinc-800 px-5 py-4">
          <ExpertAvatar icon={item.icon} emoji={item.emoji} />
          <div className="min-w-0 flex-1">
            <div className="flex flex-wrap items-center gap-2">
              <h2 className="text-base font-semibold text-zinc-100">{item.name}</h2>
              <span className="rounded-md bg-zinc-800 px-2 py-0.5 text-[11px] text-zinc-300">
                {expertCategoryLabel(item.category)}
              </span>
              {item.expertType === "team" && (
                <span className="rounded-md bg-violet-950/70 px-2 py-0.5 text-[11px] text-violet-300">
                  专家团 · {item.teamMembers?.length ?? 0} 位成员
                </span>
              )}
              {item.status && item.source !== "builtin" && (
                <span
                  className={`rounded-full border px-2 py-0.5 text-[10px] ${EXPERT_STATUS_BADGE[item.status]}`}
                >
                  {EXPERT_STATUS_LABEL[item.status]}
                </span>
              )}
              {localInstall && (
                <span className="rounded-full border border-emerald-800 bg-emerald-950/60 px-2 py-0.5 text-[10px] text-emerald-300">
                  已装本机
                </span>
              )}
            </div>
            <p className="mt-1 text-xs text-zinc-500">
              {expertSubtitleText(item)} · <code className="font-mono">{item.slug}</code>
              {item.usageCount > 0 ? ` · 使用 ${item.usageCount} 次` : ""}
              {item.bundleSize ? ` · 压缩包 ${(item.bundleSize / 1024).toFixed(0)} KB` : ""}
            </p>
            {item.tags && item.tags.length > 0 && (
              <div className="mt-2 flex flex-wrap gap-1.5">
                {item.tags.map((t) => (
                  <span
                    key={t}
                    className="rounded-md bg-zinc-900 px-2 py-0.5 text-[11px] text-zinc-400"
                  >
                    {t}
                  </span>
                ))}
              </div>
            )}
          </div>
          <button
            type="button"
            onClick={onClose}
            className="text-zinc-500 hover:text-zinc-200"
            aria-label="关闭"
          >
            ✕
          </button>
        </div>

        {/* MCP 调用与本机安装条 */}
        <div className="flex flex-wrap items-center gap-2 border-b border-zinc-800/80 bg-zinc-900/40 px-5 py-2.5 text-xs">
          <span className="text-zinc-500">MCP：</span>
          <code className="rounded bg-zinc-950 px-2 py-0.5 font-mono text-[11px] text-emerald-300">
            expert_get(&quot;{item.slug}&quot;)
          </code>
          {item.source === "builtin" && (
            <code className="rounded bg-zinc-950 px-2 py-0.5 font-mono text-[11px] text-sky-300">
              /lumen:{item.slug}
            </code>
          )}
          <div className="ml-auto flex flex-wrap items-center gap-2">
            {onInstallLocal && !localInstall && (
              <button
                type="button"
                disabled={busy}
                onClick={() => void onInstallLocal()}
                className="rounded-lg bg-emerald-600 px-2.5 py-1 text-xs font-medium text-white hover:bg-emerald-500 disabled:opacity-40"
              >
                安装到本机（含专属技能）
              </button>
            )}
            {onUninstallLocal && localInstall && (
              <button
                type="button"
                disabled={busy}
                onClick={() => void onUninstallLocal()}
                className="rounded-lg border border-red-900 px-2.5 py-1 text-xs text-red-300 hover:bg-red-950/50 disabled:opacity-40"
              >
                卸载本机
              </button>
            )}
            <button
              type="button"
              className={btnCls}
              onClick={() =>
                void doCopy(
                  "mcp",
                  buildExpertUsageCommand([
                    { slug: item.slug, name: item.name, projectId: item.projectId },
                  ]),
                )
              }
            >
              {copied === "mcp" ? "✓ 已复制命令" : "复制使用命令"}
            </button>
            <button
              type="button"
              disabled={!promptText}
              className={primaryBtn}
              onClick={() => void doCopy("prompt", promptText)}
            >
              {copied === "prompt" ? "已复制全文" : "复制完整提示词"}
            </button>
          </div>
        </div>

        {/* 管理员审核操作栏（含包内脚本/MCP安全审计提示） */}
        {isSiteAdmin && onApprove && onReject && (
          <div className="border-b border-amber-900/60 bg-amber-950/20 px-5 py-3 text-xs">
            <div className="flex flex-wrap items-center gap-2">
              <div className="space-y-1">
                <p className="font-medium text-amber-300">
                  该专家正在等待管理员审核，通过后全团队成员可见并可通过 MCP 使用。
                </p>
                {item.bundle && (
                  <p className="text-[11px] text-amber-200/80">
                    专家包审计：共 {item.bundle.fileCount} 个文件 · {item.bundle.skills.length} 个专属技能
                    {item.bundle.hasScripts ? " · ⚠ 包含可执行脚本（scripts/bin）" : ""}
                    {item.bundle.hasMcpConfig ? " · ⚠ 包含外部 .mcp.json" : ""}
                  </p>
                )}
              </div>
              <div className="ml-auto flex items-center gap-2">
                <button
                  type="button"
                  disabled={busy}
                  onClick={() => setRejecting((v) => !v)}
                  className="rounded-lg border border-red-900 px-3 py-1 text-xs text-red-300 hover:bg-red-950/50 disabled:opacity-40"
                >
                  驳回
                </button>
                <button
                  type="button"
                  disabled={busy}
                  onClick={() => void onApprove()}
                  className="rounded-lg bg-emerald-600 px-3 py-1 text-xs font-medium text-white hover:bg-emerald-500 disabled:opacity-40"
                >
                  审核通过并发布
                </button>
              </div>
            </div>
            {rejecting && (
              <div className="mt-2.5 flex items-center gap-2">
                <input
                  value={rejectNote}
                  onChange={(e) => setRejectNote(e.target.value)}
                  placeholder="填写驳回原因（可选）"
                  className={`${inputCls} flex-1 py-1 text-xs`}
                />
                <button
                  type="button"
                  disabled={busy}
                  onClick={() => void onReject(rejectNote)}
                  className="rounded-lg bg-red-600 px-3 py-1 text-xs font-medium text-white hover:bg-red-500"
                >
                  确认驳回
                </button>
              </div>
            )}
          </div>
        )}

        <div className="flex-1 space-y-4 overflow-y-auto px-5 py-4">
          {localInstall && (
            <p className="rounded-lg border border-emerald-900/60 bg-emerald-950/30 px-3 py-2 text-xs text-emerald-300">
              本机隔离目录：<code className="font-mono">{localInstall.dir}</code>（专属技能仅在召唤本专家时生效，不混入本机全局 skills）
            </p>
          )}

          {item.description && (
            <p className="rounded-lg bg-zinc-900/60 px-3 py-2 text-xs leading-5 text-zinc-300">
              {item.description}
            </p>
          )}

          {/* 快捷开场白：点击即复制「召唤命令 + 该开场白」 */}
          {item.quickPrompts && item.quickPrompts.length > 0 && (
            <div>
              <h4 className="mb-1.5 text-xs font-medium text-zinc-400">
                快捷开场白（点击一键复制召唤命令）
              </h4>
              <div className="space-y-1.5">
                {item.quickPrompts.map((qp, idx) => {
                  const key = `qp-${idx}`;
                  return (
                    <button
                      key={idx}
                      type="button"
                      onClick={() =>
                        void doCopy(
                          key,
                          `${buildExpertUsageCommand([{ slug: item.slug, name: item.name, projectId: item.projectId }])}\n${qp}`,
                        )
                      }
                      className="flex w-full items-center gap-2 rounded-lg border border-zinc-800 bg-zinc-900/50 px-3 py-2 text-left text-xs text-zinc-300 transition-colors hover:border-zinc-600 hover:text-zinc-100"
                    >
                      <span className="flex-1">{qp}</span>
                      <span className="shrink-0 text-[11px] text-zinc-500">
                        {copied === key ? "✓ 已复制" : "复制"}
                      </span>
                    </button>
                  );
                })}
              </div>
            </div>
          )}

          {/* 专家团成员列表 */}
          {item.teamMembers && item.teamMembers.length > 0 && (
            <div>
              <h4 className="mb-1.5 text-xs font-medium text-zinc-400">
                专家团成员（{item.teamMembers.length} 位）
              </h4>
              <div className="grid gap-2 sm:grid-cols-2">
                {item.teamMembers.map((m) => (
                  <div
                    key={m.id}
                    className="flex items-center justify-between gap-2 rounded-lg border border-zinc-800 bg-zinc-900/50 px-3 py-2 text-xs"
                  >
                    <div className="min-w-0">
                      <span className="font-medium text-zinc-200">{m.name}</span>
                      {m.role === "lead" && (
                        <span className="ml-1.5 rounded bg-emerald-950 px-1.5 py-0.2 text-[10px] text-emerald-300">
                          Lead
                        </span>
                      )}
                      {m.profession && m.profession !== m.name && (
                        <p className="truncate text-[11px] text-zinc-500">{m.profession}</p>
                      )}
                    </div>
                    {m.agentPath && item.bundleSha256 && (
                      <button
                        type="button"
                        onClick={() => setPreviewPath(m.agentPath!)}
                        className={btnCls}
                      >
                        查看设定
                      </button>
                    )}
                  </div>
                ))}
              </div>
            </div>
          )}

          {/* 专家专属技能与资料（仅该专家使用） */}
          {item.bundle && (item.bundle.skills.length > 0 || item.bundle.rules.length > 0 || item.bundle.references.length > 0) && (
            <div className="rounded-xl border border-zinc-800 bg-zinc-900/40 p-3">
              <div className="flex flex-wrap items-center gap-2">
                <h4 className="text-xs font-semibold text-zinc-200">
                  专家专属技能与资料（仅本专家作用域使用）
                </h4>
                {item.bundle.hasScripts && (
                  <span className="rounded bg-amber-950/70 px-1.5 py-0.5 text-[10px] text-amber-300">
                    含脚本
                  </span>
                )}
              </div>
              {item.bundle.skills.length > 0 && (
                <div className="mt-2 space-y-1.5">
                  {item.bundle.skills.map((sk) => (
                    <div
                      key={sk.name}
                      className="flex items-center justify-between gap-2 rounded-lg border border-zinc-800/80 bg-zinc-950/60 px-2.5 py-1.5 text-xs"
                    >
                      <div className="min-w-0">
                        <span className="font-mono font-medium text-zinc-200">{sk.name}</span>
                        {sk.hasScripts && (
                          <span className="ml-1.5 rounded bg-zinc-800 px-1 text-[10px] text-zinc-400">
                            含脚本
                          </span>
                        )}
                        {sk.description && (
                          <p className="truncate text-[11px] text-zinc-500">{sk.description}</p>
                        )}
                      </div>
                      {sk.skillMdPath && item.bundleSha256 && (
                        <button
                          type="button"
                          onClick={() => setPreviewPath(sk.skillMdPath!)}
                          className={btnCls}
                        >
                          查看 SKILL.md
                        </button>
                      )}
                    </div>
                  ))}
                </div>
              )}
              {(item.bundle.rules.length > 0 || item.bundle.references.length > 0) && (
                <div className="mt-2 flex flex-wrap gap-1.5">
                  {[...item.bundle.rules, ...item.bundle.references].slice(0, 12).map((fp) => (
                    <button
                      key={fp}
                      type="button"
                      onClick={() => setPreviewPath(fp)}
                      className="rounded border border-zinc-800 bg-zinc-950 px-2 py-0.5 font-mono text-[11px] text-zinc-400 hover:border-zinc-600 hover:text-zinc-200"
                    >
                      {fp}
                    </button>
                  ))}
                </div>
              )}
              {previewPath && (
                <div className="mt-3 rounded-lg border border-zinc-700 bg-zinc-950 p-3">
                  <div className="mb-2 flex items-center justify-between text-xs">
                    <code className="font-mono text-emerald-300">{previewPath}</code>
                    <button
                      type="button"
                      onClick={() => setPreviewPath(null)}
                      className="text-zinc-500 hover:text-zinc-200"
                    >
                      收起 ✕
                    </button>
                  </div>
                  {fileQ.isLoading && <p className="text-xs text-zinc-500">读取文件中…</p>}
                  {fileQ.error && <p className="text-xs text-red-400">读取文件失败</p>}
                  {fileQ.data && (
                    <pre className="max-h-64 overflow-auto whitespace-pre-wrap font-mono text-[11px] leading-5 text-zinc-300">
                      {fileQ.data.content}
                    </pre>
                  )}
                </div>
              )}
            </div>
          )}

          {detailQ.isLoading && (
            <p className="py-10 text-center text-sm text-zinc-500">加载完整设定中…</p>
          )}
          {!detailQ.isLoading && promptText && (
            <Suspense
              fallback={
                <pre className="whitespace-pre-wrap text-xs text-zinc-400">{promptText}</pre>
              }
            >
              <div className="prose-sm text-sm text-zinc-300">
                <Markdown text={promptText} />
              </div>
            </Suspense>
          )}
        </div>
      </div>
    </div>
  );
}

function ExpertEditorModal({
  expert,
  isSiteAdmin,
  busy,
  error,
  onClose,
  onSave,
}: {
  expert: CatalogExpert | null;
  isSiteAdmin: boolean;
  busy: boolean;
  error: string | null;
  onClose: () => void;
  onSave: (payload: HubExpertInput) => Promise<void>;
}) {
  const [name, setName] = useState(expert?.name ?? "");
  const [subtitle, setSubtitle] = useState(expert?.subtitle ?? "");
  const [slug, setSlug] = useState(expert?.slug ?? "");
  const [category, setCategory] = useState(expert?.category ?? "product");
  const [tagsRaw, setTagsRaw] = useState((expert?.tags ?? []).join(", "));
  const [description, setDescription] = useState(expert?.description ?? "");
  const [emoji, setEmoji] = useState(expert?.emoji ?? "");
  const [icon, setIcon] = useState(expert?.icon ?? "");
  const [skillsRaw, setSkillsRaw] = useState((expert?.skills ?? []).join(", "));
  const [prompt, setPrompt] = useState(expert?.prompt ?? "");
  const [localErr, setLocalErr] = useState<string | null>(null);
  const [importNote, setImportNote] = useState<string | null>(null);

  const parsedTags = parseTagsInput(tagsRaw);

  async function onPickMarkdown(e: ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    e.target.value = "";
    if (!file) return;
    try {
      const text = await file.text();
      const parsed = parseExpertMarkdown(text, file.name);
      if (parsed.name) setName(parsed.name);
      if (parsed.subtitle) setSubtitle(parsed.subtitle);
      if (parsed.slug) setSlug(parsed.slug);
      if (parsed.category) setCategory(parsed.category);
      if (parsed.tags.length > 0) setTagsRaw(parsed.tags.join(", "));
      if (parsed.description) setDescription(parsed.description);
      if (parsed.emoji) setEmoji(parsed.emoji);
      if (parsed.skills.length > 0) setSkillsRaw(parsed.skills.join(", "));
      if (parsed.prompt) setPrompt(parsed.prompt);
      setImportNote(`已从 ${file.name} 解析并自动填充表单`);
      setLocalErr(null);
    } catch {
      setLocalErr("读取 Markdown 文件失败");
    }
  }

  async function saveWith(submitFlag: boolean) {
    if (!name.trim()) {
      setLocalErr("专家名称不能为空");
      return;
    }
    if (submitFlag && !description.trim()) {
      setLocalErr("提交发布前请填写简介，便于团队成员筛选了解");
      return;
    }
    if (submitFlag && !prompt.trim()) {
      setLocalErr("提交发布前请填写专家角色设定 / 提示词");
      return;
    }
    setLocalErr(null);
    await onSave({
      name: name.trim(),
      subtitle: subtitle.trim(),
      slug: slug.trim(),
      category,
      tags: parsedTags,
      description: description.trim(),
      emoji: emoji.trim(),
      icon: icon.trim(),
      skills: parseTagsInput(skillsRaw),
      prompt,
      submit: submitFlag,
    });
  }

  function onSubmit(e: FormEvent) {
    e.preventDefault();
    void saveWith(false);
  }

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/75 p-4"
      onClick={(e) => {
        if (e.target === e.currentTarget && !busy) onClose();
      }}
    >
      <form
        onSubmit={onSubmit}
        className="flex max-h-[92vh] w-full max-w-2xl flex-col overflow-hidden rounded-2xl border border-zinc-800 bg-zinc-950"
      >
        <div className="flex flex-wrap items-center gap-2 border-b border-zinc-800 px-5 py-4">
          <h3 className="text-base font-semibold text-zinc-100">
            {expert ? "编辑专家" : "创建专家"}
          </h3>
          <label className={`${btnCls} ml-auto cursor-pointer`}>
            导入 .md 文件
            <input
              type="file"
              accept=".md,.markdown,text/markdown,text/plain"
              className="hidden"
              onChange={(e) => void onPickMarkdown(e)}
            />
          </label>
          <button
            type="button"
            onClick={onClose}
            disabled={busy}
            className="text-zinc-500 hover:text-zinc-200"
          >
            ✕
          </button>
        </div>

        <div className="flex-1 space-y-3.5 overflow-y-auto px-5 py-4">
          {importNote && (
            <p className="rounded-lg border border-emerald-900 bg-emerald-950/40 px-3 py-2 text-xs text-emerald-300">
              {importNote}
            </p>
          )}
          {(localErr || error) && (
            <p className="rounded-lg border border-red-900 bg-red-950/50 px-3 py-2 text-xs text-red-300">
              {localErr || error}
            </p>
          )}

          <div className="grid gap-3 sm:grid-cols-3">
            <label className="block text-xs text-zinc-400 sm:col-span-2">
              专家名称 *
              <input
                autoFocus
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="如：高级开发工程师"
                className={`${inputCls} mt-1`}
              />
            </label>
            <label className="block text-xs text-zinc-400">
              副标题 / 昵称
              <input
                value={subtitle}
                onChange={(e) => setSubtitle(e.target.value)}
                placeholder="如：吴八哥 / 体验研究"
                className={`${inputCls} mt-1`}
              />
            </label>
          </div>

          <div className="grid gap-3 sm:grid-cols-3">
            <label className="block text-xs text-zinc-400">
              分类 *
              <select
                value={category}
                onChange={(e) => setCategory(e.target.value)}
                className={`${inputCls} mt-1`}
              >
                {EXPERT_CATEGORIES.map((cat) => (
                  <option key={cat} value={cat}>
                    {expertCategoryLabel(cat)}
                  </option>
                ))}
              </select>
            </label>
            <label className="block text-xs text-zinc-400">
              Emoji 图标
              <input
                value={emoji}
                onChange={(e) => setEmoji(e.target.value)}
                placeholder="🧑‍💻"
                className={`${inputCls} mt-1`}
              />
            </label>
            <label className="block text-xs text-zinc-400">
              MCP 标识（slug，留空自动生成）
              <input
                value={slug}
                onChange={(e) => setSlug(e.target.value)}
                placeholder="senior-dev"
                className={`${inputCls} mt-1 font-mono text-xs`}
              />
            </label>
          </div>

          <label className="block text-xs text-zinc-400">
            标签（逗号分隔，最多 8 个，展示在卡片底部）
            <input
              value={tagsRaw}
              onChange={(e) => setTagsRaw(e.target.value)}
              placeholder="全栈开发, 架构设计, 代码质量"
              className={`${inputCls} mt-1`}
            />
            {parsedTags.length > 0 && (
              <div className="mt-1.5 flex flex-wrap gap-1">
                {parsedTags.map((t) => (
                  <span
                    key={t}
                    className="rounded-md bg-zinc-800 px-2 py-0.5 text-[11px] text-zinc-300"
                  >
                    {t}
                  </span>
                ))}
              </div>
            )}
          </label>

          <label className="block text-xs text-zinc-400">
            简介（展示在专家卡片上）
            <textarea
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              rows={2}
              placeholder="一句话说明这位专家擅长的领域、方法论和能帮团队解决什么问题…"
              className={`${inputCls} mt-1`}
            />
          </label>

          <label className="block text-xs text-zinc-400">
            完整角色设定 / 提示词（Markdown，支持最多 64000 字符）
            <textarea
              value={prompt}
              onChange={(e) => setPrompt(e.target.value)}
              rows={9}
              placeholder="# 角色定位&#10;写清专家的身份、工作原则、输出模板与边界…"
              className={`${inputCls} mt-1 font-mono text-xs`}
            />
          </label>

          <div className="grid gap-3 sm:grid-cols-2">
            <label className="block text-xs text-zinc-400">
              头像图片 URL（可选，优先于 Emoji）
              <input
                value={icon}
                onChange={(e) => setIcon(e.target.value)}
                placeholder="https://..."
                className={`${inputCls} mt-1 text-xs`}
              />
            </label>
            <label className="block text-xs text-zinc-400">
              推荐搭配技能（逗号分隔，可选）
              <input
                value={skillsRaw}
                onChange={(e) => setSkillsRaw(e.target.value)}
                placeholder="minimax-docx, market-researcher"
                className={`${inputCls} mt-1 font-mono text-xs`}
              />
            </label>
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2 border-t border-zinc-800 px-5 py-3.5">
          <span className="text-[11px] text-zinc-500">
            {isSiteAdmin
              ? "管理员发布将直接对全员生效"
              : "提交发布后需管理员审核，通过后全团队可用"}
          </span>
          <div className="ml-auto flex items-center gap-2">
            <button type="button" className={btnCls} onClick={onClose} disabled={busy}>
              取消
            </button>
            <button type="submit" className={btnCls} disabled={busy}>
              {busy ? "保存中…" : "保存草稿"}
            </button>
            <button
              type="button"
              className={primaryBtn}
              disabled={busy}
              onClick={() => void saveWith(true)}
            >
              {busy ? "提交中…" : isSiteAdmin ? "保存并发布" : "保存并提交审核"}
            </button>
          </div>
        </div>
      </form>
    </div>
  );
}
