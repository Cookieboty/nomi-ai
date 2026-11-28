// sw.js — 手机页面的离线外壳（Service Worker）。
//
// 只缓存页面自己的静态文件（下面这张表），让手机离开局域网之后还能从缓存打开页面，再经用户自己的中继
// 连回电脑（见 relaylink.js）。不缓存任何 API / WebSocket / 证书；会话数据也不在这里（转录缓存在
// localStorage，见 app.js）。电脑仍然是真相源。
//
// 策略：网络优先（能连到电脑就拿最新的文件并刷新缓存），连不上（或 4 秒没回）才用缓存。
const CACHE = 'nomi-mobilecp-shell-v1';
const SHELL = [
  './',
  'index.html',
  'app.js',
  'protocol.js',
  'relaylink.js',
  'relaycrypto.js',
  'styles.css',
  'manifest.webmanifest',
  'icon.svg',
];
const TIMEOUT_MS = 4000;

self.addEventListener('install', (ev) => {
  ev.waitUntil(
    caches
      .open(CACHE)
      .then((c) => c.addAll(SHELL))
      .then(() => self.skipWaiting()),
  );
});

self.addEventListener('activate', (ev) => {
  ev.waitUntil(
    caches
      .keys()
      .then((keys) => Promise.all(keys.filter((k) => k !== CACHE).map((k) => caches.delete(k))))
      .then(() => self.clients.claim()),
  );
});

function shellPath(url) {
  const u = new URL(url);
  if (u.origin !== self.location.origin) return null;
  const scope = new URL(self.registration.scope);
  const rel = u.pathname.slice(scope.pathname.length) || './';
  return SHELL.includes(rel) ? rel : null;
}

self.addEventListener('fetch', (ev) => {
  const req = ev.request;
  if (req.method !== 'GET' || !shellPath(req.url)) return; // 别的请求不碰
  ev.respondWith(
    (async () => {
      const cache = await caches.open(CACHE);
      try {
        const res = await Promise.race([
          fetch(req),
          new Promise((_, rej) => setTimeout(() => rej(new Error('timeout')), TIMEOUT_MS)),
        ]);
        if (res && res.ok) cache.put(req, res.clone());
        return res;
      } catch {
        const hit = (await cache.match(req)) || (await cache.match('./'));
        if (hit) return hit;
        return new Response('offline', { status: 503, headers: { 'Content-Type': 'text/plain' } });
      }
    })(),
  );
});
