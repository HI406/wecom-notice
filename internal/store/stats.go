package store

import (
	"fmt"
	"time"
)

// StatsDaily 是按天聚合的收发消息数（日期为本地时区 YYYY-MM-DD）。
type StatsDaily struct {
	Date string `json:"date"`
	In   int    `json:"in"`
	Out  int    `json:"out"`
}

// StatsNameCount 是通用名称-数量统计项（消息类型、来源、机器人分布等）。
type StatsNameCount struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// StatsHourly 是今日 24 小时分时消息数。
type StatsHourly struct {
	Hour int `json:"hour"`
	In   int `json:"in"`
	Out  int `json:"out"`
}

// StatsHeatCell 是「星期 × 小时」二维活跃度单元格（Weekday：0=周日 … 6=周六）。
type StatsHeatCell struct {
	Weekday int `json:"weekday"`
	Hour    int `json:"hour"`
	Count   int `json:"count"`
}

// StatsRuleHit 是关键词规则命中次数排行项。
type StatsRuleHit struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	HitCount int    `json:"hit_count"`
}

// StatsDelivery 是区间内 webhook 投递状态汇总。
type StatsDelivery struct {
	Success int `json:"success"`
	Failed  int `json:"failed"`
	Pending int `json:"pending"`
	Total   int `json:"total"`
}

// DashboardStats 是概览数据大屏所需的全部聚合数据。
type DashboardStats struct {
	Days         int              `json:"days"`
	StartDate    string           `json:"start_date"`
	EndDate      string           `json:"end_date"`
	GeneratedAt  string           `json:"generated_at"`
	RangeIn      int              `json:"range_in"`
	RangeOut     int              `json:"range_out"`
	TodayIn      int              `json:"today_in"`
	TodayOut     int              `json:"today_out"`
	Daily        []StatsDaily     `json:"daily"`
	Hourly       []StatsHourly    `json:"hourly"`
	Types        []StatsNameCount `json:"types"`
	Sources      []StatsNameCount `json:"sources"`
	Bots         []StatsNameCount `json:"bots"`
	Heatmap      []StatsHeatCell  `json:"heatmap"`
	Delivery     StatsDelivery    `json:"delivery"`
	Rules        []StatsRuleHit   `json:"rules"`
	RuleTotal    int              `json:"rule_total"`
	RuleEnabled  int              `json:"rule_enabled"`
	MediaFiles   int              `json:"media_files"`
	MediaBytes   int64            `json:"media_bytes"`
	MediaRecords int              `json:"media_records"`
}

