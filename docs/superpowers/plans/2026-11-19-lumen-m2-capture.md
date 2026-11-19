# Lumen M2（采集闭环）Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 端到端采集闭环：两家解析器 + 脱敏 + watcher + CLI + 前端四页，通过 10 条验收清单。

**Architecture:** 基于已合并的 M1（认证/ingest/ACL 谓词）。`internal/transcript` 补强类型与两家解析器（agentlogs fixtures golden 对照）；`internal/redact` 客户端上传前脱敏；`internal/watcher` 五态机 + commit 回读；`internal/client` + `cmd/lumen` 客户端七命令；服务端补 4 个读端点；`web/` React 四页嵌入。

**Tech Stack:** Go 1.27（modernc sqlite、chi、x/crypto、go-keyring 新增）；React 19 + Vite + TanStack Query + Tailwind + shadcn/ui（Bun 构建）；**GOPROXY 已配 goproxy.cn，npm 源如慢需配国内镜像**。

**Spec:** `docs/superpowers/specs/2026-11-19-lumen-m2-capture.md`

**约定（所有任务通用）：** 环境 `export PATH="$PATH:/c/Program Files/Go/bin"`；每个任务 TDD（test → fail → impl → pass → commit）；`go vet ./... && gofmt -l .` 必须干净；模块名 `lumen`。

---

## File Structure（新增/修改总览）

```
internal/transcript/  message.go message_test.go usage.go usage_test.go pricing.json
                      claudecode/{parse.go,convert.go,convert_test.go}
                      codex/{parse.go,tools.go,convert.go,convert_test.go}
                      testdata/（自 agentlogs/fixtures 拷贝）
internal/redact/      sensitive_files.go patterns.go redact_test.go
internal/api/         read_handlers.go read_test.go blob_handlers.go（blob ACL + checkBlobRefs 强化）
internal/watcher/     state.go state_test.go localstore.go discover.go upload.go
                      commit.go commit_test.go watch.go
internal/client/      api.go keyring.go settings.go settings_test.go
cmd/lumen/            main.go cmd_login.go cmd_status.go cmd_watch.go
                      cmd_install.go cmd_upload.go cmd_allow.go（含 deny）
web/                  Vite + React 四页 + 渲染注册表；server 侧 embed.go
```

---

### Task 1: Message 强类型（替换 M1 RawMessage 占位）

**Files:** Modify `internal/transcript/types.go`；Test `internal/transcript/message_test.go`

- [ ] 失败测试（核心断言）：

```go
func TestMessageRoundtrip(t *testing.T) {
	raw := `{"type":"tool-call","toolName":"Edit","input":{"file_path":"a.go","diff":"+x"},
		"output":{"userModified":false},"model":"claude-x"}`
	var m Message
	if err := json.Unmarshal([]byte(raw), &m); err != nil { t.Fatal(err) }
	if m.Type != MsgToolCall || *m.ToolName != "Edit" { t.Fatalf("%+v", m) }
	out, err := json.Marshal(m)
	if err != nil || !strings.Contains(string(out), `"file_path":"a.go"`) { t.Fatal(out, err) }
}
func TestMessageRejectsUnknownType(t *testing.T) {
	var m Message
	if err := json.Unmarshal([]byte(`{"type":"nope"}`), &m); err == nil { t.Fatal("want error") }
}
```

- [ ] 实现：`type Message struct { Type MessageType; Text string; Variant string; ToolName *string; Input, Output json.RawMessage; Error *string; Images []ImageRef; Timestamp *time.Time; Model *string }` + `MessageType` 六值常量（user/agent/thinking/tool-call/command/compaction-summary）+ `UnmarshalJSON` 按 `type` 判别（未知值报错）；`UnifiedTranscript.Messages` 改 `[]Message`（M1 的 `Message json.RawMessage` 删除，其 UnmarshalJSON 一并删）。`ImageRef{Sha256, MediaType string}` 新增。
- [ ] `go test ./internal/transcript/` 过；修 M1 测试 `types_test.go` 对 messages 的断言（仍应通过——user 消息 JSON 兼容）。
- [ ] Commit `feat(transcript): typed message union`

### Task 2: usage 聚合 + 静态价表

**Files:** Create `internal/transcript/usage.go`、`pricing.json`；Test `usage_test.go`

- [ ] 失败测试：

