package store

import (
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

// schemaSQL 是首版完整建表语句（幂等执行）。
const schemaSQL = `
CREATE TABLE IF NOT EXISTS users (
  id            INTEGER PRIMARY KEY AUTOINCREMENT,
  username      TEXT NOT NULL UNIQUE,
  password_hash TEXT NOT NULL,
  role          TEXT NOT NULL DEFAULT 'member' CHECK(role IN ('admin','member')),
  disabled      INTEGER NOT NULL DEFAULT 0,
  created_at    TEXT NOT NULL,
  updated_at    TEXT NOT NULL,
  last_login_at TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS sessions (
  token_hash TEXT PRIMARY KEY,
  user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  created_at TEXT NOT NULL,
  expires_at TEXT NOT NULL,
  ip         TEXT NOT NULL DEFAULT '',
  user_agent TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_sessions_user ON sessions(user_id);

CREATE TABLE IF NOT EXISTS audit_logs (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  actor      TEXT NOT NULL DEFAULT '',
  action     TEXT NOT NULL,
  detail     TEXT NOT NULL DEFAULT '',
  ip         TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_audit_created ON audit_logs(id DESC);

CREATE TABLE IF NOT EXISTS settings (
  key        TEXT PRIMARY KEY,
  value      TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS bots (
  id                   INTEGER PRIMARY KEY AUTOINCREMENT,
  name                 TEXT NOT NULL DEFAULT '默认机器人',
  route_suffix         TEXT NOT NULL UNIQUE,
  corpid               TEXT NOT NULL DEFAULT '',
  corpsecret_enc       TEXT NOT NULL DEFAULT '',
  agentid              INTEGER NOT NULL DEFAULT 0,
  callback_token       TEXT NOT NULL DEFAULT '',
  callback_aeskey_enc  TEXT NOT NULL DEFAULT '',
  receive_id           TEXT NOT NULL DEFAULT '',
  touser               TEXT NOT NULL DEFAULT '@all',
  sendkey_hash         TEXT NOT NULL DEFAULT '',
  sendkey_hint         TEXT NOT NULL DEFAULT '',
  enabled              INTEGER NOT NULL DEFAULT 1,
  created_at           TEXT NOT NULL,
  updated_at           TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS messages (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  bot_id     INTEGER NOT NULL REFERENCES bots(id),
  direction  TEXT NOT NULL CHECK(direction IN ('in','out')),
  msg_type   TEXT NOT NULL,
  sender     TEXT NOT NULL DEFAULT '',
  content    TEXT NOT NULL DEFAULT '',
  media_id   TEXT NOT NULL DEFAULT '',
  source     TEXT NOT NULL DEFAULT 'api',
  status     TEXT NOT NULL DEFAULT 'ok',
  error      TEXT NOT NULL DEFAULT '',
  reply_to   INTEGER NOT NULL DEFAULT 0,
  extra      TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_messages_direction_id ON messages(direction, id DESC);
CREATE INDEX IF NOT EXISTS idx_messages_created ON messages(created_at DESC);

CREATE TABLE IF NOT EXISTS outbound_webhooks (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  bot_id     INTEGER NOT NULL UNIQUE REFERENCES bots(id) ON DELETE CASCADE,
  url        TEXT NOT NULL DEFAULT '',
  secret_enc TEXT NOT NULL DEFAULT '',
  enabled    INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS webhook_deliveries (
  id               INTEGER PRIMARY KEY AUTOINCREMENT,
  message_id       INTEGER NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
  webhook_id       INTEGER NOT NULL DEFAULT 0,
  status           TEXT NOT NULL DEFAULT 'pending',
  attempts         INTEGER NOT NULL DEFAULT 0,
  last_status_code INTEGER NOT NULL DEFAULT 0,
  last_error       TEXT NOT NULL DEFAULT '',
  created_at       TEXT NOT NULL,
  updated_at       TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_deliveries_message ON webhook_deliveries(message_id);

CREATE TABLE IF NOT EXISTS api_tokens (
  id           INTEGER PRIMARY KEY AUTOINCREMENT,
  name         TEXT NOT NULL DEFAULT '读取 Token',
  kind         TEXT NOT NULL DEFAULT 'read',
  token_hash   TEXT NOT NULL UNIQUE,
  token_hint   TEXT NOT NULL DEFAULT '',
  created_at   TEXT NOT NULL,
  last_used_at TEXT NOT NULL DEFAULT ''
);
`

// migration 表示一次数据库结构升级。
type migration struct {
	version int
	name    string
	apply   func(tx *sql.Tx) error
}

// migrations 按版本号升序保存 v2 之后的增量迁移；v1 为基础建表 schemaSQL。
var migrations = []migration{
	{version: 2, name: "multi_bot_and_keyword_rules", apply: migrateV2},
	{version: 3, name: "media_tables", apply: migrateV3},
	{version: 4, name: "bot_send_keys", apply: migrateV4},
	{version: 5, name: "auto_reply_v2_and_captcha", apply: migrateV5},
	{version: 6, name: "scheduled_messages", apply: migrateV6},
	{version: 7, name: "media_types_and_expiry", apply: migrateV7},
	{version: 8, name: "security_permissions_ops", apply: migrateV8},
	{version: 9, name: "ai_assistant", apply: migrateV9},
	{version: 10, name: "message_source_metadata", apply: migrateV10},
}

// migrateV10 执行 v3.6 增量迁移：为消息记录增加来源说明、调用方 IP 与 User-Agent 字段，便于审计区分来源程序。
//
// 参数：tx 为迁移事务。
// 返回值：执行失败返回 error（由调用方回滚整个事务）。
func migrateV10(tx *sql.Tx) error {
	statements := []string{
		`ALTER TABLE messages ADD COLUMN source_label TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE messages ADD COLUMN source_ip TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE messages ADD COLUMN source_user_agent TEXT NOT NULL DEFAULT ''`,
		`CREATE INDEX IF NOT EXISTS idx_messages_source_ip ON messages(source_ip)`,
	}
	for _, stmt := range statements {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("执行 v3.6 消息来源元数据迁移语句失败: %w", err)
		}
	}
	return nil
}

