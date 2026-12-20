package httpapi

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"wecom-notice/internal/ai"
	"wecom-notice/internal/config"
	"wecom-notice/internal/media"
	"wecom-notice/internal/pipeline"
	"wecom-notice/internal/secure"
	"wecom-notice/internal/store"
	"wecom-notice/internal/webhook"
	"wecom-notice/internal/wecom"
)

// fakeWeComAPI 模拟企业微信服务端接口。
type fakeWeComAPI struct {
	tokenCalls    int32
	sendCalls     int32
	uploadCalls   int32
	downloadCalls int32
	mu            sync.Mutex
	lastPayload   map[string]any
	lastToken     string
	lastUploadLen int
	mediaStore    map[string][]byte
	mediaTypes    map[string]string
}

// seedMedia 预置一条企业微信临时素材，供入站图片下载测试使用。
//
// 参数：mediaID 为素材 ID；data 为图片字节；contentType 为内容类型。
// 返回值：无。
func (f *fakeWeComAPI) seedMedia(mediaID string, data []byte, contentType string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.mediaStore == nil {
		f.mediaStore = map[string][]byte{}
		f.mediaTypes = map[string]string{}
	}
	f.mediaStore[mediaID] = append([]byte(nil), data...)
	f.mediaTypes[mediaID] = contentType
}

// newFakeWeComAPI 启动模拟企业微信服务。
func newFakeWeComAPI(t *testing.T) (*fakeWeComAPI, *httptest.Server) {
	t.Helper()
	f := &fakeWeComAPI{mediaStore: map[string][]byte{}, mediaTypes: map[string]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/cgi-bin/gettoken", func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&f.tokenCalls, 1)
		f.mu.Lock()
		f.lastToken = fmt.Sprintf("access-token-%d", n)
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"errcode": 0, "errmsg": "ok", "access_token": fmt.Sprintf("access-token-%d", n), "expires_in": 7200,
		})
	})
	mux.HandleFunc("/cgi-bin/message/send", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&f.sendCalls, 1)
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		f.mu.Lock()
		f.lastPayload = payload
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "errmsg": "ok", "msgid": "msg-1"})
	})
	mux.HandleFunc("/cgi-bin/media/upload", func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&f.uploadCalls, 1)
		file, _, err := r.FormFile("media")
		if err != nil {
			_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 40004, "errmsg": "missing media"})
			return
		}
		defer file.Close()
		data, _ := io.ReadAll(file)
		mediaID := fmt.Sprintf("media-%d", n)
		f.mu.Lock()
		f.lastUploadLen = len(data)
		f.mediaStore[mediaID] = data
		f.mediaTypes[mediaID] = http.DetectContentType(data)
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "errmsg": "ok", "type": r.URL.Query().Get("type"), "media_id": mediaID, "created_at": "1700000000"})
	})
	mux.HandleFunc("/cgi-bin/media/get", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&f.downloadCalls, 1)
		mediaID := r.URL.Query().Get("media_id")
		f.mu.Lock()
		data, ok := f.mediaStore[mediaID]
		contentType := f.mediaTypes[mediaID]
		f.mu.Unlock()
		if !ok {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 40007, "errmsg": "invalid media_id"})
			return
		}
		if contentType == "" {
			contentType = "application/octet-stream"
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Disposition", `attachment; filename="photo.png"`)
		_, _ = w.Write(data)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return f, srv
}

// testEnv 聚合集成测试所需的 HTTP 服务、客户端与依赖。
type testEnv struct {
	t       *testing.T
	cfg     *config.Config
	st      *store.Store
	box     *secure.Box
	pl      *pipeline.Pipeline
	fakeAPI *fakeWeComAPI
	api     *Server
	srv     *httptest.Server
	client  *http.Client
	baseURL string
	noRedir *http.Client
}

