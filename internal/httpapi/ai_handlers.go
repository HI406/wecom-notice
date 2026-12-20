package httpapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"wecom-notice/internal/ai"
	"wecom-notice/internal/store"
)

// AI 设置与摘要相关的长度 / 条数限制常量。
const (
	aiMaxSystemPromptRunes = 4000
	aiMaxKnowledgeRunes    = 8000
	aiMaxFallbackBytes     = 2048
	aiMaxContextMessages   = 20
	aiSummaryMaxMessages   = 300
	aiSummaryMaxChars      = 12000
	aiSummaryPerMessage    = 300
)

// aiRuleConfigRequest 是规则创建/更新请求中的 AI 配置字段（均为可选，便于部分更新）。
type aiRuleConfigRequest struct {
	Enabled         *bool   `json:"enabled"`
	SystemPrompt    *string `json:"system_prompt"`
	KnowledgeText   *string `json:"knowledge_text"`
	ContextMessages *int    `json:"context_messages"`
	FallbackReply   *string `json:"fallback_reply"`
}

// mergeAIRuleConfig 将请求中的 AI 配置字段合并到基础配置（空字段保持默认或原值）。
//
// 参数：base 为原配置（可为 nil，表示使用默认值）；req 为请求字段。
// 返回值：合并后的配置（RuleID 保持 base 中的值）。
func mergeAIRuleConfig(base *store.AIRuleConfig, req *aiRuleConfigRequest) *store.AIRuleConfig {
	cfg := &store.AIRuleConfig{ContextMessages: store.DefaultAIContext}
	if base != nil {
		*cfg = *base
	}
	if req == nil {
		return cfg
	}
	if req.Enabled != nil {
		cfg.Enabled = *req.Enabled
	}
	if req.SystemPrompt != nil {
		cfg.SystemPrompt = *req.SystemPrompt
	}
	if req.KnowledgeText != nil {
		cfg.KnowledgeText = *req.KnowledgeText
	}
	if req.ContextMessages != nil {
		cfg.ContextMessages = *req.ContextMessages
	}
	if req.FallbackReply != nil {
		cfg.FallbackReply = *req.FallbackReply
	}
	return cfg
}

// validateAIRuleConfig 校验并规范化规则级 AI 配置。
//
// 参数：cfg 为待校验配置（会被就地 trim）；replyType 为规则回复类型。
// 返回值：校验失败返回中文错误。
func validateAIRuleConfig(cfg *store.AIRuleConfig, replyType string) error {
	cfg.SystemPrompt = strings.TrimSpace(cfg.SystemPrompt)
	cfg.KnowledgeText = strings.TrimSpace(cfg.KnowledgeText)
	cfg.FallbackReply = strings.TrimSpace(cfg.FallbackReply)
	if utf8.RuneCountInString(cfg.SystemPrompt) > aiMaxSystemPromptRunes {
		return fmt.Errorf("AI 系统提示词不能超过 %d 个字符", aiMaxSystemPromptRunes)
	}
	if utf8.RuneCountInString(cfg.KnowledgeText) > aiMaxKnowledgeRunes {
		return fmt.Errorf("AI 参考知识不能超过 %d 个字符", aiMaxKnowledgeRunes)
	}
	if len([]byte(cfg.FallbackReply)) > aiMaxFallbackBytes {
		return fmt.Errorf("AI 备用回复超过企业微信文本长度限制（最多 %d 字节）", aiMaxFallbackBytes)
	}
	if cfg.ContextMessages < 0 || cfg.ContextMessages > aiMaxContextMessages {
		return fmt.Errorf("AI 上下文消息条数需要在 0 到 %d 之间", aiMaxContextMessages)
	}
	if cfg.Enabled && strings.EqualFold(strings.TrimSpace(replyType), "textcard") {
		return errors.New("链接卡片规则不支持 AI 生成回复，请改用文本或 Markdown 回复类型")
	}
	return nil
}

