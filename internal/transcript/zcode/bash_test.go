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

// 预筛不能漏掉任何真正的 Bash 调用，也不能替判定做主：
//   - 正文里出现 "Bash" 的非工具 part 会被取出来，但不算调用；
//   - 工具名写成 \u 转义形式的 Bash 调用照样取到；
//   - 输出里带 \u 转义（HTML 字符被转义时常见）的 Bash 调用照样取到。
func TestBashOutputsPrefilterKeepsRealCalls(t *testing.T) {
	_, dbPath := zcodetest.NewDB(t)
	zcodetest.InsertSession(t, dbPath, "s1", "interactive", "", ts, ts, false)
	zcodetest.InsertMessage(t, dbPath, "m1", "s1", ts, `{"role":"assistant"}`)
	zcodetest.InsertPart(t, dbPath, "p1", "m1", "s1", ts+1000,
		`{"type":"text","text":"run it with Bash, not cmd"}`)
	zcodetest.InsertPart(t, dbPath, "p2", "m1", "s1", ts+2000,
		`{"type":"tool","tool":"Bash","state":{"status":"completed","input":{"command":"echo \u003cdiv\u003e"},"output":"ok"}}`)
	zcodetest.InsertPart(t, dbPath, "p3", "m1", "s1", ts+3000,
		`{"type":"tool","tool":"\u0042ash","state":{"status":"completed","input":{"command":"ls"},"output":"a"}}`)
	zcodetest.InsertPart(t, dbPath, "p4", "m1", "s1", ts+4000,
		`{"type":"tool","tool":"\u0052ead","state":{"status":"completed","input":{"file_path":"a"},"output":"[main deadbee]"}}`)

	got, err := BashOutputs(dbPath, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d calls, want 2: %+v", len(got), got)
	}
	if got[0].Command != "echo \u003cdiv\u003e" || got[0].Output != "ok" || got[0].Time != ts+2000 {
		t.Errorf("call #1 = %+v", got[0])
	}
	if got[1].Command != "ls" || got[1].Output != "a" || got[1].Time != ts+3000 {
		t.Errorf("call #2 = %+v", got[1])
	}
}

func TestBashOutputsMissingDBIsEmpty(t *testing.T) {
	got, err := BashOutputs(filepath.Join(t.TempDir(), "nope.sqlite"), "s1")
	if err != nil || got != nil {
		t.Fatalf("got %+v, %v; want nil, nil", got, err)
	}
}
