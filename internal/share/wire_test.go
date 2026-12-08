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

// InstallStates 是安装上报状态的白名单（device_installs.state 的 CHECK）。
func TestValidInstallState(t *testing.T) {
	for _, s := range []string{"ok", "partial", "modified", "missing", "needs_secret", "conflict", "source_revoked"} {
		if !ValidInstallState(s) {
			t.Fatalf("%s should be valid", s)
		}
	}
	if ValidInstallState("okk") || ValidInstallState("") {
		t.Fatal("invalid states accepted")
	}
}
