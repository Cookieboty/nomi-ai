/** 思考深度光学胶囊舱滑杆（内嵌碎晶 Auto 态与星河能量手动档位态） */
import { t } from '@nomi-ai/ui';
import React, { useRef, useState } from 'react';

import { thinkingLevelLabel } from './effortLabel';
import styles from './index.module.css';
import { CrystalAutoBar, StarfieldSparkles } from './OpticalCapsuleTrack';

/** 光学胶囊轨道高 & 内嵌拇指槽宽 */
const CAPSULE_H = 22;

/**
 * 分档光学胶囊滑杆：
 * - 当未设定默认/具体档位（value === null，如 CLI 按模型自动决策）或处于只读自动调度态（lockedAuto，如 Orchestrator）时，
 *   展示整根斜切折光碎晶柱 + 锁定微标（Auto 态）；
 * - 当有明确档位（默认档或手选档）或正处于拖拽预览中时，展示深邃内凹槽 + 星河粒子发光渐变成条 + 右端纯白高光圆球。
 * - 非 lockedAuto 下点击 / 拖动吸附到最近一档，点档位名直接选，键盘 ← → Home End 调档。
 */
export const EffortSlider: React.FC<{
  levels: readonly string[];
  value: string | null;
  /** 是否为系统只读自动调度态（如 Orchestrator 自动调度子模型），不可手调 */
  lockedAuto?: boolean;
  onPreview: (e: string | null) => void;
  onCommit: (e: string) => void;
  /** 档位显示名。缺省用思考深度的文案（与 agent 的滑杆相同） */
  labelFor?: (id: string) => string;
}> = ({
  levels,
  value,
  lockedAuto = false,
  onPreview,
  onCommit,
  labelFor = thinkingLevelLabel,
}) => {
  const trackRef = useRef<HTMLDivElement>(null);
  const dragging = useRef(false);
  const [isDragging, setIsDragging] = useState(false);
  const idx = !lockedAuto && value ? levels.indexOf(value) : -1;
  const last = Math.max(levels.length - 1, 1);
  const isManual = !lockedAuto && idx >= 0;
  // 第 i 档圆心在「轨道宽 - CAPSULE_H」区间内的坐标，两端留足 CAPSULE_H/2 让圆球完全贴合胶囊端头
  const stopLeft = (i: number) =>
    `calc(${CAPSULE_H / 2}px + (100% - ${CAPSULE_H}px) * ${i / last})`;
  const fillWidth = (i: number) => `calc(${CAPSULE_H}px + (100% - ${CAPSULE_H}px) * ${i / last})`;
  const thumbLeft = (i: number) => `calc(3px + (100% - ${CAPSULE_H}px) * ${i / last})`;

  const levelAt = (clientX: number): string => {
    const r = trackRef.current?.getBoundingClientRect();
    if (!r || r.width <= CAPSULE_H) return levels[Math.max(idx, 0)];
    const ratio = (clientX - r.left - CAPSULE_H / 2) / (r.width - CAPSULE_H);
    return levels[Math.round(Math.min(1, Math.max(0, ratio)) * last)];
  };

  const step = (to: number) => {
    if (lockedAuto || levels.length === 0) return;
    const e = levels[Math.min(levels.length - 1, Math.max(0, to))];
    if (e !== value || !isManual) onCommit(e);
  };

  return (
    <div className={styles.sliderWrap}>
      <div
        ref={trackRef}
        className={`${styles.slider} ${styles.capsuleSlider} ${lockedAuto ? styles.sliderDisabled : ''}`}
        data-state={isManual ? 'manual' : 'auto'}
        data-dragging={isDragging ? 'true' : undefined}
        role="slider"
        tabIndex={lockedAuto ? -1 : 0}
        aria-label={t('ui.chat-settings.reasoning-effort')}
        aria-disabled={lockedAuto || undefined}
        aria-valuemin={0}
        aria-valuemax={Math.max(levels.length - 1, 0)}
        aria-valuenow={idx < 0 ? undefined : idx}
        aria-valuetext={
          lockedAuto ? 'Auto' : value ? labelFor(value) : t('ui.providers-schedule.default')
        }
        data-testid="effort-slider"
        onKeyDown={(e) => {
          if (lockedAuto || levels.length === 0) return;
          if (e.key === 'ArrowRight' || e.key === 'ArrowUp') step(idx < 0 ? 0 : idx + 1);
          else if (e.key === 'ArrowLeft' || e.key === 'ArrowDown') step(idx < 0 ? 0 : idx - 1);
          else if (e.key === 'Home') step(0);
          else if (e.key === 'End') step(levels.length - 1);
          else return;
          e.preventDefault();
        }}
        onPointerDown={(e) => {
          if (lockedAuto || levels.length === 0) return;
          dragging.current = true;
          setIsDragging(true);
          e.currentTarget.setPointerCapture?.(e.pointerId);
          onPreview(levelAt(e.clientX));
        }}
        onPointerMove={(e) => {
          if (!lockedAuto && dragging.current) onPreview(levelAt(e.clientX));
        }}
        onPointerUp={(e) => {
          if (!dragging.current) return;
          dragging.current = false;
          setIsDragging(false);
          if (!lockedAuto && levels.length > 0) onCommit(levelAt(e.clientX));
        }}
        onPointerCancel={() => {
          dragging.current = false;
          setIsDragging(false);
          onPreview(null);
        }}
      >
        <span className={styles.capsuleTrack} />
        {isManual ? (
          <span
            className={styles.capsuleFill}
            style={{ width: fillWidth(idx) }}
            data-testid="effort-slider-fill"
          >
            <StarfieldSparkles />
          </span>
        ) : (
          <CrystalAutoBar />
        )}
        {!lockedAuto &&
          levels.map((l, i) => (
            <span
              key={l}
              className={`${styles.sliderStop} ${isManual && i <= idx ? styles.sliderStopOn : ''}`}
              style={{ left: stopLeft(i) }}
              data-testid={`effort-${l}`}
            />
          ))}
        {isManual && (
          <span
            className={styles.capsuleThumb}
            style={{ left: thumbLeft(idx) }}
            data-testid="effort-slider-thumb"
          />
        )}
      </div>
      {/* 档位名：鼠标直接点选（键盘走滑杆本身，这里不进 Tab 顺序） */}
      {!lockedAuto && levels.length > 0 && (
        <div className={styles.sliderLabels} aria-hidden="true">
          {levels.map((l, i) => (
            <span
              key={l}
              className={`${styles.sliderLabel} ${i === idx ? styles.sliderLabelOn : ''}`}
              style={{ left: stopLeft(i) }}
              onClick={() => {
                if (l !== value || !isManual) onCommit(l);
              }}
            >
              {labelFor(l)}
            </span>
          ))}
        </div>
      )}
    </div>
  );
};
