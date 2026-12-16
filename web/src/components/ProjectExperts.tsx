import { Suspense, lazy, useState, type ChangeEvent, type FormEvent } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "react-router-dom";
import { api, apiPost, ApiError } from "../api";
import type {
  CatalogExpert,
  ExpertSource,
  ExpertUpdateInput,
  Project,
  ProjectExpert,
} from "../types";
import { formatRelativeTime } from "../lib/format";
import { buildExpertUsageCommand, parseExpertMarkdown } from "../lib/experts";
import ExpertPickerModal from "./ExpertPickerModal";
import { Avatar } from "./Pill";

const Markdown = lazy(() =>
  import("./renderers/markdown").then((m) => ({ default: m.Markdown })),
);

const inputCls =
  "w-full rounded-md border border-zinc-800 bg-zinc-900 px-2.5 py-1.5 text-sm text-zinc-200 outline-none focus:border-zinc-500";
const btnCls =
  "rounded-md border border-zinc-700 px-2.5 py-1 text-xs text-zinc-300 transition-colors hover:border-zinc-500 hover:text-zinc-100 disabled:cursor-not-allowed disabled:opacity-40";
const primaryBtn =
  "rounded-md bg-emerald-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-emerald-500 disabled:cursor-not-allowed disabled:opacity-40";

const SOURCE_LABEL: Record<ExpertSource, string> = {
  builtin: "内置专家",
  marketplace: "专家市场",
  custom: "自定义专家",
};

function isImageIcon(icon: string): boolean {
  const s = icon.trim();
  return s.startsWith("http://") || s.startsWith("https://") || s.startsWith("/");
}

function errText(err: unknown): string {
  if (!(err instanceof ApiError)) return err instanceof Error ? err.message : "操作失败";
  if (err.code === "read_only") return "项目已归档，不能修改专家";
  if (err.code === "forbidden") return "只有项目管理员可以配置专家";
  if (err.code === "validation_failed" && Array.isArray(err.detail)) {
    return (err.detail as { field: string; reason: string }[])
      .map((item) => `${item.field}: ${item.reason}`)
      .join("；");
  }
  return err.describe();
}

