package update

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAppBundleRoot(t *testing.T) {
	cases := []struct {
		name     string
		exe      string
		wantRoot string
		wantRel  string
		wantOK   bool
	}{
		{
			name:     "standard Lumen.app",
			exe:      filepath.Join("/Users/alice/Applications", "Lumen.app", "Contents", "MacOS", "lumen"),
			wantRoot: filepath.Join("/Users/alice/Applications", "Lumen.app"),
			wantRel:  filepath.Join("Contents", "MacOS", "lumen"),
			wantOK:   true,
		},
		{
			name:   "bare binary",
			exe:    filepath.Join("/Users/alice/.local/bin", "lumen"),
			wantOK: false,
		},
		{
			name:   "wrong subdir inside app",
			exe:    filepath.Join("/Applications", "Lumen.app", "Contents", "Resources", "lumen"),
			wantOK: false,
		},
		{
			name:   "nameless dot app",
			exe:    filepath.Join("/Applications", ".app", "Contents", "MacOS", "lumen"),
			wantOK: false,
		},
	}
	for _, c := range cases {
		root, rel, ok := AppBundleRoot(c.exe)
		if ok != c.wantOK {
			t.Errorf("%s: ok = %v, want %v", c.name, ok, c.wantOK)
			continue
		}
		if ok && (root != filepath.Clean(c.wantRoot) || rel != filepath.Clean(c.wantRel)) {
			t.Errorf("%s: got (%q, %q), want (%q, %q)", c.name, root, rel, filepath.Clean(c.wantRoot), filepath.Clean(c.wantRel))
		}
	}
}

