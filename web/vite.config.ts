import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

// vite.config.ts 不在 tsconfig include 内（tsc --noEmit 只查 src），
// 因此这里使用 process.env 不需要 @types/node；vite 自身用 esbuild 转译本文件。
export default defineConfig({
  plugins: [react(), tailwindcss()],
  server: {
    proxy: {
      "/api": {
        target: process.env.VITE_API_TARGET ?? "http://127.0.0.1:3000",
        changeOrigin: true,
      },
    },
  },
  build: {
    // 产出直接进 go:embed 目录（internal/webdist：服务端与 lumen ui 共用的一
    // 份界面）。注意 emptyOutDir 会删除提交的占位 internal/webdist/dist/index.html
    // —— 属预期（生产流程 = bun run build 后再 go build；git 里占位文件会显示
    // 为修改，不要提交它）。
    outDir: "../internal/webdist/dist",
    emptyOutDir: true,
    rollupOptions: {
      output: {
        // 拆出稳定的 vendor chunk：react 系与 markdown 渲染系
        // （micromark/mdast 等依赖随入口自动并入 markdown chunk），主 chunk 保持精简。
        manualChunks: {
          react: ["react", "react-dom", "react-router-dom", "@tanstack/react-query"],
          markdown: ["react-markdown", "remark-gfm"],
        },
      },
    },
  },
});
