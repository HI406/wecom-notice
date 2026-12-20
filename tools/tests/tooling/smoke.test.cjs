'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const http = require('node:http');
const os = require('node:os');
const path = require('node:path');
const { pathToFileURL } = require('node:url');

const root = path.resolve(__dirname, '../../..');
const smokeUrl = pathToFileURL(path.join(root, 'tools/smoke/smoke.mjs')).href;

function buildFixture(options = {}) {
  const map = new Map();
  const add = (pathname, body, headers = {}) => map.set(pathname, { body: Buffer.isBuffer(body) ? body : Buffer.from(String(body)), headers });
  const signin = fs.readFileSync(path.join(root, 'web/templates/signin.html'), 'utf8');
  add('/signin', signin, { 'content-type': 'text/html; charset=utf-8' });
  const refs = [...signin.matchAll(/(?:src|href)="(\/[^"?#]+)"/g)].map((m) => m[1]).filter((ref) => ref.startsWith('/assets/'));
  for (const ref of refs) {
    let bytes = fs.readFileSync(path.join(root, 'web/static', path.posix.basename(ref)));
    if (options.tamperAsset && ref === options.tamperAsset) bytes = Buffer.concat([bytes, Buffer.from('\n/* changed upstream */\n')]);
    add(ref, bytes, { 'content-type': ref.endsWith('.css') ? 'text/css' : ref.endsWith('.js') ? 'text/javascript' : 'image/png' });
  }
  const manifestBody = fs.readFileSync(path.join(root, 'web/static/manifest.webmanifest'));
  add('/manifest.webmanifest', manifestBody, { 'content-type': 'application/manifest+json' });
  for (const icon of JSON.parse(manifestBody.toString('utf8')).icons) {
    if (!map.has(icon.src)) add(icon.src, fs.readFileSync(path.join(root, 'web/static', path.posix.basename(icon.src))), { 'content-type': 'image/png' });
  }
  add('/healthz', JSON.stringify({ status: 'ok', version: '1.0.0' }), { 'content-type': 'application/json' });
  const captcha = { configured: true, enabled: true, devBypass: false, prefix: 'test-prefix', sceneId: 'test-scene', region: 'cn', ...(options.captcha || {}) };
  add('/api/public/captcha-config', JSON.stringify(captcha), { 'content-type': 'application/json' });
  const themeRef = refs.find((ref) => /\/assets\/theme\.[0-9a-f]{10}\.js$/.test(ref));
  const themeText = fs.readFileSync(path.join(root, 'web/static', path.posix.basename(themeRef)), 'utf8');
  const swRef = themeText.match(/['"](\/assets\/sw\.[0-9a-f]{10}\.js)['"]/)[1];
  add(swRef, fs.readFileSync(path.join(root, 'web/static', path.posix.basename(swRef))), { 'content-type': 'text/javascript; charset=utf-8', 'service-worker-allowed': '/' });
  return async (input) => {
    const pathname = new URL(input).pathname;
    const item = map.get(pathname);
    if (!item) return new Response('not found', { status: 404 });
    return new Response(item.body, { status: 200, headers: item.headers });
  };
}

test('匿名线上冒烟：全部通过与服务端配置/资源读取均不依赖真实站点', async () => {
  const { runSmoke } = await import(smokeUrl);
  const report = await runSmoke({ baseUrl: 'https://wecom.example.test/', localRoot: root, fetchImpl: buildFixture() });
  assert.equal(report.ok, true, JSON.stringify(report.checks.filter((c) => !c.ok)));
  assert.deepEqual(report.checks.map((c) => c.id), ['health', 'captcha-policy', 'signin-page', 'asset-parity', 'pwa-manifest', 'service-worker']);
  assert.equal(report.passed, 6);
  assert.match(report.checks.find((c) => c.id === 'asset-parity').detail, /^\d+ 个登录页资源/);
});

test('匿名线上冒烟：生产关闭或绕过验证码时应失败并明确指出安全项', async () => {
  const { runSmoke } = await import(smokeUrl);
  for (const captcha of [{ enabled: false }, { devBypass: true }, { configured: false }]) {
    const report = await runSmoke({ baseUrl: 'https://wecom.example.test', localRoot: root, fetchImpl: buildFixture({ captcha }) });
    assert.equal(report.ok, false);
    assert.deepEqual(report.checks.filter((c) => !c.ok).map((c) => c.id), ['captcha-policy']);
  }
});

test('匿名线上冒烟：边缘缓存旧脚本或任意资源漂移时应报告不一致', async () => {
  const { runSmoke } = await import(smokeUrl);
  const html = fs.readFileSync(path.join(root, 'web/templates/signin.html'), 'utf8');
  const ref = html.match(/href="(\/assets\/app\.[0-9a-f]{10}\.css)"/)[1];
  const report = await runSmoke({ baseUrl: 'https://wecom.example.test', localRoot: root, fetchImpl: buildFixture({ tamperAsset: ref }) });
  assert.equal(report.ok, false);
  assert.deepEqual(report.checks.filter((c) => !c.ok).map((c) => c.id), ['asset-parity']);
  assert.match(report.checks.find((c) => !c.ok).error, /线上资源与本地构建不一致/);
});

test('匿名线上冒烟：拒绝把凭据嵌在 URL 中，且本地HTTP服务可完成真实抓取', async () => {
  const { runSmoke } = await import(smokeUrl);
  await assert.rejects(() => runSmoke({ baseUrl: 'https://user:pass@wecom.example.test', localRoot: root, fetchImpl: buildFixture() }), /账号密码/);
  const fixture = buildFixture();
  const server = http.createServer(async (req, res) => {
    const out = await fixture(new URL(req.url, 'http://127.0.0.1'));
    const body = Buffer.from(await out.arrayBuffer());
    res.writeHead(out.status, Object.fromEntries(out.headers.entries()));
    res.end(body);
  });
  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  try {
    const base = 'http://127.0.0.1:' + server.address().port;
    const report = await runSmoke({ baseUrl: base, localRoot: root, timeoutMs: 5000 });
    assert.equal(report.ok, true, JSON.stringify(report.checks.filter((c) => !c.ok)));
  } finally {
    await new Promise((resolve) => server.close(resolve));
  }
});
