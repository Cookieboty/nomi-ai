// @vitest-environment happy-dom
/**
 * 拖动收起后「只在重新展开时还原宽度」这条标准。
 * 文档目录 / 会话侧栏 / 文件列表 / 旁栏 / 侧边工作区全部靠它，所以单独锁一份。
 */
import { cleanup, render } from '@testing-library/react';
import React from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { useRestoreOnReopen } from '../src/hooks/useRestoreOnReopen';

function Probe({ open, width, restore }: { open: boolean; width: number; restore: () => void }) {
  useRestoreOnReopen(open, restore);
  return <span data-testid="probe">{`${open}:${width}`}</span>;
}

const noop = () => {};

afterEach(cleanup);

describe('useRestoreOnReopen', () => {
  it('只在「收起 → 展开」那一下还原，展开状态下改宽度绝不触发', () => {
    const restore = vi.fn();
    const view = render(<Probe open width={260} restore={restore} />);
    // 首次挂载不还原（原来就是展开的）
    expect(restore).not.toHaveBeenCalled();

    // 关键回归：展开状态下宽度一路被拖动压窄——**一次都不能还原**。
    // 旧写法（依赖 width，见 hook 注释里的反面例子）每帧都会还原，就是文件列表「不停闪烁」的成因。
    for (const w of [240, 200, 199, 150, 96, 60, 0]) {
      view.rerender(<Probe open width={w} restore={restore} />);
      expect(restore, `展开状态下宽度 ${w} 不该触发还原`).not.toHaveBeenCalled();
    }

    // 真正收起（不再展开）也不还原：那一栏要按拖到的窄宽度滑出去
    view.rerender(<Probe open={false} width={60} restore={restore} />);
    expect(restore).not.toHaveBeenCalled();
    view.rerender(<Probe open={false} width={60} restore={restore} />);
    expect(restore).not.toHaveBeenCalled();

    // 重新展开：这时才还原，而且只还原这一次
    view.rerender(<Probe open width={60} restore={restore} />);
    expect(restore).toHaveBeenCalledTimes(1);
    view.rerender(<Probe open width={60} restore={restore} />);
    expect(restore).toHaveBeenCalledTimes(1);
  });

  it('没有 restore 回调时不报错（该栏本来就不需要还原）', () => {
    const view = render(<Probe open={false} width={0} restore={noop} />);
    expect(() => view.rerender(<Probe open width={0} restore={noop} />)).not.toThrow();
  });
});
