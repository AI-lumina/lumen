package watcher

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"lumen/internal/transcript"
)

func testTranscript() *transcript.UnifiedTranscript {
	repo := "github.com/owner/repo"
	return &transcript.UnifiedTranscript{
		V:        1,
		ID:       "sess-1",
		Source:   transcript.SourceClaudeCode,
		Git:      &transcript.GitContext{Repo: &repo},
		Cwd:      strPtr("/work/repo"),
		Messages: []transcript.Message{{Type: transcript.MsgUser, Text: "hi"}},
	}
}

func strPtr(s string) *string { return &s }

// httptest 假服务端按 M1 ingest 协议断言：Bearer 头、sha256 字段=transcript JSON 的
// sha、unifiedTranscript 字段、blob:<sha> 文件字段；返回 {"id","status"}。
func TestUploadBuildsMultipart(t *testing.T) {
	var (
		gotAuth       string
		gotPath       string
		gotMethod     string
		gotSha        string
		gotTranscript string
		gotBlobKey    string
		gotBlobBody   []byte
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead && strings.HasPrefix(r.URL.Path, "/api/blobs/") {
			w.WriteHeader(http.StatusNotFound) // HEAD 去重探测：服务端尚无该 blob
			return
		}
		gotMethod, gotPath = r.Method, r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		if err := r.ParseMultipartForm(16 << 20); err != nil {
			t.Errorf("parse multipart: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		gotSha = r.FormValue("sha256")
		gotTranscript = r.FormValue("unifiedTranscript")
		for key := range r.MultipartForm.File {
			gotBlobKey = key
			f, err := r.MultipartForm.File[key][0].Open()
			if err != nil {
				t.Errorf("open blob part: %v", err)
				return
			}
			gotBlobBody, _ = io.ReadAll(f)
			f.Close()
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"x","status":"created"}`))
	}))
	defer srv.Close()

	tr := testTranscript()
	wantBody, err := json.Marshal(tr)
	if err != nil {
		t.Fatal(err)
	}
	wantSha := sha256.Sum256(wantBody)
	wantShaHex := hex.EncodeToString(wantSha[:])

	blob := []byte("\x89PNG fake image bytes")
	blobSum := sha256.Sum256(blob)
	wantBlobShaHex := hex.EncodeToString(blobSum[:])

	res, err := Upload(context.Background(), srv.URL, "tok-123", tr, map[string][]byte{hex.EncodeToString(blobSum[:]): blob})
	if err != nil {
		t.Fatal(err)
	}
	if res.ID != "x" || res.Status != "created" {
		t.Fatalf("result = %+v, want {x created}", res)
	}
	if gotMethod != http.MethodPost || gotPath != "/api/ingest" {
		t.Fatalf("request = %s %s, want POST /api/ingest", gotMethod, gotPath)
	}
	if gotAuth != "Bearer tok-123" {
		t.Fatalf("auth = %q, want %q", gotAuth, "Bearer tok-123")
	}
	if gotSha != wantShaHex {
		t.Fatalf("sha256 field = %q, want %q", gotSha, wantShaHex)
	}
	if gotTranscript != string(wantBody) {
		t.Fatalf("unifiedTranscript field mismatch:\n got %s\nwant %s", gotTranscript, wantBody)
	}
	if gotBlobKey != "blob:"+wantBlobShaHex {
		t.Fatalf("blob part key = %q, want %q", gotBlobKey, "blob:"+wantBlobShaHex)
	}
	if string(gotBlobBody) != string(blob) {
		t.Fatalf("blob body = %q, want %q", gotBlobBody, blob)
	}
}

// 服务端非 200 时返回错误（带状态码与响应片段），不再解析结果。
func TestUploadServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer srv.Close()

	_, err := Upload(context.Background(), srv.URL, "bad-token", testTranscript(), nil)
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("err = %v, want 401 failure", err)
	}
}

// tr.Git.Repo 为空时按 cwd 的 .git/config origin 归一化填充；已设置时不动。
func TestUploadFillsRepoFromGitConfig(t *testing.T) {
	dir := t.TempDir()
	gitDir := filepath.Join(dir, ".git")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	config := "[core]\n\trepositoryformatversion = 0\n[remote \"origin\"]\n\turl = git@github.com:Owner/Repo.git\n"
	if err := os.WriteFile(filepath.Join(gitDir, "config"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseMultipartForm(16 << 20)
		var got transcript.UnifiedTranscript
		if err := json.Unmarshal([]byte(r.FormValue("unifiedTranscript")), &got); err != nil {
			t.Errorf("decode transcript: %v", err)
		}
		if got.Git == nil || got.Git.Repo == nil || *got.Git.Repo != "github.com/owner/repo" {
			t.Errorf("git.repo = %v, want github.com/owner/repo", got.Git)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"x","status":"created"}`))
	}))
	defer srv.Close()

	tr := testTranscript()
	tr.Git = &transcript.GitContext{}
	tr.Cwd = &dir
	if _, err := Upload(context.Background(), srv.URL, "tok", tr, nil); err != nil {
		t.Fatal(err)
	}
	if tr.Git.Repo == nil || *tr.Git.Repo != "github.com/owner/repo" {
		t.Fatalf("transcript git repo not filled: %+v", tr.Git)
	}
}

