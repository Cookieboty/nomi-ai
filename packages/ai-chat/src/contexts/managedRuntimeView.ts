/**
 * ManagedRuntimeContext 的视图投影、WeakMap 缓存、`runtimeChanged` 增量合并与 adopt 回退辅助。
 */
import type {
  ManagedRuntimeSource,
  ManagedRuntimeView,
  ManagedSwitchInput,
  RuntimeChoiceView,
} from '../components/ManagedRuntimeDock/types';
import { api, hasTransport } from '../services/api';
import { saveManagedDefaultRuntime } from '../services/chatPrefs';
import type { ConversationStore } from '../services/conversationStore';

export const IDLE_PHASES = new Set(['idle', 'completed', 'canceled', 'failed-pre-submit']);

const managedViewCacheByTransport = new WeakMap<object, Map<string, ManagedRuntimeView>>();

export function getManagedViewCache(): Map<string, ManagedRuntimeView> | null {
  const fn = api.conversations?.runtimeState;
  if (!hasTransport() || typeof fn !== 'function') return null;
  let map = managedViewCacheByTransport.get(fn);
  if (!map) {
    map = new Map<string, ManagedRuntimeView>();
    managedViewCacheByTransport.set(fn, map);
  }
  return map;
}

export function readCachedView(
  conversationId: string | undefined,
  hidden: boolean | undefined,
  store?: ConversationStore,
): ManagedRuntimeView | null {
  if (hidden || !conversationId) return null;
  const cache = getManagedViewCache();
  const cached = cache?.get(conversationId) ?? null;
  if (!cached) return null;
  if (
    store &&
    typeof store.isManaged === 'function' &&
    store.isManaged(conversationId) !== cached.managed
  ) {
    cache?.delete(conversationId);
    return null;
  }
  return cached;
}

export function rememberManagedState(
  state:
    | {
        backend?: string;
        source?: string;
        model?: string;
        effort?: string;
        accountId?: string;
        permissionMode?: string;
      }
    | null
    | undefined,
): void {
  if (!state || typeof state !== 'object' || !state.backend) return;
  saveManagedDefaultRuntime({
    backend: state.backend,
    ...(state.source ? { source: state.source } : {}),
    ...(state.model ? { model: state.model } : {}),
    ...(state.effort ? { effort: state.effort } : {}),
    ...(state.accountId ? { accountId: state.accountId } : {}),
    ...(state.permissionMode ? { permissionMode: state.permissionMode } : {}),
  });
}

export type RuntimeStateSnapshot = Awaited<ReturnType<typeof api.conversations.runtimeState>>;

export function isRuntimeStateSnapshot(value: unknown): value is RuntimeStateSnapshot {
  return (
    Boolean(value) &&
    typeof value === 'object' &&
    typeof (value as { backend?: unknown }).backend === 'string' &&
    typeof (value as { phase?: unknown }).phase === 'string'
  );
}

/** 将内核 runtimeState 字段投影到 ManagedRuntimeView 上 */
function projectRuntimeFields(
  base: ManagedRuntimeView,
  state: RuntimeStateSnapshot,
  busy: boolean,
): ManagedRuntimeView {
  return {
    ...base,
    source: (state.source as ManagedRuntimeSource | undefined) ?? base.source,
    phase: state.phase,
    recovery: state.recovery,
    generation: state.generation,
    detail: state.detail,
    model: state.model,
    accountId: state.accountId,
    permissionMode: state.permissionMode,
    effort: state.effort,
    longContext: state.longContext,
    contextLimit: state.contextLimit,
    partial: state.partial,
    thinking: state.thinking,
    thinkingActive: state.thinkingActive,
    contextTokens: state.contextTokens,
    contextWindow: state.contextWindow,
    status: state.status,
    notice: state.notice,
    commands: state.commands,
    token: state.token,
    approvals: state.approvals,
    approvalDetails: state.approvalDetails,
    trace: state.trace,
    failedRequest: state.failedRequest,
    pendingSwitch: state.pendingSwitch,
    lastSwitch: state.lastSwitch,
    capabilities: state.capabilities,
    busy,
  };
}

export async function fetchManagedView(
  conversationId?: string,
): Promise<ManagedRuntimeView | null> {
  if (!hasTransport() || typeof api.conversations?.runtimeCapabilities !== 'function') {
    return null;
  }
  const [caps, snapshot] = await Promise.all([
    api.conversations.runtimeCapabilities(conversationId ? { id: conversationId } : undefined),
    conversationId ? api.conversations.state() : Promise.resolve(null),
  ]);
  const managed = Boolean(
    conversationId && snapshot && (snapshot.managed ?? []).includes(conversationId),
  );
  const next: ManagedRuntimeView = {
    supported: caps.supported,
    managed,
    backend: '',
    phase: 'idle',
    recovery: 'none',
    generation: 0,
    detail: caps.detail,
    choices: caps.choices as RuntimeChoiceView[],
    busy: false,
  };
  if (managed && conversationId) {
    const state = await api.conversations.runtimeState({ id: conversationId });
    return {
      ...projectRuntimeFields(next, state, !IDLE_PHASES.has(state.phase)),
      backend: state.backend,
    };
  }
  return next;
}

/** 根据内核返回的最新 RuntimeStateSnapshot 直接投影到当前视图与缓存，避免重复全量拉取 */
export function applyRuntimeState(
  prev: ManagedRuntimeView | null,
  state: RuntimeStateSnapshot,
  conversationId?: string,
): ManagedRuntimeView | null {
  if (!prev) return null;
  const updated: ManagedRuntimeView = {
    ...projectRuntimeFields(prev, state, !IDLE_PHASES.has(state.phase)),
    managed: true,
    backend: state.backend,
    error: undefined,
  };
  if (conversationId) {
    getManagedViewCache()?.set(conversationId, updated);
  }
  return updated;
}

/** 同 generation 运行中的增量状态合并：直接更新视图并同步写回 Transport WeakMap 缓存 */
export function mergeRunningRuntimeState(
  prev: ManagedRuntimeView | null,
  state: RuntimeStateSnapshot,
  conversationId: string,
): ManagedRuntimeView | null {
  if (
    prev &&
    prev.managed &&
    prev.backend === state.backend &&
    prev.generation === state.generation
  ) {
    const updated = projectRuntimeFields(prev, state, true);
    getManagedViewCache()?.set(conversationId, updated);
    return updated;
  }
  return prev;
}

/** 接管当前会话为指定托管后端：附带预设参数失败时回退为无 extras 重试 */
export async function adoptWithFallback(
  targetId: string,
  backend: string,
  initPayload: Partial<Omit<ManagedSwitchInput, 'backend'>>,
  store?: ConversationStore,
): Promise<RuntimeStateSnapshot> {
  const hasInitExtras = Object.keys(initPayload).length > 0;
  let state: RuntimeStateSnapshot;
  try {
    state = await api.conversations.runtimeAdopt({
      id: targetId,
      backend,
      confirm: true,
      ...initPayload,
    });
  } catch (err) {
    if (!hasInitExtras) throw err;
    state = await api.conversations.runtimeAdopt({
      id: targetId,
      backend,
      confirm: true,
    });
  }
  rememberManagedState(state);
  await store?.refreshManaged?.(targetId);
  return state;
}
