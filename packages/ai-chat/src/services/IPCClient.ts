import { ClientAIClient } from '@nomi-ai/ai-sdk-client';
import { t } from '@nomi-ai/ui';
import { createLogger } from '@nomi-ai/ui';

import {
  type ChatMessage,
  type ChatConfig,
  type ChatSession,
  type ConversationBackend,
} from '../types/chat';
import { type IPCClient, type StreamSendOptions } from '../types/ipc';
import { chunkToTrace, chunkToUsage } from '../utils/chunkTrace';

import { api, hasTransport } from './api';
import { createConversationStore } from './conversationBoot';
import { buildProviderMessages, type ProviderMessage } from './history';
import { nomiContextTokensOverride, nomiLongContextOverride } from './longContext';
import {
  rewindManagedConversation as rewindManaged,
  sendManagedConversation as sendManaged,
  type ManagedSendOptions,
} from './managedMainChat';
import { currentNomiThinking } from './thinkingDepth';
import { upstreamErrorText } from './upstreamErrorText';

const log = createLogger('IPC');

const LOCAL_CONFIG_KEY = 'ai-chat:config';

type SdkChatFacade = {
  sendMessage: (opts: SdkChatOptions) => Promise<{ content?: string } & Record<string, unknown>>;
  stream: (opts: SdkChatOptions) => AsyncIterable<SdkChatChunk>;
  /** 工具循环（桌面文件工具 / 桌面角色工具）；旧主进程没有该通道时退回 stream */
  agentStream?: (opts: SdkChatOptions & { role?: string }) => AsyncIterable<SdkChatChunk>;
  abort: (reqId: string) => void;
  steer?: (reqId: string, text: string) => Promise<boolean>;
};

interface SdkChatOptions {
  reqId?: string;
  provider?: string;
  model?: string;
  messages: ProviderMessage[];
  /** 透传至 ChatRequest.extra（如 conversationId，#116） */
  extra?: Record<string, unknown>;
  /** 按角色路由（chat / agent-tools / summary） */
  role?: string;
}

type SdkChatChunk =
  | { type: 'delta'; content: string }
  | { type: 'done'; finishReason?: string }
  | { type: 'error'; error: string }
  | { type: string; [k: string]: unknown };

type SdkUserProfileFacade = {
  get: () => Record<string, unknown> | undefined;
  set: (input: { patch: Record<string, unknown>; source?: string }) => Promise<unknown>;
};

const readStorage = <T>(key: string): T | undefined => {
  try {
    if (typeof window === 'undefined' || !window.localStorage) return undefined;
    const raw = window.localStorage.getItem(key);
    if (!raw) return undefined;
    return JSON.parse(raw) as T;
  } catch {
    return undefined;
  }
};

const writeStorage = (key: string, value: unknown): void => {
  try {
    if (typeof window === 'undefined' || !window.localStorage) return;
    window.localStorage.setItem(key, JSON.stringify(value));
  } catch {
    /* ignore */
  }
};

/**
 * systemPrompt 没有默认值：未自定义时用内核拼装的默认系统提示（契约 `persona.systemPrompt`：当前角色的
 * 身份段 + 与角色无关的对话要求，docs/character-pack/CONTRACT.md）。界面包里不写任何角色人设。
 */
const DEFAULT_CONFIG: ChatConfig = {
  theme: 'light',
  language: 'zh-CN',
  fontSize: 14,
  autoSave: true,
  maxHistoryLength: 1000,
};

/**
 * 旧版本把默认人设存成这个翻译 key（会随 updateConfig 写进本地配置 / 用户画像），词典里已删除。
 * 读到它等同于「没有自定义」，改用当前角色的人设。
 */
const LEGACY_DEFAULT_SYSTEM_PROMPT = 'ui.chat-settings.you-are-nomi-an-ai-companion-who-lives'; // i18n-ignore

