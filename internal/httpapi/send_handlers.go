package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"wecom-notice/internal/pipeline"
	"wecom-notice/internal/store"
	"wecom-notice/internal/webhook"
	"wecom-notice/internal/wecom"
)

// parseSendParams 解析兼容 WeComchan 的推送参数，支持 query、JSON、表单与请求头。
//
// 参数：r 为请求。
// 返回值：小写键名的参数 map；解析失败返回 error。
func parseSendParams(r *http.Request) (map[string]string, error) {
	values := make(map[string]string)
	for k, vs := range r.URL.Query() {
		if len(vs) > 0 {
			values[strings.ToLower(k)] = vs[0]
		}
	}
	if v := r.Header.Get("X-Sendkey"); v != "" {
		values["sendkey"] = v
	}
	if v := r.Header.Get("X-Msg"); v != "" {
		values["msg"] = v
	}
	if v := r.Header.Get("X-Msg-Type"); v != "" {
		values["msg_type"] = v
	}
	if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch {
		ct := r.Header.Get("Content-Type")
		mediaType, _, _ := mime.ParseMediaType(ct)
		switch {
		case strings.HasPrefix(mediaType, "application/json"):
			body, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, 1<<20))
			if err != nil {
				return nil, errors.New("请求体过大或读取失败")
			}
			if len(bytes.TrimSpace(body)) > 0 {
				var obj map[string]any
				if err := json.Unmarshal(body, &obj); err != nil {
					return nil, errors.New("JSON 请求体格式不正确")
				}
				for k, v := range obj {
					values[strings.ToLower(k)] = jsonValueToString(v)
				}
			}
		case mediaType == "application/x-www-form-urlencoded":
			if err := r.ParseForm(); err != nil {
				return nil, errors.New("表单请求体解析失败")
			}
			for k, vs := range r.PostForm {
				if len(vs) > 0 {
					values[strings.ToLower(k)] = vs[0]
				}
			}
		case strings.HasPrefix(mediaType, "multipart/form-data"):
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				return nil, errors.New("multipart 请求体解析失败")
			}
			if r.MultipartForm != nil {
				for k, vs := range r.MultipartForm.Value {
					if len(vs) > 0 {
						values[strings.ToLower(k)] = vs[0]
					}
				}
			}
		default:
			if r.ContentLength > 0 {
				body, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, 1<<20))
				if err == nil && len(bytes.TrimSpace(body)) > 0 && bytes.HasPrefix(bytes.TrimSpace(body), []byte("{")) {
					var obj map[string]any
					if json.Unmarshal(body, &obj) == nil {
						for k, v := range obj {
							values[strings.ToLower(k)] = jsonValueToString(v)
						}
					}
				}
			}
		}
	}
	return values, nil
}

// jsonValueToString 将 JSON 值转为字符串，供推送参数统一处理。
//
// 参数：v 为任意 JSON 值。
// 返回值：字符串表示。
func jsonValueToString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		if x == float64(int64(x)) {
			return strconv.FormatInt(int64(x), 10)
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	case nil:
		return ""
	default:
		b, _ := json.Marshal(x)
		return string(b)
	}
}

