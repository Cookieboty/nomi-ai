// @vitest-environment happy-dom
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';

import { act, cleanup, fireEvent, render } from '@testing-library/react';
import React, { useState } from 'react';
import { afterEach, expect, it, vi } from 'vitest';

import { AppTitleBar } from '../src/components/TitleBar';
import { TitlebarContent, TitlebarPanelsProvider } from '../src/components/TitleBar/panels';

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  delete document.documentElement.dataset.platform;
  delete document.documentElement.dataset.windowFullscreen;
});

it('keeps panel controls interactive after moving them into the desktop titlebar', () => {
  document.documentElement.dataset.platform = 'darwin';
  const Counter = () => {
    const [n, setN] = useState(0);
    return (
      <TitlebarContent name="files">
        <button onClick={() => setN(n + 1)}>{n}</button>
      </TitlebarContent>
    );
  };
  const r = render(
    <TitlebarPanelsProvider>
      <div className="ai-chat-app">
        <AppTitleBar sidebarCollapsed={false} filesOpen onToggleSidebar={() => {}} />
        <aside data-testid="files-rail">
          <Counter />
        </aside>
      </div>
    </TitlebarPanelsProvider>,
  );
  const button = r.getByRole('button', { name: '0' });
  expect(button.closest('[data-titlebar-slot="files"]')).toBeTruthy();
  expect(r.getByTestId('files-rail').contains(button)).toBe(false);
  fireEvent.click(button);
  expect(button.textContent).toBe('1');
});

it('recomputes titlebar boundaries from real panel sizes after a resize', () => {
  let resize: (() => void) | undefined;
  vi.stubGlobal(
    'ResizeObserver',
    class {
      constructor(fn: () => void) {
        resize = fn;
      }
      observe() {}
      disconnect() {}
    },
  );
  let sidebarWidth = 260;
  vi.spyOn(HTMLElement.prototype, 'getClientRects').mockImplementation(function (
    this: HTMLElement,
  ) {
    return [this.getBoundingClientRect()] as unknown as DOMRectList;
  });
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (
    this: HTMLElement,
  ) {
    const id = this.dataset.testid;
    const left =
      id === 'files-rail'
        ? 900
        : id === 'side-workspace'
          ? 650
          : id === 'sidebar-panel'
            ? 52
            : 52 + sidebarWidth;
    const right =
      id === 'sidebar-panel'
        ? 52 + sidebarWidth
        : id === 'chat-column'
          ? 650
          : id === 'side-workspace'
            ? 900
            : 1160;
    return {
      x: left,
      y: 38,
      left,
      right,
      top: 38,
      bottom: 800,
      width: right - left,
      height: 762,
      toJSON: () => ({}),
    };
  });
  const r = render(
    <div className="ai-chat-app">
      <AppTitleBar sidebarCollapsed={false} onToggleSidebar={() => {}} />
      <div data-testid="sidebar-panel" />
      <div data-testid="workspace-card">
        <div data-testid="chat-column" />
        <div data-testid="side-workspace" />
        <aside data-testid="files-rail" />
      </div>
    </div>,
  );
  const bar = r.getByTestId('app-titlebar');
  expect(bar.style.getPropertyValue('--titlebar-main-left')).toBe('312px');
  sidebarWidth = 360;
  act(() => resize?.());
  expect(bar.style.getPropertyValue('--titlebar-main-left')).toBe('412px');
  expect(bar.style.getPropertyValue('--titlebar-files-left')).toBe('900px');
});

it('aligns the title after the lazy settings panel mounts', async () => {
  const r = render(
    <div className="ai-chat-app">
      <AppTitleBar sidebarCollapsed={false} onToggleSidebar={() => {}} />
    </div>,
  );
  const overlay = document.createElement('div');
  overlay.className = 'settings-workspace';
  const settings = document.createElement('div');
  settings.dataset.testid = 'settings-view';
  const main = document.createElement('main');
  const rect = {
    left: 248,
    right: 1200,
    width: 952,
    top: 38,
    bottom: 800,
    height: 762,
    x: 248,
    y: 38,
    toJSON: () => ({}),
  };
  main.getBoundingClientRect = () => rect;
  main.getClientRects = () => [rect] as unknown as DOMRectList;
  settings.append(main);
  overlay.append(settings);
  await act(async () => {
    r.container.querySelector('.ai-chat-app')!.append(overlay);
    await new Promise((resolve) => setTimeout(resolve, 0));
  });
  expect(r.getByTestId('app-titlebar').style.getPropertyValue('--titlebar-main-left')).toBe(
    '248px',
  );
});