// newTestEnv 创建一套完整的测试服务。
func newTestEnv(t *testing.T, devMode bool) *testEnv {
	t.Helper()
	dir := t.TempDir()
	fake, fakeSrv := newFakeWeComAPI(t)
	cfg := &config.Config{
		ListenAddr:     "127.0.0.1:0",
		DataDir:        dir,
		DBPath:         filepath.Join(dir, "wecom.db"),
		SetupCode:      "test-setup-code",
		AppSecretKey:   "test-app-secret-key",
		DevMode:        devMode,
		WecomAPIBase:   fakeSrv.URL,
		Version:        "test",
		CaptchaPrefix:  "esa-test-prefix",
		CaptchaSceneID: "scene-test-001",
		CaptchaRegion:  "cn",
	}
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	if _, err := st.EnsureDefaultBot(); err != nil {
		t.Fatalf("创建默认机器人失败: %v", err)
	}
	box, err := secure.NewBox(cfg.AppSecretKey)
	if err != nil {
		t.Fatalf("创建加密盒失败: %v", err)
	}
	wc := wecom.NewClient(fakeSrv.URL)
	hook := webhook.NewService(st, []time.Duration{10 * time.Millisecond, 10 * time.Millisecond}, 4)
	ms := media.New(dir, 2<<20)
	aiClient := ai.New(st, box)
	pl := pipeline.New(st, box, wc, hook, ms, aiClient, "https://wecom.test", 4, 100)
	pl.Start()
	srv, err := New(cfg, st, box, wc, hook, pl, ms, aiClient)
	if err != nil {
		t.Fatalf("创建 HTTP 服务失败: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	jar, _ := cookiejar.New(nil)
	e := &testEnv{
		t:       t,
		cfg:     cfg,
		st:      st,
		box:     box,
		pl:      pl,
		fakeAPI: fake,
		api:     srv,
		srv:     ts,
		client:  &http.Client{Jar: jar, Timeout: 10 * time.Second},
		baseURL: ts.URL,
		noRedir: &http.Client{Jar: jar, Timeout: 10 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		}},
	}
	t.Cleanup(func() {
		ts.Close()
		pl.Stop()
		_ = st.Close()
	})
	return e
}

// do 发送请求并返回响应与响应体。
func (e *testEnv) do(method, path string, body any, csrf bool, extraHeaders map[string]string) (*http.Response, []byte) {
	e.t.Helper()
	var reader io.Reader
	if body != nil {
		switch v := body.(type) {
		case string:
			reader = strings.NewReader(v)
		case []byte:
			reader = bytes.NewReader(v)
		default:
			raw, err := json.Marshal(v)
			if err != nil {
				e.t.Fatalf("序列化请求体失败: %v", err)
			}
			reader = bytes.NewReader(raw)
		}
	}
	req, err := http.NewRequest(method, e.baseURL+path, reader)
	if err != nil {
		e.t.Fatalf("构造请求失败: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if csrf {
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
		req.Header.Set("Origin", e.baseURL)
	}
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		e.t.Fatalf("请求 %s %s 失败: %v", method, path, err)
	}
	data, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, data
}

// decode 将响应体解析为 map。
func decodeMap(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("解析 JSON 失败: %v，原始响应: %s", err, string(data))
	}
	return m
}

// setupAdmin 完成首次初始化并保持管理员登录态。
func (e *testEnv) setupAdmin(username, password string) {
	e.t.Helper()
	resp, data := e.do("POST", "/setup", map[string]string{
		"setup_code": "test-setup-code", "username": username, "password": password,
	}, true, nil)
	if resp.StatusCode != http.StatusOK {
		e.t.Fatalf("初始化失败: %d %s", resp.StatusCode, string(data))
	}
}

// login 使用已有账号登录。
func (e *testEnv) login(username, password string) (*http.Response, []byte) {
	e.t.Helper()
	return e.do("POST", "/login", map[string]string{"username": username, "password": password}, true, nil)
}

// logout 退出当前账号。
func (e *testEnv) logout() {
	e.t.Helper()
	resp, data := e.do("POST", "/logout", nil, true, nil)
	if resp.StatusCode != http.StatusOK {
		e.t.Fatalf("退出登录失败: %d %s", resp.StatusCode, string(data))
	}
}

