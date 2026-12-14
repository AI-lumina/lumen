package api

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"lumen/internal/db"
	"lumen/internal/transcript"
)

const maxIngestBody = 128 << 20 // multipart 总量上限（含 blob 文件）

func (s *Server) handleIngest(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	r.Body = http.MaxBytesReader(w, r.Body, maxIngestBody)
	if err := r.ParseMultipartForm(64 << 20); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeErr(w, 413, "body_too_large")
			return
		}
		writeErr(w, 400, "bad_multipart")
		return
	}
	raw := r.FormValue("unifiedTranscript")
	declared := r.FormValue("sha256")
	if raw == "" || declared == "" {
		writeErr(w, 400, "missing_fields")
		return
	}
	sum := sha256.Sum256([]byte(raw))
	if hex.EncodeToString(sum[:]) != declared {
		writeErr(w, 400, "sha256_mismatch")
		return
	}
	var tr transcript.UnifiedTranscript
	if err := json.Unmarshal([]byte(raw), &tr); err != nil {
		writeErr(w, 400, "invalid_transcript")
		return
	}

	// 会话的开始/最后活动取内容里的时间戳，而不是入库时刻：历史会话补传时
	// 「开始」不应显示成今天，「最后活动」也不应随着重传漂移。
	now := time.Now()
	start, last := tr.SessionTimes()
	if start.IsZero() {
		start = now
	}
	if last.IsZero() {
		last = now
	}
	if last.Before(start) {
		last = start
	}
	startMs, lastMs := start.UnixMilli(), last.UnixMilli()

	// 统计页的两个派生值从内容里算：压缩次数、有内容的日期（服务器时区）。升级前已有的
	// 行由启动后的 RepairTranscriptDerived 回填。
	compactions := transcript.CompactionCount(&tr)
	daysJSON := transcript.ActiveDaysJSON(&tr, startMs, lastMs, time.Local)

	tx, err := s.DB.Begin()
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	defer tx.Rollback()

	// repo upsert 与 transcript 写入同一事务：无 TOCTOU，回滚不残留孤儿 repo
	repoID, err := upsertRepo(tx, tr.Git, lastMs, now.UnixMilli())
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}

	// blob 引用 ACL 预检：请求引用但未随传的 sha，必须存在且对当前用户可见
	if err := checkBlobRefs(tx, user.ID, raw, r); err != nil {
		writeErr(w, 403, err.Error())
		return
	}
	for key := range r.MultipartForm.File {
		// key 形如 "blob:<sha256>"；写 blob 文件 + 记录
		if err := s.storeBlobFromFile(r, key, tx); err != nil {
			writeErr(w, 400, "blob_store")
			return
		}
	}

	// 三态幂等：unchanged（同 sha 短路）/ created（无既有行）/ updated（行存在但内容变化）。
	var existingID, existingSHA string
	err = tx.QueryRow(`SELECT id, sha256 FROM transcripts WHERE user_id=? AND transcript_id=?`,
		user.ID, tr.ID).Scan(&existingID, &existingSHA)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		writeErr(w, 500, "internal")
		return
	}
	if err == nil && existingSHA == declared {
		// unchanged 也补记 blob 关联（幂等）：M1 时代行 / 首传未附 blob 的补链。
		// 此前该分支早退未提交事务，补链与 blobs 行被 defer Rollback 回滚（文件已落盘成孤儿）。
		if err := linkTranscriptBlobs(tx, existingID, r); err != nil {
			writeErr(w, 500, "internal")
			return
		}
		// 重传同样的内容也顺手修正行时间：历史行的 created_at/updated_at 是
		// 入库时刻（见本函数上方），靠这次 UPDATE 收敛到内容时间。
		if err := updateTranscriptTimes(tx, existingID, startMs, lastMs); err != nil {
			writeErr(w, 500, "internal")
			return
		}
		if err := tx.Commit(); err != nil {
			writeErr(w, 500, "internal")
			return
		}
		writeJSON(w, 200, map[string]any{"id": existingID, "status": "unchanged"})
		return
	}
	id, status := existingID, "updated"
	if errors.Is(err, sql.ErrNoRows) {
		id, status = db.NewID(), "created"
	}

	_, err = tx.Exec(`INSERT INTO transcripts (id, repo_id, user_id, transcript_id, source, sha256,
			model, cwd, blended_tokens, cost_usd, message_count, tool_count, user_msg_count,
			files_changed, lines_added, lines_removed, input_tokens, cached_input_tokens,
			output_tokens, reasoning_tokens, total_tokens, created_at, updated_at,
			compaction_count, active_days)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(user_id, transcript_id) DO UPDATE SET
			repo_id=excluded.repo_id, sha256=excluded.sha256, model=excluded.model,
			cwd=excluded.cwd, blended_tokens=excluded.blended_tokens, cost_usd=excluded.cost_usd,
			message_count=excluded.message_count, tool_count=excluded.tool_count,
			user_msg_count=excluded.user_msg_count, files_changed=excluded.files_changed,
			lines_added=excluded.lines_added, lines_removed=excluded.lines_removed,
			input_tokens=excluded.input_tokens, cached_input_tokens=excluded.cached_input_tokens,
			output_tokens=excluded.output_tokens, reasoning_tokens=excluded.reasoning_tokens,
			total_tokens=excluded.total_tokens,
			created_at=MIN(transcripts.created_at, excluded.created_at), updated_at=excluded.updated_at,
			compaction_count=excluded.compaction_count, active_days=excluded.active_days`,
		id, repoID, user.ID, tr.ID, string(tr.Source), declared,
		tr.Model, tr.Cwd, tr.BlendedTokens, tr.CostUSD, tr.MessageCount, tr.ToolCount,
		tr.UserMsgCount, tr.FilesChanged, tr.LinesAdded, tr.LinesRemoved,
		tr.TokenUsage.InputTokens, tr.TokenUsage.CachedInputTokens, tr.TokenUsage.OutputTokens,
		tr.TokenUsage.ReasoningOutputTokens, tr.TokenUsage.TotalTokens, startMs, lastMs,
		compactions, daysJSON)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	// 记录 blob ↔ transcript 关联（blob 可见性凭此判定）
	if err := linkTranscriptBlobs(tx, id, r); err != nil {
		writeErr(w, 500, "internal")
		return
	}
	// 完整 transcript JSON 落盘（内容寻址存储）
	if err := s.storeTranscriptJSON(id, user.ID, raw); err != nil {
		writeErr(w, 500, "internal")
		return
	}
	if err := tx.Commit(); err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"id": id, "status": status})
}

