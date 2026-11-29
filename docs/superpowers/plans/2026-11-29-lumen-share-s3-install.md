# 分享 S3「安装/导入」实施计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 把资源库「共享」tab 的导入按钮从置灰变成真功能：设备端 install/uninstall 指令、skill 解包链接、MCP 写入三件套（锁/备份/原子最小改动）、本地记账、`lumen secret set`、网页导入与状态徽标。

**Architecture:** 沿用 S2 的指令通道（`GET /api/device/jobs` + 结果回报），客户端在同一 share tick 里新增 install/uninstall 执行分发；skill 实体落在 `<stateDir>/library/skills/<shareID>/<version>/`，各 agent skills 目录建 junction/symlink；MCP 经新包 `internal/configedit`（字节级 splice + 原子替换 + 多文件回滚 + Claude Code 配置锁）写入 `~/.claude.json` 与 `~/.codex/config.toml`；服务端新增建指令/版本定义/归档下载/安装状态四组端点，分享列表行附带本机安装状态；网页 3s 轮询指令状态出徽标。

**Tech Stack:** Go 1.27 stdlib + 既有 chi/modernc.org/sqlite/go-keyring/go-toml/v2（S1 已引入）+ 新增 `golang.org/x/sys/windows`（junction reparse point）与 `golang.org/x/term`（密钥隐藏输入）；web 侧零新依赖。

---

## 0. 事实源与执行纪律

**本计划引用的 S2 落地真实类型**（写代码时以仓库为准，这里列的是锚点）：

| 事实 | 位置 |
|---|---|
| `share.Job{ID,Kind,ShareID,Version,DraftID,ItemKey,TargetKind,Reason}`；`JobsResponse{Jobs,Revoked,Updates}`（Revoked/Updates 服务端现为空） | `internal/share/wire.go:71,99` |
| `share.JobStatuses = {ok,needs_secret,conflict,unsupported,failed}` | `internal/share/wire.go:113` |
| `share.MCPSpec{Name,Transport,Command,Args,Env,URL,Headers}` + `Canonical()`（规范化 JSON，键排序） | `internal/share/share.go:74` |
| `share.SecretRef(slot)` / `SecretSlot(value)` / `SlotName(name)` | `internal/share/secrets.go:43,46,79` |
| `share.BuildArchive(files, exec)` / `InspectArchive(data) (entries, contents, err)`——检视侧已拒绝绝对路径/`..`/链接条目/超限/重复条目 | `internal/share/archive.go:32,95` |
| `share.SkillManifest` / `SkillFile` / `ParseFrontmatter` / `SkillExcluded` / `ValidName` | `internal/share/skill.go` |
| `share.KindSkill/KindMCP`、`AgentClaude/AgentCodex`、`TransportStdio/HTTP/SSE`、`SupportedAgents` | `internal/share/share.go:19-32` |
| 客户端 tick：`Syncer.Tick`（register → PullJobs → 逐 job 执行 → 清单上报），非 prepare 指令现跳过并记日志 | `internal/library/library.go:80-136` |
| prepare 执行范本：`runPrepare`（终态 failed vs 环境级 error 的分流、`client.IsRejected`） | `internal/library/draft.go:39-58` |
| 扫描/发现：`agentcfg.Config{ClaudeDir,ClaudeJSON,CodexDir,AgentsDir}`、`Fill()`、`Detected()`、`SkillsDir(agent)`、`ReadsSharedSkills(agent)`（只有 Codex）、`SupportsSSE(agent)`（只有 Claude）、`ReadMCP(agent)`（值原样含密钥） | `internal/agentcfg/agentcfg.go` |
| 链接语义（Windows 11 / Go 1.27 实测）：junction `IsDir()==false`、`ModeIrregular`、`EvalSymlinks` 不认、`os.Readlink` 解析、`os.Remove` 只删链接 | `internal/agentcfg/link.go:14-20` |
| `agentcfg.Resolve(path)` / `ListSkillDirs(dir)` | `internal/agentcfg/link.go:33,54` |
| 两家 MCP 读格式：Claude=`~/.claude.json` 顶层 `mcpServers`（type/command/args/env/url/headers）；Codex=`~/.codex/config.toml` `[mcp_servers.<name>]`（command/args/env/env_vars/url/bearer_token_env_var/http_headers/env_http_headers） | `internal/agentcfg/mcp_claude.go:27`、`mcp_claude.go:33` |
| 设备端 API：`handleDeviceJobs`（`ListPendingJobs` 全 kind pending）、`handleJobResult`、`registeredDevice` | `internal/api/share_handlers.go:73,117` |
| 分享端点：`GET/PUT /api/shares/{kind}/{id}`、`GetShareRow`（ShareCanSeeSQL）、`writeDBErr` 六哨兵映射 | `internal/api/share_handlers.go` |
| blob 落盘：`storeBlobBytes`（`BlobDir/blobs/<sha>` 纯文件，**无 blobs 表行**）；`handleBlobServe` 是 transcript 可见性，与 skill 包无关 | `internal/api/blob_handlers.go:52,73` |
| 认证：`requireAuth`（Bearer 或 cookie）→ prot 组；`requireBearer`（只 Bearer + SessionHash）→ dev 组嵌在 prot 内 | `internal/api/middleware.go:21,69` |
| db：`CreatePrepareJob`（幂等 pending 复用范本）、`ListPendingJobs`（JOIN drafts 取 ItemKey/DraftKind，非 prepare 指令两列为空串）、`SetJobResult`（只接受 pending）、`ExpireStale` | `internal/db/shares.go:308,472` |
| 表结构：`jobs`（kind CHECK 含 install/uninstall、`created_by` 可空、`reason`、7 天 expires）、`device_installs`（state 六值 CHECK、`(device_id,share_id)` 主键、**上报 handler 必须过滤未知 share_id 的注释锚点**）、`share_versions`（definition/secrets/archive_sha）、`shares`（current_version） | `internal/db/migrations/0002_shares.sql:37-118` |
| 本地状态：`watcher.Open`/`LocalStore`（kv 表，WAL+busy_timeout 5s）、`stateDir()`=`%LOCALAPPDATA%\lumen`（`LUMEN_CONFIG_DIR` 覆盖） | `internal/watcher/localstore.go:25`、`watch.go:375` |
| 分享循环注入：`cfg.ShareLoop = func(ctx){ library.Run(ctx, lib) }`（cmd 层），goroutine 带 recover，不自动重启 | `cmd/lumen/cmd_watch.go:62`、`internal/watcher/watch.go:139` |
| CLI 分发：`commands map`（手写子命令，不引 cobra）；keyring service=`lumen`（token 用 user=host） | `cmd/lumen/main.go:31`、`internal/client/keyring.go:24` |
| web：共享 tab 导入按钮已置灰渲染（`title="导入功能在 v0.2.0 后半部分上线"`，`Shares.tsx:540`）；`ShareRow`/`DraftRow` 在 `web/src/types.ts` | `web/src/pages/Shares.tsx` |

**magpie 移植来源**（MIT；只移植需要的子集，保持 lumen 的少依赖纪律）：

| 借鉴点 | magpie 位置 | lumen 落点 |
|---|---|---|
| Claude Code 配置锁（mkdir 锁 + stale 抢占） | `internal/claudelock/claudelock.go`（100 行） | `internal/configedit/claudelock.go` 整包平移（20s 等待/2s touch/10s ConfigStale） |
| 原子写（temp+fsync+rename+Windows 重试）与多文件同写同败 | `internal/edit/file.go:130,332` + `internal/steady` | `internal/configedit/file.go`（简化：不需要硬链接原地写与 filememo 缓存） |
| JSON 保格式 splice | `internal/edit/json.go`（gjson 定位） | `internal/configedit/json.go` **不引 gjson**：自写两级路径（`mcpServers.<name>`）字节扫描 splice，见 Task 2 设计说明 |
| TOML 表级行 splice | `internal/edit/toml.go:139` | `internal/configedit/toml.go` 行级 splice + `go-toml/v2` 解析校验（go-toml 不参与改写，只做合法性门禁） |
| junction 落盘（symlink 优先，`ERROR_PRIVILEGE_NOT_HELD` 降级 reparse point） | `internal/library/dirlink_windows.go:21` + `internal/appdir/link_windows.go:36` | `internal/agentcfg/dirlink_windows.go` + `junction_windows.go`（**lumen 简化：Windows 直接 junction，不做 symlink 优先也不做拷贝降级**——junction 免特权，AGENTS.md 已裁决） |
| 所有权记账（只收回自己写的） | `internal/library/library.go:159`（Applied）+ `sync.go:232` | `internal/library/ledger.go`（lumen 记账按 share 维度，见 Task 8 的记账模型） |
| 三方合并 `merged` | `internal/library/mcp.go:1561` | **S3 不移植**——首次安装无 old；同名条目要么是我们记账的（重装/升级路径，比对后覆盖）要么 conflict。三方合并（用户改动保留）随 S4 的更新一起做 |

**主设计硬约束**（设计文档 `2026-11-27-lumen-share-design.md`，执行冲突时以其 §15/§15.1 为准）：

1. §10 全部九条，特别是：只动自己的（删链接只用 `os.Remove`，禁止对链接 `RemoveAll`；递归删除只在 `<stateDir>/library/` 之内）；全有或全无；解包防护；写配置三件套；指令可重放；不拖累采集。
2. §7.8：密钥存 OS keyring service `lumen`、键名 `secret:<shareID>:<槽名>`；`lumen secret set <MCP名> <槽名>` 隐藏输入；keyring 取不到查进程环境变量（`LUMEN_SECRET_<槽名>`）；卸载保留已录值，`lumen secret rm` 删除；**lumen 不写任何明文密钥文件**。
3. §7.6/§7.7：install/uninstall 全步骤语义（见 Task 9/10 顶部引用）。
4. §15#8：skill 实体放 `state.db` 所在目录 → `<stateDir>/library/`；#14：agent 目录一律调用方显式传入，测试用临时目录。
5. E10：`PUT /api/device/installs` 上报 handler 必须过滤未知 share_id（迁移文件注释锚点）。
6. **记账条目不存明文值**（计划裁决，依据 §7.8 优先）：主设计 §7.6 说 MCP 记账记"lumen 写进去的那份条目"，但写进去的条目含真实密钥值，而 §7.8 禁止明文落盘。裁决：记账存两个东西——**`entry_sha`**（写进去的条目经 `MCPSpec.Canonical()` 后的 sha256，用于"条目被我改过没有"的比对）与 **`entry_slots`**（槽引用版条目 JSON，值都是 `{{lumen-secret:...}}`，用于展示与 S4 合并基准）。比对时读回当前配置条目（`ReadMCP` 返回真实值），同样 Canonical 后比 sha。skill 记账存版本 content_sha，修改检测用同款 manifest 重算比对。

**S3 明确不做**（主设计 §14 / 资源库 spec §6 / S2 计划推迟表）：自动更新与 `auto_sync_own` 行为（S4，`Updates` 列表 S3 继续回空）、三方合并式更新（S4）、`DELETE /shares?uninstall=1` 撤回并卸载（S4）、admin 下架 UI（S4）、密钥网页录入、发布审批。

**分支与提交纪律**：从 `share-s2` 拉 `share-s3`（S2 未合并；若用户已合并 S2 到 main，则从 main 拉，Task 0 会探测）。每任务至少一个提交；提交前跑定向测试；全部任务完成后跑全量门禁。门禁命令：

```bash
cd lumen && export PATH="$PATH:/c/Program Files/Go/bin"
go vet ./... && test -z "$(gofmt -l .)" && go test ./... -count=1
```

**测试环境纪律**（M2 事故教训 + §12）：凡是会写 agent 配置的测试，agent 目录一律显式传 `agentcfg.Config{...}` 临时目录，绝不依赖真实 HOME；任何自动化不得读真实 `~/.codex`、`~/.claude`、`~/.claude.json`。

---

### Task 0: 分支与基线

**Files:** 无新文件（只建分支、核对基线）。

- [ ] **Step 1: 建分支**

```bash
cd /c/Users/jige/IdeaProjects/orther/Atlas/lumen
git status --short   # 必须干净
git checkout share-s2 && git pull 2>/dev/null; git checkout -b share-s3
git log --oneline -1   # 记下起点 SHA
```

若 `share-s2` 不存在而 main 已含 S2（`git log main --oneline | grep -m1 "resource library"`），改从 main 拉。S3 不改 webdist；改过 web 的任务提交前 `git checkout -- internal/api/webdist/index.html`。

- [ ] **Step 2: 核对基线**

```bash
export PATH="$PATH:/c/Program Files/Go/bin"
go vet ./... && test -z "$(gofmt -l .)" && go test ./... -count=1 2>&1 | tail -3
grep -E "golang.org/x/sys|golang.org/x/term" go.mod || true
```

Expected: 全绿。记下 `golang.org/x/sys` 是否已在（modernc.org/sqlite 通常带进来）；`x/term` 大概率没有，Task 11 加。

- [ ] **Step 3: 提交（若有 go.mod 变更；否则跳过）**

本任务无代码变更，通常无提交。

---

### Task 1: `internal/configedit` — 原子写、多文件回滚、Claude 配置锁

**Files:**
- Create: `internal/configedit/file.go`
- Create: `internal/configedit/claudelock.go`
- Test: `internal/configedit/file_test.go`
- Test: `internal/configedit/claudelock_test.go`

- [ ] **Step 1: 写 `file.go`（WriteAtomic + Atomically）**

```go
// Package configedit 是 lumen 写用户 agent 配置文件的唯一工具层（主设计 §7.6
// "三件保障"、§10.6）。设计移植自 magpie 的 internal/edit + internal/claudelock
// （MIT），按 lumen 的需要裁剪：不引 gjson（JSON 只做两级键 splice，见 json.go），
// 不做硬链接原地写与读缓存。
//
// 铁律：这里只提供机制，不认识任何具体配置；调用方（internal/agentcfg）负责
// 键名与格式。
package configedit

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// WriteAtomic 原子替换文件内容：同目录 temp 文件 → fsync → rename。目标与
// 现内容相同则不写（避免无谓地动别人的 watcher）。Windows 上 rename 遇目标
// 被其他进程打开会报错，按 magpie/steady 的做法重试等它结束。
func WriteAtomic(path string, data []byte, mode fs.FileMode) error {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
		return nil
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		if tmpName != "" {
			os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(tmpName, mode); err != nil {
			return err
		}
	}
	if err := renameRetry(tmpName, path); err != nil {
		return err
	}
	tmpName = "" // rename 成功，temp 已不存在
	if runtime.GOOS == "windows" {
		if err := os.Chmod(path, mode); err != nil {
			return err
		}
	}
	return nil
}

// renameRetry 是 os.Rename，Windows 上对非 ErrNotExist 错误重试 50×10ms：
// 目标被杀毒/编辑器/另一个 lumen 短暂打开时等它放手。
func renameRetry(oldpath, newpath string) error {
	if runtime.GOOS != "windows" {
		return os.Rename(oldpath, newpath)
	}
	var err error
	for i := 0; i < 50; i++ {
		if err = os.Rename(oldpath, newpath); err == nil || errors.Is(err, fs.ErrNotExist) {
			return err
		}
		time.Sleep(10 * time.Millisecond)
	}
	return err
}

// Atomically 跑 fn，fn 可以分多步写 paths 里的文件；fn 失败时把每个动过的
// 文件放回原样（内容与 mode，或"不存在"）——半途失败的编辑不留半个文件。
// 只回滚内容确实变了的文件；回滚自身的失败用 errors.Join 合并，不吞原错误。
func Atomically(fn func() error, paths ...string) error {
	type saved struct {
		path   string
		data   []byte
		mode   fs.FileMode
		exists bool
	}
	var before []saved
	for _, p := range paths {
		st, err := os.Stat(p)
		if errors.Is(err, fs.ErrNotExist) {
			before = append(before, saved{path: p})
			continue
		}
		if err != nil || !st.Mode().IsRegular() {
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil {
			continue // 读不了就没法负责回滚它；fn 对它失败时整体失败
		}
		before = append(before, saved{p, b, st.Mode().Perm(), true})
	}
	err := fn()
	if err == nil {
		return nil
	}
	for _, s := range before {
		now, rerr := os.ReadFile(s.path)
		switch {
		case !s.exists:
			if !errors.Is(rerr, fs.ErrNotExist) {
				if e := os.Remove(s.path); e != nil && !errors.Is(e, fs.ErrNotExist) {
					err = errors.Join(err, fmt.Errorf("回滚 %s: %w", s.path, e))
				}
			}
		case rerr != nil || !bytes.Equal(now, s.data):
			if e := WriteAtomic(s.path, s.data, s.mode); e != nil {
				err = errors.Join(err, fmt.Errorf("回滚 %s: %w", s.path, e))
			}
		}
	}
	return err
}
```

- [ ] **Step 2: 写 `claudelock.go`（mkdir 锁移植）**

```go
// Claude Code 写 ~/.claude.json 前会取自己的 mkdir 锁（对齐 2.1.316 的
// proper-lockfile）。lumen 写同一个文件必须取同一把锁：Claude Code 的保存
// 插在 lumen 的读和写之间会丢数据。锁实现移植自 magpie internal/claudelock。
package configedit

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const (
	// lockWait 是取锁等待上限；Claude Code 自己约重试 5 次。
	lockWait = 20 * time.Second
	// lockPoll 是等待轮询间隔。
	lockPoll = 100 * time.Millisecond
	// lockTouch 是持有者声明活着的触摸周期。
	lockTouch = 2 * time.Second
	// configLockStale 是 ~/.claude.json 的锁视为死锁的时限（比 .oauth_refresh
	// 的 60s 短：它包住的写入只该花毫秒级）。
	configLockStale = 10 * time.Second
)

// ErrHeld 是等待超时锁还没拿到。
var ErrHeld = errors.New("Claude Code 正在保存自己的配置，稍后重试")

// ConfigLock 对 path（一般是 ~/.claude.json）取 Claude Code 的那把配置锁，
// 返回 release。目录不存在（Claude Code 从未在这台机器跑过）→ 不需要锁，
// 返回空 release。锁取在文件真实路径 + ".lock" 后缀。
func ConfigLock(path string) (func(), error) {
	if r, err := filepath.EvalSymlinks(path); err == nil {
		path = r
	}
	if fi, err := os.Stat(filepath.Dir(path)); err != nil || !fi.IsDir() {
		return func() {}, nil
	}
	return takeLock(path+".lock", configLockStale)
}

// takeLock 创建锁目录，已被持有时轮询等待，超 stale 无人触摸的锁按持有者
// 已死抢占（与 Claude Code 自己的抢占方式一致）。
func takeLock(path string, stale time.Duration) (func(), error) {
	deadline := time.Now().Add(lockWait)
	for {
		err := os.Mkdir(path, 0o755)
		if err == nil {
			break
		}
		if !os.IsExist(err) {
			return nil, fmt.Errorf("取锁 %s: %w", path, err)
		}
		if fi, serr := os.Stat(path); serr == nil && time.Since(fi.ModTime()) > stale {
			// 持有者死了没放：Claude Code 也这样抢
			if os.Remove(path) == nil {
				continue
			}
		}
		if time.Now().After(deadline) {
			return nil, ErrHeld
		}
		time.Sleep(lockPoll)
	}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(lockTouch)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				now := time.Now()
				os.Chtimes(path, now, now)
			}
		}
	}()
	release := func() {
		close(stop)
		<-done
		os.Remove(path)
	}
	return release, nil
}
```

- [ ] **Step 3: 写失败测试 `file_test.go`**

```go
package configedit

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteAtomicCreatesAndReplaces(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "conf.json")
	if err := WriteAtomic(p, []byte("{\"a\":1}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "{\"a\":1}" {
		t.Fatalf("got %q", b)
	}
	if err := WriteAtomic(p, []byte("{\"a\":2}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "{\"a\":2}" {
		t.Fatalf("got %q", b)
	}
	// 内容相同不写：mtime 不变
	fi1, _ := os.Stat(p)
	if err := WriteAtomic(p, []byte("{\"a\":2}"), 0o644); err != nil {
		t.Fatal(err)
	}
	fi2, _ := os.Stat(p)
	if !fi1.ModTime().Equal(fi2.ModTime()) {
		t.Fatal("same content rewrote the file")
	}
	// 目录里不留 temp
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("temp files left: %v", entries)
	}
}

func TestAtomicallyRollsBackAllFiles(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.json")
	b := filepath.Join(dir, "b.json")
	os.WriteFile(a, []byte("A0"), 0o644)
	os.WriteFile(b, []byte("B0"), 0o644)

	err := Atomically(func() error {
		if e := os.WriteFile(a, []byte("A1"), 0o644); e != nil {
			return e
		}
		if e := os.WriteFile(b, []byte("B1"), 0o644); e != nil {
			return e
		}
		return errors.New("boom")
	}, a, b)
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
	for p, want := range map[string]string{a: "A0", b: "B0"} {
		if got, _ := os.ReadFile(p); string(got) != want {
			t.Fatalf("%s = %q, want %q", p, got, want)
		}
	}

	// 新建文件回滚为删除
	err = Atomically(func() error {
		if e := os.WriteFile(a, []byte("A2"), 0o644); e != nil {
			return e
		}
		if e := os.WriteFile(b, []byte("B2"), 0o644); e != nil {
			return e
		}
		return errors.New("boom2")
	}, a, b)
	if err == nil {
		t.Fatal("want error")
	}
	if got, _ := os.ReadFile(a); string(got) != "A0" {
		t.Fatalf("a = %q", got)
	}
}
```

再写 `claudelock_test.go`：

```go
package configedit

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestConfigLockNoDirIsNoop(t *testing.T) {
	release, err := ConfigLock(filepath.Join(t.TempDir(), "missing", "claude.json"))
	if err != nil {
		t.Fatal(err)
	}
	release() // 不能 panic
}

func TestTakeLockExclusiveAndStale(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f.lock")

	release, err := takeLock(p, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	// 被持有且不 stale：拿不到
	if _, err := takeLock(p, time.Hour); err == nil {
		t.Fatal("second take should fail")
	}
	release()
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatal("release should remove the lock dir")
	}

	// stale：伪造一把旧锁，立即抢占
	old := time.Now().Add(-2 * staleForTest())
	if err := os.Chtimes(poldPath(dir), old, old); err != nil {
		t.Fatal(err)
	}
	release2, err := takeLock(filepath.Join(dir, "f2.lock"), 0)
	_ = release2
	_ = err
	_ = p
}

func staleForTest() time.Duration { return time.Second }

func poldPath(dir string) string { return filepath.Join(dir, "f2.lock") }
```

上面 stale 分支写得别扭——直接替换为干净版本（用本测试文件里的这个版本）：

```go
func TestTakeLockStealsStale(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f.lock")
	if err := os.Mkdir(p, 0o755); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Minute)
	if err := os.Chtimes(p, old, old); err != nil {
		t.Fatal(err)
	}
	release, err := takeLock(p, time.Second) // stale=1s，锁已是 1 分钟前 → 立即抢占
	if err != nil {
		t.Fatalf("stale lock should be stolen: %v", err)
	}
	release()
}
```

（实施者注意：`TestTakeLockExclusiveAndStale` 只保留"被持有拿不到 + release 删除"两段，stale 段删除，用 `TestTakeLockStealsStale` 代替；删掉 `staleForTest`/`poldPath` 两个辅助。）

- [ ] **Step 4: 跑测试**

```bash
go test ./internal/configedit/ -count=1 -v 2>&1 | tail -8
```

Expected: 全 PASS（此时包里还没有 json.go/toml.go，不影响本任务测试编译）。

- [ ] **Step 5: 提交**

```bash
git add internal/configedit/
git commit -m "feat(configedit): atomic write, multi-file rollback, Claude Code config lock"
```

---

### Task 2: `internal/configedit` — JSON 两级键 splice 与 TOML 表级 splice

**Files:**
- Create: `internal/configedit/json.go`
- Create: `internal/configedit/toml.go`
- Test: `internal/configedit/json_test.go`
- Test: `internal/configedit/toml_test.go`

