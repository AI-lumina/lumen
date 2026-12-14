package library

import (
	"context"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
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
	job := share.Job{ID: "j1", Kind: "prepare", DraftID: "d1", ItemKey: dir, TargetKind: share.KindSkill}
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
	job := share.Job{ID: "j2", Kind: "prepare", DraftID: "d2", ItemKey: dir, TargetKind: share.KindSkill}
	status, detail, err := s.runPrepare(context.Background(), job, agents)
	if err != nil {
		t.Fatal(err)
	}
	if status != "failed" || !strings.Contains(detail, "SKILL.md") {
		t.Fatalf("status = %s detail = %s; want blocked with file name", status, detail)
	}
	// 被阻断 ⇒ 什么都没离开设备：一个请求都不该发出（比逐字节扫解压包更强）。
	if len(bodies) != 0 {
		t.Fatalf("blocked prepare made %d requests; want 0", len(bodies))
	}
}

// ---- 以下为 2026-11-29 质量审查补的用例：MCP 打包、终态回报、字段契约 ----

// capturedRequest 记一次假服务端收到的请求：原始 body 与 Content-Type（解析
// multipart 边界要用后者）。
type capturedRequest struct {
	body        string
	contentType string
}

// captureDraftServer 建一个什么都收、什么都回 {"ok":true} 的假服务端，返回它
// 与取走全部已收请求的函数（取走即清空）。
func captureDraftServer(t *testing.T) (*httptest.Server, func() []capturedRequest) {
	t.Helper()
	var mu sync.Mutex
	var got []capturedRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, capturedRequest{body: string(b), contentType: r.Header.Get("Content-Type")})
		mu.Unlock()
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(srv.Close)
	return srv, func() []capturedRequest {
		mu.Lock()
		defer mu.Unlock()
		out := got
		got = nil
		return out
	}
}

// skillFixture 造一个干净 skill 目录（目录名 demo、frontmatter name 也是 demo）
// 并隔离 HOME，返回目录与填好的 agent 配置。
func skillFixture(t *testing.T) (string, agentcfg.Config) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".claude", "skills", "demo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: demo\ndescription: d\n---\nbody"), 0o644); err != nil {
		t.Fatal(err)
	}
	agents := agentcfg.Config{}
	if err := agents.Fill(); err != nil {
		t.Fatal(err)
	}
	return dir, agents
}

// codexMCPFixture 隔离 HOME 并写入给定的 ~/.codex/config.toml，返回填好的
// agent 配置。
func codexMCPFixture(t *testing.T, configTOML string) agentcfg.Config {
	t.Helper()
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	codex := filepath.Join(home, ".codex")
	if err := os.MkdirAll(codex, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codex, "config.toml"), []byte(configTOML), 0o644); err != nil {
		t.Fatal(err)
	}
	agents := agentcfg.Config{}
	if err := agents.Fill(); err != nil {
		t.Fatal(err)
	}
	return agents
}

// githubTOML 是带 env 密钥的 Codex MCP 配置。
const githubTOML = `[mcp_servers.github]
command = "npx"
args = ["-y", "@modelcontextprotocol/server-github"]

[mcp_servers.github.env]
GITHUB_TOKEN = "ghp_16C7e42F292c6912E7710c838347Ae178B4a"
`

// MCP 打包：读原始定义 → 密钥换槽 → 上传。上传里必须有槽引用与槽名清单，
// 绝不能有原始值。
func TestPrepareMCPFromCodexConfig(t *testing.T) {
	agents := codexMCPFixture(t, githubTOML)
	srv, captured := captureDraftServer(t)
	s := &Syncer{cfg: Config{ServerURL: srv.URL, Token: "tok"}}
	job := share.Job{ID: "j3", Kind: "prepare", DraftID: "d3", ItemKey: "codex/github", TargetKind: share.KindMCP}
	status, detail, err := s.runPrepare(context.Background(), job, agents)
	if err != nil {
		t.Fatal(err)
	}
	if status != "ok" {
		t.Fatalf("status = %s detail = %s", status, detail)
	}
	reqs := captured()
	if len(reqs) != 1 {
		t.Fatalf("requests = %d", len(reqs))
	}
	body := reqs[0].body
	if strings.Contains(body, "ghp_16C7e42F292c6912E7710c838347Ae178B4a") {
		t.Fatal("原始密钥值出现在上传里")
	}
	if !strings.Contains(body, "{{lumen-secret:GITHUB_TOKEN}}") {
		t.Fatalf("上传里没有槽引用：%s", body)
	}
	if !strings.Contains(body, `["GITHUB_TOKEN"]`) {
		t.Fatalf("上传里没有槽名清单：%s", body)
	}
}

