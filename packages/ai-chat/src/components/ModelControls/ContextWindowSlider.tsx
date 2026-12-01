/**
 * 上下文窗口分档吸附滑杆（参考 obsidian-prism 棱镜能级滑杆）：
 * - 会话模式：64K · 128K · 标准档(200K/256K) · 512K · 1M（支持 2M 模型自动延伸至 2M），超上限置灰，超标准档变琥珀虹彩渐变；
 * - 全局设置模式：64K · 128K · 200K · 256K · 512K · 1M · 跟随模型上限(0)。
 */
import { formatContext, t } from '@nomi-ai/ui';
import React, { useRef, useState } from 'react';

import { usePrismRim } from '../../hooks/usePrismRim';

import styles from './index.module.css';
import { StarfieldSparkles } from './OpticalCapsuleTrack';

const CAPSULE_H = 26;

export interface ContextStop {
  tokens: number;
  label: string;
  disabled?: boolean;
  isStandard?: boolean;
  isOverStandard?: boolean;
  isUnlimited?: boolean;
}

export function buildSessionContextStops(
  standard: number,
  max: number,
  hasLongTier = true,
): ContextStop[] {
  const safeMax = Math.max(65_536, Math.round(max));
  const safeStd = Math.max(65_536, Math.min(safeMax, Math.round(standard)));
  const oneM = safeMax >= 900_000 && safeMax <= 1_100_000 ? safeMax : 1_048_576;

  const base: Array<{ tokens: number; label: string }> = [
    { tokens: 65_536, label: '64K' },
    { tokens: 131_072, label: '128K' },
    { tokens: 262_144, label: '256K' },
    { tokens: 524_288, label: '512K' },
    {
      tokens: oneM,
      label: safeMax >= 950_000 || safeMax < 900_000 ? '1M' : formatContext(safeMax),
    },
  ];
  if (safeMax > 1_100_000) {
    const twoM =
      safeMax >= 1_900_000 && safeMax <= 2_200_000 ? safeMax : Math.min(safeMax, 2_097_152);
    base.push({ tokens: twoM, label: twoM >= 1_900_000 ? '2M' : formatContext(twoM) });
  }

  // 标准档(200K/256K)放在第 3 槽位；若模型标准窗口恰好是 128K / 512K / 1M，则对齐并标为标准档
  const isStdPresetSlot = safeStd >= 180_000 && safeStd <= 320_000;
  const closeIdx = isStdPresetSlot
    ? 2
    : base.findIndex((s) => Math.abs(s.tokens - safeStd) <= safeStd * 0.16);
  const stops: ContextStop[] = [];
  if (closeIdx >= 0) {
    base.forEach((s, i) => {
      const tok = i === closeIdx ? safeStd : s.tokens;
      const lbl =
        i === closeIdx
          ? i === 1 && (tok === 128_000 || tok === 131_072)
            ? '128K'
            : i === 4 && tok >= 950_000 && tok <= 1_100_000
              ? '1M'
              : formatContext(safeStd)
          : s.label;
      stops.push({
        tokens: tok,
        label: lbl,
        isStandard: i === closeIdx && (hasLongTier || safeStd < safeMax),
      });
    });
  } else {
    base.forEach((s) => stops.push({ tokens: s.tokens, label: s.label }));
    stops.push({
      tokens: safeStd,
      label: formatContext(safeStd),
      isStandard: hasLongTier || safeStd < safeMax,
    });
    stops.sort((a, b) => a.tokens - b.tokens);
  }

  return stops.map((s) => ({
    ...s,
    disabled: s.tokens > safeMax,
    isOverStandard: hasLongTier && s.tokens > safeStd,
  }));
}

export const GLOBAL_CONTEXT_STOPS: ContextStop[] = [
  { tokens: 65_536, label: '64K' },
  { tokens: 128_000, label: '128K' },
  { tokens: 200_000, label: '200K' },
  { tokens: 262_144, label: '256K' },
  { tokens: 524_288, label: '512K' },
  { tokens: 1_048_576, label: '1M' },
  { tokens: 0, label: 'MAX', isUnlimited: true },
];

const nearestStopIndex = (stops: readonly ContextStop[], targetTokens: number): number => {
  if (targetTokens === 0) {
    const unlimitedIdx = stops.findIndex((s) => s.isUnlimited);
    if (unlimitedIdx >= 0) return unlimitedIdx;
  }
  let best = 0;
  let bestDiff = Infinity;
  stops.forEach((s, i) => {
    if (s.disabled || s.isUnlimited) return;
    const d = Math.abs(s.tokens - targetTokens);
    if (d < bestDiff) {
      bestDiff = d;
      best = i;
    }
  });
  return best;
};

