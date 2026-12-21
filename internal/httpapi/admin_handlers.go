package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"wecom-notice/internal/auth"
	"wecom-notice/internal/pipeline"
	"wecom-notice/internal/store"
	"wecom-notice/internal/webhook"
	"wecom-notice/internal/wecom"
)

// sendOutcome 是一次发送尝试的结果。
type sendOutcome struct {
	MessageID  int64
	ErrCode    int
	ErrMsg     string
	HTTPStatus int
}

// handleGetBot 返回默认机器人配置视图（兼容 v1 无 ID 接口）。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleGetBot(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	bot, err := s.store.GetDefaultBot()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "读取机器人配置失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bot": s.botDetailView(bot, s.requestBaseURL(r), true)})
}

// validateRouteSuffix 校验推送路径后缀格式与保留字。
//
// 参数：route 为路径后缀。
// 返回值：不合法时返回中文错误。
func validateRouteSuffix(route string) error {
	if len(route) < 1 || len(route) > 32 {
		return errors.New("推送路径长度需要在 1 到 32 个字符之间")
	}
	for _, c := range route {
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			continue
		}
		return errors.New("推送路径只能包含小写字母、数字、短横线和下划线")
	}
	if store.IsReservedRoute(route) {
		return errors.New("这个推送路径是系统保留字，请换一个")
	}
	return nil
}

// outgoingOptions 描述一次主动发送的参数（支持文本、Markdown、图片与链接卡片）。
type outgoingOptions struct {
	MsgType     string
	Content     string
	ToUser      string
	ToParty     string
	ToTag       string
	ImageBase64 string
	ImageURL    string
	Title       string
	Description string
	URL         string
	BtnTxt      string
	// Extra 为附加写入消息 extra 的字段（如定时发送的 schedule_id/run_id/scheduled_for）。
	Extra map[string]any
}

// sourceMeta 描述一次出站消息的来源元数据，用于消息记录与日志审计。
type sourceMeta struct {
	Source    string // 来源类型：api/test/schedule/keyword 等
	Label     string // 可读来源说明：推送令牌名、测试操作人、规则名或计划名
	IP        string // 调用方 IP（外部 API 推送时优先取真实客户端 IP）
	UserAgent string // 调用方 User-Agent
}

// normalizeSourceMeta 清洗来源元数据：去空白并限制字段长度，避免异常请求头撑爆消息记录。
//
// 参数：meta 为原始来源元数据。
// 返回值：规范化后的来源元数据（Source 为空时回退为 api）。
func normalizeSourceMeta(meta sourceMeta) sourceMeta {
	meta.Source = strings.TrimSpace(meta.Source)
	if meta.Source == "" {
		meta.Source = "api"
	}
	meta.Label = truncate(strings.TrimSpace(meta.Label), 200)
	meta.IP = truncate(strings.TrimSpace(meta.IP), 64)
	meta.UserAgent = truncate(strings.TrimSpace(meta.UserAgent), 300)
	return meta
}

// applySourceMeta 将规范化后的来源元数据写入消息记录。
//
// 参数：msg 为待落库的消息；meta 为来源元数据。
// 返回值：写入来源信息后的消息指针。
func applySourceMeta(msg *store.Message, meta sourceMeta) *store.Message {
	meta = normalizeSourceMeta(meta)
	msg.Source = meta.Source
	msg.SourceLabel = meta.Label
	msg.SourceIP = meta.IP
	msg.SourceUserAgent = meta.UserAgent
	return msg
}

