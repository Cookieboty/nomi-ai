import type { ChatMessage } from '../../types/chat';

export interface MessageCacheHost {
  readonly enabled: boolean;
  currentId(): string | undefined;
  isPending(id: string): boolean;
  onEvict(id: string, messages: ChatMessage[]): void;
}

/**
 * 会话消息的内存缓存（LRU：Map 的顺序 = 最近使用在后），按会话份数与 JSON 字符预算淘汰。
 * 没有内核（测试 / 浏览器预览）时不淘汰，当前会话及有排着写入的会话不淘汰。
 */
export class ConversationMessageCache {
  private readonly messagesCache = new Map<string, ChatMessage[]>();
  /** JSON length of each cached conversation (for the char budget) */
  private readonly cacheChars = new Map<string, number>();
  private cachedChars = 0;
  private readonly maxCachedConversations: number;
  private readonly maxCachedChars: number;
  private readonly host: MessageCacheHost;

  constructor(opts: {
    maxCachedConversations?: number;
    maxCachedChars?: number;
    host: MessageCacheHost;
  }) {
    this.maxCachedConversations = Math.max(1, opts.maxCachedConversations ?? 12);
    this.maxCachedChars = Math.max(0, opts.maxCachedChars ?? 8_000_000);
    this.host = opts.host;
  }

  has(id: string): boolean {
    return this.messagesCache.has(id);
  }

  /** 只读取缓存而不调整 LRU 顺序 */
  peek(id: string): ChatMessage[] | undefined {
    return this.messagesCache.get(id);
  }

  charsOf(id: string): number | undefined {
    return this.cacheChars.get(id);
  }

  keys(): IterableIterator<string> {
    return this.messagesCache.keys();
  }

  /** 把一份消息放到缓存末尾（最近使用），不触发淘汰 */
  touch(id: string, messages: ChatMessage[]): ChatMessage[] {
    this.messagesCache.delete(id);
    this.messagesCache.set(id, messages);
    return messages;
  }

  forget(id: string): void {
    this.messagesCache.delete(id);
    this.cachedChars -= this.cacheChars.get(id) ?? 0;
    this.cacheChars.delete(id);
  }

  /** 清空全部缓存（无内核时缓存就是唯一数据源，不清空） */
  clear(): void {
    if (!this.host.enabled) return;
    this.messagesCache.clear();
    this.cacheChars.clear();
    this.cachedChars = 0;
  }

  /**
   * 写入缓存并丢掉最久未用、且不是当前会话的那几份：超出份数上限或字符预算都会淘汰
   * （chars = 这份消息的 JSON 长度）。没有内核时不淘汰（缓存就是数据）。
   */
  remember(id: string, messages: ChatMessage[], chars: number): void {
    this.touch(id, messages);
    this.cachedChars += chars - (this.cacheChars.get(id) ?? 0);
    this.cacheChars.set(id, chars);
    this.evict(id);
  }

  /** 超出份数上限或字符预算时淘汰最久未用的（当前会话、keep、有排着的写入的除外） */
  evict(keep?: string): void {
    if (!this.host.enabled) return;
    const pin = this.host.currentId();
    while (
      this.messagesCache.size > this.maxCachedConversations ||
      (this.cachedChars > this.maxCachedChars && this.messagesCache.size > 1)
    ) {
      let victim: string | undefined;
      for (const key of this.messagesCache.keys()) {
        // 有排着的写入的不淘汰：重新建会话 / 重试时要用整份消息
        if (key !== pin && key !== keep && !this.host.isPending(key)) {
          victim = key;
          break;
        }
      }
      if (!victim) break;
      this.host.onEvict(victim, this.messagesCache.get(victim)!);
      this.forget(victim);
    }
  }
}
