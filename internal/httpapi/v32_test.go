package httpapi

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"wecom-notice/internal/store"
)

// TestV32Schedules 覆盖定时计划预览、创建校验、CRUD、调度器执行（一次性/错过/周期）与手动运行。
func TestV32Schedules(t *testing.T) {
	e := newTestEnv(t, true)
	e.setupAdmin("admin", "AdminPass!2026")
	e.configureBot()
	bot, err := e.st.GetDefaultBot()
	if err != nil {
		t.Fatalf("读取默认机器人失败: %v", err)
	}
	shanghai := time.FixedZone("Asia/Shanghai", 8*3600)
	fixedNow := time.Date(2026, 12, 20, 10, 0, 0, 0, shanghai)
	e.api.schedNow = func() time.Time { return fixedNow }

	// 预览：每天 08:30。
	resp, data := e.do("POST", "/api/admin/schedules/preview", map[string]any{
		"schedule_type": "daily", "time_of_day": "08:30", "timezone": "Asia/Shanghai",
	}, true, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("预览每天计划失败: %d %s", resp.StatusCode, string(data))
	}
	preview := decodeMap(t, data)
	times := preview["times"].([]any)
	if len(times) != 5 || !strings.Contains(times[0].(map[string]any)["local"].(string), "08:30:00") {
		t.Fatalf("每天计划预览不正确: %+v", preview)
	}
	// 预览：每周一/周三 09:00。
	resp, data = e.do("POST", "/api/admin/schedules/preview", map[string]any{
		"schedule_type": "weekly", "time_of_day": "09:00", "weekdays": []int{1, 3}, "timezone": "Asia/Shanghai",
	}, true, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("预览每周计划失败: %d %s", resp.StatusCode, string(data))
	}
	firstWeekly := decodeMap(t, data)["times"].([]any)[0].(map[string]any)
	if firstWeekly["weekday"] != "周一" || !strings.Contains(firstWeekly["local"].(string), "2026-12-21 09:00:00") {
		t.Fatalf("每周计划预览不正确: %+v", firstWeekly)
	}
	// 预览：非法 Cron / 无效时区。
	resp, _ = e.do("POST", "/api/admin/schedules/preview", map[string]any{"schedule_type": "cron", "cron_expr": "bad"}, true, nil)
	if resp.StatusCode != 400 {
		t.Fatalf("非法 Cron 预览应 400，实际 %d", resp.StatusCode)
	}
	resp, _ = e.do("POST", "/api/admin/schedules/preview", map[string]any{"schedule_type": "daily", "time_of_day": "08:00", "timezone": "Mars/Phobos"}, true, nil)
	if resp.StatusCode != 400 {
		t.Fatalf("无效时区预览应 400，实际 %d", resp.StatusCode)
	}

	// 创建校验：无效类型、超长文本、过去时间、无效时区。
	badPayloads := []map[string]any{
		{"bot_id": bot.ID, "schedule_type": "daily", "time_of_day": "08:00", "msg_type": "voice", "content": "x"},
		{"bot_id": bot.ID, "schedule_type": "daily", "time_of_day": "08:00", "msg_type": "text", "content": strings.Repeat("a", 2049)},
		{"bot_id": bot.ID, "schedule_type": "once", "run_at": "2026-12-20T09:00", "msg_type": "text", "content": "x"},
		{"bot_id": bot.ID, "schedule_type": "daily", "time_of_day": "08:00", "timezone": "Bad/Zone", "msg_type": "text", "content": "x"},
		{"bot_id": bot.ID, "schedule_type": "weekly", "time_of_day": "08:00", "weekdays": []int{}, "msg_type": "text", "content": "x"},
	}
	for i, payload := range badPayloads {
		resp, data := e.do("POST", "/api/admin/schedules", payload, true, nil)
		if resp.StatusCode != 400 {
			t.Fatalf("第 %d 个非法计划应 400，实际 %d %s", i+1, resp.StatusCode, string(data))
		}
	}

	createSchedule := func(payload map[string]any) map[string]any {
		t.Helper()
		resp, data := e.do("POST", "/api/admin/schedules", payload, true, nil)
		if resp.StatusCode != 200 {
			t.Fatalf("创建定时计划失败: %d %s", resp.StatusCode, string(data))
		}
		return decodeMap(t, data)["schedule"].(map[string]any)
	}
	scheduleID := func(sm map[string]any) int64 { return int64(sm["id"].(float64)) }

	// 每天 08:30：当前 10:00 已过，下次应为 2026-12-21 00:30 UTC。
	daily := createSchedule(map[string]any{
		"bot_id": bot.ID, "name": "每日提醒", "schedule_type": "daily", "time_of_day": "08:30",
		"timezone": "Asia/Shanghai", "msg_type": "text", "content": "早上好 {{date}}",
	})
	dailyID := scheduleID(daily)
	if daily["next_run_at"] != "2026-12-21T00:30:00Z" || daily["enabled"] != true {
		t.Fatalf("每天计划下次执行时间不正确: %+v", daily)
	}
	// 列表。
	resp, data = e.do("GET", "/api/admin/schedules", nil, false, nil)
	if resp.StatusCode != 200 || len(decodeMap(t, data)["schedules"].([]any)) != 1 {
		t.Fatalf("定时计划列表不正确: %d %s", resp.StatusCode, string(data))
	}
	// 更新：停用后 next_run_at 清空；改名生效。
	resp, data = e.do("PUT", fmt.Sprintf("/api/admin/schedules/%d", dailyID), map[string]any{
		"name": "每日提醒（已停用）", "schedule_type": "daily", "time_of_day": "08:30",
		"timezone": "Asia/Shanghai", "msg_type": "text", "content": "早上好", "enabled": false,
	}, true, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("更新定时计划失败: %d %s", resp.StatusCode, string(data))
	}
	updated := decodeMap(t, data)["schedule"].(map[string]any)
	updatedNext, _ := updated["next_run_at"].(string)
	if updated["enabled"] != false || updatedNext != "" || updated["name"] != "每日提醒（已停用）" {
		t.Fatalf("停用后的计划状态不正确: %+v", updated)
	}
	// 重新启用并改回 08:30（后面用于周期调度验证）。
	resp, data = e.do("PUT", fmt.Sprintf("/api/admin/schedules/%d", dailyID), map[string]any{
		"name": "每日提醒", "schedule_type": "daily", "time_of_day": "13:30", "timezone": "Asia/Shanghai",
		"msg_type": "text", "content": "每日十三点半提醒", "enabled": true,
	}, true, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("重新启用计划失败: %d %s", resp.StatusCode, string(data))
	}
	updated = decodeMap(t, data)["schedule"].(map[string]any)
	if updated["next_run_at"] != "2026-12-20T05:30:00Z" {
		t.Fatalf("每天 13:30 下次执行应为 05:30Z，实际 %v", updated["next_run_at"])
	}

	// 一次性计划（12:00 执行），内容含验证码用于验证调度发送同样走验证码预处理。
	once := createSchedule(map[string]any{
		"bot_id": bot.ID, "name": "一次性验证码", "schedule_type": "once", "run_at": "2026-12-20T12:00",
		"timezone": "Asia/Shanghai", "msg_type": "markdown", "content": "您的验证码是 445566，请查收",
	})
	onceID := scheduleID(once)
	if once["next_run_at"] != "2026-12-20T04:00:00Z" {
		t.Fatalf("一次性计划下次执行时间不正确: %+v", once)
	}
	// 错过的一次性计划：11:00 执行，稍后把当前时间推进到 12:30。
	missed := createSchedule(map[string]any{
		"bot_id": bot.ID, "name": "已错过计划", "schedule_type": "once", "run_at": "2026-12-20T11:00",
		"timezone": "Asia/Shanghai", "msg_type": "text", "content": "不应被补发",
	})
	missedID := scheduleID(missed)

	// 1) 当前时间 12:00:30：一次性计划触发；diff > 10min 的 11:00 计划标记 missed。
	runNow := time.Date(2026, 12, 20, 12, 0, 30, 0, shanghai)
	e.api.schedNow = func() time.Time { return runNow }
	if executed := e.api.runSchedulerOnce(runNow); executed != 1 {
		t.Fatalf("本次应只执行 1 条一次性计划，实际 %d", executed)
	}
	payload := v31SendPayload(e)
	if payload["msgtype"] != "text" {
		t.Fatalf("定时发送的验证码消息应强制 text: %+v", payload)
	}
	if textBody, _ := payload["text"].(map[string]any); textBody == nil || textBody["content"] != "445566\n\n\n您的验证码是 445566，请查收" {
		t.Fatalf("定时发送验证码重排不正确: %+v", payload)
	}
	onceAfter, err := e.st.GetScheduledMessage(onceID)
	if err != nil || onceAfter.Enabled || onceAfter.NextRunAt != "" || onceAfter.LastStatus != "done" {
		t.Fatalf("一次性计划执行后应停用并置为 done: %+v err=%v", onceAfter, err)
	}
	onceRuns, _ := e.st.ListScheduleRuns(onceID, 5)
	if len(onceRuns) != 1 || onceRuns[0].Status != "success" || onceRuns[0].TriggerType != "schedule" || onceRuns[0].MessageID == 0 {
		t.Fatalf("一次性计划运行记录不正确: %+v", onceRuns)
	}
	missedAfter, err := e.st.GetScheduledMessage(missedID)
	if err != nil || missedAfter.Enabled || missedAfter.LastStatus != "missed" || missedAfter.NextRunAt != "" {
		t.Fatalf("错过的一次性计划应标记 missed 并停用: %+v err=%v", missedAfter, err)
	}
	missedRuns, _ := e.st.ListScheduleRuns(missedID, 5)
	if len(missedRuns) != 1 || missedRuns[0].Status != "missed" {
		t.Fatalf("错过的计划运行记录不正确: %+v", missedRuns)
	}
	// 定时发送的消息应带 schedule_id / run_id 且来源为 schedule。
	outList, _, err := e.st.ListMessages(store.MessageFilter{Page: 1, Size: 20, Direction: "out", BotID: bot.ID, Source: "schedule"})
	if err != nil || len(outList) != 1 || !strings.Contains(outList[0].Extra, `"schedule_id"`) || !strings.Contains(outList[0].Extra, `"run_id"`) {
		t.Fatalf("定时消息未正确记录来源与附加信息: %+v err=%v", outList, err)
	}

	// 2) 推进到 13:30:05（周期计划执行时间）：周期计划执行并更新 next_run_at 为次日。
	periodRun := time.Date(2026, 12, 20, 13, 30, 5, 0, shanghai)
	e.api.schedNow = func() time.Time { return periodRun }
	if executed := e.api.runSchedulerOnce(periodRun); executed != 1 {
		t.Fatalf("周期计划应执行 1 条，实际 %d", executed)
	}
	periodAfter, err := e.st.GetScheduledMessage(dailyID)
	if err != nil || !periodAfter.Enabled || periodAfter.LastStatus != "success" || periodAfter.NextRunAt != "2026-12-21T05:30:00Z" {
		t.Fatalf("周期计划执行后状态不正确: %+v err=%v", periodAfter, err)
	}
	// 同一时间再次扫描不应重复执行。
	if executed := e.api.runSchedulerOnce(periodRun); executed != 0 {
		t.Fatalf("周期计划不应重复执行，实际 %d", executed)
	}

	// 3) 手动立即运行：异步执行，不改变下次计划时间；运行记录 trigger_type=manual。
	manualBefore, _ := e.st.GetScheduledMessage(dailyID)
	resp, data = e.do("POST", fmt.Sprintf("/api/admin/schedules/%d/run", dailyID), nil, true, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("手动运行失败: %d %s", resp.StatusCode, string(data))
	}
	waitFor(t, 3*time.Second, "手动运行记录完成", func() bool {
		runs, err := e.st.ListScheduleRuns(dailyID, 10)
		if err != nil {
			return false
		}
		for _, r := range runs {
			if r.TriggerType == "manual" && r.Status == "success" {
				return true
			}
		}
		return false
	})
	manualAfter, _ := e.st.GetScheduledMessage(dailyID)
	if manualAfter.NextRunAt != manualBefore.NextRunAt || !manualAfter.Enabled {
		t.Fatalf("手动运行不应改变下次计划时间: before=%s after=%s", manualBefore.NextRunAt, manualAfter.NextRunAt)
	}

	// 4) 删除计划。
	resp, _ = e.do("DELETE", fmt.Sprintf("/api/admin/schedules/%d", dailyID), nil, true, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("删除计划失败: %d", resp.StatusCode)
	}
	resp, _ = e.do("GET", fmt.Sprintf("/api/admin/schedules/%d", dailyID), nil, false, nil)
	if resp.StatusCode != 404 {
		t.Fatalf("删除后查询应 404，实际 %d", resp.StatusCode)
	}
}

