package httpapi

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"wecom-notice/internal/store"
)

// testPixelPNGBase64 是用于图片收发测试的 1x1 像素合法 PNG。
const testPixelPNGBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+ip1sAAAAASUVORK5CYII="

// TestMediaSendAndReceive 覆盖 v2.2 图片收发：出站 Base64 上传与缓存、textcard 之外的图片消息落库、入站图片下载、签名下载地址与 API 拉取。
//
// 参数：t 为测试上下文。
// 返回值：无。
func TestMediaSendAndReceive(t *testing.T) {
	env := newTestEnv(t, true)
	env.setupAdmin("admin", "AdminPass!2026")
	_, sendKey := env.configureBot()
	pngBytes, err := base64.StdEncoding.DecodeString(testPixelPNGBase64)
	if err != nil {
		t.Fatalf("解码测试 PNG 失败: %v", err)
	}

	// 配置出站 webhook 接收器，用于检查入站事件中的媒体信息。
	var mu sync.Mutex
	var events []map[string]any
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var ev map[string]any
		if err := json.NewDecoder(r.Body).Decode(&ev); err == nil {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer receiver.Close()
	resp, data := env.do("PUT", "/api/admin/webhook", map[string]any{"url": receiver.URL + "/hook", "enabled": true}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("配置 webhook 失败: %d %s", resp.StatusCode, string(data))
	}

	// 出站：管理端测试发送图片（DataURL），应上传至企业微信并写入媒体记录。
	resp, data = env.do("POST", "/api/admin/bot/test-send", map[string]any{
		"msg_type": "image", "image_base64": "data:image/png;base64," + testPixelPNGBase64,
	}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("测试发送图片失败: %d %s", resp.StatusCode, string(data))
	}
	firstMsgID := int64(decodeMap(t, data)["message_id"].(float64))
	if env.fakeAPI.uploadCalls != 1 {
		t.Fatalf("首次图片发送应上传 1 次，实际 %d", env.fakeAPI.uploadCalls)
	}
	env.fakeAPI.mu.Lock()
	firstPayload := env.fakeAPI.lastPayload
	env.fakeAPI.mu.Unlock()
	if firstPayload["msgtype"] != "image" {
		t.Fatalf("期望 msgtype=image，实际 %v", firstPayload["msgtype"])
	}
	sentImage, _ := firstPayload["image"].(map[string]any)
	if sentImage == nil || sentImage["media_id"] != "media-1" {
		t.Fatalf("图片消息未携带上传后的 media_id: %v", firstPayload)
	}

	// 管理端查询媒体文件。
	resp, data = env.do("GET", "/api/admin/messages/"+idStr(firstMsgID)+"/media", nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读取管理端消息图片失败: %d %s", resp.StatusCode, string(data))
	}
	if !bytes.Equal(data, pngBytes) {
		t.Fatalf("管理端下载的图片内容与原始 PNG 不一致")
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "image/png") {
		t.Fatalf("图片 Content-Type 应为 image/png，实际 %s", ct)
	}

	// 出站：通过 v1 推送 API 再次发送同一图片，应命中 media_id 缓存（不再上传）。
	resp, data = env.do("POST", "/api/v1/send", map[string]any{
		"msg_type": "image", "image_base64": testPixelPNGBase64, "msg": "",
	}, false, map[string]string{"Authorization": "Bearer " + sendKey})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("API 图片推送失败: %d %s", resp.StatusCode, string(data))
	}
	if got := decodeMap(t, data)["errcode"].(float64); got != 0 {
		t.Fatalf("API 图片推送返回错误: %s", string(data))
	}
	if env.fakeAPI.uploadCalls != 1 {
		t.Fatalf("相同图片应命中 media_id 缓存，实际上传次数 %d", env.fakeAPI.uploadCalls)
	}

	// 出站：非法图片与内网图片地址应被拒绝。
	resp, data = env.do("POST", "/api/admin/bot/test-send", map[string]any{"msg_type": "image", "image_base64": "not-an-image"}, true, nil)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(data), "Base64") {
		t.Fatalf("非法图片 Base64 应返回 400，实际 %d %s", resp.StatusCode, string(data))
	}
	resp, data = env.do("POST", "/api/admin/bot/test-send", map[string]any{"msg_type": "image", "image_url": "http://127.0.0.1:9/a.png"}, true, nil)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(data), "不允许") {
		t.Fatalf("内网图片 URL 应被 SSRF 防护拒绝，实际 %d %s", resp.StatusCode, string(data))
	}

	// 入站：模拟带图片的微信消息，pipeline 应异步下载并保存图片、附带入站事件媒体信息。
	env.fakeAPI.seedMedia("in-media-1", pngBytes, "image/png")
	resp, data = env.do("POST", "/api/dev/simulate-callback", map[string]any{
		"from": "img_user", "msg_type": "image", "media_id": "in-media-1",
	}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("模拟入站图片失败: %d %s", resp.StatusCode, string(data))
	}
	bot, err := env.st.GetDefaultBot()
	if err != nil {
		t.Fatalf("读取默认机器人失败: %v", err)
	}
	var inbound *store.Message
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if msg, gerr := env.st.LastInboundMessageForBot(bot.ID); gerr == nil && msg.Sender == "img_user" {
			if msg.HasMedia {
				inbound = msg
				break
			}
		}
		time.Sleep(40 * time.Millisecond)
	}
	if inbound == nil {
		t.Fatalf("入站图片消息未在预期时间内保存媒体")
	}
	if inbound.MsgType != "image" || inbound.Content != "[图片]" {
		t.Fatalf("入站图片消息类型/内容不符: type=%s content=%s", inbound.MsgType, inbound.Content)
	}
	if inbound.MediaMime != "image/png" || inbound.MediaSize != int64(len(pngBytes)) {
		t.Fatalf("入站图片元数据不符: mime=%s size=%d", inbound.MediaMime, inbound.MediaSize)
	}

	// 等待 webhook 事件并检查媒体签名下载地址。
	var event map[string]any
	deadline = time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		if len(events) > 0 {
			event = events[0]
		}
		mu.Unlock()
		if event != nil {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if event == nil {
		t.Fatalf("未收到入站图片 webhook 事件")
	}
	eventData, _ := event["data"].(map[string]any)
	evType, _ := event["event"].(string)
	if evType == "" {
		if t2, ok := event["type"].(string); ok {
			evType = t2
		}
	}
	if eventData == nil {
		eventData = event
	}
	mediaInfo, _ := eventData["media"].(map[string]any)
	if mediaInfo == nil || mediaInfo["available"] != true || mediaInfo["mime"] != "image/png" {
		t.Fatalf("webhook 事件缺少图片媒体信息: %v", event)
	}
	downloadURL, _ := mediaInfo["download_url"].(string)
	if !strings.HasPrefix(downloadURL, "https://wecom.test/api/v1/media/") {
		t.Fatalf("webhook 媒体下载地址应使用 PUBLIC_BASE_URL，实际 %q", downloadURL)
	}
	parsed, err := url.Parse(downloadURL)
	if err != nil {
		t.Fatalf("解析媒体下载地址失败: %v", err)
	}
	resp, data = env.do("GET", parsed.RequestURI(), nil, false, nil)
	if resp.StatusCode != http.StatusOK || !bytes.Equal(data, pngBytes) {
		t.Fatalf("签名媒体下载失败: status=%d len=%d", resp.StatusCode, len(data))
	}
	resp, _ = env.do("GET", parsed.RequestURI()+"x", nil, false, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("被篡改的媒体签名应返回 403，实际 %d", resp.StatusCode)
	}

	// API 拉取：创建只读 Token，检查图片消息的媒体字段与鉴权下载。
	resp, data = env.do("POST", "/api/admin/tokens", map[string]any{"name": "图片读取"}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("创建 API Token 失败: %d %s", resp.StatusCode, string(data))
	}
	apiToken := decodeMap(t, data)["token"].(string)
	headers := map[string]string{"Authorization": "Bearer " + apiToken}
	resp, data = env.do("GET", "/api/v1/messages?direction=in", nil, false, headers)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("API 拉取消息失败: %d %s", resp.StatusCode, string(data))
	}
	msgList, _ := decodeMap(t, data)["messages"].([]any)
	foundMedia := false
	for _, rawItem := range msgList {
		item, _ := rawItem.(map[string]any)
		if item == nil || item["type"] != "image" {
			continue
		}
		m, _ := item["media"].(map[string]any)
		if m == nil || m["available"] != true {
			continue
		}
		foundMedia = true
		apiDownload, _ := m["download_url"].(string)
		if !strings.HasSuffix(apiDownload, "/media") {
			t.Fatalf("API 图片消息 media.download_url 不正确: %q", apiDownload)
		}
		resp, data = env.do("GET", strings.TrimPrefix(apiDownload, env.baseURL), nil, false, headers)
		if resp.StatusCode != http.StatusOK || !bytes.Equal(data, pngBytes) {
			t.Fatalf("API 下载消息图片失败: status=%d len=%d", resp.StatusCode, len(data))
		}
		resp, _ = env.do("GET", strings.TrimPrefix(apiDownload, env.baseURL), nil, false, nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("未携带 Token 下载应返回 401，实际 %d", resp.StatusCode)
		}
	}
	if !foundMedia {
		t.Fatalf("API 拉取消息中未找到带媒体信息的图片消息: %s", string(data))
	}
}

