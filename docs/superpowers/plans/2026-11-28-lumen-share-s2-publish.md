# Lumen 分享 S2「发布」Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 资源库「我的」半边落地：清单条目的分享开关 → prepare 指令 → 设备打包（密钥槽提取 + redact 阻断）→ 草稿上传与网页预览确认 → 发布为可共享的版本；共享列表（含 `@发布者用户名`）只读可见。

**Architecture:** 服务端 `POST /api/shares/prepare` 建一条 `prepare` 指令与 pending 草稿；设备在分享循环里取到指令后打包（skill 规范 tar.gz / MCP 中立定义 + 密钥槽）并上传草稿；网页预览确认后服务端生成 `shares`/`share_versions` 版本。可见性唯一谓词 `ShareCanSeeSQL`。S3（安装/导入）另出计划，引用本计划落地后的真实类型。

**Tech Stack:** Go 1.27（modernc sqlite、chi、mime/multipart、archive/tar+compress/gzip）；React 19 + Vite 7 + Tailwind v4。

**Spec:** `docs/superpowers/specs/2026-11-28-lumen-share-library-design.md`（UI 与范围增量）+ `docs/superpowers/specs/2026-11-27-lumen-share-design.md` §7.2–§7.5、§8、§9、§10（语义唯一来源）

**约定（所有任务通用）：**

- 在分支 `share-s2` 上工作（Task 0 创建）。开工前 `git branch --show-current` 必须输出它。
- 每个 shell 开头：`export PATH="$PATH:/c/Program Files/Go/bin:$HOME/.bun/bin"`，并位于 `lumen/` 仓库根目录。
- 每个任务 TDD：先写失败测试 → 跑一遍确认失败 → 最小实现 → 跑到通过 → 提交。
- 提交前门禁：`go vet ./... && test -z "$(gofmt -l .)" && go test ./... -count=1`。`gofmt -l .` 退出码恒 0，看输出是否为空。写完 Go 代码先 `gofmt -w <文件>`。
- **只用显式路径 `git add`**；`internal/api/webdist/` 是构建产物，绝不提交。
- 测试绝不触碰真实的 `~/.claude`、`~/.codex`、`~/.zcode`、OS keyring（历史事故：M2 验收曾把真实会话传上临时服务器）。需要家目录的测试一律注入 `t.TempDir()`。
- 本计划不覆盖的既有行为（采集、认证、ACL 矩阵、transcripts）出现回归 = 立即停下报告。

---

## File Structure（新增/修改总览）

```
internal/redact/scan.go            [新建] MatchFileBytes：面向文件名+字节的内容检测（打包阻断用）
internal/redact/scan_test.go       [新建]
internal/share/archive.go          [新建] skill 包 tar.gz 纯函数：BuildArchive / InspectArchive + 上限常量
internal/share/archive_test.go     [新建]
internal/share/wire.go             [修改] JobResult wire 类型（指令结果回报）
internal/share/wire_test.go        [新建]
internal/library/pack.go           [新建] prepare 指令执行：skill/MCP 打包成草稿（redact 阻断）
internal/library/pack_test.go      [新建]
internal/library/library.go        [修改] Tick 里分发 prepare 指令
internal/client/share.go           [修改] UploadDraft / PostJobResult
internal/client/share_test.go      [修改]
internal/db/shares.go              [修改] prepare 指令/草稿/发布/列表/开关查询（+F9/G6）
internal/db/shares_test.go         [新建]
internal/api/share_handlers.go     [修改] prepare/草稿/发布/列表/详情/开关/result/E12
internal/api/server.go             [修改] 路由挂载
internal/api/share_api_test.go     [新建] API 层测试（可见性矩阵、multipart、E12、@username）
web/src/pages/Shares.tsx           [修改] 资源库三 tab 重构（我的/共享/设备）
docs/superpowers/notes/share-s2-acceptance.md [新建] 验收记录
```

---

### Task 0: 开工检查

**Files:** 无新建

- [ ] **Step 1: 确认基线**

Run:
```bash
cd lumen
git status --short
git log --oneline -1
```
Expected: 工作区干净（无输出），HEAD 在 main 最新（含 v0.1.2 与资源库 spec）。

- [ ] **Step 2: 建分支**

```bash
git switch -c share-s2
```

- [ ] **Step 3: 基线门禁**

Run: `export PATH="$PATH:/c/Program Files/Go/bin" && go vet ./... && test -z "$(gofmt -l .)" && go test ./... -count=1 2>&1 | grep -cE "^ok"`
Expected: `14`（14 个含测试的包全 ok），无 vet/gofmt 输出。

---

### Task 1: redact 文件检测入口

打包 skill 时要**阻断**发布而不是静默替换：对每个文件跑敏感文件名规则与密钥正则，命中给出文件与行号、绝不含值。现有入口只吃 `UnifiedTranscript`，在 redact 包内新增面向文件名 + `[]byte` 的检测入口，规则本身复用。

**Files:**
- Create: `internal/redact/scan.go`
- Create: `internal/redact/scan_test.go`

- [ ] **Step 1: 写失败测试**

`internal/redact/scan_test.go`：

```go
package redact

import (
	"strings"
	"testing"
)

func TestMatchFileBytes(t *testing.T) {
	// 敏感文件名：整个文件阻断，Line=0
	hits := MatchFileBytes("prod/.env", []byte("DATABASE_URL=postgres://x\n"))
	if len(hits) != 1 || hits[0].Line != 0 {
		t.Fatalf("sensitive file: %+v", hits)
	}
	if !strings.Contains(hits[0].Reason, "敏感文件") {
		t.Fatalf("reason = %q", hits[0].Reason)
	}

	// 密钥正则命中：给出行号，不含值
	src := "line1\nline2\napi_key = \"sk-ant-abcdefghijklmnopqrst\"\nline4\n"
	hits = MatchFileBytes("config.yaml", []byte(src))
	if len(hits) != 1 {
		t.Fatalf("secret: %+v", hits)
	}
	if hits[0].Line != 3 {
		t.Fatalf("line = %d, want 3", hits[0].Line)
	}
	if strings.Contains(hits[0].Reason, "sk-ant") {
		t.Fatalf("reason leaks the secret value: %q", hits[0].Reason)
	}

	// 干净文件无命中
	if hits := MatchFileBytes("main.go", []byte("package main\n")); len(hits) != 0 {
		t.Fatalf("clean file: %+v", hits)
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/redact/ -run TestMatchFileBytes -count=1`
Expected: 构建失败，`undefined: MatchFileBytes`。

- [ ] **Step 3: 实现**

`internal/redact/scan.go`：

```go
// 打包阻断用的内容检测入口（分享 S2，设计文档 §7.3）：对"文件名 + 字节"判定
// 是否包含敏感内容。命中信息只到文件与行号，绝不含值——错误信息会被展示给
// 用户并存日志。
package redact

import (
	"strconv"
	"strings"
)

// Hit 是一处命中的描述。Line 为 0 表示按文件名整文件阻断；否则是 1 起始的行号。
// Reason 是给用户看的原因，不含值。
type Hit struct {
	Line   int
	Reason string
}

// MatchFileBytes 检测一个待打包文件：文件名命中敏感文件规则 → 整文件阻断；
// 否则按行跑密钥正则，命中的行逐个报告。
func MatchFileBytes(name string, data []byte) []Hit {
	var hits []Hit
	if IsSensitiveFile(name) {
		hits = append(hits, Hit{Line: 0, Reason: "敏感文件名：" + name})
	}
	for i, line := range strings.Split(string(data), "\n") {
		if ContainsSecret(line) {
			hits = append(hits, Hit{Line: i + 1, Reason: "第 " + strconv.Itoa(i+1) + " 行命中密钥规则"})
		}
	}
	return hits
}
```

- [ ] **Step 4: 跑测试确认通过**

Run: `gofmt -w internal/redact/ && go test ./internal/redact/ -count=1`
Expected: `ok`（原有测试 + 新测试）。

- [ ] **Step 5: 提交**

```bash
git add internal/redact/scan.go internal/redact/scan_test.go
git commit -m "feat(redact): file-level secret detection for publish blocking"
```

---

### Task 2: skill 包的构建与检验（internal/share 纯函数）

skill 包 = 规范化 tar.gz：相同内容必得相同的包（固定 mtime/uid/gid、路径排序、mode 按清单）。构建在客户端（`internal/library` 传文件内容进来），检验在服务端（校验上传的包与清单一致）——两者共用 `internal/share/archive.go` 的纯函数。同文件定义上传大小上限 20MB（主设计 §8）。

**Files:**
- Create: `internal/share/archive.go`
- Create: `internal/share/archive_test.go`
- Modify: `internal/share/wire.go`（加 `JobResult`）
- Create: `internal/share/wire_test.go`

- [ ] **Step 1: 写失败测试**

`internal/share/archive_test.go`：

```go
package share

import (
	"strings"
	"testing"
)

func sampleFiles() map[string][]byte {
	return map[string][]byte{
		"SKILL.md":            []byte("---\nname: demo\n---\nhello"),
		"scripts/run.sh":      []byte("#!/bin/sh\necho hi"),
		"docs/deep/nested.md": []byte("doc"),
	}
}

func TestBuildArchiveThenInspectRoundtrip(t *testing.T) {
	data, err := BuildArchive(sampleFiles(), map[string]bool{"scripts/run.sh": true})
	if err != nil {
		t.Fatal(err)
	}
	entries, err := InspectArchive(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("entries = %d, want 3", len(entries))
	}
	for _, e := range entries {
		want := sampleFiles()[e.Path]
		if shaHexOf(want) != e.SHA256 {
			t.Errorf("%s sha mismatch", e.Path)
		}
		if e.Path == "scripts/run.sh" && !e.Executable {
			t.Errorf("run.sh should be executable")
		}
	}
}

// 规范化：相同内容两次构建字节一致（与 mtime 无关）。
func TestBuildArchiveDeterministic(t *testing.T) {
	a, _ := BuildArchive(sampleFiles(), nil)
	b, _ := BuildArchive(sampleFiles(), nil)
	if string(a) != string(b) {
		t.Fatal("same content produced different archives")
	}
}

func TestInspectArchiveRejectsTraversal(t *testing.T) {
	data := renameEntry("../evil.md")
	_, err := InspectArchive(data)
	if err == nil || !strings.Contains(err.Error(), "路径") {
		t.Fatalf("want traversal rejected, got %v", err)
	}
}

func TestInspectArchiveRejectsSymlinkEntry(t *testing.T) {
	data := archiveWithSymlink("SKILL.md", "/etc/passwd")
	_, err := InspectArchive(data)
	if err == nil || !strings.Contains(err.Error(), "链接") {
		t.Fatalf("want symlink rejected, got %v", err)
	}
}

func TestInspectArchiveRejectsOversize(t *testing.T) {
	big := strings.Repeat("A", MaxArchiveBytes+1)
	data, _ := BuildArchive(map[string][]byte{"SKILL.md": big}, nil)
	_, err := InspectArchive(data)
	if err == nil || !strings.Contains(err.Error(), "上限") {
		t.Fatalf("want oversize rejected, got %v", err)
	}
}
```

`internal/share/wire_test.go`：

```go
package share

import "testing"

// JobResult 是指令结果的 wire 形态：状态 + 给用户看的明细。
func TestJobResultJSON(t *testing.T) {
	r := JobResult{Status: "needs_secret", Detail: "缺少槽：OPENAI_API_KEY"}
	b, err := r.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	want := `{"status":"needs_secret","detail":"缺少槽：OPENAI_API_KEY"}`
	if string(b) != want {
		t.Fatalf("json = %s, want %s", b, want)
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/share/ -count=1`
Expected: 构建失败，`undefined: BuildArchive` / `undefined: JobResult`。

- [ ] **Step 3: 实现**

`internal/share/archive.go`：

```go
// skill 包的构建与检验（设计文档 §7.3）：tar.gz，规范化（路径排序、固定
// mtime/uid/gid、mode 按清单），相同内容必得相同的包。构建在客户端，检验在
// 服务端，两者共用本文件。
package share

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// MaxArchiveBytes 是 skill 包的上传上限（主设计 §8：下载上限 20MB，同值）。
const MaxArchiveBytes = 20 << 20

// MaxArchiveFiles 是包内文件数上限。
const MaxArchiveFiles = 5000

// archiveTime 是规范化的固定时间戳：包字节只由内容决定。
var archiveTime = time.Unix(0, 0)

// BuildArchive 把内存中的文件集打成规范化的 tar.gz。executable 记录哪些路径
// 在清单里带可执行位（Windows 上由扩展名推断，见 ExecutableByExt）。
func BuildArchive(files map[string][]byte, executable map[string]bool) ([]byte, error) {
	if len(files) == 0 {
		return nil, errors.New("空文件集")
	}
	paths := make([]string, 0, len(files))
	for p := range files {
		p = strings.TrimSuffix(p, "/")
		if !strings.HasPrefix(p, "/") && !strings.Contains(p, "..") {
			paths = append(paths, p)
		}
	}
	// 排序是规范化的一部分：顺序不依赖 map 遍历。
	sortStrings(paths)

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, p := range paths {
		body := files[p]
		mode := int64(0o644)
		if executable[p] {
			mode = 0o755
		}
		hdr := &tar.Header{
			Name:     p,
			Mode:     mode,
			Size:     int64(len(body)),
			ModTime:  archiveTime,
			Uid:      0,
			Gid:      0,
			Uname:    "",
			Gname:    "",
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return nil, err
		}
		if _, err := tw.Write(body); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ArchiveEntry 是检验后的包内条目。
type ArchiveEntry struct {
	Path       string
	SHA256     string
	Size       int64
	Executable bool
}

// InspectArchive 解析并检验一个 skill 包：只允许普通文件、相对安全路径，
// 总量与文件数不超上限。返回按路径排序的条目（含每个文件的 sha256）。
func InspectArchive(data []byte) ([]ArchiveEntry, error) {
	if len(data) > MaxArchiveBytes {
		return nil, fmt.Errorf("包大小 %d 超过上限 %d 字节", len(data), MaxArchiveBytes)
	}
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("不是 gzip 包：%w", err)
	}
	tr := tar.NewReader(gz)
	var out []ArchiveEntry
	var total int64
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("包损坏：%w", err)
		}
		name := hdr.Name
		if strings.HasPrefix(name, "/") || strings.Contains(name, "..") {
			return nil, fmt.Errorf("路径不安全：%s", name)
		}
		if hdr.Typeflag != tar.TypeReg {
			return nil, fmt.Errorf("只允许普通文件，%s 是链接或其他类型", name)
		}
		if len(out) >= MaxArchiveFiles {
			return nil, fmt.Errorf("文件数超过上限 %d", MaxArchiveFiles)
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			return nil, fmt.Errorf("读 %s：%w", name, err)
		}
		total += int64(len(body))
		if total > MaxArchiveBytes {
			return nil, fmt.Errorf("解包后总量超过上限 %d 字节", MaxArchiveBytes)
		}
		sum := sha256.Sum256(body)
		out = append(out, ArchiveEntry{
			Path:       name,
			SHA256:     hex.EncodeToString(sum[:]),
			Size:       int64(len(body)),
			Executable: hdr.Mode&0o111 != 0,
		})
	}
	if len(out) == 0 {
		return nil, errors.New("空包")
	}
	// 排序：调用方逐条与清单比对时顺序确定。
	sortEntries(out)
	return out, nil
}

func sortEntries(e []ArchiveEntry) {
	for i := 1; i < len(e); i++ {
		for j := i; j > 0 && e[j].Path < e[j-1].Path; j-- {
			e[j], e[j-1] = e[j-1], e[j]
		}
	}
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}
```

