package api

import (
	"net/http"
	"slices"
	"testing"

	"github.com/go-chi/chi/v5"

	"lumen/internal/uiconsole"
)

// 桌面壳（lumen ui）在本机处理、不代理的路径不能与服务端路由撞名：撞了就意味着
// 壳里那个服务端功能被本机端点遮住了，而服务端网页上一切正常——只有拿壳用的成员
// 遇得到。有意遮盖的只有壳内登录 / 注销的两个别名（uiconsole.ShadowedServerPaths）。
func TestShellLocalPathsDoNotShadowServerRoutes(t *testing.T) {
	s, _ := newTestServer(t)
	router := s.Router()
	matches := func(method, path string) bool {
		return router.Match(chi.NewRouteContext(), method, path)
	}
	methods := []string{
		http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut,
		http.MethodPatch, http.MethodDelete, http.MethodOptions,
	}

	shadowed := uiconsole.ShadowedServerPaths()
	// 别名表里只能有登录 / 注销这两条——往壳里加新的「同名遮盖」必须到这里来改。
	if want := []string{"/api/auth/password/login", "/api/auth/logout"}; !slices.Equal(shadowed, want) {
		t.Fatalf("有意遮盖的服务端路由变了：%v（新遮盖要有明确理由，并更新这条测试）", shadowed)
	}

	local := uiconsole.LocalAPIPaths()
	if len(local) == 0 {
		t.Fatal("壳的本机端点表是空的")
	}
	for _, path := range local {
		if slices.Contains(shadowed, path) {
			continue
		}
		for _, m := range methods {
			if matches(m, path) {
				t.Fatalf("壳的本机端点 %s 与服务端路由撞名（%s）：壳里这个服务端功能会被遮住", path, m)
			}
		}
	}
	// 别名必须真的遮在服务端路由上（否则遮盖没有意义，表该删行）。
	for _, path := range shadowed {
		if !slices.Contains(local, path) || !matches(http.MethodPost, path) {
			t.Fatalf("%s 应既是壳的本机端点，又是服务端的 POST 路由", path)
		}
	}
}
