package api

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"lumen/internal/auth"
	"lumen/internal/db"
	"lumen/internal/transcript"
)

const maxIngestBody = 128 << 20 // multipart 总量上限（含 blob 文件）

// resolveCaptureOwner 判定采集写端点（ingest / commit-track）的归属上下文：
// 设备态：deviceID 恒为当前设备；若设备已绑定用户则 ownerUserID = dev.UserID，否则为 nil。
// 用户态：ownerUserID 恒为当前用户；若请求带 Bearer 且对应旧 CLI 设备登记，附带 deviceID。
func (s *Server) resolveCaptureOwner(r *http.Request) (ownerUserID, deviceID *string) {
	if dev := DeviceFrom(r); dev != nil {
		did := dev.ID
		deviceID = &did
		if dev.UserID != "" {
			uid := dev.UserID
			ownerUserID = &uid
		}
		return ownerUserID, deviceID
	}
	if user := UserFrom(r); user != nil {
		uid := user.ID
		ownerUserID = &uid
	}
	if bt := bearerToken(r); bt != "" {
		if d, err := s.DB.DeviceBySession(auth.TokenHash(bt)); err == nil && d != nil {
			did := d.ID
			deviceID = &did
		}
	}
	return ownerUserID, deviceID
}

func (s *Server) handleIngest(w http.ResponseWriter, r *http.Request) {
	ownerUserID, deviceID := s.resolveCaptureOwner(r)
	if ownerUserID == nil && deviceID == nil {
		writeErr(w, 401, "unauthorized")
		return
	}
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

	// 统计页的三个派生值从内容里算：压缩次数、有内容的日期（服务器时区）、agent 工作时长
	// 按日累计。升级前已有的行由启动后的 RepairTranscriptDerived / RepairTranscriptAgentTime 回填。
	compactions := transcript.CompactionCount(&tr)
	daysJSON := transcript.ActiveDaysJSON(&tr, startMs, lastMs, time.Local)
	agentJSON := transcript.AgentTimeJSON(&tr, time.Local)

	// blob 引用 ACL 预检移出写事务：只读批量查询，避免在全局写锁内扫 23MB 正则 + N+1 查库。
	if err := checkBlobRefs(s.DB, ownerUserID, deviceID, raw, r); err != nil {
		writeErr(w, 403, err.Error())
		return
	}

	// 将随传 blob 的读取、SHA256 校验与落盘全部提前到写事务之外，避免写锁内做磁盘 IO。
	type stagedBlob struct {
		sha       string
		mediaType string
		size      int
	}
	var staged []stagedBlob
	for key := range r.MultipartForm.File {
		sb, err := s.stageBlobFromFile(r, key)
		if err != nil {
			writeErr(w, 400, "blob_store")
			return
		}
		staged = append(staged, stagedBlob{sha: sb.sha, mediaType: sb.mediaType, size: sb.size})
	}

	// 前置只读检查：幂等重传且无新附件、且行时间已收敛时，零写锁直接短路返回 unchanged。
	var preID, preSHA string
	var preCreated, preUpdated int64
	var preErr error
	if ownerUserID != nil {
		preErr = s.DB.QueryRow(`SELECT id, sha256, created_at, updated_at FROM transcripts WHERE user_id=? AND transcript_id=?`,
			*ownerUserID, tr.ID).Scan(&preID, &preSHA, &preCreated, &preUpdated)
	} else {
		preErr = s.DB.QueryRow(`SELECT id, sha256, created_at, updated_at FROM transcripts WHERE device_id=? AND user_id IS NULL AND transcript_id=?`,
			*deviceID, tr.ID).Scan(&preID, &preSHA, &preCreated, &preUpdated)
	}
	if preErr != nil && !errors.Is(preErr, sql.ErrNoRows) {
		writeErr(w, 500, "internal")
		return
	}
	if preErr == nil && preSHA == declared && len(staged) == 0 && preCreated <= startMs && preUpdated == lastMs {
		writeJSON(w, 200, map[string]any{"id": preID, "status": "unchanged"})
		return
	}

	// 非 unchanged 时先将完整 transcript JSON 落盘在写事务之外（写锁持有时间从数百 ms 降至 <1ms）。
	preWrittenID := ""
	if preErr != nil || preSHA != declared {
		preWrittenID = preID
		if preWrittenID == "" {
			preWrittenID = db.NewID()
		}
		if err := s.storeTranscriptJSONByID(preWrittenID, raw); err != nil {
			writeErr(w, 500, "internal")
			return
		}
	}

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

	nowMs := now.UnixMilli()
	for _, sb := range staged {
		if _, err := tx.Exec(`INSERT INTO blobs (sha256, media_type, size, created_at) VALUES (?,?,?,?)
			ON CONFLICT(sha256) DO NOTHING`, sb.sha, sb.mediaType, sb.size, nowMs); err != nil {
			writeErr(w, 500, "internal")
			return
		}
	}

	// 三态幂等：unchanged（同 sha 短路）/ created（无既有行）/ updated（行存在但内容变化）。
	var existingID, existingSHA string
	if ownerUserID != nil {
		err = tx.QueryRow(`SELECT id, sha256 FROM transcripts WHERE user_id=? AND transcript_id=?`,
			*ownerUserID, tr.ID).Scan(&existingID, &existingSHA)
	} else {
		err = tx.QueryRow(`SELECT id, sha256 FROM transcripts WHERE device_id=? AND user_id IS NULL AND transcript_id=?`,
			*deviceID, tr.ID).Scan(&existingID, &existingSHA)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		writeErr(w, 500, "internal")
		return
	}
	if err == nil && existingSHA == declared {
		// unchanged 也补记 blob 关联（幂等）：M1 时代行 / 首传未附 blob 的补链。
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
		if preWrittenID != "" && preID == "" {
			id = preWrittenID
		} else {
			id = db.NewID()
		}
		status = "created"
	}

	if ownerUserID != nil {
		_, err = tx.Exec(`INSERT INTO transcripts (id, repo_id, user_id, device_id, transcript_id, source, sha256,
				model, cwd, blended_tokens, cost_usd, message_count, tool_count, user_msg_count,
				files_changed, lines_added, lines_removed, input_tokens, cached_input_tokens,
				output_tokens, reasoning_tokens, total_tokens, created_at, updated_at,
				compaction_count, active_days, agent_time)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(user_id, transcript_id) WHERE user_id IS NOT NULL DO UPDATE SET
				repo_id=excluded.repo_id,
				device_id=COALESCE(excluded.device_id, transcripts.device_id),
				sha256=excluded.sha256, model=excluded.model,
				cwd=excluded.cwd, blended_tokens=excluded.blended_tokens, cost_usd=excluded.cost_usd,
				message_count=excluded.message_count, tool_count=excluded.tool_count,
				user_msg_count=excluded.user_msg_count, files_changed=excluded.files_changed,
				lines_added=excluded.lines_added, lines_removed=excluded.lines_removed,
				input_tokens=excluded.input_tokens, cached_input_tokens=excluded.cached_input_tokens,
				output_tokens=excluded.output_tokens, reasoning_tokens=excluded.reasoning_tokens,
				total_tokens=excluded.total_tokens,
				created_at=MIN(transcripts.created_at, excluded.created_at), updated_at=excluded.updated_at,
				compaction_count=excluded.compaction_count, active_days=excluded.active_days,
				agent_time=excluded.agent_time`,
			id, repoID, *ownerUserID, deviceID, tr.ID, string(tr.Source), declared,
			tr.Model, tr.Cwd, tr.BlendedTokens, tr.CostUSD, tr.MessageCount, tr.ToolCount,
			tr.UserMsgCount, tr.FilesChanged, tr.LinesAdded, tr.LinesRemoved,
			tr.TokenUsage.InputTokens, tr.TokenUsage.CachedInputTokens, tr.TokenUsage.OutputTokens,
			tr.TokenUsage.ReasoningOutputTokens, tr.TokenUsage.TotalTokens, startMs, lastMs,
			compactions, daysJSON, agentJSON)
	} else {
		_, err = tx.Exec(`INSERT INTO transcripts (id, repo_id, user_id, device_id, transcript_id, source, sha256,
				model, cwd, blended_tokens, cost_usd, message_count, tool_count, user_msg_count,
				files_changed, lines_added, lines_removed, input_tokens, cached_input_tokens,
				output_tokens, reasoning_tokens, total_tokens, created_at, updated_at,
				compaction_count, active_days, agent_time)
			VALUES (?,?,NULL,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(device_id, transcript_id) WHERE user_id IS NULL AND device_id IS NOT NULL DO UPDATE SET
				repo_id=excluded.repo_id, sha256=excluded.sha256, model=excluded.model,
				cwd=excluded.cwd, blended_tokens=excluded.blended_tokens, cost_usd=excluded.cost_usd,
				message_count=excluded.message_count, tool_count=excluded.tool_count,
				user_msg_count=excluded.user_msg_count, files_changed=excluded.files_changed,
				lines_added=excluded.lines_added, lines_removed=excluded.lines_removed,
				input_tokens=excluded.input_tokens, cached_input_tokens=excluded.cached_input_tokens,
				output_tokens=excluded.output_tokens, reasoning_tokens=excluded.reasoning_tokens,
				total_tokens=excluded.total_tokens,
				created_at=MIN(transcripts.created_at, excluded.created_at), updated_at=excluded.updated_at,
				compaction_count=excluded.compaction_count, active_days=excluded.active_days,
				agent_time=excluded.agent_time`,
			id, repoID, *deviceID, tr.ID, string(tr.Source), declared,
			tr.Model, tr.Cwd, tr.BlendedTokens, tr.CostUSD, tr.MessageCount, tr.ToolCount,
			tr.UserMsgCount, tr.FilesChanged, tr.LinesAdded, tr.LinesRemoved,
			tr.TokenUsage.InputTokens, tr.TokenUsage.CachedInputTokens, tr.TokenUsage.OutputTokens,
			tr.TokenUsage.ReasoningOutputTokens, tr.TokenUsage.TotalTokens, startMs, lastMs,
			compactions, daysJSON, agentJSON)
	}
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	// 记录 blob ↔ transcript 关联（blob 可见性凭此判定）
	if err := linkTranscriptBlobs(tx, id, r); err != nil {
		writeErr(w, 500, "internal")
		return
	}
	// 若并发写导致最终 id 与预落盘 id 不同，在提交前补落到最终 id。
	if preWrittenID != id {
		if err := s.storeTranscriptJSONByID(id, raw); err != nil {
			writeErr(w, 500, "internal")
			return
		}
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
// 必须已存在且对当前归属主体可见（已归属用户走 CanSee 谓词，未绑定设备走 t.device_id=? AND t.user_id IS NULL），
// 否则 blob_forbidden。随请求上传的 sha 由 multipart sha 校验自证，无需可见性。
// 使用单条批量 IN 查询替代 N+1 循环查库；无 `"sha256"` 字样时零正则直接返回。
func checkBlobRefs(d *db.DB, ownerUserID, deviceID *string, raw string, r *http.Request) error {
	if !strings.Contains(raw, `"sha256"`) {
		return nil
	}
	attached := map[string]bool{}
	for key := range r.MultipartForm.File {
		if sha, ok := strings.CutPrefix(key, "blob:"); ok {
			attached[strings.ToLower(sha)] = true
		}
	}
	seen := map[string]bool{}
	var needed []string
	for _, m := range blobRefRe.FindAllStringSubmatch(raw, -1) {
		sha := strings.ToLower(m[1])
		if attached[sha] || seen[sha] {
			continue
		}
		seen[sha] = true
		needed = append(needed, sha)
	}
	if len(needed) == 0 {
		return nil
	}
	if ownerUserID == nil && deviceID == nil {
		return errors.New("blob_forbidden")
	}
	// 单条批量 SQL 检查全部引用的 blob 可见性（分块防止超过 SQLite 999 变量上限）。
	const chunk = 200
	for i := 0; i < len(needed); i += chunk {
		part := needed[i:min(i+chunk, len(needed))]
		ph := strings.Repeat("?,", len(part))
		ph = ph[:len(ph)-1]
		var query string
		var args []any
		if ownerUserID != nil {
			canSee := db.CanSeeArgs(*ownerUserID)
			args = make([]any, 0, len(part)+len(canSee))
			for _, sha := range part {
				args = append(args, sha)
			}
			args = append(args, canSee...)
			query = `SELECT COUNT(DISTINCT tb.sha256) FROM transcript_blobs tb
				JOIN transcripts t ON t.id = tb.transcript_id
				WHERE tb.sha256 IN (` + ph + `) AND ` + db.TranscriptCanSeeSQL
		} else {
			args = make([]any, 0, len(part)+1)
			for _, sha := range part {
				args = append(args, sha)
			}
			args = append(args, *deviceID)
			query = `SELECT COUNT(DISTINCT tb.sha256) FROM transcript_blobs tb
				JOIN transcripts t ON t.id = tb.transcript_id
				WHERE tb.sha256 IN (` + ph + `) AND t.device_id = ? AND t.user_id IS NULL`
		}
		var visibleCnt int
		err := d.QueryRow(query, args...).Scan(&visibleCnt)
		if err != nil || visibleCnt != len(part) {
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

type stagedBlobMeta struct {
	sha       string
	mediaType string
	size      int
}

func (s *Server) stageBlobFromFile(r *http.Request, key string) (stagedBlobMeta, error) {
	fh := r.MultipartForm.File[key][0]
	f, err := fh.Open()
	if err != nil {
		return stagedBlobMeta{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		return stagedBlobMeta{}, err
	}
	sha := strings.TrimPrefix(key, "blob:")
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != sha {
		return stagedBlobMeta{}, errors.New("sha256_mismatch")
	}
	if err := s.storeBlobBytes(sha, data); err != nil {
		return stagedBlobMeta{}, err
	}
	return stagedBlobMeta{
		sha:       sha,
		mediaType: normalizeBlobMediaType(fh.Header.Get("Content-Type")),
		size:      len(data),
	}, nil
}
