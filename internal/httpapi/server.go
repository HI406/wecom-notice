// Package httpapi 实现管理页面、管理 API、兼容推送接口、企业微信回调与后端读取 API。
package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"wecom-notice/internal/ai"
	"wecom-notice/internal/auth"
	"wecom-notice/internal/config"
	"wecom-notice/internal/media"
	"wecom-notice/internal/pipeline"
	"wecom-notice/internal/secure"
	"wecom-notice/internal/store"
	"wecom-notice/internal/webhook"
	"wecom-notice/internal/wecom"
	"wecom-notice/web"
)

// Server 聚合 HTTP 处理所需的全部依赖。
type Server struct {
	cfg      *config.Config
	store    *store.Store
	box      *secure.Box
	wecom    *wecom.Client
	hook     *webhook.Service
	pipeline *pipeline.Pipeline
	media    *media.Service
	ai       *ai.Client
	limiter  *auth.Limiter
	mux      *http.ServeMux
	assets   fs.FS
	htmls    map[string]string
	replay   *replayCache

	ipMu        sync.Mutex
	ipCache     string
	ipCacheTime time.Time

	// 定时发送调度器状态（可注入 schedNow 便于测试）。
	schedMu       sync.Mutex
	schedNow      func() time.Time
	schedStopCh   chan struct{}
	schedOnce     sync.Once
	schedStopOnce sync.Once

	lastMediaCleanup     time.Time
	lastRetentionCleanup time.Time
	schedulerRunning     bool

	permMu    sync.Mutex
	permCache map[int64]botAccessEntry

	pushLimiter *pushLimiter

	sendKeyTouchMu sync.Mutex
	sendKeyTouches map[int64]time.Time

	apiTokenTouchMu sync.Mutex
	apiTokenTouches map[int64]time.Time
}

// New 创建 HTTP 服务并注册所有路由。
//
// 参数：cfg 为运行配置；st 为存储；box 为加密盒；wc 为企业微信客户端；hook 为出站 webhook 服务；
// pl 为入站消息流水线；ms 为媒体存储服务；aiClient 为 AI 客户端（可为 nil）。
// 返回值：Server 实例；读取内嵌模板失败时返回 error。
func New(cfg *config.Config, st *store.Store, box *secure.Box, wc *wecom.Client, hook *webhook.Service, pl *pipeline.Pipeline, ms *media.Service, aiClient *ai.Client) (*Server, error) {
	s := &Server{
		cfg:         cfg,
		store:       st,
		box:         box,
		wecom:       wc,
		hook:        hook,
		pipeline:    pl,
		media:       ms,
		ai:          aiClient,
		limiter:     auth.NewLimiter(5, 15*time.Minute, 15*time.Minute),
		mux:         http.NewServeMux(),
		assets:      web.StaticFS(),
		htmls:       map[string]string{},
		replay:      newReplayCache(5 * time.Minute),
		schedNow:    time.Now,
		pushLimiter: newPushLimiter(cfg.PushRateLimitPerMin, cfg.PushRateBurst),
	}
	if ms != nil {
		ms.SetLimits(cfg.MediaMaxFileBytes, cfg.MediaStorageMaxMB<<20)
	}
	for _, name := range []string{"signin", "setup", "app"} {
		content, err := web.ReadTemplate(name)
		if err != nil {
			return nil, fmt.Errorf("读取页面模板 %s 失败: %w", name, err)
		}
		s.htmls[name] = content
	}
	s.registerRoutes()
	return s, nil
}

// Handler 返回带安全响应头、日志与 panic 恢复的顶层处理器。
//
// 参数：无。
// 返回值：http.Handler。
func (s *Server) Handler() http.Handler {
	return s.securityHeaders(s.recoverer(s.accessLog(s.adminCSRF(s.mux))))
}

