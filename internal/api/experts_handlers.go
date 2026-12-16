package api

import (
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/go-chi/chi/v5"

	"lumen/internal/db"
	"lumen/internal/experts"
	"lumen/internal/task"
)

// handleCatalogExpertsList 返回专家列表，支持三种视图：
//   - scope=public（缺省）：内置专家 + 管理员已审核通过的团队专家（若带 project 再合并该项目定制专家）；
//   - scope=mine：当前登录用户自己创建的专家（草稿 / 待审核 / 已发布 / 已驳回）；
//   - scope=pending（仅站点管理员）：等待审核的团队专家。
//
// 同时支持 ?category=、?q=、?sort=composite|hot|latest、?includePrompt=1。
func (s *Server) handleCatalogExpertsList(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	isSiteAdmin := user.Role == "admin"
	q := r.URL.Query()
	scope := strings.ToLower(strings.TrimSpace(q.Get("scope")))
	if scope == "" {
		scope = "public"
	}
	projectID := strings.TrimSpace(q.Get("project"))
	category := strings.ToLower(strings.TrimSpace(q.Get("category")))
	keyword := strings.ToLower(strings.TrimSpace(q.Get("q")))
	sortBy := strings.ToLower(strings.TrimSpace(q.Get("sort")))
	includePrompt := q.Get("includePrompt") == "1"

	var catalog []task.CatalogExpert
	switch scope {
	case "mine":
		rows, err := s.DB.ListHubExperts(db.HubExpertQuery{AuthorID: user.ID})
		if err != nil {
			writeCollabErr(w, err)
			return
		}
		catalog = rows
	case "pending":
		if !isSiteAdmin {
			writeErr(w, 403, "forbidden")
			return
		}
		rows, err := s.DB.ListHubExperts(db.HubExpertQuery{Status: task.ExpertStatusPending})
		if err != nil {
			writeCollabErr(w, err)
			return
		}
		catalog = rows
	default:
		published, err := s.DB.ListHubExperts(db.HubExpertQuery{Status: task.ExpertStatusPublished})
		if err != nil {
			writeCollabErr(w, err)
			return
		}
		projExperts, err := s.DB.ListEnabledExpertsForUser(user.ID, projectID)
		if err != nil {
			writeCollabErr(w, err)
			return
		}
		catalog = mergeCatalogExperts(experts.Builtin(), published, projExperts, projectID != "")
	}

	out := make([]task.CatalogExpert, 0, len(catalog))
	for _, item := range catalog {
		if category != "" && !strings.EqualFold(item.Category, category) {
			continue
		}
		if keyword != "" && !matchesExpertKeyword(item, keyword) {
			continue
		}
		if !includePrompt {
			item.Prompt = ""
		}
		out = append(out, item)
	}
	sortCatalogExperts(out, sortBy)

	resp := map[string]any{"experts": out}
	if isSiteAdmin {
		if n, err := s.DB.CountPendingHubExperts(); err == nil {
			resp["pendingCount"] = n
		}
	}
	writeJSON(w, 200, resp)
}

