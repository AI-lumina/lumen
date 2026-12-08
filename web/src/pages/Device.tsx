import { useEffect, useState } from "react";
import type { FormEvent, ReactNode } from "react";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { apiPost, ApiError, fetchMe, type SessionUser } from "../api";
import TopNav from "../components/TopNav";

type Outcome = "idle" | "approved" | "denied";

const CODE_RE = /^[A-HJ-NP-Z2-9]{8}$/; // 服务端生成的 8 位无歧义字符集

export default function Device() {
  // 顶部导航 + 原有居中卡片（页面逻辑不变，只是把导航抽到 TopNav）。
  return (
    <>
      <div className="mx-auto max-w-4xl px-4 pt-6">
        <TopNav />
      </div>
      <DeviceBody />
    </>
  );
}

function DeviceBody() {
  const [params] = useSearchParams();
  const navigate = useNavigate();
  const [me, setMe] = useState<SessionUser | null | undefined>(undefined);
  const [code, setCode] = useState((params.get("code") ?? "").toUpperCase());
  const [outcome, setOutcome] = useState<Outcome>("idle");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  // 登录态探测：undefined = 加载中，null = 未登录
  useEffect(() => {
    fetchMe()
      .then((r) => setMe(r.user))
      .catch(() => setMe(null));
  }, []);

  // 批准成功：终端已拿到 token 继续走，页面稍后自动回首页
  useEffect(() => {
    if (outcome !== "approved") return;
    const t = setTimeout(() => navigate("/", { replace: true }), 2000);
    return () => clearTimeout(t);
  }, [outcome, navigate]);

  const normalized = code.replace(/[^A-Z2-9]/gi, "").toUpperCase();
  const codeValid = CODE_RE.test(normalized);
  const backPath = `/device${normalized ? `?code=${normalized}` : ""}`;

  async function act(action: "approve" | "deny") {
    setBusy(true);
    setError(null);
    try {
      await apiPost(`/api/device/${action}`, { user_code: normalized });
      setOutcome(action === "approve" ? "approved" : "denied");
    } catch (err) {
      setError(
        err instanceof ApiError && err.code === "expired_token"
          ? "代码无效或已过期，请在终端重新发起登录"
          : err instanceof Error
            ? err.message
            : "操作失败",
      );
    } finally {
      setBusy(false);
    }
  }

  function onCodeInput(e: FormEvent<HTMLInputElement>) {
    setOutcome("idle");
    setCode(e.currentTarget.value.toUpperCase());
  }

  if (me === undefined) {
    return <Centered>检查登录状态…</Centered>;
  }

  if (me === null) {
    return (
      <Centered>
        <Card>
          <h1 className="mb-2 text-lg font-semibold">设备授权</h1>
          <p className="mb-4 text-sm text-zinc-400">
            批准终端登录请求前需要先登录 lumen。
          </p>
          <Link
            to={`/login?next=${encodeURIComponent(backPath)}`}
            className="inline-block rounded-md bg-zinc-100 px-4 py-2 text-sm font-medium text-zinc-900 hover:brightness-110"
          >
            去登录
          </Link>
        </Card>
      </Centered>
    );
  }

  if (outcome !== "idle") {
    return (
      <Centered>
        <Card>
          <h1 className="mb-2 text-lg font-semibold">
            {outcome === "approved" ? "已批准" : "已拒绝"}
          </h1>
          <p className="text-sm text-zinc-400">
            {outcome === "approved"
              ? "授权成功，终端将继续；即将返回首页…"
              : "该设备登录请求已被拒绝。"}
          </p>
        </Card>
      </Centered>
    );
  }

  return (
    <Centered>
      <Card>
        <h1 className="mb-1 text-lg font-semibold">设备授权</h1>
        <p className="mb-4 text-sm text-zinc-400">
          终端正在等待授权。请确认下方代码与终端显示一致（{me.username}）。
        </p>
        <input
          value={code}
          onChange={onCodeInput}
          inputMode="text"
          autoComplete="off"
          spellCheck={false}
          maxLength={8}
          placeholder="XXXXXXXX"
          className="mb-4 w-full rounded-md border border-zinc-700 bg-zinc-950 px-3 py-2 text-center font-mono text-2xl tracking-[0.3em] outline-none focus:border-zinc-500"
        />
        {error && (
          <p className="mb-4 rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-sm text-red-300">
            {error}
          </p>
        )}
        <div className="flex gap-3">
          <button
            onClick={() => act("approve")}
            disabled={!codeValid || busy}
            className="flex-1 rounded-md bg-zinc-100 px-4 py-2 text-sm font-medium text-zinc-900 hover:brightness-110 disabled:opacity-40"
          >
            批准
          </button>
          <button
            onClick={() => act("deny")}
            disabled={!codeValid || busy}
            className="flex-1 rounded-md border border-red-900 px-4 py-2 text-sm font-medium text-red-300 hover:bg-red-950/50 disabled:opacity-40"
          >
            拒绝
          </button>
        </div>
      </Card>
    </Centered>
  );
}

function Centered({ children }: { children: ReactNode }) {
  // 导航占了顶部一行，居中区域按剩余视口高度算。
  return (
    <div className="flex min-h-[calc(100vh-6rem)] items-center justify-center px-4">
      {children}
    </div>
  );
}

function Card({ children }: { children: ReactNode }) {
  return (
    <div className="w-full max-w-sm rounded-xl border border-zinc-800 bg-zinc-900 p-8 shadow-lg">
      {children}
    </div>
  );
}
