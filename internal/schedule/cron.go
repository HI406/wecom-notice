// Package schedule 实现定时发送所需的 Cron 解析与下次执行时间计算（纯计算，不依赖数据库）。
package schedule

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// DefaultTimezone 是未指定时区时使用的默认时区。
const DefaultTimezone = "Asia/Shanghai"

// defaultLocation 是默认东八区时区（在缺少时区数据库时也能正常工作）。
var defaultLocation = time.FixedZone(DefaultTimezone, 8*3600)

// Spec 表示解析后的标准 5 段 Cron 表达式（分 时 日 月 周）。
type Spec struct {
	Minute        [60]bool
	Hour          [24]bool
	DayOfMonth    [32]bool // 1..31
	Month         [13]bool // 1..12
	DayOfWeek     [7]bool  // 0=周日 .. 6=周六
	domRestricted bool
	dowRestricted bool
}

// Plan 描述一条定时计划的调度配置。
type Plan struct {
	Type      string         // once / daily / weekly / cron
	RunAt     time.Time      // once：执行时间
	TimeOfDay string         // daily/weekly：HH:MM
	Weekdays  []int          // weekly：1=周一 .. 7=周日
	CronExpr  string         // cron：5 段表达式
	Location  *time.Location // 时区；nil 时使用 Asia/Shanghai
}

// loadLocation 返回计划使用的时区；为空或加载失败时回退到默认东八区。
//
// 参数：loc 为时区对象（可为 nil）。
// 返回值：有效的时区对象。
func loadLocation(loc *time.Location) *time.Location {
	if loc == nil {
		return defaultLocation
	}
	return loc
}

// ParseHHMM 将 HH:MM 解析为一天中的分钟数。
//
// 参数：raw 为时间字符串。
// 返回值：分钟数与是否合法。
func ParseHHMM(raw string) (int, bool) {
	raw = strings.TrimSpace(raw)
	parsed, err := time.Parse("15:04", raw)
	if err != nil {
		return 0, false
	}
	return parsed.Hour()*60 + parsed.Minute(), true
}

// ParseCron 解析标准 5 段 Cron 表达式（分 时 日 月 周），支持 *、数字、列表 ,、范围 - 与步长 /。
//
// 参数：expr 为 Cron 表达式。
// 返回值：解析后的 Spec；语法或范围错误返回中文 error。
func ParseCron(expr string) (*Spec, error) {
	fields := strings.Fields(strings.TrimSpace(expr))
	if len(fields) != 5 {
		return nil, errors.New("Cron 表达式需要 5 段（分 时 日 月 周），例如 0 8 * * 1-5")
	}
	spec := &Spec{}
	parseField := func(field, name string, min, max int, set func(int), allowSeven bool) (bool, error) {
		hasStar := false
		for _, item := range strings.Split(field, ",") {
			item = strings.TrimSpace(item)
			if item == "" {
				return false, fmt.Errorf("%s字段存在空项", name)
			}
			step := 1
			base := item
			if strings.Contains(item, "/") {
				parts := strings.Split(item, "/")
				if len(parts) != 2 {
					return false, fmt.Errorf("%s字段步长格式不正确: %s", name, item)
				}
				base = parts[0]
				parsedStep, err := strconv.Atoi(parts[1])
				if err != nil || parsedStep <= 0 {
					return false, fmt.Errorf("%s字段步长必须为正整数: %s", name, item)
				}
				step = parsedStep
			}
			start, end := min, max
			switch {
			case base == "*":
				hasStar = true
			case strings.Contains(base, "-"):
				parts := strings.Split(base, "-")
				if len(parts) != 2 {
					return false, fmt.Errorf("%s字段范围格式不正确: %s", name, base)
				}
				s, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
				e, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
				if err1 != nil || err2 != nil {
					return false, fmt.Errorf("%s字段包含非数字: %s", name, base)
				}
				if s < min || e > max || s > e {
					return false, fmt.Errorf("%s字段范围超出允许值（%d-%d）: %s", name, min, max, base)
				}
				start, end = s, e
			default:
				v, err := strconv.Atoi(base)
				if err != nil {
					return false, fmt.Errorf("%s字段包含非数字: %s", name, base)
				}
				if v < min || v > max {
					return false, fmt.Errorf("%s字段取值超出允许值（%d-%d）: %s", name, min, max, base)
				}
				start, end = v, v
				// 单值带步长（如 5/15）表示从该值到最大值按步长递增。
				if strings.Contains(item, "/") {
					end = max
				}
			}
			for v := start; v <= end; v += step {
				target := v
				if allowSeven && target == 7 {
					target = 0
				}
				set(target)
			}
		}
		return hasStar, nil
	}
	// 分钟
	if _, err := parseField(fields[0], "分钟", 0, 59, func(v int) { spec.Minute[v] = true }, false); err != nil {
		return nil, err
	}
	// 小时
	if _, err := parseField(fields[1], "小时", 0, 23, func(v int) { spec.Hour[v] = true }, false); err != nil {
		return nil, err
	}
	// 日期
	domStar, err := parseField(fields[2], "日期", 1, 31, func(v int) { spec.DayOfMonth[v] = true }, false)
	if err != nil {
		return nil, err
	}
	spec.domRestricted = !domStar
	// 月份
	if _, err := parseField(fields[3], "月份", 1, 12, func(v int) { spec.Month[v] = true }, false); err != nil {
		return nil, err
	}
	// 星期（0 与 7 均表示周日）
	dowStar, err := parseField(fields[4], "星期", 0, 7, func(v int) { spec.DayOfWeek[v] = true }, true)
	if err != nil {
		return nil, err
	}
	spec.dowRestricted = !dowStar
	return spec, nil
}

