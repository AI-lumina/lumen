# lumen web

React 19 + Vite + TanStack Query + Tailwind v4（`@tailwindcss/vite` 插件，无需 tailwind.config）。

## 开发流程

```bash
bun install
bun run dev            # vite dev server（代理 /api → VITE_API_TARGET，默认 http://127.0.0.1:3000）
go run ./cmd/lumen-server   # 另一个终端跑服务端
```

## 构建与嵌入

`bun run build` 输出到 `../internal/webdist/dist`（`emptyOutDir: true`），由
`internal/webdist` 包 `//go:embed all:dist` 嵌入——**服务端（`internal/api`）与客户端
（`internal/uiconsole`，`lumen ui`）各嵌同一份**：桌面壳出的是同一套界面，不向服务器取前端。

**注意：** 构建会删除 git 里提交的占位 `internal/webdist/dist/index.html`
（gitignore 规则 `/internal/webdist/dist/*` + `!/internal/webdist/dist/index.html`，
构建产物里只有占位 index.html 保持被跟踪）。构建后 `git status` 会显示该文件
为已修改——这是预期现象，不要提交构建产物；需要时
`git checkout -- internal/webdist/dist/index.html`。
生产流程：`bun run build && go build ./cmd/lumen-server`（`scripts/release.sh` 已按此顺序）。
只嵌了占位页的二进制：服务端出占位页；客户端 `lumen ui` 回退到包内的精简控制台。

## 桌面壳里的同一份界面

`lumen ui`（客户端）把这份构建产物在本机出来，`/api/…` 由本机代理转到服务器并带上
设备凭据（设计 `docs/superpowers/specs/2026-12-05-lumen-desktop-shell-design.md`）。
界面靠 `<html>` 上的两个属性知道自己在壳里（`src/shell.ts`）：

- `data-lumen-shell="1"`：壳形态。登录页多「服务器地址」一栏、顶栏多「本机」入口、
  登录 / 注销走 `/api/shell/login` / `/api/shell/logout`、「退出」是两步确认按钮。
- `data-lumen-host="<服务器地址>"`：这台设备当前的服务器地址（登录页预填；未登录为空）。

服务端出的页面没有这两个属性，一切照旧。壳的请求层另认一种失败：**门卫掩蔽的接口
404**（带 `X-Lumen-Shell-Session: expired` 响应头）= 界面会话失效（壳重启过），整页跳
`/expired`；服务端自己的纯文本 404 是「缺接口 / 版本不一致」，按普通错误提示，绝不跳
`/expired`。壳出的页面带严格 CSP（`script-src 'self'`）：**不要引入内联脚本、事件属性
或原始 HTML 渲染**，否则在壳里会被拦掉。

## 说明（历史：M2 范围裁剪）

- 计划中的 shadcn/ui 初始化（交互式 CLI）在无头环境下风险高，当时改用
  纯 Tailwind 工具类实现暗色最小风格；后续任务可再引入组件库。
- 页面早已不止登录与设备批准：会话列表 / 详情、项目 / 任务、共享 / 设备、管理，
  以及桌面壳里的「本机」页（`src/pages/Local.tsx`，只在壳形态可达）。
