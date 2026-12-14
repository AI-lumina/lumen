package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"lumen/internal/task"
)

var (
	// ErrTaskDeleted：任务在回收站里，对写操作而言视同不存在。
	ErrTaskDeleted = errors.New("db: task deleted")
	// ErrReadOnly：任务所在的项目已归档，只读。
	ErrReadOnly = errors.New("db: project archived")
)

type rowQuerier interface {
	QueryRow(query string, args ...any) *sql.Row
}

// taskSeqMu 串行化本进程的取号：counters 的自增与读取是两条语句，中间不能被本进程的另一次
// 取号插队。lumen-server 是单进程，进程内互斥足够；跨连接的写锁由 SQLite 的 busy_timeout 负责。
var taskSeqMu sync.Mutex

// nextTaskID 取下一个任务号。counters 行不存在时插入 1，存在则自增。
// 任务只软删除，号一旦用掉就不会再发给别的任务——已经写进会话文件的标记永远指向原来的任务。
func (d *DB) nextTaskID() (string, error) {
	taskSeqMu.Lock()
	defer taskSeqMu.Unlock()
	if _, err := d.Exec(`INSERT INTO counters (name, value) VALUES ('task', 1)
		ON CONFLICT(name) DO UPDATE SET value = value + 1`); err != nil {
		return "", err
	}
	var n int
	if err := d.QueryRow(`SELECT value FROM counters WHERE name = 'task'`).Scan(&n); err != nil {
		return "", err
	}
	return fmt.Sprintf("T-%d", n), nil
}

type NewTask struct {
	ProjectID string
	CreatedBy string
	Fields    task.TaskUpdate // 已校验；处理人与仓库已确认落在项目范围内
}

// strOr 返回指针指向的值，nil 时为空串。
func strOr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// nullable 把「空值表示不设」的字段转成可以落库的参数：空 → NULL。
func nullable[T string | int64](v T) any {
	var zero T
	if v == zero {
		return nil
	}
	return v
}

// CreateTask 建任务。处理人与仓库为空串表示不设；状态缺省 todo、优先级缺省 normal。
// labels 与 deliverables 落库为 JSON 数组（缺省是 []，不是 null）。
func (d *DB) CreateTask(p NewTask) (*task.Task, error) {
	id, err := d.nextTaskID()
	if err != nil {
		return nil, err
	}
	f := p.Fields
	status, prio := task.StatusTodo, task.PriorityNormal
	if f.Status != nil {
		status = *f.Status
	}
	if f.Priority != nil {
		prio = *f.Priority
	}
	labels := []string{}
	if f.Labels != nil {
		labels = task.NormalizeLabels(*f.Labels)
	}
	dels := []task.Deliverable{}
	if f.Deliverables != nil {
		dels = *f.Deliverables
	}
	labelsJSON, _ := json.Marshal(labels)
	delsJSON, _ := json.Marshal(dels)
	now := time.Now().UnixMilli()
	var doneAt any
	if status == task.StatusDone {
		doneAt = now
	}
	assignee, repo, due, start := strOr(f.AssigneeID), strOr(f.RepoID), int64(0), int64(0)
	if f.DueAt != nil {
		due = *f.DueAt
	}
	if f.StartAt != nil {
		start = *f.StartAt
	}

	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO tasks (id, project_id, title, body, acceptance, deliverables, status, priority, labels,
		assignee_id, repo_id, branch, start_at, due_at, created_by, created_at, updated_at, done_at)
	VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		id, p.ProjectID, strOr(f.Title), strOr(f.Body), strOr(f.Acceptance), string(delsJSON), status, prio, string(labelsJSON),
		nullable(assignee), nullable(repo), strOr(f.Branch), nullable(start), nullable(due), p.CreatedBy, now, now, doneAt); err != nil {
		return nil, err
	}
	if err := insertEvent(tx, p.ProjectID, &id, p.CreatedBy, "task_created", map[string]any{"title": strOr(f.Title)}); err != nil {
		return nil, err
	}
	if assignee != "" {
		if err := insertEvent(tx, p.ProjectID, &id, p.CreatedBy, "task_assigned", map[string]any{"to": assignee}); err != nil {
			return nil, err
		}
	}
	if status != task.StatusTodo {
		if err := insertEvent(tx, p.ProjectID, &id, p.CreatedBy, "task_status",
			map[string]any{"from": task.StatusTodo, "to": status}); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.GetTaskForUser(p.CreatedBy, id)
}

