package wecom

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// fakeWecom 模拟企业微信 gettoken 与 message/send 接口。
type fakeWecom struct {
	tokenCalls   int32
	sendCalls    int32
	firstSendErr int // 首次发送返回的错误码（模拟 token 过期）
	lastPayload  map[string]any
}

// startFakeWecom 启动模拟企业微信服务。
func startFakeWecom(t *testing.T, f *fakeWecom) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/cgi-bin/gettoken", func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&f.tokenCalls, 1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"errcode": 0, "errmsg": "ok", "access_token": "token-" + string(rune('0'+n)), "expires_in": 7200,
		})
	})
	mux.HandleFunc("/cgi-bin/message/send", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&f.sendCalls, 1)
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		f.lastPayload = payload
		if f.firstSendErr != 0 && atomic.LoadInt32(&f.sendCalls) == 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{"errcode": f.firstSendErr, "errmsg": "access_token expired"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "errmsg": "ok", "msgid": "m1"})
	})
	return httptest.NewServer(mux)
}

// TestTokenCacheAndSend 验证 token 缓存命中、发送请求体与 42001 清缓存重试。
func TestTokenCacheAndSend(t *testing.T) {
	f := &fakeWecom{firstSendErr: 42001}
	srv := startFakeWecom(t, f)
	defer srv.Close()
	c := NewClient(srv.URL)
	ctx := context.Background()

	if _, err := c.GetToken(ctx, 1, "ww123", "secret"); err != nil {
		t.Fatalf("首次取 token 失败: %v", err)
	}
	if _, err := c.GetToken(ctx, 1, "ww123", "secret"); err != nil {
		t.Fatalf("缓存取 token 失败: %v", err)
	}
	if atomic.LoadInt32(&f.tokenCalls) != 1 {
		t.Fatalf("token 应命中缓存，实际调用 %d 次", f.tokenCalls)
	}

	res, err := c.Send(ctx, 1, "ww123", "secret", 1000002, "@all", "text", "hello")
	if err != nil {
		t.Fatalf("发送应重试成功: %v", err)
	}
	if res.MsgID != "m1" {
		t.Fatalf("msgid 不匹配: %+v", res)
	}
	if atomic.LoadInt32(&f.sendCalls) != 2 {
		t.Fatalf("42001 后应重试一次，实际发送次数 %d", f.sendCalls)
	}
	if atomic.LoadInt32(&f.tokenCalls) != 2 {
		t.Fatalf("42001 后应重新获取 token，实际 %d 次", f.tokenCalls)
	}
	text, _ := f.lastPayload["text"].(map[string]any)
	if text["content"] != "hello" || f.lastPayload["touser"] != "@all" {
		t.Fatalf("发送请求体不正确: %+v", f.lastPayload)
	}
}

// TestTokenTTLExpiry 验证缓存到期后会重新取 token。
func TestTokenTTLExpiry(t *testing.T) {
	f := &fakeWecom{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&f.tokenCalls, 1)
		_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "access_token": "tok", "expires_in": 60})
	}))
	defer srv.Close()
	c := NewClient(srv.URL)
	now := time.Unix(1000, 0)
	c.SetNow(func() time.Time { return now })
	ctx := context.Background()
	if _, err := c.GetToken(ctx, 1, "ww", "sec"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(60 * time.Second)
	if _, err := c.GetToken(ctx, 1, "ww", "sec"); err != nil {
		t.Fatal(err)
	}
	if atomic.LoadInt32(&f.tokenCalls) != 2 {
		t.Fatalf("过期后应重新获取 token，实际 %d 次", f.tokenCalls)
	}
}

// TestHumanizeError 验证常见企业微信错误码会被翻译为中文排查建议。
func TestHumanizeError(t *testing.T) {
	if got := HumanizeError(&APIError{Code: 60020, Msg: "not allow to access from your ip"}); got == "" || got == "not allow to access from your ip" {
		t.Fatalf("60020 应返回中文提示，得到: %s", got)
	}
	if got := HumanizeError(&APIError{Code: 40001, Msg: "invalid credential"}); got == "" {
		t.Fatal("40001 应有提示")
	}
}
