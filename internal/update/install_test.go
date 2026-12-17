package update

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestInstallBinaryAsideSwapAndRollback(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "lumen.exe")
	staged := filepath.Join(dir, "lumen.exe.new")
	if err := os.WriteFile(exe, []byte("old-version"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staged, []byte("new-version"), 0o755); err != nil {
		t.Fatal(err)
	}

	oldCanStart := canStart
	oldMoveIn := moveInFn
	oldWaits := asideWaits
	asideWaits = []time.Duration{time.Millisecond}
	canStart = func(string) error { return nil }
	t.Cleanup(func() {
		canStart = oldCanStart
		moveInFn = oldMoveIn
		asideWaits = oldWaits
		trialled.mu.Lock()
		trialled.path = ""
		trialled.mu.Unlock()
	})

	// 1) 正常换入 + Windows 上 .old 清理
	oldPath, err := InstallBinaryAside(staged, exe)
	if err != nil {
		t.Fatalf("InstallBinaryAside: %v", err)
	}
	got, err := os.ReadFile(exe)
	if err != nil || string(got) != "new-version" {
		t.Fatalf("exe content = %q (err=%v), want new-version", got, err)
	}
	if runtime.GOOS == "windows" {
		if oldPath == "" {
			t.Fatal("expected non-empty oldPath on windows")
		}
		RemoveOld(exe)
		if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
			t.Fatalf("expected %s removed after RemoveOld", oldPath)
		}
	}

	// 2) 移入失败时必须自动还原旧 exe
	staged2 := filepath.Join(dir, "lumen.exe.new2")
	if err := os.WriteFile(staged2, []byte("broken-move"), 0o755); err != nil {
		t.Fatal(err)
	}
	moveInFn = func(from, to string) error {
		if from == staged2 {
			return errors.New("simulated move failure")
		}
		return os.Rename(from, to)
	}
	if _, err := InstallBinaryAside(staged2, exe); err == nil {
		t.Fatal("expected error on simulated move failure")
	}
	restored, err := os.ReadFile(exe)
	if err != nil || string(restored) != "new-version" {
		t.Fatalf("expected rollback to keep new-version, got %q (err=%v)", restored, err)
	}
	moveInFn = oldMoveIn

	// 3) Windows 上 trialStart 被策略拒绝：返回 *BlockedError(Policy=true)、清理 staged 且保留原 exe
	if runtime.GOOS == "windows" {
		staged3 := filepath.Join(dir, "lumen.exe.new3")
		if err := os.WriteFile(staged3, []byte("policy-blocked"), 0o755); err != nil {
			t.Fatal(err)
		}
		canStart = func(string) error { return syscall.Errno(1260) }
		_, err := InstallBinaryAside(staged3, exe)
		var be *BlockedError
		if !errors.As(err, &be) || be == nil {
			t.Fatalf("expected *BlockedError on policy refusal, got %T: %v", err, err)
		}
		if !be.Policy {
			t.Fatalf("expected BlockedError.Policy=true, got false")
		}
		if _, statErr := os.Stat(staged3); !os.IsNotExist(statErr) {
			t.Fatalf("expected blocked staged file %s removed", staged3)
		}
		kept, _ := os.ReadFile(exe)
		if string(kept) != "new-version" {
			t.Fatalf("expected original exe preserved as new-version, got %q", kept)
		}

		// 4) Windows 上 trialStart 被杀软占用（sharing violation）：返回 *saidError 且保留 staged
		oldHeldFor := heldFor
		heldFor = 5 * time.Millisecond
		t.Cleanup(func() { heldFor = oldHeldFor })

		staged4 := filepath.Join(dir, "lumen.exe.new4")
		if err := os.WriteFile(staged4, []byte("av-locked"), 0o755); err != nil {
			t.Fatal(err)
		}
		canStart = func(string) error { return syscall.Errno(32) }
		_, err = InstallBinaryAside(staged4, exe)
		var se *saidError
		if !errors.As(err, &se) || se == nil {
			t.Fatalf("expected *saidError on heldOpen trialStart, got %T: %v", err, err)
		}
		if _, statErr := os.Stat(staged4); statErr != nil {
			t.Fatalf("expected held staged file %s preserved for retry, err=%v", staged4, statErr)
		}

		// 5) trialled 记忆：同一文件试启动通过后若换入失败，再次重试不再重复调用 canStart
		calls := 0
		canStart = func(string) error {
			calls++
			return nil
		}
		moveInFn = func(from, to string) error {
			if from == staged4 {
				return errors.New("temporary move fail")
			}
			return os.Rename(from, to)
		}
		if _, err := InstallBinaryAside(staged4, exe); err == nil {
			t.Fatal("expected error on first staged4 move")
		}
		moveInFn = oldMoveIn
		if _, err := InstallBinaryAside(staged4, exe); err != nil {
			t.Fatalf("retry InstallBinaryAside(staged4): %v", err)
		}
		if calls != 1 {
			t.Fatalf("expected canStart called once thanks to trialled cache, got %d", calls)
		}
	}
}

