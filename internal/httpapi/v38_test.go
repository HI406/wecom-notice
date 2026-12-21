package httpapi

import (
	"net/http"
	"testing"
)

// TestAuditKeywordFilterAndPagination 验证审计日志支持关键词、账号、动作、日期筛选与分页返回。
//
// 参数：t 为测试上下文。
// 返回值：无；断言失败时终止测试。
func TestAuditKeywordFilterAndPagination(t *testing.T) {
	e := newTestEnv(t, false)
	e.setupAdmin("admin", "AdminPass!2026")
	for i := 0; i < 3; i++ {
		if err := e.st.AddAudit("alice", "login_failed", "密码错误详情 needle-marker", "10.9.8.7"); err != nil {
			t.Fatalf("写入审计记录失败: %v", err)
		}
	}
	if err := e.st.AddAudit("bob", "login_success", "正常登录", "10.0.0.1"); err != nil {
		t.Fatalf("写入审计记录失败: %v", err)
	}

	resp, data := e.do("GET", "/api/admin/audit?q=needle-marker&page=1&size=2", nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("关键词查询审计日志失败: %d %s", resp.StatusCode, string(data))
	}
	body := decodeMap(t, data)
	if int(body["total"].(float64)) < 3 {
		t.Fatalf("关键词查询总数不正确: %v", body["total"])
	}
	if int(body["page"].(float64)) != 1 || int(body["size"].(float64)) != 2 {
		t.Fatalf("分页参数返回不正确: page=%v size=%v", body["page"], body["size"])
	}
	logs, _ := body["logs"].([]any)
	if len(logs) != 2 {
		t.Fatalf("每页应返回 2 条，实际 %d 条", len(logs))
	}
	for _, item := range logs {
		entry := item.(map[string]any)
		if entry["actor"] != "alice" || entry["ip"] != "10.9.8.7" {
			t.Fatalf("关键词筛选结果不正确: %v", entry)
		}
	}

	// 第 2 页 + 账号/动作/IP 组合查询。
	resp, data = e.do("GET", "/api/admin/audit?q=10.9.8.7&actor=alice&action=login_failed&page=2&size=2", nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("组合筛选失败: %d %s", resp.StatusCode, string(data))
	}
	body = decodeMap(t, data)
	logs, _ = body["logs"].([]any)
	if int(body["total"].(float64)) < 3 || len(logs) != 1 {
		t.Fatalf("组合筛选第 2 页结果不正确: total=%v logs=%d", body["total"], len(logs))
	}

	// 日期上界之后没有记录。
	resp, data = e.do("GET", "/api/admin/audit?q=needle-marker&from=2099-01-01", nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("日期筛选失败: %d %s", resp.StatusCode, string(data))
	}
	if total := int(decodeMap(t, data)["total"].(float64)); total != 0 {
		t.Fatalf("未来日期筛选应为 0 条，实际 %d", total)
	}
}
