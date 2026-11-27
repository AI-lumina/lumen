# Lumen 分享 S1「设备与清单」 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 让每台设备上的 lumen 把本机的 skill 与 MCP 清单（只有元数据）上报给服务端，网页上能看到「我的清单」与「我的设备」。

**Architecture:** 新增三个包。`internal/share` 是两端共享的 wire 类型与纯函数（密钥槽、内容指纹），两端不各自解析 JSON。`internal/agentcfg` 知道 Claude Code 与 Codex 把用户级的 skill 和 MCP 配置放在哪、是什么格式，只做探测与读取。`internal/library` 是客户端的分享循环：扫描、归并、上报、取指令，跑在 watcher 进程的独立 goroutine 里，通过 `watcher.Config.ShareLoop` 注入，两个包互不依赖。服务端新增 `devices` 与 `device_catalog` 两张表的读写，以及设备侧（只认 Bearer）与分享侧两组端点。

**Tech Stack:** Go 1.27（新增直接依赖 `github.com/pelletier/go-toml/v2`，用来读 Codex 的 `config.toml`）；modernc.org/sqlite 与内嵌迁移；React 19 + Vite 7 + Tailwind v4 + TanStack Query。

**Spec:** `docs/superpowers/specs/2026-11-27-lumen-share-design.md`（下称"设计文档"；§15 是计划阶段的修订，与前文有出入时以它为准）

**本计划属于一个系列。** 设计文档的四个里程碑各有一份计划，后一份要等前一份落地后再写，因为它引用前一份落地之后的真实类型：

| 计划 | 内容 | 状态 |
|---|---|---|
| S1 设备与清单（本计划） | 设备登记、清单扫描与上报、我的清单、我的设备 | 本文件 |
| S2 发布 | 打包与上传草稿、密钥槽、预览确认、分享列表与开关 | 待写 |
| S3 安装 | 取回并落盘：skill 用目录链接，MCP 写进两家的配置 | 待写 |
| S4 生命周期 | 三方合并更新、本地修改备份、卸载、撤回并卸载、自动保持一致 | 待写 |

---

**约定（所有任务通用）：**

- 在分支 `share` 上工作（Task 0 会建）。开工前 `git branch --show-current` 必须输出它。
- 每个 shell 开头：`export PATH="$PATH:/c/Program Files/Go/bin"`，并位于 `lumen/` 仓库根目录。
- 每个任务 TDD：先写失败的测试 → 跑一遍确认它失败 → 最小实现 → 跑到通过 → 提交。
- 提交前门禁必须干净：`go vet ./... && test -z "$(gofmt -l .)" && go test ./... -count=1`。`gofmt -l .` 退出码恒为 0，所以要看输出是否为空。写完 Go 代码先跑 `gofmt -w <改动的文件>`。
- **只用显式路径 `git add`**，不要 `git add -A` / `git add .`：`internal/api/webdist/` 是构建产物，不能提交。
- 模块名 `lumen`，import 路径以 `lumen/` 开头。
- **任何测试都不得读真实的 `~/.claude`、`~/.codex`、`~/.agents`、`~/.claude.json`**。目录一律通过参数显式传入；需要家目录的测试用 `t.Setenv` 指到临时目录（Windows 上 `os.UserHomeDir` 读的是 `USERPROFILE`，两个都要设）。M2 验收曾把真实会话误传到临时服务器。
- 写 Go 测试文件时不要给包里已有的辅助函数重名：`internal/db` 已有的测试辅助不导出，新辅助用本计划里的名字。
- 本计划的全部代码在编写时已在仓库的**临时副本**上整体干跑过一遍：每个提交点单独可构建、测试通过，web 构建通过，另外用真实的 `lumen-server` 与 `lumen` 两个进程跑通了进程级冒烟。**照抄即可。** 若某一步与真实代码对不上，停下来报告，不要绕过，也不要自行改写。
- 各任务里标着「干跑时修掉的真问题」的说明，是写这段代码时被测试抓出来的缺陷。它们解释了代码为什么长这样，照抄时不要"简化"回去。

---

## File Structure（新增/修改总览）

```
internal/share/                 [新建包] 两端共享：wire 类型、密钥槽、内容指纹
  share.go                      MCPSpec、Canonical、ContentSHA、ValidName、SupportedAgents
  secrets.go                    SensitiveName、SlotName、ExtractSecrets
  skill.go                      SkillManifest、SkillExcluded、ParseFrontmatter
  wire.go                       Device、CatalogItem、CatalogReport、Job
  secrets_test.go skill_test.go
internal/db/
  migrations/0002_shares.sql    [新建] 七张表一次建好
  shares.go                     [新建] devices 与 device_catalog 的读写
  shares_test.go                [新建]
internal/agentcfg/              [新建包] agent 探测、skills 目录、MCP 配置读取
  agentcfg.go link.go mcp_claude.go mcp_codex.go
  agentcfg_test.go link_test.go mcp_test.go
internal/client/
  settings.go                   [修改] 清单上报的开关
  share.go share_test.go        [新建] 设备侧的三个调用
internal/library/               [新建包] 分享循环
  library.go                    Config、Syncer、Run、Tick
  scan.go                       Scan
  library_test.go
internal/auth/session.go        [修改] TokenHash
internal/api/
  middleware.go                 [修改] requireBearer、SessionHashFrom
  server.go                     [修改] 路由
  share_handlers.go             [新建]
  share_handlers_test.go        [新建]
  share_e2e_test.go             [新建] 真实的客户端循环对着真实的 handler
internal/watcher/watch.go       [修改] Config.ShareLoop、startShareLoop
  share_loop_test.go            [新建]
cmd/lumen/cmd_share.go          [新建] lumen share on|off
  cmd_watch.go main.go          [修改]
web/src/pages/Shares.tsx        [新建]
  main.tsx pages/List.tsx types.ts   [修改]
scripts/share-s1-smoke.sh       [新建] 进程级冒烟
docs/superpowers/notes/share-s1-acceptance.md   [新建] 验收记录
go.mod go.sum                   [修改] 新增 TOML 依赖
```

依赖方向，不许出现环：`watcher → library → {client, agentcfg, share, redact}`；`agentcfg → share`；`api → {db, auth, share}`；`watcher` 不认识 `library`（靠 `Config.ShareLoop` 这个函数字段注入）。

---

### Task 0: 开工前检查

**Files:** 无新建

- [ ] **Step 1: 建分支**

Run:
```bash
cd lumen
git branch --show-current
git status --short
```
Expected: 分支是 `main`。如果 `git status` 里有 ` M internal/api/webdist/index.html`，先还回去再切分支（它是构建产物）：

```bash
git checkout -- internal/api/webdist/index.html
git switch -c share
git branch --show-current
```
Expected: 输出 `share`。

- [ ] **Step 2: 确认基线全绿**

Run: `go vet ./... && test -z "$(gofmt -l .)" && go test ./... -count=1`
Expected: 所有包 `ok`。

- [ ] **Step 3: 提交设计文档与本计划**

设计文档与本计划此刻还是未跟踪的文件：

```bash
git add docs/superpowers/specs/2026-11-27-lumen-share-design.md
git commit -m "docs: design spec for skill/MCP sharing"
git add docs/superpowers/plans/2026-11-27-lumen-share-s1-devices-catalog.md
git commit -m "docs: implementation plan for share S1, devices and catalog"
```

- [ ] **Step 4: 确认 Go 模块代理**

Run: `go env GOPROXY`
Expected: `https://goproxy.cn,direct`。不是的话执行 `go env -w GOPROXY=https://goproxy.cn,direct`（本机连不上 proxy.golang.org）。

---

### Task 1: `internal/share`：两端共享的类型与纯函数

这个包是整个功能的唯一类型来源。wire 类型在这里一次定义好，后面的三份计划不再改它。密钥槽是「密钥不上传」的落点：MCP 定义里该保护的值换成 `{{lumen-secret:<槽名>}}`，清单与草稿里都不会出现原始值。

**Files:**
- Create: `internal/share/secrets_test.go`
- Create: `internal/share/skill_test.go`
- Create: `internal/share/share.go`
- Create: `internal/share/secrets.go`
- Create: `internal/share/skill.go`
- Create: `internal/share/wire.go`

- [ ] **Step 1: 写失败的测试**

`internal/share/secrets_test.go`：

```go
package share

import (
	"reflect"
	"strings"
	"testing"
)

// fakeLooks 是测试用的密钥判定：fake_ 开头的值像密钥。
func fakeLooks(v string) bool { return strings.HasPrefix(v, "fake_") }

func TestSensitiveName(t *testing.T) {
	cases := []struct {
		name string
		want bool
	}{
		{"API_KEY", true}, {"GITHUB_TOKEN", true}, {"api-key", true}, {"X-Api-Key", true},
		{"Authorization", true}, {"Proxy-Authorization", true}, {"Cookie", true}, {"author", false},
		{"NODE_ENV", false}, {"DEBUG", false},
		{"CLIENTSECRET", true}, {"AUTHTOKEN", true}, {"auth", true}, {"OAUTH", true},
		{"PASSWORD", true}, {"CLIENT_CERT", true}, {"CERTIFICATE", false}, {"CREDENTIALS", true},
		{"aws_secret_access_key", true}, {"PRIVATE_KEY", true}, {"PWD", true}, {"", false},
	}
	for _, c := range cases {
		if got := SensitiveName(c.name); got != c.want {
			t.Errorf("SensitiveName(%q) = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestSlotName(t *testing.T) {
	cases := map[string]string{
		"token": "TOKEN", "api-key": "API_KEY", "X-Api.Key": "X_API_KEY",
		"  -- Authorization ": "AUTHORIZATION", "中文": "", "a__b": "A__B",
	}
	for in, want := range cases {
		if got := SlotName(in); got != want {
			t.Errorf("SlotName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSecretSlot(t *testing.T) {
	if slot, ok := SecretSlot(SecretRef("A_B")); !ok || slot != "A_B" {
		t.Errorf("SecretSlot(SecretRef) = %q, %v", slot, ok)
	}
	for _, v := range []string{"", "Bearer {{lumen-secret:A}}", "{{lumen-secret:a}}", "${A}"} {
		if _, ok := SecretSlot(v); ok {
			t.Errorf("SecretSlot(%q) 应当不匹配", v)
		}
	}
}

// TestExtractSecrets 覆盖设计文档 §7.3 的四类位置。leak 为 true 的用例额外断言
// 不变量：提取后的定义里不含任何原始密钥值。
func TestExtractSecrets(t *testing.T) {
	cases := []struct {
		name     string
		in       MCPSpec
		wantJSON string
		wantSlot []string
		wantLeft []string
		leak     bool
	}{
		{
			name:     "env 的名字命中敏感词",
			in:       MCPSpec{Name: "a", Transport: "stdio", Command: "npx", Env: map[string]string{"API_KEY": "fake_v1", "PATH": "/usr/bin"}},
			wantJSON: `{"name":"a","transport":"stdio","command":"npx","env":{"API_KEY":"{{lumen-secret:API_KEY}}","PATH":"/usr/bin"}}`,
			wantSlot: []string{"API_KEY"}, leak: true,
		},
		{
			name:     "env 的值像密钥而名字不敏感",
			in:       MCPSpec{Name: "a", Transport: "stdio", Command: "npx", Env: map[string]string{"NOTE": "fake_v1"}},
			wantJSON: `{"name":"a","transport":"stdio","command":"npx","env":{"NOTE":"{{lumen-secret:NOTE}}"}}`,
			wantSlot: []string{"NOTE"}, leak: true,
		},
		{
			name:     "整个值是环境变量引用时不动",
			in:       MCPSpec{Name: "a", Transport: "stdio", Command: "npx", Env: map[string]string{"API_KEY": "${MY_KEY}"}},
			wantJSON: `{"name":"a","transport":"stdio","command":"npx","env":{"API_KEY":"${MY_KEY}"}}`,
		},
		{
			name:     "header 的值成为槽，Bearer 只换掉令牌",
			in:       MCPSpec{Name: "a", Transport: "http", URL: "https://h/mcp", Headers: map[string]string{"X-Api-Key": "fake_v1", "Authorization": "Bearer fake_v2", "X-Trace": "on"}},
			wantJSON: `{"name":"a","transport":"http","url":"https://h/mcp","headers":{"Authorization":"Bearer {{lumen-secret:HEADER__AUTHORIZATION}}","X-Api-Key":"{{lumen-secret:HEADER__X_API_KEY}}","X-Trace":"on"}}`,
			wantSlot: []string{"HEADER__AUTHORIZATION", "HEADER__X_API_KEY"}, leak: true,
		},
		{
			name:     "授权头的值没有 scheme 时整个值成为槽",
			in:       MCPSpec{Name: "a", Transport: "http", URL: "https://h/mcp", Headers: map[string]string{"Authorization": "not-a-known-pattern"}},
			wantJSON: `{"name":"a","transport":"http","url":"https://h/mcp","headers":{"Authorization":"{{lumen-secret:HEADER__AUTHORIZATION}}"}}`,
			wantSlot: []string{"HEADER__AUTHORIZATION"},
		},
		{
			name:     "header 的名字不敏感，但 Bearer 后面的值像密钥",
			in:       MCPSpec{Name: "a", Transport: "http", URL: "https://h/mcp", Headers: map[string]string{"X-Custom": "Bearer fake_v1"}},
			wantJSON: `{"name":"a","transport":"http","url":"https://h/mcp","headers":{"X-Custom":"Bearer {{lumen-secret:HEADER__X_CUSTOM}}"}}`,
			wantSlot: []string{"HEADER__X_CUSTOM"}, leak: true,
		},
		{
			name:     "header 的值已经是一个槽：保留原槽名，并记进槽列表",
			in:       MCPSpec{Name: "a", Transport: "http", URL: "https://h/mcp", Headers: map[string]string{"Authorization": "Bearer " + SecretRef("GITHUB_TOKEN")}},
			wantJSON: `{"name":"a","transport":"http","url":"https://h/mcp","headers":{"Authorization":"Bearer {{lumen-secret:GITHUB_TOKEN}}"}}`,
			wantSlot: []string{"GITHUB_TOKEN"},
		},
		{
			name:     "env 的值已经是一个槽：同上",
			in:       MCPSpec{Name: "a", Transport: "stdio", Command: "node", Env: map[string]string{"HOME": SecretRef("HOME"), "REGION": SecretRef("REGION")}},
			wantJSON: `{"name":"a","transport":"stdio","command":"node","env":{"HOME":"{{lumen-secret:HOME}}","REGION":"{{lumen-secret:REGION}}"}}`,
			wantSlot: []string{"HOME", "REGION"},
		},
		{
			name:     "url 里参数名敏感的 query 参数",
			in:       MCPSpec{Name: "a", Transport: "http", URL: "https://h/mcp?token=fake_v1&x=1&flag"},
			wantJSON: `{"name":"a","transport":"http","url":"https://h/mcp?token={{lumen-secret:URL__TOKEN}}&x=1&flag"}`,
			wantSlot: []string{"URL__TOKEN"}, leak: true,
		},
		{
			name: "args 的两种写法",
			in: MCPSpec{Name: "a", Transport: "stdio", Command: "npx",
				Args: []string{"serve", "--token=fake_v1", "--api-key", "fake_v2", "--port", "8080", "-t", "short-ok"}},
			wantJSON: `{"name":"a","transport":"stdio","command":"npx","args":["serve","--token={{lumen-secret:ARG__TOKEN}}","--api-key","{{lumen-secret:ARG__API_KEY}}","--port","8080","-t","short-ok"]}`,
			wantSlot: []string{"ARG__TOKEN", "ARG__API_KEY"}, leak: true,
		},
		{
			name:     "同值不同名各成各的槽",
			in:       MCPSpec{Name: "a", Transport: "stdio", Command: "npx", Env: map[string]string{"TOKEN": "fake_v1", "B": "fake_v1"}},
			wantJSON: `{"name":"a","transport":"stdio","command":"npx","env":{"B":"{{lumen-secret:B}}","TOKEN":"{{lumen-secret:TOKEN}}"}}`,
			wantSlot: []string{"B", "TOKEN"}, leak: true,
		},
		{
			name:     "command 像密钥却无法成为槽",
			in:       MCPSpec{Name: "a", Transport: "stdio", Command: "fake_v1"},
			wantJSON: `{"name":"a","transport":"stdio","command":"fake_v1"}`,
			wantLeft: []string{"command"},
		},
		{
			name:     "args 里非参数位置的值像密钥",
			in:       MCPSpec{Name: "a", Transport: "stdio", Command: "npx", Args: []string{"run", "--note", "fake_v1"}},
			wantJSON: `{"name":"a","transport":"stdio","command":"npx","args":["run","--note","fake_v1"]}`,
			wantLeft: []string{"args[2]"},
		},
		{
			name:     "没有可选字段",
			in:       MCPSpec{Name: "a", Transport: "stdio", Command: "npx"},
			wantJSON: `{"name":"a","transport":"stdio","command":"npx"}`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			before := c.in.ContentSHA()
			got, slots, leftover := ExtractSecrets(c.in, fakeLooks)
			b, err := got.Canonical()
			if err != nil {
				t.Fatal(err)
			}
			if string(b) != c.wantJSON {
				t.Errorf("定义 = %s\nwant  %s", b, c.wantJSON)
			}
			if !reflect.DeepEqual(slots, c.wantSlot) {
				t.Errorf("slots = %v, want %v", slots, c.wantSlot)
			}
			if !reflect.DeepEqual(leftover, c.wantLeft) {
				t.Errorf("leftover = %v, want %v", leftover, c.wantLeft)
			}
			if c.leak && strings.Contains(string(b), "fake_") {
				t.Errorf("提取后的定义里仍有原始密钥值：%s", b)
			}
			if c.in.ContentSHA() != before {
				t.Errorf("ExtractSecrets 改动了入参")
			}
		})
	}
}

func TestExtractSecretsDeterministic(t *testing.T) {
	in := MCPSpec{Name: "a", Transport: "http", URL: "https://h/mcp?token=fake_v1",
		Headers: map[string]string{"X-Custom": "Bearer fake_v2", "X-Api-Key": "fake_v3"}}
	var first string
	var firstSlots []string
	for i := 0; i < 20; i++ {
		got, slots, _ := ExtractSecrets(in, fakeLooks)
		sha := got.ContentSHA()
		if i == 0 {
			first, firstSlots = sha, slots
			continue
		}
		if sha != first || !reflect.DeepEqual(slots, firstSlots) {
			t.Fatalf("第 %d 次结果不同：%s %v vs %s %v", i, sha, slots, first, firstSlots)
		}
	}
	if first == "" || len(firstSlots) != 3 {
		t.Errorf("content_sha = %q, slots = %v", first, firstSlots)
	}
}

func TestExtractSecretsNilLooks(t *testing.T) {
	got, slots, leftover := ExtractSecrets(MCPSpec{Name: "a", Transport: "stdio", Command: "fake_v1", Env: map[string]string{"API_KEY": "fake_v1"}}, nil)
	if len(slots) != 1 || len(leftover) != 0 || got.Env["API_KEY"] != SecretRef("API_KEY") {
		t.Errorf("nil looks 时只按名字判定：%v %v %v", got, slots, leftover)
	}
}

// 槽的写法本身可能像密钥：真实环境里 redact 的长尾正则会命中 token= 后面的一长串。
// 换成槽之后，不能再把它当成残留的密钥。
func TestExtractSecretsSlotIsNotLeftover(t *testing.T) {
	looks := func(v string) bool { return strings.Contains(v, "lumen-secret") }

	got, slots, leftover := ExtractSecrets(MCPSpec{Name: "a", Transport: "http", URL: "https://h/mcp?token=x"}, looks)
	if got.URL != "https://h/mcp?token={{lumen-secret:URL__TOKEN}}" || len(slots) != 1 || len(leftover) != 0 {
		t.Errorf("got %q, slots %v, leftover %v", got.URL, slots, leftover)
	}
	// 不在参数位置的同样文字仍然算残留。
	_, _, leftover = ExtractSecrets(MCPSpec{Name: "a", Transport: "http", URL: "https://h/lumen-secret-x/mcp"}, looks)
	if len(leftover) != 1 || leftover[0] != "url" {
		t.Errorf("leftover = %v, want [url]", leftover)
	}
}
```

`internal/share/skill_test.go`：

```go
package share

import (
	"reflect"
	"testing"
)

func TestManifestContentSHA(t *testing.T) {
	files := []SkillFile{
		{Path: "SKILL.md", SHA256: "a1", Size: 10, Executable: false},
		{Path: "scripts/run.sh", SHA256: "b2", Size: 20, Executable: true},
		{Path: "refs/x.md", SHA256: "c3", Size: 30},
	}
	m := SkillManifest{Name: "demo", Description: "d", Files: files}

	if m.ContentSHA() == "" {
		t.Fatal("ContentSHA 为空")
	}
	// 文件顺序与 description 都不影响指纹。
	shuffled := SkillManifest{Name: "demo", Description: "别的描述", Files: []SkillFile{files[2], files[0], files[1]}}
	if shuffled.ContentSHA() != m.ContentSHA() {
		t.Errorf("打乱顺序后指纹变了：%s vs %s", shuffled.ContentSHA(), m.ContentSHA())
	}
	// 任一字段变化都改变指纹。
	for i := range files {
		altered := SkillManifest{Files: append([]SkillFile(nil), files...)}
		switch i {
		case 0:
			altered.Files[0].SHA256 = "zz"
		case 1:
			altered.Files[1].Executable = false
		case 2:
			altered.Files[2].Size++
		}
		if altered.ContentSHA() == m.ContentSHA() {
			t.Errorf("第 %d 个文件变了，指纹没变", i)
		}
	}
	if m.TotalSize() != 60 {
		t.Errorf("TotalSize = %d, want 60", m.TotalSize())
	}
}

func TestSkillExcluded(t *testing.T) {
	cases := map[string]bool{
		".git/HEAD": true, "node_modules/x/index.js": true, "__pycache__/a.pyc": true,
		".venv/bin/python": true, "scripts/.DS_Store": true, "scripts/a.pyc": true,
		"SKILL.md": false, "scripts/run.sh": false, ".gitignore": false, "node_modules.json": false,
	}
	for in, want := range cases {
		if got := SkillExcluded(in); got != want {
			t.Errorf("SkillExcluded(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestExecutableByExt(t *testing.T) {
	for _, n := range []string{"run.sh", "a.EXE", "x.bat"} {
		if !ExecutableByExt(n) {
			t.Errorf("%s 应当可执行", n)
		}
	}
	for _, n := range []string{"SKILL.md", "a.py", "run"} {
		if ExecutableByExt(n) {
			t.Errorf("%s 不应当可执行", n)
		}
	}
}

func TestParseFrontmatter(t *testing.T) {
	cases := []struct {
		name               string
		in                 string
		wantName, wantDesc string
	}{
		{"单行", "---\nname: codebase-visualizer\ndescription: Generate an interactive tree view.\n---\n\n# Body\n", "codebase-visualizer", "Generate an interactive tree view."},
		{"引号与冒号", "---\nname: \"x\"\ndescription: 'Use when: the repo is new'\n---\n", "x", "Use when: the repo is new"},
		{"折叠块标量", "---\ndescription: >\n  First line\n  second line\nname: y\n---\n", "y", "First line second line"},
		{"CRLF 与 BOM", "\xef\xbb\xbf---\r\nname: z\r\ndescription: d\r\n---\r\n", "z", "d"},
		{"没有 front matter", "# Title\n", "", ""},
		{"嵌套键不算顶层", "---\nmetadata:\n  name: nested\ndescription: top\n---\n", "", "top"},
		{"先出现的值优先", "---\nname: a\nname: b\n---\n", "a", ""},
		{"空值不吞下一个键", "---\nname:\ndescription: d\n---\n", "", "d"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			name, desc := ParseFrontmatter([]byte(c.in))
			if name != c.wantName || desc != c.wantDesc {
				t.Errorf("got (%q, %q), want (%q, %q)", name, desc, c.wantName, c.wantDesc)
			}
		})
	}
}

func TestClipDescription(t *testing.T) {
	if got := ClipDescription("短"); got != "短" {
		t.Errorf("短描述不该变：%q", got)
	}
	got := ClipDescription(string(make([]byte, maxDescription+10)))
	if len(got) != len("…")+maxDescription {
		t.Errorf("长度 = %d, want %d", len(got), len("…")+maxDescription)
	}
}

func TestMCPSpecCanonicalAndClone(t *testing.T) {
	// nil 与空的 map、slice 得到相同的字节。
	withNil := MCPSpec{Name: "a", Transport: "stdio"}
	withEmpty := MCPSpec{Name: "a", Transport: "stdio", Args: []string{}, Env: map[string]string{}}
	if string(mustCanonical(t, withNil)) != `{"name":"a","transport":"stdio"}` {
		t.Errorf("意外的规范化结果：%s", mustCanonical(t, withNil))
	}
	if withNil.ContentSHA() != withEmpty.ContentSHA() {
		t.Errorf("nil 与空值的指纹不同")
	}
	// map 的键排序。
	m := MCPSpec{Name: "a", Transport: "stdio", Env: map[string]string{"B": "2", "A": "1"}}
	if want := `{"name":"a","transport":"stdio","env":{"A":"1","B":"2"}}`; string(mustCanonical(t, m)) != want {
		t.Errorf("Canonical = %s, want %s", mustCanonical(t, m), want)
	}
	// Clone 是深拷贝。
	c := m.Clone()
	c.Env["A"] = "改了"
	c.Args = append(c.Args, "x")
	if m.Env["A"] != "1" || len(m.Args) != 0 {
		t.Errorf("Clone 没有深拷贝：%v %v", m.Env, m.Args)
	}
}

func TestValidName(t *testing.T) {
	for _, n := range []string{"..", ".", ".hidden", "a..b", "a/b", "a\\b", "a b", "上下文", "", "a:b", "-x", string(make([]byte, maxNameLen+1))} {
		if ValidName(n) {
			t.Errorf("%q 不该是合法名字", n)
		}
	}
	for _, n := range []string{"codebase-visualizer", "a.b_c-1", "x", "_x", "a.b.c"} {
		if !ValidName(n) {
			t.Errorf("%q 该是合法名字", n)
		}
	}
	if !reflect.DeepEqual([]string{KindSkill, KindMCP}, []string{"skill", "mcp"}) {
		t.Error("Kind 常量被改了")
	}
}

func mustCanonical(t *testing.T, s MCPSpec) []byte {
	t.Helper()
	b, err := s.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	return b
}
```

- [ ] **Step 2: 跑测试，确认它失败**

Run: `go test ./internal/share -count=1`
Expected: FAIL，编译错误，输出里有 `undefined: MCPSpec` 与 `undefined: SensitiveName`。

- [ ] **Step 3: 写实现**

`internal/share/share.go`：

```go
package share

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strings"
)

// Package share 是 skill / MCP 分享功能两端共享的 wire 类型与纯函数
// （设计文档 docs/superpowers/specs/2026-11-27-lumen-share-design.md §4）。
// 这里不碰文件系统、网络和数据库：目录扫描在 internal/library，agent 配置的
// 读写与密钥正则在各自的包里，通过参数注入进来。客户端与服务端只通过这里的
// 类型交换数据。

// Kind 是分享内容的两种类型。
const (
	KindSkill = "skill"
	KindMCP   = "mcp"
)

// Agent 是受支持的 agent。
const (
	AgentClaude = "claude"
	AgentCodex  = "codex"
)

// SupportedAgents 是受支持的 agent，顺序固定。服务端校验登记信息、客户端探测
// 都以它为准。
var SupportedAgents = []string{AgentClaude, AgentCodex}

// Transport 是 MCP 的传输方式。Codex 不支持 sse（设计文档 §3.2）。
const (
	TransportStdio = "stdio"
	TransportHTTP  = "http"
	TransportSSE   = "sse"
)

// nameRe 是 skill 名与 MCP 名的合法形式。名字会成为 agent 目录里的目录名和配置
// 里的键名，所以只收两个 agent 都安全的字符；首字符不能是点，也不允许连续的点，
// 否则 ".." 就是一个路径。
var nameRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*$`)

