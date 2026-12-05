import { Icon, t } from '@nomi-ai/ui';
import {
  IconCopy as Copy,
  IconMinus as Minus,
  IconSquare as Square,
  IconX as X,
} from '@tabler/icons-react';
import React, { useEffect, useRef, useState } from 'react';

import { isGoHost } from '../../services/api';

import { TitlebarSlot } from './panels';
import { LAYOUT_SETTLED_EVENT, usePanelColumns } from './usePanelColumns';

/** 是否运行在桌面应用里（有一体化标题栏）：main.tsx 按平台设置 html[data-platform] */
export const hasAppTitleBar = (): boolean =>
  typeof document !== 'undefined' && Boolean(document.documentElement.dataset.platform);

/** 收起 / 展开侧栏按钮的提示与读屏文字（标题栏按钮与侧栏 Nomi 标志共用） */
export function sidebarToggleLabels(collapsed: boolean): { title: string; label: string } {
  return collapsed
    ? {
        title: t('ui.chat-settings.expand-sidebar-ctrl-b'),
        label: t('ui.chat-settings.expand-sidebar'),
      }
    : {
        title: t('ui.chat-settings.collapse-sidebar-ctrl-b'),
        label: t('ui.chat-settings.collapse-sidebar'),
      };
}

/** Go 宿主页面里的 Wails 运行时（/wails/runtime.js 设到 window.wails）：只用到当前窗口的这几个方法 */
export interface WailsWindow {
  Minimise(): Promise<void>;
  ToggleMaximise(): Promise<void>;
  IsMaximised(): Promise<boolean>;
  /** Wails v3 运行时列出该方法时才是真的可用（旧版本没有，调了会抛） */
  IsFullscreen?(): Promise<boolean>;
  Close(): Promise<void>;
  SetTitle?(title: string): Promise<void>;
}
export const wailsWindow = (): WailsWindow | null =>
  (window as unknown as { wails?: { Window?: WailsWindow } }).wails?.Window ?? null;

/**
 * macOS 全屏时红绿灯整组消失，顶栏左侧不能再按「78px 红绿灯位」留空——否则左边一片空白。
 *
 * 判据：原生全屏窗口会盖住菜单栏，高度达到「整屏高」；
 * 而绿色按钮的普通最大化（zoom）只到「整屏高 − 菜单栏」。
 * 所以边界就取菜单栏高度的一半：既不会被 1~2px 的取整 / 缩放误差误判成非全屏，
 * 也不会把 zoom 当成全屏（那样红绿灯会被工具组盖住）。
 * 结果写到 html[data-window-fullscreen]，CSS 据此收掉左侧留白。
 */
function useMacFullscreen(): void {
  useEffect(() => {
    const root = document.documentElement;
    if (root.dataset.platform !== 'darwin') {
      delete root.dataset.windowFullscreen;
      return;
    }
    let disposed = false;
    const write = (full: boolean) => {
      if (disposed) return;
      const prev = root.dataset.windowFullscreen === 'true';
      if (full) root.dataset.windowFullscreen = 'true';
      else delete root.dataset.windowFullscreen;
      if (prev !== full) {
        window.dispatchEvent(new CustomEvent(LAYOUT_SETTLED_EVENT));
      }
    };
    /** 屏幕尺寸启发式：先同步写一次，保证首帧不留空 / 不压红绿灯 */
    const guess = (): boolean => {
      try {
        if (root.dataset.platform !== 'darwin') return false;
        const screenH = window.screen?.height || 0;
        const availH = window.screen?.availHeight || 0;
        // 菜单栏高度（全屏会盖住它，zoom 不会）；拿不到就按 2px 容差
        const bar = screenH > availH ? screenH - availH : 0;
        const tol = bar > 4 ? Math.floor(bar / 2) : 2;
        // innerHeight 可能因滚动条 / 缩放略小，outerHeight 一并取较大者
        const tall = Math.max(window.innerHeight || 0, window.outerHeight || 0);
        return screenH > 0 && tall >= screenH - tol;
      } catch {
        return false;
      }
    };
    let nativeResolved = false;
    const apply = () => {
      const heuristic = guess();
      if (!nativeResolved) write(heuristic);
      // 宿主能直接答（Wails v3 有 Win.IsFullscreen）就以它为准：比屏幕尺寸猜准得多
      try {
        const win = wailsWindow();
        if (!win?.IsFullscreen) return;
        void win.IsFullscreen().then(
          (full) => {
            nativeResolved = true;
            write(Boolean(full));
          },
          () => {
            nativeResolved = false;
            write(heuristic);
          },
        );
      } catch {
        /* 旧运行时不支持：用启发式结果 */
      }
    };
    apply();
    // 全屏切换有约 0.5s 动画：resize 会在过程中多次触发，结束后再补一次保险
    let timer = 0;
    const schedule = () => {
      apply();
      window.clearTimeout(timer);
      timer = window.setTimeout(apply, 600);
    };
    window.addEventListener('resize', schedule);
    return () => {
      disposed = true;
      window.clearTimeout(timer);
      window.removeEventListener('resize', schedule);
    };
  }, []);
}

/** Windows / Linux 的 Go 宿主：对话窗口无边框，双击标题栏空白处最大化 / 还原（同系统标题栏） */
const onTitleBarDoubleClick = (e: React.MouseEvent) => {
  if (!isGoHost() || (e.target as HTMLElement).closest('button')) return;
  if (document.documentElement.dataset.platform === 'darwin') return;
  void wailsWindow()?.ToggleMaximise();
};

