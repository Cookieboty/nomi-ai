// @vitest-environment happy-dom
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import React, { useState } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { DocumentOutline } from '../src/components/ResourcePreview/DocumentOutline';
const label = '3.2 Relay：同样安全输出，写入模型日志，必须保留完整标题但只显示一行';
afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});
function Probe() {
  const [open, setOpen] = useState(true),
    [width, setWidth] = useState(256);
  return (
    <div style={{ width: 1000 }}>
      {/* 收起后目录整块不渲染（没有那条只带按钮的窄条），所以由外部按钮把它重新打开，
          模拟真实场景里操作区的「文档目录」按钮 */}
      <button type="button" data-testid="probe-reopen" onClick={() => setOpen(true)}>
        reopen
      </button>
      <DocumentOutline
        headings={[{ id: 'a', level: 2, text: label }]}
        active="a"
        open={open}
        onOpen={setOpen}
        width={width}
        onWidth={setWidth}
        onPick={vi.fn()}
      />
    </div>
  );
}
function setup() {
  render(<Probe />);
  const pane = screen.getByTestId('preview-outline-pane');
  vi.spyOn(pane, 'getBoundingClientRect').mockReturnValue({
    left: 100,
    right: 356,
    top: 0,
    bottom: 800,
    width: 256,
    height: 800,
    x: 100,
    y: 0,
    toJSON: () => ({}),
  });
  return pane;
}
describe('Reversible, resizable document outline', () => {
  it('取消时完全隐藏（不留窄条），再由外部按钮展开时恢复原宽度', () => {
    const pane = setup();
    expect(screen.getByTestId('preview-outline-toggle').textContent).not.toContain('×');
    expect(screen.getByRole('button', { name: label }).textContent).toBe(label);
    expect(screen.getByRole('button', { name: label }).getAttribute('title')).toBeNull();
    fireEvent.keyDown(screen.getByTestId('preview-outline-splitter'), { key: 'ArrowRight' });
    expect(pane.style.width).toBe('288px');
    fireEvent.click(screen.getByTestId('preview-outline-toggle'));
    // 收起后整块目录（含那条只带按钮的窄条）都不在了
    expect(screen.queryByTestId('preview-outline')).toBeNull();
    expect(screen.queryByTestId('preview-outline-pane')).toBeNull();
    fireEvent.click(screen.getByTestId('probe-reopen'));
    expect(screen.getByTestId('preview-outline')).toBeTruthy();
    expect(screen.getByTestId('preview-outline-pane').style.width).toBe('288px');
  });
  it('拖动中跟着指针实时变宽变窄（不会中途自己收起），松手时窄于阀值才收起', () => {
    const pane = setup(),
      handle = screen.getByTestId('preview-outline-splitter');
    fireEvent.pointerDown(handle, { button: 0, pointerId: 1, clientX: 356 });
    fireEvent.pointerMove(window, { pointerId: 1, clientX: 480 });
    expect(pane.style.width).toBe('380px');
    // 拖得很窄：一路跟到底，途中不移除
    fireEvent.pointerMove(window, { pointerId: 1, clientX: 150 });
    expect(pane.style.width).toBe('50px');
    expect(screen.getByTestId('preview-outline')).toBeTruthy();
    // 还没松手就往右拖回来：照样叉活
    fireEvent.pointerMove(window, { pointerId: 1, clientX: 400 });
    expect(pane.style.width).toBe('300px');
    fireEvent.pointerUp(window, { pointerId: 1 });
    // 松手后不再跟指针
    fireEvent.pointerMove(window, { pointerId: 1, clientX: 550 });
    expect(pane.style.width).toBe('300px');
    // 再来一次：拖到很窄后松手 → 完全收起
    fireEvent.pointerDown(screen.getByTestId('preview-outline-splitter'), {
      button: 0,
      pointerId: 2,
      clientX: 400,
    });
    fireEvent.pointerMove(window, { pointerId: 2, clientX: 120 });
    fireEvent.pointerUp(window, { pointerId: 2 });
    expect(screen.queryByTestId('preview-outline-pane')).toBeNull();
  });
  it('取消拖动不丢原宽度，Home 也能收起且不留窄条', () => {
    const pane = setup(),
      handle = screen.getByTestId('preview-outline-splitter');
    fireEvent.pointerDown(handle, { button: 0, pointerId: 1 });
    fireEvent.pointerMove(window, { pointerId: 1, clientX: 150 });
    fireEvent.pointerCancel(window, { pointerId: 1 });
    expect(pane.style.width).toBe('256px');
    expect(screen.getByTestId('preview-outline')).toBeTruthy();
    fireEvent.keyDown(handle, { key: 'Home' });
    expect(screen.queryByTestId('preview-outline-pane')).toBeNull();
    fireEvent.click(screen.getByTestId('probe-reopen'));
    expect(screen.getByTestId('preview-outline-pane').style.width).toBe('256px');
    fireEvent.keyDown(screen.getByTestId('preview-outline-splitter'), { key: 'End' });
    expect(screen.getByTestId('preview-outline-pane').style.width).toBe('480px');
  });
});

describe('outline keeps the current chapter visible without stealing focus', () => {
  it('only scrolls the outline when its active item is clipped, including after reopening', () => {
    const headings = [
      { id: 'a', level: 1, text: 'First' },
      { id: 'b', level: 2, text: 'Second' },
    ];
    const props = { headings, active: 'a', open: true, onOpen: vi.fn(), onPick: vi.fn() };
    const view = render(<DocumentOutline {...props} />);
    const nav = screen.getByTestId('preview-outline');
    const first = screen.getByRole('button', { name: 'First' });
    const second = screen.getByRole('button', { name: 'Second' });
    const bounds = (top: number, bottom: number) => ({ top, bottom }) as DOMRect;
    vi.spyOn(nav, 'getBoundingClientRect').mockReturnValue(bounds(100, 400));
    vi.spyOn(second, 'getBoundingClientRect').mockReturnValue(bounds(450, 480));
    first.focus();
    view.rerender(<DocumentOutline {...props} active="b" />);
    expect(nav.scrollTop).toBe(80);
    expect(document.activeElement).toBe(first);
    vi.spyOn(first, 'getBoundingClientRect').mockReturnValue(bounds(70, 100));
    view.rerender(<DocumentOutline {...props} active="a" />);
    expect(nav.scrollTop).toBe(50);
    vi.mocked(second.getBoundingClientRect).mockReturnValue(bounds(200, 230));
    view.rerender(<DocumentOutline {...props} active="b" />);
    expect(nav.scrollTop).toBe(50);
    view.rerender(<DocumentOutline {...props} active="b" open={false} />);
    view.rerender(<DocumentOutline {...props} active="b" />);
    expect(screen.getByRole('button', { name: 'Second' }).getAttribute('aria-current')).toBe(
      'location',
    );
  });
});
