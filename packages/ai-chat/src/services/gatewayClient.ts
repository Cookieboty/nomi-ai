import type { BuiltinCliId } from '@nomi-ai/cli-catalog';

import { api, hasTransport } from './api';
import type { NomiContextInfo } from './compaction';
/**
 * 统一网关（主进程 GatewayService，见 docs/development/gateway.md；应用契约 `gateway.*`）。
 * 返回的数据里 Key 只有掩码、没有客户端令牌；明文 Key 只在 upsertProvider / detect 的参数里单向发出。
 */
export type Wire = 'messages' | 'responses' | 'chat' | 'gemini';
export type ClientId = 'nomi' | BuiltinCliId;

/** 网关的重连 / 换供应商通知（同一家重连时 provider === previous） */
export interface GatewayRetrying {
  client: string;
  provider: string;
  previous: string;
  status?: number;
  attempt: number;
  waitMs?: number;
}

export const WIRES: readonly Wire[] = ['messages', 'responses', 'chat', 'gemini'];

export const WIRE_LABEL: Record<Wire, string> = {
  messages: 'Anthropic',
  responses: 'Responses',
  chat: 'Chat',
  gemini: 'Gemini',
};

export type GatewayStatus =
  | { state: 'stopped' }
  | { state: 'starting' }
  | { state: 'running'; port: number; url: string }
  | { state: 'failed'; error: string };

export interface GatewayModel {
  id: string;
  enabled: boolean;
  label?: string;
  wires?: Wire[];
  ctx?: number;
  maxOutput?: number;
  reasoning?: boolean;
  vision?: boolean;
  toolCalling?: boolean;
  metaSource?: MetaSource;
  /** 按内置目录里的哪个模型处理（中转改了名的已知模型） */
  like?: string;
  /** 用户声明的标准窗口（超过它按长上下文） */
  ctxStandard?: number;
  /** 主进程按「用户 > 预设 > 模型列表 > 内置目录 > 默认值」算出的生效值（只读，保存时丢弃） */
  effective?: {
    ctx: number;
    maxOutput: number;
    reasoning?: boolean;
    vision?: boolean;
    source: MetaSource;
    maxOutputSource: MetaSource;
    /**
     * 这个模型可调的思考深度。没有（或少于两档）时输入栏不显示选择器，请求也不带推理参数。
     * default 是 levels 的第二档。
     */
    thinking?: {
      control: string;
      levels: string[];
      default: string;
    };
    /** 可开长上下文：标准窗口 / 最大输入 / 模型默认是否开启 / 超过标准窗口后的单价（USD 每百万 token） */
    longContext?: {
      standard: number;
      full: number;
      on: boolean;
      price?: {
        size: number;
        input: number;
        output: number;
        tierInput: number;
        tierOutput: number;
      };
    };
  };
  /** 这个模型默认开启长上下文（只对有标准窗口的模型有意义） */
  longContext?: boolean;
}

export type MetaSource = 'user' | 'preset' | 'listed' | 'catalog' | 'default';

export interface StoredProbe {
  ok: boolean;
  status?: number;
  at: number;
  model?: string;
  auth?: 'bearer' | 'x-api-key' | 'x-goog-api-key';
  error?: string;
}

export interface KeyView {
  id: string;
  name?: string;
  masked: string;
  wire?: Wire;
  enabled: boolean;
  lastError?: string;
  decryptable: boolean;
  /** 并发上限 / 每分钟请求数（不设 = 不限） */
  maxConcurrency?: number;
  rpm?: number;
  /** 备注（只给用户自己看） */
  note?: string;
}

export interface ProviderView {
  id: string;
  name: string;
  presetId?: string;
  enabled: boolean;
  urls: Partial<Record<Wire, string>>;
  keys: KeyView[];
  models: GatewayModel[];
  source: 'user' | 'env';
  detected?: Partial<Record<Wire, StoredProbe>>;
  /** 这个供应商的模型都失败时依次改用（'provider/model'） */
  headers?: Record<string, string>;
  userAgent?: string;
  /** 用户填的 Base URL（只用来显示） */
  baseUrl?: string;
  modelMap?: Array<{ from: string; to: string }>;
  /** 运行时学到的状态 */
  learned?: LearnedState;
  createdAt: number;
  updatedAt: number;
}

export interface LearnedState {
  wireDown?: Partial<Record<Wire, { at: number; reason: string }>>;
  modelWire?: Record<string, Wire[]>;
  droppedParams?: Record<string, string[]>;
  /** Responses 接口不接受 custom 工具的模型（改用转换模式） */
  customToolsRefused?: string[];
}

