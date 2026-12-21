package store

import (
	"database/sql"
	"strings"
	"time"
)

// UpdateUserTOTPPending 保存待确认的 TOTP 加密密钥与过期时间（开启两步验证的中间态）。
//
// 参数：userID 为账号 ID；encSecret 为加密后的 Base32 密钥；expiresAt 为 RFC3339 UTC 过期时间。
// 返回值：更新失败返回 error。
func (s *Store) UpdateUserTOTPPending(userID int64, encSecret, expiresAt string) error {
	_, err := s.db.Exec(`UPDATE users SET totp_pending_secret_enc=?, totp_pending_expires_at=?, updated_at=? WHERE id=?`,
		encSecret, expiresAt, nowUTC(), userID)
	return err
}

// ClearUserTOTPPending 清除待确认的 TOTP 加密密钥。
//
// 参数：userID 为账号 ID。
// 返回值：更新失败返回 error。
func (s *Store) ClearUserTOTPPending(userID int64) error {
	_, err := s.db.Exec(`UPDATE users SET totp_pending_secret_enc='', totp_pending_expires_at='', updated_at=? WHERE id=?`,
		nowUTC(), userID)
	return err
}

// EnableUserTOTP 正式启用账号的两步验证，写入加密密钥与恢复码哈希并清空待确认密钥。
//
// 参数：userID 为账号 ID；encSecret 为加密后的密钥；recoveryHashesJSON 为恢复码哈希 JSON 数组；enabledAt 为 RFC3339 时间。
// 返回值：更新失败返回 error。
func (s *Store) EnableUserTOTP(userID int64, encSecret, recoveryHashesJSON, enabledAt string) error {
	now := nowUTC()
	_, err := s.db.Exec(`UPDATE users SET totp_enabled=1, totp_secret_enc=?, totp_recovery_hashes=?,
		totp_pending_secret_enc='', totp_pending_expires_at='', totp_last_used_step=0, totp_enabled_at=?, updated_at=?
		WHERE id=?`, encSecret, recoveryHashesJSON, enabledAt, now, userID)
	return err
}

// DisableUserTOTP 关闭并清空账号的两步验证配置。
//
// 参数：userID 为账号 ID。
// 返回值：更新失败返回 error。
func (s *Store) DisableUserTOTP(userID int64) error {
	_, err := s.db.Exec(`UPDATE users SET totp_enabled=0, totp_secret_enc='', totp_pending_secret_enc='',
		totp_pending_expires_at='', totp_recovery_hashes='[]', totp_last_used_step=0, totp_enabled_at='', updated_at=?
		WHERE id=?`, nowUTC(), userID)
	return err
}

// UpdateUserTOTPRecovery 更新账号的恢复码哈希列表（重新生成恢复码时使用）。
//
// 参数：userID 为账号 ID；recoveryHashesJSON 为新的哈希 JSON 数组。
// 返回值：更新失败返回 error。
func (s *Store) UpdateUserTOTPRecovery(userID int64, recoveryHashesJSON string) error {
	_, err := s.db.Exec(`UPDATE users SET totp_recovery_hashes=?, updated_at=? WHERE id=?`, recoveryHashesJSON, nowUTC(), userID)
	return err
}

