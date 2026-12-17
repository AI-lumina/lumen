// 统一 fetch 封装：带 cookie、JSON 编解码、401 时跳转登录页。
// /login 与 /device 豁免跳转（登录失败/未登录的 device 页自行处理）。
//
// 桌面壳（lumen ui）里同一份代码不改请求地址：壳的本机界面服务把 /api/… 代理到
// 服务器并带上这台设备的凭据（internal/uiconsole）。这里只为壳多认一种失败——
// 壳的门卫把「凭据没了」的接口请求掩蔽成 404，并带上 X-Lumen-Shell-Session: expired
// 这个标记；上游（服务端）自己的 404 没有这个头（服务端版本旧、缺接口时就是它），
// 必须按普通错误处理，不能误判成壳会话失效。

import { inShell } from "./shell";

const SHELL_SESSION_HEADER = "X-Lumen-Shell-Session";

export class ApiError extends Error {
  constructor(
    public status: number,
    public code: string,
    // 服务端在 validation_failed / attachment_rejected 时附带的 detail
    //（[{field,reason}] 或 {reason,line?}），其余错误缺省。
    public detail?: unknown,
    // 壳的本机端点在 error 码之外附带的人话说明（{"error":…,"message":…}）。
    public humanMessage?: string,
  ) {
    super(`api: ${status} ${code}`);
  }

  /** 给人看的说明：有 message 用 message，没有就是「状态码 + 错误码」。 */
  describe(): string {
    return this.humanMessage || `${this.code}（HTTP ${this.status}）`;
  }
}

const EXEMPT_401 = /^\/(login|device)\b/;

export async function api<T>(path: string, init?: RequestInit): Promise<T> {
  const resp = await fetch(path, {
    credentials: "include",
    ...init,
    headers: {
      ...(init?.body && !(init.body instanceof FormData)
        ? { "Content-Type": "application/json" }
        : {}),
      ...init?.headers,
    },
  });
  if (!inShell && resp.status === 401 && !EXEMPT_401.test(window.location.pathname)) {
    const next = encodeURIComponent(
      window.location.pathname + window.location.search,
    );
    window.location.assign(`/login?next=${next}`);
  }
  const data: unknown = await resp.json().catch(() => null);
  if (resp.status === 404 && inShell && resp.headers.get(SHELL_SESSION_HEADER) === "expired") {
    // 壳的掩蔽 404：这个页面的凭据已经失效（壳重启过，这是上一次留下的标签页）。
    // 去壳的「会话已失效」页说清楚该怎么办，而不是满屏「加载失败」。
    window.location.replace("/expired");
    throw new ApiError(404, "shell_session_expired");
  }
  if (!resp.ok) {
    const obj = data && typeof data === "object" ? (data as Record<string, unknown>) : null;
    // 纯文本 404 只可能来自「路由不存在」：服务端 chi 的默认应答（handlers 自己的
    // 404 都是 JSON）。单独给一个码，页面可以据此提示版本不一致而不是「刷新重试」。
    const missingEndpoint = resp.status === 404 && data === null;
    const code = obj && "error" in obj ? String(obj.error) : missingEndpoint ? "endpoint_missing" : `http_${resp.status}`;
    const msg =
      obj && "message" in obj && typeof obj.message === "string" ? obj.message : undefined;
    // 服务端自己的 404（纯文本）多半是接口不存在：客户端比服务端新，或者反代没
    // 转到新版本。说清楚原因，别让它看起来像页面坏了。
    const hint = missingEndpoint
      ? inShell
        ? "服务器没有这个接口：客户端与服务端版本可能不一致，先升级服务端（lumen-server）"
        : "服务器没有这个接口（客户端与服务端版本可能不一致）"
      : undefined;
    throw new ApiError(resp.status, code, obj?.detail, msg ?? hint);
  }
  return data as T;
}

export function apiPost<T>(path: string, body?: unknown): Promise<T> {
  return api<T>(path, {
    method: "POST",
    body: body === undefined ? undefined : JSON.stringify(body),
  });
}

export interface SessionUser {
  id: string;
  username: string;
  displayName: string | null;
  email: string | null;
  role: string;
}

// GET /api/me → handleMe。visibilitySince 是管理员设置的查看时间下限（unix 毫秒；
// null = 未设置）：普通用户只能看到该时间之后活跃的会话，管理员不受影响。
export interface MeResponse {
  user: SessionUser;
  visibilitySince: number | null;
}

export function isLoginRequiredError(err: unknown): boolean {
  return (
    err instanceof ApiError &&
    err.status === 401 &&
    (err.code === "user_login_required" ||
      err.code === "unauthorized" ||
      err.code === "not_logged_in")
  );
}

export function isServerNotConfiguredError(err: unknown): boolean {
  return err instanceof ApiError && err.status === 400 && err.code === "server_not_configured";
}

export function fetchMe(): Promise<MeResponse> {
  return api<MeResponse>("/api/me");
}

/** 桌面壳内未登录（401）或未配服务器（400）时静默返回 null，避免页面报红或重试；非壳形态保持原行为。 */
export async function fetchMeOptional(): Promise<MeResponse | null> {
  try {
    return await fetchMe();
  } catch (err) {
    if (inShell && (isLoginRequiredError(err) || isServerNotConfiguredError(err))) {
      return null;
    }
    throw err;
  }
}
