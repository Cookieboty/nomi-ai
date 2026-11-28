// app.js — 手机页面的界面（DOM）。协议全在 protocol.js 里；这里只把状态画出来。
//
// 原则：
//   - 电脑是会话的真相源，这里是第二块屏幕（会话列表 + 转录 + 发一句话 + 批准 / 拒绝 + 撤设备）；
//     没有文件树、没有终端、没有编辑器。
//   - 连不上时只显示缓存的历史、禁用发送、明确写「未连接」；不把上次看到的 running / 半截回答
//     当成「还在跑 / 还在流」。
//   - 配对链接是口令：不写日志、不进错误信息、不放进 URL 以外的任何地方（拿完就清掉地址栏里的它）。
//   - 页内提示（toast）不是系统通知：用的是订阅着的事件流（见 protocol.js 的 createHintTracker），
//     不申请通知权限；断线时一条都不出（见 feedHint / protocol.js 的 createHintTracker）。
import {
  PhoneClient,
  RpcError,
  STORAGE_KEY,
  parsePairLink,
  displayedStatus,
  createHintTracker,
} from './protocol.js';

const $ = (id) => document.getElementById(id);
const els = {
  back: $('back'),
  menu: $('menu'),
  title: $('title'),
  subtitle: $('subtitle'),
  banner: $('banner'),
  toasts: $('toasts'),
  pair: $('view-pair'),
  pairForm: $('pair-form'),
  pairInput: $('pair-input'),
  pairError: $('pair-error'),
  pairLink: $('pair-link'),
  list: $('view-list'),
  listEmpty: $('list-empty'),
  sessions: $('sessions'),
  session: $('view-session'),
  transcript: $('transcript'),
  approvals: $('approvals'),
  compose: $('compose'),
  composeText: $('compose-text'),
  send: $('send'),
  cancel: $('cancel'),
  devices: $('view-devices'),
  devicesList: $('devices'),
  devicesEmpty: $('devices-empty'),
  devicesError: $('devices-error'),
  connNote: $('conn-note'),
  forget: $('forget'),
  repair: $('repair'),
};

// 只存设备 token 与连接信息（STORAGE_KEY）、界面缓存（nomi.mobilecp.cache）。
// 供应商 API Key、CLI 令牌本来就不在这条协议上，这里也没有它们的位置。
const store = {
  get: (k) => localStorage.getItem(k),
  set: (k, v) => localStorage.setItem(k, v),
  remove: (k) => localStorage.removeItem(k),
  cacheGet: (k) => localStorage.getItem(CACHE_PREFIX + k),
  cacheSet: (k, v) => localStorage.setItem(CACHE_PREFIX + k, v),
  cacheRemove: (k) => localStorage.removeItem(CACHE_PREFIX + k),
};
const CACHE_PREFIX = 'nomi.mobilecp.cache.';

// 原生外壳（apps/mobile）在 app.js 之前装好 window.nomiNative（见 apps/mobile/shared/native-bridge.js）：
// 连接信息（设备 token、中继密钥）进系统钥匙串 / Android Keystore，不进 localStorage；直连电脑的
// WebSocket 由外壳按证书固定值拨号；页面是打包在外壳里的，配对链接从系统打开（nomi-phone://pair#…）交进来。
// 浏览器里没有它，一切照旧。
const native = (typeof window !== 'undefined' && window.nomiNative) || null;

// 页内提示：由订阅着的事件流决定要不要出（规则在 protocol.js 的 createHintTracker，有单测）。
const hints = createHintTracker();
const client = new PhoneClient({
  store: native ? native.store : store,
  wsFactory: native ? native.wsFactory : undefined,
  discover: native && native.discover ? native.discover : undefined,
  name: deviceName(),
  streamEvents: (info, data) => feedHint(info, data),
});
const ui = {
  view: 'pair', // pair | list | session | devices
  sessionId: null,
  lastState: null,
  // 局域网发现到的那台电脑固定值对不上：重新配对之前不再自动重连（见 boot / adoptDiscovery）
  pinMismatch: false,
  scrollAtBottom: true,
};