it('keeps session controls above the chat when the files rail opens or closes', () => {
  document.documentElement.dataset.platform = 'darwin';
  const Scene = ({ filesOpen }: { filesOpen: boolean }) => (
    <TitlebarPanelsProvider>
      <div className="ai-chat-app">
        <AppTitleBar sidebarCollapsed={false} filesOpen={filesOpen} onToggleSidebar={() => {}} />
        <TitlebarContent name="session">
          <button>Session controls</button>
        </TitlebarContent>
      </div>
    </TitlebarPanelsProvider>
  );
  const r = render(<Scene filesOpen={false} />);
  for (const filesOpen of [false, true, false]) {
    r.rerender(<Scene filesOpen={filesOpen} />);
    const controls = r.getByRole('button', { name: 'Session controls' });
    expect(controls.closest('.app-titlebar-main')).toBeTruthy();
    expect(controls.closest('.app-titlebar-files')).toBeNull();
  }
});

it('never lets titlebar-main-left cross left of the sidebar/card edge during transient transform animations and re-syncs when settled', () => {
  let chatOffset = -16; // 模拟从全屏回到分栏瞬间的 translate3d(-16px, 0, 0) 偏移
  vi.spyOn(HTMLElement.prototype, 'getClientRects').mockImplementation(function (
    this: HTMLElement,
  ) {
    return [this.getBoundingClientRect()] as unknown as DOMRectList;
  });
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (
    this: HTMLElement,
  ) {
    const id = this.dataset.testid;
    const left =
      id === 'sidebar-panel'
        ? 52
        : id === 'workspace-card'
          ? 312
          : id === 'chat-column'
            ? 312 + chatOffset
            : id === 'side-workspace'
              ? 720 + chatOffset
              : 0;
    const right =
      id === 'sidebar-panel'
        ? 312
        : id === 'chat-column'
          ? 720 + chatOffset
          : id === 'side-workspace'
            ? 1200
            : 1200;
    return {
      x: left,
      y: 38,
      left,
      right,
      top: 38,
      bottom: 800,
      width: right - left,
      height: 762,
      toJSON: () => ({}),
    };
  });

  const r = render(
    <div className="ai-chat-app">
      <AppTitleBar sidebarCollapsed={false} centerOpen onToggleSidebar={() => {}} />
      <div data-testid="sidebar-panel" />
      <div data-testid="workspace-card">
        <div data-testid="chat-column" />
        <div data-testid="side-workspace" />
      </div>
    </div>,
  );

  const bar = r.getByTestId('app-titlebar');
  // 即使动画首帧 chat-column 有 -16px 负偏移，标题左边界也严格对齐卡片/侧栏边缘 312px，绝不向左越界
  expect(bar.style.getPropertyValue('--titlebar-main-left')).toBe('312px');
  expect(bar.style.getPropertyValue('--titlebar-center-left')).toBe('704px');

  // 动画结束清掉 transform 并派发 nomi:layout-settled，无需拖动下方分割线即可自动精准归位到 720px
  chatOffset = 0;
  act(() => {
    window.dispatchEvent(new Event('nomi:layout-settled'));
  });
  expect(bar.style.getPropertyValue('--titlebar-main-left')).toBe('312px');
  expect(bar.style.getPropertyValue('--titlebar-center-left')).toBe('720px');
});

