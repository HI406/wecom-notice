package httpapi

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"wecom-notice/internal/schedule"
	"wecom-notice/internal/store"
)

const (
	maxSchedulesTotal     = 500
	maxSchedulesPerBot    = 100
	maxScheduleRecipients = 1024
	schedulePreviewCount  = 5
)

// scheduleRequest 是新建/更新/预览定时计划的请求体（发送字段与发送页平铺一致）。
type scheduleRequest struct {
	BotID        int64  `json:"bot_id"`
	Name         string `json:"name"`
	Enabled      *bool  `json:"enabled"`
	ScheduleType string `json:"schedule_type"`
	RunAt        string `json:"run_at"`
	TimeOfDay    string `json:"time_of_day"`
	Weekdays     *[]int `json:"weekdays"`
	CronExpr     string `json:"cron_expr"`
	Timezone     string `json:"timezone"`
	MsgType      string `json:"msg_type"`
	Content      string `json:"content"`
	Title        string `json:"title"`
	Description  string `json:"description"`
	URL          string `json:"url"`
	BtnTxt       string `json:"btn_txt"`
	ToUser       string `json:"touser"`
	ToParty      string `json:"toparty"`
	ToTag        string `json:"totag"`
}

// parseOnceRunAt 解析一次性计划的执行时间：支持带时区的 RFC3339，或无时区的本地时间（按计划时区解释）。
//
// 参数：raw 为时间字符串；loc 为计划时区。
// 返回值：时间与解析错误。
func parseOnceRunAt(raw string, loc *time.Location) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, errors.New("一次性计划需要填写执行时间")
	}
	if parsed, err := time.Parse(time.RFC3339, raw); err == nil {
		return parsed, nil
	}
	for _, layout := range []string{"2006-01-02T15:04", "2006-01-02 15:04", "2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
		if parsed, err := time.ParseInLocation(layout, raw, loc); err == nil {
			return parsed, nil
		}
	}
	return time.Time{}, errors.New("一次性计划执行时间格式不正确，请使用 ISO 格式（例如 2026-12-20T15:30）")
}

// validateSchedulePayload 校验定时消息载荷（文本/Markdown/链接卡片及其长度限制）。
//
// 参数：p 为待校验的载荷（会被就地规范化）。
// 返回值：校验失败返回中文 error。
func validateSchedulePayload(p *store.SchedulePayload) error {
	p.MsgType = strings.ToLower(strings.TrimSpace(p.MsgType))
	if p.MsgType == "" {
		p.MsgType = "text"
	}
	p.ToUser = strings.TrimSpace(p.ToUser)
	p.ToParty = strings.TrimSpace(p.ToParty)
	p.ToTag = strings.TrimSpace(p.ToTag)
	for name, val := range map[string]string{"touser": p.ToUser, "toparty": p.ToParty, "totag": p.ToTag} {
		if utf8.RuneCountInString(val) > maxScheduleRecipients {
			return errors.New(name + " 接收对象过长（最多 1024 字符）")
		}
	}
	switch p.MsgType {
	case "text", "markdown":
		if strings.TrimSpace(p.Content) == "" {
			return errors.New("定时消息内容不能为空")
		}
		limit := 2048
		if p.MsgType == "markdown" {
			limit = 4096
		}
		if len([]byte(p.Content)) > limit {
			return errors.New("定时消息内容过长，超过企业微信长度限制（文本 2048 字节，Markdown 4096 字节）")
		}
		p.Title, p.Description, p.URL, p.BtnTxt = "", "", "", ""
	case "textcard":
		p.Title = strings.TrimSpace(p.Title)
		p.Description = strings.TrimSpace(p.Description)
		p.URL = strings.TrimSpace(p.URL)
		p.BtnTxt = strings.TrimSpace(p.BtnTxt)
		if p.Title == "" || p.URL == "" {
			return errors.New("链接卡片需要填写标题和跳转链接")
		}
		if !strings.HasPrefix(p.URL, "http://") && !strings.HasPrefix(p.URL, "https://") {
			return errors.New("链接卡片的跳转链接必须以 http:// 或 https:// 开头")
		}
		if utf8.RuneCountInString(p.Title) > 128 || utf8.RuneCountInString(p.Description) > 512 || len(p.URL) > 2048 {
			return errors.New("链接卡片内容过长（标题最多 128 字、描述最多 512 字、链接最多 2048 字符）")
		}
		if p.BtnTxt == "" {
			p.BtnTxt = "详情"
		}
		if utf8.RuneCountInString(p.BtnTxt) > 4 {
			p.BtnTxt = string([]rune(p.BtnTxt)[:4])
		}
		if len([]byte(p.Content)) > 2048 {
			return errors.New("链接卡片附加内容过长（最多 2048 字节）")
		}
	default:
		return errors.New("定时消息类型只能是文本、Markdown 或链接卡片")
	}
	return nil
}

