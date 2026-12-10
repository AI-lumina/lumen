// Package task 是协作子系统 wire 类型的唯一来源（设计文档 2026-12-03-lumen-collaboration-design.md
// §5.2），并承载不依赖数据库的纯逻辑：字段校验、简报渲染。
//
// 它是叶子包，只依赖标准库。
package task

import "encoding/json"

type Status string

const (
	StatusTodo   Status = "todo"
	StatusDoing  Status = "doing"
	StatusPaused Status = "paused"
	StatusDone   Status = "done"
)

// Statuses 是流转状态的固定顺序（看板的四列）。
var Statuses = []Status{StatusTodo, StatusDoing, StatusPaused, StatusDone}

func (s Status) Valid() bool {
	return s == StatusTodo || s == StatusDoing || s == StatusPaused || s == StatusDone
}

type Priority string

const (
	PriorityLow    Priority = "low"
	PriorityNormal Priority = "normal"
	PriorityHigh   Priority = "high"
	PriorityUrgent Priority = "urgent"
)

func (p Priority) Valid() bool {
	return p == PriorityLow || p == PriorityNormal || p == PriorityHigh || p == PriorityUrgent
}

// Deliverable 是声明的交付物：路径与命名必须写明（设计文档 §9.2）。
type Deliverable struct {
	Path string `json:"path"`
	Note string `json:"note,omitempty"`
}

// UserRef 是对用户的公开引用，项目成员之间可见（处理人、创建者、评论作者）。
// 会话的 owner 不走它——那边按惯例不外露内部 id。
type UserRef struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
}

type RepoRef struct {
	ID   string `json:"id"`
	Repo string `json:"repo"`
}

// TaskSummary 是列表与看板用的摘要：不含正文、验收标准与交付物声明。
// SessionCount / LastActivityAt / Sources / AttachmentCount 是读取时算出来的派生字段，不落列。
type TaskSummary struct {
	ID              string   `json:"id"`
	ProjectID       string   `json:"projectId"`
	ProjectName     string   `json:"projectName"`
	Title           string   `json:"title"`
	Status          Status   `json:"status"`
	Priority        Priority `json:"priority"`
	Labels          []string `json:"labels"`
	Assignee        *UserRef `json:"assignee"`
	Repo            *RepoRef `json:"repo"`
	Branch          string   `json:"branch"`
	StartAt         *int64   `json:"startAt,omitempty"`
	DueAt           *int64   `json:"dueAt"`
	CreatedBy       *UserRef `json:"createdBy"`
	CreatedAt       int64    `json:"createdAt"`
	UpdatedAt       int64    `json:"updatedAt"`
	DoneAt          *int64   `json:"doneAt"`
	DeletedAt       *int64   `json:"deletedAt"`
	SessionCount    int      `json:"sessionCount"`
	AttachmentCount int      `json:"attachmentCount"`
	LastActivityAt  int64    `json:"lastActivityAt"`
	Sources         []string `json:"sources"`
}

// Task 是任务全文：摘要加正文三字段。
type Task struct {
	TaskSummary
	Body         string        `json:"body"`
	Acceptance   string        `json:"acceptance"`
	Deliverables []Deliverable `json:"deliverables"`
}

type Comment struct {
	ID        string   `json:"id"`
	TaskID    string   `json:"taskId"`
	Author    *UserRef `json:"author"`
	Body      string   `json:"body"`
	CreatedAt int64    `json:"createdAt"`
	EditedAt  *int64   `json:"editedAt"`
}

type Attachment struct {
	ID        string   `json:"id"`
	TaskID    string   `json:"taskId"`
	SHA256    string   `json:"sha256"`
	Name      string   `json:"name"`
	MediaType string   `json:"mediaType"`
	Size      int64    `json:"size"`
	Uploader  *UserRef `json:"uploader"`
	CreatedAt int64    `json:"createdAt"`
}

// TaskRef 是「会话已挂到的任务」的最小引用：项目会话列表的行上带着它。
type TaskRef struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status Status `json:"status"`
}

// TranscriptTask 是会话侧看到的一条「会话 → 任务」关联（GET /api/transcripts/{id}/tasks）。
// How 取 manual / mcp，以及升级前由任务标记自动挂上的 marker（历史数据，只读）。
type TranscriptTask struct {
	TaskRef
	ProjectID   string `json:"projectId"`
	ProjectName string `json:"projectName"`
	How         string `json:"how"`
	LinkedAt    int64  `json:"linkedAt"`
}

// ProjectTaskCandidates 是会话归属的一个项目与它底下可挂的任务。
type ProjectTaskCandidates struct {
	ID    string    `json:"id"`
	Name  string    `json:"name"`
	Tasks []TaskRef `json:"tasks"`
}

