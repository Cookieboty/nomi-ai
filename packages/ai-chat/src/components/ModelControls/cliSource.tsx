/**
 * Agents 标签的「模型 · 思考深度」数据适配器：原来 ModelChip 里的读取与写回原样搬到这里，
 * 界面由共用外壳（ModelEffortChip）画。
 *
 * 标签来源是第三方（docs/development/gateway.md）时，同一个按钮列**所有第三方供应商**的模型
 * （主进程 ai:harness:model-catalog 带 source: 'thirdParty'，id 是 `供应商/模型`）：顶部按供应商分标签、
 * 左侧按厂商快速筛选，第三方之间换供应商原地续接。思考深度与 Nomi 对话完全同一套
 * （services/thinkingDepth：网关按模型能力给档位、不给选「不思考」、没选过落在第二档），
 * 选的档位登记在网关的标签绑定上，由网关写进这个 CLI 发出的请求。
 * 「默认模型」= 这个 CLI 在「模型」页分配的模型（属于当前供应商时）。
 */
import {
  BUILTIN_CLI_ORDER,
  BUILTIN_MANIFESTS,
  cliCapability,
  isBuiltinCliId,
} from '@nomi-ai/cli-catalog';
import {
  BrandIcon,
  IconButton,
  Icon,
  modelBrandOf,
  t,
  type ModelProviderTab,
  type PickerModel,
  type PickerProvider,
  type SelectOption,
} from '@nomi-ai/ui';
import { IconRefresh as RefreshCw } from '@tabler/icons-react';
import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';

import { useCliAccounts } from '../../hooks/useCliAccounts';
import { accountDisplayLabel, type AccountKind } from '../../services/cliAccountClient';
import { useHasLocalLogin } from '../../services/cliLauncherClient';
import {
  codingModelChoices,
  providerOfRef,
  switchTabSource,
  tabSourceOf,
  thirdPartyRefOf as tpRefOf,
  type CodingProvider,
  type SessionModelGroup,
  type SourceSwitch,
} from '../../services/cliSource';
import { presetDisplayLabel, useDelegatePresets } from '../../services/delegateClient';
import { gatewayClient, gatewayClientAvailable } from '../../services/gatewayClient';
import {
  harnessClient,
  type BackendModelCatalog,
  type HarnessTabMeta,
  type ModelCatalogModel,
  type ReasoningEffort,
  type TabSource,
} from '../../services/harnessClient';
import type { LongContextInfo } from '../../services/longContext';
import { providerBrand, splitRef, useGatewayState } from '../../services/nomiModel';
import {
  clampThinkingLevel,
  isNativeThirdPartyModel,
  resolveThinkingLevel,
  thinkingProfileOf,
} from '../../services/thinkingDepth';
import { hasOfficialAccount } from '../../utils/cliCaps';
import { ENDPOINT_NAME } from '../../utils/endpointBadge';

import { ContextWindowSlider } from './ContextWindowSlider';
import { effortLabel, isAutoOrchestratorModel, thinkingLevelLabel } from './effortLabel';
import menuStyles from './index.module.css';
import type { EffortPageSource, ModelEffortSource, ModelPageSource } from './ModelEffortChip';

const cliFallbackBrand = (backend: string): string | undefined => {
  if (!isBuiltinCliId(backend)) return undefined;
  const m = BUILTIN_MANIFESTS[backend];
  return m.branding?.modelBrand ?? m.icon;
};

/** 官方来源标签的模型页里，CLI 自己那一页的标签 id（不会和网关供应商 id 撞上） */
const OWN_TAB = '__cli';
/** 模型页里的特殊选项（值不含 `/`，与 `供应商/模型` 区分）：当前模型不在目录里 / 切换来源的第 n 项 */
const CUSTOM = '__custom';
const SWITCH = 'switch:';
/** 第三方模型名去掉厂商前缀（anthropic/claude-fable-5 → claude-fable-5）：左侧已有厂商筛选与分组标题 */
const shortName = (s: string) => s.slice(s.lastIndexOf('/') + 1);

/** 有官方账号的 agent（清单 officialAccount） */
const ACCOUNT_KINDS = BUILTIN_CLI_ORDER.filter((id): id is AccountKind =>
  cliCapability(id, 'officialAccount'),
);

/**
 * 没有文档化思考深度控制的后端（Gemini ACP / dsh）：
 * 不暴露可操作的档位 UI，避免假装可调。
 */
const NO_REASONING_BACKENDS = new Set(['gemini', 'dsh']);

/** 档位由浅到深的顺序（只用于排序 CLI 返回的值，不代表某个模型支持哪些） */
const EFFORT_ORDER: ReasoningEffort[] = [
  'minimal',
  'low',
  'medium',
  'high',
  'xhigh',
  'max',
  'ultra',
];