const withDefaults = (cfg: Partial<ChatConfig>): ChatConfig => {
  const merged: ChatConfig = { ...DEFAULT_CONFIG, ...cfg };
  if (merged.systemPrompt === LEGACY_DEFAULT_SYSTEM_PROMPT) delete merged.systemPrompt;
  return merged;
};

/** 内核拼装的默认系统提示；取不到（没有内核连接）时返回 undefined，不发系统提示 */
export type SystemPromptGetter = () => Promise<string | undefined>;

const systemPromptFromCore: SystemPromptGetter = async () => {
  try {
    if (!hasTransport()) return undefined;
    return await api.persona.systemPrompt();
  } catch (e) {
    log.warn('default system prompt unavailable', e);
    return undefined;
  }
};

export class SdkIPCClient implements IPCClient {
  private readonly client: ClientAIClient;
  private readonly owned: boolean;
  private readonly store = createConversationStore();
  private readonly defaultSystemPrompt: SystemPromptGetter;

  constructor(client?: ClientAIClient, opts: { defaultSystemPrompt?: SystemPromptGetter } = {}) {
    this.defaultSystemPrompt = opts.defaultSystemPrompt ?? systemPromptFromCore;
    if (client) {
      this.client = client;
      this.owned = false;
    } else {
      this.client = new ClientAIClient();
      this.owned = true;
    }
  }

  async dispose(): Promise<void> {
    // 会话存储：等排着的写入写进内核，再停掉变更通知、释放消息缓存
    await this.store.flush();
    this.store.dispose();
    this.store.invalidate();
    if (this.owned) await this.client.dispose();
  }

  private get chat(): SdkChatFacade {
    return this.client.chat as unknown as SdkChatFacade;
  }

  private get userProfile(): SdkUserProfileFacade {
    return this.client.memory.userProfile as unknown as SdkUserProfileFacade;
  }

  private async buildMessages(
    message: string,
    history: ChatMessage[] = [],
    extra?: string,
    images?: Array<{ mime: string; data: string }>,
    memory?: string,
  ) {
    const { systemPrompt } = await this.getConfig();
    // 没有自定义时每轮现取内核的默认系统提示（换角色包 / 换界面语言即时生效）；用户自填的原样保留（含清空）
    const base = systemPrompt === undefined ? await this.defaultSystemPrompt() : systemPrompt;
    const sys = [base, extra].filter((s) => s && s.trim()).join('\n\n');
    return buildProviderMessages(history, message, sys, images, memory);
  }

  currentConversationId(): string | undefined {
    try {
      return this.store.currentId();
    } catch {
      return undefined;
    }
  }

  /** 上下文压缩：用 summary 角色的模型生成摘要（单次请求，不走工具循环） */
  async summarize(messages: ProviderMessage[]): Promise<string> {
    const resp = await this.chat.sendMessage({ messages, role: 'summary' });
    return typeof resp?.content === 'string' ? resp.content.trim() : '';
  }

  /** 短补全：走 chat 路由（当前已选模型），不进工具循环 */
  async completeChatText(
    messages: Array<{ role: 'system' | 'user' | 'assistant'; content: string }>,
  ): Promise<string> {
    const resp = await this.chat.sendMessage({ messages, role: 'chat' });
    return typeof resp?.content === 'string' ? resp.content.trim() : '';
  }

  async sendMessage(
    message: string,
    history?: ChatMessage[],
    extraSystem?: string,
    memory?: string,
    conversation?: { id: string },
  ): Promise<string> {
    try {
      const id = conversation?.id ?? this.currentConversationId();
      if (id && this.store.isManaged(id)) throw new Error(t('ui.chat-settings.managed-ingress'));
      const resp = await this.chat.sendMessage({
        messages: await this.buildMessages(message, history, extraSystem, undefined, memory),
        ...(id ? { extra: { conversationId: id } } : {}),
      });
      return typeof resp?.content === 'string' ? resp.content : '';
    } catch (error) {
      throw Object.assign(
        new Error(
          t('ui.chat-settings.failed-to-send-message', (error as Error).message ?? String(error)),
        ),
        {
          cause: error,
        },
      );
    }
  }

