// Package ai 实现 OpenAI 兼容 Chat Completions 客户端：配置读取、每日限额、并发排队、结果缓存与用量统计。
// 本包不会在日志中记录消息内容、提示词或 API Key，也不会把上游原始错误直接返回给微信用户。
package ai

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"wecom-notice/internal/secure"
	"wecom-notice/internal/store"
)

// 并发、队列与缓存常量（单进程部署，按全局维度限制外部 AI 调用）。
const (
	MaxConcurrent      = 2
	MaxPending         = 10
	acquireWait        = 5 * time.Second
	CacheTTL           = 10 * time.Minute
	CacheMaxEntries    = 256
	maxResponseBytes   = 1 << 20
	defaultTestMaxTok  = 32
	shanghaiZoneOffset = 8 * 3600
)

// shanghaiZone 固定东八区时区（避免 scratch 镜像缺少时区数据库）。
var shanghaiZone = time.FixedZone("Asia/Shanghai", shanghaiZoneOffset)

// 预定义的安全错误（可直接展示给管理员或写入消息失败原因，不包含上游原始响应体）。
var (
	// ErrDisabled 表示 AI 功能未开启或未完成知情同意。
	ErrDisabled = errors.New("AI 功能未开启")
	// ErrNotConfigured 表示 Base URL、模型或 API Key 配置不完整。
	ErrNotConfigured = errors.New("AI 配置不完整（请填写 Base URL、模型和 API Key）")
	// ErrDailyLimit 表示当日调用次数已达上限。
	ErrDailyLimit = errors.New("今日 AI 调用次数已达上限")
	// ErrBusy 表示并发已满且等待队列已满或等待超时。
	ErrBusy = errors.New("AI 请求过多，请稍后重试")
)

// Message 是 OpenAI 兼容接口的一条对话消息。
type Message struct {
	Role    string `json:"role"` // system / user / assistant
	Content string `json:"content"`
}

// Usage 表示一次调用的 token 用量（上游未返回 usage 时为估算值）。
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// ChatOptions 控制单次对话调用的可选行为。
type ChatOptions struct {
	// AllowDisabled 为 true 时跳过“全局 AI 已启用且已同意”的检查（供管理员测试连接使用）。
	AllowDisabled bool
	// MaxTokensOverride 大于 0 时覆盖配置中的 max_tokens（限制在 1–4096）。
	MaxTokensOverride int
}

// TestResult 是测试连接的返回结果。
type TestResult struct {
	Model     string `json:"model"`
	Reply     string `json:"reply"`
	Usage     Usage  `json:"usage"`
	LatencyMS int64  `json:"latency_ms"`
}

// cacheEntry 是自动回复结果缓存项。
type cacheEntry struct {
	reply   string
	expires time.Time
}

// Client 是共享的 AI 客户端（由 main 创建后同时注入 HTTP 服务与消息流水线）。
type Client struct {
	store      *store.Store
	box        *secure.Box
	httpClient *http.Client
	now        func() time.Time

	sem     chan struct{}
	queueMu sync.Mutex
	pending int

	cacheMu sync.Mutex
	cache   map[string]cacheEntry
}

// New 创建 AI 客户端。
//
// 参数：st 为存储层；box 为用于解密 API Key 的加密盒。
// 返回值：客户端实例。
func New(st *store.Store, box *secure.Box) *Client {
	return &Client{
		store:      st,
		box:        box,
		httpClient: &http.Client{},
		now:        time.Now,
		sem:        make(chan struct{}, MaxConcurrent),
		cache:      make(map[string]cacheEntry),
	}
}

// SetNowForTest 替换客户端时钟（仅用于测试每日限额跨天等场景）。
//
// 参数：fn 为返回当前时间的函数。
// 返回值：无。
func (c *Client) SetNowForTest(fn func() time.Time) {
	if fn != nil {
		c.now = fn
	}
}

// DayKey 返回指定时间在东八区的自然日键（YYYY-MM-DD），用于每日限额与用量统计。
//
// 参数：t 为时间。
// 返回值：日期键。
func DayKey(t time.Time) string {
	return t.In(shanghaiZone).Format("2006-01-02")
}

