package store

import (
	"database/sql"
	"fmt"
)

// CountUsers 统计账号总数（用于判断是否已完成首次初始化）。
//
// 参数：无。
// 返回值：账号数量；查询失败返回 error。
func (s *Store) CountUsers() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

// CreateUser 创建账号。
//
// 参数：username 为用户名；passwordHash 为 argon2id 哈希；role 为 admin 或 member。
// 返回值：创建后的账号；用户名重复等失败返回 error。
func (s *Store) CreateUser(username, passwordHash, role string) (*User, error) {
	now := nowUTC()
	res, err := s.db.Exec(`INSERT INTO users(username, password_hash, role, disabled, created_at, updated_at)
		VALUES(?,?,?,0,?,?)`, username, passwordHash, role, now, now)
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return s.GetUserByID(id)
}

// userSelectColumns 是账号查询统一列清单（含 TOTP 字段）。
const userSelectColumns = `id, username, password_hash, role, disabled, created_at, updated_at, last_login_at,
	totp_enabled, totp_secret_enc, totp_pending_secret_enc, totp_pending_expires_at, totp_recovery_hashes,
	totp_last_used_step, totp_enabled_at`

// userRowScanner 抽象 *sql.Row 与 *sql.Rows 的 Scan 方法，便于复用账号扫描逻辑。
type userRowScanner interface {
	Scan(dest ...any) error
}

// scanUser 将查询行扫描为 User 结构。
//
// 参数：sc 为满足 userRowScanner 的查询行。
// 返回值：账号结构与扫描错误。
func scanUser(sc userRowScanner) (*User, error) {
	u := &User{}
	var disabled, totpEnabled int
	err := sc.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.Role, &disabled, &u.CreatedAt, &u.UpdatedAt, &u.LastLoginAt,
		&totpEnabled, &u.TOTPSecretEnc, &u.TOTPPendingSecretEnc, &u.TOTPPendingExpiresAt, &u.TOTPRecoveryHashes,
		&u.TOTPLastUsedStep, &u.TOTPEnabledAt)
	if err != nil {
		return nil, err
	}
	u.Disabled = disabled != 0
	u.TOTPEnabled = totpEnabled != 0
	return u, nil
}

// GetUserByID 按 ID 查询账号。
//
// 参数：id 为账号 ID。
// 返回值：账号信息；不存在返回 sql.ErrNoRows。
func (s *Store) GetUserByID(id int64) (*User, error) {
	return scanUser(s.db.QueryRow(`SELECT `+userSelectColumns+` FROM users WHERE id=?`, id))
}

// GetUserByUsername 按用户名查询账号。
//
// 参数：username 为用户名。
// 返回值：账号信息；不存在返回 sql.ErrNoRows。
func (s *Store) GetUserByUsername(username string) (*User, error) {
	return scanUser(s.db.QueryRow(`SELECT `+userSelectColumns+` FROM users WHERE username=?`, username))
}

// ListUsers 返回全部账号（按创建顺序）。
//
// 参数：无。
// 返回值：账号列表；查询失败返回 error。
func (s *Store) ListUsers() ([]User, error) {
	rows, err := s.db.Query(`SELECT ` + userSelectColumns + ` FROM users ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var users []User
	for rows.Next() {
		u, serr := scanUser(rows)
		if serr != nil {
			return nil, serr
		}
		users = append(users, *u)
	}
	return users, rows.Err()
}

// UpdateUser 更新账号的角色、禁用状态与可选的新密码哈希。
//
// 参数：id 为账号 ID；role 为新角色；disabled 为禁用状态；passwordHash 为空表示不改密码。
// 返回值：更新失败返回 error。
func (s *Store) UpdateUser(id int64, role string, disabled bool, passwordHash string) error {
	d := 0
	if disabled {
		d = 1
	}
	if passwordHash != "" {
		_, err := s.db.Exec(`UPDATE users SET role=?, disabled=?, password_hash=?, updated_at=? WHERE id=?`,
			role, d, passwordHash, nowUTC(), id)
		return err
	}
	_, err := s.db.Exec(`UPDATE users SET role=?, disabled=?, updated_at=? WHERE id=?`,
		role, d, nowUTC(), id)
	return err
}

// UpdateUserPassword 只更新密码哈希。
//
// 参数：id 为账号 ID；passwordHash 为新哈希。
// 返回值：更新失败返回 error。
func (s *Store) UpdateUserPassword(id int64, passwordHash string) error {
	_, err := s.db.Exec(`UPDATE users SET password_hash=?, updated_at=? WHERE id=?`, passwordHash, nowUTC(), id)
	return err
}

// DeleteUser 删除账号（关联会话会级联删除）。
//
// 参数：id 为账号 ID。
// 返回值：删除失败返回 error。
func (s *Store) DeleteUser(id int64) error {
	_, err := s.db.Exec(`DELETE FROM users WHERE id=?`, id)
	return err
}

// CountActiveAdmins 统计未禁用的管理员数量，可排除某个账号 ID。
//
// 参数：excludeID 为需要排除的账号 ID，传 0 表示不排除。
// 返回值：管理员数量；查询失败返回 error。
func (s *Store) CountActiveAdmins(excludeID int64) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM users WHERE role='admin' AND disabled=0 AND id<>?`, excludeID).Scan(&n)
	return n, err
}