// dayMatches 判断某一天是否满足日期与星期约束（两者都受限时按标准 Cron 取“或”）。
//
// 参数：d 为日期。
// 返回值：匹配返回 true。
func (s *Spec) dayMatches(d time.Time) bool {
	domMatch := s.DayOfMonth[d.Day()]
	dowMatch := s.DayOfWeek[int(d.Weekday())]
	if s.domRestricted && s.dowRestricted {
		return domMatch || dowMatch
	}
	return domMatch && dowMatch
}

// Next 返回严格晚于 after 的下一次触发时间（东八区/计划时区由调用方传入 after 的 Location 决定）。
//
// 参数：after 为基准时间。
// 返回值：下一次触发时间；8 年内无匹配返回零值。
func (s *Spec) Next(after time.Time) time.Time {
	loc := after.Location()
	if loc == nil {
		loc = defaultLocation
	}
	// 从下一分钟整点开始查找（严格晚于 after）。
	start := after.Truncate(time.Minute).Add(time.Minute)
	day := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, loc)
	for offset := 0; offset < 366*8; offset++ {
		if s.Month[int(day.Month())] && s.dayMatches(day) {
			for h := 0; h < 24; h++ {
				if !s.Hour[h] {
					continue
				}
				for m := 0; m < 60; m++ {
					if !s.Minute[m] {
						continue
					}
					candidate := time.Date(day.Year(), day.Month(), day.Day(), h, m, 0, 0, loc)
					if !candidate.Before(start) {
						return candidate
					}
				}
			}
		}
		day = day.AddDate(0, 0, 1)
	}
	return time.Time{}
}

// Validate 校验计划配置是否合法。
//
// 参数：p 为计划配置。
// 返回值：不合法时返回中文 error。
func Validate(p Plan) error {
	switch p.Type {
	case "once":
		if p.RunAt.IsZero() {
			return errors.New("一次性计划需要指定执行时间")
		}
		return nil
	case "daily":
		if _, ok := ParseHHMM(p.TimeOfDay); !ok {
			return errors.New("每天计划的时间格式应为 HH:MM（例如 08:30）")
		}
		return nil
	case "weekly":
		if _, ok := ParseHHMM(p.TimeOfDay); !ok {
			return errors.New("每周计划的时间格式应为 HH:MM（例如 08:30）")
		}
		if len(p.Weekdays) == 0 {
			return errors.New("每周计划至少需要选择一个星期几")
		}
		seen := make(map[int]bool)
		for _, d := range p.Weekdays {
			if d < 1 || d > 7 {
				return errors.New("星期取值需要在 1（周一）到 7（周日）之间")
			}
			if seen[d] {
				return errors.New("星期不能重复选择")
			}
			seen[d] = true
		}
		return nil
	case "cron":
		_, err := ParseCron(p.CronExpr)
		return err
	default:
		return errors.New("调度类型只能是 once、daily、weekly 或 cron")
	}
}

