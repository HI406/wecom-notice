package httpapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
	"time"

	"wecom-notice/internal/auth"
	"wecom-notice/internal/store"
)

// v34DoJSON 使用独立 Cookie 客户端发送 JSON 请求并解析响应体。
//
// 参数：t 为测试对象；client 为 HTTP 客户端；method/urlStr 为请求方法与地址；body 为请求体（可为 nil）；withHeader 表示是否附加 X-Requested-With。
// 返回值：HTTP 响应与解析后的 JSON map（解析失败时为空 map）。
func v34DoJSON(t *testing.T, client *http.Client, method, urlStr string, body any, withHeader bool) (*http.Response, map[string]any) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("序列化请求失败: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, urlStr, reader)
	if err != nil {
		t.Fatalf("构造请求失败: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if withHeader {
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("请求失败 %s %s: %v", method, urlStr, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return resp, out
}

// newV34Client 创建带独立 Cookie 罐的 HTTP 客户端。
//
// 参数：无。
// 返回值：新的 HTTP 客户端。
func newV34Client() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, Timeout: 20 * time.Second}
}

// currentTOTPCode 基于密钥与时间偏移生成动态验证码，便于测试单步校验与防重放。
//
// 参数：t 为测试对象；secret 为 Base32 密钥；offsetSteps 为相对当前时间步的偏移。
// 返回值：6 位动态验证码。
func currentTOTPCode(t *testing.T, secret string, offsetSteps int64) string {
	t.Helper()
	key, err := auth.DecodeTOTPSecret(secret)
	if err != nil {
		t.Fatalf("解码 TOTP 密钥失败: %v", err)
	}
	step := time.Now().Unix()/30 + offsetSteps
	return auth.GenerateTOTPCode(key, step)
}

// TestV34TOTPLoginRecoveryAndReset 覆盖 TOTP 设置、登录动态码校验、防重放、恢复码、关闭与管理员重置。
func TestV34TOTPLoginRecoveryAndReset(t *testing.T) {
	e := newTestEnv(t, true)
	e.setupAdmin("admin", "AdminPass!2026")

	// 1) 设置并开启两步验证。
	resp, data := e.do("POST", "/api/admin/totp/setup", map[string]any{}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("TOTP setup 失败: %d %s", resp.StatusCode, string(data))
	}
	setup := decodeMap(t, data)
	secret, _ := setup["secret"].(string)
	if secret == "" || !strings.HasPrefix(fmt.Sprint(setup["otpauth_url"]), "otpauth://totp/") {
		t.Fatalf("setup 返回内容异常: %+v", setup)
	}
	if qrSVG := fmt.Sprint(setup["qr_svg"]); !strings.HasPrefix(qrSVG, `<svg `) || !strings.Contains(qrSVG, `viewBox="0 0 `) {
		t.Fatalf("setup 应返回内联 SVG 二维码: %s", qrSVG)
	}
	resp, data = e.do("POST", "/api/admin/totp/enable", map[string]any{"code": currentTOTPCode(t, secret, 0)}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("启用 TOTP 失败: %d %s", resp.StatusCode, string(data))
	}
	enableRes := decodeMap(t, data)
	codesAny, _ := enableRes["recovery_codes"].([]any)
	if len(codesAny) != 10 {
		t.Fatalf("应返回 10 个恢复码，实际 %d", len(codesAny))
	}
	recoveryCode := fmt.Sprint(codesAny[0])
	resp, data = e.do("GET", "/api/admin/settings", nil, false, nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, data)["totp_enabled"] != true {
		t.Fatalf("设置接口应显示已开启 TOTP: %d %s", resp.StatusCode, string(data))
	}

	// 2) 退出后：错误密码提示保持统一；缺少动态码与错误动态码均 401。
	e.logout()
	resp, data = e.login("admin", "WrongPass!2026")
	if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(string(data), "用户名、密码或动态验证码不正确") {
		t.Fatalf("开启 TOTP 后密码错误提示应统一: %d %s", resp.StatusCode, string(data))
	}
	resp, _ = e.login("admin", "AdminPass!2026")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("缺失动态码登录应 401，实际 %d", resp.StatusCode)
	}
	// 动态码错误。
	resp, _ = e.do("POST", "/login", map[string]string{"username": "admin", "password": "AdminPass!2026", "totp_code": "000000"}, true, nil)
	if resp.StatusCode != http.StatusUnauthorized && currentTOTPCode(t, secret, 0) != "000000" {
		t.Fatalf("错误动态码登录应 401，实际 %d", resp.StatusCode)
	}

	// 3) 正确动态码登录成功后，同一动态码不得重放。
	codeNow := currentTOTPCode(t, secret, 0)
	resp, data = e.do("POST", "/login", map[string]string{"username": "admin", "password": "AdminPass!2026", "totp_code": codeNow}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("正确动态码登录失败: %d %s", resp.StatusCode, string(data))
	}
	e.logout()
	resp, _ = e.do("POST", "/login", map[string]string{"username": "admin", "password": "AdminPass!2026", "totp_code": codeNow}, true, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("重放同一动态码应 401，实际 %d", resp.StatusCode)
	}

	// 4) 恢复码可登录一次，重复使用无效。
	resp, data = e.do("POST", "/login", map[string]string{"username": "admin", "password": "AdminPass!2026", "totp_code": recoveryCode}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("恢复码登录失败: %d %s", resp.StatusCode, string(data))
	}
	freshClient := newV34Client()
	resp, _ = v34DoJSON(t, freshClient, "POST", e.baseURL+"/login", map[string]string{"username": "admin", "password": "AdminPass!2026", "totp_code": recoveryCode}, true)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("恢复码重复使用应 401，实际 %d", resp.StatusCode)
	}

	// 5) 当前时间步动态码已被首次登录使用，使用下一时间步动态码关闭两步验证。
	resp, data = e.do("POST", "/api/admin/totp/disable", map[string]any{"password": "AdminPass!2026", "code": currentTOTPCode(t, secret, 1)}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("关闭 TOTP 失败: %d %s", resp.StatusCode, string(data))
	}
	e.logout()
	resp, data = e.login("admin", "AdminPass!2026")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("关闭 TOTP 后仅密码登录应成功: %d %s", resp.StatusCode, string(data))
	}

	// 6) 再次开启后由管理员重置 TOTP，可直接用密码登录。
	resp, data = e.do("POST", "/api/admin/totp/setup", map[string]any{}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("二次 setup 失败: %d %s", resp.StatusCode, string(data))
	}
	secret2 := decodeMap(t, data)["secret"].(string)
	if resp, data = e.do("POST", "/api/admin/totp/enable", map[string]any{"code": currentTOTPCode(t, secret2, 0)}, true, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("二次启用 TOTP 失败: %d %s", resp.StatusCode, string(data))
	}
	resp, data = e.do("GET", "/api/admin/session", nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读取会话失败: %d", resp.StatusCode)
	}
	userMap, _ := decodeMap(t, data)["user"].(map[string]any)
	adminID := int64(userMap["id"].(float64))
	resp, data = e.do("POST", fmt.Sprintf("/api/admin/users/%d/reset-totp", adminID), map[string]any{}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("管理员重置 TOTP 失败: %d %s", resp.StatusCode, string(data))
	}
	e.logout()
	resp, data = e.login("admin", "AdminPass!2026")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("重置后密码登录应成功: %d %s", resp.StatusCode, string(data))
	}
}