// registerRoutes 注册全部路由。Go 1.22 的 ServeMux 支持方法与路径参数模式。
//
// 参数：无。
// 返回值：无。
func (s *Server) registerRoutes() {
	m := s.mux
	m.HandleFunc("GET /healthz", s.handleHealthz)
	m.HandleFunc("GET /favicon.ico", s.handleFavicon)
	// PWA：清单从根路径提供、Service Worker 必须位于根作用域才能接管全站静态资源。
	m.HandleFunc("GET /manifest.webmanifest", s.handleManifest)
	m.HandleFunc("GET /sw.js", s.handleServiceWorker)

	// 静态资源：逐个文件精确注册，避免与 /{route}/callback 动态模式冲突。
	if entries, err := fs.ReadDir(s.assets, "."); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := e.Name()
			m.HandleFunc("GET /assets/"+name, func(w http.ResponseWriter, r *http.Request) {
				s.serveAsset(w, r, name)
			})
		}
	}

	// 页面与认证
	m.HandleFunc("GET /signin", s.handleSigninPage)
	m.HandleFunc("GET /setup", s.handleSetupPage)
	m.HandleFunc("POST /setup", s.handleSetupSubmit)
	m.HandleFunc("POST /login", s.handleLogin)
	m.HandleFunc("POST /logout", s.handleLogout)
	m.HandleFunc("GET /api/public/captcha-config", s.handlePublicCaptchaConfig)
	m.HandleFunc("POST /api/public/login", s.handleCaptchaFreeLogin)
	m.HandleFunc("GET /api/admin/stats", s.handleStats)

	for _, p := range []string{"/", "/setup-wizard", "/send", "/messages", "/integrations", "/users", "/settings", "/bots", "/auto-reply", "/schedules"} {
		m.HandleFunc("GET "+p, s.handleAppPage)
	}

	// 管理 API
	m.HandleFunc("GET /api/admin/session", s.handleSession)
	m.HandleFunc("POST /api/admin/change-password", s.handleChangePassword)
	m.HandleFunc("POST /api/admin/totp/setup", s.handleTOTPSetup)
	m.HandleFunc("POST /api/admin/totp/enable", s.handleTOTPEnable)
	m.HandleFunc("POST /api/admin/totp/disable", s.handleTOTPDisable)
	m.HandleFunc("POST /api/admin/totp/recovery-codes/regenerate", s.handleTOTPRecoveryRegenerate)
	m.HandleFunc("POST /api/admin/users/{id}/reset-totp", s.handleUsersResetTOTP)
	m.HandleFunc("GET /api/admin/dashboard", s.handleDashboard)
	m.HandleFunc("GET /api/admin/guide/status", s.handleGuideStatus)

	// 机器人：v1 兼容别名（操作默认机器人）与 v2 多机器人接口。
	m.HandleFunc("GET /api/admin/bot", s.handleGetBot)
	m.HandleFunc("PUT /api/admin/bot", s.handleBotUpdate)
	m.HandleFunc("POST /api/admin/bot/verify", s.handleBotVerify)
	m.HandleFunc("POST /api/admin/bot/test-send", s.handleBotTestSend)
	m.HandleFunc("GET /api/admin/bot/test-send", s.handleBotTestSend)
	m.HandleFunc("POST /api/admin/bot/regenerate-sendkey", s.handleBotRegenerateSendKey)
	m.HandleFunc("POST /api/admin/bot/generate-callback", s.handleBotGenerateCallback)

	m.HandleFunc("GET /api/admin/bots", s.handleBotsList)
	m.HandleFunc("POST /api/admin/bots", s.handleBotsCreate)
	m.HandleFunc("GET /api/admin/bots/{id}", s.handleBotGet)
	m.HandleFunc("PUT /api/admin/bots/{id}", s.handleBotUpdate)
	m.HandleFunc("DELETE /api/admin/bots/{id}", s.handleBotDelete)
	m.HandleFunc("POST /api/admin/bots/{id}/verify", s.handleBotVerify)
	m.HandleFunc("POST /api/admin/bots/{id}/test-send", s.handleBotTestSend)
	m.HandleFunc("GET /api/admin/bots/{id}/test-send", s.handleBotTestSend)
	m.HandleFunc("POST /api/admin/bots/{id}/generate-callback", s.handleBotGenerateCallback)
	m.HandleFunc("POST /api/admin/bots/{id}/regenerate-sendkey", s.handleBotRegenerateSendKey)
	m.HandleFunc("GET /api/admin/bots/{id}/webhook", s.handleWebhookGet)
	m.HandleFunc("PUT /api/admin/bots/{id}/webhook", s.handleWebhookPut)
	m.HandleFunc("POST /api/admin/bots/{id}/webhook/test", s.handleWebhookTest)
	m.HandleFunc("GET /api/admin/bots/{id}/keywords", s.handleKeywordsList)
	m.HandleFunc("POST /api/admin/bots/{id}/keywords", s.handleKeywordsCreate)
	m.HandleFunc("POST /api/admin/bots/{id}/keywords/test", s.handleKeywordsTest)
	m.HandleFunc("PUT /api/admin/keywords/{id}", s.handleKeywordUpdate)
	m.HandleFunc("DELETE /api/admin/keywords/{id}", s.handleKeywordDelete)
	m.HandleFunc("POST /api/admin/keywords/{id}/duplicate", s.handleKeywordDuplicate)
	m.HandleFunc("GET /api/admin/bots/{id}/auto-reply-settings", s.handleAutoReplySettingsGet)
	m.HandleFunc("PUT /api/admin/bots/{id}/auto-reply-settings", s.handleAutoReplySettingsPut)
	m.HandleFunc("GET /api/admin/bots/{id}/sendkeys", s.handleBotSendKeysList)
	m.HandleFunc("POST /api/admin/bots/{id}/sendkeys", s.handleBotSendKeysCreate)
	m.HandleFunc("DELETE /api/admin/sendkeys/{id}", s.handleSendKeyDelete)

	// 配置导入导出、会话管理与一键诊断
	m.HandleFunc("POST /api/admin/config/export", s.handleConfigExport)
	m.HandleFunc("POST /api/admin/config/import/preview", s.handleConfigImportPreview)
	m.HandleFunc("POST /api/admin/config/import", s.handleConfigImportApply)
	m.HandleFunc("GET /api/admin/sessions", s.handleSessionsList)
	m.HandleFunc("DELETE /api/admin/sessions/{prefix}", s.handleSessionDelete)
	m.HandleFunc("GET /api/admin/diagnostics", s.handleDiagnostics)

	// 定时发送
	m.HandleFunc("GET /api/admin/schedules", s.handleSchedulesList)
	m.HandleFunc("POST /api/admin/schedules", s.handleScheduleCreate)
	m.HandleFunc("POST /api/admin/schedules/preview", s.handleSchedulePreview)
	m.HandleFunc("GET /api/admin/schedules/{id}", s.handleScheduleGet)
	m.HandleFunc("PUT /api/admin/schedules/{id}", s.handleScheduleUpdate)
	m.HandleFunc("DELETE /api/admin/schedules/{id}", s.handleScheduleDelete)
	m.HandleFunc("POST /api/admin/schedules/{id}/run", s.handleScheduleRunNow)

	m.HandleFunc("GET /api/admin/messages", s.handleMessagesList)
	m.HandleFunc("GET /api/admin/messages/export", s.handleMessagesExport)
	m.HandleFunc("GET /api/admin/messages/{id}", s.handleMessageDetail)
	m.HandleFunc("GET /api/admin/messages/{id}/media", s.handleAdminMessageMedia)
	m.HandleFunc("GET /api/admin/messages/{id}/thumb", s.handleAdminMessageThumb)

	m.HandleFunc("GET /api/admin/webhook", s.handleWebhookGet)
	m.HandleFunc("PUT /api/admin/webhook", s.handleWebhookPut)
	m.HandleFunc("POST /api/admin/webhook/test", s.handleWebhookTest)
	m.HandleFunc("GET /api/admin/deliveries", s.handleDeliveriesList)
	m.HandleFunc("POST /api/admin/deliveries/{id}/retry", s.handleDeliveryRetry)

	m.HandleFunc("GET /api/admin/tokens", s.handleTokensList)
	m.HandleFunc("POST /api/admin/tokens", s.handleTokensCreate)
	m.HandleFunc("DELETE /api/admin/tokens/{id}", s.handleTokenDelete)

	m.HandleFunc("GET /api/admin/settings", s.handleSettingsGet)
	m.HandleFunc("PUT /api/admin/settings", s.handleSettingsPut)
	m.HandleFunc("POST /api/admin/detect-public-ip", s.handleDetectPublicIP)

	// AI 辅助（v3.5）：全局设置、测试连接、用量统计与管理员手动摘要。
	m.HandleFunc("GET /api/admin/ai/settings", s.handleAISettingsGet)
	m.HandleFunc("PUT /api/admin/ai/settings", s.handleAISettingsPut)
	m.HandleFunc("POST /api/admin/ai/test", s.handleAITest)
	m.HandleFunc("GET /api/admin/ai/usage", s.handleAIUsage)
	m.HandleFunc("POST /api/admin/ai/summary", s.handleAISummary)

	m.HandleFunc("GET /api/admin/users", s.handleUsersList)
	m.HandleFunc("POST /api/admin/users", s.handleUsersCreate)
	m.HandleFunc("PUT /api/admin/users/{id}", s.handleUsersUpdate)
	m.HandleFunc("DELETE /api/admin/users/{id}", s.handleUsersDelete)
	m.HandleFunc("POST /api/admin/users/{id}/logout", s.handleUserLogoutAll)
	m.HandleFunc("GET /api/admin/audit", s.handleAuditList)
	m.HandleFunc("GET /api/admin/audit/export", s.handleAuditExport)
	m.HandleFunc("POST /api/admin/maintenance/cleanup", s.handleMaintenanceCleanup)

	// 后端读取 API
	m.HandleFunc("POST /api/v1/send", s.handleAPISend)
	m.HandleFunc("GET /api/v1/messages", s.handleAPIMessages)
	m.HandleFunc("GET /api/v1/messages/{id}/media", s.handleAPIMessageMedia)
	m.HandleFunc("GET /api/v1/messages/{id}/thumb", s.handleAPIMessageThumb)
	m.HandleFunc("GET /api/v1/media/{id}", s.handleSignedMedia)
	m.HandleFunc("GET /api/v1/media/{id}/thumb", s.handleSignedThumb)
	m.HandleFunc("GET /api/admin/media/storage", s.handleMediaStorage)
	m.HandleFunc("POST /api/admin/media/cleanup", s.handleMediaCleanup)

	// 仅开发模式：本地模拟企业微信回调
	m.HandleFunc("POST /api/dev/simulate-callback", s.handleDevSimulateCallback)

	// 兼容 WeComchan 的推送接口与回调接口（动态路由）
	m.HandleFunc("GET /{route}", s.handleSend)
	m.HandleFunc("POST /{route}", s.handleSend)
	m.HandleFunc("GET /{route}/callback", s.handleCallbackVerify)
	m.HandleFunc("POST /{route}/callback", s.handleCallbackReceive)
}