**设计说明（为什么不用 gjson / 不整体重序列化）**：lumen 对 `~/.claude.json` 的要求是"只替换 `mcpServers.<name>` 这一个条目，其余的键与顺序不变"（主设计 §7.6）。整体 `json.Marshal` 会重排全部键并压掉格式；gjson 是为了通用点路径。lumen 的路径**恒为两级**（顶层表名 + 条目名），自写一个字符串感知的字节扫描器（~150 行）就能精确拿到成员区间，其余字节原样保留——零新依赖。TOML 同理：行级定位 `[mcp_servers.<name>]` 表块（含其子表），其余行（注释、顺序、引号风格）不动；改完用 go-toml/v2 整体解析一遍做合法性门禁（等价于 magpie 的 `checkJSONC`）。

- [ ] **Step 1: 写 `json.go`**

```go
package configedit

import (
	"encoding/json"
	"fmt"
	"unicode/utf8"
)

// JSON 两级成员编辑：顶层对象的一个表（如 mcpServers）的成员级 set/del。
// 只动目标成员的字节区间，文件其余内容（键顺序、缩进、换行风格、其他顶层键）
// 原样保留。BOM 在 Go 的 json.Valid 下非法——lumen 不编辑带 BOM 的文件，
// 遇到直接报错（Claude Code 自己写的文件没有 BOM）。

// jsonMember 是扫描出的一个对象成员：[KeyStart, ValEnd) 覆盖 "key":<value> 全部字节。
type jsonMember struct {
	Key      string // 解码后的键名
	KeyStart int
	ValEnd   int
}

// jsonScanObject 从 objStart（必须指向 '{'）扫出一个对象的成员与其闭合位置。
// 字符串感知：字符串里的 {}",' 都不参与结构。
func jsonScanObject(raw []byte, objStart int) (members []jsonMember, objEnd int, err error) {
	if raw[objStart] != '{' {
		return nil, 0, fmt.Errorf("json: 位置 %d 不是对象起点", objStart)
	}
	i := objStart + 1
	skipWS := func(i int) int {
		for i < len(raw) {
			switch raw[i] {
			case ' ', '\t', '\r', '\n':
				i++
			default:
				return i
			}
		}
		return i
	}
	i = skipWS(i)
	if i >= len(raw) {
		return nil, 0, fmt.Errorf("json: 对象未闭合")
	}
	if raw[i] == '}' {
		return nil, i, nil
	}
	for {
		if raw[i] != '"' {
			return nil, 0, fmt.Errorf("json: 位置 %d 期待成员键", i)
		}
		keyEnd, err := jsonScanString(raw, i)
		if err != nil {
			return nil, 0, err
		}
		keyStart := i
		var key string
		if err := json.Unmarshal(raw[keyStart:keyEnd], &key); err != nil {
			return nil, 0, fmt.Errorf("json: 键解码失败: %w", err)
		}
		i = skipWS(keyEnd)
		if i >= len(raw) || raw[i] != ':' {
			return nil, 0, fmt.Errorf("json: 位置 %d 期待 ':'", i)
		}
		i = skipWS(i + 1)
		valEnd, err := jsonScanValue(raw, i)
		if err != nil {
			return nil, 0, err
		}
		members = append(members, jsonMember{Key: key, KeyStart: keyStart, ValEnd: valEnd})
		i = skipWS(valEnd)
		if i >= len(raw) {
			return nil, 0, fmt.Errorf("json: 对象未闭合")
		}
		switch raw[i] {
		case ',':
			i = skipWS(i + 1)
			if i < len(raw) && raw[i] == '}' { // 尾逗号容错（Claude Code 不写，但手工编辑常见）
				return members, i, nil
			}
		case '}':
			return members, i, nil
		default:
			return nil, 0, fmt.Errorf("json: 位置 %d 期待 ',' 或 '}'", i)
		}
	}
}

// jsonScanString 返回字符串 token 的结束位置（闭引号之后）。
func jsonScanString(raw []byte, start int) (int, error) {
	if start >= len(raw) || raw[start] != '"' {
		return 0, fmt.Errorf("json: 位置 %d 不是字符串", start)
	}
	for i := start + 1; i < len(raw); {
		switch raw[i] {
		case '\':
			// 转义：\" \ \/ \b \f \n \r \t \uXXXX。用 utf8.DecodeRune 处理多字节。
			if i+1 >= len(raw) {
				return 0, fmt.Errorf("json: 字符串未闭合")
			}
			if raw[i+1] == 'u' {
				if i+6 > len(raw) {
					return 0, fmt.Errorf("json: 坏的 \u 转义")
				}
				i += 6
				continue
			}
			i += 2
		case '"':
			return i + 1, nil
		default:
			_, size := utf8.DecodeRune(raw[i:])
			i += size
		}
	}
	return 0, fmt.Errorf("json: 字符串未闭合")
}

// jsonScanValue 从 start 扫一个任意 JSON 值，返回结束位置（不含）。顶层调用
// 只发生在对象成员处，所以不需要处理顶层垃圾。
func jsonScanValue(raw []byte, start int) (int, error) {
	switch c := raw[start]; {
	case c == '"':
		return jsonScanString(raw, start)
	case c == '{' || c == '[':
		depth := 0
		for i := start; i < len(raw); {
			switch raw[i] {
			case '"':
				end, err := jsonScanString(raw, i)
				if err != nil {
					return 0, err
				}
				i = end
				continue
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return i + 1, nil
				}
			}
			i++
		}
		return 0, fmt.Errorf("json: 容器未闭合")
	default:
		// 字面量或数字：读到结构字符为止
		i := start
		for i < len(raw) {
			switch raw[i] {
			case ',', '}', ']', ' ', '\t', '\r', '\n':
				return i, nil
			}
			i++
		}
		return i, nil
	}
}

// jsonSplice 把 raw[a:b] 替换为 ins，返回新字节切片。
func jsonSplice(raw []byte, a, b int, ins []byte) []byte {
	out := make([]byte, 0, len(raw)-(b-a)+len(ins))
	out = append(out, raw[:a]...)
	out = append(out, ins...)
	out = append(out, raw[b:]...)
	return out
}

// jsonEncodeKey 把键编码成带引号的 token。
func jsonEncodeKey(key string) []byte {
	b, _ := json.Marshal(key)
	return b
}

// SetJSONMember 设置 raw（整个文件）顶层 table 对象里的 key 成员为 value
// （已编码的 JSON 字节）。table 不存在则连表一起插入；key 不存在则插入。
// 原文件必须整体合法；改完后再次校验，不合法就拒绝（不产出坏文件）。
func SetJSONMember(raw []byte, table, key string, value []byte) ([]byte, error) {
	if !json.Valid(raw) {
		return nil, fmt.Errorf("json: %s 不是合法 JSON，拒绝编辑", "文件")
	}
	top, topEnd, err := jsonScanObject(raw, jsonFindValueStart(raw))
	if err != nil {
		return nil, err
	}
	_ = topEnd
	for _, m := range top {
		if m.Key != table {
			continue
		}
		// 表存在：定位它的值对象
		vs := jsonFindValueStartAt(raw, m)
		tMembers, _, err := jsonScanObject(raw, vs)
		if err != nil {
			return nil, fmt.Errorf("json: %s 的值不是对象", table)
		}
		for _, tm := range tMembers {
			if tm.Key == key {
				ins := append(append(jsonEncodeKey(key), ':'), value...)
				return jsonSplice(raw, tm.KeyStart, tm.ValEnd, ins), nil
			}
		}
		// 插入：紧跟 '{' 之后（成为第一个成员），原有成员补逗号
		ins := append(append(jsonEncodeKey(key), ':'), value...)
		if len(tMembers) > 0 {
			ins = append(ins, ',')
		}
		return jsonSplice(raw, vs+1, vs+1, ins), nil
	}
	// 表不存在：整表插入为顶层第一个成员
	entry := append(append(jsonEncodeKey(key), ':'), value...)
	tableVal := append(append([]byte{'{'}, entry...), '}')
	ins := append(append(jsonEncodeKey(table), ':'), tableVal...)
	if len(top) > 0 {
		ins = append(ins, ',')
	}
	objStart := jsonFindValueStart(raw)
	return jsonSplice(raw, objStart+1, objStart+1, ins), nil
}

// DelJSONMember 删除顶层 table 对象里的 key 成员。changed=false 表示本来
// 就没有（调用方按"目标已不存在，直接成功"处理，主设计 §7.5）。
func DelJSONMember(raw []byte, table, key string) (out []byte, changed bool, err error) {
	if !json.Valid(raw) {
		return nil, false, fmt.Errorf("json: 文件不是合法 JSON，拒绝编辑")
	}
	top, _, err := jsonScanObject(raw, jsonFindValueStart(raw))
	if err != nil {
		return nil, false, err
	}
	for _, m := range top {
		if m.Key != table {
			continue
		}
		vs := jsonFindValueStartAt(raw, m)
		tMembers, tEnd, err := jsonScanObject(raw, vs)
		if err != nil {
			return nil, false, fmt.Errorf("json: %s 的值不是对象", table)
		}
		for i, tm := range tMembers {
			if tm.Key != key {
				continue
			}
			a, b := tm.KeyStart, tm.ValEnd
			// 连同后面的逗号一起删；若它是最后一个成员则连同前面的逗号
			if i+1 < len(tMembers) {
				b = nextByteIndex(raw, tm.ValEnd, ',') // 逗号必然紧随（skipWS 后）
				if b < 0 {
					b = tm.ValEnd
				} else {
					b++
				}
			} else if i > 0 {
				a = prevComma(raw, tMembers[i-1].ValEnd, tm.KeyStart)
			}
			return jsonSplice(raw, a, b, nil), true, nil
		}
		_ = tEnd
		return raw, false, nil
	}
	return raw, false, nil
}

// jsonFindValueStart 返回文件第一个非空白字节的位置（应为 '{'）。
func jsonFindValueStart(raw []byte) int {
	for i, c := range raw {
		switch c {
		case ' ', '\t', '\r', '\n':
		default:
			return i
		}
	}
	return len(raw)
}

// jsonFindValueStartAt 返回成员 m 冒号之后的第一个非空白位置（值起点）。
func jsonFindValueStartAt(raw []byte, m jsonMember) int {
	i := m.KeyStart
	for i < len(raw) && raw[i] != ':' {
		i++
	}
	i++
	for i < len(raw) {
		switch raw[i] {
		case ' ', '\t', '\r', '\n':
			i++
		default:
			return i
		}
	}
	return i
}

// nextByteIndex 返回 from 起第一个等于 c 的字节位置，找不到 -1。
func nextByteIndex(raw []byte, from int, c byte) int {
	for i := from; i < len(raw); i++ {
		if raw[i] == c {
			return i
		}
	}
	return -1
}

// prevComma 在 [lo, hi) 里找最后一个逗号（删最后成员时清理它前面的逗号）。
func prevComma(raw []byte, lo, hi int) int {
	for i := hi - 1; i >= lo; i-- {
		if raw[i] == ',' {
			return i
		}
	}
	return lo
}
```

**实施者注意（两处收尾）**：`SetJSONMember` 里 `_ = topEnd` 与 `DelJSONMember` 里 `_ = tEnd` 是骨架可读性的占位，最终实现请删掉空赋值：`SetJSONMember` 在扫描顶层前先断言 `raw[jsonFindValueStart(raw)] == '{'`（不是对象直接报错）；`DelJSONMember` 的 `tEnd` 仅在删最后成员时不需要，可完全去掉该变量。

- [ ] **Step 2: 写 `toml.go`**

```go
package configedit

import (
	"fmt"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// TOML 表级编辑：整块替换或删除一个表及其子表，其余行（注释、顺序、引号风格）
// 原样保留。go-toml/v2 只做编辑后的合法性门禁（解析失败拒绝产出），不参与改写。
// 换行统一 LF：lumen 写入的 config.toml 由我们全程管理（不存在 CRLF 历史包袱），
// 读进来先把 \r\n 归一。

// tomlRange 是一个表块在行切片里的闭区间 [start, end]。
type tomlRange struct{ start, end int }

// tomlHeaderKey 解析一行表头（含 [[…]] 数组表头）的点分键；非表头返回 (nil,false,nil)。
func tomlHeaderKey(line string) ([]string, bool, error) {
	t := strings.TrimSpace(line)
	if !strings.HasPrefix(t, "[") {
		return nil, false, nil
	}
	array := strings.HasPrefix(t, "[[")
	closer := "]"
	if array {
		closer = "]]"
	}
	if !strings.HasSuffix(t, closer) {
		return nil, false, fmt.Errorf("toml: 坏表头 %q", line)
	}
	inner := strings.TrimSpace(t[len(closer) : len(t)-len(closer)])
	if inner == "" {
		return nil, false, fmt.Errorf("toml: 空表头 %q", line)
	}
	parts, err := splitTOMLKey(inner)
	return parts, array, err
}

// splitTOMLKey 把表头点分键切成段：裸键 [A-Za-z0-9_-]+ 或基本字符串 "…"。
func splitTOMLKey(s string) ([]string, error) {
	var parts []string
	i := 0
	for {
		i = skipTOMLWS(s, i)
		if i >= len(s) {
			return nil, fmt.Errorf("toml: 键意外结束")
		}
		if s[i] == '"' {
			end, err := scanBasicString(s, i)
			if err != nil {
				return nil, err
			}
			unq, err := unquoteBasic(s[i+1 : end-1])
			if err != nil {
				return nil, err
			}
			parts = append(parts, unq)
			i = skipTOMLWS(s, end)
		} else {
			j := i
			for j < len(s) && isBareChar(s[j]) {
				j++
			}
			if j == i {
				return nil, fmt.Errorf("toml: 键里有意外字符 %q", s[i])
			}
			parts = append(parts, s[i:j])
			i = j
		}
		if i >= len(s) {
			return parts, nil
		}
		if s[i] != '.' {
			return nil, fmt.Errorf("toml: 键段之间期待 '.'")
		}
		i++
	}
}

func skipTOMLWS(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	return i
}

func isBareChar(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-'
}

// scanBasicString 返回从 start（指向开引号）的字符串结束位置（闭引号之后）。
func scanBasicString(s string, start int) (int, error) {
	for i := start + 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++ // 跳过被转义的字符
		case '"':
			return i + 1, nil
		}
	}
	return 0, fmt.Errorf("toml: 字符串未闭合")
}

func unquoteBasic(s string) (string, error) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			b.WriteByte(s[i])
			continue
		}
		i++
		if i >= len(s) {
			return "", fmt.Errorf("toml: 转义未结束")
		}
		switch s[i] {
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case 'r':
			b.WriteByte('\r')
		case '"':
			b.WriteByte('"')
		case '\\':
			b.WriteByte('\\')
		default:
			return "", fmt.Errorf("toml: 不支持的转义 \\%c", s[i])
		}
	}
	return b.String(), nil
}

// TOMLQuoteString 把任意字符串编码为 TOML 基本字符串字面量（含引号）。
func TOMLQuoteString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 {
				fmt.Fprintf(&b, `\u%04X`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// TOMLTableKey 渲染表头用的点分键：裸段原样，含其他字符的段加引号。
func TOMLTableKey(name []string) string {
	parts := make([]string, len(name))
	for i, p := range name {
		if isBareName(p) {
			parts[i] = p
		} else {
			parts[i] = TOMLQuoteString(p)
		}
	}
	return strings.Join(parts, ".")
}

func isBareName(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isBareChar(s[i]) {
			return false
		}
	}
	return true
}

// tomlTableRange 在行切片里找 name 表（含其全部子表）的闭区间。同名数组表
// 报错拒绝（照 magpie 语义：数组表语义与单表替换冲突）。
func tomlTableRange(lines []string, name []string) (tomlRange, bool, error) {
	want := strings.Join(name, ".")
	var found *tomlRange
	for i, line := range lines {
		parts, array, err := tomlHeaderKey(line)
		if err != nil {
			return tomlRange{}, false, err
		}
		if parts == nil {
			continue
		}
		got := strings.Join(parts, ".")
		if got == want && array {
			return tomlRange{}, false, fmt.Errorf("toml: %s 是数组表，不支持", want)
		}
		if got == want {
			r := tomlRange{start: i, end: len(lines) - 1}
			found = &r
			continue
		}
		if found != nil {
			// 不是 want 的子表（want. 前缀）→ 块到此为止。前缀比较用
			// got[:len(want)] == want 且下一个字符是 '.'，防 mcp_servers.a
			// 误吞 mcp_servers.ab。
			if !strings.HasPrefix(got, want+".") {
				found.end = i - 1
				break
			}
		}
	}
	if found != nil {
		return *found, true, nil
	}
	return tomlRange{}, false, nil
}

// SetTOMLTable 把 raw 里 name 表的整块（含子表）替换为 lines；表不存在则在
// 文件末尾追加（前面补一个空行）。编辑后整体解析校验，失败拒绝。
func SetTOMLTable(raw []byte, name []string, lines []string) ([]byte, error) {
	src := splitTOMLLines(raw)
	r, found, err := tomlTableRange(src, name)
	if err != nil {
		return nil, err
	}
	var out []string
	if found {
		out = append(out, src[:r.start]...)
		out = append(out, lines...)
		out = append(out, src[r.end+1:]...)
	} else {
		out = append(out, src...)
		if len(out) > 0 && strings.TrimSpace(out[len(out)-1]) != "" {
			out = append(out, "")
		}
		out = append(out, lines...)
	}
	res := []byte(strings.Join(out, "\n"))
	if !tomlValid(res) {
		return nil, fmt.Errorf("toml: 编辑后解析失败，拒绝写入")
	}
	return res, nil
}

// DelTOMLTable 删除 name 表及其子表的整块；没有则 changed=false。
func DelTOMLTable(raw []byte, name []string) ([]byte, bool, error) {
	src := splitTOMLLines(raw)
	r, found, err := tomlTableRange(src, name)
	if err != nil {
		return nil, false, err
	}
	if !found {
		return raw, false, nil
	}
	out := append(append([]string{}, src[:r.start]...), src[r.end+1:]...)
	res := []byte(strings.Join(out, "\n"))
	if !tomlValid(res) {
		return nil, false, fmt.Errorf("toml: 编辑后解析失败，拒绝写入")
	}
	return res, true, nil
}

// splitTOMLLines 按 \n 切行并归一 CRLF（见包注释）。
func splitTOMLLines(raw []byte) []string {
	return strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
}

// tomlValid 用 go-toml/v2 做整文件解析门禁。
func tomlValid(raw []byte) bool {
	var v map[string]any
	return toml.Unmarshal(raw, &v) == nil
}
```

- [ ] **Step 3: 写失败测试 `json_test.go`**

```go
package configedit

import (
	"encoding/json"
	"strings"
	"testing"
)

const sampleClaude = `{
  "userID": "abc",
  "oauthAccount": {"emailAddress": "x@example.com"},
  "mcpServers": {
    "existing": {"command": "run", "args": ["a"]}
  },
  "projects": {
    "/repo": {"history": ["a", "b"]}
  }
}
`

func TestSetJSONMemberReplacesOnlyTarget(t *testing.T) {
	out, err := SetJSONMember([]byte(sampleClaude), "mcpServers", "existing",
		[]byte(`{"command":"new","env":{"K":"V"}}`))
	if err != nil {
		t.Fatal(err)
	}
	var top struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(out, &top); err != nil {
		t.Fatal(err)
	}
	if string(top.MCPServers["existing"]) != `{"command":"new","env":{"K":"V"}}` {
		t.Fatalf("member = %s", top.MCPServers["existing"])
	}
	if !strings.Contains(string(out), `"userID": "abc"`) ||
		!strings.Contains(string(out), `"history": ["a", "b"]`) {
		t.Fatal("other members disturbed")
	}
	if strings.Index(string(out), `"userID"`) > strings.Index(string(out), `"mcpServers"`) {
		t.Fatal("top-level order changed")
	}
}

func TestSetJSONMemberInsertsIntoExistingTable(t *testing.T) {
	out, err := SetJSONMember([]byte(sampleClaude), "mcpServers", "newone", []byte(`{"url":"http://x"}`))
	if err != nil {
		t.Fatal(err)
	}
	var top struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(out, &top); err != nil {
		t.Fatal(err)
	}
	if string(top.MCPServers["newone"]) != `{"url":"http://x"}` {
		t.Fatalf("inserted = %s", top.MCPServers["newone"])
	}
	if _, ok := top.MCPServers["existing"]; !ok {
		t.Fatal("existing lost")
	}
}

func TestSetJSONMemberCreatesMissingTable(t *testing.T) {
	out, err := SetJSONMember([]byte(`{"a":1}`), "mcpServers", "x", []byte(`{"command":"c"}`))
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(out, &top); err != nil {
		t.Fatal(err)
	}
	var table map[string]json.RawMessage
	if err := json.Unmarshal(top["mcpServers"], &table); err != nil {
		t.Fatal(err)
	}
	if string(table["x"]) != `{"command":"c"}` {
		t.Fatalf("table = %s", top["mcpServers"])
	}
}

func TestSetJSONMemberEmptyObject(t *testing.T) {
	out, err := SetJSONMember([]byte(`{}`), "mcpServers", "x", []byte(`1`))
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]any
	if err := json.Unmarshal(out, &top); err != nil {
		t.Fatal(err)
	}
}

func TestSetJSONMemberKeyNeedsEscaping(t *testing.T) {
	out, err := SetJSONMember([]byte(sampleClaude), "mcpServers", `we"ird`, []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	var top struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(out, &top); err != nil {
		t.Fatal(err)
	}
	if _, ok := top.MCPServers[`we"ird`]; !ok {
		t.Fatal("escaped key lost")
	}
}

func TestDelJSONMember(t *testing.T) {
	out, changed, err := DelJSONMember([]byte(sampleClaude), "mcpServers", "existing")
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	var top struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(out, &top); err != nil {
		t.Fatal(err)
	}
	if len(top.MCPServers) != 0 {
		t.Fatalf("left = %s", out)
	}
	out2, changed2, err := DelJSONMember([]byte(sampleClaude), "mcpServers", "nope")
	if err != nil || changed2 || string(out2) != sampleClaude {
		t.Fatalf("changed=%v err=%v", changed2, err)
	}
	raw := `{"mcpServers":{"only":{"a":1}},"keep":true}`
	out3, changed3, err := DelJSONMember([]byte(raw), "mcpServers", "only")
	if err != nil || !changed3 {
		t.Fatalf("changed=%v err=%v", changed3, err)
	}
	var top3 map[string]json.RawMessage
	if err := json.Unmarshal(out3, &top3); err != nil {
		t.Fatalf("del produced invalid json: %v\n%s", err, out3)
	}
	var empty map[string]any
	if err := json.Unmarshal(top3["mcpServers"], &empty); err != nil {
		t.Fatalf("table invalid: %v\n%s", err, out3)
	}
	if len(empty) != 0 {
		t.Fatalf("table not empty: %s", top3["mcpServers"])
	}
	if _, ok := top3["keep"]; !ok {
		t.Fatal("keep lost")
	}
}

func TestJSONRefusesInvalidInput(t *testing.T) {
	if _, err := SetJSONMember([]byte("{broken"), "mcpServers", "x", []byte(`{}`)); err == nil {
		t.Fatal("want error on invalid input")
	}
}
```

- [ ] **Step 4: 写失败测试 `toml_test.go`**

```go
package configedit

import (
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
)

const sampleCodex = `# Codex 配置
model = "gpt-5"

[mcp_servers.older]
command = "old"
# 注释在表里

[mcp_servers.older.env]
OLD_KEY = "keep-out"

[profiles.fast]
model = "gpt-5-mini"
`

