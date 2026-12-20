/* 消息中转站 · 通知接入核心（无 DOM；浏览器与 Node 测试共用同一份）。
 * 负责请求构造、输入校验、发送结果与投递证据判定；界面不自行拼接另一套协议。 */
(function (root, factory) {
  var api = factory();
  if (typeof module === 'object' && module.exports) module.exports = api;
  if (root) root.WCIntegrationCore = api;
})(typeof window !== 'undefined' ? window : (typeof globalThis !== 'undefined' ? globalThis : null), function () {
  'use strict';

  var MAX_TEXT_BYTES = 2048;

  function utf8Length(text) {
    return new TextEncoder().encode(String(text || '')).length;
  }

  function validateMessage(text) {
    var value = String(text === undefined || text === null ? '' : text).trim();
    if (!value) return { ok: false, message: '请填写要通知的内容。', value: value };
    var bytes = utf8Length(value);
    if (bytes > MAX_TEXT_BYTES) return { ok: false, message: '内容太长：当前 ' + bytes + ' 字节，最多 ' + MAX_TEXT_BYTES + ' 字节。请精简后再试。', value: value, bytes: bytes };
    return { ok: true, value: value, bytes: bytes };
  }

  function validateKeyName(name) {
    var value = String(name === undefined || name === null ? '' : name).trim();
    if (!value) return { ok: false, message: '请给这条密钥起个名字，方便以后辨认。', value: value };
    if (Array.from(value).length > 40) return { ok: false, message: '名称最多 40 个字符，请缩短一点。', value: value };
    return { ok: true, value: value };
  }

  function buildPushPayload(sendkey, message) {
    return { sendkey: String(sendkey), msg: String(message), msg_type: 'text' };
  }

  function buildPushConfig(pushUrl, sendkey, message) {
    var payload = buildPushPayload(sendkey, message);
    var body = JSON.stringify(payload, null, 2);
    return {
      method: 'POST',
      url: String(pushUrl),
      headers: { 'Content-Type': 'application/json' },
      payload: payload,
      body: body,
      text: 'POST ' + String(pushUrl) + '\nContent-Type: application/json\n\n' + body
    };
  }

  function sameOriginPath(url, origin) {
    var u = new URL(String(url), origin || 'http://localhost');
    if (u.protocol !== 'http:' && u.protocol !== 'https:') throw new Error('仅支持 HTTP(S) 推送地址');
    return u.pathname + u.search;
  }

  function buildSendRequest(pushUrl, sendkey, message) {
    return {
      path: sameOriginPath(pushUrl),
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(buildPushPayload(sendkey, message))
    };
  }

  function rawMessage(data, status) {
    try {
      if (data && typeof data === 'object' && data.message === undefined && typeof data.errmsg === 'string') data.message = data.errmsg;
      var text = typeof data === 'string' ? data : JSON.stringify(data || {});
      return text.length > 240 ? text.slice(0, 240) + '…' : text;
    } catch (e) { return 'HTTP ' + status; }
  }

  function classifySendResult(httpStatus, data) {
    var status = Number(httpStatus) || 0;
    data = data && typeof data === 'object' ? data : {};
    var code = Number(data.errcode);
    var raw = rawMessage(data, status);
    if (status >= 200 && status < 300 && code === 0) {
      return { stage: 'accepted', ok: true, messageId: data.message_id === undefined ? null : data.message_id, bot: data.bot || '', raw: raw };
    }
    var detail = data.errmsg ? String(data.errmsg) : raw;
    if (code === 40001 || status === 401) {
      return { stage: 'invalid_key', ok: false, title: '通知密钥没有通过验证', message: '密钥可能填错、已撤销，或没有完整复制。回到上一步重新保存或重新创建专用密钥。', raw: raw, retryable: false };
    }
    if (status === 429 || code === 42901) {
      return { stage: 'rate_limited', ok: false, title: '发送太频繁，暂时被限流', message: '请等一分钟左右再点重新发送，不要连续点击。', raw: raw, retryable: true };
    }
    if (code === 40003 || status === 404) {
      return { stage: 'route_or_recipient', ok: false, title: '这个推送地址没有可用应用', message: '请确认选对了应用、地址没有少字符，且应用没有被停用。若刚从旧版本升级，请刷新后重试。', raw: raw, retryable: true };
    }
    if (code === 40002 || status === 400 || code === 40004) {
      var friendly = /过长|too long/i.test(detail) ? '通知内容超过企业微信的长度限制，请回到上一步精简文字。' : '请求内容没有被接受。请确认内容不是空的，并使用本页提供的完整请求格式。';
      return { stage: 'invalid_content', ok: false, title: '企业微信没有接受这条内容', message: friendly, raw: raw, retryable: false };
    }
    if (code === 50001 || status >= 500) {
      return { stage: 'upstream_unavailable', ok: false, title: '企业微信暂时没有响应', message: '消息中转站还在运行，但这次没有拿到企业微信的成功回执。请稍后重新发送；若持续失败，再到机器人配置检查企业微信凭据。', raw: raw, retryable: true };
    }
    return { stage: 'unknown', ok: false, title: '这次发送没有成功', message: '请重试一次。仍然失败时，展开下方的接口返回内容，并到消息记录查看这条尝试。', raw: raw, retryable: true };
  }

  function classifySourceMessage(message) {
    if (!message) return { kind: 'waiting' };
    if (message.status === 'sent') return { kind: 'server_received', sent: true, message: message };
    if (message.status === 'failed') return { kind: 'server_received', sent: false, message: message };
    return { kind: 'server_received', sent: false, pending: true, message: message };
  }

  function maxMessageId(messages) {
    var max = 0;
    (messages || []).forEach(function (m) { var n = Number(m && m.id) || 0; if (n > max) max = n; });
    return max;
  }

  function newestExternalMessage(messages, botId, baselineId) {
    var found = null;
    (messages || []).forEach(function (m) {
      if (!m) return;
      if (Number(m.bot_id) !== Number(botId)) return;
      if (m.direction !== 'out') return;
      if (m.source !== 'api') return;
      if ((Number(m.id) || 0) <= Number(baselineId || 0)) return;
      if (!found || Number(m.id) > Number(found.id)) found = m;
    });
    return found;
  }

  function validateWebhookURL(value) {
    var raw = String(value || '').trim();
    if (!raw) return { ok: false, message: '请填写你的服务器接收地址。' };
    var u;
    try { u = new URL(raw); } catch (e) { return { ok: false, message: '地址格式不对，应类似 https://example.com/wecom/notify。', value: raw }; }
    if (u.protocol !== 'https:' && u.protocol !== 'http:') return { ok: false, message: '地址必须以 https:// 或 http:// 开头。', value: raw };
    if (!u.hostname) return { ok: false, message: '地址里缺少域名。', value: raw };
    return { ok: true, value: raw, https: u.protocol === 'https:', local: /^(localhost|127\.0\.0\.1|\[::1\])$/.test(u.hostname) };
  }

  function classifyWebhookTest(httpStatus, data) {
    data = data && typeof data === 'object' ? data : {};
    if (data.ok === true && Number(data.status_code) >= 200 && Number(data.status_code) < 300) {
      return { kind: 'delivered', title: '你的服务器已收到测试事件', message: '服务端已发出签名请求，你的地址返回了 HTTP ' + Number(data.status_code) + '。', statusCode: Number(data.status_code), raw: rawMessage(data, httpStatus) };
    }
    var status = Number(data.status_code) || 0;
    var error = data.error ? String(data.error) : '';
    var detail = data.message ? String(data.message) : error;
    if (status >= 400) return { kind: 'rejected', title: '你的服务器返回了 HTTP ' + status, message: '请求已经到达地址，但对方返回了非 2xx。请检查接口是否按 POST 接收，并返回 200、202 或 204。', raw: rawMessage(data, httpStatus) };
    return { kind: 'unreachable', title: '服务端没有收到你的确认响应', message: '没有拿到 2xx 响应。请检查地址是否能从公网访问、证书是否有效、服务是否正在运行。有错误详情时可展开下方返回内容。', raw: rawMessage(data, httpStatus) };
  }

  function extractPullCursor(data) {
    data = data && typeof data === 'object' ? data : {};
    return {
      messages: Array.isArray(data.messages) ? data.messages : [],
      nextAfterId: Number(data.next_after_id) || 0,
      hasMore: data.has_more === true
    };
  }

  return {
    MAX_TEXT_BYTES: MAX_TEXT_BYTES,
    utf8Length: utf8Length, validateMessage: validateMessage, validateKeyName: validateKeyName,
    buildPushPayload: buildPushPayload, buildPushConfig: buildPushConfig, sameOriginPath: sameOriginPath,
    buildSendRequest: buildSendRequest, classifySendResult: classifySendResult,
    classifySourceMessage: classifySourceMessage, maxMessageId: maxMessageId, newestExternalMessage: newestExternalMessage,
    validateWebhookURL: validateWebhookURL, classifyWebhookTest: classifyWebhookTest, extractPullCursor: extractPullCursor
  };
});
; (function () {
  'use strict';
  var root = typeof window !== 'undefined' ? window : null;
  if (!root || !root.WCIntegrationCore || !root.document) return;
  var C = root.WCIntegrationCore;
  var doc = root.document;
  var DEFAULT_MESSAGE = '这是一条来自消息中转站的测试通知';
  var PUSH_LABELS = ['选应用', '创建通知密钥', '填写内容', '复制配置', '平台自测', '测试你的程序'];
  var RECV_LABELS = ['填接收地址', '保存密钥', '启动并验证服务', '微信真实测试'];

  function newPush() {
    return { step: 1, name: '', nameTouched: false, secret: null, keyId: null, keySaved: false,
      message: DEFAULT_MESSAGE, selfResult: null, selfNotReceived: false, sending: false,
      sourceLoading: false, sourceChecking: false, sourceBaseline: null, sourceError: '',
      sourceChecked: false, sourceEvidence: null, sourceNotReceived: false, done: false };
  }

  function newRecv(botId) {
    return { botId: botId || null, method: null,
      webhook: { step: 1, loading: true, loadError: '', existing: null, replace: false, url: '', error: '', busy: false,
        secret: null, saved: false, testing: false, testResult: null, enabled: false,
        baselineLoading: false, baselineError: '', baseline: null, checking: false, checked: false,
        evidence: null, delivery: null, checkError: '', notReceived: false, pullResult: null },
      pull: { name: '', days: 90, secret: null, tokenId: null, saved: false, busy: false, error: '', result: null } };
  }

  function mount(view, ctx) {
    var esc = ctx.esc;
    var s = { bots: [], booted: false, bootError: '', botId: null, intent: null, screen: 'intent', push: newPush(), recv: newRecv(null) };
    var alive = true;
    var renderSeq = 0;
    try {
      var params = new URLSearchParams(root.location.search || '');
      var wanted = Number(params.get('bot') || 0);
      if (wanted) s.botId = wanted;
    } catch (ignore) {}
    if (ctx.registerCleanup) ctx.registerCleanup(function () { alive = false; });

    function q(selector) { return view.querySelector(selector); }
    function all(selector) { return Array.prototype.slice.call(view.querySelectorAll(selector)); }
    function botById(id) { for (var i = 0; i < s.bots.length; i++) if (Number(s.bots[i].id) === Number(id)) return s.bots[i]; return null; }
    function botRoute(b) { return (b && (b.route || b.route_suffix || b.route_path || '')) || ''; }
    function botName(b) { return b ? String(b.name || ('应用 ' + b.id)) : ''; }
    function botConfigLabel(b) { return b ? '「' + botName(b) + '」（/' + botRoute(b) + '）' : ''; }
    function activeBots() { return s.bots.filter(function (b) { return b.enabled !== false; }); }
    function defaultBotId() {
      if (s.botId && botById(s.botId)) return s.botId;
      var list = activeBots(); return list.length === 1 ? list[0].id : null;
    }
    function currentPushBot() { return botById(s.botId); }
    function currentRecvBot() { return botById(s.recv.botId); }
    function newline() { return String.fromCharCode(10); }
    function setBusy(btn, label) {
      if (!btn) return function () {};
      var old = btn.innerHTML; btn.disabled = true; btn.textContent = label;
      return function () { if (btn.isConnected) { btn.disabled = false; btn.innerHTML = old; } };
    }
    function copyText(text) {
      if (navigator.clipboard && root.isSecureContext) return navigator.clipboard.writeText(text).then(function () { return true; }, function () { return legacyCopy(text); });
      return Promise.resolve(legacyCopy(text));
    }
    function legacyCopy(text) {
      var ta = doc.createElement('textarea'); ta.value = text; ta.setAttribute('readonly', ''); ta.style.position = 'fixed'; ta.style.opacity = '0';
      (view || doc.body).appendChild(ta); ta.select();
      var ok = false; try { ok = doc.execCommand('copy'); } catch (ignore) {}
      ta.remove(); return ok;
    }
    function bindCopy(scope) {
      Array.prototype.slice.call(scope.querySelectorAll('[data-int-copy]')).forEach(function (btn) {
        btn.addEventListener('click', function () {
          var value = btn.getAttribute('data-int-copy') || '';
          var idle = btn.getAttribute('data-idle-label') || btn.textContent;
          copyText(value).then(function (ok) {
            if (!alive) return;
            if (!ok) { ctx.toast('浏览器没有允许复制，请选中内容手动复制。', 'err'); return; }
            btn.textContent = '已复制'; btn.classList.add('is-copied');
            ctx.toast('已复制到剪贴板', 'ok');
            root.setTimeout(function () { if (btn.isConnected) { btn.textContent = idle; btn.classList.remove('is-copied'); } }, 1800);
          });
        });
      });
    }
    function pageHead(title, sub, helpId) {
      return '<div class="int-page-head"><div><h1 id="int-title" tabindex="-1">' + esc(title) + '</h1>' + (sub ? '<p class="int-lead">' + esc(sub) + '</p>' : '') + '</div>' +
        '<div class="page-actions"><button type="button" class="btn btn-quiet btn-sm" id="int-open-manager">已有配置管理</button></div></div>';
    }
    function progress(labels, current) {
      var html = '<ol class="int-progress" aria-label="配置进度">';
      for (var i = 0; i < labels.length; i++) {
        var n = i + 1, cls = n === current ? ' is-current' : (n < current ? ' is-done' : '');
        html += '<li class="int-progress-step' + cls + '"' + (n === current ? ' aria-current="step"' : '') + '><span><span class="int-progress-num">' + (n < current ? '✓' : String(n)) + '</span><span class="int-progress-label">' + esc(labels[i]) + '</span></span></li>';
      }
      return html + '</ol>';
    }
    function details(summary, body) {
      return '<details class="int-details"><summary>' + esc(summary) + '</summary><div class="int-details-body">' + body + '</div></details>';
    }
    function rawDetails(raw) {
      var text = raw == null ? '' : (typeof raw === 'string' ? raw : JSON.stringify(raw, null, 2));
      if (!text) return '';
      return details('技术详情（排查用）', '<pre class="int-raw">' + esc(text) + '</pre>');
    }

    function render(focus) {
      renderSeq++;
      if (!alive) return;
      var html = '<section class="int-page" aria-label="通知接入">';
      if (!s.booted) html += '<div class="int-empty" role="status"><span class="spinner" aria-hidden="true"></span><p>正在准备配置向导…</p></div>';
      else if (s.bootError) html += pageHead('通知接入', '') + '<div class="int-result is-danger" role="alert"><strong>暂时无法读取应用列表</strong><p>' + esc(s.bootError) + '</p></div><button type="button" class="btn btn-primary" id="int-reload">重新读取</button>';
      else if (s.screen === 'intent') html += renderIntent();
      else if (s.screen === 'push') html += renderPush();
      else if (s.screen === 'push-done') html += renderPushDone();
      else if (s.screen === 'receive-home') html += renderReceiveHome();
      else if (s.screen === 'recv-webhook') html += renderWebhook();
      else if (s.screen === 'recv-pull') html += renderPull();
      else if (s.screen === 'recv-done') html += renderRecvDone();
      html += '</section>';
      view.innerHTML = html;
      Array.prototype.slice.call(view.querySelectorAll('#int-open-manager')).forEach(function (mb) { mb.addEventListener('click', openManager); });
      var rb = q('#int-reload'); if (rb) rb.addEventListener('click', boot);
      if (s.booted && !s.bootError) bindScreen();
      bindCopy(view);
      if (focus) { var title = q('#int-title'); if (title) title.focus({ preventScroll: true }); root.scrollTo(0, 0); }
    }

    async function boot() {
      s.booted = false; s.bootError = ''; render(false);
      try {
        var data = await ctx.api('/api/admin/bots');
        if (!alive) return;
        s.bots = (data && data.bots) || [];
        if (s.botId && !botById(s.botId)) s.botId = null;
        if (!s.botId) s.botId = defaultBotId();
        s.booted = true;
        syncPushName();
      } catch (e) { if (!alive) return; s.booted = true; s.bootError = (e && e.message) || '读取失败，请检查网络后重试。'; }
      render(true);
    }
    function syncPushName() {
      if (s.push.nameTouched || s.push.secret) return;
      var b = currentPushBot(); s.push.name = b ? botName(b) + ' 通知' : '';
    }

    function renderIntent() {
      return pageHead('通知接入', '选一个目标，接下来一次只做一步。') +
        '<div class="int-choice-grid" role="group" aria-label="你想配置什么">' +
        '<button type="button" class="int-choice" id="int-intent-send"><span class="int-choice-num">01</span><strong>只发通知</strong><span>把我的程序、脚本或旧平台的通知发到微信。不需要接收回复。</span><em>开始配置发送 →</em></button>' +
        '<button type="button" class="int-choice" id="int-intent-receive"><span class="int-choice-num">02</span><strong>只接收回复</strong><span>把微信里的回复交给我的服务器或程序。只想查看回复，可去消息记录。</span><em>查看接收方式 →</em></button>' +
        '<button type="button" class="int-choice" id="int-intent-both"><span class="int-choice-num">03</span><strong>收发都要</strong><span>先配通发送，再单独配置接收。两件事分别测试，不混在一起。</span><em>从发送开始 →</em></button></div>';
    }
    function chooseIntent(kind) {
      s.intent = kind;
      if (kind === 'receive') {
        if (!s.recv.botId) s.recv.botId = defaultBotId();
        s.recv.method = null; s.screen = 'receive-home';
      } else {
        if (!s.botId) s.botId = defaultBotId();
        syncPushName(); s.screen = 'push';
      }
      render(true);
    }

    function renderPush() {
      var p = s.push, bot = currentPushBot();
      var h = pageHead('发送通知', '这一步只做一件事；完成后点“下一步”。') + progress(PUSH_LABELS, p.step);
      if (p.step === 1) {
        h += '<section class="card int-focus" aria-labelledby="int-step-title"><div class="int-eyebrow">第 1 步，共 6 步</div><h2 id="int-step-title" tabindex="-1">选择要发到哪个应用</h2><p class="int-desc">这里列的是消息中转站里的配置名称，不一定等于手机微信显示的会话名。请选择你平时能收到通知的应用配置。</p>';
        h += '<label class="field int-field" for="int-bot-select"><span>接收通知的应用配置</span><select class="input" id="int-bot-select" autocomplete="off"><option value="">请选择一个应用配置</option>' + activeBots().map(function (b) { return '<option value="' + esc(b.id) + '"' + (Number(b.id) === Number(s.botId) ? ' selected' : '') + '>配置：' + esc(botName(b)) + ' · /' + esc(botRoute(b)) + '</option>'; }).join('') + '</select></label>';
        if (!activeBots().length) h += '<div class="int-result is-warn"><p>还没有可用的企业微信应用，请先让管理员在「机器人」里完成配置。</p></div>';
        else if (bot) h += '<p class="int-muted int-small">已选配置：' + esc(botConfigLabel(bot)) + '</p>';
        h += '<div class="int-actions"><span class="int-spacer"></span><button type="button" class="btn btn-primary btn-lg" id="int-next-1"' + (bot ? '' : ' disabled') + '>下一步：创建通知密钥</button></div></section>';
        return h;
      }
      if (!bot) { s.push.step = 1; return renderPush(); }
      if (p.step === 2) {
        if (!p.secret) {
          h += '<section class="card int-focus" aria-labelledby="int-step-title"><div class="int-eyebrow">第 2 步，共 6 步</div><h2 id="int-step-title" tabindex="-1">为这次通知创建一条专用密钥</h2><p class="int-desc">它只绑定第 1 步选中的配置' + esc(botConfigLabel(bot)) + '，只能通过它发送通知，以后可以单独撤销，不影响其它程序。</p>';
          h += '<label class="field int-field" for="int-key-name"><span>给使用这条密钥的程序起个名字</span><input class="input" id="int-key-name" type="text" maxlength="40" autocomplete="off" spellcheck="false" placeholder="例如：NAS 备份提醒" value="' + esc(p.name) + '" aria-describedby="int-key-name-help"><small id="int-key-name-help" class="hint">用来源或用途命名，以后方便辨认。</small></label><div id="int-key-status" role="status" aria-live="polite"></div>';
          h += '<div class="int-actions"><button type="button" class="btn btn-quiet" id="int-back-1">返回上一步</button><span class="int-spacer"></span><button type="button" class="btn btn-primary btn-lg" id="int-create-key">创建通知密钥</button></div></section>';
        } else {
          var secretText = String(p.secret);
          h += '<section class="card int-focus" aria-labelledby="int-step-title"><div class="int-eyebrow">第 2 步，共 6 步 · 已创建</div><h2 id="int-step-title" tabindex="-1">保存这条通知密钥</h2><div class="int-result is-warn"><strong>只显示这一次</strong><p>离开或刷新页面后无法再次查看。请现在复制下来，保存到你要接入的程序或旧平台配置里；不要发到群里。</p></div>';
          h += '<div class="int-secret-label">通知密钥（专用）</div><div class="int-secret-row"><code class="int-secret" id="int-new-secret" tabindex="0">' + esc(secretText) + '</code><button type="button" class="btn btn-soft" data-int-copy="' + esc(secretText) + '" data-idle-label="复制密钥">复制密钥</button></div>';
          h += '<label class="int-check"><input type="checkbox" id="int-key-saved"' + (p.keySaved ? ' checked' : '') + '><span>我已保存好这条密钥</span></label>';
          if (!p.keySaved) h += '<p class="int-muted int-small" id="int-save-hint">勾选后即可进入下一步。</p>';
          h += '<div class="int-actions"><span class="int-spacer"></span><button type="button" class="btn btn-primary btn-lg" id="int-next-2"' + (p.keySaved ? '' : ' disabled') + '>下一步：填写通知内容</button></div></section>';
        }
        return h;
      }
      if (p.step === 3) {
        var len = C.utf8Length(p.message || '');
        h += '<section class="card int-focus" aria-labelledby="int-step-title"><div class="int-eyebrow">第 3 步，共 6 步</div><h2 id="int-step-title" tabindex="-1">填写要通知的内容</h2><p class="int-desc">先用一段固定文字测试。消息中转站会原样发送，不会替换 {{变量}}；动态内容等你配通后再接入。</p>';
        h += '<label class="field int-field" for="int-message"><span>通知文字</span><textarea class="input int-textarea" id="int-message" rows="4" spellcheck="false" aria-describedby="int-byte-count">' + esc(p.message) + '</textarea><small class="hint int-byte-count" id="int-byte-count">' + len + ' / ' + C.MAX_TEXT_BYTES + ' 字节</small></label><div id="int-message-status" role="status" aria-live="polite"></div>';
        h += '<div class="int-actions"><button type="button" class="btn btn-quiet" id="int-back-2">返回上一步</button><span class="int-spacer"></span><button type="button" class="btn btn-primary btn-lg" id="int-next-3">下一步：生成推送配置</button></div></section>';
        return h;
      }
      var cfg = C.buildPushConfig(bot.send_url, p.secret || '', p.message);
      if (p.step === 4) {
        h += '<section class="card int-focus" aria-labelledby="int-step-title"><div class="int-eyebrow">第 4 步，共 6 步</div><h2 id="int-step-title" tabindex="-1">复制配置，填到你的程序或旧平台</h2><p class="int-desc">使用第 1 步选中的配置' + esc(botConfigLabel(bot)) + '。下面的地址、请求头和请求体已经填好这次的通知密钥，可以直接粘贴使用。</p>';
        h += '<pre class="int-config-code" id="int-config-code" tabindex="0" aria-label="完整推送配置">' + esc(cfg.text) + '</pre>';
        h += '<div class="int-actions int-actions-wrap"><button type="button" class="btn btn-quiet" id="int-back-3">返回上一步</button><span class="int-spacer"></span><button type="button" class="btn btn-soft" data-int-copy="' + esc(cfg.text) + '" data-idle-label="复制完整配置" id="int-copy-config">复制完整配置</button><button type="button" class="btn btn-primary btn-lg" id="int-next-4">下一步：平台先发一条测试</button></div></section>';
        return h;
      }
      if (p.step === 5) {
        h += '<section class="card int-focus" aria-labelledby="int-step-title"><div class="int-eyebrow">第 5 步，共 6 步</div><h2 id="int-step-title" tabindex="-1">先测试平台能否发到你的微信</h2><p class="int-desc">消息中转站会通过第 1 步选中的配置' + esc(botConfigLabel(bot)) + '，向微信真实发送一条测试通知。手机上显示的应用名可能和这里的配置名不同。</p>';
        var r = p.selfResult;
        if (!r) {
          h += '<div class="int-actions"><button type="button" class="btn btn-quiet" id="int-back-4">返回上一步</button><span class="int-spacer"></span><button type="button" class="btn btn-primary btn-lg" id="int-send-test"' + (p.sending ? ' disabled' : '') + '>' + (p.sending ? '正在发送，请稍候…' : '发送测试通知') + '</button></div>';
        } else if (r.ok) {
          h += '<div class="int-result is-success" role="status"><strong>' + esc(r.title || '平台已受理测试通知') + '</strong><p>消息编号 #' + esc(r.messageId == null ? '—' : r.messageId) + '。消息中转站已交给企业微信，请以手机实际收到为准。</p></div>';
          h += '<p class="int-question">现在看手机微信，找到你平时收到该应用通知的会话（不一定是「' + esc(botName(bot)) + '」），收到这条通知了吗？</p>';
          if (p.selfNotReceived) h += '<div class="int-result is-warn" role="alert"><strong>还没收到时，按顺序检查</strong><ol class="int-checklist"><li>确认第 1 步选择了正确的应用配置。手机微信里显示的是企业微信应用名，不一定等于配置名「' + esc(botName(bot)) + '」；你平时能收到通知的才是正确应用。</li><li>你的微信账号是否在这个企业微信应用的可见范围内。</li><li>企业微信后台是否允许成员在微信插件中接收应用消息。</li><li>在微信里搜索应用或企业名称，看看通知是否被折叠。</li></ol><p>检查完可重新发送；仍收不到，请把消息编号发给管理员。</p></div>';
          h += rawDetails(r.raw);
          h += '<div class="int-actions int-actions-wrap">' + (p.selfNotReceived ? '<button type="button" class="btn btn-soft" id="int-send-test"' + (p.sending ? ' disabled' : '') + '>' + (p.sending ? '正在发送…' : '重新发送测试通知') + '</button><span class="int-spacer"></span>' : '<button type="button" class="btn btn-ghost" id="int-self-missed">还没收到</button><span class="int-spacer"></span>') + '<button type="button" class="btn btn-primary btn-lg" id="int-self-received">已收到，下一步</button></div>';
        } else {
          h += '<div class="int-result ' + (r.stage === 'invalid_content' || r.stage === 'invalid_key' ? 'is-danger' : 'is-warn') + '" role="alert"><strong>' + esc(r.title || '测试通知没有发出') + '</strong><p>' + esc(r.message || '请按提示处理后再试。') + '</p></div>' + rawDetails(r.raw);
          h += '<div class="int-actions int-actions-wrap"><button type="button" class="btn btn-quiet" id="int-back-4">返回检查配置</button><span class="int-spacer"></span>' + (r.stage === 'invalid_key' ? '<button type="button" class="btn btn-soft" id="int-replace-key">撤销并重新创建密钥</button>' : '') + (r.retryable ? '<button type="button" class="btn btn-primary btn-lg" id="int-send-test"' + (p.sending ? ' disabled' : '') + '>' + (p.sending ? '正在发送…' : '重试发送测试') + '</button>' : '') + '</div>';
          if (r.stage === 'invalid_content') h += '<p class="int-muted int-small"><button type="button" class="int-linkbtn" id="int-edit-message">返回修改通知文字</button></p>';
        }
        h += '</section>'; return h;
      }
      if (p.step === 6) {
        h += '<section class="card int-focus" aria-labelledby="int-step-title"><div class="int-eyebrow">第 6 步，共 6 步</div><h2 id="int-step-title" tabindex="-1">再测试你自己的程序能否发出通知</h2><p class="int-desc">平台刚才发出的测试已收到。现在请用你实际要接入的程序或旧平台，按第 4 步的配置真实发送一条；发完回来检查服务端。</p>';
        var btns = '';
        if (p.sourceLoading) h += '<div class="int-inline-status" role="status"><span class="spinner" aria-hidden="true"></span>正在准备服务端检查…</div>';
        else if (p.sourceError) h += '<div class="int-result is-danger" role="alert"><strong>暂时无法完成服务端检查</strong><p>' + esc(p.sourceError) + '</p></div>';
        var ev = p.sourceEvidence;
        if (ev) {
          var kind = C.classifySourceMessage(ev);
          if (kind.sent) {
            h += '<div class="int-result is-success" role="status"><strong>服务端已收到你的程序发来的测试请求</strong><p>消息编号 #' + esc(ev.id) + ' · ' + esc(ctx.fmtTime(ev.created_at)) + '<br>请求内容：' + esc(String(ev.content || '').slice(0, 120)) + (String(ev.content || '').length > 120 ? '…' : '') + '</p></div>';
            h += '<p class="int-question">手机微信也收到了这条由你自己程序发出的通知吗？</p>';
            if (p.sourceNotReceived) h += '<div class="int-result is-warn" role="alert"><strong>服务端已收到，但手机没看到时</strong><ol class="int-checklist"><li>打开你刚才实际收到测试通知的那个个人微信会话，下拉查看最新消息，确认文字与上面请求内容一致。</li><li>如果消息编号与刚才不同，说明请求到了但内容可能不是这条测试，请检查程序里填的 msg。</li><li>确认程序使用的是第 4 步的推送地址和专用密钥，而不是其它应用的配置。</li><li>修改程序后重新发一条，再回来检查；仍异常请把消息编号交给管理员。</li></ol></div>';
            btns = '<button type="button" class="btn btn-ghost" id="int-source-missed">还没收到</button><span class="int-spacer"></span><button type="button" class="btn btn-primary btn-lg" id="int-source-received">已收到，配置完成</button>';
          } else if (kind.pending) {
            h += '<div class="int-result is-info" role="status"><strong>服务端已收到请求，正在处理</strong><p>消息编号 #' + esc(ev.id) + '，请稍等片刻再检查一次。</p></div>';
            btns = '<button type="button" class="btn btn-primary btn-lg" id="int-source-check">再检查一次</button>';
          } else {
            h += '<div class="int-result is-danger" role="alert"><strong>服务端收到请求了，但企业微信没有发出这条通知</strong><p>消息编号 #' + esc(ev.id) + '。' + (ev.error ? '原因：' + esc(ev.error) : '请检查该应用的配置后重新发送。') + '</p></div>';
            h += '<div class="int-actions"><button type="button" class="btn btn-ghost" id="int-open-manager">检查应用配置</button><span class="int-spacer"></span><button type="button" class="btn btn-primary" id="int-source-check">重新检查</button></div>';
          }
        } else if (!p.sourceLoading) {
          if (p.sourceChecked && !p.sourceError) h += '<div class="int-result is-warn" role="status"><strong>还没有收到你程序的测试请求</strong><p>请确认程序已经实际发出，并检查下面几项，再回来检查。</p><ul class="int-checklist"><li>推送地址是第 1 步所选应用的地址，不是其它应用的。</li><li>请求头包含 Content-Type: application/json，请求体包含 sendkey、msg、msg_type。</li><li>通知密钥是这次创建的那一条，并且没有多余空格。</li><li>程序实际发出的文字应与你要测试的内容一致；可在「消息记录」查看是否新增了发出记录。</li></ul></div>';
          if (!p.sourceError) {
            btns = '<button type="button" class="btn btn-soft" data-int-copy="' + esc(cfg.text) + '" data-idle-label="再次复制完整配置">再次复制完整配置</button><span class="int-spacer"></span><button type="button" class="btn btn-primary btn-lg" id="int-source-check"' + (p.sourceBaseline == null || p.sourceChecking ? ' disabled' : '') + '>' + (p.sourceChecking ? '正在检查服务端…' : (p.sourceChecked ? '我已发送，再检查一次' : '检查服务端是否收到')) + '</button>';
          }
        }
        if (p.sourceError && !p.sourceLoading) btns += '<button type="button" class="btn btn-primary" id="int-source-retry-prepare">重试准备检查</button>';
        h += '<div class="int-actions int-actions-wrap">'+btns+'</div>';
        if (p.sourceBaseline != null && !p.sourceError) h += '<p class="int-muted int-small">本次只检查进入服务端的新测试请求，不会用平台自测的消息冒充你的程序。</p>';
        h += '</section>'; return h;
      }
      return h;
    }

    async function sendSelfTest() {
      var p = s.push, bot = currentPushBot();
      if (p.sending || !bot || !p.secret) return;
      p.sending = true; p.selfNotReceived = false; render(false);
      var req = C.buildSendRequest(bot.send_url, p.secret, p.message), result;
      var ctrl = new AbortController(); var timer = root.setTimeout(function () { ctrl.abort(); }, 32000);
      try {
        var res = await fetch(req.path, { method: req.method, headers: req.headers, body: req.body, credentials: 'omit', cache: 'no-store', signal: ctrl.signal });
        var text = await res.text(), data;
        try { data = JSON.parse(text); } catch (ignore) { data = { raw_text: text.slice(0, 500) }; }
        result = C.classifySendResult(res.status, data); result.httpStatus = res.status;
      } catch (e) {
        result = { ok: false, stage: 'network', retryable: true, title: '暂时无法连接消息中转站', message: e && e.name === 'AbortError' ? '请求等待超时。请检查网络后再试。' : '网络请求没有完成。请检查网络或稍后重试。', raw: String((e && e.message) || e) };
      } finally { root.clearTimeout(timer); }
      if (!alive) return;
      p.sending = false; p.selfResult = result; render(true);
    }
    async function revokeCurrentKey() {
      var p = s.push; if (!p.keyId) return;
      if (!await ctx.confirmDialog({ title: '撤销并重新创建通知密钥？', message: '撤销后这条密钥立即失效，不能恢复；之后会回到创建密钥这一步。', confirmText: '撤销密钥', danger: true })) return;
      try {
        await ctx.api('/api/admin/sendkeys/' + p.keyId, { method: 'DELETE' });
        p.keyId = null; p.secret = null; p.keySaved = false; p.selfResult = null; p.selfNotReceived = false; p.step = 2; p.sourceChecked = false; p.sourceEvidence = null;
        ctx.toast('旧密钥已撤销，请重新创建', 'ok'); render(true);
      } catch (e) { ctx.toast((e && e.message) || '撤销失败，请稍后重试', 'err'); }
    }
    async function enterSource() {
      var p = s.push;
      p.step = 6; p.sourceBaseline = null; p.sourceError = ''; p.sourceChecked = false; p.sourceEvidence = null;
      p.sourceNotReceived = false; p.sourceLoading = true; render(true);
      try {
        var data = await ctx.api('/api/admin/messages?direction=out&bot_id=' + encodeURIComponent(s.botId) + '&page=1&size=20');
        if (!alive) return;
        p.sourceBaseline = C.maxMessageId(data && data.messages);
      } catch (e) { if (!alive) return; p.sourceError = (e && e.message) || '请稍后重试。'; }
      p.sourceLoading = false; if (s.screen === 'push' && p.step === 6) render(false);
    }
    async function checkSource() {
      var p = s.push; if (p.sourceChecking || p.sourceBaseline == null || p.sourceLoading) return;
      p.sourceChecking = true; p.sourceError = ''; render(false);
      try {
        var data = await ctx.api('/api/admin/messages?direction=out&bot_id=' + encodeURIComponent(s.botId) + '&page=1&size=20');
        if (!alive) return;
        var oldId = p.sourceEvidence && p.sourceEvidence.id;
        p.sourceEvidence = C.newestExternalMessage(data && data.messages, s.botId, p.sourceBaseline);
        p.sourceChecked = true;
        if (p.sourceEvidence && p.sourceEvidence.id !== oldId) p.sourceNotReceived = false;
      } catch (e) { if (!alive) return; p.sourceError = (e && e.message) || '请检查网络后再试。'; p.sourceChecked = false; }
      p.sourceChecking = false; if (s.screen === 'push' && p.step === 6) render(false);
    }
    function renderPushDone() {
      var p = s.push, bot = currentPushBot();
      var h = pageHead('通知发送已确认收到', '最后一步，以你和手机实际收到为准。');
      h += '<section class="card int-done"><div class="int-done-mark" aria-hidden="true">✓</div><h2 id="int-done-title" tabindex="-1">发送通知已经配通</h2><p class="int-lead">发往第 1 步所选配置' + esc(botConfigLabel(bot)) + '的通知已通过两次真实验证。</p><ul class="int-done-list"><li><span>平台自测</span><strong>你已在微信确认收到</strong></li><li><span>你的程序测试</span><strong>服务端收到请求，微信确认收到</strong></li></ul>';
      if (p.secret) h += '<div class="int-actions int-actions-wrap"><button type="button" class="btn btn-soft" data-int-copy="' + esc(C.buildPushConfig(bot.send_url, p.secret, p.message).text) + '" data-idle-label="复制已通过验证的配置">复制已通过验证的配置</button></div>';
      h += '<div class="int-actions int-actions-wrap">' + (s.intent === 'both' ? '<button type="button" class="btn btn-primary btn-lg" id="int-go-receive">下一步：配置接收回复</button><span class="int-spacer"></span>' : '<span class="int-spacer"></span>') + '<button type="button" class="btn btn-ghost" id="int-push-again">再配一个通知</button></div>';
      if (s.intent !== 'both') h += '<p class="int-muted int-small int-center">你只需要发送通知，配置到这里就完成了，不需要设置 Webhook 或读取凭证。</p>';
      h += '</section>'; return h;
    }

    function bindScreen() {
      if (s.screen === 'intent') {
        [['int-intent-send', 'send'], ['int-intent-receive', 'receive'], ['int-intent-both', 'both']].forEach(function (a) { var b = q('#' + a[0]); if (b) b.addEventListener('click', function () { chooseIntent(a[1]); }); });
      } else if (s.screen === 'push') bindPush();
      else if (s.screen === 'push-done') {
        var gr = q('#int-go-receive'); if (gr) gr.addEventListener('click', function () { startReceive(s.botId); });
        var pa = q('#int-push-again'); if (pa) pa.addEventListener('click', function () { s.push = newPush(); s.screen = 'push'; syncPushName(); render(true); });
      } else if (s.screen === 'receive-home') bindReceiveHome();
      else if (s.screen === 'recv-webhook') bindWebhook();
      else if (s.screen === 'recv-pull') bindPull();
      else if (s.screen === 'recv-done') bindRecvDone();
    }
    function bindPush() {
      var p = s.push, bot = currentPushBot();
      if (p.step === 1) {
        var sel = q('#int-bot-select'); if (sel) sel.addEventListener('change', function () { s.botId = Number(sel.value) || null; s.push = newPush(); syncPushName(); render(false); var nx = q('#int-next-1'); if (nx && !nx.disabled) nx.focus(); });
        var n1 = q('#int-next-1'); if (n1) n1.addEventListener('click', function () { if (!currentPushBot()) return; syncPushName(); p.step = 2; render(true); });
      } else if (p.step === 2) {
        var back1 = q('#int-back-1'); if (back1) back1.addEventListener('click', function () { p.step = 1; render(true); });
        var name = q('#int-key-name'); if (name) name.addEventListener('input', function () { p.nameTouched = true; p.name = name.value; });
        var create = q('#int-create-key'); if (create) create.addEventListener('click', async function () {
          var valid = C.validateKeyName(p.name); var status = q('#int-key-status');
          if (!valid.ok) { if (status) status.innerHTML = '<div class="int-result is-danger" role="alert"><p>' + esc(valid.message) + '</p></div>'; if (name) name.focus(); return; }
          var restore = setBusy(create, '正在创建…');
          try {
            var data = await ctx.api('/api/admin/bots/' + encodeURIComponent(s.botId) + '/sendkeys', { method: 'POST', body: { name: valid.value } });
            if (!alive) return;
            p.secret = data.sendkey; p.keyId = data.item && data.item.id; p.name = (data.item && data.item.name) || valid.value; p.keySaved = false;
            render(true);
          } catch (e) { restore(); if (!alive) return; if (status) status.innerHTML = '<div class="int-result is-danger" role="alert"><p>' + esc((e && e.message) || '创建失败，请稍后重试。') + '</p></div>'; }
        });
        if (name && !p.secret) root.setTimeout(function () { if (alive && q('#int-key-name') === name) name.focus(); }, 0);
        var saved = q('#int-key-saved'); if (saved) saved.addEventListener('change', function () { p.keySaved = saved.checked; render(false); var nx2 = q('#int-next-2'); if (nx2) nx2.focus(); });
        var n2 = q('#int-next-2'); if (n2) n2.addEventListener('click', function () { if (!p.keySaved || !p.secret) return; p.step = 3; render(true); });
      } else if (p.step === 3) {
        var ta = q('#int-message'); var count = q('#int-byte-count'); if (ta) ta.addEventListener('input', function () { p.message = ta.value; if (count) count.textContent = C.utf8Length(p.message) + ' / ' + C.MAX_TEXT_BYTES + ' 字节'; });
        var b2 = q('#int-back-2'); if (b2) b2.addEventListener('click', function () { p.step = 2; render(true); });
        var n3 = q('#int-next-3'); if (n3) n3.addEventListener('click', function () { var v = C.validateMessage(p.message); if (!v.ok) { var st = q('#int-message-status'); if (st) st.innerHTML = '<div class="int-result is-danger" role="alert"><p>' + esc(v.message) + '</p></div>'; if (ta) ta.focus(); return; } p.message = v.value; p.step = 4; render(true); });
        if (ta) root.setTimeout(function () { if (alive && q('#int-message') === ta) { ta.focus(); ta.setSelectionRange(ta.value.length, ta.value.length); } }, 0);
      } else if (p.step === 4) {
        var b3 = q('#int-back-3'); if (b3) b3.addEventListener('click', function () { p.step = 3; render(true); });
        var n4 = q('#int-next-4'); if (n4) n4.addEventListener('click', function () { p.step = 5; p.selfResult = null; p.selfNotReceived = false; render(true); });
      } else if (p.step === 5) {
        var b4 = q('#int-back-4'); if (b4) b4.addEventListener('click', function () { p.step = 4; p.selfNotReceived = false; render(true); });
        var send = q('#int-send-test'); if (send) send.addEventListener('click', sendSelfTest);
        var got = q('#int-self-received'); if (got) got.addEventListener('click', function () { p.selfNotReceived = false; enterSource(); });
        var miss = q('#int-self-missed'); if (miss) miss.addEventListener('click', function () { p.selfNotReceived = true; render(false); });
        var rk = q('#int-replace-key'); if (rk) rk.addEventListener('click', revokeCurrentKey);
        var em = q('#int-edit-message'); if (em) em.addEventListener('click', function () { p.step = 3; render(true); });
      } else if (p.step === 6) {
        var chk = q('#int-source-check'); if (chk) chk.addEventListener('click', checkSource);
        var prep = q('#int-source-retry-prepare'); if (prep) prep.addEventListener('click', enterSource);
        var sr = q('#int-source-received'); if (sr) sr.addEventListener('click', function () { p.sourceNotReceived = false; p.done = true; s.screen = 'push-done'; render(true); });
        var sm = q('#int-source-missed'); if (sm) sm.addEventListener('click', function () { p.sourceNotReceived = true; render(false); });
      }
    }

    var mgr = { botId: 0, loading: false, error: '', keys: [], tokens: [], webhook: null, loaded: false, confirm: null };
    function startReceive(botId, method, forceReplace) {
      if (s.intent !== 'both') s.intent = 'receive';
      var id = botId || s.recv.botId || defaultBotId();
      s.recv = newRecv(id); s.recv.method = method || null;
      if (method === 'webhook') { s.screen = 'recv-webhook'; render(true); initWebhook(!!forceReplace); return; }
      if (method === 'pull') { s.recv.pull.name = (botById(id) ? botName(botById(id)) + ' 接收测试' : ''); s.screen = 'recv-pull'; render(true); return; }
      s.screen = 'receive-home'; render(true);
    }
    function renderReceiveHome() {
      var b = currentRecvBot(), got = s.recv.botId || defaultBotId();
      var h = pageHead('接收回复', s.intent === 'both' ? '发送已配通。现在单独配置回复怎样交给你；只查看回复不需要配置。' : '把微信里的回复交给你的服务器或程序；只查看回复不需要配置。');
      h += '<section class="card int-focus int-recv-hub" aria-labelledby="int-recv-title"><div class="int-eyebrow">先确定接收哪个应用</div><h2 id="int-recv-title" tabindex="-1">选择应用，再选回复怎么交给你</h2><p class="int-desc">这里列的是配置名称，不一定等于手机微信显示的应用名。</p>';
      h += '<label class="field int-field" for="int-recv-bot"><span>接收回复的应用配置</span><select class="input" id="int-recv-bot" autocomplete="off"><option value="">请选择一个应用配置</option>' + activeBots().map(function (x) { return '<option value="' + esc(x.id) + '"' + (Number(x.id) === Number(got) ? ' selected' : '') + '>配置：' + esc(botName(x)) + ' · /' + esc(botRoute(x)) + '</option>'; }).join('') + '</select></label>';
      h += '<div class="int-method-grid" role="group" aria-label="接收方式">';
      h += '<button type="button" class="int-method" id="int-recv-webhook"' + (b ? '' : ' disabled') + '><span class="int-method-kicker">有公网 HTTPS 服务器</span><strong>推送到我的服务</strong><span>每次收到回复，平台带签名推送到你的地址。适合有后端程序的你。</span><em>配置 Webhook →</em></button>';
      h += '<button type="button" class="int-method" id="int-recv-pull"' + (b ? '' : ' disabled') + '><span class="int-method-kicker">没有公网地址</span><strong>让我的程序来拉取</strong><span>消息保存在这里，你的程序凭一条只读凭证按游标分页读取。</span><em>创建读取凭证 →</em></button>';
      h += '<button type="button" class="int-method" id="int-recv-view"' + (b ? '' : ' disabled') + '><span class="int-method-kicker">只想看看微信回复</span><strong>不接程序，直接看</strong><span>不需要 Webhook，也不需要读取凭证，去消息记录即可。</span><em>打开消息记录 →</em></button></div>';
      h += '<div class="int-actions"><span class="int-spacer"></span><button type="button" class="btn btn-quiet" id="int-recv-home-back">' + (s.intent === 'both' ? '返回发送完成页' : '返回选择目标') + '</button></div></section>';
      return h;
    }
    function bindReceiveHome() {
      var sel = q('#int-recv-bot'); if (sel) sel.addEventListener('change', function () { s.recv = newRecv(Number(sel.value) || null); render(false); });
      var w = q('#int-recv-webhook'); if (w) w.addEventListener('click', function () { if (s.recv.botId) startReceive(s.recv.botId, 'webhook'); });
      var p = q('#int-recv-pull'); if (p) p.addEventListener('click', function () { if (s.recv.botId) startReceive(s.recv.botId, 'pull'); });
      var v = q('#int-recv-view'); if (v) v.addEventListener('click', function () { ctx.navigate('/messages?bot_id=' + encodeURIComponent(s.recv.botId || '')); });
      var bk = q('#int-recv-home-back'); if (bk) bk.addEventListener('click', function () { if (s.intent === 'both') { s.screen = 'push-done'; render(true); } else { s.screen = 'intent'; render(true); } });
    }

    async function initWebhook(forceReplace) {
      var w = s.recv.webhook; w.loading = true; w.loadError = ''; w.existing = null; if (!forceReplace) w.replace = false;
      render(false);
      try {
        var data = await ctx.api('/api/admin/bots/' + encodeURIComponent(s.recv.botId) + '/webhook');
        if (!alive || s.screen !== 'recv-webhook') return;
        w.existing = (data && data.webhook) || {}; if (forceReplace) { w.replace = true; w.url = w.existing.url || ''; }
        w.loading = false; render(true);
      } catch (e) { if (!alive) return; w.loading = false; w.loadError = (e && e.message) || '请稍后重试。'; render(false); }
    }
    function verificationCode(secret) {
      var lines = [
        'const http = require("http");',
        'const crypto = require("crypto");',
        'const secret = "' + secret + '";',
        '',
        'http.createServer((req, res) => {',
        '  let raw = "";',
        '  req.on("data", c => raw += c);',
        '  req.on("end", () => {',
        '    const ts = req.headers["x-wecom-notice-timestamp"];',
        '    const sig = req.headers["x-wecom-notice-signature"];',
        '    const expect = "sha256=" + crypto.createHmac("sha256", secret).update(String(ts) + "." + raw).digest("hex");',
        '    const ok = ts && sig && sig.length === expect.length && crypto.timingSafeEqual(Buffer.from(sig), Buffer.from(expect));',
        '    if (!ok) { res.writeHead(401); return res.end("bad signature"); }',
        '    res.writeHead(200, { "Content-Type": "text/plain" });',
        '    res.end("ok");',
        '    console.log(new Date().toISOString(), "verified", req.headers["x-wecom-notice-event"]);',
        '  });',
        '}).listen(3000, "127.0.0.1", () => console.log("ready"));'
      ];
      return lines.join(newline());
    }
    function renderWebhook() {
      var w = s.recv.webhook, bot = currentRecvBot();
      var h = pageHead('接收回复 · 推送到我的服务', '你填地址、保存密钥、启动服务，然后由平台真实测试，一次只做一步。');
      if (!w.loading && w.existing && w.existing.has_secret && !w.replace) {
        h += '<section class="card int-focus"><div class="int-eyebrow">这个应用已经配置过接收地址</div><h2 id="int-step-title" tabindex="-1">已有签名密钥，不会自动替换</h2><div class="int-result is-info"><p>接收地址：' + esc(w.existing.url || '尚未填写') + '。状态：' + (w.existing.enabled ? '实时转发已开启' : '实时转发未开启') + '。</p><p>签名密钥已存在，平台不会再次显示它。若要继续使用现有配置，不用重新生成。</p></div>';
        h += '<p class="int-desc">重新配置会替换接收地址，并生成一条新的签名密钥，旧程序将无法通过验签。请确认你正在修改的是需要测试的应用。</p>';
        h += '<div class="int-actions int-actions-wrap"><button type="button" class="btn btn-quiet" id="int-recv-back">返回选择方式</button><span class="int-spacer"></span><button type="button" class="btn btn-primary btn-lg" id="int-webhook-replace">重新配置此应用</button></div></section>';
        return h;
      }
      h += progress(RECV_LABELS, w.step);
      if (w.loading) { h += '<div class="int-empty" role="status"><span class="spinner" aria-hidden="true"></span><p>正在读取这个应用的接收配置…</p></div>'; return h; }
      if (w.loadError) { h += '<div class="int-result is-danger" role="alert"><strong>暂时无法读取接收配置</strong><p>' + esc(w.loadError) + '</p></div><div class="int-actions"><button type="button" class="btn btn-quiet" id="int-recv-back">返回</button><span class="int-spacer"></span><button type="button" class="btn btn-primary" id="int-webhook-reload">重新读取</button></div>'; return h; }
      if (!bot) { h += '<div class="int-result is-warn"><p>请先返回选择一个应用。</p></div><button type="button" class="btn btn-primary" id="int-recv-back">返回选择方式</button>'; return h; }
      if (w.step === 1) {
        var existingUrl = w.url || (w.existing ? (w.existing.url || '') : '');
        h += '<section class="card int-focus" aria-labelledby="int-step-title"><div class="int-eyebrow">第 1 步，共 4 步</div><h2 id="int-step-title" tabindex="-1">你的服务在哪里接收回复？</h2><p class="int-desc">填写第 1 步选中的配置' + esc(botConfigLabel(bot)) + '的回复要推送到的公网 HTTPS 地址，例如你的后端 <code>/wecom/notify</code> 接口。保存时先不启用，等测试通过再开。</p>';
        if (w.replace && w.existing && w.existing.has_secret) h += '<div class="int-result is-warn"><strong>重新配置会生成新的签名密钥</strong><p>原接收地址和密钥将被替换；旧程序立即无法通过验签。实时转发会先关闭，等测试通过后再启用。</p></div>';
        h += '<label class="field int-field" for="int-wh-url-input"><span>后端接收地址</span><input class="input" id="int-wh-url-input" type="url" inputmode="url" autocomplete="off" spellcheck="false" placeholder="https://你的服务器/wecom/notify" value="' + esc(existingUrl) + '" aria-describedby="int-wh-url-help"><small class="hint" id="int-wh-url-help">平台向这个地址发送 POST；推荐公网 HTTPS。测试期间不要填写别的生产服务地址。</small></label><div id="int-wh-url-status" role="status" aria-live="polite"></div>';
        h += '<div class="int-actions"><button type="button" class="btn btn-quiet" id="int-recv-back">返回选择方式</button><span class="int-spacer"></span><button type="button" class="btn btn-primary btn-lg" id="int-webhook-save">保存地址并生成签名密钥</button></div></section>';
      } else if (w.step === 2) {
        h += '<section class="card int-focus" aria-labelledby="int-step-title"><div class="int-eyebrow">第 2 步，共 4 步 · 已保存地址</div><h2 id="int-step-title" tabindex="-1">保存这条签名密钥</h2><p class="int-desc">已为第 1 步选中的配置' + esc(botConfigLabel(bot)) + '生成独立签名密钥。你的服务用它验证请求确实来自平台。</p><div class="int-result is-warn"><strong>只显示这一次</strong><p>离开或刷新后无法再次查看。下一步的验证代码已经替你填入这条密钥。</p></div>';
        h += '<div class="int-secret-label">签名密钥（Webhook secret）</div><div class="int-secret-row"><code class="int-secret" id="int-wh-secret" tabindex="0">' + esc(w.secret) + '</code><button type="button" class="btn btn-soft" data-int-copy="' + esc(w.secret) + '" data-idle-label="复制密钥">复制密钥</button></div>';
        h += '<label class="int-check"><input type="checkbox" id="int-wh-saved"' + (w.saved ? ' checked' : '') + '><span>我已保存好这条签名密钥</span></label>';
        h += '<div class="int-actions"><span class="int-spacer"></span><button type="button" class="btn btn-primary btn-lg" id="int-webhook-secret-next"' + (w.saved ? '' : ' disabled') + '>下一步：启动我的服务</button></div></section>';
      } else if (w.step === 3) {
        var code = verificationCode(w.secret || '');
        h += '<section class="card int-focus" aria-labelledby="int-step-title"><div class="int-eyebrow">第 3 步，共 4 步</div><h2 id="int-step-title" tabindex="-1">启动接收服务，再让平台发测试</h2><p class="int-desc">把下面代码保存为 <code>receive-test.js</code>，在公网服务器运行 <code>node receive-test.js</code>。它监听本机 3000 端口，验签成功返回 200，失败返回 401，并把通过验签的事件打到日志。请让 HTTPS 反向代理把 <code>' + esc(w.url) + '</code> 转到这个服务，再回来点测试。</p>';
        h += '<pre class="int-config-code" id="int-verify-code" tabindex="0" aria-label="可直接运行的验签服务代码">' + esc(code) + '</pre><div class="int-actions int-actions-wrap"><button type="button" class="btn btn-quiet" id="int-webhook-back-url">修改地址</button><span class="int-spacer"></span><button type="button" class="btn btn-soft" data-int-copy="' + esc(code) + '" data-idle-label="复制验证代码">复制验证代码</button><button type="button" class="btn btn-primary btn-lg" id="int-webhook-test">我的服务已启动，发送测试事件</button></div>';
        var tr = w.testResult;
        if (tr) {
          var kind = tr.kind || 'unreachable';
          h += '<div class="int-result ' + (kind === 'delivered' ? 'is-success' : 'is-danger') + '" role="' + (kind === 'delivered' ? 'status' : 'alert') + '"><strong>' + esc(tr.title || (kind === 'delivered' ? '你的接收服务已返回成功' : '测试事件没有送达')) + '</strong><p>' + esc(tr.message || '') + '</p></div>' + rawDetails(tr.raw);
          if (kind === 'delivered') {
            h += '<p class="int-desc">验签服务返回了成功状态。现在启用实时转发，再用微信实际发一条回复测试。</p><div class="int-actions int-actions-wrap"><span class="int-spacer"></span><button type="button" class="btn btn-primary btn-lg" id="int-webhook-enable">启用接收并去微信测试</button></div>';
          } else {
            h += '<p class="int-muted int-small">若返回 401，请确认运行中的代码和密钥与上面一致；若连接失败，请检查 HTTPS 地址、反向代理和防火墙。修好后重试。</p>';
          }
        }
        h += '</section>';
      } else if (w.step === 4) {
        h += '<section class="card int-focus" aria-labelledby="int-step-title"><div class="int-eyebrow">第 4 步，共 4 步</div><h2 id="int-step-title" tabindex="-1">最后，用微信发一条真实回复</h2><p class="int-desc">实时转发已启用。请在手机微信里给你平时收到该应用通知的会话发一条测试消息，例如：接收测试。发完回来检查平台是否收到，以及是否推送到你的服务。</p><p class="int-muted int-small">配置名' + esc(botConfigLabel(bot)) + '只用于在本平台区分应用，手机微信里可能显示为企业的应用名。</p>';
        if (w.baselineError) h += '<div class="int-result is-danger" role="alert"><strong>暂时无法准备真实消息检查</strong><p>' + esc(w.baselineError) + '</p></div><div class="int-actions"><span class="int-spacer"></span><button type="button" class="btn btn-primary" id="int-inbound-retry">重试准备检查</button></div>';
        if (w.baselineLoading) h += '<div class="int-inline-status" role="status"><span class="spinner" aria-hidden="true"></span>正在准备接收检查…</div>';
        var ev = w.evidence;
        if (ev) {
          var delivered = w.delivery && w.delivery.status === 'success';
          if (delivered) {
            h += '<div class="int-result is-success" role="status"><strong>平台已收到你的微信消息，并已推送到你的服务</strong><p>入站消息编号 #' + esc(ev.id) + ' · ' + esc(ctx.fmtTime(ev.created_at)) + '<br>接收地址已返回成功（HTTP ' + esc(w.delivery.last_status_code == null ? '2xx' : w.delivery.last_status_code) + '）。</p></div>';
          } else if (w.delivery && w.delivery.status === 'failed') {
            h += '<div class="int-result is-danger" role="alert"><strong>平台收到了微信消息，但推送到你的接收地址失败</strong><p>消息编号 #' + esc(ev.id) + '。' + esc(w.delivery.last_error || ('HTTP ' + (w.delivery.last_status_code || '无响应'))) + '</p><p>请修好你的接收服务后，再用微信发一条新消息并回来检查。</p></div>';
          } else {
            h += '<div class="int-result is-info" role="status"><strong>平台已收到你的微信测试消息</strong><p>入站消息编号 #' + esc(ev.id) + '。平台正在推送到你的服务，或尚未拿到投递结果，请稍后再检查一次。</p></div>';
          }
          h += '<div class="int-actions int-actions-wrap"><button type="button" class="btn btn-soft" id="int-inbound-check"' + (w.checking ? ' disabled' : '') + '>' + (w.checking ? '正在检查…' : '再检查一次') + '</button><span class="int-spacer"></span>' + (delivered ? '<button type="button" class="btn btn-primary btn-lg" id="int-recv-confirm">我的服务也已收到，完成配置</button>' : '') + '</div>';
        } else {
          if (w.checkError) h += '<div class="int-result is-danger" role="alert"><strong>检查没有完成</strong><p>' + esc(w.checkError) + '</p></div>';
          else if (w.checked) h += '<div class="int-result is-warn" role="status"><strong>平台还没有收到这条新回复</strong><ol class="int-checklist"><li>确认消息是从手机微信里你平时收到该应用通知的会话发出的，而不是发到了另一个企业应用的会话。</li><li>等几秒后重新检查；微信回调可能有短暂延迟。</li><li>若一直收不到，请管理员查看该应用的回调配置是否仍然有效。</li></ol></div>';
          h += '<div class="int-actions"><span class="int-spacer"></span><button type="button" class="btn btn-primary btn-lg" id="int-inbound-check"' + (w.baselineLoading || w.baseline == null || w.checking ? ' disabled' : '') + '>' + (w.checking ? '正在检查…' : (w.checked ? '我已发送，再检查一次' : '我已在微信发送，检查是否收到')) + '</button></div>';
        }
        h += '</section>';
      }
      return h;
    }
    function bindWebhook() {
      var w = s.recv.webhook;
      var back = q('#int-recv-back'); if (back) back.addEventListener('click', function () { s.recv = newRecv(s.recv.botId); s.screen = 'receive-home'; render(true); });
      var reload = q('#int-webhook-reload'); if (reload) reload.addEventListener('click', function () { initWebhook(false); });
      var replace = q('#int-webhook-replace'); if (replace) replace.addEventListener('click', function () { w.replace = true; w.url = (w.existing && w.existing.url) || ''; render(true); });
      if (w.step === 1) {
        var input = q('#int-wh-url-input'); if (input) { input.addEventListener('input', function () { w.url = input.value; }); root.setTimeout(function () { if (alive && q('#int-wh-url-input') === input) { input.focus(); input.setSelectionRange(input.value.length, input.value.length); } }, 0); }
        var save = q('#int-webhook-save'); if (save) save.addEventListener('click', async function () {
          var v = C.validateWebhookURL(w.url), st = q('#int-wh-url-status');
          if (!v.ok) { if (st) st.innerHTML = '<div class="int-result is-danger" role="alert"><p>' + esc(v.message) + '</p></div>'; if (input) input.focus(); return; }
          w.busy = true; var restore = setBusy(save, '正在保存…');
          try {
            var data = await ctx.api('/api/admin/bots/' + encodeURIComponent(s.recv.botId) + '/webhook', { method: 'PUT', body: { url: v.value, enabled: false, generate_secret: true } });
            if (!alive) return; w.busy = false; w.url = v.value; w.secret = data.secret || null; w.saved = false; w.testResult = null; w.enabled = false;
            if (!w.secret) { restore(); if (st) st.innerHTML = '<div class="int-result is-danger" role="alert"><p>地址已保存，但平台没有返回新的签名密钥。请停止并联系管理员处理，不要继续测试。</p></div>'; return; }
            w.step = 2; render(true);
          } catch (e) { w.busy = false; restore(); if (alive && st) st.innerHTML = '<div class="int-result is-danger" role="alert"><p>' + esc((e && e.message) || '保存失败，请稍后重试。') + '</p></div>'; }
        });
      } else if (w.step === 2) {
        var ck = q('#int-wh-saved'); if (ck) ck.addEventListener('change', function () { w.saved = ck.checked; render(false); var nb = q('#int-webhook-secret-next'); if (nb) nb.focus(); });
        var next = q('#int-webhook-secret-next'); if (next) next.addEventListener('click', function () { if (!w.saved) return; w.step = 3; render(true); });
      } else if (w.step === 3) {
        var bu = q('#int-webhook-back-url'); if (bu) bu.addEventListener('click', async function () { if (w.secret && w.existing && w.existing.has_secret) { if (!await ctx.confirmDialog({ title: '要回到修改地址吗？', message: '重新保存会再次生成一条新的签名密钥；当前这条测试密钥将不再用于新配置。', confirmText: '返回修改地址', danger: true })) return; } w.step = 1; w.url = w.url || (w.existing && w.existing.url) || ''; w.testResult = null; render(true); });
        var test = q('#int-webhook-test'); if (test) test.addEventListener('click', async function () {
          if (w.testing) return; w.testing = true; w.testResult = null; var restore = setBusy(test, '正在发送并等待你的服务返回…'); render(false);
          try { var data = await ctx.api('/api/admin/bots/' + encodeURIComponent(s.recv.botId) + '/webhook/test', { method: 'POST', body: {} }); if (!alive) return; w.testResult = C.classifyWebhookTest(data && data.status_code, data); }
          catch (e) { if (!alive) return; w.testResult = { kind: 'unreachable', title: '暂时无法请求平台发送测试事件', message: (e && e.message) || '请稍后重试。', raw: String((e && e.message) || e) }; }
          w.testing = false; if (alive && s.screen === 'recv-webhook' && w.step === 3) render(false);
        });
        var enable = q('#int-webhook-enable'); if (enable) enable.addEventListener('click', async function () {
          if (w.busy) return; w.busy = true; w.baselineError = ''; var restore = setBusy(enable, '正在启用接收…');
          try {
            await ctx.api('/api/admin/bots/' + encodeURIComponent(s.recv.botId) + '/webhook', { method: 'PUT', body: { url: w.url, enabled: true } });
            if (!alive) return; w.enabled = true; w.step = 4; w.baselineLoading = true; w.checked = false; w.evidence = null; w.delivery = null; w.checkError = ''; render(true);
            await prepareInbound();
            w.busy = false; restore();
          } catch (e) { if (!alive) return; w.baselineLoading = false; w.baselineError = (e && e.message) || '请返回重试。'; w.busy = false; restore(); if (s.screen === 'recv-webhook') render(false); }
        });
      } else if (w.step === 4) {
        var check = q('#int-inbound-check'); if (check) check.addEventListener('click', checkInbound); var retryPrep = q('#int-inbound-retry'); if (retryPrep) retryPrep.addEventListener('click', prepareInbound); var cf = q('#int-recv-confirm'); if (cf) cf.addEventListener('click', function () { s.recv.completed = { method: 'webhook', botId: s.recv.botId }; s.screen = 'recv-done'; render(true); });
      }
    }
    async function prepareInbound() {
      var w = s.recv.webhook; w.baselineLoading = true; w.baselineError = ''; render(false);
      try { var data = await ctx.api('/api/admin/messages?direction=in&bot_id=' + encodeURIComponent(s.recv.botId) + '&page=1&size=20'); if (!alive) return; w.baseline = maxInboundId(data && data.messages, s.recv.botId); }
      catch (e) { if (!alive) return; w.baselineError = (e && e.message) || '请稍后重试。'; }
      w.baselineLoading = false; if (s.screen === 'recv-webhook' && w.step === 4) render(false);
    }
    function maxInboundId(messages, botId) {
      var list = Array.isArray(messages) ? messages : [], max = 0;
      list.forEach(function (m) { if (Number(m.bot_id) === Number(botId) && m.direction === 'in' && Number(m.id) > max) max = Number(m.id); });
      return max;
    }
    async function checkInbound() {
      var w = s.recv.webhook, id = s.recv.botId; if (w.checking || w.baseline == null) return;
      w.checking = true; w.checkError = ''; render(false);
      try {
        var data = await ctx.api('/api/admin/messages?direction=in&bot_id=' + encodeURIComponent(id) + '&page=1&size=20');
        if (!alive) return;
        var list = (data && data.messages) || [], ev = null;
        list.forEach(function (m) { if (Number(m.bot_id) === Number(id) && m.direction === 'in' && Number(m.id) > w.baseline && (!ev || Number(m.id) > Number(ev.id))) ev = m; });
        var previous = w.evidence && w.evidence.id; w.evidence = ev; w.checked = true; w.delivery = null;
        if (ev) {
          var ds = await ctx.api('/api/admin/deliveries?limit=50'); if (!alive) return;
          var deliveries = (ds && ds.deliveries) || [];
          for (var i = 0; i < deliveries.length; i++) if (Number(deliveries[i].message_id) === Number(ev.id) && (!w.delivery || Number(deliveries[i].id) > Number(w.delivery.id))) w.delivery = deliveries[i];
        }
      } catch (e) { if (!alive) return; w.checkError = (e && e.message) || '请稍后重试。'; }
      w.checking = false; if (s.screen === 'recv-webhook' && w.step === 4) render(false);
    }

    function bindPull() {
      var r = s.recv, p = r.pull, bot = currentRecvBot();
      var back = q('#int-pull-back'); if (back) back.addEventListener('click', function () { s.recv = newRecv(s.recv.botId); s.screen = 'receive-home'; render(true); });
      var name = q('#int-pull-name'); if (name) name.addEventListener('input', function () { p.name = name.value; });
      var days = q('#int-pull-days'); if (days) days.addEventListener('change', function () { p.days = Number(days.value) || 90; });
      var create = q('#int-pull-create'); if (create) create.addEventListener('click', async function () {
        var v = C.validateKeyName(p.name), st = q('#int-pull-status'); if (!v.ok) { if (st) st.innerHTML = '<div class="int-result is-danger" role="alert"><p>' + esc(v.message) + '</p></div>'; if (name) name.focus(); return; }
        var restore = setBusy(create, '正在创建…');
        try {
          var data = await ctx.api('/api/admin/tokens', { method: 'POST', body: { name: v.value, bot_id: Number(s.recv.botId), expires_in_days: Number(p.days) || 90 } });
          if (!alive) return; p.secret = data.token; p.tokenId = data.item && data.item.id; p.name = (data.item && data.item.name) || v.value; p.saved = false; p.testReady = false; p.result = null; render(true);
        } catch (e) { restore(); if (alive && st) st.innerHTML = '<div class="int-result is-danger" role="alert"><p>' + esc((e && e.message) || '创建失败，请稍后重试。') + '</p></div>'; }
      });
      var saved = q('#int-pull-saved'); if (saved) saved.addEventListener('change', function () { p.saved = saved.checked; render(false); var nx = q('#int-pull-next'); if (nx) nx.focus(); });
      var next = q('#int-pull-next'); if (next) next.addEventListener('click', async function () {
        if (!p.saved || !p.secret || p.loading) return; p.loading = true; p.error = ''; p.testReady = false; p.result = null; render(false);
        try { var data = await ctx.api('/api/admin/messages?direction=in&bot_id=' + encodeURIComponent(s.recv.botId) + '&page=1&size=20'); if (!alive) return; p.baseline = maxInboundId(data && data.messages, s.recv.botId); p.testReady = true; }
        catch (e) { if (!alive) return; p.error = (e && e.message) || '请稍后重试。'; }
        p.loading = false; if (s.screen === 'recv-pull') render(false);
      });
      var check = q('#int-pull-check'); if (check) check.addEventListener('click', checkPull);
      var cf = q('#int-recv-confirm'); if (cf) cf.addEventListener('click', function () { s.recv.completed = { method: 'pull', botId: s.recv.botId }; s.screen = 'recv-done'; render(true); });
    }
    async function checkPull() {
      var r = s.recv, p = r.pull; if (p.checking || !p.secret || !p.testReady) return;
      p.checking = true; p.error = ''; render(false);
      try {
        var path = '/api/v1/messages?after_id=' + encodeURIComponent(p.baseline || 0) + '&limit=50&direction=in';
        var res = await fetch(path, { method: 'GET', headers: { 'Authorization': 'Bearer ' + p.secret }, credentials: 'omit', cache: 'no-store' });
        var txt = await res.text(), data; try { data = JSON.parse(txt); } catch (ignore) { data = { raw_text: txt.slice(0, 500) }; }
        if (!res.ok) { p.result = { ok: false, title: res.status === 401 ? '读取凭证无效或已过期' : '读取消息时出错', message: 'HTTP ' + res.status + '：' + String(data.error || data.errmsg || data.raw_text || '请稍后重试'), raw: data }; p.checking = false; if (s.screen === 'recv-pull') render(false); return; }
        var cur = C.extractPullCursor(data), found = null;
        (cur.messages || []).forEach(function (m) { if (m.direction === 'in' && Number(m.id) > Number(p.baseline || 0) && (!found || Number(m.id) > Number(found.id))) found = m; });
        if (found) { p.result = { ok: true, verified: true, message: found, raw: data }; p.error = ''; }
        else { p.result = { ok: false, waiting: true, title: '读取成功，但还没拿到新的微信测试消息', message: '请在你平时收到该应用通知的手机微信会话里发送一条新消息，稍等几秒再检查。若一直读不到，请让管理员检查该应用的微信插件与回调配置是否正常。', raw: data }; }
        p.checked = true;
      } catch (e) { p.result = { ok: false, title: '暂时无法调用读取接口', message: (e && e.message) || '请检查网络后重试。', raw: String((e && e.message) || e) }; }
      p.checking = false; if (s.screen === 'recv-pull') render(false);
    }
    function pullCurl(p) {
      var url = new URL('/api/v1/messages?after_id=' + encodeURIComponent(p.baseline || 0) + '&limit=50&direction=in', root.location.href).href;
      return 'curl -s "' + url + '" -H "Authorization: Bearer ' + p.secret + '"';
    }
    function renderPull() {
      var r = s.recv, p = r.pull, bot = currentRecvBot();
      var h = pageHead('接收回复 · 程序来拉取', '没有公网服务器也能收：先建只读凭证，再用微信真实回复验证它确实能读到。');
      h += '<section class="card int-focus" aria-labelledby="int-step-title">';
      if (!bot) { h += '<h2 id="int-step-title" tabindex="-1">请先选择应用</h2><div class="int-actions"><button type="button" class="btn btn-primary" id="int-pull-back">返回</button></div>'; return h + '</section>'; }
      if (!p.secret) {
        h += '<div class="int-eyebrow">创建并验证读取凭证</div><h2 id="int-step-title" tabindex="-1">创建一条只读凭证</h2><p class="int-desc">它只能读取第 1 步选中的配置' + esc(botConfigLabel(bot)) + '收到的消息。你的程序带它分页拉取，不占用公网地址，也不能发送微信通知。</p>';
        h += '<label class="field int-field" for="int-pull-name"><span>给使用这条凭证的程序起个名字</span><input class="input" id="int-pull-name" type="text" maxlength="40" autocomplete="off" spellcheck="false" value="' + esc(p.name) + '"></label>';
        h += '<label class="field int-field" for="int-pull-days"><span>有效期限</span><select class="input" id="int-pull-days"><option value="30"' + (Number(p.days) === 30 ? ' selected' : '') + '>30 天</option><option value="90"' + (Number(p.days) === 90 ? ' selected' : '') + '>90 天（推荐）</option><option value="180"' + (Number(p.days) === 180 ? ' selected' : '') + '>180 天</option><option value="365"' + (Number(p.days) === 365 ? ' selected' : '') + '>365 天</option></select><small class="hint">到期后凭证失效，需要重新创建。平台只保存凭证摘要。</small></label><div id="int-pull-status" role="status" aria-live="polite"></div>';
        h += '<div class="int-actions"><button type="button" class="btn btn-quiet" id="int-pull-back">返回选择方式</button><span class="int-spacer"></span><button type="button" class="btn btn-primary btn-lg" id="int-pull-create">创建读取凭证</button></div>';
      } else if (!p.testReady) {
        if (!p.saved) {
          h += '<div class="int-eyebrow">读取凭证已创建</div><h2 id="int-step-title" tabindex="-1">保存这条读取凭证</h2><p class="int-desc">它和通知密钥、签名密钥不是同一个东西；这条只用于拉取第 1 步选中的配置' + esc(botConfigLabel(bot)) + '收到的消息。</p><div class="int-result is-warn"><strong>只显示这一次</strong><p>离开或刷新后无法再次查看。请现在复制保存到你的拉取程序里。</p></div>';
          h += '<div class="int-secret-label">读取凭证（只读 Token）</div><div class="int-secret-row"><code class="int-secret" id="int-pull-secret" tabindex="0">' + esc(p.secret) + '</code><button type="button" class="btn btn-soft" data-int-copy="' + esc(p.secret) + '" data-idle-label="复制凭证">复制凭证</button></div>';
          h += '<label class="int-check"><input type="checkbox" id="int-pull-saved"' + (p.saved ? ' checked' : '') + '><span>我已保存好这条读取凭证</span></label>';
          if (p.error) h += '<div class="int-result is-danger" role="alert"><p>' + esc(p.error) + '</p></div>';
          h += '<div class="int-actions"><span class="int-spacer"></span><button type="button" class="btn btn-primary btn-lg" id="int-pull-next"' + (p.saved && !p.loading ? '' : ' disabled') + '>' + (p.loading ? '正在准备检查…' : '下一步：用微信发一条真实回复') + '</button></div>';
        } else {
          h += '<div class="int-eyebrow">读取凭证已保存</div><h2 id="int-step-title" tabindex="-1">准备用真实微信回复测试</h2><p class="int-desc">下一步会先记录当前消息位置，再由你在手机微信里给平时收到该应用通知的会话发一条新消息。随后平台用这条只读凭证调用读取接口，确认能拉到你的新消息。</p>';
          if (p.loading) h += '<div class="int-inline-status" role="status"><span class="spinner" aria-hidden="true"></span>正在准备检查…</div>';
          if (p.error) h += '<div class="int-result is-danger" role="alert"><p>' + esc(p.error) + '</p></div>';
          h += '<div class="int-actions"><span class="int-spacer"></span><button type="button" class="btn btn-primary btn-lg" id="int-pull-next"' + (p.loading ? ' disabled' : '') + '>' + (p.loading ? '正在准备检查…' : (p.error ? '重试准备检查' : '准备检查，去微信发消息')) + '</button></div>';
        }
      } else {
        h += '<div class="int-eyebrow">验证只读凭证与微信回复</div><h2 id="int-step-title" tabindex="-1">用微信发一条真实回复</h2><p class="int-desc">请在手机微信里给你平时收到该应用通知的那个会话发送一条测试消息，例如：接收测试。发完回来点检查，平台会用你刚保存的只读凭证读取新消息。</p><p class="int-muted int-small">配置名' + esc(botConfigLabel(bot)) + '只用于在本平台区分应用，手机微信里可能显示为企业的应用名。</p>';
        var res = p.result;
        if (p.error) h += '<div class="int-result is-danger" role="alert"><p>' + esc(p.error) + '</p></div>';
        if (res) {
          if (res.verified) {
            h += '<div class="int-result is-success" role="status"><strong>读取凭证已验证：已通过 API 拉到你的微信测试消息</strong><p>消息编号 #' + esc(res.message.id) + ' · ' + esc(ctx.fmtTime(res.message.created_at)) + '<br>内容：' + esc(String(res.message.content || '').slice(0, 120)) + '</p></div>';
            h += '<p class="int-desc">在程序中使用这条凭证即可。下面是刚验证成功的拉取命令，已带上本次的只读凭证：</p><pre class="int-config-code" tabindex="0">' + esc(pullCurl(p)) + '</pre><div class="int-actions int-actions-wrap"><button type="button" class="btn btn-ghost" id="int-pull-check">再拉取一次</button><span class="int-spacer"></span><button type="button" class="btn btn-soft" data-int-copy="' + esc(pullCurl(p)) + '" data-idle-label="复制拉取命令">复制拉取命令</button><button type="button" class="btn btn-primary btn-lg" id="int-recv-confirm">已确认，完成配置</button></div>';
          } else if (res.waiting) {
            h += '<div class="int-result is-warn" role="status"><strong>' + esc(res.title) + '</strong><p>' + esc(res.message) + '</p></div><div class="int-actions int-actions-wrap"><span class="int-spacer"></span><button type="button" class="btn btn-primary btn-lg" id="int-pull-check"' + (p.checking ? ' disabled' : '') + '>' + (p.checking ? '正在拉取…' : '我已发送，再读取一次') + '</button></div>';
          } else {
            h += '<div class="int-result is-danger" role="alert"><strong>' + esc(res.title || '读取没有成功') + '</strong><p>' + esc(res.message || '请稍后重试。') + '</p></div>' + rawDetails(res.raw) + '<div class="int-actions"><span class="int-spacer"></span><button type="button" class="btn btn-primary btn-lg" id="int-pull-check"' + (p.checking ? ' disabled' : '') + '>' + (p.checking ? '正在拉取…' : '重试读取') + '</button></div>';
          }
        } else {
          if (p.error) h += '<div class="int-actions"><button type="button" class="btn btn-primary" id="int-pull-next">重新准备检查</button></div>';
          else h += '<div class="int-actions"><span class="int-spacer"></span><button type="button" class="btn btn-primary btn-lg" id="int-pull-check"' + (p.checking ? ' disabled' : '') + '>' + (p.checking ? '正在拉取测试消息…' : '我已在微信发送，读取测试消息') + '</button></div>';
        }
      }
      h += '</section>'; return h;
    }

    function renderRecvDone() {
      var c = s.recv.completed || {}, b = botById(c.botId);
      var h = pageHead('接收回复已配通', '平台和微信两端都已经过真实验证。');
      h += '<section class="card int-done"><div class="int-done-mark" aria-hidden="true">✓</div><h2 id="int-done-title" tabindex="-1">接收回复已经配置完成</h2><p class="int-lead">配置' + esc(botConfigLabel(b)) + '的回复接收已验证。</p><ul class="int-done-list">';
      if (c.method === 'webhook') h += '<li><span>签名与平台测试</span><strong>你的服务已收到并返回成功</strong></li><li><span>微信真实回复</span><strong>平台已收到，并成功推送到你的地址</strong></li>';
      else h += '<li><span>只读凭证权限</span><strong>仅能读取当前应用收到的回复</strong></li><li><span>微信真实回复</span><strong>已用这条凭证通过 API 拉到</strong></li>';
      h += '</ul><div class="int-actions int-actions-wrap"><button type="button" class="btn btn-ghost" id="int-recv-again">再配置一种接收方式</button><span class="int-spacer"></span><button type="button" class="btn btn-primary" id="int-recv-go-overview">返回概览</button></div></section>';
      return h;
    }
    function bindRecvDone() {
      var a = q('#int-recv-again'); if (a) a.addEventListener('click', function () { var id = s.recv.botId; s.recv = newRecv(id); s.screen = 'receive-home'; render(true); });
      var g = q('#int-recv-go-overview'); if (g) g.addEventListener('click', function () { ctx.navigate('/'); });
    }

    function managerHtml() {
      var h = '<div class="int-manage"><div class="int-result is-info"><p>这里只列出可独立撤销的专用通知密钥和只读凭证；重置应用主密钥等危险操作仍在「机器人」页。密钥只显示一次，平台不会在这里回显明文。</p></div>';
      h += '<label class="field int-field" for="int-manage-bot"><span>查看哪个应用的专用配置</span><select class="input" id="int-manage-bot">' + s.bots.map(function (b) { return '<option value="' + esc(b.id) + '"' + (Number(b.id) === Number(mgr.botId) ? ' selected' : '') + '>配置：' + esc(botName(b)) + ' · /' + esc(botRoute(b)) + '</option>'; }).join('') + '</select></label>';
      if (mgr.loading) return h + '<div class="int-inline-status" role="status"><span class="spinner" aria-hidden="true"></span>正在读取已有配置…</div></div>';
      if (mgr.error) return h + '<div class="int-result is-danger" role="alert"><p>' + esc(mgr.error) + '</p></div><button type="button" class="btn btn-primary" id="int-manage-retry">重新读取</button></div>';
      if (mgr.confirm) { var cf = mgr.confirm; h += '<div class="int-result is-danger int-confirm" role="alert"><strong>确认撤销「' + esc(cf.name) + '」？</strong><p>' + (cf.kind === 'key' ? '这条通知密钥将立即失效，使用它的程序会收到无效凭证错误。' : '这条只读凭证将立即失效，拉取程序会收到 401。') + '撤销后无法恢复，也不会影响其它程序。</p><div class="int-actions"><button type="button" class="btn btn-quiet" data-m-cancel>先不撤销</button><span class="int-spacer"></span><button type="button" class="btn btn-danger" data-m-confirm>确认撤销</button></div></div>'; }
      h += '<div class="int-manage-section"><h3>专用通知密钥</h3><p class="int-muted int-small">给脚本或旧平台推送通知用，只能发到当前应用。撤销立即失效，无法恢复。</p>';
      if (!mgr.keys.length) h += '<p class="int-empty-inline">还没有专用通知密钥，向导创建的会出现在这里。</p>';
      else h += '<ul class="int-manage-list">' + mgr.keys.map(function (k) { return '<li><div><strong>' + esc(k.name || '未命名密钥') + '</strong><small>' + esc(k.key_hint || '') + ' · ' + (k.last_used_at ? '最近使用 ' + esc(ctx.fmtTime(k.last_used_at)) : '尚未使用') + '</small></div><button type="button" class="btn btn-danger btn-sm" data-m-revoke-key="' + esc(k.id) + '" data-m-name="' + esc(k.name || '未命名密钥') + '">撤销</button></li>'; }).join('') + '</ul>';
      h += '</div><div class="int-manage-section"><h3>只读凭证</h3><p class="int-muted int-small">给拉取程序读取回复用。只读，不能发送消息。</p>';
      if (!mgr.tokens.length) h += '<p class="int-empty-inline">还没有只读凭证。</p>';
      else h += '<ul class="int-manage-list">' + mgr.tokens.map(function (t) { return '<li><div><strong>' + esc(t.name || '未命名凭证') + '</strong><small>' + esc(t.token_hint || '') + ' · ' + (t.expires_at ? '到期 ' + esc(ctx.fmtTime(t.expires_at)) : '永久有效') + ' · ' + (t.last_used_at ? '最近使用 ' + esc(ctx.fmtTime(t.last_used_at)) : '尚未使用') + '</small></div><button type="button" class="btn btn-danger btn-sm" data-m-revoke-token="' + esc(t.id) + '" data-m-name="' + esc(t.name || '未命名凭证') + '">撤销</button></li>'; }).join('') + '</ul>';
      h += '</div><div class="int-manage-section"><h3>回复推送地址（Webhook）</h3>';
      if (mgr.webhook && mgr.webhook.url) h += '<p class="int-manage-kv"><span>地址</span><code>' + esc(mgr.webhook.url) + '</code></p><p class="int-manage-kv"><span>状态</span><strong>' + (mgr.webhook.enabled ? '实时转发已开启' : '实时转发未开启') + ' · 签名密钥' + (mgr.webhook.has_secret ? '已配置' : '未配置') + '</strong></p>';
      else h += '<p class="int-empty-inline">当前应用还没有配置回复推送地址。</p>';
      h += '<button type="button" class="btn btn-soft btn-sm" id="int-manage-webhook">' + (mgr.webhook && mgr.webhook.has_secret ? '重新配置接收地址' : '配置接收地址') + '</button></div></div>';
      return h;
    }
    function drawManager() { var el = doc.getElementById('int-manage'); if (!el) return; el.innerHTML = managerHtml(); bindManager(el); }
    async function loadManager(id) {
      mgr.botId = Number(id) || (s.bots[0] && s.bots[0].id) || 0; mgr.loading = true; mgr.error = ''; mgr.keys = []; mgr.tokens = []; mgr.webhook = null; mgr.confirm = null; drawManager();
      if (!mgr.botId) { mgr.loading = false; mgr.error = '还没有可用应用。'; drawManager(); return; }
      try {
        var results = await Promise.all([
          ctx.api('/api/admin/bots/' + mgr.botId + '/sendkeys'),
          ctx.api('/api/admin/tokens?bot_id=' + mgr.botId),
          ctx.api('/api/admin/bots/' + mgr.botId + '/webhook')
        ]);
        if (!doc.getElementById('int-manage')) return;
        mgr.keys = (results[0] && results[0].keys) || []; mgr.tokens = ((results[1] && results[1].tokens) || []).filter(function (t) { return Number(t.bot_id) === Number(mgr.botId); }); mgr.webhook = (results[2] && results[2].webhook) || null; mgr.loading = false;
      } catch (e) { mgr.loading = false; mgr.error = (e && e.message) || '请稍后重试。'; }
      drawManager();
    }
    function bindManager(el) {
      var sel = el.querySelector('#int-manage-bot'); if (sel) sel.addEventListener('change', function () { loadManager(Number(sel.value)); });
      var retry = el.querySelector('#int-manage-retry'); if (retry) retry.addEventListener('click', function () { loadManager(mgr.botId); });
      var wh = el.querySelector('#int-manage-webhook'); if (wh) wh.addEventListener('click', function () { var id = mgr.botId; ctx.closeModal(); startReceive(id, 'webhook', true); });
      var cancel = el.querySelector('[data-m-cancel]'); if (cancel) cancel.addEventListener('click', function () { mgr.confirm = null; drawManager(); });
      Array.prototype.slice.call(el.querySelectorAll('[data-m-revoke-key]')).forEach(function (btn) { btn.addEventListener('click', function () { mgr.confirm = { kind: 'key', id: Number(btn.getAttribute('data-m-revoke-key')), name: btn.getAttribute('data-m-name') || '这条通知密钥' }; drawManager(); var c = doc.querySelector('[data-m-confirm]'); if (c) c.focus(); }); });
      Array.prototype.slice.call(el.querySelectorAll('[data-m-revoke-token]')).forEach(function (btn) { btn.addEventListener('click', function () { mgr.confirm = { kind: 'token', id: Number(btn.getAttribute('data-m-revoke-token')), name: btn.getAttribute('data-m-name') || '这条只读凭证' }; drawManager(); var c = doc.querySelector('[data-m-confirm]'); if (c) c.focus(); }); });
      var go = el.querySelector('[data-m-confirm]'); if (go) go.addEventListener('click', async function () {
        var c = mgr.confirm; if (!c || go.disabled) return; var bid = mgr.botId; go.disabled = true; go.textContent = '正在撤销…';
        try {
          if (c.kind === 'key') { await ctx.api('/api/admin/sendkeys/' + c.id, { method: 'DELETE' }); if (Number(s.push.keyId) === c.id) { s.push.secret = null; s.push.keyId = null; s.push.keySaved = false; s.push.selfResult = null; s.push.step = 2; } ctx.toast('通知密钥已撤销', 'ok'); if (alive && s.screen === 'push') render(false); }
          else { await ctx.api('/api/admin/tokens/' + c.id, { method: 'DELETE' }); if (Number(s.recv.pull.tokenId) === c.id) { s.recv.pull = newRecv(bid).pull; } ctx.toast('只读凭证已撤销', 'ok'); if (alive && s.screen === 'recv-pull') render(false); }
          mgr.confirm = null; if (alive) await loadManager(bid);
        } catch (e) { mgr.confirm = null; drawManager(); ctx.toast((e && e.message) || '撤销失败，请稍后重试', 'err'); }
      });
    }
    function openManager() {
      var preferred = s.recv.botId || s.botId || defaultBotId();
      ctx.openModal({ title: '已有配置管理', wide: true, bodyHtml: '<div id="int-manage" class="int-manage-root"><div class="int-inline-status" role="status"><span class="spinner" aria-hidden="true"></span>正在读取已有配置…</div></div>' });
      loadManager(preferred);
    }

    render(false);
    boot();
  }

  root.WCIntegrations = { mount: mount };
})();
; /* 消息中转站 · 应用建档核心（无 DOM；浏览器与 Node 测试共用同一份）。
 * 只负责把一个新应用的必要信息整理成可校验的建档数据。创建成功后由同一个配置向导继续验证与联调。 */
(function (root, factory) {
  var api = factory();
  if (typeof module === 'object' && module.exports) module.exports = api;
  if (root) root.WCOnboardingCore = api;
})(typeof window !== 'undefined' ? window : (typeof globalThis !== 'undefined' ? globalThis : null), function () {
  'use strict';

  var MAX_NAME_CHARS = 40;
  var MAX_ROUTE_CHARS = 32;
  var CORP_ID_PATTERN = /^(ww|wx)[0-9A-Za-z]{10,32}$/;
  // 与后端 validateRouteSuffix / store.IsReservedRoute 保持一致；只用于界面预先避让，最终由服务端判定。
  var RESERVED_ROUTES = { setup: true, signin: true, login: true, logout: true, healthz: true, api: true, assets: true, messages: true, settings: true, users: true, integrations: true, send: true, "setup-wizard": true, "favicon.ico": true, bots: true, "auto-reply": true, schedules: true, keywords: true, bot: true, webhook: true, tokens: true, deliveries: true, dashboard: true, audit: true, dev: true, public: true };

  function cleanText(value) {
    return String(value === undefined || value === null ? '' : value).trim();
  }

  function validateDisplayName(value) {
    var name = cleanText(value);
    if (!name) return { ok: false, value: name, message: '请先给这份应用配置起个名字。' };
    if (Array.from(name).length > MAX_NAME_CHARS) return { ok: false, value: name, message: '配置名称最多 40 个字符，请缩短一些。' };
    return { ok: true, value: name, message: '' };
  }

  function routeFromName(name) {
    var plain = cleanText(name).normalize('NFKD').replace(/[\u0300-\u036f]/g, '').toLowerCase();
    var base = plain.replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 24).replace(/-+$/g, '');
    return base || 'my-app';
  }

  function suggestRoute(name, existingRoutes) {
    var used = {};
    (existingRoutes || []).forEach(function (r) { used[String(r || '').trim().toLowerCase()] = true; });
    var base = routeFromName(name);
    var candidate = base;
    for (var n = 2; RESERVED_ROUTES[candidate] || used[candidate]; n++) {
      var suffix = '-' + n;
      candidate = base.slice(0, MAX_ROUTE_CHARS - suffix.length).replace(/-+$/g, '') + suffix;
    }
    return candidate;
  }

  function validateCorpID(value) {
    var corpid = cleanText(value);
    if (!corpid) return { ok: false, value: corpid, message: '请填写企业 ID。' };
    if (!CORP_ID_PATTERN.test(corpid)) return { ok: false, value: corpid, message: '企业 ID 通常以 ww 或 wx 开头，只包含字母和数字。请从企业微信后台复制完整内容。' };
    return { ok: true, value: corpid, message: '' };
  }

  function validateAgentId(value) {
    var raw = cleanText(value);
    if (!raw) return { ok: false, value: 0, message: '请填写应用详情里的 AgentId。' };
    if (!/^[1-9][0-9]*$/.test(raw) || !Number.isSafeInteger(Number(raw))) return { ok: false, value: 0, message: 'AgentId 是纯数字，请只复制数字部分。' };
    return { ok: true, value: Number(raw), message: '' };
  }

  function validateCorpSecret(value) {
    var secret = cleanText(value);
    if (!secret) return { ok: false, value: secret, message: '请粘贴应用的 Secret。' };
    return { ok: true, value: secret, message: '' };
  }

  function routesOf(bots) {
    return (bots || []).map(function (b) { return b && b.route_suffix; }).filter(Boolean);
  }

  function buildCreatePayload(profile, existingRoutes) {
    var name = validateDisplayName(profile && profile.name);
    var corpid = validateCorpID(profile && profile.corpid);
    var agentid = validateAgentId(profile && profile.agentid);
    var secret = validateCorpSecret(profile && profile.secret);
    var firstBad = [name, corpid, agentid, secret].find(function (v) { return !v.ok; });
    if (firstBad) throw new Error(firstBad.message);
    return {
      name: name.value,
      route_suffix: suggestRoute(name.value, existingRoutes),
      corpid: corpid.value,
      agentid: agentid.value,
      corpsecret: secret.value
    };
  }

  return { MAX_NAME_CHARS: MAX_NAME_CHARS, validateDisplayName: validateDisplayName, routeFromName: routeFromName, suggestRoute: suggestRoute, validateCorpID: validateCorpID, validateAgentId: validateAgentId, validateCorpSecret: validateCorpSecret, routesOf: routesOf, buildCreatePayload: buildCreatePayload };
});
; /* 自动回复页与规则向导：把“收到消息 → 匹配规则 → 自动回复”的过程讲清楚，并用一次一步的向导替代长表单。 */
(function (root) {
  'use strict';
  if (!root) return;

  var MATCH_LABELS = { exact: '精确匹配', contains: '包含匹配', prefix: '前缀匹配', regex: '正则匹配', all: '任意消息' };
  var REPLY_LABELS = { text: '文本', markdown: 'Markdown', textcard: '链接卡片' };
  var TRIGGER_LABELS = { text: '仅文字消息', image: '仅图片消息', any: '文字或图片都算' };
  var WIZARD_STEPS = ['什么时候回复', '什么消息算命中', '回复什么内容', '确认并保存'];
  var MAX_REPLY_BYTES = { text: 2048, markdown: 4096 };
  var MAX_KEYWORDS = 20;

  // 匹配方式选项卡：用大白话和例子解释每种方式，新手可以直接选最常用的“包含关键词”。
  var MATCH_CHOICES = [
    { value: 'contains', title: '消息里出现关键词', desc: '最常用。对方发来的消息里只要包含任一关键词，就会回复。', example: '关键词填「帮助」，对方发「请给我帮助」也会命中。' },
    { value: 'exact', title: '整条消息完全相同', desc: '只有对方发来的内容和你填的关键词一模一样时才回复。', example: '关键词填「收到」，对方必须只发「收到」两个字。' },
    { value: 'prefix', title: '消息以关键词开头', desc: '对方发来的消息以某个关键词开头时回复，适合做指令。', example: '关键词填「查询」，对方发「查询 服务器状态」会命中。' },
    { value: 'all', title: '任何消息都回复（兜底）', desc: '不用填关键词。适合放在最后，作为“没听懂时怎么回”的保底规则。', example: '回复内容填「没听懂，请发『帮助』查看指令」。' },
    { value: 'regex', title: '高级：正则表达式', desc: '适合匹配订单号、验证码等固定格式；不懂正则可以先不用。', example: '表达式填 订单(\\d+)，可匹配「订单12345」。' }
  ];

  // 常用回复模板：新手可以从模板开始，向导会自动填好内容，再按步骤检查或修改。
  var REPLY_TEMPLATES = {
    help: { name: '帮助菜单', match_type: 'contains', keywords: '帮助\nhelp\n菜单', reply_type: 'text', reply_content: '可用指令：\n1. 帮助 / help - 查看本帮助\n2. 状态 / status - 查看运行状态\n3. 收到 - 确认收到', priority: 100, cooldown_sec: 3, case_insensitive: true },
    status: { name: '状态回复', match_type: 'contains', keywords: '状态\nstatus', reply_type: 'text', reply_content: '消息中转站运行正常，稍后为您转达。', priority: 100, cooldown_sec: 3, case_insensitive: true },
    received: { name: '收到确认', match_type: 'exact', keywords: '收到\n好的\nok', reply_type: 'text', reply_content: '已收到。', priority: 100, cooldown_sec: 3, case_insensitive: true }
  };

  var STARTERS = [
    { key: 'help', title: '帮助菜单', desc: '有人发「帮助 / help / 菜单」时，自动回复可用指令列表。', example: '包含关键词：帮助、help、菜单' },
    { key: 'status', title: '状态回复', desc: '有人发「状态 / status」时，自动回复运行状态。', example: '包含关键词：状态、status' },
    { key: 'received', title: '收到确认', desc: '有人发「收到 / 好的 / ok」时，简单回复“已收到”。', example: '精确匹配：收到、好的、ok' }
  ];

  /**
   * 生成一个空白或基于已有规则/模板的向导状态。
   * 参数：botId 为当前机器人 ID；rule 为编辑的规则（新建为 null）；templateKey 为可选模板键。
   * 返回值：可直接放入 state.autoReply.wizard 的向导对象。
   */
  function makeWizard(botId, rule, templateKey) {
    var ai = (rule && rule.ai) || {};
    var data = {
      name: rule ? (rule.name || '') : '',
      enabled: rule ? rule.enabled !== false : true,
      priority: rule && rule.priority != null ? rule.priority : 100,
      match_type: rule ? (rule.match_type || 'contains') : 'contains',
      trigger_type: rule ? (rule.trigger_type || 'text') : 'text',
      case_insensitive: rule ? rule.case_insensitive !== false : true,
      keywordsText: rule ? (rule.keywords || []).join('\n') : '',
      forward_webhook: rule ? rule.forward_webhook !== false : true,
      reply_type: rule ? (rule.reply_type || 'text') : 'text',
      reply_content: rule ? (rule.reply_content || '') : '',
      reply_title: rule ? (rule.reply_title || '') : '',
      reply_description: rule ? (rule.reply_description || '') : '',
      reply_url: rule ? (rule.reply_url || '') : '',
      reply_btntxt: rule ? (rule.reply_btntxt || '') : '',
      cooldown_sec: rule && rule.cooldown_sec != null ? rule.cooldown_sec : 3,
      ai_enabled: !!ai.enabled,
      ai_system_prompt: ai.system_prompt || '',
      ai_knowledge_text: ai.knowledge_text || '',
      ai_context_messages: ai.context_messages == null ? 6 : ai.context_messages,
      ai_fallback_reply: ai.fallback_reply || ''
    };
    var prefillNotice = '';
    if (templateKey && REPLY_TEMPLATES[templateKey]) {
      var tpl = REPLY_TEMPLATES[templateKey];
      data.name = tpl.name;
      data.match_type = tpl.match_type;
      data.keywordsText = tpl.keywords || '';
      data.reply_type = tpl.reply_type;
      data.reply_content = tpl.reply_content || '';
      data.priority = tpl.priority;
      data.cooldown_sec = tpl.cooldown_sec;
      data.case_insensitive = tpl.case_insensitive !== false;
      data.trigger_type = 'text';
      data.forward_webhook = true;
      data.enabled = true;
      prefillNotice = '已套用模板「' + tpl.name + '」。接下来每一步都可以检查或修改，确认无误后保存。';
    }
    var w = {
      botId: botId,
      ruleId: rule ? rule.id : null,
      isEdit: !!rule,
      step: 1,
      maxStep: 1,
      busy: false,
      error: '',
      notice: prefillNotice,
      lastFieldKey: 'reply_content',
      data: data
    };
    // 保存初始快照，用于用户返回列表时判断是否有未保存修改。
    w.snapshot = JSON.stringify(data);
    return w;
  }

  /**
   * 将模板内容应用到向导数据，用于第三步快捷套用。
   * 参数：data 为向导数据对象；tpl 为模板对象。
   * 返回值：无。
   */
  function applyReplyTemplate(data, tpl) {
    data.reply_type = tpl.reply_type || 'text';
    data.reply_content = tpl.reply_content || '';
    data.reply_title = '';
    data.reply_description = '';
    data.reply_url = '';
    data.reply_btntxt = '';
  }

  /**
   * 解析 textarea 中的关键词或正则表达式（每行一个，去掉空行并去重）。
   * 参数：raw 为文本内容。
   * 返回值：字符串数组。
   */
  function parseKeywords(raw) {
    var seen = {};
    var out = [];
    String(raw || '').split(/\r?\n/).forEach(function (item) {
      var kw = item.trim();
      if (kw && !seen[kw]) {
        seen[kw] = true;
        out.push(kw);
      }
    });
    return out;
  }

  /**
   * 计算字符串的 UTF-8 字节数（用于校验企业微信长度上限）。
   * 参数：text 为字符串。
   * 返回值：字节数。
   */
  function utf8Bytes(text) {
    if (root.TextEncoder) return new root.TextEncoder().encode(String(text || '')).length;
    return unescape(encodeURIComponent(String(text || ''))).length;
  }

  /**
   * 根据匹配方式生成一句大白话的触发条件摘要。
   * 参数：rule 或向导数据（需含 match_type、keywords/keywordsText）。
   * 返回值：中文摘要。
   */
  function ruleWhenText(rule) {
    var matchType = rule.match_type || 'contains';
    var kws = rule.keywords || parseKeywords(rule.keywordsText);
    if (matchType === 'all') return '任何消息都会命中';
    var preview = kws.slice(0, 3).map(function (k) { return '「' + k + '」'; }).join('、');
    if (kws.length > 3) preview += ' 等 ' + kws.length + ' 个';
    if (matchType === 'exact') return '消息完全等于 ' + preview;
    if (matchType === 'prefix') return '消息以 ' + preview + ' 开头';
    if (matchType === 'regex') return '正则匹配 ' + preview;
    return '消息里包含 ' + preview;
  }

  /**
   * 生成回复内容的一行预览摘要。
   * 参数：rule 或向导数据（需含 reply_type、reply_content 等）。
   * 返回值：摘要文本。
   */
  function ruleReplySummary(rule) {
    var text = rule.reply_type === 'textcard'
      ? ('[链接卡片] ' + (rule.reply_title || '(未填写标题)'))
      : String(rule.reply_content || '');
    text = text.replace(/\s+/g, ' ').trim();
    if (text.length > 52) text = text.slice(0, 52) + '…';
    return text || '（未填写回复内容）';
  }

  /**
   * 根据关键词自动建议一个规则名称，避免新手卡在“规则名称”字段。
   * 参数：data 为向导数据。
   * 返回值：建议名称。
   */
  function suggestRuleName(data) {
    if (data.name && String(data.name).trim()) return String(data.name).trim();
    if (data.match_type === 'all') return '任意消息兜底';
    var kws = parseKeywords(data.keywordsText);
    if (kws.length) return kws[0].slice(0, 30);
    return '自动回复规则';
  }

  /**
   * 把填写区的 DOM 值同步回向导数据对象，保证重新渲染或切换步骤时不丢输入。
   * 参数：scope 为向导容器元素；w 为向导状态。
   * 返回值：无。
   */
  function syncWizardFields(scope, w) {
    if (!scope) return;
    scope.querySelectorAll('[data-wiz-field]').forEach(function (el) {
      var key = el.getAttribute('data-wiz-field');
      if (!key) return;
      if (el.type === 'checkbox') {
        w.data[key] = el.checked;
      } else {
        w.data[key] = el.value;
      }
    });
  }

  /**
   * 绑定字段实时同步与输入体验（字节计数、聚焦记录、结构变化重绘）。
   * 参数：scope 为向导容器；w 为向导状态；rerender 为重绘当前向导的回调。
   * 返回值：无。
   */
  function bindWizardFieldEvents(scope, w, rerender) {
    scope.querySelectorAll('[data-wiz-field]').forEach(function (el) {
      var key = el.getAttribute('data-wiz-field');
      var isStructural = key === 'reply_type' || key === 'ai_enabled';
      var update = function () {
        syncWizardFields(scope, w);
        if (key === 'reply_content') updateReplyBytesHint(scope, w);
      };
      el.addEventListener('input', update);
      el.addEventListener('change', function () {
        syncWizardFields(scope, w);
        if (key === 'reply_type' && w.data.reply_type === 'textcard') w.data.ai_enabled = false;
        if (isStructural) {
          w.error = '';
          rerender();
          return;
        }
        if (key === 'reply_content') updateReplyBytesHint(scope, w);
      });
      if (key === 'reply_content' || key === 'reply_title' || key === 'reply_description') {
        el.addEventListener('focus', function () { w.lastFieldKey = key; });
      }
    });
    updateReplyBytesHint(scope, w);
  }

  /**
   * 更新回复内容的字符与字节计数，超过企业微信上限时标红。
   * 参数：scope 为向导容器；w 为向导状态。
   * 返回值：无。
   */
  function updateReplyBytesHint(scope, w) {
    var hint = scope.querySelector('#ar-wiz-reply-hint');
    if (!hint) return;
    var content = String(w.data.reply_content || '');
    var bytes = utf8Bytes(content);
    var limit = w.data.reply_type === 'markdown' ? MAX_REPLY_BYTES.markdown : MAX_REPLY_BYTES.text;
    hint.textContent = content.length + ' 个字符 / ' + bytes + ' 字节（上限 ' + limit + ' 字节）';
    hint.style.color = bytes > limit ? 'var(--danger)' : '';
  }

  /**
   * 校验向导中指定步骤的输入。
   * 参数：w 为向导状态；step 为步骤编号；返回值：错误提示文本（通过返回空串）。
   */
  function validateWizardStep(w, step) {
    var d = w.data;
    if (step === 2) {
      if (d.match_type !== 'all') {
        var kws = parseKeywords(d.keywordsText);
        if (kws.length === 0) return d.match_type === 'regex' ? '请至少填写一个正则表达式（每行一个）。' : '请至少填写一个关键词（每行一个）。';
        if (kws.length > MAX_KEYWORDS) return '每条规则最多填写 ' + MAX_KEYWORDS + ' 个关键词或表达式。';
      }
    }
    if (step === 3) {
      if (d.reply_type === 'textcard') {
        if (!String(d.reply_title || '').trim() || !String(d.reply_url || '').trim()) return '链接卡片需要填写卡片标题和跳转链接。';
        if (!/^https?:\/\//i.test(String(d.reply_url || '').trim())) return '链接卡片的跳转链接必须以 http:// 或 https:// 开头。';
      } else {
        if (!String(d.reply_content || '').trim()) return '请填写回复内容，否则命中后没有东西可以发出去。';
        var limit = d.reply_type === 'markdown' ? MAX_REPLY_BYTES.markdown : MAX_REPLY_BYTES.text;
        if (utf8Bytes(d.reply_content) > limit) return '回复内容过长，超过企业微信长度限制（文本 2048 字节，Markdown 4096 字节）。';
      }
    }
    if (step === 4) {
      var cooldown = Number(d.cooldown_sec);
      if (String(d.cooldown_sec).trim() === '' || isNaN(cooldown) || cooldown < 0 || cooldown > 3600 || Math.floor(cooldown) !== cooldown) return '冷却时间应为 0～3600 的整数秒。';
      var priority = Number(d.priority);
      if (String(d.priority).trim() === '' || isNaN(priority) || priority < 0 || priority > 10000 || Math.floor(priority) !== priority) return '优先级应为 0～10000 的整数。';
      if (d.ai_enabled && d.reply_type !== 'textcard') {
        var ctxNum = Number(d.ai_context_messages);
        if (String(d.ai_context_messages).trim() === '' || isNaN(ctxNum) || ctxNum < 0 || ctxNum > 20 || Math.floor(ctxNum) !== ctxNum) return 'AI 携带的近期消息条数应为 0～20 的整数。';
        if (utf8Bytes(d.ai_fallback_reply) > 2048) return 'AI 备用回复超过企业微信文本长度上限（最多 2048 字节）。';
      }
    }
    return '';
  }

  /**
   * 组装提交给后端的规则 payload。
   * 参数：w 为向导状态。
   * 返回值：规则请求体对象。
   */
  function buildRulePayload(w) {
    var d = w.data;
    var keywords = d.match_type === 'all' ? [] : parseKeywords(d.keywordsText);
    var isCard = d.reply_type === 'textcard';
    return {
      name: String(d.name || '').trim() || suggestRuleName(d),
      enabled: !!d.enabled,
      priority: Number(d.priority),
      match_type: d.match_type || 'contains',
      trigger_type: d.trigger_type || 'text',
      case_insensitive: !!d.case_insensitive,
      keywords: keywords,
      forward_webhook: !!d.forward_webhook,
      reply_type: d.reply_type || 'text',
      reply_content: d.reply_content || '',
      reply_title: isCard ? String(d.reply_title || '').trim() : '',
      reply_description: isCard ? String(d.reply_description || '').trim() : '',
      reply_url: isCard ? String(d.reply_url || '').trim() : '',
      reply_btntxt: isCard ? String(d.reply_btntxt || '').trim() : '',
      cooldown_sec: Number(d.cooldown_sec),
      ai: {
        enabled: !isCard && !!d.ai_enabled,
        system_prompt: String(d.ai_system_prompt || '').trim(),
        knowledge_text: String(d.ai_knowledge_text || '').trim(),
        context_messages: Number(d.ai_context_messages),
        fallback_reply: String(d.ai_fallback_reply || '').trim()
      }
    };
  }

  /**
   * 挂载自动回复页面（列表或向导）。
   * 参数：view 为页面容器；ctx 为宿主提供的工具集合（api/esc/icon/toast/state 等）。
   * 返回值：Promise，渲染完成后结束。
   */
  async function mount(view, ctx) {
    var esc = ctx.esc;
    var icon = ctx.icon;
    var api = ctx.api;
    var toast = ctx.toast;
    var st = ctx.state.autoReply;
    if (!st.testMsgType) st.testMsgType = 'text';

    view.innerHTML = ctx.loadingHTML();
    var bots = [];
    try {
      var rb = await api('/api/admin/bots');
      bots = rb.bots || [];
    } catch (e) {
      console.error('加载机器人列表失败', e);
      view.innerHTML = ctx.errorHTML(e.message);
      return;
    }
    if (!bots.length) {
      view.innerHTML = '<div class="card"><div class="empty-state"><div class="empty-icon">' + icon('wizard', 22) + '</div><h3>还没有可用机器人</h3><p>请先到「机器人」页面添加并验证一个企业微信自建应用，再回来配置自动回复。</p><div class="mt-16"><a class="btn btn-primary" href="/bots" data-link>去添加机器人</a></div></div></div>';
      return;
    }
    var qBot = parseInt(ctx.queryParam('bot') || '0', 10) || 0;
    if (qBot) st.botId = qBot;
    var bot = bots.find(function (b) { return b.id === st.botId; }) || bots[0];
    st.botId = bot.id;

    var rules = [];
    var settings = { enabled: true, quiet_start: '', quiet_end: '', max_replies_per_hour_per_sender: 20 };
    try {
      var results = await Promise.all([
        api('/api/admin/bots/' + bot.id + '/keywords'),
        api('/api/admin/bots/' + bot.id + '/auto-reply-settings')
      ]);
      rules = results[0].rules || [];
      if (results[1].settings) settings = results[1].settings;
    } catch (e) {
      console.error('加载自动回复数据失败', e);
      view.innerHTML = ctx.errorHTML(e.message);
      return;
    }

    // 同一个页面内切换“规则列表”和“规则向导”，避免弹窗长表单。
    var goList = function () {
      st.mode = 'list';
      st.wizard = null;
      return mount(view, ctx);
    };
    var goWizard = function (rule, templateKey) {
      st.mode = 'wizard';
      st.wizard = makeWizard(bot.id, rule, templateKey);
      renderWizard();
      var title = view.querySelector('#ar-wiz-title');
      if (title) title.focus();
    };
    var startWizardForRule = function (rule) {
      st.mode = 'wizard';
      st.wizard = makeWizard(bot.id, rule, null);
      renderWizard();
    };

    /**
     * 渲染规则列表页：先解释作用与工作流程，再展示可折叠总设置、规则列表和匹配测试。
     * 参数：无；返回值：无。
     */
    function renderList() {
      var botSelect = '<label class="small muted ar-bot-pick" for="ar-bot-select">当前机器人 <select class="select" id="ar-bot-select">' +
        bots.map(function (b) {
          return '<option value="' + b.id + '"' + (b.id === bot.id ? ' selected' : '') + '>' + esc(b.name) + '（/' + esc(b.route_suffix) + '）</option>';
        }).join('') + '</select></label>';

      var settingsSummary = '自动回复总设置：' + (settings.enabled ? '已启用' : '已停用') +
        (settings.quiet_start && settings.quiet_end ? ' · 静默 ' + settings.quiet_start + '–' + settings.quiet_end : ' · 不设静默时段') +
        ' · 每位发送者每小时最多 ' + (Number(settings.max_replies_per_hour_per_sender) === 0 ? '不限' : esc(settings.max_replies_per_hour_per_sender)) + ' 条';

      var settingsHTML =
        '<details class="int-details ar-settings"' + (st.settingsOpen ? ' open' : '') + '>' +
        '<summary>' + esc(settingsSummary) + '（点开调整）</summary>' +
        '<div class="int-details-body">' +
        '<p class="hint">这些设置只对当前机器人生效。静默时段内不自动回复，但消息仍会存档并转发给后端；单人上限填 0 表示不限制。</p>' +
        '<div class="form-grid">' +
        '<div class="field"><label>总开关</label><label class="switch"><input type="checkbox" id="ar-enabled"' + (settings.enabled ? ' checked' : '') + '><span class="switch-track"></span><span>启用自动回复</span></label><p class="hint">关闭后所有规则暂时不生效，规则配置会保留。</p></div>' +
        '<div class="field"><label for="ar-max">每位发送者每小时最多回复条数（0 表示不限制）</label><input class="input mono" id="ar-max" inputmode="numeric" value="' + esc(settings.max_replies_per_hour_per_sender) + '"><p class="hint">防止同一个人连续刷屏。</p></div>' +
        '</div>' +
        '<div class="form-grid">' +
        '<div class="field"><label for="ar-quiet-start">静默开始时间（可选）</label><input class="input mono" id="ar-quiet-start" placeholder="例如 23:00" value="' + esc(settings.quiet_start || '') + '"><p class="hint">留空表示不启用静默时段。</p></div>' +
        '<div class="field"><label for="ar-quiet-end">静默结束时间（可选）</label><input class="input mono" id="ar-quiet-end" placeholder="例如 07:00" value="' + esc(settings.quiet_end || '') + '"><p class="hint">通常和开始时间成对填写，例如 23:00 到 07:00。</p></div>' +
        '</div>' +
        '<div class="form-actions"><button class="btn btn-soft" type="button" id="ar-save-settings">保存总设置</button></div>' +
        '</div></details>';

      var rulesHTML = '';
      if (rules.length === 0) {
        rulesHTML = '<div class="ar-empty">' +
          '<h3>还没有自动回复规则</h3>' +
          '<p>可以从下面的常用模板开始，系统会填入示例，再一步一步带你确认；也可以从空白规则开始自己填。</p>' +
          '<div class="ar-starter-grid">' +
          STARTERS.map(function (s) {
            return '<button type="button" class="ar-starter" data-ar-starter="' + s.key + '"><strong>' + esc(s.title) + '</strong><p>' + esc(s.desc) + '</p><em>' + esc(s.example) + ' →</em></button>';
          }).join('') +
          '<button type="button" class="ar-starter is-custom" data-ar-starter="custom"><strong>从头开始写一条</strong><p>不用模板，按向导一步步选择触发方式、填写关键词和回复内容。</p><em>空白规则 →</em></button>' +
          '</div></div>';
      } else {
        var rows = rules.map(function (r, idx) {
          var kws = r.match_type === 'all'
            ? '<span class="tag-chip">任意消息</span>'
            : (r.keywords || []).map(function (k) { return '<span class="tag-chip">' + esc(k) + '</span>'; }).join('');
          var meta = esc(MATCH_LABELS[r.match_type] || r.match_type) + ' · ' + esc(TRIGGER_LABELS[r.trigger_type || 'text'] || '仅文字消息');
          if (r.match_type !== 'regex' && r.match_type !== 'all') meta += r.case_insensitive ? ' · 忽略大小写' : ' · 区分大小写';
          meta += ' · 冷却 ' + esc(r.cooldown_sec) + ' 秒';
          if (r.forward_webhook === false) meta += ' · <span class="ar-warn-text">命中后不转发后端</span>';
          if (r.ai && r.ai.enabled) meta += ' · <span class="badge accent">AI 生成回复</span>';
          var statHTML = '<div class="small">命中 ' + (r.hit_count || 0) + ' 次</div>';
          if (r.last_hit_at) statHTML += '<div class="small muted">' + esc(ctx.fmtShort(r.last_hit_at)) + '</div>';
          if (r.last_reply_status === 'failed') statHTML += '<div class="small ar-danger-text">最近回复失败</div>';
          else if (r.last_reply_status === 'sent') statHTML += '<div class="small ar-ok-text">最近回复成功</div>';
          if (r.last_error) statHTML += '<div class="cell-ellipsis small muted" title="' + esc(r.last_error) + '">' + esc(r.last_error) + '</div>';
          var moveBtns = '<button class="btn btn-ghost btn-sm" type="button" data-rule-move-up="' + idx + '"' + (idx === 0 ? ' disabled' : '') + ' title="上移（更先匹配）">↑</button>' +
            '<button class="btn btn-ghost btn-sm" type="button" data-rule-move-down="' + idx + '"' + (idx === rules.length - 1 ? ' disabled' : '') + ' title="下移（更后匹配）">↓</button>';
          return '<tr>' +
            '<td class="td-nowrap" data-label="顺序"><span class="badge">' + esc(r.priority) + '</span><div class="mt-8" style="display:flex;gap:4px">' + moveBtns + '</div></td>' +
            '<td data-label="启用"><label class="switch" title="启用或停用这条规则"><input type="checkbox" data-rule-toggle="' + r.id + '"' + (r.enabled ? ' checked' : '') + '><span class="switch-track"></span></label></td>' +
            '<td data-label="规则"><strong>' + esc(r.name) + '</strong><div class="small muted">' + meta + '</div></td>' +
            '<td data-label="触发条件"><div class="tag-list">' + kws + '</div><div class="small muted mt-8">' + esc(ruleWhenText(r)) + '</div></td>' +
            '<td data-label="回复内容"><div class="small muted">' + esc(REPLY_LABELS[r.reply_type] || r.reply_type) + '</div><div class="cell-ellipsis rule-reply" title="' + esc(ruleReplySummary(r)) + '">' + esc(ruleReplySummary(r)) + '</div></td>' +
            '<td data-label="命中情况">' + statHTML + '</td>' +
            '<td class="td-nowrap" data-label="操作"><button class="btn btn-ghost btn-sm" type="button" data-rule-edit="' + r.id + '">编辑</button> ' +
            '<button class="btn btn-ghost btn-sm" type="button" data-rule-dup="' + r.id + '">复制</button> ' +
            '<button class="btn btn-danger btn-sm" type="button" data-rule-delete="' + r.id + '">删除</button></td>' +
            '</tr>';
        }).join('');
        rulesHTML = '<div class="table-wrap"><table class="ar-rules-table"><thead><tr><th>顺序</th><th>启用</th><th>规则</th><th>触发条件</th><th>回复内容</th><th>命中情况</th><th>操作</th></tr></thead><tbody>' + rows + '</tbody></table></div>';
      }

      var testMsgType = st.testMsgType || 'text';
      view.innerHTML =
        '<section class="int-page ar-page ar-list-page" aria-label="自动回复">' +
        '<div class="int-page-head"><div><h1>自动回复</h1>' +
        '<p class="int-lead">当有人在微信里给机器人发消息时，消息中转站可以按你设定的规则自动回一句话。自动回复不会取代消息存档，默认也不会影响后端 Webhook 转发。</p></div>' +
        '<div class="page-actions">' + botSelect +
        '<button class="btn btn-primary" type="button" id="ar-add">' + icon('plus', 16) + '添加自动回复规则</button></div></div>' +

        '<div class="card ar-howto">' +
        '<div class="card-head"><div><h3 class="card-title">它是怎么工作的</h3><p class="card-sub">记住这三步就够了：先收到消息，再按顺序找规则，最后自动回一条。</p></div>' +
        '<span class="badge">' + (settings.enabled ? '自动回复已启用' : '自动回复已停用') + '</span></div>' +
        '<ol class="ar-flow">' +
        '<li class="ar-flow-item"><span class="ar-flow-num">1</span><div><strong>收到微信消息</strong><p>有人给机器人发文字或图片，消息会先存档到「消息记录」。</p></div></li>' +
        '<li class="ar-flow-item"><span class="ar-flow-num">2</span><div><strong>按顺序匹配规则</strong><p>规则从上到下依次检查，第一条命中的规则生效；同一发送者在冷却时间内重复命中只回复一次。</p></div></li>' +
        '<li class="ar-flow-item"><span class="ar-flow-num">3</span><div><strong>自动回复并继续转发</strong><p>按规则回复给对方；默认仍会把原消息转发给你的后端 Webhook，可在规则里关闭转发。</p></div></li>' +
        '</ol>' +
        settingsHTML +
        '</div>' +

        '<div class="card ar-rules-card">' +
        '<div class="card-head"><div><h3 class="card-title">自动回复规则</h3><p class="card-sub">优先级数字越小越先匹配，也可以用上下按钮调整顺序；第一条命中即停止。</p></div>' +
        '<span class="badge">共 ' + rules.length + ' 条</span></div>' +
        rulesHTML +
        '</div>' +

        '<details class="int-details ar-test"' + (st.testOpen ? ' open' : '') + '>' +
        '<summary>试一条消息，看看会命中哪条规则（不会真的发送）</summary>' +
        '<div class="int-details-body">' +
        '<p class="hint">输入一条文本或模拟图片消息，只会检查已有的启用规则，不会真的发消息，也不影响冷却与统计。</p>' +
        '<div class="copy-row"><select class="select" id="ar-test-msgtype" style="max-width:130px"><option value="text"' + (testMsgType === 'text' ? ' selected' : '') + '>文本消息</option><option value="image"' + (testMsgType === 'image' ? ' selected' : '') + '>图片消息</option></select>' +
        '<input class="input" id="ar-test-text" placeholder="例如：帮助" value="' + esc(st.testText || '') + '"><button class="btn btn-soft" type="button" id="ar-test-btn">测试匹配</button></div>' +
        '<p class="hint">提示：推送到微信端时不支持显示 Markdown，回复建议使用纯文本与换行排版。</p>' +
        '<div id="ar-test-result" class="mt-12"></div>' +
        '</div></details>' +
        '</section>';

      var sel = view.querySelector('#ar-bot-select');
      if (sel) {
        sel.addEventListener('change', function () {
          st.botId = Number(sel.value);
          st.mode = 'list';
          st.wizard = null;
          mount(view, ctx);
        });
      }
      var settingsDetails = view.querySelector('.ar-settings');
      if (settingsDetails) settingsDetails.addEventListener('toggle', function () { st.settingsOpen = settingsDetails.open; });
      var testDetails = view.querySelector('.ar-test');
      if (testDetails) testDetails.addEventListener('toggle', function () { st.testOpen = testDetails.open; });

      var saveSettingsBtn = view.querySelector('#ar-save-settings');
      if (saveSettingsBtn) {
        saveSettingsBtn.addEventListener('click', async function () {
          var maxRaw = view.querySelector('#ar-max').value.trim();
          var maxVal = Number(maxRaw);
          if (maxRaw === '' || isNaN(maxVal) || maxVal < 0 || maxVal > 1000 || Math.floor(maxVal) !== maxVal) {
            toast('单人每小时上限应为 0～1000 的整数（0 表示不限制）', 'warn');
            return;
          }
          saveSettingsBtn.disabled = true;
          try {
            await api('/api/admin/bots/' + bot.id + '/auto-reply-settings', {
              method: 'PUT',
              body: {
                enabled: view.querySelector('#ar-enabled').checked,
                quiet_start: view.querySelector('#ar-quiet-start').value.trim(),
                quiet_end: view.querySelector('#ar-quiet-end').value.trim(),
                max_replies_per_hour_per_sender: maxVal
              }
            });
            toast('自动回复总设置已保存', 'ok');
            mount(view, ctx);
          } catch (e) {
            console.error('保存自动回复总设置失败', e);
            toast(e.message, 'err');
            saveSettingsBtn.disabled = false;
          }
        });
      }

      var addBtns = [view.querySelector('#ar-add'), view.querySelector('#ar-add-inline')];
      addBtns.forEach(function (btn) {
        if (!btn) return;
        btn.addEventListener('click', function () { goWizard(null, null); });
      });
      view.querySelectorAll('[data-ar-starter]').forEach(function (btn) {
        btn.addEventListener('click', function () {
          var key = btn.getAttribute('data-ar-starter');
          goWizard(null, key === 'custom' ? null : key);
        });
      });

      var testInput = view.querySelector('#ar-test-text');
      var testMsgTypeEl = view.querySelector('#ar-test-msgtype');
      var testBtn = view.querySelector('#ar-test-btn');
      if (testBtn && testInput && testMsgTypeEl) {
        testBtn.addEventListener('click', async function () {
          var msgTypeVal = testMsgTypeEl.value;
          var text = testInput.value.trim();
          if (!text && msgTypeVal !== 'image') { toast('请先输入要测试的文本', 'warn'); return; }
          st.testText = testInput.value;
          st.testMsgType = msgTypeVal;
          testBtn.disabled = true;
          try {
            var res = await api('/api/admin/bots/' + bot.id + '/keywords/test', { method: 'POST', body: { text: text, msg_type: msgTypeVal } });
            ctx.renderRuleTestResult(view.querySelector('#ar-test-result'), res);
          } catch (e) {
            console.error('测试自动回复规则失败', e);
            toast(e.message, 'err');
          } finally {
            testBtn.disabled = false;
          }
        });
        testInput.addEventListener('keydown', function (e) {
          if (e.key === 'Enter') { e.preventDefault(); testBtn.click(); }
        });
      }

      view.querySelectorAll('[data-rule-edit]').forEach(function (btn) {
        btn.addEventListener('click', function () {
          var id = Number(btn.getAttribute('data-rule-edit'));
          var target = rules.find(function (x) { return x.id === id; });
          if (target) startWizardForRule(target);
        });
      });
      view.querySelectorAll('[data-rule-toggle]').forEach(function (input) {
        input.addEventListener('change', async function () {
          var id = Number(input.getAttribute('data-rule-toggle'));
          input.disabled = true;
          try {
            await api('/api/admin/keywords/' + id, { method: 'PUT', body: { enabled: input.checked } });
            toast(input.checked ? '规则已启用' : '规则已停用', 'ok');
            mount(view, ctx);
          } catch (e) {
            console.error('切换规则启用状态失败', e);
            input.checked = !input.checked;
            input.disabled = false;
            toast(e.message, 'err');
          }
        });
      });
      view.querySelectorAll('[data-rule-dup]').forEach(function (btn) {
        btn.addEventListener('click', async function () {
          var id = Number(btn.getAttribute('data-rule-dup'));
          btn.disabled = true;
          try {
            await api('/api/admin/keywords/' + id + '/duplicate', { method: 'POST' });
            toast('规则已复制（新规则名称带「副本」）', 'ok');
            mount(view, ctx);
          } catch (e) {
            console.error('复制规则失败', e);
            toast(e.message, 'err');
            btn.disabled = false;
          }
        });
      });
      // 上移 / 下移：只交换两条规则的优先级数值，保持整数优先级且不小于 0。
      view.querySelectorAll('[data-rule-move-up], [data-rule-move-down]').forEach(function (btn) {
        btn.addEventListener('click', async function () {
          var up = btn.hasAttribute('data-rule-move-up');
          var idx = Number(btn.getAttribute(up ? 'data-rule-move-up' : 'data-rule-move-down'));
          var otherIdx = up ? idx - 1 : idx + 1;
          if (otherIdx < 0 || otherIdx >= rules.length) return;
          var a = rules[idx];
          var b = rules[otherIdx];
          var pa = a.priority;
          var pb = b.priority;
          var updates = [];
          if (up) {
            if (pa > pb) updates.push([a.id, pb], [b.id, pa]);
            else if (pb > 0) updates.push([a.id, pb - 1], [b.id, pb]);
            else updates.push([a.id, 0], [b.id, 1]);
          } else {
            if (pa < pb) updates.push([a.id, pb], [b.id, pa]);
            else updates.push([a.id, pb + 1]);
          }
          btn.disabled = true;
          try {
            for (var i = 0; i < updates.length; i++) {
              await api('/api/admin/keywords/' + updates[i][0], { method: 'PUT', body: { priority: updates[i][1] } });
            }
            mount(view, ctx);
          } catch (e) {
            console.error('调整规则顺序失败', e);
            toast(e.message, 'err');
            btn.disabled = false;
          }
        });
      });
      view.querySelectorAll('[data-rule-delete]').forEach(function (btn) {
        btn.addEventListener('click', async function () {
          var id = Number(btn.getAttribute('data-rule-delete'));
          var target = rules.find(function (x) { return x.id === id; });
          if (!target) return;
          var ok = await ctx.confirmDialog({ title: '删除规则「' + target.name + '」？', message: '删除后命中的消息不再自动回复，历史消息记录不受影响。', confirmText: '删除规则', danger: true });
          if (!ok) return;
          try {
            await api('/api/admin/keywords/' + id, { method: 'DELETE' });
            toast('规则已删除', 'ok');
            mount(view, ctx);
          } catch (e) {
            console.error('删除规则失败', e);
            toast(e.message, 'err');
          }
        });
      });
    }

    /**
     * 渲染向导当前步骤。每一步只展示与当前决定相关的内容，并保留数据到 state 中。
     * 参数：无；返回值：无。
     */
    function renderWizard() {
      var w = st.wizard;
      if (!w) { goList(); return; }
      var step = w.step;
      var progressHTML = '<ol class="int-progress ar-wizard-progress" aria-label="规则配置进度">' + WIZARD_STEPS.map(function (label, i) {
        var n = i + 1;
        var done = n < step || n < w.maxStep;
        var cls = 'int-progress-step' + (n === step ? ' is-current' : (done ? ' is-done' : ''));
        var clickable = n <= w.maxStep;
        return '<li class="' + cls + '"' + (n === step ? ' aria-current="step"' : '') + '><button type="button" class="int-progress-btn" data-wiz-step="' + n + '"' + (clickable ? '' : ' disabled') + ' title="' + (clickable ? '跳到第 ' + n + ' 步' : '先完成前面的步骤') + '">' +
          '<span class="int-progress-num">' + (done && n !== step ? icon('check', 12) : String(n)) + '</span><span class="int-progress-label">' + esc(label) + '</span></button></li>';
      }).join('') + '</ol>';

      var noticeHTML = '';
      if (w.error) {
        noticeHTML = '<div class="int-result is-danger" role="alert"><strong>还不能继续</strong><p>' + esc(w.error) + '</p></div>';
      } else if (w.notice) {
        noticeHTML = '<div class="int-result is-info"><p>' + esc(w.notice) + '</p></div>';
      }

      view.innerHTML =
        '<section class="int-page ar-page ar-wizard-page" aria-label="添加自动回复规则">' +
        '<div class="int-page-head"><div><h1 id="ar-wiz-title" tabindex="-1">' + (w.isEdit ? '编辑自动回复规则' : '添加自动回复规则') + '</h1>' +
        '<p class="int-lead">机器人「' + esc(bot.name) + '」· 一次只做一步，跟着选完 4 步就能保存。不确定的地方保持默认即可。</p></div>' +
        '<div class="page-actions"><button class="btn btn-quiet btn-sm" type="button" id="ar-wiz-back">返回规则列表</button></div></div>' +
        progressHTML +
        '<div class="card int-focus ar-wizard-card">' +
        '<div class="int-eyebrow">第 ' + step + ' 步，共 4 步 · ' + esc(WIZARD_STEPS[step - 1]) + '</div>' +
        wizardStepBody(step, w, bot) +
        noticeHTML +
        '<div class="int-actions">' +
        (step > 1 ? '<button class="btn btn-ghost" type="button" id="ar-wiz-prev">' + icon('arrowLeft', 15) + '上一步</button>' : '<span></span>') +
        '<span class="int-spacer"></span>' +
        (step < 4
          ? '<button class="btn btn-primary btn-lg" type="button" id="ar-wiz-next">下一步 ' + icon('arrowRight', 16) + '</button>'
          : '<button class="btn btn-primary btn-lg" type="button" id="ar-wiz-save"' + (w.busy ? ' disabled' : '') + '>' + icon('check', 16) + (w.busy ? '保存中…' : (w.isEdit ? '保存修改' : '保存规则')) + '</button>') +
        '</div></div></section>';

      var card = view.querySelector('.ar-wizard-card');
      bindWizardFieldEvents(card, w, renderWizard);

      // 第一步：点击匹配方式卡片即选中，不需要额外下拉框。
      card.querySelectorAll('[data-wiz-match]').forEach(function (btn) {
        btn.addEventListener('click', function () {
          syncWizardFields(card, w);
          w.data.match_type = btn.getAttribute('data-wiz-match');
          w.error = '';
          w.notice = '';
          renderWizard();
        });
      });

      // 第三步：套用回复模板。
      card.querySelectorAll('[data-wiz-template]').forEach(function (btn) {
        btn.addEventListener('click', function () {
          syncWizardFields(card, w);
          var key = btn.getAttribute('data-wiz-template');
          if (REPLY_TEMPLATES[key]) {
            applyReplyTemplate(w.data, REPLY_TEMPLATES[key]);
            w.error = '';
            toast('已套用回复模板，可以继续修改内容', 'ok');
            renderWizard();
          }
        });
      });

      // 第三步：插入模板变量到最近聚焦的回复输入框。
      card.querySelectorAll('[data-wiz-var]').forEach(function (btn) {
        btn.addEventListener('click', function () {
          syncWizardFields(card, w);
          var token = btn.getAttribute('data-wiz-var');
          var key = w.lastFieldKey || 'reply_content';
          var el = card.querySelector('[data-wiz-field="' + key + '"]');
          if (!el) { key = 'reply_content'; el = card.querySelector('[data-wiz-field="reply_content"]'); }
          if (!el) return;
          var start = el.selectionStart != null ? el.selectionStart : el.value.length;
          var end = el.selectionEnd != null ? el.selectionEnd : el.value.length;
          el.value = el.value.slice(0, start) + token + el.value.slice(end);
          el.focus();
          if (el.selectionStart != null) el.selectionStart = el.selectionEnd = start + token.length;
          w.data[key] = el.value;
          updateReplyBytesHint(card, w);
        });
      });

      // 进度条只允许回到已经走过的步骤，避免跳过必填内容。
      card.querySelectorAll('[data-wiz-step]').forEach(function (btn) {
        btn.addEventListener('click', function () {
          if (btn.disabled) return;
          var n = Number(btn.getAttribute('data-wiz-step'));
          if (!n || n === w.step) return;
          syncWizardFields(card, w);
          w.step = n;
          w.error = '';
          w.notice = '';
          renderWizard();
        });
      });

      var prevBtn = view.querySelector('#ar-wiz-prev');
      if (prevBtn) {
        prevBtn.addEventListener('click', function () {
          syncWizardFields(card, w);
          if (w.step > 1) w.step--;
          w.error = '';
          w.notice = '';
          renderWizard();
        });
      }
      var nextBtn = view.querySelector('#ar-wiz-next');
      if (nextBtn) {
        nextBtn.addEventListener('click', function () {
          syncWizardFields(card, w);
          var err = validateWizardStep(w, w.step);
          if (err) { w.error = err; w.notice = ''; renderWizard(); return; }
          w.error = '';
          w.notice = '';
          if (w.step < 4) {
            w.step++;
            if (w.step > w.maxStep) w.maxStep = w.step;
            if (w.step === 4 && !String(w.data.name || '').trim()) w.data.name = suggestRuleName(w.data);
          }
          renderWizard();
          var title = view.querySelector('#ar-wiz-title');
          if (title) title.focus();
        });
      }
      var saveBtn = view.querySelector('#ar-wiz-save');
      if (saveBtn) {
        saveBtn.addEventListener('click', async function () {
          syncWizardFields(card, w);
          for (var s = 2; s <= 4; s++) {
            var err = validateWizardStep(w, s);
            if (err) {
              w.step = s;
              w.error = err;
              w.notice = '';
              renderWizard();
              return;
            }
          }
          if (!String(w.data.name || '').trim()) w.data.name = suggestRuleName(w.data);
          w.busy = true;
          w.error = '';
          saveBtn.disabled = true;
          try {
            var payload = buildRulePayload(w);
            if (w.isEdit) {
              await api('/api/admin/keywords/' + w.ruleId, { method: 'PUT', body: payload });
              toast('规则已更新', 'ok');
            } else {
              await api('/api/admin/bots/' + bot.id + '/keywords', { method: 'POST', body: payload });
              toast('规则已创建', 'ok');
            }
            st.mode = 'list';
            st.wizard = null;
            mount(view, ctx);
          } catch (e) {
            console.error('保存自动回复规则失败', e);
            w.busy = false;
            w.error = e.message || '保存失败，请稍后重试';
            toast(w.error, 'err');
            renderWizard();
          }
        });
      }
      var backBtn = view.querySelector('#ar-wiz-back');
      if (backBtn) {
        backBtn.addEventListener('click', async function () {
          syncWizardFields(card, w);
          var dirty = JSON.stringify(w.data) !== w.snapshot;
          if (dirty) {
            var ok = await ctx.confirmDialog({ title: '放弃正在编辑的规则？', message: '还没保存的内容不会保留。', confirmText: '放弃编辑', danger: true });
            if (!ok) return;
          }
          goList();
        });
      }
    }

    /**
     * 生成向导某一步的主体 HTML。
     * 参数：step 为步骤编号；w 为向导状态；bot 为当前机器人。
     * 返回值：HTML 字符串。
     */
    function wizardStepBody(step, w, bot) {
      var d = w.data;
      if (step === 1) {
        var choices = MATCH_CHOICES.map(function (c) {
          var selected = d.match_type === c.value;
          return '<button type="button" class="ar-choice' + (selected ? ' is-selected' : '') + '" data-wiz-match="' + c.value + '" role="radio" aria-checked="' + (selected ? 'true' : 'false') + '">' +
            '<strong>' + esc(c.title) + '</strong><p>' + esc(c.desc) + '</p><em>例如：' + esc(c.example) + '</em></button>';
        }).join('');
        return '<h2>这条规则什么时候回复？</h2>' +
          '<p class="int-desc">先决定怎样才算“命中”。不确定就选第一个「消息里出现关键词」，选好后点下一步。</p>' +
          '<div class="ar-choice-grid" role="radiogroup" aria-label="匹配方式">' + choices + '</div>';
      }
      if (step === 2) {
        var matchLabel = MATCH_LABELS[d.match_type] || d.match_type;
        var isAll = d.match_type === 'all';
        var kwBlock = '';
        if (isAll) {
          kwBlock = '<div class="int-result is-info"><strong>不需要填写关键词</strong><p>上一步选了「任何消息都回复」，所以任何符合消息类型的消息都会命中。建议把这条规则的优先级数字调大一些，放在其他规则后面。</p></div>';
        } else {
          var isRegex = d.match_type === 'regex';
          var label = (isRegex ? '正则表达式' : '触发关键词') + '（每行一个，最多 ' + MAX_KEYWORDS + ' 个）';
          var placeholder = isRegex ? '例如：订单(\\d+)' : (d.match_type === 'exact' ? '例如：收到\n好的\nok' : (d.match_type === 'prefix' ? '例如：查询\n状态' : '例如：帮助\nhelp\n菜单'));
          var hint = isRegex
            ? '使用 Go RE2 语法（线性时间，支持捕获组）；每行一个，单个不超过 300 字节。不懂正则可以先返回上一步换「包含关键词」。'
            : (d.match_type === 'exact' ? '只有对方整条消息和其中一个关键词完全一致才会命中；不区分多余空格和标点。' : (d.match_type === 'prefix' ? '对方消息以其中一个关键词开头就会命中。' : '只要对方消息里包含其中一个关键词就会命中，不要求整句相同。'));
          kwBlock =
            '<div class="field"><label for="ar-wiz-keywords">' + esc(label) + '</label>' +
            '<textarea class="textarea mono" id="ar-wiz-keywords" data-wiz-field="keywordsText" rows="4" placeholder="' + esc(placeholder) + '">' + esc(d.keywordsText || '') + '</textarea>' +
            '<p class="hint">' + esc(hint) + '</p></div>' +
            (isRegex ? '' : '<div class="field"><label class="switch"><input type="checkbox" data-wiz-field="case_insensitive"' + (d.case_insensitive ? ' checked' : '') + '><span class="switch-track"></span><span>忽略英文大小写</span></label><p class="hint">开启后，填「help」也能命中「HELP」。</p></div>');
        }
        return '<h2>什么消息算命中？</h2>' +
          '<p class="int-desc">当前匹配方式是「' + esc(matchLabel) + '」。' + esc(isAll ? '不需要关键词，只确认要检查哪种消息。' : '把能触发回复的字词填进去。') + '</p>' +
          kwBlock +
          '<div class="field"><label for="ar-wiz-trigger">什么时候检查这条规则？</label>' +
          '<select class="select" id="ar-wiz-trigger" data-wiz-field="trigger_type">' +
          ['text', 'image', 'any'].map(function (v) { return '<option value="' + v + '"' + ((d.trigger_type || 'text') === v ? ' selected' : '') + '>' + esc(TRIGGER_LABELS[v]) + '</option>'; }).join('') +
          '</select><p class="hint">通常保持「仅文字消息」。如果选图片消息，关键词匹配会把图片当作「[图片]」来处理。</p></div>';
      }
      if (step === 3) {
        var replyType = d.reply_type || 'text';
        var isCard = replyType === 'textcard';
        var templateBtns = Object.keys(REPLY_TEMPLATES).map(function (key) {
          return '<button type="button" class="btn btn-ghost btn-sm" data-wiz-template="' + key + '">' + esc(REPLY_TEMPLATES[key].name) + '</button>';
        }).join('');
        var varTokens = ['{{content}}', '{{sender}}', '{{date}}', '{{time}}', '{{match0}}', '{{match1}}', '{{match2}}'];
        var varBtns = varTokens.map(function (v) {
          return '<button class="btn btn-ghost btn-sm" type="button" data-wiz-var="' + esc(v) + '">' + esc(v) + '</button>';
        }).join('');
        var contentFields = isCard
          ? '<div class="form-grid"><div class="field"><label for="ar-wiz-card-title">卡片标题（必填）</label><input class="input" id="ar-wiz-card-title" data-wiz-field="reply_title" maxlength="128" placeholder="例如：告警通知" value="' + esc(d.reply_title || '') + '"></div>' +
            '<div class="field"><label for="ar-wiz-card-url">点击后跳转的链接（必填）</label><input class="input mono" id="ar-wiz-card-url" data-wiz-field="reply_url" maxlength="2048" placeholder="https://example.com/detail" value="' + esc(d.reply_url || '') + '"></div></div>' +
            '<div class="field"><label for="ar-wiz-card-desc">卡片描述（可选）</label><textarea class="textarea" id="ar-wiz-card-desc" data-wiz-field="reply_description" rows="2" maxlength="512" placeholder="展示在标题下方的说明文字">' + esc(d.reply_description || '') + '</textarea></div>' +
            '<div class="field" style="max-width:220px"><label for="ar-wiz-card-btn">按钮文字（最多 4 字，默认「详情」）</label><input class="input" id="ar-wiz-card-btn" data-wiz-field="reply_btntxt" maxlength="4" placeholder="详情" value="' + esc(d.reply_btntxt || '') + '"></div>'
          : '<div class="field"><label for="ar-wiz-reply-content">回复内容（命中后对方会收到这段话）</label>' +
            '<textarea class="textarea" id="ar-wiz-reply-content" data-wiz-field="reply_content" rows="5" placeholder="例如：已收到，我们会尽快处理。">' + esc(d.reply_content || '') + '</textarea>' +
            '<p class="hint" id="ar-wiz-reply-hint"></p></div>';
        var aiPanel = '';
        if (!isCard && d.ai_enabled) {
          aiPanel =
            '<div class="field"><label for="ar-wiz-ai-prompt">AI 回答要求（可选）</label><textarea class="textarea" id="ar-wiz-ai-prompt" data-wiz-field="ai_system_prompt" rows="2" maxlength="4000" placeholder="例如：你是企业微信客服助理，请用中文简洁回答，不要编造不知道的信息。">' + esc(d.ai_system_prompt || '') + '</textarea><p class="hint">留空会使用默认的简洁客服提示词。</p></div>' +
            '<div class="field"><label for="ar-wiz-ai-knowledge">参考知识 / 常见问题（可选，最多 8000 字）</label><textarea class="textarea" id="ar-wiz-ai-knowledge" data-wiz-field="ai_knowledge_text" rows="3" maxlength="8000" placeholder="把退款政策、常见问题答案、产品说明贴在这里，AI 回答时会参考。">' + esc(d.ai_knowledge_text || '') + '</textarea></div>' +
            '<div class="form-grid"><div class="field"><label for="ar-wiz-ai-context">附带最近几条对话（0～20，0 表示只看当前消息）</label><input class="input mono" id="ar-wiz-ai-context" data-wiz-field="ai_context_messages" inputmode="numeric" value="' + esc(d.ai_context_messages) + '"></div>' +
            '<div class="field"><label for="ar-wiz-ai-fallback">AI 暂时不可用时的备用回复（可选）</label><textarea class="textarea" id="ar-wiz-ai-fallback" data-wiz-field="ai_fallback_reply" rows="2" maxlength="2048" placeholder="例如：抱歉，智能助手暂时不可用，请稍后再试。">' + esc(d.ai_fallback_reply || '') + '</textarea><p class="hint">留空则发送上面的静态回复内容。</p></div></div>' +
            '<p class="hint">AI 总开关、每日额度和超时在「系统设置 → AI 辅助」中统一配置；调用失败时只会发送备用回复或静态回复，不会把错误信息发给微信用户。</p>';
        }
        var aiSection;
        if (isCard) {
          aiSection = '<details class="int-details"><summary>高级：AI 生成回复（链接卡片不支持）</summary><div class="int-details-body"><p class="hint">链接卡片类型的规则不能使用 AI 生成回复；如果需要 AI 回复，请把上方的回复形式改成「文本」或「Markdown」。</p></div></details>';
        } else {
          aiSection = '<details class="int-details"' + (d.ai_enabled ? ' open' : '') + '><summary>高级：让 AI 根据知识库生成回复（可选）</summary><div class="int-details-body">' +
            '<label class="switch"><input type="checkbox" data-wiz-field="ai_enabled"' + (d.ai_enabled ? ' checked' : '') + '><span class="switch-track"></span><span>启用 AI 生成回复</span></label>' +
            '<p class="hint">开启后，命中这条规则时会把对方消息、参考知识和近期对话交给 AI 生成回复；上面的静态回复会作为兜底。需要先在「系统设置 → AI 辅助」中启用并同意。</p>' +
            aiPanel + '</div></details>';
        }
        return '<h2>命中后回复什么？</h2>' +
          '<p class="int-desc">对方命中后，会在微信里收到下面这条消息。可以先套用常用模板，再按自己的需要修改。</p>' +
          '<div class="ar-template-row"><span class="small muted">套用模板：</span>' + templateBtns + '</div>' +
          '<div class="field"><label for="ar-wiz-reply-type">回复形式</label><select class="select" id="ar-wiz-reply-type" data-wiz-field="reply_type">' +
          ['text', 'markdown', 'textcard'].map(function (v) { return '<option value="' + v + '"' + (replyType === v ? ' selected' : '') + '>' + esc(REPLY_LABELS[v]) + (v === 'text' ? '（推荐）' : '') + '</option>'; }).join('') +
          '</select><p class="hint">' + (replyType === 'markdown' ? '提醒：推送到微信端时不支持显示 Markdown，可能提示消息格式不支持；建议改为纯文本 + 换行排版。' : (isCard ? '链接卡片会显示标题、描述和跳转按钮，适合把用户引导到网页。' : '纯文本兼容性最好，支持换行和空格排版。')) + '</p></div>' +
          contentFields +
          (isCard ? '' : '<details class="int-details"><summary>高级：插入变量（可选）</summary><div class="int-details-body"><div class="flex gap-8 wrap">' + varBtns + '</div><p class="hint">可用变量：{{content}} 对方原文、{{sender}} 发送者、{{date}}/{{time}} 当前日期时间、{{match0}}～{{match9}} 匹配结果与正则捕获组。点击按钮会插入到刚才编辑的回复输入框。</p></div></details>') +
          aiSection;
      }
      // 第 4 步：确认与保存。
      var isCardSummary = d.reply_type === 'textcard';
      var keywords = d.match_type === 'all' ? [] : parseKeywords(d.keywordsText);
      var kwTags = d.match_type === 'all' ? '<span class="tag-chip">任意消息</span>' : keywords.map(function (k) { return '<span class="tag-chip">' + esc(k) + '</span>'; }).join('');
      var summaryHTML = '<div class="ar-summary">' +
        '<div class="int-manage-kv">' +
        '<span>机器人</span><strong>' + esc(bot.name) + '（/' + esc(bot.route_suffix) + '）</strong>' +
        '<span>何时回复</span><strong>' + esc(MATCH_LABELS[d.match_type] || d.match_type) + ' · ' + esc(TRIGGER_LABELS[d.trigger_type || 'text'] || '仅文字消息') + '</strong>' +
        '<span>触发条件</span><strong><span class="tag-list">' + kwTags + '</span></strong>' +
        '<span>回复内容</span><strong>' + esc(ruleReplySummary(d)) + '</strong>' +
        '<span>回复形式</span><strong>' + esc(REPLY_LABELS[d.reply_type] || d.reply_type) + (d.ai_enabled && !isCardSummary ? ' + AI 生成' : '') + '</strong>' +
        '<span>冷却时间</span><strong>' + esc(d.cooldown_sec) + ' 秒（同一人重复命中只回复一次）</strong>' +
        '<span>后端转发</span><strong>' + (d.forward_webhook ? '命中后仍转发给后端 Webhook' : '命中后不再转发给后端') + '</strong>' +
        '</div></div>';
      return '<h2>确认并保存</h2>' +
        '<p class="int-desc">检查一下这条规则是否符合预期。规则名称只用于后台辨认，不会发给微信用户。</p>' +
        summaryHTML +
        '<div class="field"><label for="ar-wiz-name">规则名称</label><input class="input" id="ar-wiz-name" data-wiz-field="name" maxlength="60" placeholder="例如：帮助菜单" value="' + esc(d.name || '') + '"><p class="hint">建议起一个一眼能看懂的名字，例如「帮助菜单」「收到确认」。</p></div>' +
        '<div class="ar-option-list">' +
        '<label class="switch"><input type="checkbox" data-wiz-field="enabled"' + (d.enabled ? ' checked' : '') + '><span class="switch-track"></span><span>启用这条规则</span></label>' +
        '<p class="hint">关闭后会保存规则但不自动回复，之后可以在列表里随时重新启用。</p>' +
        '<label class="switch"><input type="checkbox" data-wiz-field="forward_webhook"' + (d.forward_webhook ? ' checked' : '') + '><span class="switch-track"></span><span>命中后仍把原消息转发给后端 Webhook</span></label>' +
        '<p class="hint">保持开启时，自动回复和后端通知同时生效；关闭后，命中这条规则的消息只自动回复，不再转发给后端。</p>' +
        '</div>' +
        '<div class="form-grid">' +
        '<div class="field"><label for="ar-wiz-cooldown">冷却时间（秒）</label><input class="input mono" id="ar-wiz-cooldown" data-wiz-field="cooldown_sec" inputmode="numeric" value="' + esc(d.cooldown_sec) + '"><p class="hint">同一个发送者在冷却时间内重复命中，只回复一次，避免刷屏；填 0 表示不限制。</p></div>' +
        '</div>' +
        '<details class="int-details"><summary>高级：优先级（默认 100，通常不用改）</summary><div class="int-details-body">' +
        '<div class="field"><label for="ar-wiz-priority">优先级（数字越小越先匹配，0～10000）</label><input class="input mono" id="ar-wiz-priority" data-wiz-field="priority" inputmode="numeric" value="' + esc(d.priority) + '"><p class="hint">保存后也可以在规则列表里用 ↑ / ↓ 调整顺序，不需要手动记数字。</p></div>' +
        '</div></details>';
    }

    if (st.mode === 'wizard' && st.wizard && st.wizard.botId === bot.id) renderWizard();
    else renderList();
  }

  root.WCAutoReply = { mount: mount };
})(typeof window !== 'undefined' ? window : null);
; /* 消息中转站管理后台前端逻辑（原生 JS，由 scripts/build_frontend.py 统一打包并生成内容哈希）。 */
(function () {
  'use strict';

  var appEl = document.getElementById('app');
  var toastsEl = document.getElementById('toasts');
  var state = {
    user: null,
    cleanup: [],
    wizard: { botId: null, step: null, status: null, secret: null },
    integrations: { botId: null, sendkey: null, extraSendKey: null, webhookSecret: null, lastToken: null },
    messages: { direction: '', q: '', from: '', to: '', botId: '', type: '', source: '', hasMedia: false, page: 1, size: 20, items: [], total: 0 },
    sendBotId: null,
    autoReply: { botId: null, testText: '', testMsgType: 'text', mode: 'list', wizard: null },
    modal: null
  };

  /* ---------------- 工具函数 ---------------- */

  function esc(v) {
    return String(v === undefined || v === null ? '' : v)
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;')
      .replace(/'/g, '&#39;');
  }

  function fmtTime(iso) {
    if (!iso) return '—';
    var d = new Date(iso);
    if (isNaN(d.getTime())) return String(iso);
    return d.toLocaleString('zh-CN', { hour12: false, year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit' });
  }

  function fmtShort(iso) {
    if (!iso) return '—';
    var d = new Date(iso);
    if (isNaN(d.getTime())) return String(iso);
    return d.toLocaleString('zh-CN', { hour12: false, month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' });
  }

  /* 读取当前 URL 查询参数（如 ?bot=2）。 */
  function queryParam(name) {
    try {
      return new URLSearchParams(location.search).get(name) || '';
    } catch (e) {
      return '';
    }
  }

  /* 生成机器人相关接口路径：有 botId 时走 /api/admin/bots/{id}{suffix}，否则回退 v1 默认机器人路径。 */
  function botPath(botId, suffix) {
    if (botId) return '/api/admin/bots/' + botId + (suffix || '');
    return '/api/admin/bot' + (suffix || '');
  }

  /* 生成 webhook 配置接口路径：v1 与多机器人路径前缀不同。 */
  function webhookPath(botId, suffix) {
    if (botId) return '/api/admin/bots/' + botId + '/webhook' + (suffix || '');
    return '/api/admin/webhook' + (suffix || '');
  }

  /* 当前向导对应的机器人 ID：优先 URL ?bot=，其次用状态响应里的机器人自身 ID 来拼接口路径。 */
  function wizardBotId() {
    if (state.wizard.botId) return state.wizard.botId;
    if (state.wizard.status && state.wizard.status.bot) return state.wizard.status.bot.id;
    return 0;
  }

  /* 配置向导步骤进度在 sessionStorage 中的键：默认机器人沿用旧键，其他机器人按 ID 隔离。 */
  function wizardStepKey() {
    return state.wizard.botId ? 'wn_wizard_step_bot_' + state.wizard.botId : 'wn_wizard_step';
  }

  var ICONS = {
    home: '<path d="M3 10.5 12 3l9 7.5"/><path d="M5 9.5V21h14V9.5"/><path d="M9.5 21v-6h5v6"/>',
    wizard: '<path d="M12 3v3M12 18v3M3 12h3M18 12h3M5.6 5.6l2.1 2.1M16.3 16.3l2.1 2.1M18.4 5.6l-2.1 2.1M7.7 16.3l-2.1 2.1"/><circle cx="12" cy="12" r="3.2"/>',
    send: '<path d="M21.5 2.5 10.8 13.2"/><path d="M21.5 2.5 14.8 21l-4-7.8-7.8-4z"/>',
    chat: '<path d="M21 12a8.5 8.5 0 0 1-8.5 8.5H5l-2.5 2v-4.2A8.5 8.5 0 1 1 21 12z"/><path d="M8 11h8M8 14.5h5"/>',
    plug: '<path d="M9 2v5M15 2v5"/><path d="M6 7h12v4a6 6 0 0 1-12 0z"/><path d="M12 17v5"/>',
    users: '<circle cx="9" cy="8" r="3.2"/><path d="M2.8 20a6.2 6.2 0 0 1 12.4 0"/><circle cx="17" cy="9" r="2.5"/><path d="M16 14.5a5.3 5.3 0 0 1 5 5.5"/>',
    settings: '<path d="M4 7h9M17 7h3M4 17h3M11 17h9"/><circle cx="15" cy="7" r="2"/><circle cx="9" cy="17" r="2"/>',
    logout: '<path d="M10 4H5a2 2 0 0 0-2 2v12a2 2 0 0 0 2 2h5"/><path d="M15 8l4 4-4 4M19 12H9"/>',
    copy: '<rect x="9" y="9" width="11" height="11" rx="2.5"/><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"/>',
    check: '<path d="M4.5 12.5 9.5 17.5 19.5 6.5"/>',
    warning: '<path d="M12 3 2.5 20h19z"/><path d="M12 9v5M12 17.2v.3"/>',
    info: '<circle cx="12" cy="12" r="9"/><path d="M12 11v5M12 7.8v.3"/>',
    arrowRight: '<path d="M4 12h16M14 6l6 6-6 6"/>',
    arrowLeft: '<path d="M20 12H4M10 6l-6 6 6 6"/>',
    refresh: '<path d="M20 11a8 8 0 1 0-2.3 5.7"/><path d="M20 4v7h-7"/>',
    plus: '<path d="M12 5v14M5 12h14"/>',
    trash: '<path d="M4 7h16M9 7V4h6v3M6.5 7l1 13h9l1-13"/><path d="M10 11v5M14 11v5"/>',
    shield: '<path d="M12 3 4.5 6v6c0 4.5 3.1 7.6 7.5 9 4.4-1.4 7.5-4.5 7.5-9V6z"/><path d="M9 12l2.2 2.2L15.5 10"/>',
    key: '<circle cx="8" cy="15" r="4"/><path d="M11 12l9-9M16.5 6.5l3 3M14 9l2 2"/>',
    menu: '<path d="M4 7h16M4 12h16M4 17h16"/>',
    close: '<path d="M6 6l12 12M18 6 6 18"/>',
    eye: '<path d="M2.5 12S6 5.5 12 5.5 21.5 12 21.5 12 18 18.5 12 18.5 2.5 12 2.5 12z"/><circle cx="12" cy="12" r="3"/>',
    eyeOff: '<path d="M3 3l18 18"/><path d="M10.6 6.1A9.6 9.6 0 0 1 12 6c6 0 9.5 6 9.5 6a16 16 0 0 1-2.4 3.2M6.2 6.7A16.5 16.5 0 0 0 2.5 12S6 18 12 18a9 9 0 0 0 3.5-.7"/><path d="M9.9 9.9a3 3 0 0 0 4.2 4.2"/>',
    search: '<circle cx="11" cy="11" r="7"/><path d="M20 20l-3.2-3.2"/>',
    clock: '<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3 2"/>',
    inbox: '<path d="M3 13l3-8h12l3 8v6H3z"/><path d="M3 13h5l1.5 3h5L16 13h5"/>',
    external: '<path d="M14 4h6v6M20 4l-9 9M18 14v5a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7a2 2 0 0 1 2-2h5"/>',
    lock: '<rect x="5" y="10" width="14" height="11" rx="2.5"/><path d="M8 10V7a4 4 0 0 1 8 0v3"/>',
    palette: '<path d="M12 3a9 9 0 1 0 0 18h1.4a2.1 2.1 0 0 0 1.6-3.5 1.9 1.9 0 0 1 1.4-3.2H19a2 2 0 0 0 2-2A9.4 9.4 0 0 0 12 3z"/><circle cx="8" cy="11" r="1.2" fill="currentColor" stroke="none"/><circle cx="12" cy="7.8" r="1.2" fill="currentColor" stroke="none"/><circle cx="15.8" cy="10.2" r="1.2" fill="currentColor" stroke="none"/>',
    install: '<path d="M12 3v12"/><path d="M7.5 10.5 12 15l4.5-4.5"/><path d="M5 20h14"/>'
  };

  function icon(name, size) {
    var s = size || 18;
    return '<svg class="icon" width="' + s + '" height="' + s + '" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">' + (ICONS[name] || '') + '</svg>';
  }

  function toast(msg, type) {
    var el = document.createElement('div');
    el.className = 'toast ' + (type || 'ok');
    el.innerHTML = icon(type === 'err' ? 'warning' : (type === 'warn' ? 'warning' : 'check'), 16) + '<span>' + esc(msg) + '</span>';
    toastsEl.appendChild(el);
    setTimeout(function () {
      el.style.transition = 'opacity .2s ease, transform .2s ease';
      el.style.opacity = '0';
      el.style.transform = 'translateY(-4px)';
      setTimeout(function () { if (el.parentNode) el.parentNode.removeChild(el); }, 220);
    }, 3600);
  }

  async function api(path, options) {
    var opts = options || {};
    var headers = Object.assign({ 'X-Requested-With': 'XMLHttpRequest' }, opts.headers || {});
    var body = opts.body;
    if (body !== undefined && body !== null && typeof body !== 'string') {
      headers['Content-Type'] = 'application/json';
      body = JSON.stringify(body);
    }
    var resp;
    try {
      resp = await fetch(path, { method: opts.method || 'GET', credentials: 'same-origin', headers: headers, body: body });
    } catch (e) {
      throw new Error('网络异常，请检查网络连接后重试');
    }
    var data = null;
    try { data = await resp.json(); } catch (e) { data = null; }
    if (resp.status === 401) {
      window.location.href = '/signin';
      throw new Error('登录已失效，请重新登录');
    }
    if (!resp.ok) {
      var msg = (data && (data.error || data.errmsg)) || ('请求失败（HTTP ' + resp.status + '）');
      var err = new Error(msg);
      err.status = resp.status;
      err.data = data;
      throw err;
    }
    return data || {};
  }

  async function copyText(text) {
    try {
      if (navigator.clipboard && window.isSecureContext) {
        await navigator.clipboard.writeText(text);
      } else {
        var ta = document.createElement('textarea');
        ta.value = text;
        ta.style.position = 'fixed';
        ta.style.opacity = '0';
        document.body.appendChild(ta);
        ta.select();
        document.execCommand('copy');
        document.body.removeChild(ta);
      }
      toast('已复制到剪贴板', 'ok');
    } catch (e) {
      toast('复制失败，请手动选中复制', 'err');
    }
  }

  function loadingHTML(text) {
    return '<div class="loading-block"><span class="spinner"></span>' + esc(text || '正在加载…') + '</div>';
  }

  function errorHTML(msg) {
    return '<div class="card"><div class="empty-state"><div class="empty-icon">' + icon('warning', 22) + '</div><h3>加载失败</h3><p>' + esc(msg || '请稍后重试') + '</p></div></div>';
  }

  function closeModal() {
    if (state.modal && state.modal.el && state.modal.el.parentNode) {
      state.modal.el.parentNode.removeChild(state.modal.el);
    }
    if (state.modal && state.modal.keyHandler) {
      document.removeEventListener('keydown', state.modal.keyHandler);
    }
    state.modal = null;
  }

  function openModal(opts) {
    closeModal();
    var backdrop = document.createElement('div');
    backdrop.className = 'modal-backdrop';
    backdrop.innerHTML =
      '<div class="modal ' + (opts.wide ? 'wide' : '') + '" role="dialog" aria-modal="true" aria-labelledby="modal-title">' +
      '<div class="modal-head"><h3 class="modal-title" id="modal-title">' + esc(opts.title) + '</h3>' +
      '<button class="icon-btn" type="button" data-modal-close aria-label="关闭">' + icon('close', 18) + '</button></div>' +
      '<div class="modal-body">' + (opts.bodyHtml || '') + '</div>' +
      (opts.footerHtml ? '<div class="modal-actions">' + opts.footerHtml + '</div>' : '') +
      '</div>';
    document.body.appendChild(backdrop);
    var keyHandler = function (e) {
      if (e.key === 'Escape') {
        var onClose = opts.onClose;
        closeModal();
        if (onClose) onClose();
      }
    };
    document.addEventListener('keydown', keyHandler);
    state.modal = { el: backdrop, keyHandler: keyHandler, onClose: opts.onClose };
    backdrop.addEventListener('click', function (e) {
      if (e.target === backdrop || (e.target.closest && e.target.closest('[data-modal-close]'))) {
        var onClose = opts.onClose;
        closeModal();
        if (onClose) onClose();
      }
    });
    var focusable = backdrop.querySelector('input, button, select, textarea');
    if (focusable) {
      setTimeout(function () { focusable.focus(); }, 30);
    }
    return backdrop;
  }

  function confirmDialog(opts) {
    return new Promise(function (resolve) {
      var settled = false;
      function finish(v) {
        if (settled) return;
        settled = true;
        closeModal();
        resolve(v);
      }
      openModal({
        title: opts.title,
        bodyHtml: '<p class="pre-wrap">' + esc(opts.message) + '</p>',
        footerHtml: '<button class="btn btn-ghost" type="button" data-modal-close>取消</button>' +
          '<button class="btn ' + (opts.danger ? 'btn-danger' : 'btn-primary') + '" type="button" id="modal-confirm-btn">' + esc(opts.confirmText || '确认') + '</button>',
        onClose: function () { finish(false); }
      });
      document.getElementById('modal-confirm-btn').addEventListener('click', function (event) {
        event.stopPropagation();
        finish(true);
      });
    });
  }

  function registerCleanup(fn) {
    state.cleanup.push(fn);
  }

  function runCleanup() {
    state.cleanup.forEach(function (fn) {
      try { fn(); } catch (e) { /* ignore */ }
    });
    state.cleanup = [];
  }

  function navigate(path) {
    if (location.pathname === path) {
      renderRoute();
      return;
    }
    history.pushState({}, '', path);
    renderRoute();
  }

  /* ---------------- 布局与路由 ---------------- */

  var NAV = [
    { path: '/', label: '概览', icon: 'home', adminOnly: false },
    { path: '/bots', label: '机器人', icon: 'chat', adminOnly: true },
    { path: '/setup-wizard', label: '配置向导', icon: 'wizard', adminOnly: true },
    { path: '/send', label: '发送消息', icon: 'send', adminOnly: false },
    { path: '/messages', label: '消息记录', icon: 'inbox', adminOnly: false },
    { path: '/auto-reply', label: '自动回复', icon: 'wizard', adminOnly: true },
    { path: '/schedules', label: '定时发送', icon: 'clock', adminOnly: true },
    { path: '/integrations', label: '通知接入', icon: 'plug', adminOnly: true },
    { path: '/users', label: '用户管理', icon: 'users', adminOnly: true },
    { path: '/settings', label: '系统设置', icon: 'settings', adminOnly: true }
  ];

  var PAGE_META = {
    '/': { title: '概览' },
    '/bots': { title: '机器人' },
    '/setup-wizard': { title: '配置向导' },
    '/send': { title: '发送消息' },
    '/messages': { title: '消息记录' },
    '/auto-reply': { title: '自动回复' },
    '/schedules': { title: '定时发送' },
    '/integrations': { title: '通知接入' },
    '/users': { title: '用户管理' },
    '/settings': { title: '系统设置' }
  };

  function renderLayout() {
    var isAdmin = state.user.role === 'admin';
    var navHTML = NAV.filter(function (n) { return !n.adminOnly || isAdmin; }).map(function (n) {
      return '<a class="nav-item" data-nav="' + n.path + '" href="' + n.path + '" data-link>' + icon(n.icon) + '<span>' + n.label + '</span></a>';
    }).join('');
    appEl.innerHTML =
      '<div class="layout">' +
      '<aside class="sidebar" id="sidebar">' +
      '<div class="sidebar-brand"><span class="brand-mark">' + icon('chat', 18) + '</span><div><div class="brand-name">消息中转站</div><div class="brand-sub">WECOM BRIDGE</div></div></div>' +
      '<nav class="nav" aria-label="主导航">' + navHTML + '</nav>' +
      '<div class="sidebar-foot"><div class="user-chip"><span class="avatar">' + esc((state.user.username || '?').slice(0, 1).toUpperCase()) + '</span>' +
      '<div class="user-meta"><div class="user-name">' + esc(state.user.username) + '</div><div class="user-role">' + (isAdmin ? '管理员' : '成员') + '</div></div>' +
      '<button class="icon-btn" id="logout-btn" type="button" title="退出登录" aria-label="退出登录">' + icon('logout', 18) + '</button></div></div>' +
      '</aside>' +
      '<div class="sidebar-backdrop" id="sidebar-backdrop"></div>' +
      '<div class="main">' +
      '<header class="topbar"><div class="topbar-left">' +
      '<button class="icon-btn mobile-menu-btn" id="sidebar-toggle" type="button" aria-label="打开菜单">' + icon('menu', 20) + '</button>' +
      '<h2 class="page-title" id="topbar-title">消息中转站</h2></div>' +
      '<div class="topbar-actions">' +
      '<button class="topbar-tool" id="pwa-install-btn" type="button" title="安装到桌面或手机" aria-label="安装应用" hidden>' + icon('install', 19) + '</button>' +
      '<button class="topbar-tool" id="theme-btn" type="button" title="外观与配色" aria-label="外观与配色">' + icon('palette', 19) + '</button>' +
      '</div></header>' +
      '<main class="content" id="view"></main>' +
      '</div></div>';

    document.getElementById('logout-btn').addEventListener('click', async function () {
      try { await api('/logout', { method: 'POST' }); } catch (e) { /* ignore */ }
      window.location.href = '/signin';
    });
    var sidebar = document.getElementById('sidebar');
    var backdrop = document.getElementById('sidebar-backdrop');
    function closeSidebar() {
      sidebar.classList.remove('open');
      backdrop.classList.remove('show');
    }
    document.getElementById('sidebar-toggle').addEventListener('click', function () {
      sidebar.classList.add('open');
      backdrop.classList.add('show');
    });
    backdrop.addEventListener('click', closeSidebar);
    window.__closeSidebar = closeSidebar;
    var themeBtn = document.getElementById('theme-btn');
    if (themeBtn) {
      themeBtn.addEventListener('click', function () {
        if (window.WCTheme && typeof window.WCTheme.openPicker === 'function') {
          window.WCTheme.openPicker();
        } else {
          toast('外观模块未加载，请刷新页面后重试', 'err');
        }
      });
    }
    var installBtn = document.getElementById('pwa-install-btn');
    if (installBtn) installBtn.addEventListener('click', handlePWAInstallClick);
    updatePWAInstallButton();
  }

  /* ---------------- PWA 安装 ---------------- */

  var deferredInstallPrompt = null;
  var pwaListenersBound = false;

  // 判断当前是否已经以独立应用（PWA）方式运行。
  function isStandaloneMode() {
    try {
      return (window.matchMedia && window.matchMedia('(display-mode: standalone)').matches) || window.navigator.standalone === true;
    } catch (e) {
      return false;
    }
  }

  // 判断是否为 iOS / iPadOS 设备（需要引导用户从分享菜单添加到主屏幕）。
  function isIOSDevice() {
    var ua = navigator.userAgent || '';
    return /iphone|ipad|ipod/i.test(ua) || (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1);
  }

  // 根据浏览器安装提示能力显示或隐藏顶栏的“安装应用”按钮。
  function updatePWAInstallButton() {
    var btn = document.getElementById('pwa-install-btn');
    if (!btn) return;
    btn.hidden = isStandaloneMode() || (!deferredInstallPrompt && !isIOSDevice());
  }

  // 点击安装按钮：能直接弹系统安装框就弹，否则展示手动添加到主屏幕的图文说明。
  async function handlePWAInstallClick() {
    if (deferredInstallPrompt) {
      var promptEvent = deferredInstallPrompt;
      deferredInstallPrompt = null;
      try {
        promptEvent.prompt();
        await promptEvent.userChoice;
        updatePWAInstallButton();
        toast('如已确认安装，可从桌面图标直接打开', 'ok');
      } catch (e) {
        console.warn('触发 PWA 安装失败', e);
        toast('未能弹出安装框，请使用浏览器菜单安装', 'warn');
      }
      return;
    }
    var steps = isIOSDevice()
      ? '<li>点击 Safari 底部或右上角的「分享」按钮。</li><li>在菜单中选择「添加到主屏幕」。</li><li>确认名称为「消息中转站」并点击「添加」。</li>'
      : '<li>点击浏览器右上角菜单（Chrome / Edge 为三个点）。</li><li>选择「安装应用」或「添加到主屏幕」。</li><li>确认后桌面会出现「消息中转站」图标，可像 App 一样独立打开。</li>';
    openModal({
      title: '安装到桌面或手机',
      bodyHtml: '<p class="muted" style="margin:0 0 12px;line-height:1.7">安装成单独的应用后，可以全屏打开、在手机桌面或电脑启动台直接进入，不用每次输入网址。</p><ol class="pwa-steps">' + steps + '</ol>',
      footerHtml: '<button class="btn btn-ghost" type="button" data-modal-close>知道了</button>'
    });
  }

  // 注册 PWA 安装事件监听（只执行一次）。
  function initPWAListeners() {
    if (pwaListenersBound) return;
    pwaListenersBound = true;
    window.addEventListener('beforeinstallprompt', function (e) {
      e.preventDefault();
      deferredInstallPrompt = e;
      updatePWAInstallButton();
    });
    window.addEventListener('appinstalled', function () {
      deferredInstallPrompt = null;
      updatePWAInstallButton();
      toast('已安装到桌面，可像 App 一样打开', 'ok');
    });
  }

  function setActiveNav(path) {
    document.querySelectorAll('.nav-item').forEach(function (el) {
      el.classList.toggle('active', el.getAttribute('data-nav') === path);
    });
    var meta = PAGE_META[path] || PAGE_META['/'];
    document.getElementById('topbar-title').textContent = meta.title;
    document.title = meta.title + ' · 消息中转站';
  }

  function noPermissionHTML() {
    viewEl().innerHTML = '<div class="card no-perm"><div class="empty-icon">' + icon('lock', 22) + '</div><h3>没有权限访问这个页面</h3><p class="muted">这个页面只对管理员开放，需要的话请让管理员帮你调整账号角色。</p><div class="mt-16"><a class="btn btn-ghost" href="/" data-link>回到概览</a></div></div>';
  }

  function viewEl() {
    return document.getElementById('view');
  }

  async function renderRoute() {
    runCleanup();
    closeModal();
    if (window.__closeSidebar) window.__closeSidebar();
    var path = location.pathname;
    var known = NAV.some(function (n) { return n.path === path; });
    if (!known) {
      history.replaceState({}, '', '/');
      path = '/';
    }
    setActiveNav(path);
    var nav = NAV.find(function (n) { return n.path === path; });
    if (nav && nav.adminOnly && state.user.role !== 'admin') {
      noPermissionHTML();
      return;
    }
    if (path === '/') return renderDashboard();
    if (path === '/bots') return renderBotsPage();
    if (path === '/setup-wizard') return renderWizardPage();
    if (path === '/send') return renderSendPage();
    if (path === '/messages') return renderMessagesPage();
    if (path === '/auto-reply') return renderAutoReplyPage();
    if (path === '/schedules') return renderSchedulesPage();
    if (path === '/integrations') return renderIntegrationsPage();
    if (path === '/users') return renderUsersPage();
    if (path === '/settings') return renderSettingsPage();
  }

  /* ---------------- 通用消息行 ---------------- */

  function directionBadge(dir) {
    if (dir === 'in') return '<span class="badge accent"><span class="dot"></span>收到</span>';
    return '<span class="badge"><span class="dot"></span>发出</span>';
  }

  function deliveryBadge(m) {
    if (m.direction === 'out') {
      if (m.status === 'failed') return '<span class="badge err" title="' + esc(m.error || '') + '">发送失败</span>';
      if (m.status === 'generating') return '<span class="badge warn">AI 生成中</span>';
      return '<span class="badge ok">已发送</span>';
    }
    var st = m.delivery_status || '';
    if (st === 'success') return '<span class="badge ok">已转发</span>';
    if (st === 'failed') return '<span class="badge err" title="' + esc(m.delivery_error || '') + '">转发失败</span>';
    if (st === 'pending') return '<span class="badge warn">转发中</span>';
    if (m.msg_type === 'event') return '<span class="badge">事件记录</span>';
    return '<span class="badge">未转发</span>';
  }

  // 来源展示辅助：将消息来源类型翻译为中文，并把来源说明、IP、UA 合并用于表格与详情审计。
  function messageSourceTip(m) {
    return [sourceLabel(m && m.source), m && m.source_label, m && m.source_ip ? 'IP ' + m.source_ip : '', m && m.source_user_agent ? 'UA ' + m.source_user_agent : '']
      .filter(function (x) { return !!x; }).join(' · ');
  }

  function messageSourceCellHTML(m) {
    var label = sourceLabel(m && m.source);
    var detail = (m && m.source_label) || '';
    var ip = (m && m.source_ip) || '';
    var tip = messageSourceTip(m);
    return '<div class="source-cell"><span class="badge">' + esc(label) + '</span>' +
      (detail ? '<div class="cell-ellipsis small muted src-detail" title="' + esc(tip) + '">' + esc(detail) + '</div>' : '') +
      (ip ? '<div class="small muted mono src-ip" title="' + esc(tip) + '">' + esc(ip) + '</div>' : '') + '</div>';
  }

  function messageRowHTML(m, compact) {
    var content = m.content || (m.media_id ? '[媒体文件]' : '') || (m.error ? '（无内容）' : '');
    if (m.msg_type === 'image' && !m.content) content = '[图片] media_id: ' + m.media_id;
    var contentCell;
    if (m.msg_type === 'image' && m.has_media && !m.media_expired) {
      contentCell = '<div class="media-cell"><img src="/api/admin/messages/' + m.id + '/media" alt="图片" loading="lazy"><span class="small muted">[图片]' + (m.error ? ' · ' + esc(m.error) : '') + '</span></div>';
    } else if ((m.msg_type === 'video' || m.msg_type === 'shortvideo') && m.has_media && !m.media_expired) {
      contentCell = '<div class="media-cell"><img src="/api/admin/messages/' + m.id + '/thumb" alt="视频缩略图" loading="lazy"><span class="small muted">[视频]' + (m.error ? ' · ' + esc(m.error) : '') + '</span></div>';
    } else if (m.media_expired) {
      contentCell = '<div class="cell-ellipsis" title="' + esc(content) + '">' + esc(content || '—') + ' <span class="badge">媒体已过期</span></div>';
    } else {
      contentCell = '<div class="cell-ellipsis" title="' + esc(content) + '">' + esc(content || '—') + '</div>';
    }
    var cells =
      '<td class="td-muted td-nowrap" data-label="时间">' + esc(fmtShort(m.created_at)) + '</td>' +
      '<td data-label="方向">' + directionBadge(m.direction) + '</td>' +
      '<td class="td-source" data-label="来源">' + messageSourceCellHTML(m) + '</td>' +
      '<td class="td-nowrap" data-label="类型"><span class="badge">' + esc(m.msg_type || '—') + '</span></td>' +
      '<td class="td-nowrap" data-label="机器人">' + esc(m.bot_name || m.bot_route || '—') + '</td>' +
      '<td class="td-nowrap" data-label="对方">' + esc(m.sender || '—') + '</td>' +
      '<td data-label="内容">' + contentCell + '</td>' +
      '<td data-label="状态">' + deliveryBadge(m) + '</td>';
    return '<tr class="clickable" data-msg-id="' + m.id + '">' + cells + '</tr>';
  }

  function bindMessageRows(container, messages) {
    var map = {};
    messages.forEach(function (m) { map[String(m.id)] = m; });
    container.querySelectorAll('tr[data-msg-id]').forEach(function (tr) {
      tr.addEventListener('click', function () {
        var m = map[tr.getAttribute('data-msg-id')];
        if (m) showMessageDetail(m);
      });
    });
  }

  function showMessageDetail(m) {
    var content = m.content || '';
    if (m.msg_type === 'image' && !content && m.media_id) content = '[图片] media_id: ' + m.media_id;
    var rows = [
      ['编号', '#' + m.id],
      ['方向', m.direction === 'in' ? '收到（来自微信/企业微信）' : '发出（推送到微信）'],
      ['时间', fmtTime(m.created_at)],
      ['机器人', (m.bot_name || '—') + (m.bot_route ? '（/' + m.bot_route + '）' : '')],
      ['类型', m.msg_type || '—'],
      ['对方', m.sender || '—'],
      ['来源', sourceLabel(m.source) + (m.source ? '（' + m.source + '）' : '')],
      ['状态', m.status || '—']
    ];
    if (m.source_label) rows.push(['来源说明', m.source_label]);
    if (m.source_ip) rows.push(['来源 IP', m.source_ip]);
    if (m.source_user_agent) rows.push(['客户端 UA', m.source_user_agent]);
    if (m.error) rows.push(['错误', m.error]);
    if (m.media_id) rows.push(['媒体 ID', m.media_id]);
    if (m.msg_type === 'textcard' && m.extra) {
      try {
        var cardExtra = JSON.parse(m.extra);
        if (cardExtra.description) rows.push(['卡片描述', cardExtra.description]);
        if (cardExtra.url) rows.push(['跳转链接', cardExtra.url]);
      } catch (e) {}
    }
    if (m.direction === 'in') {
      var dtext = m.delivery_status === 'success' ? '已转发' : m.delivery_status === 'failed' ? '转发失败' : m.delivery_status === 'pending' ? '转发中' : '未配置或未转发';
      rows.push(['转发状态', dtext + (m.delivery_attempts ? '（共尝试 ' + m.delivery_attempts + ' 次）' : '')]);
      if (m.delivery_error) rows.push(['转发错误', m.delivery_error]);
    }
    var previewHTML = '';
    if (m.media_expired) {
      previewHTML = '<div class="mt-16"><div class="callout">' + icon('info', 16) + '<div>媒体文件已按保留期清理，消息文本记录仍然保留。</div></div></div>';
    } else if (m.has_media && m.msg_type === 'image') {
      previewHTML = '<div class="mt-16"><div class="field-label" style="margin-bottom:6px">图片预览</div>' +
        '<div class="media-preview"><img src="/api/admin/messages/' + m.id + '/media" alt="图片预览"></div></div>';
    } else if (m.has_media && (m.msg_type === 'video' || m.msg_type === 'shortvideo')) {
      previewHTML = '<div class="mt-16"><div class="field-label" style="margin-bottom:6px">视频预览</div>' +
        '<video controls preload="metadata" playsinline poster="/api/admin/messages/' + m.id + '/thumb" src="/api/admin/messages/' + m.id + '/media" style="max-width:100%;max-height:320px;border-radius:10px;border:1px solid var(--line);display:block"></video></div>';
    } else if (m.has_media && m.msg_type === 'voice') {
      previewHTML = '<div class="mt-16"><div class="field-label" style="margin-bottom:6px">语音播放</div>' +
        '<audio controls preload="none" src="/api/admin/messages/' + m.id + '/media" style="width:100%;max-width:420px"></audio></div>';
    } else if (m.has_media && m.msg_type === 'file') {
      previewHTML = '<div class="mt-16"><div class="field-label" style="margin-bottom:6px">文件下载</div>' +
        '<a class="btn btn-soft btn-sm" href="/api/admin/messages/' + m.id + '/media">' + icon('external', 14) + '下载 ' + esc(m.content || '文件') + '</a></div>';
    }
    var html = '<div class="detail-grid">' + rows.map(function (r) {
      return '<div class="detail-label">' + esc(r[0]) + '</div><div class="detail-value">' + esc(r[1]) + '</div>';
    }).join('') + '</div>' + previewHTML +
      '<div id="detail-thread"></div>' +
      '<div class="mt-16"><div class="field-label mb-0" style="margin-bottom:6px">消息内容</div>' +
      '<div class="secret-box" style="margin:0"><div class="secret-value pre-wrap" style="font-family:var(--font);font-size:13px">' + esc(content || '（空）') + '</div></div></div>' +
      (m.extra ? '<div class="mt-12"><div class="field-label" style="margin-bottom:6px">附加信息</div><div class="secret-box" style="margin:0"><div class="secret-value pre-wrap">' + esc(m.extra) + '</div></div></div>' : '');
    var footer = '<button class="btn btn-ghost" type="button" data-modal-close>关闭</button>';
    if (state.user.role === 'admin' && m.direction === 'in' && m.delivery_id && m.delivery_status === 'failed') {
      footer += '<button class="btn btn-primary" type="button" id="detail-retry-btn">重新转发</button>';
    }
    openModal({ title: '消息详情', bodyHtml: html, footerHtml: footer, wide: true });
    // 异步加载关联消息（命中的自动回复 / 回复指向的原消息）。
    api('/api/admin/messages/' + m.id).then(function (detail) {
      var threadBox = document.getElementById('detail-thread');
      if (!threadBox) return;
      var related = [];
      if (detail.keyword_reply) related.push({ label: '触发的自动回复（#' + detail.keyword_reply.id + '）', msg: detail.keyword_reply });
      if (detail.reply_to_message) related.push({ label: '回复的原消息（#' + detail.reply_to_message.id + '）', msg: detail.reply_to_message });
      if (related.length === 0) { threadBox.remove(); return; }
      threadBox.innerHTML = related.map(function (item) {
        return '<div class="mt-12"><div class="field-label" style="margin-bottom:6px">' + esc(item.label) + ' · ' + esc(fmtTime(item.msg.created_at)) + '</div>' +
          '<div class="secret-box" style="margin:0"><div class="secret-value pre-wrap" style="font-family:var(--font);font-size:13px">' + esc(item.msg.content || '（空）') + '</div></div></div>';
      }).join('');
    }).catch(function () {});
    var retryBtn = document.getElementById('detail-retry-btn');
    if (retryBtn) {
      retryBtn.addEventListener('click', async function () {
        retryBtn.disabled = true;
        retryBtn.textContent = '正在重新转发…';
        try {
          await api('/api/admin/deliveries/' + m.delivery_id + '/retry', { method: 'POST' });
          toast('已发起重新转发', 'ok');
          closeModal();
          runCleanup();
          renderRoute();
        } catch (e) {
          toast(e.message, 'err');
          retryBtn.disabled = false;
          retryBtn.textContent = '重新转发';
        }
      });
    }
  }

  /* ---------------- 概览页 ---------------- */

  function greeting() {
    var h = new Date().getHours();
    if (h < 6) return '夜深了';
    if (h < 12) return '上午好';
    if (h < 18) return '下午好';
    return '晚上好';
  }

  /* ---- 数据大屏：数字格式化、SVG 图表与自动刷新 ---- */

  var CHART_COLORS = ['var(--chart-1)', 'var(--chart-2)', 'var(--chart-3)', 'var(--chart-4)', 'var(--chart-5)', 'var(--chart-6)', 'var(--chart-7)', 'var(--chart-8)'];
  var MSG_TYPE_LABELS = { text: '文本', image: '图片', voice: '语音', video: '视频', shortvideo: '视频', file: '文件', location: '位置', link: '链接', event: '事件', unknown: '未知' };
  var MSG_SOURCE_LABELS = { wecom: '微信入站', api: '外部程序推送', webhook: '回调/入站', admin: '管理页发送', web: '管理页发送', keyword: '自动回复', schedule: '定时发送', test: '系统测试发送', dev: '开发模拟' };

  function fmtNum(n) {
    return String(Math.round(Number(n) || 0)).replace(/\B(?=(\d{3})+(?!\d))/g, ',');
  }

  function fmtBytes(n) {
    var v = Number(n) || 0;
    if (v < 1024) return v + ' B';
    if (v < 1024 * 1024) return (v / 1024).toFixed(1) + ' KB';
    if (v < 1024 * 1024 * 1024) return (v / 1024 / 1024).toFixed(1) + ' MB';
    return (v / 1024 / 1024 / 1024).toFixed(2) + ' GB';
  }

  function fmtClock(d) {
    function p(x) { return (x < 10 ? '0' : '') + x; }
    return p(d.getHours()) + ':' + p(d.getMinutes()) + ':' + p(d.getSeconds());
  }

  function typeLabel(t) { return MSG_TYPE_LABELS[t] || t || '未知'; }
  function sourceLabel(s) { return MSG_SOURCE_LABELS[s] || s || '其他'; }

  function loadDashPrefs() {
    var prefs = { days: 14, auto: true, interval: 60 };
    try {
      var d = parseInt(localStorage.getItem('dash_days') || '14', 10);
      if (d === 7 || d === 14 || d === 30) prefs.days = d;
      var a = localStorage.getItem('dash_auto');
      if (a === '0') prefs.auto = false;
      var iv = parseInt(localStorage.getItem('dash_interval') || '60', 10);
      if (iv === 30 || iv === 60 || iv === 120 || iv === 300) prefs.interval = iv;
    } catch (e) { /* 忽略本地存储不可用 */ }
    return prefs;
  }

  function saveDashPrefs(prefs) {
    try {
      localStorage.setItem('dash_days', String(prefs.days));
      localStorage.setItem('dash_auto', prefs.auto ? '1' : '0');
      localStorage.setItem('dash_interval', String(prefs.interval));
    } catch (e) { /* 忽略本地存储不可用 */ }
  }

  function niceMax(v) {
    if (v <= 4) return 4;
    var exp = Math.pow(10, Math.floor(Math.log10(v)));
    var f = v / exp;
    var nf = f <= 1 ? 1 : f <= 2 ? 2 : f <= 4 ? 4 : f <= 5 ? 5 : 10;
    return nf * exp;
  }

  // 每日收发趋势：双系列面积图 + 折线图（纯内联 SVG，无第三方库）。
  function svgTrendChart(daily) {
    daily = daily || [];
    var W = 720, H = 250, padL = 44, padR = 16, padT = 18, padB = 30;
    var n = daily.length || 1;
    var maxV = 0;
    daily.forEach(function (d) { maxV = Math.max(maxV, d.in || 0, d.out || 0); });
    var yMax = niceMax(maxV), plotW = W - padL - padR, plotH = H - padT - padB;
    function x(i) { return padL + (n === 1 ? plotW / 2 : plotW * i / (n - 1)); }
    function y(v) { return padT + plotH - plotH * ((Number(v) || 0) / yMax); }
    var grid = '';
    for (var g = 0; g <= 4; g++) {
      var gv = yMax * g / 4, gy = y(gv);
      grid += '<line x1="' + padL + '" y1="' + gy.toFixed(1) + '" x2="' + (W - padR) + '" y2="' + gy.toFixed(1) + '" stroke="rgba(23,32,28,0.08)"/>';
      grid += '<text x="' + (padL - 8) + '" y="' + (gy + 4).toFixed(1) + '" text-anchor="end" class="chart-axis">' + Math.round(gv) + '</text>';
    }
    var labels = '';
    var step = n > 20 ? 5 : n > 10 ? 2 : 1;
    daily.forEach(function (d, i) {
      if (i % step === 0 || i === n - 1) {
        labels += '<text x="' + x(i).toFixed(1) + '" y="' + (H - 8) + '" text-anchor="middle" class="chart-axis">' + esc(String(d.date || '').slice(5)) + '</text>';
      }
    });
    function pts(key) {
      return daily.map(function (d, i) { return x(i).toFixed(1) + ',' + y(d[key]).toFixed(1); }).join(' ');
    }
    function area(key) {
      if (!daily.length) return '';
      var s = 'M ' + x(0).toFixed(1) + ' ' + y(daily[0][key]).toFixed(1);
      for (var i = 1; i < daily.length; i++) {
        s += ' L ' + x(i).toFixed(1) + ' ' + y(daily[i][key]).toFixed(1);
      }
      s += ' L ' + x(n - 1).toFixed(1) + ' ' + (padT + plotH).toFixed(1) + ' L ' + x(0).toFixed(1) + ' ' + (padT + plotH).toFixed(1) + ' Z';
      return s;
    }
    var dots = '';
    daily.forEach(function (d, i) {
      dots += '<circle cx="' + x(i).toFixed(1) + '" cy="' + y(d.in).toFixed(1) + '" r="3" fill="var(--chart-1)"><title>' + esc(d.date) + ' 收到 ' + (d.in || 0) + ' 条</title></circle>';
      dots += '<circle cx="' + x(i).toFixed(1) + '" cy="' + y(d.out).toFixed(1) + '" r="3" fill="var(--chart-2)"><title>' + esc(d.date) + ' 发出 ' + (d.out || 0) + ' 条</title></circle>';
    });
    return '<div class="chart-wrap"><svg class="chart-svg" viewBox="0 0 ' + W + ' ' + H + '" role="img" aria-label="每日消息收发趋势">' +
      '<defs><linearGradient id="dashGradIn" x1="0" y1="0" x2="0" y2="1"><stop offset="0%" stop-color="var(--chart-1)" stop-opacity="0.24"/><stop offset="100%" stop-color="var(--chart-1)" stop-opacity="0"/></linearGradient>' +
      '<linearGradient id="dashGradOut" x1="0" y1="0" x2="0" y2="1"><stop offset="0%" stop-color="var(--chart-2)" stop-opacity="0.20"/><stop offset="100%" stop-color="var(--chart-2)" stop-opacity="0"/></linearGradient></defs>' +
      grid + '<path d="' + area('in') + '" fill="url(#dashGradIn)"/><path d="' + area('out') + '" fill="url(#dashGradOut)"/>' +
      '<polyline points="' + pts('in') + '" fill="none" stroke="var(--chart-1)" stroke-width="2.4" stroke-linejoin="round" stroke-linecap="round"/>' +
      '<polyline points="' + pts('out') + '" fill="none" stroke="var(--chart-2)" stroke-width="2.4" stroke-linejoin="round" stroke-linecap="round"/>' +
      dots + labels + '</svg></div>';
  }

  // 今日 24 小时分时柱状图（收发双柱）。
  function svgHourBars(hourly) {
    hourly = hourly || [];
    var W = 720, H = 230, padL = 38, padR = 12, padT = 14, padB = 28;
    var maxV = 0;
    hourly.forEach(function (h) { maxV = Math.max(maxV, h.in || 0, h.out || 0); });
    var yMax = niceMax(maxV), plotW = W - padL - padR, plotH = H - padT - padB;
    var groupW = plotW / 24, barW = Math.max(3, Math.min(8, groupW / 2 - 1.5));
    var grid = '';
    for (var g = 0; g <= 4; g++) {
      var gv = yMax * g / 4, gy = padT + plotH - plotH * (gv / yMax);
      grid += '<line x1="' + padL + '" y1="' + gy.toFixed(1) + '" x2="' + (W - padR) + '" y2="' + gy.toFixed(1) + '" stroke="rgba(23,32,28,0.08)"/>';
      grid += '<text x="' + (padL - 7) + '" y="' + (gy + 4).toFixed(1) + '" text-anchor="end" class="chart-axis">' + Math.round(gv) + '</text>';
    }
    var bars = '', labels = '';
    hourly.forEach(function (h, i) {
      var cx = padL + groupW * (i + 0.5);
      function bar(v, x, color, label) {
        if (!v) return '';
        var bh = plotH * (v / yMax), by = padT + plotH - bh;
        return '<rect x="' + x.toFixed(1) + '" y="' + by.toFixed(1) + '" width="' + barW.toFixed(1) + '" height="' + Math.max(1, bh).toFixed(1) + '" rx="2" fill="' + color + '"><title>' + label + '</title></rect>';
      }
      bars += bar(h.in || 0, cx - barW - 1, 'var(--chart-1)', i + ' 时收到 ' + (h.in || 0) + ' 条');
      bars += bar(h.out || 0, cx + 1, 'var(--chart-2)', i + ' 时发出 ' + (h.out || 0) + ' 条');
      if (i % 3 === 0) {
        labels += '<text x="' + cx.toFixed(1) + '" y="' + (H - 8) + '" text-anchor="middle" class="chart-axis">' + i + '时</text>';
      }
    });
    return '<div class="chart-wrap"><svg class="chart-svg" viewBox="0 0 ' + W + ' ' + H + '" role="img" aria-label="今日分时消息分布">' + grid + bars + labels + '</svg></div>';
  }

  // 环形图：items 为 [{name,count,color?}]。
  function svgDonut(items, centerLabel) {
    items = (items || []).filter(function (it) { return (it.count || 0) > 0; });
    var total = 0;
    items.forEach(function (it) { total += it.count || 0; });
    if (!total) return '<div class="chart-empty">暂无数据</div>';
    var C = 2 * Math.PI * 62, offset = 0, segs = '';
    items.forEach(function (it, i) {
      var frac = it.count / total;
      var len = Math.max(0, frac * C - 2);
      var color = it.color || CHART_COLORS[i % CHART_COLORS.length];
      segs += '<circle cx="90" cy="90" r="62" fill="none" stroke="' + color + '" stroke-width="22" stroke-dasharray="' + len.toFixed(2) + ' ' + (C - len).toFixed(2) + '" stroke-dashoffset="' + (-offset).toFixed(2) + '" transform="rotate(-90 90 90)"><title>' + esc(it.name) + '：' + fmtNum(it.count) + '（' + Math.round(frac * 100) + '%）</title></circle>';
      offset += frac * C;
    });
    var legend = items.map(function (it, i) {
      var color = it.color || CHART_COLORS[i % CHART_COLORS.length];
      var pct = Math.round(it.count * 100 / total);
      return '<div class="legend-item"><span class="legend-dot" style="background:' + color + '"></span><span class="legend-name">' + esc(it.name) + '</span><span class="legend-val">' + fmtNum(it.count) + ' · ' + pct + '%</span></div>';
    }).join('');
    return '<div class="donut-row"><div class="donut-svg"><svg viewBox="0 0 180 180" role="img" aria-label="' + esc(centerLabel || '分布') + '">' + segs +
      '<text x="90" y="86" text-anchor="middle" class="donut-total">' + fmtNum(total) + '</text><text x="90" y="106" text-anchor="middle" class="donut-cap">' + esc(centerLabel || '总计') + '</text></svg></div>' +
      '<div class="chart-legend">' + legend + '</div></div>';
  }

  // 横向条形图：items 为 [{name,count}]。
  function svgHBar(items, colorIndex) {
    items = (items || []).filter(function (it) { return (it.count || 0) > 0; });
    if (!items.length) return '<div class="chart-empty">暂无数据</div>';
    var max = 0;
    items.forEach(function (it) { if (it.count > max) max = it.count; });
    var W = 420, rowH = 30, top = 6, left = 108, right = 54;
    var H = top + items.length * rowH + 2;
    var rows = '';
    items.forEach(function (it, i) {
      var y = top + i * rowH;
      var bw = Math.max(2, (W - left - right) * (it.count / max));
      var label = String(it.name || '未知');
      if (label.length > 8) label = label.slice(0, 8) + '…';
      rows += '<text x="0" y="' + (y + 16) + '" class="chart-axis">' + esc(label) + '</text>' +
        '<rect x="' + left + '" y="' + (y + 5) + '" width="' + (W - left - right) + '" height="14" rx="7" fill="rgba(23,32,28,0.06)"/>' +
        '<rect x="' + left + '" y="' + (y + 5) + '" width="' + bw.toFixed(1) + '" height="14" rx="7" fill="' + CHART_COLORS[(colorIndex || 0) % CHART_COLORS.length] + '"><title>' + esc(it.name) + '：' + fmtNum(it.count) + '</title></rect>' +
        '<text x="' + (W - 2) + '" y="' + (y + 16) + '" text-anchor="end" class="chart-axis chart-axis-strong">' + fmtNum(it.count) + '</text>';
    });
    return '<div class="chart-wrap"><svg class="chart-svg" viewBox="0 0 ' + W + ' ' + H + '" role="img">' + rows + '</svg></div>';
  }

  // 星期 × 小时活跃热力图（7 行 × 24 列，按数量深浅着色）。
  function svgHeatmap(cells) {
    var map = {}, max = 0;
    (cells || []).forEach(function (c) {
      map[c.weekday + '-' + c.hour] = c.count;
      if (c.count > max) max = c.count;
    });
    var W = 720, H = 208, left = 36, top = 20, cellW = (W - left - 4) / 24, cellH = 22;
    var labels = ['周一', '周二', '周三', '周四', '周五', '周六', '周日'];
    var order = [1, 2, 3, 4, 5, 6, 0];
    var out = '';
    for (var h = 0; h < 24; h += 3) {
      out += '<text x="' + (left + cellW * h + cellW / 2).toFixed(1) + '" y="12" text-anchor="middle" class="chart-axis">' + h + '时</text>';
    }
    order.forEach(function (wd, row) {
      var y = top + row * cellH;
      out += '<text x="0" y="' + (y + 15) + '" class="chart-axis">' + labels[row] + '</text>';
      for (var h = 0; h < 24; h++) {
        var count = map[wd + '-' + h] || 0;
        var x = left + h * cellW;
        var fill = 'rgba(23,32,28,0.045)';
        var op = 0;
        if (count > 0) { fill = 'var(--chart-1)'; op = 0.16 + 0.84 * (count / max); }
        out += '<rect x="' + (x + 1).toFixed(1) + '" y="' + (y + 2) + '" width="' + (cellW - 2).toFixed(1) + '" height="' + (cellH - 4) + '" rx="4" fill="' + fill + '" fill-opacity="' + op.toFixed(2) + '"><title>' + labels[row] + ' ' + h + ' 时：' + count + ' 条</title></rect>';
      }
    });
    return '<div class="chart-wrap"><svg class="chart-svg" viewBox="0 0 ' + W + ' ' + H + '" role="img" aria-label="星期与时段活跃热力图">' + out + '</svg></div>';
  }

  // 生成概览数据大屏的实时区域（KPI + 图表），自动刷新时只替换该区域。
  function dashboardLiveHTML(stats) {
    var delivery = stats.delivery || { success: 0, failed: 0, pending: 0, total: 0 };
    var rate = delivery.total > 0 ? Math.round(delivery.success * 100 / delivery.total) : null;
    var typeItems = (stats.types || []).map(function (t) { return { name: typeLabel(t.name), count: t.count }; });
    var sourceItems = (stats.sources || []).map(function (t) { return { name: sourceLabel(t.name), count: t.count }; });
    var deliveryItems = [
      { name: '投递成功', count: delivery.success, color: 'var(--chart-1)' },
      { name: '投递失败', count: delivery.failed, color: '#d97a6c' },
      { name: '待投递 / 重试中', count: delivery.pending, color: '#d9a441' }
    ];
    var ruleItems = (stats.rules || []).map(function (r) { return { name: r.name, count: r.hit_count }; });
    var botItems = (stats.bots || []).map(function (b) { return { name: b.name, count: b.count }; });
    var days = stats.days || 14;
    var failedTodayNote = delivery.failed > 0 ? '失败 ' + delivery.failed + ' 次' : '运行正常';

    return '<div class="dash-kpi">' +
      '<div class="stat-card dash-kpi-card"><div class="stat-label">' + icon('inbox', 15) + '周期内收到</div><div class="stat-value">' + fmtNum(stats.range_in) + '</div><div class="stat-meta">近 ' + days + ' 天 · 今日 ' + fmtNum(stats.today_in) + '</div></div>' +
      '<div class="stat-card dash-kpi-card"><div class="stat-label">' + icon('send', 15) + '周期内发出</div><div class="stat-value">' + fmtNum(stats.range_out) + '</div><div class="stat-meta">近 ' + days + ' 天 · 今日 ' + fmtNum(stats.today_out) + '</div></div>' +
      '<div class="stat-card dash-kpi-card"><div class="stat-label">' + icon('chat', 15) + '今日收到</div><div class="stat-value">' + fmtNum(stats.today_in) + '</div><div class="stat-meta">微信 / 企业微信回复</div></div>' +
      '<div class="stat-card dash-kpi-card"><div class="stat-label">' + icon('plug', 15) + '今日发出</div><div class="stat-value">' + fmtNum(stats.today_out) + '</div><div class="stat-meta">经机器人推送到微信</div></div>' +
      '<div class="stat-card dash-kpi-card' + (delivery.failed > 0 ? ' err' : '') + '"><div class="stat-label">' + icon('shield', 15) + '投递成功率</div><div class="stat-value">' + (rate === null ? '—' : rate + '%') + '</div><div class="stat-meta">成功 ' + delivery.success + ' · ' + failedTodayNote + '</div></div>' +
      '<div class="stat-card dash-kpi-card"><div class="stat-label">' + icon('settings', 15) + '自动回复规则</div><div class="stat-value">' + fmtNum(stats.rule_enabled) + '<span class="stat-unit"> / ' + fmtNum(stats.rule_total) + '</span></div><div class="stat-meta">启用中 / 全部规则</div></div>' +
      '</div>' +
      '<div class="dash-footnote">' + icon('inbox', 13) + ' 媒体存储：' + fmtBytes(stats.media_bytes || 0) + ' · ' + fmtNum(stats.media_records || 0) + ' 条记录' + (state.user.role === 'admin' ? ' · <a href="/settings" data-link>前往系统设置清理</a>' : '') + '</div>' +

      '<div class="dash-charts">' +
      '<div class="card dash-card dash-span-8"><div class="card-head"><div><h3 class="card-title">消息收发趋势</h3><p class="card-sub">近 ' + days + ' 天每日收到与发出消息数量（面积 + 折线）</p></div><div class="chart-legend-inline"><span class="legend-item"><span class="legend-dot" style="background:var(--chart-1)"></span>收到</span><span class="legend-item"><span class="legend-dot" style="background:var(--chart-2)"></span>发出</span></div></div>' + svgTrendChart(stats.daily) + '</div>' +

      '<div class="card dash-card dash-span-4"><div class="card-head"><div><h3 class="card-title">消息类型分布</h3><p class="card-sub">区间内各类型消息占比</p></div></div>' + svgDonut(typeItems, '消息总数') + '</div>' +

      '<div class="card dash-card dash-span-8"><div class="card-head"><div><h3 class="card-title">今日 24 小时消息分布</h3><p class="card-sub">按小时统计今日收发消息（柱状图）</p></div><div class="chart-legend-inline"><span class="legend-item"><span class="legend-dot" style="background:var(--chart-1)"></span>收到</span><span class="legend-item"><span class="legend-dot" style="background:var(--chart-2)"></span>发出</span></div></div>' + svgHourBars(stats.hourly) + '</div>' +

      '<div class="card dash-card dash-span-4"><div class="card-head"><div><h3 class="card-title">Webhook 投递状态</h3><p class="card-sub">区间内实时转发结果占比</p></div></div>' + svgDonut(deliveryItems, '投递总次数') + '</div>' +

      '<div class="card dash-card dash-span-4"><div class="card-head"><div><h3 class="card-title">消息来源分布</h3><p class="card-sub">入站、API、后台、自动回复、定时任务</p></div></div>' + svgHBar(sourceItems, 0) + '</div>' +

      '<div class="card dash-card dash-span-4"><div class="card-head"><div><h3 class="card-title">关键词规则命中 Top</h3><p class="card-sub">累计命中次数最高的自动回复规则</p></div></div>' + svgHBar(ruleItems, 2) + '</div>' +

      '<div class="card dash-card dash-span-4"><div class="card-head"><div><h3 class="card-title">机器人消息分布</h3><p class="card-sub">区间内各机器人处理的消息量</p></div></div>' + svgHBar(botItems, 1) + '</div>' +

      '<div class="card dash-card dash-span-12"><div class="card-head"><div><h3 class="card-title">星期 × 时段活跃热力图</h3><p class="card-sub">区间内消息在一周各时段上的分布，颜色越深消息越多</p></div></div>' + svgHeatmap(stats.heatmap) + '</div>' +
      '</div>';
  }

  async function renderDashboard() {
    var view = viewEl();
    view.innerHTML = loadingHTML();
    var prefs = loadDashPrefs();
    var data, stats;
    try {
      var results = await Promise.all([api('/api/admin/dashboard'), api('/api/admin/stats?days=' + prefs.days)]);
      data = results[0];
      stats = results[1];
    } catch (e) {
      view.innerHTML = errorHTML(e.message);
      return;
    }
    var isAdmin = state.user.role === 'admin';
    var bot = data.bot;
    var incomplete = isAdmin && (!bot.configured || !data.callback_verified_at);
    var captchaOffBanner = (isAdmin && data.captcha_enabled === false) ? '<div class="callout warn mb-12">' + icon('shield', 17) + '<div><strong>ESA AI 人机验证当前已关闭。</strong> 登录页暂不要求人机验证，自动化测试可直接使用账号密码登录；此开关仅建议测试期间关闭，正式上线前请到 <a href="/settings" data-link>系统设置</a> 重新开启。</div></div>' : '';
    var statusRows =
      '<div class="status-row"><div class="status-row-left">' + icon('plug') + '<div><div class="status-name">企业微信应用凭据</div><div class="status-desc">' + (data.token_verified_at ? '已验证通过 · ' + esc(fmtTime(data.token_verified_at)) : '填写企业 ID、AgentId 和 Secret 后点「验证」') + '</div></div></div>' +
      (bot.configured ? '<span class="badge ok">已填写</span>' : '<span class="badge warn">未配置</span>') + '</div>' +
      '<div class="status-row"><div class="status-row-left">' + icon('chat') + '<div><div class="status-name">微信回复回调</div><div class="status-desc">' + (data.callback_verified_at ? '企业微信已验证通过 · ' + esc(fmtTime(data.callback_verified_at)) : '在向导第 5 步把回调地址接到企业微信') + '</div></div></div>' +
      (data.callback_verified_at ? '<span class="badge ok">已接上</span>' : '<span class="badge warn">未接上</span>') + '</div>' +
      '<div class="status-row"><div class="status-row-left">' + icon('send') + '<div><div class="status-name">转发到你的后端</div><div class="status-desc">' + (data.webhook_configured ? '已配置实时转发地址与签名密钥' : '可选：收到消息后实时 POST 给你的后端') + '</div></div></div>' +
      (data.webhook_configured ? '<span class="badge ok">已配置</span>' : '<span class="badge">未配置</span>') + '</div>' +
      '<div class="status-row"><div class="status-row-left">' + icon('key') + '<div><div class="status-name">拉取消息 API</div><div class="status-desc">' + (data.read_token_count > 0 ? '已生成 ' + data.read_token_count + ' 个读取 Token' : '可选：让你的后端按游标拉取消息') + '</div></div></div>' +
      (data.read_token_count > 0 ? '<span class="badge ok">已生成</span>' : '<span class="badge">未生成</span>') + '</div>';

    var recentHTML = '';
    if (!data.recent_messages || data.recent_messages.length === 0) {
      recentHTML = '<div class="empty-state"><div class="empty-icon">' + icon('inbox', 22) + '</div><h3>还没有消息</h3><p>推送一条消息，或者在微信里给应用回一句话试试。</p></div>';
    } else {
      recentHTML = '<div class="table-wrap"><table><thead><tr><th>时间</th><th>方向</th><th>来源</th><th>类型</th><th>机器人</th><th>对方</th><th>内容</th><th>状态</th></tr></thead><tbody>' +
        data.recent_messages.map(function (m) { return messageRowHTML(m); }).join('') + '</tbody></table></div>';
    }

    var intervalOptions = [[30, '30 秒'], [60, '1 分钟'], [120, '2 分钟'], [300, '5 分钟']].map(function (opt) {
      return '<option value="' + opt[0] + '"' + (prefs.interval === opt[0] ? ' selected' : '') + '>' + opt[1] + '</option>';
    }).join('');
    var dayButtons = [[7, '7 天'], [14, '14 天'], [30, '30 天']].map(function (opt) {
      return '<button type="button" class="seg-btn' + (prefs.days === opt[0] ? ' active' : '') + '" data-dash-days="' + opt[0] + '">' + opt[1] + '</button>';
    }).join('');

    view.innerHTML =
      '<div class="page-head"><div><h1>' + greeting() + '，' + esc(state.user.username) + '</h1><p>消息中转站运行数据概览：收发趋势、类型分布、投递质量与活跃时段一目了然。</p></div>' +
      '<div class="page-actions">' + (isAdmin ? '<button class="btn btn-ghost" type="button" id="dash-diagnostics">' + icon('shield', 16) + '一键诊断</button>' : '') +
      '<a class="btn btn-primary" href="/send" data-link>' + icon('send', 16) + '发送消息</a></div></div>' +
      (incomplete ? '<div class="callout warn mb-12">' + icon('info', 18) + '<div><strong>还有配置没完成。</strong> 跟着配置向导一步一步填，大概几分钟就能把「推送 → 微信回复 → 后端读取」整条链路接通。<div class="mt-8"><a class="btn btn-soft btn-sm" href="/setup-wizard" data-link>继续配置向导 ' + icon('arrowRight', 14) + '</a></div></div></div>' : '') +
      captchaOffBanner +
      '<div class="dash-toolbar"><div class="seg" id="dash-days" role="group" aria-label="统计范围">' + dayButtons + '</div>' +
      '<label class="switch"><input type="checkbox" id="dash-auto"' + (prefs.auto ? ' checked' : '') + '><span class="switch-track"></span><span>自动刷新</span></label>' +
      '<select class="select select-sm" id="dash-interval" aria-label="自动刷新间隔"' + (prefs.auto ? '' : ' disabled') + '>' + intervalOptions + '</select>' +
      '<button class="btn btn-ghost btn-sm" type="button" id="dash-refresh">' + icon('refresh', 14) + '立即刷新</button>' +
      '<span class="muted small" id="dash-updated">更新于 ' + esc(fmtClock(new Date())) + '</span></div>' +
      '<div id="dash-live">' + dashboardLiveHTML(stats) + '</div>' +
      '<div class="grid grid-2 dash-bottom">' +
      '<div class="card"><div class="card-head"><div><h3 class="card-title">接入状态</h3><p class="card-sub">绿色表示已经就绪；黄色表示还需要处理。</p></div>' +
      (isAdmin ? '<a class="btn btn-ghost btn-sm" href="/setup-wizard" data-link>打开配置向导</a>' : '') + '</div>' +
      '<div class="status-list">' + statusRows + '</div></div>' +
      '<div class="card"><div class="card-head"><div><h3 class="card-title">最近消息</h3><p class="card-sub">点击任意一行查看完整内容和转发结果。</p></div>' +
      '<a class="btn btn-ghost btn-sm" href="/messages" data-link>查看全部 ' + icon('arrowRight', 14) + '</a></div>' + recentHTML + '</div></div>';

    var table = view.querySelector('table');
    if (table) bindMessageRows(view, data.recent_messages);
    var diagBtn = document.getElementById('dash-diagnostics');
    if (diagBtn) diagBtn.addEventListener('click', openDiagnosticsModal);

    // 实时刷新：只重新请求聚合统计并替换实时区域，使用单个定时器且页面不可见时暂停，内存占用很低。
    var timer = null;
    var refreshing = false;
    async function refreshLive() {
      if (refreshing) return;
      refreshing = true;
      var updatedEl = document.getElementById('dash-updated');
      var refreshBtn = document.getElementById('dash-refresh');
      if (updatedEl) updatedEl.textContent = '更新中…';
      if (refreshBtn) refreshBtn.disabled = true;
      try {
        var s = await api('/api/admin/stats?days=' + prefs.days);
        var live = document.getElementById('dash-live');
        if (live) live.innerHTML = dashboardLiveHTML(s);
        if (updatedEl) updatedEl.textContent = '更新于 ' + fmtClock(new Date());
      } catch (e) {
        if (updatedEl) updatedEl.textContent = '刷新失败：' + e.message;
      } finally {
        refreshing = false;
        var btn = document.getElementById('dash-refresh');
        if (btn) btn.disabled = false;
      }
    }
    function applyAutoTimer() {
      if (timer) { clearInterval(timer); timer = null; }
      if (!prefs.auto) return;
      timer = setInterval(function () {
        if (document.hidden) return;
        refreshLive();
      }, prefs.interval * 1000);
    }
    registerCleanup(function () { if (timer) { clearInterval(timer); timer = null; } });

    var dayWrap = document.getElementById('dash-days');
    if (dayWrap) {
      dayWrap.addEventListener('click', function (ev) {
        var btn = ev.target.closest ? ev.target.closest('[data-dash-days]') : null;
        if (!btn) return;
        var val = parseInt(btn.getAttribute('data-dash-days'), 10) || 14;
        if (val === prefs.days) return;
        prefs.days = val;
        saveDashPrefs(prefs);
        dayWrap.querySelectorAll('.seg-btn').forEach(function (b) { b.classList.toggle('active', b === btn); });
        refreshLive();
      });
    }
    var autoBox = document.getElementById('dash-auto');
    var intervalSel = document.getElementById('dash-interval');
    if (autoBox) {
      autoBox.addEventListener('change', function () {
        prefs.auto = autoBox.checked;
        if (intervalSel) intervalSel.disabled = !prefs.auto;
        saveDashPrefs(prefs);
        applyAutoTimer();
        if (prefs.auto) toast('已开启自动刷新（每 ' + (prefs.interval >= 60 ? (prefs.interval / 60) + ' 分钟' : prefs.interval + ' 秒') + '）', 'ok');
      });
    }
    if (intervalSel) {
      intervalSel.addEventListener('change', function () {
        prefs.interval = parseInt(intervalSel.value, 10) || 60;
        saveDashPrefs(prefs);
        applyAutoTimer();
      });
    }
    var refreshBtn = document.getElementById('dash-refresh');
    if (refreshBtn) refreshBtn.addEventListener('click', function () { refreshLive(); });
    applyAutoTimer();
  }

  /* 打开一键诊断弹窗：调用 /api/admin/diagnostics 并渲染逐项检查结果。 */
  async function openDiagnosticsModal() {
    var backdrop = openModal({
      title: '一键诊断',
      wide: true,
      bodyHtml: loadingHTML(),
      footerHtml: '<button class="btn btn-ghost" type="button" data-modal-close>关闭</button><button class="btn btn-primary" type="button" id="diag-refresh">' + icon('refresh', 15) + '重新检查</button>'
    });
    var body = backdrop.querySelector('.modal-body');
    var refreshBtn = backdrop.querySelector('#diag-refresh');
    async function loadDiagnostics() {
      if (refreshBtn) { refreshBtn.disabled = true; }
      body.innerHTML = loadingHTML();
      try {
        var data = await api('/api/admin/diagnostics');
        var summary = data.summary || { ok: 0, warn: 0, error: 0 };
        var checks = data.checks || [];
        var top = '';
        if (summary.error > 0) {
          top = '<div class="callout err mb-12">' + icon('warning', 17) + '<div><strong>发现 ' + summary.error + ' 项异常</strong>，请优先按下面提示处理。</div></div>';
        } else if (summary.warn > 0) {
          top = '<div class="callout warn mb-12">' + icon('info', 17) + '<div>基础功能正常，有 ' + summary.warn + ' 项提醒可以按需完善。</div></div>';
        } else {
          top = '<div class="callout ok mb-12">' + icon('check', 17) + '<div><strong>全部检查通过</strong>，当前配置与运行环境没有发现问题。</div></div>';
        }
        var rows = checks.map(function (c) {
          var badge = c.status === 'ok' ? '<span class="badge ok">正常</span>' : c.status === 'warn' ? '<span class="badge warn">提醒</span>' : '<span class="badge err">异常</span>';
          return '<div class="status-row"><div class="status-row-left">' + icon(c.status === 'ok' ? 'check' : 'warning', 18) +
            '<div><div class="status-name">' + esc(c.title || '') + '</div><div class="status-desc">' + esc(c.message || '') + '</div></div></div>' + badge + '</div>';
        }).join('');
        body.innerHTML = top +
          '<div class="small muted mb-12">检查时间：' + esc(fmtTime(data.checked_at)) + ' · 正常 ' + summary.ok + ' 项 · 提醒 ' + summary.warn + ' 项 · 异常 ' + summary.error + ' 项</div>' +
          '<div class="status-list">' + rows + '</div>';
      } catch (e) {
        body.innerHTML = errorHTML(e.message);
      } finally {
        if (refreshBtn) { refreshBtn.disabled = false; }
      }
    }
    if (refreshBtn) refreshBtn.addEventListener('click', loadDiagnostics);
    await loadDiagnostics();
  }

  /* ---------------- 配置向导 ---------------- */

  var WIZARD_STEPS = [
    { n: 1, title: '准备检查' },
    { n: 2, title: '企业 ID' },
    { n: 3, title: '自建应用' },
    { n: 4, title: '可信 IP 与测试' },
    { n: 5, title: '接消息回调' },
    { n: 6, title: '微信回复测试' },
    { n: 7, title: '接入后端' }
  ];

  function wizardStepDone(n, s) {
    if (n === 1) return true;
    if (n === 2) return !!(s.bot && s.bot.corpid);
    if (n === 3) return !!(s.bot && s.bot.has_secret && s.bot.agentid > 0 && s.token_verified_at);
    if (n === 4) return !!s.test_sent_at;
    if (n === 5) return !!s.callback_verified_at;
    if (n === 6) return s.inbound_count > 0;
    if (n === 7) return !!(s.webhook && s.webhook.has_secret);
    return false;
  }

  function wizardDeriveStep(s) {
    var stored = Number(sessionStorage.getItem(wizardStepKey()) || 0);
    if (stored >= 1 && stored <= 7) return stored;
    if (!s.bot.corpid) return 1;
    if (!s.bot.has_secret || !s.bot.agentid) return 3;
    if (!s.token_verified_at) return 3;
    if (!s.callback_verified_at) return 5;
    if (s.inbound_count === 0) return 6;
    if (!s.webhook.has_secret) return 7;
    return 1;
  }

  async function fetchGuideStatus() {
    var url = '/api/admin/guide/status';
    if (state.wizard.botId) url += '?bot_id=' + encodeURIComponent(String(state.wizard.botId));
    var s = await api(url);
    state.wizard.status = s;
    return s;
  }

  /* ---------------- 添加机器人：同一个配置向导的建档阶段 ---------------- */

  var NEW_BOT_STEPS = ['配置名称', '企业 ID', '应用凭据', '确认创建'];

  function renderNewBotProfileWizardBoot(view, existingRoutes) {
    var C = window.WCOnboardingCore;
    var p = { name: '', corpid: '', agentid: '', secret: '', step: 1, busy: false, notice: '', noticeKind: 'danger', routes: existingRoutes || [], bot: null };

    function render(focus) {
      var html = '<section class="int-page" aria-label="添加机器人">';
      html += '<div class="int-page-head"><div><h1 id="nb-page-title" tabindex="-1">添加机器人</h1><p class="int-lead">一次只做一步，把应用配置建好。保存后会继续同一个配置向导，验证企业微信凭据并发送测试消息。</p></div><div class="page-actions"><a class="btn btn-quiet btn-sm" href="/bots" data-link>返回机器人列表</a></div></div>';
      if (p.bot) {
        var created = p.bot;
        html += '<div class="int-done card"><div class="int-done-mark">' + icon('check', 28) + '</div>' +
          '<h2 id="nb-title" tabindex="-1">应用配置已保存</h2>' +
          '<p class="int-desc">接下来验证企业微信凭据。验证通过后，同一个向导会继续带你发送测试消息、接通微信回复。</p>' +
          '<div class="int-manage-kv"><span>配置名称</span><strong>' + esc(created.name) + '</strong><span>企业 ID</span><strong>' + esc(created.corpid) + '</strong><span>AgentId</span><strong>' + esc(String(created.agentid)) + '</strong><span>访问路径</span><strong>/' + esc(created.route_suffix) + '</strong><span>应用 Secret</span><strong>已加密保存</strong></div>' +
          '<div class="int-result is-info"><strong>还没向企业微信发过消息</strong><p>保存成功只代表配置已建档；凭据是否有效、微信能否收到，由接下来的验证结果确认。</p></div>' +
          '<div class="int-actions"><button type="button" class="btn btn-primary btn-lg" id="nb-continue">继续：验证应用凭据' + icon('arrowRight', 16) + '</button><span class="int-spacer"></span><a class="btn btn-ghost" href="/bots" data-link>稍后再配</a></div></div>';
      } else {
        var labels = NEW_BOT_STEPS, current = p.step;
        html += '<ol class="int-progress" aria-label="建档进度">';
        for (var i = 0; i < labels.length; i++) {
          var n = i + 1, cls = n === current ? ' is-current' : (n < current ? ' is-done' : '');
          html += '<li class="int-progress-step' + cls + '"' + (n === current ? ' aria-current="step"' : '') + '><span><span class="int-progress-num">' + (n < current ? '✓' : String(n)) + '</span><span class="int-progress-label">' + esc(labels[i]) + '</span></span></li>';
        }
        html += '</ol><div class="int-focus card"><form id="nb-form" novalidate>';
        var notice = p.notice ? '<div id="nb-notice" class="int-result is-' + p.noticeKind + '" role="alert"><p>' + esc(p.notice) + '</p></div>' : '<div id="nb-notice" aria-live="assertive"></div>';
        var actions = function (primary, label, busyLabel, busy) {
          return '<div class="int-actions">' + (p.step > 1 ? '<button type="button" class="btn btn-ghost" id="nb-back"' + (busy ? ' disabled' : '') + '>' + icon('arrowLeft', 15) + '上一步</button>' : '') + '<span class="int-spacer"></span><button type="submit" class="btn btn-primary btn-lg" id="' + primary + '"' + (busy ? ' disabled' : '') + '>' + esc(busy ? busyLabel : label) + icon('arrowRight', 16) + '</button></div>';
        };
        if (p.step === 1) {
          html += '<span class="int-eyebrow">第 1 步 / 共 4 步</span><h2 id="nb-title" tabindex="-1">给这份应用配置起个名字</h2>' +
            '<p class="int-desc">只用于在本平台区分不同应用，不一定等于手机微信里显示的会话名，以后可以修改。</p>' +
            '<div class="field int-field"><label for="nb-name"><span>配置名称</span><input class="input" id="nb-name" name="nb-name" autocomplete="off" placeholder="例如：运维提醒" value="' + esc(p.name) + '"></label><span class="hint">访问路径会自动生成，不用现在填写技术参数。</span></div>' + notice + actions('nb-next', '下一步', '下一步', false);
        } else if (p.step === 2) {
          html += '<span class="int-eyebrow">第 2 步 / 共 4 步</span><h2 id="nb-title" tabindex="-1">填写企业 ID</h2>' +
            '<p class="int-desc">用来确认消息属于你的企业。同一家企业里，每个应用使用的企业 ID 都一样。</p>' +
            '<div class="int-result is-info"><strong>在哪里找？</strong><p>企业微信管理后台 → 我的企业 → 企业信息 → 页面底部的「企业 ID」。</p></div>' +
            '<div class="field int-field"><label for="nb-corpid"><span>企业 ID</span><input class="input mono" id="nb-corpid" name="nb-corpid" autocomplete="off" spellcheck="false" placeholder="例如 ww1234567890abcdef" value="' + esc(p.corpid) + '"></label></div>' + notice + actions('nb-next', '下一步', '下一步', false);
        } else if (p.step === 3) {
          html += '<span class="int-eyebrow">第 3 步 / 共 4 步</span><h2 id="nb-title" tabindex="-1">填写自建应用的 AgentId 和 Secret</h2>' +
            '<p class="int-desc">打开你为这次通知准备的企业微信自建应用，复制下面两项。</p>' +
            '<div class="int-result is-info"><strong>在哪里找？</strong><p>企业微信管理后台 → 应用管理 → 自建 → 点开应用。AgentId 是纯数字；Secret 点「查看」后会发到你的企业微信里。</p></div>' +
            '<div class="field int-field"><label for="nb-agentid"><span>AgentId</span><input class="input mono" id="nb-agentid" name="nb-agentid" inputmode="numeric" autocomplete="off" spellcheck="false" placeholder="纯数字，例如 1000002" value="' + esc(p.agentid) + '"></label></div>' +
            '<div class="field int-field"><label for="nb-secret"><span>应用 Secret</span><input class="input mono" id="nb-secret" name="nb-secret" type="password" autocomplete="new-password" spellcheck="false" placeholder="粘贴应用的 Secret" value="' + esc(p.secret) + '"></label><span class="hint">Secret 会加密保存，页面不会回显明文。</span></div>' + notice + actions('nb-next', '核对信息', '核对信息', false);
        } else {
          var route = C.suggestRoute(p.name, p.routes);
          html += '<span class="int-eyebrow">第 4 步 / 共 4 步</span><h2 id="nb-title" tabindex="-1">核对后创建配置</h2>' +
            '<p class="int-desc">这一步只在消息中转站保存配置，还没有连接企业微信。创建后会立刻继续验证凭据。</p>' +
            '<div class="int-manage-kv"><span>配置名称</span><strong>' + esc(p.name) + '</strong><span>企业 ID</span><strong>' + esc(p.corpid) + '</strong><span>AgentId</span><strong>' + esc(p.agentid) + '</strong><span>应用 Secret</span><strong>已填写，将加密保存</strong><span>访问路径</span><strong>/' + esc(route) + '（自动生成）</strong></div>' + notice + actions('nb-create', '创建并继续', '正在创建…', p.busy);
        }
        html += '</form></div>';
      }
      html += '</section>';
      view.innerHTML = html;
      bind();
      if (focus) { var title = view.querySelector('#nb-title'); if (title) title.focus({ preventScroll: true }); window.scrollTo(0, 0); }
    }

    function bind() {
      var cont = view.querySelector('#nb-continue'); if (cont) cont.addEventListener('click', function () {
        var id = p.bot && p.bot.id; if (!id) return;
        // 保存凭据验证入口，由现有七步向导从第 3 步接着验证、发测试消息、接通回调。
        sessionStorage.setItem('wn_wizard_step_bot_' + id, '3');
        navigate('/setup-wizard?bot=' + encodeURIComponent(String(id)));
      });
      var form = view.querySelector('#nb-form');
      // 表单内提交支持键盘 Enter；校验失败留在当前步骤。
      if (!form) return;
      var back = view.querySelector('#nb-back');
      if (back) back.addEventListener('click', function () { if (p.busy) return; p.notice = ''; p.step = Math.max(1, p.step - 1); render(true); });
      var clearNotice = function () { p.notice = ''; var n = view.querySelector('#nb-notice'); if (n) { n.className = ''; n.innerHTML = ''; } };
      var name = view.querySelector('#nb-name'); if (name) name.addEventListener('input', function () { p.name = name.value; clearNotice(); });
      var corpid = view.querySelector('#nb-corpid'); if (corpid) corpid.addEventListener('input', function () { p.corpid = corpid.value; clearNotice(); });
      var agentid = view.querySelector('#nb-agentid'); if (agentid) agentid.addEventListener('input', function () { p.agentid = agentid.value; clearNotice(); });
      var secret = view.querySelector('#nb-secret'); if (secret) secret.addEventListener('input', function () { p.secret = secret.value; clearNotice(); });
      form.addEventListener('submit', function (e) { e.preventDefault(); submit(); });
    }

    function fail(message, selector) {
      p.notice = message; p.noticeKind = 'danger'; render(false);
      if (selector) { var input = view.querySelector(selector); if (input) input.focus(); }
    }

    async function submit() {
      if (p.busy) return;
      p.notice = '';
      if (p.step === 1) {
        var vn = C.validateDisplayName(p.name);
        if (!vn.ok) { fail(vn.message, '#nb-name'); return; }
        p.name = vn.value; p.step = 2; render(true); return;
      }
      if (p.step === 2) {
        var vc = C.validateCorpID(p.corpid);
        if (!vc.ok) { fail(vc.message, '#nb-corpid'); return; }
        p.corpid = vc.value; p.step = 3; render(true); return;
      }
      if (p.step === 3) {
        var va = C.validateAgentId(p.agentid);
        var vs = C.validateCorpSecret(p.secret);
        if (!va.ok) { fail(va.message, '#nb-agentid'); return; }
        if (!vs.ok) { fail(vs.message, '#nb-secret'); return; }
        p.agentid = String(va.value); p.secret = vs.value; p.step = 4; render(true); return;
      }
      var payload;
      try { payload = C.buildCreatePayload({ name: p.name, corpid: p.corpid, agentid: p.agentid, secret: p.secret }, p.routes); }
      catch (e) { p.notice = e.message || '请检查填写内容。'; p.noticeKind = 'danger'; render(false); return; }
      p.busy = true; render(false);
      try {
        var res = await api('/api/admin/bots', { method: 'POST', body: payload });
        if (!res || res.ok !== true || !res.bot || !(Number(res.bot.id) > 0)) throw new Error('没有拿到新配置的编号。请先返回机器人列表确认是否已经创建，再决定是否重试。');
        p.bot = res.bot; p.busy = false; p.secret = ''; p.notice = ''; render(true);
      } catch (e) {
        p.busy = false; p.notice = (e && e.message) || '创建没有成功，请检查填写内容后重试。'; p.noticeKind = 'danger'; render(false);
      }
    }

    render(true);
  }

  /* 渲染配置向导的机器人选择首页：左侧菜单直接进入时先选机器人，再进入与机器人卡片完全一致的七步向导。 */
  async function renderWizardPicker(view) {
    view.innerHTML = loadingHTML();
    var bots = [];
    try {
      var res = await api('/api/admin/bots');
      bots = res.bots || [];
    } catch (e) {
      view.innerHTML = errorHTML(e.message);
      return;
    }
    var cards = bots.map(function (b) {
      var doneCount = 0;
      if (b.corpid) doneCount++;
      if (b.configured && b.token_verified_at) doneCount++;
      if (b.test_sent_at) doneCount++;
      if (b.callback_ready) doneCount++;
      var status = b.token_verified_at ? '应用凭据已验证' : (b.configured ? '凭据待验证' : '尚未填写企业微信凭据');
      var callback = b.callback_verified_at ? '回调已验证' : (b.callback_ready ? '回调凭据已生成，待企业微信验证' : '尚未配置消息回调');
      var ready = b.webhook_configured ? '后端转发已配置' : '后端转发未配置（仅存档与自动回复也可用）';
      return '<button type="button" class="int-choice" data-wiz-bot="' + b.id + '">' +
        '<span class="int-choice-num">' + esc(b.enabled === false ? '已停用' : '应用配置') + '</span>' +
        '<strong>' + esc(b.name) + '</strong>' +
        '<span>推送路径 /' + esc(b.route_suffix) + ' · 回调 /' + esc(b.route_suffix) + '/callback<br>' +
        esc(status) + '<br>' + esc(callback) + '<br>' + esc(ready) + '</span>' +
        '<em>进入配置向导 →</em></button>';
    }).join('');
    view.innerHTML =
      '<section class="int-page" aria-label="配置向导">' +
      '<div class="int-page-head"><div><h1 id="wiz-picker-title" tabindex="-1">配置向导</h1>' +
      '<p class="int-lead">先选择要配置的机器人，再按步骤完成企业微信验证、测试发送和消息回调。每个机器人的配置互不影响。</p></div>' +
      '<div class="page-actions"><a class="btn btn-quiet btn-sm" href="/bots" data-link>返回机器人列表</a></div></div>' +
      '<div class="int-result is-info"><strong>这个向导做什么？</strong><p>第 1～4 步确认服务器地址、企业 ID 和应用凭据并发送一条测试消息；第 5～6 步接通微信回复；第 7 步把已完成的配置交接到「通知接入」。</p></div>' +
      (bots.length === 0
        ? '<div class="int-focus card"><div class="int-eyebrow">第 1 步 · 选择机器人</div><h2>还没有可配置的机器人</h2><p class="int-desc">先添加一个企业微信自建应用配置，保存后会立刻进入同一个配置向导。</p><div class="int-actions"><button type="button" class="btn btn-primary btn-lg" id="wiz-pick-add">' + icon('plus', 16) + '添加第一个机器人</button></div></div>'
        : '<div class="int-choice-grid wiz-picker-grid" role="group" aria-label="选择要配置的机器人">' + cards +
          '<button type="button" class="int-choice wiz-picker-add" id="wiz-pick-add"><span class="int-choice-num">新建</span><strong>添加新机器人</strong><span>接入另一个企业微信自建应用，按同样的向导一步步建档、验证并发送测试消息。</span><em>添加机器人 →</em></button></div>') +
      '</section>';
    view.querySelectorAll('[data-wiz-bot]').forEach(function (btn) {
      btn.addEventListener('click', function () {
        navigate('/setup-wizard?bot=' + encodeURIComponent(String(btn.getAttribute('data-wiz-bot'))));
      });
    });
    var addBtn = view.querySelector('#wiz-pick-add');
    if (addBtn) addBtn.addEventListener('click', function () { navigate('/setup-wizard?new=1'); });
  }

  async function renderWizardPage() {
    var view = viewEl();
    if (queryParam('new') === '1') {
      if (!window.WCOnboardingCore) { view.innerHTML = errorHTML('页面脚本没有加载完整，请强制刷新后重试。'); return; }
      view.innerHTML = loadingHTML();
      try { var initial = await api('/api/admin/bots'); renderNewBotProfileWizardBoot(view, window.WCOnboardingCore.routesOf(initial.bots || [])); }
      catch (e) { view.innerHTML = errorHTML(e.message); }
      return;
    }
    var qBot = parseInt(queryParam('bot') || '0', 10) || null;
    // 未指定机器人时展示统一的选择页，避免误以为是另一套“默认机器人”配置界面。
    if (!qBot) {
      state.wizard.botId = null;
      state.wizard.step = null;
      state.wizard.secret = null;
      return renderWizardPicker(view);
    }
    if (state.wizard.botId !== qBot) {
      state.wizard.botId = qBot;
      state.wizard.step = null;
      state.wizard.secret = null;
    }
    view.innerHTML = loadingHTML();
    var s;
    try {
      s = await fetchGuideStatus();
    } catch (e) {
      view.innerHTML = errorHTML(e.message);
      return;
    }
    if (!state.wizard.step) {
      state.wizard.step = wizardDeriveStep(s);
    }
    renderWizardStep();
  }

  function renderWizardStep() {
    var view = viewEl();
    var s = state.wizard.status;
    var step = state.wizard.step;
    var stepMeta = WIZARD_STEPS[step - 1];
    var progressHTML = '<ol class="int-progress" aria-label="配置向导进度">' + WIZARD_STEPS.map(function (st) {
      var done = wizardStepDone(st.n, s);
      var cls = 'int-progress-step' + (st.n === step ? ' is-current' : (done ? ' is-done' : ''));
      var num = done && st.n !== step ? icon('check', 12) : String(st.n);
      return '<li class="' + cls + '"' + (st.n === step ? ' aria-current="step"' : '') + '><button type="button" class="int-progress-btn" data-step="' + st.n + '" title="跳到第 ' + st.n + ' 步：' + esc(st.title) + '">' +
        '<span class="int-progress-num">' + num + '</span><span class="int-progress-label">' + esc(st.title) + '</span></button></li>';
    }).join('') + '</ol>';
    var bot = s.bot || {};
    var botLabel = bot.name ? '机器人「' + bot.name + '」' + (bot.route_suffix ? '（/' + bot.route_suffix + '）' : '') : '';
    var body = wizardStepBody(step, s);
    view.innerHTML =
      '<section class="int-page" aria-label="配置向导">' +
      '<div class="int-page-head"><div><h1 id="wiz-page-title" tabindex="-1">' + esc(stepMeta.title) + '</h1>' +
      '<p class="int-lead">配置向导 · 第 ' + step + ' / 7 步' + (botLabel ? ' · ' + esc(botLabel) : '') + '</p></div>' +
      '<div class="page-actions"><a class="btn btn-quiet btn-sm" href="/setup-wizard" data-link>切换机器人</a><a class="btn btn-quiet btn-sm" href="/bots" data-link>返回机器人列表</a></div></div>' +
      progressHTML +
      '<div class="card int-focus">' +
      '<div class="int-eyebrow">第 ' + step + ' 步，共 7 步 · ' + esc(stepMeta.title) + '</div>' +
      body +
      '<div id="wiz-error" class="form-error" role="alert" style="margin-top:16px">' + icon('warning', 16) + '<span id="wiz-error-text"></span></div>' +
      '<div class="int-actions">' +
      (step > 1 ? '<button class="btn btn-ghost" type="button" id="wiz-prev">' + icon('arrowLeft', 15) + '上一步</button>' : '<span></span>') +
      '<span class="int-spacer"></span>' +
      (step < 7 ? '<button class="btn btn-primary btn-lg" type="button" id="wiz-next">保存并继续 ' + icon('arrowRight', 16) + '</button>' : '<button class="btn btn-primary btn-lg" type="button" id="wiz-finish">' + icon('check', 16) + '完成配置，进入后台</button>') +
      '</div></div></section>';

    // 步骤切换
    view.querySelectorAll('[data-step]').forEach(function (btn) {
      btn.addEventListener('click', function () {
        state.wizard.step = Number(btn.getAttribute('data-step'));
        sessionStorage.setItem(wizardStepKey(), String(state.wizard.step));
        renderWizardStep();
      });
    });
    var prev = document.getElementById('wiz-prev');
    if (prev) {
      prev.addEventListener('click', function () {
        state.wizard.step = Math.max(1, step - 1);
        sessionStorage.setItem(wizardStepKey(), String(state.wizard.step));
        renderWizardStep();
      });
    }
    var next = document.getElementById('wiz-next');
    if (next) {
      next.addEventListener('click', function () { wizardNext(step, next); });
    }
    var finish = document.getElementById('wiz-finish');
    if (finish) {
      finish.addEventListener('click', function () { navigate('/'); });
    }
    bindWizardStep(step, s);
    setupWizardPolling(step);
  }

  function showWizError(msg) {
    var box = document.getElementById('wiz-error');
    var text = document.getElementById('wiz-error-text');
    if (!box || !text) { toast(msg, 'err'); return; }
    text.textContent = msg;
    box.classList.add('show');
    box.scrollIntoView({ behavior: 'smooth', block: 'nearest' });
  }

  function clearWizError() {
    var box = document.getElementById('wiz-error');
    if (box) box.classList.remove('show');
  }

  function setupWizardPolling(step) {
    if (step !== 5 && step !== 6) return;
    var timer = setInterval(async function () {
      if (document.hidden) return;
      try {
        var prev = state.wizard.status;
        var s = await fetchGuideStatus();
        if (state.wizard.step !== step) return;
        if (step === 5 && prev.callback_verified_at !== s.callback_verified_at) {
          renderWizardStep();
        }
        if (step === 6 && (prev.inbound_count !== s.inbound_count || JSON.stringify(prev.last_inbound) !== JSON.stringify(s.last_inbound))) {
          renderWizardStep();
        }
      } catch (e) { /* 忽略轮询错误 */ }
    }, 2000);
    registerCleanup(function () { clearInterval(timer); });
  }

  function wizardStepBody(step, s) {
    var bot = s.bot;
    var base = s.base_url || '';
    if (step === 1) {
      return '<h2>先确认基础环境</h2>' +
        '<p class="step-desc">这一步不填复杂的东西，只确认三件事：站点地址、HTTPS、服务器公网 IP。后面所有回调地址都是用这个站点地址拼出来的。</p>' +
        '<div class="field"><label>当前访问地址</label><div class="copy-row"><input class="input mono" id="wiz-base-url" readonly value="' + esc(base) + '"><button class="btn btn-ghost" type="button" data-copy="' + esc(base) + '">' + icon('copy', 15) + '复制</button></div>' +
        '<p class="hint">企业微信回调地址和验证码都依赖这个域名。上线后请通过 HTTPS 域名访问本页面。</p></div>' +
        (s.https ? '<div class="callout ok">' + icon('check', 17) + '<div>当前已经是 HTTPS 访问，满足企业微信回调的基本要求。</div></div>' : '<div class="callout warn">' + icon('info', 17) + '<div>当前不是 HTTPS（可能是本地测试）。正式上线后必须通过 <strong>https://' + esc(s.host) + '</strong> 访问，否则企业微信回调和 ESA 验证码都无法正常工作。</div></div>') +
        '<div class="field mt-16"><label for="wiz-ip">服务器公网 IP（用于加入企业微信「可信 IP」）</label><div class="copy-row"><input class="input mono" id="wiz-ip" placeholder="例如 1.2.3.4" value="' + esc(s.public_ip || '') + '"><button class="btn btn-ghost" type="button" id="wiz-detect-ip">' + icon('refresh', 15) + '自动探测</button></div><p class="hint">自动探测失败时请手动填写云服务器 VPS 的公网 IP，后面第 4 步还会再用到。</p></div>' +
        '<div class="field"><label for="wiz-route">推送路径后缀</label><div class="copy-row"><input class="input mono" id="wiz-route" value="' + esc(bot.route_suffix || 'notify') + '" maxlength="32"><span class="badge">默认 notify</span></div><p class="hint">推送地址会变成 <span class="mono">' + esc(base + '/' + (bot.route_suffix || 'notify')) + '</span>，回调地址是它后面加 <span class="mono">/callback</span>。保持默认即可，除非你想改成别的。</p></div>';
    }
    if (step === 2) {
      return '<h2>填写企业 ID（corpid）</h2>' +
        '<p class="step-desc">企业 ID 相当于你企业微信的「身份证号」，用来确认消息确实属于你的企业。</p>' +
        '<ol class="instructions"><li><span class="num-dot">1</span><span>打开企业微信管理后台，进入左侧 <strong>我的企业 → 企业信息</strong>。</span></li><li><span class="num-dot">2</span><span>在页面底部找到 <strong>企业 ID</strong>，复制它（通常以 ww 或 wx 开头，18 位左右）。</span></li><li><span class="num-dot">3</span><span>粘贴到下面，点「保存并继续」。</span></li></ol>' +
        '<div class="callout">' + icon('info', 17) + '<div>示例格式：<span class="mono">ww1234567890abcdef</span>。注意不要多复制空格。</div></div>' +
        '<div class="field mt-16"><label for="wiz-corpid">企业 ID</label><input class="input mono" id="wiz-corpid" placeholder="ww 或 wx 开头" value="' + esc(bot.corpid || '') + '" autocomplete="off" spellcheck="false"></div>';
    }
    if (step === 3) {
      return '<h2>填写自建应用信息</h2>' +
        '<p class="step-desc">我们要通过一个「自建应用」来收发消息。这里需要它的 AgentId 和 Secret，填完立刻能验证对不对。</p>' +
        '<ol class="instructions"><li><span class="num-dot">1</span><span>企业微信管理后台 → <strong>应用管理 → 自建 → 创建应用</strong>（如果已经建过就点进去）。</span></li><li><span class="num-dot">2</span><span>在应用详情页找到 <strong>AgentId</strong>，复制到下面。</span></li><li><span class="num-dot">3</span><span>在详情页找到 <strong>Secret</strong>，点「查看」并复制（会发到你的企业微信里），粘贴到下面。</span></li></ol>' +
        '<div class="form-grid"><div class="field"><label for="wiz-agentid">AgentId</label><input class="input mono" id="wiz-agentid" inputmode="numeric" placeholder="例如 1000002" value="' + esc(bot.agentid || '') + '"></div>' +
        '<div class="field"><label for="wiz-secret">应用 Secret</label><input class="input mono" id="wiz-secret" type="password" autocomplete="off" placeholder="' + (bot.has_secret ? '已保存，留空表示不修改' : '粘贴应用的 Secret') + '"></div></div>' +
        '<div class="callout">' + icon('shield', 17) + '<div>Secret 会加密保存，页面只显示「已配置」，不会回显明文。</div></div>' +
        '<div class="form-actions mt-16"><button class="btn btn-soft" type="button" id="wiz-save-verify">' + icon('check', 15) + '保存并验证应用凭据</button>' +
        (s.token_verified_at ? '<span class="badge ok"><span class="dot"></span>上次验证成功 · ' + esc(fmtShort(s.token_verified_at)) + '</span>' : '<span class="badge warn">还没验证过</span>') + '</div>' +
        '<div id="wiz-verify-result" class="mt-12"></div>';
    }
    if (step === 4) {
      var ip = s.public_ip || '';
      return '<h2>配置可信 IP，并发一条测试消息</h2>' +
        '<p class="step-desc">企业微信只允许「可信 IP」调用发消息接口，所以要把服务器公网 IP 加到应用里；同时确认你在应用的可见范围内。</p>' +
        '<div class="callout">' + icon('info', 17) + '<div><strong>先把服务器公网 IP 加进企业微信：</strong><div class="copy-row mt-8"><input class="input mono" id="wiz-ip-show" readonly value="' + esc(ip || '（还没填写，请回到第 1 步填写或自动探测）') + '"><button class="btn btn-ghost btn-sm" type="button" data-copy="' + esc(ip) + '" ' + (ip ? '' : 'disabled') + '>' + icon('copy', 14) + '复制 IP</button></div></div></div>' +
        '<ol class="instructions mt-16">' +
        '<li><span class="num-dot">1</span><span>企业微信管理后台 → 应用管理 → 自建 → 点开你的应用 → 找到 <strong>企业可信 IP</strong> → 点「配置」→ 粘贴上面的 IP → 保存。</span></li>' +
        '<li><span class="num-dot">2</span><span>在同一页的 <strong>可见范围</strong> 里，确认包含你自己（以及需要收消息的成员账号）。</span></li>' +
        '<li><span class="num-dot">3</span><span>进入 <strong>我的企业 → 微信插件</strong>，勾选 <strong>允许成员在微信插件中接收和回复聊天消息</strong>，然后用微信扫页面上的二维码关注插件。</span></li>' +
        '<li><span class="num-dot">4</span><span>下面点「发送测试消息」，微信收到就说明推送打通了。</span></li></ol>' +
        '<div class="field"><label for="wiz-touser">默认接收对象（成员账号）</label><input class="input mono" id="wiz-touser" value="' + esc(bot.touser || '@all') + '" placeholder="@all"><p class="hint">填 <span class="mono">@all</span> 表示发给应用可见范围内的所有人；只发给自己可以填你的成员账号（多个用竖线或逗号分隔）。如果只想发给部门或标签，请把这里留空并填写下面的部门/标签。</p></div>' +
        '<div class="form-grid"><div class="field"><label for="wiz-toparty">默认部门 ID（可选）</label><input class="input mono" id="wiz-toparty" value="' + esc(bot.toparty || '') + '" placeholder="多个用逗号或竖线分隔"></div>' +
        '<div class="field"><label for="wiz-totag">默认标签 ID（可选）</label><input class="input mono" id="wiz-totag" value="' + esc(bot.totag || '') + '" placeholder="多个用逗号或竖线分隔"></div></div>' +
        '<div class="form-actions"><button class="btn btn-primary" type="button" id="wiz-test-send">' + icon('send', 15) + '发送测试消息到微信</button>' +
        (s.test_sent_at ? '<span class="badge ok"><span class="dot"></span>已发送过测试消息 · ' + esc(fmtShort(s.test_sent_at)) + '</span>' : '') + '</div>' +
        '<div id="wiz-test-result" class="mt-12"></div>';
    }
    if (step === 5) {
      var secret = state.wizard.secret;
      var hasCreds = bot.has_callback_token && bot.has_callback_aeskey;
      var credsHTML = '';
      if (secret) {
        credsHTML = '<div class="callout ok">' + icon('check', 17) + '<div><strong>已生成并保存。</strong> 请立刻复制下面的 Token 和 EncodingAESKey 填到企业微信后台；离开页面后不再显示明文，如果丢了可以重新生成。</div></div>' +
          '<div class="secret-box"><div class="secret-label"><span>回调 Token</span><button class="btn btn-ghost btn-sm" type="button" data-copy="' + esc(secret.callback_token) + '">' + icon('copy', 13) + '复制</button></div><div class="secret-value">' + esc(secret.callback_token) + '</div></div>' +
          '<div class="secret-box"><div class="secret-label"><span>EncodingAESKey</span><button class="btn btn-ghost btn-sm" type="button" data-copy="' + esc(secret.callback_aeskey) + '">' + icon('copy', 13) + '复制</button></div><div class="secret-value">' + esc(secret.callback_aeskey) + '</div></div>';
      } else if (hasCreds) {
        credsHTML = '<div class="callout">' + icon('shield', 17) + '<div>回调 Token 与 EncodingAESKey 已保存（出于安全只显示「已配置」）。如果你在企业微信后台填的是之前生成的那一套就继续；如果忘了，点下面重新生成后要同步更新企业微信后台。</div></div>' +
          '<div class="form-actions mt-12"><button class="btn btn-soft" type="button" id="wiz-gen-callback">' + icon('refresh', 15) + '重新生成 Token 与 EncodingAESKey</button></div>';
      } else {
        credsHTML = '<div class="callout warn">' + icon('info', 17) + '<div>还没有生成回调 Token 和 EncodingAESKey。点下面的按钮生成一套，然后复制到企业微信后台。</div></div>' +
          '<div class="form-actions mt-12"><button class="btn btn-primary" type="button" id="wiz-gen-callback">' + icon('key', 15) + '生成 Token 与 EncodingAESKey</button></div>';
      }
      return '<h2>把消息回调接到企业微信</h2>' +
        '<p class="step-desc">只有接上回调，你在微信里回复的话才会回到这里。下面这个地址要填到企业微信的「接收消息 → 设置 API 接收」里。</p>' +
        '<div class="field"><label>回调 URL</label><div class="copy-row"><input class="input mono" id="wiz-callback-url" readonly value="' + esc(bot.callback_url) + '"><button class="btn btn-ghost" type="button" data-copy="' + esc(bot.callback_url) + '">' + icon('copy', 15) + '复制</button></div>' +
        (s.https ? '' : '<p class="hint" style="color:var(--warn)">提示：当前不是 HTTPS 地址，企业微信会无法保存；上线后请用 https 域名重新打开本页复制。</p>') + '</div>' +
        credsHTML +
        '<ol class="instructions mt-16">' +
        '<li><span class="num-dot">1</span><span>企业微信管理后台 → 应用管理 → 自建 → 点开你的应用 → 找到 <strong>接收消息</strong> → 点「设置 API 接收」。</span></li>' +
        '<li><span class="num-dot">2</span><span>把上面的 <strong>回调 URL</strong> 粘贴到 URL 一栏。</span></li>' +
        '<li><span class="num-dot">3</span><span>把 <strong>回调 Token</strong> 和 <strong>EncodingAESKey</strong> 分别粘贴到对应输入框（注意不要多空格）。</span></li>' +
        '<li><span class="num-dot">4</span><span>点「保存」。企业微信会立刻访问我们的回调地址做验证，页面下方会自动变成「已验证通过」。</span></li></ol>' +
        '<details style="margin-top:8px"><summary class="small muted" style="cursor:pointer">或者：粘贴企业微信后台已有的 Token / EncodingAESKey</summary>' +
        '<div class="form-grid mt-12"><div class="field"><label for="wiz-own-token">Token</label><input class="input mono" id="wiz-own-token" placeholder="企业微信后台里的 Token"></div>' +
        '<div class="field"><label for="wiz-own-aeskey">EncodingAESKey</label><input class="input mono" id="wiz-own-aeskey" placeholder="43 位 EncodingAESKey"></div></div>' +
        '<button class="btn btn-ghost btn-sm" type="button" id="wiz-save-own-callback">保存我自己的 Token 和 EncodingAESKey</button></details>' +
        '<div class="live-line ' + (s.callback_verified_at ? 'ok' : 'warn') + '" id="wiz-callback-live">' +
        (s.callback_verified_at ? icon('check', 17) + '<span>企业微信已验证通过 · ' + esc(fmtTime(s.callback_verified_at)) + '</span>' : icon('clock', 17) + '<span>等待企业微信验证… 在企微后台点保存后这里会自动更新</span>') +
        '</div>' +
        '<button class="btn btn-ghost btn-sm" type="button" id="wiz-check-callback">' + icon('refresh', 14) + '我保存了，检测一下</button>';
    }
    if (step === 6) {
      var last = s.last_inbound;
      var live = '';
      if (last) {
        var dstatus = last.delivery_status === 'success' ? '已转发到后端' : last.delivery_status === 'failed' ? '转发失败（可在「接入后端」查看）' : last.delivery_status === 'pending' ? '正在转发' : '未配置转发（已存档，可在「消息记录」查看）';
        live = '<div class="live-line ok">' + icon('check', 17) + '<div><strong>已经收到来自「' + esc(last.sender) + '」的消息：</strong>' + esc(last.content || '(非文本消息)') + '<div class="small muted mt-0" style="margin-top:2px">' + esc(fmtTime(last.created_at)) + ' · ' + esc(dstatus) + '</div></div></div>';
      } else {
        live = '<div class="live-line warn">' + icon('clock', 17) + '<span>正在等待你的微信回复… 在微信里给应用回一句话，这里 1～2 秒内会出现。</span></div>';
      }
      var devBox = s.dev_mode ? '<div class="callout warn mt-16">' + icon('info', 17) + '<div><strong>本地开发模式：</strong>没法走真实企业微信，可以直接模拟一条微信回复来验证后面的转发链路。<div class="copy-row mt-8"><input class="input" id="wiz-dev-content" placeholder="模拟回复内容，例如：你好，我是测试回复"><button class="btn btn-soft btn-sm" type="button" id="wiz-dev-simulate">模拟收到回复</button></div></div></div>' : '';
      return '<h2>在微信里回一句话试试</h2>' +
        '<p class="step-desc">这是整个链路最关键的一步：验证「你在微信里回复 → 机器人收到 → 存下来 → 转发给后端」真的通了。</p>' +
        '<ol class="instructions"><li><span class="num-dot">1</span><span>打开你的<strong>个人微信</strong>，进入和企业微信插件关联的会话（就是你截图里收到推送的那个会话）。</span></li><li><span class="num-dot">2</span><span>直接回复任意一句话，例如「收到，帮我记一下」。</span></li><li><span class="num-dot">3</span><span>保持这个页面打开，最多等 2 秒，下面会出现你刚才发的内容。</span></li></ol>' +
        '<div id="wiz-inbound-live">' + live + '</div>' +
        devBox +
        '<div class="callout mt-16">' + icon('info', 17) + '<div>如果一直没收到：先确认第 5 步显示「已验证通过」；再确认企业微信「微信插件」允许成员接收和回复聊天消息，且你在应用可见范围内、已在微信里关注了插件。</div></div>' +
        '<div class="form-actions mt-12"><button class="btn btn-ghost btn-sm" type="button" id="wiz-check-inbound">' + icon('refresh', 14) + '我已在微信回复，检查一下</button></div>';
    }    // 第7步只交接已完成的基础配置；推送与接收各自按目标逐步配置，避免在同一页堆叠两套接入说明。
    var guideBotId = state.wizard.botId || (s.bot && s.bot.id) || 0;
    return '<h2>基础配置已完成</h2>' +
      '<p class="step-desc">当前应用已经可以收发消息。接下来只选择你真正要做的接入任务，不必一次看完所有配置。</p>' +
      '<div class="callout">' + icon('info', 17) + '<div>只发通知：到新增的「通知接入」一步一步生成配置并真实发送测试。<br>接收微信回复：先看消息记录就能用；需要交给自己的服务时，再选择签名转发或只读拉取。现有配置不会被改动。</div></div>' +
      '<div class="form-actions mt-16"><a class="btn btn-primary" href="/integrations?bot=' + encodeURIComponent(String(guideBotId)) + '" data-link>下一步：去通知接入</a><a class="btn btn-ghost" href="/messages?bot_id=' + encodeURIComponent(String(guideBotId)) + '" data-link>只看消息记录</a></div>';
  }

  function bindWizardStep(step, s) {
    var base = s.base_url || '';
    if (step === 1) {
      var detectBtn = document.getElementById('wiz-detect-ip');
      if (detectBtn) {
        detectBtn.addEventListener('click', async function () {
          detectBtn.disabled = true;
          detectBtn.textContent = '探测中…';
          try {
            var res = await api('/api/admin/detect-public-ip', { method: 'POST' });
            document.getElementById('wiz-ip').value = res.ip;
            toast('已探测到公网 IP：' + res.ip, 'ok');
          } catch (e) {
            toast(e.message, 'err');
          } finally {
            detectBtn.disabled = false;
            detectBtn.innerHTML = icon('refresh', 15) + '自动探测';
          }
        });
      }
    }
    if (step === 3) {
      var verifyBtn = document.getElementById('wiz-save-verify');
      if (verifyBtn) {
        verifyBtn.addEventListener('click', async function () {
          clearWizError();
          var agentid = Number(document.getElementById('wiz-agentid').value.trim() || 0);
          var secret = document.getElementById('wiz-secret').value.trim();
          if (!agentid || agentid < 1) { showWizError('请填写正确的 AgentId（纯数字）'); return; }
          verifyBtn.disabled = true;
          verifyBtn.textContent = '正在验证…';
          try {
            var payload = { agentid: agentid };
            if (secret) payload.corpsecret = secret;
            await api(botPath(wizardBotId(), ''), { method: 'PUT', body: payload });
            var res = await api(botPath(wizardBotId(), '/verify'), { method: 'POST' });
            document.getElementById('wiz-verify-result').innerHTML = '<div class="callout ok">' + icon('check', 17) + '<div>' + esc(res.message || '验证成功') + '</div></div>';
            var fresh = await fetchGuideStatus();
            state.wizard.status = fresh;
            toast('应用凭据验证成功', 'ok');
            // 更新状态标记即可，不重绘整个页面以保留成功提示
            verifyBtn.disabled = false;
            verifyBtn.innerHTML = icon('check', 15) + '再次验证';
          } catch (e) {
            document.getElementById('wiz-verify-result').innerHTML = '<div class="callout err">' + icon('warning', 17) + '<div>' + esc(e.message) + '</div></div>';
            verifyBtn.disabled = false;
            verifyBtn.innerHTML = icon('check', 15) + '保存并验证应用凭据';
          }
        });
      }
    }
    if (step === 4) {
      var testBtn = document.getElementById('wiz-test-send');
      if (testBtn) {
        testBtn.addEventListener('click', async function () {
          clearWizError();
          var touser = document.getElementById('wiz-touser').value.trim();
          var toparty = document.getElementById('wiz-toparty').value.trim();
          var totag = document.getElementById('wiz-totag').value.trim();
          var targetBody = { touser: touser, toparty: toparty, totag: totag };
          testBtn.disabled = true;
          testBtn.textContent = '正在发送…';
          try {
            await api(botPath(wizardBotId(), ''), { method: 'PUT', body: targetBody });
            var res = await api(botPath(wizardBotId(), '/test-send'), { method: 'POST', body: { msg: '这是一条来自消息中转站的测试消息，看到它说明推送链路已经打通。' } });
            document.getElementById('wiz-test-result').innerHTML = '<div class="callout ok">' + icon('check', 17) + '<div>' + esc(res.message || '已发送，请查看微信') + '</div></div>';
            await fetchGuideStatus();
            toast('测试消息已发送', 'ok');
          } catch (e) {
            document.getElementById('wiz-test-result').innerHTML = '<div class="callout err">' + icon('warning', 17) + '<div>' + esc(e.message) + '</div></div>';
          } finally {
            testBtn.disabled = false;
            testBtn.innerHTML = icon('send', 15) + '发送测试消息到微信';
          }
        });
      }
    }
    if (step === 5) {
      var genBtn = document.getElementById('wiz-gen-callback');
      if (genBtn) {
        genBtn.addEventListener('click', async function () {
          clearWizError();
          var existing = state.wizard.status.bot.has_callback_token;
          if (existing) {
            var ok = await confirmDialog({ title: '重新生成回调凭据？', message: '重新生成后，旧的 Token 和 EncodingAESKey 立即失效，你需要把新的一套重新粘贴到企业微信后台并保存。', confirmText: '继续生成' });
            if (!ok) return;
          }
          genBtn.disabled = true;
          genBtn.textContent = '正在生成…';
          try {
            var res = await api(botPath(wizardBotId(), '/generate-callback'), { method: 'POST' });
            state.wizard.secret = { callback_token: res.callback_token, callback_aeskey: res.callback_aeskey };
            await fetchGuideStatus();
            renderWizardStep();
            toast('已生成，请复制到企业微信后台', 'ok');
          } catch (e) {
            showWizError(e.message);
            genBtn.disabled = false;
            genBtn.innerHTML = icon('key', 15) + '生成 Token 与 EncodingAESKey';
          }
        });
      }
      var ownBtn = document.getElementById('wiz-save-own-callback');
      if (ownBtn) {
        ownBtn.addEventListener('click', async function () {
          clearWizError();
          var token = document.getElementById('wiz-own-token').value.trim();
          var aes = document.getElementById('wiz-own-aeskey').value.trim();
          if (!token || !aes) { showWizError('请把 Token 和 EncodingAESKey 都填上'); return; }
          ownBtn.disabled = true;
          try {
            await api(botPath(wizardBotId(), ''), { method: 'PUT', body: { callback_token: token, callback_aeskey: aes } });
            state.wizard.secret = null;
            await fetchGuideStatus();
            renderWizardStep();
            toast('已保存，请到企业微信后台点保存', 'ok');
          } catch (e) {
            ownBtn.disabled = false;
            showWizError(e.message);
          }
        });
      }
      var checkBtn = document.getElementById('wiz-check-callback');
      if (checkBtn) {
        checkBtn.addEventListener('click', async function () {
          try {
            await fetchGuideStatus();
            renderWizardStep();
            if (state.wizard.status.callback_verified_at) { toast('企业微信已验证通过', 'ok'); } else { toast('还没检测到企业微信的验证请求，请确认已在企微后台点保存', 'warn'); }
          } catch (e) { toast(e.message, 'err'); }
        });
      }
    }
    if (step === 6) {
      var simBtn = document.getElementById('wiz-dev-simulate');
      if (simBtn) {
        simBtn.addEventListener('click', async function () {
          var content = document.getElementById('wiz-dev-content').value.trim() || '这是一条模拟的微信回复';
          simBtn.disabled = true;
          try {
            var botRoute = (state.wizard.status && state.wizard.status.bot && state.wizard.status.bot.route_suffix) || '';
            var res = await api('/api/dev/simulate-callback', { method: 'POST', body: { from: 'dev_user', content: content, route: botRoute } });
            if (!res.ok) { toast('模拟失败：' + (res.response || '未知错误'), 'err'); }
            else { toast('已模拟一条回复', 'ok'); }
            await fetchGuideStatus();
            renderWizardStep();
          } catch (e) { toast(e.message, 'err'); }
          finally { if (simBtn) simBtn.disabled = false; }
        });
      }
      var checkInbound = document.getElementById('wiz-check-inbound');
      if (checkInbound) {
        checkInbound.addEventListener('click', async function () {
          try {
            await fetchGuideStatus();
            renderWizardStep();
            if (state.wizard.status.inbound_count > 0) { toast('已经收到入站消息', 'ok'); } else { toast('还没收到，请再在微信里发一次试试', 'warn'); }
          } catch (e) { toast(e.message, 'err'); }
        });
      }
    }
  }

  async function wizardNext(step, btn) {
    clearWizError();
    btn.disabled = true;
    var original = btn.innerHTML;
    btn.textContent = '正在保存…';
    try {
      var s = state.wizard.status;
      if (step === 1) {
        var route = document.getElementById('wiz-route').value.trim().toLowerCase() || 'notify';
        var ip = document.getElementById('wiz-ip').value.trim();
        await api(botPath(wizardBotId(), ''), { method: 'PUT', body: { route_suffix: route } });
        if (ip) await api('/api/admin/settings', { method: 'PUT', body: { server_public_ip: ip } });
      } else if (step === 2) {
        var corpid = document.getElementById('wiz-corpid').value.trim();
        if (!/^(ww|wx)[0-9A-Za-z]{10,32}$/.test(corpid)) {
          throw new Error('企业 ID 格式看起来不对：通常以 ww 或 wx 开头，只包含字母和数字');
        }
        await api(botPath(wizardBotId(), ''), { method: 'PUT', body: { corpid: corpid } });
      } else if (step === 3) {
        var agentid = Number(document.getElementById('wiz-agentid').value.trim() || 0);
        var secret = document.getElementById('wiz-secret').value.trim();
        if (!agentid || agentid < 1) throw new Error('请填写正确的 AgentId（纯数字）');
        if (!secret && !s.bot.has_secret) throw new Error('请填写应用的 Secret');
        var payload = { agentid: agentid };
        if (secret) payload.corpsecret = secret;
        await api(botPath(wizardBotId(), ''), { method: 'PUT', body: payload });
      } else if (step === 4) {
        var touser = document.getElementById('wiz-touser').value.trim();
        var toparty = document.getElementById('wiz-toparty').value.trim();
        var totag = document.getElementById('wiz-totag').value.trim();
        await api(botPath(wizardBotId(), ''), { method: 'PUT', body: { touser: touser, toparty: toparty, totag: totag } });
      } else if (step === 5) {
        if (!state.wizard.status.bot.has_callback_token || !state.wizard.status.bot.has_callback_aeskey) {
          throw new Error('还没有保存回调 Token 和 EncodingAESKey，请先点上面的生成按钮');
        }
      }
      if (step === 7) {
        navigate('/');
        return;
      }
      await fetchGuideStatus();
      state.wizard.step = Math.min(7, step + 1);
      sessionStorage.setItem(wizardStepKey(), String(state.wizard.step));
      renderWizardStep();
    } catch (e) {
      showWizError(e.message);
      btn.disabled = false;
      btn.innerHTML = original;
    }
  }

  /* ---------------- 发送消息页 ---------------- */

  async function renderSendPage() {
    var view = viewEl();
    view.innerHTML = loadingHTML();
    var bots = [];
    try {
      var resBots = await api('/api/admin/bots');
      bots = resBots.bots || [];
    } catch (e) { bots = []; }
    var qBot = parseInt(queryParam('bot') || '0', 10) || null;
    if (qBot) state.sendBotId = qBot;
    var selected = null;
    if (state.sendBotId) {
      selected = bots.find(function (b) { return b.id === state.sendBotId; }) || null;
    }
    if (!selected && bots.length > 0) {
      selected = bots.find(function (b) { return b.enabled; }) || bots[0];
      state.sendBotId = selected.id;
    }
    var isAdmin = state.user.role === 'admin';
    var botId = selected ? selected.id : 0;
    var routeSuffix = (selected && selected.route_suffix) || 'notify';
    var defaultTo = (selected && selected.touser) || '@all';
    var botSelect = '';
    if (bots.length > 1) {
      botSelect = '<div class="field"><label for="send-bot-select">发送机器人</label><select class="select" id="send-bot-select">' +
        bots.map(function (b) {
          return '<option value="' + b.id + '"' + (b.id === botId ? ' selected' : '') + '>' + esc(b.name) + '（/' + esc(b.route_suffix) + '）' + (b.enabled ? '' : ' · 已停用') + '</option>';
        }).join('') + '</select></div>';
    }
    view.innerHTML =
      '<div class="page-head send-page-head"><div><h1>发送消息</h1><p>在这里手动发一条消息到微信，验证链路是否正常；发送记录会保存在「消息记录」。</p></div></div>' +
      '<div class="card send-card">' +
      '<div class="card-head"><div><h3 class="card-title">发一条消息</h3><p class="card-sub">' + (isAdmin ? '默认发往：' + esc(defaultTo) + '，也可以在下面临时指定接收人。' : '消息会通过机器人发到你的微信。') + '</p></div></div>' +
      botSelect +
      '<div class="field"><span class="field-label">消息类型</span><div class="segmented" id="send-type-seg"><button type="button" class="active" data-type="text">文本</button><button type="button" data-type="markdown">Markdown</button><button type="button" data-type="image">图片</button><button type="button" data-type="textcard">链接卡片</button></div>' +
      '<p class="hint">提示：企业微信客户端支持 Markdown，但推送到微信端时微信不支持显示 Markdown（会提示消息格式不支持），建议使用纯文本并用换行、空行排版。含验证码的消息会自动提取验证码并以纯文本重排（可在「机器人 → 编辑」中关闭）。</p></div>' +
      '<div id="send-text-panel"><div class="field"><label for="send-msg">消息内容</label><textarea class="textarea" id="send-msg" placeholder="输入要推送到微信的内容…" maxlength="4096"></textarea><p class="hint" id="send-len-hint">0 个字符（文本最多 2048 字节，Markdown 最多 4096 字节）</p></div></div>' +
      '<div id="send-image-panel" style="display:none">' +
      '<div class="field"><label for="send-image-file">上传图片（JPEG / PNG，最大 2MB）</label><input class="input" type="file" id="send-image-file" accept="image/jpeg,image/png"></div>' +
      '<div class="field"><label for="send-image-url">或填写图片 URL</label><input class="input mono" id="send-image-url" placeholder="https://example.com/pic.png"></div>' +
      '<p class="hint">图片会先上传到企业微信临时素材再发送；远程 URL 会做内网地址拦截，且只允许 JPEG / PNG。</p>' +
      '<div id="send-image-preview" class="media-preview mt-12"></div></div>' +
      '<div id="send-textcard-panel" style="display:none">' +
      '<div class="field"><label for="send-card-title">卡片标题</label><input class="input" id="send-card-title" maxlength="128" placeholder="例如：服务器告警通知"></div>' +
      '<div class="field"><label for="send-card-desc">卡片描述</label><textarea class="textarea" id="send-card-desc" rows="2" maxlength="512" placeholder="展示在标题下方的摘要说明"></textarea></div>' +
      '<div class="field"><label for="send-card-url">跳转链接</label><input class="input mono" id="send-card-url" placeholder="https://example.com/detail"></div>' +
      '<div class="field" style="max-width:220px"><label for="send-card-btn">按钮文字（可选，最多 4 字）</label><input class="input" id="send-card-btn" maxlength="4" placeholder="详情"></div></div>' +
      '<div class="field"><label for="send-touser">接收对象（可选）</label><input class="input mono" id="send-touser" placeholder="留空使用默认接收对象（' + esc(defaultTo) + '）"></div>' +
      '<details style="margin-bottom:14px"><summary class="small muted" style="cursor:pointer">高级：按部门 / 标签发送（可选）</summary>' +
      '<div class="form-grid mt-12"><div class="field"><label for="send-toparty">部门 ID</label><input class="input mono" id="send-toparty" placeholder="多个用逗号或竖线分隔"></div>' +
      '<div class="field"><label for="send-totag">标签 ID</label><input class="input mono" id="send-totag" placeholder="多个用逗号或竖线分隔"></div></div>' +
      '<p class="hint">填写部门或标签时只按这里和上面的接收对象发送；如果只想发给部门/标签，请保持接收对象留空。</p></details>' +
      '<div id="send-error" class="form-error" role="alert">' + icon('warning', 16) + '<span id="send-error-text"></span></div>' +
      '<div class="form-actions"><button class="btn btn-primary btn-lg" type="button" id="send-btn">' + icon('send', 16) + '发送到微信</button>' +
      (isAdmin ? '<a class="btn btn-ghost" href="/integrations' + (botId ? '?bot=' + botId : '') + '" data-link>推送地址与 sendkey</a>' : '') + '</div>' +
      '<div id="send-result" class="mt-12"></div>' +
      '<div class="send-tips">' +
      '<p>' + icon('info', 15) + '<span>脚本 / 程序也可以推送：调用 <span class="mono">GET/POST /' + esc(routeSuffix) + '</span>，带上 <span class="mono">sendkey</span> 和 <span class="mono">msg</span> 参数即可兼容原来的 WeComchan 用法。</span></p>' +
      '<p>' + icon('shield', 15) + '<span>发送成功、失败原因与来源 IP 都会保存到「消息记录」；需要生成配置示例时请到「通知接入」。</span></p>' +
      '</div></div>';

    var botSelectEl = document.getElementById('send-bot-select');
    if (botSelectEl) {
      botSelectEl.addEventListener('change', function () {
        state.sendBotId = Number(botSelectEl.value);
        renderSendPage();
      });
    }
    var msgType = 'text';
    var selectedImageData = '';
    var seg = document.getElementById('send-type-seg');
    var msgEl = document.getElementById('send-msg');
    var hint = document.getElementById('send-len-hint');
    var textPanel = document.getElementById('send-text-panel');
    var imagePanel = document.getElementById('send-image-panel');
    var cardPanel = document.getElementById('send-textcard-panel');
    function updatePanels() {
      textPanel.style.display = (msgType === 'text' || msgType === 'markdown') ? '' : 'none';
      imagePanel.style.display = msgType === 'image' ? '' : 'none';
      cardPanel.style.display = msgType === 'textcard' ? '' : 'none';
    }
    function updateLen() {
      var bytes = new TextEncoder().encode(msgEl.value).length;
      var limit = msgType === 'markdown' ? 4096 : 2048;
      hint.textContent = msgEl.value.length + ' 个字符 / ' + bytes + ' 字节（上限 ' + limit + ' 字节）';
      hint.style.color = bytes > limit ? 'var(--danger)' : '';
    }
    seg.querySelectorAll('button').forEach(function (b) {
      b.addEventListener('click', function () {
        msgType = b.getAttribute('data-type');
        seg.querySelectorAll('button').forEach(function (x) { x.classList.toggle('active', x === b); });
        msgEl.placeholder = msgType === 'markdown' ? '支持 **加粗**、> 引用、[链接](url) 等企业微信 Markdown 语法…' : '输入要推送到微信的内容…';
        updatePanels();
        updateLen();
      });
    });
    var imageFileEl = document.getElementById('send-image-file');
    var imagePreviewEl = document.getElementById('send-image-preview');
    imageFileEl.addEventListener('change', function () {
      selectedImageData = '';
      imagePreviewEl.innerHTML = '';
      var file = imageFileEl.files && imageFileEl.files[0];
      if (!file) return;
      if (file.size > 2 * 1024 * 1024) {
        toast('图片超过 2MB，请压缩后再上传', 'warn');
        imageFileEl.value = '';
        return;
      }
      var reader = new FileReader();
      reader.onload = function () {
        selectedImageData = String(reader.result || '');
        imagePreviewEl.innerHTML = '<img src="' + esc(selectedImageData) + '" alt="图片预览">';
      };
      reader.onerror = function () { toast('读取图片文件失败', 'err'); };
      reader.readAsDataURL(file);
    });
    msgEl.addEventListener('input', updateLen);
    updatePanels();
    updateLen();

    var sendBtn = document.getElementById('send-btn');
    sendBtn.addEventListener('click', async function () {
      var errBox = document.getElementById('send-error');
      var errText = document.getElementById('send-error-text');
      var resultBox = document.getElementById('send-result');
      errBox.classList.remove('show');
      resultBox.innerHTML = '';
      var msg = msgEl.value;
      var body = { msg_type: msgType };
      if (msgType === 'text' || msgType === 'markdown') {
        if (!msg.trim()) {
          errText.textContent = '请先输入消息内容';
          errBox.classList.add('show');
          return;
        }
        body.msg = msg;
      } else if (msgType === 'image') {
        var imageUrl = document.getElementById('send-image-url').value.trim();
        if (selectedImageData) body.image_base64 = selectedImageData;
        else if (imageUrl) body.image_url = imageUrl;
        else {
          errText.textContent = '请选择一张图片文件，或填写图片 URL';
          errBox.classList.add('show');
          return;
        }
      } else if (msgType === 'textcard') {
        var cardTitle = document.getElementById('send-card-title').value.trim();
        var cardUrl = document.getElementById('send-card-url').value.trim();
        if (!cardTitle || !cardUrl) {
          errText.textContent = '请填写卡片标题和跳转链接';
          errBox.classList.add('show');
          return;
        }
        body.title = cardTitle;
        body.description = document.getElementById('send-card-desc').value.trim();
        body.url = cardUrl;
        body.btntxt = document.getElementById('send-card-btn').value.trim();
      }
      sendBtn.disabled = true;
      sendBtn.textContent = '正在发送…';
      try {
        var to = document.getElementById('send-touser').value.trim();
        if (to) body.touser = to;
        var topartyEl = document.getElementById('send-toparty');
        var totagEl = document.getElementById('send-totag');
        var toparty = topartyEl ? topartyEl.value.trim() : '';
        var totag = totagEl ? totagEl.value.trim() : '';
        if (toparty) body.toparty = toparty;
        if (totag) body.totag = totag;
        var res = await api(botPath(botId, '/test-send'), { method: 'POST', body: body });
        resultBox.innerHTML = '<div class="callout ok">' + icon('check', 17) + '<div><strong>' + esc(res.message || '发送成功') + '</strong><div class="small muted">消息编号 #' + esc(res.message_id) + ' · ' + esc(fmtTime(new Date().toISOString())) + '</div></div></div>';
        toast('消息已发送', 'ok');
      } catch (e) {
        errText.textContent = e.message;
        errBox.classList.add('show');
      } finally {
        sendBtn.disabled = false;
        sendBtn.innerHTML = icon('send', 16) + '发送到微信';
      }
    });
  }

  /* ---------------- 消息记录页 ---------------- */

  /* 按 UTF-8 字节上限安全截断字符串（用于发送摘要前对齐企业微信 2048 字节限制）。 */
  function truncateBytesJS(text, maxBytes) {
    var encoder = new TextEncoder();
    if (encoder.encode(text).length <= maxBytes) return text;
    var chars = Array.from(text);
    var out = '';
    for (var i = 0; i < chars.length; i++) {
      var next = out + chars[i];
      if (encoder.encode(next).length > maxBytes) break;
      out = next;
    }
    return out.replace(/\s+$/, '');
  }

  /* 打开管理员手动 AI 消息摘要弹窗：生成预览并可选发送到指定机器人的默认接收对象。 */
  function openAISummaryModal(bots) {
    var defaultBotId = state.messages.botId ? String(state.messages.botId) : (bots.length ? String(bots[0].id) : '0');
    var botOptions = '<option value="0"' + (defaultBotId === '0' ? ' selected' : '') + '>全部机器人（仅摘要，不可发送）</option>' +
      bots.map(function (b) {
        return '<option value="' + b.id + '"' + (String(b.id) === defaultBotId ? ' selected' : '') + '>' + esc(b.name) + '（/' + esc(b.route_suffix) + '）</option>';
      }).join('');
    openModal({
      title: 'AI 消息摘要',
      wide: true,
      bodyHtml:
        '<p class="hint">由管理员手动触发，需先在「系统设置 → AI 辅助」启用 AI 并勾选知情同意。生成时会将所选范围内的文本消息发送给 AI 服务商；结果仅在此预览，不会自动发送。</p>' +
        '<div class="form-grid"><div class="field"><label for="ai-summary-range">时间范围（Asia/Shanghai）</label>' +
        '<select class="select" id="ai-summary-range"><option value="today">今天</option><option value="yesterday">昨天</option><option value="7d">最近 7 天</option></select></div>' +
        '<div class="field"><label for="ai-summary-bot">机器人范围 / 发送目标</label><select class="select" id="ai-summary-bot">' + botOptions + '</select></div></div>' +
        '<div class="form-actions"><button class="btn btn-primary" type="button" id="ai-summary-run">' + icon('wizard', 15) + '生成摘要</button></div>' +
        '<div class="form-error" id="ai-summary-error" role="alert"><span id="ai-summary-error-text"></span></div>' +
        '<div id="ai-summary-meta" class="small muted mt-8"></div>' +
        '<div class="field mt-8"><label for="ai-summary-text">摘要结果（可编辑）</label><textarea class="textarea" id="ai-summary-text" rows="12" placeholder="点击「生成摘要」后在此预览结果"></textarea></div>' +
        '<div class="form-actions"><button class="btn btn-soft" type="button" id="ai-summary-send" disabled>' + icon('send', 15) + '发送到微信</button>' +
        '<span class="small muted">发送到所选机器人的默认接收对象（纯文本，最多 2048 字节）</span></div>',
      footerHtml: '<button class="btn btn-ghost" type="button" data-modal-close>关闭</button>'
    });
    var rangeEl = document.getElementById('ai-summary-range');
    var botEl = document.getElementById('ai-summary-bot');
    var runBtn = document.getElementById('ai-summary-run');
    var sendBtn = document.getElementById('ai-summary-send');
    var errorBox = document.getElementById('ai-summary-error');
    var errorText = document.getElementById('ai-summary-error-text');
    var metaEl = document.getElementById('ai-summary-meta');
    var textEl = document.getElementById('ai-summary-text');
    var rangeLabels = { today: '今天', yesterday: '昨天', '7d': '最近 7 天' };
    function syncSendState() {
      sendBtn.disabled = !textEl.value.trim();
    }
    textEl.addEventListener('input', syncSendState);
    runBtn.addEventListener('click', async function () {
      errorBox.classList.remove('show');
      runBtn.disabled = true;
      metaEl.textContent = '正在生成摘要，请稍候…';
      try {
        var res = await api('/api/admin/ai/summary', {
          method: 'POST',
          body: { range: rangeEl.value, bot_id: Number(botEl.value) || 0 }
        });
        textEl.value = res.text || '';
        syncSendState();
        var usage = res.usage || {};
        metaEl.textContent = '范围：' + (rangeLabels[res.range] || res.range) + ' · 纳入 ' + (res.message_count || 0) + ' 条消息' +
          (res.truncated ? '（已截断部分较早消息）' : '') + ' · 模型 ' + (res.model || '—') +
          ' · tokens ' + (usage.prompt_tokens || 0) + '/' + (usage.completion_tokens || 0);
        toast('摘要已生成', 'ok');
      } catch (e) {
        metaEl.textContent = '';
        errorText.textContent = e.message;
        errorBox.classList.add('show');
      } finally { runBtn.disabled = false; }
    });
    sendBtn.addEventListener('click', async function () {
      errorBox.classList.remove('show');
      var botId = Number(botEl.value) || 0;
      if (!botId) {
        errorText.textContent = '发送到微信前请选择具体机器人';
        errorBox.classList.add('show');
        return;
      }
      var text = textEl.value.trim();
      if (!text) { toast('摘要内容为空，无法发送', 'warn'); return; }
      var sendText = truncateBytesJS(text, 2048);
      var target = bots.find(function (b) { return b.id === botId; });
      var targetName = target ? target.name : ('#' + botId);
      if (!window.confirm('确认把摘要发送到「' + targetName + '」的默认接收对象？' + (sendText.length !== text.length ? '\n\n内容超过 2048 字节，将截断后发送。' : ''))) {
        return;
      }
      sendBtn.disabled = true;
      try {
        await api(botPath(botId, '/test-send'), { method: 'POST', body: { msg_type: 'text', msg: sendText } });
        toast('摘要已发送到微信', 'ok');
        metaEl.textContent = (metaEl.textContent ? metaEl.textContent + ' · ' : '') + '已发送到「' + targetName + '」';
      } catch (e) {
        errorText.textContent = e.message;
        errorBox.classList.add('show');
      } finally { syncSendState(); }
    });
  }

  async function renderMessagesPage() {
    var view = viewEl();
    var qBot = queryParam('bot');
    if (qBot) state.messages.botId = qBot;
    var bots = [];
    try {
      var rb = await api('/api/admin/bots');
      bots = rb.bots || [];
    } catch (e) { bots = []; }
    var botSelect = '';
    if (bots.length > 0) {
      botSelect = '<select class="select" id="msg-bot" aria-label="机器人筛选"><option value="">全部机器人</option>' +
        bots.map(function (b) {
          var sel = String(state.messages.botId) === String(b.id) ? ' selected' : '';
          return '<option value="' + b.id + '"' + sel + '>' + esc(b.name) + '（/' + esc(b.route_suffix) + '）</option>';
        }).join('') + '</select>';
    }
    var typeOptions = [['', '全部类型'], ['text', '文本'], ['markdown', 'Markdown'], ['textcard', '链接卡片'], ['image', '图片'], ['voice', '语音'], ['video', '视频'], ['file', '文件'], ['location', '位置'], ['link', '链接'], ['event', '事件']];
    var sourceOptions = [['', '全部来源'], ['api', '外部程序推送（Webhook）'], ['test', '系统测试发送'], ['webhook', '回调/入站'], ['admin', '管理页发送'], ['web', '管理页发送（旧记录）'], ['keyword', '自动回复'], ['schedule', '定时发送'], ['dev', '开发模拟'], ['wecom', '微信入站']];
    var typeSelect = '<select class="select" id="msg-type" aria-label="消息类型筛选">' + typeOptions.map(function (o) {
      return '<option value="' + o[0] + '"' + (state.messages.type === o[0] ? ' selected' : '') + '>' + o[1] + '</option>';
    }).join('') + '</select>';
    var sourceSelect = '<select class="select" id="msg-source" aria-label="来源筛选">' + sourceOptions.map(function (o) {
      return '<option value="' + o[0] + '"' + (state.messages.source === o[0] ? ' selected' : '') + '>' + o[1] + '</option>';
    }).join('') + '</select>';
    var mediaSelect = '<select class="select" id="msg-media" aria-label="媒体筛选"><option value="">全部消息</option><option value="1"' + (state.messages.hasMedia ? ' selected' : '') + '>仅含媒体</option></select>';
    view.innerHTML =
      '<div class="page-head"><div><h1>消息记录</h1><p>所有推送出去的消息和从微信收到的回复都会保存在这里；点击任意一行可查看详情与关联回复。</p></div>' +
      '<div class="page-actions">' +
      (state.user && state.user.role === 'admin' ? '<button class="btn btn-soft" type="button" id="msg-ai-summary">' + icon('wizard', 15) + 'AI 摘要</button>' : '') +
      '<button class="btn btn-ghost" type="button" id="msg-refresh">' + icon('refresh', 15) + '刷新</button>' +
      '<button class="btn btn-ghost" type="button" id="msg-export-csv">导出 CSV</button>' +
      '<button class="btn btn-ghost" type="button" id="msg-export-json">导出 JSON</button></div></div>' +
      '<div class="card">' +
      '<form id="msg-filter" class="filter-bar" role="search">' +
      '<div class="filter-row filter-row-main">' +
      '<div class="search-box">' + icon('search', 16).replace('class="icon"', 'class="icon search-icon"') + '<input class="input" id="msg-q" placeholder="搜索消息内容、来源说明或来源 IP…" value="' + esc(state.messages.q) + '"></div>' +
      '<div class="segmented" id="msg-dir-seg"><button type="button" data-dir="" class="' + (state.messages.direction === '' ? 'active' : '') + '">全部</button><button type="button" data-dir="in" class="' + (state.messages.direction === 'in' ? 'active' : '') + '">收到</button><button type="button" data-dir="out" class="' + (state.messages.direction === 'out' ? 'active' : '') + '">发出</button></div>' +
      '</div>' +
      '<div class="filter-grid">' +
      botSelect + typeSelect + sourceSelect + mediaSelect +
      '<div class="date-range">' +
      '<input class="input date-input" type="date" id="msg-from" aria-label="开始日期" value="' + esc(state.messages.from) + '">' +
      '<span class="muted small">至</span>' +
      '<input class="input date-input" type="date" id="msg-to" aria-label="结束日期" value="' + esc(state.messages.to) + '">' +
      '</div>' +
      '<div class="filter-actions"><button class="btn btn-soft btn-sm" type="submit">' + icon('search', 14) + '搜索</button>' +
      '<button class="btn btn-ghost btn-sm" type="button" id="msg-reset">重置</button></div>' +
      '</div></form>' +
      '<div id="msg-area">' + loadingHTML() + '</div>' +
      '<div class="pagination" id="msg-pagination"></div></div>';

    var msgBotEl = document.getElementById('msg-bot');
    if (msgBotEl) {
      msgBotEl.addEventListener('change', function () {
        state.messages.botId = msgBotEl.value;
        state.messages.page = 1;
        loadMessages();
      });
    }
    var dir = state.messages.direction;
    var dirSeg = document.getElementById('msg-dir-seg');
    dirSeg.querySelectorAll('button').forEach(function (b) {
      b.addEventListener('click', function () {
        dir = b.getAttribute('data-dir');
        state.messages.direction = dir;
        state.messages.page = 1;
        dirSeg.querySelectorAll('button').forEach(function (x) { x.classList.toggle('active', x === b); });
        loadMessages();
      });
    });

    function readFilters() {
      state.messages.q = document.getElementById('msg-q').value.trim();
      state.messages.from = document.getElementById('msg-from').value;
      state.messages.to = document.getElementById('msg-to').value;
      state.messages.type = document.getElementById('msg-type').value;
      state.messages.source = document.getElementById('msg-source').value;
      state.messages.hasMedia = document.getElementById('msg-media').value === '1';
    }

    function buildFilterParams(includePaging) {
      var params = new URLSearchParams();
      if (includePaging) {
        params.set('page', String(state.messages.page));
        params.set('size', String(state.messages.size));
      }
      if (state.messages.q) params.set('q', state.messages.q);
      if (state.messages.direction) params.set('direction', state.messages.direction);
      if (state.messages.botId) params.set('bot_id', state.messages.botId);
      if (state.messages.type) params.set('type', state.messages.type);
      if (state.messages.source) params.set('source', state.messages.source);
      if (state.messages.hasMedia) params.set('has_media', '1');
      if (state.messages.from) params.set('from', state.messages.from);
      if (state.messages.to) params.set('to', state.messages.to);
      return params;
    }

    document.getElementById('msg-type').addEventListener('change', function () { readFilters(); state.messages.page = 1; loadMessages(); });
    document.getElementById('msg-source').addEventListener('change', function () { readFilters(); state.messages.page = 1; loadMessages(); });
    document.getElementById('msg-media').addEventListener('change', function () { readFilters(); state.messages.page = 1; loadMessages(); });
    function exportMessages(format) {
      readFilters();
      var params = buildFilterParams(false);
      params.set('format', format);
      window.location.href = '/api/admin/messages/export?' + params.toString();
      toast('已开始导出 ' + format.toUpperCase() + ' 文件', 'ok');
    }
    document.getElementById('msg-export-csv').addEventListener('click', function () { exportMessages('csv'); });
    document.getElementById('msg-export-json').addEventListener('click', function () { exportMessages('json'); });

    async function loadMessages(silent) {
      var area = document.getElementById('msg-area');
      if (!silent) area.innerHTML = loadingHTML();
      var params = buildFilterParams(true);
      try {
        var data = await api('/api/admin/messages?' + params.toString());
        state.messages.items = data.messages || [];
        state.messages.total = data.total || 0;
        var pages = Math.max(1, Math.ceil(state.messages.total / state.messages.size));
        if (state.messages.page > pages) {
          state.messages.page = pages;
          return loadMessages(silent);
        }
        if (state.messages.items.length === 0) {
          area.innerHTML = '<div class="empty-state"><div class="empty-icon">' + icon('inbox', 22) + '</div><h3>没有找到消息</h3><p>换个关键词、日期或方向再试试。</p></div>';
        } else {
          area.innerHTML = '<div class="msg-table-wrap"><table class="msg-table"><thead><tr><th>时间</th><th>方向</th><th>来源</th><th>类型</th><th>机器人</th><th>对方</th><th>内容</th><th>状态</th></tr></thead><tbody>' +
            state.messages.items.map(function (m) { return messageRowHTML(m); }).join('') + '</tbody></table></div>';
          bindMessageRows(area, state.messages.items);
        }
        document.getElementById('msg-pagination').innerHTML =
          '<span>共 ' + state.messages.total + ' 条 · 第 ' + state.messages.page + ' / ' + pages + ' 页</span>' +
          '<div class="pagination-btns"><button class="btn btn-ghost btn-sm" type="button" id="msg-prev"' + (state.messages.page <= 1 ? ' disabled' : '') + '>' + icon('arrowLeft', 14) + '上一页</button>' +
          '<button class="btn btn-ghost btn-sm" type="button" id="msg-next"' + (state.messages.page >= pages ? ' disabled' : '') + '>下一页' + icon('arrowRight', 14) + '</button></div>';
        var prev = document.getElementById('msg-prev');
        var next = document.getElementById('msg-next');
        if (prev) prev.addEventListener('click', function () { state.messages.page -= 1; loadMessages(); });
        if (next) next.addEventListener('click', function () { state.messages.page += 1; loadMessages(); });
      } catch (e) {
        if (!silent) area.innerHTML = errorHTML(e.message);
      }
    }

    document.getElementById('msg-filter').addEventListener('submit', function (e) {
      e.preventDefault();
      readFilters();
      state.messages.page = 1;
      loadMessages();
    });
    document.getElementById('msg-reset').addEventListener('click', function () {
      document.getElementById('msg-q').value = '';
      document.getElementById('msg-from').value = '';
      document.getElementById('msg-to').value = '';
      document.getElementById('msg-dir-seg').querySelectorAll('button').forEach(function (b, i) { b.classList.toggle('active', i === 0); });
      state.messages.direction = '';
      state.messages.q = '';
      state.messages.from = '';
      state.messages.to = '';
      state.messages.botId = '';
      state.messages.type = '';
      state.messages.source = '';
      state.messages.hasMedia = false;
      var msgBotReset = document.getElementById('msg-bot');
      if (msgBotReset) msgBotReset.value = '';
      var typeReset = document.getElementById('msg-type');
      if (typeReset) typeReset.value = '';
      var sourceReset = document.getElementById('msg-source');
      if (sourceReset) sourceReset.value = '';
      var mediaReset = document.getElementById('msg-media');
      if (mediaReset) mediaReset.value = '';
      state.messages.page = 1;
      loadMessages();
    });
    document.getElementById('msg-refresh').addEventListener('click', function () { readFilters(); loadMessages(); });
    var aiSummaryBtn = document.getElementById('msg-ai-summary');
    if (aiSummaryBtn) {
      aiSummaryBtn.addEventListener('click', function () { openAISummaryModal(bots); });
    }

    loadMessages();
    var poll = setInterval(function () {
      if (document.hidden || state.modal) return;
      var active = document.activeElement;
      if (active && (active.tagName === 'INPUT' || active.tagName === 'TEXTAREA')) return;
      loadMessages(true);
    }, 6000);
    registerCleanup(function () { clearInterval(poll); });
  }

  /* ---------------- 接入后端页 ---------------- */

  async function renderIntegrationsPage() {
    if (!window.WCIntegrations || typeof window.WCIntegrations.mount !== 'function') {
      viewEl().innerHTML = errorHTML('页面脚本没有加载完整，请强制刷新后重试。');
      return;
    }
    var view = viewEl();
    return window.WCIntegrations.mount(view, {
      api: api, esc: esc, icon: icon, toast: toast,
      confirmDialog: confirmDialog, openModal: openModal, closeModal: closeModal,
      registerCleanup: registerCleanup, navigate: navigate, fmtTime: fmtTime
    });
  }

  /* ---------------- 机器人管理页 ---------------- */

  async function renderBotsPage() {
    var view = viewEl();
    view.innerHTML = loadingHTML();
    var bots = [];
    try {
      var res = await api('/api/admin/bots');
      bots = res.bots || [];
    } catch (e) {
      view.innerHTML = errorHTML(e.message);
      return;
    }
    var cards = bots.map(function (b) {
      var badges = '';
      badges += b.enabled ? '<span class="badge ok"><span class="dot"></span>启用中</span>' : '<span class="badge err">已停用</span>';
      if (b.is_default) badges += '<span class="badge accent">默认</span>';
      var readiness = '';
      readiness += b.configured ? '<span class="badge ok">凭据已配置</span>' : '<span class="badge warn">凭据未配置</span>';
      readiness += b.callback_ready ? '<span class="badge ok">回调凭据已生成</span>' : '<span class="badge">回调未配置</span>';
      readiness += b.webhook_configured ? '<span class="badge ok">转发已配置</span>' : '<span class="badge">转发未配置</span>';
      readiness += b.captcha_extract_enabled !== false ? '<span class="badge ok">验证码提取</span>' : '<span class="badge">验证码提取已关</span>';
      var verifyLine = '';
      if (b.token_verified_at) verifyLine += '<span>凭据已验证 ' + esc(fmtShort(b.token_verified_at)) + '</span>';
      if (b.callback_verified_at) verifyLine += '<span>回调已验证 ' + esc(fmtShort(b.callback_verified_at)) + '</span>';
      if (b.test_sent_at) verifyLine += '<span>最近测试 ' + esc(fmtShort(b.test_sent_at)) + '</span>';
      var deleteDisabled = bots.length <= 1 ? ' disabled title="至少需要保留一个机器人"' : '';
      return '<div class="card bot-card" data-bot-card="' + b.id + '">' +
        '<div class="bot-card-head"><div><div class="bot-card-title">' + esc(b.name) + '</div>' +
        '<div class="bot-card-route mono small">推送 /' + esc(b.route_suffix) + ' · 回调 /' + esc(b.route_suffix) + '/callback</div></div>' +
        '<div class="flex gap-8 wrap">' + badges + '</div></div>' +
        '<div class="tag-list">' + readiness + '</div>' +
        '<div class="bot-stats"><span>' + icon('inbox', 13) + ' 消息 ' + (b.message_count || 0) + '</span><span>' + icon('wizard', 13) + ' 自动回复规则 ' + (b.keyword_count || 0) + '</span></div>' +
        (verifyLine ? '<div class="bot-verify small muted">' + verifyLine + '</div>' : '') +
        '<div class="bot-card-actions">' +
        '<a class="btn btn-primary btn-sm" href="/setup-wizard?bot=' + b.id + '" data-link>配置向导</a>' +
        '<a class="btn btn-ghost btn-sm" href="/send?bot=' + b.id + '" data-link>发送消息</a>' +
        '<a class="btn btn-ghost btn-sm" href="/messages?bot=' + b.id + '" data-link>查看消息</a>' +
        '<a class="btn btn-ghost btn-sm" href="/integrations?bot=' + b.id + '" data-link>接入后端</a>' +
        '<button class="btn btn-ghost btn-sm" type="button" data-bot-edit="' + b.id + '">编辑</button>' +
        '<button class="btn btn-danger btn-sm" type="button" data-bot-delete="' + b.id + '"' + deleteDisabled + '>删除</button>' +
        '</div></div>';
    }).join('');
    view.innerHTML =
      '<div class="page-head"><div><h1>机器人</h1><p>每个机器人对应一个企业微信自建应用，拥有独立凭据、回调地址、sendkey 与自动回复规则。</p></div>' +
      '<div class="page-actions"><button class="btn btn-primary" type="button" id="bots-add">' + icon('plus', 16) + '添加机器人</button></div></div>' +
      (bots.length === 0 ? '<div class="card"><div class="empty-state"><div class="empty-icon">' + icon('chat', 22) + '</div><h3>还没有机器人</h3><p>点击右上角「添加机器人」创建一个。</p></div></div>' : '<div class="bot-grid">' + cards + '</div>');

    document.getElementById('bots-add').addEventListener('click', function () { navigate('/setup-wizard?new=1'); });
    view.querySelectorAll('[data-bot-edit]').forEach(function (btn) {
      btn.addEventListener('click', function () {
        var id = Number(btn.getAttribute('data-bot-edit'));
        var target = bots.find(function (x) { return x.id === id; });
        if (target) openBotModal(target);
      });
    });
    view.querySelectorAll('[data-bot-delete]').forEach(function (btn) {
      btn.addEventListener('click', async function () {
        var id = Number(btn.getAttribute('data-bot-delete'));
        var target = bots.find(function (x) { return x.id === id; });
        if (!target) return;
        var ok = await confirmDialog({
          title: '删除机器人 ' + target.name + '？',
          message: '删除后该机器人会立即停用，不能再发送或接收消息；历史消息、投递记录与关键词规则仍会保留但不再生效，推送路径也不会被复用。',
          confirmText: '删除机器人',
          danger: true
        });
        if (!ok) return;
        try {
          await api('/api/admin/bots/' + id, { method: 'DELETE' });
          toast('机器人已删除', 'ok');
          state.messages.botId = '';
          renderBotsPage();
        } catch (e) { toast(e.message, 'err'); }
      });
    });
  }

  function openBotModal(bot) {
    // 新增只走统一的配置向导；这个弹窗只负责已有应用的高级字段编辑。
    if (!bot) { navigate('/setup-wizard?new=1'); return; }
    var isEdit = !!bot;
    var b = bot || { name: '', route_suffix: '', corpid: '', agentid: '', touser: '@all', toparty: '', totag: '', enabled: true };
    openModal({
      title: isEdit ? '编辑机器人 · ' + b.name : '添加机器人',
      wide: true,
      bodyHtml:
        '<div class="form-grid"><div class="field"><label for="bot-name">机器人名称</label><input class="input" id="bot-name" maxlength="40" placeholder="例如：运维通知" value="' + esc(b.name) + '"></div>' +
        '<div class="field"><label for="bot-route">推送路径后缀</label><input class="input mono" id="bot-route" maxlength="32" placeholder="例如 ops" value="' + esc(b.route_suffix) + '"><p class="hint">推送地址 /&lt;后缀&gt;，回调地址 /&lt;后缀&gt;/callback，不能与页面或其他机器人重复。</p></div></div>' +
        '<div class="form-grid"><div class="field"><label for="bot-corpid">企业 ID（corpid）</label><input class="input mono" id="bot-corpid" autocomplete="off" placeholder="ww 或 wx 开头" value="' + esc(b.corpid) + '"></div>' +
        '<div class="field"><label for="bot-agentid">AgentId</label><input class="input mono" id="bot-agentid" inputmode="numeric" placeholder="例如 1000002" value="' + esc(b.agentid || '') + '"></div></div>' +
        '<div class="field"><label for="bot-secret">应用 Secret</label><input class="input mono" id="bot-secret" type="password" autocomplete="off" placeholder="' + (isEdit && b.has_secret ? '已保存，留空表示不修改' : '粘贴应用的 Secret（也可以稍后在向导里填写）') + '"></div>' +
        '<div class="form-grid"><div class="field"><label for="bot-touser">默认成员接收对象</label><input class="input mono" id="bot-touser" placeholder="@all" value="' + esc(b.touser || '') + '"></div>' +
        '<div class="field"><label for="bot-toparty">默认部门 ID（可选）</label><input class="input mono" id="bot-toparty" placeholder="多个用逗号或竖线分隔" value="' + esc(b.toparty || '') + '"></div></div>' +
        '<div class="field" style="max-width:260px"><label for="bot-totag">默认标签 ID（可选）</label><input class="input mono" id="bot-totag" placeholder="多个用逗号或竖线分隔" value="' + esc(b.totag || '') + '"></div>' +
        '<div class="field"><label class="switch"><input type="checkbox" id="bot-enabled"' + (b.enabled ? ' checked' : '') + '><span class="switch-track"></span><span>启用这个机器人</span></label></div>' +
        '<div class="field"><label class="switch"><input type="checkbox" id="bot-captcha"' + (b.captcha_extract_enabled !== false ? ' checked' : '') + '><span class="switch-track"></span><span>自动提取验证码并重排（推荐）</span></label>' +
        '<p class="hint">开启后，发往微信的文本 / Markdown 消息若识别到验证码，会自动改为纯文本并把验证码放到最前，空两行后显示短信原文，方便直接复制验证码；关闭后保持原内容与格式。</p></div>' +
        '<p class="hint">保存后可在「配置向导」里逐步验证凭据、生成回调 Token / EncodingAESKey、配置转发与 sendkey。</p>' +
        '<div class="form-error" id="bot-modal-error" role="alert"><span id="bot-modal-error-text"></span></div>',
      footerHtml: '<button class="btn btn-ghost" type="button" data-modal-close>取消</button><button class="btn btn-primary" type="button" id="bot-modal-submit">' + (isEdit ? '保存修改' : '创建机器人') + '</button>'
    });
    document.getElementById('bot-modal-submit').addEventListener('click', async function () {
      var btn = this;
      var errBox = document.getElementById('bot-modal-error');
      var errText = document.getElementById('bot-modal-error-text');
      errBox.classList.remove('show');
      var payload = {
        name: document.getElementById('bot-name').value.trim(),
        route_suffix: document.getElementById('bot-route').value.trim().toLowerCase(),
        corpid: document.getElementById('bot-corpid').value.trim(),
        agentid: Number(document.getElementById('bot-agentid').value.trim() || 0),
        touser: document.getElementById('bot-touser').value.trim(),
        toparty: document.getElementById('bot-toparty').value.trim(),
        totag: document.getElementById('bot-totag').value.trim(),
        enabled: document.getElementById('bot-enabled').checked,
        captcha_extract_enabled: document.getElementById('bot-captcha').checked
      };
      var secret = document.getElementById('bot-secret').value.trim();
      if (secret) payload.corpsecret = secret;
      if (!payload.route_suffix) {
        errText.textContent = '请填写推送路径后缀';
        errBox.classList.add('show');
        return;
      }
      btn.disabled = true;
      try {
        if (isEdit) {
          await api('/api/admin/bots/' + b.id, { method: 'PUT', body: payload });
          toast('机器人已更新', 'ok');
        } else {
          await api('/api/admin/bots', { method: 'POST', body: payload });
          toast('机器人已创建', 'ok');
        }
        closeModal();
        renderBotsPage();
      } catch (e) {
        errText.textContent = e.message;
        errBox.classList.add('show');
        btn.disabled = false;
      }
    });
  }

  /* ---------------- 自动回复页 ---------------- */

  var MATCH_TYPE_LABELS = { exact: '精确匹配', contains: '包含匹配', prefix: '前缀匹配', regex: '正则匹配', all: '任意消息' };
  var REPLY_TYPE_LABELS = { text: '文本', markdown: 'Markdown', textcard: '链接卡片' };
  var TRIGGER_TYPE_LABELS = { text: '仅文本消息', image: '仅图片消息', any: '文本或图片' };

  // renderRuleTestResult 渲染规则命中测试结果（命中规则、捕获组、正则命中与实际发送预览）。
  // 参数：box 为结果容器元素；res 为测试接口返回的数据。
  // 返回值：无。
  function renderRuleTestResult(box, res) {
    if (!res || !res.matched || !res.rule) {
      box.innerHTML = '<div class="callout">' + icon('info', 17) + '<div>没有命中任何启用中的规则。</div></div>';
      return;
    }
    var rule = res.rule;
    var reply = res.reply || { type: rule.reply_type, content: rule.reply_content };
    var parts = [];
    if (rule.match_type === 'regex' && res.regex_hits && res.regex_hits.length) {
      var hits = res.regex_hits.map(function (h, i) { return (h ? '✓ ' : '✗ ') + (rule.keywords[i] || ''); });
      parts.push('<div class="small muted">正则命中：' + esc(hits.join('　')) + '</div>');
    }
    if (rule.match_type === 'regex' && res.captures && res.captures.length) {
      var capText = res.captures.map(function (c, i) { return '{{match' + (i + 1) + '}}=' + (c || '（空）'); }).join('　');
      parts.push('<div class="small muted">捕获组：' + esc(capText) + '</div>');
    }
    if (res.match0) parts.push('<div class="small muted">命中内容：' + esc(res.match0) + '</div>');
    var previewBody = '';
    if (reply.type === 'textcard') {
      previewBody = '[链接卡片] ' + (reply.title || '') + '\n' + (reply.description || '') + '\n' + (reply.url || '') + '\n按钮：' + (reply.btntxt || '详情');
    } else {
      previewBody = reply.content || '';
    }
    var bodyHtml = '<div class="secret-box mt-8" style="margin-bottom:0"><div class="secret-value pre-wrap" style="font-family:var(--font)">' + esc(previewBody) + '</div></div>';
    if (res.final) {
      bodyHtml = '<div class="small muted" style="margin-top:8px">实际发送（' + esc(res.final.msg_type) + (res.final.captcha_extracted ? ' · 已提取验证码' : '') + '）：</div>' +
        '<div class="secret-box mt-8" style="margin-bottom:0"><div class="secret-value pre-wrap" style="font-family:var(--font)">' + esc(res.final.content || previewBody) + '</div></div>';
    }
    box.innerHTML = '<div class="callout ok">' + icon('check', 17) + '<div><strong>命中规则「' + esc(rule.name) + '」</strong>（' + esc(MATCH_TYPE_LABELS[rule.match_type] || rule.match_type) + ' · ' + esc(REPLY_TYPE_LABELS[reply.type] || reply.type) + '）' +
      (parts.length ? '<div class="mt-8">' + parts.join('') + '</div>' : '') + bodyHtml + '</div></div>';
  }

  // 自动回复页面交给独立模块渲染：列表页解释工作流程，规则配置使用四步向导，避免一屏长表单。
  async function renderAutoReplyPage() {
    var view = viewEl();
    if (!window.WCAutoReply) {
      view.innerHTML = errorHTML('页面脚本没有加载完整，请强制刷新后重试。');
      return;
    }
    try {
      await window.WCAutoReply.mount(view, {
        api: api,
        esc: esc,
        icon: icon,
        toast: toast,
        state: state,
        queryParam: queryParam,
        fmtShort: fmtShort,
        confirmDialog: confirmDialog,
        loadingHTML: loadingHTML,
        errorHTML: errorHTML,
        renderRuleTestResult: renderRuleTestResult
      });
    } catch (e) {
      console.error('渲染自动回复页面失败', e);
      view.innerHTML = errorHTML(e.message || '加载自动回复页面失败');
    }
  }

  /* ---------------- 定时发送页 ---------------- */

  var SCHEDULE_TYPE_LABELS = { once: '一次性', daily: '每天', weekly: '每周', cron: 'Cron 表达式' };
  var SCHEDULE_STATUS_LABELS = { running: '执行中', success: '成功', failed: '失败', missed: '已错过', done: '已完成' };
  var SCHEDULE_WEEKDAY_LABELS = ['一', '二', '三', '四', '五', '六', '日'];

  // scheduleSummary 生成调度规则的可读描述。
  // 参数：sm 为定时计划；返回值：描述文本。
  function scheduleSummary(sm) {
    if (sm.schedule_type === 'once') return '执行时间：' + fmtShort(sm.run_at) + '（' + (sm.timezone || 'Asia/Shanghai') + '）';
    if (sm.schedule_type === 'daily') return '每天 ' + (sm.time_of_day || '—');
    if (sm.schedule_type === 'weekly') {
      var days = (sm.weekdays || []).map(function (d) { return '周' + (SCHEDULE_WEEKDAY_LABELS[d - 1] || d); }).join('、');
      return '每周 ' + (days || '—') + ' ' + (sm.time_of_day || '');
    }
    return 'Cron：' + (sm.cron_expr || '—');
  }

  // schedulePayloadSummary 生成定时消息内容摘要。
  // 参数：sm 为定时计划；返回值：摘要文本。
  function schedulePayloadSummary(sm) {
    var p = sm.payload || {};
    if (p.msg_type === 'textcard') return '[链接卡片] ' + (p.title || '');
    var c = p.content || '';
    return c.length > 42 ? c.slice(0, 42) + '…' : c;
  }

  // scheduleStatusBadge 渲染计划最近执行状态徽标。
  // 参数：sm 为定时计划；返回值：徽标 HTML。
  function scheduleStatusBadge(sm) {
    var st = sm.last_status || '';
    if (!st) return '<span class="badge">尚未执行</span>';
    var cls = st === 'success' ? 'ok' : st === 'failed' || st === 'missed' ? 'err' : 'warn';
    var title = sm.last_error ? ' title="' + esc(sm.last_error) + '"' : '';
    return '<span class="badge ' + cls + '"' + title + '>' + esc(SCHEDULE_STATUS_LABELS[st] || st) + '</span>';
  }

  // toZoneInputValue 将 UTC RFC3339 时间转换为指定时区的 datetime-local 输入值（YYYY-MM-DDTHH:mm）。
  // 参数：iso 为时间字符串；tz 为 IANA 时区；返回值：输入值字符串。
  function toZoneInputValue(iso, tz) {
    if (!iso) return '';
    var d = new Date(iso);
    if (isNaN(d.getTime())) return '';
    try {
      var fmt = new Intl.DateTimeFormat('en-CA', {
        timeZone: tz || 'Asia/Shanghai', year: 'numeric', month: '2-digit', day: '2-digit',
        hour: '2-digit', minute: '2-digit', hour12: false
      });
      var parts = {};
      fmt.formatToParts(d).forEach(function (p) { parts[p.type] = p.value; });
      var hour = parts.hour === '24' ? '00' : parts.hour;
      return parts.year + '-' + parts.month + '-' + parts.day + 'T' + hour + ':' + parts.minute;
    } catch (e) {
      var pad = function (n) { return (n < 10 ? '0' : '') + n; };
      return d.getFullYear() + '-' + pad(d.getMonth() + 1) + '-' + pad(d.getDate()) + 'T' + pad(d.getHours()) + ':' + pad(d.getMinutes());
    }
  }

  async function renderSchedulesPage() {
    var view = viewEl();
    view.innerHTML = loadingHTML();
    var bots = [];
    try {
      var rb = await api('/api/admin/bots');
      bots = rb.bots || [];
    } catch (e) { bots = []; }
    var list = [];
    try {
      var data = await api('/api/admin/schedules');
      list = data.schedules || [];
    } catch (e) {
      view.innerHTML = errorHTML(e.message);
      return;
    }
    var tableHTML;
    if (list.length === 0) {
      tableHTML = '<div class="empty-state"><div class="empty-icon">' + icon('clock', 22) + '</div><h3>还没有定时计划</h3><p>可以创建一次性提醒、每天/每周固定时间发送，或使用 Cron 表达式定时推送消息。</p></div>';
    } else {
      var rows = list.map(function (sm) {
        var latest = (sm.recent_runs && sm.recent_runs[0]) ? sm.recent_runs[0] : null;
        var latestHTML = latest ? '<span class="badge ' + (latest.status === 'success' ? 'ok' : latest.status === 'failed' || latest.status === 'missed' ? 'err' : 'warn') + '">' + esc(SCHEDULE_STATUS_LABELS[latest.status] || latest.status) + '</span> <span class="small muted">' + esc(fmtShort(latest.started_at)) + '</span>' : '<span class="small muted">暂无</span>';
        if (sm.last_error) latestHTML += '<div class="small" style="color:var(--danger)">' + esc(sm.last_error) + '</div>';
        return '<tr>' +
          '<td><strong>' + esc(sm.name) + '</strong><div class="small muted">' + esc(sm.bot_name || ('#' + sm.bot_id)) + (sm.bot_route ? '（/' + esc(sm.bot_route) + '）' : '') + '</div></td>' +
          '<td><div>' + esc(SCHEDULE_TYPE_LABELS[sm.schedule_type] || sm.schedule_type) + '</div><div class="small muted">' + esc(scheduleSummary(sm)) + '</div></td>' +
          '<td class="td-nowrap">' + (sm.enabled ? esc(sm.next_run_at ? fmtTime(sm.next_run_at) : '未计算') : '<span class="badge">已停用</span>') + '<div class="small muted">' + (sm.timezone || '') + '</div></td>' +
          '<td>' + scheduleStatusBadge(sm) + '</td>' +
          '<td><div class="small muted">' + esc((sm.payload && sm.payload.msg_type) || 'text') + '</div><div class="cell-ellipsis" title="' + esc(schedulePayloadSummary(sm)) + '">' + esc(schedulePayloadSummary(sm)) + '</div></td>' +
          '<td>' + latestHTML + '</td>' +
          '<td class="td-nowrap"><button class="btn btn-ghost btn-sm" type="button" data-sched-edit="' + sm.id + '">编辑</button> ' +
          '<button class="btn btn-ghost btn-sm" type="button" data-sched-run="' + sm.id + '">立即运行</button> ' +
          '<button class="btn btn-danger btn-sm" type="button" data-sched-delete="' + sm.id + '">删除</button></td>' +
          '</tr>';
      }).join('');
      tableHTML = '<div class="table-wrap"><table><thead><tr><th>计划名称</th><th>调度规则</th><th>下次执行</th><th>最近状态</th><th>消息内容</th><th>最近运行</th><th></th></tr></thead><tbody>' + rows + '</tbody></table></div>';
    }
    view.innerHTML =
      '<div class="page-head"><div><h1>定时发送</h1><p>按一次性、每天、每周或 Cron 表达式定时推送消息到微信；发送同样会经过验证码提取与纯文本重排（可在机器人设置中关闭）。</p></div>' +
      '<div class="page-actions"><button class="btn btn-primary" type="button" id="sched-add">' + icon('plus', 16) + '新建定时计划</button></div></div>' +
      '<div class="card"><div class="card-head"><div><h3 class="card-title">定时计划</h3><p class="card-sub">调度器每 20 秒扫描一次到期计划；一次性计划错过超过 10 分钟将标记为「已错过」并停用，不自动补发。</p></div>' +
      '<span class="badge">共 ' + list.length + ' 条</span></div>' + tableHTML + '</div>';

    document.getElementById('sched-add').addEventListener('click', function () { openScheduleModal(bots, null); });
    view.querySelectorAll('[data-sched-edit]').forEach(function (btn) {
      btn.addEventListener('click', function () {
        var id = Number(btn.getAttribute('data-sched-edit'));
        var target = list.find(function (x) { return x.id === id; });
        if (target) openScheduleModal(bots, target);
      });
    });
    view.querySelectorAll('[data-sched-run]').forEach(function (btn) {
      btn.addEventListener('click', async function () {
        var id = Number(btn.getAttribute('data-sched-run'));
        btn.disabled = true;
        try {
          var res = await api('/api/admin/schedules/' + id + '/run', { method: 'POST' });
          toast(res.message || '已开始执行', 'ok');
          setTimeout(function () { renderSchedulesPage(); }, 1500);
        } catch (e) { toast(e.message, 'err'); btn.disabled = false; }
      });
    });
    view.querySelectorAll('[data-sched-delete]').forEach(function (btn) {
      btn.addEventListener('click', async function () {
        var id = Number(btn.getAttribute('data-sched-delete'));
        var target = list.find(function (x) { return x.id === id; });
        if (!target) return;
        var ok = await confirmDialog({ title: '删除定时计划「' + target.name + '」？', message: '删除后计划不再执行，历史运行记录与已发送消息不受影响。', confirmText: '删除计划', danger: true });
        if (!ok) return;
        try {
          await api('/api/admin/schedules/' + id, { method: 'DELETE' });
          toast('计划已删除', 'ok');
          renderSchedulesPage();
        } catch (e) { toast(e.message, 'err'); }
      });
    });
  }

  function openScheduleModal(bots, schedule) {
    var isEdit = !!schedule;
    var r = schedule || {
      bot_id: bots.length ? bots[0].id : 0, name: '', enabled: true,
      schedule_type: 'daily', time_of_day: '08:00', weekdays: [1], cron_expr: '', run_at: '',
      timezone: 'Asia/Shanghai',
      payload: { msg_type: 'text', content: '', title: '', description: '', url: '', btn_txt: '', touser: '', toparty: '', totag: '' }
    };
    var p = r.payload || {};
    var botOptions = bots.map(function (b) {
      return '<option value="' + b.id + '"' + (Number(r.bot_id) === b.id ? ' selected' : '') + '>' + esc(b.name) + '（/' + esc(b.route_suffix) + '）</option>';
    }).join('');
    var weekdayChecks = [1, 2, 3, 4, 5, 6, 7].map(function (d) {
      var checked = (r.weekdays || []).indexOf(d) >= 0 ? ' checked' : '';
      return '<label class="switch"><input type="checkbox" data-sched-weekday value="' + d + '"' + checked + '><span class="switch-track"></span><span>周' + SCHEDULE_WEEKDAY_LABELS[d - 1] + '</span></label>';
    }).join('');
    var runAtValue = r.schedule_type === 'once' ? toZoneInputValue(r.run_at, r.timezone || 'Asia/Shanghai') : '';
    openModal({
      title: isEdit ? '编辑定时计划 · ' + r.name : '新建定时计划',
      wide: true,
      bodyHtml:
        '<div class="form-grid"><div class="field"><label for="sched-bot">发送机器人</label><select class="select" id="sched-bot">' + botOptions + '</select></div>' +
        '<div class="field"><label for="sched-name">计划名称</label><input class="input" id="sched-name" maxlength="60" placeholder="例如：每日早报" value="' + esc(r.name || '') + '"></div></div>' +
        '<div class="form-grid"><div class="field"><label for="sched-type">调度类型</label><select class="select" id="sched-type">' +
        '<option value="once">一次性（指定时间发送一次）</option>' +
        '<option value="daily">每天（每天固定时间）</option>' +
        '<option value="weekly">每周（每周指定星期几）</option>' +
        '<option value="cron">Cron 表达式（(分 时 日 月 周)）</option></select></div>' +
        '<div class="field"><label for="sched-tz">时区（IANA 名称）</label><input class="input mono" id="sched-tz" placeholder="Asia/Shanghai" value="' + esc(r.timezone || 'Asia/Shanghai') + '"></div></div>' +
        '<div id="sched-once-panel"><div class="field"><label for="sched-run-at">执行时间（按所选时区解释）</label><input class="input" type="datetime-local" id="sched-run-at" value="' + esc(runAtValue) + '"><p class="hint">必须晚于当前时间；计划创建后若错过超过 10 分钟会标记为「已错过」。</p></div></div>' +
        '<div id="sched-time-panel"><div class="field" style="max-width:220px"><label for="sched-time-of-day">执行时间（HH:MM）</label><input class="input mono" type="time" id="sched-time-of-day" value="' + esc(r.time_of_day || '08:00') + '"></div>' +
        '<div id="sched-weekly-wrap" class="field"><label>选择星期（可多选）</label><div class="form-actions">' + weekdayChecks + '</div></div></div>' +
        '<div id="sched-cron-panel"><div class="field"><label for="sched-cron-expr">Cron 表达式（5 段：分 时 日 月 周）</label><input class="input mono" id="sched-cron-expr" placeholder="0 8 * * 1-5" value="' + esc(r.cron_expr || '') + '">' +
        '<p class="hint">支持 *、数字、列表（1,3,5）、范围（1-5）与步长（*/15）；星期 0 和 7 都表示周日。</p></div></div>' +
        '<div class="card" style="box-shadow:none;margin-bottom:16px"><div class="card-head"><div><h3 class="card-title">下次执行预览</h3><p class="card-sub">按当前填写的调度配置计算，最多显示未来 5 次（不保存计划）。</p></div>' +
        '<button class="btn btn-soft btn-sm" type="button" id="sched-preview-btn">' + icon('refresh', 14) + '刷新预览</button></div><div id="sched-preview-result" class="small muted">保存前可先点击右上角「刷新预览」确认时间是否正确。</div></div>' +
        '<div class="form-grid"><div class="field"><label for="sched-msg-type">消息类型</label><select class="select" id="sched-msg-type">' +
        '<option value="text">文本</option><option value="markdown">Markdown</option><option value="textcard">链接卡片</option></select>' +
        '<p class="hint" id="sched-markdown-hint" style="display:none">微信端不支持显示 Markdown（会提示消息格式不支持），建议优先使用纯文本并用换行、空行排版。</p></div>' +
        '<div class="field"><label>选项</label><div class="form-actions"><label class="switch"><input type="checkbox" id="sched-enabled"' + (r.enabled ? ' checked' : '') + '><span class="switch-track"></span><span>启用计划</span></label></div></div></div>' +
        '<div id="sched-text-panel"><div class="field"><label for="sched-content">消息内容</label><textarea class="textarea" id="sched-content" rows="4" placeholder="定时发送给微信的消息内容">' + esc(p.content || '') + '</textarea></div></div>' +
        '<div id="sched-card-panel" style="display:none">' +
        '<div class="form-grid"><div class="field"><label for="sched-card-title">卡片标题</label><input class="input" id="sched-card-title" maxlength="128" value="' + esc(p.title || '') + '"></div>' +
        '<div class="field"><label for="sched-card-url">跳转链接</label><input class="input mono" id="sched-card-url" maxlength="2048" placeholder="https://example.com/detail" value="' + esc(p.url || '') + '"></div></div>' +
        '<div class="field"><label for="sched-card-desc">卡片描述</label><textarea class="textarea" id="sched-card-desc" rows="2" maxlength="512">' + esc(p.description || '') + '</textarea></div>' +
        '<div class="field" style="max-width:220px"><label for="sched-card-btn">按钮文字（最多 4 字，默认「详情」）</label><input class="input" id="sched-card-btn" maxlength="4" value="' + esc(p.btn_txt || '') + '"></div></div>' +
        '<div class="form-grid"><div class="field"><label for="sched-touser">指定接收成员（touser，可选）</label><input class="input mono" id="sched-touser" placeholder="留空使用机器人默认接收对象" value="' + esc(p.touser || '') + '"></div>' +
        '<div class="field"><label for="sched-toparty">指定部门（toparty，可选）</label><input class="input mono" id="sched-toparty" placeholder="多个用 | 分隔" value="' + esc(p.toparty || '') + '"></div></div>' +
        '<div class="field" style="max-width:320px"><label for="sched-totag">指定标签（totag，可选）</label><input class="input mono" id="sched-totag" placeholder="多个用 | 分隔" value="' + esc(p.totag || '') + '"></div>' +
        '<div class="form-error" id="sched-modal-error" role="alert"><span id="sched-modal-error-text"></span></div>',
      footerHtml: '<button class="btn btn-ghost" type="button" data-modal-close>取消</button><button class="btn btn-primary" type="button" id="sched-modal-submit">' + (isEdit ? '保存修改' : '创建计划') + '</button>'
    });
    var typeEl = document.getElementById('sched-type');
    var tzEl = document.getElementById('sched-tz');
    var msgTypeEl = document.getElementById('sched-msg-type');
    typeEl.value = r.schedule_type || 'daily';
    msgTypeEl.value = (p.msg_type || 'text');
    var oncePanel = document.getElementById('sched-once-panel');
    var timePanel = document.getElementById('sched-time-panel');
    var weeklyWrap = document.getElementById('sched-weekly-wrap');
    var cronPanel = document.getElementById('sched-cron-panel');
    var textPanel = document.getElementById('sched-text-panel');
    var cardPanel = document.getElementById('sched-card-panel');
    var mdHint = document.getElementById('sched-markdown-hint');
    function updateVisibility() {
      var t = typeEl.value;
      oncePanel.style.display = t === 'once' ? '' : 'none';
      timePanel.style.display = (t === 'daily' || t === 'weekly') ? '' : 'none';
      weeklyWrap.style.display = t === 'weekly' ? '' : 'none';
      cronPanel.style.display = t === 'cron' ? '' : 'none';
      var mt = msgTypeEl.value;
      textPanel.style.display = mt === 'textcard' ? 'none' : '';
      cardPanel.style.display = mt === 'textcard' ? '' : 'none';
      mdHint.style.display = mt === 'markdown' ? '' : 'none';
    }
    typeEl.addEventListener('change', updateVisibility);
    msgTypeEl.addEventListener('change', updateVisibility);
    updateVisibility();

    function collectSchedule(includeBot) {
      var t = typeEl.value;
      var weekdays = [];
      document.querySelectorAll('[data-sched-weekday]').forEach(function (cb) {
        if (cb.checked) weekdays.push(Number(cb.value));
      });
      var payload = {
        name: document.getElementById('sched-name').value.trim(),
        enabled: document.getElementById('sched-enabled').checked,
        schedule_type: t,
        timezone: tzEl.value.trim() || 'Asia/Shanghai',
        run_at: t === 'once' ? document.getElementById('sched-run-at').value : '',
        time_of_day: (t === 'daily' || t === 'weekly') ? document.getElementById('sched-time-of-day').value : '',
        weekdays: t === 'weekly' ? weekdays : [],
        cron_expr: t === 'cron' ? document.getElementById('sched-cron-expr').value.trim() : '',
        msg_type: msgTypeEl.value,
        content: document.getElementById('sched-content').value,
        title: document.getElementById('sched-card-title').value.trim(),
        description: document.getElementById('sched-card-desc').value.trim(),
        url: document.getElementById('sched-card-url').value.trim(),
        btn_txt: document.getElementById('sched-card-btn').value.trim(),
        touser: document.getElementById('sched-touser').value.trim(),
        toparty: document.getElementById('sched-toparty').value.trim(),
        totag: document.getElementById('sched-totag').value.trim()
      };
      if (includeBot) payload.bot_id = Number(document.getElementById('sched-bot').value);
      return payload;
    }

    var previewBtn = document.getElementById('sched-preview-btn');
    previewBtn.addEventListener('click', async function () {
      previewBtn.disabled = true;
      try {
        var res = await api('/api/admin/schedules/preview', { method: 'POST', body: collectSchedule(false) });
        var box = document.getElementById('sched-preview-result');
        var times = res.times || [];
        if (times.length === 0) {
          box.innerHTML = '当前配置没有可执行的未来时间。';
        } else {
          box.innerHTML = '<div class="small muted">时区：' + esc(res.timezone) + '</div><ol style="margin:8px 0 0 18px">' + times.map(function (t) {
            return '<li>' + esc(t.local) + '（' + esc(t.weekday) + '）</li>';
          }).join('') + '</ol>';
        }
      } catch (e) { toast(e.message, 'err'); }
      finally { previewBtn.disabled = false; }
    });

    document.getElementById('sched-modal-submit').addEventListener('click', async function () {
      var btn = this;
      var errBox = document.getElementById('sched-modal-error');
      var errText = document.getElementById('sched-modal-error-text');
      errBox.classList.remove('show');
      var body = collectSchedule(true);
      var mt = body.msg_type;
      if (mt === 'textcard') {
        if (!body.title || !body.url) { errText.textContent = '链接卡片需要填写标题和跳转链接'; errBox.classList.add('show'); return; }
        if (!/^https?:\/\//i.test(body.url)) { errText.textContent = '链接卡片的跳转链接必须以 http:// 或 https:// 开头'; errBox.classList.add('show'); return; }
      } else if (!body.content.trim()) {
        errText.textContent = '请填写消息内容'; errBox.classList.add('show'); return;
      }
      if (body.schedule_type === 'once' && !body.run_at) { errText.textContent = '请选择一次性计划的执行时间'; errBox.classList.add('show'); return; }
      if (body.schedule_type === 'weekly' && body.weekdays.length === 0) { errText.textContent = '每周计划至少选择一天'; errBox.classList.add('show'); return; }
      if (body.schedule_type === 'cron' && !body.cron_expr) { errText.textContent = '请填写 Cron 表达式'; errBox.classList.add('show'); return; }
      btn.disabled = true;
      try {
        if (isEdit) {
          await api('/api/admin/schedules/' + r.id, { method: 'PUT', body: body });
          toast('定时计划已更新', 'ok');
        } else {
          await api('/api/admin/schedules', { method: 'POST', body: body });
          toast('定时计划已创建', 'ok');
        }
        closeModal();
        renderSchedulesPage();
      } catch (e) {
        errText.textContent = e.message;
        errBox.classList.add('show');
        btn.disabled = false;
      }
    });
  }

  /* ---------------- 用户管理页 ---------------- */

  function userBotAccessHTML(bots, selectedIds, idPrefix) {
    selectedIds = selectedIds || [];
    if (!bots || bots.length === 0) return '<p class="hint">当前没有机器人可供授权。</p>';
    return '<div class="field"><label>可访问机器人</label><p class="hint">不勾选表示可访问全部机器人；勾选后该成员只能查看和操作所选机器人。管理员固定可访问全部机器人。</p>' +
      bots.map(function (b) {
        var checked = selectedIds.indexOf(b.id) >= 0 ? ' checked' : '';
        return '<label class="switch" style="display:flex;margin:6px 0"><input type="checkbox" class="' + idPrefix + '-bot" value="' + b.id + '"' + checked + '><span class="switch-track"></span><span>' + esc(b.name) + '（/' + esc(b.route_suffix) + '）' + (b.enabled ? '' : ' · 已停用') + '</span></label>';
      }).join('') + '</div>';
  }

  function openUserModal(isAdminRole, bots) {
    openModal({
      title: '添加授权账号',
      bodyHtml:
        '<div class="field"><label for="new-user-name">用户名</label><input class="input" id="new-user-name" placeholder="3～32 位字母、数字、下划线、点或短横线"></div>' +
        '<div class="field"><label for="new-user-pass">初始密码</label><div class="input-wrap"><input class="input" id="new-user-pass" type="password" autocomplete="new-password" placeholder="至少 10 位，包含两类字符"><button class="input-toggle" type="button" data-toggle-for="new-user-pass" aria-label="显示密码">' + icon('eye', 17) + '</button></div><p class="hint">账号创建后，请把用户名和密码安全地告诉对方，并提醒对方登录后修改。</p></div>' +
        '<div class="field"><label for="new-user-role">角色</label><select class="select" id="new-user-role"><option value="member">成员（可以推送、看消息记录）</option><option value="admin">管理员（可以管理设置、用户和凭据）</option></select></div>' +
        userBotAccessHTML(bots, [], 'new-user') +
        '<div class="form-error" id="new-user-error" role="alert"><span id="new-user-error-text"></span></div>',
      footerHtml: '<button class="btn btn-ghost" type="button" data-modal-close>取消</button><button class="btn btn-primary" type="button" id="new-user-submit">创建账号</button>'
    });
    document.getElementById('new-user-submit').addEventListener('click', async function () {
      var btn = this;
      var errBox = document.getElementById('new-user-error');
      var errText = document.getElementById('new-user-error-text');
      errBox.classList.remove('show');
      var username = document.getElementById('new-user-name').value.trim();
      var password = document.getElementById('new-user-pass').value;
      var role = document.getElementById('new-user-role').value;
      var botIds = [];
      document.querySelectorAll('.new-user-bot:checked').forEach(function (c) { botIds.push(parseInt(c.value, 10)); });
      btn.disabled = true;
      try {
        await api('/api/admin/users', { method: 'POST', body: { username: username, password: password, role: role, bot_ids: botIds } });
        closeModal();
        toast('账号已创建', 'ok');
        renderUsersPage();
      } catch (e) {
        errText.textContent = e.message;
        errBox.classList.add('show');
        btn.disabled = false;
      }
    });
  }

  function openUserAccessModal(user, bots) {
    openModal({
      title: '机器人访问权限 · ' + user.username,
      bodyHtml: userBotAccessHTML(bots, user.bot_ids || [], 'access-user') +
        '<div class="form-error" id="access-user-error" role="alert"><span id="access-user-error-text"></span></div>',
      footerHtml: '<button class="btn btn-ghost" type="button" data-modal-close>取消</button><button class="btn btn-primary" type="button" id="access-user-submit">保存权限</button>'
    });
    document.getElementById('access-user-submit').addEventListener('click', async function () {
      var btn = this;
      var errBox = document.getElementById('access-user-error');
      var errText = document.getElementById('access-user-error-text');
      errBox.classList.remove('show');
      var botIds = [];
      document.querySelectorAll('.access-user-bot:checked').forEach(function (c) { botIds.push(parseInt(c.value, 10)); });
      btn.disabled = true;
      try {
        await api('/api/admin/users/' + user.id, { method: 'PUT', body: { bot_ids: botIds } });
        closeModal();
        toast('机器人访问权限已保存', 'ok');
        renderUsersPage();
      } catch (e) {
        errText.textContent = e.message;
        errBox.classList.add('show');
        btn.disabled = false;
      }
    });
  }

  function openResetPasswordModal(user) {
    openModal({
      title: '重置密码 · ' + user.username,
      bodyHtml:
        '<p>为 <strong>' + esc(user.username) + '</strong> 设置一个新的登录密码；保存后该账号所有已登录设备都会下线。</p>' +
        '<div class="field"><label for="reset-pass">新密码</label><div class="input-wrap"><input class="input" id="reset-pass" type="password" autocomplete="new-password" placeholder="至少 10 位，包含两类字符"><button class="input-toggle" type="button" data-toggle-for="reset-pass" aria-label="显示密码">' + icon('eye', 17) + '</button></div></div>' +
        '<div class="form-error" id="reset-error" role="alert"><span id="reset-error-text"></span></div>',
      footerHtml: '<button class="btn btn-ghost" type="button" data-modal-close>取消</button><button class="btn btn-primary" type="button" id="reset-submit">重置密码</button>'
    });
    document.getElementById('reset-submit').addEventListener('click', async function () {
      var btn = this;
      var errBox = document.getElementById('reset-error');
      var errText = document.getElementById('reset-error-text');
      errBox.classList.remove('show');
      var password = document.getElementById('reset-pass').value;
      btn.disabled = true;
      try {
        await api('/api/admin/users/' + user.id, { method: 'PUT', body: { password: password } });
        closeModal();
        toast('密码已重置', 'ok');
        renderUsersPage();
      } catch (e) {
        errText.textContent = e.message;
        errBox.classList.add('show');
        btn.disabled = false;
      }
    });
  }

  async function renderUsersPage() {
    var view = viewEl();
    var usersData, auditData, bots = [], auditTotal = 0;
    var auditFilter = state.auditFilter || { actor: '', action: '' };
    var auditQuery = 'size=80' + (auditFilter.actor ? '&actor=' + encodeURIComponent(auditFilter.actor) : '') + (auditFilter.action ? '&action=' + encodeURIComponent(auditFilter.action) : '');
    try {
      var results = await Promise.all([api('/api/admin/users'), api('/api/admin/audit?' + auditQuery), api('/api/admin/bots').catch(function () { return { bots: [] }; })]);
      usersData = results[0].users || [];
      auditData = results[1].logs || [];
      auditTotal = results[1].total || auditData.length;
      bots = results[2].bots || [];
    } catch (e) { view.innerHTML = errorHTML(e.message); return; }
    var botNameMap = {};
    bots.forEach(function (b) { botNameMap[String(b.id)] = b.name; });
    var isAdmin = state.user.role === 'admin';
    var userRows = usersData.map(function (u) {
      var self = u.id === state.user.id;
      var actions = '';
      actions += '<button class="btn btn-ghost btn-sm" type="button" data-reset="' + u.id + '">重置密码</button> ';
      actions += '<button class="btn btn-ghost btn-sm" type="button" data-access="' + u.id + '">访问权限</button> ';
      if (u.totp_enabled && !self) {
        actions += '<button class="btn btn-ghost btn-sm" type="button" data-reset-totp="' + u.id + '">重置两步验证</button> ';
      }
      if (!self) {
        actions += '<button class="btn btn-ghost btn-sm" type="button" data-toggle-disable="' + u.id + '">' + (u.disabled ? '启用' : '禁用') + '</button> ';
        actions += '<button class="btn btn-ghost btn-sm" type="button" data-logout-user="' + u.id + '">强制下线</button> ';
        actions += '<button class="btn btn-danger btn-sm" type="button" data-delete-user="' + u.id + '">删除</button>';
      } else {
        actions += '<span class="badge">当前登录</span>';
      }
      var scopeText = '全部机器人';
      if (u.role !== 'admin' && u.bot_ids && u.bot_ids.length > 0) {
        scopeText = u.bot_ids.map(function (id) { return botNameMap[String(id)] || ('#' + id); }).join('、');
      }
      return '<tr><td><strong>' + esc(u.username) + '</strong></td>' +
        '<td>' + (u.role === 'admin' ? '<span class="badge accent">管理员</span>' : '<span class="badge">成员</span>') + '</td>' +
        '<td>' + (u.disabled ? '<span class="badge err">已禁用</span>' : '<span class="badge ok">正常</span>') + '</td>' +
        '<td>' + (u.totp_enabled ? '<span class="badge ok">已开启</span>' : '<span class="badge">未开启</span>') + '</td>' +
        '<td class="td-muted">' + (u.role === 'admin' ? '全部机器人' : esc(scopeText)) + '</td>' +
        '<td class="td-muted td-nowrap">' + (u.last_login_at ? esc(fmtTime(u.last_login_at)) : '从未登录') + '</td>' +
        '<td class="td-nowrap"><div class="flex gap-8 wrap">' + actions + '</div></td></tr>';
    }).join('');
    var auditRows = auditData.length === 0 ? '<div class="empty-state" style="padding:24px"><p>还没有审计记录。</p></div>' :
      '<div class="table-wrap"><table><thead><tr><th>时间</th><th>账号</th><th>动作</th><th>详情</th><th>IP</th></tr></thead><tbody>' +
      auditData.map(function (a) {
        return '<tr><td class="td-muted td-nowrap">' + esc(fmtShort(a.created_at)) + '</td><td>' + esc(a.actor || '—') + '</td><td class="mono small">' + esc(a.action) + '</td><td>' + esc(a.detail || '—') + '</td><td class="td-muted mono small">' + esc(a.ip || '—') + '</td></tr>';
      }).join('') + '</tbody></table></div>';

    view.innerHTML =
      '<div class="page-head"><div><h1>用户管理</h1><p>只有这里授权的账号才能登录。管理员可以配置系统，成员可以推送和查看消息记录。</p></div>' +
      '<div class="page-actions"><button class="btn btn-primary" type="button" id="user-add-btn">' + icon('plus', 16) + '添加账号</button></div></div>' +
      '<div class="card"><div class="table-wrap"><table><thead><tr><th>用户名</th><th>角色</th><th>状态</th><th>两步验证</th><th>可访问机器人</th><th>最近登录</th><th>操作</th></tr></thead><tbody>' + userRows + '</tbody></table></div></div>' +
      '<div class="card"><div class="card-head"><div><h3 class="card-title">登录与操作审计</h3><p class="card-sub">共 ' + fmtNum(auditTotal) + ' 条记录，可按账号或动作筛选，支持导出 CSV（最多 10000 条）。</p></div><button class="btn btn-ghost btn-sm" type="button" id="audit-refresh">' + icon('refresh', 14) + '刷新</button></div>' +
      '<div class="copy-row mb-12" style="flex-wrap:wrap"><input class="input" id="audit-actor" placeholder="按账号筛选，例如 admin" value="' + esc(auditFilter.actor || '') + '" style="max-width:200px"><input class="input" id="audit-action" placeholder="按动作筛选，例如 login_failed" value="' + esc(auditFilter.action || '') + '" style="max-width:240px">' +
      '<button class="btn btn-soft btn-sm" type="button" id="audit-apply">筛选</button><button class="btn btn-ghost btn-sm" type="button" id="audit-export">' + icon('external', 14) + '导出 CSV</button><button class="btn btn-ghost btn-sm" type="button" id="audit-clear">清空筛选</button></div>' +
      auditRows + '</div>';

    document.getElementById('user-add-btn').addEventListener('click', function () { openUserModal(isAdmin, bots); });
    document.getElementById('audit-refresh').addEventListener('click', function () { renderUsersPage(); });
    document.getElementById('audit-apply').addEventListener('click', function () {
      state.auditFilter = { actor: document.getElementById('audit-actor').value.trim(), action: document.getElementById('audit-action').value.trim() };
      renderUsersPage();
    });
    document.getElementById('audit-clear').addEventListener('click', function () {
      state.auditFilter = { actor: '', action: '' };
      renderUsersPage();
    });
    document.getElementById('audit-export').addEventListener('click', function () {
      var f = { actor: document.getElementById('audit-actor').value.trim(), action: document.getElementById('audit-action').value.trim() };
      var q = [];
      if (f.actor) q.push('actor=' + encodeURIComponent(f.actor));
      if (f.action) q.push('action=' + encodeURIComponent(f.action));
      window.location.href = '/api/admin/audit/export' + (q.length ? '?' + q.join('&') : '');
    });
    var map = {};
    usersData.forEach(function (u) { map[String(u.id)] = u; });
    view.querySelectorAll('[data-reset]').forEach(function (b) {
      b.addEventListener('click', function () { openResetPasswordModal(map[b.getAttribute('data-reset')]); });
    });
    view.querySelectorAll('[data-access]').forEach(function (b) {
      b.addEventListener('click', function () { openUserAccessModal(map[b.getAttribute('data-access')], bots); });
    });
    view.querySelectorAll('[data-reset-totp]').forEach(function (b) {
      b.addEventListener('click', async function () {
        var u = map[b.getAttribute('data-reset-totp')];
        var ok = await confirmDialog({ title: '重置 ' + u.username + ' 的两步验证？', message: '重置后该账号登录不再要求动态验证码，原验证器与恢复码全部失效，需要对方重新开启两步验证。', confirmText: '重置', danger: true });
        if (!ok) return;
        try {
          await api('/api/admin/users/' + u.id + '/reset-totp', { method: 'POST' });
          toast('已重置两步验证', 'ok');
          renderUsersPage();
        } catch (e) { toast(e.message, 'err'); }
      });
    });
    view.querySelectorAll('[data-toggle-disable]').forEach(function (b) {
      b.addEventListener('click', async function () {
        var u = map[b.getAttribute('data-toggle-disable')];
        var nextDisabled = !u.disabled;
        if (nextDisabled) {
          var ok = await confirmDialog({ title: '禁用账号 ' + u.username + '？', message: '禁用后该账号将立刻被踢下线，且无法再登录。', confirmText: '禁用', danger: true });
          if (!ok) return;
        }
        try {
          await api('/api/admin/users/' + u.id, { method: 'PUT', body: { disabled: nextDisabled } });
          toast(nextDisabled ? '账号已禁用' : '账号已启用', 'ok');
          renderUsersPage();
        } catch (e) { toast(e.message, 'err'); }
      });
    });
    view.querySelectorAll('[data-logout-user]').forEach(function (b) {
      b.addEventListener('click', async function () {
        var u = map[b.getAttribute('data-logout-user')];
        var ok = await confirmDialog({ title: '强制下线 ' + u.username + '？', message: '该账号在所有设备上的登录状态都会失效，需要重新登录。', confirmText: '强制下线' });
        if (!ok) return;
        try {
          await api('/api/admin/users/' + u.id + '/logout', { method: 'POST' });
          toast('已强制下线', 'ok');
        } catch (e) { toast(e.message, 'err'); }
      });
    });
    view.querySelectorAll('[data-delete-user]').forEach(function (b) {
      b.addEventListener('click', async function () {
        var u = map[b.getAttribute('data-delete-user')];
        var ok = await confirmDialog({ title: '删除账号 ' + u.username + '？', message: '删除后不可恢复，该账号的所有登录会话也会一并清除。', confirmText: '删除账号', danger: true });
        if (!ok) return;
        try {
          await api('/api/admin/users/' + u.id, { method: 'DELETE' });
          toast('账号已删除', 'ok');
          renderUsersPage();
        } catch (e) { toast(e.message, 'err'); }
      });
    });
  }

  /* ---------------- 系统设置页 ---------------- */

  async function renderSettingsPage() {
    var view = viewEl();
    view.innerHTML = loadingHTML();
    var cfg, sessions = [], storage = null, aiData = null, aiUsageData = null;
    try {
      var settingsResults = await Promise.all([
        api('/api/admin/settings'),
        api('/api/admin/sessions'),
        api('/api/admin/media/storage').catch(function () { return null; }),
        api('/api/admin/ai/settings').catch(function () { return null; }),
        api('/api/admin/ai/usage').catch(function () { return null; })
      ]);
      cfg = settingsResults[0];
      sessions = (settingsResults[1] && settingsResults[1].sessions) || [];
      storage = settingsResults[2];
      aiData = settingsResults[3];
      aiUsageData = settingsResults[4];
    } catch (e) { view.innerHTML = errorHTML(e.message); return; }

    var aiCfg = (aiData && aiData.settings) || null;
    var aiHTML = '';
    if (!aiCfg) {
      aiHTML = '<div class="card"><div class="card-head"><div><h3 class="card-title">AI 辅助（OpenAI 兼容接口）</h3></div></div>' +
        '<div class="callout err">' + icon('warning', 17) + '<div>AI 设置加载失败，请刷新页面重试。</div></div></div>';
    } else {
      var aiToday = (aiUsageData && aiUsageData.today) || {};
      var aiDays = (aiUsageData && aiUsageData.days) || [];
      var aiUsageRows = aiDays.map(function (d) {
        return '<tr><td class="mono">' + esc(d.day) + '</td><td>' + (d.calls || 0) + '</td><td>' + (d.failures || 0) + '</td><td>' + (d.prompt_tokens || 0) + '</td><td>' + (d.completion_tokens || 0) + '</td></tr>';
      }).join('');
      aiHTML =
        '<div class="card" id="ai-card"><div class="card-head"><div><h3 class="card-title">AI 辅助（OpenAI 兼容接口）</h3><p class="card-sub">默认关闭。启用后，命中「启用 AI 回复」的关键词规则时，会把用户消息、近期上下文、规则提示词与参考知识发送给你配置的 AI 服务商；也可由管理员在消息记录页手动生成摘要。API Key 加密保存且不会回显，导出配置不包含 Key，日志不记录消息正文与密钥。</p></div><div>' +
        (aiCfg.enabled ? '<span class="badge ok">已启用</span>' : '<span class="badge">未启用</span>') + '</div></div>' +
        '<div class="field"><label>总开关</label><label class="switch"><input type="checkbox" id="ai-enabled"' + (aiCfg.enabled ? ' checked' : '') + '><span class="switch-track"></span><span>启用 AI 功能</span></label></div>' +
        '<div class="field"><label>知情同意（启用前必须勾选）</label><label class="switch"><input type="checkbox" id="ai-consent"' + (aiCfg.consent ? ' checked' : '') + '><span class="switch-track"></span><span>我已知悉并同意：启用后消息内容与提示词会发送给所选 AI 服务商</span></label></div>' +
        '<div class="form-grid"><div class="field"><label for="ai-base-url">Base URL（OpenAI 兼容接口，仅 http/https）</label><input class="input mono" id="ai-base-url" value="' + esc(aiCfg.base_url || '') + '" placeholder="https://api.deepseek.com/v1"></div>' +
        '<div class="field"><label for="ai-model">模型名称</label><input class="input mono" id="ai-model" value="' + esc(aiCfg.model || '') + '" placeholder="deepseek-chat"></div></div>' +
        '<div class="field"><label for="ai-api-key">API Key（' + (aiCfg.api_key_configured ? '已保存，留空保持不变' : '尚未配置') + '）</label>' +
        '<input class="input mono" id="ai-api-key" type="password" autocomplete="new-password" placeholder="' + (aiCfg.api_key_configured ? '已保存（不会回显），留空保持不变' : '例如 sk-xxxxxxxx') + '">' +
        (aiCfg.api_key_configured ? '<label class="switch mt-8"><input type="checkbox" id="ai-clear-key"><span class="switch-track"></span><span>清除已保存的 API Key</span></label>' : '') + '</div>' +
        '<div class="form-grid"><div class="field"><label for="ai-timeout">超时时间（秒，1～120）</label><input class="input mono" id="ai-timeout" inputmode="numeric" value="' + esc(aiCfg.timeout_sec) + '"></div>' +
        '<div class="field"><label for="ai-max-tokens">最大输出 tokens（32～4096）</label><input class="input mono" id="ai-max-tokens" inputmode="numeric" value="' + esc(aiCfg.max_tokens) + '"></div>' +
        '<div class="field"><label for="ai-daily-limit">每日调用上限（0 表示不限制）</label><input class="input mono" id="ai-daily-limit" inputmode="numeric" value="' + esc(aiCfg.daily_limit) + '"></div></div>' +
        '<p class="hint">DeepSeek 示例：Base URL 填 <span class="mono">https://api.deepseek.com/v1</span>，模型填 <span class="mono">deepseek-chat</span>；其他 OpenAI 兼容服务填写对应地址与模型即可。测试连接只发送固定的短提示词（计入今日用量，需先保存配置并勾选知情同意）。</p>' +
        '<div class="form-actions"><button class="btn btn-primary" type="button" id="ai-save">保存 AI 配置</button><button class="btn btn-soft" type="button" id="ai-test">' + icon('plug', 15) + '测试连接</button></div>' +
        '<div id="ai-test-result" class="mt-12"></div>' +
        '<hr class="divider">' +
        '<div class="detail-grid"><div class="detail-label">今日调用</div><div class="detail-value">' + (aiToday.calls || 0) + ' 次（失败 ' + (aiToday.failures || 0) + ' 次）· 输入 ' + (aiToday.prompt_tokens || 0) + ' tokens · 输出 ' + (aiToday.completion_tokens || 0) + ' tokens' +
        (aiUsageData ? ' · 每日上限 ' + (aiUsageData.daily_limit || 0) : '') + '</div></div>' +
        (aiUsageRows
          ? '<div class="table-wrap mt-8"><table><thead><tr><th>日期</th><th>调用</th><th>失败</th><th>输入 tokens</th><th>输出 tokens</th></tr></thead><tbody>' + aiUsageRows + '</tbody></table></div>'
          : '<p class="hint">最近 7 天暂无调用记录。</p>') +
        '</div>';
    }

    var sessionsHTML = sessions.length === 0 ? '<div class="empty-state" style="padding:20px"><p>当前没有有效的登录会话。</p></div>' :
      '<div class="table-wrap"><table><thead><tr><th>账号</th><th>IP</th><th>设备 / 浏览器</th><th>登录时间</th><th>过期时间</th><th></th></tr></thead><tbody>' +
      sessions.map(function (sess) {
        var ua = sess.user_agent || '未知设备';
        var shortUa = ua.length > 46 ? ua.slice(0, 46) + '…' : ua;
        return '<tr><td>' + esc(sess.username) + (sess.role === 'admin' ? ' <span class="badge">管理员</span>' : '') + '</td>' +
          '<td class="mono small">' + esc(sess.ip || '—') + '</td>' +
          '<td class="td-muted"><span title="' + esc(ua) + '">' + esc(shortUa) + '</span></td>' +
          '<td class="td-muted td-nowrap">' + esc(fmtShort(sess.created_at)) + '</td>' +
          '<td class="td-muted td-nowrap">' + esc(fmtShort(sess.expires_at)) + '</td>' +
          '<td>' + (sess.current ? '<span class="badge ok">当前会话</span>' : '<button class="btn btn-danger btn-sm" type="button" data-kick-session="' + esc(sess.id) + '" data-kick-user="' + esc(sess.username) + '">踢下线</button>') + '</td></tr>';
      }).join('') + '</tbody></table></div>';

    view.innerHTML =
      '<div class="page-head"><div><h1>系统设置</h1><p>登录人机验证、服务器 IP、登录密码与 AI 辅助都在这里管理。</p></div></div>' +
      '<div class="card"><div class="card-head"><div><h3 class="card-title">外观与配色</h3><p class="card-sub">选择预设配色，或自定义主色与渐变辅助色。设置保存在当前浏览器里，登录页会同步使用。</p></div>' +
      '<button class="btn btn-soft btn-sm" type="button" data-open-theme>' + icon('palette', 15) + '打开外观与配色</button></div>' +
      '<div class="theme-preview"><span class="theme-preview-strip" aria-hidden="true"></span><button class="btn btn-primary btn-sm" type="button" tabindex="-1">主按钮预览</button><span class="badge accent">标签</span></div></div>' +
      (cfg.dev_mode ? '<div class="callout warn mb-16">' + icon('warning', 17) + '<div><strong>DEV_MODE 已开启。</strong> 这是给本地开发测试用的，会跳过真实人机验证并开放回调模拟器。生产环境请务必在 .env 中移除或设为 0，然后重启容器。</div></div>' : '') +
      aiHTML +
      '<div class="card"><div class="card-head"><div><h3 class="card-title">登录人机验证（阿里云 ESA AI 验证码）</h3><p class="card-sub">登录页会加载「一点即过」验证码；身份标和场景 ID 可在 ESA 控制台「AI 验证码」配置页找到。保存后下次打开登录页生效。</p></div></div>' +
      '<div class="field"><label>是否启用 ESA AI 验证</label><label class="switch"><input type="checkbox" id="set-captcha-enabled"' + (cfg.captcha_enabled !== false ? ' checked' : '') + '><span class="switch-track"></span><span>启用登录人机验证（推荐生产环境开启）</span></label></div>' +
      '<div class="callout warn mb-12" id="set-captcha-off-hint"' + (cfg.captcha_enabled === false ? '' : ' hidden') + '>' + icon('warning', 17) + '<div><strong>人机验证已关闭。</strong> 登录页当前不要求阿里云 ESA 验证，自动化测试工具可以直接用账号密码登录；此开关只有已登录管理员能在后台修改，关闭期间仍保留密码校验与登录失败限流。仅建议测试期间关闭，正式上线前请重新开启。</div></div>' +
      '<div class="form-grid"><div class="field"><label for="set-prefix">身份标 prefix</label><input class="input mono" id="set-prefix" value="' + esc(cfg.captcha_prefix || '') + '" placeholder="例如 esa-xxxxxxxx"></div>' +
      '<div class="field"><label for="set-scene">场景 ID</label><input class="input mono" id="set-scene" value="' + esc(cfg.captcha_scene_id || '') + '" placeholder="例如 xxxxxxxx"></div></div>' +
      '<div class="field" style="max-width:220px"><label for="set-region">地域</label><select class="select" id="set-region"><option value="cn"' + (cfg.captcha_region === 'cn' ? ' selected' : '') + '>中国内地（cn）</option><option value="sgp"' + (cfg.captcha_region === 'sgp' ? ' selected' : '') + '>新加坡（sgp）</option></select></div>' +
      '<div class="callout">' + icon('info', 17) + '<div>ESA 规则里「需验签的接口」要填 <span class="mono">' + esc((cfg.base_url || '').replace(/^https?:\/\//, '')) + '/login</span>，请求方法选 POST，并开启「拦截空 Token 请求」。登录页面地址是 <span class="mono">/signin</span>，故意不和 <span class="mono">/login</span> 相同，避免页面本身被拦截。</div></div>' +
      '<div class="form-actions mt-16"><button class="btn btn-primary" type="button" id="set-save-captcha">保存验证码配置</button></div></div>' +

      '<div class="card" id="totp-card"><div class="card-head"><div><h3 class="card-title">两步验证（TOTP 动态验证码）</h3><p class="card-sub">开启后，登录时除账号密码外还需输入身份验证器（Google Authenticator、Microsoft Authenticator 等）生成的 6 位动态码，并提供 10 个一次性恢复码。</p></div><div>' + (cfg.totp_enabled ? '<span class="badge ok">已开启</span>' : '<span class="badge">未开启</span>') + '</div></div>' +
      (cfg.totp_enabled
        ? '<p class="hint">开启时间：' + esc(cfg.totp_enabled_at ? fmtTime(cfg.totp_enabled_at) : '—') + '。如需更换验证器，请先关闭后重新开启。</p>' +
          '<div class="form-grid"><div class="field"><label for="totp-pass">当前密码</label><input class="input" id="totp-pass" type="password" autocomplete="current-password"></div>' +
          '<div class="field"><label for="totp-code-current">动态验证码 / 恢复码</label><input class="input" id="totp-code-current" inputmode="numeric" autocomplete="one-time-code" placeholder="6 位动态码或一次性恢复码"></div></div>' +
          '<div class="form-actions"><button class="btn btn-primary" type="button" id="totp-regen-btn">' + icon('refresh', 15) + '重新生成恢复码</button><button class="btn btn-danger" type="button" id="totp-disable-btn">关闭两步验证</button></div>'
        : '<p class="hint">身份验证器支持手动输入密钥或粘贴下方 otpauth 链接添加账号。</p><button class="btn btn-primary" type="button" id="totp-setup-btn">' + icon('shield', 15) + '开启两步验证</button><div id="totp-setup-box" class="mt-12"></div>') +
      (state.totpRecoveryCodes && state.totpRecoveryCodes.length
        ? '<div class="secret-box"><div class="secret-label"><span>一次性恢复码（请立即妥善保存；每个只能使用一次）</span><div class="flex gap-8"><button class="btn btn-ghost btn-sm" type="button" data-copy="' + esc(state.totpRecoveryCodes.join('\n')) + '">' + icon('copy', 13) + '复制全部</button><button class="btn btn-ghost btn-sm" type="button" id="totp-clear-codes">我已保存，关闭显示</button></div></div><div class="secret-value">' + esc(state.totpRecoveryCodes.join('    ')) + '</div></div>'
        : '') +
      '<div id="totp-action-result" class="mt-12"></div></div>' +

      '<div class="card"><div class="card-head"><div><h3 class="card-title">服务器公网 IP</h3><p class="card-sub">用于提示你加入企业微信应用的「企业可信 IP」。</p></div></div>' +
      '<div class="field"><label for="set-ip">公网 IP</label><div class="copy-row"><input class="input mono" id="set-ip" value="' + esc(cfg.server_public_ip || '') + '" placeholder="例如 1.2.3.4"><button class="btn btn-ghost" type="button" id="set-detect-ip">' + icon('refresh', 15) + '自动探测</button><button class="btn btn-primary" type="button" id="set-save-ip">保存 IP</button></div></div></div>' +

      (storage ? '<div class="card"><div class="card-head"><div><h3 class="card-title">媒体存储治理</h3><p class="card-sub">图片、语音、视频与文件保存在服务器媒体目录；可手动清理指定天数前的媒体并回收无引用文件（消息文本仍保留）。</p></div></div>' +
        '<div class="detail-grid"><div class="detail-label">磁盘占用</div><div class="detail-value">' + fmtBytes(storage.disk_bytes || 0) + '（' + (storage.disk_files || 0) + ' 个文件）</div>' +
        '<div class="detail-label">媒体记录</div><div class="detail-value">' + (storage.record_count || 0) + ' 条 · ' + fmtBytes(storage.record_bytes || 0) + '</div>' +
        '<div class="detail-label">单文件上限</div><div class="detail-value">图片 ' + fmtBytes(storage.max_image_bytes || 0) + ' · 语音/视频/文件 ' + fmtBytes(storage.max_file_bytes || 0) + '</div>' +
        '<div class="detail-label">容量 / 保留策略</div><div class="detail-value">' + ((storage.storage_max_mb || 0) > 0 ? storage.storage_max_mb + ' MB 上限' : '不限制容量') + ' · ' + ((storage.retention_days || 0) > 0 ? '自动保留 ' + storage.retention_days + ' 天' : '永久保留') + '</div></div>' +
        '<div class="field" style="max-width:420px;margin-top:12px"><label for="set-media-days">清理多少天前的媒体</label><div class="copy-row"><input class="input" id="set-media-days" type="number" min="1" max="3650" value="' + (storage.retention_days || 30) + '"><button class="btn btn-soft" type="button" id="set-media-cleanup">' + icon('trash', 15) + '立即清理</button></div></div></div>' : '') +

      '<div class="card"><div class="card-head"><div><h3 class="card-title">消息保留与清理</h3><p class="card-sub">手动清理指定天数前的消息记录及关联媒体、定时任务执行记录；删除后不可恢复。自动保留期由环境变量 MESSAGE_RETENTION_DAYS / AUDIT_RETENTION_DAYS 控制（当前：消息 ' + ((cfg.message_retention_days || 0) > 0 ? cfg.message_retention_days + ' 天' : '永久保留') + '，审计 ' + ((cfg.audit_retention_days || 0) > 0 ? cfg.audit_retention_days + ' 天' : '永久保留') + '）。</p></div></div>' +
      '<div class="field" style="max-width:440px"><label for="set-msg-days">清理多少天前的消息</label><div class="copy-row"><input class="input" id="set-msg-days" type="number" min="1" max="3650" value="' + (cfg.message_retention_days || 90) + '"><button class="btn btn-danger" type="button" id="set-msg-cleanup">' + icon('trash', 15) + '立即清理消息</button></div></div></div>' +

      '<div class="card"><div class="card-head"><div><h3 class="card-title">配置备份与迁移（加密导出 / 导入）</h3><p class="card-sub">导出文件包含机器人凭据、回调凭据、webhook 密钥、关键词规则、推送令牌哈希、定时发送计划、API Token、AI 非敏感设置与规则 AI 配置（均不包含 AI API Key）以及系统设置；不包含登录账号、消息记录和媒体文件。文件由导出密码加密，请妥善保管密码。</p></div></div>' +
      '<div class="form-grid"><div class="field"><label for="set-export-pass">设置导出密码</label><input class="input" id="set-export-pass" type="password" autocomplete="new-password" placeholder="至少 8 位，导入时需要输入相同密码"></div>' +
      '<div class="field"><label for="set-export-pass2">再次输入导出密码</label><input class="input" id="set-export-pass2" type="password" autocomplete="new-password" placeholder="请再次输入相同的导出密码"></div></div>' +
      '<div class="form-actions"><button class="btn btn-primary" type="button" id="set-export-btn">' + icon('lock', 15) + '导出加密配置</button></div>' +
      '<hr class="divider">' +
      '<div class="field"><label for="set-import-file">选择导出文件（.json）</label><input class="input" id="set-import-file" type="file" accept=".json,application/json"></div>' +
      '<div class="field" style="max-width:420px"><label for="set-import-pass">导出时设置的密码</label><input class="input" id="set-import-pass" type="password" autocomplete="off" placeholder="输入导出文件对应的密码"></div>' +
      '<div class="form-actions"><button class="btn btn-ghost" type="button" id="set-import-preview">' + icon('eye', 15) + '解密并预览</button>' +
      '<select class="select" id="set-import-mode" style="max-width:240px"><option value="merge">合并模式（推荐）</option><option value="overwrite">覆盖模式（停用导出外机器人）</option></select>' +
      '<button class="btn btn-primary" type="button" id="set-import-apply" disabled>确认导入</button></div>' +
      '<p class="hint">合并模式：导出文件里的机器人按推送路径新增、恢复或覆盖，未出现在文件里的现有机器人保持不动。覆盖模式：导入后会停用所有不在导出文件里的现有机器人。</p>' +
      '<div id="set-import-preview-box" class="mt-12"></div></div>' +

      '<div class="card"><div class="card-head"><div><h3 class="card-title">登录会话管理</h3><p class="card-sub">如果怀疑账号在其它设备登录，可以在这里把可疑会话踢下线；当前正在使用的会话不能在这里踢出。</p></div><button class="btn btn-ghost btn-sm" type="button" id="set-refresh-sessions">' + icon('refresh', 14) + '刷新</button></div>' + sessionsHTML + '</div>' +

      '<div class="card"><div class="card-head"><div><h3 class="card-title">修改我的密码</h3><p class="card-sub">修改成功后，你在其他设备上的登录会话会全部失效。</p></div></div>' +
      '<div class="form-grid"><div class="field"><label for="set-cur-pass">当前密码</label><input class="input" id="set-cur-pass" type="password" autocomplete="current-password"></div>' +
      '<div class="field"><label for="set-new-pass">新密码</label><input class="input" id="set-new-pass" type="password" autocomplete="new-password" placeholder="至少 10 位，包含两类字符"></div></div>' +
      '<div class="field" style="max-width:360px"><label for="set-new-pass2">确认新密码</label><input class="input" id="set-new-pass2" type="password" autocomplete="new-password"></div>' +
      '<div id="set-pass-msg" class="form-error" role="alert"><span id="set-pass-msg-text"></span></div>' +
      '<div class="form-actions"><button class="btn btn-primary" type="button" id="set-change-pass">修改密码</button></div></div>' +

      '<div class="card"><div class="card-head"><div><h3 class="card-title">关于</h3></div></div>' +
      '<div class="detail-grid"><div class="detail-label">版本</div><div class="detail-value mono">' + esc(cfg.version || '—') + '</div>' +
      '<div class="detail-label">当前站点</div><div class="detail-value mono">' + esc(cfg.base_url || '—') + '</div>' +
      '<div class="detail-label">运行模式</div><div class="detail-value">' + (cfg.dev_mode ? '开发测试（DEV_MODE=1）' : '生产') + '</div></div></div>';

    var capToggle = document.getElementById('set-captcha-enabled');
    var capOffHint = document.getElementById('set-captcha-off-hint');
    if (capToggle && capOffHint) {
      capToggle.addEventListener('change', function () {
        capOffHint.hidden = capToggle.checked;
      });
    }
    document.getElementById('set-save-captcha').addEventListener('click', async function () {
      var btn = this;
      var wantEnabled = capToggle ? capToggle.checked : true;
      if (cfg.captcha_enabled !== false && !wantEnabled) {
        if (!window.confirm('关闭后登录页将不再要求阿里云 ESA 人机验证，自动化测试工具可以只用账号密码登录。\n\n此功能仅建议测试期间使用，正式上线前请重新开启。确认关闭？')) {
          return;
        }
      }
      btn.disabled = true;
      try {
        var saved = await api('/api/admin/settings', {
          method: 'PUT',
          body: {
            captcha_enabled: wantEnabled,
            captcha_prefix: document.getElementById('set-prefix').value.trim(),
            captcha_scene_id: document.getElementById('set-scene').value.trim(),
            captcha_region: document.getElementById('set-region').value
          }
        });
        cfg.captcha_enabled = saved.captcha_enabled !== false;
        toast(cfg.captcha_enabled ? '验证码配置已保存，人机验证已启用' : '验证码配置已保存，人机验证已关闭（仅建议测试期使用）', cfg.captcha_enabled ? 'ok' : 'warn');
      } catch (e) { toast(e.message, 'err'); }
      finally { btn.disabled = false; }
    });
    var mediaCleanupBtn = document.getElementById('set-media-cleanup');
    if (mediaCleanupBtn) {
      mediaCleanupBtn.addEventListener('click', async function () {
        var days = parseInt(document.getElementById('set-media-days').value, 10) || 0;
        if (days < 1 || days > 3650) { toast('请输入 1 到 3650 之间的天数', 'err'); return; }
        if (!window.confirm('确认清理 ' + days + ' 天前的媒体文件？清理后这些消息的图片/语音/视频/文件将无法再查看，消息文本记录保留。')) {
          return;
        }
        mediaCleanupBtn.disabled = true;
        try {
          var res = await api('/api/admin/media/cleanup', { method: 'POST', body: { days: days } });
          toast('已清理 ' + (res.removed || 0) + ' 条过期媒体', 'ok');
          renderSettingsPage();
        } catch (e) { toast(e.message, 'err'); mediaCleanupBtn.disabled = false; }
      });
    }
    var msgCleanupBtn = document.getElementById('set-msg-cleanup');
    if (msgCleanupBtn) {
      msgCleanupBtn.addEventListener('click', async function () {
        var days = parseInt(document.getElementById('set-msg-days').value, 10) || 0;
        if (days < 1 || days > 3650) { toast('请输入 1 到 3650 之间的天数', 'err'); return; }
        var ok = await confirmDialog({ title: '确认清理 ' + days + ' 天前的消息？', message: '将永久删除这些消息、关联的媒体文件与定时任务执行记录，删除后不可恢复。建议先备份数据。', confirmText: '确认清理', danger: true });
        if (!ok) return;
        msgCleanupBtn.disabled = true;
        try {
          var res = await api('/api/admin/maintenance/cleanup', { method: 'POST', body: { days: days, confirm: true } });
          toast('已清理消息 ' + (res.messages_removed || 0) + ' 条，回收媒体文件 ' + (res.files_removed || 0) + ' 个', 'ok');
          renderSettingsPage();
        } catch (e) { toast(e.message, 'err'); msgCleanupBtn.disabled = false; }
      });
    }
    // 两步验证：开启 / 校验动态码启用 / 关闭 / 重新生成恢复码。
    var totpSetupBtn = document.getElementById('totp-setup-btn');
    if (totpSetupBtn) {
      totpSetupBtn.addEventListener('click', async function () {
        totpSetupBtn.disabled = true;
        try {
          var res = await api('/api/admin/totp/setup', { method: 'POST', body: {} });
          var box = document.getElementById('totp-setup-box');
          box.innerHTML = '<div class="callout">' + icon('info', 17) + '<div>请用手机身份验证器（Google Authenticator、Microsoft Authenticator 等）扫描下方二维码，或手动输入密钥添加账号；然后输入验证器显示的 6 位动态码完成开启。密钥 10 分钟内有效。</div></div>' +
            '<div class="totp-setup-grid">' +
            (res.qr_svg
              ? '<div class="totp-qr" role="group" aria-label="两步验证二维码">' + res.qr_svg + '</div>'
              : '<div class="totp-qr totp-qr-empty">二维码生成失败，请使用右侧密钥手动添加</div>') +
            '<div class="totp-setup-detail">' +
            '<div class="secret-box"><div class="secret-label"><span>两步验证密钥（仅本次设置显示）</span><button class="btn btn-ghost btn-sm" type="button" data-copy="' + esc(res.secret) + '">' + icon('copy', 13) + '复制密钥</button></div><div class="secret-value">' + esc(res.secret) + '</div></div>' +
            '<div class="copy-row mt-8"><input class="input mono" readonly value="' + esc(res.otpauth_url) + '"><button class="btn btn-ghost btn-sm" type="button" data-copy="' + esc(res.otpauth_url) + '">复制 otpauth 链接</button></div>' +
            '<div class="field mt-12" style="max-width:320px"><label for="totp-enable-code">输入身份验证器当前 6 位动态码</label><input class="input" id="totp-enable-code" inputmode="numeric" autocomplete="one-time-code" maxlength="6" placeholder="6 位数字"></div>' +
            '<button class="btn btn-primary" type="button" id="totp-enable-btn">确认开启两步验证</button>' +
            '</div></div>';
          box.querySelectorAll('[data-copy]').forEach(function (b) { b.addEventListener('click', function () { copyText(b.getAttribute('data-copy')); }); });
          document.getElementById('totp-enable-btn').addEventListener('click', async function () {
            var code = document.getElementById('totp-enable-code').value.trim();
            if (!/^\d{6}$/.test(code)) { toast('请输入 6 位数字动态码', 'err'); return; }
            this.disabled = true;
            try {
              var enabled = await api('/api/admin/totp/enable', { method: 'POST', body: { code: code } });
              state.totpRecoveryCodes = enabled.recovery_codes || [];
              toast('两步验证已开启，请保存恢复码', 'ok');
              renderSettingsPage();
            } catch (e) { toast(e.message, 'err'); this.disabled = false; }
          });
        } catch (e) { toast(e.message, 'err'); totpSetupBtn.disabled = false; }
      });
    }
    var totpDisableBtn = document.getElementById('totp-disable-btn');
    if (totpDisableBtn) {
      totpDisableBtn.addEventListener('click', async function () {
        var pass = document.getElementById('totp-pass').value;
        var code = document.getElementById('totp-code-current').value.trim();
        if (!pass || !code) { toast('请填写当前密码和动态验证码/恢复码', 'err'); return; }
        var ok = await confirmDialog({ title: '关闭两步验证？', message: '关闭后登录将不再要求动态验证码，恢复码也会全部失效。', confirmText: '关闭', danger: true });
        if (!ok) return;
        totpDisableBtn.disabled = true;
        try {
          await api('/api/admin/totp/disable', { method: 'POST', body: { password: pass, code: code } });
          state.totpRecoveryCodes = null;
          toast('两步验证已关闭', 'ok');
          renderSettingsPage();
        } catch (e) { toast(e.message, 'err'); totpDisableBtn.disabled = false; }
      });
    }
    var totpClearBtn = document.getElementById('totp-clear-codes');
    if (totpClearBtn) {
      totpClearBtn.addEventListener('click', function () {
        state.totpRecoveryCodes = null;
        renderSettingsPage();
      });
    }
    var totpRegenBtn = document.getElementById('totp-regen-btn');
    if (totpRegenBtn) {
      totpRegenBtn.addEventListener('click', async function () {
        var pass = document.getElementById('totp-pass').value;
        var code = document.getElementById('totp-code-current').value.trim();
        if (!pass || !code) { toast('请填写当前密码和动态验证码/恢复码', 'err'); return; }
        var ok = await confirmDialog({ title: '重新生成恢复码？', message: '旧的 10 个恢复码会全部失效，并生成新的 10 个一次性恢复码。', confirmText: '重新生成' });
        if (!ok) return;
        totpRegenBtn.disabled = true;
        try {
          var res = await api('/api/admin/totp/recovery-codes/regenerate', { method: 'POST', body: { password: pass, code: code } });
          state.totpRecoveryCodes = res.recovery_codes || [];
          toast('恢复码已重新生成，请保存', 'ok');
          renderSettingsPage();
        } catch (e) { toast(e.message, 'err'); totpRegenBtn.disabled = false; }
      });
    }
    document.getElementById('set-detect-ip').addEventListener('click', async function () {
      var btn = this;
      btn.disabled = true;
      btn.textContent = '探测中…';
      try {
        var res = await api('/api/admin/detect-public-ip', { method: 'POST' });
        document.getElementById('set-ip').value = res.ip;
        toast('已探测到公网 IP：' + res.ip, 'ok');
      } catch (e) { toast(e.message, 'err'); }
      finally { btn.disabled = false; btn.innerHTML = icon('refresh', 15) + '自动探测'; }
    });
    document.getElementById('set-save-ip').addEventListener('click', async function () {
      try {
        await api('/api/admin/settings', { method: 'PUT', body: { server_public_ip: document.getElementById('set-ip').value.trim() } });
        toast('服务器公网 IP 已保存', 'ok');
      } catch (e) { toast(e.message, 'err'); }
    });
    // 配置导出：调用后端加密导出并触发浏览器下载 json 文件。
    document.getElementById('set-export-btn').addEventListener('click', async function () {
      var btn = this;
      var pass = document.getElementById('set-export-pass').value;
      var pass2 = document.getElementById('set-export-pass2').value;
      if (pass.length < 8) { toast('导出密码至少需要 8 个字符', 'err'); return; }
      if (pass !== pass2) { toast('两次输入的导出密码不一致', 'err'); return; }
      btn.disabled = true;
      try {
        var data = await api('/api/admin/config/export', { method: 'POST', body: { password: pass } });
        var stamp = new Date().toISOString().replace(/[-:T]/g, '').slice(0, 14);
        var blob = new Blob([JSON.stringify(data, null, 2)], { type: 'application/json' });
        var dlUrl = URL.createObjectURL(blob);
        var link = document.createElement('a');
        link.href = dlUrl;
        link.download = 'wecom-notice-config-' + stamp + '.json';
        document.body.appendChild(link);
        link.click();
        link.remove();
        setTimeout(function () { URL.revokeObjectURL(dlUrl); }, 3000);
        toast('加密配置已导出并开始下载', 'ok');
      } catch (e) { toast(e.message, 'err'); }
      finally { btn.disabled = false; }
    });

    // 配置导入：先预览确认，再按所选模式应用；文件或密码变化时重置预览结果。
    var importPayload = null;
    var importFile = document.getElementById('set-import-file');
    var importPass = document.getElementById('set-import-pass');
    var importPreviewBox = document.getElementById('set-import-preview-box');
    var importApplyBtn = document.getElementById('set-import-apply');
    function resetImportPreview() {
      importPayload = null;
      importApplyBtn.disabled = true;
      importPreviewBox.innerHTML = '';
    }
    importFile.addEventListener('change', resetImportPreview);
    importPass.addEventListener('input', resetImportPreview);
    document.getElementById('set-import-preview').addEventListener('click', async function () {
      var btn = this;
      var file = importFile.files && importFile.files[0];
      var pass = importPass.value;
      if (!file) { toast('请先选择导出文件', 'err'); return; }
      if (!pass) { toast('请输入导出密码', 'err'); return; }
      if (file.size > 4 * 1024 * 1024) { toast('导出文件过大（最大 4MB）', 'err'); return; }
      var text;
      try {
        text = await file.text();
        JSON.parse(text);
      } catch (e) { toast('文件不是有效的 JSON 导出文件', 'err'); return; }
      btn.disabled = true;
      importPreviewBox.innerHTML = loadingHTML();
      try {
        var res = await api('/api/admin/config/import/preview', { method: 'POST', body: { export_data: text, password: pass } });
        var sum = res.summary || {};
        var actionLabel = { create: '新增', update: '更新', restore: '恢复' };
        var botRows = (sum.bots || []).map(function (b) {
          return '<tr><td>' + esc(b.name || '（未命名）') + '</td><td class="mono">/' + esc(b.route_suffix) + '</td>' +
            '<td><span class="badge ' + (b.action === 'create' ? 'ok' : (b.action === 'restore' ? 'warn' : '')) + '">' + esc(actionLabel[b.action] || b.action) + '</span></td>' +
            '<td class="td-muted">' + b.rule_count + ' 条规则' + (b.ai_rule_count ? '（含 AI 配置 ' + b.ai_rule_count + ' 条）' : '') + ' · ' + b.send_key_count + ' 个额外令牌 · ' + (b.schedule_count || 0) + ' 个定时计划</td><td class="td-muted">' + (b.has_webhook ? '有 webhook' : '无 webhook') + '</td></tr>';
        }).join('');
        var notInExport = sum.existing_not_in_export || [];
        importPreviewBox.innerHTML =
          '<div class="callout ok">' + icon('check', 17) + '<div>解密成功：共 ' + sum.bots_total + ' 个机器人 · ' + sum.rules_total + ' 条关键词规则（AI 配置 ' + (sum.ai_rules_total || 0) + ' 条） · ' + sum.send_keys_total + ' 个额外令牌 · ' + (sum.scheduled_total || 0) + ' 个定时计划 · ' + sum.tokens_total + ' 个读取 Token · ' + sum.settings_total + ' 项设置' + (sum.has_ai_settings ? ' · 含 AI 设置（不含 API Key）' : '') + '</div></div>' +
          '<div class="table-wrap mt-8"><table><thead><tr><th>机器人</th><th>推送路径</th><th>动作</th><th>包含内容</th><th>转发</th></tr></thead><tbody>' + botRows + '</tbody></table></div>' +
          (notInExport.length ? '<div class="callout warn mt-8">' + icon('warning', 17) + '<div>覆盖模式下将停用以下不在导出文件里的现有机器人：' + esc(notInExport.join('、')) + '</div></div>' : '');
        importPayload = { text: text, password: pass };
        importApplyBtn.disabled = false;
      } catch (e) {
        importPayload = null;
        importApplyBtn.disabled = true;
        importPreviewBox.innerHTML = '<div class="callout err">' + icon('warning', 17) + '<div>' + esc(e.message) + '</div></div>';
      } finally { btn.disabled = false; }
    });
    importApplyBtn.addEventListener('click', async function () {
      if (!importPayload) { toast('请先解密并预览导出文件', 'err'); return; }
      var btn = this;
      var mode = document.getElementById('set-import-mode').value;
      var modeText = mode === 'overwrite' ? '覆盖模式：导出文件之外的现有机器人会被停用' : '合并模式：只新增/恢复/更新导出文件里的机器人';
      var ok = await confirmDialog({ title: '确认导入配置？', message: modeText + '。导入后会立即生效，并清空当前机器人凭据缓存；建议先导出当前配置备份。', confirmText: '确认导入', danger: mode === 'overwrite' });
      if (!ok) return;
      btn.disabled = true;
      try {
        var res = await api('/api/admin/config/import', { method: 'POST', body: { export_data: importPayload.text, password: importPayload.password, mode: mode } });
        var r = res.result || {};
        importPreviewBox.innerHTML = '<div class="callout ok">' + icon('check', 17) + '<div><strong>配置导入完成。</strong> 机器人：新增 ' + (r.bots_created || 0) + ' · 更新 ' + (r.bots_updated || 0) + ' · 停用 ' + (r.bots_soft_deleted || 0) +
          '；关键词规则 ' + (r.rules_imported || 0) + ' 条（AI 配置 ' + (r.ai_rules_imported || 0) + ' 条） · 额外推送令牌 ' + (r.send_keys_imported || 0) + ' 个 · 定时计划 ' + (r.schedules_imported || 0) + ' 个 · 读取 Token ' + (r.tokens_imported || 0) + ' 个 · 设置 ' + (r.settings_imported || 0) + ' 项' +
          (r.ai_settings_imported ? ' · AI 非敏感设置已更新（保留本机 API Key）' : '') + '。</div></div>';
        importPayload = null;
        toast('配置导入完成', 'ok');
      } catch (e) { toast(e.message, 'err'); importApplyBtn.disabled = false; }
    });

    // AI 辅助：保存配置与测试连接。
    var aiSaveBtn = document.getElementById('ai-save');
    if (aiSaveBtn && aiCfg) {
      aiSaveBtn.addEventListener('click', async function () {
        var btn = this;
        var enabledEl = document.getElementById('ai-enabled');
        var consentEl = document.getElementById('ai-consent');
        var enabled = enabledEl.checked;
        var consent = consentEl.checked;
        var baseUrl = document.getElementById('ai-base-url').value.trim();
        var model = document.getElementById('ai-model').value.trim();
        var timeoutVal = Number(document.getElementById('ai-timeout').value.trim());
        var maxTokensVal = Number(document.getElementById('ai-max-tokens').value.trim());
        var dailyLimitVal = Number(document.getElementById('ai-daily-limit').value.trim());
        if (!Number.isInteger(timeoutVal) || timeoutVal < 1 || timeoutVal > 120) { toast('AI 超时时间应为 1～120 的整数秒', 'err'); return; }
        if (!Number.isInteger(maxTokensVal) || maxTokensVal < 32 || maxTokensVal > 4096) { toast('AI 最大输出 tokens 应为 32～4096 的整数', 'err'); return; }
        if (!Number.isInteger(dailyLimitVal) || dailyLimitVal < 0 || dailyLimitVal > 100000) { toast('AI 每日调用上限应为 0～100000 的整数（0 表示不限制）', 'err'); return; }
        if (enabled && !consent) { toast('启用 AI 功能前请先勾选知情同意', 'err'); return; }
        var keyValue = document.getElementById('ai-api-key').value.trim();
        var clearEl = document.getElementById('ai-clear-key');
        var wantsClear = !!(clearEl && clearEl.checked);
        if (enabled && !keyValue && (!aiCfg.api_key_configured || wantsClear)) { toast('启用 AI 功能前请填写并保存 API Key', 'err'); return; }
        var payload = {
          enabled: enabled, consent: consent, base_url: baseUrl, model: model,
          timeout_sec: timeoutVal, max_tokens: maxTokensVal, daily_limit: dailyLimitVal
        };
        if (keyValue) payload.api_key = keyValue;
        if (wantsClear) payload.clear_api_key = true;
        btn.disabled = true;
        try {
          await api('/api/admin/ai/settings', { method: 'PUT', body: payload });
          toast('AI 配置已保存', 'ok');
          renderSettingsPage();
        } catch (e) { toast(e.message, 'err'); btn.disabled = false; }
      });
    }
    var aiTestBtn = document.getElementById('ai-test');
    if (aiTestBtn) {
      aiTestBtn.addEventListener('click', async function () {
        var btn = this;
        var resultEl = document.getElementById('ai-test-result');
        btn.disabled = true;
        resultEl.innerHTML = loadingHTML('正在测试连接…');
        try {
          var res = await api('/api/admin/ai/test', { method: 'POST', body: {} });
          var usage = res.usage || {};
          resultEl.innerHTML = '<div class="callout ok">' + icon('check', 17) + '<div><strong>连接成功：模型 ' + esc(res.model || '—') + '</strong>，耗时 ' + esc(res.latency_ms || 0) + ' ms，tokens ' + (usage.prompt_tokens || 0) + '/' + (usage.completion_tokens || 0) + '（已计入今日用量）。</div></div>';
          toast('AI 连接测试成功', 'ok');
        } catch (e) {
          resultEl.innerHTML = '<div class="callout err">' + icon('warning', 17) + '<div>' + esc(e.message) + '</div></div>';
        } finally { btn.disabled = false; }
      });
    }

    // 会话管理：刷新与踢下线。
    document.getElementById('set-refresh-sessions').addEventListener('click', function () { renderSettingsPage(); });
    view.querySelectorAll('[data-kick-session]').forEach(function (btn) {
      btn.addEventListener('click', async function () {
        var username = btn.getAttribute('data-kick-user') || '该账号';
        var ok = await confirmDialog({ title: '踢下线这个会话？', message: '「' + username + '」的这个登录会话会立即失效，对应设备需要重新登录。', confirmText: '踢下线', danger: true });
        if (!ok) return;
        try {
          await api('/api/admin/sessions/' + btn.getAttribute('data-kick-session'), { method: 'DELETE' });
          toast('会话已踢下线', 'ok');
          renderSettingsPage();
        } catch (e) { toast(e.message, 'err'); }
      });
    });
    document.getElementById('set-change-pass').addEventListener('click', async function () {
      var msgBox = document.getElementById('set-pass-msg');
      var msgText = document.getElementById('set-pass-msg-text');
      msgBox.classList.remove('show');
      var cur = document.getElementById('set-cur-pass').value;
      var n1 = document.getElementById('set-new-pass').value;
      var n2 = document.getElementById('set-new-pass2').value;
      if (!cur || !n1) { msgText.textContent = '请填写当前密码和新密码'; msgBox.classList.add('show'); return; }
      if (n1 !== n2) { msgText.textContent = '两次输入的新密码不一致'; msgBox.classList.add('show'); return; }
      try {
        await api('/api/admin/change-password', { method: 'POST', body: { current_password: cur, new_password: n1 } });
        toast('密码已修改，其他设备已下线', 'ok');
        document.getElementById('set-cur-pass').value = '';
        document.getElementById('set-new-pass').value = '';
        document.getElementById('set-new-pass2').value = '';
      } catch (e) {
        msgText.textContent = e.message;
        msgBox.classList.add('show');
      }
    });
  }

  /* ---------------- 全局事件与启动 ---------------- */

  document.addEventListener('click', function (e) {
    var link = e.target.closest ? e.target.closest('a[data-link]') : null;
    if (link) {
      var href = link.getAttribute('href');
      if (href && href.charAt(0) === '/' && !e.metaKey && !e.ctrlKey && !e.shiftKey && e.button === 0) {
        e.preventDefault();
        navigate(href);
        return;
      }
    }
    var themeOpen = e.target.closest ? e.target.closest('[data-open-theme]') : null;
    if (themeOpen) {
      e.preventDefault();
      if (window.WCTheme && typeof window.WCTheme.openPicker === 'function') window.WCTheme.openPicker();
      else toast('外观模块未加载，请刷新页面后重试', 'err');
      return;
    }
    var copyEl = e.target.closest ? e.target.closest('[data-copy]') : null;
    if (copyEl) {
      e.preventDefault();
      copyText(copyEl.getAttribute('data-copy') || '');
      return;
    }
    var toggle = e.target.closest ? e.target.closest('[data-toggle-for]') : null;
    if (toggle) {
      var target = document.getElementById(toggle.getAttribute('data-toggle-for'));
      if (target) {
        var show = target.type === 'password';
        target.type = show ? 'text' : 'password';
        toggle.setAttribute('aria-label', show ? '隐藏密码' : '显示密码');
        toggle.innerHTML = icon(show ? 'eyeOff' : 'eye', 17);
      }
    }
  });

  window.addEventListener('popstate', function () { renderRoute(); });

  async function init() {
    initPWAListeners();
    try {
      var data = await api('/api/admin/session');
      state.user = data.user;
    } catch (e) {
      return;
    }
    renderLayout();
    renderRoute();
  }

  init();
})();
