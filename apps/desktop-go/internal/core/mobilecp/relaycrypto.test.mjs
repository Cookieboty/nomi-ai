// pwa/relaycrypto.js 的单元测试（没有 DOM）：node --test apps/desktop-go/internal/core/mobilecp/relaycrypto.test.mjs
// 测试放在 pwa/ 之外：pwa/ 整个目录会被嵌进控制服务的静态文件（pwa.go），测试文件不该被服务出去。
//
// 覆盖：共享测试向量（与 Go relaycrypto 逐字节一致）、两个方向往返、重放拒绝、篡改拒绝、AAD（mailboxId）
// 与 relayKey 绑定、握手解析错误。向量文件是 relaycrypto/testdata/vectors.json，由 Go 生成与校验。
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';

import {
  RelayCryptoError,
  ROLE_DESKTOP,
  ROLE_PHONE,
  VERSION,
  derive,
  isHandshake,
  newHandshake,
  newRelayKey,
  newSession,
  parseHandshake,
} from './pwa/relaycrypto.js';

const here = dirname(fileURLToPath(import.meta.url));
const vectors = JSON.parse(
  readFileSync(join(here, 'relaycrypto', 'testdata', 'vectors.json'), 'utf8'),
);

const hex = (s) => new Uint8Array(Buffer.from(s, 'hex'));
const b64u = (bytes) => Buffer.from(bytes).toString('base64url');
const unb64u = (s) => new Uint8Array(Buffer.from(s, 'base64url'));
const utf8 = (s) => new TextEncoder().encode(s);
const text = (b) => Buffer.from(b).toString('utf8');

function vectorKey() {
  return hex(vectors.relayKeyHex);
}

async function vectorSessions() {
  const relayKey = vectorKey();
  const desktopSalt = hex(vectors.desktopSaltHex);
  const phoneSalt = hex(vectors.phoneSaltHex);
  return {
    desktop: await newSession({
      relayKey,
      role: ROLE_DESKTOP,
      desktopSalt,
      phoneSalt,
      mailboxId: vectors.mailboxId,
    }),
    phone: await newSession({
      relayKey,
      role: ROLE_PHONE,
      desktopSalt,
      phoneSalt,
      mailboxId: vectors.mailboxId,
    }),
  };
}

async function randomPair() {
  const relayKey = newRelayKey();
  const { mailboxId } = await derive(relayKey);
  const d = newHandshake(ROLE_DESKTOP);
  const p = newHandshake(ROLE_PHONE);
  const parsedD = parseHandshake(d.frame);
  const parsedP = parseHandshake(p.frame);
  return {
    relayKey,
    mailboxId,
    desktop: await newSession({
      relayKey,
      role: ROLE_DESKTOP,
      desktopSalt: parsedD.salt,
      phoneSalt: parsedP.salt,
      mailboxId,
    }),
    phone: await newSession({
      relayKey,
      role: ROLE_PHONE,
      desktopSalt: parsedD.salt,
      phoneSalt: parsedP.salt,
      mailboxId,
    }),
  };
}

function rejects(promise, code) {
  return assert.rejects(promise, (err) => {
    assert.ok(err instanceof RelayCryptoError, `want RelayCryptoError, got ${err}`);
    assert.equal(err.code, code);
    return true;
  });
}

// ---- 共享向量：JS 必须与 Go 逐字节一致 ----

test('vectors: derive matches the Go implementation', async () => {
  const { mailboxId, relayAuth } = await derive(vectorKey());
  assert.equal(mailboxId, vectors.mailboxId);
  assert.equal(relayAuth, vectors.relayAuth);
  assert.equal(mailboxId.length, 22); // 16 字节 base64url 无补位
  assert.equal(relayAuth.length, 43); // 32 字节
  assert.match(mailboxId, /^[A-Za-z0-9_-]+$/);
  assert.match(relayAuth, /^[A-Za-z0-9_-]+$/);
});

test('vectors: derive never exposes the relay key', async () => {
  const { mailboxId, relayAuth } = await derive(vectorKey());
  const keyHex = vectors.relayKeyHex;
  const keyB64 = b64u(vectorKey());
  assert.ok(
    !mailboxId.includes(keyB64) && !relayAuth.includes(keyB64) && !relayAuth.includes(keyHex),
  );
  // 换一个字节的 relayKey，结果全变。
  const other = vectorKey();
  other[0] ^= 0xff;
  const o = await derive(other);
  assert.notEqual(o.mailboxId, mailboxId);
  assert.notEqual(o.relayAuth, relayAuth);
});

test('vectors: seal reproduces the exact frames (desktop → phone)', async () => {
  const { desktop, phone } = await vectorSessions();
  for (const v of vectors.d2pFrames) {
    const frame = await desktop.seal(utf8(v.plaintextUtf8));
    assert.equal(b64u(frame), v.frame, `d2p counter ${v.counter}`);
    assert.equal(frame[0], VERSION);
    assert.equal(new DataView(frame.buffer).getBigUint64(1, false), BigInt(v.counter));
    const opened = await phone.open(unb64u(v.frame));
    assert.equal(text(opened), v.plaintextUtf8);
  }
});

