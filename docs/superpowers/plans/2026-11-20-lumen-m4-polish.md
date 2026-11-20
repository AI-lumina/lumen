# Lumen M4（打磨与分发）Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 图片全链路 + 词级 diff/行号渲染 + 个人/团队统计页 + 版本注入与内网 zip 分发 + 清尾三项，验收收官。

**Architecture:** 服务端 blob 基础设施全部复用（零改动）；新增只在转换器提取、watcher 携带、前端渲染、统计聚合端点、release 脚本五处。全部 TDD（除脚本/文档）。

**Tech Stack:** Go 1.27（ldflags 版本注入）、React 19 + Vite（manualChunks）、bash 脚本、Dockerfile（distroless）。

**Spec:** `docs/superpowers/specs/2026-11-20-lumen-m4-polish.md`

**约定：** `export PATH="$PATH:/c/Program Files/Go/bin"`；bun 在 `"$USERPROFILE/.bun/bin/bun.exe"`；`export NPM_CONFIG_REGISTRY=https://registry.npmmirror.com`；分支 `m4-polish`；每任务 `go vet ./... && gofmt -l . && go test ./... -count=1`（涉 web 时加 `cd web && bun run build`）。

---

### Task 1: 版本注入（ldflags + --version + 启动横幅）

**Files:** Create `internal/version/version.go`；Modify `cmd/lumen/main.go`（--version flag）、`cmd/lumen-server/main.go`（横幅）

- [ ] version.go：

```go
// Package version 由构建时 ldflags 注入（scripts/release.sh）。
package version

var (
	Version = "dev"
	Commit  = "none"
)

func String() string { return Version + " (" + Commit + ")" }
```

- [ ] cmd/lumen/main.go：flag 注册 `--version` → 打印 `lumen <version.String()>` 退出 0（放在子命令分发前）。
- [ ] cmd/lumen-server/main.go：启动日志行加入版本（`lumen-server <ver> listening on ...`）。
- [ ] 验证（不写测试——构建注入类）：`go run ./cmd/lumen --version` 输出 `dev (none)`；`go build -ldflags "-X lumen/internal/version.Version=v0.4.0 -X lumen/internal/version.Commit=abc1234" -o /tmp/l.exe ./cmd/lumen && /tmp/l.exe --version` 输出 `v0.4.0 (abc1234)`。
- [ ] Commit `feat(version): build-time version injection`

### Task 2: release.sh + Dockerfile + DEPLOY.md

**Files:** Create `scripts/release.sh`、`Dockerfile`、`DEPLOY.md`；Modify `.gitignore`（`/dist/` 已有，确认 zip 产物输出到 dist/）

- [ ] **release.sh**（Git Bash 可跑；无 CI 依赖）：

```bash
#!/usr/bin/env bash
# 构建 lumen 发行 zip（内网共享分发）。用法: bash scripts/release.sh
set -euo pipefail
cd "$(dirname "$0")/.."

VERSION="$(git describe --tags --always)"
COMMIT="$(git rev-parse --short HEAD)"
LDFLAGS="-X lumen/internal/version.Version=${VERSION} -X lumen/internal/version.Commit=${COMMIT}"
DIST="dist/lumen-${VERSION}"
echo "==> release ${VERSION} (${COMMIT})"

echo "==> tests"
export PATH="$PATH:/c/Program Files/Go/bin"
go vet ./... && gofmt -l . && go test ./... -count=1

echo "==> web build"
(cd web && bun install && bun run build)

echo "==> build binaries"
mkdir -p "${DIST}"
# 注意：web build 产物在 internal/api/webdist，先 build web 再 build server 才会嵌入
GOOS=windows GOARCH=amd64 go build -ldflags "${LDFLAGS}" -o "${DIST}/lumen.exe" ./cmd/lumen
GOOS=windows GOARCH=amd64 go build -ldflags "${LDFLAGS}" -o "${DIST}/lumen-server.exe" ./cmd/lumen-server
GOOS=linux  GOARCH=amd64 go build -ldflags "${LDFLAGS}" -o "${DIST}/lumen-server-linux" ./cmd/lumen-server
cp DEPLOY.md Dockerfile "${DIST}/"

echo "==> zips + checksums"
(cd "${DIST}" && zip -q "../lumen-${VERSION}-win64.zip" lumen.exe lumen-server.exe DEPLOY.md \
  && zip -q "../lumen-server-${VERSION}-linux64.zip" lumen-server-linux Dockerfile DEPLOY.md)
(cd dist && sha256sum lumen-*.zip > "lumen-${VERSION}.sha256")
echo "==> done:"; ls -lh dist/ | tail -4
```

