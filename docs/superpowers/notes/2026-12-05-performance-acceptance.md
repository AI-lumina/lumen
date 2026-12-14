# 性能优化验收记录

**日期**：2026-12-05　**基线**：分支 `collab-stage2`（`0e037c4` 之上）
**范围**：lumen 全链路（采集端 redact / watcher、服务端查询与响应、网页渲染）的性能排查与优化。
**方法**：先静态扫反模式 → 读热路径 → 基准测量拿数字 → **只改数据证明值得改的地方** → 等价性测试 + 全量门禁 + 冒烟 + 真实浏览器实测。

## 1. 自动化结果

| 项 | 结果 |
|---|---|
| `gofmt -l .` / `go vet ./...` | 空 / 通过 |
| `go test ./... -count=1` | **21 个含测试包全部 `ok`** |
| web `bun run build` | tsc --noEmit + vite build 全绿（主 chunk 378KB） |
| `go build ./cmd/lumen` / `go build -tags wails ./cmd/lumen` | 23.1MB / 30.7MB，均通过 |
| 冒烟 `collab-c1` / `hook-capture` / `sync` / `mcp` / `ui-console` | 五个脚本末行全部 `ok` |

## 2. 测量与改动

同一台机器。web 侧另有真实浏览器 A/B（§3）。

| 热点 | 之前 | 之后 | 改法 |
|---|---|---|---|
| `redact.RedactString` 1KB / 8KB / 64KB 文本 | 4.4ms / 37.9ms / 317ms | **10µs / 78µs / 0.70ms** | 锚点预筛：Aho-Corasick 扫一遍文本，只跑「锚点出现过」的正则（`internal/redact/prefilter.go`、`ac.go`） |
| `redact.ContainsSecret` 8KB | 17–38ms | **68µs** | 同上 |
| `Redact` 一份 606KB 的合成会话 | 估算 ~2.8s | **9.4ms** | 同上（`BenchmarkRedactSynthetic`） |
| 短命命令（`lumen hook` 等）的启动 | 固定付 ~16ms 编译 1674 条正则 | 用到才编译 | `sync.OnceValue` 懒初始化 |
| watcher `Discover`（300 个约 1MB 的会话文件，每轮） | 872ms / 分配 606MB | **26ms / 5.6MB** | 提取 cwd 改为真正的按块读文件头（`scanHeadLines`），不再整文件读取 |
| ZCode `Discover`（3000 会话 × 150 条消息，每 10s 一轮） | 58.5ms | **5.8ms** | 先按更新时间截断，再只对返回的会话数消息 |
| commit 回读（5MB 的 Claude 会话文件） | 37–45ms | 2.5–21ms | 行级预筛：没有工具块 / 函数调用标记的行不解析 JSON |
| 会话列表首页（10 万行） | 0.5–1.3s | **0.13–0.35ms** | 迁移 `0004`：`(created_at DESC, id DESC)` 索引，顺着读、凑够一页即停 |
| blob 可见性查询（每个图片请求） | 按 sha 全表扫描 | 走索引 | 迁移 `0004`：`transcript_blobs(sha256)` |
| 任务列表（2000 任务 × 4 关联会话，页长 200 / 500） | 23–164ms（波动大） | **13ms / 27–30ms** | `WITH page AS MATERIALIZED`：先选出这一页的 id，再只对它们算派生列 |
| 会话详情响应 | 原样过网线 | gzip | 响应压缩中间件（`internal/api/compress.go`）；实测主 chunk 378KB → 线上 131KB。`gzip;q=0` 视为拒绝、Range / HEAD 不压、可压缩类型一律带 `Vary: Accept-Encoding` |
| 会话详情 handler | 整份 JSON 经编码器再拷贝再转义 | 流式写出 | 正文从磁盘直接流向响应（`writeTranscriptDetail`） |
| 客户端上传前探测 blob 是否已存在 | N 个 blob = N 次 HEAD（并发 4） | **1 次 POST** | `POST /api/blobs/exists`（≤2000 个）；旧服务端或失败时回退逐个 HEAD |
| 大会话详情页（5000 条消息 / 1335 段）首帧 | 1537–2254ms，主线程单块阻塞 1.1–1.9s | **176–267ms**，最长任务 ≤150ms | 渐进渲染（§3） |

