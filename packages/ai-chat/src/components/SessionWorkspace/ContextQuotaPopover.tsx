/**
 * 竖向迷你试管展开的左管右列式光学仪表盘浮窗：
 * - 左栏：5 层立体封闭硼硅玻璃胶囊液位管（顶底全圆角拱顶、3D 圆柱光照、电离渐变液柱、
 *         24 节点 1D 浅水波物理液面、水下动态焦散光纹、上浮微气泡、玻璃内壁反射、
 *         指针划过/点击实时涟漪 + 0fps 休眠、右侧主次双级液位联动刻度标尺）；
 * - 右栏上半：当前会话上下文构成明细、内联缓存命中率胶囊与扩容操作；
 * - 右栏下半：仅当当前底座支持订阅额度且未走第三方 API 时，紧凑展示当前底座的分模型池进度条与重置倒计时。
 */
import { Badge, formatContext, IconButton, t } from '@nomi-ai/ui';
import { IconRefresh as RefreshCw } from '@tabler/icons-react';
import React, { useEffect, useId, useMemo, useRef } from 'react';

import { usePrismRim } from '../../hooks/usePrismRim';
import { isQuotaTool, useToolQuota } from '../../hooks/useToolQuota';
import type { LongContextInfo } from '../../services/longContext';
import type { UsageQuotaWindow } from '../../services/usageClient';
import type { ConversationBackend } from '../../types/chat';
import { ENDPOINT_NAME } from '../../utils/endpointBadge';
import { EndpointIcon } from '../EndpointIcon';
import { formatTokens, quotaWindowShort } from '../UsagePanel/format';
import { quotaRemainingPct } from '../UsagePanel/QuotaWindows';

import styles from './ContextVial.module.css';
import {
  buildBackWavePath,
  buildCausticPath,
  buildMeniscusCrestPath,
  buildWaveFillPath,
  createShallowWaterSim,
  VIAL_NODE_COUNT,
  type ShallowWaterSim,
} from './vialPhysics';

const AUTO_REFRESH_COOLDOWN_MS = 60_000;
const CACHE_STALE_MS = 5 * 60_000;
const autoRefreshedAt = new Map<string, number>();

export function resetVialAutoRefreshMemo(): void {
  autoRefreshedAt.clear();
}

/** 左侧大型封闭胶囊玻璃液位管的几何常量（与图 2 对标） */
const INNER_X = 9.5;
const INNER_W = 31;
const INNER_R = 15.5;
const INNER_TOP = 9.5;
const INNER_H = 156;
const INNER_BOTTOM = INNER_TOP + INNER_H;
const MIN_LIQ_H = 18;
const VIAL_SIM_OPTS = { x: INNER_X, width: INNER_W, topY: INNER_TOP, bottomY: INNER_BOTTOM };

const CAT_DOT_COLORS: Record<string, string> = {
  system: '#60a5fa',
  user: '#38bdf8',
  assistant: '#a78bfa',
  tools: '#34d399',
  thinking: '#fbbf24',
};

function updatedAgoText(updatedAt: number, now: number): string {
  const diff = Math.max(0, now - updatedAt);
  if (diff < 60_000) return t('ui.usage-tools.updated', t('ui.chat-settings.just-now'));
  if (diff < 3_600_000) {
    return t('ui.usage-tools.updated', t('ui.chat-settings.min-ago', Math.floor(diff / 60_000)));
  }
  return t('ui.usage-tools.updated', t('ui.chat-settings.h-ago', Math.floor(diff / 3_600_000)));
}

function compactResetCountdown(resetAt: number, now: number): string {
  const d = Math.max(0, resetAt - now);
  if (d < 3_600_000) return `${Math.max(1, Math.round(d / 60_000))}m`;
  if (d < 86_400_000) {
    const totalMin = Math.round(d / 60_000);
    const h = Math.floor(totalMin / 60);
    const m = totalMin % 60;
    return m > 0 ? `${h}h ${m}m` : `${h}h`;
  }
  return `${Math.round(d / 86_400_000)}d`;
}

function poolToneFor(w: UsageQuotaWindow, pct: number): 'high' | 'mid' | 'iris' | 'teal' | 'cyan' {
  if (pct >= 90) return 'high';
  if (pct >= 70) return 'mid';
  const low = w.id.toLowerCase();
  if (low.startsWith('3p-') || low.includes('opus') || low.includes('sonnet')) return 'iris';
  if (low.includes('spark') || low.includes('secondary') || low.includes('weekly')) return 'teal';
  return 'cyan';
}

