package store

import (
	"database/sql"
	"path/filepath"
	"testing"
)

// TestMigrateV5PreservesRules 验证 v4 数据库升级到 v5：旧规则 ID 与数据保留、新字段默认值正确、机器人验证码开关默认开启、设置表可用。
func TestMigrateV5PreservesRules(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "v4.db")
	raw, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatalf("打开 v4 数据库失败: %v", err)
	}
	if _, err := raw.Exec(schemaSQL); err != nil {
		raw.Close()
		t.Fatalf("初始化 v1 表失败: %v", err)
	}
	if _, err := raw.Exec(`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL)`); err != nil {
		raw.Close()
		t.Fatalf("创建迁移版本表失败: %v", err)
	}
	tx, err := raw.Begin()
	if err != nil {
		raw.Close()
		t.Fatalf("开启事务失败: %v", err)
	}
	for _, apply := range []func(*sql.Tx) error{migrateV2, migrateV3, migrateV4} {
		if err := apply(tx); err != nil {
			_ = tx.Rollback()
			raw.Close()
			t.Fatalf("执行旧迁移失败: %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		raw.Close()
		t.Fatalf("提交旧迁移失败: %v", err)
	}
	seed := []string{
		`INSERT INTO schema_migrations(version, applied_at) VALUES (1,'t'),(2,'t'),(3,'t'),(4,'t')`,
		`INSERT INTO bots(name, route_suffix, touser, enabled, created_at, updated_at) VALUES('旧机器人','notify','@all',1,'t','t')`,
		`INSERT INTO keyword_rules(id, bot_id, name, enabled, priority, match_type, case_insensitive, keywords_json, reply_type, reply_content, cooldown_sec, created_at, updated_at)
			VALUES(5, 1, '旧帮助', 1, 10, 'contains', 1, '["帮助"]', 'text', '旧帮助内容', 3, 't', 't')`,
		`INSERT INTO keyword_rules(id, bot_id, name, enabled, priority, match_type, case_insensitive, keywords_json, reply_type, reply_content, cooldown_sec, created_at, updated_at)
			VALUES(9, 1, '旧状态', 1, 20, 'prefix', 0, '["状态"]', 'markdown', '**正常**', 5, 't', 't')`,
	}
	for _, stmt := range seed {
		if _, err := raw.Exec(stmt); err != nil {
			raw.Close()
			t.Fatalf("写入 v4 样例数据失败: %v", err)
		}
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("关闭 v4 数据库失败: %v", err)
	}

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("升级 v4 数据库失败: %v", err)
	}
	defer st.Close()
	if v, err := st.SchemaVersion(); err != nil || v != 10 {
		t.Fatalf("升级后版本应为 10，实际 %d err=%v", v, err)
	}
	rules, err := st.ListKeywordRules(1)
	if err != nil || len(rules) != 2 {
		t.Fatalf("升级后规则数量应保留为 2，实际 len=%d err=%v", len(rules), err)
	}
	if rules[0].ID != 5 || rules[0].Name != "旧帮助" || rules[0].Keywords[0] != "帮助" ||
		rules[0].TriggerType != "text" || !rules[0].ForwardWebhook || rules[0].HitCount != 0 {
		t.Fatalf("旧规则迁移后字段不正确: %+v", rules[0])
	}
	if rules[1].ID != 9 || rules[1].ReplyType != "markdown" || rules[1].CaseInsensitive {
		t.Fatalf("第二条旧规则迁移后字段不正确: %+v", rules[1])
	}
	bot, err := st.GetDefaultBot()
	if err != nil || !bot.CaptchaExtractEnabled {
		t.Fatalf("旧机器人验证码提取开关应默认开启: %+v err=%v", bot, err)
	}
	settings, err := st.GetAutoReplySettings(bot.ID)
	if err != nil || !settings.Enabled || settings.MaxRepliesPerHourPerSender != 20 || settings.QuietStart != "" {
		t.Fatalf("自动回复设置默认值不正确: %+v err=%v", settings, err)
	}
	// 新的匹配类型与回复类型约束应可用。
	created, err := st.CreateKeywordRule(&KeywordRule{
		BotID: 1, Name: "正则", Enabled: true, Priority: 1, MatchType: "regex", TriggerType: "image",
		CaseInsensitive: true, Keywords: []string{`^#(\w+)$`}, ForwardWebhook: true,
		ReplyType: "textcard", ReplyTitle: "标题", ReplyURL: "https://example.com", CooldownSec: 0,
	})
	if err != nil || created.ID <= 9 {
		t.Fatalf("升级后插入新类型规则失败: %+v err=%v", created, err)
	}
}