// deliverOutgoing 执行一次主动发送：校验参数、调用企业微信并落库（成功或失败都落库）。
//
// 参数：ctx 为上下文；bot 为机器人配置；opts 为发送参数（接收对象任一非空时只使用覆盖值）；meta 为来源元数据。
// 返回值：发送结果（含兼容错误码与 HTTP 状态码）。
func (s *Server) deliverOutgoing(ctx context.Context, bot *store.Bot, opts outgoingOptions, meta sourceMeta) sendOutcome {
	meta = normalizeSourceMeta(meta)
	if !bot.Enabled {
		return sendOutcome{ErrCode: 40003, ErrMsg: "机器人已被禁用", HTTPStatus: http.StatusNotFound}
	}
	msgType := strings.ToLower(strings.TrimSpace(opts.MsgType))
	if msgType == "" {
		msgType = "text"
	}
	if msgType != "text" && msgType != "markdown" && msgType != "image" && msgType != "textcard" {
		return sendOutcome{ErrCode: 40002, ErrMsg: "msg_type 只支持 text、markdown、image 或 textcard", HTTPStatus: http.StatusOK}
	}
	content := opts.Content
	title := strings.TrimSpace(opts.Title)
	description := strings.TrimSpace(opts.Description)
	cardURL := strings.TrimSpace(opts.URL)
	btnTxt := strings.TrimSpace(opts.BtnTxt)
	switch msgType {
	case "text", "markdown":
		if strings.TrimSpace(content) == "" {
			return sendOutcome{ErrCode: 40002, ErrMsg: "消息内容 msg 不能为空", HTTPStatus: http.StatusOK}
		}
		limit := 2048
		if msgType == "markdown" {
			limit = 4096
		}
		if len([]byte(content)) > limit {
			return sendOutcome{ErrCode: 40002, ErrMsg: "消息内容过长，超过企业微信长度限制", HTTPStatus: http.StatusOK}
		}
	case "image":
		if strings.TrimSpace(opts.ImageBase64) == "" && strings.TrimSpace(opts.ImageURL) == "" {
			return sendOutcome{ErrCode: 40002, ErrMsg: "请提供图片内容（上传文件、Base64 或图片地址）", HTTPStatus: http.StatusOK}
		}
	case "textcard":
		if title == "" || cardURL == "" {
			return sendOutcome{ErrCode: 40002, ErrMsg: "链接卡片需要填写标题和跳转链接", HTTPStatus: http.StatusOK}
		}
		if !strings.HasPrefix(cardURL, "http://") && !strings.HasPrefix(cardURL, "https://") {
			return sendOutcome{ErrCode: 40002, ErrMsg: "链接卡片的跳转链接必须以 http:// 或 https:// 开头", HTTPStatus: http.StatusOK}
		}
		if len([]rune(title)) > 128 || len([]rune(description)) > 512 || len(cardURL) > 2048 {
			return sendOutcome{ErrCode: 40002, ErrMsg: "链接卡片内容过长（标题最多 128 字、描述最多 512 字、链接最多 2048 字符）", HTTPStatus: http.StatusOK}
		}
		if btnTxt == "" {
			btnTxt = "详情"
		}
		if len([]rune(btnTxt)) > 4 {
			btnTxt = string([]rune(btnTxt)[:4])
		}
	}
	// 统一出站预处理：含验证码的文本/Markdown 消息自动提取验证码并以纯文本重排（微信端不支持 Markdown）。
	captchaExtracted := false
	if msgType == "text" || msgType == "markdown" {
		var prepared string
		msgType, prepared, captchaExtracted = pipeline.PrepareOutgoing(bot, msgType, content)
		content = prepared
	}
	// 有任意接收对象覆盖时仅使用覆盖值；否则使用机器人默认接收对象。
	var touser, toparty, totag string
	if strings.TrimSpace(opts.ToUser) != "" || strings.TrimSpace(opts.ToParty) != "" || strings.TrimSpace(opts.ToTag) != "" {
		touser = strings.TrimSpace(opts.ToUser)
		toparty = strings.TrimSpace(opts.ToParty)
		totag = strings.TrimSpace(opts.ToTag)
	} else {
		touser = strings.TrimSpace(bot.ToUser)
		toparty = strings.TrimSpace(bot.ToParty)
		totag = strings.TrimSpace(bot.ToTag)
		if touser == "" && toparty == "" && totag == "" {
			touser = "@all"
		}
	}
	senderLabel := touser
	if senderLabel == "" {
		parts := make([]string, 0, 2)
		if toparty != "" {
			parts = append(parts, "部门:"+toparty)
		}
		if totag != "" {
			parts = append(parts, "标签:"+totag)
		}
		senderLabel = strings.Join(parts, " ")
	}
	storedContent := content
	if msgType == "image" {
		storedContent = "[图片]"
	} else if msgType == "textcard" {
		storedContent = title
	}
	extraMap := map[string]any{}
	if msgType == "textcard" {
		extraMap["description"] = description
		extraMap["url"] = cardURL
		extraMap["btntxt"] = btnTxt
	}
	if captchaExtracted {
		extraMap["captcha_extracted"] = true
	}
	for k, v := range opts.Extra {
		extraMap[k] = v
	}
	storedExtra := ""
	if len(extraMap) > 0 {
		storedExtra = pipeline.ParseExtra(extraMap)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	secret, decErr := s.box.Decrypt(bot.CorpSecretEnc)
	if decErr != nil || secret == "" || bot.CorpID == "" || bot.AgentID == 0 {
		msg := "机器人配置不完整：请先在配置向导中填写企业 ID、AgentId 和 Secret"
		_, _ = s.store.InsertMessage(applySourceMeta(&store.Message{BotID: bot.ID, Direction: "out", MsgType: msgType, Sender: senderLabel, Content: storedContent, Status: "failed", Error: msg, Extra: storedExtra, CreatedAt: now}, meta))
		return sendOutcome{ErrCode: 50001, ErrMsg: msg, HTTPStatus: http.StatusOK}
	}

	// 图片：先解析 Base64/URL、校验并上传企业微信素材，再发送。
	if msgType == "image" {
		mediaID, mediaRec, ierr, userMsg := s.resolveOutboundImage(ctx, bot, secret, opts.ImageBase64, opts.ImageURL)
		if userMsg != "" {
			return sendOutcome{ErrCode: 40002, ErrMsg: userMsg, HTTPStatus: http.StatusOK}
		}
		if ierr != nil {
			human := wecom.HumanizeError(ierr)
			slog.Warn("图片上传企业微信失败", "error", ierr, "errcode_msg", human, "bot_id", bot.ID)
			_, _ = s.store.InsertMessage(applySourceMeta(&store.Message{BotID: bot.ID, Direction: "out", MsgType: "image", Sender: senderLabel, Content: "[图片]", Status: "failed", Error: human, CreatedAt: now}, meta))
			return sendOutcome{ErrCode: 50001, ErrMsg: human, HTTPStatus: http.StatusOK}
		}
		_, err := s.wecom.SendWithOptions(ctx, bot.ID, bot.CorpID, secret, bot.AgentID, wecom.SendOptions{
			MsgType: "image", MediaID: mediaID, ToUser: touser, ToParty: toparty, ToTag: totag,
		})
		if err != nil {
			human := wecom.HumanizeError(err)
			slog.Warn("主动发送图片失败", "error", err, "errcode_msg", human, "bot_id", bot.ID)
			_, _ = s.store.InsertMessage(applySourceMeta(&store.Message{BotID: bot.ID, Direction: "out", MsgType: "image", Sender: senderLabel, Content: "[图片]", MediaID: mediaID, Status: "failed", Error: human, CreatedAt: now}, meta))
			return sendOutcome{ErrCode: 50001, ErrMsg: human, HTTPStatus: http.StatusOK}
		}
		msg := applySourceMeta(&store.Message{BotID: bot.ID, Direction: "out", MsgType: "image", Sender: senderLabel, Content: "[图片]", MediaID: mediaID, Status: "sent", CreatedAt: now}, meta)
		id, ierr2 := s.store.InsertMessage(msg)
		if ierr2 != nil {
			slog.Error("发送成功但写入图片消息记录失败", "error", ierr2)
		} else if mediaRec != nil {
			mediaRec.MessageID = id
			if merr := s.store.UpsertMessageMedia(mediaRec); merr != nil {
				slog.Error("写入图片媒体记录失败", "error", merr, "message_id", id)
			}
		}
		return sendOutcome{MessageID: id, ErrCode: 0, ErrMsg: "ok", HTTPStatus: http.StatusOK}
	}

	// 文本 / Markdown / 链接卡片。
	sendOpts := wecom.SendOptions{
		MsgType: msgType,
		Content: content,
		ToUser:  touser,
		ToParty: toparty,
		ToTag:   totag,
	}
	if msgType == "textcard" {
		sendOpts.Title = title
		sendOpts.Description = description
		sendOpts.URL = cardURL
		sendOpts.BtnTxt = btnTxt
	}
	_, err := s.wecom.SendWithOptions(ctx, bot.ID, bot.CorpID, secret, bot.AgentID, sendOpts)
	if err != nil {
		human := wecom.HumanizeError(err)
		slog.Warn("主动发送消息失败", "error", err, "errcode_msg", human, "bot_id", bot.ID)
		_, _ = s.store.InsertMessage(applySourceMeta(&store.Message{BotID: bot.ID, Direction: "out", MsgType: msgType, Sender: senderLabel, Content: storedContent, Status: "failed", Error: human, Extra: storedExtra, CreatedAt: now}, meta))
		return sendOutcome{ErrCode: 50001, ErrMsg: human, HTTPStatus: http.StatusOK}
	}
	msg := applySourceMeta(&store.Message{BotID: bot.ID, Direction: "out", MsgType: msgType, Sender: senderLabel, Content: storedContent, Status: "sent", Extra: storedExtra, CreatedAt: now}, meta)
	id, err := s.store.InsertMessage(msg)
	if err != nil {
		slog.Error("发送成功但写入消息记录失败", "error", err)
	}
	return sendOutcome{MessageID: id, ErrCode: 0, ErrMsg: "ok", HTTPStatus: http.StatusOK}
}

// handleGuideStatus 返回指定机器人（默认机器人）的配置向导进度与检查状态。
//
// 参数：w 为响应写入器；r 为请求（可选查询参数 bot_id）。
// 返回值：无。
func (s *Server) handleGuideStatus(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	bot, ok := s.resolveBotByQuery(w, r, "bot_id")
	if !ok {
		return
	}
	baseURL := s.requestBaseURL(r)
	view := botToView(bot, baseURL)
	prefix, sceneID, region := s.effectiveCaptcha()
	publicIP, _, _ := s.store.GetSetting("server_public_ip")
	inboundCount, _ := s.store.CountAllMessagesForBot("in", bot.ID)
	outboundCount, _ := s.store.CountAllMessagesForBot("out", bot.ID)
	var lastInbound any
	if m, err := s.store.LastInboundMessageForBot(bot.ID); err == nil {
		var deliveryStatus string
		if list, _, lerr := s.store.ListMessages(store.MessageFilter{Page: 1, Size: 5, Direction: "in", BotID: bot.ID}); lerr == nil {
			for _, item := range list {
				if item.ID == m.ID {
					deliveryStatus = item.DeliveryStatus
					break
				}
			}
		}
		lastInbound = map[string]any{
			"id": m.ID, "sender": m.Sender, "content": m.Content, "msg_type": m.MsgType,
			"created_at": m.CreatedAt, "delivery_status": deliveryStatus,
		}
	}
	whView := map[string]any{"url": "", "enabled": false, "has_secret": false}
	if wh, err := s.store.GetWebhookByBot(bot.ID); err == nil {
		whView = map[string]any{"url": wh.URL, "enabled": wh.Enabled, "has_secret": wh.SecretEnc != ""}
	}
	tokens, _ := s.store.ListAPITokens("read")
	tokenCount := 0
	for _, t := range tokens {
		if t.BotID == 0 || t.BotID == bot.ID {
			tokenCount++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"base_url":             baseURL,
		"https":                s.isHTTPS(r),
		"host":                 r.Host,
		"dev_mode":             s.cfg.DevMode,
		"public_ip":            publicIP,
		"bot":                  view,
		"token_verified_at":    bot.TokenVerifiedAt,
		"callback_verified_at": bot.CallbackVerifiedAt,
		"test_sent_at":         bot.TestSentAt,
		"inbound_count":        inboundCount,
		"outbound_count":       outboundCount,
		"last_inbound":         lastInbound,
		"webhook":              whView,
		"read_token_count":     tokenCount,
		"captcha_configured":   prefix != "" && sceneID != "",
		"captcha_enabled":      s.captchaEnabled(),
		"captcha_prefix":       prefix,
		"captcha_scene_id":     sceneID,
		"captcha_region":       region,
	})
}

// handleDashboard 返回概览页所需的汇总数据（登录用户均可访问）。
//
// 参数：w 为响应写入器；r 为请求（可选查询参数 bot_id：不传为全局数据 + 默认机器人状态，传入则按该机器人过滤）。
// 返回值：无。
func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.requireUser(w, r); !ok {
		return
	}
	qBotID := strings.TrimSpace(r.URL.Query().Get("bot_id"))
	bot, ok := s.resolveBotByQuery(w, r, "bot_id")
	if !ok {
		return
	}
	filterBotID := int64(0)
	if qBotID != "" && qBotID != "0" {
		filterBotID = bot.ID
	}
	nowLocal := time.Now()
	startLocal := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, nowLocal.Location()).UTC().Format(time.RFC3339)
	todayIn, _ := s.store.CountMessagesSinceForBot("in", startLocal, filterBotID)
	todayOut, _ := s.store.CountMessagesSinceForBot("out", startLocal, filterBotID)
	totalIn, _ := s.store.CountAllMessagesForBot("in", filterBotID)
	totalOut, _ := s.store.CountAllMessagesForBot("out", filterBotID)
	recent, _ := s.store.ListRecentMessagesForBot(5, filterBotID)
	deliveries, _ := s.store.ListDeliveriesForBot(20, filterBotID)
	failedDeliveries := 0
	for _, d := range deliveries {
		if d.Status == "failed" && d.CreatedAt >= startLocal {
			failedDeliveries++
		}
	}
	webhookConfigured := false
	if wh, err := s.store.GetWebhookByBot(bot.ID); err == nil && wh.URL != "" && wh.SecretEnc != "" {
		webhookConfigured = true
	}
	tokens, _ := s.store.ListAPITokens("read")
	baseURL := s.requestBaseURL(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"bot": map[string]any{
			"id": bot.ID, "name": bot.Name, "route_suffix": bot.RouteSuffix, "enabled": bot.Enabled,
			"configured":  bot.CorpID != "" && bot.AgentID != 0 && bot.CorpSecretEnc != "",
			"has_sendkey": bot.SendKeyHash != "", "sendkey_hint": bot.SendKeyHint,
			"send_url":     baseURL + "/" + bot.RouteSuffix,
			"callback_url": baseURL + "/" + bot.RouteSuffix + "/callback",
		},
		"today":                map[string]int{"in": todayIn, "out": todayOut},
		"total":                map[string]int{"in": totalIn, "out": totalOut},
		"recent_messages":      recent,
		"failed_deliveries":    failedDeliveries,
		"token_verified_at":    bot.TokenVerifiedAt,
		"callback_verified_at": bot.CallbackVerifiedAt,
		"webhook_configured":   webhookConfigured,
		"read_token_count":     len(tokens),
		"captcha_enabled":      s.captchaEnabled(),
	})
}