  async sendStreamMessage(
    message: string,
    onChunk?: (chunk: string) => void,
    history?: ChatMessage[],
    extraSystem?: string,
    images?: Array<{ mime: string; data: string }>,
    streamOpts?: StreamSendOptions,
  ): Promise<void> {
    const reqId = streamOpts?.reqId;
    const signal = streamOpts?.signal;
    try {
      const fixed = streamOpts?.conversation;
      const conversationId = fixed ? fixed.id : this.currentConversationId();
      if (conversationId && this.store.isManaged(conversationId))
        throw new Error(t('ui.chat-settings.managed-ingress'));
      // 固定会话在准备期间被删了：不发送，更不能落到别的会话上
      if (fixed?.id && !this.store.get(fixed.id))
        throw new Error(t('ui.chat-settings.conversation-deleted-message-not-sent'));
      // Nomi 对话的项目：内核按它实时取文件夹（文件工具限在里面，命令与委派的 agent 从主文件夹启动）
      const meta = conversationId ? this.store.get(conversationId) : undefined;
      const projectId = fixed ? fixed.projectId : meta?.projectId;
      // 思考深度按这一轮所属的会话取（准备期间用户可能已切走），模型不支持时不带这个字段
      const reasoningEffort = conversationId
        ? currentNomiThinking(meta?.reasoningEffort)
        : undefined;
      const longContext = conversationId ? nomiLongContextOverride(meta?.longContext) : undefined;
      const contextTokens = conversationId
        ? nomiContextTokensOverride(meta?.longContext)
        : undefined;
      const opts = {
        messages: await this.buildMessages(
          message,
          history,
          extraSystem,
          images,
          streamOpts?.memory,
        ),
        ...(reqId ? { reqId } : {}),
        ...(conversationId
          ? {
              extra: {
                conversationId,
                ...(projectId ? { projectId } : {}),
                ...(fixed?.userMessageId ? { userMessageId: fixed.userMessageId } : {}),
                ...(reasoningEffort ? { reasoningEffort } : {}),
                ...(longContext !== undefined ? { longContext } : {}),
                ...(contextTokens !== undefined ? { contextTokens } : {}),
              },
            }
          : {}),
      };
      if (signal?.aborted) return;
      // 对话走工具循环（role 仍是 chat，按 chat 路由选 provider）
      const iterable =
        typeof this.chat.agentStream === 'function'
          ? this.chat.agentStream({ ...opts, role: 'chat' })
          : this.chat.stream(opts);
      const it = iterable[Symbol.asyncIterator]();
      // 中止：通知主进程中止上游请求，同时让本地循环立即退出（不依赖上游及时收尾）
      let onAbort: (() => void) | undefined;
      const aborted = new Promise<'aborted'>((resolve) => {
        onAbort = () => {
          if (reqId) this.abortStream(reqId);
          resolve('aborted');
        };
        if (signal) signal.addEventListener('abort', onAbort, { once: true });
      });
      let thinking: boolean | undefined;
      const noteThinking = (active: boolean) => {
        if (thinking === active) return;
        thinking = active;
        streamOpts?.onThinking?.(active);
      };
      try {
        for (;;) {
          const r = await Promise.race([it.next(), aborted]);
          if (r === 'aborted' || signal?.aborted) break;
          if (r.done) break;
          const chunk = r.value;
          if (!chunk || typeof chunk !== 'object') continue;
          const c = chunk as SdkChatChunk;
          if (c.type === 'reasoning') noteThinking(c.phase !== 'end');
          else if (
            ['delta', 'tool_call.delta', 'tool_call.result', 'done', 'error'].includes(c.type)
          )
            noteThinking(false);
          if (c.type === 'delta' && typeof (c as { content?: string }).content === 'string') {
            onChunk?.((c as { content: string }).content);
          } else if (c.type === 'steps') {
            const steps = (c as { steps?: unknown }).steps;
            if (typeof steps === 'string' && steps) streamOpts?.onSteps?.(steps);
          } else if (c.type === 'error') {
            throw new Error((c as { error: string }).error);
          } else if (streamOpts?.onTrace || streamOpts?.onUsage) {
            const ev = chunkToTrace(c);
            if (ev) streamOpts.onTrace?.(ev);
            const u = chunkToUsage(c);
            if (u) streamOpts.onUsage?.(u);
          }
        }
      } catch (error) {
        // 主动中止时上游常以 abort 错误收尾：不是失败
        if (!signal?.aborted) throw error;
      } finally {
        noteThinking(false);
        if (onAbort) signal?.removeEventListener('abort', onAbort);
        // 通知迭代器清理（ClientAIClient.return 会再发一次 ai:chat:abort 并退订 chunk）
        void Promise.resolve(it.return?.()).catch(() => undefined);
      }
    } catch (error) {
      const msg = (error as Error).message ?? String(error);
      throw Object.assign(
        new Error(
          upstreamErrorText(msg) ?? t('ui.chat-settings.failed-to-send-streaming-message', msg),
        ),
        {
          cause: error,
        },
      );
    }
  }