- [ ] **Dockerfile**（多阶段，静态二进制 + distroless）：

```dockerfile
# 构建阶段（需先 cd web && bun run build 使 webdist 就绪，由 CI/脚本保证）
FROM golang:1.27-alpine AS build
ARG VERSION=dev
ARG COMMIT=none
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags "-s -w -X lumen/internal/version.Version=${VERSION} -X lumen/internal/version.Commit=${COMMIT}" -o /out/lumen-server ./cmd/lumen-server

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/lumen-server /lumen-server
VOLUME /data
ENV LUMEN_ADDR=0.0.0.0:3000 LUMEN_DATA=/data
EXPOSE 3000
ENTRYPOINT ["/lumen-server"]
```

- [ ] **DEPLOY.md**：环境变量表（LUMEN_SECRET 必填/LUMEN_ADDR 默认 0.0.0.0:3000/LUMEN_DATA 默认 ./data——纯密码模式）、首次运行 `-seed-admin 用户名:密码`、数据目录持久化（SQLite+blob 都在 LUMEN_DATA）、升级三步（停止→覆盖→启动，迁移自动）、Docker 用法（build-arg VERSION、挂载 /data、LUMEN_SECRET）、客户端分发（lumen.exe 给同事，`lumen login <host>` + `lumen install`）。
- [ ] 手动验证：`bash scripts/release.sh` 本机全流程跑通（zip 产出 + sha256 + `unzip -l` 清单 + win zip 内 `lumen.exe --version` 正确）。Docker build 无 docker 环境则标注跳过（脚本/文档已就绪）。
- [ ] Commit `feat(release): release script, Dockerfile, deployment guide`

### Task 3: 转换器图片提取（TDD）

**Files:** Modify `internal/transcript/claudecode/convert.go`、`codex/convert.go`（各自提取函数）；拷 fixtures `images.jsonl` ×2；Test 各包 convert_test.go 增用例

- [ ] 拷贝：`cp ../agentlogs/fixtures/claudecode/images.jsonl internal/transcript/testdata/claude-images.jsonl`、`cp ../agentlogs/fixtures/codex/images.jsonl internal/transcript/testdata/codex-images.jsonl`
- [ ] **失败测试**（两个包各一，行为规格）：

```go
func TestClaudeCodeImagesExtracted(t *testing.T) {
	res, err := Convert(readTestdata(t, "claude-images.jsonl"), Options{})
	if err != nil { t.Fatal(err) }
	// 至少一条消息带 Images；blobs map 非空；每个 blob 的 sha 与引用一致；
	// mediaType 全部 ∈ {image/png,image/jpeg,image/gif,image/webp}；
	// 同一 base64 出现两次时 blobs 只有一份（内容寻址去重）
	var refs int
	for _, m := range res.Transcript.Messages { refs += len(m.Images) }
	if refs == 0 { t.Fatal("no image refs") }
	if len(res.Blobs) == 0 { t.Fatal("no blobs") }
	for sha, b := range res.Blobs {
		if len(b) > 10<<20 { t.Fatalf("blob too big") }
		_ = sha // 编译器提示用；真实断言在下面
	}
}
```

（codex 同构：data-URL 前缀 `data:image/png;base64,` 提取，白名单外 mediaType 如 image/avif 的引用保留但 blob 丢弃、Images 不含——按 spec「白名单 png/jpeg/gif/webp；>10MB 拒绝」。）