// LoadDashboardStats 聚合概览数据大屏所需的统计数据（按天趋势、分时、类型/来源/机器人分布、投递状态、热力图、规则命中）。
//
// 参数：days 为统计天数（1–90，默认 14）；botID 为 0 表示全部机器人；
// loc 为统计使用的本地时区（nil 时使用 Asia/Shanghai +8）；now 为当前时间。
// 返回值：聚合结果与查询错误。
func (s *Store) LoadDashboardStats(days int, botID int64, loc *time.Location, now time.Time) (*DashboardStats, error) {
	if days <= 0 {
		days = 14
	}
	if days > 90 {
		days = 90
	}
	if loc == nil {
		loc = time.FixedZone("Asia/Shanghai", 8*3600)
	}
	if now.IsZero() {
		now = time.Now()
	}
	localNow := now.In(loc)
	todayStartLocal := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, loc)
	startLocal := todayStartLocal.AddDate(0, 0, -(days - 1))
	startUTC := startLocal.UTC().Format(time.RFC3339)
	todayStartUTC := todayStartLocal.UTC().Format(time.RFC3339)
	tomorrowStartUTC := todayStartLocal.AddDate(0, 0, 1).UTC().Format(time.RFC3339)
	_, offsetSec := localNow.Zone()
	modifier := fmt.Sprintf("%+d seconds", offsetSec)

	stats := &DashboardStats{
		Days:        days,
		StartDate:   startLocal.Format("2006-01-02"),
		EndDate:     todayStartLocal.Format("2006-01-02"),
		GeneratedAt: now.UTC().Format(time.RFC3339),
		Daily:       make([]StatsDaily, 0, days),
		Hourly:      make([]StatsHourly, 24),
		Types:       make([]StatsNameCount, 0),
		Sources:     make([]StatsNameCount, 0),
		Bots:        make([]StatsNameCount, 0),
		Heatmap:     make([]StatsHeatCell, 0),
		Rules:       make([]StatsRuleHit, 0),
	}
	for i := 0; i < days; i++ {
		stats.Daily = append(stats.Daily, StatsDaily{Date: startLocal.AddDate(0, 0, i).Format("2006-01-02")})
	}
	for i := 0; i < 24; i++ {
		stats.Hourly[i] = StatsHourly{Hour: i}
	}
	dayIndex := make(map[string]int, days)
	for i := range stats.Daily {
		dayIndex[stats.Daily[i].Date] = i
	}

	// 1) 每日收发趋势。
	{
		q := `SELECT strftime('%Y-%m-%d', created_at, ?) AS d, direction, COUNT(*) FROM messages WHERE created_at >= ?`
		args := []any{modifier, startUTC}
		if botID > 0 {
			q += ` AND bot_id = ?`
			args = append(args, botID)
		}
		q += ` GROUP BY d, direction`
		rows, err := s.db.Query(q, args...)
		if err != nil {
			return nil, fmt.Errorf("统计每日消息趋势失败: %w", err)
		}
		for rows.Next() {
			var day, direction string
			var count int
			if err := rows.Scan(&day, &direction, &count); err != nil {
				rows.Close()
				return nil, err
			}
			if idx, ok := dayIndex[day]; ok {
				if direction == "in" {
					stats.Daily[idx].In = count
					stats.RangeIn += count
				} else if direction == "out" {
					stats.Daily[idx].Out = count
					stats.RangeOut += count
				}
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}

	// 2) 今日 24 小时分布。
	{
		q := `SELECT CAST(strftime('%H', created_at, ?) AS INTEGER) AS h, direction, COUNT(*) FROM messages
			WHERE created_at >= ? AND created_at < ?`
		args := []any{modifier, todayStartUTC, tomorrowStartUTC}
		if botID > 0 {
			q += ` AND bot_id = ?`
			args = append(args, botID)
		}
		q += ` GROUP BY h, direction`
		rows, err := s.db.Query(q, args...)
		if err != nil {
			return nil, fmt.Errorf("统计分时消息分布失败: %w", err)
		}
		for rows.Next() {
			var hour, count int
			var direction string
			if err := rows.Scan(&hour, &direction, &count); err != nil {
				rows.Close()
				return nil, err
			}
			if hour >= 0 && hour < 24 {
				if direction == "in" {
					stats.Hourly[hour].In = count
					stats.TodayIn += count
				} else if direction == "out" {
					stats.Hourly[hour].Out = count
					stats.TodayOut += count
				}
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}

	// 3) 消息类型分布。
	if err := s.queryNameCounts(&stats.Types, `SELECT msg_type, COUNT(*) FROM messages WHERE created_at >= ?`,
		` AND bot_id = ?`, botID, startUTC, 12); err != nil {
		return nil, fmt.Errorf("统计消息类型分布失败: %w", err)
	}

	// 4) 消息来源分布。
	if err := s.queryNameCounts(&stats.Sources, `SELECT source, COUNT(*) FROM messages WHERE created_at >= ?`,
		` AND bot_id = ?`, botID, startUTC, 12); err != nil {
		return nil, fmt.Errorf("统计消息来源分布失败: %w", err)
	}

	// 5) 机器人消息分布（多机器人时展示）。
	{
		q := `SELECT COALESCE(b.name, '未知机器人'), COUNT(*) FROM messages m LEFT JOIN bots b ON b.id = m.bot_id WHERE m.created_at >= ?`
		args := []any{startUTC}
		if botID > 0 {
			q += ` AND m.bot_id = ?`
			args = append(args, botID)
		}
		q += ` GROUP BY m.bot_id ORDER BY COUNT(*) DESC LIMIT 8`
		rows, err := s.db.Query(q, args...)
		if err != nil {
			return nil, fmt.Errorf("统计机器人分布失败: %w", err)
		}
		for rows.Next() {
			var item StatsNameCount
			if err := rows.Scan(&item.Name, &item.Count); err != nil {
				rows.Close()
				return nil, err
			}
			stats.Bots = append(stats.Bots, item)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}

	// 6) webhook 投递状态汇总。
	{
		q := `SELECT d.status, COUNT(*) FROM webhook_deliveries d`
		args := []any{}
		if botID > 0 {
			q += ` JOIN messages m ON m.id = d.message_id`
		}
		q += ` WHERE d.created_at >= ?`
		args = append(args, startUTC)
		if botID > 0 {
			q += ` AND m.bot_id = ?`
			args = append(args, botID)
		}
		q += ` GROUP BY d.status`
		rows, err := s.db.Query(q, args...)
		if err != nil {
			return nil, fmt.Errorf("统计投递状态失败: %w", err)
		}
		for rows.Next() {
			var status string
			var count int
			if err := rows.Scan(&status, &count); err != nil {
				rows.Close()
				return nil, err
			}
			stats.Delivery.Total += count
			switch status {
			case "success", "sent", "ok":
				stats.Delivery.Success += count
			case "failed":
				stats.Delivery.Failed += count
			default:
				stats.Delivery.Pending += count
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}

	// 7) 关键词规则总数、启用数与命中排行。
	{
		q := `SELECT COUNT(*), COALESCE(SUM(CASE WHEN enabled=1 THEN 1 ELSE 0 END), 0) FROM keyword_rules WHERE 1=1`
		args := []any{}
		if botID > 0 {
			q += ` AND bot_id = ?`
			args = append(args, botID)
		}
		if err := s.db.QueryRow(q, args...).Scan(&stats.RuleTotal, &stats.RuleEnabled); err != nil {
			return nil, fmt.Errorf("统计关键词规则失败: %w", err)
		}
		q = `SELECT id, name, hit_count FROM keyword_rules WHERE hit_count > 0`
		args = []any{}
		if botID > 0 {
			q += ` AND bot_id = ?`
			args = append(args, botID)
		}
		q += ` ORDER BY hit_count DESC, id ASC LIMIT 8`
		rows, err := s.db.Query(q, args...)
		if err != nil {
			return nil, fmt.Errorf("查询规则命中排行失败: %w", err)
		}
		for rows.Next() {
			var item StatsRuleHit
			if err := rows.Scan(&item.ID, &item.Name, &item.HitCount); err != nil {
				rows.Close()
				return nil, err
			}
			stats.Rules = append(stats.Rules, item)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}

	// 8) 星期 × 小时活跃度热力图。
	{
		q := `SELECT CAST(strftime('%w', created_at, ?) AS INTEGER) AS wd,
			CAST(strftime('%H', created_at, ?) AS INTEGER) AS h, COUNT(*)
			FROM messages WHERE created_at >= ?`
		args := []any{modifier, modifier, startUTC}
		if botID > 0 {
			q += ` AND bot_id = ?`
			args = append(args, botID)
		}
		q += ` GROUP BY wd, h`
		rows, err := s.db.Query(q, args...)
		if err != nil {
			return nil, fmt.Errorf("统计活跃度热力图失败: %w", err)
		}
		for rows.Next() {
			var cell StatsHeatCell
			if err := rows.Scan(&cell.Weekday, &cell.Hour, &cell.Count); err != nil {
				rows.Close()
				return nil, err
			}
			if cell.Weekday >= 0 && cell.Weekday < 7 && cell.Hour >= 0 && cell.Hour < 24 {
				stats.Heatmap = append(stats.Heatmap, cell)
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}

	// 9) 媒体存储概况。
	mediaCount, mediaBytes, _, _, merr := s.MediaStorageSummary()
	if merr == nil {
		stats.MediaRecords = mediaCount
		stats.MediaBytes = mediaBytes
	}

	return stats, nil
}

// queryNameCounts 执行「名称, COUNT(*)」分组查询并填充结果（最多 limit 条）。
//
// 参数：out 为输出切片指针；baseQuery 为包含 WHERE created_at >= ? 的基础 SQL；
// botClause 为机器人过滤片段（可为空）；botID 为机器人 ID；startUTC 为区间起点；
// limit 为最大条数（<=0 时不限制）。
// 返回值：查询或扫描错误。
func (s *Store) queryNameCounts(out *[]StatsNameCount, baseQuery, botClause string, botID int64, startUTC string, limit int) error {
	q := baseQuery
	args := []any{startUTC}
	if botID > 0 && botClause != "" {
		q += botClause
		args = append(args, botID)
	}
	q += ` GROUP BY 1 ORDER BY COUNT(*) DESC LIMIT ?`
	if limit <= 0 {
		limit = 12
	}
	args = append(args, limit)
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var item StatsNameCount
		if err := rows.Scan(&item.Name, &item.Count); err != nil {
			return err
		}
		*out = append(*out, item)
	}
	return rows.Err()
}
