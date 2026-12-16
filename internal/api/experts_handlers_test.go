package api

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"

	"lumen/internal/task"
)

func TestCatalogExpertsGlobalAndProjectOverride(t *testing.T) {
	f := newCollabFixture(t)

	// 1) 未加入任何项目的 outsider 也能访问全部内置专家（全员默认可用）。
	var list struct {
		Experts []task.CatalogExpert `json:"experts"`
	}
	f.ok(t, "outsider", "GET", "/api/experts", nil, &list)
	if len(list.Experts) != 3 {
		t.Fatalf("builtin catalog count = %d, want 3: %+v", len(list.Experts), list.Experts)
	}
	for _, ex := range list.Experts {
		if ex.Prompt != "" {
			t.Errorf("list without includePrompt must omit prompt for %s", ex.Slug)
		}
		if ex.Category != "product" {
			t.Errorf("%s category = %q, want product", ex.Slug, ex.Category)
		}
	}

	// 按分类和关键词筛选。
	f.ok(t, "outsider", "GET", "/api/experts?category=engineering", nil, &list)
	if len(list.Experts) != 0 {
		t.Fatalf("engineering filter = %+v, want empty", list.Experts)
	}
	f.ok(t, "outsider", "GET", "/api/experts?q=原型", nil, &list)
	if len(list.Experts) != 1 || list.Experts[0].Slug != "rapid-prototyping-engineer" {
		t.Fatalf("keyword filter = %+v", list.Experts)
	}

	// 2) 读取内置专家完整详情。
	var ux task.CatalogExpert
	f.ok(t, "outsider", "GET", "/api/experts/user-experience-researcher", nil, &ux)
	if ux.Name != "用户体验研究员" || !strings.Contains(ux.Prompt, "UX Researcher") {
		t.Fatalf("ux detail = %+v", ux)
	}

	// 3) 项目管理员添加一个自定义专家，以及对内置专家的项目定制覆盖。
	f.ok(t, "owner", "POST", "/api/projects/"+f.project.ID+"/experts", map[string]any{
		"name":         "Go 后端架构师",
		"description":  "负责 Lumen 后端架构评审",
		"prompt":       "你是 Go 后端架构师，严控事务边界与 SQLite 并发锁。",
		"runtimeAlias": "go-backend-architect",
		"source":       "custom",
	}, nil)
	f.ok(t, "owner", "POST", "/api/projects/"+f.project.ID+"/experts", map[string]any{
		"name":         "用户体验研究员（B端定制）",
		"description":  "聚焦企业 SaaS 体验调研",
		"prompt":       "按企业 B 端 SaaS 场景执行用户研究，统一输出中文报告。",
		"runtimeAlias": "user-experience-researcher",
		"source":       "builtin",
	}, nil)

	// outsider 看不到项目自定义专家，传 project= 会 404。
	f.want(t, "outsider", "GET", "/api/experts?project="+f.project.ID, nil, 404, "not_found")
	f.ok(t, "outsider", "GET", "/api/experts", nil, &list)
	if len(list.Experts) != 3 {
		t.Fatalf("outsider must not see project experts: %+v", list.Experts)
	}

	// 项目成员 peer 指定 project 读取时，内置同 slug 被项目定制覆盖，且包含项目自定义专家。
	f.ok(t, "peer", "GET", "/api/experts?project="+f.project.ID, nil, &list)
	if len(list.Experts) != 4 {
		t.Fatalf("peer scoped experts = %d, want 4: %+v", len(list.Experts), list.Experts)
	}
	var uxOverridden task.CatalogExpert
	f.ok(t, "peer", "GET", "/api/experts/user-experience-researcher?project="+f.project.ID, nil, &uxOverridden)
	if uxOverridden.Name != "用户体验研究员（B端定制）" || !strings.Contains(uxOverridden.Prompt, "B 端 SaaS") || uxOverridden.Emoji != "🔬" {
		t.Fatalf("overridden ux = %+v", uxOverridden)
	}

	// peer 不带 project 也能查到自己所在项目的自定义专家。
	var arch task.CatalogExpert
	f.ok(t, "peer", "GET", "/api/experts/go-backend-architect", nil, &arch)
	if arch.Name != "Go 后端架构师" || arch.ProjectID != f.project.ID {
		t.Fatalf("project custom expert = %+v", arch)
	}
}