// MCP 有像密钥、却没有规则能成槽的值（--note 不命中敏感词，值像密钥）：
// 阻断为 failed，明细给出位置，不上传任何东西。
func TestPrepareMCPBlocksOnLeftover(t *testing.T) {
	agents := codexMCPFixture(t, `[mcp_servers.leaky]
command = "some-tool"
args = ["--note", "sk-ant-abcdefghijklmnopqrst"]
`)
	srv, captured := captureDraftServer(t)
	s := &Syncer{cfg: Config{ServerURL: srv.URL, Token: "tok"}}
	job := share.Job{ID: "j4", Kind: "prepare", DraftID: "d4", ItemKey: "codex/leaky", TargetKind: share.KindMCP}
	status, detail, err := s.runPrepare(context.Background(), job, agents)
	if err != nil {
		t.Fatal(err)
	}
	if status != "failed" || !strings.Contains(detail, "args[1]") {
		t.Fatalf("status = %s detail = %s; want failed with leftover args[1]", status, detail)
	}
	if reqs := captured(); len(reqs) != 0 {
		t.Fatalf("被阻断的条目不应有任何上传：%d", len(reqs))
	}
}

// MCP 名字本身像密钥：名字会原样进 definition 回显且服务端不扫它，客户端必须拦。
func TestPrepareMCPNameSecret(t *testing.T) {
	agents := codexMCPFixture(t, `[mcp_servers.sk-ant-abcdefghijklmnopqrst]
command = "x"
`)
	srv, captured := captureDraftServer(t)
	s := &Syncer{cfg: Config{ServerURL: srv.URL, Token: "tok"}}
	job := share.Job{ID: "j7", Kind: "prepare", DraftID: "d7", ItemKey: "codex/sk-ant-abcdefghijklmnopqrst", TargetKind: share.KindMCP}
	status, detail, err := s.runPrepare(context.Background(), job, agents)
	if err != nil {
		t.Fatal(err)
	}
	if status != "failed" {
		t.Fatalf("status = %s detail = %s; want failed", status, detail)
	}
	if reqs := captured(); len(reqs) != 0 {
		t.Fatalf("名字命中密钥不应有任何上传：%d", len(reqs))
	}
}

// multipartParts 解析捕获到的 multipart 请求，返回表单字段名与文件部件名
// （各自有序，因为 UploadDraft 按排序写入）。
func multipartParts(t *testing.T, c capturedRequest) (fields, files []string) {
	t.Helper()
	mediaType, params, err := mime.ParseMediaType(c.contentType)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(mediaType, "multipart/") {
		t.Fatalf("content type = %s", mediaType)
	}
	mr := multipart.NewReader(strings.NewReader(c.body), params["boundary"])
	for {
		p, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			return fields, files
		}
		if err != nil {
			t.Fatal(err)
		}
		if p.FileName() == "" {
			fields = append(fields, p.FormName())
		} else {
			files = append(files, p.FormName())
		}
	}
}

// 契约（AGENTS.md：协议接缝配契约测试）：两端 multipart 字段名不漂移——
// skill 恰好是七个表单字段 + archive 文件；MCP 恰好是五个表单字段、无包体。
// 字段名与服务端 handleDraftUpload 的 FormValue/FormFile 一一对应。
func TestPrepareDraftMultipartFields(t *testing.T) {
	dir, agents := skillFixture(t)
	mcpAgents := codexMCPFixture(t, githubTOML)
	srv, captured := captureDraftServer(t)
	s := &Syncer{cfg: Config{ServerURL: srv.URL, Token: "tok"}}

	job := share.Job{ID: "j5", Kind: "prepare", DraftID: "d5", ItemKey: dir, TargetKind: share.KindSkill}
	if status, detail, err := s.runPrepare(context.Background(), job, agents); err != nil || status != "ok" {
		t.Fatalf("skill prepare = %s/%v（detail %s）", status, err, detail)
	}
	jobMCP := share.Job{ID: "j6", Kind: "prepare", DraftID: "d6", ItemKey: "codex/github", TargetKind: share.KindMCP}
	if status, detail, err := s.runPrepare(context.Background(), jobMCP, mcpAgents); err != nil || status != "ok" {
		t.Fatalf("mcp prepare = %s/%v（detail %s）", status, err, detail)
	}

	reqs := captured()
	if len(reqs) != 2 {
		t.Fatalf("requests = %d", len(reqs))
	}
	fields, files := multipartParts(t, reqs[0])
	wantSkillFields := []string{"archiveSha", "contentSha", "definition", "fileCount", "kind", "name", "secrets", "size"}
	if !slices.Equal(fields, wantSkillFields) {
		t.Fatalf("skill fields = %v; want %v", fields, wantSkillFields)
	}
	if !slices.Equal(files, []string{"archive"}) {
		t.Fatalf("skill files = %v; want [archive]", files)
	}
	fields, files = multipartParts(t, reqs[1])
	wantMCPFields := []string{"contentSha", "definition", "kind", "name", "secrets"}
	if !slices.Equal(fields, wantMCPFields) {
		t.Fatalf("mcp fields = %v; want %v", fields, wantMCPFields)
	}
	if len(files) != 0 {
		t.Fatalf("mcp 不应有包体文件：%v", files)
	}
}

