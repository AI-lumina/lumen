import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { BrowserRouter, Route, Routes } from "react-router-dom";
import Device from "./pages/Device";
import Login from "./pages/Login";
import "./index.css";

const queryClient = new QueryClient();

// M2 Task 14 骨架首页；Task 15 会替换为 transcript 列表。
function Home() {
  return (
    <div className="flex min-h-screen items-center justify-center">
      <p className="text-zinc-500">lumen 会话列表（Task 15 待实现）</p>
    </div>
  );
}

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <BrowserRouter>
        <Routes>
          <Route path="/" element={<Home />} />
          <Route path="/login" element={<Login />} />
          <Route path="/device" element={<Device />} />
        </Routes>
      </BrowserRouter>
    </QueryClientProvider>
  </StrictMode>,
);
