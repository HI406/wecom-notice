package httpapi

import (
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"wecom-notice/internal/store"
)

// statsTimezone 是数据大屏统计使用的本地时区（与业务侧一致，固定 Asia/Shanghai +8）。
var statsTimezone = time.FixedZone("Asia/Shanghai", 8*3600)

// handleStats 返回概览数据大屏所需的聚合统计（登录用户均可访问）。
//
// 参数：w 为响应写入器；r 为请求（查询参数 days：7/14/30 等 1–90，默认 14；bot_id：可选机器人过滤）。
// 返回值：无。
func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	days, _ := strconv.Atoi(strings.TrimSpace(q.Get("days")))
	if days <= 0 {
		days = 14
	}
	if days > 90 {
		days = 90
	}
	botID, _ := strconv.ParseInt(strings.TrimSpace(q.Get("bot_id")), 10, 64)
	if botID < 0 {
		botID = 0
	}
	if botID > 0 {
		if _, err := s.store.GetBotByID(botID); err != nil {
			writeErr(w, http.StatusBadRequest, "指定的机器人不存在")
			return
		}
		if !s.canAccessBotID(user, botID) {
			writeErr(w, http.StatusForbidden, "当前账号没有访问该机器人的权限")
			return
		}
	}
	now := time.Now()
	var stats *store.DashboardStats
	if all, ids, perr := s.botAccess(user); perr != nil {
		writeErr(w, http.StatusInternalServerError, "读取账号权限失败")
		return
	} else if !all && botID == 0 {
		// 成员被限制访问多个机器人且未指定 bot_id：逐个聚合后合并，避免看到未授权机器人数据。
		for _, id := range ids {
			one, oerr := s.store.LoadDashboardStats(days, id, statsTimezone, now)
			if oerr != nil {
				slog.Error("聚合概览统计数据失败", "error", oerr, "bot_id", id)
				writeErr(w, http.StatusInternalServerError, "读取统计数据失败，请稍后重试")
				return
			}
			if stats == nil {
				stats = one
			} else {
				mergeDashboardStats(stats, one)
			}
		}
		if stats == nil {
			// 受限成员没有任何授权机器人时返回全零空统计（不会读取其他机器人数据）。
			stats = &store.DashboardStats{Days: days, Daily: make([]store.StatsDaily, 0), Hourly: make([]store.StatsHourly, 0),
				Types: make([]store.StatsNameCount, 0), Sources: make([]store.StatsNameCount, 0), Bots: make([]store.StatsNameCount, 0),
				Heatmap: make([]store.StatsHeatCell, 0), Rules: make([]store.StatsRuleHit, 0)}
		}
	} else {
		var err error
		stats, err = s.store.LoadDashboardStats(days, botID, statsTimezone, now)
		if err != nil {
			slog.Error("聚合概览统计数据失败", "error", err)
			writeErr(w, http.StatusInternalServerError, "读取统计数据失败，请稍后重试")
			return
		}
	}
	// 磁盘文件数（含去重后的主文件与缩略图）和实际占用由媒体服务统计；
	// 数据库记录数与逻辑大小保留为媒体目录不可用时的回退值。
	if s.media != nil {
		if files, bytes, uerr := s.media.Usage(); uerr == nil {
			stats.MediaFiles = files
			stats.MediaBytes = bytes
		} else {
			slog.Warn("统计概览媒体磁盘占用失败", "error", uerr)
		}
	}
	writeJSON(w, http.StatusOK, stats)
}

// mergeNameCounts 将 src 的名称计数合并进 dst 并按数量降序排列，最多保留 limit 条。
//
// 参数：dst 与 src 为名称计数切片指针；limit 为保留条数。
// 返回值：无。
func mergeNameCounts(dst *[]store.StatsNameCount, src []store.StatsNameCount, limit int) {
	sum := make(map[string]int, len(*dst)+len(src))
	for _, it := range *dst {
		sum[it.Name] += it.Count
	}
	for _, it := range src {
		sum[it.Name] += it.Count
	}
	merged := make([]store.StatsNameCount, 0, len(sum))
	for name, count := range sum {
		merged = append(merged, store.StatsNameCount{Name: name, Count: count})
	}
	sort.Slice(merged, func(i, j int) bool {
		if merged[i].Count == merged[j].Count {
			return merged[i].Name < merged[j].Name
		}
		return merged[i].Count > merged[j].Count
	})
	if len(merged) > limit {
		merged = merged[:limit]
	}
	*dst = merged
}

// mergeDashboardStats 将多个机器人的统计数据合并到 dst（用于受限成员多机器人聚合）。
//
// 参数：dst 为累计结果；src 为单个机器人的统计。
// 返回值：无。
func mergeDashboardStats(dst, src *store.DashboardStats) {
	dst.RangeIn += src.RangeIn
	dst.RangeOut += src.RangeOut
	dst.TodayIn += src.TodayIn
	dst.TodayOut += src.TodayOut
	for i := range dst.Daily {
		for j := range src.Daily {
			if dst.Daily[i].Date == src.Daily[j].Date {
				dst.Daily[i].In += src.Daily[j].In
				dst.Daily[i].Out += src.Daily[j].Out
				break
			}
		}
	}
	for i := range dst.Hourly {
		if i < len(src.Hourly) {
			dst.Hourly[i].In += src.Hourly[i].In
			dst.Hourly[i].Out += src.Hourly[i].Out
		}
	}
	mergeNameCounts(&dst.Types, src.Types, 12)
	mergeNameCounts(&dst.Sources, src.Sources, 12)
	mergeNameCounts(&dst.Bots, src.Bots, 8)
	heat := map[int]int{}
	for _, c := range dst.Heatmap {
		heat[c.Weekday*24+c.Hour] += c.Count
	}
	for _, c := range src.Heatmap {
		heat[c.Weekday*24+c.Hour] += c.Count
	}
	mergedHeat := make([]store.StatsHeatCell, 0, len(heat))
	for key, count := range heat {
		mergedHeat = append(mergedHeat, store.StatsHeatCell{Weekday: key / 24, Hour: key % 24, Count: count})
	}
	dst.Heatmap = mergedHeat
	dst.Delivery.Success += src.Delivery.Success
	dst.Delivery.Failed += src.Delivery.Failed
	dst.Delivery.Pending += src.Delivery.Pending
	dst.Delivery.Total += src.Delivery.Total
	ruleMap := map[int64]store.StatsRuleHit{}
	for _, r := range append(append([]store.StatsRuleHit{}, dst.Rules...), src.Rules...) {
		item := ruleMap[r.ID]
		item.ID = r.ID
		item.Name = r.Name
		item.HitCount += r.HitCount
		ruleMap[r.ID] = item
	}
	mergedRules := make([]store.StatsRuleHit, 0, len(ruleMap))
	for _, r := range ruleMap {
		mergedRules = append(mergedRules, r)
	}
	sort.Slice(mergedRules, func(i, j int) bool {
		if mergedRules[i].HitCount == mergedRules[j].HitCount {
			return mergedRules[i].ID < mergedRules[j].ID
		}
		return mergedRules[i].HitCount > mergedRules[j].HitCount
	})
	if len(mergedRules) > 8 {
		mergedRules = mergedRules[:8]
	}
	dst.Rules = mergedRules
	dst.RuleTotal += src.RuleTotal
	dst.RuleEnabled += src.RuleEnabled
	if src.GeneratedAt > dst.GeneratedAt {
		dst.GeneratedAt = src.GeneratedAt
	}
}