function deviceName() {
  const ua = navigator.userAgent || '';
  if (/iPhone/.test(ua)) return 'iPhone';
  if (/iPad/.test(ua)) return 'iPad';
  if (/Android/.test(ua)) return 'Android 手机';
  return '浏览器';
}

// ---- 视图 ----
function show(view) {
  ui.view = view;
  for (const v of ['pair', 'list', 'session', 'devices']) els[v].hidden = view !== v;
  els.back.hidden = view === 'pair';
  els.menu.hidden = view === 'pair';
  // 会话页的提示在顶部（输入栏在底部，别挡住）；别的页在底部，手指够得着
  els.toasts.classList.toggle('top', view === 'session');
}

function setBanner(kind, text) {
  if (!text) {
    els.banner.hidden = true;
    els.banner.textContent = '';
    return;
  }
  els.banner.hidden = false;
  els.banner.className = `banner ${kind}`;
  els.banner.textContent = text;
}

// ---- 页内提示（不是系统通知） ----
// 在任意一页（会话列表、别的会话、设备页）都出一条；点它去那条会话，几秒后自己消失，也可以点 × 关掉。
// 同一件事（同一种提示、同一个会话、同一张批准卡）短时间内只出一条，不刷屏。
// 等你批准 / 出错的留着久一点（要人动手），「结束了」几秒就收。
const TOAST_MS = { approval: 30000, error: 30000, turnDone: 6000 };
const TOAST_MAX = 3;
const recent = new Map(); // key -> 时间戳

function showToast(hint) {
  if (!hint) return;
  const key = `${hint.kind}:${hint.sessionId || ''}:${hint.approvalId || ''}`;
  const now = Date.now();
  const last = recent.get(key) || 0;
  if (now - last < 5000) return;
  recent.set(key, now);

  const box = document.createElement('div');
  box.className = `toast ${hint.kind}`;
  box.setAttribute('role', hint.kind === 'approval' || hint.kind === 'error' ? 'alert' : 'status');
  const body = document.createElement('button');
  body.type = 'button';
  body.className = 'body';
  const title = document.createElement('strong');
  title.textContent = hint.title || '';
  const text = document.createElement('span');
  text.textContent = hint.text || '';
  if (hint.sessionId && hint.sessionId !== ui.sessionId) {
    const where = document.createElement('span');
    where.className = 'where';
    where.textContent = labelOf(hint.sessionId);
    box.append(where);
  }
  body.append(title, text);
  body.addEventListener('click', () => {
    dismiss();
    if (hint.sessionId) openSession(hint.sessionId);
  });
  const close = document.createElement('button');
  close.type = 'button';
  close.className = 'close';
  close.setAttribute('aria-label', '关闭提示');
  close.textContent = '×';
  close.addEventListener('click', () => dismiss());
  box.append(body, close);
  els.toasts.append(box);
  while (els.toasts.children.length > TOAST_MAX) els.toasts.firstElementChild.remove();
  const timer = setTimeout(() => dismiss(), TOAST_MS[hint.kind] || 8000);
  function dismiss() {
    clearTimeout(timer);
    box.remove();
  }
}

// labelOf：一条会话叫什么（列表 / 订阅里有的标题；没有就退回 id）。
function labelOf(id) {
  const sum =
    (client.sessions.find((s) => s.id === id) || {}).title ||
    ((client.streams.get(id) || {}).summary || {}).title;
  return sum || id;
}

// feedHint：事件流每来一个新事件（协议层已经按 seq 去重，replay 也一样）就问一次「要不要提示」。
// 断线 / 流没活着时（feed 里 active、online 为假）什么都不出：补回来的旧事件不算「刚刚」。
// 先 sync 再 feed：before 才是这个事件之前界面上看到的状态。
// 不在这里 sync：applyEvent 已经把这条事件合并进了 summary，再 sync 会把「之前」的状态盖成「之后」，
// running → idle 就永远看不到了。「之前」的状态由每次 render 的 rememberHintState 对齐。
function feedHint(info, data) {
  showToast(hints.feed(info, data));
}

function connectedTitle() {
  const c = client.conn;
  if (!c) return '未配对';
  return c.hostname || c.host;
}

const STATUS_TEXT = {
  idle: '空闲',
  running: '在跑',
  waitingApproval: '等你批准',
  error: '出错',
};

