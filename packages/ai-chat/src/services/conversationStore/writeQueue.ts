import { createLogger } from '@nomi-ai/ui';

import type { ChatMessage } from '../../types/chat';
import {
  isConversationNotFound,
  isManagedWriteError,
  isPermanentWriteError,
  type ConversationKernel,
  type ConversationMeta,
} from '../conversationKernel';

import { CONVERSATION_WRITE_FAILED_EVENT, previewOf } from './types';

const log = createLogger('conversationStore');

/** 排队的内核写入；append / pointers 与紧挨着的同类合并 */
export type WriteOp =
  | {
      kind: 'append';
      id: string;
      messages: ChatMessage[];
      meta?: ConversationMeta;
      preview?: string;
      max?: number;
    }
  | {
      kind: 'replace';
      id: string;
      messages: ChatMessage[];
      meta?: ConversationMeta;
      preview?: string;
    }
  | { kind: 'pointers'; current?: string | null; lastNomi?: string | null }
  | { kind: 'call'; name: string; id?: string; run: (k: ConversationKernel) => Promise<unknown> };

const opId = (op: WriteOp): string | undefined => (op.kind === 'pointers' ? undefined : op.id);
const opName = (op: WriteOp): string => (op.kind === 'call' ? op.name : op.kind);
const sleep = (ms: number) => new Promise<void>((r) => setTimeout(r, ms));

export interface WriteQueueHost {
  getMeta(id: string): ConversationMeta | undefined;
  getCachedMessages(id: string): ChatMessage[] | undefined;
  getPreview(id: string): string | undefined;
  onManagedWriteError(id: string): void;
  onDrainComplete(): void;
  onRefreshNeeded(ids: string[]): void;
}

/**
 * 串行内核写队列：合并紧邻的 append / pointers、退避重试、断线 resync 整份重写与 stall 恢复。
 */
export class ConversationWriteQueue {
  private readonly kernel: ConversationKernel | undefined;
  private readonly retryDelays: number[];
  private readonly stalledRetryMs: number;
  private readonly host: WriteQueueHost;
  /** 写队列（还没开始的）；drain 一次跑一个 */
  private readonly ops: WriteOp[] = [];
  /** 正在写的那一条（已从队列取出） */
  private inflight: WriteOp | undefined;
  /** 整份重写已拍进快照的排队操作：不再往里合并新的追加，重写成功后只删这些 */
  private readonly sealed = new WeakSet<WriteOp>();
  private draining: Promise<void> | undefined;
  /** 写不进去（队首那条重试用尽）：等 retryTimer 或下一次写入再试 */
  private stalled = false;
  private retryTimer: ReturnType<typeof setTimeout> | undefined;
  /** 这一轮故障已经提示过用户 */
  private failureNotified = false;
  /** 写不进去期间别的窗口写了：恢复后再重新取索引（不能拿内核的旧索引盖掉还没写进去的） */
  private pendingRefresh: string[] | undefined;
  private disposed = false;

  constructor(opts: {
    kernel?: ConversationKernel;
    retryDelays?: number[];
    stalledRetryMs?: number;
    host: WriteQueueHost;
  }) {
    this.kernel = opts.kernel;
    this.retryDelays = opts.retryDelays ?? [300, 1000, 3000];
    this.stalledRetryMs = opts.stalledRetryMs ?? 15_000;
    this.host = opts.host;
  }

  dispose(): void {
    this.disposed = true;
    if (this.retryTimer) clearTimeout(this.retryTimer);
    this.retryTimer = undefined;
  }

  /**
   * 等排着的内核写入都写完（关窗 / 释放前调用）。写不进去（重试用尽）时不一直等：这一轮试完就返回，
   * 没写进去的留在队列里（`hasPendingWrites()`）
   */
  async flush(): Promise<void> {
    while (this.draining) await this.draining;
  }

  /** 还有没写进内核的（排着的、正在写的、写不进去等着重试的） */
  hasPendingWrites(): boolean {
    return !!this.inflight || this.ops.length > 0;
  }

  pendingFor(id: string): boolean {
    if (this.inflight && opId(this.inflight) === id) return true;
    return this.ops.some((op) => opId(op) === id);
  }

  /** 把尚未落盘的 replace / append 叠到从内核读出的历史消息上 */
  overlayPending(id: string, loaded: ChatMessage[]): ChatMessage[] {
    let out = loaded;
    for (const op of this.inflight ? [this.inflight, ...this.ops] : this.ops) {
      if (opId(op) !== id) continue;
      if (op.kind === 'replace') out = [...op.messages];
      else if (op.kind === 'append') out = [...out, ...op.messages];
    }
    return out;
  }

  queueRefresh(ids: string[]): void {
    this.pendingRefresh = [...(this.pendingRefresh ?? []), ...ids];
  }

  enqueue(op: WriteOp): void {
    if (!this.kernel) return;
    const last = this.ops[this.ops.length - 1];
    if (
      op.kind === 'append' &&
      last?.kind === 'append' &&
      last.id === op.id &&
      !this.sealed.has(last)
    ) {
      last.messages.push(...op.messages);
      if (op.meta) last.meta = op.meta;
      if (op.preview !== undefined) last.preview = op.preview;
      last.max = op.max;
    } else if (op.kind === 'pointers' && last?.kind === 'pointers') {
      if (op.current !== undefined) last.current = op.current;
      if (op.lastNomi !== undefined) last.lastNomi = op.lastNomi;
    } else {
      this.ops.push(op);
    }
    if (!this.draining) this.draining = this.drain();
  }

