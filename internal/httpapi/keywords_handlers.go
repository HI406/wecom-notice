package httpapi

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"wecom-notice/internal/pipeline"
	"wecom-notice/internal/store"
)

const (
	maxKeywordRulesPerBot = 200
	maxKeywordsPerRule    = 20
	maxKeywordLengthRunes = 100
	maxRegexLengthBytes   = 300
)

// cleanKeywordList 清洗关键词/正则表达式列表：去首尾空白、去空行、去重，并按匹配类型校验数量与长度。
//
// 参数：raw 为输入列表；matchType 为匹配方式；caseInsensitive 为是否忽略大小写（用于正则编译校验）。
// 返回值：清洗后的列表；校验失败返回中文错误。
func cleanKeywordList(raw []string, matchType string, caseInsensitive bool) ([]string, error) {
	if matchType == "all" {
		return []string{}, nil
	}
	seen := make(map[string]bool)
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		kw := strings.TrimSpace(item)
		if kw == "" {
			continue
		}
		if matchType == "regex" {
			if len([]byte(kw)) > maxRegexLengthBytes {
				return nil, errors.New("单个正则表达式不能超过 300 字节")
			}
		} else if utf8.RuneCountInString(kw) > maxKeywordLengthRunes {
			return nil, errors.New("单个关键词不能超过 100 个字符")
		}
		if !seen[kw] {
			seen[kw] = true
			out = append(out, kw)
		}
	}
	if len(out) == 0 {
		if matchType == "regex" {
			return nil, errors.New("请至少填写一个正则表达式")
		}
		return nil, errors.New("请至少填写一个关键词")
	}
	if len(out) > maxKeywordsPerRule {
		return nil, errors.New("每条规则最多填写 20 个关键词或正则表达式")
	}
	if matchType == "regex" {
		for idx, expr := range out {
			if _, err := store.CompileUserRegex(expr, caseInsensitive); err != nil {
				return nil, fmt.Errorf("第 %d 个正则表达式语法不正确：%s", idx+1, err.Error())
			}
		}
	}
	return out, nil
}

// validateKeywordRule 校验并规范化一条自动回复规则（匹配方式、触发类型、内容长度、回复类型与冷却时间）。
//
// 参数：r 为待校验的规则（会被就地规范化）。
// 返回值：校验失败返回中文错误。
func validateKeywordRule(r *store.KeywordRule) error {
	r.MatchType = strings.ToLower(strings.TrimSpace(r.MatchType))
	if r.MatchType == "" {
		r.MatchType = "contains"
	}
	r.TriggerType = strings.ToLower(strings.TrimSpace(r.TriggerType))
	if r.TriggerType == "" {
		r.TriggerType = "text"
	}
	r.ReplyType = strings.ToLower(strings.TrimSpace(r.ReplyType))
	if r.ReplyType == "" {
		r.ReplyType = "text"
	}
	switch r.MatchType {
	case "exact", "contains", "prefix", "regex", "all":
	default:
		return errors.New("匹配方式只能是精确匹配、包含匹配、前缀匹配、正则匹配或任意消息")
	}
	switch r.TriggerType {
	case "text", "image", "any":
	default:
		return errors.New("触发消息类型只能是仅文本、仅图片或文本或图片")
	}
	keywords, err := cleanKeywordList(r.Keywords, r.MatchType, r.CaseInsensitive)
	if err != nil {
		return err
	}
	r.Keywords = keywords
	r.Name = strings.TrimSpace(r.Name)
	if r.Name == "" {
		if len(keywords) > 0 {
			r.Name = keywords[0]
		} else {
			r.Name = "任意消息"
		}
	}
	if utf8.RuneCountInString(r.Name) > 60 {
		r.Name = string([]rune(r.Name)[:60])
	}
	if r.Priority < 0 || r.Priority > 10000 {
		return errors.New("优先级需要在 0 到 10000 之间（数字越小越先匹配）")
	}
	switch r.ReplyType {
	case "text", "markdown":
		if strings.TrimSpace(r.ReplyContent) == "" {
			return errors.New("回复内容不能为空")
		}
		limit := 2048
		if r.ReplyType == "markdown" {
			limit = 4096
		}
		if len([]byte(r.ReplyContent)) > limit {
			return errors.New("回复内容过长，超过企业微信长度限制（文本 2048 字节，Markdown 4096 字节）")
		}
		r.ReplyTitle, r.ReplyDescription, r.ReplyURL, r.ReplyBtnTxt = "", "", "", ""
	case "textcard":
		r.ReplyTitle = strings.TrimSpace(r.ReplyTitle)
		r.ReplyDescription = strings.TrimSpace(r.ReplyDescription)
		r.ReplyURL = strings.TrimSpace(r.ReplyURL)
		r.ReplyBtnTxt = strings.TrimSpace(r.ReplyBtnTxt)
		if r.ReplyTitle == "" || r.ReplyURL == "" {
			return errors.New("链接卡片需要填写标题和跳转链接")
		}
		if !strings.HasPrefix(r.ReplyURL, "http://") && !strings.HasPrefix(r.ReplyURL, "https://") {
			return errors.New("链接卡片的跳转链接必须以 http:// 或 https:// 开头")
		}
		if utf8.RuneCountInString(r.ReplyTitle) > 128 || utf8.RuneCountInString(r.ReplyDescription) > 512 || len(r.ReplyURL) > 2048 {
			return errors.New("链接卡片内容过长（标题最多 128 字、描述最多 512 字、链接最多 2048 字符）")
		}
		if r.ReplyBtnTxt == "" {
			r.ReplyBtnTxt = "详情"
		}
		if utf8.RuneCountInString(r.ReplyBtnTxt) > 4 {
			r.ReplyBtnTxt = string([]rune(r.ReplyBtnTxt)[:4])
		}
		if len([]byte(r.ReplyContent)) > 2048 {
			return errors.New("链接卡片回复内容过长（最多 2048 字节）")
		}
	default:
		return errors.New("回复类型只能是文本、Markdown 或链接卡片")
	}
	if r.CooldownSec < 0 || r.CooldownSec > 3600 {
		return errors.New("冷却时间需要在 0 到 3600 秒之间")
	}
	return nil
}

