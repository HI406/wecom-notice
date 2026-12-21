package httpapi

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// TestAdminTestSendGETMethod 验证管理页调试发送支持 GET 查询参数，并校验消息类型、字段与来源记录。
//
// 参数：t 为测试上下文。
// 返回值：无；断言失败时终止测试。
func TestAdminTestSendGETMethod(t *testing.T) {
	e := newTestEnv(t, false)
	e.setupAdmin("admin", "AdminPass!2026")
	_, _ = e.configureBot()
	bot, err := e.st.GetDefaultBot()
	if err != nil {
		t.Fatalf("读取默认机器人失败: %v", err)
	}

	// 1) 缺少 X-Requested-With 时拒绝 GET，避免被跨站请求触发发送。
	resp, data := e.do("GET", "/api/admin/bot/test-send?msg="+url.QueryEscape("不应发送"), nil, false, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("缺少请求标识应返回 403，实际 %d %s", resp.StatusCode, string(data))
	}

	// 2) GET + markdown：查询参数应被解析为 Markdown 消息并记录 GET · markdown 来源。
	query := url.Values{}
	query.Set("msg_type", "markdown")
	query.Set("msg", "**部署完成**")
	query.Set("touser", "zhangsan")
	resp, data = e.do("GET", "/api/admin/bot/test-send?"+query.Encode(), nil, true, map[string]string{"User-Agent": "AdminBrowser/2.0"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET 测试发送失败: %d %s", resp.StatusCode, string(data))
	}
	mdID := int64(decodeMap(t, data)["message_id"].(float64))
	mdMsg, err := e.st.GetMessage(mdID)
	if err != nil {
		t.Fatalf("读取 GET markdown 消息失败: %v", err)
	}
	if mdMsg.MsgType != "markdown" || mdMsg.Content != "**部署完成**" || mdMsg.Source != "test" {
		t.Fatalf("GET markdown 消息字段不正确: type=%q content=%q source=%q", mdMsg.MsgType, mdMsg.Content, mdMsg.Source)
	}
	if !strings.Contains(mdMsg.SourceLabel, "系统内测试发送（GET · markdown）") || !strings.Contains(mdMsg.SourceLabel, "操作人 admin") {
		t.Fatalf("GET markdown 来源说明不正确: %q", mdMsg.SourceLabel)
	}
	if mdMsg.SourceUserAgent != "AdminBrowser/2.0" {
		t.Fatalf("GET markdown UA 记录不正确: %q", mdMsg.SourceUserAgent)
	}

	// 3) GET + textcard：验证标题、描述、跳转链接、按钮文字与路径指定机器人均可解析。
	cardQuery := url.Values{}
	cardQuery.Set("msg_type", "textcard")
	cardQuery.Set("title", "磁盘空间不足")
	cardQuery.Set("description", "数据库节点占用 92%")
	cardQuery.Set("url", "https://example.com/ops/disk")
	cardQuery.Set("btntxt", "查看")
	resp, data = e.do("GET", fmt.Sprintf("/api/admin/bots/%d/test-send?%s", bot.ID, cardQuery.Encode()), nil, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET 链接卡片测试发送失败: %d %s", resp.StatusCode, string(data))
	}
	cardID := int64(decodeMap(t, data)["message_id"].(float64))
	cardMsg, err := e.st.GetMessage(cardID)
	if err != nil {
		t.Fatalf("读取 GET textcard 消息失败: %v", err)
	}
	if cardMsg.MsgType != "textcard" || cardMsg.Content != "磁盘空间不足" {
		t.Fatalf("GET textcard 消息字段不正确: type=%q content=%q", cardMsg.MsgType, cardMsg.Content)
	}
	if !strings.Contains(cardMsg.Extra, "数据库节点占用 92%") || !strings.Contains(cardMsg.Extra, "https://example.com/ops/disk") {
		t.Fatalf("GET textcard 附加字段未保留: %q", cardMsg.Extra)
	}
	if !strings.Contains(cardMsg.SourceLabel, "系统内测试发送（GET · textcard）") {
		t.Fatalf("GET textcard 来源说明不正确: %q", cardMsg.SourceLabel)
	}
}
