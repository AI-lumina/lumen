package experts

import (
	"slices"
	"strings"
	"testing"
)

func TestBuiltinExpertsLoadedAndClean(t *testing.T) {
	list := Builtin()
	if len(list) != 3 {
		t.Fatalf("builtin experts count = %d, want 3", len(list))
	}
	wantSlugs := []string{
		"feedback-synthesis-analyst",
		"rapid-prototyping-engineer",
		"user-experience-researcher",
	}
	var gotSlugs []string
	for _, item := range list {
		gotSlugs = append(gotSlugs, item.Slug)
		if item.Category != "product" {
			t.Errorf("%s category = %q, want product", item.Slug, item.Category)
		}
		if item.Name == "" || item.Description == "" || item.Prompt == "" {
			t.Errorf("%s has empty core field: %+v", item.Slug, item)
		}
		if item.Emoji == "" {
			t.Errorf("%s missing emoji", item.Slug)
		}
		if len(item.Skills) == 0 {
			t.Errorf("%s missing skills", item.Slug)
		}
		if strings.Contains(item.Prompt, "## >à") || strings.Contains(item.Prompt, "## <¯") {
			t.Errorf("%s prompt still contains garbled emoji headings", item.Slug)
		}
	}
	if !slices.Equal(gotSlugs, wantSlugs) {
		t.Fatalf("builtin slugs = %v, want %v", gotSlugs, wantSlugs)
	}

	ux, ok := FindBuiltin("user-experience-researcher")
	if !ok || ux.Name != "用户体验研究员" || !slices.Contains(ux.Skills, "minimax-docx") {
		t.Fatalf("FindBuiltin ux = %+v, %v", ux, ok)
	}
	byName, ok := FindBuiltin("快速原型工程师")
	if !ok || byName.Slug != "rapid-prototyping-engineer" {
		t.Fatalf("FindBuiltin by Chinese name = %+v, %v", byName, ok)
	}
}

func TestParseMarkdownInlineSkills(t *testing.T) {
	raw := "---\nname: api-architect\ndisplayName: \"接口架构师\"\ncategory: engineering\ndescription: 设计清晰稳定的后端 API\nemoji: 🏗️\nskills: [sql-pro, systematic-debugging]\n---\n\n# 角色\n专注后端架构。"
	got, err := ParseMarkdown(raw, "general", "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Slug != "api-architect" || got.Name != "接口架构师" || got.Category != "engineering" {
		t.Fatalf("parsed = %+v", got)
	}
	if !slices.Equal(got.Skills, []string{"sql-pro", "systematic-debugging"}) {
		t.Fatalf("skills = %v", got.Skills)
	}
	if !strings.Contains(got.Prompt, "专注后端架构") {
		t.Fatalf("prompt = %q", got.Prompt)
	}
}
