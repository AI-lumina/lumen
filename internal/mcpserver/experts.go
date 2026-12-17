// 专家 MCP 能力：
//   - Tools（所有客户端 100% 兼容）：
//   - expert_list：列出可用专家摘要（服务端目录 + 本机隔离安装的专家）
//   - expert_get：读取单专家/专家团/多专家协同设定，自动内联主专家启动技能，附带专家团隔离运行协议与路径映射规则
//   - expert_get_member：读取专家团指定子成员完整设定，并自动内联该成员绑定的全部专属技能（SKILL.md）
//   - expert_read_file：按需读取专家包内的专属 SKILL.md、模板、rules/、references/ 或团队子成员 .md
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

type expertGetMemberIn struct {
	Expert  string `json:"expert" jsonschema:"专家团标识（slug）或名称，如 aicoding-architecture-expert-team"`
	Member  string `json:"member" jsonschema:"子成员 ID、名称或职业，如 business-architect、许边界"`
	Project string `json:"project,omitempty" jsonschema:"可选，指定项目 id"`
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
		Description: "读取指定 lumen 专家/专家团的完整角色设定、隔离运行协议、团队成员、交付物模板、自动内联的启动技能与专属技能清单。支持逗号分隔一次加载多位专家协同工作。",
	}, sv.handleExpertGet)
	mcp.AddTool[expertGetMemberIn, any](s, &mcp.Tool{
		Name:        "expert_get_member",
		Description: "读取专家团中指定子成员的完整角色设定，并自动内联加载该成员绑定的全部专属技能（SKILL.md）与本机隔离路径映射。在专家团模式调度任何子成员前必须先调用此工具。",
	}, sv.handleExpertGetMember)
	mcp.AddTool[expertReadFileIn, any](s, &mcp.Tool{
		Name:        "expert_read_file",
		Description: "按需读取指定专家包内的专属技能文档（skills/<name>/SKILL.md）、模板（skills/.../templates/...）、规则（rules/）、参考资料（references/）或团队子成员角色文件（agents/）。专家专属技能仅在扮演对应专家时使用。",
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

type inlineSkillDoc struct {
	Name    string
	Path    string
	Content string
}

type loadedExpert struct {
	expert       task.CatalogExpert
	localDir     string
	inlineSkills []inlineSkillDoc
}

const (
	maxInlineSkillBytes      = 48 << 10 // 单条自动内联 SKILL.md 上限 48 KiB
	maxLeadInlineTotalBytes  = 48 << 10 // expert_get 自动内联启动技能总上限
	maxSingleAutoSkillBytes  = 32 << 10 // 单人专家仅含 1 条专属技能时的自动内联上限
	maxMemberInlineTotalByte = 96 << 10 // expert_get_member 自动内联成员绑定技能总上限
)

func (sv *server) loadCatalogExpert(ctx context.Context, ref, project string) (task.CatalogExpert, string, error) {
	var got *task.CatalogExpert
	remoteErr := sv.call(ctx, func(ctx context.Context, host, token string) error {
		ex, err := client.GetExpert(ctx, host, token, ref, project)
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
		return task.CatalogExpert{}, "", remoteErr
	}
	localDir := ""
	if hasLocal {
		localDir = localInst.Dir
		mergeLocalExpertMeta(got, localInst.Expert)
	} else if inst2, ok2 := sv.findLocalExpert(got.Slug); ok2 {
		localDir = inst2.Dir
		mergeLocalExpertMeta(got, inst2.Expert)
	}
	return *got, localDir, nil
}

// mergeLocalExpertMeta 在服务端记录缺少 bundle/成员技能元数据（如旧版本导入）时，用本机隔离包元数据补齐。
func mergeLocalExpertMeta(dst *task.CatalogExpert, local task.CatalogExpert) {
	if dst.Bundle == nil && local.Bundle != nil {
		dst.Bundle = local.Bundle
	} else if dst.Bundle != nil && local.Bundle != nil && len(dst.Bundle.LeadSkills) == 0 && len(local.Bundle.LeadSkills) > 0 {
		dst.Bundle.LeadSkills = local.Bundle.LeadSkills
	}
	if len(dst.TeamMembers) == 0 && len(local.TeamMembers) > 0 {
		dst.TeamMembers = local.TeamMembers
	} else if len(dst.TeamMembers) > 0 && len(local.TeamMembers) > 0 {
		byID := make(map[string]task.ExpertTeamMember, len(local.TeamMembers))
		for _, m := range local.TeamMembers {
			byID[strings.ToLower(m.ID)] = m
		}
		for i := range dst.TeamMembers {
			if len(dst.TeamMembers[i].Skills) == 0 {
				if lm, ok := byID[strings.ToLower(dst.TeamMembers[i].ID)]; ok && len(lm.Skills) > 0 {
					dst.TeamMembers[i].Skills = lm.Skills
				}
			}
		}
	}
}

func (sv *server) readExpertAsset(ctx context.Context, slug, ref, relPath string) (string, string, error) {
	if sv.localExperts != nil {
		for _, key := range []string{slug, ref} {
			key = strings.TrimSpace(key)
			if key == "" {
				continue
			}
			if data, err := sv.localExperts.ReadFile(key, relPath); err == nil {
				return string(data), "本机隔离目录", nil
			}
		}
	}
	var content string
	target := strings.TrimSpace(slug)
	if target == "" {
		target = strings.TrimSpace(ref)
	}
	err := sv.call(ctx, func(ctx context.Context, host, token string) error {
		c, err := client.ReadExpertFile(ctx, host, token, target, relPath)
		if err != nil {
			return err
		}
		content = c
		return nil
	})
	if err != nil {
		return "", "", err
	}
	return content, "服务端", nil
}

func dedupeNames(names []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, n := range names {
		s := strings.TrimSpace(n)
		if s == "" {
			continue
		}
		low := strings.ToLower(s)
		if seen[low] {
			continue
		}
		seen[low] = true
		out = append(out, s)
	}
	return out
}

func resolveSkillMDPath(e task.CatalogExpert, skillName string) (string, string) {
	if e.Bundle != nil {
		for _, sk := range e.Bundle.Skills {
			if strings.EqualFold(sk.Name, skillName) && sk.SkillMDPath != "" {
				return sk.Name, sk.SkillMDPath
			}
		}
	}
	clean := strings.Trim(strings.TrimSpace(skillName), "/")
	if clean == "" {
		return "", ""
	}
	return clean, "skills/" + clean + "/SKILL.md"
}

func (sv *server) collectInlineSkills(ctx context.Context, e task.CatalogExpert, skillNames []string, maxEach, maxTotal int) ([]inlineSkillDoc, []string) {
	names := dedupeNames(skillNames)
	if len(names) == 0 {
		return nil, nil
	}
	var docs []inlineSkillDoc
	var skipped []string
	total := 0
	for _, rawName := range names {
		name, mdPath := resolveSkillMDPath(e, rawName)
		if mdPath == "" {
			continue
		}
		content, _, err := sv.readExpertAsset(ctx, e.Slug, e.Name, mdPath)
		if err != nil {
			skipped = append(skipped, name)
			continue
		}
		trimmed := strings.TrimSpace(content)
		if trimmed == "" {
			continue
		}
		if len(trimmed) > maxEach || (total > 0 && total+len(trimmed) > maxTotal) || len(trimmed) > maxTotal {
			skipped = append(skipped, name)
			continue
		}
		docs = append(docs, inlineSkillDoc{Name: name, Path: mdPath, Content: trimmed})
		total += len(trimmed)
	}
	return docs, skipped
}

func (sv *server) loadLeadInlineSkills(ctx context.Context, e task.CatalogExpert) []inlineSkillDoc {
	if e.Bundle == nil {
		return nil
	}
	var targetNames []string
	targetNames = append(targetNames, e.Bundle.LeadSkills...)
	isTeam := e.ExpertType == "team" || len(e.TeamMembers) > 0
	if isTeam {
		for _, m := range e.TeamMembers {
			if strings.EqualFold(m.Role, "lead") && len(m.Skills) > 0 {
				targetNames = append(targetNames, m.Skills...)
			}
		}
		// 兼容旧导入包：若未记录 LeadSkills，但存在 lead 的 agent 文件，实时提取其 frontmatter skills
		if len(targetNames) == 0 {
			for _, m := range e.TeamMembers {
				if strings.EqualFold(m.Role, "lead") && m.AgentPath != "" {
					if raw, _, err := sv.readExpertAsset(ctx, e.Slug, e.Name, m.AgentPath); err == nil {
						if parsed, err := experts.ParseMarkdown(raw, "general", m.ID); err == nil {
							targetNames = append(targetNames, parsed.Skills...)
						}
					}
					break
				}
			}
		}
		docs, _ := sv.collectInlineSkills(ctx, e, targetNames, maxInlineSkillBytes, maxLeadInlineTotalBytes)
		return docs
	}
	// 单人专家：有显式 LeadSkills 则内联；否则若包内仅含 1 条专属技能且体量适中，也自动内联使其即刻生效
	if len(targetNames) > 0 {
		docs, _ := sv.collectInlineSkills(ctx, e, targetNames, maxInlineSkillBytes, maxLeadInlineTotalBytes)
		return docs
	}
	if len(e.Bundle.Skills) == 1 && e.Bundle.Skills[0].SkillMDPath != "" {
		docs, _ := sv.collectInlineSkills(ctx, e, []string{e.Bundle.Skills[0].Name}, maxSingleAutoSkillBytes, maxSingleAutoSkillBytes)
		return docs
	}
	return nil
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
		ex, localDir, err := sv.loadCatalogExpert(ctx, ref, in.Project)
		if err != nil {
			return nil, nil, err
		}
		inline := sv.loadLeadInlineSkills(ctx, ex)
		loaded = append(loaded, loadedExpert{expert: ex, localDir: localDir, inlineSkills: inline})
	}

	if len(loaded) == 1 {
		return textResult(renderExpertDetail(loaded[0].expert, loaded[0].localDir, loaded[0].inlineSkills)), nil, nil
	}
	return textResult(renderMultiExpertDetail(loaded)), nil, nil
}

func matchTeamMember(e task.CatalogExpert, query string) (*task.ExpertTeamMember, string) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, ""
	}
	qBase := strings.TrimSuffix(strings.TrimPrefix(strings.ReplaceAll(q, "\\", "/"), "agents/"), ".md")
	for i := range e.TeamMembers {
		m := &e.TeamMembers[i]
		if strings.EqualFold(m.ID, q) ||
			strings.EqualFold(m.ID, qBase) ||
			strings.EqualFold(m.Name, q) ||
			(m.Profession != "" && strings.EqualFold(m.Profession, q)) ||
			(m.AgentPath != "" && strings.EqualFold(m.AgentPath, q)) {
			agentPath := m.AgentPath
			if agentPath == "" && m.ID != "" {
				agentPath = "agents/" + strings.TrimSuffix(m.ID, ".md") + ".md"
			}
			return m, agentPath
		}
	}
	if e.Bundle != nil {
		for _, af := range e.Bundle.Agents {
			stem := strings.TrimSuffix(strings.TrimPrefix(af, "agents/"), ".md")
			if strings.EqualFold(af, q) || strings.EqualFold(stem, qBase) {
				return &task.ExpertTeamMember{ID: stem, Name: stem, Role: "member", AgentPath: af}, af
			}
		}
	}
	return nil, ""
}