// NormalizeBaseURL 校验并规范化 OpenAI 兼容接口的 Base URL（仅允许 http/https）。
//
// 参数：raw 为输入的 Base URL。
// 返回值：去除首尾空白与末尾斜杠，并去掉多余的 /chat/completions 后缀；不合法时返回中文错误。
func NormalizeBaseURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("请填写 AI Base URL")
	}
	if len(trimmed) > 512 {
		return "", errors.New("AI Base URL 不能超过 512 个字符")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return "", errors.New("AI Base URL 格式不正确")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", errors.New("AI Base URL 必须以 http:// 或 https:// 开头")
	}
	if parsed.User != nil {
		return "", errors.New("AI Base URL 不能包含用户名或密码")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", errors.New("AI Base URL 不能包含查询参数或锚点")
	}
	normalized := strings.TrimRight(trimmed, "/")
	if strings.HasSuffix(normalized, "/chat/completions") {
		normalized = strings.TrimSuffix(normalized, "/chat/completions")
	}
	normalized = strings.TrimRight(normalized, "/")
	if normalized == "" {
		return "", errors.New("AI Base URL 格式不正确")
	}
	return normalized, nil
}

// chatEndpoint 根据 Base URL 生成 Chat Completions 完整地址。
//
// 参数：baseURL 为 Base URL。
// 返回值：完整请求地址与校验错误。
func chatEndpoint(baseURL string) (string, error) {
	normalized, err := NormalizeBaseURL(baseURL)
	if err != nil {
		return "", err
	}
	return normalized + "/chat/completions", nil
}

// IsEnabled 判断全局 AI 是否已启用、已同意且具备可用配置（失败时记录日志并返回 false）。
//
// 参数：无。
// 返回值：可用返回 true。
func (c *Client) IsEnabled() bool {
	if c == nil || c.store == nil {
		return false
	}
	settings, err := c.store.GetAISettings()
	if err != nil {
		slog.Error("读取 AI 设置失败", "error", err)
		return false
	}
	return settings.Enabled && settings.Consent && strings.TrimSpace(settings.APIKeyEnc) != "" &&
		strings.TrimSpace(settings.BaseURL) != "" && strings.TrimSpace(settings.Model) != ""
}

// ClearCache 清空自动回复结果缓存（修改 AI 设置或规则配置后调用）。
//
// 参数：无。
// 返回值：无。
func (c *Client) ClearCache() {
	if c == nil {
		return
	}
	c.cacheMu.Lock()
	c.cache = make(map[string]cacheEntry)
	c.cacheMu.Unlock()
}

// cacheKeyHash 计算缓存键的 SHA-256 摘要，避免在内存中保留原始消息内容。
//
// 参数：key 为原始缓存键（规则 ID 与消息内容拼接）。
// 返回值：十六进制摘要。
func cacheKeyHash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// GetCachedReply 读取未过期的缓存回复。
//
// 参数：key 为缓存键（规则 ID + 消息内容）。
// 返回值：缓存回复与是否命中。
func (c *Client) GetCachedReply(key string) (string, bool) {
	if c == nil {
		return "", false
	}
	hashed := cacheKeyHash(key)
	now := c.now()
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	entry, ok := c.cache[hashed]
	if !ok {
		return "", false
	}
	if !now.Before(entry.expires) {
		delete(c.cache, hashed)
		return "", false
	}
	return entry.reply, true
}