// handleSend 兼容 WeComchan 的主动推送接口：GET|POST /{route}。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleSend(w http.ResponseWriter, r *http.Request) {
	route := r.PathValue("route")
	bot, err := s.store.GetBotByRoute(route)
	if err != nil || !bot.Enabled {
		writeJSON(w, http.StatusNotFound, map[string]any{"errcode": 40003, "errmsg": "bot not found or disabled"})
		return
	}
	params, err := parseSendParams(r)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"errcode": 40002, "errmsg": err.Error()})
		return
	}
	sendkey := strings.TrimSpace(params["sendkey"])
	if !s.allowPush("sk:"+sha256Hex(sendkey)+"|bot:"+strconv.FormatInt(bot.ID, 10), "ip:"+clientIP(r)) {
		slog.Warn("推送请求触发限流", "route", bot.RouteSuffix, "ip", clientIP(r))
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"errcode": 42901, "errmsg": "rate limit exceeded"})
		return
	}
	keyMatched, keyLabel := s.validateBotSendKey(bot, sendkey)
	if !keyMatched {
		writeJSON(w, http.StatusOK, map[string]any{"errcode": 40001, "errmsg": "invalid sendkey"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	meta := sourceMeta{
		Source:    "api",
		Label:     "兼容推送路径 " + r.Method + " /" + route + " · " + keyLabel,
		IP:        clientIP(r),
		UserAgent: r.UserAgent(),
	}
	out := s.deliverOutgoing(ctx, bot, outgoingOptions{
		MsgType: params["msg_type"], Content: params["msg"], ToUser: params["touser"], ToParty: params["toparty"], ToTag: params["totag"],
		ImageBase64: params["image_base64"], ImageURL: params["image_url"],
		Title: params["title"], Description: params["description"], URL: params["url"], BtnTxt: params["btntxt"],
	}, meta)
	slog.Info("兼容路径推送已处理", "route", route, "source_label", meta.Label, "ip", meta.IP, "message_id", out.MessageID, "errcode", out.ErrCode)
	resp := map[string]any{"errcode": out.ErrCode, "errmsg": out.ErrMsg, "bot": bot.RouteSuffix}
	if out.ErrCode == 0 {
		resp["message_id"] = out.MessageID
	}
	writeJSON(w, out.HTTPStatus, resp)
}

// validateBotSendKey 校验 sendkey 是否匹配指定机器人的主 sendkey 或任一额外推送令牌（常量时间比较）。
//
// 参数：bot 为目标机器人；sendkey 为明文口令。
// 返回值：是否匹配，以及匹配到的密钥可读名称（用于消息记录审计）；匹配额外令牌时会更新其最近使用时间。
func (s *Server) validateBotSendKey(bot *store.Bot, sendkey string) (bool, string) {
	if sendkey == "" {
		return false, ""
	}
	keyHash := sha256Hex(sendkey)
	if bot.SendKeyHash != "" && constantTimeEqual(keyHash, bot.SendKeyHash) {
		return true, "主 sendkey"
	}
	keys, err := s.store.ListBotSendKeys(bot.ID)
	if err != nil {
		slog.Error("查询机器人推送令牌失败", "error", err, "bot_id", bot.ID)
		return false, ""
	}
	for i := range keys {
		if keys[i].Enabled && constantTimeEqual(keyHash, keys[i].KeyHash) {
			s.touchBotSendKeyThrottled(keys[i].ID)
			name := strings.TrimSpace(keys[i].Name)
			if name == "" {
				name = "推送令牌 #" + strconv.FormatInt(keys[i].ID, 10)
			}
			return true, "推送密钥「" + name + "」"
		}
	}
	return false, ""
}

// findBotBySendKey 在所有未删除机器人中按 sendkey（主 sendkey 或额外令牌）哈希匹配所属机器人。
//
// 参数：key 为 Bearer/参数中的明文 sendkey。
// 返回值：匹配到的机器人、匹配的额外令牌 ID（主令牌为 0）、密钥可读名称（用于审计）；未匹配返回 nil；查询失败返回 error。
func (s *Server) findBotBySendKey(key string) (*store.Bot, int64, string, error) {
	if key == "" {
		return nil, 0, "", nil
	}
	keyHash := sha256Hex(key)
	records, err := s.store.ListSendKeyRecords()
	if err != nil {
		return nil, 0, "", err
	}
	var matchedBotID, matchedKeyID int64
	for _, rec := range records {
		if constantTimeEqual(keyHash, rec.KeyHash) {
			matchedBotID = rec.BotID
			matchedKeyID = rec.KeyID
			break
		}
	}
	if matchedBotID == 0 {
		return nil, 0, "", nil
	}
	bot, err := s.store.GetActiveBotByID(matchedBotID)
	if err != nil {
		if errIsNoRows(err) {
			return nil, 0, "", nil
		}
		return nil, 0, "", err
	}
	if !bot.Enabled {
		return nil, 0, "", nil
	}
	keyLabel := "主 sendkey"
	if matchedKeyID > 0 {
		s.touchBotSendKeyThrottled(matchedKeyID)
		keyLabel = "推送密钥 #" + strconv.FormatInt(matchedKeyID, 10)
		if item, kerr := s.store.GetBotSendKey(matchedKeyID); kerr == nil {
			if name := strings.TrimSpace(item.Name); name != "" {
				keyLabel = "推送密钥「" + name + "」"
			}
		} else {
			slog.Warn("读取推送令牌名称失败，使用编号代替", "error", kerr, "sendkey_id", matchedKeyID)
		}
	}
	return bot, matchedKeyID, keyLabel, nil
}

// handleAPISend 是给后端程序使用的 JSON 发送接口，使用 sendkey 作为 Bearer Token。
//
// 参数：w 为响应写入器；r 为请求；请求体可选 bot 字段（必须与 Token 所属机器人路由一致）。
// 返回值：无。
func (s *Server) handleAPISend(w http.ResponseWriter, r *http.Request) {
	key := bearerToken(r)
	if key == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"errcode": 40001, "errmsg": "invalid token"})
		return
	}
	var req struct {
		Msg         string `json:"msg"`
		MsgType     string `json:"msg_type"`
		ToUser      string `json:"touser"`
		ToParty     string `json:"toparty"`
		ToTag       string `json:"totag"`
		Bot         string `json:"bot"`
		ImageBase64 string `json:"image_base64"`
		ImageURL    string `json:"image_url"`
		Title       string `json:"title"`
		Description string `json:"description"`
		URL         string `json:"url"`
		BtnTxt      string `json:"btntxt"`
	}
	if !decodeJSON(w, r, &req, 8<<20) {
		return
	}
	bot, _, keyLabel, err := s.findBotBySendKey(key)
	if err != nil {
		slog.Error("匹配 sendkey 所属机器人失败", "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]any{"errcode": 50001, "errmsg": "服务器内部错误"})
		return
	}
	if bot == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"errcode": 40001, "errmsg": "invalid token"})
		return
	}
	if specified := strings.ToLower(strings.TrimSpace(req.Bot)); specified != "" && specified != bot.RouteSuffix {
		writeJSON(w, http.StatusForbidden, map[string]any{"errcode": 40001, "errmsg": "token 与指定的 bot 不一致"})
		return
	}
	if !s.allowPush("sk:"+sha256Hex(key)+"|bot:"+strconv.FormatInt(bot.ID, 10), "ip:"+clientIP(r)) {
		slog.Warn("API 推送请求触发限流", "route", bot.RouteSuffix, "ip", clientIP(r))
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"errcode": 42901, "errmsg": "rate limit exceeded"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	meta := sourceMeta{
		Source:    "api",
		Label:     "JSON 推送接口 POST /api/v1/send · " + keyLabel,
		IP:        clientIP(r),
		UserAgent: r.UserAgent(),
	}
	out := s.deliverOutgoing(ctx, bot, outgoingOptions{
		MsgType: req.MsgType, Content: req.Msg, ToUser: req.ToUser, ToParty: req.ToParty, ToTag: req.ToTag,
		ImageBase64: req.ImageBase64, ImageURL: req.ImageURL,
		Title: req.Title, Description: req.Description, URL: req.URL, BtnTxt: req.BtnTxt,
	}, meta)
	slog.Info("JSON API 推送已处理", "route", bot.RouteSuffix, "source_label", meta.Label, "ip", meta.IP, "message_id", out.MessageID, "errcode", out.ErrCode)
	status := http.StatusOK
	if out.ErrCode == 40002 {
		status = http.StatusBadRequest
	} else if out.ErrCode == 40003 {
		status = http.StatusNotFound
	} else if out.ErrCode == 50001 {
		status = http.StatusBadGateway
	}
	resp := map[string]any{"errcode": out.ErrCode, "errmsg": out.ErrMsg, "bot": bot.RouteSuffix}
	if out.ErrCode == 0 {
		resp["message_id"] = out.MessageID
	}
	writeJSON(w, status, resp)
}