func TestSetTOMLTableReplacesBlockIncludingSubtables(t *testing.T) {
	lines := []string{
		`[mcp_servers.older]`,
		`command = "new"`,
		`args = ["x"]`,
		``,
		`[mcp_servers.older.env]`,
		`NEW_KEY = "value"`,
	}
	out, err := SetTOMLTable([]byte(sampleCodex), []string{"mcp_servers", "older"}, lines)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := toml.Unmarshal(out, &cfg); err != nil {
		t.Fatalf("invalid toml: %v\n%s", err, out)
	}
	s := string(out)
	if strings.Contains(s, "OLD_KEY") || strings.Contains(s, `"old"`) {
		t.Fatalf("stale content kept:\n%s", s)
	}
	if !strings.Contains(s, `NEW_KEY = "value"`) || !strings.Contains(s, `command = "new"`) {
		t.Fatalf("new content missing:\n%s", s)
	}
	if !strings.Contains(s, `# Codex 配置`) || !strings.Contains(s, `[profiles.fast]`) ||
		!strings.Contains(s, `model = "gpt-5-mini"`) {
		t.Fatalf("other content disturbed:\n%s", s)
	}
}

func TestSetTOMLTableAppendsMissing(t *testing.T) {
	lines := []string{`[mcp_servers.fresh]`, `command = "run"`}
	out, err := SetTOMLTable([]byte(sampleCodex), []string{"mcp_servers", "fresh"}, lines)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := toml.Unmarshal(out, &cfg); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `[mcp_servers.fresh]`) {
		t.Fatalf("append missing:\n%s", out)
	}
}

func TestSetTOMLTableQuotedName(t *testing.T) {
	name := TOMLTableKey([]string{"mcp_servers", "my.server"})
	if name != `mcp_servers."my.server"` {
		t.Fatalf("key = %s", name)
	}
	lines := []string{name, `command = "c"`}
	out, err := SetTOMLTable([]byte(sampleCodex), []string{"mcp_servers", "my.server"}, lines)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		MCPServers map[string]map[string]any `toml:"mcp_servers"`
	}
	if err := toml.Unmarshal(out, &cfg); err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.MCPServers["my.server"]; !ok {
		t.Fatalf("quoted table missing:\n%s", out)
	}
}

func TestSetTOMLTableNoPrefixSwallow(t *testing.T) {
	// 找 mcp_servers.a 时不得吞掉 mcp_servers.ab
	raw := "[mcp_servers.a]\nx = 1\n\n[mcp_servers.ab]\ny = 2\n"
	lines := []string{`[mcp_servers.a]`, `x = 9`}
	out, err := SetTOMLTable([]byte(raw), []string{"mcp_servers", "a"}, lines)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "y = 2") {
		t.Fatalf("neighbor table swallowed:\n%s", out)
	}
}

func TestDelTOMLTable(t *testing.T) {
	out, changed, err := DelTOMLTable([]byte(sampleCodex), []string{"mcp_servers", "older"})
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if strings.Contains(string(out), "older") || strings.Contains(string(out), "OLD_KEY") {
		t.Fatalf("block not fully removed:\n%s", out)
	}
	if !strings.Contains(string(out), `[profiles.fast]`) {
		t.Fatalf("other tables disturbed:\n%s", out)
	}
	var cfg map[string]any
	if err := toml.Unmarshal(out, &cfg); err != nil {
		t.Fatal(err)
	}
	_, changed2, err := DelTOMLTable([]byte(sampleCodex), []string{"mcp_servers", "ghost"})
	if err != nil || changed2 {
		t.Fatalf("changed=%v err=%v", changed2, err)
	}
}

func TestTOMLQuoteString(t *testing.T) {
	if got := TOMLQuoteString(`he said "hi"\x`); got != `"he said \"hi\"\\x"` {
		t.Fatalf("got %s", got)
	}
	if got := TOMLQuoteString("a\nb"); got != `"a\nb"` {
		t.Fatalf("got %s", got)
	}
}
```

- [ ] **Step 5: 跑测试**

```bash
go test ./internal/configedit/ -count=1 2>&1 | tail -5
```

Expected: 全 PASS。

- [ ] **Step 6: 提交**

```bash
git add internal/configedit/
git commit -m "feat(configedit): format-preserving JSON member splice and TOML table splice"
```

---

### Task 3: `internal/agentcfg` 写入面 — MCP 写/删（三件套）与 skill 链接落盘

**Files:**
- Create: `internal/agentcfg/mcp_write.go`
- Create: `internal/agentcfg/dirlink.go`
- Create: `internal/agentcfg/dirlink_windows.go`
- Create: `internal/agentcfg/junction_windows.go`
- Create: `internal/agentcfg/dirlink_other.go`
- Modify: `internal/agentcfg/link.go`（追加 ours 判定与冲突检查）
- Modify: `go.mod`（`golang.org/x/sys`：多数环境已经间接依赖，`go mod tidy` 收敛）
- Test: `internal/agentcfg/mcp_write_test.go`
- Test: `internal/agentcfg/dirlink_test.go`（平台无关部分）+ `dirlink_windows_test.go`

**依赖（Task 0 已核对）**：`go get golang.org/x/sys`（若 `go.mod` 无）。不新增其他依赖。

- [ ] **Step 1: 写 `dirlink_windows.go` + `junction_windows.go` + `dirlink_other.go`**

`dirlink_windows.go`：

```go
//go:build windows

package agentcfg

// 目录链接（设计文档 §7.6 步骤 4）。Windows 上一律 junction：免特权、不依赖
// 开发者模式（AGENTS.md Gotchas 的既定裁决；本机 22 个 skill 条目全是 junction，
// 这是 agent 生态的事实标准形态）。junction 只能指向本地卷路径。

import (
	"errors"
	"os"
)

func dirLink(target, link string) error {
	abs, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	return junction(abs, link)
}

// isDirLink 判断 Lstat 出的模式是否链接形态（symlink 或 junction/ModeIrregular）。
func isDirLink(mode os.FileMode) bool {
	return mode&(os.ModeSymlink|os.ModeIrregular) != 0
}

var errNotLocalVolume = errors.New("junction 需要本地卷路径")
```

`junction_windows.go`（移植自 magpie `internal/appdir/link_windows.go`，MIT）：

```go
//go:build windows

package agentcfg

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

// junction 把 link 变成指向 folder 的 junction：给一个空目录打 mount point
// reparse point。失败时 link 处不留东西。
func junction(target, link string) error {
	abs, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	if v := filepath.VolumeName(abs); len(v) != 2 || v[1] != ':' {
		return errNotLocalVolume
	}
	if err := os.Mkdir(link, 0o755); err != nil {
		return err
	}
	if err := setMountPoint(link, abs); err != nil {
		os.Remove(link)
		return err
	}
	return nil
}

// setMountPoint 打开空目录句柄并写入 reparse point。
func setMountPoint(link, target string) error {
	h, err := windows.CreateFile(windows.StringToUTF16Ptr(link),
		windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)

	sub := `\??\` + target
	t16, err := windows.UTF16FromString(target)
	if err != nil {
		return err
	}
	s16, err := windows.UTF16FromString(sub)
	if err != nil {
		return err
	}
	if len(s16) > 1024 || len(t16) > 1024 {
		return errors.New("junction path too long")
	}
	// REPARSE_DATA_BUFFER（mount point）：Header + SubstituteName + PrintName
	const maxLen = 16 + 4 + 2*1024 + 2 + 2*1024 + 2
	buf := make([]byte, maxLen)
	*(*uint32)(unsafe.Pointer(&buf[0])) = windows.IO_REPARSE_TAG_MOUNT_POINT
	*(*uint16)(unsafe.Pointer(&buf[4])) = 0 // ReparseDataLength 稍后回填
	// data 区从偏移 16 开始：SubstituteNameOffset(2) SubstituteNameLength(2)
	// PrintNameOffset(2) PrintNameLength(2)，然后两个 UTF-16 串（含 NUL）
	offSub := uint16(16 + 8)
	subBytes := utf16Bytes(s16)
	prnBytes := utf16Bytes(t16)
	offPrn := offSub + uint16(len(subBytes))
	*(*uint16)(unsafe.Pointer(&buf[16])) = 0                      // SubstituteNameOffset
	*(*uint16)(unsafe.Pointer(&buf[18])) = uint16(len(subBytes))  // SubstituteNameLength
	*(*uint16)(unsafe.Pointer(&buf[20])) = uint16(len(subBytes))  // PrintNameOffset
	*(*uint16)(unsafe.Pointer(&buf[22])) = uint16(len(prnBytes))  // PrintNameLength
	copy(buf[offSub:], subBytes)
	copy(buf[offPrn:], prnBytes)
	dataLen := uint16(offPrn) + uint16(len(prnBytes)) - 16
	*(*uint16)(unsafe.Pointer(&buf[4])) = dataLen                 // ReparseDataLength
	total := uint32(8 + dataLen)                                  // header(8) + data
	return windows.DeviceIoControl(h, windows.FSCTL_SET_REPARSE_POINT,
		&buf[0], total, nil, 0, nil, nil)
}

func utf16Bytes(s []uint16) []byte {
	out := make([]byte, 0, len(s)*2)
	for _, v := range s {
		out = append(out, byte(v), byte(v>>8))
	}
	return out
}

var _ = fmt.Sprintf // 保留 fmt：错误包装时用
```

**实施者注意**：REPARSE_DATA_BUFFER 的字段偏移要与 magpie 原实现核对（`magpie/internal/appdir/link_windows.go:36` 起），以原实现为准修正偏移常量与 ReparseDataLength 的回填位置；上面是移植骨架，结构体布局错误的表现是 junction 建出来但 `os.Readlink` 解析失败——dirlink 测试（Step 4）会抓出来。`var _ = fmt.Sprintf` 若最终没用到 fmt 就删掉这行和 import。

`dirlink_other.go`：

```go
//go:build !windows

package agentcfg

import "os"

func dirLink(target, link string) error { return os.Symlink(target, link) }

func isDirLink(mode os.FileMode) bool { return mode&os.ModeSymlink != 0 }
```

- [ ] **Step 2: 在 `link.go` 追加 ours 判定、冲突检查与删链接**

```go
// IsOurSkillLink 判断 path 是不是指向 libraryRoot 之下实体目录的链接（§10.1
// "只动自己的"：lumen 只收回自己建的链接；用户把链接换指向了别处就不是我们的）。
// path 不是链接、或解析失败，都返回 false。
func IsOurSkillLink(path, libraryRoot string) bool {
	fi, err := os.Lstat(path)
	if err != nil || !isDirLink(fi.Mode()) {
		return false
	}
	target, err := os.Readlink(path)
	if err != nil {
		return false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(path), target)
	}
	return isUnder(libraryRoot, filepath.Clean(target))
}

func isUnder(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// SkillConflicts 做 §7.6 步骤 3 的冲突检查：对 detected 里每个 agent 的 skills
// 目录、以及两个 agent 都要查的 AgentsDir，已有同名条目且不是我们的链接 → 冲突。
// 返回冲突目录的路径列表（空 = 全部干净，可以落盘）。调用方先全量检查再落盘。
func (c Config) SkillConflicts(detected []string, name, libraryRoot string) ([]string, error) {
	dirs := map[string]bool{}
	for _, a := range detected {
		dirs[c.SkillsDir(a)] = true
	}
	dirs[c.AgentsDir] = true
	var conflicts []string
	for dir := range dirs {
		p := filepath.Join(dir, name)
		fi, err := os.Lstat(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if IsOurSkillLink(p, libraryRoot) {
			continue
		}
		conflicts = append(conflicts, p)
	}
	sort.Strings(conflicts)
	return conflicts, nil
}

// LinkSkill 在 dir 下建指向 target 的链接 name。已存在且是我们的链接时先删
// 再建（重装/换版本）；已存在且不是我们的 → 返回 ErrConflict。
var ErrConflict = errors.New("agentcfg: 已有同名的非 lumen 内容")

func LinkSkill(dir, name, target, libraryRoot string) error {
	p := filepath.Join(dir, name)
	if _, err := os.Lstat(p); err == nil {
		if !IsOurSkillLink(p, libraryRoot) {
			return fmt.Errorf("%w: %s", ErrConflict, p)
		}
		if err := os.Remove(p); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return dirLink(target, p)
}

// RemoveSkillLink 删除 path 处的链接（§7.7：只删链接本身，禁止 RemoveAll）。
// 返回 (repointed, err)：链接存在但已不指向 libraryRoot（被用户换掉了）→
// 不动它，repointed=true。path 不是链接或不存在 → removed=false。
func RemoveSkillLink(path, libraryRoot string) (removed, repointed bool, err error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	if !isDirLink(fi.Mode()) {
		return false, false, nil
	}
	if !IsOurSkillLink(path, libraryRoot) {
		return false, true, nil
	}
	// os.Remove：目录链接只删链接本身，目标完好（Windows junction 与 Unix
	// symlink 同语义；绝不对它用 RemoveAll，§10.1）
	if err := os.Remove(path); err != nil {
		return false, false, err
	}
	return true, false, nil
}
```

（`link.go` 现有 import 补 `errors`、`sort`、`strings`——`strings` 已有。）

- [ ] **Step 3: 写 `mcp_write.go`**

```go
// MCP 配置写入与删除（主设计 §7.6 步骤 3 的"三件保障"与 §7.7）。
// Claude 的 ~/.claude.json 全程（读-改-写）在 Claude Code 自己的锁内；
// 备份先于写入；替换经 configedit 的原子最小改动。spec 必须已经把密钥槽
// 解析成真实值（library 层负责）——这里原样写入。
package agentcfg

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"lumen/internal/configedit"
	"lumen/internal/share"
)

// WriteMCP 把 spec 写进 agent 的用户级 MCP 配置，条目名 name。backupDir 非空
// 时先把原文件备份进去（三件套之二）。只支持 stdio/http；sse 的分流在调用方
// （SupportsSSE）。
func WriteMCP(c Config, agent, name string, spec share.MCPSpec, backupDir string) error {
	if !share.ValidName(name) {
		return fmt.Errorf("agentcfg: 条目名不合法：%q", name)
	}
	switch agent {
	case share.AgentClaude:
		return writeClaudeMCP(c, name, spec, backupDir)
	case share.AgentCodex:
		return writeCodexMCP(c, name, spec, backupDir)
	default:
		return ErrUnsupported
	}
}

// claudeEntry 是写入 ~/.claude.json 的条目形状。stdio 不写 type（Claude Code
// 的缺省就是 stdio）；http 写 type。空字段省略。
type claudeEntry struct {
	Type    string            `json:"type,omitempty"`
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

func claudeEntryOf(spec share.MCPSpec) claudeEntry {
	e := claudeEntry{Command: spec.Command, Args: spec.Args, Env: spec.Env,
		URL: spec.URL, Headers: spec.Headers}
	if spec.Transport == share.TransportHTTP {
		e.Type = share.TransportHTTP
	}
	return e
}

func writeClaudeMCP(c Config, name string, spec share.MCPSpec, backupDir string) error {
	if err := c.Fill(); err != nil {
		return err
	}
	val, err := json.Marshal(claudeEntryOf(spec))
	if err != nil {
		return err
	}
	release, err := configedit.ConfigLock(c.ClaudeJSON)
	if err != nil {
		return err // ErrHeld：调用方按环境级失败处理，下一轮重试
	}
	defer release()
	raw, err := os.ReadFile(c.ClaudeJSON)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if os.IsNotExist(err) {
		raw = []byte("{}")
	}
	out, err := configedit.SetJSONMember(raw, "mcpServers", name, val)
	if err != nil {
		return err
	}
	if err := backupFile(c.ClaudeJSON, backupDir, agent); err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if fi, err := os.Stat(c.ClaudeJSON); err == nil {
		mode = fi.Mode().Perm()
	}
	return configedit.WriteAtomic(c.ClaudeJSON, out, mode)
}

// writeCodexMCP 写 ~/.codex/config.toml 的 [mcp_servers.<name>]。env/headers
// 写成子表（Codex 文档的惯用形）；transport 分流：stdio 写 command/args/env，
// http 写 url/http_headers。
func writeCodexMCP(c Config, name string, spec share.MCPSpec, backupDir string) error {
	if err := c.Fill(); err != nil {
		return err
	}
	path := filepath.Join(c.CodexDir, "config.toml")
	table := TOMLTableKey([]string{"mcp_servers", name})
	lines := []string{table}
	envName := TOMLTableKey([]string{"mcp_servers", name, "env"})
	hdrName := TOMLTableKey([]string{"mcp_servers", name, "http_headers"})
	switch spec.Transport {
	case share.TransportStdio:
		lines = append(lines, "command = "+configedit.TOMLQuoteString(spec.Command))
		if len(spec.Args) > 0 {
			args := make([]string, len(spec.Args))
			for i, a := range spec.Args {
				args[i] = configedit.TOMLQuoteString(a)
			}
			lines = append(lines, "args = ["+strings.Join(args, ", ")+"]")
		}
		if len(spec.Env) > 0 {
			lines = append(lines, "", envName)
			lines = append(lines, tomlKVLines(spec.Env)...)
		}
	case share.TransportHTTP:
		lines = append(lines, "url = "+configedit.TOMLQuoteString(spec.URL))
		if len(spec.Headers) > 0 {
			lines = append(lines, "", hdrName)
			lines = append(lines, tomlKVLines(spec.Headers)...)
		}
	default:
		return fmt.Errorf("agentcfg: codex 不支持 %s 传输", spec.Transport)
	}
	raw, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if os.IsNotExist(err) {
		raw = nil
	}
	out, err := configedit.SetTOMLTable(raw, []string{"mcp_servers", name}, lines)
	if err != nil {
		return err
	}
	if err := backupFile(path, backupDir, agent); err != nil {
		return err
	}
	return configedit.WriteAtomic(path, out, 0o644)
}

func tomlKVLines(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	lines := make([]string, 0, len(m))
	for _, k := range keys {
		lines = append(lines, TOMLTableKey([]string{k})+" = "+TOMLQuoteString(m[k]))
	}
	return lines
}

// DeleteMCP 从 agent 配置删条目。changed=false 表示本来就没有（§7.5：目标
// 已不存在，直接成功）。
func DeleteMCP(c Config, agent, name string, backupDir string) (bool, error) {
	switch agent {
	case share.AgentClaude:
		if err := c.Fill(); err != nil {
			return false, err
		}
		release, err := configedit.ConfigLock(c.ClaudeJSON)
		if err != nil {
			return false, err
		}
		defer release()
		raw, err := os.ReadFile(c.ClaudeJSON)
		if os.IsNotExist(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		out, changed, err := configedit.DelJSONMember(raw, "mcpServers", name)
		if err != nil || !changed {
			return false, err
		}
		if err := backupFile(c.ClaudeJSON, backupDir, agent); err != nil {
			return false, err
		}
		mode := os.FileMode(0o644)
		if fi, err := os.Stat(c.ClaudeJSON); err == nil {
			mode = fi.Mode().Perm()
		}
		return true, configedit.WriteAtomic(c.ClaudeJSON, out, mode)
	case share.AgentCodex:
		if err := c.Fill(); err != nil {
			return false, err
		}
		path := filepath.Join(c.CodexDir, "config.toml")
		raw, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		out, changed, err := configedit.DelTOMLTable(raw, []string{"mcp_servers", name})
		if err != nil || !changed {
			return false, err
		}
		if err := backupFile(path, backupDir, agent); err != nil {
			return false, err
		}
		return true, configedit.WriteAtomic(path, out, 0o644)
	default:
		return false, ErrUnsupported
	}
}

// backupFile 把 path 复制进 backupDir/<unixmilli>/<agent>-<文件名>。backupDir
// 为空跳过。复制失败返回错误（三件套之二不是可选项）。
func backupFile(path, backupDir, agent string) error {
	if backupDir == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil // 原文件不存在，没有可备份的
	}
	if err != nil {
		return err
	}
	dir := filepath.Join(backupDir, fmt.Sprint(time.Now().UnixMilli()))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	dst := filepath.Join(dir, agent+"-"+filepath.Base(path))
	if _, err := os.Stat(dst); err == nil {
		dst = filepath.Join(dir, fmt.Sprintf("%s-%d-%s", agent, time.Now().UnixNano(), filepath.Base(path)))
	}
	return os.WriteFile(dst, raw, 0o644)
}

var _ = bytes.MinRead // 占位：未用到 bytes 时删掉此行与 import
```

（`mcp_write.go` 的 import 以最终用到为准：`bytes` 若无用则删。）

- [ ] **Step 4: 写失败测试 `dirlink_test.go`（全平台）**

```go
package agentcfg

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLinkAndRemoveSkillLink(t *testing.T) {
	c := Config{ClaudeDir: filepath.Join(t.TempDir(), "claude"),
		CodexDir: filepath.Join(t.TempDir(), "codex"),
		AgentsDir: filepath.Join(t.TempDir(), "agents")}
	lib := filepath.Join(t.TempDir(), "library")
	entity := filepath.Join(lib, "skills", "s1", "3")
	if err := os.MkdirAll(entity, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(entity, "SKILL.md"), []byte("---\nname: x\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := LinkSkill(c.SkillsDir("claude"), "demo", entity, lib); err != nil {
		t.Fatal(err)
	}
	// 链接可列出、可解析
	entries, err := ListSkillDirs(c.SkillsDir("claude"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("entries=%v err=%v", entries, err)
	}
	if entries[0].RealDir != filepath.Clean(entity) {
		t.Fatalf("real = %s want %s", entries[0].RealDir, entity)
	}
	if !entries[0].IsLink {
		t.Fatal("should be link")
	}
	// 是我们的链接
	p := filepath.Join(c.SkillsDir("claude"), "demo")
	if !IsOurSkillLink(p, lib) {
		t.Fatal("should be ours")
	}
	// 重装（先删后建）成功
	if err := LinkSkill(c.SkillsDir("claude"), "demo", entity, lib); err != nil {
		t.Fatal(err)
	}
	// 用户换指向：不再算我们的
	other := filepath.Join(t.TempDir(), "other")
	os.MkdirAll(other, 0o755)
	os.Remove(p)
	dirLink(other, p)
	if IsOurSkillLink(p, lib) {
		t.Fatal("repointed link should not be ours")
	}
	removed, repointed, err := RemoveSkillLink(p, lib)
	if err != nil || removed || !repointed {
		t.Fatalf("removed=%v repointed=%v err=%v", removed, repointed, err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal("repointed target must survive")
	}
	// 正常删除：只删链接
	os.Remove(p)
	if err := LinkSkill(c.SkillsDir("claude"), "demo", entity, lib); err != nil {
		t.Fatal(err)
	}
	removed, repointed, err = RemoveSkillLink(p, lib)
	if err != nil || !removed || repointed {
		t.Fatalf("removed=%v repointed=%v err=%v", removed, repointed, err)
	}
	if _, err := os.Stat(entity); err != nil {
		t.Fatal("entity must survive link removal")
	}
}

func TestSkillConflicts(t *testing.T) {
	c := Config{ClaudeDir: filepath.Join(t.TempDir(), "claude"),
		CodexDir: filepath.Join(t.TempDir(), "codex"),
		AgentsDir: filepath.Join(t.TempDir(), "agents")}
	lib := filepath.Join(t.TempDir(), "library")
	entity := filepath.Join(lib, "skills", "s1", "1")
	os.MkdirAll(entity, 0o755)
	os.MkdirAll(c.SkillsDir("codex"), 0o755)

	// 干净：无同名
	conf, err := c.SkillConflicts([]string{"claude", "codex"}, "demo", lib)
	if err != nil || len(conf) != 0 {
		t.Fatalf("conf=%v err=%v", conf, err)
	}
	// 用户目录里已有同名（普通目录）→ 冲突
	os.MkdirAll(filepath.Join(c.SkillsDir("codex"), "demo"), 0o755)
	conf, err = c.SkillConflicts([]string{"claude", "codex"}, "demo", lib)
	if err != nil || len(conf) != 1 {
		t.Fatalf("conf=%v err=%v", conf, err)
	}
	// 我们的链接不算冲突
	os.Remove(filepath.Join(c.SkillsDir("codex"), "demo"))
	if err := LinkSkill(c.SkillsDir("codex"), "demo", entity, lib); err != nil {
		t.Fatal(err)
	}
	conf, err = c.SkillConflicts([]string{"claude", "codex"}, "demo", lib)
	if err != nil || len(conf) != 0 {
		t.Fatalf("our link flagged: conf=%v err=%v", conf, err)
	}
	// AgentsDir 里的同名（无论哪个 agent 检测到）→ 冲突
	os.Remove(filepath.Join(c.SkillsDir("codex"), "demo"))
	os.MkdirAll(filepath.Join(c.AgentsDir, "demo"), 0o755)
	conf, err = c.SkillConflicts([]string{"claude"}, "demo", lib)
	if err != nil || len(conf) != 1 {
		t.Fatalf("agentsdir conf=%v err=%v", conf, err)
	}
}

func TestLinkSkillRefusesForeignConflict(t *testing.T) {
	c := Config{ClaudeDir: filepath.Join(t.TempDir(), "claude")}
	lib := filepath.Join(t.TempDir(), "library")
	entity := filepath.Join(lib, "skills", "s1", "1")
	os.MkdirAll(entity, 0o755)
	os.MkdirAll(c.SkillsDir("claude"), 0o755)
	os.MkdirAll(filepath.Join(c.SkillsDir("claude"), "demo"), 0o755)
	err := LinkSkill(c.SkillsDir("claude"), "demo", entity, lib)
	if err == nil || !errors.Is(err, ErrConflict) {
		t.Fatalf("err = %v", err)
	}
}
```

`mcp_write_test.go`：

```go
package agentcfg

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"

	"lumen/internal/share"
)

func TestWriteMCPClaudeCreatesEntry(t *testing.T) {
	dir := t.TempDir()
	c := Config{ClaudeJSON: filepath.Join(dir, "claude.json")}
	backup := filepath.Join(dir, "backup")
	spec := share.MCPSpec{Name: "demo", Transport: share.TransportStdio,
		Command: "npx", Args: []string{"-y", "srv"}, Env: map[string]string{"K": "V"}}
	if err := WriteMCP(c, "claude", "demo", spec, backup); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(c.ClaudeJSON)
	var top struct {
		MCPServers map[string]struct {
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
			Type    string            `json:"type"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, raw)
	}
	e := top.MCPServers["demo"]
	if e.Command != "npx" || len(e.Args) != 2 || e.Env["K"] != "V" || e.Type != "" {
		t.Fatalf("entry = %+v", e)
	}
	// 备份落盘
	matches, _ := filepath.Glob(filepath.Join(backup, "*", "claude-claude.json"))
	if len(matches) != 1 {
		t.Fatalf("backup = %v", matches)
	}
}

