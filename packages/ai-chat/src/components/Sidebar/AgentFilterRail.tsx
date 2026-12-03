/**
 * CLI 模式：固定在会话列表左侧的 agent 竖排 rail（这份唯一视图的切换器）。
 *
 * CLI 模式的会话列表与项目树始终挂着某一个 agent（默认 Nomi），没有「全部」视图；
 * 左边这一列图标就是那份视图的切换器（点哪枚就切到哪枚的会话与项目）。
 * Nomi 常驻第一枚；后面只放已安装的 CLI，装了几个就排几个（不设上限，往下顺延）：
 * 底部 ⋯ 里可以收起某一枚 CLI、加回来（加回排到末尾，不会挤掉别的）、上下调序、恢复自动排序。
 * 紧凑度对齐 main 上的端点图标列（chip 32 / 图标 18 / 间距 2），但不做 52px 那条独立左侧边。
 * 图标正下方的小点 = 这个 agent 的会话活动（正在跑 / 刚跑完的状态，与行内提示灯一致）。
 */
import { Icon, t, Tooltip } from '@nomi-ai/ui';
import {
  IconArrowDown as ArrowDown,
  IconArrowUp as ArrowUp,
  IconEye as Eye,
  IconEyeOff as EyeOff,
} from '@tabler/icons-react';
import React, { useEffect, useLayoutEffect, useRef, useState } from 'react';

import type { ConversationBackend } from '../../types/chat';
import { ENDPOINT_FULL } from '../../utils/endpointBadge';
import { EndpointIcon } from '../EndpointIcon';

import styles from './AgentFilterRail.module.css';
import { isPinnedAgent, type AgentLive } from './agentStrip';
import { AnchoredPopover } from './AnchoredPopover';
import { SIDEBAR_ICONS } from './icons';

const nameOf = (b: ConversationBackend) => ENDPOINT_FULL[b]();

