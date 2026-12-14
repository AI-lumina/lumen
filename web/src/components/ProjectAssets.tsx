import { useMemo, useState, type FormEvent } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api, apiPost, ApiError } from "../api";
import type { AssetKind, AssetUpdateInput, Project, ProjectAsset } from "../types";
import { formatDateTime, formatRelativeTime } from "../lib/format";
import { Avatar } from "./Pill";

const inputCls =
  "w-full rounded-md border border-zinc-800 bg-zinc-900 px-2.5 py-1.5 text-sm text-zinc-200 outline-none focus:border-zinc-500";
const btnCls =
  "rounded-md border border-zinc-700 px-2.5 py-1 text-xs text-zinc-300 transition-colors hover:border-zinc-500 hover:text-zinc-100 disabled:cursor-not-allowed disabled:opacity-40";
const primaryBtn =
  "rounded-md bg-emerald-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-emerald-500 disabled:cursor-not-allowed disabled:opacity-40";

const KIND_LABEL: Record<AssetKind, string> = {
  file: "任务文件",
  link: "外部链接",
  artifact: "产物路径",
};

const KIND_BADGE: Record<AssetKind, string> = {
  file: "border-sky-800 bg-sky-950/60 text-sky-300",
  link: "border-violet-800 bg-violet-950/60 text-violet-300",
  artifact: "border-emerald-800 bg-emerald-950/60 text-emerald-300",
};

function errText(err: unknown): string {
  if (!(err instanceof ApiError)) return err instanceof Error ? err.message : "操作失败";
  if (err.code === "read_only") return "项目已归档，不能修改资产";
  if (err.code === "validation_failed" && Array.isArray(err.detail)) {
    return (err.detail as { field: string; reason: string }[])
      .map((item) => `${item.field}: ${item.reason}`)
      .join("；");
  }
  return err.describe();
}

function fileSize(n: number): string {
  if (n <= 0) return "";
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  return `${(n / 1024 / 1024).toFixed(1)} MB`;
}

function assetHref(asset: ProjectAsset): string | null {
  if (asset.attachmentId) return `/api/attachments/${asset.attachmentId}`;
  if (asset.url) return asset.url;
  return null;
}

