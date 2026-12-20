package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"wecom-notice/internal/schedule"
)

// jsonMarshalKeywords 将关键词数组序列化为 JSON 字符串（nil 视为空数组）。
//
// 参数：keywords 为关键词列表。
// 返回值：JSON 字符串与序列化错误。
func jsonMarshalKeywords(keywords []string) (string, error) {
	if keywords == nil {
		keywords = []string{}
	}
	b, err := json.Marshal(keywords)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// RawExportWebhook 是导出快照中的出站 webhook 原始配置（密钥为密文）。
type RawExportWebhook struct {
	URL       string
	SecretEnc string
	Enabled   bool
}

// RawExportBot 是导出快照中的机器人原始配置（凭据为密文，由上层解密为明文后写入导出文件）。
type RawExportBot struct {
	Name               string
	RouteSuffix        string
	CorpID             string
	CorpSecretEnc      string
	AgentID            int64
	CallbackToken      string
	CallbackAESKeyEnc  string
	ReceiveID          string
	ToUser             string
	ToParty            string
	ToTag              string
	SendKeyHash        string
	SendKeyHint        string
	Enabled            bool
	CaptchaExtract     bool
	TokenVerifiedAt    string
	CallbackVerifiedAt string
	TestSentAt         string
	Webhook            *RawExportWebhook
	KeywordRules       []KeywordRule
	SendKeys           []BotSendKey
	AutoReplySettings  *AutoReplySettings
	ScheduledMessages  []ScheduledMessage
}

// RawExportToken 是导出快照中的 API Token 记录（按机器人路由标识作用域）。
type RawExportToken struct {
	Name       string
	Kind       string
	TokenHash  string
	TokenHint  string
	BotRoute   string // 空表示全部机器人
	CreatedAt  string
	LastUsedAt string
	ExpiresAt  string // 空串表示永不过期
}

// RawConfigSnapshot 是数据库层的配置快照（不含用户、消息、媒体等数据）。
// AISettings 仅在导出时包含非敏感配置与既有密文；导入时上层不会提供 API Key 明文（保留本机已有 Key）。
type RawConfigSnapshot struct {
	ExportedAt string
	Bots       []RawExportBot
	APITokens  []RawExportToken
	Settings   map[string]string
	AISettings *AISettings
}

// ImportApplyResult 是导入应用的统计结果。
type ImportApplyResult struct {
	Mode              string `json:"mode"`
	BotsCreated       int    `json:"bots_created"`
	BotsUpdated       int    `json:"bots_updated"`
	BotsSoftDeleted   int    `json:"bots_soft_deleted"`
	RulesImported     int    `json:"rules_imported"`
	TokensImported    int    `json:"tokens_imported"`
	SendKeysImported  int    `json:"send_keys_imported"`
	SettingsImported  int    `json:"settings_imported"`
	SchedulesImported int    `json:"schedules_imported"`
	AIRulesImported   int    `json:"ai_rules_imported"`
	AISettingsUpdated bool   `json:"ai_settings_imported"`
}

// normalizePlanWeekdays 将星期值规范到 0–6（7 视为 0=周日），用于导入定时计划时构造校验计划。
//
// 参数：days 为原始星期列表。
// 返回值：规范化后的星期列表。
func normalizePlanWeekdays(days []int) []int {
	out := make([]int, 0, len(days))
	for _, d := range days {
		if d == 7 {
			d = 0
		}
		if d >= 0 && d <= 6 {
			out = append(out, d)
		}
	}
	return out
}

// GetBotByRouteAny 按路由后缀查询机器人（包含已软删除记录，用于导入时复用路由避免唯一键冲突）。
//
// 参数：route 为路由后缀。
// 返回值：机器人配置；不存在返回 sql.ErrNoRows。
func (s *Store) GetBotByRouteAny(route string) (*Bot, error) {
	return s.scanBot(s.db.QueryRow(`SELECT `+botColumns+` FROM bots WHERE route_suffix=?`, route))
}

// ExportRawConfig 导出当前生效的机器人、关键词规则、webhook、API Token 与设置（原始密文，由上层解密）。
//
// 参数：无。
// 返回值：配置快照与查询错误。
func (s *Store) ExportRawConfig() (*RawConfigSnapshot, error) {
	snap := &RawConfigSnapshot{
		ExportedAt: time.Now().UTC().Format(time.RFC3339),
		Bots:       make([]RawExportBot, 0),
		APITokens:  make([]RawExportToken, 0),
		Settings:   make(map[string]string),
	}
	rows, err := s.db.Query(`SELECT ` + botColumns + ` FROM bots WHERE deleted_at='' ORDER BY id ASC`)
	if err != nil {
		return nil, fmt.Errorf("导出机器人列表失败: %w", err)
	}
	bots := make([]Bot, 0)
	for rows.Next() {
		b, err := scanBotFrom(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		bots = append(bots, *b)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	for i := range bots {
		b := &bots[i]
		item := RawExportBot{
			Name: b.Name, RouteSuffix: b.RouteSuffix, CorpID: b.CorpID, CorpSecretEnc: b.CorpSecretEnc,
			AgentID: b.AgentID, CallbackToken: b.CallbackToken, CallbackAESKeyEnc: b.CallbackAESKeyEnc,
			ReceiveID: b.ReceiveID, ToUser: b.ToUser, ToParty: b.ToParty, ToTag: b.ToTag,
			SendKeyHash: b.SendKeyHash, SendKeyHint: b.SendKeyHint, Enabled: b.Enabled,
			CaptchaExtract:  b.CaptchaExtractEnabled,
			TokenVerifiedAt: b.TokenVerifiedAt, CallbackVerifiedAt: b.CallbackVerifiedAt, TestSentAt: b.TestSentAt,
		}
		if wh, werr := s.GetWebhookByBot(b.ID); werr == nil {
			item.Webhook = &RawExportWebhook{URL: wh.URL, SecretEnc: wh.SecretEnc, Enabled: wh.Enabled}
		}
		rules, rerr := s.ListKeywordRules(b.ID)
		if rerr != nil {
			return nil, fmt.Errorf("导出关键词规则失败: %w", rerr)
		}
		aiConfigs, aerr := s.ListAIRuleConfigsByBot(b.ID)
		if aerr != nil {
			return nil, fmt.Errorf("导出规则 AI 配置失败: %w", aerr)
		}
		for j := range rules {
			if cfg, ok := aiConfigs[rules[j].ID]; ok {
				cfgCopy := *cfg
				rules[j].AI = &cfgCopy
			}
		}
		item.KeywordRules = rules
		keys, kerr := s.ListBotSendKeys(b.ID)
		if kerr != nil {
			return nil, fmt.Errorf("导出推送令牌失败: %w", kerr)
		}
		item.SendKeys = keys
		if settings, serr := s.GetAutoReplySettings(b.ID); serr == nil {
			item.AutoReplySettings = settings
		} else {
			return nil, fmt.Errorf("导出自动回复设置失败: %w", serr)
		}
		schedules, scerr := s.ListScheduledMessages(b.ID)
		if scerr != nil {
			return nil, fmt.Errorf("导出定时发送计划失败: %w", scerr)
		}
		for i := range schedules {
			schedules[i].RecentRuns = nil
		}
		item.ScheduledMessages = schedules
		snap.Bots = append(snap.Bots, item)
	}
	tokens, err := s.ListAPITokens("read")
	if err != nil {
		return nil, fmt.Errorf("导出 API Token 失败: %w", err)
	}
	for _, t := range tokens {
		snap.APITokens = append(snap.APITokens, RawExportToken{
			Name: t.Name, Kind: t.Kind, TokenHash: t.TokenHash, TokenHint: t.TokenHint,
			BotRoute: t.BotRoute, CreatedAt: t.CreatedAt, LastUsedAt: t.LastUsedAt, ExpiresAt: t.ExpiresAt,
		})
	}
	setRows, err := s.db.Query(`SELECT key, value FROM settings`)
	if err != nil {
		return nil, fmt.Errorf("导出系统设置失败: %w", err)
	}
	defer setRows.Close()
	for setRows.Next() {
		var k, v string
		if err := setRows.Scan(&k, &v); err != nil {
			return nil, err
		}
		snap.Settings[k] = v
	}
	if err := setRows.Err(); err != nil {
		return nil, err
	}
	if aiCfg, aerr := s.GetAISettings(); aerr == nil {
		snap.AISettings = aiCfg
	} else {
		return nil, fmt.Errorf("导出 AI 设置失败: %w", aerr)
	}
	return snap, nil
}

// ApplyRawConfig 在单个事务中应用导入快照。
// merge 模式：按路由复活/更新导入机器人、替换其规则与转发配置，追加不存在的 Token 与额外推送令牌；
// overwrite 模式：软删除未出现在导入数据中的机器人，并清空重建关键词规则、Token 与额外推送令牌。
//
// 参数：raw 为原始配置快照；mode 为 "merge" 或 "overwrite"。
// 返回值：应用统计结果；任一步失败整体回滚并返回 error。
func (s *Store) ApplyRawConfig(raw *RawConfigSnapshot, mode string) (*ImportApplyResult, error) {
	if raw == nil || len(raw.Bots) == 0 {
		return nil, fmt.Errorf("导入数据中没有机器人配置")
	}
	if mode != "merge" && mode != "overwrite" {
		return nil, fmt.Errorf("不支持的导入模式: %s", mode)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, fmt.Errorf("开启导入事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	now := nowUTC()
	result := &ImportApplyResult{Mode: mode}

	importedRoutes := make(map[string]bool)
	for i := range raw.Bots {
		route := strings.ToLower(strings.TrimSpace(raw.Bots[i].RouteSuffix))
		if route == "" {
			return nil, fmt.Errorf("导入数据存在空的机器人推送路径")
		}
		importedRoutes[route] = true
	}
	if mode == "overwrite" {
		rows, err := tx.Query(`SELECT id, route_suffix FROM bots WHERE deleted_at=''`)
		if err != nil {
			return nil, fmt.Errorf("查询现有机器人失败: %w", err)
		}
		var deleteIDs []int64
		for rows.Next() {
			var id int64
			var route string
			if err := rows.Scan(&id, &route); err != nil {
				rows.Close()
				return nil, err
			}
			if !importedRoutes[strings.ToLower(route)] {
				deleteIDs = append(deleteIDs, id)
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
		for _, id := range deleteIDs {
			if _, err := tx.Exec(`UPDATE bots SET deleted_at=?, enabled=0, updated_at=? WHERE id=?`, now, now, id); err != nil {
				return nil, fmt.Errorf("停用未导入机器人失败: %w", err)
			}
			result.BotsSoftDeleted++
		}
		if _, err := tx.Exec(`UPDATE outbound_webhooks SET enabled=0, updated_at=? WHERE bot_id NOT IN (SELECT id FROM bots WHERE deleted_at='')`, now); err != nil {
			return nil, fmt.Errorf("停用未导入转发配置失败: %w", err)
		}
		if _, err := tx.Exec(`DELETE FROM ai_rule_configs`); err != nil {
			return nil, fmt.Errorf("清空规则 AI 配置失败: %w", err)
		}
		if _, err := tx.Exec(`DELETE FROM keyword_rules`); err != nil {
			return nil, fmt.Errorf("清空关键词规则失败: %w", err)
		}
		if _, err := tx.Exec(`DELETE FROM bot_send_keys`); err != nil {
			return nil, fmt.Errorf("清空推送令牌失败: %w", err)
		}
		if _, err := tx.Exec(`DELETE FROM api_tokens WHERE kind='read'`); err != nil {
			return nil, fmt.Errorf("清空读取 Token 失败: %w", err)
		}
		if _, err := tx.Exec(`DELETE FROM schedule_runs WHERE schedule_id IN (SELECT id FROM scheduled_messages WHERE bot_id IN (SELECT id FROM bots WHERE deleted_at <> ''))`); err != nil {
			return nil, fmt.Errorf("清理被停用机器人的定时执行记录失败: %w", err)
		}
		if _, err := tx.Exec(`DELETE FROM scheduled_messages WHERE bot_id IN (SELECT id FROM bots WHERE deleted_at <> '')`); err != nil {
			return nil, fmt.Errorf("清理被停用机器人的定时计划失败: %w", err)
		}
	}

	for i := range raw.Bots {
		item := &raw.Bots[i]
		route := strings.ToLower(strings.TrimSpace(item.RouteSuffix))
		name := strings.TrimSpace(item.Name)
		if name == "" {
			name = route
		}
		enabled := 0
		if item.Enabled {
			enabled = 1
		}
		captcha := 0
		if item.CaptchaExtract {
			captcha = 1
		}
		var botID int64
		err := tx.QueryRow(`SELECT id FROM bots WHERE route_suffix=?`, route).Scan(&botID)
		if err != nil && err != sql.ErrNoRows {
			return nil, fmt.Errorf("查询机器人失败: %w", err)
		}
		if err == sql.ErrNoRows {
			res, ierr := tx.Exec(`INSERT INTO bots(name, route_suffix, corpid, corpsecret_enc, agentid,
				callback_token, callback_aeskey_enc, receive_id, touser, toparty, totag, sendkey_hash, sendkey_hint,
				enabled, captcha_extract_enabled, token_verified_at, callback_verified_at, test_sent_at, deleted_at, created_at, updated_at)
				VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,'',?,?)`,
				name, route, item.CorpID, item.CorpSecretEnc, item.AgentID, item.CallbackToken, item.CallbackAESKeyEnc,
				item.ReceiveID, item.ToUser, item.ToParty, item.ToTag, item.SendKeyHash, item.SendKeyHint,
				enabled, captcha, item.TokenVerifiedAt, item.CallbackVerifiedAt, item.TestSentAt, now, now)
			if ierr != nil {
				return nil, fmt.Errorf("创建机器人 %s 失败: %w", route, ierr)
			}
			botID, ierr = res.LastInsertId()
			if ierr != nil {
				return nil, ierr
			}
			result.BotsCreated++
		} else {
			_, uerr := tx.Exec(`UPDATE bots SET name=?, corpid=?, corpsecret_enc=?, agentid=?, callback_token=?,
				callback_aeskey_enc=?, receive_id=?, touser=?, toparty=?, totag=?, sendkey_hash=?, sendkey_hint=?,
				enabled=?, captcha_extract_enabled=?, token_verified_at=?, callback_verified_at=?, test_sent_at=?, deleted_at='', updated_at=?
				WHERE id=?`,
				name, item.CorpID, item.CorpSecretEnc, item.AgentID, item.CallbackToken, item.CallbackAESKeyEnc,
				item.ReceiveID, item.ToUser, item.ToParty, item.ToTag, item.SendKeyHash, item.SendKeyHint,
				enabled, captcha, item.TokenVerifiedAt, item.CallbackVerifiedAt, item.TestSentAt, now, botID)
			if uerr != nil {
				return nil, fmt.Errorf("更新机器人 %s 失败: %w", route, uerr)
			}
			result.BotsUpdated++
		}
		if item.Webhook != nil {
			whEnabled := 0
			if item.Webhook.Enabled {
				whEnabled = 1
			}
			if _, werr := tx.Exec(`INSERT INTO outbound_webhooks(bot_id, url, secret_enc, enabled, created_at, updated_at)
				VALUES(?,?,?,?,?,?)
				ON CONFLICT(bot_id) DO UPDATE SET url=excluded.url, secret_enc=excluded.secret_enc, enabled=excluded.enabled, updated_at=excluded.updated_at`,
				botID, item.Webhook.URL, item.Webhook.SecretEnc, whEnabled, now, now); werr != nil {
				return nil, fmt.Errorf("保存转发配置失败: %w", werr)
			}
		} else if mode == "overwrite" {
			if _, werr := tx.Exec(`UPDATE outbound_webhooks SET enabled=0, updated_at=? WHERE bot_id=?`, now, botID); werr != nil {
				return nil, fmt.Errorf("停用转发配置失败: %w", werr)
			}
		}
		// 每个导入机器人的关键词规则以导入内容为准（合并模式也替换该机器人的规则）。
		if _, derr := tx.Exec(`DELETE FROM ai_rule_configs WHERE rule_id IN (SELECT id FROM keyword_rules WHERE bot_id=?)`, botID); derr != nil {
			return nil, fmt.Errorf("清理旧规则 AI 配置失败: %w", derr)
		}
		if _, derr := tx.Exec(`DELETE FROM keyword_rules WHERE bot_id=?`, botID); derr != nil {
			return nil, fmt.Errorf("清理旧关键词规则失败: %w", derr)
		}
		for j := range item.KeywordRules {
			r := item.KeywordRules[j]
			rawKeywords, jerr := jsonMarshalKeywords(r.Keywords)
			if jerr != nil {
				return nil, jerr
			}
			rEnabled := 0
			if r.Enabled {
				rEnabled = 1
			}
			rCI := 0
			if r.CaseInsensitive {
				rCI = 1
			}
			rForward := 0
			if r.ForwardWebhook {
				rForward = 1
			}
			matchType := r.MatchType
			if matchType == "" {
				matchType = "contains"
			}
			triggerType := r.TriggerType
			if triggerType == "" {
				triggerType = "text"
			}
			replyType := r.ReplyType
			if replyType == "" {
				replyType = "text"
			}
			created := r.CreatedAt
			updated := r.UpdatedAt
			if created == "" {
				created = now
			}
			if updated == "" {
				updated = now
			}
			ruleRes, ierr := tx.Exec(`INSERT INTO keyword_rules(bot_id, name, enabled, priority, match_type, trigger_type,
				case_insensitive, keywords_json, forward_webhook, reply_type, reply_content, reply_title, reply_description,
				reply_url, reply_btntxt, cooldown_sec, created_at, updated_at)
				VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
				botID, r.Name, rEnabled, r.Priority, matchType, triggerType, rCI, rawKeywords, rForward,
				replyType, r.ReplyContent, r.ReplyTitle, r.ReplyDescription, r.ReplyURL, r.ReplyBtnTxt,
				r.CooldownSec, created, updated)
			if ierr != nil {
				return nil, fmt.Errorf("导入关键词规则失败: %w", ierr)
			}
			result.RulesImported++
			if r.AI != nil {
				ruleID, idErr := ruleRes.LastInsertId()
				if idErr != nil {
					return nil, fmt.Errorf("读取导入规则编号失败: %w", idErr)
				}
				aiEnabled := 0
				if r.AI.Enabled {
					aiEnabled = 1
				}
				ctxMessages := r.AI.ContextMessages
				if ctxMessages < 0 || ctxMessages > 20 {
					ctxMessages = DefaultAIContext
				}
				if _, aerr := tx.Exec(`INSERT INTO ai_rule_configs(rule_id, enabled, system_prompt, knowledge_text, context_messages, fallback_reply, updated_at)
					VALUES(?,?,?,?,?,?,?)
					ON CONFLICT(rule_id) DO UPDATE SET enabled=excluded.enabled, system_prompt=excluded.system_prompt,
						knowledge_text=excluded.knowledge_text, context_messages=excluded.context_messages,
						fallback_reply=excluded.fallback_reply, updated_at=excluded.updated_at`,
					ruleID, aiEnabled, r.AI.SystemPrompt, r.AI.KnowledgeText, ctxMessages, r.AI.FallbackReply, now); aerr != nil {
					return nil, fmt.Errorf("导入规则 AI 配置失败: %w", aerr)
				}
				result.AIRulesImported++
			}
		}
		if item.AutoReplySettings != nil {
			sEnabled := 0
			if item.AutoReplySettings.Enabled {
				sEnabled = 1
			}
			if _, serr := tx.Exec(`INSERT INTO bot_auto_reply_settings(bot_id, enabled, quiet_start, quiet_end, max_replies_per_hour_per_sender, updated_at)
				VALUES(?,?,?,?,?,?)
				ON CONFLICT(bot_id) DO UPDATE SET enabled=excluded.enabled, quiet_start=excluded.quiet_start,
					quiet_end=excluded.quiet_end, max_replies_per_hour_per_sender=excluded.max_replies_per_hour_per_sender,
					updated_at=excluded.updated_at`,
				botID, sEnabled, item.AutoReplySettings.QuietStart, item.AutoReplySettings.QuietEnd,
				item.AutoReplySettings.MaxRepliesPerHourPerSender, now); serr != nil {
				return nil, fmt.Errorf("导入自动回复设置失败: %w", serr)
			}
		}
		for j := range item.SendKeys {
			k := item.SendKeys[j]
			kEnabled := 0
			if k.Enabled {
				kEnabled = 1
			}
			created := k.CreatedAt
			if created == "" {
				created = now
			}
			res, ierr := tx.Exec(`INSERT OR IGNORE INTO bot_send_keys(bot_id, name, key_hash, key_hint, enabled, created_at, last_used_at)
				VALUES(?,?,?,?,?,?,?)`, botID, k.Name, k.KeyHash, k.KeyHint, kEnabled, created, k.LastUsedAt)
			if ierr != nil {
				return nil, fmt.Errorf("导入推送令牌失败: %w", ierr)
			}
			if n, _ := res.RowsAffected(); n > 0 {
				result.SendKeysImported++
			}
		}
		// 每个导入机器人的定时计划以导入内容为准（合并模式也替换该机器人计划，历史执行记录会清理）。
		if _, derr := tx.Exec(`DELETE FROM schedule_runs WHERE schedule_id IN (SELECT id FROM scheduled_messages WHERE bot_id=?)`, botID); derr != nil {
			return nil, fmt.Errorf("清理旧定时执行记录失败: %w", derr)
		}
		if _, derr := tx.Exec(`DELETE FROM scheduled_messages WHERE bot_id=?`, botID); derr != nil {
			return nil, fmt.Errorf("清理旧定时计划失败: %w", derr)
		}
		for j := range item.ScheduledMessages {
			sm := item.ScheduledMessages[j]
			weekdays := sm.Weekdays
			if weekdays == nil {
				weekdays = []int{}
			}
			weekdaysJSON, jerr := json.Marshal(weekdays)
			if jerr != nil {
				return nil, fmt.Errorf("序列化定时计划星期失败: %w", jerr)
			}
			payload := sm.Payload
			if payload.MsgType == "" {
				payload.MsgType = "text"
			}
			payloadJSON, jerr := json.Marshal(payload)
			if jerr != nil {
				return nil, fmt.Errorf("序列化定时计划消息内容失败: %w", jerr)
			}
			tz := strings.TrimSpace(sm.Timezone)
			if tz == "" {
				tz = schedule.DefaultTimezone
			}
			loc, lerr := time.LoadLocation(tz)
			if lerr != nil {
				loc = time.FixedZone("Asia/Shanghai", 8*3600)
			}
			var runAtTime time.Time
			if raw := strings.TrimSpace(sm.RunAt); raw != "" {
				if parsed, perr := time.Parse(time.RFC3339, raw); perr == nil {
					runAtTime = parsed
				}
			}
			plan := schedule.Plan{
				Type: sm.ScheduleType, RunAt: runAtTime, TimeOfDay: sm.TimeOfDay,
				Weekdays: normalizePlanWeekdays(weekdays), CronExpr: sm.CronExpr, Location: loc,
			}
			if verr := schedule.Validate(plan); verr != nil {
				return nil, fmt.Errorf("导入的定时计划「%s」配置不合法: %v", sm.Name, verr)
			}
			nextRun := ""
			enabled := 0
			if sm.Enabled {
				enabled = 1
				if next, ok := schedule.ComputeNext(plan, time.Now()); ok {
					nextRun = next.UTC().Format(time.RFC3339)
				}
			}
			created := sm.CreatedAt
			if created == "" {
				created = now
			}
			updated := sm.UpdatedAt
			if updated == "" {
				updated = now
			}
			createdBy := sm.CreatedBy
			if createdBy == "" {
				createdBy = "import"
			}
			if _, ierr := tx.Exec(`INSERT INTO scheduled_messages(bot_id, name, enabled, schedule_type, run_at, time_of_day,
				weekdays_json, cron_expr, timezone, payload_json, next_run_at, last_run_at, last_status, last_error,
				created_by, created_at, updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,'','','',?,?,?)`,
				botID, sm.Name, enabled, sm.ScheduleType, sm.RunAt, sm.TimeOfDay, string(weekdaysJSON),
				sm.CronExpr, tz, string(payloadJSON), nextRun, createdBy, created, updated); ierr != nil {
				return nil, fmt.Errorf("导入定时计划失败: %w", ierr)
			}
			result.SchedulesImported++
		}
	}

	for i := range raw.APITokens {
		t := raw.APITokens[i]
		kind := t.Kind
		if kind == "" {
			kind = "read"
		}
		var botID int64
		route := strings.ToLower(strings.TrimSpace(t.BotRoute))
		if route != "" {
			if err := tx.QueryRow(`SELECT id FROM bots WHERE route_suffix=?`, route).Scan(&botID); err != nil {
				return nil, fmt.Errorf("导入的 Token 关联了不存在的机器人路由: %s", route)
			}
		}
		created := t.CreatedAt
		if created == "" {
			created = now
		}
		res, ierr := tx.Exec(`INSERT OR IGNORE INTO api_tokens(name, kind, token_hash, token_hint, bot_id, created_at, last_used_at, expires_at)
			VALUES(?,?,?,?,?,?,?,?)`, t.Name, kind, t.TokenHash, t.TokenHint, botID, created, t.LastUsedAt, t.ExpiresAt)
		if ierr != nil {
			return nil, fmt.Errorf("导入 API Token 失败: %w", ierr)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			result.TokensImported++
		}
	}

	for key, value := range raw.Settings {
		if _, serr := tx.Exec(`INSERT INTO settings(key, value, updated_at) VALUES(?,?,?)
			ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`, key, value, now); serr != nil {
			return nil, fmt.Errorf("导入设置 %s 失败: %w", key, serr)
		}
		result.SettingsImported++
	}
	// AI 非敏感配置：导入 enabled/consent/base_url/model/timeout/max_tokens/daily_limit，
	// 但绝不覆盖本机已保存的 api_key_enc（导出文件不包含 API Key，导入后需重新填写）。
	if raw.AISettings != nil {
		aiCfg := raw.AISettings
		aiEnabled, aiConsent := 0, 0
		if aiCfg.Enabled {
			aiEnabled = 1
		}
		if aiCfg.Consent {
			aiConsent = 1
		}
		if _, aerr := tx.Exec(`INSERT INTO ai_settings(id, enabled, consent, base_url, model, api_key_enc, timeout_sec, max_tokens, daily_limit, updated_at)
			VALUES(1,?,?,?,?,'',?,?,?,?)
			ON CONFLICT(id) DO UPDATE SET enabled=excluded.enabled, consent=excluded.consent, base_url=excluded.base_url,
				model=excluded.model, timeout_sec=excluded.timeout_sec, max_tokens=excluded.max_tokens,
				daily_limit=excluded.daily_limit, updated_at=excluded.updated_at`,
			aiEnabled, aiConsent, aiCfg.BaseURL, aiCfg.Model, aiCfg.TimeoutSec, aiCfg.MaxTokens, aiCfg.DailyLimit, now); aerr != nil {
			return nil, fmt.Errorf("导入 AI 设置失败: %w", aerr)
		}
		result.AISettingsUpdated = true
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("提交导入事务失败: %w", err)
	}
	return result, nil
}