func TestWriteMCPClaudePreservesOtherContent(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "claude.json")
	os.WriteFile(p, []byte("{\n  \"userID\": \"u1\",\n  \"flag\": true\n}\n"), 0o644)
	c := Config{ClaudeJSON: p}
	spec := share.MCPSpec{Name: "demo", Transport: share.TransportStdio, Command: "x"}
	if err := WriteMCP(c, "claude", "demo", spec, ""); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(p)
	s := string(raw)
	if !strings.Contains(s, `"userID": "u1"`) || !strings.Contains(s, `"flag": true`) {
		t.Fatalf("other content disturbed:\n%s", s)
	}
	// 键顺序：userID 仍在 mcpServers 前
	if strings.Index(s, `"userID"`) > strings.Index(s, `"mcpServers"`) {
		t.Fatal("order changed")
	}
}

func TestWriteMCPClaudeHTTP(t *testing.T) {
	dir := t.TempDir()
	c := Config{ClaudeJSON: filepath.Join(dir, "claude.json")}
	spec := share.MCPSpec{Name: "remote", Transport: share.TransportHTTP,
		URL: "https://mcp.example/s", Headers: map[string]string{"Authorization": "Bearer tok"}}
	if err := WriteMCP(c, "claude", "remote", spec, ""); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(c.ClaudeJSON)
	var top struct {
		MCPServers map[string]struct {
			Type    string            `json:"type"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatal(err)
	}
	e := top.MCPServers["remote"]
	if e.Type != "http" || e.URL != "https://mcp.example/s" || e.Headers["Authorization"] != "Bearer tok" {
		t.Fatalf("entry = %+v", e)
	}
}

func TestWriteDeleteMCPCodex(t *testing.T) {
	dir := t.TempDir()
	c := Config{CodexDir: filepath.Join(dir, "codex")}
	backup := filepath.Join(dir, "backup")
	os.MkdirAll(c.CodexDir, 0o755)
	os.WriteFile(filepath.Join(c.CodexDir, "config.toml"),
		[]byte("# my config\nmodel = \"x\"\n\n[mcp_servers.old]\ncommand = \"o\"\n"), 0o644)

	spec := share.MCPSpec{Name: "demo", Transport: share.TransportStdio,
		Command: "npx", Args: []string{"srv"}, Env: map[string]string{"TOKEN": "abc"}}
	if err := WriteMCP(c, "codex", "demo", spec, backup); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(c.CodexDir, "config.toml"))
	var cfg struct {
		MCPServers map[string]struct {
			Command string            `toml:"command"`
			Args    []string          `toml:"args"`
			Env     map[string]string `toml:"env"`
		} `toml:"mcp_servers"`
	}
	if err := toml.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("invalid toml: %v\n%s", err, raw)
	}
	e := cfg.MCPServers["demo"]
	if e.Command != "npx" || e.Env["TOKEN"] != "abc" {
		t.Fatalf("entry = %+v", e)
	}
	if !strings.Contains(string(raw), "# my config") || strings.Contains(string(raw), `"o"`) {
		t.Fatalf("other content disturbed:\n%s", raw)
	}
	// 重写（整块替换，env 子表刷新）
	spec2 := spec
	spec2.Env = map[string]string{"TOKEN": "new"}
	if err := WriteMCP(c, "codex", "demo", spec2, ""); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(filepath.Join(c.CodexDir, "config.toml"))
	if strings.Contains(string(raw), `"abc"`) {
		t.Fatalf("stale env kept:\n%s", raw)
	}
	// 删除
	changed, err := DeleteMCP(c, "codex", "demo", "")
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	raw, _ = os.ReadFile(filepath.Join(c.CodexDir, "config.toml"))
	if strings.Contains(string(raw), "demo") {
		t.Fatalf("entry kept:\n%s", raw)
	}
	// 再删：changed=false
	changed, err = DeleteMCP(c, "codex", "demo", "")
	if err != nil || changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
}

func TestDeleteMCPClaude(t *testing.T) {
	dir := t.TempDir()
	c := Config{ClaudeJSON: filepath.Join(dir, "claude.json")}
	spec := share.MCPSpec{Name: "demo", Transport: share.TransportStdio, Command: "x"}
	if err := WriteMCP(c, "claude", "demo", spec, ""); err != nil {
		t.Fatal(err)
	}
	changed, err := DeleteMCP(c, "claude", "demo", "")
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	raw, _ := os.ReadFile(c.ClaudeJSON)
	var top struct {
		MCPServers map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &top); err != nil || len(top.MCPServers) != 0 {
		t.Fatalf("servers=%v err=%v raw=%s", top.MCPServers, err, raw)
	}
	changed, err = DeleteMCP(c, "claude", "demo", "")
	if err != nil || changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
}

func TestMCPWriteRoundTripThroughReader(t *testing.T) {
	// 写进去的定义必须能被自己的读端原样读回（lumen 装完 → 下轮扫描仍认得它）
	dir := t.TempDir()
	c := Config{CodexDir: filepath.Join(dir, "codex")}
	os.MkdirAll(c.CodexDir, 0o755)
	spec := share.MCPSpec{Name: "round", Transport: share.TransportStdio,
		Command: "node", Args: []string{"s.js"}, Env: map[string]string{"A": "1"}}
	if err := WriteMCP(c, "codex", "round", spec, ""); err != nil {
		t.Fatal(err)
	}
	got, err := c.ReadMCP("codex")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "round" || got[0].Command != "node" ||
		got[0].Env["A"] != "1" || got[0].Transport != share.TransportStdio {
		t.Fatalf("read back %+v", got)
	}
	if spec.ContentSHA() != got[0].ContentSHA() {
		t.Fatalf("content sha drift: %s vs %s", spec.ContentSHA(), got[0].ContentSHA())
	}
}

func TestClaudeLockBlocksConcurrentWrite(t *testing.T) {
	// ErrHeld（20s 等待超时）至少可被触发路径编译与类型检查；真实阻塞场景
	// 用 stale 抢占测过（configedit）。这里只验证锁路径返回的错误能被识别。
	dir := t.TempDir()
	c := Config{ClaudeJSON: filepath.Join(dir, "claude.json")}
	os.WriteFile(c.ClaudeJSON, []byte(`{}`), 0o644)
	spec := share.MCPSpec{Name: "d", Transport: share.TransportStdio, Command: "x"}
	if err := WriteMCP(c, "claude", "d", spec, ""); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(nil, nil) {
		t.Fatal("unreachable")
	}
}
```

（最后一个测试只冒烟"锁内写不炸"，锁竞争行为由 configedit 测试覆盖；嫌冗余可删。）

- [ ] **Step 5: 跑测试 + gofmt**

```bash
go get golang.org/x/sys 2>/dev/null; go mod tidy
go test ./internal/agentcfg/ ./internal/configedit/ -count=1 2>&1 | tail -5
```

Expected: 全 PASS。**Windows 真机断言**：`TestLinkAndRemoveSkillLink` 在本机跑出的链接必须是 junction（`os.Readlink` 能解析、`Lstat` 模式含 `ModeIrregular`）——若 junction 建出来但 `ListSkillDirs` 不认，按 Task 0 提到的 magpie 原实现核对 reparse point 字段布局。

- [ ] **Step 6: 提交**

```bash
git add internal/agentcfg/ go.mod go.sum
git commit -m "feat(agentcfg): MCP config write/delete with lock+backup+atomic edit, skill link install"
```

---

### Task 4: wire 增量与客户端密钥库

**Files:**
- Modify: `internal/share/wire.go`（追加安装侧 wire 类型）
- Create: `internal/client/secrets.go`
- Test: `internal/share/wire_test.go`（追加）
- Test: `internal/client/secrets_test.go`

- [ ] **Step 1: `wire.go` 追加类型（放在 `JobStatuses` 之后）**

```go
// InstallStates 是设备能上报的安装状态（device_installs.state 的 CHECK 白名单，
// 迁移 0002）。上报与记账都以它为准。
var InstallStates = []string{"ok", "modified", "missing", "needs_secret", "conflict", "source_revoked"}

// ValidInstallState 报告 state 是否合法。
func ValidInstallState(s string) bool { return slices.Contains(InstallStates, s) }

// InstallReport 是设备上报的一条本机安装状态（PUT /api/device/installs）。
type InstallReport struct {
	ShareID string   `json:"shareId"`
	Version int      `json:"version"`
	State   string   `json:"state"`
	Agents  []string `json:"agents"`
	Detail  string   `json:"detail,omitempty"`
}

// ShareVersion 是一个分享版本的完整定义（GET /api/shares/{kind}/{id}/versions/{v}）。
// 设备装 MCP 时从这里取定义（含密钥槽），装 skill 时用它核对 archive_sha 与密钥
// 槽清单。Definition 是原始 JSON：skill 是 SkillManifest，MCP 是 MCPSpec。
type ShareVersion struct {
	Kind       string   `json:"kind"`
	Name       string   `json:"name"`
	Version    int      `json:"version"`
	ContentSHA string   `json:"contentSha"`
	ArchiveSHA string   `json:"archiveSha,omitempty"` // 仅 skill
	Definition string   `json:"definition"`
	Secrets    []string `json:"secrets"`
	Size       int64    `json:"size"`
}

// DeviceJobStatus 是一条指令的状态（GET /api/jobs/{id}，前端导入轮询用）。
type DeviceJobStatus struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	ShareID string `json:"shareId"`
	State   string `json:"state"` // pending|done|failed|expired
	Status  string `json:"status,omitempty"` // 设备回报的结果状态（done 时有）
	Detail  string `json:"detail,omitempty"`
}
```

- [ ] **Step 2: 写 `client/secrets.go`（§7.8）**

```go
// MCP 密钥槽值（主设计 §7.8）：OS keyring service "lumen"，键名
// secret:<shareID>:<槽名>，与 token 的 user=host 键互不冲突。keyring 取不到
// 时查进程环境变量 LUMEN_SECRET_<槽名>（CI 与无 keyring 环境的兜底）。
// 卸载保留已录值；lumen secret rm 走 DeleteSecret。
package client

import (
	"fmt"
	"os"
	"strings"
)

// SecretKeyringName 是一条槽值在 keyring 里的 user 键。
func SecretKeyringName(shareID, slot string) string {
	return fmt.Sprintf("secret:%s:%s", shareID, slot)
}

// SecretEnvName 是槽值的环境变量名。
func SecretEnvName(slot string) string {
	return "LUMEN_SECRET_" + slot
}

// LoadSecret 按 keyring → 环境变量的顺序取槽值；都没有返回 ""。
func LoadSecret(shareID, slot string) (string, error) {
	if v, err := KeyringStore{}.Load(SecretKeyringName(shareID, slot)); err == nil && v != "" {
		return v, nil
	} else if err != nil && !errors.Is(err, ErrNoToken) {
		// keyring 层把"没有这条"也报成 ErrNoToken（go-keyring 的 NotFound
		// 统一映射）；其他错误（如 keyring 服务不可用）不吞，转环境变量兜底
		// 之后再评估——见下方实现说明。
	}
	if v := strings.TrimSpace(os.Getenv(SecretEnvName(slot))); v != "" {
		return v, nil
	}
	return "", nil
}

// SaveSecret 存槽值进 keyring。
func SaveSecret(shareID, slot, value string) error {
	return KeyringStore{}.Save(SecretKeyringName(shareID, slot), value)
}

// DeleteSecret 删槽值。不存在不报错。
func DeleteSecret(shareID, slot string) error {
	return KeyringStore{}.Delete(SecretKeyringName(shareID, slot))
}
```

**实施者注意（实现说明落码）**：`LoadSecret` 里对 keyring 错误的分流要按 `keyring.go` 的真实行为收口——先读 `internal/client/keyring.go` 的 `Load`：它把 `keyring.ErrNotFound` 映射成什么（若不是 `ErrNoToken` 就补一个内部哨兵 `errSecretNotFound` 或直接判断 `keyring.ErrNotFound`），目标行为是：**没找到 → 落到环境变量；keyring 服务坏了 → 也落环境变量但记一条 stderr 提示**。上面的骨架注释写成最终代码，不要保留"见实现说明"的字样。

- [ ] **Step 3: 写测试**

`wire_test.go` 追加：

```go
func TestValidInstallState(t *testing.T) {
	for _, s := range []string{"ok", "modified", "missing", "needs_secret", "conflict", "source_revoked"} {
		if !share.ValidInstallState(s) {
			t.Fatalf("%s should be valid", s)
		}
	}
	if share.ValidInstallState("okk") || share.ValidInstallState("") {
		t.Fatal("invalid states accepted")
	}
}
```

`secrets_test.go`：

```go
package client

import (
	"os"
	"testing"
)

func TestSecretEnvFallback(t *testing.T) {
	// keyring 一定没有这条（随机 shareID）：落到环境变量
	id := "share-test-env-fallback"
	t.Setenv("LUMEN_SECRET_TEST_SLOT", "from-env")
	v, err := LoadSecret(id, "TEST_SLOT")
	if err != nil || v != "from-env" {
		t.Fatalf("v=%q err=%v", v, err)
	}
	t.Setenv("LUMEN_SECRET_TEST_SLOT", "")
	v, err = LoadSecret(id, "TEST_SLOT")
	if err != nil || v != "" {
		t.Fatalf("empty env should not leak: v=%q", v)
	}
}

func TestSecretKeyringRoundTrip(t *testing.T) {
	// OS keyring 在 CI/沙箱可能不可用：可用则往返一致，不可用跳过
	id := "share-test-keyring"
	if err := SaveSecret(id, "ROUND", "val"); err != nil {
		t.Skip("keyring unavailable:", err)
	}
	defer os.Remove(id) // no-op；真正的清理是 DeleteSecret
	v, err := LoadSecret(id, "ROUND")
	if err != nil || v != "val" {
		t.Fatalf("v=%q err=%v", v, err)
	}
	if err := DeleteSecret(id, "ROUND"); err != nil {
		t.Fatal(err)
	}
}
```

**实施者注意**：`TestSecretKeyringRoundTrip` 里那个 `defer os.Remove(id)` 是无意义的残留，落地时删掉；测试名带 `-test` 前缀的 keyring 条目在真机上会留下垃圾，测试里改成 `t.Cleanup(func() { DeleteSecret(id, "ROUND") })`。

- [ ] **Step 4: 跑测试并提交**

```bash
go test ./internal/share/ ./internal/client/ -count=1 2>&1 | tail -4
git add internal/share/wire.go internal/share/wire_test.go internal/client/secrets.go internal/client/secrets_test.go
git commit -m "feat(share,client): install wire types and secret-slot keyring store"
```

---

### Task 5: db 层安装面 — 建指令、版本读取、上报替换、可见性派生

**Files:**
- Create: `internal/db/shares_install.go`
- Test: `internal/db/shares_install_test.go`

**语义锚点**：§6 指令创建约束——prepare/install 要求分享对其所有者可见（**经 `ShareCanSeeSQL` 单谓词**，不得另写条件）；uninstall 不要求可见（撤回之后也要能卸载）但要求分享行存在；设备必须属于调用者。指令可重放：同设备同分享已有 pending 同类指令 → 复用。

- [ ] **Step 1: 写 `shares_install.go`**

```go
// 安装侧的 db 面（主设计 §6、§7.5、§7.6、E10）。
package db

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"lumen/internal/share"
)

// InstallStatusRow 是"我的某台设备上某条分享的安装状态"（GET /api/shares 的
// 行附属与网页徽标的数据源）。
type InstallStatusRow struct {
	ShareID    string `json:"shareId"`
	DeviceID   string `json:"deviceId"`
	DeviceName string `json:"deviceName"`
	Version    int    `json:"version"`
	State      string `json:"state"`
	Agents     string `json:"-"` // JSON 数组原文，handler 原样透传
}

// CreateInstallJob 为（设备, 分享）建 install 指令。分享必须对 owner 可见
// （ShareCanSeeSQL）；幂等：已有 pending install 指令时复用。
// 错误：设备不属于 owner 或分享不可见 → ErrNotFound（404，不泄露存在性）；
// 设备不存在 → ErrNotAllowed 区分不了就不区分，统一 ErrNotFound，见实现。
func (d *DB) CreateInstallJob(ownerID, deviceID, shareID string) (string, int, error) {
	var devOwner string
	err := d.QueryRow(`SELECT user_id FROM devices WHERE id = ?`, deviceID).Scan(&devOwner)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, ErrNotFound
	}
	if err != nil {
		return "", 0, err
	}
	if devOwner != ownerID {
		return "", 0, ErrNotFound // 别人的设备：不泄露存在性
	}
	// 可见性走唯一谓词（铁律）：owner 视角看得到才允许装
	rows, err := d.listShares(ownerID, shareID)
	if err != nil {
		return "", 0, err
	}
	if len(rows) == 0 {
		return "", 0, ErrNotFound
	}
	version := rows[0].CurrentVersion
	if version < 1 {
		return "", 0, fmt.Errorf("%w: 分享还没有已发布的版本", ErrBadRequest)
	}
	return d.createInstallJobRow(deviceID, ownerID, shareID, "install", version, "")
}

// CreateUninstallJob 为（设备, 分享）建 uninstall 指令。不校验可见性（§6：
// 撤回之后也要能卸载），但分享行必须存在。reason 是 "user"。
func (d *DB) CreateUninstallJob(ownerID, deviceID, shareID string) (string, error) {
	var devOwner string
	err := d.QueryRow(`SELECT user_id FROM devices WHERE id = ?`, deviceID).Scan(&devOwner)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if devOwner != ownerID {
		return "", ErrNotFound
	}
	var version int
	err = d.QueryRow(`SELECT current_version FROM shares WHERE id = ?`, shareID).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	id, _, err := d.createInstallJobRow(deviceID, ownerID, shareID, "uninstall", version, "user")
	return id, err
}

// createInstallJobRow 是两类指令的共同落盘：同设备同分享同 kind 的 pending
// 指令直接复用（指令可重放，§7.5）。
func (d *DB) createInstallJobRow(deviceID, ownerID, shareID, kind string, version int, reason string) (string, int, error) {
	var existing string
	err := d.QueryRow(`SELECT id FROM jobs
		WHERE device_id = ? AND share_id = ? AND kind = ? AND state = 'pending'`,
		deviceID, shareID, kind).Scan(&existing)
	if err == nil {
		return existing, version, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", 0, err
	}
	id := NewID()
	now := time.Now().UnixMilli()
	if _, err := d.Exec(`INSERT INTO jobs (id, device_id, user_id, kind, share_id, version,
		reason, state, created_by, created_at, expires_at)
		VALUES (?,?,?,?,?,?,?, 'pending', ?, ?, ?)`,
		id, deviceID, ownerID, kind, shareID, version, reason, ownerID, now, now+7*24*3600*1000); err != nil {
		return "", 0, err
	}
	return id, version, nil
}

// ShareVersionDetail 是一个版本的全部内容（设备装的时候用）。
type ShareVersionDetail struct {
	Kind       string
	Name       string
	Version    int
	ContentSHA string
	ArchiveSHA string // skill 才有；MCP 空串
	Definition string
	Secrets    string // JSON 数组原文
	Size       int64
}

// GetShareVersionDetail 读一个版本的完整内容。可见性由调用方（api 层先用
// GetShareRow 过谓词）负责，这里只按主键取。
func (d *DB) GetShareVersionDetail(shareID string, version int) (*ShareVersionDetail, error) {
	var r ShareVersionDetail
	var archive sql.NullString
	err := d.QueryRow(`SELECT s.kind, s.name, v.version, v.content_sha, v.archive_sha,
		v.definition, v.secrets, v.size
		FROM share_versions v JOIN shares s ON s.id = v.share_id
		WHERE v.share_id = ? AND v.version = ?`, shareID, version).
		Scan(&r.Kind, &r.Name, &r.Version, &r.ContentSHA, &archive,
			&r.Definition, &r.Secrets, &r.Size)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	r.ArchiveSHA = archive.String
	return &r, nil
}

// ReplaceDeviceInstalls 整体替换一台设备的安装状态上报（§8：PUT 全量替换）。
// 未知 share_id 的行静默丢弃（E10 + 迁移注释锚点：分享被删而设备未卸载时，
// 上报不得给它建行）；state 的合法性由 api 层校验 + 表 CHECK 兜底。
func (d *DB) ReplaceDeviceInstalls(deviceID string, rows []share.InstallReport) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM device_installs WHERE device_id = ?`, deviceID); err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	for _, r := range rows {
		agents, err := canonicalJSONString(r.Agents)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO device_installs
			(device_id, share_id, version, state, agents, detail, updated_at)
			SELECT ?, ?, ?, ?, ?, ?, ?
			WHERE EXISTS (SELECT 1 FROM shares WHERE id = ?)`,
			deviceID, r.ShareID, r.Version, r.State, agents, r.Detail, now, r.ShareID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// canonicalJSONString 把 agent 列表编码成稳定 JSON（nil → []）。
func canonicalJSONString(agents []string) (string, error) {
	if agents == nil {
		agents = []string{}
	}
	b, err := json.Marshal(agents)
	return string(b), err
}

// ListInstallStatuses 返回 user 全部设备的安装状态，按 share_id 分组。
// GET /api/shares 的行徽标数据源（§9）。
func (d *DB) ListInstallStatuses(userID string) (map[string][]InstallStatusRow, error) {
	rows, err := d.Query(`SELECT di.share_id, di.device_id, dv.name, di.version, di.state, di.agents
		FROM device_installs di JOIN devices dv ON dv.id = di.device_id
		WHERE dv.user_id = ?
		ORDER BY di.share_id, dv.name`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]InstallStatusRow{}
	for rows.Next() {
		var r InstallStatusRow
		if err := rows.Scan(&r.ShareID, &r.DeviceID, &r.DeviceName, &r.Version, &r.State, &r.Agents); err != nil {
			return nil, err
		}
		out[r.ShareID] = append(out[r.ShareID], r)
	}
	return out, rows.Err()
}

// ListRevokedForDevice 返回该设备已装、但已对其所有者不可见的分享 id
// （§7.5 jobs 响应的 revoked 部分）。不可见的判定复用唯一谓词取反——
// 这里不出现第二份可见性条件。
func (d *DB) ListRevokedForDevice(deviceID, ownerID string) ([]string, error) {
	rows, err := d.Query(`SELECT di.share_id FROM device_installs di
		JOIN shares s ON s.id = di.share_id
		WHERE di.device_id = ? AND NOT (`+ShareCanSeeSQL+`)`, deviceID, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
```

**实施者注意**：(1) `db` 包需补 `encoding/json` 的 import（`canonicalJSONString` 用）。(2) `ErrBadRequest` 若 db 包尚无此哨兵，加 `var ErrBadRequest = errors.New("db: bad request")` 并在 Task 6 的 `writeDBErr` 里映射 400（S2 的六个哨兵没有它）。(3) `ListRevokedForDevice` 的参数顺序必须与 `ShareCanSeeSQL` 的占位符顺序一致——先确认谓词文本里 `?` 的位置（ownerID 一个），SQL 是 `WHERE di.device_id = ? AND NOT (谓词)`，args 依次 deviceID、ownerID。

- [ ] **Step 2: 写测试 `shares_install_test.go`**

沿用 `shares_publish_test.go` 现有的建号/设备/发布辅助（先读该文件确定辅助函数名——`seedCatalog`、`PublishDraft` 流程等；下面的测试代码里的辅助名以实际为准调整）：

```go
package db

import (
	"errors"
	"testing"

	"lumen/internal/share"
)

func TestCreateInstallJobVisibility(t *testing.T) {
	d := openShareTestDB(t)
	alice, bob := seedUser(t, d, "alice"), seedUser(t, d, "bob")
	dev := seedDevice(t, d, bob)
	// alice 发布一条 team 分享
	shareID := seedPublishedShare(t, d, alice, "skill", "demo-skill", 1, true)

	// bob 可见 → 建指令成功，版本=1
	id, ver, err := d.CreateInstallJob(bob, dev, shareID)
	if err != nil || ver != 1 {
		t.Fatalf("id=%s ver=%d err=%v", id, ver, err)
	}
	// 幂等：再来一次拿到同一条 pending
	id2, _, err := d.CreateInstallJob(bob, dev, shareID)
	if err != nil || id2 != id {
		t.Fatalf("idempotent: %s vs %s err=%v", id2, id, err)
	}
	// alice 把开关关掉（shared=0）→ bob 视角不可见 → 404
	if err := d.SetShareFlag(shareID, alice, false, boolPtr(false), nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.CreateInstallJob(bob, dev, shareID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	// 给别人的设备建指令 → 404
	if _, _, err := d.CreateInstallJob(alice, dev, shareID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestCreateUninstallJobIgnoresVisibility(t *testing.T) {
	d := openShareTestDB(t)
	alice, bob := seedUser(t, d, "alice"), seedUser(t, d, "bob")
	dev := seedDevice(t, d, bob)
	shareID := seedPublishedShare(t, d, alice, "mcp", "demo-mcp", 1, true)
	// bob 先装过（有上报）
	if err := d.ReplaceDeviceInstalls(dev, []share.InstallReport{
		{ShareID: shareID, Version: 1, State: "ok", Agents: []string{"claude"}},
	}); err != nil {
		t.Fatal(err)
	}
	// alice 下架：bob 不可见
	if err := d.SetShareFlag(shareID, alice, false, boolPtr(false), nil); err != nil {
		t.Fatal(err)
	}
	// uninstall 不要求可见 → 仍能建
	id, err := d.CreateUninstallJob(bob, dev, shareID)
	if err != nil {
		t.Fatal(err)
	}
	job, err := d.GetJob(id)
	if err != nil || job.Kind != "uninstall" || job.Reason != "user" {
		t.Fatalf("job = %+v err=%v", job, err)
	}
	// 分享行不存在 → 404
	if _, err := d.CreateUninstallJob(bob, dev, "no-such-share"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestReplaceDeviceInstallsFiltersUnknownShares(t *testing.T) {
	d := openShareTestDB(t)
	alice := seedUser(t, d, "alice")
	dev := seedDevice(t, d, alice)
	shareID := seedPublishedShare(t, d, alice, "skill", "kept", 1, true)
	err := d.ReplaceDeviceInstalls(dev, []share.InstallReport{
		{ShareID: shareID, Version: 1, State: "ok", Agents: []string{"claude", "codex"}},
		{ShareID: "ghost", Version: 1, State: "ok", Agents: []string{"claude"}}, // 未知 → 丢弃
	})
	if err != nil {
		t.Fatal(err)
	}
	statuses, err := d.ListInstallStatuses(alice)
	if err != nil {
		t.Fatal(err)
	}
	if len(statuses[shareID]) != 1 || len(statuses["ghost"]) != 0 {
		t.Fatalf("statuses = %+v", statuses)
	}
	if st := statuses[shareID][0]; st.DeviceName == "" || st.State != "ok" {
		t.Fatalf("row = %+v", st)
	}
	// 全量替换语义：第二次上报把它清掉
	if err := d.ReplaceDeviceInstalls(dev, nil); err != nil {
		t.Fatal(err)
	}
	statuses, _ = d.ListInstallStatuses(alice)
	if len(statuses[shareID]) != 0 {
		t.Fatalf("not replaced: %+v", statuses)
	}
}

func TestListRevokedForDevice(t *testing.T) {
	d := openShareTestDB(t)
	alice, bob := seedUser(t, d, "alice"), seedUser(t, d, "bob")
	dev := seedDevice(t, d, bob)
	on := seedPublishedShare(t, d, alice, "skill", "on", 1, true)
	off := seedPublishedShare(t, d, alice, "skill", "off", 1, true)
	if err := d.SetShareFlag(off, alice, false, boolPtr(false), nil); err != nil {
		t.Fatal(err)
	}
	if err := d.ReplaceDeviceInstalls(dev, []share.InstallReport{
		{ShareID: on, Version: 1, State: "ok", Agents: []string{"claude"}},
		{ShareID: off, Version: 1, State: "ok", Agents: []string{"claude"}},
	}); err != nil {
		t.Fatal(err)
	}
	revoked, err := d.ListRevokedForDevice(dev, bob)
	if err != nil {
		t.Fatal(err)
	}
	if len(revoked) != 1 || revoked[0] != off {
		t.Fatalf("revoked = %v", revoked)
	}
}
```

**实施者注意**：`openShareTestDB`/`seedUser`/`seedDevice`/`seedPublishedShare`/`boolPtr` 若 `shares_publish_test.go` 里已有等价辅助（名字可能不同，如 `seedCatalog` 只建清单不发布），优先复用；`seedPublishedShare` 需要的是"已发布到版本 N、shared 开"的分享，若没有就照 `TestPublishFlow` 的路径（prepare→upload→publish）封装一个测试辅助放进 `shares_install_test.go`。`SetShareFlag` 的签名以 `shares.go:627` 为准（shared/visibility 都是指针参数）。测试绝不允许碰真实 HOME（本测试只用内存/临时库）。

- [ ] **Step 3: 跑测试并提交**

```bash
go test ./internal/db/ -count=1 -run 'TestCreateInstall|TestCreateUninstall|TestReplaceDeviceInstalls|TestListRevoked' -v 2>&1 | tail -8
go test ./internal/db/ -count=1   # 全包回归
git add internal/db/shares_install.go internal/db/shares_install_test.go
git commit -m "feat(db): install/uninstall jobs, version detail, device install reports, revoked derivation"
```

---

### Task 6: api 层安装面 — 建指令、指令状态、版本定义、SKILL.md 预览、归档下载、安装上报、列表徽标

**Files:**
- Create: `internal/api/share_install_handlers.go`
- Modify: `internal/api/share_handlers.go`（`handleSharesList` 附加 installs；`writeDBErr` 加 `ErrBadRequest`）
- Modify: `internal/api/server.go`（路由注册）
- Test: `internal/api/share_install_test.go`

**可见性/权限矩阵（§12 承诺的 S3 扩展，测试必须全部覆盖）**：

| 场景 | 期望 |
|---|---|
| install：对 owner 不可见的分享（他人 private、他人 shared=0） | 404（不泄露存在性） |
| install/uninstall：设备属于别人 | 404 |
| uninstall：分享已 shared=0（owner 不可见他人视角） | 仍然成功（§6） |
| GET /api/jobs/{id}：非设备所有者 | 404 |
| 版本定义 / 归档下载：不可见分享、别人的设备 token、坏 kind | 404 |
| 设备端点持 cookie | 401 |
| PUT /api/device/installs：非法 state、未知 share_id | 400 / 丢弃 |

- [ ] **Step 1: 写 `share_install_handlers.go`**

```go
// 安装侧端点（主设计 §8）。指令创建在 prot 组（cookie 或 Bearer）；归档下载
// 在 dev 组（只认 Bearer，§6）。
package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"

	"github.com/go-chi/chi/v5"

	"lumen/internal/share"
)

// maxInstallsBody 是一次安装上报的体量上限（200 条 × 每条几百字节，富余即可）。
const maxInstallsBody = 1 << 20

// handleShareInstall 建安装指令（POST /api/shares/{kind}/{id}/install）。
// body: {"deviceId": "..."}。
func (s *Server) handleShareInstall(w http.ResponseWriter, r *http.Request) {
	s.handleInstallJob(w, r, "install")
}

// handleShareUninstall 建卸载指令（POST /api/shares/{kind}/{id}/uninstall）。
func (s *Server) handleShareUninstall(w http.ResponseWriter, r *http.Request) {
	s.handleInstallJob(w, r, "uninstall")
}

func (s *Server) handleInstallJob(w http.ResponseWriter, r *http.Request, kind string) {
	user := UserFrom(r)
	shareKind := chi.URLParam(r, "kind")
	id := chi.URLParam(r, "id")
	if shareKind != share.KindSkill && shareKind != share.KindMCP {
		writeErr(w, 404, "not_found")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var in struct {
		DeviceID string `json:"deviceId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.DeviceID == "" {
		writeErr(w, 400, "bad_request")
		return
	}
	var (
		jobID   string
		version int
		err     error
	)
	if kind == "install" {
		jobID, version, err = s.DB.CreateInstallJob(user.ID, in.DeviceID, id)
	} else {
		jobID, err = s.DB.CreateUninstallJob(user.ID, in.DeviceID, id)
	}
	if err != nil {
		writeDBErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"jobId": jobID, "version": version})
}

