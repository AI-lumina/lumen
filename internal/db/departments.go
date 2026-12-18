package db

import (
	"database/sql"
	"errors"
	"sort"
	"strings"
	"time"

	"lumen/internal/task"
)

const (
	// MaxDepartmentDepth 限制部门树最大层级，防异常过深递归与界面展示失控。
	MaxDepartmentDepth = 16
	// UnassignedDepartmentSentinel 查询参数里表示「未分配部门」的保留标识。
	UnassignedDepartmentSentinel = "__unassigned__"
)

var (
	ErrDeptNotFound    = errors.New("department_not_found")
	ErrDeptNameExists  = errors.New("department_name_exists")
	ErrDeptHasChildren = errors.New("department_has_children")
	ErrDeptCycle       = errors.New("department_cycle")
	ErrDeptTooDeep     = errors.New("department_too_deep")
	ErrDeptBadName     = errors.New("department_bad_name")
)

// Department 是 departments 表的基础行模型。
type Department struct {
	ID        string  `json:"id"`
	ParentID  *string `json:"parentId"`
	Name      string  `json:"name"`
	SortOrder int     `json:"sortOrder"`
	CreatedAt int64   `json:"createdAt"`
	UpdatedAt int64   `json:"updatedAt"`
}

// DepartmentNode 是带全路径、直属/含子部门汇总计数与负责人的部门节点读模型。
type DepartmentNode struct {
	ID                   string         `json:"id"`
	ParentID             *string        `json:"parentId"`
	Name                 string         `json:"name"`
	Path                 string         `json:"path"`
	Depth                int            `json:"depth"`
	SortOrder            int            `json:"sortOrder"`
	DirectUsers          int            `json:"directUsers"`
	TotalUsers           int            `json:"totalUsers"`
	DirectUnboundDevices int            `json:"directUnboundDevices"`
	TotalUnboundDevices  int            `json:"totalUnboundDevices"`
	Managers             []task.UserRef `json:"managers"`
	CreatedAt            int64          `json:"createdAt"`
	UpdatedAt            int64          `json:"updatedAt"`
}

func normalizeDeptName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" || len([]rune(name)) > 64 {
		return "", ErrDeptBadName
	}
	if strings.ContainsAny(name, "/\\\r\n\t") {
		return "", ErrDeptBadName
	}
	return name, nil
}

func isUniqueConstraintErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique constraint") || strings.Contains(msg, "constraint failed: unique")
}

// GetDepartment 按 id 查单个部门，不存在返回 ErrDeptNotFound。
func (d *DB) GetDepartment(id string) (*Department, error) {
	var dep Department
	var parent sql.NullString
	err := d.QueryRow(`SELECT id, parent_id, name, sort_order, created_at, updated_at
		FROM departments WHERE id = ?`, id).Scan(
		&dep.ID, &parent, &dep.Name, &dep.SortOrder, &dep.CreatedAt, &dep.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrDeptNotFound
	}
	if err != nil {
		return nil, err
	}
	if parent.Valid && parent.String != "" {
		v := parent.String
		dep.ParentID = &v
	}
	return &dep, nil
}

// departmentDepthTx 计算一个部门（若 parentID 为 nil 则为 0）的深度（根部门 = 1）。
func departmentDepthTx(q interface {
	QueryRow(string, ...any) *sql.Row
}, deptID string) (int, error) {
	var depth int
	err := q.QueryRow(`WITH RECURSIVE anc(id, parent_id, d) AS (
		SELECT id, parent_id, 1 FROM departments WHERE id = ?
		UNION ALL
		SELECT p.id, p.parent_id, a.d + 1
		FROM departments p JOIN anc a ON p.id = a.parent_id
		WHERE a.d < 32
	) SELECT COALESCE(MAX(d), 0) FROM anc`, deptID).Scan(&depth)
	return depth, err
}

// subtreeMaxRelativeDepthTx 计算 deptID 子树相对自身的高度（叶子 = 0，有一层子部门 = 1）。
func subtreeMaxRelativeDepthTx(q interface {
	QueryRow(string, ...any) *sql.Row
}, deptID string) (int, error) {
	var h int
	err := q.QueryRow(`WITH RECURSIVE sub(id, h) AS (
		SELECT id, 0 FROM departments WHERE id = ?
		UNION ALL
		SELECT c.id, s.h + 1
		FROM departments c JOIN sub s ON c.parent_id = s.id
		WHERE s.h < 32
	) SELECT COALESCE(MAX(h), 0) FROM sub`, deptID).Scan(&h)
	return h, err
}

