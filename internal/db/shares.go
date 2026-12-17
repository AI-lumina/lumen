package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"lumen/internal/share"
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
	var userID sql.NullString
	var agents string
	err := sc(&d.ID, &userID, &d.Name, &d.Platform, &d.Version, &agents, &d.CatalogEnabled,
		&d.AutoSyncOwn, &d.LastSeenAt, &d.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	d.UserID = userID.String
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
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`INSERT INTO devices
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
	var devID string
	if err := tx.QueryRow(`SELECT id FROM devices WHERE session_hash=?`, sessionHash).Scan(&devID); err != nil {
		return nil, err
	}
	if err := recordDevicePresenceTx(tx, devID, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.DeviceBySession(sessionHash)
}

// DeviceBySession 按 token 的 sha256 找设备；这个 token 没登记过返回 ErrNotFound。
func (d *DB) DeviceBySession(sessionHash string) (*Device, error) {
	return scanDevice(d.QueryRow(`SELECT `+deviceColumns+` FROM devices WHERE session_hash=?`, sessionHash).Scan)
}

// SimilarDevice 找同用户下与给定名字、平台相同、但 token 不同的最近设备，供
// CLI 登录后提示「接管旧设备」（本机重登会在设备列表里留下一台旧登记）。没有
// 返回 ErrNotFound。
func (d *DB) SimilarDevice(userID, sessionHash, name, platform string) (*Device, error) {
	return scanDevice(d.QueryRow(`SELECT `+deviceColumns+` FROM devices
		WHERE user_id=? AND session_hash<>? AND name=? AND platform=?
		ORDER BY last_seen_at DESC LIMIT 1`, userID, sessionHash, name, platform).Scan)
}

// TakeoverDevice 把旧设备接管到新 token 名下：旧行改绑 session_hash 并刷新平台
// 与版本（保留登记时间、名字、agent 列表、清单开关与自动同步设置——agent 与
// 开关由同步循环的下一次登记刷新），然后删掉新 token 自己刚登记的行（如有），
// 避免设备列表里出现重复。名字与平台一致由调用方先验证。目标不存在或不属于
// 该用户返回 ErrNotFound。
func (d *DB) TakeoverDevice(userID, newSessionHash, oldID string, in DeviceUpsert) (*Device, error) {
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	// 先删自己的行再改绑：session_hash 唯一，顺序反了撞唯一约束。
	if _, err := tx.Exec(`DELETE FROM devices WHERE session_hash=?`, newSessionHash); err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	res, err := tx.Exec(`UPDATE devices SET session_hash=?, platform=?, version=?, last_seen_at=?
		WHERE id=? AND user_id=?`,
		newSessionHash, in.Platform, in.Version, now, oldID, userID)
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return nil, ErrNotFound
	}
	if err := recordDevicePresenceTx(tx, oldID, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.DeviceBySession(newSessionHash)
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

// TouchDevice 刷新设备的最近在线时间并续期/记录在线时段。
func (d *DB) TouchDevice(id string) error {
	return d.TouchDeviceAt(id, time.Now().UnixMilli())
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
	if len(rows) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO device_catalog
			(device_id, kind, item_key, name, content_sha, meta, updated_at)
			VALUES (?,?,?,?,?,?,?)`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, r := range rows {
			if _, err := stmt.Exec(deviceID, r.Kind, r.ItemKey, r.Name, r.ContentSHA, r.Meta, now); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// ---- S2 发布：指令、草稿、版本、可见列表 ----

// ShareCanSeeSQL 是分享资源的唯一可见性谓词（主设计 §6），作用于别名为 s 的
// shares 表，占位符是 userID。开关开启的 team 分享对全员可见；其余只有发布者
// 本人可见（含已关闭的——否则无法重新开启）。admin 看不到 private 是有意偏离。
// 新增查询不得另写条件。
const ShareCanSeeSQL = `((s.visibility = 'team' AND s.shared = 1) OR s.owner_id = ?)`

// ErrContentUnchanged 表示草稿的 content_sha 与当前版本相同，没有可发布的变化。
var ErrContentUnchanged = errors.New("share: content unchanged")

// ErrNotAllowed 表示对该对象的操作不被允许（非本人 / 非可见对象）。
var ErrNotAllowed = errors.New("share: not allowed")

// ErrCatalogMismatch 表示请求引用的清单条目与设备当前目录状态不符（条目不在
// 清单里、已被设备改名或删除）。客户端/状态类错误：Task 4 的 writeDBErr 应把
// 它映射为 409（请求引用的状态已变），不是 500。
var ErrCatalogMismatch = errors.New("share: catalog item mismatch")

// ErrDraftNotReady 表示草稿还不是 ready（设备尚未上传内容就发起发布）。
// 冲突类错误：writeDBErr 映射 409。
var ErrDraftNotReady = errors.New("share: draft not ready")

// ErrBadVisibility 表示可见性取值非法（不是 team/private）。请求体错误：
// writeDBErr 映射 400。
var ErrBadVisibility = errors.New("share: bad visibility")

// ErrNameInUse 表示要发布的草稿与发布者已有的一个分享同名、内容却不同，而草稿
// 不是冲着那个分享来的（没带 shareId）：发出去会变成那个分享的新版本、替换掉
// 正在用的内容，所以要用户确认（replace=true）才发。草稿保留，等确认后重发。
// 冲突类错误：writeDBErr 映射 409。
var ErrNameInUse = errors.New("share: name already used, replacing needs confirmation")

// DraftRow 是草稿的库行投影。
type DraftRow struct {
	ID         string
	OwnerID    string
	DeviceID   string
	ItemKey    string
	Kind       string
	Name       string
	State      string
	ContentSHA *string
	ArchiveSHA *string
	Definition *string
	Secrets    *string
	Error      string
}

// JobRow 是指令的库行投影。UserID（设备所有者，网页轮询指令状态的归属判定）
// 只有 GetJob 填充；ItemKey 与 DraftKind 只有 ListPendingJobs 填充（JOIN 草稿
// 取出，prepare 客户端要靠它们定位文件并分流打包路径），草稿已被丢弃/消费的
// 指令该两列为空串；ShareKind 同由 ListPendingJobs JOIN 分享行取出（install/
// uninstall 客户端按它分流安装路径），分享行已删的指令为空串。
type JobRow struct {
	ID        string
	DeviceID  string
	UserID    string
	Kind      string
	ShareID   string
	Version   int // install/uninstall：目标版本；S2 的 prepare 不用（wire omitempty）
	DraftID   string
	State     string
	Result    string
	ItemKey   string
	DraftKind string
	ShareKind string
}

// CreatePrepareJob 为（设备, 条目）建 prepare 指令与 pending 草稿。
// 幂等：同设备同条目已有 pending 草稿时复用（返回既有 job/draft id）。
// 校验：设备属于 owner；条目在该设备清单里（prepare 要按 item_key 定位文件）。
// 名字与内容指纹以清单行为准（网页只传 kind/deviceId/itemKey/shareId）。
// 错误映射建议（Task 4 的 writeDBErr）：设备不属于 owner → ErrNotAllowed（403）；
// 条目不在清单 → ErrCatalogMismatch（409）。
func (d *DB) CreatePrepareJob(ownerID, deviceID, shareID, kind, itemKey string) (string, string, error) {
	var devOwner sql.NullString
	err := d.QueryRow(`SELECT user_id FROM devices WHERE id = ?`, deviceID).Scan(&devOwner)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (!devOwner.Valid || devOwner.String != ownerID)) {
		return "", "", ErrNotAllowed
	}
	if err != nil {
		return "", "", err
	}
	// 进不了清单的条目（带着原因、没有内容指纹）也列在清单里，但没有可打包
	// 的内容：按「条目已不在清单里」处理。
	var catName, contentSHA string
	err = d.QueryRow(`SELECT name, content_sha FROM device_catalog
		WHERE device_id = ? AND kind = ? AND item_key = ? AND content_sha != ''`, deviceID, kind, itemKey).
		Scan(&catName, &contentSHA)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", fmt.Errorf("%w: %s", ErrCatalogMismatch, itemKey)
	}
	if err != nil {
		return "", "", err
	}
	if shareID != "" {
		var cnt int
		if err := d.QueryRow(`SELECT count(*) FROM shares
			WHERE id = ? AND owner_id = ? AND kind = ? AND name = ?`,
			shareID, ownerID, kind, catName).Scan(&cnt); err != nil {
			return "", "", err
		}
		if cnt != 1 {
			return "", "", ErrNotAllowed
		}
	}
	// 复用 pending：同设备同条目的进行中草稿（连同其指令）直接返回
	var draftID, jobID string
	err = d.QueryRow(`SELECT id FROM drafts
		WHERE device_id = ? AND kind = ? AND item_key = ? AND state = 'pending'`,
		deviceID, kind, itemKey).Scan(&draftID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		// 新建：draft + job 同事务。drafts.share_id 可空（NULL 表示新分享）；
		// jobs.share_id 是 NOT NULL（无外键），新分享的 prepare 以空串占位。
		tx, err := d.Begin()
		if err != nil {
			return "", "", err
		}
		defer tx.Rollback()
		draftID = NewID()
		now := time.Now().UnixMilli()
		if _, err := tx.Exec(`INSERT INTO drafts (id, owner_id, share_id, kind, name, device_id,
			item_key, content_sha, state, created_at, expires_at)
			VALUES (?,?,?,?,?,?,?,?, 'pending', ?, ?)`,
			draftID, ownerID, nilIfEmpty(shareID), kind, catName, deviceID, itemKey, contentSHA,
			now, now+24*3600*1000); err != nil {
			return "", "", err
		}
		jobID = NewID()
		if _, err := tx.Exec(`INSERT INTO jobs (id, device_id, user_id, kind, share_id, draft_id,
			state, created_by, created_at, expires_at)
			VALUES (?,?,?,?,?,?, 'pending', ?, ?, ?)`,
			jobID, deviceID, ownerID, "prepare", shareID, draftID, ownerID, now, now+7*24*3600*1000); err != nil {
			return "", "", err
		}
		if err := tx.Commit(); err != nil {
			return "", "", err
		}
		d.NotifyDeviceJob(deviceID)
		return jobID, draftID, nil
	case err != nil:
		return "", "", err
	}
	// 已有 pending 草稿：找它的 pending 指令；没有（已被标过期）就补一条。
	// 复用查询与插入非原子：并发 prepare 可能建出两份 pending 草稿；影响有限
	// （重复发布会走 ErrContentUnchanged），接受。
	err = d.QueryRow(`SELECT id FROM jobs WHERE draft_id = ? AND state = 'pending'`, draftID).Scan(&jobID)
	if errors.Is(err, sql.ErrNoRows) {
		jobID = NewID()
		now := time.Now().UnixMilli()
		if _, err := d.Exec(`INSERT INTO jobs (id, device_id, user_id, kind, share_id, draft_id,
			state, created_by, created_at, expires_at)
			VALUES (?,?,?,?,?,?, 'pending', ?, ?, ?)`,
			jobID, deviceID, ownerID, "prepare", shareID, draftID, ownerID,
			now, now+7*24*3600*1000); err != nil {
			return "", "", err
		}
		d.NotifyDeviceJob(deviceID)
		return jobID, draftID, nil
	}
	if err != nil {
		return "", "", err
	}
	return jobID, draftID, nil
}

