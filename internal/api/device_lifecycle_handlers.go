package api

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"

	"lumen/internal/auth"
	"lumen/internal/db"
	"lumen/internal/share"
)

func validDeviceKey(k string) bool {
	if len(k) < 32 || len(k) > 128 {
		return false
	}
	for i := 0; i < len(k); i++ {
		b := k[i]
		ok := (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') ||
			(b >= '0' && b <= '9') || b == '-' || b == '_'
		if !ok {
			return false
		}
	}
	return true
}

// handleDeviceEnroll 免登录注册或刷新持久设备身份（POST /api/device/enroll）。
func (s *Server) handleDeviceEnroll(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var in struct {
		share.DeviceInfo
		DeviceKey string `json:"deviceKey"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || !validDeviceInfo(in.DeviceInfo) {
		writeErr(w, 400, "bad_request")
		return
	}
	deviceKey := strings.TrimSpace(in.DeviceKey)
	if !validDeviceKey(deviceKey) {
		writeErr(w, 400, "bad_request")
		return
	}

	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		writeErr(w, 500, "internal")
		return
	}
	newToken := hex.EncodeToString(buf[:])
	newHash := auth.TokenHash(newToken)

	var existingHash string
	if bt := bearerToken(r); bt != "" {
		existingHash = auth.TokenHash(bt)
	}

	dev, created, err := s.DB.EnrollDevice(deviceKey, newHash, existingHash, db.DeviceUpsert{
		Name:           in.Name,
		Platform:       in.Platform,
		Version:        in.Version,
		Agents:         in.Agents,
		CatalogEnabled: in.CatalogEnabled,
	})
	if errors.Is(err, db.ErrDeviceAlreadyEnrolled) {
		writeErr(w, 409, "device_already_enrolled")
		return
	}
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}

	if created {
		writeJSON(w, 200, map[string]any{"device": dev, "deviceToken": newToken})
		return
	}
	writeJSON(w, 200, map[string]any{"device": dev})
}

// handleDevicePing 轻量存活与认证形态探测（GET /api/device/ping，requireAuthOrDevice）。
func (s *Server) handleDevicePing(w http.ResponseWriter, r *http.Request) {
	if dev := DeviceFrom(r); dev != nil {
		writeJSON(w, 200, map[string]any{
			"ok":       true,
			"mode":     "device",
			"bound":    dev.UserID != "",
			"deviceId": dev.ID,
		})
		return
	}
	if UserFrom(r) != nil {
		writeJSON(w, 200, map[string]any{
			"ok":    true,
			"mode":  "user",
			"bound": true,
		})
		return
	}
	writeErr(w, 401, "unauthorized")
}

// handleDeviceBind 将 deviceToken 对应的持久设备绑定到当前登录用户（POST /api/device/bind，requireAuth）。
func (s *Server) handleDeviceBind(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var in struct {
		DeviceToken string `json:"deviceToken"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, 400, "bad_request")
		return
	}
	deviceToken := strings.TrimSpace(in.DeviceToken)
	if deviceToken == "" {
		writeErr(w, 400, "bad_request")
		return
	}

	user := UserFrom(r)
	if user == nil {
		writeErr(w, 401, "unauthorized")
		return
	}
	var legacySessionHash string
	if bt := bearerToken(r); bt != "" {
		legacySessionHash = auth.TokenHash(bt)
	}

	res, err := s.DB.BindDevice(user.ID, auth.TokenHash(deviceToken), legacySessionHash)
	if errors.Is(err, db.ErrNotFound) {
		writeErr(w, 404, "device_not_found")
		return
	}
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}

	if s.BlobDir != "" {
		failedFrom := make(map[string]bool)
		for _, rep := range res.BodyReplacements {
			if err := s.replaceTranscriptJSON(rep.FromID, rep.ToID); err != nil {
				failedFrom[rep.FromID] = true
				log.Printf("bind device %s: replace transcript json %s -> %s: %v", res.Device.ID, rep.FromID, rep.ToID, err)
			}
		}
		for _, rid := range res.RemovedIDs {
			if failedFrom[rid] {
				continue
			}
			s.removeTranscriptJSON(rid, "")
		}
	}

	writeJSON(w, 200, map[string]any{
		"device":             res.Device,
		"claimedTranscripts": res.ClaimedTranscripts + res.MergedTranscripts,
	})
}

// handleDeviceUnbind 解除设备与用户的绑定关系（POST /api/device/unbind，requireAuthOrDevice）。
func (s *Server) handleDeviceUnbind(w http.ResponseWriter, r *http.Request) {
	if dev := DeviceFrom(r); dev != nil {
		if err := s.DB.UnbindDevice(dev.ID, ""); err != nil {
			if errors.Is(err, db.ErrNotFound) {
				writeErr(w, 404, "device_not_found")
				return
			}
			writeErr(w, 500, "internal")
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
		return
	}

	user := UserFrom(r)
	if user == nil {
		writeErr(w, 401, "unauthorized")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var in struct {
		DeviceToken string `json:"deviceToken"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, 400, "bad_request")
		return
	}
	deviceToken := strings.TrimSpace(in.DeviceToken)
	if deviceToken == "" {
		writeErr(w, 400, "bad_request")
		return
	}

	dev, err := s.DB.DeviceByTokenHash(auth.TokenHash(deviceToken))
	if errors.Is(err, db.ErrNotFound) {
		writeErr(w, 404, "device_not_found")
		return
	}
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}

	err = s.DB.UnbindDevice(dev.ID, user.ID)
	if errors.Is(err, db.ErrForbidden) {
		writeErr(w, 403, "forbidden")
		return
	}
	if errors.Is(err, db.ErrNotFound) {
		writeErr(w, 404, "device_not_found")
		return
	}
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
