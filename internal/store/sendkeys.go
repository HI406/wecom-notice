package store

// ListBotSendKeys 返回指定机器人的全部额外推送令牌（按 ID 倒序）。
//
// 参数：botID 为机器人 ID。
// 返回值：令牌列表与查询错误。
func (s *Store) ListBotSendKeys(botID int64) ([]BotSendKey, error) {
	rows, err := s.db.Query(`SELECT id, bot_id, name, key_hash, key_hint, enabled, created_at, last_used_at
		FROM bot_send_keys WHERE bot_id=? ORDER BY id DESC`, botID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]BotSendKey, 0)
	for rows.Next() {
		var k BotSendKey
		var enabled int
		if err := rows.Scan(&k.ID, &k.BotID, &k.Name, &k.KeyHash, &k.KeyHint, &enabled, &k.CreatedAt, &k.LastUsedAt); err != nil {
			return nil, err
		}
		k.Enabled = enabled != 0
		list = append(list, k)
	}
	return list, rows.Err()
}

// GetBotSendKey 按 ID 查询额外推送令牌。
//
// 参数：id 为令牌记录 ID。
// 返回值：令牌记录；不存在返回 sql.ErrNoRows。
func (s *Store) GetBotSendKey(id int64) (*BotSendKey, error) {
	k := &BotSendKey{}
	var enabled int
	err := s.db.QueryRow(`SELECT id, bot_id, name, key_hash, key_hint, enabled, created_at, last_used_at
		FROM bot_send_keys WHERE id=?`, id).
		Scan(&k.ID, &k.BotID, &k.Name, &k.KeyHash, &k.KeyHint, &enabled, &k.CreatedAt, &k.LastUsedAt)
	if err != nil {
		return nil, err
	}
	k.Enabled = enabled != 0
	return k, nil
}

// CreateBotSendKey 为机器人创建一条额外推送令牌记录。
//
// 参数：botID 为机器人 ID；name 为用途名称；hash 为口令 SHA-256；hint 为脱敏提示。
// 返回值：创建后的记录与错误。
func (s *Store) CreateBotSendKey(botID int64, name, hash, hint string) (*BotSendKey, error) {
	now := nowUTC()
	res, err := s.db.Exec(`INSERT INTO bot_send_keys(bot_id, name, key_hash, key_hint, enabled, created_at)
		VALUES(?,?,?,?,1,?)`, botID, name, hash, hint, now)
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return &BotSendKey{ID: id, BotID: botID, Name: name, KeyHash: hash, KeyHint: hint, Enabled: true, CreatedAt: now}, nil
}

// DeleteBotSendKey 删除一条额外推送令牌。
//
// 参数：id 为令牌记录 ID。
// 返回值：删除失败返回 error。
func (s *Store) DeleteBotSendKey(id int64) error {
	_, err := s.db.Exec(`DELETE FROM bot_send_keys WHERE id=?`, id)
	return err
}

// TouchBotSendKey 更新额外推送令牌的最近使用时间。
//
// 参数：id 为令牌记录 ID。
// 返回值：更新失败返回 error。
func (s *Store) TouchBotSendKey(id int64) error {
	_, err := s.db.Exec(`UPDATE bot_send_keys SET last_used_at=? WHERE id=?`, nowUTC(), id)
	return err
}

// ListSendKeyRecords 返回所有可用机器人（主 sendkey 与额外令牌）的令牌哈希索引。
//
// 参数：无。
// 返回值：令牌记录列表与查询错误。
func (s *Store) ListSendKeyRecords() ([]SendKeyRecord, error) {
	out := make([]SendKeyRecord, 0)
	rows, err := s.db.Query(`SELECT id, sendkey_hash FROM bots WHERE deleted_at='' AND sendkey_hash<>''`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var rec SendKeyRecord
		if err := rows.Scan(&rec.BotID, &rec.KeyHash); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	rows, err = s.db.Query(`SELECT k.id, k.bot_id, k.key_hash FROM bot_send_keys k
		JOIN bots b ON b.id = k.bot_id
		WHERE k.enabled=1 AND b.deleted_at='' AND b.enabled=1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var rec SendKeyRecord
		if err := rows.Scan(&rec.KeyID, &rec.BotID, &rec.KeyHash); err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}