> **给执行者的说明：** `sortStrings` / `sortEntries` 用插入排序实现以保证本任务自包含；如果 `slices.SortStrings` 在 Go 1.27 标准库可用，允许改用标准库（`go test` 通过即可），二选一。

`internal/share/wire.go` 末尾追加：

```go
// JobResult 是设备回报的指令结果（POST /api/device/jobs/{id}/result）。
// Status 取值见主设计 §7.5：ok / needs_secret / conflict / unsupported / failed。
type JobResult struct {
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}
```

同时 `internal/share/share.go` 末尾追加测试要用的辅助（sha + tar 改名/加符号链接只在测试用，放 `export_test.go` 更合规——**放在 `archive_test.go` 同包的独立文件 `archive_helpers_test.go`**）：

`internal/share/archive_helpers_test.go`：

```go
package share

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
)

func shaHexOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// renameEntry 构造一个含路径穿越条目的包（单文件，1 字节内容）。
func renameEntry(to string) []byte {
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	tw := tar.NewWriter(gz)
	hdr := &tar.Header{Name: to, Mode: 0o644, Size: 1, Typeflag: tar.TypeReg}
	tw.WriteHeader(hdr)
	tw.Write([]byte("x"))
	tw.Close()
	gz.Close()
	return out.Bytes()
}

// archiveWithSymlink 构造含符号链接条目的包。
func archiveWithSymlink(name, target string) []byte {
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	tw := tar.NewWriter(gz)
	hdr := &tar.Header{Name: name, Linkname: target, Typeflag: tar.TypeSymlink}
	tw.WriteHeader(hdr)
	tw.Close()
	gz.Close()
	return out.Bytes()
}
```

同时 `TestInspectArchiveRejectsTraversal` 的调用处改为 `renameEntry("../evil.md")`：

```go
func TestInspectArchiveRejectsTraversal(t *testing.T) {
	data := renameEntry("../evil.md")
	_, err := InspectArchive(data)
	if err == nil || !strings.Contains(err.Error(), "路径") {
		t.Fatalf("want traversal rejected, got %v", err)
	}
}
```

- [ ] **Step 4: 跑测试确认通过**

Run: `gofmt -w internal/share/ && go test ./internal/share/ -count=1 -v 2>&1 | grep -E "^--- " | head`
Expected: 全部 PASS（含原有 secrets/skill 测试）。

- [ ] **Step 5: 提交**

```bash
git add internal/share/archive.go internal/share/archive_test.go internal/share/archive_helpers_test.go internal/share/wire.go internal/share/wire_test.go
git commit -m "feat(share): canonical skill archive build/inspect + job result wire"
```

---

### Task 3: DB 层——prepare 指令、草稿、发布、列表、开关

迁移 `0002_shares.sql` 的表在 S1 已建好，本任务只加查询。三笔账里的 F9 / G6 也在本任务落地（归并查询）。

**Files:**
- Modify: `internal/db/shares.go`（末尾追加）
- Create: `internal/db/shares_publish_test.go`

- [ ] **Step 1: 写失败测试**

`internal/db/shares_publish_test.go`：

```go
package db

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"lumen/internal/share"
)

// 造两台设备（alice 两台 + bob 一台）与最小清单，供发布链路测试用。
func seedCatalog(t *testing.T, d *DB, owner, sessionHash, deviceName string, catalogOn bool, itemKey, itemName, contentSHA string) string {
	t.Helper()
	dev, err := d.UpsertDevice(owner, sessionHash, DeviceUpsert{
		Name: deviceName, Platform: "windows", Version: "t",
		Agents: []string{"claude", "codex"}, CatalogEnabled: catalogOn,
		LastSeenAt: nowMs(), CatalogOn: catalogOn, LastSeen: nowMs(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.ReplaceCatalog(dev.ID, []CatalogRow{{
		Kind: share.KindSkill, ItemKey: itemKey, Name: itemName,
		ContentSHA: contentSHA, Meta: `{"description":"d"}`, UpdatedAt: nowMs(),
	}}); err != nil {
		t.Fatal(err)
	}
	return dev.ID
}

func nowMs() int64 { return 1795800000000 }

func TestPrepareJobAndDraft(t *testing.T) {
	d := openSharesDB(t)
	owner := mustUser(t, d, "alice")
	devID := seedCatalog(t, d, owner.ID, "sess-a", "dev1", true,
		`C:\u\.claude\skills\demo`, "demo", "sha-1")

	jobID, draftID, err := d.CreatePrepareJob(owner.ID, devID, "", share.KindSkill, "k1")
	if err != nil {
		t.Fatal(err)
	}
	if jobID == "" || draftID == "" {
		t.Fatalf("empty ids: %q %q", jobID, draftID)
	}
	job, err := d.GetJob(jobID)
	if err != nil || job.Kind != "prepare" || job.State != "pending" || job.DraftID != draftID {
		t.Fatalf("job = %+v, %v", job, err)
	}
	draft, err := d.GetDraft(draftID)
	if err != nil || draft.State != "pending" || draft.ItemKey != `C:\u\.claude\skills\demo` {
		t.Fatalf("draft = %+v, %v", draft, err)
	}

	// 幂等：同设备同条目再 prepare → 复用同一份 pending 草稿与指令
	jobID2, draftID2, err := d.CreatePrepareJob(owner.ID, devID, "", share.KindSkill, "k1")
	if err != nil || jobID2 != jobID || draftID2 != draftID {
		t.Fatalf("prepare not idempotent: %q/%q vs %q/%q (%v)", jobID2, draftID2, jobID, draftID, err)
	}
}

func TestPrepareRejectsForeignDeviceAndUnknownItem(t *testing.T) {
	d := openSharesDB(t)
	alice := mustUser(t, d, "alice")
	bob := mustUser(t, d, "bob")
	devID := seedCatalog(t, d, alice.ID, "sess-a", "dev1", true, "k1", "demo", "sha-1")

	// bob 对 alice 的设备建 prepare → 拒绝
	if _, _, err := d.CreatePrepareJob(bob.ID, devID, "", share.KindSkill, "k1"); err == nil {
		t.Fatal("foreign device must be rejected")
	}
	// 清单里不存在的条目 → 拒绝
	if _, _, err := d.CreatePrepareJob(alice.ID, devID, "", share.KindSkill, "k-ghost"); err == nil {
		t.Fatal("unknown item must be rejected")
	}
}

func TestPublishFlow(t *testing.T) {
	d := openSharesDB(t)
	alice := mustUser(t, d, "alice")
	devID := seedCatalog(t, d, alice.ID, "sess-a", "dev1", true, "k1", "demo", "sha-1")
	jobID, draftID, _ := d.CreatePrepareJob(alice.ID, devID, "", share.KindSkill, "demo", "k1", "sha-1")

	// 设备把草稿置为 ready
	manifest := `{"name":"demo","files":[{"path":"SKILL.md","sha256":"abc","size":3,"executable":false}]}`
	if err := d.SetDraftReady(draftID, "sha-1", "arch-1", manifest, `[]`, 3, 1); err != nil {
		t.Fatal(err)
	}

	// 首次发布 → 版本 1
	if err := d.PublishDraft(draftID, "team", nowMs()); err != nil {
		t.Fatal(err)
	}
	shares, err := d.ListSharesForUser(alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(shares) != 1 {
		t.Fatalf("shares = %d, want 1", len(shares))
	}
	s := shares[0]
	if s.Kind != "skill" || s.Name != "demo" || s.OwnerUsername != "alice" ||
		s.Visibility != "team" || !s.Shared || s.CurrentVersion != 1 {
		t.Fatalf("share = %+v", s)
	}

	// 内容没变再发布 → ErrContentUnchanged
	if err := d.PublishDraft(draftID, "team", nowMs()); !errors.Is(err, ErrContentUnchanged) {
		t.Fatalf("err = %v, want ErrContentUnchanged", err)
	}

	// 草稿已消费：再 publish / 再查草稿都为空
	if _, err := d.GetDraft(draftID); err == nil {
		t.Fatal("consumed draft must be gone")
	}
	_ = jobID

	// 内容变化 → 版本 2
	jobID2, draftID2, _ := d.CreatePrepareJob(alice.ID, devID, s.ID, share.KindSkill, "demo", "k1", "sha-2")
	_ = jobID2
	if err := d.SetDraftReady(draftID2, "sha-2", "arch-2", manifest, `[]`, 3, 1); err != nil {
		t.Fatal(err)
	}
	if err := d.PublishDraft(draftID2, "team", nowMs()); err != nil {
		t.Fatal(err)
	}
	shares, _ = d.ListSharesForUser(alice.ID)
	if shares[0].CurrentVersion != 2 {
		t.Fatalf("version = %d, want 2", shares[0].CurrentVersion)
	}
}

func TestListSharesVisibility(t *testing.T) {
	d := openSharesDB(t)
	alice := mustUser(t, d, "alice")
	bob := mustUser(t, d, "bob")
	devID := seedCatalog(t, d, alice.ID, "sess-a", "dev1", true, "k1", "demo", "sha-1")
	jobID, draftID, _ := d.CreatePrepareJob(alice.ID, devID, "", share.KindSkill, "demo", "k1", "sha-1")
	d.SetDraftReady(draftID, "sha-1", "arch-1", `{"name":"demo","files":[]}`, `[]`, 0, 1)
	d.PublishDraft(draftID, "team", nowMs())

	// bob（team 可见）看得到，行里带 @发布者用户名
	bobs, _ := d.ListSharesForUser(bob.ID)
	if len(bobs) != 1 || bobs[0].OwnerUsername != "alice" {
		t.Fatalf("bob sees %+v", bobs)
	}
	// 开关关掉 → 只剩 alice 自己看得到
	if err := d.SetShareFlag(bobs[0].ID, alice.ID, boolPtr(false), nil, false); err != nil {
		t.Fatal(err)
	}
	bobs, _ = d.ListSharesForUser(bob.ID)
	if len(bobs) != 0 {
		t.Fatalf("bob sees %d shares after shared=0, want 0", len(bobs))
	}
	alices, _ := d.ListSharesForUser(alice.ID)
	if len(alices) != 1 || alices[0].Shared {
		t.Fatalf("owner must still see own (off) share: %+v", alices)
	}

	// admin 对 team 分享可开关；private 对 admin 不可见由谓词保证（此处覆盖开关路径）
	// bob 试图开关 alice 的分享 → 拒绝
	if err := d.SetShareFlag(bobs0ID(t, d, "bob"), alice.ID, boolPtr(true), nil, false); err == nil {
		t.Fatal("non-owner toggle must be rejected")
	}
	_ = jobID
}

func TestJobResultAndExpiry(t *testing.T) {
	d := openSharesDB(t)
	alice := mustUser(t, d, "alice")
	devID := seedCatalog(t, d, alice.ID, "sess-a", "dev1", true, "k1", "demo", "sha-1")
	jobID, _, _ := d.CreatePrepareJob(alice.ID, devID, "", share.KindSkill, "demo", "k1", "sha-1")

	if err := d.SetJobResult(jobID, "ok", `{"status":"ok","detail":"claude,codex"}`); err != nil {
		t.Fatal(err)
	}
	job, _ := d.GetJob(jobID)
	if job.State != "done" {
		t.Fatalf("state = %s, want done", job.State)
	}
	if !strings.Contains(job.Result, "ok") {
		t.Fatalf("result = %q", job.Result)
	}

	// 过期清扫：pending 且 expires_at < now → expired
	jobID2, _, _ := d.CreatePrepareJob(alice.ID, devID, "", share.KindSkill, "demo", "k1", "sha-1")
	if err := d.ExpireStale(nowMs() + 8*24*3600*1000); err != nil {
		t.Fatal(err)
	}
	job2, _ := d.GetJob(jobID2)
	if job2.State != "expired" {
		t.Fatalf("state = %s, want expired", job2.State)
	}
}

func TestListCatalogMergedFiltersDisabled(t *testing.T) {
	d := openSharesDB(t)
	alice := mustUser(t, d, "alice")
	// catalog 关闭的设备：清单行保留在库里，但归并视图不出现（F9）
	offID := seedCatalog(t, d, alice.ID, "sess-off", "dev-off", false, "k-off", "offitem", "sha-off")
	seedCatalog(t, d, alice.ID, "sess-on", "dev-on", true, "k-on", "onitem", "sha-on")

	merged, err := d.ListCatalogMerged(alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(merged) != 1 || merged[0].Name != "onitem" {
		t.Fatalf("merged = %+v; catalog_enabled=0 must be filtered (F9)", merged)
	}
	_ = offID
}

// 归并排序确定性（G6）：同设备同名列的顺序必须含 item_key 决胜。
func TestListCatalogMergedStableOrder(t *testing.T) {
	d := openSharesDB(t)
	alice := mustUser(t, d, "alice")
	devID := seedCatalog(t, d, alice.ID, "sess-a", "dev1", true, "k-b", "same", "sha-b")
	_ = devID
	if err := d.ReplaceCatalog(devID, []CatalogRow{
		{Kind: share.KindSkill, ItemKey: "k-b", Name: "same", ContentSHA: "sha-b", Meta: `{}`, UpdatedAt: nowMs()},
		{Kind: share.KindSkill, ItemKey: "k-a", Name: "same", ContentSHA: "sha-a", Meta: `{}`, UpdatedAt: nowMs()},
	}); err != nil {
		t.Fatal(err)
	}
	merged, err := d.ListCatalogMerged(alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(merged) != 2 || merged[0].ItemKey != "k-a" || merged[1].ItemKey != "k-b" {
		t.Fatalf("order not deterministic by item_key (G6): %+v", merged)
	}
}

func boolPtr(b bool) *bool { return &b }
```

> **给执行者的说明：** `seedCatalog` 里 `DeviceUpsert` 的字段名以 `internal/db/shares.go:28` 现有定义为准（上面按"Name/Platform/Version/Agents/CatalogEnabled/LastSeenAt"拼写；若真实字段名不同，以真实为准并保持测试语义不变）。`mustUser` 若 db 包已有同名助手直接复用；`openSharesDB` = `Open(filepath.Join(t.TempDir(), "t.db"))`（包内若无此助手则新建）。

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/db/ -run 'TestPrepare|TestPublish|TestListShares|TestJobResult|TestListCatalogMerged' -count=1`
Expected: 构建失败（`CreatePrepareJob` / `ErrContentUnchanged` / `ListSharesForUser` 等未定义）。

- [ ] **Step 3: 实现**

`internal/db/shares.go` 末尾追加（import 增加 `"errors"`、`"lumen/internal/share"` 若缺）：

```go
// ---- S2 发布：指令、草稿、版本、可见列表 ----

