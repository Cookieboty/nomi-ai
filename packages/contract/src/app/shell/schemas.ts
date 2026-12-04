/**
 * D2 · 应用外壳的 zod schema（只属于 D2，见 ../shell.ts）。
 *
 * 照主进程服务的返回类型与视图客户端模块的接口写：
 * - 入参：单个对象参数原样作为入参（字段照旧），标量参数包成具名对象；服务里的逐项校验保持不变，
 *   这里只拦下类型明显不对的值；
 * - 返回值与事件：字段多、会演进的用 `z.looseObject`（未知字段透传，与原 IPC 一致），只约束关键字段。
 */

import { z } from 'zod';

import { AvatarSemanticName, Bytes } from '../schemas';

type Shape = Record<string, z.ZodType>;

/**
 * 运行时是 `z.looseObject`（未知字段透传，与原 IPC 一致）；类型按声明的字段推导、不带索引签名，
 * 主进程服务返回的 interface 可以直接交给处理函数，视图拿到的类型也不会混进 `unknown` 字段。
 */
export function loose<T extends Shape>(
  shape: T,
): z.ZodType<z.output<z.ZodObject<T>>, z.input<z.ZodObject<T>>> {
  return z.looseObject(shape) as unknown as z.ZodType<
    z.output<z.ZodObject<T>>,
    z.input<z.ZodObject<T>>
  >;
}

/** 形状不约束的对象（透传）：类型为 `object`，主进程的 interface 可直接返回 */
export const opaqueObject = z.custom<object>(
  (v) => typeof v === 'object' && v !== null && !Array.isArray(v),
  { message: 'Expected an object' },
);

// ---------------------------------------------------------------------------
// theme / locale
// ---------------------------------------------------------------------------

export const ThemeId = z.enum([
  'light',
  'dark',
  'sunset',
  'obsidian',
  'charcoal',
  'crystal',
  'alabaster',
]);
/** 自定义主题的选择值：`custom:<id>` */
export const CustomThemePref = z.custom<`custom:${string}`>(
  (v) => typeof v === 'string' && /^custom:[a-z0-9]{1,32}$/.test(v),
  { message: 'Expected custom:<id>' },
);
export const ThemePref = z.union([
  ThemeId,
  z.literal('system'),
  z.literal('image'),
  CustomThemePref,
]);
/**
 * 自定义主题 / 主题包（packages/ui 的 CustomThemeDef）：基底 + 种子色 + 覆盖令牌。
 * 令牌名与取值的白名单校验在 Go 内核（internal/core/theme），这里只约束形状。
 */
const ThemeVariant = loose({
  seeds: z.record(z.string(), z.string()),
  tokens: z.record(z.string(), z.string()).optional(),
});
/** 背景图（chat-asset://themes/…）与蒙版 */
export const ThemeBackground = loose({ image: z.string(), blur: z.number(), opacity: z.number() });
export const CustomTheme = loose({
  id: z.string(),
  format: z.number(),
  name: z.record(z.string(), z.string()),
  author: z.string().optional(),
  base: z.enum(['light', 'dark']),
  seeds: z.record(z.string(), z.string()),
  tokens: z.record(z.string(), z.string()).optional(),
  /** 另一套明暗（键与 base 相反）：有就跟随系统 */
  variants: z.record(z.string(), ThemeVariant).optional(),
  background: ThemeBackground.optional(),
});
export const ThemeState = loose({
  pref: ThemePref,
  resolved: ThemeId,
  /** pref 是自定义主题时带上定义（各窗口据此推导令牌） */
  custom: CustomTheme.nullish(),
});
/** 新建（不带 id）或更新（带 id） */
export const CustomThemeSaveInput = z.object({
  id: z.string().optional(),
  name: z.record(z.string(), z.string()),
  author: z.string().optional(),
  base: z.string(),
  seeds: z.record(z.string(), z.string()),
  tokens: z.record(z.string(), z.string()).optional(),
  variants: z.record(z.string(), ThemeVariant).optional(),
  /** image 只能是这个主题现有的图，或 theme.customPickBackground 给的地址 */
  background: ThemeBackground.optional(),
});
export const CustomThemeIdInput = z.object({ id: z.string() });
/** 拖进导入框的主题包（JSON 或 zip 的原始字节）；内核与选文件导入同一套校验 */
export const CustomThemeImportDataInput = z.object({ data: Bytes });
/** 旧 id（如 `paper`）由主进程归一，所以这里只要求字符串 */
export const ThemeSetInput = z.object({ pref: z.string() });

export const Locale = z.enum(['zh-CN', 'en']);
export const LocalePref = z.union([Locale, z.literal('system')]);
export const LocaleState = loose({ pref: LocalePref, locale: Locale });
export const LocaleSetInput = z.object({ pref: z.string() });
/** 英文词典：稳定 key → 译文 */
export const LocaleDict = z.record(z.string(), z.string());

// ---------------------------------------------------------------------------
// startup / onboarding
// ---------------------------------------------------------------------------

