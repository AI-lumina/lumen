// 分享自己的会话：单个会话 / 整个文件夹（含以后新增），对象为指定成员或全体成员。
// 后端：POST/GET/DELETE /api/session-shares（只能操作本人上传的会话）。
// 入口：会话列表行、文件夹标题、会话详情（仅本人时显示）。

import { useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, apiPost, ApiError } from "../api";
import type { DirectoryUser, SessionShareGrant } from "../types";

export interface ShareTarget {
  scope: "session" | "folder";
  transcriptId?: string; // scope=session 必有
  folder?: string; // session 入口也带上该会话的 cwd（切到文件夹时用）；"" = 未归类
  label: string; // 对话框里的目标描述
}

function describeShareError(err: unknown): string {
  if (!(err instanceof ApiError)) {
    return err instanceof Error ? err.message : "操作失败";
  }
  switch (err.code) {
    case "empty_folder":
      return "这个文件夹里没有你上传的会话";
    case "unknown_user":
      return "分享对象不存在（可能已被删除）";
    case "not_found":
      return "会话不存在或不是你的会话";
    case "too_many":
      return "一次授权的成员过多";
    case "bad_request":
      return "请求无效";
    default:
      return err.describe();
  }
}

export default function ShareDialog({
  target,
  onClose,
}: {
  target: ShareTarget;
  onClose: () => void;
}) {
  const qc = useQueryClient();
  // 从会话进入时可切「整个文件夹」；从文件夹进入只能分享文件夹。
  const canUseFolder = target.scope === "folder" || target.folder !== undefined;
  const [scope, setScope] = useState<"session" | "folder">(target.scope);
  const [everyone, setEveryone] = useState(false);
  const [picked, setPicked] = useState<Set<string>>(new Set());
  const [error, setError] = useState<string | null>(null);
  const [revokingId, setRevokingId] = useState<string | null>(null);

  const dirQ = useQuery({
    queryKey: ["users-directory"],
    queryFn: () => api<{ users: DirectoryUser[] }>("/api/users/directory"),
  });
  const members = useMemo(() => dirQ.data?.users ?? [], [dirQ.data]);

  const targetKey =
    scope === "session" ? `session:${target.transcriptId ?? ""}` : `folder:${target.folder ?? ""}`;
  const sharesQ = useQuery({
    queryKey: ["session-shares", targetKey],
    queryFn: () => {
      const qs = new URLSearchParams({ scope });
      if (scope === "session") qs.set("transcriptId", target.transcriptId ?? "");
      else qs.set("folder", target.folder ?? "");
      return api<{ shares: SessionShareGrant[] }>(`/api/session-shares?${qs.toString()}`);
    },
  });
  const shares = useMemo(() => sharesQ.data?.shares ?? [], [sharesQ.data]);

  function invalidate() {
    void qc.invalidateQueries({ queryKey: ["session-shares"] });
    void qc.invalidateQueries({ queryKey: ["transcripts"] });
    void qc.invalidateQueries({ queryKey: ["folders"] });
    void qc.invalidateQueries({ queryKey: ["/api/stats/overview"] });
  }

  const createMut = useMutation({
    mutationFn: () =>
      apiPost("/api/session-shares", {
        scope,
        ...(scope === "session"
          ? { transcriptId: target.transcriptId }
          : { folder: target.folder ?? "" }),
        ...(everyone ? { everyone: true } : { grantees: [...picked] }),
      }),
    onSuccess: () => {
      setError(null);
      setPicked(new Set());
      setEveryone(false);
      invalidate();
      void sharesQ.refetch();
    },
    onError: (err) => setError(describeShareError(err)),
  });

  const revokeMut = useMutation({
    mutationFn: (id: string) => api(`/api/session-shares/${id}`, { method: "DELETE" }),
    onMutate: (id) => {
      setRevokingId(id);
      setError(null);
    },
    onError: (err) => setError(describeShareError(err)),
    onSettled: () => {
      setRevokingId(null);
      invalidate();
      void sharesQ.refetch();
    },
  });

  const canSubmit = !createMut.isPending && (everyone || picked.size > 0);

  function togglePicked(id: string) {
    setPicked((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-4"
      onClick={(e) => {
        if (e.target === e.currentTarget && !createMut.isPending) onClose();
      }}
    >
      <div className="max-h-[85vh] w-full max-w-xl overflow-y-auto rounded-lg border border-zinc-800 bg-zinc-950 p-5">
        <div className="mb-3 flex items-center justify-between">
          <h3 className="text-base font-medium text-zinc-100">
            分享{scope === "folder" ? "文件夹" : "会话"}
          </h3>
          <button
            onClick={onClose}
            disabled={createMut.isPending}
            className="text-zinc-500 hover:text-zinc-300 disabled:opacity-40"
          >
            ✕
          </button>
        </div>

        <p className="mb-3 truncate text-xs text-zinc-500" title={target.label}>
          {target.label}
        </p>

        {/* 范围：单会话 / 整个文件夹 */}
        {canUseFolder && target.scope === "session" ? (
          <div className="mb-4">
            <p className="mb-1.5 text-xs text-zinc-500">范围</p>
            <div className="flex gap-1 rounded-md border border-zinc-800 p-0.5">
              <button
                type="button"
                onClick={() => {
                  setScope("session");
                  setError(null);
                }}
                className={`flex-1 rounded px-2 py-1.5 text-sm ${
                  scope === "session"
                    ? "bg-zinc-800 text-zinc-100"
                    : "text-zinc-400 hover:text-zinc-200"
                }`}
              >
                仅此会话
              </button>
              <button
                type="button"
                onClick={() => {
                  setScope("folder");
                  setError(null);
                }}
                className={`flex-1 rounded px-2 py-1.5 text-sm ${
                  scope === "folder"
                    ? "bg-zinc-800 text-zinc-100"
                    : "text-zinc-400 hover:text-zinc-200"
                }`}
              >
                整个文件夹
              </button>
            </div>
            {scope === "folder" && (
              <p className="mt-1.5 text-[11px] leading-4 text-zinc-500">
                只分享你在「{target.folder === "" ? "未归类" : target.folder}」里上传的会话，
                含以后新增的会话；同目录下别人的会话不受影响。
              </p>
            )}
          </div>
        ) : (
          <p className="mb-4 text-[11px] leading-4 text-zinc-500">
            分享你在「{target.folder === "" ? "未归类" : target.folder}」里上传的全部会话，
            含以后新增的会话；同目录下别人的会话不受影响。
          </p>
        )}

        {/* 对象：全体成员 / 指定成员 */}
        <div className="mb-4">
          <p className="mb-1.5 text-xs text-zinc-500">分享给</p>
          <label className="flex items-center gap-2 rounded-md border border-zinc-800 px-3 py-2">
            <input
              type="checkbox"
              checked={everyone}
              onChange={(e) => {
                setEveryone(e.target.checked);
                if (e.target.checked) setPicked(new Set());
              }}
              className="h-4 w-4 accent-zinc-100"
            />
            <span className="text-sm text-zinc-200">全体成员</span>
            <span className="text-[11px] text-zinc-500">
              （包括以后新加入的成员；管理员本来就能看到全部）
            </span>
          </label>

          <div className="mt-2 max-h-56 overflow-y-auto rounded-md border border-zinc-800">
            {dirQ.isLoading && <p className="px-3 py-4 text-xs text-zinc-500">加载成员…</p>}
            {!dirQ.isLoading && members.length === 0 && (
              <p className="px-3 py-4 text-xs text-zinc-500">
                {dirQ.error ? "成员列表加载失败。" : "没有其他成员可分享。"}
              </p>
            )}
            {members.map((m) => (
              <label
                key={m.id}
                className={`flex items-center gap-2 px-3 py-1.5 ${
                  everyone ? "opacity-40" : "hover:bg-zinc-900/60"
                }`}
              >
                <input
                  type="checkbox"
                  disabled={everyone}
                  checked={picked.has(m.id)}
                  onChange={() => togglePicked(m.id)}
                  className="h-4 w-4 accent-zinc-100 disabled:cursor-not-allowed"
                />
                <span className="text-sm text-zinc-300">{m.displayName || m.username}</span>
                <span className="text-xs text-zinc-500">@{m.username}</span>
              </label>
            ))}
          </div>
        </div>

        {/* 已有授权 */}
        <div className="mb-4">
          <p className="mb-1.5 text-xs text-zinc-500">已分享给</p>
          {sharesQ.isLoading && <p className="text-xs text-zinc-500">加载中…</p>}
          {!sharesQ.isLoading && shares.length === 0 && (
            <p className="text-xs text-zinc-600">还没有分享</p>
          )}
          <div className="flex flex-wrap gap-1.5">
            {shares.map((s) => (
              <span
                key={s.id}
                className="inline-flex items-center gap-1 rounded border border-zinc-700 bg-zinc-900 px-2 py-1 text-xs text-zinc-300"
              >
                {s.everyone ? "全体成员" : `@${s.grantee?.username ?? "?"}`}
                <button
                  type="button"
                  onClick={() => revokeMut.mutate(s.id)}
                  disabled={revokingId === s.id}
                  title="撤销这条授权"
                  className="text-zinc-500 hover:text-red-400 disabled:opacity-40"
                >
                  ✕
                </button>
              </span>
            ))}
          </div>
          {sharesQ.error && <p className="mt-1 text-xs text-red-400">已有授权加载失败。</p>}
        </div>

        {error && (
          <p className="mb-3 rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-sm text-red-300">
            {error}
          </p>
        )}

        <div className="flex items-center justify-end gap-2">
          <button
            type="button"
            onClick={onClose}
            disabled={createMut.isPending}
            className="rounded-md border border-zinc-700 px-3 py-1.5 text-sm text-zinc-400 hover:text-zinc-200 disabled:opacity-50"
          >
            取消
          </button>
          <button
            type="button"
            onClick={() => createMut.mutate()}
            disabled={!canSubmit}
            className="rounded-md bg-emerald-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-emerald-500 disabled:opacity-40"
          >
            {createMut.isPending ? "分享中…" : "分享"}
          </button>
        </div>
        <p className="mt-2 text-right text-[10px] text-zinc-600">
          只能分享你自己上传的会话；撤销后对方立即看不到。
        </p>
      </div>
    </div>
  );
}
