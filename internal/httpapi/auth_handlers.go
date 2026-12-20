package httpapi

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"wecom-notice/internal/auth"
	"wecom-notice/internal/store"
)

// handleSigninPage 返回登录页；已登录或未初始化时自动跳转。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleSigninPage(w http.ResponseWriter, r *http.Request) {
	count, err := s.store.CountUsers()
	if err != nil {
		http.Error(w, "数据库暂时不可用", http.StatusInternalServerError)
		return
	}
	if count == 0 {
		http.Redirect(w, r, "/setup", http.StatusFound)
		return
	}
	if _, _, err := s.currentUser(r); err == nil {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	s.serveHTML(w, "signin")
}

// handleSetupPage 返回首次初始化页面；已完成初始化时跳转登录页。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleSetupPage(w http.ResponseWriter, r *http.Request) {
	count, err := s.store.CountUsers()
	if err != nil {
		http.Error(w, "数据库暂时不可用", http.StatusInternalServerError)
		return
	}
	if count > 0 {
		http.Redirect(w, r, "/signin", http.StatusFound)
		return
	}
	s.serveHTML(w, "setup")
}

// handleAppPage 返回管理后台单页应用外壳；未登录跳转登录页。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleAppPage(w http.ResponseWriter, r *http.Request) {
	if _, _, err := s.currentUser(r); err != nil {
		count, _ := s.store.CountUsers()
		if count == 0 {
			http.Redirect(w, r, "/setup", http.StatusFound)
			return
		}
		http.Redirect(w, r, "/signin", http.StatusFound)
		return
	}
	s.serveHTML(w, "app")
}

// effectiveCaptcha 返回当前生效的 ESA 验证码配置（数据库设置优先于环境变量）。
//
// 参数：无。
// 返回值：身份标、场景 ID、地域。
func (s *Server) effectiveCaptcha() (prefix, sceneID, region string) {
	prefix = s.cfg.CaptchaPrefix
	sceneID = s.cfg.CaptchaSceneID
	region = s.cfg.CaptchaRegion
	if v, ok, err := s.store.GetSetting("captcha_prefix"); err == nil && ok && strings.TrimSpace(v) != "" {
		prefix = strings.TrimSpace(v)
	}
	if v, ok, err := s.store.GetSetting("captcha_scene_id"); err == nil && ok && strings.TrimSpace(v) != "" {
		sceneID = strings.TrimSpace(v)
	}
	if v, ok, err := s.store.GetSetting("captcha_region"); err == nil && ok && strings.TrimSpace(v) != "" {
		region = strings.TrimSpace(v)
	}
	if region == "" {
		region = "cn"
	}
	return prefix, sceneID, region
}

// captchaEnabled 读取后台「是否启用 ESA AI 验证」开关（默认开启；读取失败时按开启处理，避免误降安全等级）。
//
// 参数：无。
// 返回值：true 表示需要人机验证；false 表示管理员已在后台暂时关闭。
func (s *Server) captchaEnabled() bool {
	v, ok, err := s.store.GetSetting("captcha_enabled")
	if err != nil {
		slog.Warn("读取人机验证开关失败，按开启处理", "error", err)
		return true
	}
	if !ok {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "0", "false", "off", "no":
		return false
	default:
		return true
	}
}

// handlePublicCaptchaConfig 返回登录页初始化验证码所需的公开配置。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handlePublicCaptchaConfig(w http.ResponseWriter, r *http.Request) {
	prefix, sceneID, region := s.effectiveCaptcha()
	writeJSON(w, http.StatusOK, map[string]any{
		"configured": prefix != "" && sceneID != "",
		"enabled":    s.captchaEnabled(),
		"prefix":     prefix,
		"sceneId":    sceneID,
		"region":     region,
		"devBypass":  s.cfg.DevMode,
	})
}

