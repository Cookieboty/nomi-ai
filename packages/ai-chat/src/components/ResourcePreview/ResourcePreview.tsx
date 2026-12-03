import { Icon, t, useTabIndicator } from '@nomi-ai/ui';
import {
  IconMaximize as Expand,
  IconFileCode2 as FileCode2,
  IconFileText as FileText,
  IconGitCompare as GitCompareArrows,
  IconLayoutSidebarRightCollapse as SidebarCollapse,
  IconLayoutSidebarRightExpand as SidebarExpand,
  IconListDetails as ListDetails,
  IconArrowsMinimize as Minimize2,
  IconPencil as Pencil,
  IconRefresh as RefreshCw,
  IconSearch as Search,
  IconX as X,
} from '@tabler/icons-react';
import React, { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';

import {
  type DiffTabSpec,
  type ResourceContextValue,
  type ResourceEntry,
} from '../../contexts/ResourceContext';
import {
  scrollTabIntoStrip,
  useDirectionalTabMotion,
  useTabStripFlip,
} from '../../hooks/useTabMotion';
import { hostAssetUrl } from '../../services/api';
import { isExternalResource, openExternalResource } from '../../services/externalResource';
import { resourcePreviewClient, type PreviewResult } from '../../services/resourcePreviewClient';
import {
  clearFilePathDrag,
  previewEntryFilePath,
  startFilePathDrag,
} from '../../utils/filePathDrag';
import { isImeComposing, shouldIgnoreEscape } from '../../utils/keyboard';
import { basename, dirname, resourceTarget, workspaceFileHref } from '../../utils/resourceLinks';
import { confirmDialog } from '../ConfirmDialog';
import { dismissPreviewChat } from '../PreviewChat/dismiss';
import { FileReview } from '../SessionWorkspace/FileReview';
import { dirtyReviewDrafts, dropReviewDrafts } from '../SessionWorkspace/reviewDrafts';

import { CodeDocument } from './CodeDocument';
import { resolveCodeLanguage } from './codeSyntax';
import { codeViewAt, revealCodeLine } from './codeViewModel';
import type { DocumentAnchor } from './documentAnchor';
import type { DocumentNavigation } from './documentNavigation';
import type { MarkdownReplaceHandle } from './EditableMarkdown';
import { MarkdownDocument } from './MarkdownDocument';
import {
  acquirePreviewEdit,
  getPreviewEdits,
  flushPreviewEdits,
  releasePreviewEdit,
  usePreviewEdit,
  type PreviewEditSession,
} from './previewEdits';
import { PreviewFilePicker } from './PreviewFilePicker';
import { PreviewFind, type PreviewFindHandle } from './PreviewFind';
import { PreviewRenderBoundary } from './PreviewRenderBoundary';
import { usePreviewSelectionMenu } from './PreviewSelectionMenu';
import { PreviewTabMenu, type PreviewTabMenuTarget } from './PreviewTabMenu';
import styles from './ResourcePreview.module.css';
import { useMarkdownEditHistory } from './useMarkdownEditHistory';

export interface PreviewEntry extends ResourceEntry {
  navigation?: DocumentNavigation;
  /** 文件的 Diff 标签（与同一文件的文件标签是两个标签） */
  diff?: DiffTabSpec;
}
const noop = () => undefined;

/**
 * 标签栏由外面画时（对话旁的标签区，见 SideWorkspace），外面经这个句柄切换 / 关闭文件标签：
 * 走和自己标签栏同一套（先存草稿、Diff 草稿要确认、右键菜单）。
 */
export interface PreviewTabsControl {
  activate: (key: string) => void;
  close: (keys: string[]) => void;
  openMenu: (target: PreviewTabMenuTarget) => void;
}
interface ViewState {
  source: boolean;
  scroll: number;
  sourceScroll: number;
  anchor?: DocumentAnchor;
  /**
   * 文档目录是否展开。undefined = 跟模式默认：全屏时默认展、非全屏（嵌在侧边栏）时默认收。
   * 用户手动开合过一次后就以这个值为准。
   */
  outline?: boolean;
  outlineWidth?: number;
  navigationSequence?: number;
  editing?: boolean;
}
const INITIAL: ViewState = { source: false, scroll: 0, sourceScroll: 0 };
const errorKey: Record<string, string> = {
  unavailable: 'ui.session-workspace.preview-error-unavailable',
  invalid: 'ui.session-workspace.preview-error-invalid',
  workspace: 'ui.session-workspace.preview-error-workspace',
  ambiguous: 'ui.session-workspace.preview-error-ambiguous',
  missing: 'ui.session-workspace.preview-error-missing',
  denied: 'ui.session-workspace.preview-error-denied',
  read: 'ui.session-workspace.preview-error-read',
  unsupported: 'ui.session-workspace.preview-error-unsupported',
  changed: 'ui.session-workspace.preview-error-changed',
  encoding: 'ui.session-workspace.preview-error-encoding',
  network: 'ui.session-workspace.preview-error-network',
  authorization: 'ui.session-workspace.preview-error-authorization',
  browser: 'ui.session-workspace.preview-error-browser',
};

export const ResourcePreview: React.FC<{
  entries: PreviewEntry[];
  activeKey: string;
  expanded: boolean;
  originMismatch: boolean;
  conversationConnected?: boolean;
  onActive: (key: string) => void;
  onCloseEntry: (key: string) => void;
  onCloseEntries: (keys: string[]) => void;
  onExpanded: (expanded: boolean) => void;
  onOpen: ResourceContextValue['open'];
  /** 隐藏文件 tabs；打开文件页内部会保留自己的 tabs。 */
  hideTabs?: boolean;
  /** 在工作区页内部嵌入；允许同时显示自己的文件 tabs。 */
  embedded?: boolean;
  /** 不是当前标签（隐藏着挂载）：不接管 Esc、不抢焦点 */
  inactive?: boolean;
  controlRef?: React.MutableRefObject<PreviewTabsControl | null>;
  /** 右侧工作区文件目录栏是否展开 */
  treeOpen?: boolean;
  /** 切换显示 / 隐藏右侧工作区文件目录栏 */
  onToggleTree?: () => void;
}> = ({
  entries,
  activeKey,
  expanded,
  originMismatch,
  conversationConnected = false,
  onActive,
  onCloseEntry,
  onCloseEntries,
  onExpanded,
  onOpen,
  hideTabs = false,
  embedded = false,
  inactive = false,
  controlRef,
  treeOpen = true,
  onToggleTree,
}) => {
  const active = entries.find((e) => e.key === activeKey) ?? entries[entries.length - 1]!;
  const entryKeys = useMemo(() => entries.map((e) => e.key), [entries]);
  const fileMotion = useDirectionalTabMotion(entryKeys, active.key);
  const { listRef: fileTabsRef, indicator: tabIndicator } = useTabIndicator<HTMLDivElement>(
    `${active.key}\0${entryKeys.join('\0')}\0${hideTabs}`,
    '[data-preview-tab-key][data-active]',
  );
  useTabStripFlip(fileTabsRef, entryKeys, 'data-preview-tab-key');
  // 新开或切换到视口外的文件标签时，自动横向滚入标签栏可视区（修复图2未聚焦到新文件标签的问题）
  useLayoutEffect(() => {
    if (hideTabs || inactive) return;
    const strip = fileTabsRef.current;
    if (!strip) return;
    const targetTab = Array.from(
      strip.querySelectorAll<HTMLElement>('[data-preview-tab-key]'),
    ).find((el) => el.dataset.previewTabKey === active.key);
    scrollTabIntoStrip(strip, targetTab, true);
  }, [active.key, entryKeys.length, hideTabs, inactive, fileTabsRef]);
  // 普通鼠标滚轮的竖向滚动映射为标签栏横向滚动（原生只支持触控板横滑与 Shift+滚轮）；
  // 没溢出或已滚到两端时不拦截，把滚动留给外层。React 的 onWheel 是被动监听，拦默认行为要原生注册。
  useEffect(() => {
    if (hideTabs) return;
    const strip = fileTabsRef.current;
    if (!strip) return;
    const onWheel = (event: WheelEvent) => {
      if (event.shiftKey || event.ctrlKey || event.altKey || event.metaKey) return;
      if (Math.abs(event.deltaX) >= Math.abs(event.deltaY)) return;
      if (strip.scrollWidth <= strip.clientWidth) return;
      const unit = event.deltaMode === 1 ? 16 : event.deltaMode === 2 ? strip.clientWidth : 1;
      const before = strip.scrollLeft;
      strip.scrollLeft += event.deltaY * unit;
      if (strip.scrollLeft !== before) event.preventDefault();
    };
    strip.addEventListener('wheel', onWheel, { passive: false });
    return () => strip.removeEventListener('wheel', onWheel);
  }, [fileTabsRef, hideTabs]);
  /** 当前是文件的 Diff 标签：内容区换成 Diff，文件视图的工具栏 / 内容只隐藏 */
  const activeDiff = active.diff;
  const [loaded, setLoaded] = useState<{
    key: string;
    result: PreviewResult;
    cwd?: string;
    edit?: PreviewEditSession;
  } | null>(null);
  const [views, setViews] = useState<Record<string, ViewState>>({});
  const [reloadNonce, setReloadNonce] = useState(0);
  const sourceRef = useRef<HTMLElement>(null);
  const root = useRef<HTMLElement>(null);
  const markdownReplaceRef = useRef<MarkdownReplaceHandle | null>(null);
  const findControlRef = useRef<PreviewFindHandle | null>(null);
  const sourceViewport = useRef<{ key: string; element: HTMLElement } | null>(null);
  const location = resourceTarget(active.href);
  const fragment = location?.fragment;
  const savedView = views[active.key] ?? { ...INITIAL, source: !!location?.line };
  const navigation = useMemo(
    () => active.navigation ?? (fragment !== undefined ? { fragment, sequence: 0 } : undefined),
    [active.navigation, fragment],
  );
  const pendingNavigation =
    navigation && savedView.navigationSequence !== navigation.sequence ? navigation : undefined;
  const view = pendingNavigation ? { ...savedView, source: false } : savedView;
  // 文档目录是否展开：用户手动开合过就听用户的；没动过时空屏默认展、非全屏默认收
  const outlineOpen = view.outline ?? expanded;
  const onNavigated = useCallback(
    (top: number) => {
      if (!navigation) return;
      setViews((old) => ({
        ...old,
        [active.key]: {
          ...(old[active.key] ?? INITIAL),
          source: false,
          scroll: top,
          navigationSequence: navigation.sequence,
        },
      }));
    },
    [active.key, navigation],
  );
  const located = useRef(new Set<string>());
  const [menu, setMenu] = useState<PreviewTabMenuTarget | null>(null);
  const [draggingKey, setDraggingKey] = useState<string | null>(null);
  const dragFromClose = useRef(false);
  const [resolvedPaths, setResolvedPaths] = useState<Record<string, string>>({});
  /** 外面的标签栏右键：打开同一个关闭菜单 */
  const openMenuRef = useRef(setMenu);
  const menuRef = useRef(menu);
  const closeAll = useRef<() => void>(() => undefined);
  const closing = useRef(false);
  const focusLayout = useRef({ expanded, onExpanded, inactive });
  useLayoutEffect(() => {
    focusLayout.current = { expanded, onExpanded, inactive };
  }, [expanded, onExpanded, inactive]);
  const mounted = useRef(false);
  const dismissMenu = useCallback((restoreFocus = false) => {
    if (restoreFocus) menuRef.current?.trigger.focus({ preventScroll: true });
    setMenu(null);
  }, []);
  useLayoutEffect(() => {
    menuRef.current = menu;
  }, [menu]);
  // A file can also disappear after an asynchronous external/image handoff.
  if (menu && !entries.some((entry) => entry.key === menu.key)) setMenu(null);
  const updateView = (patch: Partial<ViewState>) =>
    setViews((old) => ({ ...old, [active.key]: { ...(old[active.key] ?? INITIAL), ...patch } }));
  const result = loaded && loaded.key === active.key ? loaded.result : null;
  const {
    key: resourceKey,
    href: resourceHref,
    scope: resourceScope,
    image: resourceImage,
  } = active;
  const resourceIsDiff = !!activeDiff;
  useEffect(() => {
    // Diff 标签的内容由 FileReview 自己读，不走文件预览的读盘 / 授权
    if (resourceIsDiff) return;
    let stale = false;
    let capability: string | undefined;
    let acquired = false;
    const run = async () => {
      const target = resourceTarget(resourceHref);
      if (isExternalResource(resourceHref, resourceImage)) {
        const opened = await openExternalResource(resourceScope.cwd ?? '', resourceHref);
        if (!stale && opened.ok) onCloseEntry(resourceKey);
        else if (!stale) setLoaded({ key: resourceKey, result: { ok: false, code: 'browser' } });
        return;
      }
      let result: PreviewResult;
      let resolvedCwd = resourceScope.cwd ?? '';
      let resolvedPath = target?.path;
      // 用户确认过才放行的工作区外文件：续期重开时也要带上，否则保存不回去
      let allowOutside = false;
      if (!target) result = { ok: false, code: 'invalid' };
      else if (!target.path && !target.web)
        result = { ok: true, kind: 'image', url: hostAssetUrl(resourceHref), path: resourceHref };
      else if (target.web) result = await resourcePreviewClient.web(resourceHref);
      else {
        result = await resourcePreviewClient.open(resourceScope.cwd ?? '', target.path!);
        const isRelativePath =
          !/^(?:\/|~[\\/]|…[\\/]|\.{3}[\\/]|[A-Za-z]:[\\/])/.test(target.path!) &&
          !target.path!.includes('..');
        if (!stale && result.code === 'missing' && resourceScope.fallbackCwds?.length) {
          const base = (resourceScope.cwd ?? '').replace(/\\/g, '/').replace(/\/$/, '');
          const path = target.path!.replace(/\\/g, '/');
          if (isRelativePath) {
            for (const cwd of resourceScope.fallbackCwds) {
              if (stale || result.ok || result.code !== 'missing') break;
              resolvedCwd = cwd;
              resolvedPath = target.path!;
              result = await resourcePreviewClient.open(cwd, resolvedPath);
            }
          } else if (base && path.startsWith(`${base}/`)) {
            // Only relocate a file known to be inside the original root. Do not guess outside paths.
            const relative = path.slice(base.length + 1);
            for (const cwd of resourceScope.fallbackCwds) {
              if (stale || result.ok || result.code !== 'missing') break;
              resolvedCwd = cwd;
              resolvedPath = resourceTarget(workspaceFileHref(cwd, relative))!.path!;
              result = await resourcePreviewClient.open(cwd, resolvedPath);
            }
          }
        }
        // 裸文件名或省略前置子目录的相对路径（如 `wails.go`）：尝试工作区内的唯一后缀解析
        if (!stale && result.code === 'missing' && isRelativePath) {
          const suffix = `.../${target.path!.replace(/\\/g, '/').replace(/^\.\//, '')}`;
          const candidateRoots = [
            resourceScope.cwd ?? '',
            ...(resourceScope.fallbackCwds ?? []),
          ].filter(Boolean);
          let ambiguousHit: { cwd: string; path: string; result: PreviewResult } | null = null;
          for (const cwd of candidateRoots) {
            if (stale || result.ok) break;
            const viaSuffix = await resourcePreviewClient.open(cwd, suffix);
            if (
              viaSuffix.ok ||
              (viaSuffix.code && viaSuffix.code !== 'missing' && viaSuffix.code !== 'ambiguous')
            ) {
              resolvedCwd = cwd;
              resolvedPath = viaSuffix.path ?? suffix;
              result = viaSuffix;
              break;
            }
            if (viaSuffix.code === 'ambiguous' && !ambiguousHit) {
              ambiguousHit = { cwd, path: viaSuffix.path ?? suffix, result: viaSuffix };
            }
          }
          if (!stale && !result.ok && result.code === 'missing' && ambiguousHit) {
            resolvedCwd = ambiguousHit.cwd;
            resolvedPath = ambiguousHit.path;
            result = ambiguousHit.result;
          }
        }
        if (!stale && result.code === 'authorization') {
          const approved = await confirmDialog({
            title: t('ui.session-workspace.preview-authorize-title'),
            message: t(
              'ui.session-workspace.preview-authorize-message',
              result.path ?? resolvedPath,
            ),
            confirmLabel: t('ui.session-workspace.preview-authorize-file'),
          });
          if (approved && !stale) {
            allowOutside = true;
            result = await resourcePreviewClient.open(resolvedCwd, resolvedPath!, true);
          }
        }
      }
      if (
        result.ok &&
        ['external', 'html', 'website', 'office', 'pdf', 'video', 'audio'].includes(
          result.kind ?? '',
        )
      ) {
        if (stale) return;
        const opened = await openExternalResource(
          resourceScope.cwd ?? '',
          result.path ?? resourceHref,
        );
        if (!stale && opened.ok) onCloseEntry(resourceKey);
        else if (!stale) setLoaded({ key: resourceKey, result: { ok: false, code: 'browser' } });
        return;
      }
      if (result.url?.startsWith('/__nomi/preview/')) capability = result.url;
      if (stale) {
        if (capability) void resourcePreviewClient.close(capability).catch(() => undefined);
        return;
      }
      if (result.ok && result.kind === 'image') {
        onOpen(resourceHref, resourceScope, {
          ...(resourceImage ?? { origin: 'document' }),
          kind: 'image',
        });
        onCloseEntry(resourceKey);
        return;
      }
      const edit = acquirePreviewEdit(resourceKey, result);
      if (edit && result.path) edit.noteOrigin(resolvedCwd, result.path, allowOutside);
      acquired = !!edit;
      if (result.ok && result.path) {
        const resolved = result.path;
        setResolvedPaths((prev) =>
          prev[resourceKey] === resolved ? prev : { ...prev, [resourceKey]: resolved },
        );
      }
      setLoaded({ key: resourceKey, result, cwd: resolvedCwd, edit });
    };
    void run().catch(() => {
      if (!stale) setLoaded({ key: resourceKey, result: { ok: false, code: 'read' } });
    });
    return () => {
      stale = true;
      if (capability) {
        if (acquired) void releasePreviewEdit(resourceKey, capability);
        else void resourcePreviewClient.close(capability).catch(() => undefined);
      }
    };
  }, [
    resourceKey,
    resourceHref,
    resourceScope,
    resourceImage,
    resourceIsDiff,
    reloadNonce,
    onCloseEntry,
    onOpen,
  ]);
  useEffect(() => {
    mounted.current = true;
    const previous = document.activeElement as HTMLElement | null;
    if (!focusLayout.current.inactive) root.current?.focus({ preventScroll: true });
    const key = (e: KeyboardEvent) => {
      if (e.key !== 'Escape' || e.defaultPrevented || isImeComposing(e)) return;
      if (focusLayout.current.inactive) return;
      const owns = (target: EventTarget | null) =>
        !!(
          target instanceof Element &&
          (root.current?.contains(target) ||
            target.closest(
              '[data-preview-chat-header], .main-content--with-changes[data-chat-covered] .chat-column, .main-content--resource-expanded > .chat-column',
            ))
        );
      if (shouldIgnoreEscape(e, owns)) return;
      if (document.querySelector('[role="dialog"][aria-modal="true"]')) return;
      e.preventDefault();
      if (e.repeat) return;
      if (dismissPreviewChat()) return;
      if (menuRef.current) {
        dismissMenu(true);
        return;
      }
      if (focusLayout.current.expanded) {
        focusLayout.current.onExpanded(false);
        return;
      }
      closeAll.current();
    };
    window.addEventListener('keydown', key);
    return () => {
      mounted.current = false;
      window.removeEventListener('keydown', key);
      if (previous?.isConnected) previous.focus({ preventScroll: true });
    };
  }, [dismissMenu]);
  const locateSource = useCallback(() => {
    const viewport =
      sourceRef.current?.closest<HTMLElement>('[data-preview-code-scroll]') ?? sourceRef.current;
    if (!viewport) return;
    if (sourceViewport.current?.element !== viewport || sourceViewport.current.key !== active.key) {
      viewport.scrollTop = view.sourceScroll;
      sourceViewport.current = { key: active.key, element: viewport };
    }
    const line = resourceTarget(active.href)?.line;
    if (
      line &&
      !located.current.has(active.key) &&
      result &&
      (view.source || result.kind === 'text')
    ) {
      const code = codeViewAt(viewport);
      if (code) {
        revealCodeLine(code, line);
        located.current.add(active.key);
        return;
      }
      const target = viewport.querySelector<HTMLElement>(`#preview-line-${line}`);
      if (target) {
        const padding = Number.parseFloat(getComputedStyle(viewport).paddingTop) || 0;
        viewport.scrollTop +=
          target.getBoundingClientRect().top - viewport.getBoundingClientRect().top - padding;
        located.current.add(active.key);
      }
    }
  }, [active.key, active.href, view.source, view.sourceScroll, result]);
  useLayoutEffect(locateSource, [locateSource]);
  const edit = loaded?.key === active.key ? loaded.edit : undefined;
  const editState = usePreviewEdit(edit);
  const documentText = edit ? editState.text : (result?.content ?? '');
  const editHistory = useMarkdownEditHistory(
    active.key,
    documentText,
    !!edit && result?.kind === 'markdown',
    entries,
  );
  const syntax = resolveCodeLanguage(result?.path ?? location?.path ?? '');
  const guarded = (action: () => void) => {
    if (!edit) {
      action();
      return;
    }
    void edit.flush().then((ok) => {
      if (ok) action();
    });
  };
  const refreshFile = () => {
    if (edit && (editState.dirty || editState.error)) {
      void confirmDialog({
        title: t('ui.session-workspace.preview-discard-draft-title'),
        message: t('ui.session-workspace.preview-refresh-discard-message'),
        confirmLabel: t('ui.knowledge-local.refresh'),
        danger: true,
      }).then((ok) => {
        if (!ok || !mounted.current) return;
        edit.discardDraft();
        setReloadNonce((n) => n + 1);
      });
      return;
    }
    setReloadNonce((n) => n + 1);
  };
  const closeEntries = (keys: string[]) => {
    if (closing.current || !keys.length) return;
    // Diff 标签里没保存的编辑：问一次，放弃才关；不放弃就切到那个标签
    const diffDrafts = dirtyReviewDrafts(keys);
    if (diffDrafts.length) {
      closing.current = true;
      void confirmDialog({
        title: t('ui.session-workspace.preview-discard-draft-title'),
        message: t('ui.session-workspace.preview-diff-draft-close-message'),
        confirmLabel: t('ui.session-workspace.preview-discard-draft'),
        danger: true,
      })
        .then((ok) => {
          closing.current = false;
          if (!mounted.current) return;
          if (!ok) {
            onActive(diffDrafts[0]!);
            return;
          }
          dropReviewDrafts(diffDrafts);
          closeEntries(keys);
        })
        .catch(() => {
          closing.current = false;
        });
      return;
    }
    const drafts = getPreviewEdits(keys);
    const remove = () => {
      const focus = document.activeElement;
      const focusClosedTab = Array.from(
        root.current?.querySelectorAll<HTMLElement>('[data-preview-tab-key]') ?? [],
      ).some((tab) => keys.includes(tab.dataset.previewTabKey!) && tab.contains(focus));
      onCloseEntries(keys);
      dropReviewDrafts(keys);
      if (focusClosedTab) root.current?.focus({ preventScroll: true });
    };
    if (!drafts.length) {
      remove();
      return;
    }
    closing.current = true;
    void flushPreviewEdits(keys)
      .then((failedKey) => {
        if (!mounted.current) return;
        if (failedKey) onActive(failedKey);
        else remove();
      })
      .finally(() => {
        closing.current = false;
      });
  };
  useLayoutEffect(() => {
    closeAll.current = () => closeEntries(entries.map((entry) => entry.key));
    if (controlRef)
      controlRef.current = {
        activate: (key) => guarded(() => onActive(key)),
        close: closeEntries,
        openMenu: (target) => openMenuRef.current(target),
      };
  });
  useEffect(
    () => () => {
      if (controlRef) controlRef.current = null;
    },
    [controlRef],
  );
  const isSource = result && ['text', 'markdown'].includes(result.kind ?? '');
  const context: ResourceContextValue = {
    scope:
      loaded?.key === active.key && loaded.cwd
        ? { ...active.scope, cwd: loaded.cwd, fallbackCwds: undefined }
        : active.scope,
    open: onOpen,
  };
  const selectionMenu = usePreviewSelectionMenu({
    root,
    fileKey: active.key,
    path: result?.path ?? location?.path,
    cwd: context.scope.cwd,
    text: documentText,
    enabled: !!result?.ok && ['text', 'markdown'].includes(result.kind ?? ''),
    canAsk: !originMismatch || conversationConnected,
  });
  const menuEntry = menu ? entries.find((entry) => entry.key === menu.key) : undefined;
  const menuCopyPath = menuEntry
    ? (previewEntryFilePath(menuEntry, resolvedPaths[menuEntry.key]) ??
      menuEntry.diff?.path ??
      resourceTarget(menuEntry.href)?.path ??
      menuEntry.href ??
      null)
    : null;
  return (
    <aside
      ref={root}
      tabIndex={-1}
      role="region"
      aria-label={t('ui.session-workspace.preview-title')}
      className={`${styles.panel} ${expanded ? styles.expanded : ''} ${embedded || hideTabs ? styles.embedded : ''}`}
      onContextMenu={activeDiff ? undefined : selectionMenu.onContextMenu}
      onMouseUp={activeDiff ? undefined : selectionMenu.onMouseUp}
      data-testid="resource-preview"
      data-expanded={expanded}
      hidden={inactive}
    >
      <div className={styles.tabBar} data-testid="resource-preview-tabbar" hidden={hideTabs}>
        <div
          ref={fileTabsRef}
          className={styles.tabs}
          role="tablist"
          aria-label={t('ui.session-workspace.preview-files')}
        >
          {!embedded && tabIndicator.visible && (
            <span
              aria-hidden="true"
              data-animate={tabIndicator.animate ? 'true' : undefined}
              className={styles.tabIndicator}
              style={{
                width: `${Math.max(14, tabIndicator.width - 14)}px`,
                transform: `translate3d(${tabIndicator.left + 7}px, 0, 0)`,
              }}
            />
          )}
          {entries.map((entry) => {
            const dragPath = previewEntryFilePath(entry, resolvedPaths[entry.key]);
            return (
              <div
                key={entry.key}
                className={styles.tab}
                data-active={entry.key === active.key || undefined}
                data-dragging={draggingKey === entry.key || undefined}
                data-preview-tab-key={entry.key}
                draggable={!!dragPath}
                onPointerDown={(event) => {
                  dragFromClose.current =
                    event.target instanceof Element &&
                    !!event.target.closest('[data-preview-tab-close]');
                }}
                onDragStart={(event) => {
                  if (!dragPath) return;
                  if (dragFromClose.current) {
                    dragFromClose.current = false;
                    event.preventDefault();
                    return;
                  }
                  startFilePathDrag(event.dataTransfer, { path: dragPath, kind: 'file' });
                  setDraggingKey(entry.key);
                }}
                onDragEnd={() => {
                  dragFromClose.current = false;
                  setDraggingKey(null);
                  clearFilePathDrag();
                }}
                onContextMenu={(event) => {
                  event.preventDefault();
                  const trigger =
                    event.currentTarget.querySelector<HTMLButtonElement>('[role="tab"]')!;
                  setMenu({ key: entry.key, x: event.clientX, y: event.clientY, trigger });
                }}
              >
                <button
                  type="button"
                  role="tab"
                  aria-selected={entry.key === active.key}
                  aria-haspopup="menu"
                  aria-expanded={menu?.key === entry.key}
                  onKeyDown={(event) => {
                    if (event.key !== 'ContextMenu' && !(event.shiftKey && event.key === 'F10'))
                      return;
                    event.preventDefault();
                    const rect = event.currentTarget.getBoundingClientRect();
                    setMenu({
                      key: entry.key,
                      x: rect.left,
                      y: rect.bottom,
                      trigger: event.currentTarget,
                    });
                  }}
                  onClick={() => guarded(() => onActive(entry.key))}
                  aria-label={
                    entry.diff
                      ? t('ui.session-workspace.diff-tab', basename(entry.diff.path))
                      : undefined
                  }
                  data-preview-diff-tab={entry.diff ? '' : undefined}
                >
                  {entry.diff ? (
                    <Icon icon={GitCompareArrows} size={13} className={styles.tabFileIcon} />
                  ) : embedded ? (
                    <Icon icon={FileText} size={13} className={styles.tabFileIcon} />
                  ) : null}
                  <span className={styles.tabName}>
                    {basename(entry.diff?.path ?? resourceTarget(entry.href)?.path ?? entry.href)}
                  </span>
                </button>
                <button
                  type="button"
                  className={styles.tabClose}
                  data-preview-tab-close=""
                  draggable={false}
                  onClick={() => closeEntries([entry.key])}
                  aria-label={t('ui.session-workspace.preview-close-file')}
                >
                  <Icon icon={X} size={12} />
                </button>
              </div>
            );
          })}
        </div>
        <div className={styles.tabBarActions} data-testid="resource-preview-tabbar-actions">
          {!activeDiff && (
            <>
              <button
                type="button"
                data-testid="resource-preview-find"
                aria-label={t('ui.session-workspace.preview-find')}
                onClick={() => findControlRef.current?.open(false)}
              >
                <Icon icon={Search} size={14} />
              </button>
              <button
                type="button"
                data-testid="resource-preview-refresh"
                aria-label={t('ui.session-workspace.preview-refresh')}
                onClick={refreshFile}
              >
                <Icon icon={RefreshCw} size={14} />
              </button>
            </>
          )}
          {/* 文件浏览时顶部常驻目录开关（铺满时也在，文件树要能随时收起）；文件标签菜单里也有一份 */}
          {onToggleTree && (
            <button
              type="button"
              data-testid="resource-preview-toggle-tree"
              data-active={treeOpen || undefined}
              aria-pressed={!!treeOpen}
              aria-label={t(
                treeOpen
                  ? 'ui.session-workspace.hide-file-tree'
                  : 'ui.session-workspace.show-file-tree',
              )}
              onClick={onToggleTree}
            >
              <Icon icon={treeOpen ? SidebarCollapse : SidebarExpand} size={14} />
            </button>
          )}
        </div>
      </div>
      {menu && menuEntry && (
        <PreviewTabMenu
          target={menu}
          entries={entries}
          copyPath={menuCopyPath}
          onDismiss={dismissMenu}
          onCloseEntries={closeEntries}
        />
      )}
      {activeDiff && (
        <div
          className={styles.diffBody}
          data-preview-diff
          data-tab-motion={fileMotion}
          data-testid="preview-diff"
        >
          <FileReview
            key={active.key}
            draftKey={active.key}
            hideFileTabs
            inactive={inactive}
            className={styles.diffReview}
            files={[activeDiff.file]}
            activeKey={activeDiff.file.key}
            cwd={activeDiff.cwd}
            onActiveKey={noop}
            onClose={() => closeEntries([active.key])}
            onSaved={activeDiff.onSaved}
            onRefresh={activeDiff.onRefresh}
          />
        </div>
      )}
      <header
        className={styles.toolbar}
        data-testid="resource-preview-header"
        hidden={!!activeDiff}
      >
        <PreviewFilePicker
          key={active.key}
          url={result?.url}
          path={result?.path ?? resourceTarget(active.href)?.path ?? active.href}
          scope={context.scope}
          onOpen={(href, origin) => {
            guarded(() => {
              onOpen(href, origin);
              root.current?.focus({ preventScroll: true });
            });
          }}
        />
        <div className={styles.actions} data-testid="preview-floating-actions">
          {edit &&
            (!embedded ||
              result?.kind === 'markdown' ||
              editState.dirty ||
              editState.saving ||
              editState.error) && (
              <span className={styles.saveStatus} role="status" data-testid="preview-save-status">
                {t(
                  editState.error
                    ? 'ui.session-workspace.unsaved'
                    : editState.saving || editState.dirty
                      ? 'ui.session-workspace.preview-saving'
                      : 'ui.voice-mascot.saved',
                )}
              </span>
            )}
          {!embedded && result?.kind === 'text' && edit && (
            <button
              type="button"
              data-testid="resource-preview-edit"
              aria-pressed={!!view.editing}
              aria-label={t(view.editing ? 'ui.foundation.preview' : 'ui.foundation.edit')}
              onClick={() => guarded(() => updateView({ editing: !view.editing }))}
            >
              <Icon icon={Pencil} size={16} />
            </button>
          )}
          {isSource && result?.kind === 'markdown' && (
            <button
              type="button"
              onClick={() => updateView({ source: !view.source })}
              aria-pressed={view.source}
              data-testid="resource-preview-mode"
            >
              <Icon icon={FileCode2} size={16} />
              {t(view.source ? 'ui.foundation.preview' : 'ui.session-workspace.preview-source')}
            </button>
          )}
          {!activeDiff && result?.kind === 'markdown' && !view.source && !view.editing && (
            <button
              type="button"
              data-testid="resource-preview-toggle-outline"
              data-active={outlineOpen || undefined}
              aria-pressed={outlineOpen}
              aria-label={t(
                outlineOpen
                  ? 'ui.session-workspace.preview-hide-outline'
                  : 'ui.session-workspace.preview-show-outline',
              )}
              onClick={() => guarded(() => updateView({ outline: !outlineOpen }))}
            >
              <Icon icon={ListDetails} size={16} />
            </button>
          )}
          {hideTabs && !activeDiff && (
            <>
              <button
                type="button"
                data-testid="resource-preview-find"
                aria-label={t('ui.session-workspace.preview-find')}
                onClick={() => findControlRef.current?.open(false)}
              >
                <Icon icon={Search} size={16} />
              </button>
              <button
                type="button"
                data-testid="resource-preview-refresh"
                aria-label={t('ui.session-workspace.preview-refresh')}
                onClick={refreshFile}
              >
                <Icon icon={RefreshCw} size={16} />
              </button>
            </>
          )}
          {!embedded && (
            <button
              type="button"
              onClick={() => onExpanded(!expanded)}
              aria-label={t(
                expanded
                  ? 'ui.session-workspace.preview-collapse'
                  : 'ui.session-workspace.preview-expand',
              )}
            >
              <Icon icon={expanded ? Minimize2 : Expand} size={16} />
            </button>
          )}
          {hideTabs && onToggleTree && (
            <button
              type="button"
              data-testid="resource-preview-toggle-tree"
              data-active={treeOpen || undefined}
              aria-pressed={!!treeOpen}
              aria-label={t(
                treeOpen
                  ? 'ui.session-workspace.hide-file-tree'
                  : 'ui.session-workspace.show-file-tree',
              )}
              onClick={onToggleTree}
            >
              <Icon icon={treeOpen ? SidebarCollapse : SidebarExpand} size={16} />
            </button>
          )}
          {!embedded && (
            <button
              type="button"
              onClick={() => closeAll.current()}
              aria-label={t('ui.session-workspace.close-esc')}
            >
              <Icon icon={X} size={16} />
            </button>
          )}
        </div>
      </header>
      <div className={styles.previewContent} data-tab-motion={fileMotion} hidden={!!activeDiff}>
        <PreviewFind
          root={root}
          fileKey={active.key}
          inactive={inactive || !!activeDiff}
          mode={
            activeDiff || !result?.ok
              ? 'unavailable'
              : isSource
                ? view.source || result.kind === 'text'
                  ? 'source'
                  : 'document'
                : 'unavailable'
          }
          canReplace={
            !activeDiff &&
            !!result?.ok &&
            !!edit &&
            (isSource
              ? view.source || result.kind === 'text'
                ? result.kind === 'markdown' || !!view.editing
                : result.kind === 'markdown'
              : false)
          }
          text={documentText}
          markdownReplaceRef={markdownReplaceRef}
          controlRef={findControlRef}
        />
        {editState.error && (
          <p className={styles.saveError} role="alert" data-testid="preview-save-error">
            {t(
              editState.error === 'conflict'
                ? 'ui.session-workspace.preview-save-conflict'
                : 'ui.session-workspace.preview-save-error',
            )}
            <button
              type="button"
              onClick={() => {
                void navigator.clipboard?.writeText(documentText);
              }}
            >
              {t('ui.session-workspace.preview-copy-draft')}
            </button>
            {editState.error !== 'conflict' && (
              <button type="button" onClick={() => void edit?.flush()}>
                {t('ui.session-workspace.preview-save-retry')}
              </button>
            )}
            <button
              type="button"
              data-testid="preview-discard-draft"
              onClick={() => {
                if (!edit) return;
                void confirmDialog({
                  title: t('ui.session-workspace.preview-discard-draft-title'),
                  message: t('ui.session-workspace.preview-discard-draft-message'),
                  confirmLabel: t('ui.session-workspace.preview-discard-draft'),
                  danger: true,
                }).then((ok) => {
                  if (ok) edit.discardDraft();
                });
              }}
            >
              {t('ui.session-workspace.preview-discard-draft')}
            </button>
          </p>
        )}
        {originMismatch && (
          <p className={styles.notice} role="status">
            {t(
              conversationConnected
                ? 'ui.session-workspace.preview-chat-origin-selected'
                : 'ui.session-workspace.preview-origin-changed',
            )}
          </p>
        )}
        {result?.truncated && (
          <p className={styles.notice}>{t('ui.session-workspace.preview-truncated')}</p>
        )}
        <PreviewRenderBoundary resetKey={`${active.key}:${view.source}:${syntax}`}>
          {!result ? (
            <p className={styles.notice} role="status">
              {t('ui.session-workspace.preview-loading')}
            </p>
          ) : !result.ok ? (
            <p className={styles.notice} role="alert">
              {t(errorKey[result.code ?? 'read'] ?? errorKey.read!)}
            </p>
          ) : view.source || result.kind === 'text' ? (
            <CodeDocument
              key={active.key}
              text={documentText}
              language={syntax}
              editable={!!edit && (result.kind === 'markdown' || !!view.editing)}
              onChange={edit?.change}
              editHistory={editHistory}
              line={location?.line}
              lineEnd={location?.lineEnd}
              viewportRef={(element) => {
                sourceRef.current = element;
              }}
              onRendered={locateSource}
              onScroll={(top) => updateView({ sourceScroll: top })}
            />
          ) : result.kind === 'markdown' ? (
            <MarkdownDocument
              key={active.key}
              text={documentText}
              editable={!!edit}
              onChange={edit?.change}
              editHistory={editHistory}
              replaceHandleRef={markdownReplaceRef}
              context={context}
              documentDir={result.path ? dirname(result.path) : (active.scope.cwd ?? undefined)}
              documentPath={result.path}
              navigation={pendingNavigation}
              onNavigated={onNavigated}
              outline={outlineOpen}
              // Markdown 页都支持目录：全屏默认展、非全屏默认收，开合看上面的「文档目录」按钮。
              // （不再用 expanded 卡它——否则非全屏时按钮点了也没反应）
              showOutlineControls
              outlineWidth={view.outlineWidth}
              onOutlineWidthChange={(width) => updateView({ outlineWidth: width })}
              onOutlineChange={(v) => updateView({ outline: v })}
              scrollTop={view.scroll}
              anchor={view.anchor}
              onScroll={(top, anchor) => updateView({ scroll: top, anchor })}
            />
          ) : (
            <p className={styles.notice}>{t('ui.session-workspace.preview-error-unsupported')}</p>
          )}
        </PreviewRenderBoundary>
      </div>
      {selectionMenu.menu}
    </aside>
  );
};
