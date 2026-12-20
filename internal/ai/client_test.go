package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"wecom-notice/internal/secure"
	"wecom-notice/internal/store"
)

// fakeAIState 是单元测试用 OpenAI 兼容服务端的可控状态。
type fakeAIState struct {
	mu       sync.Mutex
	status   int
	body     string
	delay    time.Duration
	calls    int
	lastAuth string
	lastBody map[string]any
}

// newUnitClient 创建带临时数据库与加密盒的 AI 客户端与可控假服务。
func newUnitClient(t *testing.T, state *fakeAIState) (*Client, *store.Store, *secure.Box, *httptest.Server) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "ai.db"))
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	box, err := secure.NewBox("unit-test-secret-key")
	if err != nil {
		t.Fatalf("创建加密盒失败: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var decoded map[string]any
		_ = json.Unmarshal(raw, &decoded)
		state.mu.Lock()
		state.calls++
		state.lastAuth = r.Header.Get("Authorization")
		state.lastBody = decoded
		status, body, delay := state.status, state.body, state.delay
		state.mu.Unlock()
		if delay > 0 {
			select {
			case <-time.After(delay):
			case <-r.Context().Done():
				return
			}
		}
		if status == 0 {
			status = http.StatusOK
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(func() {
		srv.Close()
		_ = st.Close()
	})
	return New(st, box), st, box, srv
}

// saveUnitSettings 保存一份加密 API Key 的启用配置。
func saveUnitSettings(t *testing.T, st *store.Store, box *secure.Box, baseURL string, timeoutSec, dailyLimit int) {
	t.Helper()
	enc, err := box.Encrypt("sk-unit-secret-key")
	if err != nil {
		t.Fatalf("加密测试 Key 失败: %v", err)
	}
	cfg := store.DefaultAISettings()
	cfg.Enabled = true
	cfg.Consent = true
	cfg.BaseURL = baseURL
	cfg.Model = "unit-model"
	cfg.APIKeyEnc = enc
	cfg.TimeoutSec = timeoutSec
	cfg.MaxTokens = 128
	cfg.DailyLimit = dailyLimit
	if err := st.SaveAISettings(cfg); err != nil {
		t.Fatalf("保存测试 AI 设置失败: %v", err)
	}
}

// TestNormalizeBaseURLAndTruncate 校验 Base URL 规范化与 UTF-8 安全截断。
func TestNormalizeBaseURLAndTruncate(t *testing.T) {
	goodCases := map[string]string{
		"https://api.deepseek.com/v1/":                       "https://api.deepseek.com/v1",
		" https://api.deepseek.com/v1/chat/completions ":     "https://api.deepseek.com/v1",
		"http://127.0.0.1:8080/v1":                           "http://127.0.0.1:8080/v1",
		"https://example.com/openai/v1//chat/completions///": "https://example.com/openai/v1",
	}
	for input, want := range goodCases {
		got, err := NormalizeBaseURL(input)
		if err != nil || got != want {
			t.Fatalf("NormalizeBaseURL(%q) = %q, %v；期望 %q", input, got, err, want)
		}
	}
	badCases := []string{"", "ftp://example.com/v1", "https://user:pass@example.com/v1", "https://example.com/v1?x=1", "javascript:alert(1)", "https://", "not a url"}
	for _, input := range badCases {
		if _, err := NormalizeBaseURL(input); err == nil {
			t.Fatalf("NormalizeBaseURL(%q) 应返回错误", input)
		}
	}
	text := "你好世界"
	truncated := TruncateUTF8Bytes(text, 7)
	if truncated != "你好" || len([]byte(truncated)) > 7 {
		t.Fatalf("UTF-8 安全截断结果不正确: %q (%d 字节)", truncated, len([]byte(truncated)))
	}
	if TruncateUTF8Bytes("abc", 10) != "abc" || TruncateUTF8Bytes("abcdef", 3) != "abc" {
		t.Fatal("截断边界行为不正确")
	}
}

// TestChatSuccessUsageAndDailyLimit 覆盖成功调用、usage 记录、每日限额与 Key 不泄露。
func TestChatSuccessUsageAndDailyLimit(t *testing.T) {
	state := &fakeAIState{body: `{"choices":[{"message":{"content":" 你好！ "}}],"usage":{"prompt_tokens":12,"completion_tokens":7,"total_tokens":19}}`}
	client, st, box, srv := newUnitClient(t, state)
	saveUnitSettings(t, st, box, srv.URL, 5, 2)

	msgs := []Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "hello"}}
	reply, usage, err := client.Chat(context.Background(), msgs, ChatOptions{})
	if err != nil {
		t.Fatalf("Chat 应成功: %v", err)
	}
	if reply != "你好！" || usage.PromptTokens != 12 || usage.CompletionTokens != 7 || usage.TotalTokens != 19 {
		t.Fatalf("回复或用量不正确: reply=%q usage=%+v", reply, usage)
	}
	state.mu.Lock()
	auth, body, calls := state.lastAuth, state.lastBody, state.calls
	state.mu.Unlock()
	if auth != "Bearer sk-unit-secret-key" {
		t.Fatalf("Authorization 头不正确: %q", auth)
	}
	if body["model"] != "unit-model" || body["stream"] != false || int(body["max_tokens"].(float64)) != 128 {
		t.Fatalf("请求体不正确: %+v", body)
	}
	sentMsgs, _ := body["messages"].([]any)
	if len(sentMsgs) != 2 {
		t.Fatalf("请求消息数量不正确: %+v", sentMsgs)
	}
	dayUsage, err := st.GetAIUsage(DayKey(time.Now()))
	if err != nil || dayUsage.Calls != 1 || dayUsage.Failures != 0 || dayUsage.PromptTokens != 12 || dayUsage.CompletionTokens != 7 {
		t.Fatalf("用量统计不正确: %+v err=%v", dayUsage, err)
	}
	// 第二次成功，第三次触发每日限额且不再请求上游。
	if _, _, err := client.Chat(context.Background(), msgs, ChatOptions{}); err != nil {
		t.Fatalf("第二次调用应成功: %v", err)
	}
	if _, _, err := client.Chat(context.Background(), msgs, ChatOptions{}); !errors.Is(err, ErrDailyLimit) {
		t.Fatalf("第三次调用应返回 ErrDailyLimit，实际 %v", err)
	}
	state.mu.Lock()
	afterCalls := state.calls
	state.mu.Unlock()
	if afterCalls != calls+1 || calls != 1 {
		t.Fatalf("达到限额后不应再请求上游: calls=%d after=%d", calls, afterCalls)
	}
	// 设置读取与 JSON 序列化不得暴露明文 Key 或密文。
	saved, err := st.GetAISettings()
	if err != nil || !saved.APIKeyConfigured || saved.APIKeyEnc == "sk-unit-secret-key" || !strings.Contains(saved.APIKeyEnc, ":") {
		t.Fatalf("API Key 应加密保存且标记已配置: %+v err=%v", saved, err)
	}
	raw, _ := json.Marshal(saved)
	if strings.Contains(string(raw), "sk-unit-secret-key") || strings.Contains(string(raw), saved.APIKeyEnc) {
		t.Fatalf("序列化设置泄露了 API Key: %s", raw)
	}
	// 关闭 AI 后普通 Chat 返回 ErrDisabled，但测试连接可绕过开关（使用固定短提示词）。
	saved.Enabled = false
	saved.DailyLimit = 10
	if err := st.SaveAISettings(saved); err != nil {
		t.Fatalf("保存关闭设置失败: %v", err)
	}
	if _, _, err := client.Chat(context.Background(), msgs, ChatOptions{}); !errors.Is(err, ErrDisabled) {
		t.Fatalf("关闭 AI 后应返回 ErrDisabled，实际 %v", err)
	}
	if _, err := client.TestConnection(context.Background()); err != nil {
		t.Fatalf("测试连接应绕过启用开关: %v", err)
	}
	state.mu.Lock()
	testBody := state.lastBody
	state.mu.Unlock()
	testMsgs, _ := testBody["messages"].([]any)
	if len(testMsgs) != 2 || int(testBody["max_tokens"].(float64)) != defaultTestMaxTok {
		t.Fatalf("测试连接应使用固定短提示词与较小 max_tokens: %+v", testBody)
	}
}