func TestStageBinaryFromZip(t *testing.T) {
	zipBytes := makeTestZip(t, map[string][]byte{
		"lumen.exe":     []byte("new-zip-exe"),
		"defaults.json": []byte(`{"serverURL":"https://ignored"}`),
	})
	hash := sha256Hex(zipBytes)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(zipBytes)
	}))
	defer srv.Close()

	dir := t.TempDir()
	exe := filepath.Join(dir, "lumen.exe")
	defaultsFile := filepath.Join(dir, "defaults.json")
	if err := os.WriteFile(exe, []byte("old-exe"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(defaultsFile, []byte(`{"serverURL":"https://keep-me"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	oldCache := stageCacheDir
	stageCacheDir = func() (string, error) { return t.TempDir(), nil }
	t.Cleanup(func() { stageCacheDir = oldCache })

	var steps []string
	ctx := WithStep(context.Background(), func(s string) {
		steps = append(steps, s)
	})

	rel := &Release{
		Version: "0.3.0",
		Tag:     "v0.3.0",
		Assets: map[string]Asset{
			"lumen-v0.3.0-win64.zip": {
				Name:   "lumen-v0.3.0-win64.zip",
				URL:    srv.URL + "/lumen-v0.3.0-win64.zip",
				Size:   int64(len(zipBytes)),
				SHA256: hash,
			},
		},
	}
	staged, err := StageBinaryFor(ctx, rel, exe, "windows", "amd64")
	if err != nil {
		t.Fatalf("StageBinaryFor: %v", err)
	}
	data, err := os.ReadFile(staged)
	if err != nil || string(data) != "new-zip-exe" {
		t.Fatalf("staged content = %q, err=%v", data, err)
	}
	// 确认临时 zip 已被清理
	if _, err := os.Stat(staged + ".zip"); !os.IsNotExist(err) {
		t.Fatalf("expected temporary zip %s removed", staged+".zip")
	}
	// 确认用户目录原有的 defaults.json 未被覆盖
	gotDefaults, err := os.ReadFile(defaultsFile)
	if err != nil || string(gotDefaults) != `{"serverURL":"https://keep-me"}` {
		t.Fatalf("defaults.json overwritten: %q (err=%v)", gotDefaults, err)
	}
	// 确认发出了 unpack 阶段事件
	sawUnpack := false
	for _, s := range steps {
		if s == StepUnpack {
			sawUnpack = true
			break
		}
	}
	if !sawUnpack {
		t.Fatalf("expected StepUnpack in steps, got %v", steps)
	}
}

func TestStageBinaryBareExe(t *testing.T) {
	payload := []byte("bare-exe-binary-payload")
	hash := sha256Hex(payload)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	dir := t.TempDir()
	exe := filepath.Join(dir, "lumen.exe")
	if err := os.WriteFile(exe, []byte("old-exe"), 0o755); err != nil {
		t.Fatal(err)
	}

	oldCache := stageCacheDir
	stageCacheDir = func() (string, error) { return t.TempDir(), nil }
	t.Cleanup(func() { stageCacheDir = oldCache })

	rel := &Release{
		Version: "0.3.0",
		Tag:     "v0.3.0",
		Assets: map[string]Asset{
			"lumen-windows-amd64.exe": {
				Name:   "lumen-windows-amd64.exe",
				URL:    srv.URL + "/lumen-windows-amd64.exe",
				Size:   int64(len(payload)),
				SHA256: hash,
			},
		},
	}
	staged, err := StageBinaryFor(context.Background(), rel, exe, "windows", "amd64")
	if err != nil {
		t.Fatalf("StageBinaryFor bare exe: %v", err)
	}
	got, err := os.ReadFile(staged)
	if err != nil || string(got) != string(payload) {
		t.Fatalf("staged bare content = %q, err=%v", got, err)
	}
	if !strings.HasSuffix(filepath.Base(staged), ".new") && !strings.Contains(filepath.Base(staged), ".new-") {
		t.Fatalf("unexpected staged filename: %s", staged)
	}

	// 缓存目录不可用时应回退到 exe 同目录 .lumen-update
	stageCacheDir = func() (string, error) { return "", errors.New("no cache") }
	stagedBeside, err := StageBinaryFor(context.Background(), rel, exe, "windows", "amd64")
	if err != nil {
		t.Fatalf("StageBinaryFor fallback beside: %v", err)
	}
	if filepath.Base(filepath.Dir(stagedBeside)) != besideStageDir {
		t.Fatalf("expected fallback dir %s, got %s", besideStageDir, stagedBeside)
	}
}

func TestReplacedAndRemoveStaleStage(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "lumen.exe")
	curBytes := []byte("current-binary-v1")
	if err := os.WriteFile(exe, curBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	started, err := os.Stat(exe)
	if err != nil {
		t.Fatal(err)
	}

	if Replaced(exe, nil) {
		t.Fatal("Replaced should be false when started is nil")
	}
	if Replaced(exe, started) {
		t.Fatal("Replaced should be false before exe changes")
	}

	// 修改 exe 内容触发 Replaced=true
	curBytes = []byte("current-binary-v2-longer")
	if err := os.WriteFile(exe, curBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	if !Replaced(exe, started) {
		t.Fatal("Replaced should be true after exe changed")
	}

	// 测试 RemoveStaleStage：清理缓存目录与 .lumen-update 中同哈希文件，保留不同内容文件
	cacheRoot := t.TempDir()
	oldCache := stageCacheDir
	stageCacheDir = func() (string, error) { return cacheRoot, nil }
	t.Cleanup(func() { stageCacheDir = oldCache })

	cacheDir := cacheStageFor(exe)
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatal(err)
	}
	staleCacheFile := filepath.Join(cacheDir, "lumen.exe.new")
	staleCacheFile2 := filepath.Join(cacheDir, "lumen.exe.new-12345")
	if err := os.WriteFile(staleCacheFile, curBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staleCacheFile2, curBytes, 0o755); err != nil {
		t.Fatal(err)
	}

	besideDir := filepath.Join(dir, besideStageDir)
	if err := os.MkdirAll(besideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	staleBeside := filepath.Join(besideDir, "lumen.exe.new")
	newerBeside := filepath.Join(besideDir, "lumen.exe.new-next")
	if err := os.WriteFile(staleBeside, curBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newerBeside, []byte("different-newer-binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	RemoveStaleStage(exe)

	// 缓存目录里全是同哈希文件，应被清理且空目录被删
	if _, err := os.Stat(staleCacheFile); !os.IsNotExist(err) {
		t.Fatalf("expected %s removed", staleCacheFile)
	}
	if _, err := os.Stat(staleCacheFile2); !os.IsNotExist(err) {
		t.Fatalf("expected %s removed", staleCacheFile2)
	}
	if _, err := os.Stat(cacheDir); !os.IsNotExist(err) {
		t.Fatalf("expected empty cache stage dir %s removed", cacheDir)
	}

	// .lumen-update 里同哈希文件应删，不同内容文件应保留
	if _, err := os.Stat(staleBeside); !os.IsNotExist(err) {
		t.Fatalf("expected %s removed", staleBeside)
	}
	if _, err := os.Stat(newerBeside); err != nil {
		t.Fatalf("expected different-content staged file %s preserved, err=%v", newerBeside, err)
	}

	// 无候选文件时应尝试删除空目录且绝不计算 exe SHA-256
	emptyBeside := filepath.Join(dir, "emptycase")
	if err := os.MkdirAll(filepath.Join(emptyBeside, besideStageDir), 0o755); err != nil {
		t.Fatal(err)
	}
	missingExe := filepath.Join(emptyBeside, "lumen.exe") // 故意不存在，若先算 fileSHA256(exe) 会直接早退且不会删空目录
	RemoveStaleStage(missingExe)
	if _, err := os.Stat(filepath.Join(emptyBeside, besideStageDir)); !os.IsNotExist(err) {
		t.Fatalf("expected empty beside stage dir removed without hashing exe")
	}
}

func TestRemoveOldHandlesBlockedAndGlobMetaChars(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "dir[v1]")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "lumen.exe")
	if err := os.WriteFile(exe, []byte("current"), 0o755); err != nil {
		t.Fatal(err)
	}
	toRemove := []string{
		exe + ".old",
		exe + ".old-2",
		exe + ".blocked",
		exe + ".blocked-2",
	}
	for _, p := range toRemove {
		if err := os.WriteFile(p, []byte("trash"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	keep := exe + ".keep"
	if err := os.WriteFile(keep, []byte("stay"), 0o755); err != nil {
		t.Fatal(err)
	}

	RemoveOld(exe)

	for _, p := range toRemove {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("expected %s removed by RemoveOld", p)
		}
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("expected unrelated file %s kept, err=%v", keep, err)
	}
}

func TestStageAndInstallRejectEmptyOrInvalid(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "lumen.exe")
	if err := os.WriteFile(exe, []byte("running-exe"), 0o755); err != nil {
		t.Fatal(err)
	}

	cacheRoot := t.TempDir()
	oldCache := stageCacheDir
	stageCacheDir = func() (string, error) { return cacheRoot, nil }
	t.Cleanup(func() { stageCacheDir = oldCache })

	// 1) 空 exe 路径被拒绝
	relDummy := &Release{
		Version: "0.3.0",
		Tag:     "v0.3.0",
		Assets: map[string]Asset{
			"lumen-windows-amd64.exe": {Name: "lumen-windows-amd64.exe", URL: "http://127.0.0.1/a", Size: 1, SHA256: sha256Hex([]byte("x"))},
		},
	}
	if _, err := StageBinaryFor(context.Background(), relDummy, "   ", "windows", "amd64"); err == nil {
		t.Fatal("expected error for blank exe path in StageBinaryFor")
	}

	// 2) 裸 exe 下载失败时应清理残留文件与空暂存目录
	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "not found", http.StatusNotFound)
	}))
	defer failSrv.Close()
	relFail := &Release{
		Version: "0.3.0",
		Tag:     "v0.3.0",
		Assets: map[string]Asset{
			"lumen-windows-amd64.exe": {
				Name:   "lumen-windows-amd64.exe",
				URL:    failSrv.URL + "/missing.exe",
				Size:   10,
				SHA256: sha256Hex([]byte("0123456789")),
			},
		},
	}
	if _, err := StageBinaryFor(context.Background(), relFail, exe, "windows", "amd64"); err == nil {
		t.Fatal("expected error when bare exe download fails")
	}
	if _, err := os.Stat(cacheStageFor(exe)); !os.IsNotExist(err) {
		t.Fatalf("expected empty cache stage dir cleaned after failed bare download")
	}

	// 3) 0 字节裸 exe 被 StageBinaryFor 拒绝并清理
	emptyHash := sha256Hex(nil)
	emptySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer emptySrv.Close()
	relEmptyBare := &Release{
		Version: "0.3.0",
		Tag:     "v0.3.0",
		Assets: map[string]Asset{
			"lumen-windows-amd64.exe": {
				Name:   "lumen-windows-amd64.exe",
				URL:    emptySrv.URL + "/empty.exe",
				Size:   0,
				SHA256: emptyHash,
			},
		},
	}
	if _, err := StageBinaryFor(context.Background(), relEmptyBare, exe, "windows", "amd64"); err == nil {
		t.Fatal("expected error when bare exe is 0 bytes")
	}
	if _, err := os.Stat(cacheStageFor(exe)); !os.IsNotExist(err) {
		t.Fatalf("expected empty cache stage dir cleaned after 0-byte bare exe")
	}

	// 4) zip 内含 0 字节 lumen.exe 也被 StageBinaryFor 拒绝并清理
	emptyZip := makeTestZip(t, map[string][]byte{"lumen.exe": {}})
	emptyZipSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(emptyZip)
	}))
	defer emptyZipSrv.Close()
	relEmptyZip := &Release{
		Version: "0.3.0",
		Tag:     "v0.3.0",
		Assets: map[string]Asset{
			"lumen-v0.3.0-win64.zip": {
				Name:   "lumen-v0.3.0-win64.zip",
				URL:    emptyZipSrv.URL + "/empty.zip",
				Size:   int64(len(emptyZip)),
				SHA256: sha256Hex(emptyZip),
			},
		},
	}
	if _, err := StageBinaryFor(context.Background(), relEmptyZip, exe, "windows", "amd64"); err == nil {
		t.Fatal("expected error when extracted zip exe is 0 bytes")
	}
	if _, err := os.Stat(cacheStageFor(exe)); !os.IsNotExist(err) {
		t.Fatalf("expected empty cache stage dir cleaned after 0-byte zip exe")
	}

	// 5) InstallBinaryAside 拒绝 0 字节及缺失的 staged 文件，不误报 *BlockedError 且保留原 exe
	zeroStaged := filepath.Join(dir, "lumen.exe.zero")
	if err := os.WriteFile(zeroStaged, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := InstallBinaryAside(zeroStaged, exe)
	if err == nil {
		t.Fatal("expected error for 0-byte staged file in InstallBinaryAside")
	}
	var be *BlockedError
	if errors.As(err, &be) {
		t.Fatalf("0-byte staged file must not be reported as *BlockedError: %v", err)
	}
	if _, statErr := os.Stat(zeroStaged); !os.IsNotExist(statErr) {
		t.Fatalf("expected 0-byte staged file cleaned up")
	}
	if _, err := InstallBinaryAside(filepath.Join(dir, "does-not-exist"), exe); err == nil {
		t.Fatal("expected error for missing staged file in InstallBinaryAside")
	}
	kept, _ := os.ReadFile(exe)
	if string(kept) != "running-exe" {
		t.Fatalf("expected running exe untouched, got %q", kept)
	}
}