// handleMessagesList 管理页消息记录查询（支持关键词、方向、日期与分页）。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleMessagesList(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	size, _ := strconv.Atoi(q.Get("size"))
	botID, _ := strconv.ParseInt(strings.TrimSpace(q.Get("bot_id")), 10, 64)
	if botID < 0 {
		botID = 0
	}
	f := store.MessageFilter{
		Query:     strings.TrimSpace(q.Get("q")),
		Direction: q.Get("direction"),
		BotID:     botID,
		Type:      strings.TrimSpace(q.Get("type")),
		Source:    strings.TrimSpace(q.Get("source")),
		HasMedia:  q.Get("has_media") == "1" || q.Get("has_media") == "true",
		Page:      page,
		Size:      size,
		From:      parseDateBound(q.Get("from"), false),
		To:        parseDateBound(q.Get("to"), true),
	}
	if all, ids, perr := s.botAccess(user); perr != nil {
		slog.Error("读取成员机器人权限失败", "error", perr, "user_id", user.ID)
		writeErr(w, http.StatusInternalServerError, "读取账号权限失败")
		return
	} else if !all {
		if botID > 0 {
			if !containsBotID(ids, botID) {
				writeErr(w, http.StatusForbidden, "当前账号没有访问该机器人的权限")
				return
			}
		} else if len(ids) == 1 {
			f.BotID = ids[0]
		} else {
			f.BotIDs = ids
		}
	}
	list, total, err := s.store.ListMessages(f)
	if err != nil {
		slog.Error("查询消息列表失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "查询消息失败")
		return
	}
	if f.Page < 1 {
		f.Page = 1
	}
	if f.Size < 1 || f.Size > 100 {
		f.Size = 20
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": list, "total": total, "page": f.Page, "size": f.Size})
}

// parseDateBound 将日期或 RFC3339 时间字符串解析为 UTC RFC3339 边界。
//
// 参数：raw 为输入字符串；isEnd 为 true 表示取当天结束时间。
// 返回值：解析后的 UTC 时间字符串；无法解析返回空字符串。
func parseDateBound(raw string, isEnd bool) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UTC().Format(time.RFC3339)
	}
	if t, err := time.ParseInLocation("2006-01-02", raw, time.FixedZone("Asia/Shanghai", 8*3600)); err == nil {
		if isEnd {
			t = t.Add(24*time.Hour - time.Second)
		}
		return t.UTC().Format(time.RFC3339)
	}
	return ""
}