// CreateDepartment 创建一个部门（parentID 为 nil 或空串时创建根部门）。
func (d *DB) CreateDepartment(parentID *string, name string, sortOrder int) (*Department, error) {
	cleanName, err := normalizeDeptName(name)
	if err != nil {
		return nil, err
	}
	var parent *string
	if parentID != nil && strings.TrimSpace(*parentID) != "" {
		v := strings.TrimSpace(*parentID)
		parent = &v
	}
	if parent != nil {
		depth, err := departmentDepthTx(d, *parent)
		if err != nil {
			return nil, err
		}
		if depth == 0 {
			return nil, ErrDeptNotFound
		}
		if depth+1 > MaxDepartmentDepth {
			return nil, ErrDeptTooDeep
		}
	}
	now := time.Now().UnixMilli()
	dep := &Department{
		ID:        NewID(),
		ParentID:  parent,
		Name:      cleanName,
		SortOrder: sortOrder,
		CreatedAt: now,
		UpdatedAt: now,
	}
	var parentVal any
	if parent != nil {
		parentVal = *parent
	}
	_, err = d.Exec(`INSERT INTO departments (id, parent_id, name, sort_order, created_at, updated_at)
		VALUES (?,?,?,?,?,?)`,
		dep.ID, parentVal, dep.Name, dep.SortOrder, dep.CreatedAt, dep.UpdatedAt,
	)
	if err != nil {
		if isUniqueConstraintErr(err) {
			return nil, ErrDeptNameExists
		}
		return nil, err
	}
	return dep, nil
}

// BatchCreateDepartmentPaths 按「技术中心/支付部/结算组」形式批量幂等建树，返回新建数量与完整最新树。
func (d *DB) BatchCreateDepartmentPaths(paths []string) (int, []DepartmentNode, error) {
	tx, err := d.Begin()
	if err != nil {
		return 0, nil, err
	}
	defer tx.Rollback()

	now := time.Now().UnixMilli()
	created := 0
	for _, raw := range paths {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		// 统一把反斜杠视作分隔符
		line = strings.ReplaceAll(line, "\\", "/")
		parts := strings.Split(line, "/")
		segs := make([]string, 0, len(parts))
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			clean, err := normalizeDeptName(p)
			if err != nil {
				return 0, nil, err
			}
			segs = append(segs, clean)
		}
		if len(segs) == 0 {
			continue
		}
		if len(segs) > MaxDepartmentDepth {
			return 0, nil, ErrDeptTooDeep
		}

		var parentID *string
		for _, seg := range segs {
			var existingID string
			var qErr error
			if parentID == nil {
				qErr = tx.QueryRow(`SELECT id FROM departments WHERE parent_id IS NULL AND name = ?`, seg).Scan(&existingID)
			} else {
				qErr = tx.QueryRow(`SELECT id FROM departments WHERE parent_id = ? AND name = ?`, *parentID, seg).Scan(&existingID)
			}
			if qErr == nil {
				v := existingID
				parentID = &v
				continue
			}
			if !errors.Is(qErr, sql.ErrNoRows) {
				return 0, nil, qErr
			}
			id := NewID()
			var pVal any
			if parentID != nil {
				pVal = *parentID
			}
			if _, err := tx.Exec(`INSERT INTO departments (id, parent_id, name, sort_order, created_at, updated_at)
				VALUES (?,?,?,0,?,?)`, id, pVal, seg, now, now); err != nil {
				return 0, nil, err
			}
			created++
			v := id
			parentID = &v
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, nil, err
	}
	nodes, err := d.ListDepartments()
	if err != nil {
		return created, nil, err
	}
	return created, nodes, nil
}

