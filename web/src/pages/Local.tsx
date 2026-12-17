// /local「本机」：桌面壳里这台设备自己的状态与动作——状态总览、团队仓库对账、hook
// 采集（原精简控制台 console.js 的三块，移植成 React）。数据与动作全部走壳的本机
// 端点（internal/uiconsole），与 CLI 是同一条实现链：hook 动作 = `lumen hooks`、
// 对账动作 = `lumen sync`。服务器网页上没有这些端点，所以顶栏只在壳里给入口，
// 直接打开 /local 时说明清楚（设计 2026-12-05-lumen-desktop-shell-design.md §3）。

import { useEffect, useState } from "react";
import type { FormEvent, ReactNode } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, apiPost, ApiError } from "../api";
import TopNav from "../components/TopNav";
import ConfirmButton from "../components/ConfirmButton";
import { useLoginModal } from "../components/LoginModal";
import {
  AvailableHint,
  ReleaseNotesMarkdown,
  UpdateProgressBar,
} from "../components/UpdateBanner";
import { formatDateTime } from "../lib/format";
import {
  describeUpdateState,
  fetchUpdate,
  formatBytes,
  formatVersionTag,
  pollIntervalMs,
  safeExternalUrl,
  saveUpdateSettings,
  triggerUpdateCheck,
  triggerUpdateRestart,
  UPDATE_QUERY_KEY,
  type UpdateSettings,
  type UpdateSnapshot,
} from "../lib/update";
import {
  inShell,
  rememberServer,
  SHELL_INFO_PATH,
  SHELL_SERVER_PATH,
  type ShellInfo,
} from "../shell";

// ─── 壳的本机端点的应答形状（与 internal/uiconsole 的 JSON 一一对应）──────────

interface SyncResult {
  installed?: string[];
  updated?: string[];
  removed?: string[];
  blocked?: string[];
  failed?: string[];
  skipped?: string;
  /** unix 毫秒；0 = 没有记录 */
  at?: number;
}

interface DeviceStatusInfo {
  ready: boolean;
  id?: string;
  bound: boolean;
  host?: string;
}

interface StatusResponse {
  login: { loggedIn: boolean; username?: string; host?: string };
  watch: { running: boolean };
  sync: { configured: boolean; repo?: string; ref?: string; lastResult: SyncResult | null; ledgerOK: boolean };
  hooks: { installedCount: number };
  teamWebURL: string;
  device?: DeviceStatusInfo;
}

interface ShellServerResponse {
  ok: boolean;
  host: string;
  deviceReady: boolean;
  deviceId?: string;
  message?: string;
}

interface InstallEntry {
  kind: string;
  name: string;
  version: number;
  state: string; // ok | needs_secret | 其它失败态（带 detail）
  detail?: string;
}

interface SyncResponse {
  configured: boolean;
  repo?: string;
  ref?: string;
  lastResult: SyncResult | null;
  entries: InstallEntry[];
}

type HookState = "installed" | "not-installed" | "no-surface" | "error";

interface HookRow {
  id: string;
  name: string;
  homeRel?: string;
  detected: boolean;
  state: HookState;
  note?: string;
  detail?: string;
  installedAt?: number;
}

interface RunResponse {
  ok: true;
  result: SyncResult;
  error?: string;
}

// ─── 小件 ───────────────────────────────────────────────────────────────────

const btn =
  "rounded-md border border-zinc-700 px-2.5 py-1.5 text-sm text-zinc-300 transition-colors hover:border-zinc-500 hover:text-zinc-100 disabled:opacity-50";
const btnPrimary =
  "rounded-md bg-zinc-100 px-2.5 py-1.5 text-sm font-medium text-zinc-900 hover:brightness-110 disabled:opacity-50";
const btnDangerConfirm = "rounded-md border border-red-700 bg-red-950/40 px-2.5 py-1.5 text-sm text-red-300 hover:border-red-500";
const inputCls =
  "w-full rounded-md border border-zinc-700 bg-zinc-950 px-3 py-2 text-sm outline-none focus:border-zinc-500";

const LOCAL_ERROR_CODES: Record<string, string> = {
  already_logged_in: "请先退出当前账号后再修改服务器地址",
  bad_server_address: "服务器地址格式不正确",
};

/** 给人看的失败原因：壳的本机端点在错误码外都附一句人话。 */
function describe(err: unknown): string {
  if (err instanceof ApiError) {
    return err.humanMessage || LOCAL_ERROR_CODES[err.code] || err.describe();
  }
  return err instanceof Error ? err.message : "请求失败";
}

function Card({ title, actions, children }: { title: string; actions?: ReactNode; children: ReactNode }) {
  return (
    <section className="mb-6 rounded-xl border border-zinc-800 bg-zinc-900 p-5">
      <div className="mb-4 flex flex-wrap items-center gap-2">
        <h2 className="text-base font-semibold text-zinc-100">{title}</h2>
        <div className="ml-auto flex flex-wrap items-center gap-2">{actions}</div>
      </div>
      {children}
    </section>
  );
}

function Dot({ ok }: { ok: boolean }) {
  return (
    <span
      aria-hidden
      className={`mr-2 inline-block size-2 rounded-full ${ok ? "bg-emerald-400" : "bg-zinc-600"}`}
    />
  );
}

/** 状态总览的一格：标题 + 一句结论（亮 / 灭的圆点）+ 一行小字说明。 */
function Tile({ label, ok, main, sub }: { label: string; ok: boolean; main: ReactNode; sub?: ReactNode }) {
  return (
    <div className="rounded-lg border border-zinc-800 bg-zinc-950/60 p-4">
      <div className="text-xs text-zinc-500">{label}</div>
      <div className="mt-1.5 text-sm text-zinc-100">
        <Dot ok={ok} />
        {main}
      </div>
      {sub && (
        <div className="mt-1 pl-4 text-xs leading-5 wrap-anywhere text-zinc-500">{sub}</div>
      )}
    </div>
  );
}