// mapAIErrorStatus 将 AI 客户端的安全错误映射为 HTTP 状态码。
//
// 参数：err 为错误。
// 返回值：HTTP 状态码。
func mapAIErrorStatus(err error) int {
	switch {
	case errors.Is(err, ai.ErrDisabled), errors.Is(err, ai.ErrNotConfigured):
		return http.StatusBadRequest
	case errors.Is(err, ai.ErrDailyLimit), errors.Is(err, ai.ErrBusy):
		return http.StatusTooManyRequests
	default:
		return http.StatusBadGateway
	}
}

// handleAISettingsGet 返回 AI 全局设置（API Key 仅返回是否已配置，不回显明文或密文）。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleAISettingsGet(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	cfg, err := s.store.GetAISettings()
	if err != nil {
		slog.Error("读取 AI 设置失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "读取 AI 设置失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"settings": cfg})
}

// handleAISettingsPut 保存 AI 全局设置（管理员 + CSRF + 审计；API Key 加密存储且不写日志）。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleAISettingsPut(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	var req struct {
		Enabled     *bool   `json:"enabled"`
		Consent     *bool   `json:"consent"`
		BaseURL     *string `json:"base_url"`
		Model       *string `json:"model"`
		APIKey      *string `json:"api_key"`
		ClearAPIKey bool    `json:"clear_api_key"`
		TimeoutSec  *int    `json:"timeout_sec"`
		MaxTokens   *int    `json:"max_tokens"`
		DailyLimit  *int    `json:"daily_limit"`
	}
	if !decodeJSON(w, r, &req, 64<<10) {
		return
	}
	current, err := s.store.GetAISettings()
	if err != nil {
		slog.Error("读取 AI 设置失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "读取 AI 设置失败")
		return
	}
	if req.Enabled != nil {
		current.Enabled = *req.Enabled
	}
	if req.Consent != nil {
		current.Consent = *req.Consent
	}
	if req.BaseURL != nil {
		trimmed := strings.TrimSpace(*req.BaseURL)
		if trimmed == "" {
			trimmed = store.DefaultAIBaseURL
		}
		current.BaseURL = trimmed
	}
	if req.Model != nil {
		trimmed := strings.TrimSpace(*req.Model)
		if trimmed == "" {
			trimmed = store.DefaultAIModel
		}
		current.Model = trimmed
	}
	if req.TimeoutSec != nil {
		current.TimeoutSec = *req.TimeoutSec
	}
	if req.MaxTokens != nil {
		current.MaxTokens = *req.MaxTokens
	}
	if req.DailyLimit != nil {
		current.DailyLimit = *req.DailyLimit
	}
	normalizedBaseURL, urlErr := ai.NormalizeBaseURL(current.BaseURL)
	if urlErr != nil {
		writeErr(w, http.StatusBadRequest, urlErr.Error())
		return
	}
	current.BaseURL = normalizedBaseURL
	if current.Model == "" || len(current.Model) > 128 || strings.ContainsAny(current.Model, " \t\r\n") {
		writeErr(w, http.StatusBadRequest, "AI 模型名称不能为空、不能包含空白，且不超过 128 个字符")
		return
	}
	if current.TimeoutSec < 1 || current.TimeoutSec > 120 {
		writeErr(w, http.StatusBadRequest, "AI 超时时间需要在 1 到 120 秒之间")
		return
	}
	if current.MaxTokens < 32 || current.MaxTokens > 4096 {
		writeErr(w, http.StatusBadRequest, "AI 最大输出 tokens 需要在 32 到 4096 之间")
		return
	}
	if current.DailyLimit < 0 || current.DailyLimit > 100000 {
		writeErr(w, http.StatusBadRequest, "AI 每日调用上限需要在 0 到 100000 之间（0 表示不限制）")
		return
	}
	// API Key：请求中提供非空值时加密覆盖；清除开关仅在未提供新 Key 时清空已有 Key。
	keyInput := ""
	keyProvided := false
	if req.APIKey != nil {
		keyProvided = true
		keyInput = strings.TrimSpace(*req.APIKey)
	}
	if keyProvided && keyInput != "" {
		if strings.ContainsAny(keyInput, " \t\r\n") {
			writeErr(w, http.StatusBadRequest, "AI API Key 不能包含空白字符")
			return
		}
		if len(keyInput) > 512 {
			writeErr(w, http.StatusBadRequest, "AI API Key 不能超过 512 个字符")
			return
		}
		encrypted, encErr := s.box.Encrypt(keyInput)
		if encErr != nil {
			slog.Error("加密 AI API Key 失败", "error", encErr)
			writeErr(w, http.StatusInternalServerError, "加密保存 API Key 失败")
			return
		}
		current.APIKeyEnc = encrypted
	} else if req.ClearAPIKey {
		current.APIKeyEnc = ""
	}
	current.APIKeyConfigured = strings.TrimSpace(current.APIKeyEnc) != ""
	if current.Enabled {
		if !current.Consent {
			writeErr(w, http.StatusBadRequest, "开启 AI 功能前需要先勾选知情同意（消息内容与提示词会发送给所选 AI 服务商）")
			return
		}
		if strings.TrimSpace(current.APIKeyEnc) == "" {
			writeErr(w, http.StatusBadRequest, "启用 AI 功能前请先填写并保存 API Key")
			return
		}
	}
	if err := s.store.SaveAISettings(current); err != nil {
		slog.Error("保存 AI 设置失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "保存 AI 设置失败")
		return
	}
	if s.ai != nil {
		s.ai.ClearCache()
	}
	s.audit(user.Username, "ai_settings_updated", fmt.Sprintf("更新 AI 配置（%s）", map[bool]string{true: "已启用", false: "未启用"}[current.Enabled]), clientIP(r))
	slog.Info("管理员更新 AI 配置", "operator", user.Username, "enabled", current.Enabled, "consent", current.Consent, "model", current.Model, "api_key_configured", current.APIKeyConfigured)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "settings": current})
}