test('vectors: seal reproduces the exact frames (phone → desktop)', async () => {
  const { desktop, phone } = await vectorSessions();
  for (const v of vectors.p2dFrames) {
    const frame = await phone.seal(utf8(v.plaintextUtf8));
    assert.equal(b64u(frame), v.frame, `p2d counter ${v.counter}`);
    const opened = await desktop.open(unb64u(v.frame));
    assert.equal(text(opened), v.plaintextUtf8);
  }
});

// ---- 往返 ----

test('round trip both directions', async () => {
  const { desktop, phone } = await randomPair();
  for (let i = 0; i < 5; i++) {
    const msg = utf8(`{"v":1,"id":"${i}","method":"sessions.list","params":{}}`);
    assert.equal(text(await phone.open(await desktop.seal(msg))), text(msg));
    const back = utf8(`{"v":1,"id":"r${i}","result":{"ok":true}}`);
    assert.equal(text(await desktop.open(await phone.seal(back))), text(back));
  }
});

test('frames carry ciphertext only and never repeat for the same plaintext', async () => {
  const { desktop } = await randomPair();
  const msg = utf8('{"v":1,"secret":"hello"}');
  const a = await desktop.seal(msg);
  const b = await desktop.seal(msg);
  assert.equal(a.length, 9 + msg.length + 16);
  assert.notDeepEqual(a, b);
  assert.ok(!Buffer.from(a).includes(Buffer.from(msg)));
});

// ---- 重放 / 篡改 ----

test('replay rejected', async () => {
  const { desktop, phone } = await randomPair();
  const f0 = await desktop.seal(utf8('{"v":1,"n":0}'));
  const f1 = await desktop.seal(utf8('{"v":1,"n":1}'));
  const f2 = await desktop.seal(utf8('{"v":1,"n":2}'));
  await phone.open(f0);
  await phone.open(f2);
  await rejects(phone.open(f2), 'REPLAY');
  await rejects(phone.open(f1), 'REPLAY');
  await rejects(phone.open(f0), 'REPLAY');
  // 被拒绝的帧不推进计数器。
  assert.equal(text(await phone.open(await desktop.seal(utf8('{"v":1,"n":3}')))), '{"v":1,"n":3}');
});

test('concurrent opens of the same frame: only one passes (open is serialized)', async () => {
  const { desktop, phone } = await randomPair();
  const f0 = await desktop.seal(utf8('{"v":1,"n":0}'));
  const results = await Promise.allSettled([phone.open(f0), phone.open(f0), phone.open(f0)]);
  assert.equal(results.filter((r) => r.status === 'fulfilled').length, 1);
  const f1 = await desktop.seal(utf8('{"v":1,"n":1}'));
  const f2 = await desktop.seal(utf8('{"v":1,"n":2}'));
  // 按到达顺序并发调用：都能解开，顺序保持
  const [a, b] = await Promise.all([phone.open(f1), phone.open(f2)]);
  assert.equal(text(a), '{"v":1,"n":1}');
  assert.equal(text(b), '{"v":1,"n":2}');
});

test('frame from a previous connection rejected after reconnect', async () => {
  const { relayKey, mailboxId, desktop, phone } = await randomPair();
  const old = await desktop.seal(utf8('{"v":1,"old":true}'));
  await phone.open(old);
  const d = newHandshake(ROLE_DESKTOP);
  const p = newHandshake(ROLE_PHONE);
  const phone2 = await newSession({
    relayKey,
    role: ROLE_PHONE,
    desktopSalt: parseHandshake(d.frame).salt,
    phoneSalt: parseHandshake(p.frame).salt,
    mailboxId,
  });
  await rejects(phone2.open(old), 'AUTH');
});

test('tampered byte rejected', async () => {
  const { desktop, phone } = await randomPair();
  const frame = await desktop.seal(utf8('{"v":1,"id":"tamper"}'));
  for (let i = 9; i < frame.length; i++) {
    const bad = frame.slice();
    bad[i] ^= 0x01;
    await rejects(phone.open(bad), 'AUTH');
  }
  // 截断 / 改 counter / 改版本。
  await rejects(phone.open(frame.slice(0, frame.length - 1)), 'AUTH');
  const next = await desktop.seal(utf8('{"v":1,"id":"2"}'));
  for (const c of [0n, 2n, 1n << 40n]) {
    const bad = next.slice();
    new DataView(bad.buffer).setBigUint64(1, c, false);
    // 这个收端还没收过任何帧：改过的 counter 可能被当成重放（已见更大）也可能是认证失败；
    // 无论如何都不能解出明文。
    await assert.rejects(phone.open(bad), (e) => {
      assert.ok(e instanceof RelayCryptoError);
      assert.ok(e.code === 'REPLAY' || e.code === 'AUTH', `unexpected code ${e.code}`);
      return true;
    });
  }
  const wrongVersion = next.slice();
  wrongVersion[0] = 0x02;
  await rejects(phone.open(wrongVersion), 'BAD_FRAME');
});