func (sv *server) handleExpertGetMember(ctx context.Context, req *mcp.CallToolRequest, in expertGetMemberIn) (*mcp.CallToolResult, any, error) {
	expertRef := strings.TrimSpace(in.Expert)
	memberRef := strings.TrimSpace(in.Member)
	if expertRef == "" || memberRef == "" {
		return nil, nil, fmt.Errorf("expert 与 member 均不能为空")
	}
	ex, localDir, err := sv.loadCatalogExpert(ctx, expertRef, in.Project)
	if err != nil {
		return nil, nil, err
	}
	member, agentPath := matchTeamMember(ex, memberRef)
	if member == nil || agentPath == "" {
		// 兜底直接尝试读取 agents/<member>.md
		cand := "agents/" + strings.TrimSuffix(strings.TrimPrefix(strings.ReplaceAll(memberRef, "\\", "/"), "agents/"), ".md") + ".md"
		if raw, _, rerr := sv.readExpertAsset(ctx, ex.Slug, expertRef, cand); rerr == nil {
			parsed, _ := experts.ParseMarkdown(raw, "general", memberRef)
			m := task.ExpertTeamMember{
				ID:         parsed.Slug,
				Name:       parsed.Name,
				Profession: parsed.Description,
				Role:       "member",
				AgentPath:  cand,
				Skills:     parsed.Skills,
			}
			inline, skipped := sv.collectInlineSkills(ctx, ex, m.Skills, maxInlineSkillBytes, maxMemberInlineTotalByte)
			return textResult(renderTeamMemberDetail(ex, m, localDir, parsed.Prompt, inline, skipped)), nil, nil
		}
		if len(ex.TeamMembers) > 0 {
			avail := make([]string, 0, len(ex.TeamMembers))
			for _, m := range ex.TeamMembers {
				avail = append(avail, fmt.Sprintf("%s（%s）", m.ID, m.Name))
			}
			return nil, nil, fmt.Errorf("在专家团「%s」中未找到成员 %q；可用成员：%s", ex.Name, memberRef, strings.Join(avail, "、"))
		}
		return nil, nil, fmt.Errorf("专家「%s」未包含子成员 %q", ex.Name, memberRef)
	}

	rawAgent, _, err := sv.readExpertAsset(ctx, ex.Slug, expertRef, agentPath)
	if err != nil {
		return nil, nil, fmt.Errorf("读取成员设定 %s 失败：%w", agentPath, err)
	}
	parsed, _ := experts.ParseMarkdown(rawAgent, "general", member.ID)
	boundSkills := dedupeNames(append(append([]string{}, member.Skills...), parsed.Skills...))
	mCopy := *member
	mCopy.Skills = boundSkills

	inline, skipped := sv.collectInlineSkills(ctx, ex, boundSkills, maxInlineSkillBytes, maxMemberInlineTotalByte)
	body := parsed.Prompt
	if strings.TrimSpace(body) == "" {
		body = strings.TrimSpace(rawAgent)
	}
	return textResult(renderTeamMemberDetail(ex, mCopy, localDir, body, inline, skipped)), nil, nil
}