```go
func TestAggregateUsage(t *testing.T) {
	u := Aggregate([]ModelUsage{
		{Model: "anthropic/claude-sonnet-4-5", Usage: TokenUsage{InputTokens: 10, OutputTokens: 5, TotalTokens: 15}},
		{Model: "anthropic/claude-sonnet-4-5", Usage: TokenUsage{InputTokens: 20, CachedInputTokens: 3, OutputTokens: 7, TotalTokens: 30}},
	})
	if u.InputTokens != 30 || u.CachedInputTokens != 3 || u.OutputTokens != 12 || u.TotalTokens != 45 { t.Fatalf("%+v", u) }
}
func TestCostFromStaticPricing(t *testing.T) {
	usd := CostUSD([]ModelUsage{{Model: "anthropic/claude-sonnet-4-5",
		Usage: TokenUsage{InputTokens: 1_000_000, OutputTokens: 500_000, TotalTokens: 1_500_000}}})
	if usd <= 0 { t.Fatalf("cost %v", usd) } // sonnet-4-5: 3/15 per Mtok → 期望 10.5
}
func TestCostUnknownModelIsZero(t *testing.T) {
	if usd := CostUSD([]ModelUsage{{Model: "nope/x", Usage: TokenUsage{TotalTokens: 9}}}); usd != 0 { t.Fatal(usd) }
}
```

- [ ] 实现：`Aggregate([]ModelUsage) TokenUsage`（逐路求和）；`ModelUsage{Model string; Usage TokenUsage}` 类型；`CostUSD` 用 `//go:embed pricing.json` 的表（结构 `{"anthropic/claude-sonnet-4-5":{"input":3,"output":15,"cachedInput":0.3}, ...}`，单位 $/Mtok，覆盖 claude-sonnet/opus/haiku 4.x、gpt-5.x、gpt-5-codex 等 ~20 个常用键；**子任务：从 LiteLLM `model_prices_and_context_window.json` 提取**，实现者按此结构手写 ~20 条即可，值从 https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json 查或按公开定价填）；模型名匹配：先全名，否则小写化后双向 includes 首个命中；未命中返回 0。
- [ ] 测试过；Commit `feat(transcript): single-point usage aggregation + static pricing`

### Task 3: fixtures 拷贝 + claudecode 解析器

**Files:** Create `internal/transcript/testdata/`（拷贝）、`claudecode/parse.go`、`claudecode/convert.go`；Test `claudecode/convert_test.go`

- [ ] 拷贝测试数据（照抄，不修改内容）：

```bash
mkdir -p internal/transcript/testdata
cp ../agentlogs/fixtures/claudecode/{crud,compact,subagent,todos}.jsonl internal/transcript/testdata/
cp ../agentlogs/fixtures/codex/crud.jsonl internal/transcript/testdata/
```

- [ ] 失败测试（golden 行为规格——**这就是解析器的验收标准**）：

```go
func TestClaudeCodeCrud(t *testing.T) {
	tr, err := Convert(readTestdata(t, "crud.jsonl"), Options{})
	if err != nil { t.Fatal(err) }
	if tr.Source != "claude-code" || tr.ID == "" { t.Fatalf("%+v", tr) }
	if tr.MessageCount != len(tr.Messages) || tr.MessageCount < 5 { t.Fatalf("mc=%d msgs=%d", tr.MessageCount, len(tr.Messages)) }
	// 消息序列断言：首条 user；含 tool-call（Write/Read/Edit 之一）；tool-call 的 Output 非空（tool_result 回填）
	var hasUser, hasTool, hasAgent bool
	for _, m := range tr.Messages {
		switch m.Type { case MsgUser: hasUser = true; case MsgToolCall: hasTool = true; case MsgAgent: hasAgent = true }
	}
	if !hasUser || !hasTool || !hasAgent { t.Fatal("missing message kinds") }
	if tr.TokenUsage.TotalTokens == 0 { t.Fatal("usage not aggregated") }
	if tr.CostUSD == 0 { t.Fatal("cost not computed") }
	if tr.Git == nil || tr.Git.Branch == nil { t.Fatalf("git context: %+v", tr.Git) }
}
func TestClaudeCodeSidechainDropped(t *testing.T) {
	tr, _ := Convert(readTestdata(t, "subagent.jsonl"), Options{})
	for _, m := range tr.Messages { if m.Variant == "sidechain" { t.Fatal("sidechain leaked") } }
	// subagent fixture 主链消息保留
	if len(tr.Messages) == 0 { t.Fatal("no messages") }
}
func TestClaudeCodeCompaction(t *testing.T) {
	tr, _ := Convert(readTestdata(t, "compact.jsonl"), Options{})
	found := false
	for _, m := range tr.Messages { if m.Type == MsgCompactionSummary { found = true } }
	if !found { t.Fatal("no compaction-summary") }
}
```

（`readTestdata` helper 读 `../testdata/` 相对路径。）