function ErrorLine({ msg }: { msg: string | null }) {
  if (!msg) return null;
  return (
    <p className="mb-3 rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-sm text-red-300">
      {msg}
    </p>
  );
}

// ─── 页面 ───────────────────────────────────────────────────────────────────

export default function Local() {
  if (!inShell) return <NotInShell />;
  return (
    <div className="mx-auto max-w-4xl px-4 py-6">
      <TopNav />
      <StatusSection />
      <UpdateSection />
      <SyncSection />
      <HooksSection />
    </div>
  );
}

// 服务器网页上没有壳的本机端点：说明清楚这一页是什么、去哪里用。
function NotInShell() {
  return (
    <div className="mx-auto max-w-4xl px-4 py-6">
      <TopNav />
      <div className="rounded-xl border border-zinc-800 bg-zinc-900 p-6">
        <h1 className="mb-2 text-base font-semibold text-zinc-100">本机</h1>
        <p className="text-sm leading-6 text-zinc-400">
          「本机」显示与操作的是<strong className="font-medium text-zinc-200">你这台设备</strong>
          上的登录态、会话采集、团队仓库对账和 hook 采集。这些端点由桌面客户端在本机提供，服务器上没有，
          所以这一页只在桌面客户端里可用。
        </p>
        <p className="mt-3 text-sm leading-6 text-zinc-400">
          在终端运行 <code className="rounded bg-zinc-950 px-1.5 py-0.5 text-zinc-300">lumen ui</code>
          ，或从开始菜单 / 托盘打开 lumen。同样的动作也有命令行：
          <code className="ml-1.5 rounded bg-zinc-950 px-1.5 py-0.5 text-zinc-300">lumen status</code>
          <code className="ml-1.5 rounded bg-zinc-950 px-1.5 py-0.5 text-zinc-300">lumen sync</code>
          <code className="ml-1.5 rounded bg-zinc-950 px-1.5 py-0.5 text-zinc-300">lumen hooks</code>。
        </p>
      </div>
    </div>
  );
}

// ─── 状态总览 ───────────────────────────────────────────────────────────────