// TestV23SendKeysExportImportSessionsAndDiagnostics 覆盖 v2.3：多推送令牌、加密导出预览与导入（合并/覆盖）、会话管理与一键诊断。
//
// 参数：t 为测试上下文。
// 返回值：无。
func TestV23SendKeysExportImportSessionsAndDiagnostics(t *testing.T) {
	env := newTestEnv(t, true)
	env.setupAdmin("admin", "AdminPass!2026")
	_, sendKey := env.configureBot()
	bot, err := env.st.GetDefaultBot()
	if err != nil {
		t.Fatalf("读取默认机器人失败: %v", err)
	}

	// 准备配置：关键词规则、额外推送令牌、读取 Token、系统设置。
	resp, data := env.do("POST", "/api/admin/bots/"+idStr(bot.ID)+"/keywords", map[string]any{
		"name": "收到", "keywords": []string{"收到"}, "match_type": "contains", "reply_content": "已收到", "enabled": true,
	}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("创建关键词规则失败: %d %s", resp.StatusCode, string(data))
	}
	resp, data = env.do("POST", "/api/admin/bots/"+idStr(bot.ID)+"/sendkeys", map[string]any{"name": "脚本 A"}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("创建额外推送令牌失败: %d %s", resp.StatusCode, string(data))
	}
	extraMap := decodeMap(t, data)
	extraKey := extraMap["sendkey"].(string)
	extraItem := extraMap["item"].(map[string]any)
	extraID := int64(extraItem["id"].(float64))
	resp, data = env.do("POST", "/api/admin/tokens", map[string]any{"name": "配置导出 Token"}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("创建 API Token 失败: %d %s", resp.StatusCode, string(data))
	}
	tokenMap := decodeMap(t, data)
	apiToken := tokenMap["token"].(string)
	tokenID := int64(tokenMap["item"].(map[string]any)["id"].(float64))
	resp, data = env.do("PUT", "/api/admin/settings", map[string]any{"server_public_ip": "203.0.113.10"}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("保存系统设置失败: %d %s", resp.StatusCode, string(data))
	}

	// 额外推送令牌：可发送、列表显示最近使用、删除后立即失效。
	resp, data = env.do("POST", "/api/v1/send", map[string]any{"msg": "额外令牌发送"}, false, map[string]string{"Authorization": "Bearer " + extraKey})
	if resp.StatusCode != http.StatusOK || decodeMap(t, data)["errcode"].(float64) != 0 {
		t.Fatalf("额外推送令牌发送失败: %d %s", resp.StatusCode, string(data))
	}
	resp, data = env.do("GET", "/api/admin/bots/"+idStr(bot.ID)+"/sendkeys", nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("查询推送令牌列表失败: %d %s", resp.StatusCode, string(data))
	}
	keysList, _ := decodeMap(t, data)["keys"].([]any)
	if len(keysList) != 1 {
		t.Fatalf("期望 1 条额外令牌，实际 %v", keysList)
	}
	if used, _ := keysList[0].(map[string]any)["last_used_at"].(string); used == "" {
		t.Fatalf("额外令牌使用后应记录 last_used_at")
	}

	// 加密导出。
	const exportPassword = "ExportPass!2026"
	resp, data = env.do("POST", "/api/admin/config/export", map[string]any{"password": exportPassword}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("导出配置失败: %d %s", resp.StatusCode, string(data))
	}
	if strings.Contains(string(data), "fake-app-secret") || strings.Contains(string(data), "calltok123") {
		t.Fatalf("导出文件不应包含明文凭据")
	}
	envelope := string(data)
	envMap := decodeMap(t, data)
	if envMap["format"] != "wecom-notice-export" || envMap["kdf"] != "scrypt" || envMap["cipher"] != "aes-256-gcm" {
		t.Fatalf("导出文件外层格式不正确: %v", envMap)
	}

	// 错误密码预览应失败。
	resp, data = env.do("POST", "/api/admin/config/import/preview", map[string]any{"export_data": envelope, "password": "wrong-pass"}, true, nil)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(data), "密码不正确") {
		t.Fatalf("错误密码预览应返回 400，实际 %d %s", resp.StatusCode, string(data))
	}

	// 正确密码预览。
	resp, data = env.do("POST", "/api/admin/config/import/preview", map[string]any{"export_data": envelope, "password": exportPassword}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("预览导出配置失败: %d %s", resp.StatusCode, string(data))
	}
	summary := decodeMap(t, data)["summary"].(map[string]any)
	if int(summary["bots_total"].(float64)) != 1 || int(summary["rules_total"].(float64)) != 1 || int(summary["send_keys_total"].(float64)) != 1 || int(summary["tokens_total"].(float64)) != 1 {
		t.Fatalf("预览统计不正确: %v", summary)
	}
	previewBots := summary["bots"].([]any)
	if previewBots[0].(map[string]any)["action"] != "update" {
		t.Fatalf("同路由机器人预览动作应为 update: %v", previewBots)
	}

	// 破坏当前配置：改名、删除规则/额外令牌/Token、改设置。
	resp, data = env.do("PUT", "/api/admin/bot", map[string]any{"name": "被修改的机器人"}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("修改机器人名称失败: %d %s", resp.StatusCode, string(data))
	}
	resp, _ = env.do("GET", "/api/admin/bots/"+idStr(bot.ID)+"/keywords", nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("查询关键词失败")
	}
	_, kwData := env.do("GET", "/api/admin/bots/"+idStr(bot.ID)+"/keywords", nil, false, nil)
	kwList, _ := decodeMap(t, kwData)["rules"].([]any)
	if len(kwList) != 1 {
		t.Fatalf("导出前应有 1 条关键词规则，实际 %v", kwList)
	}
	kwID := int64(kwList[0].(map[string]any)["id"].(float64))
	env.do("DELETE", "/api/admin/bots/"+idStr(bot.ID)+"/keywords/"+idStr(kwID), nil, true, nil)
	env.do("DELETE", "/api/admin/sendkeys/"+idStr(extraID), nil, true, nil)
	env.do("DELETE", "/api/admin/tokens/"+idStr(tokenID), nil, true, nil)
	env.do("PUT", "/api/admin/settings", map[string]any{"server_public_ip": "198.51.100.1"}, true, nil)

	// 被删除的额外令牌与 Token 立即失效。
	resp, _ = env.do("POST", "/api/v1/send", map[string]any{"msg": "应失败"}, false, map[string]string{"Authorization": "Bearer " + extraKey})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("删除后的额外令牌应立即失效，实际 %d", resp.StatusCode)
	}
	resp, _ = env.do("GET", "/api/v1/messages", nil, false, map[string]string{"Authorization": "Bearer " + apiToken})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("删除后的 API Token 应立即失效，实际 %d", resp.StatusCode)
	}

	// 合并导入应恢复全部配置。
	resp, data = env.do("POST", "/api/admin/config/import", map[string]any{"export_data": envelope, "password": exportPassword, "mode": "merge"}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("合并导入失败: %d %s", resp.StatusCode, string(data))
	}
	result := decodeMap(t, data)["result"].(map[string]any)
	if int(result["bots_updated"].(float64)) != 1 || int(result["rules_imported"].(float64)) != 1 ||
		int(result["send_keys_imported"].(float64)) != 1 || int(result["tokens_imported"].(float64)) != 1 {
		t.Fatalf("合并导入结果统计不正确: %v", result)
	}
	restoredBot, err := env.st.GetDefaultBot()
	if err != nil || restoredBot.Name != "测试机器人" {
		t.Fatalf("合并导入后机器人名称应恢复为测试机器人，实际 %v err=%v", restoredBot, err)
	}
	if ip, _, _ := env.st.GetSetting("server_public_ip"); ip != "203.0.113.10" {
		t.Fatalf("合并导入后系统设置应恢复为 203.0.113.10，实际 %q", ip)
	}
	resp, data = env.do("POST", "/api/v1/send", map[string]any{"msg": "恢复后的额外令牌"}, false, map[string]string{"Authorization": "Bearer " + extraKey})
	if resp.StatusCode != http.StatusOK || decodeMap(t, data)["errcode"].(float64) != 0 {
		t.Fatalf("合并导入后额外令牌应恢复可用: %d %s", resp.StatusCode, string(data))
	}
	resp, _ = env.do("GET", "/api/v1/messages", nil, false, map[string]string{"Authorization": "Bearer " + apiToken})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("合并导入后 API Token 应恢复可用，实际 %d", resp.StatusCode)
	}

	// 链接卡片 textcard 发送。
	resp, data = env.do("POST", "/api/v1/send", map[string]any{
		"msg_type": "textcard", "title": "告警标题", "description": "告警描述", "url": "https://example.com/alert", "btntxt": "查看详情",
	}, false, map[string]string{"Authorization": "Bearer " + sendKey})
	if resp.StatusCode != http.StatusOK || decodeMap(t, data)["errcode"].(float64) != 0 {
		t.Fatalf("textcard 发送失败: %d %s", resp.StatusCode, string(data))
	}
	env.fakeAPI.mu.Lock()
	cardPayload := env.fakeAPI.lastPayload
	env.fakeAPI.mu.Unlock()
	if cardPayload["msgtype"] != "textcard" {
		t.Fatalf("期望 msgtype=textcard，实际 %v", cardPayload["msgtype"])
	}
	card, _ := cardPayload["textcard"].(map[string]any)
	if card == nil || card["title"] != "告警标题" || card["url"] != "https://example.com/alert" || card["btntxt"] != "查看详情" {
		t.Fatalf("textcard 字段不正确: %v", cardPayload)
	}

	// 覆盖导入：导出文件之外的新机器人应被停用。
	secondID, _, _, secondSendKey := env.createSecondBot("二号机器人", "second", "ww2222222222222222", "fake-secret-2", 1000003)
	if secondID == 0 || secondSendKey == "" {
		t.Fatalf("创建第二个机器人失败")
	}
	resp, data = env.do("POST", "/api/admin/config/import", map[string]any{"export_data": envelope, "password": exportPassword, "mode": "overwrite"}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("覆盖导入失败: %d %s", resp.StatusCode, string(data))
	}
	result = decodeMap(t, data)["result"].(map[string]any)
	if int(result["bots_soft_deleted"].(float64)) != 1 {
		t.Fatalf("覆盖导入应停用 1 个导出外机器人: %v", result)
	}
	resp, data = env.do("GET", "/api/admin/bots", nil, false, nil)
	botsList, _ := decodeMap(t, data)["bots"].([]any)
	if len(botsList) != 1 {
		t.Fatalf("覆盖导入后应只剩 1 个启用机器人，实际 %v", botsList)
	}
	resp, _ = env.do("POST", "/api/v1/send", map[string]any{"msg": "应失败"}, false, map[string]string{"Authorization": "Bearer " + secondSendKey})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("覆盖导入后导出外机器人令牌应失效，实际 %d", resp.StatusCode)
	}

	// 会话管理：列出、禁止踢当前会话、踢出其他会话。
	adminUser, err := env.st.GetUserByUsername("admin")
	if err != nil {
		t.Fatalf("查询管理员失败: %v", err)
	}
	fakeTokenHash := sha256Hex("other-browser-session-token")
	_ = secondID
	now := time.Now().UTC()
	if err := env.st.CreateSession(&store.Session{
		TokenHash: fakeTokenHash, UserID: adminUser.ID,
		CreatedAt: now.Format(time.RFC3339), ExpiresAt: now.Add(time.Hour).Format(time.RFC3339),
		IP: "203.0.113.9", UserAgent: "OtherBrowser",
	}); err != nil {
		t.Fatalf("写入测试会话失败: %v", err)
	}
	resp, data = env.do("GET", "/api/admin/sessions", nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("查询会话列表失败: %d %s", resp.StatusCode, string(data))
	}
	sessions, _ := decodeMap(t, data)["sessions"].([]any)
	fakePrefix := fakeTokenHash[:12]
	currentID := ""
	foundFake := false
	for _, rawItem := range sessions {
		item, _ := rawItem.(map[string]any)
		if item["id"] == fakePrefix {
			foundFake = true
		}
		if item["current"] == true {
			currentID, _ = item["id"].(string)
		}
	}
	if !foundFake || currentID == "" {
		t.Fatalf("会话列表缺少测试会话或当前会话标记: %v", sessions)
	}
	resp, _ = env.do("DELETE", "/api/admin/sessions/"+currentID, nil, true, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("踢出当前会话应返回 400，实际 %d", resp.StatusCode)
	}
	resp, _ = env.do("DELETE", "/api/admin/sessions/"+fakePrefix, nil, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("踢出其他会话失败: %d", resp.StatusCode)
	}
	resp, _ = env.do("DELETE", "/api/admin/sessions/"+fakePrefix, nil, true, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("重复踢出已删除会话应返回 404，实际 %d", resp.StatusCode)
	}

	// 一键诊断。
	resp, data = env.do("GET", "/api/admin/diagnostics", nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("一键诊断失败: %d %s", resp.StatusCode, string(data))
	}
	diag := decodeMap(t, data)
	diagSummary, _ := diag["summary"].(map[string]any)
	if diagSummary == nil || diagSummary["ok"].(float64) < 1 {
		t.Fatalf("诊断汇总不正确: %v", diag)
	}
	checks, _ := diag["checks"].([]any)
	databaseOK, mediaOK := false, false
	for _, rawItem := range checks {
		item, _ := rawItem.(map[string]any)
		if item["id"] == "database" && item["status"] == "ok" {
			databaseOK = true
		}
		if item["id"] == "media_dir" && item["status"] == "ok" {
			mediaOK = true
		}
	}
	if !databaseOK || !mediaOK {
		t.Fatalf("诊断结果应包含数据库与媒体目录正常项: %v", checks)
	}
	_ = secondID
}

// idStr 将 int64 转为十进制字符串，供测试拼接路径参数。
//
// 参数：n 为整数。
// 返回值：十进制字符串。
func idStr(n int64) string {
	return strconv.FormatInt(n, 10)
}
