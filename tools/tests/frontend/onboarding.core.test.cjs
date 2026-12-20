const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const C = require('../../../web/static/onboarding.core.js');

test('配置名称：去首尾空白、中文按字符计数、空值与超长不通过', () => {
  assert.deepEqual(C.validateDisplayName('  内部通知  '), { ok: true, value: '内部通知', message: '' });
  assert.equal(C.validateDisplayName('   ').ok, false);
  assert.equal(C.validateDisplayName('应'.repeat(40)).ok, true);
  assert.equal(C.validateDisplayName('应'.repeat(41)).ok, false);
  assert.equal(C.validateDisplayName('😀'.repeat(40)).ok, true);
  assert.equal(C.validateDisplayName('😀'.repeat(41)).ok, false);
});

test('推送路径自动避让：规范化、保留字、已有路径和长名称安全截断', () => {
  assert.equal(C.suggestRoute('Ops Alerts', []), 'ops-alerts');
  assert.equal(C.suggestRoute('SMS 通知', ['sms','sms-2']), 'sms-3');
  assert.equal(C.suggestRoute('API请求', ['api']), 'api-2');
  assert.equal(C.suggestRoute('内部通知', []), 'my-app');
  assert.equal(C.suggestRoute('内部通知', ['my-app']), 'my-app-2');
  assert.equal(C.suggestRoute('Café 提醒', []), 'cafe');
  const long=C.suggestRoute('a'.repeat(60),['a'.repeat(24)]);
  assert.ok(long.length<=32); assert.match(long,/^[a-z0-9_-]+$/); assert.ok(long.endsWith('-2'));
});

test('企业 ID、AgentId、Secret 校验拒绝空值、错误格式，保留合法值', () => {
  assert.deepEqual(C.validateCorpID('  ww1234567890abcdef '), { ok:true, value:'ww1234567890abcdef', message:'' });
  assert.equal(C.validateCorpID('wx123456789').ok, false);
  assert.equal(C.validateCorpID('corp1234567890').ok, false);
  assert.equal(C.validateCorpID('').ok, false);
  assert.deepEqual(C.validateAgentId(' 1000002 '), { ok:true, value:1000002, message:'' });
  for (const bad of ['', '0', '-1', '1.5', '12abc', '9007199254740992']) assert.equal(C.validateAgentId(bad).ok,false,bad);
  assert.deepEqual(C.validateCorpSecret('  abc_123-xyz  '), { ok:true, value:'abc_123-xyz', message:'' });
  assert.equal(C.validateCorpSecret('   ').ok, false);
});

test('建档请求只包含必要字段：数字 AgentId、自动路径、使用后端安全默认值，缺失信息不会发出请求', () => {
  const bots=[{route_suffix:'notify'},{route_suffix:'ops'}];
  const payload=C.buildCreatePayload({name:'Ops 提醒',corpid:'ww1234567890abcdef',agentid:'1000002',secret:' s3cr3t '},C.routesOf(bots));
  assert.deepEqual(payload,{name:'Ops 提醒',route_suffix:'ops-2',corpid:'ww1234567890abcdef',agentid:1000002,corpsecret:'s3cr3t'});
  assert.deepEqual(Object.keys(payload).sort(),['agentid','corpid','corpsecret','name','route_suffix']);
  assert.throws(()=>C.buildCreatePayload({name:'运维',corpid:'',agentid:'1000002',secret:'x'},[]),/企业 ID/);
  assert.throws(()=>C.buildCreatePayload({name:'运维',corpid:'ww1234567890abcdef',agentid:'1000002',secret:''},[]),/Secret/);
});

test('添加机器人并入同一个配置向导：按钮进入建档，保存后交接到现有验证步骤，高级编辑仍保留', () => {
  const root=path.resolve(__dirname,'../../..');
  const app=fs.readFileSync(path.join(root,'web/static/app.js'),'utf8');
  assert.ok(app.includes("document.getElementById('bots-add').addEventListener('click', function () { navigate('/setup-wizard?new=1'); });"));
  assert.ok(app.includes("if (!bot) { navigate('/setup-wizard?new=1'); return; }"));
  assert.ok(app.includes("if (queryParam('new') === '1')"));
  assert.ok(app.includes('sessionStorage.setItem(\'wn_wizard_step_bot_\' + id, \'3\')'));
  assert.ok(app.includes("navigate('/setup-wizard?bot=' + encodeURIComponent(String(id)))"));
  const builder=fs.readFileSync(path.join(root,'tools/ops/build_frontend.py'),'utf8'); assert.ok(builder.includes('onboarding.core.js'));
  assert.ok(app.includes('只用于在本平台区分不同应用，不一定等于手机微信里显示的会话名'));
});
