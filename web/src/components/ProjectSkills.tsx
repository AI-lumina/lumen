import { useState, type FormEvent } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api, apiPost, ApiError } from "../api";
import type { Project, ProjectSkill, SkillSource, SkillUpdateInput } from "../types";
import { formatRelativeTime } from "../lib/format";
import { Avatar } from "./Pill";

const inputCls =
  "w-full rounded-md border border-zinc-800 bg-zinc-900 px-2.5 py-1.5 text-sm text-zinc-200 outline-none focus:border-zinc-500";
const btnCls =
  "rounded-md border border-zinc-700 px-2.5 py-1 text-xs text-zinc-300 transition-colors hover:border-zinc-500 hover:text-zinc-100 disabled:cursor-not-allowed disabled:opacity-40";
const primaryBtn =
  "rounded-md bg-emerald-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-emerald-500 disabled:cursor-not-allowed disabled:opacity-40";

const SOURCE_LABEL: Record<SkillSource, string> = {
  builtin: "内置技能",
  marketplace: "技能市场",
  project: "项目技能",
  custom: "自定义技能",
};

function errText(err: unknown): string {
  if (!(err instanceof ApiError)) return err instanceof Error ? err.message : "操作失败";
  if (err.code === "read_only") return "项目已归档，不能修改技能";
  if (err.code === "forbidden") return "只有项目管理员可以配置技能";
  if (err.code === "conflict") return "技能 slug 已被占用";
  if (err.code === "validation_failed" && Array.isArray(err.detail)) {
    return (err.detail as { field: string; reason: string }[])
      .map((item) => `${item.field}: ${item.reason}`)
      .join("；");
  }
  return err.describe();
}

