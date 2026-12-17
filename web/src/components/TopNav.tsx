// 全局顶部导航：品牌 + 各页入口（会话 / 项目 / 共享 / 设备 / 管理员条件项）+ 退出。
// 登录态来自 useQuery(["me"])，与各页共用同一份缓存；未登录时只藏退出与管理。
// children 允许页面把自己的筛选控件放进同一行右侧（例如 List 的搜索与仓库筛选）。
// 「共享」与「设备」都落在 /shares（设备是它的 tab），高亮按 search 参数区分；
// 管理员可见的「客户端」与「管理」都落在 /admin（客户端是它的 devices tab），同理按 search 区分。
// 桌面壳（lumen ui）里多一个「本机」入口（这台设备自己的状态与动作），退出改走壳的
// 注销端点（= lumen logout，所以要点两下确认）。

import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, NavLink, useLocation, useNavigate } from "react-router-dom";
import type { ReactNode } from "react";
import { apiPost, ApiError, fetchMeOptional } from "../api";
import ConfirmButton from "./ConfirmButton";
import { useLoginModal } from "./LoginModal";
import UpdateBanner from "./UpdateBanner";
import { inShell, SHELL_LOGOUT_PATH } from "../shell";
import { appliedTheme, loadTheme, setTheme, type Theme } from "../theme";

const itemCls = (active: boolean) =>
  `rounded-md px-2.5 py-1.5 text-sm transition-colors ${
    active
      ? "bg-zinc-100 font-medium text-zinc-900"
      : "border border-zinc-700 text-zinc-300 hover:border-zinc-500 hover:text-zinc-100"
  }`;

const logoutCls =
  "rounded-md border border-zinc-700 px-2.5 py-1.5 text-sm text-zinc-300 transition-colors hover:border-zinc-500 hover:text-zinc-100";
const logoutConfirmCls =
  "rounded-md border border-red-700 bg-red-950/40 px-2.5 py-1.5 text-sm text-red-300 transition-colors hover:border-red-500";

