// /shares 分享：skill 与 MCP 的清单、分享与安装（本地 state 切换 tab）。
// 设备与清单这个里程碑只有"我的清单"与"我的设备"两个区块（设计文档
// docs/superpowers/specs/2026-11-27-lumen-share-design.md §9）；分享列表、草稿确认、
// 安装在后面的里程碑里加。
//
// 清单由各台设备上的 lumen watcher 每分钟上报一次，只有元数据：名字、描述、指纹、
// 来源设备。配置值要等用户开启某一项的分享之后才上传。
// 设备管理（internal/api/share_handlers.go）：改名（PUT）、移除（confirm 后 DELETE）。

import { useState } from "react";
import type { FormEvent, ReactNode } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "react-router-dom";
import { api, ApiError } from "../api";
import { formatRelativeTime } from "../lib/format";
import type { CatalogEntry, CatalogView, Device } from "../types";

type Tab = "catalog" | "devices";

// 超过这么久没取过指令的设备算离线（分享循环每 60 秒取一次）。
const OFFLINE_AFTER_MS = 5 * 60 * 1000;

const AGENT_LABEL: Record<string, string> = { claude: "Claude Code", codex: "Codex" };
const TRANSPORT_LABEL: Record<string, string> = {
  stdio: "本地进程",
  http: "HTTP",
  sse: "SSE",
};

export default function Shares() {
  const [tab, setTab] = useState<Tab>("catalog");

  return (
    <div className="mx-auto max-w-4xl px-4 py-6">
      <div className="mb-1 flex items-end justify-between gap-4">
        <h1 className="text-xl font-semibold tracking-tight">分享</h1>
        <Link to="/" className="text-xs text-zinc-500 hover:text-zinc-300">
          ← 返回列表
        </Link>
      </div>
      <p className="mb-4 text-sm text-zinc-500">
        这里是各台设备上的 lumen 上报的 skill 与 MCP 清单，只有名字、描述这类元数据。
      </p>

      <div className="mb-4 flex gap-1 border-b border-zinc-800">
        <TabButton active={tab === "catalog"} onClick={() => setTab("catalog")}>
          我的清单
        </TabButton>
        <TabButton active={tab === "devices"} onClick={() => setTab("devices")}>
          我的设备
        </TabButton>
      </div>

      {tab === "catalog" ? <CatalogTab /> : <DevicesTab />}
    </div>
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
      className={`-mb-px border-b-2 px-3 py-2 text-sm transition-colors ${
        active
          ? "border-zinc-100 font-medium text-zinc-100"
          : "border-transparent text-zinc-500 hover:text-zinc-300"
      }`}
    >
      {children}
    </button>
  );
}

function Loading() {
  return <p className="py-16 text-center text-sm text-zinc-500">加载中…</p>;
}

function LoadError({ error }: { error: unknown }) {
  return (
    <p className="py-16 text-center text-sm text-red-400">
      加载失败：{error instanceof Error ? error.message : "未知错误"}
    </p>
  );
}

