/**
 * 输入栏的「模型 · 思考深度」按钮外壳（agent 标签与 Nomi 对话共用同一份实现）。
 *
 * 交互参考 Codex：一个胶囊显示「模型 · 档位」，点开一个浮层：
 * - 档位页：思考深度（分档滑杆）+「模型：xxx ›」行（+ agent 的官方账号行）；
 * - 模型页：共享的 ModelPicker（inline，跨供应商标签、厂商筛选、搜索）；
 * - 账号页（仅 agent 有）：官方账号。
 *
 * 数据从哪来、改往哪写由使用方的 `ModelEffortSource` 适配器决定
 * （agent 见 ModelControls/cliSource，Nomi 见 NomiModelSwitch）；这里只管触发器、浮层、
 * 页面切换与 testid 前缀。
 */
import {
  BrandIcon,
  Icon,
  ModelPicker,
  setActiveModelCamp,
  t,
  type PickerProvider,
  type SelectOption,
} from '@nomi-ai/ui';
import {
  IconChevronDown as ChevronDown,
  IconChevronLeft as ChevronLeft,
  IconChevronRight as ChevronRight,
} from '@tabler/icons-react';
import React, { useEffect, useMemo, useRef, useState } from 'react';

import { usePrismRim } from '../../hooks/usePrismRim';
import { registerModelMenu } from '../../services/modelMenu';

import { ChipMenu, pickerHeight } from './ChipMenu';
import { ContextWindowSlider } from './ContextWindowSlider';
import { thinkingLevelLabel } from './effortLabel';
import { EffortSlider } from './EffortSlider';
import styles from './index.module.css';
import { ModelChoicePage, ModelChoiceRow, type ModelChoiceSource } from './ModelChoicePage';

/** 档位页的数据与动作 */
export interface EffortPageSource {
  /** 这个模型能不能调档位：false 时显示原因，不画滑杆（除非 lockedAuto 为 true） */
  supported: boolean;
  /** 系统只读自动调度态（如 Orchestrator 模型）：展示不可手动调节的碎晶 Auto 柱 */
  lockedAuto?: boolean;
  levels: readonly string[];
  /** 滑杆当前定位（显式设置过的档位，或模型默认档） */
  value: string | null;
  /** 用户显式设置过档位：显示「恢复默认」 */
  explicit: boolean;
  /** 沿用默认又不知道默认是哪一档时的说明；null 不显示 */
  defaultUnknownNote: string | null;
  onCommit: (level: string | null) => void;
  /** 「恢复默认」：回到沿用模型默认 */
  onRestore: () => void;
}

/** 模型页的数据与动作 */
export interface ModelPageSource {
  providers: PickerProvider[];
  value: string | null;
  extraOptions?: SelectOption[];
  tailOptions?: SelectOption[];
  notice?: React.ReactNode;
  /** 供应商标签行右端（如刷新按钮） */
  headerEnd?: React.ReactNode;
  /** 「‹ 模型」返回行右端（如刷新按钮） */
  backEnd?: React.ReactNode;
  /** 是否画「‹ 模型」返回行（第三方来源按标签浏览时不画） */
  showBack: boolean;
  /** 模型页底部（如长上下文一组） */
  footer?: React.ReactNode;
  focusProvider?: string;
  purpose?: 'chat' | 'coding';
  optionTestId?: (ref: string) => string | undefined;
  /** 选中后去哪：回档位页 / 关掉整个浮层 */
  onPick: (value: string) => 'effort' | 'close';
  /** 模型页要更宽（跨供应商标签） */
  wide: boolean;
}

/** 账号页（仅 agent 有） */
export interface AccountPageSource extends ModelChoiceSource {
  /** '' = 跟随默认账号 */
  onChange: (id: string | null) => void;
}

export interface RuntimePageSource extends ModelChoiceSource {
  onChange: (id: string) => 'effort' | 'close' | 'stay' | Promise<'effort' | 'close' | 'stay'>;
}

/** 档位页里的上下文大小滑杆控制 */
export interface LongContextControl {
  standard: number;
  full: number;
  defaultTokens?: number;
  currentTokens?: number;
  tokens?: number | null;
  overridden?: boolean;
  on: boolean;
  hasLongTier?: boolean;
  note?: string;
  hint?: string;
  disabled?: boolean;
  onChange: (tokens: number | null) => void;
}

export interface SimpleModelChoiceSource extends ModelChoiceSource {
  onChange: (value: string) => 'effort' | 'close';
}

