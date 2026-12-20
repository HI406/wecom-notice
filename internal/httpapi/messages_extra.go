package httpapi

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"wecom-notice/internal/store"
)

// maxMessagesExport 是单次导出的消息条数上限。
const maxMessagesExport = 10000

// handleMessageDetail 返回单条消息详情，以及它关联的回复关系（命中自动回复或作为回复指向的原消息）。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleMessageDetail(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(strings.TrimSpace(r.PathValue("id")), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "消息编号不合法")
		return
	}
	msg, err := s.store.GetMessage(id)
	if err != nil {
		if errIsNoRows(err) {
			writeErr(w, http.StatusNotFound, "消息不存在")
			return
		}
		slog.Error("读取消息详情失败", "error", err, "message_id", id)
		writeErr(w, http.StatusInternalServerError, "读取消息失败")
		return
	}
	if !s.canAccessBotID(user, msg.BotID) {
		writeErr(w, http.StatusForbidden, "当前账号没有访问该机器人的权限")
		return
	}
	resp := map[string]any{"message": msg}
	if msg.ReplyTo > 0 {
		if parent, perr := s.store.GetMessage(msg.ReplyTo); perr == nil {
			resp["reply_to_message"] = parent
		}
	}
	if msg.Direction == "in" {
		if reply, rerr := s.store.FindKeywordReplyByInbound(msg.ID); rerr == nil && reply != nil {
			resp["keyword_reply"] = reply
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// csvSafeCell 防止导出的 CSV 被表格软件当作公式执行（以 = + - @ 开头时前置单引号）。
//
// 参数：value 为原始单元格内容。
// 返回值：安全的单元格内容。
func csvSafeCell(value string) string {
	if value == "" {
		return value
	}
	switch value[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + value
	}
	return value
}

// handleMessagesExport 按当前筛选条件导出消息为 CSV 或 JSON（最多 10000 条，仅管理员，带审计）。
//
// 参数：w 为响应写入器；r 为请求（format=csv|json 及与列表一致的过滤参数）。
// 返回值：无。
func (s *Server) handleMessagesExport(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	format := strings.ToLower(strings.TrimSpace(q.Get("format")))
	if format == "" {
		format = "csv"
	}
	if format != "csv" && format != "json" {
		writeErr(w, http.StatusBadRequest, "导出格式只支持 csv 或 json")
		return
	}
	botID, _ := strconv.ParseInt(strings.TrimSpace(q.Get("bot_id")), 10, 64)
	if botID < 0 {
		botID = 0
	}
	filter := store.MessageFilter{
		Query:     strings.TrimSpace(q.Get("q")),
		Direction: q.Get("direction"),
		BotID:     botID,
		Type:      strings.TrimSpace(q.Get("type")),
		Source:    strings.TrimSpace(q.Get("source")),
		HasMedia:  q.Get("has_media") == "1" || q.Get("has_media") == "true",
		From:      parseDateBound(q.Get("from"), false),
		To:        parseDateBound(q.Get("to"), true),
		Page:      1,
		Size:      100,
	}
	all := make([]store.Message, 0)
	for len(all) < maxMessagesExport {
		list, total, err := s.store.ListMessages(filter)
		if err != nil {
			slog.Error("导出查询消息失败", "error", err)
			writeErr(w, http.StatusInternalServerError, "导出消息失败")
			return
		}
		all = append(all, list...)
		if len(list) == 0 || len(all) >= total {
			break
		}
		filter.Page++
	}
	if len(all) > maxMessagesExport {
		all = all[:maxMessagesExport]
	}
	localNow := time.Now().In(time.FixedZone("Asia/Shanghai", 8*3600))
	filename := "messages-" + localNow.Format("20060102-150405")
	if format == "json" {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`.json"`)
		w.WriteHeader(http.StatusOK)
		type exportItem struct {
			store.Message
			Media *store.MessageMedia `json:"media,omitempty"`
		}
		items := make([]exportItem, 0, len(all))
		for _, m := range all {
			item := exportItem{Message: m}
			if media, merr := s.store.GetMessageMedia(m.ID); merr == nil {
				item.Media = media
			}
			items = append(items, item)
		}
		encoder := json.NewEncoder(w)
		encoder.SetEscapeHTML(false)
		_ = encoder.Encode(map[string]any{
			"exported_at": time.Now().UTC().Format(time.RFC3339),
			"count":       len(items),
			"messages":    items,
		})
	} else {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`.csv"`)
		w.WriteHeader(http.StatusOK)
		// 写入 UTF-8 BOM，便于 Excel 正确识别中文。
		_, _ = w.Write([]byte{0xEF, 0xBB, 0xBF})
		writer := csv.NewWriter(w)
		_ = writer.Write([]string{"ID", "时间(UTC)", "机器人", "方向", "类型", "来源", "发送者", "内容", "状态", "错误", "是否含媒体", "附加信息", "来源说明", "来源IP", "客户端UA"})
		for _, m := range all {
			hasMedia := "否"
			if _, merr := s.store.GetMessageMedia(m.ID); merr == nil {
				hasMedia = "是"
			}
			_ = writer.Write([]string{
				strconv.FormatInt(m.ID, 10),
				m.CreatedAt,
				"#" + strconv.FormatInt(m.BotID, 10),
				m.Direction,
				m.MsgType,
				m.Source,
				csvSafeCell(m.Sender),
				csvSafeCell(m.Content),
				m.Status,
				csvSafeCell(m.Error),
				hasMedia,
				csvSafeCell(m.Extra),
				csvSafeCell(m.SourceLabel),
				csvSafeCell(m.SourceIP),
				csvSafeCell(m.SourceUserAgent),
			})
		}
		writer.Flush()
	}
	s.audit(user.Username, "messages_exported", fmt.Sprintf("导出 %d 条消息（%s）", len(all), format), clientIP(r))
}
