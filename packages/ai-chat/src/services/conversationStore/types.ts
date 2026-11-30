import type { ChatMessage, ConversationBackend } from '../../types/chat';
import type { ConversationKernel, ConversationSnapshot } from '../conversationKernel';
import { splitFileAttachments } from '../fileAttachments';

export interface KeyValueStorage {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
  removeItem(key: string): void;
}

export function createMemoryStorage(): KeyValueStorage & {
  readonly length: number;
  key(i: number): string | null;
} {
  const map = new Map<string, string>();
  return {
    getItem: (k) => map.get(k) ?? null,
    setItem: (k, v) => void map.set(k, String(v)),
    removeItem: (k) => void map.delete(k),
    get length() {
      return map.size;
    },
    key: (i) => [...map.keys()][i] ?? null,
  };
}

export const PREVIEW_LEN = 300;

export interface ConversationStoreOptions {
  /** 内核端口；不给 = 只在内存里（测试 / 浏览器预览），消息缓存不淘汰 */
  kernel?: ConversationKernel;
  /** 启动时取好的索引（conversationBoot）；不给 = 空 */
  snapshot?: ConversationSnapshot;
  /** 每个会话最多保留的消息条数（超出丢弃最旧的），默认 1000 */
  maxMessages?: number;
  /** 同时留在内存里的会话份数（LRU）。当前会话不会被淘汰。默认 12。 */
  maxCachedConversations?: number;
  /**
   * 内存里消息缓存的总字符预算（按 JSON 长度计），默认 8M 字符：普通长度的会话能留住 8–12 段，
   * 少数巨型会话也不会把堆撑爆。当前会话不会被淘汰。
   */
  maxCachedChars?: number;
  now?: () => number;
  newId?: () => string;
  /** 写失败后的退避（毫秒），用尽算「写不进去」；默认 [300, 1000, 3000] */
  retryDelays?: number[];
  /** 写不进去之后隔多久再试一次（毫秒），默认 15000 */
  stalledRetryMs?: number;
}

export interface CreateConversationOpts {
  name?: string;
  backend?: ConversationBackend;
  tabId?: string;
  /** Nomi 对话的项目（见 ChatSession.projectId）；null = 不放进项目，不给 = 沿用当前 Nomi 对话的 */
  projectId?: string | null;
  /** 创建后是否设为当前会话，默认 true */
  activate?: boolean;
}

export interface ForkConversationOpts {
  /** 目标后端；默认与源相同 */
  backend?: ConversationBackend;
  tabId?: string;
  name?: string;
  /** 项目；默认沿用源会话的（只对 Nomi 对话有意义） */
  projectId?: string;
  /** 覆盖要复制的消息；默认复制源会话全部消息（源会话须已加载：先 await loadMessages） */
  messages?: ChatMessage[];
}

/** 会话列表被外部改动（分叉、别的窗口写入等）后在 window 上广播，侧栏据此立即刷新 */
export const CONVERSATIONS_CHANGED_EVENT = 'nomi:conversations-changed';

/** 别处（如 Agent 看板）请求打开某个会话；侧栏监听，走与点会话行相同的切换 */
export const OPEN_CONVERSATION_EVENT = 'nomi:open-conversation';
export const requestOpenConversation = (id: string) =>
  window.dispatchEvent(new CustomEvent<string>(OPEN_CONVERSATION_EVENT, { detail: id }));

export type ConversationsChangedDetail = {
  /** 删除路径带上被删项，App 可直接 drop 私有草稿（不依赖 prev 快照） */
  removed?: Array<{ id: string; tabId?: string }>;
};

export function notifyConversationsChanged(detail?: ConversationsChangedDetail): void {
  if (typeof window === 'undefined') return;
  window.dispatchEvent(new CustomEvent(CONVERSATIONS_CHANGED_EVENT, { detail }));
}

/**
 * 对话记录写不进内核（重试用尽 / 被拒收）：在 window 上广播，App 提示一次（不打断）。
 * 恢复后再出问题会再广播一次。
 */
export const CONVERSATION_WRITE_FAILED_EVENT = 'nomi:conversation-write-failed';

/** 会话还叫默认名时，存第一条用户消息顺手起的名字（智能标题关掉时就用它） */
export function firstMessageChatName(content: string): string {
  return splitFileAttachments(content).text.replace(/\s+/g, ' ').trim().slice(0, 30);
}

/** 第一条用户消息去掉附件后的前 PREVIEW_LEN 字（没有用户消息为空串） */
export function previewOf(messages: readonly ChatMessage[]): string {
  const text = messages.find((m) => m.role === 'user')?.content ?? '';
  return splitFileAttachments(text).text.slice(0, PREVIEW_LEN);
}

/** 一条消息的 JSON 长度（缓存字符预算的估算；只序列化这一条，不是整段历史） */
export function approxJsonLength(message: ChatMessage): number {
  try {
    return JSON.stringify(message).length;
  } catch {
    return 2;
  }
}

export function approxChars(messages: readonly ChatMessage[]): number {
  let n = 2;
  for (const m of messages) n += approxJsonLength(m) + 1;
  return n;
}
