// 桌面壳顶栏自更新胶囊与确认弹窗：仅在桌面壳（inShell）下渲染，非壳形态直接
// 返回 null，不发任何请求。复用 UPDATE_QUERY_KEY 与「本机」版本卡片共享缓存。

import { useEffect, useState } from "react";
import type { AnchorHTMLAttributes, ReactNode } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { ApiError } from "../api";
import { inShell } from "../shell";
import {
  dismissUpdatePill,
  downloadPercent,
  fetchUpdate,
  formatBytes,
  formatSpeed,
  formatStep,
  formatVersionTag,
  pollIntervalMs,
  shouldShowPill,
  triggerUpdateCheck,
  triggerUpdateRestart,
  UPDATE_QUERY_KEY,
  type UpdateSnapshot,
} from "../lib/update";

const REMARK_PLUGINS = [remarkGfm];

const NOTES_MD_CLASS =
  "text-xs leading-relaxed text-zinc-300 " +
  "[&_p]:my-1.5 [&_p:first-child]:mt-0 [&_p:last-child]:mb-0 " +
  "[&_ul]:my-1.5 [&_ul]:list-disc [&_ol]:my-1.5 [&_ol]:list-decimal [&_li]:ml-5 [&_li]:my-0.5 " +
  "[&_a]:text-sky-400 [&_a]:underline [&_a:hover]:text-sky-300 " +
  "[&_h1]:mb-1 [&_h1]:mt-3 [&_h1]:text-sm [&_h1]:font-semibold [&_h1]:text-zinc-100 " +
  "[&_h2]:mb-1 [&_h2]:mt-2.5 [&_h2]:text-xs [&_h2]:font-semibold [&_h2]:text-zinc-100 " +
  "[&_h3]:mb-1 [&_h3]:mt-2 [&_h3]:text-xs [&_h3]:font-semibold [&_h3]:text-zinc-200 " +
  "[&_code]:rounded [&_code]:bg-zinc-800 [&_code]:px-1 [&_code]:py-0.5 [&_code]:font-mono [&_code]:text-[0.85em] [&_code]:text-amber-300 " +
  "[&_pre]:my-2 [&_pre]:overflow-x-auto [&_pre]:rounded-md [&_pre]:border [&_pre]:border-zinc-800 [&_pre]:bg-zinc-950 [&_pre]:p-2.5 [&_pre]:text-xs " +
  "[&_pre_code]:bg-transparent [&_pre_code]:p-0 [&_pre_code]:text-zinc-300 " +
  "[&_blockquote]:border-l-2 [&_blockquote]:border-zinc-700 [&_blockquote]:pl-3 [&_blockquote]:text-zinc-400";

function ExternalLink(props: AnchorHTMLAttributes<HTMLAnchorElement>) {
  const { href, children, ...rest } = props;
  return (
    <a href={href} target="_blank" rel="noopener noreferrer" {...rest}>
      {children}
    </a>
  );
}

const MD_COMPONENTS = { a: ExternalLink };

/** 安全渲染 Release Notes（禁用原始 HTML，所有外链在新标签页打开）。 */
export function ReleaseNotesMarkdown({ notes }: { notes: string }) {
  return (
    <div className={NOTES_MD_CLASS}>
      <ReactMarkdown remarkPlugins={REMARK_PLUGINS} components={MD_COMPONENTS}>
        {notes}
      </ReactMarkdown>
    </div>
  );
}

function describeError(err: unknown): string {
  if (err instanceof ApiError) return err.humanMessage || err.describe();
  return err instanceof Error ? err.message : "操作失败";
}

function pillLabel(s: UpdateSnapshot): string {
  const ver = formatVersionTag(s.latest);
  if (s.state === "ready") {
    if (s.replacedExternally && !ver) return "重启生效";
    return ver ? `重启更新 ${ver}` : "重启生效";
  }
  if (s.state === "downloading") {
    if (s.step === "verify" || s.step === "unpack" || s.step === "retry") {
      return formatStep(s.step) || "更新下载中…";
    }
    const pct = downloadPercent(s.done, s.total);
    return s.total > 0 ? `更新下载中 ${pct}%` : formatStep(s.step) || "更新下载中…";
  }
  return ver ? `发现 ${ver}` : "发现新版本";
}

function renderAvailableHint(s: UpdateSnapshot): ReactNode {
  if (s.stuck === "source") {
    return (
      <div className="rounded-lg border border-amber-800 bg-amber-950/40 px-3 py-2.5 text-xs leading-5 text-amber-300">
        当前运行的是源码构建版本（非正式发行包），无法自动替换更新。请前往 GitHub 发布页手动下载安装最新版本。
      </div>
    );
  }
  if (s.stuck === "not-writable") {
    return (
      <div className="rounded-lg border border-amber-800 bg-amber-950/40 px-3 py-2.5 text-xs leading-5 text-amber-300">
        <div>当前程序所在目录没有写入权限，无法自动替换更新。</div>
        {s.stuckDir && (
          <div className="mt-1 break-all font-mono text-[11px] text-amber-300/90">
            目录：{s.stuckDir}
          </div>
        )}
        <div className="mt-1">请将程序移至当前用户可写目录，或前往 GitHub 发布页手动下载覆盖。</div>
      </div>
    );
  }
  return (
    <div className="rounded-lg border border-amber-800 bg-amber-950/40 px-3 py-2.5 text-xs leading-5 text-amber-300">
      当前环境不支持自动替换更新，请前往 GitHub 发布页手动下载最新版本。
    </div>
  );
}

