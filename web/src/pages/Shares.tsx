// /shares 资源库：我的 / 共享 / 设备 三个 tab（S2「发布」，本地 state 切换 tab）。
//
// 「我的」= 各台设备上报的 skill 与 MCP 清单（跨设备归并视图）+ 分享开关：
// 开启分享只是给设备下发 prepare 指令，设备打包完成后生成草稿，用户在草稿
// 确认卡里选可见性发布或放弃；全程默认不分享。「共享」= 我可见的
// 全部分享（@发布者 + 导入：设备下拉、完整定义确认、3s 轮询、状态徽标）。「设备」=
// 只读展示；S1 的改名 / 移除操作按钮暂缺，S3 随安装功能一起恢复。
//
// 数据源（internal/api/share_handlers.go）：GET /api/shares/catalog（归并清单）、
// GET /api/shares/drafts（草稿确认卡）、GET /api/shares、GET /api/devices。

import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useSearchParams } from "react-router-dom";
import { api, apiPost, ApiError, fetchMe } from "../api";
import { formatRelativeTime } from "../lib/format";
import {
  AGENT_LABEL,
  TRANSPORT_LABEL,
  catalogAction,
  clashWhere,
  describeShareError,
} from "../lib/shares";
import type {
  CatalogDeviceRef,
  CatalogEntry,
  CatalogView,
  Device,
  DeviceJobStatus,
  DraftRow,
  InstallStatus,
  ShareRow,
  ShareVersion,
} from "../types";
import TopNav from "../components/TopNav";

type Tab = "mine" | "shared" | "devices";

// 归并清单里的一行：kind 来自它在 skills / mcps 哪个数组。
interface CatalogRow {
  kind: "skill" | "mcp";
  entry: CatalogEntry;
}

// 设备取指令是等待式的（空闲时约每 20 秒 touch 一次），3 分钟没动静算离线
const OFFLINE_MS = 3 * 60 * 1000;

// 安装状态徽标（§9 七态）。多台设备时按"最需要处理"的排前：缺密钥/冲突/
// 已修改/被移除优先于已装；ok 比对当前版本给"有新版本/已是最新"。
function installBadges(row: ShareRow, cur: InstallStatus[] | undefined): string[] {
  const out: string[] = [];
  const list = cur ?? [];
  const states = new Set(list.map((x) => x.state));
  if (states.has("needs_secret")) out.push("缺密钥");
  if (states.has("conflict")) out.push("冲突");
  if (states.has("partial")) out.push("部分安装");
  if (states.has("modified")) out.push("本机已修改");
  if (states.has("missing")) out.push("已被移除");
  const ok = list.find((x) => x.state === "ok");
  if (ok) out.push(ok.version < row.currentVersion ? "有新版本" : "已是最新");
  return out;
}

const BADGE_CLASS: Record<string, string> = {
  缺密钥: "border-amber-800 bg-amber-950/60 text-amber-300",
  冲突: "border-red-900 bg-red-950/60 text-red-300",
  部分安装: "border-amber-800 bg-amber-950/60 text-amber-300",
  已被移除: "border-red-900 bg-red-950/60 text-red-300",
};

function KindBadge({ kind }: { kind: string }) {
  return (
    <span
      className={`shrink-0 rounded border px-1.5 py-0.5 text-[10px] font-medium ${
        kind === "skill"
          ? "border-sky-800 bg-sky-950/60 text-sky-300"
          : "border-amber-800 bg-amber-950/60 text-amber-300"
      }`}
    >
      {kind === "skill" ? "Skill" : "MCP"}
    </span>
  );
}

function TabButton({
  active,
  onClick,
  children,
}: {
  active: boolean;
  onClick: () => void;
  children: ReactNode;
}) {
  return (
    <button
      onClick={onClick}
      className={`rounded-md px-3 py-1.5 text-sm transition-colors ${
        active
          ? "bg-zinc-100 font-medium text-zinc-900"
          : "border border-zinc-700 text-zinc-300 hover:border-zinc-500 hover:text-zinc-100"
      }`}
    >
      {children}
    </button>
  );
}

// 把操作失败的错误翻成可读文案。错误码的翻译表在 lib/shares.ts（有测试）；
// 这里只负责从 ApiError 里取出码，非接口错误原样给消息。
function describeActionError(err: unknown): string {
  if (err instanceof ApiError) return describeShareError(err.code);
  return err instanceof Error ? err.message : "操作失败";
}

// secrets 落库是 JSON 数组串；解析失败原样兜底成单元素，不让确认卡崩掉。
function parseSecrets(s: string | undefined): string[] {
  if (!s) return [];
  try {
    const v: unknown = JSON.parse(s);
    return Array.isArray(v) ? v.map(String) : [s];
  } catch {
    return [s];
  }
}

