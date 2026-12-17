// 安装侧的 db 面（主设计 §6、§7.5、§7.6、E10）：安装/卸载指令、版本详情读取、
// 设备安装状态上报、已装分享的可见性派生。
package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"lumen/internal/share"
)

// ErrBadRequest 表示请求本身不成立（目前只有"对没有已发布版本的分享建安装
// 指令"一种）。Task 6 的 writeDBErr 会把它映射为 400。
var ErrBadRequest = errors.New("db: bad request")

// InstallStatusRow 是"我的某台设备上某条分享的安装状态"（GET /api/shares 的
// 行附属与网页徽标的数据源）。
type InstallStatusRow struct {
	ShareID    string `json:"shareId"`
	DeviceID   string `json:"deviceId"`
	DeviceName string `json:"deviceName"`
	Version    int    `json:"version"`
	State      string `json:"state"`
	Agents     string `json:"-"` // JSON 数组原文；徽标聚合在服务端用，不透传前端
}

// CreateInstallJob 为（设备, 分享）建 install 指令。分享必须对 owner 可见
// （经 listShares → ShareCanSeeSQL 单谓词，不另写条件）；幂等：已有 pending
// install 指令时复用。设备不存在、设备不属于 owner、分享不可见一律
// ErrNotFound（404 语义，不泄露存在性）；分享还没有已发布版本 → ErrBadRequest。
// kind 是 URL 里的分享类型段：与分享行的 kind 不一致按不存在处理（404，
// 不给猜类型留口子）。
func (d *DB) CreateInstallJob(ownerID, deviceID, shareID, kind string) (string, int, error) {
	var devOwner sql.NullString
	err := d.QueryRow(`SELECT user_id FROM devices WHERE id = ?`, deviceID).Scan(&devOwner)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, ErrNotFound
	}
	if err != nil {
		return "", 0, err
	}
	if !devOwner.Valid || devOwner.String != ownerID {
		return "", 0, ErrNotFound // 别人的或未绑定的设备：不泄露存在性
	}
	// 可见性走唯一谓词（铁律）：owner 视角看得到才允许装
	rows, err := d.listShares(ownerID, shareID)
	if err != nil {
		return "", 0, err
	}
	if len(rows) == 0 || rows[0].Kind != kind {
		return "", 0, ErrNotFound
	}
	version := rows[0].CurrentVersion
	if version < 1 {
		return "", 0, fmt.Errorf("%w: 分享还没有已发布的版本", ErrBadRequest)
	}
	return d.createInstallJobRow(deviceID, ownerID, shareID, "install", version, "")
}

// CreateUninstallJob 为（设备, 分享）建 uninstall 指令。不校验可见性（§6：
// 撤回之后也要能卸载），但分享行必须存在。reason 是 "user"。
// kind 的用途同 CreateInstallJob：不一致按不存在（卸载不受可见性限制，
// 但类型还是要对得上）。
func (d *DB) CreateUninstallJob(ownerID, deviceID, shareID, kind string) (string, error) {
	var devOwner sql.NullString
	err := d.QueryRow(`SELECT user_id FROM devices WHERE id = ?`, deviceID).Scan(&devOwner)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if !devOwner.Valid || devOwner.String != ownerID {
		return "", ErrNotFound
	}
	var version int
	var shareKind string
	err = d.QueryRow(`SELECT current_version, kind FROM shares WHERE id = ?`, shareID).
		Scan(&version, &shareKind)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && shareKind != kind) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	id, _, err := d.createInstallJobRow(deviceID, ownerID, shareID, "uninstall", version, "user")
	return id, err
}

// createInstallJobRow 是两类指令的共同落盘：同设备同分享同 kind 的 pending
// 指令直接复用（指令可重放，§7.5）。
func (d *DB) createInstallJobRow(deviceID, ownerID, shareID, kind string, version int, reason string) (string, int, error) {
	var existing string
	err := d.QueryRow(`SELECT id FROM jobs
		WHERE device_id = ? AND share_id = ? AND kind = ? AND state = 'pending'`,
		deviceID, shareID, kind).Scan(&existing)
	if err == nil {
		return existing, version, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", 0, err
	}
	id := NewID()
	now := time.Now().UnixMilli()
	if _, err := d.Exec(`INSERT INTO jobs (id, device_id, user_id, kind, share_id, version,
		reason, state, created_by, created_at, expires_at)
		VALUES (?,?,?,?,?,?,?, 'pending', ?, ?, ?)`,
		id, deviceID, ownerID, kind, shareID, version, reason, ownerID, now, now+7*24*3600*1000); err != nil {
		return "", 0, err
	}
	d.NotifyDeviceJob(deviceID)
	return id, version, nil
}

