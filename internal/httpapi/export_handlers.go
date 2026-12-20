package httpapi

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"golang.org/x/crypto/scrypt"

	"wecom-notice/internal/ai"
	"wecom-notice/internal/store"
)

// exportEnvelope 是加密配置导出文件的外层结构。
type exportEnvelope struct {
	Format     string `json:"format"`
	Version    int    `json:"version"`
	ExportedAt string `json:"exported_at"`
	KDF        string `json:"kdf"`
	Salt       string `json:"salt"`
	Cipher     string `json:"cipher"`
	Nonce      string `json:"nonce"`
	Ciphertext string `json:"ciphertext"`
}

// exportPayload 是加密文件内部的明文配置结构（仅配置，不含用户账号、消息、媒体）。
type exportPayload struct {
	ExportedAt string            `json:"exported_at"`
	Bots       []exportBot       `json:"bots"`
	APITokens  []exportToken     `json:"api_tokens"`
	Settings   map[string]string `json:"settings"`
	// AISettings 为 AI 非敏感配置（不含 API Key；导入后需重新填写 Key）。
	AISettings *exportAISettings `json:"ai_settings,omitempty"`
}

// exportAISettings 是导出文件中的 AI 非敏感配置（不含 API Key）。
type exportAISettings struct {
	Enabled    bool   `json:"enabled"`
	Consent    bool   `json:"consent"`
	BaseURL    string `json:"base_url"`
	Model      string `json:"model"`
	TimeoutSec int    `json:"timeout_sec"`
	MaxTokens  int    `json:"max_tokens"`
	DailyLimit int    `json:"daily_limit"`
}

// exportAIKeywordConfig 是导出文件中的规则级 AI 配置（提示词、参考知识、上下文与备用回复）。
type exportAIKeywordConfig struct {
	Enabled         bool   `json:"enabled"`
	SystemPrompt    string `json:"system_prompt"`
	KnowledgeText   string `json:"knowledge_text"`
	ContextMessages int    `json:"context_messages"`
	FallbackReply   string `json:"fallback_reply"`
}

// exportBot 是导出文件中的机器人配置（凭据为明文，整体由导出密码加密保护）。
type exportBot struct {
	Name               string                   `json:"name"`
	RouteSuffix        string                   `json:"route_suffix"`
	CorpID             string                   `json:"corpid"`
	CorpSecret         string                   `json:"corpsecret"`
	AgentID            int64                    `json:"agentid"`
	CallbackToken      string                   `json:"callback_token"`
	CallbackAESKey     string                   `json:"callback_aeskey"`
	ReceiveID          string                   `json:"receive_id"`
	ToUser             string                   `json:"to_user"`
	ToParty            string                   `json:"to_party"`
	ToTag              string                   `json:"to_tag"`
	SendKeyHash        string                   `json:"sendkey_hash"`
	SendKeyHint        string                   `json:"sendkey_hint"`
	Enabled            bool                     `json:"enabled"`
	CaptchaExtract     *bool                    `json:"captcha_extract_enabled,omitempty"`
	TokenVerifiedAt    string                   `json:"token_verified_at,omitempty"`
	CallbackVerifiedAt string                   `json:"callback_verified_at,omitempty"`
	TestSentAt         string                   `json:"test_sent_at,omitempty"`
	Webhook            *exportWebhook           `json:"webhook,omitempty"`
	KeywordRules       []exportKeywordRule      `json:"keyword_rules"`
	SendKeys           []exportSendKey          `json:"send_keys"`
	AutoReplySettings  *exportAutoReplySettings `json:"auto_reply_settings,omitempty"`
	ScheduledMessages  []exportScheduledMessage `json:"scheduled_messages,omitempty"`
}

// exportScheduledMessage 是导出文件中的定时发送计划（不含运行统计与 ID）。
type exportScheduledMessage struct {
	Name         string                `json:"name"`
	Enabled      bool                  `json:"enabled"`
	ScheduleType string                `json:"schedule_type"`
	RunAt        string                `json:"run_at,omitempty"`
	TimeOfDay    string                `json:"time_of_day,omitempty"`
	Weekdays     []int                 `json:"weekdays"`
	CronExpr     string                `json:"cron_expr,omitempty"`
	Timezone     string                `json:"timezone"`
	Payload      store.SchedulePayload `json:"payload"`
	CreatedBy    string                `json:"created_by,omitempty"`
	CreatedAt    string                `json:"created_at,omitempty"`
	UpdatedAt    string                `json:"updated_at,omitempty"`
}

// exportAutoReplySettings 是导出文件中的机器人级自动回复设置。
type exportAutoReplySettings struct {
	Enabled                    bool   `json:"enabled"`
	QuietStart                 string `json:"quiet_start"`
	QuietEnd                   string `json:"quiet_end"`
	MaxRepliesPerHourPerSender int    `json:"max_replies_per_hour_per_sender"`
}

// exportWebhook 是导出文件中的出站 webhook 配置。
type exportWebhook struct {
	URL     string `json:"url"`
	Secret  string `json:"secret"`
	Enabled bool   `json:"enabled"`
}

