package httpapi

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"wecom-notice/internal/auth"
	"wecom-notice/internal/store"
)

// totpIssuer 是身份验证器中展示的签发方名称。
const totpIssuer = "WeCom Notice"

// verifyUserSecondFactor 校验账号的第二因素（6 位 TOTP 动态码或一次性恢复码）。
// TOTP 校验成功后会原子推进已使用时间步防止重放；恢复码使用后立即从列表移除。
//
// 参数：user 为账号记录；code 为用户输入；now 为当前时间。
// 返回值：method 为 "totp" 或 "recovery"（失败为空串）；ok 是否通过；err 为内部存储/解密错误。
func (s *Server) verifyUserSecondFactor(user *store.User, code string, now time.Time) (string, bool, error) {
	cleaned := strings.TrimSpace(code)
	if cleaned == "" || user == nil || !user.TOTPEnabled {
		return "", false, nil
	}
	if len(cleaned) == 6 {
		secret, err := s.box.Decrypt(user.TOTPSecretEnc)
		if err != nil || secret == "" {
			slog.Error("解密用户 TOTP 密钥失败", "error", err, "user_id", user.ID)
			return "", false, err
		}
		step, ok := auth.ValidateTOTP(secret, cleaned, now, 1)
		if !ok {
			return "", false, nil
		}
		consumed, err := s.store.ConsumeUserTOTPStep(user.ID, step)
		if err != nil {
			return "", false, err
		}
		if !consumed {
			return "replay", false, nil
		}
		return "totp", true, nil
	}
	// 非 6 位数字视为恢复码：只存哈希，命中后删除。
	hashes := make([]string, 0)
	if user.TOTPRecoveryHashes != "" {
		if err := json.Unmarshal([]byte(user.TOTPRecoveryHashes), &hashes); err != nil {
			slog.Warn("解析恢复码哈希失败", "error", err, "user_id", user.ID)
			return "", false, nil
		}
	}
	target := auth.HashRecoveryCode(cleaned)
	idx := -1
	for i, h := range hashes {
		if h == target {
			idx = i
			break
		}
	}
	if idx < 0 {
		return "", false, nil
	}
	remaining := append(append([]string{}, hashes[:idx]...), hashes[idx+1:]...)
	encoded, err := json.Marshal(remaining)
	if err != nil {
		return "", false, err
	}
	if err := s.store.UpdateUserTOTPRecovery(user.ID, string(encoded)); err != nil {
		return "", false, err
	}
	return "recovery", true, nil
}

// handleTOTPSetup 为当前登录账号生成待确认的 TOTP 密钥与 otpauth 配置链接（10 分钟内有效）。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleTOTPSetup(w http.ResponseWriter, r *http.Request) {
	if !s.checkCSRF(w, r) {
		return
	}
	user, _, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	if user.TOTPEnabled {
		writeErr(w, http.StatusBadRequest, "当前账号已开启两步验证，如需更换请先关闭")
		return
	}
	secret, err := auth.GenerateTOTPSecret()
	if err != nil {
		slog.Error("生成 TOTP 密钥失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "生成两步验证密钥失败，请重试")
		return
	}
	enc, err := s.box.Encrypt(secret)
	if err != nil {
		slog.Error("加密 TOTP 密钥失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "生成两步验证密钥失败，请重试")
		return
	}
	expiresAt := time.Now().UTC().Add(10 * time.Minute).Format(time.RFC3339)
	if err := s.store.UpdateUserTOTPPending(user.ID, enc, expiresAt); err != nil {
		slog.Error("保存待确认 TOTP 密钥失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "保存两步验证配置失败，请重试")
		return
	}
	s.audit(user.Username, "totp_setup_started", "开始设置两步验证", clientIP(r))
	otpauthURL := auth.BuildOTPAuthURL(totpIssuer, user.Username, secret)
	qrSVG := ""
	if svg, qrErr := auth.EncodeQRCodeSVG(otpauthURL); qrErr != nil {
		slog.Warn("生成两步验证二维码失败，仅返回密钥与链接", "error", qrErr, "user_id", user.ID)
	} else {
		qrSVG = svg
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"secret":      secret,
		"otpauth_url": otpauthURL,
		"qr_svg":      qrSVG,
		"expires_at":  expiresAt,
	})
}

// handleTOTPEnable 校验待确认密钥生成的动态码并正式开启两步验证，返回一次性恢复码。
//
// 参数：w 为响应写入器；r 为请求（JSON：code）。
// 返回值：无。
func (s *Server) handleTOTPEnable(w http.ResponseWriter, r *http.Request) {
	if !s.checkCSRF(w, r) {
		return
	}
	user, _, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Code string `json:"code"`
	}
	if !decodeJSON(w, r, &req, 8<<10) {
		return
	}
	fresh, err := s.store.GetUserByID(user.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "读取账号信息失败")
		return
	}
	if fresh.TOTPPendingSecretEnc == "" {
		writeErr(w, http.StatusBadRequest, "请先点击开启两步验证生成密钥")
		return
	}
	if fresh.TOTPPendingExpiresAt == "" || time.Now().UTC().Format(time.RFC3339) > fresh.TOTPPendingExpiresAt {
		_ = s.store.ClearUserTOTPPending(user.ID)
		writeErr(w, http.StatusBadRequest, "密钥已过期，请重新生成")
		return
	}
	secret, err := s.box.Decrypt(fresh.TOTPPendingSecretEnc)
	if err != nil || secret == "" {
		slog.Error("解密待确认 TOTP 密钥失败", "error", err, "user_id", user.ID)
		writeErr(w, http.StatusInternalServerError, "校验动态验证码失败，请重试")
		return
	}
	if _, valid := auth.ValidateTOTP(secret, req.Code, time.Now(), 1); !valid {
		writeErr(w, http.StatusBadRequest, "动态验证码不正确，请确认手机时间准确后重试")
		return
	}
	codes, err := auth.GenerateRecoveryCodes(10)
	if err != nil {
		slog.Error("生成恢复码失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "生成恢复码失败，请重试")
		return
	}
	encodedHashes, err := json.Marshal(auth.HashRecoveryCodes(codes))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "生成恢复码失败，请重试")
		return
	}
	// 正式保存密钥时重新加密一次，避免直接复用待确认密文。
	enc, err := s.box.Encrypt(secret)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "保存两步验证配置失败，请重试")
		return
	}
	if err := s.store.EnableUserTOTP(user.ID, enc, string(encodedHashes), time.Now().UTC().Format(time.RFC3339)); err != nil {
		slog.Error("启用两步验证失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "启用两步验证失败，请重试")
		return
	}
	s.audit(user.Username, "totp_enabled", "开启了两步验证", clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "recovery_codes": codes})
}