export const StartupView = z.enum(['mascot', 'main']);
export const CloseMainAction = z.enum(['hide', 'quit']);
export const StartupState = loose({
  defaultView: StartupView,
  closeMain: CloseMainAction,
  showMascot: z.boolean(),
});
/** 部分更新；字段值由 StartupService 逐项校验（非法整体拒绝） */
export const StartupPatch = z.object({
  defaultView: z.string().optional(),
  closeMain: z.string().optional(),
  showMascot: z.boolean().optional(),
});

/** 职业与兴趣（主进程 normalizeUserProfile 丢掉未知 id） */
export const UserProfile = loose({
  role: z.string().nullable(),
  interests: z.array(z.string()),
});
export const UserProfileInput = loose({
  role: z.string().nullish(),
  interests: z.array(z.string()).optional(),
});

export const OnboardingState = loose({
  done: z.boolean(),
  skipped: z.boolean().optional(),
  completedAt: z.number().optional(),
  profile: UserProfile.optional(),
});
export const OnboardingCompleteInput = z.object({ skipped: z.boolean().optional() });
/** 引导里转发给桌面角色的指令：只开放 say / motion（主进程再校验一次） */
/** 对话窗口 → 桌面角色：说一句（可带语义手势）、语义手势、正在等回复（只有语义名） */
export const OnboardingMascotCmd = z.discriminatedUnion('type', [
  z.object({ type: z.literal('say'), text: z.string(), gesture: AvatarSemanticName.optional() }),
  z.object({ type: z.literal('gesture'), name: AvatarSemanticName }),
  z.object({ type: z.literal('reply'), phase: z.enum(['waiting', 'settled']) }),
]);

// ---------------------------------------------------------------------------
// providers（ai-runtime ProviderService 的只读视图；Key 只有掩码）
// ---------------------------------------------------------------------------

export const ProviderPreset = loose({
  id: z.string(),
  name: z.string(),
});
export const ProviderMeta = loose({
  categories: z.record(z.string(), z.string()),
  protocols: z.record(z.string(), z.string()),
});
export const ProviderState = loose({
  providers: z.array(loose({ id: z.string(), name: z.string() })),
  envProviders: z.array(loose({ id: z.string(), name: z.string() })),
  activeProviderId: z.string().optional(),
  effectiveProviderId: z.string().optional(),
  effectiveModel: z.string().optional(),
  overrideId: z.string().optional(),
});
export const ProviderSetActiveInput = z.object({
  id: z.string().nullable(),
  model: z.string().nullish(),
});

// ---------------------------------------------------------------------------
// gateway（统一网关，主进程 GatewayService / TerminalCommands）
// ---------------------------------------------------------------------------

export const Wire = z.enum(['messages', 'responses', 'chat', 'gemini']);
/** 每种协议一个地址；键不限于已知协议（预设缺地址时界面可能带上别的键，由主进程忽略） */
const WireUrls = z.record(z.string(), z.string().optional());

export const GatewayStatus = z.union([
  loose({ state: z.literal('stopped') }),
  loose({ state: z.literal('starting') }),
  loose({ state: z.literal('running'), port: z.number(), url: z.string() }),
  loose({ state: z.literal('failed'), error: z.string() }),
]);

export const GatewayProviderView = loose({
  id: z.string(),
  name: z.string(),
  enabled: z.boolean(),
  urls: WireUrls,
  keys: z.array(loose({ id: z.string() })),
  models: z.array(loose({ id: z.string() })),
});

export const GatewayState = loose({
  status: GatewayStatus,
  providers: z.array(GatewayProviderView),
  clients: z.partialRecord(z.string(), loose({ models: opaqueObject })),
  allowedPrivateHosts: z.array(z.string()),
  port: z.number(),
});

/** Nomi 对话的上下文预算（core gateway/nomiContext.ts） */
export const NomiContextInfo = loose({
  model: z.string(),
  window: z.number(),
  outputReserve: z.number(),
  budget: z.number(),
  compactAt: z.number(),
  source: z.string(),
});

/** 内置模型目录里的一个模型（context：最大输入；standard：标准窗口，超过它按长上下文） */
export const CatalogModel = loose({
  id: z.string(),
  family: z.string().optional(),
  context: z.number().optional(),
  standard: z.number().optional(),
});

const KeyLimit = z.number().nullable().optional();
/** Key 的备注（只给用户自己看：哪个账号、余额、到期时间……）；空串 = 清除 */
const KeyNote = z.string().max(200).optional();
export const GatewayProviderInput = loose({
  id: z.string().optional(),
  name: z.string(),
  presetId: z.string().optional(),
  enabled: z.boolean().optional(),
  urls: WireUrls,
  /** 明文 Key 只在这里单向进入主进程 */
  newKeys: z
    .array(
      loose({
        value: z.string(),
        name: z.string().optional(),
        wire: Wire.optional(),
        position: z.number().optional(),
        enabled: z.boolean().optional(),
        maxConcurrency: KeyLimit,
        rpm: KeyLimit,
        note: KeyNote,
      }),
    )
    .optional(),
  keys: z
    .array(
      loose({
        id: z.string(),
        name: z.string().optional(),
        enabled: z.boolean(),
        wire: Wire.optional(),
        maxConcurrency: KeyLimit,
        rpm: KeyLimit,
        note: KeyNote,
      }),
    )
    .optional(),
  models: z.array(loose({ id: z.string(), enabled: z.boolean() })).optional(),
  modelMap: z.array(z.object({ from: z.string(), to: z.string() })).optional(),
  headers: z.record(z.string(), z.string()).optional(),
  userAgent: z.string().optional(),
  detected: z.partialRecord(Wire, loose({ ok: z.boolean(), at: z.number() })).optional(),
  quirks: opaqueObject.optional(),
});