// handleHealthz 返回服务健康状态。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "version": s.cfg.Version})
}

// handleFavicon 返回一个空图标响应，避免被动态路由当成机器人路径。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleFavicon(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "image/svg+xml")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><rect width="32" height="32" rx="9" fill="#1f6f5c"/><path d="M9 11h14v9a2 2 0 0 1-2 2h-7l-3.5 3v-3H11a2 2 0 0 1-2-2z" fill="#fff"/></svg>`))
}

// handleManifest 返回 PWA 应用清单（manifest.webmanifest）。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleManifest(w http.ResponseWriter, r *http.Request) {
	data, err := fs.ReadFile(s.assets, "manifest.webmanifest")
	if err != nil {
		slog.Error("读取 PWA 清单失败", "error", err)
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/manifest+json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// handleServiceWorker 返回根作用域的 Service Worker 脚本，用于 PWA 安装与静态资源离线缓存。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleServiceWorker(w http.ResponseWriter, r *http.Request) {
	data, err := fs.ReadFile(s.assets, "sw.js")
	if err != nil {
		slog.Error("读取 Service Worker 失败", "error", err)
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Service-Worker-Allowed", "/")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// serveAsset 返回指定的内嵌静态资源。
//
// 参数：w 为响应写入器；r 为请求；name 为 static 目录下的文件名。
// 返回值：无。
func (s *Server) serveAsset(w http.ResponseWriter, r *http.Request, name string) {
	data, err := fs.ReadFile(s.assets, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ct := mime.TypeByExtension(path.Ext(name))
	if ct == "" {
		ct = "application/octet-stream"
	}
	if strings.HasSuffix(name, ".js") {
		ct = "application/javascript; charset=utf-8"
	}
	if strings.HasSuffix(name, ".css") {
		ct = "text/css; charset=utf-8"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "no-cache")
	// 内容哈希命名的 Service Worker 放在 /assets/ 下以获得长期缓存，
	// 仍须显式允许它接管根作用域；注册时由 theme.<hash>.js 指向本次构建文件。
	if strings.HasPrefix(name, "sw.") && strings.HasSuffix(name, ".js") {
		w.Header().Set("Service-Worker-Allowed", "/")
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// securityHeaders 为所有响应添加安全响应头。
//
// 参数：next 为下游处理器。
// 返回值：包装后的处理器。
func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		// CSP：允许本站资源与阿里云验证码脚本（o.alicdn.com / *.alicdn.com / *.aliyuncs.com）。
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self' https://o.alicdn.com https://*.alicdn.com; style-src 'self' 'unsafe-inline' https://*.alicdn.com; img-src 'self' data: https://*.alicdn.com; connect-src 'self' https://*.alicdn.com https://*.aliyuncs.com; frame-src https://*.alicdn.com https://*.aliyuncs.com; font-src 'self' data: https://*.alicdn.com; worker-src 'self'; manifest-src 'self'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'")
		if s.isHTTPS(r) {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		next.ServeHTTP(w, r)
	})
}

// recoverer 捕获处理过程中的 panic，记录日志并返回 500。
//
// 参数：next 为下游处理器。
// 返回值：包装后的处理器。
func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				slog.Error("HTTP 处理发生 panic", "panic", rec, "path", r.URL.Path)
				writeErr(w, http.StatusInternalServerError, "服务器内部错误")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// statusRecorder 记录响应状态码，供访问日志使用。
type statusRecorder struct {
	http.ResponseWriter
	status int
}

// WriteHeader 记录状态码并透传。
//
// 参数：code 为 HTTP 状态码。
// 返回值：无。
func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

// Write 在未显式写状态码时默认记录 200。
//
// 参数：b 为响应内容。
// 返回值：写入字节数与错误。
func (sr *statusRecorder) Write(b []byte) (int, error) {
	if sr.status == 0 {
		sr.status = http.StatusOK
	}
	return sr.ResponseWriter.Write(b)
}

// accessLog 记录访问日志（只记录路径，不记录查询参数与请求体，避免泄露 sendkey 等敏感信息）。
//
// 参数：next 为下游处理器。
// 返回值：包装后的处理器。
func (s *Server) accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		if rec.status == 0 {
			rec.status = http.StatusOK
		}
		slog.Info("http_request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"duration_ms", time.Since(start).Milliseconds(),
			"ip", clientIP(r),
		)
	})
}

