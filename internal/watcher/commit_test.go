package watcher

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lumen/internal/transcript/zcode/zcodetest"
)

func writeTemp(t *testing.T, lines []string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// 计划规格场景：assistant tool_use（Bash git commit）+ user tool_result
// "[main abc1234] x" → 配对出一条 commit。
func TestScanClaudeCommits(t *testing.T) {
	file := writeTemp(t, []string{
		`{"uuid":"a","type":"assistant","timestamp":"2026-11-19T10:00:00.000Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"git commit -m \"x\""}}]}}`,
		`{"uuid":"b","type":"user","timestamp":"2026-11-19T10:00:01.000Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"[main abc1234] x\n 1 file changed"}]}}`,
	})
	commits, err := ScanClaudeCommits(file)
	if err != nil {
		t.Fatal(err)
	}
	if len(commits) != 1 {
		t.Fatalf("commits = %d, want 1: %+v", len(commits), commits)
	}
	c := commits[0]
	if c.Sha != "abc1234" || c.Branch != "main" || c.Title != "x" {
		t.Fatalf("commit = %+v, want sha abc1234 branch main title x", c)
	}
	if c.Timestamp != "2026-11-19T10:00:01.000Z" {
		t.Fatalf("timestamp = %q, want tool_result 记录的时间", c.Timestamp)
	}
}

// 失败的 commit（fatal 输出不匹配 [branch sha] title）被忽略；非 git commit
// 命令不产生 pending；root-commit 括注与斜杠分支名都能解析。
func TestScanClaudeCommitsEdgeCases(t *testing.T) {
	file := writeTemp(t, []string{
		`{"uuid":"a","type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"git commit -m \"x\""}}]}}`,
		`{"uuid":"b","type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"fatal: not a git repository"}]}}`,
		`{"uuid":"c","type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"t2","name":"Bash","input":{"command":"git status"}}]}}`,
		`{"uuid":"d","type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t2","content":"On branch main\nnothing to commit"}]}}`,
		`{"uuid":"e","type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"t3","name":"Bash","input":{"command":"git commit -m \"init\""}}]}}`,
		`{"uuid":"f","type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t3","content":[{"type":"text","text":"[main (root-commit) deadbeef] init"}]}]}}`,
		`{"uuid":"g","type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"t4","name":"Bash","input":{"command":"git commit -m \"feat: y\""}}]}}`,
		`{"uuid":"h","type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t4","content":"[feature/big-feature cafe567] feat: y\n 2 files changed"}]}}`,
	})
	commits, err := ScanClaudeCommits(file)
	if err != nil {
		t.Fatal(err)
	}
	if len(commits) != 2 {
		t.Fatalf("commits = %d, want 2（fatal 与 git status 被忽略）: %+v", len(commits), commits)
	}
	if commits[0].Sha != "deadbeef" || commits[0].Branch != "main" || commits[0].Title != "init" {
		t.Fatalf("root-commit = %+v", commits[0])
	}
	if commits[1].Sha != "cafe567" || commits[1].Branch != "feature/big-feature" {
		t.Fatalf("slash branch = %+v", commits[1])
	}
}

// Codex：function_call（cmd 含 git commit）+ 同 call_id 的 function_call_output
// → 解析 [branch sha] title；双重编码的 output 字符串也能解析。
func TestScanCodexCommits(t *testing.T) {
	file := writeTemp(t, []string{
		`{"timestamp":"2026-11-19T10:00:00Z","type":"response_item","payload":{"type":"function_call","call_id":"c1","arguments":"{\"cmd\":[\"bash\",\"-lc\"],\"command\":\"git commit -m 'feat: x'\"}"}}`,
		`{"timestamp":"2026-11-19T10:00:01Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c1","output":"{\"output\":\"[main abc1234] feat: x\\n 1 file changed\",\"metadata\":{\"exit_code\":0}}"}}`,
	})
	commits, err := ScanCodexCommits(file)
	if err != nil {
		t.Fatal(err)
	}
	if len(commits) != 1 {
		t.Fatalf("commits = %d, want 1: %+v", len(commits), commits)
	}
	c := commits[0]
	if c.Sha != "abc1234" || c.Branch != "main" || c.Title != "feat: x" {
		t.Fatalf("commit = %+v", c)
	}
	if c.Timestamp != "2026-11-19T10:00:01Z" {
		t.Fatalf("timestamp = %q, want function_call_output 记录的时间", c.Timestamp)
	}
}

// Codex 失败 commit（fatal）忽略；普通 output（未配对）不产生 commit。
func TestScanCodexCommitsFailureIgnored(t *testing.T) {
	file := writeTemp(t, []string{
		`{"timestamp":"2026-11-19T10:00:00Z","type":"response_item","payload":{"type":"function_call","call_id":"c1","arguments":"{\"cmd\":\"git commit -m 'x'\"}"}}`,
		`{"timestamp":"2026-11-19T10:00:01Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c1","output":"fatal: not a git repository"}}`,
		`{"timestamp":"2026-11-19T10:00:02Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c-never-pending","output":"[main abc1234] nobody asked"}}`,
	})
	commits, err := ScanCodexCommits(file)
	if err != nil {
		t.Fatal(err)
	}
	if len(commits) != 0 {
		t.Fatalf("commits = %+v, want none", commits)
	}
}

// 一次 git commit 的调用在 .zst 归档段里、它的输出在下一段 .jsonl 里：线程的各段
// 合并后才配得上对。归档段要解压后再扫——直接读压缩字节会一个 commit 都找不到。
func TestScanCodexCommitsAcrossSegments(t *testing.T) {
	dir := t.TempDir()
	call := writeTestFile(t, filepath.Join(dir, "rollout-a.jsonl.zst"), string(readFixture(t, "codex-commit.jsonl.zst")))
	out := writeTemp(t, []string{
		`{"timestamp":"2026-11-19T08:00:06Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c-zst","output":"[main beefcafe] feat: zst\n 1 file changed"}}`,
	})

	for _, tc := range []struct {
		paths []string
		want  int
	}{
		{[]string{call}, 0},
		{[]string{out}, 0},
		{[]string{call, out}, 1},
	} {
		commits, err := ScanCodexCommits(tc.paths...)
		if err != nil {
			t.Fatalf("ScanCodexCommits(%v): %v", tc.paths, err)
		}
		if len(commits) != tc.want {
			t.Fatalf("ScanCodexCommits(%v) = %+v, want %d commit(s)", tc.paths, commits, tc.want)
		}
		if tc.want == 1 {
			if c := commits[0]; c.Sha != "beefcafe" || c.Branch != "main" || c.Title != "feat: zst" {
				t.Fatalf("commit = %+v", c)
			}
		}
	}
}

// 行级预筛的等价性：类型值用 \u 转义写出时，行里没有逐字节的 "tool_ / "function_call，
// 预筛必须靠「行里有 \u 就老实解析」放行——漏掉这一支，commit 关联会静默丢失。
func TestScanCommitsEscapedTypes(t *testing.T) {
	claude := writeTemp(t, []string{
		`{"uuid":"a","type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"git status"}}]}}`,
		`{"uuid":"b","type":"assistant","message":{"content":[{"type":"\u0074ool_use","id":"t2","name":"Bash","input":{"command":"git commit -m \"x\""}}]}}`,
		`{"uuid":"c","type":"user","message":{"content":[{"type":"\u0074ool_result","tool_use_id":"t2","content":"[main abc1234] x"}]}}`,
	})
	commits, err := ScanClaudeCommits(claude)
	if err != nil {
		t.Fatal(err)
	}
	if len(commits) != 1 || commits[0].Sha != "abc1234" {
		t.Fatalf("claude: commits = %+v, want the escaped tool_use/tool_result pair", commits)
	}

	codex := writeTemp(t, []string{
		`{"timestamp":"2026-11-19T10:00:00Z","type":"response_item","payload":{"type":"\u0066unction_call","call_id":"c1","arguments":"{\"cmd\":\"git commit -m 'x'\"}"}}`,
		`{"timestamp":"2026-11-19T10:00:01Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c1","output":"[main abc1234] x"}}`,
	})
	commits, err = ScanCodexCommits(codex)
	if err != nil {
		t.Fatal(err)
	}
	if len(commits) != 1 || commits[0].Sha != "abc1234" {
		t.Fatalf("codex: commits = %+v, want the escaped function_call pair", commits)
	}
}

// mayHold 的快路径：与 commit 无关的行（没有工具块 / 函数调用，也没有转义）不解析。
func TestMayHold(t *testing.T) {
	for _, tc := range []struct {
		line   string
		marker string
		want   bool
	}{
		{`{"type":"assistant","message":{"content":[{"type":"text","text":"all good"}]}}`, claudeToolMarker, false},
		{`{"type":"user","message":{"content":"fix the bug"}}`, claudeToolMarker, false},
		{`{"type":"user","message":{"content":"fix \u4e2d\u6587"}}`, claudeToolMarker, true},
		{`{"message":{"content":[{"type":"tool_result","content":"x"}]}}`, claudeToolMarker, true},
		{`{"payload":{"type":"message","content":"done"}}`, codexCallMarker, false},
		{`{"payload":{"type":"function_call_output","output":"x"}}`, codexCallMarker, true},
	} {
		if got := mayHold([]byte(tc.line), tc.marker); got != tc.want {
			t.Errorf("mayHold(%s) = %v, want %v", tc.line, got, tc.want)
		}
	}
}

// ReportCommits：每条 commit 一次 POST /api/commit-track（Bearer + 协议字段），
// 成功后 AddCommit；重复上报被 KnownCommit 去重。
func TestReportCommits(t *testing.T) {
	store := openTestStore(t)

	var gotAuth string
	var gotPayloads []map[string]string
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		gotAuth = r.Header.Get("Authorization")
		if r.URL.Path != "/api/commit-track" {
			t.Errorf("path = %q, want /api/commit-track", r.URL.Path)
		}
		var payload map[string]string
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode payload: %v", err)
		}
		gotPayloads = append(gotPayloads, payload)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	commits := []Commit{
		{Sha: "abc1234", Title: "x", Branch: "main", Timestamp: "2026-11-19T10:00:00Z"},
		{Sha: "deadbeef", Title: "init", Branch: "main", Timestamp: "2026-11-19T10:05:00Z"},
	}
	if err := ReportCommits(context.Background(), srv.URL, "tok-1", "sess-1", "/work/repo", commits, store); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("POST calls = %d, want 2", calls)
	}
	if gotAuth != "Bearer tok-1" {
		t.Fatalf("auth = %q", gotAuth)
	}
	if len(gotPayloads) != 2 {
		t.Fatalf("captured payloads = %d, want 2", len(gotPayloads))
	}
	want := map[string]string{
		"transcript_id": "sess-1",
		"repo_path":     "/work/repo",
		"timestamp":     "2026-11-19T10:00:00Z",
		"commit_sha":    "abc1234",
		"commit_title":  "x",
		"branch":        "main",
	}
	for k, v := range want {
		if gotPayloads[0][k] != v {
			t.Fatalf("payload[%q] = %q, want %q", k, gotPayloads[0][k], v)
		}
	}
	if !store.KnownCommit("abc1234") || !store.KnownCommit("deadbeef") {
		t.Fatal("commits not marked known after success")
	}

	// 重复上报同 sha：KnownCommit 去重 → 零请求
	if err := ReportCommits(context.Background(), srv.URL, "tok-1", "sess-1", "/work/repo", commits, store); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("dedup: POST calls = %d, want 2", calls)
	}
}

