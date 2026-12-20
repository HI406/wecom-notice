package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"wecom-notice/internal/store"
)

// fakeOpenAI 是集成测试用的可编程 OpenAI 兼容服务端。
type fakeOpenAI struct {
	mu       sync.Mutex
	calls    int
	requests []map[string]any
	auths    []string
	fn       func(messages []map[string]any) (int, string)
}

// newFakeOpenAI 创建并启动假 AI 服务。
func newFakeOpenAI(t *testing.T) (*fakeOpenAI, *httptest.Server) {
	t.Helper()
	f := &fakeOpenAI{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var req map[string]any
		_ = json.Unmarshal(raw, &req)
		msgs := make([]map[string]any, 0)
		if list, ok := req["messages"].([]any); ok {
			for _, item := range list {
				if m, ok := item.(map[string]any); ok {
					msgs = append(msgs, m)
				}
			}
		}
		f.mu.Lock()
		f.calls++
		f.requests = append(f.requests, req)
		f.auths = append(f.auths, r.Header.Get("Authorization"))
		fn := f.fn
		f.mu.Unlock()
		status, body := http.StatusOK, fakeAISuccessBody("默认AI回复")
		if fn != nil {
			status, body = fn(msgs)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return f, srv
}

// fakeAISuccessBody 构造成功的 Chat Completions 响应体。
func fakeAISuccessBody(content string) string {
	raw, _ := json.Marshal(map[string]any{
		"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": content}}},
		"usage":   map[string]any{"prompt_tokens": 21, "completion_tokens": 9, "total_tokens": 30},
	})
	return string(raw)
}

// setFn 设置假服务的响应函数。
func (f *fakeOpenAI) setFn(fn func(messages []map[string]any) (int, string)) {
	f.mu.Lock()
	f.fn = fn
	f.mu.Unlock()
}

// reset 清空请求记录并恢复默认成功响应。
func (f *fakeOpenAI) reset() {
	f.mu.Lock()
	f.calls = 0
	f.requests = nil
	f.auths = nil
	f.fn = nil
	f.mu.Unlock()
}

// callCount 返回假服务收到的请求次数。
func (f *fakeOpenAI) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// lastRequest 返回最近一次请求体与 Authorization 头。
func (f *fakeOpenAI) lastRequest() (map[string]any, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) == 0 {
		return nil, ""
	}
	return f.requests[len(f.requests)-1], f.auths[len(f.auths)-1]
}

// saveFakeAISettings 通过管理 API 保存启用状态的 AI 设置。
func saveFakeAISettings(t *testing.T, e *testEnv, baseURL, model, apiKey string, dailyLimit int) {
	t.Helper()
	resp, data := e.do("PUT", "/api/admin/ai/settings", map[string]any{
		"enabled": true, "consent": true, "base_url": baseURL, "model": model, "api_key": apiKey,
		"timeout_sec": 5, "max_tokens": 256, "daily_limit": dailyLimit,
	}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("保存 AI 设置失败: %d %s", resp.StatusCode, string(data))
	}
}

// createAIKeywordRule 创建一条带 AI 配置的关键词规则并返回规则 ID。
func createAIKeywordRule(t *testing.T, e *testEnv, botID int64, payload map[string]any) int64 {
	t.Helper()
	if _, exists := payload["cooldown_sec"]; !exists {
		payload["cooldown_sec"] = 0
	}
	resp, data := e.do("POST", fmt.Sprintf("/api/admin/bots/%d/keywords", botID), payload, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("创建 AI 规则失败: %d %s", resp.StatusCode, string(data))
	}
	rule := decodeMap(t, data)["rule"].(map[string]any)
	return int64(rule["id"].(float64))
}

// v35KeywordRepliesBySender 返回指定发送者的自动回复出站消息（最新在前）。
func v35KeywordRepliesBySender(t *testing.T, e *testEnv, botID int64, sender string) []store.Message {
	t.Helper()
	list := v31KeywordReplies(t, e, botID)
	out := make([]store.Message, 0)
	for _, m := range list {
		if m.Sender == sender {
			out = append(out, m)
		}
	}
	return out
}

// v35WaitReply 等待指定发送者出现满足条件的自动回复消息并返回其副本。
func v35WaitReply(t *testing.T, e *testEnv, botID int64, sender string, timeout time.Duration, desc string, match func(store.Message) bool) store.Message {
	t.Helper()
	var found store.Message
	waitFor(t, timeout, desc, func() bool {
		for _, m := range v35KeywordRepliesBySender(t, e, botID, sender) {
			if match(m) {
				found = m
				return true
			}
		}
		return false
	})
	return found
}

