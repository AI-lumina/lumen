package main

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPlanDarwinInstall(t *testing.T) {
	home := "/Users/alice"

	t.Run("bundle in Downloads installs to user Applications", func(t *testing.T) {
		self := filepath.Join(home, "Downloads", "Lumen.app", "Contents", "MacOS", "lumen")
		plan := planDarwinInstall(self, home)
		wantApp := filepath.Join(home, "Applications", "Lumen.app")
		wantBin := filepath.Join(wantApp, "Contents", "MacOS", "lumen")
		wantLink := filepath.Join(home, ".local", "bin", "lumen")
		if !plan.IsBundle || !plan.NeedCopyBundle {
			t.Fatalf("expected IsBundle=true NeedCopyBundle=true, got %+v", plan)
		}
		if plan.SourceBundle != filepath.Join(home, "Downloads", "Lumen.app") {
			t.Fatalf("SourceBundle = %q", plan.SourceBundle)
		}
		if plan.TargetBundle != wantApp || plan.TargetBin != wantBin || plan.CLISymlink != wantLink {
			t.Fatalf("unexpected plan: %+v", plan)
		}
	})

	t.Run("bundle already in user Applications skips copy", func(t *testing.T) {
		self := filepath.Join(home, "Applications", "Lumen.app", "Contents", "MacOS", "lumen")
		plan := planDarwinInstall(self, home)
		if !plan.IsBundle || plan.NeedCopyBundle {
			t.Fatalf("expected IsBundle=true NeedCopyBundle=false, got %+v", plan)
		}
		if plan.TargetBin != filepath.Clean(self) {
			t.Fatalf("TargetBin = %q, want %q", plan.TargetBin, filepath.Clean(self))
		}
	})

	t.Run("bundle already in system Applications skips copy", func(t *testing.T) {
		self := filepath.Join("/Applications", "Lumen.app", "Contents", "MacOS", "lumen")
		plan := planDarwinInstall(self, home)
		if !plan.IsBundle || plan.NeedCopyBundle {
			t.Fatalf("expected IsBundle=true NeedCopyBundle=false, got %+v", plan)
		}
		if plan.TargetBundle != filepath.Clean("/Applications/Lumen.app") {
			t.Fatalf("TargetBundle = %q", plan.TargetBundle)
		}
		if plan.TargetBin != filepath.Clean(self) {
			t.Fatalf("TargetBin = %q, want %q", plan.TargetBin, filepath.Clean(self))
		}
	})

	t.Run("bare binary installs to ~/.local/bin/lumen", func(t *testing.T) {
		self := filepath.Join(home, "Downloads", "lumen")
		plan := planDarwinInstall(self, home)
		wantBin := filepath.Join(home, ".local", "bin", "lumen")
		if plan.IsBundle || plan.NeedCopyBundle {
			t.Fatalf("expected non-bundle plan, got %+v", plan)
		}
		if plan.TargetBin != wantBin || plan.CLISymlink != "" {
			t.Fatalf("unexpected bare plan: %+v", plan)
		}
	})
}

func TestRenderLaunchAgentPlist(t *testing.T) {
	bin := `/Users/a&b/Applications/Lumen.app/Contents/MacOS/lumen`
	logPath := `/Users/a&b/Library/Application Support/lumen/logs/watcher-launchd.log`

	raw, err := renderLaunchAgentPlist(launchAgentLabel, bin, logPath)
	if err != nil {
		t.Fatalf("renderLaunchAgentPlist: %v", err)
	}
	text := string(raw)

	// 必须是合法 XML
	var doc any
	if err := xml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("invalid XML plist: %v\n%s", err, text)
	}

	for _, want := range []string{
		"<string>com.lumen.watcher</string>",
		"<string>/Users/a&amp;b/Applications/Lumen.app/Contents/MacOS/lumen</string>",
		"<string>watch</string>",
		"<string>--quiet</string>",
		"<key>RunAtLoad</key>\n\t<true/>",
		"<key>KeepAlive</key>\n\t<false/>",
		"<key>ProcessType</key>\n\t<string>Background</string>",
		"<string>/Users/a&amp;b/Library/Application Support/lumen/logs/watcher-launchd.log</string>",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("plist missing %q\nfull plist:\n%s", want, text)
		}
	}
}

func TestCopyDirAtomic(t *testing.T) {
	src := filepath.Join(t.TempDir(), "Lumen.app")
	dst := filepath.Join(t.TempDir(), "Applications", "Lumen.app")

	if err := os.MkdirAll(filepath.Join(src, "Contents", "MacOS"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(src, "Contents", "Resources"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "Contents", "MacOS", "lumen"), []byte("new-bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "Contents", "Resources", "defaults.json"), []byte(`{"serverURL":"https://a.example"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// 预先放一个旧版本目录，验证原子替换可干净覆盖
	if err := os.MkdirAll(filepath.Join(dst, "Contents", "MacOS"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dst, "Contents", "MacOS", "stale"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := copyDirAtomic(src, dst); err != nil {
		t.Fatalf("copyDirAtomic: %v", err)
	}

	got, err := os.ReadFile(filepath.Join(dst, "Contents", "MacOS", "lumen"))
	if err != nil || string(got) != "new-bin" {
		t.Fatalf("copied binary = %q (err=%v), want new-bin", got, err)
	}
	if _, err := os.Stat(filepath.Join(dst, "Contents", "MacOS", "stale")); !os.IsNotExist(err) {
		t.Fatalf("stale file should be replaced cleanly, err=%v", err)
	}
	entries, err := os.ReadDir(filepath.Dir(dst))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "Lumen.app" {
		t.Fatalf("unexpected leftover entries in target parent: %v", entries)
	}
}