// 上报失败（服务端 5xx）返回错误且不标记 KnownCommit（下轮重试）。
func TestReportCommitsFailureNotMarked(t *testing.T) {
	store := openTestStore(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	err := ReportCommits(context.Background(), srv.URL, "tok", "sess-1", "/work/repo",
		[]Commit{{Sha: "abc1234", Title: "x", Branch: "main", Timestamp: "2026-11-19T10:00:00Z"}}, store)
	if err == nil {
		t.Fatal("want error on 500")
	}
	if store.KnownCommit("abc1234") {
		t.Fatal("failed commit must not be marked known")
	}
}

// zcode 会话的 commit 回读：取已完成的 Bash 调用，输出能解析出 [branch sha] title 的记为一条。
func TestScanZcodeCommits(t *testing.T) {
	root, dbPath := zcodetest.NewDB(t)
	const base = int64(1_795_600_000_000)
	zcodetest.InsertSession(t, dbPath, "s1", "interactive", `C:\work\repo`, base, base, false)
	zcodetest.InsertMessage(t, dbPath, "m1", "s1", base, `{"role":"assistant"}`)
	zcodetest.InsertPart(t, dbPath, "p1", "m1", "s1", base+1000,
		`{"type":"tool","tool":"Bash","state":{"status":"completed","input":{"command":"git commit -m \"feat: x\""},"output":"[main abc1234] feat: x\n 1 file changed"}}`)
	zcodetest.InsertPart(t, dbPath, "p2", "m1", "s1", base+2000,
		`{"type":"tool","tool":"Bash","state":{"status":"error","input":{"command":"git commit -m \"nope\""},"error":"boom"}}`)

	commits, err := scanZcodeCommits(root, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(commits) != 1 {
		t.Fatalf("got %d commits, want 1: %+v", len(commits), commits)
	}
	c := commits[0]
	wantTime := time.UnixMilli(base + 1000).UTC().Format(time.RFC3339)
	if c.Sha != "abc1234" || c.Title != "feat: x" || c.Branch != "main" || c.Timestamp != wantTime {
		t.Errorf("commit = %+v", c)
	}
}