function renderHead(state) {
  const site = state.site;
  els.title.textContent =
    ui.view === 'session' ? ui.sessionId || 'Nomi' : ui.view === 'devices' ? '设备与连接' : 'Nomi';
  if (ui.view === 'session') {
    const st = client.streams.get(ui.sessionId);
    const sum = st && st.summary;
    if (sum && sum.title) els.title.textContent = sum.title;
  }
  let sub;
  if (site === 'ready')
    sub = `${client.route === 'relay' ? '已经中继连接' : '已连接'} · ${connectedTitle()}`;
  else if (site === 'connecting') sub = '正在连接…';
  else if (site === 'unreachable') sub = `未连接 · ${connectedTitle()}`;
  else if (site === 'unpaired' || site === 'revoked') sub = '未配对';
  else sub = '';
  const st = ui.view === 'session' ? client.streams.get(ui.sessionId) : null;
  if (st && st.summary && site === 'ready') {
    const s = displayedStatus(st.summary, { online: client.online, live: client.isLive(st.id) });
    sub += ` · ${STATUS_TEXT[s] || s}`;
  }
  els.subtitle.textContent = sub;

  if (site === 'unreachable' && state.reason === 'pinMismatch') {
    // 局域网里发现的那台电脑，证书公钥和配对的不是同一个：不连、不换地址，请重新配对
    setBanner(
      'error',
      '局域网里发现的这台电脑和配对时的不一样，请在电脑上重新生成配对码并重新配对。',
    );
  } else if (site === 'unreachable') {
    // 连不上最常见的原因是电脑睡了 / 断网 / 关了：说清楚，别让人以为会话还在云端跑
    const why =
      state.reason === 'offline'
        ? '手机没有网络了'
        : '连不上电脑：电脑可能已经休眠、断网或被关闭了';
    const now = ui.view === 'session' || ui.view === 'list';
    setBanner(
      'offline',
      now
        ? `${why}。以下是上次看到的内容（只读），可能已经过时；会话、工具与 agent 都在电脑上，不在云端运行。`
        : `${why}。会话、工具与 agent 都在电脑上运行，不在云端。`,
    );
  } else if (site === 'ready' && client.pinMismatch) {
    // 电脑的证书公钥和配对的不是同一个（换过密钥，或这个地址换了台电脑）：连接能用，但请重新配对
    setBanner('error', '这台电脑的证书和配对时的不一样，请在电脑上重新生成配对码并重新配对。');
  } else if (site === 'connecting') {
    setBanner('offline', '正在连接电脑…（电脑要开着、联网）');
  } else {
    setBanner('', '');
  }
}

function relTime(ms) {
  if (!ms) return '';
  const d = Date.now() - ms;
  if (d < 60000) return '刚刚';
  if (d < 3600000) return `${Math.floor(d / 60000)} 分钟前`;
  if (d < 86400000) return `${Math.floor(d / 3600000)} 小时前`;
  return new Date(ms).toLocaleDateString();
}

function renderList() {
  const online = client.online;
  const list = online ? client.sessions : client.cachedSessions();
  els.listEmpty.hidden = list.length > 0;
  els.listEmpty.textContent = online
    ? '电脑上还没有会话。'
    : '连不上电脑（电脑可能休眠、断网或已关闭），也没有缓存过会话。';
  els.sessions.replaceChildren(
    ...list.map((s) => {
      const li = document.createElement('li');
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = 'entry';
      btn.addEventListener('click', () => openSession(s.id));
      const t = document.createElement('span');
      t.className = 't';
      t.textContent = s.title || s.id;
      const m = document.createElement('span');
      m.className = 'm';
      const status = displayedStatus(s, { online, live: client.isLive(s.id) });
      if (status) {
        const b = document.createElement('span');
        b.className = `badge ${status}`;
        b.textContent = STATUS_TEXT[status] || status;
        m.append(b);
      } else if (!online) {
        const b = document.createElement('span');
        b.className = 'badge stale';
        b.textContent = '上次看到';
        m.append(b);
      }
      if (s.backend) m.append(s.backend);
      if (s.updatedAt) m.append(relTime(s.updatedAt));
      btn.append(t, m);
      li.append(btn);
      return li;
    }),
  );
}

