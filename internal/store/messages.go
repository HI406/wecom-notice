package store

import (
	"database/sql"
	"fmt"
	"strings"
)

// InsertMessage 插入一条收发消息记录。
//
// 参数：m 为消息内容（CreatedAt 为空时自动填当前时间）。
// 返回值：新记录 ID；插入失败返回 error。
func (s *Store) InsertMessage(m *Message) (int64, error) {
	if m.CreatedAt == "" {
		m.CreatedAt = nowUTC()
	}
	res, err := s.db.Exec(`INSERT INTO messages(bot_id, direction, msg_type, sender, content, media_id, source, source_label, source_ip, source_user_agent, status, error, reply_to, extra, created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		m.BotID, m.Direction, m.MsgType, m.Sender, m.Content, m.MediaID, m.Source, m.SourceLabel, m.SourceIP, m.SourceUserAgent, m.Status, m.Error, m.ReplyTo, m.Extra, m.CreatedAt)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	m.ID = id
	return id, nil
}

// ListMessages 按过滤条件分页查询消息（按 ID 倒序），并附带入站消息的最新投递状态。
//
// 参数：f 为查询过滤条件。
// 返回值：消息列表、总条数与错误。
func (s *Store) ListMessages(f MessageFilter) ([]Message, int, error) {
	if f.Page < 1 {
		f.Page = 1
	}
	if f.Size < 1 || f.Size > 100 {
		f.Size = 20
	}
	where := []string{"1=1"}
	args := []any{}
	if f.Query != "" {
		// 搜索同时覆盖消息内容、对方、来源说明与来源 IP，方便按推送令牌或来源地址审计。
		where = append(where, "(m.content LIKE ? ESCAPE '\\' OR m.sender LIKE ? ESCAPE '\\' OR m.source_label LIKE ? ESCAPE '\\' OR m.source_ip LIKE ? ESCAPE '\\')")
		escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(f.Query)
		like := "%" + escaped + "%"
		args = append(args, like, like, like, like)
	}
	if f.Direction == "in" || f.Direction == "out" {
		where = append(where, "m.direction = ?")
		args = append(args, f.Direction)
	}
	if f.BotID > 0 {
		where = append(where, "m.bot_id = ?")
		args = append(args, f.BotID)
	}
	if len(f.BotIDs) > 0 {
		ph := make([]string, len(f.BotIDs))
		for i, id := range f.BotIDs {
			ph[i] = "?"
			args = append(args, id)
		}
		where = append(where, "m.bot_id IN ("+strings.Join(ph, ",")+")")
	}
	if f.From != "" {
		where = append(where, "m.created_at >= ?")
		args = append(args, f.From)
	}
	if f.To != "" {
		where = append(where, "m.created_at <= ?")
		args = append(args, f.To)
	}
	if f.Type != "" {
		where = append(where, "m.msg_type = ?")
		args = append(args, f.Type)
	}
	if f.Source != "" {
		where = append(where, "m.source = ?")
		args = append(args, f.Source)
	}
	if f.HasMedia {
		where = append(where, "EXISTS (SELECT 1 FROM message_media mm2 WHERE mm2.message_id = m.id)")
	}
	clause := strings.Join(where, " AND ")

	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM messages m WHERE `+clause, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("统计消息失败: %w", err)
	}

	offset := (f.Page - 1) * f.Size
	queryArgs := append(append([]any{}, args...), f.Size, offset)
	rows, err := s.db.Query(`SELECT m.id, m.bot_id, m.direction, m.msg_type, m.sender, m.content, m.media_id,
		m.source, m.source_label, m.source_ip, m.source_user_agent, m.status, m.error, m.reply_to, m.extra, m.created_at, m.media_expired,
		COALESCE(b.route_suffix, ''), COALESCE(b.name, ''),
		CASE WHEN mm.id IS NULL THEN 0 ELSE 1 END, COALESCE(mm.mime, ''), COALESCE(mm.size, 0),
		COALESCE(d.status, ''), COALESCE(d.last_error, ''), COALESCE(d.id, 0), COALESCE(d.attempts, 0)
		FROM messages m
		LEFT JOIN bots b ON b.id = m.bot_id
		LEFT JOIN message_media mm ON mm.message_id = m.id
		LEFT JOIN webhook_deliveries d ON d.id = (
			SELECT d2.id FROM webhook_deliveries d2 WHERE d2.message_id = m.id ORDER BY d2.id DESC LIMIT 1
		)
		WHERE `+clause+` ORDER BY m.id DESC LIMIT ? OFFSET ?`, queryArgs...)
	if err != nil {
		return nil, 0, fmt.Errorf("查询消息失败: %w", err)
	}
	defer rows.Close()
	list := make([]Message, 0)
	for rows.Next() {
		var m Message
		var hasMedia, mediaExpired int
		if err := rows.Scan(&m.ID, &m.BotID, &m.Direction, &m.MsgType, &m.Sender, &m.Content, &m.MediaID,
			&m.Source, &m.SourceLabel, &m.SourceIP, &m.SourceUserAgent, &m.Status, &m.Error, &m.ReplyTo, &m.Extra, &m.CreatedAt, &mediaExpired,
			&m.BotRoute, &m.BotName, &hasMedia, &m.MediaMime, &m.MediaSize,
			&m.DeliveryStatus, &m.DeliveryError, &m.DeliveryID, &m.DeliveryTries); err != nil {
			return nil, 0, err
		}
		m.HasMedia = hasMedia != 0
		m.MediaExpired = mediaExpired != 0
		list = append(list, m)
	}
	return list, total, rows.Err()
}