// handleSetupSubmit 处理首次初始化：验证部署交接码并创建管理员账号。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleSetupSubmit(w http.ResponseWriter, r *http.Request) {
	if !s.checkCSRF(w, r) {
		return
	}
	var req struct {
		SetupCode string `json:"setup_code"`
		Username  string `json:"username"`
		Password  string `json:"password"`
	}
	if !decodeJSON(w, r, &req, 64<<10) {
		return
	}
	ip := clientIP(r)
	count, err := s.store.CountUsers()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "数据库暂时不可用")
		return
	}
	if count > 0 {
		writeErr(w, http.StatusConflict, "系统已经完成初始化，请直接登录")
		return
	}
	key := "setup:" + ip
	if ok, wait := s.limiter.Allow(key); !ok {
		writeErr(w, http.StatusTooManyRequests, "尝试次数过多，请 "+itoa(wait)+" 秒后再试")
		return
	}
	if !constantTimeEqual(strings.TrimSpace(req.SetupCode), s.cfg.SetupCode) {
		s.limiter.Fail(key)
		s.audit("", "setup_failed", "部署交接码不正确", ip)
		writeErr(w, http.StatusForbidden, "部署交接码不正确，请查看部署文档或容器日志")
		return
	}
	username := strings.TrimSpace(req.Username)
	if err := auth.ValidateUsername(username); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := auth.ValidatePassword(req.Password); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		slog.Error("生成密码哈希失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "创建账号失败，请重试")
		return
	}
	user, err := s.store.CreateUser(username, hash, "admin")
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			writeErr(w, http.StatusConflict, "这个用户名已被使用")
			return
		}
		slog.Error("创建管理员失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "创建账号失败，请重试")
		return
	}
	s.limiter.Reset(key)
	if _, err := s.issueSession(w, r, user); err != nil {
		slog.Error("初始化后创建会话失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "登录状态创建失败，请重试")
		return
	}
	s.audit(user.Username, "setup_completed", "首次初始化完成并创建管理员", ip)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "user": publicUser(user)})
}

// handleLogin 处理登录请求（受 ESA AI 验证码规则保护）。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	s.processLogin(w, r, false)
}

// handleCaptchaFreeLogin 处理后台关闭人机验证时登录页使用的免验证登录入口。
// 仅当「是否启用 ESA AI 验证」开关关闭时可用；开关开启时一律拒绝，防止该入口被用来绕过人机验证。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleCaptchaFreeLogin(w http.ResponseWriter, r *http.Request) {
	if s.captchaEnabled() {
		slog.Warn("人机验证已启用，拒绝免验证登录请求", "ip", clientIP(r))
		s.audit("", "login_bypass_denied", "人机验证已启用时尝试访问免验证登录入口", clientIP(r))
		writeErr(w, http.StatusForbidden, "人机验证已启用，请通过登录页完成验证")
		return
	}
	s.processLogin(w, r, true)
}

// processLogin 执行登录校验、限流、会话签发与审计。
//
// 参数：w 为响应写入器；r 为请求；viaBypass 表示本次登录来自免人机验证入口。
// 返回值：无。
func (s *Server) processLogin(w http.ResponseWriter, r *http.Request, viaBypass bool) {
	if !s.checkCSRF(w, r) {
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
		TotpCode string `json:"totp_code"`
	}
	if !decodeJSON(w, r, &req, 64<<10) {
		return
	}
	ip := clientIP(r)
	username := strings.TrimSpace(req.Username)
	if username == "" || req.Password == "" {
		writeErr(w, http.StatusBadRequest, "请输入用户名和密码")
		return
	}
	ipKey := "login:ip:" + ip
	userKey := "login:user:" + ip + "|" + strings.ToLower(username)
	if ok, wait := s.limiter.Allow(ipKey); !ok {
		s.audit(username, "login_locked", "IP 维度尝试次数过多", ip)
		writeErr(w, http.StatusTooManyRequests, "尝试次数过多，请 "+itoa(wait)+" 秒后再试")
		return
	}
	if ok, wait := s.limiter.Allow(userKey); !ok {
		s.audit(username, "login_locked", "账号维度尝试次数过多", ip)
		writeErr(w, http.StatusTooManyRequests, "尝试次数过多，请 "+itoa(wait)+" 秒后再试")
		return
	}
	user, err := s.store.GetUserByUsername(username)
	totpRequired := err == nil && user != nil && !user.Disabled && user.TOTPEnabled
	if err != nil || user.Disabled || !auth.VerifyPassword(req.Password, user.PasswordHash) {
		s.limiter.Fail(ipKey)
		s.limiter.Fail(userKey)
		failMsg := "用户名或密码错误"
		if totpRequired {
			failMsg = "用户名、密码或动态验证码不正确"
		}
		s.audit(username, "login_failed", failMsg, ip)
		writeErr(w, http.StatusUnauthorized, failMsg)
		return
	}
	secondFactorMethod := ""
	if totpRequired {
		method, valid, ferr := s.verifyUserSecondFactor(user, req.TotpCode, time.Now())
		if ferr != nil {
			slog.Error("校验两步验证失败", "error", ferr, "username", user.Username)
			writeErr(w, http.StatusInternalServerError, "登录失败，请重试")
			return
		}
		if !valid {
			s.limiter.Fail(ipKey)
			s.limiter.Fail(userKey)
			detail := "动态验证码错误"
			if method == "replay" {
				detail = "动态验证码已被使用"
			}
			s.audit(username, "login_failed", detail, ip)
			writeErr(w, http.StatusUnauthorized, "用户名、密码或动态验证码不正确")
			return
		}
		secondFactorMethod = method
	}
	s.limiter.Reset(ipKey)
	s.limiter.Reset(userKey)
	_ = s.store.DeleteExpiredSessions()
	if _, err := s.issueSession(w, r, user); err != nil {
		slog.Error("创建会话失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "登录失败，请重试")
		return
	}
	_ = s.store.TouchLastLogin(user.ID)
	detail := "登录成功"
	if secondFactorMethod == "totp" {
		detail += "（动态验证码）"
	}
	if secondFactorMethod == "recovery" {
		detail += "（使用恢复码）"
		s.audit(user.Username, "totp_recovery_used", "使用一次性恢复码登录", ip)
	}
	if viaBypass {
		detail += "（管理员已在后台关闭 ESA AI 验证）"
		slog.Warn("用户通过免人机验证入口登录", "username", user.Username, "ip", ip)
	}
	s.audit(user.Username, "login_success", detail, ip)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "user": publicUser(user), "captcha_bypassed": viaBypass})
}

