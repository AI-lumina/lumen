package update

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestEndToEndMockFeedDownloadExtractAndSwap(t *testing.T) {
	oldBinary := []byte("lumen-v0.2.0-old-binary")
	newBinary := []byte("lumen-v0.3.0-new-binary-payload")
	userDefaults := []byte(`{"serverURL":"https://team-custom.internal"}`)
	releaseDefaults := []byte(`{"serverURL":"https://release-default.example"}`)

	zipBytes := makeTestZip(t, map[string][]byte{
		"lumen.exe":     newBinary,
		"defaults.json": releaseDefaults,
	})
	wantSHA := sha256Hex(zipBytes)

	const assetName = "lumen-v0.3.0-win64.zip"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		switch r.URL.Path {
		case "/feed":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(Release{
				Version: "0.3.0",
				Tag:     "v0.3.0",
				Notes:   "## v0.3.0\n- 本地 mock 更新源端到端验收",
				URL:     base + "/releases/v0.3.0",
				Assets: map[string]Asset{
					assetName: {
						Name:   assetName,
						URL:    base + "/download/" + assetName,
						Size:   int64(len(zipBytes)),
						SHA256: wantSHA,
					},
				},
			})
		case "/download/" + assetName:
			w.Header().Set("Content-Type", "application/zip")
			_, _ = w.Write(zipBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Setenv("LUMEN_UPDATE_FEED", srv.URL+"/feed")
	t.Setenv("LUMEN_UPDATE_REPO", "")

	oldCanStart := canStart
	oldCacheDir := stageCacheDir
	cacheRoot := t.TempDir()
	canStart = func(string) error { return nil }
	stageCacheDir = func() (string, error) { return cacheRoot, nil }
	t.Cleanup(func() {
		canStart = oldCanStart
		stageCacheDir = oldCacheDir
		trialled.mu.Lock()
		trialled.path = ""
		trialled.mu.Unlock()
	})

	installDir := t.TempDir()
	exe := filepath.Join(installDir, "lumen.exe")
	defaultsPath := filepath.Join(installDir, "defaults.json")
	if err := os.WriteFile(exe, oldBinary, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(defaultsPath, userDefaults, 0o644); err != nil {
		t.Fatal(err)
	}

	var steps []string
	var lastDone, lastTotal int64
	ctx := WithStep(context.Background(), func(step string) {
		steps = append(steps, step)
	})
	ctx = WithProgress(ctx, func(done, total int64) {
		lastDone, lastTotal = done, total
	})

	rel, err := Latest(ctx)
	if err != nil {
		t.Fatalf("Latest: %v", err)
	}
	if rel.Version != "0.3.0" || rel.Tag != "v0.3.0" {
		t.Fatalf("release version/tag = %q/%q, want 0.3.0/v0.3.0", rel.Version, rel.Tag)
	}
	if !Newer(rel.Version, "v0.2.0") {
		t.Fatalf("expected Newer(%q, %q) to be true", rel.Version, "v0.2.0")
	}

	staged, err := StageBinaryFor(ctx, rel, exe, "windows", "amd64")
	if err != nil {
		t.Fatalf("StageBinaryFor: %v", err)
	}
	if lastDone != int64(len(zipBytes)) || lastTotal != int64(len(zipBytes)) {
		t.Fatalf("progress = (%d, %d), want (%d, %d)", lastDone, lastTotal, len(zipBytes), len(zipBytes))
	}
	for _, wantStep := range []string{StepDownload, StepVerify, StepUnpack} {
		if !slices.Contains(steps, wantStep) {
			t.Fatalf("expected step %q in %v", wantStep, steps)
		}
	}
	if _, err := os.Stat(staged + ".zip"); !os.IsNotExist(err) {
		t.Fatalf("expected temporary zip %s removed after extract", staged+".zip")
	}

	oldPath, err := InstallBinaryAside(staged, exe)
	if err != nil {
		t.Fatalf("InstallBinaryAside: %v", err)
	}
	if runtime.GOOS == "windows" {
		if oldPath == "" {
			t.Fatal("expected non-empty oldPath on windows")
		}
		gotOld, err := os.ReadFile(oldPath)
		if err != nil || !bytes.Equal(gotOld, oldBinary) {
			t.Fatalf("old backup content = %q (err=%v), want %q", gotOld, err, oldBinary)
		}
	}

	gotExe, err := os.ReadFile(exe)
	if err != nil || !bytes.Equal(gotExe, newBinary) {
		t.Fatalf("updated exe content = %q (err=%v), want %q", gotExe, err, newBinary)
	}
	gotDefaults, err := os.ReadFile(defaultsPath)
	if err != nil || !bytes.Equal(gotDefaults, userDefaults) {
		t.Fatalf("defaults.json = %q (err=%v), want %q", gotDefaults, err, userDefaults)
	}

	RemoveOld(exe)
	RemoveStaleStage(exe)

	assertNoUpdateLeftovers(t, installDir, cacheStageFor(exe))
}

func TestEndToEndMockFeedTamperedZipRejected(t *testing.T) {
	oldBinary := []byte("lumen-v0.2.0-intact-binary")
	userDefaults := []byte(`{"serverURL":"https://team-custom.internal"}`)

	goodZip := makeTestZip(t, map[string][]byte{
		"lumen.exe":     []byte("lumen-v0.3.0-legit-binary"),
		"defaults.json": []byte(`{"serverURL":"https://release-default.example"}`),
	})
	wantSHA := sha256Hex(goodZip)

	tamperedZip := append([]byte(nil), goodZip...)
	tamperedZip[len(tamperedZip)-1] ^= 0xff

	const assetName = "lumen-v0.3.0-win64.zip"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		switch r.URL.Path {
		case "/feed":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(Release{
				Version: "0.3.0",
				Tag:     "v0.3.0",
				Notes:   "tampered zip test",
				URL:     base + "/releases/v0.3.0",
				Assets: map[string]Asset{
					assetName: {
						Name:   assetName,
						URL:    base + "/download/" + assetName,
						Size:   int64(len(goodZip)),
						SHA256: wantSHA,
					},
				},
			})
		case "/download/" + assetName:
			w.Header().Set("Content-Type", "application/zip")
			_, _ = w.Write(tamperedZip)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Setenv("LUMEN_UPDATE_FEED", srv.URL+"/feed")
	t.Setenv("LUMEN_UPDATE_REPO", "")

	oldCacheDir := stageCacheDir
	cacheRoot := t.TempDir()
	stageCacheDir = func() (string, error) { return cacheRoot, nil }
	t.Cleanup(func() { stageCacheDir = oldCacheDir })

	installDir := t.TempDir()
	exe := filepath.Join(installDir, "lumen.exe")
	defaultsPath := filepath.Join(installDir, "defaults.json")
	if err := os.WriteFile(exe, oldBinary, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(defaultsPath, userDefaults, 0o644); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	rel, err := Latest(ctx)
	if err != nil {
		t.Fatalf("Latest: %v", err)
	}
	if !Newer(rel.Version, "v0.2.0") {
		t.Fatalf("expected Newer(%q, %q) to be true", rel.Version, "v0.2.0")
	}

	staged, err := StageBinaryFor(ctx, rel, exe, "windows", "amd64")
	if err == nil {
		t.Fatalf("expected SHA-256 mismatch error, got staged=%q", staged)
	}
	if !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("expected SHA-256 error message, got: %v", err)
	}
	if staged != "" {
		t.Fatalf("expected empty staged path on failure, got %q", staged)
	}

	gotExe, err := os.ReadFile(exe)
	if err != nil || !bytes.Equal(gotExe, oldBinary) {
		t.Fatalf("original exe modified: %q (err=%v), want %q", gotExe, err, oldBinary)
	}
	gotDefaults, err := os.ReadFile(defaultsPath)
	if err != nil || !bytes.Equal(gotDefaults, userDefaults) {
		t.Fatalf("defaults.json modified: %q (err=%v), want %q", gotDefaults, err, userDefaults)
	}

	assertNoUpdateLeftovers(t, installDir, cacheStageFor(exe))
}

func assertNoUpdateLeftovers(t *testing.T, installDir, cacheStageDir string) {
	t.Helper()

	entries, err := os.ReadDir(installDir)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", installDir, err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	slices.Sort(names)
	want := []string{"defaults.json", "lumen.exe"}
	if !slices.Equal(names, want) {
		t.Fatalf("installDir entries = %v, want %v", names, want)
	}

	for _, dir := range []string{filepath.Join(installDir, besideStageDir), cacheStageDir} {
		if dir == "" {
			continue
		}
		if _, err := os.Stat(dir); err == nil {
			rem, _ := os.ReadDir(dir)
			var remNames []string
			for _, e := range rem {
				remNames = append(remNames, e.Name())
			}
			t.Fatalf("expected stage dir %s removed without leftovers, remaining=%v", dir, remNames)
		} else if !os.IsNotExist(err) {
			t.Fatalf("Stat(%s): %v", dir, err)
		}
	}
}