// UpdateDepartment 更新部门名称、排序或移动父部门（含防环与深度校验）。
func (d *DB) UpdateDepartment(id string, name *string, parentID *string, setParent bool, sortOrder *int) (*Department, error) {
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var cur Department
	var curParent sql.NullString
	err = tx.QueryRow(`SELECT id, parent_id, name, sort_order, created_at, updated_at
		FROM departments WHERE id = ?`, id).Scan(
		&cur.ID, &curParent, &cur.Name, &cur.SortOrder, &cur.CreatedAt, &cur.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrDeptNotFound
	}
	if err != nil {
		return nil, err
	}
	if curParent.Valid && curParent.String != "" {
		v := curParent.String
		cur.ParentID = &v
	}

	if name != nil {
		clean, err := normalizeDeptName(*name)
		if err != nil {
			return nil, err
		}
		cur.Name = clean
	}
	if sortOrder != nil {
		cur.SortOrder = *sortOrder
	}
	if setParent {
		var nextParent *string
		if parentID != nil && strings.TrimSpace(*parentID) != "" {
			v := strings.TrimSpace(*parentID)
			nextParent = &v
		}
		if nextParent != nil {
			if *nextParent == id {
				return nil, ErrDeptCycle
			}
			// 防环：目标父级不能位于当前部门子树内
			var inSubtree int
			err = tx.QueryRow(`WITH RECURSIVE sub(id) AS (
				SELECT id FROM departments WHERE id = ?
				UNION ALL
				SELECT c.id FROM departments c JOIN sub s ON c.parent_id = s.id
			) SELECT COUNT(*) FROM sub WHERE id = ?`, id, *nextParent).Scan(&inSubtree)
			if err != nil {
				return nil, err
			}
			if inSubtree > 0 {
				return nil, ErrDeptCycle
			}
			parentDepth, err := departmentDepthTx(tx, *nextParent)
			if err != nil {
				return nil, err
			}
			if parentDepth == 0 {
				return nil, ErrDeptNotFound
			}
			subH, err := subtreeMaxRelativeDepthTx(tx, id)
			if err != nil {
				return nil, err
			}
			if parentDepth+1+subH > MaxDepartmentDepth {
				return nil, ErrDeptTooDeep
			}
		}
		cur.ParentID = nextParent
	}

	cur.UpdatedAt = time.Now().UnixMilli()
	var pVal any
	if cur.ParentID != nil {
		pVal = *cur.ParentID
	}
	if _, err := tx.Exec(`UPDATE departments SET parent_id = ?, name = ?, sort_order = ?, updated_at = ? WHERE id = ?`,
		pVal, cur.Name, cur.SortOrder, cur.UpdatedAt, cur.ID); err != nil {
		if isUniqueConstraintErr(err) {
			return nil, ErrDeptNameExists
		}
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &cur, nil
}

// DeleteDepartment 删除部门：存在子部门时返回 ErrDeptHasChildren；
// reassignTo 为 nil 或空串时把直属成员与设备置为未分配，非空时迁移至目标部门。
func (d *DB) DeleteDepartment(id string, reassignTo *string) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var exists int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM departments WHERE id = ?`, id).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		return ErrDeptNotFound
	}
	var childCount int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM departments WHERE parent_id = ?`, id).Scan(&childCount); err != nil {
		return err
	}
	if childCount > 0 {
		return ErrDeptHasChildren
	}

	var targetVal any
	if reassignTo != nil {
		target := strings.TrimSpace(*reassignTo)
		if target != "" && target != UnassignedDepartmentSentinel {
			if target == id {
				return ErrDeptCycle
			}
			var targetExists int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM departments WHERE id = ?`, target).Scan(&targetExists); err != nil {
				return err
			}
			if targetExists == 0 {
				return ErrDeptNotFound
			}
			targetVal = target
		}
	}

	if _, err := tx.Exec(`UPDATE users SET department_id = ? WHERE department_id = ?`, targetVal, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE devices SET department_id = ? WHERE department_id = ?`, targetVal, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM departments WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// SetDepartmentManagers 覆盖设置某个部门的负责人列表。
func (d *DB) SetDepartmentManagers(deptID string, userIDs []string) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var exists int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM departments WHERE id = ?`, deptID).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		return ErrDeptNotFound
	}

	seen := make(map[string]struct{}, len(userIDs))
	dedup := make([]string, 0, len(userIDs))
	for _, uid := range userIDs {
		uid = strings.TrimSpace(uid)
		if uid == "" {
			continue
		}
		if _, ok := seen[uid]; ok {
			continue
		}
		var uExists int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM users WHERE id = ?`, uid).Scan(&uExists); err != nil {
			return err
		}
		if uExists == 0 {
			return ErrNotFound
		}
		seen[uid] = struct{}{}
		dedup = append(dedup, uid)
	}

	if _, err := tx.Exec(`DELETE FROM department_managers WHERE department_id = ?`, deptID); err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	for _, uid := range dedup {
		if _, err := tx.Exec(`INSERT INTO department_managers (department_id, user_id, created_at) VALUES (?,?,?)`,
			deptID, uid, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SetUserDepartment 设置单个成员的主部门（deptID 为 nil 或空串时清空为未分配）。
func (d *DB) SetUserDepartment(userID string, deptID *string) error {
	var deptVal any
	if deptID != nil && strings.TrimSpace(*deptID) != "" {
		v := strings.TrimSpace(*deptID)
		if _, err := d.GetDepartment(v); err != nil {
			return err
		}
		deptVal = v
	}
	res, err := d.Exec(`UPDATE users SET department_id = ? WHERE id = ?`, deptVal, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// BatchSetUsersDepartment 批量设置成员主部门，返回实际更新人数。
func (d *DB) BatchSetUsersDepartment(userIDs []string, deptID *string) (int, error) {
	var deptVal any
	if deptID != nil && strings.TrimSpace(*deptID) != "" {
		v := strings.TrimSpace(*deptID)
		if _, err := d.GetDepartment(v); err != nil {
			return 0, err
		}
		deptVal = v
	}
	tx, err := d.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	updated := 0
	seen := make(map[string]struct{}, len(userIDs))
	for _, uid := range userIDs {
		uid = strings.TrimSpace(uid)
		if uid == "" {
			continue
		}
		if _, ok := seen[uid]; ok {
			continue
		}
		seen[uid] = struct{}{}
		res, err := tx.Exec(`UPDATE users SET department_id = ? WHERE id = ?`, deptVal, uid)
		if err != nil {
			return 0, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			updated += int(n)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return updated, nil
}

// SetDeviceDepartment 设置设备的预归属部门（主要给未绑定设备用，deptID 为 nil 或空串时清空）。
func (d *DB) SetDeviceDepartment(deviceID string, deptID *string) error {
	var deptVal any
	if deptID != nil && strings.TrimSpace(*deptID) != "" {
		v := strings.TrimSpace(*deptID)
		if _, err := d.GetDepartment(v); err != nil {
			return err
		}
		deptVal = v
	}
	res, err := d.Exec(`UPDATE devices SET department_id = ? WHERE id = ?`, deptVal, deviceID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ListDepartments 列出所有部门并按树形先序排列，附带全路径、直属/含子部门汇总人数与未绑定设备数及负责人。
func (d *DB) ListDepartments() ([]DepartmentNode, error) {
	rows, err := d.Query(`SELECT id, parent_id, name, sort_order, created_at, updated_at
		FROM departments
		ORDER BY sort_order ASC, name ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	byID := make(map[string]*DepartmentNode)
	children := make(map[string][]*DepartmentNode)
	var roots []*DepartmentNode
	for rows.Next() {
		var n DepartmentNode
		var parent sql.NullString
		if err := rows.Scan(&n.ID, &parent, &n.Name, &n.SortOrder, &n.CreatedAt, &n.UpdatedAt); err != nil {
			return nil, err
		}
		if parent.Valid && parent.String != "" {
			v := parent.String
			n.ParentID = &v
		}
		n.Managers = []task.UserRef{}
		node := n
		byID[node.ID] = &node
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(byID) == 0 {
		return []DepartmentNode{}, nil
	}

	// 直属用户计数
	uRows, err := d.Query(`SELECT department_id, COUNT(*) FROM users WHERE department_id IS NOT NULL GROUP BY department_id`)
	if err != nil {
		return nil, err
	}
	defer uRows.Close()
	for uRows.Next() {
		var deptID string
		var cnt int
		if err := uRows.Scan(&deptID, &cnt); err != nil {
			return nil, err
		}
		if n, ok := byID[deptID]; ok {
			n.DirectUsers = cnt
		}
	}
	if err := uRows.Err(); err != nil {
		return nil, err
	}

	// 直属未绑定设备计数
	dRows, err := d.Query(`SELECT department_id, COUNT(*) FROM devices WHERE user_id IS NULL AND department_id IS NOT NULL GROUP BY department_id`)
	if err != nil {
		return nil, err
	}
	defer dRows.Close()
	for dRows.Next() {
		var deptID string
		var cnt int
		if err := dRows.Scan(&deptID, &cnt); err != nil {
			return nil, err
		}
		if n, ok := byID[deptID]; ok {
			n.DirectUnboundDevices = cnt
		}
	}
	if err := dRows.Err(); err != nil {
		return nil, err
	}

	// 部门负责人
	mRows, err := d.Query(`SELECT dm.department_id, u.id, u.username, u.display_name
		FROM department_managers dm
		JOIN users u ON u.id = dm.user_id
		ORDER BY u.username ASC`)
	if err != nil {
		return nil, err
	}
	defer mRows.Close()
	for mRows.Next() {
		var deptID string
		var ref task.UserRef
		if err := mRows.Scan(&deptID, &ref.ID, &ref.Username, &ref.DisplayName); err != nil {
			return nil, err
		}
		if n, ok := byID[deptID]; ok {
			n.Managers = append(n.Managers, ref)
		}
	}
	if err := mRows.Err(); err != nil {
		return nil, err
	}

	// 组装父子邻接表
	for _, n := range byID {
		if n.ParentID == nil {
			roots = append(roots, n)
		} else if _, ok := byID[*n.ParentID]; ok {
			children[*n.ParentID] = append(children[*n.ParentID], n)
		} else {
			roots = append(roots, n)
		}
	}
	sortNodes := func(list []*DepartmentNode) {
		sort.Slice(list, func(i, j int) bool {
			if list[i].SortOrder != list[j].SortOrder {
				return list[i].SortOrder < list[j].SortOrder
			}
			if list[i].Name != list[j].Name {
				return list[i].Name < list[j].Name
			}
			return list[i].ID < list[j].ID
		})
	}
	sortNodes(roots)
	for k := range children {
		sortNodes(children[k])
	}

	// DFS 先序输出 + 自底向上汇总 TotalUsers / TotalUnboundDevices
	out := make([]DepartmentNode, 0, len(byID))
	var walk func(n *DepartmentNode, parentPath string, depth int) (int, int)
	walk = func(n *DepartmentNode, parentPath string, depth int) (int, int) {
		n.Depth = depth
		if parentPath == "" {
			n.Path = n.Name
		} else {
			n.Path = parentPath + " / " + n.Name
		}
		idx := len(out)
		out = append(out, *n)

		totalU := n.DirectUsers
		totalD := n.DirectUnboundDevices
		for _, c := range children[n.ID] {
			cu, cd := walk(c, n.Path, depth+1)
			totalU += cu
			totalD += cd
		}
		out[idx].TotalUsers = totalU
		out[idx].TotalUnboundDevices = totalD
		return totalU, totalD
	}
	for _, r := range roots {
		walk(r, "", 0)
	}
	return out, nil
}

// DepartmentPathMap 返回 deptID -> "父部门 / 子部门" 的路径映射。
func (d *DB) DepartmentPathMap() (map[string]string, error) {
	nodes, err := d.ListDepartments()
	if err != nil {
		return nil, err
	}
	m := make(map[string]string, len(nodes))
	for _, n := range nodes {
		m[n.ID] = n.Path
	}
	return m, nil
}

// SubtreeDepartmentIDs 返回 deptID 及其全部子孙部门 ID（若 deptID 不存在返回空切片）。
func (d *DB) SubtreeDepartmentIDs(deptID string) ([]string, error) {
	rows, err := d.Query(`WITH RECURSIVE sub(id) AS (
		SELECT id FROM departments WHERE id = ?
		UNION ALL
		SELECT c.id FROM departments c JOIN sub s ON c.parent_id = s.id
	) SELECT id FROM sub`, deptID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ManagedDepartmentIDs 返回 userID 管辖的全部部门 ID（包含所有子孙部门，去重）。
func (d *DB) ManagedDepartmentIDs(userID string) ([]string, error) {
	rows, err := d.Query(`WITH RECURSIVE managed(id) AS (
		SELECT department_id FROM department_managers WHERE user_id = ?
		UNION
		SELECT c.id FROM departments c JOIN managed m ON c.parent_id = m.id
	) SELECT id FROM managed`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