### 等价性怎么保证的

- **redact 预筛是「必要条件」过滤**，不是近似：锚点 = 正则里必然逐字出现的字面量（或 ≤8 个成员的字符类展开），外加「核」= 锚点到第一个可空节点之间的必匹配后缀。字面量含 `*` 或 U+FFFD 的不作锚点（等长替换只会制造 `*`）；大小写不敏感的字面量只收纯 ASCII（折叠表与 Go `(?i)` 的折叠轨道一致）。差分测试 `TestPrefilterEquivalence` 从语法树生成 8302 个样本逐条对照朴素实现，`FuzzPrefilter` 跑 90s（24 万次执行）输出逐字节一致。
- **commit 预筛**：解码出的类型是 `tool_*` / `function_call*` ⟹ 原始行里必然逐字节出现 `"tool_` / `"function_call`，或者含 `\u` 转义——后一种情况老实解析。`TestScanCommitsEscapedTypes` 钉住转义这一支。
- **两条 SQL 改写**：ZCode 发现与任务列表的 WHERE / ORDER / LIMIT 原样保留，只是把计数与派生列挪到截断之后；连接都是 1:1 的 LEFT JOIN，不改变行数。
- **批量 blob 探测**：`TestBlobExistsBatchMatchesHead` 断言「在 existing 里」恰好等于「HEAD 返回 200」（本人 / 无 ACL / 授权后三种情形）；客户端只认自己问过的 sha，任何失败都回退 HEAD、宁重传不丢引用。

## 3. 网页渐进渲染（真实浏览器 A/B）

**改法**（`web/src/components/MessageFlow.tsx`）：超过 400 段的会话先渲染开头 400 段，占位（估高 120px/段）进入视口附近（1600px）再渲染一批（160 段）；每段 `memo`，外层 `content-visibility: auto`。

**测法**：无头 Chrome 158（CDP），隔离的 lumen-server + 一份 5000 条消息的合成会话（1335 段），新/旧前端交替各跑 4 轮，每轮关标签页。旧 = `HEAD` 的 `MessageFlow`。

| | 内容进 DOM | 首帧 | 主线程最长阻塞 |
|---|---|---|---|
| 旧（一次全渲染） | 1517–2233 ms | 1537–2254 ms | 单块 1148–1928 ms |
| 新（渐进） | 163–313 ms | 176–267 ms | 89–150 ms |

- 首屏之后停在 400 段不动（等 1s 仍是 400）。
- 逐屏滚动（每两帧滚 300 / 600 / 1200px）：**占位区露进视口 0 次**，滚动阶段没有 >50ms 的任务，全部 1335 段最终都渲染出来。
- 一步跳到底：181–216ms 内分 6 批渲染完（期间短暂可见占位区）。
- 阈值是量出来的：首屏 80 / 240 / 400 段的首帧都在 170–330ms（取数、解析 JSON、懒加载 markdown 分包这些固定开销占大头），所以放宽到 400 段——**Ctrl+F 搜不到、打印不到未渲染部分**是这条路的固有代价，常规会话不走它。

**代价与边界**：400 段以上的会话，没滚到之前 Ctrl+F 搜不到后面的内容、打印不到；拖动滚动条直接到底时会看到约 0.2s 的占位区。

## 4. 实测抓到并修掉的真问题

**gzip 中间件把大响应静默截断在 32768 字节**（本次改动引入，真实浏览器打开大会话白屏才发现）。