// handleJobStatus 指令状态（GET /api/jobs/{id}）。只有设备所有者可读（§8）；
// 别人的指令 404，不泄露存在性。
func (s *Server) handleJobStatus(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	job, err := s.DB.GetJob(chi.URLParam(r, "id"))
	if err != nil {
		writeDBErr(w, err)
		return
	}
	if job.UserID != user.ID {
		writeErr(w, 404, "not_found")
		return
	}
	out := share.DeviceJobStatus{ID: job.ID, Kind: job.Kind, ShareID: job.ShareID, State: job.State}
	if job.Result != "" {
		var res share.JobResult
		if json.Unmarshal([]byte(job.Result), &res) == nil {
			out.Status, out.Detail = res.Status, res.Detail
		}
	}
	writeJSON(w, 200, out)
}

// handleShareVersion 版本定义（GET /api/shares/{kind}/{id}/versions/{v}）。
// 设备装 MCP 与网页确认框都从这里取。可见性经 GetShareRow（唯一谓词）。
func (s *Server) handleShareVersion(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id := chi.URLParam(r, "id")
	if chi.URLParam(r, "kind") != share.KindSkill && chi.URLParam(r, "kind") != share.KindMCP {
		writeErr(w, 404, "not_found")
		return
	}
	v, err := strconv.Atoi(chi.URLParam(r, "v"))
	if err != nil || v < 1 {
		writeErr(w, 404, "not_found")
		return
	}
	if _, err := s.DB.GetShareRow(user.ID, id); err != nil {
		writeDBErr(w, err)
		return
	}
	det, err := s.DB.GetShareVersionDetail(id, v)
	if err != nil {
		writeDBErr(w, err)
		return
	}
	writeJSON(w, 200, share.ShareVersion{
		Kind: det.Kind, Name: det.Name, Version: det.Version,
		ContentSHA: det.ContentSHA, ArchiveSHA: det.ArchiveSHA,
		Definition: det.Definition, Size: det.Size,
		Secrets: decodeStringArray(det.Secrets),
	})
}

// handleShareVersionPreview 是 skill 版本的 SKILL.md 正文（网页确认框用，
// 主设计 §9）。服务端从 BlobDir 的归档里抽 SKILL.md——归档在发布时已经
// 过服务端深扫，这里没有新风险面。
func (s *Server) handleShareVersionPreview(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id := chi.URLParam(r, "id")
	if chi.URLParam(r, "kind") != share.KindSkill {
		writeErr(w, 404, "not_found")
		return
	}
	v, err := strconv.Atoi(chi.URLParam(r, "v"))
	if err != nil || v < 1 {
		writeErr(w, 404, "not_found")
		return
	}
	if _, err := s.DB.GetShareRow(user.ID, id); err != nil {
		writeDBErr(w, err)
		return
	}
	det, err := s.DB.GetShareVersionDetail(id, v)
	if err != nil {
		writeDBErr(w, err)
		return
	}
	if det.ArchiveSHA == "" {
		writeErr(w, 404, "not_found")
		return
	}
	data, err := os.ReadFile(filepath.Join(s.BlobDir, "blobs", det.ArchiveSHA))
	if err != nil {
		writeErr(w, 404, "not_found") // 文件没了（不应发生）按不存在处理
		return
	}
	_, contents, err := share.InspectArchive(data)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	body, ok := contents["SKILL.md"]
	if !ok {
		writeErr(w, 404, "not_found")
		return
	}
	writeJSON(w, 200, map[string]any{"skillMd": string(body)})
}

// handleDeviceArchive 下载 skill 包（GET /api/shares/{kind}/{id}/versions/{v}/archive，
// dev 组：只认 Bearer）。上限 20MB（包在发布时就被 BuildArchive 限住，这里是
// 二道门）。blobs 表行问题（S2 验收 §8 待办 1）的裁决：**不补 blobs 行，按值
// 直接读 BlobDir/blobs/<archive_sha> 文件**——skill 包没有 media_type 语义、
// 永远是下载，不走 transcript 的可见性查询；此裁决记入验收记录。
func (s *Server) handleDeviceArchive(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.registeredDevice(w, r)
	if !ok {
		return
	}
	if chi.URLParam(r, "kind") != share.KindSkill {
		writeErr(w, 404, "not_found")
		return
	}
	v, err := strconv.Atoi(chi.URLParam(r, "v"))
	if err != nil || v < 1 {
		writeErr(w, 404, "not_found")
		return
	}
	id := chi.URLParam(r, "id")
	// 可见性：唯一谓词，以设备所有者视角
	if _, err := s.DB.GetShareRow(dev.UserID, id); err != nil {
		writeDBErr(w, err)
		return
	}
	det, err := s.DB.GetShareVersionDetail(id, v)
	if err != nil {
		writeDBErr(w, err)
		return
	}
	if det.ArchiveSHA == "" || !blobSHARe.MatchString(det.ArchiveSHA) {
		writeErr(w, 404, "not_found")
		return
	}
	f, err := os.Open(filepath.Join(s.BlobDir, "blobs", det.ArchiveSHA))
	if err != nil {
		writeErr(w, 404, "not_found")
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.Size() > share.MaxArchiveBytes {
		writeErr(w, 413, "too_large")
		return
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", "attachment")
	w.Header().Set("X-Content-SHA", det.ArchiveSHA)
	http.ServeContent(w, r, "archive.tar.gz", time.Time{}, f)
}

// handleDeviceInstalls 安装状态全量上报（PUT /api/device/installs，dev 组）。
func (s *Server) handleDeviceInstalls(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.registeredDevice(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxInstallsBody)
	var in []share.InstallReport
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, 400, "bad_request")
		return
	}
	if len(in) > 200 {
		writeErr(w, 400, "bad_request")
		return
	}
	for _, rep := range in {
		if rep.ShareID == "" || len(rep.ShareID) > 64 ||
			!share.ValidInstallState(rep.State) || rep.Version < 1 || len(rep.Detail) > 2000 {
			writeErr(w, 400, "bad_request")
			return
		}
		for _, a := range rep.Agents {
			if !slices.Contains(share.SupportedAgents, a) {
				writeErr(w, 400, "bad_request")
				return
			}
		}
	}
	if err := s.DB.ReplaceDeviceInstalls(dev.ID, in); err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// decodeStringArray 解 secrets 的 JSON 数组原文；坏 JSON 返回空数组（库值
// 全部出自我们自己的写入，这里只是防御）。
func decodeStringArray(raw string) []string {
	var out []string
	if json.Unmarshal([]byte(raw), &out) != nil || out == nil {
		return []string{}
	}
	return out
}

var _ = errors.Is // 占位：未用到时删掉
var _ = io.EOF    // 占位：未用到时删掉
```

**实施者注意**：import 以最终用到为准（`errors`/`io` 大概率不需要，删占位行）；`time`（`handleDeviceArchive` 的 `http.ServeContent` 参数）需引入。

- [ ] **Step 2: 改 `handleSharesList`（附加 installs）与 `writeDBErr`（加 400 哨兵）**

`handleSharesList` 的结尾替换为：

```go
	installs, err := s.DB.ListInstallStatuses(user.ID)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	// 徽标只需要 shares 列表里出现的条目；未出现的 key 丢弃，避免向不可见
	// 分享的名字空间泄漏任何信息
	out := map[string]any{"installs": map[string][]db.InstallStatusRow{}}
	filtered := map[string][]db.InstallStatusRow{}
	for _, row := range shares {
		if st := installs[row.ID]; len(st) > 0 {
			filtered[row.ID] = st
		}
	}
	writeJSON(w, 200, map[string]any{"shares": shares, "installs": filtered})
```

（替换原来的 `writeJSON(w, 200, map[string]any{"shares": shares})` 一行；`installs` 中间变量按实际精简。）

`writeDBErr` 加一个 case：

```go
	case errors.Is(err, db.ErrBadRequest):
		writeErr(w, 400, "bad_request")
```

`internal/db` 里加哨兵（若 Task 5 尚未加）：`var ErrBadRequest = errors.New("db: bad request")`。

- [ ] **Step 3: 路由注册（`server.go`）**

prot 组、`handleShareDetail` 之后：

```go
			prot.Post("/shares/{kind}/{id}/install", s.handleShareInstall)
			prot.Post("/shares/{kind}/{id}/uninstall", s.handleShareUninstall)
			prot.Get("/jobs/{id}", s.handleJobStatus)
			prot.Get("/shares/{kind}/{id}/versions/{v}", s.handleShareVersion)
			prot.Get("/shares/{kind}/{id}/versions/{v}/preview", s.handleShareVersionPreview)
```

dev 组（requireBearer），`handleDraftUpload` 之后：

```go
				dev.Get("/shares/{kind}/{id}/versions/{v}/archive", s.handleDeviceArchive)
				dev.Put("/device/installs", s.handleDeviceInstalls)
```

**顺序约束**：`/shares/{kind}/{id}` 这类带参路由已在 S2 存在；chi 按注册顺序匹配静态段优先，`/shares/catalog`、`/shares/drafts` 的静态注册在 S2 已位于 `{kind}` 参数段之前——新增的 `versions` 段更深（多一级），与既有 `{kind}/{id}` 不冲突，但**必须**注册在 S2 路由块内既有条目之后、保持文件内分组注释清晰。`/jobs/{id}` 与 transcript 的 `/transcripts/{id}` 无冲突。

- [ ] **Step 4: 写测试 `share_install_test.go`**

沿用 `share_api_test.go` 的服务器测试骨架（先读该文件的测试服务器搭建与注册流程，辅助名以实际为准）：

```go
package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"lumen/internal/share"
)

// 前置：alice 发布 team skill 分享（走 prepare→upload→publish 真链路，辅助在
// share_api_test.go）；bob 有注册设备 devBob。

func TestInstallJobVisibilityMatrix(t *testing.T) {
	// 1) bob 对 alice 的 team 分享建 install → 200
	// 2) alice 把 shared 关掉 → bob 再建 → 404
	// 3) bob 对 alice 的 private 分享建 install → 404
	// 4) bob 对 alice 的设备建 install → 404
	// 5) uninstall 对 shared=0 的分享仍然 200
	// 6) GET /api/jobs/{id}：bob 建的指令 alice 读 → 404；bob 读 → 200
	// 7) 持 cookie（登录会话）调 GET /api/device/jobs → 401
	// 每条断言的 HTTP 状态码，断言体参考 share_api_test.go 的现有写法
}

func TestDeviceArchiveAccess(t *testing.T) {
	// bob 的设备 token 下载 alice 的 team skill 归档 → 200，体等于发布上传的
	// archive 字节；alice 的 private 分享 → 404；kind=mcp → 404；
	// 不带 Bearer（cookie only）→ 401
}

func TestDeviceInstallsReport(t *testing.T) {
	// 合法上报 → 200，GET /api/shares 的 installs 段有对应行（含 deviceName）
	// 非法 state → 400；未知 share_id → 200 但不出现
	// 上报里含不可见分享的行 → 不出现在第三方 GET /api/shares 的 installs
}

func TestShareVersionAndPreview(t *testing.T) {
	// MCP 版本定义：Definition 能解码回 MCPSpec 且含槽引用；Secrets 列出槽名
	// skill 版本 preview：返回 SKILL.md 正文（与发布包内容一致）
	// v=0 / 坏 v → 404；不可见分享 → 404
}
```

**实施者注意**：上面四个测试给的是断言清单（每条都要落成真实断言，不允许留空壳跳过）；服务器搭建、登录、注册设备、发布分享全部复用 `share_api_test.go` 的既有辅助。cookie 调设备端点的用例：用登录返回的 `lumen_session` cookie 打 `GET /api/device/jobs`，断言 401。归档字节一致性：发布测试里上传的 archive 字节在本测试里重新走一遍 BuildArchive 或直接复用测试内变量。

- [ ] **Step 5: 跑测试并提交**

```bash
go test ./internal/api/ -count=1 2>&1 | tail -4
go vet ./... && test -z "$(gofmt -l .)"
git add internal/api/ internal/db/
git commit -m "feat(api): install/uninstall jobs, version+preview, device archive, install reports"
```

---

### Task 7: client 调用面 — 版本定义、归档下载、安装上报

**Files:**
- Create: `internal/client/install.go`
- Test: `internal/client/install_test.go`

- [ ] **Step 1: 写 `install.go`**

```go
// 设备侧的安装调用（主设计 §8）：取版本定义、下载 skill 包、全量上报安装状态。
package client

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"lumen/internal/share"
)

// GetShareVersion 取一个分享版本的完整定义（装 MCP 用；skill 用它核对
// archive_sha 与槽清单）。分享不可见时服务端 404。
func GetShareVersion(ctx context.Context, host, token, kind, shareID string, version int) (*share.ShareVersion, error) {
	var out share.ShareVersion
	path := fmt.Sprintf("/api/shares/%s/%s/versions/%d", kind, shareID, version)
	if err := doJSON(ctx, http.MethodGet, host, path, nil, token, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DownloadArchive 下载 skill 包并按期望的 sha256 校验。读端用 LimitReader 卡
// 20MB 上限 +1 字节（超出必然是服务端问题，拒绝）。
func DownloadArchive(ctx context.Context, host, token, shareID string, version int, wantSHA string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	url := fmt.Sprintf("%s/api/shares/skill/%s/versions/%d/archive", normalizeHost(host), shareID, version)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		return nil, &apiError{Status: resp.StatusCode, Code: strings.TrimSpace(string(b))}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, share.MaxArchiveBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > share.MaxArchiveBytes {
		return nil, fmt.Errorf("归档超过 %d 字节上限", share.MaxArchiveBytes)
	}
	if got := sha256Hex(data); got != wantSHA {
		return nil, fmt.Errorf("归档指纹不符：期望 %s，实际 %s", wantSHA, got)
	}
	return data, nil
}

// PutInstalls 全量上报本机安装状态（重复调用无副作用：服务端整表替换）。
func PutInstalls(ctx context.Context, host, token string, reports []share.InstallReport) error {
	if reports == nil {
		reports = []share.InstallReport{}
	}
	return doJSON(ctx, http.MethodPut, host, "/api/device/installs", reports, token, nil)
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
```

（`sha256Hex` 若 client 包里已有同名助手就复用，不重复定义。）

- [ ] **Step 2: 写测试 `install_test.go`**

沿 `share_test.go` 的测试服务器骨架（httptest 起一个桩服务端即可——这一层只测请求形状与错误通道，业务正确性在 api 层测试）：

```go
package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGetShareVersionRequest(t *testing.T) {
	var gotPath string
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		w.Write([]byte(`{"kind":"mcp","name":"demo","version":2,"contentSha":"ab","definition":"{}","secrets":["K"],"size":3}`))
	}))
	defer srv.Close()
	out, err := GetShareVersion(context.Background(), srv.URL, "tok", "mcp", "s1", 2)
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/api/shares/mcp/s1/versions/2" || gotAuth != "Bearer tok" {
		t.Fatalf("path=%s auth=%s", gotPath, gotAuth)
	}
	if out.Kind != "mcp" || out.Version != 2 || len(out.Secrets) != 1 {
		t.Fatalf("out = %+v", out)
	}
}

