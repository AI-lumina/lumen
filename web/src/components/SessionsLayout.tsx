// 会话工作台共享布局：包裹 `/`（会话概览/列表）与 `/t/:id`（会话详情）。
// 左侧项目文件夹可折叠会话树在切换会话或返回概览时保持挂载，不丢失展开状态与滚动位置；
// 统一承载会话/文件夹右键上下文菜单、ShareDialog 与 LinkTaskDialog。

import { Suspense, lazy, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Outlet, useNavigate, useOutletContext, useParams, useSearchParams } from "react-router-dom";
import { api, fetchMeOptional, isLoginRequiredError, isServerNotConfiguredError } from "../api";
import type { FolderGroup, RepoRow, TranscriptRow, TranscriptScopes } from "../types";
import { folderName } from "../lib/folder";
import {
  loadExpandedFolders,
  saveExpandedFolders,
  sessionMenuCapabilities,
  toggleExpandedSet,
} from "../lib/session-tree";
import {
  appendSessionScopeQuery,
  applySessionScopeToSearchParams,
  parseSessionScope,
  sessionScopeQueryKey,
  shouldShowScopeSwitcher,
  type SessionScopeState,
} from "../lib/session-scope";
import TopNav from "./TopNav";
import FolderSidebar from "./FolderSidebar";
import ScopePicker from "./ScopePicker";
import ContextMenu, { type ContextMenuItem } from "./ContextMenu";
import type { ShareTarget } from "./ShareDialog";

const ShareDialog = lazy(() => import("./ShareDialog"));
const LinkTaskDialog = lazy(() => import("./LinkTaskDialog"));

// 独立受控防抖输入框：把按键输入状态隔离在内部，防止每敲一个字符都重渲整个工作台。
function DebouncedSearchInput({ onDebouncedChange }: { onDebouncedChange: (v: string) => void }) {
  const [val, setVal] = useState("");
  useEffect(() => {
    const t = setTimeout(() => onDebouncedChange(val.trim().toLowerCase()), 300);
    return () => clearTimeout(t);
  }, [val, onDebouncedChange]);
  return (
    <input
      type="search"
      placeholder="搜索模型 / 用户 / 设备 / 目录…"
      value={val}
      onChange={(e) => setVal(e.target.value)}
      className="w-48 rounded-md border border-zinc-700 bg-zinc-950 px-3 py-1.5 text-sm outline-none focus:border-zinc-500"
    />
  );
}

// 右键菜单用的紧凑 14x14 内联 SVG 图标
function OpenIcon() {
  return (
    <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className="h-3.5 w-3.5">
      <path
        d="M3.5 3.5H12.5V12.5H3.5V3.5ZM6 6.5H10M6 9.5H8.5"
        stroke="currentColor"
        strokeWidth="1.3"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </svg>
  );
}

function ExternalIcon() {
  return (
    <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className="h-3.5 w-3.5">
      <path
        d="M9.5 3H13V6.5M13 3L7.5 8.5M6.5 4H4C3.45 4 3 4.45 3 5V12C3 12.55 3.45 13 4 13H11C11.55 13 12 12.55 12 12V9.5"
        stroke="currentColor"
        strokeWidth="1.3"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </svg>
  );
}

function LinkTaskIcon() {
  return (
    <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className="h-3.5 w-3.5">
      <path
        d="M6.5 9.5L9.5 6.5M5.5 11.5L4.5 12.5C3.4 13.6 1.6 13.6 0.5 12.5M9 4.5L10.2 3.3C11.1 2.4 12.6 2.4 13.5 3.3C14.4 4.2 14.4 5.7 13.5 6.6L12.3 7.8M7 11.5L5.8 12.7C4.9 13.6 3.4 13.6 2.5 12.7C1.6 11.8 1.6 10.3 2.5 9.4L3.7 8.2"
        stroke="currentColor"
        strokeWidth="1.3"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </svg>
  );
}

