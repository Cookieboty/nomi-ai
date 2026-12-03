/**
 * 对话 UI 偏好：界面形态、新对话是否用模型起标题。
 * 界面形态由两件事决定：本机装没装 agent（services/cliPresence 写入）与用户在右上角选的模式
 * （agents = 默认，只有 Nomi，可以切底座；cli = CLI 的图形界面，即原来的工作台）。
 * 只有「装了 agent 且选了 CLI 模式」时才是 dev（工作台），其余都是 normal。
 * 持久化在 localStorage（与 ConversationStore 同层）；桌面端无需主进程同步。
 */
import type { ConversationBackend } from '../types/chat';
import { isConversationBackend } from '../types/chat';

export type ChatMode = 'normal' | 'dev';
export type UiMode = 'agents' | 'cli';

/** 本机装没装 agent：沿用旧键（dev = 装了），升级后不闪 */
const MODE_KEY = 'ai-chat:chatMode';
const UI_MODE_KEY = 'ai-chat:uiMode';
const UI_MODE_HINT_KEY = 'ai-chat:uiModeHintSeen';
const SMART_TITLE_KEY = 'ai-chat:smartTitle';

type Listener = () => void;
const modeSubs = new Set<Listener>();
const listSubs = new Set<Listener>();

function read<T extends string>(key: string, allowed: readonly T[], fallback: T): T {
  try {
    if (typeof window === 'undefined' || !window.localStorage) return fallback;
    const v = window.localStorage.getItem(key);
    return v && (allowed as readonly string[]).includes(v) ? (v as T) : fallback;
  } catch {
    return fallback;
  }
}

function write(key: string, value: string): void {
  try {
    if (typeof window === 'undefined' || !window.localStorage) return;
    window.localStorage.setItem(key, value);
  } catch {
    /* ignore */
  }
}

const notifyMode = () => modeSubs.forEach((fn) => fn());

/** 本机装了任一内置 agent */
export function getCliPresent(): boolean {
  return read(MODE_KEY, ['normal', 'dev'] as const, 'normal') === 'dev';
}

/** services/cliPresence 按检测结果写入；不改用户选的模式 */
export function setCliPresent(present: boolean): void {
  if (getCliPresent() === present) return;
  write(MODE_KEY, present ? 'dev' : 'normal');
  notifyMode();
}

/** 用户在右上角选的模式；默认 Agents */
export function getUiMode(): UiMode {
  return read(UI_MODE_KEY, ['agents', 'cli'] as const, 'agents');
}

export function setUiMode(mode: UiMode): void {
  if (getUiMode() === mode) return;
  write(UI_MODE_KEY, mode);
  notifyMode();
}

/** 实际的界面形态：装了 agent 且选了 CLI 模式才是 dev（工作台） */
export function getChatMode(): ChatMode {
  return getCliPresent() && getUiMode() === 'cli' ? 'dev' : 'normal';
}

/**
 * 一次设定界面形态（测试与旧调用用）：dev = 装了 agent 且在 CLI 模式；normal = 没装 agent、Agents 模式。
 * 运行时的检测走 setCliPresent，用户切换走 setUiMode。
 */
export function setChatMode(mode: ChatMode): void {
  write(MODE_KEY, mode);
  write(UI_MODE_KEY, mode === 'dev' ? 'cli' : 'agents');
  notifyMode();
}

export function subscribeChatMode(fn: Listener): () => void {
  modeSubs.add(fn);
  return () => void modeSubs.delete(fn);
}

/** 「CLI 会话在 CLI 模式里」的提示只出现一次 */
export function getUiModeHintSeen(): boolean {
  try {
    return typeof window !== 'undefined' && window.localStorage?.getItem(UI_MODE_HINT_KEY) === '1';
  } catch {
    return false;
  }
}

export function setUiModeHintSeen(): void {
  write(UI_MODE_HINT_KEY, '1');
  notifyMode();
}

/** 侧栏会话列表的偏好（分组 / 折叠 / 置顶项目）变更订阅 */
export function subscribeConversationListView(fn: Listener): () => void {
  listSubs.add(fn);
  return () => void listSubs.delete(fn);
}

