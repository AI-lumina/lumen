package transcript

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sharedPtr(s string) *string { return &s }

func TestNormalizeEditInputFromOldNew(t *testing.T) {
	tc := &Message{
		Type:     MsgToolCall,
		ToolName: sharedPtr("Edit"),
		Input:    json.RawMessage(`{"file_path":"a.go","old_string":"x","new_string":"y"}`),
		Output:   json.RawMessage(`"ok"`), // 字符串输出没有 structuredPatch → 由 old/new 拼 diff
	}
	NormalizeEditInput(tc)
	var got struct {
		FilePath   string `json:"file_path"`
		Diff       string `json:"diff"`
		OldString  string `json:"old_string"`
		LineOffset int    `json:"lineOffset"`
	}
	if err := json.Unmarshal(tc.Input, &got); err != nil {
		t.Fatal(err)
	}
	if got.FilePath != "a.go" || got.Diff != "-x\n+y\n" || got.OldString != "" || got.LineOffset != 0 {
		t.Fatalf("input = %s", tc.Input)
	}
}

func TestNormalizeEditInputFromStructuredPatch(t *testing.T) {
	tc := &Message{
		Type:     MsgToolCall,
		ToolName: sharedPtr("Edit"),
		Input:    json.RawMessage(`{"file_path":"a.go","old_string":"x","new_string":"b"}`),
		Output:   json.RawMessage(`{"structuredPatch":[{"oldStart":12,"lines":["-a","+b"]}]}`),
	}
	NormalizeEditInput(tc)
	var got struct {
		Diff       string `json:"diff"`
		LineOffset int    `json:"lineOffset"`
	}
	if err := json.Unmarshal(tc.Input, &got); err != nil {
		t.Fatal(err)
	}
	if got.Diff != "-a\n+b\n" || got.LineOffset != 12 {
		t.Fatalf("input = %s", tc.Input)
	}
}

func TestNormalizeEditInputLeavesOthersAlone(t *testing.T) {
	cases := map[string]*Message{
		"not Edit": {
			Type: MsgToolCall, ToolName: sharedPtr("Write"),
			Input: json.RawMessage(`{"file_path":"a","content":"x"}`), Output: json.RawMessage(`"ok"`),
		},
		"no output": {
			Type: MsgToolCall, ToolName: sharedPtr("Edit"),
			Input: json.RawMessage(`{"file_path":"a","old_string":"x","new_string":"y"}`),
		},
	}
	for name, tc := range cases {
		before := string(tc.Input)
		NormalizeEditInput(tc)
		if string(tc.Input) != before {
			t.Errorf("%s: input rewritten to %s", name, tc.Input)
		}
	}
}

func TestFormatCwdWithTilde(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home dir")
	}
	got := FormatCwdWithTilde(filepath.Join(home, "work", "repo"))
	if !strings.HasPrefix(got, "~") || strings.Contains(got, home) {
		t.Fatalf("home path %q → %q, want ~-prefixed", filepath.Join(home, "work", "repo"), got)
	}
	if FormatCwdWithTilde("/srv/app") != "/srv/app" {
		t.Fatal("non-home path must be unchanged")
	}
}
