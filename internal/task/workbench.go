package task

import (
	"strings"
	"unicode/utf8"
)

// TodoStatus 是项目计划层的独立状态机。它不复用 TaskStatus：
// Todo 描述“要做/谁负责/何时完成”，Task 描述“围绕哪个 AI 会话执行”。
type TodoStatus string

const (
	TodoPending   TodoStatus = "pending"
	TodoDoing     TodoStatus = "doing"
	TodoBlocked   TodoStatus = "blocked"
	TodoDone      TodoStatus = "done"
	TodoCancelled TodoStatus = "cancelled"
)

var TodoStatuses = []TodoStatus{TodoPending, TodoDoing, TodoBlocked, TodoDone, TodoCancelled}

func (s TodoStatus) Valid() bool {
	switch s {
	case TodoPending, TodoDoing, TodoBlocked, TodoDone, TodoCancelled:
		return true
	default:
		return false
	}
}

// Todo 是项目计划里的一条可分配、可跟踪的工作项。
type Todo struct {
	ID              string     `json:"id"`
	ProjectID       string     `json:"projectId"`
	Title           string     `json:"title"`
	Description     string     `json:"description"`
	Status          TodoStatus `json:"status"`
	Priority        Priority   `json:"priority"`
	DueAt           *int64     `json:"dueAt"`
	Assignees       []UserRef  `json:"assignees"`
	SourceTaskID    *string    `json:"sourceTaskId"`
	SourceTaskTitle *string    `json:"sourceTaskTitle"`
	CreatedBy       *UserRef   `json:"createdBy"`
	CreatedAt       int64      `json:"createdAt"`
	UpdatedAt       int64      `json:"updatedAt"`
	DoneAt          *int64     `json:"doneAt"`
}

// TodoUpdate 是创建与修改共用的输入；nil 表示不修改。
// DueAt=0、AssigneeIDs=[]、SourceTaskID="" 分别表示清空。
type TodoUpdate struct {
	Title        *string     `json:"title"`
	Description  *string     `json:"description"`
	Status       *TodoStatus `json:"status"`
	Priority     *Priority   `json:"priority"`
	DueAt        *int64      `json:"dueAt"`
	AssigneeIDs  *[]string   `json:"assigneeIds"`
	SourceTaskID *string     `json:"sourceTaskId"`
}

func (u *TodoUpdate) Validate(required bool) ValidationErrors {
	v := &validator{}
	if u.Title != nil {
		v.checkLen("title", *u.Title, 1, MaxTitleLen)
	} else if required {
		v.add("title", "required")
	}
	if u.Description != nil {
		v.checkLen("description", *u.Description, 0, MaxBodyLen)
	}
	if u.Status != nil && !u.Status.Valid() {
		v.add("status", "unknown status")
	}
	if u.Priority != nil && !u.Priority.Valid() {
		v.add("priority", "unknown priority")
	}
	if u.DueAt != nil && *u.DueAt < 0 {
		v.add("dueAt", "negative")
	}
	if u.AssigneeIDs != nil {
		if len(*u.AssigneeIDs) > 20 {
			v.add("assigneeIds", "too many")
		}
		seen := map[string]bool{}
		for _, id := range *u.AssigneeIDs {
			id = strings.TrimSpace(id)
			if id == "" || seen[id] {
				v.add("assigneeIds", "empty or duplicate")
			}
			seen[id] = true
		}
	}
	return v.errs
}

type AssetKind string

const (
	AssetFile     AssetKind = "file"
	AssetLink     AssetKind = "link"
	AssetArtifact AssetKind = "artifact"
)

func (k AssetKind) Valid() bool {
	return k == AssetFile || k == AssetLink || k == AssetArtifact
}

