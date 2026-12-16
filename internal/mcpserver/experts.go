// 专家 MCP 能力：
//   - Tools（所有客户端 100% 兼容）：
//   - expert_list：列出可用专家摘要（服务端目录 + 本机隔离安装的专家）
//   - expert_get：读取单专家或多专家协同设定，附带专家专属技能与隔离目录指引
//   - expert_read_file：按需读取专家包内的专属 SKILL.md、rules/、references/ 或团队子成员 .md
//   - Prompts（支持的客户端直接变成 /lumen:<slug> 斜杠命令）：内置专家快捷提示词
package mcpserver

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"lumen/internal/client"
	"lumen/internal/experts"
	"lumen/internal/task"
)

var expertCategoryCN = map[string]string{
	"product":     "产品设计",
	"engineering": "技术工程",
	"design":      "视觉设计",
	"data":        "数据智能",
	"content":     "内容创作",
	"marketing":   "营销增长",
	"operations":  "运营管理",
	"general":     "通用",
}

func categoryLabel(cat string) string {
	if label, ok := expertCategoryCN[strings.ToLower(strings.TrimSpace(cat))]; ok {
		return label
	}
	if strings.TrimSpace(cat) == "" {
		return "通用"
	}
	return cat
}

type expertListIn struct {
	Category string `json:"category,omitempty" jsonschema:"按领域分类过滤：product（产品）、engineering（研发）、design（设计）、general（通用）"`
	Project  string `json:"project,omitempty" jsonschema:"可选，按项目 id 合并该项目启用的定制专家"`
	Query    string `json:"query,omitempty" jsonschema:"可选，按名称、slug 或简介关键词搜索"`
}

type expertGetIn struct {
	Expert  string `json:"expert" jsonschema:"专家标识（slug）或名称，如 user-experience-researcher、用户体验研究员；支持逗号分隔一次加载多位专家"`
	Project string `json:"project,omitempty" jsonschema:"可选，指定项目 id 以优先应用该项目的定制专家设定"`
}

type expertReadFileIn struct {
	Expert string `json:"expert" jsonschema:"专家标识（slug）或名称，如 user-experience-researcher"`
	Path   string `json:"path" jsonschema:"专家包内的相对文件路径，如 skills/minimax-docx/SKILL.md、rules/ethics.md、references/guide.md 或 agents/security-architect.md"`
}

func (sv *server) registerExperts(s *mcp.Server) {
	mcp.AddTool[expertListIn, any](s, &mcp.Tool{
		Name:        "expert_list",
		Description: "列出可用的 lumen 专家目录（摘要，含 slug、名称、分类、简介与专属技能，不含完整正文）。可按分类、项目或关键词过滤。",
	}, sv.handleExpertList)
	mcp.AddTool[expertGetIn, any](s, &mcp.Tool{
		Name:        "expert_get",
		Description: "读取指定 lumen 专家的完整角色设定、工作方法论、团队成员、交付物模板与专属技能清单。支持逗号分隔一次加载多位专家协同工作。",
	}, sv.handleExpertGet)
	mcp.AddTool[expertReadFileIn, any](s, &mcp.Tool{
		Name:        "expert_read_file",
		Description: "按需读取指定专家包内的专属技能文档（skills/<name>/SKILL.md）、规则（rules/）、参考资料（references/）或团队子成员角色文件（agents/）。专家专属技能仅在扮演对应专家时使用。",
	}, sv.handleExpertReadFile)

	for _, item := range experts.Builtin() {
		ex := item
		title := ex.Name
		if ex.Emoji != "" {
			title = ex.Emoji + " " + ex.Name
		}
		desc := ex.Description
		if ex.Vibe != "" {
			if desc != "" {
				desc += " — " + ex.Vibe
			} else {
				desc = ex.Vibe
			}
		}
		s.AddPrompt(&mcp.Prompt{
			Name:        ex.Slug,
			Title:       title,
			Description: desc,
			Arguments: []*mcp.PromptArgument{
				{
					Name:        "task",
					Description: "交给这位专家处理的具体需求、问题或上下文（可选）",
					Required:    false,
				},
				{
					Name:        "project",
					Description: "项目 id（可选，传入时优先应用该项目的专家定制设定）",
					Required:    false,
				},
			},
		}, func(ctx context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
			return sv.handleExpertPrompt(ctx, ex, req)
		})
	}
}

func (sv *server) findLocalExpert(ref string) (*experts.InstalledExpert, bool) {
	if sv.localExperts == nil {
		return nil, false
	}
	return sv.localExperts.Find(ref)
}