// upsertRepo 在事务内 upsert repo 并返回其 id（git 无 repo 信息时返回 nil）。
// INSERT..ON CONFLICT 消除并发首写同一 repo 的 TOCTOU，再 SELECT 取实际行 id。
// last_activity 取会话的最后活动时间并只增不减：补传历史会话不该把仓库的
// 「最后活动」拉回过去。
func upsertRepo(tx *sql.Tx, git *transcript.GitContext, lastActivity, now int64) (*string, error) {
	if git == nil || git.Repo == nil || *git.Repo == "" {
		return nil, nil
	}
	if _, err := tx.Exec(`INSERT INTO repos (id, repo, last_activity, created_at) VALUES (?,?,?,?)
		ON CONFLICT(repo) DO UPDATE SET
			last_activity=MAX(COALESCE(repos.last_activity, 0), excluded.last_activity)`,
		db.NewID(), *git.Repo, lastActivity, now); err != nil {
		return nil, err
	}
	var id string
	if err := tx.QueryRow(`SELECT id FROM repos WHERE repo=?`, *git.Repo).Scan(&id); err != nil {
		return nil, err
	}
	return &id, nil
}

// updateTranscriptTimes 把行时间收敛到本次上传内容的时间边界。created_at 取
// MIN：历史行存的是入库时刻（晚于真实开始），本次开始更早时正好修正；之后的
// 重传不会把开始时间往后推。updated_at 直接对齐内容，否则历史行的入库时刻
// 永远比真实最后活动晚。
func updateTranscriptTimes(tx *sql.Tx, id string, startMs, lastMs int64) error {
	_, err := tx.Exec(`UPDATE transcripts
		SET created_at=MIN(created_at, ?), updated_at=?
		WHERE id=?`, startMs, lastMs, id)
	return err
}

// blobRefRe 匹配 transcript JSON 中全部内容寻址 blob 引用（如 ImageRef.Sha256）。
var blobRefRe = regexp.MustCompile(`"sha256"\s*:\s*"([0-9a-fA-F]{64})"`)

// checkBlobRefs 校验 transcript JSON 引用的每个 blob：未随请求上传的 sha，
// 必须已存在且通过 CanSee 谓词可见（有可见 transcript 关联），否则 blob_forbidden。
// 随请求上传的 sha 由 multipart sha 校验自证，无需可见性。
func checkBlobRefs(tx *sql.Tx, userID, raw string, r *http.Request) error {
	attached := map[string]bool{}
	for key := range r.MultipartForm.File {
		if sha, ok := strings.CutPrefix(key, "blob:"); ok {
			attached[strings.ToLower(sha)] = true
		}
	}
	seen := map[string]bool{}
	for _, m := range blobRefRe.FindAllStringSubmatch(raw, -1) {
		sha := strings.ToLower(m[1])
		if attached[sha] || seen[sha] {
			continue
		}
		seen[sha] = true
		if !blobVisible(tx, userID, sha) {
			return errors.New("blob_forbidden")
		}
	}
	return nil
}

// linkTranscriptBlobs 幂等记录本次上传 blob 与 transcript 行的关联。
func linkTranscriptBlobs(tx *sql.Tx, rowID string, r *http.Request) error {
	for key := range r.MultipartForm.File {
		sha, ok := strings.CutPrefix(key, "blob:")
		if !ok {
			continue
		}
		if _, err := tx.Exec(`INSERT INTO transcript_blobs (transcript_id, sha256) VALUES (?,?)
			ON CONFLICT DO NOTHING`, rowID, strings.ToLower(sha)); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) storeBlobFromFile(r *http.Request, key string, tx *sql.Tx) error {
	fh := r.MultipartForm.File[key][0]
	f, err := fh.Open()
	if err != nil {
		return err
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		return err
	}
	sha := strings.TrimPrefix(key, "blob:")
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != sha {
		return errors.New("sha256_mismatch")
	}
	if err := s.storeBlobBytes(sha, data); err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO blobs (sha256, media_type, size, created_at) VALUES (?,?,?,?)
		ON CONFLICT(sha256) DO NOTHING`, sha, normalizeBlobMediaType(fh.Header.Get("Content-Type")),
		len(data), time.Now().UnixMilli())
	return err
}

func (s *Server) storeTranscriptJSON(id, userID, raw string) error {
	dir := filepath.Join(s.BlobDir, "transcripts", userID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, id+".json"), []byte(raw), 0o644)
}