export default function ProjectAssets({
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
    queryKey: ["project-assets", project.id],
    queryFn: () => api<{ assets: ProjectAsset[] }>(`/api/projects/${project.id}/assets`),
    refetchInterval: 15000,
  });
  const [kind, setKind] = useState<AssetKind | "all">("all");
  const [search, setSearch] = useState("");
  const [createOpen, setCreateOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const assets = q.data?.assets ?? [];
  const visible = useMemo(() => {
    const kw = search.trim().toLowerCase();
    return assets.filter((a) => {
      if (kind !== "all" && a.kind !== kind) return false;
      if (!kw) return true;
      return `${a.name} ${a.description} ${a.path} ${a.url}`.toLowerCase().includes(kw);
    });
  }, [assets, kind, search]);

  async function run(fn: () => Promise<unknown>): Promise<boolean> {
    setBusy(true);
    setError(null);
    try {
      await fn();
      await qc.invalidateQueries({ queryKey: ["project-assets", project.id] });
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
          <h2 className="text-sm font-semibold text-zinc-200">项目资产</h2>
          <p className="mt-0.5 text-xs text-zinc-500">
            任务附件会自动进入这里；也可以登记外部链接和可复现的产物路径。
          </p>
        </div>
        <button className={`${primaryBtn} ml-auto`} disabled={readOnly} onClick={() => setCreateOpen(true)}>
          + 登记资产
        </button>
      </div>
      <div className="mb-3 flex flex-wrap items-center gap-2">
        <select
          value={kind}
          onChange={(e) => setKind(e.target.value as AssetKind | "all")}
          className="rounded-md border border-zinc-800 bg-zinc-900 px-2 py-1 text-xs text-zinc-300"
        >
          <option value="all">全部类型</option>
          <option value="file">任务文件</option>
          <option value="link">外部链接</option>
          <option value="artifact">产物路径</option>
        </select>
        <input
          value={search}
          onChange={(e) => setSearch(e.target.value)}
          placeholder="搜索资产"
          className="w-56 rounded-md border border-zinc-800 bg-zinc-900 px-2.5 py-1 text-xs text-zinc-200 outline-none focus:border-zinc-500"
        />
        <span className="text-xs text-zinc-600">
          {visible.length} / {assets.length}
        </span>
      </div>
      {error && (
        <p className="mb-3 rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-sm text-red-300">
          {error}
        </p>
      )}
      {q.isLoading && <p className="py-12 text-center text-sm text-zinc-500">加载资产中…</p>}
      {!q.isLoading && assets.length === 0 && (
        <div className="rounded-xl border border-dashed border-zinc-800 py-14 text-center">
          <p className="text-sm text-zinc-400">还没有资产</p>
          <p className="mt-1 text-xs text-zinc-600">上传任务附件，或先登记一份项目资料链接。</p>
        </div>
      )}
      <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-3">
        {visible.map((asset) => {
          const href = assetHref(asset);
          return (
            <article
              key={asset.id}
              className="flex min-h-36 flex-col rounded-xl border border-zinc-800 bg-zinc-900/50 p-3"
            >
              <div className="flex items-start gap-2">
                <span className={`rounded border px-1.5 py-0.5 text-[10px] ${KIND_BADGE[asset.kind]}`}>
                  {KIND_LABEL[asset.kind]}
                </span>
                {asset.size > 0 && <span className="text-[10px] text-zinc-600">{fileSize(asset.size)}</span>}
                <button
                  className="ml-auto text-[10px] text-zinc-600 hover:text-red-300 disabled:opacity-30"
                  disabled={readOnly || busy}
                  onClick={() => {
                    if (window.confirm(`从资产视图移除「${asset.name}」？${asset.attachmentId ? "\n任务附件本身不会被删除。" : ""}`)) {
                      void run(() =>
                        api(`/api/projects/${project.id}/assets/${asset.id}`, { method: "DELETE" }),
                      );
                    }
                  }}
                >
                  移除
                </button>
              </div>
              <h3 className="mt-2 break-words text-sm font-medium text-zinc-100">
                {href ? (
                  <a
                    href={href}
                    target="_blank"
                    rel="noreferrer"
                    className="hover:text-emerald-300 hover:underline"
                  >
                    {asset.name}
                  </a>
                ) : (
                  asset.name
                )}
              </h3>
              {asset.description && (
                <p className="mt-1 line-clamp-3 text-xs text-zinc-500">{asset.description}</p>
              )}
              {asset.path && (
                <p className="mt-2 break-all rounded bg-zinc-950 px-2 py-1 font-mono text-[10px] text-zinc-500">
                  {asset.path}
                </p>
              )}
              <div className="mt-auto flex items-center gap-1.5 pt-3 text-[10px] text-zinc-600">
                {asset.createdBy && <Avatar username={asset.createdBy.username} size="sm" />}
                <span className="truncate">{asset.createdBy?.displayName || asset.createdBy?.username || "系统"}</span>
                <span title={formatDateTime(asset.createdAt)}>{formatRelativeTime(asset.createdAt)}</span>
                {asset.taskId && (
                  <a
                    href={`/tasks/${asset.taskId}`}
                    className="ml-auto shrink-0 text-sky-500 hover:text-sky-300"
                  >
                    {asset.taskId}
                  </a>
                )}
              </div>
            </article>
          );
        })}
      </div>
      {createOpen && (
        <AssetDialog
          busy={busy}
          error={error}
          onClose={() => setCreateOpen(false)}
          onSave={async (payload) => {
            const ok = await run(() => apiPost(`/api/projects/${project.id}/assets`, payload));
            if (ok) setCreateOpen(false);
          }}
        />
      )}
    </section>
  );
}

function AssetDialog({
  busy,
  error,
  onClose,
  onSave,
}: {
  busy: boolean;
  error: string | null;
  onClose: () => void;
  onSave: (payload: AssetUpdateInput) => Promise<void>;
}) {
  const [kind, setKind] = useState<AssetKind>("link");
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [path, setPath] = useState("");
  const [url, setUrl] = useState("");
  const [localError, setLocalError] = useState<string | null>(null);

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!name.trim()) {
      setLocalError("名称不能为空");
      return;
    }
    if (kind === "link" && !url.trim()) {
      setLocalError("外部链接必须填写 URL");
      return;
    }
    if (kind !== "link" && !path.trim() && !url.trim()) {
      setLocalError("文件或产物至少填写路径或 URL");
      return;
    }
    setLocalError(null);
    await onSave({
      kind,
      name: name.trim(),
      description,
      path: path.trim(),
      url: url.trim(),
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
        className="w-full max-w-lg rounded-xl border border-zinc-800 bg-zinc-950 p-5"
      >
        <div className="mb-4 flex items-center">
          <h3 className="text-base font-medium text-zinc-100">登记项目资产</h3>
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
          <label className="block text-xs text-zinc-500">
            类型
            <select
              value={kind}
              onChange={(e) => setKind(e.target.value as AssetKind)}
              className={`${inputCls} mt-1`}
            >
              <option value="link">外部链接</option>
              <option value="artifact">产物路径</option>
              <option value="file">文件引用</option>
            </select>
          </label>
          <label className="block text-xs text-zinc-500">
            名称
            <input
              autoFocus
              value={name}
              onChange={(e) => setName(e.target.value)}
              className={`${inputCls} mt-1`}
            />
          </label>
          <label className="block text-xs text-zinc-500">
            说明
            <textarea
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              rows={2}
              className={`${inputCls} mt-1`}
            />
          </label>
          <label className="block text-xs text-zinc-500">
            URL{kind === "link" ? "（必填）" : ""}
            <input
              value={url}
              onChange={(e) => setUrl(e.target.value)}
              placeholder="https://…"
              className={`${inputCls} mt-1`}
            />
          </label>
          <label className="block text-xs text-zinc-500">
            路径（仓库内路径、产物路径或本地绝对路径）
            <input
              value={path}
              onChange={(e) => setPath(e.target.value)}
              className={`${inputCls} mt-1 font-mono text-xs`}
            />
          </label>
        </div>
        <div className="mt-4 flex justify-end gap-2">
          <button type="button" className={btnCls} onClick={onClose} disabled={busy}>
            取消
          </button>
          <button type="submit" className={primaryBtn} disabled={busy}>
            {busy ? "保存中…" : "保存"}
          </button>
        </div>
      </form>
    </div>
  );
}