// DraftCard 是单条草稿：打包中只展示，失败给出原因，就绪后选可见性发布或放弃。
// 发布时服务端可能要求确认「同名替换」（发布者已经分享过这个名字）：
// askReplace 打开后给出说明与确认按钮，确认带着 replace 重发。
function DraftCard({
  draft,
  device,
  existing,
  askReplace,
  busy,
  onPublish,
  onDiscard,
}: {
  draft: DraftRow;
  device: string;
  existing?: ShareRow; // 发布者已有的同名分享（有的话）
  askReplace: boolean;
  busy: boolean;
  onPublish: (d: DraftRow, visibility: string, replace?: boolean) => void;
  onDiscard: (d: DraftRow) => void;
}) {
  const [visibility, setVisibility] = useState("team");

  return (
    <div className="mb-2 rounded-lg border border-zinc-800 bg-zinc-900/60 p-3 text-sm last:mb-0">
      <div className="flex items-center gap-2">
        <KindBadge kind={draft.kind} />
        <span className="font-medium text-zinc-100">{draft.name}</span>
        <span className="text-xs text-zinc-500">来自 {device}</span>
        <span className="ml-auto text-xs">
          {draft.state === "pending" && <span className="text-zinc-500">打包中…</span>}
          {draft.state === "failed" && (
            <span className="text-red-400">{draft.error || "打包失败"}</span>
          )}
        </span>
      </div>
      {draft.state === "ready" && parseSecrets(draft.secrets).length > 0 && (
        <p className="mt-1 text-xs text-amber-400">
          需要录入的密钥槽：{parseSecrets(draft.secrets).join("、")}
        </p>
      )}
      {draft.state === "ready" && askReplace && (
        <p className="mt-2 text-xs text-amber-400">
          你已经分享过「{draft.name}」
          {existing ? `（当前 v${existing.currentVersion}）` : ""}。继续会把它替换成新版本
          {existing ? ` v${existing.currentVersion + 1}` : ""}，原来那份内容就不再是当前版本。
          <button
            onClick={() => onPublish(draft, visibility, true)}
            disabled={busy}
            className="ml-2 font-medium text-emerald-400 hover:text-emerald-300 disabled:opacity-40"
          >
            替换为新版本
          </button>
        </p>
      )}
      {draft.state !== "pending" && (
        <div className="mt-2 flex items-center gap-3 text-xs">
          {draft.state === "ready" && (
            <>
              <label className="flex items-center gap-1.5 text-zinc-400">
                可见性
                <select
                  value={visibility}
                  onChange={(e) => setVisibility(e.target.value)}
                  className="rounded border border-zinc-700 bg-zinc-950 px-1.5 py-1 text-xs text-zinc-300 outline-none focus:border-zinc-500"
                >
                  <option value="team">团队</option>
                  <option value="private">仅自己</option>
                </select>
              </label>
              <button
                onClick={() => onPublish(draft, visibility)}
                disabled={busy}
                className="font-medium text-emerald-400 hover:text-emerald-300 disabled:opacity-40"
              >
                {busy ? "发布中…" : "发布"}
              </button>
            </>
          )}
          <button
            onClick={() => onDiscard(draft)}
            disabled={busy}
            className="text-zinc-500 hover:text-zinc-300 disabled:opacity-40"
          >
            放弃
          </button>
        </div>
      )}
    </div>
  );
}

