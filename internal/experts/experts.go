// Package experts 内置 Lumen 团队专家库，按分类目录嵌入 Markdown 定义。
// 新增内置专家只需在 builtin/<category>/<slug>.md 放入带 YAML frontmatter 的文件，
// 无需手写 SQL 或改动路由代码；客户端与 MCP 工具自动可见。
package experts

import (
	"embed"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"sort"
	"strings"
	"sync"

	"lumen/internal/task"
)

//go:embed builtin/*/*.md
var builtinFS embed.FS

var (
	builtinOnce sync.Once
	builtinList []task.CatalogExpert
	builtinErr  error
)

// CategoryOrder 控制内置与目录列表的分类展示顺序。
var categoryRank = map[string]int{
	"product":     0,
	"engineering": 1,
	"design":      2,
	"data":        3,
	"content":     4,
	"marketing":   5,
	"operations":  6,
	"general":     7,
}

func loadBuiltin() ([]task.CatalogExpert, error) {
	builtinOnce.Do(func() {
		var out []task.CatalogExpert
		err := fs.WalkDir(builtinFS, "builtin", func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() || !strings.HasSuffix(strings.ToLower(d.Name()), ".md") {
				return nil
			}
			raw, err := builtinFS.ReadFile(p)
			if err != nil {
				return err
			}
			// 路径形如 builtin/<category>/<slug>.md
			rel := strings.TrimPrefix(p, "builtin/")
			parts := strings.Split(rel, "/")
			cat := "general"
			if len(parts) >= 2 && strings.TrimSpace(parts[0]) != "" {
				cat = strings.ToLower(strings.TrimSpace(parts[0]))
			}
			baseSlug := strings.TrimSuffix(path.Base(p), path.Ext(p))
			item, err := ParseMarkdown(string(raw), cat, baseSlug)
			if err != nil {
				return fmt.Errorf("parse builtin expert %s: %w", p, err)
			}
			item.Source = task.ExpertBuiltin
			item.Status = task.ExpertStatusPublished
			if item.Provider == "" {
				item.Provider = "lumen"
			}
			out = append(out, item)
			return nil
		})
		if err != nil {
			builtinErr = err
			return
		}
		sort.Slice(out, func(i, j int) bool {
			ri, okI := categoryRank[out[i].Category]
			if !okI {
				ri = 99
			}
			rj, okJ := categoryRank[out[j].Category]
			if !okJ {
				rj = 99
			}
			if ri != rj {
				return ri < rj
			}
			if out[i].Category != out[j].Category {
				return out[i].Category < out[j].Category
			}
			return out[i].Slug < out[j].Slug
		})
		builtinList = out
	})
	return builtinList, builtinErr
}

// Builtin 返回全部内置专家的副本（按分类与 slug 稳定排序）。
// 内置文件经测试保证合法；发生异常时 panic 以尽早暴露打包问题。
func Builtin() []task.CatalogExpert {
	list, err := loadBuiltin()
	if err != nil {
		panic(err)
	}
	out := make([]task.CatalogExpert, len(list))
	for i, item := range list {
		item.Tags = slices.Clone(item.Tags)
		item.Skills = slices.Clone(item.Skills)
		out[i] = item
	}
	return out
}

// FindBuiltin 按 slug 或展示名（不区分大小写）查找内置专家。
func FindBuiltin(ref string) (task.CatalogExpert, bool) {
	q := strings.TrimSpace(ref)
	if q == "" {
		return task.CatalogExpert{}, false
	}
	qNorm := task.NormalizeExpertSlug(q)
	for _, item := range Builtin() {
		if strings.EqualFold(item.Slug, q) ||
			(qNorm != "" && item.Slug == qNorm) ||
			strings.EqualFold(item.Name, q) {
			return item, true
		}
	}
	return task.CatalogExpert{}, false
}

