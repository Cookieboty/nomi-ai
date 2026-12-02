/**
 * 侧栏搜索（Codex 式）：点放大镜或 Mod+F 弹出居中的搜索窗。
 * 没输入时是「快捷操作」（新对话）+「最近对话」；输入后是对话与本机历史的模糊搜索结果。
 * ↑↓ 选择、Enter 打开；Esc 先清空再关闭，点窗外也关闭。
 */
import { Icon, t, useLocale } from '@nomi-ai/ui';
import {
  IconListCheck as ListChecks,
  IconEdit as SquarePen,
  IconX as X,
} from '@tabler/icons-react';
import React, { useEffect, useMemo, useState } from 'react';
import { createPortal } from 'react-dom';

import { usePrismRim } from '../../hooks/usePrismRim';
import { hostAssetUrl } from '../../services/api';
import type { HarnessTabMeta } from '../../services/harnessClient';
import type { HistorySession } from '../../services/historyClient';
import { sessionPlace } from '../../services/projects';
import { sessionEndpointKey } from '../../utils/endpointBadge';
import { rankItems, type Ranked } from '../../utils/fuzzy';
import { isImeComposing } from '../../utils/keyboard';
import { useAssets } from '../AssetLibrary';
import { sourceName, type AssetItem } from '../AssetLibrary/ImageViewer';
import { EndpointIcon } from '../EndpointIcon';
import { useTasks } from '../Tasks';

import styles from './SearchDialog.module.css';
import { Highlight, SearchIcon, type SearchEntry } from './searchSupport';
import { liveOf, rel } from './SidebarRows';
import type { Meta } from './types';

type SearchTab = 'all' | 'chats' | 'tasks' | 'assets';

const tabLabel = (id: SearchTab): string =>
  id === 'all'
    ? t('ui.providers-schedule.all')
    : id === 'chats'
      ? t('ui.chat-settings.chats')
      : id === 'tasks'
        ? t('ui.providers-schedule.tasks')
        : t('ui.media.asset-library');

const parseKeyHints = (raw: string) =>
  raw
    .split(' · ')
    .filter((_, idx) => idx === 0 || idx === 1 || idx === 3)
    .map((part) => {
      const sp = part.indexOf(' ');
      return sp > 0
        ? { key: part.slice(0, sp), label: part.slice(sp + 1) }
        : { key: part, label: '' };
    });

/** 素材的标题：生成时的提示词，没有就用文件名 */
const assetTitle = (x: AssetItem) => x.prompt?.trim() || baseName(x.file);

const baseName = (p: string) =>
  p
    .replace(/[\\/]+$/, '')
    .split(/[\\/]/)
    .pop() || p;

