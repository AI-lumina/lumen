// 同步到本地 Codex：把平台上的会话写进本机的 Codex，生成一条新会话接着聊。
// 后端：壳的本机端点 GET /api/pull/preview、POST /api/pull（与 `lumen pull` 同一条
// 实现链，internal/pull）。入口：会话详情（仅桌面壳内、仅 Codex 会话）。设计
// docs/superpowers/specs/2026-12-10-session-pull-design.md §8。

import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, apiPost } from "../api";
import { describePullError, reasonLabel } from "../lib/pull";
import type { PullPreview, PullResult } from "../types";

// 「其他目录」这个选项的值：不会与任何真实路径撞上。
const CUSTOM = "__custom__";

export default function PullDialog({
  transcriptId,
  onClose,
}: {
  transcriptId: string;
  onClose: () => void;
}) {
  const qc = useQueryClient();
  const [choice, setChoice] = useState(""); // 选中的建议目录或 CUSTOM；空 = 取默认
  const [custom, setCustom] = useState("");
  const [result, setResult] = useState<PullResult | null>(null);
  const [copied, setCopied] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const previewQ = useQuery({
    queryKey: ["pull-preview", transcriptId],
    queryFn: () =>
      api<PullPreview>(`/api/pull/preview?transcriptId=${encodeURIComponent(transcriptId)}`),
    retry: false,
  });
  const preview = previewQ.data;

  // 默认选中第一条建议；没有建议时落在「其他目录」。
  const selected =
    choice || (preview && preview.suggestions.length > 0 ? preview.suggestions[0].cwd : CUSTOM);
  const cwd = selected === CUSTOM ? custom.trim() : selected;

  const syncMut = useMutation({
    mutationFn: () => apiPost<PullResult>("/api/pull", { transcriptId, cwd }),
    onSuccess: (r) => {
      setError(null);
      setResult(r);
      // 账本变了：下次打开要看到「已同步」。
      void qc.invalidateQueries({ queryKey: ["pull-preview", transcriptId] });
    },
    onError: (err) => setError(describePullError(err)),
  });

  useEffect(() => {
    if (!copied) return;
    const t = setTimeout(() => setCopied(false), 2000);
    return () => clearTimeout(t);
  }, [copied]);

  async function copyCommand() {
    if (!result) return;
    try {
      await navigator.clipboard.writeText(result.resumeCommand);
      setCopied(true);
    } catch {
      setError("复制失败：请手动选中命令复制");
    }
  }

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-4"
      onClick={(e) => {
        if (e.target === e.currentTarget && !syncMut.isPending) onClose();
      }}
    >
      <div className="max-h-[85vh] w-full max-w-xl overflow-y-auto rounded-lg border border-zinc-800 bg-zinc-950 p-5">
        <div className="mb-3 flex items-center justify-between">
          <h3 className="text-base font-medium text-zinc-100">同步到本地 Codex</h3>
          <button
            onClick={onClose}
            disabled={syncMut.isPending}
            className="text-zinc-500 hover:text-zinc-300 disabled:opacity-40"
          >
            ✕
          </button>
        </div>

        {result ? (
          <>
            <p className="mb-3 text-sm text-emerald-300">
              {result.alreadySynced
                ? "这条会话已经在本机（内容没变），没有重复写入。"
                : "已同步到本机 Codex。"}
            </p>
            <p className="mb-1 text-xs text-zinc-500">在终端里执行，接着聊：</p>
            <div className="flex items-center gap-2">
              <code
                className="min-w-0 flex-1 truncate rounded-md border border-zinc-800 bg-zinc-900 px-3 py-2 font-mono text-xs text-zinc-100"
                title={result.resumeCommand}
              >
                {result.resumeCommand}
              </code>
              <button
                type="button"
                onClick={copyCommand}
                className="shrink-0 rounded-md border border-zinc-700 px-2 py-1.5 text-xs text-zinc-300 hover:text-zinc-100"
              >
                {copied ? "已复制" : "复制"}
              </button>
            </div>
            <p className="mt-3 text-[11px] leading-4 text-zinc-500">
              打开 Codex 的会话列表也能看到它；工作目录是{" "}
              <span className="font-mono text-zinc-400">{result.cwd}</span>。
            </p>
            <p className="mt-1 truncate font-mono text-[10px] text-zinc-600" title={result.path}>
              {result.path}
            </p>
            {result.notes.length > 0 && (
              <ul className="mt-2 list-disc space-y-0.5 pl-5">
                {result.notes.map((n) => (
                  <li key={n} className="text-[11px] leading-4 text-zinc-500">
                    {n}
                  </li>
                ))}
              </ul>
            )}
            {error && <p className="mt-3 text-xs text-red-400">{error}</p>}
            <div className="mt-4 flex justify-end">
              <button
                type="button"
                onClick={onClose}
                className="rounded-md bg-emerald-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-emerald-500"
              >
                完成
              </button>
            </div>
          </>
        ) : (
          <>
            <p className="mb-4 text-[11px] leading-4 text-zinc-500">
              会把这条会话写进本机的 Codex，生成一条新会话；原作者的会话不受影响。
            </p>

            {previewQ.isLoading && <p className="mb-4 text-xs text-zinc-500">正在读取会话信息…</p>}
            {previewQ.error && (
              <div className="mb-4">
                <p className="mb-2 text-xs text-red-400">{describePullError(previewQ.error)}</p>
                <button
                  type="button"
                  onClick={() => void previewQ.refetch()}
                  className="rounded-md border border-zinc-700 px-2 py-1 text-xs text-zinc-300 hover:text-zinc-100"
                >
                  重试
                </button>
              </div>
            )}

            {preview?.supported && (
              <>
                <p className="mb-1.5 text-xs text-zinc-500">工作目录</p>
                <div className="rounded-md border border-zinc-800">
                  {preview.suggestions.map((s) => (
                    <label
                      key={s.cwd}
                      className="flex cursor-pointer items-center gap-2 px-3 py-2 hover:bg-zinc-900/60"
                    >
                      <input
                        type="radio"
                        name="pull-cwd"
                        checked={selected === s.cwd}
                        onChange={() => setChoice(s.cwd)}
                        className="h-4 w-4 accent-zinc-100"
                      />
                      <span className="min-w-0 flex-1 truncate font-mono text-xs text-zinc-300" title={s.cwd}>
                        {s.cwd}
                      </span>
                      <span className="shrink-0 text-[11px] text-zinc-500">{reasonLabel(s.reason)}</span>
                    </label>
                  ))}
                  <label className="flex items-center gap-2 px-3 py-2 hover:bg-zinc-900/60">
                    <input
                      type="radio"
                      name="pull-cwd"
                      checked={selected === CUSTOM}
                      onChange={() => setChoice(CUSTOM)}
                      className="h-4 w-4 accent-zinc-100"
                    />
                    <span className="shrink-0 text-xs text-zinc-300">其他目录…</span>
                    <input
                      type="text"
                      value={custom}
                      placeholder="C:\path\to\project"
                      spellCheck={false}
                      onChange={(e) => {
                        setCustom(e.target.value);
                        setChoice(CUSTOM);
                      }}
                      className="min-w-0 flex-1 rounded border border-zinc-800 bg-zinc-900 px-2 py-1 font-mono text-xs text-zinc-200 outline-none focus:border-zinc-600"
                    />
                  </label>
                </div>

                <div className="mt-2 space-y-1 text-[11px] leading-4 text-zinc-500">
                  {preview.synced && (
                    <p>
                      {preview.synced.current
                        ? "这条会话你已经同步过，再同步不会生成新会话。"
                        : "你之前同步过这条会话，平台上的内容此后有更新；这次会再生成一条新会话。"}
                    </p>
                  )}
                  <p>续聊用你本机 Codex 的模型、沙箱与审批策略。</p>
                  {preview.images > 0 && <p>图片不同步（{preview.images} 张）。</p>}
                </div>
              </>
            )}
            {preview && !preview.supported && (
              <p className="mb-4 text-xs text-red-400">这条会话不是 Codex 会话，暂不支持同步到本地。</p>
            )}

            {error && (
              <p className="mt-3 rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-sm text-red-300">
                {error}
              </p>
            )}

            <div className="mt-4 flex items-center justify-end gap-2">
              <button
                type="button"
                onClick={onClose}
                disabled={syncMut.isPending}
                className="rounded-md border border-zinc-700 px-3 py-1.5 text-sm text-zinc-400 hover:text-zinc-200 disabled:opacity-50"
              >
                取消
              </button>
              <button
                type="button"
                onClick={() => syncMut.mutate()}
                disabled={!preview?.supported || cwd === "" || syncMut.isPending}
                className="rounded-md bg-emerald-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-emerald-500 disabled:opacity-40"
              >
                {syncMut.isPending ? "同步中…" : "同步"}
              </button>
            </div>
          </>
        )}
      </div>
    </div>
  );
}