- [ ] 实现规格（`parse.go` 负责记录解析、`convert.go` 组装）：
  1. 逐行 JSON，坏行跳过计数；记录字段：`uuid/parentUuid/isSidechain/isMeta/isCompactSummary/sessionId/cwd/gitBranch/version/costUSD/message{id,role,model,usage,content[],toolUseID}`（content 块：text/thinking/tool_use{ id,name,input }/tool_result{ tool_use_id,content,is_error }）
  2. **丢弃 isSidechain=true**；丢弃 isMeta 且非 compact 的纯告警记录
  3. 去重键 = 记录 uuid（Map 结构），parentUuid 建链但 M2 只按 timestamp 排序扁平化
  4. user 消息：content 为字符串或块数组；`<command-name>`+`<local-command-stdout>` 相邻合并为 `command` 消息；`<local-command-caveat>` 记录跳过
  5. assistant：content 数组拆分 → text 块=`agent`、thinking 块=`thinking`、tool_use 块=`tool-call`（挂 model/usage）；对应 user 记录里的 tool_result 按 `tool_use_id` 回填 Output（is_error → Error 字段）
  6. isCompactSummary → `compaction-summary`
  7. usage 聚合走 Task 2 的 `Aggregate`；原生 costUSD 优先：记录含数值 costUSD 时求和 >0 则直接用作 CostUSD，否则 `CostUSD(modelUsages)`
  8. git：cwd + gitBranch → `GitContext{Branch}`（Repo 留空，由客户端上传前的 repo 解析填充——fork 的多 cwd 归因 M2 简化为「取 cwd 的 .git/config origin 归一化」，见 Task 9 upload.go）
- [ ] 全部测试过（含 M1 的）；Commit `feat(transcript): claudecode converter with golden fixtures`

### Task 4: codex 解析器（含工具重建）

**Files:** Create `codex/parse.go`、`codex/tools.go`、`codex/convert.go`；Test `codex/convert_test.go`

- [ ] 失败测试：

```go
func TestCodexCrud(t *testing.T) {
	tr, err := Convert(readTestdata(t, "codex-crud.jsonl"), Options{}) // 拷贝时重命名避免与 claudecode/crud 冲突
	if err != nil { t.Fatal(err) }
	if tr.Source != "codex" { t.Fatal(tr.Source) }
	// 消息序列：user → (thinking|tool-call)+ → agent；tool-call 的 Output 已从 function_call_output 回填
	// 工具重建断言：存在 toolName 为 Read/Grep/Edit 之一的 tool-call（来自 shell 重建），其余保持 Bash
	var rebuilt, bash bool
	for _, m := range tr.Messages {
		if m.Type != MsgToolCall { continue }
		if *m.ToolName == "Bash" { bash = true } else { rebuilt = true }
	}
	if !bash { t.Fatal("no Bash tool-call") }
	if !rebuilt { t.Fatal("no rebuilt tool-call (cat/rg/apply_patch)") }
	if tr.TokenUsage.TotalTokens == 0 { t.Fatal("usage not aggregated from token_count events") }
}

func TestShellRebuildRules(t *testing.T) { // 表驱动，tools.go 的单元级验收
	cases := []struct{ cmd, want string }{
		{`cat src/main.go`, "Read"},
		{`cat <<'EOF' > file.txt\nhello\nEOF`, "Write"},
		{`rg -n "foo" src/`, "Grep"},
		{`git status`, "Bash"},           // 不重建
		{`sed -n '1,20p' a.go`, "Read"},  // 可选重建；不实现则删此行
	}
	for _, c := range cases {
		if got := RebuildToolName(c.cmd); got != c.want { t.Errorf("%q → %q want %q", c.cmd, got, c.want) }
	}
}
```

- [ ] 实现规格：
  1. `parse.go`：rollout 事件流 `{timestamp, type, payload}`；`session_meta`（取 cwd/git.branch/cli_version）、`turn_context`（更新 cwd）、`event_msg`（只取 `token_count`：`info.total_token_usage` 全量或 `last_token_usage` 增量——按 fork 语义：优先 last 累加，缺 last 用 total 差分）、`response_item`（message user/assistant、reasoning→thinking、function_call{name,arguments,call_id}、function_call_output{call_id,output}）
  2. `tools.go`：`RebuildToolName(cmd string) string`——`cat <path>`（无重定向）→Read；`cat <<'EOF' > path`（heredoc 写）→Write；`rg ...`→Grep；`apply_patch` 参数含 `*** Update File:`→Edit；其余 Bash。重建后 Input/Output 由 convert 组装（cat→Read 的 output 用 function_call_output 文本；apply_patch→Edit 的 input.diff 取 patch 正文）
  3. `convert.go`：消息组装 + usage（token_count 聚合进 `Aggregate`，无逐消息 usage 时单 ModelUsage{model: session_meta.model 或 "openai/gpt-5-codex"}）+ git（session_meta.payload.git.branch/repository_url）
- [ ] 测试过；Commit `feat(transcript): codex converter with shell tool rebuild`

### Task 5: redact 模块

**Files:** Create `internal/redact/sensitive_files.go`、`patterns.go`、`redact_test.go`

