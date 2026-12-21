package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"wecom-notice/internal/store"
	"wecom-notice/internal/wecom"
)

// botToView 将机器人配置转换为前端可安全展示的结构（不包含任何明文凭据）。
//
// 参数：b 为机器人配置；baseURL 为站点根地址。
// 返回值：前端视图 map。
func botToView(b *store.Bot, baseURL string) map[string]any {
	return map[string]any{
		"id":                      b.ID,
		"name":                    b.Name,
		"route_suffix":            b.RouteSuffix,
		"corpid":                  b.CorpID,
		"agentid":                 b.AgentID,
		"receive_id":              b.ReceiveID,
		"touser":                  b.ToUser,
		"toparty":                 b.ToParty,
		"totag":                   b.ToTag,
		"enabled":                 b.Enabled,
		"captcha_extract_enabled": b.CaptchaExtractEnabled,
		"has_secret":              b.CorpSecretEnc != "",
		"has_callback_token":      b.CallbackToken != "",
		"has_callback_aeskey":     b.CallbackAESKeyEnc != "",
		"has_sendkey":             b.SendKeyHash != "",
		"sendkey_hint":            b.SendKeyHint,
		"send_url":                baseURL + "/" + b.RouteSuffix,
		"callback_url":            baseURL + "/" + b.RouteSuffix + "/callback",
		"cb_verified_at":          b.CallbackVerifiedAt,
		"token_verified_at":       b.TokenVerifiedAt,
		"test_sent_at":            b.TestSentAt,
		"created_at":              b.CreatedAt,
		"updated_at":              b.UpdatedAt,
	}
}

// botOptionView 返回成员账号可见的机器人精简信息（仅用于发送与筛选，不含配置细节）。
//
// 参数：b 为机器人配置。
// 返回值：精简视图 map。
func botOptionView(b *store.Bot) map[string]any {
	return map[string]any{
		"id":           b.ID,
		"name":         b.Name,
		"route_suffix": b.RouteSuffix,
		"touser":       b.ToUser,
		"toparty":      b.ToParty,
		"totag":        b.ToTag,
		"enabled":      b.Enabled,
		"configured":   b.CorpID != "" && b.AgentID != 0 && b.CorpSecretEnc != "",
	}
}

// botDetailView 在基础视图上补充列表/详情页需要的统计字段。
//
// 参数：b 为机器人配置；baseURL 为站点根地址；isDefault 是否为默认（最早创建的）机器人。
// 返回值：含统计信息的视图 map。
func (s *Server) botDetailView(b *store.Bot, baseURL string, isDefault bool) map[string]any {
	v := botToView(b, baseURL)
	v["is_default"] = isDefault
	v["configured"] = b.CorpID != "" && b.AgentID != 0 && b.CorpSecretEnc != ""
	v["callback_ready"] = b.CallbackToken != "" && b.CallbackAESKeyEnc != ""
	msgCount, _ := s.store.CountMessagesByBot(b.ID)
	ruleCount, _ := s.store.CountKeywordRules(b.ID)
	whConfigured := false
	if wh, err := s.store.GetWebhookByBot(b.ID); err == nil && wh.URL != "" && wh.SecretEnc != "" {
		whConfigured = true
	}
	v["message_count"] = msgCount
	v["keyword_count"] = ruleCount
	v["webhook_configured"] = whConfigured
	return v
}