// TestV32MessageFiltersDetailAndExport 覆盖消息筛选、详情线程与 CSV/JSON 导出。
func TestV32MessageFiltersDetailAndExport(t *testing.T) {
	e := newTestEnv(t, true)
	e.setupAdmin("admin", "AdminPass!2026")
	_, sendKey := e.configureBot()
	bot, _ := e.st.GetDefaultBot()
	// 造几条出站消息和一条入站消息 + 自动回复。
	auth := map[string]string{"Authorization": "Bearer " + sendKey}
	for _, body := range []map[string]any{
		{"msg_type": "text", "msg": "普通文本消息"},
		{"msg_type": "markdown", "msg": "**Markdown 消息**"},
	} {
		resp, data := e.do("POST", "/api/v1/send", body, false, auth)
		if resp.StatusCode != 200 || decodeMap(t, data)["errcode"].(float64) != 0 {
			t.Fatalf("发送测试消息失败: %d %s", resp.StatusCode, string(data))
		}
	}
	resp, data := e.do("POST", fmt.Sprintf("/api/admin/bots/%d/keywords", bot.ID), map[string]any{
		"match_type": "contains", "keywords": []string{"查询"}, "reply_type": "text", "reply_content": "查询结果", "cooldown_sec": 0,
	}, true, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("创建规则失败: %d %s", resp.StatusCode, string(data))
	}
	v31Simulate(t, e, "alice", "我要查询订单", "")
	waitFor(t, 3*time.Second, "自动回复生成", func() bool {
		m := v31FindReply(t, e, bot.ID, "alice", "查询结果")
		return m != nil && m.Status == "sent"
	})

	// 按类型筛选。
	resp, data = e.do("GET", "/api/admin/messages?direction=out&type=markdown", nil, false, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("按类型筛选失败: %d %s", resp.StatusCode, string(data))
	}
	filtered := decodeMap(t, data)
	mdList := filtered["messages"].([]any)
	if len(mdList) != 1 || mdList[0].(map[string]any)["msg_type"] != "markdown" || int(filtered["total"].(float64)) != 1 {
		t.Fatalf("按 markdown 类型筛选结果不正确: %+v", filtered)
	}
	// 按来源筛选：keyword。
	resp, data = e.do("GET", "/api/admin/messages?source=keyword", nil, false, nil)
	if resp.StatusCode != 200 || int(decodeMap(t, data)["total"].(float64)) != 1 {
		t.Fatalf("按来源 keyword 筛选结果不正确: %d %s", resp.StatusCode, string(data))
	}
	// 按关键字搜索入站消息。
	resp, data = e.do("GET", "/api/admin/messages?q="+"查询订单", nil, false, nil)
	if resp.StatusCode != 200 || int(decodeMap(t, data)["total"].(float64)) != 1 {
		t.Fatalf("按关键字搜索消息不正确: %d %s", resp.StatusCode, string(data))
	}
	// 消息详情：入站消息带 keyword_reply；回复消息带 reply_to_message。
	inbound, err := e.st.LastInboundMessageForBot(bot.ID)
	if err != nil {
		t.Fatalf("读取入站消息失败: %v", err)
	}
	resp, data = e.do("GET", fmt.Sprintf("/api/admin/messages/%d", inbound.ID), nil, false, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("读取入站消息详情失败: %d %s", resp.StatusCode, string(data))
	}
	detail := decodeMap(t, data)
	kr, _ := detail["keyword_reply"].(map[string]any)
	if kr == nil || kr["content"] != "查询结果" {
		t.Fatalf("入站消息详情应包含 keyword_reply: %+v", detail)
	}
	replyID := int64(kr["id"].(float64))
	resp, data = e.do("GET", fmt.Sprintf("/api/admin/messages/%d", replyID), nil, false, nil)
	detail = decodeMap(t, data)
	parent, _ := detail["reply_to_message"].(map[string]any)
	if parent == nil || int64(parent["id"].(float64)) != inbound.ID {
		t.Fatalf("回复消息详情应包含 reply_to_message: %+v", detail)
	}

	// CSV 导出。
	resp, data = e.do("GET", "/api/admin/messages/export?format=csv&direction=out", nil, false, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("CSV 导出失败: %d %s", resp.StatusCode, string(data))
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/csv") {
		t.Fatalf("CSV Content-Type 不正确: %s", ct)
	}
	csvText := string(data)
	if !strings.HasPrefix(csvText, "\ufeff") || !strings.Contains(csvText, "ID,时间(UTC),机器人") || !strings.Contains(csvText, "**Markdown 消息**") {
		t.Fatalf("CSV 导出内容不正确: %q", csvText[:minInt(len(csvText), 300)])
	}
	// JSON 导出。
	resp, data = e.do("GET", "/api/admin/messages/export?format=json&source=api", nil, false, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("JSON 导出失败: %d %s", resp.StatusCode, string(data))
	}
	var exported struct {
		Count    int `json:"count"`
		Messages []struct {
			MsgType string `json:"msg_type"`
			Source  string `json:"source"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(data, &exported); err != nil {
		t.Fatalf("解析 JSON 导出失败: %v", err)
	}
	if exported.Count != 2 || len(exported.Messages) != 2 || exported.Messages[0].Source != "api" {
		t.Fatalf("JSON 导出内容不正确: %+v", exported)
	}
}

// minInt 返回两个整数中的较小值。
func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