- [ ] 失败测试（行为规格）：

```go
func TestSensitiveFilePatterns(t *testing.T) {
	for _, p := range []string{".env", ".env.production", "/home/u/.env.local", "~/.ssh/id_rsa",
		"server.pem", ".aws/credentials", ".npmrc", "secrets.yml", "service-account.json"} {
		if !IsSensitiveFile(p) { t.Errorf("%q should be sensitive", p) }
	}
	for _, p := range []string{".env.example", "package.json", "README.md", "environment.ts"} {
		if IsSensitiveFile(p) { t.Errorf("%q should NOT be sensitive", p) }
	}
}
func TestRedactTranscript(t *testing.T) {
	tr := &transcript.UnifiedTranscript{Messages: []transcript.Message{
		{Type: transcript.MsgToolCall, ToolName: str("Read"), Input: raw(`{"file_path":".env"}`), Output: raw(`"API_KEY=sk-ant-abc123def456ghi789x"`)},
		{Type: transcript.MsgToolCall, ToolName: str("Bash"), Input: raw(`{"command":"cat .env"}`), Output: raw(`{"stdout":"TOKEN=ghp_abcdefghijklmnopqrstuvwxyz123456"}`)},
	}}
	Redact(tr)
	if !strings.Contains(string(tr.Messages[0].Output), "****") { t.Fatal("read output not masked") }
	if !strings.Contains(string(tr.Messages[1].Output), "****") { t.Fatal("bash stdout not masked") }
}
func TestSecretPatterns(t *testing.T) {
	if !ContainsSecret("sk-ant-api03-abcdefghij1234567890") { t.Fatal("anthropic key missed") }
	if !ContainsSecret("ghp_16C7e42F292c6912E7710c838347Ae178B4a") { t.Fatal("github pat missed") }
	if ContainsSecret("hello world 12345") { t.Fatal("false positive") }
}
```

- [ ] 实现规格：
  1. `IsSensitiveFile(path)`：45 条规则照抄 fork `redact-sensitive-files.ts` 的 `SENSITIVE_FILE_PATTERNS`（.env 系列+排除 example/sample/template、shell rc/history、id_*、.pem/.key、.aws、.npmrc/.netrc/.git-credentials、.kube、secrets.yml、service-account.json 等）
  2. `Redact(tr *UnifiedTranscript)`：遍历消息——Read/Write/Edit 按 file_path 敏感→Output/Input(diff) 整段 `*`（保留空白）；Bash 按命令 token 触及敏感文件→Output 的 stdout/stderr 整段遮蔽；随后全树做密钥正则等长替换
  3. `patterns.go`：~30 条精选正则常量（sk-/sk-ant-/sk-proj-、ghp_/gho_/github_pat_、glpat-、JWT eyJ…、postgres|mysql|mongodb|redis://user:pass@、AKIA[0-9A-Z]{16}、xoxb-、-----BEGIN.*PRIVATE KEY-----、api_key=、Bearer 后长 token 等）编译为单一 `[]*regexp.Regexp`；`ContainsSecret(s)` 与 `RedactLengthPreserving(s)`（非空白→`*`，保留 JSON 结构字符 `{}[]",:` 与空白）
- [ ] 测试过；Commit `feat(redact): sensitive-file + secret pattern redaction`

### Task 6: 服务端读端点（repos/transcripts 列表/详情）

**Files:** Create `internal/api/read_handlers.go`；Modify `server.go` 注册；Create `internal/db/queries.go`；Test `read_test.go`

- [ ] 失败测试（集成，基于现有 newTestServer helper + 直接插库造数据）：

```go
func TestListTranscriptsACL(t *testing.T) {
	s, ts := newTestServer(t)
	admin := createPasswordUser(t, s, "admin", "pw123456")          // 第一个=admin
	member := mustCreateUser(t, s, "member"); other := mustCreateUser(t, s, "other")
	repo := mustCreateRepo(t, s, "github.com/o/r")
	t1 := mustCreateTranscript(t, s, repo, other.ID)
	mustStoreTranscriptJSON(t, s, t1, other.ID, `{"v":1,"messages":[]}`)
	// member 列表：看不到 other 的
	got := authedGet(t, ts, loginAs(t, ts, member), "/api/transcripts")
	if len(got.Transcripts) != 0 { t.Fatal("acl leak") }
	// admin 授权后可见
	s.DB.GrantRepoAccess(member.ID, repo)
	got = authedGet(t, ts, loginAs(t, ts, member), "/api/transcripts")
	if len(got.Transcripts) != 1 { t.Fatal("grant not effective") }
	// owner 自己始终可见（other 登录列表 1 条）；详情含 messages 原文
	detail := authedGet(t, ts, loginAs(t, ts, other), "/api/transcripts/"+t1)
	if !strings.Contains(detail.Raw, "messages") { t.Fatal("detail missing stored json") }
	// repo 过滤 + cursor：第二页为空
	_ = admin
}
```

