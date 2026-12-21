// Package store 封装 SQLite 的建表迁移与数据访问。
package store

import "time"

// User 表示一个管理后台账号。
type User struct {
	ID           int64  `json:"id"`
	Username     string `json:"username"`
	PasswordHash string `json:"-"`
	Role         string `json:"role"` // admin / member
	Disabled     bool   `json:"disabled"`
	CreatedAt    string `json:"created_at"`
	UpdatedAt    string `json:"updated_at"`
	LastLoginAt  string `json:"last_login_at,omitempty"`

	// TOTP 两步验证字段（密钥与待确认密钥加密存储，恢复码仅存哈希，均不序列化到前端）。
	TOTPEnabled          bool   `json:"totp_enabled"`
	TOTPSecretEnc        string `json:"-"`
	TOTPPendingSecretEnc string `json:"-"`
	TOTPPendingExpiresAt string `json:"-"`
	TOTPRecoveryHashes   string `json:"-"`
	TOTPLastUsedStep     int64  `json:"-"`
	TOTPEnabledAt        string `json:"totp_enabled_at,omitempty"`

	// BotIDs 是成员可访问的机器人 ID 列表（仅用户管理接口填充；空切片表示可访问全部）。
	BotIDs []int64 `json:"bot_ids,omitempty"`
}

// SessionInfo 是管理页展示的登录会话视图（ID 为 token 哈希前 12 位）。
type SessionInfo struct {
	ID        string `json:"id"`
	UserID    int64  `json:"user_id"`
	Username  string `json:"username"`
	Role      string `json:"role"`
	IP        string `json:"ip"`
	UserAgent string `json:"user_agent"`
	CreatedAt string `json:"created_at"`
	ExpiresAt string `json:"expires_at"`
	Current   bool   `json:"current,omitempty"`
}

// Session 表示登录会话（数据库里只保存 token 的 SHA-256 哈希）。
type Session struct {
	TokenHash string
	UserID    int64
	CreatedAt string
	ExpiresAt string
	IP        string
	UserAgent string
}

// AuditLog 表示一条关键操作审计记录。
type AuditLog struct {
	ID        int64  `json:"id"`
	Actor     string `json:"actor"`
	Action    string `json:"action"`
	Detail    string `json:"detail"`
	IP        string `json:"ip"`
	CreatedAt string `json:"created_at"`
}

// Bot 表示一个企业微信自建应用机器人配置。
type Bot struct {
	ID                int64  `json:"id"`
	Name              string `json:"name"`
	RouteSuffix       string `json:"route_suffix"`
	CorpID            string `json:"corpid"`
	CorpSecretEnc     string `json:"-"`
	AgentID           int64  `json:"agentid"`
	CallbackToken     string `json:"-"`
	CallbackAESKeyEnc string `json:"-"`
	ReceiveID         string `json:"receive_id"`
	ToUser            string `json:"touser"`
	ToParty           string `json:"toparty"`
	ToTag             string `json:"totag"`
	SendKeyHash       string `json:"-"`
	SendKeyHint       string `json:"sendkey_hint"`
	Enabled           bool   `json:"enabled"`
	// CaptchaExtractEnabled 表示发送到微信前是否自动提取验证码并按纯文本重排（默认开启）。
	CaptchaExtractEnabled bool   `json:"captcha_extract_enabled"`
	TokenVerifiedAt       string `json:"token_verified_at,omitempty"`
	CallbackVerifiedAt    string `json:"callback_verified_at,omitempty"`
	TestSentAt            string `json:"test_sent_at,omitempty"`
	DeletedAt             string `json:"-"`
	CreatedAt             string `json:"created_at"`
	UpdatedAt             string `json:"updated_at"`
}

