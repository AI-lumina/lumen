// 任务协作的设备侧调用（协作设计 §11）。lumen mcp 的五个工具都走这里；
// 网页用的端点与 CLI 共用同一套 Bearer 认证（requireAuth 同时认 cookie）。
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"

	"lumen/internal/task"
)

// TaskListOptions 是 GET /api/tasks 的过滤参数；零值表示不过滤。
type TaskListOptions struct {
	Project  string // 项目 id
	Status   task.Status
	Assignee string // 只支持 "me"（服务端按 token 解析）
	Label    string
	Deleted  bool // 回收站视图
	Limit    int  // 服务端上限 500；0 用服务端默认
}

// ListTasks 列出我可见的任务摘要（不含正文）。
func ListTasks(ctx context.Context, host, token string, opts TaskListOptions) ([]task.TaskSummary, error) {
	q := url.Values{}
	if opts.Project != "" {
		q.Set("project", opts.Project)
	}
	if opts.Status != "" {
		q.Set("status", string(opts.Status))
	}
	if opts.Assignee != "" {
		q.Set("assignee", opts.Assignee)
	}
	if opts.Label != "" {
		q.Set("label", opts.Label)
	}
	if opts.Deleted {
		q.Set("deleted", "1")
	}
	if opts.Limit > 0 {
		q.Set("limit", strconv.Itoa(opts.Limit))
	}
	path := "/api/tasks"
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	var res struct {
		Tasks []task.TaskSummary `json:"tasks"`
	}
	if err := doJSON(ctx, http.MethodGet, host, path, nil, token, &res); err != nil {
		return nil, err
	}
	return res.Tasks, nil
}

// TaskDetail 是 GET /api/tasks/{id} 的响应：任务全文加周边。服务端响应里还有
// commits 字段，MCP 工具面用不到，解码时忽略。
type TaskDetail struct {
	*task.Task
	Comments       []task.Comment     `json:"comments"`
	Attachments    []task.Attachment  `json:"attachments"`
	Sessions       []task.SessionLink `json:"sessions"`
	HiddenSessions int                `json:"hiddenSessions"`
}

// GetTask 取任务全文与评论、附件、关联会话（可见性由服务端谓词把关）。
func GetTask(ctx context.Context, host, token, id string) (*TaskDetail, error) {
	var res TaskDetail
	if err := doJSON(ctx, http.MethodGet, host, taskPath(id), nil, token, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// GetTaskBrief 取服务端渲染的任务简报（渲染单点在 task.Brief）。
func GetTaskBrief(ctx context.Context, host, token, id string) (string, error) {
	var res struct {
		Brief string `json:"brief"`
	}
	if err := doJSON(ctx, http.MethodGet, host, taskPath(id)+"/brief", nil, token, &res); err != nil {
		return "", err
	}
	return res.Brief, nil
}

// UpdateTask 改任务（缺省字段不改；状态可任意流转）。任务不可见时 404。
func UpdateTask(ctx context.Context, host, token, id string, in task.TaskUpdate) (*task.Task, error) {
	var out task.Task
	if err := doJSON(ctx, http.MethodPatch, host, taskPath(id), in, token, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// AddComment 发任务评论。
func AddComment(ctx context.Context, host, token, taskID, body string) (*task.Comment, error) {
	var out task.Comment
	if err := doJSON(ctx, http.MethodPost, host, taskPath(taskID)+"/comments",
		map[string]string{"body": body}, token, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// UploadAttachment 上传一个任务附件（multipart，文件字段 file，字段 name 是
// 展示名，与服务端 handleAttachmentUpload 对齐）。服务端同样跑
// redact.CheckAttachment（两端一份实现），客户端闸门挡在前面的密钥不出本机。
func UploadAttachment(ctx context.Context, host, token, taskID, name string, data []byte) (*task.Attachment, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", name)
	if err != nil {
		return nil, err
	}
	if _, err := fw.Write(data); err != nil {
		return nil, err
	}
	if name != "" {
		if err := mw.WriteField("name", name); err != nil {
			return nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		normalizeHost(host)+taskPath(taskID)+"/attachments", &buf)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		// 与 doJSON 同一套 {"error":"code"} 归一
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(data, &e)
		return nil, &apiError{Status: resp.StatusCode, Code: e.Error}
	}
	var out task.Attachment
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return &out, nil
}

// taskPath 拼单任务路径；id 是 T-<n>，PathEscape 只是纵深防御。
func taskPath(id string) string { return "/api/tasks/" + url.PathEscape(id) }
