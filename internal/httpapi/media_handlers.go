package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"wecom-notice/internal/store"
)

// handleAdminMessageMedia 返回已登录用户可访问的消息本地图片（用于消息记录页预览）。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleAdminMessageMedia(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(strings.TrimSpace(r.PathValue("id")), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	if msg, merr := s.store.GetMessage(id); merr != nil || !s.canAccessBotID(user, msg.BotID) {
		http.NotFound(w, r)
		return
	}
	s.serveMessageMediaFile(w, r, id, "private, max-age=3600")
}

// handleAdminMessageThumb 返回已登录用户可访问的消息媒体缩略图（视频首帧等）。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleAdminMessageThumb(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(strings.TrimSpace(r.PathValue("id")), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	if msg, merr := s.store.GetMessage(id); merr != nil || !s.canAccessBotID(user, msg.BotID) {
		http.NotFound(w, r)
		return
	}
	s.serveMessageMediaThumb(w, r, id, "private, max-age=3600")
}

// handleSignedMedia 通过短时签名链接返回消息媒体，供后端 webhook 事件中的 download_url 使用（无需登录）。
//
// 参数：w 为响应写入器；r 为请求（需带 exp 与 sig 查询参数）。
// 返回值：无。
func (s *Server) handleSignedMedia(w http.ResponseWriter, r *http.Request) {
	msg, ok := s.verifySignedMedia(w, r, "media")
	if !ok {
		return
	}
	s.serveMessageMediaFile(w, r, msg.ID, "private, max-age=300")
}

// handleSignedThumb 通过短时签名链接返回消息媒体缩略图（独立签名作用域 media.thumb）。
//
// 参数：w 为响应写入器；r 为请求（需带 exp 与 sig 查询参数）。
// 返回值：无。
func (s *Server) handleSignedThumb(w http.ResponseWriter, r *http.Request) {
	msg, ok := s.verifySignedMedia(w, r, "media.thumb")
	if !ok {
		return
	}
	s.serveMessageMediaThumb(w, r, msg.ID, "private, max-age=300")
}

// verifySignedMedia 校验短时签名链接的路径参数、有效期与 HMAC 签名，并返回对应的消息记录。
//
// 参数：w 为响应写入器；r 为请求；scope 为签名作用域前缀（media 或 media.thumb）。
// 返回值：校验通过返回消息记录与 true；失败时已写入 HTTP 错误响应并返回 false。
func (s *Server) verifySignedMedia(w http.ResponseWriter, r *http.Request, scope string) (*store.Message, bool) {
	id, err := strconv.ParseInt(strings.TrimSpace(r.PathValue("id")), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return nil, false
	}
	expStr := strings.TrimSpace(r.URL.Query().Get("exp"))
	sig := strings.TrimSpace(r.URL.Query().Get("sig"))
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || sig == "" || exp <= 0 {
		writeErr(w, http.StatusForbidden, "下载链接无效")
		return nil, false
	}
	if time.Now().Unix() > exp {
		writeErr(w, http.StatusForbidden, "下载链接已过期")
		return nil, false
	}
	msg, err := s.store.GetMessage(id)
	if err != nil {
		http.NotFound(w, r)
		return nil, false
	}
	wh, err := s.store.GetWebhookByBot(msg.BotID)
	if err != nil || wh.SecretEnc == "" {
		writeErr(w, http.StatusForbidden, "下载链接已失效")
		return nil, false
	}
	secret, err := s.box.Decrypt(wh.SecretEnc)
	if err != nil || secret == "" {
		writeErr(w, http.StatusForbidden, "下载链接已失效")
		return nil, false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(scope + "." + strconv.FormatInt(id, 10) + "." + expStr))
	expected := hex.EncodeToString(mac.Sum(nil))
	if !constantTimeEqual(expected, sig) {
		writeErr(w, http.StatusForbidden, "下载签名不正确")
		return nil, false
	}
	return msg, true
}

// serveMessageMediaFile 读取本地媒体主文件并响应（支持 Range）；图片/语音/视频内联展示，文件类以附件下载。
//
// 参数：w 为响应写入器；r 为请求；messageID 为消息 ID；cacheControl 为 Cache-Control 值。
// 返回值：无。
func (s *Server) serveMessageMediaFile(w http.ResponseWriter, r *http.Request, messageID int64, cacheControl string) {
	s.serveMessageMedia(w, r, messageID, false, cacheControl)
}

// serveMessageMediaThumb 读取本地媒体缩略图并响应；没有缩略图时返回 404。
//
// 参数：w 为响应写入器；r 为请求；messageID 为消息 ID；cacheControl 为 Cache-Control 值。
// 返回值：无。
func (s *Server) serveMessageMediaThumb(w http.ResponseWriter, r *http.Request, messageID int64, cacheControl string) {
	s.serveMessageMedia(w, r, messageID, true, cacheControl)
}