// resolveBotForRequest 解析当前请求的目标机器人：
// 路径含 {id} 时按 ID 查找未删除机器人；否则退回默认机器人（兼容 v1 无 ID 接口）。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：机器人配置与是否成功（失败时已写入错误响应）。
func (s *Server) resolveBotForRequest(w http.ResponseWriter, r *http.Request) (*store.Bot, bool) {
	raw := strings.TrimSpace(r.PathValue("id"))
	if raw == "" {
		// 未指定机器人时：成员若被限制访问范围，优先选择其可访问的第一个机器人。
		if user, _, uerr := s.currentUser(r); uerr == nil && user != nil && user.Role != "admin" {
			all, ids, perr := s.botAccess(user)
			if perr != nil {
				writeErr(w, http.StatusInternalServerError, "读取账号权限失败")
				return nil, false
			}
			if !all {
				if bot, found := s.firstAccessibleBot(ids); found {
					return bot, true
				}
				writeErr(w, http.StatusForbidden, "当前账号没有被授权访问任何可用机器人")
				return nil, false
			}
		}
		bot, err := s.store.GetDefaultBot()
		if err != nil {
			slog.Error("读取默认机器人配置失败", "error", err)
			writeErr(w, http.StatusInternalServerError, "读取机器人配置失败")
			return nil, false
		}
		if !s.checkBotAccess(w, r, bot) {
			return nil, false
		}
		return bot, true
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "机器人编号不合法")
		return nil, false
	}
	bot, err := s.store.GetActiveBotByID(id)
	if err != nil {
		if errIsNoRows(err) {
			writeErr(w, http.StatusNotFound, "机器人不存在或已删除")
			return nil, false
		}
		slog.Error("查询机器人配置失败", "error", err, "bot_id", id)
		writeErr(w, http.StatusInternalServerError, "读取机器人配置失败")
		return nil, false
	}
	if !s.checkBotAccess(w, r, bot) {
		return nil, false
	}
	return bot, true
}

// resolveBotByQuery 按查询参数 bot_id 解析机器人；未传或为 0 时返回默认机器人。
//
// 参数：w 为响应写入器；r 为请求；param 为查询参数名。
// 返回值：机器人配置与是否成功（失败时已写入错误响应）。
func (s *Server) resolveBotByQuery(w http.ResponseWriter, r *http.Request, param string) (*store.Bot, bool) {
	raw := strings.TrimSpace(r.URL.Query().Get(param))
	if raw == "" || raw == "0" {
		return s.resolveBotForRequest(w, r)
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "机器人编号不合法")
		return nil, false
	}
	bot, err := s.store.GetActiveBotByID(id)
	if err != nil {
		if errIsNoRows(err) {
			writeErr(w, http.StatusNotFound, "机器人不存在或已删除")
			return nil, false
		}
		slog.Error("查询机器人配置失败", "error", err, "bot_id", id)
		writeErr(w, http.StatusInternalServerError, "读取机器人配置失败")
		return nil, false
	}
	if !s.checkBotAccess(w, r, bot) {
		return nil, false
	}
	return bot, true
}

// errIsNoRows 判断错误是否为查询无结果。
//
// 参数：err 为错误。
// 返回值：是 sql.ErrNoRows 时返回 true。
func errIsNoRows(err error) bool {
	return errors.Is(err, store.ErrNotFound)
}

// handleBotsList 返回机器人列表：管理员获得完整视图，成员仅获得精简选项。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleBotsList(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	bots, err := s.store.ListBots()
	if err != nil {
		slog.Error("查询机器人列表失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "查询机器人列表失败")
		return
	}
	views := make([]map[string]any, 0, len(bots))
	if user.Role != "admin" {
		filtered, ferr := s.filterBotsForUser(user, bots)
		if ferr != nil {
			slog.Error("过滤成员机器人权限失败", "error", ferr, "user_id", user.ID)
			writeErr(w, http.StatusInternalServerError, "读取账号权限失败")
			return
		}
		for i := range filtered {
			views = append(views, botOptionView(&filtered[i]))
		}
		writeJSON(w, http.StatusOK, map[string]any{"bots": views})
		return
	}
	baseURL := s.requestBaseURL(r)
	for i := range bots {
		views = append(views, s.botDetailView(&bots[i], baseURL, i == 0))
	}
	writeJSON(w, http.StatusOK, map[string]any{"bots": views})
}

