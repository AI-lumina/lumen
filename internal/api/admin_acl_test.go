package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// ---- 带 JSON 体 / 断言状态码的请求 helper（镜像 read_test.go 的 authedDo/authedGet）----

// authedSend 带 Bearer 发送任意方法 + JSON 体请求，断言状态码并返回 body。
func authedSend(t *testing.T, ts *httptest.Server, method, token, path, body string, want int) string {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, ts.URL+path, rd)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != want {
		t.Fatalf("%s %s: status=%d want=%d body=%s", method, path, resp.StatusCode, want, b)
	}
	return string(b)
}

// authedPost 带 Bearer 发 POST JSON，断言状态码并返回 body。
func authedPost(t *testing.T, ts *httptest.Server, token, path, body string, want int) string {
	return authedSend(t, ts, http.MethodPost, token, path, body, want)
}

// authedPut 带 Bearer 发 PUT JSON，断言状态码并返回 body。
func authedPut(t *testing.T, ts *httptest.Server, token, path, body string, want int) string {
	return authedSend(t, ts, http.MethodPut, token, path, body, want)
}

// authedDelete 带 Bearer 发 DELETE，断言状态码并返回 body。
func authedDelete(t *testing.T, ts *httptest.Server, token, path string, want int) string {
	return authedSend(t, ts, http.MethodDelete, token, path, "", want)
}

// ---- Task 1：ACL 矩阵端点 ----

type aclMatrix struct {
	Users []struct {
		ID       string `json:"id"`
		Username string `json:"username"`
		Role     string `json:"role"`
	} `json:"users"`
	Repos []struct {
		ID           string `json:"id"`
		Repo         string `json:"repo"`
		LastActivity *int64 `json:"lastActivity"`
	} `json:"repos"`
	Grants [][]string `json:"grants"`
}

func decodeACL(t *testing.T, body string) aclMatrix {
	t.Helper()
	var m aclMatrix
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatalf("bad acl json: %v\n%s", err, body)
	}
	return m
}