// buildScheduledMessage 根据请求构建（或更新）定时计划并计算 next_run_at。
//
// 参数：req 为请求；now 为当前时间；existing 为编辑时的旧计划（新建传 nil）。
// 返回值：填充完成的计划；校验失败返回中文 error。
func buildScheduledMessage(req *scheduleRequest, now time.Time, existing *store.ScheduledMessage) (*store.ScheduledMessage, error) {
	if req == nil {
		return nil, errors.New("请求内容不能为空")
	}
	sm := &store.ScheduledMessage{Timezone: schedule.DefaultTimezone, Weekdays: []int{}}
	if existing != nil {
		cp := *existing
		sm = &cp
	}
	if req.BotID > 0 {
		sm.BotID = req.BotID
	}
	if existing == nil && sm.BotID <= 0 {
		return nil, errors.New("请选择要发送的机器人")
	}
	name := strings.TrimSpace(req.Name)
	if name != "" {
		sm.Name = name
	}
	if sm.Name == "" {
		sm.Name = "定时消息"
	}
	if utf8.RuneCountInString(sm.Name) > 60 {
		sm.Name = string([]rune(sm.Name)[:60])
	}
	if req.Enabled != nil {
		sm.Enabled = *req.Enabled
	} else if existing == nil {
		sm.Enabled = true
	}
	schedType := strings.ToLower(strings.TrimSpace(req.ScheduleType))
	if schedType != "" {
		sm.ScheduleType = schedType
	}
	tz := strings.TrimSpace(req.Timezone)
	if tz != "" {
		sm.Timezone = tz
	}
	loc, err := loadLocationForTimezone(sm.Timezone)
	if err != nil {
		return nil, err
	}
	sm.Timezone = loc.String()
	sm.RunAt, sm.TimeOfDay, sm.CronExpr = "", "", ""
	if req.Weekdays != nil {
		sm.Weekdays = schedule.NormalizeWeekdays(*req.Weekdays)
	} else if existing == nil {
		sm.Weekdays = []int{}
	}
	switch sm.ScheduleType {
	case "once":
		parsed, parseErr := parseOnceRunAt(req.RunAt, loc)
		if parseErr != nil {
			return nil, parseErr
		}
		sm.RunAt = parsed.UTC().Format(time.RFC3339)
		sm.Weekdays = []int{}
	case "daily":
		sm.TimeOfDay = strings.TrimSpace(req.TimeOfDay)
		sm.Weekdays = []int{}
	case "weekly":
		sm.TimeOfDay = strings.TrimSpace(req.TimeOfDay)
	case "cron":
		sm.CronExpr = strings.TrimSpace(req.CronExpr)
		sm.Weekdays = []int{}
	default:
		return nil, errors.New("调度类型只能是 once（一次性）、daily（每天）、weekly（每周）或 cron（Cron 表达式）")
	}
	sm.Payload = store.SchedulePayload{
		MsgType:     strings.ToLower(strings.TrimSpace(req.MsgType)),
		Content:     req.Content,
		Title:       req.Title,
		Description: req.Description,
		URL:         req.URL,
		BtnTxt:      req.BtnTxt,
		ToUser:      req.ToUser,
		ToParty:     req.ToParty,
		ToTag:       req.ToTag,
	}
	if err := validateSchedulePayload(&sm.Payload); err != nil {
		return nil, err
	}
	plan, planErr := planFromStore(sm)
	if planErr != nil {
		return nil, planErr
	}
	sm.NextRunAt = ""
	if sm.Enabled {
		next, ok := schedule.ComputeNext(plan, now)
		if !ok {
			if sm.ScheduleType == "once" {
				return nil, errors.New("一次性计划的执行时间必须晚于当前时间")
			}
			return nil, errors.New("无法根据当前配置计算下一次执行时间，请检查调度设置")
		}
		sm.NextRunAt = next.UTC().Format(time.RFC3339)
	}
	return sm, nil
}