// ListMessagesSince 按游标拉取 ID 大于 afterID 的消息（升序），供后端轮询 API 使用。
//
// 参数：afterID 为游标（不含）；limit 为条数上限；direction 可为空、in、out；botID 为 0 表示不按机器人过滤。
// 返回值：消息列表（含机器人路由与名称）与错误。
func (s *Store) ListMessagesSince(afterID int64, limit int, direction string, botID int64) ([]Message, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	args := []any{afterID}
	clause := "m.id > ?"
	if direction == "in" || direction == "out" {
		clause += " AND m.direction = ?"
		args = append(args, direction)
	}
	if botID > 0 {
		clause += " AND m.bot_id = ?"
		args = append(args, botID)
	}
	args = append(args, limit)
	rows, err := s.db.Query(`SELECT m.id, m.bot_id, m.direction, m.msg_type, m.sender, m.content, m.media_id,
		m.source, m.source_label, m.source_ip, m.source_user_agent, m.status, m.error, m.reply_to, m.extra, m.created_at, m.media_expired,
		COALESCE(b.route_suffix, ''), COALESCE(b.name, ''),
		CASE WHEN mm.id IS NULL THEN 0 ELSE 1 END, COALESCE(mm.mime, ''), COALESCE(mm.size, 0),
		COALESCE(mm.original_name, ''), CASE WHEN COALESCE(mm.thumb_relative_path, '') <> '' THEN 1 ELSE 0 END
		FROM messages m
		LEFT JOIN bots b ON b.id = m.bot_id
		LEFT JOIN message_media mm ON mm.message_id = m.id
		WHERE `+clause+` ORDER BY m.id ASC LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]Message, 0)
	for rows.Next() {
		var m Message
		var hasMedia, mediaExpired, hasThumb int
		if err := rows.Scan(&m.ID, &m.BotID, &m.Direction, &m.MsgType, &m.Sender, &m.Content, &m.MediaID,
			&m.Source, &m.SourceLabel, &m.SourceIP, &m.SourceUserAgent, &m.Status, &m.Error, &m.ReplyTo, &m.Extra, &m.CreatedAt, &mediaExpired,
			&m.BotRoute, &m.BotName, &hasMedia, &m.MediaMime, &m.MediaSize, &m.MediaOriginalName, &hasThumb); err != nil {
			return nil, err
		}
		m.HasMedia = hasMedia != 0
		m.MediaExpired = mediaExpired != 0
		m.MediaHasThumb = hasThumb != 0
		list = append(list, m)
	}
	return list, rows.Err()
}

// ListRecentMessages 返回最近 limit 条消息（全部机器人）。
//
// 参数：limit 为条数上限。
// 返回值：消息列表与错误。
func (s *Store) ListRecentMessages(limit int) ([]Message, error) {
	return s.ListRecentMessagesForBot(limit, 0)
}

// ListRecentMessagesForBot 返回指定机器人最近 limit 条消息；botID 为 0 表示全部机器人。
//
// 参数：limit 为条数上限；botID 为机器人 ID 或 0。
// 返回值：消息列表与错误。
func (s *Store) ListRecentMessagesForBot(limit int, botID int64) ([]Message, error) {
	if limit <= 0 || limit > 50 {
		limit = 5
	}
	f := MessageFilter{Page: 1, Size: limit, BotID: botID}
	list, _, err := s.ListMessages(f)
	return list, err
}

// CountMessagesSince 统计指定方向、创建时间不早于 since 的消息数（全部机器人）。
//
// 参数：direction 为 in/out；since 为 RFC3339 时间下界。
// 返回值：数量与错误。
func (s *Store) CountMessagesSince(direction, since string) (int, error) {
	return s.CountMessagesSinceForBot(direction, since, 0)
}

// CountMessagesSinceForBot 统计指定机器人在 since 之后的消息数；botID 为 0 表示全部机器人。
//
// 参数：direction 为 in/out；since 为 RFC3339 时间下界；botID 为机器人 ID 或 0。
// 返回值：数量与错误。
func (s *Store) CountMessagesSinceForBot(direction, since string, botID int64) (int, error) {
	var n int
	if botID > 0 {
		err := s.db.QueryRow(`SELECT COUNT(*) FROM messages WHERE direction=? AND created_at>=? AND bot_id=?`,
			direction, since, botID).Scan(&n)
		return n, err
	}
	err := s.db.QueryRow(`SELECT COUNT(*) FROM messages WHERE direction=? AND created_at>=?`, direction, since).Scan(&n)
	return n, err
}

// CountAllMessages 统计指定方向的消息总数（全部机器人）。
//
// 参数：direction 为 in/out。
// 返回值：数量与错误。
func (s *Store) CountAllMessages(direction string) (int, error) {
	return s.CountAllMessagesForBot(direction, 0)
}

// CountAllMessagesForBot 统计指定机器人指定方向的消息总数；botID 为 0 表示全部机器人。
//
// 参数：direction 为 in/out；botID 为机器人 ID 或 0。
// 返回值：数量与错误。
func (s *Store) CountAllMessagesForBot(direction string, botID int64) (int, error) {
	var n int
	if botID > 0 {
		err := s.db.QueryRow(`SELECT COUNT(*) FROM messages WHERE direction=? AND bot_id=?`, direction, botID).Scan(&n)
		return n, err
	}
	err := s.db.QueryRow(`SELECT COUNT(*) FROM messages WHERE direction=?`, direction).Scan(&n)
	return n, err
}

// CountMessagesByBot 统计指定机器人的全部消息条数（收发合计）。
//
// 参数：botID 为机器人 ID。
// 返回值：数量与查询错误。
func (s *Store) CountMessagesByBot(botID int64) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM messages WHERE bot_id=?`, botID).Scan(&n)
	return n, err
}