// ShareCanSeeSQL 是分享资源的唯一可见性谓词（主设计 §6），作用于别名为 s 的
// shares 表，占位符是 userID。开关开启的 team 分享对全员可见；其余只有发布者
// 本人可见（含已关闭的——否则无法重新开启）。admin 看不到 private 是有意偏离。
// 新增查询不得另写条件。
const ShareCanSeeSQL = `((s.visibility = 'team' AND s.shared = 1) OR s.owner_id = ?)`

// ErrContentUnchanged 表示草稿的 content_sha 与当前版本相同，没有可发布的变化。
var ErrContentUnchanged = errors.New("share: content unchanged")

// ErrNotAllowed 表示对该对象的操作不被允许（非本人 / 非可见对象）。
var ErrNotAllowed = errors.New("share: not allowed")

// DraftRow 是草稿的库行投影。
type DraftRow struct {
	ID         string
	OwnerID    string
	DeviceID   string
	ItemKey    string
	Kind       string
	Name       string
	State      string
	ContentSHA *string
	ArchiveSHA *string
	Definition *string
	Secrets    *string
	Error      string
}

// JobRow 是指令的库行投影。
type JobRow struct {
	ID      string
	Kind    string
	ShareID string
	DraftID string
	State   string
	Result  string
}

// CreatePrepareJob 为（设备, 条目）建 prepare 指令与 pending 草稿。
// 幂等：同设备同条目已有 pending 草稿时复用（返回既有 job/draft id）。
// 校验：设备属于 owner；条目在该设备清单里（prepare 要按 item_key 定位文件）。
func (d *DB) CreatePrepareJob(ownerID, deviceID, shareID, kind, itemKey string) (string, string, error) {
	var devOwner string
	err := d.QueryRow(`SELECT user_id FROM devices WHERE id = ?`, deviceID).Scan(&devOwner)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && devOwner != ownerID) {
		return "", "", ErrNotAllowed
	}
	if err != nil {
		return "", "", err
	}
	// 名字与内容指纹以清单行为准（网页只传 kind/deviceId/itemKey/shareId）
	var catName, contentSHA string
	err = d.QueryRow(`SELECT name, content_sha FROM device_catalog WHERE device_id = ? AND item_key = ?`,
		deviceID, itemKey).Scan(&catName, &contentSHA)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", fmt.Errorf("share: item not in device catalog: %s", itemKey)
	}
	if err != nil {
		return "", "", err
	}
	if shareID != "" {
		var cnt int
		if err := d.QueryRow(`SELECT count(*) FROM shares WHERE id = ? AND owner_id = ? AND kind = ? AND name = ?`,
			shareID, ownerID, kind, name).Scan(&cnt); err != nil {
			return "", "", err
		}
		if cnt != 1 {
			return "", "", ErrNotAllowed
		}
	}
	// 复用 pending：同设备同条目的进行中草稿（连同其指令）直接返回
	var draftID, jobID string
	err = d.QueryRow(`SELECT id FROM drafts WHERE device_id = ? AND item_key = ? AND state = 'pending'`,
		deviceID, itemKey).Scan(&draftID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		// 新建：draft + job 同事务
		tx, err := d.Begin()
		if err != nil {
			return "", "", err
		}
		defer tx.Rollback()
		draftID = NewID()
		now := time.Now().UnixMilli()
		_, err = tx.Exec(`INSERT INTO drafts (id, owner_id, share_id, kind, name, device_id, item_key,
			content_sha, state, created_at, expires_at) VALUES (?,?,?,?,?,?,?,?,?,'pending',?,?)`,
			draftID, ownerID, nilIfEmpty(shareID), kind, catName, deviceID, itemKey, contentSHA,
			now, now+24*3600*1000)
		if err != nil {
			return "", "", err
		}
		jobID = NewID()
		_, err = tx.Exec(`INSERT INTO jobs (id, device_id, user_id, kind, share_id, draft_id,
			state, created_by, created_at, expires_at) VALUES (?,?,?,?,?,?, 'pending', ?, ?, ?)`,
			jobID, deviceID, ownerID, "prepare", nilIfEmpty(shareID), draftID, ownerID, now, now+7*24*3600*1000)
		if err != nil {
			return "", "", err
		}
		if err := tx.Commit(); err != nil {
			return "", "", err
		}
		return jobID, draftID, nil
	case err != nil:
		return "", "", err
	}
	// 已有 pending 草稿：找它的 pending 指令；没有（已被标过期）就补一条
	err = d.QueryRow(`SELECT id FROM jobs WHERE draft_id = ? AND state = 'pending'`, draftID).Scan(&jobID)
	if errors.Is(err, sql.ErrNoRows) {
		jobID = NewID()
		if _, err := d.Exec(`INSERT INTO jobs (id, device_id, user_id, kind, share_id, draft_id,
			state, created_by, created_at, expires_at) VALUES (?,?,?,?,?,?, 'pending', ?, ?, ?)`,
			jobID, deviceID, ownerID, "prepare", nilIfEmpty(shareID), draftID, ownerID,
			time.Now().UnixMilli(), time.Now().UnixMilli()+7*24*3600*1000); err != nil {
			return "", "", err
		}
		return jobID, draftID, nil
	}
	if err != nil {
		return "", "", err
	}
	return jobID, draftID, nil
}

// GetDraft 读一份草稿；已消费（删除）/不存在返回 ErrNotFound。
func (d *DB) GetDraft(id string) (*DraftRow, error) {
	row := d.QueryRow(`SELECT id, owner_id, device_id, item_key, kind, name, state,
		content_sha, archive_sha, definition, secrets, error
		FROM drafts WHERE id = ? AND (expires_at IS NULL OR expires_at > ?)`, id, time.Now().UnixMilli())
	var r DraftRow
	var contentSHA, archiveSHA, definition, secrets sql.NullString
	err := row.Scan(&r.ID, &r.OwnerID, &r.DeviceID, &r.ItemKey, &r.Kind, &r.Name, &r.State,
		&contentSHA, &archiveSHA, &definition, &secrets, &r.Error)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	r.ContentSHA, r.ArchiveSHA, r.Definition, r.Secrets = ptrFromNull(contentSHA), ptrFromNull(archiveSHA), ptrFromNull(definition), ptrFromNull(secrets)
	return &r, nil
}

// SetDraftReady 设备把草稿置为 ready（内容就绪）。
func (d *DB) SetDraftReady(id, contentSHA, archiveSHA, definition, secrets string, size, fileCount int64) error {
	_, err := d.Exec(`UPDATE drafts SET state='ready', content_sha=?, archive_sha=?, definition=?, secrets=? WHERE id=? AND state='pending'`,
		contentSHA, archiveSHA, definition, secrets, id)
	return err
}

// SetDraftFailed 设备打包失败：草稿标记 failed 并记录原因。
func (d *DB) SetDraftFailed(id, errMsg string) error {
	_, err := d.Exec(`UPDATE drafts SET state='failed', error=? WHERE id=? AND state='pending'`, errMsg, id)
	return err
}

// GetJob 读一条指令。
func (d *DB) GetJob(id string) (*JobRow, error) {
	row := d.QueryRow(`SELECT id, kind, share_id, draft_id, state, result FROM jobs WHERE id = ?`, id)
	var r JobRow
	var shareID, draftID sql.NullString
	err := row.Scan(&r.ID, &r.Kind, &shareID, &draftID, &r.State, &r.Result)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	r.ShareID, r.DraftID = shareID.String, draftID.String
	return &r, nil
}

// ListPendingJobs 设备取指令：该设备全部 pending 指令（先做过期清扫）。
func (d *DB) ListPendingJobs(deviceID string) ([]JobRow, error) {
	now := time.Now().UnixMilli()
	if _, err := d.Exec(`UPDATE jobs SET state='expired' WHERE device_id=? AND state='pending' AND expires_at < ?`, deviceID, now); err != nil {
		return nil, err
	}
	rows, err := d.Query(`SELECT id, kind, share_id, draft_id, state, result FROM jobs
		WHERE device_id = ? AND state = 'pending' ORDER BY created_at`, deviceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []JobRow
	for rows.Next() {
		var r JobRow
		var shareID, draftID sql.NullString
		if err := rows.Scan(&r.ID, &r.Kind, &shareID, &draftID, &r.State, &r.Result); err != nil {
			return nil, err
		}
		r.ShareID, r.DraftID = shareID.String, draftID.String
		out = append(out, r)
	}
	return out, rows.Err()
}

// SetJobResult 记录指令结果：ok/needs_secret/conflict/unsupported → done，failed → failed。
// 重复回报无副作用（只接受 pending 状态的更新）。
func (d *DB) SetJobResult(id, status, detail string) error {
	state := "done"
	if status == "failed" {
		state = "failed"
	}
	res, err := json.Marshal(share.JobResult{Status: status, Detail: detail})
	if err != nil {
		return err
	}
	_, err = d.Exec(`UPDATE jobs SET state=?, result=?, done_at=? WHERE id=? AND state='pending'`,
		state, string(res), time.Now().UnixMilli(), id)
	return err
}

// ExpireStale 过期清扫：pending 超过 7 天的指令标 expired，过期的草稿删除。
func (d *DB) ExpireStale(now int64) error {
	if _, err := d.Exec(`UPDATE jobs SET state='expired' WHERE state='pending' AND expires_at < ?`, now); err != nil {
		return err
	}
	_, err := d.Exec(`DELETE FROM drafts WHERE state IN ('pending','failed') AND expires_at < ?`, now)
	return err
}

// ShareRow 是分享列表行：含发布者用户名（资源库共享列表的 @username，本次新增）。
type ShareRow struct {
	ID             string  `json:"id"`
	Kind           string  `json:"kind"`
	Name           string  `json:"name"`
	OwnerID        string  `json:"-"`
	OwnerUsername  string  `json:"ownerUsername"`
	Visibility     string  `json:"visibility"`
	Shared         bool    `json:"shared"`
	CurrentVersion int     `json:"currentVersion"`
	Description    string  `json:"description,omitempty"`
	CreatedAt      int64   `json:"createdAt"`
	UpdatedAt      int64   `json:"updatedAt"`
}

// ListSharesForUser 按 ShareCanSeeSQL 返回我可见的分享（主设计 §6 唯一谓词）。
func (d *DB) ListSharesForUser(userID string) ([]ShareRow, error) {
	return d.listShares(userID, "")
}

// GetShareRow 按 id 读一行（经谓词校验可见性）。
func (d *DB) GetShareRow(userID, id string) (*ShareRow, error) {
	rows, err := d.listShares(userID, id)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, ErrNotFound
	}
	return &rows[0], nil
}