// handleBotsCreate 新建机器人，凭据按需加密保存。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleBotsCreate(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	var req struct {
		Name           string `json:"name"`
		RouteSuffix    string `json:"route_suffix"`
		CorpID         string `json:"corpid"`
		AgentID        int64  `json:"agentid"`
		CorpSecret     string `json:"corpsecret"`
		CallbackToken  string `json:"callback_token"`
		CallbackAESKey string `json:"callback_aeskey"`
		ReceiveID      string `json:"receive_id"`
		ToUser         string `json:"touser"`
		ToParty        string `json:"toparty"`
		ToTag          string `json:"totag"`
		Enabled        *bool  `json:"enabled"`
		CaptchaExtract *bool  `json:"captcha_extract_enabled"`
	}
	if !decodeJSON(w, r, &req, 1<<20) {
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = "机器人"
	}
	if len([]rune(name)) > 40 {
		writeErr(w, http.StatusBadRequest, "机器人名称长度需要在 1 到 40 个字符之间")
		return
	}
	route := strings.ToLower(strings.TrimSpace(req.RouteSuffix))
	if route == "" {
		writeErr(w, http.StatusBadRequest, "请填写推送路径")
		return
	}
	if err := validateRouteSuffix(route); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	exists, err := s.store.RouteExists(route, 0)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "校验推送路径失败")
		return
	}
	if exists {
		writeErr(w, http.StatusConflict, "这个推送路径已被使用")
		return
	}
	if req.AgentID < 0 {
		writeErr(w, http.StatusBadRequest, "AgentId 不能为负数")
		return
	}
	bot := &store.Bot{
		Name:                  name,
		RouteSuffix:           route,
		CorpID:                strings.TrimSpace(req.CorpID),
		AgentID:               req.AgentID,
		CallbackToken:         strings.TrimSpace(req.CallbackToken),
		ReceiveID:             strings.TrimSpace(req.ReceiveID),
		ToUser:                strings.TrimSpace(req.ToUser),
		ToParty:               strings.TrimSpace(req.ToParty),
		ToTag:                 strings.TrimSpace(req.ToTag),
		Enabled:               true,
		CaptchaExtractEnabled: true,
	}
	if req.Enabled != nil {
		bot.Enabled = *req.Enabled
	}
	if req.CaptchaExtract != nil {
		bot.CaptchaExtractEnabled = *req.CaptchaExtract
	}
	if strings.TrimSpace(req.CorpSecret) != "" {
		enc, err := s.box.Encrypt(strings.TrimSpace(req.CorpSecret))
		if err != nil {
			slog.Error("加密 Secret 失败", "error", err)
			writeErr(w, http.StatusInternalServerError, "保存 Secret 失败")
			return
		}
		bot.CorpSecretEnc = enc
	}
	if strings.TrimSpace(req.CallbackAESKey) != "" {
		key := strings.TrimSpace(req.CallbackAESKey)
		if len(key) != 43 {
			writeErr(w, http.StatusBadRequest, "EncodingAESKey 应为 43 个字符，请从企业微信后台原样复制")
			return
		}
		enc, err := s.box.Encrypt(key)
		if err != nil {
			slog.Error("加密 EncodingAESKey 失败", "error", err)
			writeErr(w, http.StatusInternalServerError, "保存 EncodingAESKey 失败")
			return
		}
		bot.CallbackAESKeyEnc = enc
	}
	if bot.ReceiveID == "" {
		bot.ReceiveID = bot.CorpID
	}
	if bot.ToUser == "" && bot.ToParty == "" && bot.ToTag == "" {
		bot.ToUser = "@all"
	}
	created, err := s.store.CreateBot(bot)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			writeErr(w, http.StatusConflict, "这个推送路径已被使用")
			return
		}
		slog.Error("创建机器人失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "创建机器人失败")
		return
	}
	s.audit(user.Username, "bot_created", "创建机器人 "+created.Name+"（#"+strconv.FormatInt(created.ID, 10)+"）", clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "bot": s.botDetailView(created, s.requestBaseURL(r), false)})
}

// handleBotGet 返回单个机器人详情（脱敏视图）。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleBotGet(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	bot, ok := s.resolveBotForRequest(w, r)
	if !ok {
		return
	}
	defaultBot, _ := s.store.GetDefaultBot()
	isDefault := defaultBot != nil && defaultBot.ID == bot.ID
	writeJSON(w, http.StatusOK, map[string]any{"bot": s.botDetailView(bot, s.requestBaseURL(r), isDefault)})
}

