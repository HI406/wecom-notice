/* 自动回复页与规则向导：把“收到消息 → 匹配规则 → 自动回复”的过程讲清楚，并用一次一步的向导替代长表单。 */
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
