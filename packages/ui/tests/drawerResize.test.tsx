/**
 * 右侧详情抽屉的拖拽调宽 / 拖到底隐藏。
 *
 * 这里只测《侧边栏拖动收起标准.md》那四条硬规矩，不测像素观感：
 *   1. 收起过程中不还原宽度（拖到阈值松手 → 直接 onCollapse，不 setWidth 回全宽）
 *   2. 还原只发生在「收起 → 展开」那一次（restoreOnReopen）
 *   3. 拖动中不卸载面板（宽度随指针变，onCollapse 只在松手时调）
 *   4. 收起阈值 = 最小宽度（拖到比 MIN 窄就收起，不留死区）
 * 另外钉住：取消（pointercancel）回到拖拽前宽度、双击回默认、宽度被夹在 [MIN, 92vw]。
 */
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import React from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { Modal, ModalHostContext } from '../src/Modal';
import { DRAWER_W_DEF, DRAWER_W_MIN, useDrawerResize } from '../src/useDrawerResize';

afterEach(cleanup);

/** 消费者：把 hook 的宽度渲染出来，方便断言 */
function Harness({
  onCollapse,
  initialWidth,
  persist,
  maxWidth,
}: {
  onCollapse: () => void;
  initialWidth?: number;
  persist?: (w: number) => void;
  maxWidth?: () => number;
}) {
  const r = useDrawerResize({ onCollapse, initialWidth, persist, maxWidth });
  return (
    <div>
      <div data-testid="handle" onPointerDown={r.onPointerDown} onDoubleClick={r.onDoubleClick} />
      <div data-testid="width">{r.width}</div>
      <div data-testid="flags">{`${r.resizing ? 'resizing' : ''}${r.armed ? '|armed' : ''}`}</div>
      <button type="button" data-testid="reopen" onClick={r.restoreOnReopen}>
        reopen
      </button>
    </div>
  );
}

const width = () => Number(screen.getByTestId('width').textContent);

/** 从 x0 拖到 x1（抽屉在右侧：向左拖变宽，即 x1 < x0） */
function drag(x0: number, x1: number) {
  const handle = screen.getByTestId('handle');
  fireEvent.pointerDown(handle, { pointerId: 1, clientX: x0, clientY: 10, button: 0 });
  // startSplitDrag 在 window 上跟 pointermove
  act(() => {
    window.dispatchEvent(
      new PointerEvent('pointermove', { pointerId: 1, clientX: x1, clientY: 10 }),
    );
  });
  act(() => {
    window.dispatchEvent(new PointerEvent('pointerup', { pointerId: 1, clientX: x1, clientY: 10 }));
  });
}