// handleTOTPDisable 校验当前密码与第二因素（动态码或恢复码）后关闭两步验证。
//
// 参数：w 为响应写入器；r 为请求（JSON：password、code）。
// 返回值：无。
func (s *Server) handleTOTPDisable(w http.ResponseWriter, r *http.Request) {
	if !s.checkCSRF(w, r) {
		return
	}
	user, _, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if !decodeJSON(w, r, &req, 16<<10) {
		return
	}
	fresh, err := s.store.GetUserByID(user.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "读取账号信息失败")
		return
	}
	if !fresh.TOTPEnabled {
		writeErr(w, http.StatusBadRequest, "当前账号未开启两步验证")
		return
	}
	if !auth.VerifyPassword(req.Password, fresh.PasswordHash) {
		writeErr(w, http.StatusBadRequest, "密码或动态验证码不正确")
		return
	}
	if _, valid, ferr := s.verifyUserSecondFactor(fresh, req.Code, time.Now()); ferr != nil || !valid {
		writeErr(w, http.StatusBadRequest, "密码或动态验证码不正确")
		return
	}
	if err := s.store.DisableUserTOTP(user.ID); err != nil {
		slog.Error("关闭两步验证失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "关闭两步验证失败，请重试")
		return
	}
	s.audit(user.Username, "totp_disabled", "关闭了两步验证", clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleTOTPRecoveryRegenerate 校验密码与第二因素后重新生成 10 个恢复码（旧的全部失效）。
//
// 参数：w 为响应写入器；r 为请求（JSON：password、code）。
// 返回值：无。
func (s *Server) handleTOTPRecoveryRegenerate(w http.ResponseWriter, r *http.Request) {
	if !s.checkCSRF(w, r) {
		return
	}
	user, _, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if !decodeJSON(w, r, &req, 16<<10) {
		return
	}
	fresh, err := s.store.GetUserByID(user.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "读取账号信息失败")
		return
	}
	if !fresh.TOTPEnabled {
		writeErr(w, http.StatusBadRequest, "当前账号未开启两步验证")
		return
	}
	if !auth.VerifyPassword(req.Password, fresh.PasswordHash) {
		writeErr(w, http.StatusBadRequest, "密码或动态验证码不正确")
		return
	}
	if _, valid, ferr := s.verifyUserSecondFactor(fresh, req.Code, time.Now()); ferr != nil || !valid {
		writeErr(w, http.StatusBadRequest, "密码或动态验证码不正确")
		return
	}
	codes, err := auth.GenerateRecoveryCodes(10)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "生成恢复码失败，请重试")
		return
	}
	encoded, err := json.Marshal(auth.HashRecoveryCodes(codes))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "生成恢复码失败，请重试")
		return
	}
	if err := s.store.UpdateUserTOTPRecovery(user.ID, string(encoded)); err != nil {
		slog.Error("更新恢复码失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "保存恢复码失败，请重试")
		return
	}
	s.audit(user.Username, "totp_recovery_regenerated", "重新生成了两步验证恢复码", clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "recovery_codes": codes})
}

// handleUsersResetTOTP 管理员重置指定账号的两步验证（账号忘记验证器或恢复码时使用）。
//
// 参数：w 为响应写入器；r 为请求（路径参数 id）。
// 返回值：无。
func (s *Server) handleUsersResetTOTP(w http.ResponseWriter, r *http.Request) {
	if !s.checkCSRF(w, r) {
		return
	}
	operator, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(strings.TrimSpace(r.PathValue("id")), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "账号编号不合法")
		return
	}
	target, err := s.store.GetUserByID(id)
	if err != nil {
		if errIsNoRows(err) {
			writeErr(w, http.StatusNotFound, "账号不存在")
			return
		}
		writeErr(w, http.StatusInternalServerError, "读取账号失败")
		return
	}
	if err := s.store.DisableUserTOTP(id); err != nil {
		slog.Error("重置两步验证失败", "error", err, "user_id", id)
		writeErr(w, http.StatusInternalServerError, "重置两步验证失败，请重试")
		return
	}
	s.audit(operator.Username, "totp_reset", "重置了账号「"+target.Username+"」的两步验证", clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