func TestAdminACLGetPutMatrix(t *testing.T) {
	s, ts := newTestServer(t)
	createPasswordUser(t, s, "admin", "pw123456") // 第一个用户 = admin
	member := mustCreateUser(t, s, "member")
	repo := mustCreateRepo(t, s, "github.com/o/r")
	if _, err := s.DB.Exec(`UPDATE repos SET last_activity=? WHERE id=?`, 1700000000000, repo); err != nil {
		t.Fatal(err)
	}
	token := login(t, ts, "admin", "pw123456")

	// member 无权读写 admin 矩阵
	memberTok := loginAs(t, ts, member)
	authedPut(t, ts, memberTok, "/api/admin/acl", `{"grants":[]}`, 403)
	authedSend(t, ts, http.MethodGet, memberTok, "/api/admin/acl", "", 403)

	// admin 初始 GET：三键齐全；users=admin+member，repos 含 repo（带 lastActivity），grants 空
	m := decodeACL(t, authedSend(t, ts, http.MethodGet, token, "/api/admin/acl", "", 200))
	if len(m.Users) != 2 || len(m.Repos) != 1 || len(m.Grants) != 0 {
		t.Fatalf("initial matrix: %+v", m)
	}
	if m.Users[0].Username != "admin" || m.Users[0].Role != "admin" ||
		m.Users[1].Username != "member" || m.Users[1].Role != "member" {
		t.Fatalf("user rows: %+v", m.Users)
	}
	if m.Repos[0].ID != repo || m.Repos[0].Repo != "github.com/o/r" ||
		m.Repos[0].LastActivity == nil || *m.Repos[0].LastActivity != 1700000000000 {
		t.Fatalf("repo row: %+v", m.Repos[0])
	}

	// PUT round-trip：授权 member → repo，GET 回读一致
	authedPut(t, ts, token, "/api/admin/acl",
		fmt.Sprintf(`{"grants":[["%s","%s"]]}`, member.ID, repo), 200)
	m = decodeACL(t, authedSend(t, ts, http.MethodGet, token, "/api/admin/acl", "", 200))
	if len(m.Grants) != 1 || m.Grants[0][0] != member.ID || m.Grants[0][1] != repo {
		t.Fatalf("after put grants: %+v", m.Grants)
	}

	// 全量替换语义：PUT 空数组 → 旧 grant 被清掉
	authedPut(t, ts, token, "/api/admin/acl", `{"grants":[]}`, 200)
	m = decodeACL(t, authedSend(t, ts, http.MethodGet, token, "/api/admin/acl", "", 200))
	if len(m.Grants) != 0 {
		t.Fatalf("grants should be cleared: %+v", m.Grants)
	}

	// 未知引用 → 400 unknown_ref（报第一个违规者）
	body := authedPut(t, ts, token, "/api/admin/acl",
		fmt.Sprintf(`{"grants":[["%s","%s"],["no-user","%s"]]}`, member.ID, repo, repo), 400)
	if !strings.Contains(body, "unknown_ref") || !strings.Contains(body, "no-user") {
		t.Fatalf("unknown user detail: %s", body)
	}
	body = authedPut(t, ts, token, "/api/admin/acl",
		fmt.Sprintf(`{"grants":[["%s","no-repo"]]}`, member.ID), 400)
	if !strings.Contains(body, "unknown_ref") || !strings.Contains(body, "no-repo") {
		t.Fatalf("unknown repo detail: %s", body)
	}
	// 失败的 PUT 不改矩阵（先校验后写入）
	m = decodeACL(t, authedSend(t, ts, http.MethodGet, token, "/api/admin/acl", "", 200))
	if len(m.Grants) != 0 {
		t.Fatalf("failed put mutated matrix: %+v", m.Grants)
	}

	// 非法形状（grants 非二维数组）→ 400
	authedPut(t, ts, token, "/api/admin/acl", `{"grants":"x"}`, 400)
	authedPut(t, ts, token, "/api/admin/acl", `{"grants":[["only-one"]]}`, 400)
}

// ---- Task 2：重置密码 + 删除用户 ----

func TestAdminResetAndDeleteUser(t *testing.T) {
	s, ts := newTestServer(t)
	admin := mustCreateUser(t, s, "admin") // 第一个用户 = admin（密码 testUserPassword）
	member := mustCreateUser(t, s, "victim")
	token := loginAs(t, ts, admin)
	victimTok := loginAs(t, ts, member) // victim 登录产生 session，供删除级联断言

	// member 无权重置/删除 → 403
	authedPost(t, ts, victimTok, "/api/admin/users/"+member.ID+"/reset-password",
		`{"password":"newpass99"}`, 403)
	authedDelete(t, ts, victimTok, "/api/admin/users/"+admin.ID, 403)

	// reset-password：设新密码 → victim 可用新密码登录，旧密码失效
	authedPost(t, ts, token, "/api/admin/users/"+member.ID+"/reset-password",
		`{"password":"newpass99"}`, 200)
	if login(t, ts, "victim", "newpass99") == "" {
		t.Fatal("new password not effective")
	}
	if tok := login(t, ts, "victim", testUserPassword); tok != "" {
		t.Fatal("old password should be invalidated")
	}

	// 短密码 400；未知用户 404
	authedPost(t, ts, token, "/api/admin/users/"+member.ID+"/reset-password",
		`{"password":"short"}`, 400)
	authedPost(t, ts, token, "/api/admin/users/no-such-id/reset-password",
		`{"password":"newpass99"}`, 404)

	// 删除保护：删自己 → 400 cannot_delete_self
	if body := authedDelete(t, ts, token, "/api/admin/users/"+admin.ID, 400); !strings.Contains(body, "cannot_delete_self") {
		t.Fatalf("self delete: %s", body)
	}

	// victim 有 repo_acl grant → 删除后随 FK 级联清理
	repo := mustCreateRepo(t, s, "github.com/o/r")
	if err := s.DB.GrantRepoAccess(member.ID, repo); err != nil {
		t.Fatal(err)
	}
	authedDelete(t, ts, token, "/api/admin/users/"+member.ID, 200)
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM sessions WHERE user_id=?`, member.ID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("victim sessions should cascade, n=%d err=%v", n, err)
	}
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM repo_acl WHERE user_id=?`, member.ID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("victim repo_acl should cascade, n=%d err=%v", n, err)
	}

	// 再删 → 404
	authedDelete(t, ts, token, "/api/admin/users/"+member.ID, 404)

	// 列表只剩 admin
	_, body := authedGet(t, ts, token, "/api/admin/users")
	var list struct {
		Users []map[string]any `json:"users"`
	}
	if err := json.Unmarshal([]byte(body), &list); err != nil {
		t.Fatalf("bad list json: %v\n%s", err, body)
	}
	if len(list.Users) != 1 || list.Users[0]["username"] != "admin" {
		t.Fatalf("list should only have admin: %s", body)
	}
}

