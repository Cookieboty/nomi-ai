/**
 * ConversationStore —— 对话窗口的会话存储（视图侧），作为 Go 内核 `conversations.*` 的同步门面。
 * 索引内存读写；消息按会话缓存（LRU + 字符预算）；内核写入经串行队列合并、重试与断线 resync。
 */

import { t } from '@nomi-ai/ui';

import type { ChatMessage, ConversationBackend } from '../types/chat';

import type {
  ConversationKernel,
  ConversationMeta,
  ConversationSnapshot,
} from './conversationKernel';
import {
  applyMetaPatch,
  buildNewMeta,
  buildPointerOp,
  computeNextPreview,
  findEmptyNomiMeta,
  isNomiMeta,
  normalizeSnapshot,
  pickLatest,
  planDelete,
  planFork,
  planTabUpsert,
  touchConversationMeta,
} from './conversationStore/helpers';
import { ConversationMessageCache } from './conversationStore/messageCache';
import { ConversationMessageSync, resolveFirstUserPreview } from './conversationStore/messageSync';
import {
  CONVERSATION_WRITE_FAILED_EVENT,
  CONVERSATIONS_CHANGED_EVENT,
  createMemoryStorage,
  firstMessageChatName,
  notifyConversationsChanged,
  OPEN_CONVERSATION_EVENT,
  PREVIEW_LEN,
  previewOf,
  requestOpenConversation,
  type ConversationsChangedDetail,
  type ConversationStoreOptions,
  type CreateConversationOpts,
  type ForkConversationOpts,
  type KeyValueStorage,
} from './conversationStore/types';
import { ConversationWriteQueue } from './conversationStore/writeQueue';
import { clearNomiAutoTitle } from './sessionTitle';

export type { ConversationMeta } from './conversationKernel';
export {
  CONVERSATION_WRITE_FAILED_EVENT,
  CONVERSATIONS_CHANGED_EVENT,
  createMemoryStorage,
  firstMessageChatName,
  notifyConversationsChanged,
  OPEN_CONVERSATION_EVENT,
  previewOf,
  requestOpenConversation,
  type ConversationsChangedDetail,
  type ConversationStoreOptions,
  type CreateConversationOpts,
  type ForkConversationOpts,
  type KeyValueStorage,
};

export class ConversationStore {
  private readonly kernel: ConversationKernel | undefined;
  private readonly now: () => number;
  private readonly newId: () => string;
  private readonly cache: ConversationMessageCache;
  private readonly queue: ConversationWriteQueue;
  private readonly sync: ConversationMessageSync;
  maxMessages: number;
  private index: ConversationMeta[];
  private current: string | undefined;
  private lastNomi: string | undefined;
  private previews: Record<string, string>;
  /** 没加载的会话的消息条数（内核给的，追加时跟着加） */
  private readonly counts = new Map<string, number>();
  private readonly offKernel: () => void;
  private disposed = false;
  private managed = new Set<string>();

  isManaged(id: string): boolean {
    return this.managed.has(id);
  }

  async refreshManaged(id: string): Promise<void> {
    await this.sync.refreshFromKernel([id]);
  }

  private assertViewWritable(id: string): void {
    if (this.isManaged(id)) throw new Error(t('ui.chat-settings.managed-view-write'));
  }

  /** 新 Nomi 对话没指定项目时用哪个：当前 Nomi 对话的项目（接着在同一个项目里聊） */
  defaultNomiProject = (): string | undefined => {
    const cur = this.current ? this.get(this.current) : undefined;
    return cur?.backend === 'nomi' && !cur.tabId ? cur.projectId : undefined;
  };

