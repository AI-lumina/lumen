package pull

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"lumen/internal/client"
	"lumen/internal/transcript"
)

const testHost = "http://team.example.com:3000"

func timePtr(s string) *time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		panic(err)
	}
	return &t
}

// fixture 是一台隔离的"设备"：假服务器（httptest）+ 临时家目录（里面有 Codex home）
// + 临时状态目录。Fetch 走生产的 client.FetchTranscript——取数与错误翻译是真实链路。
type fixture struct {
	srv     *httptest.Server
	detail  *client.TranscriptDetail // nil = 服务器答 404
	status  int                      // 非 0：服务器照这个状态码答 {"error":"boom"}
	fetches atomic.Int32

	home      string
	codexHome string
	stateDir  string
	work      string // 同步时选的工作目录
	localDirs []string
	repos     map[string]string // 本机目录 → 归一化仓库
	now       time.Time
	threadSeq atomic.Int32

	deps Deps
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{repos: map[string]string{}}
	f.home = t.TempDir()
	f.codexHome = filepath.Join(f.home, ".codex")
	f.stateDir = filepath.Join(f.home, "state")
	f.work = filepath.Join(f.home, "proj")
	for _, d := range []string{f.codexHome, f.stateDir, f.work} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	f.now = time.Date(2026, 12, 10, 12, 0, 0, 0, time.FixedZone("CST", 8*3600))
	f.detail = &client.TranscriptDetail{
		ID: "row-1", Source: "codex", Sha256: "sha-1", Username: "alice",
		Transcript: transcript.UnifiedTranscript{
			V: 1, ID: "orig", Source: transcript.SourceCodex, Timestamp: *timePtr("2026-12-10T03:00:05Z"),
			Messages: []transcript.Message{
				{Type: transcript.MsgUser, Text: "帮我看看 main.go", Timestamp: timePtr("2026-12-10T03:00:00Z"),
					Images: []transcript.ImageRef{{Sha256: "i1"}, {Sha256: "i2"}}},
				{Type: transcript.MsgAgent, Text: "入口在第 12 行", Timestamp: timePtr("2026-12-10T03:00:05Z")},
			},
		},
	}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.fetches.Add(1)
		switch {
		case f.status != 0:
			w.WriteHeader(f.status)
			_, _ = w.Write([]byte(`{"error":"boom"}`))
		case f.detail == nil:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not_found"}`))
		default:
			_ = json.NewEncoder(w).Encode(f.detail)
		}
	}))
	t.Cleanup(f.srv.Close)

	f.deps = Deps{
		Fetch: func(ctx context.Context, _, token, id string) (*client.TranscriptDetail, error) {
			return client.FetchTranscript(ctx, f.srv.URL, token, id)
		},
		CodexHome:     func() (string, error) { return f.codexHome, nil },
		ModelProvider: ReadModelProvider,
		LocalDirs:     func() []string { return f.localDirs },
		ResolveRepo:   func(cwd string) string { return f.repos[cwd] },
		StateDir:      f.stateDir,
		UserHome:      f.home,
		Now:           func() time.Time { return f.now },
		NewThreadID: func() string {
			return fmt.Sprintf("019b0000-0000-4000-8000-%012d", f.threadSeq.Add(1))
		},
	}
	return f
}

func (f *fixture) pull(t *testing.T, id, cwd string) (*Result, error) {
	t.Helper()
	return f.deps.Codex(context.Background(), testHost, "tok", id, cwd)
}

func (f *fixture) preview(t *testing.T, id string) (*Preview, error) {
	t.Helper()
	return f.deps.Preview(context.Background(), testHost, "tok", id)
}

