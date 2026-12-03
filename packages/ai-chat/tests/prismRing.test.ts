/**
 * 「边框光效 = 交互态的唯一语言」的形态契约。
 *
 * 背景：应用里所有的 hover / 选中 / 聚焦都统一用一圈 conic-gradient 流光（Prism Flow），
 * 与对话框输入框 `.inputWrapper::before` 同一套令牌与角度变量。
 * 这里钉住三件事，防止有人又退回「换背景色 / 加实色光圈」的做法：
 *   1. 共享类 `cd-prism-ring` 存在且形态正确；
 *   2. 欢迎页卡片与搜索框接了共享类，且不再有背景色 hover；
 *   3. 聚焦不再用 accent 实色边框 + 3px box-shadow 光圈。
 */
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';

import { repoPath } from '@nomi-ai/repo-paths';
import { describe, expect, it } from 'vitest';

const readUi = (rel: string) => readFileSync(repoPath(`packages/ui/src/${rel}`), 'utf8');
const readChat = (rel: string) => readFileSync(resolve(__dirname, '..', rel), 'utf8');
const squash = (css: string) => css.replace(/\s+/g, ' ');

const base = squash(readUi('styles/base.css'));
const newTab = squash(readChat('src/components/SideWorkspace/NewTabPage.module.css'));
const newTabTsx = readChat('src/components/SideWorkspace/NewTabPage.tsx');

describe('共享边框光效 cd-prism-ring', () => {
  it('是 conic-gradient 角度动画（与对话框输入框同一套令牌）', () => {
    const ring = /\.cd-prism-ring::before \{[^}]*\}/.exec(base)?.[0] ?? '';
    expect(ring).not.toBe('');
    expect(ring).toContain('conic-gradient');
    expect(ring).toContain('from var(--cd-flow-angle)');
    expect(ring).toContain('var(--cd-prism-flow-1)');
    expect(ring).toContain('var(--cd-prism-flow-2)');
    expect(ring).toContain('var(--cd-prism-flow-3)');
    // 掏成一圈描边：不填色
    expect(ring).toContain('padding: 1.5px');
    expect(ring).toContain('mask-composite: exclude');
    expect(ring).toContain('pointer-events: none');
    // 默认不烧 GPU
    expect(ring).toContain('opacity: 0');
    expect(ring).toContain('animation-play-state: paused');
  });

  it('hover / 聚焦 / 选中都起持续动画，禁用元素不亮', () => {
    expect(base).toMatch(
      /\.cd-prism-ring:hover:not\(:disabled\)::before[^}]*animation-play-state: running/,
    );
    expect(base).toMatch(/\.cd-prism-ring:focus-within::before[^}]*animation-play-state: running/);
    expect(base).toMatch(
      /\.cd-prism-ring\[data-prism-active='true'\]::before[^}]*animation-play-state: running/,
    );
    expect(base).toMatch(/@keyframes cdPrismRingFlow \{[^}]*--cd-flow-angle: 360deg/);
  });

  it('降低动态偏好下退化成静态描边', () => {
    expect(base).toMatch(
      /prefers-reduced-motion: reduce\) \{[^}]*\.cd-prism-ring::before \{[^}]*animation: none/,
    );
  });
});

describe('欢迎页（侧边栏工作区）', () => {
  it('卡片与搜索框都接了共享光环类', () => {
    expect(newTabTsx).toContain('`${styles.card} cd-prism-ring`');
    expect(newTabTsx).toContain('`${styles.searchWrap} cd-prism-ring`');
  });

  it('卡片 hover 不再换底色 / 不再换强调边框色', () => {
    // 只取基础规则：用「} 或开头」锚定，排除 `html[data-chat-bg]) .card:hover`（图片主题那条）
    const hover = /(?:^|\}) \.card:hover \{([^}]*)\}/.exec(newTab)?.[1] ?? '';
    expect(hover).not.toBe('');
    expect(hover).not.toContain('background');
    expect(hover).not.toContain('--cd-color-accent-strong');
    // 图片主题那条也不能再叠一层 hover 蒙版
    const imgHover = /data-chat-bg\]\) \.card:hover \{([^}]*)\}/.exec(newTab)?.[1] ?? '';
    expect(imgHover).not.toBe('');
    expect(imgHover).not.toContain('background');
  });

  it('搜索框聚焦不再用 accent 实色边框 + 3px 实色光圈', () => {
    const focus = /\.searchWrap:focus-within \{[^}]*\}/.exec(newTab)?.[0] ?? '';
    expect(focus).not.toBe('');
    expect(focus).not.toContain('--cd-color-accent-strong');
    expect(focus).not.toContain('box-shadow');
  });

  it('卡片自带定位基准（光环是绝对定位铺出来的）', () => {
    const card = /(?:^|\}) \.card \{([^}]*)\}/.exec(newTab)?.[1] ?? '';
    expect(card).toContain('position: relative');
  });
});