// handleAITest 使用已保存配置发送一次固定短提示词测试 AI 服务连通性（计入用量，不记录内容）。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleAITest(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	if s.ai == nil {
		writeErr(w, http.StatusInternalServerError, "AI 组件未初始化")
		return
	}
	settings, err := s.store.GetAISettings()
	if err != nil {
		slog.Error("读取 AI 设置失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "读取 AI 设置失败")
		return
	}
	if !settings.Consent {
		writeErr(w, http.StatusBadRequest, "测试连接前请先勾选知情同意并保存")
		return
	}
	if strings.TrimSpace(settings.APIKeyEnc) == "" {
		writeErr(w, http.StatusBadRequest, "请先填写并保存 API Key 后再测试连接")
		return
	}
	if _, urlErr := ai.NormalizeBaseURL(settings.BaseURL); urlErr != nil {
		writeErr(w, http.StatusBadRequest, urlErr.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(settings.TimeoutSec+10)*time.Second)
	defer cancel()
	result, testErr := s.ai.TestConnection(ctx)
	if testErr != nil {
		slog.Warn("AI 测试连接失败", "error", testErr, "operator", user.Username)
		writeErr(w, mapAIErrorStatus(testErr), testErr.Error())
		return
	}
	s.audit(user.Username, "ai_tested", "测试 AI 服务连接成功（模型 "+result.Model+"）", clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"model":      result.Model,
		"reply":      truncate(result.Reply, 200),
		"latency_ms": result.LatencyMS,
		"usage":      result.Usage,
	})
}

