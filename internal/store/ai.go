package store

import (
	"database/sql"
	"fmt"
	"strings"
)

// AI 默认配置常量（与 OpenAI 兼容接口的 DeepSeek 示例保持一致）。
const (
	DefaultAIBaseURL    = "https://api.deepseek.com/v1"
	DefaultAIModel      = "deepseek-chat"
	DefaultAITimeoutSec = 20
	DefaultAIMaxTokens  = 512
	DefaultAIDailyLimit = 200
	DefaultAIContext    = 6
)

// DefaultAISettings 返回 AI 全局设置的默认值（默认关闭、未同意、未配置 Key）。
//
// 参数：无。
// 返回值：默认设置。
func DefaultAISettings() *AISettings {
	return &AISettings{
		Enabled:    false,
		Consent:    false,
		BaseURL:    DefaultAIBaseURL,
		Model:      DefaultAIModel,
		TimeoutSec: DefaultAITimeoutSec,
		MaxTokens:  DefaultAIMaxTokens,
		DailyLimit: DefaultAIDailyLimit,
	}
}

// GetAISettings 读取 AI 全局设置；尚未保存过时返回默认值。
//
// 参数：无。
// 返回值：AI 设置（APIKeyConfigured 根据密文是否为空填充）与查询错误。
func (s *Store) GetAISettings() (*AISettings, error) {
	cfg := DefaultAISettings()
	var enabled, consent int
	err := s.db.QueryRow(`SELECT enabled, consent, base_url, model, api_key_enc, timeout_sec, max_tokens, daily_limit, updated_at
		FROM ai_settings WHERE id=1`).
		Scan(&enabled, &consent, &cfg.BaseURL, &cfg.Model, &cfg.APIKeyEnc, &cfg.TimeoutSec, &cfg.MaxTokens, &cfg.DailyLimit, &cfg.UpdatedAt)
	if err == sql.ErrNoRows {
		return cfg, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取 AI 设置失败: %w", err)
	}
	cfg.Enabled = enabled != 0
	cfg.Consent = consent != 0
	if strings.TrimSpace(cfg.BaseURL) == "" {
		cfg.BaseURL = DefaultAIBaseURL
	}
	if strings.TrimSpace(cfg.Model) == "" {
		cfg.Model = DefaultAIModel
	}
	if cfg.TimeoutSec <= 0 {
		cfg.TimeoutSec = DefaultAITimeoutSec
	}
	if cfg.MaxTokens <= 0 {
		cfg.MaxTokens = DefaultAIMaxTokens
	}
	cfg.APIKeyConfigured = strings.TrimSpace(cfg.APIKeyEnc) != ""
	return cfg, nil
}

// SaveAISettings 保存 AI 全局设置（单行 upsert，API Key 以密文写入）。
//
// 参数：cfg 为待保存的设置（UpdatedAt 与 APIKeyConfigured 会自动更新）。
// 返回值：保存失败返回 error。
func (s *Store) SaveAISettings(cfg *AISettings) error {
	now := nowUTC()
	_, err := s.db.Exec(`INSERT INTO ai_settings(id, enabled, consent, base_url, model, api_key_enc, timeout_sec, max_tokens, daily_limit, updated_at)
		VALUES(1,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET enabled=excluded.enabled, consent=excluded.consent, base_url=excluded.base_url,
			model=excluded.model, api_key_enc=excluded.api_key_enc, timeout_sec=excluded.timeout_sec,
			max_tokens=excluded.max_tokens, daily_limit=excluded.daily_limit, updated_at=excluded.updated_at`,
		boolToInt(cfg.Enabled), boolToInt(cfg.Consent), cfg.BaseURL, cfg.Model, cfg.APIKeyEnc,
		cfg.TimeoutSec, cfg.MaxTokens, cfg.DailyLimit, now)
	if err != nil {
		return fmt.Errorf("保存 AI 设置失败: %w", err)
	}
	cfg.UpdatedAt = now
	cfg.APIKeyConfigured = strings.TrimSpace(cfg.APIKeyEnc) != ""
	return nil
}

// GetAIRuleConfig 读取指定规则的 AI 配置；未配置时返回默认关闭、上下文 6 条。
//
// 参数：ruleID 为关键词规则 ID。
// 返回值：AI 规则配置与查询错误。
func (s *Store) GetAIRuleConfig(ruleID int64) (*AIRuleConfig, error) {
	cfg := &AIRuleConfig{RuleID: ruleID, Enabled: false, ContextMessages: DefaultAIContext}
	var enabled int
	err := s.db.QueryRow(`SELECT rule_id, enabled, system_prompt, knowledge_text, context_messages, fallback_reply, updated_at
		FROM ai_rule_configs WHERE rule_id=?`, ruleID).
		Scan(&cfg.RuleID, &enabled, &cfg.SystemPrompt, &cfg.KnowledgeText, &cfg.ContextMessages, &cfg.FallbackReply, &cfg.UpdatedAt)
	if err == sql.ErrNoRows {
		return cfg, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取规则 AI 配置失败: %w", err)
	}
	cfg.Enabled = enabled != 0
	return cfg, nil
}