// handleBotUpdate 部分更新机器人配置；Secret/AESKey 等敏感字段加密入库，空值表示保持不变。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleBotUpdate(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	bot, ok := s.resolveBotForRequest(w, r)
	if !ok {
		return
	}
	var req struct {
		Name           *string `json:"name"`
		RouteSuffix    *string `json:"route_suffix"`
		CorpID         *string `json:"corpid"`
		AgentID        *int64  `json:"agentid"`
		CorpSecret     *string `json:"corpsecret"`
		CallbackToken  *string `json:"callback_token"`
		CallbackAESKey *string `json:"callback_aeskey"`
		ReceiveID      *string `json:"receive_id"`
		ToUser         *string `json:"touser"`
		ToParty        *string `json:"toparty"`
		ToTag          *string `json:"totag"`
		Enabled        *bool   `json:"enabled"`
		CaptchaExtract *bool   `json:"captcha_extract_enabled"`
	}
	if !decodeJSON(w, r, &req, 1<<20) {
		return
	}
	oldCaptchaEnabled := bot.CaptchaExtractEnabled
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" || len([]rune(name)) > 40 {
			writeErr(w, http.StatusBadRequest, "机器人名称长度需要在 1 到 40 个字符之间")
			return
		}
		bot.Name = name
	}
	if req.RouteSuffix != nil {
		route := strings.ToLower(strings.TrimSpace(*req.RouteSuffix))
		if err := validateRouteSuffix(route); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		exists, err := s.store.RouteExists(route, bot.ID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "校验推送路径失败")
			return
		}
		if exists {
			writeErr(w, http.StatusConflict, "这个推送路径已被使用")
			return
		}
		bot.RouteSuffix = route
	}
	if req.CorpID != nil {
		bot.CorpID = strings.TrimSpace(*req.CorpID)
	}
	if req.AgentID != nil {
		if *req.AgentID < 0 {
			writeErr(w, http.StatusBadRequest, "AgentId 不能为负数")
			return
		}
		bot.AgentID = *req.AgentID
	}
	if req.CorpSecret != nil && strings.TrimSpace(*req.CorpSecret) != "" {
		enc, err := s.box.Encrypt(strings.TrimSpace(*req.CorpSecret))
		if err != nil {
			slog.Error("加密 Secret 失败", "error", err)
			writeErr(w, http.StatusInternalServerError, "保存 Secret 失败")
			return
		}
		bot.CorpSecretEnc = enc
	}
	if req.CallbackToken != nil && strings.TrimSpace(*req.CallbackToken) != "" {
		bot.CallbackToken = strings.TrimSpace(*req.CallbackToken)
	}
	if req.CallbackAESKey != nil && strings.TrimSpace(*req.CallbackAESKey) != "" {
		key := strings.TrimSpace(*req.CallbackAESKey)
		if len(key) != 43 {
			writeErr(w, http.StatusBadRequest, "EncodingAESKey 应为 43 个字符，请从企业微信后台原样复制")
			return
		}
		enc, err := s.box.Encrypt(key)
		if err != nil {
			slog.Error("加密 EncodingAESKey 失败", "error", err)
			writeErr(w, http.StatusInternalServerError, "保存 EncodingAESKey 失败")
			return
		}
		bot.CallbackAESKeyEnc = enc
	}
	if req.ReceiveID != nil {
		bot.ReceiveID = strings.TrimSpace(*req.ReceiveID)
	}
	if req.ToUser != nil {
		bot.ToUser = strings.TrimSpace(*req.ToUser)
	}
	if req.ToParty != nil {
		bot.ToParty = strings.TrimSpace(*req.ToParty)
	}
	if req.ToTag != nil {
		bot.ToTag = strings.TrimSpace(*req.ToTag)
	}
	if bot.ToUser == "" && bot.ToParty == "" && bot.ToTag == "" {
		bot.ToUser = "@all"
	}
	if req.Enabled != nil {
		bot.Enabled = *req.Enabled
	}
	if req.CaptchaExtract != nil {
		bot.CaptchaExtractEnabled = *req.CaptchaExtract
	}
	if bot.ReceiveID == "" {
		bot.ReceiveID = bot.CorpID
	}
	if err := s.store.UpdateBot(bot); err != nil {
		slog.Error("更新机器人配置失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "保存机器人配置失败")
		return
	}
	auditDetail := "更新了机器人配置 " + bot.Name + "（#" + strconv.FormatInt(bot.ID, 10) + "）"
	if oldCaptchaEnabled != bot.CaptchaExtractEnabled {
		if bot.CaptchaExtractEnabled {
			auditDetail += "；开启验证码提取"
		} else {
			auditDetail += "；关闭验证码提取"
		}
	}
	s.audit(user.Username, "bot_updated", auditDetail, clientIP(r))
	defaultBot, _ := s.store.GetDefaultBot()
	isDefault := defaultBot != nil && defaultBot.ID == bot.ID
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "bot": s.botDetailView(bot, s.requestBaseURL(r), isDefault)})
}

