package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
)

// SchedulePayload 是定时发送的消息载荷（与发送页字段一致，保存为 JSON）。
type SchedulePayload struct {
	MsgType     string `json:"msg_type"`
	Content     string `json:"content,omitempty"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	URL         string `json:"url,omitempty"`
	BtnTxt      string `json:"btn_txt,omitempty"`
	ToUser      string `json:"touser,omitempty"`
	ToParty     string `json:"toparty,omitempty"`
	ToTag       string `json:"totag,omitempty"`
}

// ScheduledMessage 表示一条定时发送计划（附带机器人名称/路由与最近运行记录）。
type ScheduledMessage struct {
	ID           int64           `json:"id"`
	BotID        int64           `json:"bot_id"`
	BotName      string          `json:"bot_name,omitempty"`
	BotRoute     string          `json:"bot_route,omitempty"`
	Name         string          `json:"name"`
	Enabled      bool            `json:"enabled"`
	ScheduleType string          `json:"schedule_type"` // once / daily / weekly / cron
	RunAt        string          `json:"run_at,omitempty"`
	TimeOfDay    string          `json:"time_of_day,omitempty"`
	Weekdays     []int           `json:"weekdays"`
	CronExpr     string          `json:"cron_expr,omitempty"`
	Timezone     string          `json:"timezone"`
	Payload      SchedulePayload `json:"payload"`
	PayloadJSON  string          `json:"-"`
	NextRunAt    string          `json:"next_run_at,omitempty"`
	LastRunAt    string          `json:"last_run_at,omitempty"`
	LastStatus   string          `json:"last_status,omitempty"`
	LastError    string          `json:"last_error,omitempty"`
	CreatedBy    string          `json:"created_by,omitempty"`
	CreatedAt    string          `json:"created_at"`
	UpdatedAt    string          `json:"updated_at"`
	RecentRuns   []ScheduleRun   `json:"recent_runs,omitempty"`
}

// ScheduleRun 表示一次定时计划执行记录（定时触发或手动立即运行）。
type ScheduleRun struct {
	ID           int64  `json:"id"`
	ScheduleID   int64  `json:"schedule_id"`
	ScheduledFor string `json:"scheduled_for,omitempty"`
	TriggerType  string `json:"trigger_type"` // schedule / manual
	Status       string `json:"status"`       // running / success / failed / missed
	MessageID    int64  `json:"message_id,omitempty"`
	Error        string `json:"error,omitempty"`
	StartedAt    string `json:"started_at"`
	FinishedAt   string `json:"finished_at,omitempty"`
}

// scheduledColumns 是查询定时计划时的列顺序。
const scheduledColumns = `sm.id, sm.bot_id, COALESCE(b.name, ''), COALESCE(b.route_suffix, ''),
	sm.name, sm.enabled, sm.schedule_type, sm.run_at, sm.time_of_day, sm.weekdays_json, sm.cron_expr,
	sm.timezone, sm.payload_json, sm.next_run_at, sm.last_run_at, sm.last_status, sm.last_error,
	sm.created_by, sm.created_at, sm.updated_at`

// scanScheduledMessage 将一行查询结果扫描为定时计划并解析 JSON 字段。
//
// 参数：row 为 *sql.Row 或 *sql.Rows。
// 返回值：定时计划与扫描/解析错误。
func scanScheduledMessage(row rowScanner) (*ScheduledMessage, error) {
	sm := &ScheduledMessage{}
	var enabled int
	var weekdaysJSON string
	err := row.Scan(&sm.ID, &sm.BotID, &sm.BotName, &sm.BotRoute, &sm.Name, &enabled, &sm.ScheduleType,
		&sm.RunAt, &sm.TimeOfDay, &weekdaysJSON, &sm.CronExpr, &sm.Timezone, &sm.PayloadJSON,
		&sm.NextRunAt, &sm.LastRunAt, &sm.LastStatus, &sm.LastError, &sm.CreatedBy, &sm.CreatedAt, &sm.UpdatedAt)
	if err != nil {
		return nil, err
	}
	sm.Enabled = enabled != 0
	sm.Weekdays = make([]int, 0)
	if strings.TrimSpace(weekdaysJSON) != "" {
		_ = json.Unmarshal([]byte(weekdaysJSON), &sm.Weekdays)
	}
	if strings.TrimSpace(sm.PayloadJSON) != "" {
		_ = json.Unmarshal([]byte(sm.PayloadJSON), &sm.Payload)
	}
	return sm, nil
}

// marshalScheduledFields 将计划的载荷与星期列表序列化为 JSON 字符串。
//
// 参数：sm 为定时计划。
// 返回值：payloadJSON、weekdaysJSON 与序列化错误。
func marshalScheduledFields(sm *ScheduledMessage) (string, string, error) {
	if sm.Weekdays == nil {
		sm.Weekdays = []int{}
	}
	payloadRaw, err := json.Marshal(sm.Payload)
	if err != nil {
		return "", "", fmt.Errorf("序列化定时消息内容失败: %w", err)
	}
	weekdaysRaw, err := json.Marshal(sm.Weekdays)
	if err != nil {
		return "", "", fmt.Errorf("序列化星期配置失败: %w", err)
	}
	return string(payloadRaw), string(weekdaysRaw), nil
}

// CreateScheduledMessage 新建一条定时发送计划。
//
// 参数：sm 为计划内容（CreatedAt/UpdatedAt/ID 会自动填充）。
// 返回值：新建计划 ID 与错误。
func (s *Store) CreateScheduledMessage(sm *ScheduledMessage) (int64, error) {
	payloadJSON, weekdaysJSON, err := marshalScheduledFields(sm)
	if err != nil {
		return 0, err
	}
	now := nowUTC()
	sm.CreatedAt = now
	sm.UpdatedAt = now
	res, err := s.db.Exec(`INSERT INTO scheduled_messages(bot_id, name, enabled, schedule_type, run_at, time_of_day,
		weekdays_json, cron_expr, timezone, payload_json, next_run_at, last_run_at, last_status, last_error,
		created_by, created_at, updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		sm.BotID, sm.Name, boolToInt(sm.Enabled), sm.ScheduleType, sm.RunAt, sm.TimeOfDay,
		weekdaysJSON, sm.CronExpr, sm.Timezone, payloadJSON, sm.NextRunAt, sm.LastRunAt, sm.LastStatus, sm.LastError,
		sm.CreatedBy, now, now)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	sm.ID = id
	sm.PayloadJSON = payloadJSON
	return id, nil
}