// 我的清单：各台设备上报的 skill 与 MCP。
function CatalogTab() {
  const q = useQuery({
    queryKey: ["share-catalog"],
    queryFn: () => api<CatalogView>("/api/shares/catalog"),
  });
  if (q.isLoading) {
    return <Loading />;
  }
  if (q.error || !q.data) {
    return <LoadError error={q.error} />;
  }

  const view = q.data;
  if (view.devices.length === 0) {
    return (
      <div className="rounded-xl border border-dashed border-zinc-800 py-16 text-center">
        <p className="text-sm text-zinc-400">还没有设备上报清单。</p>
        <p className="mt-1 text-sm text-zinc-500">
          在电脑上登录 lumen 并运行 lumen watch，一分钟内会出现在这里。
        </p>
      </div>
    );
  }

  const sources = (entry: CatalogEntry) =>
    entry.devices.map((d) => deviceName(view, d.deviceId)).join("、");

  return (
    <div className="space-y-8">
      <Section title="Skill" count={view.skills.length}>
        <table className="w-full text-left text-sm">
          <thead>
            <tr className="border-b border-zinc-800 text-xs text-zinc-500">
              <th className="px-4 py-2 font-medium">名字</th>
              <th className="px-4 py-2 font-medium">描述</th>
              <th className="px-4 py-2 font-medium">来源设备</th>
            </tr>
          </thead>
          <tbody>
            {view.skills.map((s) => (
              <tr
                key={`${s.name}|${s.contentSha}`}
                className="border-b border-zinc-800 last:border-b-0"
              >
                <td className="px-4 py-2.5 align-top">
                  <span className="font-medium text-zinc-200">{s.name}</span>
                  <EntryNotes
                    validName={s.validName}
                    nameClash={s.nameClash}
                    detail={
                      s.fileCount !== undefined
                        ? `${s.fileCount} 个文件${s.size ? `，${formatSize(s.size)}` : ""}`
                        : undefined
                    }
                  />
                </td>
                <td className="px-4 py-2.5 align-top text-zinc-400">{s.description ?? "—"}</td>
                <td className="px-4 py-2.5 align-top text-zinc-400">{sources(s)}</td>
              </tr>
            ))}
          </tbody>
        </table>
        {view.skills.length === 0 && <EmptyLine text="没有 skill" />}
      </Section>

      <Section title="MCP" count={view.mcps.length}>
        <table className="w-full text-left text-sm">
          <thead>
            <tr className="border-b border-zinc-800 text-xs text-zinc-500">
              <th className="px-4 py-2 font-medium">名字</th>
              <th className="px-4 py-2 font-medium">传输</th>
              <th className="px-4 py-2 font-medium">需要录入的密钥</th>
              <th className="px-4 py-2 font-medium">来源设备</th>
            </tr>
          </thead>
          <tbody>
            {view.mcps.map((m) => (
              <tr
                key={`${m.name}|${m.contentSha}`}
                className="border-b border-zinc-800 last:border-b-0"
              >
                <td className="px-4 py-2.5 align-top">
                  <span className="font-medium text-zinc-200">{m.name}</span>
                  <EntryNotes
                    validName={m.validName}
                    nameClash={m.nameClash}
                    detail={m.command ? `命令：${m.command}` : undefined}
                  />
                </td>
                <td className="px-4 py-2.5 align-top text-zinc-400">
                  {TRANSPORT_LABEL[m.transport ?? ""] ?? (m.transport || "—")}
                </td>
                <td className="px-4 py-2.5 align-top text-zinc-400">
                  {m.secrets && m.secrets.length > 0 ? m.secrets.join("、") : "无"}
                  {m.hasLeftover && (
                    <span className="mt-1 block text-xs text-amber-400">
                      有像密钥、却无法自动处理的值
                    </span>
                  )}
                </td>
                <td className="px-4 py-2.5 align-top text-zinc-400">{sources(m)}</td>
              </tr>
            ))}
          </tbody>
        </table>
        {view.mcps.length === 0 && <EmptyLine text="没有 MCP" />}
      </Section>
    </div>
  );
}

// EntryNotes 是名字下面的一两行小字：文件数或命令，以及不能分享的原因。
function EntryNotes({
  validName,
  nameClash,
  detail,
}: {
  validName: boolean;
  nameClash: boolean;
  detail?: string;
}) {
  return (
    <div className="mt-0.5 space-y-0.5 text-xs">
      {detail && <div className="text-zinc-500">{detail}</div>}
      {!validName && (
        <div className="text-amber-400">名字含有不能用于分享的字符或形式（会用作目录名）</div>
      )}
      {nameClash && <div className="text-amber-400">本机另有同名而内容不同的条目，先在本机改名</div>}
    </div>
  );
}

function Section({ title, count, children }: { title: string; count: number; children: ReactNode }) {
  return (
    <section>
      <h2 className="mb-2 text-sm font-medium text-zinc-300">
        {title} <span className="font-normal text-zinc-500">{count}</span>
      </h2>
      <div className="overflow-hidden rounded-xl border border-zinc-800 bg-zinc-900/50">
        {children}
      </div>
    </section>
  );
}

function EmptyLine({ text }: { text: string }) {
  return <p className="py-8 text-center text-sm text-zinc-500">{text}</p>;
}