// taskCols 是任务查询的列序：连接出项目名、处理人、创建者、仓库，再带四个读取时算的派生字段
// （未解除的关联会话数、附件数、最近活动时间、关联会话的 agent 去重）。查询必须是 taskJoins 的形态。
const taskCols = `k.id, k.project_id, p.name, k.title, k.status, k.priority, k.labels,
	k.assignee_id, a.username, a.display_name,
	k.repo_id, r.repo,
	k.branch, k.start_at, k.due_at,
	k.created_by, c.username, c.display_name,
	k.created_at, k.updated_at, k.done_at, k.deleted_at,
	(SELECT COUNT(*) FROM task_sessions lnk WHERE lnk.task_id = k.id AND lnk.removed_at IS NULL),
	(SELECT COUNT(*) FROM task_attachments ta WHERE ta.task_id = k.id),
	MAX(k.updated_at,
		COALESCE((SELECT MAX(t.updated_at) FROM task_sessions lnk JOIN transcripts t ON t.id = lnk.transcript_id
			WHERE lnk.task_id = k.id AND lnk.removed_at IS NULL), 0),
		COALESCE((SELECT MAX(cm.created_at) FROM task_comments cm WHERE cm.task_id = k.id), 0)),
	COALESCE((SELECT GROUP_CONCAT(DISTINCT t.source) FROM task_sessions lnk JOIN transcripts t ON t.id = lnk.transcript_id
		WHERE lnk.task_id = k.id AND lnk.removed_at IS NULL), '')`

// taskLeftJoins 是 taskJoins 里 FROM 之后的部分：连接条件只依赖别名 k，所以任务表
// 怎么进来都行（ListTasksForUser 先分页再连接）。
const taskLeftJoins = `
	LEFT JOIN projects p ON p.id = k.project_id
	LEFT JOIN users a ON a.id = k.assignee_id
	LEFT JOIN repos r ON r.id = k.repo_id
	LEFT JOIN users c ON c.id = k.created_by`

const taskJoins = ` FROM tasks k` + taskLeftJoins

// taskOrder 是任务列表的排序：先按优先级，再按创建时间与 id。
const taskOrder = `CASE k.priority WHEN 'urgent' THEN 0 WHEN 'high' THEN 1 WHEN 'normal' THEN 2 ELSE 3 END,
	k.created_at, k.id`

// scanTask 按 taskCols 扫描一行；full 为 true 时后面还跟着 body、acceptance、deliverables 三列。
// JSON 列与可空的连接列都先扫进 string / NullString 再组装——database/sql 不往自定义类型里扫。
func scanTask(sc func(...any) error, full bool) (*task.Task, error) {
	tk := &task.Task{}
	var assigneeID, assigneeName, assigneeDisplay sql.NullString
	var repoID, repoName sql.NullString
	var creatorID, creatorName, creatorDisplay sql.NullString
	var labels, sources string
	dest := []any{
		&tk.ID, &tk.ProjectID, &tk.ProjectName, &tk.Title, &tk.Status, &tk.Priority, &labels,
		&assigneeID, &assigneeName, &assigneeDisplay,
		&repoID, &repoName,
		&tk.Branch, &tk.StartAt, &tk.DueAt,
		&creatorID, &creatorName, &creatorDisplay,
		&tk.CreatedAt, &tk.UpdatedAt, &tk.DoneAt, &tk.DeletedAt,
		&tk.SessionCount, &tk.AttachmentCount, &tk.LastActivityAt, &sources,
	}
	var dels string
	if full {
		dest = append(dest, &tk.Body, &tk.Acceptance, &dels)
	}
	err := sc(dest...)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(labels), &tk.Labels); err != nil {
		return nil, err
	}
	if full {
		tk.Deliverables = []task.Deliverable{}
		if err := json.Unmarshal([]byte(dels), &tk.Deliverables); err != nil {
			return nil, err
		}
	}
	if assigneeID.Valid {
		tk.Assignee = &task.UserRef{ID: assigneeID.String, Username: assigneeName.String, DisplayName: assigneeDisplay.String}
	}
	if repoID.Valid {
		tk.Repo = &task.RepoRef{ID: repoID.String, Repo: repoName.String}
	}
	if creatorID.Valid {
		tk.CreatedBy = &task.UserRef{ID: creatorID.String, Username: creatorName.String, DisplayName: creatorDisplay.String}
	}
	tk.Sources = []string{}
	if sources != "" {
		tk.Sources = strings.Split(sources, ",")
	}
	return tk, nil
}