// exportKeywordRule 是导出文件中的自动回复规则（不含自增 ID 与机器人 ID）。
type exportKeywordRule struct {
	Name             string                 `json:"name"`
	Enabled          bool                   `json:"enabled"`
	Priority         int                    `json:"priority"`
	MatchType        string                 `json:"match_type"`
	TriggerType      string                 `json:"trigger_type,omitempty"`
	CaseInsensitive  bool                   `json:"case_insensitive"`
	Keywords         []string               `json:"keywords"`
	ForwardWebhook   *bool                  `json:"forward_webhook,omitempty"`
	ReplyType        string                 `json:"reply_type"`
	ReplyContent     string                 `json:"reply_content"`
	ReplyTitle       string                 `json:"reply_title,omitempty"`
	ReplyDescription string                 `json:"reply_description,omitempty"`
	ReplyURL         string                 `json:"reply_url,omitempty"`
	ReplyBtnTxt      string                 `json:"reply_btntxt,omitempty"`
	CooldownSec      int                    `json:"cooldown_sec"`
	CreatedAt        string                 `json:"created_at,omitempty"`
	UpdatedAt        string                 `json:"updated_at,omitempty"`
	AI               *exportAIKeywordConfig `json:"ai,omitempty"`
}

// exportSendKey 是导出文件中的额外推送令牌（只含哈希，不含明文）。
type exportSendKey struct {
	Name       string `json:"name"`
	KeyHash    string `json:"key_hash"`
	KeyHint    string `json:"key_hint"`
	Enabled    bool   `json:"enabled"`
	CreatedAt  string `json:"created_at,omitempty"`
	LastUsedAt string `json:"last_used_at,omitempty"`
}

// exportToken 是导出文件中的读取 API Token（只含哈希，按机器人路由标识作用域）。
type exportToken struct {
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	TokenHash  string `json:"token_hash"`
	TokenHint  string `json:"token_hint"`
	BotRoute   string `json:"bot_route,omitempty"`
	CreatedAt  string `json:"created_at,omitempty"`
	LastUsedAt string `json:"last_used_at,omitempty"`
	ExpiresAt  string `json:"expires_at,omitempty"`
}

// exportFormatName 与 exportFormatVersion 标识导出文件格式
// （v2 在 v1 基础上增加自动回复新字段与设置；v3 增加定时计划与 Token 过期时间；
// v4 增加 AI 非敏感设置与规则级 AI 配置（不含 API Key），仍兼容解密 v1/v2/v3）。
const (
	exportFormatName    = "wecom-notice-export"
	exportFormatVersion = 4
)

// exportAAD 返回指定导出文件版本对应的附加认证数据（AES-GCM AAD）。
//
// 参数：version 为导出信封版本（1 或 2）。
// 返回值：AAD 字节串。
func exportAAD(version int) []byte {
	return []byte(fmt.Sprintf("wecom-notice-export:v%d", version))
}

// encryptExportPayload 使用 scrypt 派生密钥 + AES-256-GCM 加密配置明文，生成导出文件结构。
//
// 参数：payload 为明文配置；password 为导出密码（至少 8 位）。
// 返回值：导出文件结构；加密失败返回 error。
func encryptExportPayload(payload *exportPayload, password string) (*exportEnvelope, error) {
	if len(password) < 8 {
		return nil, errors.New("导出密码至少需要 8 个字符")
	}
	plain, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("序列化导出配置失败: %w", err)
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, fmt.Errorf("生成随机盐失败: %w", err)
	}
	key, err := scrypt.Key([]byte(password), salt, 32768, 8, 1, 32)
	if err != nil {
		return nil, fmt.Errorf("派生加密密钥失败: %w", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("生成随机 nonce 失败: %w", err)
	}
	ciphertext := gcm.Seal(nil, nonce, plain, exportAAD(exportFormatVersion))
	return &exportEnvelope{
		Format:     exportFormatName,
		Version:    exportFormatVersion,
		ExportedAt: payload.ExportedAt,
		KDF:        "scrypt",
		Salt:       base64.StdEncoding.EncodeToString(salt),
		Cipher:     "aes-256-gcm",
		Nonce:      base64.StdEncoding.EncodeToString(nonce),
		Ciphertext: base64.StdEncoding.EncodeToString(ciphertext),
	}, nil
}