function StatusSection() {
  const queryClient = useQueryClient();
  const { openLoginModal } = useLoginModal();
  const [err, setErr] = useState<string | null>(null);
  const [serverInput, setServerInput] = useState("");
  const [serverDirty, setServerDirty] = useState(false);
  const [serverErr, setServerErr] = useState<string | null>(null);
  const [serverNotice, setServerNotice] = useState<string | null>(null);

  const q = useQuery({
    queryKey: ["local", "status"],
    queryFn: () => api<StatusResponse>("/api/status"),
    refetchInterval: 10_000, // watcher 起停、登录态变化不必手动刷新
    retry: false,
  });
  const shellQ = useQuery({
    queryKey: ["shell"],
    queryFn: () => api<ShellInfo>(SHELL_INFO_PATH),
    retry: false,
    staleTime: 30_000,
  });
  const s = q.data;
  const currentHost =
    s?.login.host || s?.device?.host || s?.teamWebURL || shellQ.data?.host || "";

  useEffect(() => {
    if (serverDirty) return;
    const nextHost = currentHost || shellQ.data?.defaultHost || "";
    if (nextHost) setServerInput(nextHost);
  }, [currentHost, shellQ.data?.defaultHost, serverDirty]);

  const saveServerMut = useMutation({
    mutationFn: (host: string) =>
      apiPost<ShellServerResponse>(SHELL_SERVER_PATH, { host }),
    onMutate: () => {
      setServerErr(null);
      setServerNotice(null);
    },
    onSuccess: (res) => {
      rememberServer(res.host);
      setServerInput(res.host);
      setServerDirty(false);
      setServerNotice(
        res.message ||
          (res.deviceReady
            ? "服务器地址已保存，本机设备已就绪并开始采集"
            : "服务器地址已保存，后台将持续尝试连接注册"),
      );
      void queryClient.invalidateQueries();
    },
    onError: (e) => {
      setServerErr(describe(e));
      if (e instanceof ApiError && e.code === "already_logged_in") {
        void queryClient.invalidateQueries({ queryKey: ["local", "status"] });
        void queryClient.invalidateQueries({ queryKey: ["me"] });
      }
    },
  });

  function onSaveServer(e: FormEvent) {
    e.preventDefault();
    const host = serverInput.trim();
    if (!host) {
      setServerErr("请填写服务器地址");
      return;
    }
    saveServerMut.mutate(host);
  }

  async function openTeamWeb() {
    setErr(null);
    try {
      const res = await api<{ url?: string }>("/api/open-team-web");
      if (!res.url) {
        setErr("尚未配置服务器地址：没有可打开的团队网页");
        return;
      }
      // 同一台服务器的网页版：需要复制链接、在浏览器里看时用的出口。
      window.open(res.url, "_blank", "noopener,noreferrer");
    } catch (e) {
      setErr(describe(e));
    }
  }

  const loggedIn = !!s?.login.loggedIn;
  const dev = s?.device;

  return (
    <Card
      title="状态总览"
      actions={
        <>
          {s && !loggedIn && (
            <button type="button" className={btnPrimary} onClick={openLoginModal}>
              登录绑定账号
            </button>
          )}
          <button type="button" className={btn} onClick={() => void q.refetch()}>
            刷新
          </button>
          <button type="button" className={btn} onClick={openTeamWeb}>
            打开团队网页
          </button>
        </>
      }
    >
      <ErrorLine msg={err ?? (q.isError ? describe(q.error) : null)} />
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
        <Tile
          label="账号绑定"
          ok={loggedIn}
          main={
            loggedIn ? (
              <span title={s?.login.host}>
                {s?.login.username}
                {s?.login.host && (
                  <span className="ml-2 text-xs font-normal text-zinc-500">{s.login.host}</span>
                )}
              </span>
            ) : (
              "未登录（设备独立采集）"
            )
          }
          sub={
            loggedIn
              ? "已绑定本机设备，后台采集的会话自动归属到你的账号"
              : "登录账号后将绑定本机设备，并把未绑定期间采集的会话归属到你的账号"
          }
        />
        <Tile
          label="本机设备"
          ok={!!dev?.ready}
          main={
            dev?.ready
              ? dev.bound
                ? "已注册 · 已绑定用户"
                : "已注册 · 未绑定用户"
              : currentHost
                ? "等待连接服务器"
                : "尚未配置服务器地址"
          }
          sub={
            <>
              {dev?.id ? (
                <span className="font-mono">ID: {dev.id}</span>
              ) : (
                <span>{currentHost ? "后台采集会自动完成设备注册" : "请先在下方配置服务器地址"}</span>
              )}
              {currentHost && <span className="ml-2">· {currentHost}</span>}
            </>
          }
        />
        <Tile
          label="会话采集"
          ok={!!s?.watch.running}
          main={s?.watch.running ? "watcher 运行中" : "watcher 未运行"}
          sub={
            s?.watch.running
              ? "后台持续采集本机 agent 会话并上传（无需登录即可采集）"
              : "lumen watch 或 lumen install（开机自启）"
          }
        />
        <Tile
          label="团队仓库对账"
          ok={!!s?.sync.configured}
          main={
            s?.sync.configured ? (
              <span className="break-all">{s.sync.repo}</span>
            ) : (
              "未配置"
            )
          }
          sub={
            s?.sync.configured
              ? `分支 ${s.sync.ref || "main"}${s.sync.ledgerOK ? "" : " · 安装记账不可用，对账停用"}`
              : "在下方配置团队仓库"
          }
        />
        <Tile
          label="hook 采集"
          ok={(s?.hooks.installedCount ?? 0) > 0}
          main={
            (s?.hooks.installedCount ?? 0) > 0
              ? `已装 ${s?.hooks.installedCount} 个工具`
              : "未装任何工具"
          }
          sub="watcher 之上的加法来源；在下方逐个安装 / 卸载"
        />
      </div>

      {/* 服务器地址设置：未登录时可直接保存并立即开始设备采集；已登录时提示先退出 */}
      <div className="mt-4 rounded-lg border border-zinc-800 bg-zinc-950/60 p-4">
        <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
          <label htmlFor="local-server-host" className="text-xs font-medium text-zinc-300">
            服务器地址
          </label>
          {loggedIn && (
            <span className="text-xs text-amber-400">
              如需修改服务器地址请先退出当前账号
            </span>
          )}
        </div>
        <form onSubmit={onSaveServer} className="flex flex-wrap items-center gap-2">
          <input
            id="local-server-host"
            type="text"
            inputMode="url"
            spellCheck={false}
            disabled={loggedIn || saveServerMut.isPending}
            value={serverInput}
            onChange={(e) => {
              setServerDirty(true);
              setServerErr(null);
              setServerNotice(null);
              setServerInput(e.target.value);
            }}
            placeholder={shellQ.data?.defaultHost || "https://lumen.example.com"}
            className="min-w-56 flex-1 rounded-md border border-zinc-700 bg-zinc-950 px-3 py-1.5 text-sm text-zinc-100 outline-none focus:border-zinc-500 disabled:cursor-not-allowed disabled:opacity-60"
          />
          <button
            type="submit"
            disabled={loggedIn || saveServerMut.isPending}
            className={btnPrimary}
          >
            {saveServerMut.isPending ? "保存中…" : "保存服务器地址"}
          </button>
        </form>
        {serverErr && (
          <p className="mt-2 rounded-md border border-red-900 bg-red-950/50 px-3 py-1.5 text-xs text-red-300">
            {serverErr}
          </p>
        )}
        {serverNotice && (
          <p className="mt-2 rounded-md border border-emerald-800 bg-emerald-950/40 px-3 py-1.5 text-xs text-emerald-300">
            {serverNotice}
          </p>
        )}
      </div>
    </Card>
  );
}

// ─── 版本与更新 ─────────────────────────────────────────────────────────────

const UPDATE_EVERY_OPTIONS = [
  { value: 30, label: "30 分钟" },
  { value: 60, label: "1 小时" },
  { value: 360, label: "6 小时" },
  { value: 1440, label: "24 小时" },
];

function updateBadgeClass(u: UpdateSnapshot): string {
  if (u.restarting || u.state === "ready" || u.state === "latest") {
    return "border-emerald-800 bg-emerald-950/50 text-emerald-300";
  }
  if (u.state === "checking" || u.state === "downloading") {
    return "border-sky-800 bg-sky-950/50 text-sky-300";
  }
  if (u.state === "found" || u.state === "available") {
    return "border-amber-800 bg-amber-950/50 text-amber-300";
  }
  if (u.state === "blocked" || u.state === "error") {
    return "border-red-800 bg-red-950/50 text-red-300";
  }
  return "border-zinc-700 bg-zinc-950/60 text-zinc-400";
}

