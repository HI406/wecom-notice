package wecom

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// APIError 表示企业微信接口返回的业务错误（errcode 非 0）。
type APIError struct {
	Code int    `json:"errcode"`
	Msg  string `json:"errmsg"`
}

// Error 实现 error 接口。
//
// 参数：无。
// 返回值：可读的错误字符串。
func (e *APIError) Error() string {
	return fmt.Sprintf("企业微信接口错误 %d: %s", e.Code, e.Msg)
}

// tokenEntry 是进程内缓存的 access_token。
type tokenEntry struct {
	token     string
	expiresAt time.Time
}

// Client 是企业微信 API 客户端，负责 access_token 缓存与消息发送。
type Client struct {
	baseURL    string
	httpClient *http.Client
	mu         sync.Mutex
	cache      map[int64]tokenEntry
	now        func() time.Time
}

// NewClient 创建企业微信客户端。
//
// 参数：baseURL 为 API 基础地址（生产为 https://qyapi.weixin.qq.com，测试可指向模拟服务）。
// 返回值：客户端实例。
func NewClient(baseURL string) *Client {
	return &Client{
		baseURL:    strings.TrimRight(baseURL, "/"),
		httpClient: &http.Client{Timeout: 15 * time.Second},
		cache:      make(map[int64]tokenEntry),
		now:        time.Now,
	}
}

// SetNow 注入时间函数，便于测试 token 过期逻辑。
//
// 参数：now 为返回当前时间的函数。
// 返回值：无。
func (c *Client) SetNow(now func() time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = now
}

// InvalidateToken 清除指定机器人的 access_token 缓存。
//
// 参数：botID 为机器人 ID。
// 返回值：无。
func (c *Client) InvalidateToken(botID int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.cache, botID)
}

// getTokenResponse 是 gettoken 接口响应结构。
type getTokenResponse struct {
	APIError
	AccessToken string `json:"access_token"`
	ExpiresIn   int    `json:"expires_in"`
}

// GetToken 获取 access_token；命中未过期缓存时直接返回，否则请求企业微信。
//
// 参数：ctx 为上下文；botID 用于隔离缓存；corpid 与 corpsecret 为应用凭据。
// 返回值：access_token；失败返回 error。
func (c *Client) GetToken(ctx context.Context, botID int64, corpid, corpsecret string) (string, error) {
	if corpid == "" || corpsecret == "" {
		return "", errors.New("企业 ID 或应用 Secret 未配置")
	}
	// 持锁完成取 token，天然避免并发击穿（首版单机器人场景足够）。
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if e, ok := c.cache[botID]; ok && now.Before(e.expiresAt) && e.token != "" {
		return e.token, nil
	}
	q := url.Values{}
	q.Set("corpid", corpid)
	q.Set("corpsecret", corpsecret)
	endpoint := c.baseURL + "/cgi-bin/gettoken?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", fmt.Errorf("构造 gettoken 请求失败: %w", err)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("请求企业微信获取 token 失败: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("读取 gettoken 响应失败: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("企业微信 gettoken 返回 HTTP %d", resp.StatusCode)
	}
	var parsed getTokenResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", fmt.Errorf("解析 gettoken 响应失败: %w", err)
	}
	if parsed.Code != 0 {
		return "", &APIError{Code: parsed.Code, Msg: parsed.Msg}
	}
	if parsed.AccessToken == "" {
		return "", errors.New("企业微信未返回 access_token")
	}
	ttl := time.Duration(parsed.ExpiresIn) * time.Second
	if parsed.ExpiresIn <= 120 {
		ttl = time.Duration(parsed.ExpiresIn-5) * time.Second
	} else {
		ttl -= 60 * time.Second
	}
	if ttl < 0 {
		ttl = 0
	}
	c.cache[botID] = tokenEntry{token: parsed.AccessToken, expiresAt: now.Add(ttl)}
	return parsed.AccessToken, nil
}

// SendResult 是发送消息成功后的结果。
type SendResult struct {
	MsgID string // 企业微信返回的 msgid（若有）
}

// sendResponse 是 message/send 接口响应结构。
type sendResponse struct {
	APIError
	MsgID string `json:"msgid"`
}

// SendOptions 是一次企业微信应用消息发送的接收对象与内容参数。
type SendOptions struct {
	MsgType     string // text / markdown / image / textcard
	Content     string // 文本或 Markdown 内容
	ToUser      string // 成员账号（@all 或逗号/竖线分隔，可为空）
	ToParty     string // 部门 ID 列表（逗号/竖线分隔，可为空）
	ToTag       string // 标签 ID 列表（逗号/竖线分隔，可为空）
	MediaID     string // image 类型使用：企业微信临时素材 media_id
	Title       string // textcard 类型使用：标题
	Description string // textcard 类型使用：描述
	URL         string // textcard 类型使用：点击跳转链接
	BtnTxt      string // textcard 类型使用：按钮文字（默认「详情」）
}