export default function ProjectSkills({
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
    queryKey: ["project-skills", project.id],
    queryFn: () => api<{ skills: ProjectSkill[] }>(`/api/projects/${project.id}/skills`),
    refetchInterval: 20000,
  });
  const [editing, setEditing] = useState<ProjectSkill | "new" | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const isAdmin = project.role === "admin";
  const skills = q.data?.skills ?? [];

  async function run(fn: () => Promise<unknown>): Promise<boolean> {
    setBusy(true);
    setError(null);
    try {
      await fn();
      await qc.invalidateQueries({ queryKey: ["project-skills", project.id] });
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
          <h2 className="text-sm font-semibold text-zinc-200">项目技能</h2>
          <p className="mt-0.5 text-xs text-zinc-500">
            这里保存项目对技能包的引用与启停状态；技能内容仍由现有本地库、市场与分享系统管理。
          </p>
        </div>
        {isAdmin && (
          <button className={`${primaryBtn} ml-auto`} disabled={readOnly || busy} onClick={() => setEditing("new")}>
            + 添加技能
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
          成员可以查看项目技能；新增、编辑与删除由项目管理员负责。
        </p>
      )}
      {q.isLoading && <p className="py-12 text-center text-sm text-zinc-500">加载技能中…</p>}
      {!q.isLoading && skills.length === 0 && (
        <div className="rounded-xl border border-dashed border-zinc-800 py-14 text-center">
          <p className="text-sm text-zinc-400">还没有项目技能</p>
          <p className="mt-1 text-xs text-zinc-600">把团队常用的 SKILL 包登记进来，作为项目级能力清单。</p>
        </div>
      )}
      <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-3">
        {skills.map((skill) => (
          <article
            key={skill.id}
            className={`flex min-h-44 flex-col rounded-xl border p-3 ${
              skill.enabled ? "border-zinc-800 bg-zinc-900/50" : "border-zinc-900 bg-zinc-950/50 opacity-60"
            }`}
          >
            <div className="flex items-start gap-2">
              <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg border border-zinc-700 bg-zinc-800 text-sm">
                {skill.icon ? (
                  <img src={skill.icon} alt="" className="h-full w-full rounded-lg object-cover" />
                ) : (
                  "✦"
                )}
              </div>
              <div className="min-w-0 flex-1">
                <h3 className="truncate text-sm font-medium text-zinc-100">{skill.name}</h3>
                <p className="mt-0.5 truncate font-mono text-[10px] text-zinc-500">{skill.slug}</p>
              </div>
              <button
                disabled={!isAdmin || readOnly || busy}
                onClick={() =>
                  void run(() =>
                    api(`/api/projects/${project.id}/skills/${skill.id}`, {
                      method: "PATCH",
                      body: JSON.stringify({ enabled: !skill.enabled }),
                    }),
                  )
                }
                className={`rounded-full border px-2 py-0.5 text-[10px] ${
                  skill.enabled
                    ? "border-emerald-800 bg-emerald-950/60 text-emerald-300"
                    : "border-zinc-700 text-zinc-500"
                }`}
              >
                {skill.enabled ? "已启用" : "已停用"}
              </button>
            </div>
            {skill.description && (
              <p className="mt-3 line-clamp-4 text-xs text-zinc-400">{skill.description}</p>
            )}
            <div className="mt-auto flex items-center gap-2 pt-3 text-[10px] text-zinc-600">
              <span>{SOURCE_LABEL[skill.source]}</span>
              {skill.version && <span>v{skill.version}</span>}
              {skill.createdBy && <Avatar username={skill.createdBy.username} size="sm" />}
              <span className="ml-auto">{formatRelativeTime(skill.updatedAt)}</span>
            </div>
            {isAdmin && (
              <div className="mt-2 flex gap-1.5 border-t border-zinc-800 pt-2">
                <button className={btnCls} disabled={readOnly || busy} onClick={() => setEditing(skill)}>
                  编辑
                </button>
                <button
                  className="ml-auto rounded-md border border-red-950 px-2 py-1 text-xs text-zinc-500 hover:text-red-300 disabled:opacity-40"
                  disabled={readOnly || busy}
                  onClick={() => {
                    if (window.confirm(`移除技能「${skill.name}」的项目引用？\n本地技能包不会被删除。`)) {
                      void run(() =>
                        api(`/api/projects/${project.id}/skills/${skill.id}`, { method: "DELETE" }),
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
        <SkillDialog
          skill={editing === "new" ? null : editing}
          busy={busy}
          error={error}
          onClose={() => setEditing(null)}
          onSave={async (payload) => {
            const ok =
              editing === "new"
                ? await run(() => apiPost(`/api/projects/${project.id}/skills`, payload))
                : await run(() =>
                    api(`/api/projects/${project.id}/skills/${editing.id}`, {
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

function SkillDialog({
  skill,
  busy,
  error,
  onClose,
  onSave,
}: {
  skill: ProjectSkill | null;
  busy: boolean;
  error: string | null;
  onClose: () => void;
  onSave: (payload: SkillUpdateInput) => Promise<void>;
}) {
  const [name, setName] = useState(skill?.name ?? "");
  const [slug, setSlug] = useState(skill?.slug ?? "");
  const [description, setDescription] = useState(skill?.description ?? "");
  const [source, setSource] = useState<SkillSource>(skill?.source ?? "project");
  const [provider, setProvider] = useState(skill?.provider ?? "lumen");
  const [version, setVersion] = useState(skill?.version ?? "");
  const [enabled, setEnabled] = useState(skill?.enabled ?? true);
  const [localError, setLocalError] = useState<string | null>(null);

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!name.trim() || !slug.trim()) {
      setLocalError("名称和 slug 不能为空");
      return;
    }
    setLocalError(null);
    await onSave({
      name: name.trim(),
      slug: slug.trim(),
      description,
      source,
      provider: provider.trim() || "lumen",
      version,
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
        className="max-h-[90vh] w-full max-w-xl overflow-y-auto rounded-xl border border-zinc-800 bg-zinc-950 p-5"
      >
        <div className="mb-4 flex items-center">
          <h3 className="text-base font-medium text-zinc-100">{skill ? "编辑技能" : "添加技能"}</h3>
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
              Slug
              <input value={slug} onChange={(e) => setSlug(e.target.value)} placeholder="release-check" className={`${inputCls} mt-1 font-mono text-xs`} />
            </label>
          </div>
          <label className="block text-xs text-zinc-500">
            说明
            <textarea value={description} onChange={(e) => setDescription(e.target.value)} rows={4} className={`${inputCls} mt-1`} />
          </label>
          <div className="grid gap-3 sm:grid-cols-3">
            <label className="block text-xs text-zinc-500">
              来源
              <select value={source} onChange={(e) => setSource(e.target.value as SkillSource)} className={`${inputCls} mt-1`}>
                <option value="project">项目技能</option>
                <option value="custom">自定义技能</option>
                <option value="builtin">内置技能</option>
                <option value="marketplace">技能市场</option>
              </select>
            </label>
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