function UpdateSection() {
  const queryClient = useQueryClient();
  const [actionErr, setActionErr] = useState<string | null>(null);
  const [restartStarted, setRestartStarted] = useState(false);
  const [notesOpen, setNotesOpen] = useState(false);

  // 更新设置折叠表单（脏标记保护，防止 60s 轮询覆盖用户正在输入的内容）
  const [settingsOpen, setSettingsOpen] = useState(false);
  const [settingsDirty, setSettingsDirty] = useState(false);
  const [form, setForm] = useState<UpdateSettings>({
    autoCheck: true,
    autoDownload: true,
    everyMinutes: 360,
    mirror: "",
    proxy: "",
  });
  const [settingsErr, setSettingsErr] = useState<string | null>(null);
  const [settingsSaved, setSettingsSaved] = useState(false);

  const restartMut = useMutation({
    mutationFn: () => triggerUpdateRestart(),
    onMutate: () => setActionErr(null),
    onSuccess: () => {
      setRestartStarted(true);
      void queryClient.invalidateQueries({ queryKey: UPDATE_QUERY_KEY });
    },
    onError: (e) => {
      setRestartStarted(false);
      setActionErr(describe(e));
      void queryClient.invalidateQueries({ queryKey: UPDATE_QUERY_KEY });
    },
  });

  const q = useQuery({
    queryKey: UPDATE_QUERY_KEY,
    queryFn: fetchUpdate,
    refetchInterval: (query) =>
      pollIntervalMs(
        query.state.data?.state,
        query.state.data?.restarting || restartMut.isPending || restartStarted,
      ),
    retry: false,
  });

  const u = q.data;

  // 快照不再处于 ready 且后端未在重启时，复位局部重启态，避免异常场景下一直锁死按钮。
  useEffect(() => {
    if (restartStarted && !restartMut.isPending && u && u.state !== "ready" && !u.restarting) {
      setRestartStarted(false);
    }
  }, [restartStarted, restartMut.isPending, u]);

  // 未编辑状态下，按 5 个原始配置字段同步表单初值（不受无关快照轮询字段影响）。
  const sAutoCheck = u?.settings.autoCheck;
  const sAutoDownload = u?.settings.autoDownload;
  const sEveryMinutes = u?.settings.everyMinutes;
  const sMirror = u?.settings.mirror;
  const sProxy = u?.settings.proxy;

  useEffect(() => {
    if (sAutoCheck === undefined || settingsDirty) return;
    setForm({
      autoCheck: sAutoCheck,
      autoDownload: sAutoDownload ?? true,
      everyMinutes: sEveryMinutes ?? 360,
      mirror: sMirror ?? "",
      proxy: sProxy ?? "",
    });
  }, [sAutoCheck, sAutoDownload, sEveryMinutes, sMirror, sProxy, settingsDirty]);

  const checkMut = useMutation({
    mutationFn: (opts?: { download?: boolean; direct?: boolean }) => triggerUpdateCheck(opts),
    onMutate: () => setActionErr(null),
    onSuccess: (snap) => {
      queryClient.setQueryData(UPDATE_QUERY_KEY, snap);
      void queryClient.invalidateQueries({ queryKey: UPDATE_QUERY_KEY });
    },
    onError: (e) => setActionErr(describe(e)),
  });

  const saveSettingsMut = useMutation({
    mutationFn: (next: UpdateSettings) => saveUpdateSettings(next),
    onMutate: () => {
      setSettingsErr(null);
      setSettingsSaved(false);
    },
    onSuccess: (snap) => {
      queryClient.setQueryData(UPDATE_QUERY_KEY, snap);
      void queryClient.invalidateQueries({ queryKey: UPDATE_QUERY_KEY });
      setForm({
        autoCheck: snap.settings.autoCheck,
        autoDownload: snap.settings.autoDownload,
        everyMinutes: snap.settings.everyMinutes,
        mirror: snap.settings.mirror,
        proxy: snap.settings.proxy,
      });
      setSettingsDirty(false);
      setSettingsSaved(true);
    },
    onError: (e) => setSettingsErr(describe(e)),
  });

  const isRestarting = restartMut.isPending || restartStarted || !!u?.restarting;

  function onRestart() {
    if (isRestarting) return;
    restartMut.mutate();
  }

  function toggleSettings() {
    const next = !settingsOpen;
    setSettingsErr(null);
    setSettingsSaved(false);
    setSettingsOpen(next);
    setSettingsDirty(false);
    if (next && u) {
      setForm({
        autoCheck: u.settings.autoCheck,
        autoDownload: u.settings.autoDownload,
        everyMinutes: u.settings.everyMinutes,
        mirror: u.settings.mirror,
        proxy: u.settings.proxy,
      });
    }
  }

  function updateFormField<K extends keyof UpdateSettings>(key: K, value: UpdateSettings[K]) {
    setSettingsDirty(true);
    setSettingsSaved(false);
    setSettingsErr(null);
    setForm((prev) => ({ ...prev, [key]: value }));
  }

  function onSubmitSettings(e: FormEvent) {
    e.preventDefault();
    saveSettingsMut.mutate({
      autoCheck: form.autoCheck,
      autoDownload: form.autoDownload,
      everyMinutes: form.everyMinutes,
      mirror: form.mirror.trim(),
      proxy: form.proxy.trim(),
    });
  }

  const checkDisabled =
    checkMut.isPending ||
    isRestarting ||
    u?.state === "checking" ||
    u?.state === "downloading";

  const currentTag = formatVersionTag(u?.current);
  const latestTag = formatVersionTag(u?.latest);
  const releaseUrl = safeExternalUrl(u?.url);
  const stateShownErr =
    u?.state === "blocked" ? u.blocked?.error || u.error : u?.error;
  const topErr =
    actionErr && actionErr !== stateShownErr
      ? actionErr
      : !actionErr && q.isError
        ? describe(q.error)
        : null;

  return (
    <Card
      title="版本与更新"
      actions={
        <>
          {u && (
            <span className="font-mono text-xs text-zinc-400">
              {currentTag || "未知"}
              {u.commit ? ` (${u.commit})` : ""}
            </span>
          )}
          {u && (
            <span className={`rounded-full border px-2.5 py-0.5 text-xs ${updateBadgeClass(u)}`}>
              {describeUpdateState(u)}
            </span>
          )}
          <button
            type="button"
            className={btn}
            disabled={checkDisabled}
            onClick={() => checkMut.mutate(undefined)}
          >
            {u?.state === "checking" || checkMut.isPending ? "检查中…" : "检查更新"}
          </button>
        </>
      }
    >
      <ErrorLine msg={topErr} />

      {/* 状态说明、最新版本与上次检查时间 */}
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-sm text-zinc-300">
        {!u ? (
          q.isPending ? (
            <span className="text-xs text-zinc-500">正在读取版本信息…</span>
          ) : null
        ) : (
          <>
            <span>
              {u.state === "ready" && u.replacedExternally
                ? "磁盘程序已由外部更新，重启客户端即可生效。"
                : u.state === "ready" && latestTag
                  ? `新版本 ${latestTag} 已下载并校验通过，重启客户端即可生效。`
                  : u.state === "found" && latestTag
                    ? `发现新版本 ${latestTag}，点击下方按钮开始下载。`
                    : u.state === "latest"
                      ? "当前已是最新版本。"
                      : u.state === "checking"
                        ? "正在向 GitHub 查询最新版本…"
                        : u.state === "downloading" && latestTag
                          ? `正在下载新版本 ${latestTag}…`
                          : u.state === "idle"
                            ? "点击右上角「检查更新」查看是否有新版本。"
                            : describeUpdateState(u)}
            </span>
            {latestTag && latestTag !== currentTag && (
              <span className="text-xs text-zinc-400">
                最新版本：<span className="font-mono text-emerald-300">{latestTag}</span>
              </span>
            )}
            <span className="text-xs text-zinc-500">
              {u.checkedAt ? `上次检查：${formatDateTime(u.checkedAt)}` : "尚未检查过更新"}
            </span>
          </>
        )}
      </div>

      {/* available 原因说明（source / not-writable） */}
      {u?.state === "available" && (
        <div className="mt-3">
          <AvailableHint stuck={u.stuck} stuckDir={u.stuckDir} />
        </div>
      )}

      {/* blocked 详细原因（含 Smart App Control 提示） */}
      {u?.state === "blocked" && (
        <div className="mt-3 rounded-lg border border-red-900 bg-red-950/50 px-3 py-2.5 text-xs leading-5 text-red-300">
          <div className="font-medium">
            新版本{u.blocked?.version ? ` ${formatVersionTag(u.blocked.version)} ` : " "}启动被阻止，已保留当前版本
          </div>
          {(u.blocked?.error || u.error) && (
            <div className="mt-1 break-words text-red-300/90">
              原因：{u.blocked?.error || u.error}
            </div>
          )}
          <div className="mt-1.5 text-zinc-300">
            提示：在 Windows 上这通常与 <strong className="font-medium text-zinc-100">Smart App Control</strong>{" "}
            或系统应用控制策略拦截未签名可执行文件有关。后台自动检查将不再重复下载该版本；如需升级，请前往 GitHub 发布页手动下载运行。
          </div>
        </div>
      )}

      {/* 下载中进度条 */}
      {u?.state === "downloading" && (
        <div className="mt-3">
          <UpdateProgressBar
            done={u.done}
            total={u.total}
            step={u.step}
            speed={u.speed}
          />
        </div>
      )}

      {/* 错误提示与重试动作 */}
      {u && u.state !== "blocked" && u.error && (
        <div className="mt-3 rounded-md border border-red-900 bg-red-950/50 px-3 py-2.5 text-sm text-red-300">
          <p className="break-words">{u.error}</p>
          {(u.retry || u.mirror) && (
            <div className="mt-2.5 flex flex-wrap items-center gap-2">
              {u.retry && (
                <button
                  type="button"
                  className={btn}
                  disabled={checkMut.isPending}
                  onClick={() => checkMut.mutate({ download: true })}
                >
                  重试
                </button>
              )}
              {u.mirror && (
                <button
                  type="button"
                  className={btn}
                  disabled={checkMut.isPending}
                  onClick={() => checkMut.mutate({ download: true, direct: true })}
                >
                  改直连 GitHub 重试
                </button>
              )}
            </div>
          )}
        </div>
      )}

      {/* 重启提示 */}
      {restartStarted && (
        <div className="mt-3 rounded-md border border-emerald-800 bg-emerald-950/40 px-3 py-2 text-sm text-emerald-300">
          正在重启，请稍候…
        </div>
      )}

      {/* 主行动按钮栏 */}
      {u && (u.state === "ready" || u.state === "found" || releaseUrl || u.notes) && (
        <div className="mt-4 flex flex-wrap items-center gap-2">
          {u.state === "ready" && (
            <button
              type="button"
              disabled={isRestarting}
              onClick={onRestart}
              className="rounded-md border border-emerald-700 bg-emerald-950/60 px-3 py-1.5 text-sm font-medium text-emerald-300 transition-colors hover:border-emerald-400 disabled:opacity-50"
            >
              {isRestarting ? "正在重启，请稍候…" : "立即重启更新"}
            </button>
          )}
          {u.state === "found" && (
            <button
              type="button"
              className={btnPrimary}
              disabled={checkMut.isPending || isRestarting}
              onClick={() => checkMut.mutate({ download: true })}
            >
              {checkMut.isPending
                ? "正在启动下载…"
                : u.size > 0
                  ? `下载更新（${formatBytes(u.size)}）`
                  : "下载更新"}
            </button>
          )}
          {releaseUrl && (
            <a
              href={releaseUrl}
              target="_blank"
              rel="noopener noreferrer"
              className={btn}
            >
              GitHub 发布页 ↗
            </a>
          )}
          {u.notes && (
            <button
              type="button"
              className={btn}
              aria-expanded={notesOpen}
              onClick={() => setNotesOpen((v) => !v)}
            >
              {notesOpen ? "收起更新说明" : "查看更新说明"}
            </button>
          )}
        </div>
      )}

      {/* 可展开/收起的更新说明 */}
      {u?.notes && notesOpen && (
        <div className="mt-3 max-h-80 overflow-y-auto rounded-lg border border-zinc-800 bg-zinc-950/60 p-3">
          <ReleaseNotesMarkdown notes={u.notes} />
        </div>
      )}

      {/* 底部可折叠更新设置 */}
      <div className="mt-5 border-t border-zinc-800/80 pt-3">
        <button
          type="button"
          aria-expanded={settingsOpen}
          onClick={toggleSettings}
          className="text-xs font-medium text-zinc-400 transition-colors hover:text-zinc-200"
        >
          {settingsOpen ? "▾ 收起更新设置" : "▸ 更新设置"}
        </button>

        {settingsOpen && (
          <form onSubmit={onSubmitSettings} className="mt-3 space-y-3 rounded-lg border border-zinc-800 bg-zinc-950/50 p-4">
            {settingsErr && (
              <p className="rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-xs text-red-300">
                {settingsErr}
              </p>
            )}
            {settingsSaved && (
              <p className="rounded-md border border-emerald-800 bg-emerald-950/40 px-3 py-2 text-xs text-emerald-300">
                更新设置已保存
              </p>
            )}

            <div className="flex flex-wrap gap-x-6 gap-y-2 text-sm text-zinc-300">
              <label className="inline-flex cursor-pointer items-center gap-2">
                <input
                  type="checkbox"
                  checked={form.autoCheck}
                  onChange={(e) => updateFormField("autoCheck", e.target.checked)}
                  className="size-4 rounded border-zinc-700 bg-zinc-950 accent-emerald-500"
                />
                <span>自动检查更新</span>
              </label>
              <label className="inline-flex cursor-pointer items-center gap-2">
                <input
                  type="checkbox"
                  checked={form.autoDownload}
                  onChange={(e) => updateFormField("autoDownload", e.target.checked)}
                  className="size-4 rounded border-zinc-700 bg-zinc-950 accent-emerald-500"
                />
                <span>发现后自动下载</span>
              </label>
            </div>

            <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
              <div>
                <label htmlFor="update-every" className="mb-1 block text-xs text-zinc-400">
                  检查周期
                </label>
                <select
                  id="update-every"
                  value={form.everyMinutes}
                  onChange={(e) => updateFormField("everyMinutes", Number(e.target.value))}
                  className={inputCls}
                >
                  {UPDATE_EVERY_OPTIONS.map((opt) => (
                    <option key={opt.value} value={opt.value}>
                      {opt.label}
                    </option>
                  ))}
                </select>
              </div>
              <div>
                <label htmlFor="update-mirror" className="mb-1 block text-xs text-zinc-400">
                  GitHub 镜像前缀
                </label>
                <input
                  id="update-mirror"
                  value={form.mirror}
                  onChange={(e) => updateFormField("mirror", e.target.value)}
                  placeholder="https://ghfast.top/"
                  spellCheck={false}
                  className={inputCls}
                />
              </div>
              <div>
                <label htmlFor="update-proxy" className="mb-1 block text-xs text-zinc-400">
                  更新代理
                </label>
                <input
                  id="update-proxy"
                  value={form.proxy}
                  onChange={(e) => updateFormField("proxy", e.target.value)}
                  placeholder="http://127.0.0.1:7890 或 direct"
                  spellCheck={false}
                  className={inputCls}
                />
              </div>
            </div>

            <div className="flex items-center justify-end gap-2">
              <button
                type="submit"
                className={btnPrimary}
                disabled={saveSettingsMut.isPending}
              >
                {saveSettingsMut.isPending ? "保存中…" : "保存设置"}
              </button>
            </div>
          </form>
        )}
      </div>
    </Card>
  );
}