// TestV34MemberBotPermissions 覆盖受限成员仅能访问被授权机器人的接口数据。
func TestV34MemberBotPermissions(t *testing.T) {
	e := newTestEnv(t, true)
	e.setupAdmin("admin", "AdminPass!2026")
	e.configureBot()
	bots, err := e.st.ListBots()
	if err != nil || len(bots) == 0 {
		t.Fatalf("读取机器人失败: %v", err)
	}
	bot1 := bots[0]
	bot2, err := e.st.CreateBot(&store.Bot{Name: "机器人二号", RouteSuffix: "second", CorpID: "ww2", AgentID: 1000003, Enabled: true})
	if err != nil {
		t.Fatalf("创建第二个机器人失败: %v", err)
	}
	// 给两个机器人分别写入一条消息，用于校验列表与详情隔离。
	if _, err := e.st.InsertMessage(&store.Message{BotID: bot1.ID, Direction: "out", MsgType: "text", Content: "bot1 消息", Source: "api"}); err != nil {
		t.Fatalf("创建消息 1 失败: %v", err)
	}
	msg2ID, err := e.st.InsertMessage(&store.Message{BotID: bot2.ID, Direction: "out", MsgType: "text", Content: "bot2 消息", Source: "api"})
	if err != nil {
		t.Fatalf("创建消息 2 失败: %v", err)
	}

	// 创建受限成员，仅授权 bot1。
	resp, data := e.do("POST", "/api/admin/users", map[string]any{
		"username": "member1", "password": "MemberPass!2026", "role": "member", "bot_ids": []int64{bot1.ID},
	}, true, nil)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("创建成员失败: %d %s", resp.StatusCode, string(data))
	}

	// 成员独立会话登录，并清理鉴权缓存以确保重新加载。
	mc := newV34Client()
	resp, mdata := v34DoJSON(t, mc, "POST", e.baseURL+"/login", map[string]string{"username": "member1", "password": "MemberPass!2026"}, true)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("成员登录失败: %d %+v", resp.StatusCode, mdata)
	}
	e.api.invalidateAllBotAccess()

	// 机器人列表仅返回被授权机器人。
	resp, mdata = v34DoJSON(t, mc, "GET", e.baseURL+"/api/admin/bots", nil, false)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("成员读取机器人列表失败: %d %+v", resp.StatusCode, mdata)
	}
	listAny, _ := mdata["bots"].([]any)
	if len(listAny) != 1 {
		t.Fatalf("受限成员应只看到 1 个机器人，实际 %d", len(listAny))
	}

	// 消息列表只包含被授权机器人的消息。
	resp, mdata = v34DoJSON(t, mc, "GET", e.baseURL+"/api/admin/messages", nil, false)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("成员读取消息列表失败: %d %+v", resp.StatusCode, mdata)
	}
	rawList, _ := mdata["messages"].([]any)
	if len(rawList) != 1 || fmt.Sprint(rawList[0].(map[string]any)["content"]) != "bot1 消息" {
		t.Fatalf("受限成员消息列表过滤异常: %+v", rawList)
	}

	// 显式查询未授权机器人消息与详情应 403。
	resp, _ = v34DoJSON(t, mc, "GET", e.baseURL+fmt.Sprintf("/api/admin/messages?bot_id=%d", bot2.ID), nil, false)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("未授权机器人消息列表应 403，实际 %d", resp.StatusCode)
	}
	resp, _ = v34DoJSON(t, mc, "GET", e.baseURL+fmt.Sprintf("/api/admin/messages/%d", msg2ID), nil, false)
	if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusNotFound {
		t.Fatalf("未授权机器人消息详情应 403/404，实际 %d", resp.StatusCode)
	}
	// 统计接口显式指定未授权机器人应 403，默认合并仅包含被授权机器人。
	resp, _ = v34DoJSON(t, mc, "GET", e.baseURL+fmt.Sprintf("/api/admin/stats?days=7&bot_id=%d", bot2.ID), nil, false)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("未授权机器人统计应 403，实际 %d", resp.StatusCode)
	}
	resp, mdata = v34DoJSON(t, mc, "GET", e.baseURL+"/api/admin/stats?days=7", nil, false)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("成员读取统计失败: %d %+v", resp.StatusCode, mdata)
	}
	botStats, _ := mdata["bots"].([]any)
	for _, item := range botStats {
		row, _ := item.(map[string]any)
		if fmt.Sprint(row["name"]) == bot2.Name {
			t.Fatalf("统计结果不应包含未授权机器人: %+v", row)
		}
	}
}

