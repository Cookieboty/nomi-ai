// e2e 用的 Go 版应用：在隔离环境里启动真实的 apps/desktop-go 程序，视图经回环 HTTP 交给 Playwright 的 Chromium。
//
// 隔离与安全（与 scripts/site-screenshots 一致）：
//   - 临时 HOME / userData（NOMI_APP_DATA）/ 内存钥匙串：读不到本机 CLI 的登录、会话与真实 userData；
//   - agent 全部走仓库的假 CLI（NOMI_USE_MOCK_CLI=1，scripts/mock-cli 拷进临时目录），不调用真实 CLI、不花钱；
//   - 模型网关换空闲端口，不检查更新。
// 用到 Go 程序的开发 / CI 开关（apps/desktop-go/main.go）：NOMI_POC_CTL、NOMI_WEB_VIEWS、NOMI_TEST_MEMORY_KEYRING、CD_LOCALE。
import { execFileSync, spawn } from 'node:child_process';
import fs from 'node:fs';
import net from 'node:net';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

export const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..', '..');

/** 系统分配一个空闲端口 */
export function freePort() {
  return new Promise((resolve, reject) => {
    const s = net.createServer();
    s.once('error', reject);
    s.listen(0, '127.0.0.1', () => {
      const { port } = s.address();
      s.close(() => resolve(port));
    });
  });
}

/** e2e 构建产物：run.mjs 先构建好，经 NOMI_E2E_BIN 传进来 */
export function appBin() {
  const bin = process.env.NOMI_E2E_BIN;
  if (!bin || !fs.existsSync(bin)) {
    throw new Error('NOMI_E2E_BIN is not set or missing; run e2e through `pnpm test:e2e`');
  }
  return bin;
}

/** 演示项目：agent 会话的工作目录，一个干净的小 git 仓库 */
function makeProject(home) {
  const dir = path.join(home, 'projects', 'demo');
  fs.mkdirSync(path.join(dir, 'src'), { recursive: true });
  fs.writeFileSync(path.join(dir, 'README.md'), '# Demo\n');
  fs.writeFileSync(path.join(dir, 'src', 'a.ts'), 'export const a = 1;\n');
  const git = (...args) =>
    execFileSync('git', args, {
      cwd: dir,
      stdio: 'ignore',
      env: { ...process.env, HOME: home, GIT_CONFIG_GLOBAL: '/dev/null', GIT_CONFIG_NOSYSTEM: '1' },
    });
  try {
    git('init', '-q');
    git('add', '-A');
    git('-c', 'user.name=e2e', '-c', 'user.email=e2e@example.com', 'commit', '-qm', 'init');
  } catch {
    /* 没有 git 也能跑，只是没有分支信息 */
  }
  return dir;
}

/** 允许透传给应用的环境变量（其余一律不带） */
const ENV_ALLOW = new Set([
  'PATH',
  'LANG',
  'LANGUAGE',
  'TZ',
  'TMPDIR',
  'TEMP',
  'TMP',
  'SHELL',
  'USER',
  'LOGNAME',
  'TERM',
  'DISPLAY',
  'XAUTHORITY',
  'WAYLAND_DISPLAY',
  'XDG_RUNTIME_DIR',
  'DBUS_SESSION_BUS_ADDRESS',
  'SYSTEMROOT',
  'WINDIR',
  'COMSPEC',
  'PATHEXT',
  'PROGRAMFILES',
  'PROGRAMDATA',
  'GOCOVERDIR',
]);