// handleKeywordsList 返回指定机器人的自动回复规则列表（按优先级排序）。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleKeywordsList(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	bot, ok := s.resolveBotForRequest(w, r)
	if !ok {
		return
	}
	rules, err := s.store.ListKeywordRules(bot.ID)
	if err != nil {
		slog.Error("查询自动回复规则失败", "error", err, "bot_id", bot.ID)
		writeErr(w, http.StatusInternalServerError, "查询自动回复规则失败")
		return
	}
	if aiConfigs, aerr := s.store.ListAIRuleConfigsByBot(bot.ID); aerr != nil {
		slog.Warn("读取规则 AI 配置失败", "error", aerr, "bot_id", bot.ID)
	} else {
		for i := range rules {
			if cfg, ok := aiConfigs[rules[i].ID]; ok {
				rules[i].AI = cfg
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"bot_id": bot.ID, "rules": rules, "max_rules": maxKeywordRulesPerBot})
}

// handleKeywordsCreate 为指定机器人新建一条自动回复规则。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleKeywordsCreate(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	bot, ok := s.resolveBotForRequest(w, r)
	if !ok {
		return
	}
	var req struct {
		Name             string               `json:"name"`
		Enabled          *bool                `json:"enabled"`
		Priority         *int                 `json:"priority"`
		MatchType        string               `json:"match_type"`
		TriggerType      string               `json:"trigger_type"`
		CaseInsensitive  *bool                `json:"case_insensitive"`
		Keywords         []string             `json:"keywords"`
		ForwardWebhook   *bool                `json:"forward_webhook"`
		ReplyType        string               `json:"reply_type"`
		ReplyContent     string               `json:"reply_content"`
		ReplyTitle       string               `json:"reply_title"`
		ReplyDescription string               `json:"reply_description"`
		ReplyURL         string               `json:"reply_url"`
		ReplyBtnTxt      string               `json:"reply_btntxt"`
		CooldownSec      *int                 `json:"cooldown_sec"`
		AI               *aiRuleConfigRequest `json:"ai"`
	}
	if !decodeJSON(w, r, &req, 256<<10) {
		return
	}
	count, err := s.store.CountKeywordRules(bot.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "校验规则数量失败")
		return
	}
	if count >= maxKeywordRulesPerBot {
		writeErr(w, http.StatusBadRequest, "每个机器人最多配置 200 条自动回复规则")
		return
	}
	rule := &store.KeywordRule{
		BotID:            bot.ID,
		Name:             req.Name,
		Enabled:          true,
		Priority:         100,
		MatchType:        strings.TrimSpace(req.MatchType),
		TriggerType:      strings.TrimSpace(req.TriggerType),
		CaseInsensitive:  true,
		Keywords:         req.Keywords,
		ForwardWebhook:   true,
		ReplyType:        strings.TrimSpace(req.ReplyType),
		ReplyContent:     req.ReplyContent,
		ReplyTitle:       req.ReplyTitle,
		ReplyDescription: req.ReplyDescription,
		ReplyURL:         req.ReplyURL,
		ReplyBtnTxt:      req.ReplyBtnTxt,
		CooldownSec:      3,
	}
	if req.MatchType == "" {
		rule.MatchType = "contains"
	}
	if req.ReplyType == "" {
		rule.ReplyType = "text"
	}
	if req.Enabled != nil {
		rule.Enabled = *req.Enabled
	}
	if req.Priority != nil {
		rule.Priority = *req.Priority
	}
	if req.CaseInsensitive != nil {
		rule.CaseInsensitive = *req.CaseInsensitive
	}
	if req.ForwardWebhook != nil {
		rule.ForwardWebhook = *req.ForwardWebhook
	}
	if req.CooldownSec != nil {
		rule.CooldownSec = *req.CooldownSec
	}
	if err := validateKeywordRule(rule); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	// 创建规则前先校验 AI 配置，避免保存后才发现非法。
	var aiCfg *store.AIRuleConfig
	if req.AI != nil {
		aiCfg = mergeAIRuleConfig(nil, req.AI)
		if err := validateAIRuleConfig(aiCfg, rule.ReplyType); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	created, err := s.store.CreateKeywordRule(rule)
	if err != nil {
		slog.Error("创建自动回复规则失败", "error", err, "bot_id", bot.ID)
		writeErr(w, http.StatusInternalServerError, "保存自动回复规则失败")
		return
	}
	if aiCfg != nil {
		aiCfg.RuleID = created.ID
		if err := s.store.SaveAIRuleConfig(aiCfg); err != nil {
			slog.Error("保存规则 AI 配置失败", "error", err, "rule_id", created.ID)
			_ = s.store.DeleteKeywordRule(created.ID)
			writeErr(w, http.StatusInternalServerError, "保存自动回复规则失败")
			return
		}
		created.AI = aiCfg
	}
	s.pipeline.InvalidateKeywordRules(bot.ID)
	if s.ai != nil {
		s.ai.ClearCache()
	}
	s.audit(user.Username, "keyword_created", "新建自动回复规则「"+created.Name+"」（"+bot.Name+"）", clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "rule": created})
}

