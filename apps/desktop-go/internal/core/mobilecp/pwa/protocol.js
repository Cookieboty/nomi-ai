// protocol.js — mobilecp.v1 的 DOM 无关客户端（没有 window / document）。
//
// 以后 iOS / Android 外壳可以原样复用：它只管「连上控制服务、配对、拿水位、补历史、发 / 停 / 批准」，
// 界面与存储由调用方（今天的 index.html，明天的原生外壳）注入：
//   wsFactory(url, protocols, meta?) -> WebSocket 形状的对象（onopen / onmessage / onclose / send / close）；
//     直连电脑时 meta = {pin}（证书公钥的固定值，浏览器忽略它，原生外壳按它校验）；经中继拨号时没有 meta
//   store: {get(key), set(key, value), remove(key)}   只存设备 token 与连接信息，不存别的
//
// 关键约定（见 sessions.go 的 SubscribeResult）：
//   - 控制服务只说 TLS（HTTPS + WSS，见 tls.go）：页面来源是 `https://host:port`，WebSocket 是 `wss://host:port/`，
//     永远是这两个协议，没有 `http://` / `ws://` 的回退；
//   - 手机固定的是证书公钥（SPKI 的 SHA-256）：配对链接里的 `tls.spkiSha256`、`hello.tls.spkiSha256` 是同一个值，
//     连同设备 token 一起按「连接信息」保存。浏览器（JS）没法在校验证书时看公钥，所以固定只能由原生外壳经
//     `wsFactory` 做（见 PhoneClient 的注释）；页面本身靠手机 / 浏览器先信任这张自签证书。
//   - 每个会话一条连接，订阅后只收这个会话的事件；
//   - 事件 data.seq 单调递增；> watermark（或 replay 里最大 seq）的是新的，小的按 seq 去重；
//   - 移动端切后台时浏览器会掐断 WebSocket：断了就是「连不上」，这条连接上的会话不再算在跑、
//     也不再算在流式输出（streaming 由 socket 是否开着决定，见 isLive / offline）。
//   - 可选的自托管中继（relaylink.js）：配对时拿到的 relayKey / 邮箱名和设备 token 一起存（PWA 里是本页的
//     localStorage，原生外壳注入的 store 是系统钥匙串）；中继地址与运营方口令在能直连时经 relay.info 记下。
//     原地址和发现都连不上时才走中继；中继上只有一条逻辑连接（同一邮箱的新连接会顶掉旧的），所以这时
//     所有请求都共用 this.link。电脑仍然是真相源，中继只转发密文。
import { isRelayUrl, openRelaySocket } from './relaylink.js';

export const PROTOCOL = 'mobilecp.v1';
export const PROTOCOL_VERSION = 1;
export const TOKEN_PREFIX = 'mobilecp-token.';
export const STORAGE_KEY = 'nomi.mobilecp.v1';

const RELAY_KEY_RE = /^[A-Za-z0-9_-]{43}$/;
const RELAY_MAILBOX_RE = /^[A-Za-z0-9_-]{22}$/;
const RELAY_ACCESS_RE = /^[A-Za-z0-9._~-]{1,256}$/;

// cleanRelay：只留 {key, mailbox, url, access}，格式不对的字段丢掉；没有 key / 邮箱 = 没有中继凭据（null）
export function cleanRelay(r) {
  if (!r || typeof r !== 'object') return null;
  if (!RELAY_KEY_RE.test(String(r.key || '')) || !RELAY_MAILBOX_RE.test(String(r.mailbox || '')))
    return null;
  return {
    key: String(r.key),
    mailbox: String(r.mailbox),
    url: isRelayUrl(r.url) ? String(r.url) : '',
    access: RELAY_ACCESS_RE.test(String(r.access || '')) ? String(r.access) : '',
  };
}

export class RpcError extends Error {
  constructor(code, message) {
    super(message || code);
    this.name = 'RpcError';
    this.code = code || 'ERROR';
  }
}

// ---- 配对链接 ----
// nomi-phone://pair#<base64url(JSON {v,host,port,secret,hostname,tls:{spkiSha256}})>。
// 链接是口令：这里只在内存里解析，错误信息里永远不带链接 / 密钥原文。
const PAIR_SCHEME = 'nomi-phone:';
const PIN_RE = /^[0-9a-f]{64}$/;

// tlsPin：固定的公钥 = SHA-256(SPKI) 的小写 hex（64 个字符）。别的写法（大写、带冒号 / 空格、长度不对）一律算没带：
// 固定值不对时宁可「没有固定」（浏览器里本来就固定不了），也不能把一个错的值当成真的存下来。
function tlsPin(v) {
  if (typeof v !== 'string') return '';
  const s = v.trim().toLowerCase();
  return PIN_RE.test(s) ? s : '';
}

function b64urlDecode(s) {
  s = String(s).replace(/-/g, '+').replace(/_/g, '/');
  while (s.length % 4) s += '=';
  const bin = atob(s);
  const bytes = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
  return new TextDecoder().decode(bytes);
}

