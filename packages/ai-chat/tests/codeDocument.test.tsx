// @vitest-environment happy-dom
import { syntaxTree } from '@codemirror/language';
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import React from 'react';
import { afterEach, expect, it, vi } from 'vitest';

import { CodeDocument } from '../src/components/ResourcePreview/CodeDocument';
import { resolveCodeLanguage } from '../src/components/ResourcePreview/codeSyntax';
import { ResourcePreview } from '../src/components/ResourcePreview/ResourcePreview';
import { resourcePreviewClient } from '../src/services/resourcePreviewClient';

import { sourceValue, sourceView } from './helpers/codeView';

vi.mock('../src/services/api', async () => (await import('./helpers/fakeApi')).fakeApiModule());
vi.mock('../src/services/resourcePreviewClient', () => ({
  resourcePreviewClient: {
    open: vi.fn(),
    close: vi.fn(async () => undefined),
    save: vi.fn(),
    web: vi.fn(),
  },
}));
afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

it.each([
  ['auth.go', 'go'],
  ['C:\\work\\App.TSX', 'tsx'],
  ['config.yaml', 'yaml'],
  ['code.zig', 'zig'],
  ['package.json', 'json'],
  ['notes.txt', 'text'],
  ['file.unknown', 'text'],
  ['Dockerfile', 'docker'],
  ['Containerfile', 'docker'],
  ['Dockerfile.dev', 'docker'],
  ['Containerfile.prod', 'docker'],
  ['Dockerfile.md', 'markdown'],
  ['Dockerfile.json', 'json'],
  ['Dockerfile.txt', 'text'],
  ['Dockerfile.', 'text'],
  ['Makefile', 'makefile'],
  ['GNUmakefile', 'makefile'],
  ['CMakeLists.txt', 'cmake'],
  ['Gemfile', 'ruby'],
  ['Rakefile', 'ruby'],
  ['nginx.conf', 'nginx'],
  ['.gitignore', 'gitignore'],
  ['.dockerignore', 'gitignore'],
  ['.prettierignore', 'gitignore'],
  ['.gitattributes', 'gitignore'],
  ['.editorconfig', 'editorconfig'],
  ['.gitmodules', 'editorconfig'],
  ['.gitconfig', 'editorconfig'],
  ['README', 'text'],
  ['', 'text'],
])('resolves language from filename or extension for %s (defaulting to text)', (path, language) => {
  expect(resolveCodeLanguage(path)).toBe(language);
});
it('never infers language from file contents or shebangs, defaulting extensionless or unnamed files to text', () => {
  expect(resolveCodeLanguage('script')).toBe('text');
  expect(resolveCodeLanguage('')).toBe('text');
  expect(resolveCodeLanguage('notes.data')).toBe('text');
});

it.each([
  ['go', 'package main\nfunc main() { println("hello") }', 'package'],
  ['swift', 'import Foundation\nlet value = "hello"', 'import'],
  ['typescript', 'const value: string = "hello";', 'const'],
])(
  'renders %s tokens on the first commit without runtime grammar loading',
  (language, text, keyword) => {
    const { container } = render(
      <CodeDocument
        text={text}
        language={language}
        viewportRef={vi.fn()}
        onRendered={vi.fn()}
        onScroll={vi.fn()}
      />,
    );
    expect(container.querySelector('.token.keyword')?.textContent).toBe(keyword);
    expect(container.querySelector('.token.string')?.textContent).toBe('"hello"');
  },
);

it('still paints Go string tokens when the init parse budget expires mid-tree', () => {
  const realNow = Date.now.bind(Date);
  const start = realNow();
  let calls = 0;
  vi.spyOn(Date, 'now').mockImplementation(() => {
    calls += 1;
    // LanguageState.init 的 Work.Apply 只有 20ms：前几次读时钟就把它耗尽，
    // 复现「只有 package keyword、没有 "hello" string」的首屏半截树。
    if (calls <= 8) return start + calls * 25;
    return realNow();
  });
  try {
    const { container } = render(
      <CodeDocument
        text={'package main\nfunc main() { println("hello") }'}
        language="go"
        viewportRef={vi.fn()}
        onRendered={vi.fn()}
        onScroll={vi.fn()}
      />,
    );
    expect(container.querySelector('.token.keyword')?.textContent).toBe('package');
    expect(container.querySelector('.token.string')?.textContent).toBe('"hello"');
  } finally {
    vi.restoreAllMocks();
  }
});

