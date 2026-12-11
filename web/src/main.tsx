import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { BrowserRouter, Route, Routes } from "react-router-dom";
import Detail from "./pages/Detail";
import Device from "./pages/Device";
import Admin from "./pages/Admin";
import List from "./pages/List";
import Local from "./pages/Local";
import Login from "./pages/Login";
import Project from "./pages/Project";
import Projects from "./pages/Projects";
import Shares from "./pages/Shares";
import Stats from "./pages/Stats";
import Task from "./pages/Task";
import { loadTheme } from "./theme";
import "./index.css";

const queryClient = new QueryClient();

// 启动即应用主题：先同步落记忆/默认（深色），持久化的偏好（桌面壳的
// settings.json）到了再覆盖。顶栏的 ☀️/🌙 按钮负责切换。
void loadTheme();

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <BrowserRouter>
        <Routes>
          <Route path="/" element={<List />} />
          <Route path="/projects" element={<Projects />} />
          <Route path="/projects/:id" element={<Project />} />
          <Route path="/tasks/:id" element={<Task />} />
          {/* 统计：AI 使用观察（我的 / 全站 / 某个项目） */}
          <Route path="/stats" element={<Stats />} />
          <Route path="/admin" element={<Admin />} />
          <Route path="/shares" element={<Shares />} />
          <Route path="/t/:id" element={<Detail />} />
          {/* 桌面壳里才有的「本机」页：服务器网页上打开只显示说明（入口也只在壳里给） */}
          <Route path="/local" element={<Local />} />
          <Route path="/login" element={<Login />} />
          <Route path="/device" element={<Device />} />
        </Routes>
      </BrowserRouter>
    </QueryClientProvider>
  </StrictMode>,
);