export const GatewayDetectInput = z.object({
  providerId: z.string().optional(),
  presetId: z.string().optional(),
  url: z.string().optional(),
  urls: WireUrls.optional(),
  keys: z.array(z.string()).optional(),
  savedKeyIds: z.array(z.string()).optional(),
  fallbackModel: z.string().optional(),
});
export const GatewayDetectResult = loose({
  wires: z.partialRecord(Wire, loose({ wire: Wire, ok: z.boolean() })),
  byKey: z.record(z.string(), z.partialRecord(Wire, loose({ ok: z.boolean() }))),
  models: z.array(z.string()),
  urls: WireUrls,
});

export const GatewaySetAssignmentInput = z.object({
  /** 'nomi' 或内置 CLI id（主进程校验，未知客户端报错） */
  client: z.string(),
  patch: loose({
    models: z.record(z.string(), z.unknown()).optional(),
    newTabSource: z.enum(['local', 'official', 'thirdParty']).optional(),
    newTabAccountId: z.string().nullish(),
  }),
});
export const GatewayClientInput = z.object({ client: z.string() });
export const GatewayOptionsPatch = z.object({
  strictParams: z.boolean().optional(),
  failoverEnabled: z.boolean().optional(),
  maxRequestBodyBytes: z.number().optional(),
  /** 全局后台辅助轻量模型（网关 'provider/model' ref；null = 清除） */
  helperModel: z.string().nullable().optional(),
  /** 是否开启 CLI 子请求（起标题 / 摘要等）自动分级路由至轻量模型 */
  subrequestRouting: z.boolean().optional(),
  privacyMode: z.boolean().optional(),
  privacyStrict: z.boolean().optional(),
  privacyLocal: z.boolean().optional(),
  privacyShape: z.boolean().optional(),
});

export const PrivacyPreview = loose({
  text: z.string(),
  hits: z.array(loose({ kind: z.string(), action: z.string(), len: z.number(), head: z.string() })),
});
export const PrivacyLogEntry = loose({
  placeholder: z.string(),
  kind: z.string(),
  len: z.number(),
  head: z.string(),
  firstAt: z.number(),
  lastAt: z.number(),
});
/** 从最近记录放行给标记；手动放行给原文（主进程算出标记后丢掉原文） */
export const PrivacyAllowInput = z.union([
  z.object({ value: z.string() }),
  z.object({ tag: z.string(), kind: z.string(), len: z.number(), head: z.string() }),
]);
export const PrivacySecretInput = z.object({ name: z.string(), value: z.string() });
export const PrivacySetActionInput = z.object({ kind: z.string(), action: z.string() });

export const TerminalState = loose({
  enabled: z.boolean(),
  pathAdded: z.boolean(),
  binDir: z.string(),
  rcFiles: z.array(z.string()),
  pathSupported: z.boolean(),
  pathKind: z.enum(['user-path', 'shell-rc']).optional(),
  commands: z.array(z.string()),
});
export const TerminalSetInput = z.object({
  enabled: z.boolean(),
  /** true 加 PATH 段（界面已确认），false 去掉，省略保持现状 */
  addToPath: z.boolean().optional(),
});

// ---------------------------------------------------------------------------
// usage（主进程 usage/UsageService）
// ---------------------------------------------------------------------------