// PutCachedReply 写入自动回复缓存（10 分钟有效，最多 256 条，超出时清理过期项并淘汰最早过期项）。
//
// 参数：key 为缓存键；reply 为回复内容（空串不缓存）。
// 返回值：无。
func (c *Client) PutCachedReply(key, reply string) {
	if c == nil || strings.TrimSpace(reply) == "" {
		return
	}
	hashed := cacheKeyHash(key)
	now := c.now()
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	if c.cache == nil {
		c.cache = make(map[string]cacheEntry)
	}
	if _, exists := c.cache[hashed]; !exists && len(c.cache) >= CacheMaxEntries {
		for k, entry := range c.cache {
			if !now.Before(entry.expires) {
				delete(c.cache, k)
			}
		}
		for len(c.cache) >= CacheMaxEntries {
			var oldestKey string
			var oldestExp time.Time
			first := true
			for k, entry := range c.cache {
				if first || entry.expires.Before(oldestExp) {
					oldestKey, oldestExp, first = k, entry.expires, false
				}
			}
			delete(c.cache, oldestKey)
		}
	}
	c.cache[hashed] = cacheEntry{reply: reply, expires: now.Add(CacheTTL)}
}

// acquire 获取一个并发执行槽位；等待超过 5 秒或排队总数超过上限时返回 ErrBusy。
//
// 参数：ctx 为上游上下文。
// 返回值：释放函数与错误。
func (c *Client) acquire(ctx context.Context) (func(), error) {
	c.queueMu.Lock()
	if c.pending >= MaxPending {
		c.queueMu.Unlock()
		return nil, ErrBusy
	}
	c.pending++
	c.queueMu.Unlock()
	waitCtx, cancel := context.WithTimeout(ctx, acquireWait)
	defer cancel()
	select {
	case c.sem <- struct{}{}:
		return func() {
			<-c.sem
			c.queueMu.Lock()
			c.pending--
			c.queueMu.Unlock()
		}, nil
	case <-waitCtx.Done():
		c.queueMu.Lock()
		c.pending--
		c.queueMu.Unlock()
		return nil, ErrBusy
	}
}

// estimateTokens 粗略估算文本 token 数（上游未返回 usage 时使用）。
//
// 参数：s 为文本。
// 返回值：估算 token 数（非空文本至少 1）。
func estimateTokens(s string) int {
	runes := utf8.RuneCountInString(s)
	if runes == 0 {
		return 0
	}
	n := runes / 2
	if n < 1 {
		n = 1
	}
	return n
}

// estimateMessagesTokens 估算一组消息的总 token 数。
//
// 参数：msgs 为消息列表。
// 返回值：估算 token 数。
func estimateMessagesTokens(msgs []Message) int {
	total := 0
	for _, m := range msgs {
		total += estimateTokens(m.Role) + estimateTokens(m.Content)
	}
	return total
}

// recordUsage 写入一次 AI 用量统计（失败只记录错误日志，不影响主流程）。
//
// 参数：day 为日期键；success 表示调用是否成功；promptTokens/completionTokens 为 token 数。
// 返回值：无。
func (c *Client) recordUsage(day string, success bool, promptTokens, completionTokens int) {
	if err := c.store.UpdateAIUsage(day, success, promptTokens, completionTokens); err != nil {
		slog.Error("写入 AI 用量统计失败", "error", err)
	}
}

// isTimeoutErr 判断网络错误是否为超时。
//
// 参数：err 为错误。
// 返回值：超时返回 true。
func isTimeoutErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// friendlyHTTPStatusError 将非 2xx 响应状态码转换为安全的中文错误（不包含响应体）。
//
// 参数：status 为 HTTP 状态码。
// 返回值：中文错误。
func friendlyHTTPStatusError(status int) error {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return errors.New("AI 服务鉴权失败，请检查 API Key")
	case http.StatusTooManyRequests:
		return errors.New("AI 服务请求过于频繁或额度不足（HTTP 429）")
	case http.StatusBadRequest, http.StatusNotFound:
		return fmt.Errorf("AI 服务拒绝了请求（HTTP %d），请检查模型名称与参数", status)
	default:
		return fmt.Errorf("AI 服务返回错误（HTTP %d）", status)
	}
}

