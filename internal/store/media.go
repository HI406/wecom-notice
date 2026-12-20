package store

// UpsertMessageMedia 保存或更新一条消息的媒体记录（按 message_id 唯一）。
//
// 参数：m 为媒体记录（CreatedAt 为空时自动填当前时间）。
// 返回值：写入失败返回 error。
func (s *Store) UpsertMessageMedia(m *MessageMedia) error {
	if m.CreatedAt == "" {
		m.CreatedAt = nowUTC()
	}
	if m.MediaKind == "" {
		m.MediaKind = "image"
	}
	_, err := s.db.Exec(`INSERT INTO message_media(message_id, relative_path, media_kind, mime, size, sha256, original_name, thumb_relative_path, thumb_mime, created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(message_id) DO UPDATE SET
			relative_path=excluded.relative_path,
			media_kind=excluded.media_kind,
			mime=excluded.mime,
			size=excluded.size,
			sha256=excluded.sha256,
			original_name=excluded.original_name,
			thumb_relative_path=excluded.thumb_relative_path,
			thumb_mime=excluded.thumb_mime,
			created_at=excluded.created_at`,
		m.MessageID, m.RelativePath, m.MediaKind, m.Mime, m.Size, m.SHA256, m.OriginalName,
		m.ThumbRelativePath, m.ThumbMime, m.CreatedAt)
	return err
}

// GetMessageMedia 按消息 ID 查询媒体记录。
//
// 参数：messageID 为消息 ID。
// 返回值：媒体记录；不存在返回 sql.ErrNoRows。
func (s *Store) GetMessageMedia(messageID int64) (*MessageMedia, error) {
	m := &MessageMedia{}
	err := s.db.QueryRow(`SELECT id, message_id, relative_path, media_kind, mime, size, sha256, original_name,
		thumb_relative_path, thumb_mime, created_at
		FROM message_media WHERE message_id=?`, messageID).
		Scan(&m.ID, &m.MessageID, &m.RelativePath, &m.MediaKind, &m.Mime, &m.Size, &m.SHA256, &m.OriginalName,
			&m.ThumbRelativePath, &m.ThumbMime, &m.CreatedAt)
	if err != nil {
		return nil, err
	}
	return m, nil
}

// GetMediaUploadCache 查询出站图片的素材缓存（包含是否已过期，由调用方判断 ExpiresAt）。
//
// 参数：botID 为机器人 ID；sha256 为图片哈希；mediaType 为素材类型（如 image）。
// 返回值：缓存记录；不存在返回 sql.ErrNoRows。
func (s *Store) GetMediaUploadCache(botID int64, sha256, mediaType string) (*MediaUploadCache, error) {
	c := &MediaUploadCache{}
	err := s.db.QueryRow(`SELECT bot_id, sha256, media_type, wecom_media_id, expires_at, created_at
		FROM media_upload_cache WHERE bot_id=? AND sha256=? AND media_type=?`, botID, sha256, mediaType).
		Scan(&c.BotID, &c.SHA256, &c.MediaType, &c.WecomMediaID, &c.ExpiresAt, &c.CreatedAt)
	if err != nil {
		return nil, err
	}
	return c, nil
}

// PutMediaUploadCache 写入或覆盖出站图片的素材缓存。
//
// 参数：c 为缓存记录（CreatedAt 为空时自动填当前时间）。
// 返回值：写入失败返回 error。
func (s *Store) PutMediaUploadCache(c *MediaUploadCache) error {
	if c.CreatedAt == "" {
		c.CreatedAt = nowUTC()
	}
	_, err := s.db.Exec(`INSERT INTO media_upload_cache(bot_id, sha256, media_type, wecom_media_id, expires_at, created_at)
		VALUES(?,?,?,?,?,?)
		ON CONFLICT(bot_id, sha256, media_type) DO UPDATE SET
			wecom_media_id=excluded.wecom_media_id,
			expires_at=excluded.expires_at,
			created_at=excluded.created_at`,
		c.BotID, c.SHA256, c.MediaType, c.WecomMediaID, c.ExpiresAt, c.CreatedAt)
	return err
}

// MarkMessageMediaExpired 将消息标记为媒体已过期（保留文本记录，仅拒绝再访问媒体文件）。
//
// 参数：messageID 为消息 ID。
// 返回值：更新失败返回 error。
func (s *Store) MarkMessageMediaExpired(messageID int64) error {
	_, err := s.db.Exec(`UPDATE messages SET media_expired=1 WHERE id=?`, messageID)
	return err
}

// ListExpiredMedia 查询创建时间早于 cutOffUTC 的媒体记录（按创建时间升序），供保留期清理任务使用。
//
// 参数：cutOffUTC 为 RFC3339 UTC 截止时间；limit 为单批上限。
// 返回值：媒体记录列表与错误。
func (s *Store) ListExpiredMedia(cutOffUTC string, limit int) ([]MessageMedia, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	rows, err := s.db.Query(`SELECT id, message_id, relative_path, media_kind, mime, size, sha256, original_name,
		thumb_relative_path, thumb_mime, created_at
		FROM message_media WHERE created_at < ? ORDER BY created_at ASC LIMIT ?`, cutOffUTC, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]MessageMedia, 0)
	for rows.Next() {
		var m MessageMedia
		if err := rows.Scan(&m.ID, &m.MessageID, &m.RelativePath, &m.MediaKind, &m.Mime, &m.Size, &m.SHA256,
			&m.OriginalName, &m.ThumbRelativePath, &m.ThumbMime, &m.CreatedAt); err != nil {
			return nil, err
		}
		list = append(list, m)
	}
	return list, rows.Err()
}

// DeleteMessageMediaRecord 按媒体记录 ID 删除数据库记录（物理文件由调用方在确认无引用后删除）。
//
// 参数：id 为媒体记录 ID。
// 返回值：删除失败返回 error。
func (s *Store) DeleteMessageMediaRecord(id int64) error {
	_, err := s.db.Exec(`DELETE FROM message_media WHERE id=?`, id)
	return err
}

// CountMediaPathRefs 统计仍引用指定相对路径的媒体记录数（含缩略图路径），用于安全删除去重后的物理文件。
//
// 参数：relPath 为相对媒体根目录路径。
// 返回值：引用条数与错误。
func (s *Store) CountMediaPathRefs(relPath string) (int, error) {
	if relPath == "" {
		return 0, nil
	}
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM message_media WHERE relative_path=? OR thumb_relative_path=?`, relPath, relPath).Scan(&n)
	return n, err
}

// MediaStorageSummary 统计数据库中的媒体记录数量、逻辑大小、最早与最新创建时间（用于设置页存储治理卡片）。
//
// 参数：无。
// 返回值：记录数、总字节数、最早与最新创建时间（无记录时为空串）及错误。
func (s *Store) MediaStorageSummary() (count int, totalBytes int64, oldest, newest string, err error) {
	err = s.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(size), 0), COALESCE(MIN(created_at), ''), COALESCE(MAX(created_at), '') FROM message_media`).
		Scan(&count, &totalBytes, &oldest, &newest)
	return count, totalBytes, oldest, newest, err
}

// SetMessageMediaThumb 更新媒体记录的缩略图路径与 MIME（用于视频首帧缩略图）。
//
// 参数：messageID 为消息 ID；path 为缩略图相对路径；mime 为缩略图 MIME。
// 返回值：更新失败返回 error。
func (s *Store) SetMessageMediaThumb(messageID int64, path, mime string) error {
	_, err := s.db.Exec(`UPDATE message_media SET thumb_relative_path=?, thumb_mime=? WHERE message_id=?`, path, mime, messageID)
	return err
}