export default function Shares() {
  // 初始 tab 支持从 URL 带入（TopNav 的「设备」入口指向 /shares?tab=devices），
  // 之后仍在页面内本地切换。
  const [params] = useSearchParams();
  const initTab = params.get("tab");
  const [tab, setTab] = useState<Tab>(
    initTab === "shared" || initTab === "devices" ? initTab : "mine",
  );
  const [busyItem, setBusyItem] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);
  const [importTarget, setImportTarget] = useState<ShareRow | null>(null);
  // 等用户确认「同名替换」的草稿 id：服务端回了 409 name_in_use 的那份。
  const [replaceAsk, setReplaceAsk] = useState<string | null>(null);

  const qc = useQueryClient();

  const meQ = useQuery({ queryKey: ["me"], queryFn: fetchMe, retry: false });
  const me = meQ.data?.user ?? null;

  const agentsQ = useQuery({
    queryKey: ["agents"],
    queryFn: ({ signal }) =>
      api<{ agents: { id: string; skillsTier: string; mcpTier: string }[] }>("/api/agents", {
        signal,
      }),
    staleTime: Infinity,
  });
  // agent id → 证据级别（/api/agents 的 skillsTier/mcpTier）：assumed 的通道在
  // 设备行上带一个「≈」，提示路径是推断的、未在真机验证。
  const agentTiers = useMemo(() => {
    const next: Record<string, string> = {};
    for (const a of agentsQ.data?.agents ?? []) {
      if (a.skillsTier === "assumed" || a.mcpTier === "assumed") next[a.id] = "assumed";
    }
    return next;
  }, [agentsQ.data]);

  // 仅对存在 pending 草稿的 draftsQ 保持 4s 轮询，其余 3 个全量列表不再随草稿每 4s 重拉，
  // 待 pending 归零时一次性刷新，直接消减 75% 轮询负载与整树重渲染。
  const draftsQ = useQuery({
    queryKey: ["shares-drafts"],
    queryFn: ({ signal }) => api<{ drafts: DraftRow[] }>("/api/shares/drafts", { signal }),
    refetchInterval: (q) =>
      (q.state.data?.drafts ?? []).some((d) => d.state === "pending") ? 4000 : false,
  });
  const hasPendingDrafts = (draftsQ.data?.drafts ?? []).some((d) => d.state === "pending");
  const prevPendingRef = useRef(false);
  useEffect(() => {
    if (prevPendingRef.current && !hasPendingDrafts) {
      void qc.invalidateQueries({ queryKey: ["shares-catalog"] });
      void qc.invalidateQueries({ queryKey: ["shares-devices"] });
      void qc.invalidateQueries({ queryKey: ["shares"] });
    }
    prevPendingRef.current = hasPendingDrafts;
  }, [hasPendingDrafts, qc]);

  const catalogQ = useQuery({
    queryKey: ["shares-catalog"],
    queryFn: ({ signal }) => api<CatalogView>("/api/shares/catalog", { signal }),
  });
  const devicesQ = useQuery({
    queryKey: ["shares-devices"],
    queryFn: ({ signal }) => api<{ devices: Device[] }>("/api/devices", { signal }),
  });
  const sharesQ = useQuery({
    queryKey: ["shares"],
    queryFn: ({ signal }) =>
      api<{ shares: ShareRow[]; installs?: Record<string, InstallStatus[]> }>("/api/shares", {
        signal,
      }),
  });

  const view = catalogQ.data ?? null;
  const devices = devicesQ.data?.devices ?? [];
  const shares = sharesQ.data?.shares ?? [];
  const installs = sharesQ.data?.installs ?? {};
  const drafts = draftsQ.data?.drafts ?? [];
  const catalogFailed = catalogQ.isError;
  const devicesFailed = devicesQ.isError;
  const sharesFailed = sharesQ.isError;
  const draftsFailed = draftsQ.isError;
  // 任一查询报 endpoint_missing（服务端版本旧、缺接口）时统一提示升级，
  // 而不是各 tab 各自「刷新重试」。
  const oldServer = [catalogQ.error, devicesQ.error, sharesQ.error, draftsQ.error].some(
    (e) => e instanceof ApiError && e.code === "endpoint_missing",
  );

  function reload() {
    void qc.invalidateQueries({ queryKey: ["shares-catalog"] });
    void qc.invalidateQueries({ queryKey: ["shares-devices"] });
    void qc.invalidateQueries({ queryKey: ["shares"] });
    void qc.invalidateQueries({ queryKey: ["shares-drafts"] });
  }

  const now = Date.now();
  const myShares = useMemo(
    () => shares.filter((s) => s.ownerUsername === me?.username),
    [shares, me?.username],
  );
  const myShareMap = useMemo(() => {
    const map = new Map<string, ShareRow>();
    for (const s of myShares) {
      map.set(`${s.kind}:${s.name}`, s);
    }
    return map;
  }, [myShares]);

  // 归并清单摊平成行（kind 取自所在数组），再按"最近在线的那台设备"分组。
  const catalogRows = useMemo<CatalogRow[]>(() => {
    if (!view) return [];
    return [
      ...view.skills.map((entry) => ({ kind: "skill" as const, entry })),
      ...view.mcps.map((entry) => ({ kind: "mcp" as const, entry })),
    ];
  }, [view]);

  const catalogByDevice = useMemo(() => {
    const map = new Map<string, CatalogRow[]>();
    for (const row of catalogRows) {
      const deviceId = row.entry.devices[0]?.deviceId;
      if (!deviceId) continue; // 归并后必有一台；脏数据兜底不渲染
      const list = map.get(deviceId) ?? [];
      list.push(row);
      map.set(deviceId, list);
    }
    return map;
  }, [catalogRows]);

  const deviceNameMap = useMemo(() => {
    const map = new Map<string, string>();
    for (const d of devices) map.set(d.id, d.name);
    for (const d of view?.devices ?? []) map.set(d.id, d.name);
    return map;
  }, [devices, view?.devices]);

  function deviceName(id: string): string {
    return deviceNameMap.get(id) ?? "设备";
  }

  function rowKey(row: CatalogRow): string {
    // 进不了清单的条目没有内容指纹，同一台设备上可能有好几个同名的：用设备上
    // 的位置区分。
    const where = row.entry.problem ? `:${row.entry.devices[0]?.itemKey ?? ""}` : "";
    return `${row.kind}:${row.entry.contentSha}:${row.entry.name}${where}`;
  }

  // 清单行的小字：skill 是文件数，MCP 是传输方式与命令；已发布的带上版本号。
  function rowDetail(row: CatalogRow, published?: ShareRow): string {
    const e = row.entry;
    const base =
      row.kind === "skill"
        ? e.description ||
          (e.fileCount !== undefined ? `${e.fileCount} 个文件` : "")
        : [TRANSPORT_LABEL[e.transport ?? ""], e.command]
            .filter(Boolean)
            .join(" · ");
    const extra: string[] = [];
    if (published) extra.push(`v${published.currentVersion}`);
    if (e.devices.length > 1) extra.push(`也在其他 ${e.devices.length - 1} 台设备`);
    return [base, ...extra].filter(Boolean).join(" · ");
  }

  // shareId 有值是「发布新版本」：服务端据此认定这份草稿属于那个分享。不带
  // 就是开启分享（新分享的草稿）。
  async function toggleShare(row: CatalogRow, shareId?: string) {
    const ref: CatalogDeviceRef | undefined = row.entry.devices[0];
    if (!ref) return;
    const key = rowKey(row);
    setBusyItem(key);
    try {
      // 幂等：同设备同条目的进行中草稿会被复用，重复点击无副作用。
      await api("/api/shares/prepare", {
        method: "POST",
        body: JSON.stringify({
          kind: row.kind,
          deviceId: ref.deviceId,
          itemKey: ref.itemKey,
          ...(shareId ? { shareId } : {}),
        }),
      });
      setActionError(null);
      // 给设备留取指令 + 上传草稿的时间（等待式取指令下是秒级；还没就绪的草稿
      // 由上面的轮询接住）。
      setTimeout(reload, 1500);
    } catch (err) {
      setActionError(describeActionError(err));
    } finally {
      setBusyItem(null);
    }
  }

  async function setShared(s: ShareRow, shared: boolean) {
    setBusyItem(s.id);
    try {
      await api(`/api/shares/${s.kind}/${s.id}`, {
        method: "PUT",
        body: JSON.stringify({ shared }),
      });
      setActionError(null);
      reload();
    } catch (err) {
      setActionError(describeActionError(err));
    } finally {
      setBusyItem(null);
    }
  }

  // replace 是对「同名替换」的确认（服务端 409 name_in_use 之后用户点的）。
  async function publishDraft(d: DraftRow, visibility: string, replace = false) {
    setBusyItem(d.id);
    try {
      await api(`/api/shares/drafts/${d.id}/publish`, {
        method: "POST",
        body: JSON.stringify({ visibility, replace }),
      });
      setActionError(null);
      setReplaceAsk(null);
      reload();
    } catch (err) {
      if (err instanceof ApiError && err.code === "name_in_use") {
        // 不是失败：草稿还在，等用户在草稿卡上确认
        setReplaceAsk(d.id);
        setActionError(null);
      } else {
        setActionError(describeActionError(err));
      }
    } finally {
      setBusyItem(null);
    }
  }

  async function discardDraft(d: DraftRow) {
    if (!window.confirm(`放弃「${d.name}」的草稿？设备已打包的内容会被删除。`)) return;
    setBusyItem(d.id);
    try {
      await api(`/api/shares/drafts/${d.id}`, { method: "DELETE" });
      setActionError(null);
      reload();
    } catch (err) {
      setActionError(describeActionError(err));
    } finally {
      setBusyItem(null);
    }
  }

  if (meQ.isLoading) {
    return (
      <div className="mx-auto max-w-4xl px-4 py-6">
        <TopNav />
        <p className="py-16 text-center text-sm text-zinc-500">加载中…</p>
      </div>
    );
  }

  return (
    <div className="mx-auto max-w-4xl px-4 py-6">
      <TopNav />
      <div className="mb-4 flex items-end justify-between gap-4">
        <h1 className="text-xl font-semibold tracking-tight">资源库</h1>
        <div className="flex items-center gap-2">
          <TabButton active={tab === "mine"} onClick={() => setTab("mine")}>
            我的
          </TabButton>
          <TabButton active={tab === "shared"} onClick={() => setTab("shared")}>
            共享
          </TabButton>
          <TabButton active={tab === "devices"} onClick={() => setTab("devices")}>
            设备
          </TabButton>
        </div>
      </div>

      {actionError && (
        <p className="mb-4 rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-sm text-red-300">
          {actionError}
        </p>
      )}

      {oldServer && (
        <p className="mb-4 rounded-lg border border-red-900 bg-red-950/50 px-4 py-3 text-sm text-red-300">
          服务端版本过旧：当前服务端缺少共享 / 设备所需的核心接口。请先升级 lumen-server，再刷新本页。
        </p>
      )}

      {tab === "mine" && (
        <div className="space-y-4">
          {drafts.length > 0 && (
            <div className="rounded-xl border border-amber-800/60 bg-amber-950/30 p-4">
              <h2 className="mb-2 text-sm font-semibold text-amber-300">待确认的草稿</h2>
              {drafts.map((d) => (
                <DraftCard
                  key={d.id}
                  draft={d}
                  device={deviceName(d.deviceId)}
                  existing={myShares.find((s) => s.kind === d.kind && s.name === d.name)}
                  askReplace={replaceAsk === d.id}
                  busy={busyItem === d.id}
                  onPublish={publishDraft}
                  onDiscard={discardDraft}
                />
              ))}
              <p className="mt-2 text-xs text-zinc-500">
                草稿打包完成后出现在这里；完整预览渲染在下一版本提供。
              </p>
            </div>
          )}

          <p className="rounded-lg border border-zinc-800 bg-zinc-900/50 px-4 py-3 text-sm text-zinc-400">
            这是各台设备上报的 skill 与 MCP 清单（只有名字、描述等元数据）。点「开启分享」
            后设备打包内容生成草稿，确认发布才进入共享；全程默认不分享。
          </p>

          {catalogFailed && (
            <p className="rounded-lg border border-red-900 bg-red-950/50 px-4 py-3 text-sm text-red-300">
              清单加载失败，请刷新重试。
            </p>
          )}
          {draftsFailed && (
            <p className="rounded-lg border border-red-900 bg-red-950/50 px-4 py-3 text-sm text-red-300">
              草稿状态加载失败，请刷新重试。
            </p>
          )}
          {sharesFailed && (
            <p className="rounded-lg border border-red-900 bg-red-950/50 px-4 py-3 text-sm text-red-300">
              分享列表加载失败，请刷新重试。
            </p>
          )}

          {[...catalogByDevice.entries()].map(([deviceId, rows]) => (
            <div key={deviceId} className="rounded-xl border border-zinc-800 bg-zinc-900/50 p-4">
              <h2 className="mb-2 text-sm font-semibold text-zinc-300">
                {deviceName(deviceId)}
                <span className="ml-2 text-xs text-zinc-600">{rows.length} 项</span>
              </h2>
              <div className="space-y-2">
                {rows.map((row) => {
                  const e = row.entry;
                  const published = myShareMap.get(`${row.kind}:${e.name}`);
                  const action = catalogAction(e, row.kind, published ? [published] : []);
                  const busy = busyItem === rowKey(row);
                  if (action.type === "blocked" && action.reason === "problem") {
                    // 进不了清单的条目：只有名字、位置和原因，没有任何动作。
                    return (
                      <div
                        key={rowKey(row)}
                        className="flex items-center gap-3 rounded-lg border border-zinc-800/60 px-3 py-2"
                        title={e.problem}
                      >
                        <KindBadge kind={row.kind} />
                        <div className="min-w-0 flex-1">
                          <div className="truncate text-sm text-zinc-400">{e.name}</div>
                          <div className="truncate text-xs text-zinc-600">
                            {clashWhere(row.kind, e)}
                          </div>
                          <div className="truncate text-xs text-amber-500/80">
                            进不了清单：{e.problem}
                          </div>
                        </div>
                      </div>
                    );
                  }
                  // 「同名但内容不同」不拦截：点哪一行就是在选哪一份，提示里
                  // 写明这一份在哪；真要撞上已发布的同名分享，发布时会要确认。
                  // 拦下来的只有名字用不了的。
                  const blocked = action.type === "blocked";
                  return (
                    <div
                      key={rowKey(row)}
                      className="flex items-center gap-3 rounded-lg border border-zinc-800 px-3 py-2"
                    >
                      <KindBadge kind={row.kind} />
                      <div className="min-w-0 flex-1">
                        <div className="truncate text-sm text-zinc-200">{e.name}</div>
                        <div className="truncate text-xs text-zinc-500">
                          {rowDetail(row, published)}
                        </div>
                        {!e.validName && (
                          <div className="text-xs text-amber-400">
                            名字含有不能用于分享的字符或形式（会用作目录名）
                          </div>
                        )}
                        {e.nameClash && (
                          <div
                            className="truncate text-xs text-amber-400"
                            title={clashWhere(row.kind, e)}
                          >
                            本机另有同名但内容不同的条目，这里分享的是：
                            {clashWhere(row.kind, e) || "当前这一行"}
                          </div>
                        )}
                        {row.kind === "mcp" && e.hasLeftover && (
                          <div className="text-xs text-amber-400">
                            有像密钥、却无法自动处理的值
                          </div>
                        )}
                        {row.kind === "mcp" && e.localOnly && (
                          <div className="text-xs text-amber-400">
                            仅本机可用：地址是本机回环地址，或命令是这台机器上的路径，装到别的设备上不能用
                          </div>
                        )}
                      </div>
                      {blocked || action.type === "share" ? (
                        <button
                          onClick={() => toggleShare(row)}
                          disabled={busy || blocked}
                          title={blocked ? "先解决名字问题才能分享" : undefined}
                          className="shrink-0 rounded-md border border-zinc-700 px-2.5 py-1 text-xs text-zinc-300 hover:border-zinc-500 hover:text-zinc-100 disabled:opacity-40"
                        >
                          {busy ? "处理中…" : "开启分享"}
                        </button>
                      ) : (
                        <div className="flex shrink-0 items-center gap-3">
                          <label className="flex items-center gap-2 text-xs text-zinc-400">
                            共享
                            <input
                              type="checkbox"
                              checked={published?.shared ?? false}
                              onChange={(ev) => published && setShared(published, ev.target.checked)}
                              className="h-4 w-4"
                            />
                          </label>
                          {action.type === "publish" ? (
                            // 设备上的内容与已发布的当前版本不同：打包成新版本，
                            // 仍要在草稿卡里确认才发布。
                            <button
                              onClick={() => toggleShare(row, action.shareId)}
                              disabled={busy}
                              title="设备上的内容与已发布的版本不同，打包成新版本"
                              className="shrink-0 rounded-md border border-zinc-700 px-2.5 py-1 text-xs text-zinc-300 hover:border-zinc-500 hover:text-zinc-100 disabled:opacity-40"
                            >
                              {busy ? "处理中…" : "发布新版本"}
                            </button>
                          ) : (
                            <span className="text-xs text-zinc-500">
                              已是最新 v{published?.currentVersion}
                            </span>
                          )}
                        </div>
                      )}
                    </div>
                  );
                })}
              </div>
            </div>
          ))}

          {view !== null && catalogRows.length === 0 && (
            <p className="text-sm text-zinc-500">
              设备还没有上报清单；装了 lumen 的设备每分钟上报一次。
            </p>
          )}
        </div>
      )}

      {tab === "shared" && (
        <div className="space-y-2">
          {sharesFailed && (
            <p className="rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-sm text-red-300">
              共享列表加载失败，请刷新重试。
            </p>
          )}
          {!sharesFailed && shares.length === 0 && (
            <p className="text-sm text-zinc-500">团队还没有共享任何 skill 或 MCP。</p>
          )}
          {shares.map((s) => (
            <div
              key={s.id}
              className="flex items-center gap-3 rounded-lg border border-zinc-800 bg-zinc-900/50 px-3 py-2"
            >
              <KindBadge kind={s.kind} />
              <div className="min-w-0 flex-1">
                <div className="flex items-center gap-2">
                  <span className="truncate text-sm text-zinc-200">{s.name}</span>
                  {installBadges(s, installs[s.id]).map((b) => (
                    <span
                      key={b}
                      className={`shrink-0 rounded border px-1.5 py-0.5 text-[10px] ${BADGE_CLASS[b] ?? "border-zinc-700 bg-zinc-800/60 text-zinc-400"}`}
                    >
                      {b}
                    </span>
                  ))}
                </div>
                <div className="truncate text-xs text-zinc-500">
                  @{s.ownerUsername} · v{s.currentVersion} ·{" "}
                  {new Date(s.updatedAt).toLocaleString()}
                  {s.ownerUsername === me?.username && " （自己的）"}
                </div>
              </div>
              <button
                onClick={() => {
                  setActionError(null);
                  setImportTarget(s);
                }}
                className="shrink-0 rounded-md border border-zinc-700 px-2.5 py-1 text-xs text-zinc-300 hover:border-zinc-500 hover:text-zinc-100"
              >
                导入
              </button>
            </div>
          ))}
        </div>
      )}

      {tab === "devices" && (
        <div className="space-y-2">
          {devicesFailed && (
            <p className="rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-sm text-red-300">
              设备列表加载失败，请刷新重试。
            </p>
          )}
          {devices.map((d) => (
            <div
              key={d.id}
              className="flex items-center gap-3 rounded-lg border border-zinc-800 bg-zinc-900/50 px-3 py-2"
            >
              <div className="min-w-0 flex-1">
                <div className="text-sm text-zinc-200">
                  {d.name}
                  {now - d.lastSeenAt < OFFLINE_MS ? (
                    <span className="ml-2 text-xs text-emerald-400">在线</span>
                  ) : (
                    <span className="ml-2 text-xs text-zinc-600">离线</span>
                  )}
                </div>
                <div className="text-xs text-zinc-500">
                  {formatRelativeTime(d.lastSeenAt)} · {d.platform} ·{" "}
                  {d.agents.map((a) => (
                    <span key={a}>
                      {AGENT_LABEL[a] ?? a}
                      {agentTiers[a] === "assumed" && (
                        <span title="路径按约定推断，未在真机验证" className="text-amber-400">
                          ≈
                        </span>
                      )}
                      {a !== d.agents[d.agents.length - 1] && " / "}
                    </span>
                  ))}{" "}
                  · 清单上报
                  {d.catalogEnabled ? "开" : "关"}
                </div>
              </div>
            </div>
          ))}
          {!devicesFailed && devices.length === 0 && (
            <p className="text-sm text-zinc-500">还没有登记过设备。</p>
          )}
        </div>
      )}

      {importTarget && (
        <ImportDialog
          row={importTarget}
          devices={devices}
          onClose={() => {
            setImportTarget(null);
            reload(); // 拉最新安装状态（徽标）
          }}
        />
      )}
    </div>
  );
}