it('highlights YAML keys and unquoted values like markdown code blocks do', () => {
  const text = 'name: demo\nruns:\n  using: node20\n  main: dist/index.js\n# note';
  const { container } = render(
    <CodeDocument
      text={text}
      language="yaml"
      viewportRef={vi.fn()}
      onRendered={vi.fn()}
      onScroll={vi.fn()}
    />,
  );
  expect(container.querySelector('.token.property')?.textContent).toBe('name');
  expect(container.querySelector('.token.string')?.textContent).toBe('demo');
  expect(container.querySelector('.token.comment')?.textContent).toContain('# note');
});

it('limits propertyName highlighting to config and style languages instead of polluting code', () => {
  const jsonDoc = render(
    <CodeDocument
      text={'{"name": "demo"}'}
      language="json"
      viewportRef={vi.fn()}
      onRendered={vi.fn()}
      onScroll={vi.fn()}
    />,
  );
  expect(jsonDoc.container.querySelector('.token.property')?.textContent).toBe('"name"');

  const cssDoc = render(
    <CodeDocument
      text={'.box { font-size: 14px; }'}
      language="css"
      viewportRef={vi.fn()}
      onRendered={vi.fn()}
      onScroll={vi.fn()}
    />,
  );
  expect(cssDoc.container.querySelector('.token.property')?.textContent).toBe('font-size');

  const tsDoc = render(
    <CodeDocument
      text={'const obj = { foo: 1 };\nobj.foo = 2;'}
      language="typescript"
      viewportRef={vi.fn()}
      onRendered={vi.fn()}
      onScroll={vi.fn()}
    />,
  );
  expect(tsDoc.container.querySelector('.token.property')).toBeNull();

  const goDoc = render(
    <CodeDocument
      text={'package main\nfunc main() { fmt.Println(s.Name) }'}
      language="go"
      viewportRef={vi.fn()}
      onRendered={vi.fn()}
      onScroll={vi.fn()}
    />,
  );
  expect(goDoc.container.querySelector('.token.property')).toBeNull();
});

it('highlights ignore files: comments, negation and wildcards', () => {
  const text = '# deps\nnode_modules/\n!keep.env\n*.log';
  const { container } = render(
    <CodeDocument
      text={text}
      language="gitignore"
      viewportRef={vi.fn()}
      onRendered={vi.fn()}
      onScroll={vi.fn()}
    />,
  );
  expect(container.querySelector('.token.comment')?.textContent).toBe('# deps');
  expect(container.querySelector('.token.keyword')?.textContent).toBe('!');
  expect(container.querySelector('.token.string')?.textContent).toBe('node_modules/');
});

it('highlights .editorconfig and .gitconfig sections, keys, values and inline comments cleanly', () => {
  const text = 'root = true\n\n[*]\nindent_style = space\n# note';
  const { container } = render(
    <CodeDocument
      text={text}
      language="editorconfig"
      viewportRef={vi.fn()}
      onRendered={vi.fn()}
      onScroll={vi.fn()}
    />,
  );
  expect(container.querySelector('.token.tag')?.textContent).toBe('root');
  expect(container.querySelector('.token.string')?.textContent).toBe('true');
  expect(container.querySelector('.token.keyword')?.textContent).toBe('[*]');
  expect(container.querySelector('.token.comment')?.textContent).toBe('# note');

  const gitconfig = '[core] # sec comment\n\tname = Cookie # inline\n\tcolor = "#ff0000" # red';
  const gitDoc = render(
    <CodeDocument
      text={gitconfig}
      language="editorconfig"
      viewportRef={vi.fn()}
      onRendered={vi.fn()}
      onScroll={vi.fn()}
    />,
  );
  expect(
    Array.from(gitDoc.container.querySelectorAll('.token.keyword'))
      .map((el) => el.textContent)
      .join(''),
  ).toBe('[core]');
  expect(
    Array.from(gitDoc.container.querySelectorAll('.token.tag')).map((el) => el.textContent),
  ).toEqual(['name', 'color']);
  expect(
    Array.from(gitDoc.container.querySelectorAll('.token.string')).map((el) => el.textContent),
  ).toEqual(['Cookie', '"#ff0000"']);
  expect(
    Array.from(gitDoc.container.querySelectorAll('.token.comment')).map((el) => el.textContent),
  ).toEqual(['# sec comment', '# inline', '# red']);
});

