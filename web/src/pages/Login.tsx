import { useEffect, useState } from "react";
import type { FormEvent } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useNavigate, useSearchParams } from "react-router-dom";
import { api, apiPost, ApiError } from "../api";
import {
  inShell,
  lastServer,
  rememberServer,
  shellHost,
  SHELL_INFO_PATH,
  SHELL_LOGIN_PATH,
} from "../shell";

// 壳信息（GET /api/shell，只在桌面壳里有这个端点）：登录页只用到内置默认地址。
interface ShellInfo {
  shell: boolean;
  defaultHost?: string;
}

const inputCls =
  "w-full rounded-md border border-zinc-700 bg-zinc-950 px-3 py-2 text-sm outline-none focus:border-zinc-500";

// 壳内登录失败的文案：错误码之外壳都会附一句人话（humanMessage），有就用它。
const SHELL_LOGIN_ERRORS: Record<string, string> = {
  server_unreachable: "连不上服务器",
  bad_server_address: "服务器地址不对",
  username_password_required: "请填写用户名和密码",
  save_auth_failed: "登录成功，但保存本机凭据失败",
};

function describeLoginError(err: unknown): string {
  if (err instanceof ApiError) {
    if (err.code === "invalid_credentials") return "用户名或密码错误";
    if (inShell) return err.humanMessage || SHELL_LOGIN_ERRORS[err.code] || err.describe();
  }
  return err instanceof Error ? err.message : "登录失败";
}

export default function Login() {
  const [params] = useSearchParams();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  // 桌面壳里多一栏「服务器地址」：这台设备要登录到哪台 lumen-server。预填顺序：
  // 本次启动内上次用过的 → 设备当前配置的（data-lumen-host）→ 壳的内置默认地址。
  // 服务器网页上没有这一栏，也没有这个端点。
  const [server, setServer] = useState(() => (inShell ? lastServer() || shellHost : ""));
  const defaultHost = useQuery({
    queryKey: ["shell"],
    queryFn: () => api<ShellInfo>(SHELL_INFO_PATH),
    enabled: inShell,
    retry: false,
    // 这个查询只取一次默认地址，登录态变化后不自动重取
    staleTime: Infinity,
    select: (s) => s.defaultHost ?? "",
  }).data;
  // 内置默认地址到了、而栏位还空着（前两种都没有）才填；不盖用户已经输入的。
  useEffect(() => {
    if (defaultHost) setServer((cur) => cur || defaultHost);
  }, [defaultHost]);

  async function onSubmit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError(null);
    try {
      // 壳里登录 = `lumen login`：向服务器换 token 并存成本机凭据（token 进系统
      // 凭据库），后台采集随之可用。服务器网页上是原来的会话 Cookie 登录。
      const host = server.trim();
      if (inShell) {
        const res = await apiPost<{ host?: string }>(SHELL_LOGIN_PATH, { host, username, password });
        rememberServer(res.host || host);
      } else {
        await apiPost("/api/auth/password/login", { username, password });
      }
      // 登录成功后清掉旧的登录态缓存，确保顶栏（含管理员「客户端」「管理」入口）立即按新角色刷新。
      queryClient.removeQueries({ queryKey: ["me"] });
      // 仅接受站内相对路径，防开放重定向
      const next = params.get("next");
      const target = next && next.startsWith("/") && !next.startsWith("//") ? next : "/";
      navigate(target, { replace: true });
    } catch (err) {
      setError(describeLoginError(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="flex min-h-screen items-center justify-center px-4">
      <div className="w-full max-w-sm rounded-xl border border-zinc-800 bg-zinc-900 p-8 shadow-lg">
        <h1 className="mb-1 text-xl font-semibold tracking-tight">lumen</h1>
        <p className="mb-6 text-sm text-zinc-500">登录以查看团队 AI 会话</p>
        <form onSubmit={onSubmit} className="space-y-4">
          {inShell && (
            <div>
              <label htmlFor="server" className="mb-1 block text-sm text-zinc-400">
                服务器地址
              </label>
              <input
                id="server"
                type="text"
                inputMode="url"
                spellCheck={false}
                autoComplete="url"
                value={server}
                onChange={(e) => setServer(e.target.value)}
                placeholder={defaultHost || "https://lumen.example.com"}
                className={inputCls}
              />
              <p className="mt-1.5 text-xs text-zinc-600">
                留空沿用上次的地址。默认值来自可编辑的{" "}
                <code className="text-zinc-500">defaults.json</code>
                （设备配置目录或安装目录）；登录即把这台设备登录到该服务器（等同{" "}
                <code className="text-zinc-500">lumen login</code>），后台会话采集随之可用。
              </p>
            </div>
          )}
          <div>
            <label htmlFor="username" className="mb-1 block text-sm text-zinc-400">
              用户名
            </label>
            <input
              id="username"
              autoComplete="username"
              required
              value={username}
              onChange={(e) => setUsername(e.target.value)}
              className={inputCls}
            />
          </div>
          <div>
            <label htmlFor="password" className="mb-1 block text-sm text-zinc-400">
              密码
            </label>
            <input
              id="password"
              type="password"
              autoComplete="current-password"
              required
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              className={inputCls}
            />
          </div>
          {error && (
            <p className="rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-sm text-red-300">
              {error}
            </p>
          )}
          <button
            type="submit"
            disabled={busy}
            className="w-full rounded-md bg-zinc-100 px-3 py-2 text-sm font-medium text-zinc-900 hover:brightness-110 disabled:opacity-50"
          >
            {busy ? "登录中…" : "登录"}
          </button>
        </form>
        {/* 服务器网页上显示站点地址；壳里的主机名是每次启动随机的，对用户没有意义。 */}
        <p className="mt-6 text-center text-xs text-zinc-600">
          {inShell ? "桌面客户端" : window.location.host}
        </p>
      </div>
    </div>
  );
}
