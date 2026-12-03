/**
 * 发送钮旁竖向迷你硼硅玻璃试管液位计 + 百分比胶囊（替代圆环 + 侧栏左下角端卡片）：
 * - 空会话（0 条消息）也常驻展示 0% 空试管，点击即可随时展开查询任意底座/CLI 模型额度；
 * - 兼容悬停预览上下文与点击锁定展开双区浮窗（点击外部或 Esc 收起）。
 */
import { formatContext, t } from '@nomi-ai/ui';
import React, { useContext, useEffect, useMemo, useRef, useState } from 'react';

import { AiChatStoreContext } from '../../contexts/aiChatStore';
import { useHarnessTabsCore } from '../../contexts/HarnessTabsContext';
import { useManagedRuntime } from '../../contexts/ManagedRuntimeContext';
import { isQuotaTool } from '../../hooks/useToolQuota';
import { api, hasTransport } from '../../services/api';
import { tabSourceOf } from '../../services/cliSource';
import {
  CONVERSATIONS_CHANGED_EVENT,
  notifyConversationsChanged,
  type ConversationStore,
} from '../../services/conversationStore';
import { gatewayClient, type GatewayState } from '../../services/gatewayClient';
import { harnessClient, type HarnessTabMeta } from '../../services/harnessClient';
import {
  injectedWindowFor,
  injectedWindowForRef,
  LONG_CONTEXT_HINT_RATIO,
  longContextChoiceFor,
  longContextFor,
  longContextForRef,
  longContextTokensFor,
  reportedMatchesInjected,
} from '../../services/longContext';
import { updateManagedConversationMeta } from '../../services/managedMainChat';
import { normalizeSwitchBackend } from '../../services/modelSwitchTip';
import { nomiMainRef, useGatewayState } from '../../services/nomiModel';
import {
  contextWindowFor,
  estimateContext,
  explicitBackendOfMessage,
  fitContextWindow,
  formatTokens,
  reportedContextWindow,
} from '../../slash/tokens';
import type { ConversationBackend } from '../../types/chat';
import type { ConvMessage } from '../../types/conversation';
import type { IPCClient } from '../../types/ipc';

import { ContextQuotaPopover } from './ContextQuotaPopover';
import styles from './ContextVial.module.css';

const VIAL_BODY_TOP = 2.4;
const VIAL_BODY_BOTTOM = 15.6;
const VIAL_LIQUID_MAX_H = VIAL_BODY_BOTTOM - VIAL_BODY_TOP;

/**
 * Nomi 对话实际路由到的模型的上下文窗口；网关状态或精确上下文覆盖变化时重新取。
 */
function useNomiContextWindow(
  enabled: boolean,
  gateway: GatewayState | null,
  longContext?: boolean,
  contextTokens?: number,
): { size: number; source: string } | null {
  const [win, setWin] = useState<{ size: number; source: string } | null>(null);
  useEffect(() => {
    if (!enabled) return;
    let alive = true;
    void gatewayClient.nomiContext('chat', longContext, contextTokens).then((r) => {
      if (alive)
        setWin(r && r.window > 0 ? { size: r.window, source: r.source ?? 'default' } : null);
    });
    return () => {
      alive = false;
    };
  }, [enabled, gateway, longContext, contextTokens]);
  return enabled ? win : null;
}

function estimateCacheHitRate(messages: readonly ConvMessage[], backend?: string): number | null {
  const targetBackend = backend ? normalizeSwitchBackend(backend) : undefined;
  let cacheRead = 0;
  let totalInput = 0;
  for (let i = messages.length - 1; i >= 0; i--) {
    const m = messages[i]!;
    if (m.role !== 'assistant') continue;
    if (targetBackend) {
      const msgBackend = explicitBackendOfMessage(m);
      if (msgBackend && msgBackend !== targetBackend) break;
    }
    if (!m.usage) continue;
    const r = m.usage.cacheReadTokens ?? 0;
    const w = m.usage.cacheWriteTokens ?? 0;
    const inp = m.usage.inputTokens ?? 0;
    if (r > 0 || w > 0 || inp > 0) {
      cacheRead += r;
      totalInput += inp + r + w;
    }
  }
  if (totalInput <= 0 || cacheRead <= 0) return null;
  return Math.min(100, Math.round((cacheRead / totalInput) * 100));
}

