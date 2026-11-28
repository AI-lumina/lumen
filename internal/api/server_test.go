package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"lumen/internal/auth"
	"lumen/internal/db"
)

func newTestServer(t *testing.T) (*Server, *httptest.Server) {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	s := New(d, "test-secret")
	s.BlobDir = t.TempDir()
	ts := httptest.NewServer(s.Router())
	t.Cleanup(ts.Close)
	return s, ts
}

// login 用密码换 Bearer token（失败时返回空串）。
func login(t *testing.T, ts *httptest.Server, username, password string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"username": username, "password": password})
	resp, err := http.Post(ts.URL+"/api/auth/password/login", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		Token string `json:"token"`
	}
	json.NewDecoder(resp.Body).Decode(&out)
	return out.Token
}

func hashPasswordForTest(pw string) (string, error) { return auth.HashPassword(pw) }

func createPasswordUser(t *testing.T, s *Server, username, password string) {
	t.Helper()
	h, err := hashPasswordForTest(password)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.CreateUser(db.CreateUserParams{
		Username: username, PasswordHash: &h, DisplayName: username,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestMeRequiresAuth(t *testing.T) {
	_, ts := newTestServer(t)
	resp, err := http.Get(ts.URL + "/api/me")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("want 401, got %d", resp.StatusCode)
	}
}

func TestPasswordLoginAndMe(t *testing.T) {
	s, ts := newTestServer(t)
	createPasswordUser(t, s, "alice", "pw123456")
	token := login(t, ts, "alice", "pw123456")
	if token == "" {
		t.Fatal("no token")
	}
	req, _ := http.NewRequest("GET", ts.URL+"/api/me", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("want 200, got %d", resp.StatusCode)
	}
	var me struct {
		User struct {
			Username string `json:"username"`
			Role     string `json:"role"`
		} `json:"user"`
	}
	json.NewDecoder(resp.Body).Decode(&me)
	if me.User.Username != "alice" || me.User.Role != "admin" {
		t.Fatalf("got %+v（首个用户应为 admin）", me.User)
	}
}

func TestPasswordLoginWrongPassword(t *testing.T) {
	s, ts := newTestServer(t)
	createPasswordUser(t, s, "alice", "pw123456")
	body, _ := json.Marshal(map[string]string{"username": "alice", "password": "wrong"})
	resp, err := http.Post(ts.URL+"/api/auth/password/login", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("want 401, got %d", resp.StatusCode)
	}
}

// 退出登录必须吊销会话本身。M1 占位的 handleLogout 只清 cookie，
// token 仍有效到过期——CLI/网页退出后旧 token 继续可用是安全漏洞。
// 两条路径都要吊销：Bearer（CLI）与 lumen_session cookie（网页）。
func TestLogoutRevokesSession(t *testing.T) {
	s, tsrv := newTestServer(t)
	createPasswordUser(t, s, "alice", "pw123456")
	body, _ := json.Marshal(map[string]string{"username": "alice", "password": "pw123456"})

	// Bearer 路径
	resp, err := http.Post(tsrv.URL+"/api/auth/password/login", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Token string `json:"token"`
	}
	json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	if out.Token == "" {
		t.Fatal("login returned no token")
	}
	if st, _, _ := authedDo(t, tsrv, "GET", out.Token, "/api/me"); st != 200 {
		t.Fatalf("me before logout = %d, want 200", st)
	}
	if st, _, _ := authedDo(t, tsrv, "POST", out.Token, "/api/auth/logout"); st != 200 {
		t.Fatalf("logout status = %d, want 200", st)
	}
	if st, _, _ := authedDo(t, tsrv, "GET", out.Token, "/api/me"); st != 401 {
		t.Fatalf("me after bearer logout = %d, want 401 (session must be revoked)", st)
	}

	// cookie 路径（网页）
	resp2, err := http.Post(tsrv.URL+"/api/auth/password/login", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var cookie *http.Cookie
	for _, c := range resp2.Cookies() {
		if c.Name == "lumen_session" {
			cookie = c
		}
	}
	resp2.Body.Close()
	if cookie == nil {
		t.Fatal("login did not set lumen_session cookie")
	}
	req, _ := http.NewRequest("POST", tsrv.URL+"/api/auth/logout", nil)
	req.AddCookie(cookie)
	resp3, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp3.Body.Close()
	if resp3.StatusCode != 200 {
		t.Fatalf("cookie logout status = %d, want 200", resp3.StatusCode)
	}
	req2, _ := http.NewRequest("GET", tsrv.URL+"/api/me", nil)
	req2.AddCookie(cookie)
	resp4, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	resp4.Body.Close()
	if resp4.StatusCode != 401 {
		t.Fatalf("me after cookie logout = %d, want 401", resp4.StatusCode)
	}
}
