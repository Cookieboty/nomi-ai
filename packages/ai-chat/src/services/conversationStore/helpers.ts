import { t } from '@nomi-ai/ui';

import {
  isConversationBackend,
  type ChatMessage,
  type ConversationBackend,
} from '../../types/chat';
import type { ConversationMeta, ConversationSnapshot } from '../conversationKernel';
import { isDefaultChatName } from '../sessionTitle';

import {
  firstMessageChatName,
  previewOf,
  type CreateConversationOpts,
  type ForkConversationOpts,
} from './types';

export function computeNextPreview(
  previews: Record<string, string>,
  id: string,
  messages: readonly ChatMessage[],
): { preview?: string } {
  const next = previewOf(messages);
  if (previews[id] === next) return {};
  previews[id] = next;
  return { preview: next };
}

export function isNomiMeta(meta: ConversationMeta | undefined): meta is ConversationMeta {
  return !!meta && meta.backend === 'nomi' && !meta.tabId;
}

export function pickLatest(list: readonly ConversationMeta[]): ConversationMeta | undefined {
  return list.reduce<ConversationMeta | undefined>(
    (acc, c) => (!acc || c.updatedAt > acc.updatedAt ? c : acc),
    undefined,
  );
}

export function normalizeSnapshot(s: ConversationSnapshot | undefined): {
  managed: Set<string>;
  index: ConversationMeta[];
  previews: Record<string, string>;
  counts: Array<[string, number]>;
  current: string | undefined;
  lastNomi: string | undefined;
} {
  return {
    managed: new Set(s?.managed ?? []),
    // 旧版无 backend 的行 → nomi；非法 backend 也回退 nomi（只在内存里改，下次写元信息时落盘）
    index: (s?.conversations ?? []).map((c) =>
      isConversationBackend(c.backend) ? c : { ...c, backend: 'nomi' as const },
    ),
    previews: { ...(s?.previews ?? {}) },
    counts: Object.entries(s?.counts ?? {}),
    current: s?.current,
    lastNomi: s?.lastNomi,
  };
}

export function buildNewMeta(
  opts: CreateConversationOpts,
  id: string,
  ts: number,
  defaultNomiProject: () => string | undefined,
): ConversationMeta {
  const meta: ConversationMeta = {
    id,
    name: opts.name ?? t('ui.chat-settings.new-chat'),
    createdAt: ts,
    updatedAt: ts,
    backend: opts.backend ?? 'nomi',
    ...(opts.tabId ? { tabId: opts.tabId } : {}),
  };
  const projectId =
    meta.backend === 'nomi' && !opts.tabId
      ? opts.projectId === undefined
        ? defaultNomiProject()
        : (opts.projectId ?? undefined)
      : undefined;
  if (projectId) meta.projectId = projectId;
  return meta;
}

export function buildPointerOp(
  curState: { current: string | undefined; lastNomi: string | undefined },
  current: string | null | undefined,
  lastNomi: string | undefined,
): {
  nextCurrent: string | undefined;
  nextLastNomi: string | undefined;
  op?: { kind: 'pointers'; current?: string | null; lastNomi?: string | null };
} {
  let nextCurrent = curState.current;
  let nextLastNomi = curState.lastNomi;
  const op: { kind: 'pointers'; current?: string | null; lastNomi?: string | null } = {
    kind: 'pointers',
  };
  if (current !== undefined && (current ?? undefined) !== curState.current) {
    nextCurrent = current ?? undefined;
    op.current = current;
  }
  if (lastNomi !== undefined && lastNomi !== curState.lastNomi) {
    nextLastNomi = lastNomi;
    op.lastNomi = lastNomi;
  }
  return {
    nextCurrent,
    nextLastNomi,
    ...(op.current !== undefined || op.lastNomi !== undefined ? { op } : {}),
  };
}

export function applyMetaPatch(
  index: readonly ConversationMeta[],
  id: string,
  patch: Partial<Omit<ConversationMeta, 'id' | 'createdAt'>>,
  now: () => number,
): { index: ConversationMeta[]; updated: ConversationMeta | undefined } {
  let updated: ConversationMeta | undefined;
  const next = index.map((c) => {
    if (c.id !== id) return c;
    updated = {
      ...c,
      ...patch,
      id: c.id,
      createdAt: c.createdAt,
      updatedAt: patch.updatedAt ?? now(),
    };
    return updated;
  });
  return { index: next, updated };
}