export interface ClientModels {
  main?: string;
  /** 旧版本的「小模型」：界面已并入 Haiku 档，只读作 Haiku 档没设时的值 */
  small?: string;
  tiers?: Partial<Record<'opus' | 'sonnet' | 'haiku' | 'fable', string>>;
  subagent?: string;
  tools?: string;
  summary?: string;
  /** Nomi 对话的图片生成模型（只对 clients.nomi 有意义） */
  image?: string;
}

/** set-assignment 的增量写入：null 用于清掉某个模型配置。 */
export type ClientModelsPatch = {
  [K in keyof ClientModels]?: ClientModels[K] | null;
};

export type PrivacyAction = 'mask' | 'warn' | 'block';

export interface PrivacySettings {
  /** 严格识别（按键名认）/ 本机模型也隐藏 / 形状保持（假 key 代替占位符），默认都关 */
  strict: boolean;
  local: boolean;
  shape: boolean;
  /** 没列出的类型是脱敏 */
  actions: Partial<Record<string, 'warn' | 'block'>>;
  /** 自定义密钥：只有名称与掩码 */
  secrets: Array<{ id: string; name: string; masked: string }>;
  /** 「从不脱敏」：例外标记与辨认用的类型、长度、开头几个字符 */
  allow: Array<{ tag: string; kind: string; len: number; head: string; at: number }>;
}

/** 最近隐藏的密钥（按占位符汇总，只有元数据） */
export interface PrivacyLogEntry {
  placeholder: string;
  kind: string;
  len: number;
  head: string;
  allowTag: string;
  action: string;
  firstAt: number;
  lastAt: number;
  requests: number;
  masked: number;
  restored: number;
  clients: string[];
}

export interface GatewayState {
  status: GatewayStatus;
  providers: ProviderView[];
  clients: Partial<
    Record<
      ClientId,
      {
        models: ClientModels;
        newTabSource?: 'local' | 'official' | 'thirdParty';
        /** 官方来源时新标签用的账号 id；缺省 = 跟随默认账号（旧版本的 `local-<cli>` 也按跟随默认） */
        newTabAccountId?: string | null;
      }
    >
  >;
  allowedPrivateHosts: string[];
  port: number;
  /** 严格模式（默认关）：模型不支持的参数直接报错，而不是丢弃并记录 */
  strictParams?: boolean;
  /** 熔断降级（默认关）：打开后启用失败冷却熔断、健康度自适应降级与跨供应商自动回退 */
  failoverEnabled?: boolean;
  /** 上下文档位。缺省 / 0 = 跟模型；128000 / 200000 / 262144 是硬上限 */
  contextTier?: number;
  /** 全局后台辅助轻量模型（网关 'provider/model' ref） */
  helperModel?: string | null;
  /** CLI 子请求（起标题 / 摘要 / 轻量分类）自动路由到辅助轻量模型 */
  subrequestRouting?: boolean;
  /** 入站请求体上限（字节）；默认 32 MiB */
  maxRequestBodyBytes?: number;
  /** 隐私模式（默认开）：发往云端第三方供应商前把密钥换成占位符；旧主进程没有这个字段 */
  privacyMode?: boolean;
  /** 隐私模式的设置（docs/development/security.md）；旧主进程没有 */
  privacy?: PrivacySettings;
  migratedFrom?: { at: number; files: string[] };
  /** 模型目录：收录的模型数、版本（同步日；没同步过是内置目录的生成日）、是否来自同步 */
  catalog?: { models: number; version: string; synced: boolean };
  /** 这次启动撤销旧版本全局配置的结果（第 7 步） */
  legacyRevoke?: { revoked: string[]; failed: Array<{ kind: string; error: string }> };
}

export interface ProviderInput {
  id?: string;
  name: string;
  presetId?: string;
  enabled?: boolean;
  urls: Partial<Record<Wire, string>>;
  newKeys?: Array<{
    value: string;
    name?: string;
    wire?: Wire;
    position?: number;
    enabled?: boolean;
    maxConcurrency?: number | null;
    rpm?: number | null;
  }>;
  /** maxConcurrency / rpm：数字 = 设置，null = 清除，不传 = 不改 */
  keys?: Array<{
    id: string;
    name?: string;
    enabled: boolean;
    wire?: Wire;
    maxConcurrency?: number | null;
    rpm?: number | null;
  }>;
  models?: GatewayModel[];
  /** modelMap / headers：传了就整体替换（[] / {} 清空）；userAgent 传空串清除 */
  modelMap?: Array<{ from: string; to: string }>;
  headers?: Record<string, string>;
  userAgent?: string;
  /** 用户填的 Base URL（只用来显示） */
  baseUrl?: string;
  detected?: Partial<Record<Wire, StoredProbe>>;
  quirks?: {
    maxTools?: number;
    dropParams?: string[];
    reasoningPassback?: boolean;
    preferWire?: Wire;
    sessionHeader?: string;
    extraBody?: Partial<Record<Wire, Record<string, unknown>>>;
  };
}