// UpdateScheduledMessage 全量更新一条定时计划（按 ID）。
//
// 参数：sm 为更新后的计划内容。
// 返回值：更新失败返回 error。
func (s *Store) UpdateScheduledMessage(sm *ScheduledMessage) error {
	payloadJSON, weekdaysJSON, err := marshalScheduledFields(sm)
	if err != nil {
		return err
	}
	sm.UpdatedAt = nowUTC()
	_, err = s.db.Exec(`UPDATE scheduled_messages SET bot_id=?, name=?, enabled=?, schedule_type=?, run_at=?,
		time_of_day=?, weekdays_json=?, cron_expr=?, timezone=?, payload_json=?, next_run_at=?, updated_at=?
		WHERE id=?`,
		sm.BotID, sm.Name, boolToInt(sm.Enabled), sm.ScheduleType, sm.RunAt, sm.TimeOfDay,
		weekdaysJSON, sm.CronExpr, sm.Timezone, payloadJSON, sm.NextRunAt, sm.UpdatedAt, sm.ID)
	if err != nil {
		return err
	}
	sm.PayloadJSON = payloadJSON
	return nil
}

// GetScheduledMessage 按 ID 查询定时计划（附带机器人名称与路由）。
//
// 参数：id 为计划 ID。
// 返回值：计划；不存在返回 sql.ErrNoRows。
func (s *Store) GetScheduledMessage(id int64) (*ScheduledMessage, error) {
	return scanScheduledMessage(s.db.QueryRow(`SELECT `+scheduledColumns+`
		FROM scheduled_messages sm LEFT JOIN bots b ON b.id = sm.bot_id WHERE sm.id=?`, id))
}