func (sv *server) handleExpertReadFile(ctx context.Context, req *mcp.CallToolRequest, in expertReadFileIn) (*mcp.CallToolResult, any, error) {
	ref := strings.TrimSpace(in.Expert)
	relPath := strings.TrimSpace(in.Path)
	if ref == "" || relPath == "" {
		return nil, nil, fmt.Errorf("expert 与 path 均不能为空")
	}
	content, origin, err := sv.readExpertAsset(ctx, ref, ref, relPath)
	if err != nil {
		return nil, nil, err
	}
	return textResult(fmt.Sprintf("# 专家包文件（%s）：%s / %s\n\n%s", origin, ref, relPath, content)), nil, nil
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
		mergeLocalExpertMeta(&active, inst.Expert)
	}
	inlineSkills := sv.loadLeadInlineSkills(ctx, active)

	var b strings.Builder
	b.WriteString(renderExpertDetail(active, localDir, inlineSkills))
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
		b.WriteString(renderExpertDetail(item.expert, item.localDir, item.inlineSkills))
		b.WriteByte('\n')
	}
	return strings.TrimSpace(b.String())
}

func writeIsolationPathRules(b *strings.Builder, slug, localDir string) {
	if localDir != "" {
		fmt.Fprintf(b, "- **本机隔离目录**：`%s`\n", localDir)
		fmt.Fprintf(b, "- **相对路径映射铁律**：设定与模板中出现的 `skills/...`、`bin/...`、`scripts/...`、`rules/...`、`references/...`、`agents/...` 均相对于本专家隔离根目录，**不是**当前业务工作区（CWD）。执行脚本或直接读文件时，必须拼接为 `%s/<相对路径>`；也可随时调用 `expert_read_file(expert=%q, path=\"<相对路径>\")` 读取文本文件。\n", localDir, slug)
	} else {
		fmt.Fprintf(b, "- **相对路径读取规则**：设定中出现的 `skills/...`、`rules/...`、`references/...`、`agents/...` 文本文件请统一通过 `expert_read_file(expert=%q, path=\"<相对路径>\")` 按需读取；如需执行包内 `bin/` 或 `scripts/` 脚本，请先提示用户在 Lumen 客户端点击「安装本机」或执行 `lumen expert install %s`。\n", slug, slug)
	}
}