// ParseMarkdown 解析带可选 YAML frontmatter 的专家 Markdown 文件。
// 零第三方依赖，支持单行键值、引号值、行内数组 [a, b] 与多行 "- item" 列表。
func ParseMarkdown(raw, fallbackCategory, fallbackSlug string) (task.CatalogExpert, error) {
	text := strings.ReplaceAll(raw, "\r\n", "\n")
	text = strings.TrimPrefix(text, "\uFEFF")

	meta := map[string]string{}
	lists := map[string][]string{}
	body := strings.TrimSpace(text)

	if strings.HasPrefix(text, "---\n") {
		rest := text[len("---\n"):]
		lines := strings.Split(rest, "\n")
		endIdx := -1
		for i, line := range lines {
			if strings.TrimSpace(line) == "---" {
				endIdx = i
				break
			}
		}
		if endIdx >= 0 {
			parseFrontmatter(lines[:endIdx], meta, lists)
			body = strings.TrimSpace(strings.Join(lines[endIdx+1:], "\n"))
		}
	}

	rawName := strings.TrimSpace(meta["name"])
	displayName := strings.TrimSpace(meta["displayname"])
	if displayName == "" {
		displayName = strings.TrimSpace(meta["title"])
	}
	slug := task.NormalizeExpertSlug(rawName)
	if slug == "" {
		slug = task.NormalizeExpertSlug(fallbackSlug)
	}
	if slug == "" {
		slug = task.NormalizeExpertSlug(displayName)
	}
	if slug == "" {
		return task.CatalogExpert{}, fmt.Errorf("missing expert name/slug")
	}
	if displayName == "" {
		if rawName != "" {
			displayName = rawName
		} else {
			displayName = slug
		}
	}

	category := strings.ToLower(strings.TrimSpace(meta["category"]))
	if category == "" {
		category = strings.ToLower(strings.TrimSpace(fallbackCategory))
	}
	if category == "" {
		category = "general"
	}

	tags := lists["tags"]
	if tags == nil {
		tags = []string{}
	}
	skills := lists["skills"]
	if skills == nil {
		skills = []string{}
	}

	provider := strings.TrimSpace(meta["provider"])
	if provider == "" {
		provider = "lumen"
	}

	return task.CatalogExpert{
		Slug:        slug,
		Name:        displayName,
		Subtitle:    strings.TrimSpace(meta["subtitle"]),
		Category:    category,
		Tags:        tags,
		Description: strings.TrimSpace(meta["description"]),
		Vibe:        strings.TrimSpace(meta["vibe"]),
		Emoji:       strings.TrimSpace(meta["emoji"]),
		Color:       strings.TrimSpace(meta["color"]),
		Source:      task.ExpertCustom,
		Provider:    provider,
		Version:     strings.TrimSpace(meta["version"]),
		Skills:      skills,
		Prompt:      body,
	}, nil
}

func parseFrontmatter(lines []string, meta map[string]string, lists map[string][]string) {
	var curListKey string
	for _, rawLine := range lines {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if curListKey != "" && (strings.HasPrefix(trimmed, "- ") || trimmed == "-") {
			item := unquote(strings.TrimSpace(strings.TrimPrefix(trimmed, "-")))
			if item != "" {
				lists[curListKey] = append(lists[curListKey], item)
			}
			continue
		}
		colon := strings.IndexByte(rawLine, ':')
		if colon <= 0 {
			curListKey = ""
			continue
		}
		key := strings.ToLower(strings.TrimSpace(rawLine[:colon]))
		val := strings.TrimSpace(rawLine[colon+1:])
		if val == "" {
			curListKey = key
			continue
		}
		curListKey = ""
		if strings.HasPrefix(val, "[") && strings.HasSuffix(val, "]") {
			inner := strings.TrimSpace(val[1 : len(val)-1])
			if inner != "" {
				for _, part := range strings.Split(inner, ",") {
					if item := unquote(strings.TrimSpace(part)); item != "" {
						lists[key] = append(lists[key], item)
					}
				}
			}
			continue
		}
		meta[key] = unquote(val)
	}
}

func unquote(s string) string {
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			return s[1 : len(s)-1]
		}
	}
	return s
}