// TestV35AISettingsSummaryAndExport 覆盖 AI 设置加密与校验、测试连接、用量、管理员手动摘要、权限与导出 v4。
func TestV35AISettingsSummaryAndExport(t *testing.T) {
	e := newTestEnv(t, true)
	e.setupAdmin("admin", "AdminPass!2026")
	_, _ = e.configureBot()
	bot, err := e.st.GetDefaultBot()
	if err != nil {
		t.Fatalf("读取默认机器人失败: %v", err)
	}
	fake, fakeSrv := newFakeOpenAI(t)
	const secretKey = "sk-integration-secret-123456"

	// 1) 默认设置：关闭、未同意、Key 未配置，不回显任何密钥字段。
	resp, data := e.do("GET", "/api/admin/ai/settings", nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读取 AI 设置失败: %d %s", resp.StatusCode, string(data))
	}
	if strings.Contains(string(data), "sk-") || strings.Contains(string(data), "api_key_enc") {
		t.Fatalf("AI 设置响应不应包含密钥信息: %s", string(data))
	}
	defSettings := decodeMap(t, data)["settings"].(map[string]any)
	if defSettings["enabled"] != false || defSettings["api_key_configured"] != false || defSettings["base_url"] != store.DefaultAIBaseURL || defSettings["model"] != store.DefaultAIModel {
		t.Fatalf("AI 设置默认值不正确: %+v", defSettings)
	}

	// 2) 非法参数校验。
	badCases := []map[string]any{
		{"enabled": true, "consent": false, "base_url": fakeSrv.URL, "model": "m", "api_key": secretKey, "timeout_sec": 5, "max_tokens": 256, "daily_limit": 50},
		{"enabled": true, "consent": true, "base_url": fakeSrv.URL, "model": "m", "timeout_sec": 5, "max_tokens": 256, "daily_limit": 50},
		{"enabled": false, "consent": true, "base_url": "ftp://example.com/v1", "model": "m", "timeout_sec": 5, "max_tokens": 256, "daily_limit": 50},
		{"enabled": false, "consent": true, "base_url": fakeSrv.URL, "model": "m", "timeout_sec": 0, "max_tokens": 256, "daily_limit": 50},
		{"enabled": false, "consent": true, "base_url": fakeSrv.URL, "model": "m", "timeout_sec": 5, "max_tokens": 10, "daily_limit": 50},
		{"enabled": false, "consent": true, "base_url": fakeSrv.URL, "model": "m", "timeout_sec": 5, "max_tokens": 256, "daily_limit": -1},
		{"enabled": false, "consent": true, "base_url": fakeSrv.URL, "model": "bad model", "timeout_sec": 5, "max_tokens": 256, "daily_limit": 50},
	}
	for i, body := range badCases {
		resp, _ = e.do("PUT", "/api/admin/ai/settings", body, true, nil)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("非法 AI 设置第 %d 组应返回 400，实际 %d", i+1, resp.StatusCode)
		}
	}

	// 3) 保存合法设置：Key 加密存储且不回显。
	resp, data = e.do("PUT", "/api/admin/ai/settings", map[string]any{
		"enabled": true, "consent": true, "base_url": fakeSrv.URL, "model": "fake-model", "api_key": secretKey,
		"timeout_sec": 5, "max_tokens": 256, "daily_limit": 50,
	}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("保存 AI 设置失败: %d %s", resp.StatusCode, string(data))
	}
	if strings.Contains(string(data), secretKey) {
		t.Fatalf("保存响应泄露了 API Key: %s", string(data))
	}
	saved := decodeMap(t, data)["settings"].(map[string]any)
	if saved["enabled"] != true || saved["consent"] != true || saved["api_key_configured"] != true || saved["base_url"] != fakeSrv.URL {
		t.Fatalf("保存后的设置不正确: %+v", saved)
	}
	dbSettings, err := e.st.GetAISettings()
	if err != nil || dbSettings.APIKeyEnc == "" || dbSettings.APIKeyEnc == secretKey || strings.Contains(dbSettings.APIKeyEnc, secretKey) {
		t.Fatalf("API Key 应加密保存: %+v err=%v", dbSettings, err)
	}
	_, getData := e.do("GET", "/api/admin/ai/settings", nil, false, nil)
	if strings.Contains(string(getData), secretKey) || strings.Contains(string(getData), dbSettings.APIKeyEnc) {
		t.Fatalf("读取设置响应泄露了 API Key 或密文: %s", string(getData))
	}

	// 4) 测试连接：固定短提示词，计入用量；上游 500 返回安全错误。
	resp, data = e.do("POST", "/api/admin/ai/test", nil, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("测试连接失败: %d %s", resp.StatusCode, string(data))
	}
	testResp := decodeMap(t, data)
	if testResp["ok"] != true || testResp["model"] != "fake-model" {
		t.Fatalf("测试连接响应不正确: %+v", testResp)
	}
	if fake.callCount() != 1 {
		t.Fatalf("测试连接应调用一次上游，实际 %d", fake.callCount())
	}
	reqBody, auth := fake.lastRequest()
	if auth != "Bearer "+secretKey {
		t.Fatalf("Authorization 头不正确: %q", auth)
	}
	testMsgs, _ := reqBody["messages"].([]any)
	if len(testMsgs) != 2 || int(reqBody["max_tokens"].(float64)) != 32 {
		t.Fatalf("测试连接应使用固定短提示词: %+v", reqBody)
	}
	fake.setFn(func([]map[string]any) (int, string) { return http.StatusInternalServerError, "PROVIDER_SECRET_BODY" })
	resp, data = e.do("POST", "/api/admin/ai/test", nil, true, nil)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("上游 500 测试连接应返回 502，实际 %d %s", resp.StatusCode, string(data))
	}
	if strings.Contains(string(data), "PROVIDER_SECRET_BODY") || !strings.Contains(string(data), "HTTP 500") {
		t.Fatalf("测试连接错误信息不安全: %s", string(data))
	}
	fake.setFn(nil)

	// 5) 用量统计：今日与 7 天列表。
	resp, data = e.do("GET", "/api/admin/ai/usage", nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读取 AI 用量失败: %d %s", resp.StatusCode, string(data))
	}
	usageResp := decodeMap(t, data)
	today := usageResp["today"].(map[string]any)
	days := usageResp["days"].([]any)
	if len(days) != 7 || int(today["calls"].(float64)) < 2 || int(today["failures"].(float64)) < 1 || int(usageResp["daily_limit"].(float64)) != 50 {
		t.Fatalf("AI 用量统计不正确: %+v", usageResp)
	}

	// 6) 管理员手动摘要：仅文本消息、范围合法、返回预览文本。
	if _, err := e.st.InsertMessage(&store.Message{BotID: bot.ID, Direction: "in", MsgType: "text", Sender: "员工A", Content: "明天十点开项目评审会", Source: "wecom", Status: "ok"}); err != nil {
		t.Fatalf("插入摘要测试消息失败: %v", err)
	}
	if _, err := e.st.InsertMessage(&store.Message{BotID: bot.ID, Direction: "out", MsgType: "text", Sender: "员工A", Content: "收到，已记录", Source: "admin", Status: "sent"}); err != nil {
		t.Fatalf("插入摘要测试消息失败: %v", err)
	}
	fake.reset()
	fake.setFn(func(messages []map[string]any) (int, string) {
		return http.StatusOK, fakeAISuccessBody("摘要：明天十点开项目评审会")
	})
	resp, data = e.do("POST", "/api/admin/ai/summary", map[string]any{"range": "today", "bot_id": bot.ID}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("生成 AI 摘要失败: %d %s", resp.StatusCode, string(data))
	}
	summaryResp := decodeMap(t, data)
	if summaryResp["ok"] != true || summaryResp["text"] != "摘要：明天十点开项目评审会" || int(summaryResp["message_count"].(float64)) < 2 {
		t.Fatalf("摘要响应不正确: %+v", summaryResp)
	}
	sumReq, _ := fake.lastRequest()
	sumMsgs, _ := sumReq["messages"].([]any)
	if len(sumMsgs) != 2 {
		t.Fatalf("摘要请求消息数量不正确: %+v", sumReq["messages"])
	}
	userPrompt := sumMsgs[1].(map[string]any)["content"].(string)
	if !strings.Contains(userPrompt, "明天十点开项目评审会") || !strings.Contains(userPrompt, "收到，已记录") {
		t.Fatalf("摘要输入未包含范围内消息: %s", userPrompt)
	}
	resp, _ = e.do("POST", "/api/admin/ai/summary", map[string]any{"range": "bad"}, true, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("非法摘要范围应返回 400，实际 %d", resp.StatusCode)
	}
	resp, _ = e.do("POST", "/api/admin/ai/summary", map[string]any{"range": "today", "bot_id": 999999}, true, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("不存在的机器人摘要应返回 400，实际 %d", resp.StatusCode)
	}

	// 7) 创建带 AI 配置的规则，校验非法规则 AI 配置。
	resp, _ = e.do("POST", fmt.Sprintf("/api/admin/bots/%d/keywords", bot.ID), map[string]any{
		"name": "卡片规则", "match_type": "contains", "keywords": []string{"卡片"}, "reply_type": "textcard",
		"reply_title": "标题", "reply_url": "https://example.com", "ai": map[string]any{"enabled": true},
	}, true, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("链接卡片启用 AI 应返回 400，实际 %d", resp.StatusCode)
	}
	resp, _ = e.do("POST", fmt.Sprintf("/api/admin/bots/%d/keywords", bot.ID), map[string]any{
		"name": "上下文越界", "match_type": "contains", "keywords": []string{"越界"}, "reply_content": "x",
		"ai": map[string]any{"enabled": true, "context_messages": 25},
	}, true, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("上下文条数越界应返回 400，实际 %d", resp.StatusCode)
	}
	ruleID := createAIKeywordRule(t, e, bot.ID, map[string]any{
		"name": "AI 帮助", "priority": 10, "match_type": "contains", "keywords": []string{"aihelp"},
		"reply_content": "静态兜底", "ai": map[string]any{
			"enabled": true, "system_prompt": "你是导出测试助手", "knowledge_text": "知识：导出不含密钥",
			"context_messages": 4, "fallback_reply": "备用回复",
		},
	})
	_, kwData := e.do("GET", fmt.Sprintf("/api/admin/bots/%d/keywords", bot.ID), nil, false, nil)
	var foundAI map[string]any
	for _, raw := range decodeMap(t, kwData)["rules"].([]any) {
		item := raw.(map[string]any)
		if int64(item["id"].(float64)) == ruleID {
			foundAI, _ = item["ai"].(map[string]any)
		}
	}
	if foundAI == nil || foundAI["enabled"] != true || foundAI["system_prompt"] != "你是导出测试助手" || int(foundAI["context_messages"].(float64)) != 4 {
		t.Fatalf("规则列表应包含 AI 配置: %+v", foundAI)
	}

	// 8) 导出 v4：包含 AI 非敏感设置与规则 AI 配置，不包含 API Key；导入保留本机 Key。
	const exportPassword = "ExportPass!2026"
	resp, data = e.do("POST", "/api/admin/config/export", map[string]any{"password": exportPassword}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("导出配置失败: %d %s", resp.StatusCode, string(data))
	}
	exportEnvelopeRaw := append([]byte(nil), data...)
	var env exportEnvelope
	if err := json.Unmarshal(exportEnvelopeRaw, &env); err != nil || env.Version != 4 {
		t.Fatalf("导出信封版本应为 4: %+v err=%v", env, err)
	}
	payload, err := decryptExportEnvelope(&env, exportPassword)
	if err != nil {
		t.Fatalf("解密导出内容失败: %v", err)
	}
	plain, _ := json.Marshal(payload)
	if strings.Contains(string(plain), secretKey) || strings.Contains(string(plain), dbSettings.APIKeyEnc) {
		t.Fatalf("导出明文包含 API Key 或密文: %s", string(plain))
	}
	if payload.AISettings == nil || payload.AISettings.BaseURL != fakeSrv.URL || payload.AISettings.Model != "fake-model" ||
		payload.AISettings.TimeoutSec != 5 || payload.AISettings.MaxTokens != 256 || payload.AISettings.DailyLimit != 50 || !payload.AISettings.Enabled {
		t.Fatalf("导出 AI 非敏感设置不正确: %+v", payload.AISettings)
	}
	var exportedRuleAI *exportAIKeywordConfig
	for _, b := range payload.Bots {
		for _, r := range b.KeywordRules {
			if r.Name == "AI 帮助" {
				exportedRuleAI = r.AI
			}
		}
	}
	if exportedRuleAI == nil || !exportedRuleAI.Enabled || exportedRuleAI.SystemPrompt != "你是导出测试助手" ||
		exportedRuleAI.KnowledgeText != "知识：导出不含密钥" || exportedRuleAI.ContextMessages != 4 || exportedRuleAI.FallbackReply != "备用回复" {
		t.Fatalf("导出规则 AI 配置不正确: %+v", exportedRuleAI)
	}
	resp, data = e.do("POST", "/api/admin/config/import/preview", map[string]any{"export_data": string(exportEnvelopeRaw), "password": exportPassword}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("预览 v4 导出失败: %d %s", resp.StatusCode, string(data))
	}
	previewSummary := decodeMap(t, data)["summary"].(map[string]any)
	if previewSummary["has_ai_settings"] != true || int(previewSummary["ai_rules_total"].(float64)) < 1 {
		t.Fatalf("v4 预览摘要不正确: %+v", previewSummary)
	}
	// 修改本机 AI 设置（保留 Key）后导入，应恢复非敏感设置但保留本机 Key。
	encBefore := dbSettings.APIKeyEnc
	resp, _ = e.do("PUT", "/api/admin/ai/settings", map[string]any{
		"enabled": false, "consent": true, "base_url": fakeSrv.URL + "/changed", "model": "changed-model",
		"timeout_sec": 9, "max_tokens": 333, "daily_limit": 7,
	}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("修改 AI 设置失败: %d", resp.StatusCode)
	}
	resp, data = e.do("POST", "/api/admin/config/import", map[string]any{
		"export_data": string(exportEnvelopeRaw), "password": exportPassword, "mode": "merge",
	}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("导入 v4 配置失败: %d %s", resp.StatusCode, string(data))
	}
	afterImport, err := e.st.GetAISettings()
	if err != nil || !afterImport.Enabled || afterImport.BaseURL != fakeSrv.URL || afterImport.Model != "fake-model" ||
		afterImport.TimeoutSec != 5 || afterImport.MaxTokens != 256 || afterImport.DailyLimit != 50 {
		t.Fatalf("导入后 AI 设置未正确恢复: %+v err=%v", afterImport, err)
	}
	if afterImport.APIKeyEnc == "" || afterImport.APIKeyEnc == secretKey || afterImport.APIKeyEnc != encBefore {
		t.Fatalf("导入不应覆盖本机已保存的 API Key: configured=%v", afterImport.APIKeyConfigured)
	}

	// 9) 普通成员不能访问 AI 管理接口与摘要。
	resp, data = e.do("POST", "/api/admin/users", map[string]any{
		"username": "member1", "password": "MemberPass!2026", "role": "member", "bot_ids": []int64{bot.ID},
	}, true, nil)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("创建成员失败: %d %s", resp.StatusCode, string(data))
	}
	mc := newV34Client()
	resp, mdata := v34DoJSON(t, mc, "POST", e.baseURL+"/login", map[string]string{"username": "member1", "password": "MemberPass!2026"}, true)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("成员登录失败: %d %+v", resp.StatusCode, mdata)
	}
	for _, req := range []struct {
		method string
		path   string
		body   any
	}{
		{"GET", "/api/admin/ai/settings", nil},
		{"PUT", "/api/admin/ai/settings", map[string]any{"enabled": false}},
		{"POST", "/api/admin/ai/test", nil},
		{"GET", "/api/admin/ai/usage", nil},
		{"POST", "/api/admin/ai/summary", map[string]any{"range": "today"}},
	} {
		resp, _ = v34DoJSON(t, mc, req.method, e.baseURL+req.path, req.body, true)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("成员访问 %s %s 应返回 403，实际 %d", req.method, req.path, resp.StatusCode)
		}
	}
}

