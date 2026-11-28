#!/usr/bin/env node
// 把桌面端的 PWA 打包进原生外壳：node apps/mobile/scripts/bundle-web.mjs <输出目录>
//   - 来源就是控制服务嵌入的那一份（apps/desktop-go/internal/core/mobilecp/pwa），外壳里不另写一套界面；
//   - 加上 shared/native-bridge.js，并在 index.html 里让它先于 protocol.js / app.js 加载；
//   - 不带 sw.js（外壳本来就是离线可开的，用不着 service worker），也不带 manifest；
//   - index.html 加一条比浏览器版更紧的 CSP：页面不直接联网（connect-src 'none'），所有连接都由外壳原生拨号。
// iOS 的 Xcode 构建阶段与 Android 的 Gradle 任务都调这个脚本（见 ios/project.yml、android/app/build.gradle.kts）。
import { copyFileSync, mkdirSync, readFileSync, readdirSync, rmSync, writeFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
export const PWA_DIR = resolve(here, '../../desktop-go/internal/core/mobilecp/pwa');
export const BRIDGE = resolve(here, '../shared/native-bridge.js');
const SKIP = new Set(['sw.js', 'manifest.webmanifest']);

export const SHELL_CSP =
  "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'none'; " +
  "worker-src 'none'; object-src 'none'; frame-src 'none'; base-uri 'none'; form-action 'none'";

export function shellIndex(html) {
  const first = html.indexOf('<script type="module"');
  if (first < 0) throw new Error('index.html: no module script to put the bridge in front of');
  let out =
    html.slice(0, first) + '<script src="native-bridge.js"></script>\n    ' + html.slice(first);
  out = out.replace(/\s*<link rel="manifest"[^>]*>/, '');
  const meta = `<meta http-equiv="Content-Security-Policy" content="${SHELL_CSP}" />`;
  out = out.replace(/<meta charset="utf-8" \/>/, (m) => `${m}\n    ${meta}`);
  if (!out.includes(meta)) throw new Error('index.html: no <meta charset> to put the CSP after');
  return out;
}

export function bundle(outDir) {
  rmSync(outDir, { recursive: true, force: true });
  mkdirSync(outDir, { recursive: true });
  for (const name of readdirSync(PWA_DIR)) {
    if (SKIP.has(name) || name.startsWith('.')) continue;
    if (name === 'index.html') {
      writeFileSync(join(outDir, name), shellIndex(readFileSync(join(PWA_DIR, name), 'utf8')));
    } else {
      copyFileSync(join(PWA_DIR, name), join(outDir, name));
    }
  }
  copyFileSync(BRIDGE, join(outDir, 'native-bridge.js'));
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const out = process.argv[2];
  if (!out) {
    process.stderr.write('usage: bundle-web.mjs <out-dir>\n');
    process.exit(2);
  }
  bundle(resolve(out));
}