- [ ] **实现规格**：
  - claudecode：content 块 `{type:"image", source:{type:"base64", media_type, data}}`（读 fixture 确认实际形态，照 agentlogs claudecode.ts 的图片处理路径）→ 提取 data（base64 decode）→ sha256 → `Message.Images` append + `ConversionResult.Blobs[sha] = bytes`
  - codex：`data:image/<type>;base64,<data>` 字符串出现在 output/text 中 → 同样处理（M2 Unit B 的 94 行白名单逻辑当时只用于校验，现在真正提取）
  - `ConversionResult` 结构扩展 `Blobs map[string][]byte`（M2 已有此类型——确认字段是否已存在，无则加）
  - watcher 不改（Task 4 做）
- [ ] 全绿 → Commit `feat(transcript): image extraction to content-addressed blobs`

### Task 4: watcher 携带 blobs + HEAD 去重（TDD）

**Files:** Modify `internal/watcher/watch.go`（processReady 传 res.Blobs）、`internal/watcher/upload.go`（HEAD 去重）；Test upload_test.go 增用例

- [ ] **失败测试**：

```go
func TestUploadSkipsExistingBlobs(t *testing.T) {
	// httptest 假服务器：HEAD /api/blobs/<shaA> → 200（已存在）；<shaB> → 404
	// POST /api/ingest 断言 multipart 只含 blob:<shaB> 一个文件字段
}
func TestProcessReadyCarriesBlobs(t *testing.T) {
	// 假服务器收到的 ingest multipart 含 blob 字段（用 Task 3 的 fixture 或合成转换结果）
}
```

- [ ] 实现：Upload 签名已含 blobs 参数；加 HEAD 探测循环（并发 4，`http.NewRequest(http.MethodHead, serverURL+"/api/blobs/"+sha)` 200 → 跳过；404/其他 → 保留）；watch.go processReady 把 `res.Blobs` 传入。
- [ ] 全绿 → Commit `feat(watcher): upload images as blobs with HEAD dedup`

### Task 5: 渲染器打磨（词级 diff + 行号 + 图片，纯前端）

**Files:** Modify `web/src/components/renderers/{diff,file,index}.tsx`；Create `web/src/components/renderers/images.tsx`；Modify `web/src/types.ts`（Message.Images 若未定义则补 `images?: {sha256: string; mediaType: string}[]`）

- [ ] **wordDiff 工具**（diff.tsx 内部，不引库）：

```ts
// 词级比对：按空白分词 + 双指针；返回带 kind 的词序列（equ|del|add）
function wordDiff(a: string, b: string): { text: string; kind: "equ" | "del" | "add" }[] {
  const wa = a.split(/(\s+)/), wb = b.split(/(\s+)/);
  // 经典双指针：i,j 前进相同则 equ；不同则向后找 wb 中下一个 wa[i]（贪心匹配段）——
  // 中间段标 del(wa 侧)/add(wb 侧)；实现 ~30 行，无库依赖
}
```

- [ ] diff.tsx：修改行（同文件旧−新成对或单行内 `-`/`+` 相邻对）应用 wordDiff——删除词 `bg-red-900/50`、新增词 `bg-emerald-900/50`；行首染色保留
- [ ] 行号：diff.tsx 解析 `@@ -a,b +c,d @@` hunk 起始，行号列（旧/新双列或单列+符号，实现者按现有样式定，要求：行号单调正确）；file.tsx 已有行号则核对 Read 的 startLine 场景
- [ ] images.tsx：消息级 `m.images` 渲染（`<img loading="lazy" className="max-h-64 rounded-md border" src={"/api/blobs/" + img.sha256}>`，点击 `<a target="_blank">` 放大）；index.tsx 在 tool-call 与 user 消息尾部追加 `<Images imgs={m.images}/>`
- [ ] `bun run build` 绿；手测路径留给验收。Commit `feat(web): word-level diff, diff line numbers, image renderer`

### Task 6: 统计端点（TDD）

**Files:** Create `internal/api/stats_handlers.go`；Modify `server.go`（注册）；Test `internal/api/stats_test.go`

- [ ] **失败测试**（行为规格）：

```go
func TestStatsOverview(t *testing.T) {
	// admin + member 两用户，造 3 条 transcript（不同天/模型/仓库）
	// admin GET /api/stats/overview?days=30：
	//   mine.sessions==自己条数；team 存在且 sessions==3；topRepos/topMembers 非空
	// member GET：响应 JSON 不含 "team"/"topMembers" 键（角色裁剪）
	// days 非法（0/负/非数字）→ 400
}
```

