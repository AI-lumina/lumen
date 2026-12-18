package api

import (
	"net/http"
	"strconv"
	"time"

	"lumen/internal/db"
)

// ---- 统计页（AI 使用观察，设计 2026-12-10 usage-stats）----
// 三个接口共用一套参数解析与范围校验（usageParams）；口径都在 internal/db/usage_stats.go。

const usageDefaultDays = 30

// usageParams 解析 scope / project / days 并校验调用者能不能选这个范围。失败时已写好响应。
// scope 缺省 me；scope=project 必须带 project；days 取 1..365，缺省 30。
func (s *Server) usageParams(w http.ResponseWriter, r *http.Request) (*db.UsageScope, db.UsageWindow, bool) {
	q := r.URL.Query()
	scope := q.Get("scope")
	if scope == "" {
		scope = "me"
	}
	days := usageDefaultDays
	switch scope {
	case "me", "team", "department", "project":
	default:
		writeErr(w, 400, "bad_request")
		return nil, db.UsageWindow{}, false
	}
	if v := q.Get("days"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 365 {
			writeErr(w, 400, "bad_request")
			return nil, db.UsageWindow{}, false
		}
		days = n
	}
	if dev := DeviceFrom(r); dev != nil {
		if scope != "me" {
			writeErr(w, 401, "user_login_required")
			return nil, db.UsageWindow{}, false
		}
		return db.ResolveDeviceUsageScope(dev.ID), db.NewUsageWindow(days, time.Now()), true
	}
	if scope == "project" && q.Get("project") == "" {
		writeErr(w, 400, "bad_request")
		return nil, db.UsageWindow{}, false
	}
	if scope == "department" && q.Get("department") == "" {
		writeErr(w, 400, "bad_request")
		return nil, db.UsageWindow{}, false
	}
	sc, err := s.DB.ResolveUsageScopeWithDept(UserFrom(r).ID, scope, q.Get("project"), q.Get("department"))
	if err != nil {
		writeCollabErr(w, err)
		return nil, db.UsageWindow{}, false
	}
	return sc, db.NewUsageWindow(days, time.Now()), true
}

// usageInt 取分页用的整数参数：缺省（或 0）用 def；不是整数、为负或超过 max 都是 400。
func usageInt(w http.ResponseWriter, v string, def, max int) (int, bool) {
	if v == "" {
		return def, true
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 || n > max {
		writeErr(w, 400, "bad_request")
		return 0, false
	}
	if n == 0 {
		n = def
	}
	return n, true
}

// handleUsageOverview GET /api/stats/usage：一页的汇总。带 user 是按人筛选——除了成员表（花名册），
// 每一块都只看这个成员；me 范围不认。另两个接口的 user 只是列表条件，各管各的。
func (s *Server) handleUsageOverview(w http.ResponseWriter, r *http.Request) {
	sc, win, ok := s.usageParams(w, r)
	if !ok {
		return
	}
	out, err := s.DB.UsageOverview(sc.WithMember(r.URL.Query().Get("user")), win)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, out)
}

// handleUsageSessions GET /api/stats/usage/sessions：会话下钻。view 取 active / started / compacted，
// 缺省 started；limit 缺省 50、上限 100。
func (s *Server) handleUsageSessions(w http.ResponseWriter, r *http.Request) {
	sc, win, ok := s.usageParams(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	limit, ok := usageInt(w, q.Get("limit"), 50, 100)
	if !ok {
		return
	}
	offset, ok := usageInt(w, q.Get("offset"), 0, 1<<30)
	if !ok {
		return
	}
	view := q.Get("view")
	if view == "" {
		view = "started"
	}
	switch view {
	case "active", "started", "compacted":
	default:
		writeErr(w, 400, "bad_request")
		return
	}
	out, err := s.DB.UsageSessions(sc, win, q.Get("user"), view, limit, offset)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, out)
}

// handleUsageTasks GET /api/stats/usage/tasks：任务列表。filter 缺省 done；created 与 collab
// 必须带 user；idle 只对 stalled 有效，取 1..365，缺省 14。
func (s *Server) handleUsageTasks(w http.ResponseWriter, r *http.Request) {
	sc, win, ok := s.usageParams(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	limit, ok := usageInt(w, q.Get("limit"), 50, 100)
	if !ok {
		return
	}
	offset, ok := usageInt(w, q.Get("offset"), 0, 1<<30)
	if !ok {
		return
	}
	filter := q.Get("filter")
	if filter == "" {
		filter = "done"
	}
	switch filter {
	case "done", "created", "collab", "reworked", "stalled":
	default:
		writeErr(w, 400, "bad_request")
		return
	}
	if (filter == "created" || filter == "collab") && q.Get("user") == "" {
		writeErr(w, 400, "bad_request")
		return
	}
	idle := 14
	if v := q.Get("idle"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 365 {
			writeErr(w, 400, "bad_request")
			return
		}
		idle = n
	}
	out, err := s.DB.UsageTasks(sc, win, q.Get("user"), filter, idle, limit, offset)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, out)
}
