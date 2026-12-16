package hookcap

import (
	"os"
	"path/filepath"
	"testing"
)

// T1（设计 §11）：描述表锁定。25 行与 teamai-cli 的 TOOL_IDS 同名单；格式族分布；
// trae/trae-cn 显式 none；Synth=false 恰为 watcher 直接采集的三个。
func TestToolsTable(t *testing.T) {
	if len(Tools) != 25 {
		t.Fatalf("Tools = %d rows, want 25 (teamai-cli parity)", len(Tools))
	}
	seen := map[string]bool{}
	for _, ts := range Tools {
		if seen[ts.ID] {
			t.Errorf("duplicate id %q", ts.ID)
		}
		seen[ts.ID] = true
		if !validSessionID.MatchString(ts.ID) || ts.ID != filepath.ToSlash(ts.ID) {
			t.Errorf("id %q must be a safe kebab token", ts.ID)
		}
		if ts.Format == FormatNone && ts.HomeRel != "" {
			t.Errorf("%s: none-format tool must not probe a home", ts.ID)
		}
		if !ts.Synth && ts.Format == FormatNone {
			t.Errorf("%s: none-format tool cannot be watcher-backed", ts.ID)
		}
	}
	for _, id := range []string{"trae", "trae-cn"} {
		ts, ok := Get(id)
		if !ok || ts.Format != FormatNone {
			t.Errorf("%s must exist with Format none (parity with teamai: no hook surface)", id)
		}
	}
	// watcher 直接采集（Synth=false）= watcher 现在扫描的四家
	noSynth := map[string]bool{}
	for _, ts := range Tools {
		if !ts.Synth {
			noSynth[ts.ID] = true
		}
	}
	for _, id := range []string{"claude", "codex", "zcode", "agy"} {
		if !noSynth[id] {
			t.Errorf("%s must be Synth=false (watcher owns its sessions)", id)
		}
	}
	if len(noSynth) != 4 {
		t.Errorf("Synth=false must be exactly the watcher-scanned four, got %v", noSynth)
	}
	// 每个非 none 工具都有格式；每个格式族至少出现一次
	families := map[Format]bool{}
	for _, ts := range Tools {
		if ts.Format == FormatNone {
			continue
		}
		if ts.HomeRel == "" && ts.HomeEnv == "" && ts.Format != FormatDsh {
			t.Errorf("%s: non-none tool needs a home to probe", ts.ID)
		}
		families[ts.Format] = true
	}
	for _, f := range []Format{FormatClaudeSettings, FormatCodexHooks, FormatCursor, FormatCopilot,
		FormatZcode, FormatAgy, FormatKiro, FormatHermes, FormatOpenclaw, FormatExtension, FormatDsh} {
		if !families[f] {
			t.Errorf("format %s has no tool row", f)
		}
	}
}

func TestGetAndDetect(t *testing.T) {
	if _, ok := Get("cursor"); !ok {
		t.Fatal("cursor missing")
	}
	if _, ok := Get("no-such-tool"); ok {
		t.Fatal("unknown id must not resolve")
	}
	// Detect：目录存在才算装了；none 永远 false
	root := t.TempDir()
	if err := mkdirAll(filepath.Join(root, ".cursor")); err != nil {
		t.Fatal(err)
	}
	cur, _ := Get("cursor")
	if !cur.Detect(filepath.Join(root, ".cursor")) {
		t.Error("existing home must detect")
	}
	if cur.Detect(filepath.Join(root, ".absent")) {
		t.Error("missing home must not detect")
	}
	trae, _ := Get("trae")
	if trae.Detect(root) {
		t.Error("none-format never detects")
	}
}

func TestHomeRootEnvOverride(t *testing.T) {
	cur, _ := Get("cursor")
	got := cur.homeRoot(`/Users/x`, func(k string) string { return "" })
	if got != filepath.Join(`/Users/x`, ".cursor") {
		t.Errorf("cursor home = %q", got)
	}
	dsh, _ := Get("dsh")
	got = dsh.homeRoot(`/Users/x`, func(k string) string {
		if k == "DSH_HOME" {
			return `D:\dsh`
		}
		return ""
	})
	if got != `D:\dsh` {
		t.Errorf("dsh env override = %q", got)
	}
	oc, _ := Get("opencode")
	got = oc.homeRoot(`/Users/x`, func(k string) string {
		if k == "XDG_CONFIG_HOME" {
			return `/xdg`
		}
		return ""
	})
	if got != filepath.Join(`/xdg`, "opencode") {
		t.Errorf("opencode xdg = %q", got)
	}
}

func mkdirAll(p string) error { return os.MkdirAll(p, 0o755) }