// TestV34RateLimitTokenExpiryAndSendKeyCap 覆盖推送限流、读取 Token 过期与额外推送令牌数量上限。
func TestV34RateLimitTokenExpiryAndSendKeyCap(t *testing.T) {
	e := newTestEnv(t, true)
	e.setupAdmin("admin", "AdminPass!2026")
	_, sendKey := e.configureBot()
	bots, _ := e.st.ListBots()
	botID := bots[0].ID

	// 1) 推送限流：token bucket 2/s、突发 1，第一次成功，第二次 429 且 errcode 42901。
	e.api.pushLimiter = newPushLimiter(2, 1)
	authHeader := map[string]string{"Authorization": "Bearer " + sendKey}
	resp, data := e.do("POST", "/api/v1/send", map[string]any{"msg_type": "text", "msg": "限流测试 1"}, false, authHeader)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("首次推送应成功: %d %s", resp.StatusCode, string(data))
	}
	resp, data = e.do("POST", "/api/v1/send", map[string]any{"msg_type": "text", "msg": "限流测试 2"}, false, authHeader)
	if resp.StatusCode != http.StatusTooManyRequests || decodeMap(t, data)["errcode"].(float64) != 42901 {
		t.Fatalf("突发超限应 429/42901，实际 %d %s", resp.StatusCode, string(data))
	}

	// 2) 读取 Token 过期：写入过去时间后调用应 401 且提示过期。
	plain := "wnr_expired_token_for_test"
	hash := sha256.Sum256([]byte(plain))
	tok, err := e.st.CreateAPITokenWithExpiry("过期令牌", "read", hex.EncodeToString(hash[:]), "hint", botID, time.Now().UTC().Add(-time.Hour).Format(time.RFC3339))
	if err != nil || tok == nil {
		t.Fatalf("创建过期 Token 失败: %v", err)
	}
	resp, data = e.do("GET", "/api/v1/messages", nil, false, map[string]string{"Authorization": "Bearer " + plain})
	if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(string(data), "expired") {
		t.Fatalf("过期 Token 应 401 expired，实际 %d %s", resp.StatusCode, string(data))
	}
	// 未过期 Token 可正常访问。
	plainValid := "wnr_valid_token_for_test"
	hash2 := sha256.Sum256([]byte(plainValid))
	if _, err := e.st.CreateAPITokenWithExpiry("有效令牌", "read", hex.EncodeToString(hash2[:]), "hint", botID, time.Now().UTC().Add(time.Hour).Format(time.RFC3339)); err != nil {
		t.Fatalf("创建有效 Token 失败: %v", err)
	}
	resp, data = e.do("GET", "/api/v1/messages", nil, false, map[string]string{"Authorization": "Bearer " + plainValid})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("有效 Token 访问失败: %d %s", resp.StatusCode, string(data))
	}
	// 通过管理接口创建带有效期的 Token，返回 expires_at。
	resp, data = e.do("POST", "/api/admin/tokens", map[string]any{"name": "带有效期", "bot_id": botID, "expires_in_days": 30}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("创建带有效期 Token 失败: %d %s", resp.StatusCode, string(data))
	}
	if fmt.Sprint(decodeMap(t, data)["expires_at"]) == "" {
		t.Fatalf("管理接口应返回 expires_at: %s", string(data))
	}

	// 3) 额外推送令牌上限 20 个。
	for i := 1; i <= 20; i++ {
		endpoint := fmt.Sprintf("/api/admin/bots/%d/sendkeys", botID)
		resp, data = e.do("POST", endpoint, map[string]any{"name": fmt.Sprintf("key-%d", i)}, true, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("第 %d 个额外令牌创建失败: %d %s", i, resp.StatusCode, string(data))
		}
	}
	resp, data = e.do("POST", fmt.Sprintf("/api/admin/bots/%d/sendkeys", botID), map[string]any{"name": "key-over"}, true, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("超过 20 个额外令牌应 400，实际 %d %s", resp.StatusCode, string(data))
	}
}

