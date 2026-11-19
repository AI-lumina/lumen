// 统一 fetch 封装：带 cookie、JSON 编解码、401 时跳转登录页。
// /login 与 /device 豁免跳转（登录失败/未登录的 device 页自行处理）。

export class ApiError extends Error {
  constructor(
    public status: number,
    public code: string,
  ) {
    super(`api: ${status} ${code}`);
  }
}

const EXEMPT_401 = /^\/(login|device)\b/;

export async function api<T>(path: string, init?: RequestInit): Promise<T> {
  const resp = await fetch(path, {
    credentials: "include",
    ...init,
    headers: {
      ...(init?.body ? { "Content-Type": "application/json" } : {}),
      ...init?.headers,
    },
  });
  if (resp.status === 401 && !EXEMPT_401.test(window.location.pathname)) {
    const next = encodeURIComponent(
      window.location.pathname + window.location.search,
    );
    window.location.assign(`/login?next=${next}`);
  }
  const data: unknown = await resp.json().catch(() => null);
  if (!resp.ok) {
    const code =
      data && typeof data === "object" && "error" in data
        ? String((data as { error: unknown }).error)
        : `http_${resp.status}`;
    throw new ApiError(resp.status, code);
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

export function fetchMe(): Promise<{ user: SessionUser }> {
  return api<{ user: SessionUser }>("/api/me");
}