export const SearchDialog: React.FC<{
  query: string;
  onQuery: (q: string) => void;
  inputRef: React.RefObject<HTMLInputElement | null>;
  onKeyDown: (e: React.KeyboardEvent<HTMLInputElement>) => void;
  onClose: () => void;
  /** 有输入（防抖后）：显示搜索结果 */
  searching: boolean;
  shown: ReadonlyArray<Ranked<SearchEntry>>;
  total: number;
  max: number;
  activeIdx: number;
  onActive: (i: number) => void;
  indexing: boolean;
  canSearchMore: boolean;
  onSearchMore: () => void;
  openingKey: string | null | undefined;
  tabById: Map<string, HarnessTabMeta>;
  onOpenConv: (id: string) => void;
  onOpenHist: (h: HistorySession) => void;
  onCtx: (id: string, e: React.MouseEvent) => void;
  /** 没输入时列出的最近对话 */
  recent: readonly Meta[];
  newLabel: string;
  newHint: string;
  onNew: () => void;
  /** 打开某个任务 / 素材（没有时不显示对应的标签页） */
  onOpenTask?: (id: string) => void;
  onOpenAsset?: (file: string) => void;
}> = ({
  query,
  onQuery,
  inputRef,
  onKeyDown,
  onClose,
  searching,
  shown,
  total,
  max,
  activeIdx,
  onActive,
  indexing,
  canSearchMore,
  onSearchMore,
  openingKey,
  tabById,
  onOpenConv,
  onOpenHist,
  onCtx,
  recent,
  newLabel,
  newHint,
  onNew,
  onOpenTask,
  onOpenAsset,
}) => {
  useLocale();
  const [tab, setTab] = useState<SearchTab>('all');
  // 只在搜索窗开着时读任务与素材（各自的页面也用同一份接口）
  const { data } = useTasks(!!onOpenTask);
  const { items: assetItems } = useAssets(!!onOpenAsset);
  const q = query.trim();
  const tasks = useMemo(
    () =>
      rankItems(
        [...(data?.tasks ?? [])].sort((a, b) => b.updatedAt - a.updatedAt),
        q,
        (x) => [
          { text: x.title, weight: 3, highlight: true },
          { text: x.goal, weight: 1 },
        ],
      ),
    [data, q],
  );
  const assets = useMemo(
    () =>
      rankItems(
        [...(assetItems ?? [])].sort((a, b) => b.createdAt - a.createdAt),
        q,
        (x) => [
          { text: assetTitle(x), weight: 3, highlight: true },
          { text: sourceName(x.source), weight: 1 },
        ],
      ),
    [assetItems, q],
  );
  const tabs: SearchTab[] = ['all', 'chats'];
  if (onOpenTask) tabs.push('tasks');
  if (onOpenAsset) tabs.push('assets');
  const showChats = tab === 'all' || tab === 'chats';
  // 「全部」里任务 / 素材只在有输入时出现（没输入时是快捷操作 + 最近对话），各取前几条
  const showTasks = !!onOpenTask && (tab === 'tasks' || (tab === 'all' && !!q));
  const showAssets = !!onOpenAsset && (tab === 'assets' || (tab === 'all' && !!q));
  const cap = <T,>(list: T[]) => (tab === 'all' ? list.slice(0, 5) : list.slice(0, 50));
  const {
    ref: rimRef,
    onPointerMove: onRimMove,
    onPointerLeave: onRimLeave,
  } = usePrismRim<HTMLDivElement>();
  const [idleIdx, setIdleIdx] = useState(0);
  useEffect(() => {
    inputRef.current?.focus();
  }, [inputRef]);
  const sel = Math.min(activeIdx, Math.max(shown.length - 1, 0));
  const idleCount = showChats && !searching ? 1 + recent.length : 0;
  const activeIdleIdx = idleCount > 0 ? Math.min(idleIdx, idleCount - 1) : 0;
  const placeOf = (m: Meta) => sessionPlace(m, m.tabId ? tabById.get(m.tabId) : undefined);
  const keyHints = parseKeyHints(t('ui.slash-commands.select-enter-run-tab-complete-esc-close'));

  const handleKeyDown = (e: React.KeyboardEvent<HTMLInputElement>) => {
    if (!searching && showChats && idleCount > 0 && !isImeComposing(e)) {
      if (e.key === 'ArrowDown') {
        e.preventDefault();
        setIdleIdx((i) => (i + 1) % idleCount);
        return;
      }
      if (e.key === 'ArrowUp') {
        e.preventDefault();
        setIdleIdx((i) => (i - 1 + idleCount) % idleCount);
        return;
      }
      if (e.key === 'Enter') {
        e.preventDefault();
        if (activeIdleIdx === 0) {
          onClose();
          onNew();
        } else {
          const target = recent[activeIdleIdx - 1];
          if (target) onOpenConv(target.id);
        }
        return;
      }
    }
    onKeyDown(e);
  };

  return createPortal(
    <div
      className={styles.overlay}
      data-testid="sidebar-search-overlay"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div
        ref={rimRef}
        onPointerMove={onRimMove}
        onPointerLeave={onRimLeave}
        className={styles.dialog}
        role="dialog"
        aria-modal="true"
        aria-label={t('ui.cli-monitor.search-conversations')}
        data-testid="sidebar-search"
      >
        <div className={styles.header}>
          <div className={styles.searchWell} role="search">
            <span className={styles.searchGlyph} aria-hidden>
              <SearchIcon />
            </span>
            <input
              ref={inputRef}
              className={styles.searchInput}
              type="text"
              role="searchbox"
              value={query}
              placeholder={t('ui.cli-monitor.search-conversations-ellipsis')}
              aria-label={t('ui.cli-monitor.search-conversations')}
              aria-controls="sidebar-search-results"
              aria-activedescendant={searching && shown.length ? `sb-result-${sel}` : undefined}
              autoComplete="off"
              spellCheck={false}
              data-testid="sidebar-search-input"
              onChange={(e) => onQuery(e.target.value)}
              onKeyDown={handleKeyDown}
            />
            <button
              type="button"
              className={styles.searchClear}
              aria-label={
                query ? t('ui.cli-monitor.clear-search') : t('ui.cli-monitor.close-search')
              }
              data-testid="sidebar-search-clear"
              onClick={() => (query ? (onQuery(''), inputRef.current?.focus()) : onClose())}
            >
              <Icon icon={X} size={13} />
            </button>
          </div>
        </div>

        <div className={styles.body}>
          {showChats && !searching && (
            <>
              <div className={styles.groupLabel}>{t('ui.cli-monitor.quick-actions')}</div>
              <button
                type="button"
                className={`${styles.row} ${activeIdleIdx === 0 ? styles.rowActive : ''}`}
                data-testid="search-new-chat"
                onMouseMove={() => setIdleIdx(0)}
                onClick={() => {
                  onClose();
                  onNew();
                }}
              >
                <span className={`${styles.iconBadge} ${styles.iconBadgeAccent}`} aria-hidden>
                  <Icon icon={SquarePen} size={14} />
                </span>
                <span className={styles.rowMain}>
                  <span className={styles.rowTitle}>{newLabel}</span>
                </span>
                {newHint && (
                  <span className={styles.rowMeta}>
                    <kbd className={styles.kbdBadge}>{newHint}</kbd>
                  </span>
                )}
              </button>
              {recent.length > 0 && (
                <div className={styles.groupLabel}>{t('ui.cli-monitor.recent-chats')}</div>
              )}
              {recent.map((c, idx) => {
                const rowIdx = idx + 1;
                const live = liveOf(c.tabId ? tabById.get(c.tabId) : undefined);
                const place = placeOf(c);
                return (
                  <button
                    key={c.id}
                    type="button"
                    className={`${styles.row} ${activeIdleIdx === rowIdx ? styles.rowActive : ''}`}
                    data-testid="search-recent"
                    data-conversation-id={c.id}
                    onMouseMove={() => setIdleIdx(rowIdx)}
                    onClick={() => onOpenConv(c.id)}
                  >
                    <span className={styles.iconBadge} aria-hidden>
                      <EndpointIcon
                        backend={sessionEndpointKey(c)}
                        size={15}
                        variant="color"
                        decorative
                      />
                      {live && <span className={styles.liveDot} data-live={live} />}
                    </span>
                    <span className={styles.rowMain}>
                      <span className={styles.rowTitle}>
                        {c.name ? t(c.name) : t('ui.chat-settings.new-chat')}
                      </span>
                    </span>
                    <span className={styles.rowMeta}>
                      {place.label && <span className={styles.placePill}>{place.label}</span>}
                      <span className={styles.timeMono}>{rel(c.updatedAt)}</span>
                    </span>
                  </button>
                );
              })}
            </>
          )}
          {showChats && searching && (
            <div
              id="sidebar-search-results"
              role="listbox"
              aria-label={t('ui.cli-monitor.search-results')}
              data-testid="sidebar-search-results"
            >
              <div
                className={styles.groupLabel}
                aria-live="polite"
                data-testid="sidebar-search-count"
              >
                {t('ui.cli-monitor.search-results-count', total)}
                {indexing ? ['', t('ui.cli-monitor.indexing-history')].join(' · ') : ''}
              </div>
              {shown.map(({ item, ranges }, i) => {
                const selected = i === sel;
                const cls = `${styles.row} ${selected ? styles.rowActive : ''}`;
                if (item.kind === 'conv') {
                  const c = item.meta;
                  const live = liveOf(c.tabId ? tabById.get(c.tabId) : undefined);
                  const place = placeOf(c);
                  return (
                    <button
                      key={item.id}
                      id={`sb-result-${i}`}
                      type="button"
                      role="option"
                      aria-selected={selected}
                      className={cls}
                      data-testid="search-result"
                      data-kind="conv"
                      data-backend={c.backend}
                      data-conversation-id={c.id}
                      onMouseMove={() => onActive(i)}
                      onClick={() => onOpenConv(c.id)}
                      onContextMenu={(e) => onCtx(c.id, e)}
                    >
                      <span className={styles.iconBadge} aria-hidden>
                        <EndpointIcon
                          backend={sessionEndpointKey(c)}
                          size={15}
                          variant="color"
                          decorative
                        />
                        {live && <span className={styles.liveDot} data-live={live} />}
                      </span>
                      <span className={styles.rowMain}>
                        <span className={styles.rowTitle}>
                          <Highlight text={item.title} ranges={ranges} />
                        </span>
                      </span>
                      <span className={styles.rowMeta}>
                        {place.label && <span className={styles.placePill}>{place.label}</span>}
                        <span className={styles.timeMono}>{rel(c.updatedAt)}</span>
                      </span>
                    </button>
                  );
                }
                const h = item.h;
                return (
                  <button
                    key={item.id}
                    id={`sb-result-${i}`}
                    type="button"
                    role="option"
                    aria-selected={selected}
                    className={cls}
                    data-testid="search-result"
                    data-kind="hist"
                    data-backend={h.backend}
                    data-session-id={h.sessionId}
                    data-cwd-missing={h.cwdMissing || undefined}
                    aria-busy={openingKey === h.key}
                    onMouseMove={() => onActive(i)}
                    onClick={() => onOpenHist(h)}
                  >
                    <span className={styles.iconBadge} aria-hidden>
                      <EndpointIcon backend={h.backend} size={15} variant="color" decorative />
                    </span>
                    <span className={styles.rowMain}>
                      <span className={styles.rowTitle}>
                        <Highlight text={h.title} ranges={ranges} />
                      </span>
                    </span>
                    <span className={styles.rowMeta}>
                      <span className={styles.timeMono}>{rel(h.updatedAt)}</span>
                    </span>
                  </button>
                );
              })}
              {total > max && (
                <div className={styles.cappedNote} data-testid="sidebar-search-capped">
                  {t('ui.cli-monitor.showing-the-first-only-type-more-to-narrow', max)}
                </div>
              )}
              {total === 0 && (
                <div className={styles.empty} data-testid="sidebar-search-empty">
                  {indexing
                    ? t('ui.cli-monitor.searching')
                    : t('ui.cli-monitor.no-matching-conversations')}
                </div>
              )}
              {canSearchMore && (
                <button
                  type="button"
                  className={styles.moreBtn}
                  onClick={onSearchMore}
                  disabled={indexing}
                  data-testid="sidebar-search-more"
                >
                  {indexing
                    ? t('ui.mascot-theme.loading')
                    : t('ui.cli-monitor.search-older-history')}
                </button>
              )}
            </div>
          )}
          {showTasks && (
            <>
              <div className={styles.groupLabel}>{t('ui.providers-schedule.tasks')}</div>
              {tasks.length === 0 && (
                <div className={styles.empty}>{t('ui.cli-monitor.no-matching-tasks')}</div>
              )}
              {cap(tasks).map(({ item, ranges }) => (
                <button
                  key={item.id}
                  type="button"
                  className={styles.row}
                  data-testid="search-task"
                  onClick={() => {
                    onClose();
                    onOpenTask?.(item.id);
                  }}
                >
                  <span className={styles.iconBadge} aria-hidden>
                    <Icon icon={ListChecks} size={14} />
                  </span>
                  <span className={styles.rowMain}>
                    <span className={styles.rowTitle}>
                      <Highlight text={item.title} ranges={ranges} />
                    </span>
                  </span>
                  <span className={styles.rowMeta}>
                    <span className={styles.timeMono}>{rel(item.updatedAt)}</span>
                  </span>
                </button>
              ))}
            </>
          )}
          {showAssets && (
            <>
              <div className={styles.groupLabel}>{t('ui.media.asset-library')}</div>
              {assets.length === 0 && (
                <div className={styles.empty}>{t('ui.cli-monitor.no-matching-assets')}</div>
              )}
              {tab === 'assets' ? (
                // 素材库标签：缩略图网格，下面一行提示词
                <div className={styles.assetGrid}>
                  {cap(assets).map(({ item }) => (
                    <button
                      key={item.file}
                      type="button"
                      className={styles.assetTile}
                      data-testid="search-asset"
                      onClick={() => {
                        onClose();
                        onOpenAsset?.(item.file);
                      }}
                    >
                      <img
                        src={hostAssetUrl(item.url)}
                        alt=""
                        loading="lazy"
                        referrerPolicy="no-referrer"
                      />
                      <span className={styles.assetName}>{assetTitle(item)}</span>
                    </button>
                  ))}
                </div>
              ) : (
                cap(assets).map(({ item, ranges }) => (
                  <button
                    key={item.file}
                    type="button"
                    className={styles.row}
                    data-testid="search-asset"
                    onClick={() => {
                      onClose();
                      onOpenAsset?.(item.file);
                    }}
                  >
                    <img
                      className={styles.thumb}
                      src={hostAssetUrl(item.url)}
                      alt=""
                      loading="lazy"
                      referrerPolicy="no-referrer"
                    />
                    <span className={styles.rowMain}>
                      <span className={styles.rowTitle}>
                        <Highlight text={assetTitle(item)} ranges={ranges} />
                      </span>
                    </span>
                    <span className={styles.rowMeta}>
                      <span className={styles.placePill}>{sourceName(item.source)}</span>
                    </span>
                  </button>
                ))
              )}
            </>
          )}
        </div>

        {/* 底部栏：左侧内凹分段胶囊（全部 / 对话 / 任务 / 素材库），右侧键盘提示 */}
        <div className={styles.footer}>
          <div
            className={styles.tabs}
            role="tablist"
            aria-label={t('ui.cli-monitor.search-conversations')}
          >
            {tabs.map((id) => (
              <button
                key={id}
                type="button"
                role="tab"
                aria-selected={tab === id}
                className={styles.tab}
                onClick={() => {
                  setTab(id);
                  inputRef.current?.focus();
                }}
                data-testid={`search-tab-${id}`}
              >
                {tabLabel(id)}
              </button>
            ))}
          </div>
          <div className={styles.keyHints} aria-hidden="true">
            {keyHints.map((h) => (
              <span key={h.key} className={styles.keyHint}>
                <kbd className={styles.keyCap}>{h.key}</kbd>
                <span>{h.label}</span>
              </span>
            ))}
          </div>
        </div>
      </div>
    </div>,
    document.body,
  );
};