export const UsageRangeId = z.enum(['today', '7d', '30d', '90d']);
export const UsageSettings = loose({
  enabled: z.boolean(),
  currency: z.string(),
});
export const UsageSettingsPatch = opaqueObject;
const usageStateShape = {
  settings: UsageSettings,
  detected: z.array(z.string()),
  records: z.number(),
  lastScanAt: z.number(),
  pricing: loose({ date: z.string(), builtin: z.array(opaqueObject) }),
};
export const UsageState = loose(usageStateShape);
const UsageSummary = loose({ costUsd: z.number(), total: z.number(), calls: z.number() });
export const UsageQueryResult = loose({
  range: loose({ id: UsageRangeId, from: z.number(), to: z.number() }),
  summary: UsageSummary,
  prev: UsageSummary,
  series: z.array(loose({ t: z.number() })),
  bySource: z.array(loose({ key: z.string() })),
  byProvider: z.array(loose({ key: z.string() })),
  byModel: z.array(loose({ key: z.string() })),
});
/** 明细筛选：缺省字段由主进程补默认值（近 90 天、按时间倒序、100 条） */
export const UsageDetailQuery = z.object({
  from: z.number().optional(),
  to: z.number().optional(),
  source: z.string().optional(),
  model: z.string().optional(),
  session: z.string().optional(),
  sort: z.enum(['ts', 'tokens', 'cost', 'model', 'source']).optional(),
  dir: z.enum(['asc', 'desc']).optional(),
  limit: z.number().optional(),
  offset: z.number().optional(),
});
export const UsageDetailResult = loose({
  rows: z.array(loose({ key: z.string(), ts: z.number() })),
  total: z.number(),
  summary: UsageSummary,
  facets: opaqueObject,
});
export const UsageHeatmap = loose({
  days: z.array(loose({ date: z.string() })),
  today: z.string(),
});
export const UsageEndpointInfo = loose({
  source: z.string(),
  today: UsageSummary,
  week: UsageSummary,
  series: z.array(opaqueObject),
  lastActivityAt: z.number().nullable(),
});
export const UsageQuotaEntry = loose({
  id: z.string(),
  label: z.string(),
  status: z.enum(['ok', 'unavailable', 'api']),
  windows: z.array(loose({ id: z.string(), usedPercent: z.number() })),
});
export const UsageQuotaTool = z.enum(['claude', 'codex', 'grok', 'antigravity']);
export const UsageQuotaRefresh = loose({
  entries: z.array(UsageQuotaEntry),
  tools: z.partialRecord(UsageQuotaTool, loose({ state: z.string() })),
});
export const UsageQuotaHook = loose({
  supported: z.boolean(),
  enabled: z.boolean(),
  hadOwnStatusLine: z.boolean(),
  hasSnapshot: z.boolean(),
});
export const UsagePriceSyncResult = loose({ ok: z.boolean() });
/** 「重新扫描」：扫描结果 + 最新状态 */
export const UsageScanResult = loose({
  ...usageStateShape,
  added: z.number(),
  files: z.number(),
});
/** 「立即同步」：同步结果 + 最新状态 */
export const UsagePriceSync = loose({ ...usageStateShape, result: UsagePriceSyncResult });

// ---------------------------------------------------------------------------
// quality（主进程 usage/quality/QualityService；类型见 @nomi-ai/types quality.ts）
// ---------------------------------------------------------------------------

export const QualityLayer = z.enum(['gateway', 'cli']);
const QualityFilters = z.record(z.string(), z.array(z.string()));
const qualityQueryShape = {
  from: z.number(),
  to: z.number(),
  layer: QualityLayer.optional(),
  filters: QualityFilters.optional(),
  groupBy: z.string().optional(),
  groupPath: z.array(z.string()).optional(),
};
export const QualityQuery = loose(qualityQueryShape);
export const QualitySeriesQuery = loose({
  ...qualityQueryShape,
  bucket: z.enum(['hour', 'day']),
  metric: z.string(),
});
export const QualityRequestsQuery = loose({
  from: z.number(),
  to: z.number(),
  layer: QualityLayer.optional(),
  filters: QualityFilters.optional(),
  limit: z.number(),
  offset: z.number().optional(),
  tabId: z.string().max(80).optional(),
});
export const QualityFacetsQuery = loose({
  from: z.number(),
  to: z.number(),
  layer: QualityLayer.optional(),
});
const QualityStats = loose({ key: z.string(), label: z.string() });
export const QualityResult = loose({
  total: QualityStats,
  groups: z.array(QualityStats),
  minSamples: z.number(),
});
export const QualitySeries = loose({
  buckets: z.array(z.number()),
  series: z.array(
    loose({
      key: z.string(),
      label: z.string(),
      /** 没有样本的桶为 null（指标不适用时可能是 undefined） */
      values: z.array(z.number().nullish()),
    }),
  ),
});
export const QualityRequestsPage = loose({
  items: z.array(loose({ id: z.string(), ts: z.number() })),
  total: z.number(),
});
export const QualityFacets = opaqueObject;
export const QualitySettings = loose({ retentionDays: z.number() });
export const QualitySettingsPatch = loose({ retentionDays: z.number().optional() });
export const QualityExportInput = z.object({
  kind: z.enum(['requests', 'table']),
  query: loose({ from: z.number(), to: z.number() }),
});
export const QualityExportResult = loose({
  /** 用户取消保存时为 false */
  ok: z.boolean(),
  path: z.string().optional(),
  rows: z.number(),
});

// ---------------------------------------------------------------------------
// updates / diagnostics / appIcon
// ---------------------------------------------------------------------------

export const UpdateState = loose({
  status: z.enum([
    'idle',
    'checking',
    'available',
    'not-available',
    'downloading',
    'downloaded',
    'error',
    'unavailable',
  ]),
  currentVersion: z.string(),
  availableVersion: z.string().optional(),
  releaseName: z.string().nullish(),
  releaseNotes: z.string().nullish(),
  percent: z.number().optional(),
  error: z.string().optional(),
  errorStage: z.enum(['check', 'download', 'install']).optional(),
  checkedAt: z.number().optional(),
  autoCheck: z.boolean(),
  releasePending: z.boolean().optional(),
});

