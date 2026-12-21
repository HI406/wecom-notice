package httpapi

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"wecom-notice/internal/store"
)

// findCheckStatus 在诊断检查列表中查找指定 ID 的状态。
func findCheckStatus(data map[string]any, id string) string {
	checks, _ := data["checks"].([]any)
	for _, raw := range checks {
		item, _ := raw.(map[string]any)
		if item != nil && item["id"] == id {
			status, _ := item["status"].(string)
			return status
		}
	}
	return ""
}

// TestCaptchaToggleAndBypassLogin 覆盖后台 ESA AI 验证开关：默认开启、免验证入口拒绝、关闭后免验证登录、重新开启后再次拒绝与诊断提醒。
func TestCaptchaToggleAndBypassLogin(t *testing.T) {
	env := newTestEnv(t, false)
	env.setupAdmin("admin", "AdminPass!2026")

	// 默认开启：公开配置 enabled=true，免验证入口必须拒绝。
	resp, data := env.do("GET", "/api/public/captcha-config", nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读取验证码公开配置失败: %d %s", resp.StatusCode, string(data))
	}
	if cfg := decodeMap(t, data); cfg["enabled"] != true {
		t.Fatalf("默认应启用 ESA AI 验证，实际: %v", cfg)
	}
	resp, data = env.do("POST", "/api/public/login", map[string]string{"username": "admin", "password": "AdminPass!2026"}, true, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("验证开启时免验证登录入口应返回 403，实际 %d %s", resp.StatusCode, string(data))
	}

	// 设置接口返回并支持更新开关。
	resp, data = env.do("GET", "/api/admin/settings", nil, false, nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, data)["captcha_enabled"] != true {
		t.Fatalf("设置接口应返回 captcha_enabled=true: %d %s", resp.StatusCode, string(data))
	}
	resp, data = env.do("PUT", "/api/admin/settings", map[string]any{"captcha_enabled": false}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("关闭人机验证失败: %d %s", resp.StatusCode, string(data))
	}
	if decodeMap(t, data)["captcha_enabled"] != false {
		t.Fatalf("关闭后设置接口应返回 captcha_enabled=false: %s", string(data))
	}

	// 关闭后：公开配置 enabled=false，免验证入口可用（仍需正确密码与 CSRF）。
	resp, data = env.do("GET", "/api/public/captcha-config", nil, false, nil)
	if decodeMap(t, data)["enabled"] != false {
		t.Fatalf("关闭后公开配置应返回 enabled=false: %s", string(data))
	}
	resp, data = env.do("POST", "/api/public/login", map[string]string{"username": "admin", "password": "wrong-password"}, true, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("免验证入口仍应校验密码，实际 %d %s", resp.StatusCode, string(data))
	}
	resp, data = env.do("POST", "/api/public/login", map[string]string{"username": "admin", "password": "AdminPass!2026"}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("关闭人机验证后免验证登录应成功: %d %s", resp.StatusCode, string(data))
	}
	if decodeMap(t, data)["captcha_bypassed"] != true {
		t.Fatalf("免验证登录应返回 captcha_bypassed=true: %s", string(data))
	}

	// 诊断在关闭状态下应给出提醒。
	resp, data = env.do("GET", "/api/admin/diagnostics", nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("诊断接口失败: %d %s", resp.StatusCode, string(data))
	}
	if status := findCheckStatus(decodeMap(t, data), "captcha_toggle"); status != "warn" {
		t.Fatalf("关闭人机验证后诊断应提醒，实际状态 %q", status)
	}

	// 重新开启：免验证入口再次拒绝，公开配置恢复 enabled=true。
	resp, data = env.do("PUT", "/api/admin/settings", map[string]any{"captcha_enabled": true}, true, nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, data)["captcha_enabled"] != true {
		t.Fatalf("重新开启人机验证失败: %d %s", resp.StatusCode, string(data))
	}
	resp, data = env.do("POST", "/api/public/login", map[string]string{"username": "admin", "password": "AdminPass!2026"}, true, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("重新开启后免验证入口应再次返回 403，实际 %d %s", resp.StatusCode, string(data))
	}
	resp, data = env.do("GET", "/api/public/captcha-config", nil, false, nil)
	if decodeMap(t, data)["enabled"] != true {
		t.Fatalf("重新开启后公开配置应返回 enabled=true: %s", string(data))
	}
}

