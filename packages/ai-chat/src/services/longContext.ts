/**
 * 第三方模型的上下文窗口与长上下文阶梯计价（docs/development/gateway.md）：
 * 支持将「标准 ↔ 长上下文」升级为分档吸附滑杆（64K · 128K · 标准 · 512K · 1M · 2M），
 * 超出模型物理最大窗口的档位自动置灰，超过标准档进入加价区间。
 */
import { formatContext, t } from '@nomi-ai/ui';

import { tabSourceOf, thirdPartyRefOf } from './cliSource';
import type { GatewayState } from './gatewayClient';
import type { HarnessTabMeta } from './harnessClient';
import { gatewayStateSnapshot, nomiMainRef, splitRef } from './nomiModel';

export const MIN_CONTEXT_SLIDER_TOKENS = 65_536;

export interface LongContextInfo {
  /** 标签当前的第三方模型（供应商/模型） */
  ref: string;
  /** 标准窗口 / 最大输入（token） */
  standard: number;
  full: number;
  /** 这个标签 / 会话现在是否开着长上下文（> 标准档） */
  on: boolean;
  /** 模型的默认（「模型」页设置是否默认开长上下文） */
  modelDefault: boolean;
  /** 模型是否支持标准窗口之外的加价长上下文分档 */
  hasLongTier: boolean;
  /** 滑杆默认应落到的 token 上限 */
  defaultTokens: number;
  /** 当前实际生效的上下文上限（token） */
  tokens: number;
  /** 用户通过滑杆显式选择的 token（未显式设置或设为默认时为 undefined） */
  explicitTokens?: number;
  /** 超过标准窗口后的单价说明；价格表里没有分档时为 undefined */
  priceNote?: string;
}

/** 美元单价按价格表原样显示（表里本就是精确值，如 4、0.2） */
const usd = (n: number) => `$${n}`;

const clampSliderTokens = (n: number, max: number) =>
  Math.max(Math.min(MIN_CONTEXT_SLIDER_TOKENS, max), Math.min(max, Math.round(n)));

/** 读取会话 / 标签对当前模型的显式长上下文选择；未对当前模型设置时为 undefined */
export function longContextChoiceFor(
  stored: { model: string; on: boolean; tokens?: number } | null | undefined,
  ref: string | null | undefined,
): boolean | undefined {
  return ref && stored?.model === ref ? stored.on : undefined;
}

/** 读取会话 / 标签对当前模型的显式精确窗口 token 数；缺省或非法时为 undefined */
export function longContextTokensFor(
  stored: { model: string; on: boolean; tokens?: number } | null | undefined,
  ref: string | null | undefined,
): number | undefined {
  if (!ref || stored?.model !== ref) return undefined;
  return typeof stored.tokens === 'number' && Number.isFinite(stored.tokens) && stored.tokens > 0
    ? Math.round(stored.tokens)
    : undefined;
}

/** 根据「供应商/模型」引用、可选会话覆盖与网关状态计算上下文滑杆信息 */
export function longContextForRef(
  ref: string | null | undefined,
  choice: boolean | undefined,
  gateway: GatewayState | null,
  explicitTokens?: number,
): LongContextInfo | null {
  if (!gateway || !ref) return null;
  const r = splitRef(ref);
  if (!r) return null;
  const m = gateway.providers
    .find((p) => p.id === r.provider)
    ?.models.find((x) => x.id === r.model);
  const lc = m?.effective?.longContext;
  if (lc) {
    const p = lc.price;
    const defaultTokens = lc.on ? lc.full : lc.standard;
    const clampedExplicit =
      explicitTokens && explicitTokens > 0 ? clampSliderTokens(explicitTokens, lc.full) : undefined;
    const resolvedTokens =
      clampedExplicit ?? (choice !== undefined ? (choice ? lc.full : lc.standard) : defaultTokens);
    return {
      ref,
      standard: lc.standard,
      full: lc.full,
      on: resolvedTokens > lc.standard,
      modelDefault: lc.on,
      hasLongTier: true,
      defaultTokens,
      tokens: resolvedTokens,
      ...(clampedExplicit !== undefined ? { explicitTokens: clampedExplicit } : {}),
      ...(p
        ? {
            priceNote: t(
              'ui.models.long-context-price',
              formatContext(p.size),
              usd(p.tierInput),
              usd(p.input),
            ),
          }
        : {}),
    };
  }
  const ctx = m?.effective?.ctx;
  if (!ctx || !Number.isFinite(ctx) || ctx <= MIN_CONTEXT_SLIDER_TOKENS) return null;
  const clampedExplicit =
    explicitTokens && explicitTokens > 0 ? clampSliderTokens(explicitTokens, ctx) : undefined;
  const resolvedTokens = clampedExplicit ?? ctx;
  return {
    ref,
    standard: ctx,
    full: ctx,
    on: false,
    modelDefault: false,
    hasLongTier: false,
    defaultTokens: ctx,
    tokens: resolvedTokens,
    ...(clampedExplicit !== undefined ? { explicitTokens: clampedExplicit } : {}),
  };
}

