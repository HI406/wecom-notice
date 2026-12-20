package httpapi

import (
	"net/http"
	"testing"
)

// TestAdminCSRFMiddleware 验证所有管理写接口统一拒绝缺少防伪头或跨源的请求，同时不影响读取与合法的同源请求。
func TestAdminCSRFMiddleware(t *testing.T) {
	e := newTestEnv(t, true)
	e.setupAdmin("admin", "AdminPass!2026")
	// 普通页面读取是安全方法，不需要 CSRF 头。
	resp, data := e.do("GET", "/api/admin/ai/settings", nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET AI 设置应成功: %d %s", resp.StatusCode, string(data))
	}
	// 既有管理写接口与新 AI 写接口一视同仁：缺 X-Requested-With 必须 403，且处理器不得执行。
	for _, path := range []string{"/api/admin/settings", "/api/admin/ai/settings", "/api/admin/ai/test", "/api/admin/ai/summary"} {
		method := "PUT"
		if path == "/api/admin/ai/test" || path == "/api/admin/ai/summary" {
			method = "POST"
		}
		resp, data = e.do(method, path, map[string]any{}, false, nil)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s %s 缺少防伪头应 403，实际 %d %s", method, path, resp.StatusCode, string(data))
		}
		// 只有 X-Requested-With 但 Origin 跨源，也必须 403。
		resp, data = e.do(method, path, map[string]any{}, false, map[string]string{"X-Requested-With": "XMLHttpRequest", "Origin": "https://evil.example"})
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s %s 跨源 Origin 应 403，实际 %d %s", method, path, resp.StatusCode, string(data))
		}
		// 只有 Origin 但缺少约定的 X-Requested-With，也必须 403。
		resp, data = e.do(method, path, map[string]any{}, false, map[string]string{"Origin": e.baseURL})
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s %s 缺少 X-Requested-With 应 403，实际 %d %s", method, path, resp.StatusCode, string(data))
		}
	}
	// 合法同源管理员请求仍正常执行；{} 表示保留当前配置不变。
	resp, data = e.do("PUT", "/api/admin/settings", map[string]any{}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("带防伪头的设置保存应成功: %d %s", resp.StatusCode, string(data))
	}
	resp, data = e.do("PUT", "/api/admin/ai/settings", map[string]any{}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("带防伪头的 AI 设置保存应成功: %d %s", resp.StatusCode, string(data))
	}
	// 正常带头的 AI 动作通过 CSRF 层，由业务校验决定返回（当前未授权/无 Key 应为 400 而非 403）。
	resp, data = e.do("POST", "/api/admin/ai/test", map[string]any{}, true, nil)
	if resp.StatusCode == http.StatusForbidden {
		t.Fatalf("合法带头的 AI 测试不应被 CSRF 拦截: %d %s", resp.StatusCode, string(data))
	}
	resp, data = e.do("POST", "/api/admin/ai/summary", map[string]any{"range": "today"}, true, nil)
	if resp.StatusCode == http.StatusForbidden {
		t.Fatalf("合法带头的 AI 摘要不应被 CSRF 拦截: %d %s", resp.StatusCode, string(data))
	}
	// 管理接口的只读方法不受影响，未登录仍走各自的认证逻辑。
	resp, data = e.do("GET", "/api/admin/settings", nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("带登录会话的 GET 设置应成功: %d %s", resp.StatusCode, string(data))
	}
}
