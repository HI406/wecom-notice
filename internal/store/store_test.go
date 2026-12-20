package store

import (
	"database/sql"
	"path/filepath"
	"testing"
)

// TestOpenMigratesV1Database 验证 v1 数据库升级到 v2：旧数据保留、验证时间迁入默认机器人、新列与索引生效。
func TestOpenMigratesV1Database(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "v1.db")
	raw, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatalf("打开原始数据库失败: %v", err)
	}
	if _, err := raw.Exec(schemaSQL); err != nil {
		t.Fatalf("初始化 v1 表失败: %v", err)
	}
	statements := []string{
		`INSERT INTO users(username, password_hash, role, disabled, created_at, updated_at) VALUES('admin', 'hash', 'admin', 0, 't', 't')`,
		`INSERT INTO settings(key, value, updated_at) VALUES('token_verified_at', '2026-01-01T00:00:00Z', 't')`,
		`INSERT INTO settings(key, value, updated_at) VALUES('callback_verified_at', '2026-01-02T00:00:00Z', 't')`,
		`INSERT INTO settings(key, value, updated_at) VALUES('test_sent_at', '2026-01-03T00:00:00Z', 't')`,
		`INSERT INTO bots(name, route_suffix, corpid, corpsecret_enc, agentid, callback_token, callback_aeskey_enc, receive_id, touser, sendkey_hash, sendkey_hint, enabled, created_at, updated_at)
			VALUES('默认机器人', 'notify', 'ww1', 'enc', 1000002, 'tok', 'aes', 'ww1', '@all', 'hash', 'sk_123…', 1, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
		`INSERT INTO messages(bot_id, direction, msg_type, sender, content, created_at) VALUES(1, 'in', 'text', 'alice', '旧消息', '2026-01-01T00:00:00Z')`,
		`INSERT INTO outbound_webhooks(bot_id, url, secret_enc, enabled, created_at, updated_at) VALUES(1, 'https://example.com/hook', 'sec', 1, 't', 't')`,
		`INSERT INTO api_tokens(name, kind, token_hash, token_hint, created_at) VALUES('旧 Token', 'read', 'hash1', 'wnr_…', '2026-01-01T00:00:00Z')`,
	}
	for _, stmt := range statements {
		if _, err := raw.Exec(stmt); err != nil {
			raw.Close()
			t.Fatalf("写入 v1 样例数据失败: %v", err)
		}
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("关闭原始数据库失败: %v", err)
	}

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("打开并迁移 v1 数据库失败: %v", err)
	}
	version, err := st.SchemaVersion()
	if err != nil || version != 10 {
		t.Fatalf("迁移后版本应为 10，实际 %d（err=%v）", version, err)
	}
	bot, err := st.GetDefaultBot()
	if err != nil {
		t.Fatalf("读取默认机器人失败: %v", err)
	}
	if bot.TokenVerifiedAt != "2026-01-01T00:00:00Z" || bot.CallbackVerifiedAt != "2026-01-02T00:00:00Z" || bot.TestSentAt != "2026-01-03T00:00:00Z" {
		t.Fatalf("验证时间未迁入默认机器人: %+v", bot)
	}
	if bot.ToParty != "" || bot.ToTag != "" || bot.DeletedAt != "" {
		t.Fatalf("v2 新列默认值不正确: %+v", bot)
	}
	// 旧 settings 键保留便于回滚。
	if v, ok, err := st.GetSetting("token_verified_at"); err != nil || !ok || v != "2026-01-01T00:00:00Z" {
		t.Fatalf("旧 settings 键应保留，实际 ok=%v v=%q err=%v", ok, v, err)
	}
	if n, err := st.CountUsers(); err != nil || n != 1 {
		t.Fatalf("旧用户数据应保留，实际 n=%d err=%v", n, err)
	}
	list, total, err := st.ListMessages(MessageFilter{Page: 1, Size: 10})
	if err != nil || total != 1 || len(list) != 1 {
		t.Fatalf("旧消息应保留，实际 total=%d len=%d err=%v", total, len(list), err)
	}
	if list[0].Content != "旧消息" || list[0].BotRoute != "notify" || list[0].BotName != "默认机器人" {
		t.Fatalf("消息联表字段不正确: %+v", list[0])
	}
	tokens, err := st.ListAPITokens("read")
	if err != nil || len(tokens) != 1 || tokens[0].BotID != 0 {
		t.Fatalf("旧 Token 应保留且作用域为全部（bot_id=0），实际 %+v err=%v", tokens, err)
	}
	if wh, err := st.GetWebhookByBot(1); err != nil || wh.URL != "https://example.com/hook" {
		t.Fatalf("旧 webhook 配置应保留: %+v err=%v", wh, err)
	}
	rules, err := st.ListKeywordRules(1)
	if err != nil || len(rules) != 0 {
		t.Fatalf("新表 keyword_rules 应可用且为空，实际 len=%d err=%v", len(rules), err)
	}
	// 写入一条新规则后重新打开，验证重复打开幂等且数据保留。
	if _, err := st.CreateKeywordRule(&KeywordRule{BotID: 1, Name: "帮助", Enabled: true, Priority: 10,
		MatchType: "contains", CaseInsensitive: true, Keywords: []string{"帮助"}, ReplyType: "text", ReplyContent: "帮助内容", CooldownSec: 3}); err != nil {
		t.Fatalf("创建关键词规则失败: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("关闭数据库失败: %v", err)
	}
	st2, err := Open(dbPath)
	if err != nil {
		t.Fatalf("重复打开数据库失败: %v", err)
	}
	defer st2.Close()
	if v, _ := st2.SchemaVersion(); v != 10 {
		t.Fatalf("重复打开后版本应仍为 6，实际 %d", v)
	}
	rules, err = st2.ListKeywordRules(1)
	if err != nil || len(rules) != 1 || rules[0].Keywords[0] != "帮助" {
		t.Fatalf("重开数据库后规则应保留，实际 %+v err=%v", rules, err)
	}
}

// TestOpenFreshDatabase 验证全新数据库自动建表并升级到 v2，且默认机器人可正常创建。
func TestOpenFreshDatabase(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "fresh.db"))
	if err != nil {
		t.Fatalf("打开新数据库失败: %v", err)
	}
	defer st.Close()
	if v, err := st.SchemaVersion(); err != nil || v != 10 {
		t.Fatalf("新数据库版本应为 6，实际 %d err=%v", v, err)
	}
	bot, err := st.EnsureDefaultBot()
	if err != nil {
		t.Fatalf("创建默认机器人失败: %v", err)
	}
	if bot.RouteSuffix != DefaultRouteSuffix || !bot.Enabled {
		t.Fatalf("默认机器人字段不正确: %+v", bot)
	}
}
