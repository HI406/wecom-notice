package httpapi

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/scrypt"

	"wecom-notice/internal/store"
)

// v31SendPayload 读取 fakeWeComAPI 最近一次发送的请求体副本。
func v31SendPayload(e *testEnv) map[string]any {
	e.fakeAPI.mu.Lock()
	defer e.fakeAPI.mu.Unlock()
	out := make(map[string]any, len(e.fakeAPI.lastPayload))
	for k, v := range e.fakeAPI.lastPayload {
		out[k] = v
	}
	return out
}

// v31KeywordReplies 返回指定机器人的全部自动回复出站消息。
func v31KeywordReplies(t *testing.T, e *testEnv, botID int64) []store.Message {
	t.Helper()
	list, _, err := e.st.ListMessages(store.MessageFilter{Page: 1, Size: 200, Direction: "out", BotID: botID})
	if err != nil {
		t.Fatalf("查询出站消息失败: %v", err)
	}
	out := make([]store.Message, 0)
	for _, m := range list {
		if m.Source == "keyword" {
			out = append(out, m)
		}
	}
	return out
}

// v31FindReply 查找指定发送者、指定内容的自动回复消息。
func v31FindReply(t *testing.T, e *testEnv, botID int64, sender, content string) *store.Message {
	for _, m := range v31KeywordReplies(t, e, botID) {
		if m.Sender == sender && m.Content == content {
			copyMsg := m
			return &copyMsg
		}
	}
	return nil
}

// v31Simulate 触发一次模拟入站回调。
func v31Simulate(t *testing.T, e *testEnv, from, content, msgType string) {
	t.Helper()
	body := map[string]string{"from": from, "content": content}
	if msgType != "" {
		body["msg_type"] = msgType
	}
	resp, data := e.do("POST", "/api/dev/simulate-callback", body, true, nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, data)["ok"] != true {
		t.Fatalf("模拟回调失败: %d %s", resp.StatusCode, string(data))
	}
}