// maxNameLen 是名字的长度上限。
const maxNameLen = 100

// ValidName 判断名字能否用于分享。
func ValidName(name string) bool {
	return len(name) <= maxNameLen && nameRe.MatchString(name) && !strings.Contains(name, "..")
}

// MCPSpec 是与 agent 无关的 MCP 定义，也是 wire 上 MCP 的唯一形态。
// 密钥槽以 SecretRef 的写法出现在各个字符串值里；用户定义里原有的 ${NAME}
// 环境变量引用原样保留（设计文档 §7.3）。
type MCPSpec struct {
	Name      string            `json:"name"`
	Transport string            `json:"transport"`
	Command   string            `json:"command,omitempty"`
	Args      []string          `json:"args,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	URL       string            `json:"url,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
}

// Canonical 返回定义的规范化 JSON：map 的键排序，空字段省略，不转义 HTML 字符。
// content_sha 以它为准。
func (s MCPSpec) Canonical() ([]byte, error) { return canonicalJSON(s) }

// ContentSHA 是定义的内容指纹：规范化 JSON 的 sha256。
func (s MCPSpec) ContentSHA() string {
	b, err := s.Canonical()
	if err != nil {
		return ""
	}
	return sha256Hex(b)
}

// Clone 返回深拷贝，调用方改动 Args、Env、Headers 不会影响原值。
func (s MCPSpec) Clone() MCPSpec {
	out := s
	out.Args = append([]string(nil), s.Args...)
	out.Env = cloneMap(s.Env)
	out.Headers = cloneMap(s.Headers)
	return out
}

func cloneMap(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// canonicalJSON 是内容指纹的落地形式：json.Marshal 的默认行为（map 的键排序、
// omitempty），但不转义 & < >，人读得到原样。Encoder 会在结尾加一个换行，去掉。
func canonicalJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
```

`internal/share/secrets.go`：

```go
package share

import (
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// 密钥槽（设计文档 §7.3）：MCP 定义里该保护的值换成 {{lumen-secret:<槽名>}}。
// 槽名确定性地生成，同一份配置在任何设备上、任何版本里得到相同的槽名，接收者
// 录入一次之后更新不必重录。

const (
	secretPrefix = "{{lumen-secret:"
	secretSuffix = "}}"
	argPrefix    = "ARG__"
	headerPrefix = "HEADER__"
	urlPrefix    = "URL__"
)

var (
	secretRefRe = regexp.MustCompile(`^\{\{lumen-secret:([A-Z0-9_]+)\}\}$`)
	anySlotRe   = regexp.MustCompile(`\{\{lumen-secret:[A-Z0-9_]+\}\}`)
	envRefRe    = regexp.MustCompile(`^\$\{[A-Za-z_][A-Za-z0-9_]*\}$`)
	nonSlotChar = regexp.MustCompile(`[^A-Z0-9_]+`)
	nonWord     = regexp.MustCompile(`[^A-Z0-9]+`)
	// longArgRe 匹配 --name 与 --name=value。短选项（-t value）不处理：单字母的
	// 参数名不会命中敏感词。
	longArgRe = regexp.MustCompile(`^--([A-Za-z0-9][A-Za-z0-9_.-]*?)(=.*)?$`)
)

// sensitiveWords 是敏感词表。SensitiveName 按词匹配，不是子串。AUTHORIZATION 与
// COOKIE 是标准的头名，单独列出：按词它们不以 AUTH 结尾。
var sensitiveWords = []string{
	"KEY", "TOKEN", "SECRET", "PASSWORD", "PASSWD", "PWD", "AUTH", "AUTHORIZATION",
	"COOKIE", "CREDENTIAL", "CREDENTIALS", "CERT", "PRIVATE",
}

// SecretRef 返回槽 slot 在定义里的写法。
func SecretRef(slot string) string { return secretPrefix + slot + secretSuffix }

// SecretSlot 判断 value 是否恰好是一个槽，是则返回槽名。
func SecretSlot(value string) (string, bool) {
	m := secretRefRe.FindStringSubmatch(value)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// IsEnvRef 判断 value 是否恰好是一个 ${NAME} 环境变量引用。这样的值不是密钥。
func IsEnvRef(value string) bool { return envRefRe.MatchString(value) }

// stripSlots 去掉 value 里的全部槽，剩下的才是要检查的部分。
func stripSlots(value string) string { return anySlotRe.ReplaceAllString(value, "") }

// LooksSecret 判断一个字符串值像不像密钥。实现由调用方注入（internal/redact），
// 这个包不依赖它。
type LooksSecret func(value string) bool

// SensitiveName 判断变量名、头名、参数名是否命中敏感词：按非字母数字切成词之后，
// 有一个词等于敏感词，或以敏感词结尾。按词而不是按子串，是为了不把 --author
// 当成 --auth。
func SensitiveName(name string) bool {
	for _, w := range nonWord.Split(strings.ToUpper(name), -1) {
		if slices.ContainsFunc(sensitiveWords, func(sw string) bool {
			return w == sw || strings.HasSuffix(w, sw)
		}) {
			return true
		}
	}
	return false
}

// SlotName 把任意名字变成合法槽名：大写，非 [A-Z0-9_] 换成 _，去掉首尾的 _。
func SlotName(name string) string {
	s := nonSlotChar.ReplaceAllString(strings.ToUpper(name), "_")
	return strings.Trim(s, "_")
}

// ExtractSecrets 把定义里该保护的值换成密钥槽，原值不出现在返回的定义里。
//
//   - env 与 header 的值：名字命中敏感词，或值像密钥，值成为槽。header 的值形如
//     "Bearer xxx" 时保留 scheme，只把 xxx 换成槽。
//   - url 的 query 参数、args 的 --name value 与 --name=value：参数名命中敏感词，
//     参数值成为槽。
//   - 整个值是一个 ${NAME} 引用时不动：它本来就没有真实值可泄露。
//
// slots 是槽名，按首次出现的顺序，已去重。leftover 是仍然像密钥、却没有任何规则
// 能把它变成槽的位置（command、args 的非参数位置、url 的参数以外的部分）；
// 调用方据此阻止发布（设计文档 §7.3）。
func ExtractSecrets(s MCPSpec, looks LooksSecret) (out MCPSpec, slots, leftover []string) {
	if looks == nil {
		looks = func(string) bool { return false }
	}
	out = s.Clone()

	for _, k := range slices.Sorted(maps.Keys(out.Env)) {
		v := out.Env[k]
		if v == "" {
			continue
		}
		// 值已经是一个槽（Codex 的 env_vars 读出来就是这样）：记下槽名，值不动。
		if slot, ok := SecretSlot(v); ok {
			out.Env[k] = addSlot(&slots, slot)
			continue
		}
		if IsEnvRef(v) {
			continue
		}
		if SensitiveName(k) || looks(stripSlots(v)) {
			out.Env[k] = addSlot(&slots, SlotName(k))
		}
	}
	for _, k := range slices.Sorted(maps.Keys(out.Headers)) {
		v := out.Headers[k]
		scheme, rest, hasScheme := strings.Cut(v, " ")
		if v == "" || IsEnvRef(v) {
			continue
		}
		// 值已经是一个槽（Codex 的 bearer_token_env_var 读出来是 "Bearer <槽>"）：
		// 保留它本来的槽名，不再包一层。
		if slot, ok := SecretSlot(v); ok {
			out.Headers[k] = addSlot(&slots, slot)
			continue
		}
		if slot, ok := SecretSlot(rest); hasScheme && ok {
			out.Headers[k] = scheme + " " + addSlot(&slots, slot)
			continue
		}
		// "Bearer xxx"：名字不敏感时，xxx 像密钥也算。
		if !SensitiveName(k) && !looks(stripSlots(v)) && !(hasScheme && looks(stripSlots(rest))) {
			continue
		}
		slot := addSlot(&slots, headerPrefix+SlotName(k))
		if hasScheme {
			out.Headers[k] = scheme + " " + slot
			continue
		}
		out.Headers[k] = slot
	}
	if out.URL != "" {
		out.URL = maskURLQuery(out.URL, &slots)
	}
	maskArgs(out.Args, &slots)

	// 槽的写法本身可能像密钥（长尾正则会命中 token= 后面的一长串），
	// 检查残留之前先把槽去掉。
	if looks(stripSlots(out.Command)) {
		leftover = append(leftover, "command")
	}
	for i, a := range out.Args {
		if looks(stripSlots(a)) {
			leftover = append(leftover, "args["+strconv.Itoa(i)+"]")
		}
	}
	if looks(stripSlots(out.URL)) {
		leftover = append(leftover, "url")
	}
	return out, slots, leftover
}

// maskArgs 就地把 args 里敏感参数的值换成槽。
func maskArgs(args []string, slots *[]string) {
	for i := 0; i < len(args); i++ {
		m := longArgRe.FindStringSubmatch(args[i])
		if m == nil || !SensitiveName(m[1]) {
			continue
		}
		slot := addSlot(slots, argPrefix+SlotName(m[1]))
		if m[2] != "" { // --name=value
			args[i] = "--" + m[1] + "=" + slot
			continue
		}
		// --name value：下一个元素不是别的选项时才是它的值。
		if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
			args[i+1] = slot
			i++
		}
	}
}

// maskURLQuery 把 url 里参数名命中敏感词的 query 参数值换成槽，其余部分原样保留。
func maskURLQuery(rawURL string, slots *[]string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.RawQuery == "" {
		return rawURL
	}
	parts := strings.Split(u.RawQuery, "&")
	for i, part := range parts {
		k, _, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		name, err := url.QueryUnescape(k)
		if err != nil || !SensitiveName(name) {
			continue
		}
		parts[i] = k + "=" + addSlot(slots, urlPrefix+SlotName(name))
	}
	u.RawQuery = strings.Join(parts, "&")
	return u.String()
}

// addSlot 记下槽并返回它在定义里的写法。
func addSlot(slots *[]string, slot string) string {
	if !slices.Contains(*slots, slot) {
		*slots = append(*slots, slot)
	}
	return SecretRef(slot)
}
```

`internal/share/skill.go`：

```go
package share

import (
	"bytes"
	"path"
	"slices"
	"strings"
)

// skill 目录的内容清单（设计文档 §7.2、§7.3）。content_sha 是清单的指纹：按路径
// 排序后的文件列表的 sha256，相同内容必得相同的值。排除项不进清单，所以它们
// 的变化不算内容变化。

// SkillFile 是 skill 目录里的一个文件。
type SkillFile struct {
	Path       string `json:"path"` // 相对 skill 目录，斜杠分隔
	SHA256     string `json:"sha256"`
	Size       int64  `json:"size"`
	Executable bool   `json:"executable"`
}

// SkillManifest 是 skill 目录的内容清单，也是 wire 上 skill 版本定义的形态。
type SkillManifest struct {
	Name        string      `json:"name"`
	Description string      `json:"description,omitempty"`
	Files       []SkillFile `json:"files"`
}

// ContentSHA 是清单的指纹。
func (m SkillManifest) ContentSHA() string {
	files := slices.Clone(m.Files)
	slices.SortFunc(files, func(a, b SkillFile) int { return strings.Compare(a.Path, b.Path) })
	b, err := canonicalJSON(files)
	if err != nil {
		return ""
	}
	return sha256Hex(b)
}

// TotalSize 是清单里文件的总字节数。
func (m SkillManifest) TotalSize() int64 {
	var n int64
	for _, f := range m.Files {
		n += f.Size
	}
	return n
}

// excludedDirs 是不进清单的目录：版本控制的内部目录与可重建的依赖产物。
var excludedDirs = map[string]bool{
	".git": true, "node_modules": true, "__pycache__": true, ".venv": true,
}

// SkillExcluded 判断相对路径（斜杠分隔）是否不进清单：路径里任何一段命中排除
// 目录，或最后一段命中排除文件。
func SkillExcluded(relPath string) bool {
	for _, seg := range strings.Split(relPath, "/") {
		if excludedDirs[seg] {
			return true
		}
	}
	base := path.Base(relPath)
	return base == ".DS_Store" || strings.HasSuffix(base, ".pyc")
}

// execExts 是 Windows 上推断可执行位用的扩展名。
var execExts = map[string]bool{
	".exe": true, ".bat": true, ".cmd": true, ".com": true, ".sh": true,
}

// ExecutableByExt 是 Windows 上的可执行位：没有 mode，按扩展名推断。
func ExecutableByExt(name string) bool { return execExts[strings.ToLower(path.Ext(name))] }

// maxDescription 是 description 的上限，清单与预览里只需要开头一段。
const maxDescription = 1024

// ParseFrontmatter 读 SKILL.md 的 YAML front matter，取顶层的 name 与 description。
// 只认这两个键；单行值与 >、| 块标量都支持，引号去掉。读不到返回空串。
func ParseFrontmatter(markdown []byte) (name, description string) {
	text := strings.ReplaceAll(string(bytes.TrimPrefix(markdown, []byte("\xef\xbb\xbf"))), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	if len(lines) == 0 || strings.TrimRight(lines[0], " \t") != "---" {
		return "", ""
	}
	for i := 1; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimRight(line, " \t")
		if trimmed == "---" || trimmed == "..." {
			break
		}
		// 顶层键顶格写；缩进的行属于上一个键的块或嵌套表。
		if line == "" || line[0] == ' ' || line[0] == '\t' {
			continue
		}
		key, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		var val string
		if rest = strings.TrimSpace(rest); rest == "" || rest[0] == '>' || rest[0] == '|' {
			var parts []string
			for i+1 < len(lines) && (lines[i+1] != "" && (lines[i+1][0] == ' ' || lines[i+1][0] == '\t')) {
				i++
				parts = append(parts, strings.TrimSpace(lines[i]))
			}
			val = strings.Join(parts, " ")
		} else {
			val = unquote(rest)
		}
		switch strings.TrimSpace(key) {
		case "name":
			if name == "" {
				name = val
			}
		case "description":
			if description == "" {
				description = val
			}
		}
	}
	return name, description
}

// unquote 去掉 YAML 单行值首尾成对的引号。
func unquote(s string) string {
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			return s[1 : len(s)-1]
		}
	}
	return s
}

// ClipDescription 把 description 截到 maxDescription 个字节，截断处补省略号。
func ClipDescription(d string) string {
	if len(d) <= maxDescription {
		return d
	}
	return d[:maxDescription] + "…"
}
```

`internal/share/wire.go`：

```go
package share

// 设备与清单的 wire 类型（设计文档 §5、§7.2、§7.5、§8）。

// DeviceInfo 是登记设备时报上来的信息（POST /api/device/register）。
type DeviceInfo struct {
	Name           string   `json:"name"`
	Platform       string   `json:"platform"`
	Version        string   `json:"version"`
	Agents         []string `json:"agents"`
	CatalogEnabled bool     `json:"catalogEnabled"`
}

// Device 是服务端返回的设备记录。
type Device struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Platform       string   `json:"platform"`
	Version        string   `json:"version"`
	Agents         []string `json:"agents"`
	CatalogEnabled bool     `json:"catalogEnabled"`
	AutoSyncOwn    bool     `json:"autoSyncOwn"`
	LastSeenAt     int64    `json:"lastSeenAt"`
	CreatedAt      int64    `json:"createdAt"`
}

// CatalogItem 是设备清单里的一条。只有元数据（设计文档 §7.2）：args、url、
// env 与 header 的值不上报，它们只在用户开启分享之后的草稿里上传。
type CatalogItem struct {
	Key        string   `json:"key"`                 // 设备内唯一：skill 是真实路径，mcp 是 <agent>/<name>
	Name       string   `json:"name"`                // 目录名或 server 名
	ContentSHA string   `json:"contentSha"`          // skill：文件清单的指纹；mcp：换成密钥槽之后的定义的指纹
	Agents     []string `json:"agents"`              // 哪些 agent 能看到它
	NameClash  bool     `json:"nameClash,omitempty"` // 另有一份不同内容的同名条目

	// skill
	Description string `json:"description,omitempty"`
	Size        int64  `json:"size,omitempty"`
	FileCount   int    `json:"fileCount,omitempty"`

	// mcp
	Transport   string   `json:"transport,omitempty"`
	Command     string   `json:"command,omitempty"`     // 只报可执行文件名
	Secrets     []string `json:"secrets,omitempty"`     // 密钥槽名
	HasLeftover bool     `json:"hasLeftover,omitempty"` // 有像密钥、却没有任何规则能把它变成槽的值
}

// CatalogReport 是设备整体上报的清单（PUT /api/device/catalog）。两个切片由
// library.Scan 保证非 nil 且有序，所以指纹是确定的。
type CatalogReport struct {
	Skills []CatalogItem `json:"skills"`
	MCPs   []CatalogItem `json:"mcps"`
}

// SHA 是清单的指纹：规范化的内容。清单没变就不必再上报。
func (r CatalogReport) SHA() string {
	b, err := canonicalJSON(r)
	if err != nil {
		return ""
	}
	return sha256Hex(b)
}

// 指令（GET /api/device/jobs 的响应）。设备与清单这个里程碑里服务端只返回
// 空列表，类型一次定义好，后面的里程碑不再改。

// Job 是服务端下发给设备的一条指令。只带分享的 ID 与版本号，不带内容。
type Job struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"` // prepare | install | uninstall
	ShareID string `json:"shareId"`
	Version int    `json:"version,omitempty"`
	DraftID string `json:"draftId,omitempty"`
	Reason  string `json:"reason,omitempty"` // uninstall：user 或 revoked
}

// ShareRef 指向一个分享。
type ShareRef struct {
	Kind    string `json:"kind"`
	ShareID string `json:"shareId"`
}

// UpdateRef 是有更新版本的分享。
type UpdateRef struct {
	ShareRef
	Version int `json:"version"`
}

// JobsResponse 是 GET /api/device/jobs 的响应：待执行的指令、本机已装但已经
// 不可见的分享、有更新版本的分享。
type JobsResponse struct {
	Jobs    []Job       `json:"jobs"`
	Revoked []ShareRef  `json:"revoked"`
	Updates []UpdateRef `json:"updates"`
}
```

`wire.go` 是纯类型加一个 `CatalogReport.SHA`，而 `SHA` 用的只是上面已经测过的 `canonicalJSON` 与 `sha256Hex`，所以这里不单独给它写测试；它第一个被断言的地方是 Task 5 的 `TestScanNoAgents`。

**干跑时修掉的真问题，都在这个包里：**

1. **授权头漏了掩码。** 敏感词最初按子串匹配，`Authorization` 按词不以 `AUTH` 结尾，而值 `Bearer xxx` 也不像密钥，整个授权头就原样留在了定义里。改成按词匹配，把 `AUTHORIZATION` 与 `COOKIE` 加进词表，并且 `Bearer` 后面的值像密钥也算。按词而不是按子串，是为了不把 `--author` 当成 `--auth`。
2. **`..` 是一个合法的名字。** 名字会成为 agent 目录里的目录名。现在首字符不能是点，不允许连续的点，长度不超过 100。
3. **已有的槽被又包了一层。** Codex 的引用式密钥读出来已经是 `Bearer {{lumen-secret:GITHUB_TOKEN}}`，提取时却生成了 `HEADER__AUTHORIZATION` 槽，丢了原本更准的槽名。现在遇到已有的槽，只记槽名，值不动。
4. **占位符自己被当成了残留的密钥。** `?token=` 后面换成槽之后，redact 的长尾正则又命中了那一长串。检查残留之前先把槽去掉。

- [ ] **Step 4: 跑测试，确认它通过**

Run: `go test ./internal/share -count=1 -v`
Expected: 14 个测试全部 PASS（`TestSensitiveName`、`TestSlotName`、`TestSecretSlot`、`TestExtractSecrets`、`TestExtractSecretsDeterministic`、`TestExtractSecretsNilLooks`、`TestExtractSecretsSlotIsNotLeftover`、`TestManifestContentSHA`、`TestSkillExcluded`、`TestExecutableByExt`、`TestParseFrontmatter`、`TestClipDescription`、`TestMCPSpecCanonicalAndClone`、`TestValidName`）。

- [ ] **Step 5: 门禁与提交**

Run: `gofmt -w internal/share && go vet ./... && test -z "$(gofmt -l .)" && go test ./... -count=1`
Expected: 所有包 `ok`。

```bash
git add internal/share
git commit -m "feat(share): wire types, secret slots and skill manifest fingerprints" -m "skill / MCP 分享两端共享的类型与纯函数（S1 设备与清单）。干跑时修掉两个真问题：Authorization 头按词匹配不算敏感词而漏掩码；名字 \"..\" 能通过校验，是个路径。"
```

---

### Task 2: 迁移与 db 层

迁移 `0002` 一次把七张表建好，后面三份计划不再改结构。db 层只放设备与清单的读写；分享、版本、草稿、指令的查询等用到时再加。

**Files:**
- Create: `internal/db/migrations/0002_shares.sql`
- Create: `internal/db/shares.go`
- Create: `internal/db/shares_test.go`

- [ ] **Step 1: 写失败的测试**

`internal/db/shares_test.go`：

```go
package db

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func openShareTestDB(t *testing.T) *DB {
	t.Helper()
	d, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func createShareUser(t *testing.T, d *DB, username string) *User {
	t.Helper()
	u, err := d.CreateUser(CreateUserParams{Username: username, DisplayName: username})
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// createSession 插一行 sessions 并返回它的 token_hash。设备必须绑在真实的
// session 上（外键），所以测试不能编造哈希。
func createSession(t *testing.T, d *DB, userID string) string {
	t.Helper()
	sum := sha256.Sum256([]byte(NewID()))
	hash := hex.EncodeToString(sum[:])
	now := time.Now().UnixMilli()
	if _, err := d.Exec(`INSERT INTO sessions (token_hash, user_id, expires_at, created_at)
		VALUES (?,?,?,?)`, hash, userID, now+3_600_000, now); err != nil {
		t.Fatal(err)
	}
	return hash
}

func ptrBool(b bool) *bool { return &b }

func ptrString(s string) *string { return &s }

// 迁移 0002 建了七张表，schema 版本是 2。
func TestShareMigrationCreatesTables(t *testing.T) {
	d := openShareTestDB(t)
	for _, table := range []string{"devices", "device_catalog", "shares", "share_versions", "drafts", "jobs", "device_installs"} {
		var n int
		if err := d.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&n); err != nil || n != 1 {
			t.Errorf("表 %s 不存在：%d, %v", table, n, err)
		}
	}
	var version int
	if err := d.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&version); err != nil || version != 2 {
		t.Errorf("schema 版本 = %d, %v；want 2", version, err)
	}
}

