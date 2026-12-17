package task

import (
	"strings"
	"unicode/utf8"
)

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

// MaxExpertPromptLen 是专家完整角色设定的字符上限（支持较长的完整角色 Markdown）。
const MaxExpertPromptLen = 64000

type ExpertSource string

const (
	ExpertBuiltin     ExpertSource = "builtin"
	ExpertMarketplace ExpertSource = "marketplace"
	ExpertCustom      ExpertSource = "custom"
)

func (s ExpertSource) Valid() bool {
	return s == ExpertBuiltin || s == ExpertMarketplace || s == ExpertCustom
}

// ExpertPublishStatus 是全局专家库中用户创建专家的发布与审核状态。
type ExpertPublishStatus string

const (
	ExpertStatusDraft     ExpertPublishStatus = "draft"
	ExpertStatusPending   ExpertPublishStatus = "pending"
	ExpertStatusPublished ExpertPublishStatus = "published"
	ExpertStatusRejected  ExpertPublishStatus = "rejected"
)

func (s ExpertPublishStatus) Valid() bool {
	return s == ExpertStatusDraft || s == ExpertStatusPending || s == ExpertStatusPublished || s == ExpertStatusRejected
}

// ExpertSkillInfo 描述专家包内附带的一条专属技能（仅该专家使用，不混入本机全局技能）。
type ExpertSkillInfo struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	SkillMDPath string `json:"skillMdPath,omitempty"`
	HasScripts  bool   `json:"hasScripts,omitempty"`
	FileCount   int    `json:"fileCount,omitempty"`
}

// ExpertTeamMember 描述团队型专家（expertType == "team"）中的一名成员。
type ExpertTeamMember struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Profession string   `json:"profession,omitempty"`
	Role       string   `json:"role,omitempty"` // lead | member
	AgentPath  string   `json:"agentPath,omitempty"`
	Skills     []string `json:"skills,omitempty"` // 该成员 frontmatter 绑定的专属技能名
}

// ExpertBundleManifest 是 .tar.gz 专家包的结构化索引与安全审计摘要。
type ExpertBundleManifest struct {
	Skills       []ExpertSkillInfo `json:"skills"`
	LeadSkills   []string          `json:"leadSkills,omitempty"` // 主专家/主理人 frontmatter 声明的启动技能
	Rules        []string          `json:"rules"`
	References   []string          `json:"references"`
	Agents       []string          `json:"agents"`
	HasScripts   bool              `json:"hasScripts,omitempty"`
	HasMCPConfig bool              `json:"hasMcpConfig,omitempty"`
	FileCount    int               `json:"fileCount"`
}

// CatalogExpert 是全局专家目录（内置专家 + 团队发布专家 + 我的专家 + 项目启用专家）的统一投影，
// 供 GET /api/experts、GET /api/experts/{slug} 与 lumen mcp 的 expert_list/expert_get 共用。
type CatalogExpert struct {
	ID           string                `json:"id,omitempty"`
	Slug         string                `json:"slug"`
	Name         string                `json:"name"`
	Subtitle     string                `json:"subtitle,omitempty"`
	ExpertType   string                `json:"expertType,omitempty"` // agent | team
	Category     string                `json:"category"`             // product | engineering | design | data | content | marketing | operations | general
	Tags         []string              `json:"tags"`
	Description  string                `json:"description"`
	Vibe         string                `json:"vibe,omitempty"`
	Emoji        string                `json:"emoji,omitempty"`
	Color        string                `json:"color,omitempty"`
	Icon         string                `json:"icon,omitempty"`
	AvatarSHA256 string                `json:"avatarSha256,omitempty"`
	QuickPrompts []string              `json:"quickPrompts,omitempty"`
	TeamMembers  []ExpertTeamMember    `json:"teamMembers,omitempty"`
	BundleSHA256 string                `json:"bundleSha256,omitempty"`
	BundleSize   int64                 `json:"bundleSize,omitempty"`
	Bundle       *ExpertBundleManifest `json:"bundle,omitempty"`
	Source       ExpertSource          `json:"source"`
	Status       ExpertPublishStatus   `json:"status,omitempty"` // builtin 恒为 published；用户创建为 draft/pending/published/rejected
	ReviewNote   string                `json:"reviewNote,omitempty"`
	ReviewedBy   *UserRef              `json:"reviewedBy,omitempty"`
	ReviewedAt   *int64                `json:"reviewedAt,omitempty"`
	UsageCount   int                   `json:"usageCount"`
	Author       *UserRef              `json:"author,omitempty"`
	Provider     string                `json:"provider"`
	Version      string                `json:"version,omitempty"`
	Skills       []string              `json:"skills"`
	Prompt       string                `json:"prompt,omitempty"`
	ProjectID    string                `json:"projectId,omitempty"`
	ProjectName  string                `json:"projectName,omitempty"`
	CreatedAt    int64                 `json:"createdAt,omitempty"`
	UpdatedAt    int64                 `json:"updatedAt,omitempty"`
}