- [ ] 实现：
  - `internal/db/queries.go`：`ListVisibleTranscripts(userID string, repoID *string, cursor string, limit int) ([]TranscriptRow, error)`——SQL 拼 `CanSee` 同构谓词（`t.user_id=? OR role='admin' OR EXISTS(repo_acl...)`，见 acl.go，允许抽公共 WHERE 片段函数但保持单文件）；keyset `(created_at,id)`；`GetTranscriptForUser(userID, rowID) (*TranscriptRow, error)`（谓词同）
  - handlers：`GET /api/repos`（`SELECT r.* FROM repos r WHERE owner命中 OR admin OR EXISTS acl`）、`GET /api/transcripts`（query: repo/cursor/limit≤100 默认 20）、`GET /api/transcripts/{id}`（行 + 读 `BlobDir/transcripts/<ownerID>/<id>.json` 全文返回 `transcript` 字段 + `commits` 数组）
  - 注册路由（requireAuth 组）
- [ ] 测试过；Commit `feat(api): read endpoints with ACL filtering`

### Task 7: blob 端点 + checkBlobRefs ACL 化

**Files:** Create `internal/api/blob_handlers.go`；Modify `ingest.go` 的 `checkBlobRefs`；Test 并入 `read_test.go`

- [ ] 失败测试：上传 transcript A（owner=userA，引用 sha X 且随传 blob X）→ userB（无 ACL）`GET /api/blobs/X` → 403；admin → 200 且内容逐字节；userB 二次 ingest 引用 sha X 不随传 → 403（checkBlobRefs 生效：无权引用他人 blob）
- [ ] 实现：`GET/HEAD /api/blobs/{sha}`——`EXISTS(transcript_blobs JOIN transcripts WHERE sha=? AND CanSee(user))` → 读 `BlobDir/blobs/<sha>` 返回（Content-Type 存的 media_type；HEAD 只探存在）；`checkBlobRefs(tx, user, raw)`：解析 transcript JSON 中全部 `{"sha256":"..."}` 引用，对未随请求上传的每个 sha 查 `transcript_blobs JOIN transcripts` 可见性，任一不可见 → 403 `blob_forbidden`（替换 M1 no-op；签名加入 user）
- [ ] 测试过；Commit `feat(api): blob serving + reference ACL enforcement`

### Task 8: watcher 状态机（完整移植 fork 已验证实现）

**Files:** Create `internal/watcher/state.go`；Test `state_test.go`

- [ ] 失败测试（对照 fork `watch-state.test.ts` 五场景）：

```go
func TestDecideFileAction(t *testing.T) {
	fp := FileState{MtimeMs: 1000, Size: 200}
	if got := DecideFileAction(nil, fp, ""); got.Action != Record { t.Fatal(got) }
	w1 := DecideFileAction(&FileState{1000, 200, 0}, fp, "")
	if w1.Action != Wait { t.Fatal(w1) }
	w2 := DecideFileAction(&FileState{1000, 200, 1}, fp, "")
	if w2.Action != Ready { t.Fatal(w2) }
	r := DecideFileAction(&FileState{1000, 200, 1}, FileState{2000, 300}, "")
	if r.Action != Reset || r.State.StableRounds != 0 { t.Fatal(r) }
	sk := DecideFileAction(&FileState{1000, 200, 1}, fp, Fingerprint(fp))
	if sk.Action != SkipUploaded { t.Fatal(sk) }
}
```

- [ ] 完整实现（照抄语义）：

```go
type Action int
const (Record Action = iota; Reset; Wait; SkipUploaded; Ready)
type FileState struct { MtimeMs int64; Size int64; StableRounds int }
type Decision struct { Action Action; State FileState }
const StableRounds = 2
func Fingerprint(s FileState) string { return fmt.Sprintf("%d:%d", s.MtimeMs, s.Size) }
func DecideFileAction(prev *FileState, cur FileState, persistedFp string) Decision {
	if prev == nil { return Decision{Record, cur} }
	if prev.MtimeMs != cur.MtimeMs || prev.Size != cur.Size {
		cur.StableRounds = 0; return Decision{Reset, cur} }
	cur.StableRounds = prev.StableRounds + 1
	if cur.StableRounds < StableRounds { return Decision{Wait, cur} }
	if persistedFp == Fingerprint(cur) { return Decision{SkipUploaded, cur} }
	return Decision{Ready, cur}
}
```

- [ ] 测试过；Commit `feat(watcher): debounce state machine`

### Task 9: watcher 本地存储 + discovery + upload 客户端

**Files:** Create `internal/watcher/localstore.go`、`discover.go`、`upload.go`；Test `localstore_test.go`、`discover_test.go`

