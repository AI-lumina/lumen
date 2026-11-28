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

func TestSetJSONMemberRejectsInvalidValue(t *testing.T) {
	// jsonGate：value 字节非法必须拒绝，不产出坏文件
	if _, err := SetJSONMember([]byte(sampleClaude), "mcpServers", "x", []byte("{")); err == nil {
		t.Fatal("want error on invalid value bytes")
	}
}

func TestSetJSONMemberBytePreservation(t *testing.T) {
	// 字节级保格式：插入只加目标成员的字节，其余（缩进、顺序、换行）原样
	raw := "{\n  \"a\": 1,\n  \"mcpServers\": {\n    \"old\": true\n  },\n  \"z\": 2\n}\n"
	out, err := SetJSONMember([]byte(raw), "mcpServers", "new", []byte(`1`))
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"a\": 1,\n  \"mcpServers\": {\"new\":1,\n    \"old\": true\n  },\n  \"z\": 2\n}\n"
	if string(out) != want {
		t.Fatalf("got:\n%q\nwant:\n%q", out, want)
	}
}

func TestJSONScannerStringAdversarial(t *testing.T) {
	// 字符串里含结构字符、转义引号、\u 代理对、多字节 UTF-8：结构定位不受干扰，
	// 替换/删除只动目标成员的字节。
	raw := `{
  "a{}\":\"b": "v}alue",
  "key\ud83d\ude00": "值}",
  "mcpServers": {
    "x": {"deep\":}": ["\"}]"]}
  },
  "tail": 1
}
`
	out, err := SetJSONMember([]byte(raw), "mcpServers", "x", []byte(`{"command":"c"}`))
	if err != nil {
		t.Fatal(err)
	}
	wantSet := `{
  "a{}\":\"b": "v}alue",
  "key\ud83d\ude00": "值}",
  "mcpServers": {
    "x":{"command":"c"}
  },
  "tail": 1
}
`
	if string(out) != wantSet {
		t.Fatalf("set got:\n%q\nwant:\n%q", out, wantSet)
	}
	out2, changed, err := DelJSONMember([]byte(raw), "mcpServers", "x")
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	// 删的是成员字节本身；KeyStart 之前的缩进（4 空格）与换行留在原地
	wantDel := "{\n" +
		"  \"a{}\\\":\\\"b\": \"v}alue\",\n" +
		"  \"key\\ud83d\\ude00\": \"值}\",\n" +
		"  \"mcpServers\": {\n" +
		"    \n" +
		"  },\n" +
		"  \"tail\": 1\n" +
		"}\n"
	if string(out2) != wantDel {
		t.Fatalf("del got:\n%q\nwant:\n%q", out2, wantDel)
	}
}

func TestDelJSONMemberCommaCleanup(t *testing.T) {
	// 中间成员：连同它后面的逗号一起删
	out, changed, err := DelJSONMember([]byte(`{"mcpServers":{"a":1,"b":2},"keep":true}`), "mcpServers", "a")
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if want := `{"mcpServers":{"b":2},"keep":true}`; string(out) != want {
		t.Fatalf("got %s, want %s", out, want)
	}
	// 最后成员：连同它前面的逗号一起删
	out, changed, err = DelJSONMember([]byte(`{"a":1,"mcpServers":{"b":1,"only":2},"keep":true}`), "mcpServers", "only")
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if want := `{"a":1,"mcpServers":{"b":1},"keep":true}`; string(out) != want {
		t.Fatalf("got %s, want %s", out, want)
	}
	// 目标表是顶层最后一个成员、其唯一成员被删：表外的逗号不受影响
	out, changed, err = DelJSONMember([]byte(`{"a":1,"mcpServers":{"only":1}}`), "mcpServers", "only")
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if want := `{"a":1,"mcpServers":{}}`; string(out) != want {
		t.Fatalf("got %s, want %s", out, want)
	}
}
