package api

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"lumen/internal/db"
)

// handleListRepos 列出当前用户可见的仓库（存在至少一条可见 transcript）；
// 设备态仅列出本设备未归属会话关联的仓库。
func (s *Server) handleListRepos(w http.ResponseWriter, r *http.Request) {
	var (
		repos []db.RepoRow
		err   error
	)
	if dev := DeviceFrom(r); dev != nil {
		repos, err = s.DB.ListDeviceRepos(dev.ID)
	} else {
		repos, err = s.DB.ListVisibleRepos(UserFrom(r).ID)
	}
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"repos": repos})
}

// parseTranscriptScopeFilter 从查询串解析多维视角筛选参数；
// 如传入 project 会校验调用者项目可见性（不可见返回 errScopeProjectNotFound）。
var (
	errScopeBadRequest      = errors.New("bad_scope")
	errScopeProjectNotFound = errors.New("project_not_found")
)

func (s *Server) parseTranscriptScopeFilter(r *http.Request, userID string) (db.TranscriptScopeFilter, error) {
	q := r.URL.Query()
	var f db.TranscriptScopeFilter
	scope := q.Get("scope")
	switch scope {
	case "", "all", "mine", "shared":
		f.Scope = scope
	default:
		return f, errScopeBadRequest
	}
	if q.Get("mine") == "1" {
		f.Scope = "mine"
	}
	if dept := q.Get("department"); dept != "" {
		f.DepartmentID = &dept
	}
	if ownerUser := q.Get("ownerUser"); ownerUser != "" {
		f.OwnerUserID = &ownerUser
	}
	if ownerDevice := q.Get("ownerDevice"); ownerDevice != "" {
		f.OwnerDeviceID = &ownerDevice
	}
	if project := q.Get("project"); project != "" {
		seen, err := s.DB.CanSeeProject(userID, project)
		if err != nil {
			return f, err
		}
		if !seen {
			return f, errScopeProjectNotFound
		}
		f.ProjectID = &project
	}
	return f, nil
}

// handleListTranscripts 分页列出当前用户可见的 transcripts。
// query: repo（repo id，可选）、folder（cwd，可选；空值 = 未归类）、mine（1 = 只列本人）、
// scope（all|mine|shared）、department（部门 id 或 __unassigned__）、ownerUser、ownerDevice、
// project（项目 id，可选：只列归属该项目的会话，行上带在本项目里已挂到的任务）、
// cursor（keyset 游标）、limit（1..100，默认 20）。
func (s *Server) handleListTranscripts(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var repoID *string
	if repo := q.Get("repo"); repo != "" {
		repoID = &repo
	}
	var folder *string
	if q.Has("folder") {
		v := q.Get("folder")
		folder = &v
	}
	limit := 20
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			writeErr(w, 400, "bad_request")
			return
		}
		if n > 100 {
			n = 100
		}
		limit = n
	}
	if dev := DeviceFrom(r); dev != nil {
		if q.Get("project") != "" {
			writeErr(w, 401, "user_login_required")
			return
		}
		rows, err := s.DB.ListDeviceTranscripts(dev.ID, repoID, folder, q.Get("cursor"), limit)
		if errors.Is(err, db.ErrBadCursor) {
			writeErr(w, 400, "bad_request")
			return
		}
		if err != nil {
			writeErr(w, 500, "internal")
			return
		}
		next := ""
		if len(rows) == limit {
			next = db.TranscriptCursor(&rows[len(rows)-1])
		}
		writeJSON(w, 200, map[string]any{"transcripts": rows, "nextCursor": next})
		return
	}

	user := UserFrom(r)
	filter, err := s.parseTranscriptScopeFilter(r, user.ID)
	if errors.Is(err, errScopeBadRequest) {
		writeErr(w, 400, "bad_request")
		return
	}
	if errors.Is(err, errScopeProjectNotFound) {
		writeErr(w, 404, "not_found")
		return
	}
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	rows, err := s.DB.ListVisibleTranscriptsScoped(user.ID, repoID, folder, filter, q.Get("cursor"), limit)
	if errors.Is(err, db.ErrBadCursor) {
		writeErr(w, 400, "bad_request")
		return
	}
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	if filter.ProjectID != nil && len(rows) > 0 {
		ids := make([]string, 0, len(rows))
		for _, row := range rows {
			ids = append(ids, row.ID)
		}
		links, err := s.DB.TaskLinksInProject(*filter.ProjectID, ids)
		if err != nil {
			writeErr(w, 500, "internal")
			return
		}
		for i := range rows {
			rows[i].Tasks = links[rows[i].ID]
		}
	}
	next := ""
	if len(rows) == limit {
		next = db.TranscriptCursor(&rows[len(rows)-1])
	}
	writeJSON(w, 200, map[string]any{"transcripts": rows, "nextCursor": next})
}

// handleTranscriptTasks 返回会话「关联任务」要的状态：调用者是不是上传者、当前关联且看得见的
// 任务、可挑选的「项目 → 任务」。不可见与不存在统一 404。
func (s *Server) handleTranscriptTasks(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	out, err := s.DB.TranscriptTasks(user.ID, chi.URLParam(r, "id"))
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	writeJSON(w, 200, out)
}