// Send 向企业微信发送 text 或 markdown 消息，遇到 token 失效会自动清缓存重试。
//
// 参数：ctx 为上下文；botID 为机器人 ID；corpid/corpsecret 为凭据；agentID 为应用 ID；
// touser 为接收对象（@all 或成员账号，逗号会自动转为竖线）；msgType 为 text/markdown；content 为内容。
// 返回值：发送结果；失败返回 error。
func (c *Client) Send(ctx context.Context, botID int64, corpid, corpsecret string, agentID int64, touser, msgType, content string) (*SendResult, error) {
	return c.SendWithOptions(ctx, botID, corpid, corpsecret, agentID, SendOptions{
		MsgType: msgType,
		Content: content,
		ToUser:  touser,
	})
}

// SendWithOptions 向企业微信发送 text 或 markdown 消息，支持成员/部门/标签接收对象。
//
// 参数：ctx 为上下文；botID 为机器人 ID；corpid/corpsecret 为凭据；agentID 为应用 ID；opts 为发送参数。
// 返回值：发送结果；失败返回 error。
func (c *Client) SendWithOptions(ctx context.Context, botID int64, corpid, corpsecret string, agentID int64, opts SendOptions) (*SendResult, error) {
	msgType := strings.ToLower(strings.TrimSpace(opts.MsgType))
	if msgType == "" {
		msgType = "text"
	}
	if msgType != "text" && msgType != "markdown" && msgType != "image" && msgType != "textcard" {
		return nil, fmt.Errorf("不支持的消息类型: %s", msgType)
	}
	if (msgType == "text" || msgType == "markdown") && strings.TrimSpace(opts.Content) == "" {
		return nil, errors.New("消息内容不能为空")
	}
	if msgType == "image" && strings.TrimSpace(opts.MediaID) == "" {
		return nil, errors.New("图片消息缺少 media_id")
	}
	if msgType == "textcard" {
		if strings.TrimSpace(opts.Title) == "" || strings.TrimSpace(opts.URL) == "" {
			return nil, errors.New("链接卡片需要填写标题和跳转链接")
		}
	}
	touser := normalizeToUser(opts.ToUser)
	toparty := normalizeIDList(opts.ToParty)
	totag := normalizeIDList(opts.ToTag)
	// 未指定部门/标签时保持首版默认行为：发送给默认成员对象（空则 @all）。
	if toparty == "" && totag == "" {
		if touser == "" {
			touser = "@all"
		}
	} else if strings.TrimSpace(opts.ToUser) == "" {
		// 指定了部门/标签且未显式指定成员时，不默认 @all，避免误发给全员。
		touser = ""
	}
	content := opts.Content
	const maxAttempts = 4
	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		token, err := c.GetToken(ctx, botID, corpid, corpsecret)
		if err != nil {
			return nil, err
		}
		payload := map[string]any{
			"touser":                   touser,
			"toparty":                  toparty,
			"totag":                    totag,
			"agentid":                  agentID,
			"msgtype":                  msgType,
			"safe":                     0,
			"duplicate_check_interval": 600,
		}
		switch msgType {
		case "text", "markdown":
			payload[msgType] = map[string]string{"content": content}
		case "image":
			payload[msgType] = map[string]string{"media_id": strings.TrimSpace(opts.MediaID)}
		case "textcard":
			btnTxt := strings.TrimSpace(opts.BtnTxt)
			if btnTxt == "" {
				btnTxt = "详情"
			}
			payload[msgType] = map[string]string{
				"title":       strings.TrimSpace(opts.Title),
				"description": strings.TrimSpace(opts.Description),
				"url":         strings.TrimSpace(opts.URL),
				"btntxt":      btnTxt,
			}
		}
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("序列化发送请求失败: %w", err)
		}
		endpoint := c.baseURL + "/cgi-bin/message/send?access_token=" + url.QueryEscape(token)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
		if err != nil {
			return nil, fmt.Errorf("构造发送请求失败: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := c.httpClient.Do(req)
		if err != nil {
			return nil, fmt.Errorf("请求企业微信发送接口失败: %w", err)
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if readErr != nil {
			return nil, fmt.Errorf("读取发送响应失败: %w", readErr)
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("企业微信发送接口返回 HTTP %d", resp.StatusCode)
		}
		var parsed sendResponse
		if err := json.Unmarshal(body, &parsed); err != nil {
			return nil, fmt.Errorf("解析发送响应失败: %w", err)
		}
		if parsed.Code == 0 {
			return &SendResult{MsgID: parsed.MsgID}, nil
		}
		lastErr = &APIError{Code: parsed.Code, Msg: parsed.Msg}
		// token 失效类错误：清缓存后重试。
		if parsed.Code == 42001 || parsed.Code == 40014 {
			c.InvalidateToken(botID)
			continue
		}
		return nil, lastErr
	}
	return nil, fmt.Errorf("重试 %d 次后仍失败: %w", maxAttempts, lastErr)
}

// mediaUploadResponse 是 media/upload 接口响应结构。
type mediaUploadResponse struct {
	APIError
	MediaID string `json:"media_id"`
}

// UploadMedia 上传临时素材到企业微信，返回 media_id；遇到 token 失效会自动清缓存重试。
//
// 参数：ctx 为上下文；botID 为机器人 ID；corpid/corpsecret 为凭据；mediaType 为素材类型（当前支持 image）；
// filename 为原始文件名；data 为文件字节。
// 返回值：media_id；失败返回 error。
func (c *Client) UploadMedia(ctx context.Context, botID int64, corpid, corpsecret, mediaType, filename string, data []byte) (string, error) {
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	if mediaType == "" {
		mediaType = "image"
	}
	if mediaType != "image" {
		return "", fmt.Errorf("不支持的素材类型: %s", mediaType)
	}
	if len(data) == 0 {
		return "", errors.New("素材内容不能为空")
	}
	if strings.TrimSpace(filename) == "" {
		filename = "image.png"
	}
	const maxAttempts = 4
	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		token, err := c.GetToken(ctx, botID, corpid, corpsecret)
		if err != nil {
			return "", err
		}
		var buf bytes.Buffer
		writer := multipart.NewWriter(&buf)
		part, err := writer.CreateFormFile("media", filename)
		if err != nil {
			return "", fmt.Errorf("构造上传表单失败: %w", err)
		}
		if _, err := part.Write(data); err != nil {
			return "", fmt.Errorf("写入上传表单失败: %w", err)
		}
		if err := writer.Close(); err != nil {
			return "", fmt.Errorf("结束上传表单失败: %w", err)
		}
		q := url.Values{}
		q.Set("access_token", token)
		q.Set("type", mediaType)
		endpoint := c.baseURL + "/cgi-bin/media/upload?" + q.Encode()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &buf)
		if err != nil {
			return "", fmt.Errorf("构造素材上传请求失败: %w", err)
		}
		req.Header.Set("Content-Type", writer.FormDataContentType())
		resp, err := c.httpClient.Do(req)
		if err != nil {
			return "", fmt.Errorf("请求企业微信素材上传接口失败: %w", err)
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if readErr != nil {
			return "", fmt.Errorf("读取素材上传响应失败: %w", readErr)
		}
		if resp.StatusCode != http.StatusOK {
			return "", fmt.Errorf("企业微信素材上传接口返回 HTTP %d", resp.StatusCode)
		}
		var parsed mediaUploadResponse
		if err := json.Unmarshal(body, &parsed); err != nil {
			return "", fmt.Errorf("解析素材上传响应失败: %w", err)
		}
		if parsed.Code == 0 && parsed.MediaID != "" {
			return parsed.MediaID, nil
		}
		lastErr = &APIError{Code: parsed.Code, Msg: parsed.Msg}
		if parsed.Code == 42001 || parsed.Code == 40014 {
			c.InvalidateToken(botID)
			continue
		}
		return "", lastErr
	}
	return "", fmt.Errorf("重试 %d 次后仍失败: %w", maxAttempts, lastErr)
}

