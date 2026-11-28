// /shares 资源库：我的 / 共享 / 设备 三个 tab（S2「发布」，本地 state 切换 tab）。
//
// 「我的」= 各台设备上报的 skill 与 MCP 清单（跨设备归并视图）+ 分享开关：
// 开启分享只是给设备下发 prepare 指令，设备打包完成后生成草稿，用户在草稿
// 确认卡里选可见性发布或放弃；全程默认不分享。「共享」= 我可见的
// 全部分享（只读列表 + @发布者；导入按钮置灰，S3 落地后启用）。「设备」=
// 只读展示；S1 的改名 / 移除操作按钮暂缺，S3 随安装功能一起恢复。
//
// 数据源（internal/api/share_handlers.go）：GET /api/shares/catalog（归并清单）、
// GET /api/shares/drafts（草稿确认卡）、GET /api/shares、GET /api/devices。

import { useEffect, useMemo, useState, type ReactNode } from "react";
import { Link } from "react-router-dom";
import { api, ApiError, fetchMe, type SessionUser } from "../api";
import { formatRelativeTime } from "../lib/format";
import type {
  CatalogDeviceRef,
  CatalogEntry,
  CatalogView,
  Device,
  DraftRow,
  ShareRow,
} from "../types";

type Tab = "mine" | "shared" | "devices";

// 归并清单里的一行：kind 来自它在 skills / mcps 哪个数组。
interface CatalogRow {
  kind: "skill" | "mcp";
  entry: CatalogEntry;
}

const OFFLINE_MS = 3 * 60 * 1000; // 分享循环每 60s 取一次指令，3 分钟没动静算离线

