/**
 * 文件区拖到最左 / 文档全屏时，主对话收成可移动浮窗（或右下角圆形按钮）。
 * 对话列是 inline-size 容器（App.css `.chat-column { container: … / inline-size }`），
 * 宽度不能靠内容撑开——写成 width: auto 时按钮宽度是 0、整个看不见。happy-dom 不排版，这里守住样式本身。
 */
import fs from 'node:fs';

import { repoPath } from '@nomi-ai/repo-paths';
import { describe, expect, it } from 'vitest';

const css = fs.readFileSync(repoPath('packages/ai-chat/src/App.css'), 'utf8');

/** 取第一段以 selector 开头、到下一个右花括号为止的声明 */
const declarationsFor = (selector: string) => {
  const start = css.indexOf(selector);
  if (start < 0) return '';
  const open = css.indexOf('{', start);
  const close = css.indexOf('}', open);
  return css.slice(open + 1, close);
};

describe('covered chat float css', () => {
  it('pulls the chat column out of the flow as a movable window over the side pane', () => {
    const rule = declarationsFor(
      '.main-content--with-changes[data-chat-covered] > .session-panes {',
    );
    expect(rule).toBeTruthy();
    expect(rule).toMatch(/position:\s*absolute/);
    expect(rule).toMatch(/--preview-chat-x/);
    expect(rule).toMatch(/--preview-chat-y/);
    expect(rule).toMatch(/inset-block-end/);
  });

  it('gives the minimized window a fixed round size', () => {
    const rule = declarationsFor(
      '.main-content--with-changes[data-chat-covered] > .session-panes[data-preview-chat-min] {',
    );
    expect(rule).toBeTruthy();
    expect(rule).toMatch(/width:\s*[\d.]+rem\s*!important/);
    expect(rule).toMatch(/height:\s*[\d.]+rem/);
    expect(rule).toMatch(/border-radius:\s*var\(--cd-radius-full\)/);
    expect(rule).not.toMatch(/width:\s*auto/);
  });
});