  constructor(opts: ConversationStoreOptions = {}) {
    this.kernel = opts.kernel;
    this.maxMessages = opts.maxMessages ?? 1000;
    this.now = opts.now ?? Date.now;
    this.newId =
      opts.newId ??
      (() => `c_${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 8)}`);
    this.queue = new ConversationWriteQueue({
      kernel: this.kernel,
      retryDelays: opts.retryDelays,
      stalledRetryMs: opts.stalledRetryMs,
      host: {
        getMeta: (id) => this.get(id),
        getCachedMessages: (id) => this.cache.peek(id),
        getPreview: (id) => this.previews[id],
        onManagedWriteError: (id) => {
          this.managed.add(id);
          this.cache.forget(id);
        },
        onDrainComplete: () => this.cache.evict(),
        onRefreshNeeded: (ids) => void this.sync.refreshFromKernel(ids),
      },
    });
    this.cache = new ConversationMessageCache({
      maxCachedConversations: opts.maxCachedConversations,
      maxCachedChars: opts.maxCachedChars,
      host: {
        enabled: !!this.kernel,
        currentId: () => this.currentId(),
        isPending: (id) => this.queue.pendingFor(id),
        onEvict: (id, messages) => void this.counts.set(id, messages.length),
      },
    });
    this.sync = new ConversationMessageSync({
      kernel: this.kernel,
      cache: this.cache,
      queue: this.queue,
      getMaxMessages: () => this.maxMessages,
      getMeta: (id) => this.get(id),
      getMessages: (id) => this.getMessages(id),
      getCount: (id) => this.counts.get(id) ?? 0,
      setCount: (id, count) => void this.counts.set(id, count),
      hasPreview: (id) => Boolean(this.previews[id]),
      updatePreview: (id, messages) => computeNextPreview(this.previews, id, messages),
      touchMeta: (id, message) => {
        const { index, updated } = touchConversationMeta(this.index, id, this.now(), message);
        this.index = index;
        return updated;
      },
      assertWritable: (id) => this.assertViewWritable(id),
      isDisposed: () => this.disposed,
      applySnapshot: (s) => this.applySnapshot(s),
    });
    this.index = [];
    this.previews = {};
    this.applySnapshot(opts.snapshot);
    this.offKernel =
      this.kernel?.onChanged?.((e) => {
        if (e.source && e.source === this.kernel?.source) return;
        void this.sync.refreshFromKernel(e.ids);
      }) ?? (() => undefined);
  }

  private applySnapshot(s: ConversationSnapshot | undefined): void {
    const next = normalizeSnapshot(s);
    this.managed = next.managed;
    this.index = next.index;
    this.previews = next.previews;
    this.counts.clear();
    for (const [id, n] of next.counts) this.counts.set(id, n);
    this.current = next.current;
    this.lastNomi = next.lastNomi;
  }

  list(): ConversationMeta[] {
    return [...this.index];
  }

  /** 停止接收内核的变更通知（调用方先 await flush()） */
  dispose(): void {
    this.disposed = true;
    this.offKernel();
    this.queue.dispose();
  }

  /**
   * 等排着的内核写入都写完（关窗 / 释放前调用）。写不进去（重试用尽）时不一直等：这一轮试完就返回，
   * 没写进去的留在队列里（`hasPendingWrites()`）
   */
  async flush(): Promise<void> {
    await this.queue.flush();
  }

  /** 还有没写进内核的（排着的、正在写的、写不进去等着重试的） */
  hasPendingWrites(): boolean {
    return this.queue.hasPendingWrites();
  }

  /** Drop the in-memory message caches (the index stays). */
  invalidate(): void {
    this.cache.clear();
  }

  listByBackend(backend: ConversationBackend): ConversationMeta[] {
    return this.index.filter((c) => c.backend === backend);
  }

  /** 当前会话 id；不存在时返回 undefined（不隐式创建） */
  currentId(): string | undefined {
    const id = this.current;
    if (id && this.index.some((c) => c.id === id)) return id;
    return undefined;
  }

  /** 取当前会话 id，没有则新建一个 Nomi 会话 */
  ensureCurrent(): string {
    return this.currentId() ?? this.create().id;
  }

  /** 是 Nomi 自己的会话（不是 CLI 标签的镜像项）：只有这类会话能承载 Nomi 的对话轮次 */
  isNomi(id: string | undefined): boolean {
    return isNomiMeta(id ? this.get(id) : undefined);
  }