// Message 表示一条收发消息记录。
type Message struct {
	ID        int64  `json:"id"`
	BotID     int64  `json:"bot_id"`
	Direction string `json:"direction"` // in / out
	MsgType   string `json:"msg_type"`
	Sender    string `json:"sender"`
	Content   string `json:"content"`
	MediaID   string `json:"media_id"`
	Source    string `json:"source"`
	// SourceLabel 是来源的可读说明（如推送令牌名、测试操作人、规则名/计划名），用于审计区分来源程序。
	SourceLabel string `json:"source_label,omitempty"`
	// SourceIP 是调用方 IP（推送/测试请求优先取反向代理传入的真实客户端 IP）。
	SourceIP string `json:"source_ip,omitempty"`
	// SourceUserAgent 是调用方 User-Agent（截断保存，便于排查具体客户端）。
	SourceUserAgent string `json:"source_user_agent,omitempty"`
	Status          string `json:"status"`
	Error           string `json:"error,omitempty"`
	ReplyTo         int64  `json:"reply_to,omitempty"`
	Extra           string `json:"extra,omitempty"`
	CreatedAt       string `json:"created_at"`
	// MediaExpired 表示该消息的媒体文件因保留期清理已过期（消息文本仍保留）。
	MediaExpired bool `json:"media_expired,omitempty"`

	// 以下为联表查询出的附加字段，不落库。
	BotRoute          string `json:"bot_route,omitempty"`
	BotName           string `json:"bot_name,omitempty"`
	HasMedia          bool   `json:"has_media,omitempty"`
	MediaMime         string `json:"media_mime,omitempty"`
	MediaSize         int64  `json:"media_size,omitempty"`
	MediaOriginalName string `json:"media_original_name,omitempty"`
	MediaHasThumb     bool   `json:"media_has_thumb,omitempty"`
	DeliveryStatus    string `json:"delivery_status,omitempty"`
	DeliveryError     string `json:"delivery_error,omitempty"`
	DeliveryID        int64  `json:"delivery_id,omitempty"`
	DeliveryTries     int    `json:"delivery_attempts,omitempty"`
}

// MessageMedia 表示一条消息关联的本地媒体文件（图片/语音/视频/文件等）。
type MessageMedia struct {
	ID                int64  `json:"id"`
	MessageID         int64  `json:"message_id"`
	RelativePath      string `json:"-"`
	MediaKind         string `json:"media_kind,omitempty"` // image / voice / video / file
	Mime              string `json:"mime"`
	Size              int64  `json:"size"`
	SHA256            string `json:"sha256"`
	OriginalName      string `json:"original_name,omitempty"`
	ThumbRelativePath string `json:"-"`
	ThumbMime         string `json:"thumb_mime,omitempty"`
	CreatedAt         string `json:"created_at"`
}

// BotSendKey 表示机器人下的一条额外推送令牌（与主 sendkey 等价，可单独撤销）。
type BotSendKey struct {
	ID         int64  `json:"id"`
	BotID      int64  `json:"bot_id"`
	Name       string `json:"name"`
	KeyHash    string `json:"-"`
	KeyHint    string `json:"key_hint"`
	Enabled    bool   `json:"enabled"`
	CreatedAt  string `json:"created_at"`
	LastUsedAt string `json:"last_used_at,omitempty"`
}

// SendKeyRecord 是发送令牌哈希与所属机器人的索引记录（用于推送接口反查机器人）。
type SendKeyRecord struct {
	BotID   int64
	KeyID   int64 // 0 表示机器人主 sendkey
	KeyHash string
}

// MediaUploadCache 表示出站图片在企业微信侧的临时素材缓存（避免重复上传同一张图）。
type MediaUploadCache struct {
	BotID        int64  `json:"bot_id"`
	SHA256       string `json:"sha256"`
	MediaType    string `json:"media_type"`
	WecomMediaID string `json:"wecom_media_id"`
	ExpiresAt    string `json:"expires_at"`
	CreatedAt    string `json:"created_at"`
}

// KeywordRule 表示一条自动回复规则（只作用于指定机器人）。
type KeywordRule struct {
	ID               int64    `json:"id"`
	BotID            int64    `json:"bot_id"`
	Name             string   `json:"name"`
	Enabled          bool     `json:"enabled"`
	Priority         int      `json:"priority"`
	MatchType        string   `json:"match_type"`   // exact / contains / prefix / regex / all
	TriggerType      string   `json:"trigger_type"` // text / image / any
	CaseInsensitive  bool     `json:"case_insensitive"`
	Keywords         []string `json:"keywords"` // 关键词或正则表达式列表
	ForwardWebhook   bool     `json:"forward_webhook"`
	ReplyType        string   `json:"reply_type"` // text / markdown / textcard
	ReplyContent     string   `json:"reply_content"`
	ReplyTitle       string   `json:"reply_title,omitempty"`
	ReplyDescription string   `json:"reply_description,omitempty"`
	ReplyURL         string   `json:"reply_url,omitempty"`
	ReplyBtnTxt      string   `json:"reply_btntxt,omitempty"`
	CooldownSec      int      `json:"cooldown_sec"`
	HitCount         int64    `json:"hit_count"`
	LastHitAt        string   `json:"last_hit_at,omitempty"`
	LastReplyStatus  string   `json:"last_reply_status,omitempty"`
	LastError        string   `json:"last_error,omitempty"`
	CreatedAt        string   `json:"created_at"`
	UpdatedAt        string   `json:"updated_at"`

	// AI 为规则级 AI 生成回复配置（不落 keyword_rules 表，仅接口与导出时附加）。
	AI *AIRuleConfig `json:"ai,omitempty"`
}