// TestV31AutoReplyEngine 覆盖自动回复 2.0：正则/捕获组/模板/图片触发/链接卡片/转发开关/静默/限频/统计/设置接口。
func TestV31AutoReplyEngine(t *testing.T) {
	e := newTestEnv(t, true)
	e.setupAdmin("admin", "AdminPass!2026")
	_, _ = e.configureBot()
	bot, err := e.st.GetDefaultBot()
	if err != nil {
		t.Fatalf("读取默认机器人失败: %v", err)
	}
	botPath := fmt.Sprintf("/api/admin/bots/%d/keywords", bot.ID)

	// webhook 接收器：用于验证 auto_reply 摘要与转发抑制。
	var evMu sync.Mutex
	var events []map[string]any
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var ev map[string]any
		_ = json.Unmarshal(body, &ev)
		evMu.Lock()
		events = append(events, ev)
		evMu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer receiver.Close()
	resp, data := e.do("PUT", "/api/admin/webhook", map[string]any{"url": receiver.URL, "enabled": true}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("保存 webhook 失败: %d %s", resp.StatusCode, string(data))
	}
	eventCount := func() int {
		evMu.Lock()
		defer evMu.Unlock()
		return len(events)
	}

	// 规则校验：非法正则、超长正则、超过 20 个关键词、链接卡片缺链接都应返回 400。
	invalidCases := []struct {
		name    string
		payload map[string]any
		wantMsg string
	}{
		{"非法正则", map[string]any{"match_type": "regex", "keywords": []string{"(abc"}, "reply_content": "x"}, "正则表达式"},
		{"超长正则", map[string]any{"match_type": "regex", "keywords": []string{strings.Repeat("a", 301)}, "reply_content": "x"}, "300 字节"},
		{"关键词过多", map[string]any{"match_type": "contains", "keywords": []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k", "l", "m", "n", "o", "p", "q", "r", "s", "t", "u"}, "reply_content": "x"}, "20 个"},
		{"卡片缺链接", map[string]any{"match_type": "contains", "keywords": []string{"x"}, "reply_type": "textcard", "reply_title": "标题"}, "链接"},
	}
	for _, tc := range invalidCases {
		resp, data := e.do("POST", botPath, tc.payload, true, nil)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(data), tc.wantMsg) {
			t.Fatalf("%s 应返回 400 且提示包含 %q，实际 %d %s", tc.name, tc.wantMsg, resp.StatusCode, string(data))
		}
	}

	createRule := func(payload map[string]any) map[string]any {
		t.Helper()
		resp, data := e.do("POST", botPath, payload, true, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("创建规则失败: %d %s", resp.StatusCode, string(data))
		}
		return decodeMap(t, data)["rule"].(map[string]any)
	}
	ruleID := func(rule map[string]any) int64 { return int64(rule["id"].(float64)) }

	regexRule := createRule(map[string]any{
		"name": "正则查询", "priority": 10, "match_type": "regex", "trigger_type": "text",
		"case_insensitive": true, "keywords": []string{`^查询\s*(\S+)$`},
		"reply_type": "text", "reply_content": "查询结果：{{match1}}（{{sender}}/{{rule}}/{{bot_route}}）",
		"cooldown_sec": 0, "forward_webhook": true,
	})
	regexRuleID := ruleID(regexRule)
	imageRule := createRule(map[string]any{
		"name": "图片规则", "priority": 5, "match_type": "all", "trigger_type": "image",
		"keywords": []string{}, "reply_type": "textcard", "reply_title": "图片 {{match0}}",
		"reply_description": "来自 {{sender}}", "reply_url": "https://example.com/pic", "reply_btntxt": "查看",
		"cooldown_sec": 0,
	})
	if imageRule["trigger_type"] != "image" || imageRule["forward_webhook"] != true || imageRule["reply_type"] != "textcard" {
		t.Fatalf("新规则字段未正确保存: %+v", imageRule)
	}
	secretRule := createRule(map[string]any{
		"name": "内部指令", "priority": 3, "match_type": "exact", "keywords": []string{"内部指令"},
		"reply_type": "text", "reply_content": "已静默处理", "cooldown_sec": 0, "forward_webhook": false,
	})
	secretRuleID := ruleID(secretRule)
	captchaRule := createRule(map[string]any{
		"name": "验证码回复", "priority": 20, "match_type": "contains", "keywords": []string{"验证码"},
		"reply_type": "markdown", "reply_content": "您的验证码是 556677", "cooldown_sec": 0,
	})
	createRule(map[string]any{
		"name": "默认回复", "priority": 1000, "match_type": "all", "keywords": []string{},
		"reply_type": "markdown", "reply_content": "**默认回复** {{content}}", "cooldown_sec": 0,
	})

	// 测试匹配接口：正则捕获组与模板渲染。
	resp, data = e.do("POST", botPath+"/test", map[string]string{"text": "查询 订单123"}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("测试匹配失败: %d %s", resp.StatusCode, string(data))
	}
	preview := decodeMap(t, data)
	if preview["matched"] != true || int64(preview["rule"].(map[string]any)["id"].(float64)) != regexRuleID {
		t.Fatalf("测试匹配应命中正则规则: %+v", preview)
	}
	if preview["match0"] != "查询 订单123" {
		t.Fatalf("match0 不正确: %+v", preview)
	}
	matchInfo := preview["match"].(map[string]any)
	captures := matchInfo["captures"].([]any)
	if len(captures) < 1 || captures[0] != "订单123" {
		t.Fatalf("捕获组不正确: %+v", matchInfo)
	}
	replyPreview := preview["reply"].(map[string]any)
	if replyPreview["content"] != "查询结果：订单123（tester/正则查询/notify）" {
		t.Fatalf("模板渲染结果不正确: %+v", replyPreview)
	}
	if final := preview["final"].(map[string]any); final["msg_type"] != "text" || final["captcha_extracted"] != false {
		t.Fatalf("普通文本不应提取验证码: %+v", final)
	}
	// 测试匹配接口：图片消息命中图片规则（link card），match0 为 [图片]。
	resp, data = e.do("POST", botPath+"/test", map[string]string{"msg_type": "image"}, true, nil)
	preview = decodeMap(t, data)
	if preview["matched"] != true || preview["match0"] != "[图片]" {
		t.Fatalf("图片测试匹配不正确: %+v", preview)
	}
	if reply := preview["reply"].(map[string]any); reply["title"] != "图片 [图片]" || reply["description"] != "来自 tester" || reply["url"] != "https://example.com/pic" {
		t.Fatalf("链接卡片渲染不正确: %+v", reply)
	}
	// 测试匹配接口：验证码回复在预览中显示重排后的纯文本。
	resp, data = e.do("POST", botPath+"/test", map[string]string{"text": "验证码是什么"}, true, nil)
	preview = decodeMap(t, data)
	finalPreview := preview["final"].(map[string]any)
	if finalPreview["msg_type"] != "text" || finalPreview["captcha_extracted"] != true ||
		finalPreview["content"] != "556677\n\n\n您的验证码是 556677" {
		t.Fatalf("验证码预览不正确: %+v", finalPreview)
	}

	// 复制规则。
	resp, data = e.do("POST", fmt.Sprintf("/api/admin/keywords/%d/duplicate", regexRuleID), nil, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("复制规则失败: %d %s", resp.StatusCode, string(data))
	}
	copied := decodeMap(t, data)["rule"].(map[string]any)
	if copied["name"] != "正则查询 副本" || int64(copied["hit_count"].(float64)) != 0 || copied["match_type"] != "regex" {
		t.Fatalf("复制规则结果不正确: %+v", copied)
	}
	// 删除副本，避免影响后续匹配（副本与正则规则同优先级，但 ID 更大且匹配内容一致，不影响结果；此处仍清理）。
	if resp, _ := e.do("DELETE", fmt.Sprintf("/api/admin/keywords/%d", int64(copied["id"].(float64))), nil, true, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("删除副本规则失败: %d", resp.StatusCode)
	}

	// 自动回复设置：默认值、非法静默时段、合法保存。
	settingsPath := fmt.Sprintf("/api/admin/bots/%d/auto-reply-settings", bot.ID)
	resp, data = e.do("GET", settingsPath, nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读取自动回复设置失败: %d %s", resp.StatusCode, string(data))
	}
	settings := decodeMap(t, data)["settings"].(map[string]any)
	if settings["enabled"] != true || int(settings["max_replies_per_hour_per_sender"].(float64)) != 20 || settings["quiet_start"] != "" {
		t.Fatalf("自动回复设置默认值不正确: %+v", settings)
	}
	resp, _ = e.do("PUT", settingsPath, map[string]any{"quiet_start": "23:00"}, true, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("只填静默开始时间应 400，实际 %d", resp.StatusCode)
	}
	resp, _ = e.do("PUT", settingsPath, map[string]any{"quiet_start": "25:00", "quiet_end": "07:00"}, true, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("非法静默时间应 400，实际 %d", resp.StatusCode)
	}
	resp, data = e.do("PUT", settingsPath, map[string]any{"quiet_start": "23:00", "quiet_end": "07:00", "max_replies_per_hour_per_sender": 5}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("保存自动回复设置失败: %d %s", resp.StatusCode, string(data))
	}
	if got := decodeMap(t, data)["settings"].(map[string]any); got["quiet_start"] != "23:00" || got["quiet_end"] != "07:00" || int(got["max_replies_per_hour_per_sender"].(float64)) != 5 {
		t.Fatalf("保存后的设置不正确: %+v", got)
	}
	// 恢复默认设置，避免影响后续用例。
	e.do("PUT", settingsPath, map[string]any{"quiet_start": "", "quiet_end": "", "max_replies_per_hour_per_sender": 20}, true, nil)

	// 集成：正则匹配 + 模板渲染 + 自动回复。
	beforeEvents := eventCount()
	v31Simulate(t, e, "alice", "查询 abc", "")
	wantAlice := "查询结果：abc（alice/正则查询/notify）"
	waitFor(t, 3*time.Second, "alice 收到正则规则回复", func() bool {
		m := v31FindReply(t, e, bot.ID, "alice", wantAlice)
		return m != nil && m.Status == "sent"
	})
	waitFor(t, 3*time.Second, "正则规则事件送达", func() bool { return eventCount() > beforeEvents })
	evMu.Lock()
	lastEvent := events[len(events)-1]
	evMu.Unlock()
	autoReply, _ := lastEvent["auto_reply"].(map[string]any)
	if autoReply == nil || int64(autoReply["rule_id"].(float64)) != regexRuleID || autoReply["ok"] != true {
		t.Fatalf("事件 auto_reply 摘要不正确: %+v", lastEvent)
	}
	if payload := v31SendPayload(e); payload["msgtype"] != "text" {
		t.Fatalf("正则规则回复应为 text 消息: %+v", payload)
	}
	// 命中统计异步更新。
	waitFor(t, 3*time.Second, "规则命中统计更新", func() bool {
		resp, data := e.do("GET", botPath, nil, false, nil)
		if resp.StatusCode != http.StatusOK {
			return false
		}
		for _, raw := range decodeMap(t, data)["rules"].([]any) {
			item := raw.(map[string]any)
			if int64(item["id"].(float64)) == regexRuleID {
				lastError, _ := item["last_error"].(string)
				return item["hit_count"].(float64) >= 1 && item["last_hit_at"] != "" &&
					item["last_reply_status"] == "sent" && lastError == ""
			}
		}
		return false
	})

	// 集成：任意消息兜底（Markdown 无验证码保持 markdown）。
	v31Simulate(t, e, "bob", "随便说说", "")
	waitFor(t, 3*time.Second, "bob 收到默认回复", func() bool {
		m := v31FindReply(t, e, bot.ID, "bob", "**默认回复** 随便说说")
		return m != nil && m.Status == "sent" && m.MsgType == "markdown"
	})
	if payload := v31SendPayload(e); payload["msgtype"] != "markdown" {
		t.Fatalf("普通 Markdown 回复应保持 markdown: %+v", payload)
	}

	// 等待前两条入站消息（alice、bob）的事件全部送达，避免异步投递干扰后续计数。
	waitFor(t, 3*time.Second, "前两条入站事件送达", func() bool { return eventCount() >= 2 })

	// 集成：规则关闭转发后，命中该规则时不创建 webhook 投递，但消息仍存档。
	eventsBeforeSecret := eventCount()
	v31Simulate(t, e, "carol", "内部指令", "")
	waitFor(t, 3*time.Second, "carol 收到静默规则回复", func() bool {
		m := v31FindReply(t, e, bot.ID, "carol", "已静默处理")
		return m != nil && m.Status == "sent"
	})
	time.Sleep(250 * time.Millisecond)
	if eventCount() != eventsBeforeSecret {
		t.Fatalf("forward_webhook=false 的规则不应转发事件，事件数 %d -> %d", eventsBeforeSecret, eventCount())
	}
	lastInbound, err := e.st.LastInboundMessageForBot(bot.ID)
	if err != nil || lastInbound.Sender != "carol" || lastInbound.Content != "内部指令" {
		t.Fatalf("抑制转发时入站消息仍应存档: %+v err=%v", lastInbound, err)
	}

	// 集成：图片触发规则回复链接卡片。
	v31Simulate(t, e, "dave", "", "image")
	waitFor(t, 3*time.Second, "dave 收到图片规则链接卡片", func() bool {
		m := v31FindReply(t, e, bot.ID, "dave", "图片 [图片]")
		return m != nil && m.Status == "sent" && m.MsgType == "textcard"
	})
	cardPayload := v31SendPayload(e)
	card, _ := cardPayload["textcard"].(map[string]any)
	if cardPayload["msgtype"] != "textcard" || card == nil || card["title"] != "图片 [图片]" || card["description"] != "来自 dave" || card["url"] != "https://example.com/pic" || card["btntxt"] != "查看" {
		t.Fatalf("图片触发链接卡片发送内容不正确: %+v", cardPayload)
	}

	// 集成：验证码自动回复强制纯文本重排。
	wantCaptcha := "556677\n\n\n您的验证码是 556677"
	v31Simulate(t, e, "erin", "验证码是什么", "")
	waitFor(t, 3*time.Second, "erin 收到验证码重排回复", func() bool {
		m := v31FindReply(t, e, bot.ID, "erin", wantCaptcha)
		return m != nil && m.Status == "sent" && m.MsgType == "text"
	})
	captchaPayload := v31SendPayload(e)
	textBody, _ := captchaPayload["text"].(map[string]any)
	if captchaPayload["msgtype"] != "text" || textBody == nil || textBody["content"] != wantCaptcha {
		t.Fatalf("验证码回复应先验证码、空两行、再原文且为纯文本: %+v", captchaPayload)
	}
	erinReply := v31FindReply(t, e, bot.ID, "erin", wantCaptcha)
	var extraMap map[string]any
	_ = json.Unmarshal([]byte(erinReply.Extra), &extraMap)
	if extraMap["captcha_extracted"] != true {
		t.Fatalf("验证码回复应记录 captcha_extracted=true: %s", erinReply.Extra)
	}

	// 静默时段：覆盖当前东八区时间时不自动回复。
	localNow := time.Now().In(time.FixedZone("Asia/Shanghai", 8*3600))
	quietStart := localNow.Add(-1 * time.Hour).Format("15:04")
	quietEnd := localNow.Add(1 * time.Hour).Format("15:04")
	resp, data = e.do("PUT", settingsPath, map[string]any{"quiet_start": quietStart, "quiet_end": quietEnd}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("设置静默时段失败: %d %s", resp.StatusCode, string(data))
	}
	v31Simulate(t, e, "frank", "查询 1", "")
	waitFor(t, 3*time.Second, "静默期入站消息存档", func() bool {
		m, err := e.st.LastInboundMessageForBot(bot.ID)
		return err == nil && m.Sender == "frank"
	})
	time.Sleep(250 * time.Millisecond)
	if replies := v31KeywordReplies(t, e, bot.ID); len(filterRepliesBySender(replies, "frank")) != 0 {
		t.Fatalf("静默时段内不应自动回复 frank")
	}
	e.do("PUT", settingsPath, map[string]any{"quiet_start": "", "quiet_end": ""}, true, nil)

	// 单发送者每小时限频：上限 1 时第二个问题不再回复。
	resp, data = e.do("PUT", settingsPath, map[string]any{"max_replies_per_hour_per_sender": 1}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("设置限频失败: %d %s", resp.StatusCode, string(data))
	}
	v31Simulate(t, e, "grace", "查询 1", "")
	waitFor(t, 3*time.Second, "grace 第一条收到回复", func() bool {
		m := v31FindReply(t, e, bot.ID, "grace", "查询结果：1（grace/正则查询/notify）")
		return m != nil && m.Status == "sent"
	})
	v31Simulate(t, e, "grace", "查询 2", "")
	waitFor(t, 3*time.Second, "grace 第二条入站存档", func() bool {
		m, err := e.st.LastInboundMessageForBot(bot.ID)
		return err == nil && m.Sender == "grace" && m.Content == "查询 2"
	})
	time.Sleep(250 * time.Millisecond)
	if replies := filterRepliesBySender(v31KeywordReplies(t, e, bot.ID), "grace"); len(replies) != 1 {
		t.Fatalf("单人限频为 1 时应有 1 条回复，实际 %d", len(replies))
	}
	e.do("PUT", settingsPath, map[string]any{"max_replies_per_hour_per_sender": 20}, true, nil)

	// 总开关关闭：不自动回复。
	resp, data = e.do("PUT", settingsPath, map[string]any{"enabled": false}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("关闭自动回复失败: %d %s", resp.StatusCode, string(data))
	}
	v31Simulate(t, e, "heidi", "查询 9", "")
	waitFor(t, 3*time.Second, "关闭总开关后入站存档", func() bool {
		m, err := e.st.LastInboundMessageForBot(bot.ID)
		return err == nil && m.Sender == "heidi"
	})
	time.Sleep(250 * time.Millisecond)
	if replies := filterRepliesBySender(v31KeywordReplies(t, e, bot.ID), "heidi"); len(replies) != 0 {
		t.Fatalf("总开关关闭时不应自动回复")
	}
	e.do("PUT", settingsPath, map[string]any{"enabled": true}, true, nil)

	// 部分更新保留新字段；另验证规则可整体编辑。
	resp, data = e.do("PUT", fmt.Sprintf("/api/admin/keywords/%d", regexRuleID), map[string]any{"priority": 11}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("部分更新规则失败: %d %s", resp.StatusCode, string(data))
	}
	updated := decodeMap(t, data)["rule"].(map[string]any)
	if int(updated["priority"].(float64)) != 11 || updated["reply_content"] != "查询结果：{{match1}}（{{sender}}/{{rule}}/{{bot_route}}）" || updated["forward_webhook"] != true {
		t.Fatalf("部分更新不应丢失其他字段: %+v", updated)
	}
	_ = secretRuleID
	_ = captchaRule
}

// filterRepliesBySender 过滤指定发送者的出站消息。
func filterRepliesBySender(list []store.Message, sender string) []store.Message {
	out := make([]store.Message, 0)
	for _, m := range list {
		if m.Sender == sender {
			out = append(out, m)
		}
	}
	return out
}

// TestV31CaptchaOutgoingAndExport 覆盖所有出站链路的验证码提取、机器人开关与 v2 导出/导入（含 v1 兼容）。
func TestV31CaptchaOutgoingAndExport(t *testing.T) {
	e := newTestEnv(t, true)
	e.setupAdmin("admin", "AdminPass!2026")
	_, sendKey := e.configureBot()
	bot, err := e.st.GetDefaultBot()
	if err != nil {
		t.Fatalf("读取默认机器人失败: %v", err)
	}
	if !bot.CaptchaExtractEnabled {
		t.Fatal("默认机器人应默认开启验证码提取")
	}
	resp, data := e.do("GET", "/api/admin/bots", nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("查询机器人列表失败: %d", resp.StatusCode)
	}
	botsList := decodeMap(t, data)["bots"].([]any)
	if len(botsList) != 1 || botsList[0].(map[string]any)["captcha_extract_enabled"] != true {
		t.Fatalf("机器人列表应返回 captcha_extract_enabled=true: %v", botsList)
	}

	const rawCaptcha = "【测试】您的验证码是 473208，请勿泄露。"
	const formattedCaptcha = "473208\n\n\n" + rawCaptcha

	// 1) /api/v1/send：Markdown 含验证码被强制转为纯文本并重排。
	resp, data = e.do("POST", "/api/v1/send", map[string]any{"msg_type": "markdown", "msg": rawCaptcha}, false, map[string]string{"Authorization": "Bearer " + sendKey})
	if resp.StatusCode != http.StatusOK || decodeMap(t, data)["errcode"].(float64) != 0 {
		t.Fatalf("API 推送失败: %d %s", resp.StatusCode, string(data))
	}
	payload := v31SendPayload(e)
	if payload["msgtype"] != "text" {
		t.Fatalf("含验证码的 Markdown 应强制为 text: %+v", payload)
	}
	if textBody, _ := payload["text"].(map[string]any); textBody == nil || textBody["content"] != formattedCaptcha {
		t.Fatalf("重排后的文本不正确: %+v", payload)
	}
	outList, _, err := e.st.ListMessages(store.MessageFilter{Page: 1, Size: 50, Direction: "out", BotID: bot.ID})
	if err != nil || len(outList) == 0 {
		t.Fatalf("查询出站消息失败: %v", err)
	}
	latest := outList[0]
	if latest.MsgType != "text" || latest.Content != formattedCaptcha || !strings.Contains(latest.Extra, `"captcha_extracted":true`) {
		t.Fatalf("出站消息应记录最终纯文本与 captcha_extracted: %+v", latest)
	}

	// 2) 不含验证码的 Markdown 保持原样。
	resp, data = e.do("POST", "/api/v1/send", map[string]any{"msg_type": "markdown", "msg": "**加粗** 正常消息"}, false, map[string]string{"Authorization": "Bearer " + sendKey})
	if resp.StatusCode != http.StatusOK || decodeMap(t, data)["errcode"].(float64) != 0 {
		t.Fatalf("普通 Markdown 推送失败: %d %s", resp.StatusCode, string(data))
	}
	if payload = v31SendPayload(e); payload["msgtype"] != "markdown" {
		t.Fatalf("不含验证码的 Markdown 应保持 markdown: %+v", payload)
	}

	// 3) 兼容 /notify 推送：含验证码同样重排。
	resp, data = e.do("GET", "/notify?sendkey="+url.QueryEscape(sendKey)+"&msg_type=markdown&msg="+url.QueryEscape("您的验证码：112233，请查收"), nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("兼容推送失败: %d %s", resp.StatusCode, string(data))
	}
	if payload = v31SendPayload(e); payload["msgtype"] != "text" {
		t.Fatalf("/notify 含验证码应强制 text: %+v", payload)
	}

	// 4) 管理页测试发送：含验证码同样重排。
	resp, data = e.do("POST", "/api/admin/bot/test-send", map[string]any{"msg_type": "text", "msg": "验证码是 778899，请勿泄露"}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("测试发送失败: %d %s", resp.StatusCode, string(data))
	}
	if payload = v31SendPayload(e); payload["msgtype"] != "text" {
		t.Fatalf("测试发送应为 text: %+v", payload)
	}
	if textBody, _ := payload["text"].(map[string]any); textBody == nil || textBody["content"] != "778899\n\n\n验证码是 778899，请勿泄露" {
		t.Fatalf("测试发送重排内容不正确: %+v", payload)
	}

	// 5) 关闭机器人验证码提取后：Markdown 保持原样；仅改名称不覆盖该开关。
	resp, data = e.do("PUT", "/api/admin/bot", map[string]any{"captcha_extract_enabled": false}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("关闭验证码提取失败: %d %s", resp.StatusCode, string(data))
	}
	resp, data = e.do("POST", "/api/v1/send", map[string]any{"msg_type": "markdown", "msg": rawCaptcha}, false, map[string]string{"Authorization": "Bearer " + sendKey})
	if resp.StatusCode != http.StatusOK || decodeMap(t, data)["errcode"].(float64) != 0 {
		t.Fatalf("关闭开关后推送失败: %d %s", resp.StatusCode, string(data))
	}
	if payload = v31SendPayload(e); payload["msgtype"] != "markdown" {
		t.Fatalf("关闭验证码提取后应保持 markdown: %+v", payload)
	}
	resp, data = e.do("PUT", "/api/admin/bot", map[string]any{"name": "改名测试"}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("只改名称失败: %d %s", resp.StatusCode, string(data))
	}
	updatedBot, err := e.st.GetDefaultBot()
	if err != nil || updatedBot.CaptchaExtractEnabled {
		t.Fatalf("未传 captcha_extract_enabled 时应保持关闭: %+v err=%v", updatedBot, err)
	}
	// 重新开启，供导出验证使用（导出时保持开启）。
	resp, _ = e.do("PUT", "/api/admin/bot", map[string]any{"captcha_extract_enabled": true}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("重新开启验证码提取失败: %d", resp.StatusCode)
	}

	// 6) 导出 v2：包含验证码开关、自动回复设置与新规则字段。
	resp, data = e.do("POST", fmt.Sprintf("/api/admin/bots/%d/keywords", bot.ID), map[string]any{
		"name": "图片卡片", "priority": 8, "match_type": "regex", "trigger_type": "image",
		"keywords": []string{`^#(\w+)$`}, "forward_webhook": false, "reply_type": "textcard",
		"reply_title": "告警 {{match1}}", "reply_description": "描述", "reply_url": "https://example.com/a", "reply_btntxt": "查看",
	}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("创建导出用规则失败: %d %s", resp.StatusCode, string(data))
	}
	resp, data = e.do("PUT", fmt.Sprintf("/api/admin/bots/%d/auto-reply-settings", bot.ID), map[string]any{
		"enabled": false, "quiet_start": "22:00", "quiet_end": "06:00", "max_replies_per_hour_per_sender": 7,
	}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("设置导出用自动回复设置失败: %d %s", resp.StatusCode, string(data))
	}
	const exportPassword = "ExportPass!2026"
	resp, data = e.do("POST", "/api/admin/config/export", map[string]any{"password": exportPassword}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("导出配置失败: %d %s", resp.StatusCode, string(data))
	}
	envelope := string(data)
	envMap := decodeMap(t, data)
	if int(envMap["version"].(float64)) != 4 {
		t.Fatalf("导出信封版本应为 4: %v", envMap["version"])
	}
	resp, data = e.do("POST", "/api/admin/config/import/preview", map[string]any{"export_data": envelope, "password": exportPassword}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("预览 v2 导出失败: %d %s", resp.StatusCode, string(data))
	}
	summary := decodeMap(t, data)["summary"].(map[string]any)
	if int(summary["auto_reply_settings_total"].(float64)) != 1 || int(summary["rules_total"].(float64)) != 1 {
		t.Fatalf("v2 预览统计不正确: %v", summary)
	}
	// 破坏配置：关闭导出时为开启、改设置、删除规则。
	e.do("PUT", fmt.Sprintf("/api/admin/bots/%d/auto-reply-settings", bot.ID), map[string]any{
		"enabled": true, "quiet_start": "", "quiet_end": "", "max_replies_per_hour_per_sender": 20,
	}, true, nil)
	e.do("PUT", "/api/admin/bot", map[string]any{"captcha_extract_enabled": false}, true, nil)
	_, kwData := e.do("GET", fmt.Sprintf("/api/admin/bots/%d/keywords", bot.ID), nil, false, nil)
	kwList := decodeMap(t, kwData)["rules"].([]any)
	for _, raw := range kwList {
		id := int64(raw.(map[string]any)["id"].(float64))
		e.do("DELETE", fmt.Sprintf("/api/admin/keywords/%d", id), nil, true, nil)
	}
	// 合并导入恢复全部字段。
	resp, data = e.do("POST", "/api/admin/config/import", map[string]any{"export_data": envelope, "password": exportPassword, "mode": "merge"}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("合并导入 v2 失败: %d %s", resp.StatusCode, string(data))
	}
	restoredBot, err := e.st.GetDefaultBot()
	if err != nil || !restoredBot.CaptchaExtractEnabled {
		t.Fatalf("导入后应恢复验证码提取开关：%+v err=%v", restoredBot, err)
	}
	restoredSettings, err := e.st.GetAutoReplySettings(bot.ID)
	if err != nil || restoredSettings.Enabled || restoredSettings.QuietStart != "22:00" || restoredSettings.QuietEnd != "06:00" || restoredSettings.MaxRepliesPerHourPerSender != 7 {
		t.Fatalf("导入后应恢复自动回复设置: %+v err=%v", restoredSettings, err)
	}
	restoredRules, err := e.st.ListKeywordRules(bot.ID)
	if err != nil || len(restoredRules) != 1 {
		t.Fatalf("导入后应恢复 1 条规则: len=%d err=%v", len(restoredRules), err)
	}
	rr := restoredRules[0]
	if rr.MatchType != "regex" || rr.TriggerType != "image" || rr.ForwardWebhook || rr.ReplyType != "textcard" ||
		rr.ReplyTitle != "告警 {{match1}}" || rr.ReplyURL != "https://example.com/a" || rr.ReplyBtnTxt != "查看" {
		t.Fatalf("导入后规则新字段未正确恢复: %+v", rr)
	}

	// 7) v1 导出文件兼容导入：缺失新字段时使用默认值（验证码开关开启、触发类型 text、转发开启）。
	v1Payload := exportPayload{
		ExportedAt: time.Now().UTC().Format(time.RFC3339),
		Bots: []exportBot{{
			Name: "旧版机器人", RouteSuffix: "oldv1", CorpID: "wwold", CorpSecret: "secret", AgentID: 1000001,
			Enabled: true,
			KeywordRules: []exportKeywordRule{{
				Name: "旧帮助", Enabled: true, Priority: 10, MatchType: "contains", CaseInsensitive: true,
				Keywords: []string{"帮助"}, ReplyType: "text", ReplyContent: "旧帮助内容", CooldownSec: 3,
			}},
		}},
		Settings: map[string]string{},
	}
	v1Envelope := encryptExportEnvelopeV1ForTest(t, &v1Payload, exportPassword)
	resp, data = e.do("POST", "/api/admin/config/import", map[string]any{"export_data": v1Envelope, "password": exportPassword, "mode": "merge"}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("导入 v1 导出文件失败: %d %s", resp.StatusCode, string(data))
	}
	oldBot, err := e.st.GetBotByRoute("oldv1")
	if err != nil {
		t.Fatalf("v1 导入后应创建机器人 oldv1: %v", err)
	}
	if !oldBot.CaptchaExtractEnabled {
		t.Fatal("v1 导入的机器人验证码提取开关应默认开启")
	}
	oldSettings, err := e.st.GetAutoReplySettings(oldBot.ID)
	if err != nil || !oldSettings.Enabled || oldSettings.MaxRepliesPerHourPerSender != 20 {
		t.Fatalf("v1 导入机器人自动回复设置应为默认值: %+v err=%v", oldSettings, err)
	}
	oldRules, err := e.st.ListKeywordRules(oldBot.ID)
	if err != nil || len(oldRules) != 1 {
		t.Fatalf("v1 导入规则数量不正确: len=%d err=%v", len(oldRules), err)
	}
	if oldRules[0].TriggerType != "text" || !oldRules[0].ForwardWebhook || oldRules[0].ReplyContent != "旧帮助内容" {
		t.Fatalf("v1 导入规则默认值不正确: %+v", oldRules[0])
	}
}

// encryptExportEnvelopeV1ForTest 使用 v1 附加认证数据（wecom-notice-export:v1）构造旧版导出信封，用于兼容性测试。
//
// 参数：payload 为明文配置；password 为导出密码。
// 返回值：v1 导出信封 JSON 字符串。
func encryptExportEnvelopeV1ForTest(t *testing.T, payload *exportPayload, password string) string {
	t.Helper()
	plain, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("序列化 v1 配置失败: %v", err)
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		t.Fatalf("生成盐失败: %v", err)
	}
	key, err := scrypt.Key([]byte(password), salt, 32768, 8, 1, 32)
	if err != nil {
		t.Fatalf("派生密钥失败: %v", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatalf("创建 AES 失败: %v", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatalf("创建 GCM 失败: %v", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		t.Fatalf("生成 nonce 失败: %v", err)
	}
	ciphertext := gcm.Seal(nil, nonce, plain, []byte("wecom-notice-export:v1"))
	env := exportEnvelope{
		Format: exportFormatName, Version: 1, ExportedAt: payload.ExportedAt, KDF: "scrypt",
		Salt: base64.StdEncoding.EncodeToString(salt), Cipher: "aes-256-gcm",
		Nonce: base64.StdEncoding.EncodeToString(nonce), Ciphertext: base64.StdEncoding.EncodeToString(ciphertext),
	}
	raw, err := json.Marshal(env)
	if err != nil {
		t.Fatalf("序列化 v1 信封失败: %v", err)
	}
	return string(raw)
}