// handleKeywordUpdate 部分更新一条自动回复规则（含启用开关、优先级、匹配方式、触发类型与回复内容）。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleKeywordUpdate(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(strings.TrimSpace(r.PathValue("id")), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "规则编号不合法")
		return
	}
	rule, err := s.store.GetKeywordRule(id)
	if err != nil {
		if errIsNoRows(err) {
			writeErr(w, http.StatusNotFound, "自动回复规则不存在")
			return
		}
		writeErr(w, http.StatusInternalServerError, "读取自动回复规则失败")
		return
	}
	bot, err := s.store.GetActiveBotByID(rule.BotID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "规则所属机器人不存在或已删除")
		return
	}
	var req struct {
		Name             *string              `json:"name"`
		Enabled          *bool                `json:"enabled"`
		Priority         *int                 `json:"priority"`
		MatchType        *string              `json:"match_type"`
		TriggerType      *string              `json:"trigger_type"`
		CaseInsensitive  *bool                `json:"case_insensitive"`
		Keywords         *[]string            `json:"keywords"`
		ForwardWebhook   *bool                `json:"forward_webhook"`
		ReplyType        *string              `json:"reply_type"`
		ReplyContent     *string              `json:"reply_content"`
		ReplyTitle       *string              `json:"reply_title"`
		ReplyDescription *string              `json:"reply_description"`
		ReplyURL         *string              `json:"reply_url"`
		ReplyBtnTxt      *string              `json:"reply_btntxt"`
		CooldownSec      *int                 `json:"cooldown_sec"`
		AI               *aiRuleConfigRequest `json:"ai"`
	}
	if !decodeJSON(w, r, &req, 256<<10) {
		return
	}
	var aiBase *store.AIRuleConfig
	if req.AI != nil {
		currentAI, lerr := s.store.GetAIRuleConfig(rule.ID)
		if lerr != nil {
			slog.Error("读取规则 AI 配置失败", "error", lerr, "rule_id", rule.ID)
			writeErr(w, http.StatusInternalServerError, "读取规则 AI 配置失败")
			return
		}
		aiBase = currentAI
	}
	if req.Name != nil {
		rule.Name = *req.Name
	}
	if req.Enabled != nil {
		rule.Enabled = *req.Enabled
	}
	if req.Priority != nil {
		rule.Priority = *req.Priority
	}
	if req.MatchType != nil {
		rule.MatchType = strings.TrimSpace(*req.MatchType)
	}
	if req.TriggerType != nil {
		rule.TriggerType = strings.TrimSpace(*req.TriggerType)
	}
	if req.CaseInsensitive != nil {
		rule.CaseInsensitive = *req.CaseInsensitive
	}
	if req.Keywords != nil {
		rule.Keywords = *req.Keywords
	}
	if req.ForwardWebhook != nil {
		rule.ForwardWebhook = *req.ForwardWebhook
	}
	if req.ReplyType != nil {
		rule.ReplyType = strings.TrimSpace(*req.ReplyType)
	}
	if req.ReplyContent != nil {
		rule.ReplyContent = *req.ReplyContent
	}
	if req.ReplyTitle != nil {
		rule.ReplyTitle = *req.ReplyTitle
	}
	if req.ReplyDescription != nil {
		rule.ReplyDescription = *req.ReplyDescription
	}
	if req.ReplyURL != nil {
		rule.ReplyURL = *req.ReplyURL
	}
	if req.ReplyBtnTxt != nil {
		rule.ReplyBtnTxt = *req.ReplyBtnTxt
	}
	if req.CooldownSec != nil {
		rule.CooldownSec = *req.CooldownSec
	}
	if err := validateKeywordRule(rule); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var aiCfg *store.AIRuleConfig
	if req.AI != nil {
		aiCfg = mergeAIRuleConfig(aiBase, req.AI)
		aiCfg.RuleID = rule.ID
		if err := validateAIRuleConfig(aiCfg, rule.ReplyType); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if err := s.store.UpdateKeywordRule(rule); err != nil {
		slog.Error("更新自动回复规则失败", "error", err, "rule_id", rule.ID)
		writeErr(w, http.StatusInternalServerError, "保存自动回复规则失败")
		return
	}
	if aiCfg != nil {
		if err := s.store.SaveAIRuleConfig(aiCfg); err != nil {
			slog.Error("保存规则 AI 配置失败", "error", err, "rule_id", rule.ID)
			writeErr(w, http.StatusInternalServerError, "保存自动回复规则失败")
			return
		}
		rule.AI = aiCfg
	}
	s.pipeline.InvalidateKeywordRules(rule.BotID)
	if s.ai != nil {
		s.ai.ClearCache()
	}
	s.audit(user.Username, "keyword_updated", "修改自动回复规则「"+rule.Name+"」（"+bot.Name+"）", clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "rule": rule})
}