const AGENT_LABEL: Record<string, string> = { claude: "Claude Code", codex: "Codex" };
const TRANSPORT_LABEL: Record<string, string> = {
  stdio: "本地进程",
  http: "HTTP",
  sse: "SSE",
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

// 把操作失败的错误码翻成可读文案（未知码原样透出，便于排查）。映射对齐
// internal/api/share_handlers.go 的 writeDBErr。
function describeActionError(err: unknown): string {
  if (!(err instanceof ApiError)) {
    return err instanceof Error ? err.message : "操作失败";
  }
  switch (err.code) {
    case "catalog_mismatch":
      return "设备上的条目已改名或移除，请刷新后重试";
    case "draft_not_ready":
      return "草稿还没打包完成（设备尚未上传内容），稍等片刻再试";
    case "content_unchanged":
      return "内容与当前版本相同，没有可发布的变化";
    case "bad_visibility":
      return "可见性取值非法";
    case "not_found":
      return "对象不存在（可能已被删除、发布或移除）";
    case "not_allowed":
      return "没有权限执行这个操作";
    default:
      return `操作失败（${err.code}）`;
  }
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
function DraftCard({
  draft,
  device,
  busy,
  onPublish,
  onDiscard,
}: {
  draft: DraftRow;
  device: string;
  busy: boolean;
  onPublish: (d: DraftRow, visibility: string) => void;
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
  const [tab, setTab] = useState<Tab>("mine");
  const [me, setMe] = useState<SessionUser | null | undefined>(undefined);
  const [view, setView] = useState<CatalogView | null>(null);
  const [catalogFailed, setCatalogFailed] = useState(false);
  const [devices, setDevices] = useState<Device[]>([]);
  const [devicesFailed, setDevicesFailed] = useState(false);
  const [shares, setShares] = useState<ShareRow[]>([]);
  const [sharesFailed, setSharesFailed] = useState(false);
  const [drafts, setDrafts] = useState<DraftRow[]>([]);
  const [draftsFailed, setDraftsFailed] = useState(false);
  const [busyItem, setBusyItem] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);

  useEffect(() => {
    fetchMe()
      .then((r) => setMe(r.user))
      .catch(() => setMe(null));
  }, []);

  function reload() {
    api<CatalogView>("/api/shares/catalog")
      .then((v) => {
        setView(v);
        setCatalogFailed(false);
      })
      .catch(() => setCatalogFailed(true));
    api<{ devices: Device[] }>("/api/devices")
      .then((r) => {
        setDevices(r.devices ?? []);
        setDevicesFailed(false);
      })
      .catch(() => setDevicesFailed(true));
    api<{ shares: ShareRow[] }>("/api/shares")
      .then((r) => {
        setShares(r.shares ?? []);
        setSharesFailed(false);
      })
      .catch(() => setSharesFailed(true));
    api<{ drafts: DraftRow[] }>("/api/shares/drafts")
      .then((r) => {
        setDrafts(r.drafts ?? []);
        setDraftsFailed(false);
      })
      .catch(() => setDraftsFailed(true));
  }
  useEffect(reload, []);

  // 打包中的草稿要等设备的 60s 取指令循环，单次 reload 很少赶上：存在
  // pending 草稿时每 8s 轮询，reload 里的 setDrafts 换新数组会清理重建
  // 本 effect，全部非 pending 时清掉。
  useEffect(() => {
    if (!drafts.some((d) => d.state === "pending")) return;
    const t = setInterval(reload, 8000);
    return () => clearInterval(t);
    // reload 故意不进依赖：它只调 setState，重建 interval 靠 drafts 新数组触发。
  }, [drafts]);

  const now = Date.now();
  const myShares = shares.filter((s) => s.ownerUsername === me?.username);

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

  function deviceName(id: string): string {
    return (
      view?.devices.find((d) => d.id === id)?.name ??
      devices.find((d) => d.id === id)?.name ??
      "设备"
    );
  }

  function rowKey(row: CatalogRow): string {
    return `${row.kind}:${row.entry.contentSha}:${row.entry.name}`;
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

  async function toggleShare(row: CatalogRow) {
    const ref: CatalogDeviceRef | undefined = row.entry.devices[0];
    if (!ref) return;
    const key = rowKey(row);
    setBusyItem(key);
    try {
      // 幂等：同设备同条目的进行中草稿会被复用，重复点击无副作用。
      await api("/api/shares/prepare", {
        method: "POST",
        body: JSON.stringify({ kind: row.kind, deviceId: ref.deviceId, itemKey: ref.itemKey }),
      });
      setActionError(null);
      setTimeout(reload, 1500); // 给设备留一轮取指令 + 上传草稿的时间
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
      setTimeout(reload, 300);
    } catch (err) {
      setActionError(describeActionError(err));
    } finally {
      setBusyItem(null);
    }
  }

  async function publishDraft(d: DraftRow, visibility: string) {
    setBusyItem(d.id);
    try {
      await api(`/api/shares/drafts/${d.id}/publish`, {
        method: "POST",
        body: JSON.stringify({ visibility }),
      });
      setActionError(null);
      setTimeout(reload, 500);
    } catch (err) {
      setActionError(describeActionError(err));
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
      setTimeout(reload, 500);
    } catch (err) {
      setActionError(describeActionError(err));
    } finally {
      setBusyItem(null);
    }
  }

  if (me === undefined) {
    return (
      <div className="flex min-h-screen items-center justify-center text-sm text-zinc-500">
        加载中…
      </div>
    );
  }

  return (
    <div className="mx-auto max-w-4xl px-4 py-6">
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
          <Link
            to="/"
            className="rounded-md border border-zinc-700 px-2.5 py-1.5 text-sm text-zinc-300 hover:border-zinc-500 hover:text-zinc-100"
          >
            ← 返回
          </Link>
        </div>
      </div>

      {actionError && (
        <p className="mb-4 rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-sm text-red-300">
          {actionError}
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
                  const published = myShares.find(
                    (s) => s.kind === row.kind && s.name === e.name,
                  );
                  const blocked = !e.validName || e.nameClash;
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
                          <div className="text-xs text-amber-400">
                            本机另有同名而内容不同的条目，先在本机改名
                          </div>
                        )}
                        {row.kind === "mcp" && e.hasLeftover && (
                          <div className="text-xs text-amber-400">
                            有像密钥、却无法自动处理的值
                          </div>
                        )}
                      </div>
                      {published ? (
                        <label className="flex shrink-0 items-center gap-2 text-xs text-zinc-400">
                          共享
                          <input
                            type="checkbox"
                            checked={published.shared}
                            onChange={(ev) => setShared(published, ev.target.checked)}
                            className="h-4 w-4"
                          />
                        </label>
                      ) : (
                        <button
                          onClick={() => toggleShare(row)}
                          disabled={busyItem === rowKey(row) || blocked}
                          title={blocked ? "先解决名字问题才能分享" : undefined}
                          className="shrink-0 rounded-md border border-zinc-700 px-2.5 py-1 text-xs text-zinc-300 hover:border-zinc-500 hover:text-zinc-100 disabled:opacity-40"
                        >
                          {busyItem === rowKey(row) ? "处理中…" : "开启分享"}
                        </button>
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
                <div className="truncate text-sm text-zinc-200">{s.name}</div>
                <div className="truncate text-xs text-zinc-500">
                  @{s.ownerUsername} · v{s.currentVersion} ·{" "}
                  {new Date(s.updatedAt).toLocaleString()}
                  {s.ownerUsername === me?.username && " （自己的）"}
                </div>
              </div>
              <button
                disabled
                title="导入功能在 v0.2.0 后半部分上线"
                className="shrink-0 rounded-md border border-zinc-700 px-2.5 py-1 text-xs text-zinc-500"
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
                  {d.agents.map((a) => AGENT_LABEL[a] ?? a).join(" / ")} · 清单上报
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
    </div>
  );
}
