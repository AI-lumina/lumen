package configedit

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestSetJSONMemberAtCreatesNested(t *testing.T) {
	out, err := SetJSONMemberAt([]byte(`{"a":1}`), []string{"mcp", "servers"}, "demo",
		[]byte(`{"command":"run"}`))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	mcp := got["mcp"].(map[string]any)
	servers := mcp["servers"].(map[string]any)
	demo := servers["demo"].(map[string]any)
	if demo["command"] != "run" || got["a"].(float64) != 1 {
		t.Fatalf("结构不对：%s", out)
	}
}

func TestSetJSONMemberAtReplacesOnlyTarget(t *testing.T) {
	raw := []byte("{\n  \"mcp\": {\n    \"servers\": {\n      \"a\": {\"command\":\"a\"},\n      \"b\": {\"command\":\"b\"}\n    }\n  },\n  \"other\": true\n}")
	out, err := SetJSONMemberAt(raw, []string{"mcp", "servers"}, "a", []byte(`{"command":"new"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"b": {"command":"b"}`) {
		t.Fatalf("非目标成员被改动：%s", out)
	}
	if !strings.Contains(string(out), `"other": true`) {
		t.Fatalf("顶层其他键被改动：%s", out)
	}
	if !strings.Contains(string(out), `"a":{"command":"new"}`) {
		t.Fatalf("目标未替换：%s", out)
	}
}

func TestSetJSONMemberAtInsertsIntoExistingTable(t *testing.T) {
	raw := []byte(`{"mcp":{"servers":{}}}`)
	out, err := SetJSONMemberAt(raw, []string{"mcp", "servers"}, "x", []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != `{"mcp":{"servers":{"x":{}}}}` {
		t.Fatalf("got %s", out)
	}
}

func TestDelJSONMemberAt(t *testing.T) {
	raw := []byte(`{"mcp":{"servers":{"a":{},"b":{}}},"keep":1}`)
	out, changed, err := DelJSONMemberAt(raw, []string{"mcp", "servers"}, "a")
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	servers := got["mcp"].(map[string]any)["servers"].(map[string]any)
	if _, ok := servers["a"]; ok {
		t.Fatalf("a 没删掉：%s", out)
	}
	if _, ok := servers["b"]; !ok {
		t.Fatalf("b 被误删：%s", out)
	}
	if got["keep"].(float64) != 1 {
		t.Fatalf("顶层其他键被改动：%s", out)
	}
}

func TestDelJSONMemberAtMissing(t *testing.T) {
	raw := []byte(`{"mcp":{"servers":{}}}`)
	out, changed, err := DelJSONMemberAt(raw, []string{"mcp", "servers"}, "nope")
	if err != nil || changed || string(out) != string(raw) {
		t.Fatalf("changed=%v err=%v out=%s", changed, err, out)
	}
}

func TestSanitizeJSONC(t *testing.T) {
	raw := []byte("{\n  // 说明\n  \"mcpServers\": {\n    \"a\": {\"url\": \"http://x//y\"},\n  },\n  /* 块注释 */\n  \"n\": 1,\n}\n")
	clean, err := SanitizeJSONC(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(clean) {
		t.Fatalf("严格化后仍不合法：%s", clean)
	}
	if !strings.Contains(string(clean), `http://x//y`) {
		t.Fatalf("字符串里的 // 被当成注释：%s", clean)
	}
	if strings.Contains(string(clean), "说明") || strings.Contains(string(clean), "块注释") {
		t.Fatalf("注释没去掉：%s", clean)
	}
	out, err := SetJSONMemberAt(clean, []string{"mcpServers"}, "b", []byte(`{"command":"b"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(out) || !strings.Contains(string(out), `"b":{"command":"b"}`) {
		t.Fatalf("编辑失败：%s", out)
	}
}

func TestSanitizeJSONCRefusesJSON5(t *testing.T) {
	raw := []byte("{ unquoted: 1,\n // c\n }")
	_, err := SanitizeJSONC(raw)
	if !errors.Is(err, ErrUnsupportedJSON) {
		t.Fatalf("want ErrUnsupportedJSON, got %v", err)
	}
}