// chdirGitTree 造一个带 origin remote 的 git 树并把测试进程 chdir 进其深层
// 子目录，用于验证 tilde / 相对路径不会向上误命中仓库（Important 1 回归钉）。
func chdirGitTree(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	config := "[remote \"origin\"]\n\turl = git@github.com:Owner/Repo.git\n"
	if err := os.WriteFile(filepath.Join(dir, ".git", "config"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	inner := filepath.Join(dir, "deep", "nested")
	if err := os.MkdirAll(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(inner)
}

// tilde 折叠的 cwd 绝不能参与 repo 归属：Abs 后会落在进程 cwd 附近，向上找
// .git 会命中 watcher 进程所在仓库 → 本应私有的会话被归到错误仓库。
func TestUploadTildeCwdStaysPrivate(t *testing.T) {
	chdirGitTree(t)

	var gotRepo *string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseMultipartForm(16 << 20)
		var got transcript.UnifiedTranscript
		if err := json.Unmarshal([]byte(r.FormValue("unifiedTranscript")), &got); err != nil {
			t.Errorf("decode transcript: %v", err)
		}
		if got.Git != nil {
			gotRepo = got.Git.Repo
		}
		_, _ = w.Write([]byte(`{"id":"x","status":"created"}`))
	}))
	defer srv.Close()

	cwd := "~/work/secret"
	tr := &transcript.UnifiedTranscript{
		V:        1,
		ID:       "sess-1",
		Source:   transcript.SourceClaudeCode,
		Git:      &transcript.GitContext{},
		Cwd:      &cwd,
		Messages: []transcript.Message{{Type: transcript.MsgUser, Text: "hi"}},
	}
	if _, err := Upload(context.Background(), srv.URL, "tok", tr, nil); err != nil {
		t.Fatal(err)
	}
	if gotRepo != nil {
		t.Fatalf("tilde cwd must stay private, got repo %q", *gotRepo)
	}
}

// ResolveRepoID 直接拒绝 tilde 路径（settings 过滤等调用方同样受保护）。
func TestResolveRepoIDTildeReturnsNil(t *testing.T) {
	chdirGitTree(t)
	if got := ResolveRepoID("~/work/secret"); got != nil {
		t.Fatalf("tilde cwd: got %q, want nil", *got)
	}
	if got := ResolveRepoID("~"); got != nil {
		t.Fatalf("bare tilde: got %q, want nil", *got)
	}
}

// converter 产出的 repo（codex repository_url）经 fillGitRepo 时统一小写，
// 与 watcher parseRemoteURL 的输出对齐，避免服务端 UNIQUE BINARY 分裂。
func TestFillGitRepoNormalizesRepoCase(t *testing.T) {
	tr := &transcript.UnifiedTranscript{
		ID:  "sess-1",
		Git: &transcript.GitContext{Repo: strPtr("GitHub.com/Owner/Repo")},
		Cwd: strPtr("/work/x"),
	}
	fillGitRepo(tr)
	if tr.Git.Repo == nil || *tr.Git.Repo != "github.com/owner/repo" {
		t.Fatalf("repo = %v, want github.com/owner/repo", tr.Git.Repo)
	}
}