// handleKeywordDelete 删除一条自动回复规则。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleKeywordDelete(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(strings.TrimSpace(r.PathValue("id")), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "规则编号不合法")
		return
	}
	rule, err := s.store.GetKeywordRule(id)
	if err != nil {
		if errIsNoRows(err) {
			writeErr(w, http.StatusNotFound, "自动回复规则不存在")
			return
		}
		writeErr(w, http.StatusInternalServerError, "读取自动回复规则失败")
		return
	}
	if err := s.store.DeleteKeywordRule(id); err != nil {
		slog.Error("删除自动回复规则失败", "error", err, "rule_id", id)
		writeErr(w, http.StatusInternalServerError, "删除自动回复规则失败")
		return
	}
	_ = s.store.DeleteAIRuleConfig(id)
	s.pipeline.InvalidateKeywordRules(rule.BotID)
	if s.ai != nil {
		s.ai.ClearCache()
	}
	s.audit(user.Username, "keyword_deleted", "删除自动回复规则「"+rule.Name+"」", clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleKeywordDuplicate 复制一条自动回复规则（名称自动追加“副本”，统计字段清零，排在同优先级之后）。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleKeywordDuplicate(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(strings.TrimSpace(r.PathValue("id")), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "规则编号不合法")
		return
	}
	rule, err := s.store.GetKeywordRule(id)
	if err != nil {
		if errIsNoRows(err) {
			writeErr(w, http.StatusNotFound, "自动回复规则不存在")
			return
		}
		writeErr(w, http.StatusInternalServerError, "读取自动回复规则失败")
		return
	}
	bot, err := s.store.GetActiveBotByID(rule.BotID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "规则所属机器人不存在或已删除")
		return
	}
	count, err := s.store.CountKeywordRules(bot.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "校验规则数量失败")
		return
	}
	if count >= maxKeywordRulesPerBot {
		writeErr(w, http.StatusBadRequest, "每个机器人最多配置 200 条自动回复规则")
		return
	}
	copied := *rule
	copied.ID = 0
	copied.Name = truncate(rule.Name+" 副本", 60)
	copied.Keywords = append([]string{}, rule.Keywords...)
	created, err := s.store.CreateKeywordRule(&copied)
	if err != nil {
		slog.Error("复制自动回复规则失败", "error", err, "rule_id", id)
		writeErr(w, http.StatusInternalServerError, "复制自动回复规则失败")
		return
	}
	// 复制规则时一并复制规则级 AI 配置。
	if configs, cerr := s.store.ListAIRuleConfigsByBot(rule.BotID); cerr == nil {
		if cfg, ok := configs[rule.ID]; ok {
			copiedCfg := *cfg
			copiedCfg.RuleID = created.ID
			if serr := s.store.SaveAIRuleConfig(&copiedCfg); serr != nil {
				slog.Error("复制规则 AI 配置失败", "error", serr, "rule_id", created.ID)
			} else {
				created.AI = &copiedCfg
			}
		}
	}
	s.pipeline.InvalidateKeywordRules(bot.ID)
	if s.ai != nil {
		s.ai.ClearCache()
	}
	s.audit(user.Username, "keyword_duplicated", "复制自动回复规则「"+rule.Name+"」为「"+created.Name+"」（"+bot.Name+"）", clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "rule": created})
}