// TestMatchRuleV31 覆盖正则捕获组、大小写、任意消息、触发类型与优先级匹配。
func TestMatchRuleV31(t *testing.T) {
	rules := []KeywordRule{
		{ID: 1, Name: "任意兜底", Enabled: true, Priority: 100, MatchType: "all", TriggerType: "text", ReplyType: "text", ReplyContent: "兜底", ForwardWebhook: true},
		{ID: 2, Name: "正则查询", Enabled: true, Priority: 10, MatchType: "regex", TriggerType: "text", CaseInsensitive: true,
			Keywords: []string{`^查询\s*(\S+)$`, `^查\s*(\S+)$`}, ReplyType: "text", ReplyContent: "查询 {{match1}}", ForwardWebhook: true},
		{ID: 3, Name: "图片规则", Enabled: true, Priority: 5, MatchType: "all", TriggerType: "image", ReplyType: "text", ReplyContent: "收到图片", ForwardWebhook: true},
	}
	m := MatchRule(rules, "查询 订单123", "text")
	if m == nil || m.Rule.ID != 2 || m.Match0 != "查询 订单123" || len(m.Captures) < 1 || m.Captures[0] != "订单123" {
		t.Fatalf("正则匹配结果不正确: %+v", m)
	}
	if len(m.RegexHits) != 2 || !m.RegexHits[0] || m.RegexHits[1] {
		t.Fatalf("正则命中标记不正确: %+v", m.RegexHits)
	}
	// 大小写不敏感。
	m = MatchRule(rules, "QUERY 不是查询", "text")
	if m == nil || m.Rule.ID != 1 || m.Match0 != "QUERY 不是查询" {
		t.Fatalf("未命中正则时应落到任意消息兜底: %+v", m)
	}
	// 图片消息优先命中图片规则，且 match0 为 [图片]。
	m = MatchRule(rules, "", "image")
	if m == nil || m.Rule.ID != 3 || m.Match0 != "[图片]" {
		t.Fatalf("图片消息应命中图片规则: %+v", m)
	}
	// 默认文本触发规则不匹配图片消息。
	onlyText := []KeywordRule{
		{ID: 4, Name: "文本规则", Enabled: true, Priority: 1, MatchType: "all", TriggerType: "", ReplyType: "text", ReplyContent: "x", ForwardWebhook: true},
	}
	if m := MatchRule(onlyText, "", "image"); m != nil {
		t.Fatalf("文本规则不应匹配图片消息: %+v", m)
	}
	// 事件消息不触发。
	if m := MatchRule(onlyText, "事件：subscribe", "event"); m != nil {
		t.Fatalf("事件消息不应触发自动回复: %+v", m)
	}
	// 正则匹配文本超过 4096 字节时截断且不报错。
	long := make([]rune, 0, 5000)
	for i := 0; i < 5000; i++ {
		long = append(long, 'a')
	}
	if m := MatchRule(rules[:2], "查询 "+string(long), "text"); m == nil || m.Rule.ID != 2 {
		t.Fatalf("超长文本应能安全匹配正则: %+v", m)
	}
	// 正则缓存 + CompileUserRegex 校验。
	if _, err := CompileUserRegex("([a-z]+", true); err == nil {
		t.Fatal("非法正则应编译失败")
	}
}

// TestAutoReplySettingsStore 覆盖自动回复设置的默认值、保存与读取。
func TestAutoReplySettingsStore(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "settings.db"))
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()
	bot, err := st.EnsureDefaultBot()
	if err != nil {
		t.Fatalf("创建默认机器人失败: %v", err)
	}
	cur, err := st.GetAutoReplySettings(bot.ID)
	if err != nil || !cur.Enabled || cur.MaxRepliesPerHourPerSender != 20 {
		t.Fatalf("默认设置不正确: %+v err=%v", cur, err)
	}
	cur.Enabled = false
	cur.QuietStart = "23:00"
	cur.QuietEnd = "07:00"
	cur.MaxRepliesPerHourPerSender = 5
	if err := st.SaveAutoReplySettings(cur); err != nil {
		t.Fatalf("保存设置失败: %v", err)
	}
	got, err := st.GetAutoReplySettings(bot.ID)
	if err != nil || got.Enabled || got.QuietStart != "23:00" || got.QuietEnd != "07:00" || got.MaxRepliesPerHourPerSender != 5 || got.UpdatedAt == "" {
		t.Fatalf("读取保存后的设置不正确: %+v err=%v", got, err)
	}
}
