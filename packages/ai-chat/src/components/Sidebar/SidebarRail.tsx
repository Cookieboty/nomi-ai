import { t } from '@nomi-ai/ui';
import React from 'react';

import { SIDEBAR_ICONS } from './icons';
import styles from './index.module.css';
import { SideNavItem } from './SideNavItem';

interface SidebarRailProps {
  panelHidden: boolean;
  collapsed: boolean;
  pageOpen?: boolean;
  topNav?: React.ReactNode;
  footer?: React.ReactNode;
  onShowFloat: () => void;
  onLeavePage: () => void;
}

/**
 * 左侧固定导航：对话 · 任务 · 素材库，底部是应用级入口。
 * 端点（agent）不再是导航栏里的一列图标：项目树全项目唯一，不跟随某个端切换。
 */
export const SidebarRail: React.FC<SidebarRailProps> = ({
  panelHidden,
  collapsed,
  pageOpen,
  topNav,
  footer,
  onShowFloat,
  onLeavePage,
}) => {
  const hoverProps =
    !panelHidden && collapsed ? { onMouseEnter: onShowFloat, onFocus: onShowFloat } : {};
  return (
    <div className={styles.rail} data-testid="app-rail">
      <nav className={styles.railNav} aria-label={t('ui.foundation.app-shortcuts')}>
        {/* 收起时悬停 / 聚焦「对话」弹出会话浮层 */}
        <span className={styles.railHover} {...hoverProps}>
          <SideNavItem
            icon={SIDEBAR_ICONS.chats}
            label={t('ui.chat-settings.chats')}
            collapsed
            active={!pageOpen}
            onOpen={() => {
              onLeavePage();
              if (collapsed) onShowFloat();
            }}
            testId="nav-chats"
          />
        </span>
        {topNav}
      </nav>
      <span className={styles.railSpacer} />
      {footer}
    </div>
  );
};
