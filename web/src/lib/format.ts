// 展示格式化小工具（列表页/详情页共用）。

export function formatRelativeTime(ms: number): string {
  const diff = Date.now() - ms;
  const MIN = 60_000;
  const HOUR = 60 * MIN;
  const DAY = 24 * HOUR;
  if (diff < MIN) return "刚刚";
  if (diff < HOUR) return `${Math.floor(diff / MIN)} 分钟前`;
  if (diff < DAY) return `${Math.floor(diff / HOUR)} 小时前`;
  if (diff < 30 * DAY) return `${Math.floor(diff / DAY)} 天前`;
  return formatDateTime(ms);
}

export function formatDateTime(ms: number): string {
  const d = new Date(ms);
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

// YYYY-MM-DD（本地时区；表格的日期列用）。
export function formatDate(ms: number): string {
  return formatDateTime(ms).slice(0, 10);
}

// ms ↔ date input 的 "YYYY-MM-DD"（本地时区；TaskForm / TaskDrawer 共用）。
export function toDateInputValue(ms: number | null | undefined): string {
  if (!ms) return "";
  const d = new Date(ms);
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
}
export function fromDateInputValue(s: string): number {
  if (!s) return 0;
  const [y, m, d] = s.split("-").map(Number);
  if (!y || !m || !d) return 0;
  return new Date(y, m - 1, d).getTime();
}

// 1.2k / 3.4M 风格的 token 数
export function formatTokens(n: number): string {
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(1)}M`;
  if (n >= 1_000) return `${(n / 1_000).toFixed(1)}k`;
  return String(n);
}

export function formatCost(usd: number): string {
  if (usd > 0 && usd < 0.01) return `$${usd.toFixed(4)}`;
  return `$${usd.toFixed(2)}`;
}

// 工具输出渲染的字符截断上限（MB 级输出不进 DOM）。
export const MAX_RENDER_CHARS = 100_000;

export function clampOutput(
  s: string,
  max = MAX_RENDER_CHARS,
): { text: string; truncated: boolean } {
  if (s.length <= max) return { text: s, truncated: false };
  return { text: s.slice(0, max), truncated: true };
}

/** 会话作者展示标签：优先用户名，未绑定时回退到设备名。 */
export function transcriptAuthorLabel(
  username?: string | null,
  deviceName?: string | null,
): string {
  if (username && username.trim()) return username;
  if (deviceName && deviceName.trim()) return `未绑定 · ${deviceName.trim()}`;
  return "未绑定设备";
}
