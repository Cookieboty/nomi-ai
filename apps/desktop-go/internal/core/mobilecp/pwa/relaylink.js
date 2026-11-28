// relaylink.js：手机经可选的自托管中继连回电脑（docs/features/mobile-control-reachability.md）。
//
// openRelaySocket() 返回一个「WebSocket 形状」的对象（onopen / onmessage / onclose / onerror / send / close /
// protocol），PhoneClient.openLink 不用知道下面是中继：
//
//   1. 以 phone 角色连 `<中继>/v1/mailbox/<mailboxId>`，子协议带 nomi-relay.v1、角色、relayAuth（都由 relayKey
//      派生，见 relaycrypto.js），运营方设了访问口令时再带 nomi-relay-access.<口令>；
//   2. 发 'P' 握手帧，等电脑回 'D' 握手帧，两边各出一半盐建会话密钥；
//   3. 第一条加密消息是 relay.auth {token}：中继上的连接只有它能换到设备身份（电脑那边还核对 token 属于
//      这个邮箱的设备）；成功了才触发 onopen、protocol 才是 mobilecp.v1；
//   4. 之后 send(text) 加密成数据帧发出，收到的数据帧解密后以 {data: text} 交给 onmessage。
//
// 中继只看到密文；解不开 / 重放 / 篡改的帧直接丢掉。发送按调用顺序串行：加密是异步的，counter 在 seal 时就分好，
// 先封好的帧必须先发出去，否则电脑会把晚到的小 counter 当重放丢掉。
import {
  ROLE_DESKTOP,
  ROLE_PHONE,
  derive,
  isHandshake,
  newHandshake,
  newSession,
  parseHandshake,
} from './relaycrypto.js';

export const RELAY_PROTOCOL = 'nomi-relay.v1';
export const RELAY_PATH = '/v1/mailbox/';
export const RELAY_AUTH_METHOD = 'relay.auth';
const PHONE_PROTOCOL = 'mobilecp.v1';
const AUTH_ID = 'relay-auth';
const ACCESS_RE = /^[A-Za-z0-9._~-]{1,256}$/;

const enc = new TextEncoder();
const dec = new TextDecoder();

export function b64urlToBytes(s) {
  if (typeof s !== 'string' || !/^[A-Za-z0-9_-]+$/.test(s)) return null;
  const pad = s.length % 4 === 2 ? '==' : s.length % 4 === 3 ? '=' : '';
  try {
    const bin = atob(s.replace(/-/g, '+').replace(/_/g, '/') + pad);
    const out = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
    return out;
  } catch {
    return null;
  }
}

// isRelayUrl：与内核 CleanRelayURL 同一条规则（wss://，ws:// 只给本机回环）
export function isRelayUrl(raw) {
  if (typeof raw !== 'string' || !raw) return false;
  let u;
  try {
    u = new URL(raw);
  } catch {
    return false;
  }
  if (!u.hostname || u.username || u.password || u.search || u.hash) return false;
  if (u.protocol === 'wss:') return true;
  if (u.protocol !== 'ws:') return false;
  const h = u.hostname.replace(/^\[|\]$/g, '').toLowerCase();
  return h === 'localhost' || h === '::1' || /^127\.\d+\.\d+\.\d+$/.test(h);
}