it('ignores floating sidebar-panel when computing titlebar-main-left', async () => {
  vi.spyOn(HTMLElement.prototype, 'getClientRects').mockImplementation(function (
    this: HTMLElement,
  ) {
    return [this.getBoundingClientRect()] as unknown as DOMRectList;
  });
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (
    this: HTMLElement,
  ) {
    const id = this.dataset.testid;
    const left = 52;
    const right = id === 'sidebar-panel' ? 312 : 1160;
    return {
      x: left,
      y: 38,
      left,
      right,
      top: 38,
      bottom: 800,
      width: right - left,
      height: 762,
      toJSON: () => ({}),
    };
  });

  const r = render(
    <div className="ai-chat-app">
      <AppTitleBar sidebarCollapsed onToggleSidebar={() => {}} />
      <aside data-testid="chat-sidebar" />
      <div data-testid="workspace-card">
        <div data-testid="chat-column" />
      </div>
    </div>,
  );
  const bar = r.getByTestId('app-titlebar');
  expect(bar.style.getPropertyValue('--titlebar-main-left')).toBe('52px');

  const floating = document.createElement('div');
  floating.dataset.testid = 'sidebar-panel';
  floating.dataset.floating = 'true';
  await act(async () => {
    r.getByTestId('chat-sidebar').append(floating);
    await new Promise((resolve) => setTimeout(resolve, 0));
  });
  expect(bar.style.getPropertyValue('--titlebar-main-left')).toBe('52px');

  await act(async () => {
    floating.remove();
    await new Promise((resolve) => setTimeout(resolve, 0));
  });
  expect(bar.style.getPropertyValue('--titlebar-main-left')).toBe('52px');
});

it('skips layout measurement on non-layout transitions and chat/floating DOM mutations', async () => {
  vi.spyOn(HTMLElement.prototype, 'getClientRects').mockImplementation(function (
    this: HTMLElement,
  ) {
    return [this.getBoundingClientRect()] as unknown as DOMRectList;
  });
  const rectSpy = vi
    .spyOn(HTMLElement.prototype, 'getBoundingClientRect')
    .mockImplementation(() => ({
      x: 52,
      y: 38,
      left: 52,
      right: 1160,
      top: 38,
      bottom: 800,
      width: 1108,
      height: 762,
      toJSON: () => ({}),
    }));

  const r = render(
    <div className="ai-chat-app">
      <AppTitleBar sidebarCollapsed onToggleSidebar={() => {}} />
      <aside data-testid="chat-sidebar" />
      <div data-testid="workspace-card">
        <div data-testid="chat-column">
          <div className="chat-container" />
          <button type="button">Tip target</button>
        </div>
      </div>
    </div>,
  );

  // 等待首帧 rAF 校对完成后清零计数
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 20));
  });
  rectSpy.mockClear();

  // 1. 聊天区流式追加消息、浮层挂载与子元素增删都不应触发测量
  const floating = document.createElement('div');
  floating.dataset.testid = 'sidebar-panel';
  floating.dataset.floating = 'true';
  await act(async () => {
    r.container.querySelector('.chat-container')!.append(document.createElement('div'));
    r.getByTestId('chat-sidebar').append(floating);
    floating.append(document.createElement('div'));
    await new Promise((resolve) => setTimeout(resolve, 0));
  });
  expect(rectSpy).not.toHaveBeenCalled();

  // 2. 非布局元素的 transition / animation 事件不应触发测量
  const btn = r.getByRole('button', { name: 'Tip target' });
  act(() => {
    const startEv = new Event('transitionstart', { bubbles: true }) as Event & {
      propertyName?: string;
    };
    startEv.propertyName = 'transform';
    btn.dispatchEvent(startEv);
    const endEv = new Event('transitionend', { bubbles: true }) as Event & {
      propertyName?: string;
    };
    endEv.propertyName = 'transform';
    btn.dispatchEvent(endEv);
    floating.dispatchEvent(new Event('animationend', { bubbles: true }));
  });
  expect(rectSpy).not.toHaveBeenCalled();

  // 3. 真实布局节点（如 chat-column）的过渡结束事件应正常触发同步
  act(() => {
    const endEv = new Event('transitionend', { bubbles: true }) as Event & {
      propertyName?: string;
    };
    endEv.propertyName = 'transform';
    r.getByTestId('chat-column').dispatchEvent(endEv);
  });
  expect(rectSpy).toHaveBeenCalled();
});