// Asset 是项目资产索引。AttachmentID 非空时可通过任务附件下载端点取回文件内容。
type Asset struct {
	ID           string    `json:"id"`
	ProjectID    string    `json:"projectId"`
	TaskID       *string   `json:"taskId"`
	TaskTitle    *string   `json:"taskTitle"`
	AttachmentID *string   `json:"attachmentId"`
	Kind         AssetKind `json:"kind"`
	Name         string    `json:"name"`
	Description  string    `json:"description"`
	Path         string    `json:"path"`
	URL          string    `json:"url"`
	MediaType    string    `json:"mediaType"`
	Size         int64     `json:"size"`
	SHA256       string    `json:"sha256"`
	CreatedBy    *UserRef  `json:"createdBy"`
	CreatedAt    int64     `json:"createdAt"`
	UpdatedAt    int64     `json:"updatedAt"`
}

// AssetUpdate 创建手工资产或修改已有资产。附件型资产由任务附件镜像创建，不允许改来源字段。
type AssetUpdate struct {
	Kind        *AssetKind `json:"kind"`
	Name        *string    `json:"name"`
	Description *string    `json:"description"`
	Path        *string    `json:"path"`
	URL         *string    `json:"url"`
}

func (u *AssetUpdate) Validate(required bool) ValidationErrors {
	v := &validator{}
	if u.Kind != nil && !u.Kind.Valid() {
		v.add("kind", "unknown kind")
	} else if required && u.Kind == nil {
		v.add("kind", "required")
	}
	if u.Name != nil {
		v.checkLen("name", *u.Name, 1, MaxTitleLen)
	} else if required {
		v.add("name", "required")
	}
	if u.Description != nil {
		v.checkLen("description", *u.Description, 0, MaxBodyLen)
	}
	if u.Path != nil {
		v.checkLen("path", *u.Path, 0, MaxDeliverableLen)
	}
	if u.URL != nil {
		v.checkLen("url", *u.URL, 0, 2000)
	}
	return v.errs
}

type ExpertSource string

const (
	ExpertBuiltin     ExpertSource = "builtin"
	ExpertMarketplace ExpertSource = "marketplace"
	ExpertCustom      ExpertSource = "custom"
)

func (s ExpertSource) Valid() bool {
	return s == ExpertBuiltin || s == ExpertMarketplace || s == ExpertCustom
}

// Expert 是项目引用的专家配置，不保存云端 zip 或本地安装产物。
// RuntimeAlias 是后续接 agent 运行时时的稳定绑定键。
type Expert struct {
	ID           string       `json:"id"`
	ProjectID    string       `json:"projectId"`
	Name         string       `json:"name"`
	Description  string       `json:"description"`
	Prompt       string       `json:"prompt"`
	Provider     string       `json:"provider"`
	Source       ExpertSource `json:"source"`
	Version      string       `json:"version"`
	RuntimeAlias string       `json:"runtimeAlias"`
	Icon         string       `json:"icon"`
	Enabled      bool         `json:"enabled"`
	CreatedBy    *UserRef     `json:"createdBy"`
	CreatedAt    int64        `json:"createdAt"`
	UpdatedAt    int64        `json:"updatedAt"`
}

type ExpertUpdate struct {
	Name         *string       `json:"name"`
	Description  *string       `json:"description"`
	Prompt       *string       `json:"prompt"`
	Provider     *string       `json:"provider"`
	Source       *ExpertSource `json:"source"`
	Version      *string       `json:"version"`
	RuntimeAlias *string       `json:"runtimeAlias"`
	Icon         *string       `json:"icon"`
	Enabled      *bool         `json:"enabled"`
}

func (u *ExpertUpdate) Validate(required bool) ValidationErrors {
	v := &validator{}
	if u.Name != nil {
		v.checkLen("name", *u.Name, 1, MaxTitleLen)
	} else if required {
		v.add("name", "required")
	}
	if u.Description != nil {
		v.checkLen("description", *u.Description, 0, MaxBodyLen)
	}
	if u.Prompt != nil {
		v.checkLen("prompt", *u.Prompt, 0, MaxGoalLen)
	}
	if u.Provider != nil {
		v.checkLen("provider", *u.Provider, 1, MaxLabelLen)
	}
	if u.Source != nil && !u.Source.Valid() {
		v.add("source", "unknown source")
	}
	if u.Version != nil {
		v.checkLen("version", *u.Version, 0, MaxLabelLen)
	}
	if u.RuntimeAlias != nil {
		v.checkLen("runtimeAlias", *u.RuntimeAlias, 0, MaxProjectNameLen)
	}
	if u.Icon != nil {
		v.checkLen("icon", *u.Icon, 0, 2000)
	}
	return v.errs
}