// handleDeliveriesList 返回最近出站投递记录。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleDeliveriesList(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.requireUser(w, r); !ok {
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := s.store.ListDeliveries(limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "查询投递记录失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deliveries": list})
}

// handleDeliveryRetry 手动重新投递某条消息（会新建一条投递记录）。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleDeliveryRetry(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "投递记录编号不合法")
		return
	}
	d, err := s.store.GetDelivery(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "投递记录不存在")
		return
	}
	msg, err := s.store.GetMessage(d.MessageID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "关联消息不存在")
		return
	}
	bot, err := s.store.GetActiveBotByID(msg.BotID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "关联机器人已删除或不存在")
		return
	}
	wh, err := s.store.GetWebhookByBot(bot.ID)
	if err != nil || wh.URL == "" || wh.SecretEnc == "" {
		writeErr(w, http.StatusBadRequest, "尚未配置出站转发地址或签名密钥")
		return
	}
	secret, err := s.box.Decrypt(wh.SecretEnc)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "读取签名密钥失败")
		return
	}
	ev := webhook.Event{
		Event: "message.received", MessageID: msg.ID, Bot: bot.RouteSuffix, From: msg.Sender,
		Type: msg.MsgType, Content: msg.Content, MediaID: msg.MediaID, ReceivedAt: msg.CreatedAt,
		Extra: webhook.ParseExtraFields(msg.Extra),
	}
	// 重试转发时一并带上原消息已触发的关键词自动回复摘要。
	if reply, rerr := s.store.FindKeywordReplyByInbound(msg.ID); rerr == nil {
		info := &webhook.AutoReplyInfo{RuleName: "", MessageID: reply.ID, OK: reply.Status != "failed"}
		var extra map[string]any
		if json.Unmarshal([]byte(reply.Extra), &extra) == nil {
			if v, ok := extra["rule_id"].(float64); ok {
				info.RuleID = int64(v)
			}
			if v, ok := extra["rule_name"].(string); ok {
				info.RuleName = v
			}
		}
		ev.AutoReply = info
	}
	body, err := webhook.BuildEvent(ev)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "构造转发事件失败")
		return
	}
	newID, err := s.store.CreateDelivery(msg.ID, wh.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "创建投递记录失败")
		return
	}
	s.hook.DeliverAsync(newID, wh.URL, secret, body)
	s.audit(user.Username, "delivery_retried", "手动重试投递 #"+strconv.FormatInt(id, 10), clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "delivery_id": newID})
}