it('clamps titlebar-center-w within workspace-card right edge during transient slide-in overflow', () => {
  vi.spyOn(HTMLElement.prototype, 'getClientRects').mockImplementation(function (
    this: HTMLElement,
  ) {
    return [this.getBoundingClientRect()] as unknown as DOMRectList;
  });
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (
    this: HTMLElement,
  ) {
    const id = this.dataset.testid;
    const left = id === 'sidebar-panel' ? 52 : id === 'side-workspace' ? 980 : 312;
    const right =
      id === 'sidebar-panel'
        ? 312
        : id === 'chat-column'
          ? 980
          : id === 'side-workspace'
            ? 1340
            : 1200;
    return {
      x: left,
      y: 38,
      left,
      right,
      top: 38,
      bottom: 800,
      width: right - left,
      height: 762,
      toJSON: () => ({}),
    };
  });

  const r = render(
    <div className="ai-chat-app">
      <AppTitleBar sidebarCollapsed={false} centerOpen onToggleSidebar={() => {}} />
      <div data-testid="sidebar-panel" />
      <div data-testid="workspace-card">
        <div data-testid="chat-column" />
        <div data-testid="side-workspace" />
      </div>
    </div>,
  );
  const bar = r.getByTestId('app-titlebar');
  expect(bar.style.getPropertyValue('--titlebar-center-left')).toBe('980px');
  expect(bar.style.getPropertyValue('--titlebar-center-w')).toBe('220px');
});

it('tracks animation frames on docked sidebar-panel animationstart while ignoring floating panel', async () => {
  vi.spyOn(HTMLElement.prototype, 'getClientRects').mockImplementation(function (
    this: HTMLElement,
  ) {
    return [this.getBoundingClientRect()] as unknown as DOMRectList;
  });
  const rectSpy = vi
    .spyOn(HTMLElement.prototype, 'getBoundingClientRect')
    .mockImplementation(() => ({
      x: 52,
      y: 38,
      left: 52,
      right: 1160,
      top: 38,
      bottom: 800,
      width: 1108,
      height: 762,
      toJSON: () => ({}),
    }));

  const r = render(
    <div className="ai-chat-app">
      <AppTitleBar sidebarCollapsed={false} onToggleSidebar={() => {}} />
      <aside data-testid="chat-sidebar">
        <div data-testid="sidebar-panel" />
      </aside>
      <div data-testid="workspace-card">
        <div data-testid="chat-column" />
      </div>
    </div>,
  );

  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 20));
  });
  rectSpy.mockClear();

  // 浮层上的 animationstart 不应触发追踪测量
  const panel = r.getByTestId('sidebar-panel');
  panel.setAttribute('data-floating', 'true');
  act(() => {
    panel.dispatchEvent(new Event('animationstart', { bubbles: true }));
  });
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 20));
  });
  expect(rectSpy).not.toHaveBeenCalled();

  // 停靠面板上的 animationstart 应正常启动帧跟踪测量
  panel.removeAttribute('data-floating');
  act(() => {
    panel.dispatchEvent(new Event('animationstart', { bubbles: true }));
  });
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 20));
  });
  expect(rectSpy).toHaveBeenCalled();
});

it('omits empty center slot when maximized so sidebar toggle stays clickable while keeping workspace actions', () => {
  document.documentElement.dataset.platform = 'darwin';
  const onWorkspaceAction = vi.fn();
  const Scene = ({
    maximized,
    sidebarCollapsed,
  }: {
    maximized: boolean;
    sidebarCollapsed: boolean;
  }) => (
    <TitlebarPanelsProvider>
      <div className="ai-chat-app">
        <AppTitleBar sidebarCollapsed={sidebarCollapsed} centerOpen={!maximized} />
        <div data-testid="main-workspace">
          <TitlebarContent name="center" enabled={!maximized}>
            <div data-testid="side-tab-strip-proxy">
              <TitlebarContent name="workspace-actions">
                <button type="button" onClick={onWorkspaceAction}>
                  Restore
                </button>
              </TitlebarContent>
            </div>
          </TitlebarContent>
        </div>
      </div>
    </TitlebarPanelsProvider>
  );

  // 铺满且收起侧栏：标题栏不渲染空的 center 列，但右侧 workspace-actions 保留，且可点开侧栏
  const r = render(<Scene maximized sidebarCollapsed />);
  const bar = r.getByTestId('app-titlebar');
  expect(bar.hasAttribute('data-center')).toBe(false);
  expect(bar.querySelector('.app-titlebar-center')).toBeNull();
  expect(bar.querySelector('[data-titlebar-slot="center"]')).toBeNull();

  const restoreBtn = r.getByRole('button', { name: 'Restore' });
  expect(restoreBtn.closest('.app-titlebar-rail-toggle')).toBeTruthy();
  expect(restoreBtn.closest('[data-titlebar-slot="workspace-actions"]')).toBeTruthy();
  fireEvent.click(restoreBtn);
  expect(onWorkspaceAction).toHaveBeenCalledTimes(1);

  // 小房子（侧栏开合）已迁进侧栏顶部胶囊：顶栏里不再有它
  expect(r.queryByTestId('titlebar-sidebar-toggle')).toBeNull();

  // 退出铺满后：标题栏重新渲染 center 槽位并接回标签栏 portal
  r.rerender(<Scene maximized={false} sidebarCollapsed />);
  expect(bar.getAttribute('data-center')).toBe('true');
  expect(bar.querySelector('.app-titlebar-center')).toBeTruthy();
  expect(
    r.getByTestId('side-tab-strip-proxy').closest('[data-titlebar-slot="center"]'),
  ).toBeTruthy();
});