// decryptExportEnvelope 校验导出文件格式并解密出明文配置。
//
// 参数：env 为导出文件结构；password 为导出密码。
// 返回值：明文配置；格式错误、密码错误或内容损坏返回 error。
func decryptExportEnvelope(env *exportEnvelope, password string) (*exportPayload, error) {
	if env == nil || env.Format != exportFormatName {
		return nil, errors.New("这不是有效的消息中转站导出文件")
	}
	if env.Version < 1 || env.Version > exportFormatVersion || env.KDF != "scrypt" || env.Cipher != "aes-256-gcm" {
		return nil, errors.New("导出文件版本或加密方式不受支持")
	}
	salt, err := base64.StdEncoding.DecodeString(env.Salt)
	if err != nil {
		return nil, errors.New("导出文件数据损坏（salt）")
	}
	nonce, err := base64.StdEncoding.DecodeString(env.Nonce)
	if err != nil {
		return nil, errors.New("导出文件数据损坏（nonce）")
	}
	ciphertext, err := base64.StdEncoding.DecodeString(env.Ciphertext)
	if err != nil {
		return nil, errors.New("导出文件数据损坏（密文）")
	}
	key, err := scrypt.Key([]byte(password), salt, 32768, 8, 1, 32)
	if err != nil {
		return nil, fmt.Errorf("派生解密密钥失败: %w", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(nonce) != gcm.NonceSize() {
		return nil, errors.New("导出文件数据损坏（nonce 长度）")
	}
	plain, err := gcm.Open(nil, nonce, ciphertext, exportAAD(env.Version))
	if err != nil {
		return nil, errors.New("密码不正确或导出文件已损坏")
	}
	var payload exportPayload
	if err := json.Unmarshal(plain, &payload); err != nil {
		return nil, fmt.Errorf("解析导出配置失败: %w", err)
	}
	if len(payload.Bots) == 0 {
		return nil, errors.New("导出文件中没有机器人配置")
	}
	return &payload, nil
}

// parseExportData 将请求中的 export_data（可能是对象或字符串）解析为导出文件结构。
//
// 参数：raw 为原始 JSON 字段。
// 返回值：导出文件结构；格式错误返回 error。
func parseExportData(raw json.RawMessage) (*exportEnvelope, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, errors.New("请提供导出文件内容")
	}
	var data []byte
	if strings.HasPrefix(trimmed, "\"") {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return nil, errors.New("导出文件内容格式不正确")
		}
		data = []byte(text)
	} else {
		data = []byte(trimmed)
	}
	if len(data) > 4<<20 {
		return nil, errors.New("导出文件过大")
	}
	var env exportEnvelope
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, errors.New("无法解析导出文件 JSON，请确认上传的是正确的导出文件")
	}
	return &env, nil
}

