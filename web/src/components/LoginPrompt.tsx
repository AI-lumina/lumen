// 轻量登录引导卡片：用于桌面壳未登录访问团队协作/管理页面时，替代红字报错。
// 壳内点击「立即登录」打开全局 LoginModal；网页版导航到 /login。

import { useLocation, useNavigate } from "react-router-dom";
import { inShell } from "../shell";
import { useLoginModal } from "./LoginModal";

export default function LoginPrompt({
  title = "登录后可使用此功能",
  description = "登录后将绑定本机设备，并解锁团队协作、资源共享与管理功能。",
}: {
  title?: string;
  description?: string;
}) {
  const { openLoginModal } = useLoginModal();
  const navigate = useNavigate();
  const location = useLocation();

  function onLoginClick() {
    if (inShell) {
      openLoginModal();
      return;
    }
    const next = encodeURIComponent(location.pathname + location.search);
    navigate(`/login?next=${next}`);
  }

  return (
    <div className="mx-auto my-12 max-w-md rounded-xl border border-zinc-800 bg-zinc-900/60 p-8 text-center">
      <h2 className="text-base font-semibold text-zinc-100">{title}</h2>
      <p className="mt-2 text-sm leading-6 text-zinc-400">{description}</p>
      <button
        type="button"
        onClick={onLoginClick}
        className="mt-5 rounded-md bg-zinc-100 px-4 py-2 text-sm font-medium text-zinc-900 transition-all hover:brightness-110"
      >
        立即登录
      </button>
    </div>
  );
}