// bearerToken 从 Authorization: Bearer xxx 头中提取令牌。
//
// 参数：r 为请求。
// 返回值：令牌字符串；不存在返回空字符串。
func bearerToken(r *http.Request) string {
	h := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

// apiMedia 是拉取 API 返回的消息媒体信息（可用读 Token 调用 download_url / thumb_url 下载）。
type apiMedia struct {
	Available      bool   `json:"available"`
	Kind           string `json:"kind,omitempty"`
	Mime           string `json:"mime,omitempty"`
	Size           int64  `json:"size,omitempty"`
	MediaID        string `json:"media_id,omitempty"`
	FileName       string `json:"file_name,omitempty"`
	ThumbAvailable bool   `json:"thumb_available,omitempty"`
	DownloadURL    string `json:"download_url,omitempty"`
	ThumbURL       string `json:"thumb_url,omitempty"`
}

// apiMessageMediaKind 将消息类型映射为媒体种类（非媒体消息返回空串）。
//
// 参数：msgType 为消息类型。
// 返回值：image/voice/video/file 或空串。
func apiMessageMediaKind(msgType string) string {
	switch strings.ToLower(strings.TrimSpace(msgType)) {
	case "image":
		return "image"
	case "voice":
		return "voice"
	case "video", "shortvideo":
		return "video"
	case "file":
		return "file"
	default:
		return ""
	}
}

// apiMessage 是拉取 API 返回的单条消息结构。
type apiMessage struct {
	ID         int64          `json:"id"`
	BotID      int64          `json:"bot_id"`
	BotRoute   string         `json:"bot_route"`
	BotName    string         `json:"bot_name"`
	Direction  string         `json:"direction"`
	Type       string         `json:"type"`
	From       string         `json:"from"`
	Content    string         `json:"content"`
	MediaID    string         `json:"media_id"`
	ReceivedAt string         `json:"received_at"`
	Media      *apiMedia      `json:"media,omitempty"`
	Extra      map[string]any `json:"extra,omitempty"`
}

// authenticateReadToken 校验读取 API Token（存在、未过期），并节流更新最近使用时间。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：Token 记录与是否通过；失败时已写入 401 JSON。
func (s *Server) authenticateReadToken(w http.ResponseWriter, r *http.Request) (*store.APIToken, bool) {
	token := bearerToken(r)
	if token == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid token"})
		return nil, false
	}
	tok, err := s.store.FindAPIToken("read", sha256Hex(token))
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid token"})
		return nil, false
	}
	if tok.IsExpired(time.Now()) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "token expired"})
		return nil, false
	}
	s.touchAPITokenThrottled(tok.ID)
	return tok, true
}