// handleTokensList 返回拉取 API Token 列表。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleTokensList(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	rawBotID := strings.TrimSpace(r.URL.Query().Get("bot_id"))
	var filterBotID int64
	if rawBotID != "" {
		v, err := strconv.ParseInt(rawBotID, 10, 64)
		if err != nil || v < 0 {
			writeErr(w, http.StatusBadRequest, "机器人编号不合法")
			return
		}
		filterBotID = v
	}
	list, err := s.store.ListAPITokensByBot("read", filterBotID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "查询 Token 列表失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": list})
}

// handleTokensCreate 生成一个新的拉取 API Token（明文仅本次返回）。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleTokensCreate(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	var req struct {
		Name          string `json:"name"`
		BotID         int64  `json:"bot_id"`
		ExpiresInDays int    `json:"expires_in_days"`
		ExpiresAt     string `json:"expires_at"`
	}
	if r.ContentLength != 0 {
		if !decodeJSON(w, r, &req, 64<<10) {
			return
		}
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = "读取 Token"
	}
	if req.BotID < 0 {
		writeErr(w, http.StatusBadRequest, "机器人编号不合法")
		return
	}
	if req.BotID > 0 {
		if _, err := s.store.GetActiveBotByID(req.BotID); err != nil {
			writeErr(w, http.StatusBadRequest, "指定的机器人不存在或已删除")
			return
		}
	}
	randomPart, err := randomToken(24)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "生成 Token 失败")
		return
	}
	expiresAt := ""
	if strings.TrimSpace(req.ExpiresAt) != "" {
		parsed, perr := time.Parse(time.RFC3339, strings.TrimSpace(req.ExpiresAt))
		if perr != nil || !parsed.After(time.Now()) {
			writeErr(w, http.StatusBadRequest, "过期时间格式不正确或早于当前时间（需 RFC3339）")
			return
		}
		expiresAt = parsed.UTC().Format(time.RFC3339)
	} else if req.ExpiresInDays != 0 {
		if req.ExpiresInDays < 1 || req.ExpiresInDays > 3650 {
			writeErr(w, http.StatusBadRequest, "有效期天数需在 1 到 3650 之间（0 表示永不过期）")
			return
		}
		expiresAt = time.Now().UTC().AddDate(0, 0, req.ExpiresInDays).Format(time.RFC3339)
	}
	token := "wnr_" + randomPart
	hint := token[:12] + "…"
	item, err := s.store.CreateAPITokenWithExpiry(name, "read", sha256Hex(token), hint, req.BotID, expiresAt)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "保存 Token 失败")
		return
	}
	scope := "全部机器人"
	if req.BotID > 0 {
		scope = "机器人 #" + strconv.FormatInt(req.BotID, 10)
	}
	if expiresAt != "" {
		scope += "，有效期至 " + expiresAt
	}
	s.audit(user.Username, "api_token_created", "创建了拉取 API Token（"+scope+"）", clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "token": token, "item": item})
}

