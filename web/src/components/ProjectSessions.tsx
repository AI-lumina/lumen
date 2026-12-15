// 项目「会话」页：上半是文件夹关联（成员把自己的工作目录关联到项目，该目录下本人上传的会话
// 归属项目），下半是归属本项目的会话——只列观看者本来就看得到的（归属不改变可见性）。
// 自己的会话可以在这里关联任务；行上的任务徽标是它在本项目里已挂到的任务。
// 后端：project.folders（GET /api/projects/{id}）、POST/DELETE /api/projects/{id}/folders、
// GET /api/transcripts?project=<id>（internal/db/project_folders.go）。

import { useEffect, useMemo, useRef, useState } from "react";
import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "react-router-dom";
import { api, apiPost, ApiError, fetchMe } from "../api";
import type { FolderGroup, Project, TranscriptRow } from "../types";
import { formatRelativeTime, formatTokens } from "../lib/format";
import { folderName } from "../lib/folder";
import SourceBadge from "./SourceBadge";
import LinkTaskDialog from "./LinkTaskDialog";

const PAGE_SIZE = 20;

interface TranscriptsPage {
  transcripts: TranscriptRow[];
  nextCursor: string; // 空串 = 没有下一页（read_handlers.go）
}

const btnCls =
  "rounded-md border border-zinc-700 px-2.5 py-1 text-xs text-zinc-300 transition-colors hover:border-zinc-500 hover:text-zinc-100 disabled:cursor-not-allowed disabled:opacity-40";
const primaryBtn =
  "rounded-md bg-emerald-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-emerald-500 disabled:cursor-not-allowed disabled:opacity-40";

function describeFolderError(err: unknown): string {
  if (!(err instanceof ApiError)) {
    return err instanceof Error ? err.message : "操作失败";
  }
  switch (err.code) {
    case "not_a_member":
      return "只有项目成员才能关联文件夹：请先让项目管理员把你加进来";
    case "read_only":
      return "项目已归档，不能修改文件夹关联";
    case "not_found":
      return "关联不存在（可能已被解除）";
    case "validation_failed":
      return "文件夹路径过长";
    default:
      return err.describe();
  }
}