// handleAPIMessages 供用户后端按游标拉取消息，使用只读 API Token 鉴权。
// Token 绑定机器人时只能读取该机器人；未绑定时可读全部并可用 ?bot=<route> 过滤。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleAPIMessages(w http.ResponseWriter, r *http.Request) {
	tok, ok := s.authenticateReadToken(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	afterID, _ := strconv.ParseInt(q.Get("after_id"), 10, 64)
	if afterID < 0 {
		afterID = 0
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	direction := q.Get("direction")
	filterBotID := int64(0)
	if botRoute := strings.ToLower(strings.TrimSpace(q.Get("bot"))); botRoute != "" {
		bot, berr := s.store.GetBotByRoute(botRoute)
		if berr != nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "bot not found"})
			return
		}
		if tok.BotID > 0 && tok.BotID != bot.ID {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "token scope denied"})
			return
		}
		filterBotID = bot.ID
	} else if tok.BotID > 0 {
		filterBotID = tok.BotID
	}
	list, err := s.store.ListMessagesSince(afterID, limit+1, direction, filterBotID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "query failed"})
		return
	}
	hasMore := len(list) > limit
	if hasMore {
		list = list[:limit]
	}
	baseURL := s.requestBaseURL(r)
	out := make([]apiMessage, 0, len(list))
	nextID := afterID
	for _, m := range list {
		item := apiMessage{
			ID: m.ID, BotID: m.BotID, BotRoute: m.BotRoute, BotName: m.BotName,
			Direction: m.Direction, Type: m.MsgType, From: m.Sender,
			Content: m.Content, MediaID: m.MediaID, ReceivedAt: m.CreatedAt,
			Extra: webhook.ParseExtraFields(m.Extra),
		}
		if kind := apiMessageMediaKind(m.MsgType); kind != "" {
			if m.HasMedia && !m.MediaExpired {
				mediaPath := baseURL + "/api/v1/messages/" + strconv.FormatInt(m.ID, 10)
				info := &apiMedia{Available: true, Kind: kind, Mime: m.MediaMime, Size: m.MediaSize, MediaID: m.MediaID,
					FileName: m.MediaOriginalName, DownloadURL: mediaPath + "/media"}
				if kind == "video" && m.MediaHasThumb {
					info.ThumbAvailable = true
					info.ThumbURL = mediaPath + "/thumb"
				}
				item.Media = info
			} else {
				item.Media = &apiMedia{Available: false, Kind: kind, MediaID: m.MediaID}
			}
		}
		out = append(out, item)
		if m.ID > nextID {
			nextID = m.ID
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": out, "next_after_id": nextID, "has_more": hasMore})
}

// handleAPIMessageMedia 使用只读 API Token 下载消息原图（会校验 Token 的机器人作用域）。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleAPIMessageMedia(w http.ResponseWriter, r *http.Request) {
	tok, ok := s.authenticateReadToken(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(strings.TrimSpace(r.PathValue("id")), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	msg, err := s.store.GetMessage(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if tok.BotID > 0 && tok.BotID != msg.BotID {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "token scope denied"})
		return
	}
	s.serveMessageMediaFile(w, r, id, "private, max-age=300")
}

// handleAPIMessageThumb 使用只读 API Token 下载消息媒体缩略图（会校验 Token 的机器人作用域）。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleAPIMessageThumb(w http.ResponseWriter, r *http.Request) {
	tok, ok := s.authenticateReadToken(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(strings.TrimSpace(r.PathValue("id")), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	msg, err := s.store.GetMessage(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if tok.BotID > 0 && tok.BotID != msg.BotID {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "token scope denied"})
		return
	}
	s.serveMessageMediaThumb(w, r, id, "private, max-age=300")
}

// processCallbackVerify 处理企业微信回调 URL 验证（GET）。
//
// 参数：route 为机器人路径；signature、timestamp、nonce、echostr 为企业微信传入参数。
// 返回值：HTTP 状态码与响应文本。
func (s *Server) processCallbackVerify(route, signature, timestamp, nonce, echostr string) (int, string) {
	bot, err := s.store.GetBotByRoute(route)
	if err != nil || !bot.Enabled {
		return http.StatusNotFound, "bot not found"
	}
	if bot.CallbackToken == "" || bot.CallbackAESKeyEnc == "" {
		return http.StatusBadRequest, "callback not configured"
	}
	aesKey, err := s.box.Decrypt(bot.CallbackAESKeyEnc)
	if err != nil || aesKey == "" {
		slog.Error("解密回调 EncodingAESKey 失败", "error", err)
		return http.StatusInternalServerError, "callback key error"
	}
	if !wecom.VerifySignature(bot.CallbackToken, timestamp, nonce, echostr, signature) {
		slog.Warn("回调 URL 验证签名不正确", "route", route)
		return http.StatusForbidden, "invalid signature"
	}
	plain, receiveID, err := wecom.DecryptAES(aesKey, echostr)
	if err != nil {
		slog.Warn("解密回调 echostr 失败", "error", err)
		return http.StatusBadRequest, "decrypt failed"
	}
	expected := bot.ReceiveID
	if expected == "" {
		expected = bot.CorpID
	}
	if expected == "" || receiveID != expected {
		slog.Warn("回调 receiveId 与 corpid 不一致", "route", route)
		return http.StatusForbidden, "receive id mismatch"
	}
	if err := s.store.SetBotCallbackVerifiedAt(bot.ID, time.Now().UTC().Format(time.RFC3339)); err != nil {
		slog.Error("保存回调验证时间失败", "error", err, "bot_id", bot.ID)
	}
	slog.Info("企业微信回调 URL 验证通过", "route", route)
	return http.StatusOK, plain
}

// handleCallbackVerify 处理 GET /{route}/callback。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleCallbackVerify(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	status, body := s.processCallbackVerify(r.PathValue("route"), q.Get("msg_signature"), q.Get("timestamp"), q.Get("nonce"), q.Get("echostr"))
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

// wecomInboundXML 是企业微信消息明文 XML 结构。
type wecomInboundXML struct {
	XMLName      xml.Name `xml:"xml"`
	ToUserName   string   `xml:"ToUserName"`
	FromUserName string   `xml:"FromUserName"`
	CreateTime   int64    `xml:"CreateTime"`
	MsgType      string   `xml:"MsgType"`
	Content      string   `xml:"Content"`
	MediaId      string   `xml:"MediaId"`
	PicUrl       string   `xml:"PicUrl"`
	MsgId        int64    `xml:"MsgId"`
	AgentID      int64    `xml:"AgentID"`
	Event        string   `xml:"Event"`
	EventKey     string   `xml:"EventKey"`
	Format       string   `xml:"Format"`
	ThumbMediaId string   `xml:"ThumbMediaId"`
	LocationX    string   `xml:"Location_X"`
	LocationY    string   `xml:"Location_Y"`
	Scale        string   `xml:"Scale"`
	Label        string   `xml:"Label"`
	Title        string   `xml:"Title"`
	Description  string   `xml:"Description"`
	Url          string   `xml:"Url"`
	FileName     string   `xml:"FileName"`
	FileSize     int64    `xml:"FileSize"`
}

// parseOptionalFloat 将企业微信 XML 中的数值文本解析为 float64，无法解析时原样返回字符串。
//
// 参数：raw 为原始字符串。
// 返回值：解析成功返回 float64，否则返回去除空白后的字符串。
func parseOptionalFloat(raw string) any {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if f, err := strconv.ParseFloat(raw, 64); err == nil {
		return f
	}
	return raw
}

// processCallbackPost 处理企业微信消息回调（POST）。
//
// 参数：route 为机器人路径；signature、timestamp、nonce 为签名参数；body 为外层 XML 请求体；meta 为回调来源元数据。
// 返回值：HTTP 状态码与响应文本（成功时为空串）。
func (s *Server) processCallbackPost(route, signature, timestamp, nonce string, body []byte, meta sourceMeta) (int, string) {
	bot, err := s.store.GetBotByRoute(route)
	if err != nil || !bot.Enabled {
		return http.StatusNotFound, "bot not found"
	}
	if bot.CallbackToken == "" || bot.CallbackAESKeyEnc == "" {
		return http.StatusBadRequest, "callback not configured"
	}
	var env wecom.EncryptedEnvelope
	if err := xml.Unmarshal(body, &env); err != nil || strings.TrimSpace(env.Encrypt) == "" {
		return http.StatusBadRequest, "invalid xml"
	}
	if !wecom.VerifySignature(bot.CallbackToken, timestamp, nonce, env.Encrypt, signature) {
		slog.Warn("消息回调签名校验失败", "route", route)
		return http.StatusForbidden, "invalid signature"
	}
	aesKey, err := s.box.Decrypt(bot.CallbackAESKeyEnc)
	if err != nil || aesKey == "" {
		slog.Error("解密回调 EncodingAESKey 失败", "error", err)
		return http.StatusInternalServerError, "callback key error"
	}
	plain, receiveID, err := wecom.DecryptAES(aesKey, env.Encrypt)
	if err != nil {
		slog.Warn("解密消息回调失败", "error", err)
		return http.StatusBadRequest, "decrypt failed"
	}
	expected := bot.ReceiveID
	if expected == "" {
		expected = bot.CorpID
	}
	if expected == "" || receiveID != expected {
		slog.Warn("消息回调 receiveId 与 corpid 不一致", "route", route)
		return http.StatusForbidden, "receive id mismatch"
	}
	replayKey := timestamp + "|" + nonce
	if s.replay.Contains(replayKey) {
		return http.StatusOK, ""
	}
	var msg wecomInboundXML
	if err := xml.Unmarshal([]byte(plain), &msg); err != nil {
		slog.Warn("解析回调消息 XML 失败", "error", err)
		return http.StatusBadRequest, "invalid message xml"
	}
	msgType := strings.ToLower(strings.TrimSpace(msg.MsgType))
	if msgType == "" {
		msgType = "unknown"
	}
	content := msg.Content
	if msgType == "event" {
		content = "事件：" + msg.Event
		if msg.EventKey != "" {
			content += "（" + msg.EventKey + "）"
		}
	}
	extraMap := map[string]any{
		"msg_id":      msg.MsgId,
		"agent_id":    msg.AgentID,
		"create_time": msg.CreateTime,
		"to_user":     msg.ToUserName,
		"event":       msg.Event,
		"event_key":   msg.EventKey,
	}
	// 按消息类型补全展示文本与摘要字段（媒体文件本体统一走 media/get 下载，不落库临时 CDN 地址）。
	switch msgType {
	case "image":
		if strings.TrimSpace(content) == "" {
			content = "[图片]"
		}
		extraMap["has_pic_url"] = strings.TrimSpace(msg.PicUrl) != ""
	case "voice":
		if strings.TrimSpace(content) == "" {
			content = "[语音]"
		}
		extraMap["format"] = strings.TrimSpace(msg.Format)
	case "video", "shortvideo":
		if strings.TrimSpace(content) == "" {
			content = "[视频]"
		}
		extraMap["format"] = strings.TrimSpace(msg.Format)
		if strings.TrimSpace(msg.ThumbMediaId) != "" {
			extraMap["has_thumb"] = true
		}
	case "file":
		fileName := strings.TrimSpace(msg.FileName)
		if fileName == "" {
			content = "[文件]"
		} else {
			content = fileName
		}
		extraMap["file_name"] = fileName
		extraMap["file_size"] = msg.FileSize
	case "location":
		label := strings.TrimSpace(msg.Label)
		if label == "" {
			label = strings.TrimSpace(msg.Title)
		}
		content = "[位置]"
		if label != "" {
			content = "[位置] " + label
		}
		extraMap["latitude"] = parseOptionalFloat(msg.LocationX)
		extraMap["longitude"] = parseOptionalFloat(msg.LocationY)
		extraMap["scale"] = parseOptionalFloat(msg.Scale)
		extraMap["label"] = label
	case "link":
		title := strings.TrimSpace(msg.Title)
		if title == "" {
			content = "[链接]"
		} else {
			content = title
		}
		extraMap["title"] = title
		extraMap["description"] = strings.TrimSpace(msg.Description)
		extraMap["url"] = strings.TrimSpace(msg.Url)
	}
	extra := pipeline.ParseExtra(extraMap)
	receivedAt := time.Now()
	if msg.CreateTime > 0 {
		receivedAt = time.Unix(msg.CreateTime, 0)
	}
	job := pipeline.IncomingJob{
		BotID:        bot.ID,
		BotRoute:     bot.RouteSuffix,
		From:         msg.FromUserName,
		MsgType:      msgType,
		Content:      content,
		MediaID:      msg.MediaId,
		Extra:        extra,
		ReceivedAt:   receivedAt,
		Format:       msg.Format,
		ThumbMediaID: msg.ThumbMediaId,
		FileName:     msg.FileName,
		FileSize:     msg.FileSize,
		SourceLabel:  meta.Label,
		SourceIP:     meta.IP,
		SourceAgent:  meta.UserAgent,
	}
	if !s.pipeline.Enqueue(job) {
		slog.Error("入站消息队列已满，返回 500 等待企业微信重试")
		return http.StatusInternalServerError, "busy"
	}
	s.replay.Add(replayKey)
	return http.StatusOK, ""
}

// handleCallbackReceive 处理 POST /{route}/callback：验签解密后立即返回 200，异步处理消息。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleCallbackReceive(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	status, respBody := s.processCallbackPost(r.PathValue("route"), q.Get("msg_signature"), q.Get("timestamp"), q.Get("nonce"), body, sourceMeta{
		Source: "wecom", Label: "企业微信消息回调", IP: clientIP(r), UserAgent: r.UserAgent(),
	})
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	if respBody != "" {
		_, _ = w.Write([]byte(respBody))
	}
}