// serveMessageMedia 统一处理媒体/缩略图读取、过期判定、Content-Disposition 与 nosniff 响应头。
//
// 参数：w 为响应写入器；r 为请求；messageID 为消息 ID；useThumb 是否为缩略图；cacheControl 为缓存策略。
// 返回值：无。
func (s *Server) serveMessageMedia(w http.ResponseWriter, r *http.Request, messageID int64, useThumb bool, cacheControl string) {
	if s.media == nil {
		http.NotFound(w, r)
		return
	}
	if msg, err := s.store.GetMessage(messageID); err != nil || msg.MediaExpired {
		http.NotFound(w, r)
		return
	}
	rec, err := s.store.GetMessageMedia(messageID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	relPath := rec.RelativePath
	contentType := rec.Mime
	name := rec.OriginalName
	if useThumb {
		if rec.ThumbRelativePath == "" {
			http.NotFound(w, r)
			return
		}
		relPath = rec.ThumbRelativePath
		contentType = rec.ThumbMime
		name = "thumb.jpg"
	}
	fullPath, err := s.media.ResolvePath(relPath)
	if err != nil {
		slog.Warn("媒体路径不合法", "error", err, "message_id", messageID)
		http.NotFound(w, r)
		return
	}
	file, err := os.Open(fullPath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", contentType)
	kind := rec.MediaKind
	if kind == "" {
		kind = "image"
	}
	if kind == "file" && !useThumb {
		if name == "" {
			name = "file"
		}
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	} else {
		w.Header().Set("Content-Disposition", "inline")
	}
	w.Header().Set("Cache-Control", cacheControl)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, "", stat.ModTime(), file)
}

// isPublicIP 判断 IP 是否属于公网地址（用于阻断 SSRF 访问本机、内网、链路本地与保留地址）。
//
// 参数：ip 为待判断的 IP。
// 返回值：是公网单播地址返回 true。
func isPublicIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		if v4[0] == 0 || v4[0] == 10 || v4[0] == 127 {
			return false
		}
		if v4[0] == 169 && v4[1] == 254 {
			return false
		}
		if v4[0] == 172 && v4[1] >= 16 && v4[1] <= 31 {
			return false
		}
		if v4[0] == 192 && v4[1] == 168 {
			return false
		}
		if v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 { // CGNAT
			return false
		}
		if v4[0] == 192 && v4[1] == 0 && v4[2] == 0 { // 文档/保留段
			return false
		}
		if v4[0] == 198 && (v4[1] == 18 || v4[1] == 19) { // 基准测试段
			return false
		}
		if v4[0] == 198 && v4[1] == 51 && v4[2] == 100 {
			return false
		}
		if v4[0] == 203 && v4[1] == 0 && v4[2] == 113 {
			return false
		}
		if v4[0] >= 224 { // 组播与保留/广播
			return false
		}
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	return true
}

// validateImageURL 校验图片地址的协议与主机合法性（禁止本机与字面量内网 IP）。
//
// 参数：rawURL 为原始地址。
// 返回值：解析后的 URL；非法时返回中文错误。
func validateImageURL(rawURL string) (*url.URL, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, errors.New("图片地址格式不正确")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, errors.New("图片地址只支持 http 或 https")
	}
	host := strings.TrimSpace(parsed.Hostname())
	if host == "" {
		return nil, errors.New("图片地址缺少主机名")
	}
	lowerHost := strings.ToLower(host)
	if lowerHost == "localhost" || strings.HasSuffix(lowerHost, ".localhost") || strings.HasSuffix(lowerHost, ".local") {
		return nil, errors.New("不允许访问本机或内网地址")
	}
	if ip := net.ParseIP(host); ip != nil && !isPublicIP(ip) {
		return nil, errors.New("不允许访问内网或本机地址")
	}
	return parsed, nil
}

// newSafeImageHTTPClient 创建用于抓取远程图片的 HTTP 客户端：
// 连接时解析域名并拒绝任何内网/本机 IP（防 DNS 重绑定），禁止代理、限制重定向与超时。
//
// 参数：无。
// 返回值：受限的 HTTP 客户端。
func newSafeImageHTTPClient() *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	checkHost := func(ctx context.Context, host string) ([]net.IP, error) {
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil || len(ips) == 0 {
			return nil, errors.New("解析图片地址失败")
		}
		out := make([]net.IP, 0, len(ips))
		for _, item := range ips {
			if !isPublicIP(item.IP) {
				return nil, errors.New("不允许访问内网或本机地址")
			}
			out = append(out, item.IP)
		}
		return out, nil
	}
	transport := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := checkHost(ctx, host)
			if err != nil {
				return nil, err
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].String(), port))
		},
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 8 * time.Second,
		DisableKeepAlives:     true,
	}
	return &http.Client{
		Transport: transport,
		Timeout:   12 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("图片地址重定向次数过多")
			}
			if _, err := validateImageURL(req.URL.String()); err != nil {
				return err
			}
			host := req.URL.Hostname()
			if ip := net.ParseIP(host); ip != nil {
				if !isPublicIP(ip) {
					return errors.New("不允许访问内网或本机地址")
				}
				return nil
			}
			_, err := checkHost(req.Context(), host)
			return err
		},
	}
}

