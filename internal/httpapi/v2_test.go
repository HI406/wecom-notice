package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"wecom-notice/internal/store"
	"wecom-notice/internal/wecom"
)

// testAESKey 是测试用 43 位 EncodingAESKey（编码自 32 字节固定内容）。
const testAESKey = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY"

// createSecondBot 通过管理 API 创建第二个机器人，并生成回调凭据与 sendkey。
//
// 参数：e 为测试环境；name/route/corpid/secret 为机器人信息；agentID 为应用 ID。
// 返回值：机器人 ID、回调 Token、EncodingAESKey 与 sendkey。
func (e *testEnv) createSecondBot(name, route, corpid, secret string, agentID int64) (int64, string, string, string) {
	e.t.Helper()
	resp, data := e.do("POST", "/api/admin/bots", map[string]any{
		"name": name, "route_suffix": route, "corpid": corpid, "agentid": agentID,
		"corpsecret": secret, "touser": "@all",
	}, true, nil)
	if resp.StatusCode != http.StatusOK {
		e.t.Fatalf("创建机器人失败: %d %s", resp.StatusCode, string(data))
	}
	botView := decodeMap(e.t, data)["bot"].(map[string]any)
	id := int64(botView["id"].(float64))
	resp, data = e.do("POST", fmt.Sprintf("/api/admin/bots/%d/generate-callback", id), nil, true, nil)
	if resp.StatusCode != http.StatusOK {
		e.t.Fatalf("生成回调凭据失败: %d %s", resp.StatusCode, string(data))
	}
	cb := decodeMap(e.t, data)
	token := cb["callback_token"].(string)
	aesKey := cb["callback_aeskey"].(string)
	resp, data = e.do("POST", fmt.Sprintf("/api/admin/bots/%d/regenerate-sendkey", id), nil, true, nil)
	if resp.StatusCode != http.StatusOK {
		e.t.Fatalf("生成 sendkey 失败: %d %s", resp.StatusCode, string(data))
	}
	sendKey := decodeMap(e.t, data)["sendkey"].(string)
	return id, token, aesKey, sendKey
}

// lastPayloadCopy 返回假企业微信最后一次收到的发送请求体副本。
func (e *testEnv) lastPayloadCopy() map[string]any {
	e.fakeAPI.mu.Lock()
	defer e.fakeAPI.mu.Unlock()
	out := make(map[string]any, len(e.fakeAPI.lastPayload))
	for k, v := range e.fakeAPI.lastPayload {
		out[k] = v
	}
	return out
}

