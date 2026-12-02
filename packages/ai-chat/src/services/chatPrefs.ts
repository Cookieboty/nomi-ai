/**
 * 对话 UI 偏好：界面形态、侧栏「全部|按端」、新对话是否用模型起标题。
 * 界面形态由两件事决定：本机装没装 agent（services/cliPresence 写入）与用户在右上角选的模式
 * （agents = 默认，只有 Nomi，可以切底座；cli = CLI 的图形界面，即原来的工作台）。
 * 只有「装了 agent 且选了 CLI 模式」时才是 dev（工作台），其余都是 normal。
 * 持久化在 localStorage（与 ConversationStore 同层）；桌面端无需主进程同步。
 */
export type ChatMode = 'normal' | 'dev';
export type UiMode = 'agents' | 'cli';
export type ConversationListView = 'all' | 'by-endpoint';

/** 本机装没装 agent：沿用旧键（dev = 装了），升级后不闪 */
const MODE_KEY = 'ai-chat:chatMode';
const UI_MODE_KEY = 'ai-chat:uiMode';
const UI_MODE_HINT_KEY = 'ai-chat:uiModeHintSeen';
const LIST_VIEW_KEY = 'ai-chat:conversationListView';
const ENDPOINT_FILTER_KEY = 'ai-chat:endpointFilter';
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

export function getConversationListView(): ConversationListView {
  return read(LIST_VIEW_KEY, ['all', 'by-endpoint'] as const, 'all');
}

export function setConversationListView(view: ConversationListView): void {
  write(LIST_VIEW_KEY, view);
  listSubs.forEach((fn) => fn());
}

export function subscribeConversationListView(fn: Listener): () => void {
  listSubs.add(fn);
  return () => void listSubs.delete(fn);
}

import type { ConversationBackend } from '../types/chat';
import { isConversationBackend } from '../types/chat';

export function getEndpointFilter(): ConversationBackend {
  try {
    if (typeof window === 'undefined' || !window.localStorage) return 'nomi';
    const v = window.localStorage.getItem(ENDPOINT_FILTER_KEY);
    return isConversationBackend(v) ? v : 'nomi';
  } catch {
    return 'nomi';
  }
}

export function setEndpointFilter(backend: ConversationBackend): void {
  write(ENDPOINT_FILTER_KEY, backend);
  listSubs.forEach((fn) => fn());
}

// ───── 侧栏「按端」里显示哪些端点 ─────
const ENDPOINT_VIS_KEY = 'ai-chat:sidebarEndpoints';

/**
 * 某个 agent 端点在侧栏「按端」里的显示方式：
 * auto（默认，没有显式设置）= 有对话 / 标签 / 历史时才显示；show = 总是显示；hide = 不显示。
 * Nomi 总是显示，不参与设置。
 */
export type EndpointVisibility = 'auto' | 'show' | 'hide';
export type EndpointVisibilityMap = Partial<Record<ConversationBackend, 'show' | 'hide'>>;

let visCache: { raw: string | null; value: EndpointVisibilityMap } = { raw: null, value: {} };

/** 只存显式设置；返回同一个对象直到存储变化（供 useSyncExternalStore 使用） */
export function getEndpointVisibility(): EndpointVisibilityMap {
  let raw: string | null = null;
  try {
    if (typeof window !== 'undefined' && window.localStorage)
      raw = window.localStorage.getItem(ENDPOINT_VIS_KEY);
  } catch {
    raw = null;
  }
  if (raw === visCache.raw) return visCache.value;
  const value: EndpointVisibilityMap = {};
  try {
    const o = raw ? (JSON.parse(raw) as Record<string, unknown>) : {};
    for (const [k, v] of Object.entries(o ?? {}))
      if (isConversationBackend(k) && k !== 'nomi' && (v === 'show' || v === 'hide')) value[k] = v;
  } catch {
    /* 损坏的值按「全部自动」处理 */
  }
  visCache = { raw, value };
  return value;
}

export function setEndpointVisibility(backend: ConversationBackend, v: EndpointVisibility): void {
  if (backend === 'nomi') return;
  const next: EndpointVisibilityMap = { ...getEndpointVisibility() };
  if (v === 'auto') delete next[backend];
  else next[backend] = v;
  write(ENDPOINT_VIS_KEY, JSON.stringify(next));
  listSubs.forEach((fn) => fn());
}

/**
 * 侧栏「按端」实际显示的端点：Nomi 总是显示；显式「显示 / 隐藏」按设置；
 * 没有显式设置的端点，本机装了或有对话（含标签 / 磁盘历史）就显示。
 */
export function visibleEndpoints(
  all: readonly ConversationBackend[],
  vis: EndpointVisibilityMap,
  activity: Partial<Record<ConversationBackend, number>>,
  installed: (b: ConversationBackend) => boolean = () => false,
): ConversationBackend[] {
  return all.filter((b) => {
    if (b === 'nomi') return true;
    const v = vis[b];
    if (v === 'show') return true;
    if (v === 'hide') return false;
    return installed(b) || (activity[b] ?? 0) > 0;
  });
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

// ───── 侧栏端点的排列顺序 ─────
const ENDPOINT_ORDER_KEY = 'ai-chat:sidebarEndpointOrder';

let orderCache: { raw: string | null; value: ConversationBackend[] | null } = {
  raw: null,
  value: null,
};

/** 用户拖拽后的 agent 端点顺序；null = 自动（按对话数从多到少）。Nomi 固定在最前，不在其中 */
export function getEndpointOrder(): ConversationBackend[] | null {
  let raw: string | null = null;
  try {
    if (typeof window !== 'undefined' && window.localStorage)
      raw = window.localStorage.getItem(ENDPOINT_ORDER_KEY);
  } catch {
    raw = null;
  }
  if (raw === orderCache.raw) return orderCache.value;
  let value: ConversationBackend[] | null = null;
  try {
    const a = raw ? (JSON.parse(raw) as unknown) : null;
    if (Array.isArray(a)) {
      value = [];
      for (const k of a)
        if (isConversationBackend(k) && k !== 'nomi' && !value.includes(k)) value.push(k);
    }
  } catch {
    value = null; // 损坏的值按「自动」处理
  }
  orderCache = { raw, value };
  return value;
}

/** null 恢复为按对话数自动排序 */
export function setEndpointOrder(order: readonly ConversationBackend[] | null): void {
  try {
    if (order === null) window.localStorage?.removeItem(ENDPOINT_ORDER_KEY);
    else write(ENDPOINT_ORDER_KEY, JSON.stringify(order.filter((b) => b !== 'nomi')));
  } catch {
    /* ignore */
  }
  listSubs.forEach((fn) => fn());
}

/**
 * 端点的排列：Nomi 固定最前；其余按自定义顺序（新出现、不在自定义里的排在后面，按对话数），
 * 没有自定义时按对话数从多到少，相同时保持默认顺序。
 */
export function orderEndpoints(
  list: readonly ConversationBackend[],
  activity: Partial<Record<ConversationBackend, number>>,
  custom: readonly ConversationBackend[] | null,
): ConversationBackend[] {
  const cli: ConversationBackend[] = list.filter((b) => b !== 'nomi');
  const byCount = (a: ConversationBackend, b: ConversationBackend) =>
    (activity[b] ?? 0) - (activity[a] ?? 0) || cli.indexOf(a) - cli.indexOf(b);
  const known = custom ? custom.filter((b) => cli.includes(b)) : [];
  const rest = cli.filter((b) => !known.includes(b)).sort(byCount);
  return [...(list.includes('nomi') ? (['nomi'] as const) : []), ...known, ...rest];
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