it('顶栏不再承载中栏面板（centerOpen 恒为 false），固定控件仍压在列之上', () => {
  const appTsx = readFileSync(resolve(__dirname, '../src/App.tsx'), 'utf8');
  // 标签栏改为排在会话标题下方自成一行（二级栏目），顶栏的 center / files 槽位都不再挂面板
  expect(appTsx).toMatch(/centerOpen=\{false\}/);
  expect(appTsx).toMatch(/filesOpen=\{false\}/);

  const readCss = (rel: string) =>
    readFileSync(resolve(__dirname, '..', rel), 'utf8')
      .replace(/\/\*[\s\S]*?\*\//g, '')
      .replace(/\s+/g, ' ');
  const appCss = readCss('src/App.css');
  const panelsCss = readCss('src/components/TitleBar/panels.css');

  const zIndexOf = (css: string, selector: string): number => {
    const esc = selector.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
    const m = new RegExp(`(?:^|\\}|,)\\s*${esc}\\s*(?:,[^{]*)?\\{([^}]*)\\}`).exec(css);
    expect(m, `缺少样式规则 ${selector}`).toBeTruthy();
    const zMatch = /z-index:\s*(\d+)/.exec(m![1]!);
    expect(zMatch, `${selector} 缺少 z-index`).toBeTruthy();
    return Number(zMatch![1]);
  };

  // 小房子 / 用户菜单 / 模式切换 / 负载监控已迁进侧栏顶部胶囊，顶栏只剩右侧的文件栏开关
  const railToggleZ = zIndexOf(panelsCss, '.app-titlebar-rail-toggle');
  const windowControlsZ = zIndexOf(appCss, '.app-window-controls');

  expect(railToggleZ).toBe(2);
  expect(windowControlsZ).toBe(3);
  expect(railToggleZ).toBeLessThan(windowControlsZ);

  // 胶囊在侧栏内部，靠 .topPill 自己的层级压在会话列表之上（不再和窗口按钮抢顶栏那一行）
  const sidebarCss = readCss('src/components/Sidebar/index.module.css');
  const pillZ = /z-index:\s*(\d+)/.exec(
    /(?:^|\})\s*\.topPill\s*\{([^}]*)\}/.exec(sidebarCss)?.[1] ?? '',
  );
  expect(pillZ, '.topPill 缺少 z-index').toBeTruthy();
});