// writeJSON 输出 JSON 响应。
//
// 参数：w 为响应写入器；status 为 HTTP 状态码；v 为待序列化对象。
// 返回值：无。
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Error("写入 JSON 响应失败", "error", err)
	}
}

// writeErr 输出统一格式的错误响应 {"error":"..."}。
//
// 参数：w 为响应写入器；status 为 HTTP 状态码；msg 为中文错误提示。
// 返回值：无。
func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// decodeJSON 解析请求体 JSON（限制大小），失败时自动写出错误响应。
//
// 参数：w 为响应写入器；r 为请求；dst 为反序列化目标；maxBytes 为最大字节数。
// 返回值：解析成功返回 true；失败返回 false（响应已写入）。
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any, maxBytes int64) bool {
	if maxBytes <= 0 {
		maxBytes = 1 << 20
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) || strings.Contains(err.Error(), "request body too large") {
			writeErr(w, http.StatusRequestEntityTooLarge, "请求内容过大")
			return false
		}
		if errors.Is(err, io.EOF) {
			writeErr(w, http.StatusBadRequest, "请求内容不能为空")
			return false
		}
		writeErr(w, http.StatusBadRequest, "请求格式不正确")
		return false
	}
	return true
}

// isHTTPS 判断当前请求是否通过 HTTPS 访问（兼容 PUBLIC_BASE_URL、反代/ESA 的 X-Forwarded-Proto）。
//
// 参数：r 为请求。
// 返回值：HTTPS 返回 true。
func (s *Server) isHTTPS(r *http.Request) bool {
	if strings.HasPrefix(strings.ToLower(s.cfg.PublicBaseURL), "https://") {
		return true
	}
	if r.TLS != nil {
		return true
	}
	if proto := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0])); proto == "https" {
		return true
	}
	return false
}

