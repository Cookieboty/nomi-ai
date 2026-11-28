// relaycrypto.js — 可选中继（三期）的端到端加密，与 Go 的 internal/core/mobilecp/relaycrypto 同规格。
//
// 只用 WebCrypto（crypto.subtle：HKDF + AES-256-GCM），浏览器与 Node ≥ 20 里都能跑；没有 DOM 依赖，
// 也不 import 任何别的东西。所有字节都是 Uint8Array，API 全是 async。
//
// 输入与输出（见 docs/design/mobile-control-plane.md「可选中继（三期）：端到端加密」）：
//   - relayKey：配对时生成的 32 个随机字节（newRelayKey()），桌面与这台手机各存一份，与设备 token 分开。
//   - derive() 用 HKDF-SHA256（salt 为空，ikm = relayKey）得到：
//       mailboxId（info "nomi-mobilecp-relay/v1/mailbox"，16 字节，base64url 无补位）—— 给中继的邮箱名；
//       relayAuth（info "nomi-mobilecp-relay/v1/auth"，32 字节，base64url 无补位）—— 加入邮箱的能力。
//   - newHandshake(role) 每次连接发一帧：1 字节 0x01 + 1 字节角色（'D' 桌面 / 'P' 手机）+ 32 字节随机盐。
//   - newSession({relayKey, role, desktopSalt, phoneSalt, mailboxId})：salt = desktopSalt || phoneSalt，
//     info ".../d2p"（桌面→手机）与 ".../p2d"（手机→桌面）得到一对 AES-256-GCM 密钥。
//   - 数据帧：1 字节 0x01 + 8 字节大端 counter + 密文与 tag；nonce = 4 个 0 || counter；
//     AAD = 版本 || 发送方角色 || mailboxId（ASCII）。明文是一条 mobilecp.v1 JSON 消息。
//
// 错误：RelayCryptoError，code 是 'BAD_FRAME' / 'AUTH' / 'REPLAY' / 'KEY'，与 Go 的 ErrBadFrame /
// ErrAuth / ErrReplay / ErrKey 一一对应。错误消息不带密钥、盐或明文。

export const VERSION = 0x01;
export const ROLE_DESKTOP = 0x44; // 'D'
export const ROLE_PHONE = 0x50; // 'P'

export const KEY_SIZE = 32;
export const SALT_SIZE = 32;
export const MAILBOX_ID_SIZE = 16;
export const RELAY_AUTH_SIZE = 32;

export const INFO_MAILBOX = 'nomi-mobilecp-relay/v1/mailbox';
export const INFO_AUTH = 'nomi-mobilecp-relay/v1/auth';
export const INFO_D2P = 'nomi-mobilecp-relay/v1/d2p';
export const INFO_P2D = 'nomi-mobilecp-relay/v1/p2d';

const HANDSHAKE_SIZE = 1 + 1 + SALT_SIZE; // 34
const DATA_HEADER = 1 + 8; // 版本 + counter
const NONCE_SIZE = 12;
const TAG_SIZE = 16;

export class RelayCryptoError extends Error {
  /**
   * @param {'BAD_FRAME'|'AUTH'|'REPLAY'|'KEY'} code
   * @param {string} message
   */
  constructor(code, message) {
    super(message || code);
    this.name = 'RelayCryptoError';
    this.code = code;
  }
}

// WebCrypto 的宿主对象（crypto）：getRandomValues 与 subtle 都从它取。
function webcrypto() {
  const c = globalThis.crypto;
  if (!c || !c.subtle || typeof c.getRandomValues !== 'function') {
    throw new RelayCryptoError('KEY', 'WebCrypto unavailable');
  }
  return c;
}

function asBytes(value, name) {
  if (!(value instanceof Uint8Array)) {
    throw new RelayCryptoError('BAD_FRAME', `${name} must be a Uint8Array`);
  }
  return value;
}

function isRole(role) {
  return role === ROLE_DESKTOP || role === ROLE_PHONE;
}

