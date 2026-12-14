import { useState, type FormEvent } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api, apiPost, ApiError } from "../api";
import type { ExpertSource, ExpertUpdateInput, Project, ProjectExpert } from "../types";
import { formatRelativeTime } from "../lib/format";
import { Avatar } from "./Pill";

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
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const isAdmin = project.role === "admin";
  const experts = q.data?.experts ?? [];

  async function run(fn: () => Promise<unknown>): Promise<boolean> {
    setBusy(true);
    setError(null);
    try {
      await fn();
      await qc.invalidateQueries({ queryKey: ["project-experts", project.id] });
      onChanged();
      return true;
    } catch (err) {
      setError(errText(err));
      return false;
    } finally {
      setBusy(false);
    }
  }

  return (
    <section>
      <div className="mb-3 flex flex-wrap items-center gap-2">
        <div>
          <h2 className="text-sm font-semibold text-zinc-200">项目专家</h2>
          <p className="mt-0.5 text-xs text-zinc-500">
            保存角色设定、默认提示词和运行时别名；实际模型与 agent 仍由现有执行层决定。
          </p>
        </div>
        {isAdmin && (
          <button
            className={`${primaryBtn} ml-auto`}
            disabled={readOnly || busy}
            onClick={() => setEditing("new")}
          >
            + 添加专家
          </button>
        )}
      </div>
      {error && (
        <p className="mb-3 rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-sm text-red-300">
          {error}
        </p>
      )}
      {!isAdmin && (
        <p className="mb-3 rounded-md border border-zinc-800 bg-zinc-900/40 px-3 py-2 text-xs text-zinc-500">
          成员可以查看项目专家；新增、编辑与删除由项目管理员负责。
        </p>
      )}
      {q.isLoading && <p className="py-12 text-center text-sm text-zinc-500">加载专家中…</p>}
      {!q.isLoading && experts.length === 0 && (
        <div className="rounded-xl border border-dashed border-zinc-800 py-14 text-center">
          <p className="text-sm text-zinc-400">还没有项目专家</p>
          <p className="mt-1 text-xs text-zinc-600">添加一个固定的角色和默认提示词，团队就能复用同一套工作方式。</p>
        </div>
      )}
      <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-3">
        {experts.map((expert) => (
          <article
            key={expert.id}
            className={`flex min-h-52 flex-col rounded-xl border p-3 ${
              expert.enabled ? "border-zinc-800 bg-zinc-900/50" : "border-zinc-900 bg-zinc-950/50 opacity-60"
            }`}
          >
            <div className="flex items-start gap-2">
              <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg border border-zinc-700 bg-zinc-800 text-sm">
                {expert.icon ? (
                  <img src={expert.icon} alt="" className="h-full w-full rounded-lg object-cover" />
                ) : (
                  "🧭"
                )}
              </div>
              <div className="min-w-0 flex-1">
                <h3 className="truncate text-sm font-medium text-zinc-100">{expert.name}</h3>
                <p className="mt-0.5 text-[10px] text-zinc-500">
                  {SOURCE_LABEL[expert.source]} · {expert.provider || "lumen"}
                </p>
              </div>
              <button
                disabled={!isAdmin || readOnly || busy}
                onClick={() => void run(() => api(`/api/projects/${project.id}/experts/${expert.id}`, { method: "PATCH", body: JSON.stringify({ enabled: !expert.enabled }) }))}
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
              <span className="truncate">{expert.runtimeAlias || expert.version || "未绑定运行时"}</span>
              <span className="ml-auto">{formatRelativeTime(expert.updatedAt)}</span>
            </div>
            {isAdmin && (
              <div className="mt-2 flex gap-1.5 border-t border-zinc-800 pt-2">
                <button className={btnCls} disabled={readOnly || busy} onClick={() => setEditing(expert)}>
                  编辑
                </button>
                <button
                  className="ml-auto rounded-md border border-red-950 px-2 py-1 text-xs text-zinc-500 hover:text-red-300 disabled:opacity-40"
                  disabled={readOnly || busy}
                  onClick={() => {
                    if (window.confirm(`移除专家「${expert.name}」？`)) {
                      void run(() =>
                        api(`/api/projects/${project.id}/experts/${expert.id}`, { method: "DELETE" }),
                      );
                    }
                  }}
                >
                  移除
                </button>
              </div>
            )}
          </article>
        ))}
      </div>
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
  const [enabled, setEnabled] = useState(expert?.enabled ?? true);
  const [localError, setLocalError] = useState<string | null>(null);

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
      runtimeAlias,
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
        <div className="mb-4 flex items-center">
          <h3 className="text-base font-medium text-zinc-100">{expert ? "编辑专家" : "添加专家"}</h3>
          <button type="button" className="ml-auto text-zinc-500" onClick={onClose} disabled={busy}>
            ✕
          </button>
        </div>
        {(localError || error) && (
          <p className="mb-3 rounded border border-red-900 bg-red-950/50 px-3 py-2 text-xs text-red-300">
            {localError || error}
          </p>
        )}
        <div className="space-y-3">
          <div className="grid gap-3 sm:grid-cols-2">
            <label className="block text-xs text-zinc-500">
              名称
              <input autoFocus value={name} onChange={(e) => setName(e.target.value)} className={`${inputCls} mt-1`} />
            </label>
            <label className="block text-xs text-zinc-500">
              来源
              <select value={source} onChange={(e) => setSource(e.target.value as ExpertSource)} className={`${inputCls} mt-1`}>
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
            默认初始化提示词
            <textarea value={prompt} onChange={(e) => setPrompt(e.target.value)} rows={5} className={`${inputCls} mt-1`} />
          </label>
          <div className="grid gap-3 sm:grid-cols-3">
            <label className="block text-xs text-zinc-500">
              Provider
              <input value={provider} onChange={(e) => setProvider(e.target.value)} className={`${inputCls} mt-1`} />
            </label>
            <label className="block text-xs text-zinc-500">
              版本
              <input value={version} onChange={(e) => setVersion(e.target.value)} className={`${inputCls} mt-1`} />
            </label>
            <label className="block text-xs text-zinc-500">
              运行时别名
              <input value={runtimeAlias} onChange={(e) => setRuntimeAlias(e.target.value)} className={`${inputCls} mt-1 font-mono text-xs`} />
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