  async steerStream(reqId: string, text: string): Promise<boolean> {
    try {
      return (await this.chat.steer?.(reqId, text)) === true;
    } catch (e) {
      log.warn('steer failed', e);
      return false;
    }
  }

  abortStream(reqId: string): void {
    try {
      this.chat.abort(reqId);
    } catch (e) {
      log.warn('abort failed', e);
    }
  }

  async getChatHistory(): Promise<ChatMessage[]> {
    // 没缓存的会话从内核读（不会把没加载的会话当成空的）
    return this.store.loadMessages();
  }

  async clearChatHistory(): Promise<void> {
    this.store.clear();
  }

  async saveMessage(message: ChatMessage): Promise<void> {
    this.store.maxMessages = (await this.getConfig()).maxHistoryLength;
    this.store.append(message, this.store.nomiTarget());
  }

  isManagedConversation(id: string): boolean {
    return this.store.isManaged(id);
  }
  async rewindManagedConversation(id: string, messageId: string): Promise<ChatMessage[]> {
    await this.store.flush();
    try {
      return await rewindManaged(api, id, messageId);
    } finally {
      await this.store.refreshManaged(id);
    }
  }
  async sendManagedConversation(
    id: string,
    text: string,
    onUpdate: (messages: ChatMessage[]) => void,
    signal?: AbortSignal,
    options?: ManagedSendOptions,
  ): Promise<void> {
    await this.store.flush();
    try {
      await sendManaged(api, id, text, onUpdate, signal, options);
    } finally {
      await this.store.refreshManaged(id);
    }
  }
  async saveMessageTo(message: ChatMessage, conversationId: string): Promise<void> {
    this.store.maxMessages = (await this.getConfig()).maxHistoryLength;
    // 会话在流式期间被删除：不要复活它，也不要把消息写进别的会话
    if (!this.store.get(conversationId)) return;
    // CLI 标签的镜像项只存元信息，消息在 harness 里：Nomi 轮次不能写进去（#19）
    if (!this.store.isNomi(conversationId)) {
      log.warn('refusing to save a Nomi message into a non-Nomi conversation', conversationId);
      return;
    }
    // 按 id 写入：一轮开始时先存了用户消息（应用中途重启也不丢），结束时再存不会多出一条
    await this.store.upsert(message, conversationId);
  }

  async saveMessageAfterTo(
    message: ChatMessage,
    conversationId: string,
    afterId: string,
  ): Promise<void> {
    if (!this.nomiTargetExists(conversationId)) return;
    await this.store.upsertAfter(message, conversationId, afterId);
  }

  async removeMessageFrom(messageId: string, conversationId: string): Promise<void> {
    if (!this.nomiTargetExists(conversationId)) return;
    await this.store.removeMessage(messageId, conversationId);
  }

