/* 消息中转站管理后台前端逻辑（原生 JS，由 scripts/build_frontend.py 统一打包并生成内容哈希）。 */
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
    auditFilter: { q: '', actor: '', action: '', from: '', to: '', page: 1, size: 20 },
    settingsTab: 'appearance',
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
    chevronDown: '<path d="m6 9 6 6 6-6"/>',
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
    install: '<path d="M12 3v12"/><path d="M7.5 10.5 12 15l4.5-4.5"/><path d="M5 20h14"/>',
    hash: '<path d="M9 3 7 21M17 3l-2 18M4 9h16M3 15h16"/>',
    tag: '<path d="M3 12.5V4h8.5L21 13.5 13.5 21z"/><circle cx="7.5" cy="8" r="1.2" fill="currentColor" stroke="none"/>',
    globe: '<circle cx="12" cy="12" r="9"/><path d="M3 12h18M12 3c2.7 2.5 4 5.5 4 9s-1.3 6.5-4 9c-2.7-2.5-4-5.5-4-9s1.3-6.5 4-9z"/>',
    monitor: '<rect x="3" y="4" width="18" height="12" rx="2.5"/><path d="M8 20h8M12 16v4"/>',
    activity: '<path d="M3 12h4l2.2-6 4.2 12 2.4-6h5.2"/>',
    image: '<rect x="3" y="4" width="18" height="16" rx="2.5"/><circle cx="8.5" cy="9.5" r="1.5"/><path d="m21 15-5-5L5 20"/>',
    link: '<path d="M10 13a5 5 0 0 0 7.1 0l2-2a5 5 0 0 0-7.1-7.1l-1 1"/><path d="M14 11a5 5 0 0 0-7.1 0l-2 2A5 5 0 0 0 12 20.1l1-1"/>',
    text: '<path d="M5 6h14M5 11h14M5 16h9"/>',
    markdown: '<path d="M8 8 4 12l4 4M16 8l4 4-4 4M13.5 5l-3 14"/>',
    bot: '<rect x="4" y="7" width="16" height="13" rx="3"/><path d="M12 3v4M8.5 12.5v.3M15.5 12.5v.3M9 16.5h6"/>',
    code: '<path d="m8 6-5 6 5 6M16 6l5 6-5 6M14 4l-4 16"/>',
    github: '<path fill="currentColor" stroke="none" d="M12 .8A11.2 11.2 0 0 0 8.46 22.6c.56.1.77-.24.77-.54v-2.1c-3.12.68-3.78-1.32-3.78-1.32-.51-1.3-1.25-1.65-1.25-1.65-1.02-.7.08-.69.08-.69 1.13.08 1.72 1.16 1.72 1.16 1 .1 1.54-.72 1.54-.72.97-1.65 2.55-1.18 3.17-.9.1-.7.39-1.18.71-1.45-2.49-.28-5.1-1.24-5.1-5.54 0-1.22.44-2.22 1.16-3-.12-.28-.5-1.42.11-2.96 0 0 .94-.3 3.08 1.15a10.7 10.7 0 0 1 5.6 0c2.14-1.45 3.08-1.15 3.08-1.15.61 1.54.23 2.68.11 2.96.72.78 1.16 1.78 1.16 3 0 4.31-2.62 5.26-5.11 5.54.4.35.76 1.03.76 2.08v3.08c0 .3.2.65.78.54A11.2 11.2 0 0 0 12 .8z"/>'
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

  /* ---------------- 账号快捷操作（左下角用户菜单） ---------------- */

  // 同步左下角账号菜单里的两步验证状态文字与徽标。
  // 参数：enabled 为是否已开启两步验证。
  // 返回值：无。
  function updateUserMenuTotpState(enabled) {
    if (state.user) state.user.totp_enabled = !!enabled;
    var item = document.getElementById('user-menu-totp');
    if (!item) return;
    var badgeEl = item.querySelector('.badge');
    if (badgeEl) {
      badgeEl.className = 'badge' + (enabled ? ' ok' : '');
      badgeEl.textContent = enabled ? '已开启' : '未开启';
    }
  }

  // 生成带显示/隐藏切换按钮的密码输入框 HTML。
  // 参数：id 为输入框与切换按钮关联 ID；label 为标签；placeholder 为占位提示；autocomplete 为浏览器自动填充类型。
  // 返回值：字段 HTML 字符串。
  function passwordFieldHtml(id, label, placeholder, autocomplete) {
    return '<div class="field"><label for="' + id + '">' + esc(label) + '</label>' +
      '<div class="input-wrap"><input class="input" id="' + id + '" type="password" autocomplete="' + esc(autocomplete || 'current-password') + '" placeholder="' + esc(placeholder || '') + '">' +
      '<button class="input-toggle" type="button" data-toggle-for="' + id + '" aria-label="显示密码">' + icon('eye', 17) + '</button></div></div>';
  }

  // 打开当前登录账号的修改密码弹窗。
  // 参数：无。
  // 返回值：无（通过弹窗与 toast 反馈结果）。
  function openAccountPasswordModal() {
    var username = state.user ? state.user.username : '';
    var backdrop = openModal({
      title: '修改密码',
      bodyHtml:
        '<form id="account-pass-form" novalidate>' +
        '<p class="modal-lead">为 <strong>' + esc(username) + '</strong> 设置一个新的登录密码；保存后该账号在其他设备上的登录会话会全部下线。</p>' +
        passwordFieldHtml('account-pass-cur', '当前密码', '请输入当前密码', 'current-password') +
        passwordFieldHtml('account-pass-new', '新密码', '至少 10 位，包含两类字符', 'new-password') +
        passwordFieldHtml('account-pass-new2', '确认新密码', '请再次输入新密码', 'new-password') +
        '<div class="form-error" id="account-pass-msg" role="alert"><span id="account-pass-msg-text"></span></div>' +
        '</form>',
      footerHtml: '<button class="btn btn-ghost" type="button" data-modal-close>取消</button>' +
        '<button class="btn btn-primary" type="button" id="account-pass-submit">修改密码</button>'
    });
    var form = backdrop.querySelector('#account-pass-form');
    var msgBox = backdrop.querySelector('#account-pass-msg');
    var msgText = backdrop.querySelector('#account-pass-msg-text');
    var submitBtn = backdrop.querySelector('#account-pass-submit');
    var busy = false;
    function showError(message) {
      msgText.textContent = message || '';
      msgBox.classList.add('show');
    }
    async function submit() {
      if (busy) return;
      msgBox.classList.remove('show');
      var cur = backdrop.querySelector('#account-pass-cur').value;
      var n1 = backdrop.querySelector('#account-pass-new').value;
      var n2 = backdrop.querySelector('#account-pass-new2').value;
      if (!cur) { showError('请输入当前密码'); return; }
      if (!n1) { showError('请输入新密码'); return; }
      if (n1.length < 10) { showError('新密码至少需要 10 位'); return; }
      if (n1 !== n2) { showError('两次输入的新密码不一致'); return; }
      busy = true;
      var oldLabel = submitBtn.textContent;
      submitBtn.disabled = true;
      submitBtn.textContent = '正在保存…';
      try {
        await api('/api/admin/change-password', { method: 'POST', body: { current_password: cur, new_password: n1 } });
        closeModal();
        toast('密码已修改，其他设备已下线', 'ok');
      } catch (e) {
        showError((e && e.message) || '修改密码失败，请稍后重试');
        busy = false;
        submitBtn.disabled = false;
        submitBtn.textContent = oldLabel;
      }
    }
    submitBtn.addEventListener('click', submit);
    if (form) form.addEventListener('submit', function (e) { e.preventDefault(); submit(); });
  }

  // 打开当前登录账号的两步验证管理弹窗（开启、关闭、重新生成恢复码）。
  // 参数：无。
  // 返回值：Promise<void>，内部通过弹窗和 toast 反馈结果。
  async function openAccountTotpModal() {
    // 先拉取最新会话，避免其他设备已开启/关闭后菜单状态过期。
    try {
      var session = await api('/api/admin/session');
      if (session && session.user) state.user = Object.assign({}, state.user, session.user);
    } catch (e) { /* 网络失败时继续使用当前缓存状态 */ }
    var enabled = !!(state.user && state.user.totp_enabled);
    updateUserMenuTotpState(enabled);
    var totp = {
      mode: enabled ? 'enabled' : 'disabled',
      setup: null,
      recoveryCodes: [],
      pending: null,
      busy: false
    };
    var backdrop = openModal({
      title: '两步验证',
      wide: true,
      bodyHtml: '<div id="account-totp-body"></div>',
      footerHtml: '<span hidden></span>'
    });
    var bodyEl = backdrop.querySelector('#account-totp-body');
    var actionsEl = backdrop.querySelector('.modal-actions');

    // 在弹窗内显示两步验证错误信息。
    // 参数：message 为错误文本；空字符串表示隐藏。
    // 返回值：无。
    function setTotpError(message) {
      var box = bodyEl.querySelector('#account-totp-msg');
      var text = bodyEl.querySelector('#account-totp-msg-text');
      if (!box || !text) return;
      text.textContent = message || '';
      if (message) box.classList.add('show'); else box.classList.remove('show');
    }

    // 设置操作按钮的忙碌状态。
    // 参数：busy 为是否忙碌；label 为忙碌时主按钮显示文本。
    // 返回值：无。
    function setTotpBusy(busy, label) {
      totp.busy = !!busy;
      actionsEl.querySelectorAll('button').forEach(function (btn) {
        btn.disabled = !!busy;
        if (busy && btn.classList.contains('btn-primary') && label) {
          if (!btn.getAttribute('data-idle-label')) btn.setAttribute('data-idle-label', btn.textContent);
          btn.textContent = label;
        } else if (!busy && btn.classList.contains('btn-primary') && btn.getAttribute('data-idle-label')) {
          btn.textContent = btn.getAttribute('data-idle-label');
          btn.removeAttribute('data-idle-label');
        }
      });
    }

    // 调用开启接口并进入二维码确认界面。
    // 参数：无。
    // 返回值：Promise<void>。
    async function startTotpSetup() {
      if (totp.busy) return;
      setTotpError('');
      setTotpBusy(true, '正在生成…');
      try {
        var res = await api('/api/admin/totp/setup', { method: 'POST', body: {} });
        if (!aliveModal()) return;
        totp.setup = res || {};
        totp.mode = 'setup';
        totp.busy = false;
        renderTotp();
        setTimeout(function () { var input = bodyEl.querySelector('#account-totp-code'); if (input) input.focus(); }, 30);
      } catch (e) {
        if (!aliveModal()) return;
        setTotpBusy(false);
        setTotpError((e && e.message) || '生成两步验证配置失败，请稍后重试');
      }
    }

    // 判断当前弹窗是否仍在页面中，避免异步返回后操作已关闭的弹窗。
    // 参数：无。
    // 返回值：布尔值。
    function aliveModal() {
      return !!(state.modal && state.modal.el === backdrop);
    }

    // 提交动态码完成两步验证开启，并展示一次性恢复码。
    // 参数：无。
    // 返回值：Promise<void>。
    async function enableTotp() {
      if (totp.busy) return;
      var input = bodyEl.querySelector('#account-totp-code');
      var code = input ? input.value.trim() : '';
      if (!/^\d{6}$/.test(code)) { setTotpError('请输入身份验证器显示的 6 位数字动态码'); if (input) input.focus(); return; }
      setTotpError('');
      setTotpBusy(true, '正在验证…');
      try {
        var res = await api('/api/admin/totp/enable', { method: 'POST', body: { code: code } });
        if (!aliveModal()) return;
        totp.recoveryCodes = (res && res.recovery_codes) || [];
        totp.mode = 'recovery';
        totp.busy = false;
        updateUserMenuTotpState(true);
        renderTotp();
        toast('两步验证已开启，请保存恢复码', 'ok');
      } catch (e) {
        if (!aliveModal()) return;
        setTotpBusy(false);
        setTotpError((e && e.message) || '开启失败，请检查动态码后重试');
      }
    }

    // 校验已开启状态下的密码与第二因素。
    // 参数：无。
    // 返回值：包含 password 与 code 的对象；校验失败返回 null 并展示错误。
    function readEnabledCredentials() {
      var passEl = bodyEl.querySelector('#account-totp-pass');
      var codeEl = bodyEl.querySelector('#account-totp-second');
      var pass = passEl ? passEl.value : '';
      var code = codeEl ? codeEl.value.trim() : '';
      if (!pass || !code) { setTotpError('请填写当前密码和动态验证码 / 恢复码'); return null; }
      return { password: pass, code: code };
    }

    // 在弹窗内显示关闭或重新生成恢复码的二次确认区。
    // 参数：action 为 'disable' 或 'regen'；creds 为密码与验证码。
    // 返回值：无。
    function showTotpConfirm(action, creds) {
      var box = bodyEl.querySelector('#account-totp-confirm');
      if (!box) return;
      totp.pending = { action: action, password: creds.password, code: creds.code };
      var isDisable = action === 'disable';
      box.innerHTML = '<div class="int-result ' + (isDisable ? 'is-danger' : 'is-warn') + '"><strong>' + (isDisable ? '确认关闭两步验证？' : '确认重新生成恢复码？') + '</strong>' +
        '<p>' + (isDisable ? '关闭后登录将不再要求动态验证码，当前恢复码也会全部失效。' : '旧的 10 个恢复码会全部失效，并生成新的 10 个一次性恢复码。') + '</p>' +
        '<div class="int-actions"><button type="button" class="btn btn-quiet" id="account-totp-confirm-cancel">先不操作</button><span class="int-spacer"></span>' +
        '<button type="button" class="btn ' + (isDisable ? 'btn-danger' : 'btn-primary') + '" id="account-totp-confirm-ok">' + (isDisable ? '确认关闭' : '确认重新生成') + '</button></div></div>';
      var cancelBtn = box.querySelector('#account-totp-confirm-cancel');
      if (cancelBtn) cancelBtn.addEventListener('click', function () { totp.pending = null; box.innerHTML = ''; });
      var okBtn = box.querySelector('#account-totp-confirm-ok');
      if (okBtn) okBtn.addEventListener('click', function () {
        var pending = totp.pending;
        if (!pending || totp.busy) return;
        box.innerHTML = '';
        totp.pending = null;
        if (pending.action === 'disable') disableTotp(pending.password, pending.code);
        else regenerateRecoveryCodes(pending.password, pending.code);
      });
    }

    // 关闭两步验证并同步左下角菜单状态。
    // 参数：password 为当前密码；code 为动态码或恢复码。
    // 返回值：Promise<void>。
    async function disableTotp(password, code) {
      setTotpError('');
      setTotpBusy(true, '正在关闭…');
      try {
        await api('/api/admin/totp/disable', { method: 'POST', body: { password: password, code: code } });
        if (!aliveModal()) return;
        updateUserMenuTotpState(false);
        closeModal();
        toast('两步验证已关闭', 'ok');
      } catch (e) {
        if (!aliveModal()) return;
        setTotpBusy(false);
        setTotpError((e && e.message) || '关闭失败，请检查密码和验证码');
      }
    }

    // 重新生成一次性恢复码并展示新恢复码。
    // 参数：password 为当前密码；code 为动态码或恢复码。
    // 返回值：Promise<void>。
    async function regenerateRecoveryCodes(password, code) {
      setTotpError('');
      setTotpBusy(true, '正在生成…');
      try {
        var res = await api('/api/admin/totp/recovery-codes/regenerate', { method: 'POST', body: { password: password, code: code } });
        if (!aliveModal()) return;
        totp.recoveryCodes = (res && res.recovery_codes) || [];
        totp.mode = 'recovery';
        totp.busy = false;
        renderTotp();
        toast('恢复码已重新生成，请保存', 'ok');
      } catch (e) {
        if (!aliveModal()) return;
        setTotpBusy(false);
        setTotpError((e && e.message) || '重新生成失败，请检查密码和验证码');
      }
    }

    // 根据当前状态渲染两步验证弹窗内容与底部操作按钮。
    // 参数：无。
    // 返回值：无。
    function renderTotp() {
      var html = '';
      if (totp.mode === 'disabled') {
        html = '<div class="account-security-head"><strong>两步验证</strong><span class="badge">未开启</span></div>' +
          '<p class="modal-lead">开启后，登录时除账号密码外还需输入身份验证器（Google Authenticator、Microsoft Authenticator 等）生成的 6 位动态码，并提供 10 个一次性恢复码。</p>' +
          '<div class="int-result is-info"><strong>建议开启</strong><p>开启后即使密码泄露，没有你的身份验证器也无法登录。</p></div>' +
          '<div class="form-error" id="account-totp-msg" role="alert"><span id="account-totp-msg-text"></span></div>';
        bodyEl.innerHTML = html;
        actionsEl.innerHTML = '<button class="btn btn-ghost" type="button" data-modal-close>取消</button>' +
          '<button class="btn btn-primary" type="button" id="account-totp-setup-btn">' + icon('shield', 15) + '开启两步验证</button>';
        var setupBtn = actionsEl.querySelector('#account-totp-setup-btn');
        if (setupBtn) setupBtn.addEventListener('click', startTotpSetup);
        return;
      }
      if (totp.mode === 'setup') {
        var s = totp.setup || {};
        html = '<div class="account-security-head"><strong>开启两步验证</strong><span class="badge accent">待验证</span></div>' +
          '<p class="modal-lead">请用手机身份验证器扫描二维码，或手动输入密钥添加账号；然后输入验证器显示的 6 位动态码完成开启。密钥 10 分钟内有效。</p>' +
          '<div class="totp-setup-grid">' +
          (s.qr_svg ? '<div class="totp-qr" role="group" aria-label="两步验证二维码">' + s.qr_svg + '</div>' : '<div class="totp-qr totp-qr-empty">二维码生成失败，请使用右侧密钥手动添加</div>') +
          '<div class="totp-setup-detail">' +
          '<div class="secret-box"><div class="secret-label"><span>两步验证密钥（仅本次设置显示）</span><button class="btn btn-ghost btn-sm" type="button" data-copy="' + esc(s.secret || '') + '">' + icon('copy', 13) + '复制密钥</button></div><div class="secret-value">' + esc(s.secret || '') + '</div></div>' +
          '<div class="copy-row mt-8"><input class="input mono" readonly value="' + esc(s.otpauth_url || '') + '" aria-label="otpauth 链接"><button class="btn btn-ghost btn-sm" type="button" data-copy="' + esc(s.otpauth_url || '') + '">复制 otpauth 链接</button></div>' +
          '<div class="field mt-12"><label for="account-totp-code">输入身份验证器当前 6 位动态码</label><input class="input" id="account-totp-code" inputmode="numeric" autocomplete="one-time-code" maxlength="6" placeholder="6 位数字"></div>' +
          '</div></div>' +
          '<div class="form-error" id="account-totp-msg" role="alert"><span id="account-totp-msg-text"></span></div>';
        bodyEl.innerHTML = html;
        actionsEl.innerHTML = '<button class="btn btn-ghost" type="button" id="account-totp-back">返回</button>' +
          '<button class="btn btn-primary" type="button" id="account-totp-enable-btn">确认开启两步验证</button>';
        var backBtn = actionsEl.querySelector('#account-totp-back');
        if (backBtn) backBtn.addEventListener('click', function () { totp.mode = 'disabled'; totp.setup = null; renderTotp(); });
        var enableBtn = actionsEl.querySelector('#account-totp-enable-btn');
        if (enableBtn) enableBtn.addEventListener('click', enableTotp);
        var codeInput = bodyEl.querySelector('#account-totp-code');
        if (codeInput) codeInput.addEventListener('keydown', function (e) { if (e.key === 'Enter') { e.preventDefault(); enableTotp(); } });
        return;
      }
      if (totp.mode === 'recovery') {
        var codes = totp.recoveryCodes || [];
        html = '<div class="account-security-head"><strong>两步验证已开启</strong><span class="badge ok">已开启</span></div>' +
          '<div class="int-result is-warn"><strong>请立即保存这 10 个一次性恢复码</strong><p>每个恢复码只能使用一次；关闭弹窗后无法再次查看。丢失身份验证器时可使用恢复码登录。</p></div>' +
          '<div class="secret-box"><div class="secret-label"><span>一次性恢复码</span><button class="btn btn-ghost btn-sm" type="button" data-copy="' + esc(codes.join('\n')) + '">' + icon('copy', 13) + '复制全部</button></div><div class="secret-value">' + esc(codes.join('    ')) + '</div></div>';
        bodyEl.innerHTML = html;
        actionsEl.innerHTML = '<button class="btn btn-primary" type="button" data-modal-close>我已保存，关闭</button>';
        return;
      }
      var enabledAt = state.user && state.user.totp_enabled_at ? fmtTime(state.user.totp_enabled_at) : '';
      html = '<div class="account-security-head"><strong>两步验证</strong><span class="badge ok">已开启</span></div>' +
        '<p class="modal-lead">' + (enabledAt ? '开启时间：' + esc(enabledAt) + '。' : '') + '登录时除账号密码外还需输入身份验证器动态码。如需更换验证器，请先关闭后重新开启。</p>' +
        '<div class="form-grid"><div class="field"><label for="account-totp-pass">当前密码</label><div class="input-wrap"><input class="input" id="account-totp-pass" type="password" autocomplete="current-password"><button class="input-toggle" type="button" data-toggle-for="account-totp-pass" aria-label="显示密码">' + icon('eye', 17) + '</button></div></div>' +
        '<div class="field"><label for="account-totp-second">动态验证码 / 恢复码</label><input class="input" id="account-totp-second" inputmode="numeric" autocomplete="one-time-code" placeholder="6 位动态码或一次性恢复码"></div></div>' +
        '<div class="int-result is-info"><p>重新生成恢复码会让旧的 10 个恢复码全部失效；关闭两步验证后登录只需账号密码。</p></div>' +
        '<div id="account-totp-confirm" aria-live="polite"></div>' +
        '<div class="form-error" id="account-totp-msg" role="alert"><span id="account-totp-msg-text"></span></div>';
      bodyEl.innerHTML = html;
      actionsEl.innerHTML = '<button class="btn btn-ghost" type="button" data-modal-close>关闭</button>' +
        '<button class="btn btn-soft" type="button" id="account-totp-regen-btn">重新生成恢复码</button>' +
        '<button class="btn btn-danger" type="button" id="account-totp-disable-btn">关闭两步验证</button>';
      var regenBtn = actionsEl.querySelector('#account-totp-regen-btn');
      if (regenBtn) regenBtn.addEventListener('click', function () {
        setTotpError('');
        var creds = readEnabledCredentials(); if (!creds) return;
        showTotpConfirm('regen', creds);
      });
      var disableBtn = actionsEl.querySelector('#account-totp-disable-btn');
      if (disableBtn) disableBtn.addEventListener('click', function () {
        setTotpError('');
        var creds = readEnabledCredentials(); if (!creds) return;
        showTotpConfirm('disable', creds);
      });
    }
    renderTotp();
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
      '<div class="sidebar-brand"><span class="brand-mark brand-logo" aria-hidden="true"></span><div><div class="brand-name">消息中转站</div><div class="brand-sub">WECOM BRIDGE</div></div></div>' +
      '<nav class="nav" aria-label="主导航">' + navHTML + '</nav>' +
      '<div class="sidebar-foot"><div class="user-menu-wrap" id="user-menu-wrap">' +
      '<div class="user-chip"><button class="user-chip-trigger" id="user-menu-btn" type="button" aria-haspopup="menu" aria-expanded="false" aria-controls="user-menu">' +
      '<span class="avatar">' + esc((state.user.username || '?').slice(0, 1).toUpperCase()) + '</span>' +
      '<span class="user-meta"><span class="user-name">' + esc(state.user.username) + '</span><span class="user-role">' + (isAdmin ? '管理员' : '成员') + '</span></span>' +
      '<span class="user-chip-caret" aria-hidden="true">' + icon('chevronDown', 15) + '</span></button>' +
      '<button class="icon-btn" id="logout-btn" type="button" title="退出登录" aria-label="退出登录">' + icon('logout', 18) + '</button></div>' +
      '<div class="user-menu" id="user-menu" role="menu" aria-label="账号快捷操作" hidden>' +
      '<div class="user-menu-head"><div class="user-menu-name">' + esc(state.user.username) + '</div><div class="user-menu-sub">' + (isAdmin ? '管理员' : '成员') + ' · 账号安全</div></div>' +
      '<button class="user-menu-item" id="user-menu-password" type="button" role="menuitem">' + icon('key', 16) +
      '<span><strong>修改密码</strong><small>修改后其他设备将下线</small></span></button>' +
      '<button class="user-menu-item" id="user-menu-totp" type="button" role="menuitem">' + icon('shield', 16) +
      '<span><strong>两步验证</strong><small>登录时增加动态码验证</small></span>' +
      '<span class="badge' + (state.user.totp_enabled ? ' ok' : '') + '">' + (state.user.totp_enabled ? '已开启' : '未开启') + '</span></button>' +
      '</div></div></div>' +
      '</aside>' +
      '<div class="sidebar-backdrop" id="sidebar-backdrop"></div>' +
      '<div class="main">' +
      '<header class="topbar"><div class="topbar-inner"><div class="topbar-left">' +
      '<button class="icon-btn mobile-menu-btn" id="sidebar-toggle" type="button" aria-label="打开菜单">' + icon('menu', 20) + '</button>' +
      '<h2 class="page-title" id="topbar-title">消息中转站</h2></div>' +
      '<div class="topbar-actions">' +
      '<button class="topbar-tool" id="pwa-install-btn" type="button" title="安装到桌面或手机" aria-label="安装应用" hidden>' + icon('install', 19) + '</button>' +
      '<button class="topbar-tool" id="theme-btn" type="button" title="外观与配色" aria-label="外观与配色">' + icon('palette', 19) + '</button>' +
      '</div></div></header>' +
      '<main class="content" id="view"></main>' +
      '</div></div>';

    document.getElementById('logout-btn').addEventListener('click', async function () {
      try { await api('/logout', { method: 'POST' }); } catch (e) { /* ignore */ }
      window.location.href = '/signin';
    });
    // 左下角账号菜单：点击用户名展开，提供修改密码与两步验证快捷入口。
    var userMenuBtn = document.getElementById('user-menu-btn');
    var userMenu = document.getElementById('user-menu');
    function closeUserMenu(restoreFocus) {
      if (!userMenu || !userMenuBtn) return;
      var wasOpen = !userMenu.hidden;
      userMenu.hidden = true;
      userMenuBtn.setAttribute('aria-expanded', 'false');
      if (wasOpen && restoreFocus) userMenuBtn.focus();
    }
    window.__closeUserMenu = closeUserMenu;
    if (userMenuBtn && userMenu) {
      userMenuBtn.addEventListener('click', function (e) {
        e.stopPropagation();
        var willOpen = userMenu.hidden;
        userMenu.hidden = !willOpen;
        userMenuBtn.setAttribute('aria-expanded', willOpen ? 'true' : 'false');
        if (willOpen) {
          var firstItem = userMenu.querySelector('[role="menuitem"]');
          if (firstItem) firstItem.focus();
        }
      });
      userMenu.addEventListener('click', function (e) { e.stopPropagation(); });
    }
    var passwordMenuItem = document.getElementById('user-menu-password');
    if (passwordMenuItem) passwordMenuItem.addEventListener('click', function () {
      closeUserMenu(false);
      if (window.__closeSidebar) window.__closeSidebar();
      openAccountPasswordModal();
    });
    var totpMenuItem = document.getElementById('user-menu-totp');
    if (totpMenuItem) totpMenuItem.addEventListener('click', function () {
      closeUserMenu(false);
      if (window.__closeSidebar) window.__closeSidebar();
      openAccountTotpModal();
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
    if (window.__closeUserMenu) window.__closeUserMenu(false);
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
    var baseRows = [
      { label: '编号', value: '#' + m.id, icon: 'hash', mono: true },
      { label: '方向', value: m.direction === 'in' ? '收到（来自微信/企业微信）' : '发出（推送到微信）', icon: m.direction === 'in' ? 'inbox' : 'send' },
      { label: '时间', value: fmtTime(m.created_at), icon: 'clock' },
      { label: '机器人', value: (m.bot_name || '—') + (m.bot_route ? '（/' + m.bot_route + '）' : ''), icon: 'bot' },
      { label: '消息类型', value: m.msg_type || '—', icon: 'tag' },
      { label: '对方', value: m.sender || '—', icon: 'users' },
      { label: '发送状态', value: m.status || '—', icon: 'activity' }
    ];
    var sourceRows = [
      { label: '来源', value: sourceLabel(m.source) + (m.source ? '（' + m.source + '）' : ''), icon: 'globe' }
    ];
    if (m.source_label) sourceRows.push({ label: '来源说明', value: m.source_label, icon: 'info' });
    if (m.source_ip) sourceRows.push({ label: '来源 IP', value: m.source_ip, icon: 'globe', mono: true });
    if (m.source_user_agent) sourceRows.push({ label: '客户端 UA', value: m.source_user_agent, icon: 'monitor' });
    if (m.direction === 'in') {
      var dtext = m.delivery_status === 'success' ? '已转发' : m.delivery_status === 'failed' ? '转发失败' : m.delivery_status === 'pending' ? '转发中' : '未配置或未转发';
      sourceRows.push({ label: '转发状态', value: dtext + (m.delivery_attempts ? '（共尝试 ' + m.delivery_attempts + ' 次）' : ''), icon: 'activity' });
      if (m.delivery_error) sourceRows.push({ label: '转发错误', value: m.delivery_error, icon: 'warning', danger: true });
    }
    if (m.error) sourceRows.push({ label: '错误', value: m.error, icon: 'warning', danger: true });
    var extraRows = [];
    if (m.media_id) extraRows.push({ label: '媒体 ID', value: m.media_id, icon: 'image', mono: true });
    if (m.msg_type === 'textcard' && m.extra) {
      try {
        var cardExtra = JSON.parse(m.extra);
        if (cardExtra.description) extraRows.push({ label: '卡片描述', value: cardExtra.description, icon: 'text' });
        if (cardExtra.url) extraRows.push({ label: '跳转链接', value: cardExtra.url, icon: 'link', mono: true });
      } catch (e) {}
    }
    function renderKvRows(rows) {
      return '<div class="msg-kv-list">' + rows.map(function (r) {
        return '<div class="msg-kv-row' + (r.danger ? ' is-danger' : '') + '"><span class="msg-kv-icon">' + icon(r.icon, 16) + '</span>' +
          '<div class="msg-kv-body"><span class="msg-kv-label">' + esc(r.label) + '</span><div class="msg-kv-value' + (r.mono ? ' mono' : '') + '">' + esc(r.value) + '</div></div></div>';
      }).join('') + '</div>';
    }
    var previewHTML = '';
    if (m.media_expired) {
      previewHTML = '<div class="mt-12"><div class="callout">' + icon('info', 16) + '<div>媒体文件已按保留期清理，消息文本记录仍然保留。</div></div></div>';
    } else if (m.has_media && m.msg_type === 'image') {
      previewHTML = '<div class="mt-12"><div class="msg-inline-label">' + icon('image', 14) + '<span>图片预览</span></div>' +
        '<div class="media-preview"><img src="/api/admin/messages/' + m.id + '/media" alt="图片预览"></div></div>';
    } else if (m.has_media && (m.msg_type === 'video' || m.msg_type === 'shortvideo')) {
      previewHTML = '<div class="mt-12"><div class="msg-inline-label">' + icon('image', 14) + '<span>视频预览</span></div>' +
        '<video controls preload="metadata" playsinline poster="/api/admin/messages/' + m.id + '/thumb" src="/api/admin/messages/' + m.id + '/media" style="max-width:100%;max-height:320px;border-radius:12px;border:1px solid var(--line);display:block"></video></div>';
    } else if (m.has_media && m.msg_type === 'voice') {
      previewHTML = '<div class="mt-12"><div class="msg-inline-label">' + icon('activity', 14) + '<span>语音播放</span></div>' +
        '<audio controls preload="none" src="/api/admin/messages/' + m.id + '/media" style="width:100%;max-width:420px"></audio></div>';
    } else if (m.has_media && m.msg_type === 'file') {
      previewHTML = '<div class="mt-12"><div class="msg-inline-label">' + icon('link', 14) + '<span>文件下载</span></div>' +
        '<a class="btn btn-soft btn-sm" href="/api/admin/messages/' + m.id + '/media">' + icon('external', 14) + '下载 ' + esc(m.content || '文件') + '</a></div>';
    }
    var heroTitle = m.direction === 'in'
      ? '收到来自 ' + (m.sender || '未知发送方') + ' 的消息'
      : '发送给 ' + (m.sender || '默认接收对象') + ' 的消息';
    var rawJsonText = '';
    try { rawJsonText = JSON.stringify(m, null, 2); } catch (e) { rawJsonText = String(m); }
    var tabsHtml = '<div class="msg-detail-tabs" role="tablist" aria-label="消息详情视图">' +
      '<button type="button" class="msg-detail-tab active" id="msg-tab-friendly" role="tab" aria-selected="true" aria-controls="msg-pane-friendly" tabindex="0">' + icon('eye', 15) + '<span>友好视图</span></button>' +
      '<button type="button" class="msg-detail-tab" id="msg-tab-raw" role="tab" aria-selected="false" aria-controls="msg-pane-raw" tabindex="-1">' + icon('code', 15) + '<span>原始数据</span></button>' +
      '</div>';
    var friendlyHtml = '<div class="msg-detail-pane" id="msg-pane-friendly" role="tabpanel" aria-labelledby="msg-tab-friendly">' +
      '<section class="msg-detail-section"><div class="msg-section-title">' + icon('chat', 16) + '<span>消息内容</span></div>' +
      '<div class="msg-content-box">' + esc(content || '（空）') + '</div>' + previewHTML + '<div id="detail-thread"></div></section>' +
      '<section class="msg-detail-section"><div class="msg-section-title">' + icon('info', 16) + '<span>基本信息</span></div>' + renderKvRows(baseRows) + '</section>' +
      '<section class="msg-detail-section"><div class="msg-section-title">' + icon('shield', 16) + '<span>来源与投递</span></div>' + renderKvRows(sourceRows) + '</section>' +
      (extraRows.length ? '<section class="msg-detail-section"><div class="msg-section-title">' + icon('tag', 16) + '<span>附加信息</span></div>' + renderKvRows(extraRows) + '</section>' : '') +
      (m.extra && !(m.msg_type === 'textcard') ? '<section class="msg-detail-section"><div class="msg-section-title">' + icon('text', 16) + '<span>原始附加数据</span></div><div class="msg-raw-box">' + esc(m.extra) + '</div></section>' : '') +
      '</div>';
    var rawPaneHtml = '<div class="msg-detail-pane" id="msg-pane-raw" role="tabpanel" aria-labelledby="msg-tab-raw" hidden>' +
      '<div class="msg-detail-raw-head"><div class="msg-section-title">' + icon('code', 16) + '<span>原始数据（JSON）</span></div>' +
      '<button type="button" class="btn btn-soft btn-sm" id="msg-raw-copy">' + icon('copy', 14) + '<span>复制原始数据</span></button></div>' +
      '<p class="msg-detail-raw-note" id="msg-raw-note">以下为消息接口返回的原始 JSON 数据，便于调试字段、对照文档或学习接口结构。</p>' +
      '<pre class="msg-raw-json" id="msg-raw-json" tabindex="0" aria-label="消息原始数据">' + esc(rawJsonText) + '</pre>' +
      '</div>';
    var html = '<div class="msg-detail-hero ' + (m.direction === 'in' ? 'is-in' : 'is-out') + '">' +
      '<span class="msg-detail-hero-icon">' + icon(m.direction === 'in' ? 'inbox' : 'send', 22) + '</span>' +
      '<div class="msg-detail-hero-main"><div class="msg-detail-hero-badges">' + directionBadge(m.direction) + deliveryBadge(m) +
      '<span class="msg-detail-id mono">#' + m.id + '</span></div>' +
      '<div class="msg-detail-hero-title">' + esc(heroTitle) + '</div>' +
      '<div class="msg-detail-hero-meta">' + icon('clock', 14) + '<span>' + esc(fmtTime(m.created_at)) + '</span><span class="dot">·</span>' + icon('bot', 14) + '<span>' + esc(m.bot_name || m.bot_route || '—') + '</span></div></div></div>' +
      tabsHtml + friendlyHtml + rawPaneHtml;
    var footer = '<button class="btn btn-ghost" type="button" data-modal-close>关闭</button>';
    if (state.user.role === 'admin' && m.direction === 'in' && m.delivery_id && m.delivery_status === 'failed') {
      footer += '<button class="btn btn-primary" type="button" id="detail-retry-btn">重新转发</button>';
    }
    openModal({ title: '消息详情', bodyHtml: html, footerHtml: footer, wide: true });
    // 页签切换：友好视图保持原有分组摘要；原始数据展示完整 JSON，供调试与学习使用。
    var tabFriendly = document.getElementById('msg-tab-friendly');
    var tabRaw = document.getElementById('msg-tab-raw');
    var paneFriendly = document.getElementById('msg-pane-friendly');
    var paneRaw = document.getElementById('msg-pane-raw');
    function activateDetailTab(name, focus) {
      var raw = name === 'raw';
      if (tabFriendly && tabRaw && paneFriendly && paneRaw) {
        tabFriendly.classList.toggle('active', !raw);
        tabRaw.classList.toggle('active', raw);
        tabFriendly.setAttribute('aria-selected', raw ? 'false' : 'true');
        tabRaw.setAttribute('aria-selected', raw ? 'true' : 'false');
        tabFriendly.tabIndex = raw ? -1 : 0;
        tabRaw.tabIndex = raw ? 0 : -1;
        paneFriendly.hidden = raw;
        paneRaw.hidden = !raw;
        if (focus) (raw ? tabRaw : tabFriendly).focus();
      }
    }
    if (tabFriendly) tabFriendly.addEventListener('click', function () { activateDetailTab('friendly', false); });
    if (tabRaw) tabRaw.addEventListener('click', function () { activateDetailTab('raw', false); });
    [tabFriendly, tabRaw].forEach(function (tab) {
      if (!tab) return;
      tab.addEventListener('keydown', function (e) {
        if (e.key === 'ArrowRight' || e.key === 'ArrowLeft') { e.preventDefault(); activateDetailTab(tab === tabFriendly ? 'raw' : 'friendly', true); }
        else if (e.key === 'Home') { e.preventDefault(); activateDetailTab('friendly', true); }
        else if (e.key === 'End') { e.preventDefault(); activateDetailTab('raw', true); }
      });
    });
    var rawCopyBtn = document.getElementById('msg-raw-copy');
    if (rawCopyBtn) rawCopyBtn.addEventListener('click', function () { copyText(rawJsonText || ''); });
    // 异步加载完整消息详情（关联消息 + 原始数据完整字段）。
    api('/api/admin/messages/' + m.id).then(function (detail) {
      try { rawJsonText = JSON.stringify(detail, null, 2); } catch (e) { rawJsonText = String(detail); }
      var rawEl = document.getElementById('msg-raw-json');
      if (rawEl) rawEl.textContent = rawJsonText;
      var rawNote = document.getElementById('msg-raw-note');
      if (rawNote) rawNote.textContent = '以下为 GET /api/admin/messages/' + m.id + ' 返回的完整原始 JSON（含关联消息字段），便于调试字段、对照文档或学习接口结构。';
      var threadBox = document.getElementById('detail-thread');
      if (!threadBox) return;
      var related = [];
      if (detail.keyword_reply) related.push({ label: '触发的自动回复（#' + detail.keyword_reply.id + '）', msg: detail.keyword_reply });
      if (detail.reply_to_message) related.push({ label: '回复的原消息（#' + detail.reply_to_message.id + '）', msg: detail.reply_to_message });
      if (related.length === 0) { threadBox.remove(); return; }
      threadBox.innerHTML = related.map(function (item) {
        return '<div class="mt-12"><div class="msg-inline-label">' + icon('link', 14) + '<span>' + esc(item.label) + ' · ' + esc(fmtTime(item.msg.created_at)) + '</span></div>' +
          '<div class="msg-content-box">' + esc(item.msg.content || '（空）') + '</div></div>';
      }).join('');
    }).catch(function () {
      var rawNote = document.getElementById('msg-raw-note');
      if (rawNote) rawNote.textContent = '未能加载完整详情，以下展示的是消息列表返回的原始数据。';
    });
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
        '<div class="field mt-16"><label for="wiz-ip">服务器公网 IP（用于加入企业微信「可信 IP」）</label><div class="copy-row"><input class="input mono" id="wiz-ip" placeholder="例如 1.2.3.4" value="' + esc(s.public_ip || '') + '"><button class="btn btn-ghost" type="button" id="wiz-detect-ip">' + icon('refresh', 15) + '自动探测</button></div><p class="hint">自动探测失败时请手动填写服务器公网 IP，后面第 4 步还会再用到。</p></div>' +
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
    var sendTypes = [
      { type: 'text', icon: 'text', title: '文本 TXT', desc: '纯文本消息，支持换行排版，含验证码时可自动重排。', hint: '适合大多数通知场景，最多 2048 字节；含验证码的消息会自动提取并以纯文本重排。' },
      { type: 'markdown', icon: 'markdown', title: 'Markdown', desc: '支持标题、加粗、引用、链接等企业微信 Markdown。', hint: '企业微信客户端支持 Markdown，但微信端不显示 Markdown（会提示格式不支持），建议优先使用纯文本。' },
      { type: 'image', icon: 'image', title: '图片', desc: '上传 JPEG / PNG，或填写可访问的图片 URL。', hint: '图片会先上传为临时素材再发送；远程 URL 会做内网地址拦截，且只允许 JPEG / PNG。' },
      { type: 'textcard', icon: 'link', title: '链接卡片', desc: '包含标题、摘要、跳转链接和按钮文字。', hint: '卡片会展示标题、描述和跳转按钮；按钮文字最多 4 个字，默认「详情」。' }
    ];
    var sendTypeOptions = sendTypes.map(function (t) {
      return '<button type="button" class="send-type-option' + (t.type === 'text' ? ' active' : '') + '" data-type="' + t.type + '" aria-pressed="' + (t.type === 'text' ? 'true' : 'false') + '">' +
        '<span class="send-type-icon">' + icon(t.icon, 18) + '</span>' +
        '<span class="send-type-copy"><strong>' + t.title + '</strong><small>' + t.desc + '</small></span>' +
        '<span class="send-type-check">' + icon('check', 12) + '</span></button>';
    }).join('');
    view.innerHTML =
      '<div class="send-layout">' +
      '<div class="send-side">' +
      '<div class="page-head send-page-head"><div><h1>发送消息</h1><p>在这里手动发一条消息到微信，验证链路是否正常；发送记录会保存在「消息记录」。</p></div></div>' +
      '<div class="card send-type-card"><div class="card-head"><div><h3 class="card-title">选择消息类型</h3><p class="card-sub">先选类型，右侧会自动切换为对应的填写表单。</p></div></div>' +
      '<div class="send-type-list" id="send-type-list" role="group" aria-label="消息类型">' + sendTypeOptions + '</div>' +
      '<p class="hint send-type-hint" id="send-type-hint">' + sendTypes[0].hint + '</p></div>' +
      '</div>' +
      '<div class="send-main">' +
      '<div class="card send-card">' +
      '<div class="card-head"><div><h3 class="card-title">发一条消息</h3><p class="card-sub">' + (isAdmin ? '默认发往：' + esc(defaultTo) + '，也可以在下面临时指定接收人。' : '消息会通过机器人发到你的微信。') + '</p></div></div>' +
      botSelect +
      '<div class="send-method-row">' +
      '<div class="send-method-copy"><span class="send-method-icon">' + icon('code', 16) + '</span><div><strong>调用方式</strong><small>选择本次发送使用的 HTTP 方法</small></div></div>' +
      '<div class="segmented send-method-seg" id="send-method-seg" role="group" aria-label="调用方式">' +
      '<button type="button" data-send-method="POST" class="active" aria-pressed="true">POST</button>' +
      '<button type="button" data-send-method="GET" aria-pressed="false">GET</button></div>' +
      '</div>' +
      '<p class="hint send-method-hint" id="send-method-hint">POST：参数放在 JSON 请求体里；GET：参数拼在 URL 查询字符串里。</p>' +
      '<div id="send-text-panel"><div class="field"><label for="send-msg">消息内容</label><textarea class="textarea" id="send-msg" placeholder="输入要推送到微信的内容…" maxlength="4096"></textarea><p class="hint" id="send-len-hint">0 个字符（文本最多 2048 字节，Markdown 最多 4096 字节）</p></div></div>' +
      '<div id="send-image-panel" style="display:none">' +
      '<div class="field"><label for="send-image-file">上传图片（JPEG / PNG，最大 2MB）</label><input class="input" type="file" id="send-image-file" accept="image/jpeg,image/png"></div>' +
      '<div class="field"><label for="send-image-url">或填写图片 URL</label><input class="input mono" id="send-image-url" placeholder="https://example.com/pic.png"></div>' +
      '<p class="hint">图片会先上传到企业微信临时素材再发送；远程 URL 会做内网地址拦截，且只允许 JPEG / PNG。GET 方式只支持图片 URL。</p>' +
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
      '<p>' + icon('shield', 15) + '<span>发送成功、失败原因与来源 IP 都会保存到「消息记录」；本次调用详情示例见下方，需要完整的向导配置请到「通知接入」。</span></p>' +
      '</div></div>' +
      '<section class="card send-example-card" id="send-example-card" aria-labelledby="send-example-title">' +
      '<div class="send-example-head"><div><h3 class="card-title" id="send-example-title">调用示例</h3><p class="card-sub">按上方表单实时生成；接口地址与「通知接入」里的推送地址一致，供脚本接入与调试学习使用。</p></div>' +
      '<button type="button" class="btn btn-soft btn-sm" id="send-example-copy">' + icon('copy', 14) + '<span>复制示例</span></button></div>' +
      '<div class="send-example-meta" id="send-example-meta"></div>' +
      '<pre class="send-example-code" id="send-example-code" tabindex="0" aria-label="本次接口调用详情示例"></pre>' +
      '<p class="send-example-alt-hint" id="send-example-alt-hint" hidden><strong>参数放哪都行：</strong><code>sendkey</code> / <code>msg</code> / <code>msg_type</code> 既可放 JSON 请求体（如上），也可改用请求头 <code>X-Sendkey</code> / <code>X-Msg</code> / <code>X-Msg-Type</code> 传递，键名不区分大小写，效果一样。等价写法：</p>' +
      '<pre class="send-example-code" id="send-example-code-alt" tabindex="0" aria-label="请求头塞密钥的等价示例" hidden></pre>' +
      '<p class="send-example-note">' + icon('info', 14) + '<span>示例使用 <span class="mono">YOUR_SENDKEY</span> 占位；脚本接入时请替换为「通知接入」里创建的专用密钥。页面上的「发送到微信」会按当前选择的 POST / GET 方式真实调用。</span></p>' +
      '<div class="send-example-result" id="send-last-result" hidden></div>' +
      '</section>' +
      '</div></div>';

    var botSelectEl = document.getElementById('send-bot-select');
    if (botSelectEl) {
      botSelectEl.addEventListener('change', function () {
        state.sendBotId = Number(botSelectEl.value);
        renderSendPage();
      });
    }
    var C = window.WCIntegrationCore;
    var sendMethod = 'POST';
    var msgType = 'text';
    var selectedImageData = '';
    var currentExampleText = '';
    var typeList = document.getElementById('send-type-list');
    var typeHintEl = document.getElementById('send-type-hint');
    var msgEl = document.getElementById('send-msg');
    var hint = document.getElementById('send-len-hint');
    var textPanel = document.getElementById('send-text-panel');
    var imagePanel = document.getElementById('send-image-panel');
    var cardPanel = document.getElementById('send-textcard-panel');
    var methodHintEl = document.getElementById('send-method-hint');
    var exampleCodeEl = document.getElementById('send-example-code');
    var exampleMetaEl = document.getElementById('send-example-meta');
    var lastResultEl = document.getElementById('send-last-result');
    var botLabel = selected ? selected.name : '当前机器人';
    var sendTypeMeta = {};
    sendTypes.forEach(function (t) { sendTypeMeta[t.type] = t; });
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
    function updateMethodUi() {
      var seg = document.getElementById('send-method-seg');
      if (seg) {
        seg.querySelectorAll('button').forEach(function (btn) {
          var active = btn.getAttribute('data-send-method') === sendMethod;
          btn.classList.toggle('active', active);
          btn.setAttribute('aria-pressed', active ? 'true' : 'false');
        });
      }
      if (methodHintEl) methodHintEl.textContent = sendMethod === 'GET' ? 'GET：参数拼在 URL 查询字符串里，不需要请求体；图片仅支持填写图片 URL。' : 'POST：参数默认放在 JSON 请求体里，支持上传本地图片或填写图片 URL；也可改用请求头 X-Sendkey / X-Msg / X-Msg-Type 传递（如 Rin 这类平台），两种写法效果一样。';
    }
    // 读取当前表单，生成与真实发送一致的消息字段（不含占位符）。
    function collectFormFields() {
      var data = { msg_type: msgType };
      if (msgType === 'text' || msgType === 'markdown') {
        data.msg = msgEl.value;
      } else if (msgType === 'image') {
        var imageUrl = document.getElementById('send-image-url').value.trim();
        if (selectedImageData) data.image_base64 = selectedImageData;
        else if (imageUrl) data.image_url = imageUrl;
      } else {
        data.title = document.getElementById('send-card-title').value.trim();
        data.description = document.getElementById('send-card-desc').value.trim();
        data.url = document.getElementById('send-card-url').value.trim();
        data.btntxt = document.getElementById('send-card-btn').value.trim();
      }
      var to = document.getElementById('send-touser').value.trim();
      if (to) data.touser = to;
      var topartyEl = document.getElementById('send-toparty');
      var totagEl = document.getElementById('send-totag');
      var toparty = topartyEl ? topartyEl.value.trim() : '';
      var totag = totagEl ? totagEl.value.trim() : '';
      if (toparty) data.toparty = toparty;
      if (totag) data.totag = totag;
      return data;
    }
    // 生成底部“调用示例”的文本与元信息，随表单输入、消息类型与 POST/GET 选择实时更新。
    function updateExample() {
      if (!exampleCodeEl) return;
      if (!C || typeof C.buildPushParams !== 'function') {
        currentExampleText = '';
        exampleCodeEl.textContent = '页面脚本未加载完整，请强制刷新后重试。';
        if (exampleMetaEl) exampleMetaEl.innerHTML = '';
        return;
      }
      var data = collectFormFields();
      var opts = { method: sendMethod, msgType: msgType };
      if (msgType === 'text' || msgType === 'markdown') {
        opts.message = data.msg || '要发送的消息内容';
      } else if (msgType === 'image') {
        var imageUrl = document.getElementById('send-image-url').value.trim();
        if (selectedImageData && sendMethod !== 'GET') opts.imageBase64 = '<本次上传图片的 Base64 数据，实际发送时自动填入>';
        else opts.imageUrl = imageUrl || 'https://example.com/pic.png';
      } else {
        opts.cardTitle = data.title || '卡片标题';
        opts.cardDesc = data.description || '展示在标题下方的摘要说明';
        opts.cardUrl = data.url || 'https://example.com/detail';
        opts.cardBtn = data.btntxt || '详情';
      }
      if (data.touser) opts.touser = data.touser;
      if (data.toparty) opts.toparty = data.toparty;
      if (data.totag) opts.totag = data.totag;
      var params = C.buildPushParams('YOUR_SENDKEY', opts);
      var baseUrl = location.origin + '/' + routeSuffix;
      var exampleAltEl = document.getElementById('send-example-code-alt');
      var exampleAltHintEl = document.getElementById('send-example-alt-hint');
      if (sendMethod === 'GET') {
        currentExampleText = 'GET ' + C.appendPushQuery(baseUrl, params);
        if (exampleAltEl) exampleAltEl.hidden = true;
        if (exampleAltHintEl) exampleAltHintEl.hidden = true;
      } else {
        currentExampleText = 'POST ' + baseUrl + '\nContent-Type: application/json\n\n' + JSON.stringify(params, null, 2);
        // 等价写法：sendkey 放请求头 X-Sendkey，请求体只留业务字段
        var paramsWithoutKey = Object.keys(params)
          .filter(function (k) { return k !== 'sendkey'; })
          .reduce(function (acc, k) { acc[k] = params[k]; return acc; }, {});
        var altText = 'POST ' + baseUrl + '\nContent-Type: application/json\nX-Sendkey: YOUR_SENDKEY\n\n' + JSON.stringify(paramsWithoutKey, null, 2);
        if (exampleAltEl) {
          exampleAltEl.textContent = altText;
          exampleAltEl.hidden = false;
        }
        if (exampleAltHintEl) exampleAltHintEl.hidden = false;
      }
      exampleCodeEl.textContent = currentExampleText;
      var recipientParts = [];
      if (data.touser) recipientParts.push('用户 ' + data.touser);
      if (data.toparty) recipientParts.push('部门 ' + data.toparty);
      if (data.totag) recipientParts.push('标签 ' + data.totag);
      var recipientText = recipientParts.length ? recipientParts.join(' / ') : '默认（' + defaultTo + '）';
      var metaHtml = '<span class="send-example-pill is-method">' + esc(sendMethod) + '</span>' +
        '<span class="send-example-pill">' + esc(sendTypeMeta[msgType] ? sendTypeMeta[msgType].title : msgType) + '</span>' +
        '<span class="send-example-pill">目标：' + esc(botLabel) + '（/' + esc(routeSuffix) + '）</span>' +
        '<span class="send-example-pill">接收对象：' + esc(recipientText) + '</span>';
      if (sendMethod === 'GET' && msgType === 'image' && selectedImageData) metaHtml += '<span class="send-example-pill is-warn">GET 不支持本地上传，请改用图片 URL 或 POST</span>';
      if (exampleMetaEl) exampleMetaEl.innerHTML = metaHtml;
    }
    function applyMsgType(type, scrollToForm) {
      msgType = type;
      typeList.querySelectorAll('.send-type-option').forEach(function (x) {
        var active = x.getAttribute('data-type') === type;
        x.classList.toggle('active', active);
        x.setAttribute('aria-pressed', active ? 'true' : 'false');
      });
      msgEl.placeholder = msgType === 'markdown' ? '支持 **加粗**、> 引用、[链接](url) 等企业微信 Markdown 语法…' : '输入要推送到微信的内容…';
      if (typeHintEl && sendTypeMeta[type]) typeHintEl.textContent = sendTypeMeta[type].hint;
      updatePanels();
      updateLen();
      updateExample();
      if (scrollToForm && window.matchMedia('(max-width: 1100px)').matches) {
        var card = view.querySelector('.send-card');
        if (card) card.scrollIntoView({ behavior: 'smooth', block: 'start' });
      }
    }
    typeList.querySelectorAll('.send-type-option').forEach(function (b) {
      b.addEventListener('click', function () {
        applyMsgType(b.getAttribute('data-type'), true);
      });
    });
    document.querySelectorAll('#send-method-seg button').forEach(function (btn) {
      btn.addEventListener('click', function () {
        sendMethod = btn.getAttribute('data-send-method') === 'GET' ? 'GET' : 'POST';
        updateMethodUi();
        updateExample();
      });
    });
    var imageFileEl = document.getElementById('send-image-file');
    var imagePreviewEl = document.getElementById('send-image-preview');
    imageFileEl.addEventListener('change', function () {
      selectedImageData = '';
      imagePreviewEl.innerHTML = '';
      var file = imageFileEl.files && imageFileEl.files[0];
      if (!file) { updateExample(); return; }
      if (file.size > 2 * 1024 * 1024) {
        toast('图片超过 2MB，请压缩后再上传', 'warn');
        imageFileEl.value = '';
        updateExample();
        return;
      }
      var reader = new FileReader();
      reader.onload = function () {
        selectedImageData = String(reader.result || '');
        imagePreviewEl.innerHTML = '<img src="' + esc(selectedImageData) + '" alt="图片预览">';
        updateExample();
      };
      reader.onerror = function () { toast('读取图片文件失败', 'err'); updateExample(); };
      reader.readAsDataURL(file);
    });
    msgEl.addEventListener('input', function () { updateLen(); updateExample(); });
    ['send-image-url', 'send-card-title', 'send-card-desc', 'send-card-url', 'send-card-btn', 'send-touser', 'send-toparty', 'send-totag'].forEach(function (id) {
      var el = document.getElementById(id);
      if (el) el.addEventListener('input', updateExample);
    });
    var exampleCopyBtn = document.getElementById('send-example-copy');
    if (exampleCopyBtn) exampleCopyBtn.addEventListener('click', function () { copyText(currentExampleText || ''); });
    updateMethodUi();
    updatePanels();
    updateLen();
    updateExample();

    // 记录并展示最近一次发送的结果与返回 JSON，用于调试和学习。
    function showLastResult(ok, payload, elapsed, httpStatus, usedMethod, usedTypeTitle) {
      if (!lastResultEl) return;
      lastResultEl.hidden = false;
      var pills = '<span class="send-example-pill is-method">' + esc(usedMethod) + '</span>' +
        '<span class="send-example-pill">' + esc(usedTypeTitle) + '</span>';
      if (httpStatus) pills += '<span class="send-example-pill">HTTP ' + esc(httpStatus) + '</span>';
      pills += '<span class="send-example-pill">耗时 ' + esc(elapsed) + ' ms</span>';
      if (ok && payload && payload.message_id !== undefined && payload.message_id !== null) pills += '<span class="send-example-pill">消息编号 #' + esc(payload.message_id) + '</span>';
      var pretty = '';
      try { pretty = JSON.stringify(payload, null, 2); } catch (e) { pretty = String(payload); }
      lastResultEl.innerHTML = '<div class="send-example-result-head"><strong>最近一次发送</strong><span class="badge ' + (ok ? 'ok' : 'err') + '">' + (ok ? '成功' : '失败') + '</span></div>' +
        '<div class="send-example-meta">' + pills + '</div>' +
        '<pre class="send-example-code send-example-response" tabindex="0" aria-label="最近一次发送返回数据">' + esc(pretty) + '</pre>';
    }

    var sendBtn = document.getElementById('send-btn');
    sendBtn.addEventListener('click', async function () {
      var errBox = document.getElementById('send-error');
      var errText = document.getElementById('send-error-text');
      var resultBox = document.getElementById('send-result');
      errBox.classList.remove('show');
      resultBox.innerHTML = '';
      var body = collectFormFields();
      if (msgType === 'text' || msgType === 'markdown') {
        if (!body.msg || !body.msg.trim()) {
          errText.textContent = '请先输入消息内容';
          errBox.classList.add('show');
          return;
        }
      } else if (msgType === 'image') {
        if (sendMethod === 'GET' && body.image_base64) {
          errText.textContent = 'GET 方式不支持上传本地图片（Base64），请填写图片 URL 或切换为 POST';
          errBox.classList.add('show');
          return;
        }
        if (!body.image_base64 && !body.image_url) {
          errText.textContent = '请选择一张图片文件，或填写图片 URL';
          errBox.classList.add('show');
          return;
        }
      } else if (msgType === 'textcard') {
        if (!body.title || !body.url) {
          errText.textContent = '请填写卡片标题和跳转链接';
          errBox.classList.add('show');
          return;
        }
      }
      var usedMethod = sendMethod;
      var usedTypeTitle = sendTypeMeta[msgType] ? sendTypeMeta[msgType].title : msgType;
      var startedAt = (window.performance && window.performance.now) ? window.performance.now() : Date.now();
      sendBtn.disabled = true;
      sendBtn.textContent = '正在发送…';
      try {
        if (!C || typeof C.appendPushQuery !== 'function') throw new Error('页面脚本未加载完整，请强制刷新后重试');
        var res;
        if (usedMethod === 'GET') {
          var query = C.appendPushQuery('/?', body).slice(2);
          res = await api(botPath(botId, '/test-send') + '?' + query, { method: 'GET' });
        } else {
          res = await api(botPath(botId, '/test-send'), { method: 'POST', body: body });
        }
        var elapsed = Math.max(0, Math.round(((window.performance && window.performance.now) ? window.performance.now() : Date.now()) - startedAt));
        resultBox.innerHTML = '<div class="callout ok">' + icon('check', 17) + '<div><strong>' + esc(res.message || '发送成功') + '</strong><div class="small muted">消息编号 #' + esc(res.message_id) + ' · ' + esc(fmtTime(new Date().toISOString())) + ' · ' + esc(usedMethod) + '</div></div></div>';
        showLastResult(true, res, elapsed, 200, usedMethod, usedTypeTitle);
        toast('消息已发送', 'ok');
      } catch (e) {
        var elapsedErr = Math.max(0, Math.round(((window.performance && window.performance.now) ? window.performance.now() : Date.now()) - startedAt));
        var errPayload = (e && e.data) ? e.data : { error: (e && e.message) || '发送失败' };
        errText.textContent = e.message;
        errBox.classList.add('show');
        showLastResult(false, errPayload, elapsedErr, (e && e.status) || 0, usedMethod, usedTypeTitle);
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
        '<div class="bot-card-badges">' + badges + '</div></div>' +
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
    var stepDefs = [['1', '基本信息'], ['2', '调度规则'], ['3', '消息内容'], ['4', '确认']];
    var progressHtml = stepDefs.map(function (st, i) {
      return '<li class="int-progress-step' + (i === 0 ? ' is-current' : '') + '" data-sched-pstep="' + st[0] + '"><span><b class="int-progress-num">' + st[0] + '</b><span class="int-progress-label">' + st[1] + '</span></span></li>';
    }).join('');
    openModal({
      title: isEdit ? '编辑定时计划 · ' + r.name : '新建定时计划',
      wide: true,
      bodyHtml:
        '<div class="sched-wizard">' +
        '<ol class="int-progress sched-progress" aria-label="定时计划配置步骤">' + progressHtml + '</ol>' +
        '<section class="sched-step" data-sched-step="1">' +
        '<div class="sched-step-head"><span class="sched-step-kicker">第 1 步 / 共 4 步</span><h3>基本信息</h3><p>选择由哪个机器人发送，并给计划起一个好认的名字。</p></div>' +
        '<div class="form-grid"><div class="field"><label for="sched-bot">发送机器人</label><select class="select" id="sched-bot">' + botOptions + '</select></div>' +
        '<div class="field"><label for="sched-name">计划名称</label><input class="input" id="sched-name" maxlength="60" placeholder="例如：每日早报" value="' + esc(r.name || '') + '"></div></div>' +
        '</section>' +
        '<section class="sched-step" data-sched-step="2" hidden>' +
        '<div class="sched-step-head"><span class="sched-step-kicker">第 2 步 / 共 4 步</span><h3>调度规则</h3><p>设置什么时候发送，并在下方确认未来几次执行时间。</p></div>' +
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
        '<div class="sched-preview-box"><div class="sched-preview-head"><div><strong>下次执行预览</strong><p class="hint">按当前填写的调度配置计算，最多显示未来 5 次（不保存计划）。</p></div>' +
        '<button class="btn btn-soft btn-sm" type="button" id="sched-preview-btn">' + icon('refresh', 14) + '刷新预览</button></div><div id="sched-preview-result" class="small muted">填写完成后会自动计算执行时间，也可以点击「刷新预览」。</div></div>' +
        '</section>' +
        '<section class="sched-step" data-sched-step="3" hidden>' +
        '<div class="sched-step-head"><span class="sched-step-kicker">第 3 步 / 共 4 步</span><h3>消息内容</h3><p>选择消息类型并填写要定时发送到微信的内容。</p></div>' +
        '<div class="field" style="max-width:260px"><label for="sched-msg-type">消息类型</label><select class="select" id="sched-msg-type">' +
        '<option value="text">文本</option><option value="markdown">Markdown</option><option value="textcard">链接卡片</option></select></div>' +
        '<p class="hint" id="sched-markdown-hint" style="display:none">微信端不支持显示 Markdown（会提示消息格式不支持），建议优先使用纯文本并用换行、空行排版。</p>' +
        '<div id="sched-text-panel"><div class="field"><label for="sched-content">消息内容</label><textarea class="textarea" id="sched-content" rows="5" placeholder="定时发送给微信的消息内容">' + esc(p.content || '') + '</textarea></div></div>' +
        '<div id="sched-card-panel" style="display:none">' +
        '<div class="form-grid"><div class="field"><label for="sched-card-title">卡片标题</label><input class="input" id="sched-card-title" maxlength="128" value="' + esc(p.title || '') + '"></div>' +
        '<div class="field"><label for="sched-card-url">跳转链接</label><input class="input mono" id="sched-card-url" maxlength="2048" placeholder="https://example.com/detail" value="' + esc(p.url || '') + '"></div></div>' +
        '<div class="field"><label for="sched-card-desc">卡片描述</label><textarea class="textarea" id="sched-card-desc" rows="2" maxlength="512">' + esc(p.description || '') + '</textarea></div>' +
        '<div class="field" style="max-width:220px"><label for="sched-card-btn">按钮文字（最多 4 字，默认「详情」）</label><input class="input" id="sched-card-btn" maxlength="4" value="' + esc(p.btn_txt || '') + '"></div></div>' +
        '</section>' +
        '<section class="sched-step" data-sched-step="4" hidden>' +
        '<div class="sched-step-head"><span class="sched-step-kicker">第 4 步 / 共 4 步</span><h3>接收对象与确认</h3><p>可选填指定接收人；留空则按机器人默认接收对象发送。</p></div>' +
        '<div class="form-grid"><div class="field"><label for="sched-touser">指定接收成员（touser，可选）</label><input class="input mono" id="sched-touser" placeholder="留空使用机器人默认接收对象" value="' + esc(p.touser || '') + '"></div>' +
        '<div class="field"><label for="sched-toparty">指定部门（toparty，可选）</label><input class="input mono" id="sched-toparty" placeholder="多个用 | 分隔" value="' + esc(p.toparty || '') + '"></div></div>' +
        '<div class="field" style="max-width:320px"><label for="sched-totag">指定标签（totag，可选）</label><input class="input mono" id="sched-totag" placeholder="多个用 | 分隔" value="' + esc(p.totag || '') + '"></div>' +
        '<label class="switch sched-enable-row"><input type="checkbox" id="sched-enabled"' + (r.enabled ? ' checked' : '') + '><span class="switch-track"></span><span>创建后立即启用计划</span></label>' +
        '<div class="sched-summary" id="sched-summary"></div>' +
        '</section>' +
        '<div class="form-error" id="sched-modal-error" role="alert"><span id="sched-modal-error-text"></span></div>' +
        '</div>',
      footerHtml: '<button class="btn btn-ghost" type="button" data-modal-close>取消</button>' +
        '<button class="btn btn-ghost" type="button" id="sched-prev" hidden>' + icon('arrowLeft', 14) + '上一步</button>' +
        '<button class="btn btn-primary" type="button" id="sched-next">下一步' + icon('arrowRight', 14) + '</button>' +
        '<button class="btn btn-primary" type="button" id="sched-modal-submit" hidden>' + (isEdit ? '保存修改' : '创建计划') + '</button>'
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
    var errBox = document.getElementById('sched-modal-error');
    var errText = document.getElementById('sched-modal-error-text');
    var prevBtn = document.getElementById('sched-prev');
    var nextBtn = document.getElementById('sched-next');
    var submitBtn = document.getElementById('sched-modal-submit');
    var stepNo = 1;
    var previewLoaded = false;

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
    function clearError() { errBox.classList.remove('show'); errText.textContent = ''; }
    function showError(msg) { errText.textContent = msg; errBox.classList.add('show'); }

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

    function scheduleSummaryText(body) {
      if (body.schedule_type === 'once') return '一次性 · ' + (body.run_at ? body.run_at.replace('T', ' ') : '未设置时间');
      if (body.schedule_type === 'daily') return '每天 ' + (body.time_of_day || '--:--');
      if (body.schedule_type === 'weekly') {
        var days = body.weekdays.map(function (d) { return '周' + SCHEDULE_WEEKDAY_LABELS[d - 1]; }).join('、');
        return '每周 ' + (days || '未选择') + ' ' + (body.time_of_day || '--:--');
      }
      return 'Cron · ' + (body.cron_expr || '未填写');
    }

    function renderSummary() {
      var body = collectSchedule(true);
      var botSel = document.getElementById('sched-bot');
      var botName = botSel && botSel.options[botSel.selectedIndex] ? botSel.options[botSel.selectedIndex].textContent : '—';
      var receiver = [body.touser ? '成员 ' + body.touser : '', body.toparty ? '部门 ' + body.toparty : '', body.totag ? '标签 ' + body.totag : ''].filter(Boolean).join('；') || '机器人默认接收对象';
      var typeLabel = body.msg_type === 'textcard' ? '链接卡片' : body.msg_type === 'markdown' ? 'Markdown' : '文本';
      var items = [
        ['bot', '发送机器人', botName],
        ['clock', '执行时间', scheduleSummaryText(body) + '（' + body.timezone + '）'],
        ['tag', '消息类型与内容', typeLabel + ' · ' + (body.msg_type === 'textcard' ? (body.title || '未填写标题') : (body.content.trim().slice(0, 28) || '未填写内容') + (body.content.trim().length > 28 ? '…' : ''))],
        ['users', '接收对象', receiver],
        ['activity', '计划状态', body.enabled ? '创建后立即启用' : '先保存为停用']
      ];
      document.getElementById('sched-summary').innerHTML = items.map(function (it) {
        return '<div class="sched-summary-row"><span class="msg-kv-icon">' + icon(it[0], 16) + '</span><div class="msg-kv-body"><span class="msg-kv-label">' + it[1] + '</span><div class="msg-kv-value">' + esc(it[2]) + '</div></div></div>';
      }).join('');
    }

    async function refreshPreview(silent) {
      var btn = document.getElementById('sched-preview-btn');
      var box = document.getElementById('sched-preview-result');
      btn.disabled = true;
      try {
        var res = await api('/api/admin/schedules/preview', { method: 'POST', body: collectSchedule(false) });
        var times = res.times || [];
        previewLoaded = true;
        if (times.length === 0) {
          box.innerHTML = '当前配置没有可执行的未来时间。';
        } else {
          box.innerHTML = '<div class="small muted">时区：' + esc(res.timezone) + '</div><ol class="sched-preview-times">' + times.map(function (t) {
            return '<li>' + esc(t.local) + '<span>' + esc(t.weekday) + '</span></li>';
          }).join('') + '</ol>';
        }
      } catch (e) {
        if (!silent) toast(e.message, 'err');
        else box.textContent = '填写完整的调度信息后会自动计算执行时间。';
      } finally { btn.disabled = false; }
    }

    function goStep(n) {
      stepNo = Math.max(1, Math.min(4, n));
      clearError();
      document.querySelectorAll('[data-sched-step]').forEach(function (sec) {
        sec.hidden = Number(sec.getAttribute('data-sched-step')) !== stepNo;
      });
      document.querySelectorAll('[data-sched-pstep]').forEach(function (li) {
        var no = Number(li.getAttribute('data-sched-pstep'));
        li.classList.toggle('is-current', no === stepNo);
        li.classList.toggle('is-done', no < stepNo);
      });
      prevBtn.hidden = stepNo === 1;
      nextBtn.hidden = stepNo === 4;
      submitBtn.hidden = stepNo !== 4;
      if (stepNo === 2 && !previewLoaded) refreshPreview(true);
      if (stepNo === 4) renderSummary();
      var body = document.querySelector('.modal-body');
      if (body) body.scrollTop = 0;
    }

    function validateStep(n) {
      var body = collectSchedule(true);
      if (n === 1) {
        if (!body.bot_id) return '请选择发送机器人';
        if (!body.name) return '请填写计划名称';
      }
      if (n === 2) {
        if (body.schedule_type === 'once' && !body.run_at) return '请选择一次性计划的执行时间';
        if ((body.schedule_type === 'daily' || body.schedule_type === 'weekly') && !body.time_of_day) return '请填写执行时间';
        if (body.schedule_type === 'weekly' && body.weekdays.length === 0) return '每周计划至少选择一天';
        if (body.schedule_type === 'cron' && !body.cron_expr) return '请填写 Cron 表达式';
      }
      if (n === 3) {
        if (body.msg_type === 'textcard') {
          if (!body.title || !body.url) return '链接卡片需要填写标题和跳转链接';
          if (!/^https?:\/\//i.test(body.url)) return '链接卡片的跳转链接必须以 http:// 或 https:// 开头';
        } else if (!body.content.trim()) return '请填写消息内容';
      }
      return '';
    }

    typeEl.addEventListener('change', function () { updateVisibility(); if (stepNo === 2) refreshPreview(true); });
    msgTypeEl.addEventListener('change', function () { updateVisibility(); if (stepNo === 3) clearError(); });
    ['sched-run-at', 'sched-time-of-day', 'sched-cron-expr', 'sched-tz'].forEach(function (id) {
      var el = document.getElementById(id);
      if (el) el.addEventListener('change', function () { previewLoaded = false; if (stepNo === 2) refreshPreview(true); });
    });
    document.querySelectorAll('[data-sched-weekday]').forEach(function (cb) {
      cb.addEventListener('change', function () { previewLoaded = false; if (stepNo === 2) refreshPreview(true); });
    });
    updateVisibility();

    document.getElementById('sched-preview-btn').addEventListener('click', function () { refreshPreview(false); });
    prevBtn.addEventListener('click', function () { goStep(stepNo - 1); });
    nextBtn.addEventListener('click', function () {
      var err = validateStep(stepNo);
      if (err) { showError(err); return; }
      goStep(stepNo + 1);
    });
    submitBtn.addEventListener('click', async function () {
      for (var i = 1; i <= 3; i++) {
        var stepErr = validateStep(i);
        if (stepErr) { goStep(i); showError(stepErr); return; }
      }
      renderSummary();
      clearError();
      var body = collectSchedule(true);
      submitBtn.disabled = true;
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
        showError(e.message);
        submitBtn.disabled = false;
      }
    });
    goStep(1);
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
    var usersData, bots = [];
    var prevAuditFilter = state.auditFilter || {};
    var auditFilter = {
      q: prevAuditFilter.q || '',
      actor: prevAuditFilter.actor || '',
      action: prevAuditFilter.action || '',
      from: prevAuditFilter.from || '',
      to: prevAuditFilter.to || '',
      page: prevAuditFilter.page > 0 ? prevAuditFilter.page : 1,
      size: [20, 50, 100].indexOf(prevAuditFilter.size) >= 0 ? prevAuditFilter.size : 20
    };
    state.auditFilter = auditFilter;
    try {
      var results = await Promise.all([api('/api/admin/users'), api('/api/admin/bots').catch(function () { return { bots: [] }; })]);
      usersData = results[0].users || [];
      bots = results[1].bots || [];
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
    var commonAuditActions = ['login_success', 'login_failed', 'logout', 'password_changed', 'setup_completed', 'user_created', 'user_updated', 'user_deleted', 'bot_updated', 'test_message_sent', 'sendkey_created', 'sendkey_deleted', 'keyword_created', 'schedule_created', 'settings_updated', 'ai_settings_updated', 'config_exported', 'config_imported', 'audit_exported'];
    var actorDatalist = usersData.map(function (u) { return '<option value="' + esc(u.username) + '"></option>'; }).join('');
    var actionDatalist = commonAuditActions.map(function (a) { return '<option value="' + esc(a) + '"></option>'; }).join('');

    view.innerHTML =
      '<div class="page-head"><div><h1>用户管理</h1><p>只有这里授权的账号才能登录。管理员可以配置系统，成员可以推送和查看消息记录。</p></div>' +
      '<div class="page-actions"><button class="btn btn-primary" type="button" id="user-add-btn">' + icon('plus', 16) + '添加账号</button></div></div>' +
      '<div class="card"><div class="table-wrap"><table><thead><tr><th>用户名</th><th>角色</th><th>状态</th><th>两步验证</th><th>可访问机器人</th><th>最近登录</th><th>操作</th></tr></thead><tbody>' + userRows + '</tbody></table></div></div>' +
      '<div class="card"><div class="card-head"><div><h3 class="card-title">登录与操作审计</h3><p class="card-sub" id="audit-summary">可按关键词、账号、动作与日期筛选，支持分页浏览与导出 CSV（最多 10000 条）。</p></div>' +
      '<div class="flex gap-8 wrap"><button class="btn btn-ghost btn-sm" type="button" id="audit-export">' + icon('external', 14) + '导出 CSV</button><button class="btn btn-ghost btn-sm" type="button" id="audit-refresh">' + icon('refresh', 14) + '刷新</button></div></div>' +
      '<form id="audit-filter" class="filter-bar" role="search">' +
      '<div class="filter-row filter-row-main"><div class="search-box">' + icon('search', 16).replace('class="icon"', 'class="icon search-icon"') + '<input class="input" id="audit-q" placeholder="搜索详情、账号、动作或 IP…" value="' + esc(auditFilter.q) + '"></div></div>' +
      '<div class="filter-grid audit-filter-grid">' +
      '<input class="input" id="audit-actor" list="audit-actor-list" placeholder="账号，例如 admin" value="' + esc(auditFilter.actor) + '" aria-label="按账号筛选">' +
      '<input class="input" id="audit-action" list="audit-action-list" placeholder="动作，例如 login_failed" value="' + esc(auditFilter.action) + '" aria-label="按动作筛选">' +
      '<div class="date-range"><input class="input date-input" type="date" id="audit-from" aria-label="开始日期" value="' + esc(auditFilter.from) + '"><span class="muted small">至</span><input class="input date-input" type="date" id="audit-to" aria-label="结束日期" value="' + esc(auditFilter.to) + '"></div>' +
      '<div class="filter-actions"><button class="btn btn-soft btn-sm" type="submit">' + icon('search', 14) + '查询</button><button class="btn btn-ghost btn-sm" type="button" id="audit-clear">重置</button></div>' +
      '</div>' +
      '<datalist id="audit-actor-list">' + actorDatalist + '</datalist><datalist id="audit-action-list">' + actionDatalist + '</datalist>' +
      '</form>' +
      '<div id="audit-area">' + loadingHTML() + '</div>' +
      '<div class="pagination" id="audit-pagination"></div></div>';

    document.getElementById('user-add-btn').addEventListener('click', function () { openUserModal(isAdmin, bots); });

    // 读回审计筛选表单，保证刷新、翻页与导出都使用同一组条件。
    function readAuditFilters() {
      auditFilter.q = document.getElementById('audit-q').value.trim();
      auditFilter.actor = document.getElementById('audit-actor').value.trim();
      auditFilter.action = document.getElementById('audit-action').value.trim();
      auditFilter.from = document.getElementById('audit-from').value;
      auditFilter.to = document.getElementById('audit-to').value;
    }
    function buildAuditParams(includePaging) {
      var params = new URLSearchParams();
      if (includePaging) {
        params.set('page', String(auditFilter.page));
        params.set('size', String(auditFilter.size));
      }
      if (auditFilter.q) params.set('q', auditFilter.q);
      if (auditFilter.actor) params.set('actor', auditFilter.actor);
      if (auditFilter.action) params.set('action', auditFilter.action);
      if (auditFilter.from) params.set('from', auditFilter.from);
      if (auditFilter.to) params.set('to', auditFilter.to);
      return params.toString();
    }
    function auditSizeOptionsHtml() {
      return [20, 50, 100].map(function (n) {
        return '<option value="' + n + '"' + (auditFilter.size === n ? ' selected' : '') + '>' + n + ' 条/页</option>';
      }).join('');
    }
    // 只刷新审计列表与分页区，避免翻页/查询时整页重载导致筛选输入丢失。
    async function loadAudit(silent) {
      var area = document.getElementById('audit-area');
      var pag = document.getElementById('audit-pagination');
      if (!area || !pag) return;
      if (!silent) area.innerHTML = loadingHTML();
      try {
        var data = await api('/api/admin/audit?' + buildAuditParams(true));
        var logs = data.logs || [];
        var total = data.total || 0;
        if (data.size) auditFilter.size = data.size;
        var pages = Math.max(1, Math.ceil(total / auditFilter.size));
        if (auditFilter.page > pages) { auditFilter.page = pages; return loadAudit(silent); }
        var summary = document.getElementById('audit-summary');
        if (summary) summary.textContent = '共 ' + fmtNum(total) + ' 条记录' + (total ? '，当前第 ' + auditFilter.page + ' / ' + pages + ' 页' : '') + '；可按关键词、账号、动作与日期筛选，支持导出 CSV（最多 10000 条）。';
        if (logs.length === 0) {
          area.innerHTML = '<div class="empty-state"><div class="empty-icon">' + icon('inbox', 22) + '</div><h3>没有找到审计记录</h3><p>换个关键词、账号、动作或日期再试试。</p></div>';
        } else {
          area.innerHTML = '<div class="table-wrap"><table><thead><tr><th>时间</th><th>账号</th><th>动作</th><th>详情</th><th>IP</th></tr></thead><tbody>' +
            logs.map(function (a) {
              return '<tr><td class="td-muted td-nowrap">' + esc(fmtShort(a.created_at)) + '</td><td>' + esc(a.actor || '—') + '</td><td class="mono small">' + esc(a.action) + '</td><td>' + esc(a.detail || '—') + '</td><td class="td-muted mono small">' + esc(a.ip || '—') + '</td></tr>';
            }).join('') + '</tbody></table></div>';
        }
        pag.innerHTML = '<div class="pagination-info"><span>共 ' + fmtNum(total) + ' 条 · 第 ' + auditFilter.page + ' / ' + pages + ' 页</span>' +
          '<label class="pagination-size">每页 <select class="select" id="audit-size" aria-label="每页条数">' + auditSizeOptionsHtml() + '</select></label></div>' +
          '<div class="pagination-btns"><button class="btn btn-ghost btn-sm" type="button" id="audit-prev"' + (auditFilter.page <= 1 ? ' disabled' : '') + '>' + icon('arrowLeft', 14) + '上一页</button>' +
          '<button class="btn btn-ghost btn-sm" type="button" id="audit-next"' + (auditFilter.page >= pages ? ' disabled' : '') + '>下一页' + icon('arrowRight', 14) + '</button></div>';
        var prevBtn = document.getElementById('audit-prev');
        var nextBtn = document.getElementById('audit-next');
        if (prevBtn) prevBtn.addEventListener('click', function () { if (auditFilter.page > 1) { auditFilter.page -= 1; loadAudit(); } });
        if (nextBtn) nextBtn.addEventListener('click', function () { if (auditFilter.page < pages) { auditFilter.page += 1; loadAudit(); } });
        var sizeEl = document.getElementById('audit-size');
        if (sizeEl) sizeEl.addEventListener('change', function () {
          auditFilter.size = parseInt(sizeEl.value, 10) || 20;
          auditFilter.page = 1;
          loadAudit();
        });
      } catch (e) {
        area.innerHTML = errorHTML(e.message);
        pag.innerHTML = '';
      }
    }
    document.getElementById('audit-filter').addEventListener('submit', function (e) {
      e.preventDefault();
      readAuditFilters();
      auditFilter.page = 1;
      loadAudit();
    });
    document.getElementById('audit-clear').addEventListener('click', function () {
      auditFilter.q = ''; auditFilter.actor = ''; auditFilter.action = ''; auditFilter.from = ''; auditFilter.to = '';
      auditFilter.page = 1;
      document.getElementById('audit-q').value = '';
      document.getElementById('audit-actor').value = '';
      document.getElementById('audit-action').value = '';
      document.getElementById('audit-from').value = '';
      document.getElementById('audit-to').value = '';
      loadAudit();
    });
    document.getElementById('audit-refresh').addEventListener('click', function () { readAuditFilters(); loadAudit(true); });
    document.getElementById('audit-export').addEventListener('click', function () {
      readAuditFilters();
      var qs = buildAuditParams(false);
      window.location.href = '/api/admin/audit/export' + (qs ? '?' + qs : '');
    });
    loadAudit();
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

    var SETTINGS_TABS = [
      { id: 'appearance', icon: 'palette', title: '外观与配色', desc: '选择预设配色或自定义主色与渐变辅助色，设置保存在当前浏览器并同步到登录页。' },
      { id: 'security', icon: 'key', title: '登录与验证', desc: '登录人机验证、两步验证与当前账号密码。' },
      { id: 'sessions', icon: 'shield', title: '登录会话', desc: '查看当前有效登录会话，并将可疑设备踢下线。' },
      { id: 'ai', icon: 'wizard', title: 'AI 辅助', desc: '配置 OpenAI 兼容接口、调用上限并查看最近用量。' },
      { id: 'storage', icon: 'monitor', title: '服务器与存储', desc: '企业可信 IP、媒体文件清理与消息保留策略。' },
      { id: 'backup', icon: 'lock', title: '备份与迁移', desc: '加密导出与导入机器人、规则与系统设置。' },
      { id: 'about', icon: 'info', title: '关于', desc: '程序版本、站点地址、运行模式与开源仓库。' }
    ];
    var savedTab = state.settingsTab || 'appearance';
    var activeTab = SETTINGS_TABS.some(function (t) { return t.id === savedTab; }) ? savedTab : 'appearance';
    state.settingsTab = activeTab;

    var appearanceCard = '<div class="card"><div class="card-head"><div><h3 class="card-title">外观与配色</h3><p class="card-sub">选择预设配色，或自定义主色与渐变辅助色。设置保存在当前浏览器里，登录页会同步使用。</p></div>' +
      '<button class="btn btn-soft btn-sm" type="button" data-open-theme>' + icon('palette', 15) + '打开外观与配色</button></div>' +
      '<div class="theme-preview"><span class="theme-preview-strip" aria-hidden="true"></span><button class="btn btn-primary btn-sm" type="button" tabindex="-1">主按钮预览</button><span class="badge accent">标签</span></div></div>';
    var captchaCard = '<div class="card"><div class="card-head"><div><h3 class="card-title">登录人机验证（阿里云 ESA AI 验证码）</h3><p class="card-sub">登录页会加载「一点即过」验证码；身份标和场景 ID 可在 ESA 控制台「AI 验证码」配置页找到。保存后下次打开登录页生效。</p></div></div>' +
      '<div class="field"><label>是否启用 ESA AI 验证</label><label class="switch"><input type="checkbox" id="set-captcha-enabled"' + (cfg.captcha_enabled !== false ? ' checked' : '') + '><span class="switch-track"></span><span>启用登录人机验证（推荐生产环境开启）</span></label></div>' +
      '<div class="callout warn mb-12" id="set-captcha-off-hint"' + (cfg.captcha_enabled === false ? '' : ' hidden') + '>' + icon('warning', 17) + '<div><strong>人机验证已关闭。</strong> 登录页当前不要求阿里云 ESA 验证，自动化测试工具可以直接用账号密码登录；此开关只有已登录管理员能在后台修改，关闭期间仍保留密码校验与登录失败限流。仅建议测试期间关闭，正式上线前请重新开启。</div></div>' +
      '<div class="form-grid"><div class="field"><label for="set-prefix">身份标 prefix</label><input class="input mono" id="set-prefix" value="' + esc(cfg.captcha_prefix || '') + '" placeholder="例如 esa-xxxxxxxx"></div>' +
      '<div class="field"><label for="set-scene">场景 ID</label><input class="input mono" id="set-scene" value="' + esc(cfg.captcha_scene_id || '') + '" placeholder="例如 xxxxxxxx"></div></div>' +
      '<div class="field" style="max-width:220px"><label for="set-region">地域</label><select class="select" id="set-region"><option value="cn"' + (cfg.captcha_region === 'cn' ? ' selected' : '') + '>中国内地（cn）</option><option value="sgp"' + (cfg.captcha_region === 'sgp' ? ' selected' : '') + '>新加坡（sgp）</option></select></div>' +
      '<div class="callout">' + icon('info', 17) + '<div>ESA 规则里「需验签的接口」要填 <span class="mono">' + esc((cfg.base_url || '').replace(/^https?:\/\//, '')) + '/login</span>，请求方法选 POST，并开启「拦截空 Token 请求」。登录页面地址是 <span class="mono">/signin</span>，故意不和 <span class="mono">/login</span> 相同，避免页面本身被拦截。</div></div>' +
      '<div class="form-actions mt-16"><button class="btn btn-primary" type="button" id="set-save-captcha">保存验证码配置</button></div></div>';
    var totpCard = '<div class="card" id="totp-card"><div class="card-head"><div><h3 class="card-title">两步验证（TOTP 动态验证码）</h3><p class="card-sub">开启后，登录时除账号密码外还需输入身份验证器（Google Authenticator、Microsoft Authenticator 等）生成的 6 位动态码，并提供 10 个一次性恢复码。</p></div><div>' + (cfg.totp_enabled ? '<span class="badge ok">已开启</span>' : '<span class="badge">未开启</span>') + '</div></div>' +
      (cfg.totp_enabled
        ? '<p class="hint">开启时间：' + esc(cfg.totp_enabled_at ? fmtTime(cfg.totp_enabled_at) : '—') + '。如需更换验证器，请先关闭后重新开启。</p>' +
          '<div class="form-grid"><div class="field"><label for="totp-pass">当前密码</label><input class="input" id="totp-pass" type="password" autocomplete="current-password"></div>' +
          '<div class="field"><label for="totp-code-current">动态验证码 / 恢复码</label><input class="input" id="totp-code-current" inputmode="numeric" autocomplete="one-time-code" placeholder="6 位动态码或一次性恢复码"></div></div>' +
          '<div class="form-actions"><button class="btn btn-primary" type="button" id="totp-regen-btn">' + icon('refresh', 15) + '重新生成恢复码</button><button class="btn btn-danger" type="button" id="totp-disable-btn">关闭两步验证</button></div>'
        : '<p class="hint">身份验证器支持手动输入密钥或粘贴下方 otpauth 链接添加账号。</p><button class="btn btn-primary" type="button" id="totp-setup-btn">' + icon('shield', 15) + '开启两步验证</button><div id="totp-setup-box" class="mt-12"></div>') +
      (state.totpRecoveryCodes && state.totpRecoveryCodes.length
        ? '<div class="secret-box"><div class="secret-label"><span>一次性恢复码（请立即妥善保存；每个只能使用一次）</span><div class="flex gap-8"><button class="btn btn-ghost btn-sm" type="button" data-copy="' + esc(state.totpRecoveryCodes.join('\n')) + '">' + icon('copy', 13) + '复制全部</button><button class="btn btn-ghost btn-sm" type="button" id="totp-clear-codes">我已保存，关闭显示</button></div></div><div class="secret-value">' + esc(state.totpRecoveryCodes.join('    ')) + '</div></div>'
        : '') +
      '<div id="totp-action-result" class="mt-12"></div></div>';
    var passwordCard = '<div class="card"><div class="card-head"><div><h3 class="card-title">修改我的密码</h3><p class="card-sub">修改成功后，你在其他设备上的登录会话会全部失效。</p></div></div>' +
      '<div class="form-grid"><div class="field"><label for="set-cur-pass">当前密码</label><input class="input" id="set-cur-pass" type="password" autocomplete="current-password"></div>' +
      '<div class="field"><label for="set-new-pass">新密码</label><input class="input" id="set-new-pass" type="password" autocomplete="new-password" placeholder="至少 10 位，包含两类字符"></div></div>' +
      '<div class="field" style="max-width:360px"><label for="set-new-pass2">确认新密码</label><input class="input" id="set-new-pass2" type="password" autocomplete="new-password"></div>' +
      '<div id="set-pass-msg" class="form-error" role="alert"><span id="set-pass-msg-text"></span></div>' +
      '<div class="form-actions"><button class="btn btn-primary" type="button" id="set-change-pass">修改密码</button></div></div>';
    var sessionsCard = '<div class="card"><div class="card-head"><div><h3 class="card-title">登录会话管理</h3><p class="card-sub">如果怀疑账号在其它设备登录，可以在这里把可疑会话踢下线；当前正在使用的会话不能在这里踢出。</p></div><button class="btn btn-ghost btn-sm" type="button" id="set-refresh-sessions">' + icon('refresh', 14) + '刷新</button></div>' + sessionsHTML + '</div>';
    var ipCard = '<div class="card"><div class="card-head"><div><h3 class="card-title">服务器公网 IP</h3><p class="card-sub">用于提示你加入企业微信应用的「企业可信 IP」。</p></div></div>' +
      '<div class="field"><label for="set-ip">公网 IP</label><div class="copy-row"><input class="input mono" id="set-ip" value="' + esc(cfg.server_public_ip || '') + '" placeholder="例如 1.2.3.4"><button class="btn btn-ghost" type="button" id="set-detect-ip">' + icon('refresh', 15) + '自动探测</button><button class="btn btn-primary" type="button" id="set-save-ip">保存 IP</button></div></div></div>';
    var mediaCard = storage ? '<div class="card"><div class="card-head"><div><h3 class="card-title">媒体存储治理</h3><p class="card-sub">图片、语音、视频与文件保存在服务器媒体目录；可手动清理指定天数前的媒体并回收无引用文件（消息文本仍保留）。</p></div></div>' +
      '<div class="detail-grid"><div class="detail-label">磁盘占用</div><div class="detail-value">' + fmtBytes(storage.disk_bytes || 0) + '（' + (storage.disk_files || 0) + ' 个文件）</div>' +
      '<div class="detail-label">媒体记录</div><div class="detail-value">' + (storage.record_count || 0) + ' 条 · ' + fmtBytes(storage.record_bytes || 0) + '</div>' +
      '<div class="detail-label">单文件上限</div><div class="detail-value">图片 ' + fmtBytes(storage.max_image_bytes || 0) + ' · 语音/视频/文件 ' + fmtBytes(storage.max_file_bytes || 0) + '</div>' +
      '<div class="detail-label">容量 / 保留策略</div><div class="detail-value">' + ((storage.storage_max_mb || 0) > 0 ? storage.storage_max_mb + ' MB 上限' : '不限制容量') + ' · ' + ((storage.retention_days || 0) > 0 ? '自动保留 ' + storage.retention_days + ' 天' : '永久保留') + '</div></div>' +
      '<div class="field" style="max-width:420px;margin-top:12px"><label for="set-media-days">清理多少天前的媒体</label><div class="copy-row"><input class="input" id="set-media-days" type="number" min="1" max="3650" value="' + (storage.retention_days || 30) + '"><button class="btn btn-soft" type="button" id="set-media-cleanup">' + icon('trash', 15) + '立即清理</button></div></div></div>' : '';
    var msgCleanupCard = '<div class="card"><div class="card-head"><div><h3 class="card-title">消息保留与清理</h3><p class="card-sub">手动清理指定天数前的消息记录及关联媒体、定时任务执行记录；删除后不可恢复。自动保留期由环境变量 MESSAGE_RETENTION_DAYS / AUDIT_RETENTION_DAYS 控制（当前：消息 ' + ((cfg.message_retention_days || 0) > 0 ? cfg.message_retention_days + ' 天' : '永久保留') + '，审计 ' + ((cfg.audit_retention_days || 0) > 0 ? cfg.audit_retention_days + ' 天' : '永久保留') + '）。</p></div></div>' +
      '<div class="field" style="max-width:440px"><label for="set-msg-days">清理多少天前的消息</label><div class="copy-row"><input class="input" id="set-msg-days" type="number" min="1" max="3650" value="' + (cfg.message_retention_days || 90) + '"><button class="btn btn-danger" type="button" id="set-msg-cleanup">' + icon('trash', 15) + '立即清理消息</button></div></div></div>';
    var backupCard = '<div class="card"><div class="card-head"><div><h3 class="card-title">配置备份与迁移（加密导出 / 导入）</h3><p class="card-sub">导出文件包含机器人凭据、回调凭据、webhook 密钥、关键词规则、推送令牌哈希、定时发送计划、API Token、AI 非敏感设置与规则 AI 配置（均不包含 AI API Key）以及系统设置；不包含登录账号、消息记录和媒体文件。文件由导出密码加密，请妥善保管密码。</p></div></div>' +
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
      '<div id="set-import-preview-box" class="mt-12"></div></div>';
    var versionLabel = String(cfg.version || '—').replace(/^v/i, '');
    var aboutCard = '<div class="card"><div class="card-head"><div><h3 class="card-title">关于</h3><p class="card-sub">版本号随源码与镜像内置，latest 始终指向最新构建；版本号用于区分细节调整、功能升级与架构调整。</p></div></div>' +
      '<div class="detail-grid"><div class="detail-label">版本</div><div class="detail-value"><span class="badge accent mono">v' + esc(versionLabel) + '</span></div>' +
      '<div class="detail-label">镜像标签</div><div class="detail-value mono">latest / v' + esc(versionLabel) + '</div>' +
      '<div class="detail-label">当前站点</div><div class="detail-value mono">' + esc(cfg.base_url || '—') + '</div>' +
      '<div class="detail-label">运行模式</div><div class="detail-value">' + (cfg.dev_mode ? '开发测试（DEV_MODE=1）' : '生产') + '</div>' +
      '<div class="detail-label">开源仓库</div><div class="detail-value"><a class="about-repo-link" href="https://github.com/HI406/wecom-notice" target="_blank" rel="noopener noreferrer">' + icon('github', 16) + '<span>github.com/HI406/wecom-notice</span>' + icon('external', 14) + '</a></div></div></div>';

    var settingsPanelContent = {
      appearance: appearanceCard,
      security: captchaCard + totpCard + passwordCard,
      sessions: sessionsCard,
      ai: aiHTML,
      storage: ipCard + mediaCard + msgCleanupCard,
      backup: backupCard,
      about: aboutCard
    };
    function settingsPanelHtml(tab) {
      return '<div class="settings-panel" data-settings-panel="' + tab.id + '"' + (tab.id === activeTab ? '' : ' hidden') + '>' +
        '<div class="settings-panel-head"><span class="settings-panel-icon">' + icon(tab.icon, 18) + '</span><div><h2>' + esc(tab.title) + '</h2><p>' + esc(tab.desc) + '</p></div></div>' +
        (settingsPanelContent[tab.id] || '') +
        '</div>';
    }
    var settingsNavHtml = '<div class="page-head settings-page-head"><div><h1>系统设置</h1><p>按分类管理外观、登录安全、AI、存储与备份等设置；点击左侧分类，只显示对应设置。</p></div></div>' +
      '<div class="card settings-nav-card"><div class="card-head"><div><h3 class="card-title">设置分类</h3><p class="card-sub">选择分类查看对应设置。</p></div></div>' +
      '<nav class="int-progress settings-nav" aria-label="设置分类">' +
      SETTINGS_TABS.map(function (t) {
        var active = t.id === activeTab;
        return '<div class="int-progress-step' + (active ? ' is-current' : '') + '" data-settings-step="' + t.id + '"><button type="button" class="int-progress-btn" data-settings-tab="' + t.id + '"' + (active ? ' aria-current="page"' : '') + '><span class="int-progress-num" aria-hidden="true">' + icon(t.icon, 14) + '</span><span class="int-progress-label">' + esc(t.title) + '</span><span class="settings-nav-arrow" aria-hidden="true">' + icon('arrowRight', 13) + '</span></button></div>';
      }).join('') +
      '</nav><p class="settings-nav-note">' + icon('info', 14) + '<span>保存后会自动刷新当前分类；主题配色仅保存在当前浏览器。</span></p></div>';
    var devModeCallout = cfg.dev_mode ? '<div class="callout warn settings-dev-warning">' + icon('warning', 17) + '<div><strong>DEV_MODE 已开启。</strong> 这是给本地开发测试用的，会跳过真实人机验证并开放回调模拟器。生产环境请务必在 .env 中移除或设为 0，然后重启容器。</div></div>' : '';

    view.innerHTML = '<div class="settings-layout"><div class="settings-side">' + settingsNavHtml + '</div>' +
      '<div class="settings-main" id="settings-main">' + devModeCallout + SETTINGS_TABS.map(settingsPanelHtml).join('') + '</div></div>';

    // 分类切换：沿用向导步骤条外观，只显示当前分类对应卡片。
    function activateSettingsTab(id, scrollToPanel) {
      if (!SETTINGS_TABS.some(function (t) { return t.id === id; })) id = 'appearance';
      state.settingsTab = id;
      view.querySelectorAll('[data-settings-tab]').forEach(function (btn) {
        var on = btn.getAttribute('data-settings-tab') === id;
        var step = btn.closest ? btn.closest('.int-progress-step') : null;
        if (step) step.classList.toggle('is-current', on);
        if (on) btn.setAttribute('aria-current', 'page'); else btn.removeAttribute('aria-current');
      });
      view.querySelectorAll('[data-settings-panel]').forEach(function (panel) {
        panel.hidden = panel.getAttribute('data-settings-panel') !== id;
      });
      if (scrollToPanel && window.matchMedia('(max-width: 1100px)').matches) {
        var main = document.getElementById('settings-main');
        if (main) main.scrollIntoView({ behavior: 'smooth', block: 'start' });
      }
    }
    view.querySelectorAll('[data-settings-tab]').forEach(function (btn) {
      btn.addEventListener('click', function () { activateSettingsTab(btn.getAttribute('data-settings-tab'), true); });
    });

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
              updateUserMenuTotpState(true);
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
          updateUserMenuTotpState(false);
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
    // 点击账号菜单以外的区域时收起左下角账号菜单。
    var openUserMenu = document.getElementById('user-menu');
    if (openUserMenu && !openUserMenu.hidden) {
      var userMenuWrap = document.getElementById('user-menu-wrap');
      if (userMenuWrap && !userMenuWrap.contains(e.target)) {
        openUserMenu.hidden = true;
        var menuToggle = document.getElementById('user-menu-btn');
        if (menuToggle) menuToggle.setAttribute('aria-expanded', 'false');
      }
    }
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

  // 按 Escape 收起左下角账号菜单，并把焦点还给菜单触发按钮。
  document.addEventListener('keydown', function (e) {
    if (e.key !== 'Escape') return;
    var menu = document.getElementById('user-menu');
    if (!menu || menu.hidden) return;
    menu.hidden = true;
    var trigger = document.getElementById('user-menu-btn');
    if (trigger) { trigger.setAttribute('aria-expanded', 'false'); trigger.focus(); }
  });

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