type SkillSource string

const (
	SkillBuiltin     SkillSource = "builtin"
	SkillMarketplace SkillSource = "marketplace"
	SkillProject     SkillSource = "project"
	SkillCustom      SkillSource = "custom"
)

func (s SkillSource) Valid() bool {
	return s == SkillBuiltin || s == SkillMarketplace || s == SkillProject || s == SkillCustom
}

// Skill 是项目技能引用。实际 SKILL.md/包仍由现有 library/share 子系统管理。
type Skill struct {
	ID          string      `json:"id"`
	ProjectID   string      `json:"projectId"`
	Name        string      `json:"name"`
	Slug        string      `json:"slug"`
	Description string      `json:"description"`
	Provider    string      `json:"provider"`
	Source      SkillSource `json:"source"`
	Version     string      `json:"version"`
	Icon        string      `json:"icon"`
	Enabled     bool        `json:"enabled"`
	CreatedBy   *UserRef    `json:"createdBy"`
	CreatedAt   int64       `json:"createdAt"`
	UpdatedAt   int64       `json:"updatedAt"`
}

type SkillUpdate struct {
	Name        *string      `json:"name"`
	Slug        *string      `json:"slug"`
	Description *string      `json:"description"`
	Provider    *string      `json:"provider"`
	Source      *SkillSource `json:"source"`
	Version     *string      `json:"version"`
	Icon        *string      `json:"icon"`
	Enabled     *bool        `json:"enabled"`
}

func (u *SkillUpdate) Validate(required bool) ValidationErrors {
	v := &validator{}
	if u.Name != nil {
		v.checkLen("name", *u.Name, 1, MaxTitleLen)
	} else if required {
		v.add("name", "required")
	}
	if u.Slug != nil {
		v.checkLen("slug", *u.Slug, 1, MaxLabelLen)
	} else if required {
		v.add("slug", "required")
	}
	if u.Description != nil {
		v.checkLen("description", *u.Description, 0, MaxBodyLen)
	}
	if u.Provider != nil {
		v.checkLen("provider", *u.Provider, 1, MaxLabelLen)
	}
	if u.Source != nil && !u.Source.Valid() {
		v.add("source", "unknown source")
	}
	if u.Version != nil {
		v.checkLen("version", *u.Version, 0, MaxLabelLen)
	}
	if u.Icon != nil {
		v.checkLen("icon", *u.Icon, 0, 2000)
	}
	return v.errs
}

type CollaboratorRole string

const (
	CollaboratorParticipant CollaboratorRole = "participant"
	CollaboratorWatcher     CollaboratorRole = "watcher"
)

func (r CollaboratorRole) Valid() bool {
	return r == CollaboratorParticipant || r == CollaboratorWatcher
}

// TaskCollaborator 显式表达“共同推进/关注任务”的成员。
// Lumen 的任务仍对全部项目成员可见；这个关系用于责任展示与后续通知。
type TaskCollaborator struct {
	TaskID    string           `json:"taskId"`
	User      UserRef          `json:"user"`
	Role      CollaboratorRole `json:"role"`
	AddedBy   *UserRef         `json:"addedBy"`
	CreatedAt int64            `json:"createdAt"`
}

// NormalizeSlug 让技能 slug 保持稳定、可引用的形式。
func NormalizeSlug(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	lastDash := false
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			lastDash = false
		case r == '-' || r == '_' || r == '/' || r == ' ':
			if b.Len() > 0 && !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	out := strings.Trim(b.String(), "-")
	if utf8.RuneCountInString(out) > MaxLabelLen {
		out = string([]rune(out)[:MaxLabelLen])
		out = strings.Trim(out, "-")
	}
	return out
}
