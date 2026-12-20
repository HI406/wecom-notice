package httpapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"wecom-notice/internal/schedule"
	"wecom-notice/internal/store"
)

// schedulerScanInterval 是调度器扫描到期计划的间隔。
const schedulerScanInterval = 20 * time.Second

// onceMissedThreshold 是一次性计划允许的补发延迟上限（超过则标记 missed 不补发）。
const onceMissedThreshold = 10 * time.Minute

// StartScheduler 启动定时发送调度器（独立 goroutine，启动后立即扫描一次，之后每 20 秒扫描一次）。
//
// 参数：无。
// 返回值：无（重复调用安全）。
func (s *Server) StartScheduler() {
	s.schedOnce.Do(func() {
		s.schedMu.Lock()
		s.schedStopCh = make(chan struct{})
		s.schedulerRunning = true
		s.schedMu.Unlock()
		go s.schedulerLoop()
	})
}

// StopScheduler 停止定时发送调度器（重复调用安全）。
//
// 参数：无。
// 返回值：无。
func (s *Server) StopScheduler() {
	s.schedStopOnce.Do(func() {
		s.schedMu.Lock()
		ch := s.schedStopCh
		s.schedulerRunning = false
		s.schedMu.Unlock()
		if ch != nil {
			close(ch)
		}
	})
}

// schedulerNow 返回当前时间（优先使用可注入的时钟，便于测试）。
//
// 参数：无。
// 返回值：当前时间。
func (s *Server) schedulerNow() time.Time {
	if s.schedNow != nil {
		return s.schedNow()
	}
	return time.Now()
}

// schedulerLoop 是调度器主循环。
//
// 参数：无。
// 返回值：无（收到停止信号后退出）。
func (s *Server) schedulerLoop() {
	slog.Info("定时发送调度器已启动", "scan_interval", schedulerScanInterval.String())
	s.runSchedulerOnce(s.schedulerNow())
	ticker := time.NewTicker(schedulerScanInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.schedStopCh:
			slog.Info("定时发送调度器已停止")
			return
		case <-ticker.C:
			s.runSchedulerOnce(s.schedulerNow())
			s.maybeCleanupExpiredMedia(s.schedulerNow())
			s.maybeCleanupRetention(s.schedulerNow())
		}
	}
}

// loadLocationForTimezone 加载计划时区；空值默认 Asia/Shanghai。
//
// 参数：tz 为 IANA 时区名。
// 返回值：时区对象；无效时返回中文 error。
func loadLocationForTimezone(tz string) (*time.Location, error) {
	tz = strings.TrimSpace(tz)
	if tz == "" {
		tz = schedule.DefaultTimezone
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return nil, fmt.Errorf("时区 %q 无效，请使用 IANA 时区名（例如 Asia/Shanghai）", tz)
	}
	return loc, nil
}

// planFromStore 将存储中的定时计划转换为 schedule.Plan 并校验。
//
// 参数：sm 为定时计划。
// 返回值：调度配置；无效时返回中文 error。
func planFromStore(sm *store.ScheduledMessage) (schedule.Plan, error) {
	loc, err := loadLocationForTimezone(sm.Timezone)
	if err != nil {
		return schedule.Plan{}, err
	}
	plan := schedule.Plan{
		Type:      sm.ScheduleType,
		TimeOfDay: sm.TimeOfDay,
		Weekdays:  sm.Weekdays,
		CronExpr:  sm.CronExpr,
		Location:  loc,
	}
	if sm.ScheduleType == "once" {
		runAt, parseErr := time.Parse(time.RFC3339, sm.RunAt)
		if parseErr != nil {
			return schedule.Plan{}, errors.New("一次性计划执行时间格式不正确")
		}
		plan.RunAt = runAt
	}
	if err := schedule.Validate(plan); err != nil {
		return schedule.Plan{}, err
	}
	return plan, nil
}

// runSchedulerOnce 扫描并执行一次到期计划（可被测试直接调用）。
//
// 参数：now 为当前时间（注入时钟）。
// 返回值：本次实际触发执行的计划数量。
func (s *Server) runSchedulerOnce(now time.Time) int {
	nowUTC := now.UTC().Format(time.RFC3339)
	due, err := s.store.DueScheduledMessages(nowUTC, 50)
	if err != nil {
		slog.Error("扫描到期定时计划失败", "error", err)
		return 0
	}
	executed := 0
	for i := range due {
		if s.processDueSchedule(&due[i], now, nowUTC) {
			executed++
		}
	}
	if len(due) > 0 {
		if trimErr := s.store.TrimScheduleRuns(1000); trimErr != nil {
			slog.Warn("清理定时运行记录失败", "error", trimErr)
		}
	}
	return executed
}

