package watcher

import "testing"

// 对照 fork watch-state.test.ts 五场景：首见 Record / 未稳 Wait / 达稳 Ready /
// 变动 Reset（清零轮数）/ 已上传 SkipUploaded。
func TestDecideFileAction(t *testing.T) {
	fp := FileState{MtimeMs: 1000, Size: 200}
	if got := DecideFileAction(nil, fp, ""); got.Action != Record {
		t.Fatalf("first sight: got %+v, want Record", got)
	}

	w1 := DecideFileAction(&FileState{MtimeMs: 1000, Size: 200, StableRounds: 0}, fp, "")
	if w1.Action != Wait {
		t.Fatalf("round 1: got %+v, want Wait", w1)
	}

	w2 := DecideFileAction(&FileState{MtimeMs: 1000, Size: 200, StableRounds: 1}, fp, "")
	if w2.Action != Ready {
		t.Fatalf("round 2: got %+v, want Ready", w2)
	}

	r := DecideFileAction(&FileState{MtimeMs: 1000, Size: 200, StableRounds: 1}, FileState{MtimeMs: 2000, Size: 300}, "")
	if r.Action != Reset || r.State.StableRounds != 0 {
		t.Fatalf("changed: got %+v, want Reset with StableRounds=0", r)
	}

	sk := DecideFileAction(&FileState{MtimeMs: 1000, Size: 200, StableRounds: 1}, fp, Fingerprint(fp))
	if sk.Action != SkipUploaded {
		t.Fatalf("already uploaded: got %+v, want SkipUploaded", sk)
	}
}

// Fingerprint 格式固定为 "mtimeMs:size"，是 localstore 持久化的键值契约。
func TestFingerprintFormat(t *testing.T) {
	if got := Fingerprint(FileState{MtimeMs: 1000, Size: 200, StableRounds: 5}); got != "1000:200" {
		t.Fatalf("Fingerprint = %q, want %q", got, "1000:200")
	}
}