  /**
   * 最近使用的 Nomi 会话：优先记录的「最后一个 Nomi 当前会话」；
   * 记录失效（被删）时退回最近更新的 Nomi 会话；一个都没有则 undefined。
   */
  lastNomiId(): string | undefined {
    const rec = this.lastNomi;
    if (rec && this.isNomi(rec) && !this.get(rec)?.archivedAt) return rec;
    return pickLatest(this.index.filter((c) => isNomiMeta(c) && !c.archivedAt))?.id;
  }

  /**
   * Nomi 轮次专用：保证返回的是 Nomi 会话。当前导航若停在 CLI 镜像 / 为空，
   * 先恢复最近的 Nomi 会话，没有才新建；绝不返回 CLI 镜像 id。
   */
  ensureCurrentNomi(): string {
    const cur = this.currentId();
    if (cur && this.isNomi(cur)) return cur;
    const last = this.lastNomiId();
    if (last) {
      this.switchTo(last);
      return last;
    }
    return this.create().id;
  }

  /**
   * Nomi 轮次写入目标，但**不改变导航**（#19）：当前停在 CLI 镜像（用户正看着 CLI 标签）时，
   * 写进最近的 Nomi 会话，没有就静默新建一个（不激活），侧栏高亮不会跳走。
   * 导航为空（没有任何可打扰的界面）时与 ensureCurrentNomi 相同。
   */
  nomiTarget(): string {
    const cur = this.currentId();
    if (cur && this.isNomi(cur)) return cur;
    if (!cur) return this.ensureCurrentNomi();
    return this.lastNomiId() ?? this.create({ activate: false }).id;
  }

  get(id: string): ConversationMeta | undefined {
    return this.index.find((c) => c.id === id);
  }

  findByTabId(tabId: string): ConversationMeta | undefined {
    return this.index.find((c) => c.tabId === tabId);
  }

  findByCliSessionId(
    backend: ConversationBackend,
    cliSessionId: string,
  ): ConversationMeta | undefined {
    return this.index.find((c) => c.backend === backend && c.cliSessionId === cliSessionId);
  }

  create(nameOrOpts?: string | CreateConversationOpts): ConversationMeta {
    const opts: CreateConversationOpts =
      typeof nameOrOpts === 'string' || nameOrOpts === undefined
        ? { name: nameOrOpts }
        : nameOrOpts;
    const meta = buildNewMeta(opts, this.newId(), this.now(), this.defaultNomiProject);
    this.index = [...this.index, meta];
    this.counts.set(meta.id, 0);
    this.previews[meta.id] = '';
    this.queue.enqueue({
      kind: 'call',
      name: 'put',
      id: meta.id,
      run: (k) => k.put({ meta, messages: [], preview: '' }),
    });
    // 先记下当前会话，再放入缓存，这样淘汰时不会把刚建的会话丢掉
    if (opts.activate !== false) {
      this.setPointers(meta.id, isNomiMeta(meta) ? meta.id : undefined);
    }
    this.cache.remember(meta.id, [], 2);
    return meta;
  }

  /** 改当前会话（同步）；要读它的消息先 await loadMessages（或用 open） */
  switchTo(id: string): void {
    const meta = this.get(id);
    if (!meta) throw new Error(`unknown conversation: ${id}`);
    this.setPointers(
      this.current !== id ? id : undefined,
      isNomiMeta(meta) && this.lastNomi !== id ? id : undefined,
    );
  }

  /** 切到这个会话并加载它的消息 */
  async open(id: string): Promise<ChatMessage[]> {
    this.switchTo(id);
    return this.loadMessages(id);
  }

  /** 只改变了的指针才写 */
  private setPointers(current: string | null | undefined, lastNomi: string | undefined): void {
    const res = buildPointerOp(
      { current: this.current, lastNomi: this.lastNomi },
      current,
      lastNomi,
    );
    this.current = res.nextCurrent;
    this.lastNomi = res.nextLastNomi;
    if (res.op) this.queue.enqueue(res.op);
  }

  /** 消息已在内存里（getMessages 拿到的就是全部） */
  isLoaded(id: string): boolean {
    return !this.kernel || this.cache.has(id);
  }

  /** 这个会话有没有消息（没加载时看内核给的条数） */
  hasMessages(id: string): boolean {
    const cached = this.cache.peek(id);
    if (cached) return cached.length > 0;
    return (this.counts.get(id) ?? 0) > 0;
  }