// handleCatalogExpertGet 按 id / slug / 名称返回单个专家的完整设定（含 prompt 正文）。
// 查找优先级：指定项目启用专家 → 内置专家 → 已发布/本人/管理员可见的全局专家 → 可见项目自定义专家。
func (s *Server) handleCatalogExpertGet(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	isSiteAdmin := user.Role == "admin"
	rawRef := chi.URLParam(r, "slug")
	if unesc, err := url.PathUnescape(rawRef); err == nil {
		rawRef = unesc
	}
	ref := strings.TrimSpace(rawRef)
	if ref == "" {
		writeErr(w, 404, "not_found")
		return
	}
	projectID := strings.TrimSpace(r.URL.Query().Get("project"))
	projExperts, err := s.DB.ListEnabledExpertsForUser(user.ID, projectID)
	if err != nil {
		writeCollabErr(w, err)
		return
	}

	builtins := experts.Builtin()
	builtinBySlug := make(map[string]task.CatalogExpert, len(builtins))
	for _, b := range builtins {
		builtinBySlug[b.Slug] = b
	}

	// 1) 若指定了项目，先在项目启用专家中匹配。
	if projectID != "" {
		for _, pe := range projExperts {
			if matchProjectExpert(pe.Expert, ref) {
				writeJSON(w, 200, projectExpertToCatalog(pe, builtinBySlug))
				return
			}
		}
	}

	// 2) 查找内置专家。
	if b, ok := experts.FindBuiltin(ref); ok {
		writeJSON(w, 200, b)
		return
	}

	// 3) 查找全局专家库（已发布 / 本人创建的草稿待审驳回 / 管理员可看全部）。
	if hub, err := s.DB.FindHubExpertForUser(user.ID, isSiteAdmin, ref); err == nil {
		if hub.Status == task.ExpertStatusPublished && r.URL.Query().Get("track") != "0" {
			_ = s.DB.IncrementHubExpertUsage(hub.ID)
			hub.UsageCount++
		}
		writeJSON(w, 200, hub)
		return
	}

	// 4) 未指定项目时，再从调用者可见的未归档项目已启用专家中匹配。
	if projectID == "" {
		for _, pe := range projExperts {
			if matchProjectExpert(pe.Expert, ref) {
				writeJSON(w, 200, projectExpertToCatalog(pe, builtinBySlug))
				return
			}
		}
	}

	writeErr(w, 404, "not_found")
}

// handleHubExpertCreate 登录成员创建专家；submit=true 时普通成员进入待审核，管理员直接发布。
func (s *Server) handleHubExpertCreate(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	var in task.HubExpertUpdate
	if !decodeJSON(w, r, &in) {
		return
	}
	if errs := in.Validate(true); len(errs) > 0 {
		writeValidation(w, errs)
		return
	}
	if in.Submit != nil && *in.Submit && user.Role == "admin" && in.Slug != nil {
		if _, isBuiltin := experts.FindBuiltin(*in.Slug); isBuiltin {
			writeErr(w, 409, "conflict")
			return
		}
	}
	ex, err := s.DB.CreateHubExpert(user.ID, user.Role == "admin", in)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 201, ex)
}

// handleHubExpertUpdate 作者本人或站点管理员编辑专家。
func (s *Server) handleHubExpertUpdate(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	var in task.HubExpertUpdate
	if !decodeJSON(w, r, &in) {
		return
	}
	if errs := in.Validate(false); len(errs) > 0 {
		writeValidation(w, errs)
		return
	}
	ex, err := s.DB.UpdateHubExpert(user.ID, user.Role == "admin", chi.URLParam(r, "id"), in)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, ex)
}

// handleHubExpertDelete 作者本人或站点管理员删除专家。
func (s *Server) handleHubExpertDelete(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	if err := s.DB.DeleteHubExpert(user.ID, user.Role == "admin", chi.URLParam(r, "id")); err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handleHubExpertSubmit 提交发布审核（普通成员 → pending，站点管理员 → 直接 published）。
func (s *Server) handleHubExpertSubmit(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id := chi.URLParam(r, "id")
	if existing, err := s.DB.GetHubExpertByID(id); err == nil {
		if _, isBuiltin := experts.FindBuiltin(existing.Slug); isBuiltin {
			writeErr(w, 409, "conflict")
			return
		}
	}
	ex, err := s.DB.SubmitHubExpert(user.ID, user.Role == "admin", id)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, ex)
}

// handleHubExpertWithdraw 撤回待审或下架专家为草稿。
func (s *Server) handleHubExpertWithdraw(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	ex, err := s.DB.WithdrawHubExpert(user.ID, user.Role == "admin", chi.URLParam(r, "id"))
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, ex)
}