export default function TopNav({ children }: { children?: ReactNode }) {
  const meQ = useQuery({ queryKey: ["me"], queryFn: fetchMeOptional, retry: false });
  const { openLoginModal, toast } = useLoginModal();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const location = useLocation();
  const [logoutErr, setLogoutErr] = useState<string | null>(null);
  const [loggingOut, setLoggingOut] = useState(false);

  // 主题切换：按钮即时翻转 <html> 的 .light 类；桌面壳里同时写 settings.json
  // （跨启动记忆，loadTheme 在应用启动时已应用过一次），网页形态只在标签页内记住。
  const [theme, setThemeState] = useState<Theme>(appliedTheme());
  useEffect(() => {
    void loadTheme().then(setThemeState);
  }, []);
  function toggleTheme() {
    const next: Theme = theme === "dark" ? "light" : "dark";
    setTheme(next);
    setThemeState(next);
  }

  // 会话页含列表（/）与详情（/t/:id），共用同一会话工作台布局。
  const onSessions = location.pathname === "/" || location.pathname.startsWith("/t/");
  // /shares 页内按 ?tab= 区分「共享」与「设备」的选中态。
  const onShares = location.pathname === "/shares";
  const devicesActive = onShares && location.search.includes("tab=devices");
  // /admin 页内按 ?tab=devices 区分顶栏「客户端」与「管理」的选中态。
  const onAdmin = location.pathname === "/admin";
  const adminClientsActive =
    onAdmin && new URLSearchParams(location.search).get("tab") === "devices";

  // 退出登录：桌面壳内解绑设备并清除用户令牌（后台采集继续按设备运行），清空缓存后原地切回
  // 未登录设备视角；服务器网页版仍吊销会话并跳回 /login。
  async function onLogout() {
    setLogoutErr(null);
    setLoggingOut(true);
    try {
      await apiPost(inShell ? SHELL_LOGOUT_PATH : "/api/auth/logout");
    } catch (err) {
      if (inShell && err instanceof ApiError && err.code === "watcher_running") {
        setLogoutErr(err.humanMessage || "后台采集未能停止，请稍后重试");
        setLoggingOut(false);
        return;
      }
      // 会话已失效也继续清理本地状态
    }
    if (inShell) {
      try {
        queryClient.removeQueries({ type: "inactive" });
        await queryClient.resetQueries();
      } finally {
        setLoggingOut(false);
      }
      return;
    }
    setLoggingOut(false);
    queryClient.clear();
    navigate("/login", { replace: true });
  }

  const isAdmin = meQ.data?.user.role === "admin";

  return (
    <div className="mb-4">
      <div className="flex flex-wrap items-center gap-2">
        <NavLink to="/" className="mr-2 text-xl font-semibold tracking-tight text-zinc-100">
          lumen
        </NavLink>
        <nav className="flex flex-wrap items-center gap-2">
          <NavLink to="/" end className={() => itemCls(onSessions)}>
            会话
          </NavLink>
          <NavLink to="/projects" className={({ isActive }) => itemCls(isActive)}>
            项目
          </NavLink>
          <NavLink to="/experts" className={({ isActive }) => itemCls(isActive)}>
            专家
          </NavLink>
          <NavLink to="/stats" className={({ isActive }) => itemCls(isActive)}>
            统计
          </NavLink>
          <NavLink to="/shares" className={() => itemCls(onShares && !devicesActive)}>
            共享
          </NavLink>
          <Link to="/shares?tab=devices" className={itemCls(devicesActive)}>
            设备
          </Link>
          {inShell && (
            <NavLink to="/local" className={({ isActive }) => itemCls(isActive)}>
              本机
            </NavLink>
          )}
          {isAdmin && (
            <>
              <Link to="/admin?tab=devices" className={itemCls(adminClientsActive)}>
                客户端
              </Link>
              <NavLink to="/admin" className={() => itemCls(onAdmin && !adminClientsActive)}>
                管理
              </NavLink>
            </>
          )}
        </nav>
        <div className="ml-auto flex flex-wrap items-center gap-2">
          {children}
          {loggingOut && (
            <span className="text-xs text-zinc-400">正在退出…</span>
          )}
          {logoutErr && (
            <span title={logoutErr} className="max-w-64 truncate text-xs text-red-400">
              {logoutErr}
            </span>
          )}
          {inShell && <UpdateBanner />}
          <button
            type="button"
            onClick={toggleTheme}
            title={theme === "dark" ? "切换到亮色主题" : "切换到深色主题"}
            className="rounded-md border border-zinc-700 px-2 py-1.5 text-sm leading-none text-zinc-300 transition-colors hover:border-zinc-500 hover:text-zinc-100"
          >
            {theme === "dark" ? "☀️" : "🌙"}
          </button>
          {meQ.data?.user ? (
            <>
              <span
                className="max-w-32 truncate rounded-md border border-zinc-800 bg-zinc-900/60 px-2 py-1 text-xs text-zinc-400"
                title={meQ.data.user.username}
              >
                {meQ.data.user.username}
              </span>
              {inShell ? (
                <ConfirmButton
                  onConfirm={onLogout}
                  confirmLabel="确认退出？"
                  confirmClassName={logoutConfirmCls}
                  className={logoutCls}
                  disabled={loggingOut}
                  title={`退出 ${meQ.data.user.username}（解绑当前设备，后台采集将继续按设备运行）`}
                >
                  退出
                </ConfirmButton>
              ) : (
                <button
                  type="button"
                  onClick={onLogout}
                  title={`退出 ${meQ.data.user.username}`}
                  className={logoutCls}
                >
                  退出
                </button>
              )}
            </>
          ) : (
            inShell &&
            !meQ.isLoading && (
              <button
                type="button"
                onClick={openLoginModal}
                className="rounded-md bg-zinc-100 px-3 py-1.5 text-sm font-medium text-zinc-900 transition-all hover:brightness-110"
              >
                登录
              </button>
            )
          )}
        </div>
      </div>
      {toast && (
        <div
          role="status"
          className="mt-2 rounded-md border border-emerald-800 bg-emerald-950/50 px-3 py-2 text-xs text-emerald-300"
        >
          {toast}
        </div>
      )}
    </div>
  );
}
