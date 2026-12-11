package pull

import (
	"path/filepath"
	"testing"

	"lumen/internal/agentcfg"
)

// Codex home 认 $CODEX_HOME（Codex 自己的规则）；没设时沿用 agent 目录表，再退到家目录。
func TestDefaultDepsCodexHome(t *testing.T) {
	home := t.TempDir()
	env := map[string]string{}
	lookup := func(k string) string { return env[k] }
	tableDir := filepath.Join(home, "from-table")

	if got, _ := DefaultDeps(agentcfg.Config{CodexDir: tableDir}, home, home, lookup).CodexHome(); got != tableDir {
		t.Fatalf("没设 CODEX_HOME = %q，期望沿用目录表 %q", got, tableDir)
	}
	env["CODEX_HOME"] = "  " + filepath.Join(home, "custom") + " "
	if got, _ := DefaultDeps(agentcfg.Config{CodexDir: tableDir}, home, home, lookup).CodexHome(); got != filepath.Join(home, "custom") {
		t.Fatalf("CODEX_HOME = %q，期望取环境变量（去首尾空白）", got)
	}
	delete(env, "CODEX_HOME")
	if got, _ := DefaultDeps(agentcfg.Config{}, home, home, lookup).CodexHome(); got != filepath.Join(home, ".codex") {
		t.Fatalf("目录表没给 = %q，期望家目录下的 .codex", got)
	}
}