// openRelaySocket({wsFactory, url, relayKey, mailbox, token, accessSecret?, timeoutMs?})
//   relayKey：base64url 字符串或 32 字节 Uint8Array；mailbox：配对时拿到的邮箱名（要与 relayKey 派生的一致）
export function openRelaySocket(opts) {
  const sock = {
    protocol: '',
    readyState: 0,
    onopen: null,
    onmessage: null,
    onclose: null,
    onerror: null,
    send: () => {
      throw new Error('relay socket is not open');
    },
    close: () => finish(),
  };
  let raw = null;
  let session = null;
  let ready = false;
  let done = false;
  let sendChain = Promise.resolve();
  let phoneSalt = null;
  let relayKey = null; // 校验过的 32 字节 key（只在这个闭包里）
  const timer = setTimeout(() => finish(), opts.timeoutMs || 12000);

  function finish() {
    if (done) return;
    done = true;
    clearTimeout(timer);
    sock.readyState = 3;
    try {
      if (raw) raw.close();
    } catch {
      /* 已经关了 */
    }
    const cb = sock.onclose;
    if (typeof cb === 'function') cb({ code: 1006, reason: '' });
  }

  function sealAndSend(text) {
    const s = session;
    const run = sendChain.then(async () => {
      if (done || !s) return;
      const frame = await s.seal(enc.encode(text));
      if (!frame) {
        finish(); // counter 用完：换一条新连接（重新握手）
        return;
      }
      if (!done) raw.send(frame);
    });
    sendChain = run.catch(() => finish());
    return run;
  }

  async function onBinary(bytes) {
    if (isHandshake(bytes)) {
      if (session) {
        finish(); // 电脑不会主动重握手；会话中途来的握手帧当成异常，断开重来
        return;
      }
      const hs = parseHandshake(bytes);
      if (hs.role !== ROLE_DESKTOP) return;
      session = await newSession({
        relayKey,
        role: ROLE_PHONE,
        desktopSalt: hs.salt,
        phoneSalt,
        mailboxId: opts.mailbox,
      });
      sealAndSend(
        JSON.stringify({
          v: 1,
          id: AUTH_ID,
          method: RELAY_AUTH_METHOD,
          params: { token: opts.token },
        }),
      );
      return;
    }
    if (!session) return;
    let text;
    try {
      text = dec.decode(await session.open(bytes));
    } catch {
      return; // 解不开 / 重放 / 篡改：丢掉
    }
    if (!ready) {
      let f;
      try {
        f = JSON.parse(text);
      } catch {
        return;
      }
      if (!f || f.id !== AUTH_ID) return;
      if (f.error || !f.result || f.result.ok !== true) {
        finish();
        return;
      }
      ready = true;
      clearTimeout(timer);
      sock.protocol = PHONE_PROTOCOL;
      sock.readyState = 1;
      sock.send = (t) => {
        if (done) throw new Error('relay socket is closed');
        sealAndSend(String(t));
      };
      if (typeof sock.onopen === 'function') sock.onopen({});
      return;
    }
    if (typeof sock.onmessage === 'function') sock.onmessage({ data: text });
  }

  (async () => {
    const key = typeof opts.relayKey === 'string' ? b64urlToBytes(opts.relayKey) : opts.relayKey;
    if (!(key instanceof Uint8Array) || key.length !== 32 || !opts.token || !isRelayUrl(opts.url)) {
      throw new Error('relay credentials are incomplete');
    }
    const { mailboxId, relayAuth } = await derive(key);
    if (mailboxId !== opts.mailbox) throw new Error('relay key does not match the mailbox');
    relayKey = key;
    const protos = [RELAY_PROTOCOL, 'nomi-relay-role.phone', 'nomi-relay-auth.' + relayAuth];
    if (opts.accessSecret) {
      if (!ACCESS_RE.test(opts.accessSecret)) throw new Error('bad relay access secret');
      protos.push('nomi-relay-access.' + opts.accessSecret);
    }
    if (done) return;
    raw = opts.wsFactory(opts.url.replace(/\/+$/, '') + RELAY_PATH + mailboxId, protos);
    raw.binaryType = 'arraybuffer';
    raw.onopen = () => {
      const hs = newHandshake(ROLE_PHONE);
      phoneSalt = hs.salt;
      raw.send(hs.frame);
    };
    // 按到达顺序处理：解密是异步的，后来的帧不能抢在前面的帧之前交给上层
    let recvChain = Promise.resolve();
    raw.onmessage = (ev) => {
      const d = ev.data;
      let bytes = null;
      if (d instanceof ArrayBuffer) bytes = new Uint8Array(d);
      else if (ArrayBuffer.isView(d)) bytes = new Uint8Array(d.buffer, d.byteOffset, d.byteLength);
      if (!bytes) return; // 中继只转发二进制帧
      recvChain = recvChain.then(() => onBinary(bytes)).catch(() => finish());
    };
    raw.onclose = () => finish();
    raw.onerror = () => {
      if (typeof sock.onerror === 'function' && !ready) sock.onerror({});
      finish();
    };
  })().catch(() => {
    // 异步失败放到下一拍：调用方此时已经挂好了 onclose
    setTimeout(() => finish(), 0);
  });

  return sock;
}