// rolloutFiles 列出 Codex home 下的全部 rollout（临时文件后缀不同，不算）。
func rolloutFiles(t *testing.T, codexHome string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(codexHome, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(path, ".jsonl") {
			out = append(out, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func assertCode(t *testing.T, err error, status int, code, messagePart string) {
	t.Helper()
	var pe *Error
	if !errors.As(err, &pe) {
		t.Fatalf("错误不是 *pull.Error：%v", err)
	}
	if pe.Status != status || pe.Code != code || !strings.Contains(pe.Message, messagePart) {
		t.Fatalf("错误 = %d %s %q，期望 %d %s 且含 %q", pe.Status, pe.Code, pe.Message, status, code, messagePart)
	}
}

func firstLine(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var l struct {
		Type    string         `json:"type"`
		Payload map[string]any `json:"payload"`
	}
	if err := json.Unmarshal([]byte(strings.SplitN(string(data), "\n", 2)[0]), &l); err != nil {
		t.Fatalf("首行不是 JSON：%v", err)
	}
	if l.Type != "session_meta" {
		t.Fatalf("首行应是 session_meta，得到 %s", l.Type)
	}
	return l.Payload
}

func TestCodexInstallsRollout(t *testing.T) {
	f := newFixture(t)
	res, err := f.pull(t, "row-1", f.work)
	if err != nil {
		t.Fatalf("Codex: %v", err)
	}
	const thread = "019b0000-0000-4000-8000-000000000001"
	wantPath := rolloutPath(f.codexHome, thread, *timePtr("2026-12-10T03:00:00Z"), time.Local)
	want := Result{
		ThreadID: thread, Path: wantPath, Cwd: f.work, ResumeCommand: "codex resume " + thread,
		Turns: 1, Messages: 2, ImagesSkipped: 2, Notes: []string{"图片 2 张未同步"},
		SyncedAt: "2026-12-10T12:00:00+08:00",
	}
	if !reflect.DeepEqual(*res, want) {
		t.Fatalf("Result = %+v\n期望 %+v", *res, want)
	}
	if files := rolloutFiles(t, f.codexHome); len(files) != 1 || files[0] != wantPath {
		t.Fatalf("落盘文件 = %v，期望 [%s]", files, wantPath)
	}
	meta := firstLine(t, wantPath)
	if meta["cwd"] != f.work || meta["model_provider"] != "openai" || meta["originator"] != "lumen" || meta["id"] != thread {
		t.Fatalf("session_meta = %v", meta)
	}
	data, err := os.ReadFile(wantPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "<LUMEN SESSION SYNCED>") || !strings.Contains(string(data), "@alice") {
		t.Fatal("文件里应有带原作者的同步标记")
	}
	entries := loadLedger(f.stateDir)
	if len(entries) != 1 || entries[0].Host != testHost || entries[0].TranscriptID != "row-1" ||
		entries[0].Sha256 != "sha-1" || entries[0].ThreadID != thread || entries[0].Path != wantPath {
		t.Fatalf("账本 = %+v", entries)
	}
}

func TestCodexIdempotent(t *testing.T) {
	f := newFixture(t)
	first, err := f.pull(t, "row-1", f.work)
	if err != nil {
		t.Fatal(err)
	}
	again, err := f.pull(t, "row-1", f.work)
	if err != nil || !again.AlreadySynced || again.ThreadID != first.ThreadID {
		t.Fatalf("第二次同步 = %+v, %v（应直接返回第一次的结果）", again, err)
	}
	if n := len(rolloutFiles(t, f.codexHome)); n != 1 {
		t.Fatalf("第二次同步不该写文件，现有 %d 个", n)
	}
	// 上次写的文件被用户删了：当作没同步过，重新写一个（新线程 id）。
	if err := os.Remove(first.Path); err != nil {
		t.Fatal(err)
	}
	third, err := f.pull(t, "row-1", f.work)
	if err != nil || third.AlreadySynced || third.ThreadID == first.ThreadID {
		t.Fatalf("文件被删后再同步 = %+v, %v", third, err)
	}
	if n := len(rolloutFiles(t, f.codexHome)); n != 1 {
		t.Fatalf("应重新写一个文件，现有 %d 个", n)
	}
}

func TestCodexResyncsWhenContentChanged(t *testing.T) {
	f := newFixture(t)
	first, err := f.pull(t, "row-1", f.work)
	if err != nil {
		t.Fatal(err)
	}
	f.detail.Sha256 = "sha-2" // 平台上的会话更新了
	second, err := f.pull(t, "row-1", f.work)
	if err != nil || second.AlreadySynced || second.ThreadID == first.ThreadID {
		t.Fatalf("内容更新后再同步 = %+v, %v", second, err)
	}
	if n := len(rolloutFiles(t, f.codexHome)); n != 2 {
		t.Fatalf("应是两个文件，现有 %d 个", n)
	}
	entries := loadLedger(f.stateDir)
	if len(entries) != 1 || entries[0].Sha256 != "sha-2" {
		t.Fatalf("同一会话在账本里只留最新一条：%+v", entries)
	}
}

func TestCodexNeverOverwrites(t *testing.T) {
	f := newFixture(t)
	path := rolloutPath(f.codexHome, "019b0000-0000-4000-8000-000000000001", *timePtr("2026-12-10T03:00:00Z"), time.Local)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := f.pull(t, "row-1", f.work)
	assertCode(t, err, http.StatusConflict, CodeAlreadyExists, "没有覆盖")
	if data, _ := os.ReadFile(path); string(data) != "mine" {
		t.Fatalf("已有文件被改写了：%q", data)
	}
}

func TestCodexTildePath(t *testing.T) {
	f := newFixture(t)
	res, err := f.pull(t, "row-1", "~"+string(filepath.Separator)+"proj")
	if err != nil {
		t.Fatalf("~ 路径应展开到家目录下：%v", err)
	}
	if res.Cwd != f.work {
		t.Fatalf("Cwd = %q，期望 %q", res.Cwd, f.work)
	}
}

func TestCodexErrorCodes(t *testing.T) {
	t.Run("缺参数", func(t *testing.T) {
		f := newFixture(t)
		_, err := f.pull(t, "row-1", "  ")
		assertCode(t, err, http.StatusBadRequest, CodeBadRequest, "缺少")
	})
	t.Run("目录不存在", func(t *testing.T) {
		f := newFixture(t)
		_, err := f.pull(t, "row-1", filepath.Join(f.home, "nope"))
		assertCode(t, err, http.StatusBadRequest, CodeDirNotFound, "目录不存在")
	})
	t.Run("相对路径", func(t *testing.T) {
		f := newFixture(t)
		_, err := f.pull(t, "row-1", "proj")
		assertCode(t, err, http.StatusBadRequest, CodeDirNotFound, "绝对路径")
	})
	t.Run("不是 Codex 会话", func(t *testing.T) {
		f := newFixture(t)
		f.detail.Source = "claude-code"
		_, err := f.pull(t, "row-1", f.work)
		assertCode(t, err, http.StatusBadRequest, CodeSourceUnsupported, "claude-code")
	})
	t.Run("会话不存在或无权查看", func(t *testing.T) {
		f := newFixture(t)
		f.detail = nil
		_, err := f.pull(t, "row-1", f.work)
		assertCode(t, err, http.StatusNotFound, CodeNotFound, "会话不存在或无权查看")
	})
	t.Run("服务器其他错误", func(t *testing.T) {
		f := newFixture(t)
		f.status = http.StatusInternalServerError
		_, err := f.pull(t, "row-1", f.work)
		assertCode(t, err, http.StatusBadGateway, CodeServerError, "500")
	})
	t.Run("服务器不可达", func(t *testing.T) {
		f := newFixture(t)
		f.srv.Close()
		_, err := f.pull(t, "row-1", f.work)
		assertCode(t, err, http.StatusBadGateway, CodeUnreachable, "连不上服务器")
	})
	t.Run("会话太大", func(t *testing.T) {
		f := newFixture(t)
		old := MaxRolloutBytes
		MaxRolloutBytes = 200
		t.Cleanup(func() { MaxRolloutBytes = old })
		_, err := f.pull(t, "row-1", f.work)
		assertCode(t, err, http.StatusRequestEntityTooLarge, CodeTooLarge, "会话太大")
	})
	t.Run("没有可同步的消息", func(t *testing.T) {
		f := newFixture(t)
		f.detail.Transcript.Messages = nil
		_, err := f.pull(t, "row-1", f.work)
		assertCode(t, err, http.StatusUnprocessableEntity, CodeEmpty, "没有可同步的消息")
	})
	t.Run("本机没有 Codex home", func(t *testing.T) {
		f := newFixture(t)
		if err := os.RemoveAll(f.codexHome); err != nil {
			t.Fatal(err)
		}
		_, err := f.pull(t, "row-1", f.work)
		assertCode(t, err, http.StatusPreconditionFailed, CodeNoCodexHome, "没有检测到 Codex")
		if n := f.fetches.Load(); n != 0 {
			t.Fatalf("目录与 Codex home 的检查应先于取数，实际取了 %d 次", n)
		}
	})
}

func TestCodexLedgerFailureIsNotFatal(t *testing.T) {
	f := newFixture(t)
	// 状态目录的位置放一个文件：账本写不进去。
	if err := os.RemoveAll(f.stateDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.stateDir, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := f.pull(t, "row-1", f.work)
	if err != nil {
		t.Fatalf("账本写失败不算同步失败：%v", err)
	}
	want := []string{"图片 2 张未同步", "同步账本写入失败"}
	if len(res.Notes) != 2 || res.Notes[0] != want[0] || !strings.HasPrefix(res.Notes[1], want[1]) {
		t.Fatalf("Notes = %v", res.Notes)
	}
	if n := len(rolloutFiles(t, f.codexHome)); n != 1 {
		t.Fatalf("会话文件应已到位，现有 %d 个", n)
	}
}

func TestPreview(t *testing.T) {
	f := newFixture(t)
	sep := string(filepath.Separator)
	own := filepath.Join(f.home, "own")
	repoA := filepath.Join(f.home, "a")
	repoB := filepath.Join(f.home, "b")
	repoC := filepath.Join(f.home, "c")
	for _, d := range []string{own, repoA, repoB, repoC} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	const repo = "github.com/team/repo"
	other := "github.com/other/x"
	f.detail.Cwd = strPtr("~" + sep + "own") // 详情里的 cwd 是 ~ 折叠的展示格式
	f.detail.Transcript.Git = &transcript.GitContext{Repo: strPtr(repo)}
	f.localDirs = []string{repoA, own, repoB, repoC, ""} // 最近使用在前
	f.repos = map[string]string{repoA: repo, own: repo, repoB: other, repoC: repo}

	pv, err := f.preview(t, "row-1")
	if err != nil {
		t.Fatalf("Preview: %v", err)
	}
	want := []Suggestion{{Cwd: own, Reason: "own-path"}, {Cwd: repoA, Reason: "same-repo"}, {Cwd: repoC, Reason: "same-repo"}}
	if !pv.Supported || pv.Source != "codex" || pv.Reason != "" || pv.Images != 2 || pv.Synced != nil {
		t.Fatalf("Preview = %+v", pv)
	}
	if !reflect.DeepEqual(pv.Suggestions, want) {
		t.Fatalf("Suggestions = %+v\n期望 %+v（会话原目录在前；同仓库按最近使用；同一目录只留前者）", pv.Suggestions, want)
	}

	// 同步过之后带上账本记录；sha 没变 → current。
	if _, err := f.pull(t, "row-1", f.work); err != nil {
		t.Fatal(err)
	}
	pv, err = f.preview(t, "row-1")
	if err != nil || pv.Synced == nil || !pv.Synced.Current || pv.Synced.ThreadID != "019b0000-0000-4000-8000-000000000001" {
		t.Fatalf("同步后的 Preview = %+v, %v", pv, err)
	}
	// 平台上的会话更新了 → current=false。
	f.detail.Sha256 = "sha-2"
	pv, err = f.preview(t, "row-1")
	if err != nil || pv.Synced == nil || pv.Synced.Current {
		t.Fatalf("会话更新后的 Preview = %+v, %v", pv, err)
	}
}

func TestPreviewUnsupportedAndErrors(t *testing.T) {
	f := newFixture(t)
	f.detail.Source = "claude-code"
	pv, err := f.preview(t, "row-1")
	if err != nil || pv.Supported || pv.Reason != CodeSourceUnsupported || len(pv.Suggestions) != 0 {
		t.Fatalf("非 Codex 会话的 Preview = %+v, %v", pv, err)
	}
	f.detail = nil
	if _, err := f.preview(t, "row-1"); err == nil {
		t.Fatal("会话不存在应报错")
	} else {
		assertCode(t, err, http.StatusNotFound, CodeNotFound, "会话不存在或无权查看")
	}
	_, err = f.deps.Preview(context.Background(), testHost, "tok", "  ")
	assertCode(t, err, http.StatusBadRequest, CodeBadRequest, "缺少")
}

func strPtr(s string) *string { return &s }

// 详情里的 cwd 不一定是 ~ 折叠的：不在上传者家目录下时存的就是绝对路径。
func TestPreviewAbsoluteCwd(t *testing.T) {
	f := newFixture(t)
	f.detail.Cwd = strPtr(filepath.ToSlash(f.work))
	pv, err := f.preview(t, "row-1")
	want := []Suggestion{{Cwd: f.work, Reason: "own-path"}}
	if err != nil || !reflect.DeepEqual(pv.Suggestions, want) {
		t.Fatalf("Suggestions = %+v, %v\n期望 %+v", pv.Suggestions, err, want)
	}
	// 本机不存在：不给建议，也不报错。
	f.detail.Cwd = strPtr(filepath.Join(f.home, "gone"))
	if pv, err = f.preview(t, "row-1"); err != nil || len(pv.Suggestions) != 0 {
		t.Fatalf("不存在的原目录 = %+v, %v", pv.Suggestions, err)
	}
}