// TestDashboardStatsEndpoint 覆盖数据大屏统计接口：区间汇总、每日趋势、类型/来源/分时/热力图、天数范围与机器人过滤校验。
func TestDashboardStatsEndpoint(t *testing.T) {
	env := newTestEnv(t, false)
	env.setupAdmin("admin", "AdminPass!2026")
	bot, err := env.st.GetDefaultBot()
	if err != nil {
		t.Fatalf("读取默认机器人失败: %v", err)
	}
	now := time.Now().In(statsTimezone)
	insert := func(direction, msgType, source string, at time.Time) {
		if _, ierr := env.st.InsertMessage(&store.Message{
			BotID: bot.ID, Direction: direction, MsgType: msgType, Sender: "stats_user",
			Content: "统计测试", Source: source, Status: "received",
			CreatedAt: at.UTC().Format(time.RFC3339),
		}); ierr != nil {
			t.Fatalf("插入测试消息失败: %v", ierr)
		}
	}
	insert("in", "text", "wecom", now)
	insert("in", "image", "wecom", now)
	insert("out", "text", "api", now)
	insert("out", "image", "admin", now)
	insert("in", "voice", "wecom", now.AddDate(0, 0, -1))
	insert("out", "text", "schedule", now.AddDate(0, 0, -1))
	insert("in", "file", "wecom", now.AddDate(0, 0, -20))
	// 写入一个真实媒体文件，验证概览返回磁盘文件数/字节数而非固定零值。
	mediaBytes := []byte("stats-media-usage-test")
	if _, _, _, err := env.api.media.SaveMedia("inbound", mediaBytes, "file", "txt", "stats.txt"); err != nil {
		t.Fatalf("保存统计测试媒体失败: %v", err)
	}

	resp, data := env.do("GET", "/api/admin/stats?days=14", nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读取统计接口失败: %d %s", resp.StatusCode, string(data))
	}
	stats := decodeMap(t, data)
	if stats["days"].(float64) != 14 {
		t.Fatalf("days 应为 14: %v", stats["days"])
	}
	if stats["range_in"].(float64) != 3 || stats["range_out"].(float64) != 3 {
		t.Fatalf("14 天区间收/发应为 3/3，实际 %v/%v", stats["range_in"], stats["range_out"])
	}
	if stats["today_in"].(float64) != 2 || stats["today_out"].(float64) != 2 {
		t.Fatalf("今日收/发应为 2/2，实际 %v/%v", stats["today_in"], stats["today_out"])
	}
	if stats["media_files"].(float64) != 1 || int64(stats["media_bytes"].(float64)) != int64(len(mediaBytes)) {
		t.Fatalf("媒体磁盘文件数/字节数应反映实际用量 1/%d，实际 %v/%v", len(mediaBytes), stats["media_files"], stats["media_bytes"])
	}
	daily, _ := stats["daily"].([]any)
	if len(daily) != 14 {
		t.Fatalf("每日趋势应返回 14 个点，实际 %d", len(daily))
	}
	hourly, _ := stats["hourly"].([]any)
	if len(hourly) != 24 {
		t.Fatalf("分时数据应返回 24 个小时，实际 %d", len(hourly))
	}
	types, _ := stats["types"].([]any)
	if len(types) < 3 {
		t.Fatalf("类型分布应至少包含 text/image/voice，实际 %v", types)
	}
	sources, _ := stats["sources"].([]any)
	if len(sources) < 4 {
		t.Fatalf("来源分布应至少包含 4 种来源，实际 %v", sources)
	}
	heatmap, _ := stats["heatmap"].([]any)
	if len(heatmap) == 0 {
		t.Fatalf("热力图数据不应为空")
	}
	if _, ok := stats["delivery"].(map[string]any); !ok {
		t.Fatalf("响应缺少 delivery 字段: %s", string(data))
	}

	// 30 天区间应包含 20 天前的文件消息。
	resp, data = env.do("GET", "/api/admin/stats?days=30", nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读取 30 天统计失败: %d %s", resp.StatusCode, string(data))
	}
	stats30 := decodeMap(t, data)
	if stats30["range_in"].(float64) != 4 || len(stats30["daily"].([]any)) != 30 {
		t.Fatalf("30 天统计不正确: range_in=%v daily=%d", stats30["range_in"], len(stats30["daily"].([]any)))
	}

	// 不存在的机器人应返回 400。
	resp, _ = env.do("GET", "/api/admin/stats?days=7&bot_id=99999", nil, false, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("不存在的机器人应返回 400，实际 %d", resp.StatusCode)
	}

	// 概览接口应携带 captcha_enabled 字段。
	resp, data = env.do("GET", "/api/admin/dashboard", nil, false, nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, data)["captcha_enabled"] != true {
		t.Fatalf("概览接口应返回 captcha_enabled=true: %d %s", resp.StatusCode, string(data))
	}
}