// SaveAIRuleConfig 保存规则级 AI 配置（按 rule_id 存在则更新，否则插入）。
//
// 参数：cfg 为待保存的配置（RuleID 必须有效；UpdatedAt 自动更新）。
// 返回值：保存失败返回 error。
func (s *Store) SaveAIRuleConfig(cfg *AIRuleConfig) error {
	if cfg.RuleID <= 0 {
		return fmt.Errorf("保存规则 AI 配置失败：规则编号不合法")
	}
	now := nowUTC()
	_, err := s.db.Exec(`INSERT INTO ai_rule_configs(rule_id, enabled, system_prompt, knowledge_text, context_messages, fallback_reply, updated_at)
		VALUES(?,?,?,?,?,?,?)
		ON CONFLICT(rule_id) DO UPDATE SET enabled=excluded.enabled, system_prompt=excluded.system_prompt,
			knowledge_text=excluded.knowledge_text, context_messages=excluded.context_messages,
			fallback_reply=excluded.fallback_reply, updated_at=excluded.updated_at`,
		cfg.RuleID, boolToInt(cfg.Enabled), cfg.SystemPrompt, cfg.KnowledgeText, cfg.ContextMessages, cfg.FallbackReply, now)
	if err != nil {
		return fmt.Errorf("保存规则 AI 配置失败: %w", err)
	}
	cfg.UpdatedAt = now
	return nil
}

// DeleteAIRuleConfig 删除指定规则的 AI 配置（规则删除时通常由外键级联清理）。
//
// 参数：ruleID 为关键词规则 ID。
// 返回值：删除失败返回 error。
func (s *Store) DeleteAIRuleConfig(ruleID int64) error {
	_, err := s.db.Exec(`DELETE FROM ai_rule_configs WHERE rule_id=?`, ruleID)
	return err
}

// ListAIRuleConfigsByBot 返回指定机器人下全部规则的 AI 配置（按 rule_id 索引）。
//
// 参数：botID 为机器人 ID。
// 返回值：规则 ID 到 AI 配置的映射与查询错误。
func (s *Store) ListAIRuleConfigsByBot(botID int64) (map[int64]*AIRuleConfig, error) {
	rows, err := s.db.Query(`SELECT c.rule_id, c.enabled, c.system_prompt, c.knowledge_text, c.context_messages, c.fallback_reply, c.updated_at
		FROM ai_rule_configs c JOIN keyword_rules r ON r.id = c.rule_id WHERE r.bot_id=?`, botID)
	if err != nil {
		return nil, fmt.Errorf("查询规则 AI 配置失败: %w", err)
	}
	defer rows.Close()
	out := make(map[int64]*AIRuleConfig)
	for rows.Next() {
		cfg := &AIRuleConfig{}
		var enabled int
		if err := rows.Scan(&cfg.RuleID, &enabled, &cfg.SystemPrompt, &cfg.KnowledgeText, &cfg.ContextMessages, &cfg.FallbackReply, &cfg.UpdatedAt); err != nil {
			return nil, err
		}
		cfg.Enabled = enabled != 0
		out[cfg.RuleID] = cfg
	}
	return out, rows.Err()
}

// GetAIUsage 读取指定自然日的 AI 用量；没有记录时返回零值。
//
// 参数：day 为日期键（YYYY-MM-DD，按 Asia/Shanghai 自然日）。
// 返回值：用量与查询错误。
func (s *Store) GetAIUsage(day string) (*AIUsage, error) {
	u := &AIUsage{Day: day}
	err := s.db.QueryRow(`SELECT calls, failures, prompt_tokens, completion_tokens FROM ai_usage WHERE day=?`, day).
		Scan(&u.Calls, &u.Failures, &u.PromptTokens, &u.CompletionTokens)
	if err == sql.ErrNoRows {
		return u, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取 AI 用量失败: %w", err)
	}
	return u, nil
}