// clientIP 返回审计、限流与访问日志使用的客户端 IP。
//
// 只有直连对端是本机或内网反代时才读取代理头，绝不采信客户端可自带的
// X-Forwarded-For 首项或末项：测试证实公网请求注入该头会污染日志。
// 优先使用 ESA 托管转换在边缘覆盖写入的 Ali-Real-Client-IP；缺失或格式
// 非法时退回本机 Nginx 无条件写入的 X-Real-IP；再无则使用直连对端。
// 内网反代的部署约束见 docker-compose.yml（仅发布到 127.0.0.1）。
//
// 参数：r 为请求。
// 返回值：IP 字符串（未带端口）。
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	host = strings.TrimSpace(strings.Trim(host, "[]"))
	ip := net.ParseIP(host)
	if ip == nil {
		return host
	}
	if !ip.IsLoopback() && !ip.IsPrivate() && !ip.IsLinkLocalUnicast() {
		return ip.String()
	}
	// 直连对端是可信反代：仅接受单一、合法的 IP 头，避免夹带整条伪造链。
	for _, name := range []string{"Ali-Real-Client-IP", "X-Real-IP"} {
		if value := strings.TrimSpace(r.Header.Get(name)); value != "" {
			if forwarded := net.ParseIP(value); forwarded != nil {
				return forwarded.String()
			}
		}
	}
	return ip.String()
}

