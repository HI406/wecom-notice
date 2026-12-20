package store

import (
	"database/sql"
	"strings"
)

// DefaultRouteSuffix 是默认机器人推送路径后缀（兼容 WeComchan 的 /notify 习惯）。
const DefaultRouteSuffix = "notify"

// botColumns 是查询机器人的统一列顺序，供 scanBotFrom 扫描。
const botColumns = `id, name, route_suffix, corpid, corpsecret_enc, agentid,
	callback_token, callback_aeskey_enc, receive_id, touser, toparty, totag,
	sendkey_hash, sendkey_hint, enabled, token_verified_at, callback_verified_at,
	test_sent_at, deleted_at, created_at, updated_at, captcha_extract_enabled`

// rowScanner 抽象 *sql.Row 与 *sql.Rows 的 Scan 方法，便于复用扫描逻辑。
type rowScanner interface {
	Scan(dest ...any) error
}

// EnsureDefaultBot 确保数据库中存在一个未删除的可用机器人配置；不存在时创建。
//
// 参数：无。
// 返回值：默认机器人；创建或查询失败返回 error。
func (s *Store) EnsureDefaultBot() (*Bot, error) {
	bot, err := s.GetDefaultBot()
	if err == nil {
		return bot, nil
	}
	if !isNoRows(err) {
		return nil, err
	}
	now := nowUTC()
	_, err = s.db.Exec(`INSERT INTO bots(name, route_suffix, touser, enabled, created_at, updated_at)
		VALUES(?,?,?,1,?,?)`, "默认机器人", DefaultRouteSuffix, "@all", now, now)
	if err != nil {
		return nil, err
	}
	return s.GetDefaultBot()
}

// GetDefaultBot 返回最早创建的未删除机器人。
//
// 参数：无。
// 返回值：机器人配置；不存在返回 sql.ErrNoRows。
func (s *Store) GetDefaultBot() (*Bot, error) {
	return s.scanBot(s.db.QueryRow(`SELECT ` + botColumns + ` FROM bots
		WHERE deleted_at='' ORDER BY id ASC LIMIT 1`))
}

// GetBotByID 按 ID 查询机器人（包含已软删除的记录，供历史消息/投递记录使用）。
//
// 参数：id 为机器人 ID。
// 返回值：机器人配置；不存在返回 sql.ErrNoRows。
func (s *Store) GetBotByID(id int64) (*Bot, error) {
	return s.scanBot(s.db.QueryRow(`SELECT `+botColumns+` FROM bots WHERE id=?`, id))
}

// GetActiveBotByID 按 ID 查询未软删除的机器人。
//
// 参数：id 为机器人 ID。
// 返回值：机器人配置；不存在或已删除返回 sql.ErrNoRows。
func (s *Store) GetActiveBotByID(id int64) (*Bot, error) {
	return s.scanBot(s.db.QueryRow(`SELECT `+botColumns+` FROM bots WHERE id=? AND deleted_at=''`, id))
}

// GetBotByRoute 按路由后缀查询未软删除的机器人。
//
// 参数：route 为路由后缀。
// 返回值：机器人配置；不存在或已删除返回 sql.ErrNoRows。
func (s *Store) GetBotByRoute(route string) (*Bot, error) {
	return s.scanBot(s.db.QueryRow(`SELECT `+botColumns+` FROM bots WHERE route_suffix=? AND deleted_at=''`, route))
}

// ListBots 返回全部未软删除的机器人（按 ID 升序，最早创建的为默认机器人）。
//
// 参数：无。
// 返回值：机器人列表与查询错误。
func (s *Store) ListBots() ([]Bot, error) {
	rows, err := s.db.Query(`SELECT ` + botColumns + ` FROM bots WHERE deleted_at='' ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]Bot, 0)
	for rows.Next() {
		b, err := scanBotFrom(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, *b)
	}
	return list, rows.Err()
}

// CountActiveBots 统计未软删除的机器人数量。
//
// 参数：无。
// 返回值：数量与查询错误。
func (s *Store) CountActiveBots() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM bots WHERE deleted_at=''`).Scan(&n)
	return n, err
}