// handleBotDelete 软删除机器人：历史消息保留，机器人停用且不可再发送/接收；至少保留一个可用机器人。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleBotDelete(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	raw := strings.TrimSpace(r.PathValue("id"))
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "机器人编号不合法")
		return
	}
	bot, err := s.store.GetActiveBotByID(id)
	if err != nil {
		if errIsNoRows(err) {
			writeErr(w, http.StatusNotFound, "机器人不存在或已删除")
			return
		}
		writeErr(w, http.StatusInternalServerError, "读取机器人配置失败")
		return
	}
	count, err := s.store.CountActiveBots()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "校验机器人数量失败")
		return
	}
	if count <= 1 {
		writeErr(w, http.StatusBadRequest, "至少需要保留一个可用的机器人")
		return
	}
	if err := s.store.SoftDeleteBot(id); err != nil {
		slog.Error("删除机器人失败", "error", err, "bot_id", id)
		writeErr(w, http.StatusInternalServerError, "删除机器人失败")
		return
	}
	s.pipeline.InvalidateKeywordRules(bot.ID)
	s.invalidateAllBotAccess()
	s.audit(user.Username, "bot_deleted", "删除机器人 "+bot.Name+"（#"+strconv.FormatInt(bot.ID, 10)+"）", clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleBotVerify 调用企业微信 gettoken 接口验证指定机器人的凭据是否可用。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleBotVerify(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	bot, ok := s.resolveBotForRequest(w, r)
	if !ok {
		return
	}
	if bot.CorpID == "" || bot.CorpSecretEnc == "" || bot.AgentID == 0 {
		writeErr(w, http.StatusBadRequest, "请先把企业 ID、AgentId 和 Secret 填写完整")
		return
	}
	secret, err := s.box.Decrypt(bot.CorpSecretEnc)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "读取 Secret 失败，请重新填写 Secret")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	if _, err := s.wecom.GetToken(ctx, bot.ID, bot.CorpID, secret); err != nil {
		slog.Warn("验证企业微信凭据失败", "error", err, "bot_id", bot.ID)
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"error":  wecom.HumanizeError(err),
			"detail": err.Error(),
		})
		return
	}
	if err := s.store.SetBotTokenVerifiedAt(bot.ID, time.Now().UTC().Format(time.RFC3339)); err != nil {
		slog.Error("保存凭据验证时间失败", "error", err, "bot_id", bot.ID)
	}
	s.audit(user.Username, "bot_verified", "企业微信应用凭据验证成功（"+bot.Name+"）", clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "已验证成功，企业微信返回了 access_token"})
}