func (d *DB) listShares(userID, id string) ([]ShareRow, error) {
	q := `SELECT s.id, s.kind, s.name, s.owner_id, u.username, s.visibility, s.shared,
		s.current_version, s.created_at, s.updated_at
		FROM shares s JOIN users u ON u.id = s.owner_id
		WHERE (` + ShareCanSeeSQL + `)`
	args := []any{userID}
	if id != "" {
		q += ` AND s.id = ?`
		args = append(args, id)
	}
	q += ` ORDER BY s.updated_at DESC`
	rows, err := d.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ShareRow{}
	for rows.Next() {
		var r ShareRow
		if err := rows.Scan(&r.ID, &r.Kind, &r.Name, &r.OwnerID, &r.OwnerUsername,
			&r.Visibility, &r.Shared, &r.CurrentVersion, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SetShareFlag 更新共享开关与可见性。权限：发布者；或 admin 对 team 分享
// （主设计 §8）。private 只有发布者能动（含 admin 的有意偏离，§6）。
func (d *DB) SetShareFlag(shareID, callerID string, isAdmin bool, shared, visibility *string) error {
	var ownerID, visibilityNow string
	err := d.QueryRow(`SELECT owner_id, visibility FROM shares WHERE id = ?`, shareID).
		Scan(&ownerID, &visibilityNow)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	allowed := ownerID == callerID || (isAdmin && visibilityNow == "team")
	if !allowed {
		return ErrNotAllowed
	}
	if shared != nil {
		if _, err := d.Exec(`UPDATE shares SET shared = ?, updated_at = ? WHERE id = ?`,
			boolToInt(*shared), time.Now().UnixMilli(), shareID); err != nil {
			return err
		}
	}
	if visibility != nil {
		// 可见性改动只有发布者能做：admin 改别人的可见性不在授权范围（§6）
		if ownerID != callerID {
			return ErrNotAllowed
		}
		if _, err := d.Exec(`UPDATE shares SET visibility = ?, updated_at = ? WHERE id = ?`,
			*visibility, time.Now().UnixMilli(), shareID); err != nil {
			return err
		}
	}
	return nil
}

// PublishDraft 把 ready 草稿发布为分享的新版本（事务）。
// 校验：草稿 ready 且调用者是 owner；设备清单条目名字与分享一致（§7.4）；
// 已有分享且 content_sha 相同 → ErrContentUnchanged。
func (d *DB) PublishDraft(draftID, visibility string, now int64) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var ownerID, deviceID, itemKey, kind, name, state string
	var contentSHA, definition, secrets sql.NullString
	err = tx.QueryRow(`SELECT owner_id, device_id, item_key, kind, name, state, content_sha, definition, secrets
		FROM drafts WHERE id = ?`, draftID).
		Scan(&ownerID, &deviceID, &itemKey, &kind, &name, &state, &contentSHA, &definition, &secrets)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if state != "ready" || !contentSHA.Valid || !definition.Valid {
		return fmt.Errorf("share: draft %s is not ready", draftID)
	}
	if visibility != "team" && visibility != "private" {
		return fmt.Errorf("share: bad visibility %q", visibility)
	}
	// 名字一致性：设备清单条目必须与分享同名（§7.4）
	var catName string
	if err := tx.QueryRow(`SELECT name FROM device_catalog WHERE device_id = ? AND item_key = ?`,
		deviceID, itemKey).Scan(&catName); err != nil {
		return err
	}
	if catName != name {
		return fmt.Errorf("share: device item renamed to %q, expected %q", catName, name)
	}

	// 找现有分享（同 owner+kind+name）与当前版本的内容指纹
	var shareID string
	var currentVersion int
	err = tx.QueryRow(`SELECT id, current_version FROM shares WHERE owner_id = ? AND kind = ? AND name = ?`,
		ownerID, kind, name).Scan(&shareID, &currentVersion)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		shareID = NewID()
		if _, err := tx.Exec(`INSERT INTO shares (id, kind, owner_id, name, visibility, shared,
			current_version, created_at, updated_at) VALUES (?,?,?,?,?,1,0,?,?)`,
			shareID, kind, ownerID, name, visibility, now, now); err != nil {
			return err
		}
		currentVersion = 0
	case err != nil:
		return err
	default:
		var lastSHA string
		err := tx.QueryRow(`SELECT content_sha FROM share_versions WHERE share_id = ? AND version = ?`,
			shareID, currentVersion).Scan(&lastSHA)
		if err != nil {
			return err
		}
		if lastSHA == contentSHA.String {
			return ErrContentUnchanged
		}
	}

	// share_versions 的 archive_sha：skill 从草稿的 archive_sha 带过来（blobs 主键），MCP 为 NULL
	var archiveSHA any
	if kind == share.KindSkill {
		var a sql.NullString
		if err := tx.QueryRow(`SELECT archive_sha FROM drafts WHERE id = ?`, draftID).Scan(&a); err != nil {
			return err
		}
		if a.Valid {
			archiveSHA = a.String
		}
	}
	if _, err := tx.Exec(`INSERT INTO share_versions (share_id, version, content_sha, archive_sha,
		definition, secrets, size, source_device_id, created_at)
		SELECT ?, ?, ?, ?, ?, ?, 0, device_id, ? FROM drafts WHERE id = ?`,
		shareID, currentVersion+1, contentSHA.String, archiveSHA, definition.String, secrets.String, now, draftID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE shares SET current_version = ?, updated_at = ? WHERE id = ?`,
		currentVersion+1, now, shareID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM drafts WHERE id = ?`, draftID); err != nil {
		return err
	}
	return tx.Commit()
}

// ListCatalogMerged 跨设备归并我的清单（资源库「我的」tab 的数据源）。
// F9：catalog_enabled = 0 的设备不出现。G6：排序含 item_key 决胜（确定性）。
func (d *DB) ListCatalogMerged(userID string) ([]CatalogEntry, error) {
	rows, err := d.Query(`SELECT c.device_id, c.kind, c.item_key, c.name, c.content_sha, c.meta, c.updated_at
		FROM device_catalog c JOIN devices d ON d.id = c.device_id
		WHERE d.user_id = ? AND d.catalog_enabled = 1
		ORDER BY c.kind, c.name, c.content_sha, c.device_id, c.item_key`, userID)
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

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func ptrFromNull(n sql.NullString) *string {
	if !n.Valid {
		return nil
	}
	return &n.String
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
```

> **给执行者的说明：**
> 1. `d.Begin()` / `d.QueryRow` / `d.Exec`：`DB` 结构体若是 `*sql.DB` 的薄包装，事务要用其底层 `*sql.Tx`——看 `internal/db/db.go` 现有事务写法（如 ACL 的 `SyncACL`）照抄模式。`sql.Tx` 上的 `QueryRow` 与 `*sql.DB` 同名同形，直接换接收者即可。
> 2. `ErrNotFound` 若 db 包已有（M1 的 user.go），复用；没有就定义 `var ErrNotFound = errors.New("db: not found")`。
> 3. import 需要补：`"database/sql"`、`"errors"`、`"fmt"`、`"time"`、`"encoding/json"`、`"lumen/internal/share"`（缺哪个补哪个）。
> 4. `mustUser`：db 包若无此助手，按现有测试的 `CreateUser` 模式写一个（返回 `*User`，含 ID）。
> 5. `openSharesDB(t)`：`Open(filepath.Join(t.TempDir(), "t.db"))` + `t.Cleanup(Close)`；若包内已有等价助手（如 user_test.go 里）直接复用。

- [ ] **Step 4: 跑测试确认通过**

Run: `gofmt -w internal/db/ && go test ./internal/db/ -count=1 -v 2>&1 | grep -E "^--- " | head -20`
Expected: 全部 PASS（含原有 shares 测试）。

- [ ] **Step 5: 提交**

```bash
git add internal/db/shares.go internal/db/shares_publish_test.go
git commit -m "feat(db): prepare jobs, drafts, publish and visible-shares queries (F9/G6)"
```

---

### Task 4: 服务端 API——prepare、草稿上传、发布、列表、详情、开关

**Files:**
- Modify: `internal/api/share_handlers.go`（末尾追加处理器 + 常量）
- Modify: `internal/api/server.go`（路由挂载）
- Modify: `internal/share/archive.go`（InspectArchive 返回文件内容，服务端做纵深扫描）
- Modify: `internal/share/archive_test.go`（对应断言）
- Create: `internal/api/share_api_test.go`

- [ ] **Step 1: 写失败测试**

`internal/api/share_api_test.go`：

```go
package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"lumen/internal/db"
	"lumen/internal/share"
)

// shareAPIEnv 是一组登录用户与一台已登记、已上报清单的设备。
type shareAPIEnv struct {
	userToken  string // alice 的 Bearer（网页与设备端点通用）
	deviceID   string
	otherToken string // bob 的 Bearer
	adminToken string // tester 的 Bearer（首用户自动 admin）
}

func newShareEnv(t *testing.T) (*Server, *httptest.Server, *shareAPIEnv) {
	t.Helper()
	s, tsrv := newTestServer(t)
	// 首用户 → admin
	admin := mustCreateUser(t, s, "tester")
	alice := mustCreateUser(t, s, "alice")
	bob := mustCreateUser(t, s, "bob")
	env := &shareAPIEnv{
		adminToken: login(t, tsrv, "tester", testUserPassword),
		userToken:  login(t, tsrv, "alice", testUserPassword),
		otherToken: login(t, tsrv, "bob", testUserPassword),
	}
	_ = admin
	_ = alice
	_ = bob

	// alice 登记设备（Bearer）并上报一条 skill 清单
	dev := share.DeviceInfo{
		Name: "dev1", Platform: "windows", Version: "t",
		Agents: []string{"claude", "codex"}, CatalogEnabled: true,
	}
	body, _ := json.Marshal(dev)
	req, _ := http.NewRequest("POST", tsrv.URL+"/api/device/register", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+env.userToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var devOut struct {
		ID string `json:"id"`
	}
	json.NewDecoder(resp.Body).Decode(&devOut)
	resp.Body.Close()
	env.deviceID = devOut.ID
	if env.deviceID == "" {
		t.Fatal("no device id")
	}

	manifest := `{"name":"demo","description":"d","files":[` +
		`{"path":"SKILL.md","sha256":"` + shaHexTest("hello") + `","size":5,"executable":false}]}`
	rep := share.CatalogReport{
		Skills: []share.CatalogItem{{
			Key: "C:\\u\\skills\\demo", Name: "demo", ContentSHA: shaHexTest("hello"),
			Agents: []string{"claude"}, Description: "d", Size: 5, FileCount: 1,
		}},
		MCPs: []share.CatalogItem{},
	}
	if err := putCatalogBody(t, tsrv.URL, env.userToken, rep); err != nil {
		t.Fatal(err)
	}
	_ = manifest
	return s, tsrv, env
}

func shaHexTest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// putCatalogBody 直接构造 catalog 上传（PUT /api/device/catalog，Bearer）。
func putCatalogBody(t *testing.T, tsURL, token string, rep share.CatalogReport) error {
	t.Helper()
	body, _ := json.Marshal(rep)
	req, _ := http.NewRequest("PUT", tsURL+"/api/device/catalog", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("catalog %d: %s", resp.StatusCode, b)
	}
	return nil
}

func prepareShare(t *testing.T, tsrv *httptest.Server, token, deviceID, itemKey string) (jobID, draftID string) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{
		"kind": share.KindSkill, "deviceId": deviceID, "itemKey": itemKey,
	})
	req, _ := http.NewRequest("POST", tsrv.URL+"/api/shares/prepare", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		JobID   string `json:"jobId"`
		DraftID string `json:"draftId"`
	}
	json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("prepare %d", resp.StatusCode)
	}
	return out.JobID, out.DraftID
}

// draftMultipart 打一份 skill 草稿的 multipart 体。
func draftMultipart(t *testing.T, files map[string][]byte, fields map[string]string) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	fw, _ := mw.CreateFormFile("archive", "archive.tar.gz")
	fw.Write(files["__archive__"])
	mw.Close()
	return &buf, mw.FormDataContentType()
}

func uploadDraft(t *testing.T, tsrv *httptest.Server, token, draftID string, body *bytes.Buffer, ctype string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("POST", tsrv.URL+"/api/shares/drafts/"+draftID, body)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", ctype)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp.StatusCode, string(b)
}

func TestPrepareAndDraftLifecycle(t *testing.T) {
	s, tsrv, env := newShareEnv(t)
	_ = s
	hello := []byte("hello")
	files := map[string][]byte{"SKILL.md": hello}
	arch, err := share.BuildArchive(files, nil)
	if err != nil {
		t.Fatal(err)
	}
	sha := shaHexTest("hello")

	jobID, draftID := prepareShare(t, tsrv, env.userToken, env.deviceID, "C:\\u\\skills\\demo")

	// 设备上传草稿（Bearer； bob 的 token 不行——草稿属于 alice 的设备）
	fields := map[string]string{
		"kind": share.KindSkill, "name": "demo", "contentSha": sha,
		"definition": `{"name":"demo","description":"d","files":[{"path":"SKILL.md","sha256":"` + sha + `","size":5,"executable":false}]}`,
		"secrets":    `[]`, "size": "5", "fileCount": "1", "archiveSha": shaHexTest(arch),
	}
	mb, ctype := draftMultipart(t, map[string][]byte{"__archive__": arch}, fields)
	if st, body := uploadDraft(t, tsrv, env.otherToken, draftID, mb, ctype); st != 403 {
		t.Fatalf("foreign upload = %d %s, want 403", st, body)
	}
	mb2, ctype2 := draftMultipart(t, map[string][]byte{"__archive__": arch}, fields)
	if st, _ := uploadDraft(t, tsrv, env.userToken, draftID, mb2, ctype2); st != 200 {
		t.Fatalf("upload = %d", st)
	}

	// 发布 → 版本 1；共享列表带 @发布者用户名
	pub, _ := json.Marshal(map[string]string{"visibility": "team"})
	req, _ := http.NewRequest("POST", tsrv.URL+"/api/shares/drafts/"+draftID+"/publish", bytes.NewReader(pub))
	req.Header.Set("Authorization", "Bearer "+env.userToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("publish = %d", resp.StatusCode)
	}

	// bob 的列表能看到，行里带 ownerUsername=alice
	st, body, _ := authedDo(t, tsrv, "GET", env.otherToken, "/api/shares?kind=skill")
	if st != 200 || !strings.Contains(body, `"ownerUsername":"alice"`) {
		t.Fatalf("list = %d %s", st, body)
	}
	// 内容没变再发布 → 409 content_unchanged
	jobID2, draftID2 := prepareShare(t, tsrv, env.userToken, env.deviceID, "C:\\u\\skills\\demo")
	_ = jobID2
	fields["archiveSha"] = shaHexTest(arch)
	mb3, ct3 := draftMultipart(t, map[string][]byte{"__archive__": arch}, fields)
	uploadDraft(t, tsrv, env.userToken, draftID2, mb3, ct3)
	req2, _ := http.NewRequest("POST", tsrv.URL+"/api/shares/drafts/"+draftID2+"/publish", bytes.NewReader(pub))
	req2.Header.Set("Authorization", "Bearer "+env.userToken)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	b2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if resp2.StatusCode != 409 || !strings.Contains(string(b2), "content_unchanged") {
		t.Fatalf("unchanged publish = %d %s", resp2.StatusCode, b2)
	}
}

func TestDraftUploadServerSideScan(t *testing.T) {
	_, tsrv, env := newShareEnv(t)
	// 打包含密钥的文件：客户端被绕过时，服务端扫描兜底
	bad := []byte("token = \"sk-ant-abcdefghijklmnopqrst\"\n")
	files := map[string][]byte{"SKILL.md": bad}
	arch, err := share.BuildArchive(files, nil)
	if err != nil {
		t.Fatal(err)
	}
	sha := shaHexTest("hello")
	jobID, draftID := prepareShare(t, tsrv, env.userToken, env.deviceID, "C:\\u\\skills\\demo")
	_ = jobID
	fields := map[string]string{
		"kind": share.KindSkill, "name": "demo", "contentSha": sha,
		"definition": `{"name":"demo","files":[{"path":"SKILL.md","sha256":"` + shaHexTest("hello") + `","size":5,"executable":false}]}`,
		"secrets":    `[]`, "size": "5", "fileCount": "1", "archiveSha": shaHexTest(arch),
	}
	mb, ctype := draftMultipart(t, map[string][]byte{"__archive__": files["SKILL.md"], "x": nil}, fields)
	_ = mb
	// 重新构造：archive 字段放真实包
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		mw.WriteField(k, v)
	}
	fw, _ := mw.CreateFormFile("archive", "archive.tar.gz")
	fw.Write(arch)
	mw.Close()
	if st, body := uploadDraft(t, tsrv, env.userToken, draftID, &buf, mw.FormDataContentType()); st != 400 {
		t.Fatalf("server scan = %d %s, want 400 blocked", st, body)
	}
}

func TestTogglePermissions(t *testing.T) {
	s, tsrv, env := newShareEnv(t)
	_ = s
	hello := []byte("hello")
	arch, _ := share.BuildArchive(map[string][]byte{"SKILL.md": hello}, nil)
	sha := shaHexTest("hello")
	_, draftID := prepareShare(t, tsrv, env.userToken, env.deviceID, "C:\\u\\skills\\demo")
	fields := map[string]string{
		"kind": share.KindSkill, "name": "demo", "contentSha": sha,
		"definition": `{"name":"demo","files":[{"path":"SKILL.md","sha256":"` + sha + `","size":5,"executable":false}]}`,
		"secrets":    `[]`, "size": "5", "fileCount": "1", "archiveSha": shaHexTest(arch),
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		mw.WriteField(k, v)
	}
	fw, _ := mw.CreateFormFile("archive", "archive.tar.gz")
	fw.Write(arch)
	mw.Close()
	uploadDraft(t, tsrv, env.userToken, draftID, &buf, mw.FormDataContentType())
	pub, _ := json.Marshal(map[string]string{"visibility": "team"})
	req, _ := http.NewRequest("POST", tsrv.URL+"/api/shares/drafts/"+draftID+"/publish", bytes.NewReader(pub))
	req.Header.Set("Authorization", "Bearer "+env.userToken)
	http.DefaultClient.Do(req)

	// 拿 share id
	_, body, _ := authedDo(t, tsrv, "GET", env.userToken, "/api/shares?kind=skill")
	var list struct {
		Shares []struct {
			ID     string `json:"id"`
			Shared bool   `json:"shared"`
		} `json:"shares"`
	}
	json.Unmarshal([]byte(body), &list)
	if len(list.Shares) != 1 {
		t.Fatalf("list = %s", body)
	}
	id := list.Shares[0].ID

	// bob 不能开关 alice 的 team 分享
	tog, _ := json.Marshal(map[string]any{"shared": false})
	reqB, _ := http.NewRequest("PUT", tsrv.URL+"/api/shares/skill/"+id, bytes.NewReader(tog))
	reqB.Header.Set("Authorization", "Bearer "+env.otherToken)
	respB, err := http.DefaultClient.Do(reqB)
	if err != nil {
		t.Fatal(err)
	}
	respB.Body.Close()
	if respB.StatusCode != 403 {
		t.Fatalf("bob toggle = %d, want 403", respB.StatusCode)
	}
	// alice 自己可以
	reqA, _ := http.NewRequest("PUT", tsrv.URL+"/api/shares/skill/"+id, bytes.NewReader(tog))
	reqA.Header.Set("Authorization", "Bearer "+env.userToken)
	respA, err := http.DefaultClient.Do(reqA)
	if err != nil {
		t.Fatal(err)
	}
	respA.Body.Close()
	if respA.StatusCode != 200 {
		t.Fatalf("owner toggle = %d", respA.StatusCode)
	}
	// bob 现在看不到了（shared=0）
	_, body2, _ := authedDo(t, tsrv, "GET", env.otherToken, "/api/shares?kind=skill")
	if strings.Contains(body2, id) {
		t.Fatalf("bob still sees toggled-off share: %s", body2)
	}
}