// handleLogout 销毁当前会话并清除 Cookie。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if !s.checkCSRF(w, r) {
		return
	}
	if cookie, err := r.Cookie(cookieName); err == nil && cookie.Value != "" {
		hash := sessionTokenHash(cookie.Value)
		if user, err := s.store.GetSessionUser(hash); err == nil && user != nil {
			s.audit(user.Username, "logout", "退出登录", clientIP(r))
		}
		_ = s.store.DeleteSession(hash)
	}
	s.clearSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleSession 返回当前登录用户信息。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": publicUser(user)})
}

// handleChangePassword 修改当前登录用户自己的密码，并使其他设备会话失效。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	if !s.checkCSRF(w, r) {
		return
	}
	user, currentHash, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if !decodeJSON(w, r, &req, 64<<10) {
		return
	}
	if !auth.VerifyPassword(req.CurrentPassword, user.PasswordHash) {
		s.audit(user.Username, "password_change_failed", "当前密码不正确", clientIP(r))
		writeErr(w, http.StatusBadRequest, "当前密码不正确")
		return
	}
	if err := auth.ValidatePassword(req.NewPassword); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	hash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		slog.Error("生成密码哈希失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "修改密码失败，请重试")
		return
	}
	if err := s.store.UpdateUserPassword(user.ID, hash); err != nil {
		slog.Error("更新密码失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "修改密码失败，请重试")
		return
	}
	_ = s.store.DeleteOtherSessions(user.ID, currentHash)
	s.audit(user.Username, "password_changed", "修改了登录密码", clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// publicUser 返回可安全暴露给前端的用户字段。
//
// 参数：u 为账号记录。
// 返回值：不含密码哈希的 map。
func publicUser(u *store.User) map[string]any {
	return map[string]any{
		"id":              u.ID,
		"username":        u.Username,
		"role":            u.Role,
		"disabled":        u.Disabled,
		"created_at":      u.CreatedAt,
		"last_login_at":   u.LastLoginAt,
		"totp_enabled":    u.TOTPEnabled,
		"totp_enabled_at": u.TOTPEnabledAt,
	}
}

// itoa 将整数转为十进制字符串（避免多处导入 strconv）。
//
// 参数：n 为整数。
// 返回值：十进制字符串。
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// errNotFound 判断错误是否为记录不存在。
//
// 参数：err 为错误。
// 返回值：是记录不存在返回 true。
func errNotFound(err error) bool {
	return errors.Is(err, store.ErrNotFound)
}

// nowTime 返回当前时间，便于测试替换（保留扩展点）。
//
// 参数：无。
// 返回值：当前时间。
func nowTime() time.Time { return time.Now() }
