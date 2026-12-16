package experts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalStoreIsolatedInstallReadAndUninstall(t *testing.T) {
	store := NewLocalStore(filepath.Join(t.TempDir(), "experts"))
	tgz := buildTestTarGz(t, map[string]string{
		"./.codebuddy-plugin/plugin.json": `{
			"name": "local-proto-pro",
			"version": "1.0.0",
			"expertType": "agent",
			"agentName": "local-proto-pro",
			"displayName": {"zh": "快手哥"},
			"profession": {"zh": "原型专家"},
			"displayDescription": {"zh": "本地导入的专家"},
			"categoryId": "01-ProductDesign",
			"tags": [{"zh": "快速原型"}]
		}`,
		"./agents/local-proto-pro.md":      "# 原型专家\n快速验证想法。",
		"./skills/only-for-proto/SKILL.md": "---\nname: only-for-proto\ndescription: 仅供原型专家使用的技能\n---\n# Only For Proto",
		"./rules/speed.md":                 "# 速度优先",
	})

	inst, err := store.InstallFromTarGz(tgz, "local-proto-pro.tar.gz")
	if err != nil {
		t.Fatalf("InstallFromTarGz: %v", err)
	}
	if inst.Slug != "local-proto-pro" || len(inst.Expert.Skills) != 1 {
		t.Fatalf("installed = %+v", inst)
	}

	list, err := store.List()
	if err != nil || len(list) != 1 {
		t.Fatalf("List = %+v, %v", list, err)
	}

	found, ok := store.Find("原型专家")
	if !ok || found.Slug != "local-proto-pro" {
		t.Fatalf("Find by Chinese name = %+v, %v", found, ok)
	}

	rawSkill, err := store.ReadFile("local-proto-pro", "skills/only-for-proto/SKILL.md")
	if err != nil || !strings.Contains(string(rawSkill), "仅供原型专家使用的技能") {
		t.Fatalf("ReadFile skill = %q, %v", rawSkill, err)
	}
	if _, err := store.ReadFile("local-proto-pro", "../escape.txt"); err == nil {
		t.Fatal("expected traversal rejection")
	}

	if err := store.Uninstall("local-proto-pro"); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if _, err := os.Stat(inst.Dir); !os.IsNotExist(err) {
		t.Fatalf("expert dir still exists after uninstall: %v", err)
	}
}

func TestLocalStorePreservesLongExpertSlug(t *testing.T) {
	const longSlug = "aicoding-architecture-expert-team"
	store := NewLocalStore(filepath.Join(t.TempDir(), "experts"))
	tgz := buildTestTarGz(t, map[string]string{
		"./.codebuddy-plugin/plugin.json": `{
			"name": "` + longSlug + `",
			"version": "1.0.0",
			"expertType": "team",
			"agentName": "` + longSlug + `",
			"displayName": {"zh": "架构专家团"},
			"profession": {"zh": "AI 编程架构专家团"},
			"displayDescription": {"zh": "超过 30 字符 slug 的专家团"}
		}`,
		"./agents/" + longSlug + ".md": "# 架构专家团\n保持完整 slug 不被截断。",
	})

	inst, err := store.InstallFromTarGz(tgz, longSlug+".tar.gz")
	if err != nil {
		t.Fatalf("InstallFromTarGz: %v", err)
	}
	if inst.Slug != longSlug {
		t.Fatalf("got slug %q, want %q", inst.Slug, longSlug)
	}
	if found, ok := store.Find(longSlug); !ok || found.Slug != longSlug {
		t.Fatalf("Find(%q) = %+v, %v", longSlug, found, ok)
	}
	if err := store.Uninstall(longSlug); err != nil {
		t.Fatalf("Uninstall(%q): %v", longSlug, err)
	}
}
