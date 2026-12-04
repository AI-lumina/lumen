// 全局顶部导航：品牌 + 各页入口（会话 / 项目 / 共享 / 设备 / 管理员条件项）+ 退出。
// 登录态来自 useQuery(["me"])，与各页共用同一份缓存；未登录时只藏退出与管理。
// children 允许页面把自己的筛选控件放进同一行右侧（例如 List 的搜索与仓库筛选）。
// 「共享」与「设备」都落在 /shares（设备是它的 tab），高亮按 search 参数区分。

import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, NavLink, useLocation, useNavigate } from "react-router-dom";
import type { ReactNode } from "react";
import { apiPost, fetchMe } from "../api";

const itemCls = (active: boolean) =>
  `rounded-md px-2.5 py-1.5 text-sm transition-colors ${
    active
      ? "bg-zinc-100 font-medium text-zinc-900"
      : "border border-zinc-700 text-zinc-300 hover:border-zinc-500 hover:text-zinc-100"
  }`;

export default function TopNav({ children }: { children?: ReactNode }) {
  const meQ = useQuery({ queryKey: ["me"], queryFn: fetchMe, retry: false });
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const location = useLocation();

  // /shares 页内按 ?tab= 区分「共享」与「设备」的选中态。
  const onShares = location.pathname === "/shares";
  const devicesActive = onShares && location.search.includes("tab=devices");

  // 退出登录：服务端吊销会话 → 清空缓存（避免下一个用户看到残留渲染）→ 回登录页。
  async function onLogout() {
    try {
      await apiPost("/api/auth/logout");
    } catch {
      // 会话已失效（401 会跳登录页）也继续清理本地状态
    }
    queryClient.clear();
    navigate("/login", { replace: true });
  }

  const isAdmin = meQ.data?.user.role === "admin";

  return (
    <div className="mb-4 flex flex-wrap items-center gap-2">
      <NavLink to="/" className="mr-2 text-xl font-semibold tracking-tight text-zinc-100">
        lumen
      </NavLink>
      <nav className="flex flex-wrap items-center gap-2">
        <NavLink to="/" end className={({ isActive }) => itemCls(isActive)}>
          会话
        </NavLink>
        <NavLink to="/projects" className={({ isActive }) => itemCls(isActive)}>
          项目
        </NavLink>
        <NavLink to="/shares" className={() => itemCls(onShares && !devicesActive)}>
          共享
        </NavLink>
        <Link to="/shares?tab=devices" className={itemCls(devicesActive)}>
          设备
        </Link>
        {isAdmin && (
          <NavLink to="/admin" className={({ isActive }) => itemCls(isActive)}>
            管理
          </NavLink>
        )}
      </nav>
      <div className="ml-auto flex flex-wrap items-center gap-2">
        {children}
        {meQ.data?.user && (
          <button
            type="button"
            onClick={onLogout}
            title={`退出 ${meQ.data.user.username}`}
            className="rounded-md border border-zinc-700 px-2.5 py-1.5 text-sm text-zinc-300 transition-colors hover:border-zinc-500 hover:text-zinc-100"
          >
            退出
          </button>
        )}
      </div>
    </div>
  );
}