// processDueSchedule 处理单条到期计划：抢占、错过补偿、执行并回写状态。
//
// 参数：sm 为到期计划；now 为当前时间；nowUTC 为当前 UTC RFC3339 字符串。
// 返回值：是否实际执行了发送。
func (s *Server) processDueSchedule(sm *store.ScheduledMessage, now time.Time, nowUTC string) bool {
	expectedNext := sm.NextRunAt
	dueTime, parseErr := time.Parse(time.RFC3339, expectedNext)

	// 一次性计划错过超过 10 分钟：标记 missed，不自动补发。
	if sm.ScheduleType == "once" && parseErr == nil && now.Sub(dueTime) > onceMissedThreshold {
		claimed, err := s.store.ClaimScheduledMessage(sm.ID, expectedNext, "", false, nowUTC, nowUTC)
		if err != nil || !claimed {
			return false
		}
		const errMsg = "计划错过超过 10 分钟，未自动补发"
		run := &store.ScheduleRun{
			ScheduleID: sm.ID, ScheduledFor: expectedNext, TriggerType: "schedule",
			Status: "missed", Error: errMsg, StartedAt: nowUTC, FinishedAt: nowUTC,
		}
		if _, rerr := s.store.CreateScheduleRun(run); rerr != nil {
			slog.Error("创建错过运行记录失败", "error", rerr, "schedule_id", sm.ID)
		}
		if ferr := s.store.FinishScheduledMessage(sm.ID, "missed", errMsg, nowUTC); ferr != nil {
			slog.Error("更新错过计划状态失败", "error", ferr, "schedule_id", sm.ID)
		}
		slog.Warn("一次性定时计划已错过，标记为 missed", "schedule_id", sm.ID, "scheduled_for", expectedNext)
		return false
	}

	plan, planErr := planFromStore(sm)
	newNext := ""
	newEnabled := false
	if planErr == nil && sm.ScheduleType != "once" {
		if next, ok := schedule.ComputeNext(plan, now); ok {
			newNext = next.UTC().Format(time.RFC3339)
			newEnabled = true
		}
	}
	if planErr != nil || (sm.ScheduleType != "once" && newNext == "") {
		errMsg := "无法计算下一次执行时间，请检查调度配置"
		if planErr != nil {
			errMsg = "调度配置无效: " + planErr.Error()
		}
		claimed, err := s.store.ClaimScheduledMessage(sm.ID, expectedNext, "", false, nowUTC, nowUTC)
		if err != nil || !claimed {
			return false
		}
		run := &store.ScheduleRun{
			ScheduleID: sm.ID, ScheduledFor: expectedNext, TriggerType: "schedule",
			Status: "failed", Error: errMsg, StartedAt: nowUTC, FinishedAt: nowUTC,
		}
		if _, rerr := s.store.CreateScheduleRun(run); rerr != nil {
			slog.Error("创建失败运行记录失败", "error", rerr, "schedule_id", sm.ID)
		}
		if ferr := s.store.FinishScheduledMessage(sm.ID, "failed", errMsg, nowUTC); ferr != nil {
			slog.Error("更新计划失败状态失败", "error", ferr, "schedule_id", sm.ID)
		}
		slog.Error("定时计划配置无效，已停用", "schedule_id", sm.ID, "error", errMsg)
		return false
	}

	claimed, claimErr := s.store.ClaimScheduledMessage(sm.ID, expectedNext, newNext, newEnabled, nowUTC, nowUTC)
	if claimErr != nil {
		slog.Error("抢占定时计划失败", "error", claimErr, "schedule_id", sm.ID)
		return false
	}
	if !claimed {
		return false
	}
	run := &store.ScheduleRun{
		ScheduleID: sm.ID, ScheduledFor: expectedNext, TriggerType: "schedule",
		Status: "running", StartedAt: nowUTC,
	}
	runID, runErr := s.store.CreateScheduleRun(run)
	if runErr != nil {
		slog.Error("创建定时运行记录失败", "error", runErr, "schedule_id", sm.ID)
		errMsg := "创建运行记录失败"
		_ = s.store.FinishScheduledMessage(sm.ID, "failed", errMsg, s.schedulerNow().UTC().Format(time.RFC3339))
		return false
	}
	_, execErr := s.executeScheduleRun(sm, runID, expectedNext, "schedule")
	finalStatus := "success"
	errMsg := ""
	if execErr != nil {
		finalStatus = "failed"
		errMsg = execErr.Error()
	}
	if sm.ScheduleType == "once" && execErr == nil {
		finalStatus = "done"
	}
	if err := s.store.FinishScheduledMessage(sm.ID, finalStatus, errMsg, s.schedulerNow().UTC().Format(time.RFC3339)); err != nil {
		slog.Error("更新定时计划结果失败", "error", err, "schedule_id", sm.ID)
	}
	return true
}

