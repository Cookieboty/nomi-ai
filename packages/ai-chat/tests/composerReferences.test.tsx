// @vitest-environment happy-dom
import { act, cleanup, fireEvent, render, renderHook, within } from '@testing-library/react';
import React, { useState } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { selectionFill } from '../src/app/useSelectionActions';
import { MessageInput } from '../src/components/MessageInput';
import {
  insertIntoReferenceDraft,
  parseReferenceDraft,
  removeReferenceFromDraft,
  serializeReferenceDraft,
  splitReferenceDraft,
  updateReferenceDraftSegment,
  useReferenceDraft,
} from '../src/components/MessageInput/useReferenceDraft';
import { quoteExcerpt, quoteMarkdown } from '../src/utils/selectionQuote';

vi.mock('../src/contexts/AiChatContext', () => ({
  useAiChat: () => ({
    state: { messages: [], isLoading: false, streaming: false },
    actions: { stopGeneration: vi.fn(), sendStreamMessage: vi.fn(), askKnowledge: vi.fn() },
  }),
}));

afterEach(cleanup);
const ref = '[file.md:3-8](/work/file.md:3-8)';
const setup = (value = '') =>
  renderHook(() => {
    const [text, setText] = useState(value);
    return useReferenceDraft(text, setText);
  });

describe('rendered composer file references', () => {
  it('renders short labels for old absolute-path references and preserves the source destination', () => {
    const draft = splitReferenceDraft(
      '[/work/目录/file.md#L3-L8](/work/%E7%9B%AE%E5%BD%95/file.md#L3-L8)\n\nQuestion',
    );
    expect(draft.text).toBe('Question');
    expect(draft.references).toEqual([
      {
        href: '/work/%E7%9B%AE%E5%BD%95/file.md:3-8',
        label: 'file.md:3-8',
        markdown: '[file.md:3-8](/work/%E7%9B%AE%E5%BD%95/file.md:3-8)',
      },
    ]);
  });
  it('extracts consecutive references without exposing Markdown in the text editor', () => {
    const draft = splitReferenceDraft(`${ref}\n[second.md:9-10](/work/second.md:9-10)\n\nQuestion`);
    expect(draft.text).toBe('Question');
    expect(draft.references).toHaveLength(2);
  });
  it('appends references without replacing prose, deduplicates repeats and sends the serialized link', () => {
    const { result } = setup('Question');
    act(() => result.current.append(`${ref}\n\n`));
    act(() => result.current.append(`${ref}\n\n`));
    expect(result.current.text).toBe('Question');
    expect(result.current.references).toHaveLength(1);
    act(() => result.current.setText((current) => `${current}?`));
    expect(result.current.serialized).toBe(`${ref}\n\nQuestion?`);
    act(() => result.current.remove('/work/file.md:3-8'));
    expect(result.current.text).toBe('Question?');
    expect(result.current.references).toHaveLength(0);
  });
  it('keeps prose editing offsets independent from links, including clearing prose with a retained reference', () => {
    const { result } = setup(`${ref}\n\nQuestion`);
    act(() => result.current.setText(''));
    expect(result.current.text).toBe('');
    expect(result.current.serialized.trim()).toBe(ref);
  });
  it('keeps file-link examples inside fenced code editable as literal text', () => {
    const text = `\`\`\`markdown\n${ref}\n\`\`\``;
    expect(splitReferenceDraft(text)).toEqual({ text, references: [] });
  });
  it('leaves web links and relative links as ordinary editable Markdown', () => {
    const value = '[Web](https://example.com)\n[Relative](file.md:3-8)\nNo file reference';
    expect(splitReferenceDraft(value)).toEqual({ text: value, references: [] });
  });
});

