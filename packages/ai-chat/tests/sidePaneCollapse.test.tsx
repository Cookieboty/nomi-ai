// @vitest-environment happy-dom
/**
 * 旁栏（右侧侧边工作区）向右拖拽收起：
 * 与文件列表向右拖隐、文档目录收起同一套手感——拖动中跟着指针收窄，松手才真正隐藏。
 */
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import React from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { useSplitWidths } from '../src/app/useSplitWidths';
import { CHAT_COL_RATIO_DEFAULT } from '../src/utils/chatColumnWidth';

const HOST_W = 1000;

/** 拖动每帧经 requestAnimationFrame 节流，测试里等一帧让它落下去 */
const nextFrame = async () => {
  await act(async () => {
    await new Promise<void>((resolve) => requestAnimationFrame(() => resolve()));
  });
};

function Probe({ onCollapse }: { onCollapse: () => void }) {
  const split = useSplitWidths({ onSideMaximize: () => {} });
  return (
    <div data-testid="host" data-ratio={split.chatColumn.ratio}>
      <div
        role="separator"
        data-testid="chat-splitter"
        onPointerDown={(e) => split.chatColumn.onPointerDown(e, onCollapse)}
      />
    </div>
  );
}
const ratio = () => Number(screen.getByTestId('host').getAttribute('data-ratio'));
const splitter = () => screen.getByTestId('chat-splitter');
const host = () => screen.getByTestId('host');

beforeEach(() => {
  localStorage.clear();
  // happy-dom 没有布局：给一个确定宽度，让比例换算可预测
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue({
    width: HOST_W,
    height: 800,
    top: 0,
    left: 0,
    right: HOST_W,
    bottom: 800,
    x: 0,
    y: 0,
    toJSON: () => ({}),
  } as DOMRect);
});

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe('旁栏向右拖拽收起', () => {
  it('拖到旁栏比阈值还窄时松手就收起，且收起过程中比例不弹回', async () => {
    const onCollapse = vi.fn();
    render(<Probe onCollapse={onCollapse} />);
    expect(ratio()).toBe(CHAT_COL_RATIO_DEFAULT);

    // 往右拖 900px：旁栏只剩 100px 左右，越过收起线
    fireEvent.pointerDown(splitter(), { button: 0, pointerId: 1, clientX: 500 });
    fireEvent.pointerMove(window, { pointerId: 1, clientX: 1400 });
    await nextFrame();

    // 拖动中就有预告：解除旁栏最小宽度 + 分隔条亮起
    expect(host().hasAttribute('data-side-narrow')).toBe(true);
    expect(host().hasAttribute('data-side-armed')).toBe(true);
    // 拖动中允许比例一路压到 1（旁栏视觉上收窄到 0），不会被最小宽度钳住抖动
    expect(ratio()).toBeGreaterThan(0.8);

    fireEvent.pointerUp(window, { pointerId: 1 });
    expect(onCollapse).toHaveBeenCalledTimes(1);

    // 关键：收起时**不**把比例还原——否则旁栏会先弹回全宽再滑走
    expect(ratio()).toBeGreaterThan(0.8);
    // 预告状态收干净
    expect(host().hasAttribute('data-side-narrow')).toBe(false);
    expect(host().hasAttribute('data-side-armed')).toBe(false);
  });

  it('没拖到收起线：松手回到合法区间，不收起', async () => {
    const onCollapse = vi.fn();
    render(<Probe onCollapse={onCollapse} />);

    // 只往右拖一点点：旁栏还远未到阈值
    fireEvent.pointerDown(splitter(), { button: 0, pointerId: 1, clientX: 500 });
    fireEvent.pointerMove(window, { pointerId: 1, clientX: 560 });
    await nextFrame();
    expect(host().hasAttribute('data-side-armed')).toBe(false);

    fireEvent.pointerUp(window, { pointerId: 1 });
    expect(onCollapse).not.toHaveBeenCalled();
    expect(ratio()).toBeGreaterThan(0.5);
    expect(ratio()).toBeLessThanOrEqual(0.8);
  });

  it('往左拖仍是「铺满」，与收起互不影响', async () => {
    const onCollapse = vi.fn();
    const onMaximize = vi.fn();
    function Probe2() {
      const split = useSplitWidths({ onSideMaximize: onMaximize });
      return (
        <div data-testid="host2" data-ratio={split.chatColumn.ratio}>
          <div
            role="separator"
            data-testid="chat-splitter-2"
            onPointerDown={(e) => split.chatColumn.onPointerDown(e, onCollapse)}
          />
        </div>
      );
    }
    render(<Probe2 />);
    const el = screen.getByTestId('chat-splitter-2');
    fireEvent.pointerDown(el, { button: 0, pointerId: 2, clientX: 600 });

    // 第一段：已到对话列最小宽度、但还没贴到左边缘 → 只亮分隔条预告，不触发全屏
    fireEvent.pointerMove(window, { pointerId: 2, clientX: 250 });
    await nextFrame();
    expect(screen.getByTestId('host2').hasAttribute('data-cover-armed')).toBe(true);
    expect(onMaximize).not.toHaveBeenCalled();

    // 第二段：真拉回左边缘 → 当场铺满
    fireEvent.pointerMove(window, { pointerId: 2, clientX: 10 });
    await nextFrame();
    expect(onMaximize).toHaveBeenCalled();
    fireEvent.pointerUp(window, { pointerId: 2 });
    expect(onCollapse).not.toHaveBeenCalled();
  });

  it('拖宽旁栏后关闭再重开，restore() 保持新比例而不回退旧值', async () => {
    const onCollapse = vi.fn();
    let restoreRef: (() => void) | undefined;
    function Probe3() {
      const split = useSplitWidths({ onSideMaximize: () => {} });
      restoreRef = split.chatColumn.restore;
      return (
        <div data-testid="host" data-ratio={split.chatColumn.ratio}>
          <div
            role="separator"
            data-testid="chat-splitter-3"
            onPointerDown={(e) => split.chatColumn.onPointerDown(e, onCollapse)}
          />
        </div>
      );
    }
    render(<Probe3 />);
    fireEvent.pointerDown(screen.getByTestId('chat-splitter-3'), {
      button: 0,
      pointerId: 3,
      clientX: 500,
    });
    // 往左拖 100px 放大旁栏（ratio 约 0.4）
    fireEvent.pointerMove(window, { pointerId: 3, clientX: 400 });
    await nextFrame();
    fireEvent.pointerUp(window, { pointerId: 3 });
    const settled = ratio();
    expect(settled).toBeLessThan(CHAT_COL_RATIO_DEFAULT);

    act(() => restoreRef?.());
    expect(ratio()).toBe(settled);
  });
});
