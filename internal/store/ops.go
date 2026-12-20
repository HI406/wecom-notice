package store

// Ping 检查数据库连接是否可用。
//
// 参数：无。
// 返回值：连接失败返回 error。
func (s *Store) Ping() error {
	return s.db.Ping()
}

// ListActiveSessions 返回所有未过期的登录会话（附带账号名与角色），按创建时间倒序。
//
// 参数：无。
// 返回值：会话列表与查询错误。
func (s *Store) ListActiveSessions() ([]SessionInfo, error) {
	rows, err := s.db.Query(`SELECT substr(s.token_hash, 1, 12), s.user_id, u.username, u.role,
		s.created_at, s.expires_at, s.ip, s.user_agent
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.expires_at > ? ORDER BY s.created_at DESC`, nowUTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]SessionInfo, 0)
	for rows.Next() {
		var item SessionInfo
		if err := rows.Scan(&item.ID, &item.UserID, &item.Username, &item.Role,
			&item.CreatedAt, &item.ExpiresAt, &item.IP, &item.UserAgent); err != nil {
			return nil, err
		}
		list = append(list, item)
	}
	return list, rows.Err()
}

// DeleteSessionByPrefix 按 token 哈希前缀（前 12 位）删除会话，实现踢下线。
//
// 参数：prefix 为会话 ID（12 位十六进制字符串）。
// 返回值：受影响行数与删除错误。
func (s *Store) DeleteSessionByPrefix(prefix string) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM sessions WHERE token_hash LIKE ?`, prefix+"%")
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
