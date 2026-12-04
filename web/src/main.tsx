import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { BrowserRouter, Route, Routes } from "react-router-dom";
import Detail from "./pages/Detail";
import Device from "./pages/Device";
import Admin from "./pages/Admin";
import List from "./pages/List";
import Login from "./pages/Login";
import Project from "./pages/Project";
import Projects from "./pages/Projects";
import Shares from "./pages/Shares";
import Task from "./pages/Task";
import "./index.css";

const queryClient = new QueryClient();

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <BrowserRouter>
        <Routes>
          <Route path="/" element={<List />} />
          <Route path="/projects" element={<Projects />} />
          <Route path="/projects/:id" element={<Project />} />
          <Route path="/tasks/:id" element={<Task />} />
          <Route path="/admin" element={<Admin />} />
          <Route path="/shares" element={<Shares />} />
          <Route path="/t/:id" element={<Detail />} />
          <Route path="/login" element={<Login />} />
          <Route path="/device" element={<Device />} />
        </Routes>
      </BrowserRouter>
    </QueryClientProvider>
  </StrictMode>,
);