// UpdateAIUsage 累加一次 AI 调用的用量统计（成功或失败均计一次 calls）。
//
// 参数：day 为日期键；success 表示调用是否成功；promptTokens/completionTokens 为本次 token 数。
// 返回值：更新失败返回 error。
func (s *Store) UpdateAIUsage(day string, success bool, promptTokens, completionTokens int) error {
	if promptTokens < 0 {
		promptTokens = 0
	}
	if completionTokens < 0 {
		completionTokens = 0
	}
	failure := 0
	if !success {
		failure = 1
	}
	_, err := s.db.Exec(`INSERT INTO ai_usage(day, calls, failures, prompt_tokens, completion_tokens)
		VALUES(?,1,?,?,?)
		ON CONFLICT(day) DO UPDATE SET calls=calls+1, failures=failures+excluded.failures,
			prompt_tokens=prompt_tokens+excluded.prompt_tokens, completion_tokens=completion_tokens+excluded.completion_tokens`,
		day, failure, promptTokens, completionTokens)
	if err != nil {
		return fmt.Errorf("更新 AI 用量失败: %w", err)
	}
	return nil
}

// ListAIUsageSince 返回指定日期（含）之后的每日 AI 用量，按日期升序。
//
// 参数：fromDay 为起始日期键（YYYY-MM-DD）。
// 返回值：用量列表与查询错误。
func (s *Store) ListAIUsageSince(fromDay string) ([]AIUsage, error) {
	rows, err := s.db.Query(`SELECT day, calls, failures, prompt_tokens, completion_tokens
		FROM ai_usage WHERE day >= ? ORDER BY day ASC`, fromDay)
	if err != nil {
		return nil, fmt.Errorf("查询 AI 用量失败: %w", err)
	}
	defer rows.Close()
	list := make([]AIUsage, 0)
	for rows.Next() {
		var u AIUsage
		if err := rows.Scan(&u.Day, &u.Calls, &u.Failures, &u.PromptTokens, &u.CompletionTokens); err != nil {
			return nil, err
		}
		list = append(list, u)
	}
	return list, rows.Err()
}

// ListAIContextMessages 查询同一机器人、同一发送者在指定消息之前的近期文本对话（含关联的机器人回复），按 ID 倒序返回。
//
// 参数：botID 为机器人 ID；sender 为发送者；beforeID 为当前入站消息 ID（不含）；
// limit 为最多返回条数（1–20）。
// 返回值：近期消息列表（最新在前）与查询错误。
func (s *Store) ListAIContextMessages(botID int64, sender string, beforeID int64, limit int) ([]Message, error) {
	if limit <= 0 {
		return []Message{}, nil
	}
	if limit > 20 {
		limit = 20
	}
	rows, err := s.db.Query(`SELECT m.id, m.bot_id, m.direction, m.msg_type, m.sender, m.content, m.reply_to, m.source, m.status, m.created_at
		FROM messages m
		WHERE m.bot_id=? AND m.id<? AND m.msg_type IN ('text','markdown') AND m.status<>'failed' AND m.content<>''
		  AND (
		    (m.direction='in' AND m.sender=?)
		    OR (m.direction='out' AND m.reply_to>0 AND m.reply_to IN (
		         SELECT id FROM messages WHERE bot_id=? AND direction='in' AND sender=?
		    ))
		  )
		ORDER BY m.id DESC LIMIT ?`, botID, beforeID, sender, botID, sender, limit)
	if err != nil {
		return nil, fmt.Errorf("查询 AI 上下文消息失败: %w", err)
	}
	defer rows.Close()
	list := make([]Message, 0, limit)
	for rows.Next() {
		var m Message
		if err := rows.Scan(&m.ID, &m.BotID, &m.Direction, &m.MsgType, &m.Sender, &m.Content, &m.ReplyTo, &m.Source, &m.Status, &m.CreatedAt); err != nil {
			return nil, err
		}
		list = append(list, m)
	}
	return list, rows.Err()
}

// ListMessagesForSummary 查询时间范围内用于 AI 摘要的文本消息（按 ID 倒序，最多 limit 条）。
//
// 参数：botID 为 0 表示全部机器人；from/to 为 RFC3339 UTC 时间边界（含）；limit 为条数上限（1–500）。
// 返回值：消息列表（最新在前）与查询错误。
func (s *Store) ListMessagesForSummary(botID int64, from, to string, limit int) ([]Message, error) {
	if limit <= 0 || limit > 500 {
		limit = 300
	}
	args := []any{from, to}
	query := `SELECT id, bot_id, direction, msg_type, sender, content, source, status, created_at
		FROM messages WHERE msg_type IN ('text','markdown') AND status<>'failed' AND content<>'' AND created_at>=? AND created_at<=?`
	if botID > 0 {
		query += ` AND bot_id=?`
		args = append(args, botID)
	}
	query += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("查询摘要消息失败: %w", err)
	}
	defer rows.Close()
	list := make([]Message, 0)
	for rows.Next() {
		var m Message
		if err := rows.Scan(&m.ID, &m.BotID, &m.Direction, &m.MsgType, &m.Sender, &m.Content, &m.Source, &m.Status, &m.CreatedAt); err != nil {
			return nil, err
		}
		list = append(list, m)
	}
	return list, rows.Err()
}