// handleBotTestSend 管理页「发送测试消息」（成员也可使用，默认发送到路径指定的机器人）。
// 支持 POST JSON 与管理页调试用的 GET 查询参数两种调用方式；GET 必须携带 X-Requested-With 头以避免被跨站请求触发。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleBotTestSend(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Msg         string `json:"msg"`
		MsgType     string `json:"msg_type"`
		ToUser      string `json:"touser"`
		ToParty     string `json:"toparty"`
		ToTag       string `json:"totag"`
		ImageBase64 string `json:"image_base64"`
		ImageURL    string `json:"image_url"`
		Title       string `json:"title"`
		Description string `json:"description"`
		URL         string `json:"url"`
		BtnTxt      string `json:"btntxt"`
	}
	if r.Method == http.MethodGet {
		if !strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Requested-With")), "XMLHttpRequest") {
			writeErr(w, http.StatusForbidden, "缺少请求标识")
			return
		}
		params, err := parseSendParams(r)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		req.Msg = params["msg"]
		req.MsgType = params["msg_type"]
		req.ToUser = params["touser"]
		req.ToParty = params["toparty"]
		req.ToTag = params["totag"]
		req.ImageBase64 = params["image_base64"]
		req.ImageURL = params["image_url"]
		req.Title = params["title"]
		req.Description = params["description"]
		req.URL = params["url"]
		req.BtnTxt = params["btntxt"]
	} else if !decodeJSON(w, r, &req, 8<<20) {
		return
	}
	if strings.TrimSpace(req.Msg) == "" && (strings.TrimSpace(req.MsgType) == "" || strings.TrimSpace(req.MsgType) == "text" || strings.TrimSpace(req.MsgType) == "markdown") {
		req.Msg = "这是一条来自消息中转站的测试消息，看到它说明推送链路已经打通。"
	}
	bot, ok := s.resolveBotForRequest(w, r)
	if !ok {
		return
	}
	msgTypeLabel := strings.ToLower(strings.TrimSpace(req.MsgType))
	if msgTypeLabel == "" {
		msgTypeLabel = "text"
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	out := s.deliverOutgoing(ctx, bot, outgoingOptions{
		MsgType:     req.MsgType,
		Content:     req.Msg,
		ToUser:      req.ToUser,
		ToParty:     req.ToParty,
		ToTag:       req.ToTag,
		ImageBase64: req.ImageBase64,
		ImageURL:    req.ImageURL,
		Title:       req.Title,
		Description: req.Description,
		URL:         req.URL,
		BtnTxt:      req.BtnTxt,
	}, sourceMeta{
		Source:    "test",
		Label:     "系统内测试发送（" + r.Method + " · " + msgTypeLabel + "）· 操作人 " + user.Username,
		IP:        clientIP(r),
		UserAgent: r.UserAgent(),
	})
	if out.ErrCode != 0 {
		writeErr(w, http.StatusBadRequest, out.ErrMsg)
		return
	}
	if err := s.store.SetBotTestSentAt(bot.ID, time.Now().UTC().Format(time.RFC3339)); err != nil {
		slog.Error("保存测试发送时间失败", "error", err, "bot_id", bot.ID)
	}
	s.audit(user.Username, "test_message_sent", "在管理页发送了测试消息（"+bot.Name+"）", clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message_id": out.MessageID, "bot_id": bot.ID, "message": "测试消息已发送，请查看微信是否收到"})
}

// handleBotGenerateCallback 生成并保存一套新的回调 Token 与 EncodingAESKey，明文仅本次返回。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleBotGenerateCallback(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	bot, ok := s.resolveBotForRequest(w, r)
	if !ok {
		return
	}
	token, err := randomAlphaNum(32)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "生成随机 Token 失败")
		return
	}
	aesKey, err := randomAESKey()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "生成随机 EncodingAESKey 失败")
		return
	}
	enc, err := s.box.Encrypt(aesKey)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "保存 EncodingAESKey 失败")
		return
	}
	bot.CallbackToken = token
	bot.CallbackAESKeyEnc = enc
	bot.CallbackVerifiedAt = ""
	if err := s.store.UpdateBot(bot); err != nil {
		writeErr(w, http.StatusInternalServerError, "保存回调配置失败")
		return
	}
	s.audit(user.Username, "callback_credentials_generated", "重新生成了回调 Token 与 EncodingAESKey（"+bot.Name+"）", clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"callback_token":  token,
		"callback_aeskey": aesKey,
		"bot":             botToView(bot, s.requestBaseURL(r)),
	})
}

// handleBotRegenerateSendKey 重新生成指定机器人的推送口令 sendkey，明文仅本次返回。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleBotRegenerateSendKey(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	bot, ok := s.resolveBotForRequest(w, r)
	if !ok {
		return
	}
	randomPart, err := randomToken(24)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "生成随机口令失败")
		return
	}
	key := "sk_" + randomPart
	hint := key[:10] + "…"
	if err := s.store.UpdateBotSendKey(bot.ID, sha256Hex(key), hint); err != nil {
		writeErr(w, http.StatusInternalServerError, "保存推送口令失败")
		return
	}
	s.audit(user.Username, "sendkey_regenerated", "重新生成了推送口令 sendkey（"+bot.Name+"）", clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "bot_id": bot.ID, "sendkey": key, "sendkey_hint": hint})
}

