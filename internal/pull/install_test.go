package pull

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"testing"
	"time"
)

func TestRolloutPathUsesLocalTime(t *testing.T) {
	cst := time.FixedZone("CST", 8*3600)
	// UTC 还是 12-10 23:30，本地已经是 12-11 07:30：目录与文件名都用本地时间。
	start := time.Date(2026, 12, 10, 23, 30, 5, 0, time.UTC)
	got := rolloutPath(filepath.Join("C", "Users", "b", ".codex"), "019b-x", start, cst)
	want := filepath.Join("C", "Users", "b", ".codex", "sessions", "2026", "12", "11",
		"rollout-2026-12-11T07-30-05-019b-x.jsonl")
	if got != want {
		t.Fatalf("rolloutPath = %q\n期望 %q", got, want)
	}
}

func TestReadModelProvider(t *testing.T) {
	home := t.TempDir()
	if got := ReadModelProvider(home); got != "openai" {
		t.Fatalf("没有 config.toml = %q", got)
	}
	cfg := filepath.Join(home, "config.toml")
	if err := os.WriteFile(cfg, []byte("model = \"gpt-5\"\nmodel_provider = \"my-proxy\"\n\n[model_providers.my-proxy]\nname = \"x\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := ReadModelProvider(home); got != "my-proxy" {
		t.Fatalf("model_provider = %q", got)
	}
	if err := os.WriteFile(cfg, []byte("model = \"gpt-5\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := ReadModelProvider(home); got != "openai" {
		t.Fatalf("没配 model_provider = %q", got)
	}
	if err := os.WriteFile(cfg, []byte("model_provider = [broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := ReadModelProvider(home); got != "openai" {
		t.Fatalf("config.toml 坏了 = %q", got)
	}
}

func TestNewThreadID(t *testing.T) {
	re := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	a, b := NewThreadID(), NewThreadID()
	if !re.MatchString(a) || !re.MatchString(b) || a == b {
		t.Fatalf("线程 id = %q / %q（应是互不相同的 UUIDv4）", a, b)
	}
}

func TestValidateDir(t *testing.T) {
	home := t.TempDir()
	proj := filepath.Join(home, "proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(home, "f.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	sep := string(filepath.Separator)
	cases := []struct {
		name, in, want, wantCode, wantMsg string
	}{
		{"存在的目录", proj, proj, "", ""},
		{"~ 展开", "~" + sep + "proj", proj, "", ""},
		{"~ 本身", "~", home, "", ""},
		{"不存在的目录", filepath.Join(home, "nope"), "", CodeDirNotFound, "目录不存在"},
		{"是个文件", file, "", CodeDirNotFound, "目录不存在"},
		{"相对路径", "proj", "", CodeDirNotFound, "绝对路径"},
		{"空", "  ", "", CodeDirNotFound, "不能为空"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := validateDir(c.in, home)
			if c.wantCode == "" {
				if err != nil || got != c.want {
					t.Fatalf("validateDir(%q) = %q, %v，期望 %q", c.in, got, err, c.want)
				}
				return
			}
			assertCode(t, err, 400, c.wantCode, c.wantMsg)
		})
	}
}

func TestWriteAtomic(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sessions", "2026", "12", "10")
	path := filepath.Join(dir, "rollout-x.jsonl")
	if err := writeAtomic(path, []byte("{}\n")); err != nil {
		t.Fatalf("writeAtomic（连目录一起建）: %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "{}\n" {
		t.Fatalf("文件内容 = %q, %v", data, err)
	}
	// 改名到位后不留临时文件。
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("目录里应只有落点文件，得到 %v, %v", entries, err)
	}
}

func TestLedgerUpsertAndCap(t *testing.T) {
	var entries []ledgerEntry
	for i := 0; i < ledgerMax+30; i++ {
		entries = upsertLedger(entries, ledgerEntry{Host: "h", TranscriptID: "id-" + strconv.Itoa(i), ThreadID: "t" + strconv.Itoa(i)})
	}
	if len(entries) != ledgerMax {
		t.Fatalf("超过上限应截到 %d 条，得到 %d", ledgerMax, len(entries))
	}
	// 同一个（服务器, 会话行 id）再同步：新记录顶替旧记录并排到最前。
	entries = upsertLedger(entries, ledgerEntry{Host: "h", TranscriptID: "id-5", ThreadID: "t-new"})
	if len(entries) != ledgerMax || entries[0].ThreadID != "t-new" {
		t.Fatalf("upsert 后 = %d 条，首条 %q", len(entries), entries[0].ThreadID)
	}
	n := 0
	for _, e := range entries {
		if e.TranscriptID == "id-5" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("id-5 在账本里出现了 %d 次", n)
	}
	if e := findLedger(entries, "h", "id-5"); e == nil || e.ThreadID != "t-new" {
		t.Fatalf("findLedger = %v", e)
	}
	if e := findLedger(entries, "other-host", "id-5"); e != nil {
		t.Fatalf("账本按服务器区分，别的服务器不该命中：%v", e)
	}

	// 落盘再读回是同一份；账本坏了按空处理。
	dir := t.TempDir()
	if err := saveLedger(dir, entries[:3]); err != nil {
		t.Fatal(err)
	}
	if got := loadLedger(dir); !reflect.DeepEqual(got, entries[:3]) {
		t.Fatalf("读回 = %+v\n期望 %+v", got, entries[:3])
	}
	if err := os.WriteFile(ledgerPath(dir), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := loadLedger(dir); got != nil {
		t.Fatalf("坏账本应按空处理，得到 %+v", got)
	}
}