func (sv *server) handleExpertList(ctx context.Context, req *mcp.CallToolRequest, in expertListIn) (*mcp.CallToolResult, any, error) {
	var rows []task.CatalogExpert
	remoteErr := sv.call(ctx, func(ctx context.Context, host, token string) error {
		list, err := client.ListExperts(ctx, host, token, client.ExpertListOptions{
			Category: in.Category,
			Project:  in.Project,
			Query:    in.Query,
		})
		if err != nil {
			return err
		}
		rows = list
		return nil
	})

	// 合并本机隔离安装的专家（支持未发布到服务端的本机压缩包专家，并标记已装本机）。
	localInstalled := map[string]experts.InstalledExpert{}
	if sv.localExperts != nil {
		if list, err := sv.localExperts.List(); err == nil {
			for _, item := range list {
				localInstalled[strings.ToLower(item.Slug)] = item
			}
		}
	}

	if remoteErr != nil {
		// 若本机也没有安装任何隔离专家，照旧返回登录/连接提示
		if len(localInstalled) == 0 {
			return nil, nil, remoteErr
		}
		rows = make([]task.CatalogExpert, 0, len(localInstalled))
		cat := strings.ToLower(strings.TrimSpace(in.Category))
		kw := strings.ToLower(strings.TrimSpace(in.Query))
		for _, item := range localInstalled {
			ex := item.Expert
			if cat != "" && !strings.EqualFold(ex.Category, cat) {
				continue
			}
			if kw != "" && !strings.Contains(strings.ToLower(ex.Name+" "+ex.Slug+" "+ex.Description), kw) {
				continue
			}
			rows = append(rows, ex)
		}
	} else if len(localInstalled) > 0 {
		seen := map[string]bool{}
		for _, r := range rows {
			seen[strings.ToLower(r.Slug)] = true
		}
		cat := strings.ToLower(strings.TrimSpace(in.Category))
		kw := strings.ToLower(strings.TrimSpace(in.Query))
		for slugLow, item := range localInstalled {
			if seen[slugLow] {
				continue
			}
			ex := item.Expert
			if cat != "" && !strings.EqualFold(ex.Category, cat) {
				continue
			}
			if kw != "" && !strings.Contains(strings.ToLower(ex.Name+" "+ex.Slug+" "+ex.Description), kw) {
				continue
			}
			rows = append(rows, ex)
		}
	}

	return textResult(renderExpertList(rows, localInstalled)), nil, nil
}

func splitExpertRefs(raw string) []string {
	var out []string
	seen := map[string]bool{}
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == '、' || r == ';' || r == '\n'
	}) {
		s := strings.TrimSpace(part)
		if s == "" || seen[strings.ToLower(s)] {
			continue
		}
		seen[strings.ToLower(s)] = true
		out = append(out, s)
	}
	return out
}

type loadedExpert struct {
	expert   task.CatalogExpert
	localDir string
}

func (sv *server) handleExpertGet(ctx context.Context, req *mcp.CallToolRequest, in expertGetIn) (*mcp.CallToolResult, any, error) {
	refs := splitExpertRefs(in.Expert)
	if len(refs) == 0 {
		return nil, nil, fmt.Errorf("expert 不能为空，请先调用 expert_list 查看可用专家")
	}
	if len(refs) > 8 {
		return nil, nil, fmt.Errorf("单次最多同时加载 8 位专家（当前 %d 位）", len(refs))
	}

	loaded := make([]loadedExpert, 0, len(refs))
	for _, ref := range refs {
		var got *task.CatalogExpert
		remoteErr := sv.call(ctx, func(ctx context.Context, host, token string) error {
			ex, err := client.GetExpert(ctx, host, token, ref, in.Project)
			if err != nil {
				return err
			}
			got = ex
			return nil
		})
		localInst, hasLocal := sv.findLocalExpert(ref)
		if got == nil && hasLocal {
			ex := localInst.Expert
			got = &ex
		}
		if got == nil {
			return nil, nil, remoteErr
		}
		localDir := ""
		if hasLocal {
			localDir = localInst.Dir
			// 若服务端没有解析出的 bundle 信息而本机有，用本机补齐专属技能清单
			if got.Bundle == nil && localInst.Expert.Bundle != nil {
				got.Bundle = localInst.Expert.Bundle
			}
		} else if inst2, ok2 := sv.findLocalExpert(got.Slug); ok2 {
			localDir = inst2.Dir
			if got.Bundle == nil && inst2.Expert.Bundle != nil {
				got.Bundle = inst2.Expert.Bundle
			}
		}
		loaded = append(loaded, loadedExpert{expert: *got, localDir: localDir})
	}

	if len(loaded) == 1 {
		return textResult(renderExpertDetail(loaded[0].expert, loaded[0].localDir)), nil, nil
	}
	return textResult(renderMultiExpertDetail(loaded)), nil, nil
}

