package api

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"lumen/internal/db"
)

const (
	adminDevicesDefaultDays  = 7
	adminDevicesMaxDays      = 365
	adminDevicesDefaultLimit = 100
	adminDevicesMaxLimit     = 500
)

func parsePositiveRangeInt(raw string, def, minVal, maxVal int) (int, bool) {
	if raw == "" {
		return def, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < minVal || n > maxVal {
		return 0, false
	}
	return n, true
}

// handleAdminListDevices GET /api/admin/devices?days=7
// 返回全团队全部客户端的实时在线状态、本次连续在线、今日与窗口累计在线时长及按成员去重汇总。
func (s *Server) handleAdminListDevices(w http.ResponseWriter, r *http.Request) {
	days, ok := parsePositiveRangeInt(r.URL.Query().Get("days"), adminDevicesDefaultDays, 1, adminDevicesMaxDays)
	if !ok {
		writeErr(w, 400, "bad_request")
		return
	}
	out, err := s.DB.ListAdminDevices(db.NewUsageWindow(days, time.Now()))
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, out)
}

// handleAdminDeviceOnline GET /api/admin/devices/{id}/online?days=7&limit=100
// 返回指定客户端在窗口内的每日在线时长明细与上下线时段流水。
func (s *Server) handleAdminDeviceOnline(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if id == "" {
		writeErr(w, 400, "bad_request")
		return
	}
	q := r.URL.Query()
	days, ok := parsePositiveRangeInt(q.Get("days"), adminDevicesDefaultDays, 1, adminDevicesMaxDays)
	if !ok {
		writeErr(w, 400, "bad_request")
		return
	}
	limit, ok := parsePositiveRangeInt(q.Get("limit"), adminDevicesDefaultLimit, 1, adminDevicesMaxLimit)
	if !ok {
		writeErr(w, 400, "bad_request")
		return
	}
	out, err := s.DB.GetAdminDeviceOnline(id, db.NewUsageWindow(days, time.Now()), limit)
	if errors.Is(err, db.ErrNotFound) {
		writeErr(w, 404, "not_found")
		return
	}
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, out)
}
