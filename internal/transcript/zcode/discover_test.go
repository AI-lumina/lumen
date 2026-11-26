package zcode

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"lumen/internal/transcript/zcode/zcodetest"
)

const ts = int64(1_795_600_000_000)

// 只采 interactive 与 fork；未删除；归档的仍采；子会话与已删除的不采。
// 指纹的两个值取自会话行：time_updated 与消息数。
func TestDiscoverFiltersSessions(t *testing.T) {
	_, dbPath := zcodetest.NewDB(t)
	zcodetest.InsertSession(t, dbPath, "s-interactive", "interactive", `C:\work\a`, ts-5000, ts, false)
	zcodetest.InsertSession(t, dbPath, "s-fork", "fork", `C:\work\a`, ts-4000, ts-1000, false)
	zcodetest.InsertSession(t, dbPath, "s-archived", "interactive", `C:\work\b`, ts-6000, ts-2000, false)
	zcodetest.Exec(t, dbPath, `UPDATE session SET time_archived = ? WHERE id = ?`, ts-2500, "s-archived")
	zcodetest.InsertSession(t, dbPath, "s-subagent", "subagent_child", `C:\work\b`, ts-3000, ts-500, false)
	zcodetest.InsertSession(t, dbPath, "s-sidechat", "selection_side_chat", `C:\work\b`, ts-3000, ts-400, false)
	zcodetest.InsertSession(t, dbPath, "s-deleted", "interactive", `C:\work\b`, ts-3000, ts-300, true)

	zcodetest.InsertMessage(t, dbPath, "m1", "s-interactive", ts-5000, `{"role":"user"}`)
	zcodetest.InsertMessage(t, dbPath, "m2", "s-interactive", ts-4900, `{"role":"assistant"}`)
	zcodetest.InsertMessage(t, dbPath, "m3", "s-fork", ts-3900, `{"role":"user"}`)

	got, err := Discover(dbPath, 0)
	if err != nil {
		t.Fatal(err)
	}
	wantIDs := []string{"s-interactive", "s-fork", "s-archived"}
	if len(got) != len(wantIDs) {
		t.Fatalf("got %d sessions, want %d: %+v", len(got), len(wantIDs), got)
	}
	for i, want := range wantIDs {
		if got[i].ID != want {
			t.Fatalf("got[%d].ID = %q, want %q", i, got[i].ID, want)
		}
	}
	first := got[0]
	if first.Dir != `C:\work\a` || first.TimeUpdated != ts || first.MsgCount != 2 {
		t.Fatalf("first = %+v; want Dir=C:\\work\\a TimeUpdated=%d MsgCount=2", first, ts)
	}
}

// ZCode 运行时数据先进 WAL、尚未合并进主库文件：只读连接必须看得到 WAL 里的内容，
// 否则正在使用的 ZCode 的最新会话会采不到。
func TestDiscoverSeesUncheckpointedWAL(t *testing.T) {
	_, dbPath := zcodetest.NewDB(t)
	writer, err := sql.Open("sqlite", dbPath+"?_pragma=journal_mode(WAL)&_pragma=wal_autocheckpoint=0")
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if _, err := writer.Exec(`INSERT INTO session (id, directory, time_created, time_updated) VALUES ('s-live','C:\w',1,2)`); err != nil {
		t.Fatal(err)
	}
	// 确认这行数据确实只存在于 WAL 里（写入连接保持打开、自动 checkpoint 关闭）
	if info, err := os.Stat(dbPath + "-wal"); err != nil || info.Size() == 0 {
		t.Fatalf("wal file: err=%v size=%v; want a non-empty WAL", err, info)
	}

	got, err := Discover(dbPath, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "s-live" {
		t.Fatalf("got %+v; want s-live read from the WAL", got)
	}
}

func TestDiscoverLimit(t *testing.T) {
	_, dbPath := zcodetest.NewDB(t)
	for i, id := range []string{"s-old", "s-mid", "s-new"} {
		zcodetest.InsertSession(t, dbPath, id, "interactive", `C:\w`, ts, ts+int64(i)*1000, false)
	}
	got, err := Discover(dbPath, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "s-new" || got[1].ID != "s-mid" {
		t.Fatalf("limit 2 = %+v; want [s-new s-mid]", got)
	}
}

// 库文件不存在返回空且无错误（干净机器上没装 ZCode）。
func TestDiscoverMissingFileIsEmpty(t *testing.T) {
	got, err := Discover(filepath.Join(t.TempDir(), "nope.sqlite"), 10)
	if err != nil || got != nil {
		t.Fatalf("got %+v, %v; want nil, nil", got, err)
	}
}

// 库在但结构不符：返回 *ErrSchema。
func TestDiscoverSchemaError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "other.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE something (x text)`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	got, err := Discover(path, 10)
	var se *ErrSchema
	if got != nil || !errors.As(err, &se) {
		t.Fatalf("got %+v, %v; want nil, *ErrSchema", got, err)
	}
}

// 旧版结构没有 task_type / time_deleted / directory：不过滤照常发现，Dir 为空。
func TestDiscoverLegacySchema(t *testing.T) {
	path := writeLegacyDB(t)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO session (id, time_created, time_updated) VALUES ('s-old', 10, 20)`,
		`INSERT INTO message (id, session_id, time_created, data) VALUES ('m1', 's-old', 11, '{"role":"user"}')`,
		`INSERT INTO message (id, session_id, time_created, data) VALUES ('m2', 's-old', 12, '{"role":"user"}')`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	got, err := Discover(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "s-old" || got[0].Dir != "" || got[0].MsgCount != 2 {
		t.Fatalf("legacy: %+v, %v; want one session with Dir=\"\" MsgCount=2", got, err)
	}
}
