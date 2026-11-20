package db

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"
)

var ErrNotFound = errors.New("db: not found")

type User struct {
	ID           string
	GithubID     *string
	Username     string
	Email        *string
	DisplayName  string
	PasswordHash *string
	Role         string
}

type CreateUserParams struct {
	Username     string
	Email        *string
	DisplayName  string
	PasswordHash *string
	GithubID     *string
}

// NewID 生成 128-bit 随机 hex ID（users/repos/transcripts/commits 通用）。
func NewID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// CreateUser 创建用户；users 表为空时自动成为 admin（bootstrap）。
func (d *DB) CreateUser(p CreateUserParams) (*User, error) {
	var count int
	if err := d.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&count); err != nil {
		return nil, err
	}
	role := "member"
	if count == 0 {
		role = "admin"
	}
	u := &User{ID: NewID(), Username: p.Username, Email: p.Email, DisplayName: p.DisplayName,
		PasswordHash: p.PasswordHash, GithubID: p.GithubID, Role: role}
	_, err := d.Exec(`INSERT INTO users (id, github_id, username, email, display_name, password_hash, role, created_at)
		VALUES (?,?,?,?,?,?,?,?)`,
		u.ID, u.GithubID, u.Username, u.Email, u.DisplayName, u.PasswordHash, u.Role, time.Now().UnixMilli())
	if err != nil {
		return nil, err
	}
	return u, nil
}

func scanUser(row interface{ Scan(...any) error }) (*User, error) {
	u := &User{}
	err := row.Scan(&u.ID, &u.GithubID, &u.Username, &u.Email, &u.DisplayName, &u.PasswordHash, &u.Role)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return u, err
}

const userColumns = `id, github_id, username, email, display_name, password_hash, role`

func (d *DB) GetUserByLogin(username string) (*User, error) {
	row := d.QueryRow(`SELECT `+userColumns+` FROM users WHERE username = ?`, username)
	return scanUser(row)
}

func (d *DB) GetUser(id string) (*User, error) {
	row := d.QueryRow(`SELECT `+userColumns+` FROM users WHERE id = ?`, id)
	return scanUser(row)
}

func (d *DB) SetUserRole(id, role string) error {
	_, err := d.Exec(`UPDATE users SET role=? WHERE id=?`, role, id)
	return err
}

// UpdatePassword 设置用户密码哈希（admin 重置密码；总是覆盖）。
func (d *DB) UpdatePassword(id, hash string) error {
	_, err := d.Exec(`UPDATE users SET password_hash=? WHERE id=?`, hash, id)
	return err
}

// DeleteUser 删除用户；sessions / repo_acl 由 FK ON DELETE CASCADE 级联清理。
func (d *DB) DeleteUser(id string) error {
	_, err := d.Exec(`DELETE FROM users WHERE id=?`, id)
	return err
}

// CountAdmins 返回 role=admin 的用户数（删除用户时的最后一名 admin 保护用）。
func (d *DB) CountAdmins() (int, error) {
	var n int
	err := d.QueryRow(`SELECT COUNT(*) FROM users WHERE role = 'admin'`).Scan(&n)
	return n, err
}