// ─── 团队仓库对账 ───────────────────────────────────────────────────────────

const RESULT_BUCKETS: { key: keyof Pick<SyncResult, "installed" | "updated" | "removed" | "blocked" | "failed">; label: string; cls: string }[] = [
  { key: "installed", label: "新增", cls: "text-emerald-300" },
  { key: "updated", label: "更新", cls: "text-sky-300" },
  { key: "removed", label: "移除", cls: "text-zinc-400" },
  { key: "blocked", label: "阻止", cls: "text-amber-300" },
  { key: "failed", label: "失败", cls: "text-red-300" },
];

function SyncResultView({ result }: { result: SyncResult | null | undefined }) {
  if (!result) return <p className="text-sm text-zinc-500">还没有对账记录。</p>;
  const lines: ReactNode[] = [];
  for (const b of RESULT_BUCKETS) {
    const names = result[b.key];
    if (!names?.length) continue;
    lines.push(
      <p key={b.key} className="leading-6">
        <span className={b.cls}>{b.label}：</span>
        {names.join("，")}
      </p>,
    );
  }
  return (
    <div className="text-sm text-zinc-300">
      <p className="text-zinc-500">最近一轮{result.at ? `（${formatDateTime(result.at)}）` : ""}：</p>
      {result.skipped ? (
        <p className="leading-6 text-amber-300">本轮跳过：{result.skipped}</p>
      ) : lines.length ? (
        lines
      ) : (
        <p className="leading-6">已是最新。</p>
      )}
    </div>
  );
}