describe('ordered quote & comment draft stream', () => {
  const quoteA = quoteMarkdown({ text: '引用内容 A', source: '来源 A' });
  const quoteB = quoteMarkdown({ text: '引用内容 B', source: '来源 B' });
  const quoteC = quoteMarkdown({ text: '引用内容 C', source: '来源 C' });

  it('preserves Quote 1 + Comment 1 / Quote 2 + Comment 2 ordering on parse, edit, and serialize', () => {
    const { result } = setup('');

    act(() => result.current.insert(selectionFill({ text: '引用内容 A', source: '来源 A' })));
    act(() => result.current.setText('评论 A'));
    act(() => result.current.insert(selectionFill({ text: '引用内容 B', source: '来源 B' })));
    act(() => result.current.setText('评论 B'));

    expect(result.current.segments).toEqual(['', '评论 A', '评论 B']);
    expect(result.current.references.map((r) => r.quote?.source)).toEqual(['来源 A', '来源 B']);
    expect(result.current.serialized).toBe(`${quoteA}\n\n评论 A\n\n${quoteB}\n\n评论 B`);
  });

  it('round-trips preface, multi-paragraph comments with blank lines, and multiple quotes losslessly', () => {
    const raw = `前言说明\n\n${quoteA}\n\n第一段\n\n第二段\n\n${quoteB}\n\n结尾问题`;
    const parsed = parseReferenceDraft(raw);
    expect(parsed.references).toHaveLength(2);
    expect(parsed.segments).toEqual(['前言说明', '第一段\n\n第二段', '结尾问题']);
    expect(serializeReferenceDraft(parsed)).toBe(raw);
  });

  it('splits a segment at the cursor when inserting a new quote in the middle', () => {
    const initial = parseReferenceDraft(`${quoteA}\n\n评论 AB\n\n${quoteB}\n\n最后评论`);
    const res = insertIntoReferenceDraft(
      initial,
      selectionFill({ text: '引用内容 C', source: '来源 C' }),
      { segmentIndex: 1, start: 3, end: 3 },
    );

    expect(res.stream.references.map((r) => r.quote?.source)).toEqual([
      '来源 A',
      '来源 C',
      '来源 B',
    ]);
    expect(res.stream.segments).toEqual(['', '评论 ', 'AB', '最后评论']);
    expect(res.focus).toEqual({ segmentIndex: 2, caret: 0 });
    expect(serializeReferenceDraft(res.stream)).toBe(
      `${quoteA}\n\n评论 \n\n${quoteC}\n\nAB\n\n${quoteB}\n\n最后评论`,
    );
  });

  it('merges adjacent comment segments without losing text when removing a reference', () => {
    const stream = parseReferenceDraft(`${quoteA}\n\n评论 A\n\n${quoteB}\n\n评论 B`);
    const removed = removeReferenceFromDraft(stream, stream.references[0]!.id);
    expect(removed.references).toHaveLength(1);
    expect(removed.segments).toEqual(['评论 A', '评论 B']);
    expect(serializeReferenceDraft(removed)).toBe(`评论 A\n\n${quoteB}\n\n评论 B`);
  });

  it('deduplicates repeated quotes and focuses the existing quote comment slot', () => {
    const stream = parseReferenceDraft(`${quoteA}\n\n评论 A\n\n${quoteB}\n\n评论 B`);
    const res = insertIntoReferenceDraft(
      stream,
      selectionFill({ text: '引用内容 A', source: '来源 A' }),
    );
    expect(res.stream.references).toHaveLength(2);
    expect(res.focus).toEqual({ segmentIndex: 1, caret: '评论 A'.length });
  });

  it('keeps file links and quotes in exact paired document order when mixed', () => {
    const fileA = '[a.ts:1-2](/work/a.ts:1-2)';
    const raw = `${fileA}\n\n关于文件 A 的问题\n\n${quoteB}\n\n关于引用 B 的问题`;
    const parsed = parseReferenceDraft(raw);
    expect(parsed.references.map((r) => !!r.quote)).toEqual([false, true]);
    expect(parsed.segments).toEqual(['', '关于文件 A 的问题', '关于引用 B 的问题']);
    expect(serializeReferenceDraft(parsed)).toBe(raw);
  });

  it('expands pasted reference markdown in-place via updateReferenceDraftSegment', () => {
    const stream = parseReferenceDraft(`${quoteA}\n\n`);
    const next = updateReferenceDraftSegment(stream, 1, `评论 A\n\n${quoteB}\n\n评论 B`);
    expect(next.references).toHaveLength(2);
    expect(next.segments).toEqual(['', '评论 A', '评论 B']);
  });
});