// HubExpertUpdate 是客户端创建 / 编辑个人与团队专家的统一输入。
type HubExpertUpdate struct {
	Slug        *string   `json:"slug"`
	Name        *string   `json:"name"`
	Subtitle    *string   `json:"subtitle"`
	Category    *string   `json:"category"`
	Tags        *[]string `json:"tags"`
	Description *string   `json:"description"`
	Vibe        *string   `json:"vibe"`
	Emoji       *string   `json:"emoji"`
	Color       *string   `json:"color"`
	Icon        *string   `json:"icon"`
	Skills      *[]string `json:"skills"`
	Prompt      *string   `json:"prompt"`
	Submit      *bool     `json:"submit"` // 创建或保存时是否同时提交发布审核
}

func (u *HubExpertUpdate) Validate(required bool) ValidationErrors {
	v := &validator{}
	if u.Name != nil {
		v.checkLen("name", *u.Name, 1, MaxTitleLen)
	} else if required {
		v.add("name", "required")
	}
	if u.Subtitle != nil {
		v.checkLen("subtitle", *u.Subtitle, 0, MaxLabelLen)
	}
	if u.Slug != nil {
		v.checkLen("slug", *u.Slug, 0, MaxProjectNameLen)
	}
	if u.Category != nil {
		v.checkLen("category", *u.Category, 0, MaxLabelLen)
	}
	if u.Description != nil {
		v.checkLen("description", *u.Description, 0, MaxBodyLen)
	}
	if u.Vibe != nil {
		v.checkLen("vibe", *u.Vibe, 0, MaxTitleLen)
	}
	if u.Emoji != nil {
		v.checkLen("emoji", *u.Emoji, 0, 16)
	}
	if u.Color != nil {
		v.checkLen("color", *u.Color, 0, 32)
	}
	if u.Icon != nil {
		v.checkLen("icon", *u.Icon, 0, 2000)
	}
	if u.Tags != nil {
		if len(*u.Tags) > 8 {
			v.add("tags", "at most 8 tags")
		}
		for _, t := range *u.Tags {
			if utf8.RuneCountInString(strings.TrimSpace(t)) > MaxLabelLen {
				v.add("tags", "tag too long")
				break
			}
		}
	}
	if u.Skills != nil {
		if len(*u.Skills) > 20 {
			v.add("skills", "at most 20 skills")
		}
	}
	if u.Prompt != nil {
		v.checkLen("prompt", *u.Prompt, 0, MaxExpertPromptLen)
	}
	return v.errs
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
		v.checkLen("prompt", *u.Prompt, 0, MaxExpertPromptLen)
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

// NormalizeSlug 让技能 slug 保持稳定、可引用的形式（上限 MaxLabelLen）。
func NormalizeSlug(s string) string {
	return normalizeSlugMax(s, MaxLabelLen)
}

// NormalizeExpertSlug 让专家 slug 保持稳定、可引用的形式（上限 MaxProjectNameLen，避免长专家名被截断）。
func NormalizeExpertSlug(s string) string {
	return normalizeSlugMax(s, MaxProjectNameLen)
}

func normalizeSlugMax(s string, maxLen int) string {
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
	if maxLen > 0 && utf8.RuneCountInString(out) > maxLen {
		out = string([]rune(out)[:maxLen])
		out = strings.Trim(out, "-")
	}
	return out
}