// migrateV9 执行 v3.5 增量迁移：新增 AI 全局设置表、规则级 AI 配置表与每日用量表。
//
// 参数：tx 为迁移事务。
// 返回值：执行失败返回 error（由调用方回滚整个事务）。
func migrateV9(tx *sql.Tx) error {
	statements := []string{
		`CREATE TABLE ai_settings (
			id           INTEGER PRIMARY KEY CHECK(id = 1),
			enabled      INTEGER NOT NULL DEFAULT 0,
			consent      INTEGER NOT NULL DEFAULT 0,
			base_url     TEXT NOT NULL DEFAULT 'https://api.deepseek.com/v1',
			model        TEXT NOT NULL DEFAULT 'deepseek-chat',
			api_key_enc  TEXT NOT NULL DEFAULT '',
			timeout_sec  INTEGER NOT NULL DEFAULT 20,
			max_tokens   INTEGER NOT NULL DEFAULT 512,
			daily_limit  INTEGER NOT NULL DEFAULT 200,
			updated_at   TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE TABLE ai_rule_configs (
			rule_id          INTEGER PRIMARY KEY REFERENCES keyword_rules(id) ON DELETE CASCADE,
			enabled          INTEGER NOT NULL DEFAULT 0,
			system_prompt    TEXT NOT NULL DEFAULT '',
			knowledge_text   TEXT NOT NULL DEFAULT '',
			context_messages INTEGER NOT NULL DEFAULT 6,
			fallback_reply   TEXT NOT NULL DEFAULT '',
			updated_at       TEXT NOT NULL
		)`,
		`CREATE TABLE ai_usage (
			day               TEXT PRIMARY KEY,
			calls             INTEGER NOT NULL DEFAULT 0,
			failures          INTEGER NOT NULL DEFAULT 0,
			prompt_tokens     INTEGER NOT NULL DEFAULT 0,
			completion_tokens INTEGER NOT NULL DEFAULT 0
		)`,
	}
	for _, stmt := range statements {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("执行 v3.5 AI 能力迁移语句失败: %w", err)
		}
	}
	return nil
}

