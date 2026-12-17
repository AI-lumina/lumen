// 客户端自更新的类型定义、/api/update* 端点封装与纯函数辅助。
// 字段名与 internal/uiconsole/update.go 中的 UpdateSnapshot / UpdateSettingsView 逐一对齐。

import { api, apiPost } from "../api";

export type UpdateState =
  | "idle"
  | "checking"
  | "latest"
  | "found"
  | "downloading"
  | "ready"
  | "available"
  | "blocked"
  | "error";

export interface UpdateSettings {
  autoCheck: boolean;
  autoDownload: boolean;
  everyMinutes: number;
  mirror: string;
  proxy: string;
}

export interface UpdateBlocked {
  version: string;
  error: string;
  policy?: boolean;
  at: string;
}

export interface UpdateSnapshot {
  state: UpdateState;
  current: string;
  commit: string;
  latest: string;
  notes: string;
  url: string;
  size: number;
  done: number;
  total: number;
  step: string;
  speed: number;
  stuck: string;
  stuckDir: string;
  error: string;
  retry: boolean;
  network: boolean;
  mirror: string;
  quiet: boolean;
  restarting: boolean;
  replacedExternally: boolean;
  blocked: UpdateBlocked | null;
  checkedAt: number;
  settings: UpdateSettings;
}

export const UPDATE_QUERY_KEY = ["local", "update"] as const;

export function fetchUpdate(): Promise<UpdateSnapshot> {
  return api<UpdateSnapshot>("/api/update");
}

export function triggerUpdateCheck(opts?: {
  download?: boolean;
  direct?: boolean;
}): Promise<UpdateSnapshot> {
  return apiPost<UpdateSnapshot>("/api/update/check", opts ?? {});
}

export function triggerUpdateRestart(): Promise<{ ok: boolean }> {
  return apiPost<{ ok: boolean }>("/api/update/restart", {});
}

export function dismissUpdatePill(): Promise<{ ok: boolean }> {
  return apiPost<{ ok: boolean }>("/api/update/dismiss", {});
}

export function saveUpdateSettings(
  settings: Partial<UpdateSettings>,
): Promise<UpdateSnapshot> {
  return apiPost<UpdateSnapshot>("/api/update/settings", settings);
}

/** 顶栏是否显示更新胶囊：downloading 无视 quiet；ready / found / available 仅在未静默时显示。 */
export function shouldShowPill(s?: UpdateSnapshot): boolean {
  if (!s) return false;
  if (s.state === "downloading") return true;
  if (s.quiet) return false;
  return s.state === "ready" || s.state === "found" || s.state === "available";
}

/** 根据更新状态决定轮询间隔：活跃态或重启中 1s，其余 60s。 */
export function pollIntervalMs(state?: UpdateState, restarting?: boolean): number {
  if (restarting || state === "checking" || state === "downloading") {
    return 1_000;
  }
  return 60_000;
}

export function formatBytes(n: number): string {
  if (!Number.isFinite(n) || n <= 0) return "0 B";
  const KB = 1024;
  const MB = KB * 1024;
  const GB = MB * 1024;
  if (n < KB) return `${Math.round(n)} B`;
  if (n < MB) return `${(n / KB).toFixed(1)} KB`;
  if (n < GB) return `${(n / MB).toFixed(1)} MB`;
  return `${(n / GB).toFixed(2)} GB`;
}

export function formatSpeed(bytesPerSec?: number): string {
  if (!bytesPerSec || !Number.isFinite(bytesPerSec) || bytesPerSec <= 0) return "";
  return `${formatBytes(bytesPerSec)}/s`;
}

export function formatStep(step?: string): string {
  switch (step) {
    case "download":
      return "正在下载";
    case "retry":
      return "连接中断，等待重试";
    case "verify":
      return "正在校验 SHA-256";
    case "unpack":
      return "正在解包";
    default:
      return "";
  }
}

export function downloadPercent(done?: number, total?: number): number {
  if (!done || !total || !Number.isFinite(done) || !Number.isFinite(total)) return 0;
  if (done <= 0 || total <= 0) return 0;
  return Math.min(100, Math.max(0, Math.round((done / total) * 100)));
}

/** 规范版本号标签：确保形如 vX.Y.Z 且不出现 vv；非数字开头的字面值（如 dev）保持原样。 */
export function formatVersionTag(v?: string): string {
  const trimmed = (v ?? "").trim();
  if (!trimmed) return "";
  const m = trimmed.match(/^[vV]*(\d.*)$/);
  return m ? `v${m[1]}` : trimmed;
}

/** 校验外链 URL：仅放行 http:// 与 https://，阻止 javascript:/data:/file: 及相对路径。 */
export function safeExternalUrl(raw?: string): string | null {
  const trimmed = (raw ?? "").trim();
  if (!trimmed) return null;
  try {
    const u = new URL(trimmed);
    if (u.protocol === "https:" || u.protocol === "http:") {
      return u.href;
    }
    return null;
  } catch {
    return null;
  }
}

/** 状态中文标签。 */
export function describeUpdateState(s: UpdateSnapshot): string {
  if (s.restarting) return "正在重启更新";
  switch (s.state) {
    case "idle":
      return "尚未检查";
    case "checking":
      return "正在检查更新";
    case "latest":
      return "已是最新版本";
    case "found":
      return "发现新版本";
    case "downloading":
      return "正在下载更新";
    case "ready":
      return s.replacedExternally ? "已由外部更新，待重启生效" : "新版本已就绪";
    case "available":
      return "发现新版本（需手动更新）";
    case "blocked":
      return "新版本启动被阻止";
    case "error":
      return "更新出错";
  }
}
