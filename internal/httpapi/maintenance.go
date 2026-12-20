package httpapi

import (
	"log/slog"
	"net/http"
	"time"
)

// maintenanceResult 是一次保留期清理的结果汇总。
type maintenanceResult struct {
	MessagesRemoved     int   `json:"messages_removed"`
	FilesRemoved        int   `json:"files_removed"`
	ScheduleRunsRemoved int64 `json:"schedule_runs_removed"`
	AuditRemoved        int64 `json:"audit_removed"`
}

// cleanupMessagesBefore 删除早于指定天数的消息及其关联媒体文件与投递记录（无引用物理文件会安全回收）。
//
// 参数：now 为当前时间；days 为保留天数（<=0 不执行）。
// 返回值：清理结果与错误。
func (s *Server) cleanupMessagesBefore(now time.Time, days int) (maintenanceResult, error) {
	var res maintenanceResult
	if days <= 0 {
		return res, nil
	}
	cutoff := now.AddDate(0, 0, -days).UTC().Format(time.RFC3339)
	removed, paths, err := s.store.PurgeMessagesBefore(cutoff, 200)
	if err != nil {
		return res, err
	}
	res.MessagesRemoved = removed
	seen := map[string]bool{}
	for _, rel := range paths {
		if rel == "" || seen[rel] {
			continue
		}
		seen[rel] = true
		refs, rerr := s.store.CountMediaPathRefs(rel)
		if rerr != nil {
			slog.Warn("统计消息清理后的媒体引用失败", "error", rerr, "path", rel)
			continue
		}
		if refs == 0 && s.media != nil {
			if rerr := s.media.RemoveFile(rel); rerr != nil {
				slog.Warn("删除消息关联媒体文件失败", "error", rerr, "path", rel)
				continue
			}
			res.FilesRemoved++
		}
	}
	if runs, serr := s.store.DeleteScheduledRunsBefore(cutoff); serr == nil {
		res.ScheduleRunsRemoved = runs
	} else {
		slog.Warn("清理定时任务执行记录失败", "error", serr)
	}
	return res, nil
}

// cleanupAuditBefore 删除早于指定天数的审计日志。
//
// 参数：now 为当前时间；days 为保留天数（<=0 不执行）。
// 返回值：删除条数与错误。
func (s *Server) cleanupAuditBefore(now time.Time, days int) (int64, error) {
	if days <= 0 {
		return 0, nil
	}
	cutoff := now.AddDate(0, 0, -days).UTC().Format(time.RFC3339)
	return s.store.DeleteAuditBefore(cutoff)
}

// handleMaintenanceCleanup 手动清理过期消息、媒体、定时任务执行记录（仅管理员，需二次确认，带审计）。
//
// 参数：w 为响应写入器；r 为请求（JSON 可选字段 days：1–3650，未提供时使用 MESSAGE_RETENTION_DAYS）。
// 返回值：无。
func (s *Server) handleMaintenanceCleanup(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	var req struct {
		Days    int  `json:"days"`
		Confirm bool `json:"confirm"`
	}
	if r.ContentLength != 0 {
		if !decodeJSON(w, r, &req, 8<<10) {
			return
		}
	}
	if !req.Confirm {
		writeErr(w, http.StatusBadRequest, "请确认后再执行清理（需要 confirm=true）")
		return
	}
	days := req.Days
	if days < 0 || days > 3650 {
		writeErr(w, http.StatusBadRequest, "清理天数需在 1 到 3650 之间")
		return
	}
	if days == 0 {
		days = s.cfg.MessageRetentionDays
	}
	if days <= 0 {
		writeErr(w, http.StatusBadRequest, "尚未设置消息保留天数，请填写要清理多少天前的消息")
		return
	}
	res, err := s.cleanupMessagesBefore(s.schedulerNow(), days)
	if err != nil {
		slog.Error("手动清理过期消息失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "清理消息失败，请查看服务日志")
		return
	}
	s.audit(user.Username, "maintenance_cleaned", "手动清理 "+itoa(days)+" 天前的消息："+itoa(res.MessagesRemoved)+" 条，回收文件 "+itoa(res.FilesRemoved)+" 个", clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "days": days,
		"messages_removed": res.MessagesRemoved, "files_removed": res.FilesRemoved,
		"schedule_runs_removed": res.ScheduleRunsRemoved,
	})
}

// maybeCleanupRetention 在调度器循环中每天检查一次消息保留期与审计保留期清理。
// 仅在配置了 MESSAGE_RETENTION_DAYS 或 AUDIT_RETENTION_DAYS 时生效。
//
// 参数：now 为当前时间。
// 返回值：无。
func (s *Server) maybeCleanupRetention(now time.Time) {
	if s.cfg.MessageRetentionDays <= 0 && s.cfg.AuditRetentionDays <= 0 {
		return
	}
	s.schedMu.Lock()
	if !s.lastRetentionCleanup.IsZero() && now.Sub(s.lastRetentionCleanup) < 24*time.Hour {
		s.schedMu.Unlock()
		return
	}
	s.lastRetentionCleanup = now
	s.schedMu.Unlock()
	if s.cfg.MessageRetentionDays > 0 {
		res, err := s.cleanupMessagesBefore(now, s.cfg.MessageRetentionDays)
		if err != nil {
			slog.Warn("定时清理过期消息失败", "error", err)
		} else if res.MessagesRemoved > 0 {
			slog.Info("定时清理过期消息完成", "messages_removed", res.MessagesRemoved, "retention_days", s.cfg.MessageRetentionDays)
		}
	}
	if s.cfg.AuditRetentionDays > 0 {
		removed, err := s.cleanupAuditBefore(now, s.cfg.AuditRetentionDays)
		if err != nil {
			slog.Warn("定时清理过期审计日志失败", "error", err)
		} else if removed > 0 {
			slog.Info("定时清理过期审计日志完成", "removed", removed, "retention_days", s.cfg.AuditRetentionDays)
		}
	}
}