// TestV34AuditFilterExportCleanupAndDiagnostics 覆盖审计筛选/CSV 导出、消息清理维护接口与诊断增强项。
func TestV34AuditFilterExportCleanupAndDiagnostics(t *testing.T) {
	e := newTestEnv(t, true)
	e.setupAdmin("admin", "AdminPass!2026")
	_, _ = e.configureBot()
	bots, _ := e.st.ListBots()
	botID := bots[0].ID

	// 制造一条登录失败审计记录。
	resp, data := e.do("POST", "/login", map[string]string{"username": "admin", "password": "WrongPass!2026"}, true, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("错误密码应 401，实际 %d %s", resp.StatusCode, string(data))
	}
	resp, data = e.do("GET", "/api/admin/audit?actor=admin&action=login_failed&page=1&size=20", nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("审计筛选失败: %d %s", resp.StatusCode, string(data))
	}
	auditMap := decodeMap(t, data)
	if _, ok := auditMap["total"]; !ok {
		t.Fatalf("审计接口应返回 total: %s", string(data))
	}
	logsAny, _ := auditMap["logs"].([]any)
	if len(logsAny) == 0 {
		t.Fatalf("筛选应返回登录失败记录: %s", string(data))
	}
	for _, item := range logsAny {
		row := item.(map[string]any)
		if row["action"] != "login_failed" || row["actor"] != "admin" {
			t.Fatalf("筛选结果包含不匹配记录: %+v", row)
		}
	}
	// CSV 导出应返回 BOM、表头并写入 audit_exported。
	req, _ := http.NewRequest("GET", e.baseURL+"/api/admin/audit/export?action=login_failed", nil)
	csvResp, err := e.client.Do(req)
	if err != nil {
		t.Fatalf("导出审计 CSV 失败: %v", err)
	}
	csvBody, _ := io.ReadAll(csvResp.Body)
	csvResp.Body.Close()
	if csvResp.StatusCode != http.StatusOK || !strings.HasPrefix(string(csvBody), "\ufeff") || !strings.Contains(string(csvBody), "login_failed") {
		t.Fatalf("审计 CSV 内容异常: %d %s", csvResp.StatusCode, string(csvBody))
	}

	// 写入一条旧消息与一条新消息，验证确认参数与清理结果。
	oldMsgID, err := e.st.InsertMessage(&store.Message{BotID: botID, Direction: "out", MsgType: "text", Content: "旧消息", Source: "api", CreatedAt: time.Now().UTC().AddDate(0, 0, -40).Format(time.RFC3339)})
	if err != nil {
		t.Fatalf("创建旧消息失败: %v", err)
	}
	freshMsgID, err := e.st.InsertMessage(&store.Message{BotID: botID, Direction: "out", MsgType: "text", Content: "新消息", Source: "api"})
	if err != nil {
		t.Fatalf("创建新消息失败: %v", err)
	}
	resp, _ = e.do("POST", "/api/admin/maintenance/cleanup", map[string]any{"days": 30, "confirm": false}, true, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("未确认清理应 400，实际 %d", resp.StatusCode)
	}
	resp, data = e.do("POST", "/api/admin/maintenance/cleanup", map[string]any{"days": 30, "confirm": true}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("清理消息失败: %d %s", resp.StatusCode, string(data))
	}
	if decodeMap(t, data)["messages_removed"].(float64) < 1 {
		t.Fatalf("应至少清理 1 条旧消息: %s", string(data))
	}
	if _, err := e.st.GetMessage(oldMsgID); err == nil {
		t.Fatal("旧消息应已被删除")
	}
	if _, err := e.st.GetMessage(freshMsgID); err != nil {
		t.Fatalf("新消息不应被删除: %v", err)
	}

	// 诊断接口应包含新增检查项（媒体存储、调度器、队列，以及已配置机器人的 gettoken）。
	resp, data = e.do("GET", "/api/admin/diagnostics", nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读取诊断失败: %d %s", resp.StatusCode, string(data))
	}
	checksAny, _ := decodeMap(t, data)["checks"].([]any)
	found := map[string]bool{}
	for _, item := range checksAny {
		row := item.(map[string]any)
		found[fmt.Sprint(row["id"])] = true
	}
	for _, id := range []string{"media_storage", "scheduler", "pipeline_queue", "gettoken"} {
		if !found[id] {
			t.Fatalf("诊断结果缺少 %s 检查项: %s", id, string(data))
		}
	}
}

