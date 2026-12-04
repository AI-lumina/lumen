package task

import (
	"strings"
	"testing"
)

func pstr(s string) *string         { return &s }
func pstatus(s Status) *Status      { return &s }
func pprio(p Priority) *Priority    { return &p }
func plabels(ls []string) *[]string { return &ls }

func TestStatusAndPriority(t *testing.T) {
	if len(Statuses) != 4 || Statuses[0] != StatusTodo || Statuses[3] != StatusDone {
		t.Fatalf("Statuses = %v", Statuses)
	}
	for _, s := range Statuses {
		if !s.Valid() {
			t.Errorf("%q should be valid", s)
		}
	}
	if Status("later").Valid() || Priority("top").Valid() {
		t.Error("unknown values must be invalid")
	}
	for _, p := range []Priority{PriorityLow, PriorityNormal, PriorityHigh, PriorityUrgent} {
		if !p.Valid() {
			t.Errorf("%q should be valid", p)
		}
	}
}

func TestTaskUpdateValidate(t *testing.T) {
	long := strings.Repeat("字", MaxBodyLen+1)
	cases := []struct {
		name      string
		in        TaskUpdate
		required  bool
		wantField string // 第一个错误所在的字段；空串表示应通过
	}{
		{"ok", TaskUpdate{Title: pstr("标题")}, true, ""},
		{"title required on create", TaskUpdate{}, true, "title"},
		{"title blank", TaskUpdate{Title: pstr("  ")}, true, "title"},
		{"title too long", TaskUpdate{Title: pstr(strings.Repeat("字", MaxTitleLen+1))}, true, "title"},
		{"title counts runes not bytes", TaskUpdate{Title: pstr(strings.Repeat("字", MaxTitleLen))}, true, ""},
		{"body too long", TaskUpdate{Title: pstr("t"), Body: &long}, true, "body"},
		{"acceptance too long", TaskUpdate{Title: pstr("t"), Acceptance: &long}, true, "acceptance"},
		{"unknown status", TaskUpdate{Title: pstr("t"), Status: pstatus("later")}, true, "status"},
		{"unknown priority", TaskUpdate{Title: pstr("t"), Priority: pprio("top")}, true, "priority"},
		{"too many labels", TaskUpdate{Title: pstr("t"), Labels: plabels(make([]string, MaxLabels+1))}, true, "labels"},
		{"empty label", TaskUpdate{Title: pstr("t"), Labels: plabels([]string{" ", "x"})}, true, "labels"},
		{"duplicate label", TaskUpdate{Title: pstr("t"), Labels: plabels([]string{"a", "a"})}, true, "labels"},
		{"label too long", TaskUpdate{Title: pstr("t"), Labels: plabels([]string{strings.Repeat("l", MaxLabelLen+1)})}, true, "labels"},
		{"deliverable without path", TaskUpdate{Title: pstr("t"), Deliverables: &[]Deliverable{{Note: "只有说明"}}}, true, "deliverables"},
		{"branch too long", TaskUpdate{Title: pstr("t"), Branch: pstr(strings.Repeat("b", MaxBranchLen+1))}, true, "branch"},
		{"patch without title is fine", TaskUpdate{Branch: pstr("main")}, false, ""},
	}
	for _, c := range cases {
		errs := c.in.Validate(c.required)
		if c.wantField == "" {
			if len(errs) != 0 {
				t.Errorf("%s: unexpected errors %+v", c.name, errs)
			}
			continue
		}
		if len(errs) == 0 || errs[0].Field != c.wantField {
			t.Errorf("%s: got %+v, want first error on %q", c.name, errs, c.wantField)
		}
	}
}

func TestTaskUpdateDeliverableCount(t *testing.T) {
	many := make([]Deliverable, MaxDeliverables+1)
	in := TaskUpdate{Title: pstr("t"), Deliverables: &many} // Validate 是指针方法，不能直接在字面量上调用
	errs := in.Validate(true)
	if len(errs) == 0 || errs[0].Field != "deliverables" {
		t.Errorf("got %+v", errs)
	}
}

func TestProjectUpdateValidate(t *testing.T) {
	cases := []struct {
		name      string
		in        ProjectUpdate
		required  bool
		wantField string
	}{
		{"ok", ProjectUpdate{Name: pstr("门户")}, true, ""},
		{"name required on create", ProjectUpdate{}, true, "name"},
		{"name blank", ProjectUpdate{Name: pstr(" ")}, true, "name"},
		{"name too long", ProjectUpdate{Name: pstr(strings.Repeat("n", MaxProjectNameLen+1))}, true, "name"},
		{"goal too long", ProjectUpdate{Name: pstr("p"), Goal: pstr(strings.Repeat("g", MaxGoalLen+1))}, true, "goal"},
		{"patch only consent", ProjectUpdate{LinkConsent: pbool(true)}, false, ""},
	}
	for _, c := range cases {
		errs := c.in.Validate(c.required)
		if c.wantField == "" {
			if len(errs) != 0 {
				t.Errorf("%s: unexpected errors %+v", c.name, errs)
			}
			continue
		}
		if len(errs) == 0 || errs[0].Field != c.wantField {
			t.Errorf("%s: got %+v, want first error on %q", c.name, errs, c.wantField)
		}
	}
}

func pbool(b bool) *bool { return &b }

func TestValidateCommentAndRoleAndLabels(t *testing.T) {
	if errs := ValidateComment("好的"); len(errs) != 0 {
		t.Errorf("plain comment: %+v", errs)
	}
	if errs := ValidateComment("  "); len(errs) == 0 {
		t.Error("blank comment must fail")
	}
	if errs := ValidateComment(strings.Repeat("c", MaxCommentLen+1)); len(errs) == 0 || errs[0].Field != "body" {
		t.Errorf("long comment: %+v", errs)
	}
	if !ValidRole("member") || !ValidRole("admin") || ValidRole("owner") {
		t.Error("ValidRole")
	}
	got := NormalizeLabels([]string{" a ", "", "b", "a", "b "})
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Errorf("NormalizeLabels = %q", got)
	}
	if got := NormalizeLabels(nil); got == nil || len(got) != 0 {
		t.Errorf("NormalizeLabels(nil) = %q, want empty non-nil slice", got)
	}
}

func TestValidationErrorsImplementsError(t *testing.T) {
	var err error = ValidationErrors{{Field: "title", Reason: "required"}}
	if err == nil || err.Error() != "task: title: required" {
		t.Errorf("Error() = %v", err)
	}
	if len(ValidationErrors{}.Error()) == 0 {
		t.Error("empty errors should still produce a message")
	}
}
