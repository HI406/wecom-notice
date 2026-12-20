package store

import (
	"database/sql"
	"encoding/json"
	"strings"
)

// keywordRuleColumns 是查询自动回复规则时的列顺序（与 scanKeywordRule 一一对应）。
const keywordRuleColumns = `id, bot_id, name, enabled, priority, match_type, trigger_type, case_insensitive,
	keywords_json, forward_webhook, reply_type, reply_content, reply_title, reply_description, reply_url, reply_btntxt,
	cooldown_sec, hit_count, last_hit_at, last_reply_status, last_error, created_at, updated_at`

// ListKeywordRules 返回指定机器人的全部自动回复规则（按 priority ASC, id ASC 排序，即匹配优先级）。
//
// 参数：botID 为机器人 ID。
// 返回值：规则列表与查询错误。
func (s *Store) ListKeywordRules(botID int64) ([]KeywordRule, error) {
	rows, err := s.db.Query(`SELECT `+keywordRuleColumns+` FROM keyword_rules
		WHERE bot_id=? ORDER BY priority ASC, id ASC`, botID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]KeywordRule, 0)
	for rows.Next() {
		r, err := scanKeywordRule(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, *r)
	}
	return list, rows.Err()
}

// GetKeywordRule 按 ID 查询自动回复规则。
//
// 参数：id 为规则 ID。
// 返回值：规则；不存在返回 sql.ErrNoRows。
func (s *Store) GetKeywordRule(id int64) (*KeywordRule, error) {
	return scanKeywordRule(s.db.QueryRow(`SELECT `+keywordRuleColumns+` FROM keyword_rules WHERE id=?`, id))
}

// CountKeywordRules 统计指定机器人的规则数量（用于上限校验）。
//
// 参数：botID 为机器人 ID。
// 返回值：数量与查询错误。
func (s *Store) CountKeywordRules(botID int64) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM keyword_rules WHERE bot_id=?`, botID).Scan(&n)
	return n, err
}

// normalizeKeywordRuleDefaults 为规则的空字段补充默认值，避免违反数据库检查约束。
//
// 参数：r 为待规范化的规则（会被就地修改）。
// 返回值：无。
func normalizeKeywordRuleDefaults(r *KeywordRule) {
	if strings.TrimSpace(r.MatchType) == "" {
		r.MatchType = "contains"
	}
	if strings.TrimSpace(r.TriggerType) == "" {
		r.TriggerType = "text"
	}
	if strings.TrimSpace(r.ReplyType) == "" {
		r.ReplyType = "text"
	}
	if r.Keywords == nil {
		r.Keywords = []string{}
	}
}

// CreateKeywordRule 新建一条自动回复规则。
//
// 参数：r 为规则内容（Keywords 会被序列化为 JSON；CreatedAt/UpdatedAt 自动填充；统计字段重置为 0）。
// 返回值：创建后的规则（含自增 ID）与错误。
func (s *Store) CreateKeywordRule(r *KeywordRule) (*KeywordRule, error) {
	normalizeKeywordRuleDefaults(r)
	raw, err := json.Marshal(r.Keywords)
	if err != nil {
		return nil, err
	}
	now := nowUTC()
	r.CreatedAt = now
	r.UpdatedAt = now
	enabled := boolToInt(r.Enabled)
	ci := boolToInt(r.CaseInsensitive)
	forward := boolToInt(r.ForwardWebhook)
	r.HitCount = 0
	r.LastHitAt = ""
	r.LastReplyStatus = ""
	r.LastError = ""
	res, err := s.db.Exec(`INSERT INTO keyword_rules(bot_id, name, enabled, priority, match_type, trigger_type,
		case_insensitive, keywords_json, forward_webhook, reply_type, reply_content, reply_title, reply_description,
		reply_url, reply_btntxt, cooldown_sec, created_at, updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		r.BotID, r.Name, enabled, r.Priority, r.MatchType, r.TriggerType,
		ci, string(raw), forward, r.ReplyType, r.ReplyContent, r.ReplyTitle, r.ReplyDescription,
		r.ReplyURL, r.ReplyBtnTxt, r.CooldownSec, now, now)
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	r.ID = id
	return r, nil
}

// UpdateKeywordRule 全量更新一条自动回复规则的配置字段（按 ID，不修改命中统计字段）。
//
// 参数：r 为更新后的规则内容。
// 返回值：更新失败返回 error。
func (s *Store) UpdateKeywordRule(r *KeywordRule) error {
	normalizeKeywordRuleDefaults(r)
	raw, err := json.Marshal(r.Keywords)
	if err != nil {
		return err
	}
	enabled := boolToInt(r.Enabled)
	ci := boolToInt(r.CaseInsensitive)
	forward := boolToInt(r.ForwardWebhook)
	r.UpdatedAt = nowUTC()
	_, err = s.db.Exec(`UPDATE keyword_rules SET name=?, enabled=?, priority=?, match_type=?, trigger_type=?,
		case_insensitive=?, keywords_json=?, forward_webhook=?, reply_type=?, reply_content=?, reply_title=?,
		reply_description=?, reply_url=?, reply_btntxt=?, cooldown_sec=?, updated_at=?
		WHERE id=?`,
		r.Name, enabled, r.Priority, r.MatchType, r.TriggerType,
		ci, string(raw), forward, r.ReplyType, r.ReplyContent, r.ReplyTitle,
		r.ReplyDescription, r.ReplyURL, r.ReplyBtnTxt, r.CooldownSec, r.UpdatedAt, r.ID)
	return err
}