export default function UpdateBanner() {
  if (!inShell) return null;
  return <ShellUpdateBanner />;
}

function ShellUpdateBanner() {
  const queryClient = useQueryClient();
  const [open, setOpen] = useState(false);
  const [restartingLocal, setRestartingLocal] = useState(false);
  const [restartStarted, setRestartStarted] = useState(false);
  const [restartErr, setRestartErr] = useState<string | null>(null);
  const [actionErr, setActionErr] = useState<string | null>(null);

  const q = useQuery({
    queryKey: UPDATE_QUERY_KEY,
    queryFn: fetchUpdate,
    refetchInterval: (query) =>
      pollIntervalMs(query.state.data?.state, query.state.data?.restarting || restartingLocal),
    retry: false,
  });

  const data = q.data;
  const isRestarting = restartingLocal || restartStarted || !!data?.restarting;
  const showPill = shouldShowPill(data);

  useEffect(() => {
    if (!open) return;
    function onKeyDown(e: KeyboardEvent) {
      if (e.key === "Escape" && !isRestarting) {
        setOpen(false);
      }
    }
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [open, isRestarting]);

  const downloadMut = useMutation({
    mutationFn: () => triggerUpdateCheck({ download: true }),
    onMutate: () => setActionErr(null),
    onSuccess: (snap) => {
      queryClient.setQueryData(UPDATE_QUERY_KEY, snap);
      void queryClient.invalidateQueries({ queryKey: UPDATE_QUERY_KEY });
    },
    onError: (err) => setActionErr(describeError(err)),
  });

  const dismissMut = useMutation({
    mutationFn: () => dismissUpdatePill(),
    onMutate: () => setActionErr(null),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: UPDATE_QUERY_KEY });
      setOpen(false);
    },
    onError: (err) => setActionErr(describeError(err)),
  });

  async function onRestart() {
    setRestartErr(null);
    setActionErr(null);
    setRestartingLocal(true);
    try {
      await triggerUpdateRestart();
      setRestartStarted(true);
      void queryClient.invalidateQueries({ queryKey: UPDATE_QUERY_KEY });
    } catch (err) {
      setRestartingLocal(false);
      setRestartErr(describeError(err));
      void queryClient.invalidateQueries({ queryKey: UPDATE_QUERY_KEY });
    }
  }

  if (!data || (!showPill && !open)) return null;

  const currentTag = formatVersionTag(data.current);
  const latestTag = formatVersionTag(data.latest);
  const pct = downloadPercent(data.done, data.total);
  const stepText = formatStep(data.step);
  const speedText = formatSpeed(data.speed);

  const pillCls =
    data.state === "ready"
      ? "rounded-full border border-emerald-700 bg-emerald-950/60 px-2.5 py-1 text-xs font-medium text-emerald-300 transition-colors hover:border-emerald-400"
      : "rounded-full border border-zinc-700 bg-zinc-900 px-2.5 py-1 text-xs text-zinc-200 transition-colors hover:border-zinc-500 hover:text-zinc-100";

  const modalTitle =
    data.state === "ready"
      ? latestTag
        ? `新版本 ${latestTag} 已就绪`
        : "新版本已就绪"
      : latestTag
        ? `发现新版本 ${latestTag}`
        : "发现新版本";

  return (
    <>
      {showPill && (
        <button
          type="button"
          onClick={() => {
            setRestartErr(null);
            setActionErr(null);
            setOpen(true);
          }}
          className={pillCls}
        >
          {pillLabel(data)}
        </button>
      )}

      {open && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-4"
          onClick={() => {
            if (!isRestarting) setOpen(false);
          }}
        >
          <div
            role="dialog"
            aria-modal="true"
            aria-label={modalTitle}
            className="w-full max-w-lg rounded-xl border border-zinc-800 bg-zinc-900 p-5 shadow-xl"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-start justify-between gap-3">
              <div>
                <h2 className="text-base font-semibold text-zinc-100">{modalTitle}</h2>
                <div className="mt-1 flex flex-wrap items-center gap-2 text-xs text-zinc-400">
                  {currentTag && latestTag ? (
                    <span className="font-mono">
                      {currentTag} → {latestTag}
                    </span>
                  ) : currentTag ? (
                    <span className="font-mono">当前版本 {currentTag}</span>
                  ) : null}
                  {data.size > 0 && <span>· {formatBytes(data.size)}</span>}
                  {data.replacedExternally && (
                    <span className="text-emerald-300">· 已由外部更新，重启生效</span>
                  )}
                </div>
              </div>
              {!isRestarting && (
                <button
                  type="button"
                  onClick={() => setOpen(false)}
                  aria-label="关闭弹窗"
                  className="rounded-md px-2 py-1 text-sm text-zinc-400 transition-colors hover:bg-zinc-800 hover:text-zinc-100"
                >
                  ✕
                </button>
              )}
            </div>

            <div className="mt-4 space-y-3">
              {data.state === "downloading" && (
                <div className="rounded-lg border border-zinc-800 bg-zinc-950/60 p-3">
                  <div className="flex items-center justify-between text-xs text-zinc-300">
                    <span>{stepText || "正在下载"}</span>
                    <span className="font-mono">{data.total > 0 ? `${pct}%` : "…"}</span>
                  </div>
                  <div className="mt-2 h-1.5 w-full overflow-hidden rounded-full bg-zinc-800">
                    <div
                      className="h-full rounded-full bg-emerald-400 transition-all duration-200"
                      style={{ width: `${data.total > 0 ? pct : 100}%` }}
                    />
                  </div>
                  <div className="mt-1.5 flex items-center justify-between text-[11px] text-zinc-400">
                    <span>
                      {data.total > 0
                        ? `${formatBytes(data.done)} / ${formatBytes(data.total)}`
                        : data.done > 0
                          ? formatBytes(data.done)
                          : "准备中…"}
                    </span>
                    {speedText && <span className="font-mono">{speedText}</span>}
                  </div>
                </div>
              )}

              {data.state === "available" && renderAvailableHint(data)}

              {data.state === "error" && data.error && (
                <div className="rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-xs text-red-300">
                  {data.error}
                </div>
              )}

              {restartErr && (
                <div className="rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-xs text-red-300">
                  {restartErr}
                </div>
              )}

              {actionErr && (
                <div className="rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-xs text-red-300">
                  {actionErr}
                </div>
              )}

              {restartStarted && (
                <div className="rounded-md border border-emerald-800 bg-emerald-950/40 px-3 py-2.5 text-xs text-emerald-300">
                  {latestTag ? `正在重启到 ${latestTag}，请稍候…` : "正在重启，请稍候…"}
                </div>
              )}

              {data.notes && (
                <div className="max-h-72 overflow-y-auto rounded-lg border border-zinc-800 bg-zinc-950/60 p-3">
                  <ReleaseNotesMarkdown notes={data.notes} />
                </div>
              )}

              {data.url && (
                <div>
                  <a
                    href={data.url}
                    target="_blank"
                    rel="noopener noreferrer"
                    className="text-xs text-sky-400 underline hover:text-sky-300"
                  >
                    查看 GitHub 发布页 ↗
                  </a>
                </div>
              )}
            </div>

            <div className="mt-5 flex flex-wrap items-center justify-end gap-2">
              {!isRestarting && data.state !== "downloading" && (
                <>
                  <button
                    type="button"
                    disabled={dismissMut.isPending}
                    onClick={() => dismissMut.mutate()}
                    className="mr-auto rounded-md border border-zinc-800 px-2.5 py-1.5 text-xs text-zinc-400 transition-colors hover:border-zinc-600 hover:text-zinc-200 disabled:opacity-50"
                  >
                    {dismissMut.isPending ? "处理中…" : "24 小时内不再提示"}
                  </button>
                  <button
                    type="button"
                    onClick={() => setOpen(false)}
                    className="rounded-md border border-zinc-700 px-3 py-1.5 text-sm text-zinc-300 transition-colors hover:border-zinc-500 hover:text-zinc-100"
                  >
                    稍后
                  </button>
                </>
              )}

              {!isRestarting && data.state === "downloading" && (
                <button
                  type="button"
                  onClick={() => setOpen(false)}
                  className="rounded-md border border-zinc-700 px-3 py-1.5 text-sm text-zinc-300 transition-colors hover:border-zinc-500 hover:text-zinc-100"
                >
                  后台下载
                </button>
              )}

              {data.state === "found" && !isRestarting && (
                <button
                  type="button"
                  disabled={downloadMut.isPending}
                  onClick={() => downloadMut.mutate()}
                  className="rounded-md bg-zinc-100 px-3 py-1.5 text-sm font-medium text-zinc-900 hover:brightness-110 disabled:opacity-50"
                >
                  {downloadMut.isPending ? "正在启动下载…" : "下载更新"}
                </button>
              )}

              {data.state === "ready" && (
                <button
                  type="button"
                  disabled={isRestarting}
                  onClick={() => void onRestart()}
                  className="rounded-md border border-emerald-700 bg-emerald-950/60 px-3 py-1.5 text-sm font-medium text-emerald-300 transition-colors hover:border-emerald-400 disabled:opacity-50"
                >
                  {isRestarting
                    ? latestTag
                      ? `正在重启到 ${latestTag}，请稍候…`
                      : "正在重启，请稍候…"
                    : "立即重启更新"}
                </button>
              )}
            </div>
          </div>
        </div>
      )}
    </>
  );
}
