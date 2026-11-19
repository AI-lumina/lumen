package transcript

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestMessageRoundtrip(t *testing.T) {
	raw := `{"type":"tool-call","toolName":"Edit","input":{"file_path":"a.go","diff":"+x"},
		"output":{"userModified":false},"model":"claude-x"}`
	var m Message
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	if m.Type != MsgToolCall || m.ToolName == nil || *m.ToolName != "Edit" {
		t.Fatalf("%+v", m)
	}
	out, err := json.Marshal(m)
	if err != nil || !strings.Contains(string(out), `"file_path":"a.go"`) {
		t.Fatal(string(out), err)
	}
}

func TestMessageRejectsUnknownType(t *testing.T) {
	var m Message
	if err := json.Unmarshal([]byte(`{"type":"nope"}`), &m); err == nil {
		t.Fatal("want error")
	}
}