// handleDevSimulateCallback 在开发模式下模拟一条来自微信用户的消息回调（仅 DEV_MODE=1 且管理员可用）。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleDevSimulateCallback(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.DevMode {
		http.NotFound(w, r)
		return
	}
	if _, _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	var req struct {
		Route        string `json:"route"`
		From         string `json:"from"`
		Content      string `json:"content"`
		MsgType      string `json:"msg_type"`
		MediaID      string `json:"media_id"`
		Format       string `json:"format"`
		ThumbMediaID string `json:"thumb_media_id"`
		FileName     string `json:"file_name"`
		FileSize     int64  `json:"file_size"`
		Event        string `json:"event"`
		EventKey     string `json:"event_key"`
		LocationX    string `json:"location_x"`
		LocationY    string `json:"location_y"`
		Scale        string `json:"scale"`
		Label        string `json:"label"`
		Title        string `json:"title"`
		Description  string `json:"description"`
		URL          string `json:"url"`
	}
	if !decodeJSON(w, r, &req, 64<<10) {
		return
	}
	route := strings.ToLower(strings.TrimSpace(req.Route))
	var bot *store.Bot
	var err error
	if route != "" {
		bot, err = s.store.GetBotByRoute(route)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "指定的机器人不存在或已删除")
			return
		}
	} else {
		bot, err = s.store.GetDefaultBot()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "读取机器人配置失败")
			return
		}
		route = bot.RouteSuffix
	}
	if !bot.Enabled {
		writeErr(w, http.StatusBadRequest, "指定的机器人已停用")
		return
	}
	if bot.CallbackToken == "" || bot.CallbackAESKeyEnc == "" {
		writeErr(w, http.StatusBadRequest, "请先在向导第 5 步生成并保存回调 Token 与 EncodingAESKey")
		return
	}
	aesKey, err := s.box.Decrypt(bot.CallbackAESKeyEnc)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "读取回调密钥失败")
		return
	}
	from := strings.TrimSpace(req.From)
	if from == "" {
		from = "dev_user"
	}
	msgType := strings.TrimSpace(req.MsgType)
	if msgType == "" {
		msgType = "text"
	}
	inner := wecomInboundXML{
		ToUserName: bot.CorpID, FromUserName: from, CreateTime: time.Now().Unix(),
		MsgType: msgType, Content: req.Content, MediaId: strings.TrimSpace(req.MediaID),
		MsgId: time.Now().UnixNano() % 1_000_000_000, AgentID: bot.AgentID,
		Format: req.Format, ThumbMediaId: strings.TrimSpace(req.ThumbMediaID),
		FileName: req.FileName, FileSize: req.FileSize, Event: req.Event, EventKey: req.EventKey,
		LocationX: req.LocationX, LocationY: req.LocationY, Scale: req.Scale, Label: req.Label,
		Title: req.Title, Description: req.Description, Url: req.URL,
	}
	xmlBytes, err := xml.Marshal(inner)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "构造模拟消息失败")
		return
	}
	encrypted, err := wecom.EncryptAES(aesKey, string(xmlBytes), bot.ReceiveID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "加密模拟消息失败: "+err.Error())
		return
	}
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	nonce, _ := randomAlphaNum(12)
	sig := wecom.ComputeSignature(bot.CallbackToken, ts, nonce, encrypted)
	envelope := wecom.BuildEnvelopeXML(encrypted)
	status, respBody := s.processCallbackPost(route, sig, ts, nonce, []byte(envelope), sourceMeta{
		Source: "wecom", Label: "开发模式模拟回调", IP: clientIP(r), UserAgent: r.UserAgent(),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": status == http.StatusOK, "status": status, "response": respBody,
		"message": "已模拟一条微信回复并送入回调处理流程",
	})
}

// ensure fmt/errors imports used even if future edits change usage.
var (
	_ = fmt.Sprintf
	_ = errors.New
)