  /** 写进 Nomi 对话的条件（会话还在、不是 CLI 标签的镜像项，见 saveMessageTo） */
  private nomiTargetExists(conversationId: string): boolean {
    if (!this.store.get(conversationId)) return false;
    if (!this.store.isNomi(conversationId)) {
      log.warn('refusing to save a Nomi message into a non-Nomi conversation', conversationId);
      return false;
    }
    return true;
  }

  /**
   * 回写这个会话的待发列表（存进元信息，见 services/pendingSendsStore）。只改指名的那个会话：
   * 元信息按当前索引 + 改动写回（一次只带元信息的 put），别的会话存下的不动。
   */
  async savePendingSendsTo?(
    conversationId: string,
    items: ReadonlyArray<{
      id: string;
      text: string;
      mode: 'steer' | 'queue';
      kb?: true;
      attachmentsMissing?: true;
      imageOnly?: true;
    }>,
  ): Promise<void> {
    const meta = this.store.get(conversationId);
    // 会话已被删（或不是 Nomi 对话 / 已托管给内核）：不再复活或直写它
    if (!meta || !this.store.isNomi(conversationId) || this.store.isManaged(conversationId)) return;
    // 不推进 updatedAt：待发列表不是一次活动（重启后不会把空会话顶到列表最前，侧栏的排序不变）
    this.store.updateMeta(conversationId, {
      pendingSends: items.length ? [...items] : undefined,
      updatedAt: meta.updatedAt,
    });
  }

  /**
   * 回写已经交给这一轮的插入（元信息，不推进 updatedAt）。payload 为空则删掉这个字段。
   */
  async saveDeliveredSteersTo(
    conversationId: string,
    payload: ChatSession['deliveredSteers'] | undefined,
  ): Promise<void> {
    const meta = this.store.get(conversationId);
    if (!meta || !this.store.isNomi(conversationId) || this.store.isManaged(conversationId)) return;
    this.store.updateMeta(conversationId, {
      deliveredSteers: payload?.items.length ? payload : undefined,
      updatedAt: meta.updatedAt,
    });
  }

  ensureConversationId(): string {
    return this.store.nomiTarget();
  }

  async listConversations(): Promise<Array<Omit<ChatSession, 'messages'>>> {
    return this.store.list();
  }

  async newConversation(
    name?: string,
    opts?: {
      backend?: ConversationBackend;
      tabId?: string;
      projectId?: string | null;
      notReuse?: string | readonly string[];
    },
  ): Promise<string> {
    // 新的 Nomi 对话没给项目时沿用当前 Nomi 对话的项目（defaultNomiProject）
    // 这个项目已经有还没说话的空对话：切过去（挪到最上面），不再新建一个
    if ((opts?.backend ?? 'nomi') === 'nomi' && !opts?.tabId) {
      // notReuse：界面上有消息 / 正在准备或生成回复的会话（含后台的；这一轮还没落盘，看起来是空的）
      const empty = this.store.findEmptyNomi(
        opts?.projectId === undefined
          ? this.store.defaultNomiProject()
          : (opts.projectId ?? undefined),
        opts?.notReuse,
      );
      if (empty) {
        if (!this.store.isManaged(empty.id)) {
          this.store.updateMeta(empty.id, {});
        }
        this.store.switchTo(empty.id);
        return empty.id;
      }
    }
    return this.store.create({
      name,
      backend: opts?.backend,
      tabId: opts?.tabId,
      ...(opts?.projectId !== undefined ? { projectId: opts.projectId } : {}),
    }).id;
  }

  async switchConversation(id: string): Promise<void> {
    // 切换后预先加载消息：之后的 getChatHistory 直接命中缓存
    await this.store.open(id);
  }

  async updateConversation(
    id: string,
    patch: Partial<
      Pick<ChatSession, 'name' | 'backend' | 'tabId' | 'cliSessionId' | 'updatedAt' | 'projectId'>
    >,
  ) {
    return this.store.updateMeta(id, patch);
  }