// handleAIUsage 返回今日与最近 N 天（默认 7 天）的 AI 调用用量统计。
//
// 参数：w 为响应写入器；r 为请求（可选查询参数 days，1–30）。
// 返回值：无。
func (s *Server) handleAIUsage(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	days := 7
	if raw := strings.TrimSpace(r.URL.Query().Get("days")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 30 {
			writeErr(w, http.StatusBadRequest, "days 参数需要在 1 到 30 之间")
			return
		}
		days = parsed
	}
	settings, err := s.store.GetAISettings()
	if err != nil {
		slog.Error("读取 AI 设置失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "读取 AI 设置失败")
		return
	}
	zone := time.FixedZone("Asia/Shanghai", 8*3600)
	base := time.Now().In(zone)
	dayKeys := make([]string, 0, days)
	for i := days - 1; i >= 0; i-- {
		dayKeys = append(dayKeys, ai.DayKey(base.AddDate(0, 0, -i)))
	}
	rows, err := s.store.ListAIUsageSince(dayKeys[0])
	if err != nil {
		slog.Error("读取 AI 用量失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "读取 AI 用量失败")
		return
	}
	byDay := make(map[string]store.AIUsage, len(rows))
	for _, row := range rows {
		byDay[row.Day] = row
	}
	list := make([]store.AIUsage, 0, days)
	var today store.AIUsage
	for _, day := range dayKeys {
		usage, exists := byDay[day]
		if !exists {
			usage = store.AIUsage{Day: day}
		}
		list = append(list, usage)
		if day == dayKeys[len(dayKeys)-1] {
			today = usage
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"today":       today,
		"days":        list,
		"daily_limit": settings.DailyLimit,
	})
}

// buildSummaryInput 将消息列表整理为摘要输入文本（最多 300 条、约 12000 字符，单条最多 300 字符）。
//
// 参数：msgs 为按 ID 倒序返回的消息；zone 为展示用时区。
// 返回值：按时间正序拼接的文本、实际纳入条数、是否发生截断。
func buildSummaryInput(msgs []store.Message, zone *time.Location) (string, int, bool) {
	lines := make([]string, 0, len(msgs))
	totalRunes := 0
	truncated := false
	for _, m := range msgs {
		content := strings.Join(strings.Fields(strings.TrimSpace(m.Content)), " ")
		if content == "" {
			continue
		}
		if utf8.RuneCountInString(content) > aiSummaryPerMessage {
			content = string([]rune(content)[:aiSummaryPerMessage]) + "…"
		}
		timeLabel := m.CreatedAt
		if parsed, err := time.Parse(time.RFC3339, m.CreatedAt); err == nil {
			timeLabel = parsed.In(zone).Format("01-02 15:04")
		}
		dirLabel := "发出"
		who := "机器人/系统"
		if m.Direction == "in" {
			dirLabel = "收到"
			who = truncate(strings.TrimSpace(m.Sender), 40)
			if who == "" {
				who = "未知发送者"
			}
		}
		line := fmt.Sprintf("[%s] %s %s: %s", timeLabel, dirLabel, who, content)
		lineRunes := utf8.RuneCountInString(line)
		if totalRunes+lineRunes > aiSummaryMaxChars {
			if len(lines) == 0 {
				line = string([]rune(line)[:aiSummaryMaxChars])
				lines = append(lines, line)
				totalRunes = aiSummaryMaxChars
			}
			truncated = true
			break
		}
		lines = append(lines, line)
		totalRunes += lineRunes
	}
	if len(lines) < len(msgs) {
		truncated = true
	}
	// lines 目前是最新在前，反转为时间正序，便于模型理解。
	for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
		lines[i], lines[j] = lines[j], lines[i]
	}
	return strings.Join(lines, "\n"), len(lines), truncated
}

// handleAISummary 由管理员手动触发生成指定时间范围的消息摘要（不落库、不自动发送）。
//
// 参数：w 为响应写入器；r 为请求（range: today|yesterday|7d，bot_id 可选）。
// 返回值：无。
func (s *Server) handleAISummary(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	var req struct {
		Range string `json:"range"`
		BotID int64  `json:"bot_id"`
	}
	if !decodeJSON(w, r, &req, 16<<10) {
		return
	}
	rangeName := strings.ToLower(strings.TrimSpace(req.Range))
	if rangeName == "" {
		rangeName = "today"
	}
	if rangeName != "today" && rangeName != "yesterday" && rangeName != "7d" {
		writeErr(w, http.StatusBadRequest, "摘要时间范围只支持 today、yesterday 或 7d")
		return
	}
	if req.BotID < 0 {
		writeErr(w, http.StatusBadRequest, "机器人编号不合法")
		return
	}
	if req.BotID > 0 {
		if _, berr := s.store.GetActiveBotByID(req.BotID); berr != nil {
			writeErr(w, http.StatusBadRequest, "指定的机器人不存在或已删除")
			return
		}
	}
	if s.ai == nil {
		writeErr(w, http.StatusInternalServerError, "AI 组件未初始化")
		return
	}
	settings, err := s.store.GetAISettings()
	if err != nil {
		slog.Error("读取 AI 设置失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "读取 AI 设置失败")
		return
	}
	if !settings.Enabled || !settings.Consent {
		writeErr(w, http.StatusBadRequest, "AI 功能未开启，请先在「系统设置 → AI 辅助」中配置、勾选知情同意并启用")
		return
	}
	if strings.TrimSpace(settings.APIKeyEnc) == "" {
		writeErr(w, http.StatusBadRequest, "AI 配置不完整，请先在系统设置中保存 API Key")
		return
	}
	zone := time.FixedZone("Asia/Shanghai", 8*3600)
	nowLocal := time.Now().In(zone)
	dayStart := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, zone)
	var startLocal, endLocal time.Time
	switch rangeName {
	case "today":
		startLocal, endLocal = dayStart, nowLocal
	case "yesterday":
		startLocal, endLocal = dayStart.AddDate(0, 0, -1), dayStart
	default:
		startLocal, endLocal = dayStart.AddDate(0, 0, -6), nowLocal
	}
	fromUTC := startLocal.UTC().Format(time.RFC3339)
	toUTC := endLocal.UTC().Format(time.RFC3339)
	msgs, err := s.store.ListMessagesForSummary(req.BotID, fromUTC, toUTC, aiSummaryMaxMessages)
	if err != nil {
		slog.Error("查询摘要消息失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "查询消息失败")
		return
	}
	if len(msgs) == 0 {
		writeErr(w, http.StatusBadRequest, "所选时间范围内没有可总结的文本消息")
		return
	}
	inputText, usedCount, truncated := buildSummaryInput(msgs, zone)
	if strings.TrimSpace(inputText) == "" {
		writeErr(w, http.StatusBadRequest, "所选时间范围内没有可总结的文本消息")
		return
	}
	systemPrompt := "你是一个中文消息摘要助手。请根据用户提供的聊天与通知记录，输出简洁、结构清晰的摘要：1) 整体概述；2) 关键事项与待办；3) 异常或需要关注的内容。只依据给定记录，不要编造。使用纯文本，不要使用 Markdown 语法。"
	msgsForAI := []ai.Message{
		{Role: "system", Content: systemPrompt},
		{Role: "user", Content: "请总结以下记录：\n" + inputText},
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(settings.TimeoutSec+15)*time.Second)
	defer cancel()
	summary, usage, chatErr := s.ai.Chat(ctx, msgsForAI, ai.ChatOptions{})
	if chatErr != nil {
		slog.Warn("AI 摘要生成失败", "error", chatErr, "operator", user.Username, "range", rangeName)
		writeErr(w, mapAIErrorStatus(chatErr), chatErr.Error())
		return
	}
	s.audit(user.Username, "ai_summary_generated", fmt.Sprintf("生成 AI 消息摘要（范围 %s，纳入 %d 条消息）", rangeName, usedCount), clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"text":          summary,
		"model":         settings.Model,
		"range":         rangeName,
		"message_count": usedCount,
		"scanned_count": len(msgs),
		"truncated":     truncated,
		"usage":         usage,
	})
}