function renderSession() {
  const id = ui.sessionId;
  if (!id) return;
  const st = client.streams.get(id);
  const cached = st ? null : client.cachedTranscript(id);
  const messages = st
    ? st.messages
    : cached.messages.map((m) =>
        m.partial && !client.online ? Object.assign({}, m, { _stopped: true }) : m,
      );
  const approvals = st ? st.approvals : cached.approvals;
  const online = client.online;

  const prevScroll = els.transcript.scrollTop;
  els.transcript.replaceChildren(
    ...messages.map((m) => {
      const li = document.createElement('li');
      const role = m.role === 'user' ? 'user' : m.role === 'assistant' ? 'assistant' : 'system';
      li.className = `msg ${role}`;
      if (m._stopped) li.classList.add('stopped');
      const span = document.createElement('span');
      span.textContent = m.text || '';
      li.append(span);
      if (m.images) li.append(`\n[${m.images} 张图片]`);
      return li;
    }),
  );
  if (ui.scrollAtBottom) els.transcript.scrollTop = els.transcript.scrollHeight;
  else els.transcript.scrollTop = prevScroll;

  els.approvals.replaceChildren(
    ...(online ? approvals : []).map((a) => {
      const box = document.createElement('div');
      box.className = 'approval';
      const head = document.createElement('strong');
      head.textContent =
        a.kind === 'plan' ? '批准这份计划？' : `允许运行 ${a.toolName || '工具'}？`;
      const pre = document.createElement('pre');
      pre.textContent = a.summary || '';
      const row = document.createElement('div');
      row.className = 'row';
      const reject = document.createElement('button');
      reject.type = 'button';
      reject.textContent = '拒绝';
      reject.addEventListener('click', () => decide(id, a.id, false));
      const allow = document.createElement('button');
      allow.type = 'button';
      allow.className = 'primary';
      allow.textContent = '允许';
      allow.addEventListener('click', () => decide(id, a.id, true));
      row.append(reject, allow);
      box.append(head, pre, row);
      return box;
    }),
  );

  const composing = online && !!st && st.active;
  els.compose.classList.toggle('offline', !composing);
  els.composeText.disabled = !composing;
  els.send.disabled = !composing;
  els.composeText.placeholder = composing
    ? '发一句话…'
    : online
      ? '这条会话的连接正在重连…'
      : '连不上电脑，暂时不能发送（电脑要开着、联网）';
  const status =
    st && st.summary ? displayedStatus(st.summary, { online, live: client.isLive(id) }) : '';
  els.cancel.hidden = !composing || status !== 'running';
}

function renderDevices() {
  const online = client.online;
  const list = online ? client.devices : [];
  const site = client.state && client.state.site;
  els.connNote.textContent = online
    ? client.route === 'relay'
      ? `经你自己的中继连接 ${connectedTitle()}（端到端加密，中继只转发密文）。电脑要一直开着、联网，手机才连得上。`
      : `已连接 ${connectedTitle()}。电脑要一直开着、联网，手机才连得上。`
    : site === 'connecting'
      ? '正在连接电脑…（电脑要开着、联网）'
      : `连不上电脑${client.conn ? `（${connectedTitle()}）` : ''}：电脑可能已经休眠、断网或被关闭了。`;
  els.devicesEmpty.hidden = list.length > 0;
  els.devicesEmpty.textContent = online ? '还没有配对的手机。' : '未连接到电脑。';
  els.devicesList.replaceChildren(
    ...list.map((d) => {
      const li = document.createElement('li');
      const row = document.createElement('div');
      row.className = 'entry';
      const mine = isThisPhone(d);
      const t = document.createElement('span');
      t.className = 't';
      t.textContent = mine ? `${d.name}（这台）` : d.name;
      const m = document.createElement('span');
      m.className = 'm';
      m.append(d.lastSeenAt ? `上次连接 ${relTime(d.lastSeenAt)}` : '从未连接');
      row.append(t, m);
      if (mine) {
        // 手机只能撤掉自己（协议上也一样）：别的设备在电脑上撤销
        const btn = document.createElement('button');
        btn.type = 'button';
        btn.className = 'danger';
        btn.textContent = '撤销';
        btn.addEventListener('click', () => revoke(d));
        row.append(btn);
      } else {
        const note = document.createElement('span');
        note.className = 'm';
        note.textContent = '在电脑「设置 → 隐私与权限 → 手机」撤销';
        row.append(note);
      }
      li.append(row);
      return li;
    }),
  );
}