// handleKeywordsTest 用一段文本测试规则匹配结果（不实际发送消息、不影响冷却与统计）。
//
// 参数：w 为响应写入器；r 为请求（text、msg_type 可选）。
// 返回值：无。
func (s *Server) handleKeywordsTest(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	bot, ok := s.resolveBotForRequest(w, r)
	if !ok {
		return
	}
	var req struct {
		Text    string `json:"text"`
		MsgType string `json:"msg_type"`
	}
	if !decodeJSON(w, r, &req, 64<<10) {
		return
	}
	msgType := strings.ToLower(strings.TrimSpace(req.MsgType))
	if msgType == "" {
		msgType = "text"
	}
	text := strings.TrimSpace(req.Text)
	if text == "" && msgType != "image" {
		writeErr(w, http.StatusBadRequest, "请输入要测试的文本")
		return
	}
	rules, err := s.store.ListKeywordRules(bot.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "读取自动回复规则失败")
		return
	}
	matched := store.MatchRule(rules, text, msgType)
	if matched == nil || matched.Rule == nil {
		writeJSON(w, http.StatusOK, map[string]any{"matched": false, "message": "没有命中任何规则"})
		return
	}
	rule := matched.Rule
	vars := pipeline.BuildReplyVars(rule, matched, "tester", bot.Name, bot.RouteSuffix, text, time.Now())
	replyContent := pipeline.RenderTemplate(rule.ReplyContent, vars)
	replyTitle := pipeline.RenderTemplate(rule.ReplyTitle, vars)
	replyDescription := pipeline.RenderTemplate(rule.ReplyDescription, vars)
	replyURL := pipeline.RenderTemplate(rule.ReplyURL, vars)
	replyBtnTxt := pipeline.RenderTemplate(rule.ReplyBtnTxt, vars)
	finalType, finalContent, captchaExtracted := pipeline.PrepareOutgoing(bot, rule.ReplyType, replyContent)
	writeJSON(w, http.StatusOK, map[string]any{
		"matched": true,
		"rule":    rule,
		"reply": map[string]any{
			"type":        rule.ReplyType,
			"content":     replyContent,
			"title":       replyTitle,
			"description": replyDescription,
			"url":         replyURL,
			"btntxt":      replyBtnTxt,
		},
		"match": map[string]any{
			"match0":     matched.Match0,
			"captures":   matched.Captures,
			"regex_hits": matched.RegexHits,
		},
		"match0":     matched.Match0,
		"captures":   matched.Captures,
		"regex_hits": matched.RegexHits,
		"final": map[string]any{
			"msg_type":          finalType,
			"content":           finalContent,
			"captcha_extracted": captchaExtracted,
		},
	})
}