func makeAppBundleZip(t *testing.T, entries map[string]string) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range entries {
		hdr := &zip.FileHeader{
			Name:   name,
			Method: zip.Deflate,
		}
		if strings.HasSuffix(name, "/Contents/MacOS/lumen") {
			hdr.SetMode(0o755)
		} else {
			hdr.SetMode(0o644)
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	sum := sha256.Sum256(data)
	return data, hex.EncodeToString(sum[:])
}

func makeLocalAppBundle(t *testing.T, parentDir, binContent, plistContent string) (appRoot, exePath string) {
	t.Helper()
	appRoot = filepath.Join(parentDir, "Lumen.app")
	exePath = filepath.Join(appRoot, "Contents", "MacOS", "lumen")
	if err := os.MkdirAll(filepath.Dir(exePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(appRoot, "Contents", "Resources"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exePath, []byte(binContent), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appRoot, "Contents", "Info.plist"), []byte(plistContent), 0o644); err != nil {
		t.Fatal(err)
	}
	return appRoot, exePath
}

func TestAppBundleStageSwapRollbackAndCleanup(t *testing.T) {
	parentDir := t.TempDir()
	appRoot, exePath := makeLocalAppBundle(t, parentDir, "v0.3.0-bin", "v0.3.0-plist")

	zipBytes, zipHash := makeAppBundleZip(t, map[string]string{
		"Lumen.app/Contents/Info.plist":              "v0.4.0-plist",
		"Lumen.app/Contents/MacOS/lumen":             "v0.4.0-bin",
		"Lumen.app/Contents/Resources/defaults.json": `{"serverURL":"https://team.example"}`,
		"defaults.json":                              `{"serverURL":"https://team.example"}`,
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(zipBytes)
	}))
	defer srv.Close()

	oldStageCache := stageCacheDir
	stageCacheDir = func() (string, error) { return t.TempDir(), nil }
	t.Cleanup(func() { stageCacheDir = oldStageCache })

	rel := &Release{
		Version: "0.4.0",
		Tag:     "v0.4.0",
		Assets: map[string]Asset{
			"lumen-v0.4.0-darwin-universal.zip": {
				Name:   "lumen-v0.4.0-darwin-universal.zip",
				URL:    srv.URL + "/lumen-v0.4.0-darwin-universal.zip",
				Size:   int64(len(zipBytes)),
				SHA256: zipHash,
			},
		},
	}

	// 1) StageBinaryFor 应把整个新 Lumen.app 解压到暂存目录
	staged, err := StageBinaryFor(context.Background(), rel, exePath, "darwin", "arm64")
	if err != nil {
		t.Fatalf("StageBinaryFor: %v", err)
	}
	fi, err := os.Stat(staged)
	if err != nil || !fi.IsDir() {
		t.Fatalf("expected staged .app directory, got (%v, %v)", fi, err)
	}
	gotStagedBin, err := os.ReadFile(filepath.Join(staged, "Contents", "MacOS", "lumen"))
	if err != nil || string(gotStagedBin) != "v0.4.0-bin" {
		t.Fatalf("staged binary = %q (err=%v), want v0.4.0-bin", gotStagedBin, err)
	}

	// 2) InstallBinaryAside 整包原子换位，返回 old = Lumen.app.old
	oldPath, err := InstallBinaryAside(staged, exePath)
	if err != nil {
		t.Fatalf("InstallBinaryAside: %v", err)
	}
	if oldPath == "" {
		t.Fatal("expected non-empty oldPath for .app bundle swap")
	}
	gotNewBin, _ := os.ReadFile(exePath)
	gotNewPlist, _ := os.ReadFile(filepath.Join(appRoot, "Contents", "Info.plist"))
	if string(gotNewBin) != "v0.4.0-bin" || string(gotNewPlist) != "v0.4.0-plist" {
		t.Fatalf("swapped bundle mismatch: bin=%q plist=%q", gotNewBin, gotNewPlist)
	}

	// 3) RelaunchBinary 启动新版本失败时，putBack 应自动把整个 Lumen.app.old 还原回来
	oldLaunch := launchFn
	oldWait := startWait
	oldWaits := asideWaits
	startWait = 200 * time.Millisecond
	asideWaits = []time.Duration{time.Millisecond}
	launchFn = func(exe string, args, env []string) (<-chan struct{}, func(), error) {
		ch := make(chan struct{})
		close(ch) // 模拟新版本启动后立即退出（未写报活标记）
		return ch, func() {}, nil
	}
	t.Cleanup(func() {
		launchFn = oldLaunch
		startWait = oldWait
		asideWaits = oldWaits
	})

	err = RelaunchBinary(exePath, oldPath, []string{"ui"})
	var be *BlockedError
	if !errors.As(err, &be) {
		t.Fatalf("expected *BlockedError on failed relaunch, got %T: %v", err, err)
	}
	restoredBin, _ := os.ReadFile(exePath)
	restoredPlist, _ := os.ReadFile(filepath.Join(appRoot, "Contents", "Info.plist"))
	if string(restoredBin) != "v0.3.0-bin" || string(restoredPlist) != "v0.3.0-plist" {
		t.Fatalf("rollback bundle mismatch: bin=%q plist=%q", restoredBin, restoredPlist)
	}

	// 4) RemoveOld 与 RemoveStaleStage 应清理残留的 .old / .blocked / .new 目录
	oldDummy := appRoot + ".old"
	blockedDummy := appRoot + ".blocked"
	if err := os.MkdirAll(filepath.Join(oldDummy, "Contents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(blockedDummy, "Contents"), 0o755); err != nil {
		t.Fatal(err)
	}
	RemoveOld(exePath)
	if _, err := os.Stat(oldDummy); !os.IsNotExist(err) {
		t.Fatalf("expected %s removed by RemoveOld", oldDummy)
	}
	if _, err := os.Stat(blockedDummy); !os.IsNotExist(err) {
		t.Fatalf("expected %s removed by RemoveOld", blockedDummy)
	}

	// 写入与当前 bin 相同哈希的残留暂存包，验证 RemoveStaleStage 递归删除
	staleDir := filepath.Join(parentDir, besideStageDir, "Lumen.app.new")
	if err := os.MkdirAll(filepath.Join(staleDir, "Contents", "MacOS"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staleDir, "Contents", "MacOS", "lumen"), []byte("v0.3.0-bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	RemoveStaleStage(exePath)
	if _, err := os.Stat(staleDir); !os.IsNotExist(err) {
		t.Fatalf("expected stale stage bundle %s removed", staleDir)
	}
}

func TestAppBundleRejectsZipSlip(t *testing.T) {
	parentDir := t.TempDir()
	_, exePath := makeLocalAppBundle(t, parentDir, "v0.3.0-bin", "v0.3.0-plist")

	zipBytes, zipHash := makeAppBundleZip(t, map[string]string{
		"Lumen.app/Contents/MacOS/lumen": "v0.4.0-bin",
		"Lumen.app/../../evil.txt":       "boom",
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(zipBytes)
	}))
	defer srv.Close()

	rel := &Release{
		Version: "0.4.0",
		Tag:     "v0.4.0",
		Assets: map[string]Asset{
			"lumen-v0.4.0-darwin-universal.zip": {
				Name:   "lumen-v0.4.0-darwin-universal.zip",
				URL:    srv.URL + "/evil.zip",
				Size:   int64(len(zipBytes)),
				SHA256: zipHash,
			},
		},
	}

	if _, err := StageBinaryFor(context.Background(), rel, exePath, "darwin", "arm64"); err == nil {
		t.Fatal("expected zip-slip archive to be rejected")
	}
}
