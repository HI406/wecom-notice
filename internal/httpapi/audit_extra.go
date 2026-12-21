package httpapi

import (
	"bytes"
	"encoding/csv"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"wecom-notice/internal/store"
)

// buildAuditFilter 从请求查询参数构造审计日志过滤条件（不含分页）。
//
// 参数：r 为请求。
// 返回值：过滤条件。
func buildAuditFilter(r *http.Request) store.AuditFilter {
	q := r.URL.Query()
	return store.AuditFilter{
		Keyword: strings.TrimSpace(q.Get("q")),
		Actor:   strings.TrimSpace(q.Get("actor")),
		Action:  strings.TrimSpace(q.Get("action")),
		From:    parseDateBound(q.Get("from"), false),
		To:      parseDateBound(q.Get("to"), true),
	}
}

// handleAuditExport 按筛选条件导出审计日志为 CSV（UTF-8 BOM、防公式注入，最多 10000 条，仅管理员）。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleAuditExport(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	filter := buildAuditFilter(r)
	const maxRows = 10000
	const batchSize = 200
	var buf bytes.Buffer
	buf.WriteString("\xEF\xBB\xBF")
	writer := csv.NewWriter(&buf)
	if err := writer.Write([]string{"时间", "操作者", "动作", "详情", "IP"}); err != nil {
		writeErr(w, http.StatusInternalServerError, "生成审计导出文件失败")
		return
	}
	totalWritten := 0
	for page := 1; totalWritten < maxRows; page++ {
		filter.Page = page
		filter.Size = batchSize
		list, _, err := s.store.ListAuditFiltered(filter)
		if err != nil {
			slog.Error("导出审计日志查询失败", "error", err)
			writeErr(w, http.StatusInternalServerError, "导出审计日志失败")
			return
		}
		if len(list) == 0 {
			break
		}
		for _, item := range list {
			if totalWritten >= maxRows {
				break
			}
			if err := writer.Write([]string{
				csvSafeCell(item.CreatedAt), csvSafeCell(item.Actor), csvSafeCell(item.Action), csvSafeCell(item.Detail), csvSafeCell(item.IP),
			}); err != nil {
				writeErr(w, http.StatusInternalServerError, "生成审计导出文件失败")
				return
			}
			totalWritten++
		}
		if len(list) < batchSize {
			break
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		writeErr(w, http.StatusInternalServerError, "生成审计导出文件失败")
		return
	}
	filename := "audit-" + time.Now().Format("20060102-150405") + ".csv"
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=\""+filename+"\"")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Length", strconv.Itoa(buf.Len()))
	if _, err := w.Write(buf.Bytes()); err != nil {
		slog.Warn("写入审计导出响应失败", "error", err)
		return
	}
	s.audit(user.Username, "audit_exported", "导出了审计日志 CSV（"+strconv.Itoa(totalWritten)+" 条）", clientIP(r))
}
