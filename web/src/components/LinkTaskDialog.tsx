// 会话侧「关联任务」：把本人上传的一条会话挂到任务上 / 从任务上摘下来，勾选即时生效。
// 后端：GET /api/transcripts/{id}/tasks（已挂的任务 + 会话归属的项目及其任务），
// POST /api/tasks/{taskId}/sessions、DELETE /api/tasks/{taskId}/sessions/{transcriptId}。
// 入口：会话列表行、会话详情、项目「会话」页——都只对本人上传的会话显示。
// 数据键 ["transcript-tasks", id] 与会话详情页共用，弹窗里的改动会同步到详情页那一行。

import { useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "react-router-dom";
import { api, apiPost, ApiError } from "../api";
import type { TranscriptTasks } from "../types";
import { STATUS_LABEL } from "../lib/collab";

function describeLinkError(err: unknown): string {
  if (!(err instanceof ApiError)) {
    return err instanceof Error ? err.message : "操作失败";
  }
  switch (err.code) {
    case "not_found":
      return "任务或会话不存在，或者这条会话不归属该任务所在的项目";
    case "read_only":
      return "项目已归档，处于只读状态";
    default:
      return err.describe();
  }
}

export default function LinkTaskDialog({
  transcriptId,
  label,
  onClose,
}: {
  transcriptId: string;
  label: string; // 对话框里的会话描述（模型 · 目录）
  onClose: () => void;
}) {
  const qc = useQueryClient();
  const [search, setSearch] = useState("");
  const [error, setError] = useState<string | null>(null);

  const q = useQuery({
    queryKey: ["transcript-tasks", transcriptId],
    queryFn: () => api<TranscriptTasks>(`/api/transcripts/${transcriptId}/tasks`),
  });
  const data = q.data;
  const linked = useMemo(() => new Set((data?.tasks ?? []).map((t) => t.id)), [data]);

  function invalidate() {
    void qc.invalidateQueries({ queryKey: ["transcript-tasks", transcriptId] });
    void qc.invalidateQueries({ queryKey: ["transcripts"] });
    void qc.invalidateQueries({ queryKey: ["project-sessions"] });
    void qc.invalidateQueries({ queryKey: ["task"] }); // 任务详情的「关联会话」
    void qc.invalidateQueries({ queryKey: ["tasks"] }); // 看板 / 列表的会话数
  }

  const linkMut = useMutation({
    mutationFn: (taskId: string) => apiPost(`/api/tasks/${taskId}/sessions`, { transcriptId }),
    onSuccess: () => setError(null),
    onError: (err) => setError(describeLinkError(err)),
    onSettled: () => {
      invalidate();
      void q.refetch();
    },
  });
  const unlinkMut = useMutation({
    mutationFn: (taskId: string) =>
      api(`/api/tasks/${taskId}/sessions/${transcriptId}`, { method: "DELETE" }),
    onSuccess: () => setError(null),
    onError: (err) => setError(describeLinkError(err)),
    onSettled: () => {
      invalidate();
      void q.refetch();
    },
  });
  const busy = linkMut.isPending || unlinkMut.isPending;

  function toggle(taskId: string) {
    if (busy) return;
    if (linked.has(taskId)) unlinkMut.mutate(taskId);
    else linkMut.mutate(taskId);
  }

  const kw = search.trim().toLowerCase();
  const projects = useMemo(() => {
    return (data?.projects ?? [])
      .map((p) => ({
        ...p,
        tasks: kw
          ? p.tasks.filter((t) => `${t.id} ${t.title}`.toLowerCase().includes(kw))
          : p.tasks,
      }))
      .filter((p) => p.tasks.length > 0);
  }, [data, kw]);
  const owned = data?.owned === true;

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-4"
      onClick={(e) => {
        if (e.target === e.currentTarget && !busy) onClose();
      }}
    >
      <div className="max-h-[85vh] w-full max-w-xl overflow-y-auto rounded-lg border border-zinc-800 bg-zinc-950 p-5">
        <div className="mb-3 flex items-center justify-between">
          <h3 className="text-base font-medium text-zinc-100">关联任务</h3>
          <button
            onClick={onClose}
            disabled={busy}
            className="text-zinc-500 hover:text-zinc-300 disabled:opacity-40"
          >
            ✕
          </button>
        </div>
        <p className="mb-3 truncate text-xs text-zinc-500" title={label}>
          {label}
        </p>

        {q.isLoading && <p className="py-8 text-center text-sm text-zinc-500">加载中…</p>}
        {q.error && (
          <p className="py-4 text-sm text-red-400">
            {q.error instanceof ApiError && q.error.code === "not_found"
              ? "会话不存在或无权查看。"
              : "加载失败，请稍后重试。"}
          </p>
        )}

        {data && (
          <>
            {/* 当前已挂的任务 */}
            <div className="mb-4">
              <p className="mb-1.5 text-xs text-zinc-500">已关联</p>
              {data.tasks.length === 0 && <p className="text-xs text-zinc-600">还没有挂到任何任务</p>}
              <div className="flex flex-wrap gap-1.5">
                {data.tasks.map((t) => (
                  <span
                    key={t.id}
                    className="inline-flex items-center gap-1 rounded border border-emerald-800 bg-emerald-950/40 px-2 py-1 text-xs text-emerald-300"
                    title={`${t.projectName} · ${t.title}`}
                  >
                    <Link to={`/tasks/${t.id}`} className="hover:underline">
                      <span className="font-mono">{t.id}</span> {t.title}
                    </Link>
                    {owned && (
                      <button
                        type="button"
                        onClick={() => toggle(t.id)}
                        disabled={busy}
                        title="解除关联"
                        className="text-zinc-500 hover:text-red-400 disabled:opacity-40"
                      >
                        ✕
                      </button>
                    )}
                  </span>
                ))}
              </div>
            </div>

            {/* 可挑选的任务：会话归属的每个项目 */}
            {!owned ? (
              <p className="text-xs text-zinc-600">
                这条会话不是你上传的，只能查看它挂到了哪些任务；关联由上传者本人维护。
              </p>
            ) : projects.length === 0 ? (
              <div className="rounded-md border border-dashed border-zinc-800 px-3 py-4 text-xs leading-5 text-zinc-500">
                {kw
                  ? "没有匹配的任务。"
                  : "这个会话还不归属任何项目。先到项目的「会话」页把它所在的文件夹关联到项目，再回来关联任务。"}
              </div>
            ) : (
              <div>
                <div className="mb-2 flex items-center gap-2">
                  <p className="text-xs text-zinc-500">可关联的任务</p>
                  <input
                    type="search"
                    value={search}
                    onChange={(e) => setSearch(e.target.value)}
                    placeholder="按任务号 / 标题过滤…"
                    className="ml-auto w-48 rounded-md border border-zinc-800 bg-zinc-900 px-2.5 py-1 text-xs text-zinc-200 outline-none focus:border-zinc-500"
                  />
                </div>
                <div className="space-y-3">
                  {projects.map((p) => (
                    <div key={p.id}>
                      <Link
                        to={`/projects/${p.id}`}
                        className="text-xs font-medium text-zinc-400 hover:text-zinc-200 hover:underline"
                      >
                        {p.name}
                      </Link>
                      <div className="mt-1 rounded-md border border-zinc-800">
                        {p.tasks.map((t) => (
                          <label
                            key={t.id}
                            className="flex items-center gap-2 px-3 py-1.5 hover:bg-zinc-900/60"
                          >
                            <input
                              type="checkbox"
                              checked={linked.has(t.id)}
                              disabled={busy}
                              onChange={() => toggle(t.id)}
                              className="h-4 w-4 accent-zinc-100 disabled:cursor-not-allowed"
                            />
                            <span className="shrink-0 font-mono text-xs text-emerald-400">{t.id}</span>
                            <span className="min-w-0 flex-1 truncate text-sm text-zinc-300">{t.title}</span>
                            <span className="shrink-0 text-[10px] text-zinc-500">{STATUS_LABEL[t.status]}</span>
                          </label>
                        ))}
                      </div>
                    </div>
                  ))}
                </div>
              </div>
            )}
          </>
        )}

        {error && (
          <p className="mt-3 rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-sm text-red-300">
            {error}
          </p>
        )}

        <div className="mt-4 flex justify-end">
          <button
            type="button"
            onClick={onClose}
            disabled={busy}
            className="rounded-md border border-zinc-700 px-3 py-1.5 text-sm text-zinc-300 hover:text-zinc-100 disabled:opacity-50"
          >
            完成
          </button>
        </div>
        <p className="mt-2 text-right text-[10px] text-zinc-600">
          勾选即时生效；候选任务是会话归属的项目底下的任务。
        </p>
      </div>
    </div>
  );
}
