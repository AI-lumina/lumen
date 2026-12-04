package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"lumen/internal/db"
	"lumen/internal/task"
)

// collabFixture 是一组现成的协作数据：站点 admin root、项目管理员 owner、成员 peer、圈外人
// outsider，以及 owner 建的项目。tokens 的键是用户名。
type collabFixture struct {
	s        *Server
	ts       *httptest.Server
	root     *db.User
	owner    *db.User
	peer     *db.User
	outsider *db.User
	project  *task.Project
	tokens   map[string]string
}

func newCollabFixture(t *testing.T) *collabFixture {
	t.Helper()
	s, ts := newTestServer(t)
	f := &collabFixture{s: s, ts: ts, tokens: map[string]string{}}
	for _, name := range []string{"root", "owner", "peer", "outsider"} {
		u := mustCreateUser(t, s, name) // 第一个用户 root 是站点 admin
		f.tokens[name] = loginAs(t, ts, u)
		switch name {
		case "root":
			f.root = u
		case "owner":
			f.owner = u
		case "peer":
			f.peer = u
		case "outsider":
			f.outsider = u
		}
	}
	// 直接走 db 建项目，省得每个测试都先过一遍 API
	var err error
	if f.project, err = s.DB.CreateProject(db.CreateProjectParams{Name: "门户", CreatedBy: f.owner.ID}); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.SetProjectMember(f.project.ID, f.peer.ID, "member", f.owner.ID); err != nil {
		t.Fatal(err)
	}
	return f
}

func pstr(s string) *string { return &s }

// do 以 user 的身份发请求；body 非 nil 时按 JSON 发送。返回状态码与响应体。
func (f *collabFixture) do(t *testing.T, user, method, path string, body any) (int, []byte) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, f.ts.URL+path, rd)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+f.tokens[user])
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, b
}

// ok 断言 2xx，并把响应体解码进 out（out 可以是 nil）。
func (f *collabFixture) ok(t *testing.T, user, method, path string, body, out any) {
	t.Helper()
	code, raw := f.do(t, user, method, path, body)
	if code < 200 || code > 299 {
		t.Fatalf("%s %s as %s: status %d, body %s", method, path, user, code, raw)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			t.Fatalf("%s %s: bad json: %v\n%s", method, path, err, raw)
		}
	}
}

// want 断言状态码与错误码，返回响应体。
func (f *collabFixture) want(t *testing.T, user, method, path string, body any, status int, errCode string) []byte {
	t.Helper()
	code, raw := f.do(t, user, method, path, body)
	if code != status {
		t.Fatalf("%s %s as %s: status %d, want %d, body %s", method, path, user, code, status, raw)
	}
	if errCode != "" {
		var got struct {
			Error string `json:"error"`
		}
		if err := json.Unmarshal(raw, &got); err != nil || got.Error != errCode {
			t.Fatalf("%s %s as %s: error = %q, want %q (body %s)", method, path, user, got.Error, errCode, raw)
		}
	}
	return raw
}