// GetDraft 读一份草稿；已消费（删除）/不存在/已过期返回 ErrNotFound。
func (d *DB) GetDraft(id string) (*DraftRow, error) {
	row := d.QueryRow(`SELECT id, owner_id, device_id, item_key, kind, name, state,
		content_sha, archive_sha, definition, secrets, error
		FROM drafts WHERE id = ? AND expires_at > ?`, id, time.Now().UnixMilli())
	var r DraftRow
	var contentSHA, archiveSHA, definition, secrets sql.NullString
	err := row.Scan(&r.ID, &r.OwnerID, &r.DeviceID, &r.ItemKey, &r.Kind, &r.Name, &r.State,
		&contentSHA, &archiveSHA, &definition, &secrets, &r.Error)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	r.ContentSHA, r.ArchiveSHA, r.Definition, r.Secrets =
		ptrFromNull(contentSHA), ptrFromNull(archiveSHA), ptrFromNull(definition), ptrFromNull(secrets)
	return &r, nil
}

// SetDraftReady 设备把草稿置为 ready（内容就绪）。size 与 fileCount 不落库——
// drafts 表没有对应列（schema 冻结）；share_versions.size 在发布时从 skill
// manifest 求和得出（见 PublishDraft）。草稿不存在或已消费返回 ErrNotFound。
func (d *DB) SetDraftReady(id, contentSHA, archiveSHA, definition, secrets string, size, fileCount int64) error {
	res, err := d.Exec(`UPDATE drafts SET state='ready', content_sha=?, archive_sha=?,
		definition=?, secrets=? WHERE id=? AND state='pending'`,
		contentSHA, archiveSHA, definition, secrets, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetDraftFailed 设备打包失败：草稿标记 failed 并记录原因。
func (d *DB) SetDraftFailed(id, errMsg string) error {
	res, err := d.Exec(`UPDATE drafts SET state='failed', error=? WHERE id=? AND state='pending'`, errMsg, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteDraft 删除草稿（网页放弃）。归属校验在 API 层（先 GetDraft 比较
// OwnerID）；关联指令的 draft_id 随外键置空。
func (d *DB) DeleteDraft(id string) error {
	_, err := d.Exec(`DELETE FROM drafts WHERE id = ?`, id)
	return err
}

// GetJob 读一条指令（含 user_id：网页轮询指令状态时判归属用）。
func (d *DB) GetJob(id string) (*JobRow, error) {
	row := d.QueryRow(`SELECT id, device_id, user_id, kind, share_id, draft_id, state, result FROM jobs WHERE id = ?`, id)
	var r JobRow
	var shareID, draftID sql.NullString
	err := row.Scan(&r.ID, &r.DeviceID, &r.UserID, &r.Kind, &shareID, &draftID, &r.State, &r.Result)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	r.ShareID, r.DraftID = shareID.String, draftID.String
	return &r, nil
}

// ListPendingJobs 设备取指令：该设备全部未过期的 pending 指令（纯只读，过期行由 ExpireStale 清理）。
// item_key 经 LEFT JOIN 从草稿取出（prepare 要按它定位设备上的文件）；草稿可能
// 已被用户丢弃（draft_id 随 ON DELETE SET NULL 置空），COALESCE 把那时的 NULL
// 归一成空串——设备侧拿空 item_key 走不了 prepare，只能等指令过期。
func (d *DB) ListPendingJobs(deviceID string) ([]JobRow, error) {
	now := time.Now().UnixMilli()
	rows, err := d.Query(`SELECT j.id, j.device_id, j.kind, j.share_id, j.version, j.draft_id, j.state, j.result,
		COALESCE(d.item_key, '') AS item_key, COALESCE(d.kind, '') AS draft_kind,
		COALESCE(s.kind, '') AS share_kind
		FROM jobs j
		LEFT JOIN drafts d ON d.id = j.draft_id
		LEFT JOIN shares s ON s.id = j.share_id
		WHERE j.device_id = ? AND j.state = 'pending' AND j.expires_at >= ? ORDER BY j.created_at`, deviceID, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []JobRow{}
	for rows.Next() {
		var r JobRow
		var shareID, draftID sql.NullString
		if err := rows.Scan(&r.ID, &r.DeviceID, &r.Kind, &shareID, &r.Version, &draftID, &r.State, &r.Result, &r.ItemKey, &r.DraftKind, &r.ShareKind); err != nil {
			return nil, err
		}
		r.ShareID, r.DraftID = shareID.String, draftID.String
		out = append(out, r)
	}
	return out, rows.Err()
}

// HasPendingJob 报告设备有没有未过期的待取指令。
func (d *DB) HasPendingJob(deviceID string) (bool, error) {
	var one int
	err := d.QueryRow(`SELECT 1 FROM jobs WHERE device_id = ? AND state = 'pending' AND expires_at >= ? LIMIT 1`,
		deviceID, time.Now().UnixMilli()).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// SetJobResult 记录指令结果：share.JobStatuses（§7.5，状态白名单唯一来源）里
// 只有 failed 落 failed 终态，其余合法状态都落 done；白名单外的值不该到达
// 这里（API 层已拦），万一到达防御性也落 failed——未知结果不能记成成功。
// S3 若再加状态，本函数无需改动。重复回报无副作用（只接受 pending 的更新）。
func (d *DB) SetJobResult(id, status, detail string) error {
	state := "done"
	if status == "failed" || !share.ValidJobStatus(status) {
		state = "failed"
	}
	res, err := json.Marshal(share.JobResult{Status: status, Detail: detail})
	if err != nil {
		return err
	}
	_, err = d.Exec(`UPDATE jobs SET state=?, result=?, done_at=? WHERE id=? AND state='pending'`,
		state, string(res), time.Now().UnixMilli(), id)
	return err
}

// ExpireStale 过期清扫：pending 超过 7 天的指令标 expired，过期的草稿删除。
func (d *DB) ExpireStale(now int64) error {
	if _, err := d.Exec(`UPDATE jobs SET state='expired' WHERE state='pending' AND expires_at < ?`, now); err != nil {
		return err
	}
	_, err := d.Exec(`DELETE FROM drafts WHERE state IN ('pending','failed') AND expires_at < ?`, now)
	return err
}

// ShareRow 是分享列表行。字段与 JSON 标签的唯一事实源在 internal/share
// （CLI 与前端共用）；这里以别名引用，既有代码零改动。
type ShareRow = share.ShareRow

// ListSharesForUser 按 ShareCanSeeSQL 返回我可见的分享（主设计 §6 唯一谓词）。
func (d *DB) ListSharesForUser(userID string) ([]ShareRow, error) {
	return d.listShares(userID, "")
}

// GetShareRow 按 id 读一行（经谓词校验可见性）。
func (d *DB) GetShareRow(userID, id string) (*ShareRow, error) {
	rows, err := d.listShares(userID, id)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, ErrNotFound
	}
	return &rows[0], nil
}

func (d *DB) listShares(userID, id string) ([]ShareRow, error) {
	// 当前版本的内容指纹经 LEFT JOIN 取出：版本行与分享行同事务写入，正常不会
	// 缺；万一缺了按空串处理（网页显示成「可以发新版本」），不让整页列表失败。
	q := `SELECT s.id, s.kind, s.name, s.owner_id, u.username, s.visibility, s.shared,
		s.current_version, COALESCE(v.content_sha, ''), s.created_at, s.updated_at
		FROM shares s JOIN users u ON u.id = s.owner_id
		LEFT JOIN share_versions v ON v.share_id = s.id AND v.version = s.current_version
		WHERE (` + ShareCanSeeSQL + `)`
	args := []any{userID}
	if id != "" {
		q += ` AND s.id = ?`
		args = append(args, id)
	}
	q += ` ORDER BY s.updated_at DESC`
	rows, err := d.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ShareRow{}
	for rows.Next() {
		var r ShareRow
		if err := rows.Scan(&r.ID, &r.Kind, &r.Name, &r.OwnerID, &r.OwnerUsername,
			&r.Visibility, &r.Shared, &r.CurrentVersion, &r.ContentSHA, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ShareVersionRow 是版本历史的一行。
type ShareVersionRow struct {
	Version    int    `json:"version"`
	ContentSHA string `json:"contentSha"`
	Size       int64  `json:"size"`
	CreatedAt  int64  `json:"createdAt"`
}

// ShareVersions 返回版本历史（新在前）与当前版本的定义、密钥清单。调用方
// （api.handleShareDetail）先用 GetShareRow 过可见性，这里不再校验。
func (d *DB) ShareVersions(shareID string) ([]ShareVersionRow, string, string, error) {
	rows, err := d.Query(`SELECT version, content_sha, size, created_at FROM share_versions
		WHERE share_id = ? ORDER BY version DESC`, shareID)
	if err != nil {
		return nil, "", "", err
	}
	defer rows.Close()
	var versions []ShareVersionRow
	for rows.Next() {
		var v ShareVersionRow
		if err := rows.Scan(&v.Version, &v.ContentSHA, &v.Size, &v.CreatedAt); err != nil {
			return nil, "", "", err
		}
		versions = append(versions, v)
	}
	if err := rows.Err(); err != nil {
		return nil, "", "", err
	}
	var definition, secrets string
	if len(versions) > 0 {
		err = d.QueryRow(`SELECT definition, secrets FROM share_versions WHERE share_id = ? AND version = ?`,
			shareID, versions[0].Version).Scan(&definition, &secrets)
		if err != nil {
			return nil, "", "", err
		}
	}
	return versions, definition, secrets, nil
}

// SetShareFlag 更新共享开关与可见性。权限：发布者；或 admin 对 team 分享
// （主设计 §8）。可见性改动只有发布者能做——admin 的偏离只覆盖"对 team
// 分享开关"，不覆盖改写别人的可见性（§6）。两个更新同事务：只改了一半的
// 状态（开关改了、可见性被拒）不是合法终态。
func (d *DB) SetShareFlag(shareID, callerID string, isAdmin bool, shared *bool, visibility *string) error {
	var ownerID, visibilityNow string
	err := d.QueryRow(`SELECT owner_id, visibility FROM shares WHERE id = ?`, shareID).
		Scan(&ownerID, &visibilityNow)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if ownerID != callerID && !(isAdmin && visibilityNow == "team") {
		return ErrNotAllowed
	}
	if visibility != nil && ownerID != callerID {
		return ErrNotAllowed
	}
	if shared == nil && visibility == nil {
		return nil
	}
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	if shared != nil {
		if _, err := tx.Exec(`UPDATE shares SET shared = ?, updated_at = ? WHERE id = ?`,
			boolToInt(*shared), now, shareID); err != nil {
			return err
		}
	}
	if visibility != nil {
		if _, err := tx.Exec(`UPDATE shares SET visibility = ?, updated_at = ? WHERE id = ?`,
			*visibility, now, shareID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// PublishDraft 把 ready 草稿发布为分享的新版本（事务）。
// 校验：草稿 ready；设备清单条目与草稿同名（§7.4，设备把条目改名或删除后
// 旧草稿拒绝发布）；已有分享且 content_sha 相同 → ErrContentUnchanged。
// replace 是用户对「同名替换」的确认：草稿不带 shareId（点的是「开启分享」）
// 而发布者已有同名、内容不同的分享时，没确认就返回 ErrNameInUse——发布等于
// 把那份替换成新版本。带着 shareId 的草稿本来就是「发布新版本」，不需要确认。
// 草稿归属（owner）由 API 层在发布前经 GetDraft 校验，本层以 draftID 为准。
// 两条出路都消费草稿：发布成功删除；内容没变（无可发布之物）也删除，否则
// 一份永远发不出去的 ready 草稿会卡住发布动作直到过期。ErrNameInUse 不消费。
// 错误映射建议（Task 4 的 writeDBErr）：ErrDraftNotReady → 409（发布先于设备
// 上传，状态冲突）；ErrCatalogMismatch → 409（设备端改名/删除）；ErrNameInUse
// → 409（等用户确认）；ErrBadVisibility → 400（请求体取值非法）。
func (d *DB) PublishDraft(draftID, visibility string, now int64, replace bool) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var ownerID, deviceID, itemKey, kind, name, state string
	var contentSHA, archiveSHA, definition, secrets, draftShare sql.NullString
	err = tx.QueryRow(`SELECT owner_id, device_id, item_key, kind, name, state,
		content_sha, archive_sha, definition, secrets, share_id
		FROM drafts WHERE id = ?`, draftID).
		Scan(&ownerID, &deviceID, &itemKey, &kind, &name, &state,
			&contentSHA, &archiveSHA, &definition, &secrets, &draftShare)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if state != "ready" || !contentSHA.Valid || !definition.Valid {
		return fmt.Errorf("%w: %s", ErrDraftNotReady, draftID)
	}
	if visibility != "team" && visibility != "private" {
		return fmt.Errorf("%w: %q", ErrBadVisibility, visibility)
	}
	// 名字一致性：设备清单条目必须与草稿同名（§7.4）
	var catName string
	err = tx.QueryRow(`SELECT name FROM device_catalog
		WHERE device_id = ? AND kind = ? AND item_key = ?`, deviceID, kind, itemKey).Scan(&catName)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: device item %s no longer in catalog", ErrCatalogMismatch, itemKey)
	}
	if err != nil {
		return err
	}
	if catName != name {
		return fmt.Errorf("%w: device item renamed to %q, expected %q", ErrCatalogMismatch, catName, name)
	}

	// 找现有分享（同 owner+kind+name）与当前版本的内容指纹
	var shareID string
	var currentVersion int
	err = tx.QueryRow(`SELECT id, current_version FROM shares WHERE owner_id = ? AND kind = ? AND name = ?`,
		ownerID, kind, name).Scan(&shareID, &currentVersion)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		shareID = NewID()
		if _, err := tx.Exec(`INSERT INTO shares (id, kind, owner_id, name, visibility, shared,
			current_version, created_at, updated_at) VALUES (?,?,?,?,?,1,0,?,?)`,
			shareID, kind, ownerID, name, visibility, now, now); err != nil {
			return err
		}
		currentVersion = 0
	case err != nil:
		return err
	default:
		var lastSHA string
		err := tx.QueryRow(`SELECT content_sha FROM share_versions WHERE share_id = ? AND version = ?`,
			shareID, currentVersion).Scan(&lastSHA)
		if err != nil {
			return err
		}
		if lastSHA == contentSHA.String {
			// 内容没变：没有新版本可发布，草稿一并消费
			if _, err := tx.Exec(`DELETE FROM drafts WHERE id = ?`, draftID); err != nil {
				return err
			}
			if err := tx.Commit(); err != nil {
				return err
			}
			return ErrContentUnchanged
		}
		// 同名替换要确认：草稿不是冲着这个分享来的（没带 shareId），内容
		// 又不同——发出去就是把这个分享换成另一份内容。
		if !replace && !draftShare.Valid {
			return ErrNameInUse
		}
	}

	// share_versions 的 archive_sha：skill 从草稿带过来（blobs 主键）。kind 只
	// 会是 skill（MCP 分享已移除，迁移 0014 清库）。
	var archive any
	if kind == share.KindSkill && archiveSHA.Valid {
		archive = archiveSHA.String
	}
	// size：skill 从 manifest 的文件尺寸求和（drafts 没有 size 列，schema 冻结）。
	var size int64
	if kind == share.KindSkill {
		var m share.SkillManifest
		if err := json.Unmarshal([]byte(definition.String), &m); err != nil {
			return fmt.Errorf("share: draft %s definition is not a skill manifest: %w", draftID, err)
		}
		size = m.TotalSize()
	}
	if _, err := tx.Exec(`INSERT INTO share_versions (share_id, version, content_sha, archive_sha,
		definition, secrets, size, source_device_id, created_at)
		SELECT ?, ?, ?, ?, ?, ?, ?, device_id, ? FROM drafts WHERE id = ?`,
		shareID, currentVersion+1, contentSHA.String, archive, definition.String, secrets.String,
		size, now, draftID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE shares SET current_version = ?, updated_at = ? WHERE id = ?`,
		currentVersion+1, now, shareID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM drafts WHERE id = ?`, draftID); err != nil {
		return err
	}
	return tx.Commit()
}

// ListCatalogMerged 列出用户所有设备的清单行，供跨设备归并（资源库「我的」tab
// 的数据源）。F9：catalog_enabled = 0 的设备不出现——它不再上传，库里留的是
// 上次的快照。返回顺序由本查询的 ORDER BY 决定，api.handleShareCatalog 的
// 归并顺序与展示顺序依赖这个契约；G6：排序含 item_key 决胜（确定性）。
func (d *DB) ListCatalogMerged(userID string) ([]CatalogEntry, error) {
	rows, err := d.Query(`SELECT c.device_id, c.kind, c.item_key, c.name, c.content_sha, c.meta, c.updated_at
		FROM device_catalog c JOIN devices d ON d.id = c.device_id
		WHERE d.user_id = ? AND d.catalog_enabled = 1
		ORDER BY c.kind, c.name, c.content_sha, c.device_id, c.item_key`, userID)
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

// DraftListRow 是草稿确认卡的行（GET /api/shares/drafts）。secrets/definition
// 是打包时的原文（JSON 串）；确认卡本里程碑展示名字、来源设备、状态、密钥槽
// 名与放弃/发布入口，definition 的完整预览渲染在 S3。
type DraftListRow struct {
	ID       string `json:"id"`
	ShareID  string `json:"shareId"`
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	DeviceID string `json:"deviceId"`
	State    string `json:"state"`
	// ContentSHA 扫描以保持列序一致；值由 share_versions 承载，草稿卡不展示。
	ContentSHA string `json:"-"`
	Definition string `json:"definition,omitempty"`
	Secrets    string `json:"secrets,omitempty"`
	Error      string `json:"error,omitempty"`
}

// ListDraftsForUser 当前用户全部未过期草稿（新在前）。已过期的草稿对
// GetDraft 已不可见，列表同样过滤，两边口径一致。
func (d *DB) ListDraftsForUser(userID string) ([]DraftListRow, error) {
	rows, err := d.Query(`SELECT id, share_id, kind, name, device_id, state, content_sha,
		definition, secrets, error
		FROM drafts WHERE owner_id = ? AND expires_at > ? ORDER BY created_at DESC`,
		userID, time.Now().UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DraftListRow{}
	for rows.Next() {
		var r DraftListRow
		var shareID, contentSHA, definition, secrets, errText sql.NullString
		if err := rows.Scan(&r.ID, &shareID, &r.Kind, &r.Name, &r.DeviceID, &r.State,
			&contentSHA, &definition, &secrets, &errText); err != nil {
			return nil, err
		}
		r.ShareID = shareID.String
		r.ContentSHA = contentSHA.String
		r.Definition = definition.String
		r.Secrets = secrets.String
		r.Error = errText.String
		out = append(out, r)
	}
	return out, rows.Err()
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func ptrFromNull(n sql.NullString) *string {
	if !n.Valid {
		return nil
	}
	return &n.String
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