/** 主进程返回的目录做结构校验：无效 / 空后端一律当作「不支持」 */
export function validCatalog(c: unknown): BackendModelCatalog | null {
  if (!c || typeof c !== 'object') return null;
  const cat = c as Partial<BackendModelCatalog>;
  if (typeof cat.backend !== 'string' || !Array.isArray(cat.models)) return null;
  const okModel = (m: unknown) =>
    !!m &&
    typeof (m as ModelCatalogModel).id === 'string' &&
    Array.isArray((m as ModelCatalogModel).efforts);
  if (!cat.models.every(okModel)) return null;
  if (cat.defaultModel && !okModel(cat.defaultModel)) return null;
  return { ...cat, defaultModel: cat.defaultModel ?? null } as BackendModelCatalog;
}

function catalogSourceArg(source: TabSource): 'local' | 'thirdParty' | undefined {
  return source === 'local' || source === 'thirdParty' ? source : undefined;
}

/** 向主进程要目录（官方：主进程从 CLI 读取并缓存；第三方：网关的模型）；IPC 本身失败当作不支持 */
function fetchCatalog(
  backend: string,
  refresh: boolean,
  source: TabSource,
): Promise<BackendModelCatalog | null> {
  const src = catalogSourceArg(source);
  const opts = {
    ...(refresh ? { refresh } : {}),
    ...(src ? { source: src } : {}),
  };
  return harnessClient
    .modelCatalog(backend as HarnessTabMeta['backend'], opts)
    .then(validCatalog)
    .catch(() => null);
}

/**
 * 某个后端的模型目录。catalog：undefined = 还在读；null = 该后端不支持切换（按钮整体不渲染）。
 * refresh 让主进程重新读；重读失败时保留原目录。第三方来源在网关的供应商 / 模型变化时自动重读。
 */
export function useCatalog(backend: string, source: TabSource) {
  // 目录按「后端 + 来源」存放：换了来源（官方 / 第三方）旧目录自动作废，回到「还在读」
  const key = `${backend}|${source}`;
  const src = catalogSourceArg(source);
  const memCached = harnessClient.cachedModelCatalog(
    backend as HarnessTabMeta['backend'],
    src ? { source: src } : {},
  );
  const cached = memCached === undefined ? undefined : validCatalog(memCached);
  const activeKeyRef = useRef(key);
  activeKeyRef.current = key;
  const refreshSeqRef = useRef(0);
  const [st, setSt] = useState<{ key: string; catalog: BackendModelCatalog | null } | null>(null);
  const catalog = st?.key === key ? st.catalog : cached;
  const [refreshing, setRefreshing] = useState(false);
  useEffect(() => {
    let alive = true;
    setRefreshing(false);
    const load = () =>
      void fetchCatalog(backend, false, source).then((c) => {
        if (alive) setSt({ key: `${backend}|${source}`, catalog: c });
      });
    load();
    const off =
      source === 'thirdParty' && gatewayClientAvailable()
        ? gatewayClient.onChanged(load)
        : () => undefined;
    return () => {
      alive = false;
      refreshSeqRef.current++;
      off();
    };
  }, [backend, source]);
  const refresh = () => {
    const reqKey = key;
    const seq = ++refreshSeqRef.current;
    setRefreshing(true);
    void fetchCatalog(backend, true, source).then((c) => {
      if (activeKeyRef.current !== reqKey || refreshSeqRef.current !== seq) return;
      if (c) setSt({ key: reqKey, catalog: c });
      setRefreshing(false);
    });
  };
  return { catalog, refreshing, refresh };
}

/** 目录里所有模型档位的并集（自定义的未知模型 / CLI 没告诉我们默认模型时用） */
function catalogEfforts(catalog: BackendModelCatalog): ReasoningEffort[] {
  const set = new Set(catalog.models.flatMap((m) => m.efforts));
  return EFFORT_ORDER.filter((e) => set.has(e));
}

export interface CliChipInput {
  tab: HarnessTabMeta;
  catalog: BackendModelCatalog;
  refreshing: boolean;
  onRefresh: () => void;
  /** 浮层是否打开（账号列表只在打开时读） */
  open: boolean;
  long?: LongContextInfo | null;
  sessionRef?: string | null;
  groups?: SessionModelGroup[] | null;
  sourceSwitch?: SourceSwitch | null;
  providerTabs?: ModelProviderTab[] | null;
  switchProviders?: CodingProvider[] | null;
  defaultProviderId?: string | null;
  modelMeta?: ReadonlyMap<string, PickerModel> | null;
  hasLocalLogin?: boolean;
  onTabUpdated?: (tab: HarnessTabMeta) => void;
}