func TestDeviceCatalogE12Validation(t *testing.T) {
	_, tsrv, env := newShareEnv(t)
	// meta 不是合法 JSON → 400（E12：校验进 API 层）
	rep := share.CatalogReport{
		Skills: []share.CatalogItem{{
			Key: "k", Name: "n", ContentSHA: "s", Agents: []string{"claude"},
		}},
		MCPs: []share.CatalogItem{},
	}
	body, _ := json.Marshal(rep)
	// 直接改 meta 为非法 JSON 的原始字节
	body = []byte(strings.Replace(string(body),
		`"meta":{}`, `"meta":{broken`, 1))
	req, _ := http.NewRequest("PUT", tsrv.URL+"/api/device/catalog", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+env.userToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatalf("broken meta = %d, want 400", resp.StatusCode)
	}
}
```

> **给执行者的说明：**
> 1. `draftMultipart` 的 `files["__archive__"]` 约定是测试本地约定——`uploadDraft` 只消费 body 与 ctype；第二个测试里直接重构造了一遍，说明该助手在 archive 字段上不通用，**把两个测试统一改为直接用 `multipart.NewWriter` 内联构造**（第一处也改），删除 `draftMultipart` 助手，避免约定混乱。
> 2. `handleDeviceRegister` 的响应体若无 `id` 字段，从响应 cookie/直接查 db（`s.DB.ListMyDevices`）拿设备 id——以现有响应为准，测试照实调整。
> 3. import 需要补：`"crypto/sha256"`、`"encoding/hex"`、`"io"`、`"lumen/internal/share"`（缺哪个补哪个）。

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/api/ -run 'TestPrepare|TestDraft|TestToggle|TestDeviceCatalogE12' -count=1`
Expected: 构建失败（`/api/shares/prepare` 路由与 handler 未定义）。

- [ ] **Step 3: 实现**

(a) `internal/share/archive.go` 的 `InspectArchive` 改为同时返回文件内容（服务端纵深扫描用）：

```go
func InspectArchive(data []byte) ([]ArchiveEntry, map[string][]byte, error) {
```

返回值多一个 `contents`（路径 → 字节）；三处 `return nil, ...` 补第三个 `nil`；成功路径构造 `contents` map 一并返回。`archive_test.go` 的两处调用点接住新返回值。

(b) `internal/api/share_handlers.go` 末尾追加：

```go
// ---- S2 发布（设计文档 §7.4、§8）：prepare、草稿、发布、列表、详情、开关 ----

// maxDraftBody 是草稿上传的 multipart 上限：20MB 的包 + 表单余量。
const maxDraftBody = 25 << 20

// handleSharePrepare 网页（cookie/Bearer）：开启分享或发新版本——为
// （设备, 条目）建 prepare 指令与 pending 草稿。幂等：复用进行中的草稿。
func (s *Server) handleSharePrepare(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	user := UserFrom(r)
	var in struct {
		Kind     string `json:"kind"`
		DeviceID string `json:"deviceId"`
		ItemKey  string `json:"itemKey"`
		ShareID  string `json:"shareId,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil ||
		(in.Kind != share.KindSkill && in.Kind != share.KindMCP) ||
		in.DeviceID == "" || in.ItemKey == "" {
		writeErr(w, 400, "bad_request")
		return
	}
	jobID, draftID, err := s.DB.CreatePrepareJob(user.ID, in.DeviceID, in.ShareID, in.Kind, in.ItemKey)
	if err != nil {
		writeDBErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"jobId": jobID, "draftId": draftID})
}

// writeDBErr 把 db 层哨兵映射为 HTTP 状态码。
func writeDBErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, db.ErrNotFound):
		writeErr(w, 404, "not_found")
	case errors.Is(err, db.ErrNotAllowed):
		writeErr(w, 403, "not_allowed")
	case errors.Is(err, db.ErrContentUnchanged):
		writeErr(w, 409, "content_unchanged")
	default:
		writeErr(w, 500, "internal")
	}
}

// handleDraftUpload 设备上传打包好的草稿（只认 Bearer；主设计 §8）。
// multipart 字段：kind、name、contentSha、definition（JSON）、secrets（JSON 数组）、
// size、fileCount（skill）、archiveSha（skill）+ 文件字段 archive（仅 skill）。
// 服务端纵深：解包逐文件再跑一次 redact 扫描（§10.4），客户端被绕过也拦得住。
func (s *Server) handleDraftUpload(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.registeredDevice(w, r)
	if !ok {
		return
	}
	draftID := chi.URLParam(r, "id")
	r.Body = http.MaxBytesReader(w, r.Body, maxDraftBody)
	if err := r.ParseMultipartForm(maxDraftBody); err != nil {
		writeErr(w, 400, "bad_request")
		return
	}
	draft, err := s.DB.GetDraft(draftID)
	if err != nil {
		writeDBErr(w, err)
		return
	}
	// 草稿必须属于这台设备（所有者 + 来源设备一致）
	if draft.OwnerID != dev.UserID || draft.DeviceID != dev.ID {
		writeErr(w, 403, "not_allowed")
		return
	}
	if draft.State != "pending" {
		writeErr(w, 409, "draft_not_pending")
		return
	}
	kind := r.FormValue("kind")
	name := r.FormValue("name")
	contentSha := r.FormValue("contentSha")
	definition := r.FormValue("definition")
	secretsRaw := r.FormValue("secrets")
	if kind != draft.Kind || name != draft.Name || contentSha != deref(draft.ContentSHA) {
		writeErr(w, 400, "mismatch")
		return
	}

	switch kind {
	case share.KindSkill:
		file, hdr, err := r.FormFile("archive")
		if err != nil {
			writeErr(w, 400, "archive_required")
			return
		}
		defer file.Close()
		archive, err := io.ReadAll(file)
		if err != nil {
			writeErr(w, 400, "archive_read")
			return
		}
		entries, contents, err := share.InspectArchive(archive)
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": "archive_invalid", "detail": err.Error()})
			return
		}
		// 与清单逐条比对
		var manifest share.SkillManifest
		if err := json.Unmarshal([]byte(definition), &manifest); err != nil {
			writeErr(w, 400, "bad_definition")
			return
		}
		if !share.ValidName(manifest.Name) || manifest.Name != name {
			writeErr(w, 400, "bad_name")
			return
		}
		if manifest.ContentSHA() != contentSha {
			writeErr(w, 400, "content_sha_mismatch")
			return
		}
		if len(entries) != len(manifest.Files) {
			writeErr(w, 400, "manifest_mismatch")
			return
		}
		for i, e := range entries {
			f := manifest.Files[i]
			if e.Path != f.Path || e.SHA256 != f.SHA256 || e.Size != f.Size || e.Executable != f.Executable {
				writeErr(w, 400, "manifest_mismatch")
				return
			}
			// 纵深扫描：命中即阻止（客户端已拦过一次，这里是第二道闸）
			for _, hit := range redact.MatchFileBytes(e.Path, contents[e.Path]) {
				_ = hit
				writeJSON(w, 400, map[string]string{
					"error":  "blocked_by_redact",
					"detail": e.Path,
				})
				return
			}
		}
		archiveSHA := sha256HexOfBytes(archive)
		if r.FormValue("archiveSha") != archiveSHA {
			writeErr(w, 400, "archive_sha_mismatch")
			return
		}
		// 包落到 blob 目录（内容寻址；S3 安装时从这里下载）
		if err := s.storeShareArchive(archiveSHA, archive); err != nil {
			writeErr(w, 500, "internal")
			return
		}
		if err := s.DB.SetDraftReady(draftID, contentSha, archiveSHA, definition, secretsRaw,
			int64(len(archive)), int64(len(entries))); err != nil {
			writeErr(w, 500, "internal")
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})

	case share.KindMCP:
		var spec share.MCPSpec
		if err := json.Unmarshal([]byte(definition), &spec); err != nil {
			writeErr(w, 400, "bad_definition")
			return
		}
		if !share.ValidName(spec.Name) || spec.Name != name {
			writeErr(w, 400, "bad_name")
			return
		}
		switch spec.Transport {
		case share.TransportStdio, share.TransportHTTP, share.TransportSSE:
		default:
			writeErr(w, 400, "bad_transport")
			return
		}
		if spec.ContentSHA() != contentSha {
			writeErr(w, 400, "content_sha_mismatch")
			return
		}
		// 槽一致性：definition 里出现的每个 {{lumen-secret:X}} 都在 secrets 清单
		// 里，反之亦然（leftover 的"阻止"发生在客户端，服务端拿不到原始值）
		var slots []string
		if err := json.Unmarshal([]byte(secretsRaw), &slots); err != nil {
			writeErr(w, 400, "bad_secrets")
			return
		}
		inDef := collectSlots(spec)
		if !sameStrings(inDef, slots) {
			writeErr(w, 400, "secrets_mismatch")
			return
		}
		if err := s.DB.SetDraftReady(draftID, contentSha, "", definition, secretsRaw, 0, 0); err != nil {
			writeErr(w, 500, "internal")
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	default:
		writeErr(w, 400, "bad_request")
	}
}

// collectSlots 收集中立定义里出现的全部密钥槽名。
func collectSlots(spec share.MCPSpec) []string {
	seen := map[string]bool{}
	var out []string
	add := func(v string) {
		if slot, ok := share.SecretSlot(v); ok && !seen[slot] {
			seen[slot] = true
			out = append(out, slot)
		}
	}
	for _, a := range spec.Args {
		add(a)
	}
	for _, v := range spec.Env {
		add(v)
	}
	for _, v := range spec.Headers {
		add(v)
	}
	add(spec.URL)
	return out
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	set := make(map[string]bool, len(a))
	for _, s := range a {
		set[s] = true
	}
	for _, s := range b {
		if !set[s] {
			return false
		}
	}
	return true
}