func renderTeamMemberDetail(e task.CatalogExpert, m task.ExpertTeamMember, localDir, body string, inlineSkills []inlineSkillDoc, skippedSkills []string) string {
	var b strings.Builder
	title := m.Name
	if m.Profession != "" && m.Profession != m.Name {
		title += "（" + m.Profession + "）"
	}
	fmt.Fprintf(&b, "# 专家团子成员：%s — %s\n", e.Name, title)
	meta := []string{
		"专家团：" + e.Slug,
		"成员 ID：" + m.ID,
	}
	if m.Role != "" {
		meta = append(meta, "角色："+m.Role)
	}
	if len(m.Skills) > 0 {
		meta = append(meta, "绑定专属技能："+strings.Join(m.Skills, "、"))
	}
	b.WriteString(strings.Join(meta, " · ") + "\n\n")

	b.WriteString("## 隔离作用域与路径映射（必须遵守）\n")
	b.WriteString("- 当前子成员及其专属技能仅在本次专家团任务作用域内生效，不混入本机全局 skills。\n")
	writeIsolationPathRules(&b, e.Slug, localDir)

	if len(inlineSkills) > 0 {
		b.WriteString("\n## 已自动加载的成员专属技能（立即生效）\n")
		for _, doc := range inlineSkills {
			fmt.Fprintf(&b, "\n### 专属技能：%s（`%s`）\n\n%s\n", doc.Name, doc.Path, doc.Content)
		}
	}
	if len(skippedSkills) > 0 {
		b.WriteString("\n### 未内联的绑定技能（按需读取）\n")
		for _, sk := range skippedSkills {
			_, mdPath := resolveSkillMDPath(e, sk)
			fmt.Fprintf(&b, "- **%s**：请调用 `expert_read_file(expert=%q, path=%q)` 读取完整内容。\n", sk, e.Slug, mdPath)
		}
	}

	if e.Bundle != nil && len(e.Bundle.Skills) > 0 {
		inlineSet := map[string]bool{}
		for _, d := range inlineSkills {
			inlineSet[strings.ToLower(d.Name)] = true
		}
		var others []string
		for _, sk := range e.Bundle.Skills {
			if inlineSet[strings.ToLower(sk.Name)] {
				continue
			}
			if sk.SkillMDPath != "" {
				others = append(others, fmt.Sprintf("%s（`%s`）", sk.Name, sk.SkillMDPath))
			} else {
				others = append(others, sk.Name)
			}
		}
		if len(others) > 0 {
			fmt.Fprintf(&b, "\n### 团队内其他可选专属技能（如需使用请调 `expert_read_file`）\n- %s\n", strings.Join(others, "、"))
		}
	}

	b.WriteString("\n---\n\n## 成员完整设定与工作流\n\n")
	b.WriteString(strings.TrimSpace(body))
	return b.String()
}

