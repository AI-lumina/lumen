package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"lumen/internal/transcript"
)

// POST /api/blobs/exists 是逐个 HEAD /api/blobs/<sha> 的批量版：对每个 sha，「在
// existing 里」必须恰好等于「HEAD 返回 200」——包括没有关联、有 ACL、没 ACL 三种情形。
// 这是不信类型检查、只信测试的接缝：客户端据此跳过上传，判错就是引用丢失。
func TestBlobExistsBatchMatchesHead(t *testing.T) {
	s, ts := newTestServer(t)
	owner := mustCreateUser(t, s, "anna")
	other := mustCreateUser(t, s, "bruno")
	repoID := mustCreateRepo(t, s, "github.com/o/r")
	rowID := mustCreateTranscript(t, s, repoID, owner.ID)

	insertBlob := func(name string) string {
		t.Helper()
		sha := fmt.Sprintf("%064x", name[0])
		if err := s.storeBlobBytes(sha, []byte("blob-"+name)); err != nil {
			t.Fatal(err)
		}
		if _, err := s.DB.Exec(`INSERT INTO blobs (sha256, media_type, size, created_at) VALUES (?,?,?,?)`,
			sha, "image/png", 10, time.Now().UnixMilli()); err != nil {
			t.Fatal(err)
		}
		if _, err := s.DB.Exec(`INSERT INTO transcript_blobs (transcript_id, sha256) VALUES (?,?)`, rowID, sha); err != nil {
			t.Fatal(err)
		}
		return sha
	}
	shaA, shaB := insertBlob("a"), insertBlob("b")
	shaGone := strings.Repeat("cd", 32) // 从未存在

	headStatus := func(token, sha string) int {
		req, _ := http.NewRequest(http.MethodHead, ts.URL+"/api/blobs/"+sha, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	postBatch := func(token string, shas []string) (int, []string) {
		t.Helper()
		body, _ := json.Marshal(transcript.BlobExistsRequest{Shas: shas})
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/blobs/exists", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.Header.Get("Content-Type") != "application/json" {
			t.Fatalf("content-type = %q", resp.Header.Get("Content-Type"))
		}
		var out transcript.BlobExistsResponse
		if resp.StatusCode != http.StatusOK {
			return resp.StatusCode, nil
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, out.Existing
	}
	check := func(token string) {
		t.Helper()
		status, existing := postBatch(token, []string{shaA, shaB, shaGone, shaA}) // 重复的 sha 也收
		if status != http.StatusOK {
			t.Fatalf("status = %d", status)
		}
		for _, sha := range []string{shaA, shaB, shaGone} {
			inBatch, headOK := slices.Contains(existing, sha), headStatus(token, sha) == http.StatusOK
			if inBatch != headOK {
				t.Fatalf("sha %s: batch says %v, HEAD says %v", sha[:8], inBatch, headOK)
			}
		}
	}

	tokOwner, tokOther := loginAs(t, ts, owner), loginAs(t, ts, other)
	check(tokOwner) // 本人：两个都在
	check(tokOther) // 没有 ACL：都不在
	if err := s.DB.GrantRepoAccess(other.ID, repoID); err != nil {
		t.Fatal(err)
	}
	check(tokOther) // 授权后：都在

	// 大小写归一；空列表回空数组（不是 null）
	status, existing := postBatch(tokOwner, []string{strings.ToUpper(shaA)})
	if status != http.StatusOK || !slices.Equal(existing, []string{shaA}) {
		t.Fatalf("uppercase sha: status=%d existing=%v", status, existing)
	}
	if status, existing = postBatch(tokOwner, nil); status != http.StatusOK || existing == nil || len(existing) != 0 {
		t.Fatalf("empty: status=%d existing=%v", status, existing)
	}
	// 非法 sha、超限 → 400
	if status, _ = postBatch(tokOwner, []string{shaA, "not-a-sha"}); status != http.StatusBadRequest {
		t.Fatalf("bad sha: status = %d", status)
	}
	if status, _ = postBatch(tokOwner, make([]string, transcript.BlobExistsMaxShas+1)); status != http.StatusBadRequest {
		t.Fatalf("too many: status = %d", status)
	}
	// 未登录 → 401
	if status, _ = postBatch("", []string{shaA}); status != http.StatusUnauthorized {
		t.Fatalf("anonymous: status = %d", status)
	}
}
