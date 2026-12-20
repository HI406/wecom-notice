/* 消息中转站 · 应用建档核心（无 DOM；浏览器与 Node 测试共用同一份）。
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