- [ ] 失败测试：
  - localstore：`Open(path)` 建表 `kv(k TEXT PRIMARY KEY, v TEXT)`；`SetFingerprint(path, fp)` / `GetFingerprint(path)` / `KnownCommit(sha)` / `AddCommit(sha)`（事务 upsert；进程内缓存加速）
  - discover（真实家目录有 agentlogs 会话文件的开发机上可跑，或用 t.TempDir + HOME 覆盖）：
    ```go
    func TestDiscoverFindsFiles(t *testing.T) {
      dir := t.TempDir() // 造 ~/.codex/sessions/2026/11/19/rollout-x.jsonl + .zst + ~/.claude/projects/P/s.jsonl
      files := Discover(DiscoverConfig{CodexDir: filepath.Join(dir, "codex"), ClaudeDir: filepath.Join(dir, "claude")})
      // 断言：找到 2 个 jsonl（.zst 被排除）；每个含 Source/Path/SessionID 从文件名或 session_meta 提取；按 mtime 倒序
    }
    ```
  - upload（httptest 假 server 验证协议）：
    ```go
    func TestUploadBuildsMultipart(t *testing.T) {
      // httptest server 断言：Bearer 头、sha256 字段=body sha、unifiedTranscript 字段、blob:<sha> 文件字段
      // 返回 {"id":"x","status":"created"} → Upload() 解析返回
    }
    ```
- [ ] 实现规格：
  - `discover.go`：`DiscoveredFile{Path, Source transcript.Source, SessionID string, Cwd string}`；Codex 目录 walk 收集 `rollout-*.jsonl`（排除 `.zst`），SessionID 从文件名 UUID 段提取；Claude 目录 walk `*.jsonl`，SessionID=文件名去扩展名；**cwd 提取**：Codex 读首个 `session_meta` 行 payload.cwd；Claude 读首个含 cwd 字段的记录；limit（mtime 倒序截断）+ All（backfill）
  - `upload.go`：`Upload(ctx, serverURL, token string, tr *transcript.UnifiedTranscript, blobs map[string][]byte) (UploadResult, error)`——构造 multipart（`sha256`/`unifiedTranscript`/`blob:<sha>`），POST `/api/ingest`，Bearer，10s 超时；响应 `{id,status}` 解析。**git repo 填充在此**：tr.Git.Repo 为空时按 `resolveRepoID(cwd)`（读 `<cwd>/.git/config` 的 remote origin URL → 归一化 `host/owner/repo`；无 origin 返回 nil → 私有会话）——手写 config INI 解析（照 fork shared/git.go 语义）
- [ ] 测试过；Commit `feat(watcher): localstore, discovery, upload client`

### Task 10: watcher commit 回读

**Files:** Create `internal/watcher/commit.go`；Test `commit_test.go`

- [ ] 失败测试（内联构造两家文件）：