export interface ContextQuotaPopoverProps {
  role: 'dialog' | 'tooltip';
  tip: string;
  pct: number;
  windowSize: number;
  level: 'ok' | 'mid' | 'high';
  cacheHitPct: number | null;
  basisRows: string[];
  categories: Array<{ key: string; label: string; tokens: number }>;
  offerLong: boolean;
  activeLong: LongContextInfo | null;
  longError: string | null;
  onEnableLong: () => void;
  activeBackend: ConversationBackend;
  showQuotaSection: boolean;
}

export const ContextQuotaPopover: React.FC<ContextQuotaPopoverProps> = ({
  role,
  tip,
  pct,
  windowSize,
  level,
  cacheHitPct,
  basisRows,
  categories,
  offerLong,
  activeLong,
  longError,
  onEnableLong,
  activeBackend,
  showQuotaSection,
}) => {
  const uid = useId().replace(/[^a-zA-Z0-9_-]/g, '');
  const { rows, cards, active, now, refreshTool } = useToolQuota({ poll: false });

  const isTool = showQuotaSection && isQuotaTool(activeBackend);
  const entry = isTool ? (rows?.find((r) => r.id === activeBackend) ?? null) : null;
  const isApiMode = entry?.status === 'api' || entry?.auth === 'api';
  const visibleQuota = isTool && !isApiMode;

  const cardState = isTool ? cards[activeBackend] : undefined;
  const refreshingOne = cardState?.phase === 'loading';
  const activeWindows = entry && entry.status === 'ok' ? entry.windows : [];
  const hasExhausted = activeWindows.some((w) => !w.expired && w.usedPercent >= 100);

  // 有有效缓存（< 5 分钟）直接秒显不重拉；仅无缓存或缓存已过期时才单次静默拉取
  useEffect(() => {
    if (!visibleQuota || rows === null || !active || refreshingOne) return;
    const hasValidCache = Boolean(entry && entry.status === 'ok' && entry.windows.length > 0);
    const cacheFresh =
      hasValidCache && (!entry?.updatedAt || Date.now() - entry.updatedAt <= CACHE_STALE_MS);
    if (cacheFresh) return;

    const prev = autoRefreshedAt.get(activeBackend) ?? 0;
    const ts = Date.now();
    if (ts - prev < AUTO_REFRESH_COOLDOWN_MS) return;
    autoRefreshedAt.set(activeBackend, ts);
    void refreshTool(activeBackend);
  }, [visibleQuota, rows, active, refreshingOne, entry, activeBackend, refreshTool]);

  const liquidH = pct <= 0 ? 0 : Math.min(INNER_H, MIN_LIQ_H + (pct / 100) * (INNER_H - MIN_LIQ_H));
  const liquidY = INNER_BOTTOM - liquidH;

  const majorTicks = [0.75, 0.5, 0.25].map((ratio) => {
    const y = INNER_TOP + (1 - ratio) * INNER_H;
    const lit = pct > 0 && liquidY <= y + 4;
    return {
      ratio,
      y,
      lit,
      label: formatContext(Math.max(1000, Math.round(windowSize * ratio))),
    };
  });
  const minorTicks = [0.875, 0.625, 0.375, 0.125].map((ratio) => {
    const y = INNER_TOP + (1 - ratio) * INNER_H;
    return { ratio, y, lit: pct > 0 && liquidY <= y + 2 };
  });

  const cavityClipId = `cap-vial-cav-${uid}`;
  const liqClipId = `cap-vial-liq-clip-${uid}`;
  const innerBgId = `cap-vial-bg-${uid}`;
  const liqGradId = `cap-vial-liq-${uid}`;
  const cylShadeId = `cap-vial-cyl-${uid}`;
  const meniscusGlowId = `cap-vial-mglow-${uid}`;
  const capHighlightId = `cap-vial-cap-${uid}`;
  const leftSpecId = `cap-vial-spec-${uid}`;
  const backendName = ENDPOINT_NAME[activeBackend]
    ? t(ENDPOINT_NAME[activeBackend])
    : activeBackend;

  const meniscusColor =
    level === 'high'
      ? 'rgba(254, 205, 211, 0.96)'
      : level === 'mid'
        ? 'rgba(254, 240, 138, 0.96)'
        : 'var(--cd-prism-vial-meniscus)';

  const backWaveColor =
    level === 'high'
      ? 'rgba(159, 18, 57, 0.58)'
      : level === 'mid'
        ? 'rgba(180, 83, 9, 0.58)'
        : 'var(--cd-prism-vial-wave-back)';

  const totalCatTokens = useMemo(
    () => categories.reduce((sum, item) => sum + Math.max(0, item.tokens), 0),
    [categories],
  );
  const tipParts = useMemo(() => {
    const m = tip.match(/^(.+?\s)(\d[\d.,]*[KMB]?)(\s*\/\s*\d[\d.,]*[KMB]?.*)$/i);
    return m ? { label: m[1]!, used: m[2]!, total: m[3]! } : null;
  }, [tip]);

  const updatedLabel =
    entry?.status === 'ok' && entry.updatedAt ? updatedAgoText(entry.updatedAt, now) : null;

  const rim = usePrismRim<HTMLDivElement>();
  const vialSvgRef = useRef<SVGSVGElement>(null);
  const simRef = useRef<ShallowWaterSim | null>(null);
  const liquidYRef = useRef(liquidY);
  const lastPointerRef = useRef<{ x: number; t: number } | null>(null);
  const backWaveRef = useRef<SVGPathElement>(null);
  const frontWaveClipRef = useRef<SVGPathElement>(null);
  const crestGlowRef = useRef<SVGPathElement>(null);
  const crestLineRef = useRef<SVGPathElement>(null);
  const causticARef = useRef<SVGPathElement>(null);
  const causticBRef = useRef<SVGPathElement>(null);
  const bubbleRefs = useRef<Array<SVGCircleElement | null>>([]);

  const initialWave = useMemo(() => {
    const clampedY = Math.max(INNER_TOP + 2, Math.min(INNER_BOTTOM - 1.5, liquidY));
    const surfaceYs = Array.from({ length: VIAL_NODE_COUNT }, (_, i) => {
      const ripple = 0.68 * Math.sin(i * 0.42) + 0.28 * Math.cos(i * 0.78);
      return Math.max(INNER_TOP + 2, Math.min(INNER_BOTTOM - 1.5, clampedY + ripple));
    });
    const seedSim = createShallowWaterSim(liquidY, VIAL_SIM_OPTS);
    return {
      backD: buildBackWavePath(surfaceYs, INNER_X, INNER_W, INNER_BOTTOM, -1.6),
      frontD: buildWaveFillPath(surfaceYs, INNER_X, INNER_W, INNER_BOTTOM),
      crestD: buildMeniscusCrestPath(surfaceYs, INNER_X, INNER_W),
      causticAD: buildCausticPath(surfaceYs, INNER_X, INNER_W, INNER_BOTTOM, 4.5, 0),
      causticBD: buildCausticPath(surfaceYs, INNER_X, INNER_W, INNER_BOTTOM, 10.5, 1.8),
      bubbles: seedSim.getBubbles(1),
    };
  }, [liquidY]);

  useEffect(() => {
    liquidYRef.current = liquidY;
    simRef.current?.setTargetBaseY(liquidY);
  }, [liquidY]);

  const hasLiquid = pct > 0;
  useEffect(() => {
    if (!hasLiquid) {
      simRef.current = null;
      return;
    }
    const reducedMotion = Boolean(
      typeof window !== 'undefined' &&
      window.matchMedia?.('(prefers-reduced-motion: reduce)')?.matches,
    );
    const sim = createShallowWaterSim(liquidYRef.current, VIAL_SIM_OPTS);
    simRef.current = sim;
    if (!reducedMotion) {
      sim.pourImpulse(1);
    }

    const paint = () => {
      const ambient = reducedMotion ? 0 : 1;
      const surfaceYs = sim.getSurfaceYs(ambient);
      const frontD = buildWaveFillPath(surfaceYs, INNER_X, INNER_W, INNER_BOTTOM);
      const backD = buildBackWavePath(surfaceYs, INNER_X, INNER_W, INNER_BOTTOM, -1.6);
      const crestD = buildMeniscusCrestPath(surfaceYs, INNER_X, INNER_W);
      const t = sim.getTime();
      backWaveRef.current?.setAttribute('d', backD);
      frontWaveClipRef.current?.setAttribute('d', frontD);
      crestGlowRef.current?.setAttribute('d', crestD);
      crestLineRef.current?.setAttribute('d', crestD);
      causticARef.current?.setAttribute(
        'd',
        buildCausticPath(surfaceYs, INNER_X, INNER_W, INNER_BOTTOM, 4.5, t * 1.4),
      );
      causticBRef.current?.setAttribute(
        'd',
        buildCausticPath(surfaceYs, INNER_X, INNER_W, INNER_BOTTOM, 10.5, -t * 1.1 + 1.8),
      );
      const bubbles = sim.getBubbles(ambient);
      for (let i = 0; i < bubbles.length; i++) {
        const el = bubbleRefs.current[i];
        const b = bubbles[i]!;
        if (el) {
          el.setAttribute('cx', b.cx.toFixed(2));
          el.setAttribute('cy', b.cy.toFixed(2));
          el.setAttribute('r', b.r.toFixed(2));
          el.setAttribute('opacity', String(b.opacity));
        }
      }
    };

    if (
      reducedMotion ||
      typeof window === 'undefined' ||
      typeof window.requestAnimationFrame !== 'function'
    ) {
      paint();
      return () => {
        simRef.current = null;
      };
    }

    let rafId = 0;
    let lastTs = performance.now();
    let lastPaintTs = 0;
    const tick = (nowTs: number) => {
      if (typeof document !== 'undefined' && document.hidden) {
        rafId = 0;
        return;
      }
      const dt = Math.min(0.05, Math.max(0.001, (nowTs - lastTs) / 1000));
      lastTs = nowTs;
      sim.step(dt, 1);
      const activeWave = sim.energy() > 0.35;
      if (activeWave || nowTs - lastPaintTs >= 32) {
        lastPaintTs = nowTs;
        paint();
      }
      rafId = window.requestAnimationFrame(tick);
    };

    const start = () => {
      if (rafId !== 0 || (typeof document !== 'undefined' && document.hidden)) return;
      lastTs = performance.now();
      rafId = window.requestAnimationFrame(tick);
    };

    const onVisibilityChange = () => {
      if (typeof document !== 'undefined' && document.hidden) {
        if (rafId !== 0) {
          window.cancelAnimationFrame(rafId);
          rafId = 0;
        }
      } else {
        start();
      }
    };

    paint();
    start();
    document?.addEventListener?.('visibilitychange', onVisibilityChange);
    return () => {
      document?.removeEventListener?.('visibilitychange', onVisibilityChange);
      if (rafId !== 0) window.cancelAnimationFrame(rafId);
      simRef.current = null;
    };
  }, [hasLiquid]);

  const normXForPointer = (clientX: number): number => {
    const svgEl = vialSvgRef.current;
    if (!svgEl) return 0.5;
    const rect = svgEl.getBoundingClientRect();
    if (rect.width <= 0) return 0.5;
    const innerLeft = rect.left + (INNER_X / 96) * rect.width;
    const innerW = (INNER_W / 96) * rect.width;
    if (innerW <= 0) return 0.5;
    return Math.max(0, Math.min(1, (clientX - innerLeft) / innerW));
  };

  const handleVialPointerMove = (e: React.PointerEvent<HTMLDivElement>) => {
    const sim = simRef.current;
    if (!hasLiquid || !sim) return;
    const nowTs = performance.now();
    const prev = lastPointerRef.current;
    lastPointerRef.current = { x: e.clientX, t: nowTs };
    const normX = normXForPointer(e.clientX);
    if (!prev) {
      sim.splash(normX, 10, 2.8);
      return;
    }
    const dx = e.clientX - prev.x;
    const dt = Math.max(8, nowTs - prev.t);
    if (Math.abs(dx) < 0.8) return;
    const impulse = Math.max(-34, Math.min(34, (dx / dt) * 42));
    sim.splash(normX, impulse, 2.8);
  };

  const handleVialPointerDown = (e: React.PointerEvent<HTMLDivElement>) => {
    const sim = simRef.current;
    if (!hasLiquid || !sim) return;
    sim.splash(normXForPointer(e.clientX), 30, 3.2);
  };

  return (
    <div
      ref={rim.ref}
      className={styles.popover}
      role={role}
      aria-label={role === 'dialog' ? t('ui.usage-tools.context-vial-label') : undefined}
      data-testid="context-usage-detail"
      data-single={!visibleQuota ? 'true' : undefined}
      onPointerMove={rim.onPointerMove}
      onPointerLeave={rim.onPointerLeave}
    >
      <div className={styles.topContextDeck}>
        {/* 左栏：5 层立体封闭硼硅玻璃胶囊液位管 + 右侧双级联动刻度标尺 */}
        <div className={styles.vialMeterCol} data-testid="context-popover-vial">
          <div className={styles.vialMeterHead}>
            <span className={styles.vialPctText} data-level={level}>
              {pct}%
            </span>
            <span className={styles.vialHeadSep} aria-hidden="true">
              ·
            </span>
            <span className={styles.vialCapText}>{formatContext(windowSize)}</span>
          </div>

          <div
            className={styles.vialBodyCenter}
            data-testid="vial-interactive-surface"
            onPointerMove={handleVialPointerMove}
            onPointerDown={handleVialPointerDown}
            onPointerLeave={() => {
              lastPointerRef.current = null;
            }}
          >
            <svg
              ref={vialSvgRef}
              className={styles.bigVialSvg}
              width={96}
              height={176}
              viewBox="0 0 96 176"
              aria-hidden="true"
              focusable="false"
              data-testid="capsule-vial-svg"
            >
              <defs>
                <clipPath id={cavityClipId}>
                  <rect x={INNER_X} y={INNER_TOP} width={INNER_W} height={INNER_H} rx={INNER_R} />
                </clipPath>
                <clipPath id={liqClipId}>
                  <path ref={frontWaveClipRef} d={initialWave.frontD} />
                </clipPath>

                {/* 内腔玻璃深邃纵深渐变（双态自适应硼硅玻璃腔体折光） */}
                <linearGradient id={innerBgId} x1="0%" y1="0%" x2="100%" y2="0%">
                  <stop offset="0%" stopColor="var(--cd-prism-vial-cavity-0)" />
                  <stop offset="16%" stopColor="var(--cd-prism-vial-cavity-1)" />
                  <stop offset="48%" stopColor="var(--cd-prism-vial-cavity-2)" />
                  <stop offset="84%" stopColor="var(--cd-prism-vial-cavity-3)" />
                  <stop offset="100%" stopColor="var(--cd-prism-vial-cavity-4)" />
                </linearGradient>

                {/* 垂直电离液柱渐变 */}
                <linearGradient id={liqGradId} x1="0%" y1="0%" x2="0%" y2="100%">
                  {level === 'high' ? (
                    <>
                      <stop offset="0%" stopColor="#fb7185" />
                      <stop offset="35%" stopColor="#e11d48" />
                      <stop offset="75%" stopColor="#be123c" />
                      <stop offset="100%" stopColor="#881337" />
                    </>
                  ) : level === 'mid' ? (
                    <>
                      <stop offset="0%" stopColor="#fde047" />
                      <stop offset="36%" stopColor="#f59e0b" />
                      <stop offset="76%" stopColor="#d97706" />
                      <stop offset="100%" stopColor="#92400e" />
                    </>
                  ) : (
                    <>
                      <stop offset="0%" stopColor="var(--cd-prism-vial-liq-top)" />
                      <stop offset="32%" stopColor="var(--cd-prism-vial-liq-upper)" />
                      <stop offset="74%" stopColor="var(--cd-prism-vial-liq-lower)" />
                      <stop offset="100%" stopColor="var(--cd-prism-vial-liq-bottom)" />
                    </>
                  )}
                </linearGradient>

                {/* 3D 圆柱横向立体光影 */}
                <linearGradient id={cylShadeId} x1="0%" y1="0%" x2="100%" y2="0%">
                  <stop offset="0%" stopColor="var(--cd-prism-vial-cyl-edge)" />
                  <stop offset="22%" stopColor="var(--cd-prism-vial-cyl-spec)" />
                  <stop offset="48%" stopColor="var(--cd-prism-vial-cyl-mid)" />
                  <stop offset="86%" stopColor="var(--cd-prism-vial-cyl-shade)" />
                  <stop offset="100%" stopColor="var(--cd-prism-vial-cyl-spec)" />
                </linearGradient>

                {/* 液面下方电离扩散辉光 */}
                <linearGradient id={meniscusGlowId} x1="0%" y1="0%" x2="0%" y2="100%">
                  <stop
                    offset="0%"
                    stopColor={
                      level === 'high'
                        ? 'rgba(254, 205, 211, 0.56)'
                        : level === 'mid'
                          ? 'rgba(254, 240, 138, 0.54)'
                          : 'var(--cd-prism-vial-meniscus-glow)'
                    }
                  />
                  <stop offset="100%" stopColor="transparent" />
                </linearGradient>

                {/* 顶部拱顶反光渐变 */}
                <radialGradient id={capHighlightId} cx="42%" cy="22%" r="65%">
                  <stop offset="0%" stopColor="rgba(255, 255, 255, 0.55)" />
                  <stop offset="55%" stopColor="rgba(226, 232, 240, 0.14)" />
                  <stop offset="100%" stopColor="rgba(255, 255, 255, 0)" />
                </radialGradient>

                {/* 左侧玻璃壁纵向镜面高光带 */}
                <linearGradient id={leftSpecId} x1="0%" y1="0%" x2="0%" y2="100%">
                  <stop offset="0%" stopColor="rgba(255, 255, 255, 0.06)" />
                  <stop offset="22%" stopColor="rgba(255, 255, 255, 0.42)" />
                  <stop offset="78%" stopColor="rgba(255, 255, 255, 0.24)" />
                  <stop offset="100%" stopColor="rgba(255, 255, 255, 0.05)" />
                </linearGradient>
              </defs>

              {/* Layer 1：外层硼硅玻璃双层封闭胶囊轮廓 */}
              <rect
                className={styles.vialOuterRim}
                x={7}
                y={7}
                width={36}
                height={161}
                rx={18}
                strokeWidth={1.3}
              />
              <rect
                className={styles.vialInnerBg}
                x={INNER_X}
                y={INNER_TOP}
                width={INNER_W}
                height={INNER_H}
                rx={INNER_R}
                fill={`url(#${innerBgId})`}
                strokeWidth={0.9}
              />

              {/* Layer 2：顶部与底部玻璃拱顶折射光晕 */}
              <ellipse cx={25} cy={17} rx={12} ry={8} fill={`url(#${capHighlightId})`} />
              <ellipse
                cx={25}
                cy={158.5}
                rx={11}
                ry={5}
                fill={
                  level === 'high'
                    ? 'rgba(251, 113, 133, 0.2)'
                    : level === 'mid'
                      ? 'rgba(251, 191, 36, 0.2)'
                      : 'var(--cd-prism-vial-base-glow)'
                }
              />
              <ellipse cx={25} cy={160} rx={9} ry={3.2} fill="rgba(255, 255, 255, 0.18)" />

              {/* Layer 3：严格裁剪在胶囊内腔中的浅水波双层液柱 + 焦散光纹 + 微气泡 + 弯月高光丝带 */}
              <g clipPath={`url(#${cavityClipId})`}>
                {liquidH > 0 && (
                  <>
                    {/* 后景镜像反相浅水波 */}
                    <path
                      ref={backWaveRef}
                      d={initialWave.backD}
                      fill={backWaveColor}
                      opacity={0.62}
                      data-testid="vial-wave-back"
                    />
                    {/* 前景主液柱：严格按 24 节点实时波面裁剪 */}
                    <g clipPath={`url(#${liqClipId})`}>
                      <rect
                        x={INNER_X}
                        y={INNER_TOP}
                        width={INNER_W}
                        height={INNER_H}
                        fill={`url(#${liqGradId})`}
                      />
                      <rect
                        x={INNER_X}
                        y={INNER_TOP}
                        width={INNER_W}
                        height={INNER_H}
                        fill={`url(#${cylShadeId})`}
                      />
                      <rect
                        x={INNER_X}
                        y={liquidY}
                        width={INNER_W}
                        height={Math.min(20, liquidH + 2)}
                        fill={`url(#${meniscusGlowId})`}
                      />
                      {/* 水下折射焦散光纹 */}
                      <path
                        ref={causticARef}
                        d={initialWave.causticAD}
                        fill="rgba(255, 255, 255, 0.16)"
                        data-testid="vial-caustic"
                      />
                      <path
                        ref={causticBRef}
                        d={initialWave.causticBD}
                        fill="rgba(255, 255, 255, 0.1)"
                      />
                      {/* 上浮微气泡与电离星尘 */}
                      {initialWave.bubbles.map((b, i) => (
                        <circle
                          key={i}
                          ref={(el) => {
                            bubbleRefs.current[i] = el;
                          }}
                          cx={b.cx}
                          cy={b.cy}
                          r={b.r}
                          fill="#ffffff"
                          opacity={b.opacity}
                        />
                      ))}
                    </g>

                    {/* 贴合实时前波顶线的弯月液面柔光 + 高光丝带 */}
                    <path
                      ref={crestGlowRef}
                      d={initialWave.crestD}
                      fill="none"
                      stroke={meniscusColor}
                      strokeWidth={2.6}
                      strokeLinecap="round"
                      opacity={0.72}
                    />
                    <path
                      ref={crestLineRef}
                      d={initialWave.crestD}
                      fill="none"
                      stroke="rgba(255, 255, 255, 0.92)"
                      strokeWidth={1.15}
                      strokeLinecap="round"
                      data-testid="vial-wave-crest"
                    />
                  </>
                )}
              </g>

              {/* Layer 4：玻璃壁前侧镜面反光与右内侧细高光 */}
              <rect
                x={11.8}
                y={17}
                width={2.6}
                height={141}
                rx={1.3}
                fill={`url(#${leftSpecId})`}
              />
              <rect
                x={36.8}
                y={20}
                width={1.15}
                height={134}
                rx={0.55}
                fill="rgba(255, 255, 255, 0.24)"
              />

              {/* Layer 5：右侧主次双级联动标尺（随液位点亮已淹没或临近刻度） */}
              {minorTicks.map((tk) => (
                <line
                  key={`m-${tk.ratio}`}
                  className={tk.lit ? styles.vialMinorTickLit : styles.vialMinorTick}
                  data-level={level}
                  x1={46}
                  y1={tk.y}
                  x2={48.5}
                  y2={tk.y}
                  strokeWidth={1}
                  strokeLinecap="round"
                />
              ))}
              {majorTicks.map((tk) => (
                <g
                  key={tk.ratio}
                  data-testid={`vial-tick-${Math.round(tk.ratio * 100)}`}
                  data-lit={tk.lit ? 'true' : 'false'}
                >
                  <line
                    className={tk.lit ? styles.vialScaleTickLit : styles.vialScaleTick}
                    data-level={level}
                    x1={46}
                    y1={tk.y}
                    x2={51.5}
                    y2={tk.y}
                    strokeWidth={tk.lit ? 1.5 : 1.1}
                    strokeLinecap="round"
                  />
                  <text
                    x={54}
                    y={tk.y + 3}
                    className={tk.lit ? styles.vialScaleTextLit : styles.vialScaleText}
                  >
                    {tk.label}
                  </text>
                </g>
              ))}
            </svg>
          </div>
        </div>

        {/* 右上：当前会话上下文构成明细（与左栏玻璃管等高对齐） */}
        <div className={styles.sectionCtx}>
          <div className={styles.sectionHeader}>
            <span className={styles.sectionTitle}>
              {tipParts ? (
                <>
                  <span className={styles.sectionTitleLabel}>{tipParts.label}</span>
                  <span className={styles.sectionTitleMetric}>
                    <span className={styles.sectionTitleUsed}>{tipParts.used}</span>
                    <span className={styles.sectionTitleTotal}>{tipParts.total}</span>
                  </span>
                </>
              ) : (
                tip
              )}
            </span>
            {cacheHitPct !== null && (
              <span className={styles.cacheTag} data-testid="context-cache-hit-rate">
                {t('ui.usage-tools.cache-hit-rate-short')} {cacheHitPct}%
              </span>
            )}
          </div>

          {totalCatTokens > 0 && (
            <div className={styles.ctxSpectrumTrack} aria-hidden="true">
              {categories
                .filter((c) => c.tokens > 0)
                .map((c) => {
                  const color = CAT_DOT_COLORS[c.key] ?? 'var(--cd-color-brand)';
                  const share = Math.max(2.5, (c.tokens / totalCatTokens) * 100);
                  return (
                    <span
                      key={c.key}
                      className={styles.ctxSpectrumSeg}
                      style={{ flexGrow: share, background: color }}
                    />
                  );
                })}
            </div>
          )}

          <div className={styles.ctxRows}>
            {categories.map((c) => {
              const color = CAT_DOT_COLORS[c.key] ?? 'var(--cd-color-brand)';
              return (
                <div key={c.key} className={styles.ctxRow}>
                  <span className={styles.ctxLabelWithDot}>
                    <span
                      className={styles.catDot}
                      style={{
                        background: color,
                        boxShadow: `0 0 6px color-mix(in srgb, ${color} 55%, transparent)`,
                      }}
                      aria-hidden="true"
                    />
                    <span>{c.label}</span>
                  </span>
                  <span className={styles.ctxRowLeader} aria-hidden="true" />
                  <span className={styles.ctxValue}>{formatTokens(c.tokens)}</span>
                </div>
              );
            })}
          </div>

          {basisRows.length > 0 && (
            <div className={styles.ctxBasisFoot}>
              {basisRows.map((row) => (
                <div key={row}>{row}</div>
              ))}
            </div>
          )}

          {offerLong && activeLong ? (
            <div className={styles.offerBox} data-testid="long-context-offer">
              <div>{t('ui.session-workspace.near-the-standard-window-cli-will-compact')}</div>
              <button
                type="button"
                className={styles.offerBtn}
                data-testid="long-context-enable"
                onClick={onEnableLong}
              >
                {t('ui.models.enable-long-context', formatContext(activeLong.full))}
              </button>
              {activeLong.priceNote ? (
                <div className={styles.noteDim}>{activeLong.priceNote}</div>
              ) : null}
              {longError ? (
                <div className={styles.offerErr} role="alert">
                  {longError}
                </div>
              ) : null}
            </div>
          ) : null}
        </div>
      </div>

      {/* 下半舱：横跨全宽展示当前底座分模型池配额矩阵 */}
      {visibleQuota && (
        <div className={styles.sectionQuota} data-testid="vial-quota-section">
          <div className={styles.sectionHeader}>
            <span className={styles.quotaBackendTitle} data-testid="vial-quota-backend">
              <EndpointIcon backend={activeBackend} size={13} decorative />
              <span className={styles.sectionTitle}>{backendName}</span>
              {entry?.plan && <Badge tone="neutral">{entry.plan}</Badge>}
              {hasExhausted && (
                <Badge tone="danger" data-testid="vial-quota-exhausted">
                  {t('ui.usage-tools.model-quota-exhausted')}
                </Badge>
              )}
            </span>
            <div className={styles.headerActions}>
              {updatedLabel && (
                <span className={styles.quotaUpdatedText} data-testid="vial-quota-updated">
                  {updatedLabel}
                </span>
              )}
              <IconButton
                size="sm"
                disabled={refreshingOne}
                label={t('ui.usage-tools.refresh-quota', backendName)}
                data-testid="vial-quota-refresh"
                onClick={() => void refreshTool(activeBackend)}
                icon={<RefreshCw size={12} className={refreshingOne ? styles.spin : undefined} />}
              />
            </div>
          </div>

          {activeWindows.length > 0 && (
            <ul
              className={styles.quotaList}
              data-grid={activeWindows.length >= 2 ? 'true' : undefined}
              aria-label={t('ui.usage-tools.endpoint-model-quota')}
              data-testid="usage-quota-windows"
            >
              {activeWindows.map((w) => {
                const usedPct = Math.round(w.usedPercent);
                const remainingPct = quotaRemainingPct(w.usedPercent);
                const label = quotaWindowShort(w.id, w.windowMinutes);
                const tone = poolToneFor(w, usedPct);
                const remainingText = t('ui.usage-tools.remaining', remainingPct);
                const remMatch = remainingText.match(/^(.*?)(\d+%.*)$/);
                return (
                  <li key={w.id} className={styles.quotaItem} data-testid="usage-quota-window">
                    <div className={styles.quotaRowHead}>
                      <span className={styles.quotaNameWrap}>
                        <span className={styles.quotaPoolDot} data-tone={tone} aria-hidden="true" />
                        <span className={styles.quotaRowName}>{label}</span>
                      </span>
                      {!w.expired && (
                        <span className={styles.quotaRowMeta}>
                          <span className={styles.quotaPctVal}>
                            {remMatch ? (
                              <>
                                <span className={styles.quotaRemPrefix}>{remMatch[1]}</span>
                                <span>{remMatch[2]}</span>
                              </>
                            ) : (
                              remainingText
                            )}
                          </span>
                        </span>
                      )}
                    </div>
                    {w.expired ? (
                      <div className={styles.quotaResetDim}>
                        {t('ui.usage-tools.window-reset-updates-after-next-use')}
                      </div>
                    ) : (
                      <div className={styles.quotaProgressRow}>
                        <div
                          className={styles.quotaTrack}
                          role="progressbar"
                          aria-valuemin={0}
                          aria-valuemax={100}
                          aria-valuenow={remainingPct}
                          aria-label={label}
                        >
                          <i
                            className={styles.quotaBarFill}
                            data-tone={tone}
                            style={{
                              width: remainingPct <= 0 ? '0%' : `${Math.max(4, remainingPct)}%`,
                            }}
                          />
                        </div>
                        {w.resetAt ? (
                          <span className={styles.quotaResetDim}>
                            {compactResetCountdown(w.resetAt, now)}
                          </span>
                        ) : null}
                      </div>
                    )}
                  </li>
                );
              })}
            </ul>
          )}

          {entry && activeWindows.length === 0 && (
            <div className={styles.noteDim} data-testid="vial-quota-empty">
              {t('ui.usage-tools.no-usable-quota-returned-yet')}
            </div>
          )}

          {cardState?.note?.tone === 'err' && (
            <div className={styles.noteErr}>{cardState.note.text}</div>
          )}
        </div>
      )}
    </div>
  );
};