// requestBaseURL 返回站点根地址：优先使用 PUBLIC_BASE_URL，其次用 X-Forwarded-Host/Proto，最后回退到请求 Host。
//
// 参数：r 为请求。
// 返回值：形如 https://example.com 的根地址。
func (s *Server) requestBaseURL(r *http.Request) string {
	if s.cfg.PublicBaseURL != "" {
		return s.cfg.PublicBaseURL
	}
	scheme := "http"
	if s.isHTTPS(r) {
		scheme = "https"
	}
	host := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Host"), ",")[0])
	if host == "" {
		host = r.Host
	}
	return scheme + "://" + host
}

// adminCSRF 统一保护管理 API 的所有写请求，避免个别处理器遗漏 CSRF 校验。
// 只对 /api/admin/ 下的非安全方法生效；其他路由（登录、企微回调、推送 API 与读取 API）保持各自认证。
func (s *Server) adminCSRF(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/admin/") && r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			if !s.checkCSRF(w, r) {
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// checkCSRF 校验请求头 X-Requested-With 以及 Origin/Referer 同源，防止跨站请求伪造。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：校验通过返回 true；失败返回 false（响应已写入）。
func (s *Server) checkCSRF(w http.ResponseWriter, r *http.Request) bool {
	if strings.TrimSpace(r.Header.Get("X-Requested-With")) == "" {
		writeErr(w, http.StatusForbidden, "缺少必要的请求头，请刷新页面重试")
		return false
	}
	reqHost := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Host"), ",")[0])
	if reqHost == "" {
		reqHost = r.Host
	}
	// 配置了对外根地址时，以其中的域名作为同源校验基准（适配 ESA 回源时 Host 被改写的情况）。
	if s.cfg.PublicBaseURL != "" {
		if u, err := url.Parse(s.cfg.PublicBaseURL); err == nil && u.Host != "" {
			reqHost = u.Host
		}
	}
	origin := r.Header.Get("Origin")
	if origin != "" {
		u, err := url.Parse(origin)
		if err != nil || !strings.EqualFold(u.Host, reqHost) {
			writeErr(w, http.StatusForbidden, "请求来源校验失败")
			return false
		}
		return true
	}
	ref := r.Header.Get("Referer")
	if ref != "" {
		u, err := url.Parse(ref)
		if err != nil || !strings.EqualFold(u.Host, reqHost) {
			writeErr(w, http.StatusForbidden, "请求来源校验失败")
			return false
		}
	}
	return true
}

// sessionTokenHash 计算会话 Cookie 的 SHA-256 十六进制哈希。
//
// 参数：token 为 Cookie 原始值。
// 返回值：哈希字符串。
func sessionTokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// sha256Hex 返回任意字符串的 SHA-256 十六进制摘要。
//
// 参数：s 为输入字符串。
// 返回值：十六进制摘要。
func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// randomToken 生成指定字节数的 URL 安全随机串。
//
// 参数：n 为随机字节数。
// 返回值：base64url 编码字符串；随机源失败时返回 error。
func randomToken(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// randomAlphaNum 生成指定长度的字母数字随机串（用于回调 Token）。
//
// 参数：n 为长度。
// 返回值：随机字符串；随机源失败时返回 error。
func randomAlphaNum(n int) (string, error) {
	const charset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	out := make([]byte, n)
	for i := range buf {
		out[i] = charset[int(buf[i])%len(charset)]
	}
	return string(out), nil
}

// randomAESKey 生成 43 位 EncodingAESKey。
//
// 企业微信后台只接受字母和数字（不接受标准 base64 的 + 与 /），因此拒绝包含这两个字符的编码并重试。
// 参数：无。
// 返回值：43 位字母数字 EncodingAESKey；随机源失败或无法生成合规编码时返回 error。
func randomAESKey() (string, error) {
	buf := make([]byte, 32)
	for i := 0; i < 256; i++ {
		if _, err := rand.Read(buf); err != nil {
			return "", err
		}
		encoded := base64.RawStdEncoding.EncodeToString(buf)
		if !strings.ContainsAny(encoded, "+/") {
			return encoded, nil
		}
	}
	return "", errors.New("无法生成仅含字母数字的 EncodingAESKey")
}

// cookieName 是会话 Cookie 名。
const cookieName = "wn_session"

// sessionTTL 是会话有效期。
const sessionTTL = 12 * time.Hour

// issueSession 创建登录会话并写入 HttpOnly Cookie。
//
// 参数：w 为响应写入器；r 为请求；user 为已登录用户。
// 返回值：会话 token 哈希；创建失败返回 error。
func (s *Server) issueSession(w http.ResponseWriter, r *http.Request, user *store.User) (string, error) {
	token, err := randomToken(32)
	if err != nil {
		return "", fmt.Errorf("生成会话令牌失败: %w", err)
	}
	tokenHash := sessionTokenHash(token)
	now := time.Now().UTC()
	sess := &store.Session{
		TokenHash: tokenHash,
		UserID:    user.ID,
		CreatedAt: now.Format(time.RFC3339),
		ExpiresAt: now.Add(sessionTTL).Format(time.RFC3339),
		IP:        clientIP(r),
		UserAgent: truncate(r.UserAgent(), 200),
	}
	if err := s.store.CreateSession(sess); err != nil {
		return "", fmt.Errorf("保存会话失败: %w", err)
	}
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   s.isHTTPS(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(sessionTTL.Seconds()),
		Expires:  now.Add(sessionTTL),
	})
	return tokenHash, nil
}

// clearSessionCookie 清除浏览器中的会话 Cookie。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   s.isHTTPS(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
	})
}

