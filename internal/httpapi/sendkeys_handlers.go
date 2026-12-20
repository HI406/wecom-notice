package httpapi

import (
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// touchBotSendKeyThrottled 节流更新额外推送令牌最近使用时间（同一令牌 60 秒内最多写库一次）。
//
// 参数：id 为额外推送令牌 ID。
// 返回值：无。
func (s *Server) touchBotSendKeyThrottled(id int64) {
	if id <= 0 {
		return
	}
	now := time.Now()
	s.sendKeyTouchMu.Lock()
	if s.sendKeyTouches == nil {
		s.sendKeyTouches = make(map[int64]time.Time)
	}
	if last, ok := s.sendKeyTouches[id]; ok && now.Sub(last) < time.Minute {
		s.sendKeyTouchMu.Unlock()
		return
	}
	s.sendKeyTouches[id] = now
	if len(s.sendKeyTouches) > 2048 {
		for k, t := range s.sendKeyTouches {
			if now.Sub(t) > time.Hour {
				delete(s.sendKeyTouches, k)
			}
		}
	}
	s.sendKeyTouchMu.Unlock()
	if err := s.store.TouchBotSendKey(id); err != nil {
		slog.Warn("更新推送令牌最近使用时间失败", "error", err, "sendkey_id", id)
	}
}

// touchAPITokenThrottled 节流更新读取 Token 最近使用时间（同一 Token 60 秒内最多写库一次）。
//
// 参数：id 为 API Token ID。
// 返回值：无。
func (s *Server) touchAPITokenThrottled(id int64) {
	if id <= 0 {
		return
	}
	now := time.Now()
	s.apiTokenTouchMu.Lock()
	if s.apiTokenTouches == nil {
		s.apiTokenTouches = make(map[int64]time.Time)
	}
	if last, ok := s.apiTokenTouches[id]; ok && now.Sub(last) < time.Minute {
		s.apiTokenTouchMu.Unlock()
		return
	}
	s.apiTokenTouches[id] = now
	if len(s.apiTokenTouches) > 2048 {
		for k, t := range s.apiTokenTouches {
			if now.Sub(t) > time.Hour {
				delete(s.apiTokenTouches, k)
			}
		}
	}
	s.apiTokenTouchMu.Unlock()
	if err := s.store.TouchAPIToken(id); err != nil {
		slog.Warn("更新 API Token 最近使用时间失败", "error", err, "token_id", id)
	}
}

// handleBotSendKeysList 返回指定机器人的主 sendkey 脱敏提示与额外推送令牌列表。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleBotSendKeysList(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	bot, ok := s.resolveBotForRequest(w, r)
	if !ok {
		return
	}
	keys, err := s.store.ListBotSendKeys(bot.ID)
	if err != nil {
		slog.Error("查询额外推送令牌失败", "error", err, "bot_id", bot.ID)
		writeErr(w, http.StatusInternalServerError, "查询推送令牌失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"bot_id":       bot.ID,
		"primary_hint": bot.SendKeyHint,
		"has_primary":  bot.SendKeyHash != "",
		"keys":         keys,
	})
}

// handleBotSendKeysCreate 为指定机器人生成一条额外推送令牌（明文仅本次返回）。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleBotSendKeysCreate(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if !decodeJSON(w, r, &req, 16<<10) {
		return
	}
	bot, ok := s.resolveBotForRequest(w, r)
	if !ok {
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = "推送令牌"
	}
	if len([]rune(name)) > 40 {
		writeErr(w, http.StatusBadRequest, "令牌名称不能超过 40 个字符")
		return
	}
	if existing, lerr := s.store.ListBotSendKeys(bot.ID); lerr != nil {
		writeErr(w, http.StatusInternalServerError, "查询推送令牌失败")
		return
	} else if len(existing) >= 20 {
		writeErr(w, http.StatusBadRequest, "每个机器人最多创建 20 个额外推送令牌，请先删除不再使用的令牌")
		return
	}
	randomPart, err := randomToken(24)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "生成推送令牌失败")
		return
	}
	key := "sk_" + randomPart
	hint := key[:10] + "…"
	item, err := s.store.CreateBotSendKey(bot.ID, name, sha256Hex(key), hint)
	if err != nil {
		slog.Error("保存额外推送令牌失败", "error", err, "bot_id", bot.ID)
		writeErr(w, http.StatusInternalServerError, "保存推送令牌失败")
		return
	}
	s.audit(user.Username, "sendkey_created", "创建了推送令牌「"+name+"」（"+bot.Name+"）", clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "sendkey": key, "item": item, "bot_id": bot.ID})
}

// handleSendKeyDelete 删除一条额外推送令牌（立即失效）。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleSendKeyDelete(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(strings.TrimSpace(r.PathValue("id")), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "令牌编号不合法")
		return
	}
	item, err := s.store.GetBotSendKey(id)
	if err != nil {
		if errIsNoRows(err) {
			writeErr(w, http.StatusNotFound, "推送令牌不存在")
			return
		}
		writeErr(w, http.StatusInternalServerError, "读取推送令牌失败")
		return
	}
	if err := s.store.DeleteBotSendKey(id); err != nil {
		slog.Error("删除额外推送令牌失败", "error", err, "id", id)
		writeErr(w, http.StatusInternalServerError, "删除推送令牌失败")
		return
	}
	s.audit(user.Username, "sendkey_deleted", "删除了推送令牌「"+item.Name+"」", clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