// 导入确认框（主设计 §9）：设备下拉（无受支持 agent 的置灰）→ 展示完整定义
// （MCP：command/args/url + 密钥槽名；skill：SKILL.md 正文）→ 确认后建 install
// 指令并每 3s 轮询指令状态，2 分钟没回报提示设备可能离线。needs_secret 给出
// lumen secret set 的行内提示；装完/失败关闭时 reload 拉最新安装状态。
function ImportDialog({
  row,
  devices,
  onClose,
}: {
  row: ShareRow;
  devices: Device[];
  onClose: () => void;
}) {
  const [deviceId, setDeviceId] = useState("");
  const [ver, setVer] = useState<ShareVersion | null>(null);
  const [skillMd, setSkillMd] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [result, setResult] = useState<DeviceJobStatus | null>(null);
  const [timedOut, setTimedOut] = useState(false);
  const [verFailed, setVerFailed] = useState(false);

  useEffect(() => {
    let alive = true;
    api<ShareVersion>(`/api/shares/${row.kind}/${row.id}/versions/${row.currentVersion}`)
      .then((v) => {
        if (alive) setVer(v);
      })
      .catch(() => alive && setVerFailed(true));
    if (row.kind === "skill") {
      api<{ skillMd: string }>(
        `/api/shares/${row.kind}/${row.id}/versions/${row.currentVersion}/preview`,
      )
        .then((r) => {
          if (alive) setSkillMd(r.skillMd);
        })
        .catch(() => {
          /* 预览缺失不阻塞：确认框仍显示名称与版本 */
        });
    }
    return () => {
      alive = false;
    };
  }, [row]);

  const aliveRef = useRef(true);
  const pollAbortRef = useRef<AbortController | null>(null);

  useEffect(() => {
    aliveRef.current = true;
    return () => {
      aliveRef.current = false;
      pollAbortRef.current?.abort();
    };
  }, []);

  // 无受支持 agent 的设备置灰（§9）
  const usable = devices.filter((d) => (d.agents ?? []).length > 0);

  const start = async () => {
    if (!deviceId) return;
    setBusy(true);
    setError(null);
    const ac = new AbortController();
    pollAbortRef.current = ac;
    try {
      const { jobId } = await apiPost<{ jobId: string }>(
        `/api/shares/${row.kind}/${row.id}/install`,
        { deviceId },
      );
      // 每 3s 轮询一次指令状态，2 分钟没回报提示设备可能离线（§9）；组件卸载立即中止。
      const deadline = Date.now() + 120_000;
      for (;;) {
        await new Promise((r) => setTimeout(r, 3000));
        if (!aliveRef.current || ac.signal.aborted) break;
        const st = await api<DeviceJobStatus>(`/api/jobs/${jobId}`, { signal: ac.signal });
        if (!aliveRef.current) break;
        if (st.state === "done" || st.state === "failed" || st.state === "expired") {
          setResult(st);
          break;
        }
        if (Date.now() > deadline) {
          setTimedOut(true);
          break;
        }
      }
    } catch (e) {
      if (aliveRef.current && !ac.signal.aborted) {
        setError(describeActionError(e));
      }
    } finally {
      if (aliveRef.current) setBusy(false);
    }
  };

  // MCP 的定义字段（command/args/url）从 definition JSON 解出来展示
  const mcpView = useMemo(() => {
    if (row.kind !== "mcp" || !ver) return null;
    try {
      return JSON.parse(ver.definition) as {
        command?: string;
        args?: string[];
        url?: string;
        transport?: string;
      };
    } catch {
      return null;
    }
  }, [row.kind, ver]);

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-4"
      onClick={(e) => {
        if (e.target === e.currentTarget && !busy) onClose();
      }}
    >
      <div className="max-h-[85vh] w-full max-w-xl overflow-y-auto rounded-lg border border-zinc-800 bg-zinc-950 p-5">
        <div className="mb-3 flex items-center justify-between">
          <h3 className="text-base font-medium text-zinc-100">
            导入「{row.name}」到设备
          </h3>
          <button
            onClick={onClose}
            disabled={busy}
            className="text-zinc-500 hover:text-zinc-300 disabled:opacity-40"
          >
            ✕
          </button>
        </div>
        {error && (
          <p className="mb-3 rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-sm text-red-300">
            {error}
          </p>
        )}
        {verFailed && (
          <p className="mb-3 rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-sm text-red-300">
            版本定义加载失败，请关闭后重试。
          </p>
        )}

        {result ? (
          <div className="space-y-3">
            <p
              className={`rounded-md border px-3 py-2 text-sm ${
                result.state === "done" && result.status === "ok"
                  ? "border-emerald-900 bg-emerald-950/50 text-emerald-300"
                  : "border-amber-900 bg-amber-950/50 text-amber-300"
              }`}
            >
              {result.state === "done" && result.status === "ok"
                ? `安装完成${result.detail ? `：${result.detail}` : ""}`
                : result.state === "done" && result.status === "needs_secret"
                  ? `设备缺少密钥${result.detail ? `：${result.detail}` : ""}。在本机运行 lumen secret set ${row.name} <槽名>，设备一分钟内自动重试。`
                  : `安装未完成（${result.status || result.state}）${result.detail ? `：${result.detail}` : ""}`}
            </p>
            <button
              onClick={onClose}
              className="rounded-md border border-zinc-700 px-3 py-1.5 text-sm text-zinc-300 hover:border-zinc-500 hover:text-zinc-100"
            >
              关闭
            </button>
          </div>
        ) : timedOut ? (
          <div className="space-y-3">
            <p className="rounded-md border border-amber-900 bg-amber-950/50 px-3 py-2 text-sm text-amber-300">
              指令已下发但设备两分钟内没有回报，设备可能离线。设备上线后会自动执行，稍后在共享列表查看安装状态。
            </p>
            <button
              onClick={onClose}
              className="rounded-md border border-zinc-700 px-3 py-1.5 text-sm text-zinc-300 hover:border-zinc-500 hover:text-zinc-100"
            >
              关闭
            </button>
          </div>
        ) : (
          <div className="space-y-4">
            <div>
              <label className="mb-1 block text-xs text-zinc-500">安装到设备</label>
              <select
                value={deviceId}
                onChange={(e) => setDeviceId(e.target.value)}
                className="w-full rounded-md border border-zinc-800 bg-zinc-900 px-3 py-2 text-sm text-zinc-200"
              >
                <option value="">选择设备…</option>
                {devices.map((d) => (
                  <option key={d.id} value={d.id} disabled={(d.agents ?? []).length === 0}>
                    {d.name}
                    {(d.agents ?? []).length === 0 ? "（无受支持的 agent）" : ""}
                  </option>
                ))}
              </select>
              {devices.length > 0 && usable.length === 0 && (
                <p className="mt-1 text-xs text-amber-400">
                  名下的设备都没有受支持的 agent（Claude Code / Codex），无法导入。
                </p>
              )}
            </div>

            {row.kind === "mcp" && (
              <div className="rounded-md border border-zinc-800 bg-zinc-900/50 p-3 text-sm">
                <div className="mb-1 text-xs text-zinc-500">将写入的 MCP 定义</div>
                {mcpView?.command && (
                  <div className="text-zinc-300">
                    命令：<code className="text-zinc-100">{mcpView.command}</code>
                    {mcpView.args && mcpView.args.length > 0 && (
                      <span className="text-zinc-400"> {mcpView.args.join(" ")}</span>
                    )}
                  </div>
                )}
                {mcpView?.url && (
                  <div className="text-zinc-300">
                    地址：<code className="text-zinc-100">{mcpView.url}</code>
                  </div>
                )}
                {ver && ver.secrets.length > 0 && (
                  <div className="mt-1 text-xs text-amber-400">
                    密钥：{ver.secrets.join("、")}
                    （安装时需要本机录入，网页上永远看不到值）
                  </div>
                )}
                {ver?.localOnly && (
                  <div className="mt-2 text-xs text-amber-300">
                    仅发布者的机器可用：地址是本机回环地址，或命令是那台机器上的路径。
                    导入到别的设备上大概率不能用。
                  </div>
                )}
              </div>
            )}
            {row.kind === "skill" && (
              <div className="rounded-md border border-zinc-800 bg-zinc-900/50 p-3">
                <div className="mb-1 text-xs text-zinc-500">SKILL.md 正文</div>
                <pre className="max-h-56 overflow-auto whitespace-pre-wrap text-xs text-zinc-300">
                  {skillMd || "（加载中…）"}
                </pre>
              </div>
            )}

            <div className="flex justify-end gap-2">
              <button
                onClick={onClose}
                disabled={busy}
                className="rounded-md border border-zinc-700 px-3 py-1.5 text-sm text-zinc-300 hover:border-zinc-500 hover:text-zinc-100 disabled:opacity-40"
              >
                取消
              </button>
              <button
                onClick={start}
                disabled={busy || !deviceId || verFailed}
                className="rounded-md bg-emerald-600 px-3 py-1.5 text-sm font-medium text-white hover:bg-emerald-500 disabled:opacity-40"
              >
                {busy ? "等待设备执行…" : "确认导入"}
              </button>
            </div>
          </div>
        )}
      </div>
    </div>
  );
}