export interface ProbeLine {
  wire: Wire;
  url: string;
  ok: boolean;
  auth?: 'bearer' | 'x-api-key' | 'x-goog-api-key';
  status?: number;
  model?: string;
  error?: string;
  ms: number;
}

export interface DetectResult {
  wires: Partial<Record<Wire, ProbeLine>>;
  byKey: Record<string, Partial<Record<Wire, ProbeLine>>>;
  models: string[];
  /** 模型列表接口顺带返回的上下文 / 输出上限 */
  limits?: Record<string, { ctx?: number; maxOutput?: number }>;
  urls: Partial<Record<Wire, string>>;
}

export interface DetectInput {
  providerId?: string;
  presetId?: string;
  url?: string;
  urls?: Partial<Record<Wire, string>>;
  keys?: string[];
  savedKeyIds?: string[];
  fallbackModel?: string;
}

export const gatewayClientAvailable = (): boolean => hasTransport();

/** 没有契约传输时抛错，调用方按「网关不可用」处理；主进程的错误原样抛出（message 不变） */
async function call<T>(fn: () => Promise<unknown>): Promise<T> {
  if (!hasTransport()) throw new Error('desktop app connection unavailable');
  return (await fn()) as T;
}

/** 上游地址的 host:port（与网关 upstreamGuard 的写法一致），用于确认本机 / 局域网地址 */
export function hostPortOf(url: string): string | null {
  try {
    const u = new URL(url);
    const port = u.port || (u.protocol === 'https:' ? '443' : '80');
    return `${u.hostname.replace(/^\[|\]$/g, '').toLowerCase()}:${port}`;
  } catch {
    return null;
  }
}

/** 本机或局域网地址（需要用户确认后网关才会访问） */
export function isPrivateUrl(url: string): boolean {
  try {
    const h = new URL(url).hostname.replace(/^\[|\]$/g, '').toLowerCase();
    if (h === 'localhost' || h === '::1' || h.endsWith('.local')) return true;
    const m = /^(\d+)\.(\d+)\.(\d+)\.(\d+)$/.exec(h);
    if (!m) return /^f[cd][0-9a-f]{2}:/.test(h) || h.startsWith('fe80:');
    const [a, b] = [Number(m[1]), Number(m[2])];
    return (
      a === 10 ||
      a === 127 ||
      (a === 172 && b >= 16 && b <= 31) ||
      (a === 192 && b === 168) ||
      (a === 169 && b === 254) ||
      a === 0
    );
  } catch {
    return false;
  }
}

/** 内置模型目录里的一个模型（「按哪个已知模型处理」的选项） */
export interface CatalogModel {
  id: string;
  family?: string;
  context?: number;
  standard?: number;
}

let catalogCache: Promise<CatalogModel[]> | null = null;