// ───── 侧栏按工作区分组 ─────
const WORKSPACE_GROUP_KEY = 'ai-chat:groupByWorkspace';
const WORKSPACE_COLLAPSED_KEY = 'ai-chat:collapsedWorkspaces';

/** 侧栏会话是否按工作区分组（默认开） */
export function getGroupByWorkspace(): boolean {
  return read(WORKSPACE_GROUP_KEY, ['on', 'off'] as const, 'on') === 'on';
}

export function setGroupByWorkspace(on: boolean): void {
  write(WORKSPACE_GROUP_KEY, on ? 'on' : 'off');
  listSubs.forEach((fn) => fn());
}

let collapsedCache: { raw: string | null; value: readonly string[] } = { raw: null, value: [] };

/** 折叠起来的工作区（分组键） */
export function getCollapsedWorkspaces(): readonly string[] {
  let raw: string | null = null;
  try {
    if (typeof window !== 'undefined' && window.localStorage)
      raw = window.localStorage.getItem(WORKSPACE_COLLAPSED_KEY);
  } catch {
    raw = null;
  }
  if (raw === collapsedCache.raw) return collapsedCache.value;
  let value: string[] = [];
  try {
    const a = raw ? (JSON.parse(raw) as unknown) : null;
    if (Array.isArray(a)) value = a.filter((k): k is string => typeof k === 'string');
  } catch {
    value = []; // 损坏的值按「全部展开」处理
  }
  collapsedCache = { raw, value };
  return value;
}

export function setWorkspaceCollapsed(key: string, collapsed: boolean): void {
  const cur = getCollapsedWorkspaces().filter((k) => k !== key);
  // 只留最近的 200 个，免得删掉的目录一直堆在里面
  const next = collapsed ? [...cur, key].slice(-200) : cur;
  write(WORKSPACE_COLLAPSED_KEY, JSON.stringify(next));
  listSubs.forEach((fn) => fn());
}

// ───── 侧栏项目置顶 ─────
const PINNED_PROJECTS_KEY = 'ai-chat:pinnedProjects';

let pinnedProjectsCache: {
  raw: string | null;
  value: Readonly<Record<string, number>>;
} = { raw: null, value: {} };

/** 已置顶的项目映射（projectId → 置顶时间戳）；返回稳定引用供 useSyncExternalStore 使用 */
export function getPinnedProjects(): Readonly<Record<string, number>> {
  let raw: string | null = null;
  try {
    if (typeof window !== 'undefined' && window.localStorage)
      raw = window.localStorage.getItem(PINNED_PROJECTS_KEY);
  } catch {
    raw = null;
  }
  if (raw === pinnedProjectsCache.raw) return pinnedProjectsCache.value;
  const value: Record<string, number> = {};
  try {
    const o = raw ? (JSON.parse(raw) as unknown) : null;
    if (o && typeof o === 'object' && !Array.isArray(o)) {
      for (const [k, v] of Object.entries(o as Record<string, unknown>)) {
        if (typeof v === 'number' && Number.isFinite(v) && v > 0) value[k] = v;
      }
    }
  } catch {
    /* 损坏的值按「无置顶」处理 */
  }
  pinnedProjectsCache = { raw, value };
  return value;
}

export function setProjectPinned(projectId: string, pinned: boolean, ts = Date.now()): void {
  const cur = { ...getPinnedProjects() };
  if (pinned) {
    cur[projectId] = ts > 0 ? ts : 1;
    // 只留最近的 200 个，免得已删除项目一直堆在里面
    const entries = Object.entries(cur);
    if (entries.length > 200) {
      entries.sort((a, b) => b[1] - a[1]);
      const trimmed: Record<string, number> = {};
      for (const [k, v] of entries.slice(0, 200)) trimmed[k] = v;
      write(PINNED_PROJECTS_KEY, JSON.stringify(trimmed));
      listSubs.forEach((fn) => fn());
      return;
    }
  } else {
    delete cur[projectId];
  }
  write(PINNED_PROJECTS_KEY, JSON.stringify(cur));
  listSubs.forEach((fn) => fn());
}