func (sv *server) handleExpertReadFile(ctx context.Context, req *mcp.CallToolRequest, in expertReadFileIn) (*mcp.CallToolResult, any, error) {
	ref := strings.TrimSpace(in.Expert)
	relPath := strings.TrimSpace(in.Path)
	if ref == "" || relPath == "" {
		return nil, nil, fmt.Errorf("expert 与 path 均不能为空")
	}
	// 1) 优先从本机隔离目录直读
	if sv.localExperts != nil {
		if data, err := sv.localExperts.ReadFile(ref, relPath); err == nil {
			return textResult(fmt.Sprintf("# 专家包文件（本机隔离目录）：%s / %s\n\n%s", ref, relPath, string(data))), nil, nil
		}
	}
	// 2) 回退从服务端按需读取
	var content string
	err := sv.call(ctx, func(ctx context.Context, host, token string) error {
		c, err := client.ReadExpertFile(ctx, host, token, ref, relPath)
		if err != nil {
			return err
		}
		content = c
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return textResult(fmt.Sprintf("# 专家包文件（服务端）：%s / %s\n\n%s", ref, relPath, content)), nil, nil
}

func (sv *server) handleExpertPrompt(ctx context.Context, fallback task.CatalogExpert, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
	var projectID, userTask string
	if req != nil && req.Params != nil && req.Params.Arguments != nil {
		projectID = strings.TrimSpace(req.Params.Arguments["project"])
		userTask = strings.TrimSpace(req.Params.Arguments["task"])
	}
	active := fallback
	_ = sv.call(ctx, func(ctx context.Context, host, token string) error {
		got, err := client.GetExpert(ctx, host, token, fallback.Slug, projectID)
		if err != nil {
			return err
		}
		active = *got
		return nil
	})
	localDir := ""
	if inst, ok := sv.findLocalExpert(active.Slug); ok {
		localDir = inst.Dir
		if active.Bundle == nil && inst.Expert.Bundle != nil {
			active.Bundle = inst.Expert.Bundle
		}
	}

	var b strings.Builder
	b.WriteString(renderExpertDetail(active, localDir))
	if userTask != "" {
		b.WriteString("\n\n---\n\n## 当前任务 / 需求\n")
		b.WriteString(userTask)
	}
	return &mcp.GetPromptResult{
		Description: active.Name + "（" + active.Slug + "）",
		Messages: []*mcp.PromptMessage{
			{
				Role:    "user",
				Content: &mcp.TextContent{Text: b.String()},
			},
		},
	}, nil
}

func renderExpertList(rows []task.CatalogExpert, localInstalled map[string]experts.InstalledExpert) string {
	if len(rows) == 0 {
		return "没有符合条件的专家。"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "找到 %d 位可用专家（调用 expert_get 传入 slug 获取完整角色设定；支持逗号分隔一次加载多位）：\n", len(rows))
	for _, e := range rows {
		icon := ""
		if e.Emoji != "" {
			icon = e.Emoji + " "
		}
		meta := []string{"分类 " + categoryLabel(e.Category)}
		if e.ExpertType == "team" {
			meta = append(meta, fmt.Sprintf("专家团 %d 人", len(e.TeamMembers)))
		}
		if _, ok := localInstalled[strings.ToLower(e.Slug)]; ok {
			meta = append(meta, "已装本机")
		}
		if e.ProjectName != "" {
			meta = append(meta, "项目 "+e.ProjectName)
		} else if e.Source == task.ExpertBuiltin {
			meta = append(meta, "内置")
		} else if e.Author != nil {
			authorName := e.Author.DisplayName
			if authorName == "" {
				authorName = e.Author.Username
			}
			meta = append(meta, "团队发布 @"+authorName)
		}
		if len(e.Tags) > 0 {
			meta = append(meta, "标签 "+strings.Join(e.Tags, "/"))
		}
		if len(e.Skills) > 0 {
			meta = append(meta, "专属技能 "+strings.Join(e.Skills, "/"))
		}
		fmt.Fprintf(&b, "- %s%s（`%s`） [%s]", icon, e.Name, e.Slug, strings.Join(meta, " · "))
		if e.Description != "" {
			fmt.Fprintf(&b, "：%s", e.Description)
		}
		b.WriteByte('\n')
	}
	return strings.TrimSuffix(b.String(), "\n")
}

func renderMultiExpertDetail(list []loadedExpert) string {
	var b strings.Builder
	names := make([]string, 0, len(list))
	for _, item := range list {
		names = append(names, item.expert.Name+"（"+item.expert.Slug+"）")
	}
	fmt.Fprintf(&b, "# 多专家协同模式（共 %d 位）\n", len(list))
	fmt.Fprintf(&b, "已加载专家：%s\n\n", strings.Join(names, "、"))
	b.WriteString("请结合以下各位专家的身份、视角、原则与交付物规范分工协作，先从各自专长拆解关键要点，再整合成一份清晰、可落地的综合方案。\n")
	for i, item := range list {
		fmt.Fprintf(&b, "\n---\n\n## 专家 %d/%d\n\n", i+1, len(list))
		b.WriteString(renderExpertDetail(item.expert, item.localDir))
		b.WriteByte('\n')
	}
	return strings.TrimSpace(b.String())
}

func renderExpertDetail(e task.CatalogExpert, localDir string) string {
	var b strings.Builder
	icon := ""
	if e.Emoji != "" {
		icon = e.Emoji + " "
	}
	fmt.Fprintf(&b, "# 专家：%s%s（%s）\n", icon, e.Name, e.Slug)
	meta := []string{"分类：" + categoryLabel(e.Category)}
	if e.ExpertType == "team" {
		meta = append(meta, fmt.Sprintf("形态：专家团（%d 位成员）", len(e.TeamMembers)))
	}
	if e.ProjectName != "" {
		meta = append(meta, "来源：项目「"+e.ProjectName+"」")
	} else if e.Source == task.ExpertBuiltin {
		meta = append(meta, "来源：Lumen 内置专家")
	} else if e.Author != nil {
		authorName := e.Author.DisplayName
		if authorName == "" {
			authorName = e.Author.Username
		}
		meta = append(meta, "来源：团队专家（"+authorName+"）")
	}
	if len(e.Tags) > 0 {
		meta = append(meta, "标签："+strings.Join(e.Tags, "、"))
	}
	b.WriteString(strings.Join(meta, " · ") + "\n")
	if e.Description != "" {
		b.WriteString("定位：" + e.Description + "\n")
	}

	// 团队成员清单（Team 型专家）
	if len(e.TeamMembers) > 0 {
		b.WriteString("\n## 专家团成员\n")
		for _, m := range e.TeamMembers {
			line := fmt.Sprintf("- **%s**", m.Name)
			if m.Profession != "" && m.Profession != m.Name {
				line += "（" + m.Profession + "）"
			}
			if m.Role != "" {
				line += " [" + m.Role + "]"
			}
			if m.AgentPath != "" {
				line += fmt.Sprintf(" — 可用 `expert_read_file(expert=%q, path=%q)` 读取详细设定", e.Slug, m.AgentPath)
			}
			b.WriteString(line + "\n")
		}
	}

	// 专家专属技能与资产隔离作用域说明
	if e.Bundle != nil && (len(e.Bundle.Skills) > 0 || len(e.Bundle.Rules) > 0 || len(e.Bundle.References) > 0) {
		b.WriteString("\n## 专家专属技能与资料（仅本专家作用域使用，不与全局技能混淆）\n")
		if localDir != "" {
			fmt.Fprintf(&b, "- **本机隔离目录**：`%s`（已安装到本地，可直接读取其中技能与脚本）\n", localDir)
		} else {
			b.WriteString("- 文本资料可通过 `expert_read_file` 按需读取；如需执行包内脚本，可在 Lumen 客户端点击「安装到本机」。\n")
		}
		if len(e.Bundle.Skills) > 0 {
			b.WriteString("### 专属技能\n")
			for _, sk := range e.Bundle.Skills {
				line := "- **" + sk.Name + "**"
				if sk.Description != "" {
					line += "：" + sk.Description
				}
				if sk.SkillMDPath != "" {
					line += fmt.Sprintf("（`expert_read_file(expert=%q, path=%q)`）", e.Slug, sk.SkillMDPath)
				}
				b.WriteString(line + "\n")
			}
		}
		if len(e.Bundle.Rules) > 0 {
			fmt.Fprintf(&b, "### 规则文件\n- %s\n", strings.Join(e.Bundle.Rules, "、"))
		}
		if len(e.Bundle.References) > 0 {
			fmt.Fprintf(&b, "### 参考资料\n- %s\n", strings.Join(e.Bundle.References, "、"))
		}
	} else if len(e.Skills) > 0 {
		b.WriteString("\n## 推荐技能\n- " + strings.Join(e.Skills, "、") + "\n")
	}

	b.WriteString("\n请以该专家身份、原则与交付物模板协助用户完成接下来的工作。\n\n")
	b.WriteString(strings.TrimSpace(e.Prompt))
	return b.String()
}