// TestChatFailureModes 覆盖超时、HTTP 错误、非法 JSON、鉴权失败、未配置与非法 Base URL。
func TestChatFailureModes(t *testing.T) {
	msgs := []Message{{Role: "user", Content: "hi"}}

	t.Run("超时", func(t *testing.T) {
		state := &fakeAIState{body: `{"choices":[{"message":{"content":"late"}}]}`, delay: 1500 * time.Millisecond}
		client, st, box, srv := newUnitClient(t, state)
		saveUnitSettings(t, st, box, srv.URL, 1, 10)
		_, _, err := client.Chat(context.Background(), msgs, ChatOptions{})
		if err == nil || !strings.Contains(err.Error(), "超时") {
			t.Fatalf("应返回超时错误，实际 %v", err)
		}
		usage, _ := st.GetAIUsage(DayKey(time.Now()))
		if usage.Calls != 1 || usage.Failures != 1 {
			t.Fatalf("超时应记录失败用量: %+v", usage)
		}
	})

	t.Run("HTTP500不泄露响应体", func(t *testing.T) {
		state := &fakeAIState{status: http.StatusInternalServerError, body: "PROVIDER_SECRET_BODY"}
		client, st, box, srv := newUnitClient(t, state)
		saveUnitSettings(t, st, box, srv.URL, 5, 10)
		_, _, err := client.Chat(context.Background(), msgs, ChatOptions{})
		if err == nil || err.Error() != "AI 服务返回错误（HTTP 500）" || strings.Contains(err.Error(), "PROVIDER_SECRET_BODY") {
			t.Fatalf("HTTP 500 错误信息不安全: %v", err)
		}
	})

	t.Run("鉴权失败", func(t *testing.T) {
		state := &fakeAIState{status: http.StatusUnauthorized, body: `{"error":{"message":"bad key"}}`}
		client, st, box, srv := newUnitClient(t, state)
		saveUnitSettings(t, st, box, srv.URL, 5, 10)
		_, _, err := client.Chat(context.Background(), msgs, ChatOptions{})
		if err == nil || !strings.Contains(err.Error(), "鉴权失败") {
			t.Fatalf("401 应返回鉴权失败: %v", err)
		}
	})

	t.Run("非法JSON", func(t *testing.T) {
		state := &fakeAIState{body: "not-json"}
		client, st, box, srv := newUnitClient(t, state)
		saveUnitSettings(t, st, box, srv.URL, 5, 10)
		_, _, err := client.Chat(context.Background(), msgs, ChatOptions{})
		if err == nil || !strings.Contains(err.Error(), "无法解析") {
			t.Fatalf("非法 JSON 应返回解析错误: %v", err)
		}
	})

	t.Run("空回复与估算用量", func(t *testing.T) {
		state := &fakeAIState{body: `{"choices":[{"message":{"content":""}}]}`}
		client, st, box, srv := newUnitClient(t, state)
		saveUnitSettings(t, st, box, srv.URL, 5, 10)
		if _, _, err := client.Chat(context.Background(), msgs, ChatOptions{}); err == nil || !strings.Contains(err.Error(), "空内容") {
			t.Fatalf("空回复应返回错误: %v", err)
		}
		state.mu.Lock()
		state.body = `{"choices":[{"message":{"content":"估算回复"}}]}`
		state.mu.Unlock()
		_, usage, err := client.Chat(context.Background(), msgs, ChatOptions{})
		if err != nil || usage.PromptTokens <= 0 || usage.CompletionTokens <= 0 || usage.TotalTokens != usage.PromptTokens+usage.CompletionTokens {
			t.Fatalf("无 usage 时应估算 token: usage=%+v err=%v", usage, err)
		}
	})

	t.Run("未配置与非法地址", func(t *testing.T) {
		state := &fakeAIState{body: `{"choices":[{"message":{"content":"ok"}}]}`}
		client, st, box, srv := newUnitClient(t, state)
		cfg := store.DefaultAISettings()
		cfg.Enabled, cfg.Consent, cfg.BaseURL, cfg.Model = true, true, srv.URL, "m"
		if err := st.SaveAISettings(cfg); err != nil {
			t.Fatalf("保存设置失败: %v", err)
		}
		if _, _, err := client.Chat(context.Background(), msgs, ChatOptions{}); !errors.Is(err, ErrNotConfigured) {
			t.Fatalf("未配置 Key 应返回 ErrNotConfigured: %v", err)
		}
		enc, _ := box.Encrypt("sk-test")
		cfg.APIKeyEnc = enc
		cfg.BaseURL = "ftp://example.com/v1"
		if err := st.SaveAISettings(cfg); err != nil {
			t.Fatalf("保存设置失败: %v", err)
		}
		if _, _, err := client.Chat(context.Background(), msgs, ChatOptions{}); err == nil || !strings.Contains(err.Error(), "Base URL") {
			t.Fatalf("非法 Base URL 应报错: %v", err)
		}
	})
}