// migrateV8 执行 v3.4 增量迁移：账号 TOTP 两步验证字段、成员-机器人权限表、API Token 过期时间与审计索引。
//
// 参数：tx 为迁移事务。
// 返回值：执行失败返回 error（由调用方回滚整个事务）。
func migrateV8(tx *sql.Tx) error {
	statements := []string{
		`ALTER TABLE users ADD COLUMN totp_enabled INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE users ADD COLUMN totp_secret_enc TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE users ADD COLUMN totp_pending_secret_enc TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE users ADD COLUMN totp_pending_expires_at TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE users ADD COLUMN totp_recovery_hashes TEXT NOT NULL DEFAULT '[]'`,
		`ALTER TABLE users ADD COLUMN totp_last_used_step INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE users ADD COLUMN totp_enabled_at TEXT NOT NULL DEFAULT ''`,
		`CREATE TABLE user_bot_access (
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			bot_id INTEGER NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
			created_at TEXT NOT NULL,
			PRIMARY KEY(user_id, bot_id)
		)`,
		`CREATE INDEX idx_user_bot_access_bot ON user_bot_access(bot_id)`,
		`ALTER TABLE api_tokens ADD COLUMN expires_at TEXT NOT NULL DEFAULT ''`,
		`CREATE INDEX IF NOT EXISTS idx_audit_created_at ON audit_logs(created_at)`,
	}
	for _, stmt := range statements {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("执行 v3.4 安全权限升级迁移语句失败: %w", err)
		}
	}
	return nil
}

// migrateV7 执行 v3.3 增量迁移：扩展 message_media 的媒体类型与缩略图字段、消息媒体过期标记与索引。
//
// 参数：tx 为迁移事务。
// 返回值：执行失败返回 error（由调用方回滚整个事务）。
func migrateV7(tx *sql.Tx) error {
	statements := []string{
		`ALTER TABLE message_media ADD COLUMN media_kind TEXT NOT NULL DEFAULT 'image'`,
		`ALTER TABLE message_media ADD COLUMN thumb_relative_path TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE message_media ADD COLUMN thumb_mime TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE messages ADD COLUMN media_expired INTEGER NOT NULL DEFAULT 0`,
		`CREATE INDEX idx_message_media_kind ON message_media(media_kind, created_at)`,
	}
	for _, stmt := range statements {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("执行 v3.3 媒体升级迁移语句失败: %w", err)
		}
	}
	return nil
}

// migrateV6 执行 v3.2 增量迁移：定时发送计划表、运行记录表与统计查询索引。
//
// 参数：tx 为迁移事务。
// 返回值：执行失败返回 error（由调用方回滚整个事务）。
func migrateV6(tx *sql.Tx) error {
	statements := []string{
		`CREATE TABLE scheduled_messages (
			id            INTEGER PRIMARY KEY AUTOINCREMENT,
			bot_id        INTEGER NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
			name          TEXT NOT NULL DEFAULT '',
			enabled       INTEGER NOT NULL DEFAULT 1,
			schedule_type TEXT NOT NULL CHECK(schedule_type IN ('once','daily','weekly','cron')),
			run_at        TEXT NOT NULL DEFAULT '',
			time_of_day   TEXT NOT NULL DEFAULT '',
			weekdays_json TEXT NOT NULL DEFAULT '[]',
			cron_expr     TEXT NOT NULL DEFAULT '',
			timezone      TEXT NOT NULL DEFAULT 'Asia/Shanghai',
			payload_json  TEXT NOT NULL,
			next_run_at   TEXT NOT NULL DEFAULT '',
			last_run_at   TEXT NOT NULL DEFAULT '',
			last_status   TEXT NOT NULL DEFAULT '',
			last_error    TEXT NOT NULL DEFAULT '',
			created_by    TEXT NOT NULL DEFAULT '',
			created_at    TEXT NOT NULL,
			updated_at    TEXT NOT NULL
		)`,
		`CREATE INDEX idx_scheduled_due ON scheduled_messages(enabled, next_run_at)`,
		`CREATE TABLE schedule_runs (
			id            INTEGER PRIMARY KEY AUTOINCREMENT,
			schedule_id   INTEGER NOT NULL REFERENCES scheduled_messages(id) ON DELETE CASCADE,
			scheduled_for TEXT NOT NULL DEFAULT '',
			trigger_type  TEXT NOT NULL DEFAULT 'schedule',
			status        TEXT NOT NULL DEFAULT 'running',
			message_id    INTEGER NOT NULL DEFAULT 0,
			error         TEXT NOT NULL DEFAULT '',
			started_at    TEXT NOT NULL,
			finished_at   TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE INDEX idx_schedule_runs_schedule ON schedule_runs(schedule_id, id DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_deliveries_created ON webhook_deliveries(created_at)`,
	}
	for _, stmt := range statements {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("执行 v3.2 定时发送迁移语句失败: %w", err)
		}
	}
	return nil
}

