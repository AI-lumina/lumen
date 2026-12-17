// 全局登录弹窗与上下文（桌面壳右上角「登录」与各团队协作页的「立即登录」共用）。
// 登录成功后自动绑定本机设备并认领未绑定期间采集的会话，清缓存后原地刷新当前页。

import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useRef,
  useState,
  type FormEvent,
  type ReactNode,
} from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api, apiPost, ApiError, type SessionUser } from "../api";
import {
  inShell,
  lastServer,
  rememberServer,
  shellHost,
  SHELL_INFO_PATH,
  SHELL_LOGIN_PATH,
  type ShellInfo,
} from "../shell";

interface LoginModalContextValue {
  openLoginModal: () => void;
  closeLoginModal: () => void;
  toast: string | null;
}

const LoginModalContext = createContext<LoginModalContextValue>({
  openLoginModal: () => {},
  closeLoginModal: () => {},
  toast: null,
});

export function useLoginModal(): LoginModalContextValue {
  return useContext(LoginModalContext);
}

const inputCls =
  "w-full rounded-md border border-zinc-700 bg-zinc-950 px-3 py-2 text-sm text-zinc-100 outline-none focus:border-zinc-500";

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

interface ShellLoginResponse {
  ok?: boolean;
  host?: string;
  user?: SessionUser;
  claimedTranscripts?: number;
}

export function LoginModalProvider({ children }: { children: ReactNode }) {
  const [open, setOpen] = useState(false);
  const [toast, setToast] = useState<string | null>(null);
  const toastTimerRef = useRef<number | null>(null);

  const showToast = useCallback((msg: string) => {
    if (toastTimerRef.current !== null) {
      window.clearTimeout(toastTimerRef.current);
    }
    setToast(msg);
    toastTimerRef.current = window.setTimeout(() => {
      setToast(null);
      toastTimerRef.current = null;
    }, 5000);
  }, []);

  useEffect(() => {
    return () => {
      if (toastTimerRef.current !== null) {
        window.clearTimeout(toastTimerRef.current);
      }
    };
  }, []);

  const openLoginModal = useCallback(() => {
    setOpen(true);
  }, []);

  const closeLoginModal = useCallback(() => {
    setOpen(false);
  }, []);

  return (
    <LoginModalContext.Provider value={{ openLoginModal, closeLoginModal, toast }}>
      {children}
      {open && (
        <LoginModalDialog
          onClose={closeLoginModal}
          onSuccess={(msg) => {
            closeLoginModal();
            showToast(msg);
          }}
        />
      )}
    </LoginModalContext.Provider>
  );
}