func sha256HexOfBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// storeShareArchive 把 skill 包落到 BlobDir（内容寻址：blobs/<archive_sha>）。
// 与 transcript blob 同目录复用（主设计 §5：archive_sha 同时是 blobs 主键）。
func (s *Server) storeShareArchive(sha string, data []byte) error {
	dir := filepath.Join(s.BlobDir, "blobs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, sha), data, 0o644)
}

// handleDraftPublish 草稿确认发布（网页；发布者本人）。
func (s *Server) handleDraftPublish(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	draftID := chi.URLParam(r, "id")
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var in struct {
		Visibility string `json:"visibility"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		in.Visibility = "team" // 缺省 team（主设计 §7.4）
	}
	draft, err := s.DB.GetDraft(draftID)
	if err != nil {
		writeDBErr(w, err)
		return
	}
	if draft.OwnerID != user.ID {
		writeErr(w, 403, "not_allowed")
		return
	}
	if err := s.DB.PublishDraft(draftID, in.Visibility, time.Now().UnixMilli()); err != nil {
		writeDBErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handleDraftDiscard 放弃草稿（网页；发布者本人）。
func (s *Server) handleDraftDiscard(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	draftID := chi.URLParam(r, "id")
	draft, err := s.DB.GetDraft(draftID)
	if err != nil {
		writeDBErr(w, err)
		return
	}
	if draft.OwnerID != user.ID {
		writeErr(w, 403, "not_allowed")
		return
	}
	if err := s.DB.DeleteDraft(draftID); err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handleSharesList 我可见的分享（共享 tab 数据源；行带 @发布者用户名）。
func (s *Server) handleSharesList(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	shares, err := s.DB.ListSharesForUser(user.ID)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	kind := r.URL.Query().Get("kind")
	if kind != "" {
		filtered := shares[:0]
		for _, sRow := range shares {
			if sRow.Kind == kind {
				filtered = append(filtered, sRow)
			}
		}
		shares = filtered
	}
	writeJSON(w, 200, map[string]any{"shares": shares})
}

// handleShareToggle 共享开关与可见性（发布者；admin 可对 team 分享）。
func (s *Server) handleShareToggle(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	kind := chi.URLParam(r, "kind")
	id := chi.URLParam(r, "id")
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var in struct {
		Shared     *bool   `json:"shared"`
		Visibility *string `json:"visibility"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, 400, "bad_request")
		return
	}
	row, err := s.DB.GetShareRow(user.ID, id)
	if err != nil {
		writeDBErr(w, err)
		return
	}
	if row.Kind != kind {
		writeErr(w, 404, "not_found")
		return
	}
	if err := s.DB.SetShareFlag(id, user.ID, user.Role == "admin", in.Shared, in.Visibility); err != nil {
		writeDBErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
```

> **给执行者的说明：**
> 1. `deref(*string)` 若包内没有，写 `func deref(s *string) string { if s == nil { return "" }; return *s }`。
> 2. `handleDraftUpload` 里 `writeJSON(... return)` 连写是故意的：一个文件命中就整体拒绝（全有或全无，不落任何东西）。错误体里给文件路径，不给命中值。
> 3. import 需要补：`"io"`、`"os"`、`"path/filepath"`、`"lumen/internal/redact"`、`"lumen/internal/share"` 已有（share_handlers.go 现有 imports 之外补缺）。
> 4. `sha256HexOfBytes` 若 internal/share 已有等价导出（没有——sha256Hex 未导出），保留本文件私有实现。

(c) `internal/api/server.go` 路由：在 `prot.Get("/shares/catalog", ...)` 之后追加：

```go
			prot.Post("/shares/prepare", s.handleSharePrepare)
			prot.Get("/shares", s.handleSharesList)
			prot.Get("/shares/{kind}/{id}", s.handleShareDetail)
			prot.Put("/shares/{kind}/{id}", s.handleShareToggle)
			prot.Post("/shares/drafts/{id}/publish", s.handleDraftPublish)
			prot.Delete("/shares/drafts/{id}", s.handleDraftDiscard)
			dev.Post("/shares/drafts/{id}", s.handleDraftUpload)
			dev.Post("/device/jobs/{id}/result", s.handleJobResult)
```

注意 `GET /shares/{kind}/{id}` 与 `GET /shares/catalog` 的路由冲突：chi 按注册顺序匹配静态段优先，把 `/shares/catalog` 保持在前（现状已是），并在 `handleShareDetail` 里对 `kind` 做合法值校验（非 skill/mcp → 404）。

`handleShareDetail`（追加上一步的处理器之后）：

```go
// handleShareDetail 分享详情：版本历史 + 当前版本定义预览（草稿确认卡之外，
// 我的发布区的"查看"也用它）。
func (s *Server) handleShareDetail(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	kind := chi.URLParam(r, "kind")
	id := chi.URLParam(r, "id")
	if kind != share.KindSkill && kind != share.KindMCP {
		writeErr(w, 404, "not_found")
		return
	}
	row, err := s.DB.GetShareRow(user.ID, id)
	if err != nil {
		writeDBErr(w, err)
		return
	}
	versions, definition, secrets, err := s.DB.ShareVersions(id)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{
		"share":      row,
		"versions":   versions,
		"definition": definition,
		"secrets":    secrets,
	})
}
```

`internal/db/shares.go` 补 `ShareVersions`：

```go
// ShareVersionRow 是版本历史的一行。
type ShareVersionRow struct {
	Version    int    `json:"version"`
	ContentSHA string `json:"contentSha"`
	Size       int64  `json:"size"`
	CreatedAt  int64  `json:"createdAt"`
}

// ShareVersions 返回版本历史（新在前）与当前版本的定义、密钥清单。
func (d *DB) ShareVersions(shareID string) ([]ShareVersionRow, string, string, error) {
	rows, err := d.Query(`SELECT version, content_sha, size, created_at FROM share_versions
		WHERE share_id = ? ORDER BY version DESC`, shareID)
	if err != nil {
		return nil, "", "", err
	}
	defer rows.Close()
	var versions []ShareVersionRow
	for rows.Next() {
		var v ShareVersionRow
		if err := rows.Scan(&v.Version, &v.ContentSHA, &v.Size, &v.CreatedAt); err != nil {
			return nil, "", "", err
		}
		versions = append(versions, v)
	}
	if err := rows.Err(); err != nil {
		return nil, "", "", err
	}
	var definition, secrets string
	if len(versions) > 0 {
		err = d.QueryRow(`SELECT definition, secrets FROM share_versions WHERE share_id = ? AND version = ?`,
			shareID, versions[0].Version).Scan(&definition, &secrets)
		if err != nil {
			return nil, "", "", err
		}
	}
	return versions, definition, secrets, nil
}
```

- [ ] **Step 3b: E12——清单行校验收进 API 层（设计增补 §4）**

`handleDeviceCatalog` 的行构造循环里，append 之前加行校验（meta 必须是合法 JSON 且非空对象、name 非空；违规整批 400）：

```go
// validCatalogRow 是 E12 的行校验（设计增补 2026-11-28 §4）：清单行的 meta
// 必须是合法 JSON 且非空对象，name 非空。S1 时 DB 层原样保存；S2 起由 API 层
// 校验，坏行拒绝整批上报。
func validCatalogRow(name, meta string) bool {
	if name == "" {
		return false
	}
	var v any
	if err := json.Unmarshal([]byte(meta), &v); err != nil {
		return false
	}
	obj, ok := v.(map[string]any)
	return ok && len(obj) > 0
}
```

并在 `handleDeviceCatalog` 的行构造循环里、`rows = append(...)` 之前加：

```go
		if !validCatalogRow(item.Name, item.MetaJSON()) {
			writeErr(w, 400, "bad_catalog_row")
			return
		}
```

> **给执行者的说明：** `item.MetaJSON()` 的确切调用形态以 `handleDeviceCatalog` 现有循环里构造 `db.CatalogRow` 的代码为准（CatalogItem 的 meta 字段是 JSON 字符串）——把校验插在 append 之前、用行内现成的 meta 与 name 值即可。测试 `TestDeviceCatalogE12Validation` 会逼出这一步（不改就 400 出不来）。

- [ ] **Step 4: 跑测试确认通过**

Run: `gofmt -w internal/ && go test ./internal/api/ ./internal/share/ -count=1 2>&1 | tail -4`
Expected: `ok` 两包（原有 + 新增测试）。

- [ ] **Step 5: 提交**

```bash
git add internal/api/share_handlers.go internal/api/server.go internal/api/share_api_test.go internal/db/shares.go internal/share/archive.go internal/share/archive_test.go
git commit -m "feat(api): publish flow — prepare, draft upload with server-side scan, publish, shares list"
```

---

### Task 5: 设备取指令与结果回报

**Files:**
- Modify: `internal/api/share_handlers.go`（`handleDeviceJobs` 填充 pending 指令；新增 `handleJobResult`）
- Modify: `internal/client/share.go`（`PostJobResult`）
- Test: `internal/api/share_api_test.go`（追加）

- [ ] **Step 1: 写失败测试**

`internal/api/share_api_test.go` 追加：

```go
// 设备能取到 prepare 指令并回报结果；重复回报无副作用。
func TestDeviceJobDistribution(t *testing.T) {
	_, tsrv, env := newShareEnv(t)
	jobID, _ := prepareShare(t, tsrv, env.userToken, env.deviceID, "C:\\u\\skills\\demo")

	// 设备取指令
	req, _ := http.NewRequest("GET", tsrv.URL+"/api/device/jobs", nil)
	req.Header.Set("Authorization", "Bearer "+env.userToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var jobs share.JobsResponse
	json.NewDecoder(resp.Body).Decode(&jobs)
	resp.Body.Close()
	if len(jobs.Jobs) != 1 || jobs.Jobs[0].ID != jobID || jobs.Jobs[0].Kind != "prepare" {
		t.Fatalf("jobs = %+v", jobs.Jobs)
	}

	// 回报结果
	res, _ := json.Marshal(share.JobResult{Status: "ok", Detail: "claude"})
	req2, _ := http.NewRequest("POST", tsrv.URL+"/api/device/jobs/"+jobID+"/result", bytes.NewReader(res))
	req2.Header.Set("Authorization", "Bearer "+env.userToken)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != 200 {
		t.Fatalf("result = %d", resp2.StatusCode)
	}
	// 再取：已完成的指令不再出现
	req3, _ := http.NewRequest("GET", tsrv.URL+"/api/device/jobs", nil)
	req3.Header.Set("Authorization", "Bearer "+env.userToken)
	resp3, err := http.DefaultClient.Do(req3)
	if err != nil {
		t.Fatal(err)
	}
	var jobs2 share.JobsResponse
	json.NewDecoder(resp3.Body).Decode(&jobs2)
	resp3.Body.Close()
	if len(jobs2.Jobs) != 0 {
		t.Fatalf("done job still listed: %+v", jobs2.Jobs)
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/api/ -run TestDeviceJobDistribution -count=1`
Expected: FAIL（jobs 为空——S1 的 handleDeviceJobs 返回空列表）。

- [ ] **Step 3: 实现**

`internal/api/share_handlers.go`：`handleDeviceJobs` 的 `writeJSON` 之前改为查库：

```go
	jobs, err := s.DB.ListPendingJobs(dev.ID)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	out := make([]share.Job, 0, len(jobs))
	for _, j := range jobs {
		out = append(out, share.Job{
			ID:      j.ID,
			Kind:    j.Kind,
			ShareID: j.ShareID,
			DraftID: j.DraftID,
		})
	}
	writeJSON(w, 200, share.JobsResponse{
		Jobs:    out,
		Revoked: []share.ShareRef{},
		Updates: []share.UpdateRef{},
	})
```

新增（与 Task 4 的处理器同文件）：

```go
// handleJobResult 设备回报指令结果。重复回报无副作用（只接受 pending 的更新）。
// 只有设备所有者可回报（SessionHashFrom 定位设备 → 校验指令属于它）。
func (s *Server) handleJobResult(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.registeredDevice(w, r)
	if !ok {
		return
	}
	jobID := chi.URLParam(r, "id")
	job, err := s.DB.GetJob(jobID)
	if err != nil {
		writeDBErr(w, err)
		return
	}
	if job.DeviceID != dev.ID {
		writeErr(w, 403, "not_allowed")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var in share.JobResult
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil ||
		(in.Status != "ok" && in.Status != "needs_secret" &&
			in.Status != "conflict" && in.Status != "unsupported" && in.Status != "failed") {
		writeErr(w, 400, "bad_request")
		return
	}
	if err := s.DB.SetJobResult(jobID, in.Status, in.Detail); err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
```

> **给执行者的说明：** `JobRow` 需要暴露 device 归属——给 `JobRow` 加 `DeviceID string` 字段（SELECT 与 Scan 里加 `device_id`）；处理器里用 `job.DeviceID != dev.ID` 判断。`internal/client/share.go` 追加：

```go
// PostJobResult 回报指令结果（重复回报无副作用）。
func PostJobResult(ctx context.Context, host, token, jobID string, result share.JobResult) error {
	return doJSON(ctx, http.MethodPost, host, "/api/device/jobs/"+jobID+"/result", result, token, nil)
}
```

- [ ] **Step 4: 跑测试确认通过**

Run: `gofmt -w internal/ && go test ./internal/api/ ./internal/client/ -count=1 2>&1 | tail -3`
Expected: 两包 `ok`。

- [ ] **Step 5: 提交**

```bash
git add internal/api/share_handlers.go internal/api/share_api_test.go internal/client/share.go internal/db/shares.go
git commit -m "feat(api): device job distribution and result reporting"
```

---

### Task 6: 客户端执行 prepare——打包与草稿上传

**Files:**
- Modify: `internal/share/wire.go`（`Job` 加 `ItemKey`）
- Modify: `internal/db/shares.go`（`ListPendingJobs` JOIN drafts 取 item_key；`JobRow` 加字段）
- Modify: `internal/api/share_handlers.go`（填充 `ItemKey`）
- Create: `internal/library/draft.go`
- Create: `internal/library/draft_test.go`
- Modify: `internal/library/library.go`（Tick 分发 prepare 指令）

- [ ] **Step 0: Job wire 加 ItemKey（prepare 需要 item_key 定位设备上的文件，主设计 §10 有意为之）**

`internal/share/wire.go` 的 `Job` 结构加一行：

```go
type Job struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"` // prepare | install | uninstall
	ShareID string `json:"shareId"`
	Version int    `json:"version,omitempty"`
	DraftID string `json:"draftId,omitempty"`
	ItemKey string `json:"itemKey,omitempty"` // prepare：设备上的真实路径或 <agent>/<name>
	Reason  string `json:"reason,omitempty"`  // uninstall：user 或 revoked
}
```

`internal/db/shares.go`：`JobRow` 加 `ItemKey string` 字段；`ListPendingJobs` 的查询改为 JOIN drafts 取 item_key：

```go
	rows, err := d.Query(`SELECT j.id, j.kind, j.share_id, j.draft_id, j.state, j.result, d.item_key
		FROM jobs j LEFT JOIN drafts d ON d.id = j.draft_id
		WHERE j.device_id = ? AND j.state = 'pending' ORDER BY j.created_at`, deviceID)
```

（Scan 相应多接 `&r.ItemKey`。）`internal/api/share_handlers.go` 的 `handleDeviceJobs` 填充处加 `ItemKey: j.ItemKey`。

- [ ] **Step 1: 写失败测试**

`internal/library/draft_test.go`：

```go
package library

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"lumen/internal/agentcfg"
	"lumen/internal/share"
)

func TestPrepareDraftFromSkillDir(t *testing.T) {
	// 造一个干净 skill 目录（无密钥）
	home := t.TempDir()
	dir := filepath.Join(home, ".claude", "skills", "demo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: demo\n---\nbody"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 先隔离 HOME 再 Fill：Fill 有非空早退，顺序错了会指向真实家目录
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)

	var captured []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := make([]byte, r.ContentLength+1)
		n, _ := r.Body.Read(b)
		if strings.HasPrefix(r.URL.Path, "/api/shares/drafts/") {
			captured = b[:n]
			w.Write([]byte(`{"ok":true}`))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/result") {
			w.Write([]byte(`{"ok":true}`))
			return
		}
		w.WriteHeader(404)
	}))
	defer srv.Close()

	agents := agentcfg.Config{}
	if err := agents.Fill(); err != nil {
		t.Fatal(err)
	}

	s := &Syncer{cfg: Config{ServerURL: srv.URL, Token: "tok"}}
	job := share.Job{ID: "j1", Kind: "prepare", DraftID: "d1", ItemKey: dir}
	status, detail, err := s.runPrepare(context.Background(), job, agents)
	if err != nil {
		t.Fatal(err)
	}
	if status != "ok" {
		t.Fatalf("status = %s detail = %s", status, detail)
	}
	if !strings.Contains(string(captured), `"name":"demo"`) {
		t.Fatalf("draft body missing name: %s", captured)
	}
}
```


密钥阻断用例（同一文件追加）：

```go
func TestPrepareDraftBlocksOnSecret(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".claude", "skills", "leaky")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"),
		[]byte("---\nname: leaky\n---\nkey = sk-ant-abcdefghijklmnopqrst"), 0o644); err != nil {
		t.Fatal(err)
	}
	var bodies []string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := make([]byte, r.ContentLength+1)
		n, _ := r.Body.Read(b)
		mu.Lock()
		bodies = append(bodies, string(b[:n]))
		mu.Unlock()
		w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	agents := agentcfg.Config{}
	if err := agents.Fill(); err != nil {
		t.Fatal(err)
	}
	s := &Syncer{cfg: Config{ServerURL: srv.URL, Token: "tok"}}
	job := share.Job{ID: "j2", Kind: "prepare", DraftID: "d2", ItemKey: dir}
	status, detail, err := s.runPrepare(context.Background(), job, agents)
	if err != nil {
		t.Fatal(err)
	}
	if status != "failed" || !strings.Contains(detail, "SKILL.md") {
		t.Fatalf("status = %s detail = %s; want blocked with file name", status, detail)
	}
	for _, b := range bodies {
		if strings.Contains(b, "sk-ant-abcdefghijklmnopqrst") {
			t.Fatal("secret value leaked in upload")
		}
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/library/ -run TestPrepareDraft -count=1`
Expected: 构建失败，`undefined: runPrepare`。

- [ ] **Step 3: 实现**

`internal/library/draft.go`：

```go
// prepare 指令的执行（设计文档 §7.3）：按 item_key 定位本机内容，打包成草稿
// 并上传。密钥命中时阻断（failed），绝不上传命中内容。
package library

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"lumen/internal/agentcfg"
	"lumen/internal/client"
	"lumen/internal/redact"
	"lumen/internal/share"
)