export const AgentFilterRail: React.FC<{
  /** 条上显示的 agent（顺序即图标顺序，≤ 5 个：Nomi + 已装的 CLI） */
  visible: readonly ConversationBackend[];
  /** 设置菜单里的全部行：只列已装的 agent，条上的在前，其余按默认顺序接在后面 */
  menuOrder: readonly ConversationBackend[];
  /** 当前视图的 agent（CLI 模式总有且只有这一个） */
  active: ConversationBackend;
  /** 每个 agent 的会话数（提示文案与自动排序用） */
  counts: Partial<Record<ConversationBackend, number>>;
  /** 每个 agent 的会话活动状态（图标正下方的小点；空 = 不亮） */
  lives?: Partial<Record<ConversationBackend, AgentLive>>;
  /** 顺序是用户排过的（否则是自动顺序） */
  customOrder: boolean;
  onPick: (b: ConversationBackend) => void;
  /** 写回新的显示列表 / 顺序；null = 恢复自动 */
  onReorder: (order: ConversationBackend[] | null) => void;
  /** 加回 / 收起某一枚 */
  onToggle: (b: ConversationBackend, show: boolean) => void;
}> = ({ visible, menuOrder, active, counts, lives, customOrder, onPick, onReorder, onToggle }) => {
  const [menuOpen, setMenuOpen] = useState(false);
  const wrapRef = useRef<HTMLDivElement>(null);
  const btnRef = useRef<HTMLButtonElement>(null);
  const popRef = useRef<HTMLDivElement | null>(null);
  // 菜单挂到 body 上展开（面板这一列是 overflow: hidden，放原地会被裁掉）
  const [anchor, setAnchor] = useState<HTMLButtonElement | null>(null);
  useLayoutEffect(() => {
    setAnchor(menuOpen ? btnRef.current : null);
  }, [menuOpen]);

  // 点外面 / Esc 关掉设置菜单；Esc 把焦点还给按钮
  useEffect(() => {
    if (!menuOpen) return;
    const close = (e: Event) => {
      if (e instanceof KeyboardEvent) {
        if (e.key !== 'Escape') return;
        setMenuOpen(false);
        btnRef.current?.focus();
        return;
      }
      const el = e.target as Node;
      if (wrapRef.current?.contains(el) || popRef.current?.contains(el)) return;
      setMenuOpen(false);
    };
    window.addEventListener('mousedown', close);
    window.addEventListener('keydown', close);
    return () => {
      window.removeEventListener('mousedown', close);
      window.removeEventListener('keydown', close);
    };
  }, [menuOpen]);

  const tipOf = (b: ConversationBackend) =>
    t('ui.chat-settings.agent-filter-tip', nameOf(b), String(counts[b] ?? 0));

  const move = (b: ConversationBackend, delta: number) => {
    if (isPinnedAgent(b)) return;
    const i = visible.indexOf(b);
    const to = i + delta;
    if (i < 0 || to < 0 || to >= visible.length || isPinnedAgent(visible[to]!)) return;
    const next = [...visible];
    const [x] = next.splice(i, 1);
    next.splice(to, 0, x!);
    onReorder(next);
  };

  const renderMenuRow = (b: ConversationBackend) => {
    const name = nameOf(b);
    const shown = visible.includes(b);
    const pinned = isPinnedAgent(b);
    const i = visible.indexOf(b);
    return (
      <div
        key={b}
        className={styles.menuRow}
        role="group"
        aria-label={t('ui.chat-settings.agent-shown-row', name)}
      >
        <EndpointIcon backend={b} size={16} variant="color" decorative />
        <span className={styles.menuName}>{name}</span>
        <span className={styles.menuCount}>{counts[b] ?? 0}</span>
        <button
          type="button"
          className={styles.menuIcon}
          aria-label={t('ui.chat-settings.move-agent-up', name)}
          disabled={pinned || !shown || i <= 0 || isPinnedAgent(visible[i - 1]!)}
          data-testid={`agent-order-up-${b}`}
          onClick={() => move(b, -1)}
        >
          <Icon icon={ArrowUp} size={14} />
        </button>
        <button
          type="button"
          className={styles.menuIcon}
          aria-label={t('ui.chat-settings.move-agent-down', name)}
          disabled={pinned || !shown || i === visible.length - 1}
          data-testid={`agent-order-down-${b}`}
          onClick={() => move(b, 1)}
        >
          <Icon icon={ArrowDown} size={14} />
        </button>
        <button
          type="button"
          className={styles.menuIcon}
          aria-label={
            pinned
              ? t('ui.chat-settings.agent-always-shown', name)
              : shown
                ? t('ui.chat-settings.hide-agent', name)
                : t('ui.chat-settings.show-agent', name)
          }
          aria-pressed={shown}
          disabled={pinned}
          data-testid={`agent-hide-${b}`}
          onClick={() => onToggle(b, !shown)}
        >
          <Icon icon={shown ? Eye : EyeOff} size={14} />
        </button>
      </div>
    );
  };

  return (
    <div
      ref={wrapRef}
      className={styles.rail}
      role="group"
      aria-label={t('ui.cli-monitor.filter-by-endpoint')}
      data-testid="agent-filter-rail"
    >
      {visible.map((b) => {
        const tip = tipOf(b);
        const live = lives?.[b] ?? '';
        return (
          <Tooltip key={b} placement="right" content={tip} className={styles.chipTip}>
            <button
              type="button"
              className={styles.chip}
              aria-pressed={active === b}
              aria-label={tip}
              data-testid={`agent-filter-${b}`}
              onClick={() => onPick(b)}
            >
              <EndpointIcon backend={b} size={18} variant="color" decorative />
              {/* 会话活动：图标正下方的小点（跑着亮、跑完留结果色，与行内提示灯同口径） */}
              {live && (
                <span
                  className={styles.chipDot}
                  data-live={live}
                  data-testid={`agent-live-${b}`}
                  aria-hidden="true"
                />
              )}
            </button>
          </Tooltip>
        );
      })}

      <div className={styles.menuWrap}>
        <button
          ref={btnRef}
          type="button"
          className={styles.chip}
          aria-label={t('ui.chat-settings.choose-which-agents-show-in-the-sidebar')}
          aria-haspopup="dialog"
          aria-expanded={menuOpen}
          data-testid="agent-filter-menu"
          onClick={() => setMenuOpen((o) => !o)}
        >
          {/* 三个点：调整这一列显示哪几枚 agent、它们的位置（图标尺寸对齐 main 的 nav = 18） */}
          <Icon icon={SIDEBAR_ICONS.visibility} size={18} />
        </button>
        {menuOpen && (
          <AnchoredPopover anchor={anchor} popRef={popRef}>
            <div
              className={`${styles.menu} cd-motion-pop`}
              role="dialog"
              aria-label={t('ui.chat-settings.agents-shown-in-the-sidebar')}
              data-testid="agent-filter-menu-panel"
            >
              <p className={styles.menuHint}>{t('ui.chat-settings.agent-filter-hint')}</p>
              {menuOrder.map(renderMenuRow)}
              <div className={styles.menuFoot}>
                <button
                  type="button"
                  className={styles.menuAction}
                  data-testid="agent-order-reset"
                  onClick={() => onReorder(null)}
                >
                  {customOrder
                    ? t('ui.chat-settings.sort-by-conversation-count')
                    : t('ui.chat-settings.sorted-by-conversation-count')}
                </button>
              </div>
            </div>
          </AnchoredPopover>
        )}
      </div>
    </div>
  );
};
