// @vitest-environment happy-dom
import { cleanup, fireEvent, render, waitFor } from '@testing-library/react';
import React from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { AppTitleBar, hasAppTitleBar } from '../src/components/TitleBar';
import { LAYOUT_SETTLED_EVENT } from '../src/components/TitleBar/usePanelColumns';

const host = vi.hoisted(() => ({ go: false }));
vi.mock('../src/services/api', () => ({ isGoHost: () => host.go }));

afterEach(() => {
  cleanup();
  host.go = false;
  delete document.documentElement.dataset.platform;
  delete document.documentElement.dataset.windowFullscreen;
  delete (window as unknown as { wails?: unknown }).wails;
});

describe('窗口标题栏', () => {
  it('顶栏不再有收起 / 展开侧栏按钮（已迁进侧栏顶部胶囊），只留会话名与右侧工具', () => {
    const view = render(<AppTitleBar sidebarCollapsed={false} title={<span>会话标题</span>} />);
    // 小房子按钮迁到侧栏胶囊里：顶栏里不再有它
    expect(view.queryByTestId('titlebar-sidebar-toggle')).toBeNull();
    // 顶栏还能正常承载会话名（与对话卡片左边对齐）
    expect(view.getByTestId('titlebar-title').textContent).toBe('会话标题');
  });

  it('标题与右侧按钮放进标题栏主体', () => {
    const view = render(
      <AppTitleBar
        sidebarCollapsed={false}
        onToggleSidebar={() => {}}
        title={<span>Review 当前项目代码</span>}
        trailing={<button type="button">tools</button>}
      />,
    );
    expect(view.getByTestId('titlebar-title').textContent).toBe('Review 当前项目代码');
    expect(view.getByText('tools')).toBeTruthy();
    expect(view.getByTestId('app-titlebar').getAttribute('data-sidebar')).toBe('expanded');
  });

  it('只有桌面应用（html[data-platform]）才算有标题栏', () => {
    expect(hasAppTitleBar()).toBe(false);
    document.documentElement.dataset.platform = 'darwin';
    expect(hasAppTitleBar()).toBe(true);
  });

  it('Electron 不画窗口按钮（系统 overlay 画）', () => {
    const view = render(<AppTitleBar sidebarCollapsed={false} onToggleSidebar={() => {}} />);
    expect(view.queryByTestId('window-controls')).toBeNull();
  });

  it('Go 宿主：自绘最小化 / 最大化 / 关闭，调 Wails 当前窗口；双击空白处最大化', async () => {
    host.go = true;
    document.documentElement.dataset.platform = 'win32';
    let max = false;
    const win = {
      Minimise: vi.fn(async () => {}),
      ToggleMaximise: vi.fn(async () => {
        max = !max;
      }),
      IsMaximised: vi.fn(async () => max),
      Close: vi.fn(async () => {}),
    };
    (window as unknown as { wails: unknown }).wails = { Window: win };
    const view = render(<AppTitleBar sidebarCollapsed={false} onToggleSidebar={() => {}} />);
    fireEvent.click(view.getByTestId('window-minimize'));
    expect(win.Minimise).toHaveBeenCalledTimes(1);
    expect(view.getByTestId('window-maximize').getAttribute('aria-label')).toBe('最大化');
    fireEvent.click(view.getByTestId('window-maximize'));
    await Promise.resolve();
    window.dispatchEvent(new Event('resize'));
    await waitFor(() =>
      expect(view.getByTestId('window-maximize').getAttribute('aria-label')).toBe('还原'),
    );
    fireEvent.click(view.getByTestId('window-close'));
    expect(win.Close).toHaveBeenCalledTimes(1);
    // 双击按钮不算；双击空白处切换最大化
    fireEvent.doubleClick(view.getByTestId('window-minimize'));
    expect(win.ToggleMaximise).toHaveBeenCalledTimes(1);
    fireEvent.doubleClick(view.getByTestId('app-titlebar'));
    expect(win.ToggleMaximise).toHaveBeenCalledTimes(2);
  });
});

describe('macOS 全屏：红绿灯留白的判定', () => {
  const setScreen = (height: number, availHeight: number, inner: number) => {
    Object.defineProperty(window, 'innerHeight', { value: inner, configurable: true });
    Object.defineProperty(window.screen, 'height', { value: height, configurable: true });
    Object.defineProperty(window.screen, 'availHeight', { value: availHeight, configurable: true });
  };

  it('全屏（盖住菜单栏，只差几像素取整误差）也算全屏；zoom 最大化不算', () => {
    document.documentElement.dataset.platform = 'darwin';
    // 整屏 1117，菜单栏 25（availHeight 1092）
    setScreen(1117, 1092, 1117);
    render(<AppTitleBar sidebarCollapsed={false} />);
    expect(document.documentElement.dataset.windowFullscreen).toBe('true');

    // 绿色按钮的 zoom：只到 availHeight，红绿灯还在，不能当全屏（否则工具组会压住红绿灯）
    setScreen(1117, 1092, 1092);
    cleanup();
    render(<AppTitleBar sidebarCollapsed={false} />);
    expect(document.documentElement.dataset.windowFullscreen).toBeUndefined();

    // 全屏但有 6px 取整 / 缩放误差：仍在容差内，判成全屏
    setScreen(1117, 1092, 1111);
    cleanup();
    render(<AppTitleBar sidebarCollapsed={false} />);
    expect(document.documentElement.dataset.windowFullscreen).toBe('true');
  });

  it('异步 IsFullscreen() 切换状态时派发 nomi:layout-settled，幂等写入不重复派发', async () => {
    document.documentElement.dataset.platform = 'darwin';
    setScreen(1117, 1092, 900);
    let fullscreen = false;
    (window as unknown as { wails: unknown }).wails = {
      Window: {
        Minimise: vi.fn(async () => {}),
        ToggleMaximise: vi.fn(async () => {}),
        IsMaximised: vi.fn(async () => false),
        IsFullscreen: vi.fn(async () => fullscreen),
        Close: vi.fn(async () => {}),
      },
    };
    const settled = vi.fn();
    window.addEventListener(LAYOUT_SETTLED_EVENT, settled);
    try {
      render(<AppTitleBar sidebarCollapsed={false} />);
      await waitFor(() => expect(settled).toHaveBeenCalledTimes(0));

      // 切到全屏：触发一次 LAYOUT_SETTLED_EVENT
      fullscreen = true;
      window.dispatchEvent(new Event('resize'));
      await waitFor(() => expect(document.documentElement.dataset.windowFullscreen).toBe('true'));
      expect(settled).toHaveBeenCalledTimes(1);

      // 状态不变的 resize（仍为全屏）：不重复派发
      window.dispatchEvent(new Event('resize'));
      await Promise.resolve();
      expect(settled).toHaveBeenCalledTimes(1);

      // 退出全屏：再次触发
      fullscreen = false;
      window.dispatchEvent(new Event('resize'));
      await waitFor(() =>
        expect(document.documentElement.dataset.windowFullscreen).toBeUndefined(),
      );
      expect(settled).toHaveBeenCalledTimes(2);
    } finally {
      window.removeEventListener(LAYOUT_SETTLED_EVENT, settled);
      delete document.documentElement.dataset.windowFullscreen;
    }
  });
});