```go
func TestScanClaudeCommits(t *testing.T) {
	file := writeTemp(t, []string{
		`{"uuid":"a","type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"git commit -m \"x\""}}]}}`,
		`{"uuid":"b","type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"[main abc1234] x\n 1 file changed"}]}}`})
	commits := ScanClaudeCommits(file)
	if len(commits) != 1 || commits[0].Sha != "abc1234" || commits[0].Branch != "main" { t.Fatal(commits) }
}
func TestScanCodexCommits(t *testing.T) { /* function_call exec_command cmd 含 git commit + function_call_output [branch sha] title */ }
```

- [ ] 实现：`Commit{Sha, Title, Branch, Timestamp}`；正则 `\[( [\w/-]+)( \(root-commit\))? ([a-f0-9]{7,40})\] (.+)`（照 fork parse*FromOutput）；`ReportCommits(ctx, serverURL, token, transcriptClientID string, cwd string, commits []Commit, store *LocalStore)`——`GET`（无）直接 `POST /api/commit-track`（transcript_id 用 SessionID？**注意**：M1 commit-track 按 `transcript_id`（agent 会话 id）查 owner——fork 语义；上传后 server 返回的 DB id 用于链接但 commit-track 用会话 id。保持一致：transcript_id=SessionID）；sha 去重走 localstore
- [ ] 测试过；Commit `feat(watcher): commit extraction from both transcript formats`

### Task 11: watcher 主循环

**Files:** Create `internal/watcher/watch.go`

- [ ] 无独立单测（由 Task 16 联调验收覆盖）；实现规格：
  - `Run(ctx, cfg)`：单例锁（listen `127.0.0.1:49731`，占用即退出打印 already running）；循环 = discover → 每文件 DecideFileAction（内存 states + localstore 指纹）→ Ready 时：解析器（按 Source 分发 transcript/claudecode|codex Convert）→ `redact.Redact` → `upload.Upload` → SetFingerprint → commit 扫描/上报
  - 未登录（token 无）整轮跳过 + warn 一次；单文件失败计数、连续整轮失败指数退避 10s→60s；`--once` 三轮快速扫描后退出；`--backfill` = discover All + 相同流程
  - **认证信息来源**：`internal/client`（Task 12）的 `LoadServerConfig()`（host+token）
- [ ] `go build` 过；Commit `feat(watcher): main loop`

### Task 12: client（API 客户端 + keyring + settings）

**Files:** Create `internal/client/{api.go,keyring.go,settings.go}`；Test `settings_test.go`

- [ ] 失败测试：
  - settings：默认 `{Mode:"denylist", Repos:map[string]RepoSetting{}}`；`Allow("github.com/o/r")`/`Deny`/`IsAllowed(repoID)`——denylist：显式 deny → false 否则 true；allowlist：显式 allow → true 否则 false（照 fork 语义）；读写 `~/.config/lumen/settings.json`（env `LUMEN_CONFIG_DIR` 可覆盖便于测试）
  - api（httptest）：`DeviceLogin(ctx, host)`——POST /api/device/code → 返回 userCode+verificationURL；`PollToken(ctx, host, deviceCode)` → pending 轮询直到 token；`Status(ctx, host)` GET /api/me
  - keyring：`SaveToken(host, token)` / `LoadToken(host)`——thin wrapper of go-keyring（service `lumen`, user=host）；**测试跳过真实 keyring**（Windows CI 弹窗），用接口 `SecretStore` + 内存实现注入
- [ ] 实现：`ServerConfig{Host string}` 存 `%LOCALAPPDATA%\lumen\server.json`（host 记录）；token 走 keyring
- [ ] 测试过；Commit `feat(client): api client, keyring token store, allow/deny settings`

### Task 13: cmd/lumen CLI（七命令）

**Files:** Create `cmd/lumen/main.go` 及 `cmd_login.go cmd_status.go cmd_watch.go cmd_install.go cmd_upload.go cmd_allow.go`

- [ ] 实现（stdlib flag + 手写 `map[string]func([]string) error` 分发）：
  - `login <host>`：DeviceLogin → 打印 URL+码并尝试 `open`（exec `cmd /c start`）→ PollToken（5s 间隔，pending/slow_down 处理）→ SaveToken → 提示 install
  - `status`：LoadToken → GET /api/me → 打印用户/角色/host；探测 49731 端口报告 watcher 运行态
  - `watch [--once|--backfill|--interval]`：调 watcher.Run
  - `install`：自举（`os.Executable()` != `%LOCALAPPDATA%\Programs\lumen\lumen.exe` 时复制自身+设 `LUMEN_CLI_PATH`？**不需要**——纯 watcher 无 hook 读环境变量；只需复制到稳定路径）→ `reg add HKCU\...\Run /v LumenWatcher /d "\"<path>\" watch --quiet"`（exec reg.exe）→ detached `exec.Command(self, "watch", "--quiet")`（windowsHide）→ 幂等（已注册提示 skip）
  - `upload [file]`：解析（按文件路径判定 source：含 `.codex/sessions` → codex，`.claude/projects` → claudecode）→ redact → upload → 打印结果
  - `allow/deny`：cwd → resolveRepoID → settings 更新（复用 Task 9 的 resolveRepoID，放 `internal/client/repo.go` 共享）
  - 无参数：已登录 → install 流程提示；未登录 → login 引导（host 取 `--host` 参数或交互输入）；TTY 结束前 "Press Enter"
- [ ] 手动冒烟：`go run ./cmd/lumen status`（未登录提示）等；`go vet`/build 过
- [ ] Commit `feat(cli): lumen client commands`

### Task 14: 前端骨架（Vite + embed + 路由 + API 层 + 登录/device 页）

**Files:** Create `web/`（package.json、vite.config.ts、tsconfig、index.html、src/main.tsx、src/api.ts、src/pages/{Login.tsx,Device.tsx}）；Create `internal/api/embed.go`；Modify `cmd/lumen-server/main.go`

- [ ] 步骤：
  1. `cd web && bun create vite@latest . --template react-ts`（或手写等价脚手架）→ 装 `@tanstack/react-query react-router-dom tailwindcss`；Tailwind v4 初始化（`@import "tailwindcss"`）；shadcn 初始化（`bunx --bun shadcn@latest init` + `add button input card`）
  2. `vite.config.ts`：`server.proxy['/api'] = 'http://127.0.0.1:3000'`；`build.outDir = ../internal/api/webdist`（gitignore）
  3. `internal/api/embed.go`：`//go:embed all:webdist` + `RegisterStatic(router)`（无文件时 dev 提示走 Vite）；main.go 挂载；**embed 空目录会编译错**——先放占位 `webdist/index.html`（`lumen`）构建后替换
  4. `src/api.ts`：`api<T>(path, init)` fetch 封装（cookie credentials；401 → 跳 /login）
  5. `Login.tsx`：用户名/密码表单 → `POST /api/auth/password/login` → 成功跳 `/`；页角显示 host
  6. `Device.tsx`（CLI 登录硬依赖）：`?code=XXXX` 或输入框展示 8 位码 → 已登录显示 Approve/Deny 按钮 → `POST /api/device/approve`（**服务端补端点**：body `{user_code}`，requireAuth 下调 auth.ApproveDeviceCode(UserFrom(r).ID, code)，deny 同理——加入本任务 server 侧小改 + 测试）