export function touchConversationMeta(
  index: readonly ConversationMeta[],
  id: string,
  now: number,
  message?: ChatMessage,
): { index: ConversationMeta[]; updated: ConversationMeta | undefined } {
  let updated: ConversationMeta | undefined;
  const next = index.map((c) => {
    if (c.id !== id) return c;
    const cleaned =
      message && message.role === 'user' && isDefaultChatName(c.name)
        ? firstMessageChatName(message.content)
        : '';
    updated = {
      ...c,
      name: cleaned || c.name,
      updatedAt: now,
      modelId: message?.modelId ?? c.modelId,
    };
    return updated;
  });
  return { index: next, updated };
}

export function planTabUpsert(
  index: readonly ConversationMeta[],
  tab: {
    id: string;
    title: string;
    backend: ConversationBackend;
    createdAt: number;
    updatedAt: number;
    cliSessionId?: string;
  },
  newId: () => string,
  now: () => number,
):
  | { kind: 'update'; id: string; patch: Partial<Omit<ConversationMeta, 'id' | 'createdAt'>> }
  | { kind: 'create'; meta: ConversationMeta } {
  if (tab.backend === 'nomi') throw new Error('CLI tab sync requires a non-nomi backend');
  // tab id 是当前窗口里的标签身份；CLI session id 是本机历史的稳定身份。
  // 优先按标签更新，标签被重建但仍绑定同一 CLI 会话时再按 session id 接回原镜像。
  const existing =
    index.find((c) => c.tabId === tab.id) ??
    (tab.cliSessionId
      ? index.find((c) => c.backend === tab.backend && c.cliSessionId === tab.cliSessionId)
      : undefined);
  if (existing) {
    return {
      kind: 'update',
      id: existing.id,
      patch: {
        name: tab.title,
        backend: tab.backend,
        tabId: tab.id,
        cliSessionId: tab.cliSessionId,
        // 重命名标签不一定会改 tab.updatedAt，镜像时间不能因此倒退。
        updatedAt: Math.max(existing.updatedAt, tab.updatedAt || now()),
      },
    };
  }
  const ts = now();
  return {
    kind: 'create',
    meta: {
      id: newId(),
      name: tab.title,
      createdAt: tab.createdAt || ts,
      updatedAt: tab.updatedAt || ts,
      backend: tab.backend,
      tabId: tab.id,
      ...(tab.cliSessionId ? { cliSessionId: tab.cliSessionId } : {}),
    },
  };
}

export function planFork(
  src: ConversationMeta | undefined,
  sourceId: string,
  loaded: boolean,
  getSourceMessages: () => ChatMessage[],
  opts: ForkConversationOpts,
): { createOpts: CreateConversationOpts; msgs: ChatMessage[] } {
  if (!src) throw new Error(`unknown conversation: ${sourceId}`);
  if (!opts.messages && !loaded) throw new Error(`conversation not loaded: ${sourceId}`);
  const msgs = opts.messages ?? getSourceMessages();
  const backend = opts.backend ?? src.backend;
  const projectId = backend === 'nomi' ? (opts.projectId ?? src.projectId) : undefined;
  return {
    createOpts: {
      name: opts.name ?? t('ui.cli-monitor.copy', src.name),
      backend,
      tabId: opts.tabId,
      // 源没有项目时显式传 null：create 的 undefined 表示「沿用当前会话的项目」，副本不该被归进去（#308）
      ...(backend === 'nomi' ? { projectId: projectId ?? null } : {}),
      activate: true,
    },
    msgs,
  };
}

export function findEmptyNomiMeta(
  index: readonly ConversationMeta[],
  projectId: string | undefined,
  exclude: string | readonly string[] | undefined,
  hasMessages: (id: string) => boolean,
): ConversationMeta | undefined {
  const want = projectId ?? '';
  const skip = new Set(typeof exclude === 'string' ? [exclude] : (exclude ?? []));
  return index.find(
    (c) =>
      !skip.has(c.id) &&
      isNomiMeta(c) &&
      !c.archivedAt &&
      (c.projectId ?? '') === want &&
      !hasMessages(c.id),
  );
}

export function planDelete(
  index: readonly ConversationMeta[],
  id: string,
  currentId: string | undefined,
): {
  remaining: ConversationMeta[];
  removed: ConversationMeta | undefined;
  shouldMoveCurrent: boolean;
  nextActive: ConversationMeta | undefined;
} {
  const removed = index.find((c) => c.id === id);
  const remaining = index.filter((c) => c.id !== id);
  const shouldMoveCurrent = currentId === id;
  const sameBackend = removed ? remaining.filter((c) => c.backend === removed.backend) : remaining;
  return {
    remaining,
    removed,
    shouldMoveCurrent,
    nextActive: shouldMoveCurrent ? pickLatest(sameBackend) : undefined,
  };
}