export const gatewayClient = {
  /** 内置模型目录（进程内只拉一次；旧主进程没有这个过程时为空列表） */
  catalogModels: (): Promise<CatalogModel[]> =>
    (catalogCache ??= call<CatalogModel[]>(() => api.gateway.catalogModels())
      .then((r) => {
        const list = Array.isArray(r) ? r : [];
        // 空的（旧主进程 / 还没就绪）不缓存，下次再拉
        if (!list.length) catalogCache = null;
        return list;
      })
      .catch(() => {
        catalogCache = null;
        return [];
      })),
  /** 形状不对（旧主进程 / 测试桩）时抛错，调用方按「网关不可用」处理 */
  state: async () => {
    const s = await call<GatewayState>(() => api.gateway.state());
    if (!s || !Array.isArray(s.providers) || typeof s.clients !== 'object' || !s.status)
      throw new Error('invalid gateway state');
    return s;
  },
  /**
   * Nomi 对话某个角色的上下文预算（按路由到的模型的窗口算）。没配模型 / 旧主进程 / 没有传输时 null，
   * 调用方按「不知道窗口」处理（不自动压缩，内核用默认预算）。
   */
  nomiContext: async (
    role: 'chat' | 'agent-tools' | 'summary' = 'chat',
    longContext?: boolean,
    contextTokens?: number,
  ): Promise<NomiContextInfo | null> => {
    if (!hasTransport()) return null;
    try {
      const input: {
        role: 'chat' | 'agent-tools' | 'summary';
        longContext?: boolean;
        contextTokens?: number;
      } = {
        role,
        ...(longContext !== undefined ? { longContext } : {}),
        ...(contextTokens !== undefined && contextTokens > 0
          ? { contextTokens: Math.round(contextTokens) }
          : {}),
      };
      const r = await call<NomiContextInfo | null>(() => api.gateway.nomiContext(input));
      return r && r.budget > 0 && r.compactAt > 0 ? r : null;
    } catch {
      return null;
    }
  },
  upsertProvider: (input: ProviderInput) =>
    call<ProviderView>(() => api.gateway.upsertProvider(input)),
  removeProvider: (id: string) => call<void>(() => api.gateway.removeProvider({ id })),
  /** 列表上的启用 / 停用开关 */
  setProviderEnabled: (id: string, enabled: boolean) =>
    call<void>(() => api.gateway.setProviderEnabled({ id, enabled })),
  /** 供应商列表的顺序：同一个模型的回退按它换供应商 */
  reorderProviders: (ids: string[]) => call<void>(() => api.gateway.reorderProviders({ ids })),
  detect: (input: DetectInput) => call<DetectResult>(() => api.gateway.detect(input)),
  setAssignment: (
    client: ClientId,
    patch: {
      models?: ClientModelsPatch;
      newTabSource?: 'local' | 'official' | 'thirdParty';
      newTabAccountId?: string | null;
    },
  ) => call<void>(() => api.gateway.setAssignment({ client, patch })),
  resetToken: (client: ClientId) => call<void>(() => api.gateway.resetToken({ client })),
  clearLearned: (providerId: string) => call<void>(() => api.gateway.clearLearned({ providerId })),
  confirmPrivateHost: (hostPort: string) =>
    call<void>(() => api.gateway.confirmPrivateHost({ hostPort })),
  retry: () => call<void>(() => api.gateway.retry()),
  setOptions: (patch: {
    strictParams?: boolean;
    failoverEnabled?: boolean;
    maxRequestBodyBytes?: number;
    contextTier?: number;
    helperModel?: string | null;
    subrequestRouting?: boolean;
    privacyMode?: boolean;
    privacyStrict?: boolean;
    privacyLocal?: boolean;
    privacyShape?: boolean;
  }) => call<GatewayState>(() => api.gateway.setOptions(patch)),
  privacySetAction: (kind: string, action: PrivacyAction) =>
    call<GatewayState>(() => api.gateway.privacySetAction({ kind, action })),
  privacyAddSecret: (name: string, value: string) =>
    call<GatewayState>(() => api.gateway.privacyAddSecret({ name, value })),
  privacyRemoveSecret: (id: string) =>
    call<GatewayState>(() => api.gateway.privacyRemoveSecret({ id })),
  /** 从最近记录放行给标记；手动放行给原文（主进程算出标记后丢掉原文） */
  privacyAddAllow: (
    input: { value: string } | { tag: string; kind: string; len: number; head: string },
  ) => call<GatewayState>(() => api.gateway.privacyAddAllow(input)),
  privacyRemoveAllow: (tag: string) =>
    call<GatewayState>(() => api.gateway.privacyRemoveAllow({ tag })),
  privacyLog: () => call<PrivacyLogEntry[]>(() => api.gateway.privacyLog()),
  privacyClearLog: () => call<void>(() => api.gateway.privacyClearLog()),
  /** 「试一试」：一段文字按现在的设置会变成什么（不影响网关里的占位符） */
  privacyPreview: (text: string) =>
    call<{
      text: string;
      hits: Array<{ kind: string; action: string; len: number; head: string }>;
    }>(() => api.gateway.privacyPreview({ text })),
  onChanged: (fn: () => void) =>
    hasTransport() ? api.on('gateway.changed', () => fn()) : () => undefined,
  /** Nomi 对话的请求在网关里重连 / 换供应商（等待回复时的提示） */
  onRetrying: (fn: (e: GatewayRetrying) => void) =>
    hasTransport() ? api.on('gateway.retrying', (e) => fn(e as GatewayRetrying)) : () => undefined,
};