// mustCreateTask 直接走 db 建一个任务，返回它。
func (f *collabFixture) mustCreateTask(t *testing.T, title string) *task.Task {
	t.Helper()
	tk, err := f.s.DB.CreateTask(db.NewTask{ProjectID: f.project.ID, CreatedBy: f.owner.ID,
		Fields: task.TaskUpdate{Title: pstr(title)}})
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func TestProjectEndpoints(t *testing.T) {
	f := newCollabFixture(t)
	id := f.project.ID

	// 列表：成员看得到，圈外人看不到，站点 admin 全看
	var list struct {
		Projects []task.ProjectSummary `json:"projects"`
	}
	f.ok(t, "peer", "GET", "/api/projects", nil, &list)
	if len(list.Projects) != 1 || list.Projects[0].Role != "member" || len(list.Projects[0].Counts) != 4 {
		t.Fatalf("peer list = %+v", list.Projects)
	}
	f.ok(t, "outsider", "GET", "/api/projects", nil, &list)
	if len(list.Projects) != 0 {
		t.Errorf("outsider list = %+v", list.Projects)
	}
	f.ok(t, "root", "GET", "/api/projects", nil, &list)
	if len(list.Projects) != 1 || list.Projects[0].Role != "site_admin" {
		t.Errorf("site admin list = %+v", list.Projects)
	}
	f.want(t, "nobody", "GET", "/api/projects", nil, 401, "unauthorized")

	// 详情：不可见与不存在都是 404
	var pr task.Project
	f.ok(t, "owner", "GET", "/api/projects/"+id, nil, &pr)
	if pr.Role != "admin" || len(pr.Members) != 2 || pr.Name != "门户" {
		t.Errorf("owner view = %+v", pr)
	}
	f.want(t, "outsider", "GET", "/api/projects/"+id, nil, 404, "not_found")
	f.want(t, "peer", "GET", "/api/projects/no-such", nil, 404, "not_found")

	// 创建：任何登录用户都可以，创建者成为项目管理员；名字必填
	var created task.Project
	f.ok(t, "outsider", "POST", "/api/projects", map[string]any{"name": "另一个项目", "goal": "目标"}, &created)
	if created.Role != "admin" || len(created.Members) != 1 || created.Goal != "目标" {
		t.Errorf("created = %+v", created)
	}
	raw := f.want(t, "outsider", "POST", "/api/projects", map[string]any{"name": "  "}, 400, "validation_failed")
	var bad struct {
		Detail []task.ValidationError `json:"detail"`
	}
	if err := json.Unmarshal(raw, &bad); err != nil || len(bad.Detail) == 0 || bad.Detail[0].Field != "name" {
		t.Errorf("validation detail = %s", raw)
	}
	f.want(t, "outsider", "POST", "/api/projects", map[string]any{}, 400, "validation_failed")
	f.want(t, "outsider", "POST", "/api/projects", "not an object", 400, "bad_request")

	// 修改：只有项目管理员；「关联即同意」开关也在这里
	f.want(t, "peer", "PATCH", "/api/projects/"+id, map[string]any{"name": "x"}, 403, "forbidden")
	f.want(t, "outsider", "PATCH", "/api/projects/"+id, map[string]any{"name": "x"}, 404, "not_found")
	f.ok(t, "owner", "PATCH", "/api/projects/"+id, map[string]any{"linkConsent": true, "name": "门户 v2"}, &pr)
	if !pr.LinkConsent || pr.Name != "门户 v2" {
		t.Errorf("after patch = %+v", pr)
	}
	f.ok(t, "root", "PATCH", "/api/projects/"+id, map[string]any{"description": "一句话"}, &pr) // 站点 admin 不是成员也能管
	if pr.Description != "一句话" {
		t.Errorf("site admin patch = %+v", pr)
	}
	// 改动进了动态
	events, _, err := f.s.DB.ListEvents(db.EventQuery{UserID: f.owner.ID, ProjectID: id})
	if err != nil {
		t.Fatal(err)
	}
	updates := 0
	for _, e := range events {
		if e.Kind == "project_updated" {
			updates++
		}
	}
	if updates != 2 {
		t.Errorf("project_updated events = %d, want 2", updates)
	}

	// 有任务的项目不能删；没任务的可以，且只有项目管理员能删
	f.mustCreateTask(t, "有历史")
	f.want(t, "owner", "DELETE", "/api/projects/"+id, nil, 400, "project_has_tasks")
	f.want(t, "peer", "DELETE", "/api/projects/"+created.ID, nil, 404, "not_found")

	// 归档后只读：改不了，也删不了（对已归档项目的写操作一律 read_only，先于其它判断）
	f.ok(t, "owner", "POST", "/api/projects/"+id+"/archive", nil, nil)
	f.ok(t, "owner", "GET", "/api/projects/"+id, nil, &pr)
	if pr.ArchivedAt == nil {
		t.Fatal("archive did not take effect")
	}
	f.want(t, "owner", "PATCH", "/api/projects/"+id, map[string]any{"name": "x"}, 403, "read_only")
	f.want(t, "owner", "DELETE", "/api/projects/"+id, nil, 403, "read_only")

	f.ok(t, "outsider", "DELETE", "/api/projects/"+created.ID, nil, nil)
	f.want(t, "outsider", "GET", "/api/projects/"+created.ID, nil, 404, "not_found")
}

func TestMemberAndRepoEndpoints(t *testing.T) {
	f := newCollabFixture(t)
	id := f.project.ID

	// 只有项目管理员能动成员
	f.want(t, "peer", "POST", "/api/projects/"+id+"/members", map[string]any{"username": "outsider"}, 403, "forbidden")
	f.want(t, "outsider", "POST", "/api/projects/"+id+"/members", map[string]any{"username": "outsider"}, 404, "not_found")
	f.want(t, "owner", "POST", "/api/projects/"+id+"/members", map[string]any{"username": "nobody"}, 404, "unknown_user")

	// 按用户名精确添加；加进来之后对方就能看见项目
	var pr task.Project
	f.ok(t, "owner", "POST", "/api/projects/"+id+"/members", map[string]any{"username": "outsider"}, &pr)
	if len(pr.Members) != 3 {
		t.Fatalf("members = %+v", pr.Members)
	}
	f.ok(t, "outsider", "GET", "/api/projects/"+id, nil, &pr)
	if pr.Role != "member" {
		t.Errorf("outsider role = %q", pr.Role)
	}
	// 站点 admin 也能管；角色可以是 admin
	f.ok(t, "root", "POST", "/api/projects/"+id+"/members", map[string]any{"username": "outsider", "role": "admin"}, &pr)
	f.want(t, "owner", "PATCH", "/api/projects/"+id+"/members/"+f.peer.ID, map[string]any{"role": "boss"}, 400, "validation_failed")
	f.ok(t, "owner", "PATCH", "/api/projects/"+id+"/members/"+f.outsider.ID, map[string]any{"role": "member"}, &pr)

	// 最后一名项目管理员不能被移除
	f.want(t, "owner", "DELETE", "/api/projects/"+id+"/members/"+f.owner.ID, nil, 400, "last_admin")
	f.ok(t, "owner", "DELETE", "/api/projects/"+id+"/members/"+f.outsider.ID, nil, nil)
	f.want(t, "owner", "DELETE", "/api/projects/"+id+"/members/"+f.outsider.ID, nil, 404, "not_found")
	// 改一个不是成员的人的角色：404，不会顺手把人加进来
	f.want(t, "owner", "PATCH", "/api/projects/"+id+"/members/"+f.outsider.ID, map[string]any{"role": "member"}, 404, "not_found")
	f.want(t, "outsider", "GET", "/api/projects/"+id, nil, 404, "not_found")

	// 仓库：remote URL 与 host/owner/repo 两种写法，统一成小写
	f.want(t, "peer", "POST", "/api/projects/"+id+"/repos", map[string]any{"repo": "github.com/o/r"}, 403, "forbidden")
	f.want(t, "owner", "POST", "/api/projects/"+id+"/repos", map[string]any{"repo": "not a repo"}, 400, "validation_failed")
	f.ok(t, "owner", "POST", "/api/projects/"+id+"/repos", map[string]any{"repo": "https://GitHub.com/Owner/Repo.git"}, &pr)
	f.ok(t, "owner", "POST", "/api/projects/"+id+"/repos", map[string]any{"repo": "gitlab.com/group/sub/repo"}, &pr)
	if len(pr.Repos) != 2 || pr.Repos[0].Repo != "github.com/owner/repo" || pr.Repos[1].Repo != "gitlab.com/group/sub/repo" {
		t.Fatalf("repos = %+v", pr.Repos)
	}
	// ACL 缺口：2 个成员 × 2 个仓库；站点 admin 的视图里也有
	if len(pr.ACLGaps) != 4 {
		t.Fatalf("acl gaps = %+v", pr.ACLGaps)
	}
	f.ok(t, "root", "GET", "/api/projects/"+id, nil, &pr)
	if len(pr.ACLGaps) != 4 {
		t.Errorf("site admin acl gaps = %+v", pr.ACLGaps)
	}
	// 普通成员拿不到缺口报告。aclGaps 是 omitempty，成员的响应里根本没有这个字段——
	// 必须用一个新的变量接，解码进上面那个 pr 会沿用管理员视图里的旧值。
	var memberView task.Project
	f.ok(t, "peer", "GET", "/api/projects/"+id, nil, &memberView)
	if memberView.ACLGaps != nil {
		t.Errorf("member must not get acl gaps: %+v", memberView.ACLGaps)
	}
	// 摘掉仓库
	first := pr.Repos[0].ID
	f.ok(t, "owner", "DELETE", "/api/projects/"+id+"/repos/"+first, nil, nil)
	f.want(t, "owner", "DELETE", "/api/projects/"+id+"/repos/"+first, nil, 404, "not_found")
}
