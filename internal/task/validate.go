package task

import (
	"strings"
	"unicode/utf8"
)

// 字段上限（协作设计 §14）。长度一律按字符数（rune）算，不按字节。
const (
	MaxTitleLen       = 200
	MaxBodyLen        = 20000
	MaxCommentLen     = 10000
	MaxLabels         = 10
	MaxLabelLen       = 30
	MaxDeliverables   = 50
	MaxDeliverableLen = 500
	MaxBranchLen      = 200
	MaxProjectNameLen = 100
	MaxGoalLen        = 20000
)

// ValidationError 指出一个字段的问题。Reason 是给开发者看的英文短句，界面按 Field 定位。
type ValidationError struct {
	Field  string `json:"field"`
	Reason string `json:"reason"`
}

type ValidationErrors []ValidationError

func (e ValidationErrors) Error() string {
	if len(e) == 0 {
		return "task: validation failed"
	}
	return "task: " + e[0].Field + ": " + e[0].Reason
}

type validator struct{ errs ValidationErrors }

func (v *validator) add(field, reason string) {
	v.errs = append(v.errs, ValidationError{Field: field, Reason: reason})
}

// checkLen：min > 0 时空白串算缺失。
func (v *validator) checkLen(field, s string, min, max int) {
	if min > 0 && strings.TrimSpace(s) == "" {
		v.add(field, "required")
		return
	}
	if n := utf8.RuneCountInString(s); n < min {
		v.add(field, "too short")
	} else if n > max {
		v.add(field, "too long")
	}
}

func (v *validator) labels(labels []string) {
	if len(labels) > MaxLabels {
		v.add("labels", "too many")
	}
	seen := map[string]bool{}
	for _, l := range labels {
		l = strings.TrimSpace(l)
		switch {
		case l == "":
			v.add("labels", "empty label")
		case utf8.RuneCountInString(l) > MaxLabelLen:
			v.add("labels", "label too long")
		case seen[l]:
			v.add("labels", "duplicate label")
		}
		seen[l] = true
	}
}

func (v *validator) deliverables(ds []Deliverable) {
	if len(ds) > MaxDeliverables {
		v.add("deliverables", "too many")
	}
	for _, d := range ds {
		v.checkLen("deliverables", d.Path, 1, MaxDeliverableLen)
		v.checkLen("deliverables", d.Note, 0, MaxDeliverableLen)
	}
}

// Validate 校验被设置的字段。required 为 true（创建）时 Title 必填。
func (u *TaskUpdate) Validate(required bool) ValidationErrors {
	v := &validator{}
	if u.Title != nil {
		v.checkLen("title", *u.Title, 1, MaxTitleLen)
	} else if required {
		v.add("title", "required")
	}
	if u.Body != nil {
		v.checkLen("body", *u.Body, 0, MaxBodyLen)
	}
	if u.Acceptance != nil {
		v.checkLen("acceptance", *u.Acceptance, 0, MaxBodyLen)
	}
	if u.Deliverables != nil {
		v.deliverables(*u.Deliverables)
	}
	if u.Status != nil && !u.Status.Valid() {
		v.add("status", "unknown status")
	}
	if u.Priority != nil && !u.Priority.Valid() {
		v.add("priority", "unknown priority")
	}
	if u.Labels != nil {
		v.labels(*u.Labels)
	}
	if u.Branch != nil {
		v.checkLen("branch", *u.Branch, 0, MaxBranchLen)
	}
	return v.errs
}

// Validate 校验被设置的字段。required 为 true（创建）时 Name 必填。
func (u *ProjectUpdate) Validate(required bool) ValidationErrors {
	v := &validator{}
	if u.Name != nil {
		v.checkLen("name", *u.Name, 1, MaxProjectNameLen)
	} else if required {
		v.add("name", "required")
	}
	if u.Description != nil {
		v.checkLen("description", *u.Description, 0, MaxGoalLen)
	}
	if u.Goal != nil {
		v.checkLen("goal", *u.Goal, 0, MaxGoalLen)
	}
	return v.errs
}

// ValidateComment 校验评论正文。
func ValidateComment(body string) ValidationErrors {
	v := &validator{}
	v.checkLen("body", body, 1, MaxCommentLen)
	return v.errs
}

// ValidRole 判断是不是项目成员角色的合法取值。
func ValidRole(role string) bool { return role == "admin" || role == "member" }

// NormalizeLabels 去空白、去空、去重，保持首次出现的顺序；结果永不为 nil，便于序列化成 []。
func NormalizeLabels(labels []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, l := range labels {
		l = strings.TrimSpace(l)
		if l == "" || seen[l] {
			continue
		}
		seen[l] = true
		out = append(out, l)
	}
	return out
}