// DownloadMedia 从企业微信下载临时素材，限制最大 10MB 并返回字节、内容类型与文件名。
//
// 参数：ctx 为上下文；botID 为机器人 ID；corpid/corpsecret 为凭据；mediaID 为素材 ID。
// 返回值：文件字节、Content-Type、文件名；失败返回 error。
func (c *Client) DownloadMedia(ctx context.Context, botID int64, corpid, corpsecret, mediaID string) ([]byte, string, string, error) {
	if strings.TrimSpace(mediaID) == "" {
		return nil, "", "", errors.New("media_id 不能为空")
	}
	const maxBytes = 10 << 20
	const maxAttempts = 4
	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		token, err := c.GetToken(ctx, botID, corpid, corpsecret)
		if err != nil {
			return nil, "", "", err
		}
		q := url.Values{}
		q.Set("access_token", token)
		q.Set("media_id", mediaID)
		endpoint := c.baseURL + "/cgi-bin/media/get?" + q.Encode()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, "", "", fmt.Errorf("构造素材下载请求失败: %w", err)
		}
		resp, err := c.httpClient.Do(req)
		if err != nil {
			return nil, "", "", fmt.Errorf("请求企业微信素材下载接口失败: %w", err)
		}
		contentType := resp.Header.Get("Content-Type")
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
		resp.Body.Close()
		if readErr != nil {
			return nil, "", "", fmt.Errorf("读取素材下载响应失败: %w", readErr)
		}
		if resp.StatusCode != http.StatusOK {
			return nil, "", "", fmt.Errorf("企业微信素材下载接口返回 HTTP %d", resp.StatusCode)
		}
		// 企业微信出错时会以 JSON 返回 errcode/errmsg。
		if strings.Contains(strings.ToLower(contentType), "application/json") || strings.Contains(strings.ToLower(contentType), "text/plain") {
			var parsed APIError
			if json.Unmarshal(body, &parsed) == nil && parsed.Code != 0 {
				lastErr = &APIError{Code: parsed.Code, Msg: parsed.Msg}
				if parsed.Code == 42001 || parsed.Code == 40014 {
					c.InvalidateToken(botID)
					continue
				}
				return nil, "", "", lastErr
			}
		}
		if len(body) > maxBytes {
			return nil, "", "", errors.New("媒体文件超过 10MB 限制")
		}
		filename := ""
		if cd := resp.Header.Get("Content-Disposition"); cd != "" {
			if _, params, perr := mime.ParseMediaType(cd); perr == nil {
				filename = params["filename"]
			}
		}
		if contentType == "" || strings.HasPrefix(contentType, "application/octet-stream") {
			contentType = http.DetectContentType(body)
		}
		return body, contentType, filename, nil
	}
	return nil, "", "", fmt.Errorf("重试 %d 次后仍失败: %w", maxAttempts, lastErr)
}