// schedulePlanPreview 根据请求中的调度配置计算预览计划。
//
// 参数：req 为请求；now 为当前时间。
// 返回值：调度计划、时区与校验错误。
func schedulePlanPreview(req *scheduleRequest, now time.Time) (schedule.Plan, *time.Location, error) {
	tz := strings.TrimSpace(req.Timezone)
	if tz == "" {
		tz = schedule.DefaultTimezone
	}
	loc, err := loadLocationForTimezone(tz)
	if err != nil {
		return schedule.Plan{}, nil, err
	}
	schedType := strings.ToLower(strings.TrimSpace(req.ScheduleType))
	plan := schedule.Plan{
		Type:      schedType,
		TimeOfDay: strings.TrimSpace(req.TimeOfDay),
		CronExpr:  strings.TrimSpace(req.CronExpr),
		Location:  loc,
	}
	if req.Weekdays != nil {
		plan.Weekdays = schedule.NormalizeWeekdays(*req.Weekdays)
	}
	if schedType == "once" {
		parsed, parseErr := parseOnceRunAt(req.RunAt, loc)
		if parseErr != nil {
			return schedule.Plan{}, nil, parseErr
		}
		plan.RunAt = parsed
	}
	if err := schedule.Validate(plan); err != nil {
		return schedule.Plan{}, nil, err
	}
	return plan, loc, nil
}

// handleSchedulesList 返回定时计划列表（可按 bot_id 过滤），并附带最近 5 条运行记录。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleSchedulesList(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	var botID int64
	if raw := strings.TrimSpace(r.URL.Query().Get("bot_id")); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parsed < 0 {
			writeErr(w, http.StatusBadRequest, "bot_id 不合法")
			return
		}
		botID = parsed
	}
	list, err := s.store.ListScheduledMessages(botID)
	if err != nil {
		slog.Error("查询定时计划失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "查询定时计划失败")
		return
	}
	for i := range list {
		runs, runErr := s.store.ListScheduleRuns(list[i].ID, 5)
		if runErr == nil {
			list[i].RecentRuns = runs
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"schedules": list, "max_total": maxSchedulesTotal, "max_per_bot": maxSchedulesPerBot})
}

// handleScheduleGet 返回单条定时计划详情（含最近 20 条运行记录）。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleScheduleGet(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	id, err := strconv.ParseInt(strings.TrimSpace(r.PathValue("id")), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "计划编号不合法")
		return
	}
	sm, err := s.store.GetScheduledMessage(id)
	if err != nil {
		if errIsNoRows(err) {
			writeErr(w, http.StatusNotFound, "定时计划不存在")
			return
		}
		writeErr(w, http.StatusInternalServerError, "读取定时计划失败")
		return
	}
	runs, runErr := s.store.ListScheduleRuns(sm.ID, 20)
	if runErr == nil {
		sm.RecentRuns = runs
	}
	writeJSON(w, http.StatusOK, map[string]any{"schedule": sm})
}

// handleScheduleCreate 新建一条定时发送计划。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleScheduleCreate(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	var req scheduleRequest
	if !decodeJSON(w, r, &req, 256<<10) {
		return
	}
	bot, err := s.store.GetActiveBotByID(req.BotID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "机器人不存在或已删除")
		return
	}
	total, err := s.store.CountScheduledMessages()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "校验定时计划数量失败")
		return
	}
	if total >= maxSchedulesTotal {
		writeErr(w, http.StatusBadRequest, "系统内定时计划总数已达上限（500 条）")
		return
	}
	botCount, err := s.store.CountScheduledMessagesByBot(bot.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "校验定时计划数量失败")
		return
	}
	if botCount >= maxSchedulesPerBot {
		writeErr(w, http.StatusBadRequest, "每个机器人最多创建 100 条定时计划")
		return
	}
	sm, err := buildScheduledMessage(&req, s.schedulerNow(), nil)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	sm.CreatedBy = user.Username
	if _, err := s.store.CreateScheduledMessage(sm); err != nil {
		slog.Error("创建定时计划失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "保存定时计划失败")
		return
	}
	s.audit(user.Username, "schedule_created", "新建定时计划「"+sm.Name+"」（"+bot.Name+"）", clientIP(r))
	created, err := s.store.GetScheduledMessage(sm.ID)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "schedule": sm})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "schedule": created})
}

