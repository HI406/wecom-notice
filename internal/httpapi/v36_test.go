package httpapi

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// TestMessageSourceMetadata 验证 v3.6 消息来源元数据：推送令牌名、渠道、IP、UA 与测试来源均写入记录并可审计/搜索/导出。
func TestMessageSourceMetadata(t *testing.T) {
	e := newTestEnv(t, false)
	e.setupAdmin("admin", "AdminPass!2026")
	_, sendKey := e.configureBot()
	bot, err := e.st.GetDefaultBot()
	if err != nil {
		t.Fatalf("读取默认机器人失败: %v", err)
	}

	// 创建带名称的额外推送令牌，模拟 NAS 程序使用独立密钥推送。
	resp, data := e.do("POST", fmt.Sprintf("/api/admin/bots/%d/sendkeys", bot.ID), map[string]any{"name": "NAS 备份提醒"}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("创建额外推送令牌失败: %d %s", resp.StatusCode, string(data))
	}
	extraKey := decodeMap(t, data)["sendkey"].(string)

	// 1) 兼容 WeComChan 路径推送：应记录 API 来源、令牌名、渠道、ESA 提供的权威客户端 IP 与 UA；客户端伪造的 XFF 必须忽略。
	compatHeaders := map[string]string{
		"Ali-Real-Client-IP": "203.0.113.9",
		"X-Forwarded-For":    "198.51.100.99, 10.0.0.2",
		"User-Agent":         "NAS-Agent/1.2",
	}
	resp, data = e.do("GET", "/notify?sendkey="+url.QueryEscape(extraKey)+"&msg="+url.QueryEscape("NAS 备份完成"), nil, false, compatHeaders)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("兼容路径推送失败: %d %s", resp.StatusCode, string(data))
	}
	compatID := int64(decodeMap(t, data)["message_id"].(float64))
	compatMsg, err := e.st.GetMessage(compatID)
	if err != nil {
		t.Fatalf("读取兼容推送消息失败: %v", err)
	}
	if compatMsg.Source != "api" || !strings.Contains(compatMsg.SourceLabel, "NAS 备份提醒") || !strings.Contains(compatMsg.SourceLabel, "兼容推送路径 GET /notify") {
		t.Fatalf("兼容推送来源说明不正确: source=%q label=%q", compatMsg.Source, compatMsg.SourceLabel)
	}
	if compatMsg.SourceIP != "203.0.113.9" || compatMsg.SourceUserAgent != "NAS-Agent/1.2" {
		t.Fatalf("兼容推送来源 IP/UA 不正确: ip=%q ua=%q", compatMsg.SourceIP, compatMsg.SourceUserAgent)
	}

	// 2) JSON API 推送：主 sendkey 与 JSON 渠道、IP、UA 同样落库。
	apiHeaders := map[string]string{
		"Authorization":       "Bearer " + sendKey,
		"Ali-Real-Client-IP": "198.51.100.7",
		"X-Forwarded-For":     "203.0.113.77",
		"User-Agent":          "CloudServer/9.0",
	}
	resp, data = e.do("POST", "/api/v1/send", map[string]any{"msg": "云服务器告警"}, false, apiHeaders)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("JSON API 推送失败: %d %s", resp.StatusCode, string(data))
	}
	apiID := int64(decodeMap(t, data)["message_id"].(float64))
	apiMsg, err := e.st.GetMessage(apiID)
	if err != nil {
		t.Fatalf("读取 API 推送消息失败: %v", err)
	}
	if apiMsg.Source != "api" || !strings.Contains(apiMsg.SourceLabel, "JSON 推送接口 POST /api/v1/send") || !strings.Contains(apiMsg.SourceLabel, "主 sendkey") {
		t.Fatalf("JSON API 来源说明不正确: source=%q label=%q", apiMsg.Source, apiMsg.SourceLabel)
	}
	if apiMsg.SourceIP != "198.51.100.7" || apiMsg.SourceUserAgent != "CloudServer/9.0" {
		t.Fatalf("JSON API 来源 IP/UA 不正确: ip=%q ua=%q", apiMsg.SourceIP, apiMsg.SourceUserAgent)
	}

	// 3) 系统内测试发送：来源应为 test，并记录操作人、IP 与 UA。
	testHeaders := map[string]string{"Ali-Real-Client-IP": "192.0.2.55", "X-Forwarded-For": "198.51.100.88", "User-Agent": "AdminBrowser/1.0"}
	resp, data = e.do("POST", "/api/admin/bot/test-send", map[string]string{"msg": "测试发送"}, true, testHeaders)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("测试发送失败: %d %s", resp.StatusCode, string(data))
	}
	testID := int64(decodeMap(t, data)["message_id"].(float64))
	testMsg, err := e.st.GetMessage(testID)
	if err != nil {
		t.Fatalf("读取测试发送消息失败: %v", err)
	}
	if testMsg.Source != "test" || !strings.Contains(testMsg.SourceLabel, "操作人 admin") || testMsg.SourceIP != "192.0.2.55" || testMsg.SourceUserAgent != "AdminBrowser/1.0" {
		t.Fatalf("测试发送来源信息不正确: source=%q label=%q ip=%q ua=%q", testMsg.Source, testMsg.SourceLabel, testMsg.SourceIP, testMsg.SourceUserAgent)
	}

	// 消息列表 API 返回来源字段，并支持按来源 IP / 来源说明搜索。
	resp, data = e.do("GET", "/api/admin/messages?q="+url.QueryEscape("203.0.113.9"), nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("按来源 IP 搜索失败: %d %s", resp.StatusCode, string(data))
	}
	listResp := decodeMap(t, data)
	if listResp["total"].(float64) != 1 {
		t.Fatalf("按来源 IP 搜索应命中 1 条，实际 %+v", listResp["total"])
	}
	first := listResp["messages"].([]any)[0].(map[string]any)
	if first["source_label"] == "" || first["source_ip"] != "203.0.113.9" || first["source_user_agent"] != "NAS-Agent/1.2" {
		t.Fatalf("消息列表未返回完整来源元数据: %+v", first)
	}

	// 详情接口与来源筛选。
	resp, data = e.do("GET", fmt.Sprintf("/api/admin/messages/%d", apiID), nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("读取消息详情失败: %d %s", resp.StatusCode, string(data))
	}
	detailMsg := decodeMap(t, data)["message"].(map[string]any)
	if detailMsg["source_ip"] != "198.51.100.7" || detailMsg["source_user_agent"] != "CloudServer/9.0" {
		t.Fatalf("消息详情未返回来源元数据: %+v", detailMsg)
	}
	resp, data = e.do("GET", "/api/admin/messages?source=test", nil, false, nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, data)["total"].(float64) != 1 {
		t.Fatalf("按来源筛选 test 失败: %d %s", resp.StatusCode, string(data))
	}

	// CSV 导出包含来源说明、来源 IP 与客户端 UA 列。
	resp, data = e.do("GET", "/api/admin/messages/export", nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("导出消息 CSV 失败: %d %s", resp.StatusCode, string(data))
	}
	csvText := string(data)
	for _, want := range []string{"来源说明", "来源IP", "客户端UA", "NAS 备份提醒", "203.0.113.9", "CloudServer/9.0"} {
		if !strings.Contains(csvText, want) {
			t.Fatalf("导出 CSV 缺少 %q", want)
		}
	}
}