// handleTokenDelete 撤销一个拉取 API Token。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleTokenDelete(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "Token 编号不合法")
		return
	}
	if err := s.store.DeleteAPIToken(id); err != nil {
		writeErr(w, http.StatusInternalServerError, "撤销 Token 失败")
		return
	}
	s.audit(user.Username, "api_token_deleted", "撤销了拉取 API Token", clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleSettingsGet 返回系统设置（非敏感）与验证码当前配置。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleSettingsGet(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	prefix, sceneID, region := s.effectiveCaptcha()
	publicIP, _, _ := s.store.GetSetting("server_public_ip")
	writeJSON(w, http.StatusOK, map[string]any{
		"captcha_enabled":        s.captchaEnabled(),
		"captcha_prefix":         prefix,
		"captcha_scene_id":       sceneID,
		"captcha_region":         region,
		"server_public_ip":       publicIP,
		"base_url":               s.requestBaseURL(r),
		"version":                s.cfg.Version,
		"dev_mode":               s.cfg.DevMode,
		"totp_enabled":           user.TOTPEnabled,
		"totp_enabled_at":        user.TOTPEnabledAt,
		"message_retention_days": s.cfg.MessageRetentionDays,
		"audit_retention_days":   s.cfg.AuditRetentionDays,
	})
}

// handleSettingsPut 更新系统设置中的验证码配置与公网 IP。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleSettingsPut(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	var req struct {
		CaptchaEnabled *bool   `json:"captcha_enabled"`
		CaptchaPrefix  *string `json:"captcha_prefix"`
		CaptchaSceneID *string `json:"captcha_scene_id"`
		CaptchaRegion  *string `json:"captcha_region"`
		ServerPublicIP *string `json:"server_public_ip"`
	}
	if !decodeJSON(w, r, &req, 64<<10) {
		return
	}
	captchaToggleDetail := ""
	if req.CaptchaEnabled != nil {
		oldEnabled := s.captchaEnabled()
		if err := s.store.SetSetting("captcha_enabled", strconv.FormatBool(*req.CaptchaEnabled)); err != nil {
			writeErr(w, http.StatusInternalServerError, "保存人机验证开关失败")
			return
		}
		if oldEnabled != *req.CaptchaEnabled {
			if *req.CaptchaEnabled {
				captchaToggleDetail = "；重新开启了 ESA AI 人机验证"
				slog.Info("管理员重新开启 ESA AI 人机验证", "operator", user.Username, "ip", clientIP(r))
			} else {
				captchaToggleDetail = "；关闭了 ESA AI 人机验证（登录暂不要求人机验证，仅建议测试期间使用）"
				slog.Warn("管理员关闭了 ESA AI 人机验证", "operator", user.Username, "ip", clientIP(r))
			}
		}
	}
	if req.CaptchaPrefix != nil {
		v := strings.TrimSpace(*req.CaptchaPrefix)
		if v == "" || len(v) > 64 || strings.ContainsAny(v, " \t\r\n") {
			writeErr(w, http.StatusBadRequest, "身份标 prefix 不能为空，且不能包含空白字符")
			return
		}
		if err := s.store.SetSetting("captcha_prefix", v); err != nil {
			writeErr(w, http.StatusInternalServerError, "保存验证码配置失败")
			return
		}
	}
	if req.CaptchaSceneID != nil {
		v := strings.TrimSpace(*req.CaptchaSceneID)
		if v == "" || len(v) > 64 || strings.ContainsAny(v, " \t\r\n") {
			writeErr(w, http.StatusBadRequest, "场景 ID 不能为空，且不能包含空白字符")
			return
		}
		if err := s.store.SetSetting("captcha_scene_id", v); err != nil {
			writeErr(w, http.StatusInternalServerError, "保存验证码配置失败")
			return
		}
	}
	if req.CaptchaRegion != nil {
		v := strings.TrimSpace(*req.CaptchaRegion)
		if v != "cn" && v != "sgp" {
			writeErr(w, http.StatusBadRequest, "地域只能是 cn 或 sgp")
			return
		}
		if err := s.store.SetSetting("captcha_region", v); err != nil {
			writeErr(w, http.StatusInternalServerError, "保存验证码配置失败")
			return
		}
	}
	if req.ServerPublicIP != nil {
		v := strings.TrimSpace(*req.ServerPublicIP)
		if v != "" && net.ParseIP(v) == nil {
			writeErr(w, http.StatusBadRequest, "服务器公网 IP 格式不正确")
			return
		}
		if err := s.store.SetSetting("server_public_ip", v); err != nil {
			writeErr(w, http.StatusInternalServerError, "保存服务器 IP 失败")
			return
		}
	}
	s.audit(user.Username, "settings_updated", "更新了系统设置"+captchaToggleDetail, clientIP(r))
	prefix, sceneID, region := s.effectiveCaptcha()
	publicIP, _, _ := s.store.GetSetting("server_public_ip")
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"captcha_enabled":  s.captchaEnabled(),
		"captcha_prefix":   prefix,
		"captcha_scene_id": sceneID,
		"captcha_region":   region,
		"server_public_ip": publicIP,
	})
}