function SyncSection() {
  const queryClient = useQueryClient();
  const [repo, setRepo] = useState("");
  const [ref, setRef] = useState("");
  const [err, setErr] = useState<string | null>(null);
  const q = useQuery({
    queryKey: ["local", "sync"],
    queryFn: () => api<SyncResponse>("/api/sync"),
    retry: false,
  });
  // 表单初值取当前配置；之后每次重新取数（动作之后）都回到已保存的值。
  useEffect(() => {
    if (!q.data) return;
    setRepo(q.data.repo ?? "");
    setRef(q.data.ref ?? "");
  }, [q.data]);

  const refresh = () => void queryClient.invalidateQueries({ queryKey: ["local"] });
  const run = useMutation({
    mutationFn: (body: { repo: string; ref: string } | undefined) =>
      apiPost<RunResponse>(body ? "/api/sync/config" : "/api/sync/run", body ?? {}),
    onSuccess: (res) => {
      setErr(res.error ?? null);
      refresh();
    },
    onError: (e) => setErr(describe(e)),
  });

  async function turnOff() {
    setErr(null);
    try {
      const res = await apiPost<{ ok: true; removed: string[]; failed: { name: string; error: string }[] }>(
        "/api/sync/off",
        {},
      );
      const parts: string[] = [];
      if (res.removed?.length) parts.push("已卸载：" + res.removed.join("，"));
      if (res.failed?.length) {
        parts.push("卸载失败：" + res.failed.map((f) => `${f.name}（${f.error}）`).join("，"));
      }
      setErr(parts.length ? parts.join("；") : "没有 git 来源的安装。对账已关闭。");
      refresh();
    } catch (e) {
      setErr(describe(e));
    }
  }

  function onSave(e: FormEvent) {
    e.preventDefault();
    if (!repo.trim()) {
      setErr("仓库地址不能为空");
      return;
    }
    setErr(null);
    run.mutate({ repo: repo.trim(), ref: ref.trim() });
  }

  const s = q.data;

  return (
    <Card
      title="团队仓库对账"
      actions={
        <>
          <button type="button" className={btn} onClick={() => void q.refetch()} disabled={q.isFetching}>
            刷新
          </button>
          <button
            type="button"
            className={btnPrimary}
            disabled={!s?.configured || run.isPending}
            title={s?.configured ? "拉取团队仓库，把 skill / MCP 落到本机（等同 lumen sync）" : "先在下方保存仓库配置"}
            onClick={() => run.mutate(undefined)}
          >
            {run.isPending ? "对账中…" : "立即对账"}
          </button>
          {s?.configured && (
            <ConfirmButton
              onConfirm={() => void turnOff()}
              confirmLabel="确认关闭并卸载？"
              confirmClassName={btnDangerConfirm}
              className={btn}
              title="清掉配置，并把本机全部 git 来源的安装（skills 链接、MCP 条目）卸载（等同 lumen sync off）"
            >
              关闭并卸载
            </ConfirmButton>
          )}
        </>
      }
    >
      <ErrorLine msg={err ?? (q.isError ? describe(q.error) : null)} />
      <SyncResultView result={s?.lastResult} />

      <form onSubmit={onSave} className="mt-4 flex flex-wrap items-end gap-2">
        <div className="min-w-64 flex-1">
          <label htmlFor="sync-repo" className="mb-1 block text-sm text-zinc-400">
            团队仓库地址
          </label>
          <input
            id="sync-repo"
            value={repo}
            onChange={(e) => setRepo(e.target.value)}
            placeholder="https://github.com/<团队>/<团队资源仓库>.git"
            spellCheck={false}
            className={inputCls}
          />
        </div>
        <div className="w-32">
          <label htmlFor="sync-ref" className="mb-1 block text-sm text-zinc-400">
            分支
          </label>
          <input
            id="sync-ref"
            value={ref}
            onChange={(e) => setRef(e.target.value)}
            placeholder="main"
            spellCheck={false}
            className={inputCls}
          />
        </div>
        <button type="submit" className={btnPrimary} disabled={run.isPending}>
          {run.isPending ? "对账中…" : "保存并立即对账"}
        </button>
      </form>
      <p className="mt-2 text-xs leading-5 text-zinc-600">
        保存后守护进程每 60 秒拉取一次：skill 装进各 agent 目录、MCP 定义写进各家配置；仓库里删掉的下一轮自动卸载。
        密钥槽用 <code>LUMEN_SECRET_&lt;槽名&gt;</code> 环境变量或 <code>lumen secret set</code> 录入。
      </p>

      <h3 className="mb-2 mt-6 text-sm font-medium text-zinc-300">git 来源的安装</h3>
      {!s || s.entries.length === 0 ? (
        <p className="text-sm text-zinc-500">
          {s?.lastResult?.skipped === "安装记账不可用" ? "安装记账不可用（state.db 打不开）。" : "没有 git 来源的安装。"}
        </p>
      ) : (
        <div className="overflow-x-auto">
          <table className="w-full text-left text-sm">
            <thead>
              <tr className="border-b border-zinc-800 text-xs text-zinc-500">
                <th className="py-1.5 pr-4 font-medium">类型</th>
                <th className="py-1.5 pr-4 font-medium">名称</th>
                <th className="py-1.5 pr-4 font-medium">版本</th>
                <th className="py-1.5 font-medium">状态</th>
              </tr>
            </thead>
            <tbody>
              {s.entries.map((e) => (
                <tr key={`${e.kind}/${e.name}`} className="border-b border-zinc-800/60 last:border-0">
                  <td className="py-1.5 pr-4 text-zinc-400">{e.kind}</td>
                  <td className="py-1.5 pr-4 text-zinc-200">{e.name}</td>
                  <td className="py-1.5 pr-4 text-zinc-400">v{e.version}</td>
                  <td className="py-1.5">
                    <span
                      className={
                        e.state === "ok"
                          ? "text-emerald-300"
                          : e.state === "needs_secret" || e.state === "partial"
                            ? "text-amber-300"
                            : "text-red-300"
                      }
                    >
                      {e.state === "ok"
                        ? "已安装"
                        : e.state === "needs_secret"
                          ? `缺密钥：${e.detail || "?"}（录入后下一轮自动装）`
                          : e.state === "partial"
                            ? `部分安装${e.detail ? `：${e.detail}` : ""}`
                            : `${e.state}${e.detail ? `：${e.detail}` : ""}`}
                    </span>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </Card>
  );
}

// ─── hook 采集 ──────────────────────────────────────────────────────────────

const HOOK_STATE: Record<HookState, { text: string; cls: string }> = {
  installed: { text: "已装", cls: "text-emerald-300" },
  "not-installed": { text: "未安装", cls: "text-zinc-400" },
  "no-surface": { text: "无 hook 面", cls: "text-zinc-600" },
  error: { text: "状态读取失败", cls: "text-red-300" },
};

function HooksSection() {
  const queryClient = useQueryClient();
  const [err, setErr] = useState<string | null>(null);
  const [busyTool, setBusyTool] = useState<string | null>(null); // 正在装 / 卸的 id；" * " 表示批量
  const q = useQuery({
    queryKey: ["local", "hooks"],
    queryFn: () => api<{ tools: HookRow[] }>("/api/hooks"),
    retry: false,
  });
  const rows = q.data?.tools ?? [];

  const refresh = () => void queryClient.invalidateQueries({ queryKey: ["local"] });

  async function installOne(row: HookRow) {
    try {
      const res = await apiPost<{ needsTrust?: boolean; message?: string }>("/api/hooks/install", { tool: row.id });
      if (res.needsTrust) setErr(res.message ?? "注意：这个工具只运行已信任的 hook，请在它里面重新信任这些条目");
      return true;
    } catch (e) {
      setErr(`${row.name}：${describe(e)}`);
      return false;
    }
  }

  async function removeOne(row: HookRow) {
    try {
      await apiPost("/api/hooks/remove", { tool: row.id });
      return true;
    } catch (e) {
      setErr(`${row.name}：${describe(e)}`);
      return false;
    }
  }

  async function installAll() {
    const targets = rows.filter((r) => r.detected && r.state === "not-installed");
    if (!targets.length) {
      setErr("没有「已检测且未安装」的工具。");
      return;
    }
    setErr(null);
    setBusyTool("*");
    try {
      const failed: string[] = [];
      for (const row of targets) {
        if (!(await installOne(row))) failed.push(row.name);
      }
      if (failed.length) setErr(`部分失败：${failed.join("，")}`);
      refresh();
    } finally {
      setBusyTool(null);
    }
  }

  async function act(row: HookRow, kind: "install" | "remove") {
    setErr(null);
    setBusyTool(row.id);
    try {
      if (kind === "install") await installOne(row);
      else await removeOne(row);
      refresh();
    } finally {
      setBusyTool(null);
    }
  }

  const detectedNotInstalled = rows.filter((r) => r.detected && r.state === "not-installed").length;

  return (
    <Card
      title="hook 采集"
      actions={
        <>
          <button type="button" className={btn} onClick={() => void q.refetch()} disabled={q.isFetching}>
            刷新
          </button>
          <button
            type="button"
            className={btnPrimary}
            disabled={busyTool !== null || detectedNotInstalled === 0}
            title={
              detectedNotInstalled === 0
                ? "没有「已检测且未安装」的工具"
                : "给本机找得到家目录、还没装的工具各写入 lumen 的 hook 条目"
            }
            onClick={() => void installAll()}
          >
            {busyTool === "*" ? "安装中…" : `给 ${detectedNotInstalled} 个已检测工具安装`}
          </button>
        </>
      }
    >
      <ErrorLine msg={err ?? (q.isError ? describe(q.error) : null)} />
      <p className="mb-3 text-xs leading-5 text-zinc-600">
        安装 = 把 lumen 的接收器写进该工具的 hook 配置（只动 lumen 自己的条目，可随时卸载回滚）；Codex 只运行已信任的
        hook，装完要在它里面重新信任。
      </p>
      <ul className="divide-y divide-zinc-800/60">
        {rows.map((row) => {
          const st = HOOK_STATE[row.state];
          const noSurface = row.state === "no-surface";
          const working = busyTool !== null;
          return (
            <li key={row.id} className={`flex flex-wrap items-center gap-x-3 gap-y-1 py-2.5 ${noSurface ? "opacity-50" : ""}`}>
              <span className="min-w-40">
                <span className="text-sm text-zinc-100">{row.name}</span>
                <span className="ml-2 text-xs text-zinc-600">{row.id}</span>
              </span>
              {!noSurface && (
                <span
                  title={row.detected ? "本机找到了它的家目录" : "本机没有它的家目录（lumen 绝不替未装的工具创建目录）"}
                  className={`text-xs ${row.detected ? "text-emerald-300" : "text-zinc-500"}`}
                >
                  {row.detected ? "已检测" : "未检测"}
                </span>
              )}
              <span className={`text-xs ${st.cls}`} title={row.detail || row.note}>
                {st.text}
              </span>
              <span className="min-w-0 flex-1 truncate text-xs text-zinc-500" title={row.detail || row.note}>
                {row.detail || row.note}
              </span>
              {!noSurface && (
                <span className="flex items-center gap-2">
                  {row.state === "installed" ? (
                    <ConfirmButton
                      onConfirm={() => void act(row, "remove")}
                      confirmLabel="确认卸载"
                      confirmClassName={btnDangerConfirm}
                      className={btn}
                      disabled={working}
                      title="只删 lumen 自己写的条目，其他内容一字不动"
                    >
                      卸载
                    </ConfirmButton>
                  ) : (
                    <ConfirmButton
                      onConfirm={() => void act(row, "install")}
                      confirmLabel="确认安装"
                      confirmClassName={btnPrimary}
                      className={btn}
                      disabled={working || !row.detected || row.state === "error"}
                      title={
                        !row.detected || row.state === "error"
                          ? row.detail || "本机未检测到该工具"
                          : `把 lumen 接收器写进它的配置文件（${row.homeRel || row.id}）`
                      }
                    >
                      {busyTool === row.id ? "处理中…" : "安装"}
                    </ConfirmButton>
                  )}
                </span>
              )}
            </li>
          );
        })}
      </ul>
    </Card>
  );
}