describe('右侧详情抽屉：宽度拖拽 + 拖动收起', () => {
  it('向左拖变宽、向右拖变窄（抽屉贴右，dx 取反）', () => {
    render(<Harness onCollapse={() => {}} />);
    expect(width()).toBe(DRAWER_W_DEF);

    drag(500, 400); // 向左 100 → 变宽 100
    expect(width()).toBe(DRAWER_W_DEF + 100);

    drag(400, 500); // 向右 100 → 变窄 100
    expect(width()).toBe(DRAWER_W_DEF);
  });

  it('【硬规矩 4】拖到比最小宽度还窄就收起，不留回弹死区', () => {
    const onCollapse = vi.fn();
    render(<Harness onCollapse={onCollapse} />);
    // 一次拖到 MIN 以下（向右拖 300 → 560-300=260 < 340）
    drag(500, 800);
    expect(onCollapse).toHaveBeenCalledTimes(1);
    // 【硬规矩 1】收起过程中一直在缩（onMove 不夹到 MIN）；松手后回到收起前的宽度供下次展开
    expect(width()).toBe(DRAWER_W_DEF);
  });

  it('【丝滑·能压到底】拖动中可以一路缩到 0（对齐文档目录的 dragResize）', () => {
    const onCollapse = vi.fn();
    render(<Harness onCollapse={onCollapse} />);
    const handle = screen.getByTestId('handle');
    fireEvent.pointerDown(handle, { pointerId: 1, clientX: 500, clientY: 10, button: 0 });
    act(() => {
      // 直接拖到 0（向左变宽 / 向右变窄，这里向右拖 900）
      window.dispatchEvent(
        new PointerEvent('pointermove', { pointerId: 1, clientX: 1400, clientY: 10 }),
      );
    });
    // 关键：拖动中宽度真的到 0，而不是停在 MIN 或 MIN-120
    expect(width()).toBe(0);
    // 但拖到 0 也不能在拖动中就收起
    expect(onCollapse).not.toHaveBeenCalled();
    act(() => {
      window.dispatchEvent(
        new PointerEvent('pointerup', { pointerId: 1, clientX: 1400, clientY: 10 }),
      );
    });
    expect(onCollapse).toHaveBeenCalledTimes(1);
  });

  it('【硬规矩 4】停在最小宽度之上不算收起', () => {
    const onCollapse = vi.fn();
    render(<Harness onCollapse={onCollapse} />);
    drag(500, 700); // 560-200=360 > 340
    expect(onCollapse).not.toHaveBeenCalled();
    expect(width()).toBe(DRAWER_W_MIN + 20);
  });

  it('【硬规矩 2】收起后再展开，宽度回到收起前的值', () => {
    render(<Harness onCollapse={() => {}} />);
    // 先拖宽到 660
    drag(500, 400);
    expect(width()).toBe(DRAWER_W_DEF + 100);

    // 模拟收起（拖到底松手，onCollapse 是 noop）→ 宽度写回 660 供下次展开
    drag(500, 1400);
    expect(width()).toBe(DRAWER_W_DEF + 100);
  });

  it('【硬规矩 3】拖动中面板不卸载、也不提前收起', () => {
    const onCollapse = vi.fn();
    render(<Harness onCollapse={onCollapse} />);
    const handle = screen.getByTestId('handle');
    fireEvent.pointerDown(handle, { pointerId: 1, clientX: 500, clientY: 10, button: 0 });
    act(() => {
      window.dispatchEvent(
        new PointerEvent('pointermove', { pointerId: 1, clientX: 1400, clientY: 10 }),
      );
    });
    // 已经拖过阈值，但没松手：不能收起
    expect(onCollapse).not.toHaveBeenCalled();
    expect(screen.getByTestId('flags').textContent).toContain('resizing');
    expect(screen.getByTestId('flags').textContent).toContain('armed');
    // 【丝滑·能压到底】拖到阈值以下但还没松手，宽度继续跟着指针一路到 0（不夹在 MIN）
    expect(width()).toBe(0);

    act(() => {
      window.dispatchEvent(new PointerEvent('pointercancel', { pointerId: 1 }));
    });
    // 【取消】回到拖拽前的宽度，也不收起
    expect(onCollapse).not.toHaveBeenCalled();
    expect(width()).toBe(DRAWER_W_DEF);
  });

  it('拖动结束才持久化，拖动中不写', () => {
    const persist = vi.fn();
    render(<Harness onCollapse={() => {}} persist={persist} />);
    const handle = screen.getByTestId('handle');
    fireEvent.pointerDown(handle, { pointerId: 1, clientX: 500, clientY: 10, button: 0 });
    act(() => {
      window.dispatchEvent(
        new PointerEvent('pointermove', { pointerId: 1, clientX: 450, clientY: 10 }),
      );
    });
    expect(persist).not.toHaveBeenCalled();
    act(() => {
      window.dispatchEvent(
        new PointerEvent('pointerup', { pointerId: 1, clientX: 450, clientY: 10 }),
      );
    });
    expect(persist).toHaveBeenCalledWith(DRAWER_W_DEF + 50);
  });

  it('双击回到默认宽度；传进来的初始宽度被夹到合法区间', () => {
    const persist = vi.fn();
    render(<Harness onCollapse={() => {}} initialWidth={100} persist={persist} />);
    // 100 低于 MIN → 夹到 MIN
    expect(width()).toBe(DRAWER_W_MIN);

    drag(500, 400);
    expect(width()).toBe(DRAWER_W_MIN + 100);

    act(() => {
      fireEvent.doubleClick(screen.getByTestId('handle'));
    });
    expect(width()).toBe(DRAWER_W_DEF);
    expect(persist).toHaveBeenLastCalledWith(DRAWER_W_DEF);
  });

  it('【只盖到主会话】变宽封顶在传入的 maxWidth，超不过去', () => {
    // 主会话列宽 700（视口 1024 * 92% = 942，所以只有传进来的封顶生效）
    render(<Harness onCollapse={() => {}} maxWidth={() => 700} />);
    // 向左拖 900px：560 + 900 = 1460，应被封在 700
    drag(500, -400);
    expect(width()).toBe(700);
  });

  it('封顶值每次拖动开始时实时量（会话列表收起后会变大）', () => {
    let cap = 700;
    render(<Harness onCollapse={() => {}} maxWidth={() => cap} />);
    drag(500, -400);
    expect(width()).toBe(700);

    // 会话列表收起 → 主会话列变成全宽 1000
    cap = 1000;
    drag(500, -400);
    expect(width()).toBe(1000);
  });

  it('拖宽松手落在遮罩上不会误关闭抽屉；拖动中卸载会清理 window 监听', () => {
    const onClose = vi.fn();
    render(
      <ModalHostContext.Provider value={{ mode: 'drawer' }}>
        <Modal open onClose={onClose} title="详情" data-testid="drawer">
          body
        </Modal>
      </ModalHostContext.Provider>,
    );
    const resize = screen.getByTestId('drawer-resize');
    const overlay = screen.getByTestId('drawer-overlay');
    fireEvent.pointerDown(resize, { pointerId: 1, clientX: 500, button: 0 });
    fireEvent.pointerUp(window, { pointerId: 1, clientX: 10 });
    // 浏览器在最近公共祖先 overlay 上派发 click
    fireEvent.click(overlay);
    expect(onClose).not.toHaveBeenCalled();

    // 直接在遮罩上按下再点击才关闭
    fireEvent.pointerDown(overlay, { pointerId: 2, clientX: 10, button: 0 });
    fireEvent.click(overlay);
    expect(onClose).toHaveBeenCalledTimes(1);

    // 拖动中卸载必须清理 window 上的 pointermove 监听
    cleanup();
    const removeSpy = vi.spyOn(window, 'removeEventListener');
    const view = render(<Harness onCollapse={() => {}} />);
    fireEvent.pointerDown(screen.getByTestId('handle'), { pointerId: 3, clientX: 500, button: 0 });
    view.unmount();
    expect(removeSpy).toHaveBeenCalledWith('pointermove', expect.any(Function));
    removeSpy.mockRestore();
  });
});