// handleDetectPublicIP 尝试自动探测服务器公网出口 IP 并保存。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleDetectPublicIP(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	ip, err := s.detectPublicIP(ctx)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "未能自动探测到公网 IP，请手动填写服务器公网 IP")
		return
	}
	_ = s.store.SetSetting("server_public_ip", ip)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ip": ip})
}

// handleUsersList 返回全部账号列表。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleUsersList(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	users, err := s.store.ListUsers()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "查询账号列表失败")
		return
	}
	accessMap, aerr := s.store.ListAllUserBotAccess()
	if aerr != nil {
		slog.Warn("读取成员机器人授权失败", "error", aerr)
		accessMap = map[int64][]int64{}
	}
	out := make([]map[string]any, 0, len(users))
	for i := range users {
		view := publicUser(&users[i])
		if ids := accessMap[users[i].ID]; len(ids) > 0 {
			view["bot_ids"] = ids
		} else {
			view["bot_ids"] = []int64{}
		}
		out = append(out, view)
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": out})
}

// handleUsersCreate 创建新的授权账号。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleUsersCreate(w http.ResponseWriter, r *http.Request) {
	admin, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	var req struct {
		Username string  `json:"username"`
		Password string  `json:"password"`
		Role     string  `json:"role"`
		BotIDs   []int64 `json:"bot_ids"`
	}
	if !decodeJSON(w, r, &req, 64<<10) {
		return
	}
	username := strings.TrimSpace(req.Username)
	if err := auth.ValidateUsername(username); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Role == "" {
		req.Role = "member"
	}
	if req.Role != "admin" && req.Role != "member" {
		writeErr(w, http.StatusBadRequest, "角色只能是管理员或成员")
		return
	}
	if err := auth.ValidatePassword(req.Password); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "创建账号失败，请重试")
		return
	}
	user, err := s.store.CreateUser(username, hash, req.Role)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			writeErr(w, http.StatusConflict, "这个用户名已被使用")
			return
		}
		slog.Error("创建账号失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "创建账号失败，请重试")
		return
	}
	if ids := normalizeBotIDList(req.BotIDs); len(ids) > 0 {
		if err := s.store.SetUserBotAccess(user.ID, ids); err != nil {
			slog.Error("保存成员机器人授权失败", "error", err, "user_id", user.ID)
			writeErr(w, http.StatusInternalServerError, "保存账号机器人权限失败")
			return
		}
		s.invalidateUserBotAccess(user.ID)
	}
	s.audit(admin.Username, "user_created", "创建账号 "+username+"（"+req.Role+"）", clientIP(r))
	view := publicUser(user)
	view["bot_ids"] = req.BotIDs
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "user": view})
}