// runPrepare 执行一条 prepare 指令，返回（结果状态, 给用户看的明细）。
// err 非 nil 表示本轮环境级失败（如临时目录读不了），不回报，下一轮重试。
func (s *Syncer) runPrepare(ctx context.Context, job share.Job, agents agentcfg.Config) (string, string, error) {
	switch {
	case job.Kind != "prepare":
		return "", "", fmt.Errorf("runPrepare got job kind %q", job.Kind)
	case strings.ContainsRune(job.ItemKey, 0):
		return "", "", fmt.Errorf("bad item_key")
	}

	if strings.HasPrefix(job.ItemKey, "mcp/") {
		return s.prepareMCP(ctx, job, agents)
	}
	return s.prepareSkill(ctx, job, agents)
}

// prepareSkill 打包一个 skill 目录。
func (s *Syncer) prepareSkill(ctx context.Context, job share.Job, agents agentcfg.Config) (string, string, error) {
	files := map[string][]byte{}
	exec := map[string]bool{}
	var manifest share.SkillManifest
	err := filepath.WalkDir(job.ItemKey, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == job.ItemKey {
			return nil
		}
		rel, rerr := filepath.Rel(job.ItemKey, p)
		if rerr != nil {
			return rerr
		}
		rel = filepath.ToSlash(rel)
		if share.SkillExcluded(rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return fmt.Errorf("%s：链接条目", rel)
		}
		if d.IsDir() {
			return nil
		}
		body, rerr := os.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		if hits := redact.MatchFileBytes(rel, body); len(hits) > 0 {
			parts := make([]string, 0, len(hits))
			for _, h := range hits {
				parts = append(parts, fmt.Sprintf("%s:%d", rel, h.Line))
			}
			return blockedErr{strings.Join(parts, ", ")}
		}
		files[rel] = body
		exec[rel] = isExecutable(d)
		return nil
	})
	var blocked blockedErr
	if err != nil {
		if errorsAsBlocked(err, &blocked) {
			return "failed", "命中敏感内容：" + blocked.detail, nil
		}
		return "", "", err
	}
	if len(files) == 0 {
		return "", "", fmt.Errorf("目录为空：%s", job.ItemKey)
	}
	// manifest 从文件集构造（与扫描同源）：sha、大小、可执行位；SKILL.md 的
	// frontmatter 给名字与描述
	var manifest share.SkillManifest
	for rel := range files {
		manifest.Files = append(manifest.Files, share.SkillFile{
			Path: rel, SHA256: shaHex(files[rel]), Size: int64(len(files[rel])),
			Executable: exec[rel],
		})
	}
	sortManifestFiles(manifest.Files)
	manifest.Name = filepath.Base(strings.TrimSuffix(job.ItemKey, "/"))
	if body, ok := files["SKILL.md"]; ok {
		if n, desc := share.ParseFrontmatter(body); n != "" {
			manifest.Name = n
		}
		manifest.Description = share.ClipDescription(desc)
	}
	if !share.ValidName(manifest.Name) {
		return "failed", "目录名不能用于分享（先在本机改名）：" + manifest.Name, nil
	}
	archive, err := share.BuildArchive(files, exec)
	if err != nil {
		return "", "", err
	}
	definition, err := json.Marshal(manifest)
	if err != nil {
		return "", "", err
	}
	fields := map[string]string{
		"kind":       share.KindSkill,
		"name":       name,
		"contentSha": manifest.ContentSHA(),
		"definition": string(definition),
		"secrets":    "[]",
		"size":       fmt.Sprint(manifest.TotalSize()),
		"fileCount":  fmt.Sprint(len(manifest.Files)),
		"archiveSha": shaHex(archive),
	}
	if err := client.UploadDraft(ctx, s.cfg.ServerURL, s.cfg.Token, job.DraftID, fields, archive); err != nil {
		return "", "", err
	}
	return "ok", "", nil
}

type blockedErr struct{ detail string }

func (e blockedErr) Error() string { return "blocked: " + e.detail }

func errorsAsBlocked(err error, out *blockedErr) bool {
	b, ok := err.(blockedErr)
	if ok {
		*out = b
	}
	return ok
}


func sortManifestFiles(files []share.SkillFile) {
	for i := 1; i < len(files); i++ {
		for j := i; j > 0 && files[j].Path < files[j-1].Path; j-- {
			files[j], files[j-1] = files[j-1], files[j]
		}
	}
}

// prepareMCP 打包一个 MCP 条目：读原始定义 → 提取密钥槽 → leftover 阻断 → 上传。
func (s *Syncer) prepareMCP(ctx context.Context, job share.Job, agents agentcfg.Config) (string, string, error) {
	// item_key = <agent>/<name>
	agent, name, found := strings.Cut(strings.TrimPrefix(job.ItemKey, "mcp/"), "/")
	if !found {
		return "", "", fmt.Errorf("bad mcp item_key %q", job.ItemKey)
	}
	specs, err := agents.ReadMCP(agent)
	if err != nil {
		return "", "", err
	}
	var raw *share.MCPSpec
	for i := range specs {
		if specs[i].Name == name {
			raw = &specs[i]
			break
		}
	}
	if raw == nil {
		return "", "", fmt.Errorf("mcp %s not found in %s config", name, agent)
	}
	masked, slots, leftover := share.ExtractSecrets(*raw, redact.ContainsSecret)
	if len(leftover) > 0 {
		return "failed", "有像密钥的值没有规则能变成槽：" + strings.Join(leftover, "; "), nil
	}
	definition, err := masked.Canonical()
	if err != nil {
		return "", "", err
	}
	slotsJSON, err := json.Marshal(slots)
	if err != nil {
		return "", "", err
	}
	fields := map[string]string{
		"kind":       share.KindMCP,
		"name":       name,
		"contentSha": masked.ContentSHA(),
		"definition": string(definition),
		"secrets":    string(slotsJSON),
	}
	if err := client.UploadDraft(ctx, s.cfg.ServerURL, s.cfg.Token, job.DraftID, fields, nil); err != nil {
		return "", "", err
	}
	return "ok", "", nil
}

func shaHex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
```

> **给执行者的说明：**
> 1. import 补：`"crypto/sha256"`、`"encoding/hex"`、`"errors"`、`"io"`（缺哪个补哪个）。
> 4. Windows 可执行位：复用 scan.go 现行的 `isExecutable(d fs.DirEntry)`。
> 5. skill 的 detail 里绝不含命中值，只有文件与行号（redact.MatchFileBytes 的约定）。
> 6. MCP 的 leftover detail 里 `leftover` 元素是位置描述（如 `env/FOO`），不含值（share.ExtractSecrets 的既有行为）。

`internal/library/library.go`：Tick 里 PullJobs 之后分发 prepare 指令（放在 `catalogOn` 检查之前——指令优先于上报）：

```go
	for _, job := range pulled.Jobs {
		if job.Kind != "prepare" {
			// S3 才有 install/uninstall；出现即记录并跳过
			s.infof("job %s kind=%s 需要更新的客户端，跳过", job.ID, job.Kind)
			continue
		}
		status, detail, err := s.runPrepare(ctx, job, s.cfg.Agents)
		if err != nil {
			// 本轮环境级失败：不回报，下轮重试
			s.errorf("prepare %s: %v", job.ID, err)
			return
		}
		if err := client.PostJobResult(ctx, s.cfg.ServerURL, s.cfg.Token, job.ID,
			share.JobResult{Status: status, Detail: detail}); err != nil {
			s.errorf("job result %s: %v", job.ID, err)
			return
		}
		s.infof("prepare %s → %s", job.ItemKey, status)
	}
```

（`pulled` 是 PullJobs 的返回值——把现有 `if _, err := client.PullJobs(...)` 改为 `pulled, err := client.PullJobs(...)`，错误分支保持。）

`internal/client/share.go` 追加：

```go
// UploadDraft 上传打包好的草稿（multipart；字段名与服务端 handleDraftUpload 对齐）。
// archive 仅 skill 有；MCP 传 nil。
func UploadDraft(ctx context.Context, host, token, draftID string, fields map[string]string, archive []byte) error {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	names := make([]string, 0, len(fields))
	for k := range fields {
		names = append(names, k)
	}
	sort.Strings(names) // 稳定顺序，测试断言友好
	for _, k := range names {
		if err := mw.WriteField(k, fields[k]); err != nil {
			return err
		}
	}
	if archive != nil {
		fw, err := mw.CreateFormFile("archive", "archive.tar.gz")
		if err != nil {
			return err
		}
		if _, err := fw.Write(archive); err != nil {
			return err
		}
	}
	if err := mw.Close(); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		normalizeHost(host)+"/api/shares/drafts/"+draftID, &buf)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		return &apiError{Status: resp.StatusCode, Code: strings.TrimSpace(string(b))}
	}
	return nil
}

// PostJobResult 回报指令结果（重复回报无副作用）。
func PostJobResult(ctx context.Context, host, token, jobID string, result share.JobResult) error {
	return doJSON(ctx, http.MethodPost, host, "/api/device/jobs/"+jobID+"/result", result, token, nil)
}
```

（import 补：`"bytes"`、`"mime/multipart"`、`"sort"`、`"strings"`、`"io"`。）

- [ ] **Step 4: 跑测试确认通过**

Run: `gofmt -w internal/ && go test ./internal/library/ ./internal/client/ ./internal/api/ -count=1 2>&1 | tail -4`
Expected: 三包 `ok`。

- [ ] **Step 5: 提交**

```bash
git add internal/share/wire.go internal/db/shares.go internal/api/share_handlers.go internal/library/draft.go internal/library/draft_test.go internal/library/library.go internal/client/share.go
git commit -m "feat(library): execute prepare jobs — package skills/MCPs with secret slots"
```

---

### Task 7: 资源库前端（三 tab 重构）

**Files:**
- Modify: `web/src/pages/Shares.tsx`（整页重写）
- Modify: `web/src/pages/List.tsx`（入口文案「分享」→「资源库」，若有）

- [ ] **Step 1: 重写 Shares.tsx**

完整替换为以下实现（三个 tab：我的 / 共享 / 设备；共享 tab 本里程碑为只读列表 + `@发布者用户名`，导入按钮在 S3 落地后启用——先渲染占位按钮并置灰，title 写"v0.2.0 后半部分上线"）：

```tsx
import { useEffect, useMemo, useState, type ReactNode } from "react";
import { Link, useNavigate } from "react-router-dom";
import { api, fetchMe, type SessionUser } from "../api";

type Tab = "mine" | "shared" | "devices";

interface CatalogEntry {
  deviceId: string;
  kind: "skill" | "mcp";
  itemKey: string;
  name: string;
  contentSha: string;
  meta: string;
  updatedAt: number;
}

interface DeviceRow {
  id: string;
  name: string;
  platform: string;
  version: string;
  agents: string[];
  catalogEnabled: boolean;
  autoSyncOwn: boolean;
  lastSeenAt: number;
}

interface ShareRow {
  id: string;
  kind: "skill" | "mcp";
  name: string;
  ownerUsername: string;
  visibility: string;
  shared: boolean;
  currentVersion: number;
  updatedAt: number;
}

interface DraftRow {
  id: string;
  shareId: string | null;
  kind: "skill" | "mcp";
  name: string;
  deviceName: string;
  state: "pending" | "ready" | "failed";
  definition?: string;
  secrets?: string;
  error?: string;
}

const OFFLINE_MS = 3 * 60 * 1000;

function KindBadge({ kind }: { kind: string }) {
  return (
    <span
      className={`shrink-0 rounded border px-1.5 py-0.5 text-[10px] font-medium ${
        kind === "skill"
          ? "border-sky-800 bg-sky-950/60 text-sky-300"
          : "border-amber-800 bg-amber-950/60 text-amber-300"
      }`}
    >
      {kind === "skill" ? "Skill" : "MCP"}
    </span>
  );
}

function TabButton({ active, onClick, children }: { active: boolean; onClick: () => void; children: ReactNode }) {
  return (
    <button
      onClick={onClick}
      className={`rounded-md px-3 py-1.5 text-sm transition-colors ${
        active
          ? "bg-zinc-100 font-medium text-zinc-900"
          : "border border-zinc-700 text-zinc-300 hover:border-zinc-500 hover:text-zinc-100"
      }`}
    >
      {children}
    </button>
  );
}