// migrateV5 执行 v3.1 增量迁移：
// 1) 重建 keyword_rules（保留原 ID，扩展 match_type/reply_type 检查约束、触发类型、转发开关、链接卡片与统计字段）；
// 2) 新建机器人级自动回复设置表 bot_auto_reply_settings；
// 3) bots 增加验证码提取开关列（历史机器人默认开启）。
//
// 参数：tx 为迁移事务。
// 返回值：执行失败返回 error（由调用方回滚整个事务）。
func migrateV5(tx *sql.Tx) error {
	statements := []string{
		`CREATE TABLE keyword_rules_new (
			id                INTEGER PRIMARY KEY AUTOINCREMENT,
			bot_id            INTEGER NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
			name              TEXT NOT NULL DEFAULT '',
			enabled           INTEGER NOT NULL DEFAULT 1,
			priority          INTEGER NOT NULL DEFAULT 100,
			match_type        TEXT NOT NULL DEFAULT 'contains'
				CHECK(match_type IN ('exact','contains','prefix','regex','all')),
			trigger_type      TEXT NOT NULL DEFAULT 'text'
				CHECK(trigger_type IN ('text','image','any')),
			case_insensitive  INTEGER NOT NULL DEFAULT 1,
			keywords_json     TEXT NOT NULL DEFAULT '[]',
			forward_webhook   INTEGER NOT NULL DEFAULT 1,
			reply_type        TEXT NOT NULL DEFAULT 'text'
				CHECK(reply_type IN ('text','markdown','textcard')),
			reply_content     TEXT NOT NULL DEFAULT '',
			reply_title       TEXT NOT NULL DEFAULT '',
			reply_description TEXT NOT NULL DEFAULT '',
			reply_url         TEXT NOT NULL DEFAULT '',
			reply_btntxt      TEXT NOT NULL DEFAULT '',
			cooldown_sec      INTEGER NOT NULL DEFAULT 3,
			hit_count         INTEGER NOT NULL DEFAULT 0,
			last_hit_at       TEXT NOT NULL DEFAULT '',
			last_reply_status TEXT NOT NULL DEFAULT '',
			last_error        TEXT NOT NULL DEFAULT '',
			created_at        TEXT NOT NULL,
			updated_at        TEXT NOT NULL
		)`,
		`INSERT INTO keyword_rules_new(id, bot_id, name, enabled, priority, match_type, case_insensitive,
			keywords_json, reply_type, reply_content, cooldown_sec, created_at, updated_at)
			SELECT id, bot_id, name, enabled, priority, match_type, case_insensitive,
				keywords_json, reply_type, reply_content, cooldown_sec, created_at, updated_at
			FROM keyword_rules`,
		`DROP TABLE keyword_rules`,
		`ALTER TABLE keyword_rules_new RENAME TO keyword_rules`,
		`CREATE INDEX idx_keyword_rules_bot ON keyword_rules(bot_id, enabled, priority, id)`,
		`CREATE TABLE bot_auto_reply_settings (
			bot_id                          INTEGER PRIMARY KEY REFERENCES bots(id) ON DELETE CASCADE,
			enabled                         INTEGER NOT NULL DEFAULT 1,
			quiet_start                     TEXT NOT NULL DEFAULT '',
			quiet_end                       TEXT NOT NULL DEFAULT '',
			max_replies_per_hour_per_sender INTEGER NOT NULL DEFAULT 20,
			updated_at                      TEXT NOT NULL
		)`,
		`ALTER TABLE bots ADD COLUMN captcha_extract_enabled INTEGER NOT NULL DEFAULT 1`,
	}
	for _, stmt := range statements {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("执行 v3.1 自动回复升级迁移语句失败: %w", err)
		}
	}
	return nil
}

// migrateV4 执行 v2.3 增量迁移：多推送令牌表（主 sendkey 仍保存在 bots.sendkey_hash）。
//
// 参数：tx 为迁移事务。
// 返回值：执行失败返回 error。
func migrateV4(tx *sql.Tx) error {
	statements := []string{
		`CREATE TABLE bot_send_keys (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			bot_id       INTEGER NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
			name         TEXT NOT NULL DEFAULT '',
			key_hash     TEXT NOT NULL UNIQUE,
			key_hint     TEXT NOT NULL DEFAULT '',
			enabled      INTEGER NOT NULL DEFAULT 1,
			created_at   TEXT NOT NULL,
			last_used_at TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE INDEX idx_bot_send_keys_bot ON bot_send_keys(bot_id)`,
	}
	for _, stmt := range statements {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("执行多推送令牌迁移语句失败: %w", err)
		}
	}
	return nil
}

