#!/usr/bin/env node
// 无头 e2e 入口（`pnpm test:e2e`）：
//   1. 构建视图（apps/desktop-go/frontend/build.mjs）与 Go 程序（-tags gtk3 / 各平台默认），只构建一次；
//   2. Linux 上没有显示时自动套一层 xvfb-run（Wails 窗口要 X 显示，视图另经回环 HTTP 给无头 Chromium）；
//   3. 用 vitest 跑 scripts/e2e/specs/*.e2e.ts，每个文件一个隔离沙箱（临时 HOME / userData、假 CLI）。
// 参数：--skip-build（用上次的产物）、--repeat N（连跑 N 次，验证稳定）、其余参数原样交给 vitest（如用例文件名过滤）。
import { execFileSync, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..');
const OUT = path.join(ROOT, 'apps', 'desktop-go', 'build', 'e2e');

const argv = process.argv.slice(2).filter((a) => a !== '--');
let skipBuild = false;
let repeat = 1;
const rest = [];
for (let i = 0; i < argv.length; i++) {
  if (argv[i] === '--skip-build') skipBuild = true;
  else if (argv[i] === '--repeat') repeat = Math.max(1, Number(argv[++i]) || 1);
  else rest.push(argv[i]);
}

// 无显示的 Linux：用 xvfb-run 重启自己（只套一层）
if (
  process.platform === 'linux' &&
  !process.env.DISPLAY &&
  !process.env.WAYLAND_DISPLAY &&
  !process.env.NOMI_E2E_UNDER_XVFB
) {
  const r = spawnSync(
    'xvfb-run',
    ['-a', '-s', '-screen 0 1600x1000x24', process.execPath, ...process.argv.slice(1)],
    { stdio: 'inherit', env: { ...process.env, NOMI_E2E_UNDER_XVFB: '1' } },
  );
  if (r.error) {
    console.error('[e2e] no display and xvfb-run is unavailable (apt install xvfb)');
    process.exit(1);
  }
  process.exit(r.status ?? 1);
}

const exe = process.platform === 'win32' ? 'nomi-e2e.exe' : 'nomi-e2e';
const bin = path.join(OUT, exe);
if (!skipBuild || !fs.existsSync(bin)) {
  const t0 = Date.now();
  console.info('[e2e] building views…');
  execFileSync(process.execPath, [path.join(ROOT, 'apps/desktop-go/frontend/build.mjs')], {
    cwd: ROOT,
    stdio: 'inherit',
  });
  console.info('[e2e] building Go app…');
  fs.mkdirSync(OUT, { recursive: true });
  const tags =
    process.platform === 'linux'
      ? ['-tags', 'gtk3']
      : process.platform === 'darwin'
        ? ['-tags', 'private_mac_apis']
        : [];
  execFileSync('go', ['build', ...tags, '-o', bin, '.'], {
    cwd: path.join(ROOT, 'apps', 'desktop-go'),
    stdio: 'inherit',
  });
  console.info(`[e2e] build done in ${Math.round((Date.now() - t0) / 1000)}s`);
}

const vitest = path.join(ROOT, 'node_modules', 'vitest', 'vitest.mjs');
let failed = 0;
for (let n = 1; n <= repeat; n++) {
  if (repeat > 1) console.info(`\n[e2e] run ${n}/${repeat}`);
  const r = spawnSync(
    process.execPath,
    [vitest, 'run', '--config', 'scripts/e2e/vitest.config.ts', ...rest],
    {
      cwd: ROOT,
      stdio: 'inherit',
      env: { ...process.env, NOMI_E2E_BIN: bin, TMPDIR: process.env.TMPDIR ?? os.tmpdir() },
    },
  );
  if (r.status !== 0) failed++;
}
if (repeat > 1) console.info(`\n[e2e] ${repeat - failed}/${repeat} runs passed`);
process.exit(failed ? 1 : 0);