export default function Shares() {
  const navigate = useNavigate();
  const [tab, setTab] = useState<Tab>("mine");
  const [me, setMe] = useState<SessionUser | null | undefined>(undefined);
  const [catalog, setCatalog] = useState<CatalogEntry[]>([]);
  const [devices, setDevices] = useState<DeviceRow[]>([]);
  const [shares, setShares] = useState<ShareRow[]>([]);
  const [drafts, setDrafts] = useState<DraftRow[]>([]);
  const [busyItem, setBusyItem] = useState<string | null>(null);

  useEffect(() => {
    fetchMe().then((r) => setMe(r.user)).catch(() => setMe(null));
  }, []);

  function reload() {
    api<{ catalog: CatalogEntry[] }>("/api/shares/catalog").then((r) => setCatalog(r.catalog ?? []));
    api<{ devices: DeviceRow[] }>("/api/devices").then((r) => setDevices(r.devices ?? []));
    api<{ shares: ShareRow[] }>("/api/shares").then((r) => setShares(r.shares ?? []));
    // S1 契约：草稿确认卡需要 pending/ready 草稿。S2 API 里草稿在 /api/shares/catalog
    // 之外没有列表端点——从 shares 列表的 drafts 端点读：这里用 catalog + shares 拼。
  }
  useEffect(reload, []);

  const now = Date.now();
  const myShares = shares.filter((s) => s.ownerUsername === me?.username);
  const sharedRows = shares; // team 可见的全部分享（含自己的）

  const catalogByDevice = useMemo(() => {
    const map = new Map<string, CatalogEntry[]>();
    for (const e of catalog) {
      const list = map.get(e.deviceId) ?? [];
      list.push(e);
      map.set(e.deviceId, list);
    }
    return map;
  }, [catalog]);

  function deviceName(id: string): string {
    return devices.find((d) => d.id === id)?.name ?? "设备";
  }

  async function toggleShare(e: CatalogEntry) {
    setBusyItem(e.itemKey);
    try {
      await api("/api/shares/prepare", {
        method: "POST",
        body: JSON.stringify({ kind: e.kind, deviceId: e.deviceId, itemKey: e.itemKey }),
      });
      // S2 的草稿确认卡依赖 drafts 列表端点——本任务先用 shares 列表轮询，
      // 草稿出现后由 reload 刷新（drafts 端点在 S2 API 范围内）。
      setTimeout(reload, 1500);
    } finally {
      setBusyItem(null);
    }
  }

  async function setShared(s: ShareRow, shared: boolean) {
    setBusyItem(s.id);
    try {
      await api(`/api/shares/${s.kind}/${s.id}`, {
        method: "PUT",
        body: JSON.stringify({ shared }),
      });
      setTimeout(reload, 300);
    } finally {
      setBusyItem(null);
    }
  }

  if (me === undefined) {
    return <div className="flex min-h-screen items-center justify-center text-sm text-zinc-500">加载中…</div>;
  }

  return (
    <div className="mx-auto max-w-4xl px-4 py-6">
      <div className="mb-4 flex items-end justify-between gap-4">
        <h1 className="text-xl font-semibold tracking-tight">资源库</h1>
        <div className="flex items-center gap-2">
          <TabButton active={tab === "mine"} onClick={() => setTab("mine")}>我的</TabButton>
          <TabButton active={tab === "shared"} onClick={() => setTab("shared")}>共享</TabButton>
          <TabButton active={tab === "devices"} onClick={() => setTab("devices")}>设备</TabButton>
          <Link to="/" className="rounded-md border border-zinc-700 px-2.5 py-1.5 text-sm text-zinc-300 hover:border-zinc-500 hover:text-zinc-100">
            ← 返回
          </Link>
        </div>
      </div>

      {tab === "mine" && (
        <div className="space-y-4">
          {drafts.length > 0 && (
            <div className="rounded-xl border border-amber-800/60 bg-amber-950/30 p-4">
              <h2 className="mb-2 text-sm font-semibold text-amber-300">待确认的草稿</h2>
              {drafts.map((d) => (
                <div key={d.id} className="mb-2 rounded-lg border border-zinc-800 bg-zinc-900/60 p-3 text-sm">
                  <span className="mr-2 font-medium text-zinc-100">{d.name}</span>
                  <span className="text-zinc-500">来自 {deviceName(d.deviceId)}</span>
                </div>
              ))}
              <p className="text-xs text-zinc-500">
                草稿打包完成后出现在这里；预览与确认发布在下一版本提供。
              </p>
            </div>
          )}

          <p className="rounded-lg border border-zinc-800 bg-zinc-900/50 px-4 py-3 text-sm text-zinc-400">
            这是各台设备上报的 skill 与 MCP 清单（只有名字、描述等元数据）。右侧开关打开后，
            内容才会打包并进入共享；全程默认不分享。
          </p>

          {[...catalogByDevice.entries()].map(([deviceId, entries]) => (
            <div key={deviceId} className="rounded-xl border border-zinc-800 bg-zinc-900/50 p-4">
              <h2 className="mb-2 text-sm font-semibold text-zinc-300">
                {deviceName(deviceId)}
                <span className="ml-2 text-xs text-zinc-600">{entries.length} 项</span>
              </h2>
              <div className="space-y-2">
                {entries.map((e) => {
                  const published = myShares.find((s) => s.kind === e.kind && s.name === e.name);
                  return (
                    <div key={e.itemKey} className="flex items-center gap-3 rounded-lg border border-zinc-800 px-3 py-2">
                      <KindBadge kind={e.kind} />
                      <div className="min-w-0 flex-1">
                        <div className="truncate text-sm text-zinc-200">{e.name}</div>
                        <div className="truncate text-xs text-zinc-500">
                          {e.agents.join(" / ")}
                          {e.contentSha && published ? ` · v${published.currentVersion}` : ""}
                        </div>
                      </div>
                      {e.nameClash && (
                        <span className="text-xs text-red-400">同名冲突，不能分享</span>
                      )}
                      {published ? (
                        <label className="flex shrink-0 items-center gap-2 text-xs text-zinc-400">
                          共享
                          <input
                            type="checkbox"
                            checked={published.shared}
                            onChange={(ev) => setShared(published, ev.target.checked)}
                            className="h-4 w-4"
                          />
                        </label>
                      ) : (
                        <button
                          onClick={() => toggleShare(e)}
                          disabled={busyItem === e.itemKey || e.nameClash}
                          className="shrink-0 rounded-md border border-zinc-700 px-2.5 py-1 text-xs text-zinc-300 hover:border-zinc-500 hover:text-zinc-100 disabled:opacity-40"
                        >
                          {busyItem === e.itemKey ? "处理中…" : "开启分享"}
                        </button>
                      )}
                    </div>
                  );
                })}
              </div>
            </div>
          ))}

          {catalog.length === 0 && (
            <p className="text-sm text-zinc-500">设备还没有上报清单；装了 lumen 的设备每分钟上报一次。</p>
          )}
        </div>
      )}

      {tab === "shared" && (
        <div className="space-y-2">
          {sharedRows.length === 0 && (
            <p className="text-sm text-zinc-500">团队还没有共享任何 skill 或 MCP。</p>
          )}
          {sharedRows.map((s) => (
            <div key={s.id} className="flex items-center gap-3 rounded-lg border border-zinc-800 bg-zinc-900/50 px-3 py-2">
              <KindBadge kind={s.kind} />
              <div className="min-w-0 flex-1">
                <div className="truncate text-sm text-zinc-200">{s.name}</div>
                <div className="truncate text-xs text-zinc-500">
                  @{s.ownerUsername} · v{s.currentVersion} · {new Date(s.updatedAt).toLocaleString()}
                  {s.ownerUsername === me?.username && " （自己的）"}
                </div>
              </div>
              <button
                disabled
                title="导入功能在 v0.2.0 后半部分上线"
                className="shrink-0 rounded-md border border-zinc-700 px-2.5 py-1 text-xs text-zinc-500"
              >
                导入
              </button>
            </div>
          ))}
        </div>
      )}

      {tab === "devices" && (
        <div className="space-y-2">
          {devices.map((d) => (
            <div key={d.id} className="flex items-center gap-3 rounded-lg border border-zinc-800 bg-zinc-900/50 px-3 py-2">
              <div className="min-w-0 flex-1">
                <div className="text-sm text-zinc-200">
                  {d.name}
                  {now - d.lastSeenAt < OFFLINE_MS ? (
                    <span className="ml-2 text-xs text-emerald-400">在线</span>
                  ) : (
                    <span className="ml-2 text-xs text-zinc-600">离线</span>
                  )}
                </div>
                <div className="text-xs text-zinc-500">
                  {d.platform} · {d.agents.join(" / ")} · 清单上报{d.catalogEnabled ? "开" : "关"}
                </div>
              </div>
            </div>
          ))}
          {devices.length === 0 && <p className="text-sm text-zinc-500">还没有登记过设备。</p>}
        </div>
      )}
    </div>
  );
}
```

> **给执行者的说明：**
> 2. `drafts` 状态在本任务由空数组起步（S2 API 没有"列草稿"端点；草稿确认卡的完整预览/发布在 S2 计划的 Task 8 之后由**本计划的修订记录**跟踪——如果 API 里加了 `GET /api/shares/drafts?deviceId=` 列表端点，接上它；否则草稿确认卡在 Task 8 之后补一个 `GET /api/shares/drafts` 列表端点并接上）。**为避免半成品 UI：Task 8 里包含一个 `GET /api/shares/drafts` 列表端点（返回当前用户全部 pending/ready 草稿 + 设备名），接进本页。**
> 3. `List.tsx` 的入口链接若文案是「分享」，改为「资源库」。
> 4. `setShared` 调用的 `PUT /api/shares/{kind}/{id}` 只传 `{shared}`；可见性下拉在草稿确认卡里（发布时）。

- [ ] **Step 2: 补草稿列表端点（服务端 + 接线）**

`internal/api/share_handlers.go` 追加：

```go
// handleDraftsList 当前用户的进行中草稿（网页"我的"tab 的草稿确认卡）。
func (s *Server) handleDraftsList(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	drafts, err := s.DB.ListDraftsForUser(user.ID)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"drafts": drafts})
}
```

`internal/db/shares.go` 追加：

```go
// DraftListRow 是草稿确认卡的行。
type DraftListRow struct {
	ID       string `json:"id"`
	ShareID  string `json:"shareId"`
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	DeviceID string `json:"deviceId"`
	State    string `json:"state"`
	ContentSHA string `json:"-"`
	Definition string `json:"definition,omitempty"`
	Secrets    string `json:"secrets,omitempty"`
	Error      string `json:"error,omitempty"`
}

// ListDraftsForUser 当前用户全部未过期草稿（新在前）。
func (d *DB) ListDraftsForUser(userID string) ([]DraftListRow, error) {
	rows, err := d.Query(`SELECT id, share_id, kind, name, device_id, state, content_sha, definition, secrets, error
		FROM drafts WHERE owner_id = ? AND expires_at > ? ORDER BY created_at DESC`,
		userID, time.Now().UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DraftListRow{}
	for rows.Next() {
		var r DraftListRow
		var shareID, contentSHA, definition, secrets, errText sql.NullString
		if err := rows.Scan(&r.ID, &shareID, &r.Kind, &r.Name, &r.DeviceID, &r.State,
			&contentSHA, &definition, &secrets, &errText); err != nil {
			return nil, err
		}
		r.ShareID = shareID.String
		r.Definition = definition.String
		r.Secrets = secrets.String
		r.Error = errText.String
		out = append(out, r)
	}
	return out, rows.Err()
}
```

路由追加（prot 组）：`prot.Get("/shares/drafts", s.handleDraftsList)`（在 `/shares/drafts/{id}` 之前注册——chi 静态段优先，位置放前面稳妥）。

Shares.tsx 的 `reload()` 里接上：

```tsx
    api<{ drafts: DraftRow[] }>("/api/shares/drafts").then((r) => setDrafts(r.drafts ?? []));
```

- [ ] **Step 3: 入口改名**

`grep -n "分享" web/src/pages/List.tsx`——把顶栏的「分享」入口文案改为「资源库」（保持 `/shares` 路径）。

- [ ] **Step 4: 构建 + 类型检查**

Run: `(cd web && bun run build 2>&1 | tail -1)`
Expected: `tsc --noEmit` 无报错，`✓ built`。

- [ ] **Step 5: 提交**

```bash
git add web/src/pages/Shares.tsx web/src/pages/List.tsx internal/api/share_handlers.go internal/api/server.go internal/db/shares.go
git commit -m "feat(web): resource library — mine/shared/devices tabs"
```

---

### Task 8: 全量门禁、真机冒烟与验收记录

**Files:**
- Create: `docs/superpowers/notes/share-s2-acceptance.md`

- [ ] **Step 1: 全量门禁**

Run: `go vet ./... && test -z "$(gofmt -l .)" && go test ./... -count=1 2>&1 | grep -cE "^ok"`
Expected: 全部 ok（比基线多出 db/redact 的发布测试）。

- [ ] **Step 2: 真机冒烟（隔离环境）**

用本地测试环境（`LUMEN_CONFIG_DIR`/`LUMEN_DATA` 隔离 + `lumen-server` :3990）：

1. `lumen watch --quiet` 起 watcher（有真实 skill/MCP 的机器上）
2. 浏览器资源库 →「我的」：清单出现、开关默认关
3. 打开一个 skill 的开关 → 草稿确认卡出现 → 确认发布 → 共享 tab 出现该条目，行带 `@用户名`
4. 抓包（或看服务端日志/测试断言）确认草稿上传体里没有密钥值
5. 开关关掉 → bob 视角（另一浏览器/账号）看不到该条目

- [ ] **Step 3: 写验收记录**

`docs/superpowers/notes/share-s2-acceptance.md` 记录：做了什么、看到了什么、DEFERRED 到真机的项（真实密钥 MCP 的发布、Codex 侧条目、局域网第二台设备）。格式沿 `zcode-acceptance.md`。

- [ ] **Step 4: 提交**

```bash
git add docs/superpowers/notes/share-s2-acceptance.md
git commit -m "docs: share S2 acceptance record"
```

---

## 计划级修订记录（执行时发现的偏差记在这里）

| # | 偏差 | 裁决 |
|---|---|---|
| 1 | Task 7 前端草图期望 `GET /api/shares/catalog` 返回 `{catalog: CatalogEntry[]}` 扁平逐设备行（还用了不存在的 `agents` 字段）；实际 handler 保持 S1 归并视图 `{devices, skills, mcps}`（catalogEntry 带 `devices: [{deviceId, itemKey}]` 引用），计划全文没有任何步骤改这个 handler | 前端改按归并视图渲染：行按条目 `devices[0]`（最近在线优先）分组与发起 prepare；行小字用 description / transport+command 替代 agents；validName/nameClash 照旧展示并禁用「开启分享」。服务端 handler 不动 |
| 2 | `GET /api/shares/drafts`（Task 7 Step 2 明确要求，"为避免半成品 UI"）在执行 Task 7 前并未落地——`handleDraftsList`/`ListDraftsForUser`/路由均不存在，任务下发时误称"服务端 API 已全部落地" | 按计划 Step 2 原文补齐：`DraftListRow` + `ListDraftsForUser`（db）+ `handleDraftsList` + 路由（api），另加 db 测试 `TestListDraftsForUser`（owner/过期过滤、新在前、字段映射） |
| 3 | 草稿确认卡：Task 7 草图为纯展示卡（"预览与确认发布在下一版本提供"），但"明确推迟"一节写 S2 应给出"放弃/发布"按钮与可见性选择，且 Task 8 真机冒烟第 3 步要求网页上"确认发布"后条目出现在共享 tab；publish/discard 端点与测试均已存在 | 草稿卡补上「发布」（仅 ready；可见性下拉：团队/仅自己，说明 4 的"可见性下拉在草稿确认卡"）与「放弃」按钮，密钥槽清单随卡展示；完整预览渲染仍推迟 S3。设备改名/移除按钮（S1 已有）本任务不保留，S3 随安装功能恢复 |
| 4 | Task 8 冒烟抓到真 bug：MCP prepare 在设备端永远失败——扫描端 itemKey 是 `<agent>/<name>`（本计划沿用设计文档词汇表），打包端只认 `mcp/<agent>/<name>` 前缀；单包测试两端用同一个错误前缀，自洽地绿 | b4f8be6：草稿 kind 经 ListPendingJobs（已 JOIN drafts）随 wire 显式下发（`targetKind`，additive），客户端按 TargetKind 分流打包路径；缺 TargetKind 的坏指令与坏 MCP item_key 终态 failed，不再按形状猜测重试。测试夹具改 `<agent>/<name>` + TargetKind，新增 TestPrepareMissingTargetKind，TestListPendingJobsItemKey 扩展 DraftKind 断言 |
| 5 | Task 8 发现 webdist 回归：git 里的 `internal/api/webdist/index.html` 自 b0e129f（M4 打包）起是真实构建产物而非占位页，引用被 gitignore 的 assets——全新克隆只 go build 会白屏 | e108ad7：按"web build → go build（embed 吃到真实页）→ 写回占位页并单独提交"的顺序修复，占位页内容与 4f82a8f 逐字一致；此后 `git checkout -- internal/api/webdist/index.html` 恢复占位页 |

## 明确推迟到 S3/S4

- 「共享」tab 的**导入按钮与状态徽标**（install 指令、S3）——本计划里按钮渲染但置灰
- 三方合并更新、卸载、撤回并卸载、自动保持一致、admin 下架（S4）
- `GET /api/shares/{kind}/{id}/versions/{v}`（安装时取定义，S3）
- 草稿确认卡的**完整预览渲染**（skill 文件树正文 / MCP 定义逐字段）——S2 先给出名称、来源设备、密钥槽清单与"放弃/发布"按钮，完整预览渲染随 S3 的需要一起做