// reset-password 成功后吊销目标用户全部会话：旧 token /api/me → 401，新密码可登录。
func TestResetPasswordRevokesSessions(t *testing.T) {
	s, ts := newTestServer(t)
	admin := mustCreateUser(t, s, "admin")
	member := mustCreateUser(t, s, "member")
	token := loginAs(t, ts, admin)
	victimTok := loginAs(t, ts, member)

	// 前置：旧 token 当前有效
	if st, _ := authedGet(t, ts, victimTok, "/api/me"); st != 200 {
		t.Fatalf("pre-reset /api/me: status=%d want=200", st)
	}

	authedPost(t, ts, token, "/api/admin/users/"+member.ID+"/reset-password",
		`{"password":"newpass99"}`, 200)

	// 旧 token 已被吊销 → 401
	if st, _ := authedGet(t, ts, victimTok, "/api/me"); st != 401 {
		t.Fatalf("post-reset /api/me with old token: status=%d want=401", st)
	}
	// 新密码可登录
	if login(t, ts, "member", "newpass99") == "" {
		t.Fatal("new password login failed")
	}
}

func TestDeleteLastAdminProtected(t *testing.T) {
	s, ts := newTestServer(t)
	admin := mustCreateUser(t, s, "root") // 第一个 = admin，也是唯一 admin
	token := loginAs(t, ts, admin)
	// 仅剩 admin 时删除被拒：唯一 admin 删自己，自删守卫与最后 admin 守卫同时成立
	// （自删检查在前 → 报 cannot_delete_self；last_admin 为纵深防御，防守卫顺序变动）
	if body := authedDelete(t, ts, token, "/api/admin/users/"+admin.ID, 400); !strings.Contains(body, "cannot_delete_self") {
		t.Fatalf("last admin delete: %s", body)
	}
	if n, err := s.DB.CountAdmins(); err != nil || n != 1 {
		t.Fatalf("admin should survive, n=%d err=%v", n, err)
	}
}

// 唯一 admin 把自己降级为 member → 400 last_admin（防止全系统锁死）。
func TestSetRoleCannotDemoteLastAdmin(t *testing.T) {
	s, ts := newTestServer(t)
	admin := mustCreateUser(t, s, "root") // 首个 = admin，唯一
	token := login(t, ts, "root", testUserPassword)

	putRole := func(uid, role string, want int) string {
		return authedSend(t, ts, http.MethodPut, token,
			"/api/admin/users/"+uid+"/role", `{"role":"`+role+`"}`, want)
	}

	body := putRole(admin.ID, "member", 400)
	if !strings.Contains(body, "last_admin") {
		t.Fatalf("want last_admin, got %s", body)
	}
	// 有第二个 admin 时，降级第一个应成功
	second := mustCreateUser(t, s, "second")
	s.DB.SetUserRole(second.ID, "admin")
	putRole(admin.ID, "member", 200)
}