export function b64urlEncode(text) {
  const bytes = new TextEncoder().encode(text);
  let bin = '';
  for (const b of bytes) bin += String.fromCharCode(b);
  return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

// parsePairLink(href)：认链接的话返回 {v, host, port, secret, hostname, tlsSpkiSha256, origin}；不是配对链接返回 null；
// 是配对链接但格式不对抛 RpcError('BAD_PAIR_LINK')（不带原文）。
//   - origin 固定是 `https://host:port`（控制服务只说 TLS）；
//   - tlsSpkiSha256 来自载荷的可选 `tls.spkiSha256`（JSON 字段就是这个小写开头的形式），规范成小写 hex；
//     没有 tls / 值不规范时是空串——没有固定值的旧链接照样能配对（PWA 只能靠浏览器先去信任证书）。
export function parsePairLink(href) {
  let u;
  try {
    u = new URL(String(href), 'nomi-phone://pair');
  } catch {
    return null;
  }
  const isLink =
    (u.protocol === PAIR_SCHEME && u.hostname === 'pair') || /[?&#]pair=/.test(String(href));
  if (!isLink) return null;
  const raw = (u.hash || '').replace(/^#/, '') || u.searchParams.get('pair') || '';
  let p;
  try {
    p = JSON.parse(b64urlDecode(raw));
  } catch {
    throw new RpcError('BAD_PAIR_LINK', 'pairing link is not readable');
  }
  if (
    !p ||
    typeof p.host !== 'string' ||
    !p.host ||
    !Number.isInteger(p.port) ||
    p.port < 1 ||
    p.port > 65535
  ) {
    throw new RpcError('BAD_PAIR_LINK', 'pairing link is incomplete');
  }
  if (typeof p.secret !== 'string' || !p.secret) {
    throw new RpcError('BAD_PAIR_LINK', 'pairing link is incomplete');
  }
  if (p.v !== undefined && p.v !== PROTOCOL_VERSION) {
    throw new RpcError('BAD_PAIR_LINK', 'pairing link is from a different version');
  }
  return {
    v: PROTOCOL_VERSION,
    host: p.host,
    port: p.port,
    secret: p.secret,
    hostname: typeof p.hostname === 'string' ? p.hostname : '',
    tlsSpkiSha256: tlsPin(p.tls && p.tls.spkiSha256),
    origin: `https://${p.host}:${p.port}`,
  };
}

// ---- 存储 ----
// 只允许「设备 token + 连接信息」；供应商 API Key / CLI 令牌本来就不在这条协议上，这里也不留别的。
// 连接信息 = 地址（host / port）、设备 token、设备与电脑的名字、配对时间，以及证书公钥的固定值 tlsPin
// （公共信息，不是口令；配对密钥 secret 永远不进这里）。
export function cleanConn(conn) {
  if (
    !conn ||
    typeof conn.host !== 'string' ||
    !conn.host ||
    !Number.isInteger(conn.port) ||
    !conn.token
  ) {
    return null;
  }
  return {
    host: conn.host,
    port: conn.port,
    token: String(conn.token),
    deviceId: conn.deviceId ? String(conn.deviceId) : '',
    deviceName: conn.deviceName ? String(conn.deviceName) : '',
    hostname: conn.hostname ? String(conn.hostname) : '',
    pairedAt: Number(conn.pairedAt) || Date.now(),
    tlsPin: tlsPin(conn.tlsPin),
    // 可选中继的凭据（配对时给的 relayKey 与邮箱名 + relay.info 给的地址 / 口令）；没有为 null
    relay: cleanRelay(conn.relay),
  };
}

export function memoryStore(initial) {
  const m = new Map(initial ? Object.entries(initial) : []);
  return {
    get: (k) => (m.has(k) ? m.get(k) : null),
    set: (k, v) => m.set(k, v),
    remove: (k) => m.delete(k),
  };
}

// withCache(store, cacheStore)：设备信息在 store，界面缓存（会话列表、每个会话的转录）在 cacheStore。
// 缓存永远只是「上次看到的样子」：连不上时只读它，并且带着断线标记显示。
export function withCache(store, cacheStore) {
  return {
    get: (k) => store.get(k),
    set: (k, v) => store.set(k, v),
    remove: (k) => store.remove(k),
    cacheGet: (k) => cacheStore.get(k),
    cacheSet: (k, v) => cacheStore.set(k, v),
    cacheRemove: (k) => cacheStore.remove(k),
  };
}

// ---- 客户端 ----
export class PhoneClient {
  // opts: {store, wsFactory?, now?, name?, timeoutMs?, discover?}
  //
  // wsFactory(url, protocols, {pin})：拨号 `wss://host:port/` 的地方。原生外壳在这里按 pin（保存的 conn.tlsPin，配对时是载荷里的值）
  // 做证书固定：url 之外先拨一条自己的、校验证书的 TLS 连接，再交给外壳内部的 WebSocket（见 tls.go 的 PinnedTLSConfig）。
  // 浏览器里做不到：JS 拿不到服务器的证书 / 公钥，也不能给 WebSocket 设校验函数，所以 PWA 里 wsFactory 就是
  // 原生的 `new WebSocket`——第一次访问要靠用户在手机 / 浏览器里信任这张自签证书（GET /cert.pem），
  // 证书对不上时浏览器直接让连接失败，不会连上一个冒充的地址。固定值照样保存下来，交给原生外壳用。
  //
  // discover()：可选的 mDNS 浏览（`_nomimobilecp._tcp`，见 discovery.go），返回候选地址
  // [{host, port, pin, instance?}]。浏览器里 JS 浏览不了 mDNS，默认就是「没发现」：异步空操作，返回 []。
  // 原生外壳可以注入自己的实现；只在已配对手机的原地址连不上时用（见 adoptDiscovery）。
  constructor(opts = {}) {
    this.store = opts.store;
    this.wsFactory = opts.wsFactory || ((url, protos) => new WebSocket(url, protos));
    this.now = opts.now || (() => Date.now());
    this.timeoutMs = opts.timeoutMs || 12000;
    this.name = opts.name || 'Nomi phone';
    this.discover = typeof opts.discover === 'function' ? opts.discover : async () => [];
    this.discovered = null; // {host, port, via: 'mdns'}：最近一次经发现换掉的地址（见 adoptDiscovery）
    // route：this.link 走的是哪条路。'direct' = 局域网 / 自建通道；'relay' = 可选的自托管中继
    this.route = 'direct';
    // relayFactory：中继上的 WebSocket 形状对象（测试 / 原生外壳可以换）；默认用 relaylink.js
    this.relayFactory = opts.relayFactory || ((o) => openRelaySocket(o));
    this.conn = null; // {host, port, token, deviceId, deviceName, hostname, pairedAt, tlsPin}
    this.nextId = 1;
    this.pending = new Map(); // id -> {resolve, reject, timer}
    this.listeners = new Set();
    this.link = null; // 配对 / 最近一次握手的那条连接
    this.helloInfo = null;
    this.pinMismatch = null; // {saved, reported}：保存的固定值与电脑自报的不一样（见 hello）
    this.devices = [];
    this.sessions = [];
    this.streams = new Map(); // sessionId -> stream（见 openStream）
    this.lastError = null;
    this.state = { site: 'loading' }; // 见 emit()
    // streamEvents：可选。订阅着的那条会话每来一个新事件就调一次 (info, data)（emit({event}) 之前，
    // 界面用它出页内提示，见 createHintTracker）。不注入 = 什么也不做；它不另开通道，用的就是同一个事件流。
    this.streamEvents = typeof opts.streamEvents === 'function' ? opts.streamEvents : null;
    this._started = false;
  }

  // ---- 事件 ----
  on(fn) {
    this.listeners.add(fn);
    if (this.state) fn(this.state);
    return () => this.listeners.delete(fn);
  }

  emit(patch) {
    this.state = Object.assign({}, this.state, patch, { at: this.now() });
    for (const fn of this.listeners) {
      try {
        fn(this.state);
      } catch {
        /* 界面自己的错误不影响协议 */
      }
    }
  }

  get online() {
    return this.state.site === 'ready';
  }

  // isLive：连上了并且订阅着这个会话 —— 只有这时才可以说「在跑 / 在流」。
  isLive(id) {
    if (!this.online) return false;
    const st = this.streams.get(id);
    return !!(st && st.active);
  }

  // displayedStatus：会话状态。断线时不再把上次看到的 running 当成「还在跑」：
  // 只显示 idle（上次状态未知）——不看电脑的消息就不知道真相，不假装。
  displayedStatus(summary) {
    if (!summary) return '';
    if (!this.online) return summary.status === 'waitingApproval' ? 'waitingApproval' : 'idle';
    if (summary.status === 'running' && !this.isLive(summary.id)) return 'idle';
    return summary.status;
  }

  // ---- 连接信息 ----
  // 页面来源与 WebSocket 地址都固定是 TLS（控制服务没有明文口）：https + wss，没有回退。
  origin() {
    const c = this.conn;
    return c ? `https://${c.host}:${c.port}` : '';
  }

  wsURL() {
    const c = this.conn;
    return c ? `wss://${c.host}:${c.port}/` : '';
  }

  // savedPin：保存的证书固定值（没有就是空串）
  savedPin() {
    return (this.conn && this.conn.tlsPin) || '';
  }

  load() {
    const raw = this.store.get(STORAGE_KEY);
    let saved;
    try {
      saved = raw ? JSON.parse(raw) : null;
    } catch {
      saved = null;
    }
    this.conn = cleanConn(saved && saved.conn);
    return this.conn;
  }

  save() {
    if (this.conn)
      this.store.set(STORAGE_KEY, JSON.stringify({ v: PROTOCOL_VERSION, conn: this.conn }));
    else this.store.remove(STORAGE_KEY);
  }

  configure(conn) {
    this.conn = cleanConn(conn);
    this.save();
  }

  forget(reason) {
    this.closeLink();
    for (const id of Array.from(this.streams.keys())) this.closeStream(id);
    this.conn = null;
    this.save();
    this.streams.clear();
    this.sessions = [];
    this.devices = [];
    this.helloInfo = null;
    this.pinMismatch = null;
    this.emit({ site: 'unpaired', reason: reason || 'unpaired' });
  }

  // ---- 单发连接（握手 / 配对 / 列表 / 设备） ----
  //
  // opts.relay = true（或当前走中继、又没指定 url）：经中继开。中继上一个邮箱只有一条手机连接，
  // this.link 还开着就直接复用它，不另开（另开会把它顶掉）。
  openLink(token, opts = {}) {
    const viaRelay = !!opts.relay || (!opts.url && this.route === 'relay');
    if (viaRelay && !opts.relay && this.link && !this.link.closed && this.link.relay) {
      return Promise.resolve(this.link);
    }
    const url = viaRelay ? 'relay' : opts.url || this.wsURL();
    if (!url) return Promise.reject(new RpcError('UNPAIRED', 'not paired'));
    const relay = viaRelay ? this.conn && this.conn.relay : null;
    if (viaRelay && !(relay && relay.url)) {
      return Promise.reject(new RpcError('UNREACHABLE', 'no relay configured'));
    }
    const protos = [PROTOCOL];
    if (token) protos.push(TOKEN_PREFIX + token);
    return new Promise((resolve, reject) => {
      let ws;
      try {
        ws = viaRelay
          ? this.relayFactory({
              wsFactory: this.wsFactory,
              url: relay.url,
              relayKey: relay.key,
              mailbox: relay.mailbox,
              accessSecret: relay.access,
              token,
              timeoutMs: this.timeoutMs,
            })
          : this.wsFactory(url, protos, { pin: opts.pin != null ? opts.pin : this.savedPin() });
      } catch {
        reject(new RpcError('UNREACHABLE', 'cannot open a socket'));
        return;
      }
      const link = {
        ws,
        socketOpen: false,
        subprotocol: '',
        pending: new Map(),
        closed: false,
        relay: viaRelay,
      };
      link.send = (frame) => {
        if (!link.socketOpen) throw new RpcError('DISCONNECTED', 'socket is not open');
        ws.send(JSON.stringify(Object.assign({ v: PROTOCOL_VERSION }, frame)));
      };
      link.request = (method, params) => this._request(link, method, params);
      link.idle = () => link.pending.size === 0;
      const settle = (err) => {
        if (link.closed) return;
        link.closed = true;
        for (const [, p] of link.pending) {
          clearTimeout(p.timer);
          p.reject(err);
        }
        link.pending.clear();
        try {
          ws.close();
        } catch {
          /* 已经关了 */
        }
      };
      link.close = () => settle(new RpcError('CLOSED', 'socket closed'));
      const timer = setTimeout(() => {
        settle(new RpcError('UNREACHABLE', 'handshake timed out'));
        reject(new RpcError('UNREACHABLE', 'handshake timed out'));
      }, this.timeoutMs);
      ws.onopen = () => {
        const proto = typeof ws.protocol === 'string' ? ws.protocol : '';
        if (proto !== PROTOCOL && !proto.includes(PROTOCOL)) {
          clearTimeout(timer);
          settle(new RpcError('UNAUTHORIZED', 'server did not accept the phone protocol'));
          reject(new RpcError('UNAUTHORIZED', 'server did not accept the phone protocol'));
          return;
        }
        link.socketOpen = true;
        clearTimeout(timer);
        resolve(link);
      };
      ws.onmessage = (ev) => this._onFrame(link, ev.data);
      // onclose / onerror 共用：握手失败时浏览器拿不到状态码，就只能说「连不上或凭据无效」。
      const failed = () => {
        clearTimeout(timer);
        const err = new RpcError('DISCONNECTED', 'socket closed');
        settle(err);
        reject(err);
      };
      ws.onclose = () => {
        failed();
        // 会话流（openStream）被浏览器 / 网络掐断：立刻标成断开，在线时重连
        for (const st of this.streams.values()) {
          if (st.c === link) this._streamLost(st, new RpcError('DISCONNECTED', 'socket closed'));
        }
      };
      ws.onerror = failed;
    });
  }

  closeLink() {
    const l = this.link;
    this.link = null;
    if (l) l.close();
  }

  _request(link, method, params) {
    return new Promise((resolve, reject) => {
      if (link.closed || !link.socketOpen) {
        reject(new RpcError('DISCONNECTED', 'socket is not open'));
        return;
      }
      const id = String(this.nextId++);
      const timer = setTimeout(() => {
        if (link.pending.delete(id))
          reject(new RpcError('UNREACHABLE', 'no answer from the computer'));
      }, this.timeoutMs);
      link.pending.set(id, { resolve, reject, timer });
      const frame = { id, method };
      if (params !== undefined) frame.params = params;
      try {
        link.send(frame);
      } catch (e) {
        clearTimeout(timer);
        link.pending.delete(id);
        reject(e instanceof RpcError ? e : new RpcError('DISCONNECTED', 'socket is not open'));
      }
    });
  }

  _onFrame(link, data) {
    let f;
    try {
      f = JSON.parse(data);
    } catch {
      return;
    }
    if (!f || typeof f !== 'object') return;
    if (f.id) {
      const p = link.pending.get(f.id);
      if (!p) return;
      link.pending.delete(f.id);
      clearTimeout(p.timer);
      if (f.error) p.reject(new RpcError(f.error.code, f.error.message));
      else p.resolve(f.result);
      return;
    }
    if (f.event) {
      const st = this.streams.get(f.data && f.data.sessionId);
      if (st && st.c === link) this.applyEvent(f.data.sessionId, f.event, f.data || {});
    }
  }

  // ---- 握手 / 配对 ----
  async hello(link) {
    const info = await link.request('hello');
    this.helloInfo = info || null;
    if (this.conn && info && info.deviceId && info.deviceId !== this.conn.deviceId) {
      // 电脑上的凭据已换（设备被撤销后重新配对）：这条连接还有效，按新的身份记下
      this.conn.deviceId = info.deviceId;
      this.save();
    }
    // hello 里的固定值与保存的不一样（换过密钥，或这个地址换了台电脑）：不在这里悄悄改写。
    // 浏览器没固定证书，握手成功只说明「用户信任的那张证书」能连上；原生外壳的 wsFactory 会先按保存的
    // 固定值校验，对不上根本到不了 hello。这里只把差异交给界面，让人重新配对（见 pinMismatch）。
    this.pinMismatch = this.pinMismatchOf(info);
    return info;
  }

  // pinMismatchOf(hello)：保存的固定值与 hello 里的不一样时返回 {saved, reported}（都是小写 hex），否则 null。
  // 有一边没有就不算不一致（没有固定值的旧链接 / 旧服务端）。
  pinMismatchOf(info) {
    const saved = this.savedPin();
    const reported = tlsPin(info && info.tls && info.tls.spkiSha256);
    if (!saved || !reported || saved === reported) return null;
    return { saved, reported };
  }

  // pair(opts)：用配对链接里的密钥换设备凭据并保存。两种形态：
  //   - 页面已经由控制服务自己提供（opts.onOwnOrigin = true）：直接在当前来源上握手，不跳转；
  //   - 否则（例如从聊天 / 二维码里打开、页面不在控制服务上）：去配对链接指向的来源，
  //     PWA 自己会在那边打开并继续（见 index.html）。
  // 返回 {token, origin, device, conn}（conn.tlsPin 是载荷里的证书固定值，没有 tls 的旧链接为空）。
  async pair(parsed, opts = {}) {
    if (!parsed || !parsed.secret)
      throw new RpcError('BAD_PAIR_LINK', 'pairing link is incomplete');
    if (!opts.onOwnOrigin) {
      return { redirect: parsed.origin, origin: parsed.origin };
    }
    // 拨配对链接里的地址（同源时它就是页面所在的地址；原生外壳里页面不在电脑上，也只能拨它），
    // 证书按载荷里的固定值校验（见 wsFactory 的第三个参数）
    const url = `wss://${parsed.host}:${parsed.port}/`;
    const link = await this.openLink('', { url, pin: parsed.tlsSpkiSha256 });
    try {
      const res = await link.request('pair.complete', { secret: parsed.secret, name: this.name });
      const conn = cleanConn({
        host: parsed.host,
        port: parsed.port,
        token: res && res.token,
        deviceId: res && res.device && res.device.id,
        deviceName: res && res.device && res.device.name,
        hostname: parsed.hostname,
        pairedAt: this.now(),
        // 配对载荷里的固定值（原生外壳下一次拨号就按它校验证书）；载荷没有 tls 的旧链接是空串，
        // 配对之后第一次 connect 时 hello 会带上同一个值，界面那时再提示 / 交给原生外壳
        tlsPin: parsed.tlsSpkiSha256,
        // 可选中继的凭据：relayKey 只在这一次结果里出现，和 token 一样只进本机存储（地址之后经 relay.info 拿）
        relay: res && res.relay,
      });
      if (!conn) throw new RpcError('INTERNAL', 'the computer did not return a device credential');
      this.configure(conn);
      return {
        token: conn.token,
        origin: this.origin(),
        device: (res && res.device) || null,
        conn,
        tlsPin: conn.tlsPin,
      };
    } finally {
      link.close();
    }
  }

  // connect()：用保存的 token 握手，成功返回 hello。失败抛错（调用方决定是「未配对」还是「连不上」）。
  //
  // 原地址连不上（电脑换了 IP / 端口）时再用 discover() 找一次（见 adoptDiscovery）：只有保存了 token 与
  // 证书固定值的已配对手机才会走这条路，找到的地址也要等 hello 里的固定值对上了才算数。
  async connect() {
    this.load();
    if (!this.conn) {
      this.emit({ site: 'unpaired', reason: 'unpaired' });
      throw new RpcError('UNPAIRED', 'not paired');
    }
    this.emit({ site: 'connecting', reason: '' });
    this.closeLink();
    this.discovered = null;
    let link;
    try {
      link = await this.openLink(this.conn.token);
    } catch (e) {
      let found;
      try {
        found = await this.adoptDiscovery();
      } catch (disc) {
        // 发现了、但固定值对不上（pinMismatch）：不是「网络抖动」，不再试原地址，原因直接交给界面；
        // 保存的连接信息一个字节都不改。
        this.lastError = disc;
        this.emit({
          site: 'unreachable',
          reason: 'pinMismatch',
          error: disc.code,
          pinMismatch: disc.pinMismatch,
        });
        disc.found = true; // 调用方据此收掉 seen 里的定时轮询（见 index.html / app.js）
        throw disc;
      }
      if (!found && this.conn && this.conn.relay && this.conn.relay.url) {
        // 原地址与发现都不行：再试用户自己的中继（电脑也要开着、开着中继）
        try {
          found = { link: await this.openLink(this.conn.token, { relay: true }) };
        } catch {
          found = null;
        }
      }
      if (!found) {
        this.lastError = e;
        this.emit({ site: 'unreachable', reason: 'unreachable', error: e.code });
        throw e;
      }
      link = found.link;
    }
    try {
      const info = await this.hello(link);
      this.link = link;
      this.route = link.relay ? 'relay' : 'direct';
      if (!link.relay) await this.refreshRelayInfo(link, info);
      this.emit({ site: 'ready', reason: '', hello: info, via: this.route });
      return info;
    } catch (e) {
      link.close();
      this.lastError = e;
      const site =
        e && (e.code === 'UNAUTHORIZED' || e.code === 'DISCONNECTED')
          ? 'unreachable'
          : 'unreachable';
      this.emit({ site, reason: 'unreachable', error: e && e.code });
      throw e;
    }
  }

  // refreshRelayInfo：直连着的时候问一次 relay.info，记下中继地址与口令（关了就清掉地址，留着 key：
  // 电脑以后重新打开中继还能用）。旧的电脑没有这个方法、或出错，都当作没有中继，不影响连接。
  async refreshRelayInfo(link, info) {
    const c = this.conn;
    if (!c || !c.relay) return;
    const m = info && info.methods && info.methods['relay.info'];
    if (!m || m.status !== 'ready') return;
    let res;
    try {
      res = await link.request('relay.info');
    } catch {
      return;
    }
    const next =
      res && res.enabled && res.mailbox === c.relay.mailbox
        ? cleanRelay(Object.assign({}, c.relay, { url: res.url, access: res.accessSecret || '' }))
        : Object.assign({}, c.relay, { url: '', access: '' });
    if (next && (next.url !== c.relay.url || next.access !== c.relay.access)) {
      c.relay = next;
      this.save();
    }
  }

  // adoptDiscovery()：原地址连不上时，在一次发现结果里挨个试，找到固定值对得上的那台就换过去。
  //
  // 规则：
  //   - 只给已配对的手机用：保存的连接信息里没有 token 或没有证书固定值（tlsPin），就不发现、直接返回 null；
  //   - 只认 pin 与保存的固定值完全一样的候选（广告里的 pin 是公共信息，见 discovery.go）；不一样的干脆不试；
  //   - 候选带着保存的 token 去 openLink，握手成功后还要 hello.tls.spkiSha256 也等于保存的固定值才算数。
  //     浏览器里这个检查走的是 hello；原生外壳的 wsFactory 还会先按固定值校验证书；
  //   - 对上了才把 host / port 写进保存的连接信息（其余字段不动），记下 this.discovered 并返回 {link, ...}；
  //     没有候选、全都连不上 / 握手失败 → null（调用方照旧报「连不上」）；
  //   - 连上了但固定值对不上 → 抛 pinMismatch（不保存新地址，也不再去试后面的候选：可能有人在中途冒充）。
  async adoptDiscovery() {
    const c = this.conn;
    if (!c || !c.token || !c.tlsPin) return null;
    const want = c.tlsPin;
    let found;
    try {
      found = await this.discover();
    } catch {
      return null; // 发现本身失败（没有权限 / 组播不通）：就当没发现
    }
    const seen = new Set();
    const candidates = (Array.isArray(found) ? found : []).filter((h) => {
      if (!h || typeof h.host !== 'string' || !h.host) return false;
      if (!Number.isInteger(h.port) || h.port < 1 || h.port > 65535) return false;
      if (tlsPin(h.pin) !== want) return false;
      const key = `${h.host}:${h.port}`;
      if (seen.has(key)) return false;
      seen.add(key);
      return true;
    });
    // 顺序试，不并发：一条对上了就换过去，后面的不再拨
    for (const cand of candidates) {
      const conn = this.conn;
      if (!conn || conn.tlsPin !== want) return null; // 期间被撤销 / 重新配过对
      let link;
      try {
        link = await this.openLink(conn.token, {
          url: `wss://${cand.host}:${cand.port}/`,
          pin: want,
        });
      } catch {
        continue; // 这台连不上：试下一个
      }
      let info;
      try {
        info = await link.request('hello');
      } catch {
        link.close();
        continue;
      }
      const reported = tlsPin(info && info.tls && info.tls.spkiSha256);
      if (reported !== want) {
        link.close();
        // 连上了但公钥不是保存的那一把：不是这台电脑（或证书换了），地址不保存
        const err = new RpcError(
          'PIN_MISMATCH',
          'the computer at the discovered address is not the paired one',
        );
        err.pinMismatch = { saved: want, reported };
        throw err;
      }
      this.helloInfo = info || null;
      this.pinMismatch = null;
      if (info && info.deviceId && conn.deviceId && info.deviceId !== conn.deviceId) {
        conn.deviceId = info.deviceId; // 与 hello() 一致：设备被撤销后重新配对，按新身份记下
      }
      conn.host = cand.host;
      conn.port = cand.port;
      this.save();
      this.discovered = { host: cand.host, port: cand.port, via: 'mdns' };
      return { link, hello: info || null, host: cand.host, port: cand.port, via: 'mdns' };
    }
    return null;
  }

  // ---- 设备 ----
  async listDevices() {
    const link = this.link;
    if (!link) throw new RpcError('DISCONNECTED', 'not connected');
    const res = await link.request('devices.list');
    this.devices = (res && res.devices) || [];
    return this.devices;
  }

  // revokeDevice(id)：撤销一台手机。协议只允许撤自己（别的 id 由服务端回 FORBIDDEN）；手机页面上也只提供
  // 这一种操作。撤掉的是自己时凭据立即作废：清掉本地保存的 token、断开所有连接。
  // 是不是自己只看本机保存的 deviceId：服务端没有把 self 放在响应里，而撤自己之后连接会被断开。
  async revokeDevice(id) {
    const link = this.link;
    if (!link) throw new RpcError('DISCONNECTED', 'not connected');
    const self = !!(this.conn && this.conn.deviceId === id);
    await link.request('devices.revoke', { id });
    if (self) this.forget('revoked');
    else await this.listDevices().catch(() => {});
    return { self };
  }

  // ---- 会话列表 ----
  async refreshSessions() {
    const link = this.link;
    if (!link) throw new RpcError('DISCONNECTED', 'not connected');
    const res = await link.request('sessions.list');
    this.sessions = ((res && res.sessions) || []).slice();
    this.cacheSessions();
    this.emit({ sessionsAt: this.now() });
    return this.sessions;
  }

  // ---- 一个会话的实时连接（history / backfill / subscribe / send / cancel / approve / reject） ----
  //
  // openStream(id) 的流程（顺序有讲究）：
  //   1. sessions.subscribe {sessionId, after: 上次的水位}：返回 watermark 与 replay（after 之后的事件），
  //      顺带返回当前的批准卡；
  //   2. 按 seq 把 replay 并进转录（去重）；
  //   3. 若上次的转录已经完整（不是大段截断），再拉一次 sessions.history 补齐老消息。
  //      中途有事件进来时 watermark 也往前走，history 的返回会带上最新的 watermark，不会把水位往回退。
  async openStream(id, opts = {}) {
    const link = this.link;
    if (!link) throw new RpcError('DISCONNECTED', 'not connected');
    if (this.streams.has(id)) this.closeStream(id);
    const cached = this.cachedTranscript(id);
    const st = {
      id,
      c: link,
      active: false,
      reconnect: opts.reconnect !== false,
      watermark: cached.watermark || 0,
      messages: cached.messages.slice(),
      approvals: cached.approvals.slice(),
      seen: cached.seen,
      summary: cached.summary,
      needFull: !!opts.needFull || !cached.complete,
      more: cached.more,
      retryTimer: null,
      failures: 0,
    };
    this.streams.set(id, st);
    await this._subscribe(st, { initial: true });
    st.active = true;
    st.failures = 0;
    return st;
  }

  async _subscribe(st, { initial }) {
    const params = { sessionId: st.id };
    if (st.watermark > 0) params.after = st.watermark;
    const res = await st.c.request('sessions.subscribe', params);
    st.active = true;
    if (res && res.session) this.mergeSummary(res.session);
    if (res && Array.isArray(res.approvals)) st.approvals = res.approvals.slice();
    if (res && Array.isArray(res.replay)) {
      for (const ev of res.replay) this.applyEvent(st.id, ev.type || ev.event, ev);
    }
    if (res && Number.isFinite(res.watermark) && res.watermark > st.watermark)
      st.watermark = res.watermark;
    this.cacheTranscript(st.id);
    this.emit({ stream: { id: st.id, phase: 'subscribed' } });
    if (initial || st.needFull) {
      await this._history(st, !!initial).catch(() => {});
    }
  }

  async _history(st, initial) {
    st.needFull = false;
    const res = await st.c.request('sessions.history', { sessionId: st.id, after: 0 });
    if (!res) return;
    const msgs = Array.isArray(res.events) ? res.events : [];
    if (initial) {
      // 第一次：以电脑上的转录为准，再并入订阅期间新到的、computer 还没收进 history 的消息
      const live = st.messages.filter((m) => m._live && m.seq);
      st.messages = msgs.slice();
      for (const m of live) mergeMessage(st, m);
      st._trimmed = !!(res.more && msgs.length);
    } else if (res.more || st.messages.some((m) => m._trim)) {
      // 机器上还有更早的消息（门面只给最新 200 条）：并入本地缓存的更早部分
      const have = new Set(st.messages.map((m) => m.id).filter(Boolean));
      const older = msgs.filter((m) => !m.id || !have.has(m.id));
      st.messages = older.concat(st.messages);
    }
    st.more = !!res.more;
    if (res.session) this.mergeSummary(res.session);
    if (Array.isArray(res.approvals)) {
      const answered = new Set(st.messages.filter((m) => m._approval).map((m) => m._approvalId));
      st.approvals = res.approvals.filter((a) => !answered.has(a.id));
    }
    if (Number.isFinite(res.watermark) && res.watermark > st.watermark)
      st.watermark = res.watermark;
    this.cacheTranscript(st.id);
    this.emit({ history: { id: st.id, at: this.now() } });
  }

  closeStream(id) {
    const st = this.streams.get(id);
    if (!st) return;
    st.active = false;
    st.reconnect = false;
    if (st.retryTimer) clearTimeout(st.retryTimer);
    st.retryTimer = null;
    this.streams.delete(id);
    st.c.close();
  }

  // _streamLost：一条会话连接断了（切后台 / 网络 / 电脑那边断开）：立刻标成断开（不再说在跑 / 在流），
  // 在线状态下按退避重连；转录保留在本地，只读。
  _streamLost(st, err) {
    st.active = false;
    this.emit({ stream: { id: st.id, phase: 'lost', error: err && err.code } });
    if (!st.reconnect || st.retryTimer || !this.online) return;
    const delay = Math.min(30000, 1000 * Math.pow(2, st.failures++));
    st.retryTimer = setTimeout(async () => {
      st.retryTimer = null;
      try {
        st.c = await this.openLink(this.conn.token);
        st.c.onclose = null;
        await this._subscribe(st, { initial: false });
        st.failures = 0;
        this.emit({ stream: { id: st.id, phase: 'resumed' } });
      } catch (e) {
        this._streamLost(st, e);
      }
    }, delay);
  }

  // ---- 事件与转录 ----
  applyEvent(id, type, data) {
    const st = this.streams.get(id);
    if (!st) return;
    const seq = Number(data.seq) || 0;
    if (seq && seq <= st.watermark) {
      // 已经处理过（重连后的 replay / history 带回来的）：只按 id 取更新的半截回答
      if (type === 'session.message' && data.message)
        mergeMessage(st, Object.assign({}, data.message, { seq }));
      this.cacheTranscript(id);
      return;
    }
    if (seq) st.watermark = seq;
    switch (type) {
      case 'session.message':
        if (data.message) mergeMessage(st, Object.assign({}, data.message, { seq, _live: true }));
        if (st.summary && data.message && !data.message.partial) st.summary.status = 'running';
        break;
      case 'session.approval':
        if (data.approval) this._addApproval(st, data.approval);
        break;
      case 'session.approvalResolved':
        this._resolveApproval(st, data.approvalId, data.decision);
        break;
      case 'session.update':
        this.mergeSummary(data);
        break;
      case 'session.error':
        st.messages.push({
          id: `error-${seq}`,
          role: 'system',
          text: typeof data.message === 'string' ? data.message : 'Error',
          timestamp: this.now(),
          _error: true,
        });
        if (st.summary) st.summary.status = 'error';
        break;
      default:
        break;
    }
    this.cacheTranscript(id);
    // 页内提示：只给「新」事件（上面的去重 / replay 已经筛过），并且只在这条流还活着时（断线后不再说还在跑）
    if (this.streamEvents) {
      try {
        this.streamEvents(
          { id, type, seq, active: !!st.active, online: this.online, at: this.now() },
          data || {},
        );
      } catch {
        /* 界面自己的错误不影响协议 */
      }
    }
    this.emit({ event: { id, type, seq } });
  }

  _addApproval(st, a) {
    if (!a || !a.id) return;
    if (st.approvals.some((x) => x.id === a.id)) return;
    st.approvals.push({
      id: a.id,
      kind: a.kind === 'plan' ? 'plan' : 'tool',
      summary: a.summary || '',
      toolName: a.toolName || '',
    });
    if (st.summary) {
      st.summary.pendingApprovals = st.approvals.length;
      st.summary.status = 'waitingApproval';
    }
    this.mergeSummary(st.summary);
  }

  _resolveApproval(st, approvalId, decision) {
    const i = st.approvals.findIndex((a) => a.id === approvalId);
    if (i >= 0) st.approvals.splice(i, 1);
    st.messages.push({
      id: `approval-${approvalId}`,
      role: 'system',
      text: `${decision === 'allow' ? 'Allowed' : decision === 'expired' ? 'Approval expired' : 'Rejected'}: ${
        st.messages.find((m) => m._approvalId === approvalId)?._approvalSummary || approvalId
      }`,
      timestamp: this.now(),
      _approvalId: approvalId,
    });
    if (st.summary) {
      const s = st.summary;
      s.pendingApprovals = st.approvals.length;
      if (s.status === 'waitingApproval' && st.approvals.length === 0) s.status = 'running';
      this.mergeSummary(s);
    }
  }

  mergeSummary(summary) {
    if (!summary || !summary.id) return;
    const i = this.sessions.findIndex((s) => s.id === summary.id);
    if (i >= 0) this.sessions[i] = Object.assign({}, this.sessions[i], summary);
    else this.sessions.push(Object.assign({}, summary));
    for (const [, st] of this.streams) {
      if (st.id === summary.id) st.summary = Object.assign({}, st.summary || {}, summary);
    }
    this.cacheSessions();
    this.cacheTranscript(summary.id);
    this.emit({ summary: summary.id });
  }

  // ---- 读缓存（断线时不联网） ----
  cachedSessions() {
    try {
      const raw = this.store.cacheGet
        ? this.store.cacheGet('sessions')
        : this.store.get('sessions');
      const list = raw ? JSON.parse(raw) : [];
      return Array.isArray(list) ? list : [];
    } catch {
      return [];
    }
  }

  cachedTranscript(id) {
    let raw;
    try {
      raw = this.store.cacheGet ? this.store.cacheGet('t:' + id) : this.store.get('t:' + id);
    } catch {
      raw = null;
    }
    let t;
    try {
      t = raw ? JSON.parse(raw) : null;
    } catch {
      t = null;
    }
    const messages = (t && Array.isArray(t.messages) ? t.messages : []).slice();
    return {
      watermark: (t && Number(t.watermark)) || 0,
      messages,
      approvals: (t && Array.isArray(t.approvals) ? t.approvals : []).slice(),
      seen: new Set((t && Array.isArray(t.seen) ? t.seen : []).map(String)),
      complete: !!(t && t.complete),
      more: !!(t && t.more),
      summary: (t && t.summary) || null,
      at: (t && t.at) || 0,
    };
  }

  cacheSessions() {
    const write = this.store.cacheSet || this.store.set;
    try {
      write('sessions', JSON.stringify(this.sessions.slice(0, 200)));
    } catch {
      /* 配额满了：缓存只是锦上添花 */
    }
  }

  cacheTranscript(id) {
    const st = this.streams.get(id);
    if (!st) return;
    const write = this.store.cacheSet || this.store.set;
    const seen = Array.from(st.seen).slice(-500);
    const body = {
      watermark: st.watermark,
      messages: compactMessages(st.messages),
      approvals: st.approvals,
      seen,
      complete: !st.needFull && !st._trimmed,
      more: st.more,
      summary: st.summary,
      at: this.now(),
    };
    try {
      write('t:' + id, JSON.stringify(body));
    } catch {
      st._trimmed = true;
    }
  }
}

// ---- 模块级工具（纯函数，便于单测；原生外壳也能直接用） ----

// encodeTranscript / decodeTranscript 之外，这里只留协议层真正需要的两个：
//   - mergeEvent：把一个事件并进一份转录（界面重放用，与 PhoneClient 内部同一套规则）；
//   - compactMessages：写缓存前压缩。

export function emptyTranscript(watermark = 0) {
  return { watermark, messages: [], approvals: [], seen: new Set() };
}

// mergeMessage(t, msg)：按 id 合并；返回 {added, updated}。
// 没有 id 的帧（电脑给的消息可以没有 id）按顺序追加。按 id 续同一轮流式回答：
//   - 已落定的那条之后又来 partial（续写 / 下一轮）：新的那条接在后面，不覆盖已经落定的文字；
//   - 已有 partial 的，用新文字替换；没有已有半截时新来的 partial 也接在后面。
export function mergeMessage(t, msg) {
  msg = Object.assign({}, msg);
  const idx = msg.id ? t.messages.findIndex((m) => m.id === msg.id) : -1;
  if (idx >= 0) {
    const cur = t.messages[idx];
    if (cur.partial) {
      t.messages[idx] = msg;
      return { added: false, updated: true, index: idx };
    } else if (msg.partial) {
      t.messages.splice(idx + 1, 0, msg);
      return { added: true, updated: false, index: idx + 1 };
    }
    t.messages[idx] = msg;
    return { added: false, updated: true, index: idx };
  }
  t.messages.push(msg);
  return { added: true, updated: false, index: t.messages.length - 1 };
}

// compactMessages：缓存只留最新 max 条；被截断时返回的数组带 _trim 标记（之后 history 会补更早的）。
export function compactMessages(messages, max = 300) {
  if (messages.length <= max) return messages.slice();
  const out = messages.slice(messages.length - max);
  out[0] = Object.assign({}, out[0], { _trim: true });
  return out;
}

// ---- 页内提示（不是系统通知，不申请通知权限）----
//
// createHintTracker()：由订阅着的事件流决定要不要出一条页内提示（页内 toast / 横幅，见 app.js 的 showToast）。
// 纯函数（没有 DOM、没有计时器），单测在 pwa_protocol.test.mjs。
//
//   sync(id, summary)：界面每帧（render）把会话摘要交给它，对齐「事件到达之前看到的状态」；
//     先 sync 再 feed。断线时页面传 null，状态回到未知（idle）。
//   setOnline(online)：断线时把状态清成未知：断线前后看到的那次「running → idle」是降级显示出来的，
//     不是电脑说结束了，不能拿它报「这一轮结束了」。
//   feed(info, data)：info 是 PhoneClient 的 streamEvents 给的那一份（{id, type, seq, active, online}，
//     见 applyEvent），data 是事件 data（线上原样：sessions.go 的 withSession）。
//     返回 {kind: 'approval' | 'turnDone' | 'error', title, text, sessionId, approvalId?} 或 null。
//     事件 data 按线上的形状来（sessions.go 的 withSession）：session.approval 是 {approval: PendingApproval}，
//     session.error 是 {message}，session.update 就是 SessionSummary（末尾再加 sessionId / type / seq）。
//   noteUserTurn(id)：手机自己发了一条消息（sessions.send 成功）：之后的 running 是用户引起的。
//
// 规则（只用协议已经推的事件，不发明第二条通道）：
//   - 只在流活着（active + online）时提示：断线后补回来的 replay 不知道是什么时候发生的，不能当成「刚刚」，
//     也不拿它说「还在跑」；
//   - 「等你批准」每次等待只报一次：before 不是 waitingApproval、after 是（session.approval，带 id），
//     或 session.update 的状态变成 waitingApproval，才报；处理之后再等会重新报；
//   - 「这一轮结束了」：状态从 running / waitingApproval 回到 idle 报一次（session.update）；
//   - 用户自己点发送引起的一轮不报「开始了」（本来就是自己在等）；这一轮结束时照样报「结束了」；
//   - session.error 报一次出错；session.approvalResolved 不报（那是界面自己点 / 在电脑上处理了的结果）。
export function createHintTracker() {
  const states = new Map(); // sessionId -> idle | running | waitingApproval | error
  const seenApprovals = new Map(); // sessionId -> Set(approvalId)：同一张卡只提示一次
  let online = true;

  const norm = (s) => (s === 'running' || s === 'waitingApproval' || s === 'error' ? s : 'idle');

  function setOnline(v) {
    if (online === !!v) return;
    online = !!v;
    if (!online) for (const id of states.keys()) states.set(id, 'idle');
  }

  function sync(id, summary) {
    if (!id) return;
    states.set(id, norm(summary && summary.status));
  }

  function noteUserTurn(id) {
    if (id) states.set(id, 'idle'); // 下一拍 running 是用户自己发的那一轮
  }

  function feed(info, data) {
    if (!info || !info.active || !info.online || !info.id) return null;
    const id = info.id;
    const s = data || {};
    const was = norm(states.get(id));
    let hint = null;
    switch (info.type) {
      case 'session.approval': {
        // 线上是 {approval: PendingApproval}（见 sessions.go 的 withSession）；扁平的写法也认
        const a = (data && data.approval) || data || {};
        if (!a.id) return null; // 没有 id 的帧：不改状态、不提示
        states.set(id, 'waitingApproval');
        // 按卡片 id 去重：同一张卡的重复帧不再提示；还没处理完又来一张新卡，照样提示
        let seen = seenApprovals.get(id);
        if (!seen) seenApprovals.set(id, (seen = new Set()));
        if (seen.has(String(a.id))) return null;
        seen.add(String(a.id));
        if (seen.size > 200) seen.delete(seen.values().next().value);
        hint = {
          kind: 'approval',
          sessionId: id,
          approvalId: String(a.id),
          title: a.kind === 'plan' ? '计划在等你批准' : '在等你批准',
          text:
            (a.kind === 'plan' ? '在电脑上批准这份计划' : `允许运行 ${a.toolName || '工具'}？`) +
            (a.summary ? `\n${a.summary}` : ''),
        };
        break;
      }
      case 'session.update': {
        const next = norm(s.status);
        if (next === 'waitingApproval' && was !== 'waitingApproval') {
          hint = {
            kind: 'approval',
            sessionId: id,
            title: '在等你批准',
            text:
              s.pendingApprovals > 1 ? `有 ${s.pendingApprovals} 项在等你批准` : '有一项在等你批准',
          };
        } else if (next === 'idle' && (was === 'running' || was === 'waitingApproval')) {
          hint = {
            kind: 'turnDone',
            sessionId: id,
            title: '这一轮结束了',
            text: s.title ? `${s.title}：这一轮结束了` : '这一轮结束了',
          };
        }
        states.set(id, next);
        break;
      }
      case 'session.error':
        states.set(id, 'error');
        hint = {
          kind: 'error',
          sessionId: id,
          title: '这一轮出错了',
          text: typeof s.message === 'string' && s.message ? s.message : '这一轮出错了',
        };
        break;
      default:
        // session.message / session.approvalResolved：不改状态、不提示。
        // （用户发的消息不是「这一轮结束」；批准结果由事件流里的 update 反映。）
        return null;
    }
    return hint;
  }

  return { sync, setOnline, noteUserTurn, feed };
}

// displayedStatus(summary, {online, live})：见 PhoneClient.displayedStatus；断线时 running 一律降成 idle。
export function displayedStatus(summary, env) {
  if (!summary) return '';
  const offline = !env || !env.online;
  if (offline) return summary.status === 'waitingApproval' ? 'waitingApproval' : 'idle';
  if (summary.status === 'running' && !env.live) return 'idle';
  return summary.status;
}