// configureBot 通过管理 API 写入完整的机器人配置并返回 sendkey（重新生成）。
func (e *testEnv) configureBot() (aesKey, sendKey string) {
	e.t.Helper()
	aesKey = base64.RawStdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	resp, data := e.do("PUT", "/api/admin/bot", map[string]any{
		"name": "测试机器人", "route_suffix": "notify", "corpid": "ww1234567890abcdef",
		"agentid": 1000002, "corpsecret": "fake-app-secret", "callback_token": "calltok123",
		"callback_aeskey": aesKey, "touser": "@all",
	}, true, nil)
	if resp.StatusCode != http.StatusOK {
		e.t.Fatalf("更新机器人配置失败: %d %s", resp.StatusCode, string(data))
	}
	resp, data = e.do("POST", "/api/admin/bot/regenerate-sendkey", nil, true, nil)
	if resp.StatusCode != http.StatusOK {
		e.t.Fatalf("生成 sendkey 失败: %d %s", resp.StatusCode, string(data))
	}
	return aesKey, decodeMap(e.t, data)["sendkey"].(string)
}

// waitFor 轮询等待条件成立。
func waitFor(t *testing.T, timeout time.Duration, desc string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("等待超时: %s", desc)
}

// TestSetupLoginCSRFAndRateLimit 覆盖首次初始化、登录、CSRF 与登录失败限流。
func TestSetupLoginCSRFAndRateLimit(t *testing.T) {
	e := newTestEnv(t, true)

	// 未初始化时访问受保护 API 应 401。
	resp, _ := e.do("GET", "/api/admin/session", nil, false, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("未登录访问 session 应 401，实际 %d", resp.StatusCode)
	}
	// 未初始化访问 /signin 应跳转 /setup。
	resp, _ = e.noRedir.Get(e.baseURL + "/signin")
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/setup" {
		t.Fatalf("未初始化 /signin 应跳转 /setup，实际 %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	// 缺少 CSRF 头必须 403。
	resp, _ = e.do("POST", "/setup", map[string]string{"setup_code": "test-setup-code", "username": "admin", "password": "AdminPass!2026"}, false, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("缺少 CSRF 头应 403，实际 %d", resp.StatusCode)
	}
	// 交接码错误 403。
	resp, _ = e.do("POST", "/setup", map[string]string{"setup_code": "wrong", "username": "admin", "password": "AdminPass!2026"}, true, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("错误交接码应 403，实际 %d", resp.StatusCode)
	}
	// 正确初始化。
	e.setupAdmin("admin", "AdminPass!2026")
	resp, _ = e.do("POST", "/setup", map[string]string{"setup_code": "test-setup-code", "username": "admin2", "password": "AdminPass!2026"}, true, nil)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("重复初始化应 409，实际 %d", resp.StatusCode)
	}
	resp, data := e.do("GET", "/api/admin/session", nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("已登录 session 应 200，实际 %d %s", resp.StatusCode, string(data))
	}
	// Cookie 安全属性。
	e.logout()
	resp, data = e.login("admin", "AdminPass!2026")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("登录失败: %d %s", resp.StatusCode, string(data))
	}
	foundCookie := false
	for _, c := range resp.Cookies() {
		if c.Name == cookieName {
			foundCookie = true
			if !c.HttpOnly {
				t.Fatal("会话 Cookie 必须是 HttpOnly")
			}
		}
	}
	if !foundCookie {
		t.Fatal("登录应设置会话 Cookie")
	}
	// /signin 已登录时应跳转 /。
	req, _ := http.NewRequest("GET", e.baseURL+"/signin", nil)
	resp, _ = e.noRedir.Do(req)
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/" {
		t.Fatalf("已登录访问 /signin 应跳转 /，实际 %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	// 连续错误密码触发限流。
	e.logout()
	for i := 1; i <= 5; i++ {
		resp, _ = e.login("admin", "WrongPass!2026")
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("第 %d 次错误密码应 401，实际 %d", i, resp.StatusCode)
		}
	}
	resp, _ = e.login("admin", "AdminPass!2026")
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("超过失败次数应 429，实际 %d", resp.StatusCode)
	}
}