// 草稿被放弃（服务端 JOIN 出空 item_key）是终态：failed 可回报，不再静默重试。
func TestPrepareAbandonedDraft(t *testing.T) {
	_, agents := skillFixture(t)
	srv, captured := captureDraftServer(t)
	s := &Syncer{cfg: Config{ServerURL: srv.URL, Token: "tok"}}
	job := share.Job{ID: "j8", Kind: "prepare", DraftID: "d8", ItemKey: ""}
	status, detail, err := s.runPrepare(context.Background(), job, agents)
	if err != nil {
		t.Fatalf("空 item_key 应是 failed 终态，不是环境错误：%v", err)
	}
	if status != "failed" || detail == "" {
		t.Fatalf("status = %s detail = %s; want failed with detail", status, detail)
	}
	if reqs := captured(); len(reqs) != 0 {
		t.Fatalf("不应有任何上传：%d", len(reqs))
	}
}

// 缺 TargetKind 的指令（旧服务端或坏指令）：终态失败而不是按 itemKey 形状
// 猜测去重试——冒烟抓到的 bug 就是两端形状约定不一致。
func TestPrepareMissingTargetKind(t *testing.T) {
	_, agents := skillFixture(t)
	srv, captured := captureDraftServer(t)
	s := &Syncer{cfg: Config{ServerURL: srv.URL, Token: "tok"}}
	job := share.Job{ID: "j10", Kind: "prepare", DraftID: "d10", ItemKey: "codex/github"}
	status, detail, err := s.runPrepare(context.Background(), job, agents)
	if err != nil {
		t.Fatalf("缺 TargetKind 应是 failed 终态，不是环境错误：%v", err)
	}
	if status != "failed" || detail == "" {
		t.Fatalf("status = %s detail = %s; want failed with detail", status, detail)
	}
	if reqs := captured(); len(reqs) != 0 {
		t.Fatalf("不应有任何上传：%d", len(reqs))
	}
}

// 服务端 4xx（这里模拟草稿已消费的 409）是终态：failed + 服务端拒绝明细，
// 而不是环境错误去重试。5xx 才留在环境级（runPrepare 返回 err）。
func TestPrepareUploadRejected(t *testing.T) {
	dir, agents := skillFixture(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":"draft_not_pending"}`))
	}))
	defer srv.Close()
	s := &Syncer{cfg: Config{ServerURL: srv.URL, Token: "tok"}}
	job := share.Job{ID: "j9", Kind: "prepare", DraftID: "d9", ItemKey: dir, TargetKind: share.KindSkill}
	status, detail, err := s.runPrepare(context.Background(), job, agents)
	if err != nil {
		t.Fatalf("4xx 应是 failed 终态，不是环境错误：%v", err)
	}
	if status != "failed" || !strings.Contains(detail, "服务端拒绝") {
		t.Fatalf("status = %s detail = %s; want failed 服务端拒绝", status, detail)
	}
}

// item_key 是多级链接的中间一跳（旧版本客户端把链接当成了真实路径上报）时，
// 也要按最终目录里的文件打包：WalkDir 不进入作为根的链接，不解析到底就是
// 空目录，指令会被当成环境错误一直重试到过期。
func TestPrepareDraftFromLinkChain(t *testing.T) {
	real, agents := skillFixture(t)
	// real 是 ~/.claude/skills/demo；在它旁边造一个指向它的链接当 item_key。
	mid := filepath.Join(filepath.Dir(filepath.Dir(real)), "library", "demo")
	mkdir(t, filepath.Dir(mid))
	linkDir(t, real, mid)
	srv, captured := captureDraftServer(t)
	s := &Syncer{cfg: Config{ServerURL: srv.URL, Token: "tok"}}
	job := share.Job{ID: "j11", Kind: "prepare", DraftID: "d11", ItemKey: mid, TargetKind: share.KindSkill}
	status, detail, err := s.runPrepare(context.Background(), job, agents)
	if err != nil {
		t.Fatalf("链接形式的 item_key 应能打包，不是环境错误：%v", err)
	}
	if status != "ok" {
		t.Fatalf("status = %s detail = %s; want ok", status, detail)
	}
	reqs := captured()
	if len(reqs) != 1 {
		t.Fatalf("requests = %d; want 1", len(reqs))
	}
	_, contents, err := share.InspectArchive(archivePart(t, reqs[0]))
	if err != nil {
		t.Fatal(err)
	}
	if body, ok := contents["SKILL.md"]; !ok || !strings.Contains(string(body), "description: d") {
		t.Fatalf("包里没有实体目录里的 SKILL.md：%v", contents)
	}
}

// archivePart 取出 multipart 请求里 archive 文件部件的字节。
func archivePart(t *testing.T, c capturedRequest) []byte {
	t.Helper()
	_, params, err := mime.ParseMediaType(c.contentType)
	if err != nil {
		t.Fatal(err)
	}
	mr := multipart.NewReader(strings.NewReader(c.body), params["boundary"])
	for {
		p, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			t.Fatal("请求里没有 archive 部件")
		}
		if err != nil {
			t.Fatal(err)
		}
		if p.FormName() != "archive" {
			continue
		}
		b, err := io.ReadAll(p)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
}