// TestMultiBotIsolationAndTokenScope 覆盖多机器人创建/验证/发送/回调隔离、Token 作用域与删除保护。
func TestMultiBotIsolationAndTokenScope(t *testing.T) {
	e := newTestEnv(t, true)
	e.setupAdmin("admin", "AdminPass!2026")
	aesKey1, _ := e.configureBot()
	defaultBot, err := e.st.GetDefaultBot()
	if err != nil {
		t.Fatalf("读取默认机器人失败: %v", err)
	}
	_ = aesKey1

	bot2ID, cbToken2, aesKey2, sendKey2 := e.createSecondBot("二号机器人", "ops", "ww2222222222222222", "fake-secret-2", 1000003)
	if bot2ID <= 0 || bot2ID == defaultBot.ID {
		t.Fatalf("第二个机器人 ID 不正确: %d", bot2ID)
	}
	// 列表应包含两个机器人。
	resp, data := e.do("GET", "/api/admin/bots", nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("查询机器人列表失败: %d %s", resp.StatusCode, string(data))
	}
	bots := decodeMap(t, data)["bots"].([]any)
	if len(bots) != 2 {
		t.Fatalf("应有 2 个机器人，实际 %d", len(bots))
	}
	// 第二个机器人验证凭据。
	resp, data = e.do("POST", fmt.Sprintf("/api/admin/bots/%d/verify", bot2ID), nil, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("验证第二个机器人失败: %d %s", resp.StatusCode, string(data))
	}
	// 第二个机器人测试发送应使用其自己的 AgentId。
	resp, data = e.do("POST", fmt.Sprintf("/api/admin/bots/%d/test-send", bot2ID), map[string]string{"msg": "来自二号机器人"}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("二号机器人测试发送失败: %d %s", resp.StatusCode, string(data))
	}
	payload := e.lastPayloadCopy()
	if payload["agentid"].(float64) != 1000003 {
		t.Fatalf("发送应使用第二个机器人的 AgentId: %+v", payload)
	}
	// 旧别名 GET /api/admin/bot 仍操作默认机器人。
	resp, data = e.do("GET", "/api/admin/bot", nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读取默认机器人失败: %d", resp.StatusCode)
	}
	if id := int64(decodeMap(t, data)["bot"].(map[string]any)["id"].(float64)); id != defaultBot.ID {
		t.Fatalf("旧别名应返回默认机器人，实际 id=%d", id)
	}
	// 旧别名 PUT 更新默认机器人名称，不影响第二个机器人。
	resp, data = e.do("PUT", "/api/admin/bot", map[string]any{"name": "默认已改名"}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("旧别名更新默认机器人失败: %d %s", resp.StatusCode, string(data))
	}
	b2, _ := e.st.GetActiveBotByID(bot2ID)
	if b2.Name != "二号机器人" {
		t.Fatalf("更新默认机器人不应影响第二个机器人: %+v", b2)
	}

	// 回调 GET 验证只记录到第二个机器人，默认机器人不受影响。
	echostr, _ := wecom.EncryptAES(aesKey2, "echo-bot2", "ww2222222222222222")
	ts := "1700000001"
	nonce := "nonce-bot2"
	sig := wecom.ComputeSignature(cbToken2, ts, nonce, echostr)
	verifyPath := fmt.Sprintf("/ops/callback?msg_signature=%s&timestamp=%s&nonce=%s&echostr=%s",
		url.QueryEscape(sig), ts, nonce, url.QueryEscape(echostr))
	resp, data = e.do("GET", verifyPath, nil, false, nil)
	if resp.StatusCode != http.StatusOK || string(data) != "echo-bot2" {
		t.Fatalf("二号机器人回调验证失败: %d %q", resp.StatusCode, string(data))
	}
	b2, _ = e.st.GetActiveBotByID(bot2ID)
	def, _ := e.st.GetDefaultBot()
	if b2.CallbackVerifiedAt == "" {
		t.Fatal("二号机器人应记录 callback_verified_at")
	}
	if def.CallbackVerifiedAt != "" {
		t.Fatal("默认机器人的 callback_verified_at 不应被二号机器人验证写入")
	}

	// 模拟微信回复给二号机器人，只进入二号机器人消息。
	resp, data = e.do("POST", "/api/dev/simulate-callback", map[string]string{"route": "ops", "from": "zoe", "content": "二号你好"}, true, nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, data)["ok"] != true {
		t.Fatalf("模拟二号机器人回调失败: %d %s", resp.StatusCode, string(data))
	}
	waitFor(t, 3*time.Second, "二号机器人入站消息入库", func() bool {
		m, err := e.st.LastInboundMessageForBot(bot2ID)
		return err == nil && m.Content == "二号你好"
	})
	if n, _ := e.st.CountAllMessagesForBot("in", defaultBot.ID); n != 0 {
		t.Fatalf("默认机器人不应收到二号机器人的入站消息，实际 %d", n)
	}
	// 管理页消息按机器人过滤。
	resp, data = e.do("GET", fmt.Sprintf("/api/admin/messages?bot_id=%d", bot2ID), nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("按机器人过滤消息失败: %d", resp.StatusCode)
	}
	if total := decodeMap(t, data)["total"].(float64); total < 1 {
		t.Fatalf("二号机器人应至少有 1 条消息，实际 %v", total)
	}
	resp, data = e.do("GET", fmt.Sprintf("/api/admin/messages?bot_id=%d", defaultBot.ID), nil, false, nil)
	if total := decodeMap(t, data)["total"].(float64); total != 0 {
		t.Fatalf("默认机器人不应有二号机器人的消息，实际 %v", total)
	}

	// API v1 发送：sendkey 自动反查所属机器人，并校验显式 bot 字段。
	resp, data = e.do("POST", "/api/v1/send", map[string]string{"msg": "二号 API 推送", "bot": "ops"}, false, map[string]string{"Authorization": "Bearer " + sendKey2})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("二号机器人 API 发送失败: %d %s", resp.StatusCode, string(data))
	}
	if m := decodeMap(t, data); m["errcode"].(float64) != 0 || m["bot"] != "ops" {
		t.Fatalf("API 发送应返回 bot=ops: %+v", m)
	}
	if payload := e.lastPayloadCopy(); payload["agentid"].(float64) != 1000003 {
		t.Fatalf("API 发送应使用二号机器人 AgentId: %+v", payload)
	}
	resp, _ = e.do("POST", "/api/v1/send", map[string]string{"msg": "不匹配", "bot": "notify"}, false, map[string]string{"Authorization": "Bearer " + sendKey2})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("bot 与 Token 不匹配应 403，实际 %d", resp.StatusCode)
	}

	// Token 作用域：绑定二号机器人的 Token 只能读二号机器人。
	resp, data = e.do("POST", "/api/admin/tokens", map[string]any{"name": "二号读取", "bot_id": bot2ID}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("创建二号机器人读取 Token 失败: %d %s", resp.StatusCode, string(data))
	}
	tokenScoped := decodeMap(t, data)["token"].(string)
	resp, data = e.do("POST", "/api/admin/tokens", map[string]string{"name": "全局读取"}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("创建全局读取 Token 失败: %d %s", resp.StatusCode, string(data))
	}
	tokenAll := decodeMap(t, data)["token"].(string)
	resp, data = e.do("GET", "/api/v1/messages", nil, false, map[string]string{"Authorization": "Bearer " + tokenScoped})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("作用域 Token 拉取失败: %d %s", resp.StatusCode, string(data))
	}
	msgs := decodeMap(t, data)["messages"].([]any)
	if len(msgs) == 0 {
		t.Fatal("作用域 Token 应能读到二号机器人历史消息")
	}
	for _, raw := range msgs {
		m := raw.(map[string]any)
		if int64(m["bot_id"].(float64)) != bot2ID || m["bot_route"] != "ops" || m["bot_name"] != "二号机器人" {
			t.Fatalf("拉取消息应带正确机器人字段: %+v", m)
		}
	}
	resp, _ = e.do("GET", "/api/v1/messages?bot=notify", nil, false, map[string]string{"Authorization": "Bearer " + tokenScoped})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("作用域 Token 指定其他机器人应 403，实际 %d", resp.StatusCode)
	}
	resp, data = e.do("GET", "/api/v1/messages?bot=ops", nil, false, map[string]string{"Authorization": "Bearer " + tokenAll})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("全局 Token 按 bot 过滤失败: %d %s", resp.StatusCode, string(data))
	}
	if len(decodeMap(t, data)["messages"].([]any)) == 0 {
		t.Fatal("全局 Token 按 bot=ops 应返回消息")
	}
	// Token 列表应带作用域信息。
	resp, data = e.do("GET", "/api/admin/tokens", nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("查询 Token 列表失败: %d", resp.StatusCode)
	}
	tokens := decodeMap(t, data)["tokens"].([]any)
	foundScoped := false
	for _, raw := range tokens {
		tok := raw.(map[string]any)
		if tok["name"] == "二号读取" {
			foundScoped = true
			if int64(tok["bot_id"].(float64)) != bot2ID || tok["bot_route"] != "ops" {
				t.Fatalf("Token 作用域字段不正确: %+v", tok)
			}
		}
	}
	if !foundScoped {
		t.Fatal("Token 列表缺少二号读取 Token")
	}

	// 删除保护：删除二号机器人成功；最后一个机器人不可删除；已删除路由不可复用。
	resp, data = e.do("DELETE", fmt.Sprintf("/api/admin/bots/%d", bot2ID), nil, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("删除二号机器人失败: %d %s", resp.StatusCode, string(data))
	}
	resp, _ = e.do("DELETE", fmt.Sprintf("/api/admin/bots/%d", defaultBot.ID), nil, true, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("删除最后一个机器人应 400，实际 %d", resp.StatusCode)
	}
	resp, data = e.do("POST", "/api/admin/bots", map[string]any{"name": "冲突路由", "route_suffix": "ops"}, true, nil)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("复用已删除路由应 409，实际 %d %s", resp.StatusCode, string(data))
	}
	resp, _ = e.do("GET", verifyPath, nil, false, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("已删除机器人回调应 404，实际 %d", resp.StatusCode)
	}
	resp, _ = e.do("POST", "/api/v1/send", map[string]string{"msg": "已删除"}, false, map[string]string{"Authorization": "Bearer " + sendKey2})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("已删除机器人的 sendkey 应 401，实际 %d", resp.StatusCode)
	}
	// 已删除机器人作用域的 Token 仍可读取历史消息。
	resp, data = e.do("GET", "/api/v1/messages", nil, false, map[string]string{"Authorization": "Bearer " + tokenScoped})
	if resp.StatusCode != http.StatusOK || len(decodeMap(t, data)["messages"].([]any)) == 0 {
		t.Fatalf("已删除机器人作用域 Token 应仍可读取历史消息: %d %s", resp.StatusCode, string(data))
	}
}