  async forkConversation(
    id: string,
    opts?: {
      backend?: ConversationBackend;
      tabId?: string;
      name?: string;
      projectId?: string;
      messages?: ChatMessage[];
    },
  ) {
    // 源会话的消息要先加载（没传 messages 时复制它的全部消息）
    if (!opts?.messages) await this.store.loadMessages(id);
    return this.store.fork(id, opts);
  }

  async deleteConversation(id: string): Promise<void> {
    this.store.delete(id);
  }

  conversationStore() {
    return this.store;
  }

  async getConfig(): Promise<ChatConfig> {
    const local = readStorage<ChatConfig>(LOCAL_CONFIG_KEY);
    if (local) return withDefaults(local);
    try {
      const profile = await this.userProfile.get();
      const chatCfg = (profile as { chat?: Partial<ChatConfig> } | undefined)?.chat;
      if (chatCfg) return withDefaults(chatCfg);
    } catch {
      /* ignore */
    }
    return withDefaults({});
  }

  async updateConfig(config: Partial<ChatConfig>): Promise<void> {
    const current = await this.getConfig();
    const merged = { ...current, ...config };
    writeStorage(LOCAL_CONFIG_KEY, merged);
    try {
      await this.userProfile.set({
        patch: { chat: merged } as unknown as Record<string, unknown>,
        source: 'user',
      });
    } catch {
      /* profile may not accept `chat` field yet — 本地缓存已保存，允许失败 */
    }
  }
}

export class MockIPCClient implements IPCClient {
  private history: ChatMessage[] = [
    { id: '1', role: 'user', content: t('ui.chat-settings.hello'), timestamp: Date.now() - 60000 },
    {
      id: '2',
      role: 'assistant',
      content: t('ui.chat-settings.hello-how-can-i-help-you'),
      timestamp: Date.now() - 50000,
    },
  ];
  private config: ChatConfig = { ...DEFAULT_CONFIG };

  async sendMessage(message: string, history?: ChatMessage[]): Promise<string> {
    log.info('[Mock] Send message:', message, 'history:', history?.length ?? 0);
    await new Promise((r) => setTimeout(r, 500));
    return t('ui.chat-settings.mock-reply', message);
  }

  async sendStreamMessage(message: string, onChunk?: (chunk: string) => void): Promise<void> {
    const chunks = [
      t('ui.chat-settings.mock'),
      t('ui.chat-settings.streaming'),
      t('ui.chat-settings.reply'),
      t('ui.chat-settings.content'),
    ];
    for (const c of chunks) {
      await new Promise((r) => setTimeout(r, 200));
      onChunk?.(c + ' ');
    }
  }

  async getChatHistory(): Promise<ChatMessage[]> {
    return [...this.history];
  }

  async clearChatHistory(): Promise<void> {
    this.history = [];
  }

  async saveMessage(message: ChatMessage): Promise<void> {
    this.history.push(message);
  }

  async listConversations(): Promise<Array<Omit<ChatSession, 'messages'>>> {
    return [
      {
        id: 'mock',
        name: t('ui.chat-settings.mock-conversation'),
        createdAt: 0,
        updatedAt: 0,
        backend: 'nomi',
      },
    ];
  }

  async newConversation(): Promise<string> {
    this.history = [];
    return 'mock';
  }

  async switchConversation(): Promise<void> {
    /* mock 只有一个会话 */
  }

  async getConfig(): Promise<ChatConfig> {
    return { ...this.config };
  }

  async updateConfig(config: Partial<ChatConfig>): Promise<void> {
    this.config = { ...this.config, ...config };
  }
}

export const createIPCClient = (client?: ClientAIClient): IPCClient => {
  if (client) return new SdkIPCClient(client);
  if (hasTransport()) return new SdkIPCClient();
  log.warn('契约传输未就绪，使用 Mock 客户端（开发/测试模式）');
  return new MockIPCClient();
};