function ShareIcon() {
  return (
    <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className="h-3.5 w-3.5">
      <circle cx="12" cy="3.5" r="1.75" stroke="currentColor" strokeWidth="1.3" />
      <circle cx="4" cy="8" r="1.75" stroke="currentColor" strokeWidth="1.3" />
      <circle cx="12" cy="12.5" r="1.75" stroke="currentColor" strokeWidth="1.3" />
      <path
        d="M5.6 7.1L10.4 4.4M5.6 8.9L10.4 11.6"
        stroke="currentColor"
        strokeWidth="1.3"
        strokeLinecap="round"
      />
    </svg>
  );
}

function FolderToggleIcon() {
  return (
    <svg viewBox="0 0 16 16" fill="none" aria-hidden="true" className="h-3.5 w-3.5">
      <path
        d="M2.5 4.5C2.5 3.67 3.17 3 4 3H6.5L7.75 4.5H12C12.83 4.5 13.5 5.17 13.5 6V11.5C13.5 12.33 12.83 13 12 13H4C3.17 13 2.5 12.33 2.5 11.5V4.5Z"
        stroke="currentColor"
        strokeWidth="1.3"
        strokeLinejoin="round"
      />
    </svg>
  );
}

export interface SessionsWorkspaceContext {
  folders: FolderGroup[];
  folderNames: ReadonlyMap<string, string>;
  totalSessions: number;
  foldersError: unknown;
  scopeState: SessionScopeState;
  scopeKey: string;
  scopes: TranscriptScopes | undefined;
  setScopeState: (next: SessionScopeState) => void;
  repo: string;
  setRepo: (v: string) => void;
  repos: RepoRow[];
  repoNames: ReadonlyMap<string, string>;
  search: string;
  resetSearch: () => void;
  loggedIn: boolean;
  meName: string;
  meRole: string;
  visibilitySince: number | null;
  selectFolder: (key: string | null) => void;
  ensureFolderExpanded: (key: string) => void;
  openShareDialog: (target: ShareTarget) => void;
  openLinkTaskDialog: (target: { id: string; label: string }) => void;
  openSessionContextMenu: (x: number, y: number, row: TranscriptRow) => void;
  sidebarOpen: boolean;
  setSidebarOpen: (open: boolean) => void;
}

export function useSessionsWorkspace() {
  return useOutletContext<SessionsWorkspaceContext>();
}

type ActiveMenuState =
  | { kind: "session"; x: number; y: number; row: TranscriptRow }
  | { kind: "folder"; x: number; y: number; folder: FolderGroup };