func TestHubExpertCreateSubmitApproveRejectFlow(t *testing.T) {
	f := newCollabFixture(t)

	// 1) 普通成员 peer 创建草稿专家（含分类、标签、简介），只有自己能看到。
	var created task.CatalogExpert
	f.ok(t, "peer", "POST", "/api/experts", map[string]any{
		"name":        "高级开发工程师",
		"subtitle":    "吴八哥",
		"slug":        "senior-fullstack-dev",
		"category":    "engineering",
		"tags":        []string{"全栈开发", "架构设计", "代码质量"},
		"description": "10年以上全栈经验，精通多种语言和框架，以严谨的工程纪律交付可运行的高质量代码",
		"emoji":       "🧑‍💻",
		"prompt":      "# 高级开发工程师\n坚持代码质量与自动化测试。",
	}, &created)
	if created.ID == "" || created.Status != task.ExpertStatusDraft || len(created.Tags) != 3 {
		t.Fatalf("created draft = %+v", created)
	}

	var list struct {
		Experts      []task.CatalogExpert `json:"experts"`
		PendingCount int                  `json:"pendingCount"`
	}
	// 草稿不出现在公共列表，其他成员也不可直读。
	f.ok(t, "outsider", "GET", "/api/experts", nil, &list)
	if len(list.Experts) != 3 {
		t.Fatalf("draft leaked into public catalog: %+v", list.Experts)
	}
	f.want(t, "outsider", "GET", "/api/experts/senior-fullstack-dev", nil, 404, "not_found")
	// 本人在 scope=mine 可以看到。
	f.ok(t, "peer", "GET", "/api/experts?scope=mine", nil, &list)
	if len(list.Experts) != 1 || list.Experts[0].ID != created.ID {
		t.Fatalf("mine list = %+v", list.Experts)
	}

	// 2) peer 提交发布 → 进入 pending，非管理员不能看 pending 队列或审核。
	var submitted task.CatalogExpert
	f.ok(t, "peer", "POST", "/api/experts/"+created.ID+"/submit", nil, &submitted)
	if submitted.Status != task.ExpertStatusPending {
		t.Fatalf("submitted status = %q, want pending", submitted.Status)
	}
	f.want(t, "peer", "GET", "/api/experts?scope=pending", nil, 403, "forbidden")
	f.want(t, "peer", "POST", "/api/admin/experts/"+created.ID+"/approve", nil, 403, "forbidden")

	// 3) 站点管理员看到待审核队列，先驳回附原因。
	f.ok(t, "root", "GET", "/api/experts?scope=pending", nil, &list)
	if len(list.Experts) != 1 || list.PendingCount != 1 {
		t.Fatalf("admin pending list = %+v, count=%d", list.Experts, list.PendingCount)
	}
	var rejected task.CatalogExpert
	f.ok(t, "root", "POST", "/api/admin/experts/"+created.ID+"/reject", map[string]any{
		"note": "请补充交付物规范",
	}, &rejected)
	if rejected.Status != task.ExpertStatusRejected || rejected.ReviewNote != "请补充交付物规范" {
		t.Fatalf("rejected = %+v", rejected)
	}

	// 4) peer 修改并重新提交发布，管理员审核通过。
	var resub task.CatalogExpert
	f.ok(t, "peer", "PATCH", "/api/experts/"+created.ID, map[string]any{
		"prompt": "# 高级开发工程师\n坚持代码质量、自动化测试与清晰的交付物清单。",
		"submit": true,
	}, &resub)
	if resub.Status != task.ExpertStatusPending {
		t.Fatalf("resubmitted status = %q, want pending", resub.Status)
	}
	var approved task.CatalogExpert
	f.ok(t, "root", "POST", "/api/admin/experts/"+created.ID+"/approve", map[string]any{
		"note": "规范清晰，通过",
	}, &approved)
	if approved.Status != task.ExpertStatusPublished {
		t.Fatalf("approved status = %q, want published", approved.Status)
	}

	// 5) 审核通过后，全体团队成员（含 outsider）在公共列表、按标签搜索和详情中都能立刻使用，且阅读计入热度。
	f.ok(t, "outsider", "GET", "/api/experts?category=engineering&q=架构设计", nil, &list)
	if len(list.Experts) != 1 || list.Experts[0].Slug != "senior-fullstack-dev" {
		t.Fatalf("public search by category+tag = %+v", list.Experts)
	}
	var detail task.CatalogExpert
	f.ok(t, "outsider", "GET", "/api/experts/senior-fullstack-dev", nil, &detail)
	if detail.UsageCount != 1 || !strings.Contains(detail.Prompt, "交付物清单") {
		t.Fatalf("approved detail = %+v", detail)
	}

	// 6) 排序：最热排前。
	f.ok(t, "outsider", "GET", "/api/experts?sort=hot", nil, &list)
	if len(list.Experts) < 4 || list.Experts[0].Slug != "senior-fullstack-dev" {
		t.Fatalf("sort=hot first = %+v", list.Experts)
	}

	// 7) 普通成员再次修改已发布专家，自动回到 pending 重新审核。
	var edited task.CatalogExpert
	f.ok(t, "peer", "PATCH", "/api/experts/"+created.ID, map[string]any{
		"description": "更新后的简介",
	}, &edited)
	if edited.Status != task.ExpertStatusPending {
		t.Fatalf("non-admin edit published must return to pending, got %q", edited.Status)
	}
}