// Chat 调用 OpenAI 兼容的 /chat/completions 接口并返回回复文本与用量。
//
// 参数：ctx 为上下文；msgs 为对话消息（system/user/assistant）；opts 为可选控制项。
// 返回值：去除首尾空白的回复文本、用量与安全错误；日志不记录消息正文、提示词与 API Key。
func (c *Client) Chat(ctx context.Context, msgs []Message, opts ChatOptions) (string, Usage, error) {
	if c == nil || c.store == nil {
		return "", Usage{}, ErrNotConfigured
	}
	settings, err := c.store.GetAISettings()
	if err != nil {
		slog.Error("读取 AI 设置失败", "error", err)
		return "", Usage{}, errors.New("读取 AI 配置失败")
	}
	if !opts.AllowDisabled && (!settings.Enabled || !settings.Consent) {
		return "", Usage{}, ErrDisabled
	}
	if strings.TrimSpace(settings.APIKeyEnc) == "" {
		return "", Usage{}, ErrNotConfigured
	}
	if c.box == nil {
		return "", Usage{}, ErrNotConfigured
	}
	apiKey, decErr := c.box.Decrypt(settings.APIKeyEnc)
	if decErr != nil || strings.TrimSpace(apiKey) == "" {
		slog.Error("解密 AI API Key 失败", "error", decErr)
		return "", Usage{}, errors.New("AI API Key 解密失败，请重新保存 API Key")
	}
	endpoint, urlErr := chatEndpoint(settings.BaseURL)
	if urlErr != nil {
		return "", Usage{}, errors.New("AI Base URL 配置不正确")
	}
	if strings.TrimSpace(settings.Model) == "" {
		return "", Usage{}, ErrNotConfigured
	}
	day := DayKey(c.now())
	if settings.DailyLimit > 0 {
		used, uerr := c.store.GetAIUsage(day)
		if uerr != nil {
			slog.Error("读取 AI 当日用量失败", "error", uerr)
			return "", Usage{}, errors.New("读取 AI 用量失败")
		}
		if used.Calls >= int64(settings.DailyLimit) {
			return "", Usage{}, ErrDailyLimit
		}
	}
	maxTokens := settings.MaxTokens
	if opts.MaxTokensOverride > 0 {
		maxTokens = opts.MaxTokensOverride
	}
	if maxTokens < 1 {
		maxTokens = 1
	}
	if maxTokens > 4096 {
		maxTokens = 4096
	}
	payload := map[string]any{
		"model":      settings.Model,
		"messages":   msgs,
		"max_tokens": maxTokens,
		"stream":     false,
	}
	rawPayload, marshalErr := json.Marshal(payload)
	if marshalErr != nil {
		slog.Error("序列化 AI 请求失败", "error", marshalErr)
		return "", Usage{}, errors.New("构造 AI 请求失败")
	}
	release, acqErr := c.acquire(ctx)
	if acqErr != nil {
		return "", Usage{}, acqErr
	}
	defer release()

	timeoutSec := settings.TimeoutSec
	if timeoutSec <= 0 {
		timeoutSec = store.DefaultAITimeoutSec
	}
	reqCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
	defer cancel()
	req, reqErr := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(rawPayload))
	if reqErr != nil {
		slog.Error("构造 AI HTTP 请求失败", "error", reqErr)
		return "", Usage{}, errors.New("构造 AI 请求失败")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)

	promptEstimate := estimateMessagesTokens(msgs)
	start := c.now()
	resp, doErr := c.httpClient.Do(req)
	if doErr != nil {
		reason := "AI 服务连接失败"
		if isTimeoutErr(doErr) || errors.Is(reqCtx.Err(), context.DeadlineExceeded) {
			reason = "AI 服务请求超时"
		}
		c.recordUsage(day, false, promptEstimate, 0)
		slog.Warn("AI 请求失败", "model", settings.Model, "duration_ms", time.Since(start).Milliseconds(), "reason", reason)
		return "", Usage{}, errors.New(reason)
	}
	defer resp.Body.Close()
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if readErr != nil {
		c.recordUsage(day, false, promptEstimate, 0)
		reason := "AI 服务响应读取失败"
		if isTimeoutErr(readErr) {
			reason = "AI 服务请求超时"
		}
		slog.Warn("AI 响应读取失败", "model", settings.Model, "duration_ms", time.Since(start).Milliseconds(), "reason", reason)
		return "", Usage{}, errors.New(reason)
	}
	if len(body) > maxResponseBytes {
		c.recordUsage(day, false, promptEstimate, 0)
		slog.Warn("AI 响应过大", "model", settings.Model, "duration_ms", time.Since(start).Milliseconds())
		return "", Usage{}, errors.New("AI 服务响应过大")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		friendly := friendlyHTTPStatusError(resp.StatusCode)
		c.recordUsage(day, false, promptEstimate, 0)
		slog.Warn("AI 返回非成功状态", "model", settings.Model, "status", resp.StatusCode, "duration_ms", time.Since(start).Milliseconds())
		return "", Usage{}, friendly
	}
	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage *struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
			TotalTokens      int `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		c.recordUsage(day, false, promptEstimate, 0)
		slog.Warn("AI 响应解析失败", "model", settings.Model, "duration_ms", time.Since(start).Milliseconds())
		return "", Usage{}, errors.New("AI 服务返回内容无法解析")
	}
	if len(parsed.Choices) == 0 {
		c.recordUsage(day, false, promptEstimate, 0)
		slog.Warn("AI 返回空结果", "model", settings.Model, "duration_ms", time.Since(start).Milliseconds())
		return "", Usage{}, errors.New("AI 服务返回空内容")
	}
	reply := strings.TrimSpace(parsed.Choices[0].Message.Content)
	if reply == "" {
		c.recordUsage(day, false, promptEstimate, 0)
		slog.Warn("AI 返回空文本", "model", settings.Model, "duration_ms", time.Since(start).Milliseconds())
		return "", Usage{}, errors.New("AI 服务返回空内容")
	}
	usage := Usage{PromptTokens: promptEstimate, CompletionTokens: estimateTokens(reply)}
	if parsed.Usage != nil {
		if parsed.Usage.PromptTokens > 0 {
			usage.PromptTokens = parsed.Usage.PromptTokens
		}
		if parsed.Usage.CompletionTokens > 0 {
			usage.CompletionTokens = parsed.Usage.CompletionTokens
		}
	}
	usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	c.recordUsage(day, true, usage.PromptTokens, usage.CompletionTokens)
	slog.Info("AI 请求成功", "model", settings.Model, "duration_ms", time.Since(start).Milliseconds(),
		"prompt_tokens", usage.PromptTokens, "completion_tokens", usage.CompletionTokens)
	return reply, usage, nil
}

// TestConnection 使用固定短提示词测试 AI 服务连通性（会计入当日用量，但不受全局开关限制）。
//
// 参数：ctx 为上下文。
// 返回值：测试结果与安全错误。
func (c *Client) TestConnection(ctx context.Context) (*TestResult, error) {
	if c == nil || c.store == nil {
		return nil, ErrNotConfigured
	}
	settings, err := c.store.GetAISettings()
	if err != nil {
		slog.Error("读取 AI 设置失败", "error", err)
		return nil, errors.New("读取 AI 配置失败")
	}
	start := c.now()
	reply, usage, chatErr := c.Chat(ctx, []Message{
		{Role: "system", Content: "You are a connectivity test. Reply with OK only."},
		{Role: "user", Content: "ping"},
	}, ChatOptions{AllowDisabled: true, MaxTokensOverride: defaultTestMaxTok})
	if chatErr != nil {
		return nil, chatErr
	}
	return &TestResult{
		Model:     settings.Model,
		Reply:     reply,
		Usage:     usage,
		LatencyMS: time.Since(start).Milliseconds(),
	}, nil
}

// TruncateUTF8Bytes 按 UTF-8 字符边界截断字符串，保证结果字节数不超过 maxBytes。
//
// 参数：s 为输入字符串；maxBytes 为最大字节数（<=0 表示不截断）。
// 返回值：截断后的字符串（末尾空白会被去除）。
func TruncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	var builder strings.Builder
	total := 0
	for _, r := range s {
		n := utf8.RuneLen(r)
		if n < 0 {
			n = 1
		}
		if total+n > maxBytes {
			break
		}
		builder.WriteRune(r)
		total += n
	}
	return strings.TrimRight(builder.String(), " \t\r\n")
}
