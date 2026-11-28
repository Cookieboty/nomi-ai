// Nomi 手机外壳与 PWA 之间的桥（iOS 的 WKWebView 与 Android 的 WebView 共用这一份）。
//
// 外壳把桌面端的 PWA（apps/desktop-go/internal/core/mobilecp/pwa）原样打包进来，在 protocol.js / app.js
// 之前用普通 <script> 加载本文件，装好 window.nomiNative = {store, wsFactory, onPairLink}，app.js 看到它就：
//   - store：连接信息那一条（设备 token、中继密钥、地址、证书固定值，键是 nomi.mobilecp.v1）只在内存里有一份，
//     写入 / 删除都交给外壳存进系统钥匙串（iOS Keychain）/ Android Keystore 加密的存储，不落 localStorage；
//     会话列表 / 记录这类界面缓存仍在 WebView 自己的 localStorage（应用沙盒内，丢了能从电脑重新拿）。
//   - wsFactory(url, protocols, meta)：WebSocket 由外壳原生拨号。直连电脑时 meta.pin 是证书公钥 SHA-256(SPKI)
//     的固定值，外壳只认这把公钥（自签证书不用装到系统里）；经中继拨号时没有 meta，外壳按系统根证书校验。
//   - onPairLink：系统把 nomi-phone://pair#… 交给外壳时调用；app.js 设置之前到的那一条先存着。
//
// 这里没有、也不会有供应商 API Key / CLI 令牌：它们本来就不经过这条协议。
//
// 外壳要提供：
//   - 文档开始前注入 window.__nomiNativeInit = {platform, secure: {'nomi.mobilecp.v1': '…'}}
//     （iOS：WKUserScript；Android：WebViewCompat.addDocumentStartJavaScript，只对外壳自己的来源）；
//   - 收消息的入口：iOS 是 window.webkit.messageHandlers.nomi.postMessage(对象)；
//     Android 是 WebViewCompat.addWebMessageListener 装的 window.NomiAndroid.postMessage(JSON 字符串)，
//     同样只对外壳自己的来源（不用 addJavascriptInterface：它对页面里的任何来源都可见）。
// 外壳回调：window.nomiNative._socket(id, type, payload)、window.nomiNative._pairLink(href)。
(function (g) {
  'use strict';

  var SECURE_KEY = 'nomi.mobilecp.v1';
  var CACHE_PREFIX = 'nomi.mobilecp.cache.';
  var PIN_RE = /^[0-9a-f]{64}$/;

  function bytesOf(data) {
    if (data instanceof Uint8Array) return data;
    if (data instanceof ArrayBuffer) return new Uint8Array(data);
    if (ArrayBuffer.isView(data))
      return new Uint8Array(data.buffer, data.byteOffset, data.byteLength);
    throw new TypeError('unsupported frame type');
  }

  function b64encode(bytes) {
    var s = '';
    for (var i = 0; i < bytes.length; i += 0x8000) {
      s += String.fromCharCode.apply(null, bytes.subarray(i, i + 0x8000));
    }
    return g.btoa(s);
  }

  function b64decode(str) {
    var s = g.atob(str);
    var out = new Uint8Array(s.length);
    for (var i = 0; i < s.length; i++) out[i] = s.charCodeAt(i);
    return out;
  }

  // env: {post(msg), secure: {key: value}, local: localStorage 形状, platform}
  function createNativeBridge(env) {
    var post = env.post;
    var local = env.local;
    var secure = null;
    if (env.secure && typeof env.secure[SECURE_KEY] === 'string') secure = env.secure[SECURE_KEY];
    // 外壳的 WebView 里不应出现这一条；万一有（旧版本 / 调试），清掉，只认钥匙串里的
    try {
      local.removeItem(SECURE_KEY);
    } catch {
      /* 没有 localStorage */
    }

    var store = {
      get: function (k) {
        if (k === SECURE_KEY) return secure;
        return local.getItem(k);
      },
      set: function (k, v) {
        if (k === SECURE_KEY) {
          secure = String(v);
          post({ op: 'secure.set', key: k, value: secure });
          return;
        }
        local.setItem(k, v);
      },
      remove: function (k) {
        if (k === SECURE_KEY) {
          secure = null;
          post({ op: 'secure.remove', key: k });
          return;
        }
        local.removeItem(k);
      },
      cacheGet: function (k) {
        return local.getItem(CACHE_PREFIX + k);
      },
      cacheSet: function (k, v) {
        local.setItem(CACHE_PREFIX + k, v);
      },
      cacheRemove: function (k) {
        local.removeItem(CACHE_PREFIX + k);
      },
    };

    var nextId = 1;
    var sockets = new Map();

    function wsFactory(url, protocols, meta) {
      var u = new URL(url);
      if (u.protocol !== 'wss:' && u.protocol !== 'ws:') throw new TypeError('not a WebSocket url');
      var pin = null; // null = 经中继，按系统根证书；字符串 = 直连电脑，只认这把公钥
      if (meta) {
        pin = String(meta.pin || '');
        // 直连电脑必须是 TLS，并且带着固定值：自签证书没有别的办法校验，拒绝比「先信了再说」安全
        if (u.protocol !== 'wss:' || !PIN_RE.test(pin)) {
          throw new TypeError('a direct connection needs wss and a certificate pin');
        }
      }
      var id = nextId++;
      var sock = {
        readyState: 0,
        protocol: '',
        binaryType: 'blob',
        onopen: null,
        onmessage: null,
        onclose: null,
        onerror: null,
        send: function (data) {
          if (sock.readyState !== 1) throw new Error('socket is not open');
          if (typeof data === 'string') post({ op: 'ws.send', id: id, text: data });
          else post({ op: 'ws.send', id: id, b64: b64encode(bytesOf(data)) });
        },
        close: function (code, reason) {
          if (sock.readyState >= 2) return;
          sock.readyState = 2;
          post({ op: 'ws.close', id: id, code: code || 1000, reason: reason || '' });
        },
      };
      sockets.set(id, sock);
      post({ op: 'ws.open', id: id, url: url, protocols: (protocols || []).map(String), pin: pin });
      return sock;
    }

    function onSocket(id, type, p) {
      var sock = sockets.get(id);
      if (!sock) return;
      p = p || {};
      if (type === 'open') {
        if (sock.readyState !== 0) return;
        sock.readyState = 1;
        sock.protocol = typeof p.protocol === 'string' ? p.protocol : '';
        if (sock.onopen) sock.onopen({ type: 'open' });
      } else if (type === 'message') {
        if (sock.readyState !== 1) return;
        var data;
        if (typeof p.text === 'string') data = p.text;
        else {
          var bytes = b64decode(String(p.b64 || ''));
          data = bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength);
        }
        if (sock.onmessage) sock.onmessage({ type: 'message', data: data });
      } else if (type === 'error') {
        if (sock.onerror) sock.onerror({ type: 'error' });
      } else if (type === 'close') {
        sockets.delete(id);
        sock.readyState = 3;
        if (sock.onclose) {
          sock.onclose({
            type: 'close',
            code: typeof p.code === 'number' ? p.code : 1006,
            reason: typeof p.reason === 'string' ? p.reason : '',
            wasClean: !!p.wasClean,
          });
        }
      }
    }

    var pairHandler = null;
    var pendingPair = null;
    var api = {
      platform: env.platform || '',
      store: store,
      wsFactory: wsFactory,
      _socket: onSocket,
      _pairLink: function (href) {
        href = String(href || '');
        if (!/^nomi-phone:\/\/pair/i.test(href)) return; // 外壳只转交配对链接，别的一律不认
        if (pairHandler) pairHandler(href);
        else pendingPair = href;
      },
    };
    Object.defineProperty(api, 'onPairLink', {
      get: function () {
        return pairHandler;
      },
      set: function (fn) {
        pairHandler = typeof fn === 'function' ? fn : null;
        if (pairHandler && pendingPair) {
          var href = pendingPair;
          pendingPair = null;
          pairHandler(href);
        }
      },
    });
    return api;
  }

  g.nomiCreateNativeBridge = createNativeBridge;

  // 在外壳里才装：浏览器里两个入口都没有，什么也不做（PWA 照常用 localStorage 与 WebSocket）
  var ios = g.webkit && g.webkit.messageHandlers && g.webkit.messageHandlers.nomi;
  var android = g.NomiAndroid;
  if (!ios && !android) return;
  var init = g.__nomiNativeInit || {};
  try {
    delete g.__nomiNativeInit; // 钥匙串里那一条只留在桥的闭包里
  } catch {
    g.__nomiNativeInit = undefined;
  }
  g.nomiNative = createNativeBridge({
    platform: ios ? 'ios' : 'android',
    secure: init.secure,
    local: g.localStorage,
    post: ios
      ? function (m) {
          ios.postMessage(m);
        }
      : function (m) {
          android.postMessage(JSON.stringify(m));
        },
  });
})(globalThis);