// migrateV3 执行 v2.2 增量迁移：消息媒体表与出站图片上传缓存表。
//
// 参数：tx 为迁移事务。
// 返回值：执行失败返回 error。
func migrateV3(tx *sql.Tx) error {
	statements := []string{
		`CREATE TABLE message_media (
			id            INTEGER PRIMARY KEY AUTOINCREMENT,
			message_id    INTEGER NOT NULL UNIQUE REFERENCES messages(id) ON DELETE CASCADE,
			relative_path TEXT NOT NULL,
			mime          TEXT NOT NULL DEFAULT '',
			size          INTEGER NOT NULL DEFAULT 0,
			sha256        TEXT NOT NULL DEFAULT '',
			original_name TEXT NOT NULL DEFAULT '',
			created_at    TEXT NOT NULL
		)`,
		`CREATE TABLE media_upload_cache (
			bot_id         INTEGER NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
			sha256         TEXT NOT NULL,
			media_type     TEXT NOT NULL DEFAULT 'image',
			wecom_media_id TEXT NOT NULL,
			expires_at     TEXT NOT NULL,
			created_at     TEXT NOT NULL,
			PRIMARY KEY (bot_id, sha256, media_type)
		)`,
	}
	for _, stmt := range statements {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("执行媒体迁移语句失败: %w", err)
		}
	}
	return nil
}

// migrateV2 执行 v2.1 增量迁移：机器人扩展列、Token 作用域、关键词规则表与消息索引。
// 迁移只做加列/加表/加索引，并保留旧 settings 键值以便回滚。
//
// 参数：tx 为迁移事务。
// 返回值：执行失败返回 error（由调用方回滚整个事务）。
func migrateV2(tx *sql.Tx) error {
	statements := []string{
		`ALTER TABLE bots ADD COLUMN toparty TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE bots ADD COLUMN totag TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE bots ADD COLUMN token_verified_at TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE bots ADD COLUMN callback_verified_at TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE bots ADD COLUMN test_sent_at TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE bots ADD COLUMN deleted_at TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE api_tokens ADD COLUMN bot_id INTEGER NOT NULL DEFAULT 0`,
		`CREATE TABLE keyword_rules (
			id                INTEGER PRIMARY KEY AUTOINCREMENT,
			bot_id            INTEGER NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
			name              TEXT NOT NULL DEFAULT '',
			enabled           INTEGER NOT NULL DEFAULT 1,
			priority          INTEGER NOT NULL DEFAULT 100,
			match_type        TEXT NOT NULL DEFAULT 'contains' CHECK(match_type IN ('exact','contains','prefix')),
			case_insensitive  INTEGER NOT NULL DEFAULT 1,
			keywords_json     TEXT NOT NULL DEFAULT '[]',
			reply_type        TEXT NOT NULL DEFAULT 'text' CHECK(reply_type IN ('text','markdown')),
			reply_content     TEXT NOT NULL DEFAULT '',
			cooldown_sec      INTEGER NOT NULL DEFAULT 3,
			created_at        TEXT NOT NULL,
			updated_at        TEXT NOT NULL
		)`,
		`CREATE INDEX idx_keyword_rules_bot ON keyword_rules(bot_id, enabled, priority, id)`,
		`CREATE INDEX idx_messages_bot_id_id ON messages(bot_id, id DESC)`,
	}
	for _, stmt := range statements {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("执行迁移语句失败: %w", err)
		}
	}
	// 将 v1 全局设置中的验证时间迁移到最早创建的机器人（旧 settings 键保留不删）。
	timestampColumns := []struct {
		column  string
		setting string
	}{
		{"token_verified_at", "token_verified_at"},
		{"callback_verified_at", "callback_verified_at"},
		{"test_sent_at", "test_sent_at"},
	}
	for _, item := range timestampColumns {
		query := fmt.Sprintf(`UPDATE bots SET %s = COALESCE((SELECT value FROM settings WHERE key = ?), '')
			WHERE id = (SELECT MIN(id) FROM bots)`, item.column)
		if _, err := tx.Exec(query, item.setting); err != nil {
			return fmt.Errorf("迁移验证时间 %s 失败: %w", item.column, err)
		}
	}
	return nil
}

