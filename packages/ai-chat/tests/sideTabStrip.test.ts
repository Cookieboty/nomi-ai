/**
 * 标签区（第二标签栏）的形态约束。
 *
 * 这一层不值得渲染整棵树去断言像素，只把「形态契约」钉在 CSS 上：
 *   · 标签本身是椭圆胶囊；
 *   · 选中态的光学动态（Prism Rim）是 1px 环，靠 mask-composite: exclude 掏出来；
 *   · 图片主题下标签栏是胶囊玻璃，四件套全挂 ::after；
 *   · 铺满时改成占满整行的容器，玻璃加厚到 10px。
 * 排版会被 prettier 折行，所以匹配前先归一化空白。
 */
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';

import { describe, expect, it } from 'vitest';

const read = (rel: string) => readFileSync(resolve(__dirname, '..', rel), 'utf8');
const squash = (css: string) => css.replace(/\s+/g, ' ');

const css = read('src/components/SideWorkspace/SideWorkspace.module.css');
const flat = squash(css);

describe('第二标签栏（标签区）', () => {
  it('标签本身是椭圆胶囊，不再是圆角方块', () => {
    const tabRule = /\.tab \{[^}]*\}/.exec(flat)?.[0] ?? '';
    expect(tabRule).toContain('border-radius: var(--cd-radius-full)');
    expect(tabRule).not.toContain('border-radius: var(--cd-radius-md)');
  });

  it('悬停与选中都不用背景色，改用 Prism Rim 边框动画', () => {
    // 悬停：只有文字色变化，不铺底
    // lookbehind 排除 `[data-chat-bg]) .tab:hover {…}`（里面写的是 background: transparent）
    const hover = /(?<!\) )\.tab:hover \{[^}]*\}/.exec(flat)?.[0] ?? '';
    expect(hover).not.toBe('');
    expect(hover).not.toContain('background');

    // 环本身是基础规则，悬停 / 选中只切动画与亮度
    const rim = /\.tab::before \{[^}]*\}/.exec(flat)?.[0] ?? '';
    expect(rim).not.toBe('');
    // 与 .inputWrapper::before 同一组令牌与同一个角度变量（对话框那套光效）
    expect(rim).toContain('conic-gradient');
    expect(rim).toContain('from var(--cd-flow-angle)');
    expect(rim).toContain('var(--cd-prism-flow-1)');
    expect(rim).toContain('var(--cd-prism-flow-2)');
    expect(rim).toContain('var(--cd-prism-flow-3)');
    // 掏成一圈 1px 描边：padding: 1px + mask exclude
    expect(rim).toContain('padding: 1px');
    expect(rim).toContain('mask-composite: exclude');
    expect(rim).toContain('pointer-events: none');
    // 默认不转：只有 hover / 选中才 running（持续动画）
    expect(rim).toContain('animation-play-state: paused');
    expect(flat).toMatch(/\.tab:hover::before \{[^}]*animation-play-state: running/);
    expect(flat).toMatch(/\.tab\[data-active\]::before \{[^}]*animation-play-state: running/);
    // 动画关键帧：驱动 @property --cd-flow-angle
    expect(flat).toMatch(/@keyframes cdTabPrismFlow \{[^}]*--cd-flow-angle: 360deg/);
  });

  it('图片主题：标签栏是胶囊玻璃，四件套全在 ::after 上', () => {
    const strip = /html\[data-chat-bg\]\) \.strip \{[^}]*\}/.exec(flat)?.[0] ?? '';
    expect(strip).not.toBe('');
    expect(strip).toContain('border-radius: var(--cd-radius-full)');
    // 本体不能有底色/模糊：玻璃走伪元素，否则与 ::after 的 45% 叠成 ≈70%
    expect(strip).toContain('background: transparent');

    const after = /html\[data-chat-bg\]\) \.strip::after \{[^}]*\}/.exec(flat)?.[0] ?? '';
    expect(after).not.toBe('');
    expect(after).toContain('background: var(--cd-overlay-surface)');
    expect(after).toContain('backdrop-filter: var(--cd-overlay-blur');
    expect(after).toContain('inset 0 0 0 1px var(--cd-panel-border)');
    expect(after).toContain('var(--cd-embed-shadow');
  });

  it('铺满时：占满整行 + 10px 毛玻璃（不再是胶囊）', () => {
    const full = /main-content--side-max\) > \.strip \{[^}]*\}/.exec(flat)?.[0] ?? '';
    expect(full).not.toBe('');
    expect(full).toContain('margin: 0');
    expect(full).toContain('border-radius: 0');

    const fullAfter = /main-content--side-max\) > \.strip::after \{[^}]*\}/.exec(flat)?.[0] ?? '';
    expect(fullAfter).not.toBe('');
    expect(fullAfter).toContain('border-radius: 0');
    // 面积大，3px 在整条通栏上看不出玻璃
    expect(fullAfter).toContain('backdrop-filter: blur(10px)');
    // 只画下边：上边贴着 titlebar
    expect(fullAfter).toContain('inset 0 -1px 0 var(--cd-panel-border)');
  });

  it('图片主题：选中标签不叠第二层 45%（双层叠加陷阱）', () => {
    const active = /html\[data-chat-bg\]\) \.tab\[data-active\] \{[^}]*\}/.exec(flat)?.[0] ?? '';
    expect(active).not.toBe('');
    // 透明底 + 1px 描边（::after），不靠填色区分选中
    expect(active).toContain('background: transparent');
    const activeBorder =
      /html\[data-chat-bg\]\) \.tab\[data-active\]::after \{[^}]*\}/.exec(flat)?.[0] ?? '';
    expect(activeBorder).toContain('inset 0 0 0 1px var(--cd-panel-border)');
    // 图片主题下悬停也不铺底
    const hoverImg = /html\[data-chat-bg\]\) \.tab:hover \{[^}]*\}/.exec(flat)?.[0] ?? '';
    expect(hoverImg).toContain('background: transparent');
  });
});