// LastInboundMessage 返回最近一条入站消息（全部机器人）。
//
// 参数：无。
// 返回值：消息；没有入站消息时返回 sql.ErrNoRows。
func (s *Store) LastInboundMessage() (*Message, error) {
	return s.LastInboundMessageForBot(0)
}

// LastInboundMessageForBot 返回指定机器人最近一条入站消息；botID 为 0 表示全部机器人。
//
// 参数：botID 为机器人 ID 或 0。
// 返回值：消息；没有入站消息时返回 sql.ErrNoRows。
func (s *Store) LastInboundMessageForBot(botID int64) (*Message, error) {
	m := &Message{}
	query := `SELECT m.id, m.bot_id, m.direction, m.msg_type, m.sender, m.content, m.media_id,
		m.source, m.source_label, m.source_ip, m.source_user_agent, m.status, m.error, m.reply_to, m.extra, m.created_at, m.media_expired,
		COALESCE(b.route_suffix, ''), COALESCE(b.name, ''),
		CASE WHEN mm.id IS NULL THEN 0 ELSE 1 END, COALESCE(mm.mime, ''), COALESCE(mm.size, 0)
		FROM messages m
		LEFT JOIN bots b ON b.id = m.bot_id
		LEFT JOIN message_media mm ON mm.message_id = m.id
		WHERE m.direction='in'`
	args := []any{}
	if botID > 0 {
		query += ` AND m.bot_id=?`
		args = append(args, botID)
	}
	query += ` ORDER BY m.id DESC LIMIT 1`
	var hasMedia, mediaExpired int
	err := s.db.QueryRow(query, args...).Scan(&m.ID, &m.BotID, &m.Direction, &m.MsgType, &m.Sender, &m.Content, &m.MediaID,
		&m.Source, &m.SourceLabel, &m.SourceIP, &m.SourceUserAgent, &m.Status, &m.Error, &m.ReplyTo, &m.Extra, &m.CreatedAt, &mediaExpired, &m.BotRoute, &m.BotName,
		&hasMedia, &m.MediaMime, &m.MediaSize)
	if err != nil {
		return nil, err
	}
	m.HasMedia = hasMedia != 0
	m.MediaExpired = mediaExpired != 0
	return m, nil
}