// TestCacheAndConcurrencyGuard 校验缓存过期/容量上限以及并发信号量与排队上限。
func TestCacheAndConcurrencyGuard(t *testing.T) {
	client := New(nil, nil)
	now := time.Now()
	var clockMu sync.Mutex
	current := now
	client.SetNowForTest(func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return current
	})
	client.PutCachedReply("rule|content", "reply-1")
	if reply, ok := client.GetCachedReply("rule|content"); !ok || reply != "reply-1" {
		t.Fatalf("缓存应命中: %q %v", reply, ok)
	}
	clockMu.Lock()
	current = now.Add(CacheTTL + time.Second)
	clockMu.Unlock()
	if _, ok := client.GetCachedReply("rule|content"); ok {
		t.Fatal("缓存过期后不应命中")
	}
	for i := 0; i < CacheMaxEntries+50; i++ {
		client.PutCachedReply("k"+string(rune('a'+i%26))+string(rune(i)), "v")
	}
	client.cacheMu.Lock()
	size := len(client.cache)
	client.cacheMu.Unlock()
	if size > CacheMaxEntries {
		t.Fatalf("缓存容量应受限，实际 %d", size)
	}
	client.ClearCache()
	if _, ok := client.GetCachedReply("rule|content"); ok {
		t.Fatal("ClearCache 后不应命中")
	}

	// 并发信号量容量为 2：占满后第三次获取在等待超时后返回 ErrBusy。
	release1, err := client.acquire(context.Background())
	if err != nil {
		t.Fatalf("获取第一个槽位失败: %v", err)
	}
	release2, err := client.acquire(context.Background())
	if err != nil {
		t.Fatalf("获取第二个槽位失败: %v", err)
	}
	waitCtx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	if _, err := client.acquire(waitCtx); !errors.Is(err, ErrBusy) {
		t.Fatalf("第三个并发槽位应等待超时返回 ErrBusy，实际 %v", err)
	}
	release1()
	release2()
	// 排队总数上限：pending 达到 MaxPending 时立即拒绝。
	client.queueMu.Lock()
	client.pending = MaxPending
	client.queueMu.Unlock()
	if _, err := client.acquire(context.Background()); !errors.Is(err, ErrBusy) {
		t.Fatalf("排队已满应返回 ErrBusy，实际 %v", err)
	}
	client.queueMu.Lock()
	client.pending = 0
	client.queueMu.Unlock()
}

