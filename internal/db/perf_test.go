package db

import (
	"path/filepath"
	"strings"
	"testing"
)

// 性能索引（迁移 0004）必须真的被查询计划选中。索引建了却没走上，等于没建——
// 这两条查询是列表首页与每个图片请求都要跑的。
func TestPerfIndexesAreUsed(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	plan := func(q string, args ...any) string {
		t.Helper()
		rows, err := d.Query(`EXPLAIN QUERY PLAN `+q, args...)
		if err != nil {
			t.Fatalf("explain: %v", err)
		}
		defer rows.Close()
		var lines []string
		for rows.Next() {
			var a, b, c int
			var detail string
			if err := rows.Scan(&a, &b, &c, &detail); err != nil {
				t.Fatal(err)
			}
			lines = append(lines, detail)
		}
		return strings.Join(lines, "\n")
	}

	// 会话列表首页：顺着 (created_at, id) 索引读、凑够一页就停，不再全表扫描后排序。
	got := plan(`SELECT `+transcriptCols+`, u.username
		FROM transcripts t JOIN users u ON u.id = t.user_id
		WHERE `+TranscriptCanSeeSQL+` ORDER BY t.created_at DESC, t.id DESC LIMIT 20`, CanSeeArgs("u1")...)
	if !strings.Contains(got, "idx_transcripts_created") {
		t.Fatalf("list page does not use idx_transcripts_created:\n%s", got)
	}
	if strings.Contains(got, "TEMP B-TREE") {
		t.Fatalf("list page still sorts:\n%s", got)
	}

	// blob 可见性：按 sha 走索引（原先 transcript_blobs 只有主键，按 sha 查是全表扫描）。
	got = plan(`SELECT 1 FROM transcript_blobs tb
		JOIN transcripts t ON t.id = tb.transcript_id
		WHERE tb.sha256 = ? AND `+TranscriptCanSeeSQL+` LIMIT 1`, append([]any{"x"}, CanSeeArgs("u1")...)...)
	if !strings.Contains(got, "idx_transcript_blobs_sha") {
		t.Fatalf("blob visibility does not use idx_transcript_blobs_sha:\n%s", got)
	}
}