/** updates.releaseNotes：notes 为 markdown（中英双语，每行「中文 / English」）；取不到为 null */
export const ReleaseNotesResult = loose({
  version: z.string(),
  notes: z.string().nullable(),
  releaseDate: z.string().nullish(),
});

export const DiagnosticsView = loose({
  enabled: z.boolean(),
  forced: z.boolean(),
  saveLogs: z.boolean(),
  dir: z.string(),
  bodyTrace: z.boolean(),
});
export const DiagnosticsCliRecordsQuery = loose({
  tabId: z.string().max(80),
  from: z.number(),
  to: z.number(),
});
export const DiagnosticsCliRecord = loose({
  t: z.string(),
  ev: z.string().optional(),
  pid: z.number().optional(),
  cli: z.string().optional(),
  data: z.string().optional(),
  args: z.array(z.string()).optional(),
  code: z.number().nullish(),
  signal: z.string().nullish(),
  note: z.string().optional(),
});
export const DiagnosticsCliRecords = loose({
  enabled: z.boolean(),
  records: z.array(DiagnosticsCliRecord),
  truncated: z.boolean(),
});
export const DiagnosticsGatewayTrace = loose({
  found: z.boolean(),
  text: z.string().optional(),
  truncated: z.boolean().optional(),
});
export const DiagnosticsExportResult = loose({
  ok: z.boolean(),
  path: z.string().optional(),
  files: z.array(z.string()).optional(),
  error: z.string().optional(),
});

// ---------------------------------------------------------------------------
// mobileCp（手机控制面，docs/design/mobile-control-plane.md）
// ---------------------------------------------------------------------------

/** 配对过的手机：只有元信息，没有 token、没有指纹 */
export const MobileCpDevice = loose({
  id: z.string(),
  name: z.string(),
  /** 毫秒时间戳 */
  createdAt: z.number(),
  /** 毫秒时间戳（0 = 还没连过） */
  lastSeenAt: z.number(),
  /** 可选中继上的邮箱名（公开给中继的派生值；中继密钥本身只在电脑钥匙串与手机里）。没有 = 配对时没拿到中继密钥 */
  relayMailbox: z.string().optional(),
});

/**
 * 可选的自托管中继（docs/features/mobile-control-reachability.md）：默认关；只转发端到端加密的密文，
 * 不是真相源，也不是必需的托管服务。没有访问口令本身、没有中继密钥。
 */
export const MobileCpRelayState = loose({
  /** 中继开着（只有地址合法时才可能为真） */
  enabled: z.boolean(),
  /** 用户自己的中继地址（wss://…；空 = 没设） */
  url: z.string(),
  /** 运营方访问口令是否已存进系统钥匙串（口令本身不出钥匙串） */
  hasAccessSecret: z.boolean(),
  /** 应该连着中继的已配对手机数 */
  workers: z.number(),
  /** 其中电脑已经连上该手机邮箱的数量（≠ 手机在线） */
  online: z.number(),
  /** 最近一次连不上的类别（如 auth rejected / mailbox capacity / timeout / http 404），没有为空 */
  lastError: z.string(),
});

/**
 * 可选的推送提醒（docs/features/mobile-control-reachability.md）：默认关；只发到用户自己的 ntfy 主题，
 * 正文只有「有操作在等你批准 / 一个会话这一轮完成了」这类固定提示，没有会话内容。没有访问令牌本身。
 */
export const MobileCpPushState = loose({
  enabled: z.boolean(),
  /** ntfy 主题地址（https://主机/主题；空 = 没设） */
  url: z.string(),
  /** ntfy 访问令牌是否已存进系统钥匙串 */
  hasToken: z.boolean(),
  /** 最近一次成功推送的毫秒时间戳（0 = 还没有） */
  lastSentAt: z.number(),
  /** 最近一次失败的类别（如 http 401 / timeout / connection error），没有为空 */
  lastError: z.string(),
});

/** 设置页展示的待确认手机：只有显示名与请求 id，没有短码、没有令牌。 */
export const MobileCpPendingPair = loose({
  id: z.string().min(1).max(64),
  name: z.string(),
});

/**
 * 手机控制面的状态（= Go 内核 `mobilecp.State`，camelCase JSON）。
 * 没有配对密钥、没有配对链接、没有短码、没有设备 token、没有指纹：
 * 配对链接只在 `pairingLink` 的结果里出现一次，短码只在 `shortCode` 的结果里出现一次。
 */
/** 文件传输的落盘位置与单文件上限（没有文件内容、没有临时路径） */
export const MobileCpFileTransfer = loose({
  fromPhone: z.string(),
  toPhone: z.string(),
  maxBytes: z.number(),
});