// isThisPhone：这一行是不是正在用的这台手机（比较本机保存的设备 id）。
function isThisPhone(d) {
  return !!(client.conn && d && d.id === client.conn.deviceId);
}

function render(state) {
  ui.lastState = state;
  if (state && state.site !== 'unreachable') ui.pinMismatch = false;
  if (state.site === 'unpaired' || state.site === 'revoked') {
    if (ui.view !== 'pair') show('pair');
    els.pairError.hidden = true;
    if (state.site === 'revoked') {
      els.pairError.hidden = false;
      els.pairError.textContent = '这台手机已被撤销，请重新配对。';
    }
  } else if (ui.view === 'pair' && state.site !== 'loading') {
    show('list');
  }
  renderHead(state);
  if (ui.view === 'list') renderList();
  if (ui.view === 'session') renderSession();
  if (ui.view === 'devices') renderDevices();
  rememberHintState(state);
}

// rememberHintState：把「界面上现在看到的状态」交给页内提示（见 protocol.js 的 createHintTracker）。
// 只在在线时对齐：断线时 displayedStatus 会把 running 降成 idle，那是降级显示的，不是电脑说结束了；
// 断线时提示那边的状态也一并清成未知（setOnline(false)），免得恢复后把历史当成「刚刚」。
function rememberHintState(state) {
  const online = !!(state && state.site === 'ready');
  hints.setOnline(online);
  if (!online) return;
  for (const [id, st] of client.streams) {
    if (!st.summary) continue;
    hints.sync(
      id,
      Object.assign({}, st.summary, {
        status: displayedStatus(st.summary, { online, live: client.isLive(id) }),
      }),
    );
  }
  for (const s of client.sessions) {
    if (client.streams.has(s.id)) continue;
    hints.sync(s.id, Object.assign({}, s, { status: displayedStatus(s, { online }) }));
  }
}

// ---- 会话 ----
async function openSession(id) {
  ui.sessionId = id;
  ui.scrollAtBottom = true;
  show('session');
  renderHead(ui.lastState || client.state);
  renderSession();
  if (!client.online) return;
  try {
    await client.openStream(id);
  } catch (e) {
    noteError(e);
  }
  renderSession();
}

async function decide(id, approvalId, allow) {
  try {
    await client.streams.get(id).c.request(allow ? 'sessions.approve' : 'sessions.reject', {
      sessionId: id,
      approvalId,
    });
  } catch (e) {
    noteError(e);
  }
}

// revoke：只用于这台手机自己（别的设备在电脑上撤销，页面上也没有它们的按钮）。
async function revoke(d) {
  if (!isThisPhone(d)) return;
  if (!window.confirm('撤销这台手机？之后需要重新配对。')) return;
  try {
    await client.revokeDevice(d.id);
    return; // forget() 已经切回配对页
  } catch (e) {
    els.devicesError.hidden = false;
    els.devicesError.textContent = e && e.message ? e.message : '撤销失败';
  }
}

function noteError(e) {
  if (!(e instanceof RpcError)) return;
  if (e.code === 'DISCONNECTED' || e.code === 'UNREACHABLE' || e.code === 'CLOSED') {
    setBanner(
      'offline',
      '与电脑的连接断开了（电脑可能休眠、断网或被关闭）：以下是上次看到的内容（只读），不会自动重试；agent 不在云端运行。',
    );
    return;
  }
  setBanner('error', e.message || e.code);
}

// ---- 配对 ----
let pairing = null;

async function tryPairFromLocation() {
  if (!pairing) return false;
  const res = await client.pair(pairing, { onOwnOrigin: isOwnOrigin(pairing) });
  if (res.redirect) {
    try {
      sessionStorage.setItem('nomi.pair.redirect', location.href);
    } catch {
      /* 无痕模式 */
    }
    location.replace(pairing.origin + '/');
    return true;
  }
  history.replaceState(null, '', '/'); // 地址栏里不留口令
  await boot();
  return true;
}