/** agent 标签的数据适配器：读 tab / 目录 / 网关，写 harnessClient */
export function useCliModelEffortSource({
  tab,
  catalog,
  refreshing,
  onRefresh,
  open,
  long = null,
  sessionRef = null,
  sourceSwitch = null,
  providerTabs: thirdPartyTabs = null,
  switchProviders = null,
  defaultProviderId = null,
  modelMeta = null,
  hasLocalLogin: hasLocalLoginProp,
  onTabUpdated,
}: CliChipInput): ModelEffortSource {
  const tabSource = tabSourceOf(tab);
  const presets = useDelegatePresets(open);
  const hookLocalLogin = useHasLocalLogin(hasLocalLoginProp === undefined ? tab.backend : null);
  const hasLocalLogin = hasLocalLoginProp ?? hookLocalLogin;
  const [note, setNote] = useState<string | null>(null);

  const current = tab.modelOverride?.trim() || sessionRef || null;
  const backendName = ENDPOINT_NAME[tab.backend as keyof typeof ENDPOINT_NAME];
  // 官方来源 + 网关里有供应商：第一个标签是 CLI 自己的模型，其余是网关供应商（与 Nomi 的选择器同形）
  const officialTabs = useMemo<ModelProviderTab[] | null>(
    () =>
      switchProviders?.length && tabSourceOf(tab) !== 'thirdParty'
        ? [
            { id: OWN_TAB, name: backendName || tab.backend },
            ...switchProviders.map((p) => ({
              id: p.id,
              name: p.name,
              ...(p.id === defaultProviderId
                ? { hint: t('ui.models.default-provider-named', p.name) }
                : {}),
            })),
          ]
        : null,
    [switchProviders, tab, backendName, defaultProviderId],
  );
  const thirdParty = tabSourceOf(tab) === 'thirdParty';
  const gateway = useGatewayState();
  const provider = useMemo(
    () =>
      catalog.provider ??
      (thirdParty ? { id: 'gateway', name: t('ui.models.third-party-models') } : null),
    [catalog.provider, thirdParty],
  );
  const currentModel = useMemo(
    () => catalog.models.find((m) => m.id === current) ?? null,
    [catalog, current],
  );
  // 档位所依据的模型：选了模型用它；没选用 CLI 告诉我们的默认模型
  const info = current ? currentModel : catalog.defaultModel;
  // 第三方来源：档位来自网关的模型能力（与 Nomi 对话同一个 thinkingProfileOf），不看 CLI 自己的目录
  const thirdPartyRef = thirdParty
    ? (current ?? catalog.defaultModel?.id ?? tpRefOf(tab, tab.backend, gateway))
    : null;
  const thirdPartyProfile = useMemo(
    () => (thirdPartyRef ? thinkingProfileOf(gateway, thirdPartyRef) : null),
    [gateway, thirdPartyRef],
  );
  // Gemini / dsh：没有文档化的思考深度控制，整后端禁用；其余看 CLI 是否声明该模型支持
  // （第三方来源不经 CLI 的参数，由网关写进请求，后端本身有没有档位参数无关）
  const backendBlocksEffort = !thirdParty && NO_REASONING_BACKENDS.has(tab.backend);
  const noReasoning = thirdParty
    ? !thirdPartyProfile
    : backendBlocksEffort || (!!info && !info.reasoning);
  // 官方：档位全部来自 CLI：模型自己的 > 目录并集（自定义的未知模型 / 默认模型未知）
  const storedEffort = (tab.reasoningEffort ?? null) as ReasoningEffort | null;
  const unionEfforts = thirdParty || info?.efforts.length ? [] : catalogEfforts(catalog);
  const effectiveUnion =
    unionEfforts.length > 0 && storedEffort && !unionEfforts.includes(storedEffort)
      ? EFFORT_ORDER.filter((e) => unionEfforts.includes(e) || e === storedEffort)
      : unionEfforts;
  const levels: ReasoningEffort[] = noReasoning
    ? []
    : thirdParty
      ? (thirdPartyProfile!.levels as ReasoningEffort[])
      : info?.efforts.length
        ? info.efforts
        : effectiveUnion;
  const reasoningSupported = levels.length > 0;
  const hasReliableEfforts = thirdParty || Boolean(info?.efforts.length);
  const effort =
    reasoningSupported && storedEffort
      ? hasReliableEfforts
        ? ((clampThinkingLevel(storedEffort, levels) ?? null) as ReasoningEffort | null)
        : storedEffort
      : null;
  const nativeThirdParty =
    thirdParty && isNativeThirdPartyModel(tab.backend, gateway, thirdPartyRef);
  // null 表示沿用默认：官方模式与第三方同协议原生模型默认留给 CLI 决定，其余第三方模型落在第二档。
  const defaultEffort = thirdParty
    ? nativeThirdParty
      ? null
      : ((resolveThinkingLevel(undefined, thirdPartyProfile) ?? null) as ReasoningEffort | null)
    : reasoningSupported && info?.defaultEffort && levels.includes(info.defaultEffort)
      ? info.defaultEffort
      : null;

  const needsThirdPartyPick = thirdParty && !current && !catalog.defaultModel;
  const officialNeedsPick =
    !thirdParty &&
    !current &&
    !catalog.defaultModel &&
    catalog.models.length === 0 &&
    !!catalog.error &&
    !!officialTabs;
  const needsModelPick = needsThirdPartyPick || officialNeedsPick;

  const defaultLabel = catalog.defaultModel?.label ?? catalog.defaultModel?.id;
  // 没选模型时显示 CLI 默认用的那个模型名（浮层里再标「默认」）
  // 第三方供应商单独成行；按钮和「模型」行只显示模型名；待选模型态显示「选择模型」。
  const selectedModel = current ? currentModel : catalog.defaultModel;
  const selectedLabel = selectedModel?.label;
  const providerPrefix = selectedLabel?.indexOf(' / ') ?? -1;
  const modelLabel = needsModelPick
    ? t('ui.models.choose-a-model')
    : thirdParty && selectedModel
      ? providerPrefix >= 0
        ? selectedLabel!.slice(providerPrefix + 3)
        : (selectedLabel ?? splitRef(selectedModel.id)?.model ?? selectedModel.id)
      : (selectedLabel ?? current ?? defaultLabel ?? t('ui.providers-schedule.default-model'));
  // 没有显式覆盖时也显示 CLI 的实际默认档位，让底部按钮直接反映当前设置。
  const chipEffort = needsModelPick ? null : (effort ?? defaultEffort);
  const shortLabel = chipEffort
    ? `${modelLabel} · ${thirdParty ? thinkingLevelLabel(chipEffort) : effortLabel(chipEffort)}`
    : modelLabel;
  // 按钮上的图标：认得出模型厂商或底座/供应商品牌就用它的图标，否则通用芯片图标
  const fallbackBrand = cliFallbackBrand(tab.backend);
  const chipModelId = current ?? catalog.defaultModel?.id ?? null;
  const chipBrand = chipModelId
    ? modelBrandOf(
        chipModelId,
        thirdParty ? providerBrand(gateway, providerOfRef(chipModelId)) : fallbackBrand,
        selectedModel?.label,
      )
    : !thirdParty
      ? fallbackBrand
      : undefined;
  // 模型列表从哪来：官方账号是 CLI 自己，第三方是网关
  const sourceName = provider?.name || backendName;
  // 官方来源的标签可以单独选官方账号（多个账号并行）
  const accountKind =
    tabSource === 'official' && ACCOUNT_KINDS.includes(tab.backend as AccountKind)
      ? (tab.backend as AccountKind)
      : null;
  // 第三方或本机标签也可能切回官方账号：打开浮层时读账号列表
  const listKind = ACCOUNT_KINDS.includes(tab.backend as AccountKind)
    ? (tab.backend as AccountKind)
    : null;
  const { accounts, ready: accountsReady } = useCliAccounts(open ? listKind : null);
  const loggedInAccounts = useMemo(() => accounts.filter((a) => a.loggedIn), [accounts]);
  const defaultAccount = useMemo(
    () => loggedInAccounts.find((a) => a.active) ?? accounts.find((a) => a.active),
    [loggedInAccounts, accounts],
  );
  const pinnedAccount = tab.accountId ? accounts.find((a) => a.id === tab.accountId) : undefined;
  const accountLabel = tab.accountId
    ? pinnedAccount
      ? accountDisplayLabel(pinnedAccount)
      : t('ui.models.removed-account')
    : defaultAccount
      ? accountDisplayLabel(defaultAccount)
      : t('ui.chat-settings.official-accounts');

  useEffect(() => {
    if (!note) return;
    const id = setTimeout(() => setNote(null), 5000);
    return () => clearTimeout(id);
  }, [note]);

  const run = async (fn: () => Promise<unknown>) => {
    setNote(null);
    try {
      const res = await fn();
      if (res && typeof res === 'object' && 'id' in res) {
        onTabUpdated?.(res as HarnessTabMeta);
      }
    } catch (e) {
      setNote(e instanceof Error ? e.message : String(e));
    }
  };

  /**
   * 模型页用共享的 ModelPicker（与 Nomi 对话的模型下拉同一个组件）：
   * - 第三方：目录里每个供应商一个标签（模型 id 是 `供应商/模型`），左侧按厂商筛选；
   * - 官方：CLI 自己的模型放在 OWN_TAB 下；网关里有能给 agent 用的供应商时，每个供应商再一个标签。
   * toCatalog：选择器里的值 → 目录里的模型 id（官方 CLI 自己的模型）或网关的 `供应商/模型`
   */
  const { pickerList, toCatalog } = useMemo(() => {
    const toCatalog = new Map<string, string>();
    const meta = (ref: string) => modelMeta?.get(ref);
    if (thirdParty) {
      // 网关给出了两个以上供应商才分标签；否则整份目录是一个供应商（模型 id 照原样，可能带厂商前缀）
      const split = (thirdPartyTabs?.length ?? 0) > 1;
      const one = provider?.id ?? 'gateway';
      const byPid = new Map<string, PickerModel[]>();
      for (const m of catalog.models) {
        const pid = (split && providerOfRef(m.id)) || one;
        const id = split && providerOfRef(m.id) ? m.id.slice(pid.length + 1) : m.id;
        const g = meta(m.id);
        toCatalog.set(`${pid}/${id}`, m.id);
        if (!byPid.has(pid)) byPid.set(pid, []);
        byPid.get(pid)!.push({
          ...g,
          id,
          label: m.label ?? g?.label,
          reasoning: g?.reasoning ?? m.reasoning,
        });
      }
      const named = new Map((thirdPartyTabs ?? []).map((p) => [p.id, p]));
      const pickerList: PickerProvider[] = [...byPid].map(([pid, models]) => ({
        id: pid,
        name: named.get(pid)?.name ?? provider?.name ?? pid,
        brand: providerBrand(gateway, pid),
        ...(named.get(pid)?.hint ? { hint: named.get(pid)!.hint } : {}),
        models,
      }));
      // 标签顺序跟随网关里供应商的顺序
      const order = new Map((thirdPartyTabs ?? []).map((p, i) => [p.id, i]));
      pickerList.sort((a, b) => (order.get(a.id) ?? 1e9) - (order.get(b.id) ?? 1e9));
      return { pickerList, toCatalog };
    }
    const own: PickerProvider = {
      id: OWN_TAB,
      name: backendName || tab.backend,
      brand: fallbackBrand,
      // 官方目录都是同一家：不按厂商筛
      vendors: false,
      models: catalog.models.map((m) => {
        toCatalog.set(`${OWN_TAB}/${m.id}`, m.id);
        return { id: m.id, label: m.label, reasoning: m.reasoning };
      }),
    };
    if (!officialTabs) return { pickerList: [own], toCatalog };
    const others: PickerProvider[] = (switchProviders ?? []).map((p) => ({
      id: p.id,
      name: p.name,
      brand: providerBrand(gateway, p.id),
      ...(p.id === defaultProviderId
        ? { hint: t('ui.models.default-provider-named', p.name) }
        : {}),
      models: p.models.map((m) => {
        toCatalog.set(m.ref, m.ref);
        return { ...meta(m.ref), id: m.model };
      }),
    }));
    return { pickerList: [own, ...others], toCatalog };
  }, [
    thirdParty,
    catalog,
    provider,
    thirdPartyTabs,
    modelMeta,
    backendName,
    tab.backend,
    fallbackBrand,
    officialTabs,
    switchProviders,
    defaultProviderId,
    gateway,
  ]);
  const catalogRef = useMemo(() => new Map([...toCatalog].map(([v, id]) => [id, v])), [toCatalog]);
  const pickerValue = current ? (currentModel ? (catalogRef.get(current) ?? null) : CUSTOM) : null;

  // 官方来源已经按供应商分标签列出网关模型时，不再另列「默认供应商」一组
  const switchItems = useMemo(
    () =>
      sourceSwitch && !(officialTabs && sourceSwitch.target === 'thirdParty')
        ? sourceSwitch.items
        : [],
    [sourceSwitch, officialTabs],
  );
  const defaultBrand = catalog.defaultModel
    ? modelBrandOf(
        catalog.defaultModel.id,
        thirdParty ? providerBrand(gateway, providerOfRef(catalog.defaultModel.id)) : fallbackBrand,
        catalog.defaultModel.label,
      )
    : !thirdParty
      ? fallbackBrand
      : undefined;
  const extraOptions = useMemo<SelectOption[]>(
    () => [
      // 聊过的第三方会话，或第三方未配置默认模型时：不列「默认模型」，以免点回空态
      ...(!sessionRef && !(thirdParty && !catalog.defaultModel)
        ? [
            {
              value: '',
              label: t('ui.providers-schedule.default-model'),
              description:
                (defaultLabel && thirdParty ? shortName(defaultLabel) : defaultLabel) ?? sourceName,
              hint: t('ui.chat-settings.follows-s-own-choice', sourceName),
              ...(defaultBrand
                ? {
                    icon: (
                      <BrandIcon
                        brand={defaultBrand}
                        name={defaultLabel ?? sourceName}
                        size={16}
                        inline
                      />
                    ),
                  }
                : {}),
              testId: 'model-default',
            },
          ]
        : []),
      ...(current && !currentModel
        ? [
            {
              value: CUSTOM,
              label: current,
              description: t('ui.providers-schedule.custom'),
              testId: 'model-current-custom',
            },
          ]
        : []),
    ],
    [
      sessionRef,
      defaultLabel,
      defaultBrand,
      thirdParty,
      catalog.defaultModel,
      sourceName,
      current,
      currentModel,
    ],
  );
  const tailOptions = useMemo<SelectOption[]>(
    () =>
      switchItems.map((i, n) => ({
        value: `${SWITCH}${n}`,
        label: i.label,
        group: sourceSwitch!.title,
        ...(sourceSwitch!.target === 'official' && defaultAccount
          ? { description: defaultAccount.label }
          : {}),
        testId: `model-switch-${i.id}`,
      })),
    [switchItems, sourceSwitch, defaultAccount],
  );
  const optionTestId = useCallback((v: string) => `model-${toCatalog.get(v) ?? v}`, [toCatalog]);

  /**
   * 切到默认来源（主进程 setTabSource）：官方 → 第三方在原会话上续接；第三方 → 官方时第三方的推理内容
   * 不能发给官方接口，CLI 换一个会话、带上现在的对话作前文（标签和对话都不变，已有对话时先确认）
   */
  const pickSource = (item: SourceSwitch['items'][number]) => {
    if (!sourceSwitch) return;
    void run(() =>
      switchTabSource(tab, sourceSwitch.target, {
        model: item.model,
        hasMessages: !!tab.cliSessionId || (tab.carriedMessages ?? 0) > 0,
      }),
    );
  };

  const pickAccount = (id: string | null) => {
    if ((tab.accountId ?? null) === id) return;
    void run(() => harnessClient.setTabAccount(tab.id, id));
  };

  /** 官方来源停在网关供应商上选了模型 = 把标签切到第三方并用这个模型（原地续接，同「切到默认来源」） */
  const pickSwitchModel = (ref: string) => {
    void run(() =>
      switchTabSource(tab, 'thirdParty', {
        model: ref,
        hasMessages: !!tab.cliSessionId || (tab.carriedMessages ?? 0) > 0,
      }),
    );
  };

  /** 选完模型回到滑杆页，接着调档位（与 Codex 一致的「一次选完」） */
  const pickModel = (model: string) => {
    if (model === (current ?? '')) return;
    void run(() => harnessClient.setTabModel(tab.id, model, { expectSource: tabSourceOf(tab) }));
  };

  const pickEffort = (e: ReasoningEffort | null) => {
    // 点击 CLI 默认所在的档位不应把“沿用默认”变成显式覆盖。
    if (e === effort || (effort === null && e === defaultEffort)) return;
    void run(() => harnessClient.setTabEffort(tab.id, e));
  };

  /** 调节上下文窗口大小；传 null 恢复跟随模型默认 */
  const pickLong = (nextTokens: number | null) => {
    if (!long) return;
    if (nextTokens === null) {
      if (long.explicitTokens === undefined && long.on === long.modelDefault) return;
      void run(() => harnessClient.setTabLongContext(tab.id, null, null));
      return;
    }
    const nextOn = long.hasLongTier ? nextTokens > long.standard : false;
    if (nextTokens === long.defaultTokens && nextOn === long.modelDefault) {
      void run(() => harnessClient.setTabLongContext(tab.id, null, null));
      return;
    }
    void run(() => harnessClient.setTabLongContext(tab.id, nextOn, nextTokens));
  };

  /** 第三方模型选完：能调思考深度就回到档位页接着调（与 Nomi 对话的「一次选完」一致），否则收起浮层 */
  const afterThirdPartyPick = (ref: string | null): 'effort' | 'close' =>
    ref && thinkingProfileOf(gateway, ref) ? 'effort' : 'close';

  const onPick = (v: string): 'effort' | 'close' => {
    if (thirdParty) {
      if (v === '') {
        pickModel('');
        return afterThirdPartyPick(catalog.defaultModel?.id ?? null);
      }
      if (v === CUSTOM) {
        pickModel(current ?? '');
        return afterThirdPartyPick(current);
      }
      if (v.startsWith(SWITCH)) {
        const item = switchItems[Number(v.slice(SWITCH.length))];
        if (item) pickSource(item);
        return 'close';
      }
      const id = toCatalog.get(v);
      if (id === undefined) return 'close';
      pickModel(id);
      return afterThirdPartyPick(id);
    }
    if (v === '') pickModel('');
    else if (v === CUSTOM) pickModel(current ?? '');
    else if (v.startsWith(SWITCH)) {
      const item = switchItems[Number(v.slice(SWITCH.length))];
      if (item) pickSource(item);
      return 'close';
    } else {
      const id = toCatalog.get(v);
      if (id === undefined) return provider ? 'close' : 'effort';
      if (officialTabs && !v.startsWith(`${OWN_TAB}/`)) {
        pickSwitchModel(id);
        return 'close';
      }
      pickModel(id);
    }
    // 第三方来源（直接列模型、没有档位页）：选完收起浮层
    return provider ? 'close' : 'effort';
  };

  const refreshButton = (
    <IconButton
      size="sm"
      data-testid="model-refresh"
      disabled={refreshing}
      label={t('ui.chat-settings.reload-the-model-list-from', sourceName)}
      onClick={onRefresh}
      icon={
        <span className={refreshing ? menuStyles.spin : undefined}>
          <Icon icon={RefreshCw} size={13} />
        </span>
      }
    />
  );
  // 模型页的提示（读不到目录的原因）：放在选择器顶部
  const catalogNotice = catalog.error ?? catalog.refreshError;
  const pickerNotice = catalogNotice ? (
    <div className="cd-model-picker__notice" role="status" data-testid="model-error">
      {t('ui.chat-settings.couldn-t-read-the-model-list-from', sourceName, catalogNotice)}
    </div>
  ) : null;

  const hasProvider = !!provider;

  const effortPage: EffortPageSource = {
    supported: reasoningSupported,
    lockedAuto:
      !thirdParty && !reasoningSupported && isAutoOrchestratorModel(selectedModel?.id ?? current),
    levels,
    value: chipEffort,
    explicit: !!effort,
    defaultUnknownNote:
      (!thirdParty || nativeThirdParty) && !effort && !defaultEffort
        ? t('ui.chat-settings.effort-default-set-by-cli', backendName || tab.backend)
        : null,
    onCommit: (e) => pickEffort(e as ReasoningEffort | null),
    onRestore: () => pickEffort(null),
  };

  /** 只有模型页（第三方模型不能调思考深度时）；否则和 Nomi 对话一样是「模型 · 思考深度」 */
  const modelOnly = provider && !(thirdParty && reasoningSupported) ? provider : null;

  const supportsOfficial = hasOfficialAccount(tab.backend);
  const tpChoices = useMemo(() => codingModelChoices(gateway), [gateway]);
  const visibleSources = useMemo(() => {
    if (!supportsOfficial) return [];
    const list: Array<{ id: TabSource; label: string; disabled: boolean }> = [];
    if (hasLocalLogin || tabSource === 'local') {
      list.push({ id: 'local', label: t('ui.foundation.local'), disabled: false });
    }
    if (!accountsReady || loggedInAccounts.length > 0 || tabSource === 'official') {
      list.push({
        id: 'official',
        label: t('ui.chat-settings.official-accounts'),
        disabled: false,
      });
    }
    if (tpChoices.length > 0 || tabSource === 'thirdParty') {
      list.push({
        id: 'thirdParty',
        label: t('ui.cli-monitor.third-party'),
        disabled: tpChoices.length === 0,
      });
    }
    return list;
  }, [
    supportsOfficial,
    hasLocalLogin,
    accountsReady,
    loggedInAccounts.length,
    tpChoices.length,
    tabSource,
  ]);
  const showSourceTabs = visibleSources.length >= 2;

  const cliPresets = useMemo(
    () =>
      presets.filter((p) => {
        if (p.cli !== tab.backend) return false;
        if (p.source === 'local' && !hasLocalLogin && tabSource !== 'local') return false;
        if (
          p.source === 'official' &&
          accountsReady &&
          loggedInAccounts.length === 0 &&
          tabSource !== 'official'
        ) {
          return false;
        }
        return true;
      }),
    [presets, tab.backend, hasLocalLogin, accountsReady, loggedInAccounts.length, tabSource],
  );
  const topBar =
    showSourceTabs || cliPresets.length > 0 ? (
      <div className={menuStyles.topBar}>
        {showSourceTabs && (
          <div className={menuStyles.sourceTabs} data-testid="model-source-tabs">
            {visibleSources.map((src) => {
              const active = tabSource === src.id;
              return (
                <button
                  key={src.id}
                  type="button"
                  className={menuStyles.sourceTab}
                  aria-pressed={active}
                  disabled={src.disabled}
                  data-testid={`model-source-${src.id}`}
                  onClick={() => {
                    if (active) return;
                    const model =
                      src.id === 'thirdParty'
                        ? (tpRefOf(tab, tab.backend, gateway) ?? tpChoices[0]?.ref)
                        : undefined;
                    void run(() =>
                      switchTabSource(tab, src.id, {
                        model,
                        hasMessages: !!tab.cliSessionId || (tab.carriedMessages ?? 0) > 0,
                      }),
                    );
                  }}
                >
                  {src.label}
                </button>
              );
            })}
          </div>
        )}
        {cliPresets.length > 0 && (
          <div
            className={menuStyles.presetRow}
            data-testid="model-preset-pills"
            aria-label={t('ui.models.quick-switch-preset')}
          >
            <span className={menuStyles.topSectionLabel}>{t('ui.models.quick-switch-preset')}</span>
            {cliPresets.map((p) => {
              const activeModel = thirdParty ? thirdPartyRef : (tab.modelOverride ?? null);
              const samePreset =
                p.source === tabSource &&
                (p.model ?? null) === (activeModel ?? null) &&
                (p.source !== 'official' || (p.accountId ?? null) === (tab.accountId ?? null)) &&
                (!p.reasoningEffort || p.reasoningEffort === effort);
              return (
                <button
                  key={p.id}
                  type="button"
                  className={menuStyles.presetPill}
                  aria-pressed={samePreset}
                  data-testid={`model-preset-pill-${p.id}`}
                  onClick={() => {
                    const hasMessages = !!tab.cliSessionId || (tab.carriedMessages ?? 0) > 0;
                    void run(async () => {
                      let latest: HarnessTabMeta | null = null;
                      if (p.source !== tabSource) {
                        const switched = await switchTabSource(tab, p.source, {
                          model: p.model ?? undefined,
                          accountId: p.source === 'official' ? (p.accountId ?? null) : null,
                          hasMessages,
                        });
                        if (!switched) return null;
                        latest = switched;
                      } else {
                        if (
                          p.source === 'official' &&
                          (p.accountId ?? null) !== (tab.accountId ?? null)
                        ) {
                          latest = await harnessClient.setTabAccount(tab.id, p.accountId ?? null);
                        }
                        if ((p.model ?? '') !== (tab.modelOverride ?? '')) {
                          latest = await harnessClient.setTabModel(tab.id, p.model ?? '', {
                            expectSource: p.source,
                          });
                        }
                      }
                      if (p.reasoningEffort) {
                        latest = await harnessClient.setTabEffort(tab.id, p.reasoningEffort);
                      }
                      return latest;
                    });
                  }}
                >
                  {presetDisplayLabel(p)}
                </button>
              );
            })}
          </div>
        )}
      </div>
    ) : undefined;

  const modelPage: ModelPageSource = {
    providers: pickerList,
    value: pickerValue,
    extraOptions,
    tailOptions,
    notice: pickerNotice,
    headerEnd: hasProvider || officialTabs ? refreshButton : undefined,
    backEnd: !officialTabs ? refreshButton : undefined,
    // 第三方模型能调思考深度时和 Nomi 对话一样有「‹ 模型」返回行（回到档位页）
    showBack: !hasProvider || (thirdParty && reasoningSupported),
    footer: long ? <LongContextRow long={long} onPick={pickLong} /> : null,
    focusProvider: thirdParty
      ? (providerOfRef(current ?? catalog.defaultModel?.id) ?? thirdPartyTabs?.[0]?.id ?? undefined)
      : officialNeedsPick
        ? (defaultProviderId ?? switchProviders?.[0]?.id ?? OWN_TAB)
        : OWN_TAB,
    purpose: 'coding',
    optionTestId,
    onPick,
    wide: thirdParty || !!officialTabs,
  };

  return {
    label: shortLabel,
    muted: needsModelPick || (!current && !chipEffort),
    brand: chipBrand,
    ariaLabel: modelOnly
      ? t('ui.chat-settings.model', modelOnly.name, shortLabel)
      : t('ui.chat-settings.model-and-reasoning-effort', shortLabel),
    menuLabel: modelOnly
      ? t('ui.foundation.model')
      : t('ui.chat-settings.model-and-reasoning-effort-label'),
    note,
    longBadge: !!long?.on,
    longContext: long
      ? {
          standard: long.standard,
          full: long.full,
          defaultTokens: long.defaultTokens,
          currentTokens: long.tokens,
          tokens: long.explicitTokens ?? null,
          overridden: long.explicitTokens !== undefined || long.on !== long.modelDefault,
          on: long.on,
          hasLongTier: long.hasLongTier,
          note: long.priceNote,
          hint: t('ui.models.switching-restarts-this-tab-s-assistant'),
          onChange: pickLong,
        }
      : null,
    // 第三方：能调档位时和 Nomi 对话一样先停在档位页；不能调或尚未选模型时直接列模型
    initialView: modelOnly || needsModelPick ? 'model' : 'effort',
    menuCommandView: 'model',
    menuKey: tab.id,
    topBar,
    effort: effortPage,
    model: modelPage,
    account:
      accountKind && loggedInAccounts.length > 1
        ? {
            title: t('ui.chat-settings.official-accounts'),
            rowLabel: t('ui.models.account'),
            rowValue: accountLabel,
            rowAriaLabel: t('ui.models.switch-official-account', accountLabel),
            value:
              (tab.accountId && loggedInAccounts.some((a) => a.id === tab.accountId)
                ? tab.accountId
                : defaultAccount?.id) ?? '',
            options: loggedInAccounts.map((a) => {
              const display = accountDisplayLabel(a);
              return {
                value: a.id,
                label: display,
                description: a.identity?.plan ?? '',
                hint: [a.identity?.name, a.identity?.email].find(
                  (x) => x && x.trim().toLowerCase() !== display.toLowerCase(),
                ),
                testId: `account-${a.id}`,
              };
            }),
            onChange: pickAccount,
          }
        : null,
    modelIcon: chipBrand ? (
      <BrandIcon brand={chipBrand} name={modelLabel} size={15} inline />
    ) : null,
    modelLabel,
    modelRowAria: t('ui.chat-settings.switch-model', modelLabel),
  };
}

/** 长上下文与上下文窗口上限滑杆 */
const LongContextRow: React.FC<{
  long: LongContextInfo;
  onPick: (nextTokens: number | null) => void;
}> = ({ long, onPick }) => (
  <div className={menuStyles.contextBar}>
    <ContextWindowSlider
      mode="session"
      standard={long.standard}
      max={long.full}
      defaultTokens={long.defaultTokens}
      currentTokens={long.tokens}
      value={long.explicitTokens ?? null}
      overridden={long.explicitTokens !== undefined || long.on !== long.modelDefault}
      hasLongTier={long.hasLongTier}
      priceNote={long.priceNote}
      testIdPrefix="long-context"
      onChange={onPick}
    />
  </div>
);