// handleScheduleUpdate 更新一条定时计划并重新计算下次执行时间。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleScheduleUpdate(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(strings.TrimSpace(r.PathValue("id")), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "计划编号不合法")
		return
	}
	existing, err := s.store.GetScheduledMessage(id)
	if err != nil {
		if errIsNoRows(err) {
			writeErr(w, http.StatusNotFound, "定时计划不存在")
			return
		}
		writeErr(w, http.StatusInternalServerError, "读取定时计划失败")
		return
	}
	var req scheduleRequest
	if !decodeJSON(w, r, &req, 256<<10) {
		return
	}
	if req.BotID <= 0 {
		req.BotID = existing.BotID
	}
	bot, err := s.store.GetActiveBotByID(req.BotID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "机器人不存在或已删除")
		return
	}
	if bot.ID != existing.BotID {
		botCount, countErr := s.store.CountScheduledMessagesByBot(bot.ID)
		if countErr != nil {
			writeErr(w, http.StatusInternalServerError, "校验定时计划数量失败")
			return
		}
		if botCount >= maxSchedulesPerBot {
			writeErr(w, http.StatusBadRequest, "每个机器人最多创建 100 条定时计划")
			return
		}
	}
	updated, err := buildScheduledMessage(&req, s.schedulerNow(), existing)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.UpdateScheduledMessage(updated); err != nil {
		slog.Error("更新定时计划失败", "error", err, "schedule_id", id)
		writeErr(w, http.StatusInternalServerError, "保存定时计划失败")
		return
	}
	s.audit(user.Username, "schedule_updated", "修改定时计划「"+updated.Name+"」（"+bot.Name+"）", clientIP(r))
	if fresh, getErr := s.store.GetScheduledMessage(id); getErr == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "schedule": fresh})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "schedule": updated})
}

// handleScheduleDelete 删除一条定时计划。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleScheduleDelete(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(strings.TrimSpace(r.PathValue("id")), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "计划编号不合法")
		return
	}
	sm, err := s.store.GetScheduledMessage(id)
	if err != nil {
		if errIsNoRows(err) {
			writeErr(w, http.StatusNotFound, "定时计划不存在")
			return
		}
		writeErr(w, http.StatusInternalServerError, "读取定时计划失败")
		return
	}
	if err := s.store.DeleteScheduledMessage(id); err != nil {
		slog.Error("删除定时计划失败", "error", err, "schedule_id", id)
		writeErr(w, http.StatusInternalServerError, "删除定时计划失败")
		return
	}
	s.audit(user.Username, "schedule_deleted", "删除定时计划「"+sm.Name+"」", clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleSchedulePreview 预览接下来 5 次执行时间（不保存计划）。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleSchedulePreview(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	var req scheduleRequest
	if !decodeJSON(w, r, &req, 64<<10) {
		return
	}
	plan, loc, err := schedulePlanPreview(&req, s.schedulerNow())
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	times := schedule.Preview(plan, s.schedulerNow(), schedulePreviewCount)
	preview := make([]map[string]string, 0, len(times))
	for _, t := range times {
		local := t.In(loc)
		preview = append(preview, map[string]string{
			"utc":         t.UTC().Format(time.RFC3339),
			"local":       local.Format("2006-01-02 15:04:05"),
			"local_short": local.Format("2006-01-02 15:04"),
			"weekday":     "周" + []string{"日", "一", "二", "三", "四", "五", "六"}[int(local.Weekday())],
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "timezone": loc.String(), "times": preview})
}

// handleScheduleRunNow 立即运行一次定时计划（异步，不改变下次计划时间）。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleScheduleRunNow(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(strings.TrimSpace(r.PathValue("id")), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "计划编号不合法")
		return
	}
	sm, err := s.store.GetScheduledMessage(id)
	if err != nil {
		if errIsNoRows(err) {
			writeErr(w, http.StatusNotFound, "定时计划不存在")
			return
		}
		writeErr(w, http.StatusInternalServerError, "读取定时计划失败")
		return
	}
	s.runScheduleManually(sm)
	s.audit(user.Username, "schedule_run_manual", "手动立即运行定时计划「"+sm.Name+"」", clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "已开始执行，请稍后刷新查看运行记录"})
}