- 根因：`gzipResponseWriter.Write` 攒够 1KB 阈值的那一次把「先前攒下的 + 本次入参」一起写出，返回的 n 是总量（大于 `len(p)`），违反 `io.Writer` 契约。`io.Copy` 见到 `n != len(p)` 就按短写中止（`ErrShortWrite`），而详情 handler 没查这个错——**所有超过 32KB 的会话详情都被截断**。
- 修复：`Write` 只对本次入参记账；handler 记录 `io.Copy` 的错误（状态行已发出，改不了响应，但留下痕迹）。
- 回归测试：`TestCompressResponsesMultiChunk`（300KB 分 9 块 `io.Copy`，压与不压逐字节比对）+ `TestTranscriptDetailCompressed` 改用 200KB 会话、整份正文逐字节比对。**对旧实现确认是红的**（`io.Copy: n=0 err=invalid write result`）。
- 为什么之前没测出来：原测试的会话只有 5KB，`io.Copy` 一块就写完，走不到「阈值之后继续写」那条路径。**ResponseWriter 包装层的测试必须用多块写的大响应**，已记进 AGENTS.md 的 Gotchas。

## 5. 已知上限与没做的事

- **会话列表对「几乎什么都看不见」的用户仍是线性扫描**（10 万行实测）：只有自己上传的（约 0.5% 可见）4–5.6ms；完全没有可见会话的 **128ms**（改前 0.5–1.27s）。时间索引只能让它顺着读、不用排序，凑不够一页就得读完。真要消掉得把查询改成按「本人 + 各授权仓库」的索引流做归并（每一支都 AND 同一个可见性谓词），动的是 ACL 接缝，需要单独设计；成员可见会话稀疏之前不构成问题（5% 可见 = 0.13–0.27ms）。
- `ListVisibleRepos` 对普通成员仍是 O(N)（约 1.6µs/行）：覆盖索引只快 1.5 倍，没加。
- ingest 的请求体拷贝没动：判断收益小。
- 全局 `QueryClient.staleTime` 没加：23 个查询只有 17 处失效，加全局 staleTime 有读到旧数据的风险。
- 前端的「之前」数字来自同一会话早些时候的 SSR 测量（5000 条 1383ms）与本次浏览器 A/B（1.5–2.2s）；「之后」以浏览器 A/B 为准。`-tags wails` 形态只验证了能构建，桌面窗口里的滚动没有单独实测。
- 预筛的构建有预算（模式数 ≤4096、候选位图 64 个字）：规则表再涨下去时 `buildPrefilter` 会退回「全部正则都跑」的老路，不会出错，只是变慢。

## 6. 复现

```bash
cd lumen && export PATH="$PATH:/c/Program Files/Go/bin"
go test ./internal/redact/ -run XXX -bench . -benchtime 200ms          # RedactString / ContainsSecret / RedactSynthetic
go test ./internal/watcher/ -run XXX -bench Discover -benchtime 20x    # 发现一轮
go test ./internal/db/ -run TestPerfIndexesAreUsed                     # 两条索引确实被查询计划选中
go test ./internal/api/ -run 'TestCompressResponses|TestTranscriptDetailCompressed|TestBlobExistsBatchMatchesHead'
go test ./internal/redact/ -run TestPrefilterEquivalence               # 8302 个生成样本对照朴素实现
go test ./internal/redact/ -run XXX -fuzz FuzzPrefilter -fuzztime 60s
```

浏览器 A/B 的脚本是一次性的（CDP 驱动无头 Chrome：列表页点进详情，量首帧与长任务，再分别做「跳到底」与「逐屏滚动」），没有入库；要重做时照 §3 的测法。

## 7. DEFERRED-USER（真机手测）

- **A1** 真实长会话（>400 段）在常用浏览器里：滚动是否顺、滚动条是否合理、滚到底后 Ctrl+F 能搜到末尾内容、任务页内嵌会话同样生效。
- **A2** 打印 / 另存 PDF 一个 >400 段的会话：预期只有已渲染部分（§3 的边界），确认可接受或要求加「打印前全部渲染」。
- **A3** 服务端先升级、客户端后升级（或反过来）：旧客户端对 `/api/blobs/exists` 得到 404 → 回退逐个 HEAD，上传照常；新客户端对旧服务端同理。
- **A4** 局域网 / 低带宽下打开大会话详情：响应头有 `Content-Encoding: gzip`、`Vary: Accept-Encoding`。