// ShareVersionDetail 是一个版本的全部内容（设备装的时候用）。分享流只有
// skill（Kind/Definition/Secrets 字段保留是为兼容历史行与 wire 形态）。
type ShareVersionDetail struct {
	Kind       string
	Name       string
	Version    int
	ContentSHA string
	ArchiveSHA string // skill 的包指纹
	Definition string
	Secrets    string // JSON 数组原文
	Size       int64
}

// GetShareVersionDetail 读一个版本的完整内容。可见性由调用方（api 层先用
// GetShareRow 过谓词）负责，这里只按主键取。
func (d *DB) GetShareVersionDetail(shareID string, version int) (*ShareVersionDetail, error) {
	var r ShareVersionDetail
	var archive sql.NullString
	err := d.QueryRow(`SELECT s.kind, s.name, v.version, v.content_sha, v.archive_sha,
		v.definition, v.secrets, v.size
		FROM share_versions v JOIN shares s ON s.id = v.share_id
		WHERE v.share_id = ? AND v.version = ?`, shareID, version).
		Scan(&r.Kind, &r.Name, &r.Version, &r.ContentSHA, &archive,
			&r.Definition, &r.Secrets, &r.Size)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	r.ArchiveSHA = archive.String
	return &r, nil
}

// ReplaceDeviceInstalls 整体替换一台设备的安装状态上报（§8：PUT 全量替换）。
// 未知 share_id 的行静默丢弃（E10 + 迁移注释锚点：分享被删而设备未卸载时，
// 上报不得给它建行）；state 的合法性由 api 层校验 + 表 CHECK 兜底。
func (d *DB) ReplaceDeviceInstalls(deviceID string, rows []share.InstallReport) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM device_installs WHERE device_id = ?`, deviceID); err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	if len(rows) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO device_installs
			(device_id, share_id, version, state, agents, detail, updated_at)
			SELECT ?, ?, ?, ?, ?, ?, ?
			WHERE EXISTS (SELECT 1 FROM shares WHERE id = ?)`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, r := range rows {
			agents, err := canonicalJSONString(r.Agents)
			if err != nil {
				return err
			}
			if _, err := stmt.Exec(deviceID, r.ShareID, r.Version, r.State, agents, r.Detail, now, r.ShareID); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// canonicalJSONString 把 agent 列表编码成稳定 JSON（nil → []，复用 nonNil）。
func canonicalJSONString(agents []string) (string, error) {
	b, err := json.Marshal(nonNil(agents))
	return string(b), err
}

// ListInstallStatuses 返回 user 全部设备的安装状态，按 share_id 分组。
// GET /api/shares 的行徽标数据源（§9）。
func (d *DB) ListInstallStatuses(userID string) (map[string][]InstallStatusRow, error) {
	rows, err := d.Query(`SELECT di.share_id, di.device_id, dv.name, di.version, di.state, di.agents
		FROM device_installs di JOIN devices dv ON dv.id = di.device_id
		WHERE dv.user_id = ?
		ORDER BY di.share_id, dv.name`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]InstallStatusRow{}
	for rows.Next() {
		var r InstallStatusRow
		if err := rows.Scan(&r.ShareID, &r.DeviceID, &r.DeviceName, &r.Version, &r.State, &r.Agents); err != nil {
			return nil, err
		}
		out[r.ShareID] = append(out[r.ShareID], r)
	}
	return out, rows.Err()
}

// ListRevokedForDevice 返回该设备已装、但已对其所有者不可见的分享 id
// （§7.5 jobs 响应的 revoked 部分）。不可见的判定复用唯一谓词取反——
// 这里不出现第二份可见性条件。ShareCanSeeSQL 只有一个占位符（ownerID），
// 在谓词文本末尾；args 依次是 deviceID（WHERE 的 ?）、ownerID（谓词的 ?）。
func (d *DB) ListRevokedForDevice(deviceID, ownerID string) ([]string, error) {
	rows, err := d.Query(`SELECT di.share_id FROM device_installs di
		JOIN shares s ON s.id = di.share_id
		WHERE di.device_id = ? AND NOT (`+ShareCanSeeSQL+`)`, deviceID, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