// 原生外壳里页面不在电脑上，但外壳自己拨号，等同于「在电脑的来源上」，直接配对、不跳转。
function isOwnOrigin(parsed) {
  return !!native || location.origin === parsed.origin;
}

function handleLocation() {
  let parsed;
  try {
    parsed = parsePairLink(location.href);
  } catch {
    els.pairError.hidden = false;
    els.pairError.textContent = '配对链接不完整或已损坏，请在电脑上重新生成。';
    return;
  }
  if (!parsed) return;
  // 只留下服务端能看到的路径：配对数据在 # 之后（或在 ?pair= 里时只给这一段）
  const clean = parsed.origin + '/';
  if (location.href.startsWith(parsed.origin)) history.replaceState(null, '', '/');
  else history.replaceState(null, '', clean);
  pairing = parsed;
  if (isOwnOrigin(parsed)) {
    tryPairFromLocation().catch((e) => {
      els.pairError.hidden = false;
      els.pairError.textContent = e && e.message ? e.message : '配对失败';
      show('pair');
    });
  } else {
    els.pairLink.hidden = false;
    els.pairLink.textContent = `在 ${parsed.origin} 上打开并配对`;
  }
}

// ---- 启动 / 重连 ----
async function boot() {
  if (!client.load()) {
    client.emit({ site: 'unpaired', reason: 'unpaired' });
    return;
  }
  try {
    await client.connect();
  } catch (e) {
    // 固定值对不上：同一台「电脑」再试多少次都一样，重新配对之前不再自动重连（见 adoptDiscovery）
    if (e && e.found) ui.pinMismatch = true;
    return; // state 已经反映「连不上」
  }
  ui.pinMismatch = false;
  await refreshAll();
}

async function refreshAll() {
  try {
    await Promise.all([client.refreshSessions(), client.listDevices()]);
    // 列表回来之后重画一次：页内提示要靠列表里的状态认「之前是不是在跑 / 在等批准」
    if (ui.view === 'list') renderList();
  } catch (e) {
    if (e instanceof RpcError && (e.code === 'DISCONNECTED' || e.code === 'UNREACHABLE')) {
      client.emit({ site: 'unreachable', reason: 'unreachable' });
    }
  }
}

client.on((state) => {
  render(state);
  if (state.site === 'ready') {
    // 后台切回来时重连成功：会话连接自己会 recover（见 openStream 的重连），列表刷一下
    if (state !== ui.lastState && ui.view === 'list') client.refreshSessions().catch(() => {});
  }
});

// 订阅着的事件一来（可能是别的会话在等你批准 / 这一轮结束）就重画：正在看的那一页跟着更新，
// 页内提示在 feedHint 里出。断线后补回来的都重画，但提示不会把它们当成「刚刚」（见 createHintTracker）。
client.on((state) => {
  if (!state.event && !state.summary && !state.history && !state.stream) return;
  if (ui.view === 'session') renderSession();
  if (ui.view === 'list') renderList();
});

// 网络 / 可见性是从浏览器手里抢回来的信息：断开就立刻离线，回来就重连。
const canReboot = () => !!client.conn && !client.online && !ui.pinMismatch;
window.addEventListener('offline', () => client.emit({ site: 'unreachable', reason: 'offline' }));
window.addEventListener('online', () => {
  if (canReboot()) boot();
});
document.addEventListener('visibilitychange', () => {
  if (document.visibilityState === 'visible' && canReboot()) boot();
});

// ---- 事件绑定 ----
els.pairForm.addEventListener('submit', async (ev) => {
  ev.preventDefault();
  els.pairError.hidden = true;
  let parsed;
  try {
    parsed = parsePairLink(els.pairInput.value.trim());
  } catch {
    parsed = null;
  }
  els.pairInput.value = '';
  if (!parsed) {
    els.pairError.hidden = false;
    els.pairError.textContent = '这不是一条有效的配对链接（以 nomi-phone://pair# 开头）。';
    return;
  }
  pairing = parsed;
  try {
    if (isOwnOrigin(parsed)) {
      await tryPairFromLocation();
    } else {
      try {
        sessionStorage.setItem('nomi.pair.redirect', els.pairInput.value);
      } catch {
        /* 无痕模式 */
      }
      location.href = parsed.origin + '/';
    }
  } catch (e) {
    els.pairError.hidden = false;
    els.pairError.textContent = e && e.message ? e.message : '配对失败';
  }
});