// TouchLastLogin 记录账号最近登录时间。
//
// 参数：id 为账号 ID。
// 返回值：更新失败返回 error。
func (s *Store) TouchLastLogin(id int64) error {
	now := nowUTC()
	_, err := s.db.Exec(`UPDATE users SET last_login_at=?, updated_at=? WHERE id=?`, now, now, id)
	return err
}

// CreateSession 写入登录会话。
//
// 参数：sess 为会话记录（TokenHash 为 token 的 SHA-256 十六进制）。
// 返回值：写入失败返回 error。
func (s *Store) CreateSession(sess *Session) error {
	_, err := s.db.Exec(`INSERT INTO sessions(token_hash, user_id, created_at, expires_at, ip, user_agent)
		VALUES(?,?,?,?,?,?)`, sess.TokenHash, sess.UserID, sess.CreatedAt, sess.ExpiresAt, sess.IP, sess.UserAgent)
	return err
}

// GetSessionUser 按 token 哈希查询未过期且账号未禁用的会话对应用户。
//
// 参数：tokenHash 为 token 哈希。
// 返回值：用户信息；会话不存在、过期或账号禁用时返回 sql.ErrNoRows。
func (s *Store) GetSessionUser(tokenHash string) (*User, error) {
	now := nowUTC()
	u, err := scanUser(s.db.QueryRow(`SELECT u.id, u.username, u.password_hash, u.role, u.disabled, u.created_at, u.updated_at, u.last_login_at,
		u.totp_enabled, u.totp_secret_enc, u.totp_pending_secret_enc, u.totp_pending_expires_at, u.totp_recovery_hashes,
		u.totp_last_used_step, u.totp_enabled_at
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash=? AND s.expires_at > ? AND u.disabled=0`, tokenHash, now))
	if err != nil {
		return nil, err
	}
	return u, nil
}

// DeleteSession 删除指定会话。
//
// 参数：tokenHash 为 token 哈希。
// 返回值：删除失败返回 error。
func (s *Store) DeleteSession(tokenHash string) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE token_hash=?`, tokenHash)
	return err
}

// DeleteExpiredSessions 清理所有已过期会话。
//
// 参数：无。
// 返回值：删除失败返回 error。
func (s *Store) DeleteExpiredSessions() error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE expires_at <= ?`, nowUTC())
	return err
}

// DeleteOtherSessions 删除某账号除指定 token 外的全部会话。
//
// 参数：userID 为账号 ID；keepTokenHash 为保留的 token 哈希，传空表示全部删除。
// 返回值：删除失败返回 error。
func (s *Store) DeleteOtherSessions(userID int64, keepTokenHash string) error {
	if keepTokenHash == "" {
		_, err := s.db.Exec(`DELETE FROM sessions WHERE user_id=?`, userID)
		return err
	}
	_, err := s.db.Exec(`DELETE FROM sessions WHERE user_id=? AND token_hash<>?`, userID, keepTokenHash)
	return err
}

// AddAudit 写入一条审计日志。
//
// 参数：actor 为操作者；action 为动作标识；detail 为补充说明；ip 为来源 IP。
// 返回值：写入失败返回 error。
func (s *Store) AddAudit(actor, action, detail, ip string) error {
	_, err := s.db.Exec(`INSERT INTO audit_logs(actor, action, detail, ip, created_at) VALUES(?,?,?,?,?)`,
		actor, action, detail, ip, nowUTC())
	return err
}

// ListAudit 返回最近 limit 条审计日志。
//
// 参数：limit 为条数上限（最大 500）。
// 返回值：审计列表；查询失败返回 error。
func (s *Store) ListAudit(limit int) ([]AuditLog, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.Query(`SELECT id, actor, action, detail, ip, created_at FROM audit_logs ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []AuditLog
	for rows.Next() {
		var a AuditLog
		if err := rows.Scan(&a.ID, &a.Actor, &a.Action, &a.Detail, &a.IP, &a.CreatedAt); err != nil {
			return nil, err
		}
		list = append(list, a)
	}
	return list, rows.Err()
}

// GetSetting 读取一个键值设置。
//
// 参数：key 为键名。
// 返回值：值与是否存在；查询失败返回 error。
func (s *Store) GetSetting(key string) (string, bool, error) {
	var v string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key=?`, key).Scan(&v)
	if isNoRows(err) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("读取设置 %s 失败: %w", key, err)
	}
	return v, true, nil
}

// SetSetting 写入或更新一个键值设置。
//
// 参数：key 为键名；value 为值。
// 返回值：写入失败返回 error。
func (s *Store) SetSetting(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO settings(key, value, updated_at) VALUES(?,?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`,
		key, value, nowUTC())
	return err
}

// DeleteSetting 删除一个设置项。
//
// 参数：key 为键名。
// 返回值：删除失败返回 error。
func (s *Store) DeleteSetting(key string) error {
	_, err := s.db.Exec(`DELETE FROM settings WHERE key=?`, key)
	return err
}

// ErrNotFound 是通用“记录不存在”错误。
var ErrNotFound = sql.ErrNoRows