// ResolveRepoID：SSH/HTTPS URL 归一化（小写 host/owner/repo，去 .git 后缀）；
// 无 origin / 非 git 目录返回 nil。
func TestResolveRepoID(t *testing.T) {
	cases := []struct {
		name   string
		config string
		want   string
	}{
		{"ssh", "[remote \"origin\"]\n\turl = git@github.com:Owner/Repo.git\n", "github.com/owner/repo"},
		{"ssh-no-git-suffix", "[remote \"origin\"]\n\turl = git@gitlab.com:group/sub/repo\n", "gitlab.com/group/sub/repo"},
		{"https", "[remote \"origin\"]\n\turl = https://GitHub.com/Owner/Repo.git\n", "github.com/owner/repo"},
		{"no-origin", "[remote \"upstream\"]\n\turl = git@github.com:o/r.git\n", ""},
		{"empty-config", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, ".git", "config"), []byte(tc.config), 0o644); err != nil {
				t.Fatal(err)
			}
			got := ResolveRepoID(dir)
			switch {
			case tc.want == "" && got != nil:
				t.Fatalf("ResolveRepoID = %q, want nil", *got)
			case tc.want != "" && (got == nil || *got != tc.want):
				t.Fatalf("ResolveRepoID = %v, want %q", got, tc.want)
			}
		})
	}

	// 完全没有 .git 的目录
	if got := ResolveRepoID(t.TempDir()); got != nil {
		t.Fatalf("no-git dir: got %q, want nil", *got)
	}

	// 从子目录向上定位 git 根
	outer := t.TempDir()
	if err := os.MkdirAll(filepath.Join(outer, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outer, ".git", "config"), []byte("[remote \"origin\"]\n\turl = git@github.com:owner/repo.git\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(outer, "a", "b")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := ResolveRepoID(nested); got == nil || *got != "github.com/owner/repo" {
		t.Fatalf("nested cwd: got %v, want github.com/owner/repo", got)
	}
}

