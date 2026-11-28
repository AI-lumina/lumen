package share

import (
	"encoding/json"
	"testing"
)

// JobResult 是指令结果的 wire 形态：状态 + 给用户看的明细。
func TestJobResultJSON(t *testing.T) {
	r := JobResult{Status: "needs_secret", Detail: "缺少槽：OPENAI_API_KEY"}
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"status":"needs_secret","detail":"缺少槽：OPENAI_API_KEY"}`
	if string(b) != want {
		t.Fatalf("json = %s, want %s", b, want)
	}
}