export default function ProjectExperts({
  project,
  readOnly,
  onChanged,
}: {
  project: Project;
  readOnly: boolean;
  onChanged: () => void;
}) {
  const qc = useQueryClient();
  const q = useQuery({
    queryKey: ["project-experts", project.id],
    queryFn: () => api<{ experts: ProjectExpert[] }>(`/api/projects/${project.id}/experts`),
    refetchInterval: 20000,
  });
  const [editing, setEditing] = useState<ProjectExpert | "new" | null>(null);
  const [pickingBuiltin, setPickingBuiltin] = useState(false);
  const [previewing, setPreviewing] = useState<ProjectExpert | null>(null);
  const [copiedId, setCopiedId] = useState<string | null>(null);
  const [copiedCmdId, setCopiedCmdId] = useState<string | null>(null);
  const [copiedAllCmd, setCopiedAllCmd] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const isAdmin = project.role === "admin";
  const experts = q.data?.experts ?? [];
  const enabledExperts = experts.filter((e) => e.enabled);

  async function run(fn: () => Promise<unknown>): Promise<boolean> {
    setBusy(true);
    setError(null);
    try {
      await fn();
      await qc.invalidateQueries({ queryKey: ["project-experts", project.id] });
      await qc.invalidateQueries({ queryKey: ["catalog-experts"] });
      onChanged();
      return true;
    } catch (err) {
      setError(errText(err));
      return false;
    } finally {
      setBusy(false);
    }
  }

  async function copyPrompt(expert: ProjectExpert) {
    if (!expert.prompt) return;
    try {
      await navigator.clipboard.writeText(expert.prompt);
      setCopiedId(expert.id);
      window.setTimeout(() => setCopiedId((cur) => (cur === expert.id ? null : cur)), 2000);
    } catch {
      // 忽略剪贴板不可用
    }
  }

  async function copyUsageCommand(expert: ProjectExpert) {
    const slug = expert.runtimeAlias.trim() || expert.name.trim();
    const cmd = buildExpertUsageCommand([{ slug, name: expert.name }], { projectId: project.id });
    if (!cmd) return;
    try {
      await navigator.clipboard.writeText(cmd);
      setCopiedCmdId(expert.id);
      window.setTimeout(() => setCopiedCmdId((cur) => (cur === expert.id ? null : cur)), 2000);
    } catch {
      // ignore
    }
  }

  async function copyAllEnabledCommand() {
    const targets = enabledExperts.slice(0, 8).map((e) => ({
      slug: e.runtimeAlias.trim() || e.name.trim(),
      name: e.name,
    }));
    const cmd = buildExpertUsageCommand(targets, { projectId: project.id });
    if (!cmd) return;
    try {
      await navigator.clipboard.writeText(cmd);
      setCopiedAllCmd(true);
      window.setTimeout(() => setCopiedAllCmd(false), 2200);
    } catch {
      // ignore
    }
  }

  return (
    <section>
      <div className="mb-3 flex flex-wrap items-center gap-2">
        <div>
          <h2 className="text-sm font-semibold text-zinc-200">项目专家</h2>
          <p className="mt-0.5 text-xs text-zinc-500">
            全员默认可用{" "}
            <Link to="/experts" className="text-sky-400 hover:underline">
              全局内置专家库
            </Link>
            ；这里可为本项目定制提示词或导入专属专家，接入{" "}
            <code className="rounded bg-zinc-900 px-1 py-0.5 font-mono text-[11px] text-zinc-300">
              lumen mcp
            </code>{" "}
            后自动生效。
          </p>
        </div>
        <div className="ml-auto flex flex-wrap items-center gap-2">
          {enabledExperts.length > 0 && (
            <button
              type="button"
              className={btnCls}
              onClick={() => void copyAllEnabledCommand()}
              title="一键复制本项目所有已启用专家的协同调用命令（最多前 8 位）"
            >
              {copiedAllCmd
                ? "✓ 已复制协同命令"
                : enabledExperts.length === 1
                  ? "复制使用命令"
                  : `一键复制协同命令（${Math.min(enabledExperts.length, 8)} 位）`}
            </button>
          )}
          {isAdmin && (
            <>
              <button
                className={primaryBtn}
                disabled={readOnly || busy}
                onClick={() => setPickingBuiltin(true)}
              >
                选择专家
              </button>
              <button
                className={btnCls}
                disabled={readOnly || busy}
                onClick={() => setEditing("new")}
              >
                + 手工新建 / 导入 .md
              </button>
            </>
          )}
        </div>
      </div>
      {error && (
        <p className="mb-3 rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-sm text-red-300">
          {error}
        </p>
      )}
      {!isAdmin && (
        <p className="mb-3 rounded-md border border-zinc-800 bg-zinc-900/40 px-3 py-2 text-xs text-zinc-500">
          成员可以查看和复制项目专家设定；新增、编辑与删除由项目管理员负责。
        </p>
      )}
      {q.isLoading && <p className="py-12 text-center text-sm text-zinc-500">加载专家中…</p>}
      {!q.isLoading && experts.length === 0 && (
        <div className="rounded-xl border border-dashed border-zinc-800 py-14 text-center">
          <p className="text-sm text-zinc-400">还没有项目专属专家</p>
          <p className="mt-1 text-xs text-zinc-600">
            成员已可通过 MCP 直接使用全局内置专家；如需为本项目定制设定或添加研发/设计专家，可从内置库导入或上传 .md 文件。
          </p>
        </div>
      )}
      <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-3">
        {experts.map((expert) => (
          <article
            key={expert.id}
            className={`flex min-h-52 flex-col rounded-xl border p-3 ${
              expert.enabled
                ? "border-zinc-800 bg-zinc-900/50"
                : "border-zinc-900 bg-zinc-950/50 opacity-60"
            }`}
          >
            <div className="flex items-start gap-2">
              <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg border border-zinc-700 bg-zinc-800 text-base">
                {expert.icon && isImageIcon(expert.icon) ? (
                  <img src={expert.icon} alt="" className="h-full w-full rounded-lg object-cover" />
                ) : (
                  expert.icon || "🧭"
                )}
              </div>
              <div className="min-w-0 flex-1">
                <button
                  type="button"
                  onClick={() => setPreviewing(expert)}
                  className="block max-w-full truncate text-left text-sm font-medium text-zinc-100 hover:text-emerald-300"
                >
                  {expert.name}
                </button>
                <p className="mt-0.5 text-[10px] text-zinc-500">
                  {SOURCE_LABEL[expert.source]} · {expert.provider || "lumen"}
                </p>
              </div>
              <button
                disabled={!isAdmin || readOnly || busy}
                onClick={() =>
                  void run(() =>
                    api(`/api/projects/${project.id}/experts/${expert.id}`, {
                      method: "PATCH",
                      body: JSON.stringify({ enabled: !expert.enabled }),
                    }),
                  )
                }
                className={`rounded-full border px-2 py-0.5 text-[10px] ${
                  expert.enabled
                    ? "border-emerald-800 bg-emerald-950/60 text-emerald-300"
                    : "border-zinc-700 text-zinc-500"
                }`}
              >
                {expert.enabled ? "已启用" : "已停用"}
              </button>
            </div>
            {expert.description && (
              <p className="mt-3 line-clamp-3 text-xs text-zinc-400">{expert.description}</p>
            )}
            {expert.prompt && (
              <p className="mt-2 line-clamp-3 rounded border border-zinc-800 bg-zinc-950 px-2 py-1.5 text-[11px] leading-5 text-zinc-500">
                {expert.prompt}
              </p>
            )}
            <div className="mt-auto flex items-center gap-2 pt-3 text-[10px] text-zinc-600">
              {expert.createdBy && <Avatar username={expert.createdBy.username} size="sm" />}
              <span className="truncate font-mono">
                {expert.runtimeAlias || expert.version || "未设 slug"}
              </span>
              <span className="ml-auto">{formatRelativeTime(expert.updatedAt)}</span>
            </div>
            <div className="mt-2 flex flex-wrap gap-1.5 border-t border-zinc-800 pt-2">
              <button
                type="button"
                className={btnCls}
                onClick={() => void copyUsageCommand(expert)}
                title="一键复制给 AI 的 MCP 调用命令（自动附带本项目上下文）"
              >
                {copiedCmdId === expert.id ? "✓ 已复制命令" : "复制命令"}
              </button>
              <button type="button" className={btnCls} onClick={() => setPreviewing(expert)}>
                预览
              </button>
              {expert.prompt && (
                <button
                  type="button"
                  className={btnCls}
                  onClick={() => void copyPrompt(expert)}
                >
                  {copiedId === expert.id ? "已复制全文" : "复制提示词"}
                </button>
              )}
              {isAdmin && (
                <>
                  <button
                    className={btnCls}
                    disabled={readOnly || busy}
                    onClick={() => setEditing(expert)}
                  >
                    编辑
                  </button>
                  <button
                    className="ml-auto rounded-md border border-red-950 px-2 py-1 text-xs text-zinc-500 hover:text-red-300 disabled:opacity-40"
                    disabled={readOnly || busy}
                    onClick={() => {
                      if (window.confirm(`移除专家「${expert.name}」？`)) {
                        void run(() =>
                          api(`/api/projects/${project.id}/experts/${expert.id}`, {
                            method: "DELETE",
                          }),
                        );
                      }
                    }}
                  >
                    移除
                  </button>
                </>
              )}
            </div>
          </article>
        ))}
      </div>

      {pickingBuiltin && (
        <ExpertPickerModal
          existingAliases={
            new Set(experts.map((e) => e.runtimeAlias.trim().toLowerCase()).filter(Boolean))
          }
          busy={busy}
          onClose={() => setPickingBuiltin(false)}
          onConfirm={async (selected) => {
            const ok = await run(async () => {
              for (const item of selected) {
                const ref = item.id || item.slug;
                const full = await api<CatalogExpert>(
                  `/api/experts/${encodeURIComponent(ref)}`,
                );
                await apiPost(`/api/projects/${project.id}/experts`, {
                  name: full.name,
                  description: full.description,
                  prompt: full.prompt ?? "",
                  source: full.source === "builtin" ? "builtin" : "marketplace",
                  provider: full.provider || "lumen",
                  version: full.version ?? "",
                  runtimeAlias: full.slug,
                  icon: full.icon || full.emoji || "",
                  enabled: true,
                });
              }
            });
            if (ok) setPickingBuiltin(false);
          }}
        />
      )}

      {previewing && (
        <ExpertPreviewDialog expert={previewing} onClose={() => setPreviewing(null)} />
      )}

      {editing && (
        <ExpertDialog
          expert={editing === "new" ? null : editing}
          busy={busy}
          error={error}
          onClose={() => setEditing(null)}
          onSave={async (payload) => {
            const ok =
              editing === "new"
                ? await run(() => apiPost(`/api/projects/${project.id}/experts`, payload))
                : await run(() =>
                    api(`/api/projects/${project.id}/experts/${editing.id}`, {
                      method: "PATCH",
                      body: JSON.stringify(payload),
                    }),
                  );
            if (ok) setEditing(null);
          }}
        />
      )}
    </section>
  );
}

