package api

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"lumen/internal/db"
)

// handleUserDirectory GET /api/users/directory：分享对象选择用的最小用户目录
// （id/username/displayName），排除自己。任何登录用户可用——团队工具里用户名本来
// 就随会话 owner / 项目成员公开，不额外暴露邮箱与角色。
func (s *Server) handleUserDirectory(w http.ResponseWriter, r *http.Request) {
	users, err := s.DB.ListUserDirectory(UserFrom(r).ID)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"users": users})
}

// handleListSessionShares GET /api/session-shares
// 可选过滤：scope=session&transcriptId=<行 id> 或 scope=folder&folder=<cwd>
// （folder 用 Has 判定，空串 = 未归类）。只返回调用者自己创建的分享。
func (s *Server) handleListSessionShares(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var f db.SessionShareFilter
	if scope := q.Get("scope"); scope != "" {
		if scope != "session" && scope != "folder" {
			writeErr(w, 400, "bad_request")
			return
		}
		f.Scope = scope
		if scope == "session" {
			if v := q.Get("transcriptId"); v != "" {
				f.TranscriptID = &v
			}
		} else if q.Has("folder") {
			v := q.Get("folder")
			f.Folder = &v
		}
	}
	shares, err := s.DB.ListSessionSharesForOwner(UserFrom(r).ID, f)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"shares": shares})
}

// createSessionShareRequest 是 POST /api/session-shares 的请求体。everyone 与
// grantees 二选一；folder 用指针区分「没给」与「空串（未归类）」。
type createSessionShareRequest struct {
	Scope        string   `json:"scope"`
	TranscriptID string   `json:"transcriptId"`
	Folder       *string  `json:"folder"`
	Grantees     []string `json:"grantees"`
	Everyone     bool     `json:"everyone"`
}

// handleCreateSessionShare 分享自己的会话：单会话或整个文件夹（含以后新增），
// 对象为指定成员或全体成员。只能分享本人上传的会话；文件夹要求本人至少有一条会话。
func (s *Server) handleCreateSessionShare(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	var in createSessionShareRequest
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.Everyone && len(in.Grantees) > 0 {
		writeErr(w, 400, "bad_request")
		return
	}
	grantees := dedupeShareGrantees(in.Grantees, user.ID)
	if len(grantees) > 500 {
		writeErr(w, 400, "too_many")
		return
	}
	if !in.Everyone && len(grantees) == 0 {
		writeErr(w, 400, "bad_request")
		return
	}
	if len(grantees) > 0 {
		exists, err := s.existingIDs("users", grantees)
		if err != nil {
			writeErr(w, 500, "internal")
			return
		}
		for _, id := range grantees {
			if !exists[id] {
				writeJSON(w, 400, map[string]string{"error": "unknown_user", "detail": "user:" + id})
				return
			}
		}
	}

	var transcriptID *string
	switch in.Scope {
	case "session":
		if in.TranscriptID == "" {
			writeErr(w, 400, "bad_request")
			return
		}
		owns, err := s.DB.OwnsTranscript(user.ID, in.TranscriptID)
		if err != nil {
			writeErr(w, 500, "internal")
			return
		}
		if !owns {
			writeErr(w, 404, "not_found")
			return
		}
		transcriptID = &in.TranscriptID
	case "folder":
		if in.Folder == nil {
			writeErr(w, 400, "bad_request")
			return
		}
		n, err := s.DB.CountOwnedTranscriptsInFolder(user.ID, *in.Folder)
		if err != nil {
			writeErr(w, 500, "internal")
			return
		}
		if n == 0 {
			writeErr(w, 400, "empty_folder")
			return
		}
	default:
		writeErr(w, 400, "bad_request")
		return
	}

	shares, err := s.DB.CreateSessionShares(user.ID, in.Scope, transcriptID, in.Folder, grantees, in.Everyone)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"shares": shares})
}

// handleDeleteSessionShare DELETE /api/session-shares/{id}：只能撤销自己创建的分享。
func (s *Server) handleDeleteSessionShare(w http.ResponseWriter, r *http.Request) {
	ok, err := s.DB.DeleteSessionShare(UserFrom(r).ID, chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	if !ok {
		writeErr(w, 404, "not_found")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// dedupeShareGrantees 去掉空值、重复项与分享者自己（给自己分享无意义）。
func dedupeShareGrantees(ids []string, selfID string) []string {
	seen := map[string]bool{selfID: true}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}