// ConsumeUserTOTPStep 原子记录已使用的 TOTP 时间步，若该时间步已被使用（或不大于上次使用步）则返回 false 防止重放。
//
// 参数：userID 为账号 ID；step 为本次验证匹配到的时间步。
// 返回值：成功推进（未被重放）返回 true；重放或更新失败返回 false 与错误。
func (s *Store) ConsumeUserTOTPStep(userID int64, step int64) (bool, error) {
	res, err := s.db.Exec(`UPDATE users SET totp_last_used_step=? WHERE id=? AND totp_last_used_step < ?`, step, userID, step)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// ListUserBotIDs 返回成员被授权访问的机器人 ID 列表（无记录表示可访问全部）。
//
// 参数：userID 为账号 ID。
// 返回值：机器人 ID 列表与错误。
func (s *Store) ListUserBotIDs(userID int64) ([]int64, error) {
	rows, err := s.db.Query(`SELECT bot_id FROM user_bot_access WHERE user_id=? ORDER BY bot_id ASC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := make([]int64, 0)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// SetUserBotAccess 覆盖设置成员可访问的机器人列表（空列表表示可访问全部）。
//
// 参数：userID 为账号 ID；botIDs 为机器人 ID 列表。
// 返回值：事务执行失败返回 error。
func (s *Store) SetUserBotAccess(userID int64, botIDs []int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM user_bot_access WHERE user_id=?`, userID); err != nil {
		return err
	}
	now := nowUTC()
	seen := map[int64]bool{}
	for _, id := range botIDs {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		if _, err := tx.Exec(`INSERT INTO user_bot_access(user_id, bot_id, created_at) VALUES(?,?,?)`, userID, id, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ListAllUserBotAccess 返回全部成员的机器人授权映射（userID -> botIDs），用于用户列表展示。
//
// 参数：无。
// 返回值：映射表与查询错误。
func (s *Store) ListAllUserBotAccess() (map[int64][]int64, error) {
	rows, err := s.db.Query(`SELECT user_id, bot_id FROM user_bot_access ORDER BY user_id ASC, bot_id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[int64][]int64)
	for rows.Next() {
		var uid, bid int64
		if err := rows.Scan(&uid, &bid); err != nil {
			return nil, err
		}
		out[uid] = append(out[uid], bid)
	}
	return out, rows.Err()
}

// AuditFilter 是审计日志查询的过滤与分页条件。
type AuditFilter struct {
	Keyword string // 关键词（在操作者、动作、详情、IP 中模糊匹配）
	Actor   string // 操作者（模糊匹配）
	Action  string // 动作（模糊匹配）
	From    string // RFC3339 起始时间（含）
	To      string // RFC3339 结束时间（含）
	Page    int
	Size    int
}

// ListAuditFiltered 按过滤条件分页查询审计日志并返回总数。
//
// 参数：f 为过滤与分页条件（Size 最大 200，默认 50）。
// 返回值：当前页审计列表、总条数与查询错误。
func (s *Store) ListAuditFiltered(f AuditFilter) ([]AuditLog, int, error) {
	where := []string{"1=1"}
	args := make([]any, 0)
	if k := strings.TrimSpace(f.Keyword); k != "" {
		like := "%" + k + "%"
		where = append(where, "(actor LIKE ? OR action LIKE ? OR detail LIKE ? OR ip LIKE ?)")
		args = append(args, like, like, like, like)
	}
	if a := strings.TrimSpace(f.Actor); a != "" {
		where = append(where, "actor LIKE ?")
		args = append(args, "%"+a+"%")
	}
	if a := strings.TrimSpace(f.Action); a != "" {
		where = append(where, "action LIKE ?")
		args = append(args, "%"+a+"%")
	}
	if a := strings.TrimSpace(f.From); a != "" {
		where = append(where, "created_at >= ?")
		args = append(args, a)
	}
	if a := strings.TrimSpace(f.To); a != "" {
		where = append(where, "created_at <= ?")
		args = append(args, a)
	}
	size := f.Size
	if size <= 0 {
		size = 50
	}
	if size > 200 {
		size = 200
	}
	page := f.Page
	if page <= 0 {
		page = 1
	}
	clause := strings.Join(where, " AND ")
	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM audit_logs WHERE `+clause, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	queryArgs := append(append([]any{}, args...), size, (page-1)*size)
	rows, err := s.db.Query(`SELECT id, actor, action, detail, ip, created_at FROM audit_logs WHERE `+clause+
		` ORDER BY id DESC LIMIT ? OFFSET ?`, queryArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	list := make([]AuditLog, 0)
	for rows.Next() {
		var a AuditLog
		if err := rows.Scan(&a.ID, &a.Actor, &a.Action, &a.Detail, &a.IP, &a.CreatedAt); err != nil {
			return nil, 0, err
		}
		list = append(list, a)
	}
	return list, total, rows.Err()
}

// DeleteAuditBefore 删除指定时间之前的审计日志（按保留期清理）。
//
// 参数：cutOffUTC 为 RFC3339 UTC 截止时间。
// 返回值：删除条数与错误。
func (s *Store) DeleteAuditBefore(cutOffUTC string) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM audit_logs WHERE created_at < ?`, cutOffUTC)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// countExpiringTokens 统计即将过期（now < expires_at <= cutoff）的 API Token 数量。
//
// 参数：nowUTC 为当前 UTC 时间；cutoffUTC 为提醒窗口截止时间。
// 返回值：Token 数量与错误。
func (s *Store) countExpiringTokens(nowUTC, cutoffUTC string) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM api_tokens WHERE expires_at <> '' AND expires_at > ? AND expires_at <= ?`,
		nowUTC, cutoffUTC).Scan(&n)
	return n, err
}

// CountExpiringTokens 统计在 now 到 windowEnd 之间即将过期的 API Token 数量（供诊断提醒）。
//
// 参数：now 为当前时间；windowEnd 为提醒窗口结束时间。
// 返回值：Token 数量与错误。
func (s *Store) CountExpiringTokens(now, windowEnd time.Time) (int, error) {
	return s.countExpiringTokens(now.UTC().Format(time.RFC3339), windowEnd.UTC().Format(time.RFC3339))
}

// PurgeMessagesBefore 分批删除早于截止时间的消息及其媒体记录、webhook 投递记录，并返回需要回收的媒体相对路径。
//
// 参数：cutOffUTC 为 RFC3339 UTC 截止时间；limit 为单批条数（最大 1000）。
// 返回值：删除的消息数、涉及媒体相对路径集合与错误。
func (s *Store) PurgeMessagesBefore(cutOffUTC string, limit int) (int, []string, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	totalRemoved := 0
	paths := make([]string, 0)
	for {
		rows, err := s.db.Query(`SELECT id FROM messages WHERE created_at < ? ORDER BY id ASC LIMIT ?`, cutOffUTC, limit)
		if err != nil {
			return totalRemoved, paths, err
		}
		ids := make([]int64, 0, limit)
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return totalRemoved, paths, err
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return totalRemoved, paths, err
		}
		rows.Close()
		if len(ids) == 0 {
			return totalRemoved, paths, nil
		}
		removedInBatch := 0
		for _, id := range ids {
			batchPaths, err := s.purgeMessageTx(id)
			if err != nil {
				return totalRemoved, paths, err
			}
			removedInBatch++
			paths = append(paths, batchPaths...)
		}
		totalRemoved += removedInBatch
		if removedInBatch == 0 {
			return totalRemoved, paths, nil
		}
	}
}

// purgeMessageTx 在事务中删除单条消息及其媒体记录、投递记录，并返回该消息关联的媒体路径。
//
// 参数：messageID 为消息 ID。
// 返回值：关联媒体相对路径列表与错误。
func (s *Store) purgeMessageTx(messageID int64) ([]string, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	paths := make([]string, 0)
	rows, err := tx.Query(`SELECT relative_path, thumb_relative_path FROM message_media WHERE message_id=?`, messageID)
	if err == nil {
		for rows.Next() {
			var rel, thumb string
			if scanErr := rows.Scan(&rel, &thumb); scanErr == nil {
				if rel != "" {
					paths = append(paths, rel)
				}
				if thumb != "" {
					paths = append(paths, thumb)
				}
			}
		}
		rows.Close()
	}
	if _, err := tx.Exec(`DELETE FROM message_media WHERE message_id=?`, messageID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`DELETE FROM webhook_deliveries WHERE message_id=?`, messageID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`DELETE FROM messages WHERE id=?`, messageID); err != nil {
		return nil, err
	}
	res, err := tx.Exec(`UPDATE messages SET reply_to=0 WHERE reply_to=?`, messageID)
	_ = res
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return paths, nil
}

// SchedulerSummary 返回诊断用的调度器统计：启用计划数、最近失败次数与下一次执行时间。
//
// 参数：无。
// 返回值：启用计划数、失败次数、下一次执行时间（可能为空串）与错误。
func (s *Store) SchedulerSummary() (enabled int, failed int, nextRun string, err error) {
	if err = s.db.QueryRow(`SELECT COUNT(*) FROM scheduled_messages WHERE enabled=1`).Scan(&enabled); err != nil {
		return 0, 0, "", err
	}
	if err = s.db.QueryRow(`SELECT COUNT(*) FROM schedule_runs WHERE status='failed'`).Scan(&failed); err != nil {
		return 0, 0, "", err
	}
	var next sql.NullString
	if err = s.db.QueryRow(`SELECT MIN(next_run_at) FROM scheduled_messages WHERE enabled=1 AND next_run_at <> ''`).Scan(&next); err != nil {
		return 0, 0, "", err
	}
	return enabled, failed, next.String, nil
}

// DeleteScheduledRunsBefore 清理早于截止时间的定时任务执行记录。
//
// 参数：cutOffUTC 为 RFC3339 UTC 截止时间。
// 返回值：删除条数与错误。
func (s *Store) DeleteScheduledRunsBefore(cutOffUTC string) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM schedule_runs WHERE started_at < ?`, cutOffUTC)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
