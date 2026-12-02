/**
 * 输入栏的权限模式按钮（docs/development/coding-agents.md）：
 * - 点开下拉选档位；只列当前 agent 支持的档位（不支持的不显示，选了也没意义）；
 * - 输入框里 Shift+Tab 在支持的档位间循环，跳过「完全放开」；
 * - 「完全放开」只能从下拉进入（在下拉里选中即确认，带上当前标签的后端 / 目录供主进程核对）；
 *   之后按钮标红，输入框上方显示提示条（BypassTip），可关掉提示或一键退出；
 * - 下拉底部可以把当前档设为新标签的默认档（「完全放开」不能设为默认）。
 */
import { Icon, t, usePresence } from '@nomi-ai/ui';
import {
  IconCheck as Check,
  IconChevronDown as ChevronDown,
  IconClipboardList as ClipboardList,
  IconFilePencil as FilePen,
  IconHandStop as Hand,
  IconShieldExclamation as ShieldAlert,
  IconX as X,
  type TablerIcon as IconGlyph,
} from '@tabler/icons-react';
import React, { useEffect, useLayoutEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';

import { usePrismRim } from '../../hooks/usePrismRim';
import {
  harnessClient,
  type HarnessBackend,
  type HarnessTabMeta,
} from '../../services/harnessClient';
import { ENDPOINT_NAME } from '../../utils/endpointBadge';
import {
  CYCLE_PERMISSION_EVENT,
  PERMISSION_MODES,
  modeHint,
  modeLabel,
  nextMode,
  supportedModes,
  type CyclePermissionDetail,
  type PermissionMode,
} from '../../utils/permissionModes';
import { FEATURE_ICONS } from '../AppIcons';

import styles from './index.module.css';

const ICON: Record<PermissionMode, IconGlyph> = {
  plan: ClipboardList,
  manual: Hand,
  acceptEdits: FilePen,
  auto: FEATURE_ICONS.autoMode,
  bypass: ShieldAlert,
};

function nativePermissionModes(
  values: readonly string[] | undefined,
  backend: HarnessBackend,
): PermissionMode[] | null {
  if (!values?.length) return null;
  const out: PermissionMode[] = [];
  for (const raw of values) {
    const v = raw
      .trim()
      .toLowerCase()
      .replace(/[_\s]+/g, '-');
    const mode =
      v === 'plan' || v === 'read-only' || v === 'readonly'
        ? 'plan'
        : v === 'manual' ||
            v === 'default' ||
            v === 'ask' ||
            v === 'request-review' ||
            v === 'strict' ||
            v === 'untrusted'
          ? 'manual'
          : v === 'on-request'
            ? // eslint-disable-next-line nomi/no-cli-literal -- Codex 的 on-request 是自动审批，其它 CLI 的同名值是逐项确认
              backend === 'codex'
              ? 'auto'
              : 'manual'
            : v === 'acceptedits' ||
                v === 'accept-edits' ||
                v === 'autoedit' ||
                v === 'auto-edit' ||
                v === 'workspace-write' ||
                v === 'workspacewrite'
              ? 'acceptEdits'
              : v === 'auto' ||
                  v === 'dontask' ||
                  v === 'dont-ask' ||
                  v === 'on-request-auto' ||
                  v === 'proceed-in-sandbox'
                ? 'auto'
                : v === 'bypass' ||
                    v === 'bypasspermissions' ||
                    v === 'bypass-permissions' ||
                    v === 'yolo' ||
                    v === 'danger-full-access' ||
                    v === 'dangerfullaccess' ||
                    v === 'always-proceed' ||
                    v === 'turbo'
                  ? 'bypass'
                  : null;
    if (mode && !out.includes(mode)) out.push(mode);
  }
  return out.length ? out : null;
}

/** 「完全放开」的目标：选中时的标签身份 */
interface BypassTarget {
  tabId: string;
  backend: HarnessBackend;
  cwd: string;
  title: string;
}

/** 按钮用到的标签字段（Nomi 主标签不在标签列表里，由 harness 状态拼出这几项） */
export type PermissionTab = Pick<
  HarnessTabMeta,
  'id' | 'backend' | 'cwd' | 'title' | 'permissionMode'
> &
  Partial<Pick<HarnessTabMeta, 'source'>>;

export interface ManagedPermissionOverride {
  backend: string;
  mode: string;
  modes: readonly string[];
  disabled?: boolean;
  onChange: (mode: string) => void;
}

function toUiPermissionMode(raw: string | undefined): PermissionMode {
  switch (raw) {
    case 'deny':
    case 'plan':
      return 'plan';
    case 'ask':
    case 'manual':
      return 'manual';
    case 'acceptEdits':
      return 'acceptEdits';
    case 'auto':
      return 'auto';
    case 'bypass':
      return 'bypass';
    default:
      return 'manual';
  }
}

function toManagedPermissionMode(mode: PermissionMode): string {
  switch (mode) {
    case 'plan':
      return 'deny';
    case 'manual':
      return 'ask';
    case 'acceptEdits':
      return 'acceptEdits';
    case 'auto':
      return 'auto';
    case 'bypass':
      return 'bypass';
  }
}

function mapManagedSupportedModes(modes: readonly string[]): PermissionMode[] {
  const out: PermissionMode[] = [];
  for (const raw of modes) {
    const mapped = toUiPermissionMode(raw);
    if (!out.includes(mapped)) out.push(mapped);
  }
  return out.length ? out : ['manual'];
}

export const PermissionModeChip: React.FC<{
  tab: PermissionTab;
  defaultMode?: PermissionMode;
  managedOverride?: ManagedPermissionOverride;
}> = ({ tab, defaultMode, managedOverride }) => {
  const [open, setOpen] = useState(false);
  // 收起时先放完淡出动画再卸载
  const menuP = usePresence(open);
  /** 提示只显示在产生它的标签上（异步结果回来时用户可能已切到别的标签） */
  const [note, setNote] = useState<{ tabId: string; text: string } | null>(null);
  const [cliModesState, setCliModesState] = useState<{
    key: string;
    modes: PermissionMode[] | null;
  } | null>(null);
  const ref = useRef<HTMLDivElement>(null);
  const btnRef = useRef<HTMLButtonElement>(null);
  const menuRef = useRef<HTMLDivElement>(null);
  const { onPointerMove: onRimMove, onPointerLeave: onRimLeave } = usePrismRim<HTMLDivElement>();
  const [pos, setPos] = useState<React.CSSProperties>({});

  // 菜单挂到 body、fixed 定位、向上弹出：输入栏左侧容器是 overflow: hidden，挂在里面会被裁掉
  useLayoutEffect(() => {
    if (!open || !btnRef.current) return;
    const r = btnRef.current.getBoundingClientRect();
    const left = Math.max(8, Math.min(r.left, window.innerWidth - 328));
    setPos({ left, bottom: window.innerHeight - r.top + 6 });
  }, [open]);
  const backend = tab.backend;
  const managedMode = managedOverride ? toUiPermissionMode(managedOverride.mode) : undefined;
  const mode: PermissionMode = managedMode ?? tab.permissionMode ?? 'acceptEdits';
  const managedDisabled = Boolean(managedOverride?.disabled);
  const catalogKey = !managedOverride && backend !== 'nomi' ? `${backend}|${tab.source ?? ''}` : '';
  useEffect(() => {
    if (!catalogKey) return;
    let alive = true;
    const opts =
      tab.source === 'local' || tab.source === 'thirdParty' ? { source: tab.source } : {};
    void harnessClient
      .modelCatalog(backend as HarnessBackend, opts)
      .then((catalog) => {
        if (alive)
          setCliModesState({
            key: catalogKey,
            modes: nativePermissionModes(catalog?.permissionModes, backend),
          });
      })
      .catch(() => {
        if (alive) setCliModesState({ key: catalogKey, modes: null });
      });
    return () => {
      alive = false;
    };
  }, [backend, catalogKey, tab.source]);
  const cliModes = catalogKey && cliModesState?.key === catalogKey ? cliModesState.modes : null;
  const supported = managedOverride
    ? mapManagedSupportedModes(managedOverride.modes)
    : (cliModes ?? supportedModes(backend));
  const hintBackend: HarnessBackend = managedOverride
    ? !managedOverride.backend || managedOverride.backend === 'api'
      ? 'nomi'
      : (managedOverride.backend as HarnessBackend)
    : backend;
  const name = backend === 'nomi' ? '' : ENDPOINT_NAME[backend];

  /** target：「完全放开」确认时冻结的标签；主进程再核对一次后端 / 目录，变了就拒绝 */
  const apply = async (next: PermissionMode, target?: BypassTarget) => {
    if (managedOverride) {
      if (managedOverride.disabled) return;
      managedOverride.onChange(toManagedPermissionMode(next));
      return;
    }
    const tabId = target?.tabId ?? tab.id;
    setNote(null);
    try {
      const r = await harnessClient.setTabPermissionMode(
        tabId,
        next,
        target
          ? { confirmed: true, expect: { backend: target.backend, cwd: target.cwd } }
          : { confirmed: false },
      );
      if (r.degraded && r.permissionMode)
        setNote({
          tabId,
          text: t(
            'ui.chat-settings.doesn-t-support-using',
            name,
            modeLabel(next, hintBackend),
            modeLabel(r.permissionMode, hintBackend),
          ),
        });
    } catch (e) {
      setNote({ tabId, text: e instanceof Error ? e.message : String(e) });
    }
  };

  const pick = (m: PermissionMode) => {
    setOpen(false);
    btnRef.current?.focus();
    if (m === mode || managedDisabled) return;
    if (managedOverride) {
      void apply(m);
      return;
    }
    // 在下拉里点「完全放开」就是确认；绑定此刻的标签，主进程再核对后端 / 目录
    if (m === 'bypass')
      void apply('bypass', { tabId: tab.id, backend: tab.backend, cwd: tab.cwd, title: tab.title });
    else void apply(m);
  };

  // 输入框 Shift+Tab：循环切换（不经过「完全放开」）。
  // 监听只在挂载时注册一次、在 commit 阶段（layout effect）就绪，处理函数从 ref 读最新档位：
  // 若跟着档位 / 标签重注册，标签状态刷新的那次渲染与被动 effect 之间会有没有监听的窗口，
  // 此时按下的 Shift+Tab 无人处理（慢机器上稳定复现）。
  const cycleRef = useRef<() => boolean>(() => false);
  useLayoutEffect(() => {
    cycleRef.current = () => {
      if (managedOverride) {
        if (managedDisabled) return false;
        const ring = supported.filter((m) => m !== 'bypass');
        if (ring.length <= 1) return false;
        const i = ring.indexOf(mode === 'bypass' ? ring[0]! : mode);
        const next = ring[(i + 1) % ring.length];
        if (!next || next === mode) return false;
        void apply(next);
        return true;
      }
      const next = nextMode(backend, mode === 'bypass' ? 'acceptEdits' : mode);
      if (!next) return false;
      void apply(next);
      return true;
    };
  });
  useLayoutEffect(() => {
    const onCycle = (e: Event) => {
      const detail = (e as CustomEvent<CyclePermissionDetail>).detail;
      if (cycleRef.current()) detail.handled = true;
    };
    window.addEventListener(CYCLE_PERMISSION_EVENT, onCycle);
    return () => window.removeEventListener(CYCLE_PERMISSION_EVENT, onCycle);
  }, []);

  useEffect(() => {
    if (!open) return;
    const close = (e: Event) => {
      if (e instanceof KeyboardEvent) {
        if (e.key !== 'Escape') return;
        setOpen(false);
        btnRef.current?.focus();
        return;
      }
      const target = e.target as Node;
      if (ref.current?.contains(target) || menuRef.current?.contains(target)) return;
      setOpen(false);
    };
    window.addEventListener('mousedown', close);
    window.addEventListener('keydown', close);
    return () => {
      window.removeEventListener('mousedown', close);
      window.removeEventListener('keydown', close);
    };
  }, [open]);

  useEffect(() => {
    if (!note) return;
    const id = setTimeout(() => setNote(null), 5000);
    return () => clearTimeout(id);
  }, [note]);

  const danger = mode === 'bypass';
  const noteText = note && note.tabId === tab.id ? note.text : null;

  return (
    <div className={styles.wrap} ref={ref}>
      <button
        ref={btnRef}
        type="button"
        className={`${styles.chip} ${danger ? styles.danger : ''}`}
        disabled={managedDisabled}
        aria-haspopup="menu"
        aria-expanded={open}
        aria-label={t('ui.chat-settings.permission-mode', modeLabel(mode, hintBackend))}
        data-testid="permission-mode-chip"
        data-mode={mode}
        onClick={() => setOpen((o) => !o)}
      >
        <Icon icon={ICON[mode]} />
        <span className={styles.label}>{modeLabel(mode, hintBackend)}</span>
        <Icon icon={ChevronDown} size={12} />
      </button>
      {noteText && (
        <span className={styles.note} role="status" data-testid="permission-mode-note">
          {noteText}
        </span>
      )}
      {menuP.value &&
        createPortal(
          <div
            ref={menuRef}
            className={`${styles.menu} cd-motion-pop`}
            data-closing={menuP.closing || undefined}
            style={pos}
            role="menu"
            aria-label={t('ui.chat-settings.permission-mode-label')}
            data-testid="permission-mode-menu"
            onPointerMove={onRimMove}
            onPointerLeave={onRimLeave}
          >
            {PERMISSION_MODES.filter((m) => supported.includes(m)).map((m, idx) => (
              <React.Fragment key={m}>
                {m === 'bypass' && idx > 0 && (
                  <div className={styles.divider} role="separator" aria-hidden="true" />
                )}
                <button
                  type="button"
                  role="menuitemradio"
                  aria-checked={mode === m}
                  className={`${styles.item} ${m === 'bypass' ? styles.itemDanger : ''}`}
                  data-testid={`permission-mode-${m}`}
                  onClick={() => pick(m)}
                >
                  <span className={styles.itemIcon}>
                    <Icon icon={ICON[m]} size={15} />
                  </span>
                  <span className={styles.itemText}>
                    <span className={styles.itemLabel}>{modeLabel(m, hintBackend)}</span>
                    <span className={styles.itemHint}>{modeHint(m, hintBackend)}</span>
                  </span>
                  {mode === m && (
                    <span className={styles.itemCheck}>
                      <Icon icon={Check} size={14} />
                    </span>
                  )}
                </button>
              </React.Fragment>
            ))}
            <div className={styles.foot}>
              <span className={styles.footHint}>
                <kbd className={styles.kbd}>Shift+Tab</kbd>
                <span>{t('ui.chat-settings.to-switch-in-the-input-box')}</span>
              </span>
              {/* 「新标签默认」只对 agent 标签有意义：Nomi 只有一个主对话 */}
              {!managedOverride &&
                backend !== 'nomi' &&
                mode !== 'bypass' &&
                mode !== defaultMode && (
                  <button
                    type="button"
                    className={styles.link}
                    data-testid="permission-mode-make-default"
                    onClick={() => {
                      setOpen(false);
                      const tabId = tab.id;
                      void harnessClient
                        .setPermissionDefaults({ defaultPermissionMode: mode })
                        .then(() =>
                          setNote({
                            tabId,
                            text: t(
                              'ui.chat-settings.new-tabs-now-default-to',
                              modeLabel(mode, hintBackend),
                            ),
                          }),
                        )
                        .catch(() => undefined);
                    }}
                  >
                    {t('ui.chat-settings.make-default-for-new-tabs')}
                  </button>
                )}
            </div>
          </div>,
          document.body,
        )}
    </div>
  );
};

/**
 * 「完全放开」期间输入框上方的提示条：说明风险，可以只关掉提示，或直接退回 exitMode。
 * 关掉的提示只对这个标签的这一次「完全放开」有效：退出后再进入会重新显示。
 */
export const BypassTip: React.FC<{ tab: HarnessTabMeta; exitMode: PermissionMode }> = ({
  tab,
  exitMode,
}) => {
  /** 关掉提示的标签：离开完全放开后移除，再次进入时重新显示 */
  const [dismissed, setDismissed] = useState<ReadonlySet<string>>(() => new Set());
  const [err, setErr] = useState<string | null>(null);
  const bypass = tab.permissionMode === 'bypass';
  if (!bypass && dismissed.has(tab.id))
    setDismissed((d) => new Set([...d].filter((x) => x !== tab.id)));
  if (!bypass && err) setErr(null);
  if (!bypass || dismissed.has(tab.id)) return null;
  const name = tab.backend === 'nomi' ? '' : ENDPOINT_NAME[tab.backend];
  return (
    <div className={styles.tip} role="status" data-testid="permission-bypass-tip">
      <Icon icon={ShieldAlert} size={14} />
      <span className={styles.tipText}>
        {err ?? t('ui.chat-settings.full-access-won-t-ask-and-can-change', name)}
      </span>
      <button
        type="button"
        className={styles.tipAction}
        data-testid="permission-bypass-exit"
        onClick={() => {
          setErr(null);
          void harnessClient
            .setTabPermissionMode(tab.id, exitMode, { confirmed: false })
            .catch((e: unknown) => setErr(e instanceof Error ? e.message : String(e)));
        }}
      >
        {t('ui.chat-settings.exit-full-access')}
      </button>
      <button
        type="button"
        className={styles.tipClose}
        aria-label={t('ui.mascot-theme.dismiss')}
        data-testid="permission-bypass-tip-close"
        onClick={() => setDismissed((d) => new Set(d).add(tab.id))}
      >
        <Icon icon={X} size={12} />
      </button>
    </div>
  );
};
