package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// waitForwardedEvent 轮询等待指定 type 的 Webhook 转发事件。
//
// 参数：t 为测试上下文；mu 为保护 events 的互斥锁；events 为已接收事件切片；msgType 为目标消息类型。
// 返回值：匹配的事件 data map；超时返回 nil。
func waitForwardedEvent(t *testing.T, mu *sync.Mutex, events *[]map[string]any, msgType string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		for _, ev := range *events {
			dataMap, _ := ev["data"].(map[string]any)
			if dataMap == nil {
				dataMap = ev
			}
			if dataMap["type"] == msgType {
				mu.Unlock()
				return dataMap
			}
		}
		mu.Unlock()
		time.Sleep(40 * time.Millisecond)
	}
	return nil
}

// TestV39ForwardAllInboundTypes 覆盖 v3.9：文本/Markdown、位置、链接与事件消息的 Webhook/拉取 API 转发结构，
// 包括 extra 附加字段、事件消息转发与不触发自动回复。
func TestV39ForwardAllInboundTypes(t *testing.T) {
	env := newTestEnv(t, true)
	env.setupAdmin("admin", "AdminPass!2026")
	env.configureBot()
	bot, err := env.st.GetDefaultBot()
	if err != nil {
		t.Fatalf("读取默认机器人失败: %v", err)
	}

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

	// 1) 文本消息：Markdown 原文按 text 类型原样转发。
	md := "## hello **world**\n原始 Markdown 文本"
	resp, data = env.do("POST", "/api/dev/simulate-callback", map[string]any{
		"from": "md_user", "msg_type": "text", "content": md,
	}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("模拟文本回调失败: %d %s", resp.StatusCode, string(data))
	}
	mdMsg := waitInboundBySender(t, env, bot.ID, "md_user", false)
	if mdMsg.Content != md {
		t.Fatalf("Markdown 原文应完整保存: %q", mdMsg.Content)
	}
	mdEvent := waitForwardedEvent(t, &mu, &events, "text")
	if mdEvent == nil || mdEvent["content"] != md {
		t.Fatalf("文本事件转发内容不正确: %v", mdEvent)
	}

	// 2) 位置消息：extra 应带经纬度、缩放级别与标签。
	resp, data = env.do("POST", "/api/dev/simulate-callback", map[string]any{
		"from": "loc_user", "msg_type": "location", "location_x": "23.1291", "location_y": "113.2644", "scale": "15", "label": "广州塔",
	}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("模拟位置回调失败: %d %s", resp.StatusCode, string(data))
	}
	waitInboundBySender(t, env, bot.ID, "loc_user", false)
	locEvent := waitForwardedEvent(t, &mu, &events, "location")
	if locEvent == nil {
		t.Fatalf("未收到位置消息 webhook 事件")
	}
	locExtra, _ := locEvent["extra"].(map[string]any)
	if locExtra == nil || locExtra["label"] != "广州塔" || locExtra["latitude"] != 23.1291 || locExtra["longitude"] != 113.2644 || locExtra["scale"] != float64(15) {
		t.Fatalf("位置事件 extra 字段不正确: %v", locEvent)
	}

	// 3) 链接消息：extra 应带标题、描述与完整 URL。
	resp, data = env.do("POST", "/api/dev/simulate-callback", map[string]any{
		"from": "link_user", "msg_type": "link", "title": "产品文档", "description": "发布说明", "url": "https://example.com/doc",
	}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("模拟链接回调失败: %d %s", resp.StatusCode, string(data))
	}
	waitInboundBySender(t, env, bot.ID, "link_user", false)
	linkEvent := waitForwardedEvent(t, &mu, &events, "link")
	if linkEvent == nil {
		t.Fatalf("未收到链接消息 webhook 事件")
	}
	linkExtra, _ := linkEvent["extra"].(map[string]any)
	if linkExtra == nil || linkExtra["title"] != "产品文档" || linkExtra["description"] != "发布说明" || linkExtra["url"] != "https://example.com/doc" {
		t.Fatalf("链接事件 extra 字段不正确: %v", linkEvent)
	}

	// 4) 事件消息：应转发且带 event/event_key，但不触发自动回复。
	resp, data = env.do("POST", "/api/dev/simulate-callback", map[string]any{
		"from": "event_user", "msg_type": "event", "event": "subscribe", "event_key": "menu-1",
	}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("模拟事件回调失败: %d %s", resp.StatusCode, string(data))
	}
	eventMsg := waitInboundBySender(t, env, bot.ID, "event_user", false)
	if !strings.Contains(eventMsg.Content, "subscribe") {
		t.Fatalf("事件消息内容不正确: %q", eventMsg.Content)
	}
	eventEvent := waitForwardedEvent(t, &mu, &events, "event")
	if eventEvent == nil {
		t.Fatalf("未收到事件消息 webhook 事件")
	}
	evExtra, _ := eventEvent["extra"].(map[string]any)
	if evExtra == nil || evExtra["event"] != "subscribe" || evExtra["event_key"] != "menu-1" {
		t.Fatalf("事件消息 extra 字段不正确: %v", eventEvent)
	}
	if _, hasAutoReply := eventEvent["auto_reply"]; hasAutoReply {
		t.Fatalf("事件消息不应触发自动回复: %v", eventEvent)
	}

	// 5) 拉取接口：位置、链接、事件均应带 extra，video 缩略图标记与 file_name 等字段保持可用。
	resp, data = env.do("POST", "/api/admin/tokens", map[string]any{"name": "全类型读取"}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("创建只读 Token 失败: %d %s", resp.StatusCode, string(data))
	}
	apiToken := decodeMap(t, data)["token"].(string)
	resp, data = env.do("GET", "/api/v1/messages?direction=in&limit=100", nil, false, map[string]string{"Authorization": "Bearer " + apiToken})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("API 拉取消息失败: %d %s", resp.StatusCode, string(data))
	}
	list, _ := decodeMap(t, data)["messages"].([]any)
	seen := map[string]bool{}
	for _, raw := range list {
		item, _ := raw.(map[string]any)
		if item == nil {
			continue
		}
		sender, _ := item["from"].(string)
		extra, _ := item["extra"].(map[string]any)
		switch sender {
		case "loc_user":
			if item["type"] != "location" || extra == nil || extra["label"] != "广州塔" || extra["latitude"] != 23.1291 {
				t.Fatalf("拉取接口位置消息 extra 不正确: %v", item)
			}
			seen["loc_user"] = true
		case "link_user":
			if item["type"] != "link" || extra == nil || extra["url"] != "https://example.com/doc" {
				t.Fatalf("拉取接口链接消息 extra 不正确: %v", item)
			}
			seen["link_user"] = true
		case "event_user":
			if item["type"] != "event" || extra == nil || extra["event"] != "subscribe" || extra["event_key"] != "menu-1" {
				t.Fatalf("拉取接口事件消息 extra 不正确: %v", item)
			}
			seen["event_user"] = true
		}
	}
	if !seen["loc_user"] || !seen["link_user"] || !seen["event_user"] {
		t.Fatalf("拉取接口未返回全部新增转发类型: seen=%v", seen)
	}
}
