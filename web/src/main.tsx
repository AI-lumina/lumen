import { StrictMode, lazy, Suspense } from "react";
import { createRoot } from "react-dom/client";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { BrowserRouter, Route, Routes } from "react-router-dom";
import List from "./pages/List";
import SessionsLayout from "./components/SessionsLayout";
import { LoginModalProvider } from "./components/LoginModal";
import { loadTheme } from "./theme";
import "./index.css";

// 路由级代码分割：首屏只需要列表页，Detail / Task / Project / Stats / Admin 这些重页面
// 按需分包，进相应路由再取 chunk（vendor 仍由 vite manualChunks 固定拆出，不受影响）。
const Detail = lazy(() => import("./pages/Detail"));
const Device = lazy(() => import("./pages/Device"));
const Admin = lazy(() => import("./pages/Admin"));
const Experts = lazy(() => import("./pages/Experts"));
const Local = lazy(() => import("./pages/Local"));
const Login = lazy(() => import("./pages/Login"));
const Project = lazy(() => import("./pages/Project"));
const Projects = lazy(() => import("./pages/Projects"));
const Shares = lazy(() => import("./pages/Shares"));
const Stats = lazy(() => import("./pages/Stats"));
const Task = lazy(() => import("./pages/Task"));

// 懒路由加载中：沿用各页已有的「加载中…」样式。
function RouteFallback() {
  return <p className="py-16 text-center text-sm text-zinc-500">加载中…</p>;
}

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      // 数据 30s 内视为新鲜：挂载 / 聚焦不重取（轮询 refetchInterval 不受影响），
      // 卸载的查询 60s 后从缓存清掉（省内存；默认 5 分钟对桌面网页太宽裕）。
      // mutation 后的 invalidateQueries 不看 staleTime，写后刷新照旧。
      staleTime: 30_000,
      gcTime: 60_000,
    },
  },
});

// 启动即应用主题：先同步落记忆/默认（深色），持久化的偏好（桌面壳的
// settings.json）到了再覆盖。顶栏的 ☀️/🌙 按钮负责切换。
void loadTheme();

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <BrowserRouter>
        <LoginModalProvider>
          <Suspense fallback={<RouteFallback />}>
            <Routes>
              <Route element={<SessionsLayout />}>
                <Route path="/" element={<List />} />
                <Route path="/t/:id" element={<Detail />} />
              </Route>
              <Route path="/projects" element={<Projects />} />
              <Route path="/projects/:id" element={<Project />} />
              <Route path="/experts" element={<Experts />} />
              <Route path="/tasks/:id" element={<Task />} />
              {/* 统计：AI 使用观察（我的 / 全站 / 某个项目） */}
              <Route path="/stats" element={<Stats />} />
              <Route path="/admin" element={<Admin />} />
              <Route path="/shares" element={<Shares />} />
              {/* 桌面壳里才有的「本机」页：服务器网页上打开只显示说明（入口也只在壳里给） */}
              <Route path="/local" element={<Local />} />
              <Route path="/login" element={<Login />} />
              <Route path="/device" element={<Device />} />
            </Routes>
          </Suspense>
        </LoginModalProvider>
      </BrowserRouter>
    </QueryClientProvider>
  </StrictMode>,
);