export const MobileCpState = loose({
  /** 「允许手机连接」；关 = 只听 127.0.0.1，也没有任何可用方法 */
  enabled: z.boolean(),
  listening: z.boolean(),
  /** 正在监听的地址（关着时是 127.0.0.1:<端口>；没在监听为空） */
  address: z.string(),
  /** 本机的局域网 IPv4（关着时为空） */
  lanAddresses: z.array(z.string()),
  /** 用户在设置里填的「配对链接对外公布的地址」（空 = 自动用本机局域网 IPv4） */
  advertisedHost: z.string(),
  /**
   * 「在局域网里被发现」（mDNS，settings.json 的 `mobileCp.discoverable`；缺键 = 开）。
   * 只在「允许手机连接」开着时广告，而且广告不是凭据：新手机照样要配对链接。
   */
  discoverable: z.boolean(),
  /** 配对链接现在实际会广告的地址（用户填的那个、或本机第一个局域网 IPv4、或回环） */
  pairingHost: z.string(),
  /** `pairingHost` 对应的可达路径：局域网 / 用户自己搭的通道 / 只在本机 */
  pairingReachability: z.enum(['lan', 'tunnel', 'loopback']),
  /** 有进行中的配对链接 */
  pairingOpen: z.boolean(),
  /** 进行中的配对还剩几秒 */
  pairingSecs: z.number(),
  /** 有进行中的短码（状态里没有短码本身） */
  shortCodeOpen: z.boolean().optional().default(false),
  /** 进行中的短码还剩几秒 */
  shortCodeSecs: z.number().optional().default(0),
  /** 正在等电脑确认的手机（只有 id 与显示名；没有短码、没有令牌） */
  pendingPair: MobileCpPendingPair.nullable().optional(),
  devices: z.array(MobileCpDevice),
  /** 可选的自托管中继：设置与连接状态（默认关） */
  relay: MobileCpRelayState,
  /** 可选的推送提醒（默认关；只发到用户自己的 ntfy，正文不带会话内容） */
  push: MobileCpPushState,
  /** 文件传输落盘位置与 25 MiB 上限（旧内核可能没有这个字段） */
  fileTransfer: MobileCpFileTransfer.optional(),
});
export const MobileCpSetAllowPhoneInput = z.object({ allow: z.boolean() });
/**
 * 配对链接对外公布的地址（docs/features/mobile-control-reachability.md）：用户自己搭的通道
 * （Tailscale / Headscale / WireGuard / Cloudflare Tunnel / frp）给出的一个主机名或 IP。
 * 空字符串 = 自动用本机局域网 IPv4；不带协议、端口、路径、用户信息与通配符（内核再校验一次）。
 */
export const MobileCpSetAdvertisedHostInput = z.object({ host: z.string().max(260) });
/** 「在局域网里被发现」：只决定要不要用 mDNS 广告这个控制服务，不改变认证 */
export const MobileCpSetDiscoverableInput = z.object({ on: z.boolean() });
/**
 * 可选的自托管中继：打开时 `url` 必须是合法的 wss://（ws:// 只给本机回环测试），内核再校验一次。
 * `accessSecret`：不传 = 不改；空字符串 = 从钥匙串删掉；其他 = 存进系统钥匙串（不进 settings.json）。
 */
export const MobileCpSetRelayInput = z
  .object({
    enabled: z.boolean(),
    url: z.string().max(512),
    accessSecret: z
      .string()
      .max(256)
      .regex(/^[A-Za-z0-9._~-]*$/)
      .optional(),
  })
  .refine((v) => !v.enabled || isRelayUrl(v.url), {
    message: 'relay url must be wss://',
    path: ['url'],
  });

/**
 * 推送提醒：打开时 `url` 必须是 https://主机[:端口]/主题（http:// 只给本机回环），内核再校验一次。
 * `token`：不传 = 不改；空字符串 = 从钥匙串删掉；其他 = 存进系统钥匙串（不进 settings.json）。
 */
export const MobileCpSetPushInput = z
  .object({
    enabled: z.boolean(),
    url: z.string().max(512),
    token: z
      .string()
      .max(256)
      .regex(/^[A-Za-z0-9._~-]*$/)
      .optional(),
  })
  .refine((v) => !v.enabled || isPushUrl(v.url), {
    message: 'push url must be https://host/topic',
    path: ['url'],
  });

/** 和内核 CleanPushURL 同一条规则的前端预检：https://主机[:端口]/主题（http:// 只给本机回环） */
export function isPushUrl(raw: string): boolean {
  const s = raw.trim();
  if (!s) return false;
  let u: URL;
  try {
    u = new URL(s);
  } catch {
    return false;
  }
  if (!u.hostname || u.username || u.password || u.search || u.hash) return false;
  if (!/^\/?[A-Za-z0-9_-]{1,64}\/?$/.test(u.pathname)) return false;
  if (u.protocol === 'https:') return true;
  if (u.protocol !== 'http:') return false;
  const h = u.hostname.replace(/^\[|\]$/g, '').toLowerCase();
  return h === 'localhost' || h === '::1' || /^127\.\d+\.\d+\.\d+$/.test(h);
}