// handleListFolders 列出当前用户可见会话的工作目录分组（会话页左侧项目栏）。
// 按最后活动倒序；NULL/” cwd 合并为未归类（key 为空串）。支持与 /api/transcripts 相同的视角过滤参数。
func (s *Server) handleListFolders(w http.ResponseWriter, r *http.Request) {
	if dev := DeviceFrom(r); dev != nil {
		folders, err := s.DB.ListDeviceFolders(dev.ID)
		if err != nil {
			writeErr(w, 500, "internal")
			return
		}
		writeJSON(w, 200, map[string]any{"folders": folders})
		return
	}
	user := UserFrom(r)
	filter, err := s.parseTranscriptScopeFilter(r, user.ID)
	if errors.Is(err, errScopeBadRequest) {
		writeErr(w, 400, "bad_request")
		return
	}
	if errors.Is(err, errScopeProjectNotFound) {
		writeErr(w, 404, "not_found")
		return
	}
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	folders, err := s.DB.ListVisibleFoldersScoped(user.ID, filter)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"folders": folders})
}

// handleListTranscriptScopes GET /api/transcripts/scopes：返回会话工作台视角切换器所需的
// 部门树、可见成员、未绑定设备与协作项目计数摘要；设备态返回本机极简空视角。
func (s *Server) handleListTranscriptScopes(w http.ResponseWriter, r *http.Request) {
	if dev := DeviceFrom(r); dev != nil {
		folders, err := s.DB.ListDeviceFolders(dev.ID)
		if err != nil {
			writeErr(w, 500, "internal")
			return
		}
		total := 0
		for _, f := range folders {
			total += int(f.Sessions)
		}
		writeJSON(w, 200, db.TranscriptScopes{
			MineSessions:         total,
			TotalSessions:        total,
			ManagedDepartmentIDs: []string{},
			Departments:          []db.ScopeDepartment{},
			Users:                []db.ScopeUser{},
			UnboundDevices:       []db.ScopeDevice{},
			Projects:             []db.ScopeProject{},
		})
		return
	}
	out, err := s.DB.ListTranscriptScopes(UserFrom(r).ID)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, out)
}

// commitJSON 是详情页侧栏的 commit 视图。
type commitJSON struct {
	ID          string  `json:"id"`
	RepoPath    string  `json:"repoPath"`
	Sha         *string `json:"sha"`
	Title       *string `json:"title"`
	Branch      *string `json:"branch"`
	CommittedAt *int64  `json:"committedAt"`
}

// handleGetTranscript 返回行字段 + 落盘 transcript JSON 原文 + commits。
// 不可见与不存在统一 404（不泄露存在性）。
func (s *Server) handleGetTranscript(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var (
		row *db.TranscriptRow
		err error
	)
	if dev := DeviceFrom(r); dev != nil {
		row, err = s.DB.GetTranscriptForDevice(dev.ID, id)
	} else {
		row, err = s.DB.GetTranscriptForUser(UserFrom(r).ID, id)
	}
	if errors.Is(err, db.ErrNotFound) {
		writeErr(w, 404, "not_found")
		return
	}
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	commits, err := s.listCommits(row.ID)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	lastCommit := ""
	if len(commits) > 0 {
		lastCommit = commits[len(commits)-1].ID
	}
	etag := `W/"` + row.Sha256 + `-` + strconv.FormatInt(row.UpdatedAt, 36) + `-` + strconv.Itoa(len(commits)) + `-` + lastCommit + `"`
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, no-cache")
	if etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	f, err := s.openTranscriptJSON(row.ID, row.UserID)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		writeErr(w, 500, "internal")
		return
	}
	writeTranscriptDetail(w, row, f, info.Size(), commits)
}

// writeTranscriptDetail 把「行字段 + 落盘的 transcript JSON 原文 + commits」流式写出：
// {<行字段>…,"transcript":<原文>,"commits":[…]}。
//
// 原文不再交给 encoding/json：作为 json.RawMessage 编码时它会被重新紧凑化一遍（整份
// JSON 再拷贝、再转义一次，大体积会话上百毫秒、几十 MB 内存），而原文在 ingest 时
// 已经校验过。这里只有行字段与 commits 两个小对象经编码器，正文从磁盘直接流向响应。
func writeTranscriptDetail(w http.ResponseWriter, row *db.TranscriptRow, body io.Reader, size int64, commits []commitJSON) {
	head, err := json.Marshal(row) // {...}，结尾的 } 摘掉接后续字段
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	tail, err := json.Marshal(commits)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	const (
		keyTranscript = `,"transcript":`
		keyCommits    = `,"commits":`
	)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.FormatInt(
		size+int64(len(head)-1+len(keyTranscript)+len(keyCommits)+len(tail)+len("}\n")), 10))
	w.WriteHeader(http.StatusOK)
	w.Write(head[:len(head)-1])
	io.WriteString(w, keyTranscript)
	if n, err := io.Copy(w, body); err != nil {
		// 状态行已发出，响应改不了了；留一条痕迹，否则「正文被截断」在服务端无从查起。
		log.Printf("transcript detail %s: sent %d/%d bytes: %v", row.ID, n, size, err)
	}
	io.WriteString(w, keyCommits)
	w.Write(tail)
	io.WriteString(w, "}\n")
}

func (s *Server) listCommits(transcriptRowID string) ([]commitJSON, error) {
	rows, err := s.DB.Query(`SELECT id, repo_path, sha, title, branch, committed_at
		FROM commits WHERE transcript_id = ? ORDER BY committed_at`, transcriptRowID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []commitJSON{}
	for rows.Next() {
		var c commitJSON
		if err := rows.Scan(&c.ID, &c.RepoPath, &c.Sha, &c.Title, &c.Branch, &c.CommittedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
