# M4 验收记录（Task 9 · 终局评审）

日期：2026-11-21 · 分支 `m4-polish`（HEAD b9ef530）· 本机 Windows / Git Bash 执行

环境：Go 1.27.4；bun 1.4.4；无 tag（`git describe --tags --always` → 短 hash）。
验收数据目录 / 假 home / watcher state 全部在 `%TEMP%\lumen-m4-acc\`，一次性 harness
（直调 `watcher.Run`，M2 同款）用后已删。dist/ 产物为 gitignored 构建证据。

操作注意（对自动化者）：harness 必须同时传 `ClaudeDir` **和** `CodexDir`（空临时目录），
否则 `fillHomeDirs` 会回退到真实 `~/.codex`——首次运行误读了真实 codex 会话上传到临时
验收服务器（只读、数据在 %TEMP%、已随目录删除，无副作用），后续运行已改为空目录。

## 一、验收结果（spec §7）

| # | 场景 | 结果 | 证据摘要 |
|---|------|------|----------|
| 1 | 含图片会话采集 → 详情引用 → blob 回放 → 去重 → 越权 403 | **PASS**（数据层；UI 视觉留观，另见发现 F1） | fixture `claude-images.jsonl`（844KB，8 消息）经 harness `watcher.Run(Once)` → `status=created`，服务端落 2 个 blob（内容寻址去重）；详情 API `images=[{sha256:13aed6cf…, mediaType:image/png}]`；`GET /api/blobs/13aed6cf…` → 200，311407 字节，**回源字节 sha256 == URL sha**；附带：真实 codex 会话同样提取出 blob（b6ce4baa，67KB，被 ebda4711 引用）。二次验证：同 state 再跑 → 0 上传（localstore 指纹跳过）；全新 state 重传同一会话 → `status=unchanged` 且 blob 文件 mtime/size 不变（HEAD 去重生效，client 侧行为另有 `TestUploadSkipsExistingBlobs` 钉死）。越权：bob（member）GET blob → **403**，无 token → 401，admin → 200；既有 `TestBlobServingAndRefACL`（read_test.go:322）回归绿 |
| 2 | word 级 diff / 行号 | **PASS**（bundle 标记 + 代码审查；浏览器视觉留观） | 构建产物含 `bg-red-900/50`、`bg-emerald-900/50`（词级染色）、`@@ -`（HUNK_RE 解析）、`loading:"lazy"`、`/api/blobs/`×2（img src + a href）。代码审查：`wordDiff` 为有界贪心重同步（LOOKAHEAD=8，相似度 <0.3 回退整行染色），`computeGutter` 锚点优先级 @@ 头 > lineOffset > 全 + 行，`\ No newline` 不占号、b=0 时 +1 修正——行号单调正确 |
| 3 | 统计页 | **PASS** | `TestStatsOverview`：admin `?days=30` team 存在且 sessions==3、topMembers≤5 按 tokens DESC、activeUsers 断言；**member 原始响应体不含 `team`/`topMembers`/`topRepos` 键**（stats_test.go:185-186 逐字符串断言，防 omitempty 失效）；`TestStatsOverviewBadDays`：0/负/非数字 → 400。bundle 含 `个人`/`团队`/`topRepos`/`topMembers`/`activeUsers`；StatsCards 仅在 `team != null` 时渲染团队 tab（响应驱动，无角色硬编码） |
| 4 | `scripts/release.sh` 本机跑通 | **PASS** | 端到端 10 分钟：vet/gofmt/test 全绿 → web build → 3 个二进制 → 2 个 zip + sha256。zip 清单：win64 = lumen.exe + lumen-server.exe + DEPLOY.md；linux64 = lumen-server-linux + Dockerfile + DEPLOY.md。解包验证：zip 内 `lumen.exe --version` → `lumen b9ef530 (b9ef530)`；`lumen-server` 启动横幅 `lumen-server b9ef530 (b9ef530) listening on 127.0.0.1:3997`；`sha256sum -c` 4/4 OK。Docker build 留观（本机无 daemon） |
| 5 | 清尾三项 | **PASS** | ① `TestResetPasswordRevokesSessions` 绿（重置后旧 token 401、新密码可登录）② manualChunks：主 chunk **260.95 kB** < 300KB（原 517.71 kB），react 87.91 + markdown 167.65 ③ graceful shutdown：`go vet` 过 + 代码路径审查通过（NotifyContext → 10s Shutdown → stop() 恢复默认信号允许二次强退 → 退出日志）。Windows 无法向后台进程投递控制台信号（TerminateProcess 不优雅、MSYS `kill -INT` 对原生进程报 No such process）——Linux `kill -TERM` 实测留观，为已知测试环境限制 |
| 6 | 全量 | **PASS** | `go vet ./...` OK；`gofmt -l .` 干净；`go test ./... -count=1` 9 包全绿；`cd web && bun run build`（tsc --noEmit + vite）绿。release.sh 内部同一组门禁亦全绿 |

专项测试（-v -count=1 全绿）：`TestStatsOverview` / `TestStatsOverviewBadDays` /
`TestResetPasswordRevokesSessions` / `TestBlobServingAndRefACL` /
`TestUploadSkipsExistingBlobs` / `TestProcessReadyCarriesBlobs` /
`TestClaudeCodeImagesExtracted` / `TestClaudeCodeImageBlobDedup` /
`TestClaudeCodeImageNonWhitelistStripped` / `TestClaudeCodeUserContentImage` /
`TestCodexImagesExtracted` / `TestCodexImageNonWhitelistDropped` /
`TestCodexImageOversizeRejected` / `TestRedactSkipsImages`。

## 二、终局评审发现（M4 全部 10 个 commit 逐个 git show）

### F1 · Important：blob media_type 在真实上传路径丢失

- **现象**（验收实测）：`GET /api/blobs/13aed6cf…` 返回 `Content-Type: application/octet-stream` +
  `Content-Disposition: attachment`，而非 `image/png` 内联。
- **根因**：`internal/watcher/upload.go:62` 所有 blob part 的 Content-Type 恒写
  `application/octet-stream`；服务端 `internal/api/ingest.go:230-231`
  `normalizeBlobMediaType(客户端 CT)` 入库 → 白名单永远匹配不上。watcher 手里明明有
  `Message.Images[].MediaType`（含 sha）却没有传给 part。
- **影响**：`<img src="/api/blobs/<sha>">` 缩略图仍可显示（浏览器对 img 目标做内容嗅探，
  nosniff 按 fetch spec 只约束 script/style）；但**点击放大**（`<a target="_blank">` 导航）
  会命中 attachment 强制下载，新窗口不显示图片。与 spec §2「media_type 白名单 + 内联回放」
  意图不符，是 §7-1 场景的降级。
- **测试盲区**：`internal/api/read_test.go:295` `ingestBodyWithBlob` 固定 part CT =
  `image/png`，与生产 watcher 的 octet-stream 不一致 → 服务端测试测不到此路径。
- **建议**（小修）：Upload 从 `tr` 各消息 Images 构建 sha→mediaType 映射设 part
  Content-Type（约 10 行）+ watcher 侧断言 part CT 的测试；或服务端入库按魔数嗅探兜底。

### F2 · Minor：release.sh 的 gofmt 门禁无效

`gofmt -l .` 列出未格式化文件时**退出码仍为 0**，`set -euo pipefail` 拦不住
（scripts/release.sh:32 `go vet ./... && gofmt -l . && go test ...`）。应改
`test -z "$(gofmt -l .)"`。当前仓库格式干净，无实际影响，但该门禁形同虚设。

### F3 · Minor：dist/ 累积旧版本产物

脚本只 `rm -rf dist/lumen-${VERSION}`，旧版本 zip 永久残留；本次 dist 里同时有
3d7faaf 与 b9ef530 两代 zip，且 `sha256sum lumen-*.zip` 把旧 zip 一并写进新校验和文件。
失败中断时也可能留下半成品 DIST 目录（zip 阶段无清理 trap；重跑会自愈）。
建议发布前清 `dist/lumen-*` 或加 trap。

### F4 · Minor：无 tag 时版本字符串重复

仓库无 tag → `git describe --tags --always` 返回短 hash → Version==Commit，
`--version` 输出 `lumen b9ef530 (b9ef530)`。打 v0.4.0 tag 后自然消除，非缺陷。

### F5 · Minor：两侧图片剥离语义不一致（已声明，可接受）

白名单外/超限/解码失败时：claudecode 把 source 剥为 `{"type":"stripped"}`（base64 不留），
codex 把 data URL **保留原文**（base64 留在 transcript，仅无引用无 blob）——
codex/images.go:98 注释已声明该取舍。结果都正确（不出引用、blob 不入库），
仅存储膨胀行为不同；若在意可让 codex 同样剥离。

### F6 · 信息：webdist/index.html 显示 modified 是预期状态

`internal/api/webdist/index.html` 在 git 里是占位文件，web build 后哈希变化属于设计
（`web/vite.config.ts` 注释明示「git 里占位文件会显示为修改，不要提交它」）。
工作区现存的 ` M internal/api/webdist/index.html` **不要提交**。

### 其余审查点（无问题）

- **release.sh 鲁棒性**：`set -euo pipefail` 有；zip 工具三级回退（zip → System32 tar →
  PowerShell Compress-Archive）本机走 tar 分支验证成功；先 web build 再 go build 的
  embed 顺序有注释且实际生效（zip 内 exe 版本横幅正确）。
- **Dockerfile**：`COPY . .` 依赖预构建 webdist —— 首行注释 + DEPLOY.md §1.4 / §2 双处
  文档化；`.dockerignore` 排除 node_modules/dist/data/.git；distroless nonroot +
  VOLUME /data + ENV 默认值齐。
- **DEPLOY.md**：env 表、seed-admin 两种引导、升级三步、数据持久化、客户端分发齐备。
- **ConversionResult 收口**：`grep` 证实全部 Convert 返回 `*ConversionResult`（两个转换器 +
  watcher convert + cmd_upload convertBySource），无残留直接返回 `*UnifiedTranscript` 的
  转换入口；Redact 原地改写不触碰 Images（回归钉在）。
- **图片提取边界**：超限（>10MB）→ 拒绝（claude 剥离 / codex 保留原文，见 F5）；
  avif 等白名单外 → 无引用无 blob；data-URL 正则：content 部件用锚定版
  `^data:([^;]+);base64,(.+)$`，output 扫描版 base64 字符集收紧为
  `[A-Za-z0-9+/=]+` 防贪婪吞尾——审查通过。
- **stats SQL**：`date(created_at/1000,'unixepoch')` UTC 按日分组正确（整数毫秒除法）；
  `cond + CanSeeArgs` 谓词在 5 条查询间复用（admin 恒真即全员，口径与列表/blob 一致）；
  TopModels LIMIT 3 / TopRepos 5 / TopMembers 5 与 spec 对齐；team 仅 admin 执行+序列化。
- **git log 卫生**：`3893fac..HEAD` 共 13 个 commit（8 feat / 1 fix / 1 chore / 3 docs），
  无 merge / WIP，每个功能 commit 自带测试与动机描述。✓

## 三、Deferred（留观，用户实机清单）

1. 浏览器视觉：详情页图片缩略图与点击放大（放大行为受 F1 影响待修后复验）、
   word-diff 染色与行号沟槽、统计卡片个人/团队切换与 7/30 天窗口。
2. Docker build + 容器运行（本机无 daemon；Dockerfile/文档已审查通过）。
3. Linux `kill -TERM` graceful shutdown 实测（Windows 无法向后台进程投递控制台信号，
   代码路径审查 + vet 已过）。
4. （若采纳 F1 修复）修复后 blob 回放 Content-Type 复验。