// GetMessage 按 ID 查询消息（附机器人路由与名称）。
//
// 参数：id 为消息 ID。
// 返回值：消息；不存在返回 sql.ErrNoRows。
func (s *Store) GetMessage(id int64) (*Message, error) {
	m := &Message{}
	var hasMedia, mediaExpired int
	err := s.db.QueryRow(`SELECT m.id, m.bot_id, m.direction, m.msg_type, m.sender, m.content, m.media_id,
		m.source, m.source_label, m.source_ip, m.source_user_agent, m.status, m.error, m.reply_to, m.extra, m.created_at, m.media_expired,
		COALESCE(b.route_suffix, ''), COALESCE(b.name, ''),
		CASE WHEN mm.id IS NULL THEN 0 ELSE 1 END, COALESCE(mm.mime, ''), COALESCE(mm.size, 0)
		FROM messages m
		LEFT JOIN bots b ON b.id = m.bot_id
		LEFT JOIN message_media mm ON mm.message_id = m.id
		WHERE m.id=?`, id).
		Scan(&m.ID, &m.BotID, &m.Direction, &m.MsgType, &m.Sender, &m.Content, &m.MediaID,
			&m.Source, &m.SourceLabel, &m.SourceIP, &m.SourceUserAgent, &m.Status, &m.Error, &m.ReplyTo, &m.Extra, &m.CreatedAt, &mediaExpired, &m.BotRoute, &m.BotName,
			&hasMedia, &m.MediaMime, &m.MediaSize)
	if err != nil {
		return nil, err
	}
	m.HasMedia = hasMedia != 0
	m.MediaExpired = mediaExpired != 0
	return m, nil
}

// UpdateMessageOutbound 更新异步生成的出站消息内容、类型、扩展信息与状态（用于 AI 自动回复完成后回写）。
//
// 参数：id 为消息 ID；msgType 为最终消息类型；content 为最终内容；extra 为扩展信息 JSON；status 为新状态；errMsg 为错误原因。
// 返回值：更新失败返回 error。
func (s *Store) UpdateMessageOutbound(id int64, msgType, content, extra, status, errMsg string) error {
	_, err := s.db.Exec(`UPDATE messages SET msg_type=?, content=?, extra=?, status=?, error=? WHERE id=?`,
		msgType, content, extra, status, errMsg, id)
	return err
}