// handleUsersUpdate 修改账号角色、禁用状态或重置密码。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleUsersUpdate(w http.ResponseWriter, r *http.Request) {
	admin, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "账号编号不合法")
		return
	}
	target, err := s.store.GetUserByID(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "账号不存在")
		return
	}
	var req struct {
		Role     *string  `json:"role"`
		Disabled *bool    `json:"disabled"`
		Password *string  `json:"password"`
		BotIDs   *[]int64 `json:"bot_ids"`
	}
	if !decodeJSON(w, r, &req, 64<<10) {
		return
	}
	newRole := target.Role
	newDisabled := target.Disabled
	if req.Role != nil {
		role := strings.TrimSpace(*req.Role)
		if role != "admin" && role != "member" {
			writeErr(w, http.StatusBadRequest, "角色只能是管理员或成员")
			return
		}
		newRole = role
	}
	if req.Disabled != nil {
		newDisabled = *req.Disabled
	}
	if target.ID == admin.ID && (newRole != target.Role || newDisabled) {
		writeErr(w, http.StatusBadRequest, "不能修改自己的角色或禁用自己的账号")
		return
	}
	if target.Role == "admin" && (newRole != "admin" || newDisabled) {
		others, err := s.store.CountActiveAdmins(target.ID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "校验管理员数量失败")
			return
		}
		if others == 0 {
			writeErr(w, http.StatusBadRequest, "至少需要保留一个可用的管理员账号")
			return
		}
	}
	passwordHash := ""
	if req.Password != nil && *req.Password != "" {
		if err := auth.ValidatePassword(*req.Password); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		hash, err := auth.HashPassword(*req.Password)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "重置密码失败")
			return
		}
		passwordHash = hash
	}
	if err := s.store.UpdateUser(target.ID, newRole, newDisabled, passwordHash); err != nil {
		writeErr(w, http.StatusInternalServerError, "保存账号失败")
		return
	}
	if req.BotIDs != nil {
		if err := s.store.SetUserBotAccess(target.ID, normalizeBotIDList(*req.BotIDs)); err != nil {
			slog.Error("保存成员机器人授权失败", "error", err, "user_id", target.ID)
			writeErr(w, http.StatusInternalServerError, "保存账号机器人权限失败")
			return
		}
		s.invalidateUserBotAccess(target.ID)
	}
	if passwordHash != "" || newDisabled {
		_ = s.store.DeleteOtherSessions(target.ID, "")
	}
	s.audit(admin.Username, "user_updated", "修改账号 "+target.Username, clientIP(r))
	updated, _ := s.store.GetUserByID(target.ID)
	view := publicUser(updated)
	if ids, aerr := s.store.ListUserBotIDs(target.ID); aerr == nil {
		view["bot_ids"] = ids
	} else {
		view["bot_ids"] = []int64{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "user": view})
}

// handleUsersDelete 删除指定账号。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleUsersDelete(w http.ResponseWriter, r *http.Request) {
	admin, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "账号编号不合法")
		return
	}
	target, err := s.store.GetUserByID(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "账号不存在")
		return
	}
	if target.ID == admin.ID {
		writeErr(w, http.StatusBadRequest, "不能删除当前登录的账号")
		return
	}
	if target.Role == "admin" && !target.Disabled {
		others, err := s.store.CountActiveAdmins(target.ID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "校验管理员数量失败")
			return
		}
		if others == 0 {
			writeErr(w, http.StatusBadRequest, "至少需要保留一个可用的管理员账号")
			return
		}
	}
	if err := s.store.DeleteUser(target.ID); err != nil {
		writeErr(w, http.StatusInternalServerError, "删除账号失败")
		return
	}
	s.invalidateUserBotAccess(target.ID)
	s.audit(admin.Username, "user_deleted", "删除账号 "+target.Username, clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleUserLogoutAll 强制指定账号的所有会话下线。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleUserLogoutAll(w http.ResponseWriter, r *http.Request) {
	admin, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "账号编号不合法")
		return
	}
	target, err := s.store.GetUserByID(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "账号不存在")
		return
	}
	keep := ""
	if target.ID == admin.ID {
		_, keep, _ = s.currentUser(r)
	}
	if err := s.store.DeleteOtherSessions(target.ID, keep); err != nil {
		writeErr(w, http.StatusInternalServerError, "强制下线失败")
		return
	}
	s.audit(admin.Username, "user_sessions_revoked", "强制下线账号 "+target.Username, clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleAuditList 返回最近审计日志。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleAuditList(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	q := r.URL.Query()
	page, _ := strconv.Atoi(strings.TrimSpace(q.Get("page")))
	size, _ := strconv.Atoi(strings.TrimSpace(q.Get("size")))
	if size <= 0 {
		// 兼容旧版 ?limit= 参数。
		if limit, _ := strconv.Atoi(strings.TrimSpace(q.Get("limit"))); limit > 0 {
			size = limit
		}
	}
	filter := store.AuditFilter{
		Keyword: strings.TrimSpace(q.Get("q")),
		Actor:   strings.TrimSpace(q.Get("actor")),
		Action:  strings.TrimSpace(q.Get("action")),
		From:    parseDateBound(q.Get("from"), false),
		To:      parseDateBound(q.Get("to"), true),
		Page:    page,
		Size:    size,
	}
	if filter.Page < 1 {
		filter.Page = 1
	}
	if filter.Size < 1 {
		filter.Size = 50
	}
	if filter.Size > 200 {
		filter.Size = 200
	}
	list, total, err := s.store.ListAuditFiltered(filter)
	if err != nil {
		slog.Error("查询审计日志失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "查询审计日志失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"logs": list, "total": total, "page": filter.Page, "size": filter.Size})
}

// ensure imports used (base64 used for future AES validation; sha256 used indirectly).
var (
	_ = base64.RawStdEncoding
	_ = sha256.Sum256
)
