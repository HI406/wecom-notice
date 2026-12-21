// Package webhook 负责把收到的消息带签名转发到用户配置的后端地址，并记录投递结果。
package webhook

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"wecom-notice/internal/store"
)

// Event 是转发给用户后端的 JSON 事件体。
type Event struct {
	Event      string         `json:"event"`
	MessageID  int64          `json:"message_id"`
	Bot        string         `json:"bot"`
	From       string         `json:"from"`
	Type       string         `json:"type"`
	Content    string         `json:"content"`
	MediaID    string         `json:"media_id"`
	ReceivedAt string         `json:"received_at"`
	AutoReply  *AutoReplyInfo `json:"auto_reply,omitempty"`
	Media      *MediaInfo     `json:"media,omitempty"`
	Extra      map[string]any `json:"extra,omitempty"`
}

// MediaInfo 是入站媒体消息（图片/语音/视频/文件）的可用性与短时签名下载地址。
type MediaInfo struct {
	Available      bool   `json:"available"`
	Kind           string `json:"kind,omitempty"`
	Mime           string `json:"mime,omitempty"`
	Size           int64  `json:"size,omitempty"`
	MediaID        string `json:"media_id,omitempty"`
	FileName       string `json:"file_name,omitempty"`
	ThumbAvailable bool   `json:"thumb_available,omitempty"`
	DownloadURL    string `json:"download_url,omitempty"`
	ThumbURL       string `json:"thumb_url,omitempty"`
}

// AutoReplyInfo 是关键词自动回复命中摘要，随 message.received 事件一起转发。
type AutoReplyInfo struct {
	RuleID    int64  `json:"rule_id"`
	RuleName  string `json:"rule_name"`
	MessageID int64  `json:"message_id"`
	OK        bool   `json:"ok"`
}

// Service 负责出站 webhook 的签名、发送、重试与投递记录更新。
type Service struct {
	store       *store.Store
	client      *http.Client
	retryDelays []time.Duration
	sem         chan struct{}
	now         func() time.Time
}

// NewService 创建出站 webhook 服务。
//
// 参数：st 为存储层；retryDelays 为失败后每次重试前的等待时长；maxConcurrent 为最大并发投递数。
// 返回值：服务实例。
func NewService(st *store.Store, retryDelays []time.Duration, maxConcurrent int) *Service {
	if maxConcurrent <= 0 {
		maxConcurrent = 16
	}
	return &Service{
		store:       st,
		client:      &http.Client{Timeout: 5 * time.Second},
		retryDelays: retryDelays,
		sem:         make(chan struct{}, maxConcurrent),
		now:         time.Now,
	}
}

// Sign 计算请求体签名：hex(HMAC-SHA256(secret, timestamp + "." + body))。
//
// 参数：secret 为签名密钥明文；ts 为 Unix 秒级时间戳；body 为原始请求体。
// 返回值：十六进制签名字符串。
func Sign(secret string, ts int64, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(strconv.FormatInt(ts, 10)))
	mac.Write([]byte("."))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

// BuildEvent 序列化事件体。
//
// 参数：ev 为事件内容。
// 返回值：JSON 字节与序列化错误。
func BuildEvent(ev Event) ([]byte, error) {
	return json.Marshal(ev)
}

