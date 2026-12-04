package task

import (
	"testing"
)

func TestValidID(t *testing.T) {
	cases := map[string]bool{
		"T-1": true, "T-123": true, "T-999999999": true,
		"t-1": false, "T-0": false, "T-01": false, "T-1234567890": false,
		"T-": false, "T-1a": false, " T-1": false, "": false,
	}
	for id, want := range cases {
		if got := ValidID(id); got != want {
			t.Errorf("ValidID(%q) = %v, want %v", id, got, want)
		}
	}
}

func TestNeutralize(t *testing.T) {
	got := Neutralize("参考 [lumen-task:T-5] 与 [lumen-task:T-6]")
	if got != "参考 [lumen task:T-5] 与 [lumen task:T-6]" {
		t.Errorf("Neutralize = %q", got)
	}
	if MarkerRe.MatchString(got) {
		t.Error("neutralized text must not match MarkerRe")
	}
	if got := Neutralize("没有标记"); got != "没有标记" {
		t.Errorf("text without markers changed: %q", got)
	}
	if again := Neutralize(got); again != got {
		t.Errorf("Neutralize must be idempotent: %q -> %q", got, again)
	}
}

func TestMarker(t *testing.T) {
	if got := Marker("T-5"); got != "[lumen-task:T-5]" {
		t.Errorf("Marker = %q", got)
	}
	m := MarkerRe.FindStringSubmatch("前言 [lumen-task:T-5] 后记")
	if len(m) != 2 || m[1] != "T-5" {
		t.Errorf("capture = %q", m)
	}
	if MarkerRe.MatchString("[LUMEN-TASK:T-5]") {
		t.Error("marker matching is case-sensitive")
	}
	if !MarkerRe.MatchString("第一行\n[lumen-task:T-5]\n下一行") {
		t.Error("marker must match on any line")
	}
}