// DeleteKeywordRule 删除一条自动回复规则。
//
// 参数：id 为规则 ID。
// 返回值：删除失败返回 error。
func (s *Store) DeleteKeywordRule(id int64) error {
	_, err := s.db.Exec(`DELETE FROM keyword_rules WHERE id=?`, id)
	return err
}

// IncrementKeywordRuleHit 将规则的命中次数加 1 并记录最近命中时间。
//
// 参数：ruleID 为规则 ID。
// 返回值：更新失败返回 error。
func (s *Store) IncrementKeywordRuleHit(ruleID int64) error {
	_, err := s.db.Exec(`UPDATE keyword_rules SET hit_count=hit_count+1, last_hit_at=? WHERE id=?`, nowUTC(), ruleID)
	return err
}

// UpdateKeywordRuleReplyResult 记录规则最近一次自动回复结果（sent/failed）与失败原因。
//
// 参数：ruleID 为规则 ID；status 为结果（sent/failed）；errMsg 为错误原因（成功时为空）。
// 返回值：更新失败返回 error。
func (s *Store) UpdateKeywordRuleReplyResult(ruleID int64, status, errMsg string) error {
	_, err := s.db.Exec(`UPDATE keyword_rules SET last_reply_status=?, last_error=? WHERE id=?`, status, errMsg, ruleID)
	return err
}

// GetAutoReplySettings 读取机器人级自动回复设置；未保存过时返回默认值（开启、无静默时段、单人每小时 20 条）。
//
// 参数：botID 为机器人 ID。
// 返回值：设置与查询错误。
func (s *Store) GetAutoReplySettings(botID int64) (*AutoReplySettings, error) {
	st := &AutoReplySettings{BotID: botID, Enabled: true, MaxRepliesPerHourPerSender: 20}
	var enabled int
	err := s.db.QueryRow(`SELECT enabled, quiet_start, quiet_end, max_replies_per_hour_per_sender, updated_at
		FROM bot_auto_reply_settings WHERE bot_id=?`, botID).
		Scan(&enabled, &st.QuietStart, &st.QuietEnd, &st.MaxRepliesPerHourPerSender, &st.UpdatedAt)
	if err == sql.ErrNoRows {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	st.Enabled = enabled != 0
	return st, nil
}

// SaveAutoReplySettings 保存机器人级自动回复设置（按机器人 ID 存在则更新，否则插入）。
//
// 参数：st 为待保存的设置。
// 返回值：保存失败返回 error。
func (s *Store) SaveAutoReplySettings(st *AutoReplySettings) error {
	now := nowUTC()
	enabled := boolToInt(st.Enabled)
	_, err := s.db.Exec(`INSERT INTO bot_auto_reply_settings(bot_id, enabled, quiet_start, quiet_end, max_replies_per_hour_per_sender, updated_at)
		VALUES(?,?,?,?,?,?)
		ON CONFLICT(bot_id) DO UPDATE SET enabled=excluded.enabled, quiet_start=excluded.quiet_start,
			quiet_end=excluded.quiet_end, max_replies_per_hour_per_sender=excluded.max_replies_per_hour_per_sender,
			updated_at=excluded.updated_at`,
		st.BotID, enabled, st.QuietStart, st.QuietEnd, st.MaxRepliesPerHourPerSender, now)
	if err == nil {
		st.UpdatedAt = now
	}
	return err
}

// scanKeywordRule 将一行结果扫描为自动回复规则，并解析 keywords_json。
//
// 参数：row 为 *sql.Row 或 *sql.Rows。
// 返回值：规则与扫描/解析错误。
func scanKeywordRule(row rowScanner) (*KeywordRule, error) {
	r := &KeywordRule{}
	var enabled, ci, forward int
	var keywordsJSON string
	err := row.Scan(&r.ID, &r.BotID, &r.Name, &enabled, &r.Priority, &r.MatchType, &r.TriggerType, &ci,
		&keywordsJSON, &forward, &r.ReplyType, &r.ReplyContent, &r.ReplyTitle, &r.ReplyDescription,
		&r.ReplyURL, &r.ReplyBtnTxt, &r.CooldownSec, &r.HitCount, &r.LastHitAt, &r.LastReplyStatus,
		&r.LastError, &r.CreatedAt, &r.UpdatedAt)
	if err != nil {
		return nil, err
	}
	r.Enabled = enabled != 0
	r.CaseInsensitive = ci != 0
	r.ForwardWebhook = forward != 0
	r.Keywords = make([]string, 0)
	if strings.TrimSpace(keywordsJSON) != "" {
		_ = json.Unmarshal([]byte(keywordsJSON), &r.Keywords)
	}
	return r, nil
}

// boolToInt 将布尔值转换为 SQLite 使用的 0/1 整数。
//
// 参数：v 为布尔值。
// 返回值：true 返回 1，false 返回 0。
func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