func TestDownloadArchiveVerifiesSHA(t *testing.T) {
	body := []byte("fake-archive-bytes")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(body)
	}))
	defer srv.Close()
	if _, err := DownloadArchive(context.Background(), srv.URL, "t", "s1", 1, "deadbeef"); err == nil {
		t.Fatal("sha mismatch must fail")
	}
	out, err := DownloadArchive(context.Background(), srv.URL, "t", "s1", 1, testSHA256Hex(body))
	if err != nil || string(out) != string(body) {
		t.Fatalf("err=%v len=%d", err, len(out))
	}
	// 服务端 403 → apiError 且 IsRejected 成立
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv2.Close()
	_, err = DownloadArchive(context.Background(), srv2.URL, "t", "s1", 1, "x")
	if _, rejected := IsRejected(err); !rejected {
		t.Fatalf("want rejected, got %v", err)
	}
}

func TestPutInstalls(t *testing.T) {
	var gotPath, gotMethod string
	var gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotMethod = r.URL.Path, r.Method
		b := make([]byte, r.ContentLength)
		r.Body.Read(b)
		gotBody = string(b)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	reports := []InstallReportShape{{ShareID: "s1", Version: 1, State: "ok", Agents: []string{"claude"}}}
	_ = reports // 见下方说明
	if err := PutInstalls(context.Background(), srv.URL, "t",
		[]share.InstallReport{{ShareID: "s1", Version: 1, State: "ok", Agents: []string{"claude"}}}); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/api/device/installs" || gotMethod != http.MethodPut {
		t.Fatalf("path=%s method=%s", gotPath, gotMethod)
	}
	if !strings.Contains(gotBody, `"shareId":"s1"`) || !strings.Contains(gotBody, `"state":"ok"`) {
		t.Fatalf("body = %s", gotBody)
	}
}
```

（`InstallReportShape` 两行是草稿残留，落地时删除；`share` 的 import 按需补。`testSHA256Hex` 用本包 `sha256Hex`。）

- [ ] **Step 3: 跑测试并提交**

```bash
go test ./internal/client/ -count=1 2>&1 | tail -4
git add internal/client/install.go internal/client/install_test.go
git commit -m "feat(client): share version fetch, verified archive download, install report"
```

---

### Task 8: 本地记账 — state.db 的 `installed` 表与 Ledger

**Files:**
- Create: `internal/library/ledger.go`
- Test: `internal/library/ledger_test.go`

**记账模型**（主设计 §7.9 + 本计划 §0 的"不存明文"裁决）：

```go
// InstallRecord 是一条本机安装记账（state.db 的 installed 表，§7.9）。
// EntrySHA 只对 MCP 有意义：lumen 写进去的条目经 MCPSpec.Canonical() 的
// sha256——"条目还是不是 lumen 写的那份"用它判断，明文值永不落盘（§7.8）。
// EntrySlots 是槽引用版的条目 JSON（值都是 {{lumen-secret:...}}），供展示与
// S4 的更新基准。Skill 记账不填这两列。
type InstallRecord struct {
	Kind       string   // skill | mcp
	ShareID    string
	Name       string
	Version    int
	ContentSHA string  // 版本的 content_sha
	Agents     []string
	LinkPaths  []string            // skill：各 agent skills 目录里的链接路径
	EntityDir  string              // skill：实体目录
	EntrySHA   string              // mcp：写入条目的 canonical sha
	EntrySlots string              // mcp：槽引用版条目 JSON
	State      string              // share.InstallStates 之一
	Detail     string              // needs_secret：缺的槽名；conflict：冲突路径
	UpdatedAt  int64
}
```

- [ ] **Step 1: 写 `ledger.go`**

```go
// 本地安装记账（主设计 §7.9）：state.db 新增 installed 表。lumen 打开自己的
// SQLite 句柄（与 watcher 的 LocalStore 同文件不同连接，WAL+busy_timeout 并发
// 安全），表结构独立 CREATE IF NOT EXISTS——互不侵入对方的迁移。
package library

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	_ "modernc.org/sqlite"

	"lumen/internal/share"
)

// Ledger 是安装记账的持久层。
type Ledger struct {
	db *sql.DB
}