export default function ProjectSessions({
  project,
  readOnly,
  onChanged,
}: {
  project: Project;
  readOnly: boolean;
  onChanged: () => void;
}) {
  const qc = useQueryClient();
  // 「关联任务 / 解除」只对自己的会话与关联显示；wire 上没有 userId，按唯一的用户名判断。
  const meQ = useQuery({ queryKey: ["me"], queryFn: fetchMe, retry: false });
  const meName = meQ.data?.user.username ?? "";
  const [pickOpen, setPickOpen] = useState(false);
  const [linkTarget, setLinkTarget] = useState<{ id: string; label: string } | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [folderPickId, setFolderPickId] = useState(""); // 选中的 ProjectFolder.id；"" = 全部
  const [mineOnly, setMineOnly] = useState(false);
  const [searchInput, setSearchInput] = useState("");
  const [search, setSearch] = useState("");

  // 搜索 300ms 防抖（与会话列表页一致）
  useEffect(() => {
    const t = setTimeout(() => setSearch(searchInput.trim().toLowerCase()), 300);
    return () => clearTimeout(t);
  }, [searchInput]);

  // 选中的关联被解除后自动回到「全部」。
  const folderPick = project.folders.find((f) => f.id === folderPickId) ?? null;
  // 同一个路径可能被多位成员各自关联：服务端按路径过滤，这里再按人选中的那位收窄。
  const filterUser =
    folderPick && project.folders.filter((f) => f.folder === folderPick.folder).length > 1
      ? folderPick.user.username
      : "";

  const tq = useInfiniteQuery({
    queryKey: ["project-sessions", project.id, folderPick?.id ?? "", mineOnly],
    queryFn: ({ pageParam }) => {
      const qs = new URLSearchParams({ limit: String(PAGE_SIZE), project: project.id });
      if (folderPick) qs.set("folder", folderPick.folder);
      if (mineOnly) qs.set("mine", "1");
      if (pageParam) qs.set("cursor", String(pageParam));
      return api<TranscriptsPage>(`/api/transcripts?${qs.toString()}`);
    },
    initialPageParam: "",
    getNextPageParam: (last) => last.nextCursor || undefined,
    // 仅在加载页数 <= 2 时自动轮询，防止无限滚动加载多页后形成雪球式请求风暴。
    refetchInterval: (query) => ((query.state.data?.pages.length ?? 0) <= 2 ? 15000 : false),
  });

  const all = useMemo(() => (tq.data ? tq.data.pages.flatMap((p) => p.transcripts) : []), [tq.data]);
  const rows = useMemo(
    () =>
      all.filter((t) => {
        if (filterUser && t.username !== filterUser) return false;
        if (!search) return true;
        const cwd = t.cwd ?? "";
        return (
          (t.model ?? "").toLowerCase().includes(search) ||
          t.username.toLowerCase().includes(search) ||
          cwd.toLowerCase().includes(search) ||
          folderName(cwd).toLowerCase().includes(search)
        );
      }),
    [all, filterUser, search],
  );

  // 无限滚动哨兵
  const sentinelRef = useRef<HTMLDivElement | null>(null);
  useEffect(() => {
    const el = sentinelRef.current;
    if (!el) return;
    const obs = new IntersectionObserver(
      (entries) => {
        if (entries[0].isIntersecting && tq.hasNextPage && !tq.isFetchingNextPage) {
          tq.fetchNextPage();
        }
      },
      { rootMargin: "400px" },
    );
    obs.observe(el);
    return () => obs.disconnect();
  }, [tq.hasNextPage, tq.isFetchingNextPage, tq.fetchNextPage]);

  function refresh() {
    void qc.invalidateQueries({ queryKey: ["project", project.id] });
    void qc.invalidateQueries({ queryKey: ["project-sessions", project.id] });
    void qc.invalidateQueries({ queryKey: ["events"] });
    onChanged();
  }

  const addMut = useMutation({
    mutationFn: (folder: string) => apiPost(`/api/projects/${project.id}/folders`, { folder }),
    onSuccess: () => {
      setError(null);
      setPickOpen(false);
      refresh();
    },
    onError: (err) => setError(describeFolderError(err)),
  });
  const removeMut = useMutation({
    mutationFn: (id: string) => api(`/api/projects/${project.id}/folders/${id}`, { method: "DELETE" }),
    onSuccess: () => setError(null),
    onError: (err) => setError(describeFolderError(err)),
    onSettled: () => refresh(),
  });

  const initialLoading = tq.isLoading;
  const filtered = search !== "" || mineOnly || folderPick !== null;

  return (
    <section>
      {/* 上半：文件夹关联 */}
      <div className="mb-3 flex flex-wrap items-center gap-2">
        <div className="min-w-0">
          <h2 className="text-sm font-semibold text-zinc-200">关联文件夹（{project.folders.length}）</h2>
          <p className="mt-0.5 text-xs text-zinc-500">
            把你的工作目录关联到项目后，你在该目录下上传的会话（含以后新增的）就归属本项目；按人关联，同目录下别人的会话不受影响。
          </p>
        </div>
        <button
          className={`${primaryBtn} ml-auto shrink-0`}
          disabled={readOnly || addMut.isPending}
          onClick={() => {
            setError(null);
            setPickOpen(true);
          }}
        >
          ＋ 关联文件夹
        </button>
      </div>
      {error && (
        <p className="mb-3 rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-sm text-red-300">
          {error}
        </p>
      )}
      {project.folders.length === 0 ? (
        <div className="mb-6 rounded-xl border border-dashed border-zinc-800 py-10 text-center">
          <p className="text-sm text-zinc-400">还没有关联文件夹</p>
          <p className="mt-1 text-xs text-zinc-600">关联之后，归属本项目的会话会出现在下面。</p>
        </div>
      ) : (
        <ul className="mb-6 space-y-1.5">
          {project.folders.map((f) => {
            const mine = meName !== "" && f.user.username === meName;
            return (
              <li
                key={f.id}
                className="flex flex-wrap items-center gap-x-3 gap-y-1 rounded-lg border border-zinc-800 bg-zinc-900/50 px-3 py-2 text-xs"
              >
                <span className="truncate text-zinc-200">📁 {folderName(f.folder)}</span>
                <span className="min-w-0 truncate font-mono text-[11px] text-zinc-600" title={f.folder}>
                  {f.folder || "未归类"}
                </span>
                <span className="shrink-0 text-zinc-500">@{f.user.username}</span>
                <span className="shrink-0 text-zinc-500">{f.sessions} 个会话</span>
                {mine && !readOnly && (
                  <button
                    className="ml-auto shrink-0 text-zinc-500 hover:text-red-300 disabled:opacity-40"
                    disabled={removeMut.isPending}
                    onClick={() => removeMut.mutate(f.id)}
                    title="解除关联（已挂到任务上的会话关联不受影响）"
                  >
                    解除
                  </button>
                )}
              </li>
            );
          })}
        </ul>
      )}

      {/* 下半：项目会话 */}
      <div className="mb-3 flex flex-wrap items-center gap-2">
        <div className="min-w-0">
          <h2 className="text-sm font-semibold text-zinc-200">项目会话</h2>
          <p className="mt-0.5 text-xs text-zinc-500">
            归属本项目的会话；别人的会话只有在你本来就看得到时才列出。
          </p>
        </div>
      </div>
      <div className="mb-3 flex flex-wrap items-center gap-2">
        <select
          value={folderPick?.id ?? ""}
          onChange={(e) => setFolderPickId(e.target.value)}
          className="max-w-xs rounded-md border border-zinc-800 bg-zinc-900 px-2 py-1 text-xs text-zinc-300"
        >
          <option value="">全部文件夹</option>
          {project.folders.map((f) => (
            <option key={f.id} value={f.id}>
              {folderName(f.folder)} · @{f.user.username}
            </option>
          ))}
        </select>
        <label className="flex items-center gap-1.5 text-xs text-zinc-400">
          <input
            type="checkbox"
            checked={mineOnly}
            onChange={(e) => setMineOnly(e.target.checked)}
            className="h-4 w-4 accent-zinc-100"
          />
          只看我的
        </label>
        <input
          type="search"
          value={searchInput}
          onChange={(e) => setSearchInput(e.target.value)}
          placeholder="搜索模型 / 用户 / 目录…"
          className="w-56 rounded-md border border-zinc-800 bg-zinc-900 px-2.5 py-1 text-xs text-zinc-200 outline-none focus:border-zinc-500"
        />
      </div>

      {initialLoading && <p className="py-12 text-center text-sm text-zinc-500">加载会话中…</p>}
      {!initialLoading && tq.error && (
        <p className="py-12 text-center text-sm text-red-400">会话列表加载失败，请稍后重试。</p>
      )}
      {!initialLoading && !tq.error && rows.length === 0 && (
        <div className="rounded-xl border border-dashed border-zinc-800 py-14 text-center">
          <p className="text-sm text-zinc-400">
            {filtered ? "当前筛选下没有会话" : "还没有你看得到的项目会话"}
          </p>
          {!filtered && (
            <p className="mt-1 text-xs text-zinc-600">
              关联你的工作目录，或请成员分享会话 / 开启「关联即同意」，他们的会话才会出现在这里。
            </p>
          )}
        </div>
      )}

      <div className="space-y-2">
        {rows.map((t) => {
          const mine = meName !== "" && t.username === meName;
          return (
            <div
              key={t.id}
              className="flex items-stretch rounded-lg border border-zinc-800 bg-zinc-900/50 transition-colors hover:border-zinc-600"
            >
              <Link to={`/t/${t.id}`} className="block min-w-0 flex-1 px-4 py-3">
                <div className="flex items-center justify-between gap-3">
                  <div className="flex min-w-0 items-center gap-2">
                    <SourceBadge source={t.source} />
                    <span className="truncate text-sm text-zinc-200">{t.model ?? "未知模型"}</span>
                  </div>
                  <span className="shrink-0 text-xs text-zinc-500">
                    {formatRelativeTime(t.createdAt)}
                  </span>
                </div>
                <div className="mt-2 flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-zinc-500">
                  <span className="truncate" title={t.cwd ?? "未归类"}>
                    📁 {folderName(t.cwd ?? "")}
                  </span>
                  <span>{t.messageCount} 条消息</span>
                  <span>{formatTokens(t.totalTokens)} tok</span>
                  <span className="ml-auto">@{t.username}</span>
                </div>
                {t.tasks && t.tasks.length > 0 && (
                  <div className="mt-2 flex flex-wrap items-center gap-1.5">
                    <span className="text-[10px] text-zinc-600">已挂</span>
                    {t.tasks.map((task) => (
                      <Link
                        key={task.id}
                        to={`/tasks/${task.id}`}
                        title={task.title}
                        className="max-w-[16rem] truncate rounded border border-emerald-800 bg-emerald-950/40 px-1.5 py-0.5 text-[11px] text-emerald-300 hover:border-emerald-600"
                      >
                        <span className="font-mono">{task.id}</span> {task.title}
                      </Link>
                    ))}
                  </div>
                )}
              </Link>
              {mine && (
                <button
                  type="button"
                  onClick={() =>
                    setLinkTarget({
                      id: t.id,
                      label: `${t.model ?? "未知模型"} · ${folderName(t.cwd ?? "")}`,
                    })
                  }
                  title="把这条会话挂到任务上（或从任务上摘下来）"
                  className="shrink-0 rounded-r-lg border-l border-zinc-800 px-3 text-xs text-sky-400 transition-colors hover:bg-zinc-800/60 hover:text-sky-300"
                >
                  关联任务
                </button>
              )}
            </div>
          );
        })}
      </div>

      {/* 无限滚动哨兵 */}
      <div ref={sentinelRef} className="h-4" />
      {tq.isFetchingNextPage && (
        <p className="py-4 text-center text-xs text-zinc-600">加载更多…</p>
      )}
      {!tq.hasNextPage && all.length > 0 && (
        <p className="py-6 text-center text-xs text-zinc-700">到底了</p>
      )}

      {pickOpen && (
        <FolderPickerDialog
          project={project}
          meName={meName}
          busy={addMut.isPending}
          error={error}
          onClose={() => setPickOpen(false)}
          onPick={(folder) => addMut.mutate(folder)}
        />
      )}
      {linkTarget && (
        <LinkTaskDialog
          transcriptId={linkTarget.id}
          label={linkTarget.label}
          onClose={() => setLinkTarget(null)}
        />
      )}
    </section>
  );
}

