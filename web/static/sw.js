/* 消息中转站 Service Worker：缓存静态外壳与资源，支持离线打开已访问页面与 PWA 安装。 */
'use strict';

var CACHE_NAME = 'wecom-shell-v3';
var CORE_ASSETS = [
  '/manifest.webmanifest',
  '/assets/icon-192.27279065e5.png',
  '/assets/icon-512.d5bc24d610.png',
  '/assets/icon-maskable-512.8cb712eb91.png',
  '/assets/apple-touch-icon.dd2ebab6fd.png',
];

// 安装阶段：尽量预缓存核心图标与清单；单个失败不影响 Service Worker 生效。
self.addEventListener('install', function (event) {
  event.waitUntil(
    caches.open(CACHE_NAME).then(function (cache) {
      return Promise.all(CORE_ASSETS.map(function (url) {
        return cache.add(url).catch(function () { return null; });
      }));
    }).then(function () { return self.skipWaiting(); })
  );
});

// 激活阶段：清理旧版本缓存并立即接管页面。
self.addEventListener('activate', function (event) {
  event.waitUntil(
    caches.keys().then(function (keys) {
      return Promise.all(keys.filter(function (key) { return key !== CACHE_NAME; }).map(function (key) { return caches.delete(key); }));
    }).then(function () { return self.clients.claim(); })
  );
});

/**
 * 判断请求是否适合走静态资源缓存。
 * 参数：url 为 URL 对象；返回值：布尔值。
 */
function isStaticAsset(url) {
  return url.pathname.indexOf('/assets/') === 0 || url.pathname === '/manifest.webmanifest';
}

/**
 * 页面导航请求：网络优先，成功则缓存副本；离线时回退到已缓存页面或登录页。
 * 参数：request 为请求对象；返回值：Promise<Response>。
 */
function handleNavigation(request) {
  return fetch(request).then(function (response) {
    if (response && response.ok) {
      var copy = response.clone();
      caches.open(CACHE_NAME).then(function (cache) {
        cache.put(request, copy).catch(function () {});
      });
    }
    return response;
  }).catch(function () {
    return caches.match(request).then(function (cached) {
      return cached || caches.match('/signin') || new Response(
        '<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>离线 · 消息中转站</title><style>body{font-family:system-ui,sans-serif;display:grid;place-items:center;min-height:100vh;margin:0;background:#f4f5f1;color:#17201c}main{max-width:420px;padding:28px;text-align:center}button{padding:10px 18px;border:0;border-radius:10px;background:#1f6f5c;color:#fff;font-size:15px}</style></head><body><main><h1>当前网络不可用</h1><p>页面需要连接消息中转站服务器。请检查网络后重试。</p><button onclick="location.reload()">重新加载</button></main></body></html>',
        { headers: { 'Content-Type': 'text/html; charset=utf-8' } }
      );
    });
  });
}

// 抓取阶段：API 与认证请求直连服务器；静态资源缓存优先；页面导航网络优先。
self.addEventListener('fetch', function (event) {
  var request = event.request;
  if (request.method !== 'GET') return;
  var url = new URL(request.url);
  if (url.origin !== self.location.origin) return;
  if (url.pathname.indexOf('/api/') === 0 || url.pathname === '/healthz' || url.pathname === '/sw.js') return;

  if (request.mode === 'navigate') {
    event.respondWith(handleNavigation(request));
    return;
  }
  if (isStaticAsset(url)) {
    event.respondWith(
      caches.match(request).then(function (cached) {
        if (cached) return cached;
        return fetch(request).then(function (response) {
          if (response && response.ok) {
            var copy = response.clone();
            caches.open(CACHE_NAME).then(function (cache) { cache.put(request, copy).catch(function () {}); });
          }
          return response;
        });
      })
    );
    return;
  }
  event.respondWith(fetch(request));
});