it('measures split session panes across the whole session-panes container and ignores titlebar hover mutations', async () => {
  vi.spyOn(HTMLElement.prototype, 'getClientRects').mockImplementation(function (
    this: HTMLElement,
  ) {
    return [this.getBoundingClientRect()] as unknown as DOMRectList;
  });
  const rectSpy = vi
    .spyOn(HTMLElement.prototype, 'getBoundingClientRect')
    .mockImplementation(function (this: HTMLElement) {
      const id = this.dataset.testid;
      const pane = this.dataset.pane;
      const left =
        id === 'sidebar-panel'
          ? 52
          : id === 'workspace-card' || id === 'session-panes' || pane === 'pane-a'
            ? 312
            : pane === 'pane-b'
              ? 760
              : id === 'files-rail'
                ? 1160
                : 312;
      const right =
        id === 'sidebar-panel'
          ? 312
          : pane === 'pane-a'
            ? 755
            : pane === 'pane-b' || id === 'session-panes'
              ? 1160
              : 1360;
      return {
        x: left,
        y: 38,
        left,
        right,
        top: 38,
        bottom: 800,
        width: right - left,
        height: 762,
        toJSON: () => ({}),
      };
    });

  const r = render(
    <div className="ai-chat-app">
      <AppTitleBar sidebarCollapsed={false} onToggleSidebar={() => {}} />
      <div data-testid="sidebar-panel" />
      <div data-testid="workspace-card">
        <div data-testid="session-panes" data-split="true">
          <section data-testid="session-pane" data-pane="pane-a">
            <div data-testid="chat-column" />
          </section>
          <section data-testid="session-pane" data-pane="pane-b" />
        </div>
        <aside data-testid="files-rail" />
      </div>
    </div>,
  );

  const bar = r.getByTestId('app-titlebar');
  expect(bar.style.getPropertyValue('--titlebar-main-left')).toBe('312px');
  expect(bar.style.getPropertyValue('--titlebar-pane-0-left')).toBe('312px');
  expect(bar.style.getPropertyValue('--titlebar-pane-0-w')).toBe('443px');
  expect(
    Number.parseFloat(bar.style.getPropertyValue('--titlebar-pane-0-right')),
  ).toBeGreaterThanOrEqual(window.innerWidth - 760);
  expect(bar.style.getPropertyValue('--titlebar-pane-1-left')).toBe('760px');
  expect(bar.style.getPropertyValue('--titlebar-pane-1-w')).toBe('400px');
  expect(bar.style.getPropertyValue('--titlebar-pane-1-right')).toBe(
    `${Math.max(0, window.innerWidth - (760 + 400))}px`,
  );

  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 20));
  });
  rectSpy.mockClear();

  // 顶栏内部因 hover 挂载提示或状态节点时，不触发全局布局重测
  await act(async () => {
    const tip = document.createElement('div');
    tip.setAttribute('data-testid', 'chat-column');
    bar.appendChild(tip);
    await new Promise((resolve) => setTimeout(resolve, 20));
  });
  expect(rectSpy).not.toHaveBeenCalled();
});

it('falls back to workspace-card bounds when session-panes is covered in bottom-right corner and restores on exit', async () => {
  vi.spyOn(HTMLElement.prototype, 'getClientRects').mockImplementation(function (
    this: HTMLElement,
  ) {
    return [this.getBoundingClientRect()] as unknown as DOMRectList;
  });
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (
    this: HTMLElement,
  ) {
    const id = this.dataset.testid;
    const isCovered = Boolean(this.closest('[data-chat-covered]'));
    const left =
      id === 'sidebar-panel'
        ? 0
        : id === 'workspace-card'
          ? 260
          : id === 'session-panes'
            ? isCovered
              ? window.innerWidth - 72
              : 260
            : 0;
    const right =
      id === 'sidebar-panel'
        ? 260
        : id === 'workspace-card'
          ? window.innerWidth
          : id === 'session-panes'
            ? isCovered
              ? window.innerWidth - 20
              : 760
            : window.innerWidth;
    return {
      x: left,
      y: 44,
      left,
      right,
      top: 44,
      bottom: 800,
      width: right - left,
      height: 756,
      toJSON: () => ({}),
    };
  });

  const Scene = ({ covered }: { covered: boolean }) => (
    <div className="ai-chat-app">
      <AppTitleBar sidebarCollapsed={false} layoutKey={String(covered)} />
      <div data-testid="sidebar-panel" />
      <div data-testid="workspace-card">
        <div
          className="main-content"
          data-testid="main-content"
          data-chat-covered={covered ? 'true' : undefined}
        >
          <div data-testid="session-panes" data-preview-chat-min={covered ? 'true' : undefined} />
        </div>
      </div>
    </div>
  );

  const r = render(<Scene covered />);
  const bar = r.getByTestId('app-titlebar');
  expect(bar.style.getPropertyValue('--titlebar-main-left')).toBe('260px');
  expect(bar.style.getPropertyValue('--titlebar-main-right')).toBe('0px');

  r.rerender(<Scene covered={false} />);
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 20));
  });
  expect(bar.style.getPropertyValue('--titlebar-main-left')).toBe('260px');
  expect(bar.style.getPropertyValue('--titlebar-main-right')).toBe(
    `${Math.max(0, window.innerWidth - 760)}px`,
  );
});