// TestLogsDoNotLeakContentOrKey 校验成功与失败日志都不包含消息正文、提示词、API Key 或上游响应体。
func TestLogsDoNotLeakContentOrKey(t *testing.T) {
	var buf bytes.Buffer
	oldLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(oldLogger)

	state := &fakeAIState{body: `{"choices":[{"message":{"content":"ok"}}]}`}
	client, st, box, srv := newUnitClient(t, state)
	saveUnitSettings(t, st, box, srv.URL, 5, 10)
	const secretPrompt = "SECRET_PROMPT_TEXT_12345"
	if _, _, err := client.Chat(context.Background(), []Message{{Role: "user", Content: secretPrompt}}, ChatOptions{}); err != nil {
		t.Fatalf("成功调用不应失败: %v", err)
	}
	state.mu.Lock()
	state.status = http.StatusInternalServerError
	state.body = "SECRET_PROVIDER_BODY_67890"
	state.mu.Unlock()
	if _, _, err := client.Chat(context.Background(), []Message{{Role: "user", Content: secretPrompt}}, ChatOptions{}); err == nil {
		t.Fatal("HTTP 500 应返回错误")
	}
	logs := buf.String()
	for _, secret := range []string{secretPrompt, "sk-unit-secret-key", "SECRET_PROVIDER_BODY_67890"} {
		if strings.Contains(logs, secret) {
			t.Fatalf("日志泄露了敏感信息 %q: %s", secret, logs)
		}
	}
}

// TestUsageConcurrentIncrement 校验并发写入用量统计不丢失计数。
func TestUsageConcurrentIncrement(t *testing.T) {
	state := &fakeAIState{body: `{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`}
	_, st, _, _ := newUnitClient(t, state)
	// 直接并发调用存储层用量累加，验证 upsert 原子性。
	var wg sync.WaitGroup
	var okCount int32
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := st.UpdateAIUsage("2026-01-01", true, 1, 1); err == nil {
				atomic.AddInt32(&okCount, 1)
			}
		}()
	}
	wg.Wait()
	usage, err := st.GetAIUsage("2026-01-01")
	if err != nil || atomic.LoadInt32(&okCount) != 20 || usage.Calls != 20 || usage.PromptTokens != 20 || usage.CompletionTokens != 20 {
		t.Fatalf("并发用量统计不正确: ok=%d usage=%+v err=%v", okCount, usage, err)
	}
}
