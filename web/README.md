# lumen web

React 19 + Vite + TanStack Query + Tailwind v4（`@tailwindcss/vite` 插件，无需 tailwind.config）。

## 开发流程

```bash
bun install
bun run dev            # vite dev server（代理 /api → VITE_API_TARGET，默认 http://127.0.0.1:3000）
go run ./cmd/lumen-server   # 另一个终端跑服务端
```

## 构建与嵌入

`bun run build` 输出到 `../internal/api/webdist`（`emptyOutDir: true`），
由 `internal/api/embed.go` 的 `//go:embed all:webdist` 嵌入二进制。

**注意：** 构建会删除 git 里提交的占位 `internal/api/webdist/index.html`
（gitignore 规则 `/internal/api/webdist/*` + `!/internal/api/webdist/index.html`，
构建产物里只有占位 index.html 保持被跟踪）。构建后 `git status` 会显示该文件
为已修改——这是预期现象，不要提交构建产物；需要时 `git restore internal/api/webdist/index.html`。
生产流程：`bun run build && go build ./cmd/lumen-server`。

## 说明（M2 范围裁剪）

- 计划中的 shadcn/ui 初始化（交互式 CLI）在无头环境下风险高，本任务改用
  纯 Tailwind 工具类实现暗色最小风格；后续任务可再引入组件库。
- 页面：`/login`（密码登录）、`/device`（CLI 设备码批准/拒绝）；`/` 为骨架占位，
  Task 15 实现列表 + 详情页。