it('highlights nginx.conf with the bundled grammar', () => {
  const text = 'worker_processes auto;\nserver {\n  listen 80;\n}\n# note';
  const { container } = render(
    <CodeDocument
      text={text}
      language="nginx"
      viewportRef={vi.fn()}
      onRendered={vi.fn()}
      onScroll={vi.fn()}
    />,
  );
  const keywords = Array.from(container.querySelectorAll('.token.keyword')).map(
    (el) => el.textContent,
  );
  expect(keywords).toContain('worker_processes');
  expect(keywords).toContain('server');
  expect(container.querySelector('.token.comment')?.textContent).toBe('# note');
});

it('uses the real third-party Go grammar and preserves line ranges and searchable source text', async () => {
  const text = 'package main\n\nfunc main() {\n\tprintln("hello")\n}';
  const onRendered = vi.fn();
  const { container } = render(
    <CodeDocument
      text={text}
      language="go"
      line={3}
      lineEnd={4}
      viewportRef={vi.fn()}
      onRendered={onRendered}
      onScroll={vi.fn()}
    />,
  );
  await waitFor(() =>
    expect(container.querySelector('.token.keyword')?.textContent).toBe('package'),
  );
  expect(container.querySelector('#preview-line-3')?.getAttribute('data-active')).toBe('true');
  expect(container.querySelector('#preview-line-4')?.getAttribute('data-active')).toBe('true');
  expect(container.querySelector('#preview-line-5')?.hasAttribute('data-active')).toBe(false);
  expect(sourceValue(screen.getByTestId('resource-preview-source'))).toBe(text);
  expect(container.querySelector('textarea,[contenteditable="true"]')).toBeNull();
  expect(onRendered).toHaveBeenCalled();
});

it('treats unknown text and HTML-shaped source as inert text', async () => {
  const text = '<script>alert("example")</script>\n<img src=x onerror="alert(1)">';
  const { container } = render(
    <CodeDocument
      text={text}
      language="text"
      viewportRef={vi.fn()}
      onRendered={vi.fn()}
      onScroll={vi.fn()}
    />,
  );
  await waitFor(() => expect(container.querySelector('#preview-line-2')).not.toBeNull());
  expect(sourceValue(screen.getByTestId('resource-preview-source'))).toBe(text);
  expect(container.querySelector('script,img')).toBeNull();
});

function props(activeKey = 'go') {
  return {
    entries: [
      { key: 'go', href: '/work/auth.go', scope: { id: 'test', cwd: '/work' } },
      { key: 'unknown', href: '/work/README', scope: { id: 'test', cwd: '/work' } },
    ],
    activeKey,
    expanded: true,
    originMismatch: false,
    onActive: vi.fn(),
    onCloseEntry: vi.fn(),
    onCloseEntries: vi.fn(),
    onExpanded: vi.fn(),
    onOpen: vi.fn(),
  };
}
it('recognizes language directly by file extension without rendering a syntax inference selector', async () => {
  vi.mocked(resourcePreviewClient.open).mockImplementation(async (_, path) => ({
    ok: true,
    kind: 'text',
    path,
    content: 'package main\nconst answer = 42;',
  }));
  const view = render(<ResourcePreview {...props()} />);
  await screen.findByTestId('resource-preview-source');
  expect(screen.queryByTestId('preview-syntax-select')).toBeNull();
  expect(screen.queryByTestId('resource-preview-mode')).toBeNull();
  expect(screen.getByTestId('resource-preview-source').getAttribute('data-code-language')).toBe(
    'go',
  );
  view.rerender(<ResourcePreview {...props('unknown')} />);
  await waitFor(() =>
    expect(screen.getByTestId('resource-preview-source').getAttribute('data-code-language')).toBe(
      'text',
    ),
  );
  expect(screen.getByTestId('resource-preview-source').querySelector('.token')).toBeNull();
  expect(resourcePreviewClient.save).not.toHaveBeenCalled();
});