// ───── CLI 模式：会话列表顶部的 agent 图标筛选条 ─────
//
// 与 main 上的「端点图标列」同一套语义（点选中 → 只看这个 agent；再点一次 → 回到全部），
// 但摆到了会话列表顶部横排。两份偏好：
//   · filter：当前选中的 agent（null = 全部）；
//   · order：竖排这一列显示哪些 CLI agent 与它们的顺序（null = 自动按会话多的在前；装了几个排几个，不截断；
//     Nomi 常驻第一枚、不写进这份列表也能在，取数见 components/Sidebar/agentStrip.ts）。收起一枚 = 从这份列表里去掉。
const AGENT_FILTER_KEY = 'ai-chat:sidebarAgentFilter';
const AGENT_ORDER_KEY = 'ai-chat:sidebarAgentOrder';

const readJson = <T>(key: string, fallback: T): T => {
  try {
    if (typeof window === 'undefined' || !window.localStorage) return fallback;
    const raw = window.localStorage.getItem(key);
    return raw ? (JSON.parse(raw) as T) : fallback;
  } catch {
    return fallback;
  }
};

/**
 * 给 useSyncExternalStore 用的稳定快照：
 * getSnapshot 每次 render 都会被调，返回新数组会让 React 认为「一直在变」而无限重渲染
 * （实测：Maximum update depth exceeded）。同一个 raw 字符串只算一次，引用不变。
 */
const listCache = new Map<string, { raw: string | null; value: readonly ConversationBackend[] }>();
const stableAgentList = (key: string): readonly ConversationBackend[] => {
  let raw: string | null;
  try {
    raw = window.localStorage?.getItem(key) ?? null;
  } catch {
    raw = null;
  }
  const hit = listCache.get(key);
  if (hit && hit.raw === raw) return hit.value;
  let parsed: unknown;
  try {
    parsed = raw ? JSON.parse(raw) : null;
  } catch {
    parsed = null;
  }
  const value = agentsOnly(parsed);
  listCache.set(key, { raw, value });
  return value;
};

/** 只保留合法的 agent（Nomi 也算一枚：它的会话跟 CLI 会话一样要能单独筛） */
const agentsOnly = (v: unknown): ConversationBackend[] =>
  Array.isArray(v)
    ? [...new Set(v.filter((x): x is ConversationBackend => isConversationBackend(x)))]
    : [];

/** 当前筛选的 agent；null = 全部（CLI 模式下才有意义） */
export function getAgentFilter(): ConversationBackend | null {
  const v = readJson<unknown>(AGENT_FILTER_KEY, null);
  return isConversationBackend(v) ? v : null;
}

export function setAgentFilter(backend: ConversationBackend | null): void {
  if (backend === null) write(AGENT_FILTER_KEY, 'null');
  else if (!isConversationBackend(backend)) return;
  else write(AGENT_FILTER_KEY, JSON.stringify(backend));
  listSubs.forEach((fn) => fn());
}

/** 自定义顺序（也就是条上显示哪几枚）；null = 自动（会话多的前 5 个） */
export function getAgentOrder(): readonly ConversationBackend[] | null {
  const raw = readJson<unknown>(AGENT_ORDER_KEY, null);
  if (!Array.isArray(raw)) return null;
  const list = stableAgentList(AGENT_ORDER_KEY);
  return list.length ? list : null;
}

export function setAgentOrder(order: readonly ConversationBackend[] | null): void {
  if (!order?.length) write(AGENT_ORDER_KEY, 'null');
  else write(AGENT_ORDER_KEY, JSON.stringify(agentsOnly(order)));
  // 条上不显示的 agent 不能再是当前筛选：否则列表被一个看不见的图标过滤着
  // （Nomi 常驻条上，不进 order 也照样在）
  const filtered = getAgentFilter();
  if (filtered && filtered !== 'nomi' && order?.length && !order.includes(filtered))
    write(AGENT_FILTER_KEY, 'null');
  listSubs.forEach((fn) => fn());
}

// ───── 供应商页当前端点（设置 → 供应商 顶部的端点切换） ─────
const PROVIDER_ENDPOINT_KEY = 'ai-chat:providerEndpoint';
const providerEpSubs = new Set<Listener>();