// HEAD 去重（旧服务端：没有批量端点，回退逐个 HEAD）：服务端已有的 blob
// （HEAD /api/blobs/<sha> 200）跳过上传，不存在的（404/其他）保留；multipart 文件
// 字段只含需上传的部分。
func TestUploadSkipsExistingBlobs(t *testing.T) {
	blobA := []byte("blob-a-bytes")
	blobB := []byte("blob-b-bytes")
	sumA := sha256.Sum256(blobA)
	sumB := sha256.Sum256(blobB)
	shaA, shaB := hex.EncodeToString(sumA[:]), hex.EncodeToString(sumB[:])

	var mu sync.Mutex
	headHits := map[string]bool{}
	batchHits := 0
	var postedFiles []string
	postedBodies := map[string][]byte{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodHead:
			sha := strings.TrimPrefix(r.URL.Path, "/api/blobs/")
			mu.Lock()
			headHits[sha] = true
			mu.Unlock()
			if sha == shaA {
				w.WriteHeader(http.StatusOK)
			} else {
				w.WriteHeader(http.StatusNotFound)
			}
		case http.MethodPost:
			if r.URL.Path == "/api/blobs/exists" {
				// 旧服务端：不认识批量端点
				mu.Lock()
				batchHits++
				mu.Unlock()
				w.WriteHeader(http.StatusNotFound)
				return
			}
			if err := r.ParseMultipartForm(16 << 20); err != nil {
				t.Errorf("parse multipart: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			mu.Lock()
			for key := range r.MultipartForm.File {
				postedFiles = append(postedFiles, key)
				f, err := r.MultipartForm.File[key][0].Open()
				if err != nil {
					t.Errorf("open blob part: %v", err)
					mu.Unlock()
					return
				}
				postedBodies[key], _ = io.ReadAll(f)
				f.Close()
			}
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"x","status":"created"}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()

	res, err := Upload(context.Background(), srv.URL, "tok", testTranscript(),
		map[string][]byte{shaA: blobA, shaB: blobB})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "created" {
		t.Fatalf("status = %q", res.Status)
	}
	if batchHits != 1 {
		t.Fatalf("batch probe hits = %d, want 1 (tried first, then fell back)", batchHits)
	}
	if !headHits[shaA] || !headHits[shaB] {
		t.Fatalf("HEAD probes missing: %v", headHits)
	}
	if len(postedFiles) != 1 || postedFiles[0] != "blob:"+shaB {
		t.Fatalf("posted file fields = %v, want only blob:%s", postedFiles, shaB)
	}
	if string(postedBodies["blob:"+shaB]) != string(blobB) {
		t.Fatalf("blob body = %q, want %q", postedBodies["blob:"+shaB], blobB)
	}
}

// 新服务端：一次 POST /api/blobs/exists 问完，不再逐个 HEAD。
func TestUploadSkipsExistingBlobsBatch(t *testing.T) {
	blobA := []byte("blob-a-bytes")
	blobB := []byte("blob-b-bytes")
	sumA := sha256.Sum256(blobA)
	sumB := sha256.Sum256(blobB)
	shaA, shaB := hex.EncodeToString(sumA[:]), hex.EncodeToString(sumB[:])

	var asked []string
	var postedFiles []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodHead:
			t.Errorf("HEAD probe %s: batch endpoint should have answered", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodPost && r.URL.Path == "/api/blobs/exists":
			var req transcript.BlobExistsRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode batch request: %v", err)
			}
			asked = append(asked, req.Shas...)
			w.Header().Set("Content-Type", "application/json")
			// 多报一个没被问到的 sha：客户端不许因此少传
			fmt.Fprintf(w, `{"existing":[%q,"deadbeef"]}`, shaA)
		case r.Method == http.MethodPost:
			r.ParseMultipartForm(16 << 20)
			for key := range r.MultipartForm.File {
				postedFiles = append(postedFiles, key)
			}
			w.Write([]byte(`{"id":"x","status":"created"}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()

	res, err := Upload(context.Background(), srv.URL, "tok", testTranscript(),
		map[string][]byte{shaA: blobA, shaB: blobB})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "created" {
		t.Fatalf("status = %q", res.Status)
	}
	if len(asked) != 2 {
		t.Fatalf("batch asked %v, want both shas", asked)
	}
	if len(postedFiles) != 1 || postedFiles[0] != "blob:"+shaB {
		t.Fatalf("posted file fields = %v, want only blob:%s", postedFiles, shaB)
	}
}

// blobExistsBatch 的失败口径：端点不可用 / 响应坏了一律 ok=false，让调用方回退 HEAD。
func TestBlobExistsBatchFailures(t *testing.T) {
	sha := strings.Repeat("ab", 32)
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"old server 404", http.StatusNotFound, ""},
		{"old server 405", http.StatusMethodNotAllowed, ""},
		{"server error", http.StatusInternalServerError, `{"error":"internal"}`},
		{"garbage json", http.StatusOK, `{"existing":[`},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			w.Write([]byte(tc.body))
		}))
		if _, ok := blobExistsBatch(context.Background(), srv.URL, "tok", []string{sha}); ok {
			t.Errorf("%s: ok = true, want false", tc.name)
		}
		srv.Close()
	}
	if _, ok := blobExistsBatch(context.Background(), "http://127.0.0.1:1", "tok", []string{sha}); ok {
		t.Error("connection refused: ok = true, want false")
	}
	if _, ok := blobExistsBatch(context.Background(), "", "tok", []string{sha}); ok {
		t.Error("empty shas: ok = true, want false")
	}
	if _, ok := blobExistsBatch(context.Background(), "", "tok", make([]string, transcript.BlobExistsMaxShas+1)); ok {
		t.Error("too many shas: ok = true, want false")
	}
}

// 端到端：含图片的 codex 会话文件经 processReady 上传后，假服务器收到的
// ingest multipart 带对应 blob:<sha> 文件字段（watch.go 把转换结果 Blobs
// 接进 Upload），且 transcript JSON 里的 images 引用与服务端收到的 sha 一致。
func TestProcessReadyCarriesBlobs(t *testing.T) {
	const pngB64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="
	var mu sync.Mutex
	var blobKeys []string
	blobBytes := map[string][]byte{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodHead && strings.HasPrefix(r.URL.Path, "/api/blobs/"):
			w.WriteHeader(http.StatusNotFound) // 服务端尚无该 blob
		case r.Method == http.MethodPost && r.URL.Path == "/api/ingest":
			if err := r.ParseMultipartForm(16 << 20); err != nil {
				t.Errorf("parse multipart: %v", err)
				return
			}
			mu.Lock()
			for key := range r.MultipartForm.File {
				blobKeys = append(blobKeys, key)
				f, _ := r.MultipartForm.File[key][0].Open()
				blobBytes[key], _ = io.ReadAll(f)
				f.Close()
			}
			mu.Unlock()
			_, _ = w.Write([]byte(`{"id":"db1","status":"created"}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	file := writeTemp(t, []string{
		`{"timestamp":"2026-11-19T10:00:00Z","type":"session_meta","payload":{"id":"sess-img","cwd":"C:/work/repo","git":{"branch":"main"}}}`,
		`{"timestamp":"2026-11-19T10:00:01Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"look"},{"type":"input_image","image_url":"data:image/png;base64,` + pngB64 + `"}]}}`,
	})

	store := openTestStore(t)
	cfg := Config{ServerURL: srv.URL, Token: "tok", Quiet: true}
	f := DiscoveredFile{Path: file, Source: transcript.SourceCodex, SessionID: "sess-img", Cwd: "C:/work/repo"}

	if err := processReady(context.Background(), cfg, store, f); err != nil {
		t.Fatal(err)
	}
	if len(blobKeys) != 1 {
		t.Fatalf("blob file fields = %v, want exactly one", blobKeys)
	}
	sum := sha256.Sum256(blobBytes[blobKeys[0]])
	shaHex := hex.EncodeToString(sum[:])
	if blobKeys[0] != "blob:"+shaHex {
		t.Fatalf("blob key %q does not match content sha %s", blobKeys[0], shaHex)
	}
}

// F1 回归：blob part 的 Content-Type 必须来自 transcript 引用的 mediaType，
// 否则服务端归一化成 octet-stream，图片点击放大变成强制下载。
func TestUploadSetsBlobContentType(t *testing.T) {
	sha := strings.Repeat("ab", 32)
	mediaType := "image/png"
	payload := []byte("fakepng")

	var gotCT string
	var seenPart bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.WriteHeader(404)
			return
		}
		if r.URL.Path != "/api/ingest" {
			w.WriteHeader(404)
			return
		}
		r.ParseMultipartForm(10 << 20)
		for key := range r.MultipartForm.File {
			if strings.HasPrefix(key, "blob:") {
				seenPart = true
				fh := r.MultipartForm.File[key][0]
				gotCT = fh.Header.Get("Content-Type")
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id":"row-1","status":"created"}`))
	}))
	defer srv.Close()

	tr := &transcript.UnifiedTranscript{
		V: 1, ID: "img-ct", Source: transcript.SourceCodex,
		Timestamp: time.Now(),
		Messages: []transcript.Message{{
			Type:   transcript.MsgUser,
			Images: []transcript.ImageRef{{Sha256: sha, MediaType: mediaType}},
		}},
	}
	res, err := Upload(context.Background(), srv.URL, "tok", tr, map[string][]byte{sha: payload})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "created" {
		t.Fatalf("status %q", res.Status)
	}
	if !seenPart {
		t.Fatal("no blob part seen")
	}
	if gotCT != mediaType {
		t.Fatalf("blob part CT = %q, want %q", gotCT, mediaType)
	}
}

// 上传超时按请求体体积放宽：基础 10s；超过 5MB 的部分每 MB 加 1s；封顶 120s。
func TestUploadTimeoutForBodySize(t *testing.T) {
	cases := []struct {
		name  string
		bytes int
		want  time.Duration
	}{
		{"empty", 0, 10 * time.Second},
		{"5MB boundary", 5 << 20, 10 * time.Second},
		{"just over 5MB", 6<<20 + 1, 11 * time.Second},
		{"largest zcode session ~23.5MB", 23<<20 + 1<<19, 28 * time.Second},
		{"capped", 1 << 30, 120 * time.Second},
	}
	for _, c := range cases {
		if got := uploadTimeoutFor(c.bytes); got != c.want {
			t.Errorf("%s: uploadTimeoutFor(%d) = %s, want %s", c.name, c.bytes, got, c.want)
		}
	}
}