// 从「我有会话的目录」里挑一个关联到项目。候选取会话页的文件夹栏（/api/transcripts/folders）
// 里本人有会话、且本人还没关联到本项目的目录。
function FolderPickerDialog({
  project,
  meName,
  busy,
  error,
  onClose,
  onPick,
}: {
  project: Project;
  meName: string;
  busy: boolean;
  error: string | null;
  onClose: () => void;
  onPick: (folder: string) => void;
}) {
  const [search, setSearch] = useState("");
  const q = useQuery({
    queryKey: ["folders"],
    queryFn: () => api<{ folders: FolderGroup[] }>("/api/transcripts/folders"),
  });
  const candidates = useMemo(
    () =>
      (q.data?.folders ?? []).filter(
        (f) =>
          f.mine > 0 &&
          !project.folders.some((pf) => pf.folder === f.key && pf.user.username === meName),
      ),
    [q.data, project.folders, meName],
  );
  const kw = search.trim().toLowerCase();
  const rows = candidates.filter(
    (f) => !kw || `${folderName(f.path)} ${f.path}`.toLowerCase().includes(kw),
  );

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-4"
      onClick={(e) => {
        if (e.target === e.currentTarget && !busy) onClose();
      }}
    >
      <div className="max-h-[80vh] w-full max-w-xl overflow-y-auto rounded-lg border border-zinc-800 bg-zinc-950 p-5">
        <div className="mb-3 flex items-center justify-between">
          <h3 className="text-base font-medium text-zinc-100">关联文件夹到「{project.name}」</h3>
          <button
            onClick={onClose}
            disabled={busy}
            className="text-zinc-500 hover:text-zinc-300 disabled:opacity-40"
          >
            ✕
          </button>
        </div>
        <p className="mb-3 text-xs text-zinc-500">
          选一个你上传过会话的目录：你在该目录下上传的会话（含以后新增的）将归属本项目。
        </p>
        {error && (
          <p className="mb-3 rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-sm text-red-300">
            {error}
          </p>
        )}
        <input
          type="search"
          value={search}
          onChange={(e) => setSearch(e.target.value)}
          placeholder="按目录过滤…"
          className="mb-3 w-full rounded-md border border-zinc-800 bg-zinc-900 px-2.5 py-1.5 text-sm outline-none focus:border-zinc-500"
        />
        {q.isLoading && <p className="py-8 text-center text-sm text-zinc-500">加载中…</p>}
        {!q.isLoading && rows.length === 0 && (
          <p className="py-8 text-center text-sm text-zinc-500">
            {q.error
              ? "文件夹列表加载失败。"
              : candidates.length === 0
                ? "没有可关联的目录：你还没有上传过会话，或你的目录都已关联到本项目。"
                : "没有匹配的目录。"}
          </p>
        )}
        <div className="space-y-1">
          {rows.map((f) => (
            <div
              key={f.key}
              className="flex items-center gap-2 rounded-md border border-zinc-800 px-2.5 py-1.5 text-xs"
            >
              <div className="min-w-0 flex-1">
                <p className="truncate text-zinc-300">📁 {folderName(f.path)}</p>
                <p className="truncate font-mono text-[10px] text-zinc-600" title={f.path}>
                  {f.path || "未归类"}
                </p>
              </div>
              <span className="shrink-0 text-zinc-600">我的 {f.mine} 个会话</span>
              <button onClick={() => onPick(f.key)} disabled={busy} className={`${btnCls} shrink-0`}>
                关联
              </button>
            </div>
          ))}
        </div>
      </div>
    </div>
  );
}
