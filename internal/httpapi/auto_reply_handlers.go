package httpapi

import (
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// handleAutoReplySettingsGet 返回指定机器人的自动回复设置（总开关、静默时段与单人限频）。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleAutoReplySettingsGet(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	bot, ok := s.resolveBotForRequest(w, r)
	if !ok {
		return
	}
	settings, err := s.store.GetAutoReplySettings(bot.ID)
	if err != nil {
		slog.Error("读取自动回复设置失败", "error", err, "bot_id", bot.ID)
		writeErr(w, http.StatusInternalServerError, "读取自动回复设置失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bot_id": bot.ID, "settings": settings})
}

// handleAutoReplySettingsPut 保存指定机器人的自动回复设置（管理员 + CSRF + 审计）。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleAutoReplySettingsPut(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	bot, ok := s.resolveBotForRequest(w, r)
	if !ok {
		return
	}
	var req struct {
		Enabled                    *bool   `json:"enabled"`
		QuietStart                 *string `json:"quiet_start"`
		QuietEnd                   *string `json:"quiet_end"`
		MaxRepliesPerHourPerSender *int    `json:"max_replies_per_hour_per_sender"`
	}
	if !decodeJSON(w, r, &req, 64<<10) {
		return
	}
	current, err := s.store.GetAutoReplySettings(bot.ID)
	if err != nil {
		slog.Error("读取自动回复设置失败", "error", err, "bot_id", bot.ID)
		writeErr(w, http.StatusInternalServerError, "读取自动回复设置失败")
		return
	}
	if req.Enabled != nil {
		current.Enabled = *req.Enabled
	}
	if req.QuietStart != nil {
		current.QuietStart = strings.TrimSpace(*req.QuietStart)
	}
	if req.QuietEnd != nil {
		current.QuietEnd = strings.TrimSpace(*req.QuietEnd)
	}
	if req.MaxRepliesPerHourPerSender != nil {
		current.MaxRepliesPerHourPerSender = *req.MaxRepliesPerHourPerSender
	}
	if (current.QuietStart == "") != (current.QuietEnd == "") {
		writeErr(w, http.StatusBadRequest, "静默时段的开始和结束时间需要同时填写或同时留空")
		return
	}
	if current.QuietStart != "" {
		if _, err := time.Parse("15:04", current.QuietStart); err != nil {
			writeErr(w, http.StatusBadRequest, "静默开始时间格式应为 HH:MM（例如 23:00）")
			return
		}
		if _, err := time.Parse("15:04", current.QuietEnd); err != nil {
			writeErr(w, http.StatusBadRequest, "静默结束时间格式应为 HH:MM（例如 07:00）")
			return
		}
	}
	if current.MaxRepliesPerHourPerSender < 0 || current.MaxRepliesPerHourPerSender > 1000 {
		writeErr(w, http.StatusBadRequest, "单个发送者每小时最多自动回复条数需要在 0 到 1000 之间（0 表示不限制）")
		return
	}
	if err := s.store.SaveAutoReplySettings(current); err != nil {
		slog.Error("保存自动回复设置失败", "error", err, "bot_id", bot.ID)
		writeErr(w, http.StatusInternalServerError, "保存自动回复设置失败")
		return
	}
	s.audit(user.Username, "auto_reply_settings_updated", "更新自动回复设置（"+bot.Name+"）", clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "bot_id": bot.ID, "settings": current})
}