// ListScheduledMessages 返回定时计划列表（按 ID 倒序）；botID 为 0 表示全部机器人。
//
// 参数：botID 为机器人 ID 或 0。
// 返回值：计划列表与查询错误。
func (s *Store) ListScheduledMessages(botID int64) ([]ScheduledMessage, error) {
	query := `SELECT ` + scheduledColumns + ` FROM scheduled_messages sm LEFT JOIN bots b ON b.id = sm.bot_id`
	args := []any{}
	if botID > 0 {
		query += ` WHERE sm.bot_id = ?`
		args = append(args, botID)
	}
	query += ` ORDER BY sm.id DESC`
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]ScheduledMessage, 0)
	for rows.Next() {
		sm, err := scanScheduledMessage(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, *sm)
	}
	return list, rows.Err()
}

// CountScheduledMessages 统计全部定时计划数量（用于全局上限校验）。
//
// 参数：无。
// 返回值：数量与查询错误。
func (s *Store) CountScheduledMessages() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM scheduled_messages`).Scan(&n)
	return n, err
}

// CountScheduledMessagesByBot 统计指定机器人的定时计划数量。
//
// 参数：botID 为机器人 ID。
// 返回值：数量与查询错误。
func (s *Store) CountScheduledMessagesByBot(botID int64) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM scheduled_messages WHERE bot_id=?`, botID).Scan(&n)
	return n, err
}

// DeleteScheduledMessage 删除一条定时计划（运行记录随外键级联删除）。
//
// 参数：id 为计划 ID。
// 返回值：删除失败返回 error。
func (s *Store) DeleteScheduledMessage(id int64) error {
	_, err := s.db.Exec(`DELETE FROM scheduled_messages WHERE id=?`, id)
	return err
}

// DueScheduledMessages 查询已到期且启用中的定时计划（next_run_at <= now）。
//
// 参数：nowUTC 为当前 UTC 时间（RFC3339）；limit 为单次扫描上限（默认 50，最大 200）。
// 返回值：到期计划列表与错误。
func (s *Store) DueScheduledMessages(nowUTC string, limit int) ([]ScheduledMessage, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.Query(`SELECT `+scheduledColumns+`
		FROM scheduled_messages sm LEFT JOIN bots b ON b.id = sm.bot_id
		WHERE sm.enabled=1 AND sm.next_run_at != '' AND sm.next_run_at <= ?
		ORDER BY sm.next_run_at ASC, sm.id ASC LIMIT ?`, nowUTC, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]ScheduledMessage, 0)
	for rows.Next() {
		sm, err := scanScheduledMessage(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, *sm)
	}
	return list, rows.Err()
}

