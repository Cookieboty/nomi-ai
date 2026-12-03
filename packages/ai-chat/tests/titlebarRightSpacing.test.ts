/**
 * 标题栏右端：会话详情按钮紧挨文件栏开关（隔一个图标按钮间距），不再空出一大段（mac 上曾 ~40px）；
 * Windows / Linux 的开关排在自绘窗口按钮左边，同一个式子不会压到最小化 / 最大化 / 关闭。
 * happy-dom 没有布局，这里按 panels.css 的声明核对式子（真实排版用 Chrome 量过：间距 4px）。
 */
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';

import { describe, expect, it } from 'vitest';

const css = readFileSync(resolve(__dirname, '../src/components/TitleBar/panels.css'), 'utf8')
  .replace(/\/\*[\s\S]*?\*\//g, '')
  .replace(/\s+/g, ' ');

function rule(selector: string): string {
  const esc = selector.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  const m = new RegExp(`(?:^|\\}|,)\\s*${esc}\\s*(?:,[^{]*)?\\{([^}]*)\\}`).exec(css);
  if (!m) throw new Error(`panels.css 缺少 ${selector}`);
  return m[1]!;
}

describe('titlebar right edge spacing', () => {
  it('places the rail toggle by platform: normal inset on macOS, left of the window controls elsewhere', () => {
    expect(rule('.app-titlebar')).toContain('--cd-titlebar-rail-toggle-right: var(--cd-space-1)');
    expect(rule("html[data-platform]:not([data-platform='darwin']) .app-titlebar")).toContain(
      '--cd-titlebar-rail-toggle-right: var(--cd-titlebar-window-controls-w, 140px)',
    );
    expect(rule('.app-titlebar-rail-toggle')).toContain(
      'right: var(--cd-titlebar-rail-toggle-right)',
    );
  });

  it('主列铺满整宽（标题居中），右侧让位改由操作区的末尾外边距承担', () => {
    // 会话标题要在整条顶栏里绝对居中：主列不再按对话列左边界定位
    const main = rule('.app-titlebar-main');
    expect(main).toContain('left: 0');
    expect(main).toContain('padding-inline: 0');
    // 原先写在外层主列 right 上的让位，现在落到操作区（同一个取较大者的式子）
    const actions = rule('.app-titlebar-actions');
    expect(actions).toMatch(/margin-inline-end: max\( var\(--titlebar-main-right, 0px\), calc\(/);
    expect(actions).toContain(
      'var(--cd-titlebar-rail-toggle-right) + var(--cd-titlebar-rail-toggle-w, 0px) + var(--cd-space-1)',
    );
    // 主列铺满后左侧那条短分隔线会跑到窗口最左边，只留给分栏列
    expect(css).not.toContain('.app-titlebar-main::before');
    expect(css).toContain('.app-titlebar-column::before');
  });

  it('the side tab strip in the center slot stops one icon gap left of the toggle / window controls', () => {
    const pad = rule('.app-titlebar[data-center]:not([data-files]) .app-titlebar-center');
    // 让出的宽度扣掉中栏右边到窗口右边已有的距离，不叠加；至少 space-2（Chrome 实测：mac / Windows 都隔 4px）
    expect(pad).toMatch(/padding-inline-end: max\( var\(--cd-space-2\), calc\(/);
    expect(pad).toContain(
      'var(--cd-titlebar-rail-toggle-right) + var(--cd-titlebar-rail-toggle-w, 0px) + var(--cd-space-1) - (100vw - var(--titlebar-center-left, 0px) - var(--titlebar-center-w, 0px))',
    );
    expect(pad).not.toContain('space-8');
  });

  it('the right split pane directly yields space for the right-edge controls using --titlebar-pane-1-right', () => {
    const splitRight = rule(".app-titlebar-split-pane[data-pane-index='1']");
    expect(splitRight).toMatch(/padding-inline-end: max\( var\(--cd-space-2\), calc\(/);
    expect(splitRight).toContain(
      'var(--cd-titlebar-rail-toggle-right) + var(--cd-titlebar-rail-toggle-w, 0px) + var(--cd-space-1) - var(--titlebar-pane-1-right, 0px)',
    );
  });
});

describe('titlebar 居中标题与左侧工具组的三个约束', () => {
  const appCss = readFileSync(resolve(__dirname, '../src/App.css'), 'utf8')
    .replace(/\/\*[\s\S]*?\*\//g, '')
    .replace(/\s+/g, ' ');

  function appRule(selector: string): string {
    const esc = selector.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
    const m = new RegExp(`(?:^|\\}|,)\\s*${esc}\\s*(?:,[^{]*)?\\{([^}]*)\\}`).exec(appCss);
    if (!m) throw new Error(`App.css 缺少 ${selector}`);
    return m[1]!;
  }

  it('标题居中不能用 transform：它会成为后代 fixed 菜单的包含块，让菜单跑偏', () => {
    const title = appRule('.app-titlebar-title');
    expect(title).not.toContain('transform');
    // left/right 锚在主会话列与左右工具边界上 + width:fit-content + margin-inline:auto
    expect(title).toContain(
      'left: max(var(--titlebar-main-left, 0px), var(--cd-titlebar-lead-right, 0px))',
    );
    expect(title).toMatch(/right: calc\( max\( var\(--titlebar-main-right/);
    expect(title).toContain('width: fit-content');
    expect(title).toContain('margin-inline: auto');
  });

  it('标题只在自己的列里居中：同时让开左侧工具组与右侧操作区、不叠加重复内边距', () => {
    const title = appRule('.app-titlebar-title');
    expect(title).not.toContain('calc(100% - 2 * max(');
    expect(title).toContain('max-width: 100%');
    // 右侧必须把主会话列边界 / 开关留白与操作区宽度相加
    expect(title).toContain('var(--cd-titlebar-actions-w, 0px)');
    expect(title).toContain('var(--cd-titlebar-rail-toggle-right, 0px)');
    // Windows / Linux 不再给 .app-titlebar-main 叠加重复 padding-right（由 .app-titlebar-actions 统一让位）
    expect(appCss).not.toMatch(
      /html\[data-platform\]:not\(\[data-platform='darwin'\]\)\s*\.app-titlebar-main\s*\{[^}]*padding-right/,
    );
  });

  it('工作空间路径不再被 10rem 截断', () => {
    const cwd = appRule('.app-titlebar-session-cwd');
    expect(cwd).toContain('max-width: none');
    expect(cwd).not.toContain('max-width: 10rem');
  });

  it('macOS 全屏：红绿灯位留白收掉，普通视窗仍保留 78px', () => {
    expect(appRule('.app-titlebar-lead')).toContain('left: 78px');
    const full = readFileSync(resolve(__dirname, '../src/App.css'), 'utf8').replace(/\s+/g, ' ');
    expect(full).toMatch(
      /html\[data-platform='darwin'\]\[data-window-fullscreen\] \.app-titlebar-lead \{ left: var\(--cd-space-2\)/,
    );
  });
});