// currentUser 从请求 Cookie 中解析当前登录用户与会话哈希。
//
// 参数：r 为请求。
// 返回值：用户、会话哈希与错误（未登录/过期/禁用）。
func (s *Server) currentUser(r *http.Request) (*store.User, string, error) {
	cookie, err := r.Cookie(cookieName)
	if err != nil || cookie.Value == "" {
		return nil, "", errors.New("未登录")
	}
	hash := sessionTokenHash(cookie.Value)
	user, err := s.store.GetSessionUser(hash)
	if err != nil {
		return nil, "", err
	}
	return user, hash, nil
}

// requireUser 要求请求已登录（任意角色）。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：用户、会话哈希与是否通过（未通过时已写入 401）。
func (s *Server) requireUser(w http.ResponseWriter, r *http.Request) (*store.User, string, bool) {
	user, hash, err := s.currentUser(r)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "登录已失效，请重新登录")
		return nil, "", false
	}
	return user, hash, true
}

// requireAdmin 要求请求已登录且角色为管理员。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：用户、会话哈希与是否通过（未通过时已写入 401/403）。
func (s *Server) requireAdmin(w http.ResponseWriter, r *http.Request) (*store.User, string, bool) {
	user, hash, ok := s.requireUser(w, r)
	if !ok {
		return nil, "", false
	}
	if user.Role != "admin" {
		writeErr(w, http.StatusForbidden, "只有管理员可以执行此操作")
		return nil, "", false
	}
	return user, hash, true
}