/**
 * Go 宿主（Windows / Linux）的窗口按钮：Electron 由系统画在 Window Controls Overlay 里，Wails 没有，
 * 无边框窗口由这里自绘，占 Electron 给 overlay 留的右侧位置。mac 用红绿灯，样式里隐藏。
 * 关闭走 Wails 的 Window.Close → 宿主的 WindowClosing（与点系统关闭按钮相同：按 closeMain 隐藏或退出）。
 */
export const WindowControls: React.FC = () => {
  const [maximized, setMaximized] = useState(false);
  useEffect(() => {
    const sync = () =>
      void wailsWindow()
        ?.IsMaximised()
        .then(setMaximized, () => undefined);
    sync();
    window.addEventListener('resize', sync);
    return () => window.removeEventListener('resize', sync);
  }, []);
  const maxLabel = maximized
    ? t('ui.chat-settings.restore-window')
    : t('ui.chat-settings.maximize-window');
  return (
    <div className="app-window-controls" data-testid="window-controls">
      <button
        type="button"
        onClick={() => void wailsWindow()?.Minimise()}
        aria-label={t('ui.chat-settings.minimize-window')}
        data-testid="window-minimize"
      >
        <Icon icon={Minus} size={16} />
      </button>
      <button
        type="button"
        onClick={() => void wailsWindow()?.ToggleMaximise()}
        aria-label={maxLabel}
        data-testid="window-maximize"
      >
        <Icon icon={maximized ? Copy : Square} size={maximized ? 14 : 13} />
      </button>
      <button
        type="button"
        className="app-window-close"
        onClick={() => void wailsWindow()?.Close()}
        aria-label={t('ui.providers-schedule.close')}
        data-testid="window-close"
      >
        <Icon icon={X} size={16} />
      </button>
    </div>
  );
};

/**
 * 一体化标题栏（仅在桌面应用里出现：html[data-platform] 由 main.tsx 设置）。
 * 整条可拖动；macOS 左侧给红绿灯留位，Windows / Linux 右侧给窗口按钮留位
 * （Electron：原生 Window Controls Overlay，宽度由 `env(titlebar-area-width)` 提供；Go 宿主：WindowControls 自绘）。
 * 侧栏收起 / 展开按钮固定在这里（macOS 紧跟红绿灯），侧栏收起后位置也不变。
 */
export const AppTitleBar: React.FC<{
  sidebarCollapsed: boolean;
  filesOpen?: boolean;
  centerOpen?: boolean;
  layoutKey?: string;
  /** 已废弃：小房子（会话栏开合）迁到侧栏顶部的胶囊里；保留字段避免调用方改动 */
  onToggleSidebar?: () => void;
  /**
   * 顶栏最左侧的工具组（小房子 / 用户菜单 / 模式切换 / 负载监控）。
   * 直接坐在顶栏上、不再是胶囊：mac 普通视窗让开红绿灯，全屏时红绿灯消失就不留空。
   */
  lead?: React.ReactNode;
  /** 对话卡片上方左侧：当前会话（工作区图标 + 名称）；新会话时为空 */
  title?: React.ReactNode;
  /** 分屏时直接铺在顶栏上的左右两格标题（替代默认单列 .app-titlebar-main） */
  splitTitle?: React.ReactNode;
  /** 对话卡片上方右侧：会话菜单「…」、工具栏开关 */
  trailing?: React.ReactNode;
}> = ({
  sidebarCollapsed,
  lead,
  title,
  splitTitle,
  trailing,
  filesOpen = false,
  centerOpen = false,
  layoutKey = '',
}) => {
  const bar = useRef<HTMLDivElement>(null);
  const railRef = useRef<HTMLDivElement>(null);
  // 列边界 + 会话标题居中所需的两侧宽度，都在 usePanelColumns 这一个 hook 里
  // 用一个 ResizeObserver 同步（--cd-titlebar-lead-right / --cd-titlebar-actions-w）。
  usePanelColumns(bar, `${sidebarCollapsed}:${filesOpen}:${centerOpen}:${layoutKey}`);
  useMacFullscreen();
  return (
    <div
      ref={bar}
      className="app-titlebar"
      data-testid="app-titlebar"
      data-sidebar={sidebarCollapsed ? 'collapsed' : 'expanded'}
      data-files={filesOpen || undefined}
      data-center={centerOpen || undefined}
      data-split-panes={splitTitle ? 'true' : undefined}
      onDoubleClick={onTitleBarDoubleClick}
    >
      {lead && (
        <div className="app-titlebar-lead" data-testid="titlebar-lead">
          {lead}
        </div>
      )}
      {splitTitle ? (
        splitTitle
      ) : (
        /* 与对话卡片左边对齐：会话名在这里，不再显示产品名 */
        <div className="app-titlebar-main">
          <div className="app-titlebar-title" data-testid="titlebar-title">
            {title}
          </div>
          <div className="app-titlebar-actions">
            {trailing}
            <TitlebarSlot name="session" className="app-titlebar-slot" />
          </div>
        </div>
      )}
      {centerOpen && (
        <div className="app-titlebar-center app-titlebar-column">
          <TitlebarSlot name="center" className="app-titlebar-slot app-titlebar-panel-tools" />
        </div>
      )}
      {filesOpen && (
        <div className="app-titlebar-files app-titlebar-column">
          <TitlebarSlot name="files" className="app-titlebar-slot app-titlebar-panel-tools" />
        </div>
      )}
      <div ref={railRef} className="app-titlebar-rail-toggle">
        {splitTitle && trailing}
        <TitlebarSlot name="workspace-actions" className="app-titlebar-slot" />
        <TitlebarSlot name="rail-toggle" className="app-titlebar-slot" />
      </div>
      {isGoHost() && <WindowControls />}
    </div>
  );
};
