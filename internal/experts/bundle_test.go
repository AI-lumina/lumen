package experts

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func buildTestTarGz(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range entries {
		b := []byte(content)
		if err := tw.WriteHeader(&tar.Header{
			Name: name,
			Mode: 0o644,
			Size: int64(len(b)),
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(b); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestParseAndExtractExpertBundle(t *testing.T) {
	tgz := buildTestTarGz(t, map[string]string{
		"./.codebuddy-plugin/plugin.json": `{
			"name": "ux-pro",
			"version": "1.0.2",
			"expertType": "agent",
			"agentName": "ux-pro",
			"displayName": {"zh": "探真真", "en": "Zoe"},
			"profession": {"zh": "用户体验研究员", "en": "UX Researcher"},
			"displayDescription": {"zh": "用真实数据验证设计决策"},
			"categoryId": "01-ProductDesign",
			"avatar": "avatars/expert.png",
			"tags": [{"zh": "用户研究"}, {"zh": "可用性测试"}],
			"quickPrompts": [{"zh": "帮我制定用户研究计划"}]
		}`,
		"./agents/ux-pro.md":                   "# UX Pro\n专注用户研究。",
		"./avatars/expert.png":                 "\x89PNG\r\n\x1a\nfake",
		"./skills/minimax-docx/SKILL.md":       "---\nname: minimax-docx\ndescription: Word 报告生成\n---\n# DOCX",
		"./skills/minimax-docx/scripts/run.py": "print('ok')",
		"./rules/ethics.md":                    "# 伦理规范",
		"./references/guide.md":                "# 访谈指南",
	})

	parsed, err := ParseBundle(tgz, "ux-pro.tar.gz")
	if err != nil {
		t.Fatalf("ParseBundle: %v", err)
	}
	ex := parsed.Expert
	if ex.Slug != "ux-pro" || ex.Name != "用户体验研究员" || ex.Subtitle != "探真真" || ex.Category != "product" {
		t.Fatalf("expert meta = %+v", ex)
	}
	if len(ex.Tags) != 2 || len(ex.QuickPrompts) != 1 || ex.Bundle == nil || !ex.Bundle.HasScripts {
		t.Fatalf("expert bundle = %+v", ex.Bundle)
	}
	if len(ex.Bundle.Skills) != 1 || ex.Bundle.Skills[0].Name != "minimax-docx" || !ex.Bundle.Skills[0].HasScripts {
		t.Fatalf("skills = %+v", ex.Bundle.Skills)
	}
	if len(parsed.AvatarBytes) == 0 || parsed.AvatarMediaType != "image/png" {
		t.Fatalf("avatar = %d bytes, %q", len(parsed.AvatarBytes), parsed.AvatarMediaType)
	}

	gotFile, err := ReadBundleFile(tgz, "skills/minimax-docx/SKILL.md")
	if err != nil || !strings.Contains(string(gotFile), "Word 报告生成") {
		t.Fatalf("ReadBundleFile = %q, %v", gotFile, err)
	}

	dest := filepath.Join(t.TempDir(), "ux-pro")
	if _, err := ExtractBundleToDir(tgz, dest, "ux-pro.tar.gz"); err != nil {
		t.Fatalf("ExtractBundleToDir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "skills", "minimax-docx", "SKILL.md")); err != nil {
		t.Fatalf("extracted skill missing: %v", err)
	}
}

func TestParseBundleRejectsPathTraversal(t *testing.T) {
	tgz := buildTestTarGz(t, map[string]string{
		"../../evil.txt": "nope",
	})
	if _, err := ParseBundle(tgz, "evil.tar.gz"); err == nil {
		t.Fatal("expected path traversal error")
	}
}

func TestParseTeamBundleMemberSkills(t *testing.T) {
	tgz := buildTestTarGz(t, map[string]string{
		"./.codebuddy-plugin/plugin.json": `{
			"name": "arch-team",
			"version": "1.0.0",
			"expertType": "team",
			"agentName": "arch-team-lead",
			"displayName": {"zh": "架构专家团"},
			"members": [
				{"id": "arch-team-lead", "displayName": {"zh": "齐构成"}, "profession": {"zh": "架构总监"}, "role": "lead"},
				{"id": "business-architect", "displayName": {"zh": "许边界"}, "profession": {"zh": "业务架构师"}, "role": "member"}
			]
		}`,
		"./agents/arch-team-lead.md":           "---\nname: arch-team-lead\nskills: [team-bootstrap]\n---\n# 齐构成\n统筹架构交付。",
		"./agents/business-architect.md":       "---\nname: business-architect\nskills: [diagrams-generator, docx]\n---\n# 许边界\n冻结业务边界。",
		"./skills/team-bootstrap/SKILL.md":     "---\nname: team-bootstrap\ndescription: 启动协议\n---\n# Bootstrap",
		"./skills/diagrams-generator/SKILL.md": "---\nname: diagrams-generator\ndescription: 架构图绘制\n---\n# Diagrams",
		"./skills/docx/SKILL.md":               "---\nname: docx\ndescription: Word 交付\n---\n# DOCX",
	})
	parsed, err := ParseBundle(tgz, "arch-team.tar.gz")
	if err != nil {
		t.Fatalf("ParseBundle: %v", err)
	}
	ex := parsed.Expert
	if ex.Bundle == nil || len(ex.Bundle.LeadSkills) != 1 || ex.Bundle.LeadSkills[0] != "team-bootstrap" {
		t.Fatalf("LeadSkills = %+v, want [team-bootstrap]", ex.Bundle)
	}
	if len(ex.TeamMembers) != 2 {
		t.Fatalf("TeamMembers = %+v", ex.TeamMembers)
	}
	if strings.Join(ex.TeamMembers[0].Skills, ",") != "team-bootstrap" {
		t.Fatalf("lead skills = %+v", ex.TeamMembers[0].Skills)
	}
	if strings.Join(ex.TeamMembers[1].Skills, ",") != "diagrams-generator,docx" {
		t.Fatalf("member skills = %+v", ex.TeamMembers[1].Skills)
	}
}