// audit 写审计日志（失败只记录错误日志，不影响主流程）。
//
// 参数：actor 为操作者；action 为动作；detail 为详情；ip 为来源 IP。
// 返回值：无。
func (s *Server) audit(actor, action, detail, ip string) {
	if err := s.store.AddAudit(actor, action, detail, ip); err != nil {
		slog.Error("写入审计日志失败", "error", err)
	}
}

// truncate 将字符串截断到最多 n 个字符（按 rune）。
//
// 参数：s 为输入；n 为上限。
// 返回值：截断后的字符串。
func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// replayCache 是内存级 nonce 去重缓存，防止企业微信回调被重放。
type replayCache struct {
	mu     sync.Mutex
	seen   map[string]time.Time
	window time.Duration
}

// newReplayCache 创建重放缓存。
//
// 参数：window 为保留窗口。
// 返回值：缓存实例。
func newReplayCache(window time.Duration) *replayCache {
	return &replayCache{seen: make(map[string]time.Time), window: window}
}

// Contains 判断 key 是否已在窗口内出现过（不写入记录）。
//
// 参数：key 为去重键。
// 返回值：出现过返回 true。
func (c *replayCache) Contains(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	if t, ok := c.seen[key]; ok && now.Sub(t) <= c.window {
		return true
	}
	return false
}

// Add 将 key 标记为已处理（窗口内重复请求会被识别）。
//
// 参数：key 为去重键。
// 返回值：无。
func (c *replayCache) Add(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seen[key] = time.Now()
}

// Seen 判断 key 是否在窗口内出现过；未出现则记录并返回 false。
//
// 参数：key 为去重键。
// 返回值：重复返回 true。
func (c *replayCache) Seen(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	if len(c.seen) > 2048 {
		for k, t := range c.seen {
			if now.Sub(t) > c.window {
				delete(c.seen, k)
			}
		}
	}
	if t, ok := c.seen[key]; ok && now.Sub(t) <= c.window {
		return true
	}
	c.seen[key] = now
	return false
}

// constantTimeEqual 以常量时间比较两个字符串。
//
// 参数：a、b 为待比较字符串。
// 返回值：相等返回 true。
func constantTimeEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// detectPublicIP 尽力探测服务器公网出口 IP（用于向导里提示加入企业微信可信 IP）。
//
// 参数：ctx 为上下文。
// 返回值：探测到的 IP 与错误。
func (s *Server) detectPublicIP(ctx context.Context) (string, error) {
	s.ipMu.Lock()
	if s.ipCache != "" && time.Since(s.ipCacheTime) < 10*time.Minute {
		ip := s.ipCache
		s.ipMu.Unlock()
		return ip, nil
	}
	s.ipMu.Unlock()

	client := &http.Client{Timeout: 4 * time.Second}
	candidates := []string{"https://4.ipw.cn", "https://api.ipify.org"}
	var lastErr error
	for _, u := range candidates {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			lastErr = err
			continue
		}
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 128))
		resp.Body.Close()
		ip := strings.TrimSpace(string(body))
		if net.ParseIP(ip) != nil {
			s.ipMu.Lock()
			s.ipCache = ip
			s.ipCacheTime = time.Now()
			s.ipMu.Unlock()
			return ip, nil
		}
		lastErr = errors.New("返回内容不是合法 IP")
	}
	if lastErr == nil {
		lastErr = errors.New("无法探测公网 IP")
	}
	return "", lastErr
}

// serveHTML 输出内嵌 HTML 页面。
//
// 参数：w 为响应写入器；name 为模板名。
// 返回值：无。
func (s *Server) serveHTML(w http.ResponseWriter, name string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(s.htmls[name]))
}
