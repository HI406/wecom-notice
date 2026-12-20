package httpapi

import (
	"net/http"
	"testing"
)

// TestClientIPTrustBoundary 覆盖直连对端信任边界、ESA 权威头优先、回退与防注入。
// 任何来自公网的 X-Forwarded-For / X-Real-IP / Ali-Real-Client-IP 都不得影响结果。
func TestClientIPTrustBoundary(t *testing.T) {
	cases := []struct {
		name       string
		remoteAddr string
		headers    map[string]string
		want       string
	}{
		{
			name:       "公网直连忽略全部伪造头",
			remoteAddr: "203.0.113.50:43120",
			headers: map[string]string{
				"X-Forwarded-For":     "203.0.113.77",
				"X-Real-IP":           "198.51.100.66",
				"Ali-Real-Client-IP": "192.0.2.88",
			},
			want: "203.0.113.50",
		},
		{
			name:       "公网直连的转发链也无法伪造",
			remoteAddr: "[2001:db8:abcd::20]:443",
			headers:    map[string]string{"X-Forwarded-For": "203.0.113.1, 203.0.113.2, 203.0.113.3"},
			want:       "2001:db8:abcd::20",
		},
		{
			name:       "内网反代优先ESA权威头而忽略XFF",
			remoteAddr: "172.18.0.1:49152",
			headers: map[string]string{
				"Ali-Real-Client-IP": " 203.0.113.9 ",
				"X-Forwarded-For":     "203.0.113.77, 198.51.100.88, 198.51.100.26",
				"X-Real-IP":           "198.51.100.26",
			},
			want: "203.0.113.9",
		},
		{
			name:       "内网反代IPv6权威地址规范化",
			remoteAddr: "[192.168.1.5]:8080",
			headers:    map[string]string{"Ali-Real-Client-IP": "2001:db8::f00d"},
			want:       "2001:db8::f00d",
		},
		{
			name:       "权威头缺失时仅回退Nginx覆盖的真实对端",
			remoteAddr: "172.18.0.1:49152",
			headers:    map[string]string{"X-Real-IP": "198.51.100.26", "X-Forwarded-For": "203.0.113.77"},
			want:       "198.51.100.26",
		},
		{
			name:       "权威头不是单个IP时丢弃并回退",
			remoteAddr: "172.18.0.1:49152",
			headers:    map[string]string{"Ali-Real-Client-IP": "203.0.113.77, 127.0.0.1", "X-Real-IP": "198.51.100.26"},
			want:       "198.51.100.26",
		},
		{
			name:       "所有代理头非法或缺失绝不采信XFF",
			remoteAddr: "127.0.0.1:4567",
			headers:    map[string]string{"Ali-Real-Client-IP": "unknown", "X-Real-IP": "not-an-ip", "X-Forwarded-For": "203.0.113.77"},
			want:       "127.0.0.1",
		},
		{
			name:       "IPv6回环反代的X-Real-IP回退",
			remoteAddr: "[::1]:4567",
			headers:    map[string]string{"Ali-Real-Client-IP": "198.51.100.42"},
			want:       "198.51.100.42",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, err := http.NewRequest(http.MethodGet, "http://example.test/healthz", nil)
			if err != nil {
				t.Fatalf("创建请求: %v", err)
			}
			r.RemoteAddr = tc.remoteAddr
			for k, v := range tc.headers {
				r.Header.Set(k, v)
			}
			if got := clientIP(r); got != tc.want {
				t.Fatalf("clientIP=%q，want=%q", got, tc.want)
			}
		})
	}
}