/** agent 页的当前标签：内置 agent 端点之一，或「监视与会话」 */
/** general = 运行环境与权限（agent 页左栏）；旧版本存的 external（外部 CLI）不再认，回到默认 */
export type CodingTab = ConversationBackend | 'monitor' | 'delegate' | 'general';
export const isCodingTab = (v: unknown): v is CodingTab =>
  v === 'monitor' || v === 'delegate' || v === 'general' || isConversationBackend(v);

export function getProviderEndpoint(): CodingTab {
  try {
    if (typeof window === 'undefined' || !window.localStorage) return 'nomi';
    const v = window.localStorage.getItem(PROVIDER_ENDPOINT_KEY);
    return isCodingTab(v) ? v : 'nomi';
  } catch {
    return 'nomi';
  }
}

export function setProviderEndpoint(backend: CodingTab): void {
  write(PROVIDER_ENDPOINT_KEY, backend);
  providerEpSubs.forEach((fn) => fn());
}

export function subscribeProviderEndpoint(fn: Listener): () => void {
  providerEpSubs.add(fn);
  return () => void providerEpSubs.delete(fn);
}

/** 已下线功能留在本机的设置：启动时删掉，不留无主数据 */
const RETIRED_KEYS = [
  // 左上角常驻入口（及设置 → 通用 → 常驻入口）已删除
  'cd.chat.pins',
  // 侧栏端点（agent）图标列已删除：项目树全项目唯一，不再按端点筛选 / 排序 / 显示
  'ai-chat:conversationListView',
  'ai-chat:endpointFilter',
  'ai-chat:sidebarEndpoints',
  'ai-chat:sidebarEndpointOrder',
];

export function dropRetiredPrefs(): void {
  try {
    for (const k of RETIRED_KEYS) window.localStorage?.removeItem(k);
  } catch {
    /* 存储不可用：无需清理 */
  }
}

const smartTitleSubs = new Set<Listener>();

/**
 * 新对话用当前聊天模型起标题（默认开）：会把第一条消息再发给模型一次、消耗少量 token。
 * 关掉后用第一句话作标题，不额外请求。
 */
export function getSmartTitle(): boolean {
  return read(SMART_TITLE_KEY, ['on', 'off'] as const, 'on') === 'on';
}

export function setSmartTitle(on: boolean): void {
  write(SMART_TITLE_KEY, on ? 'on' : 'off');
  smartTitleSubs.forEach((fn) => fn());
}

export function subscribeSmartTitle(fn: Listener): () => void {
  smartTitleSubs.add(fn);
  return () => void smartTitleSubs.delete(fn);
}

// ───── 新建 Nomi 对话时记住的上次默认底座与模型配置 ─────
const MANAGED_DEFAULT_RUNTIME_KEY = 'ai-chat:managedDefaultRuntime';
const managedDefaultSubs = new Set<Listener>();
const MANAGED_SOURCES = new Set(['local', 'official', 'thirdParty']);

export interface ManagedBackendDefaultPref {
  source?: 'local' | 'official' | 'thirdParty';
  model?: string;
  effort?: string;
  accountId?: string;
  permissionMode?: string;
}

export interface ManagedDefaultRuntimePref {
  backend: string;
  perBackend?: Record<string, ManagedBackendDefaultPref>;
}

function sanitizeManagedBackendPref(raw: unknown): ManagedBackendDefaultPref | undefined {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return undefined;
  const r = raw as Record<string, unknown>;
  const out: ManagedBackendDefaultPref = {};
  if (typeof r.source === 'string' && MANAGED_SOURCES.has(r.source)) {
    out.source = r.source as ManagedBackendDefaultPref['source'];
  }
  if (typeof r.model === 'string') {
    const model = r.model.trim();
    if (model && model !== 'cli-default' && model !== 'chat-route') {
      out.model = model;
    }
  }
  if (typeof r.effort === 'string') {
    const effort = r.effort.trim();
    if (effort && effort !== 'default') {
      out.effort = effort;
    }
  }
  if (typeof r.accountId === 'string' && (!out.source || out.source === 'official')) {
    const accountId = r.accountId.trim();
    if (
      accountId &&
      accountId !== 'default' &&
      accountId !== 'local' &&
      accountId !== 'thirdParty' &&
      !accountId.startsWith('config-source:')
    ) {
      out.accountId = accountId;
    }
  }
  if (typeof r.permissionMode === 'string') {
    const permissionMode = r.permissionMode.trim();
    if (permissionMode && permissionMode !== 'bypass') {
      out.permissionMode = permissionMode;
    }
  }
  return Object.keys(out).length > 0 ? out : undefined;
}