// fetchRemoteImage 抓取远程图片字节，做 SSRF 校验与大小限制。
//
// 参数：ctx 为上下文；rawURL 为图片地址；maxBytes 为最大字节数。
// 返回值：图片字节；失败返回中文错误。
func fetchRemoteImage(ctx context.Context, rawURL string, maxBytes int64) ([]byte, error) {
	parsed, err := validateImageURL(rawURL)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, errors.New("构造图片下载请求失败")
	}
	req.Header.Set("User-Agent", "wecom-notice-media-fetch/2")
	req.Header.Set("Accept", "image/jpeg,image/png,image/*;q=0.8")
	client := newSafeImageHTTPClient()
	resp, err := client.Do(req)
	if err != nil {
		if strings.Contains(err.Error(), "不允许访问") || strings.Contains(err.Error(), "解析图片地址失败") || strings.Contains(err.Error(), "重定向") {
			return nil, errors.New(err.Error())
		}
		return nil, fmt.Errorf("下载图片失败: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("图片地址返回 HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("读取图片内容失败: %v", err)
	}
	if len(data) == 0 {
		return nil, errors.New("图片地址返回了空内容")
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("图片大小超过上限（%.1fMB）", float64(maxBytes)/(1<<20))
	}
	return data, nil
}

// resolveOutboundImage 处理出站图片的三种来源（Base64 / URL），校验后上传企业微信并写入缓存。
//
// 参数：ctx 为上下文；bot 为机器人配置；secret 为已解密的 Secret；dataBase64 为 Base64 或 Data URL；
// imageURL 为远程图片地址。
// 返回值：企业微信 media_id、待落库的媒体记录；err 为企业微信/系统错误（应返回 50001）；userMsg 为用户输入错误（应返回 40002）。
func (s *Server) resolveOutboundImage(ctx context.Context, bot *store.Bot, secret, dataBase64, imageURL string) (string, *store.MessageMedia, error, string) {
	if s.media == nil {
		return "", nil, errors.New("媒体存储未初始化"), ""
	}
	dataBase64 = strings.TrimSpace(dataBase64)
	imageURL = strings.TrimSpace(imageURL)
	var data []byte
	var originalName string
	if dataBase64 != "" {
		if strings.HasPrefix(dataBase64, "data:") {
			if idx := strings.Index(dataBase64, ","); idx > 0 {
				dataBase64 = dataBase64[idx+1:]
			}
		}
		dataBase64 = strings.Map(func(r rune) rune {
			if r == '\n' || r == '\r' || r == ' ' || r == '\t' {
				return -1
			}
			return r
		}, dataBase64)
		decoded, err := base64.StdEncoding.DecodeString(dataBase64)
		if err != nil {
			return "", nil, nil, "图片 Base64 数据格式不正确"
		}
		data = decoded
	} else if imageURL != "" {
		fetched, err := fetchRemoteImage(ctx, imageURL, s.media.MaxImageBytes())
		if err != nil {
			return "", nil, nil, err.Error()
		}
		data = fetched
		if parsed, perr := url.Parse(imageURL); perr == nil {
			originalName = path.Base(parsed.Path)
			if originalName == "/" || originalName == "." || originalName == "" {
				originalName = ""
			}
		}
	} else {
		return "", nil, nil, "请提供图片内容（上传文件、Base64 或图片地址）"
	}
	_, ext, err := s.media.ValidateImage(data)
	if err != nil {
		return "", nil, nil, err.Error()
	}
	relPath, hash, mimeType, err := s.media.Save("outbound", data)
	if err != nil {
		return "", nil, err, ""
	}
	if originalName == "" {
		originalName = "image" + ext
	}
	mediaID := ""
	if cached, cerr := s.store.GetMediaUploadCache(bot.ID, hash, "image"); cerr == nil && cached.WecomMediaID != "" {
		if exp, perr := time.Parse(time.RFC3339, cached.ExpiresAt); perr == nil && time.Now().UTC().Add(2*time.Minute).Before(exp) {
			mediaID = cached.WecomMediaID
		}
	}
	if mediaID == "" {
		uploadCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		id, uerr := s.wecom.UploadMedia(uploadCtx, bot.ID, bot.CorpID, secret, "image", originalName, data)
		if uerr != nil {
			return "", nil, uerr, ""
		}
		mediaID = id
		expiresAt := time.Now().UTC().Add(48 * time.Hour).Format(time.RFC3339)
		if cerr := s.store.PutMediaUploadCache(&store.MediaUploadCache{
			BotID: bot.ID, SHA256: hash, MediaType: "image", WecomMediaID: mediaID, ExpiresAt: expiresAt,
		}); cerr != nil {
			slog.Warn("写入图片上传缓存失败", "error", cerr, "bot_id", bot.ID)
		}
	}
	rec := &store.MessageMedia{
		RelativePath: relPath,
		Mime:         mimeType,
		Size:         int64(len(data)),
		SHA256:       hash,
		OriginalName: originalName,
	}
	return mediaID, rec, nil, ""
}
