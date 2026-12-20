package httpapi

import (
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// mediaStorageView 汇总媒体目录磁盘使用情况、数据库记录摘要与当前容量限制（供设置页存储治理卡片展示）。
//
// 参数：无。
// 返回值：可直接序列化为 JSON 的 map。
func (s *Server) mediaStorageView() map[string]any {
	view := map[string]any{
		"max_image_bytes": s.cfg.MediaMaxImageBytes,
		"max_file_bytes":  s.cfg.MediaMaxFileBytes,
		"retention_days":  s.cfg.MediaRetentionDays,
		"storage_max_mb":  s.cfg.MediaStorageMaxMB,
		"disk_files":      0,
		"disk_bytes":      int64(0),
	}
	if s.media != nil {
		files, bytes, err := s.media.Usage()
		if err != nil {
			slog.Warn("统计媒体目录使用量失败", "error", err)
		}
		view["disk_files"] = files
		view["disk_bytes"] = bytes
	}
	if count, totalBytes, oldest, newest, err := s.store.MediaStorageSummary(); err == nil {
		view["record_count"] = count
		view["record_bytes"] = totalBytes
		view["oldest_at"] = oldest
		view["newest_at"] = newest
	} else {
		slog.Warn("统计数据媒体记录失败", "error", err)
	}
	return view
}

// handleMediaStorage 返回媒体存储使用情况（仅管理员）。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleMediaStorage(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.mediaStorageView())
}

// handleMediaCleanup 手动触发媒体清理：按指定天数（未指定时使用 MEDIA_RETENTION_DAYS）删除过期媒体记录与无引用文件。
//
// 参数：w 为响应写入器；r 为请求（JSON 可选字段 days：1–3650）。
// 返回值：无。
func (s *Server) handleMediaCleanup(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	var req struct {
		Days int `json:"days"`
	}
	if r.ContentLength != 0 {
		if !decodeJSON(w, r, &req, 8<<10) {
			return
		}
	}
	days := req.Days
	if days < 0 || days > 3650 {
		writeErr(w, http.StatusBadRequest, "清理天数需在 1 到 3650 之间")
		return
	}
	if days == 0 {
		days = s.cfg.MediaRetentionDays
	}
	if days <= 0 {
		writeErr(w, http.StatusBadRequest, "尚未设置媒体保留天数，请填写要清理多少天前的媒体")
		return
	}
	removed, err := s.cleanupExpiredMedia(s.schedulerNow(), days)
	if err != nil {
		slog.Error("手动清理媒体失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "清理媒体失败，请查看服务日志")
		return
	}
	s.audit(user.Username, "media_cleaned", "手动清理 "+strings.TrimSpace(itoa(days))+" 天前的媒体，共清理 "+itoa(removed)+" 条", clientIP(r))
	view := s.mediaStorageView()
	view["removed"] = removed
	view["days"] = days
	writeJSON(w, http.StatusOK, view)
}

// cleanupExpiredMedia 删除早于指定天数的媒体记录并安全回收无引用的去重物理文件。
//
// 参数：now 为当前时间；days 为保留天数（<=0 时不执行）。
// 返回值：清理的媒体记录条数与错误。
func (s *Server) cleanupExpiredMedia(now time.Time, days int) (int, error) {
	if days <= 0 {
		return 0, nil
	}
	cutoff := now.AddDate(0, 0, -days).UTC().Format(time.RFC3339)
	total := 0
	for {
		list, err := s.store.ListExpiredMedia(cutoff, 200)
		if err != nil {
			return total, err
		}
		if len(list) == 0 {
			break
		}
		removedInBatch := 0
		for _, item := range list {
			if err := s.store.DeleteMessageMediaRecord(item.ID); err != nil {
				slog.Warn("删除过期媒体记录失败", "error", err, "media_id", item.ID)
				continue
			}
			removedInBatch++
			total++
			if err := s.store.MarkMessageMediaExpired(item.MessageID); err != nil {
				slog.Warn("标记消息媒体过期失败", "error", err, "message_id", item.MessageID)
			}
			for _, rel := range []string{item.RelativePath, item.ThumbRelativePath} {
				if rel == "" {
					continue
				}
				refs, rerr := s.store.CountMediaPathRefs(rel)
				if rerr != nil {
					slog.Warn("统计媒体引用失败，跳过删除物理文件", "error", rerr, "path", rel)
					continue
				}
				if refs == 0 && s.media != nil {
					if rerr := s.media.RemoveFile(rel); rerr != nil {
						slog.Warn("删除媒体物理文件失败", "error", rerr, "path", rel)
					}
				}
			}
		}
		if removedInBatch == 0 {
			break
		}
	}
	return total, nil
}

// maybeCleanupExpiredMedia 在调度器循环中按小时检查一次媒体保留期清理（MEDIA_RETENTION_DAYS>0 时生效）。
//
// 参数：now 为当前时间。
// 返回值：无。
func (s *Server) maybeCleanupExpiredMedia(now time.Time) {
	if s.cfg.MediaRetentionDays <= 0 || s.media == nil {
		return
	}
	s.schedMu.Lock()
	if !s.lastMediaCleanup.IsZero() && now.Sub(s.lastMediaCleanup) < time.Hour {
		s.schedMu.Unlock()
		return
	}
	s.lastMediaCleanup = now
	s.schedMu.Unlock()
	removed, err := s.cleanupExpiredMedia(now, s.cfg.MediaRetentionDays)
	if err != nil {
		slog.Warn("定时清理过期媒体失败", "error", err)
		return
	}
	if removed > 0 {
		slog.Info("定时清理过期媒体完成", "removed", removed, "retention_days", s.cfg.MediaRetentionDays)
	}
}