func renderExpertDetail(e task.CatalogExpert, localDir string, inlineSkills []inlineSkillDoc) string {
	var b strings.Builder
	icon := ""
	if e.Emoji != "" {
		icon = e.Emoji + " "
	}
	isTeam := e.ExpertType == "team" || len(e.TeamMembers) > 0
	fmt.Fprintf(&b, "# 专家：%s%s（%s）\n", icon, e.Name, e.Slug)
	meta := []string{"分类：" + categoryLabel(e.Category)}
	if isTeam {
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

	// 专家团隔离运行适配协议（打通子成员调度、专属技能加载与包内相对路径映射）
	if isTeam {
		b.WriteString("\n## 专家团隔离运行协议（必须遵守）\n")
		fmt.Fprintf(&b, "1. **子成员调度方式**：本专家团以 Lumen 隔离模式运行，子成员未注册到宿主全局 Agent 列表。**严禁**直接用未注册的 `subagent_type=\"<member-id>\"` 盲调；在调度任何成员前，**必须先调用 `expert_get_member(expert=%q, member=\"<成员ID>\")`** 一次性获取该成员的完整设定与其绑定的专属技能（SKILL.md）全文，再将其完整注入通用 subagent（或按该成员角色分阶段严格执行）。\n", e.Slug)
		fmt.Fprintf(&b, "2. **模板、协议与其余专属技能**：读取模板（如 `skills/.../templates/...`）、协议、规则或未内联技能时，调用 `expert_read_file(expert=%q, path=\"<相对路径>\")`。\n", e.Slug)
		writeIsolationPathRules(&b, e.Slug, localDir)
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
			if len(m.Skills) > 0 {
				line += " · 绑定技能：" + strings.Join(m.Skills, "、")
			}
			if m.ID != "" {
				line += fmt.Sprintf(" — 调度前调用 `expert_get_member(expert=%q, member=%q)`", e.Slug, m.ID)
			} else if m.AgentPath != "" {
				line += fmt.Sprintf(" — 可用 `expert_read_file(expert=%q, path=%q)` 读取详细设定", e.Slug, m.AgentPath)
			}
			b.WriteString(line + "\n")
		}
	}

	// 专家专属技能与资产隔离作用域说明
	inlineSet := map[string]bool{}
	for _, d := range inlineSkills {
		inlineSet[strings.ToLower(d.Name)] = true
	}
	if e.Bundle != nil && (len(e.Bundle.Skills) > 0 || len(e.Bundle.Rules) > 0 || len(e.Bundle.References) > 0) {
		b.WriteString("\n## 专家专属技能与资料（仅本专家作用域使用，不与全局技能混淆）\n")
		if !isTeam {
			writeIsolationPathRules(&b, e.Slug, localDir)
		}
		if len(e.Bundle.Skills) > 0 {
			b.WriteString("### 专属技能清单\n")
			for _, sk := range e.Bundle.Skills {
				line := "- **" + sk.Name + "**"
				if inlineSet[strings.ToLower(sk.Name)] {
					line += " [已自动内联到下方]"
				}
				if sk.Description != "" {
					line += "：" + sk.Description
				}
				if sk.SkillMDPath != "" && !inlineSet[strings.ToLower(sk.Name)] {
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

	if len(inlineSkills) > 0 {
		b.WriteString("\n## 已自动加载的启动专属技能（立即生效）\n")
		for _, doc := range inlineSkills {
			fmt.Fprintf(&b, "\n### 专属技能：%s（`%s`）\n\n%s\n", doc.Name, doc.Path, doc.Content)
		}
	}

	b.WriteString("\n---\n\n请以该专家身份、原则与交付物模板协助用户完成接下来的工作。\n\n")
	b.WriteString(strings.TrimSpace(e.Prompt))
	return b.String()
}