// validateExportPayload 校验导入配置中的机器人路由与关键词规则合法性，并检查路由重复。
//
// 参数：payload 为解密后的明文配置。
// 返回值：校验失败返回中文错误。
func validateExportPayload(payload *exportPayload) error {
	if payload == nil || len(payload.Bots) == 0 {
		return errors.New("导出文件中没有机器人配置")
	}
	seenRoutes := make(map[string]bool)
	for i := range payload.Bots {
		b := &payload.Bots[i]
		route := strings.ToLower(strings.TrimSpace(b.RouteSuffix))
		if route == "" {
			return fmt.Errorf("第 %d 个机器人缺少推送路径", i+1)
		}
		if seenRoutes[route] {
			return fmt.Errorf("导出文件中存在重复的推送路径: %s", route)
		}
		if err := validateRouteSuffix(route); err != nil {
			return fmt.Errorf("机器人推送路径不合法（%s）: %s", route, err.Error())
		}
		seenRoutes[route] = true
		for j := range b.KeywordRules {
			r := &b.KeywordRules[j]
			matchType := strings.ToLower(strings.TrimSpace(r.MatchType))
			if matchType == "" {
				matchType = "contains"
			}
			switch matchType {
			case "exact", "contains", "prefix", "regex", "all":
			default:
				return fmt.Errorf("机器人 %s 的第 %d 条自动回复规则匹配方式不合法: %s", route, j+1, r.MatchType)
			}
			triggerType := strings.ToLower(strings.TrimSpace(r.TriggerType))
			if triggerType == "" {
				triggerType = "text"
			}
			switch triggerType {
			case "text", "image", "any":
			default:
				return fmt.Errorf("机器人 %s 的第 %d 条自动回复规则触发类型不合法: %s", route, j+1, r.TriggerType)
			}
			replyType := strings.ToLower(strings.TrimSpace(r.ReplyType))
			if replyType == "" {
				replyType = "text"
			}
			switch replyType {
			case "text", "markdown":
				if strings.TrimSpace(r.ReplyContent) == "" {
					return fmt.Errorf("机器人 %s 的第 %d 条自动回复规则回复内容为空", route, j+1)
				}
				limit := 2048
				if replyType == "markdown" {
					limit = 4096
				}
				if len([]byte(r.ReplyContent)) > limit {
					return fmt.Errorf("机器人 %s 的第 %d 条自动回复规则回复内容超过企业微信长度限制", route, j+1)
				}
			case "textcard":
				if strings.TrimSpace(r.ReplyTitle) == "" || strings.TrimSpace(r.ReplyURL) == "" {
					return fmt.Errorf("机器人 %s 的第 %d 条自动回复规则为链接卡片但缺少标题或链接", route, j+1)
				}
				if !strings.HasPrefix(strings.TrimSpace(r.ReplyURL), "http://") && !strings.HasPrefix(strings.TrimSpace(r.ReplyURL), "https://") {
					return fmt.Errorf("机器人 %s 的第 %d 条自动回复规则链接卡片跳转链接不合法", route, j+1)
				}
			default:
				return fmt.Errorf("机器人 %s 的第 %d 条自动回复规则回复类型不合法: %s", route, j+1, r.ReplyType)
			}
			if matchType == "all" {
				continue
			}
			if len(r.Keywords) == 0 {
				return fmt.Errorf("机器人 %s 的第 %d 条自动回复规则缺少关键词或表达式", route, j+1)
			}
			if matchType == "regex" {
				for k, expr := range r.Keywords {
					if strings.TrimSpace(expr) == "" {
						return fmt.Errorf("机器人 %s 的第 %d 条自动回复规则第 %d 个正则表达式为空", route, j+1, k+1)
					}
					if _, err := store.CompileUserRegex(strings.TrimSpace(expr), r.CaseInsensitive); err != nil {
						return fmt.Errorf("机器人 %s 的第 %d 条自动回复规则第 %d 个正则表达式语法不正确: %s", route, j+1, k+1, err.Error())
					}
				}
			}
		}
		for j := range b.ScheduledMessages {
			sm := &b.ScheduledMessages[j]
			if strings.TrimSpace(sm.Name) == "" {
				return fmt.Errorf("机器人 %s 的第 %d 个定时计划缺少名称", route, j+1)
			}
			switch strings.ToLower(strings.TrimSpace(sm.ScheduleType)) {
			case "once", "daily", "weekly", "cron":
			default:
				return fmt.Errorf("机器人 %s 的第 %d 个定时计划类型不合法: %s", route, j+1, sm.ScheduleType)
			}
			msgType := strings.ToLower(strings.TrimSpace(sm.Payload.MsgType))
			switch msgType {
			case "", "text", "markdown":
				if len([]byte(sm.Payload.Content)) > 4096 {
					return fmt.Errorf("机器人 %s 的第 %d 个定时计划内容超过长度限制", route, j+1)
				}
			case "textcard":
				if strings.TrimSpace(sm.Payload.Title) == "" || strings.TrimSpace(sm.Payload.URL) == "" {
					return fmt.Errorf("机器人 %s 的第 %d 个定时计划为链接卡片但缺少标题或链接", route, j+1)
				}
			default:
				return fmt.Errorf("机器人 %s 的第 %d 个定时计划消息类型不合法: %s", route, j+1, sm.Payload.MsgType)
			}
		}
	}
	for i := range payload.APITokens {
		if exp := strings.TrimSpace(payload.APITokens[i].ExpiresAt); exp != "" {
			if _, err := time.Parse(time.RFC3339, exp); err != nil {
				return fmt.Errorf("第 %d 个 API Token 的过期时间格式不正确: %s", i+1, exp)
			}
		}
	}
	if payload.AISettings != nil {
		normalized, err := ai.NormalizeBaseURL(payload.AISettings.BaseURL)
		if err != nil {
			return fmt.Errorf("导出文件中的 AI Base URL 不合法: %s", err.Error())
		}
		payload.AISettings.BaseURL = normalized
		payload.AISettings.Model = strings.TrimSpace(payload.AISettings.Model)
		if payload.AISettings.Model == "" {
			payload.AISettings.Model = store.DefaultAIModel
		}
		if payload.AISettings.TimeoutSec < 1 || payload.AISettings.TimeoutSec > 120 {
			return errors.New("导出文件中的 AI 超时时间需要在 1 到 120 秒之间")
		}
		if payload.AISettings.MaxTokens < 32 || payload.AISettings.MaxTokens > 4096 {
			return errors.New("导出文件中的 AI 最大输出 tokens 需要在 32 到 4096 之间")
		}
		if payload.AISettings.DailyLimit < 0 || payload.AISettings.DailyLimit > 100000 {
			return errors.New("导出文件中的 AI 每日调用上限需要在 0 到 100000 之间")
		}
	}
	for i := range payload.Bots {
		for j := range payload.Bots[i].KeywordRules {
			r := &payload.Bots[i].KeywordRules[j]
			if r.AI == nil {
				continue
			}
			if r.AI.ContextMessages < 0 || r.AI.ContextMessages > aiMaxContextMessages {
				return fmt.Errorf("机器人 %s 的第 %d 条自动回复规则 AI 上下文条数不合法", payload.Bots[i].RouteSuffix, j+1)
			}
			if len([]rune(r.AI.SystemPrompt)) > aiMaxSystemPromptRunes || len([]rune(r.AI.KnowledgeText)) > aiMaxKnowledgeRunes {
				return fmt.Errorf("机器人 %s 的第 %d 条自动回复规则 AI 提示词或参考知识过长", payload.Bots[i].RouteSuffix, j+1)
			}
			if len([]byte(r.AI.FallbackReply)) > aiMaxFallbackBytes {
				return fmt.Errorf("机器人 %s 的第 %d 条自动回复规则 AI 备用回复超过长度限制", payload.Bots[i].RouteSuffix, j+1)
			}
			if r.AI.Enabled && strings.EqualFold(strings.TrimSpace(r.ReplyType), "textcard") {
				return fmt.Errorf("机器人 %s 的第 %d 条自动回复规则为链接卡片，不支持启用 AI 回复", payload.Bots[i].RouteSuffix, j+1)
			}
		}
	}
	return nil
}