func makeBundleTarGz(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range entries {
		b := []byte(content)
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(b))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(b); err != nil {
			t.Fatal(err)
		}
	}
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

func TestHubExpertBundleUploadDownloadAndFiles(t *testing.T) {
	f := newCollabFixture(t)
	tgz := makeBundleTarGz(t, map[string]string{
		"./.codebuddy-plugin/plugin.json": `{
			"name": "bundle-arch-team",
			"version": "1.0.0",
			"expertType": "team",
			"agentName": "lead",
			"displayName": {"zh": "架构专家团"},
			"profession": {"zh": "架构专家团"},
			"displayDescription": {"zh": "多角色架构协同团队"},
			"categoryId": "02-Engineering",
			"avatar": "avatars/team.png",
			"tags": [{"zh": "架构设计"}, {"zh": "专家协作"}],
			"quickPrompts": [{"zh": "帮我输出系统架构方案"}],
			"members": [
				{"id": "lead", "displayName": {"zh": "主架构师"}, "profession": {"zh": "Lead"}, "role": "lead"},
				{"id": "sec", "displayName": {"zh": "安全专家"}, "profession": {"zh": "Security"}, "role": "member"}
			]
		}`,
		"./agents/lead.md":                     "# Lead Architect\n负责整体架构编排。",
		"./agents/sec.md":                      "# Security Architect\n负责安全威胁建模。",
		"./avatars/team.png":                   "\x89PNG\r\n\x1a\nfake-png",
		"./skills/arch-diagram/SKILL.md":       "---\nname: arch-diagram\ndescription: 生成架构图\n---\n# Arch Diagram",
		"./skills/arch-diagram/scripts/gen.py": "print('diagram')",
		"./rules/review.md":                    "# 评审规范",
	})

	// 1) 普通成员 peer 上传压缩包并提交审核
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", "bundle-arch-team.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write(tgz)
	_ = mw.WriteField("submit", "1")
	_ = mw.Close()

	req, _ := http.NewRequest("POST", f.ts.URL+"/api/experts/upload-bundle", &body)
	req.Header.Set("Authorization", "Bearer "+f.tokens["peer"])
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 201 {
		t.Fatalf("upload bundle status=%d body=%s", resp.StatusCode, raw)
	}
	var uploaded task.CatalogExpert
	if err := json.Unmarshal(raw, &uploaded); err != nil {
		t.Fatal(err)
	}
	if uploaded.Status != task.ExpertStatusPending || uploaded.ExpertType != "team" ||
		len(uploaded.TeamMembers) != 2 || uploaded.Bundle == nil || !uploaded.Bundle.HasScripts {
		t.Fatalf("uploaded bundle = %+v", uploaded)
	}

	// 2) 未审核前 outsider 看不到头像与压缩包
	f.want(t, "outsider", "GET", "/api/experts/"+uploaded.ID+"/bundle", nil, 404, "not_found")
	// 管理员审核通过
	f.ok(t, "root", "POST", "/api/admin/experts/"+uploaded.ID+"/approve", nil, nil)

	// 3) 审核通过后，outsider 可获取头像、下载归档并按需读取包内专属技能文件
	reqAv, _ := http.NewRequest("GET", f.ts.URL+"/api/experts/"+uploaded.ID+"/avatar", nil)
	reqAv.Header.Set("Authorization", "Bearer "+f.tokens["outsider"])
	avResp, err := http.DefaultClient.Do(reqAv)
	if err != nil {
		t.Fatal(err)
	}
	avResp.Body.Close()
	if avResp.StatusCode != 200 || avResp.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("avatar status=%d ct=%s", avResp.StatusCode, avResp.Header.Get("Content-Type"))
	}

	reqDl, _ := http.NewRequest("GET", f.ts.URL+"/api/experts/"+uploaded.ID+"/bundle", nil)
	reqDl.Header.Set("Authorization", "Bearer "+f.tokens["outsider"])
	dlResp, err := http.DefaultClient.Do(reqDl)
	if err != nil {
		t.Fatal(err)
	}
	dlBytes, _ := io.ReadAll(dlResp.Body)
	dlResp.Body.Close()
	if dlResp.StatusCode != 200 || !bytes.Equal(dlBytes, tgz) {
		t.Fatalf("bundle download mismatch status=%d len=%d", dlResp.StatusCode, len(dlBytes))
	}

	var fileOut struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	f.ok(t, "outsider", "GET", "/api/experts/"+uploaded.ID+"/files?path=skills/arch-diagram/SKILL.md", nil, &fileOut)
	if !strings.Contains(fileOut.Content, "生成架构图") {
		t.Fatalf("bundle file content = %q", fileOut.Content)
	}
}