// ProjectFolder 是一条「成员的目录 ↔ 项目」关联：该成员在这个目录下上传的会话归属项目。
// Folder 与会话页文件夹栏的 key 是同一个值（” = 未归类）；Sessions 是该成员在这个目录下的
// 会话总数，不按观看者的可见性过滤——关联列表对全体项目成员可见，与仓库同一待遇。
type ProjectFolder struct {
	ID        string  `json:"id"`
	User      UserRef `json:"user"`
	Folder    string  `json:"folder"`
	Sessions  int64   `json:"sessions"`
	CreatedAt int64   `json:"createdAt"`
}

// SessionLink 是任务页里一条关联会话的摘要。TranscriptID 是 transcripts 的行 id（详情页路径
// /t/<id>），SessionID 是 agent 自己的会话 id。How 取 marker / manual / mcp。
type SessionLink struct {
	TranscriptID string  `json:"transcriptId"`
	SessionID    string  `json:"sessionId"`
	Source       string  `json:"source"`
	Username     string  `json:"username"`
	Model        *string `json:"model"`
	Cwd          *string `json:"cwd"`
	MessageCount int     `json:"messageCount"`
	CreatedAt    int64   `json:"createdAt"`
	UpdatedAt    int64   `json:"updatedAt"`
	How          string  `json:"how"`
	LinkedAt     int64   `json:"linkedAt"`
}

// Event 是动态的一行。Data 按 Kind 不同（设计文档 §6.3），前端按需解析。
type Event struct {
	ID        string          `json:"id"`
	ProjectID string          `json:"projectId"`
	TaskID    *string         `json:"taskId"`
	TaskTitle *string         `json:"taskTitle"`
	Actor     *UserRef        `json:"actor"`
	Kind      string          `json:"kind"`
	Data      json.RawMessage `json:"data"`
	CreatedAt int64           `json:"createdAt"`
}

// ACLGap 告诉项目管理员：这个成员对这个项目仓库有没有仓库 ACL。D12 默认下，没有 ACL 的成员
// 看不到关联会话的内容——不摆出来，成员会以为功能坏了（设计文档 §7.6）。
type ACLGap struct {
	UserID   string `json:"userId"`
	Username string `json:"username"`
	Repo     string `json:"repo"`
	HasACL   bool   `json:"hasAcl"`
}

type Member struct {
	UserRef
	Role    string `json:"role"` // admin / member
	AddedAt int64  `json:"addedAt"`
}

type ProjectSummary struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Role        string         `json:"role"` // admin / member / site_admin
	Counts      map[Status]int `json:"counts"`
	ArchivedAt  *int64         `json:"archivedAt"`
	UpdatedAt   int64          `json:"updatedAt"`
}

type Project struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Goal        string          `json:"goal"`
	LinkConsent bool            `json:"linkConsent"`
	Role        string          `json:"role"` // 调用者的角色：admin / member
	Members     []Member        `json:"members"`
	Repos       []RepoRef       `json:"repos"`
	Folders     []ProjectFolder `json:"folders"`
	Counts      map[Status]int  `json:"counts"`
	ACLGaps     []ACLGap        `json:"aclGaps,omitempty"` // 只给项目管理员与站点 admin
	CreatedAt   int64           `json:"createdAt"`
	UpdatedAt   int64           `json:"updatedAt"`
	ArchivedAt  *int64          `json:"archivedAt"`
}

// ProjectUpdate 是创建与修改项目共用的输入：缺省（nil）不改，创建时 Name 必填。
type ProjectUpdate struct {
	Name        *string `json:"name"`
	Description *string `json:"description"`
	Goal        *string `json:"goal"`
	LinkConsent *bool   `json:"linkConsent"`
}

// TaskUpdate 是创建与修改任务共用的输入：缺省（nil）不改；AssigneeID / RepoID / Branch /
// DueAt / StartAt 传空值（空串或 0）表示清空。经 lumen mcp 只允许改 Status / AssigneeID / Priority /
// DueAt / Branch，其余字段走网页——那是 MCP 计划里的限制，这里不设。
type TaskUpdate struct {
	Title        *string        `json:"title"`
	Body         *string        `json:"body"`
	Acceptance   *string        `json:"acceptance"`
	Deliverables *[]Deliverable `json:"deliverables"`
	Status       *Status        `json:"status"`
	Priority     *Priority      `json:"priority"`
	Labels       *[]string      `json:"labels"`
	AssigneeID   *string        `json:"assigneeId"`
	RepoID       *string        `json:"repoId"`
	Branch       *string        `json:"branch"`
	StartAt      *int64         `json:"startAt,omitempty"`
	DueAt        *int64         `json:"dueAt"`
}