// CreateBot 新建一个机器人配置（Name/RouteSuffix/ToUser 等由调用方校验并填充）。
//
// 参数：b 为机器人配置；CreatedAt/UpdatedAt 为空时自动填当前时间。
// 返回值：创建后的机器人（含自增 ID）与错误。
func (s *Store) CreateBot(b *Bot) (*Bot, error) {
	if b.CreatedAt == "" {
		b.CreatedAt = nowUTC()
	}
	if b.UpdatedAt == "" {
		b.UpdatedAt = b.CreatedAt
	}
	enabled := 0
	if b.Enabled {
		enabled = 1
	}
	captcha := 0
	if b.CaptchaExtractEnabled {
		captcha = 1
	}
	res, err := s.db.Exec(`INSERT INTO bots(name, route_suffix, corpid, corpsecret_enc, agentid,
		callback_token, callback_aeskey_enc, receive_id, touser, toparty, totag, enabled, created_at, updated_at, captcha_extract_enabled)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		b.Name, b.RouteSuffix, b.CorpID, b.CorpSecretEnc, b.AgentID,
		b.CallbackToken, b.CallbackAESKeyEnc, b.ReceiveID, b.ToUser, b.ToParty, b.ToTag,
		enabled, b.CreatedAt, b.UpdatedAt, captcha)
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return s.GetBotByID(id)
}

// scanBot 将单行查询结果扫描为 Bot。
//
// 参数：row 为单行查询结果。
// 返回值：机器人配置与扫描错误。
func (s *Store) scanBot(row *sql.Row) (*Bot, error) {
	return scanBotFrom(row)
}

// scanBotFrom 将任意行扫描器结果扫描为 Bot。
//
// 参数：row 为 *sql.Row 或 *sql.Rows。
// 返回值：机器人配置与扫描错误。
func scanBotFrom(row rowScanner) (*Bot, error) {
	b := &Bot{}
	var enabled, captcha int
	err := row.Scan(&b.ID, &b.Name, &b.RouteSuffix, &b.CorpID, &b.CorpSecretEnc, &b.AgentID,
		&b.CallbackToken, &b.CallbackAESKeyEnc, &b.ReceiveID, &b.ToUser, &b.ToParty, &b.ToTag,
		&b.SendKeyHash, &b.SendKeyHint, &enabled, &b.TokenVerifiedAt, &b.CallbackVerifiedAt,
		&b.TestSentAt, &b.DeletedAt, &b.CreatedAt, &b.UpdatedAt, &captcha)
	if err != nil {
		return nil, err
	}
	b.Enabled = enabled != 0
	b.CaptchaExtractEnabled = captcha != 0
	return b, nil
}

// UpdateBot 更新机器人配置（不包含 sendkey 字段，sendkey 由专门方法更新）。
//
// 参数：b 为待更新的机器人配置。
// 返回值：更新失败返回 error。
func (s *Store) UpdateBot(b *Bot) error {
	enabled := 0
	if b.Enabled {
		enabled = 1
	}
	captcha := 0
	if b.CaptchaExtractEnabled {
		captcha = 1
	}
	b.UpdatedAt = nowUTC()
	_, err := s.db.Exec(`UPDATE bots SET name=?, route_suffix=?, corpid=?, corpsecret_enc=?, agentid=?,
		callback_token=?, callback_aeskey_enc=?, receive_id=?, touser=?, toparty=?, totag=?,
		token_verified_at=?, callback_verified_at=?, test_sent_at=?, enabled=?, updated_at=?, captcha_extract_enabled=? WHERE id=?`,
		b.Name, b.RouteSuffix, b.CorpID, b.CorpSecretEnc, b.AgentID, b.CallbackToken, b.CallbackAESKeyEnc,
		b.ReceiveID, b.ToUser, b.ToParty, b.ToTag, b.TokenVerifiedAt, b.CallbackVerifiedAt, b.TestSentAt,
		enabled, b.UpdatedAt, captcha, b.ID)
	return err
}

// SoftDeleteBot 软删除机器人并禁用发送：保留历史消息外键与路由占用，列表与发送/回调不再命中。
//
// 参数：id 为机器人 ID。
// 返回值：更新失败返回 error。
func (s *Store) SoftDeleteBot(id int64) error {
	now := nowUTC()
	_, err := s.db.Exec(`UPDATE bots SET deleted_at=?, enabled=0, updated_at=? WHERE id=? AND deleted_at=''`,
		now, now, id)
	return err
}

// RouteExists 判断路由后缀是否已被占用（包含已软删除机器人，避免旧回调地址误命中新机器人）。
//
// 参数：route 为路由后缀；excludeID 为排除的机器人 ID（新建时传 0）。
// 返回值：存在返回 true；查询失败返回 error。
func (s *Store) RouteExists(route string, excludeID int64) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM bots WHERE route_suffix=? AND id<>?`, route, excludeID).Scan(&n)
	return n > 0, err
}