// ParseExtraFields 从消息存档的 extra JSON 中提取适合转发给后端的类型附加字段。
// 仅保留语音/视频格式、文件信息、位置坐标、链接信息与事件名等公开字段，忽略内部元数据。
//
// 参数：raw 为 messages.extra 中保存的 JSON 字符串。
// 返回值：过滤后的附加字段 map；无可用字段或解析失败时返回 nil。
func ParseExtraFields(raw string) map[string]any {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var all map[string]any
	if err := json.Unmarshal([]byte(raw), &all); err != nil {
		return nil
	}
	allowed := []string{
		"format", "file_name", "file_size",
		"latitude", "longitude", "scale", "label",
		"title", "description", "url",
		"event", "event_key",
	}
	out := make(map[string]any)
	for _, key := range allowed {
		value, ok := all[key]
		if !ok || value == nil {
			continue
		}
		if text, isString := value.(string); isString {
			text = strings.TrimSpace(text)
			if text == "" {
				continue
			}
			out[key] = text
			continue
		}
		out[key] = value
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// SendOnce 向目标地址发送一次带签名的 POST 请求。
//
// 参数：ctx 为上下文；targetURL 为目标地址；secret 为签名密钥；eventName 为事件名；body 为请求体。
// 返回值：HTTP 状态码、响应摘要（最多 200 字节）与网络/构造错误。
func (s *Service) SendOnce(ctx context.Context, targetURL, secret, eventName string, body []byte) (int, string, error) {
	targetURL = strings.TrimSpace(targetURL)
	if !strings.HasPrefix(targetURL, "http://") && !strings.HasPrefix(targetURL, "https://") {
		return 0, "", fmt.Errorf("转发地址必须以 http:// 或 https:// 开头")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		return 0, "", fmt.Errorf("构造转发请求失败: %w", err)
	}
	ts := s.now().Unix()
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "WecomNotice/1.0")
	req.Header.Set("X-Wecom-Event", eventName)
	req.Header.Set("X-Wecom-Notice-Timestamp", strconv.FormatInt(ts, 10))
	if secret != "" {
		req.Header.Set("X-Wecom-Notice-Signature", "sha256="+Sign(secret, ts, body))
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return 0, "", fmt.Errorf("请求后端地址失败: %w", err)
	}
	defer resp.Body.Close()
	snippetBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 200))
	snippet := strings.TrimSpace(string(snippetBytes))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, snippet, fmt.Errorf("后端返回 HTTP %d", resp.StatusCode)
	}
	return resp.StatusCode, snippet, nil
}

// DeliverAsync 启动一个受并发限制的异步投递任务。
//
// 参数：deliveryID 为投递记录 ID；targetURL 为目标地址；secret 为签名密钥；body 为事件体。
// 返回值：无。
func (s *Service) DeliverAsync(deliveryID int64, targetURL, secret string, body []byte) {
	go func() {
		s.sem <- struct{}{}
		defer func() { <-s.sem }()
		s.deliver(deliveryID, targetURL, secret, body)
	}()
}

// deliver 执行首次投递与失败重试，并持续更新投递记录状态。
//
// 参数：deliveryID 为投递记录 ID；targetURL 为目标地址；secret 为签名密钥；body 为事件体。
// 返回值：无。
func (s *Service) deliver(deliveryID int64, targetURL, secret string, body []byte) {
	maxAttempts := 1 + len(s.retryDelays)
	attempts := 0
	var lastCode int
	var lastErr string
	for i := 0; i < maxAttempts; i++ {
		if i > 0 {
			time.Sleep(s.retryDelays[i-1])
		}
		attempts++
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		code, snippet, err := s.SendOnce(ctx, targetURL, secret, "message.received", body)
		cancel()
		lastCode = code
		if err == nil {
			lastErr = ""
			if uerr := s.store.UpdateDelivery(deliveryID, "success", attempts, code, ""); uerr != nil {
				slog.Error("更新投递记录失败", "delivery_id", deliveryID, "error", uerr)
			}
			return
		}
		lastErr = err.Error()
		if snippet != "" {
			lastErr += "（响应：" + snippet + "）"
		}
		final := i == maxAttempts-1
		status := "pending"
		if final {
			status = "failed"
		}
		if uerr := s.store.UpdateDelivery(deliveryID, status, attempts, lastCode, lastErr); uerr != nil {
			slog.Error("更新投递记录失败", "delivery_id", deliveryID, "error", uerr)
		}
		slog.Warn("转发消息失败", "delivery_id", deliveryID, "attempt", attempts, "error", lastErr)
	}
}

// TestDelivery 同步发送一条测试事件，供管理页「发送测试事件」按钮使用。
//
// 参数：ctx 为上下文；targetURL 为地址；secret 为密钥；botRoute 为机器人路径。
// 返回值：HTTP 状态码、响应摘要与错误。
func (s *Service) TestDelivery(ctx context.Context, targetURL, secret, botRoute string) (int, string, error) {
	body, err := BuildEvent(Event{
		Event:      "webhook.test",
		MessageID:  0,
		Bot:        botRoute,
		From:       "system",
		Type:       "text",
		Content:    "这是一条来自消息中转站的测试事件，收到说明转发与签名配置正常。",
		ReceivedAt: time.Now().Format(time.RFC3339),
	})
	if err != nil {
		return 0, "", err
	}
	return s.SendOnce(ctx, targetURL, secret, "webhook.test", body)
}
