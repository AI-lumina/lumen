package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// devices 与 device_catalog 的读写（设计文档 2026-11-27-lumen-share-design.md §5）。
// 分享、版本、草稿、指令的查询在后面的里程碑里加。

// Device 是 devices 表的读模型。UserID 只在服务端内部用，不序列化。
type Device struct {
	ID             string   `json:"id"`
	UserID         string   `json:"-"`
	Name           string   `json:"name"`
	Platform       string   `json:"platform"`
	Version        string   `json:"version"`
	Agents         []string `json:"agents"`
	CatalogEnabled bool     `json:"catalogEnabled"`
	AutoSyncOwn    bool     `json:"autoSyncOwn"`
	LastSeenAt     int64    `json:"lastSeenAt"`
	CreatedAt      int64    `json:"createdAt"`
}

// DeviceUpsert 是登记设备时客户端报上来的字段。
type DeviceUpsert struct {
	Name           string
	Platform       string
	Version        string
	Agents         []string
	CatalogEnabled bool
}

// CatalogRow 是设备清单里的一行；Meta 是客户端给的 JSON，原样保存。
type CatalogRow struct {
	Kind       string
	ItemKey    string
	Name       string
	ContentSHA string
	Meta       string
}

// CatalogEntry 是带设备信息的清单行。
type CatalogEntry struct {
	DeviceID   string
	Kind       string
	ItemKey    string
	Name       string
	ContentSHA string
	Meta       string
	UpdatedAt  int64
}

const deviceColumns = `id, user_id, name, platform, version, agents, catalog_enabled,
	auto_sync_own, last_seen_at, created_at`

func scanDevice(sc func(...any) error) (*Device, error) {
	var d Device
	var agents string
	err := sc(&d.ID, &d.UserID, &d.Name, &d.Platform, &d.Version, &agents, &d.CatalogEnabled,
		&d.AutoSyncOwn, &d.LastSeenAt, &d.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	d.Agents = []string{}
	if err := json.Unmarshal([]byte(agents), &d.Agents); err != nil {
		return nil, err
	}
	return &d, nil
}

// UpsertDevice 登记或更新设备：一个 token（session_hash）只有一行。再次登记时
// 刷新平台、版本、agent 列表与清单上报开关；名字只在首登记写入，之后不随登记
// 变化——改名是用户的显式动作，登记不得覆盖，客户端主机名变化想改名走网页；
// 所有者与自动同步开关不动。
func (d *DB) UpsertDevice(userID, sessionHash string, in DeviceUpsert) (*Device, error) {
	agents, err := json.Marshal(nonNil(in.Agents))
	if err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	enabled := 0
	if in.CatalogEnabled {
		enabled = 1
	}
	_, err = d.Exec(`INSERT INTO devices
		(id, user_id, session_hash, name, platform, version, agents, catalog_enabled,
		 auto_sync_own, last_seen_at, created_at)
		VALUES (?,?,?,?,?,?,?,?,0,?,?)
		ON CONFLICT(session_hash) DO UPDATE SET
			platform=excluded.platform, version=excluded.version,
			agents=excluded.agents, catalog_enabled=excluded.catalog_enabled,
			last_seen_at=excluded.last_seen_at`,
		NewID(), userID, sessionHash, in.Name, in.Platform, in.Version, string(agents), enabled, now, now)
	if err != nil {
		return nil, err
	}
	return d.DeviceBySession(sessionHash)
}

// DeviceBySession 按 token 的 sha256 找设备；这个 token 没登记过返回 ErrNotFound。
func (d *DB) DeviceBySession(sessionHash string) (*Device, error) {
	return scanDevice(d.QueryRow(`SELECT `+deviceColumns+` FROM devices WHERE session_hash=?`, sessionHash).Scan)
}

// GetDevice 按 ID 取设备。
func (d *DB) GetDevice(id string) (*Device, error) {
	return scanDevice(d.QueryRow(`SELECT `+deviceColumns+` FROM devices WHERE id=?`, id).Scan)
}

// ListDevices 列出用户的所有设备，最近在线的在前。
func (d *DB) ListDevices(userID string) ([]Device, error) {
	rows, err := d.Query(`SELECT `+deviceColumns+` FROM devices WHERE user_id=?
		ORDER BY last_seen_at DESC, created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Device{}
	for rows.Next() {
		dev, err := scanDevice(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, *dev)
	}
	return out, rows.Err()
}

// UpdateDevice 改名字或自动同步开关；传 nil 的字段不动。两个字段各发一条
// UPDATE：合成一条整行 UPDATE 会让并发的改名与切开关互相丢列；每条检查
// RowsAffected，设备在 GetDevice 之后被删时返回 ErrNotFound 而不是静默成功
// 返回幽灵设备。两个字段都是 nil 时只走 GetDevice（它本身就翻译 ErrNotFound）。
func (d *DB) UpdateDevice(id string, name *string, autoSyncOwn *bool) (*Device, error) {
	dev, err := d.GetDevice(id)
	if err != nil {
		return nil, err
	}
	if name != nil {
		res, err := d.Exec(`UPDATE devices SET name=? WHERE id=?`, *name, id)
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil, ErrNotFound
		}
		dev.Name = *name
	}
	if autoSyncOwn != nil {
		sync := 0
		if *autoSyncOwn {
			sync = 1
		}
		res, err := d.Exec(`UPDATE devices SET auto_sync_own=? WHERE id=?`, sync, id)
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil, ErrNotFound
		}
		dev.AutoSyncOwn = *autoSyncOwn
	}
	return dev, nil
}

// DeleteDevice 删除设备；清单、安装状态与指令随外键级联删除。
func (d *DB) DeleteDevice(id string) error {
	res, err := d.Exec(`DELETE FROM devices WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// TouchDevice 刷新设备的最近在线时间。
func (d *DB) TouchDevice(id string) error {
	_, err := d.Exec(`UPDATE devices SET last_seen_at=? WHERE id=?`, time.Now().UnixMilli(), id)
	return err
}

// ReplaceCatalog 整体替换设备的清单：先删后插，同一个事务。
// meta 的 JSON 合法性与字段非空校验是 API 层（S2）的职责，DB 层原样保存。
func (d *DB) ReplaceCatalog(deviceID string, rows []CatalogRow) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM device_catalog WHERE device_id=?`, deviceID); err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	for _, r := range rows {
		if _, err := tx.Exec(`INSERT INTO device_catalog
			(device_id, kind, item_key, name, content_sha, meta, updated_at)
			VALUES (?,?,?,?,?,?,?)`,
			deviceID, r.Kind, r.ItemKey, r.Name, r.ContentSHA, r.Meta, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ListCatalogForUser 列出用户所有设备的清单行，供跨设备归并。返回顺序由本查询
// 的 ORDER BY 决定；api.handleShareCatalog 的归并顺序与展示顺序依赖这个契约。
func (d *DB) ListCatalogForUser(userID string) ([]CatalogEntry, error) {
	rows, err := d.Query(`SELECT c.device_id, c.kind, c.item_key, c.name, c.content_sha, c.meta, c.updated_at
		FROM device_catalog c JOIN devices d ON d.id = c.device_id
		WHERE d.user_id=?
		ORDER BY c.kind, c.name, c.content_sha, c.device_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CatalogEntry{}
	for rows.Next() {
		var e CatalogEntry
		if err := rows.Scan(&e.DeviceID, &e.Kind, &e.ItemKey, &e.Name, &e.ContentSHA, &e.Meta, &e.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