// UpdateBotSendKey 更新发送口令的哈希与脱敏提示。
//
// 参数：botID 为机器人 ID；hash 为口令 SHA-256；hint 为脱敏提示（前 6 位）。
// 返回值：更新失败返回 error。
func (s *Store) UpdateBotSendKey(botID int64, hash, hint string) error {
	_, err := s.db.Exec(`UPDATE bots SET sendkey_hash=?, sendkey_hint=?, updated_at=? WHERE id=?`,
		hash, hint, nowUTC(), botID)
	return err
}

// SetBotTokenVerifiedAt 记录机器人凭据验证成功时间。
//
// 参数：botID 为机器人 ID；ts 为 RFC3339 时间。
// 返回值：更新失败返回 error。
func (s *Store) SetBotTokenVerifiedAt(botID int64, ts string) error {
	_, err := s.db.Exec(`UPDATE bots SET token_verified_at=?, updated_at=? WHERE id=?`, ts, nowUTC(), botID)
	return err
}

// SetBotCallbackVerifiedAt 记录机器人回调验证通过时间。
//
// 参数：botID 为机器人 ID；ts 为 RFC3339 时间。
// 返回值：更新失败返回 error。
func (s *Store) SetBotCallbackVerifiedAt(botID int64, ts string) error {
	_, err := s.db.Exec(`UPDATE bots SET callback_verified_at=?, updated_at=? WHERE id=?`, ts, nowUTC(), botID)
	return err
}

// SetBotTestSentAt 记录机器人最近一次测试消息发送时间。
//
// 参数：botID 为机器人 ID；ts 为 RFC3339 时间。
// 返回值：更新失败返回 error。
func (s *Store) SetBotTestSentAt(botID int64, ts string) error {
	_, err := s.db.Exec(`UPDATE bots SET test_sent_at=?, updated_at=? WHERE id=?`, ts, nowUTC(), botID)
	return err
}

// IsReservedRoute 判断路由后缀是否属于系统保留路径（避免与页面/接口冲突）。
//
// 参数：route 为路由后缀。
// 返回值：保留时返回 true。
func IsReservedRoute(route string) bool {
	reserved := map[string]bool{
		"setup": true, "signin": true, "login": true, "logout": true, "healthz": true,
		"api": true, "assets": true, "messages": true, "settings": true, "users": true,
		"integrations": true, "send": true, "setup-wizard": true, "favicon.ico": true,
		"bots": true, "auto-reply": true, "schedules": true, "keywords": true, "bot": true, "webhook": true,
		"tokens": true, "deliveries": true, "dashboard": true, "audit": true, "dev": true,
		"public": true,
	}
	return reserved[strings.ToLower(route)]
}
