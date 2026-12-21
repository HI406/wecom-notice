'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const crypto = require('node:crypto');
const C = require('../../../web/static/integrations.core.js');

test('文本校验：空白、普通中文、UTF-8 字节上限及原文保留', () => {
  assert.equal(C.validateMessage(' \n ').ok, false);
  const normal = C.validateMessage(' 这是一条测试通知 ');
  assert.equal(normal.ok, true); assert.equal(normal.value, '这是一条测试通知'); assert.equal(normal.bytes, Buffer.byteLength(normal.value));
  const limit = 'a'.repeat(2048); assert.equal(C.validateMessage(limit).ok, true);
  const tooLong = C.validateMessage('通'.repeat(683)); assert.equal(tooLong.ok, false); assert.equal(tooLong.bytes, 2049); assert.match(tooLong.message, /2049/);
  const rawTemplate = C.validateMessage('{{nodeName}} {sender}'); assert.equal(rawTemplate.ok, true); assert.equal(rawTemplate.value, '{{nodeName}} {sender}');
});
test('密钥名称：去首尾空白、按 Unicode 字符计数', () => {
  assert.equal(C.validateKeyName('  ').ok, false);
  assert.deepEqual(C.validateKeyName('  服务器告警  '), { ok: true, value: '服务器告警' });
  assert.equal(C.validateKeyName('测'.repeat(40)).ok, true);
  assert.equal(C.validateKeyName('测'.repeat(41)).ok, false);
  assert.equal(C.validateKeyName('😀'.repeat(40)).ok, true);
});
test('同一请求构造器：预览为格式化 JSON，真实请求为紧凑 JSON，特殊字符安全转义', () => {
  const key='sk_test_abc'; const msg='第一行\n第二行 "引号" \\ 反斜杠 & <标签> {{变量}}';
  const cfg = C.buildPushConfig('https://wecom.example.com/sms?x=1', key, msg);
  assert.equal(cfg.method, 'POST'); assert.equal(cfg.headers['Content-Type'], 'application/json');
  assert.deepEqual(Object.keys(cfg.payload), ['sendkey','msg','msg_type']); assert.equal(cfg.payload.msg_type, 'text');
  assert.deepEqual(JSON.parse(cfg.body), cfg.payload); assert.equal(cfg.text, 'POST https://wecom.example.com/sms?x=1\nContent-Type: application/json\n\n'+cfg.body);
  const req=C.buildSendRequest(cfg.url,key,msg); assert.equal(req.path, '/sms?x=1'); assert.equal(req.method,'POST'); assert.equal(req.headers['Content-Type'],'application/json'); assert.deepEqual(JSON.parse(req.body), JSON.parse(cfg.body)); assert.equal(req.body.includes('\n'),false);
});
test('同源路径保留查询但不会跟随跨域 URL 发测试请求', () => { assert.equal(C.sameOriginPath('https://evil.example/steal?x=1','https://wecom.example.com'), '/steal?x=1'); assert.throws(()=>C.sameOriginPath('javascript:alert(1)')); });
test('POST/GET 与 text/markdown/image/textcard 示例及测试请求保持同一份参数', () => {
  const key = 'sk_test_abc'; const msg = '第一行\n第二行 & 测试';
  const getText = C.buildPushConfig('https://wecom.example.com/sms?x=1', key, msg, { method: 'GET' });
  assert.equal(getText.method, 'GET'); assert.deepEqual(getText.headers, {}); assert.equal(getText.body, '');
  assert.equal(getText.url, 'https://wecom.example.com/sms?x=1&sendkey=sk_test_abc&msg=' + encodeURIComponent(msg) + '&msg_type=text');
  assert.equal(getText.text, 'GET ' + getText.url);
  const getReq = C.buildSendRequest('https://wecom.example.com/sms?x=1', key, msg, { method: 'GET' });
  assert.equal(getReq.method, 'GET'); assert.equal(getReq.body, undefined);
  assert.equal(getReq.path, '/sms?x=1&sendkey=sk_test_abc&msg=' + encodeURIComponent(msg) + '&msg_type=text');
  const md = C.buildPushConfig('https://wecom.example.com/sms', key, { msgType: 'markdown', message: '**粗体**', touser: '@all' }, { method: 'POST' });
  assert.deepEqual(md.payload, { sendkey: key, msg: '**粗体**', msg_type: 'markdown', touser: '@all' });
  const img = C.buildPushConfig('https://wecom.example.com/sms', key, { msgType: 'image', imageUrl: 'https://example.com/a.png', toparty: '2' }, { method: 'GET' });
  assert.deepEqual(img.payload, { sendkey: key, msg_type: 'image', image_url: 'https://example.com/a.png', toparty: '2' });
  assert.ok(img.url.includes('image_url=https%3A%2F%2Fexample.com%2Fa.png')); assert.ok(img.url.includes('toparty=2'));
  const card = C.buildPushConfig('https://wecom.example.com/sms', key, { msgType: 'textcard', cardTitle: '告警', cardDesc: '磁盘 92%', cardUrl: 'https://example.com/detail', cardBtn: '查看', totag: '7' }, { method: 'POST' });
  assert.deepEqual(card.payload, { sendkey: key, msg_type: 'textcard', title: '告警', description: '磁盘 92%', url: 'https://example.com/detail', btntxt: '查看', totag: '7' });
  assert.deepEqual(JSON.parse(card.body), card.payload);
  assert.equal(C.validatePushMessage('markdown', { message: 'a'.repeat(4096) }).ok, true);
  assert.equal(C.validatePushMessage('markdown', { message: 'a'.repeat(4097) }).ok, false);
  assert.equal(C.validatePushMessage('text', { message: 'a'.repeat(2048) }).ok, true);
  assert.equal(C.validatePushMessage('text', { message: 'a'.repeat(2049) }).ok, false);
  assert.equal(C.validatePushMessage('image', { imageUrl: '' }).ok, false);
  assert.equal(C.validatePushMessage('image', { imageUrl: 'ftp://example.com/a.png' }).ok, false);
  assert.equal(C.validatePushMessage('image', { imageUrl: 'https://example.com/a.png' }).value.image_url, 'https://example.com/a.png');
  assert.equal(C.validatePushMessage('textcard', { title: '', url: 'https://example.com/a' }).ok, false);
  assert.equal(C.validatePushMessage('textcard', { title: '告警', url: 'javascript:alert(1)' }).ok, false);
  const cardOk = C.validatePushMessage('textcard', { title: '告警', description: '磁盘告急', url: 'https://example.com/a', btntxt: '' });
  assert.equal(cardOk.ok, true); assert.equal(cardOk.value.cardBtn, '详情');
  assert.equal(C.validatePushMessage('textcard', { title: '告警', url: 'https://example.com/a', btntxt: '查看详情吧' }).ok, false);
});
test('通知接入最后一步允许跳过实际测试并提醒未验证风险', () => {
  const src = fs.readFileSync(path.join(__dirname, '../../../web/static/integrations.js'), 'utf8');
  for (const token of ['id="int-skip-test"', 'id="int-skip-confirm"', '我了解风险，跳过测试并完成', '你正在跳过实际测试', 'p.skippedTest = true', '不会撤销已创建的通知密钥']) assert.ok(src.includes(token), '缺少跳过测试标记: ' + token);
  assert.ok(src.includes('通知发送配置已保存（未测试）') && src.includes('已跳过（未验证）') && src.includes('风险提示：跳过实际测试后'));
});
test('发送结果：只有 HTTP 2xx 且 errcode=0 才算企业微信已受理', () => {
  const ok=C.classifySendResult(200,{errcode:0,errmsg:'ok',message_id:42,bot:'sms'}); assert.equal(ok.stage,'accepted'); assert.equal(ok.ok,true); assert.equal(ok.messageId,42);
  assert.equal(C.classifySendResult(200,{errcode:0,message_id:0}).ok,true);
  assert.equal(C.classifySendResult(200,{errcode:40001,errmsg:'invalid sendkey'}).stage,'invalid_key');
  assert.equal(C.classifySendResult(401,{errcode:40001}).stage,'invalid_key');
  assert.equal(C.classifySendResult(429,{errcode:42901}).stage,'rate_limited');
  assert.equal(C.classifySendResult(404,{errcode:40003}).stage,'route_or_recipient');
  assert.equal(C.classifySendResult(200,{errcode:40003}).stage,'route_or_recipient');
  assert.equal(C.classifySendResult(200,{errcode:40002,errmsg:'内容过长'}).stage,'invalid_content'); assert.match(C.classifySendResult(200,{errcode:40002,errmsg:'内容过长'}).message,/精简/);
  assert.equal(C.classifySendResult(502,{errcode:50001}).stage,'upstream_unavailable');
  assert.equal(C.classifySendResult(200,{errcode:40004}).stage,'invalid_content');
  assert.equal(C.classifySendResult(200,{}).ok,false); assert.equal(C.classifySendResult(0,null).ok,false);
  const raw=C.classifySendResult(200,{errcode:40001,errmsg:'x'.repeat(500)}).raw; assert.ok(raw.length<=241);
  assert.equal(C.classifySendResult(200,{errcode:0,errmsg:'ok'}).messageId,null);
});
test('来源程序真实消息：只认当前应用、出站、source=api 且晚于基线；待确认与失败保留状态', () => {
  const msgs=[{id:90,direction:'out',source:'api',bot_id:1,status:'sent'},{id:99,direction:'out',source:'web',bot_id:1},{id:111,direction:'out',source:'api',bot_id:9},{id:112,direction:'in',source:'wecom',bot_id:9},{id:113,direction:'out',source:'api',bot_id:9},{id:114,direction:'out',source:'api',bot_id:9},{id:115,direction:'out',source:'api',bot_id:9,status:'failed'}];
  assert.equal(C.maxMessageId(msgs),115); assert.equal(C.maxMessageId(null),0);
  assert.equal(C.newestExternalMessage(msgs,9,111).id,115); assert.equal(C.newestExternalMessage(msgs,9,112).id,115); assert.equal(C.newestExternalMessage(msgs,9,114).id,115); assert.equal(C.newestExternalMessage(msgs,9,115),null); assert.equal(C.newestExternalMessage(msgs,1,0).id,90);
  assert.equal(C.classifySourceMessage(null).kind,'waiting');
  assert.equal(C.classifySourceMessage({status:'sent'}).sent,true);
  const failed=C.classifySourceMessage({status:'failed',error:'rejected'}); assert.equal(failed.kind,'server_received'); assert.equal(failed.sent,false); assert.equal(failed.message.error,'rejected');
  assert.equal(C.classifySourceMessage({status:'pending'}).pending,true); assert.equal(C.classifySourceMessage({status:'generating'}).pending,true);
});
test('Webhook 地址输入验证与测试结果分类不把失败当成功', () => {
  assert.equal(C.validateWebhookURL('').ok,false); assert.equal(C.validateWebhookURL('not a url').ok,false); assert.equal(C.validateWebhookURL('ftp://example.com').ok,false);
  const https=C.validateWebhookURL(' https://example.com/hook?x=1 '); assert.equal(https.ok,true); assert.equal(https.value,'https://example.com/hook?x=1'); assert.equal(https.https,true); assert.equal(https.local,false);
  assert.equal(C.validateWebhookURL('http://127.0.0.1:8080/x').local,true); assert.equal(C.validateWebhookURL('http://localhost/x').local,true); assert.equal(C.validateWebhookURL('http://192.0.2.10/hook').local,false);
  assert.equal(C.classifyWebhookTest(200,{ok:true,status_code:200}).kind,'delivered'); assert.equal(C.classifyWebhookTest(200,{ok:true,status_code:204}).kind,'delivered');
  assert.equal(C.classifyWebhookTest(200,{ok:false,status_code:401}).kind,'rejected');
  const badSign=C.classifyWebhookTest(200,{ok:true,status_code:401}).kind; assert.equal(badSign,'rejected');
  assert.equal(C.classifyWebhookTest(200,{ok:false,error:'dial tcp: timeout'}).kind,'unreachable'); assert.equal(C.classifyWebhookTest(200,{ok:true,status_code:200}).statusCode,200);
});
test('只读拉取结果解析安全处理空对象与多页游标', () => { assert.deepEqual(C.extractPullCursor(null),{messages:[],nextAfterId:0,hasMore:false}); assert.deepEqual(C.extractPullCursor({messages:[{id:8}],next_after_id:8,has_more:true}),{messages:[{id:8}],nextAfterId:8,hasMore:true}); });
test('发布资产与模板一致：内容哈希、无重复版本、无旧模板和幽灵接口', () => {
  const root=path.resolve(__dirname,'../../..'); const staticDir=path.join(root,'web/static'); const templates=path.join(root,'web/templates');
  const assets=fs.readdirSync(staticDir); assert.equal(assets.filter(n=>/^app\.(js|css)$/.test(n)).length,2);
  const html=fs.readFileSync(path.join(templates,'app.html'),'utf8'); assert.equal((html.match(/\/assets\/app\.[0-9a-f]{10}\.css/g)||[]).length,1); assert.equal((html.match(/\/assets\/app\.[0-9a-f]{10}\.js/g)||[]).length,1);
  const jsRef=html.match(/src="\/assets\/(app\.[0-9a-f]{10}\.js)"/)[1]; const cssRef=html.match(/href="\/assets\/(app\.[0-9a-f]{10}\.css)"/)[1];
  const js=fs.readFileSync(path.join(staticDir,jsRef)); const css=fs.readFileSync(path.join(staticDir,cssRef)); assert.equal(crypto.createHash('sha256').update(js).digest('hex').slice(0,10),jsRef.split('.')[1]); assert.equal(crypto.createHash('sha256').update(css).digest('hex').slice(0,10),cssRef.split('.')[1]);
  assert.equal(assets.filter(n=>/^app\.\d{8}[a-z]?\./.test(n)).length,0); assert.equal(assets.filter(n=>/^signin\.\d{8}/.test(n)).length,0);
  const text=js.toString('utf8'); for(const banned of ['\/api\/admin\/bot\/send','\u5c0f\u767d\u7167\u6284','\u65e7\u811a\u672c\u7684\u63a8\u9001\uff0c\u6a21\u677f']) assert.equal(text.includes(banned),false,banned);
  assert.ok(text.includes('WCIntegrations')); assert.ok(text.includes('WCIntegrationCore')); assert.ok(text.includes('WCOnboardingCore'));
  const htmlList=['app.html','signin.html','setup.html'].map(n=>fs.readFileSync(path.join(templates,n),'utf8'));
  for(const one of htmlList){
    assert.equal((one.match(/\/assets\/theme\.[0-9a-f]{10}\.js/g)||[]).length,1,'each template loads one hashed theme script');
    const themeRef=one.match(/src="\/assets\/(theme\.[0-9a-f]{10}\.js)"/)[1];
    const themeBody=fs.readFileSync(path.join(staticDir,themeRef));
    assert.equal(crypto.createHash('sha256').update(themeBody).digest('hex').slice(0,10),themeRef.split('.')[1]);
  }
  const allHtml=htmlList.join('\n'); for(const m of allHtml.matchAll(/\/assets\/([a-z.0-9]+)\.(js|css)/g)){ assert.ok(fs.existsSync(path.join(staticDir,m[1]+'.'+m[2])),m[0]); }
  for(const m of allHtml.matchAll(/(?:href|src)="(\/[^"?#]+)"/g)){
    const ref=m[1];
    const file=ref.startsWith('/assets/') ? path.join(staticDir,ref.slice('/assets/'.length)) : (ref==='/manifest.webmanifest' ? path.join(staticDir,'manifest.webmanifest') : null);
    assert.ok(file && fs.existsSync(file),ref);
  }
  assert.ok(fs.existsSync(path.join(staticDir,'sw.js')),'service worker exists');
  assert.ok(fs.existsSync(path.join(staticDir,'icon-192.png')) && fs.existsSync(path.join(staticDir,'icon-512.png')),'PWA icons exist');
  // 边缘缓存忽略查询参数：图标必须使用带内容摘要的新文件名，离线预缓存与注册脚本必须指向同一批文件。
  const manifest=JSON.parse(fs.readFileSync(path.join(staticDir,'manifest.webmanifest'),'utf8'));
  const icons=manifest.icons.map(i=>i.src);
  for(const ref of icons.concat('/assets/apple-touch-icon.dd2ebab6fd.png')){
    const m=ref.match(/^\/assets\/([a-z0-9-]+)\.([0-9a-f]{10})\.png$/); assert.ok(m,'versioned icon '+ref);
    const bytes=fs.readFileSync(path.join(staticDir,m[1]+'.'+m[2]+'.png'));
    assert.equal(crypto.createHash('sha256').update(bytes).digest('hex').slice(0,10),m[2]);
    assert.deepEqual(bytes,fs.readFileSync(path.join(staticDir,m[1]+'.png')),'hashed icon matches canonical bytes');
  }
  const builtTheme=htmlList[0].match(/src="\/assets\/(theme\.[0-9a-f]{10}\.js)"/)[1];
  const builtThemeText=fs.readFileSync(path.join(staticDir,builtTheme),'utf8');
  const swRef=(builtThemeText.match(/'\/assets\/(sw\.[0-9a-f]{10}\.js)'/)||[])[1]; assert.ok(swRef,'worker registered by content-addressed URL');
  assert.equal(builtThemeText.includes('__SW_HASH__'),false);
  const swBytes=fs.readFileSync(path.join(staticDir,swRef)); assert.equal(crypto.createHash('sha256').update(swBytes).digest('hex').slice(0,10),swRef.split('.')[1]);
  const swText=swBytes.toString('utf8'); assert.ok(swText.includes("var CACHE_NAME = 'wecom-shell-v3'"));
  for(const p of ['/manifest.webmanifest',...icons,'/assets/apple-touch-icon.dd2ebab6fd.png']) assert.ok(swText.includes("'"+p+"'"),'worker precaches '+p);
});

test('手机端引导不把内部配置名冒充为微信实际会话名，拉取命令使用当前站点', () => {
  const root=path.resolve(__dirname,'../../..'); const ui=fs.readFileSync(path.join(root,'web/static/integrations.js'),'utf8');
  for (const text of ['这里列的是消息中转站里的配置名称，不一定等于手机微信显示的会话名','配置名\' + esc(botConfigLabel(bot)) + \'只用于在本平台区分应用','打开你刚才实际收到测试通知的那个个人微信会话']) assert.ok(ui.includes(text),text);
  for (const wrong of ['手机微信的「\' + esc(botName(bot)) + \'」会话','手机微信「\' + botName(currentRecvBot()) + \'」发送消息','微信的「\' + esc(botName(bot)) + \'」会话']) assert.equal(ui.includes(wrong),false,wrong);
  assert.ok(ui.includes("new URL('/api/v1/messages?after_id=' + encodeURIComponent(p.baseline || 0) + '&limit=50&direction=in', root.location.href).href"));
  assert.equal(ui.includes('https://wecom.example.com/api/v1/messages'),false);
});