// AISettings 表示全局 AI 配置（单行表 ai_settings，API Key 加密保存且不序列化到前端）。
type AISettings struct {
	Enabled bool `json:"enabled"`
	// Consent 表示管理员已明确知情同意：启用后消息内容与提示词会发送给所选 AI 服务商。
	Consent          bool   `json:"consent"`
	BaseURL          string `json:"base_url"`
	Model            string `json:"model"`
	APIKeyEnc        string `json:"-"`
	APIKeyConfigured bool   `json:"api_key_configured"`
	TimeoutSec       int    `json:"timeout_sec"`
	MaxTokens        int    `json:"max_tokens"`
	DailyLimit       int    `json:"daily_limit"`
	UpdatedAt        string `json:"updated_at,omitempty"`
}

// AIRuleConfig 表示某条关键词规则的 AI 生成回复配置。
type AIRuleConfig struct {
	RuleID          int64  `json:"rule_id,omitempty"`
	Enabled         bool   `json:"enabled"`
	SystemPrompt    string `json:"system_prompt"`
	KnowledgeText   string `json:"knowledge_text"`
	ContextMessages int    `json:"context_messages"`
	FallbackReply   string `json:"fallback_reply"`
	UpdatedAt       string `json:"updated_at,omitempty"`
}

// AIUsage 表示某天的 AI 调用统计（按 Asia/Shanghai 自然日聚合）。
type AIUsage struct {
	Day              string `json:"day"`
	Calls            int64  `json:"calls"`
	Failures         int64  `json:"failures"`
	PromptTokens     int64  `json:"prompt_tokens"`
	CompletionTokens int64  `json:"completion_tokens"`
}

// AutoReplySettings 表示机器人级自动回复设置（总开关、静默时段与单人限频）。
type AutoReplySettings struct {
	BotID                      int64  `json:"bot_id"`
	Enabled                    bool   `json:"enabled"`
	QuietStart                 string `json:"quiet_start"`
	QuietEnd                   string `json:"quiet_end"`
	MaxRepliesPerHourPerSender int    `json:"max_replies_per_hour_per_sender"`
	UpdatedAt                  string `json:"updated_at,omitempty"`
}

// OutboundWebhook 表示收到消息后转发到的目标地址配置。
type OutboundWebhook struct {
	ID        int64  `json:"id"`
	BotID     int64  `json:"bot_id"`
	URL       string `json:"url"`
	SecretEnc string `json:"-"`
	Enabled   bool   `json:"enabled"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// Delivery 表示一次出站 webhook 投递记录。
type Delivery struct {
	ID             int64  `json:"id"`
	MessageID      int64  `json:"message_id"`
	WebhookID      int64  `json:"webhook_id"`
	Status         string `json:"status"` // pending / success / failed
	Attempts       int    `json:"attempts"`
	LastStatusCode int    `json:"last_status_code"`
	LastError      string `json:"last_error"`
	CreatedAt      string `json:"created_at"`
	UpdatedAt      string `json:"updated_at"`
	MessageContent string `json:"message_content,omitempty"`
	MessageSender  string `json:"message_sender,omitempty"`
}

// APIToken 表示用于后端拉取消息的只读 API Token。
type APIToken struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	TokenHash  string `json:"-"`
	TokenHint  string `json:"token_hint"`
	BotID      int64  `json:"bot_id"` // 0 表示可读全部机器人
	BotRoute   string `json:"bot_route,omitempty"`
	BotName    string `json:"bot_name,omitempty"`
	CreatedAt  string `json:"created_at"`
	LastUsedAt string `json:"last_used_at,omitempty"`
	ExpiresAt  string `json:"expires_at,omitempty"` // 空串表示永不过期
}

// IsExpired 判断 API Token 在指定时间是否已过期。
//
// 参数：now 为当前时间。
// 返回值：ExpiresAt 非空且早于等于 now 时返回 true。
func (t *APIToken) IsExpired(now time.Time) bool {
	if t.ExpiresAt == "" {
		return false
	}
	exp, err := time.Parse(time.RFC3339, t.ExpiresAt)
	if err != nil {
		return true
	}
	return !now.Before(exp)
}

// MessageFilter 是消息查询的过滤与分页条件。
type MessageFilter struct {
	Query     string
	Direction string
	BotID     int64   // 0 表示不按机器人过滤
	BotIDs    []int64 // 非空时仅返回这些机器人的消息（成员权限过滤）
	Type      string  // 消息类型（text/markdown/image/textcard/voice/video/file/location/link 等）
	Source    string  // 来源（wecom/api/webhook/admin/keyword/schedule/dev 等）
	HasMedia  bool    // 仅看带媒体的消息
	From      string  // RFC3339 起始时间（含）
	To        string  // RFC3339 结束时间（含）
	Page      int
	Size      int
}