// handleAdminExpertApprove 站点管理员审核通过专家，全员立即可见。
func (s *Server) handleAdminExpertApprove(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id := chi.URLParam(r, "id")
	var in struct {
		Note string `json:"note"`
	}
	if r.ContentLength > 0 {
		if !decodeJSON(w, r, &in) {
			return
		}
	}
	if existing, err := s.DB.GetHubExpertByID(id); err == nil {
		if _, isBuiltin := experts.FindBuiltin(existing.Slug); isBuiltin {
			writeErr(w, 409, "conflict")
			return
		}
	}
	ex, err := s.DB.ApproveHubExpert(user.ID, id, in.Note)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, ex)
}

// handleAdminExpertReject 站点管理员驳回专家申请。
func (s *Server) handleAdminExpertReject(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	var in struct {
		Note string `json:"note"`
	}
	if r.ContentLength > 0 {
		if !decodeJSON(w, r, &in) {
			return
		}
	}
	ex, err := s.DB.RejectHubExpert(user.ID, chi.URLParam(r, "id"), in.Note)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, ex)
}

func mergeCatalogExperts(
	builtins []task.CatalogExpert,
	published []task.CatalogExpert,
	projExperts []db.EnabledProjectExpert,
	scopedProject bool,
) []task.CatalogExpert {
	baseBySlug := make(map[string]task.CatalogExpert, len(builtins)+len(published))
	for _, b := range builtins {
		baseBySlug[b.Slug] = b
	}
	for _, p := range published {
		if _, exists := baseBySlug[p.Slug]; !exists {
			baseBySlug[p.Slug] = p
		}
	}

	out := make([]task.CatalogExpert, 0, len(builtins)+len(published)+len(projExperts))
	if scopedProject {
		overridden := make(map[string]task.CatalogExpert)
		var extras []task.CatalogExpert
		for _, pe := range projExperts {
			item := projectExpertToCatalog(pe, baseBySlug)
			if _, isBase := baseBySlug[item.Slug]; isBase {
				overridden[item.Slug] = item
			} else {
				extras = append(extras, item)
			}
		}
		for _, b := range builtins {
			if ov, ok := overridden[b.Slug]; ok {
				out = append(out, ov)
			} else {
				out = append(out, b)
			}
		}
		for _, p := range published {
			if _, dupBuiltin := findBySlug(builtins, p.Slug); dupBuiltin {
				continue
			}
			if ov, ok := overridden[p.Slug]; ok {
				out = append(out, ov)
			} else {
				out = append(out, p)
			}
		}
		out = append(out, extras...)
		return out
	}

	// 全局视角：内置专家 + 已发布团队专家 + 项目独立定制专家。
	out = append(out, builtins...)
	for _, p := range published {
		if _, dupBuiltin := findBySlug(builtins, p.Slug); dupBuiltin {
			continue
		}
		out = append(out, p)
	}
	for _, pe := range projExperts {
		slug := projectExpertSlug(pe.Expert)
		if b, isBase := baseBySlug[slug]; isBase {
			if strings.TrimSpace(pe.Prompt) == "" || strings.TrimSpace(pe.Prompt) == strings.TrimSpace(b.Prompt) {
				continue
			}
		}
		out = append(out, projectExpertToCatalog(pe, baseBySlug))
	}
	return out
}

func findBySlug(list []task.CatalogExpert, slug string) (task.CatalogExpert, bool) {
	for _, item := range list {
		if strings.EqualFold(item.Slug, slug) {
			return item, true
		}
	}
	return task.CatalogExpert{}, false
}

func sortCatalogExperts(list []task.CatalogExpert, sortBy string) {
	switch sortBy {
	case "hot":
		sort.SliceStable(list, func(i, j int) bool {
			if list[i].UsageCount != list[j].UsageCount {
				return list[i].UsageCount > list[j].UsageCount
			}
			return list[i].UpdatedAt > list[j].UpdatedAt
		})
	case "latest":
		sort.SliceStable(list, func(i, j int) bool {
			if list[i].UpdatedAt != list[j].UpdatedAt {
				return list[i].UpdatedAt > list[j].UpdatedAt
			}
			return list[i].CreatedAt > list[j].CreatedAt
		})
	default:
		// 综合：内置专家靠前，其余按热度 + 更新时间综合排。
		sort.SliceStable(list, func(i, j int) bool {
			bi := list[i].Source == task.ExpertBuiltin && list[i].ProjectID == ""
			bj := list[j].Source == task.ExpertBuiltin && list[j].ProjectID == ""
			if bi != bj {
				return bi
			}
			if list[i].UsageCount != list[j].UsageCount {
				return list[i].UsageCount > list[j].UsageCount
			}
			return list[i].UpdatedAt > list[j].UpdatedAt
		})
	}
}