// GetTaskForUser 按 TaskCanSeeSQL 取任务全文；不可见与不存在均返回 ErrNotFound。
// 回收站里的任务也返回（带 deletedAt），恢复与回收站视图要用。
func (d *DB) GetTaskForUser(userID, taskID string) (*task.Task, error) {
	args := append([]any{taskID}, TaskCanSeeArgs(userID)...)
	return scanTask(d.QueryRow(`SELECT `+taskCols+`, k.body, k.acceptance, k.deliverables`+taskJoins+`
		WHERE k.id = ? AND `+TaskCanSeeSQL, args...).Scan, true)
}

// TaskFilter 是任务列表的过滤条件。
type TaskFilter struct {
	UserID    string
	ProjectID string
	Status    task.Status
	Assignee  string // 用户 id
	Label     string
	Deleted   bool // true = 回收站：只有任务的创建者与有管理权的人看得到
	Limit     int
}

// ListTasksForUser 按 TaskCanSeeSQL 列出任务摘要，先按优先级、再按创建时间排序。
// 回收站视图在谓词之上再叠 taskAdminSQL。不传 Limit 时 200 条，最多 500 条。
func (d *DB) ListTasksForUser(f TaskFilter) ([]task.TaskSummary, error) {
	if f.Limit <= 0 {
		f.Limit = 200
	}
	if f.Limit > 500 {
		f.Limit = 500
	}
	where := TaskCanSeeSQL
	args := TaskCanSeeArgs(f.UserID)
	if f.Deleted {
		where += ` AND k.deleted_at IS NOT NULL AND (` + taskAdminSQL + `)`
		args = append(args, taskAdminArgs(f.UserID)...)
	} else {
		where += ` AND k.deleted_at IS NULL`
	}
	if f.ProjectID != "" {
		where += ` AND k.project_id = ?`
		args = append(args, f.ProjectID)
	}
	if f.Status != "" {
		where += ` AND k.status = ?`
		args = append(args, string(f.Status))
	}
	if f.Assignee != "" {
		where += ` AND k.assignee_id = ?`
		args = append(args, f.Assignee)
	}
	if f.Label != "" {
		where += ` AND EXISTS (SELECT 1 FROM json_each(k.labels) je WHERE je.value = ?)`
		args = append(args, f.Label)
	}
	// 先选出这一页的 id，再只对它们算派生列（关联会话数、最近活动、来源）。派生列是
	// 相关子查询，与排序 LIMIT 写在同一层时 SQLite 要先对全部候选行算一遍才能排序。
	rows, err := d.Query(`WITH page AS MATERIALIZED (
		SELECT k.id FROM tasks k WHERE `+where+`
		ORDER BY `+taskOrder+`
		LIMIT ?)
	SELECT `+taskCols+`
	FROM page JOIN tasks k ON k.id = page.id`+taskLeftJoins+`
	ORDER BY `+taskOrder, append(args, f.Limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []task.TaskSummary{}
	for rows.Next() {
		tk, err := scanTask(rows.Scan, false)
		if err != nil {
			return nil, err
		}
		out = append(out, tk.TaskSummary)
	}
	return out, rows.Err()
}

// taskProjectForWrite 是对任务做写操作之前的统一判定，返回任务所在的项目。
//
//	ErrNotFound    任务不可见或不存在（同一个响应，不泄露存在性）
//	ErrTaskDeleted 任务在回收站
//	ErrReadOnly    所在项目已归档
func taskProjectForWrite(q rowQuerier, userID, taskID string) (string, error) {
	var projectID string
	var deleted, archived sql.NullInt64
	args := append([]any{taskID}, TaskCanSeeArgs(userID)...)
	err := q.QueryRow(`SELECT k.project_id, k.deleted_at, p.archived_at FROM tasks k
		JOIN projects p ON p.id = k.project_id
		WHERE k.id = ? AND `+TaskCanSeeSQL, args...).Scan(&projectID, &deleted, &archived)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	switch {
	case deleted.Valid:
		return "", ErrTaskDeleted
	case archived.Valid:
		return "", ErrReadOnly
	}
	return projectID, nil
}

// TaskChange 是一次修改里值得记事件的变化。
type TaskChange struct {
	Fields     []string    // 改动过的普通字段名（处理人与状态各有自己的事件）
	StatusFrom task.Status // 空串表示状态没变
	StatusTo   task.Status
	AssigneeTo *string // 非 nil 表示处理人变了；指向空串表示清空
}

// UpdateTaskForUser 改任务：只动被设置的字段；读旧值、更新、写事件在同一事务里。
// 任务不可见、在回收站、所在项目已归档时返回对应哨兵，不做任何修改。
func (d *DB) UpdateTaskForUser(userID, taskID string, u task.TaskUpdate) (*task.Task, TaskChange, error) {
	var ch TaskChange
	tx, err := d.Begin()
	if err != nil {
		return nil, ch, err
	}
	defer tx.Rollback()
	projectID, err := taskProjectForWrite(tx, userID, taskID)
	if err != nil {
		return nil, ch, err
	}
	old, err := scanTask(tx.QueryRow(`SELECT `+taskCols+`, k.body, k.acceptance, k.deliverables`+taskJoins+`
		WHERE k.id = ?`, taskID).Scan, true)
	if err != nil {
		return nil, ch, err
	}

	now := time.Now().UnixMilli()
	set := []string{"updated_at = ?"}
	args := []any{now}
	setStr := func(col, field string, p *string, oldVal string) {
		if p == nil || *p == oldVal {
			return
		}
		set = append(set, col+" = ?")
		args = append(args, *p)
		ch.Fields = append(ch.Fields, field)
	}
	setJSON := func(col, field string, newVal []byte, oldVal any) {
		oldJSON, _ := json.Marshal(oldVal)
		if string(newVal) == string(oldJSON) {
			return
		}
		set = append(set, col+" = ?")
		args = append(args, string(newVal))
		ch.Fields = append(ch.Fields, field)
	}
	setStr("title", "title", u.Title, old.Title)
	setStr("body", "body", u.Body, old.Body)
	setStr("acceptance", "acceptance", u.Acceptance, old.Acceptance)
	setStr("branch", "branch", u.Branch, old.Branch)
	if u.Deliverables != nil {
		newJSON, _ := json.Marshal(*u.Deliverables)
		setJSON("deliverables", "deliverables", newJSON, old.Deliverables)
	}
	if u.Priority != nil && *u.Priority != old.Priority {
		set = append(set, "priority = ?")
		args = append(args, *u.Priority)
		ch.Fields = append(ch.Fields, "priority")
	}
	if u.Labels != nil {
		newJSON, _ := json.Marshal(task.NormalizeLabels(*u.Labels))
		setJSON("labels", "labels", newJSON, old.Labels)
	}
	if u.AssigneeID != nil {
		from := ""
		if old.Assignee != nil {
			from = old.Assignee.ID
		}
		if to := *u.AssigneeID; to != from {
			if to == "" {
				set = append(set, "assignee_id = NULL")
			} else {
				set = append(set, "assignee_id = ?")
				args = append(args, to)
			}
			ch.AssigneeTo = &to
		}
	}
	if u.RepoID != nil {
		from := ""
		if old.Repo != nil {
			from = old.Repo.ID
		}
		if to := *u.RepoID; to != from {
			if to == "" {
				set = append(set, "repo_id = NULL")
			} else {
				set = append(set, "repo_id = ?")
				args = append(args, to)
			}
			ch.Fields = append(ch.Fields, "repo")
		}
	}
	if u.StartAt != nil {
		var from int64
		if old.StartAt != nil {
			from = *old.StartAt
		}
		if to := *u.StartAt; to != from {
			if to == 0 {
				set = append(set, "start_at = NULL")
			} else {
				set = append(set, "start_at = ?")
				args = append(args, to)
			}
			ch.Fields = append(ch.Fields, "startAt")
		}
	}
	if u.DueAt != nil {
		var from int64
		if old.DueAt != nil {
			from = *old.DueAt
		}
		if to := *u.DueAt; to != from {
			if to == 0 {
				set = append(set, "due_at = NULL")
			} else {
				set = append(set, "due_at = ?")
				args = append(args, to)
			}
			ch.Fields = append(ch.Fields, "dueAt")
		}
	}
	status := old.Status
	if u.Status != nil && *u.Status != old.Status {
		status = *u.Status
		set = append(set, "status = ?")
		args = append(args, status)
		ch.StatusFrom, ch.StatusTo = old.Status, status
	}
	if status == task.StatusDone && old.DoneAt == nil {
		set = append(set, "done_at = ?")
		args = append(args, now)
	}
	if status != task.StatusDone && old.DoneAt != nil {
		set = append(set, "done_at = NULL")
	}

	if len(set) == 1 { // 只有 updated_at：没有任何字段变化，不更新也不记事件
		return old, ch, tx.Commit()
	}
	args = append(args, taskID)
	if _, err := tx.Exec(`UPDATE tasks SET `+strings.Join(set, ", ")+` WHERE id = ?`, args...); err != nil {
		return nil, ch, err
	}
	if len(ch.Fields) > 0 {
		if err := insertEvent(tx, projectID, &taskID, userID, "task_updated", map[string]any{"fields": ch.Fields}); err != nil {
			return nil, ch, err
		}
	}
	if ch.StatusTo != "" {
		if err := insertEvent(tx, projectID, &taskID, userID, "task_status",
			map[string]any{"from": ch.StatusFrom, "to": ch.StatusTo}); err != nil {
			return nil, ch, err
		}
	}
	if ch.AssigneeTo != nil {
		if err := insertEvent(tx, projectID, &taskID, userID, "task_assigned",
			map[string]any{"to": nullable(*ch.AssigneeTo)}); err != nil {
			return nil, ch, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, ch, err
	}
	tk, err := d.GetTaskForUser(userID, taskID)
	return tk, ch, err
}

// DeleteTaskForUser 把任务移入回收站；RestoreTaskForUser 把它取回来。
// 都只允许有管理权的人做（taskAdminSQL）；已归档的项目里不能删。
func (d *DB) DeleteTaskForUser(userID, taskID string) error {
	return d.setTaskDeleted(userID, taskID, true)
}

func (d *DB) RestoreTaskForUser(userID, taskID string) error {
	return d.setTaskDeleted(userID, taskID, false)
}

func (d *DB) setTaskDeleted(userID, taskID string, del bool) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// 先判可见性与归档，再谈权限：不可见是 404，归档是只读——回收站也冻结。
	var archived sql.NullInt64
	seen := append([]any{taskID}, TaskCanSeeArgs(userID)...)
	err = tx.QueryRow(`SELECT p.archived_at FROM tasks k JOIN projects p ON p.id = k.project_id
		WHERE k.id = ? AND `+TaskCanSeeSQL, seen...).Scan(&archived)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if archived.Valid {
		return ErrReadOnly
	}
	// cond 必须以 k.id = ? 开头：下面的参数是 [新值, taskID, 管理权三参]，少了这一项参数就整体错位，
	// 而且有管理权的人会把项目里的任务全部删掉（TestTaskVisibility 专门盯这一点）。
	cond := `k.id = ? AND k.deleted_at IS NOT NULL`
	var value any
	kind := "task_restored"
	if del {
		cond = `k.id = ? AND k.deleted_at IS NULL AND EXISTS (SELECT 1 FROM projects p WHERE p.id = k.project_id AND p.archived_at IS NULL)`
		value = time.Now().UnixMilli()
		kind = "task_deleted"
	}
	args := []any{value, taskID}
	args = append(args, taskAdminArgs(userID)...)
	res, err := tx.Exec(`UPDATE tasks AS k SET deleted_at = ? WHERE `+cond+` AND `+taskAdminSQL, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	var projectID string
	if err := tx.QueryRow(`SELECT project_id FROM tasks WHERE id = ?`, taskID).Scan(&projectID); err != nil {
		return err
	}
	if err := insertEvent(tx, projectID, &taskID, userID, kind, nil); err != nil {
		return err
	}
	return tx.Commit()
}