it('scrolls the file tab strip horizontally with a vertical mouse wheel', async () => {
  vi.mocked(resourcePreviewClient.open).mockImplementation(async (_, path) => ({
    ok: true,
    kind: 'text',
    path,
    content: 'hello',
  }));
  render(<ResourcePreview {...props()} />);
  await screen.findByTestId('resource-preview-source');
  const strip = screen
    .getByTestId('resource-preview-tabbar')
    .querySelector<HTMLElement>('[role="tablist"]')!;
  Object.defineProperty(strip, 'scrollWidth', { configurable: true, value: 400 });
  Object.defineProperty(strip, 'clientWidth', { configurable: true, value: 100 });
  strip.scrollLeft = 0;
  const vertical = new WheelEvent('wheel', { deltaY: 120, cancelable: true, bubbles: true });
  strip.dispatchEvent(vertical);
  expect(strip.scrollLeft).toBe(120);
  expect(vertical.defaultPrevented).toBe(true);
  // 横向手势走原生滚动，不拦截
  const horizontal = new WheelEvent('wheel', { deltaX: 120, cancelable: true, bubbles: true });
  strip.dispatchEvent(horizontal);
  expect(strip.scrollLeft).toBe(120);
  expect(horizontal.defaultPrevented).toBe(false);
  // Shift+滚轮不拦截（happy-dom 的 WheelEvent 继承自 UIEvent，需显式定义 shiftKey）
  const shiftWheel = new WheelEvent('wheel', {
    deltaY: 120,
    cancelable: true,
    bubbles: true,
  });
  Object.defineProperty(shiftWheel, 'shiftKey', { value: true });
  strip.dispatchEvent(shiftWheel);
  expect(strip.scrollLeft).toBe(120);
  expect(shiftWheel.defaultPrevented).toBe(false);
  // 未溢出时不拦截
  Object.defineProperty(strip, 'scrollWidth', { configurable: true, value: 100 });
  strip.scrollLeft = 0;
  const noOverflow = new WheelEvent('wheel', { deltaY: 120, cancelable: true, bubbles: true });
  strip.dispatchEvent(noOverflow);
  expect(strip.scrollLeft).toBe(0);
  expect(noOverflow.defaultPrevented).toBe(false);
});

it('keeps the document and syntax tree when scroll handlers or host layout update', () => {
  const input = {
    text: 'package main\nfunc main() {}',
    language: 'go',
    viewportRef: vi.fn(),
    onRendered: vi.fn(),
    onScroll: vi.fn(),
  };
  const rendered = render(<CodeDocument {...input} />);
  const editor = sourceView(screen.getByTestId('resource-preview-source'));
  const doc = editor.state.doc,
    tree = syntaxTree(editor.state);
  rendered.rerender(<CodeDocument {...input} onRendered={vi.fn()} onScroll={vi.fn()} />);
  fireEvent.scroll(editor.scrollDOM, { target: { scrollTop: 80 } });
  expect(sourceView(screen.getByTestId('resource-preview-source'))).toBe(editor);
  expect(editor.state.doc).toBe(doc);
  expect(syntaxTree(editor.state)).toBe(tree);
});

it('keeps a 100,000-line source model while drawing a bounded viewport', () => {
  const text = Array.from({ length: 100_000 }, (_, index) => `line ${index + 1}`).join('\n');
  const { container } = render(
    <CodeDocument
      text={text}
      language="text"
      viewportRef={vi.fn()}
      onRendered={vi.fn()}
      onScroll={vi.fn()}
    />,
  );
  const editor = sourceView(screen.getByTestId('resource-preview-source'));
  expect(editor.state.doc.lines).toBe(100_000);
  expect(editor.state.doc.line(99_990).text).toBe('line 99990');
  expect(container.querySelectorAll('.cm-line').length).toBeLessThan(500);
  expect(container.querySelectorAll('.cm-gutterElement').length).toBeLessThan(500);
});