export function getManagedDefaultRuntime(): ManagedDefaultRuntimePref | null {
  try {
    if (typeof window === 'undefined' || !window.localStorage) return null;
    const raw = window.localStorage.getItem(MANAGED_DEFAULT_RUNTIME_KEY);
    if (!raw) return null;
    const parsed = JSON.parse(raw) as unknown;
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return null;
    const obj = parsed as Record<string, unknown>;
    const backend = typeof obj.backend === 'string' ? obj.backend.trim() : '';
    if (!backend) return null;
    const perBackend: Record<string, ManagedBackendDefaultPref> = {};
    if (obj.perBackend && typeof obj.perBackend === 'object' && !Array.isArray(obj.perBackend)) {
      for (const [k, v] of Object.entries(obj.perBackend as Record<string, unknown>)) {
        const key = k.trim();
        if (!key) continue;
        const cleaned = sanitizeManagedBackendPref(v);
        if (key === 'api') {
          if (cleaned) perBackend[key] = cleaned;
          continue;
        }
        perBackend[key] = cleaned ?? {};
      }
    }
    return Object.keys(perBackend).length > 0 ? { backend, perBackend } : { backend };
  } catch {
    return null;
  }
}

export function saveManagedDefaultRuntime(input: {
  backend: string;
  source?: string;
  model?: string;
  effort?: string;
  accountId?: string;
  permissionMode?: string;
}): void {
  const backend = typeof input.backend === 'string' ? input.backend.trim() : '';
  if (!backend) return;
  const prev = getManagedDefaultRuntime();
  const perBackend: Record<string, ManagedBackendDefaultPref> = { ...(prev?.perBackend ?? {}) };
  if (backend === 'api') {
    const hasModelField = input.model !== undefined;
    const hasEffortField = input.effort !== undefined;
    if (hasModelField || hasEffortField) {
      const merged: Record<string, unknown> = { ...(perBackend.api ?? {}) };
      if (hasModelField) {
        const model = typeof input.model === 'string' ? input.model.trim() : '';
        if (model && model !== 'cli-default' && model !== 'chat-route') {
          merged.model = model;
        } else {
          delete merged.model;
        }
      }
      if (hasEffortField) {
        const effort = typeof input.effort === 'string' ? input.effort.trim() : '';
        if (effort && effort !== 'default') {
          merged.effort = effort;
        } else {
          delete merged.effort;
        }
      }
      const cleaned = sanitizeManagedBackendPref(merged);
      if (cleaned) perBackend.api = cleaned;
      else delete perBackend.api;
    }
  } else {
    const cleaned = sanitizeManagedBackendPref(input);
    perBackend[backend] = cleaned ?? {};
  }
  const next: ManagedDefaultRuntimePref =
    Object.keys(perBackend).length > 0 ? { backend, perBackend } : { backend };
  write(MANAGED_DEFAULT_RUNTIME_KEY, JSON.stringify(next));
  managedDefaultSubs.forEach((fn) => fn());
}

export function clearManagedDefaultRuntime(): void {
  try {
    window.localStorage?.removeItem(MANAGED_DEFAULT_RUNTIME_KEY);
  } catch {
    /* ignore */
  }
  managedDefaultSubs.forEach((fn) => fn());
}

/** 默认托管后端变化（保存 / 清除）时通知，供引导等处同步选中态 */
export function subscribeManagedDefaultRuntime(fn: Listener): () => void {
  managedDefaultSubs.add(fn);
  return () => void managedDefaultSubs.delete(fn);
}