// UpdateMessageStatus 更新消息的发送状态与错误原因（用于异步自动回复发送完成后回写）。
//
// 参数：id 为消息 ID；status 为 new 状态（sent/failed 等）；errMsg 为错误原因（成功时为空）。
// 返回值：更新失败返回 error。
func (s *Store) UpdateMessageStatus(id int64, status, errMsg string) error {
	_, err := s.db.Exec(`UPDATE messages SET status=?, error=? WHERE id=?`, status, errMsg, id)
	return err
}

// FindKeywordReplyByInbound 查询某条入站消息触发的最新一条关键词自动回复消息。
//
// 参数：inboundID 为入站消息 ID。
// 返回值：自动回复消息；不存在返回 sql.ErrNoRows。
func (s *Store) FindKeywordReplyByInbound(inboundID int64) (*Message, error) {
	m := &Message{}
	err := s.db.QueryRow(`SELECT id, bot_id, direction, msg_type, sender, content, media_id, source, source_label, source_ip, source_user_agent, status, error, reply_to, extra, created_at
		FROM messages WHERE reply_to=? AND source='keyword' ORDER BY id DESC LIMIT 1`, inboundID).
		Scan(&m.ID, &m.BotID, &m.Direction, &m.MsgType, &m.Sender, &m.Content, &m.MediaID,
			&m.Source, &m.SourceLabel, &m.SourceIP, &m.SourceUserAgent, &m.Status, &m.Error, &m.ReplyTo, &m.Extra, &m.CreatedAt)
	if err != nil {
		return nil, err
	}
	return m, nil
}

// GetWebhookByBot 查询机器人的出站 webhook 配置。
//
// 参数：botID 为机器人 ID。
// 返回值：配置；未配置时返回 sql.ErrNoRows。
func (s *Store) GetWebhookByBot(botID int64) (*OutboundWebhook, error) {
	w := &OutboundWebhook{}
	var enabled int
	err := s.db.QueryRow(`SELECT id, bot_id, url, secret_enc, enabled, created_at, updated_at FROM outbound_webhooks WHERE bot_id=?`, botID).
		Scan(&w.ID, &w.BotID, &w.URL, &w.SecretEnc, &enabled, &w.CreatedAt, &w.UpdatedAt)
	if err != nil {
		return nil, err
	}
	w.Enabled = enabled != 0
	return w, nil
}

// UpsertWebhook 保存机器人的出站 webhook 配置。
//
// 参数：w 为配置（按 BotID 唯一）。
// 返回值：保存后的配置或错误。
func (s *Store) UpsertWebhook(w *OutboundWebhook) (*OutboundWebhook, error) {
	now := nowUTC()
	enabled := 0
	if w.Enabled {
		enabled = 1
	}
	_, err := s.db.Exec(`INSERT INTO outbound_webhooks(bot_id, url, secret_enc, enabled, created_at, updated_at)
		VALUES(?,?,?,?,?,?)
		ON CONFLICT(bot_id) DO UPDATE SET url=excluded.url, secret_enc=excluded.secret_enc, enabled=excluded.enabled, updated_at=excluded.updated_at`,
		w.BotID, w.URL, w.SecretEnc, enabled, now, now)
	if err != nil {
		return nil, err
	}
	return s.GetWebhookByBot(w.BotID)
}