/** 标签当前模型的上下文窗口控制信息；不是第三方标签、或模型没有可调上下文窗口时为 null */
export function longContextFor(
  tab: HarnessTabMeta,
  gateway: GatewayState | null,
): LongContextInfo | null {
  if (tabSourceOf(tab) !== 'thirdParty' || !gateway) return null;
  const ref = thirdPartyRefOf(tab, tab.backend, gateway);
  return longContextForRef(
    ref,
    longContextChoiceFor(tab.longContext, ref),
    gateway,
    longContextTokensFor(tab.longContext, ref),
  );
}

/** Nomi 主对话 / 侧边聊天当前模型要带给内核的会话级长上下文覆盖（仅在当前模型支持分档时生效） */
export function nomiLongContextOverride(
  stored: { model: string; on: boolean; tokens?: number } | null | undefined,
  ref?: string | null,
  gateway: GatewayState | null = gatewayStateSnapshot(),
): boolean | undefined {
  const target = ref ?? nomiMainRef(gateway);
  const choice = longContextChoiceFor(stored, target);
  const tokens = longContextTokensFor(stored, target);
  if (choice === undefined && tokens === undefined) return undefined;
  const info = longContextForRef(target, choice, gateway, tokens);
  if (!info || !info.hasLongTier) return undefined;
  return info.on;
}

/** Nomi 主对话 / 侧边聊天当前模型要带给内核的精确上下文窗口 token 上限 */
export function nomiContextTokensOverride(
  stored: { model: string; on: boolean; tokens?: number } | null | undefined,
  ref?: string | null,
  gateway: GatewayState | null = gatewayStateSnapshot(),
): number | undefined {
  const target = ref ?? nomiMainRef(gateway);
  const tokens = longContextTokensFor(stored, target);
  if (tokens === undefined) return undefined;
  const info = longContextForRef(target, longContextChoiceFor(stored, target), gateway, tokens);
  return info?.explicitTokens ?? tokens;
}

/**
 * 根据「供应商/模型」引用与网关状态计算下次启动注入的上下文窗口（供第三方 CLI 标签与托管会话共用）。
 */
export function injectedWindowForRef(
  ref: string | null | undefined,
  choice: boolean | undefined,
  gateway: GatewayState | null,
  explicitTokens?: number,
): number | null {
  if (!gateway || !ref) return null;
  const cap = gateway.contextTier;
  const apply = (n: number) => (cap && cap > 0 && cap < n ? cap : n);
  const long = longContextForRef(ref, choice, gateway, explicitTokens);
  if (long) return apply(long.tokens);
  const r = splitRef(ref);
  const m = r
    ? gateway.providers.find((p) => p.id === r.provider)?.models.find((x) => x.id === r.model)
    : undefined;
  const ctx = m?.effective?.ctx;
  return ctx == null ? null : apply(ctx);
}

/**
 * 这个标签的第三方模型下次启动时注入的上下文窗口（标准 / 长上下文 / 滑杆精确上限按标签选择）。
 * 不是第三方标签、或网关里没有这个模型时为 null。
 */
export function injectedWindowFor(
  tab: HarnessTabMeta,
  gateway: GatewayState | null,
): number | null {
  if (tabSourceOf(tab) !== 'thirdParty' || !gateway) return null;
  const ref = thirdPartyRefOf(tab, tab.backend, gateway);
  return injectedWindowForRef(
    ref,
    longContextChoiceFor(tab.longContext, ref),
    gateway,
    longContextTokensFor(tab.longContext, ref),
  );
}

/**
 * CLI 上报的窗口是否就是这次注入的：Claude 原样上报，Codex 上报 95%（effective_context_window_percent），
 * 落在注入值的 90%~100% 之间算同一个。不匹配说明上报来自换模型 / 切长上下文之前，已过期。
 */
export const reportedMatchesInjected = (reported: number, injected: number): boolean =>
  reported <= injected && reported >= injected * 0.9;

/** 上下文环提示开启长上下文的阈值：标准窗口的 70%（CLI 自动压缩一般在 80%~90%，要赶在它之前） */
export const LONG_CONTEXT_HINT_RATIO = 0.7;