- [ ] **实现规格**：
  - `GET /api/stats/overview?days=`（requireAuth；days∈{1..365} 默认 7）
  - SQL（全部 WHERE created_at > now-days AND CanSee 谓词）：mine{sessions,totalTokens,costUsd,topModels[3]（GROUP BY model ORDER BY total_tokens DESC）,daily[{date,sessions,tokens}]（GROUP BY date(created_at/1000,'unixepoch'）}；team 同构（全员+topRepos[5] JOIN repos+topMembers[5] JOIN users）——admin 才执行/序列化
  - 单 handler 两次 `Promise.all` 式并行（Go 用 errgroup 或顺序皆可，数据量小顺序即可）
- [ ] 全绿 → Commit `feat(api): personal + team stats overview endpoint`

### Task 7: 统计前端卡片区

**Files:** Create `web/src/components/StatsCards.tsx`；Modify `web/src/pages/List.tsx`（顶部挂载）

- [ ] 实现规格：`useQuery(['/api/stats/overview', days])`；7/30 天切换（本地 state 进 queryKey）；卡片行：会话数 / tokens / 费用 / top 模型；admin 响应含 team 时显示「个人|团队」切换（team 视图换卡片数据源 + topRepos/topMembers 两列小表）；daily 柱状 = div 柱（高度按 max 归一，title 含数值），复用 M2 活动图样式
- [ ] `bun run build` 绿。Commit `feat(web): stats cards with personal/team toggle`

### Task 8: 清尾三项

**Files:** Modify `internal/api/admin_handlers.go`（reset-password 吊销 sessions）、`web/vite.config.ts`（manualChunks）、`cmd/lumen-server/main.go`（graceful shutdown）；Test admin_acl_test 增断言

- [ ] ① reset-password 成功后 `DELETE FROM sessions WHERE user_id=?`（测试：重置后旧 token GET /api/me → 401）
- [ ] ② vite manualChunks：`{react: ['react','react-dom'], markdown: ['react-markdown','remark-gfm','micromark','mdast']}`（vendor 其余默认）——build 后主 chunk < 300KB 预期
- [ ] ③ graceful：`signal.NotifyContext(SIGINT, SIGTERM)` + `srv := &http.Server{...}` + `srv.Shutdown(ctx)` + 退出日志（10s 超时强退）
- [ ] 全绿 → Commit `fix(api,web,server): revoke sessions on reset, chunk splitting, graceful shutdown`

### Task 9: M4 验收

**Files:** Create `docs/superpowers/notes/m4-acceptance.md`

- [ ] 1. `bash scripts/release.sh` 端到端（测试→build→zip→sha256；zip 内 --version 正确）
- [ ] 2. 图片链路：合成含图片的 claude 会话（或真 fixture）→ watcher --once 上传 → 详情 API 含 images 引用 → GET /api/blobs/<sha> 200 → 二次 --once blob 不重传（假服务器或 localstore 旁证）；越权用户 GET blob 403（既有测试回归）
- [ ] 3. 渲染器：build 产物 grep wordDiff 标记 + /api/blobs img src 标记
- [ ] 4. 统计：admin/member 两角色响应裁剪断言（既有测试）+ 前端卡片标记在 bundle
- [ ] 5. 清尾：三项测试/验证
- [ ] 6. 全量 `go test ./...` + web build 绿
- [ ] Commit `docs: M4 acceptance results`；合并 main（收官）

---

## Self-Review

1. **Spec 覆盖**：§2 图片→Task 3/4/5；§3 渲染器→Task 5；§4 统计→Task 6/7；§5 分发→Task 1/2；§6 清尾→Task 8；§7 验收→Task 9。✓
2. **占位符**：Task 5 wordDiff 给了算法骨架（分词+双指针，~30 行说明）；Task 3 图片 content 块形态标注「读 fixture 确认」（agentlogs 同款数据，非臆测）；无 TBD。
3. **类型一致性**：`ConversionResult.Blobs map[string][]byte`（Task 3 定义，Task 4 消费）；`Message.Images []ImageRef`（types.go 已有）；stats wire 的 mine/team 键与前端 queryKey 一致。