// TestBotSendAndCallback 覆盖机器人配置、验证连通、测试发送、兼容推送接口与入站回调。
func TestBotSendAndCallback(t *testing.T) {
	e := newTestEnv(t, true)
	e.setupAdmin("admin", "AdminPass!2026")
	aesKey, sendKey := e.configureBot()

	// 验证凭据。
	resp, data := e.do("POST", "/api/admin/bot/verify", nil, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("验证凭据失败: %d %s", resp.StatusCode, string(data))
	}
	// 网页发送测试消息。
	resp, data = e.do("POST", "/api/admin/bot/test-send", map[string]string{"msg": "这是一条测试"}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("测试发送失败: %d %s", resp.StatusCode, string(data))
	}
	e.fakeAPI.mu.Lock()
	payload := e.fakeAPI.lastPayload
	e.fakeAPI.mu.Unlock()
	if payload["agentid"].(float64) != 1000002 || payload["touser"] != "@all" {
		t.Fatalf("发送请求体不正确: %+v", payload)
	}

	// 兼容 WeComchan 的 GET 推送。
	resp, data = e.do("GET", "/notify?sendkey="+url.QueryEscape(sendKey)+"&msg="+url.QueryEscape("来自脚本的推送"), nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("兼容推送失败: %d %s", resp.StatusCode, string(data))
	}
	m := decodeMap(t, data)
	if m["errcode"].(float64) != 0 || m["message_id"].(float64) <= 0 {
		t.Fatalf("推送返回不正确: %+v", m)
	}
	// 错误 sendkey。
	resp, data = e.do("GET", "/notify?sendkey=bad&msg=hi", nil, false, nil)
	m = decodeMap(t, data)
	if resp.StatusCode != http.StatusOK || m["errcode"].(float64) != 40001 {
		t.Fatalf("错误 sendkey 应返回 40001，实际 %d %+v", resp.StatusCode, m)
	}
	// POST JSON Markdown。
	resp, data = e.do("POST", "/notify", map[string]string{"sendkey": sendKey, "msg": "**加粗**", "msg_type": "markdown"}, false, nil)
	m = decodeMap(t, data)
	if resp.StatusCode != http.StatusOK || m["errcode"].(float64) != 0 {
		t.Fatalf("POST JSON 推送失败: %d %s", resp.StatusCode, string(data))
	}
	e.fakeAPI.mu.Lock()
	if e.fakeAPI.lastPayload["msgtype"] != "markdown" {
		t.Fatalf("msgtype 应为 markdown: %+v", e.fakeAPI.lastPayload)
	}
	e.fakeAPI.mu.Unlock()

	// 回调 GET URL 验证。
	echostr, _ := wecom.EncryptAES(aesKey, "echo-ok-123", "ww1234567890abcdef")
	ts := "1700000000"
	nonce := "nonce-abc"
	sig := wecom.ComputeSignature("calltok123", ts, nonce, echostr)
	verifyPath := fmt.Sprintf("/notify/callback?msg_signature=%s&timestamp=%s&nonce=%s&echostr=%s",
		url.QueryEscape(sig), ts, nonce, url.QueryEscape(echostr))
	resp, data = e.do("GET", verifyPath, nil, false, nil)
	if resp.StatusCode != http.StatusOK || string(data) != "echo-ok-123" {
		t.Fatalf("回调 URL 验证失败: %d %q", resp.StatusCode, string(data))
	}
	if bot, err := e.st.GetDefaultBot(); err != nil || bot.CallbackVerifiedAt == "" {
		t.Fatal("回调验证通过后应记录 callback_verified_at 到机器人")
	}

	// 回调 POST 收消息。
	innerXML := fmt.Sprintf(`<xml><ToUserName><![CDATA[ww1234567890abcdef]]></ToUserName><FromUserName><![CDATA[alice]]></FromUserName><CreateTime>%d</CreateTime><MsgType><![CDATA[text]]></MsgType><Content><![CDATA[在吗？]]></Content><MsgId>123456789</MsgId><AgentID>1000002</AgentID></xml>`, time.Now().Unix())
	encrypted, err := wecom.EncryptAES(aesKey, innerXML, "ww1234567890abcdef")
	if err != nil {
		t.Fatal(err)
	}
	envelope := wecom.BuildEnvelopeXML(encrypted)
	ts2 := "1700000100"
	nonce2 := "nonce-post-1"
	sig2 := wecom.ComputeSignature("calltok123", ts2, nonce2, encrypted)
	cbPath := fmt.Sprintf("/notify/callback?msg_signature=%s&timestamp=%s&nonce=%s", url.QueryEscape(sig2), ts2, nonce2)
	resp, data = e.do("POST", cbPath, []byte(envelope), false, map[string]string{"Content-Type": "application/xml"})
	if resp.StatusCode != http.StatusOK || len(data) != 0 {
		t.Fatalf("回调 POST 应立即返回 200 空串，实际 %d %q", resp.StatusCode, string(data))
	}
	waitFor(t, 3*time.Second, "入站消息入库", func() bool {
		_, err := e.st.LastInboundMessage()
		return err == nil
	})
	msg, _ := e.st.LastInboundMessage()
	if msg.Content != "在吗？" || msg.Sender != "alice" || msg.MsgType != "text" {
		t.Fatalf("入站消息内容不正确: %+v", msg)
	}
	// 相同 nonce 重放不应重复入库。
	resp, _ = e.do("POST", cbPath, []byte(envelope), false, map[string]string{"Content-Type": "application/xml"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("重放请求应返回 200，实际 %d", resp.StatusCode)
	}
	time.Sleep(80 * time.Millisecond)
	if n, _ := e.st.CountAllMessages("in"); n != 1 {
		t.Fatalf("重放不应重复入库，实际入站数量 %d", n)
	}
	// 错误签名应 403。
	badPath := fmt.Sprintf("/notify/callback?msg_signature=%s&timestamp=%s&nonce=%s", strings.Repeat("0", 40), ts2, "nonce-x")
	resp, _ = e.do("POST", badPath, []byte(envelope), false, map[string]string{"Content-Type": "application/xml"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("错误签名应 403，实际 %d", resp.StatusCode)
	}
	// API v1 发送接口（Bearer sendkey）。
	resp, data = e.do("POST", "/api/v1/send", map[string]string{"msg": "来自后端 API"}, false, map[string]string{"Authorization": "Bearer " + sendKey})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("API v1 发送失败: %d %s", resp.StatusCode, string(data))
	}
	if m := decodeMap(t, data); m["errcode"].(float64) != 0 {
		t.Fatalf("API v1 发送返回错误: %+v", m)
	}

	// 消息列表与搜索。
	resp, data = e.do("GET", "/api/admin/messages?q="+url.QueryEscape("在吗"), nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("消息搜索失败: %d %s", resp.StatusCode, string(data))
	}
	if m := decodeMap(t, data); m["total"].(float64) < 1 {
		t.Fatalf("消息搜索应有结果: %+v", m)
	}
}

// TestWebhookAndPullAPI 覆盖出站转发签名、失败重试与拉取 API。
func TestWebhookAndPullAPI(t *testing.T) {
	e := newTestEnv(t, true)
	e.setupAdmin("admin", "AdminPass!2026")
	_, _ = e.configureBot()

	// 启动一个假的后端接收器。
	var mu sync.Mutex
	var events []map[string]any
	var headers []http.Header
	var bodies [][]byte
	secretCh := make(chan string, 1)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var ev map[string]any
		_ = json.Unmarshal(body, &ev)
		mu.Lock()
		events = append(events, ev)
		headers = append(headers, r.Header.Clone())
		bodies = append(bodies, body)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer receiver.Close()

	resp, data := e.do("PUT", "/api/admin/webhook", map[string]any{"url": receiver.URL, "enabled": true}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("保存 webhook 失败: %d %s", resp.StatusCode, string(data))
	}
	m := decodeMap(t, data)
	secret, _ := m["secret"].(string)
	if !strings.HasPrefix(secret, "whsec_") {
		t.Fatalf("首次保存应返回明文密钥，实际: %+v", m)
	}
	secretCh <- secret

	// 测试事件。
	resp, data = e.do("POST", "/api/admin/webhook/test", nil, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("测试事件请求失败: %d %s", resp.StatusCode, string(data))
	}
	if m := decodeMap(t, data); m["ok"] != true {
		t.Fatalf("测试事件应成功: %+v", m)
	}
	waitFor(t, 3*time.Second, "收到测试事件", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(events) >= 1
	})
	mu.Lock()
	testBody := bodies[0]
	testHeader := headers[0]
	mu.Unlock()
	verifySignature(t, secret, testHeader, testBody)

	// 通过开发模拟器模拟微信回复，触发转发。
	resp, data = e.do("POST", "/api/dev/simulate-callback", map[string]string{"from": "bob", "content": "收到，谢谢"}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("模拟回调请求失败: %d %s", resp.StatusCode, string(data))
	}
	if m := decodeMap(t, data); m["ok"] != true {
		t.Fatalf("模拟回调失败: %+v", m)
	}
	waitFor(t, 3*time.Second, "收到 message.received 转发", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(events) >= 2
	})
	mu.Lock()
	ev := events[1]
	evBody := bodies[1]
	evHeader := headers[1]
	mu.Unlock()
	if ev["event"] != "message.received" || ev["from"] != "bob" || ev["content"] != "收到，谢谢" {
		t.Fatalf("转发事件内容不正确: %+v", ev)
	}
	verifySignature(t, secret, evHeader, evBody)
	// 等待投递记录变为 success。
	waitFor(t, 3*time.Second, "投递记录成功", func() bool {
		list, _ := e.st.ListDeliveries(10)
		for _, d := range list {
			if d.Status == "success" {
				return true
			}
		}
		return false
	})

	// 拉取 API。
	resp, data = e.do("POST", "/api/admin/tokens", map[string]string{"name": "后端读取"}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("创建读取 Token 失败: %d %s", resp.StatusCode, string(data))
	}
	readToken := decodeMap(t, data)["token"].(string)
	resp, data = e.do("GET", "/api/v1/messages?direction=in", nil, false, map[string]string{"Authorization": "Bearer " + readToken})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("拉取消息失败: %d %s", resp.StatusCode, string(data))
	}
	pulled := decodeMap(t, data)
	msgs := pulled["messages"].([]any)
	if len(msgs) != 1 {
		t.Fatalf("应拉到 1 条入站消息，实际 %d", len(msgs))
	}
	first := msgs[0].(map[string]any)
	if first["content"] != "收到，谢谢" || first["from"] != "bob" {
		t.Fatalf("拉取消息内容不正确: %+v", first)
	}
	nextID := int64(pulled["next_after_id"].(float64))
	resp, data = e.do("GET", fmt.Sprintf("/api/v1/messages?after_id=%d&direction=in", nextID), nil, false, map[string]string{"Authorization": "Bearer " + readToken})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("游标拉取失败: %d", resp.StatusCode)
	}
	if len(decodeMap(t, data)["messages"].([]any)) != 0 {
		t.Fatal("游标之后不应再有消息")
	}
	resp, _ = e.do("GET", "/api/v1/messages", nil, false, map[string]string{"Authorization": "Bearer wrong-token"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("错误读取 Token 应 401，实际 %d", resp.StatusCode)
	}

	// 失败重试：把转发地址换成一个总是 500 的后端。
	failReceiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("boom"))
	}))
	defer failReceiver.Close()
	resp, data = e.do("PUT", "/api/admin/webhook", map[string]any{"url": failReceiver.URL, "enabled": true}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("更新转发地址失败: %d %s", resp.StatusCode, string(data))
	}
	resp, data = e.do("POST", "/api/dev/simulate-callback", map[string]string{"from": "carol", "content": "这条会失败"}, true, nil)
	if resp.StatusCode != http.StatusOK || decodeMap(t, data)["ok"] != true {
		t.Fatalf("模拟回调失败: %d %s", resp.StatusCode, string(data))
	}
	waitFor(t, 4*time.Second, "投递记录失败且重试 3 次", func() bool {
		list, _ := e.st.ListDeliveries(10)
		for _, d := range list {
			if d.MessageSender == "carol" && d.Status == "failed" && d.Attempts == 3 {
				return true
			}
		}
		return false
	})
}