// TestKeywordAutoReply 覆盖关键词规则校验、匹配优先级、冷却、自动回复收发、webhook auto_reply 字段与增删改。
func TestKeywordAutoReply(t *testing.T) {
	e := newTestEnv(t, true)
	e.setupAdmin("admin", "AdminPass!2026")
	_, _ = e.configureBot()
	bot, _ := e.st.GetDefaultBot()

	// 启动 webhook 接收器，验证自动回复仍转发事件并带 auto_reply 摘要。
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
	eventAt := func(i int) map[string]any {
		evMu.Lock()
		defer evMu.Unlock()
		return events[i]
	}

	createRule := func(payload map[string]any) int64 {
		t.Helper()
		resp, data := e.do("POST", fmt.Sprintf("/api/admin/bots/%d/keywords", bot.ID), payload, true, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("创建关键词规则失败: %d %s", resp.StatusCode, string(data))
		}
		rule := decodeMap(t, data)["rule"].(map[string]any)
		return int64(rule["id"].(float64))
	}
	// 输入校验：缺少关键词。
	resp, _ = e.do("POST", fmt.Sprintf("/api/admin/bots/%d/keywords", bot.ID), map[string]any{"keywords": []string{"  "}, "reply_content": "x"}, true, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("空关键词应 400，实际 %d", resp.StatusCode)
	}

	ruleHelp := createRule(map[string]any{
		"name": "帮助", "priority": 10, "match_type": "exact", "case_insensitive": true,
		"keywords": []string{"Help"}, "reply_type": "text", "reply_content": "帮助内容", "cooldown_sec": 30,
	})
	ruleGeneric := createRule(map[string]any{
		"name": "通用帮助", "priority": 100, "match_type": "contains", "case_insensitive": true,
		"keywords": []string{"帮助", "help"}, "reply_type": "text", "reply_content": "通用帮助", "cooldown_sec": 3,
	})
	ruleStatus := createRule(map[string]any{
		"name": "状态", "priority": 50, "match_type": "prefix", "case_insensitive": true,
		"keywords": []string{"状态"}, "reply_type": "markdown", "reply_content": "**状态正常**", "cooldown_sec": 3,
	})

	// 列表按 priority ASC, id ASC 排序。
	resp, data = e.do("GET", fmt.Sprintf("/api/admin/bots/%d/keywords", bot.ID), nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("查询关键词列表失败: %d", resp.StatusCode)
	}
	rules := decodeMap(t, data)["rules"].([]any)
	if len(rules) != 3 {
		t.Fatalf("应有 3 条规则，实际 %d", len(rules))
	}
	wantOrder := []int64{ruleHelp, ruleStatus, ruleGeneric}
	for i, raw := range rules {
		if got := int64(raw.(map[string]any)["id"].(float64)); got != wantOrder[i] {
			t.Fatalf("规则排序不正确: 第 %d 条应为 %d，实际 %d", i, wantOrder[i], got)
		}
	}

	// 测试匹配接口：不实际发送消息。
	sendsBefore := e.fakeAPI.sendCalls
	resp, data = e.do("POST", fmt.Sprintf("/api/admin/bots/%d/keywords/test", bot.ID), map[string]string{"text": "我要帮助"}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("测试匹配失败: %d %s", resp.StatusCode, string(data))
	}
	testMatch := decodeMap(t, data)
	if testMatch["matched"] != true {
		t.Fatalf("测试匹配应命中通用帮助: %+v", testMatch)
	}
	if got := int64(testMatch["rule"].(map[string]any)["id"].(float64)); got != ruleGeneric {
		t.Fatalf("测试匹配应命中规则 %d，实际 %d", ruleGeneric, got)
	}
	if reply := testMatch["reply"].(map[string]any); reply["content"] != "通用帮助" {
		t.Fatalf("测试匹配回复内容不正确: %+v", reply)
	}
	if e.fakeAPI.sendCalls != sendsBefore {
		t.Fatal("测试匹配接口不应实际发送消息")
	}

	// 关键词回复查询辅助。
	keywordReplies := func() []store.Message {
		list, _, err := e.st.ListMessages(store.MessageFilter{Page: 1, Size: 100, Direction: "out", BotID: bot.ID})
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
	findReply := func(sender, content string) *store.Message {
		for _, m := range keywordReplies() {
			if m.Sender == sender && m.Content == content {
				copyMsg := m
				return &copyMsg
			}
		}
		return nil
	}
	simulate := func(from, content, msgType string) {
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

	// 1) 精确匹配 + 大小写不敏感：发送 "help" 命中优先级更高的规则「帮助」。
	simulate("alice", "help", "")
	waitFor(t, 3*time.Second, "alice 收到帮助自动回复", func() bool {
		m := findReply("alice", "帮助内容")
		return m != nil && m.Status == "sent"
	})
	waitFor(t, 3*time.Second, "转发事件送达", func() bool { return eventCount() >= 1 })
	aliceReply := findReply("alice", "帮助内容")
	inbound, err := e.st.LastInboundMessageForBot(bot.ID)
	if err != nil {
		t.Fatalf("读取入站消息失败: %v", err)
	}
	if aliceReply.ReplyTo != inbound.ID {
		t.Fatalf("自动回复 reply_to 应指向触发入站消息 %d，实际 %d", inbound.ID, aliceReply.ReplyTo)
	}
	ev := eventAt(0)
	if ev["event"] != "message.received" || ev["content"] != "help" {
		t.Fatalf("转发事件内容不正确: %+v", ev)
	}
	autoReply, ok := ev["auto_reply"].(map[string]any)
	if !ok {
		t.Fatalf("转发事件应包含 auto_reply 字段: %+v", ev)
	}
	if int64(autoReply["rule_id"].(float64)) != ruleHelp || autoReply["rule_name"] != "帮助" ||
		int64(autoReply["message_id"].(float64)) != aliceReply.ID || autoReply["ok"] != true {
		t.Fatalf("auto_reply 摘要不正确: %+v", autoReply)
	}

	// 2) 冷却：同一发送者 30 秒内再次发送 "help" 仍存档并转发，但不再自动回复。
	simulate("alice", "help", "")
	waitFor(t, 3*time.Second, "第二条入站送达与转发", func() bool {
		if eventCount() < 2 {
			return false
		}
		n, _ := e.st.CountAllMessagesForBot("in", bot.ID)
		return n == 2
	})
	time.Sleep(150 * time.Millisecond)
	if n := len(keywordReplies()); n != 1 {
		t.Fatalf("冷却期内不应重复自动回复，实际关键词回复 %d 条", n)
	}

	// 3) 不同发送者不受冷却影响。
	simulate("bob", "help", "")
	waitFor(t, 3*time.Second, "bob 收到帮助自动回复", func() bool {
		m := findReply("bob", "帮助内容")
		return m != nil && m.Status == "sent"
	})

	// 4) 包含匹配：发送 "我要帮助" 命中规则「通用帮助」。
	simulate("carol", "我要帮助", "")
	waitFor(t, 3*time.Second, "carol 收到通用帮助", func() bool {
		m := findReply("carol", "通用帮助")
		return m != nil && m.Status == "sent"
	})

	// 5) 前缀匹配 + Markdown 回复。
	simulate("dave", "状态怎么样", "")
	waitFor(t, 3*time.Second, "dave 收到状态回复", func() bool {
		m := findReply("dave", "**状态正常**")
		return m != nil && m.Status == "sent" && m.MsgType == "markdown"
	})

	// 6) 停用规则后不再回复；随后删除规则。
	resp, data = e.do("PUT", fmt.Sprintf("/api/admin/keywords/%d", ruleGeneric), map[string]any{"enabled": false}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("停用规则失败: %d %s", resp.StatusCode, string(data))
	}
	beforeEvents := eventCount()
	simulate("eve", "我要帮助", "")
	waitFor(t, 3*time.Second, "停用规则后仍转发事件", func() bool { return eventCount() > beforeEvents })
	time.Sleep(150 * time.Millisecond)
	if findReply("eve", "通用帮助") != nil {
		t.Fatal("停用规则后不应自动回复")
	}
	if n := len(keywordReplies()); n != 4 {
		t.Fatalf("停用规则后关键词回复应为 4 条，实际 %d", n)
	}
	resp, data = e.do("DELETE", fmt.Sprintf("/api/admin/keywords/%d", ruleGeneric), nil, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("删除规则失败: %d %s", resp.StatusCode, string(data))
	}
	resp, data = e.do("GET", fmt.Sprintf("/api/admin/bots/%d/keywords", bot.ID), nil, false, nil)
	if len(decodeMap(t, data)["rules"].([]any)) != 2 {
		t.Fatalf("删除后应剩 2 条规则: %s", string(data))
	}

	// 7) 非文本消息不触发关键词匹配。
	beforeEvents = eventCount()
	simulate("frank", "", "image")
	waitFor(t, 3*time.Second, "图片消息入库", func() bool {
		m, err := e.st.LastInboundMessageForBot(bot.ID)
		return err == nil && m.Sender == "frank" && m.MsgType == "image"
	})
	waitFor(t, 3*time.Second, "图片消息转发事件", func() bool { return eventCount() > beforeEvents })
	time.Sleep(120 * time.Millisecond)
	if n := len(keywordReplies()); n != 4 {
		t.Fatalf("非文本消息不应触发自动回复，实际关键词回复 %d 条", n)
	}

	// 成员账号不能访问关键词配置接口。
	resp, data = e.do("POST", "/api/admin/users", map[string]string{"username": "member1", "password": "MemberPass!2026", "role": "member"}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("创建成员失败: %d %s", resp.StatusCode, string(data))
	}
	e.logout()
	resp, data = e.login("member1", "MemberPass!2026")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("成员登录失败: %d %s", resp.StatusCode, string(data))
	}
	resp, _ = e.do("GET", fmt.Sprintf("/api/admin/bots/%d/keywords", bot.ID), nil, false, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("成员访问关键词规则应 403，实际 %d", resp.StatusCode)
	}
	// 成员可读取机器人精简列表与发送消息。
	resp, data = e.do("GET", "/api/admin/bots", nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("成员查询机器人选项失败: %d %s", resp.StatusCode, string(data))
	}
	memberBots := decodeMap(t, data)["bots"].([]any)
	if len(memberBots) != 1 {
		t.Fatalf("成员应能看到 1 个机器人选项，实际 %d", len(memberBots))
	}
	if _, hasSecretField := memberBots[0].(map[string]any)["has_secret"]; hasSecretField {
		t.Fatal("成员看到的机器人选项不应包含敏感配置字段")
	}
	resp, data = e.do("POST", fmt.Sprintf("/api/admin/bots/%d/test-send", bot.ID), map[string]string{"msg": "成员发送"}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("成员发送消息失败: %d %s", resp.StatusCode, string(data))
	}
}