els.pairLink.addEventListener('click', () => {
  if (pairing) location.href = pairing.origin + '/';
});

els.back.addEventListener('click', () => {
  if (ui.view === 'session') client.closeStream(ui.sessionId);
  if (ui.view === 'devices') {
    show('list');
    renderList();
  } else {
    show('list');
    renderList();
  }
  renderHead(ui.lastState || client.state);
});

els.menu.addEventListener('click', async () => {
  show('devices');
  els.devicesError.hidden = true;
  renderHead(ui.lastState || client.state);
  renderDevices();
  if (client.online) {
    try {
      await client.listDevices();
      renderDevices();
    } catch {
      /* 保持缓存 / 空列表 */
    }
  }
});

els.transcript.addEventListener('scroll', () => {
  const el = els.transcript;
  ui.scrollAtBottom = el.scrollHeight - el.scrollTop - el.clientHeight < 40;
});

els.compose.addEventListener('submit', async (ev) => {
  ev.preventDefault();
  const st = client.streams.get(ui.sessionId);
  const text = els.composeText.value.trim();
  if (!st || !text || !client.online) return;
  els.send.disabled = true;
  try {
    await st.c.request('sessions.send', { sessionId: ui.sessionId, text });
    els.composeText.value = '';
    // 这一轮是手机上自己发起的：结束时的「这一轮结束了」照报，但不把「开始跑」当新闻
    hints.noteUserTurn(ui.sessionId);
  } catch (e) {
    noteError(e);
  } finally {
    render(ui.lastState || client.state);
  }
});

els.composeText.addEventListener('keydown', (ev) => {
  if (ev.key === 'Enter' && !ev.shiftKey && !ev.isComposing) {
    ev.preventDefault();
    els.compose.requestSubmit();
  }
});

els.cancel.addEventListener('click', async () => {
  const st = client.streams.get(ui.sessionId);
  if (!st || !client.online) return;
  els.cancel.disabled = true;
  try {
    await st.c.request('sessions.cancel', { sessionId: ui.sessionId });
  } catch (e) {
    noteError(e);
  } finally {
    els.cancel.disabled = false;
    renderSession();
  }
});

els.repair.addEventListener('click', () => {
  show('pair');
  renderHead(ui.lastState || client.state);
});

els.forget.addEventListener('click', () => {
  if (
    !window.confirm(
      '在这台手机上断开并清除保存的凭据？电脑上的配对记录仍然存在，可以再从电脑上撤销。',
    )
  )
    return;
  for (const k of Object.keys(localStorage)) {
    if (k === STORAGE_KEY || k.startsWith(CACHE_PREFIX)) localStorage.removeItem(k);
  }
  client.forget('unpaired'); // 原生外壳里这一步经 store.remove 把钥匙串里的那一条也删掉
  show('pair');
});

// ---- 开跑 ----
// 离线外壳（sw.js）：只缓存页面自己的静态文件，离开局域网后页面还能从缓存打开、再经中继连回电脑。
// 证书没被手机真正信任时浏览器会拒绝注册，那就和以前一样（只能在能连到电脑时打开）。
if (!native && 'serviceWorker' in navigator) {
  navigator.serviceWorker.register('sw.js').catch(() => {});
}
// 外壳运行中又从系统打开了一条配对链接：和在输入框里贴进来一样走一遍
if (native) {
  native.onPairLink = (href) => {
    els.pairInput.value = href;
    els.pairForm.requestSubmit();
  };
}
handleLocation();
if (!pairing || !isOwnOrigin(pairing)) {
  boot();
} else {
  tryPairFromLocation().catch((e) => {
    els.pairError.hidden = false;
    els.pairError.textContent = e && e.message ? e.message : '配对失败';
    show('pair');
  });
}