/** 隔离环境：只建目录与环境变量，不改当前进程的 env。mockEnv 可以是 (work) => env（要用沙箱里的路径时） */
export async function makeSandbox({ mockEnv = {} } = {}) {
  const tmpBase = process.platform === 'win32' ? os.tmpdir() : '/tmp';
  const work = fs.realpathSync(fs.mkdtempSync(path.join(tmpBase, 'nomi-e2e-')));
  const home = path.join(work, 'home');
  const appData = path.join(work, 'data');
  const userData = path.join(appData, 'Nomi');
  fs.mkdirSync(home, { recursive: true });
  const project = makeProject(home);
  const defaultCwd = path.join(home, 'Documents', 'nomi');
  fs.mkdirSync(defaultCwd, { recursive: true });
  fs.mkdirSync(path.join(userData, 'harness'), { recursive: true });
  fs.writeFileSync(
    path.join(userData, 'harness', 'recent-cwds.json'),
    JSON.stringify([defaultCwd, project]),
  );
  fs.mkdirSync(path.join(userData, 'gateway'), { recursive: true });
  fs.writeFileSync(
    path.join(userData, 'gateway', 'store.json'),
    JSON.stringify({ version: 1, port: await freePort() }),
  );
  fs.writeFileSync(
    path.join(userData, 'update-settings.json'),
    '{"version":1,"autoCheck":false}\n',
  );
  // 假 Grok 账号：与假 CLI 的 `grok login --device-auth` 写的一样（假值，不是任何真实凭证），让 Grok 端可以直接对话
  fs.mkdirSync(path.join(home, '.grok'), { recursive: true });
  fs.writeFileSync(
    path.join(home, '.grok', 'auth.json'),
    JSON.stringify({ user_id: 'u-e2e', email: 'e2e@example.com', refresh_token: 'rt-e2e-fake' }),
  );
  // 内核从 cwd 往上找 scripts/mock-cli（cli.MockCliRoots）
  fs.cpSync(path.join(ROOT, 'scripts/mock-cli'), path.join(work, 'scripts', 'mock-cli'), {
    recursive: true,
  });
  // 环境变量用白名单：不把本机的 API Key / token（如 DEEPSEEK_API_KEY）、CLI 配置目录带进应用
  const env = {};
  for (const [k, v] of Object.entries(process.env)) {
    if (ENV_ALLOW.has(k.toUpperCase()) || /^LC_/.test(k)) env[k] = v;
  }
  Object.assign(env, {
    HOME: home,
    USERPROFILE: home,
    NOMI_APP_DATA: appData,
    NOMI_TEST_MEMORY_KEYRING: '1',
    NOMI_USE_MOCK_CLI: '1',
    NOMI_MOCK_STEP_MS: '40',
    NOMI_MOCK_DELAY_MS: '20',
    CD_LOCALE: 'zh-CN',
    ...(typeof mockEnv === 'function' ? mockEnv(work) : mockEnv),
  });
  return {
    work,
    home,
    userData,
    project,
    env,
    cleanup() {
      if (!process.env.NOMI_E2E_KEEP) fs.rmSync(work, { recursive: true, force: true });
    },
  };
}

/** 在沙箱里启动应用。返回 { chatPageUrl, logFile, stop }；同一个沙箱可以先 stop 再启动（续接场景） */
export async function startApp(sandbox, { env: extraEnv = {} } = {}) {
  const ctl = `127.0.0.1:${await freePort()}`;
  const logFile = path.join(sandbox.work, 'nomi.log');
  const log = fs.openSync(logFile, 'a');
  const child = spawn(appBin(), [], {
    cwd: sandbox.work,
    stdio: ['ignore', log, log],
    env: { ...sandbox.env, NOMI_POC_CTL: ctl, NOMI_WEB_VIEWS: '127.0.0.1:0', ...extraEnv },
  });
  let exited = false;
  child.on('exit', () => (exited = true));
  const pageUrl = async (surface) => {
    for (let i = 0; i < 240; i++) {
      if (exited) throw new Error(`Nomi exited early; see ${logFile}\n${tail(logFile)}`);
      try {
        const r = await fetch(`http://${ctl}/ctl?op=web-url&surface=${surface}`);
        const text = (await r.text()).trim();
        if (r.ok && text.startsWith('http')) return text;
      } catch {
        /* 还没起来 */
      }
      await new Promise((res) => setTimeout(res, 250));
    }
    throw new Error(`Nomi did not answer on ${ctl}; see ${logFile}\n${tail(logFile)}`);
  };
  let chatPageUrl;
  try {
    chatPageUrl = await pageUrl('chat');
  } catch (e) {
    if (!exited) child.kill('SIGKILL');
    throw e;
  }
  return {
    chatPageUrl,
    logFile,
    async stop() {
      if (exited) return;
      await fetch(`http://${ctl}/ctl?op=quit`).catch(() => {});
      for (let i = 0; i < 40 && !exited; i++) await new Promise((res) => setTimeout(res, 250));
      if (!exited) child.kill('SIGKILL');
      for (let i = 0; i < 20 && !exited; i++) await new Promise((res) => setTimeout(res, 100));
    },
  };
}

export function tail(file, lines = 40) {
  try {
    return fs.readFileSync(file, 'utf8').split('\n').slice(-lines).join('\n');
  } catch {
    return '';
  }
}