/** 和内核 CleanRelayURL 同一条规则的前端预检：wss://host[...]，或本机回环上的 ws:// */
export function isRelayUrl(raw: string): boolean {
  const s = raw.trim();
  if (!s) return false;
  let u: URL;
  try {
    u = new URL(s);
  } catch {
    return false;
  }
  if (!u.hostname || u.username || u.password || u.search || u.hash) return false;
  if (u.protocol === 'wss:') return true;
  if (u.protocol !== 'ws:') return false;
  const h = u.hostname.replace(/^\[|\]$/g, '').toLowerCase();
  return h === 'localhost' || h === '::1' || /^127\.\d+\.\d+\.\d+$/.test(h);
}
export const MobileCpDeviceIdInput = z.object({ id: z.string().min(1).max(64) });
/**
 * 配对链接（口令）：只在这一次的结果里出现，不进 State、不进事件、不进日志。
 * `qrDataUrl` 是链接编码成的 PNG / SVG data URL。
 */
export const MobileCpPairingLink = loose({
  url: z.string(),
  /** 有效期（秒） */
  expiresIn: z.number(),
  qrDataUrl: z.string().optional(),
});
/**
 * 短码（口令）：只在 `mobileCp.shortCode` 的这一次结果里出现，不进 State、不进事件、不进日志。
 * 短码本身不能授权：手机提交后，必须由电脑用户确认这台设备才会签发令牌。
 */
export const MobileCpShortCode = loose({
  /** 8 位短码，已格式化成 XXXX-XXXX */
  code: z.string(),
  /** 有效期（秒） */
  expiresIn: z.number(),
});

export const IconVariant = z.enum(['ink', 'cream', 'sunset']);
export const AppIconState = loose({
  variant: IconVariant,
  platform: z.string(),
  /** 每个变体的预览（data URL） */
  previews: z.record(z.string(), z.string()),
});

/**
 * Go 版首启从 Electron 2.0.4 的 Chromium localStorage 抽出的 `ai-chat:*` 键（#181）：
 * - `none`：没有可导入的（Node 版、全新安装、旧版本本来就没有会话）——视图可记为已完成；
 * - `ready`：`entries` 是原样的键值（值是旧 localStorage 里的 JSON 字符串），视图幂等合并进自己的存储；
 * - `failed`：抽取失败（`error` 说明原因），视图不能记为完成，下次启动再试（内核也会重新抽取）。
 */
export const ChatHistoryMigrationStatus = z.enum(['none', 'ready', 'failed']);
export const ChatHistoryMigration = loose({
  status: ChatHistoryMigrationStatus,
  entries: z.record(z.string(), z.string()),
  error: z.string().optional(),
});

/* ---- providerLink（第三方供应商链接，docs/integrations/provider-link.md）---- */

export const ProviderLinkOffer = loose({
  id: z.string(),
  stage: z.enum(['authorize', 'save', 'error']),
  source: z.enum(['link', 'issuer']),
  issuer: z.string().optional(),
  name: z.string(),
  homepage: z.string().optional(),
  urls: WireUrls,
  /** 打码后的 Key（明文只在内核里） */
  keyMasked: z.string().optional(),
  models: z.array(z.string()),
  existing: loose({ id: z.string(), name: z.string() }).optional(),
  error: z.string().optional(),
  createdAt: z.number(),
  expiresAt: z.number(),
});

export const ProviderLinkAcceptResult = loose({
  stage: z.enum(['authorize', 'save', 'error']),
  providerId: z.string().optional(),
  name: z.string().optional(),
  updated: z.boolean().optional(),
});

/** 网关的重连 / 换供应商通知（@nomi-ai/gateway 的 RetryEvent） */
export const GatewayRetrying = loose({
  client: z.string(),
  provider: z.string(),
  previous: z.string(),
  status: z.number().optional(),
  attempt: z.number(),
  waitMs: z.number().optional(),
});

/* ---- conversations（Nomi 对话的会话存储：内核 userData/conversations/，docs/features/chat.md）---- */

/** 会话 id 的字符：也是内核里的文件名，只认字母、数字、`_`、`-`，1–128 个 */
export const CONVERSATION_ID_PATTERN = /^[A-Za-z0-9_-]{1,128}$/;
/** Windows 的保留设备名（不分大小写；加了扩展名也不能当文件名） */
const WINDOWS_RESERVED_NAME = /^(?:con|prn|aux|nul|com[0-9]|lpt[0-9])$/i;
/**
 * 会话 id 能不能当文件名：视图（迁移、新建）与 Go 内核（convstore.ValidID）用同一条规则，
 * 不合法的 id 内核一律拒收（BAD_INPUT）
 */
export function isValidConversationId(id: unknown): id is string {
  return (
    typeof id === 'string' && CONVERSATION_ID_PATTERN.test(id) && !WINDOWS_RESERVED_NAME.test(id)
  );
}
/** 会话 id（规则见 isValidConversationId） */
export const ConversationId = z
  .string()
  .regex(CONVERSATION_ID_PATTERN)
  .refine((id) => !WINDOWS_RESERVED_NAME.test(id), { message: 'reserved file name' });
/** 会话元信息（视图的 ChatSession 去掉 messages）：内核只认 id，其余字段原样保存、原样返回 */
export const ConversationMetaWire = z.looseObject({ id: ConversationId });
/** 一条消息：内核不解析，原样保存 */
const ConversationMessages = z.array(opaqueObject);
/** 写会话的调用者标记：内核原样放进 `conversations.changed`，窗口据此忽略自己写的 */
const ConversationSource = z.string().max(64).optional();