// CreateDelivery 创建一条投递记录。
//
// 参数：messageID 为消息 ID；webhookID 为 webhook 配置 ID。
// 返回值：新记录 ID 或错误。
func (s *Store) CreateDelivery(messageID, webhookID int64) (int64, error) {
	now := nowUTC()
	res, err := s.db.Exec(`INSERT INTO webhook_deliveries(message_id, webhook_id, status, attempts, created_at, updated_at)
		VALUES(?,?,'pending',0,?,?)`, messageID, webhookID, now, now)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// UpdateDelivery 更新投递记录的状态、尝试次数与最后结果。
//
// 参数：id 为投递 ID；status 为状态；attempts 为尝试次数；statusCode 为最后 HTTP 状态码；lastErr 为最后错误。
// 返回值：更新失败返回 error。
func (s *Store) UpdateDelivery(id int64, status string, attempts int, statusCode int, lastErr string) error {
	_, err := s.db.Exec(`UPDATE webhook_deliveries SET status=?, attempts=?, last_status_code=?, last_error=?, updated_at=? WHERE id=?`,
		status, attempts, statusCode, lastErr, nowUTC(), id)
	return err
}

// GetDelivery 按 ID 查询投递记录。
//
// 参数：id 为投递 ID。
// 返回值：投递记录；不存在返回 sql.ErrNoRows。
func (s *Store) GetDelivery(id int64) (*Delivery, error) {
	d := &Delivery{}
	err := s.db.QueryRow(`SELECT id, message_id, webhook_id, status, attempts, last_status_code, last_error, created_at, updated_at
		FROM webhook_deliveries WHERE id=?`, id).
		Scan(&d.ID, &d.MessageID, &d.WebhookID, &d.Status, &d.Attempts, &d.LastStatusCode, &d.LastError, &d.CreatedAt, &d.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return d, nil
}

// ListDeliveries 返回最近的投递记录（按 ID 倒序），附带消息内容摘要。
//
// 参数：limit 为条数上限（默认 50，最大 200）。
// 返回值：投递记录列表与错误。
func (s *Store) ListDeliveries(limit int) ([]Delivery, error) {
	return s.ListDeliveriesForBot(limit, 0)
}

// ListDeliveriesForBot 返回指定机器人最近的投递记录；botID 为 0 表示全部机器人。
//
// 参数：limit 为条数上限（默认 50，最大 200）；botID 为机器人 ID 或 0。
// 返回值：投递记录列表与错误。
func (s *Store) ListDeliveriesForBot(limit int, botID int64) ([]Delivery, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	query := `SELECT d.id, d.message_id, d.webhook_id, d.status, d.attempts, d.last_status_code, d.last_error,
		d.created_at, d.updated_at, COALESCE(m.content,''), COALESCE(m.sender,'')
		FROM webhook_deliveries d LEFT JOIN messages m ON m.id = d.message_id`
	args := []any{}
	if botID > 0 {
		query += ` WHERE m.bot_id = ?`
		args = append(args, botID)
	}
	query += ` ORDER BY d.id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]Delivery, 0)
	for rows.Next() {
		var d Delivery
		if err := rows.Scan(&d.ID, &d.MessageID, &d.WebhookID, &d.Status, &d.Attempts, &d.LastStatusCode, &d.LastError,
			&d.CreatedAt, &d.UpdatedAt, &d.MessageContent, &d.MessageSender); err != nil {
			return nil, err
		}
		list = append(list, d)
	}
	return list, rows.Err()
}

// CreateAPIToken 保存一个 API Token 哈希。
//
// 参数：name 为用途名称；kind 为类型（read）；tokenHash 为哈希；hint 为脱敏提示；botID 为作用域机器人（0 表示全部）。
// 返回值：创建后的记录或错误。
func (s *Store) CreateAPIToken(name, kind, tokenHash, hint string, botID int64) (*APIToken, error) {
	return s.CreateAPITokenWithExpiry(name, kind, tokenHash, hint, botID, "")
}

// CreateAPITokenWithExpiry 保存带过期时间的 API Token 哈希（expiresAt 为空表示永不过期）。
//
// 参数：name/kind/tokenHash/hint/botID 同 CreateAPIToken；expiresAt 为 RFC3339 UTC 过期时间或空串。
// 返回值：创建后的记录或错误。
func (s *Store) CreateAPITokenWithExpiry(name, kind, tokenHash, hint string, botID int64, expiresAt string) (*APIToken, error) {
	now := nowUTC()
	res, err := s.db.Exec(`INSERT INTO api_tokens(name, kind, token_hash, token_hint, bot_id, created_at, expires_at) VALUES(?,?,?,?,?,?,?)`,
		name, kind, tokenHash, hint, botID, now, expiresAt)
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return &APIToken{ID: id, Name: name, Kind: kind, TokenHash: tokenHash, TokenHint: hint, BotID: botID, CreatedAt: now, ExpiresAt: expiresAt}, nil
}

// ListAPITokens 返回指定类型的 API Token 列表（附带作用域机器人名称与路由）。
//
// 参数：kind 为类型（read）。
// 返回值：Token 列表与错误。
func (s *Store) ListAPITokens(kind string) ([]APIToken, error) {
	rows, err := s.db.Query(`SELECT t.id, t.name, t.kind, t.token_hash, t.token_hint, t.bot_id,
		COALESCE(b.route_suffix, ''), COALESCE(b.name, ''), t.created_at, t.last_used_at, t.expires_at
		FROM api_tokens t LEFT JOIN bots b ON b.id = t.bot_id
		WHERE t.kind=? ORDER BY t.id DESC`, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]APIToken, 0)
	for rows.Next() {
		var t APIToken
		if err := rows.Scan(&t.ID, &t.Name, &t.Kind, &t.TokenHash, &t.TokenHint, &t.BotID,
			&t.BotRoute, &t.BotName, &t.CreatedAt, &t.LastUsedAt, &t.ExpiresAt); err != nil {
			return nil, err
		}
		list = append(list, t)
	}
	return list, rows.Err()
}

// ListAPITokensByBot 返回指定作用域机器人的 API Token 列表；botID 为 0 时返回全部。
//
// 参数：kind 为类型（read）；botID 为作用域机器人 ID 或 0。
// 返回值：Token 列表与错误。
func (s *Store) ListAPITokensByBot(kind string, botID int64) ([]APIToken, error) {
	all, err := s.ListAPITokens(kind)
	if err != nil {
		return nil, err
	}
	if botID <= 0 {
		return all, nil
	}
	filtered := make([]APIToken, 0, len(all))
	for _, t := range all {
		if t.BotID == botID {
			filtered = append(filtered, t)
		}
	}
	return filtered, nil
}

// DeleteAPIToken 删除指定 API Token。
//
// 参数：id 为 Token 记录 ID。
// 返回值：删除失败返回 error。
func (s *Store) DeleteAPIToken(id int64) error {
	_, err := s.db.Exec(`DELETE FROM api_tokens WHERE id=?`, id)
	return err
}

// FindAPIToken 按哈希查找 API Token。
//
// 参数：kind 为类型；tokenHash 为哈希。
// 返回值：Token 记录（含作用域 BotID）；不存在返回 sql.ErrNoRows。
func (s *Store) FindAPIToken(kind, tokenHash string) (*APIToken, error) {
	t := &APIToken{}
	err := s.db.QueryRow(`SELECT id, name, kind, token_hash, token_hint, bot_id, created_at, last_used_at, expires_at
		FROM api_tokens WHERE kind=? AND token_hash=?`, kind, tokenHash).
		Scan(&t.ID, &t.Name, &t.Kind, &t.TokenHash, &t.TokenHint, &t.BotID, &t.CreatedAt, &t.LastUsedAt, &t.ExpiresAt)
	if err != nil {
		return nil, err
	}
	return t, nil
}

// TouchAPIToken 更新 API Token 的最近使用时间。
//
// 参数：id 为 Token 记录 ID。
// 返回值：更新失败返回 error。
func (s *Store) TouchAPIToken(id int64) error {
	_, err := s.db.Exec(`UPDATE api_tokens SET last_used_at=? WHERE id=?`, nowUTC(), id)
	return err
}

// ensure sql import used even if future edits remove direct usage.
var _ = sql.ErrNoRows