// waitInboundBySender 轮询等待指定发送者的入站消息出现（可选要求媒体已保存）。
func waitInboundBySender(t *testing.T, env *testEnv, botID int64, sender string, needMedia bool) *store.Message {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		list, _, err := env.st.ListMessages(store.MessageFilter{Page: 1, Size: 20, Direction: "in", BotID: botID})
		if err == nil {
			for i := range list {
				if list[i].Sender == sender && (!needMedia || list[i].HasMedia) {
					return &list[i]
				}
			}
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatalf("未在预期时间内等到发送者 %s 的入站消息（needMedia=%v）", sender, needMedia)
	return nil
}

// TestV33InboundMediaTypesAndCleanup 覆盖 v3.3：语音/视频（含缩略图）/文件/位置/链接入站解析与下载、缩略图接口、Range 与附件下载头、API 媒体字段及媒体保留期清理。
func TestV33InboundMediaTypesAndCleanup(t *testing.T) {
	env := newTestEnv(t, true)
	env.setupAdmin("admin", "AdminPass!2026")
	_, sendKey := env.configureBot()
	bot, err := env.st.GetDefaultBot()
	if err != nil {
		t.Fatalf("读取默认机器人失败: %v", err)
	}
	pngBytes, err := base64.StdEncoding.DecodeString(testPixelPNGBase64)
	if err != nil {
		t.Fatalf("解码测试 PNG 失败: %v", err)
	}
	amrBytes := append([]byte("#!AMR\n"), bytes.Repeat([]byte{0x11}, 64)...)
	mp4Bytes := append([]byte{0x00, 0x00, 0x00, 0x18, 'f', 't', 'y', 'p', 'm', 'p', '4', '2'}, bytes.Repeat([]byte{0x22}, 96)...)
	fileBytes := []byte("v3.3 media governance test file")

	// webhook 接收器：捕获入站事件中的媒体扩展字段。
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

	// 1) 语音消息。
	env.fakeAPI.seedMedia("voice-1", amrBytes, "audio/amr")
	resp, data = env.do("POST", "/api/dev/simulate-callback", map[string]any{
		"from": "voice_user", "msg_type": "voice", "media_id": "voice-1", "format": "amr",
	}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("模拟语音回调失败: %d %s", resp.StatusCode, string(data))
	}
	voiceMsg := waitInboundBySender(t, env, bot.ID, "voice_user", true)
	if voiceMsg.Content != "[语音]" || !strings.Contains(voiceMsg.Extra, `"format":"amr"`) {
		t.Fatalf("语音消息内容或摘要不正确: content=%q extra=%s", voiceMsg.Content, voiceMsg.Extra)
	}
	voiceMedia, err := env.st.GetMessageMedia(voiceMsg.ID)
	if err != nil || voiceMedia.MediaKind != "voice" || voiceMedia.Mime != "audio/amr" {
		t.Fatalf("语音媒体记录不正确: %+v err=%v", voiceMedia, err)
	}
	resp, data = env.do("GET", "/api/admin/messages/"+idStr(voiceMsg.ID)+"/media", nil, false, nil)
	if resp.StatusCode != http.StatusOK || !bytes.Equal(data, amrBytes) || !strings.Contains(resp.Header.Get("Content-Type"), "audio/amr") {
		t.Fatalf("下载语音失败: status=%d ct=%s len=%d", resp.StatusCode, resp.Header.Get("Content-Type"), len(data))
	}

	// 2) 视频消息（带缩略图）与缩略图接口 / Range。
	env.fakeAPI.seedMedia("video-1", mp4Bytes, "video/mp4")
	env.fakeAPI.seedMedia("video-thumb-1", pngBytes, "image/png")
	resp, data = env.do("POST", "/api/dev/simulate-callback", map[string]any{
		"from": "video_user", "msg_type": "video", "media_id": "video-1", "format": "mp4", "thumb_media_id": "video-thumb-1",
	}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("模拟视频回调失败: %d %s", resp.StatusCode, string(data))
	}
	videoMsg := waitInboundBySender(t, env, bot.ID, "video_user", true)
	if videoMsg.Content != "[视频]" {
		t.Fatalf("视频消息内容不正确: %q", videoMsg.Content)
	}
	videoMedia, err := env.st.GetMessageMedia(videoMsg.ID)
	if err != nil || videoMedia.MediaKind != "video" || videoMedia.Mime != "video/mp4" || videoMedia.ThumbRelativePath == "" {
		t.Fatalf("视频媒体记录不正确: %+v err=%v", videoMedia, err)
	}
	resp, data = env.do("GET", "/api/admin/messages/"+idStr(videoMsg.ID)+"/media", nil, false, map[string]string{"Range": "bytes=0-3"})
	if resp.StatusCode != http.StatusPartialContent || len(data) != 4 {
		t.Fatalf("视频 Range 请求应返回 206 且长度为 4，实际 %d len=%d", resp.StatusCode, len(data))
	}
	resp, data = env.do("GET", "/api/admin/messages/"+idStr(videoMsg.ID)+"/thumb", nil, false, nil)
	if resp.StatusCode != http.StatusOK || !bytes.Equal(data, pngBytes) {
		t.Fatalf("读取视频缩略图失败: status=%d len=%d", resp.StatusCode, len(data))
	}

	// 等待视频 webhook 事件：检查 kind / thumb_available / thumb_url 与签名缩略图下载。
	var videoEvent map[string]any
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		for _, ev := range events {
			dataMap, _ := ev["data"].(map[string]any)
			if dataMap == nil {
				dataMap = ev
			}
			if dataMap["type"] == "video" {
				videoEvent = dataMap
				break
			}
		}
		mu.Unlock()
		if videoEvent != nil {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if videoEvent == nil {
		t.Fatalf("未收到视频入站 webhook 事件")
	}
	evMedia, _ := videoEvent["media"].(map[string]any)
	if evMedia == nil || evMedia["kind"] != "video" || evMedia["thumb_available"] != true {
		t.Fatalf("视频事件媒体字段不正确: %v", videoEvent)
	}
	thumbURL, _ := evMedia["thumb_url"].(string)
	if !strings.Contains(thumbURL, "/api/v1/media/"+idStr(videoMsg.ID)+"/thumb?") || !strings.Contains(thumbURL, "sig=") {
		t.Fatalf("缩略图签名地址不正确: %q", thumbURL)
	}

	// 3) 文件消息：展示原始文件名、附件下载头。
	env.fakeAPI.seedMedia("file-1", fileBytes, "application/pdf")
	resp, data = env.do("POST", "/api/dev/simulate-callback", map[string]any{
		"from": "file_user", "msg_type": "file", "media_id": "file-1", "file_name": "季度报告.pdf", "file_size": len(fileBytes),
	}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("模拟文件回调失败: %d %s", resp.StatusCode, string(data))
	}
	fileMsg := waitInboundBySender(t, env, bot.ID, "file_user", true)
	if fileMsg.Content != "季度报告.pdf" || !strings.Contains(fileMsg.Extra, `"file_size"`) {
		t.Fatalf("文件消息内容或摘要不正确: content=%q extra=%s", fileMsg.Content, fileMsg.Extra)
	}
	fileMedia, err := env.st.GetMessageMedia(fileMsg.ID)
	if err != nil || fileMedia.MediaKind != "file" || fileMedia.OriginalName != "季度报告.pdf" {
		t.Fatalf("文件媒体记录不正确: %+v err=%v", fileMedia, err)
	}
	resp, data = env.do("GET", "/api/admin/messages/"+idStr(fileMsg.ID)+"/media", nil, false, nil)
	if resp.StatusCode != http.StatusOK || !bytes.Equal(data, fileBytes) {
		t.Fatalf("下载文件失败: status=%d len=%d", resp.StatusCode, len(data))
	}
	disposition := resp.Header.Get("Content-Disposition")
	if !strings.HasPrefix(disposition, "attachment") || !strings.Contains(strings.ToLower(disposition), "filename") {
		t.Fatalf("文件消息应使用附件下载头，实际 %q", disposition)
	}

	// 4) 位置与链接消息（无媒体下载）。
	resp, data = env.do("POST", "/api/dev/simulate-callback", map[string]any{
		"from": "loc_user", "msg_type": "location", "location_x": "23.1291", "location_y": "113.2644", "scale": "15", "label": "广州塔",
	}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("模拟位置回调失败: %d %s", resp.StatusCode, string(data))
	}
	locMsg := waitInboundBySender(t, env, bot.ID, "loc_user", false)
	if locMsg.Content != "[位置] 广州塔" || !strings.Contains(locMsg.Extra, `"latitude":23.1291`) {
		t.Fatalf("位置消息内容或摘要不正确: content=%q extra=%s", locMsg.Content, locMsg.Extra)
	}
	resp, data = env.do("POST", "/api/dev/simulate-callback", map[string]any{
		"from": "link_user", "msg_type": "link", "title": "产品文档", "description": "说明", "url": "https://example.com/doc",
	}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("模拟链接回调失败: %d %s", resp.StatusCode, string(data))
	}
	linkMsg := waitInboundBySender(t, env, bot.ID, "link_user", false)
	if linkMsg.Content != "产品文档" || !strings.Contains(linkMsg.Extra, `"url":"https://example.com/doc"`) {
		t.Fatalf("链接消息内容或摘要不正确: content=%q extra=%s", linkMsg.Content, linkMsg.Extra)
	}

	// 5) API 拉取消息中的媒体扩展字段与带 Token 下载。
	resp, data = env.do("POST", "/api/admin/tokens", map[string]any{"name": "媒体读取"}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("创建只读 Token 失败: %d %s", resp.StatusCode, string(data))
	}
	apiToken := decodeMap(t, data)["token"].(string)
	authHeaders := map[string]string{"Authorization": "Bearer " + apiToken}
	resp, data = env.do("GET", "/api/v1/messages?direction=in&limit=50", nil, false, authHeaders)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("API 拉取消息失败: %d %s", resp.StatusCode, string(data))
	}
	msgList, _ := decodeMap(t, data)["messages"].([]any)
	foundVideo := false
	foundFile := false
	for _, raw := range msgList {
		item, _ := raw.(map[string]any)
		if item == nil {
			continue
		}
		if item["from"] == "file_user" {
			fm, _ := item["media"].(map[string]any)
			if fm != nil && fm["kind"] == "file" && fm["file_name"] == "季度报告.pdf" {
				foundFile = true
			}
		}
		if item["from"] != "video_user" {
			continue
		}
		m, _ := item["media"].(map[string]any)
		if m != nil && m["kind"] == "video" && m["thumb_available"] == true && strings.HasSuffix(m["download_url"].(string), "/media") {
			foundVideo = true
			apiThumb := strings.TrimPrefix(m["thumb_url"].(string), env.baseURL)
			resp, data = env.do("GET", apiThumb, nil, false, authHeaders)
			if resp.StatusCode != http.StatusOK || !bytes.Equal(data, pngBytes) {
				t.Fatalf("API 下载视频缩略图失败: status=%d len=%d", resp.StatusCode, len(data))
			}
		}
	}
	if !foundVideo {
		t.Fatalf("API 消息列表未找到视频媒体扩展字段: %s", string(data))
	}
	if !foundFile {
		t.Fatalf("API 消息列表未找到文件名的 media.file_name 字段: %s", string(data))
	}
	_ = sendKey

	// 6) 媒体保留期清理：构造 40 天前的媒体记录并手动清理 30 天前的媒体。
	oldAt := time.Now().AddDate(0, 0, -40)
	oldMsgID, ierr := env.st.InsertMessage(&store.Message{
		BotID: bot.ID, Direction: "in", MsgType: "image", Sender: "old_user", Content: "[图片]",
		Source: "wecom", Status: "received", CreatedAt: oldAt.UTC().Format(time.RFC3339),
	})
	if ierr != nil {
		t.Fatalf("插入旧消息失败: %v", ierr)
	}
	oldRel, oldHash, oldMime, serr := env.api.media.Save("inbound", pngBytes)
	if serr != nil {
		t.Fatalf("保存旧媒体文件失败: %v", serr)
	}
	if uerr := env.st.UpsertMessageMedia(&store.MessageMedia{
		MessageID: oldMsgID, RelativePath: oldRel, MediaKind: "image", Mime: oldMime,
		Size: int64(len(pngBytes)), SHA256: oldHash, OriginalName: "old.png",
		CreatedAt: oldAt.UTC().Format(time.RFC3339),
	}); uerr != nil {
		t.Fatalf("写入旧媒体记录失败: %v", uerr)
	}
	resp, data = env.do("GET", "/api/admin/media/storage", nil, false, nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, data)["record_count"].(float64) < 4 {
		t.Fatalf("媒体存储接口返回不正确: %d %s", resp.StatusCode, string(data))
	}
	resp, data = env.do("POST", "/api/admin/media/cleanup", map[string]any{"days": 30}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("手动清理媒体失败: %d %s", resp.StatusCode, string(data))
	}
	if removed, _ := decodeMap(t, data)["removed"].(float64); removed < 1 {
		t.Fatalf("应至少清理 1 条过期媒体，实际 %v", removed)
	}
	oldMsg, err := env.st.GetMessage(oldMsgID)
	if err != nil || !oldMsg.MediaExpired || oldMsg.HasMedia {
		t.Fatalf("清理后旧消息应标记 media_expired 且无媒体记录: %+v err=%v", oldMsg, err)
	}
	resp, _ = env.do("GET", "/api/admin/messages/"+idStr(oldMsgID)+"/media", nil, false, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("已过期媒体应返回 404，实际 %d", resp.StatusCode)
	}
	// 清理未指定天数且未配置保留期时应提示填写天数（400）。
	resp, _ = env.do("POST", "/api/admin/media/cleanup", map[string]any{}, true, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("未配置保留期且未指定天数应返回 400，实际 %d", resp.StatusCode)
	}
}