export const ConversationsState = loose({
  managed: z.array(ConversationId).optional(),
  /** 按视图的顺序（新建的在末尾） */
  conversations: z.array(z.looseObject({ id: z.string() })),
  /** 第一条用户消息的预览（侧栏搜索用） */
  previews: z.record(z.string(), z.string()),
  /** 每个会话的消息条数（加载前判断有没有消息） */
  counts: z.record(z.string(), z.number().int()),
  current: z.string().optional(),
  lastNomi: z.string().optional(),
  /** 是否已从视图旧的 localStorage 导入过 */
  migrated: z.boolean(),
});
export const ConversationsMessagesInput = z.object({
  id: ConversationId,
  /** 只要最后这么多条（默认全部） */
  limit: z.number().int().positive().optional(),
});
export const ConversationsMessages = loose({
  messages: ConversationMessages,
  /** 这些消息的 JSON 大小（字节；视图的消息缓存按它算预算，不用再序列化一遍） */
  bytes: z.number().int().nonnegative().optional(),
});
export const ConversationsAppendInput = z.object({
  source: ConversationSource,
  id: ConversationId,
  messages: ConversationMessages.min(1),
  /** 追加后的元信息（标题 / 更新时间） */
  meta: ConversationMetaWire.optional(),
  preview: z.string().optional(),
  /** 每个会话最多保留的条数：超出一定余量后内核整份重写、丢掉最旧的 */
  max: z.number().int().positive().optional(),
});
export const ConversationsReplaceInput = z.object({
  source: ConversationSource,
  id: ConversationId,
  messages: ConversationMessages,
  meta: ConversationMetaWire.optional(),
  preview: z.string().optional(),
});
/** 新建或更新元信息；带 messages 时整份替换消息 */
export const ConversationsPutInput = z.object({
  source: ConversationSource,
  meta: ConversationMetaWire,
  messages: ConversationMessages.optional(),
  preview: z.string().optional(),
});
export const ConversationsDeleteInput = z.object({
  source: ConversationSource,
  id: ConversationId,
});
/** 不传 = 不变，null = 清空 */
export const ConversationsPointersInput = z.object({
  source: ConversationSource,
  current: ConversationId.nullable().optional(),
  lastNomi: ConversationId.nullable().optional(),
});
/**
 * 导入一个会话（从视图旧的 localStorage 迁移）：大会话分几次发（first 开始、final 结束），
 * final 时才进索引；索引里已有这个 id 就不覆盖（imported = false）。中途中断的下次从头再导。
 */
export const ConversationsImportInput = z.object({
  meta: ConversationMetaWire,
  messages: ConversationMessages,
  preview: z.string().optional(),
  first: z.boolean(),
  final: z.boolean(),
});
export const ConversationsImportResult = loose({ imported: z.boolean() });
export const ConversationsMarkMigratedInput = z.object({ count: z.number().int().nonnegative() });
export const ConversationExportFormat = z.enum(['md', 'json']);
export const ConversationsExportFileInput = z.object({
  defaultName: z.string().min(1).max(200),
  format: ConversationExportFormat,
  content: z.string().max(12 * 1024 * 1024),
});
export const ConversationsExportFileResult = loose({
  ok: z.boolean(),
  path: z.string().optional(),
});
export const ConversationsChanged = loose({
  source: z.string().optional(),
  /** 消息或元信息变了的会话 */
  ids: z.array(z.string()),
  /** 索引（列表 / 当前会话）变了 */
  index: z.boolean(),
});

export const HandoffDirection = z.enum(['detach', 'dock']);

/** chatWindow.detachTab：id = 视图定的标签身份（会话 + 标签键），title = 窗口标题，spec = 新窗口要打开什么（不透明 JSON） */
export const DetachTabInput = z.object({
  id: z.string().min(1).max(2048),
  title: z.string().max(200),
  spec: z.string().min(2).max(16384),
});
export const DetachTabResult = z.object({ ok: z.boolean(), focused: z.boolean() });
/** chatWindow.handoffPut：id 同 detachTab；data = 视图自己的快照（不透明 JSON，最多 8 MB） */
export const HandoffPutInput = z.object({
  id: z.string().min(1).max(2048),
  data: z
    .string()
    .min(2)
    .max(8 * 1024 * 1024),
  transferId: z.string().min(1).max(256).optional(),
  direction: HandoffDirection.optional(),
  keepUntilAck: z.boolean().optional(),
});
export const HandoffTakeInput = z.object({
  id: z.string().min(1).max(2048),
  transferId: z.string().min(1).max(256).optional(),
  direction: HandoffDirection.optional(),
});
export const DockTabInput = z.object({
  id: z.string().min(1).max(2048),
  transferId: z.string().min(1).max(256).optional(),
  requireAck: z.boolean().optional(),
});
export const DockAckInput = z.object({
  id: z.string().min(1).max(2048),
  transferId: z.string().min(1).max(256),
  ok: z.boolean(),
});
export const DockRequestEvent = z.object({
  id: z.string(),
  transferId: z.string(),
});