// ClaimScheduledMessage 以乐观更新抢占一条到期计划，避免重复执行。
//
// 参数：id 为计划 ID；expectedNext 为扫描时读到的 next_run_at；newNext 为抢占后写入的下次执行时间（once 完成/错过时为空）；
// enabled 为抢占后的启用状态；lastRunAt 为本次触发基准时间；nowUTC 为当前 UTC 时间。
// 返回值：是否抢占成功与错误。
func (s *Store) ClaimScheduledMessage(id int64, expectedNext, newNext string, enabled bool, lastRunAt, nowUTC string) (bool, error) {
	res, err := s.db.Exec(`UPDATE scheduled_messages SET next_run_at=?, enabled=?, last_run_at=?, last_status='running',
		last_error='', updated_at=? WHERE id=? AND next_run_at=? AND enabled=1`,
		newNext, boolToInt(enabled), lastRunAt, nowUTC, id, expectedNext)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

// FinishScheduledMessage 写入定时计划最近一次执行结果。
//
// 参数：id 为计划 ID；status 为结果（success/failed/missed/done）；errMsg 为错误原因；nowUTC 为当前 UTC 时间。
// 返回值：更新失败返回 error。
func (s *Store) FinishScheduledMessage(id int64, status, errMsg, nowUTC string) error {
	_, err := s.db.Exec(`UPDATE scheduled_messages SET last_status=?, last_error=?, updated_at=? WHERE id=?`,
		status, errMsg, nowUTC, id)
	return err
}

// ResetScheduledMessageStatus 将计划最近状态重置为空闲（用于停用等场景）。
//
// 参数：id 为计划 ID；nowUTC 为当前 UTC 时间。
// 返回值：更新失败返回 error。
func (s *Store) ResetScheduledMessageStatus(id int64, nowUTC string) error {
	_, err := s.db.Exec(`UPDATE scheduled_messages SET last_status='', last_error='', updated_at=? WHERE id=?`, nowUTC, id)
	return err
}

// CreateScheduleRun 创建一条运行记录（初始状态 running）。
//
// 参数：run 为运行记录（ID 自动填充）。
// 返回值：运行记录 ID 与错误。
func (s *Store) CreateScheduleRun(run *ScheduleRun) (int64, error) {
	if run.StartedAt == "" {
		run.StartedAt = nowUTC()
	}
	if run.TriggerType == "" {
		run.TriggerType = "schedule"
	}
	if run.Status == "" {
		run.Status = "running"
	}
	res, err := s.db.Exec(`INSERT INTO schedule_runs(schedule_id, scheduled_for, trigger_type, status, message_id, error, started_at, finished_at)
		VALUES(?,?,?,?,?,?,?,?)`,
		run.ScheduleID, run.ScheduledFor, run.TriggerType, run.Status, run.MessageID, run.Error, run.StartedAt, run.FinishedAt)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	run.ID = id
	return id, nil
}

// FinishScheduleRun 更新运行记录的最终状态、关联消息与错误原因。
//
// 参数：id 为运行记录 ID；status 为 success/failed/missed；messageID 为发送消息 ID；errMsg 为错误原因；finishedAt 为完成时间。
// 返回值：更新失败返回 error。
func (s *Store) FinishScheduleRun(id int64, status string, messageID int64, errMsg, finishedAt string) error {
	if finishedAt == "" {
		finishedAt = nowUTC()
	}
	_, err := s.db.Exec(`UPDATE schedule_runs SET status=?, message_id=?, error=?, finished_at=? WHERE id=?`,
		status, messageID, errMsg, finishedAt, id)
	return err
}

// ListScheduleRuns 返回指定计划的最近运行记录（按 ID 倒序）。
//
// 参数：scheduleID 为计划 ID；limit 为条数上限（默认 5，最大 100）。
// 返回值：运行记录列表与错误。
func (s *Store) ListScheduleRuns(scheduleID int64, limit int) ([]ScheduleRun, error) {
	if limit <= 0 || limit > 100 {
		limit = 5
	}
	rows, err := s.db.Query(`SELECT id, schedule_id, scheduled_for, trigger_type, status, message_id, error, started_at, finished_at
		FROM schedule_runs WHERE schedule_id=? ORDER BY id DESC LIMIT ?`, scheduleID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]ScheduleRun, 0)
	for rows.Next() {
		var r ScheduleRun
		if err := rows.Scan(&r.ID, &r.ScheduleID, &r.ScheduledFor, &r.TriggerType, &r.Status, &r.MessageID, &r.Error, &r.StartedAt, &r.FinishedAt); err != nil {
			return nil, err
		}
		list = append(list, r)
	}
	return list, rows.Err()
}

// TrimScheduleRuns 仅保留最近 max 条运行记录，删除更早的记录。
//
// 参数：max 为保留条数（默认 1000）。
// 返回值：删除失败返回 error。
func (s *Store) TrimScheduleRuns(max int) error {
	if max <= 0 {
		max = 1000
	}
	_, err := s.db.Exec(`DELETE FROM schedule_runs WHERE id NOT IN (SELECT id FROM schedule_runs ORDER BY id DESC LIMIT ?)`, max)
	return err
}

// 确保 sql 包被使用（GetScheduledMessage 返回 sql.ErrNoRows 约定）。
var _ = sql.ErrNoRows