// TestV34ExportV3SchedulesAndTokenExpiry 覆盖导出 v3 的定时计划与 Token 有效期往返兼容。
func TestV34ExportV3SchedulesAndTokenExpiry(t *testing.T) {
	e := newTestEnv(t, true)
	e.setupAdmin("admin", "AdminPass!2026")
	_, _ = e.configureBot()
	bots, _ := e.st.ListBots()
	botID := bots[0].ID

	// 创建定时计划与带有效期的读取 Token。
	resp, data := e.do("POST", "/api/admin/schedules", map[string]any{
		"bot_id": botID, "name": "每日提醒", "enabled": true, "schedule_type": "daily",
		"time_of_day": "09:00", "timezone": "Asia/Shanghai", "msg_type": "text", "content": "早上好",
	}, true, nil)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("创建定时计划失败: %d %s", resp.StatusCode, string(data))
	}
	resp, data = e.do("POST", "/api/admin/tokens", map[string]any{"name": "导出令牌", "bot_id": botID, "expires_in_days": 30}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("创建 Token 失败: %d %s", resp.StatusCode, string(data))
	}
	tokenItem, _ := decodeMap(t, data)["item"].(map[string]any)
	if tokenItem == nil || fmt.Sprint(tokenItem["expires_at"]) == "" || fmt.Sprint(tokenItem["expires_at"]) == "<nil>" {
		t.Fatalf("Token 应带 expires_at: %s", string(data))
	}

	// 导出配置并确认版本为 3。
	resp, data = e.do("POST", "/api/admin/config/export", map[string]any{"password": "ExportPass!2026"}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("导出失败: %d %s", resp.StatusCode, string(data))
	}
	exportData := string(data)
	if !strings.Contains(exportData, `"version":3`) {
		t.Fatalf("导出信封版本应为 3: %s", exportData)
	}
	// 删除定时计划，确认导入能恢复。
	resp, data = e.do("GET", "/api/admin/schedules", nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读取定时计划失败: %d %s", resp.StatusCode, string(data))
	}
	schedulesAny, _ := decodeMap(t, data)["schedules"].([]any)
	if len(schedulesAny) == 0 {
		t.Fatalf("定时计划列表为空: %s", string(data))
	}
	schedID := int64(schedulesAny[0].(map[string]any)["id"].(float64))
	resp, _ = e.do("DELETE", fmt.Sprintf("/api/admin/schedules/%d", schedID), nil, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("删除定时计划失败: %d", resp.StatusCode)
	}

	// 预览应显示定时计划总数。
	previewURL := "/api/admin/config/import/preview"
	resp, data = e.do("POST", previewURL, map[string]any{"export_data": exportData, "password": "ExportPass!2026"}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("导入预览失败: %d %s", resp.StatusCode, string(data))
	}
	summary, _ := decodeMap(t, data)["summary"].(map[string]any)
	if summary["scheduled_total"].(float64) < 1 {
		t.Fatalf("预览应包含定时计划数量: %s", string(data))
	}

	// overwrite 导入恢复定时计划并保留 Token 有效期。
	resp, data = e.do("POST", "/api/admin/config/import", map[string]any{
		"export_data": exportData, "password": "ExportPass!2026", "mode": "overwrite",
	}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("导入失败: %d %s", resp.StatusCode, string(data))
	}
	result, _ := decodeMap(t, data)["result"].(map[string]any)
	if result == nil || result["schedules_imported"].(float64) < 1 {
		t.Fatalf("导入结果应包含 schedules_imported: %s", string(data))
	}
	resp, data = e.do("GET", "/api/admin/schedules", nil, false, nil)
	schedulesAny, _ = decodeMap(t, data)["schedules"].([]any)
	if len(schedulesAny) == 0 || schedulesAny[0].(map[string]any)["name"] != "每日提醒" {
		t.Fatalf("导入后定时计划未恢复: %s", string(data))
	}
	tokens, err := e.st.ListAPITokens("read")
	if err != nil {
		t.Fatalf("读取 Token 列表失败: %v", err)
	}
	foundExpiry := false
	for _, tok := range tokens {
		if tok.Name == "导出令牌" && tok.ExpiresAt != "" {
			foundExpiry = true
		}
	}
	if !foundExpiry {
		t.Fatalf("导入后 Token 有效期未保留: %+v", tokens)
	}
	// 确保 URL 包被使用（保持导入项完整）。
	_ = url.Values{}
}