// Store 是对 SQLite 数据库的封装。
type Store struct {
	db *sql.DB
}

// Open 打开（必要时创建）数据库并执行建表与增量迁移。
//
// 参数：path 为数据库文件路径。
// 返回值：Store 实例；打开或迁移失败时返回 error。
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("创建数据库目录失败: %w", err)
	}
	dsn := fmt.Sprintf("file:%s?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("打开 SQLite 失败: %w", err)
	}
	// SQLite 单写入者，限制连接数可减少锁冲突。
	db.SetMaxOpenConns(4)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("连接 SQLite 失败: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		db.Close()
		return nil, fmt.Errorf("设置数据库文件权限失败: %w", err)
	}
	if _, err := db.Exec(schemaSQL); err != nil {
		db.Close()
		return nil, fmt.Errorf("初始化数据库表失败: %w", err)
	}
	if err := runMigrations(db); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

// runMigrations 创建迁移版本表并按版本顺序执行尚未应用的迁移。
//
// 参数：db 为已执行基础建表的数据库连接。
// 返回值：任一迁移失败时返回 error（该迁移事务已回滚）。
func runMigrations(db *sql.DB) error {
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
		version    INTEGER PRIMARY KEY,
		applied_at TEXT NOT NULL
	)`); err != nil {
		return fmt.Errorf("创建迁移版本表失败: %w", err)
	}
	applied := map[int]bool{}
	rows, err := db.Query(`SELECT version FROM schema_migrations`)
	if err != nil {
		return fmt.Errorf("查询迁移版本失败: %w", err)
	}
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			rows.Close()
			return fmt.Errorf("读取迁移版本失败: %w", err)
		}
		applied[v] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("遍历迁移版本失败: %w", err)
	}
	rows.Close()
	// 基础建表 SQL 即 v1 基线；新库与旧库都先记录版本 1 再继续升级。
	if !applied[1] {
		if _, err := db.Exec(`INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES(1, ?)`, nowUTC()); err != nil {
			return fmt.Errorf("记录数据库基线版本失败: %w", err)
		}
		applied[1] = true
	}
	for _, m := range migrations {
		if applied[m.version] {
			continue
		}
		tx, err := db.Begin()
		if err != nil {
			return fmt.Errorf("开启迁移 v%d 事务失败: %w", m.version, err)
		}
		if err := m.apply(tx); err != nil {
			_ = tx.Rollback()
			slog.Error("数据库迁移失败，已回滚", "version", m.version, "name", m.name, "error", err)
			return fmt.Errorf("执行数据库迁移 v%d（%s）失败: %w", m.version, m.name, err)
		}
		if _, err := tx.Exec(`INSERT INTO schema_migrations(version, applied_at) VALUES(?, ?)`, m.version, nowUTC()); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("记录迁移版本 v%d 失败: %w", m.version, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("提交迁移 v%d 失败: %w", m.version, err)
		}
		slog.Info("数据库迁移已应用", "version", m.version, "name", m.name)
	}
	return nil
}

// SchemaVersion 返回当前数据库已应用的最高迁移版本号。
//
// 参数：无。
// 返回值：版本号与查询错误。
func (s *Store) SchemaVersion() (int, error) {
	var v int
	if err := s.db.QueryRow(`SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&v); err != nil {
		return 0, fmt.Errorf("查询数据库版本失败: %w", err)
	}
	return v, nil
}

// Close 关闭数据库连接。
//
// 参数：无。
// 返回值：关闭错误（如有）。
func (s *Store) Close() error {
	return s.db.Close()
}

// nowUTC 返回当前 UTC 时间的 RFC3339 字符串，统一用于数据库时间字段。
//
// 参数：无。
// 返回值：时间字符串。
func nowUTC() string {
	return time.Now().UTC().Format(time.RFC3339)
}

// isNoRows 判断错误是否为查询无结果。
//
// 参数：err 为查询错误。
// 返回值：是 sql.ErrNoRows 时返回 true。
func isNoRows(err error) bool {
	return errors.Is(err, sql.ErrNoRows)
}
