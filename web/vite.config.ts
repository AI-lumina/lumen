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
        // 按路径精准拆出稳定 vendor chunk：确保 react-dom/client 与 scheduler 全部进入
        // react chunk（避免 185KB 漏进主入口 index.js），markdown 渲染系独立按需加载。
        manualChunks(id) {
          if (!id.includes("node_modules")) return;
          if (/[\\/](react|react-dom|scheduler|react-router|@tanstack)[\\/]/.test(id)) {
            return "react";
          }
          if (
            /[\\/](react-markdown|remark-|rehype-|micromark|mdast|hast|unist|unified|vfile|property-information|comma-separated-tokens|space-separated-tokens|decode-named-character-reference|character-entities|bail|trough|is-plain-obj|devlop|zwitch|longest-streak|markdown-table|ccount|escape-string-regexp)/.test(
              id,
            )
          ) {
            return "markdown";
          }
        },
      },
    },
  },
});