function encodeB64url(bytes) {
  let bin = '';
  for (let i = 0; i < bytes.length; i++) bin += String.fromCharCode(bytes[i]);
  return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

// HKDF-SHA256（salt 为空，ikm = relayKey）输出 length 字节。
async function deriveKeyBytes(relayKey, salt, info, length) {
  if (!(relayKey instanceof Uint8Array) || relayKey.length !== KEY_SIZE) {
    throw new RelayCryptoError('KEY', 'relay key must be 32 bytes');
  }
  const c = webcrypto();
  const ikm = await c.subtle.importKey('raw', relayKey, 'HKDF', false, ['deriveBits']);
  const bits = await c.subtle.deriveBits(
    {
      name: 'HKDF',
      hash: 'SHA-256',
      salt: salt ?? new Uint8Array(0),
      info: new TextEncoder().encode(info),
    },
    ikm,
    length * 8,
  );
  return new Uint8Array(bits);
}

async function importAesKey(raw) {
  return webcrypto().subtle.importKey('raw', raw, { name: 'AES-GCM' }, false, [
    'encrypt',
    'decrypt',
  ]);
}

/** 生成一把新的 relayKey（32 个随机字节）。配对时生成一次。 */
export function newRelayKey() {
  const k = new Uint8Array(KEY_SIZE);
  webcrypto().getRandomValues(k);
  return k;
}

/** 从 relayKey 派生 {mailboxId, relayAuth}（都是 base64url 无补位字符串）。 */
export async function derive(relayKey) {
  const mb = await deriveKeyBytes(relayKey, null, INFO_MAILBOX, MAILBOX_ID_SIZE);
  const auth = await deriveKeyBytes(relayKey, null, INFO_AUTH, RELAY_AUTH_SIZE);
  return { mailboxId: encodeB64url(mb), relayAuth: encodeB64url(auth) };
}

/** 本边握手帧：返回 {frame, salt}（frame 发出去，salt 用来算会话密钥）。 */
export function newHandshake(role) {
  if (!isRole(role)) {
    throw new RelayCryptoError('BAD_FRAME', 'unknown role');
  }
  const salt = new Uint8Array(SALT_SIZE);
  webcrypto().getRandomValues(salt);
  const frame = new Uint8Array(HANDSHAKE_SIZE);
  frame[0] = VERSION;
  frame[1] = role;
  frame.set(salt, 2);
  return { frame, salt };
}

/** 解析对端握手帧，返回 {role, salt}。版本 / 长度 / 角色不对抛 BAD_FRAME。 */
/** counter 上限：数据帧第 2 个字节（counter 最高字节）恒为 0，才能与握手帧区分（同 Go 的 MaxCounter）。 */
export const MAX_COUNTER = (1n << 56n) - 1n;

/** isHandshake：是不是握手帧（34 字节、版本 0x01、第 2 个字节是 'D' / 'P'）。数据帧的第 2 个字节恒为 0。 */
export function isHandshake(frame) {
  return (
    frame instanceof Uint8Array &&
    frame.length === HANDSHAKE_SIZE &&
    frame[0] === VERSION &&
    (frame[1] === ROLE_DESKTOP || frame[1] === ROLE_PHONE)
  );
}

export function parseHandshake(frame) {
  asBytes(frame, 'handshake frame');
  if (frame.length !== HANDSHAKE_SIZE) {
    throw new RelayCryptoError('BAD_FRAME', `handshake length ${frame.length}`);
  }
  if (frame[0] !== VERSION) {
    throw new RelayCryptoError('BAD_FRAME', 'handshake version');
  }
  const role = frame[1];
  if (!isRole(role)) {
    throw new RelayCryptoError('BAD_FRAME', 'handshake role');
  }
  return { role, salt: frame.slice(2) };
}

// counter 用 BigInt（8 字节大端，不会在 2^53 处悄悄丢精度）；错误消息里转成十进制字符串。
function nonceFor(counter) {
  const n = new Uint8Array(NONCE_SIZE);
  new DataView(n.buffer).setBigUint64(4, counter, false);
  return n;
}

/**
 * 建一条已握手的连接方向。role 是本边角色：桌面用 ROLE_DESKTOP（seal = 桌面→手机），
 * 手机用 ROLE_PHONE（seal = 手机→桌面）。返回 {seal(bytes), open(frame), mailboxId}，都是 Promise / 同步字段。
 */
export async function newSession({ relayKey, role, desktopSalt, phoneSalt, mailboxId }) {
  if (!(relayKey instanceof Uint8Array) || relayKey.length !== KEY_SIZE) {
    throw new RelayCryptoError('KEY', 'relay key must be 32 bytes');
  }
  if (!isRole(role)) {
    throw new RelayCryptoError('BAD_FRAME', 'unknown role');
  }
  if (
    !(desktopSalt instanceof Uint8Array) ||
    desktopSalt.length !== SALT_SIZE ||
    !(phoneSalt instanceof Uint8Array) ||
    phoneSalt.length !== SALT_SIZE
  ) {
    throw new RelayCryptoError('BAD_FRAME', 'salt length');
  }
  if (typeof mailboxId !== 'string' || mailboxId === '') {
    throw new RelayCryptoError('BAD_FRAME', 'empty mailbox id');
  }
  const salt = new Uint8Array(2 * SALT_SIZE);
  salt.set(desktopSalt, 0);
  salt.set(phoneSalt, SALT_SIZE);
  const d2p = await importAesKey(await deriveKeyBytes(relayKey, salt, INFO_D2P, KEY_SIZE));
  const p2d = await importAesKey(await deriveKeyBytes(relayKey, salt, INFO_P2D, KEY_SIZE));
  const sendKey = role === ROLE_DESKTOP ? d2p : p2d;
  const recvKey = role === ROLE_DESKTOP ? p2d : d2p;

  // AAD 绑的是帧里那个发送方角色：同一条连接上，本边发出去的帧收端按本边角色验，对端发来的帧按对端角色验。
  const peerRole = role === ROLE_DESKTOP ? ROLE_PHONE : ROLE_DESKTOP;
  const aadFor = (senderRole) => {
    const aad = new Uint8Array(2 + mailboxId.length);
    aad[0] = VERSION;
    aad[1] = senderRole;
    for (let i = 0; i < mailboxId.length; i++) aad[2 + i] = mailboxId.charCodeAt(i) & 0xff;
    return aad;
  };
  const sendAad = aadFor(role);
  const recvAad = aadFor(peerRole);

  let lastSent = 0n;
  let lastRecv = 0n;
  let recvInit = false;
  // open 串行执行：subtle.decrypt 是异步的，两次 open 交错时「检查 counter → 解密 → 记下 counter」
  // 不能被打断，否则同一帧并发送两次会都通过重放检查。
  let openChain = Promise.resolve();

  return {
    mailboxId,
    /** 封一条明文，返回整帧 Uint8Array。 */
    async seal(plaintext) {
      asBytes(plaintext, 'plaintext');
      if (lastSent > MAX_COUNTER) {
        // counter 用完：不能回绕，调用方要换一条新连接（重新握手）。与 Go 的 Seal 返回 nil 对应。
        return null;
      }
      const counter = lastSent;
      lastSent += 1n;
      const body = await webcrypto().subtle.encrypt(
        { name: 'AES-GCM', iv: nonceFor(counter), additionalData: sendAad, tagLength: 128 },
        sendKey,
        plaintext,
      );
      const frame = new Uint8Array(DATA_HEADER + body.byteLength);
      frame[0] = VERSION;
      new DataView(frame.buffer).setBigUint64(1, counter, false);
      frame.set(new Uint8Array(body), DATA_HEADER);
      return frame;
    },
    /** 解一帧，返回明文 Uint8Array。重放 / 版本 / 篡改都抛 RelayCryptoError；失败不推进 counter。 */
    open(frame) {
      const run = openChain.then(() => openOne(frame));
      openChain = run.catch(() => {});
      return run;
    },
  };

  async function openOne(frame) {
    asBytes(frame, 'data frame');
    if (frame.length < DATA_HEADER + TAG_SIZE) {
      throw new RelayCryptoError('BAD_FRAME', `data frame length ${frame.length}`);
    }
    if (frame[0] !== VERSION) {
      throw new RelayCryptoError('BAD_FRAME', 'data version');
    }
    if (frame[1] !== 0) {
      throw new RelayCryptoError('BAD_FRAME', 'counter above 2^56');
    }
    const counter = new DataView(frame.buffer, frame.byteOffset, frame.byteLength).getBigUint64(
      1,
      false,
    );
    if (recvInit && counter <= lastRecv) {
      throw new RelayCryptoError('REPLAY', `counter ${counter.toString()}`);
    }
    let plaintext;
    try {
      plaintext = await webcrypto().subtle.decrypt(
        { name: 'AES-GCM', iv: nonceFor(counter), additionalData: recvAad, tagLength: 128 },
        recvKey,
        frame.subarray(DATA_HEADER),
      );
    } catch {
      throw new RelayCryptoError('AUTH', `counter ${counter.toString()}`);
    }
    lastRecv = counter;
    recvInit = true;
    return new Uint8Array(plaintext);
  }
}