// handleConfigExport 导出加密配置：包含机器人凭据、回调凭据、webhook 密钥、关键词规则、Token 哈希与设置，不包含账号/消息/媒体。
//
// 参数：w 为响应写入器；r 为请求（JSON：{"password": "..."}）。
// 返回值：无。
func (s *Server) handleConfigExport(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &req, 16<<10) {
		return
	}
	if len([]rune(req.Password)) < 8 {
		writeErr(w, http.StatusBadRequest, "导出密码至少需要 8 个字符")
		return
	}
	raw, err := s.store.ExportRawConfig()
	if err != nil {
		slog.Error("导出配置失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "导出配置失败")
		return
	}
	payload := &exportPayload{
		ExportedAt: raw.ExportedAt,
		Bots:       make([]exportBot, 0, len(raw.Bots)),
		APITokens:  make([]exportToken, 0, len(raw.APITokens)),
		Settings:   raw.Settings,
	}
	if raw.AISettings != nil {
		// 仅导出 AI 非敏感设置，绝不导出 API Key（无论明文还是密文）。
		payload.AISettings = &exportAISettings{
			Enabled: raw.AISettings.Enabled, Consent: raw.AISettings.Consent,
			BaseURL: raw.AISettings.BaseURL, Model: raw.AISettings.Model,
			TimeoutSec: raw.AISettings.TimeoutSec, MaxTokens: raw.AISettings.MaxTokens,
			DailyLimit: raw.AISettings.DailyLimit,
		}
	}
	for i := range raw.Bots {
		rb := &raw.Bots[i]
		secret, derr := s.decryptOptional(rb.CorpSecretEnc)
		if derr != nil {
			writeErr(w, http.StatusInternalServerError, "解密机器人 Secret 失败，无法导出")
			return
		}
		aesKey, derr := s.decryptOptional(rb.CallbackAESKeyEnc)
		if derr != nil {
			writeErr(w, http.StatusInternalServerError, "解密回调 EncodingAESKey 失败，无法导出")
			return
		}
		captchaEnabled := rb.CaptchaExtract
		item := exportBot{
			Name: rb.Name, RouteSuffix: rb.RouteSuffix, CorpID: rb.CorpID, CorpSecret: secret,
			AgentID: rb.AgentID, CallbackToken: rb.CallbackToken, CallbackAESKey: aesKey,
			ReceiveID: rb.ReceiveID, ToUser: rb.ToUser, ToParty: rb.ToParty, ToTag: rb.ToTag,
			SendKeyHash: rb.SendKeyHash, SendKeyHint: rb.SendKeyHint, Enabled: rb.Enabled,
			CaptchaExtract:  &captchaEnabled,
			TokenVerifiedAt: rb.TokenVerifiedAt, CallbackVerifiedAt: rb.CallbackVerifiedAt, TestSentAt: rb.TestSentAt,
			KeywordRules: make([]exportKeywordRule, 0, len(rb.KeywordRules)),
			SendKeys:     make([]exportSendKey, 0, len(rb.SendKeys)),
		}
		if rb.AutoReplySettings != nil {
			item.AutoReplySettings = &exportAutoReplySettings{
				Enabled:                    rb.AutoReplySettings.Enabled,
				QuietStart:                 rb.AutoReplySettings.QuietStart,
				QuietEnd:                   rb.AutoReplySettings.QuietEnd,
				MaxRepliesPerHourPerSender: rb.AutoReplySettings.MaxRepliesPerHourPerSender,
			}
		}
		if rb.Webhook != nil {
			whSecret, werr := s.decryptOptional(rb.Webhook.SecretEnc)
			if werr != nil {
				writeErr(w, http.StatusInternalServerError, "解密 webhook 密钥失败，无法导出")
				return
			}
			item.Webhook = &exportWebhook{URL: rb.Webhook.URL, Secret: whSecret, Enabled: rb.Webhook.Enabled}
		}
		for _, rule := range rb.KeywordRules {
			forward := rule.ForwardWebhook
			itemRule := exportKeywordRule{
				Name: rule.Name, Enabled: rule.Enabled, Priority: rule.Priority, MatchType: rule.MatchType,
				TriggerType: rule.TriggerType, CaseInsensitive: rule.CaseInsensitive, Keywords: rule.Keywords,
				ForwardWebhook: &forward, ReplyType: rule.ReplyType, ReplyContent: rule.ReplyContent,
				ReplyTitle: rule.ReplyTitle, ReplyDescription: rule.ReplyDescription, ReplyURL: rule.ReplyURL,
				ReplyBtnTxt: rule.ReplyBtnTxt, CooldownSec: rule.CooldownSec, CreatedAt: rule.CreatedAt, UpdatedAt: rule.UpdatedAt,
			}
			if rule.AI != nil {
				itemRule.AI = &exportAIKeywordConfig{
					Enabled: rule.AI.Enabled, SystemPrompt: rule.AI.SystemPrompt, KnowledgeText: rule.AI.KnowledgeText,
					ContextMessages: rule.AI.ContextMessages, FallbackReply: rule.AI.FallbackReply,
				}
			}
			item.KeywordRules = append(item.KeywordRules, itemRule)
		}
		for _, key := range rb.SendKeys {
			item.SendKeys = append(item.SendKeys, exportSendKey{
				Name: key.Name, KeyHash: key.KeyHash, KeyHint: key.KeyHint, Enabled: key.Enabled,
				CreatedAt: key.CreatedAt, LastUsedAt: key.LastUsedAt,
			})
		}
		for _, sm := range rb.ScheduledMessages {
			weekdays := sm.Weekdays
			if weekdays == nil {
				weekdays = []int{}
			}
			item.ScheduledMessages = append(item.ScheduledMessages, exportScheduledMessage{
				Name: sm.Name, Enabled: sm.Enabled, ScheduleType: sm.ScheduleType, RunAt: sm.RunAt,
				TimeOfDay: sm.TimeOfDay, Weekdays: weekdays, CronExpr: sm.CronExpr, Timezone: sm.Timezone,
				Payload: sm.Payload, CreatedBy: sm.CreatedBy, CreatedAt: sm.CreatedAt, UpdatedAt: sm.UpdatedAt,
			})
		}
		payload.Bots = append(payload.Bots, item)
	}
	for _, t := range raw.APITokens {
		payload.APITokens = append(payload.APITokens, exportToken{
			Name: t.Name, Kind: t.Kind, TokenHash: t.TokenHash, TokenHint: t.TokenHint,
			BotRoute: t.BotRoute, CreatedAt: t.CreatedAt, LastUsedAt: t.LastUsedAt, ExpiresAt: t.ExpiresAt,
		})
	}
	env, err := encryptExportPayload(payload, req.Password)
	if err != nil {
		slog.Error("加密导出配置失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "加密导出配置失败")
		return
	}
	s.audit(user.Username, "config_exported", "导出了加密配置文件", clientIP(r))
	writeJSON(w, http.StatusOK, env)
}

// decryptOptional 解密可能为空的密文字段。
//
// 参数：cipherText 为密文（可能为空字符串）。
// 返回值：明文；密文非空但解密失败返回 error。
func (s *Server) decryptOptional(cipherText string) (string, error) {
	if strings.TrimSpace(cipherText) == "" {
		return "", nil
	}
	return s.box.Decrypt(cipherText)
}

// encryptOptional 加密可能为空的明文字段。
//
// 参数：plain 为明文（可能为空字符串）。
// 返回值：密文；加密失败返回 error。
func (s *Server) encryptOptional(plain string) (string, error) {
	if strings.TrimSpace(plain) == "" {
		return "", nil
	}
	return s.box.Encrypt(plain)
}

// exportPayloadToRaw 将解密后的明文配置重新加密为本机凭据，转换为存储层快照。
//
// 参数：payload 为明文配置。
// 返回值：原始快照；加密失败返回 error。
func (s *Server) exportPayloadToRaw(payload *exportPayload) (*store.RawConfigSnapshot, error) {
	raw := &store.RawConfigSnapshot{
		ExportedAt: payload.ExportedAt,
		Bots:       make([]store.RawExportBot, 0, len(payload.Bots)),
		APITokens:  make([]store.RawExportToken, 0, len(payload.APITokens)),
		Settings:   payload.Settings,
	}
	if payload.AISettings != nil {
		// 导入不包含 API Key；存储层会保留本机已有的 api_key_enc。
		raw.AISettings = &store.AISettings{
			Enabled: payload.AISettings.Enabled, Consent: payload.AISettings.Consent,
			BaseURL: payload.AISettings.BaseURL, Model: payload.AISettings.Model,
			TimeoutSec: payload.AISettings.TimeoutSec, MaxTokens: payload.AISettings.MaxTokens,
			DailyLimit: payload.AISettings.DailyLimit,
		}
	}
	if raw.ExportedAt == "" {
		raw.ExportedAt = time.Now().UTC().Format(time.RFC3339)
	}
	for i := range payload.Bots {
		b := &payload.Bots[i]
		secretEnc, err := s.encryptOptional(b.CorpSecret)
		if err != nil {
			return nil, fmt.Errorf("加密机器人 Secret 失败: %w", err)
		}
		aesEnc, err := s.encryptOptional(b.CallbackAESKey)
		if err != nil {
			return nil, fmt.Errorf("加密回调 EncodingAESKey 失败: %w", err)
		}
		captchaEnabled := true
		if b.CaptchaExtract != nil {
			captchaEnabled = *b.CaptchaExtract
		}
		item := store.RawExportBot{
			Name: strings.TrimSpace(b.Name), RouteSuffix: strings.ToLower(strings.TrimSpace(b.RouteSuffix)),
			CorpID: strings.TrimSpace(b.CorpID), CorpSecretEnc: secretEnc, AgentID: b.AgentID,
			CallbackToken: strings.TrimSpace(b.CallbackToken), CallbackAESKeyEnc: aesEnc,
			ReceiveID: strings.TrimSpace(b.ReceiveID), ToUser: strings.TrimSpace(b.ToUser),
			ToParty: strings.TrimSpace(b.ToParty), ToTag: strings.TrimSpace(b.ToTag),
			SendKeyHash: b.SendKeyHash, SendKeyHint: b.SendKeyHint, Enabled: b.Enabled,
			CaptchaExtract:  captchaEnabled,
			TokenVerifiedAt: b.TokenVerifiedAt, CallbackVerifiedAt: b.CallbackVerifiedAt, TestSentAt: b.TestSentAt,
			KeywordRules: make([]store.KeywordRule, 0, len(b.KeywordRules)),
			SendKeys:     make([]store.BotSendKey, 0, len(b.SendKeys)),
		}
		if b.AutoReplySettings != nil {
			item.AutoReplySettings = &store.AutoReplySettings{
				Enabled:                    b.AutoReplySettings.Enabled,
				QuietStart:                 strings.TrimSpace(b.AutoReplySettings.QuietStart),
				QuietEnd:                   strings.TrimSpace(b.AutoReplySettings.QuietEnd),
				MaxRepliesPerHourPerSender: b.AutoReplySettings.MaxRepliesPerHourPerSender,
			}
		}
		if b.Webhook != nil {
			whEnc, werr := s.encryptOptional(b.Webhook.Secret)
			if werr != nil {
				return nil, fmt.Errorf("加密 webhook 密钥失败: %w", werr)
			}
			item.Webhook = &store.RawExportWebhook{URL: strings.TrimSpace(b.Webhook.URL), SecretEnc: whEnc, Enabled: b.Webhook.Enabled}
		}
		for _, r := range b.KeywordRules {
			forward := true
			if r.ForwardWebhook != nil {
				forward = *r.ForwardWebhook
			}
			matchType := strings.ToLower(strings.TrimSpace(r.MatchType))
			if matchType == "" {
				matchType = "contains"
			}
			triggerType := strings.ToLower(strings.TrimSpace(r.TriggerType))
			if triggerType == "" {
				triggerType = "text"
			}
			replyType := strings.ToLower(strings.TrimSpace(r.ReplyType))
			if replyType == "" {
				replyType = "text"
			}
			ruleItem := store.KeywordRule{
				Name: r.Name, Enabled: r.Enabled, Priority: r.Priority, MatchType: matchType,
				TriggerType: triggerType, CaseInsensitive: r.CaseInsensitive, Keywords: r.Keywords,
				ForwardWebhook: forward, ReplyType: replyType, ReplyContent: r.ReplyContent,
				ReplyTitle: r.ReplyTitle, ReplyDescription: r.ReplyDescription, ReplyURL: r.ReplyURL,
				ReplyBtnTxt: r.ReplyBtnTxt, CooldownSec: r.CooldownSec, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
			}
			if r.AI != nil {
				ruleItem.AI = &store.AIRuleConfig{
					Enabled: r.AI.Enabled, SystemPrompt: strings.TrimSpace(r.AI.SystemPrompt),
					KnowledgeText: strings.TrimSpace(r.AI.KnowledgeText), ContextMessages: r.AI.ContextMessages,
					FallbackReply: strings.TrimSpace(r.AI.FallbackReply),
				}
			}
			item.KeywordRules = append(item.KeywordRules, ruleItem)
		}
		for _, k := range b.SendKeys {
			item.SendKeys = append(item.SendKeys, store.BotSendKey{
				Name: k.Name, KeyHash: k.KeyHash, KeyHint: k.KeyHint, Enabled: k.Enabled,
				CreatedAt: k.CreatedAt, LastUsedAt: k.LastUsedAt,
			})
		}
		for _, sm := range b.ScheduledMessages {
			weekdays := sm.Weekdays
			if weekdays == nil {
				weekdays = []int{}
			}
			item.ScheduledMessages = append(item.ScheduledMessages, store.ScheduledMessage{
				Name: sm.Name, Enabled: sm.Enabled, ScheduleType: strings.ToLower(strings.TrimSpace(sm.ScheduleType)),
				RunAt: strings.TrimSpace(sm.RunAt), TimeOfDay: strings.TrimSpace(sm.TimeOfDay), Weekdays: weekdays,
				CronExpr: strings.TrimSpace(sm.CronExpr), Timezone: strings.TrimSpace(sm.Timezone), Payload: sm.Payload,
				CreatedBy: sm.CreatedBy, CreatedAt: sm.CreatedAt, UpdatedAt: sm.UpdatedAt,
			})
		}
		raw.Bots = append(raw.Bots, item)
	}
	for _, t := range payload.APITokens {
		raw.APITokens = append(raw.APITokens, store.RawExportToken{
			Name: t.Name, Kind: t.Kind, TokenHash: t.TokenHash, TokenHint: t.TokenHint,
			BotRoute: strings.ToLower(strings.TrimSpace(t.BotRoute)), CreatedAt: t.CreatedAt, LastUsedAt: t.LastUsedAt,
			ExpiresAt: strings.TrimSpace(t.ExpiresAt),
		})
	}
	return raw, nil
}

// handleConfigImportPreview 解密并预览导入内容：展示每个机器人将创建/覆盖/恢复，以及规则/Token 数量。
//
// 参数：w 为响应写入器；r 为请求（export_data + password）。
// 返回值：无。
func (s *Server) handleConfigImportPreview(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	var req struct {
		ExportData json.RawMessage `json:"export_data"`
		Password   string          `json:"password"`
	}
	if !decodeJSON(w, r, &req, 5<<20) {
		return
	}
	env, err := parseExportData(req.ExportData)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	payload, err := decryptExportEnvelope(env, req.Password)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := validateExportPayload(payload); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	type botPreview struct {
		RouteSuffix   string `json:"route_suffix"`
		Name          string `json:"name"`
		Action        string `json:"action"` // create / update / restore
		RuleCount     int    `json:"rule_count"`
		SendKeyCount  int    `json:"send_key_count"`
		ScheduleCount int    `json:"schedule_count"`
		AIRuleCount   int    `json:"ai_rule_count"`
		HasWebhook    bool   `json:"has_webhook"`
	}
	botsPreview := make([]botPreview, 0, len(payload.Bots))
	rulesTotal, keysTotal, autoReplySettingsTotal, schedulesTotal, aiRulesTotal := 0, 0, 0, 0, 0
	importedRoutes := make(map[string]bool)
	for i := range payload.Bots {
		b := &payload.Bots[i]
		route := strings.ToLower(strings.TrimSpace(b.RouteSuffix))
		importedRoutes[route] = true
		action := "create"
		if existing, eerr := s.store.GetBotByRouteAny(route); eerr == nil {
			if existing.DeletedAt != "" {
				action = "restore"
			} else {
				action = "update"
			}
		}
		aiRuleCount := 0
		for j := range b.KeywordRules {
			if b.KeywordRules[j].AI != nil {
				aiRuleCount++
			}
		}
		rulesTotal += len(b.KeywordRules)
		keysTotal += len(b.SendKeys)
		schedulesTotal += len(b.ScheduledMessages)
		aiRulesTotal += aiRuleCount
		if b.AutoReplySettings != nil {
			autoReplySettingsTotal++
		}
		botsPreview = append(botsPreview, botPreview{
			RouteSuffix: route, Name: b.Name, Action: action, RuleCount: len(b.KeywordRules),
			SendKeyCount: len(b.SendKeys), ScheduleCount: len(b.ScheduledMessages), AIRuleCount: aiRuleCount, HasWebhook: b.Webhook != nil,
		})
	}
	notInExport := []string{}
	if activeBots, lerr := s.store.ListBots(); lerr == nil {
		for _, b := range activeBots {
			if !importedRoutes[strings.ToLower(b.RouteSuffix)] {
				notInExport = append(notInExport, b.RouteSuffix)
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"message": "配置已成功解密，可继续选择导入方式",
		"summary": map[string]any{
			"exported_at":               payload.ExportedAt,
			"bots":                      botsPreview,
			"bots_total":                len(payload.Bots),
			"rules_total":               rulesTotal,
			"send_keys_total":           keysTotal,
			"scheduled_total":           schedulesTotal,
			"tokens_total":              len(payload.APITokens),
			"auto_reply_settings_total": autoReplySettingsTotal,
			"settings_total":            len(payload.Settings),
			"ai_rules_total":            aiRulesTotal,
			"has_ai_settings":           payload.AISettings != nil,
			"existing_not_in_export":    notInExport,
		},
	})
}

// handleConfigImportApply 应用导入配置：支持 merge（合并）与 overwrite（覆盖）两种模式。
//
// 参数：w 为响应写入器；r 为请求（export_data + password + mode）。
// 返回值：无。
func (s *Server) handleConfigImportApply(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	var req struct {
		ExportData json.RawMessage `json:"export_data"`
		Password   string          `json:"password"`
		Mode       string          `json:"mode"`
	}
	if !decodeJSON(w, r, &req, 5<<20) {
		return
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		mode = "merge"
	}
	if mode != "merge" && mode != "overwrite" {
		writeErr(w, http.StatusBadRequest, "导入模式只支持 merge（合并）或 overwrite（覆盖）")
		return
	}
	env, err := parseExportData(req.ExportData)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	payload, err := decryptExportEnvelope(env, req.Password)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := validateExportPayload(payload); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	raw, err := s.exportPayloadToRaw(payload)
	if err != nil {
		slog.Error("准备导入配置失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "准备导入配置失败")
		return
	}
	result, err := s.store.ApplyRawConfig(raw, mode)
	if err != nil {
		slog.Error("应用导入配置失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "导入失败: "+err.Error())
		return
	}
	s.pipeline.InvalidateKeywordRules(0)
	// 凭据可能已变化，清空受影响机器人的企业微信 access_token 缓存。
	for i := range raw.Bots {
		if b, berr := s.store.GetBotByRoute(raw.Bots[i].RouteSuffix); berr == nil {
			s.wecom.InvalidateToken(b.ID)
		}
	}
	s.audit(user.Username, "config_imported", fmt.Sprintf("导入配置（%s 模式）：新增 %d、更新 %d、停用 %d 个机器人",
		mode, result.BotsCreated, result.BotsUpdated, result.BotsSoftDeleted), clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "配置导入完成", "result": result})
}