  /** 同步读消息：已加载的会话返回全部；没加载的返回 []（打开会话的地方要先 await loadMessages）。 */
  getMessages(id: string | undefined = this.currentId()): ChatMessage[] {
    if (!id) return [];
    const cached = this.cache.peek(id);
    if (cached) return this.cache.touch(id, cached);
    if (!this.kernel) {
      if (!this.get(id)) return [];
      this.cache.remember(id, [], 2);
      return this.cache.peek(id)!;
    }
    return [];
  }

  /** 加载一个会话的消息（已缓存的直接返回；同一会话并发加载只发一次） */
  loadMessages(id: string | undefined = this.currentId()): Promise<ChatMessage[]> {
    return this.sync.load(id);
  }

  /** 侧栏搜索用：第一条用户消息的前若干字（内核随索引给的预览；没有时从已加载的消息算）。 */
  firstUserPreview(id: string, maxLen = PREVIEW_LEN): string {
    return resolveFirstUserPreview(
      id,
      maxLen,
      this.previews,
      this.cache.peek(id),
      this.get(id),
      (meta, preview) =>
        this.queue.enqueue({ kind: 'call', name: 'put', id, run: (k) => k.put({ meta, preview }) }),
    );
  }

  setMessages(id: string, messages: ChatMessage[]): void {
    this.assertViewWritable(id);
    if (!this.get(id)) return;
    this.sync.writeReplace(id, messages, true);
  }

  append(message: ChatMessage, id: string | undefined = this.currentId()): void {
    if (!id || !this.get(id)) return;
    this.sync.writeAppend(message, id, false);
  }

  /**
   * 按 id 写入：已有同 id（且同角色）的消息就去掉旧的、把新的放到末尾；
   * 没有就和 append 一样追加。会话没加载时先读一次再判断，不会追加出两份。
   */
  async upsert(message: ChatMessage, id: string | undefined = this.currentId()): Promise<void> {
    if (!id || !this.get(id)) return;
    await this.sync.upsert(message, id);
  }

  /**
   * 按 id 写入、排到 `afterId` 那条后面（用户在一轮中途插入的消息）：没有同 id 就插在那里，有就覆盖并挪过去；
   * `afterId` 不在了就追加到末尾。会话没加载时先读一次再判断。只管位置，不改标题 / 更新时间。
   */
  async upsertAfter(
    message: ChatMessage,
    id: string | undefined = this.currentId(),
    afterId?: string,
  ): Promise<void> {
    if (!id || !this.get(id)) return;
    await this.sync.upsertAfter(message, id, afterId);
  }

  /** 按 id 删掉一条（不存在什么都不做） */
  async removeMessage(messageId: string, id: string | undefined = this.currentId()): Promise<void> {
    if (!id || !this.get(id)) return;
    await this.sync.removeMessage(messageId, id);
  }

  /** 清空会话消息（会话本身保留） */
  clear(id: string | undefined = this.currentId()): void {
    if (!id) return;
    this.setMessages(id, []);
  }

  updateMeta(
    id: string,
    patch: Partial<Omit<ConversationMeta, 'id' | 'createdAt'>>,
  ): ConversationMeta {
    this.assertViewWritable(id);
    const { index, updated } = applyMetaPatch(this.index, id, patch, this.now);
    this.index = index;
    if (!updated) throw new Error(`unknown conversation: ${id}`);
    this.queue.enqueue({ kind: 'call', name: 'put', id, run: (k) => k.put({ meta: updated }) });
    return updated;
  }

  /** 同步 CLI 标签到侧栏元信息：已有则更新标题 / 时间 / 后端 / 原生会话 id；没有则新建。返回会话元信息。 */
  upsertFromTab(tab: {
    id: string;
    title: string;
    backend: ConversationBackend;
    createdAt: number;
    updatedAt: number;
    cliSessionId?: string;
  }): ConversationMeta {
    const plan = planTabUpsert(this.index, tab, this.newId, this.now);
    if (plan.kind === 'update') return this.updateMeta(plan.id, plan.patch);
    this.index = [...this.index, plan.meta];
    this.counts.set(plan.meta.id, 0);
    this.queue.enqueue({
      kind: 'call',
      name: 'put',
      id: plan.meta.id,
      run: (k) => k.put({ meta: plan.meta, messages: [] }),
    });
    return plan.meta;
  }