function LoginModalDialog({
  onClose,
  onSuccess,
}: {
  onClose: () => void;
  onSuccess: (toastMsg: string) => void;
}) {
  const queryClient = useQueryClient();
  const usernameRef = useRef<HTMLInputElement | null>(null);
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const shellQ = useQuery({
    queryKey: ["shell"],
    queryFn: () => api<ShellInfo>(SHELL_INFO_PATH),
    enabled: inShell,
    retry: false,
    staleTime: 30_000,
  });

  const initialHost = inShell
    ? lastServer() || shellQ.data?.host || shellHost || shellQ.data?.defaultHost || ""
    : "";
  const [server, setServer] = useState(initialHost);
  const [serverTouched, setServerTouched] = useState(false);
  const [editingServer, setEditingServer] = useState(() => !initialHost);

  // shell 信息异步到达后，若用户未手动改动且栏位为空则自动补填，并默认折叠
  const resolvedShellHost = shellQ.data?.host || shellQ.data?.defaultHost || "";
  useEffect(() => {
    if (!inShell || serverTouched || !resolvedShellHost) return;
    setServer((cur) => {
      if (cur) return cur;
      setEditingServer(false);
      return resolvedShellHost;
    });
  }, [resolvedShellHost, serverTouched]);

  // 弹窗打开时自动聚焦用户名输入框
  useEffect(() => {
    usernameRef.current?.focus();
  }, []);

  // 按 ESC 关闭弹窗（提交中不可关闭）
  useEffect(() => {
    function onKeyDown(e: KeyboardEvent) {
      if (e.key === "Escape" && !busy) {
        onClose();
      }
    }
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [busy, onClose]);

  async function onSubmit(e: FormEvent) {
    e.preventDefault();
    if (busy) return;
    setBusy(true);
    setError(null);
    try {
      const host = server.trim();
      const res = await apiPost<ShellLoginResponse>(SHELL_LOGIN_PATH, {
        host,
        username: username.trim(),
        password,
      });
      if (res.host || host) {
        rememberServer(res.host || host);
      }
      queryClient.removeQueries({ type: "inactive" });
      await queryClient.resetQueries();

      const claimed = res.claimedTranscripts ?? 0;
      const msg =
        claimed > 0
          ? `登录成功，已绑定本机设备并归属 ${claimed} 条历史会话`
          : "登录成功，已绑定本机设备";
      onSuccess(msg);
    } catch (err) {
      setError(describeLoginError(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div
      role="dialog"
      aria-modal="true"
      aria-labelledby="login-modal-title"
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 px-4"
      onClick={(e) => {
        if (e.target === e.currentTarget && !busy) onClose();
      }}
    >
      <div className="w-full max-w-sm rounded-xl border border-zinc-800 bg-zinc-900 p-6 shadow-xl">
        <div className="mb-1 flex items-center justify-between gap-2">
          <h2 id="login-modal-title" className="text-lg font-semibold tracking-tight text-zinc-100">
            登录 lumen
          </h2>
          <button
            type="button"
            onClick={onClose}
            disabled={busy}
            aria-label="关闭登录弹窗"
            className="rounded px-1.5 py-0.5 text-sm text-zinc-500 transition-colors hover:text-zinc-200 disabled:opacity-40"
          >
            ✕
          </button>
        </div>
        <p className="mb-5 text-xs leading-5 text-zinc-400">
          登录后将绑定本机设备，并把未绑定期间采集的会话归属到你的账号
        </p>

        <form onSubmit={onSubmit} className="space-y-4">
          {inShell && (
            <div>
              {!editingServer && server.trim() ? (
                <div className="flex items-center justify-between gap-2 rounded-md border border-zinc-800 bg-zinc-950/60 px-3 py-2 text-xs">
                  <span className="min-w-0 truncate text-zinc-400" title={server}>
                    服务器：<span className="font-mono text-zinc-200">{server}</span>
                  </span>
                  <button
                    type="button"
                    disabled={busy}
                    onClick={() => setEditingServer(true)}
                    className="shrink-0 text-sky-400 hover:underline disabled:opacity-40"
                  >
                    修改
                  </button>
                </div>
              ) : (
                <div>
                  <div className="mb-1 flex items-center justify-between">
                    <label htmlFor="modal-server" className="block text-sm text-zinc-400">
                      服务器地址
                    </label>
                    {server.trim() && (
                      <button
                        type="button"
                        onClick={() => setEditingServer(false)}
                        className="text-xs text-zinc-500 hover:text-zinc-300"
                      >
                        收起
                      </button>
                    )}
                  </div>
                  <input
                    id="modal-server"
                    type="text"
                    inputMode="url"
                    spellCheck={false}
                    autoComplete="url"
                    value={server}
                    onChange={(e) => {
                      setServerTouched(true);
                      setServer(e.target.value);
                    }}
                    placeholder={shellQ.data?.defaultHost || "https://lumen.example.com"}
                    className={inputCls}
                  />
                </div>
              )}
            </div>
          )}

          <div>
            <label htmlFor="modal-username" className="mb-1 block text-sm text-zinc-400">
              用户名
            </label>
            <input
              ref={usernameRef}
              id="modal-username"
              autoComplete="username"
              required
              value={username}
              onChange={(e) => setUsername(e.target.value)}
              className={inputCls}
            />
          </div>

          <div>
            <label htmlFor="modal-password" className="mb-1 block text-sm text-zinc-400">
              密码
            </label>
            <input
              id="modal-password"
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

          <div className="flex items-center justify-end gap-2 pt-1">
            <button
              type="button"
              onClick={onClose}
              disabled={busy}
              className="rounded-md border border-zinc-700 px-3 py-2 text-sm text-zinc-300 transition-colors hover:border-zinc-500 hover:text-zinc-100 disabled:opacity-50"
            >
              取消
            </button>
            <button
              type="submit"
              disabled={busy}
              className="rounded-md bg-zinc-100 px-4 py-2 text-sm font-medium text-zinc-900 hover:brightness-110 disabled:opacity-50"
            >
              {busy ? "登录中…" : "登录"}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