// OpenLedger 打开（或创建）state.db 的记账面。
func OpenLedger(stateDBPath string) (*Ledger, error) {
	db, err := sql.Open("sqlite", stateDBPath+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS installed (
		kind        TEXT NOT NULL,
		share_id    TEXT PRIMARY KEY,
		name        TEXT NOT NULL,
		version     INTEGER NOT NULL,
		content_sha TEXT NOT NULL,
		agents      TEXT NOT NULL,
		link_paths  TEXT NOT NULL DEFAULT '[]',
		entity_dir  TEXT NOT NULL DEFAULT '',
		entry_sha   TEXT NOT NULL DEFAULT '',
		entry_slots TEXT NOT NULL DEFAULT '',
		state       TEXT NOT NULL,
		detail      TEXT NOT NULL DEFAULT '',
		updated_at  INTEGER NOT NULL
	)`); err != nil {
		db.Close()
		return nil, err
	}
	return &Ledger{db: db}, nil
}

func (l *Ledger) Close() error { return l.db.Close() }

// List 返回全部记账，按 share_id 排序。
func (l *Ledger) List() ([]InstallRecord, error) {
	rows, err := l.db.Query(`SELECT kind, share_id, name, version, content_sha, agents,
		link_paths, entity_dir, entry_sha, entry_slots, state, detail, updated_at
		FROM installed ORDER BY share_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []InstallRecord{}
	for rows.Next() {
		var r InstallRecord
		var agents, links string
		if err := rows.Scan(&r.Kind, &r.ShareID, &r.Name, &r.Version, &r.ContentSHA,
			&agents, &links, &r.EntityDir, &r.EntrySHA, &r.EntrySlots, &r.State, &r.Detail, &r.UpdatedAt); err != nil {
			return nil, err
		}
		if r.Agents, err = decodeJSONStrings(agents); err != nil {
			return nil, err
		}
		if r.LinkPaths, err = decodeJSONStrings(links); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Upsert 写或更新一条记账。
func (l *Ledger) Upsert(r InstallRecord) error {
	if !share.ValidInstallState(r.State) {
		return fmt.Errorf("ledger: 坏状态 %q", r.State)
	}
	if r.UpdatedAt == 0 {
		r.UpdatedAt = time.Now().UnixMilli()
	}
	agents, err := encodeJSONStrings(r.Agents)
	if err != nil {
		return err
	}
	links, err := encodeJSONStrings(r.LinkPaths)
	if err != nil {
		return err
	}
	_, err = l.db.Exec(`INSERT INTO installed
		(kind, share_id, name, version, content_sha, agents, link_paths, entity_dir,
		 entry_sha, entry_slots, state, detail, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(share_id) DO UPDATE SET
		  kind=excluded.kind, name=excluded.name, version=excluded.version,
		  content_sha=excluded.content_sha, agents=excluded.agents,
		  link_paths=excluded.link_paths, entity_dir=excluded.entity_dir,
		  entry_sha=excluded.entry_sha, entry_slots=excluded.entry_slots,
		  state=excluded.state, detail=excluded.detail, updated_at=excluded.updated_at`,
		r.Kind, r.ShareID, r.Name, r.Version, r.ContentSHA, agents, links, r.EntityDir,
		r.EntrySHA, r.EntrySlots, r.State, r.Detail, r.UpdatedAt)
	return err
}

// Delete 清除一条记账（卸载完成）。
func (l *Ledger) Delete(shareID string) error {
	_, err := l.db.Exec(`DELETE FROM installed WHERE share_id = ?`, shareID)
	return err
}

// Get 读一条；没有返回 (nil, nil)。
func (l *Ledger) Get(shareID string) (*InstallRecord, error) {
	rows, err := l.List()
	if err != nil {
		return nil, err
	}
	for i := range rows {
		if rows[i].ShareID == shareID {
			return &rows[i], nil
		}
	}
	return nil, nil
}

func encodeJSONStrings(v []string) (string, error) {
	if v == nil {
		v = []string{}
	}
	b, err := json.Marshal(v)
	return string(b), err
}

func decodeJSONStrings(raw string) ([]string, error) {
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []string{}
	}
	return out, nil
}

var _ = errors.New // 占位：未用到时删掉
```

（import 以最终用到为准：`errors` 若无用删；补 `encoding/json`。）

- [ ] **Step 2: 写测试 `ledger_test.go`**

```go
package library

import (
	"path/filepath"
	"testing"

	"lumen/internal/share"
)

func TestLedgerRoundTrip(t *testing.T) {
	l, err := OpenLedger(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	rec := InstallRecord{Kind: "skill", ShareID: "s1", Name: "demo", Version: 2,
		ContentSHA: "ab", Agents: []string{"claude", "codex"},
		LinkPaths: []string{"/a/claude/skills/demo"}, EntityDir: "/lib/skills/s1/2",
		State: "ok"}
	if err := l.Upsert(rec); err != nil {
		t.Fatal(err)
	}
	got, err := l.Get("s1")
	if err != nil || got == nil || got.Version != 2 || len(got.Agents) != 2 {
		t.Fatalf("got = %+v err=%v", got, err)
	}
	// 更新走同一行
	rec.Version = 3
	rec.State = "needs_secret"
	rec.Detail = "DEMO_API_KEY"
	if err := l.Upsert(rec); err != nil {
		t.Fatal(err)
	}
	got, _ = l.Get("s1")
	if got.Version != 3 || got.State != "needs_secret" {
		t.Fatalf("after update = %+v", got)
	}
	// 全列表与删除
	rec2 := InstallRecord{Kind: "mcp", ShareID: "s2", Name: "m", Version: 1,
		ContentSHA: "cd", Agents: []string{"claude"}, EntrySHA: "ee",
		State: "ok"}
	if err := l.Upsert(rec2); err != nil {
		t.Fatal(err)
	}
	all, err := l.List()
	if err != nil || len(all) != 2 {
		t.Fatalf("all = %d err=%v", len(all), err)
	}
	if err := l.Delete("s1"); err != nil {
		t.Fatal(err)
	}
	all, _ = l.List()
	if len(all) != 1 || all[0].ShareID != "s2" {
		t.Fatalf("after delete = %+v", all)
	}
	// 坏状态拒绝
	if err := l.Upsert(InstallRecord{ShareID: "x", State: "okk"}); err == nil {
		t.Fatal("bad state accepted")
	}
}
```

- [ ] **Step 3: 跑测试并提交**

```bash
go test ./internal/library/ -count=1 2>&1 | tail -3
git add internal/library/ledger.go internal/library/ledger_test.go
git commit -m "feat(library): local install ledger in state.db"
```

---

### Task 9: library 安装执行 — installSkill / installMCP（§7.6 全步骤）

**Files:**
- Modify: `internal/library/library.go`（`Config` 加 `LibraryDir`、`Ledger`；`Syncer` 透传）
- Create: `internal/library/install.go`
- Test: `internal/library/install_test.go`

**前置变更（library.go）**：

```go
type Config struct {
	ServerURL  string
	Token      string
	Agents     agentcfg.Config
	Quiet      bool
	LibraryDir string // <stateDir>/library：skill 实体、tmp、backup 的根（§15#8）
	Ledger     *Ledger // 本地安装记账；nil 时不执行 install/uninstall（只打日志跳过）
}
```

`Tick` 的指令分发本任务只接 install（uninstall 在 Task 10）：

```go
	for _, job := range pulled.Jobs {
		switch {
		case job.Kind == "prepare":
			status, detail, err := s.runPrepare(ctx, job, s.cfg.Agents)
			// ……（S2 既有代码原样保留）
		case job.Kind == "install":
			if s.cfg.Ledger == nil {
				s.infof("job %s kind=install 需要更新的客户端，跳过", job.ID)
				continue
			}
			status, detail, err := s.runInstall(ctx, job)
			if err != nil { s.errorf("install %s（%s）: %v", job.ID, job.ShareID, err); continue }
			if err := client.PostJobResult(ctx, s.cfg.ServerURL, s.cfg.Token, job.ID,
				share.JobResult{Status: status, Detail: detail}); err != nil {
				s.errorf("job result %s: %v", job.ID, err); continue
			}
			s.infof("install %s → %s", job.ShareID, status)
		default:
			s.infof("job %s kind=%s 需要更新的客户端，跳过", job.ID, job.Kind)
		}
	}
```

- [ ] **Step 1: 写 `install.go`**

```go
// install 指令的执行（主设计 §7.6）。五步（skill）/四步（MCP），全有或全无；
// 需要重试的失败分两类回报：判定性的终态（conflict/unsupported/needs_secret/
// failed），环境级（网络、IO、ErrHeld）不回报，下一轮重来。
package library

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"lumen/internal/agentcfg"
	"lumen/internal/client"
	"lumen/internal/configedit"
	"lumen/internal/share"
)

// runInstall 执行一条 install 指令。返回（结果状态, 明细, 环境级错误）。
func (s *Syncer) runInstall(ctx context.Context, job share.Job) (string, string, error) {
	if job.Kind != "install" {
		return "", "", fmt.Errorf("runInstall got job kind %q", job.Kind)
	}
	if job.Version < 1 {
		return "failed", "指令缺少版本号", nil
	}
	// §7.6 前置：指令不带内容，安装时再取定义；分享已不可见 → 404 → 这条
	// 指令已不可能完成，终态 failed（重放也不会变好）
	ver, err := client.GetShareVersion(ctx, s.cfg.ServerURL, s.cfg.Token,
		s.kindOf(job), job.ShareID, job.Version)
	if err != nil {
		if st, rejected := client.IsRejected(err); rejected && st == http.StatusNotFound {
			return "failed", "分享已不可见，无法安装", nil
		}
		return "", "", err
	}
	// 先记账兜底：这条分享此前有没有装过（重放/升级判定都要它）
	old, err := s.cfg.Ledger.Get(job.ShareID)
	if err != nil {
		return "", "", err
	}
	if ver.Kind == share.KindSkill {
		return s.installSkill(job, ver, old)
	}
	return s.installMCP(job, ver, old)
}

func (s *Syncer) kindOf(job share.Job) string {
	// 指令不带 kind；先按 skill 取，404 时再按 mcp 取一次——两个 kind 的
	// 分享 id 空间互斥，多一次请求只发生在错误路径。
	return share.KindSkill
}
```

**实施者注意**：`kindOf` 的"猜一个再兜底"不优雅且 404 语义被占用（分享不可见与 kind 不符都 404）。**正确做法**：`share.Job` 加 `TargetKind` 已有（prepare 用）——install 指令在服务端创建时也填 `TargetKind`（分享行必有 kind，`handleInstallJob` 里从 `GetShareRow`/`CreateInstallJob` 带出），wire 已就绪（`Job.TargetKind` S2 已定义）。因此：`handleInstallJob` 创建指令时把 kind 写进 jobs——jobs 表没有 kind_of_share 列，**放进 `Job.TargetKind` 的响应映射**（`handleDeviceJobs` 对 install 指令同样 JOIN shares 取 kind 填 TargetKind；`ListPendingJobs` 补一列 `ShareKind`）。客户端 `runInstall` 用 `job.TargetKind` 分流；空值 → failed 终态（同 prepare 的处理）。**把这条记入计划修订记录**：`ListPendingJobs` 的 JOIN 分支补 `COALESCE(s.kind,'') AS share_kind`，`JobRow.ShareKind` 新列，`handleDeviceJobs` 填 `TargetKind`。下面代码按此写。

```go
// installSkill 实现 §7.6 的 skill 五步。
func (s *Syncer) installSkill(job share.Job, ver *share.ShareVersion, old *InstallRecord) (string, string, error) {
	detected := s.cfg.Agents.Detected()
	if len(detected) == 0 {
		return "unsupported", "设备上没有受支持的 agent", nil
	}
	// 步骤 1：下载并校验 sha256（DownloadArchive 内置校验与 20MB 上限）
	if ver.ArchiveSHA == "" {
		return "failed", "skill 版本缺少归档", nil
	}
	data, err := client.DownloadArchive(ctx, s.cfg.ServerURL, s.cfg.Token,
		job.ShareID, job.Version, ver.ArchiveSHA)
	if err != nil {
		if _, rejected := client.IsRejected(err); rejected {
			return "failed", fmt.Sprintf("服务端拒绝（下载）：%v", err), nil
		}
		return "", "", err
	}
	// 步骤 2：解包到 tmp（InspectArchive 已拒绝绝对路径/../链接/超限/重复）
	_, contents, err := share.InspectArchive(data)
	if err != nil {
		return "failed", fmt.Sprintf("归档不合规：%v", err), nil
	}
	tmpDir := filepath.Join(s.cfg.LibraryDir, "tmp", "install-"+job.ID)
	os.RemoveAll(tmpDir) // 重放残留
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		return "", "", err
	}
	defer os.RemoveAll(tmpDir)
	for rel, body := range contents {
		p := filepath.Join(tmpDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return "", "", err
		}
		if err := os.WriteFile(p, body, 0o644); err != nil {
			return "", "", err
		}
	}
	// 步骤 3：冲突检查（先全量检查，再落盘）
	if conflicts, err := s.cfg.Agents.SkillConflicts(detected, ver.Name, s.cfg.LibraryDir); err != nil {
		return "", "", err
	} else if len(conflicts) > 0 {
		return "conflict", "同名条目不是 lumen 装的：" + strings.Join(conflicts, "; "), nil
	}
	// 幂等：同版本同内容已装且链接完好 → 直接成功
	if old != nil && old.Version == ver.Version && old.ContentSHA == ver.ContentSHA &&
		old.State == "ok" && s.skillIntact(*old, detected, ver.Name) {
		return "ok", "", nil
	}
	// 步骤 4：实体入库 + 各 agent 建链接
	entity := filepath.Join(s.cfg.LibraryDir, "skills", job.ShareID, fmt.Sprint(ver.Version))
	os.RemoveAll(entity) // 同版本重装：实体是 lumen 自己的（library 内），§10.1 允许
	if err := os.Rename(tmpDir, entity); err != nil {
		return "", "", err
	}
	var created []string // 本轮建出的链接，失败回滚用
	for _, a := range detected {
		if err := agentcfg.LinkSkill(s.cfg.Agents.SkillsDir(a), ver.Name, entity, s.cfg.LibraryDir); err != nil {
			if errors.Is(err, agentcfg.ErrConflict) {
				// 检查与落盘之间出现了新的同名内容：回滚已建链接与实体
				for _, p := range created {
					os.Remove(p)
				}
				os.RemoveAll(entity)
				return "conflict", "落盘时发现同名条目：" + err.Error(), nil
			}
			for _, p := range created {
				os.Remove(p)
			}
			os.RemoveAll(entity)
			return "", "", err // IO 类：环境级
		}
		created = append(created, filepath.Join(s.cfg.Agents.SkillsDir(a), ver.Name))
	}
	// 旧版本实体清理（library 内的递归删除，§10.1 允许）
	shareRoot := filepath.Join(s.cfg.LibraryDir, "skills", job.ShareID)
	entries, _ := os.ReadDir(shareRoot)
	for _, e := range entries {
		if e.Name() != fmt.Sprint(ver.Version) {
			os.RemoveAll(filepath.Join(shareRoot, e.Name()))
		}
	}
	// 步骤 5：记账
	linkPaths := make([]string, 0, len(detected))
	for _, a := range detected {
		linkPaths = append(linkPaths, filepath.Join(s.cfg.Agents.SkillsDir(a), ver.Name))
	}
	sort.Strings(linkPaths)
	if err := s.cfg.Ledger.Upsert(InstallRecord{
		Kind: share.KindSkill, ShareID: job.ShareID, Name: ver.Name,
		Version: ver.Version, ContentSHA: ver.ContentSHA,
		Agents: detected, LinkPaths: linkPaths, EntityDir: entity, State: "ok",
	}); err != nil {
		return "", "", err
	}
	return "ok", "", nil
}

// skillIntact 校验记账里的链接与实体都还在（幂等判定的"链接完好"）。
func (s *Syncer) skillIntact(rec InstallRecord, detected []string, name string) bool {
	if fi, err := os.Stat(rec.EntityDir); err != nil || !fi.IsDir() {
		return false
	}
	want := map[string]bool{}
	for _, a := range detected {
		want[filepath.Join(s.cfg.Agents.SkillsDir(a), name)] = true
	}
	for _, p := range rec.LinkPaths {
		if !want[p] && !agentcfg.IsOurSkillLink(p, s.cfg.LibraryDir) {
			return false
		}
		if _, err := os.Lstat(p); err != nil {
			return false
		}
	}
	return true
}
```

**实施者注意**：`installSkill` 里用了 `ctx` 但签名没带——统一签名 `func (s *Syncer) installSkill(ctx context.Context, job share.Job, ...)`，`installMCP` 同；`http.StatusNotFound` 需要引入 `net/http`。`skillIntact` 的 want 判定写得保守（检测到的 agent 集可能比记账时少），语义：记账的链接只要各自"仍是我们的链接且存在"即可——落地时按这个语义简化（不要要求路径完全匹配本轮 detected）。

```go
// installMCP 实现 §7.6 的 MCP 四步。
func (s *Syncer) installMCP(ctx context.Context, job share.Job, ver *share.ShareVersion, old *InstallRecord) (string, string, error) {
	var spec share.MCPSpec
	if err := json.Unmarshal([]byte(ver.Definition), &spec); err != nil {
		return "failed", "定义不是合法的 MCP JSON", nil
	}
	spec.Name = ver.Name
	detected := s.cfg.Agents.Detected()
	if len(detected) == 0 {
		return "unsupported", "设备上没有受支持的 agent", nil
	}
	// 按 transport 分流目标：sse 只有 Claude 支持（§7.6 能力差异）
	var targets []string
	var skipped []string
	for _, a := range detected {
		if spec.Transport == share.TransportSSE && !agentcfg.SupportsSSE(a) {
			skipped = append(skipped, a)
			continue
		}
		targets = append(targets, a)
	}
	if len(targets) == 0 {
		return "unsupported", "本机的 agent 都不支持 " + spec.Transport + " 传输", nil
	}
	// 步骤 1：解析槽。任一缺失 → needs_secret，不写任何配置（§7.6/§7.8）。
	missing := []string{}
	values := map[string]string{}
	for _, slot := range ver.Secrets {
		v, err := client.LoadSecret(job.ShareID, slot)
		if err != nil {
			return "", "", err
		}
		if v == "" {
			missing = append(missing, slot)
			continue
		}
		values[slot] = v
	}
	resolved := spec
	if len(missing) > 0 {
		sort.Strings(missing)
		rec := InstallRecord{Kind: share.KindMCP, ShareID: job.ShareID, Name: ver.Name,
			Version: ver.Version, ContentSHA: ver.ContentSHA, Agents: []string{},
			EntrySlots: ver.Definition, State: "needs_secret", Detail: strings.Join(missing, ",")}
		if old != nil && old.EntrySHA != "" {
			// 旧版已装好：缺密钥的是新版本——记账保留旧版条目信息，状态留给
			// 重试链路更新（简单化：直接记新版本 needs_secret，旧配置仍在）
			rec.EntrySHA = old.EntrySHA
		}
		if err := s.cfg.Ledger.Upsert(rec); err != nil {
			return "", "", err
		}
		return "needs_secret", "缺少密钥槽：" + strings.Join(missing, ", ") +
			"（lumen secret set " + ver.Name + " <槽名>）", nil
	}
	for slot, v := range values {
		ref := share.SecretRef(slot)
		for i, a := range resolved.Args {
			resolved.Args[i] = strings.ReplaceAll(a, ref, v)
		}
		for k, ev := range resolved.Env {
			resolved.Env[k] = strings.ReplaceAll(ev, ref, v)
		}
		for k, hv := range resolved.Headers {
			resolved.Headers[k] = strings.ReplaceAll(hv, ref, v)
		}
		resolved.URL = strings.ReplaceAll(resolved.URL, ref, v)
	}
	entrySHA := specSHA(resolved)
	// 步骤 2：冲突检查，全有或全无
	var conflicts []string
	for _, a := range targets {
		current, err := s.cfg.Agents.ReadMCP(a)
		if err != nil {
			return "", "", fmt.Errorf("读 %s 配置失败: %w", a, err)
		}
		for _, e := range current {
			if e.Name != ver.Name {
				continue
			}
			if specSHA(e) == entrySHA || specSHA(e) == specSHA(spec) {
				continue // 已是目标内容（幂等）或槽引用版（本机就是来源）
			}
			if old != nil && old.EntrySHA != "" && specSHA(e) == old.EntrySHA {
				continue // lumen 上一版装的：允许覆盖（升级路径）
			}
			conflicts = append(conflicts, a+"/"+ver.Name)
		}
	}
	if len(conflicts) > 0 {
		return "conflict", "同名条目不是 lumen 装的：" + strings.Join(conflicts, "; "), nil
	}
	// 步骤 3：写入——每个 agent 一步，三件保障在 agentcfg.WriteMCP 里；
	// 多文件用 Atomically 同写同败（§10.2）
	paths := make([]string, 0, len(targets))
	if s.cfg.Agents.ClaudeJSON != "" && slices.Contains(targets, share.AgentClaude) {
		paths = append(paths, s.cfg.Agents.ClaudeJSON)
	}
	if slices.Contains(targets, share.AgentCodex) {
		paths = append(paths, filepath.Join(s.cfg.Agents.CodexDir, "config.toml"))
	}
	var written []string
	werr := configedit.Atomically(func() error {
		for _, a := range targets {
			if err := agentcfg.WriteMCP(s.cfg.Agents, a, ver.Name, resolved,
				filepath.Join(s.cfg.LibraryDir, "backup")); err != nil {
				return err
			}
			written = append(written, a)
		}
		return nil
	}, paths...)
	if werr != nil {
		if errors.Is(werr, configedit.ErrHeld) {
			return "", "", werr // Claude 正在保存：环境级，下一轮重试
		}
		return "", "", werr
	}
	// 步骤 4：记账（记 lumen 写进去的那份：sha + 槽引用版条目，不存明文值）
	if err := s.cfg.Ledger.Upsert(InstallRecord{
		Kind: share.KindMCP, ShareID: job.ShareID, Name: ver.Name,
		Version: ver.Version, ContentSHA: ver.ContentSHA, Agents: written,
		EntrySHA: entrySHA, EntrySlots: ver.Definition, State: "ok",
	}); err != nil {
		return "", "", err
	}
	detail := ""
	if len(skipped) > 0 {
		detail = "；跳过 " + strings.Join(skipped, ",") + "（不支持该传输）"
	}
	return "ok", "装到 " + strings.Join(written, ", ") + detail, nil
}

// specSHA 是条目的 canonical sha（记账比对基准）。
func specSHA(s share.MCPSpec) string {
	b, err := s.Canonical()
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
```

**实施者注意**：(1) `slices` 需要 import。(2) 幂等分支 `specSHA(e) == specSHA(spec)`：本机是来源设备时，`ReadMCP` 读回的是真实值版本，而 `spec`（定义）是槽引用版——两者 sha 不可能相等，此分支实际只对"无槽 MCP 且内容一致"成立，保留作为幂等短路。(3) `installMCP` 的 `values` map 迭代顺序不影响结果（ReplaceAll 互不重叠）。(4) `handleDeviceJobs`/`ListPendingJobs` 的 `ShareKind` 变更（上面修订记录）属于 Task 5/6 的返工点，实施 Task 9 时先补那两处（带测试），再落本任务。

- [ ] **Step 2: 写测试 `install_test.go`**

桩服务端提供 `/api/shares/{kind}/{id}/versions/{v}` 与 `.../archive` 两个端点（`httptest`），skill 归档用 `share.BuildArchive` 现做：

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
	"testing"

	"lumen/internal/agentcfg"
	"lumen/internal/client"
	"lumen/internal/share"
)

type installFixture struct {
	srv    *httptest.Server
	syncer *Syncer
	agents agentcfg.Config
	libDir string
	ledger *Ledger
}

// newInstallFixture 起桩服务端 + 临时 agent 目录 + 临时 library 目录。
// version/archive 的内容由各测试自己注册进 mux。
func newInstallFixture(t *testing.T, mux *http.ServeMux) *installFixture {
	t.Helper()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	home := t.TempDir()
	agents := agentcfg.Config{
		ClaudeDir:  filepath.Join(home, "claude"),
		ClaudeJSON: filepath.Join(home, "claude.json"),
		CodexDir:   filepath.Join(home, "codex"),
		AgentsDir:  filepath.Join(home, "agents", "skills"),
	}
	libDir := filepath.Join(t.TempDir(), "library")
	ledger, err := OpenLedger(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ledger.Close() })
	s := New(Config{ServerURL: srv.URL, Token: "t", Agents: agents,
		LibraryDir: libDir, Ledger: ledger, Quiet: true})
	return &installFixture{srv, s, agents, libDir, ledger}
}

func serveSkillVersion(mux *http.ServeMux, id string, ver int, archive []byte, slots []string) {
	def := map[string]any{"name": "demo", "files": []any{}}
	d, _ := json.Marshal(def)
	mux.HandleFunc("/api/shares/skill/"+id+"/versions/"+fmt.Sprint(ver), func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(share.ShareVersion{Kind: "skill", Name: "demo",
			Version: ver, ContentSHA: "c", ArchiveSHA: testSHA(archive),
			Definition: string(d), Secrets: slots, Size: int64(len(archive))})
	})
	mux.HandleFunc("/api/shares/skill/"+id+"/versions/"+fmt.Sprint(ver)+"/archive", func(w http.ResponseWriter, r *http.Request) {
		w.Write(archive)
	})
}

func testSHA(b []byte) string { sum := sha256.Sum256(b); return hex.EncodeToString(sum[:]) }
```

断言清单（每条落成真实测试）：

1. `TestInstallSkillHappyPath`：装上后——实体目录存在且文件齐全；claude 与 codex 的 skills 目录各有 `demo` 链接（`ListSkillDirs` 认得）；ledger 一条 ok；重复执行（重放）→ 仍 ok 且不产生第二条记账、文件不重复。
2. `TestInstallSkillConflict`：claude skills 目录预置同名普通目录 → conflict，明细含路径；**断言预置目录内容原封未动**（§10.1/§10.2）。
3. `TestInstallSkillRollsBackOnLinkFailure`：构造 codex skills 目录只读（`os.Chmod(dir, 0o500)`；测试后还原 0o700）→ 环境级错误（不回报，runInstall 返回 err），claude 的链接已被回滚删除、实体已删除；tmp 目录已清理。
4. `TestInstallMCPSlots`：版本定义带 `{{lumen-secret:DEMO_K}}` 的 env 与 Secrets=["DEMO_K"]——keyring 未录 → needs_secret（明细含槽名与 `lumen secret set` 提示），**断言 claude.json 与 config.toml 都没有出现**，ledger 记 needs_secret；`client.SaveSecret`（MemoryStore 不可注入时用 `t.Setenv("LUMEN_SECRET_DEMO_K", ...)` 走环境变量兜底）后重跑 → ok，配置里 env 值是明文 `v1`，ledger 的 EntrySlots 里仍是槽引用、EntrySHA 非空。
5. `TestInstallMCPConflict`：config.toml 预置同名条目（不同 command）→ conflict，原条目字节未动。
6. `TestInstallMCPSSEOnlyForClaude`：spec.Transport=sse、两 agent 都检测到 → 装到 claude、明细注明跳过 codex；只有 codex 时 → unsupported。
7. `TestInstallSkillUnsupportedNoAgents`：claude/codex 目录都不存在 → unsupported。
8. `TestInstallSkillVisibleGone`：版本端点 404（`IsRejected`）→ failed 终态，明细"分享已不可见"。

- [ ] **Step 3: 跑测试并提交**

```bash
go test ./internal/library/ -count=1 2>&1 | tail -4
git add internal/library/ internal/api/ internal/db/   # 含 ShareKind 返工点
git commit -m "feat(library): install execution — skill unpack/link, MCP slot resolve and guarded write"
```

---

### Task 10: library 卸载/撤回/密钥重试/安装上报 + Tick 集成

**Files:**
- Create: `internal/library/uninstall.go`
- Create: `internal/library/report.go`
- Modify: `internal/library/library.go`（Tick 分发 uninstall、重试、上报三步）
- Test: `internal/library/uninstall_test.go`
- Test: `internal/library/report_test.go`

**语义锚点（§7.7）**：skill 卸载——只删链接（`RemoveSkillLink`），实体没被改过就删（`os.RemoveAll`，在 `library/` 内），改过移 backup；链接被换指向则不动并报告。MCP 卸载——当前条目 sha 与记账 `EntrySHA` 一致才删；不一致保留 + 清记账 + 报告"条目已被修改，保留未删"。撤回——`revoked` 只把记账标 `source_revoked`，不删任何东西。§7.1 第 2 步——每轮 tick 重试"槽已录齐"的 needs_secret 安装（重新取定义，分享不可见就不装）。

- [ ] **Step 1: 写 `uninstall.go`**

```go
// uninstall 指令与本地卸载（主设计 §7.7）。只动自己的：链接只 os.Remove；
// 实体的递归删除只发生在 library/ 之内。
package library

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"lumen/internal/agentcfg"
	"lumen/internal/client"
	"lumen/internal/share"
)

// runUninstall 执行一条 uninstall 指令。
func (s *Syncer) runUninstall(ctx context.Context, job share.Job) (string, string, error) {
	rec, err := s.cfg.Ledger.Get(job.ShareID)
	if err != nil {
		return "", "", err
	}
	if rec == nil {
		// §7.5：目标已不存在，直接成功（幂等重放）
		return "ok", "", nil
	}
	detail, err := s.uninstallRecord(ctx, *rec, false)
	if err != nil {
		return "", "", err
	}
	return "ok", detail, nil
}

// uninstallRecord 执行卸载并清记账。localOnly=true 时是 CLI 的本地卸载
// （§7.7：不联网；记账照清，服务端状态由 watcher 下一轮上报收敛）。
// 返回给用户看的报告明细。
func (s *Syncer) uninstallRecord(ctx context.Context, rec InstallRecord, localOnly bool) (string, error) {
	var report []string
	switch rec.Kind {
	case share.KindSkill:
		// 1) 删链接：换指向的不动，报告出来
		for _, p := range rec.LinkPaths {
			removed, repointed, err := agentcfg.RemoveSkillLink(p, s.cfg.LibraryDir)
			if err != nil {
				return "", err
			}
			if repointed {
				report = append(report, p+" 已被换指向，未删除")
			} else if removed {
				report = append(report, "已删链接 "+p)
			}
		}
		// 2) 实体：没被改过就删；改过移 backup
		if rec.EntityDir != "" {
			removed, err := s.removeEntityIfUntouched(rec)
			if err != nil {
				return "", err
			}
			if removed {
				report = append(report, "已删实体 "+rec.EntityDir)
			} else {
				report = append(report, "实体已被修改，移到 backup")
			}
		}
	case share.KindMCP:
		for _, a := range rec.Agents {
			current, err := s.cfg.Agents.ReadMCP(a)
			if err != nil {
				return "", fmt.Errorf("读 %s 配置失败: %w", a, err)
			}
			var cur *share.MCPSpec
			for i := range current {
				if current[i].Name == rec.Name {
					cur = &current[i]
					break
				}
			}
			if cur == nil {
				continue // 条目已经没了：直接算卸载成功（§7.5 幂等）
			}
			if specSHA(*cur) != rec.EntrySHA {
				// 用户改过：保留，只清记账
				report = append(report, a + " 的条目已被修改，保留未删")
				continue
			}
			changed, err := agentcfg.DeleteMCP(s.cfg.Agents, a, rec.Name,
				filepath.Join(s.cfg.LibraryDir, "backup"))
			if err != nil {
				return "", err
			}
			if changed {
				report = append(report, "已从 "+a+" 删除")
			}
		}
	default:
		return "", fmt.Errorf("uninstall: 未知类型 %q", rec.Kind)
	}
	if err := s.cfg.Ledger.Delete(rec.ShareID); err != nil {
		return "", err
	}
	if len(report) == 0 {
		return "没有可卸载的内容", nil
	}
	return strings.Join(report, "；"), nil
}

// removeEntityIfUntouched 实体没被改过 → 删除返回 true；改过 → 移进
// backup/<时间戳>/ 返回 false。改动判定：按扫描同源的 manifest 重算内容
// 指纹与记账 content_sha 比对（目录里没有 SKILL.md 之类根本性变化时指纹必变）。
func (s *Syncer) removeEntityIfUntouched(rec InstallRecord) (bool, error) {
	manifest, found, err := scanSkill(rec.EntityDir)
	if err != nil || !found {
		// 目录损坏/缺失：无法比对 → 保守移到 backup（存在才移）
		if _, statErr := os.Stat(rec.EntityDir); statErr == nil {
			return false, s.setAsideEntity(rec)
		}
		return true, nil // 已经不在了：按卸载成功
	}
	if manifest.ContentSHA() != rec.ContentSHA {
		return false, s.setAsideEntity(rec)
	}
	if err := os.RemoveAll(rec.EntityDir); err != nil {
		return false, err
	}
	return true, nil
}

// setAsideEntity 把（被改过的）实体移进 backup/<unixmilli>/<shareID>/。
// 目标已存在时加序号后缀，绝不覆盖用户的东西（magpie 的 setAside 语义）。
func (s *Syncer) setAsideEntity(rec InstallRecord) error {
	dir := filepath.Join(s.cfg.LibraryDir, "backup", fmt.Sprint(time.Now().UnixMilli()), rec.ShareID)
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	dst := dir
	for i := 2; ; i++ {
		if _, err := os.Stat(dst); os.IsNotExist(err) {
			break
		}
		dst = dir + fmt.Sprintf("-%d", i)
	}
	return os.Rename(rec.EntityDir, dst)
}
```

（import 补 `time`。）

- [ ] **Step 2: 写 `report.go`（撤回、重试、全量上报）**

```go
// 撤回处理、缺密钥重试与安装状态全量上报（§7.5 revoked、§7.1 第 2 步、§8）。
package library

import (
	"context"
	"strings"

	"lumen/internal/client"
	"lumen/internal/share"
)

// handleRevoked 本机已装、但已不可见的分享：只把记账标 source_revoked，
// 不删任何东西（§7.7 撤回）。已装且记账缺失的（历史遗留）跳过。
func (s *Syncer) handleRevoked(ctx context.Context, revoked []share.ShareRef) {
	for _, ref := range revoked {
		rec, err := s.cfg.Ledger.Get(ref.ShareID)
		if err != nil || rec == nil {
			continue
		}
		if rec.State == "source_revoked" {
			continue
		}
		rec.State = "source_revoked"
		rec.Detail = ""
		if err := s.cfg.Ledger.Upsert(*rec); err != nil {
			s.errorf("标记撤回 %s: %v", ref.ShareID, err)
		} else {
			s.infof("分享 %s 已撤回，本机内容保留", rec.Name)
		}
	}
}

// retryNeedsSecret 重试槽已录齐的 needs_secret 安装（§7.1 第 2 步）：重新向
// 服务端取该版本的定义，分享已不可见就不装（§7.8）。
func (s *Syncer) retryNeedsSecret(ctx context.Context) {
	recs, err := s.cfg.Ledger.List()
	if err != nil {
		s.errorf("list installs: %v", err)
		return
	}
	for _, rec := range recs {
		if rec.Kind != share.KindMCP || rec.State != "needs_secret" {
			continue
		}
		ver, err := client.GetShareVersion(ctx, s.cfg.ServerURL, s.cfg.Token,
			share.KindMCP, rec.ShareID, rec.Version)
		if err != nil {
			if _, rejected := client.IsRejected(err); rejected {
				// 不可见：标撤回语义保留记账
				rec.State = "source_revoked"
				_ = s.cfg.Ledger.Upsert(rec)
				continue
			}
			s.errorf("retry %s: 取定义失败: %v", rec.Name, err)
			continue
		}
		// 缺的槽录齐了吗（Detail 存的是逗号分隔槽名）
		var missing []string
		for _, slot := range strings.Split(rec.Detail, ",") {
			slot = strings.TrimSpace(slot)
			if slot == "" {
				continue
			}
			v, err := client.LoadSecret(rec.ShareID, slot)
			if err != nil || v == "" {
				missing = append(missing, slot)
			}
		}
		if len(missing) > 0 {
			continue // 还没录齐：保持 needs_secret，下轮再看
		}
		job := share.Job{Kind: "install", ShareID: rec.ShareID, Version: rec.Version,
			TargetKind: share.KindMCP}
		status, detail, err := s.runInstall(ctx, job)
		if err != nil {
			continue // 环境级：下轮重试
		}
		s.infof("重试安装 %s → %s（%s）", rec.Name, status, detail)
	}
}

// reportInstalls 从记账生成全量安装状态上报（§8：PUT /api/device/installs，
// 整表替换）。上报前做一次轻量核对，让服务端看到的是本机当前真状态：
// skill——实体与链接还在则记账状态有效，实体丢则 missing；mcp——条目 sha
// 与记账一致则 ok，不一致 modified。
func (s *Syncer) reportInstalls(ctx context.Context) {
	recs, err := s.cfg.Ledger.List()
	if err != nil {
		s.errorf("list installs: %v", err)
		return
	}
	reports := make([]share.InstallReport, 0, len(recs))
	for _, rec := range recs {
		state := rec.State
		if state == "source_revoked" || state == "conflict" {
			// 这两态由指令链路写入并保持；conflict 只保留最近一条
		} else {
			state = s.currentInstallState(rec)
		}
		reports = append(reports, share.InstallReport{
			ShareID: rec.ShareID, Version: rec.Version, State: state,
			Agents: rec.Agents, Detail: rec.Detail,
		})
	}
	if err := client.PutInstalls(ctx, s.cfg.ServerURL, s.cfg.Token, reports); err != nil {
		s.errorf("put installs: %v", err)
	}
}

// currentInstallState 核对本机现状。
func (s *Syncer) currentInstallState(rec InstallRecord) string {
	switch rec.Kind {
	case share.KindSkill:
		if _, err := os.Stat(rec.EntityDir); err != nil {
			return "missing"
		}
		for _, p := range rec.LinkPaths {
			if _, err := os.Lstat(p); err != nil {
				return "missing"
			}
		}
		manifest, found, err := scanSkill(rec.EntityDir)
		if err != nil || !found || manifest.ContentSHA() != rec.ContentSHA {
			return "modified"
		}
		return "ok"
	case share.KindMCP:
		for _, a := range rec.Agents {
			current, err := s.cfg.Agents.ReadMCP(a)
			if err != nil {
				return rec.State // 读不了：保持上次状态
			}
			found := false
			for _, e := range current {
				if e.Name == rec.Name {
					found = true
					if specSHA(e) != rec.EntrySHA {
						return "modified"
					}
				}
			}
			if !found {
				return "missing"
			}
		}
		return "ok"
	}
	return rec.State
}
```

（import 补 `os`。）

- [ ] **Step 3: Tick 集成（`library.go`）**

指令循环的 switch 加 uninstall 分支（Task 9 的骨架已留 default）；清单上报步骤之后追加三步：

```go
	// §7.1 第 2 步：重试槽已录齐的安装
	if s.cfg.Ledger != nil {
		s.handleRevoked(ctx, pulled.Revoked)
		s.retryNeedsSecret(ctx)
		s.reportInstalls(ctx)
	}
```

（放在 `PutCatalog` 成功路径之后；`PutCatalog` 失败的 return 提前退出本轮——撤回/重试/上报依赖设备登记有效，放在它之后语义正确。）

- [ ] **Step 4: 写测试**

`uninstall_test.go` 断言清单：

1. `TestUninstallSkill`：装上（复用 Task 9 fixture）→ runUninstall → 链接没了、实体没了、记账没了；再执行一次（重放）→ ok。
2. `TestUninstallSkillModifiedEntity`：实体里加一个文件 → 卸载 → 实体出现在 `library/backup/` 下，原位置没了。
3. `TestUninstallSkillRepointedLink`：手工把链接换成指向别的目录 → 卸载 → 那个目录健在、报告"换指向"、记账清了。
4. `TestUninstallMCPModified`：装上后手工改 config.toml 里该条目的一个值 → 卸载 → 条目还在、报告"已被修改，保留未删"、记账清了。
5. `TestUninstallMCPClean`：不改 → 卸载 → 条目从配置消失（claude 与 codex 各验一遍）、其余字节不动。

`report_test.go` 断言清单：

1. `TestHandleRevoked`：ok 记账 → handleRevoked → 状态 source_revoked、文件都在。
2. `TestRetryNeedsSecret`：needs_secret 记账 + 环境变量给足槽值 → retryNeedsSecret → 记账变 ok、配置写入；没给值 → 保持 needs_secret。
3. `TestReportInstallsStates`：skill 记账但实体被删 → 上报里 state=missing（桩服务端捕获 PUT body 断言）；mcp 条目被改 → modified；正常 → ok。

- [ ] **Step 5: 跑测试并提交**

```bash
go test ./internal/library/ -count=1 2>&1 | tail -4
git add internal/library/
git commit -m "feat(library): uninstall/revoke handling, secret retry, install state reporting"
```

---

### Task 11: CLI — `lumen secret`、`lumen library` 与 watcher 接线

**Files:**
- Create: `cmd/lumen/cmd_secret.go`
- Create: `cmd/lumen/cmd_library.go`
- Modify: `cmd/lumen/main.go`（commands map + usage）
- Modify: `cmd/lumen/cmd_watch.go`（Ledger/LibraryDir 注入）
- Modify: `internal/watcher/watch.go`（导出 `StateDir()`）
- Test: `internal/library/library_cli_test.go`（CLI 层逻辑的单元测试放 library 包：名字解析）

- [ ] **Step 1: `watch.go` 导出 StateDir**

```go
// StateDir 返回客户端状态目录（state.db 与 library/ 的父目录）。
// Windows 在 %LOCALAPPDATA%\lumen，其他平台 os.UserConfigDir()/lumen；
// LUMEN_CONFIG_DIR 可覆盖（测试用）。
func StateDir() (string, error) { return stateDir() }
```

- [ ] **Step 2: `cmd_watch.go` 注入**

在现有 `lib := client.ShareConfig{...}`（或等价构造处，先读文件）附近：

```go
	stateDB := ""
	libDir := ""
	if dir, err := watcher.StateDir(); err == nil {
		stateDB = filepath.Join(dir, "state.db")
		libDir = filepath.Join(dir, "library")
	}
	ledger, err := library.OpenLedger(stateDB) // stateDB 为空时 OpenLedger 报错 → 降级为 nil
	shareLedger := ledger
	if err != nil {
		fmt.Fprintf(os.Stderr, "lumen: 安装记账不可用（%v），分享安装停用\n", err)
		shareLedger = nil
	}
	// ShareLoop 里传：
	cfg.ShareLoop = func(ctx context.Context) {
		library.Run(ctx, library.Config{
			ServerURL: serverURL, Token: token, Agents: agents, Quiet: quiet,
			LibraryDir: libDir, Ledger: shareLedger,
		})
	}
```

**实施者注意**：`cmd_watch.go` 现有的 lib 构造代码以文件为准融合（变量名/结构可能不同）；`watch --once` 模式 `ShareLoop` 不启动，维持现状。OpenLedger 传入空路径会失败——用错误路径探测后再降级，避免 nil 解引用。

- [ ] **Step 3: `cmd_secret.go`**

```go
// lumen secret set|rm <MCP名> <槽名>（主设计 §7.8）。
// set 隐藏输入（x/term.ReadPassword）；shareID 通过服务端分享列表按名字解析。
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"golang.org/x/term"

	"lumen/internal/client"
)

func cmdSecret(args []string) error {
	if len(args) < 1 {
		return errors.New("用法：lumen secret set|rm <MCP名> <槽名>")
	}
	host, token, err := requireAuth()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	switch args[0] {
	case "set":
		if len(args) != 3 {
			return errors.New("用法：lumen secret set <MCP名> <槽名>")
		}
		shareID, err := resolveMCPShare(ctx, host, token, args[1])
		if err != nil {
			return err
		}
		fmt.Printf("%s 的密钥槽 %s：", args[1], args[2])
		raw, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Println()
		if err != nil {
			return err
		}
		value := strings.TrimSpace(string(raw))
		if value == "" {
			return errors.New("密钥值为空，未保存")
		}
		if err := client.SaveSecret(shareID, args[2], value); err != nil {
			return fmt.Errorf("写入 keyring 失败: %w（CI 可用环境变量 %s）", err, client.SecretEnvName(args[2]))
		}
		fmt.Println("已保存。设备在一分钟内自动重试安装。")
		return nil
	case "rm":
		if len(args) != 3 {
			return errors.New("用法：lumen secret rm <MCP名> <槽名>")
		}
		shareID, err := resolveMCPShare(ctx, host, token, args[1])
		if err != nil {
			return err
		}
		return client.DeleteSecret(shareID, args[2])
	default:
		return fmt.Errorf("未知子命令 %q", args[0])
	}
}

// resolveMCPShare 按分享名找 mcp 分享的 id（当前用户可见的里面找）。
func resolveMCPShare(ctx context.Context, host, token, name string) (string, error) {
	shares, err := client.ListShares(ctx, host, token, "mcp")
	if err != nil {
		return "", err
	}
	for _, s := range shares {
		if s.Name == name {
			return s.ID, nil
		}
	}
	return "", fmt.Errorf("找不到名为 %s 的 MCP 分享（共享页里确认名字）", name)
}

var _ = bufio.NewReader // 占位：未用到删
```

**依赖的 client 新函数**（放进 Task 7 的 `install.go` 一并实现，避免散落）：

```go
// ListShares 拉当前用户的分享列表（kind 过滤；设备侧 Bearer 或网页 cookie 皆可）。
func ListShares(ctx context.Context, host, token, kind string) ([]share.ShareRow, error) {
	var out struct {
		Shares []share.ShareRow `json:"shares"`
	}
	path := "/api/shares"
	if kind != "" {
		path += "?kind=" + kind
	}
	if err := doJSON(ctx, http.MethodGet, host, path, nil, token, &out); err != nil {
		return nil, err
	}
	return out.Shares, nil
}
```

`share.ShareRow` 需在 `internal/share/wire.go` 定义（现在 db 有一份、types.ts 有一份——**wire 收编**：db 的 `ShareRow` 改为嵌 wire 类型或字段对齐；最小改动：wire 定义 `ShareRow`，db 的行结构保持，handler 转换；Task 11 一并处理）。

- [ ] **Step 4: `cmd_library.go`**

```go
// lumen library list | uninstall <name>（§7.9）。本地状态面，不联网。
package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"lumen/internal/library"
	"lumen/internal/watcher"
)

func cmdLibrary(args []string) error {
	if len(args) < 1 {
		return errors.New("用法：lumen library list | uninstall <name>")
	}
	dir, err := watcher.StateDir()
	if err != nil {
		return err
	}
	ledger, err := library.OpenLedger(filepath.Join(dir, "state.db"))
	if err != nil {
		return err
	}
	defer ledger.Close()
	switch args[0] {
	case "list":
		recs, err := ledger.List()
		if err != nil {
			return err
		}
		if len(recs) == 0 {
			fmt.Println("本机没有安装任何分享。")
			return nil
		}
		for _, r := range recs {
			line := fmt.Sprintf("%-8s %-30s v%d  %s", r.Kind, r.Name, r.Version, r.State)
			if r.State == "needs_secret" && r.Detail != "" {
				line += "（缺: " + r.Detail + "）"
			}
			fmt.Println(line)
		}
		return nil
	case "uninstall":
		if len(args) != 2 {
			return errors.New("用法：lumen library uninstall <name>")
		}
		recs, err := ledger.List()
		if err != nil {
			return err
		}
		var found *library.InstallRecord
		for i := range recs {
			if recs[i].Name == args[1] {
				found = &recs[i]
				break
			}
		}
		if found == nil {
			return fmt.Errorf("本机没有名为 %s 的安装", args[1])
		}
		// 本地卸载：复用 Syncer 的卸载逻辑但不需要服务端——构造一个仅本地
		// 的 Syncer 视图（uninstallRecord 不触网）
		s := library.NewLocalUninstaller(library.Config{
			Agents:     mustAgents(),
			LibraryDir: filepath.Join(dir, "library"),
			Ledger:     ledger,
		})
		detail, err := s.UninstallLocal(*found)
		if err != nil {
			return err
		}
		fmt.Println(detail)
		fmt.Println("服务端状态由 watcher 下一轮上报收敛。")
		return nil
	default:
		return fmt.Errorf("未知子命令 %q", args[0])
	}
}
```

`library` 包补两个薄封装（供 CLI 复用，不暴露 Syncer 全部）：

```go
// NewLocalUninstaller 构造只做本地卸载的执行器（CLI 用，不触网）。
func NewLocalUninstaller(cfg Config) *LocalUninstaller {
	s := New(cfg)
	return &LocalUninstaller{syncer: s}
}

// LocalUninstaller 是 CLI 的本地卸载入口。
type LocalUninstaller struct{ syncer *Syncer }

// UninstallLocal 执行卸载并清记账（不联网；watcher 下轮上报收敛）。
func (u *LocalUninstaller) UninstallLocal(rec InstallRecord) (string, error) {
	return u.syncer.uninstallRecord(context.Background(), rec, true)
}
```

`mustAgents()` 用 `client.LoadSettings` 无关——直接 `agentcfg.Config{}` + `Fill()`（CLI 层写本地配置目录）：

```go
func mustAgents() agentcfg.Config {
	var c agentcfg.Config
	if err := c.Fill(); err != nil {
		// 家目录都推不出来时卸载不可能工作；报给用户
		fmt.Fprintln(os.Stderr, "lumen:", err)
		os.Exit(1)
	}
	return c
}
```

- [ ] **Step 5: `main.go` 注册与用法**

```go
var commands = map[string]func([]string) error{
	// ……既有
	"secret":  cmdSecret,
	"library": cmdLibrary,
}
```

usage 文案补两行：

```
  secret set|rm <MCP名> <槽名>
                             录入/删除共享 MCP 的密钥（隐藏输入，存 OS keyring）
  library list | uninstall <name>
                             查看本机已装的分享 / 本地卸载
```

- [ ] **Step 6: 测试与提交**

CLI 层的可测逻辑（名字解析、list 格式化）尽量压进 library 包（`resolveMCPShare` 的名字匹配逻辑做成 `pickShareByName(rows, name)` 纯函数 + 测试）；CLI 本体以编译与手工冒烟为主（Task 13）。`go.mod` 需要 `golang.org/x/term`：

```bash
go get golang.org/x/term && go mod tidy
go vet ./... && test -z "$(gofmt -l .)" && go test ./... -count=1 2>&1 | tail -3
git add cmd/ internal/library/ internal/client/ internal/share/ internal/watcher/ go.mod go.sum
git commit -m "feat(cli): lumen secret set/rm and lumen library list/uninstall; watcher ledger wiring"
```

---

### Task 12: web — 导入按钮激活、确认框、轮询、状态徽标

**Files:**
- Modify: `web/src/types.ts`
- Modify: `web/src/pages/Shares.tsx`
- Modify: `web/src/pages/List.tsx`（如无改动则不动；导入入口只在资源库）

**类型（types.ts 追加）**：

```ts
// 一台设备上一条分享的安装状态（GET /api/shares 的 installs 段）。
export interface InstallStatus {
  shareId: string;
  deviceId: string;
  deviceName: string;
  version: number;
  state: "ok" | "modified" | "missing" | "needs_secret" | "conflict" | "source_revoked";
}

// 指令状态（GET /api/jobs/{id}，导入轮询）。
export interface DeviceJobStatus {
  id: string;
  kind: string;
  shareId: string;
  state: "pending" | "done" | "failed" | "expired";
  status?: string;
  detail?: string;
}

// 版本定义（GET /api/shares/{kind}/{id}/versions/{v}，确认框数据源）。
export interface ShareVersion {
  kind: "skill" | "mcp";
  name: string;
  version: number;
  contentSha: string;
  archiveSha?: string;
  definition: string;
  secrets: string[];
  size: number;
}
```

**Shares.tsx 改造点**（现有共享 tab 的置灰导入按钮在 `Shares.tsx:540` 附近，`title="导入功能在 v0.2.0 后半部分上线"`）：

1. **状态与数据**：组件已有 `devices`（设备 tab 数据源，`GET /api/devices`）与 `shares`/`installs`（本任务给 `loadShares` 的响应解析加 `installs: Record<string, InstallStatus[]>`）。
2. **徽标函数**（放组件文件顶部工具区）：

```tsx
function installBadges(row: ShareRow, installs: InstallStatus[] | undefined): string[] {
  const out: string[] = [];
  const cur = installs ?? [];
  const states = new Set(cur.map((s) => s.state));
  if (states.has("needs_secret")) out.push("缺密钥");
  if (states.has("conflict")) out.push("冲突");
  if (states.has("modified")) out.push("本机已修改");
  if (states.has("missing")) out.push("已被移除");
  const ok = cur.find((s) => s.state === "ok");
  if (ok) {
    out.push(ok.version < row.currentVersion ? "有新版本" : "已是最新");
  }
  return out;
}
```

行渲染：名字旁加徽标（`缺密钥` 琥珀、`冲突`/`已被移除` 红、其余 zinc 灰——沿页内既有徽标样式）。

3. **导入对话框**（新组件，放同文件；确认框内容按 §9：MCP 展示 command/args/url + 密钥槽清单；skill 展示 SKILL.md 正文）：

```tsx
interface ImportTarget {
  row: ShareRow;
}

function ImportDialog({ row, devices, onClose }: {
  row: ShareRow;
  devices: DeviceRow[];
  onClose: () => void;
}) {
  const [deviceId, setDeviceId] = useState("");
  const [ver, setVer] = useState<ShareVersion | null>(null);
  const [skillMd, setSkillMd] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [result, setResult] = useState<DeviceJobStatus | null>(null);
  const [timedOut, setTimedOut] = useState(false);

  // 打开时取版本定义（MCP 用 command/args/url；skill 再取 SKILL.md 预览）
  useEffect(() => {
    let alive = true;
    api<ShareVersion>("GET", `/api/shares/${row.kind}/${row.id}/versions/${row.currentVersion}`)
      .then((v) => { if (alive) setVer(v); })
      .catch((e) => alive && setError(describe(e)));
    if (row.kind === "skill") {
      api<{ skillMd: string }>("GET", `/api/shares/${row.kind}/${row.id}/versions/${row.currentVersion}/preview`)
        .then((r) => { if (alive) setSkillMd(r.skillMd); })
        .catch(() => { /* 预览缺失不阻塞：确认框显示文件清单即可 */ });
    }
    return () => { alive = false; };
  }, [row]);

  // 无受支持 agent 的设备置灰（§9）
  const usable = devices.filter((d) => (d.agents ?? []).length > 0);

  const start = async () => {
    if (!deviceId) return;
    setBusy(true); setError(null);
    try {
      const { jobId } = await api<{ jobId: string }>(
        "POST", `/api/shares/${row.kind}/${row.id}/install`, { deviceId });
      // 每 3s 轮询，2 分钟超时提示设备可能离线（§9）
      const deadline = Date.now() + 120_000;
      for (;;) {
        await new Promise((r) => setTimeout(r, 3000));
        const st = await api<DeviceJobStatus>("GET", `/api/jobs/${jobId}`);
        if (st.state === "done" || st.state === "failed") { setResult(st); break; }
        if (st.state === "expired") { setResult({ ...st, detail: "指令已过期，设备太久没上线" }); break; }
        if (Date.now() > deadline) { setTimedOut(true); break; }
      }
    } catch (e) {
      setError(describe(e));
    } finally {
      setBusy(false);
    }
  };

  // 渲染：设备下拉（不可用设备 disabled + 标注"无受支持的 agent"）、
  // MCP 的 command/args/url（从 ver.definition JSON.parse）、secrets 槽名清单
  // （"密钥：槽名"，§7.4 预览纪律）、skill 的 skillMd `<pre>`、
  // result/needs_secret 的行内提示（needs_secret → "运行 lumen secret set "
  // + row.name + " <槽名>，设备一分钟内自动重试"）、timedOut → "设备可能离线"。
}
```

**实施者注意**：`api()` 的调用签名以 `web/src/api.ts` 实际为准（S2 页面已有 `api<T>(method, path, body?)` 形态则直接用；`describe(e)` 沿页内既有错误映射函数）；`DeviceRow.agents` 的字段名以 `types.ts` 现状为准。对话框打开时若 `usable.length === 0`：显示"这台浏览器账号名下没有带受支持 agent 的设备"并禁用确认。

4. **导入按钮激活**：共享 tab 行按钮（`:540` 置灰处）替换为打开 `ImportDialog`（`row` 传入）；行内徽标用 `installBadges(row, installs[row.id])`。

5. **导入后刷新**：对话框关闭（发布结果落定后）调一次 `reload()`——installs 段会带上新状态。

- [ ] **Step 1: 按上述改造并本地起服务自验**

```bash
cd web && bun install && bun run build 2>&1 | tail -1
cd .. && git checkout -- internal/api/webdist/index.html
```

手动自验（隔离服务端 + 两个账号，S2 冒烟的起法）：导入按钮可点、设备下拉置灰逻辑、确认框内容、安装轮询结果行、徽标随 installs 出现。UI 自动化/截图留给 Task 13。

- [ ] **Step 2: tsc 与提交**

```bash
cd web && bunx tsc --noEmit && cd ..
git add web/src/types.ts web/src/pages/Shares.tsx
git commit -m "feat(web): activate import — device picker, confirm dialog, job polling, status badges"
```

---

### Task 13: 全量门禁、双 HOME 端到端冒烟与验收记录

**Files:**
- Create: `docs/superpowers/notes/share-s3-acceptance.md`

- [ ] **Step 1: 全量门禁**

```bash
export PATH="$PATH:/c/Program Files/Go/bin"
go vet ./... && test -z "$(gofmt -l .)" && go test ./... -count=1 2>&1 | tail -3
cd web && NPM_CONFIG_REGISTRY=https://registry.npmmirror.com bun install && bun run build && cd ..
git checkout -- internal/api/webdist/index.html
go build -o "$SMOKE/bin/lumen-server.exe" ./cmd/lumen-server
go build -o "$SMOKE/bin/lumen.exe" ./cmd/lumen
```

- [ ] **Step 2: 双 HOME 端到端冒烟（隔离环境，§13 验收的自动化部分）**

沿 `scripts/share-s1-smoke.sh` 与 S2 冒烟的隔离纪律（**三件套 `USERPROFILE`/`HOME`/`LUMEN_CONFIG_DIR` 全导出且在 `go build` 之后；服务端 :3992；开始前断言无残留 watcher 占 49731**）。拓扑：

- 服务端（alice 管理员）+ 设备 A（alice 的 HOME_A：合成 skill `s3demo` 与带密钥 MCP `s3mcp`，密钥值探针 `S3SMOKE-SECRET-PROBE`）+ 设备 B（bob 的 HOME_B：干净目录）。
- 流程：
  1. alice 开 skill 与 MCP 分享 → 草稿 → 发布（S2 冒烟链路复用）。
  2. bob `POST /api/shares/{kind}/{id}/install {deviceId: devB}` → 设备 B 下一轮取指令：skill 装上（HOME_B 的 `~/.claude/skills/s3demo` 与 `~/.codex/skills` 或 `~/.agents/skills` 链接存在，实体在 HOME_B 的 `LUMEN_CONFIG_DIR/library/skills/`）；MCP → needs_secret（服务端 job result 可查），**HOME_B 的两个配置文件里都没有探针值**。
  3. bob 录密钥（环境变量兜底：`LUMEN_SECRET_DEMO_K=... lumen secret set s3mcp DEMO_K`；或 keyring 可用则真 keyring）→ 下一轮 tick 重试 → MCP 装上：HOME_B 的 `~/.claude.json` 有条目且值 = 原值，`~/.codex/config.toml` 的 `[mcp_servers.s3mcp]` 存在；记账 `installed` 表两行 ok。
  4. **真实 agent 验证（能做就做）**：若本机装有真实 claude/codex CLI，在 HOME_B 下用 `claude mcp list` / `codex` 相应命令列出（§13 官方验收标准）；不可行则记 DEFERRED-USER，改为断言配置文件形态与 Claude Code/Codex 文档格式一致。
  5. bob 卸载 MCP（`POST .../uninstall`）→ 条目从两个配置消失、skill 链接消失（uninstall skill 同验）、`library/skills` 实体清理。
  6. alice 关掉 shared → bob 设备下一轮收到 `revoked` → 记账标 source_revoked、文件保留。
  7. UI 走查（浏览器自动化或人工步骤截图）：共享 tab 徽标、导入对话框、轮询结果、needs_secret 提示文案。
  8. 泄漏断言：探针值只允许出现在 HOME_B 的配置文件与 HOME_A 的源配置；服务端 blob、全部 API 响应、两代日志不得出现。
- [ ] **Step 3: 验收记录 `share-s3-acceptance.md`**

沿 `share-s2-acceptance.md` 结构：做了什么/看到什么（含上述每步断言结果与探针结论）/ 环境与端口 / **三项显式裁决记录**：(1) blobs 表行不补、按值直读文件；(2) 记账不存明文值（EntrySHA + EntrySlots 方案）；(3) install 指令的 TargetKind 从 shares.kind 带出（`ListPendingJobs` 加 `ShareKind` 列）。DEFERRED-USER 清单：真实 Claude Code / Codex CLI 在装完的 HOME_B 里 `mcp list` 与 skill 触发验证（§13 官方标准）、真实 OS keyring 的 `lumen secret set`（若冒烟走了环境变量兜底）、局域网第二台真机、watcher 长跑 ≥30 分钟、Windows 非 developer-mode 环境的 junction（冒烟机即 Windows，已覆盖则注明）。

- [ ] **Step 4: 提交**

```bash
git add docs/superpowers/notes/share-s3-acceptance.md
git commit -m "docs: share S3 acceptance record"
```

---

## 计划级修订记录（执行时发现的偏差记在这里）

| # | 偏差 | 裁决 |
|---|---|---|
| 1 | Task 1：lockWait 是 const，锁被持有且不 stale 时测试必须等满 20s，同包后续每个任务都付这个测试税 | lockWait 改 var（默认值不变），测试临时缩短 |
| 2 | Task 2：计划 json.go 两处转义笔误（`case '\'`、`"\u 转义"`）编译不过；文档注释承诺「改完后再校验」但三个 splice 出口都没校验 | 笔误照修；补 `jsonGate` 出口校验（value 字节非法即拒绝，不产出坏文件），注释承诺为准 |
| 3 | Task 2：计划测试 `TestSetTOMLTableQuotedName` 把无括号点分键直接当表头行写入，go-toml 门禁正确拒绝——`TOMLTableKey` 契约（无括号、供 kv 裸键用）没错，是测试用法错 | 测试改为表头行自补方括号。**同根预警给 Task 3**：`writeCodexMCP` 里 `lines := []string{table}` / `envName` / `hdrName` 都是表头行，必须写成 `"[" + TOMLTableKey(...) + "]"`，否则 tomlValid 拒绝、写不进去 |
| 4 | Task 2 审查 flag：tomlHeaderKey 对表头尾注释（[mcp_servers.x] # note）硬拒——真实 Codex 配置常见，落 writeCodexMCP 是无限重试循环 | 闭括号定位跳过引号段，尾随空白/注释接受；多行嵌套数组误定界仍由 tomlValid 门禁兜底 |
| 5 | Task 9 执行：计划 installSkill 的 os.Rename 前没建实体父目录（首跑失败）；装 SSE 到 Claude 的条目没写 type:"sse"，装完再扫描会按"有 url 即 http"误读；ShareKind 返工点落地时在 handleDeviceJobs 按 job.Kind 分流（prepare→DraftKind，install/uninstall→ShareKind） | rename 前 MkdirAll 父目录；claudeEntryOf 对 sse 写 type；返工点照落地形态为准 |
| 5 | Task 3：junction 骨架的 reparse point 布局错位 8 字节——四个 USHORT 字段写在 buf[16..23]、字符串从 buf[24] 起、长度含 NUL、DeviceIoControl 不带 bytesReturned；Files 列表里的 dirlink.go 无对应步骤内容 | 按 magpie 原实现逐字段修正：四个字段在 buf[8..15]、PathBuffer 从 buf[16] 起、名字长度不含 NUL、PrintNameOffset=2*(len(sub)+1)、ReparseDataLength=8 字节头之后的全部字节、DeviceIoControl 传 &n；改用 binary.LittleEndian（删 unsafe/utf16Bytes/fmt 占位）；dirlink_windows.go 补 import 表漏掉的 filepath；未创建 dirlink.go |
| 6 | Task 3：mcp_write.go 计划代码编译级笔误：writeClaudeMCP/writeCodexMCP 函数体引用 `agent` 但参数表没有它；TOMLTableKey/TOMLQuoteString 缺 `configedit.` 限定符；SkillConflicts 的 `fi` 未使用；`bytes` 占位无用 | 两个 write 函数加 `agent string` 参数（备份文件名 `<agent>-<文件名>` 依赖它）；补限定符；`_, err := os.Lstat`；删 bytes import 与 `var _ = bytes.MinRead`；os.IsNotExist 统一为 errors.Is(err, os.ErrNotExist)（与 mcp_claude/mcp_codex 同风格） |
| 7 | Task 3：计划测试三处与实现语义矛盾：PreservesOtherContent 断言 userID 在 mcpServers 前（configedit 的既定语义是新成员插顶层最前，方向反）；WriteDeleteMCPCodex 断言写 demo 后 `"o"` 消失（old 表不是写入对象、本该保留，极性反）；CreatesEntry 对不存在的原文件期望备份落盘（backupFile 语义：写入前备份原文件，原文件不存在则无可备份） | 断言方向改为 mcpServers 在 userID 前；`"o"` 改为断言注释/old 表头/值都在；测试先落 `{}` 初始文件再写；另按 Task 2 审查裁决删 ClaudeLockBlocksConcurrentWrite 的 errors.Is(nil,nil)（保留为冒烟）、dirlink_test 补 errors import、Windows junction 测试的 link 放独立 skills 子目录（否则 ListSkillDirs 把 target 本体也列出） |

## 明确推迟到 S4

- 三方合并式更新（用户改动保留的 `merged` 语义）、`Updates` 列表与 `auto_sync_own` 自动保持一致
- `DELETE /api/shares/{kind}/{id}?uninstall=1` 撤回并卸载的级联
- admin 下架/恢复 UI（含「admin 可下架不能重开」不对称的界面决策）
- 本机已装分享的 S4 上报过滤注释锚点复核（`device_installs.share_id` 上方注释）