export default function SessionsLayout() {
  const navigate = useNavigate();
  const params = useParams<{ id?: string }>();
  const activeTranscriptId = params.id ?? null;
  const [searchParams, setSearchParams] = useSearchParams();
  const folder =
    activeTranscriptId === null && searchParams.has("folder")
      ? (searchParams.get("folder") ?? "")
      : null;

  const [repo, setRepo] = useState("");
  const [search, setSearch] = useState("");
  const [searchResetKey, setSearchResetKey] = useState(0);
  const [sidebarOpen, setSidebarOpen] = useState(true);
  const [mobileDrawerOpen, setMobileDrawerOpen] = useState(false);

  const [shareTarget, setShareTarget] = useState<ShareTarget | null>(null);
  const [linkTarget, setLinkTarget] = useState<{ id: string; label: string } | null>(null);
  const [menuState, setMenuState] = useState<ActiveMenuState | null>(null);

  // 已展开的项目文件夹集合（优先恢复 sessionStorage，其次根据 URL / 首项自动展开）。
  const initialStored = useRef<Set<string> | null>(loadExpandedFolders());
  const userToggledRef = useRef<boolean>(initialStored.current !== null);
  const [expandedFolders, setExpandedFolders] = useState<Set<string>>(() => {
    if (initialStored.current !== null) return initialStored.current;
    return folder !== null ? new Set([folder]) : new Set();
  });

  const meQ = useQuery({ queryKey: ["me"], queryFn: fetchMeOptional, retry: false });
  const loggedIn = Boolean(meQ.data?.user);
  const meName = meQ.data?.user.username ?? "";
  const meRole = meQ.data?.user.role ?? "";
  const visibilitySince = meQ.data?.visibilitySince ?? null;

  const shouldRetry = (count: number, err: Error) =>
    !isLoginRequiredError(err) && !isServerNotConfiguredError(err) && count < 2;

  const scopesQ = useQuery({
    queryKey: ["transcript-scopes"],
    queryFn: ({ signal }) => api<TranscriptScopes>("/api/transcripts/scopes", { signal }),
    retry: shouldRetry,
  });
  const scopes = scopesQ.data;
  const scopeState = useMemo(
    () => parseSessionScope(searchParams, scopes),
    [searchParams, scopes],
  );
  const scopeKey = sessionScopeQueryKey(scopeState, loggedIn);
  const showScopeSwitcher = loggedIn && shouldShowScopeSwitcher(scopes);

  const setScopeState = useCallback(
    (next: SessionScopeState) => {
      const nextSp = applySessionScopeToSearchParams(searchParams, next, true);
      if (activeTranscriptId !== null) {
        const qs = nextSp.toString();
        navigate(qs ? `/?${qs}` : "/");
      } else {
        setSearchParams(nextSp, { replace: false });
      }
    },
    [searchParams, activeTranscriptId, navigate, setSearchParams],
  );

  const foldersQ = useQuery({
    queryKey: ["folders", scopeKey],
    queryFn: ({ signal }) => {
      const qs = new URLSearchParams();
      appendSessionScopeQuery(qs, scopeState, loggedIn);
      const qStr = qs.toString();
      return api<{ folders: FolderGroup[] }>(
        qStr ? `/api/transcripts/folders?${qStr}` : "/api/transcripts/folders",
        { signal },
      );
    },
    retry: shouldRetry,
  });
  const folders = useMemo(() => foldersQ.data?.folders ?? [], [foldersQ.data]);
  const totalSessions = useMemo(
    () => folders.reduce((n, f) => n + f.sessions, 0),
    [folders],
  );
  const folderNames = useMemo(() => {
    const map = new Map<string, string>();
    for (const f of folders) map.set(f.key, folderName(f.path));
    return map;
  }, [folders]);

  const rq = useQuery({
    queryKey: ["repos"],
    queryFn: () => api<{ repos: RepoRow[] }>("/api/repos"),
    retry: shouldRetry,
  });
  const repos = useMemo(() => rq.data?.repos ?? [], [rq.data]);
  const repoNames = useMemo(() => {
    const map = new Map<string, string>();
    for (const r of repos) map.set(r.id, r.repo);
    return map;
  }, [repos]);

  // 首次加载（无历史展开记录、不在详情页、URL 未指定 folder）：默认展开最近活跃的第一个项目文件夹，
  // 让用户直观看到「项目文件夹可折叠、点开是会话列表」的结构。
  useEffect(() => {
    if (userToggledRef.current) return;
    if (activeTranscriptId !== null) return;
    if (folder !== null) {
      setExpandedFolders((prev) => {
        if (prev.has(folder)) return prev;
        const next = new Set(prev);
        next.add(folder);
        return next;
      });
      return;
    }
    if (folders.length > 0) {
      const firstKey = folders[0].key;
      setExpandedFolders((prev) => {
        if (prev.size > 0) return prev;
        const next = new Set([firstKey]);
        saveExpandedFolders(next);
        return next;
      });
    }
  }, [folders, folder, activeTranscriptId]);

  const ensureFolderExpanded = useCallback((key: string) => {
    setExpandedFolders((prev) => {
      if (prev.has(key)) return prev;
      const next = new Set(prev);
      next.add(key);
      saveExpandedFolders(next);
      return next;
    });
  }, []);

  const selectFolder = useCallback(
    (key: string | null) => {
      if (activeTranscriptId !== null) {
        const nextSp = new URLSearchParams(searchParams);
        if (key === null) nextSp.delete("folder");
        else nextSp.set("folder", key);
        const qStr = nextSp.toString();
        navigate(qStr ? `/?${qStr}` : "/");
        if (key !== null) ensureFolderExpanded(key);
        return;
      }
      setSearchParams(
        (prev) => {
          const next = new URLSearchParams(prev);
          if (key === null) next.delete("folder");
          else next.set("folder", key);
          return next;
        },
        { replace: false },
      );
      if (key !== null) ensureFolderExpanded(key);
    },
    [activeTranscriptId, searchParams, navigate, setSearchParams, ensureFolderExpanded],
  );

  const handleToggleFolder = useCallback(
    (key: string) => {
      userToggledRef.current = true;
      const wasExpanded = expandedFolders.has(key);
      const next = toggleExpandedSet(expandedFolders, key);
      setExpandedFolders(next);
      saveExpandedFolders(next);

      // 列表页展开某个项目文件夹时，同步聚焦右侧统计与列表；
      // 详情页中翻看其他项目文件夹时，不打断当前阅读的详情。
      if (!wasExpanded && activeTranscriptId === null) {
        setSearchParams(
          (prev) => {
            const sp = new URLSearchParams(prev);
            sp.set("folder", key);
            return sp;
          },
          { replace: false },
        );
      }
    },
    [expandedFolders, activeTranscriptId, setSearchParams],
  );

  const handleCollapseAll = useCallback(() => {
    userToggledRef.current = true;
    const empty = new Set<string>();
    setExpandedFolders(empty);
    saveExpandedFolders(empty);
  }, []);

  const resetSearch = useCallback(() => {
    setSearchResetKey((k) => k + 1);
    setSearch("");
  }, []);

  const openSessionContextMenu = useCallback((x: number, y: number, row: TranscriptRow) => {
    setMenuState({ kind: "session", x, y, row });
  }, []);

  const openFolderContextMenu = useCallback((x: number, y: number, targetFolder: FolderGroup) => {
    setMenuState({ kind: "folder", x, y, folder: targetFolder });
  }, []);

  const menuProps = useMemo(() => {
    if (!menuState) return null;

    if (menuState.kind === "session") {
      const row = menuState.row;
      const cwd = row.cwd ?? "";
      const fName = folderNames.get(cwd) ?? folderName(cwd);
      const label = `${row.model ?? "未知模型"} · ${fName}`;
      const cap = sessionMenuCapabilities({
        loggedIn,
        meName,
        transcriptUsername: row.username,
      });

      const items: ContextMenuItem[] = [
        {
          key: "open",
          label: activeTranscriptId === row.id ? "当前正在查看此会话" : "打开会话详情",
          icon: <OpenIcon />,
          disabled: activeTranscriptId === row.id,
          onSelect: () => {
            setMobileDrawerOpen(false);
            const qs = searchParams.toString();
            navigate(qs ? `/t/${row.id}?${qs}` : `/t/${row.id}`);
          },
        },
        {
          key: "open-new-tab",
          label: "新标签页打开",
          icon: <ExternalIcon />,
          onSelect: () => {
            window.open(`/t/${row.id}`, "_blank", "noopener,noreferrer");
          },
        },
        { type: "separator", key: "sep-actions" },
        {
          key: "link-task",
          label: cap.linkTaskLabel,
          icon: <LinkTaskIcon />,
          tone: "emerald",
          disabled: !cap.canLinkTask,
          hint: cap.linkTaskHint,
          onSelect: () => setLinkTarget({ id: row.id, label }),
        },
        {
          key: "share",
          label: cap.shareLabel,
          icon: <ShareIcon />,
          tone: "sky",
          disabled: !cap.canShare,
          hint: cap.shareHint,
          onSelect: () =>
            setShareTarget({
              scope: "session",
              transcriptId: row.id,
              folder: cwd,
              label,
            }),
        },
      ];

      return { x: menuState.x, y: menuState.y, header: label, items };
    }

    const f = menuState.folder;
    const fName = folderNames.get(f.key) ?? folderName(f.path);
    const isExpanded = expandedFolders.has(f.key);
    const canShareFolder = loggedIn && meName !== "" && f.mine > 0;
    const shareFolderHint = !loggedIn
      ? "登录后可分享自己的文件夹"
      : f.mine > 0
        ? `分享你在该文件夹上传的 ${f.mine} 个会话（含以后新增）`
        : "该文件夹里没有你上传的会话";

    const items: ContextMenuItem[] = [
      {
        key: "toggle-expand",
        label: isExpanded ? "折叠文件夹" : "展开会话列表",
        icon: <FolderToggleIcon />,
        onSelect: () => {
          userToggledRef.current = true;
          setExpandedFolders((prev) => {
            const next = toggleExpandedSet(prev, f.key);
            saveExpandedFolders(next);
            return next;
          });
        },
      },
      {
        key: "focus-folder",
        label: "查看此文件夹统计与列表",
        icon: <OpenIcon />,
        onSelect: () => {
          setMobileDrawerOpen(false);
          selectFolder(f.key);
        },
      },
      { type: "separator", key: "sep-folder-share" },
      {
        key: "share-folder",
        label: "分享此文件夹",
        icon: <ShareIcon />,
        tone: "sky",
        disabled: !canShareFolder,
        hint: shareFolderHint,
        onSelect: () =>
          setShareTarget({
            scope: "folder",
            folder: f.key,
            label: f.key ? `${fName}（${f.key}）` : "未归类",
          }),
      },
    ];

    return { x: menuState.x, y: menuState.y, header: fName, items };
  }, [
    menuState,
    folderNames,
    loggedIn,
    meName,
    activeTranscriptId,
    navigate,
    expandedFolders,
    selectFolder,
  ]);

  const serverNotConfigured = isServerNotConfiguredError(foldersQ.error);
  const loginRequired = !serverNotConfigured && isLoginRequiredError(foldersQ.error);
  const sidebarError = foldersQ.isError && !serverNotConfigured && !loginRequired;

  const workspaceCtx: SessionsWorkspaceContext = useMemo(
    () => ({
      folders,
      folderNames,
      totalSessions,
      foldersError: foldersQ.error,
      scopeState,
      scopeKey,
      scopes,
      setScopeState,
      repo,
      setRepo,
      repos,
      repoNames,
      search,
      resetSearch,
      loggedIn,
      meName,
      meRole,
      visibilitySince,
      selectFolder,
      ensureFolderExpanded,
      openShareDialog: setShareTarget,
      openLinkTaskDialog: setLinkTarget,
      openSessionContextMenu,
      sidebarOpen,
      setSidebarOpen,
    }),
    [
      folders,
      folderNames,
      totalSessions,
      foldersQ.error,
      scopeState,
      scopeKey,
      scopes,
      setScopeState,
      repo,
      repos,
      repoNames,
      search,
      resetSearch,
      loggedIn,
      meName,
      meRole,
      visibilitySince,
      selectFolder,
      ensureFolderExpanded,
      openSessionContextMenu,
      sidebarOpen,
    ],
  );

  const scopeSlot =
    showScopeSwitcher && scopes ? (
      <ScopePicker scopes={scopes} state={scopeState} onChange={setScopeState} />
    ) : null;

  return (
    <div className="mx-auto max-w-[1440px] px-4 py-6">
      <TopNav>
        <button
          type="button"
          onClick={() => setMobileDrawerOpen(true)}
          className="rounded-md border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 text-sm text-zinc-300 transition-colors hover:border-zinc-500 hover:text-zinc-100 lg:hidden"
        >
          项目文件夹 ({folders.length})
        </button>
        {!sidebarOpen && (
          <button
            type="button"
            onClick={() => setSidebarOpen(true)}
            title="展开左侧项目文件夹栏"
            className="hidden rounded-md border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 text-sm text-zinc-300 transition-colors hover:border-zinc-500 hover:text-zinc-100 lg:inline-flex lg:items-center lg:gap-1"
          >
            <span>项目栏</span>
          </button>
        )}
        <DebouncedSearchInput key={searchResetKey} onDebouncedChange={setSearch} />
        <select
          value={repo}
          onChange={(e) => setRepo(e.target.value)}
          className="rounded-md border border-zinc-700 bg-zinc-950 px-2 py-1.5 text-sm text-zinc-300 outline-none focus:border-zinc-500"
        >
          <option value="">全部仓库</option>
          {repos.map((r) => (
            <option key={r.id} value={r.id}>
              {r.repo}
            </option>
          ))}
        </select>
      </TopNav>

      <div
        className={
          sidebarOpen ? "lg:grid lg:grid-cols-[288px_minmax(0,1fr)] lg:gap-6" : ""
        }
      >
        {sidebarOpen && (
          <FolderSidebar
            folders={folders}
            folderNames={folderNames}
            total={totalSessions}
            activeFolder={folder}
            activeTranscriptId={activeTranscriptId}
            expandedFolders={expandedFolders}
            repo={repo}
            search={search}
            meName={meName}
            loggedIn={loggedIn}
            scopeState={scopeState}
            scopeSlot={scopeSlot}
            loading={foldersQ.isLoading}
            error={sidebarError}
            onSelectAll={() => selectFolder(null)}
            onToggleFolder={handleToggleFolder}
            onCollapseAll={handleCollapseAll}
            onRetry={() => void foldersQ.refetch()}
            onSessionContextMenu={openSessionContextMenu}
            onFolderContextMenu={openFolderContextMenu}
            onCollapseSidebar={() => setSidebarOpen(false)}
          />
        )}

        <div className="min-w-0">
          <Suspense fallback={<p className="py-16 text-center text-sm text-zinc-500">加载中…</p>}>
            <Outlet context={workspaceCtx} />
          </Suspense>
        </div>
      </div>

      {/* 窄屏抽屉版项目文件夹树 */}
      {mobileDrawerOpen && (
        <div
          className="fixed inset-0 z-40 flex bg-black/60 lg:hidden"
          onClick={(e) => {
            if (e.target === e.currentTarget) setMobileDrawerOpen(false);
          }}
        >
          <div className="h-full w-80 max-w-[85vw] overflow-y-auto bg-zinc-950 p-3 shadow-2xl">
            <div className="mb-2 flex items-center justify-between px-1">
              <span className="text-xs font-medium text-zinc-300">项目文件夹</span>
              <button
                type="button"
                onClick={() => setMobileDrawerOpen(false)}
                className="rounded px-2 py-1 text-xs text-zinc-400 hover:bg-zinc-800 hover:text-zinc-100"
              >
                关闭 ✕
              </button>
            </div>
            <FolderSidebar
              folders={folders}
              folderNames={folderNames}
              total={totalSessions}
              activeFolder={folder}
              activeTranscriptId={activeTranscriptId}
              expandedFolders={expandedFolders}
              repo={repo}
              search={search}
              meName={meName}
              loggedIn={loggedIn}
              scopeState={scopeState}
              scopeSlot={scopeSlot}
              loading={foldersQ.isLoading}
              error={sidebarError}
              onSelectAll={() => {
                setMobileDrawerOpen(false);
                selectFolder(null);
              }}
              onToggleFolder={handleToggleFolder}
              onCollapseAll={handleCollapseAll}
              onRetry={() => void foldersQ.refetch()}
              onSessionContextMenu={openSessionContextMenu}
              onFolderContextMenu={openFolderContextMenu}
              onSelectSession={() => setMobileDrawerOpen(false)}
              className="block w-full"
            />
          </div>
        </div>
      )}

      {/* 右键上下文菜单 */}
      {menuProps && (
        <ContextMenu
          x={menuProps.x}
          y={menuProps.y}
          header={menuProps.header}
          items={menuProps.items}
          onClose={() => setMenuState(null)}
        />
      )}

      {/* 分享与关联任务弹窗（列表、侧栏、详情页统一共用） */}
      <Suspense fallback={null}>
        {shareTarget && (
          <ShareDialog target={shareTarget} onClose={() => setShareTarget(null)} />
        )}
        {linkTarget && (
          <LinkTaskDialog
            transcriptId={linkTarget.id}
            label={linkTarget.label}
            onClose={() => setLinkTarget(null)}
          />
        )}
      </Suspense>
    </div>
  );
}
