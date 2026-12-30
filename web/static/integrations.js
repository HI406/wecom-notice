(function () {
  'use strict';
  var root = typeof window !== 'undefined' ? window : null;
  if (!root || !root.WCIntegrationCore || !root.document) return;
  var C = root.WCIntegrationCore;
  var doc = root.document;
  var DEFAULT_MESSAGE = '这是一条来自消息中转站的测试通知';
  var PUSH_LABELS = ['选应用', '创建通知密钥', '填写内容', '复制配置', '平台自测', '测试你的程序'];
  var RECV_HUB_LABELS = ['选应用', '选方式', '配置接收', '保存凭证', '准备验证', '微信真实测试', '消息示例'];
  var RECV_WEBHOOK_LABELS = ['选应用', '选方式', '填接收地址', '保存密钥', '启动并验证', '微信真实测试', '消息示例'];
  var RECV_PULL_LABELS = ['选应用', '选方式', '创建读取凭证', '保存读取凭证', '准备微信测试', '微信真实测试', '消息示例'];
  var PUSH_TYPE_LABELS = { text: '文字', markdown: 'Markdown', image: '图片', textcard: '链接卡片' };
  var PUSH_TYPE_DEFS = [
    { type: 'text', icon: 'text', title: '文字 TXT', desc: '纯文本 msg，最多 2048 字节' },
    { type: 'markdown', icon: 'markdown', title: 'Markdown', desc: '企业微信 Markdown，最多 4096 字节' },
    { type: 'image', icon: 'image', title: '图片', desc: '通过 image_url 发送 JPEG / PNG' },
    { type: 'textcard', icon: 'link', title: '链接卡片', desc: '标题、摘要、跳转链接与按钮' }
  ];

  function newPush() {
    return { step: 1, name: '', nameTouched: false, secret: null, keyId: null, keySaved: false,
      method: 'POST', msgType: 'text', message: DEFAULT_MESSAGE,
      imageUrl: '', cardTitle: '', cardDesc: '', cardUrl: '', cardBtn: '',
      selfResult: null, selfNotReceived: false, sending: false,
      skipTest: false, skippedTest: false,
      sourceLoading: false, sourceChecking: false, sourceBaseline: null, sourceError: '',
      sourceChecked: false, sourceEvidence: null, sourceNotReceived: false, done: false };
  }

  function newRecv(botId) {
    return { botId: botId || null, method: null, hubStep: 1,
      webhook: { step: 1, loading: true, loadError: '', existing: null, replace: false, url: '', error: '', busy: false,
        secret: null, saved: false, testing: false, testResult: null, enabled: false,
        baselineLoading: false, baselineError: '', baseline: null, checking: false, checked: false,
        evidence: null, delivery: null, checkError: '', notReceived: false, pullResult: null, example: 'text' },
      pull: { name: '', days: 90, secret: null, tokenId: null, saved: false, busy: false, error: '', result: null, example: 'text', showExamples: false } };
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
    function pushOptions(p) {
      p = p || s.push;
      return { method: C.normalizePushMethod(p.method), msgType: C.normalizePushMsgType(p.msgType), message: p.message,
        imageUrl: p.imageUrl, cardTitle: p.cardTitle, cardDesc: p.cardDesc, cardUrl: p.cardUrl, cardBtn: p.cardBtn };
    }
    function pushTypeLabel(type) { return PUSH_TYPE_LABELS[C.normalizePushMsgType(type)] || '文字'; }
    function currentPushConfig() {
      var b = currentPushBot();
      return C.buildPushConfig(b ? b.send_url : '', s.push.secret || '', pushOptions(s.push));
    }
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
    function pageHead(title, sub, extraActions) {
      return '<div class="int-page-head"><div><h1 id="int-title" tabindex="-1">' + esc(title) + '</h1>' + (sub ? '<p class="int-lead">' + esc(sub) + '</p>' : '') + '</div>' +
        '<div class="page-actions">' + (extraActions || '') + '<button type="button" class="btn btn-quiet btn-sm" id="int-open-manager">已有配置管理</button></div></div>';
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
        s.recv.method = null; s.recv.hubStep = 1; s.screen = 'receive-home';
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
        var msgType = C.normalizePushMsgType(p.msgType);
        var method = C.normalizePushMethod(p.method);
        var isMarkdown = msgType === 'markdown';
        var len = C.utf8Length(p.message || '');
        var maxBytes = isMarkdown ? C.MAX_MARKDOWN_BYTES : C.MAX_TEXT_BYTES;
        h += '<section class="card int-focus" aria-labelledby="int-step-title"><div class="int-eyebrow">第 3 步，共 6 步</div><h2 id="int-step-title" tabindex="-1">选择调用方式和消息类型</h2><p class="int-desc">先确定你的程序要用 POST 还是 GET，以及要发送哪种消息；下面的示例和后面的平台自测都会按这里的选择生成。含 {{变量}} 的内容会原样发送，不会替换。</p>';
        h += '<div class="int-option-block"><div class="int-option-label">请求方式</div><div class="segmented int-http-seg" id="int-http-method-seg" role="group" aria-label="请求方式">' +
          '<button type="button" data-int-http-method="POST" class="' + (method === 'POST' ? 'active' : '') + '" aria-pressed="' + (method === 'POST' ? 'true' : 'false') + '">POST</button>' +
          '<button type="button" data-int-http-method="GET" class="' + (method === 'GET' ? 'active' : '') + '" aria-pressed="' + (method === 'GET' ? 'true' : 'false') + '">GET</button></div>' +
          '<p class="hint" id="int-http-method-hint">' + (method === 'GET' ? 'GET：参数拼在 URL 查询字符串中，不需要请求体，适合简单脚本或旧平台。' : 'POST：参数默认放在 JSON 请求体中，字段清晰，适合大多数程序和容器；也支持改用请求头 X-Sendkey / X-Msg / X-Msg-Type 传递（如 Rin 这类只能往请求头塞凭证的平台），两种写法效果一样。') + '</p></div>';
        h += '<div class="int-option-block"><div class="int-option-label">消息类型</div><div class="int-type-grid" id="int-msg-type-grid" role="group" aria-label="消息类型">' +
          PUSH_TYPE_DEFS.map(function (t) {
            var active = msgType === t.type;
            return '<button type="button" class="int-type-option' + (active ? ' active' : '') + '" data-int-msg-type="' + t.type + '" aria-pressed="' + (active ? 'true' : 'false') + '"><span class="int-type-icon">' + ctx.icon(t.icon, 16) + '</span><span class="int-type-copy"><strong>' + esc(t.title) + '</strong><small>' + esc(t.desc) + '</small></span><span class="int-type-check">' + ctx.icon('check', 12) + '</span></button>';
          }).join('') + '</div></div>';
        if (msgType === 'text' || msgType === 'markdown') {
          h += '<label class="field int-field" for="int-message"><span>' + (isMarkdown ? 'Markdown 内容（msg_type=markdown）' : '通知文字（msg_type=text）') + '</span><textarea class="input int-textarea" id="int-message" rows="4" spellcheck="false" aria-describedby="int-byte-count">' + esc(p.message) + '</textarea><small class="hint int-byte-count" id="int-byte-count">' + len + ' / ' + maxBytes + ' 字节</small></label>' +
            (isMarkdown ? '<p class="hint">提示：企业微信客户端支持 Markdown，但个人微信端不渲染 Markdown；含验证码时平台会自动转成纯文本重排。</p>' : '');
        } else if (msgType === 'image') {
          h += '<label class="field int-field" for="int-image-url"><span>图片 URL（image_url）</span><input class="input mono" id="int-image-url" type="url" inputmode="url" autocomplete="off" spellcheck="false" placeholder="https://example.com/pic.png" value="' + esc(p.imageUrl) + '" aria-describedby="int-image-hint"><small class="hint" id="int-image-hint">填写可公网访问的 JPEG / PNG 图片地址。GET 会把 image_url 放在 URL 参数中，POST 放在 JSON 请求体中；远程地址会做内网拦截。</small></label>';
        } else {
          h += '<div class="form-grid"><label class="field int-field" for="int-card-title"><span>卡片标题（title）</span><input class="input" id="int-card-title" maxlength="128" autocomplete="off" placeholder="例如：服务器告警通知" value="' + esc(p.cardTitle) + '"></label>' +
            '<label class="field int-field" for="int-card-btn"><span>按钮文字（btntxt，可选）</span><input class="input" id="int-card-btn" maxlength="4" autocomplete="off" placeholder="详情" value="' + esc(p.cardBtn) + '"></label></div>' +
            '<label class="field int-field" for="int-card-desc"><span>卡片描述（description）</span><textarea class="input int-textarea" id="int-card-desc" rows="3" maxlength="512" spellcheck="false" placeholder="展示在标题下方的摘要说明">' + esc(p.cardDesc) + '</textarea></label>' +
            '<label class="field int-field" for="int-card-url"><span>跳转链接（url）</span><input class="input mono" id="int-card-url" type="url" inputmode="url" autocomplete="off" spellcheck="false" placeholder="https://example.com/detail" value="' + esc(p.cardUrl) + '"></label>';
        }
        h += '<div id="int-message-status" role="status" aria-live="polite"></div>';
        h += '<div class="int-actions"><button type="button" class="btn btn-quiet" id="int-back-2">返回上一步</button><span class="int-spacer"></span><button type="button" class="btn btn-primary btn-lg" id="int-next-3">下一步：生成推送配置</button></div></section>';
        return h;
      }
      var cfg = currentPushConfig();
      if (p.step === 4) {
        h += '<section class="card int-focus" aria-labelledby="int-step-title"><div class="int-eyebrow">第 4 步，共 6 步</div><h2 id="int-step-title" tabindex="-1">复制配置，填到你的程序或旧平台</h2><p class="int-desc">使用第 1 步选中的配置' + esc(botConfigLabel(bot)) + '。下面的示例已按你选择的「' + esc(cfg.method) + ' + ' + esc(pushTypeLabel(p.msgType)) + '（msg_type=' + esc(C.normalizePushMsgType(p.msgType)) + '）」生成，并填好了这次的通知密钥，可以直接粘贴使用。</p>';
        h += '<div class="int-config-meta"><span class="int-meta-pill"><strong>请求方式</strong>' + esc(cfg.method) + '</span><span class="int-meta-pill"><strong>消息类型</strong>' + esc(pushTypeLabel(p.msgType)) + '（' + esc(C.normalizePushMsgType(p.msgType)) + '）</span><button type="button" class="int-linkbtn int-config-edit" id="int-edit-options">修改请求方式或类型</button></div>';
        h += '<pre class="int-config-code" id="int-config-code" tabindex="0" aria-label="完整推送配置">' + esc(cfg.text) + '</pre>';
        if (cfg.method === 'GET') {
          h += '<p class="int-muted int-small">GET 示例不需要请求头与请求体，所有参数都在 URL 查询字符串中；参数中的密钥、换行和中文都已按 URL 规则编码。</p>';
        } else {
          // POST 时额外展示「sendkey 放请求头」的等价写法，解决 Rin 等平台只能往请求头塞凭证的困惑。
          h += '<p class="int-muted int-small" style="margin-top:10px"><strong>参数放哪都行：</strong><code>sendkey</code> / <code>msg</code> / <code>msg_type</code> 既可放在 JSON 请求体里（如上），也可以改用请求头 <code>X-Sendkey</code> / <code>X-Msg</code> / <code>X-Msg-Type</code> 传递，键名不区分大小写，效果完全一样。等价写法（请求头塞密钥、请求体只留业务字段）：</p>';
          if (cfg.textAlt) h += '<pre class="int-config-code" id="int-config-code-alt" tabindex="0" aria-label="请求头塞密钥的等价配置">' + esc(cfg.textAlt) + '</pre>';
        }
        h += '<div class="int-actions int-actions-wrap"><button type="button" class="btn btn-quiet" id="int-back-3">返回上一步</button><span class="int-spacer"></span><button type="button" class="btn btn-soft" data-int-copy="' + esc(cfg.text) + '" data-idle-label="复制完整配置" id="int-copy-config">复制完整配置</button><button type="button" class="btn btn-primary btn-lg" id="int-next-4">下一步：平台先发一条测试</button></div></section>';
        return h;
      }
      if (p.step === 5) {
        h += '<section class="card int-focus" aria-labelledby="int-step-title"><div class="int-eyebrow">第 5 步，共 6 步</div><h2 id="int-step-title" tabindex="-1">先测试平台能否发到你的微信</h2><p class="int-desc">消息中转站会按你选择的「' + esc(cfg.method) + ' + ' + esc(pushTypeLabel(p.msgType)) + '（msg_type=' + esc(C.normalizePushMsgType(p.msgType)) + '）」请求方式，通过第 1 步选中的配置' + esc(botConfigLabel(bot)) + '，向微信真实发送一条测试通知。手机上显示的应用名可能和这里的配置名不同。</p>';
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
          if (r.stage === 'invalid_content') h += '<p class="int-muted int-small"><button type="button" class="int-linkbtn" id="int-edit-message">返回修改通知内容或类型</button></p>';
        }
        h += '</section>'; return h;
      }
      if (p.step === 6) {
        h += '<section class="card int-focus" aria-labelledby="int-step-title"><div class="int-eyebrow">第 6 步，共 6 步</div><h2 id="int-step-title" tabindex="-1">再测试你自己的程序能否发出通知</h2><p class="int-desc">平台刚才发出的测试已收到。现在请用你实际要接入的程序或旧平台，按第 4 步的配置真实发送一条；发完回来检查服务端。</p>';
        var btns = '';
        if (p.sourceLoading) h += '<div class="int-inline-status" role="status"><span class="spinner" aria-hidden="true"></span>正在准备服务端检查…</div>';
        else if (p.sourceError) h += '<div class="int-result is-danger" role="alert"><strong>暂时无法完成服务端检查</strong><p>' + esc(p.sourceError) + '</p></div>';
        var ev = p.sourceEvidence;
        var verifiedSource = false;
        if (ev) {
          var kind = C.classifySourceMessage(ev);
          if (kind.sent) {
            verifiedSource = true;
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
          if (p.sourceChecked && !p.sourceError) h += '<div class="int-result is-warn" role="status"><strong>还没有收到你程序的测试请求</strong><p>请确认程序已经实际发出，并检查下面几项，再回来检查。</p><ul class="int-checklist"><li>推送地址是第 1 步所选应用的地址，不是其它应用的。</li><li>' + (cfg.method === 'GET' ? '请求方法是 GET，sendkey、msg_type 等参数都在 URL 查询字符串中，不需要请求体。' : '请求方法是 POST，请求头包含 Content-Type: application/json，请求体包含 sendkey、msg_type 及对应消息字段。') + '</li><li>通知密钥是这次创建的那一条，并且没有多余空格。</li><li>程序实际发出的内容应与你要测试的「' + esc(pushTypeLabel(p.msgType)) + '（' + esc(C.normalizePushMsgType(p.msgType)) + '）」一致；可在「消息记录」查看是否新增了发出记录。</li></ul></div>';
          if (!p.sourceError) {
            btns = '<button type="button" class="btn btn-soft" data-int-copy="' + esc(cfg.text) + '" data-idle-label="再次复制完整配置">再次复制完整配置</button><span class="int-spacer"></span><button type="button" class="btn btn-primary btn-lg" id="int-source-check"' + (p.sourceBaseline == null || p.sourceChecking ? ' disabled' : '') + '>' + (p.sourceChecking ? '正在检查服务端…' : (p.sourceChecked ? '我已发送，再检查一次' : '检查服务端是否收到')) + '</button>';
          }
        }
        if (p.sourceError && !p.sourceLoading) btns += '<button type="button" class="btn btn-primary" id="int-source-retry-prepare">重试准备检查</button>';
        h += '<div class="int-actions int-actions-wrap">'+btns+'</div>';
        if (p.sourceBaseline != null && !p.sourceError) h += '<p class="int-muted int-small">本次只检查进入服务端的新测试请求，不会用平台自测的消息冒充你的程序。</p>';
        if (!verifiedSource) {
          h += '<div class="int-skip-box"><label class="int-skip-check" for="int-skip-test"><input type="checkbox" id="int-skip-test"' + (p.skipTest ? ' checked' : '') + '><span><strong>接入端不方便测试？先跳过实际测试</strong><small>勾选后可跳过“用你的程序发送并检查服务端”，直接保存当前配置；不会撤销已创建的通知密钥。</small></span></label>';
          if (p.skipTest) h += '<div class="int-result is-warn int-skip-warning" role="alert"><strong>你正在跳过实际测试</strong><p>未经测试无法确认推送地址、sendkey 和消息参数是否填写正确；正式发送时可能收不到消息。请自行核对第 4 步配置，或之后回到「通知接入」重新测试。</p></div><div class="int-actions"><span class="int-spacer"></span><button type="button" class="btn btn-primary btn-lg" id="int-skip-confirm">我了解风险，跳过测试并完成</button></div>';
          h += '</div>';
        }
        h += '</section>'; return h;
      }
      return h;
    }

    async function sendSelfTest() {
      var p = s.push, bot = currentPushBot();
      if (p.sending || !bot || !p.secret) return;
      p.sending = true; p.selfNotReceived = false; render(false);
      var req = C.buildSendRequest(bot.send_url, p.secret, p.message, pushOptions(p)), result;
      var ctrl = new AbortController(); var timer = root.setTimeout(function () { ctrl.abort(); }, 32000);
      try {
        var fetchOpts = { method: req.method, headers: req.headers, credentials: 'omit', cache: 'no-store', signal: ctrl.signal };
        if (req.method !== 'GET') fetchOpts.body = req.body;
        var res = await fetch(req.path, fetchOpts);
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
      var skipped = !!p.skippedTest;
      var actions = (s.intent === 'both' ? '<button type="button" class="btn btn-primary btn-sm" id="int-go-receive">下一步：配置接收回复</button>' : '') +
        '<button type="button" class="btn btn-ghost btn-sm" id="int-push-again">再配一个通知</button>';
      var h = pageHead(skipped ? '通知发送配置已保存（未测试）' : '通知发送已确认收到', skipped ? '你选择了跳过实际测试，请留意未验证风险。' : '最后一步，以你和手机实际收到为准。', actions);
      h += '<section class="card int-done int-done-wide">' +
        '<div class="int-done-hero"><div class="int-done-mark' + (skipped ? ' is-warn' : '') + '" aria-hidden="true">' + (skipped ? '!' : '✓') + '</div><div><div class="int-done-eyebrow' + (skipped ? ' is-warn' : '') + '">' + (skipped ? '已保存 · 未测试' : '配置完成') + '</div><h2 id="int-done-title" tabindex="-1">' + (skipped ? '发送通知配置已保存，但尚未测试' : '发送通知已经配通') + '</h2><p class="int-lead">' + (skipped
          ? '发往第 1 步所选配置' + esc(botConfigLabel(bot)) + '的通知配置和密钥已保留；由于跳过了实际测试，暂时无法确认推送地址、密钥和消息参数是否完全正确。'
          : '发往第 1 步所选配置' + esc(botConfigLabel(bot)) + '的通知已通过两次真实验证。') + '</p></div></div>' +
        '<div class="int-done-panel"><div class="int-done-panel-head"><span>' + (skipped ? '验证状态' : '平台自测') + '</span><span class="badge ' + (skipped ? 'warn">未测试' : 'ok">全部通过') + '</span></div><ul class="int-done-list"><li><span>平台自测</span><strong>你已在微信确认收到</strong></li><li><span>你的程序测试</span><strong>' + (skipped ? '已跳过（未验证）' : '服务端收到请求，微信确认收到') + '</strong></li></ul></div>' +
        '<div class="int-done-foot">' +
        (p.secret ? '<button type="button" class="btn btn-soft" data-int-copy="' + esc(C.buildPushConfig(bot.send_url, p.secret, p.message, pushOptions(p)).text) + '" data-idle-label="' + (skipped ? '复制已保存的配置' : '复制已通过验证的配置') + '">' + ctx.icon('copy', 15) + '<span>' + (skipped ? '复制已保存的配置' : '复制已通过验证的配置') + '</span></button>' : '') +
        '<p class="int-done-note' + (skipped ? ' is-warn' : '') + '">' + ctx.icon(skipped ? 'warning' : 'shield', 15) + '<span>' + (skipped
          ? '风险提示：跳过实际测试后，如果推送地址、sendkey 或消息参数填写有误，正式发送时可能收不到消息。建议接入端方便时回到「通知接入」重新测试，或先按第 4 步示例实际调用一次确认。'
          : (s.intent === 'both' ? '通知发送链路已准备就绪，接下来配置微信回复的接收方式。' : '你只需要发送通知，配置到这里就完成了，不需要设置 Webhook 或读取凭证。')) + '</span></p>' +
        '</div></section>';
      return h;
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
        all('[data-int-http-method]').forEach(function (btn) {
          btn.addEventListener('click', function () {
            p.method = C.normalizePushMethod(btn.getAttribute('data-int-http-method'));
            all('[data-int-http-method]').forEach(function (x) {
              var on = x.getAttribute('data-int-http-method') === p.method;
              x.classList.toggle('active', on); x.setAttribute('aria-pressed', on ? 'true' : 'false');
            });
            var mh = q('#int-http-method-hint');
            if (mh) mh.textContent = p.method === 'GET' ? 'GET：参数拼在 URL 查询字符串中，不需要请求体，适合简单脚本或旧平台。' : 'POST：参数默认放在 JSON 请求体中，字段清晰，适合大多数程序和容器；也支持改用请求头 X-Sendkey / X-Msg / X-Msg-Type 传递（如 Rin 这类只能往请求头塞凭证的平台），两种写法效果一样。';
          });
        });
        all('[data-int-msg-type]').forEach(function (btn) {
          btn.addEventListener('click', function () {
            var next = C.normalizePushMsgType(btn.getAttribute('data-int-msg-type'));
            if (next === p.msgType) return;
            p.msgType = next; render(true);
          });
        });
        var ta = q('#int-message'); var count = q('#int-byte-count');
        if (ta) ta.addEventListener('input', function () { p.message = ta.value; if (count) count.textContent = C.utf8Length(p.message) + ' / ' + (p.msgType === 'markdown' ? C.MAX_MARKDOWN_BYTES : C.MAX_TEXT_BYTES) + ' 字节'; });
        var imageInput = q('#int-image-url'); if (imageInput) imageInput.addEventListener('input', function () { p.imageUrl = imageInput.value; });
        var cardTitleInput = q('#int-card-title'); if (cardTitleInput) cardTitleInput.addEventListener('input', function () { p.cardTitle = cardTitleInput.value; });
        var cardDescInput = q('#int-card-desc'); if (cardDescInput) cardDescInput.addEventListener('input', function () { p.cardDesc = cardDescInput.value; });
        var cardUrlInput = q('#int-card-url'); if (cardUrlInput) cardUrlInput.addEventListener('input', function () { p.cardUrl = cardUrlInput.value; });
        var cardBtnInput = q('#int-card-btn'); if (cardBtnInput) cardBtnInput.addEventListener('input', function () { p.cardBtn = cardBtnInput.value; });
        var b2 = q('#int-back-2'); if (b2) b2.addEventListener('click', function () { p.step = 2; render(true); });
        var n3 = q('#int-next-3'); if (n3) n3.addEventListener('click', function () {
          var v = C.validatePushMessage(p.msgType, { message: p.message, imageUrl: p.imageUrl, cardTitle: p.cardTitle, cardDesc: p.cardDesc, cardUrl: p.cardUrl, cardBtn: p.cardBtn });
          if (!v.ok) {
            var st = q('#int-message-status'); if (st) st.innerHTML = '<div class="int-result is-danger" role="alert"><p>' + esc(v.message) + '</p></div>';
            var first = null;
            if (p.msgType === 'text' || p.msgType === 'markdown') first = q('#int-message');
            else if (p.msgType === 'image') first = q('#int-image-url');
            else first = q('#int-card-title') || q('#int-card-url');
            if (first) first.focus();
            return;
          }
          if (v.msgType === 'text' || v.msgType === 'markdown') p.message = v.value.message;
          else if (v.msgType === 'image') p.imageUrl = v.value.imageUrl;
          else { p.cardTitle = v.value.cardTitle; p.cardDesc = v.value.cardDesc; p.cardUrl = v.value.cardUrl; p.cardBtn = v.value.cardBtn; }
          p.step = 4; render(true);
        });
        if (ta) root.setTimeout(function () { if (alive && q('#int-message') === ta) { ta.focus(); ta.setSelectionRange(ta.value.length, ta.value.length); } }, 0);
      } else if (p.step === 4) {
        var b3 = q('#int-back-3'); if (b3) b3.addEventListener('click', function () { p.step = 3; render(true); });
        var eo = q('#int-edit-options'); if (eo) eo.addEventListener('click', function () { p.step = 3; render(true); });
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
        var sr = q('#int-source-received'); if (sr) sr.addEventListener('click', function () { p.sourceNotReceived = false; p.skippedTest = false; p.done = true; s.screen = 'push-done'; render(true); });
        var sm = q('#int-source-missed'); if (sm) sm.addEventListener('click', function () { p.sourceNotReceived = true; render(false); });
        var skipCb = q('#int-skip-test'); if (skipCb) skipCb.addEventListener('change', function () {
          p.skipTest = !!skipCb.checked;
          render(false);
          root.setTimeout(function () { var again = q('#int-skip-test'); if (again) again.focus(); }, 0);
        });
        var skipBtn = q('#int-skip-confirm'); if (skipBtn) skipBtn.addEventListener('click', function () {
          p.skippedTest = true; p.sourceNotReceived = false; p.done = true; s.screen = 'push-done'; render(true);
        });
      }
    }

    var mgr = { botId: 0, loading: false, error: '', keys: [], tokens: [], webhook: null, loaded: false, confirm: null };
    function startReceive(botId, method, forceReplace) {
      if (s.intent !== 'both') s.intent = 'receive';
      var id = botId || s.recv.botId || defaultBotId();
      s.recv = newRecv(id); s.recv.method = method || null;
      if (method === 'webhook') { s.screen = 'recv-webhook'; render(true); initWebhook(!!forceReplace); return; }
      if (method === 'pull') { s.recv.pull.name = (botById(id) ? botName(botById(id)) + ' 接收测试' : ''); s.screen = 'recv-pull'; render(true); return; }
      // 从发送完成页等已知应用的入口进入时直接到“选方式”，需要更换应用可点“上一步”。
      s.recv.hubStep = id ? 2 : 1;
      s.screen = 'receive-home'; render(true);
    }
    // 渲染接收回复引导向导的第 1～2 步：先选应用，再选接收方式，版式与发送通知向导保持一致。
    function renderReceiveHome() {
      var b = currentRecvBot(), got = s.recv.botId || defaultBotId();
      var step = (s.recv.hubStep === 2 && b) ? 2 : 1;
      var h = pageHead('接收回复', s.intent === 'both' ? '发送已配通。现在单独配置回复怎样交给你；只查看回复不需要配置。' : '把微信里的回复交给你的服务器或程序；只查看回复不需要配置。');
      h += progress(RECV_HUB_LABELS, step);
      if (step === 1) {
        h += '<section class="card int-focus int-recv-hub" aria-labelledby="int-recv-title"><div class="int-eyebrow">第 1 步，共 7 步</div><h2 id="int-recv-title" tabindex="-1">选择要接收回复的应用</h2><p class="int-desc">先选择应用配置。这里列的是配置名称，不一定等于手机微信显示的应用名；请选择你平时能收到通知的那个应用。</p>';
        h += '<label class="field int-field" for="int-recv-bot"><span>接收回复的应用配置</span><select class="input" id="int-recv-bot" autocomplete="off"><option value="">请选择一个应用配置</option>' + activeBots().map(function (x) { return '<option value="' + esc(x.id) + '"' + (Number(x.id) === Number(got) ? ' selected' : '') + '>配置：' + esc(botName(x)) + ' · /' + esc(botRoute(x)) + '</option>'; }).join('') + '</select></label>';
        if (!activeBots().length) h += '<div class="int-result is-warn"><p>还没有可用的企业微信应用，请先让管理员在「机器人」里完成配置。</p></div>';
        else if (b) h += '<p class="int-muted int-small">已选配置：' + esc(botConfigLabel(b)) + '</p>';
        h += '<div class="int-actions"><button type="button" class="btn btn-quiet" id="int-recv-home-back">' + (s.intent === 'both' ? '返回发送完成页' : '返回选择目标') + '</button><span class="int-spacer"></span><button type="button" class="btn btn-primary btn-lg" id="int-recv-next-1"' + (b ? '' : ' disabled') + '>下一步：选择接收方式</button></div></section>';
        return h;
      }
      h += '<section class="card int-focus int-recv-hub" aria-labelledby="int-recv-title"><div class="int-eyebrow">第 2 步，共 7 步</div><h2 id="int-recv-title" tabindex="-1">选择回复怎么交给你</h2><p class="int-desc">已选应用' + esc(botConfigLabel(b)) + '。按你的条件选一种方式，接下来会继续一步一步带你配置并验证。</p>';
      h += '<div class="int-choice-grid int-recv-choice-grid" role="group" aria-label="接收方式">';
      h += '<button type="button" class="int-choice" id="int-recv-webhook"><span class="int-choice-num">有公网 HTTPS 服务器</span><strong>推送到我的服务</strong><span>每次收到回复，平台带签名推送到你的地址。适合有后端程序的你。</span><em>配置 Webhook →</em></button>';
      h += '<button type="button" class="int-choice" id="int-recv-pull"><span class="int-choice-num">没有公网地址</span><strong>让我的程序来拉取</strong><span>消息保存在这里，你的程序凭一条只读凭证按游标分页读取。</span><em>创建读取凭证 →</em></button>';
      h += '<button type="button" class="int-choice" id="int-recv-view"><span class="int-choice-num">只想看看微信回复</span><strong>不接程序，直接看</strong><span>不需要 Webhook，也不需要读取凭证，去消息记录即可。</span><em>打开消息记录 →</em></button></div>';
      h += '<div class="int-actions"><button type="button" class="btn btn-quiet" id="int-recv-home-back">上一步：更换应用</button></div></section>';
      return h;
    }
    function bindReceiveHome() {
      var step = (s.recv.hubStep === 2 && currentRecvBot()) ? 2 : 1;
      var sel = q('#int-recv-bot');
      if (sel) sel.addEventListener('change', function () {
        var nextBot = newRecv(Number(sel.value) || null);
        s.recv.botId = nextBot.botId; s.recv.method = null;
        s.recv.webhook = nextBot.webhook; s.recv.pull = nextBot.pull;
        s.recv.hubStep = 1;
        render(false);
      });
      var next = q('#int-recv-next-1');
      if (next) next.addEventListener('click', function () { if (!currentRecvBot()) return; s.recv.hubStep = 2; render(true); });
      var w = q('#int-recv-webhook'); if (w) w.addEventListener('click', function () { if (s.recv.botId) startReceive(s.recv.botId, 'webhook'); });
      var p = q('#int-recv-pull'); if (p) p.addEventListener('click', function () { if (s.recv.botId) startReceive(s.recv.botId, 'pull'); });
      var v = q('#int-recv-view'); if (v) v.addEventListener('click', function () { ctx.navigate('/messages?bot_id=' + encodeURIComponent(s.recv.botId || '')); });
      var bk = q('#int-recv-home-back'); if (bk) bk.addEventListener('click', function () {
        if (step === 2) { s.recv.hubStep = 1; render(true); return; }
        if (s.intent === 'both') { s.screen = 'push-done'; render(true); } else { s.screen = 'intent'; render(true); }
      });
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
        '    let event = null;',
        '    try { event = JSON.parse(raw); } catch (e) {}',
        '    console.log(new Date().toISOString(), "verified", event && event.type, event && event.content, event);',
        '  });',
        '}).listen(3000, "127.0.0.1", () => console.log("ready"));'
      ];
      return lines.join(newline());
    }
    var recvExampleTabs = [
      { key: 'text', label: '文本 / Markdown' },
      { key: 'image', label: '图片' },
      { key: 'voice', label: '语音' },
      { key: 'video', label: '视频' },
      { key: 'file', label: '文件' },
      { key: 'location', label: '位置' },
      { key: 'link', label: '链接' },
      { key: 'event', label: '事件' }
    ];
    // 构造接收回复各消息类型的示例载荷，示例字段与后端实际转发结构保持一致。
    // 参数：kind 为 webhook 或 pull；typeKey 为消息类型标签 key。
    // 返回值：包含说明文本与格式化 JSON 字符串的对象。
    function buildRecvExample(kind, typeKey) {
      var bot = currentRecvBot();
      var route = bot ? botRoute(bot) : 'notify';
      var displayName = bot ? botName(bot) : '默认应用';
      var botId = bot ? Number(bot.id) : 1;
      var base = (root.location && root.location.origin) || 'https://你的域名';
      var stamp = '2026-12-21T03:00:00Z';
      var id = 1201;
      var msgType = 'text';
      var content = '## hello **world**\n微信发来的原始文本';
      var mediaId = '';
      var mediaHook = null, mediaPull = null, extra = null;
      var note = '';
      if (typeKey === 'image') {
        id = 1202; msgType = 'image'; content = '[图片]'; mediaId = 'MEDIA_ID_IMAGE';
        mediaHook = { available: true, kind: 'image', mime: 'image/jpeg', size: 84213, media_id: mediaId, download_url: base + '/api/v1/media/1202?exp=到期时间戳&sig=签名' };
        mediaPull = { available: true, kind: 'image', mime: 'image/jpeg', size: 84213, media_id: mediaId, download_url: base + '/api/v1/messages/1202/media' };
        note = 'content 只是占位 [图片]；原图请用 media.download_url 获取。Webhook 给的是带时效的签名链接，拉取接口需要携带 Authorization: Bearer <只读凭证>。';
      } else if (typeKey === 'voice') {
        id = 1203; msgType = 'voice'; content = '[语音]'; mediaId = 'MEDIA_ID_VOICE';
        mediaHook = { available: true, kind: 'voice', mime: 'audio/amr', size: 18432, media_id: mediaId, download_url: base + '/api/v1/media/1203?exp=到期时间戳&sig=签名' };
        mediaPull = { available: true, kind: 'voice', mime: 'audio/amr', size: 18432, media_id: mediaId, download_url: base + '/api/v1/messages/1203/media' };
        extra = { format: 'amr' };
        note = 'content 只是占位 [语音]；语音文件请用 media.download_url 获取，编码格式同时出现在 extra.format 与 media.mime 中。';
      } else if (typeKey === 'video') {
        id = 1204; msgType = 'video'; content = '[视频]'; mediaId = 'MEDIA_ID_VIDEO';
        mediaHook = { available: true, kind: 'video', mime: 'video/mp4', size: 1245184, media_id: mediaId, download_url: base + '/api/v1/media/1204?exp=到期时间戳&sig=签名', thumb_available: true, thumb_url: base + '/api/v1/media/1204/thumb?exp=到期时间戳&sig=签名' };
        mediaPull = { available: true, kind: 'video', mime: 'video/mp4', size: 1245184, media_id: mediaId, download_url: base + '/api/v1/messages/1204/media', thumb_available: true, thumb_url: base + '/api/v1/messages/1204/thumb' };
        extra = { format: 'mp4' };
        note = 'content 只是占位 [视频]；视频用 media.download_url 下载，封面用 media.thumb_url（没有封面时 thumb_available=false）。shortvideo 类型保持 type="shortvideo"，媒体字段相同。';
      } else if (typeKey === 'file') {
        id = 1205; msgType = 'file'; content = '季度报告.pdf'; mediaId = 'MEDIA_ID_FILE';
        mediaHook = { available: true, kind: 'file', mime: 'application/pdf', size: 182344, file_name: '季度报告.pdf', media_id: mediaId, download_url: base + '/api/v1/media/1205?exp=到期时间戳&sig=签名' };
        mediaPull = { available: true, kind: 'file', mime: 'application/pdf', size: 182344, file_name: '季度报告.pdf', media_id: mediaId, download_url: base + '/api/v1/messages/1205/media' };
        extra = { file_name: '季度报告.pdf', file_size: 182344 };
        note = 'content 是原文件名；文件本体请用 media.download_url 下载，文件名与大小同时放在 media 和 extra 中。';
      } else if (typeKey === 'location') {
        id = 1206; msgType = 'location'; content = '[位置] 广州塔'; mediaId = '';
        extra = { latitude: 23.1065, longitude: 113.3245, scale: 15, label: '广州塔' };
        note = 'content 是 [位置] 标签摘要；经纬度、缩放级别与地点名称在 extra 中，可直接用于地图或导航。';
      } else if (typeKey === 'link') {
        id = 1207; msgType = 'link'; content = '产品文档'; mediaId = '';
        extra = { title: '产品文档', description: '发布说明与使用指南', url: 'https://example.com/docs' };
        note = 'content 是链接标题；完整标题、描述与链接地址在 extra 中。';
      } else if (typeKey === 'event') {
        id = 1208; msgType = 'event'; content = '事件：subscribe'; mediaId = '';
        extra = { event: 'subscribe' };
        note = '微信事件会以 type="event" 转发，但不触发自动回复；具体事件名在 extra.event，菜单或场景值在 extra.event_key（如有）。';
      } else {
        note = '微信里发来的普通文本会原样放在 content；Markdown 也按普通文本转发（type 仍是 text），不会转成 HTML。';
      }
      var message = { id: id, bot_id: botId, bot_route: route, bot_name: displayName, direction: 'in', type: msgType, from: 'zhangsan', content: content, media_id: mediaId, received_at: stamp };
      if (mediaPull) message.media = mediaPull;
      if (extra) message.extra = extra;
      var event = { event: 'message.received', message_id: id, bot: route, from: 'zhangsan', type: msgType, content: content, media_id: mediaId, received_at: stamp };
      if (mediaHook) event.media = mediaHook;
      if (extra) event.extra = extra;
      var payload = kind === 'webhook' ? event : { messages: [message], next_after_id: id, has_more: false };
      var download = '';
      if (kind === 'webhook' && mediaHook) {
        download = 'curl -sS -o 下载文件 "' + mediaHook.download_url + '"';
        if (mediaHook.thumb_url) download += '\ncurl -sS -o 视频封面.jpg "' + mediaHook.thumb_url + '"';
      } else if (kind === 'pull' && mediaPull) {
        download = 'curl -sS -H "Authorization: Bearer <只读凭证>" -o 下载文件 "' + mediaPull.download_url + '"';
        if (mediaPull.thumb_url) download += '\ncurl -sS -H "Authorization: Bearer <只读凭证>" -o 视频封面.jpg "' + mediaPull.thumb_url + '"';
      }
      var activeTab = null;
      for (var ti = 0; ti < recvExampleTabs.length; ti++) if (recvExampleTabs[ti].key === typeKey) activeTab = recvExampleTabs[ti];
      return {
        note: note, json: JSON.stringify(payload, null, 2), download: download,
        typeName: msgType, label: activeTab ? activeTab.label : typeKey
      };
    }
    // 渲染第 7 步 / 示例弹窗中的类型浏览面板：左侧类型列表，右侧说明、JSON 与媒体下载示例。
    // 参数：kind 为 webhook 或 pull；selected 为当前选中的类型 key（省略时读取向导状态）。
    // 返回值：示例浏览面板 HTML 字符串。
    function recvExamplesHtml(kind, selected) {
      var state = kind === 'webhook' ? s.recv.webhook : s.recv.pull;
      var active = selected || state.example || 'text';
      var data = buildRecvExample(kind, active);
      var h = '<div class="int-examples" aria-label="不同消息类型接收示例">';
      h += '<div class="int-examples-head"><strong>不同消息类型会收到什么</strong><span>同一个' + (kind === 'webhook' ? '推送地址' : '拉取接口') + '，按 type 区分；点击左侧类型查看完整示例</span></div>';
      h += '<div class="int-example-browser"><div class="int-example-list" role="tablist" aria-orientation="vertical" aria-label="消息类型示例">' + recvExampleTabs.map(function (item) {
        return '<button type="button" role="tab" class="int-example-item' + (item.key === active ? ' is-active' : '') + '" aria-selected="' + (item.key === active ? 'true' : 'false') + '" data-int-example-tab="' + kind + '" data-example-type="' + item.key + '"><span>' + esc(item.label) + '</span><code>' + esc(item.key) + '</code></button>';
      }).join('') + '</div><div class="int-example-detail" role="tabpanel" aria-live="polite">';
      h += '<div class="int-example-detail-head"><div><span class="int-example-type-pill">type: ' + esc(data.typeName) + '</span><h3>' + esc(data.label) + '</h3></div><button type="button" class="btn btn-soft btn-sm" data-int-copy="' + esc(data.json) + '" data-idle-label="复制 JSON">复制 JSON</button></div>';
      h += '<p class="int-examples-note">' + esc(data.note) + '</p>';
      h += '<pre class="int-example-code" tabindex="0" aria-label="消息类型示例 JSON">' + esc(data.json) + '</pre>';
      if (data.download) h += '<div class="int-example-download"><div class="int-example-download-head"><strong>下载媒体示例</strong><span>' + (kind === 'webhook' ? '直接使用签名链接' : '记得携带只读凭证') + '</span></div><pre class="int-example-code int-example-curl" tabindex="0" aria-label="媒体下载命令示例">' + esc(data.download) + '</pre></div>';
      h += '<p class="int-examples-foot">' + esc(kind === 'webhook' ? '请求头带 x-wecom-notice-event: message.received；media.download_url 为带时效的签名链接，无需额外请求头。' : '请求头带 Authorization: Bearer <只读凭证>；media.download_url 与 media.thumb_url 也要带同一个 Token 才能下载。') + ' 媒体下载失败或已过期时 available=false。</p></div></div></div>';
      return h;
    }
    // 绑定第 7 步示例类型切换，切换后保持当前向导状态并刷新右侧详情。
    // 参数：kind 为 webhook 或 pull；target 为对应向导状态对象。
    // 返回值：无。
    function bindRecvExampleTabs(kind, target) {
      all('[data-int-example-tab="' + kind + '"]').forEach(function (btn) {
        btn.addEventListener('click', function () {
          target.example = btn.getAttribute('data-example-type') || 'text';
          render(false);
          var next = q('[data-int-example-tab="' + kind + '"][data-example-type="' + target.example + '"]');
          if (next) next.focus();
        });
      });
    }
    function renderWebhook() {
      var w = s.recv.webhook, bot = currentRecvBot();
      var h = pageHead('接收回复 · 推送到我的服务', '你填地址、保存密钥、启动服务，然后由平台真实测试，一次只做一步。');
      var webhookStep = w.step + 2;
      if (!w.loading && w.existing && w.existing.has_secret && !w.replace) {
        h += progress(RECV_WEBHOOK_LABELS, webhookStep);
        h += '<section class="card int-focus"><div class="int-eyebrow">这个应用已经配置过接收地址</div><h2 id="int-step-title" tabindex="-1">已有签名密钥，不会自动替换</h2><div class="int-result is-info"><p>接收地址：' + esc(w.existing.url || '尚未填写') + '。状态：' + (w.existing.enabled ? '实时转发已开启' : '实时转发未开启') + '。</p><p>签名密钥已存在，平台不会再次显示它。若要继续使用现有配置，不用重新生成。</p></div>';
        h += '<p class="int-desc">重新配置会替换接收地址，并生成一条新的签名密钥，旧程序将无法通过验签。请确认你正在修改的是需要测试的应用。</p>';
        h += '<div class="int-actions int-actions-wrap"><button type="button" class="btn btn-quiet" id="int-recv-back">返回选择方式</button><span class="int-spacer"></span><button type="button" class="btn btn-primary btn-lg" id="int-webhook-replace">重新配置此应用</button></div></section>';
        return h;
      }
      h += progress(RECV_WEBHOOK_LABELS, webhookStep);
      if (w.loading) { h += '<div class="int-empty" role="status"><span class="spinner" aria-hidden="true"></span><p>正在读取这个应用的接收配置…</p></div>'; return h; }
      if (w.loadError) { h += '<div class="int-result is-danger" role="alert"><strong>暂时无法读取接收配置</strong><p>' + esc(w.loadError) + '</p></div><div class="int-actions"><button type="button" class="btn btn-quiet" id="int-recv-back">返回</button><span class="int-spacer"></span><button type="button" class="btn btn-primary" id="int-webhook-reload">重新读取</button></div>'; return h; }
      if (!bot) { h += '<div class="int-result is-warn"><p>请先返回选择一个应用。</p></div><button type="button" class="btn btn-primary" id="int-recv-back">返回选择方式</button>'; return h; }
      if (w.step === 1) {
        var existingUrl = w.url || (w.existing ? (w.existing.url || '') : '');
        h += '<section class="card int-focus" aria-labelledby="int-step-title"><div class="int-eyebrow">第 3 步，共 7 步</div><h2 id="int-step-title" tabindex="-1">你的服务在哪里接收回复？</h2><p class="int-desc">填写第 1 步选中的配置' + esc(botConfigLabel(bot)) + '的回复要推送到的公网 HTTPS 地址，例如你的后端 <code>/wecom/notify</code> 接口。保存时先不启用，等测试通过再开。</p>';
        if (w.replace && w.existing && w.existing.has_secret) h += '<div class="int-result is-warn"><strong>重新配置会生成新的签名密钥</strong><p>原接收地址和密钥将被替换；旧程序立即无法通过验签。实时转发会先关闭，等测试通过后再启用。</p></div>';
        h += '<label class="field int-field" for="int-wh-url-input"><span>后端接收地址</span><input class="input" id="int-wh-url-input" type="url" inputmode="url" autocomplete="off" spellcheck="false" placeholder="https://你的服务器/wecom/notify" value="' + esc(existingUrl) + '" aria-describedby="int-wh-url-help"><small class="hint" id="int-wh-url-help">平台向这个地址发送 POST；推荐公网 HTTPS。测试期间不要填写别的生产服务地址。</small></label><div id="int-wh-url-status" role="status" aria-live="polite"></div>';
        h += '<div class="int-actions"><button type="button" class="btn btn-quiet" id="int-recv-back">返回选择方式</button><span class="int-spacer"></span><button type="button" class="btn btn-primary btn-lg" id="int-webhook-save">保存地址并生成签名密钥</button></div></section>';
      } else if (w.step === 2) {
        h += '<section class="card int-focus" aria-labelledby="int-step-title"><div class="int-eyebrow">第 4 步，共 7 步 · 已保存地址</div><h2 id="int-step-title" tabindex="-1">保存这条签名密钥</h2><p class="int-desc">已为第 1 步选中的配置' + esc(botConfigLabel(bot)) + '生成独立签名密钥。你的服务用它验证请求确实来自平台。</p><div class="int-result is-warn"><strong>只显示这一次</strong><p>离开或刷新后无法再次查看。下一步的验证代码已经替你填入这条密钥。</p></div>';
        h += '<div class="int-secret-label">签名密钥（Webhook secret）</div><div class="int-secret-row"><code class="int-secret" id="int-wh-secret" tabindex="0">' + esc(w.secret) + '</code><button type="button" class="btn btn-soft" data-int-copy="' + esc(w.secret) + '" data-idle-label="复制密钥">复制密钥</button></div>';
        h += '<label class="int-check"><input type="checkbox" id="int-wh-saved"' + (w.saved ? ' checked' : '') + '><span>我已保存好这条签名密钥</span></label>';
        h += '<div class="int-actions"><span class="int-spacer"></span><button type="button" class="btn btn-primary btn-lg" id="int-webhook-secret-next"' + (w.saved ? '' : ' disabled') + '>下一步：启动我的服务</button></div></section>';
      } else if (w.step === 3) {
        var code = verificationCode(w.secret || '');
        h += '<section class="card int-focus" aria-labelledby="int-step-title"><div class="int-eyebrow">第 5 步，共 7 步</div><h2 id="int-step-title" tabindex="-1">启动接收服务，再让平台发测试</h2><p class="int-desc">把下面代码保存为 <code>receive-test.js</code>，在公网服务器运行 <code>node receive-test.js</code>。它监听本机 3000 端口，验签成功返回 200，失败返回 401，并把通过验签的事件打到日志。请让 HTTPS 反向代理把 <code>' + esc(w.url) + '</code> 转到这个服务，再回来点测试。</p>';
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
        h += '<section class="card int-focus" aria-labelledby="int-step-title"><div class="int-eyebrow">第 6 步，共 7 步</div><h2 id="int-step-title" tabindex="-1">最后，用微信发一条真实回复</h2><p class="int-desc">实时转发已启用。请在手机微信里给你平时收到该应用通知的会话发一条测试消息，例如：接收测试。发完回来检查平台是否收到，以及是否推送到你的服务。</p><p class="int-muted int-small">配置名' + esc(botConfigLabel(bot)) + '只用于在本平台区分应用，手机微信里可能显示为企业的应用名。</p>';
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
          h += '<div class="int-actions int-actions-wrap"><button type="button" class="btn btn-soft" id="int-inbound-check"' + (w.checking ? ' disabled' : '') + '>' + (w.checking ? '正在检查…' : '再检查一次') + '</button><span class="int-spacer"></span>' + (delivered ? '<button type="button" class="btn btn-ghost" id="int-recv-confirm">跳过示例，直接完成</button><button type="button" class="btn btn-primary btn-lg" id="int-webhook-examples">下一步：查看消息类型示例</button>' : '') + '</div>';
        } else {
          if (w.checkError) h += '<div class="int-result is-danger" role="alert"><strong>检查没有完成</strong><p>' + esc(w.checkError) + '</p></div>';
          else if (w.checked) h += '<div class="int-result is-warn" role="status"><strong>平台还没有收到这条新回复</strong><ol class="int-checklist"><li>确认消息是从手机微信里你平时收到该应用通知的会话发出的，而不是发到了另一个企业应用的会话。</li><li>等几秒后重新检查；微信回调可能有短暂延迟。</li><li>若一直收不到，请管理员查看该应用的回调配置是否仍然有效。</li></ol></div>';
          h += '<div class="int-actions"><span class="int-spacer"></span><button type="button" class="btn btn-primary btn-lg" id="int-inbound-check"' + (w.baselineLoading || w.baseline == null || w.checking ? ' disabled' : '') + '>' + (w.checking ? '正在检查…' : (w.checked ? '我已发送，再检查一次' : '我已在微信发送，检查是否收到')) + '</button></div>';
        }
        h += '</section>';
      } else if (w.step === 5) {
        h += '<section class="card int-focus" aria-labelledby="int-step-title"><div class="int-eyebrow">第 7 步，共 7 步</div><h2 id="int-step-title" tabindex="-1">你的服务会收到哪些消息？</h2><p class="int-desc">接收已配通。下面列出同一个推送地址会收到的消息类型，示例与实际转发 JSON 一致；点击左侧类型查看媒体下载方式，可直接复制 JSON。</p>';
        h += recvExamplesHtml('webhook');
        h += '<div class="int-actions"><button type="button" class="btn btn-quiet" id="int-webhook-examples-back">上一步：返回测试结果</button><span class="int-spacer"></span><button type="button" class="btn btn-primary btn-lg" id="int-recv-confirm">完成配置</button></div></section>';
      }
      return h;
    }
    function bindWebhook() {
      var w = s.recv.webhook;
      var back = q('#int-recv-back'); if (back) back.addEventListener('click', function () { s.recv = newRecv(s.recv.botId); s.recv.hubStep = 2; s.screen = 'receive-home'; render(true); });
      var reload = q('#int-webhook-reload'); if (reload) reload.addEventListener('click', function () { initWebhook(false); });
      var replace = q('#int-webhook-replace'); if (replace) replace.addEventListener('click', function () { w.replace = true; w.url = (w.existing && w.existing.url) || ''; render(true); });
      var cf = q('#int-recv-confirm');
      if (cf) cf.addEventListener('click', function () { s.recv.completed = { method: 'webhook', botId: s.recv.botId }; s.screen = 'recv-done'; render(true); });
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
        var check = q('#int-inbound-check'); if (check) check.addEventListener('click', checkInbound); var retryPrep = q('#int-inbound-retry'); if (retryPrep) retryPrep.addEventListener('click', prepareInbound);
        var examplesNext = q('#int-webhook-examples'); if (examplesNext) examplesNext.addEventListener('click', function () { w.step = 5; render(true); });
      } else if (w.step === 5) {
        var examplesBack = q('#int-webhook-examples-back'); if (examplesBack) examplesBack.addEventListener('click', function () { w.step = 4; render(true); });
        bindRecvExampleTabs('webhook', w);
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
      var back = q('#int-pull-back'); if (back) back.addEventListener('click', function () { s.recv = newRecv(s.recv.botId); s.recv.hubStep = 2; s.screen = 'receive-home'; render(true); });
      var name = q('#int-pull-name'); if (name) name.addEventListener('input', function () { p.name = name.value; });
      var days = q('#int-pull-days'); if (days) days.addEventListener('change', function () { p.days = Number(days.value) || 90; });
      var create = q('#int-pull-create'); if (create) create.addEventListener('click', async function () {
        var v = C.validateKeyName(p.name), st = q('#int-pull-status'); if (!v.ok) { if (st) st.innerHTML = '<div class="int-result is-danger" role="alert"><p>' + esc(v.message) + '</p></div>'; if (name) name.focus(); return; }
        var restore = setBusy(create, '正在创建…');
        try {
          var data = await ctx.api('/api/admin/tokens', { method: 'POST', body: { name: v.value, bot_id: Number(s.recv.botId), expires_in_days: Number(p.days) || 90 } });
          if (!alive) return; p.secret = data.token; p.tokenId = data.item && data.item.id; p.name = (data.item && data.item.name) || v.value; p.saved = false; p.testReady = false; p.result = null; p.showExamples = false; render(true);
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
      var examplesNext = q('#int-pull-examples'); if (examplesNext) examplesNext.addEventListener('click', function () { p.showExamples = true; render(true); });
      var examplesBack = q('#int-pull-examples-back'); if (examplesBack) examplesBack.addEventListener('click', function () { p.showExamples = false; render(true); });
      if (p.showExamples) bindRecvExampleTabs('pull', p);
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
      var pullStep = (p.showExamples && p.testReady) ? 7 : (!p.secret ? 3 : (!p.saved ? 4 : (!p.testReady ? 5 : 6)));
      var h = pageHead('接收回复 · 程序来拉取', '没有公网服务器也能收：先建只读凭证，再用微信真实回复验证它确实能读到。');
      h += progress(RECV_PULL_LABELS, pullStep);
      h += '<section class="card int-focus" aria-labelledby="int-step-title">';
      if (!bot) { h += '<h2 id="int-step-title" tabindex="-1">请先选择应用</h2><div class="int-actions"><button type="button" class="btn btn-primary" id="int-pull-back">返回</button></div>'; return h + '</section>'; }
      if (p.showExamples && p.testReady) {
        h += '<div class="int-eyebrow">第 7 步，共 7 步</div><h2 id="int-step-title" tabindex="-1">你的程序会读到哪些消息？</h2><p class="int-desc">拉取已经验证通过。下面列出 GET /api/v1/messages 返回的不同消息类型，示例与实际返回结构一致；点击左侧类型查看媒体下载方式，可直接复制 JSON。</p>';
        h += recvExamplesHtml('pull');
        h += '<div class="int-actions"><button type="button" class="btn btn-quiet" id="int-pull-examples-back">上一步：返回测试结果</button><span class="int-spacer"></span><button type="button" class="btn btn-primary btn-lg" id="int-recv-confirm">完成配置</button></div>';
      } else if (!p.secret) {
        h += '<div class="int-eyebrow">第 3 步，共 7 步</div><h2 id="int-step-title" tabindex="-1">创建一条只读凭证</h2><p class="int-desc">它只能读取第 1 步选中的配置' + esc(botConfigLabel(bot)) + '收到的消息。你的程序带它分页拉取，不占用公网地址，也不能发送微信通知。</p>';
        h += '<label class="field int-field" for="int-pull-name"><span>给使用这条凭证的程序起个名字</span><input class="input" id="int-pull-name" type="text" maxlength="40" autocomplete="off" spellcheck="false" value="' + esc(p.name) + '"></label>';
        h += '<label class="field int-field" for="int-pull-days"><span>有效期限</span><select class="input" id="int-pull-days"><option value="30"' + (Number(p.days) === 30 ? ' selected' : '') + '>30 天</option><option value="90"' + (Number(p.days) === 90 ? ' selected' : '') + '>90 天（推荐）</option><option value="180"' + (Number(p.days) === 180 ? ' selected' : '') + '>180 天</option><option value="365"' + (Number(p.days) === 365 ? ' selected' : '') + '>365 天</option></select><small class="hint">到期后凭证失效，需要重新创建。平台只保存凭证摘要。</small></label><div id="int-pull-status" role="status" aria-live="polite"></div>';
        h += '<div class="int-actions"><button type="button" class="btn btn-quiet" id="int-pull-back">返回选择方式</button><span class="int-spacer"></span><button type="button" class="btn btn-primary btn-lg" id="int-pull-create">创建读取凭证</button></div>';
      } else if (!p.testReady) {
        if (!p.saved) {
          h += '<div class="int-eyebrow">第 4 步，共 7 步 · 已创建读取凭证</div><h2 id="int-step-title" tabindex="-1">保存这条读取凭证</h2><p class="int-desc">它和通知密钥、签名密钥不是同一个东西；这条只用于拉取第 1 步选中的配置' + esc(botConfigLabel(bot)) + '收到的消息。</p><div class="int-result is-warn"><strong>只显示这一次</strong><p>离开或刷新后无法再次查看。请现在复制保存到你的拉取程序里。</p></div>';
          h += '<div class="int-secret-label">读取凭证（只读 Token）</div><div class="int-secret-row"><code class="int-secret" id="int-pull-secret" tabindex="0">' + esc(p.secret) + '</code><button type="button" class="btn btn-soft" data-int-copy="' + esc(p.secret) + '" data-idle-label="复制凭证">复制凭证</button></div>';
          h += '<label class="int-check"><input type="checkbox" id="int-pull-saved"' + (p.saved ? ' checked' : '') + '><span>我已保存好这条读取凭证</span></label>';
          if (p.error) h += '<div class="int-result is-danger" role="alert"><p>' + esc(p.error) + '</p></div>';
          h += '<div class="int-actions"><span class="int-spacer"></span><button type="button" class="btn btn-primary btn-lg" id="int-pull-next"' + (p.saved && !p.loading ? '' : ' disabled') + '>' + (p.loading ? '正在准备检查…' : '下一步：用微信发一条真实回复') + '</button></div>';
        } else {
          h += '<div class="int-eyebrow">第 5 步，共 7 步 · 凭证已保存</div><h2 id="int-step-title" tabindex="-1">准备用真实微信回复测试</h2><p class="int-desc">下一步会先记录当前消息位置，再由你在手机微信里给平时收到该应用通知的会话发一条新消息。随后平台用这条只读凭证调用读取接口，确认能拉到你的新消息。</p>';
          if (p.loading) h += '<div class="int-inline-status" role="status"><span class="spinner" aria-hidden="true"></span>正在准备检查…</div>';
          if (p.error) h += '<div class="int-result is-danger" role="alert"><p>' + esc(p.error) + '</p></div>';
          h += '<div class="int-actions"><span class="int-spacer"></span><button type="button" class="btn btn-primary btn-lg" id="int-pull-next"' + (p.loading ? ' disabled' : '') + '>' + (p.loading ? '正在准备检查…' : (p.error ? '重试准备检查' : '准备检查，去微信发消息')) + '</button></div>';
        }
      } else {
        h += '<div class="int-eyebrow">第 6 步，共 7 步</div><h2 id="int-step-title" tabindex="-1">用微信发一条真实回复</h2><p class="int-desc">请在手机微信里给你平时收到该应用通知的那个会话发送一条测试消息，例如：接收测试。发完回来点检查，平台会用你刚保存的只读凭证读取新消息。</p><p class="int-muted int-small">配置名' + esc(botConfigLabel(bot)) + '只用于在本平台区分应用，手机微信里可能显示为企业的应用名。</p>';
        var res = p.result;
        if (p.error) h += '<div class="int-result is-danger" role="alert"><p>' + esc(p.error) + '</p></div>';
        if (res) {
          if (res.verified) {
            h += '<div class="int-result is-success" role="status"><strong>读取凭证已验证：已通过 API 拉到你的微信测试消息</strong><p>消息编号 #' + esc(res.message.id) + ' · ' + esc(ctx.fmtTime(res.message.created_at)) + '<br>内容：' + esc(String(res.message.content || '').slice(0, 120)) + '</p></div>';
            h += '<p class="int-desc">在程序中使用这条凭证即可。下面是刚验证成功的拉取命令，已带上本次的只读凭证：</p><pre class="int-config-code" tabindex="0">' + esc(pullCurl(p)) + '</pre><div class="int-actions int-actions-wrap"><button type="button" class="btn btn-ghost" id="int-pull-check">再拉取一次</button><span class="int-spacer"></span><button type="button" class="btn btn-soft" data-int-copy="' + esc(pullCurl(p)) + '" data-idle-label="复制拉取命令">复制拉取命令</button><button type="button" class="btn btn-ghost" id="int-recv-confirm">跳过示例，直接完成</button><button type="button" class="btn btn-primary btn-lg" id="int-pull-examples">下一步：查看消息类型示例</button></div>';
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
      var actions = '<button type="button" class="btn btn-primary btn-sm" id="int-recv-go-overview">返回概览</button>' +
        '<button type="button" class="btn btn-ghost btn-sm" id="int-recv-again">再配置一种接收方式</button>';
      var h = pageHead('接收回复已配通', '平台和微信两端都已经过真实验证。', actions);
      h += '<section class="card int-done int-done-wide">' +
        '<div class="int-done-hero"><div class="int-done-mark" aria-hidden="true">✓</div><div><div class="int-done-eyebrow">配置完成</div><h2 id="int-done-title" tabindex="-1">接收回复已经配置完成</h2><p class="int-lead">配置' + esc(botConfigLabel(b)) + '的回复接收已验证。</p></div></div>' +
        '<div class="int-done-panel"><div class="int-done-panel-head"><span>平台自测</span><span class="badge ok">全部通过</span></div><ul class="int-done-list">';
      if (c.method === 'webhook') h += '<li><span>签名与平台测试</span><strong>你的服务已收到并返回成功</strong></li><li><span>微信真实回复</span><strong>平台已收到，并成功推送到你的地址</strong></li>';
      else h += '<li><span>只读凭证权限</span><strong>仅能读取当前应用收到的回复</strong></li><li><span>微信真实回复</span><strong>已用这条凭证通过 API 拉到</strong></li>';
      h += '</ul></div><div class="int-done-foot"><p class="int-done-note">' + ctx.icon('shield', 15) + '<span>回复接收已生效。后续可随时在「已有配置管理」中查看状态或撤销专用凭证。</span></p></div></section>';
      return h;
    }
    function bindRecvDone() {
      var a = q('#int-recv-again'); if (a) a.addEventListener('click', function () { var id = s.recv.botId; s.recv = newRecv(id); s.recv.hubStep = id ? 2 : 1; s.screen = 'receive-home'; render(true); });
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
      h += '<button type="button" class="btn btn-soft btn-sm" id="int-manage-webhook">' + (mgr.webhook && mgr.webhook.has_secret ? '重新配置接收地址' : '配置接收地址') + '</button></div>' +
        '<div class="int-manage-section"><h3>消息类型示例</h3><p class="int-muted int-small">查看推送地址或拉取接口会收到的文本、图片、语音、视频、文件、位置、链接与事件示例。</p>' +
        '<button type="button" class="btn btn-soft btn-sm" id="int-manage-examples">查看消息类型示例</button></div></div>';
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
      var ex = el.querySelector('#int-manage-examples'); if (ex) ex.addEventListener('click', openRecvExamplesModal);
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
    // 打开“消息类型示例”弹窗，可在 Webhook 推送与 API 拉取两种返回结构间切换并查看各消息类型。
    // 参数：无。
    // 返回值：无。
    function openRecvExamplesModal() {
      var chosen = { kind: 'webhook', example: 'text' };
      ctx.openModal({ title: '消息类型示例', wide: true, bodyHtml: '<div id="int-examples-modal" class="int-examples-modal"></div>' });
      function draw() {
        var el = doc.getElementById('int-examples-modal');
        if (!el) return;
        var h = '<div class="int-examples-source" role="tablist" aria-label="示例来源">' +
          '<button type="button" role="tab" class="int-example-tab' + (chosen.kind === 'webhook' ? ' is-active' : '') + '" aria-selected="' + (chosen.kind === 'webhook' ? 'true' : 'false') + '" data-ex-kind="webhook">Webhook 推送事件</button>' +
          '<button type="button" role="tab" class="int-example-tab' + (chosen.kind === 'pull' ? ' is-active' : '') + '" aria-selected="' + (chosen.kind === 'pull' ? 'true' : 'false') + '" data-ex-kind="pull">API 拉取响应</button></div>' +
          recvExamplesHtml(chosen.kind, chosen.example);
        el.innerHTML = h;
        Array.prototype.slice.call(el.querySelectorAll('[data-ex-kind]')).forEach(function (btn) {
          btn.addEventListener('click', function () { chosen.kind = btn.getAttribute('data-ex-kind') || 'webhook'; draw(); var again = doc.querySelector('#int-examples-modal [data-ex-kind="' + chosen.kind + '"]'); if (again) again.focus(); });
        });
        Array.prototype.slice.call(el.querySelectorAll('[data-int-example-tab]')).forEach(function (btn) {
          btn.addEventListener('click', function () { chosen.example = btn.getAttribute('data-example-type') || 'text'; draw(); var again = doc.querySelector('#int-examples-modal [data-int-example-tab="' + chosen.kind + '"][data-example-type="' + chosen.example + '"]'); if (again) again.focus(); });
        });
        bindCopy(el);
      }
      draw();
    }

    render(false);
    boot();
  }

  root.WCIntegrations = { mount: mount };
})();