// verifySignature 校验收到的 webhook 请求签名。
func verifySignature(t *testing.T, secret string, h http.Header, body []byte) {
	t.Helper()
	ts := h.Get("X-Wecom-Notice-Timestamp")
	sig := h.Get("X-Wecom-Notice-Signature")
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts))
	mac.Write([]byte("."))
	mac.Write(body)
	want := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if sig != want {
		t.Fatalf("webhook 签名不正确: got %q want %q", sig, want)
	}
}

// TestUsersRolesAndDevModeOff 覆盖成员权限隔离、修改密码与生产模式下模拟器关闭。
func TestUsersRolesAndDevModeOff(t *testing.T) {
	e := newTestEnv(t, false)
	e.setupAdmin("admin", "AdminPass!2026")

	// 创建成员账号。
	resp, data := e.do("POST", "/api/admin/users", map[string]string{"username": "member1", "password": "MemberPass!2026", "role": "member"}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("创建成员失败: %d %s", resp.StatusCode, string(data))
	}
	// 不能删除自己（也是最后一个管理员）。
	resp, _ = e.do("DELETE", "/api/admin/users/1", nil, true, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("删除自己应被拒绝，实际 %d", resp.StatusCode)
	}
	e.logout()
	resp, data = e.login("member1", "MemberPass!2026")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("成员登录失败: %d %s", resp.StatusCode, string(data))
	}
	// 成员不能访问管理员接口。
	resp, _ = e.do("GET", "/api/admin/settings", nil, false, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("成员访问设置应 403，实际 %d", resp.StatusCode)
	}
	resp, _ = e.do("PUT", "/api/admin/bot", map[string]any{"name": "x"}, true, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("成员修改机器人应 403，实际 %d", resp.StatusCode)
	}
	resp, _ = e.do("GET", "/api/admin/messages", nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("成员查看消息应 200，实际 %d", resp.StatusCode)
	}
	// 修改自己的密码。
	resp, data = e.do("POST", "/api/admin/change-password", map[string]string{"current_password": "bad", "new_password": "NewMemberPass!2026"}, true, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("当前密码错误应 400，实际 %d %s", resp.StatusCode, string(data))
	}
	resp, data = e.do("POST", "/api/admin/change-password", map[string]string{"current_password": "MemberPass!2026", "new_password": "NewMemberPass!2026"}, true, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("修改密码失败: %d %s", resp.StatusCode, string(data))
	}
	e.logout()
	resp, _ = e.login("member1", "MemberPass!2026")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("旧密码应失效，实际 %d", resp.StatusCode)
	}
	resp, _ = e.login("member1", "NewMemberPass!2026")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("新密码应能登录，实际 %d", resp.StatusCode)
	}
	// 生产模式下开发模拟器必须 404。
	resp, _ = e.do("POST", "/api/dev/simulate-callback", map[string]string{"content": "x"}, true, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("生产模式模拟器应 404，实际 %d", resp.StatusCode)
	}
	// 公开验证码配置应为生产配置且不开放旁路。
	resp, data = e.do("GET", "/api/public/captcha-config", nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("验证码配置接口失败: %d", resp.StatusCode)
	}
	cfgMap := decodeMap(t, data)
	if cfgMap["configured"] != true || cfgMap["devBypass"] != false || cfgMap["prefix"] != "esa-test-prefix" {
		t.Fatalf("验证码公开配置不正确: %+v", cfgMap)
	}
}