export type ContextWindowSliderProps =
  | {
      mode?: 'session';
      standard: number;
      max: number;
      /** null 表示未显式锁定精确 token */
      value: number | null;
      /** 当前实际生效窗口（如开启了 on=true 但接口未单独回传 tokens 时为 full） */
      currentTokens?: number;
      defaultTokens: number;
      /** 是否显式覆盖了模型默认（控制拇指高亮与「恢复默认」按钮） */
      overridden?: boolean;
      hasLongTier?: boolean;
      priceNote?: string;
      disabled?: boolean;
      testIdPrefix?: string;
      onChange: (tokens: number | null) => void;
    }
  | {
      mode: 'global';
      value: number;
      disabled?: boolean;
      testIdPrefix?: string;
      onChange: (tier: number) => void;
    };

export const ContextWindowSlider: React.FC<ContextWindowSliderProps> = (props) => {
  const trackRef = useRef<HTMLDivElement>(null);
  const dragging = useRef(false);
  const [isDragging, setIsDragging] = useState(false);
  const [previewIdx, setPreviewIdx] = useState<number | null>(null);
  const boxRim = usePrismRim<HTMLDivElement>();

  const isGlobal = props.mode === 'global';
  const stops = isGlobal
    ? GLOBAL_CONTEXT_STOPS.map((s) =>
        s.isUnlimited ? { ...s, label: t('ui.models.context-tier-unlimited') } : s,
      )
    : buildSessionContextStops(props.standard, props.max, props.hasLongTier ?? true);

  const committedTokens = isGlobal
    ? props.value
    : (props.value ?? props.currentTokens ?? props.defaultTokens);
  const committedIdx = nearestStopIndex(stops, committedTokens);
  const activeIdx = previewIdx ?? committedIdx;
  const activeStop = stops[activeIdx] ?? stops[0];
  const last = Math.max(stops.length - 1, 1);
  const enabledMaxIdx = stops.reduce((acc, s, i) => (s.disabled ? acc : i), 0);

  const stopLeft = (i: number) =>
    `calc(${CAPSULE_H / 2}px + (100% - ${CAPSULE_H}px) * ${i / last})`;
  const fillWidth = (i: number) => `calc(${CAPSULE_H}px + (100% - ${CAPSULE_H}px) * ${i / last})`;
  const thumbLeft = (i: number) => `calc(3px + (100% - ${CAPSULE_H}px) * ${i / last})`;

  const indexAt = (clientX: number): number => {
    const r = trackRef.current?.getBoundingClientRect();
    if (!r || r.width <= CAPSULE_H) return activeIdx;
    const ratio = (clientX - r.left - CAPSULE_H / 2) / (r.width - CAPSULE_H);
    const raw = Math.round(Math.min(1, Math.max(0, ratio)) * last);
    if (!stops[raw]?.disabled) return raw;
    // 吸附到最近的非禁用刻度
    let best = activeIdx;
    let bestDist = Infinity;
    stops.forEach((s, i) => {
      if (s.disabled) return;
      const dist = Math.abs(i - raw);
      if (dist < bestDist) {
        bestDist = dist;
        best = i;
      }
    });
    return best;
  };

  const commitIdx = (i: number) => {
    const stop = stops[i];
    if (!stop || stop.disabled) return;
    setPreviewIdx(null);
    if (isGlobal) {
      if (stop.tokens !== props.value) props.onChange(stop.tokens);
    } else {
      if (stop.tokens !== props.value || !props.overridden) props.onChange(stop.tokens);
    }
  };

  const stepBy = (delta: number) => {
    if (props.disabled) return;
    let next = activeIdx + delta;
    while (next >= 0 && next < stops.length && stops[next]?.disabled) {
      next += delta > 0 ? 1 : -1;
    }
    if (next >= 0 && next < stops.length) commitIdx(next);
  };

  const prefix = props.testIdPrefix ?? (isGlobal ? 'models-context-tier' : 'context-window');
  const isOverridden = !isGlobal && (props.overridden ?? props.value !== null);
  const overStandard = !isGlobal && Boolean(activeStop?.isOverStandard);
  const hasDisabledStops = !isGlobal && stops.some((s) => s.disabled);

  const valueText = activeStop?.isUnlimited
    ? activeStop.label
    : formatContext(activeStop?.tokens ?? 0);

  const hintText = isGlobal
    ? t('ui.models.context-tier-slider-hint')
    : overStandard
      ? (props.priceNote ?? t('ui.models.long-context-costs-more'))
      : props.hasLongTier && props.priceNote
        ? `${t('ui.models.context-slider-standard-hint')} · ${props.priceNote}`
        : t('ui.models.context-slider-standard-hint');

  return (
    <div
      ref={boxRim.ref}
      className={
        isGlobal ? styles.ctxSliderGlobal : `${styles.longContextRow} ${styles.opticalBox}`
      }
      data-testid={`${prefix}-group`}
      data-over-standard={overStandard || undefined}
      onPointerMove={boxRim.onPointerMove}
      onPointerLeave={boxRim.onPointerLeave}
    >
      <div className={styles.longContextHead}>
        <span className={styles.longContextTitle}>
          <span className={styles.modelRowLabel}>
            {isGlobal ? t('ui.models.context-tier') : t('ui.models.context-limit-slider')}
          </span>
        </span>
        <span className={styles.opticalHeadRight}>
          <span
            className={`${styles.longContextRange} ${overStandard ? styles.opticalStateAmber : styles.opticalStateActive}`}
            data-testid={`${prefix}-value`}
          >
            {valueText}
          </span>
          {!isGlobal && isOverridden && !props.disabled && (
            <button
              type="button"
              className={styles.ctxRestoreBtn}
              data-testid={`${prefix}-restore`}
              onClick={() => props.onChange(null)}
            >
              {t('ui.providers-schedule.restore-defaults')}
            </button>
          )}
        </span>
      </div>

      <div className={styles.sliderWrap}>
        <div
          ref={trackRef}
          className={`${styles.slider} ${styles.capsuleSlider} ${props.disabled ? styles.sliderDisabled : ''}`}
          data-state="manual"
          data-dragging={isDragging ? 'true' : undefined}
          role="slider"
          tabIndex={props.disabled ? -1 : 0}
          aria-label={isGlobal ? t('ui.models.context-tier') : t('ui.models.context-limit-slider')}
          aria-disabled={props.disabled || undefined}
          aria-valuemin={0}
          aria-valuemax={enabledMaxIdx}
          aria-valuenow={activeIdx}
          aria-valuetext={valueText}
          data-testid={`${prefix}-slider`}
          onKeyDown={(e) => {
            if (props.disabled) return;
            if (e.key === 'ArrowRight' || e.key === 'ArrowUp') stepBy(1);
            else if (e.key === 'ArrowLeft' || e.key === 'ArrowDown') stepBy(-1);
            else if (e.key === 'Home') commitIdx(0);
            else if (e.key === 'End') commitIdx(enabledMaxIdx);
            else return;
            e.preventDefault();
          }}
          onPointerDown={(e) => {
            if (props.disabled) return;
            dragging.current = true;
            setIsDragging(true);
            e.currentTarget.setPointerCapture?.(e.pointerId);
            setPreviewIdx(indexAt(e.clientX));
          }}
          onPointerMove={(e) => {
            if (dragging.current && !props.disabled) setPreviewIdx(indexAt(e.clientX));
          }}
          onPointerUp={(e) => {
            if (!dragging.current) return;
            dragging.current = false;
            setIsDragging(false);
            commitIdx(indexAt(e.clientX));
          }}
          onPointerCancel={() => {
            dragging.current = false;
            setIsDragging(false);
            setPreviewIdx(null);
          }}
        >
          <span className={styles.capsuleTrack} />
          <span
            className={`${styles.capsuleFill} ${overStandard ? styles.capsuleFillLong : ''}`}
            style={{ width: fillWidth(activeIdx) }}
          >
            <StarfieldSparkles />
          </span>
          {stops.map((s, i) => (
            <span
              key={`${s.tokens}-${s.label}`}
              className={`${styles.sliderStop} ${i <= activeIdx && !s.disabled ? styles.sliderStopOn : ''} ${overStandard && i <= activeIdx ? styles.sliderStopLong : ''} ${s.disabled ? styles.sliderStopDisabled : ''}`}
              style={{ left: stopLeft(i) }}
              data-testid={`${prefix}-stop-${i}`}
            />
          ))}
          <span
            className={`${styles.capsuleThumb} ${overStandard ? styles.capsuleThumbLong : ''}`}
            style={{ left: thumbLeft(activeIdx) }}
          />
        </div>

        <div className={styles.sliderLabels} aria-hidden="true">
          {stops.map((s, i) => (
            <span
              key={`${s.tokens}-${s.label}`}
              className={`${styles.sliderLabel} ${i === activeIdx ? styles.sliderLabelOn : ''} ${overStandard && i === activeIdx ? styles.sliderLabelLong : ''} ${s.disabled ? styles.sliderLabelDisabled : ''}`}
              style={{ left: stopLeft(i) }}
              data-testid={`${prefix}-label-${i}`}
              onClick={() => {
                if (!props.disabled && !s.disabled) commitIdx(i);
              }}
            >
              {s.isStandard
                ? t('ui.models.context-standard-mark', s.label)
                : s.isUnlimited && i < stops.length - 1
                  ? s.label
                  : s.label}
            </span>
          ))}
        </div>
      </div>

      <span className={styles.longContextNote}>
        {hintText}
        {hasDisabledStops
          ? ` · ${t('ui.models.context-over-max-disabled', formatContext((props as { max: number }).max))}`
          : ''}
      </span>
    </div>
  );
};