// normalizeToUser 规范化接收对象：支持 @all、逗号/空格/分号分隔的成员账号，统一成竖线分隔。
//
// 参数：touser 为配置的接收对象字符串。
// 返回值：企业微信要求的 touser 字符串。
func normalizeToUser(touser string) string {
	touser = strings.TrimSpace(touser)
	if touser == "" {
		return "@all"
	}
	if touser == "@all" {
		return "@all"
	}
	replacer := strings.NewReplacer(",", "|", "，", "|", ";", "|", "；", "|", " ", "|", "\t", "|", "\n", "|")
	parts := strings.Split(replacer.Replace(touser), "|")
	seen := map[string]bool{}
	var out []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	if len(out) == 0 {
		return "@all"
	}
	return strings.Join(out, "|")
}

// normalizeIDList 规范化部门/标签 ID 列表：支持逗号/空格/分号分隔，统一成竖线分隔并去重。
//
// 参数：raw 为配置的 ID 列表字符串。
// 返回值：企业微信要求的竖线分隔字符串；未配置时返回空字符串。
func normalizeIDList(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	replacer := strings.NewReplacer(",", "|", "，", "|", ";", "|", "；", "|", " ", "|", "\t", "|", "\n", "|")
	parts := strings.Split(replacer.Replace(raw), "|")
	seen := map[string]bool{}
	var out []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return strings.Join(out, "|")
}

// HumanizeError 将企业微信调用错误翻译成面向小白用户的中文排查建议。
//
// 参数：err 为企业微信客户端返回的错误。
// 返回值：中文提示；无法识别时返回原始错误信息。
func HumanizeError(err error) string {
	if err == nil {
		return ""
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Code {
		case 60020:
			return "企业可信 IP 未配置：请把服务器公网 IP 加入企业微信应用详情里的「企业可信 IP」"
		case 40001:
			return "应用的 Secret 不正确或已被重置，请到企业微信后台重新复制 Secret"
		case 40013:
			return "企业 ID（corpid）不正确，请到「我的企业 → 企业信息」核对"
		case 40056:
			return "AgentId 不正确，请到自建应用详情页核对"
		case 42001, 40014:
			return "access_token 已失效，请稍后重试；若持续失败请检查应用 Secret 是否被重置"
		case 45009:
			return "接口调用超过频率限制，请稍后再试"
		case 60111, 81013:
			return "接收对象不存在，或不在应用可见范围内，请检查成员账号与可见范围设置"
		case 48002:
			return "应用没有发消息权限，请检查应用是否已启用"
		default:
			return fmt.Sprintf("企业微信返回错误（%d）：%s", apiErr.Code, apiErr.Msg)
		}
	}
	return err.Error()
}