// TestV35AIReplyPipeline 覆盖 AI 自动回复：上下文、缓存、截断、失败降级、全局/规则开关与管理员摘要禁用校验。
func TestV35AIReplyPipeline(t *testing.T) {
	e := newTestEnv(t, true)
	e.setupAdmin("admin", "AdminPass!2026")
	_, _ = e.configureBot()
	bot, err := e.st.GetDefaultBot()
	if err != nil {
		t.Fatalf("读取默认机器人失败: %v", err)
	}
	// 放宽发送者限频，避免多场景触发每小时上限。
	resp, _ := e.do("PUT", fmt.Sprintf("/api/admin/bots/%d/auto-reply-settings", bot.ID), map[string]any{"enabled": true, "max_replies_per_hour_per_sender": 100}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("设置自动回复限频失败: %d", resp.StatusCode)
	}
	fake, fakeSrv := newFakeOpenAI(t)
	const secretKey = "sk-pipeline-secret-123456"
	saveFakeAISettings(t, e, fakeSrv.URL, "fake-model", secretKey, 200)

	// 历史静态规则，用于验证 AI 上下文包含同发送者历史消息与关联机器人回复。
	createAIKeywordRule(t, e, bot.ID, map[string]any{
		"name": "历史静态规则", "priority": 10, "match_type": "exact", "keywords": []string{"历史问题"}, "reply_content": "历史回复内容",
	})
	// 主 AI 规则。
	aiRuleID := createAIKeywordRule(t, e, bot.ID, map[string]any{
		"name": "AI 主规则", "priority": 20, "match_type": "contains", "keywords": []string{"aihelp"},
		"reply_content": "静态兜底内容", "ai": map[string]any{
			"enabled": true, "system_prompt": "你是测试助手", "knowledge_text": "知识：退款三天到账",
			"context_messages": 6, "fallback_reply": "备用答案",
		},
	})

	// 1) 先产生一条同发送者的历史对话与机器人回复。
	v31Simulate(t, e, "alice", "历史问题", "")
	v35WaitReply(t, e, bot.ID, "alice", 3*time.Second, "历史规则回复", func(m store.Message) bool {
		return m.Content == "历史回复内容" && m.Status == "sent"
	})

	// 2) 首次 AI 回复：系统提示词+参考知识+历史对话+当前消息；记录 extra.ai。
	fake.reset()
	fake.setFn(func(messages []map[string]any) (int, string) {
		return http.StatusOK, fakeAISuccessBody("AI回答-1")
	})
	v31Simulate(t, e, "alice", "aihelp 现在怎么办", "")
	first := v35WaitReply(t, e, bot.ID, "alice", 5*time.Second, "首次 AI 回复", func(m store.Message) bool {
		return m.Content == "AI回答-1" && m.Status == "sent"
	})
	if !strings.Contains(first.Extra, `"ai":true`) || strings.Contains(first.Extra, "ai_fallback") {
		t.Fatalf("AI 回复消息 extra 不正确: %s", first.Extra)
	}
	if fake.callCount() != 1 {
		t.Fatalf("首次 AI 回复应调用一次上游，实际 %d", fake.callCount())
	}
	reqBody, _ := fake.lastRequest()
	if reqBody["model"] != "fake-model" || int(reqBody["max_tokens"].(float64)) != 256 {
		t.Fatalf("AI 请求参数不正确: %+v", reqBody)
	}
	rawMsgs, _ := reqBody["messages"].([]any)
	roles := make([]string, 0, len(rawMsgs))
	contents := make([]string, 0, len(rawMsgs))
	for _, raw := range rawMsgs {
		m := raw.(map[string]any)
		roles = append(roles, m["role"].(string))
		contents = append(contents, m["content"].(string))
	}
	if len(rawMsgs) < 4 || roles[0] != "system" || !strings.Contains(contents[0], "你是测试助手") || !strings.Contains(contents[0], "退款三天到账") {
		t.Fatalf("系统提示词不正确: roles=%v contents=%v", roles, contents)
	}
	lastContent := contents[len(contents)-1]
	if lastContent != "aihelp 现在怎么办" {
		t.Fatalf("最后一条用户消息不正确: %q", lastContent)
	}
	joined := strings.Join(contents[1:], "\n")
	if !strings.Contains(joined, "历史问题") || !strings.Contains(joined, "历史回复内容") {
		t.Fatalf("AI 上下文应包含同发送者历史消息与机器人回复: %v", contents)
	}
	if roles[len(roles)-2] != "assistant" && len(roles) >= 2 {
		// 依赖历史回放顺序：历史问题(user)、历史回复内容(assistant)、当前问题(user)。
		foundAssistant := false
		for _, r := range roles {
			if r == "assistant" {
				foundAssistant = true
			}
		}
		if !foundAssistant {
			t.Fatalf("上下文应包含 assistant 角色: %v", roles)
		}
	}

	// 3) 相同规则+内容在 10 分钟内命中缓存：不再调用上游，extra 标记 ai_cached。
	v31Simulate(t, e, "alice", "aihelp 现在怎么办", "")
	v35WaitReply(t, e, bot.ID, "alice", 5*time.Second, "缓存 AI 回复", func(m store.Message) bool {
		return m.Content == "AI回答-1" && m.Status == "sent" && strings.Contains(m.Extra, `"ai_cached":true`)
	})
	if fake.callCount() != 1 {
		t.Fatalf("缓存命中不应再次调用上游，实际调用 %d 次", fake.callCount())
	}

	// 4) 超长 AI 回复按 2048 字节安全截断；context_messages=0 时不带历史。
	createAIKeywordRule(t, e, bot.ID, map[string]any{
		"name": "AI 长回复规则", "priority": 20, "match_type": "contains", "keywords": []string{"ailong"},
		"reply_content": "静态长回复", "forward_webhook": false,
		"ai": map[string]any{"enabled": true, "system_prompt": "", "knowledge_text": "", "context_messages": 0, "fallback_reply": ""},
	})
	fake.setFn(func(messages []map[string]any) (int, string) {
		return http.StatusOK, fakeAISuccessBody(strings.Repeat("测", 1000))
	})
	v31Simulate(t, e, "bob", "ailong 长回答", "")
	longMsg := v35WaitReply(t, e, bot.ID, "bob", 5*time.Second, "超长 AI 回复截断", func(m store.Message) bool {
		return m.Status == "sent" && strings.HasPrefix(m.Content, "测测")
	})
	if len([]byte(longMsg.Content)) > 2048 || !strings.HasPrefix(longMsg.Content, strings.Repeat("测", 10)) {
		t.Fatalf("AI 回复应按 2048 字节截断: bytes=%d", len([]byte(longMsg.Content)))
	}
	longReq, _ := fake.lastRequest()
	longMsgs, _ := longReq["messages"].([]any)
	if len(longMsgs) != 2 {
		t.Fatalf("context_messages=0 时应只发送 system 与当前消息: %d", len(longMsgs))
	}

	// 5) 上游 500：使用 fallback_reply 降级，失败原因写入消息 extra，不泄露上游响应体。
	createAIKeywordRule(t, e, bot.ID, map[string]any{
		"name": "AI 备用回复规则", "priority": 20, "match_type": "contains", "keywords": []string{"aifail"},
		"reply_content": "静态失败兜底", "forward_webhook": false,
		"ai": map[string]any{"enabled": true, "system_prompt": "s", "knowledge_text": "", "context_messages": 2, "fallback_reply": "备用答案"},
	})
	fake.setFn(func([]map[string]any) (int, string) { return http.StatusInternalServerError, "PROVIDER_SECRET_BODY" })
	v31Simulate(t, e, "carol", "aifail 测试", "")
	fbMsg := v35WaitReply(t, e, bot.ID, "carol", 5*time.Second, "fallback_reply 降级", func(m store.Message) bool {
		return m.Status == "sent" && m.Content == "备用答案"
	})
	if !strings.Contains(fbMsg.Extra, `"ai_fallback":true`) || !strings.Contains(fbMsg.Extra, "HTTP 500") || strings.Contains(fbMsg.Extra, "PROVIDER_SECRET_BODY") {
		t.Fatalf("降级消息 extra 未正确记录失败原因: %s", fbMsg.Extra)
	}

	// 6) fallback_reply 为空：降级到规则静态回复。
	createAIKeywordRule(t, e, bot.ID, map[string]any{
		"name": "AI 静态降级规则", "priority": 20, "match_type": "contains", "keywords": []string{"aistatic"},
		"reply_content": "静态回复内容", "forward_webhook": false,
		"ai": map[string]any{"enabled": true, "system_prompt": "s", "knowledge_text": "", "context_messages": 2, "fallback_reply": ""},
	})
	v31Simulate(t, e, "dave", "aistatic 测试", "")
	staticMsg := v35WaitReply(t, e, bot.ID, "dave", 5*time.Second, "静态回复降级", func(m store.Message) bool {
		return m.Status == "sent" && m.Content == "静态回复内容"
	})
	if !strings.Contains(staticMsg.Extra, `"ai_fallback":true`) || !strings.Contains(staticMsg.Extra, "HTTP 500") {
		t.Fatalf("静态降级消息 extra 不正确: %s", staticMsg.Extra)
	}

	// 7) fallback 为空且静态回复不可用（渲染超长）：消息标记 failed 并记录失败原因。
	createAIKeywordRule(t, e, bot.ID, map[string]any{
		"name": "AI 无兜底规则", "priority": 20, "match_type": "contains", "keywords": []string{"aiinvalid"},
		"reply_content": "{{content}}", "forward_webhook": false,
		"ai": map[string]any{"enabled": true, "system_prompt": "s", "knowledge_text": "", "context_messages": 0, "fallback_reply": ""},
	})
	v31Simulate(t, e, "frank", "aiinvalid "+strings.Repeat("超", 800), "")
	failMsg := v35WaitReply(t, e, bot.ID, "frank", 5*time.Second, "AI 无兜底失败记录", func(m store.Message) bool {
		return m.Status == "failed" && strings.Contains(m.Error, "AI 生成失败")
	})
	if !strings.Contains(failMsg.Error, "静态回复也不可用") || strings.Contains(failMsg.Error, "PROVIDER_SECRET_BODY") {
		t.Fatalf("失败消息错误原因不正确: %q", failMsg.Error)
	}

	// 8) 全局 AI 关闭：规则启用 AI 也回退静态回复，不再调用上游。
	fake.reset()
	fake.setFn(func([]map[string]any) (int, string) { return http.StatusOK, fakeAISuccessBody("不应使用") })
	resp, _ = e.do("PUT", "/api/admin/ai/settings", map[string]any{"enabled": false, "consent": true}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("关闭全局 AI 失败: %d", resp.StatusCode)
	}
	disabledRuleID := createAIKeywordRule(t, e, bot.ID, map[string]any{
		"name": "AI 开关规则", "priority": 20, "match_type": "contains", "keywords": []string{"aiswitch"},
		"reply_content": "静态-开关测试", "forward_webhook": false,
		"ai": map[string]any{"enabled": true, "system_prompt": "s", "knowledge_text": "", "context_messages": 2, "fallback_reply": "备用"},
	})
	v31Simulate(t, e, "erin", "aiswitch 一", "")
	v35WaitReply(t, e, bot.ID, "erin", 5*time.Second, "全局关闭走静态回复", func(m store.Message) bool {
		return m.Status == "sent" && m.Content == "静态-开关测试"
	})
	if fake.callCount() != 0 {
		t.Fatalf("全局关闭时不应调用上游，实际 %d", fake.callCount())
	}
	// 重新开启全局 AI，但关闭规则级 AI：仍走静态回复。
	saveFakeAISettings(t, e, fakeSrv.URL, "fake-model", secretKey, 200)
	resp, data := e.do("PUT", fmt.Sprintf("/api/admin/keywords/%d", disabledRuleID), map[string]any{"ai": map[string]any{"enabled": false}}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("关闭规则 AI 失败: %d %s", resp.StatusCode, string(data))
	}
	updateRule := decodeMap(t, data)["rule"].(map[string]any)
	if aiPart, _ := updateRule["ai"].(map[string]any); aiPart == nil || aiPart["enabled"] != false || aiPart["system_prompt"] != "s" {
		t.Fatalf("部分更新规则 AI 应保留其他字段: %+v", updateRule["ai"])
	}
	v31Simulate(t, e, "erin", "aiswitch 二", "")
	v35WaitReply(t, e, bot.ID, "erin", 5*time.Second, "规则关闭走静态回复", func(m store.Message) bool {
		return m.Status == "sent" && m.Content == "静态-开关测试" && strings.Contains(m.Extra, fmt.Sprintf(`"rule_id":%d`, disabledRuleID))
	})
	if fake.callCount() != 0 {
		t.Fatalf("规则关闭 AI 时不应调用上游，实际 %d", fake.callCount())
	}

	// 9) 全局 AI 关闭时手动摘要应返回 400（前面的摘要测试已覆盖成功路径）。
	resp, _ = e.do("PUT", "/api/admin/ai/settings", map[string]any{"enabled": false, "consent": true}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("再次关闭全局 AI 失败: %d", resp.StatusCode)
	}
	resp, _ = e.do("POST", "/api/admin/ai/summary", map[string]any{"range": "today"}, true, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("全局关闭时摘要应返回 400，实际 %d", resp.StatusCode)
	}

	// 10) 主 AI 规则在关闭全局前的命中记录仍可查询：列表包含 AI 配置。
	_, kwData := e.do("GET", fmt.Sprintf("/api/admin/bots/%d/keywords", bot.ID), nil, false, nil)
	foundMainAI := false
	for _, raw := range decodeMap(t, kwData)["rules"].([]any) {
		item := raw.(map[string]any)
		if int64(item["id"].(float64)) == aiRuleID {
			if aiPart, _ := item["ai"].(map[string]any); aiPart != nil && aiPart["enabled"] == true {
				foundMainAI = true
			}
		}
	}
	if !foundMainAI {
		t.Fatal("主 AI 规则的 AI 配置应保留")
	}
}