function ExpertPreviewDialog({
  expert,
  onClose,
}: {
  expert: ProjectExpert;
  onClose: () => void;
}) {
  const [copied, setCopied] = useState(false);
  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/75 p-4"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="flex max-h-[90vh] w-full max-w-3xl flex-col overflow-hidden rounded-xl border border-zinc-800 bg-zinc-950">
        <div className="flex items-center gap-3 border-b border-zinc-800 px-5 py-4">
          <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg border border-zinc-700 bg-zinc-800 text-base">
            {expert.icon && isImageIcon(expert.icon) ? (
              <img src={expert.icon} alt="" className="h-full w-full rounded-lg object-cover" />
            ) : (
              expert.icon || "🧭"
            )}
          </div>
          <div className="min-w-0 flex-1">
            <h3 className="truncate text-base font-medium text-zinc-100">{expert.name}</h3>
            {expert.runtimeAlias && (
              <p className="font-mono text-xs text-zinc-500">
                MCP: expert_get(&quot;{expert.runtimeAlias}&quot;)
              </p>
            )}
          </div>
          {expert.prompt && (
            <button
              type="button"
              className={btnCls}
              onClick={async () => {
                try {
                  await navigator.clipboard.writeText(expert.prompt);
                  setCopied(true);
                  window.setTimeout(() => setCopied(false), 2000);
                } catch {
                  // ignore
                }
              }}
            >
              {copied ? "已复制全文" : "复制完整提示词"}
            </button>
          )}
          <button type="button" className="text-zinc-500 hover:text-zinc-200" onClick={onClose}>
            ✕
          </button>
        </div>
        <div className="flex-1 overflow-y-auto px-5 py-4">
          {expert.description && <p className="mb-3 text-xs text-zinc-400">{expert.description}</p>}
          {expert.prompt ? (
            <Suspense
              fallback={
                <pre className="whitespace-pre-wrap text-xs text-zinc-400">{expert.prompt}</pre>
              }
            >
              <div className="prose-sm text-sm text-zinc-300">
                <Markdown text={expert.prompt} />
              </div>
            </Suspense>
          ) : (
            <p className="py-8 text-center text-xs text-zinc-500">尚未填写提示词正文</p>
          )}
        </div>
      </div>
    </div>
  );
}