it('overrides default CodeMirror selection colors for focused and unfocused states', async () => {
  const rootStyle = document.documentElement.style;
  rootStyle.setProperty('--cd-accent-rgb', '120, 135, 245');
  rootStyle.setProperty('--cd-color-accent-soft', 'rgba(120, 135, 245, 0.16)');
  const outside = document.createElement('button');
  document.body.appendChild(outside);
  try {
    const { container } = render(
      <CodeDocument
        text={'SELECT 1;\nSELECT 2;'}
        language="sql"
        viewportRef={vi.fn()}
        onRendered={vi.fn()}
        onScroll={vi.fn()}
      />,
    );
    const scroller = screen.getByTestId('resource-preview-source');
    const editor = sourceView(scroller);

    const cssText = Array.from(document.head.querySelectorAll('style'))
      .map((el) => el.textContent ?? '')
      .join('\n');

    const unfocusedRule =
      /\.cm-scroller\s*>\s*\.cm-selectionLayer\s+\.cm-selectionBackground[^{]*\{[^}]*background(?:-color)?:\s*var\(--cd-color-accent-soft\)/.exec(
        cssText,
      );
    expect(unfocusedRule).not.toBeNull();

    const focusedRule =
      /\.cm-focused\s*>\s*\.cm-scroller\s*>\s*\.cm-selectionLayer\s+\.cm-selectionBackground[^{]*\{[^}]*background(?:-color)?:\s*rgba\(var\(--cd-accent-rgb\),\s*0\.26\)/.exec(
        cssText,
      );
    expect(focusedRule).not.toBeNull();

    const defaultLightFocused = cssText.indexOf('#d7d4f0');
    if (defaultLightFocused !== -1) {
      expect(focusedRule!.index).toBeGreaterThan(defaultLightFocused);
    }
    expect(unfocusedRule!.index).toBeLessThan(focusedRule!.index);

    act(() => {
      editor.contentDOM.focus();
      fireEvent.focus(editor.contentDOM);
      editor.dispatch({ selection: { anchor: 0, head: editor.state.doc.length } });
    });

    expect(editor.hasFocus).toBe(true);
    expect(editor.dom.classList.contains('cm-focused')).toBe(true);
    expect(editor.state.selection.main.from).toBe(0);
    expect(editor.state.selection.main.to).toBe(editor.state.doc.length);

    // happy-dom 缺少字体与布局几何测量，selectionLayer 不会自动画出矩形节点；
    // 补齐同结构节点以验证聚焦/失焦态 CSS 级联确实覆盖 CodeMirror 默认规则
    const layer = container.querySelector('.cm-selectionLayer') as HTMLElement;
    expect(layer).not.toBeNull();
    let selectionEl = layer.querySelector('.cm-selectionBackground') as HTMLElement | null;
    if (!selectionEl) {
      selectionEl = document.createElement('div');
      selectionEl.className = 'cm-selectionBackground';
      layer.appendChild(selectionEl);
    }
    const normalizeColor = (value: string) => value.replace(/\s+/g, '').toLowerCase();
    const focusedBg = normalizeColor(getComputedStyle(selectionEl).backgroundColor);
    expect(focusedBg).toBe('rgba(120,135,245,0.26)');
    expect(focusedBg).not.toBe('#d7d4f0');
    expect(focusedBg).not.toBe('rgb(215,212,240)');

    act(() => {
      outside.focus();
      fireEvent.blur(editor.contentDOM);
    });
    await waitFor(() => {
      expect(editor.dom.classList.contains('cm-focused')).toBe(false);
    });
    const unfocusedBg = normalizeColor(getComputedStyle(selectionEl).backgroundColor);
    expect(unfocusedBg).toBe('rgba(120,135,245,0.16)');
    expect(unfocusedBg).not.toBe('#d9d9d9');
  } finally {
    outside.remove();
    rootStyle.removeProperty('--cd-accent-rgb');
    rootStyle.removeProperty('--cd-color-accent-soft');
  }
});