- [ ] 验证：`bun run dev` + `go run ./cmd/lumen-server`，浏览器手测登录与 device 页（与 CLI login 联动手测）
- [ ] Commit `feat(web): vite skeleton, embed, login + device approval pages`

### Task 15: 前端列表 + 详情页（渲染注册表）

**Files:** Create `web/src/pages/{List.tsx,Detail.tsx}`、`web/src/components/renderers/{index.tsx,diff.tsx,bash.tsx,file.tsx,grep.tsx,json.tsx,markdown.tsx}`、`web/src/components/MessageFlow.tsx`

- [ ] 实现规格：
  - `List.tsx`：`useQuery(['/api/transcripts', repo, cursor])` 无限滚动（IntersectionObserver）；仓库筛选 Select（/api/repos）+ 防抖搜索（前端过滤 summary）；行：source 图标/模型/仓库:分支/+~− 行数/相对时间/visibility 徽章（owner 徽章）
  - `Detail.tsx`：`useQuery('/api/transcripts/'+id)` → 头部元信息 + `MessageFlow` + 右侧 commits 列表
  - `MessageFlow`：分段逻辑——`user/command/每段最后一条 agent` 为重要消息，连续 tool-call/thinking 折叠为 `N steps` 可展开组（fork 的 message-segments 语义）；消息锚点 `#m-<i>`
  - 渲染注册表：`const renderers: Record<string, (m: Message) => JSX.Element>`；`index.tsx` 导出 `RenderTool(m)`：命中 toolName 用特化（Edit/Write→diff.tsx 简易 diff 行染色 +−；Read/file.tsx `<pre>` 带行号；Grep/grep.tsx 按行号分组；Bash/bash.tsx 命令 code + 输出 pre + ANSI 剥离；TodoWrite/json.tsx）否则 json.tsx（pretty JSON 折叠）；markdown.tsx 用 `react-markdown`（+`remark-gfm`）渲染 agent/thinking 文本；**M2 不引 @pierre/diffs 等重渲染库**（M4 打磨）
  - 样式：Tailwind 暗色主题基调，shadcn Card/Collapsible 组合；不追求像素级，干净可读
- [ ] 手测：Task 16 联调时用真实数据过一遍全部渲染分支
- [ ] Commit `feat(web): transcript list + detail with renderer registry`

### Task 16: 联调验收（10 条清单）

**Files:** 无新文件（验收驱动修复）；Create `docs/superpowers/notes/m2-acceptance.md`（记录结果）

- [ ] 按 spec §8 十条逐一执行并记录证据（server 起本地、seed-admin、成员账号；`lumen login` 走真实浏览器；test-team-ai-2 真实 Codex+Claude 会话各一（编辑+commit+push）；权限矩阵三步；详情渲染检查单；.env 脱敏；幂等续聊；双击 exe 引导+自启）
- [ ] 发现的问题当场修（走 mini TDD：补测试再修）
- [ ] 全过 → 更新验收文档 Commit `docs: M2 acceptance passed`；`git switch main && git merge m2-capture --no-ff`

---

## Self-Review

1. **Spec 覆盖**：§3 消息/解析器→Task 1-4；§4 脱敏→Task 5；§5 watcher/CLI→Task 8-13；§6 读端点→Task 6-7；§7 前端→Task 14-15；§8 验收→Task 16。✓（spec §5.3 的 `lumen allow/deny` 在 Task 13 + Task 12 settings。）
2. **占位符**：Task 3/4/5/9 的"实现规格"是行为规格+断言（有测试代码与规则明细），无 TBD。Task 15 前端为规格式（渲染分支清单明确）。
3. **类型一致性**：`DecideFileAction` 返回值 Task 8 定义 `Decision{Action,State}`，Task 11 使用同构；`transcript.Message` 六类型常量 `MsgUser/MsgAgent/MsgThinking/MsgToolCall/MsgCommand/MsgCompactionSummary` 全计划统一；`Upload(serverURL, token, tr, blobs)` 在 Task 9 定义、Task 11/13 复用；commit-track 的 `transcript_id` 统一为 agent 会话 ID（Task 10 与 M1 语义对齐）。
