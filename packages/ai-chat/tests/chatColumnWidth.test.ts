// @vitest-environment happy-dom
import { afterEach, describe, expect, it } from 'vitest';

import {
  CHAT_COL_RATIO_COVER_SNAP,
  CHAT_COL_RATIO_COVERED,
  CHAT_COL_RATIO_DEFAULT,
  CHAT_COL_RATIO_KEY,
  CHAT_COL_RATIO_MAX,
  CHAT_COL_RATIO_MIN,
  CHAT_COL_W_DEFAULT,
  CHAT_COL_W_KEY,
  CHAT_COL_W_MAX,
  CHAT_COL_W_MIN,
  CHAT_COL_W_LEGACY_DEFAULT,
  CHAT_COL_W_USER_KEY,
  clampChatColumnRatio,
  clampChatColumnWidth,
  persistChatColumnRatio,
  persistChatColumnWidth,
  readChatColumnRatio,
  readChatColumnWidth,
} from '../src/utils/chatColumnWidth';

describe('chatColumnWidth', () => {
  afterEach(() => {
    try {
      localStorage.removeItem(CHAT_COL_W_KEY);
      localStorage.removeItem(CHAT_COL_W_USER_KEY);
    } catch {
      /* ignore */
    }
  });

  it('defaults to a chat-primary width (≥50% feel; not the old 440 narrow strip)', () => {
    expect(CHAT_COL_W_DEFAULT).toBeGreaterThanOrEqual(640);
    expect(CHAT_COL_W_DEFAULT).toBeGreaterThan(CHAT_COL_W_LEGACY_DEFAULT);
    expect(CHAT_COL_W_MIN).toBeLessThan(CHAT_COL_W_LEGACY_DEFAULT);
    expect(CHAT_COL_W_MAX).toBeGreaterThan(CHAT_COL_W_DEFAULT);
    expect(readChatColumnWidth()).toBe(CHAT_COL_W_DEFAULT);
  });

  it('只把旧默认 440 迁移到新默认', () => {
    localStorage.setItem(CHAT_COL_W_KEY, String(CHAT_COL_W_LEGACY_DEFAULT));
    expect(readChatColumnWidth()).toBe(CHAT_COL_W_DEFAULT);
    expect(localStorage.getItem(CHAT_COL_W_KEY)).toBe(String(CHAT_COL_W_DEFAULT));
  });

  it('已经拖过的用户（含标记出现之前拖到 400~720 的任意宽度）不被重置', () => {
    for (const w of [380, 439, 441, 480, 519, 520, 600]) {
      localStorage.setItem(CHAT_COL_W_KEY, String(w));
      expect(readChatColumnWidth()).toBe(w);
      expect(localStorage.getItem(CHAT_COL_W_KEY)).toBe(String(w));
    }
  });

  it('有「用户拖动过」标记时，恰好 440 也原样保留', () => {
    persistChatColumnWidth(CHAT_COL_W_LEGACY_DEFAULT);
    expect(readChatColumnWidth()).toBe(CHAT_COL_W_LEGACY_DEFAULT);
  });

  it('没存过 / 存了非数字：回到默认值（不能当成 0 夹到下限）', () => {
    expect(readChatColumnWidth()).toBe(CHAT_COL_W_DEFAULT);
    localStorage.setItem(CHAT_COL_W_KEY, '');
    expect(readChatColumnWidth()).toBe(CHAT_COL_W_DEFAULT);
    localStorage.setItem(CHAT_COL_W_KEY, 'abc');
    expect(readChatColumnWidth()).toBe(CHAT_COL_W_DEFAULT);
  });

  it('用户拖窄后会被记住，不会被迁移逻辑重置回 720', () => {
    persistChatColumnWidth(400);
    expect(readChatColumnWidth()).toBe(400);
    expect(Number(localStorage.getItem(CHAT_COL_W_KEY))).toBe(400);
  });

  it('persistChatColumnWidth clamps into [MIN, MAX]', () => {
    persistChatColumnWidth(10);
    expect(Number(localStorage.getItem(CHAT_COL_W_KEY))).toBe(CHAT_COL_W_MIN);
    persistChatColumnWidth(99999);
    expect(Number(localStorage.getItem(CHAT_COL_W_KEY))).toBe(CHAT_COL_W_MAX);
  });
});

describe('chatColumnRatio', () => {
  afterEach(() => {
    try {
      localStorage.removeItem(CHAT_COL_RATIO_KEY);
      localStorage.removeItem(CHAT_COL_W_KEY);
    } catch {
      /* ignore */
    }
  });

  it('defaults to 0.5 (50% : 50%) even if legacy pixel width exists', () => {
    expect(CHAT_COL_RATIO_DEFAULT).toBe(0.5);
    expect(readChatColumnRatio()).toBe(0.5);
    localStorage.setItem(CHAT_COL_W_KEY, '400');
    expect(readChatColumnRatio()).toBe(0.5);
  });

  it('falls back to 0.5 on empty or invalid values', () => {
    localStorage.setItem(CHAT_COL_RATIO_KEY, '');
    expect(readChatColumnRatio()).toBe(0.5);
    localStorage.setItem(CHAT_COL_RATIO_KEY, 'abc');
    expect(readChatColumnRatio()).toBe(0.5);
  });

  it('persists and clamps ratio into [MIN, MAX]', () => {
    expect(clampChatColumnRatio(0.05)).toBe(CHAT_COL_RATIO_MIN);
    expect(clampChatColumnRatio(0.95)).toBe(CHAT_COL_RATIO_MAX);
    persistChatColumnRatio(0.625);
    expect(readChatColumnRatio()).toBe(0.625);
    persistChatColumnRatio(0.01);
    expect(readChatColumnRatio()).toBe(CHAT_COL_RATIO_MIN);
    persistChatColumnRatio(0.99);
    expect(readChatColumnRatio()).toBe(CHAT_COL_RATIO_MAX);
  });

  it('keeps an explicit "covered" ratio (0) so the side pane can fill the main area', () => {
    expect(CHAT_COL_RATIO_COVERED).toBe(0);
    expect(CHAT_COL_RATIO_COVER_SNAP).toBeGreaterThan(0);
    expect(CHAT_COL_RATIO_COVER_SNAP).toBeLessThan(CHAT_COL_RATIO_MIN);
    persistChatColumnRatio(CHAT_COL_RATIO_COVERED);
    expect(readChatColumnRatio()).toBe(CHAT_COL_RATIO_COVERED);
    localStorage.setItem(CHAT_COL_RATIO_KEY, '0');
    expect(readChatColumnRatio()).toBe(CHAT_COL_RATIO_COVERED);
    // 其它小值仍夹到正常下限，不会误判成覆盖
    localStorage.setItem(CHAT_COL_RATIO_KEY, '0.02');
    expect(readChatColumnRatio()).toBe(CHAT_COL_RATIO_MIN);
  });
});
