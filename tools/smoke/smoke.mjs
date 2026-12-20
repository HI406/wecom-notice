#!/usr/bin/env node
/**
 * Anonymous production smoke checks for a wecom-notice deployment.
 *
 * No credentials, cookies, admin API or message content are used. The script
 * compares the public login assets with the locally built, content-hashed
 * files so a stale CDN/edge cache is visible immediately.
 */
import crypto from 'node:crypto';
import fs from 'node:fs/promises';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const HERE = path.dirname(fileURLToPath(import.meta.url));
const ROOT = path.resolve(HERE, '../..');
const HASHED = /^(app|theme|signin|setup)\.([0-9a-f]{10})\.(js|css)$/;

function expect(ok, message) { if (!ok) throw new Error(message); }
function sha256(bytes) { return crypto.createHash('sha256').update(bytes).digest('hex'); }

/** Return unique root-relative href/src links from an HTML document. */
export function extractRootRefs(html) {
  const refs = new Set();
  for (const match of html.matchAll(/(?:src|href)="(\/[^"?#]+)"/g)) refs.add(match[1]);
  return [...refs];
}

export async function runSmoke({ baseUrl, localRoot = ROOT, fetchImpl = globalThis.fetch, timeoutMs = 10000 }) {
  let parsed;
  try { parsed = new URL(baseUrl); } catch { throw new Error('base URL 无效'); }
  expect(parsed.protocol === 'https:' || parsed.protocol === 'http:', 'base URL 只支持 http/https');
  expect(!parsed.username && !parsed.password, '不要把账号密码写进 base URL，请使用环境变量或 --base 传入纯站点地址');
  parsed.search = ''; parsed.hash = '';
  const base = parsed.href.replace(/\/$/, '');
  const checks = [];
  const request = async (ref) => {
    const url = new URL(ref, base + '/').href;
    let response;
    try {
      response = await fetchImpl(url, { method: 'GET', redirect: 'manual', signal: AbortSignal.timeout(timeoutMs) });
    } catch (error) {
      const reason = error?.cause?.code || error?.name || 'request failed';
      throw new Error('请求 ' + ref + ' 失败（' + reason + '）');
    }
    const bytes = Buffer.from(await response.arrayBuffer());
    return { response, bytes };
  };
  const check = async (id, fn) => {
    try {
      const detail = await fn();
      checks.push({ id, ok: true, detail });
    } catch (error) {
      checks.push({ id, ok: false, error: error?.message || String(error) });
    }
  };
  const getOk = async (ref) => {
    const got = await request(ref);
    expect(got.response.status === 200, ref + ' 应为 HTTP 200，实际 ' + got.response.status);
    return got;
  };
  let signinHtml = '';

  await check('health', async () => {
    const { bytes } = await getOk('/healthz');
    let body;
    try { body = JSON.parse(bytes.toString('utf8')); } catch { throw new Error('/healthz 未返回 JSON'); }
    expect(body.status === 'ok', '/healthz 状态不是 ok');
    return '服务健康';
  });

  await check('captcha-policy', async () => {
    const { bytes } = await getOk('/api/public/captcha-config');
    let cfg;
    try { cfg = JSON.parse(bytes.toString('utf8')); } catch { throw new Error('人机验证配置未返回 JSON'); }
    expect(typeof cfg.enabled === 'boolean' && typeof cfg.configured === 'boolean' && typeof cfg.devBypass === 'boolean', '人机验证配置字段不完整');
    expect(cfg.configured === true, '登录人机验证尚未配置');
    expect(cfg.enabled === true, '登录人机验证当前关闭；正式环境应开启');
    expect(cfg.devBypass === false, '正式环境不应绕过登录人机验证');
    return '登录人机验证已配置并开启，未绕过';
  });

  await check('signin-page', async () => {
    const { response, bytes } = await getOk('/signin');
    expect((response.headers.get('content-type') || '').includes('text/html'), '/signin 未返回 HTML');
    signinHtml = bytes.toString('utf8');
    const assets = extractRootRefs(signinHtml).filter((ref) => ref.startsWith('/assets/'));
    expect(assets.some((ref) => /^\/assets\/theme\.[0-9a-f]{10}\.js$/.test(ref)), '登录页未引用带哈希的 theme 脚本');
    expect(assets.some((ref) => /^\/assets\/app\.[0-9a-f]{10}\.css$/.test(ref)), '登录页未引用带哈希的 app 样式');
    expect(assets.some((ref) => /^\/assets\/signin\.[0-9a-f]{10}\.js$/.test(ref)), '登录页未引用带哈希的 signin 脚本');
    return '登录页可访问并引用新的内容哈希入口';
  });

  await check('asset-parity', async () => {
    const refs = extractRootRefs(signinHtml).filter((ref) => ref.startsWith('/assets/'));
    expect(refs.length >= 3, '登录页资源引用不足，无法核对构建产物');
    for (const ref of refs) {
      const name = path.posix.basename(ref);
      expect(!name.includes('..') && /^[A-Za-z0-9._-]+$/.test(name), '异常的资源文件名：' + ref);
      let local;
      try { local = await fs.readFile(path.join(localRoot, 'web', 'static', name)); }
      catch { throw new Error('登录页引用了本地不存在的资源：' + ref); }
      const localDigest = sha256(local);
      const hashed = name.match(HASHED);
      if (hashed) expect(localDigest.slice(0, 10) === hashed[2], '本地资源内容与文件名哈希不符：' + name);
      const { bytes } = await getOk(ref);
      expect(sha256(bytes) === localDigest, '线上资源与本地构建不一致（检查缓存或是否部署了当前版本）：' + ref);
    }
    return refs.length + ' 个登录页资源与本地规范构建产物逐字节一致';
  });

  await check('pwa-manifest', async () => {
    expect(extractRootRefs(signinHtml).includes('/manifest.webmanifest'), '登录页未声明 Web App Manifest');
    const { response, bytes } = await getOk('/manifest.webmanifest');
    expect((response.headers.get('content-type') || '').includes('manifest'), 'Manifest 的 Content-Type 不正确');
    let manifest;
    try { manifest = JSON.parse(bytes.toString('utf8')); } catch { throw new Error('Manifest 不是合法 JSON'); }
    expect(manifest.display === 'standalone' && manifest.start_url === '/' && manifest.scope === '/', 'Manifest 的 display/start_url/scope 不完整');
    expect(Array.isArray(manifest.icons) && manifest.icons.length > 0, 'Manifest 未声明图标');
    for (const icon of manifest.icons) {
      expect(typeof icon.src === 'string' && icon.src.startsWith('/assets/'), 'Manifest 图标路径不在本地 /assets/');
      const local = await fs.readFile(path.join(localRoot, 'web', 'static', path.posix.basename(icon.src)));
      const { response: res, bytes: publicIcon } = await getOk(icon.src);
      expect((res.headers.get('content-type') || '').startsWith('image/png'), '图标 Content-Type 不正确：' + icon.src);
      expect(sha256(publicIcon) === sha256(local), 'Manifest 图标与本地不一致：' + icon.src);
    }
    return 'Manifest 可安装信息及 ' + manifest.icons.length + ' 个图标与本地一致';
  });

  await check('service-worker', async () => {
    const themeRef = extractRootRefs(signinHtml).find((ref) => /^\/assets\/theme\.[0-9a-f]{10}\.js$/.test(ref));
    expect(themeRef, '登录页缺少带内容哈希的主题脚本');
    const themeText = await fs.readFile(path.join(localRoot, 'web', 'static', path.posix.basename(themeRef)), 'utf8');
    const swRef = (themeText.match(/['"](\/assets\/sw\.[0-9a-f]{10}\.js)['"]/) || [])[1];
    expect(swRef, '主题脚本未注册内容哈希路径的 Service Worker');
    const localWorker = await fs.readFile(path.join(localRoot, 'web', 'static', path.posix.basename(swRef)));
    const { response, bytes } = await getOk(swRef);
    expect((response.headers.get('content-type') || '').includes('javascript'), swRef + ' Content-Type 不是 JavaScript');
    expect(response.headers.get('service-worker-allowed') === '/', swRef + ' 缺少 Service-Worker-Allowed: /');
    expect(bytes.length > 0 && sha256(bytes) === sha256(localWorker), '公开 Service Worker 与本地内容不一致（可能仍命中旧缓存）');
    return '内容哈希 Service Worker 可读取、与本地一致且作用域响应头正确';
  });

  return { ok: checks.every((item) => item.ok), base, checked: checks.length, passed: checks.filter((item) => item.ok).length, checks };
}

function usage() {
  return [
    '用法：node tools/smoke/smoke.mjs --base <站点根地址> [选项]',
    '',
    '只做匿名健康、安全配置、静态资源与 PWA 冒烟；不登录、不发送消息、不读取任何密钥。',
    '',
    '  --base <url>         待检查站点根地址（也可用环境变量 WECOM_SMOKE_BASE_URL）',
    '  --local-root <dir>   本地构建所在的仓库根目录，默认自动定位',
    '  --timeout-ms <ms>    单次请求超时，默认 10000',
    '  --json               输出机器可读 JSON',
    '  --help               显示本帮助',
    '',
    '示例：WECOM_SMOKE_BASE_URL=https://wecom.example.com node tools/smoke/smoke.mjs',
  ].join('\n');
}

async function main(argv) {
  const opts = { baseUrl: process.env.WECOM_SMOKE_BASE_URL || '', localRoot: ROOT, timeoutMs: 10000, json: false, help: false };
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    if (arg === '--help' || arg === '-h') opts.help = true;
    else if (arg === '--json') opts.json = true;
    else if (['--base', '--local-root', '--timeout-ms'].includes(arg)) {
      if (i + 1 >= argv.length) throw new Error(arg + ' 缺少值');
      const value = argv[++i];
      if (arg === '--base') opts.baseUrl = value;
      else if (arg === '--local-root') opts.localRoot = path.resolve(value);
      else opts.timeoutMs = Number(value);
    } else throw new Error('未知参数：' + arg);
  }
  if (opts.help) { process.stdout.write(usage() + '\n'); return 0; }
  if (!opts.baseUrl) throw new Error('请提供 --base 或 WECOM_SMOKE_BASE_URL');
  if (!Number.isFinite(opts.timeoutMs) || opts.timeoutMs < 1000 || opts.timeoutMs > 120000) throw new Error('--timeout-ms 需在 1000 到 120000 之间');
  const report = await runSmoke(opts);
  if (opts.json) process.stdout.write(JSON.stringify(report, null, 2) + '\n');
  else {
    for (const item of report.checks) process.stdout.write((item.ok ? '[PASS] ' : '[FAIL] ') + item.id + ' — ' + (item.ok ? item.detail : item.error) + '\n');
    process.stdout.write('结果：' + report.passed + '/' + report.checked + ' 通过（' + report.base + '）\n');
  }
  return report.ok ? 0 : 1;
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  main(process.argv.slice(2)).then((code) => { process.exitCode = code; }).catch((error) => { process.stderr.write('smoke: ' + error.message + '\n\n' + usage() + '\n'); process.exitCode = 2; });
}