test('wrong mailboxId (AAD) rejected', async () => {
  const { relayKey, desktop } = await randomPair();
  const d = newHandshake(ROLE_DESKTOP);
  const p = newHandshake(ROLE_PHONE);
  const other = await newSession({
    relayKey,
    role: ROLE_PHONE,
    desktopSalt: parseHandshake(d.frame).salt,
    phoneSalt: parseHandshake(p.frame).salt,
    mailboxId: 'AAAAAAAAAAAAAAAAAAAAAA',
  });
  await rejects(other.open(await desktop.seal(utf8('{"v":1}'))), 'AUTH');
});

test('frame from a different relayKey rejected', async () => {
  const a = await randomPair();
  const b = await randomPair();
  await rejects(b.phone.open(await a.desktop.seal(utf8('{"v":1}'))), 'AUTH');
});

test('errors do not leak secrets', async () => {
  const { relayKey, desktop, phone } = await randomPair();
  const frame = await desktop.seal(utf8('{"v":1,"id":"secret-payload"}'));
  const bad = frame.slice();
  bad[bad.length - 1] ^= 1;
  const err = await phone.open(bad).then(
    () => null,
    (e) => e,
  );
  assert.ok(err);
  for (const secret of [b64u(relayKey), 'secret-payload', b64u(frame.subarray(9))]) {
    assert.ok(!String(err.message).includes(secret), 'error message leaks secret material');
  }
});

// ---- 握手 ----

test('handshake layout, random salt and parse errors', async () => {
  for (const role of [ROLE_DESKTOP, ROLE_PHONE]) {
    const { frame, salt } = newHandshake(role);
    assert.equal(frame.length, 34);
    assert.equal(frame[0], VERSION);
    assert.equal(frame[1], role);
    assert.equal(salt.length, 32);
    assert.deepEqual(frame.subarray(2), salt);
    const parsed = parseHandshake(frame);
    assert.equal(parsed.role, role);
    assert.deepEqual(parsed.salt, salt);
    assert.notDeepEqual(newHandshake(role).salt, salt);
  }
  assert.throws(
    () => newHandshake(0x58),
    (e) => e.code === 'BAD_FRAME',
  );
  const good = newHandshake(ROLE_DESKTOP).frame;
  const badVersion = good.slice();
  badVersion[0] = 0;
  const badRole = good.slice();
  badRole[1] = 0x58;
  for (const f of [
    null,
    new Uint8Array(0),
    good.slice(0, 33),
    new Uint8Array(35),
    badVersion,
    badRole,
  ]) {
    assert.throws(
      () => parseHandshake(f),
      (e) => e instanceof RelayCryptoError && e.code === 'BAD_FRAME',
    );
  }
});

test('newSession rejects bad input', async () => {
  const relayKey = newRelayKey();
  const { mailboxId } = await derive(relayKey);
  const salt = new Uint8Array(32);
  await assert.rejects(
    newSession({
      relayKey: new Uint8Array(31),
      role: ROLE_DESKTOP,
      desktopSalt: salt,
      phoneSalt: salt,
      mailboxId,
    }),
    (e) => e.code === 'KEY',
  );
  await assert.rejects(
    newSession({ relayKey, role: 0x58, desktopSalt: salt, phoneSalt: salt, mailboxId }),
    (e) => e.code === 'BAD_FRAME',
  );
  await assert.rejects(
    newSession({
      relayKey,
      role: ROLE_DESKTOP,
      desktopSalt: salt.subarray(1),
      phoneSalt: salt,
      mailboxId,
    }),
    (e) => e.code === 'BAD_FRAME',
  );
  await assert.rejects(
    newSession({ relayKey, role: ROLE_DESKTOP, desktopSalt: salt, phoneSalt: salt, mailboxId: '' }),
    (e) => e.code === 'BAD_FRAME',
  );
  await assert.rejects(derive(new Uint8Array(16)), (e) => e.code === 'KEY');
});

test('isHandshake tells handshake frames from data frames', async () => {
  const { frame } = await newHandshake(ROLE_PHONE);
  assert.equal(isHandshake(frame), true);
  assert.equal(isHandshake(frame.subarray(0, 33)), false);
  const { desktop } = await randomPair();
  const data = await desktop.seal(utf8('x'.repeat(9))); // 9 + 9 + 16 = 34 字节，和握手帧一样长
  assert.equal(data.length, 34);
  assert.equal(data[1], 0);
  assert.equal(isHandshake(data), false);
});

test('a data frame whose second byte is not 0 is rejected as BAD_FRAME', async () => {
  const { desktop, phone } = await randomPair();
  const f = await desktop.seal(utf8('{"v":1}'));
  const bad = new Uint8Array(f);
  bad[1] = 0x01;
  await rejects(phone.open(bad), 'BAD_FRAME');
});