func TestUpsertDeviceIsIdempotentPerToken(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")
	hashA := createSession(t, d, alice.ID)

	first, err := d.UpsertDevice(alice.ID, hashA, DeviceUpsert{
		Name: "pc-1", Platform: "windows", Version: "1.2.0", Agents: []string{"claude", "codex"}, CatalogEnabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if first.UserID != alice.ID || !first.CatalogEnabled || first.AutoSyncOwn || first.ID == "" {
		t.Errorf("首次登记 = %+v", first)
	}

	// 同一个 token 再来：还是那一行，字段刷新，自动同步开关不被重置。
	if _, err := d.UpdateDevice(first.ID, nil, ptrBool(true)); err != nil {
		t.Fatal(err)
	}
	again, err := d.UpsertDevice(alice.ID, hashA, DeviceUpsert{
		Name: "pc-renamed", Platform: "windows", Version: "1.3.0", Agents: []string{"claude"}, CatalogEnabled: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != first.ID {
		t.Errorf("再次登记生成了新设备：%s vs %s", again.ID, first.ID)
	}
	if again.Name != "pc-renamed" || again.Version != "1.3.0" || again.CatalogEnabled || !again.AutoSyncOwn {
		t.Errorf("再次登记 = %+v", again)
	}
	if !reflect.DeepEqual(again.Agents, []string{"claude"}) {
		t.Errorf("agents = %v", again.Agents)
	}

	// 另一个 token 是另一台设备；nil agents 存成 []。
	second, err := d.UpsertDevice(alice.ID, createSession(t, d, alice.ID), DeviceUpsert{Name: "pc-2", Platform: "darwin"})
	if err != nil {
		t.Fatal(err)
	}
	if second.ID == first.ID || !reflect.DeepEqual(second.Agents, []string{}) {
		t.Errorf("第二台设备 = %+v", second)
	}

	got, err := d.DeviceBySession(hashA)
	if err != nil || got.ID != first.ID {
		t.Errorf("DeviceBySession = %+v, %v", got, err)
	}
	if _, err := d.DeviceBySession("never-registered"); err != ErrNotFound {
		t.Errorf("未登记的 token 应当 ErrNotFound，得到 %v", err)
	}

	// session 没了，绑在它上面的设备也没了。
	if _, err := d.Exec(`DELETE FROM sessions WHERE token_hash=?`, hashA); err != nil {
		t.Fatal(err)
	}
	if _, err := d.GetDevice(first.ID); err != ErrNotFound {
		t.Errorf("session 删除后设备应当 ErrNotFound，得到 %v", err)
	}
}

func TestListDevicesOnlyMine(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")
	bob := createShareUser(t, d, "bob")
	a, err := d.UpsertDevice(alice.ID, createSession(t, d, alice.ID), DeviceUpsert{Name: "a"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := d.UpsertDevice(alice.ID, createSession(t, d, alice.ID), DeviceUpsert{Name: "b"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.UpsertDevice(bob.ID, createSession(t, d, bob.ID), DeviceUpsert{Name: "c"}); err != nil {
		t.Fatal(err)
	}
	// b 最近在线，排在前面。
	time.Sleep(2 * time.Millisecond)
	if err := d.TouchDevice(b.ID); err != nil {
		t.Fatal(err)
	}

	devs, err := d.ListDevices(alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(devs) != 2 || devs[0].ID != b.ID || devs[1].ID != a.ID {
		t.Errorf("ListDevices = %+v", devs)
	}
	empty, err := d.ListDevices("nobody")
	if err != nil || empty == nil || len(empty) != 0 {
		t.Errorf("没有设备时应返回空切片，得到 %v, %v", empty, err)
	}
}

func TestUpdateAndDeleteDevice(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")
	dev, err := d.UpsertDevice(alice.ID, createSession(t, d, alice.ID), DeviceUpsert{Name: "old"})
	if err != nil {
		t.Fatal(err)
	}

	got, err := d.UpdateDevice(dev.ID, ptrString("new"), nil)
	if err != nil || got.Name != "new" || got.AutoSyncOwn {
		t.Errorf("改名 = %+v, %v", got, err)
	}
	got, err = d.UpdateDevice(dev.ID, nil, ptrBool(true))
	if err != nil || got.Name != "new" || !got.AutoSyncOwn {
		t.Errorf("开自动同步 = %+v, %v", got, err)
	}
	if _, err := d.UpdateDevice("missing", ptrString("x"), nil); err != ErrNotFound {
		t.Errorf("改不存在的设备应当 ErrNotFound，得到 %v", err)
	}

	if err := d.DeleteDevice(dev.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.GetDevice(dev.ID); err != ErrNotFound {
		t.Errorf("删除后应当 ErrNotFound，得到 %v", err)
	}
	if err := d.DeleteDevice(dev.ID); err != ErrNotFound {
		t.Errorf("重复删除应当 ErrNotFound，得到 %v", err)
	}
}

func TestReplaceCatalog(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")
	bob := createShareUser(t, d, "bob")
	must := func(dev *Device, err error) *Device {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return dev
	}
	a := must(d.UpsertDevice(alice.ID, createSession(t, d, alice.ID), DeviceUpsert{Name: "a"}))
	b := must(d.UpsertDevice(alice.ID, createSession(t, d, alice.ID), DeviceUpsert{Name: "b"}))
	c := must(d.UpsertDevice(bob.ID, createSession(t, d, bob.ID), DeviceUpsert{Name: "c"}))

	rows := []CatalogRow{
		{Kind: "skill", ItemKey: "/home/a/.agents/skills/x", Name: "x", ContentSHA: "sha1", Meta: `{"a":1}`},
		{Kind: "mcp", ItemKey: "claude/github", Name: "github", ContentSHA: "sha2", Meta: `{"b":2}`},
	}
	if err := d.ReplaceCatalog(a.ID, rows); err != nil {
		t.Fatal(err)
	}
	if err := d.ReplaceCatalog(b.ID, rows[:1]); err != nil {
		t.Fatal(err)
	}
	if err := d.ReplaceCatalog(c.ID, []CatalogRow{{Kind: "skill", ItemKey: "z", Name: "z", ContentSHA: "sha9", Meta: `{}`}}); err != nil {
		t.Fatal(err)
	}

	// 只有 alice 的设备；a 有两行，b 有一行。
	entries, err := d.ListCatalogForUser(alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("条目数 = %d, want 3：%+v", len(entries), entries)
	}
	if entries[0].UpdatedAt <= 0 || entries[0].Meta == "" {
		t.Errorf("条目缺少 updated_at 或 meta：%+v", entries[0])
	}

	// 再次上报是整体替换：a 的 mcp 行留下，skill 行消失。
	if err := d.ReplaceCatalog(a.ID, rows[1:]); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := d.QueryRow(`SELECT COUNT(*) FROM device_catalog WHERE device_id=?`, a.ID).Scan(&n); err != nil || n != 1 {
		t.Errorf("替换后 a 的行数 = %d, %v；want 1", n, err)
	}
	var key string
	if err := d.QueryRow(`SELECT item_key FROM device_catalog WHERE device_id=?`, a.ID).Scan(&key); err != nil || key != "claude/github" {
		t.Errorf("替换后留下的是 %q, %v；want claude/github", key, err)
	}

	// 删除设备，清单随之消失。
	if err := d.DeleteDevice(a.ID); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`SELECT COUNT(*) FROM device_catalog WHERE device_id=?`, a.ID).Scan(&n); err != nil || n != 0 {
		t.Errorf("删除设备后清单还在：%d, %v", n, err)
	}
}
```

- [ ] **Step 2: 跑测试，确认它失败**

Run: `go test ./internal/db -count=1`
Expected: FAIL，编译错误，输出里有 `d.UpsertDevice undefined`。

- [ ] **Step 3: 写迁移与实现**

`internal/db/migrations/0002_shares.sql`：

```sql
-- Skill / MCP 分享（设计文档 docs/superpowers/specs/2026-11-27-lumen-share-design.md §5）。
-- 六张表一次建好；后面的里程碑不再改结构。

-- 设备：一个 CLI token 对应一台设备。session_hash 指向 sessions 的主键。
CREATE TABLE devices (
  id              TEXT PRIMARY KEY,
  user_id         TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  session_hash    TEXT NOT NULL UNIQUE REFERENCES sessions(token_hash) ON DELETE CASCADE,
  name            TEXT NOT NULL,
  platform        TEXT NOT NULL,
  version         TEXT NOT NULL DEFAULT '',
  agents          TEXT NOT NULL DEFAULT '[]',  -- JSON：检测到的受支持 agent
  catalog_enabled INTEGER NOT NULL DEFAULT 1,  -- 客户端清单上报开关的镜像，只用于展示
  auto_sync_own   INTEGER NOT NULL DEFAULT 0,  -- 自己发布的分享有新版本时自动安装
  last_seen_at    INTEGER NOT NULL,
  created_at      INTEGER NOT NULL
);
CREATE INDEX idx_devices_user ON devices(user_id);

-- 设备清单：设备上报的 skill 与 MCP 元数据，以最后一次全量上报为准。
CREATE TABLE device_catalog (
  device_id   TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  kind        TEXT NOT NULL CHECK (kind IN ('skill','mcp')),
  item_key    TEXT NOT NULL,   -- 设备内唯一：skill 是真实路径，mcp 是 <agent>/<name>
  name        TEXT NOT NULL,
  content_sha TEXT NOT NULL,
  meta        TEXT NOT NULL,   -- JSON：share.CatalogItem
  updated_at  INTEGER NOT NULL,
  PRIMARY KEY (device_id, kind, item_key)
);
CREATE INDEX idx_catalog_lookup ON device_catalog(kind, name, content_sha);

-- 分享：一个被分享的 skill 或 MCP。shared 是开关，visibility 两档。
CREATE TABLE shares (
  id              TEXT PRIMARY KEY,
  kind            TEXT NOT NULL CHECK (kind IN ('skill','mcp')),
  owner_id        TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name            TEXT NOT NULL,
  visibility      TEXT NOT NULL CHECK (visibility IN ('team','private')),
  shared          INTEGER NOT NULL DEFAULT 1,
  current_version INTEGER NOT NULL DEFAULT 0,
  created_at      INTEGER NOT NULL,
  updated_at      INTEGER NOT NULL
);
CREATE INDEX idx_shares_list ON shares(kind, shared, visibility);
CREATE INDEX idx_shares_owner ON shares(owner_id, kind);

-- 分享的版本。content_sha 是内容指纹，判断"内容是否变化"用它；archive_sha 是
-- skill 包的 sha256，同时是 blobs 主键，MCP 为 NULL。
CREATE TABLE share_versions (
  share_id         TEXT NOT NULL REFERENCES shares(id) ON DELETE CASCADE,
  version          INTEGER NOT NULL,
  content_sha      TEXT NOT NULL,
  archive_sha      TEXT,
  definition       TEXT NOT NULL,  -- skill 是 manifest JSON，MCP 是中立定义 JSON
  secrets          TEXT NOT NULL,  -- JSON：密钥槽名数组
  size             INTEGER NOT NULL,
  source_device_id TEXT REFERENCES devices(id) ON DELETE SET NULL,
  created_at       INTEGER NOT NULL,
  PRIMARY KEY (share_id, version)
);

-- 发布两阶段之间的草稿，仅发布者可见。
CREATE TABLE drafts (
  id          TEXT PRIMARY KEY,
  owner_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  share_id    TEXT REFERENCES shares(id) ON DELETE CASCADE,  -- NULL 表示新分享
  kind        TEXT NOT NULL CHECK (kind IN ('skill','mcp')),
  name        TEXT NOT NULL,
  device_id   TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  item_key    TEXT NOT NULL,
  state       TEXT NOT NULL CHECK (state IN ('pending','ready','failed')),
  content_sha TEXT,
  archive_sha TEXT,
  definition  TEXT,
  secrets     TEXT,
  error       TEXT NOT NULL DEFAULT '',
  created_at  INTEGER NOT NULL,
  expires_at  INTEGER NOT NULL
);

-- 指令。share_id 故意不加外键："撤回并卸载"要先建好 uninstall 指令再删分享。
-- user_id 是设备所有者，created_by 是发起人，admin 下架时两者不同。
CREATE TABLE jobs (
  id         TEXT PRIMARY KEY,
  device_id  TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind       TEXT NOT NULL CHECK (kind IN ('prepare','install','uninstall')),
  share_id   TEXT NOT NULL,
  version    INTEGER NOT NULL DEFAULT 0,
  draft_id   TEXT REFERENCES drafts(id) ON DELETE SET NULL,
  reason     TEXT NOT NULL DEFAULT '',  -- uninstall：user 或 revoked
  state      TEXT NOT NULL CHECK (state IN ('pending','done','failed','expired')),
  result     TEXT NOT NULL DEFAULT '',  -- JSON：status 与 detail
  created_by TEXT NOT NULL REFERENCES users(id),
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  done_at    INTEGER
);
CREATE INDEX idx_jobs_device ON jobs(device_id, state);

-- 设备上的安装状态，以客户端最后一次全量上报为准。
CREATE TABLE device_installs (
  device_id  TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  share_id   TEXT NOT NULL REFERENCES shares(id) ON DELETE CASCADE,
  version    INTEGER NOT NULL,
  state      TEXT NOT NULL,
  agents     TEXT NOT NULL,  -- JSON：装到了哪些 agent
  detail     TEXT NOT NULL DEFAULT '',
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (device_id, share_id)
);
```

迁移是内嵌的，按文件名里的版本号顺序执行（`db.go` 的 `Migrate`），不用注册。

`internal/db/shares.go`：

```go
package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// devices 与 device_catalog 的读写（设计文档 2026-11-27-lumen-share-design.md §5）。
// 分享、版本、草稿、指令的查询在后面的里程碑里加。

// Device 是 devices 表的读模型。UserID 只在服务端内部用，不序列化。
type Device struct {
	ID             string   `json:"id"`
	UserID         string   `json:"-"`
	Name           string   `json:"name"`
	Platform       string   `json:"platform"`
	Version        string   `json:"version"`
	Agents         []string `json:"agents"`
	CatalogEnabled bool     `json:"catalogEnabled"`
	AutoSyncOwn    bool     `json:"autoSyncOwn"`
	LastSeenAt     int64    `json:"lastSeenAt"`
	CreatedAt      int64    `json:"createdAt"`
}

// DeviceUpsert 是登记设备时客户端报上来的字段。
type DeviceUpsert struct {
	Name           string
	Platform       string
	Version        string
	Agents         []string
	CatalogEnabled bool
}

// CatalogRow 是设备清单里的一行；Meta 是客户端给的 JSON，原样保存。
type CatalogRow struct {
	Kind       string
	ItemKey    string
	Name       string
	ContentSHA string
	Meta       string
}

// CatalogEntry 是带设备信息的清单行。
type CatalogEntry struct {
	DeviceID   string
	Kind       string
	ItemKey    string
	Name       string
	ContentSHA string
	Meta       string
	UpdatedAt  int64
}

const deviceColumns = `id, user_id, name, platform, version, agents, catalog_enabled,
	auto_sync_own, last_seen_at, created_at`

func scanDevice(sc func(...any) error) (*Device, error) {
	var d Device
	var agents string
	err := sc(&d.ID, &d.UserID, &d.Name, &d.Platform, &d.Version, &agents, &d.CatalogEnabled,
		&d.AutoSyncOwn, &d.LastSeenAt, &d.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	d.Agents = []string{}
	if err := json.Unmarshal([]byte(agents), &d.Agents); err != nil {
		return nil, err
	}
	return &d, nil
}

// UpsertDevice 登记或更新设备：一个 token（session_hash）只有一行。再次登记时
// 刷新名字、平台、版本、agent 列表与清单上报开关；所有者与自动同步开关不动。
func (d *DB) UpsertDevice(userID, sessionHash string, in DeviceUpsert) (*Device, error) {
	agents, err := json.Marshal(nonNil(in.Agents))
	if err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	enabled := 0
	if in.CatalogEnabled {
		enabled = 1
	}
	_, err = d.Exec(`INSERT INTO devices
		(id, user_id, session_hash, name, platform, version, agents, catalog_enabled,
		 auto_sync_own, last_seen_at, created_at)
		VALUES (?,?,?,?,?,?,?,?,0,?,?)
		ON CONFLICT(session_hash) DO UPDATE SET
			name=excluded.name, platform=excluded.platform, version=excluded.version,
			agents=excluded.agents, catalog_enabled=excluded.catalog_enabled,
			last_seen_at=excluded.last_seen_at`,
		NewID(), userID, sessionHash, in.Name, in.Platform, in.Version, string(agents), enabled, now, now)
	if err != nil {
		return nil, err
	}
	return d.DeviceBySession(sessionHash)
}

// DeviceBySession 按 token 的 sha256 找设备；这个 token 没登记过返回 ErrNotFound。
func (d *DB) DeviceBySession(sessionHash string) (*Device, error) {
	return scanDevice(d.QueryRow(`SELECT `+deviceColumns+` FROM devices WHERE session_hash=?`, sessionHash).Scan)
}

// GetDevice 按 ID 取设备。
func (d *DB) GetDevice(id string) (*Device, error) {
	return scanDevice(d.QueryRow(`SELECT `+deviceColumns+` FROM devices WHERE id=?`, id).Scan)
}

// ListDevices 列出用户的所有设备，最近在线的在前。
func (d *DB) ListDevices(userID string) ([]Device, error) {
	rows, err := d.Query(`SELECT `+deviceColumns+` FROM devices WHERE user_id=?
		ORDER BY last_seen_at DESC, created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Device{}
	for rows.Next() {
		dev, err := scanDevice(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, *dev)
	}
	return out, rows.Err()
}

// UpdateDevice 改名字或自动同步开关；传 nil 的字段不动。
func (d *DB) UpdateDevice(id string, name *string, autoSyncOwn *bool) (*Device, error) {
	dev, err := d.GetDevice(id)
	if err != nil {
		return nil, err
	}
	if name != nil {
		dev.Name = *name
	}
	if autoSyncOwn != nil {
		dev.AutoSyncOwn = *autoSyncOwn
	}
	sync := 0
	if dev.AutoSyncOwn {
		sync = 1
	}
	_, err = d.Exec(`UPDATE devices SET name=?, auto_sync_own=? WHERE id=?`, dev.Name, sync, id)
	if err != nil {
		return nil, err
	}
	return dev, nil
}

// DeleteDevice 删除设备；清单、安装状态与指令随外键级联删除。
func (d *DB) DeleteDevice(id string) error {
	res, err := d.Exec(`DELETE FROM devices WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// TouchDevice 刷新设备的最近在线时间。
func (d *DB) TouchDevice(id string) error {
	_, err := d.Exec(`UPDATE devices SET last_seen_at=? WHERE id=?`, time.Now().UnixMilli(), id)
	return err
}

// ReplaceCatalog 整体替换设备的清单：先删后插，同一个事务。
func (d *DB) ReplaceCatalog(deviceID string, rows []CatalogRow) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM device_catalog WHERE device_id=?`, deviceID); err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	for _, r := range rows {
		if _, err := tx.Exec(`INSERT INTO device_catalog
			(device_id, kind, item_key, name, content_sha, meta, updated_at)
			VALUES (?,?,?,?,?,?,?)`,
			deviceID, r.Kind, r.ItemKey, r.Name, r.ContentSHA, r.Meta, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ListCatalogForUser 列出用户所有设备的清单行，供跨设备归并。
func (d *DB) ListCatalogForUser(userID string) ([]CatalogEntry, error) {
	rows, err := d.Query(`SELECT c.device_id, c.kind, c.item_key, c.name, c.content_sha, c.meta, c.updated_at
		FROM device_catalog c JOIN devices d ON d.id = c.device_id
		WHERE d.user_id=?
		ORDER BY c.kind, c.name, c.content_sha, c.device_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CatalogEntry{}
	for rows.Next() {
		var e CatalogEntry
		if err := rows.Scan(&e.DeviceID, &e.Kind, &e.ItemKey, &e.Name, &e.ContentSHA, &e.Meta, &e.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
```

设备必须绑在一个真实的 session 上（`session_hash` 是指向 `sessions` 的外键），所以测试里的 `createSession` 要先插一行 `sessions`，不能编造哈希。session 行没了，绑在它上面的设备也没了，测试里有这一条。

- [ ] **Step 4: 跑测试，确认它通过**

Run: `go test ./internal/db -count=1 -v`
Expected: 原有的测试加上 `TestShareMigrationCreatesTables`、`TestUpsertDeviceIsIdempotentPerToken`、`TestListDevicesOnlyMine`、`TestUpdateAndDeleteDevice`、`TestReplaceCatalog`，全部 PASS。

- [ ] **Step 5: 门禁与提交**

Run: `gofmt -w internal/db && go vet ./... && test -z "$(gofmt -l .)" && go test ./... -count=1`
Expected: 所有包 `ok`。

```bash
git add internal/db/migrations/0002_shares.sql internal/db/shares.go internal/db/shares_test.go
git commit -m "feat(db): devices and catalog tables with queries"
```

---

### Task 3: `internal/agentcfg`：探测、skills 目录、MCP 配置读取

这个包不懂分享语义，只回答三个问题：装了哪些 agent，某个 agent 的 skills 目录里有哪些条目，某个 agent 配了哪些 MCP。

**Files:**
- Create: `internal/agentcfg/agentcfg_test.go`
- Create: `internal/agentcfg/link_test.go`
- Create: `internal/agentcfg/mcp_test.go`
- Create: `internal/agentcfg/agentcfg.go`
- Create: `internal/agentcfg/link.go`
- Create: `internal/agentcfg/mcp_claude.go`
- Create: `internal/agentcfg/mcp_codex.go`
- Modify: `go.mod`、`go.sum`

- [ ] **Step 1: 加入 TOML 依赖**

Run:
```bash
go get github.com/pelletier/go-toml/v2@v2.4.3
```
Expected: `go: added github.com/pelletier/go-toml/v2 v2.4.3`。此时它标着 `// indirect`，等 Step 3 的代码引用之后 Step 4 的 `go mod tidy` 会把它挪成直接依赖。

- [ ] **Step 2: 写失败的测试**

`internal/agentcfg/agentcfg_test.go`：

```go
package agentcfg

import (
	"path/filepath"
	"strings"
	"testing"
)

// samePath 比较两个路径是否相同；Windows 不分大小写。
func samePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	return strings.EqualFold(a, b)
}

// setUpHome 把家目录指到临时目录，并填好默认目录。
func setUpHome(t *testing.T) (home string, cfg Config) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("USERPROFILE", home) // os.UserHomeDir 在 Windows 上读它
	t.Setenv("HOME", home)
	cfg = Config{}
	if err := cfg.Fill(); err != nil {
		t.Fatal(err)
	}
	return home, cfg
}

func TestFillAndDetect(t *testing.T) {
	home, cfg := setUpHome(t)

	for _, c := range []struct{ got, want string }{
		{cfg.ClaudeDir, filepath.Join(home, ".claude")},
		{cfg.ClaudeJSON, filepath.Join(home, ".claude.json")},
		{cfg.CodexDir, filepath.Join(home, ".codex")},
		{cfg.AgentsDir, filepath.Join(home, ".agents", "skills")},
		{cfg.SkillsDir("claude"), filepath.Join(home, ".claude", "skills")},
		{cfg.SkillsDir("codex"), filepath.Join(home, ".codex", "skills")},
	} {
		if !samePath(c.got, c.want) {
			t.Errorf("目录 = %s, want %s", c.got, c.want)
		}
	}

	// 目录不存在：一个 agent 都检测不到。
	if got := cfg.Detected(); len(got) != 0 {
		t.Errorf("空家目录检测到了 agent：%v", got)
	}
	// 只有 ~/.claude.json 文件、没有 ~/.claude 目录，不算装了 Claude Code。
	writeFile(t, cfg.ClaudeJSON, `{}`)
	if got := cfg.Detected(); len(got) != 0 {
		t.Errorf("只有 ~/.claude.json 不该算装了 Claude Code：%v", got)
	}
	// 目录存在即视为已安装，顺序固定。
	mkdir(t, cfg.CodexDir)
	mkdir(t, cfg.ClaudeDir)
	if got, want := cfg.Detected(), []string{"claude", "codex"}; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("Detected = %v, want %v", got, want)
	}

	// 显式给的目录不会被覆盖。
	custom := Config{ClaudeDir: "/x/.claude"}
	if err := custom.Fill(); err != nil {
		t.Fatal(err)
	}
	if custom.ClaudeDir != "/x/.claude" || custom.AgentsDir == "" {
		t.Errorf("显式目录被覆盖了：%+v", custom)
	}
}

func TestAgentCapabilities(t *testing.T) {
	if !ReadsSharedSkills("codex") || ReadsSharedSkills("claude") {
		t.Error("只有 Codex 直接读 ~/.agents/skills")
	}
	if !SupportsSSE("claude") || SupportsSSE("codex") {
		t.Error("只有 Claude Code 支持 sse")
	}
}

func TestReadMCPEdgeCases(t *testing.T) {
	_, cfg := setUpHome(t)
	if _, err := cfg.ReadMCP("cursor"); err != ErrUnsupported {
		t.Errorf("ReadMCP(cursor) = %v, want ErrUnsupported", err)
	}
	// 文件不存在：这台机器没配过，返回空切片，不是错误。
	for _, agent := range Supported {
		specs, err := cfg.ReadMCP(agent)
		if err != nil || specs == nil || len(specs) != 0 {
			t.Errorf("%s：文件不存在时应返回空切片，得到 %v, %v", agent, specs, err)
		}
	}
	// 文件坏了：报错，不静默当成没配过。
	writeFile(t, cfg.ClaudeJSON, `{not json`)
	if _, err := cfg.ReadMCP("claude"); err == nil {
		t.Error("~/.claude.json 坏了应当报错")
	}
	mkdir(t, cfg.CodexDir)
	writeFile(t, filepath.Join(cfg.CodexDir, "config.toml"), `[mcp_servers.x\n`)
	if _, err := cfg.ReadMCP("codex"); err == nil {
		t.Error("config.toml 坏了应当报错")
	}
}
```

`internal/agentcfg/link_test.go`：

```go
package agentcfg

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestResolve(t *testing.T) {
	root := t.TempDir()
	plain := filepath.Join(root, "plain")
	mkdir(t, plain)

	if real, isLink, err := Resolve(plain); err != nil || isLink || !samePath(real, plain) {
		t.Errorf("普通目录 = %q, %v, %v", real, isLink, err)
	}
	if _, _, err := Resolve(filepath.Join(root, "missing")); err == nil {
		t.Error("不存在的路径应当报错")
	}

	target := filepath.Join(root, "target")
	mkdir(t, target)
	link := filepath.Join(root, "link")
	makeDirLink(t, target, link)
	real, isLink, err := Resolve(link)
	if err != nil || !isLink || !samePath(real, target) {
		t.Errorf("目录链接 = %q, %v, %v；want %q, true", real, isLink, err, target)
	}
}

func TestResolveRelativeLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("相对目标的 junction 不好构造，symlink 又要特权")
	}
	root := t.TempDir()
	mkdir(t, filepath.Join(root, "elsewhere", "real"))
	link := filepath.Join(root, "link")
	if err := os.Symlink(filepath.Join("elsewhere", "real"), link); err != nil {
		t.Fatal(err)
	}
	real, isLink, err := Resolve(link)
	if err != nil || !isLink || !samePath(real, filepath.Join(root, "elsewhere", "real")) {
		t.Errorf("相对链接 = %q, %v, %v", real, isLink, err)
	}
}

// TestListSkillDirs 覆盖本机实测到的形态：junction 形式的 skill 必须被列出来，
// 解析出真实目录；点开头的名字、普通文件、悬空的链接都不算。
func TestListSkillDirs(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "skills")
	mkdir(t, filepath.Join(dir, "skill-a"))
	mkdir(t, filepath.Join(dir, ".hidden"))
	mkdir(t, filepath.Join(dir, ".git"))
	writeFile(t, filepath.Join(dir, "notes.txt"), "x")

	// 真实在别处、目录里只有一个链接的 skill：本机 22 个条目都是这个形态。
	real := filepath.Join(root, "elsewhere", "real")
	mkdir(t, real)
	makeDirLink(t, real, filepath.Join(dir, "skill-b"))
	// 指向不存在目标的链接。
	makeDirLink(t, filepath.Join(root, "gone"), filepath.Join(dir, "dangling"))

	got, err := ListSkillDirs(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []SkillEntry{
		{Name: "skill-a", Path: filepath.Join(dir, "skill-a"), RealDir: filepath.Join(dir, "skill-a"), IsLink: false},
		{Name: "skill-b", Path: filepath.Join(dir, "skill-b"), RealDir: real, IsLink: true},
	}
	if len(got) != len(want) {
		t.Fatalf("列出了 %d 个：%+v；want %+v", len(got), got, want)
	}
	for i := range want {
		if got[i].Name != want[i].Name || got[i].IsLink != want[i].IsLink ||
			!samePath(got[i].Path, want[i].Path) || !samePath(got[i].RealDir, want[i].RealDir) {
			t.Errorf("第 %d 个 = %+v, want %+v", i, got[i], want[i])
		}
	}

	// 目录不存在不是错误。
	empty, err := ListSkillDirs(filepath.Join(root, "nope"))
	if err != nil || len(empty) != 0 {
		t.Errorf("目录不存在 = %v, %v", empty, err)
	}
}

// TestRemoveLinkKeepsTarget 是卸载的安全前提：删链接只删链接本身。
func TestRemoveLinkKeepsTarget(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	mkdir(t, filepath.Join(target, "inner"))
	keep := filepath.Join(target, "inner", "keep.txt")
	writeFile(t, keep, "keep")
	link := filepath.Join(root, "link")
	makeDirLink(t, target, link)

	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("删链接把目标也删了：%v", err)
	}
	if _, err := os.Lstat(link); err == nil {
		t.Error("链接还在")
	}
}

// makeDirLink 建一个目录链接：Windows 用 junction（普通用户就能建；符号链接要
// 特权），类 Unix 用 symlink。
func makeDirLink(t *testing.T, target, link string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput()
		if err != nil {
			t.Fatalf("mklink /J %s %s: %v: %s", link, target, err, out)
		}
		return
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func mkdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
```

`internal/agentcfg/mcp_test.go`：

```go
package agentcfg

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"lumen/internal/share"
)

func slot(name string) string { return share.SecretRef(name) }

func TestReadClaudeMCP(t *testing.T) {
	_, cfg := setUpHome(t)
	writeFile(t, cfg.ClaudeJSON, `{
	  "numStartups": 12,
	  "oauthAccount": {"emailAddress": "alice@example.com", "accountUuid": "private-account-uuid"},
	  "projects": {"/work/repo": {"history": [{"display": "private prompt text"}]}},
	  "mcpServers": {
	    "plain": {"command": "uvx", "args": ["m"]},
	    "legacy": {"type": "sse", "url": "https://example.com/sse"},
	    "hubspot": {"type": "http", "url": "https://mcp.hubspot.com/anthropic",
	                "headers": {"Authorization": "Bearer abc"}},
	    "filesystem": {"type": "stdio", "command": "npx",
	                   "args": ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"],
	                   "env": {"PATH": "/usr/bin"}}
	  }
	}`)

	specs, err := cfg.ReadMCP("claude")
	if err != nil {
		t.Fatal(err)
	}
	// 按名字排序；没写 type 的条目按 command / url 推断。
	want := []share.MCPSpec{
		{Name: "filesystem", Transport: "stdio", Command: "npx",
			Args: []string{"-y", "@modelcontextprotocol/server-filesystem", "/tmp"}, Env: map[string]string{"PATH": "/usr/bin"}},
		{Name: "hubspot", Transport: "http", URL: "https://mcp.hubspot.com/anthropic",
			Headers: map[string]string{"Authorization": "Bearer abc"}},
		{Name: "legacy", Transport: "sse", URL: "https://example.com/sse"},
		{Name: "plain", Transport: "stdio", Command: "uvx", Args: []string{"m"}},
	}
	if len(specs) != len(want) {
		t.Fatalf("读到 %d 个：%+v", len(specs), specs)
	}
	for i := range want {
		if specs[i].ContentSHA() != want[i].ContentSHA() {
			t.Errorf("第 %d 个 = %+v\nwant %+v", i, specs[i], want[i])
		}
	}

	// 隐私不变量：文件里的登录账号与项目历史不进定义。
	b, _ := json.Marshal(specs)
	for _, leak := range []string{"private-account-uuid", "private prompt text", "alice@example.com", "numStartups"} {
		if strings.Contains(string(b), leak) {
			t.Errorf("定义里带出了 %q", leak)
		}
	}
}

func TestReadCodexMCP(t *testing.T) {
	_, cfg := setUpHome(t)
	mkdir(t, cfg.CodexDir)
	writeFile(t, filepath.Join(cfg.CodexDir, "config.toml"), `# 用户自己的注释
model = "gpt-5"
approval_policy = "never"

[mcp_servers.filesystem]
command = "npx"
args = ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"]
startup_timeout_sec = 30   # Codex 专有，不读

[mcp_servers.filesystem.env]
"PATH" = "/usr/bin"

[mcp_servers.github]
url = "https://api.githubcopilot.com/mcp/"
bearer_token_env_var = "GITHUB_TOKEN"
http_headers = { "X-Trace" = "on" }
env_http_headers = { "X-Org" = "ORG_NAME" }
enabled = false

[mcp_servers.local]
command = "node"
env_vars = ["HOME", { name = "REGION", source = "local" }]

[mcp_servers.disabled_thing]
enabled = false
`)

	specs, err := cfg.ReadMCP("codex")
	if err != nil {
		t.Fatal(err)
	}
	// 既没有 url 也没有 command 的条目跳过；引用式的密钥直接变成槽。
	want := []share.MCPSpec{
		{Name: "filesystem", Transport: "stdio", Command: "npx",
			Args: []string{"-y", "@modelcontextprotocol/server-filesystem", "/tmp"}, Env: map[string]string{"PATH": "/usr/bin"}},
		{Name: "github", Transport: "http", URL: "https://api.githubcopilot.com/mcp/",
			Env: map[string]string{},
			Headers: map[string]string{
				"Authorization": "Bearer " + slot("GITHUB_TOKEN"),
				"X-Org":         slot("ORG_NAME"),
				"X-Trace":       "on",
			}},
		{Name: "local", Transport: "stdio", Command: "node",
			Env: map[string]string{"HOME": slot("HOME"), "REGION": slot("REGION")}},
	}
	if len(specs) != len(want) {
		t.Fatalf("读到 %d 个：%+v", len(specs), specs)
	}
	for i := range want {
		if specs[i].ContentSHA() != want[i].ContentSHA() {
			t.Errorf("第 %d 个 = %+v\nwant %+v", i, specs[i], want[i])
		}
	}
	// 别的配置节不进定义。
	b, _ := json.Marshal(specs)
	if strings.Contains(string(b), "gpt-5") || strings.Contains(string(b), "approval_policy") {
		t.Errorf("定义里带出了模型配置：%s", b)
	}
}
```

- [ ] **Step 3: 跑测试，确认它失败**

Run: `go test ./internal/agentcfg -count=1`
Expected: FAIL，编译错误，输出里有 `undefined: Config`。

- [ ] **Step 4: 写实现**

`internal/agentcfg/agentcfg.go`：

```go
// Package agentcfg 知道每个受支持的 agent 把用户级的 skill 与 MCP 配置放在
// 哪里、是什么格式（设计文档 docs/superpowers/specs/2026-11-27-lumen-share-design.md
// §7.2、§3.2）。它不懂分享语义：这个里程碑只做探测与读取，写入在后面的里程碑。
package agentcfg

import (
	"errors"
	"os"
	"path/filepath"

	"lumen/internal/share"
)

// Config 是各家目录的显式配置。全留空时按家目录推导，规则与 watcher 采集用的
// 是同一条（fillHomeDirs），不读 CLAUDE_CONFIG_DIR 与 CODEX_HOME。
type Config struct {
	ClaudeDir  string // ~/.claude
	ClaudeJSON string // ~/.claude.json：用户级 MCP 配置在家目录下，不在 ~/.claude 里
	CodexDir   string // ~/.codex
	AgentsDir  string // ~/.agents/skills：Codex 直接读的共享目录
}

// Fill 给留空的目录补默认值。
func (c *Config) Fill() error {
	if c.ClaudeDir != "" && c.ClaudeJSON != "" && c.CodexDir != "" && c.AgentsDir != "" {
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if c.ClaudeDir == "" {
		c.ClaudeDir = filepath.Join(home, ".claude")
	}
	if c.ClaudeJSON == "" {
		c.ClaudeJSON = filepath.Join(home, ".claude.json")
	}
	if c.CodexDir == "" {
		c.CodexDir = filepath.Join(home, ".codex")
	}
	if c.AgentsDir == "" {
		c.AgentsDir = filepath.Join(home, ".agents", "skills")
	}
	return nil
}

// Supported 是受支持的 agent，以 share 包为准。
var Supported = share.SupportedAgents

// Detected 返回本机检测到的受支持 agent。目录存在即视为已安装：lumen 不会去
// 创建一个不存在的 agent 目录，也就不往里写任何东西。
func (c Config) Detected() []string {
	var out []string
	for _, a := range Supported {
		if isDir(c.agentDir(a)) {
			out = append(out, a)
		}
	}
	return out
}

// SkillsDir 返回 agent 的用户级 skills 目录。
func (c Config) SkillsDir(agent string) string { return filepath.Join(c.agentDir(agent), "skills") }

// ReadsSharedSkills 报告 agent 是否直接读 AgentsDir 这个共享目录。Claude Code
// 是否读它没有确认，所以只有 Codex 算。
func ReadsSharedSkills(agent string) bool { return agent == share.AgentCodex }

// SupportsSSE 报告 agent 能否连上 sse 传输的 MCP。Codex 只有 streamable HTTP。
func SupportsSSE(agent string) bool { return agent == share.AgentClaude }

func (c Config) agentDir(agent string) string {
	if agent == share.AgentClaude {
		return c.ClaudeDir
	}
	return c.CodexDir
}

func isDir(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

// ErrUnsupported 是不认识的 agent。
var ErrUnsupported = errors.New("agentcfg: unsupported agent")

// ReadMCP 读取 agent 的用户级 MCP 配置，转成中立定义，按名字排序。配置文件
// 不存在返回空切片：这台机器没装或没配过，不是错误。解析失败返回错误，调用方
// 把它记成"这个 agent 的 MCP 读不了"，不影响别的。
//
// 读出来的定义里，值都还是原样（含密钥）；换成密钥槽是调用方的事
// （share.ExtractSecrets）。
func (c Config) ReadMCP(agent string) ([]share.MCPSpec, error) {
	switch agent {
	case share.AgentClaude:
		return readClaudeMCP(c.ClaudeJSON)
	case share.AgentCodex:
		return readCodexMCP(filepath.Join(c.CodexDir, "config.toml"))
	}
	return nil, ErrUnsupported
}
```

`internal/agentcfg/link.go`：

```go
package agentcfg

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// 目录链接（设计文档 §7.2、§2「skill 落盘」）。真实环境里 skill 以链接的形式
// 出现是常态：本机实测 Claude Code 的 skills 目录条目全是 junction。
//
// Windows 上的 junction 与类 Unix 的 symlink 行为不同，下面每条都在 Windows 11
// 上用 Go 1.27 实测过：
//
//	DirEntry.IsDir()   junction 是 false（ModeIrregular），symlink 是 true
//	Lstat().Mode()     junction 是 ModeIrregular，symlink 是 ModeSymlink
//	filepath.EvalSymlinks   不认 junction，原样返回
//	os.Readlink        两者都返回目标路径
//	os.Remove          两者都只删链接，目标完好

// SkillEntry 是 skills 目录里的一个条目。Name 是目录里的名字，Path 是它在
// 目录里的路径，RealDir 是解析链接之后的真实目录。
type SkillEntry struct {
	Name    string
	Path    string
	RealDir string
	IsLink  bool
}

// Resolve 判断 path 是不是目录链接，是则返回它的真实目标（绝对路径）。
// 不是链接时返回 path 本身。
func Resolve(path string) (real string, isLink bool, err error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return "", false, err
	}
	if fi.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0 {
		return path, false, nil
	}
	target, err := os.Readlink(path)
	if err != nil {
		// irregular 但不是链接：当普通条目处理。
		return path, false, nil
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(path), target)
	}
	return filepath.Clean(target), true, nil
}

// ListSkillDirs 列出目录下的 skill 条目：目录与目录链接，名字以点开头的跳过，
// 普通文件与悬空的链接跳过。目录不存在返回空切片。
func ListSkillDirs(dir string) ([]SkillEntry, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []SkillEntry
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		p := filepath.Join(dir, name)
		real, isLink, err := Resolve(p)
		if err != nil {
			continue // 列出之后被删了
		}
		if !isDir(real) {
			continue
		}
		out = append(out, SkillEntry{Name: name, Path: p, RealDir: real, IsLink: isLink})
	}
	return out, nil
}
```

`internal/agentcfg/mcp_claude.go`：

```go
package agentcfg

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"

	"lumen/internal/share"
)

// claudeMCP 是 ~/.claude.json 顶层 mcpServers 里的一个条目。只认两个 agent
// 共有的字段；Claude Code 专有的键不读。
type claudeMCP struct {
	Type    string            `json:"type"`
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"`
}

// readClaudeMCP 读取 ~/.claude.json 的用户级 MCP（设计文档 §3.2）。那个文件里
// 还有登录账号与项目历史，只解析 mcpServers 这一个键，别的内容不进任何结构。
func readClaudeMCP(path string) ([]share.MCPSpec, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return []share.MCPSpec{}, nil
	}
	if err != nil {
		return nil, err
	}
	var top struct {
		MCPServers map[string]claudeMCP `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &top); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	out := []share.MCPSpec{}
	for _, name := range slices.Sorted(maps.Keys(top.MCPServers)) {
		m := top.MCPServers[name]
		// 没写 type 的旧条目：有 command 是 stdio，有 url 是 http。
		transport := m.Type
		if transport == "" {
			transport = share.TransportStdio
			if m.URL != "" {
				transport = share.TransportHTTP
			}
		}
		out = append(out, share.MCPSpec{
			Name:      name,
			Transport: transport,
			Command:   m.Command,
			Args:      slices.Clone(m.Args),
			Env:       cloneStringMap(m.Env),
			URL:       m.URL,
			Headers:   cloneStringMap(m.Headers),
		})
	}
	return out, nil
}

func cloneStringMap(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	return maps.Clone(m)
}
```

`internal/agentcfg/mcp_codex.go`：

```go
package agentcfg

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"

	"github.com/pelletier/go-toml/v2"

	"lumen/internal/share"
)

// codexMCP 是 config.toml 里 [mcp_servers.<name>] 的一个条目。Codex 专有的字段
// （cwd、enabled、各类超时与工具开关）不读。
type codexMCP struct {
	Command           string            `toml:"command"`
	Args              []string          `toml:"args"`
	Env               map[string]string `toml:"env"`
	EnvVars           []any             `toml:"env_vars"` // 每项是变量名，或 {name = "...", source = "..."}
	URL               string            `toml:"url"`
	BearerTokenEnvVar string            `toml:"bearer_token_env_var"`
	HTTPHeaders       map[string]string `toml:"http_headers"`
	EnvHTTPHeaders    map[string]string `toml:"env_http_headers"`
}

// readCodexMCP 读取 ~/.codex/config.toml 的 [mcp_servers.*]（设计文档 §3.2）。
//
// Codex 有三种按名引用自己环境的密钥写法：env_vars、bearer_token_env_var、
// env_http_headers。它们在文件里没有值可读，本来就是"这是密钥"的声明，所以直接
// 变成密钥槽；接收者录入值之后，装回去的是静态值。
func readCodexMCP(path string) ([]share.MCPSpec, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return []share.MCPSpec{}, nil
	}
	if err != nil {
		return nil, err
	}
	var cfg struct {
		MCPServers map[string]codexMCP `toml:"mcp_servers"`
	}
	if err := toml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	out := []share.MCPSpec{}
	for _, name := range slices.Sorted(maps.Keys(cfg.MCPServers)) {
		m := cfg.MCPServers[name]
		spec := share.MCPSpec{
			Name:    name,
			Args:    slices.Clone(m.Args),
			Env:     maps.Clone(m.Env),
			Headers: maps.Clone(m.HTTPHeaders),
			URL:     m.URL,
		}
		// 有 url 是 streamable HTTP，有 command 是 stdio；都没有的条目跳过。
		switch {
		case m.URL != "":
			spec.Transport = share.TransportHTTP
		case m.Command != "":
			spec.Transport = share.TransportStdio
			spec.Command = m.Command
		default:
			continue
		}
		if spec.Env == nil {
			spec.Env = map[string]string{}
		}
		if spec.Headers == nil {
			spec.Headers = map[string]string{}
		}
		for _, v := range m.EnvVars {
			if n := envVarName(v); n != "" {
				spec.Env[n] = share.SecretRef(share.SlotName(n))
			}
		}
		if m.BearerTokenEnvVar != "" {
			spec.Headers["Authorization"] = "Bearer " + share.SecretRef(share.SlotName(m.BearerTokenEnvVar))
		}
		for k, v := range m.EnvHTTPHeaders {
			spec.Headers[k] = share.SecretRef(share.SlotName(v))
		}
		out = append(out, spec)
	}
	return out, nil
}

// envVarName 取 env_vars 一项里的变量名。
func envVarName(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case map[string]any:
		n, _ := x["name"].(string)
		return n
	}
	return ""
}
```

**干跑时实测到的系统行为，`link.go` 的写法全靠它们：** 在 Windows 11 上用 Go 1.27 对 junction 做了探针：`DirEntry.IsDir()` 是 false，`Lstat` 的模式是 `ModeIrregular` 而不是 `ModeSymlink`，`filepath.EvalSymlinks` 不认它、原样返回，只有 `os.Readlink` 能拿到目标。所以判定链接要看 `ModeSymlink | ModeIrregular`，解析目标只能用 `os.Readlink`。按「是目录」过滤会把 junction 形式的 skill 全部漏掉，而本机的 22 个条目全是 junction。另外 `os.Remove` 对 junction 只删链接，目标完好，这是 Task S3 卸载的安全前提（`TestRemoveLinkKeepsTarget` 把它钉住）。

Codex 的三种引用式密钥（`env_vars`、`bearer_token_env_var`、`env_http_headers`）按名引用 Codex 自己的环境，文件里没有值可读。读出来时直接变成槽。

- [ ] **Step 5: 跑测试，确认它通过**

Run:
```bash
go mod tidy
go test ./internal/agentcfg -count=1 -v
```
Expected: `TestResolveRelativeLink` 在 Windows 上 SKIP，其余 8 个 PASS。`go.mod` 的第一个 `require` 块里多一行 `github.com/pelletier/go-toml/v2 v2.4.3`（不带 `// indirect`）。

- [ ] **Step 6: 门禁与提交**

Run: `gofmt -w internal/agentcfg && go vet ./... && test -z "$(gofmt -l .)" && go test ./... -count=1`
Expected: 所有包 `ok`。

```bash
git add go.mod go.sum internal/agentcfg
git commit -m "feat(agentcfg): detect agents, list skill dirs and read MCP configs" -m "读 Codex 的 config.toml 需要解析 TOML，新增直接依赖 pelletier/go-toml/v2。Windows 上 junction 的 DirEntry.IsDir() 是 false、Mode 是 ModeIrregular，EvalSymlinks 也不认它：按目录过滤会把 junction 形式的 skill 全部漏掉。"
```

---

### Task 4: `client`：清单上报的开关与设备侧调用

**Files:**
- Modify: `internal/client/settings.go`
- Create: `internal/client/share.go`
- Create: `internal/client/share_test.go`

- [ ] **Step 1: 写失败的测试**

`internal/client/share_test.go`：

```go
package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"lumen/internal/share"
)

// 清单上报默认是开的；关掉之后落盘，重新读取还是关的，别的设置不受影响。
func TestSettingsCatalogSwitch(t *testing.T) {
	dir := useConfigDir(t)
	s, err := LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if !s.CatalogEnabled() {
		t.Fatal("清单上报默认应当是开的")
	}
	if err := s.Deny("github.com/o/r"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCatalog(false); err != nil {
		t.Fatal(err)
	}

	reloaded, err := LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.CatalogEnabled() {
		t.Error("关掉之后重新读取还是开的")
	}
	if reloaded.IsAllowed("github.com/o/r") {
		t.Error("写开关的时候把 repo 设置弄丢了")
	}
	data, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil || !strings.Contains(string(data), `"catalog": false`) {
		t.Errorf("settings.json = %s, %v；应当有 \"catalog\": false", data, err)
	}
	if err := reloaded.SetCatalog(true); err != nil {
		t.Fatal(err)
	}
	again, err := LoadSettings()
	if err != nil || !again.CatalogEnabled() {
		t.Errorf("重新打开 = %v, %v", again, err)
	}
}

// 升级上来的 settings.json 没有 share 这一项：按开处理。
func TestSettingsCatalogLegacyFile(t *testing.T) {
	dir := useConfigDir(t)
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"mode":"allowlist","repos":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := LoadSettings()
	if err != nil || !s.CatalogEnabled() || s.Mode != ModeAllowlist {
		t.Fatalf("老文件 = %+v, %v", s, err)
	}
}

func TestShareAPICalls(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer t1" {
			t.Errorf("auth = %q", r.Header.Get("Authorization"))
		}
		got = append(got, r.Method+" "+r.URL.Path)
		switch r.Method + " " + r.URL.Path {
		case "POST /api/device/register":
			var in share.DeviceInfo
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Name != "pc" || !in.CatalogEnabled ||
				!reflect.DeepEqual(in.Agents, []string{"claude"}) {
				t.Errorf("register body = %+v, %v", in, err)
			}
			_, _ = w.Write([]byte(`{"id":"d1","name":"pc","catalogEnabled":true}`))
		case "GET /api/device/jobs":
			_, _ = w.Write([]byte(`{"jobs":[],"revoked":[],"updates":[]}`))
		case "PUT /api/device/catalog":
			var rep share.CatalogReport
			if err := json.NewDecoder(r.Body).Decode(&rep); err != nil || len(rep.Skills) != 1 || rep.Skills[0].Name != "x" {
				t.Errorf("catalog body = %+v, %v", rep, err)
			}
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()
	ctx := context.Background()

	dev, err := RegisterDevice(ctx, srv.URL, "t1", share.DeviceInfo{
		Name: "pc", Platform: "windows", Agents: []string{"claude"}, CatalogEnabled: true})
	if err != nil || dev.ID != "d1" || !dev.CatalogEnabled {
		t.Errorf("RegisterDevice = %+v, %v", dev, err)
	}
	jobs, err := PullJobs(ctx, srv.URL, "t1")
	if err != nil || jobs.Jobs == nil || len(jobs.Jobs) != 0 {
		t.Errorf("PullJobs = %+v, %v", jobs, err)
	}
	if err := PutCatalog(ctx, srv.URL, "t1", share.CatalogReport{Skills: []share.CatalogItem{{Name: "x"}}}); err != nil {
		t.Errorf("PutCatalog: %v", err)
	}
	want := []string{"POST /api/device/register", "GET /api/device/jobs", "PUT /api/device/catalog"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("请求 = %v, want %v", got, want)
	}
}

func TestShareAPIServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
	}))
	defer srv.Close()
	ctx := context.Background()

	if _, err := RegisterDevice(ctx, srv.URL, "bad", share.DeviceInfo{Name: "pc"}); err == nil {
		t.Error("RegisterDevice 401 应当报错")
	}
	if _, err := PullJobs(ctx, srv.URL, "bad"); err == nil {
		t.Error("PullJobs 401 应当报错")
	}
	err := PutCatalog(ctx, srv.URL, "bad", share.CatalogReport{})
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Errorf("PutCatalog = %v，want 带 401 的错误", err)
	}
}
```

- [ ] **Step 2: 跑测试，确认它失败**

Run: `go test ./internal/client -count=1`
Expected: FAIL，编译错误，输出里有 `s.CatalogEnabled undefined (type *Settings has no field or method CatalogEnabled)`。

- [ ] **Step 3: 写实现**

`internal/client/share.go`：

```go
package client

import (
	"context"
	"net/http"

	"lumen/internal/share"
)

// 分享功能的设备侧调用（设计文档 §8）。都只走 Bearer，服务端不认 cookie。

// RegisterDevice 登记或更新设备，返回服务端的设备记录。幂等：同一个 token
// 永远对应同一台设备。
func RegisterDevice(ctx context.Context, host, token string, in share.DeviceInfo) (*share.Device, error) {
	var dev share.Device
	if err := doJSON(ctx, http.MethodPost, host, "/api/device/register", in, token, &dev); err != nil {
		return nil, err
	}
	return &dev, nil
}

// PullJobs 取待执行的指令，顺带刷新设备的最近在线时间。
func PullJobs(ctx context.Context, host, token string) (*share.JobsResponse, error) {
	var res share.JobsResponse
	if err := doJSON(ctx, http.MethodGet, host, "/api/device/jobs", nil, token, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// PutCatalog 整体替换本机的清单。
func PutCatalog(ctx context.Context, host, token string, rep share.CatalogReport) error {
	return doJSON(ctx, http.MethodPut, host, "/api/device/catalog", rep, token, nil)
}
```

改 `internal/client/settings.go` 两处。`Settings` 结构体换成下面这样（`Share` 是指针，老配置文件里没有这一项时是 nil，按默认值来）：

```go
type Settings struct {
	Mode  string                 `json:"mode"`
	Repos map[string]RepoSetting `json:"repos"`
	// Share 是分享功能的开关。nil 表示还没有人改过它，按默认值来。
	Share *ShareSettings `json:"share,omitempty"`
}

// ShareSettings 是分享功能在 settings.json 里的开关。
type ShareSettings struct {
	// Catalog 是清单上报的开关；nil 或 true 为开。清单只有元数据（设计文档 §7.2）。
	Catalog *bool `json:"catalog,omitempty"`
}
```

在 `IsAllowed` 之后、`Allow` 之前加入：

```go
// CatalogEnabled 报告是否上报 skill 与 MCP 的清单。默认开启，与仓库采集的默认
// denylist 一致（设计文档 §2「清单上报」）。
func (s *Settings) CatalogEnabled() bool {
	return s.Share == nil || s.Share.Catalog == nil || *s.Share.Catalog
}

// SetCatalog 打开或关闭清单上报，并立即落盘。
func (s *Settings) SetCatalog(enabled bool) error {
	if s.Share == nil {
		s.Share = &ShareSettings{}
	}
	s.Share.Catalog = &enabled
	return s.Save()
}
```

清单上报默认开启，与仓库采集的默认 denylist 一致。`settings.json` 读不了时由调用方按开处理（Task 5 的 `catalogEnabled`）。

- [ ] **Step 4: 跑测试，确认它通过**

Run: `go test ./internal/client -count=1 -v`
Expected: 原有的测试加上 `TestSettingsCatalogSwitch`、`TestSettingsCatalogLegacyFile`、`TestShareAPICalls`、`TestShareAPIServerError`，全部 PASS。

- [ ] **Step 5: 门禁与提交**

Run: `gofmt -w internal/client && go vet ./... && test -z "$(gofmt -l .)" && go test ./... -count=1`
Expected: 所有包 `ok`。

```bash
git add internal/client/settings.go internal/client/share.go internal/client/share_test.go
git commit -m "feat(client): catalog switch and device-side API calls"
```

---

### Task 5: `internal/library`：扫描与上报

分享循环。一轮 tick 依次做：登记设备（首次，以及 agent 列表或清单开关变了的时候）→ 取指令并执行 → 清单有变化才上报。任何一步失败就结束这一轮，只写日志，下一轮重来。

**Files:**
- Create: `internal/library/library_test.go`
- Create: `internal/library/library.go`
- Create: `internal/library/scan.go`

- [ ] **Step 1: 写失败的测试**

`internal/library/library_test.go`：

```go
package library

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"

	"lumen/internal/agentcfg"
	"lumen/internal/client"
	"lumen/internal/share"
	"lumen/internal/version"
)

// setUp 把家目录与配置目录都指到临时目录（测试不得读真实的 ~/.claude、
// ~/.codex、~/.agents），建好两家的目录，返回填好的 agent 配置。
func setUp(t *testing.T) agentcfg.Config {
	t.Helper()
	home := t.TempDir()
	t.Setenv("USERPROFILE", home) // os.UserHomeDir 在 Windows 上读它
	t.Setenv("HOME", home)
	t.Setenv("LUMEN_CONFIG_DIR", t.TempDir())
	c := agentcfg.Config{}
	if err := c.Fill(); err != nil {
		t.Fatal(err)
	}
	mkdir(t, c.ClaudeDir, c.CodexDir)
	return c
}

func mkdir(t *testing.T, dirs ...string) {
	t.Helper()
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	mkdir(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// linkDir 建一个目录链接：Windows 用 junction，类 Unix 用 symlink。
func linkDir(t *testing.T, target, link string) {
	t.Helper()
	mkdir(t, filepath.Dir(link))
	if runtime.GOOS == "windows" {
		out, err := execMKLink(link, target)
		if err != nil {
			t.Fatalf("mklink /J %s %s: %v: %s", link, target, err, out)
		}
		return
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func execMKLink(link, target string) (string, error) {
	out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput()
	return string(out), err
}

func bothAgents() []string { return []string{share.AgentClaude, share.AgentCodex} }

func TestScanNoAgents(t *testing.T) {
	c := setUp(t)
	rep, problems := Scan(c, nil)
	if rep.Skills == nil || rep.MCPs == nil || len(rep.Skills)+len(rep.MCPs) != 0 || len(problems) != 0 {
		t.Errorf("空扫描 = %+v, %v", rep, problems)
	}
	if rep.SHA() == "" {
		t.Error("空清单也要有指纹")
	}
}

// 同一份内容经链接和共享目录出现在多个 agent 面前，是一个条目。
func TestScanSkillsMergeByRealDir(t *testing.T) {
	c := setUp(t)
	real := filepath.Join(c.AgentsDir, "demo")
	skillMD := "---\nname: demo\ndescription: 演示用的 skill\n---\n\n# Demo\n"
	writeFile(t, filepath.Join(real, "SKILL.md"), skillMD)
	writeFile(t, filepath.Join(real, "scripts", "run.sh"), "echo hi\n")
	// 排除项不进清单。
	writeFile(t, filepath.Join(real, "node_modules", "x", "index.js"), "x")
	writeFile(t, filepath.Join(real, ".git", "config"), "x")
	// Claude 的目录里是一个链接；Codex 的目录里是另一个名字的链接，指向同一处。
	linkDir(t, real, filepath.Join(c.SkillsDir("claude"), "demo"))
	linkDir(t, real, filepath.Join(c.SkillsDir("codex"), "renamed"))

	rep, problems := Scan(c, bothAgents())
	if len(problems) != 0 {
		t.Errorf("problems = %v", problems)
	}
	if len(rep.Skills) != 1 {
		t.Fatalf("skills = %+v", rep.Skills)
	}
	got := rep.Skills[0]
	// 名字取真实目录名；agents 不重复（Codex 经专属目录与共享目录各看到一次）。
	want := share.CatalogItem{
		Key:         real,
		Name:        "demo",
		Agents:      bothAgents(),
		Description: "演示用的 skill",
		FileCount:   2,
		Size:        int64(len(skillMD) + len("echo hi\n")),
	}
	if got.Key != want.Key || got.Name != want.Name || got.Description != want.Description ||
		got.FileCount != want.FileCount || got.Size != want.Size || got.NameClash ||
		got.ContentSHA == "" || !reflect.DeepEqual(got.Agents, want.Agents) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
	// 只装了 Claude Code 时，只有它一个 agent。
	rep, _ = Scan(c, []string{share.AgentClaude})
	if len(rep.Skills) != 1 || !reflect.DeepEqual(rep.Skills[0].Agents, []string{share.AgentClaude}) {
		t.Errorf("只检测到 Claude Code 时 = %+v", rep.Skills)
	}
}

func TestScanSkillFingerprintFollowsContent(t *testing.T) {
	c := setUp(t)
	real := filepath.Join(c.AgentsDir, "demo")
	writeFile(t, filepath.Join(real, "SKILL.md"), "---\ndescription: v1\n---\n")
	first, _ := Scan(c, bothAgents())
	writeFile(t, filepath.Join(real, "SKILL.md"), "---\ndescription: v2\n---\n")
	second, _ := Scan(c, bothAgents())
	if first.SHA() == second.SHA() || first.Skills[0].ContentSHA == second.Skills[0].ContentSHA {
		t.Error("内容变了，指纹没变")
	}
	third, _ := Scan(c, bothAgents())
	if second.SHA() != third.SHA() {
		t.Error("同样的内容两次扫描的指纹不同")
	}
}

func TestScanSkillsProblems(t *testing.T) {
	c := setUp(t)
	// 没有 SKILL.md 的目录不是 skill，也不算毛病。
	writeFile(t, filepath.Join(c.AgentsDir, "not-a-skill", "README.md"), "x")
	// 目录里有链接：不进清单，报一条。
	withLink := filepath.Join(c.AgentsDir, "with-link")
	writeFile(t, filepath.Join(withLink, "SKILL.md"), "---\ndescription: has a link\n---\n")
	mkdir(t, filepath.Join(c.AgentsDir, "elsewhere"))
	linkDir(t, filepath.Join(c.AgentsDir, "elsewhere"), filepath.Join(withLink, "sub"))
	// 两份不同内容叫同一个名字：都标上。
	writeFile(t, filepath.Join(c.AgentsDir, "clash", "SKILL.md"), "---\ndescription: from shared dir\n---\n")
	writeFile(t, filepath.Join(c.SkillsDir("claude"), "clash", "SKILL.md"), "---\ndescription: from claude\n---\n")

	rep, problems := Scan(c, bothAgents())
	names := make([]string, len(rep.Skills))
	for i, item := range rep.Skills {
		names[i] = item.Name
		if item.Name == "clash" && !item.NameClash {
			t.Errorf("%+v 该标 nameClash", item)
		}
	}
	if strings.Join(names, ",") != "clash,clash" {
		t.Errorf("清单里的 skill = %v；want 两个 clash", names)
	}
	if len(problems) != 1 || !strings.Contains(problems[0], "with-link") || !strings.Contains(problems[0], "链接") {
		t.Errorf("problems = %v", problems)
	}
}

func TestScanMCPMergesAndMasks(t *testing.T) {
	c := setUp(t)
	const (
		apiKey       = "sk-ant-" + "ABCDEFGHIJKLMNOPQRSTUVWXYZ" // 符合真实密钥的形态
		queryToken   = "query-secret-value-0001"
		bearerToken  = "bearer-secret-value-0001"
		fsArgsMarker = "/tmp-workspace-marker"
	)
	writeFile(t, c.ClaudeJSON, `{"oauthAccount": {"accountUuid": "private-account-uuid"},
	  "mcpServers": {
	    "filesystem": {"type": "stdio", "command": "npx", "args": ["-y", "server-fs", "`+fsArgsMarker+`"],
	                   "env": {"API_KEY": "`+apiKey+`", "NODE_ENV": "production"}},
	    "remote": {"type": "http", "url": "https://mcp.example.invalid/mcp?token=`+queryToken+`",
	               "headers": {"Authorization": "Bearer `+bearerToken+`"}}
	  }}`)
	// Codex 里有一份完全相同的 filesystem 定义：归并成一个条目。
	writeFile(t, filepath.Join(c.CodexDir, "config.toml"), `
[mcp_servers.filesystem]
command = "npx"
args = ["-y", "server-fs", "`+fsArgsMarker+`"]
[mcp_servers.filesystem.env]
API_KEY = "`+apiKey+`"
NODE_ENV = "production"

[mcp_servers.github]
url = "https://api.githubcopilot.com/mcp/"
bearer_token_env_var = "GITHUB_TOKEN"
`)

	rep, problems := Scan(c, bothAgents())
	if len(problems) != 0 {
		t.Errorf("problems = %v", problems)
	}
	if len(rep.MCPs) != 3 {
		t.Fatalf("mcps = %+v", rep.MCPs)
	}
	byName := map[string]share.CatalogItem{}
	for _, item := range rep.MCPs {
		byName[item.Name] = item
	}
	fs := byName["filesystem"]
	if !reflect.DeepEqual(fs.Agents, bothAgents()) || fs.Key != "claude/filesystem" || fs.Transport != "stdio" ||
		fs.Command != "npx" || !reflect.DeepEqual(fs.Secrets, []string{"API_KEY"}) || fs.HasLeftover {
		t.Errorf("filesystem = %+v", fs)
	}
	remote := byName["remote"]
	if !reflect.DeepEqual(remote.Agents, []string{"claude"}) || remote.Transport != "http" ||
		remote.Command != "" || !reflect.DeepEqual(remote.Secrets, []string{"HEADER__AUTHORIZATION", "URL__TOKEN"}) {
		t.Errorf("remote = %+v", remote)
	}
	if github := byName["github"]; !reflect.DeepEqual(github.Secrets, []string{"GITHUB_TOKEN"}) {
		t.Errorf("github = %+v", github)
	}

	// 不变量（设计文档 §7.2、§10.3）：清单里没有配置值。
	b, _ := json.Marshal(rep)
	for _, leak := range []string{apiKey, queryToken, bearerToken, fsArgsMarker, "mcp.example.invalid",
		"production", "api.githubcopilot.com", "private-account-uuid"} {
		if strings.Contains(string(b), leak) {
			t.Errorf("清单里带出了 %q", leak)
		}
	}
}

// fakeServer 记录设备发来的请求，并能让某一步失败。
type fakeServer struct {
	t         *testing.T
	mu        sync.Mutex
	registers []share.DeviceInfo
	jobsCalls int
	catalogs  []share.CatalogReport
	fail      string // register | jobs | catalog
}

func (f *fakeServer) handler(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer tok" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	switch r.Method + " " + r.URL.Path {
	case "POST /api/device/register":
		if f.fail == "register" {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		var info share.DeviceInfo
		if err := json.NewDecoder(r.Body).Decode(&info); err != nil {
			f.t.Errorf("decode register: %v", err)
		}
		f.registers = append(f.registers, info)
		_, _ = w.Write([]byte(`{"id":"dev-1"}`))
	case "GET /api/device/jobs":
		if f.fail == "jobs" {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		f.jobsCalls++
		_, _ = w.Write([]byte(`{"jobs":[],"revoked":[],"updates":[]}`))
	case "PUT /api/device/catalog":
		if f.fail == "catalog" {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		var rep share.CatalogReport
		if err := json.NewDecoder(r.Body).Decode(&rep); err != nil {
			f.t.Errorf("decode catalog: %v", err)
		}
		f.catalogs = append(f.catalogs, rep)
		_, _ = w.Write([]byte(`{"ok":true}`))
	default:
		f.t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		http.Error(w, "unexpected", http.StatusNotFound)
	}
}

func newSyncer(t *testing.T) (*Syncer, *fakeServer) {
	t.Helper()
	f := &fakeServer{t: t}
	ts := httptest.NewServer(http.HandlerFunc(f.handler))
	t.Cleanup(ts.Close)
	return New(Config{ServerURL: ts.URL, Token: "tok", Agents: setUp(t), Quiet: true}), f
}

func TestTickRegistersAndReportsOnce(t *testing.T) {
	s, f := newSyncer(t)
	skill := filepath.Join(s.cfg.Agents.AgentsDir, "demo", "SKILL.md")
	writeFile(t, skill, "---\ndescription: v1\n---\n")
	ctx := context.Background()

	s.Tick(ctx)
	if len(f.registers) != 1 || f.jobsCalls != 1 || len(f.catalogs) != 1 {
		t.Fatalf("首轮：register %d，jobs %d，catalog %d", len(f.registers), f.jobsCalls, len(f.catalogs))
	}
	info := f.registers[0]
	if info.Name == "" || info.Platform != runtime.GOOS || info.Version != version.Version ||
		!info.CatalogEnabled || !reflect.DeepEqual(info.Agents, bothAgents()) {
		t.Errorf("register = %+v", info)
	}
	if len(f.catalogs[0].Skills) != 1 {
		t.Errorf("catalog = %+v", f.catalogs[0])
	}

	// 没有变化：不再登记，也不再上报清单；jobs 每轮都取。
	s.Tick(ctx)
	if len(f.registers) != 1 || f.jobsCalls != 2 || len(f.catalogs) != 1 {
		t.Errorf("第二轮：register %d，jobs %d，catalog %d", len(f.registers), f.jobsCalls, len(f.catalogs))
	}

	// 内容变了才再报一次。
	writeFile(t, skill, "---\ndescription: v2\n---\n")
	s.Tick(ctx)
	if len(f.catalogs) != 2 || f.catalogs[0].Skills[0].ContentSHA == f.catalogs[1].Skills[0].ContentSHA {
		t.Errorf("内容变化后没有重新上报：%d 次", len(f.catalogs))
	}
}

func TestTickCatalogSwitch(t *testing.T) {
	s, f := newSyncer(t)
	writeFile(t, filepath.Join(s.cfg.Agents.AgentsDir, "demo", "SKILL.md"), "---\ndescription: d\n---\n")
	ctx := context.Background()

	settings, err := client.LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if !settings.CatalogEnabled() {
		t.Error("清单上报默认应当是开的")
	}
	if err := settings.SetCatalog(false); err != nil {
		t.Fatal(err)
	}
	s.Tick(ctx)
	if len(f.registers) != 1 || f.registers[0].CatalogEnabled || f.jobsCalls != 1 || len(f.catalogs) != 0 {
		t.Errorf("关闭上报：register %+v，jobs %d，catalog %d", f.registers, f.jobsCalls, len(f.catalogs))
	}

	// 重新打开：登记一次把开关同步过去，清单跟着上报。
	reloaded, err := client.LoadSettings()
	if err != nil || reloaded.CatalogEnabled() {
		t.Fatalf("重新读取设置 = %v, %v", reloaded, err)
	}
	if err := reloaded.SetCatalog(true); err != nil {
		t.Fatal(err)
	}
	s.Tick(ctx)
	if len(f.registers) != 2 || !f.registers[1].CatalogEnabled || len(f.catalogs) != 1 {
		t.Errorf("重新打开：register %d，catalog %d", len(f.registers), len(f.catalogs))
	}
}

func TestTickStopsAtFirstFailure(t *testing.T) {
	s, f := newSyncer(t)
	writeFile(t, filepath.Join(s.cfg.Agents.AgentsDir, "demo", "SKILL.md"), "---\ndescription: d\n---\n")
	ctx := context.Background()

	f.fail = "register"
	s.Tick(ctx)
	if len(f.registers)+f.jobsCalls+len(f.catalogs) != 0 {
		t.Errorf("登记失败后不该继续：%d %d %d", len(f.registers), f.jobsCalls, len(f.catalogs))
	}
	f.fail = "jobs"
	s.Tick(ctx)
	if len(f.registers) != 1 || len(f.catalogs) != 0 {
		t.Errorf("取指令失败后不该上报清单：%d %d", len(f.registers), len(f.catalogs))
	}
	f.fail = ""
	s.Tick(ctx)
	if len(f.catalogs) != 1 {
		t.Errorf("服务端恢复后没有重试：catalog %d", len(f.catalogs))
	}
}

func TestTickNoDetectedAgents(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("LUMEN_CONFIG_DIR", t.TempDir())
	c := agentcfg.Config{}
	if err := c.Fill(); err != nil {
		t.Fatal(err)
	}
	f := &fakeServer{t: t}
	ts := httptest.NewServer(http.HandlerFunc(f.handler))
	t.Cleanup(ts.Close)

	New(Config{ServerURL: ts.URL, Token: "tok", Agents: c, Quiet: true}).Tick(context.Background())
	if len(f.registers) != 1 || f.registers[0].Agents == nil || len(f.registers[0].Agents) != 0 {
		t.Errorf("没有 agent 时 agents 应当是空切片而不是 null：%+v", f.registers)
	}
	if len(f.catalogs) != 1 || f.catalogs[0].Skills == nil || f.catalogs[0].MCPs == nil {
		t.Errorf("空清单的两个切片应当是 [] 而不是 null：%+v", f.catalogs)
	}
}
```

- [ ] **Step 2: 跑测试，确认它失败**

Run: `go test ./internal/library -count=1`
Expected: FAIL，编译错误，输出里有 `undefined: Scan`。

- [ ] **Step 3: 写实现**

`internal/library/library.go`：

```go
// Package library 是客户端的分享循环（设计文档 docs/superpowers/specs/
// 2026-11-27-lumen-share-design.md §7.1、§7.2、§7.5）：扫描本机的 skill 与 MCP，
// 把清单上报给服务端，并取回服务端的指令。
//
// 它跑在 watcher 进程的独立 goroutine 里。任何失败只写日志，不向上冒泡，
// 也不碰 watcher 的进程内状态——分享功能的失败不能影响会话采集。
package library

import (
	"context"
	"log"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"lumen/internal/agentcfg"
	"lumen/internal/client"
	"lumen/internal/share"
	"lumen/internal/version"
)

// Config 是分享循环的运行配置。Agents 留空的目录由家目录推导。
type Config struct {
	ServerURL string
	Token     string
	Agents    agentcfg.Config
	Quiet     bool // 静默进度输出；错误仍然输出
}

const (
	// TickEvery 是两轮之间的间隔。
	TickEvery = 60 * time.Second
	// tickTimeout 是一轮的总时限；单个请求另有 client 包自己的硬超时。
	tickTimeout = 30 * time.Second
)

// Syncer 记着两轮之间要记住的东西：上次登记与上次上报的指纹。都只在进程内：
// 重启后第一轮会重新登记并重新上报一次，两者都是幂等的。
type Syncer struct {
	cfg        Config
	registered string
	reported   string
}

// New 建一个 Syncer。
func New(cfg Config) *Syncer { return &Syncer{cfg: cfg} }

// Run 是分享循环：先跑一轮，之后每 TickEvery 一轮，直到 ctx 取消。
func Run(ctx context.Context, cfg Config) {
	s := New(cfg)
	ticker := time.NewTicker(TickEvery)
	defer ticker.Stop()
	s.Tick(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.Tick(ctx)
		}
	}
}

// Tick 是一轮（设计文档 §7.1）：登记设备 → 取指令 → 清单有变化才上报。
// 设备与清单这个里程碑里服务端还没有指令可发，取指令只是刷新设备的最近在线时间。
// 任何一步失败就结束这一轮，写日志，下一轮重来。
func (s *Syncer) Tick(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, tickTimeout)
	defer cancel()

	agents := s.cfg.Agents.Detected()
	catalogOn := s.catalogEnabled()
	mark := strings.Join(agents, ",") + "|" + strconv.FormatBool(catalogOn)
	if mark != s.registered {
		if err := s.register(ctx, agents, catalogOn); err != nil {
			s.errorf("register device: %v", err)
			return
		}
		s.registered = mark
	}
	if _, err := client.PullJobs(ctx, s.cfg.ServerURL, s.cfg.Token); err != nil {
		s.errorf("pull jobs: %v", err)
		return
	}
	if !catalogOn {
		return
	}
	report, problems := Scan(s.cfg.Agents, agents)
	for _, p := range problems {
		s.infof("%s", p)
	}
	if sha := report.SHA(); sha != s.reported {
		if err := client.PutCatalog(ctx, s.cfg.ServerURL, s.cfg.Token, report); err != nil {
			s.errorf("put catalog: %v", err)
			return
		}
		s.reported = sha
	}
}

func (s *Syncer) register(ctx context.Context, agents []string, catalogOn bool) error {
	if agents == nil {
		agents = []string{}
	}
	_, err := client.RegisterDevice(ctx, s.cfg.ServerURL, s.cfg.Token, share.DeviceInfo{
		Name:           hostname(),
		Platform:       runtime.GOOS,
		Version:        version.Version,
		Agents:         agents,
		CatalogEnabled: catalogOn,
	})
	return err
}

// catalogEnabled 读清单上报的开关。settings.json 读不了时按开处理，与 watcher
// 读不了设置时的 allow/deny 过滤一致。
func (s *Syncer) catalogEnabled() bool {
	settings, err := client.LoadSettings()
	if err != nil {
		s.errorf("load settings: %v（清单上报按开处理）", err)
		return true
	}
	return settings.CatalogEnabled()
}

func hostname() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "unknown"
	}
	return h
}

func (s *Syncer) infof(format string, args ...any) {
	if s.cfg.Quiet {
		return
	}
	log.Printf("[share] "+format, args...)
}

// errorf 输出错误日志，任何模式都输出。
func (s *Syncer) errorf(format string, args ...any) {
	log.Printf("[share] "+format, args...)
}
```

`internal/library/scan.go`：

```go
package library

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"lumen/internal/agentcfg"
	"lumen/internal/redact"
	"lumen/internal/share"
)

// 扫描本机的 skill 与 MCP，产出要上报的清单（设计文档 §7.2）。

const (
	// maxSkillFile 与 maxSkillTotal 是一个 skill 能被分享的体积上限，与接收端
	// 解包的上限（设计文档 §7.6）一致。超出的 skill 进不了清单。
	maxSkillFile  = 50 << 20
	maxSkillTotal = 100 << 20
)

var errLinkInside = errors.New("skill 目录里有链接，无法分享")

// Scan 扫描 detected 这几个 agent 能看到的 skill 与 MCP。同一份内容经链接或
// 共享目录出现在多个 agent 面前时是一个条目，Agents 列出谁能看到它。
//
// problems 是单个条目的毛病：读不了的 skill 目录、含链接的 skill、解析不了的
// MCP 配置。这些条目被跳过，不影响其余。两个切片总是非 nil 且有序，所以
// CatalogReport.SHA 是确定的。
func Scan(c agentcfg.Config, detected []string) (share.CatalogReport, []string) {
	rep := share.CatalogReport{Skills: []share.CatalogItem{}, MCPs: []share.CatalogItem{}}
	var problems []string
	if len(detected) == 0 {
		return rep, problems
	}
	if err := c.Fill(); err != nil {
		return rep, append(problems, fmt.Sprintf("解析 agent 目录失败：%v", err))
	}
	rep.Skills, problems = scanSkills(c, detected)
	mcps, mcpProblems := scanMCP(c, detected)
	rep.MCPs = mcps
	problems = append(problems, mcpProblems...)
	return rep, problems
}

// scanSkills 列出各 agent 的 skills 目录与共享目录，按真实路径归并。
func scanSkills(c agentcfg.Config, detected []string) ([]share.CatalogItem, []string) {
	var problems []string
	byReal := map[string]*share.CatalogItem{}
	for _, agent := range detected {
		dirs := []string{c.SkillsDir(agent)}
		if agentcfg.ReadsSharedSkills(agent) {
			dirs = append(dirs, c.AgentsDir)
		}
		for _, dir := range dirs {
			entries, err := agentcfg.ListSkillDirs(dir)
			if err != nil {
				problems = append(problems, fmt.Sprintf("列出 %s 失败：%v", dir, err))
				continue
			}
			for _, e := range entries {
				key := pathKey(e.RealDir)
				if item, ok := byReal[key]; ok {
					item.Agents = appendUnique(item.Agents, agent)
					continue
				}
				m, found, err := scanSkill(e.RealDir)
				if err != nil {
					problems = append(problems, fmt.Sprintf("skill %s 没进清单：%v", e.Name, err))
					continue
				}
				if !found {
					continue // 没有 SKILL.md：不是 skill
				}
				byReal[key] = &share.CatalogItem{
					Key:         e.RealDir,
					Name:        filepath.Base(e.RealDir),
					ContentSHA:  m.ContentSHA(),
					Agents:      []string{agent},
					Description: share.ClipDescription(m.Description),
					Size:        m.TotalSize(),
					FileCount:   len(m.Files),
				}
			}
		}
	}
	items := make([]share.CatalogItem, 0, len(byReal))
	for _, item := range byReal {
		items = append(items, *item)
	}
	slices.SortFunc(items, func(a, b share.CatalogItem) int {
		if n := strings.Compare(a.Name, b.Name); n != 0 {
			return n
		}
		return strings.Compare(a.Key, b.Key)
	})
	markNameClashes(items)
	return items, problems
}

// scanSkill 算出一个 skill 目录的内容清单。目录里再有链接就不扫了：接收端解包
// 时拒绝链接条目，这样的包发出去也装不上。
func scanSkill(realDir string) (m share.SkillManifest, found bool, err error) {
	var total int64
	err = filepath.WalkDir(realDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == realDir {
			return nil
		}
		rel, rerr := filepath.Rel(realDir, p)
		if rerr != nil {
			return rerr
		}
		if share.SkillExcluded(filepath.ToSlash(rel)) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return fmt.Errorf("%s：%w", rel, errLinkInside)
		}
		if d.IsDir() {
			return nil
		}
		sum, size, err := fileSHA(p)
		if err != nil {
			return err
		}
		total += size
		if size > maxSkillFile || total > maxSkillTotal {
			return fmt.Errorf("%s：skill 超过体积上限", rel)
		}
		m.Files = append(m.Files, share.SkillFile{
			Path: filepath.ToSlash(rel), SHA256: sum, Size: size, Executable: isExecutable(d),
		})
		return nil
	})
	if errors.Is(err, errLinkInside) {
		return share.SkillManifest{}, false, err
	}
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) && len(m.Files) == 0 {
			return share.SkillManifest{}, false, nil // 目录在扫描途中被删了
		}
		return share.SkillManifest{}, false, err
	}
	data, err := os.ReadFile(filepath.Join(realDir, "SKILL.md"))
	if errors.Is(err, os.ErrNotExist) {
		return share.SkillManifest{}, false, nil // 没有 SKILL.md 的目录不是 skill
	}
	if err != nil {
		return share.SkillManifest{}, false, err
	}
	m.Name, m.Description = share.ParseFrontmatter(data)
	return m, true, nil
}

// scanMCP 读各 agent 的 MCP 配置。每个定义先换成密钥槽再进清单，所以清单里
// 没有任何配置值（设计文档 §7.2）。名字与指纹都相同的定义归并成一个条目。
func scanMCP(c agentcfg.Config, detected []string) ([]share.CatalogItem, []string) {
	var problems []string
	byContent := map[string]*share.CatalogItem{}
	for _, agent := range detected {
		specs, err := c.ReadMCP(agent)
		if err != nil {
			problems = append(problems, fmt.Sprintf("读取 %s 的 MCP 配置失败：%v", agent, err))
			continue
		}
		for _, spec := range specs {
			masked, slots, leftover := share.ExtractSecrets(spec, redact.ContainsSecret)
			sha := masked.ContentSHA()
			key := spec.Name + "\x00" + sha
			if item, ok := byContent[key]; ok {
				item.Agents = appendUnique(item.Agents, agent)
				continue
			}
			command := ""
			if spec.Command != "" {
				command = filepath.Base(spec.Command) // 只报可执行文件名
			}
			byContent[key] = &share.CatalogItem{
				Key:         agent + "/" + spec.Name,
				Name:        spec.Name,
				ContentSHA:  sha,
				Agents:      []string{agent},
				Transport:   spec.Transport,
				Command:     command,
				Secrets:     slots,
				HasLeftover: len(leftover) > 0,
			}
		}
	}
	items := make([]share.CatalogItem, 0, len(byContent))
	for _, item := range byContent {
		items = append(items, *item)
	}
	slices.SortFunc(items, func(a, b share.CatalogItem) int {
		if n := strings.Compare(a.Name, b.Name); n != 0 {
			return n
		}
		return strings.Compare(a.Key, b.Key)
	})
	markNameClashes(items)
	return items, problems
}

// markNameClashes 给同名的条目打上标记：两份不同内容叫同一个名字，装到别的
// 机器上会撞在一起，所以不能发布。
func markNameClashes(items []share.CatalogItem) {
	count := map[string]int{}
	for _, item := range items {
		count[item.Name]++
	}
	for i := range items {
		items[i].NameClash = count[items[i].Name] > 1
	}
}

func fileSHA(path string) (sum string, size int64, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	size, err = io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), size, nil
}

func isExecutable(d fs.DirEntry) bool {
	if runtime.GOOS == "windows" {
		return share.ExecutableByExt(d.Name())
	}
	info, err := d.Info()
	return err == nil && info.Mode().Perm()&0o111 != 0
}

// pathKey 是真实路径的归并键：Windows 不分大小写。
func pathKey(p string) string {
	p = filepath.Clean(p)
	if runtime.GOOS == "windows" {
		return strings.ToLower(p)
	}
	return p
}

func appendUnique(list []string, v string) []string {
	if slices.Contains(list, v) {
		return list
	}
	return append(list, v)
}
```

几条设计上的取舍：

- **上报的指纹只存在进程内。** 重启后第一轮会重新登记并重新上报一次，两者都幂等，所以不必落盘。
- **清单里只有元数据。** 每个 MCP 定义先过 `share.ExtractSecrets` 再进清单；args、url、env 与 header 的值一个都不报。`TestScanMCPMergesAndMasks` 把这条不变量钉住了。
- **skill 目录里再有链接，这个 skill 就不进清单。** 接收端解包时拒绝链接条目，这样的包发出去也装不上。
- **同一个 skill 对同一个 agent 出现两次**（Codex 经自己的目录和共享目录各看到一次）时，`Agents` 里不重复。
- **体积上限**：单文件 50MB、合计 100MB，与接收端解包的上限一致。

- [ ] **Step 4: 跑测试，确认它通过**

Run: `go test ./internal/library -count=1 -v`
Expected: 9 个测试全部 PASS（`TestScanNoAgents`、`TestScanSkillsMergeByRealDir`、`TestScanSkillFingerprintFollowsContent`、`TestScanSkillsProblems`、`TestScanMCPMergesAndMasks`、`TestTickRegistersAndReportsOnce`、`TestTickCatalogSwitch`、`TestTickStopsAtFirstFailure`、`TestTickNoDetectedAgents`）。`TestTickStopsAtFirstFailure` 会往 stderr 打两行 `[share] register device: server: status 500`，那是它故意制造的失败，不是问题。

- [ ] **Step 5: 门禁与提交**

Run: `gofmt -w internal/library && go vet ./... && test -z "$(gofmt -l .)" && go test ./... -count=1`
Expected: 所有包 `ok`。

```bash
git add internal/library
git commit -m "feat(library): scan local skills and MCP servers, report the catalog on a tick" -m "清单只有元数据：MCP 定义先换成密钥槽再进清单。干跑修掉两个真问题：占位符自己会被 redact 的长尾正则当成残留密钥；定义里原本就有的槽被又包了一层、丢了原槽名。"
```

---

### Task 6: 服务端：设备侧与分享侧的端点

设备侧的三个端点只认 `Authorization: Bearer`。网页的会话靠 cookie，永远不会被登记成设备，也不能替设备取指令。现有的 `requireAuth` 只把用户放进上下文，设备端点拿不到当前 token，所以要新增一个中间件。

**Files:**
- Modify: `internal/auth/session.go`
- Modify: `internal/api/middleware.go`
- Modify: `internal/api/server.go`
- Create: `internal/api/share_handlers_test.go`
- Create: `internal/api/share_handlers.go`
- Create: `internal/api/share_e2e_test.go`

- [ ] **Step 1: 写失败的测试**

`internal/api/share_handlers_test.go`：

```go
package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"lumen/internal/db"
	"lumen/internal/share"
)

// 分享功能：设备与清单的端点（设计文档 2026-11-27-lumen-share-design.md §6、§8）。

// jsonRequest 带上认证发一个 JSON 请求，返回状态码与响应体。auth 为空表示不带
// 认证；它可以是 "Bearer <token>"，也可以是 "cookie <token>"。
func jsonRequest(t *testing.T, ts *httptest.Server, method, auth, path string, body any) (int, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, ts.URL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	switch {
	case strings.HasPrefix(auth, "Bearer "):
		req.Header.Set("Authorization", auth)
	case strings.HasPrefix(auth, "cookie "):
		req.AddCookie(&http.Cookie{Name: "lumen_session", Value: strings.TrimPrefix(auth, "cookie ")})
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, out
}

// registerDevice 用 Bearer 登记一台设备，返回设备 ID。
func registerDevice(t *testing.T, ts *httptest.Server, token, name string) string {
	t.Helper()
	code, body := jsonRequest(t, ts, http.MethodPost, "Bearer "+token, "/api/device/register",
		share.DeviceInfo{Name: name, Platform: "windows", Version: "test", Agents: bothAgents(), CatalogEnabled: true})
	if code != 200 {
		t.Fatalf("register: %d %s", code, body)
	}
	var out struct {
		Device share.Device `json:"device"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	return out.Device.ID
}

func bothAgents() []string { return []string{share.AgentClaude, share.AgentCodex} }

func decode[T any](t *testing.T, body []byte) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	return out
}

// 设备端点只认 Bearer：持 cookie 的网页会话得到 401，不会被登记成设备。
func TestDeviceEndpointsRejectCookie(t *testing.T) {
	s, ts := newTestServer(t)
	alice := mustCreateUser(t, s, "alice")
	token := loginAs(t, ts, alice)

	for _, c := range []struct{ method, path string }{
		{http.MethodPost, "/api/device/register"},
		{http.MethodGet, "/api/device/jobs"},
		{http.MethodPut, "/api/device/catalog"},
	} {
		if code, _ := jsonRequest(t, ts, c.method, "cookie "+token, c.path, nil); code != 401 {
			t.Errorf("cookie 访问 %s %s = %d，want 401", c.method, c.path, code)
		}
		if code, _ := jsonRequest(t, ts, c.method, "", c.path, nil); code != 401 {
			t.Errorf("未认证访问 %s %s = %d，want 401", c.method, c.path, code)
		}
	}
	// 网页自己的端点认 cookie。
	if code, _ := jsonRequest(t, ts, http.MethodGet, "cookie "+token, "/api/shares/catalog", nil); code != 200 {
		t.Errorf("cookie 访问 /api/shares/catalog = %d，want 200", code)
	}
}

func TestDeviceRegister(t *testing.T) {
	s, ts := newTestServer(t)
	alice := mustCreateUser(t, s, "alice")

	// 同一个 token 两次登记是同一台设备。
	t1 := loginAs(t, ts, alice)
	first := registerDevice(t, ts, t1, "pc-1")
	if registerDevice(t, ts, t1, "pc-1-renamed") != first {
		t.Error("同一个 token 登记出了两台设备")
	}
	// 同一个用户再来一个 token 是另一台设备。
	if second := registerDevice(t, ts, loginAs(t, ts, alice), "pc-2"); second == first {
		t.Error("不同的 token 应当是不同的设备")
	}

	// 登记信息不合格：400。
	bad := []share.DeviceInfo{
		{Name: "", Platform: "windows"},
		{Name: strings.Repeat("x", 101), Platform: "windows"},
		{Name: "pc", Platform: ""},
		{Name: "pc", Platform: "windows", Agents: []string{"cursor"}},
	}
	for _, in := range bad {
		if code, _ := jsonRequest(t, ts, http.MethodPost, "Bearer "+t1, "/api/device/register", in); code != 400 {
			t.Errorf("登记 %+v = %d，want 400", in, code)
		}
	}
	// 再登记时刷新字段。
	code, body := jsonRequest(t, ts, http.MethodPost, "Bearer "+t1, "/api/device/register",
		share.DeviceInfo{Name: "pc-1-renamed", Platform: "darwin", Version: "2.0", Agents: []string{share.AgentClaude}})
	if code != 200 {
		t.Fatalf("register: %d %s", code, body)
	}
	if dev := decode[struct {
		Device share.Device `json:"device"`
	}](t, body).Device; dev.ID != first || dev.Name != "pc-1-renamed" || dev.Platform != "darwin" ||
		dev.Version != "2.0" || len(dev.Agents) != 1 {
		t.Errorf("再次登记 = %+v", dev)
	}
}

func TestDeviceJobsAndCatalogNeedRegistration(t *testing.T) {
	s, ts := newTestServer(t)
	alice := mustCreateUser(t, s, "alice")
	token := loginAs(t, ts, alice)

	if code, _ := jsonRequest(t, ts, http.MethodGet, "Bearer "+token, "/api/device/jobs", nil); code != 404 {
		t.Errorf("没登记就取指令 = %d，want 404", code)
	}
	if code, _ := jsonRequest(t, ts, http.MethodPut, "Bearer "+token, "/api/device/catalog", share.CatalogReport{}); code != 404 {
		t.Errorf("没登记就上报清单 = %d，want 404", code)
	}

	registerDevice(t, ts, token, "pc-1")
	code, body := jsonRequest(t, ts, http.MethodGet, "Bearer "+token, "/api/device/jobs", nil)
	if code != 200 {
		t.Fatalf("jobs: %d %s", code, body)
	}
	// 这个里程碑里服务端没有指令可发，但三个列表都要是 [] 而不是 null。
	res := decode[share.JobsResponse](t, body)
	if res.Jobs == nil || res.Revoked == nil || res.Updates == nil ||
		len(res.Jobs)+len(res.Revoked)+len(res.Updates) != 0 {
		t.Errorf("jobs 响应 = %+v", res)
	}
}

func TestDeviceCatalogAndShareCatalog(t *testing.T) {
	s, ts := newTestServer(t)
	alice := mustCreateUser(t, s, "alice")
	bob := mustCreateUser(t, s, "bob")
	aliceTok := loginAs(t, ts, alice)
	bobTok := loginAs(t, ts, bob)

	pc1 := registerDevice(t, ts, aliceTok, "pc-1")
	pc2Tok := loginAs(t, ts, alice)
	pc2 := registerDevice(t, ts, pc2Tok, "pc-2")
	pcBob := registerDevice(t, ts, bobTok, "bob-pc")

	report := share.CatalogReport{
		Skills: []share.CatalogItem{
			{Key: "/home/alice/.agents/skills/demo", Name: "demo", ContentSHA: "sha-demo", Agents: bothAgents(),
				Description: "演示", Size: 120, FileCount: 2},
			{Key: "/home/alice/.agents/skills/中文 名", Name: "中文 名", ContentSHA: "sha-bad", Agents: bothAgents()},
		},
		MCPs: []share.CatalogItem{
			{Key: "claude/github", Name: "github", ContentSHA: "sha-github", Agents: []string{"claude"},
				Transport: "stdio", Command: "npx", Secrets: []string{"GITHUB_TOKEN"}},
		},
	}
	// pc1 与 pc2 上有同一个 demo 和同一个 MCP；pc2 上多一个别的 skill。
	if code, body := jsonRequest(t, ts, http.MethodPut, "Bearer "+aliceTok, "/api/device/catalog", report); code != 200 {
		t.Fatalf("put catalog: %d %s", code, body)
	}
	if code, body := jsonRequest(t, ts, http.MethodPut, "Bearer "+pc2Tok, "/api/device/catalog",
		share.CatalogReport{
			Skills: []share.CatalogItem{{Key: "/pc2/demo", Name: "demo", ContentSHA: "sha-demo", Agents: bothAgents()},
				{Key: "/pc2/only-here", Name: "only-here", ContentSHA: "sha-only", Agents: bothAgents()}},
			MCPs: []share.CatalogItem{{Key: "codex/github", Name: "github", ContentSHA: "sha-github", Agents: []string{"codex"}, Transport: "stdio", Command: "npx", Secrets: []string{"GITHUB_TOKEN"}}},
		}); code != 200 {
		t.Fatalf("put catalog pc2: %d %s", code, body)
	}
	if code, body := jsonRequest(t, ts, http.MethodPut, "Bearer "+bobTok, "/api/device/catalog",
		share.CatalogReport{Skills: []share.CatalogItem{{Key: "/bob/secret", Name: "secret", ContentSHA: "sha-bob", Agents: bothAgents()}}}); code != 200 {
		t.Fatalf("put catalog bob: %d %s", code, body)
	}

	view := decode[catalogView](t, mustGet(t, ts, "Bearer "+aliceTok, "/api/shares/catalog"))
	if len(view.Devices) != 2 || len(view.Skills) != 3 || len(view.MCPs) != 1 {
		t.Fatalf("视图 = %+v", view)
	}
	for _, dev := range view.Devices {
		if dev.ID == pcBob {
			t.Error("alice 的清单里出现了 bob 的设备")
		}
	}
	skills := byName(t, view.Skills)
	// 同一个 demo 在两台设备上：一个条目。pc2 报的条目没有描述与大小，用 pc1 的
	// 补上；Devices 按最近在线在前排（pc2 后登记）。
	demo := skills["demo"]
	if !demo.ValidName || demo.NameClash || demo.Description != "演示" || demo.Size != 120 || demo.FileCount != 2 ||
		len(demo.Devices) != 2 || demo.Devices[0].DeviceID != pc2 || demo.Devices[1].DeviceID != pc1 {
		t.Errorf("demo = %+v", demo)
	}
	if bad := skills["中文 名"]; bad.ValidName || len(bad.Devices) != 1 || bad.Devices[0].DeviceID != pc1 {
		t.Errorf("名字不合格的条目 = %+v", bad)
	}
	// MCP 归并成一个，槽名带出来。
	if github := view.MCPs[0]; github.Name != "github" || github.Transport != "stdio" || github.Command != "npx" ||
		len(github.Devices) != 2 || !reflect.DeepEqual(github.Secrets, []string{"GITHUB_TOKEN"}) {
		t.Errorf("github = %+v", github)
	}
	// bob 只看得到自己的。
	bobView := decode[catalogView](t, mustGet(t, ts, "Bearer "+bobTok, "/api/shares/catalog"))
	if len(bobView.Devices) != 1 || bobView.Devices[0].ID != pcBob || len(bobView.Skills) != 1 || bobView.Skills[0].Name != "secret" {
		t.Errorf("bob 的视图 = %+v", bobView)
	}

	// 不合格的清单：400。
	if code, _ := jsonRequest(t, ts, http.MethodPut, "Bearer "+aliceTok, "/api/device/catalog",
		share.CatalogReport{Skills: []share.CatalogItem{{Name: "no-key", ContentSHA: "x"}}}); code != 400 {
		t.Errorf("缺 key 的条目 = %d，want 400", code)
	}

	// 再次上报是整体替换：pc1 的清单清空，剩下的都只在 pc2 上。
	if code, _ := jsonRequest(t, ts, http.MethodPut, "Bearer "+aliceTok, "/api/device/catalog", share.CatalogReport{}); code != 200 {
		t.Fatal("put empty catalog failed")
	}
	view = decode[catalogView](t, mustGet(t, ts, "Bearer "+aliceTok, "/api/shares/catalog"))
	if len(view.Skills) != 2 || len(view.MCPs) != 1 {
		t.Fatalf("整体替换后 = %+v", view)
	}
	for _, e := range append(view.Skills, view.MCPs...) {
		if len(e.Devices) != 1 || e.Devices[0].DeviceID != pc2 {
			t.Errorf("%s 整体替换后还在别的设备上：%+v", e.Name, e.Devices)
		}
	}
}

// byName 把清单变成按名字索引的表，顺带断言没有重名。
func byName(t *testing.T, entries []catalogEntry) map[string]catalogEntry {
	t.Helper()
	out := map[string]catalogEntry{}
	for _, e := range entries {
		if _, dup := out[e.Name]; dup {
			t.Errorf("清单里出现了两个同名的 %+v", e)
		}
		out[e.Name] = e
	}
	return out
}

func TestDeviceSettingsAndOwnership(t *testing.T) {
	s, ts := newTestServer(t)
	alice := mustCreateUser(t, s, "alice")
	bob := mustCreateUser(t, s, "bob")
	aliceTok := loginAs(t, ts, alice)
	bobTok := loginAs(t, ts, bob)

	pc1 := registerDevice(t, ts, aliceTok, "pc-1")
	registerDevice(t, ts, bobTok, "bob-pc")

	devs := decode[struct {
		Devices []db.Device `json:"devices"`
	}](t, mustGet(t, ts, "Bearer "+aliceTok, "/api/devices")).Devices
	if len(devs) != 1 || devs[0].ID != pc1 || devs[0].Name != "pc-1" || devs[0].AutoSyncOwn {
		t.Errorf("设备列表 = %+v", devs)
	}

	// 只带 autoSyncOwn：名字不动。
	code, body := jsonRequest(t, ts, http.MethodPut, "Bearer "+aliceTok, "/api/devices/"+pc1, map[string]any{"autoSyncOwn": true})
	if code != 200 {
		t.Fatalf("update: %d %s", code, body)
	}
	if dev := decode[struct {
		Device share.Device `json:"device"`
	}](t, body).Device; dev.Name != "pc-1" || !dev.AutoSyncOwn {
		t.Errorf("更新后 = %+v", dev)
	}
	if code, _ := jsonRequest(t, ts, http.MethodPut, "Bearer "+aliceTok, "/api/devices/"+pc1, map[string]any{"name": "  "}); code != 400 {
		t.Errorf("空名字 = %d，want 400", code)
	}

	// bob 动不了 alice 的设备，也看不出它在不在：一律 404。
	if code, _ := jsonRequest(t, ts, http.MethodPut, "Bearer "+bobTok, "/api/devices/"+pc1, map[string]any{"name": "hijack"}); code != 404 {
		t.Errorf("别人改我的设备 = %d，want 404", code)
	}
	if code, _ := jsonRequest(t, ts, http.MethodDelete, "Bearer "+bobTok, "/api/devices/"+pc1, nil); code != 404 {
		t.Errorf("别人删我的设备 = %d，want 404", code)
	}
	if dev, _ := s.DB.GetDevice(pc1); dev == nil || dev.Name != "pc-1" {
		t.Errorf("设备被别人改了：%+v", dev)
	}

	if code, _ := jsonRequest(t, ts, http.MethodDelete, "Bearer "+aliceTok, "/api/devices/"+pc1, nil); code != 200 {
		t.Error("删除自己的设备失败")
	}
	if code, _ := jsonRequest(t, ts, http.MethodDelete, "Bearer "+aliceTok, "/api/devices/"+pc1, nil); code != 404 {
		t.Errorf("重复删除 = %d，want 404", code)
	}
	// 设备没了，它的 token 再来取指令就是"没登记"。
	if code, _ := jsonRequest(t, ts, http.MethodGet, "Bearer "+aliceTok, "/api/device/jobs", nil); code != 404 {
		t.Errorf("删除后取指令 = %d，want 404", code)
	}
}

func mustGet(t *testing.T, ts *httptest.Server, auth, path string) []byte {
	t.Helper()
	code, body := jsonRequest(t, ts, http.MethodGet, auth, path, nil)
	if code != 200 {
		t.Fatalf("GET %s: %d %s", path, code, body)
	}
	return body
}
```

- [ ] **Step 2: 跑测试，确认它失败**

Run: `go test ./internal/api -count=1`
Expected: FAIL，编译错误，输出里有 `undefined: catalogView`。

- [ ] **Step 3: 让 token 哈希只有一份实现**

`internal/auth/session.go` 换成下面这样。设备按 token 的哈希定位，算法必须与 `CreateSession`、`ValidateSession` 用的是同一份：

```go
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	"lumen/internal/db"
)

var ErrInvalidSession = errors.New("auth: invalid or expired session")

const sessionDuration = 30 * 24 * time.Hour

// TokenHash 是 token 在 sessions 表里的形态：sha256 的十六进制。设备的
// session_hash 也用它，所以算法只在这里有一份。
func TokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func CreateSession(d *db.DB, userID string, ttl time.Duration) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := hex.EncodeToString(raw)
	now := time.Now()
	_, err := d.Exec(`INSERT INTO sessions (token_hash, user_id, expires_at, created_at)
		VALUES (?,?,?,?)`,
		TokenHash(token), userID, now.Add(ttl).UnixMilli(), now.UnixMilli())
	return token, err
}

// ValidateSession 校验 token 并滑动续期，返回用户。
func ValidateSession(d *db.DB, token string) (*db.User, error) {
	hash := TokenHash(token)
	var uid string
	var exp int64
	err := d.QueryRow(`SELECT user_id, expires_at FROM sessions WHERE token_hash=?`, hash).
		Scan(&uid, &exp)
	if err != nil {
		return nil, ErrInvalidSession
	}
	if exp < time.Now().UnixMilli() {
		return nil, ErrInvalidSession
	}
	d.Exec(`UPDATE sessions SET expires_at=? WHERE token_hash=?`,
		time.Now().Add(sessionDuration).UnixMilli(), hash)
	return d.GetUser(uid)
}
```

- [ ] **Step 4: 加中间件**

`internal/api/middleware.go` 换成下面这样。新增的是 `sessionHashKey`、`requireBearer` 与 `SessionHashFrom`，其余原样：

```go
package api

import (
	"context"
	"net/http"
	"strings"

	"lumen/internal/auth"
	"lumen/internal/db"
)

type ctxKey int

const (
	userKey ctxKey = 1
	// sessionHashKey 存当前 Bearer token 的哈希（auth.TokenHash）；设备按它定位。
	sessionHashKey ctxKey = 2
)

// requireAuth 从 Bearer 头或 lumen_session cookie 取 token 校验会话。
func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := bearerToken(r)
		if token == "" {
			if c, err := r.Cookie("lumen_session"); err == nil {
				token = c.Value
			}
		}
		if token == "" {
			writeErr(w, 401, "unauthorized")
			return
		}
		user, err := auth.ValidateSession(s.DB, token)
		if err != nil {
			writeErr(w, 401, "unauthorized")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userKey, user)))
	})
}

func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if strings.HasPrefix(h, "Bearer ") {
		return strings.TrimPrefix(h, "Bearer ")
	}
	return ""
}

// UserFrom 取 requireAuth 注入的当前用户。
func UserFrom(r *http.Request) *db.User {
	return r.Context().Value(userKey).(*db.User)
}

// requireAdmin 需在 requireAuth 之后挂载（依赖注入的 user）。
func (s *Server) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if UserFrom(r).Role != "admin" {
			writeErr(w, 403, "forbidden")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// requireBearer 是设备端点的门（设计文档 2026-11-27-lumen-share-design.md §6）：
// 只认 Authorization: Bearer，不认 cookie。网页的会话靠 cookie，永远不会被登记
// 成设备，也不能替设备取指令。需在 requireAuth 之后挂载。
func (s *Server) requireBearer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := bearerToken(r)
		if token == "" {
			writeErr(w, 401, "unauthorized")
			return
		}
		ctx := context.WithValue(r.Context(), sessionHashKey, auth.TokenHash(token))
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// SessionHashFrom 取 requireBearer 注入的 token 哈希。
func SessionHashFrom(r *http.Request) string {
	return r.Context().Value(sessionHashKey).(string)
}
```

- [ ] **Step 5: 加 handler**

`internal/api/share_handlers.go`：

```go
package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"

	"lumen/internal/db"
	"lumen/internal/share"
)

// 设备与清单的端点（设计文档 2026-11-27-lumen-share-design.md §8）。
// 发布、安装、卸载的端点在后面的里程碑里加。

// 清单的规模上限：一个用户能登记的条目数、名字的长度。
const (
	maxCatalogItems = 2000
	maxDeviceName   = 100
)

// handleDeviceRegister 登记或更新设备（POST /api/device/register，只认 Bearer）。
// 设备按当前 token 的哈希定位：一个 token 永远对应一台设备。
func (s *Server) handleDeviceRegister(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var in share.DeviceInfo
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || !validDeviceInfo(in) {
		writeErr(w, 400, "bad_request")
		return
	}
	dev, err := s.DB.UpsertDevice(UserFrom(r).ID, SessionHashFrom(r), db.DeviceUpsert{
		Name:           in.Name,
		Platform:       in.Platform,
		Version:        in.Version,
		Agents:         in.Agents,
		CatalogEnabled: in.CatalogEnabled,
	})
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"device": dev})
}

// validDeviceInfo 校验登记信息：名字与平台非空且不太长，agent 只能是受支持的。
func validDeviceInfo(in share.DeviceInfo) bool {
	if strings.TrimSpace(in.Name) == "" || len(in.Name) > maxDeviceName ||
		in.Platform == "" || len(in.Platform) > 32 {
		return false
	}
	for _, a := range in.Agents {
		if !slices.Contains(share.SupportedAgents, a) {
			return false
		}
	}
	return true
}

// handleDeviceJobs 取指令（GET /api/device/jobs，只认 Bearer）。设备与清单这个
// 里程碑里服务端还没有指令可发，响应的三个列表都是空的；取指令只是刷新设备的
// 最近在线时间。
func (s *Server) handleDeviceJobs(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.registeredDevice(w, r)
	if !ok {
		return
	}
	if err := s.DB.TouchDevice(dev.ID); err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, share.JobsResponse{
		Jobs:    []share.Job{},
		Revoked: []share.ShareRef{},
		Updates: []share.UpdateRef{},
	})
}

// handleDeviceCatalog 整体替换设备的清单（PUT /api/device/catalog，只认 Bearer）。
func (s *Server) handleDeviceCatalog(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.registeredDevice(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var rep share.CatalogReport
	if err := json.NewDecoder(r.Body).Decode(&rep); err != nil ||
		len(rep.Skills)+len(rep.MCPs) > maxCatalogItems {
		writeErr(w, 400, "bad_request")
		return
	}
	rows := make([]db.CatalogRow, 0, len(rep.Skills)+len(rep.MCPs))
	for _, group := range []struct {
		kind  string
		items []share.CatalogItem
	}{{share.KindSkill, rep.Skills}, {share.KindMCP, rep.MCPs}} {
		for _, item := range group.items {
			meta, err := json.Marshal(item)
			if err != nil || item.Key == "" || item.Name == "" {
				writeErr(w, 400, "bad_request")
				return
			}
			rows = append(rows, db.CatalogRow{
				Kind: group.kind, ItemKey: item.Key, Name: item.Name,
				ContentSHA: item.ContentSHA, Meta: string(meta),
			})
		}
	}
	if err := s.DB.ReplaceCatalog(dev.ID, rows); err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// registeredDevice 取当前 token 对应的设备；没登记过返回 false 并写好响应。
// 客户端总是先登记再来，走到这里的是顺序错了的请求。
func (s *Server) registeredDevice(w http.ResponseWriter, r *http.Request) (*db.Device, bool) {
	dev, err := s.DB.DeviceBySession(SessionHashFrom(r))
	if errors.Is(err, db.ErrNotFound) {
		writeErr(w, 404, "device_not_registered")
		return nil, false
	}
	if err != nil {
		writeErr(w, 500, "internal")
		return nil, false
	}
	return dev, true
}

// catalogDeviceRef 是清单条目在一台设备上的位置：发布时据此告诉那台设备读哪里。
type catalogDeviceRef struct {
	DeviceID string `json:"deviceId"`
	ItemKey  string `json:"itemKey"`
}

// catalogEntry 是归并之后的一个清单条目。
type catalogEntry struct {
	Name        string             `json:"name"`
	ContentSHA  string             `json:"contentSha"`
	ValidName   bool               `json:"validName"` // 名字能否用于分享
	NameClash   bool               `json:"nameClash"` // 某台设备上另有同名而不同内容的条目
	Description string             `json:"description,omitempty"`
	Size        int64              `json:"size,omitempty"`
	FileCount   int                `json:"fileCount,omitempty"`
	Transport   string             `json:"transport,omitempty"`
	Command     string             `json:"command,omitempty"`
	Secrets     []string           `json:"secrets,omitempty"`
	HasLeftover bool               `json:"hasLeftover,omitempty"`
	Devices     []catalogDeviceRef `json:"devices"` // 同一份内容在哪几台设备上
}

// catalogView 是"我的清单"：我的设备，加上它们上报的 skill 与 MCP。
type catalogView struct {
	Devices []db.Device    `json:"devices"`
	Skills  []catalogEntry `json:"skills"`
	MCPs    []catalogEntry `json:"mcps"`
}

// handleShareCatalog 返回"我的清单"（GET /api/shares/catalog）：当前用户的设备与
// 清单，跨设备归并——种类、名字、指纹都相同的条目只有一个，Devices 列出它在
// 哪几台设备上。只看得到自己的设备。
func (s *Server) handleShareCatalog(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	devices, err := s.DB.ListDevices(user.ID)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	entries, err := s.DB.ListCatalogForUser(user.ID)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	view := catalogView{Devices: devices, Skills: []catalogEntry{}, MCPs: []catalogEntry{}}
	order := make(map[string]int, len(devices)) // 设备在列表里的位置：最近在线的在前
	for i, d := range devices {
		order[d.ID] = i
	}
	index := map[string]int{} // 内容键 → 在 Skills 或 MCPs 里的下标
	for _, e := range entries {
		var item share.CatalogItem
		if err := json.Unmarshal([]byte(e.Meta), &item); err != nil {
			writeErr(w, 500, "internal")
			return
		}
		list := &view.Skills
		if e.Kind == share.KindMCP {
			list = &view.MCPs
		}
		key := e.Kind + "\x00" + e.ContentSHA + "\x00" + e.Name
		i, ok := index[key]
		if !ok {
			i = len(*list)
			index[key] = i
			*list = append(*list, catalogEntry{
				Name:       e.Name,
				ContentSHA: e.ContentSHA,
				ValidName:  share.ValidName(e.Name),
			})
		}
		entry := &(*list)[i]
		// 同一份内容的元数据在任何设备上都相同；万一哪台报得不全，用别的设备补上。
		// 设备的先后取决于 ID，所以不能只认第一台。
		if entry.Description == "" {
			entry.Description = item.Description
		}
		if entry.Size == 0 {
			entry.Size = item.Size
		}
		if entry.FileCount == 0 {
			entry.FileCount = item.FileCount
		}
		if entry.Transport == "" {
			entry.Transport = item.Transport
		}
		if entry.Command == "" {
			entry.Command = item.Command
		}
		if len(entry.Secrets) == 0 {
			entry.Secrets = item.Secrets
		}
		entry.HasLeftover = entry.HasLeftover || item.HasLeftover
		entry.NameClash = entry.NameClash || item.NameClash
		entry.Devices = append(entry.Devices, catalogDeviceRef{DeviceID: e.DeviceID, ItemKey: e.ItemKey})
	}
	// 设备按"最近在线的在前"排：发布时默认取第一台。
	for _, list := range [][]catalogEntry{view.Skills, view.MCPs} {
		for i := range list {
			slices.SortFunc(list[i].Devices, func(a, b catalogDeviceRef) int {
				return order[a.DeviceID] - order[b.DeviceID]
			})
		}
	}
	writeJSON(w, 200, view)
}

// handleListMyDevices 列出我的设备（GET /api/devices），最近在线的在前。
func (s *Server) handleListMyDevices(w http.ResponseWriter, r *http.Request) {
	devices, err := s.DB.ListDevices(UserFrom(r).ID)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"devices": devices})
}

// handleUpdateDevice 改设备的名字或自动同步开关（PUT /api/devices/{id}）。
// 请求体里没带的字段不动。
func (s *Server) handleUpdateDevice(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.ownedDevice(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var in struct {
		Name        *string `json:"name"`
		AutoSyncOwn *bool   `json:"autoSyncOwn"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, 400, "bad_request")
		return
	}
	if in.Name != nil && (strings.TrimSpace(*in.Name) == "" || len(*in.Name) > maxDeviceName) {
		writeErr(w, 400, "bad_request")
		return
	}
	updated, err := s.DB.UpdateDevice(dev.ID, in.Name, in.AutoSyncOwn)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"device": updated})
}

// handleDeleteDevice 移除设备（DELETE /api/devices/{id}）。清单、安装状态与
// 指令随外键级联删除；那台机器上已经装好的东西不受影响。
func (s *Server) handleDeleteDevice(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.ownedDevice(w, r)
	if !ok {
		return
	}
	if err := s.DB.DeleteDevice(dev.ID); err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// ownedDevice 取当前用户名下的设备。别人的设备与不存在的设备都返回 404，
// 不泄露存在性。
func (s *Server) ownedDevice(w http.ResponseWriter, r *http.Request) (*db.Device, bool) {
	dev, err := s.DB.GetDevice(chi.URLParam(r, "id"))
	if errors.Is(err, db.ErrNotFound) || (err == nil && dev.UserID != UserFrom(r).ID) {
		writeErr(w, 404, "not_found")
		return nil, false
	}
	if err != nil {
		writeErr(w, 500, "internal")
		return nil, false
	}
	return dev, true
}
```

**干跑时修掉的真问题：** 同一份内容出现在两台设备上时，归并最初取的是「先遍历到的那台」的元数据。而设备的先后取决于随机生成的 ID，哪台报得不全，描述就丢了。现在各台互相补全，设备列表按最近在线在前排（发布时默认取第一台）。

- [ ] **Step 6: 注册路由**

`internal/api/server.go` 换成下面这样。新增的是 `commit-track` 之后的那一段：

```go
// Package api 组装 chi 路由、认证中间件与业务 handlers。
package api

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"lumen/internal/db"
)

// Server 是 API 层的唯一组装点。Rust…不，Go 版铁律：DB 是权威状态，handler 无本地缓存。
type Server struct {
	DB      *db.DB
	Secret  string
	BlobDir string
	router  chi.Router
}

func New(d *db.DB, secret string) *Server {
	s := &Server{DB: d, Secret: secret}
	s.router = chi.NewRouter()
	s.router.Use(middleware.RequestID, middleware.Recoverer, middleware.Logger)
	s.router.Use(securityHeaders)
	s.router.Route("/api", func(r chi.Router) {
		r.Post("/auth/password/login", s.handlePasswordLogin)
		r.Post("/auth/logout", s.handleLogout)
		r.Post("/device/code", s.handleDeviceCode)
		r.Post("/device/token", s.handleDeviceToken)
		r.Group(func(prot chi.Router) {
			prot.Use(s.requireAuth)
			prot.Get("/me", s.handleMe)
			prot.Post("/device/approve", s.handleDeviceApprove)
			prot.Post("/device/deny", s.handleDeviceDeny)
			prot.Get("/repos", s.handleListRepos)
			prot.Get("/transcripts", s.handleListTranscripts)
			prot.Get("/transcripts/{id}", s.handleGetTranscript)
			prot.Get("/stats/overview", s.handleStatsOverview)
			prot.Get("/blobs/{sha}", s.handleBlobServe)
			prot.Head("/blobs/{sha}", s.handleBlobServe)
			prot.Post("/ingest", s.handleIngest)
			prot.Post("/commit-track", s.handleCommitTrack)

			// Skill / MCP 分享（设计文档 2026-11-27-lumen-share-design.md §8）。
			prot.Get("/shares/catalog", s.handleShareCatalog)
			prot.Get("/devices", s.handleListMyDevices)
			prot.Put("/devices/{id}", s.handleUpdateDevice)
			prot.Delete("/devices/{id}", s.handleDeleteDevice)
			prot.Group(func(dev chi.Router) {
				dev.Use(s.requireBearer) // 设备端点只认 Bearer，网页的 cookie 不行
				dev.Post("/device/register", s.handleDeviceRegister)
				dev.Get("/device/jobs", s.handleDeviceJobs)
				dev.Put("/device/catalog", s.handleDeviceCatalog)
			})
			prot.Group(func(admin chi.Router) {
				admin.Use(s.requireAdmin)
				admin.Get("/admin/users", s.handleAdminListUsers)
				admin.Post("/admin/users", s.handleAdminCreateUser)
				admin.Put("/admin/users/{id}/role", s.handleAdminSetRole)
				admin.Delete("/admin/transcripts/{id}", s.handleAdminDeleteTranscript)
				admin.Get("/admin/acl", s.handleAdminGetACL)
				admin.Put("/admin/acl", s.handleAdminPutACL)
				admin.Post("/admin/users/{id}/reset-password", s.handleAdminResetPassword)
				admin.Delete("/admin/users/{id}", s.handleAdminDeleteUser)
			})
		})
	})
	return s
}

// Router 返回组装好的根路由（chi.Router 实现 http.Handler）。
// 返回具体类型以便 main 调 RegisterStatic 挂载静态资源。
func (s *Server) Router() chi.Router { return s.router }

// securityHeaders 全局安全响应头：X-Content-Type-Options: nosniff 阻断 MIME 嗅探
// （blob 内容按存储的 media_type 回源，nosniff 是其内联渲染防线的一环）。
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		next.ServeHTTP(w, r)
	})
}
```

- [ ] **Step 7: 跑测试，确认它通过**

Run: `go test ./internal/api -count=1 -v`
Expected: 原有的测试加上 `TestDeviceEndpointsRejectCookie`、`TestDeviceRegister`、`TestDeviceJobsAndCatalogNeedRegistration`、`TestDeviceCatalogAndShareCatalog`、`TestDeviceSettingsAndOwnership`，全部 PASS。

- [ ] **Step 8: 加端到端测试**

到此为止，两端的测试各自用的是假的对面：客户端测试用假服务端，服务端测试用假客户端。「两端共享一份 schema」只有让真实的客户端循环对着真实的 handler 跑一遍才算验证过。

`internal/api/share_e2e_test.go`：

```go
package api

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"lumen/internal/agentcfg"
	"lumen/internal/library"
)

// 端到端：真实的客户端分享循环对着真实的服务端 handler 跑。
// 两端各自的单测都用假的对面，这里验证的是 wire 类型真的对得上（设计文档 §12）。
func TestShareLoopAgainstServer(t *testing.T) {
	s, ts := newTestServer(t)
	alice := mustCreateUser(t, s, "alice")
	token := loginAs(t, ts, alice)

	// 客户端：家目录与配置目录都指到临时目录，不读真实的 ~/.claude 与 ~/.codex。
	home := t.TempDir()
	t.Setenv("USERPROFILE", home) // os.UserHomeDir 在 Windows 上读它
	t.Setenv("HOME", home)
	t.Setenv("LUMEN_CONFIG_DIR", t.TempDir())
	agents := agentcfg.Config{}
	if err := agents.Fill(); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{agents.ClaudeDir, agents.CodexDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	skillDir := filepath.Join(agents.AgentsDir, "demo")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\ndescription: 端到端用的 skill\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	const key = "ghp_" + "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" // 符合真实令牌的形态
	claudeJSON := `{"oauthAccount":{"accountUuid":"private-account-uuid"},"mcpServers":{"github":{"type":"stdio",` +
		`"command":"npx","args":["-y","server-github"],"env":{"GITHUB_TOKEN":"` + key + `"}}}}`
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(claudeJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	// 记下设备发来的每个请求。
	calls := map[string]int{}
	inner := ts.Config.Handler
	ts.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls[r.Method+" "+r.URL.Path]++
		inner.ServeHTTP(w, r)
	})
	cfg := library.Config{ServerURL: ts.URL, Token: token, Agents: agents, Quiet: true}

	library.New(cfg).Tick(context.Background())

	// 设备登记上了，带着检测到的两个 agent。
	devices := decode[struct {
		Devices []shareDevice `json:"devices"`
	}](t, mustGet(t, ts, "Bearer "+token, "/api/devices")).Devices
	if len(devices) != 1 || devices[0].Name == "" || devices[0].Platform == "" ||
		!reflect.DeepEqual(devices[0].Agents, bothAgents()) || !devices[0].CatalogEnabled {
		t.Fatalf("设备 = %+v", devices)
	}
	devID := devices[0].ID

	// 清单里的 skill 与 MCP 都来自真实文件。
	view := decode[catalogView](t, mustGet(t, ts, "Bearer "+token, "/api/shares/catalog"))
	demo := byName(t, view.Skills)["demo"]
	if demo.Description != "端到端用的 skill" || demo.FileCount != 1 || !demo.ValidName ||
		len(demo.Devices) != 1 || demo.Devices[0].DeviceID != devID ||
		!strings.HasSuffix(filepath.ToSlash(demo.Devices[0].ItemKey), "/demo") {
		t.Errorf("demo = %+v", demo)
	}
	if len(view.MCPs) != 1 {
		t.Fatalf("mcp = %+v", view.MCPs)
	}
	if github := view.MCPs[0]; github.Name != "github" || github.Command != "npx" || github.Transport != "stdio" ||
		!reflect.DeepEqual(github.Secrets, []string{"GITHUB_TOKEN"}) || github.Devices[0].ItemKey != "claude/github" {
		t.Errorf("github = %+v", github)
	}

	// 不变量（设计文档 §10.3）：服务端收到并存下的清单里没有密钥值、登录账号、args。
	var meta string
	if err := s.DB.QueryRow(`SELECT meta FROM device_catalog WHERE name='github'`).Scan(&meta); err != nil {
		t.Fatal(err)
	}
	var item map[string]any
	if err := json.Unmarshal([]byte(meta), &item); err != nil {
		t.Fatal(err)
	}
	for _, absent := range []string{"args", "url", "env", "headers"} {
		if _, ok := item[absent]; ok {
			t.Errorf("清单条目里不该有 %q：%s", absent, meta)
		}
	}
	for _, leak := range []string{key, "private-account-uuid", "server-github"} {
		if strings.Contains(meta, leak) {
			t.Errorf("服务端存下的清单里带出了 %q", leak)
		}
	}

	// 同一个进程的第二轮：设备已登记、清单没变，不再登记也不再上报；指令照常取。
	syncer := library.New(cfg)
	syncer.Tick(context.Background())
	syncer.Tick(context.Background())
	// 只看设备端点：calls 里还有测试自己发的 /api/devices 与 /api/shares/catalog。
	for path, want := range map[string]int{
		"POST /api/device/register": 2, // 最开始那个进程一次，这里一次
		"PUT /api/device/catalog":   2,
		"GET /api/device/jobs":      3, // 每轮都取
	} {
		if calls[path] != want {
			t.Errorf("设备的 %s 请求 = %d, want %d（全部请求：%v）", path, calls[path], want, calls)
		}
	}

	// 重启之后指纹不在了，会重新登记并重新上报一次；两者都幂等，库里不会多出来。
	library.New(cfg).Tick(context.Background())
	for table, want := range map[string]int{"devices": 1, "device_catalog": 2} {
		var n int
		if err := s.DB.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil || n != want {
			t.Errorf("%s 有 %d 行（%v），want %d", table, n, err, want)
		}
	}
}

// shareDevice 只取端到端测试要断言的字段（与 db.Device、share.Device 同形）。
type shareDevice struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Platform       string   `json:"platform"`
	Agents         []string `json:"agents"`
	CatalogEnabled bool     `json:"catalogEnabled"`
}
```

Run: `go test ./internal/api -count=1 -run TestShareLoopAgainstServer -v`
Expected: PASS。

- [ ] **Step 9: 门禁与提交**

Run: `gofmt -w internal/auth internal/api && go vet ./... && test -z "$(gofmt -l .)" && go test ./... -count=1`
Expected: 所有包 `ok`。

```bash
git add internal/auth/session.go internal/api/middleware.go internal/api/server.go internal/api/share_handlers.go internal/api/share_handlers_test.go internal/api/share_e2e_test.go
git commit -m "feat(api): device registration, catalog and my-devices endpoints" -m "设备端点只认 Bearer：新增 requireBearer，把 token 的哈希放进上下文，设备按它定位。auth.TokenHash 成为哈希算法的单一来源。端到端测试让真实的客户端分享循环对着真实的 handler 跑一轮。"
```

---

### Task 7: 接入 watcher，加 `lumen share on|off`

分享循环通过一个函数字段注入 watcher，`watcher` 包不认识 `library` 包。`--once` 是调试用的一次性采集，不启动分享循环。

**Files:**
- Modify: `internal/watcher/watch.go`
- Create: `internal/watcher/share_loop_test.go`
- Modify: `cmd/lumen/cmd_watch.go`
- Create: `cmd/lumen/cmd_share.go`
- Modify: `cmd/lumen/main.go`

- [ ] **Step 1: 写失败的测试**

`internal/watcher/share_loop_test.go`。第二个测试把「两个循环互不相干」的结构钉住，对应设计文档 §12 的「采集隔离」：

```go
package watcher

import (
	"context"
	"testing"
	"time"
)

// 分享循环只在注入了、且不是 --once 的时候启动。
func TestStartShareLoop(t *testing.T) {
	started := make(chan struct{}, 1)
	loop := func(context.Context) { started <- struct{}{} }

	startShareLoop(context.Background(), Config{})
	startShareLoop(context.Background(), Config{Once: true, ShareLoop: loop})
	select {
	case <-started:
		t.Fatal("没注入或 --once 时不该启动")
	case <-time.After(50 * time.Millisecond):
	}

	startShareLoop(context.Background(), Config{ShareLoop: loop})
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("没有启动分享循环")
	}
}

// 分享循环与采集是两个互不相干的循环：前者启动与否、出了什么事，采集这一轮的
// 失败数都不受影响（设计文档 §7.1、§12「采集隔离」）。两个循环不共享任何进程内
// 状态，分享循环也不调用 runPass，这条测试把这个结构钉住。
func TestShareLoopDoesNotTouchCapture(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startShareLoop(ctx, Config{ShareLoop: func(context.Context) {}}) // 起了一个立刻就结束的

	// 采集这一轮：三个来源都指向空目录，没有文件可处理，也不会发网络请求。
	cfg := Config{
		ServerURL: "http://127.0.0.1:1", Token: "tok", Quiet: true,
		CodexDir: t.TempDir(), ClaudeDir: t.TempDir(), ZcodeDir: t.TempDir(),
	}
	store := openTestStore(t)
	states := make(map[string]FileState)
	denied := make(map[string]bool)
	srcErr := ""
	if n := runPass(ctx, cfg, store, states, denied, &srcErr); n != 0 {
		t.Errorf("采集这一轮的失败数 = %d, want 0", n)
	}
}
```

Run: `go test ./internal/watcher -count=1`
Expected: FAIL，编译错误，输出里有 `undefined: startShareLoop`。

- [ ] **Step 2: 改 watcher**

`internal/watcher/watch.go` 三处。`Config` 结构体换成下面这样，多了一个 `ShareLoop`：

```go
type Config struct {
	ServerURL string
	Token     string
	CodexDir  string // ~/.codex；空则按家目录推导
	ClaudeDir string // ~/.claude；空则按家目录推导
	ZcodeDir  string // ~/.zcode；空则按家目录推导
	Interval  time.Duration
	Once      bool // 三轮快速扫描后退出
	Backfill  bool // 全量发现（忽略每来源 limit）
	Quiet     bool // 静默进度输出（后台自启模式；错误仍输出到 stderr）

	// ShareLoop 是 skill / MCP 的分享循环，由 CLI 层注入（library.Run）。nil 表示
	// 不跑。watcher 不认识 library 包，两个包互不依赖。
	ShareLoop func(ctx context.Context)
}
```

在 `openStateStore` 之后、主循环之前，`cfg.logf("watching codex=...")` 那一行下面加一行调用：

```go
		cfg.CodexDir, cfg.ClaudeDir, cfg.ZcodeDir, cfg.ServerURL, cfg.Interval, cfg.Once, cfg.Backfill)
	startShareLoop(ctx, cfg)
```

在 `runPass` 之前加入这个函数：

```go
// startShareLoop 在需要时启动分享循环。它跑在独立的 goroutine 里，只走 SQL 与
// 网络，不碰采集的进程内状态；失败只写日志，采集不受它影响（设计文档
// 2026-11-27-lumen-share-design.md §7.1）。--once 是调试用的一次性采集，不启动。
func startShareLoop(ctx context.Context, cfg Config) {
	if cfg.ShareLoop != nil && !cfg.Once {
		go cfg.ShareLoop(ctx)
	}
}
```

Run: `go test ./internal/watcher -count=1`
Expected: `ok`。

- [ ] **Step 3: CLI 注入分享循环**

`cmd/lumen/cmd_watch.go` 换成下面这样：

```go
package main

import (
	"context"
	"errors"
	"flag"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"lumen/internal/agentcfg"
	"lumen/internal/client"
	"lumen/internal/library"
	"lumen/internal/watcher"
)

// cmdWatch 实现 lumen watch：从本地登录态构建 Config 并进入 watcher 主循环。
func cmdWatch(args []string) error {
	fs := flag.NewFlagSet("watch", flag.ContinueOnError)
	once := fs.Bool("once", false, "三轮快速扫描后退出（调试用）")
	backfill := fs.Bool("backfill", false, "全量回填（忽略每来源 200 个文件的截断）")
	interval := fs.Duration("interval", 10*time.Second, "轮询间隔")
	quiet := fs.Bool("quiet", false, "静默模式（仅输出错误，适合后台自启）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("watch 不接受位置参数")
	}

	host, token, err := client.LoadAuth()
	if err != nil {
		return errors.New("尚未登录，无法启动采集：请先运行 lumen login <服务器地址>（调试/CI 可改用 LUMEN_TOKEN 环境变量）")
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return errors.New("无法定位家目录：" + err.Error())
	}

	cfg := watcher.Config{
		ServerURL: host,
		Token:     token,
		CodexDir:  filepath.Join(home, ".codex"),
		ClaudeDir: filepath.Join(home, ".claude"),
		ZcodeDir:  filepath.Join(home, ".zcode"),
		Interval:  *interval,
		Once:      *once,
		Backfill:  *backfill,
		Quiet:     *quiet,
	}

	// 分享循环（skill / MCP 的清单上报与取指令）跟着 watcher 一起跑；两家的目录
	// 与采集用的是同几个。
	agents := agentcfg.Config{ClaudeDir: cfg.ClaudeDir, CodexDir: cfg.CodexDir}
	if err := agents.Fill(); err != nil {
		return errors.New("无法定位家目录：" + err.Error())
	}
	lib := library.Config{ServerURL: host, Token: token, Agents: agents, Quiet: *quiet}
	cfg.ShareLoop = func(ctx context.Context) { library.Run(ctx, lib) }

	// Ctrl-C / 终止信号 → 干净退出（释放单例锁与状态库）
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return watcher.Run(ctx, cfg)
}
```

- [ ] **Step 4: 加 `lumen share` 子命令**

`cmd/lumen/cmd_share.go`：

```go
package main

import (
	"errors"
	"fmt"

	"lumen/internal/client"
)

// cmdShare 实现 lumen share on|off：打开或关闭 skill 与 MCP 清单的上报。
// 纯本地操作，写 settings.json；不碰服务端上已经上报的清单。
func cmdShare(args []string) error {
	if len(args) != 1 || (args[0] != "on" && args[0] != "off") {
		return errors.New("用法：lumen share on|off（打开或关闭 skill 与 MCP 清单的上报）")
	}
	settings, err := client.LoadSettings()
	if err != nil {
		return err
	}
	if err := settings.SetCatalog(args[0] == "on"); err != nil {
		return err
	}
	if args[0] == "on" {
		fmt.Println("已打开 skill 与 MCP 清单的上报。")
		fmt.Println("上报的只有名字、描述、指纹这类元数据；配置值要等你开启某一项的分享之后才上传。")
	} else {
		fmt.Println("已关闭 skill 与 MCP 清单的上报。服务端上已经上报的清单会保留。")
	}
	if watcherRunning() {
		fmt.Println("watcher 下一轮（一分钟内）生效。")
	} else {
		fmt.Println("watcher 未运行；下次启动 watcher 时生效。")
	}
	return nil
}
```

`cmd/lumen/main.go` 改三处。`commands` 表加一行：

```go
var commands = map[string]func([]string) error{
	"login":   cmdLogin,
	"status":  cmdStatus,
	"watch":   cmdWatch,
	"install": cmdInstall,
	"upload":  cmdUpload,
	"allow":   cmdAllow,
	"deny":    cmdDeny,
	"share":   cmdShare,
}
```

「未知命令」那行的用法串里加上 `|share`：

```go
		fmt.Fprintf(os.Stderr, "未知命令 %q\n\n用法：lumen <login|status|watch|install|upload|allow|deny|share>\n", args[0])
```

帮助列表的「allow / deny」那行下面加一行：

```go
		fmt.Fprintln(os.Stderr, "  share on|off   打开/关闭 skill 与 MCP 清单的上报")
```

- [ ] **Step 5: 门禁与提交**

Run: `gofmt -w internal/watcher cmd && go vet ./... && test -z "$(gofmt -l .)" && go test ./... -count=1 && go build ./...`
Expected: 所有包 `ok`。

```bash
git add internal/watcher/watch.go internal/watcher/share_loop_test.go cmd/lumen/cmd_watch.go cmd/lumen/main.go cmd/lumen/cmd_share.go
git commit -m "feat(watcher): run the share loop alongside capture; lumen share on|off" -m "分享循环通过 Config.ShareLoop 注入，watcher 不认识 library 包，两个包互不依赖；--once 不启动。"
```

---

### Task 8: 网页：分享页的「我的清单」与「我的设备」

仓库没有前端测试，这一任务的验证是 `tsc --noEmit` 加构建。按 YAGNI，这一页现在只有设计文档 §9 里这个里程碑成立的两块。分享列表、草稿确认、安装随 S2 与 S3 加；「自动保持一致」的开关随 S4 的行为一起做，行为还不存在时放一个开关只会误导。

**Files:**
- Modify: `web/src/types.ts`
- Create: `web/src/pages/Shares.tsx`
- Modify: `web/src/main.tsx`
- Modify: `web/src/pages/List.tsx`

- [ ] **Step 1: 加类型**

在 `web/src/types.ts` 的末尾（`AclMatrix` 之后）追加：

```ts
// ---- 分享：设备与清单（internal/share/wire.go、internal/api/share_handlers.go）----

// 设备：一个 lumen 客户端的 token 对应一台（GET /api/devices、catalogView.devices）
export interface Device {
  id: string;
  name: string;
  platform: string;
  version: string;
  agents: string[]; // 检测到的受支持 agent：claude | codex
  catalogEnabled: boolean; // 设备上的清单上报开关（只读镜像，用 CLI 关闭）
  autoSyncOwn: boolean;
  lastSeenAt: number; // unix 毫秒
  createdAt: number;
}

// 一份内容在某台设备上的位置
export interface CatalogDeviceRef {
  deviceId: string;
  itemKey: string;
}

// 归并后的清单条目。只有元数据；同一份内容在几台设备上就是一个条目。
export interface CatalogEntry {
  name: string;
  contentSha: string;
  validName: boolean; // 名字能否用于分享
  nameClash: boolean; // 某台设备上另有同名而不同内容的条目
  description?: string; // skill
  size?: number; // skill，字节
  fileCount?: number; // skill
  transport?: string; // mcp：stdio | http | sse
  command?: string; // mcp：可执行文件名
  secrets?: string[]; // mcp：需要录入的密钥槽名
  hasLeftover?: boolean; // mcp：有像密钥、却无法自动变成槽的值
  devices: CatalogDeviceRef[];
}

// GET /api/shares/catalog → handleShareCatalog
export interface CatalogView {
  devices: Device[];
  skills: CatalogEntry[];
  mcps: CatalogEntry[];
}
```

- [ ] **Step 2: 加页面**

`web/src/pages/Shares.tsx`：

```tsx
// /shares 分享：skill 与 MCP 的清单、分享与安装（本地 state 切换 tab）。
// 设备与清单这个里程碑只有"我的清单"与"我的设备"两个区块（设计文档
// docs/superpowers/specs/2026-11-27-lumen-share-design.md §9）；分享列表、草稿确认、
// 安装在后面的里程碑里加。
//
// 清单由各台设备上的 lumen watcher 每分钟上报一次，只有元数据：名字、描述、指纹、
// 来源设备。配置值要等用户开启某一项的分享之后才上传。
// 设备管理（internal/api/share_handlers.go）：改名（PUT）、移除（confirm 后 DELETE）。

import { useState } from "react";
import type { FormEvent, ReactNode } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "react-router-dom";
import { api, ApiError } from "../api";
import { formatDateTime } from "../lib/format";
import type { CatalogEntry, CatalogView, Device } from "../types";

type Tab = "catalog" | "devices";

// 超过这么久没取过指令的设备算离线（分享循环每 60 秒取一次）。
const OFFLINE_AFTER_MS = 5 * 60 * 1000;

const AGENT_LABEL: Record<string, string> = { claude: "Claude Code", codex: "Codex" };
const TRANSPORT_LABEL: Record<string, string> = {
  stdio: "本地进程",
  http: "HTTP",
  sse: "SSE",
};

export default function Shares() {
  const [tab, setTab] = useState<Tab>("catalog");

  return (
    <div className="mx-auto max-w-4xl px-4 py-6">
      <div className="mb-1 flex items-end justify-between gap-4">
        <h1 className="text-xl font-semibold tracking-tight">分享</h1>
        <Link to="/" className="text-xs text-zinc-500 hover:text-zinc-300">
          ← 返回列表
        </Link>
      </div>
      <p className="mb-4 text-sm text-zinc-500">
        这里是各台设备上的 lumen 上报的 skill 与 MCP 清单，只有名字、描述这类元数据。
      </p>

      <div className="mb-4 flex gap-1 border-b border-zinc-800">
        <TabButton active={tab === "catalog"} onClick={() => setTab("catalog")}>
          我的清单
        </TabButton>
        <TabButton active={tab === "devices"} onClick={() => setTab("devices")}>
          我的设备
        </TabButton>
      </div>

      {tab === "catalog" ? <CatalogTab /> : <DevicesTab />}
    </div>
  );
}

function TabButton({
  active,
  onClick,
  children,
}: {
  active: boolean;
  onClick: () => void;
  children: ReactNode;
}) {
  return (
    <button
      onClick={onClick}
      className={`-mb-px border-b-2 px-3 py-2 text-sm transition-colors ${
        active
          ? "border-zinc-100 font-medium text-zinc-100"
          : "border-transparent text-zinc-500 hover:text-zinc-300"
      }`}
    >
      {children}
    </button>
  );
}

function Loading() {
  return <p className="py-16 text-center text-sm text-zinc-500">加载中…</p>;
}

function LoadError({ error }: { error: unknown }) {
  return (
    <p className="py-16 text-center text-sm text-red-400">
      加载失败：{error instanceof Error ? error.message : "未知错误"}
    </p>
  );
}

// 我的清单：各台设备上报的 skill 与 MCP。
function CatalogTab() {
  const q = useQuery({
    queryKey: ["share-catalog"],
    queryFn: () => api<CatalogView>("/api/shares/catalog"),
  });
  if (q.isLoading) {
    return <Loading />;
  }
  if (q.error || !q.data) {
    return <LoadError error={q.error} />;
  }

  const view = q.data;
  if (view.devices.length === 0) {
    return (
      <div className="rounded-xl border border-dashed border-zinc-800 py-16 text-center">
        <p className="text-sm text-zinc-400">还没有设备上报清单。</p>
        <p className="mt-1 text-sm text-zinc-500">
          在电脑上登录 lumen 并运行 lumen watch，一分钟内会出现在这里。
        </p>
      </div>
    );
  }

  const sources = (entry: CatalogEntry) =>
    entry.devices.map((d) => deviceName(view, d.deviceId)).join("、");

  return (
    <div className="space-y-8">
      <Section title="Skill" count={view.skills.length}>
        <table className="w-full text-left text-sm">
          <thead>
            <tr className="border-b border-zinc-800 text-xs text-zinc-500">
              <th className="px-4 py-2 font-medium">名字</th>
              <th className="px-4 py-2 font-medium">描述</th>
              <th className="px-4 py-2 font-medium">来源设备</th>
            </tr>
          </thead>
          <tbody>
            {view.skills.map((s) => (
              <tr
                key={`${s.name}|${s.contentSha}`}
                className="border-b border-zinc-800 last:border-b-0"
              >
                <td className="px-4 py-2.5 align-top">
                  <span className="font-medium text-zinc-200">{s.name}</span>
                  <EntryNotes
                    validName={s.validName}
                    nameClash={s.nameClash}
                    detail={
                      s.fileCount !== undefined
                        ? `${s.fileCount} 个文件${s.size ? `，${formatSize(s.size)}` : ""}`
                        : undefined
                    }
                  />
                </td>
                <td className="px-4 py-2.5 align-top text-zinc-400">{s.description ?? "—"}</td>
                <td className="px-4 py-2.5 align-top text-zinc-400">{sources(s)}</td>
              </tr>
            ))}
          </tbody>
        </table>
        {view.skills.length === 0 && <EmptyLine text="没有 skill" />}
      </Section>

      <Section title="MCP" count={view.mcps.length}>
        <table className="w-full text-left text-sm">
          <thead>
            <tr className="border-b border-zinc-800 text-xs text-zinc-500">
              <th className="px-4 py-2 font-medium">名字</th>
              <th className="px-4 py-2 font-medium">传输</th>
              <th className="px-4 py-2 font-medium">需要录入的密钥</th>
              <th className="px-4 py-2 font-medium">来源设备</th>
            </tr>
          </thead>
          <tbody>
            {view.mcps.map((m) => (
              <tr
                key={`${m.name}|${m.contentSha}`}
                className="border-b border-zinc-800 last:border-b-0"
              >
                <td className="px-4 py-2.5 align-top">
                  <span className="font-medium text-zinc-200">{m.name}</span>
                  <EntryNotes
                    validName={m.validName}
                    nameClash={m.nameClash}
                    detail={m.command ? `命令：${m.command}` : undefined}
                  />
                </td>
                <td className="px-4 py-2.5 align-top text-zinc-400">
                  {TRANSPORT_LABEL[m.transport ?? ""] ?? m.transport}
                </td>
                <td className="px-4 py-2.5 align-top text-zinc-400">
                  {m.secrets && m.secrets.length > 0 ? m.secrets.join("、") : "无"}
                  {m.hasLeftover && (
                    <span className="mt-1 block text-xs text-amber-400">
                      有像密钥、却无法自动处理的值
                    </span>
                  )}
                </td>
                <td className="px-4 py-2.5 align-top text-zinc-400">{sources(m)}</td>
              </tr>
            ))}
          </tbody>
        </table>
        {view.mcps.length === 0 && <EmptyLine text="没有 MCP" />}
      </Section>
    </div>
  );
}

// EntryNotes 是名字下面的一两行小字：文件数或命令，以及不能分享的原因。
function EntryNotes({
  validName,
  nameClash,
  detail,
}: {
  validName: boolean;
  nameClash: boolean;
  detail?: string;
}) {
  return (
    <div className="mt-0.5 space-y-0.5 text-xs">
      {detail && <div className="text-zinc-500">{detail}</div>}
      {!validName && (
        <div className="text-amber-400">名字只能用字母、数字、点、下划线和连字符，先在本机改名</div>
      )}
      {nameClash && <div className="text-amber-400">本机另有同名而内容不同的条目，先在本机改名</div>}
    </div>
  );
}

function Section({ title, count, children }: { title: string; count: number; children: ReactNode }) {
  return (
    <section>
      <h2 className="mb-2 text-sm font-medium text-zinc-300">
        {title} <span className="font-normal text-zinc-500">{count}</span>
      </h2>
      <div className="overflow-hidden rounded-xl border border-zinc-800 bg-zinc-900/50">
        {children}
      </div>
    </section>
  );
}

function EmptyLine({ text }: { text: string }) {
  return <p className="py-8 text-center text-sm text-zinc-500">{text}</p>;
}

function deviceName(view: CatalogView, id: string): string {
  return view.devices.find((d) => d.id === id)?.name ?? "已移除的设备";
}

function formatSize(bytes: number): string {
  if (bytes >= 1 << 20) return `${(bytes / (1 << 20)).toFixed(1)} MB`;
  if (bytes >= 1 << 10) return `${Math.round(bytes / (1 << 10))} KB`;
  return `${bytes} B`;
}

// 我的设备：改名与移除。
function DevicesTab() {
  const qc = useQueryClient();
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [editingId, setEditingId] = useState<string | null>(null);

  const q = useQuery({
    queryKey: ["my-devices"],
    queryFn: () => api<{ devices: Device[] }>("/api/devices"),
  });

  const updateMut = useMutation({
    mutationFn: ({ id, name }: { id: string; name: string }) =>
      api(`/api/devices/${id}`, { method: "PUT", body: JSON.stringify({ name }) }),
    onSuccess: (_data, { name }) => {
      setError(null);
      setNotice(`已改名为「${name}」`);
      setEditingId(null);
    },
    onError: (err) => {
      setNotice(null);
      setError(describeError(err));
    },
    onSettled: () => qc.invalidateQueries({ queryKey: ["my-devices"] }),
  });

  const deleteMut = useMutation({
    mutationFn: (id: string) => api(`/api/devices/${id}`, { method: "DELETE" }),
    onSuccess: () => {
      setError(null);
      setNotice("设备已移除；它再次运行 lumen watch 时会重新出现");
      setEditingId(null);
    },
    onError: (err) => {
      setNotice(null);
      setError(describeError(err));
    },
    onSettled: () => qc.invalidateQueries({ queryKey: ["my-devices"] }),
  });

  if (q.isLoading) {
    return <Loading />;
  }
  if (q.error || !q.data) {
    return <LoadError error={q.error} />;
  }
  const devices = q.data.devices;

  return (
    <div>
      {error && (
        <p className="mb-3 rounded-md border border-red-900 bg-red-950/50 px-3 py-2 text-sm text-red-300">
          {error}
        </p>
      )}
      {!error && notice && (
        <p className="mb-3 rounded-md border border-emerald-900 bg-emerald-950/50 px-3 py-2 text-sm text-emerald-300">
          {notice}
        </p>
      )}

      <div className="overflow-hidden rounded-xl border border-zinc-800 bg-zinc-900/50">
        <table className="w-full text-left text-sm">
          <thead>
            <tr className="border-b border-zinc-800 text-xs text-zinc-500">
              <th className="px-4 py-2 font-medium">名字</th>
              <th className="px-4 py-2 font-medium">agent</th>
              <th className="px-4 py-2 font-medium">最近在线</th>
              <th className="px-4 py-2 font-medium">清单上报</th>
              <th className="px-4 py-2 font-medium">操作</th>
            </tr>
          </thead>
          <tbody>
            {devices.map((d) => (
              <DeviceRow
                key={d.id}
                device={d}
                editing={editingId === d.id}
                saving={updateMut.isPending && updateMut.variables?.id === d.id}
                deleting={deleteMut.isPending && deleteMut.variables === d.id}
                onEditStart={() => setEditingId(d.id)}
                onCancel={() => setEditingId(null)}
                onSave={(name) => updateMut.mutate({ id: d.id, name })}
                onDelete={() => {
                  if (window.confirm(`移除设备「${d.name}」？它再次运行 lumen watch 时会重新出现。`)) {
                    deleteMut.mutate(d.id);
                  }
                }}
              />
            ))}
          </tbody>
        </table>
        {devices.length === 0 && <EmptyLine text="还没有设备" />}
      </div>
    </div>
  );
}

function DeviceRow({
  device,
  editing,
  saving,
  deleting,
  onEditStart,
  onCancel,
  onSave,
  onDelete,
}: {
  device: Device;
  editing: boolean;
  saving: boolean;
  deleting: boolean;
  onEditStart: () => void;
  onCancel: () => void;
  onSave: (name: string) => void;
  onDelete: () => void;
}) {
  const offline = Date.now() - device.lastSeenAt > OFFLINE_AFTER_MS;

  return (
    <tr className="border-b border-zinc-800 last:border-b-0">
      <td className="px-4 py-2.5">
        {editing ? (
          <RenameForm initial={device.name} saving={saving} onSave={onSave} onCancel={onCancel} />
        ) : (
          <span className="font-medium text-zinc-200">{device.name}</span>
        )}
        <div className="text-xs text-zinc-500">
          {device.platform} · lumen {device.version}
        </div>
      </td>
      <td className="px-4 py-2.5 text-zinc-400">
        {device.agents.length > 0
          ? device.agents.map((a) => AGENT_LABEL[a] ?? a).join("、")
          : "没有受支持的 agent"}
      </td>
      <td className="px-4 py-2.5 text-zinc-400">
        {formatDateTime(device.lastSeenAt)}
        {offline && <span className="ml-2 text-xs text-zinc-500">离线</span>}
      </td>
      <td className="px-4 py-2.5 text-zinc-400">
        {device.catalogEnabled ? "开" : "已关闭"}
        {!device.catalogEnabled && (
          <div className="text-xs text-zinc-500">在设备上运行 lumen share on 打开</div>
        )}
      </td>
      <td className="px-4 py-2.5">
        <div className="flex items-center gap-3">
          {!editing && (
            <button
              onClick={onEditStart}
              className="text-xs text-zinc-400 hover:text-zinc-100"
            >
              改名
            </button>
          )}
          <button
            onClick={onDelete}
            disabled={deleting}
            className="text-xs text-red-400 hover:text-red-300 disabled:opacity-50"
          >
            {deleting ? "移除中…" : "移除"}
          </button>
        </div>
      </td>
    </tr>
  );
}

// RenameForm 是行内的改名小表单：Enter 保存，Escape 取消。
function RenameForm({
  initial,
  saving,
  onSave,
  onCancel,
}: {
  initial: string;
  saving: boolean;
  onSave: (name: string) => void;
  onCancel: () => void;
}) {
  const [name, setName] = useState(initial);

  function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const trimmed = name.trim();
    if (trimmed !== "" && trimmed !== initial) {
      onSave(trimmed);
    } else {
      onCancel();
    }
  }

  return (
    <form onSubmit={submit}>
      <input
        value={name}
        onChange={(e) => setName(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === "Escape") onCancel();
        }}
        maxLength={100}
        autoFocus
        aria-label="新的设备名"
        className="w-40 rounded-md border border-zinc-700 bg-zinc-950 px-3 py-2 text-sm outline-none focus:border-zinc-500"
      />
      <div className="mt-1 flex gap-3 text-xs">
        <button type="submit" disabled={saving} className="text-zinc-100 hover:underline disabled:opacity-50">
          {saving ? "保存中…" : "保存"}
        </button>
        <button type="button" onClick={onCancel} className="text-zinc-500 hover:text-zinc-300">
          取消
        </button>
      </div>
    </form>
  );
}

// 把服务端错误码翻成中文文案（未知码原样透出，便于排查）。
function describeError(err: unknown): string {
  if (!(err instanceof ApiError)) {
    return err instanceof Error ? err.message : "操作失败";
  }
  switch (err.code) {
    case "bad_request":
      return "请求无效（名字不能为空）";
    case "not_found":
      return "设备不存在（可能已被移除）";
    default:
      return `操作失败（${err.code}）`;
  }
}
```

- [ ] **Step 3: 注册路由**

`web/src/main.tsx` 换成下面这样：

```tsx
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { BrowserRouter, Route, Routes } from "react-router-dom";
import Detail from "./pages/Detail";
import Device from "./pages/Device";
import Admin from "./pages/Admin";
import List from "./pages/List";
import Login from "./pages/Login";
import Shares from "./pages/Shares";
import "./index.css";

const queryClient = new QueryClient();

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <BrowserRouter>
        <Routes>
          <Route path="/" element={<List />} />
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
```

- [ ] **Step 4: 顶栏加入口**

`web/src/pages/List.tsx` 里，「管理」按钮之前加一个所有登录用户都看得见的「分享」。改后那一段是：

```tsx
        <div className="flex items-center gap-2">
          <Link
            to="/shares"
            className="rounded-md border border-zinc-700 px-2.5 py-1.5 text-sm text-zinc-300 transition-colors hover:border-zinc-500 hover:text-zinc-100"
          >
            分享
          </Link>
          {meQ.data?.user.role === "admin" && (
```

- [ ] **Step 5: 类型检查与构建**

Run:
```bash
cd web && bun run build
```
Expected: `tsc --noEmit` 没有输出错误，`vite build` 以 `✓ built in` 结束。

TanStack Query 的 `q.data` 在 `strict` 下是可能为 `undefined` 的，读完错误态之后还要再收窄一次（`if (q.error || !q.data)`），否则 `tsc` 报 `TS18048: 'view' is possibly 'undefined'`。干跑时踩过。

构建会改写 `internal/api/webdist/index.html`，把它还回去，不要提交：

```bash
cd .. && git checkout -- internal/api/webdist/index.html
git status --short
```
Expected: 只剩本任务改的四个 `web/src` 文件。

- [ ] **Step 6: 提交**

```bash
git add web/src/types.ts web/src/pages/Shares.tsx web/src/main.tsx web/src/pages/List.tsx
git commit -m "feat(web): shares page with my catalog and my devices"
```

---

### Task 9: 进程级冒烟与验收记录

到此为止，自动化的验证都是在测试进程里做的。这个任务加一个脚本，用真实的 `lumen-server` 与 `lumen` 两个进程把整条链路跑一遍，并写下验收记录。

**Files:**
- Create: `scripts/share-s1-smoke.sh`
- Create: `docs/superpowers/notes/share-s1-acceptance.md`

- [ ] **Step 1: 加冒烟脚本**

`scripts/share-s1-smoke.sh`：

```bash
#!/usr/bin/env bash
# Lumen 分享 S1「设备与清单」的进程级冒烟：真实的 lumen-server 与 lumen 两个进程。
#
# 用法：bash share-s1-smoke.sh <lumen 仓库目录> <工作目录>
# 前提：没有别的 lumen watcher 在跑——它占着单例锁端口 49731，冒烟用的 watcher 起不来。
#
# 全部数据都在工作目录里：假的家目录、配置目录、服务端数据目录。
# 不读真实的 ~/.claude、~/.codex、~/.agents，不碰 OS keyring（token 走 LUMEN_TOKEN 兜底），
# 不影响别的 lumen-server（用的是 PORT，默认 34567）。
set -euo pipefail

REPO="${1:?用法：bash share-s1-smoke.sh <lumen 仓库目录> <工作目录>}"
WORK="${2:?用法：bash share-s1-smoke.sh <lumen 仓库目录> <工作目录>}"
PORT="${PORT:-34567}"
[ "$WORK" != "/" ] || { echo "工作目录不能是 /"; exit 2; }
export PATH="$PATH:/c/Program Files/Go/bin"

# 上一次留下的东西先清掉：junction 只删链接本身，再删整个目录。
if [ -d "$WORK/home/.claude/skills/shared" ]; then
  cmd //c rmdir "$(cygpath -w "$WORK/home/.claude/skills/shared")" >/dev/null 2>&1 || true
fi
rm -rf "$WORK"
mkdir -p "$WORK/home/.claude/skills" "$WORK/home/.codex/skills/codex-only" \
  "$WORK/home/.agents/skills/shared" "$WORK/config" "$WORK/data"

cd "$REPO"
go build -o "$WORK/lumen-server.exe" ./cmd/lumen-server
go build -o "$WORK/lumen.exe" ./cmd/lumen
BUN="$(command -v bun 2>/dev/null || true)"; [ -n "$BUN" ] || BUN="$HOME/.bun/bin/bun.exe" # 先存下来：下面要改 HOME

# 隔离客户端。必须在 go build 之后：改了 USERPROFILE，Go 的 GOPATH 会跟着变，
# 模块缓存找不到就得重新下载。
# 这三个变量决定客户端读哪个家目录、哪份配置、哪份登录态。少导出一个，watcher
# 就会去读真实的 ~/.claude，并用真实的登录态向真实的服务器上报。
export USERPROFILE="$WORK/home" HOME="$WORK/home" LUMEN_CONFIG_DIR="$WORK/config"

# 假的家目录：一个实体 skill（Claude 的目录里是它的 junction）、一个只在 Codex
# 目录里的 skill、一个带密钥的 MCP。
printf -- '---\nname: shared\ndescription: 冒烟用的共享 skill\n---\n' > "$WORK/home/.agents/skills/shared/SKILL.md"
printf -- '---\nname: codex-only\ndescription: 只在 Codex 目录里的 skill\n---\n' > "$WORK/home/.codex/skills/codex-only/SKILL.md"
cmd //c mklink //J "$(cygpath -w "$WORK/home/.claude/skills/shared")" \
  "$(cygpath -w "$WORK/home/.agents/skills/shared")" >/dev/null
printf '%s' '{"mcpServers":{"github":{"type":"stdio","command":"npx","args":["-y","server-github"],'\
'"env":{"GITHUB_TOKEN":"ghp_SMOKE"}}}}' > "$WORK/home/.claude.json"

# 起服务端。users 表是空的，预置的管理员就是 admin。
LUMEN_SECRET=smoke LUMEN_DATA="$WORK/data" "$WORK/lumen-server.exe" -addr "127.0.0.1:$PORT" \
  -seed-admin smoke:smoke1234 > "$WORK/server.log" 2>&1
LUMEN_SECRET=smoke LUMEN_DATA="$WORK/data" "$WORK/lumen-server.exe" -addr "127.0.0.1:$PORT" \
  >> "$WORK/server.log" 2>&1 &
SERVER_PID=$!
cleanup() { kill "$WATCH_PID" "$SERVER_PID" 2>/dev/null || true; }
WATCH_PID=""
trap cleanup EXIT
BASE="http://127.0.0.1:$PORT"
for _ in $(seq 1 50); do
  curl -s -o /dev/null "$BASE/api/me" && break
  sleep 0.2
done

# 登录走 device flow，和 lumen login 一样，只是不经过浏览器。
WEB_TOKEN=$(curl -s -X POST "$BASE/api/auth/password/login" -H 'Content-Type: application/json' \
  -d '{"username":"smoke","password":"smoke1234"}' | sed 's/.*"token":"\([^"]*\)".*/\1/')
[ -n "$WEB_TOKEN" ] || { echo "密码登录失败"; cat "$WORK/server.log"; exit 1; }
CODE=$(curl -s -X POST "$BASE/api/device/code")
DEVICE_CODE=$(echo "$CODE" | sed 's/.*"device_code":"\([^"]*\)".*/\1/')
USER_CODE=$(echo "$CODE" | sed 's/.*"user_code":"\([^"]*\)".*/\1/')
curl -s -o /dev/null -X POST "$BASE/api/device/approve" -H "Authorization: Bearer $WEB_TOKEN" \
  -H 'Content-Type: application/json' -d "{\"user_code\":\"$USER_CODE\"}"
CLI_TOKEN=$(curl -s -X POST "$BASE/api/device/token" -H 'Content-Type: application/json' \
  -d "{\"device_code\":\"$DEVICE_CODE\"}" | sed 's/.*"token":"\([^"]*\)".*/\1/')
# 必须真的是一个 token：出错时接口返回的是 {"error":"..."}，不校验就会把它当 token 用。
[[ "$CLI_TOKEN" =~ ^[0-9a-f]{64}$ ]] || {
  echo "device flow 没拿到 token，得到：$CLI_TOKEN"; cat "$WORK/server.log"; exit 1; }

# 客户端：token 走 LUMEN_TOKEN，服务器地址走 server.json。
printf '{"host":"%s"}' "$BASE" > "$WORK/config/server.json"
# 最后一道闸：隔离没生效就不启动。
[ "$USERPROFILE" = "$WORK/home" ] && [ -d "$USERPROFILE/.claude" ] && [ -f "$LUMEN_CONFIG_DIR/server.json" ] || {
  echo "隔离没有生效，不启动 watcher（USERPROFILE=$USERPROFILE，LUMEN_CONFIG_DIR=$LUMEN_CONFIG_DIR）"
  exit 2
}
# 分享循环启动后立刻跑第一轮，等它几秒就够。
LUMEN_TOKEN="$CLI_TOKEN" "$WORK/lumen.exe" watch --quiet > "$WORK/watch.log" 2>&1 &
WATCH_PID=$!
sleep 8
kill "$WATCH_PID" 2>/dev/null || true
wait "$WATCH_PID" 2>/dev/null || true
WATCH_PID=""

curl -s -H "Authorization: Bearer $WEB_TOKEN" "$BASE/api/shares/catalog" > "$WORK/catalog.json"
if [ -s "$WORK/watch.log" ]; then echo "--- watcher 日志 ---"; cat "$WORK/watch.log"; fi

CATALOG="$WORK/catalog.json" "$BUN" -e '
const v = JSON.parse(require("fs").readFileSync(process.env.CATALOG, "utf8"));
const skill = Object.fromEntries(v.skills.map((s) => [s.name, s]));
const norm = (p) => p.replace(/\\/g, "/"); // Windows 的路径分隔符
const fail = [];
if (v.devices.length !== 1) fail.push(`设备数是 ${v.devices.length}，应当是 1`);
const d = v.devices[0];
if (!d.agents.includes("claude") || !d.agents.includes("codex")) fail.push(`检测到的 agent 是 ${d.agents}`);
if (!d.catalogEnabled) fail.push("清单上报的开关是关的");
const shared = skill["shared"];
if (!shared || shared.description !== "冒烟用的共享 skill") fail.push("shared 不在清单里，或描述不对");
if (shared && !norm(shared.devices[0].itemKey).endsWith(".agents/skills/shared")) {
  fail.push(`shared 的位置是 ${shared.devices[0].itemKey}，应当是链接指向的真实目录`);
}
if (shared && shared.devices.length !== 1) fail.push("junction 形式的 shared 没有归并成一个条目");
if (!skill["codex-only"] || norm(skill["codex-only"].devices[0].itemKey).includes(".agents")) {
  fail.push("codex-only 不在清单里，或位置不对");
}
if (v.mcps.length !== 1 || v.mcps[0].name !== "github") fail.push(`MCP 是 ${v.mcps.map((m) => m.name)}`);
if (JSON.stringify(v.mcps[0].secrets) !== JSON.stringify(["GITHUB_TOKEN"])) fail.push(`密钥槽是 ${v.mcps[0].secrets}`);
if (JSON.stringify(v).includes("ghp_SMOKE")) fail.push("清单里带出了密钥值");
if (JSON.stringify(v).includes("server-github")) fail.push("清单里带出了 args");
console.log(fail.length ? "FAIL\n  " + fail.join("\n  ") : "ok   设备已登记，两个 skill 与一个 MCP 在清单里，junction 归并了，密钥值没有上传");
process.exit(fail.length ? 1 : 0);
'
```

- [ ] **Step 2: 跑一遍**

前提：没有别的 lumen watcher 在跑，它占着单例锁端口 49731。探测：`timeout 1 bash -c "echo > /dev/tcp/127.0.0.1/49731" && echo busy || echo free`。

Run:
```bash
bash scripts/share-s1-smoke.sh . "$TEMP/lumen-s1-smoke"
```
Expected: 最后一行是

```
ok   设备已登记，两个 skill 与一个 MCP 在清单里，junction 归并了，密钥值没有上传
```

脚本把家目录、配置目录、服务端数据目录都放在工作目录里，token 走 `LUMEN_TOKEN` 兜底，不碰 OS 凭据管理器，也不影响别的 `lumen-server`（用 34567 端口）。

**这个脚本踩过一次坑，写在这里免得再犯。** 干跑时第一版漏了导出 `USERPROFILE`、`HOME`、`LUMEN_CONFIG_DIR` 三个变量，watcher 读的是真实的家目录与真实的登录态。那次没出事，只因为这台机器上没有装过 lumen 客户端；换一台登录过的机器，它就会以真实身份向真实的服务器上报真实的 skill 与 MCP 清单。所以脚本里现在有两道闸：token 必须是 64 位十六进制（否则接口返回的 `{"error":...}` 会被当成 token 用）；启动之前断言隔离确实生效，没生效就拒绝启动。另外，导出必须放在 `go build` 之后：改了 `USERPROFILE`，Go 的 `GOPATH` 会跟着变，模块缓存找不到就得重新下载。

- [ ] **Step 3: 写验收记录**

`docs/superpowers/notes/share-s1-acceptance.md`：

````
# Lumen 分享 S1「设备与清单」验收记录

**日期**：2026-11-27（干跑时预填；实施后重跑 §2，并补 §3）
**Spec**：`docs/superpowers/specs/2026-11-27-lumen-share-design.md`（§13 的 S1、§15）
**Plan**：`docs/superpowers/plans/2026-11-27-lumen-share-s1-devices-catalog.md`

## 1. 自动化测试覆盖的行为

| 行为 | 测试 |
|---|---|
| 名字命中敏感词（按词，不按子串）；槽名的生成 | `internal/share` `TestSensitiveName` `TestSlotName` |
| 四类位置的值换成密钥槽；提取后的定义里没有原始值 | `TestExtractSecrets`（带 `leak` 的用例）、`TestExtractSecretsDeterministic` |
| 已有的槽保留原槽名；占位符不算残留的密钥 | `TestExtractSecrets`（「已经是一个槽」的几个用例）、`TestExtractSecretsSlotIsNotLeftover` |
| skill 清单的指纹与文件顺序、描述无关，任一字段变化都改变它 | `TestManifestContentSHA` |
| `..` 与点开头的名字不合法 | `TestValidName` |
| 七张表建成，schema 版本是 2 | `internal/db` `TestShareMigrationCreatesTables` |
| 一个 token 一台设备；session 删了，设备也没了 | `TestUpsertDeviceIsIdempotentPerToken` |
| 只列出自己的设备 | `TestListDevicesOnlyMine` |
| 清单整体替换；删设备时清单随之消失 | `TestReplaceCatalog` |
| junction 被识别成 skill 并解析出真实目录；悬空的链接、点开头的名字跳过 | `internal/agentcfg` `TestListSkillDirs`、`TestResolve` |
| 删链接只删链接本身（S3 卸载的前提） | `TestRemoveLinkKeepsTarget` |
| `~/.claude.json` 里的登录账号与项目历史不进定义 | `TestReadClaudeMCP` |
| Codex 的引用式密钥变成槽 | `TestReadCodexMCP` |
| 清单开关默认开、落盘、老的配置文件按开处理 | `internal/client` `TestSettingsCatalogSwitch`、`TestSettingsCatalogLegacyFile` |
| 三个设备侧调用的方法与路径正确 | `TestShareAPICalls` |
| 同一份内容经链接与共享目录出现时归并成一个条目 | `internal/library` `TestScanSkillsMergeByRealDir` |
| 清单里没有密钥值、args、url | `TestScanMCPMergesAndMasks` |
| 没变化不重复上报；服务端出错，下一轮重试 | `TestTickRegistersAndReportsOnce`、`TestTickStopsAtFirstFailure` |
| 设备端点只认 Bearer，持 cookie 得到 401 | `internal/api` `TestDeviceEndpointsRejectCookie` |
| 别人动不了我的设备，也看不出它在不在 | `TestDeviceSettingsAndOwnership` |
| 真实的客户端循环对着真实的 handler 跑通 | `TestShareLoopAgainstServer` |
| `--once` 不启动分享循环；分享循环不影响采集这一轮 | `internal/watcher` `TestStartShareLoop`、`TestShareLoopDoesNotTouchCapture` |

## 2. 进程级冒烟

脚本是 `scripts/share-s1-smoke.sh`，前提是没有别的 lumen watcher 在跑（它占着单例锁端口 49731）：

```bash
bash scripts/share-s1-smoke.sh . "$TEMP/lumen-s1-smoke"
```

| 日期 | 跑的是哪个 | 结果 |
|---|---|---|
| 2026-11-27 | 干跑副本的 `share` 分支（Task 1–8 的八个提交） | 通过：`ok   设备已登记，两个 skill 与一个 MCP 在清单里，junction 归并了，密钥值没有上传` |
| 待填 | 实施后的 `share` 分支 | 待填 |

## 3. 真机验收（DEFERRED-USER）

这些要在真实环境里由人来做，自动化替代不了。

**做之前先知道一件事。** 升级后的 lumen 客户端默认会上报 skill 与 MCP 的清单元数据：名字、描述、指纹、来源设备。要连真实的服务器之前，先确认这是你想要的。想先关掉，在设备上运行 `lumen share off`。

| # | 步骤 | 通过标准 | 结果 |
|---|---|---|---|
| A1 | 在装了 Claude Code 与 Codex 的机器上登录并运行 `lumen watch`，打开网页的「分享 → 我的清单」 | 一分钟内出现本机的 skill 与 MCP；junction 形式的 skill 也在，而且只出现一次 | 待填 |
| A2 | 在同一台机器上再放一份内容不同、名字相同的 skill | 两条都标出「本机另有同名而内容不同的条目」 | 待填 |
| A3 | 运行 `lumen share off`，等一分钟，刷新网页 | 「我的设备」里这台设备显示「已关闭」；清单保留 | 待填 |
| A4 | 在「我的设备」里给一台设备改名，再移除它 | 名字立即更新；移除之后，watcher 的下一轮重新登记 | 待填 |
| A5 | 两台设备登录同一个账号 | 同一份内容归并成一个条目，「来源设备」列出两台，最近在线的在前 | 待填 |
| A6 | 在浏览器里直接看 `/shares` | 布局与「管理后台」一致，窄窗口下没有横向溢出 | 待填 |

## 4. 已知限制与教训

- 清单上报的指纹只存在进程内，重启后第一轮会重新上报一次。
- 网页没有前端测试，页面只靠 `tsc --noEmit` 与构建把关。
- **冒烟脚本的第一版漏了导出隔离变量。** watcher 读的是真实的家目录与真实的登录态。那次没出事，只因为这台机器上没有装过 lumen 客户端。任何启动 lumen 客户端的脚本都必须显式导出 `USERPROFILE`、`HOME`、`LUMEN_CONFIG_DIR`，并在启动之前断言它们生效。脚本里现在有这两道闸。
````

- [ ] **Step 4: 清理与提交**

Run:
```bash
test -z "$(gofmt -l .)" && go vet ./... && go test ./... -count=1
```
Expected: 所有包 `ok`。

```bash
git add scripts/share-s1-smoke.sh docs/superpowers/notes/share-s1-acceptance.md
git commit -m "docs: share S1 acceptance record and process-level smoke script"
```

---

## 完成之后

- 把 `docs/superpowers/notes/share-s1-acceptance.md` §3 的真机验收做掉，结果记回同一份文档。
- S2「发布」的计划在 S1 合并之后写。