function deviceName(view: CatalogView, id: string): string {
  return view.devices.find((d) => d.id === id)?.name ?? "已移除的设备";
}

function formatSize(bytes: number): string {
  if (bytes >= 1 << 20) return `${(bytes / (1 << 20)).toFixed(1)} MB`;
  if (bytes >= 1 << 10) return `${Math.round(bytes / (1 << 10))} KB`;
  return `${bytes} B`;
}

// 我的设备：改名与移除。
function DevicesTab() {
  const qc = useQueryClient();
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [editingId, setEditingId] = useState<string | null>(null);

  const q = useQuery({
    queryKey: ["my-devices"],
    queryFn: () => api<{ devices: Device[] }>("/api/devices"),
  });

  const updateMut = useMutation({
    mutationFn: ({ id, name }: { id: string; name: string }) =>
      api(`/api/devices/${id}`, { method: "PUT", body: JSON.stringify({ name }) }),
    onSuccess: (_data, { name }) => {
      setError(null);
      setNotice(`已改名为「${name}」`);
      setEditingId(null);
    },
    onError: (err) => {
      setNotice(null);
      setError(describeError(err));
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: ["my-devices"] });
      qc.invalidateQueries({ queryKey: ["share-catalog"] });
    },
  });

  const deleteMut = useMutation({
    mutationFn: (id: string) => api(`/api/devices/${id}`, { method: "DELETE" }),
    onSuccess: () => {
      setError(null);
      setNotice("设备已移除；它再次运行 lumen watch 时会重新出现");
      setEditingId(null);
    },
    onError: (err) => {
      setNotice(null);
      setError(describeError(err));
    },
    onSettled: () => {
      qc.invalidateQueries({ queryKey: ["my-devices"] });
      qc.invalidateQueries({ queryKey: ["share-catalog"] });
    },
  });

  if (q.isLoading) {
    return <Loading />;
  }
  if (q.error || !q.data) {
    return <LoadError error={q.error} />;
  }
  const devices = q.data.devices;

  return (
    <div>
      {error && (
        <p className="mb-3 rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-sm text-red-300">
          {error}
        </p>
      )}
      {!error && notice && (
        <p className="mb-3 rounded-md border border-emerald-900 bg-emerald-950/50 px-3 py-2 text-sm text-emerald-300">
          {notice}
        </p>
      )}

      <div className="overflow-hidden rounded-xl border border-zinc-800 bg-zinc-900/50">
        <table className="w-full text-left text-sm">
          <thead>
            <tr className="border-b border-zinc-800 text-xs text-zinc-500">
              <th className="px-4 py-2 font-medium">名字</th>
              <th className="px-4 py-2 font-medium">agent</th>
              <th className="px-4 py-2 font-medium">最近在线</th>
              <th className="px-4 py-2 font-medium">清单上报</th>
              <th className="px-4 py-2 font-medium">操作</th>
            </tr>
          </thead>
          <tbody>
            {devices.map((d) => (
              <DeviceRow
                key={d.id}
                device={d}
                editing={editingId === d.id}
                saving={updateMut.isPending && updateMut.variables?.id === d.id}
                deleting={deleteMut.isPending && deleteMut.variables === d.id}
                onEditStart={() => setEditingId(d.id)}
                onCancel={() => setEditingId(null)}
                onSave={(name) => updateMut.mutate({ id: d.id, name })}
                onSaveError={setError}
                onDelete={() => {
                  if (window.confirm(`移除设备「${d.name}」？它再次运行 lumen watch 时会重新出现。`)) {
                    deleteMut.mutate(d.id);
                  }
                }}
              />
            ))}
          </tbody>
        </table>
        {devices.length === 0 && <EmptyLine text="还没有设备" />}
      </div>
    </div>
  );
}