export const ContextUsageBar: React.FC<{
  messages: readonly ConvMessage[];
  model?: string | null;
  tab?: HarnessTabMeta | null;
}> = ({ messages, model, tab: forcedTab }) => {
  const [hover, setHover] = useState(false);
  const [pinned, setPinned] = useState(false);
  const wrapRef = useRef<HTMLDivElement>(null);
  const btnRef = useRef<HTMLButtonElement>(null);

  const tabs = useHarnessTabsCore();
  const tab = forcedTab === undefined ? (tabs.isCliTab ? tabs.activeTab : null) : forcedTab;
  const isCliTab = forcedTab === undefined ? tabs.isCliTab : Boolean(forcedTab);
  const [longError, setLongError] = useState<string | null>(null);
  const gateway = useGatewayState();
  const storeCtx = useContext(AiChatStoreContext);
  const [convTick, setConvTick] = useState(0);
  useEffect(() => {
    const bump = () => setConvTick((n) => n + 1);
    window.addEventListener(CONVERSATIONS_CHANGED_EVENT, bump);
    return () => window.removeEventListener(CONVERSATIONS_CHANGED_EVENT, bump);
  }, []);
  void convTick;

  const managed = useManagedRuntime();
  const ipc = storeCtx?.store.get().ipcClient as IPCClient | undefined;
  const convStore = ipc?.conversationStore?.() as ConversationStore | undefined;
  const convId = managed?.conversationId ?? ipc?.currentConversationId?.();
  const nomiMeta =
    convId && convStore?.get(convId)?.backend === 'nomi' ? convStore.get(convId) : undefined;
  const nomiRef = !isCliTab ? nomiMainRef(gateway) : null;
  const nomiChoice = longContextChoiceFor(nomiMeta?.longContext, nomiRef);
  const nomiExplicitTokens = longContextTokensFor(nomiMeta?.longContext, nomiRef);
  const nomiLong = longContextForRef(nomiRef, nomiChoice, gateway, nomiExplicitTokens);
  const nomiLongOverride = nomiLong && nomiLong.hasLongTier ? nomiChoice : undefined;

  const isManagedCli = !isCliTab && Boolean(managed?.isCliBackend);
  const activeBackend: ConversationBackend = tab
    ? tab.backend
    : isManagedCli && managed?.activeBackend
      ? (managed.activeBackend as ConversationBackend)
      : 'nomi';
  const isThirdParty = tab
    ? tabSourceOf(tab) === 'thirdParty'
    : isManagedCli
      ? managed?.view?.source === 'thirdParty'
      : true;
  const showQuotaSection = !isThirdParty && isQuotaTool(activeBackend);

  const long = tab ? longContextFor(tab, gateway) : null;
  const explicitManagedModel =
    isManagedCli &&
    managed?.view?.model &&
    managed.view.model !== 'cli-default' &&
    managed.view.model !== 'chat-route'
      ? managed.view.model
      : undefined;
  const managedThirdPartyRef =
    isManagedCli && isThirdParty
      ? (explicitManagedModel ?? gateway?.clients?.[activeBackend]?.models?.main ?? null)
      : null;
  const explicitModel = isManagedCli ? explicitManagedModel : model?.trim() || undefined;
  const catalogSource: 'local' | 'thirdParty' | undefined = tab
    ? tabSourceOf(tab) === 'local'
      ? 'local'
      : undefined
    : managed?.view?.source === 'local' || managed?.view?.source === 'thirdParty'
      ? managed.view.source
      : undefined;
  const needsCatalogDefault =
    (isManagedCli || isCliTab) && !explicitModel && !isThirdParty && activeBackend !== 'nomi';
  const cachedCatalog =
    needsCatalogDefault && typeof harnessClient.cachedModelCatalog === 'function'
      ? harnessClient.cachedModelCatalog(
          activeBackend as HarnessTabMeta['backend'],
          catalogSource ? { source: catalogSource } : {},
        )
      : undefined;
  const cachedDefaultModel = cachedCatalog?.defaultModel?.id?.trim() || undefined;
  const [fetchedDefault, setFetchedDefault] = useState<{
    key: string;
    model?: string;
  } | null>(null);
  const catalogKey = `${activeBackend}|${catalogSource ?? ''}`;
  useEffect(() => {
    if (
      !needsCatalogDefault ||
      cachedDefaultModel ||
      !hasTransport() ||
      typeof harnessClient.modelCatalog !== 'function'
    ) {
      return;
    }
    let alive = true;
    void harnessClient
      .modelCatalog(
        activeBackend as HarnessTabMeta['backend'],
        catalogSource ? { source: catalogSource } : {},
      )
      .then((c) => {
        if (alive) {
          setFetchedDefault({
            key: catalogKey,
            model: c?.defaultModel?.id?.trim() || undefined,
          });
        }
      })
      .catch(() => undefined);
    return () => {
      alive = false;
    };
  }, [activeBackend, cachedDefaultModel, catalogKey, catalogSource, needsCatalogDefault]);
  const catalogDefaultModel =
    cachedDefaultModel ?? (fetchedDefault?.key === catalogKey ? fetchedDefault.model : undefined);

  const effectiveModel = isManagedCli
    ? (explicitManagedModel ?? managedThirdPartyRef ?? catalogDefaultModel)
    : (model ?? catalogDefaultModel ?? undefined);
  const managedLimit =
    isManagedCli && typeof managed?.view?.contextLimit === 'number' && managed.view.contextLimit > 0
      ? managed.view.contextLimit
      : null;
  const injected = tab
    ? injectedWindowFor(tab, gateway)
    : isManagedCli && isThirdParty
      ? injectedWindowForRef(
          managedThirdPartyRef,
          managed?.view?.longContext,
          gateway,
          managedLimit ?? undefined,
        )
      : managedLimit;

  const nomiWin = useNomiContextWindow(
    !isCliTab && !isManagedCli,
    gateway,
    nomiLongOverride,
    nomiExplicitTokens,
  );
  const baseWin = useMemo(() => {
    const liveReported =
      isManagedCli && managed?.view?.contextWindow && managed.view.contextWindow > 0
        ? managed.view.contextWindow
        : undefined;
    const reported =
      liveReported ??
      reportedContextWindow(messages, {
        backend: activeBackend,
        model: effectiveModel,
        ignoreEffortSuffix: !isThirdParty,
      });
    if (injected && !(reported && reportedMatchesInjected(reported, injected)))
      return { size: injected, source: 'reported' as const };
    if (nomiWin && !reported)
      return {
        size: nomiWin.size,
        source: nomiWin.source === 'default' ? ('default' as const) : ('reported' as const),
      };
    return contextWindowFor(effectiveModel, reported);
  }, [
    activeBackend,
    effectiveModel,
    injected,
    isManagedCli,
    isThirdParty,
    managed?.view?.contextWindow,
    messages,
    nomiWin,
  ]);

  const est = useMemo(
    () =>
      estimateContext(
        messages,
        {
          user: t('ui.slash-commands.user'),
          assistant: t('ui.providers-schedule.assistants'),
          tools: t('ui.foundation.tool'),
          thinking: t('ui.voice-mascot.think'),
          system: t('ui.session-workspace.system-prompt-tool-defs-memory'),
          systemPrompt: t('ui.session-workspace.system-prompt'),
          toolDefs: t('ui.session-workspace.tool-definitions'),
          memory: t('ui.knowledge-local.long-term-memory'),
        },
        { windowSize: baseWin.size, backend: activeBackend },
      ),
    [activeBackend, baseWin.size, messages],
  );
  const win = useMemo(() => fitContextWindow(baseWin, est.used), [baseWin, est.used]);
  const over = est.used > win.size;
  const pct =
    messages.length === 0 ? 0 : Math.min(100, Math.round((est.used / Math.max(1, win.size)) * 100));
  const level = over || pct >= 90 ? 'high' : pct >= 70 ? 'mid' : 'ok';
  const cacheHitPct = useMemo(
    () => estimateCacheHitRate(messages, activeBackend),
    [activeBackend, messages],
  );

  const basisRows = [
    est.basis === 'estimate' && messages.length > 0
      ? t('ui.session-workspace.estimate-no-real-usage-reported-for-this-session')
      : null,
    win.widened
      ? t('ui.session-workspace.the-window-size-is-an-estimate-and-may')
      : win.source === 'default'
        ? t('ui.session-workspace.unknown-model-assuming-a-128k-window')
        : null,
  ].filter((row): row is string => !!row);

  const tip = over
    ? t(
        'ui.session-workspace.current-context-over-the-window',
        formatTokens(est.used),
        formatTokens(win.size),
      )
    : t('ui.session-workspace.current-context', formatTokens(est.used), formatTokens(win.size));

  const activeLong = tab ? long : nomiLong;
  const offerLong =
    !isManagedCli &&
    !!activeLong &&
    activeLong.hasLongTier &&
    !activeLong.on &&
    est.used >= activeLong.standard * LONG_CONTEXT_HINT_RATIO;

  const enableLong = () => {
    if (tab) {
      setLongError(null);
      harnessClient
        .setTabLongContext(tab.id, true, activeLong?.full)
        .catch((e: unknown) => setLongError(e instanceof Error ? e.message : String(e)));
      return;
    }
    if (nomiLong && convStore) {
      const target =
        convId && convStore.get(convId)?.backend === 'nomi'
          ? convId
          : ipc?.ensureConversationId?.();
      if (!target) return;
      const nextLong = nomiLong.modelDefault
        ? undefined
        : { model: nomiLong.ref, on: true, tokens: nomiLong.full };
      if (convStore.isManaged?.(target)) {
        if (!hasTransport()) return;
        setLongError(null);
        void updateManagedConversationMeta(api, target, { longContext: nextLong ?? null })
          .then(() => convStore.refreshManaged?.(target))
          .then(() => notifyConversationsChanged())
          .catch((e: unknown) => setLongError(e instanceof Error ? e.message : String(e)));
        return;
      }
      convStore.updateMeta(target, { longContext: nextLong });
      notifyConversationsChanged();
    }
  };

  useEffect(() => {
    if (!pinned) return;
    const onPointerDown = (e: PointerEvent) => {
      if (wrapRef.current && !wrapRef.current.contains(e.target as Node)) {
        setPinned(false);
        setHover(false);
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        setPinned(false);
        setHover(false);
        btnRef.current?.focus();
      }
    };
    document.addEventListener('pointerdown', onPointerDown);
    document.addEventListener('keydown', onKeyDown);
    return () => {
      document.removeEventListener('pointerdown', onPointerDown);
      document.removeEventListener('keydown', onKeyDown);
    };
  }, [pinned]);

  const liquidHeight = pct <= 0 ? 0 : Math.max(1.6, (pct / 100) * VIAL_LIQUID_MAX_H);
  const liquidY = VIAL_BODY_BOTTOM - liquidHeight;
  const open = hover || pinned;
  const clipId = `vial-clip-${activeBackend}`;

  return (
    <div
      ref={wrapRef}
      className={styles.vialWrap}
      data-testid="context-usage-bar"
      data-basis={est.basis}
      data-level={level}
      data-over={over || undefined}
      data-long-offer={offerLong || undefined}
      data-pinned={pinned || undefined}
      onMouseEnter={() => setHover(true)}
      onMouseLeave={() => {
        if (!pinned) setHover(false);
      }}
    >
      <button
        ref={btnRef}
        type="button"
        className={styles.vialBtn}
        data-level={level}
        aria-expanded={pinned}
        aria-label={`${t('ui.usage-tools.context-vial-label')} ${pct}% · ${tip}`}
        data-testid="context-usage-toggle"
        onClick={() => setPinned((p) => !p)}
      >
        <svg
          className={styles.vialSvg}
          width={14}
          height={18}
          viewBox="0 0 14 18"
          aria-hidden="true"
          data-testid="context-vial-svg"
        >
          <defs>
            <clipPath id={clipId}>
              <rect x={4.1} y={2.4} width={5.8} height={13.2} rx={2.9} />
            </clipPath>
          </defs>
          {/* 封闭玻璃胶囊轮廓 */}
          <rect
            className={styles.vialGlass}
            x={3.6}
            y={1.9}
            width={6.8}
            height={14.2}
            rx={3.4}
            strokeWidth={1.15}
          />
          {/* 内部双层无缝浅水波纹 + 常驻管底折光 */}
          <g clipPath={`url(#${clipId})`}>
            <ellipse className={styles.vialBaseGlow} cx={7} cy={15.1} rx={2.4} ry={0.75} />
            {liquidHeight > 0 && (
              <>
                <path
                  className={`${styles.vialLiquid} ${styles.miniWaveBack}`}
                  data-level={level}
                  d={`M 0 ${(liquidY + 0.35).toFixed(2)} Q 1.7 ${(liquidY - 0.55).toFixed(2)} 3.4 ${(liquidY + 0.35).toFixed(2)} T 6.8 ${(liquidY + 0.35).toFixed(2)} T 10.2 ${(liquidY + 0.35).toFixed(2)} T 13.6 ${(liquidY + 0.35).toFixed(2)} L 13.6 ${(VIAL_BODY_BOTTOM + 1.5).toFixed(2)} L 0 ${(VIAL_BODY_BOTTOM + 1.5).toFixed(2)} Z`}
                />
                <path
                  className={`${styles.vialLiquid} ${styles.miniWaveFront}`}
                  data-level={level}
                  data-testid="mini-vial-wave"
                  d={`M 0 ${liquidY.toFixed(2)} Q 1.7 ${(liquidY - 0.85).toFixed(2)} 3.4 ${liquidY.toFixed(2)} T 6.8 ${liquidY.toFixed(2)} T 10.2 ${liquidY.toFixed(2)} T 13.6 ${liquidY.toFixed(2)} L 13.6 ${(VIAL_BODY_BOTTOM + 1.5).toFixed(2)} L 0 ${(VIAL_BODY_BOTTOM + 1.5).toFixed(2)} Z`}
                />
                <path
                  className={`${styles.vialMeniscus} ${styles.miniWaveFront}`}
                  d={`M 0 ${liquidY.toFixed(2)} Q 1.7 ${(liquidY - 0.85).toFixed(2)} 3.4 ${liquidY.toFixed(2)} T 6.8 ${liquidY.toFixed(2)} T 10.2 ${liquidY.toFixed(2)} T 13.6 ${liquidY.toFixed(2)}`}
                />
              </>
            )}
          </g>
          {/* 左侧定量刻度线 */}
          <line className={styles.vialTick} x1={4.6} y1={5.8} x2={6.3} y2={5.8} strokeWidth={0.8} />
          <line className={styles.vialTick} x1={4.6} y1={9.0} x2={6.8} y2={9.0} strokeWidth={0.8} />
          <line
            className={styles.vialTick}
            x1={4.6}
            y1={12.2}
            x2={6.3}
            y2={12.2}
            strokeWidth={0.8}
          />
          <path
            className={styles.vialSpecular}
            d="M 4.85 3.6 V 13.6"
            strokeWidth={0.75}
            strokeLinecap="round"
            fill="none"
          />
        </svg>
        <span className={styles.pctCapsule} data-testid="context-vial-pct">
          {pct}%
        </span>
        {offerLong && <span className={styles.vialDot} aria-hidden="true" />}
      </button>

      {open ? (
        <ContextQuotaPopover
          role={pinned || offerLong ? 'dialog' : 'tooltip'}
          tip={tip}
          pct={pct}
          windowSize={win.size}
          level={level}
          cacheHitPct={cacheHitPct}
          basisRows={basisRows}
          categories={est.categories}
          offerLong={offerLong}
          activeLong={activeLong}
          longError={longError}
          onEnableLong={enableLong}
          activeBackend={activeBackend}
          showQuotaSection={showQuotaSection}
        />
      ) : null}
    </div>
  );
};