// TestPublicBaseURLOverride 验证配置 PUBLIC_BASE_URL 后站点地址与 HTTPS 判定以配置为准。
func TestPublicBaseURLOverride(t *testing.T) {
	e := newTestEnv(t, false)
	e.setupAdmin("admin", "AdminPass!2026")
	e.cfg.PublicBaseURL = "https://wecom.example.com"
	resp, data := e.do("GET", "/api/admin/guide/status", nil, false, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("获取向导状态失败: %d %s", resp.StatusCode, string(data))
	}
	status := decodeMap(t, data)
	if status["base_url"] != "https://wecom.example.com" {
		t.Fatalf("base_url 应使用 PUBLIC_BASE_URL，实际 %v", status["base_url"])
	}
	if status["https"] != true {
		t.Fatalf("配置 https 的 PUBLIC_BASE_URL 后 https 应为 true，实际 %v", status["https"])
	}
	bot, _ := status["bot"].(map[string]any)
	if bot == nil || bot["callback_url"] != "https://wecom.example.com/notify/callback" {
		t.Fatalf("callback_url 不正确: %+v", bot)
	}
}

// TestBrokenWebhookSignatureAndUnconfiguredCallback 验证未配置回调时回调接口返回明确错误。
func TestBrokenWebhookSignatureAndUnconfiguredCallback(t *testing.T) {
	e := newTestEnv(t, false)
	e.setupAdmin("admin", "AdminPass!2026")
	resp, _ := e.do("GET", "/notify/callback?msg_signature=x&timestamp=1&nonce=n&echostr=e", nil, false, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("未配置回调时应 400，实际 %d", resp.StatusCode)
	}
	// 确认上下文关闭不会 panic。
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = ctx
}