// handleWebhookGet 返回指定机器人的出站 webhook 配置视图。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleWebhookGet(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	bot, ok := s.resolveBotForRequest(w, r)
	if !ok {
		return
	}
	resp := map[string]any{"url": "", "enabled": false, "has_secret": false}
	if wh, err := s.store.GetWebhookByBot(bot.ID); err == nil {
		resp = map[string]any{"url": wh.URL, "enabled": wh.Enabled, "has_secret": wh.SecretEnc != "", "updated_at": wh.UpdatedAt}
	}
	writeJSON(w, http.StatusOK, map[string]any{"webhook": resp, "bot_id": bot.ID})
}

// handleWebhookPut 保存指定机器人的出站 webhook 地址与开关；首次配置或请求时生成签名密钥并仅返回一次明文。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleWebhookPut(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	var req struct {
		URL            string `json:"url"`
		Enabled        bool   `json:"enabled"`
		GenerateSecret bool   `json:"generate_secret"`
	}
	if !decodeJSON(w, r, &req, 64<<10) {
		return
	}
	bot, ok := s.resolveBotForRequest(w, r)
	if !ok {
		return
	}
	targetURL := strings.TrimSpace(req.URL)
	if targetURL != "" && !strings.HasPrefix(targetURL, "http://") && !strings.HasPrefix(targetURL, "https://") {
		writeErr(w, http.StatusBadRequest, "转发地址必须以 http:// 或 https:// 开头")
		return
	}
	if req.Enabled && targetURL == "" {
		writeErr(w, http.StatusBadRequest, "启用转发前请先填写后端接收地址")
		return
	}
	existing, err := s.store.GetWebhookByBot(bot.ID)
	secretEnc := ""
	if err == nil {
		secretEnc = existing.SecretEnc
	}
	var plainSecret string
	if req.GenerateSecret || (secretEnc == "" && targetURL != "") {
		buf := make([]byte, 32)
		if _, err := rand.Read(buf); err != nil {
			writeErr(w, http.StatusInternalServerError, "生成签名密钥失败")
			return
		}
		plainSecret = "whsec_" + hex.EncodeToString(buf)
		secretEnc, err = s.box.Encrypt(plainSecret)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "保存签名密钥失败")
			return
		}
	}
	saved, err := s.store.UpsertWebhook(&store.OutboundWebhook{BotID: bot.ID, URL: targetURL, SecretEnc: secretEnc, Enabled: req.Enabled})
	if err != nil {
		slog.Error("保存 webhook 配置失败", "error", err, "bot_id", bot.ID)
		writeErr(w, http.StatusInternalServerError, "保存转发配置失败")
		return
	}
	s.audit(user.Username, "webhook_updated", "更新了出站转发配置（"+bot.Name+"）", clientIP(r))
	resp := map[string]any{
		"ok":      true,
		"bot_id":  bot.ID,
		"webhook": map[string]any{"url": saved.URL, "enabled": saved.Enabled, "has_secret": saved.SecretEnc != "", "updated_at": saved.UpdatedAt},
	}
	if plainSecret != "" {
		resp["secret"] = plainSecret
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleWebhookTest 发送一条测试事件到指定机器人已配置的后端地址。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleWebhookTest(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	bot, ok := s.resolveBotForRequest(w, r)
	if !ok {
		return
	}
	wh, err := s.store.GetWebhookByBot(bot.ID)
	if err != nil || wh.URL == "" || wh.SecretEnc == "" {
		writeErr(w, http.StatusBadRequest, "请先保存后端地址并生成签名密钥")
		return
	}
	secret, err := s.box.Decrypt(wh.SecretEnc)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "读取签名密钥失败，请重新生成")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	code, snippet, err := s.hook.TestDelivery(ctx, wh.URL, secret, bot.RouteSuffix)
	resp := map[string]any{"ok": err == nil, "status_code": code, "response": snippet}
	if err != nil {
		resp["error"] = err.Error()
	} else {
		resp["message"] = "测试事件已送达，后端返回 HTTP " + strconv.Itoa(code)
	}
	writeJSON(w, http.StatusOK, resp)
}
