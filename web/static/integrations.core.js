/* 消息中转站 · 通知接入核心（无 DOM；浏览器与 Node 测试共用同一份）。
 * 负责请求构造、输入校验、发送结果与投递证据判定；界面不自行拼接另一套协议。 */
(function (root, factory) {
  var api = factory();
  if (typeof module === 'object' && module.exports) module.exports = api;
  if (root) root.WCIntegrationCore = api;
})(typeof window !== 'undefined' ? window : (typeof globalThis !== 'undefined' ? globalThis : null), function () {
  'use strict';

  var MAX_TEXT_BYTES = 2048;
  var MAX_MARKDOWN_BYTES = 4096;
  var PUSH_METHODS = ['POST', 'GET'];
  var PUSH_MSG_TYPES = ['text', 'markdown', 'image', 'textcard'];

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

  function normalizePushMethod(method) {
    return String(method || 'POST').toUpperCase() === 'GET' ? 'GET' : 'POST';
  }

  function normalizePushMsgType(type) {
    var value = String(type || 'text').toLowerCase();
    return PUSH_MSG_TYPES.indexOf(value) >= 0 ? value : 'text';
  }

  function firstValue(obj, keys, fallback) {
    obj = obj || {};
    for (var i = 0; i < keys.length; i++) {
      if (obj[keys[i]] !== undefined && obj[keys[i]] !== null) return obj[keys[i]];
    }
    return fallback === undefined ? '' : fallback;
  }

  // 兼容旧调用：第三参既可传纯文本，也可传包含 method/msgType/字段的对象。
  function pushOptions(message, opts) {
    var base = opts && typeof opts === 'object' ? opts : {};
    if (message && typeof message === 'object') {
      var merged = {};
      Object.keys(message).forEach(function (k) { merged[k] = message[k]; });
      Object.keys(base).forEach(function (k) { merged[k] = base[k]; });
      return merged;
    }
    var out = {};
    Object.keys(base).forEach(function (k) { out[k] = base[k]; });
    if (message !== undefined && message !== null) out.message = String(message);
    return out;
  }

  function buildPushPayload(sendkey, message) {
    return { sendkey: String(sendkey), msg: String(message), msg_type: 'text' };
  }

  // 按消息类型组装推送参数（POST 写入 JSON 体，GET 拼到查询串）。
  function buildPushParams(sendkey, message, opts) {
    var o = pushOptions(message, opts);
    var msgType = normalizePushMsgType(firstValue(o, ['msgType', 'msg_type'], 'text'));
    var key = String(sendkey === undefined || sendkey === null ? '' : sendkey);
    var params;
    if (msgType === 'text') {
      params = buildPushPayload(key, firstValue(o, ['message', 'msg'], ''));
    } else if (msgType === 'markdown') {
      params = { sendkey: key, msg: String(firstValue(o, ['message', 'msg'], '')), msg_type: 'markdown' };
    } else if (msgType === 'image') {
      params = { sendkey: key, msg_type: 'image' };
      var imageUrl = String(firstValue(o, ['imageUrl', 'image_url'], '')).trim();
      var imageBase64 = String(firstValue(o, ['imageBase64', 'image_base64'], '')).trim();
      if (imageUrl) params.image_url = imageUrl;
      if (imageBase64) params.image_base64 = imageBase64;
    } else {
      params = { sendkey: key, msg_type: 'textcard' };
      var title = String(firstValue(o, ['cardTitle', 'title'], '')).trim();
      var desc = String(firstValue(o, ['cardDesc', 'description'], '')).trim();
      var cardUrl = String(firstValue(o, ['cardUrl', 'url'], '')).trim();
      var btn = String(firstValue(o, ['cardBtn', 'btntxt'], '')).trim() || '详情';
      if (title) params.title = title;
      if (desc) params.description = desc;
      if (cardUrl) params.url = cardUrl;
      params.btntxt = btn;
    }
    ['touser', 'toparty', 'totag'].forEach(function (k) {
      var v = String(firstValue(o, [k], '')).trim();
      if (v) params[k] = v;
    });
    return params;
  }

  // 将参数编码为查询串（使用 %20 而不是 +，复制到脚本/浏览器更直观）。
  function appendPushQuery(url, params) {
    var raw = String(url || '');
    var hash = '';
    var hashIndex = raw.indexOf('#');
    if (hashIndex >= 0) { hash = raw.slice(hashIndex); raw = raw.slice(0, hashIndex); }
    var parts = [];
    Object.keys(params || {}).forEach(function (k) {
      var v = params[k];
      if (v === undefined || v === null) return;
      parts.push(encodeURIComponent(k) + '=' + encodeURIComponent(String(v)));
    });
    if (!parts.length) return raw + hash;
    return raw + (raw.indexOf('?') >= 0 ? '&' : '?') + parts.join('&') + hash;
  }

  // 生成“完整推送配置”示例：POST 展示请求头与 JSON 体，GET 展示带查询参数的 URL。
  function buildPushConfig(pushUrl, sendkey, message, opts) {
    var o = pushOptions(message, opts);
    var method = normalizePushMethod(o.method);
    var payload = buildPushParams(sendkey, o);
    var baseUrl = String(pushUrl);
    if (method === 'GET') {
      var getUrl = appendPushQuery(baseUrl, payload);
      return {
        method: 'GET',
        url: getUrl,
        baseUrl: baseUrl,
        headers: {},
        payload: payload,
        query: payload,
        body: '',
        text: 'GET ' + getUrl
      };
    }
    var body = JSON.stringify(payload, null, 2);
    // 备注：sendkey / msg / msg_type 既可以放在 JSON 请求体里，也可以改用请求头
    // X-Sendkey / X-Msg / X-Msg-Type 传递（键名不区分大小写）。下面给出等价写法，
    // 方便像 Rin、Discord 这类只能在请求体里填业务字段、或只能在请求头里塞凭证的平台接入。
    var bodyWithoutKey = Object.keys(payload)
      .filter(function (k) { return k !== 'sendkey'; })
      .reduce(function (acc, k) { acc[k] = payload[k]; return acc; }, {});
    var bodyAlt = JSON.stringify(bodyWithoutKey, null, 2);
    var textAlt = 'POST ' + baseUrl + '\nContent-Type: application/json\nX-Sendkey: ' + (payload.sendkey || '') + '\n\n' + bodyAlt;
    return {
      method: 'POST',
      url: baseUrl,
      baseUrl: baseUrl,
      headers: { 'Content-Type': 'application/json' },
      payload: payload,
      query: null,
      body: body,
      text: 'POST ' + baseUrl + '\nContent-Type: application/json\n\n' + body,
      textAlt: textAlt
    };
  }

  // 校验向导中选择的消息类型与对应字段，返回规范化后的值供示例与真实测试复用。
  function validatePushMessage(type, fields) {
    var msgType = normalizePushMsgType(type);
    var f = fields || {};
    if (msgType === 'text' || msgType === 'markdown') {
      var value = String(firstValue(f, ['message', 'msg'], '')).trim();
      if (!value) return { ok: false, msgType: msgType, message: msgType === 'markdown' ? '请填写要通知的 Markdown 内容。' : '请填写要通知的内容。' };
      var bytes = utf8Length(value);
      var limit = msgType === 'markdown' ? MAX_MARKDOWN_BYTES : MAX_TEXT_BYTES;
      if (bytes > limit) return { ok: false, msgType: msgType, bytes: bytes, message: '内容太长：当前 ' + bytes + ' 字节，最多 ' + limit + ' 字节。请精简后再试。' };
      return { ok: true, msgType: msgType, value: { msgType: msgType, message: value, msg: value }, bytes: bytes };
    }
    if (msgType === 'image') {
      var imageUrl = String(firstValue(f, ['imageUrl', 'image_url'], '')).trim();
      if (!imageUrl) return { ok: false, msgType: msgType, message: '请填写图片 URL，例如 https://example.com/pic.png。' };
      var parsed;
      try { parsed = new URL(imageUrl); } catch (e) { return { ok: false, msgType: msgType, message: '图片 URL 格式不对，应以 http:// 或 https:// 开头。' }; }
      if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') return { ok: false, msgType: msgType, message: '图片 URL 只支持 http:// 或 https://。' };
      return { ok: true, msgType: msgType, value: { msgType: msgType, imageUrl: imageUrl, image_url: imageUrl } };
    }
    var title = String(firstValue(f, ['cardTitle', 'title'], '')).trim();
    var desc = String(firstValue(f, ['cardDesc', 'description'], '')).trim();
    var cardUrl = String(firstValue(f, ['cardUrl', 'url'], '')).trim();
    var btn = String(firstValue(f, ['cardBtn', 'btntxt'], '')).trim() || '详情';
    if (!title) return { ok: false, msgType: msgType, message: '请填写链接卡片标题。' };
    if (Array.from(title).length > 128) return { ok: false, msgType: msgType, message: '卡片标题最多 128 个字符，请缩短一点。' };
    if (!cardUrl) return { ok: false, msgType: msgType, message: '请填写链接卡片的跳转链接。' };
    if (!/^https?:\/\//i.test(cardUrl)) return { ok: false, msgType: msgType, message: '跳转链接必须以 http:// 或 https:// 开头。' };
    if (cardUrl.length > 2048) return { ok: false, msgType: msgType, message: '跳转链接最多 2048 个字符，请缩短一点。' };
    if (Array.from(desc).length > 512) return { ok: false, msgType: msgType, message: '卡片描述最多 512 个字符，请精简一点。' };
    if (Array.from(btn).length > 4) return { ok: false, msgType: msgType, message: '按钮文字最多 4 个字。' };
    return { ok: true, msgType: msgType, value: { msgType: msgType, cardTitle: title, title: title, cardDesc: desc, description: desc, cardUrl: cardUrl, url: cardUrl, cardBtn: btn, btntxt: btn } };
  }

  function sameOriginPath(url, origin) {
    var u = new URL(String(url), origin || 'http://localhost');
    if (u.protocol !== 'http:' && u.protocol !== 'https:') throw new Error('仅支持 HTTP(S) 推送地址');
    return u.pathname + u.search;
  }

  // 由完整配置生成真实同源请求：GET 使用拼接好查询串的路径，POST 使用紧凑 JSON 请求体。
  function buildSendRequest(pushUrl, sendkey, message, opts) {
    var cfg = buildPushConfig(pushUrl, sendkey, message, opts);
    var req = { path: sameOriginPath(cfg.url), method: cfg.method, headers: cfg.headers };
    if (cfg.method !== 'GET') req.body = JSON.stringify(cfg.payload);
    return req;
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
    MAX_TEXT_BYTES: MAX_TEXT_BYTES, MAX_MARKDOWN_BYTES: MAX_MARKDOWN_BYTES,
    PUSH_METHODS: PUSH_METHODS, PUSH_MSG_TYPES: PUSH_MSG_TYPES,
    utf8Length: utf8Length, validateMessage: validateMessage, validateKeyName: validateKeyName,
    normalizePushMethod: normalizePushMethod, normalizePushMsgType: normalizePushMsgType,
    validatePushMessage: validatePushMessage, buildPushParams: buildPushParams, appendPushQuery: appendPushQuery,
    buildPushPayload: buildPushPayload, buildPushConfig: buildPushConfig, sameOriginPath: sameOriginPath,
    buildSendRequest: buildSendRequest, classifySendResult: classifySendResult,
    classifySourceMessage: classifySourceMessage, maxMessageId: maxMessageId, newestExternalMessage: newestExternalMessage,
    validateWebhookURL: validateWebhookURL, classifyWebhookTest: classifyWebhookTest, extractPullCursor: extractPullCursor
  };
});