function ExpertDialog({
  expert,
  busy,
  error,
  onClose,
  onSave,
}: {
  expert: ProjectExpert | null;
  busy: boolean;
  error: string | null;
  onClose: () => void;
  onSave: (payload: ExpertUpdateInput) => Promise<void>;
}) {
  const [name, setName] = useState(expert?.name ?? "");
  const [description, setDescription] = useState(expert?.description ?? "");
  const [prompt, setPrompt] = useState(expert?.prompt ?? "");
  const [source, setSource] = useState<ExpertSource>(expert?.source ?? "custom");
  const [provider, setProvider] = useState(expert?.provider ?? "lumen");
  const [version, setVersion] = useState(expert?.version ?? "");
  const [runtimeAlias, setRuntimeAlias] = useState(expert?.runtimeAlias ?? "");
  const [icon, setIcon] = useState(expert?.icon ?? "");
  const [enabled, setEnabled] = useState(expert?.enabled ?? true);
  const [localError, setLocalError] = useState<string | null>(null);
  const [importNote, setImportNote] = useState<string | null>(null);

  async function onPickMarkdown(e: ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    e.target.value = "";
    if (!file) return;
    try {
      const text = await file.text();
      const parsed = parseExpertMarkdown(text, file.name);
      if (parsed.name) setName(parsed.name);
      if (parsed.description) setDescription(parsed.description);
      if (parsed.prompt) setPrompt(parsed.prompt);
      if (parsed.slug) setRuntimeAlias(parsed.slug);
      if (parsed.emoji) setIcon(parsed.emoji);
      setImportNote(`已从 ${file.name} 解析并填充表单，确认无误后点击保存。`);
      setLocalError(null);
    } catch {
      setLocalError("读取 Markdown 文件失败");
    }
  }

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!name.trim()) {
      setLocalError("名称不能为空");
      return;
    }
    setLocalError(null);
    await onSave({
      name: name.trim(),
      description,
      prompt,
      source,
      provider: provider.trim() || "lumen",
      version,
      runtimeAlias: runtimeAlias.trim(),
      icon: icon.trim(),
      enabled,
    });
  }

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-4"
      onClick={(e) => {
        if (e.target === e.currentTarget && !busy) onClose();
      }}
    >
      <form
        onSubmit={submit}
        className="max-h-[90vh] w-full max-w-2xl overflow-y-auto rounded-xl border border-zinc-800 bg-zinc-950 p-5"
      >
        <div className="mb-4 flex flex-wrap items-center gap-2">
          <h3 className="text-base font-medium text-zinc-100">{expert ? "编辑专家" : "添加专家"}</h3>
          <label className={`${btnCls} ml-auto cursor-pointer`}>
            导入 .md 文件
            <input
              type="file"
              accept=".md,.markdown,text/markdown,text/plain"
              className="hidden"
              onChange={(e) => void onPickMarkdown(e)}
            />
          </label>
          <button type="button" className="text-zinc-500 hover:text-zinc-200" onClick={onClose} disabled={busy}>
            ✕
          </button>
        </div>
        {importNote && (
          <p className="mb-3 rounded border border-emerald-900 bg-emerald-950/40 px-3 py-2 text-xs text-emerald-300">
            {importNote}
          </p>
        )}
        {(localError || error) && (
          <p className="mb-3 rounded border border-red-900 bg-red-950/50 px-3 py-2 text-xs text-red-300">
            {localError || error}
          </p>
        )}
        <div className="space-y-3">
          <div className="grid gap-3 sm:grid-cols-3">
            <label className="block text-xs text-zinc-500 sm:col-span-2">
              名称
              <input autoFocus value={name} onChange={(e) => setName(e.target.value)} className={`${inputCls} mt-1`} />
            </label>
            <label className="block text-xs text-zinc-500">
              图标（Emoji 或 URL）
              <input value={icon} onChange={(e) => setIcon(e.target.value)} placeholder="🔬" className={`${inputCls} mt-1`} />
            </label>
          </div>
          <div className="grid gap-3 sm:grid-cols-2">
            <label className="block text-xs text-zinc-500">
              MCP 标识（slug / 运行时别名）
              <input
                value={runtimeAlias}
                onChange={(e) => setRuntimeAlias(e.target.value)}
                placeholder="如 user-experience-researcher"
                className={`${inputCls} mt-1 font-mono text-xs`}
              />
            </label>
            <label className="block text-xs text-zinc-500">
              来源
              <select
                value={source}
                onChange={(e) => setSource(e.target.value as ExpertSource)}
                className={`${inputCls} mt-1`}
              >
                <option value="custom">自定义专家</option>
                <option value="builtin">内置专家</option>
                <option value="marketplace">专家市场</option>
              </select>
            </label>
          </div>
          <label className="block text-xs text-zinc-500">
            说明
            <textarea value={description} onChange={(e) => setDescription(e.target.value)} rows={2} className={`${inputCls} mt-1`} />
          </label>
          <label className="block text-xs text-zinc-500">
            完整角色设定 / 提示词（Markdown，支持最多 64000 字符）
            <textarea value={prompt} onChange={(e) => setPrompt(e.target.value)} rows={8} className={`${inputCls} mt-1 font-mono text-xs`} />
          </label>
          <div className="grid gap-3 sm:grid-cols-2">
            <label className="block text-xs text-zinc-500">
              Provider
              <input value={provider} onChange={(e) => setProvider(e.target.value)} className={`${inputCls} mt-1`} />
            </label>
            <label className="block text-xs text-zinc-500">
              版本
              <input value={version} onChange={(e) => setVersion(e.target.value)} className={`${inputCls} mt-1`} />
            </label>
          </div>
          <label className="flex items-center gap-2 text-xs text-zinc-400">
            <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
            在项目中启用
          </label>
        </div>
        <div className="mt-4 flex justify-end gap-2">
          <button type="button" className={btnCls} onClick={onClose} disabled={busy}>取消</button>
          <button type="submit" className={primaryBtn} disabled={busy}>{busy ? "保存中…" : "保存"}</button>
        </div>
      </form>
    </div>
  );
}