function DeviceRow({
  device,
  editing,
  saving,
  deleting,
  onEditStart,
  onCancel,
  onSave,
  onSaveError,
  onDelete,
}: {
  device: Device;
  editing: boolean;
  saving: boolean;
  deleting: boolean;
  onEditStart: () => void;
  onCancel: () => void;
  onSave: (name: string) => void;
  onSaveError: (message: string) => void;
  onDelete: () => void;
}) {
  const offline = Date.now() - device.lastSeenAt > OFFLINE_AFTER_MS;

  return (
    <tr className="border-b border-zinc-800 last:border-b-0">
      <td className="px-4 py-2.5">
        {editing ? (
          <RenameForm
            initial={device.name}
            saving={saving}
            onSave={onSave}
            onCancel={onCancel}
            onError={onSaveError}
          />
        ) : (
          <span className="font-medium text-zinc-200">{device.name}</span>
        )}
        <div className="text-xs text-zinc-500">
          {device.platform} · lumen {device.version}
        </div>
      </td>
      <td className="px-4 py-2.5 text-zinc-400">
        {device.agents.length > 0
          ? device.agents.map((a) => AGENT_LABEL[a] ?? a).join("、")
          : "没有受支持的 agent"}
      </td>
      <td className="px-4 py-2.5 text-zinc-400">
        {formatRelativeTime(device.lastSeenAt)}
        {offline && <span className="ml-2 text-xs text-zinc-500">离线</span>}
      </td>
      <td className="px-4 py-2.5 text-zinc-400">
        {device.catalogEnabled ? "开" : "已关闭"}
        {!device.catalogEnabled && (
          <div className="text-xs text-zinc-500">在设备上运行 lumen share on 打开</div>
        )}
      </td>
      <td className="px-4 py-2.5">
        <div className="flex items-center gap-3">
          {!editing && (
            <button
              onClick={onEditStart}
              className="text-xs text-zinc-400 hover:text-zinc-100"
            >
              改名
            </button>
          )}
          <button
            onClick={onDelete}
            disabled={deleting}
            className="text-xs text-red-400 hover:text-red-300 disabled:opacity-50"
          >
            {deleting ? "移除中…" : "移除"}
          </button>
        </div>
      </td>
    </tr>
  );
}

// RenameForm 是行内的改名小表单：Enter 保存，Escape 取消。
function RenameForm({
  initial,
  saving,
  onSave,
  onCancel,
  onError,
}: {
  initial: string;
  saving: boolean;
  onSave: (name: string) => void;
  onCancel: () => void;
  onError: (message: string) => void;
}) {
  const [name, setName] = useState(initial);

  function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const trimmed = name.trim();
    if (trimmed !== "" && trimmed !== initial) {
      // 服务端按字节限长（100 字节 ≈ 33 个中文，UTF-8 一个汉字 3 字节），前端
      // maxLength 只数得字符，先在本地按字节拦下来，别让用户提交后被 400。
      if (new TextEncoder().encode(trimmed).length > 100) {
        onError("名字过长：最多 100 字节（中文约 33 个字）");
        return;
      }
      onSave(trimmed);
    } else {
      onCancel();
    }
  }

  return (
    <form onSubmit={submit}>
      <input
        value={name}
        onChange={(e) => setName(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === "Escape") onCancel();
        }}
        maxLength={100}
        autoFocus
        aria-label="新的设备名"
        className="w-40 rounded-md border border-zinc-700 bg-zinc-950 px-3 py-2 text-sm outline-none focus:border-zinc-500"
      />
      <div className="mt-1 flex gap-3 text-xs">
        <button type="submit" disabled={saving} className="text-zinc-100 hover:underline disabled:opacity-50">
          {saving ? "保存中…" : "保存"}
        </button>
        <button type="button" onClick={onCancel} className="text-zinc-500 hover:text-zinc-300">
          取消
        </button>
      </div>
    </form>
  );
}

// 把服务端错误码翻成中文文案（未知码原样透出，便于排查）。
function describeError(err: unknown): string {
  if (!(err instanceof ApiError)) {
    return err instanceof Error ? err.message : "操作失败";
  }
  switch (err.code) {
    case "bad_request":
      return "请求无效（名字为空或超过 100 字节）";
    case "not_found":
      return "设备不存在（可能已被移除）";
    case "internal":
      return "服务器内部错误";
    default:
      return `操作失败（${err.code}）`;
  }
}
