package db

import (
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// ErrDeviceAlreadyEnrolled 表示 device_key 已注册，但调用方未提供匹配的既有 device_token。
var ErrDeviceAlreadyEnrolled = errors.New("db: device already enrolled")

// TranscriptBodyReplace 描述 BindDevice 合并冲突会话时，api 层需用 FromID 的正文原子替换 ToID 的正文。
type TranscriptBodyReplace struct {
	FromID string
	ToID   string
}

// BindResult 是 BindDevice 的执行结果。
type BindResult struct {
	Device             *Device
	ClaimedTranscripts int
	MergedTranscripts  int
	BodyReplacements   []TranscriptBodyReplace
	RemovedIDs         []string // 合并后已删除的冗余行 ID（api 层可清理对应 _by_id 文件）
}

// EnrollDevice 注册或刷新持久设备身份：
//   - device_key 不存在：新建未绑定设备（user_id=NULL, session_hash=NULL, auto_sync_own=0），
//     写入 device_token_hash 与在线时段，返回 created=true；
//   - device_key 已存在：使用常量时间比对校验 existingTokenHash 与库中 device_token_hash，
//     为空或不匹配时回滚并返回 ErrDeviceAlreadyEnrolled；匹配时仅刷新 platform/version/agents/
//     catalog_enabled/last_seen_at（保留 name、user_id、auto_sync_own、device_token_hash），
//     记录在线时段并返回 created=false。
func (d *DB) EnrollDevice(deviceKey, newTokenHash, existingTokenHash string, in DeviceUpsert) (dev *Device, created bool, err error) {
	agents, err := json.Marshal(nonNil(in.Agents))
	if err != nil {
		return nil, false, err
	}
	enabled := 0
	if in.CatalogEnabled {
		enabled = 1
	}
	now := time.Now().UnixMilli()

	tx, err := d.Begin()
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()

	var devID string
	var storedHash sql.NullString
	err = tx.QueryRow(`SELECT id, device_token_hash FROM devices WHERE device_key=?`, deviceKey).Scan(&devID, &storedHash)
	if errors.Is(err, sql.ErrNoRows) {
		devID = NewID()
		if _, err := tx.Exec(`INSERT INTO devices
			(id, user_id, session_hash, device_key, device_token_hash, name, platform, version,
			 agents, catalog_enabled, auto_sync_own, last_seen_at, created_at)
			VALUES (?, NULL, NULL, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?)`,
			devID, deviceKey, newTokenHash, in.Name, in.Platform, in.Version,
			string(agents), enabled, now, now); err != nil {
			return nil, false, err
		}
		if err := recordDevicePresenceTx(tx, devID, now); err != nil {
			return nil, false, err
		}
		if err := tx.Commit(); err != nil {
			return nil, false, err
		}
		dev, err = d.GetDevice(devID)
		return dev, true, err
	}
	if err != nil {
		return nil, false, err
	}

	if existingTokenHash == "" || !storedHash.Valid ||
		subtle.ConstantTimeCompare([]byte(existingTokenHash), []byte(storedHash.String)) != 1 {
		return nil, false, ErrDeviceAlreadyEnrolled
	}

	if _, err := tx.Exec(`UPDATE devices
		SET platform=?, version=?, agents=?, catalog_enabled=?, last_seen_at=?
		WHERE id=?`,
		in.Platform, in.Version, string(agents), enabled, now, devID); err != nil {
		return nil, false, err
	}
	if err := recordDevicePresenceTx(tx, devID, now); err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	dev, err = d.GetDevice(devID)
	return dev, false, err
}

// DeviceByTokenHash 按 device_token 的 SHA-256 哈希查找持久设备；未找到返回 ErrNotFound。
func (d *DB) DeviceByTokenHash(tokenHash string) (*Device, error) {
	if tokenHash == "" {
		return nil, ErrNotFound
	}
	return scanDevice(d.QueryRow(`SELECT `+deviceColumns+` FROM devices WHERE device_token_hash=?`, tokenHash).Scan)
}

// UpdateDeviceMetadataByID 按设备 ID 刷新平台、版本、agent 列表、清单开关与最近在线时间，
// 不覆盖 name、user_id、auto_sync_own；设备不存在返回 ErrNotFound。
func (d *DB) UpdateDeviceMetadataByID(deviceID string, in DeviceUpsert) (*Device, error) {
	agents, err := json.Marshal(nonNil(in.Agents))
	if err != nil {
		return nil, err
	}
	enabled := 0
	if in.CatalogEnabled {
		enabled = 1
	}
	now := time.Now().UnixMilli()

	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	res, err := tx.Exec(`UPDATE devices
		SET platform=?, version=?, agents=?, catalog_enabled=?, last_seen_at=?
		WHERE id=?`,
		in.Platform, in.Version, string(agents), enabled, now, deviceID)
	if err != nil {
		return nil, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, ErrNotFound
	}
	if err := recordDevicePresenceTx(tx, deviceID, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.GetDevice(deviceID)
}

type unboundTranscriptRow struct {
	ID                string
	RepoID            sql.NullString
	TranscriptID      string
	SHA256            string
	Model             sql.NullString
	CWD               sql.NullString
	BlendedTokens     int64
	CostUSD           float64
	MessageCount      int
	ToolCount         int
	UserMsgCount      int
	FilesChanged      int
	LinesAdded        int
	LinesRemoved      int
	InputTokens       int64
	CachedInputTokens int64
	OutputTokens      int64
	ReasoningTokens   int64
	TotalTokens       int64
	CreatedAt         int64
	UpdatedAt         int64
	CompactionCount   int
	ActiveDays        string
	AgentTime         string
}

// BindDevice 在单个写事务内将持久设备绑定到指定用户：
//  1. 按 device_token_hash 定位设备；
//  2. 若提供 legacySessionHash，将同用户既有 session_hash 旧设备（device_key IS NULL）的在线记录、
//     分享来源、清单、安装状态、指令、草稿以及自定义名称/自动同步开关平滑合并到新设备并清理旧行；
//  3. 更新设备 user_id 与在线心跳；
//  4. 认领该设备所有未归属会话（user_id IS NULL），与目标用户同 transcript_id 冲突时按 updated_at
//     决定是否覆盖元数据并记录 BodyReplacements，同时迁移 commits 与 transcript_blobs 并删除冗余行。
func (d *DB) BindDevice(userID, deviceTokenHash, legacySessionHash string) (*BindResult, error) {
	if deviceTokenHash == "" {
		return nil, ErrNotFound
	}
	now := time.Now().UnixMilli()

	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	// 1. 查找目标持久设备
	var devID, devName string
	var devAutoSync int
	err = tx.QueryRow(`SELECT id, name, auto_sync_own FROM devices WHERE device_token_hash=?`, deviceTokenHash).
		Scan(&devID, &devName, &devAutoSync)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}

	// 2. 老客户端平滑合并
	if legacySessionHash != "" {
		var oldID, oldName string
		var oldAutoSync int
		err := tx.QueryRow(`SELECT id, name, auto_sync_own FROM devices
			WHERE user_id=? AND session_hash=? AND device_key IS NULL AND id<>?`,
			userID, legacySessionHash, devID).Scan(&oldID, &oldName, &oldAutoSync)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if err == nil {
			if _, err := tx.Exec(`UPDATE device_online_sessions SET device_id=? WHERE device_id=?`, devID, oldID); err != nil {
				return nil, err
			}
			if _, err := tx.Exec(`UPDATE share_versions SET source_device_id=? WHERE source_device_id=?`, devID, oldID); err != nil {
				return nil, err
			}
			if _, err := tx.Exec(`INSERT OR IGNORE INTO device_catalog
				(device_id, kind, item_key, name, content_sha, meta, updated_at)
				SELECT ?, kind, item_key, name, content_sha, meta, updated_at
				FROM device_catalog WHERE device_id=?`, devID, oldID); err != nil {
				return nil, err
			}
			if _, err := tx.Exec(`INSERT OR IGNORE INTO device_installs
				(device_id, share_id, version, state, agents, detail, updated_at)
				SELECT ?, share_id, version, state, agents, detail, updated_at
				FROM device_installs WHERE device_id=?`, devID, oldID); err != nil {
				return nil, err
			}
			if _, err := tx.Exec(`UPDATE jobs SET device_id=? WHERE device_id=?`, devID, oldID); err != nil {
				return nil, err
			}
			if _, err := tx.Exec(`UPDATE drafts SET device_id=? WHERE device_id=?`, devID, oldID); err != nil {
				return nil, err
			}
			if oldName != "" {
				devName = oldName
			}
			if oldAutoSync != 0 {
				devAutoSync = 1
			}
			if _, err := tx.Exec(`UPDATE devices SET name=?, auto_sync_own=? WHERE id=?`, devName, devAutoSync, devID); err != nil {
				return nil, err
			}
			if _, err := tx.Exec(`UPDATE transcripts SET device_id=? WHERE device_id=? AND user_id IS NOT NULL`, devID, oldID); err != nil {
				return nil, err
			}
			if _, err := tx.Exec(`DELETE FROM devices WHERE id=?`, oldID); err != nil {
				return nil, err
			}
		}
	}

	// 3. 更新设备绑定关系并记录心跳
	if _, err := tx.Exec(`UPDATE devices SET user_id=?, last_seen_at=? WHERE id=?`, userID, now, devID); err != nil {
		return nil, err
	}
	if err := recordDevicePresenceTx(tx, devID, now); err != nil {
		return nil, err
	}

	// 4. 将该设备未归属会话全部读入内存并关闭游标，再逐条认领或合并
	rows, err := tx.Query(`SELECT id, repo_id, transcript_id, sha256, model, cwd,
		blended_tokens, cost_usd, message_count, tool_count, user_msg_count,
		files_changed, lines_added, lines_removed, input_tokens, cached_input_tokens,
		output_tokens, reasoning_tokens, total_tokens, created_at, updated_at,
		compaction_count, active_days, agent_time
		FROM transcripts WHERE device_id=? AND user_id IS NULL`, devID)
	if err != nil {
		return nil, err
	}
	var unbound []unboundTranscriptRow
	for rows.Next() {
		var u unboundTranscriptRow
		if err := rows.Scan(
			&u.ID, &u.RepoID, &u.TranscriptID, &u.SHA256, &u.Model, &u.CWD,
			&u.BlendedTokens, &u.CostUSD, &u.MessageCount, &u.ToolCount, &u.UserMsgCount,
			&u.FilesChanged, &u.LinesAdded, &u.LinesRemoved, &u.InputTokens, &u.CachedInputTokens,
			&u.OutputTokens, &u.ReasoningTokens, &u.TotalTokens, &u.CreatedAt, &u.UpdatedAt,
			&u.CompactionCount, &u.ActiveDays, &u.AgentTime,
		); err != nil {
			rows.Close()
			return nil, err
		}
		unbound = append(unbound, u)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	res := &BindResult{}
	for _, u := range unbound {
		var existingID string
		var existingUpdatedAt int64
		err := tx.QueryRow(`SELECT id, updated_at FROM transcripts WHERE user_id=? AND transcript_id=?`,
			userID, u.TranscriptID).Scan(&existingID, &existingUpdatedAt)
		if errors.Is(err, sql.ErrNoRows) {
			if _, err := tx.Exec(`UPDATE transcripts SET user_id=? WHERE id=?`, userID, u.ID); err != nil {
				return nil, err
			}
			res.ClaimedTranscripts++
			continue
		}
		if err != nil {
			return nil, err
		}

		if u.UpdatedAt > existingUpdatedAt {
			if _, err := tx.Exec(`UPDATE transcripts SET
				repo_id=?, sha256=?, model=?, cwd=?,
				blended_tokens=?, cost_usd=?, message_count=?, tool_count=?, user_msg_count=?,
				files_changed=?, lines_added=?, lines_removed=?,
				input_tokens=?, cached_input_tokens=?, output_tokens=?, reasoning_tokens=?, total_tokens=?,
				created_at=MIN(created_at, ?), updated_at=?,
				compaction_count=?, active_days=?, agent_time=?, device_id=?
				WHERE id=?`,
				u.RepoID, u.SHA256, u.Model, u.CWD,
				u.BlendedTokens, u.CostUSD, u.MessageCount, u.ToolCount, u.UserMsgCount,
				u.FilesChanged, u.LinesAdded, u.LinesRemoved,
				u.InputTokens, u.CachedInputTokens, u.OutputTokens, u.ReasoningTokens, u.TotalTokens,
				u.CreatedAt, u.UpdatedAt,
				u.CompactionCount, u.ActiveDays, u.AgentTime, devID,
				existingID); err != nil {
				return nil, err
			}
			res.BodyReplacements = append(res.BodyReplacements, TranscriptBodyReplace{
				FromID: u.ID,
				ToID:   existingID,
			})
		}
		if _, err := tx.Exec(`UPDATE commits SET transcript_id=? WHERE transcript_id=?`, existingID, u.ID); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(`INSERT OR IGNORE INTO transcript_blobs(transcript_id, sha256)
			SELECT ?, sha256 FROM transcript_blobs WHERE transcript_id=?`, existingID, u.ID); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(`DELETE FROM transcripts WHERE id=?`, u.ID); err != nil {
			return nil, err
		}
		res.RemovedIDs = append(res.RemovedIDs, u.ID)
		res.MergedTranscripts++
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	res.Device, err = d.GetDevice(devID)
	if err != nil {
		return nil, err
	}
	return res, nil
}

// UnbindDevice 解除设备与用户的绑定关系（devices.user_id = NULL）。
// 当 requireUserID 非空时，校验设备当前绑定者必须为该用户，否则返回 ErrForbidden；
// 设备不存在返回 ErrNotFound。
func (d *DB) UnbindDevice(deviceID, requireUserID string) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var uid sql.NullString
	err = tx.QueryRow(`SELECT user_id FROM devices WHERE id=?`, deviceID).Scan(&uid)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if requireUserID != "" && uid.String != requireUserID {
		return ErrForbidden
	}
	if _, err := tx.Exec(`UPDATE devices SET user_id = NULL WHERE id = ?`, deviceID); err != nil {
		return err
	}
	return tx.Commit()
}