  private async drain(): Promise<void> {
    const kernel = this.kernel!;
    if (this.retryTimer) clearTimeout(this.retryTimer);
    this.retryTimer = undefined;
    try {
      while (this.ops.length) {
        const op = this.ops.shift()!;
        this.inflight = op;
        const ok = await this.write(kernel, op);
        this.inflight = undefined;
        if (!ok) {
          // 写不进去：留在队首（不丢），过一会儿再试；提示用户一次
          this.ops.unshift(op);
          this.stall();
          return;
        }
      }
      if (this.stalled) {
        this.stalled = false;
        this.failureNotified = false;
        log.info('conversation writes recovered');
      }
      // 写完了：之前因为有排着的写入没淘汰的，现在按预算淘汰
      this.host.onDrainComplete();
    } finally {
      this.inflight = undefined;
      this.draining = undefined;
    }
    const refresh = this.pendingRefresh;
    if (refresh && !this.disposed) {
      this.pendingRefresh = undefined;
      this.host.onRefreshNeeded(refresh);
    }
  }

  /** 写一条（含重试）；false = 重试用尽、还没写进去 */
  private async write(kernel: ConversationKernel, op: WriteOp): Promise<boolean> {
    const id = opId(op);
    // 整份重写这个会话（会话不在 / 重试追加）
    let resync = false;
    for (let attempt = 0; ; attempt++) {
      try {
        if (resync && id) await this.resync(kernel, op, id);
        else await this.send(kernel, op);
        return true;
      } catch (e) {
        const name = opName(op);
        const error = e instanceof Error ? e.message : String(e);
        // 写的时候会话已被删（流式回复晚到）：不是故障
        if (id && !this.host.getMeta(id) && name !== 'delete') {
          log.debug('conversation write skipped', { name, id });
          return true;
        }
        if (id && !resync && isConversationNotFound(e)) {
          // 内核里没有（新建没写成 / 索引重建过）：按内存里的重新建一份
          log.warn('conversation missing in the kernel, re-creating it', { name, id });
          resync = true;
          attempt--;
          continue;
        }
        if (id && isManagedWriteError(e)) {
          this.host.onManagedWriteError(id);
          this.queueRefresh([id]);
        }
        if (isPermanentWriteError(e)) {
          if (id && name === 'delete') this.queueRefresh([id]);
          // 重试也没用（被拒收）：不再重试，记下并提示
          log.error('conversation write rejected', { name, id, error });
          this.notifyWriteFailure();
          return true;
        }
        if (attempt >= this.retryDelays.length) {
          log.warn('conversation write failed, will retry', { name, id, error });
          return false;
        }
        // 追加可能已经落盘、只是回复没收到：有整份的就整份写，不会追加成两份
        if (
          id &&
          (op.kind === 'append' || op.kind === 'replace') &&
          this.host.getCachedMessages(id)
        )
          resync = true;
        await sleep(this.retryDelays[attempt]!);
        if (this.disposed) return false;
      }
    }
  }

  private async send(kernel: ConversationKernel, op: WriteOp): Promise<void> {
    if (op.kind === 'append') {
      const { kind: _k, ...input } = op;
      await kernel.append(input);
    } else if (op.kind === 'replace') {
      const { kind: _k, ...input } = op;
      await kernel.replace(input);
    } else if (op.kind === 'pointers') {
      const { kind: _k, ...input } = op;
      await kernel.setPointers(input);
    } else {
      await op.run(kernel);
    }
  }

  /**
   * 按内存里的元信息 + 消息整份写（put 会话不在就新建）。缓存里有整份消息时，拍快照那一刻队列里这个会话
   * 排着的追加 / 替换都已包含在内，写成后去掉——只去掉这些（按对象认），put 等待期间新排进来的照常写；
   * 它们被封住，新的追加不会合并进去跟着被去掉。没缓存时只能写这一条带的消息（内核里本来就没有更早的）。
   */
  private async resync(kernel: ConversationKernel, op: WriteOp, id: string): Promise<void> {
    if (op.kind === 'call') return void (await op.run(kernel));
    const meta = this.host.getMeta(id);
    if (!meta) return;
    const cached = this.host.getCachedMessages(id);
    const fallback = op.kind === 'append' || op.kind === 'replace' ? op.messages : undefined;
    const messages = cached ? [...cached] : fallback;
    const preview = this.host.getPreview(id) ?? (messages ? previewOf(messages) : undefined);
    const covered = cached
      ? this.ops.filter((o) => (o.kind === 'append' || o.kind === 'replace') && o.id === id)
      : [];
    for (const o of covered) this.sealed.add(o);
    try {
      await kernel.put({
        meta,
        ...(messages ? { messages } : {}),
        ...(preview !== undefined ? { preview } : {}),
      });
    } catch (e) {
      for (const o of covered) this.sealed.delete(o);
      throw e;
    }
    if (!messages) await this.send(kernel, op);
    for (const o of covered) {
      const i = this.ops.indexOf(o);
      if (i >= 0) this.ops.splice(i, 1);
    }
  }

  private stall(): void {
    this.stalled = true;
    if (this.disposed) return;
    this.notifyWriteFailure();
    if (this.retryTimer) return;
    this.retryTimer = setTimeout(() => {
      this.retryTimer = undefined;
      if (!this.draining && this.ops.length && !this.disposed) this.draining = this.drain();
    }, this.stalledRetryMs);
  }

  private notifyWriteFailure(): void {
    if (this.failureNotified) return;
    this.failureNotified = true;
    if (typeof window !== 'undefined')
      window.dispatchEvent(new CustomEvent(CONVERSATION_WRITE_FAILED_EVENT));
  }
}
