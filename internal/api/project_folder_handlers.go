package api

import (
	"net/http"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"lumen/internal/task"
)

// maxFolderLen 是目录路径的长度上限（字符）：folder 是自由文本，别让它无限长。
const maxFolderLen = 1024

// handleProjectFolderAdd 把调用者的目录关联到项目：body {"folder": "<会话页文件夹栏的 key>"}。
// 任何项目成员都可以（不限管理员），项目已归档则只读。folder 可以是空串（未归类），所以用
// 指针区分「没传」与「传了空值」。返回更新后的项目（含 folders）。
func (s *Server) handleProjectFolderAdd(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id := chi.URLParam(r, "id")
	var in struct {
		Folder *string `json:"folder"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.Folder == nil {
		writeErr(w, 400, "bad_request")
		return
	}
	if utf8.RuneCountInString(*in.Folder) > maxFolderLen {
		writeValidation(w, task.ValidationErrors{{Field: "folder", Reason: "too long"}})
		return
	}
	pr, err := s.DB.GetProjectForUser(user.ID, id)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	if pr.ArchivedAt != nil {
		writeErr(w, 403, "read_only")
		return
	}
	// 必须真的是成员：关联是「让我的会话归属项目」，只凭站点 admin 身份不行（库里的复合外键
	// 也这么要求）。不是成员的人看得到项目（站点 admin）时给 403 而不是 404——项目本身对 TA
	// 不是秘密。
	member, err := s.DB.ProjectHasMember(id, user.ID)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	if !member {
		writeErr(w, 403, "not_a_member")
		return
	}
	if err := s.DB.AddProjectFolder(id, user.ID, *in.Folder); err != nil {
		writeCollabErr(w, err)
		return
	}
	pr, err = s.DB.GetProjectForUser(user.ID, id)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, pr)
}

// handleProjectFolderRemove 解除调用者自己的目录关联。已挂到任务上的会话关联不受影响。
// 不是自己的（或不存在）与项目不可见都是 404。
func (s *Server) handleProjectFolderRemove(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	id := chi.URLParam(r, "id")
	pr, err := s.DB.GetProjectForUser(user.ID, id)
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	if pr.ArchivedAt != nil {
		writeErr(w, 403, "read_only")
		return
	}
	if err := s.DB.RemoveProjectFolder(id, user.ID, chi.URLParam(r, "folderId")); err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