func projectExpertSlug(e task.Expert) string {
	if s := task.NormalizeExpertSlug(e.RuntimeAlias); s != "" {
		return s
	}
	if s := task.NormalizeExpertSlug(e.Name); s != "" {
		return s
	}
	return e.ID
}

func matchProjectExpert(e task.Expert, ref string) bool {
	q := strings.TrimSpace(ref)
	if q == "" {
		return false
	}
	qNorm := task.NormalizeExpertSlug(q)
	slug := projectExpertSlug(e)
	return strings.EqualFold(e.ID, q) ||
		strings.EqualFold(slug, q) ||
		(qNorm != "" && slug == qNorm) ||
		strings.EqualFold(strings.TrimSpace(e.RuntimeAlias), q) ||
		strings.EqualFold(strings.TrimSpace(e.Name), q)
}

func projectExpertToCatalog(pe db.EnabledProjectExpert, baseBySlug map[string]task.CatalogExpert) task.CatalogExpert {
	slug := projectExpertSlug(pe.Expert)
	item := task.CatalogExpert{
		Slug:        slug,
		Name:        pe.Name,
		Category:    "general",
		Tags:        []string{},
		Description: pe.Description,
		Source:      pe.Source,
		Status:      task.ExpertStatusPublished,
		Provider:    pe.Provider,
		Version:     pe.Version,
		Skills:      []string{},
		Prompt:      pe.Prompt,
		ProjectID:   pe.ProjectID,
		ProjectName: pe.ProjectName,
		CreatedAt:   pe.CreatedAt,
		UpdatedAt:   pe.UpdatedAt,
	}
	if icon := strings.TrimSpace(pe.Icon); icon != "" {
		if strings.HasPrefix(icon, "http://") || strings.HasPrefix(icon, "https://") || strings.HasPrefix(icon, "/") {
			item.Icon = icon
		} else {
			item.Emoji = icon
		}
	}
	if base, ok := baseBySlug[slug]; ok {
		item.Category = base.Category
		item.Subtitle = base.Subtitle
		item.Tags = append([]string(nil), base.Tags...)
		if item.Emoji == "" {
			item.Emoji = base.Emoji
		}
		if item.Icon == "" {
			item.Icon = base.Icon
		}
		if item.Color == "" {
			item.Color = base.Color
		}
		if item.Vibe == "" {
			item.Vibe = base.Vibe
		}
		item.Skills = append([]string(nil), base.Skills...)
		if strings.TrimSpace(item.Description) == "" {
			item.Description = base.Description
		}
		if strings.TrimSpace(item.Prompt) == "" {
			item.Prompt = base.Prompt
		}
	}
	return item
}

func matchesExpertKeyword(item task.CatalogExpert, kw string) bool {
	if strings.Contains(strings.ToLower(item.Slug), kw) ||
		strings.Contains(strings.ToLower(item.Name), kw) ||
		strings.Contains(strings.ToLower(item.Subtitle), kw) ||
		strings.Contains(strings.ToLower(item.Description), kw) ||
		strings.Contains(strings.ToLower(item.Vibe), kw) ||
		strings.Contains(strings.ToLower(item.ProjectName), kw) {
		return true
	}
	for _, t := range item.Tags {
		if strings.Contains(strings.ToLower(t), kw) {
			return true
		}
	}
	for _, s := range item.Skills {
		if strings.Contains(strings.ToLower(s), kw) {
			return true
		}
	}
	return false
}
