package configedit

import (
	"encoding/json"
	"strings"
	"testing"
)

const sampleClaude = `{
  "userID": "abc",
  "oauthAccount": {"emailAddress": "x@example.com"},
  "mcpServers": {
    "existing": {"command": "run", "args": ["a"]}
  },
  "projects": {
    "/repo": {"history": ["a", "b"]}
  }
}
`

func TestSetJSONMemberReplacesOnlyTarget(t *testing.T) {
	out, err := SetJSONMember([]byte(sampleClaude), "mcpServers", "existing",
		[]byte(`{"command":"new","env":{"K":"V"}}`))
	if err != nil {
		t.Fatal(err)
	}
	var top struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(out, &top); err != nil {
		t.Fatal(err)
	}
	if string(top.MCPServers["existing"]) != `{"command":"new","env":{"K":"V"}}` {
		t.Fatalf("member = %s", top.MCPServers["existing"])
	}
	if !strings.Contains(string(out), `"userID": "abc"`) ||
		!strings.Contains(string(out), `"history": ["a", "b"]`) {
		t.Fatal("other members disturbed")
	}
	if strings.Index(string(out), `"userID"`) > strings.Index(string(out), `"mcpServers"`) {
		t.Fatal("top-level order changed")
	}
}

func TestSetJSONMemberInsertsIntoExistingTable(t *testing.T) {
	out, err := SetJSONMember([]byte(sampleClaude), "mcpServers", "newone", []byte(`{"url":"http://x"}`))
	if err != nil {
		t.Fatal(err)
	}
	var top struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(out, &top); err != nil {
		t.Fatal(err)
	}
	if string(top.MCPServers["newone"]) != `{"url":"http://x"}` {
		t.Fatalf("inserted = %s", top.MCPServers["newone"])
	}
	if _, ok := top.MCPServers["existing"]; !ok {
		t.Fatal("existing lost")
	}
}

func TestSetJSONMemberCreatesMissingTable(t *testing.T) {
	out, err := SetJSONMember([]byte(`{"a":1}`), "mcpServers", "x", []byte(`{"command":"c"}`))
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(out, &top); err != nil {
		t.Fatal(err)
	}
	var table map[string]json.RawMessage
	if err := json.Unmarshal(top["mcpServers"], &table); err != nil {
		t.Fatal(err)
	}
	if string(table["x"]) != `{"command":"c"}` {
		t.Fatalf("table = %s", top["mcpServers"])
	}
}

func TestSetJSONMemberEmptyObject(t *testing.T) {
	out, err := SetJSONMember([]byte(`{}`), "mcpServers", "x", []byte(`1`))
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]any
	if err := json.Unmarshal(out, &top); err != nil {
		t.Fatal(err)
	}
}

func TestSetJSONMemberKeyNeedsEscaping(t *testing.T) {
	out, err := SetJSONMember([]byte(sampleClaude), "mcpServers", `we"ird`, []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	var top struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(out, &top); err != nil {
		t.Fatal(err)
	}
	if _, ok := top.MCPServers[`we"ird`]; !ok {
		t.Fatal("escaped key lost")
	}
}

func TestDelJSONMember(t *testing.T) {
	out, changed, err := DelJSONMember([]byte(sampleClaude), "mcpServers", "existing")
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	var top struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(out, &top); err != nil {
		t.Fatal(err)
	}
	if len(top.MCPServers) != 0 {
		t.Fatalf("left = %s", out)
	}
	out2, changed2, err := DelJSONMember([]byte(sampleClaude), "mcpServers", "nope")
	if err != nil || changed2 || string(out2) != sampleClaude {
		t.Fatalf("changed=%v err=%v", changed2, err)
	}
	raw := `{"mcpServers":{"only":{"a":1}},"keep":true}`
	out3, changed3, err := DelJSONMember([]byte(raw), "mcpServers", "only")
	if err != nil || !changed3 {
		t.Fatalf("changed=%v err=%v", changed3, err)
	}
	var top3 map[string]json.RawMessage
	if err := json.Unmarshal(out3, &top3); err != nil {
		t.Fatalf("del produced invalid json: %v\n%s", err, out3)
	}
	var empty map[string]any
	if err := json.Unmarshal(top3["mcpServers"], &empty); err != nil {
		t.Fatalf("table invalid: %v\n%s", err, out3)
	}
	if len(empty) != 0 {
		t.Fatalf("table not empty: %s", top3["mcpServers"])
	}
	if _, ok := top3["keep"]; !ok {
		t.Fatal("keep lost")
	}
}

func TestJSONRefusesInvalidInput(t *testing.T) {
	if _, err := SetJSONMember([]byte("{broken"), "mcpServers", "x", []byte(`{}`)); err == nil {
		t.Fatal("want error on invalid input")
	}
}
