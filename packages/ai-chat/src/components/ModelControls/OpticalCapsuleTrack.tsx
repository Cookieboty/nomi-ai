/**
 * 光学胶囊滑杆的纯视觉内部纹理层（严格 clean-room 原创内联 SVG）：
 * - CrystalAutoBar：Auto / 默认跟随态下的整根斜切折光碎晶柱 + 顶部耀斑 + 右端锁定微标；
 * - StarfieldSparkles：手动选档态星河渐变胶囊内的闪烁十字星芒与微光星尘粒子。
 */
import React, { useId } from 'react';

import styles from './index.module.css';

export const CrystalAutoBar: React.FC = () => {
  const uid = useId().replace(/[^a-zA-Z0-9_-]/g, '');
  const gradMain = `crystal-main-${uid}`;
  const gradFacetA = `crystal-fa-${uid}`;
  const gradFacetB = `crystal-fb-${uid}`;
  const gradSheen = `crystal-sheen-${uid}`;

  return (
    <span
      className={styles.capsuleAutoCrystal}
      data-testid="slider-auto-crystal"
      aria-hidden="true"
    >
      <svg
        className={styles.crystalSvg}
        viewBox="0 0 260 22"
        preserveAspectRatio="none"
        focusable="false"
      >
        <defs>
          <linearGradient id={gradMain} x1="0%" y1="0%" x2="100%" y2="100%">
            <stop offset="0%" stopColor="rgba(120, 134, 156, 0.72)" />
            <stop offset="32%" stopColor="rgba(226, 232, 240, 0.9)" />
            <stop offset="68%" stopColor="rgba(255, 255, 255, 0.96)" />
            <stop offset="100%" stopColor="rgba(148, 163, 184, 0.78)" />
          </linearGradient>
          <linearGradient id={gradFacetA} x1="0%" y1="0%" x2="100%" y2="100%">
            <stop offset="0%" stopColor="rgba(255, 255, 255, 0.56)" />
            <stop offset="100%" stopColor="rgba(51, 65, 85, 0.34)" />
          </linearGradient>
          <linearGradient id={gradFacetB} x1="100%" y1="0%" x2="0%" y2="100%">
            <stop offset="0%" stopColor="rgba(15, 23, 42, 0.36)" />
            <stop offset="100%" stopColor="rgba(241, 245, 249, 0.42)" />
          </linearGradient>
          <linearGradient id={gradSheen} x1="0%" y1="0%" x2="0%" y2="100%">
            <stop offset="0%" stopColor="rgba(255, 255, 255, 0.85)" />
            <stop offset="55%" stopColor="rgba(255, 255, 255, 0.08)" />
            <stop offset="100%" stopColor="rgba(255, 255, 255, 0)" />
          </linearGradient>
        </defs>

        <rect x="0" y="0" width="260" height="22" fill={`url(#${gradMain})`} />
        {/* 多边形斜切碎晶折射面 */}
        <polygon points="0,0 44,0 26,22 0,22" fill={`url(#${gradFacetB})`} />
        <polygon points="44,0 92,0 64,22 26,22" fill={`url(#${gradFacetA})`} />
        <polygon points="92,0 146,0 120,22 64,22" fill={`url(#${gradFacetB})`} opacity="0.72" />
        <polygon points="146,0 198,0 176,22 120,22" fill={`url(#${gradFacetA})`} opacity="0.92" />
        <polygon points="198,0 260,0 260,22 176,22" fill={`url(#${gradFacetB})`} opacity="0.65" />
        <polygon points="122,0 168,12 214,0" fill="rgba(255, 255, 255, 0.35)" />
        <polygon points="34,22 84,10 114,22" fill="rgba(15, 23, 42, 0.28)" />
        {/* 顶部镜面耀斑与棱线微裂纹 */}
        <rect x="0" y="0" width="260" height="8.5" fill={`url(#${gradSheen})`} opacity="0.7" />
        <path
          d="M44 0 L26 22 M92 0 L64 22 M146 0 L120 22 M198 0 L176 22 M10 13 L62 7 L108 15 L174 6 L238 13"
          stroke="rgba(255, 255, 255, 0.54)"
          strokeWidth="0.9"
          fill="none"
        />
      </svg>
      <span className={styles.crystalPrismSheen} aria-hidden="true" />

      {/* 右侧只读跟锁微标（Auto 默认态标志） */}
      <svg
        className={styles.crystalLock}
        width="12"
        height="12"
        viewBox="0 0 16 16"
        fill="none"
        focusable="false"
      >
        <rect
          x="3.5"
          y="7"
          width="9"
          height="6.5"
          rx="1.6"
          stroke="currentColor"
          strokeWidth="1.4"
        />
        <path
          d="M5.5 7V5a2.5 2.5 0 0 1 5 0v2"
          stroke="currentColor"
          strokeWidth="1.4"
          strokeLinecap="round"
        />
        <circle cx="8" cy="10.2" r="0.9" fill="currentColor" />
      </svg>
    </span>
  );
};

export const StarfieldSparkles: React.FC = () => (
  <svg
    className={styles.starfieldSvg}
    viewBox="0 0 260 22"
    preserveAspectRatio="xMinYMid slice"
    aria-hidden="true"
    focusable="false"
  >
    {/* 四角星芒 */}
    <path
      className={styles.starFlare}
      d="M46 5 L47.1 8 L50.1 9.1 L47.1 10.2 L46 13.2 L44.9 10.2 L41.9 9.1 L44.9 8 Z"
      fill="#ffffff"
    />
    <path
      className={styles.starFlareAlt}
      d="M148 8.5 L149 11 L151.5 12 L149 13 L148 15.5 L147 13 L144.5 12 L147 11 Z"
      fill="#ffffff"
    />
    <path
      className={styles.starFlare}
      d="M210 4.5 L210.9 6.8 L213.2 7.7 L210.9 8.6 L210 10.9 L209.1 8.6 L206.8 7.7 L209.1 6.8 Z"
      fill="#ffffff"
    />
    {/* 散落星尘微粒 */}
    <circle className={styles.starDustA} cx="24" cy="12.5" r="1.05" fill="rgba(255,255,255,0.72)" />
    <circle className={styles.starDustB} cx="74" cy="15.5" r="1.25" fill="rgba(255,255,255,0.85)" />
    <circle className={styles.starDustC} cx="96" cy="6" r="0.95" fill="rgba(255,255,255,0.62)" />
    <circle className={styles.starDustA} cx="122" cy="16" r="1.1" fill="rgba(255,255,255,0.78)" />
    <circle className={styles.starDustB} cx="176" cy="6" r="1.2" fill="rgba(255,255,255,0.88)" />
    <circle
      className={styles.starDustC}
      cx="188"
      cy="16.5"
      r="0.85"
      fill="rgba(255,255,255,0.66)"
    />
    <circle
      className={styles.starDustA}
      cx="236"
      cy="13.5"
      r="1.05"
      fill="rgba(255,255,255,0.82)"
    />
  </svg>
);