export interface ModelEffortSource {
  /** 触发器上的名字（含档位，或只有模型名） */
  label: string;
  muted?: boolean;
  /** 品牌图标 id；没有时用通用芯片图标 */
  brand?: string;
  /** 胶囊最左侧展示的底座图标，与右侧 brand 模型品牌图标并存并以细竖线分隔 */
  runtimeIcon?: React.ReactNode;
  ariaLabel: string;
  /** 浮层标题 */
  menuLabel: string;
  note?: string | null;
  longBadge?: boolean;
  longContext?: LongContextControl | null;
  /** 点触发器打开时停在哪一页 */
  initialView: 'effort' | 'model' | 'runtime';
  /** `/model` 命令打开时停在哪一页 */
  menuCommandView: 'effort' | 'model' | 'runtime';
  /** `/model` 命令登记的 key；空串 = 不登记 */
  menuKey: string;
  /** 浮层顶部额外控制区（如 agent 的三态来源与快捷切档药丸） */
  topBar?: React.ReactNode;
  runtime?: RuntimePageSource | null;
  /** 档位页顶部的来源分段条（仅在档位页内展示） */
  sourceBar?: React.ReactNode;
  /** 是否在档位页展示「模型 ›」行（默认 true） */
  showModelRow?: boolean;
  /** 轻量级单列表模型页（供托管 CLI 底座使用，不套多供应商 ModelPicker） */
  simpleModelChoice?: SimpleModelChoiceSource | null;
  effort: EffortPageSource;
  model: ModelPageSource;
  account?: AccountPageSource | null;
  /** 「模型：xxx ›」行模型名左侧展示的图标（如托管 CLI 底座图标） */
  modelIcon?: React.ReactNode;
  /** 「模型：xxx ›」行显示的名字 */
  modelLabel: string;
  modelRowAria: string;
}

export interface ModelEffortChipProps {
  /** testid 前缀：'model' → model-chip / model-menu / model-picker；'nomi-model' → nomi-model-* */
  prefix: string;
  /** 档位页的 testid 前缀：'effort' → effort-view / effort-default；'nomi-effort' → nomi-effort-* */
  effortPrefix: string;
  /** 外层容器的 testid（如 nomi-model-switch） */
  wrapTestId?: string;
  source: ModelEffortSource;
  /** 浮层开 / 关（使用方据此读账号列表、清掉本地状态） */
  onOpenChange?: (open: boolean) => void;
  /** 不可用时只画一个不可点的胶囊 */
  disabled?: { label: string; ariaLabel: string } | null;
}

