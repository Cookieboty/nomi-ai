/**
 * 顶栏的「用户」入口：把原先左侧 52px 导航栏里的整页入口（任务 / Agent 看板 / 素材库）与设置
 * 收进一个用户图标的下拉菜单里。
 *
 * 为什么放顶栏而不是侧栏：52px 导航栏整条移除后，会话列表可以直接贴到窗口左边，
 * 少一列常驻宽度；这几个入口是低频操作，收进菜单即可。
 *
 * 菜单挂在 body 上（fixed）：顶栏有 overflow 裁切，原地展开会被切掉。
 */
import { Icon, t } from '@nomi-ai/ui';
import {
  IconLogout as LeaveIcon,
  IconSettings as SettingsIcon,
  IconUser as UserIcon,
} from '@tabler/icons-react';
import React, { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';

import styles from './index.module.css';

const GAP = 6;
const EDGE = 8;

export interface UserMenuProps {
  /** 任务 / Agents / 素材库的入口行（由 useMainPages 生成，点一下自己打开对应整页） */
  nav?: React.ReactNode;
  onSettings: () => void;
  settingsActive?: boolean;
  /** 菜单开合（顶栏据此避让 / 上报） */
  onOpenChange?: (open: boolean) => void;
}

export const UserMenu: React.FC<UserMenuProps> = ({
  nav,
  onSettings,
  settingsActive,
  onOpenChange,
}) => {
  const [open, setOpen] = useState(false);
  const [pos, setPos] = useState<React.CSSProperties>({ visibility: 'hidden' });
  const trigger = useRef<HTMLButtonElement>(null);
  const pop = useRef<HTMLDivElement>(null);

  const show = useCallback(
    (next: boolean) => {
      setOpen(next);
      onOpenChange?.(next);
    },
    [onOpenChange],
  );

  // 贴着按钮下方展开（左对齐按钮）；右边放不下就往左推，上下不超出窗口
  useLayoutEffect(() => {
    if (!open) return;
    const el = pop.current;
    const btn = trigger.current;
    if (!el || !btn) return;
    const b = btn.getBoundingClientRect();
    const w = el.offsetWidth;
    const h = el.offsetHeight;
    const left = Math.max(EDGE, Math.min(b.left, window.innerWidth - EDGE - w));
    const top = Math.max(EDGE, Math.min(b.bottom + GAP, window.innerHeight - EDGE - h));
    setPos({ left, top });
  }, [open]);

  // 点外面 / Esc / 窗口缩放时关掉（位置会失效）
  useEffect(() => {
    if (!open) return;
    const onDown = (e: PointerEvent) => {
      const target = e.target as Node;
      if (pop.current?.contains(target) || trigger.current?.contains(target)) return;
      show(false);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault();
        show(false);
        trigger.current?.focus();
      }
    };
    const onResize = () => show(false);
    window.addEventListener('pointerdown', onDown, true);
    window.addEventListener('keydown', onKey);
    window.addEventListener('resize', onResize);
    return () => {
      window.removeEventListener('pointerdown', onDown, true);
      window.removeEventListener('keydown', onKey);
      window.removeEventListener('resize', onResize);
    };
  }, [open, show]);

  // 点菜单里的整页入口后自动收起（入口自己是 button，冒泡到这里统一处理）
  const onPopClick = (e: React.MouseEvent) => {
    if ((e.target as HTMLElement).closest('button')) show(false);
  };

  const label = t('ui.foundation.app-menu');
  return (
    <>
      <button
        ref={trigger}
        type="button"
        className={styles.trigger}
        onClick={() => show(!open)}
        aria-label={label}
        aria-expanded={open}
        aria-haspopup="menu"
        data-testid="user-menu-toggle"
        data-open={open || undefined}
      >
        <Icon icon={UserIcon} size={16} />
      </button>
      {open &&
        createPortal(
          <div
            ref={pop}
            className={styles.menu}
            style={pos}
            role="menu"
            aria-label={label}
            data-testid="user-menu"
            onClick={onPopClick}
          >
            {nav}
            {nav ? <div className={styles.divider} role="separator" /> : null}
            <button
              type="button"
              className={styles.row}
              onClick={() => {
                show(false);
                onSettings();
              }}
              aria-current={settingsActive ? 'page' : undefined}
              role="menuitem"
              data-testid="user-menu-settings"
            >
              <span className={styles.rowIcon}>
                <Icon icon={SettingsIcon} size={16} />
              </span>
              <span className={styles.rowLabel}>{t('ui.foundation.settings')}</span>
            </button>
          </div>,
          document.body,
        )}
    </>
  );
};

/** 菜单里给「退出 / 离开当前页」这类次要动作留的图标（其他入口按需复用） */
export const USER_MENU_LEAVE_ICON = LeaveIcon;
