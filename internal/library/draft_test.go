package library

import (
	"context"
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
