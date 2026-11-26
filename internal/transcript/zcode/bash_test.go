package zcode

import (
	"path/filepath"
	"testing"

	"lumen/internal/transcript/zcode/zcodetest"
)

// 只取状态为 completed 的 Bash 调用：错误态与其他工具都不算。
func TestBashOutputs(t *testing.T) {
	_, dbPath := zcodetest.NewDB(t)
	zcodetest.InsertSession(t, dbPath, "s1", "interactive", `C:\work\repo`, ts, ts, false)
	zcodetest.InsertMessage(t, dbPath, "m1", "s1", ts, `{"role":"assistant"}`)
	zcodetest.InsertPart(t, dbPath, "p1", "m1", "s1", ts+1000,
		`{"type":"tool","tool":"Bash","state":{"status":"completed","input":{"command":"git commit -m \"feat: x\""},"output":"[main abc1234] feat: x\n 1 file changed"}}`)
	zcodetest.InsertPart(t, dbPath, "p2", "m1", "s1", ts+2000,
		`{"type":"tool","tool":"Bash","state":{"status":"error","input":{"command":"git commit -m \"nope\""},"error":"boom"}}`)
	zcodetest.InsertPart(t, dbPath, "p3", "m1", "s1", ts+3000,
		`{"type":"tool","tool":"Read","state":{"status":"completed","input":{"file_path":"a"},"output":"[main deadbee] not a commit"}}`)

	got, err := BashOutputs(dbPath, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d calls, want 1: %+v", len(got), got)
	}
	if got[0].Command != `git commit -m "feat: x"` || got[0].Output != "[main abc1234] feat: x\n 1 file changed" {
		t.Errorf("call = %+v", got[0])
	}
	if want := ts + 1000; got[0].Time != want {
		t.Errorf("Time = %d, want %d", got[0].Time, want)
	}
}

func TestBashOutputsMissingDBIsEmpty(t *testing.T) {
	got, err := BashOutputs(filepath.Join(t.TempDir(), "nope.sqlite"), "s1")
	if err != nil || got != nil {
		t.Fatalf("got %+v, %v; want nil, nil", got, err)
	}
}
