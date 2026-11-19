package db

import (
	"path/filepath"
	"testing"
)

func TestMigrateCreatesAllTables(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for _, table := range []string{"users", "sessions", "repos", "repo_acl", "transcripts",
		"commits", "blobs", "transcript_blobs", "device_codes", "schema_migrations"} {
		var name string
		err := d.DB.QueryRow(
			`SELECT name FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&name)
		if err != nil {
			t.Fatalf("table %s missing: %v", table, err)
		}
	}
}

func TestMigrateIdempotent(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Migrate(); err != nil {
		t.Fatalf("second migrate failed: %v", err)
	}
	d.Close()
}
