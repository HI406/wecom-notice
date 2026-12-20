package schedule

import (
	"testing"
	"time"
)

// TestParseCronAndNext 覆盖 Cron 解析、步长/列表/范围与跨月/闰年边界。
func TestParseCronAndNext(t *testing.T) {
	loc := time.FixedZone("Asia/Shanghai", 8*3600)
	base := time.Date(2026, 12, 20, 10, 30, 15, 0, loc) // 周日

	// 每小时 0 分：下一次应为 11:00。
	spec, err := ParseCron("0 * * * *")
	if err != nil {
		t.Fatalf("解析 Cron 失败: %v", err)
	}
	next := spec.Next(base)
	want := time.Date(2026, 12, 20, 11, 0, 0, 0, loc)
	if !next.Equal(want) {
		t.Fatalf("下次执行应为 %v，实际 %v", want, next)
	}
	// 工作日每天 8:30（周一到周五）：2026-12-20 是周日，下一次应为周一 2026-12-21 08:30。
	spec, err = ParseCron("30 8 * * 1-5")
	if err != nil {
		t.Fatalf("解析工作日 Cron 失败: %v", err)
	}
	next = spec.Next(base)
	want = time.Date(2026, 12, 21, 8, 30, 0, 0, loc)
	if !next.Equal(want) {
		t.Fatalf("工作日下次执行应为 %v，实际 %v", want, next)
	}
	// 步长：每 15 分钟。
	spec, err = ParseCron("*/15 * * * *")
	if err != nil {
		t.Fatalf("解析步长 Cron 失败: %v", err)
	}
	next = spec.Next(time.Date(2026, 12, 20, 10, 46, 0, 0, loc))
	want = time.Date(2026, 12, 20, 11, 0, 0, 0, loc)
	if !next.Equal(want) {
		t.Fatalf("步长下次执行应为 %v，实际 %v", want, next)
	}
	// 列表与范围：分 5,35；时 9-10。
	spec, err = ParseCron("5,35 9-10 * * *")
	if err != nil {
		t.Fatalf("解析列表范围 Cron 失败: %v", err)
	}
	next = spec.Next(time.Date(2026, 12, 20, 9, 36, 0, 0, loc))
	want = time.Date(2026, 12, 20, 10, 5, 0, 0, loc)
	if !next.Equal(want) {
		t.Fatalf("列表范围下次执行应为 %v，实际 %v", want, next)
	}
	// 跨月：每月 1 日 0:00。
	spec, err = ParseCron("0 0 1 * *")
	if err != nil {
		t.Fatalf("解析每月 Cron 失败: %v", err)
	}
	next = spec.Next(time.Date(2026, 12, 20, 10, 0, 0, 0, loc))
	want = time.Date(2027, 1, 1, 0, 0, 0, 0, loc)
	if !next.Equal(want) {
		t.Fatalf("跨月下次执行应为 %v，实际 %v", want, next)
	}
	// 闰年 2 月 29 日。
	spec, err = ParseCron("0 12 29 2 *")
	if err != nil {
		t.Fatalf("解析闰年 Cron 失败: %v", err)
	}
	next = spec.Next(time.Date(2026, 12, 20, 10, 0, 0, 0, loc))
	want = time.Date(2028, 2, 29, 12, 0, 0, 0, loc)
	if !next.Equal(want) {
		t.Fatalf("闰年下次执行应为 %v，实际 %v", want, next)
	}
	// 星期日 7 与 0 等价。
	spec, err = ParseCron("0 9 * * 7")
	if err != nil {
		t.Fatalf("解析周日 Cron 失败: %v", err)
	}
	next = spec.Next(time.Date(2026, 12, 21, 9, 0, 0, 0, loc)) // 周一
	want = time.Date(2026, 12, 27, 9, 0, 0, 0, loc)            // 下周日
	if !next.Equal(want) {
		t.Fatalf("周日下次执行应为 %v，实际 %v", want, next)
	}
	// 非法 Cron 应拒绝。
	for _, bad := range []string{"", "* * * *", "60 * * * *", "* 24 * * *", "*/0 * * * *", "a * * * *", "1-5-7 * * * *"} {
		if _, err := ParseCron(bad); err == nil {
			t.Fatalf("非法 Cron %q 应解析失败", bad)
		}
	}
}

// TestComputeNextAndPreview 覆盖 once/daily/weekly/cron 的下次时间与预览。
func TestComputeNextAndPreview(t *testing.T) {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		loc = time.FixedZone("Asia/Shanghai", 8*3600)
	}
	now := time.Date(2026, 12, 20, 10, 30, 0, 0, loc)
	// once：必须晚于当前时间。
	past := time.Date(2026, 12, 20, 10, 0, 0, 0, loc)
	if _, ok := ComputeNext(Plan{Type: "once", RunAt: past, Location: loc}, now); ok {
		t.Fatal("过去时间的一次性计划不应有下一次")
	}
	future := time.Date(2026, 12, 20, 12, 0, 0, 0, loc)
	next, ok := ComputeNext(Plan{Type: "once", RunAt: future, Location: loc}, now)
	if !ok || !next.Equal(future) {
		t.Fatalf("一次性计划下次时间不正确: ok=%v next=%v", ok, next)
	}
	// daily：当天已过则顺延到明天。
	next, ok = ComputeNext(Plan{Type: "daily", TimeOfDay: "08:00", Location: loc}, now)
	if !ok || next.In(loc).Day() != 21 || next.In(loc).Hour() != 8 {
		t.Fatalf("每天计划下次时间不正确: %v", next.In(loc))
	}
	// weekly：周一/周三/周日 09:00，当前周日 10:30 → 周一 09:00。
	next, ok = ComputeNext(Plan{Type: "weekly", TimeOfDay: "09:00", Weekdays: []int{1, 3, 7}, Location: loc}, now)
	if !ok || next.In(loc).Weekday() != time.Monday || next.In(loc).Day() != 21 || next.In(loc).Hour() != 9 {
		t.Fatalf("每周计划下次时间不正确: %v", next.In(loc))
	}
	// weekly：当天尚未到时间 → 当天触发。
	next, ok = ComputeNext(Plan{Type: "weekly", TimeOfDay: "11:00", Weekdays: []int{7}, Location: loc}, now)
	if !ok || next.In(loc).Day() != 20 || next.In(loc).Hour() != 11 {
		t.Fatalf("每周计划当天触发时间不正确: %v", next.In(loc))
	}
	// cron 预览 5 个递增时间。
	times := Preview(Plan{Type: "cron", CronExpr: "0 8 * * *", Location: loc}, now, 5)
	if len(times) != 5 {
		t.Fatalf("预览应返回 5 个时间，实际 %d", len(times))
	}
	for i := 1; i < len(times); i++ {
		if !times[i].After(times[i-1]) {
			t.Fatalf("预览时间应递增: %v", times)
		}
	}
	// 校验。
	if err := Validate(Plan{Type: "weekly", TimeOfDay: "08:00", Weekdays: []int{1, 1}}); err == nil {
		t.Fatal("重复星期应校验失败")
	}
	if err := Validate(Plan{Type: "weekly", TimeOfDay: "08:00"}); err == nil {
		t.Fatal("未选星期应校验失败")
	}
	if err := Validate(Plan{Type: "daily", TimeOfDay: "25:00"}); err == nil {
		t.Fatal("非法时间应校验失败")
	}
	if err := Validate(Plan{Type: "cron", CronExpr: "bad"}); err == nil {
		t.Fatal("非法 Cron 应校验失败")
	}
}
