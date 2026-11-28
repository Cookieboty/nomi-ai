import assert from 'node:assert/strict';
import { existsSync, mkdtempSync, readFileSync, readdirSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';

import { bundle, SHELL_CSP } from './bundle-web.mjs';

test('打包：PWA 原样 + 桥先加载 + 更紧的 CSP，不带 sw.js / manifest', () => {
  const out = mkdtempSync(join(tmpdir(), 'nomi-shell-web-'));
  bundle(out);
  const files = readdirSync(out).sort();
  for (const f of [
    'app.js',
    'index.html',
    'native-bridge.js',
    'protocol.js',
    'relaycrypto.js',
    'relaylink.js',
    'styles.css',
  ]) {
    assert.ok(files.includes(f), f);
  }
  assert.equal(existsSync(join(out, 'sw.js')), false);
  assert.equal(existsSync(join(out, 'manifest.webmanifest')), false);
  const html = readFileSync(join(out, 'index.html'), 'utf8');
  const bridge = html.indexOf('<script src="native-bridge.js"></script>');
  assert.ok(
    bridge > 0 &&
      bridge < html.indexOf('src="protocol.js"') &&
      bridge < html.indexOf('src="app.js"'),
  );
  assert.ok(html.includes(SHELL_CSP));
  assert.ok(SHELL_CSP.includes("connect-src 'none'"));
  assert.ok(!html.includes('rel="manifest"'));
});