/** 模型 · 思考深度按钮（一个按钮 + 一个浮层，参考 Codex） */
export const ModelEffortChip: React.FC<ModelEffortChipProps> = ({
  prefix,
  effortPrefix,
  wrapTestId,
  source,
  onOpenChange,
  disabled = null,
}) => {
  const [open, setOpen] = useState(false);
  const [view, setView] = useState<'effort' | 'model' | 'account' | 'runtime'>(source.initialView);
  const [query, setQuery] = useState('');
  /** 拖动滑杆时的预览档位（松手提交后清空，回到适配器给的值） */
  const [preview, setPreview] = useState<string | null>(null);
  const [pickerMax, setPickerMax] = useState(420);
  const btnRef = useRef<HTMLButtonElement>(null);
  const menuRef = useRef<HTMLDivElement>(null);
  /** 选中了一项（inline 时点当前值也通知）：与 Esc 区分开 */
  const picked = useRef(false);
  const effortBoxRim = usePrismRim<HTMLDivElement>();

  // 根据当前激活模型 / 品牌推导阵营，用于「跟随模型」光学强调色实时联动
  const campHint = `${source.brand ?? ''} ${source.modelLabel} ${source.label}`.toLowerCase();
  const activeCamp = useMemo(() => {
    if (/claude|minimax|sonnet|opus|haiku/.test(campHint)) return 'claude';
    if (/gemini|antigravity/.test(campHint)) return 'gemini';
    if (/grok|xai/.test(campHint)) return 'grok';
    if (/kimi|moonshot|deepseek/.test(campHint)) return 'kimi';
    if (/gpt|openai|codex|\bo[134]\b/.test(campHint)) return 'openai';
    return null;
  }, [campHint]);
  useEffect(() => {
    if (!disabled) setActiveModelCamp(activeCamp);
  }, [disabled, activeCamp]);

  // 适配器每帧都是新对象：`/model` 的回调里用它拿最新的数据与度量参数
  const sourceRef = useRef(source);
  const onOpenChangeRef = useRef(onOpenChange);
  useEffect(() => {
    sourceRef.current = source;
    onOpenChangeRef.current = onOpenChange;
  });

  const setOpenWithNotify = (next: boolean) => {
    setOpen(next);
    onOpenChange?.(next);
  };

  // `/model` 打开同一个浮层：直接到模型列表，搜索框里填上参数（不可用时（如供应商被锁定）不登记）
  const menuKey = disabled ? '' : source.menuKey;
  useEffect(() => {
    const key = sourceRef.current.menuKey;
    if (!menuKey || !key) return;
    return registerModelMenu(key, (q) => {
      const s = sourceRef.current;
      setPickerMax(pickerHeight(btnRef.current, s.model.showBack, !!s.model.footer));
      setView(s.menuCommandView);
      setQuery(q);
      setPreview(null);
      setOpen(true);
      onOpenChangeRef.current?.(true);
    });
  }, [menuKey]);

  if (disabled) {
    return (
      <div className={styles.wrap} data-testid={wrapTestId}>
        <button
          type="button"
          className={`${styles.chip} ${styles.chipMuted}`}
          disabled
          aria-label={disabled.ariaLabel}
          data-testid={`${prefix}-chip`}
        >
          <span className={styles.label}>{disabled.label}</span>
        </button>
      </div>
    );
  }

  const measure = () =>
    setPickerMax(pickerHeight(btnRef.current, source.model.showBack, !!source.model.footer));

  const toggle = () => {
    if (!open) measure();
    setView(source.initialView);
    setQuery('');
    setPreview(null);
    setOpenWithNotify(!open);
  };

  const close = () => {
    setPreview(null);
    setOpenWithNotify(false);
  };

  const toEffort = () => {
    setQuery('');
    setView('effort');
  };

  const onPick = (value: string) => {
    picked.current = true;
    const next = source.model.onPick(value);
    setQuery('');
    setPreview(null);
    if (next === 'close') close();
    else setView('effort');
  };

  const onPickerOpenChange = (next: boolean) => {
    if (next) return;
    if (picked.current) {
      picked.current = false;
      return;
    }
    // 没有点选项（Esc）：关掉整个浮层，焦点回到按钮
    setOpenWithNotify(false);
    btnRef.current?.focus();
  };

  const onAccountPick = (id: string | null) => {
    picked.current = true;
    source.account?.onChange(id);
    setView('effort');
  };

  const onRuntimePick = async (id: string) => {
    if (!source.runtime) return;
    picked.current = true;
    const next = await source.runtime.onChange(id);
    setQuery('');
    setPreview(null);
    if (next === 'close') close();
    else if (next === 'effort') setView('effort');
  };

  const { effort, model, account, longContext, runtime } = source;
  const showModelRow = source.showModelRow !== false;
  const shown = preview ?? effort.value;

  return (
    <div className={styles.wrap} data-testid={wrapTestId}>
      <button
        ref={btnRef}
        type="button"
        className={`${styles.chip} ${source.muted ? styles.chipMuted : ''}`}
        aria-haspopup="dialog"
        aria-expanded={open}
        aria-label={source.ariaLabel}
        data-testid={`${prefix}-chip`}
        onClick={toggle}
      >
        {source.runtimeIcon}
        {source.runtimeIcon && source.brand && (
          <span className={styles.chipSep} aria-hidden="true" data-testid={`${prefix}-chip-sep`} />
        )}
        {source.brand && <BrandIcon brand={source.brand} name={source.label} size={16} inline />}
        <span className={styles.label}>{source.label}</span>
        {source.longBadge && (
          <span className={styles.longBadge} data-testid={`${prefix}-chip-long`}>
            {t('ui.models.long-context-short')}
          </span>
        )}
        <Icon icon={ChevronDown} size={12} />
      </button>
      {source.note && (
        <span className={styles.note} role="status" data-testid={`${prefix}-chip-note`}>
          {source.note}
        </span>
      )}
      {open && (
        <ChipMenu
          btnRef={btnRef}
          menuRef={menuRef}
          onClose={() => setOpenWithNotify(false)}
          label={source.menuLabel}
          testId={`${prefix}-menu`}
          width={view === 'model' && model.wide ? 388 : 324}
        >
          {source.topBar}
          {view === 'effort' ? (
            <div className={styles.effortView} data-testid={`${effortPrefix}-view`}>
              {source.sourceBar}
              {(effort.supported || effort.lockedAuto) && (
                <div
                  ref={effortBoxRim.ref}
                  className={styles.opticalBox}
                  onPointerMove={effortBoxRim.onPointerMove}
                  onPointerLeave={effortBoxRim.onPointerLeave}
                >
                  <div className={styles.effortHead}>
                    <span className={styles.effortHeadLabel}>
                      {t('ui.chat-settings.reasoning-effort')}
                    </span>
                    <span className={styles.opticalHeadRight}>
                      {effort.lockedAuto ? (
                        <span className={styles.opticalStateAuto}>Auto</span>
                      ) : shown ? (
                        <>
                          <span className={styles.opticalStateActive}>
                            {thinkingLevelLabel(shown)}
                          </span>
                          {effort.explicit && (
                            <button
                              type="button"
                              className={styles.link}
                              data-testid={`${effortPrefix}-default`}
                              onClick={effort.onRestore}
                            >
                              {t('ui.providers-schedule.restore-defaults')}
                            </button>
                          )}
                        </>
                      ) : (
                        <>
                          {effort.defaultUnknownNote ? (
                            <span
                              className={styles.effortNote}
                              data-testid={`${effortPrefix}-default-unknown`}
                            >
                              {effort.defaultUnknownNote}
                            </span>
                          ) : null}
                          <span className={styles.opticalStateAuto}>Auto</span>
                        </>
                      )}
                    </span>
                  </div>
                  <EffortSlider
                    levels={effort.levels}
                    value={shown}
                    lockedAuto={effort.lockedAuto}
                    onPreview={setPreview}
                    onCommit={effort.onCommit}
                  />
                </div>
              )}
              {longContext && (
                <div data-testid={`${prefix}-long-context`}>
                  <ContextWindowSlider
                    mode="session"
                    standard={longContext.standard}
                    max={longContext.full}
                    defaultTokens={
                      longContext.defaultTokens ??
                      (longContext.on ? longContext.full : longContext.standard)
                    }
                    currentTokens={longContext.currentTokens}
                    value={longContext.tokens ?? null}
                    overridden={longContext.overridden}
                    hasLongTier={longContext.hasLongTier}
                    priceNote={longContext.note}
                    disabled={longContext.disabled}
                    testIdPrefix={`${prefix}-long-context`}
                    onChange={longContext.onChange}
                  />
                </div>
              )}
              {showModelRow && (
                <button
                  type="button"
                  className={styles.modelRow}
                  data-testid={`${prefix}-open`}
                  aria-label={source.modelRowAria}
                  onClick={() => setView('model')}
                >
                  <span className={styles.modelRowLabel}>{t('ui.foundation.model')}</span>
                  <span className={styles.modelRowValue}>
                    {source.modelIcon}
                    <span className={styles.modelLinkText}>{source.modelLabel}</span>
                  </span>
                  <Icon icon={ChevronRight} size={14} />
                </button>
              )}
              {account && (
                <ModelChoiceRow
                  source={account}
                  testId="account-open"
                  onClick={() => setView('account')}
                />
              )}
              {runtime && (
                <ModelChoiceRow
                  source={runtime}
                  testId={`${prefix}-runtime-open`}
                  onClick={() => setView('runtime')}
                />
              )}
            </div>
          ) : view === 'runtime' && runtime ? (
            <ModelChoicePage
              source={runtime}
              prefix={`${prefix}-runtime`}
              onBack={toEffort}
              onChange={(id) => void onRuntimePick(id)}
              onOpenChange={onPickerOpenChange}
            />
          ) : view === 'account' && account ? (
            <ModelChoicePage
              source={account}
              prefix="account"
              onBack={toEffort}
              onChange={(id) => onAccountPick(id || null)}
              onOpenChange={onPickerOpenChange}
            />
          ) : source.simpleModelChoice ? (
            <ModelChoicePage
              source={source.simpleModelChoice}
              prefix={prefix}
              onBack={toEffort}
              onChange={(val) => {
                picked.current = true;
                const next = source.simpleModelChoice!.onChange(val);
                if (next === 'close') close();
                else setView('effort');
              }}
              onOpenChange={onPickerOpenChange}
            />
          ) : (
            <>
              {model.showBack && (
                <div className={styles.modelHead}>
                  <button
                    type="button"
                    className={styles.back}
                    data-testid={`${prefix}-back`}
                    onClick={toEffort}
                  >
                    <Icon icon={ChevronLeft} size={14} />
                    {t('ui.foundation.model')}
                  </button>
                  {model.backEnd}
                </div>
              )}
              <ModelPicker
                inline
                browse
                purpose={model.purpose ?? 'chat'}
                size="sm"
                inlineMaxHeight={pickerMax}
                defaultQuery={query}
                providers={model.providers}
                value={model.value}
                extraOptions={model.extraOptions}
                tailOptions={model.tailOptions}
                notice={model.notice}
                headerEnd={model.headerEnd}
                optionTestId={model.optionTestId}
                focusProvider={model.focusProvider}
                onChange={onPick}
                onOpenChange={onPickerOpenChange}
                aria-label={t('ui.foundation.model')}
                data-testid={`${prefix}-picker`}
              />
              {model.footer}
            </>
          )}
        </ChipMenu>
      )}
    </div>
  );
};