  /** 删除与某 CLI 标签绑定的侧栏项（不关标签本身） */
  removeByTabId(tabId: string): void {
    const hit = this.findByTabId(tabId);
    if (hit) this.delete(hit.id);
  }

  /**
   * 分叉：复制源会话消息到新会话（可换后端 / 绑定新 tabId）。不销毁源。
   * 没传 messages 时源会话须已加载（先 await loadMessages），否则抛错。
   */
  fork(sourceId: string, opts: ForkConversationOpts = {}): ConversationMeta {
    const { createOpts, msgs } = planFork(
      this.get(sourceId),
      sourceId,
      this.isLoaded(sourceId),
      () => this.getMessages(sourceId),
      opts,
    );
    const meta = this.create(createOpts);
    if (msgs.length) {
      this.setMessages(
        meta.id,
        msgs.map((m, i) => ({ ...m, id: `${meta.id}_${i}_${m.id}` })),
      );
    }
    return this.get(meta.id)!;
  }

  /** 归档 / 取消归档 Nomi 对话：不改更新时间；归档的是当前会话时，像删除一样切到同端最近的会话 */
  setArchived(id: string, archived: boolean): void {
    const meta = this.get(id);
    if (!meta || Boolean(meta.archivedAt) === archived) return;
    this.updateMeta(id, {
      archivedAt: archived ? this.now() : undefined,
      updatedAt: meta.updatedAt,
    });
    if (archived) {
      this.advanceFromArchived(id);
      return;
    }
    notifyConversationsChanged();
  }

  /** 托管会话在内核已归档时，将当前会话指针推进到同端最近未归档会话（无剩余时置空） */
  advanceFromArchived(id: string): void {
    const meta = this.get(id);
    if (!meta || !meta.archivedAt || this.current !== id) return;
    const next = pickLatest(
      this.index.filter((c) => c.backend === meta.backend && c.id !== id && !c.archivedAt),
    );
    this.activateNext(next);
    notifyConversationsChanged();
  }

  /**
   * 同一项目里还没有消息的 Nomi 对话（新建时复用它，不再堆一个空对话）。
   * exclude：不能复用的会话（正在回复的那一轮落盘前它们也是零消息）
   */
  findEmptyNomi(
    projectId: string | undefined,
    exclude?: string | readonly string[],
  ): ConversationMeta | undefined {
    return findEmptyNomiMeta(this.index, projectId, exclude, (id) => this.hasMessages(id));
  }

  /** 置顶 / 取消置顶：不改更新时间（置顶不算一次活动） */
  setPinned(id: string, pinned: boolean): void {
    const meta = this.get(id);
    if (!meta || Boolean(meta.pinnedAt) === pinned) return;
    this.updateMeta(id, { pinnedAt: pinned ? this.now() : undefined, updatedAt: meta.updatedAt });
    notifyConversationsChanged();
  }

  delete(id: string): void {
    clearNomiAutoTitle(id);
    const { remaining, removed, shouldMoveCurrent, nextActive } = planDelete(
      this.index,
      id,
      this.current,
    );
    this.index = remaining;
    this.cache.forget(id);
    this.counts.delete(id);
    delete this.previews[id];
    this.sync.bump(id);
    if (removed) this.queue.enqueue({ kind: 'call', name: 'delete', id, run: (k) => k.remove(id) });
    if (shouldMoveCurrent) this.activateNext(nextActive);
    // 侧栏刷新 + App 丢掉该会话私有 composer 草稿（nomi:/tab:）
    if (removed) {
      notifyConversationsChanged({
        removed: [{ id: removed.id, ...(removed.tabId ? { tabId: removed.tabId } : {}) }],
      });
    }
  }

  private activateNext(next: ConversationMeta | undefined): void {
    if (next) this.setPointers(next.id, isNomiMeta(next) ? next.id : undefined);
    else this.setPointers(null, undefined);
  }
}