// executeScheduleRun 执行一次定时投递并回写运行记录（复用 deliverOutgoing，包含验证码预处理与消息落库）。
//
// 参数：sm 为定时计划；runID 为运行记录 ID；scheduledFor 为计划触发时间（手动运行为当前时间）；
// trigger 为触发方式（schedule / manual）。
// 返回值：关联消息 ID 与执行错误。
func (s *Server) executeScheduleRun(sm *store.ScheduledMessage, runID int64, scheduledFor, trigger string) (int64, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	finishAt := func() string { return s.schedulerNow().UTC().Format(time.RFC3339) }
	bot, err := s.store.GetActiveBotByID(sm.BotID)
	if err != nil {
		errMsg := "计划所属机器人不存在或已停用"
		if ferr := s.store.FinishScheduleRun(runID, "failed", 0, errMsg, finishAt()); ferr != nil {
			slog.Error("更新定时运行记录失败", "error", ferr, "run_id", runID)
		}
		return 0, errors.New(errMsg)
	}
	out := s.deliverOutgoing(ctx, bot, outgoingOptions{
		MsgType:     sm.Payload.MsgType,
		Content:     sm.Payload.Content,
		Title:       sm.Payload.Title,
		Description: sm.Payload.Description,
		URL:         sm.Payload.URL,
		BtnTxt:      sm.Payload.BtnTxt,
		ToUser:      sm.Payload.ToUser,
		ToParty:     sm.Payload.ToParty,
		ToTag:       sm.Payload.ToTag,
		Extra: map[string]any{
			"schedule_id":      sm.ID,
			"run_id":           runID,
			"scheduled_for":    scheduledFor,
			"schedule_trigger": trigger,
		},
	}, sourceMeta{Source: "schedule", Label: "定时计划「" + sm.Name + "」"})
	if out.ErrCode != 0 {
		if ferr := s.store.FinishScheduleRun(runID, "failed", out.MessageID, out.ErrMsg, finishAt()); ferr != nil {
			slog.Error("更新定时运行记录失败", "error", ferr, "run_id", runID)
		}
		slog.Warn("定时计划发送失败", "schedule_id", sm.ID, "run_id", runID, "error", out.ErrMsg)
		return out.MessageID, errors.New(out.ErrMsg)
	}
	if ferr := s.store.FinishScheduleRun(runID, "success", out.MessageID, "", finishAt()); ferr != nil {
		slog.Error("更新定时运行记录失败", "error", ferr, "run_id", runID)
	}
	slog.Info("定时计划发送成功", "schedule_id", sm.ID, "run_id", runID, "message_id", out.MessageID)
	return out.MessageID, nil
}

// runScheduleManually 立即运行一次定时计划（异步，不改变 next_run_at 与计划状态）。
//
// 参数：sm 为定时计划。
// 返回值：无。
func (s *Server) runScheduleManually(sm *store.ScheduledMessage) {
	nowUTC := s.schedulerNow().UTC().Format(time.RFC3339)
	run := &store.ScheduleRun{
		ScheduleID: sm.ID, ScheduledFor: nowUTC, TriggerType: "manual", Status: "running", StartedAt: nowUTC,
	}
	runID, err := s.store.CreateScheduleRun(run)
	if err != nil {
		slog.Error("创建手动运行记录失败", "error", err, "schedule_id", sm.ID)
		return
	}
	go func() {
		_, _ = s.executeScheduleRun(sm, runID, nowUTC, "manual")
	}()
}