// ComputeNext 计算严格晚于 after 的下一次执行时间。
//
// 参数：p 为计划配置；after 为基准时间。
// 返回值：下一次执行时间（UTC）与是否存在下一次。
func ComputeNext(p Plan, after time.Time) (time.Time, bool) {
	loc := loadLocation(p.Location)
	switch p.Type {
	case "once":
		if p.RunAt.IsZero() || !p.RunAt.After(after) {
			return time.Time{}, false
		}
		return p.RunAt.UTC(), true
	case "daily":
		minuteOfDay, ok := ParseHHMM(p.TimeOfDay)
		if !ok {
			return time.Time{}, false
		}
		localAfter := after.In(loc)
		candidate := time.Date(localAfter.Year(), localAfter.Month(), localAfter.Day(), minuteOfDay/60, minuteOfDay%60, 0, 0, loc)
		if !candidate.After(localAfter) {
			candidate = candidate.AddDate(0, 0, 1)
		}
		return candidate.UTC(), true
	case "weekly":
		minuteOfDay, ok := ParseHHMM(p.TimeOfDay)
		if !ok || len(p.Weekdays) == 0 {
			return time.Time{}, false
		}
		allowed := make(map[int]bool, len(p.Weekdays))
		for _, d := range p.Weekdays {
			allowed[d] = true
		}
		localAfter := after.In(loc)
		baseDay := time.Date(localAfter.Year(), localAfter.Month(), localAfter.Day(), 0, 0, 0, 0, loc)
		for offset := 0; offset < 8; offset++ {
			day := baseDay.AddDate(0, 0, offset)
			isoWeekday := int(day.Weekday())
			if isoWeekday == 0 {
				isoWeekday = 7
			}
			if !allowed[isoWeekday] {
				continue
			}
			candidate := time.Date(day.Year(), day.Month(), day.Day(), minuteOfDay/60, minuteOfDay%60, 0, 0, loc)
			if candidate.After(localAfter) {
				return candidate.UTC(), true
			}
		}
		return time.Time{}, false
	case "cron":
		spec, err := ParseCron(p.CronExpr)
		if err != nil {
			return time.Time{}, false
		}
		next := spec.Next(after.In(loc))
		if next.IsZero() {
			return time.Time{}, false
		}
		return next.UTC(), true
	default:
		return time.Time{}, false
	}
}

// Preview 计算从 after 开始的接下来 count 次执行时间（UTC 时间列表）。
//
// 参数：p 为计划配置；after 为基准时间；count 为数量（1～10）。
// 返回值：执行时间列表（可能少于 count，例如一次性计划）。
func Preview(p Plan, after time.Time, count int) []time.Time {
	if count <= 0 || count > 10 {
		count = 5
	}
	out := make([]time.Time, 0, count)
	cursor := after
	for i := 0; i < count; i++ {
		next, ok := ComputeNext(p, cursor)
		if !ok {
			break
		}
		out = append(out, next)
		cursor = next
	}
	return out
}

// NormalizeWeekdays 去重并升序排列星期列表（1..7）。
//
// 参数：days 为原始星期列表。
// 返回值：规范化后的列表。
func NormalizeWeekdays(days []int) []int {
	if len(days) == 0 {
		return []int{}
	}
	seen := make(map[int]bool, len(days))
	out := make([]int, 0, len(days))
	for _, d := range days {
		if d >= 1 && d <= 7 && !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	sort.Ints(out)
	return out
}
