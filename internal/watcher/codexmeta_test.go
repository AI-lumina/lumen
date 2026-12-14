package watcher

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"lumen/internal/transcript"
)

func writeTestFile(t *testing.T, path, body string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// readFixture 读 testdata 下的预压缩 .zst 归档（仓库里只有解压器，测试现压不了）。
func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// statCandidate 按发现阶段的方式取文件的路径 / mtime / 体积。
func statCandidate(t *testing.T, path string) candidate {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return candidate{path: path, mtimeMs: fi.ModTime().UnixMilli(), size: fi.Size()}
}

func resetCodexMetaCache(t *testing.T) {
	t.Helper()
	codexMetaCache.Lock()
	codexMetaCache.entries = map[string]codexMetaEntry{}
	codexMetaCache.Unlock()
}

// subagent 的判定：source 是含 subagent 键的对象、或是字符串 "subagent"；
// "vscode" / "cli" / 缺失都不是。
func TestIsSubagentSource(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{`{"subagent":{"thread_spawn":{"depth":1}}}`, true},
		{`"subagent"`, true},
		{`"vscode"`, false},
		{`"cli"`, false},
		{`{"other":{}}`, false},
		{`{"subagent_review":{}}`, false}, // 只认 subagent 这个键本身
		{`null`, false},
		{``, false},
		{`not json`, false},
	} {
		if got := isSubagentSource(json.RawMessage(tc.raw)); got != tc.want {
			t.Errorf("isSubagentSource(%s) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}

// 文件头解析结果按 (mtime, size) 缓存：没变的文件不再读盘，mtime 或体积变了就重扫。
func TestCodexMetaCache(t *testing.T) {
	resetCodexMetaCache(t)
	path := filepath.Join(t.TempDir(), "rollout-a.jsonl")
	line := func(id string) string {
		return `{"type":"session_meta","payload":{"id":"` + id + `","cwd":"C:/p"}}` + "\n"
	}
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	writeTestFile(t, path, line("one"))
	setMtime(t, path, at)

	m, ok := cachedCodexMeta(statCandidate(t, path))
	if !ok || m.ID != "one" {
		t.Fatalf("first scan = %+v, %v", m, ok)
	}

	// 内容与 mtime 变了：重扫。
	writeTestFile(t, path, line("two"))
	setMtime(t, path, at.Add(time.Second))
	if m, ok = cachedCodexMeta(statCandidate(t, path)); !ok || m.ID != "two" {
		t.Fatalf("after mtime change = %+v, %v, want two", m, ok)
	}

	// mtime 没变、体积变了：同样重扫。
	c := statCandidate(t, path)
	writeTestFile(t, path, line("three"))
	setMtime(t, path, at.Add(time.Second))
	c.size = statCandidate(t, path).size
	if m, ok = cachedCodexMeta(c); !ok || m.ID != "three" {
		t.Fatalf("after size change = %+v, %v, want three", m, ok)
	}

	// (mtime, size) 没变：直接用缓存，不再读盘——文件已经不在了也照常返回。
	os.Remove(path)
	if m, ok = cachedCodexMeta(c); !ok || m.ID != "three" {
		t.Fatalf("cached = %+v, %v, want three without touching the disk", m, ok)
	}
}

// 缓存体积随现存 rollout 数走：本轮没再出现的文件（会话被删、换了扫描目录）
// 在明显超出时被清掉；没超出时不付遍历代价。
func TestPruneCodexMetaCache(t *testing.T) {
	resetCodexMetaCache(t)
	keep := []candidate{{path: filepath.Join(t.TempDir(), "rollout-kept.jsonl")}}
	for i := 0; i < 100; i++ {
		codexMetaCache.entries[filepath.Join(t.TempDir(), "rollout-gone.jsonl")] = codexMetaEntry{}
	}
	codexMetaCache.entries[keep[0].path] = codexMetaEntry{ok: true}
	pruneCodexMetaCache(keep)
	if len(codexMetaCache.entries) != 1 {
		t.Fatalf("after prune: %d entries, want only the current one", len(codexMetaCache.entries))
	}
	if _, ok := codexMetaCache.entries[keep[0].path]; !ok {
		t.Fatal("prune dropped the current file")
	}

	for i := 0; i < 5; i++ {
		codexMetaCache.entries[filepath.Join(t.TempDir(), "rollout-other.jsonl")] = codexMetaEntry{}
	}
	pruneCodexMetaCache(keep)
	if len(codexMetaCache.entries) != 6 {
		t.Fatalf("prune ran although the cache was not oversized: %d entries, want 6", len(codexMetaCache.entries))
	}
}

// ReadCodexSegments 把一个线程的各段按给定顺序拼成一份 JSONL：段间保证换行
// （上一段没有结尾换行时补一个），.zst 归档解压；读不了 / 解压不了要报错，
// 不能静默返回半截。
func TestReadCodexSegments(t *testing.T) {
	dir := t.TempDir()
	a := writeTestFile(t, filepath.Join(dir, "a.jsonl"), `{"a":1}`) // 没有结尾换行
	b := writeTestFile(t, filepath.Join(dir, "b.jsonl"), "{\"b\":2}\n\n")
	top := string(readFixture(t, "codex-commit.jsonl.zst"))
	c := writeTestFile(t, filepath.Join(dir, "c.jsonl.zst"), top)

	data, err := ReadCodexSegments([]string{a, b, c})
	if err != nil {
		t.Fatal(err)
	}
	want := "{\"a\":1}\n{\"b\":2}\n\n" +
		`{"timestamp":"2026-11-19T08:00:00Z","type":"session_meta","payload":{"id":"8a9b0c1d-2e3f-4a5b-8c7d-9e0f1a2b3c4d","cwd":"C:/work/archive","source":"vscode"}}` + "\n" +
		`{"timestamp":"2026-11-19T08:00:05Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"c-zst","arguments":"{\"cmd\":\"git commit -m 'feat: zst'\"}"}}` + "\n"
	if string(data) != want {
		t.Fatalf("merged =\n%q\nwant\n%q", data, want)
	}

	if _, err := ReadCodexSegments([]string{a, filepath.Join(dir, "nope.jsonl")}); err == nil {
		t.Fatal("missing segment: want an error")
	}
	bad := writeTestFile(t, filepath.Join(dir, "bad.jsonl.zst"), "not a zstd frame")
	if _, err := ReadCodexSegments([]string{bad}); err == nil {
		t.Fatal("corrupt archive: want an error")
	}
	if _, ok := scanCodexMeta(bad); ok {
		t.Fatal("scanCodexMeta on a corrupt archive = ok")
	}
}

// CodexThreadFiles：给出线程里任意一段的路径，返回该线程的全部段（时间顺序，
// 与 mtime 无关）；别的线程与 subagent 不混进来；subagent / 读不出线程 id /
// 不存在的路径原样返回。
func TestCodexThreadFiles(t *testing.T) {
	const thread = "8a9b0c1d-2e3f-4a5b-8c7d-9e0f1a2b3c4d"
	sessions := filepath.Join(t.TempDir(), ".codex", "sessions", "2026", "11", "19")
	if err := os.MkdirAll(sessions, 0o755); err != nil {
		t.Fatal(err)
	}
	meta := func(id, ts string) string {
		return `{"timestamp":"` + ts + `","type":"session_meta","payload":{"id":"` + id + `","cwd":"C:/p","source":"vscode"}}` + "\n"
	}
	// 段一 07:00 起（.jsonl，mtime 故意更晚），段二 08:00 起（.zst 归档）
	seg1 := writeTestFile(t, filepath.Join(sessions, "rollout-2026-11-19T07-00-00-"+thread+".jsonl"), meta(thread, "2026-11-19T07:00:00Z"))
	seg2 := writeTestFile(t, filepath.Join(sessions, "rollout-2026-11-19T08-00-00-"+thread+"_00000001-0000-7000-8000-000000000000.jsonl.zst"),
		string(readFixture(t, "codex-top.jsonl.zst")))
	base := time.Date(2026, 11, 19, 9, 0, 0, 0, time.UTC)
	setMtime(t, seg1, base.Add(time.Hour))
	setMtime(t, seg2, base)

	writeTestFile(t, filepath.Join(sessions, "rollout-2026-11-19T07-30-00-11111111-2222-3333-4444-555555555555.jsonl"),
		meta("11111111-2222-3333-4444-555555555555", "2026-11-19T07:30:00Z"))
	sub := writeTestFile(t, filepath.Join(sessions, "rollout-2026-11-19T08-30-00-0f1e2d3c-4b5a-4968-8777-66554433a2b1.jsonl"),
		`{"timestamp":"2026-11-19T08:30:00Z","type":"session_meta","payload":{"id":"0f1e2d3c-4b5a-4968-8777-66554433a2b1","session_id":"`+thread+`","cwd":"C:/p","source":{"subagent":{"thread_spawn":{"parent_thread_id":"`+thread+`","depth":1}}}}}`+"\n")

	for _, from := range []string{seg1, seg2} {
		got, err := CodexThreadFiles(from)
		if err != nil {
			t.Fatalf("CodexThreadFiles(%s): %v", from, err)
		}
		if !reflect.DeepEqual(got, []string{seg1, seg2}) {
			t.Fatalf("CodexThreadFiles(%s) = %v, want the thread's two segments in time order", filepath.Base(from), got)
		}
	}

	for _, path := range []string{
		sub,
		writeTestFile(t, filepath.Join(t.TempDir(), "notes.jsonl"), `{"type":"user"}`+"\n"),
		filepath.Join(sessions, "rollout-2026-11-19T09-00-00-00000000-0000-7000-8000-000000000000.jsonl"), // 不存在
	} {
		got, err := CodexThreadFiles(path)
		if err != nil || !reflect.DeepEqual(got, []string{path}) {
			t.Fatalf("CodexThreadFiles(%s) = %v, %v; want [%s] itself", filepath.Base(path), got, err, filepath.Base(path))
		}
	}
}

// CodexSubagentIDs 只返回 subagent 线程的 id（.jsonl 与 .zst 归档都算），去重、
// 按字典序；顶层线程不在其中。目录不存在是空结果而非错误。
func TestCodexSubagentIDs(t *testing.T) {
	codexDir := filepath.Join(t.TempDir(), ".codex")
	sessions := filepath.Join(codexDir, "sessions", "2026", "11", "19")
	if err := os.MkdirAll(sessions, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(sessions, "rollout-2026-11-19T11-00-00-0f1e2d3c-4b5a-4968-8777-66554433a2b1.jsonl"),
		`{"type":"session_meta","payload":{"id":"0f1e2d3c-4b5a-4968-8777-66554433a2b1","cwd":"C:/p","source":{"subagent":{}}}}`+"\n")
	writeTestFile(t, filepath.Join(sessions, "rollout-2026-11-19T11-30-00-aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee.jsonl.zst"),
		string(readFixture(t, "codex-subagent.jsonl.zst")))
	writeTestFile(t, filepath.Join(sessions, "rollout-2026-11-19T10-00-00-8a9b0c1d-2e3f-4a5b-8c7d-9e0f1a2b3c4d.jsonl"),
		`{"type":"session_meta","payload":{"id":"8a9b0c1d-2e3f-4a5b-8c7d-9e0f1a2b3c4d","cwd":"C:/p","source":"vscode"}}`+"\n")

	ids, err := CodexSubagentIDs(codexDir)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"0f1e2d3c-4b5a-4968-8777-66554433a2b1", "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("ids = %v, want %v", ids, want)
	}

	if ids, err = CodexSubagentIDs(filepath.Join(t.TempDir(), "nope")); err != nil || len(ids) != 0 {
		t.Fatalf("missing dir: ids = %v, err = %v; want none", ids, err)
	}
}

// 端到端：一个 Codex 线程的会话分散在两段 rollout 里，经 processReady 上传的是
// 拼接后的整线程——两段的消息都在、顺序对，「开始」是首段的时间。只传后一段会
// 让开始时间漂移到续接时刻，并丢掉之前的内容。
func TestProcessReadyMergesCodexThreadSegments(t *testing.T) {
	const thread = "7f9d3a2b-1c2d-3e4f-5a6b-7c8d9e0f1a2b"
	userMsg := func(ts, text string) string {
		return `{"timestamp":"` + ts + `","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"` + text + `"}]}}`
	}
	sessions := filepath.Join(t.TempDir(), ".codex", "sessions", "2026", "11", "29")
	if err := os.MkdirAll(sessions, 0o755); err != nil {
		t.Fatal(err)
	}
	seg1 := writeTempIn(t, sessions, "rollout-2026-11-29T10-32-21-"+thread+".jsonl", []string{
		`{"timestamp":"2026-11-29T02:32:21Z","type":"session_meta","payload":{"id":"` + thread + `","cwd":"C:/work/repo","source":"vscode"}}`,
		userMsg("2026-11-29T02:35:07Z", "first question"),
	})
	seg2 := writeTempIn(t, sessions, "rollout-2026-11-29T10-32-21-"+thread+"_01a23516-0000-7000-8000-000000000000.jsonl", []string{
		`{"timestamp":"2026-12-02T04:49:35Z","type":"session_meta","payload":{"id":"` + thread + `","cwd":"C:/work/repo","source":"vscode"}}`,
		userMsg("2026-12-02T04:50:00Z", "follow-up"),
	})

	var mu sync.Mutex
	var got transcript.UnifiedTranscript
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/ingest" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if err := r.ParseMultipartForm(8 << 20); err != nil {
			t.Errorf("parse multipart: %v", err)
			return
		}
		mu.Lock()
		err := json.Unmarshal([]byte(r.FormValue("unifiedTranscript")), &got)
		mu.Unlock()
		if err != nil {
			t.Errorf("decode transcript: %v", err)
		}
		_, _ = w.Write([]byte(`{"id":"db1","status":"created"}`))
	}))
	defer srv.Close()

	cfg := Config{ServerURL: srv.URL, Token: "tok", Quiet: true}
	f := DiscoveredFile{
		Path:      seg1,
		Source:    transcript.SourceCodex,
		SessionID: thread,
		Cwd:       "C:/work/repo",
		Segments:  []string{seg1, seg2},
	}
	if err := processReady(context.Background(), cfg, openTestStore(t), f); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	if got.ID != thread {
		t.Fatalf("uploaded id = %q, want the thread id", got.ID)
	}
	if len(got.Messages) != 2 ||
		got.Messages[0].Text != "first question" || got.Messages[1].Text != "follow-up" {
		t.Fatalf("uploaded messages = %+v, want both segments' messages in order", got.Messages)
	}
	start, last := got.SessionTimes()
	if want := time.Date(2026, 11, 29, 2, 35, 7, 0, time.UTC); !start.Equal(want) {
		t.Fatalf("start = %s, want %s (首段的消息时间)", start, want)
	}
	if want := time.Date(2026, 12, 2, 4, 50, 0, 0, time.UTC); !last.Equal(want) {
		t.Fatalf("last = %s, want %s (末段的消息时间)", last, want)
	}
}

func writeTempIn(t *testing.T, dir, name string, lines []string) string {
	t.Helper()
	return writeTestFile(t, filepath.Join(dir, name), strings.Join(lines, "\n")+"\n")
}