describe('MessageInput ordered quote-comment pairing', () => {
  it('renders per-quote comment inputs and sends Quote + Comment in exact paired order', () => {
    const onSend = vi.fn();
    let nonce = 0;
    const fill = (text: string) => ({ text, nonce: ++nonce });

    const r = render(<MessageInput onSend={onSend} fill={null} />);
    const mainInput = () => r.getByTestId('chat-input') as HTMLTextAreaElement;

    // 1. 添加 Quote A
    r.rerender(
      <MessageInput
        onSend={onSend}
        fill={fill(selectionFill({ text: '引用内容 A', source: '来源 A' }))}
      />,
    );
    expect(r.getAllByTestId('composer-quote-chip')).toHaveLength(1);
    expect(document.activeElement).toBe(mainInput());

    // 2. 输入针对 A 的评论
    fireEvent.change(mainInput(), { target: { value: '评论 A' } });
    expect(mainInput().value).toBe('评论 A');

    // 3. 添加 Quote B
    r.rerender(
      <MessageInput
        onSend={onSend}
        fill={fill(selectionFill({ text: '引用内容 B', source: '来源 B' }))}
      />,
    );

    const chips = r.getAllByTestId('composer-quote-chip');
    expect(chips).toHaveLength(2);
    const commentInputs = r.getAllByTestId('composer-quote-comment') as HTMLTextAreaElement[];
    expect(commentInputs).toHaveLength(1);
    expect(commentInputs[0]!.value).toBe('评论 A');
    expect(mainInput().value).toBe('');
    expect(document.activeElement).toBe(mainInput());

    // 4. 在主输入框输入针对 B 的评论并 Enter 发送
    fireEvent.change(mainInput(), { target: { value: '评论 B' } });
    fireEvent.keyDown(mainInput(), { key: 'Enter' });

    expect(onSend).toHaveBeenCalledTimes(1);
    expect(onSend).toHaveBeenCalledWith(
      '> [!quote] 来源 A\n> 引用内容 A\n\n评论 A\n\n> [!quote] 来源 B\n> 引用内容 B\n\n评论 B',
    );
  });

  it('allows editing an earlier quote comment and sending directly from that comment input', () => {
    const onSend = vi.fn();
    let nonce = 0;
    const fill = (text: string) => ({ text, nonce: ++nonce });

    const r = render(<MessageInput onSend={onSend} fill={null} />);
    const mainInput = () => r.getByTestId('chat-input') as HTMLTextAreaElement;

    r.rerender(
      <MessageInput
        onSend={onSend}
        fill={fill(selectionFill({ text: '引用内容 A', source: '来源 A' }))}
      />,
    );
    fireEvent.change(mainInput(), { target: { value: '初版评论 A' } });
    r.rerender(
      <MessageInput
        onSend={onSend}
        fill={fill(selectionFill({ text: '引用内容 B', source: '来源 B' }))}
      />,
    );
    fireEvent.change(mainInput(), { target: { value: '评论 B' } });

    const commentA = r.getByTestId('composer-quote-comment') as HTMLTextAreaElement;
    // Shift+Enter 在引用评论框里应换行而不发送
    expect(fireEvent.keyDown(commentA, { key: 'Enter', shiftKey: true })).toBe(true);
    expect(onSend).not.toHaveBeenCalled();

    // Alt+Enter 在引用评论框里应插入换行而不发送
    commentA.setSelectionRange(commentA.value.length, commentA.value.length);
    fireEvent.keyDown(commentA, { key: 'Enter', altKey: true });
    expect(commentA.value).toBe('初版评论 A\n');
    expect(onSend).not.toHaveBeenCalled();

    // 修改第一条评论后按 Enter 直接发送整条消息
    fireEvent.change(commentA, { target: { value: '修改后的评论 A' } });
    fireEvent.keyDown(commentA, { key: 'Enter' });

    expect(onSend).toHaveBeenCalledWith(
      '> [!quote] 来源 A\n> 引用内容 A\n\n修改后的评论 A\n\n> [!quote] 来源 B\n> 引用内容 B\n\n评论 B',
    );
  });

  it('truncates long quotes in chips while exposing full source and text in title hover', () => {
    const longText =
      '这是一段超过二十四个字的非常长的引用内容，用于验证胶囊的截断与悬停完整预览功能';
    const r = render(<MessageInput onSend={vi.fn()} fill={null} />);
    r.rerender(
      <MessageInput
        onSend={vi.fn()}
        fill={{
          text: selectionFill({ text: longText, source: '主会话 · 回复' }),
          nonce: 1,
        }}
      />,
    );

    const chip = r.getByTestId('composer-quote-chip');
    expect(chip.textContent).toBe(quoteExcerpt(longText));
    expect(chip.getAttribute('title')).toBe(`主会话 · 回复\n${longText}`);
  });

  it('does not overwrite quote drafts when pressing ArrowUp with an empty main input', () => {
    const r = render(<MessageInput onSend={vi.fn()} fill={null} />);
    r.rerender(
      <MessageInput
        onSend={vi.fn()}
        fill={{
          text: selectionFill({ text: '引用内容 A', source: '来源 A' }),
          nonce: 1,
        }}
      />,
    );
    const mainInput = r.getByTestId('chat-input') as HTMLTextAreaElement;
    fireEvent.keyDown(mainInput, { key: 'ArrowUp' });
    expect(mainInput.value).toBe('');
    expect(r.getAllByTestId('composer-quote-chip')).toHaveLength(1);
  });

  it('removes a quote chip while preserving its comment text and subsequent quote pairing', () => {
    const onSend = vi.fn();
    let nonce = 0;
    const fill = (text: string) => ({ text, nonce: ++nonce });

    const r = render(<MessageInput onSend={onSend} fill={null} />);
    const mainInput = () => r.getByTestId('chat-input') as HTMLTextAreaElement;

    r.rerender(
      <MessageInput
        onSend={onSend}
        fill={fill(selectionFill({ text: '引用内容 A', source: '来源 A' }))}
      />,
    );
    fireEvent.change(mainInput(), { target: { value: '评论 A' } });
    r.rerender(
      <MessageInput
        onSend={onSend}
        fill={fill(selectionFill({ text: '引用内容 B', source: '来源 B' }))}
      />,
    );
    fireEvent.change(mainInput(), { target: { value: '评论 B' } });

    const refContainer = r.container.querySelector('[data-composer-references]') as HTMLElement;
    const removeButtons = within(refContainer).getAllByRole('button');
    fireEvent.click(removeButtons[0]!);

    expect(r.getAllByTestId('composer-quote-chip')).toHaveLength(1);
    const headInput = r.getByTestId('composer-segment-input-0') as HTMLTextAreaElement;
    expect(headInput.value).toBe('评论 A');
    expect(mainInput().value).toBe('评论 B');

    fireEvent.keyDown(mainInput(), { key: 'Enter' });
    expect(onSend).toHaveBeenCalledWith('评论 A\n\n> [!quote] 来源 B\n> 引用内容 B\n\n评论 B');
  });

  it('inserts at the active comment caret and focuses the comment input right after the new quote', () => {
    const onSend = vi.fn();
    let nonce = 0;
    const fill = (text: string) => ({ text, nonce: ++nonce });

    const r = render(<MessageInput onSend={onSend} fill={null} />);
    const mainInput = () => r.getByTestId('chat-input') as HTMLTextAreaElement;

    r.rerender(
      <MessageInput
        onSend={onSend}
        fill={fill(selectionFill({ text: '引用内容 A', source: '来源 A' }))}
      />,
    );
    fireEvent.change(mainInput(), { target: { value: '评论 A' } });
    r.rerender(
      <MessageInput
        onSend={onSend}
        fill={fill(selectionFill({ text: '引用内容 B', source: '来源 B' }))}
      />,
    );
    fireEvent.change(mainInput(), { target: { value: '评论 B' } });

    // 把光标移回第一条引用后的评论框末尾并触发插入 Quote C
    const commentA = r.getByTestId('composer-quote-comment') as HTMLTextAreaElement;
    fireEvent.focus(commentA);
    commentA.setSelectionRange(commentA.value.length, commentA.value.length);
    fireEvent.select(commentA);

    r.rerender(
      <MessageInput
        onSend={onSend}
        fill={fill(selectionFill({ text: '引用内容 C', source: '来源 C' }))}
      />,
    );

    const chips = r.getAllByTestId('composer-quote-chip');
    expect(chips.map((c) => c.textContent)).toEqual(['引用内容 A', '引用内容 C', '引用内容 B']);
    const commentInputs = r.getAllByTestId('composer-quote-comment') as HTMLTextAreaElement[];
    expect(commentInputs).toHaveLength(2);
    // 焦点自动落到新插入的 Quote C 紧后的评论框（segmentIndex = 2）
    expect(document.activeElement).toBe(commentInputs[1]);

    fireEvent.change(commentInputs[1]!, { target: { value: '评论 C' } });
    fireEvent.keyDown(commentInputs[1]!, { key: 'Enter' });

    expect(onSend).toHaveBeenCalledWith(
      '> [!quote] 来源 A\n> 引用内容 A\n\n评论 A\n\n> [!quote] 来源 C\n> 引用内容 C\n\n评论 C\n\n> [!quote] 来源 B\n> 引用内容 B\n\n评论 B',
    );
  });

  it('focuses the existing quote comment input without duplicating when adding a duplicate quote', () => {
    const onSend = vi.fn();
    let nonce = 0;
    const fill = (text: string) => ({ text, nonce: ++nonce });

    const r = render(<MessageInput onSend={onSend} fill={null} />);
    const mainInput = () => r.getByTestId('chat-input') as HTMLTextAreaElement;

    r.rerender(
      <MessageInput
        onSend={onSend}
        fill={fill(selectionFill({ text: '引用内容 A', source: '来源 A' }))}
      />,
    );
    fireEvent.change(mainInput(), { target: { value: '评论 A' } });
    r.rerender(
      <MessageInput
        onSend={onSend}
        fill={fill(selectionFill({ text: '引用内容 B', source: '来源 B' }))}
      />,
    );
    fireEvent.change(mainInput(), { target: { value: '评论 B' } });
    mainInput().focus();
    expect(document.activeElement).toBe(mainInput());

    // 重复添加 Quote A：不新增胶囊，且焦点自动回到 Quote A 下方的评论框末尾
    r.rerender(
      <MessageInput
        onSend={onSend}
        fill={fill(selectionFill({ text: '引用内容 A', source: '来源 A' }))}
      />,
    );

    expect(r.getAllByTestId('composer-quote-chip')).toHaveLength(2);
    const commentA = r.getByTestId('composer-quote-comment') as HTMLTextAreaElement;
    expect(document.activeElement).toBe(commentA);
    expect(commentA.selectionStart).toBe('评论 A'.length);
  });
});
